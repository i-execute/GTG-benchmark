//go:build windows

package bench

import (
	"sync"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	kernel32                  = windows.NewLazySystemDLL("kernel32.dll")
	queryPerformanceCounter   = kernel32.NewProc("QueryPerformanceCounter")
	queryPerformanceFrequency = kernel32.NewProc("QueryPerformanceFrequency")
	counterFrequency          struct {
		once  sync.Once
		value int64
	}
)

func monotonicNow() int64 {
	var value int64
	result, _, _ := queryPerformanceCounter.Call(uintptr(unsafe.Pointer(&value)))
	if result == 0 {
		return 0
	}
	return value
}

func monotonicElapsed(start, end int64) int64 {
	counterFrequency.once.Do(func() {
		var value int64
		result, _, _ := queryPerformanceFrequency.Call(uintptr(unsafe.Pointer(&value)))
		if result != 0 && value > 0 {
			counterFrequency.value = value
		}
	})
	if start == 0 || end < start || counterFrequency.value == 0 {
		return 0
	}
	return (end - start) * 1000000000 / counterFrequency.value
}
