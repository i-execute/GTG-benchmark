package bench

import (
	"os"
	"path/filepath"
	"testing"
)

func TestWorkerThroughputUsesPerWorkerIterations(t *testing.T) {
	report := Report{Samples: []Sample{{Library: "GTG", Operation: "AES-256-IGE", Direction: Encrypt, Cache: Hot, Output: OutputAllocated, Size: 1024 * 1024, Order: "baseline", Iterations: 3, Workers: 2, ElapsedNS: 2_000_000_000}}}
	if got := workerThroughput(report); got != 3 {
		t.Fatalf("throughput=%f want=3", got)
	}
}

func TestWorkerMemoryCredibility(t *testing.T) {
	report := Report{Samples: []Sample{{Library: "GTG", Operation: "AES-256-IGE", Size: 64 * 1024 * 1024, Workers: 2}}}
	required := workerMemoryRequirement(report, 2)
	if required == 0 {
		t.Fatal("working-set estimate is empty")
	}
	if workerMemoryCredible(required*2-1, required) {
		t.Fatal("accepted insufficient memory")
	}
	if !workerMemoryCredible(required*2, required) {
		t.Fatal("rejected sufficient memory")
	}
}

func TestSuiteTaskPlan(t *testing.T) {
	tasks := suiteTasks(SuiteOptions{FastRuns: 20, IncludeFull: true, WorkerRepeats: 5, WorkerLevels: []int{1, 2}})
	fast := 0
	full := 0
	workers := map[int]int{}
	for _, task := range tasks {
		switch task.kind {
		case "fast":
			fast++
		case "full":
			full++
		case "workers":
			workers[task.workers]++
		}
	}
	if fast != 20 || full != 1 || workers[1] != 5 || workers[2] != 5 {
		t.Fatalf("tasks fast=%d full=%d workers=%v", fast, full, workers)
	}
}

func TestSuiteProtocolRejectsInsufficientCounts(t *testing.T) {
	if _, err := RunSuite(SuiteOptions{Output: t.TempDir() + "/suite", FastRuns: 1, IncludeFull: true, WorkerRepeats: 5, NoPython: true}); err == nil {
		t.Fatal("accepted fewer than 20 fast reports")
	}
	if _, err := RunSuite(SuiteOptions{Output: t.TempDir() + "/suite", FastRuns: 20, IncludeFull: true, WorkerRepeats: 1, NoPython: true}); err == nil {
		t.Fatal("accepted fewer than five worker repetitions")
	}
}

func TestSuiteRequiresEmptyOutput(t *testing.T) {
	directory := t.TempDir()
	if err := os.WriteFile(filepath.Join(directory, "present"), []byte("x"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := createEmptyDirectory(directory); err == nil {
		t.Fatal("accepted a non-empty suite directory")
	}
}
