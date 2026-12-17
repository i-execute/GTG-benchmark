package bench

import (
	"encoding/csv"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

func ReadJSON(path string) (Report, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return Report{}, err
	}
	var report Report
	if err := json.Unmarshal(data, &report); err != nil {
		return Report{}, err
	}
	if report.Schema != "gtg-bench/v1" && report.Schema != "gtg-bench/v2" {
		return Report{}, fmt.Errorf("unsupported report schema %q", report.Schema)
	}
	if report.Schema == "gtg-bench/v1" || report.ReportFormat == "" {
		report.ReportFormat = "gtg-bench/v1"
		report.PairingGuaranteed = false
		report.Warnings = append(report.Warnings, "pairing not guaranteed: this legacy report has no pair_target identity and is excluded from paired summaries")
	} else if report.ReportFormat != "gtg-bench/v2" || !report.PairingGuaranteed {
		return Report{}, fmt.Errorf("unsupported report format %q", report.ReportFormat)
	}
	if report.Mode != Fast && report.Mode != Full {
		return Report{}, fmt.Errorf("unsupported report mode %q", report.Mode)
	}
	if report.Workers == 0 {
		report.Workers = 1
		for index := range report.Samples {
			if report.Samples[index].Workers == 0 {
				report.Samples[index].Workers = 1
			}
		}
	}
	return report, nil
}

func WriteJSON(path string, report Report) error {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(data, '\n'), 0600)
}

