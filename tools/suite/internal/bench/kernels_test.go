package bench

import (
	"strings"
	"testing"
)

func TestParseKernelBench(t *testing.T) {
	output := []byte("BenchmarkIGEKernelDispatch/Encrypt/aesni-folded/4096B-2  1000  3210 ns/op\nBenchmarkIGEKernelDispatch/Decrypt/aesni-folded/4096B-2  1000  3456.5 ns/op\n")
	rows, selected := parseKernelBench(output)
	if selected != "aesni-folded" || len(rows) != 2 || rows[0].Operation != "encrypt" || rows[1].Size != 4096 || rows[1].NSPerOp != 3456.5 {
		t.Fatalf("rows=%#v selected=%q", rows, selected)
	}
}

func TestSummarizeKernelsFindsIntervalsAndFastest(t *testing.T) {
	rows := map[string][]kernelMeasurement{
		"purego":       {{Operation: "encrypt", Kernel: "purego", Size: 16, NSPerOp: 20}, {Operation: "encrypt", Kernel: "purego", Size: 16, NSPerOp: 22}},
		"aesni-folded": {{Operation: "encrypt", Kernel: "aesni-folded", Size: 16, NSPerOp: 10}, {Operation: "encrypt", Kernel: "aesni-folded", Size: 16, NSPerOp: 12}},
	}
	results := summarizeKernels(rows)
	if len(results) != 2 {
		t.Fatalf("results=%#v", results)
	}
	fastest := fastestKernels("test CPU", results)
	if len(fastest) != 1 || fastest[0].Kernel != "aesni-folded" || fastest[0].MedianNS != 11 {
		t.Fatalf("fastest=%#v", fastest)
	}
	table := KernelTable(KernelReport{Environment: Environment{CPUModel: "test CPU"}, Results: results, Fastest: fastest})
	if !strings.Contains(table, "95% interval") || !strings.Contains(table, "aesni-folded") {
		t.Fatalf("table=%q", table)
	}
}

func TestKernelGTGDirRequiresSource(t *testing.T) {
	if _, err := kernelGTGDir(t.TempDir()); err == nil {
		t.Fatal("accepted directory without go.mod")
	}
}
