//go:build !windows

package bench

import "time"

func monotonicNow() int64 {
	return time.Now().UnixNano()
}

func monotonicElapsed(start, end int64) int64 {
	return end - start
}
