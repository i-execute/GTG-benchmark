package bench

import (
	"bytes"
	"context"
	"fmt"
	"math"
	"math/rand/v2"
	"runtime"
	"sort"
	"sync"
	"time"

	"github.com/i-execute/GTG/ige"
	"github.com/i-execute/GTG/mtproto"
)

var libraries = []string{"GoyGram", "TgCrypto", "cryptg"}

func Run(options Options) (report Report, err error) {
	ctx := options.Context
	if ctx == nil {
		ctx = context.Background()
	}
	started := time.Now().UTC()
	resolution := timerResolution()
	mode := options.Mode
	if mode != Full {
		mode = Fast
	}
	workers := options.Workers
	if workers < 1 {
		workers = 1
	}
	environment := DetectEnvironment()
	rounds := roundsFor(mode)
	report = Report{
		Schema:            "gtg-bench/v2",
		ReportFormat:      "gtg-bench/v2",
		PairingGuaranteed: true,
		Started:           started,
		Mode:              mode,
		Rounds:            rounds,
		FastApproximate:   mode == Fast,
		Workers:           workers,
		Environment:       environment,
		Provenance:        collectProvenance(started, mode, environment, options),
		Methodology:       "AES-256-IGE and MTProto Seal/Open. Comparator pairs use newly allocated exact-size output on both sides and alternate ABBA and BAAB in single-worker mode. GTG caller-buffer measurements are retained separately and are not comparable by API shape. Every retained sample is extended to the mode duration target; samples below target are marked and excluded from paired verdicts. Ratios use ns/op.",
	}
	defer func() {
		report.Finished = time.Now().UTC()
		finalizeProvenance(&report.Provenance, report.Finished, report.Qualifications)
	}()
	if workers > 1 {
		options.NoPython = true
		report.Warnings = append(report.Warnings, "parallel worker mode records GTG-only samples; cross-runtime comparator pairs are disabled")
		report.Warnings = append(report.Warnings, "single worker-level run is raw data only; use suite worker repetitions for scaling conclusions")
	}
	if options.Resume != nil {
		if options.Resume.ReportFormat != report.ReportFormat || !options.Resume.PairingGuaranteed {
			return report, fmt.Errorf("resume report does not guarantee paired target identity")
		}
		if options.Resume.Schema != report.Schema || options.Resume.Mode != report.Mode || options.Resume.Workers != report.Workers {
			return report, fmt.Errorf("resume report schema, mode, or worker count does not match this run")
		}
		report.Started = options.Resume.Started
		report.Provenance.Started = report.Started
		report.Samples = append(report.Samples, options.Resume.Samples...)
		report.Resumed = true
		report.ResumeCount = options.Resume.ResumeCount + 1
		report.Warnings = append(report.Warnings, "resumed run retained prior raw samples; new samples use the current environment metadata")
	}
	if err := checkpoint(ctx, options, report); err != nil {
		return report, err
	}
	if options.Progress != nil {
		options.Progress("Qualifying GTG AES-256-IGE")
	}
	key := pattern(32, 11)
	iv := pattern(32, 17)
	plain := pattern(64, 31)
	instance, err := ige.New(key)
	if err != nil {
		return report, err
	}
	ciphertext := make([]byte, len(plain))
	opened := make([]byte, len(plain))
	err = instance.Encrypt(ciphertext, plain, iv)
	if err == nil {
		err = instance.Decrypt(opened, ciphertext, iv)
	}
	gtgQualified := err == nil && bytes.Equal(opened, plain)
	if !gtgQualified && err == nil {
		err = fmt.Errorf("GTG reverse decryption mismatch")
	}
	report.Qualifications = append(report.Qualifications, Qualification{Library: "GTG", Available: err == nil, Qualified: gtgQualified, Version: "local Go module", Reason: errorText(err)})
	if err != nil {
		return report, err
	}
	defer instance.Destroy()
	var harness *pythonHarness
	qualified := map[string]bool{}
	qualificationIndex := map[string]int{}
	if options.NoPython {
		report.Warnings = append(report.Warnings, "Python comparators were disabled; this is a GTG-only run")
	} else {
		harness, err = preparePython(options.Progress)
		if err != nil {
			report.Warnings = append(report.Warnings, "Python comparators unavailable: "+err.Error()+". Continuing with GTG-only measurements.")
		} else {
			defer harness.close()
			mergeLibraryProvenance(&report.Provenance, harness.provenance)
			for _, library := range libraries {
				if options.Progress != nil {
					options.Progress("Qualifying " + library)
				}
				response, requestErr := harness.qualify(library)
				qualification := Qualification{Library: library, Available: response.Available, Qualified: false, Version: response.Version, Reason: response.Reason}
				if requestErr != nil {
					qualification.Reason = requestErr.Error()
				} else if response.OK {
					if response.CiphertextSHA256 != sha256Hex(ciphertext) {
						qualification.Reason = "ciphertext digest differs from GTG qualification vector"
					} else if response.PlaintextSHA256 != sha256Hex(plain) {
						qualification.Reason = "reverse-decryption digest differs from qualification plaintext"
					} else {
						qualification.Qualified = true
						qualified[library] = true
					}
				}
				qualificationIndex[library] = len(report.Qualifications)
				report.Qualifications = append(report.Qualifications, qualification)
			}
		}
	}
	if harness != nil {
		for _, library := range libraries {
			if !qualified[library] {
				continue
			}
			for _, size := range sizesFor(report.Mode) {
				reason := qualifySize(instance, harness, library, key, iv, size)
				if reason == "" {
					continue
				}
				qualified[library] = false
				index := qualificationIndex[library]
				report.Qualifications[index].Qualified = false
				report.Qualifications[index].Reason = reason
				break
			}
		}
	}
	for _, warning := range report.Environment.Warnings {
		report.Warnings = append(report.Warnings, warning)
	}
	sizes := sizesFor(report.Mode)
	caches := []CacheMode{Hot}
	if report.Mode == Full {
		caches = append(caches, Cold)
	}
	for _, size := range sizes {
		iterations := iterationsFor(size, report.Mode)
		if size >= 16 {
			calibrated, calibrationErr := calibratedIGEIterations(instance, key, iv, size, report.Mode, resolution, workers)
			if calibrationErr != nil {
				return report, calibrationErr
			}
			iterations = calibrated
		}
		for _, direction := range []Direction{Encrypt, Decrypt} {
			for _, cache := range caches {
				if options.Progress != nil {
					options.Progress(fmt.Sprintf("%s %s %s: %s", humanBytes(size), direction, cache, "GTG baseline"))
				}
				for round := 0; round < rounds; round++ {
					baseline := Sample{Library: "GTG", Operation: "AES-256-IGE", Direction: direction, Cache: cache, Output: OutputAllocated, Size: size, Round: round, Position: 0, Order: "baseline", Workers: workers}
					if !hasSample(report.Samples, baseline) {
						elapsed, checksum, actualIterations, runErr := qualifiedMeasurement(report.Mode, iterations, func(value int) (int64, uint64, error) {
							return measureGTGAllocated(instance, key, iv, size, direction, value, cache == Cold, round, workers)
						})
						if runErr != nil {
							return report, runErr
						}
						baseline.ElapsedNS = elapsed
						baseline.Iterations = actualIterations
						baseline.TargetNS = measurementTarget(report.Mode, 0).Nanoseconds()
						baseline.DurationQualified = elapsed >= baseline.TargetNS
						baseline.Checksum = checksum
						baseline.At = time.Now().UTC()
						report.Samples = append(report.Samples, baseline)
						if err := checkpoint(ctx, options, report); err != nil {
							return report, err
						}
					}
					if workers == 1 {
						caller := Sample{Library: "GTG", Operation: "AES-256-IGE caller buffer", Direction: direction, Cache: cache, Output: OutputCallerBuffer, Size: size, Round: round, Position: 0, Order: "caller-buffer", Workers: 1}
						if !hasSample(report.Samples, caller) {
							elapsed, checksum, actualIterations, runErr := qualifiedMeasurement(report.Mode, iterations, func(value int) (int64, uint64, error) {
								return measureGTG(instance, key, iv, size, direction, value, cache == Cold, round, 1)
							})
							if runErr != nil {
								return report, runErr
							}
							caller.ElapsedNS = elapsed
							caller.Iterations = actualIterations
							caller.TargetNS = measurementTarget(report.Mode, 0).Nanoseconds()
							caller.DurationQualified = elapsed >= caller.TargetNS
							caller.Checksum = checksum
							caller.At = time.Now().UTC()
							report.Samples = append(report.Samples, caller)
							if err := checkpoint(ctx, options, report); err != nil {
								return report, err
							}
						}
					}
				}
				for _, library := range libraries {
					if !qualified[library] || harness == nil {
						continue
					}
					if options.Progress != nil {
						options.Progress(fmt.Sprintf("%s %s %s: paired GTG / %s", humanBytes(size), direction, cache, library))
					}
					for round := 0; round < rounds; round++ {
						order := []string{"GTG", library, library, "GTG"}
						orderName := "ABBA"
						if round%2 == 1 {
							order = []string{library, "GTG", "GTG", library}
							orderName = "BAAB"
						}
						for position, side := range order {
							sample := Sample{Library: side, PairTarget: library, Operation: "AES-256-IGE", Direction: direction, Cache: cache, Output: OutputAllocated, Size: size, Round: round, Position: position + 1, Order: orderName, Workers: 1}
							if hasSample(report.Samples, sample) {
								continue
							}
							var elapsed int64
							var checksum uint64
							var actualIterations int
							var runErr error
							if side == "GTG" {
								elapsed, checksum, actualIterations, runErr = qualifiedMeasurement(report.Mode, iterations, func(value int) (int64, uint64, error) {
									return measureGTGAllocated(instance, key, iv, size, direction, value, cache == Cold, round*4+position, 1)
								})
							} else {
								elapsed, checksum, actualIterations, runErr = qualifiedMeasurement(report.Mode, iterations, func(value int) (int64, uint64, error) {
									response, requestErr := harness.measure(library, direction, size, value, cache == Cold)
									if requestErr != nil {
										return 0, 0, requestErr
									}
									if !response.OK {
										return 0, 0, fmt.Errorf("%s measurement: %s", library, response.Reason)
									}
									return response.ElapsedNS, response.Checksum, nil
								})
							}
							if runErr != nil {
								return report, runErr
							}
							sample.ElapsedNS = elapsed
							sample.Iterations = actualIterations
							sample.TargetNS = measurementTarget(report.Mode, 0).Nanoseconds()
							sample.DurationQualified = elapsed >= sample.TargetNS
							sample.Checksum = checksum
							sample.At = time.Now().UTC()
							report.Samples = append(report.Samples, sample)
							if err := checkpoint(ctx, options, report); err != nil {
								return report, err
							}
						}
					}
					report.Pairs = append(report.Pairs, analyzePair(report.Samples, library, direction, cache, size, rounds))
				}
			}
		}
	}
	if err := appendMTProtoSamples(ctx, &report, options, resolution); err != nil {
		return report, err
	}
	report.Pairs = rebuildPairs(report.Samples)
	report.Finished = time.Now().UTC()
	return report, nil
}

