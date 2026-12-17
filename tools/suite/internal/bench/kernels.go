package bench

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

type KernelOptions struct {
	GTGDir    string
	Output    string
	Rounds    int
	BenchTime string
	Progress  func(string)
}

type KernelReport struct {
	Schema           string          `json:"schema"`
	Started          time.Time       `json:"started"`
	Finished         time.Time       `json:"finished"`
	Environment      Environment     `json:"environment"`
	GTGDir           string          `json:"gtg_dir"`
	GTGRevision      string          `json:"gtg_revision,omitempty"`
	GTGModuleVersion string          `json:"gtg_module_version,omitempty"`
	Rounds           int             `json:"rounds"`
	BenchTime        string          `json:"bench_time"`
	Variants         []KernelVariant `json:"variants"`
	Results          []KernelResult  `json:"results"`
	Fastest          []KernelFastest `json:"fastest"`
}

type KernelVariant struct {
	Requested string `json:"requested"`
	Selected  string `json:"selected"`
	Available bool   `json:"available"`
	Reason    string `json:"reason,omitempty"`
}

type KernelResult struct {
	Kernel       string  `json:"kernel"`
	Operation    string  `json:"operation"`
	OutputMode   string  `json:"output_mode"`
	Size         int     `json:"size"`
	Samples      int     `json:"samples"`
	MedianNS     float64 `json:"median_ns_per_op"`
	IntervalLow  float64 `json:"interval_low_ns_per_op"`
	IntervalHigh float64 `json:"interval_high_ns_per_op"`
}

type KernelFastest struct {
	CPU        string  `json:"cpu"`
	Operation  string  `json:"operation"`
	OutputMode string  `json:"output_mode"`
	Size       int     `json:"size"`
	Kernel     string  `json:"kernel"`
	MedianNS   float64 `json:"median_ns_per_op"`
}

type kernelMeasurement struct {
	Operation string
	Kernel    string
	Size      int
	NSPerOp   float64
}

var kernelBenchLine = regexp.MustCompile(`^BenchmarkIGEKernelDispatch/(Encrypt|Decrypt)/([^/]+)/([0-9]+)B-[0-9]+\s+[0-9]+\s+([0-9.]+) ns/op`)

func RunKernels(options KernelOptions) (KernelReport, error) {
	started := time.Now().UTC()
	report := KernelReport{Schema: "gtg-bench-kernels/v1", Started: started, Environment: DetectEnvironment()}
	if options.Rounds < 1 {
		options.Rounds = 20
	}
	if options.BenchTime == "" {
		options.BenchTime = "100ms"
	}
	report.Rounds = options.Rounds
	report.BenchTime = options.BenchTime
	directory, err := kernelGTGDir(options.GTGDir)
	if err != nil {
		return report, err
	}
	report.GTGDir = directory
	report.GTGRevision = gitRevision(directory)
	report.GTGModuleVersion = gtgVersion()
	if _, err := exec.LookPath("go"); err != nil {
		return report, errors.New("go command is required for kernels")
	}
	variants := []string{"purego", "aesni-reference", "aesni-folded"}
	measured := make(map[string][]kernelMeasurement, len(variants))
	for _, requested := range variants {
		rows, selected, err := runKernelBench(context.Background(), directory, requested, options.BenchTime)
		variant := KernelVariant{Requested: requested, Selected: selected, Available: err == nil && selected == requested}
		if err != nil {
			variant.Reason = err.Error()
		} else if selected != requested {
			variant.Reason = "runtime selected " + selected
		}
		report.Variants = append(report.Variants, variant)
		_ = rows
	}
	available := make([]string, 0, len(variants))
	for _, variant := range report.Variants {
		if variant.Available {
			available = append(available, variant.Requested)
		}
	}
	if len(available) == 0 {
		return report, errors.New("no GTG kernel variant was available")
	}
	baseline := "purego"
	if len(measured[baseline]) == 0 {
		baseline = available[0]
	}
	for _, candidate := range available {
		if candidate == baseline {
			continue
		}
		for round := 0; round < options.Rounds; round++ {
			if options.Progress != nil {
				options.Progress(fmt.Sprintf("kernels %s vs %s round %d/%d A/B/A/B", baseline, candidate, round+1, options.Rounds))
			}
			for _, requested := range []string{baseline, candidate, baseline, candidate} {
				rows, selected, err := runKernelBench(context.Background(), directory, requested, options.BenchTime)
				if err != nil {
					return report, fmt.Errorf("kernel %s round %d: %w", requested, round+1, err)
				}
				if selected != requested {
					return report, fmt.Errorf("kernel %s round %d selected %s", requested, round+1, selected)
				}
				measured[requested] = append(measured[requested], rows...)
			}
		}
	}
	report.Results = summarizeKernels(measured)
	report.Fastest = fastestKernels(report.Environment.CPUModel, report.Results)
	report.Finished = time.Now().UTC()
	if options.Output != "" {
		if err := WriteKernelJSON(options.Output, report); err != nil {
			return report, err
		}
	}
	return report, nil
}

func gitRevision(directory string) string {
	output, err := exec.Command("git", "-C", directory, "rev-parse", "HEAD").Output()
	if err != nil {
		return "unavailable"
	}
	value := strings.TrimSpace(string(output))
	if value == "" {
		return "unavailable"
	}
	return value
}

func kernelGTGDir(value string) (string, error) {
	if value == "" {
		value = os.Getenv("GTG_DIR")
	}
	if value == "" {
		return "", errors.New("kernels requires --gtg-dir or GTG_DIR")
	}
	directory, err := filepath.Abs(value)
	if err != nil {
		return "", err
	}
	info, err := os.Stat(filepath.Join(directory, "go.mod"))
	if err != nil || info.IsDir() {
		return "", fmt.Errorf("GTG directory %s has no go.mod", directory)
	}
	return directory, nil
}

