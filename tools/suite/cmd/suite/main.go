package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/i-execute/GTG-benchmark/tools/suite/internal/app"
	"github.com/i-execute/GTG-benchmark/tools/suite/internal/bench"
)

var version = "0.0.1-dev"

func main() {
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "verify":
			runVerify(os.Args[2:])
			return
		case "suite":
			runSuite(os.Args[2:])
			return
		case "kernels":
			runKernels(os.Args[2:])
			return
		}
	}
	runBenchmark(os.Args[1:])
}

func runBenchmark(arguments []string) {
	flags := flag.NewFlagSet("gtg-bench", flag.ExitOnError)
	fast := flags.Bool("fast", false, "run focused hot-cache comparison")
	full := flags.Bool("full", false, "run 16 B to 64 MiB hot/cold comparison")
	noPython := flags.Bool("no-python", false, "do not initialize Python comparators")
	workers := flags.Int("workers", 1, "GTG AES-IGE workers; values above one run GTG-only parallel samples")
	jsonPath := flags.String("json", "", "write JSON report to path")
	markdownPath := flags.String("markdown", "", "write Markdown report to path")
	reportDir := flags.String("report-dir", "", "directory for default reports")
	resumePath := flags.String("resume", "", "resume a partial JSON report in place")
	plain := flags.Bool("plain", false, "disable terminal styling")
	environment := flags.Bool("env", false, "print environment and exit")
	clean := flags.Bool("clean", false, "remove bench-suite cache and exit")
	showVersion := flags.Bool("version", false, "print version and exit")
	_ = flags.Parse(arguments)
	if *showVersion {
		fmt.Println(version)
		return
	}
	if *workers < 1 {
		fail(fmt.Errorf("workers must be positive"))
	}
	if *clean {
		root := cacheRoot()
		if err := os.RemoveAll(root); err != nil {
			fail(err)
		}
		fmt.Println("Removed", root)
		return
	}
	if *environment {
		showEnvironment(bench.DetectEnvironment())
		return
	}
	mode := bench.Mode("")
	interactive := true
	if *fast {
		mode = bench.Fast
		interactive = false
	}
	if *full {
		mode = bench.Full
		interactive = false
	}
	if *resumePath != "" {
		interactive = false
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	_, err := app.Run(app.Config{Mode: mode, NoPython: *noPython, Workers: *workers, JSONPath: *jsonPath, MarkdownPath: *markdownPath, ReportDir: *reportDir, Plain: *plain, Interactive: interactive, Context: ctx, ResumePath: *resumePath, ToolVersion: version, Command: append([]string(nil), os.Args...)}, os.Stdin, os.Stdout)
	if err != nil {
		fail(err)
	}
}

func runVerify(arguments []string) {
	flags := flag.NewFlagSet("gtg-bench verify", flag.ExitOnError)
	_ = flags.Parse(arguments)
	if flags.NArg() != 1 {
		fail(fmt.Errorf("usage: gtg-bench verify <directory-or-archive>"))
	}
	result, err := bench.Verify(flags.Arg(0))
	if err != nil {
		fail(err)
	}
	fmt.Printf("verify: reports=%d legacy=%d\n", result.Reports, result.Legacy)
	for _, warning := range result.Warnings {
		fmt.Println("warning:", warning)
	}
}

func runSuite(arguments []string) {
	flags := flag.NewFlagSet("gtg-bench suite", flag.ExitOnError)
	output := flags.String("out", "", "new suite output directory")
	fastRuns := flags.Int("fast-runs", 20, "number of fast reports")
	workerRepeats := flags.Int("worker-repeats", 5, "repetitions for each worker level")
	noPython := flags.Bool("no-python", false, "do not initialize Python comparators")
	resume := flags.Bool("resume", false, "resume an interrupted suite output directory")
	reduced := flags.Bool("reduced", false, "run one fast report and one repetition per worker level")
	_ = flags.Parse(arguments)
	if *output == "" {
		fail(fmt.Errorf("suite requires --out"))
	}
	if *reduced {
		*fastRuns = 1
		*workerRepeats = 1
	}
	manifest, err := bench.RunSuite(bench.SuiteOptions{Output: *output, FastRuns: *fastRuns, IncludeFull: true, WorkerRepeats: *workerRepeats, NoPython: *noPython, Resume: *resume, Reduced: *reduced, Command: append([]string(nil), os.Args...), ToolVersion: version, Progress: func(message string) { fmt.Println("[suite]", message) }})
	if err != nil {
		fail(err)
	}
	fmt.Printf("suite: %s\n", manifest.Verification)
	for _, warning := range manifest.Warnings {
		fmt.Println("warning:", warning)
	}
}

func runKernels(arguments []string) {
	flags := flag.NewFlagSet("gtg-bench kernels", flag.ExitOnError)
	gtgDir := flags.String("gtg-dir", "", "path to a GTG source checkout")
	output := flags.String("out", "kernels.json", "write kernel JSON report to path")
	rounds := flags.Int("rounds", 20, "A/B/A/B rounds per candidate pair")
	benchTime := flags.String("benchtime", "100ms", "Go benchmark duration for each invocation")
	_ = flags.Parse(arguments)
	if *rounds < 1 {
		fail(fmt.Errorf("rounds must be positive"))
	}
	report, err := bench.RunKernels(bench.KernelOptions{GTGDir: *gtgDir, Output: *output, Rounds: *rounds, BenchTime: *benchTime, Progress: func(message string) { fmt.Println("[kernels]", message) }})
	if err != nil {
		fail(err)
	}
	fmt.Print(bench.KernelTable(report))
	fmt.Println("kernel JSON:", *output)
}

func showEnvironment(env bench.Environment) {
	for _, item := range [][2]string{{"OS", env.OS}, {"OS version", env.OSVersion}, {"Architecture", env.Arch}, {"Go", env.GoVersion}, {"CPU", env.CPUModel}, {"Physical cores", env.PhysicalCores}, {"Threads", env.Threads}, {"CPU frequency", env.CPUFrequency}, {"Caches", env.CacheSizes}, {"Memory", env.Memory}, {"Timer resolution", fmt.Sprintf("%d ns", env.TimerResolutionNS)}, {"AES", env.AES}, {"SHA", env.SHA}, {"AVX2", env.AVX2}, {"AVX-512", env.AVX512}, {"VAES", env.VAES}, {"Virtualization", env.Virtualization}, {"WSL", env.WSL}, {"Power plan", env.PowerPlan}, {"Battery", env.Battery}, {"Load", env.Load}} {
		fmt.Printf("%s: %s\n", item[0], item[1])
	}
	for _, warning := range env.Warnings {
		fmt.Println("Warning:", warning)
	}
}

func cacheRoot() string {
	if value := os.Getenv("GTGBENCH_CACHE"); value != "" {
		return value
	}
	if runtime.GOOS == "darwin" {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, "Library", "Caches", "gtg-bench")
		}
	}
	if runtime.GOOS == "windows" {
		if value := os.Getenv("LOCALAPPDATA"); value != "" {
			return filepath.Join(value, "gtg-bench")
		}
	}
	if value := os.Getenv("XDG_CACHE_HOME"); value != "" {
		return filepath.Join(value, "gtg-bench")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return filepath.Join(os.TempDir(), "gtg-bench")
	}
	return filepath.Join(home, ".cache", "gtg-bench")
}

func fail(err error) {
	message := strings.TrimSpace(err.Error())
	fmt.Fprintln(os.Stderr, "gtg-bench:", message)
	os.Exit(1)
}
