//go:build !windows

package harness

import (
	"runtime"
	"syscall"
)

func peakRSSMiB() float64 {
	var ru syscall.Rusage
	if err := syscall.Getrusage(syscall.RUSAGE_SELF, &ru); err == nil && ru.Maxrss > 0 {
		if runtime.GOOS == "darwin" {
			return float64(ru.Maxrss) / (1024 * 1024)
		}
		return float64(ru.Maxrss) / 1024.0
	}
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	return float64(m.Sys) / (1024 * 1024)
}