func runKernelBench(ctx context.Context, directory, requested, benchTime string) ([]kernelMeasurement, string, error) {
	command := exec.CommandContext(ctx, "go", "test", "-p", "1", "./core", "-run", "^$", "-bench", "^BenchmarkIGEKernelDispatch$", "-benchmem", "-count", "1", "-benchtime", benchTime)
	command.Dir = directory
	command.Env = append(os.Environ(), "GTG_KERNEL="+requested, "GOGC=20")
	output, err := command.CombinedOutput()
	if err != nil {
		return nil, "", fmt.Errorf("%w: %s", err, strings.TrimSpace(string(output)))
	}
	rows, selected := parseKernelBench(output)
	if len(rows) == 0 || selected == "" {
		return nil, "", errors.New("kernel benchmark did not emit dispatch rows")
	}
	return rows, selected, nil
}

func parseKernelBench(output []byte) ([]kernelMeasurement, string) {
	lines := bytes.Split(output, []byte{'\n'})
	rows := make([]kernelMeasurement, 0, 8)
	selected := ""
	for _, line := range lines {
		match := kernelBenchLine.FindSubmatch(line)
		if match == nil {
			continue
		}
		size, err := strconv.Atoi(string(match[3]))
		if err != nil {
			continue
		}
		value, err := strconv.ParseFloat(string(match[4]), 64)
		if err != nil {
			continue
		}
		kernel := string(match[2])
		if selected == "" {
			selected = kernel
		}
		if selected != kernel {
			return nil, ""
		}
		rows = append(rows, kernelMeasurement{Operation: strings.ToLower(string(match[1])), Kernel: kernel, Size: size, NSPerOp: value})
	}
	return rows, selected
}

func summarizeKernels(measured map[string][]kernelMeasurement) []KernelResult {
	type key struct {
		kernel    string
		operation string
		size      int
	}
	values := make(map[key][]float64)
	for _, rows := range measured {
		for _, row := range rows {
			item := key{kernel: row.Kernel, operation: row.Operation, size: row.Size}
			values[item] = append(values[item], row.NSPerOp)
		}
	}
	keys := make([]key, 0, len(values))
	for item := range values {
		keys = append(keys, item)
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].operation != keys[j].operation {
			return keys[i].operation < keys[j].operation
		}
		if keys[i].size != keys[j].size {
			return keys[i].size < keys[j].size
		}
		return keys[i].kernel < keys[j].kernel
	})
	result := make([]KernelResult, 0, len(keys))
	for _, item := range keys {
		value := append([]float64(nil), values[item]...)
		sort.Float64s(value)
		result = append(result, KernelResult{Kernel: item.kernel, Operation: item.operation, OutputMode: "caller_buffer", Size: item.size, Samples: len(value), MedianNS: kernelQuantile(value, 0.5), IntervalLow: kernelQuantile(value, 0.025), IntervalHigh: kernelQuantile(value, 0.975)})
	}
	return result
}

func fastestKernels(cpu string, results []KernelResult) []KernelFastest {
	type key struct {
		operation string
		output    string
		size      int
	}
	fastest := make(map[key]KernelResult)
	for _, result := range results {
		item := key{operation: result.Operation, output: result.OutputMode, size: result.Size}
		current, exists := fastest[item]
		if !exists || result.MedianNS < current.MedianNS {
			fastest[item] = result
		}
	}
	keys := make([]key, 0, len(fastest))
	for item := range fastest {
		keys = append(keys, item)
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].operation != keys[j].operation {
			return keys[i].operation < keys[j].operation
		}
		if keys[i].size != keys[j].size {
			return keys[i].size < keys[j].size
		}
		return keys[i].output < keys[j].output
	})
	output := make([]KernelFastest, 0, len(keys))
	for _, item := range keys {
		result := fastest[item]
		output = append(output, KernelFastest{CPU: cpu, Operation: item.operation, OutputMode: item.output, Size: item.size, Kernel: result.Kernel, MedianNS: result.MedianNS})
	}
	return output
}

func kernelQuantile(values []float64, percentile float64) float64 {
	if len(values) == 0 {
		return 0
	}
	if len(values) == 1 {
		return values[0]
	}
	position := percentile * float64(len(values)-1)
	lower := int(math.Floor(position))
	upper := int(math.Ceil(position))
	if lower == upper {
		return values[lower]
	}
	return values[lower] + (values[upper]-values[lower])*(position-float64(lower))
}

func WriteKernelJSON(path string, report KernelReport) error {
	data, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		return err
	}
	return atomicWrite(path, append(data, '\n'), 0600)
}

func KernelTable(report KernelReport) string {
	var builder strings.Builder
	builder.WriteString("kernel CPU: ")
	builder.WriteString(report.Environment.CPUModel)
	builder.WriteString("\n")
	builder.WriteString("variant\toperation\tmode\tsize\tsamples\tmedian ns/op\t95% interval ns/op\n")
	for _, row := range report.Results {
		builder.WriteString(fmt.Sprintf("%s\t%s\t%s\t%d\t%d\t%.2f\t[%.2f, %.2f]\n", row.Kernel, row.Operation, row.OutputMode, row.Size, row.Samples, row.MedianNS, row.IntervalLow, row.IntervalHigh))
	}
	builder.WriteString("fastest\toperation\tmode\tsize\tkernel\tmedian ns/op\n")
	for _, row := range report.Fastest {
		builder.WriteString(fmt.Sprintf("fastest\t%s\t%s\t%d\t%s\t%.2f\n", row.Operation, row.OutputMode, row.Size, row.Kernel, row.MedianNS))
	}
	return builder.String()
}
