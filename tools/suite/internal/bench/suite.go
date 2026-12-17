package bench

import (
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"
)

type SuiteOptions struct {
	Output        string
	FastRuns      int
	IncludeFull   bool
	WorkerRepeats int
	WorkerLevels  []int
	NoPython      bool
	Resume        bool
	Reduced       bool
	Progress      func(string)
	Command       []string
	ToolVersion   string
}

type suiteTask struct {
	name    string
	kind    string
	mode    Mode
	workers int
	python  bool
}

func RunSuite(options SuiteOptions) (Manifest, error) {
	if options.Output == "" {
		return Manifest{}, errors.New("suite output directory is required")
	}
	if options.FastRuns < 1 {
		options.FastRuns = 20
	}
	if options.WorkerRepeats < 1 {
		options.WorkerRepeats = 5
	}
	if !options.Reduced && options.FastRuns < 20 {
		return Manifest{}, errors.New("suite requires at least 20 fast reports; use --reduced only for a smoke suite")
	}
	if !options.Reduced && options.WorkerRepeats < 5 {
		return Manifest{}, errors.New("suite requires at least five repetitions per worker level; use --reduced only for a smoke suite")
	}
	if !options.IncludeFull {
		return Manifest{}, errors.New("suite requires one full report")
	}
	tasks := suiteTasks(options)
	plan := suiteTaskPlan(tasks)
	manifestPath := filepath.Join(options.Output, "manifest.json")
	manifest := Manifest{}
	if options.Resume {
		loaded, err := readManifest(manifestPath)
		if err != nil {
			return Manifest{}, err
		}
		manifest = loaded
		if len(manifest.Plan) == 0 || !sameSuitePlan(manifest.Plan, plan) || manifest.Reduced != options.Reduced {
			return Manifest{}, errors.New("suite resume options do not match the existing suite manifest")
		}
		manifest.Resumed = true
		completedEntries := make([]ManifestEntry, 0, len(manifest.Entries))
		for _, entry := range manifest.Entries {
			if entry.Completed {
				completedEntries = append(completedEntries, entry)
			}
		}
		manifest.Entries = completedEntries
		if err := verifyManifestEntries(options.Output, manifest.Entries, true); err != nil {
			return Manifest{}, fmt.Errorf("cannot resume suite with unverified completed entries: %w", err)
		}
	} else {
		if err := createEmptyDirectory(options.Output); err != nil {
			return Manifest{}, err
		}
		environment := DetectEnvironment()
		manifest = Manifest{Format: "gtg-bench-suite/v1", Started: time.Now().UTC(), Environment: environment, Warnings: append([]string(nil), environment.Warnings...), Plan: plan, Reduced: options.Reduced}
		if options.Reduced {
			manifest.Warnings = append(manifest.Warnings, "reduced suite requested: this smoke suite does not meet the 20-fast/five-repetition production protocol")
		}
		if err := writeManifest(manifestPath, manifest); err != nil {
			return Manifest{}, err
		}
	}
	completed := make(map[string]ManifestEntry, len(manifest.Entries))
	for _, entry := range manifest.Entries {
		if entry.Completed {
			completed[entry.Name] = entry
		}
	}
	for _, task := range tasks {
		if _, ok := completed[task.name]; ok {
			continue
		}
		if options.Progress != nil {
			options.Progress("suite " + task.name)
		}
		entry, err := runSuiteTask(options.Output, task, options)
		manifest.Entries = append(manifest.Entries, entry)
		if err != nil {
			manifest.Finished = time.Now().UTC()
			_ = writeManifest(manifestPath, manifest)
			return manifest, err
		}
		if err := writeManifest(manifestPath, manifest); err != nil {
			return manifest, err
		}
	}
	workers, warnings, err := summarizeWorkers(options.Output, manifest.Entries)
	if err != nil {
		return manifest, err
	}
	manifest.Workers = workers
	manifest.Warnings = append(manifest.Warnings, warnings...)
	if err := writeWorkerMarkdown(filepath.Join(options.Output, "workers.md"), workers); err != nil {
		return manifest, err
	}
	manifest.Finished = time.Now().UTC()
	if err := writeManifest(manifestPath, manifest); err != nil {
		return manifest, err
	}
	verified, err := Verify(options.Output)
	if err != nil {
		return manifest, err
	}
	manifest.Verification = fmt.Sprintf("reports=%d legacy=%d", verified.Reports, verified.Legacy)
	if err := writeManifest(manifestPath, manifest); err != nil {
		return manifest, err
	}
	if err := os.WriteFile(filepath.Join(options.Output, "verify.txt"), []byte(manifest.Verification+"\n"), 0600); err != nil {
		return manifest, err
	}
	return manifest, nil
}

