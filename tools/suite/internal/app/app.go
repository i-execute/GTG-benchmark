package app

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/i-execute/GTG-benchmark/tools/suite/internal/bench"
)

type Config struct {
	Mode         bench.Mode
	NoPython     bool
	Workers      int
	JSONPath     string
	MarkdownPath string
	ReportDir    string
	Plain        bool
	Interactive  bool
	Context      context.Context
	ResumePath   string
	ToolVersion  string
	Command      []string
}

func Run(config Config, input io.Reader, output io.Writer) (bench.Report, error) {
	reader := bufio.NewReader(input)
	if config.Interactive {
		choice, err := menu(reader, output, config.Plain)
		if err != nil {
			return bench.Report{}, err
		}
		if choice == "q" {
			return bench.Report{}, nil
		}
		if choice == "f" {
			config.Mode = bench.Full
		}
		if choice == "e" {
			showEnvironment(output, bench.DetectEnvironment(), config.Plain)
			choice, err = menu(reader, output, config.Plain)
			if err != nil {
				return bench.Report{}, err
			}
			if choice == "q" {
				return bench.Report{}, nil
			}
			if choice == "f" {
				config.Mode = bench.Full
			}
		}
	}
	var resume *bench.Report
	if config.ResumePath != "" {
		loaded, err := bench.ReadJSON(config.ResumePath)
		if err != nil {
			return bench.Report{}, err
		}
		if !loaded.PairingGuaranteed {
			return bench.Report{}, fmt.Errorf("refusing to resume legacy report %q: pairing not guaranteed; it will not be overwritten", config.ResumePath)
		}
		resume = &loaded
		if config.Mode == "" {
			config.Mode = loaded.Mode
		}
		if config.Workers == 0 {
			config.Workers = loaded.Workers
		}
	}
	if config.Mode == "" {
		config.Mode = bench.Fast
	}
	directory := config.ReportDir
	if directory == "" {
		if config.ResumePath != "" {
			directory = filepath.Dir(config.ResumePath)
		} else {
			directory = filepath.Join("reports", time.Now().UTC().Format("20060102-150405Z"))
		}
	}
	jsonPath := config.JSONPath
	if jsonPath == "" {
		if config.ResumePath != "" {
			jsonPath = config.ResumePath
		} else {
			jsonPath = filepath.Join(directory, "report.json")
		}
	}
	markdownPath := config.MarkdownPath
	if markdownPath == "" {
		markdownPath = filepath.Join(directory, "report.md")
	}
	csvPath := filepath.Join(filepath.Dir(jsonPath), "samples.csv")
	progress := func(message string) {
		if config.Plain {
			fmt.Fprintln(output, "[run]", message)
			return
		}
		fmt.Fprintf(output, "\r\033[2K\033[38;5;81m›\033[0m %s", message)
	}
	checkpoint := func(partial bench.Report) error {
		return bench.WriteJSON(jsonPath, partial)
	}
	report, runErr := bench.Run(bench.Options{Mode: config.Mode, NoPython: config.NoPython, Workers: config.Workers, Progress: progress, Context: config.Context, Resume: resume, Checkpoint: checkpoint, ToolVersion: config.ToolVersion, Command: config.Command})
	if !config.Plain {
		fmt.Fprintln(output)
	}
	if err := bench.WriteJSON(jsonPath, report); err != nil {
		return report, err
	}
	if err := bench.WriteMarkdown(markdownPath, report); err != nil {
		return report, err
	}
	if err := bench.WriteCSV(csvPath, report); err != nil {
		return report, err
	}
	if runErr != nil {
		fmt.Fprintln(output, "Partial report saved. Resume with --resume", jsonPath)
		return report, runErr
	}
	showReport(output, report, jsonPath, markdownPath, csvPath, config.Plain)
	return report, nil
}