func WriteMarkdown(path string, report Report) error {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	var builder strings.Builder
	builder.WriteString("# bench-suite local report\n\n")
	builder.WriteString("This report contains only values measured by this invocation.\n\n")
	builder.WriteString("## Environment\n\n")
	builder.WriteString("| Field | Value |\n|---|---|\n")
	for _, item := range [][2]string{{"OS", report.Environment.OS}, {"OS version", report.Environment.OSVersion}, {"Architecture", report.Environment.Arch}, {"Go", report.Environment.GoVersion}, {"Workers", strconv.Itoa(report.Workers)}, {"Logical CPUs", strconv.Itoa(report.Environment.CPUs)}, {"Physical cores", report.Environment.PhysicalCores}, {"Threads", report.Environment.Threads}, {"CPU", report.Environment.CPUModel}, {"CPU frequency", report.Environment.CPUFrequency}, {"Caches", report.Environment.CacheSizes}, {"Memory", report.Environment.Memory}, {"Timer resolution (ns)", strconv.FormatInt(report.Environment.TimerResolutionNS, 10)}, {"Acceleration", report.Environment.Acceleration}, {"AES", report.Environment.AES}, {"SHA", report.Environment.SHA}, {"AVX2", report.Environment.AVX2}, {"AVX-512", report.Environment.AVX512}, {"VAES", report.Environment.VAES}, {"Virtualization", report.Environment.Virtualization}, {"WSL", report.Environment.WSL}, {"Power", report.Environment.Power}, {"Power plan", report.Environment.PowerPlan}, {"Battery", report.Environment.Battery}, {"Load", report.Environment.Load}} {
		builder.WriteString("| " + escapeCell(item[0]) + " | " + escapeCell(item[1]) + " |\n")
	}
	builder.WriteString("\n## Provenance\n\n")
	builder.WriteString("| Field | Value |\n|---|---|\n")
	for _, item := range [][2]string{{"Commit", report.Provenance.Commit}, {"Tool version", report.Provenance.ToolVersion}, {"GTG tag", report.Provenance.GTGTag}, {"Python", report.Provenance.PythonVersion}, {"Kernel", report.Provenance.Kernel}, {"Executable SHA-256", report.Provenance.ExecutableSHA256}, {"Started", report.Provenance.Started.UTC().Format(time.RFC3339Nano)}, {"Finished", report.Provenance.Finished.UTC().Format(time.RFC3339Nano)}} {
		builder.WriteString("| " + escapeCell(item[0]) + " | " + escapeCell(item[1]) + " |\n")
	}
	builder.WriteString("\n## Library provenance\n\n| Library | Version | Source | Compiler | Flags | Execution |\n|---|---|---|---|---|---|\n")
	for _, item := range report.Provenance.Libraries {
		builder.WriteString(fmt.Sprintf("| %s | %s | %s | %s | %s | %s |\n", escapeCell(item.Name), escapeCell(item.Version), escapeCell(item.Source), escapeCell(item.Compiler), escapeCell(item.Flags), escapeCell(item.Execution)))
	}
	builder.WriteString("\n## Qualification\n\n| Library | Available | Qualified | Version | Reason |\n|---|---:|---:|---|---|\n")
	for _, qualification := range report.Qualifications {
		builder.WriteString(fmt.Sprintf("| %s | %t | %t | %s | %s |\n", escapeCell(qualification.Library), qualification.Available, qualification.Qualified, escapeCell(qualification.Version), escapeCell(qualification.Reason)))
	}
	if report.PairingGuaranteed {
		label := "full protocol"
		if report.FastApproximate {
			label = "fast approximate protocol"
		}
		builder.WriteString(fmt.Sprintf("\n## Paired results\n\n%s. GTG and comparator rows use freshly allocated output. The ratio is GTG ns/op divided by comparator ns/op. Faster requires the complete 95%% paired-ratio interval below 0.97. Slower requires it above 1.03. A round below its duration target is excluded and produces an inconclusive row.\n\n", label))
		builder.WriteString("| Comparator | Direction | Cache | Size | Eligible/rounds | Ratio | 95% CI | Verdict | Flags |\n|---|---|---|---:|---:|---:|---:|---|---|\n")
		for _, result := range report.Pairs {
			flags := strings.Trim(strings.Join([]string{result.Noise, result.Drift}, "; "), "; ")
			builder.WriteString(fmt.Sprintf("| %s | %s | %s | %s | %d/%d | %.4f | [%.4f, %.4f] | %s | %s |\n", escapeCell(result.Library), result.Direction, result.Cache, humanBytes(result.Size), result.Eligible, result.Rounds, result.GeometricMean, result.CILow, result.CIHigh, result.Verdict, escapeCell(flags)))
		}
	} else {
		builder.WriteString("\n## Paired results\n\nPairing is not guaranteed for this legacy report. It is excluded from paired summaries and copyable Markdown results.\n")
	}
	builder.WriteString("\n## GTG operation samples\n\nCaller-buffer rows are not comparable by API shape with Python bytes-returning calls.\n\n| Operation | Direction | Cache | Output form | Size | Median ns/op | Iterations per worker | Workers | Samples |\n|---|---|---|---|---:|---:|---:|---:|---:|\n")
	for _, row := range operationRows(report.Samples) {
		builder.WriteString(fmt.Sprintf("| %s | %s | %s | %s | %s | %.1f | %d | %d | %d |\n", escapeCell(row.Operation), row.Direction, row.Cache, row.Output, humanBytes(row.Size), row.NSPerOperation, row.Iterations, row.Workers, row.Count))
	}
	builder.WriteString("\n## Warnings\n\n")
	if len(report.Warnings) == 0 {
		builder.WriteString("None reported.\n")
	} else {
		for _, warning := range report.Warnings {
			builder.WriteString("- " + warning + "\n")
		}
	}
	builder.WriteString("\n## Interpretation\n\n")
	builder.WriteString("The timed operation is public AES-256-IGE encryption or decryption with bytes inputs and output returned by each library. GTG runs inside this Go process; other libraries run under CPython. This measures each library's end-to-end public call cost in its natural runtime, not a language-neutral instruction count. Size-regression slopes can describe bulk throughput more safely than tiny-input call costs. Raw, undiscarded observations are retained in the adjacent JSON and CSV files.\n")
	return os.WriteFile(path, []byte(builder.String()), 0600)
}

