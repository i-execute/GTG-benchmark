package bench

import (
	"errors"
	"math"
	"time"
)

func timerResolution() time.Duration {
	previous := monotonicNow()
	best := time.Duration(0)
	for index := 0; index < 200000; index++ {
		next := monotonicNow()
		delta := time.Duration(monotonicElapsed(previous, next))
		if delta > 0 && (best == 0 || delta < best) {
			best = delta
		}
		previous = next
	}
	if best <= 0 {
		return time.Millisecond
	}
	return best
}

func measurementTarget(mode Mode, resolution time.Duration) time.Duration {
	target := 5 * time.Millisecond
	if mode == Full {
		target = 100 * time.Millisecond
	}
	if resolution <= 0 {
		return target
	}
	minimum := resolution * 1000
	if minimum > target {
		return minimum
	}
	return target
}

func calibratedIterations(mode Mode, resolution time.Duration, measure func(int) (int64, error)) (int, error) {
	target := measurementTarget(mode, resolution)
	iterations := 1
	for {
		elapsed, err := measure(iterations)
		if err != nil {
			return 0, err
		}
		if elapsed >= target.Nanoseconds() {
			return iterations, nil
		}
		if iterations >= math.MaxInt/2 {
			return 0, errors.New("duration target is unreachable before iteration overflow")
		}
		if elapsed > 0 {
			next64 := (target.Nanoseconds() + elapsed - 1) / elapsed * int64(iterations)
			if next64 > int64(iterations) && next64 <= int64(math.MaxInt) {
				iterations = int(next64)
				continue
			}
		}
		iterations *= 2
	}
}