func createEmptyDirectory(path string) error {
	if info, err := os.Stat(path); err == nil {
		if !info.IsDir() {
			return errors.New("suite output path is not a directory")
		}
		entries, err := os.ReadDir(path)
		if err != nil {
			return err
		}
		if len(entries) != 0 {
			return errors.New("suite output directory must be empty")
		}
		return nil
	} else if !os.IsNotExist(err) {
		return err
	}
	return os.MkdirAll(path, 0700)
}

func suiteTasks(options SuiteOptions) []suiteTask {
	tasks := make([]suiteTask, 0, options.FastRuns+1)
	for index := 1; index <= options.FastRuns; index++ {
		tasks = append(tasks, suiteTask{name: fmt.Sprintf("fast-%02d", index), kind: "fast", mode: Fast, workers: 1, python: !options.NoPython})
	}
	tasks = append(tasks, suiteTask{name: "full-01", kind: "full", mode: Full, workers: 1, python: !options.NoPython})
	levels := append([]int(nil), options.WorkerLevels...)
	if len(levels) == 0 {
		levels = []int{1}
		if runtime.NumCPU() >= 2 {
			levels = append(levels, 2)
		}
		if runtime.NumCPU() >= 4 {
			levels = append(levels, 4)
		}
	}
	workerTasks := make([]suiteTask, 0, len(levels)*options.WorkerRepeats)
	for _, workers := range levels {
		if workers < 1 {
			continue
		}
		for repeat := 1; repeat <= options.WorkerRepeats; repeat++ {
			workerTasks = append(workerTasks, suiteTask{name: fmt.Sprintf("workers-w%02d-r%02d", workers, repeat), kind: "workers", mode: Fast, workers: workers, python: false})
		}
	}
	random := rand.New(rand.NewPCG(uint64(time.Now().UnixNano()), uint64(len(workerTasks)+1)))
	random.Shuffle(len(workerTasks), func(left, right int) { workerTasks[left], workerTasks[right] = workerTasks[right], workerTasks[left] })
	tasks = append(tasks, workerTasks...)
	if runtime.GOOS == "windows" {
		tasks = append(tasks, suiteTask{name: "windows-native-fast-01", kind: "windows-native-fast", mode: Fast, workers: 1, python: !options.NoPython})
	}
	return tasks
}

func suiteTaskPlan(tasks []suiteTask) []string {
	plan := make([]string, 0, len(tasks))
	for _, task := range tasks {
		plan = append(plan, fmt.Sprintf("%s|%s|%s|%d|python=%t", task.name, task.kind, task.mode, task.workers, task.python))
	}
	sort.Strings(plan)
	return plan
}

func sameSuitePlan(left, right []string) bool {
	if len(left) != len(right) {
		return false
	}
	for index := range left {
		if left[index] != right[index] {
			return false
		}
	}
	return true
}