func calibratedIGEIterations(instance *ige.IGE, key, iv []byte, size int, mode Mode, resolution time.Duration, workers int) (int, error) {
	return calibratedIterations(mode, resolution, func(iterations int) (int64, error) {
		elapsed, _, err := measureGTGAllocated(instance, key, iv, size, Encrypt, iterations, false, 0, workers)
		return elapsed, err
	})
}

func qualifiedMeasurement(mode Mode, iterations int, measure func(int) (int64, uint64, error)) (int64, uint64, int, error) {
	target := measurementTarget(mode, 0).Nanoseconds()
	for {
		elapsed, checksum, err := measure(iterations)
		if err != nil {
			return 0, 0, 0, err
		}
		if elapsed >= target {
			return elapsed, checksum, iterations, nil
		}
		if iterations > int(^uint(0)>>1)/2 {
			return elapsed, checksum, iterations, nil
		}
		next := iterations * 2
		if elapsed > 0 {
			candidate := int((target+elapsed-1)/elapsed) * iterations
			if candidate > iterations {
				next = candidate
			}
		}
		iterations = next
	}
}

func appendMTProtoSamples(ctx context.Context, report *Report, options Options, resolution time.Duration) error {
	if report.Workers > 1 {
		report.Warnings = append(report.Warnings, "parallel worker mode currently measures AES-IGE only; MTProto Seal/Open rows require single-worker mode")
		return nil
	}
	key := pattern(256, 47)
	for _, size := range sizesFor(report.Mode) {
		if options.Progress != nil {
			options.Progress(fmt.Sprintf("%s MTProto Seal/Open", humanBytes(size)))
		}
		iterations := iterationsFor(size, report.Mode)
		if size >= 16 {
			calibrated, err := calibratedMTProtoIterations(key, size, report.Mode, resolution)
			if err != nil {
				return err
			}
			iterations = calibrated
		}
		for _, direction := range []Direction{Encrypt, Decrypt} {
			for round := 0; round < report.Rounds; round++ {
				operation := "MTProto Seal"
				if direction == Decrypt {
					operation = "MTProto Open"
				}
				sample := Sample{Library: "GTG", Operation: operation, Direction: direction, Cache: Hot, Output: OutputCallerBuffer, Size: size, Round: round, Position: 0, Order: "mtproto", Workers: report.Workers}
				if hasSample(report.Samples, sample) {
					continue
				}
				elapsed, checksum, actualIterations, err := qualifiedMeasurement(report.Mode, iterations, func(value int) (int64, uint64, error) {
					return measureMTProto(key, size, direction, value)
				})
				if err != nil {
					return err
				}
				sample.ElapsedNS = elapsed
				sample.Iterations = actualIterations
				sample.TargetNS = measurementTarget(report.Mode, 0).Nanoseconds()
				sample.DurationQualified = elapsed >= sample.TargetNS
				sample.Checksum = checksum
				sample.At = time.Now().UTC()
				report.Samples = append(report.Samples, sample)
				if err := checkpoint(ctx, options, *report); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func calibratedMTProtoIterations(key []byte, size int, mode Mode, resolution time.Duration) (int, error) {
	return calibratedIterations(mode, resolution, func(iterations int) (int64, error) {
		elapsed, _, err := measureMTProto(key, size, Encrypt, iterations)
		return elapsed, err
	})
}

func measureMTProto(key []byte, size int, direction Direction, iterations int) (int64, uint64, error) {
	box, err := mtproto.New(key)
	if err != nil {
		return 0, 0, err
	}
	defer box.Destroy()
	plaintext := pattern(size, 73)
	if remainder := len(plaintext) & 15; remainder != 0 {
		plaintext = append(plaintext, make([]byte, 16-remainder)...)
	}
	ciphertext := make([]byte, len(plaintext))
	messageKey, ciphertext, err := box.Seal(ciphertext[:0], plaintext, mtproto.ClientToServer)
	if err != nil {
		return 0, 0, err
	}
	start := monotonicNow()
	var checksum uint64
	for index := 0; index < iterations; index++ {
		if direction == Encrypt {
			messageKey, ciphertext, err = box.Seal(ciphertext[:0], plaintext, mtproto.ClientToServer)
			if err == nil {
				checksum ^= uint64(ciphertext[len(ciphertext)-1]) | uint64(messageKey[0])<<8
			}
		} else {
			opened, openErr := box.Open(plaintext[:0], messageKey[:], ciphertext, mtproto.ClientToServer)
			err = openErr
			if err == nil {
				checksum ^= uint64(opened[0]) | uint64(opened[len(opened)-1])<<8
			}
		}
		if err != nil {
			return 0, 0, err
		}
	}
	return monotonicElapsed(start, monotonicNow()), checksum, nil
}

func qualifySize(instance *ige.IGE, harness *pythonHarness, library string, key, iv []byte, size int) string {
	plain := pattern(size, 31)
	expected := make([]byte, size)
	opened := make([]byte, size)
	if err := instance.Encrypt(expected, plain, iv); err != nil {
		return err.Error()
	}
	if err := instance.Decrypt(opened, expected, iv); err != nil {
		return err.Error()
	}
	if !bytes.Equal(opened, plain) {
		return "GTG reverse qualification mismatch"
	}
	expectedDigest := sha256Hex(expected)
	plainDigest := sha256Hex(plain)
	clear(expected)
	clear(plain)
	expected = nil
	plain = nil
	if size >= 4*1024*1024 {
		runtime.GC()
	}
	response, err := harness.qualifySize(library, size)
	if err != nil {
		return err.Error()
	}
	if !response.OK {
		return response.Reason
	}
	if response.CiphertextSHA256 != expectedDigest {
		return fmt.Sprintf("ciphertext digest differs from GTG at %d bytes", size)
	}
	if response.PlaintextSHA256 != plainDigest {
		return fmt.Sprintf("reverse-decryption digest differs from GTG at %d bytes", size)
	}
	return ""
}

func measureGTG(instance *ige.IGE, key, iv []byte, size int, direction Direction, iterations int, cold bool, slot, workers int) (int64, uint64, error) {
	if workers <= 1 {
		return measureGTGOne(instance, key, iv, size, direction, iterations, cold, slot)
	}
	return measureGTGParallel(key, iv, size, direction, iterations, cold, slot, workers)
}

func measureGTGAllocated(instance *ige.IGE, key, iv []byte, size int, direction Direction, iterations int, cold bool, slot, workers int) (int64, uint64, error) {
	if workers > 1 {
		return measureGTG(instance, key, iv, size, direction, iterations, cold, slot, workers)
	}
	plain := pattern(size, 31)
	input := plain
	if direction == Decrypt {
		input = make([]byte, size)
		if err := instance.Encrypt(input, plain, iv); err != nil {
			return 0, 0, err
		}
		clear(plain)
		plain = nil
	}
	if cold {
		evict(size, slot)
	}
	start := monotonicNow()
	var checksum uint64
	for index := 0; index < iterations; index++ {
		output := make([]byte, size)
		var err error
		if direction == Encrypt {
			err = instance.Encrypt(output, input, iv)
		} else {
			err = instance.Decrypt(output, input, iv)
		}
		if err != nil {
			return 0, 0, err
		}
		checksum ^= uint64(output[0])<<8 | uint64(output[len(output)-1])
	}
	return monotonicElapsed(start, monotonicNow()), checksum, nil
}

func measureGTGOne(instance *ige.IGE, key, iv []byte, size int, direction Direction, iterations int, cold bool, slot int) (int64, uint64, error) {
	plain := pattern(size, 31)
	input := plain
	if direction == Decrypt {
		input = make([]byte, size)
		if err := instance.Encrypt(input, plain, iv); err != nil {
			return 0, 0, err
		}
		clear(plain)
		plain = nil
	}
	if cold {
		evict(size, slot)
		if size >= 4*1024*1024 {
			runtime.GC()
		}
	}
	output := make([]byte, size)
	start := monotonicNow()
	var checksum uint64
	for index := 0; index < iterations; index++ {
		var err error
		if direction == Encrypt {
			err = instance.Encrypt(output, input, iv)
		} else {
			err = instance.Decrypt(output, input, iv)
		}
		if err != nil {
			return 0, 0, err
		}
		checksum ^= uint64(output[0])<<8 | uint64(output[len(output)-1])
	}
	return monotonicElapsed(start, monotonicNow()), checksum, nil
}

func measureGTGParallel(key, iv []byte, size int, direction Direction, iterations int, cold bool, slot, workers int) (int64, uint64, error) {
	plain := pattern(size, 31)
	input := plain
	if direction == Decrypt {
		seed, err := ige.New(key)
		if err != nil {
			return 0, 0, err
		}
		input = make([]byte, size)
		err = seed.Encrypt(input, plain, iv)
		seed.Destroy()
		if err != nil {
			return 0, 0, err
		}
	}
	if cold {
		evict(size, slot)
	}
	instances := make([]*ige.IGE, workers)
	outputs := make([][]byte, workers)
	for index := range instances {
		instance, err := ige.New(key)
		if err != nil {
			for _, opened := range instances {
				if opened != nil {
					opened.Destroy()
				}
			}
			return 0, 0, err
		}
		instances[index] = instance
		outputs[index] = make([]byte, size)
	}
	defer func() {
		for _, instance := range instances {
			instance.Destroy()
		}
	}()
	start := make(chan struct{})
	errs := make(chan error, workers)
	checksums := make(chan uint64, workers)
	var group sync.WaitGroup
	group.Add(workers)
	for worker := 0; worker < workers; worker++ {
		worker := worker
		go func() {
			defer group.Done()
			<-start
			var checksum uint64
			for index := 0; index < iterations; index++ {
				var err error
				if direction == Encrypt {
					err = instances[worker].Encrypt(outputs[worker], input, iv)
				} else {
					err = instances[worker].Decrypt(outputs[worker], input, iv)
				}
				if err != nil {
					errs <- err
					return
				}
				checksum ^= uint64(outputs[worker][0])<<8 | uint64(outputs[worker][len(outputs[worker])-1])
			}
			checksums <- checksum
		}()
	}
	started := monotonicNow()
	close(start)
	group.Wait()
	elapsed := monotonicElapsed(started, monotonicNow())
	close(errs)
	for err := range errs {
		if err != nil {
			return 0, 0, err
		}
	}
	close(checksums)
	var checksum uint64
	for value := range checksums {
		checksum ^= value
	}
	return elapsed, checksum, nil
}

func evict(size, slot int) uint64 {
	length := 8 * 1024 * 1024
	if size > length {
		length = size
	}
	if length > 32*1024*1024 {
		length = 32 * 1024 * 1024
	}
	data := make([]byte, length)
	var value uint64
	for index := slot % 64; index < len(data); index += 64 {
		data[index] = byte(index*17 + 3)
		value ^= uint64(data[index]) + uint64(index)
	}
	return value
}

func pattern(length, salt int) []byte {
	data := make([]byte, length)
	for index := range data {
		data[index] = byte(index*131 + salt)
	}
	return data
}

func sizesFor(mode Mode) []int {
	if mode == Full {
		return []int{16, 32, 64, 128, 256, 512, 1024, 4 * 1024, 16 * 1024, 64 * 1024, 256 * 1024, 1024 * 1024, 4 * 1024 * 1024, 16 * 1024 * 1024, 64 * 1024 * 1024}
	}
	return []int{16, 64, 1024, 16 * 1024, 256 * 1024, 1024 * 1024}
}

func plannedSampleCount(mode Mode, targets, workers int) int {
	if workers < 1 {
		workers = 1
	}
	sizes := len(sizesFor(mode))
	rounds := roundsFor(mode)
	caches := 1
	if mode == Full {
		caches = 2
	}
	baseline := sizes * 2 * caches * rounds
	if workers > 1 {
		return baseline
	}
	paired := targets * sizes * 2 * caches * rounds * 4
	caller := sizes * 2 * caches * rounds
	mtproto := sizes * 2 * rounds
	return baseline + paired + caller + mtproto
}

func expectedSampleCount(mode Mode, qualified int, workers int) int {
	return plannedSampleCount(mode, qualified, workers)
}

func iterationsFor(size int, mode Mode) int {
	return 1
}

func roundsFor(mode Mode) int {
	if mode == Full {
		return 30
	}
	return 4
}

func analyzePair(samples []Sample, library string, direction Direction, cache CacheMode, size, rounds int) PairResult {
	result := PairResult{Library: library, PairTarget: library, Direction: direction, Cache: cache, Size: size, Rounds: rounds}
	for round := 0; round < rounds; round++ {
		var gtgTotal float64
		var otherTotal float64
		var gtgCount int
		var otherCount int
		eligible := true
		for _, sample := range samples {
			if sample.PairTarget != library || sample.Operation != "AES-256-IGE" || sample.Direction != direction || sample.Cache != cache || sample.Size != size || sample.Round != round {
				continue
			}
			if sample.TargetNS > 0 && !sample.DurationQualified {
				eligible = false
			}
			iterations := sample.Iterations
			if iterations < 1 {
				iterations = 1
			}
			if sample.Library == "GTG" {
				gtgTotal += float64(sample.ElapsedNS) / float64(iterations)
				gtgCount++
			}
			if sample.Library == library {
				otherTotal += float64(sample.ElapsedNS) / float64(iterations)
				otherCount++
			}
		}
		if eligible && gtgCount == 2 && otherCount == 2 && otherTotal > 0 {
			result.Ratios = append(result.Ratios, (gtgTotal/float64(gtgCount))/(otherTotal/float64(otherCount)))
		}
	}
	result.Eligible = len(result.Ratios)
	result.GeometricMean = geometricMean(result.Ratios)
	result.CILow, result.CIHigh = bootstrapCI(result.Ratios)
	if result.Eligible != result.Rounds {
		result.Verdict = "inconclusive"
	} else if result.CIHigh < 0.97 {
		result.Verdict = "faster"
	} else if result.CILow > 1.03 {
		result.Verdict = "slower"
	} else {
		result.Verdict = "parity"
	}
	result.Noise = noiseFlag(result.Ratios)
	result.Drift = driftFlag(result.Ratios)
	return result
}

func rebuildPairs(samples []Sample) []PairResult {
	type key struct {
		target    string
		direction Direction
		cache     CacheMode
		size      int
	}
	groups := make(map[key]int)
	for _, sample := range samples {
		if sample.PairTarget == "" || sample.Operation != "AES-256-IGE" {
			continue
		}
		item := key{target: sample.PairTarget, direction: sample.Direction, cache: sample.Cache, size: sample.Size}
		if sample.Round+1 > groups[item] {
			groups[item] = sample.Round + 1
		}
	}
	result := make([]PairResult, 0, len(groups))
	for item, rounds := range groups {
		result = append(result, analyzePair(samples, item.target, item.direction, item.cache, item.size, rounds))
	}
	sort.Slice(result, func(left, right int) bool {
		if result[left].Library != result[right].Library {
			return result[left].Library < result[right].Library
		}
		if result[left].Size != result[right].Size {
			return result[left].Size < result[right].Size
		}
		if result[left].Direction != result[right].Direction {
			return result[left].Direction < result[right].Direction
		}
		return result[left].Cache < result[right].Cache
	})
	return result
}

func geometricMean(values []float64) float64 {
	if len(values) == 0 {
		return 0
	}
	var total float64
	for _, value := range values {
		if value <= 0 {
			return 0
		}
		total += math.Log(value)
	}
	return math.Exp(total / float64(len(values)))
}

func bootstrapCI(values []float64) (float64, float64) {
	if len(values) == 0 {
		return 0, 0
	}
	random := rand.New(rand.NewPCG(0x474754, uint64(len(values))*0x9e3779b97f4a7c15))
	distribution := make([]float64, 4000)
	for index := range distribution {
		draw := make([]float64, len(values))
		for sample := range draw {
			draw[sample] = values[random.IntN(len(values))]
		}
		distribution[index] = geometricMean(draw)
	}
	sort.Float64s(distribution)
	return distribution[99], distribution[3899]
}

func noiseFlag(values []float64) string {
	if len(values) < 2 {
		return "insufficient paired rounds"
	}
	mean := 0.0
	for _, value := range values {
		mean += value
	}
	mean /= float64(len(values))
	variance := 0.0
	for _, value := range values {
		variance += (value - mean) * (value - mean)
	}
	stddev := math.Sqrt(variance / float64(len(values)-1))
	if mean != 0 && stddev/math.Abs(mean) > 0.15 {
		return "paired ratio coefficient of variation exceeds 15%"
	}
	return ""
}

func driftFlag(values []float64) string {
	if len(values) < 4 {
		return ""
	}
	half := len(values) / 2
	first := geometricMean(values[:half])
	last := geometricMean(values[half:])
	if first > 0 && math.Abs(last/first-1) > 0.10 {
		return "first-versus-last paired ratio changed by more than 10%"
	}
	return ""
}

func hasSample(samples []Sample, candidate Sample) bool {
	for _, sample := range samples {
		if sample.Library == candidate.Library && sample.Operation == candidate.Operation && sample.Direction == candidate.Direction && sample.Cache == candidate.Cache && sample.Output == candidate.Output && sample.Size == candidate.Size && sample.Round == candidate.Round && sample.Position == candidate.Position && sample.Order == candidate.Order && sample.Workers == candidate.Workers && sample.PairTarget == candidate.PairTarget {
			return true
		}
	}
	return false
}

func checkpoint(ctx context.Context, options Options, report Report) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if options.Checkpoint != nil {
		return options.Checkpoint(report)
	}
	return nil
}

func errorText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

func humanBytes(value int) string {
	if value < 1024 {
		return fmt.Sprintf("%d B", value)
	}
	units := []string{"KiB", "MiB", "GiB"}
	v := float64(value)
	for _, unit := range units {
		v /= 1024
		if v < 1024 || unit == "GiB" {
			return fmt.Sprintf("%.0f %s", v, unit)
		}
	}
	return fmt.Sprintf("%d B", value)
}
