package bench

import (
	"math"
	"testing"
)

func TestWorkerThroughputUsesAggregateFloatProduct(t *testing.T) {
	report := Report{Samples: []Sample{{Library: "GTG", Operation: "AES-256-IGE", Direction: Encrypt, Cache: Hot, Size: 1024 * 1024, Order: "baseline", Iterations: math.MaxInt/2 + 1, Workers: 2, ElapsedNS: 1_000_000_000}}}
	got := workerThroughput(report)
	want := float64(1024*1024) * float64(math.MaxInt/2+1) * 2 / (1024 * 1024)
	if got != want || got <= 0 || math.IsInf(got, 0) || math.IsNaN(got) {
		t.Fatalf("throughput=%g want=%g", got, want)
	}
}
