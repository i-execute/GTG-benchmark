package bench

import (
	"os"
	"strings"
	"testing"
	"time"
)

func TestVerifyCSVRebuildAndDetectsPairTargetCorruption(t *testing.T) {
	report := syntheticCompleteReport()
	directory := t.TempDir()
	if err := WriteJSON(directory+"/report.json", report); err != nil {
		t.Fatal(err)
	}
	if err := WriteCSV(directory+"/samples.csv", report); err != nil {
		t.Fatal(err)
	}
	result, err := Verify(directory)
	if err != nil || result.Reports != 1 {
		t.Fatalf("verify = %#v, %v", result, err)
	}
	fromCSV, err := ReadCSV(directory + "/samples.csv")
	if err != nil {
		t.Fatal(err)
	}
	if err := verifyPairResults(report.Pairs, rebuildPairs(fromCSV.Samples)); err != nil {
		t.Fatal(err)
	}
	for index := range report.Samples {
		if report.Samples[index].PairTarget != "" && report.Samples[index].Library == "GTG" {
			report.Samples[index].PairTarget = "corrupt"
			break
		}
	}
	report.Pairs = rebuildPairs(report.Samples)
	if err := WriteJSON(directory+"/report.json", report); err != nil {
		t.Fatal(err)
	}
	if err := WriteCSV(directory+"/samples.csv", report); err != nil {
		t.Fatal(err)
	}
	if _, err := Verify(directory); err == nil || !strings.Contains(err.Error(), "incomplete pair") {
		t.Fatalf("corrupt pair target error = %v", err)
	}
}

func TestVerifyRejectsDurationTargetViolation(t *testing.T) {
	report := syntheticCompleteReport()
	report.Samples[0].TargetNS = 1000
	report.Samples[0].DurationQualified = false
	directory := t.TempDir()
	if err := WriteJSON(directory+"/report.json", report); err != nil {
		t.Fatal(err)
	}
	if _, err := Verify(directory); err == nil || !strings.Contains(err.Error(), "duration target violation") || !strings.Contains(err.Error(), "100.00%") {
		t.Fatalf("duration error = %v", err)
	}
}

func TestReadLegacyJSONMarksPairingUnavailable(t *testing.T) {
	directory := t.TempDir()
	path := directory + "/report.json"
	if err := os.WriteFile(path, []byte(`{"schema":"gtg-bench/v1","mode":"fast","workers":1}`), 0600); err != nil {
		t.Fatal(err)
	}
	report, err := ReadJSON(path)
	if err != nil || report.PairingGuaranteed || report.ReportFormat != "gtg-bench/v1" {
		t.Fatalf("legacy report = %#v, %v", report, err)
	}
}

func TestReadCSVWithoutJSON(t *testing.T) {
	report := syntheticCompleteReport()
	directory := t.TempDir()
	if err := WriteCSV(directory+"/samples.csv", report); err != nil {
		t.Fatal(err)
	}
	loaded, err := ReadCSV(directory + "/samples.csv")
	if err != nil {
		t.Fatal(err)
	}
	if len(loaded.Samples) != 720 || len(rebuildPairs(loaded.Samples)) != len(report.Pairs) {
		t.Fatalf("CSV rebuild samples=%d pairs=%d", len(loaded.Samples), len(rebuildPairs(loaded.Samples)))
	}
	if result, err := Verify(directory); err != nil || result.Reports != 1 {
		t.Fatalf("CSV verify result=%#v error=%v", result, err)
	}
}

func syntheticCompleteReport() Report {
	started := time.Unix(1700000000, 0).UTC()
	report := Report{Schema: "gtg-bench/v2", ReportFormat: "gtg-bench/v2", PairingGuaranteed: true, Started: started, Finished: started.Add(time.Second), Mode: Fast, Workers: 1, Provenance: Provenance{Commit: "unavailable", ToolVersion: "test", GTGTag: "v0.1.0", GoVersion: "go test", PythonVersion: "unavailable", Libraries: []LibraryProvenance{{Name: "GTG", Version: "v0.1.0", Source: "Go module", Compiler: "gc", Flags: "unavailable", Execution: "Go goroutines"}}, Command: []string{"gtg-bench", "test"}, Mode: Fast, EnvironmentFlags: map[string]string{"GOGC": "unavailable"}, OS: "linux", Kernel: "unavailable", Architecture: "amd64", Virtualization: "test", WSL: "not detected", Started: started, Finished: started.Add(time.Second), ExecutableSHA256: "unavailable"}}
	at := started
	appendSample := func(sample Sample) {
		at = at.Add(time.Nanosecond)
		sample.At = at
		sample.Iterations = 1
		sample.Workers = 1
		sample.Checksum = 1
		report.Samples = append(report.Samples, sample)
	}
	for _, size := range sizesFor(Fast) {
		for _, direction := range []Direction{Encrypt, Decrypt} {
			for round := 0; round < 4; round++ {
				appendSample(Sample{Library: "GTG", Operation: "AES-256-IGE", Direction: direction, Cache: Hot, Size: size, Round: round, Order: "baseline", ElapsedNS: 100})
			}
			for _, target := range []string{"alpha", "beta", "gamma"} {
				for round := 0; round < 4; round++ {
					order := "ABBA"
					sides := []string{"GTG", target, target, "GTG"}
					if round%2 == 1 {
						order = "BAAB"
						sides = []string{target, "GTG", "GTG", target}
					}
					for position, side := range sides {
						elapsed := int64(100)
						if side == "GTG" {
							elapsed = 80
						}
						appendSample(Sample{Library: side, PairTarget: target, Operation: "AES-256-IGE", Direction: direction, Cache: Hot, Size: size, Round: round, Position: position + 1, Order: order, ElapsedNS: elapsed})
					}
				}
			}
		}
		for _, direction := range []Direction{Encrypt, Decrypt} {
			for round := 0; round < 4; round++ {
				appendSample(Sample{Library: "GTG", Operation: "AES-256-IGE caller buffer", Direction: direction, Cache: Hot, Output: OutputCallerBuffer, Size: size, Round: round, Order: "caller-buffer", ElapsedNS: 100})
			}
		}
		for _, direction := range []Direction{Encrypt, Decrypt} {
			for round := 0; round < 4; round++ {
				operation := "MTProto Seal"
				if direction == Decrypt {
					operation = "MTProto Open"
				}
				appendSample(Sample{Library: "GTG", Operation: operation, Direction: direction, Cache: Hot, Size: size, Round: round, Order: "mtproto", ElapsedNS: 100})
			}
		}
	}
	report.Pairs = rebuildPairs(report.Samples)
	return report
}