func menu(input *bufio.Reader, output io.Writer, plain bool) (string, error) {
	env := bench.DetectEnvironment()
	if plain {
		fmt.Fprintln(output, "bench-suite")
		fmt.Fprintf(output, "System: %s/%s, %d logical CPUs, %s\n", env.OS, env.Arch, env.CPUs, env.Virtualization)
		fmt.Fprintln(output, "1) Fast AES-256-IGE and MTProto Seal/Open run")
		fmt.Fprintln(output, "2) Full paired comparison")
		fmt.Fprintln(output, "3) Environment details")
		fmt.Fprintln(output, "q) Quit")
	} else {
		fmt.Fprint(output, "\033[2J\033[H")
		fmt.Fprintln(output, "\033[1;38;5;81m╭──────────────────────────────────────────────────────────────────────╮\033[0m")
		fmt.Fprintln(output, "\033[1;38;5;81m│  bench-suite\033[0m  \033[38;5;245mAES-256-IGE local comparison lab                       \033[1;38;5;81m│\033[0m")
		fmt.Fprintln(output, "\033[1;38;5;81m╰──────────────────────────────────────────────────────────────────────╯\033[0m")
		fmt.Fprintf(output, "  \033[38;5;110m%s/%s\033[0m  ·  \033[38;5;110m%d CPUs\033[0m  ·  \033[38;5;110m%s\033[0m\n\n", env.OS, env.Arch, env.CPUs, env.Acceleration)
		fmt.Fprintln(output, "  \033[1;38;5;42m1\033[0m  Fast comparison     AES-256-IGE plus MTProto Seal/Open")
		fmt.Fprintln(output, "  \033[1;38;5;42m2\033[0m  Full comparison     16 B to 64 MiB, paired hot and cold AES")
		fmt.Fprintln(output, "  \033[1;38;5;42m3\033[0m  Environment         CPU, load, power, virtualization")
		fmt.Fprintln(output, "  \033[1;38;5;245mq\033[0m  Quit")
	}
	fmt.Fprint(output, "\n  Select: ")
	line, err := input.ReadString('\n')
	if err != nil && len(line) == 0 {
		return "", err
	}
	switch strings.TrimSpace(strings.ToLower(line)) {
	case "1", "", "fast":
		return "s", nil
	case "2", "full":
		return "f", nil
	case "3", "env", "environment":
		return "e", nil
	case "q", "quit", "exit":
		return "q", nil
	default:
		return "s", nil
	}
}

func showEnvironment(output io.Writer, env bench.Environment, plain bool) {
	if plain {
		fmt.Fprintln(output, "Environment")
	} else {
		fmt.Fprintln(output, "\n\033[1;38;5;81mEnvironment\033[0m")
	}
	fmt.Fprintf(output, "  OS / architecture: %s / %s\n", env.OS, env.Arch)
	fmt.Fprintf(output, "  Go runtime:        %s\n", env.GoVersion)
	fmt.Fprintf(output, "  CPU:               %s\n", env.CPUModel)
	fmt.Fprintf(output, "  Physical cores:    %s\n", env.PhysicalCores)
	fmt.Fprintf(output, "  Threads:           %s\n", env.Threads)
	fmt.Fprintf(output, "  CPU frequency:     %s Hz\n", env.CPUFrequency)
	fmt.Fprintf(output, "  Caches:            %s\n", env.CacheSizes)
	fmt.Fprintf(output, "  Memory:            %s bytes\n", env.Memory)
	fmt.Fprintf(output, "  OS version:        %s\n", env.OSVersion)
	fmt.Fprintf(output, "  Timer resolution:  %s\n", strconv.FormatInt(env.TimerResolutionNS, 10)+" ns")
	fmt.Fprintf(output, "  AES/SHA:           %s / %s\n", env.AES, env.SHA)
	fmt.Fprintf(output, "  AVX2/AVX-512/VAES: %s / %s / %s\n", env.AVX2, env.AVX512, env.VAES)
	fmt.Fprintf(output, "  Virtualization:    %s\n", env.Virtualization)
	fmt.Fprintf(output, "  WSL:               %s\n", env.WSL)
	fmt.Fprintf(output, "  Power plan:        %s\n", env.PowerPlan)
	fmt.Fprintf(output, "  Battery:           %s\n", env.Battery)
	fmt.Fprintf(output, "  Load:              %s\n\n", env.Load)
}

func showReport(output io.Writer, report bench.Report, jsonPath, markdownPath, csvPath string, plain bool) {
	if plain {
		fmt.Fprintf(output, "Results (%d worker(s))\n", report.Workers)
	} else {
		fmt.Fprintln(output, "\033[1;38;5;42m✓ Local run complete\033[0m")
	}
	for _, result := range report.Pairs {
		flags := strings.Trim(strings.Join([]string{result.Noise, result.Drift}, "; "), "; ")
		fmt.Fprintf(output, "  %-8s %-7s %7d B  ratio %.4f  CI [%.4f, %.4f]  %s", result.Library, result.Direction, result.Size, result.GeometricMean, result.CILow, result.CIHigh, result.Verdict)
		if flags != "" {
			fmt.Fprintf(output, "  [%s]", flags)
		}
		fmt.Fprintln(output)
	}
	if len(report.Pairs) == 0 {
		fmt.Fprintln(output, "  GTG-only samples were retained. No qualified Python comparator was available.")
	}
	for _, warning := range report.Warnings {
		fmt.Fprintln(output, "  Warning:", warning)
	}
	fmt.Fprintln(output, "\n  Raw samples:", csvPath)
	fmt.Fprintln(output, "  JSON report:", jsonPath)
	fmt.Fprintln(output, "  Markdown:", markdownPath)
	fmt.Fprintln(output, "  Note: end-to-end public call costs cross different Go and CPython call boundaries; use size-regression slopes for bulk-throughput interpretation.")
}

func DefaultReportDir() string {
	return filepath.Join("reports", time.Now().UTC().Format("20060102-150405Z"))
}

func StandardInput() io.Reader {
	return os.Stdin
}