func ReadCSV(path string) (Report, error) {
	file, err := os.Open(path)
	if err != nil {
		return Report{}, err
	}
	defer file.Close()
	reader := csv.NewReader(file)
	header, err := reader.Read()
	if err != nil {
		return Report{}, err
	}
	columns := make(map[string]int, len(header))
	for index, value := range header {
		columns[value] = index
	}
	required := []string{"library", "operation", "direction", "cache", "size", "round", "position", "order", "elapsed_ns", "workers", "checksum", "at"}
	for _, name := range required {
		if _, ok := columns[name]; !ok {
			return Report{}, fmt.Errorf("CSV is missing %s", name)
		}
	}
	iterationColumn := "iterations_per_worker"
	if _, ok := columns[iterationColumn]; !ok {
		iterationColumn = "iterations"
		if _, ok := columns[iterationColumn]; !ok {
			return Report{}, fmt.Errorf("CSV is missing iterations_per_worker")
		}
	}
	hasTarget := false
	if _, ok := columns["pair_target"]; ok {
		hasTarget = true
	}
	hasOutput := false
	if _, ok := columns["output_mode"]; ok {
		hasOutput = true
	}
	hasTargetNS := false
	if _, ok := columns["target_ns"]; ok {
		hasTargetNS = true
	}
	hasDurationQualified := false
	if _, ok := columns["duration_qualified"]; ok {
		hasDurationQualified = true
	}
	report := Report{Schema: "gtg-bench/v1", ReportFormat: "gtg-bench/v1", PairingGuaranteed: false, Workers: 1}
	if hasTarget {
		report.Schema = "gtg-bench/v2"
		report.ReportFormat = "gtg-bench/v2"
		report.PairingGuaranteed = true
	}
	for {
		record, err := reader.Read()
		if err == io.EOF {
			break
		}
		if err != nil {
			return Report{}, err
		}
		if len(record) != len(header) {
			return Report{}, fmt.Errorf("CSV record has %d columns, want %d", len(record), len(header))
		}
		integer := func(name string) (int, error) { return strconv.Atoi(record[columns[name]]) }
		signed := func(name string) (int64, error) { return strconv.ParseInt(record[columns[name]], 10, 64) }
		unsigned := func(name string) (uint64, error) { return strconv.ParseUint(record[columns[name]], 10, 64) }
		size, err := integer("size")
		if err != nil {
			return Report{}, err
		}
		round, err := integer("round")
		if err != nil {
			return Report{}, err
		}
		position, err := integer("position")
		if err != nil {
			return Report{}, err
		}
		elapsed, err := signed("elapsed_ns")
		if err != nil {
			return Report{}, err
		}
		iterations, err := integer(iterationColumn)
		if err != nil {
			return Report{}, err
		}
		workers, err := integer("workers")
		if err != nil {
			return Report{}, err
		}
		checksum, err := unsigned("checksum")
		if err != nil {
			return Report{}, err
		}
		at, err := time.Parse("2006-01-02T15:04:05.999999999Z", record[columns["at"]])
		if err != nil {
			return Report{}, err
		}
		sample := Sample{Library: record[columns["library"]], Operation: record[columns["operation"]], Direction: Direction(record[columns["direction"]]), Cache: CacheMode(record[columns["cache"]]), Output: OutputAllocated, Size: size, Round: round, Position: position, Order: record[columns["order"]], ElapsedNS: elapsed, Iterations: iterations, Workers: workers, DurationQualified: true, Checksum: checksum, At: at}
		if hasTarget {
			sample.PairTarget = record[columns["pair_target"]]
		}
		if hasOutput {
			sample.Output = OutputMode(record[columns["output_mode"]])
		}
		if hasTargetNS {
			sample.TargetNS, err = signed("target_ns")
			if err != nil {
				return Report{}, err
			}
		}
		if hasDurationQualified {
			sample.DurationQualified, err = strconv.ParseBool(record[columns["duration_qualified"]])
			if err != nil {
				return Report{}, err
			}
		}
		report.Samples = append(report.Samples, sample)
		if workers > report.Workers {
			report.Workers = workers
		}
	}
	report.Mode = modeFromSamples(report.Samples)
	if !report.PairingGuaranteed {
		report.Warnings = append(report.Warnings, "pairing not guaranteed: this legacy CSV has no pair_target identity")
	}
	return report, nil
}