func runSuiteTask(root string, task suiteTask, options SuiteOptions) (ManifestEntry, error) {
	directory := filepath.Join(root, task.name)
	if err := os.MkdirAll(directory, 0700); err != nil {
		return ManifestEntry{Name: task.name, Kind: task.kind, Mode: task.mode, Workers: task.workers}, err
	}
	jsonPath := filepath.Join(directory, "report.json")
	checkpoint := func(report Report) error { return WriteJSON(jsonPath, report) }
	progress := func(message string) {
		if options.Progress != nil {
			options.Progress(task.name + ": " + message)
		}
	}
	report, runErr := Run(Options{Mode: task.mode, NoPython: !task.python, Workers: task.workers, Progress: progress, Checkpoint: checkpoint, Command: options.Command, ToolVersion: options.ToolVersion})
	if err := WriteJSON(jsonPath, report); err != nil {
		return ManifestEntry{Name: task.name, Kind: task.kind, Mode: task.mode, Workers: task.workers}, err
	}
	if err := WriteMarkdown(filepath.Join(directory, "report.md"), report); err != nil {
		return ManifestEntry{Name: task.name, Kind: task.kind, Mode: task.mode, Workers: task.workers}, err
	}
	if err := WriteCSV(filepath.Join(directory, "samples.csv"), report); err != nil {
		return ManifestEntry{Name: task.name, Kind: task.kind, Mode: task.mode, Workers: task.workers}, err
	}
	entry := ManifestEntry{Name: task.name, Kind: task.kind, Mode: task.mode, Workers: task.workers, Completed: runErr == nil, Files: make(map[string]string)}
	if runErr != nil {
		entry.Error = runErr.Error()
		return entry, runErr
	}
	for _, name := range []string{"report.json", "report.md", "samples.csv"} {
		digest, err := fileDigest(filepath.Join(directory, name))
		if err != nil {
			return entry, err
		}
		entry.Files[name] = digest
	}
	if _, err := Verify(directory); err != nil {
		return entry, err
	}
	return entry, nil
}

func summarizeWorkers(root string, entries []ManifestEntry) ([]WorkerSummary, []string, error) {
	values := make(map[int][]float64)
	requiredMemory := make(map[int]uint64)
	availableMemory := make(map[int]uint64)
	for _, entry := range entries {
		if entry.Kind != "workers" || !entry.Completed {
			continue
		}
		report, err := ReadJSON(filepath.Join(root, entry.Name, "report.json"))
		if err != nil {
			return nil, nil, err
		}
		throughput := workerThroughput(report)
		if throughput > 0 {
			values[entry.Workers] = append(values[entry.Workers], throughput)
		}
		need := workerMemoryRequirement(report, entry.Workers)
		if need > requiredMemory[entry.Workers] {
			requiredMemory[entry.Workers] = need
		}
		available := report.Environment.MemoryBytes
		if available > 0 && (availableMemory[entry.Workers] == 0 || available < availableMemory[entry.Workers]) {
			availableMemory[entry.Workers] = available
		}
	}
	levels := make([]int, 0, len(values))
	for level := range values {
		levels = append(levels, level)
	}
	sort.Ints(levels)
	baseline := 0.0
	for _, level := range levels {
		if level == 1 {
			baseline = median(values[level])
		}
	}
	result := make([]WorkerSummary, 0, len(levels))
	warnings := make([]string, 0)
	for _, level := range levels {
		measurements := values[level]
		medianValue := median(measurements)
		minimum, maximum := measurements[0], measurements[0]
		for _, value := range measurements[1:] {
			if value < minimum {
				minimum = value
			}
			if value > maximum {
				maximum = value
			}
		}
		spread := 0.0
		if medianValue > 0 {
			spread = (maximum - minimum) / medianValue
		}
		efficiency := 0.0
		if baseline > 0 {
			efficiency = medianValue / baseline / float64(level)
		}
		summary := WorkerSummary{Workers: level, Repeats: len(measurements), MedianMiBPS: medianValue, Spread: spread, Efficiency: efficiency, Execution: "GTG goroutines; comparator processes excluded; CPython GIL classification not applicable", Reliable: true, MemoryRequiredBytes: requiredMemory[level]}
		if spread > 0.15 {
			summary.NoiseWarning = "spread exceeds 15%"
			warnings = append(warnings, fmt.Sprintf("worker level %d has spread %.1f%%", level, spread*100))
		}
		if runtime.NumCPU() < level {
			markWorkerUnreliable(&summary, "visible CPUs are fewer than workers; scaling series is not credible")
			warnings = append(warnings, fmt.Sprintf("worker level %d exceeds %d visible CPUs", level, runtime.NumCPU()))
		}
		if !workerMemoryCredible(availableMemory[level], requiredMemory[level]) {
			markWorkerUnreliable(&summary, "available memory is insufficient for the measured worker working set; scaling series is not credible")
			warnings = append(warnings, fmt.Sprintf("worker level %d requires at least %d bytes of working-set headroom, memory is %d bytes", level, requiredMemory[level]*2, availableMemory[level]))
		}
		result = append(result, summary)
	}
	return result, warnings, nil
}

func markWorkerUnreliable(summary *WorkerSummary, message string) {
	summary.Reliable = false
	if summary.NoiseWarning != "" {
		summary.NoiseWarning += "; "
	}
	summary.NoiseWarning += message
}

func workerMemoryRequirement(report Report, workers int) uint64 {
	largest := 0
	for _, sample := range report.Samples {
		if sample.Library == "GTG" && sample.Operation == "AES-256-IGE" && sample.Workers == workers && sample.Size > largest {
			largest = sample.Size
		}
	}
	if largest == 0 || workers < 1 {
		return 0
	}
	eviction := largest
	if eviction < 8*1024*1024 {
		eviction = 8 * 1024 * 1024
	}
	if eviction > 32*1024*1024 {
		eviction = 32 * 1024 * 1024
	}
	return uint64(largest)*(uint64(workers)+2) + uint64(eviction)
}

func workerMemoryCredible(available, required uint64) bool {
	return available == 0 || required == 0 || required <= available/2
}

func writeWorkerMarkdown(path string, summaries []WorkerSummary) error {
	var builder strings.Builder
	builder.WriteString("# Worker series\n\n")
	builder.WriteString("GTG uses Go goroutines. Python comparators are separate processes and are excluded from this series; no CPython GIL claim applies. Throughput is size times iterations per worker times workers divided by wall-clock seconds. A series is unreliable when workers exceed visible CPUs or the available memory cannot provide two times its measured working-set estimate.\n\n")
	builder.WriteString("| Workers | Repeats | Median MiB/s | Spread | Efficiency | Reliable | Working set bytes | Warning |\n|---:|---:|---:|---:|---:|---|---:|---|\n")
	for _, summary := range summaries {
		builder.WriteString(fmt.Sprintf("| %d | %d | %.2f | %.2f%% | %.3f | %t | %d | %s |\n", summary.Workers, summary.Repeats, summary.MedianMiBPS, summary.Spread*100, summary.Efficiency, summary.Reliable, summary.MemoryRequiredBytes, summary.NoiseWarning))
	}
	return os.WriteFile(path, []byte(builder.String()), 0600)
}

func workerThroughput(report Report) float64 {
	for _, sample := range report.Samples {
		if sample.Library == "GTG" && sample.Operation == "AES-256-IGE" && sample.Direction == Encrypt && sample.Cache == Hot && sample.Size == 1024*1024 && sample.Order == "baseline" && sample.ElapsedNS > 0 {
			bytes := float64(sample.Size) * float64(sample.Iterations) * float64(sample.Workers)
			return bytes / float64(sample.ElapsedNS) * 1e9 / (1024 * 1024)
		}
	}
	return 0
}

func median(values []float64) float64 {
	if len(values) == 0 {
		return 0
	}
	copyValues := append([]float64(nil), values...)
	sort.Float64s(copyValues)
	middle := len(copyValues) / 2
	if len(copyValues)%2 == 0 {
		return (copyValues[middle-1] + copyValues[middle]) / 2
	}
	return copyValues[middle]
}