func WriteCSV(path string, report Report) error {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	file, err := os.Create(path)
	if err != nil {
		return err
	}
	defer file.Close()
	writer := csv.NewWriter(file)
	if err := writer.Write([]string{"library", "pair_target", "operation", "direction", "cache", "output_mode", "size", "round", "position", "order", "elapsed_ns", "iterations_per_worker", "workers", "target_ns", "duration_qualified", "checksum", "at"}); err != nil {
		return err
	}
	for _, sample := range report.Samples {
		if err := writer.Write([]string{sample.Library, sample.PairTarget, sample.Operation, string(sample.Direction), string(sample.Cache), string(sample.Output), strconv.Itoa(sample.Size), strconv.Itoa(sample.Round), strconv.Itoa(sample.Position), sample.Order, strconv.FormatInt(sample.ElapsedNS, 10), strconv.Itoa(sample.Iterations), strconv.Itoa(sample.Workers), strconv.FormatInt(sample.TargetNS, 10), strconv.FormatBool(sample.DurationQualified), strconv.FormatUint(sample.Checksum, 10), sample.At.Format("2006-01-02T15:04:05.999999999Z")}); err != nil {
			return err
		}
	}
	writer.Flush()
	return writer.Error()
}

type operationRow struct {
	Operation      string
	Direction      Direction
	Cache          CacheMode
	Output         OutputMode
	Size           int
	NSPerOperation float64
	Iterations     int
	Workers        int
	Count          int
}

func modeFromSamples(samples []Sample) Mode {
	for _, sample := range samples {
		if sample.Size > 1024*1024 || sample.Cache == Cold {
			return Full
		}
	}
	return Fast
}

func operationRows(samples []Sample) []operationRow {
	type key struct {
		operation string
		direction Direction
		cache     CacheMode
		output    OutputMode
		size      int
		workers   int
	}
	groups := map[key][]float64{}
	iterations := map[key]int{}
	for _, sample := range samples {
		if sample.Library != "GTG" || sample.Order == "baseline" || sample.Operation == "AES-256-IGE" || sample.Iterations <= 0 {
			continue
		}
		item := key{operation: sample.Operation, direction: sample.Direction, cache: sample.Cache, output: sample.Output, size: sample.Size, workers: sample.Workers}
		groups[item] = append(groups[item], float64(sample.ElapsedNS)/float64(sample.Iterations))
		iterations[item] = sample.Iterations
	}
	rows := make([]operationRow, 0, len(groups))
	for item, values := range groups {
		sort.Float64s(values)
		middle := len(values) / 2
		median := values[middle]
		if len(values)%2 == 0 {
			median = (values[middle-1] + values[middle]) / 2
		}
		rows = append(rows, operationRow{Operation: item.operation, Direction: item.direction, Cache: item.cache, Output: item.output, Size: item.size, NSPerOperation: median, Iterations: iterations[item], Workers: item.workers, Count: len(values)})
	}
	sort.Slice(rows, func(left, right int) bool {
		if rows[left].Operation != rows[right].Operation {
			return rows[left].Operation < rows[right].Operation
		}
		if rows[left].Size != rows[right].Size {
			return rows[left].Size < rows[right].Size
		}
		return rows[left].Workers < rows[right].Workers
	})
	return rows
}

func escapeCell(value string) string {
	return strings.ReplaceAll(strings.ReplaceAll(value, "|", "\\|"), "\n", " ")
}
