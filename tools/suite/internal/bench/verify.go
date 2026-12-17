package bench

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

type Verification struct {
	Reports  int
	Legacy   int
	Warnings []string
}

func Verify(path string) (Verification, error) {
	info, err := os.Stat(path)
	if err != nil {
		return Verification{}, err
	}
	if info.IsDir() {
		return verifyDirectory(path)
	}
	directory, cleanup, err := unpackReportArchive(path)
	if err != nil {
		return Verification{}, err
	}
	defer cleanup()
	return verifyDirectory(directory)
}

func verifyDirectory(directory string) (Verification, error) {
	var result Verification
	jsonPaths := make([]string, 0)
	csvPaths := make([]string, 0)
	manifestPaths := make([]string, 0)
	err := filepath.WalkDir(directory, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			return nil
		}
		switch entry.Name() {
		case "report.json":
			jsonPaths = append(jsonPaths, path)
		case "samples.csv":
			csvPaths = append(csvPaths, path)
		case "manifest.json":
			manifestPaths = append(manifestPaths, path)
		}
		return nil
	})
	if err != nil {
		return result, err
	}
	if len(jsonPaths) == 0 && len(csvPaths) == 0 {
		return result, errors.New("no report.json or samples.csv found")
	}
	sort.Strings(jsonPaths)
	sort.Strings(csvPaths)
	jsonDirectories := make(map[string]struct{}, len(jsonPaths))
	v2Reports := make([]Report, 0, len(jsonPaths))
	for _, path := range jsonPaths {
		jsonDirectories[filepath.Dir(path)] = struct{}{}
		report, err := ReadJSON(path)
		if err != nil {
			return result, fmt.Errorf("%s: %w", path, err)
		}
		if !report.PairingGuaranteed {
			result.Legacy++
			result.Warnings = append(result.Warnings, path+": pairing not guaranteed; paired summaries are excluded")
		} else if err := verifyReport(report); err != nil {
			return result, fmt.Errorf("%s: %w", path, err)
		} else {
			v2Reports = append(v2Reports, report)
		}
		csvPath := filepath.Join(filepath.Dir(path), "samples.csv")
		if _, err := os.Stat(csvPath); err == nil {
			fromCSV, err := ReadCSV(csvPath)
			if err != nil {
				return result, fmt.Errorf("%s: %w", csvPath, err)
			}
			if err := verifyRawSamples(fromCSV); err != nil {
				return result, fmt.Errorf("%s: %w", csvPath, err)
			}
			if err := verifySameSamples(report.Samples, fromCSV.Samples); err != nil {
				return result, fmt.Errorf("%s: %w", csvPath, err)
			}
			if report.PairingGuaranteed {
				if err := verifyPairResults(report.Pairs, rebuildPairs(fromCSV.Samples)); err != nil {
					return result, fmt.Errorf("%s: ratios reconstructed from CSV: %w", csvPath, err)
				}
			}
		}
		result.Reports++
	}
	for _, path := range csvPaths {
		if _, exists := jsonDirectories[filepath.Dir(path)]; exists {
			continue
		}
		report, err := ReadCSV(path)
		if err != nil {
			return result, fmt.Errorf("%s: %w", path, err)
		}
		if !report.PairingGuaranteed {
			result.Legacy++
			result.Warnings = append(result.Warnings, path+": pairing not guaranteed; paired summaries are excluded")
		} else if err := verifyDurations(report.Samples); err != nil {
			return result, fmt.Errorf("%s: %w", path, err)
		} else if err := verifyRawSamples(report); err != nil {
			return result, fmt.Errorf("%s: %w", path, err)
		} else {
			result.Warnings = append(result.Warnings, path+": CSV-only reconstruction has no report provenance payload")
		}
		result.Reports++
	}
	for _, path := range manifestPaths {
		if err := verifyManifest(filepath.Dir(path)); err != nil {
			return result, err
		}
	}
	if err := verifyVerdictConsistency(v2Reports); err != nil {
		return result, err
	}
	return result, nil
}

func verifyVerdictConsistency(reports []Report) error {
	type key struct {
		target    string
		direction Direction
		cache     CacheMode
		size      int
	}
	fast := make(map[key]map[string]struct{})
	full := make(map[key]map[string]struct{})
	for _, report := range reports {
		if report.Mode != Fast && report.Mode != Full {
			continue
		}
		for _, pair := range report.Pairs {
			if pair.Verdict != "faster" && pair.Verdict != "slower" {
				continue
			}
			item := key{target: pair.PairTarget, direction: pair.Direction, cache: pair.Cache, size: pair.Size}
			group := fast
			if report.Mode == Full {
				group = full
			}
			if group[item] == nil {
				group[item] = make(map[string]struct{})
			}
			group[item][pair.Verdict] = struct{}{}
		}
	}
	for item, fastVerdicts := range fast {
		fullVerdicts := full[item]
		if len(fullVerdicts) == 0 {
			continue
		}
		if _, fastFaster := fastVerdicts["faster"]; fastFaster {
			if _, fullSlower := fullVerdicts["slower"]; fullSlower {
				return fmt.Errorf("fast/full verdict conflict for %s/%s/%s/%d", item.target, item.direction, item.cache, item.size)
			}
		}
		if _, fastSlower := fastVerdicts["slower"]; fastSlower {
			if _, fullFaster := fullVerdicts["faster"]; fullFaster {
				return fmt.Errorf("fast/full verdict conflict for %s/%s/%s/%d", item.target, item.direction, item.cache, item.size)
			}
		}
	}
	return nil
}

func verifyReport(report Report) error {
	if report.Mode == Full && report.Rounds > 0 && report.Rounds < 30 {
		return fmt.Errorf("full report has %d rounds, want at least 30", report.Rounds)
	}
	if report.Mode == Fast && !report.FastApproximate && report.Rounds > 0 {
		return errors.New("fast report is missing approximate protocol label")
	}
	if report.ReportFormat != "gtg-bench/v2" || report.Schema != "gtg-bench/v2" || !report.PairingGuaranteed {
		return errors.New("report format does not guarantee pair_target identity")
	}
	if err := verifyProvenance(report.Provenance); err != nil {
		return err
	}
	if err := verifyDurations(report.Samples); err != nil {
		return err
	}
	if err := verifyRawSamples(report); err != nil {
		return err
	}
	return verifyPairResults(report.Pairs, rebuildPairs(report.Samples))
}

func verifyProvenance(value Provenance) error {
	for name, item := range map[string]string{
		"commit":            value.Commit,
		"tool_version":      value.ToolVersion,
		"gtg_tag":           value.GTGTag,
		"go_version":        value.GoVersion,
		"python_version":    value.PythonVersion,
		"os":                value.OS,
		"kernel":            value.Kernel,
		"architecture":      value.Architecture,
		"virtualization":    value.Virtualization,
		"wsl":               value.WSL,
		"executable_sha256": value.ExecutableSHA256,
	} {
		if item == "" {
			return fmt.Errorf("provenance %s is empty", name)
		}
	}
	if len(value.Command) == 0 || value.Mode == "" || value.Started.IsZero() || value.Finished.IsZero() || len(value.EnvironmentFlags) == 0 {
		return errors.New("provenance is incomplete")
	}
	if len(value.Libraries) == 0 {
		return errors.New("provenance has no library entries")
	}
	for _, item := range value.Libraries {
		if item.Name == "" || item.Version == "" || item.Source == "" || item.Compiler == "" || item.Flags == "" || item.Execution == "" {
			return errors.New("library provenance is incomplete")
		}
	}
	return nil
}

func verifyDurations(samples []Sample) error {
	measured := 0
	below := make([]string, 0)
	for _, sample := range samples {
		if sample.TargetNS == 0 {
			continue
		}
		measured++
		if !sample.DurationQualified || sample.ElapsedNS < sample.TargetNS {
			below = append(below, fmt.Sprintf("%s/%s/%s/%s/%d/r%d=%dns<%dns", sample.Library, sample.Operation, sample.Direction, sample.Output, sample.Size, sample.Round, sample.ElapsedNS, sample.TargetNS))
		}
	}
	if len(below) == 0 {
		return nil
	}
	limit := len(below)
	if limit > 16 {
		limit = 16
	}
	share := 0.0
	if measured > 0 {
		share = float64(len(below)) * 100 / float64(measured)
	}
	return fmt.Errorf("duration target violation: %d/%d samples below target (%.2f%%); cells: %s", len(below), measured, share, strings.Join(below[:limit], ", "))
}

type sampleKey struct {
	library    string
	operation  string
	direction  Direction
	cache      CacheMode
	output     OutputMode
	size       int
	round      int
	position   int
	order      string
	workers    int
	pairTarget string
}

func keyForSample(sample Sample) sampleKey {
	return sampleKey{library: sample.Library, operation: sample.Operation, direction: sample.Direction, cache: sample.Cache, output: sample.Output, size: sample.Size, round: sample.Round, position: sample.Position, order: sample.Order, workers: sample.Workers, pairTarget: sample.PairTarget}
}

func verifyRawSamples(report Report) error {
	if report.Mode != Fast && report.Mode != Full || report.Workers < 1 || len(report.Samples) == 0 {
		return errors.New("report samples are incomplete")
	}
	keys := make(map[sampleKey]struct{}, len(report.Samples))
	targets := make(map[string]struct{})
	for _, sample := range report.Samples {
		if sample.Library == "" || sample.Operation == "" || sample.Size < 1 || sample.Round < 0 || sample.ElapsedNS < 1 || sample.Iterations < 1 || sample.Workers < 1 || sample.Output != "" && sample.Output != OutputAllocated && sample.Output != OutputCallerBuffer {
			return fmt.Errorf("invalid sample %+v", sample)
		}
		key := keyForSample(sample)
		if _, exists := keys[key]; exists {
			return fmt.Errorf("duplicate sample key %+v", key)
		}
		keys[key] = struct{}{}
		if sample.PairTarget == "" {
			if sample.Order != "baseline" && sample.Order != "mtproto" && sample.Order != "caller-buffer" {
				return fmt.Errorf("unpaired AES sample %+v", key)
			}
			continue
		}
		if report.Workers != 1 || sample.Operation != "AES-256-IGE" || sample.Order != "ABBA" && sample.Order != "BAAB" {
			return fmt.Errorf("invalid paired sample %+v", key)
		}
		if sample.Library != "GTG" && sample.Library != sample.PairTarget {
			return fmt.Errorf("pair_target does not match comparator library %+v", key)
		}
		targets[sample.PairTarget] = struct{}{}
	}
	if err := verifyPairCompleteness(report.Samples); err != nil {
		return err
	}
	expected := expectedSampleCount(report.Mode, len(targets), report.Workers)
	if len(report.Samples) != expected {
		return fmt.Errorf("sample count %d, want %d for %d pair targets", len(report.Samples), expected, len(targets))
	}
	return nil
}

func verifyPairCompleteness(samples []Sample) error {
	type key struct {
		target    string
		direction Direction
		cache     CacheMode
		size      int
		round     int
	}
	groups := make(map[key][]Sample)
	for _, sample := range samples {
		if sample.PairTarget == "" {
			continue
		}
		item := key{target: sample.PairTarget, direction: sample.Direction, cache: sample.Cache, size: sample.Size, round: sample.Round}
		groups[item] = append(groups[item], sample)
	}
	for item, group := range groups {
		if len(group) != 4 {
			return fmt.Errorf("incomplete pair target %s size %d round %d has %d samples", item.target, item.size, item.round, len(group))
		}
		gtg := 0
		other := 0
		positions := make(map[int]struct{}, 4)
		order := group[0].Order
		for _, sample := range group {
			if sample.Order != order || sample.PairTarget != item.target || sample.Position < 1 || sample.Position > 4 {
				return fmt.Errorf("invalid pair target %s size %d round %d", item.target, item.size, item.round)
			}
			if _, exists := positions[sample.Position]; exists {
				return fmt.Errorf("repeated pair position for target %s", item.target)
			}
			positions[sample.Position] = struct{}{}
			if sample.Library == "GTG" {
				gtg++
			} else if sample.Library == item.target {
				other++
			}
		}
		if gtg != 2 || other != 2 {
			return fmt.Errorf("pair target %s has %d GTG and %d comparator samples", item.target, gtg, other)
		}
	}
	return nil
}

func verifyPairResults(expected, actual []PairResult) error {
	if len(expected) != len(actual) {
		return fmt.Errorf("pair result count %d, want %d", len(expected), len(actual))
	}
	for index := range expected {
		left := expected[index]
		right := actual[index]
		if left.Library != right.Library || left.PairTarget != right.PairTarget || left.Direction != right.Direction || left.Cache != right.Cache || left.Size != right.Size || left.Rounds != right.Rounds || left.Eligible != right.Eligible || left.Verdict != right.Verdict || len(left.Ratios) != len(right.Ratios) {
			return fmt.Errorf("pair result identity mismatch at %d", index)
		}
		for ratio := range left.Ratios {
			if math.Float64bits(left.Ratios[ratio]) != math.Float64bits(right.Ratios[ratio]) {
				return fmt.Errorf("pair ratio mismatch at %d", index)
			}
		}
		for _, values := range [][2]float64{{left.GeometricMean, right.GeometricMean}, {left.CILow, right.CILow}, {left.CIHigh, right.CIHigh}} {
			if math.Float64bits(values[0]) != math.Float64bits(values[1]) {
				return fmt.Errorf("pair summary mismatch at %d", index)
			}
		}
	}
	return nil
}

func verifySameSamples(left, right []Sample) error {
	if len(left) != len(right) {
		return fmt.Errorf("CSV sample count %d, want %d", len(right), len(left))
	}
	values := make(map[sampleKey]Sample, len(left))
	for _, sample := range left {
		values[keyForSample(sample)] = sample
	}
	for _, sample := range right {
		expected, ok := values[keyForSample(sample)]
		if !ok {
			return fmt.Errorf("CSV has unexpected sample %+v", keyForSample(sample))
		}
		if expected.ElapsedNS != sample.ElapsedNS || expected.Iterations != sample.Iterations || expected.Output != sample.Output || expected.TargetNS != sample.TargetNS || expected.DurationQualified != sample.DurationQualified || expected.Checksum != sample.Checksum || !expected.At.Equal(sample.At) {
			return fmt.Errorf("CSV sample differs for %+v", keyForSample(sample))
		}
	}
	return nil
}

func unpackReportArchive(path string) (string, func(), error) {
	directory, err := os.MkdirTemp("", "gtg-bench-verify-")
	if err != nil {
		return "", nil, err
	}
	cleanup := func() { _ = os.RemoveAll(directory) }
	if strings.HasSuffix(strings.ToLower(path), ".zip") {
		reader, err := zip.OpenReader(path)
		if err != nil {
			cleanup()
			return "", nil, err
		}
		defer reader.Close()
		for _, file := range reader.File {
			if err := unpackFile(directory, file.Name, file.Mode(), file.Open); err != nil {
				cleanup()
				return "", nil, err
			}
		}
		return directory, cleanup, nil
	}
	file, err := os.Open(path)
	if err != nil {
		cleanup()
		return "", nil, err
	}
	defer file.Close()
	var source io.Reader = file
	if strings.HasSuffix(strings.ToLower(path), ".gz") || strings.HasSuffix(strings.ToLower(path), ".tgz") {
		reader, err := gzip.NewReader(file)
		if err != nil {
			cleanup()
			return "", nil, err
		}
		defer reader.Close()
		source = reader
	}
	reader := tar.NewReader(source)
	for {
		header, err := reader.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			cleanup()
			return "", nil, err
		}
		if header.Typeflag != tar.TypeReg {
			continue
		}
		if err := unpackReader(directory, header.Name, os.FileMode(header.Mode), reader); err != nil {
			cleanup()
			return "", nil, err
		}
	}
	return directory, cleanup, nil
}

func unpackFile(directory, name string, mode os.FileMode, open func() (io.ReadCloser, error)) error {
	source, err := open()
	if err != nil {
		return err
	}
	defer source.Close()
	return unpackReader(directory, name, mode, source)
}

func unpackReader(directory, name string, mode os.FileMode, source io.Reader) error {
	target := filepath.Join(directory, name)
	clean := filepath.Clean(target)
	if clean != directory && !strings.HasPrefix(clean, directory+string(os.PathSeparator)) {
		return errors.New("archive path escapes extraction directory")
	}
	if err := os.MkdirAll(filepath.Dir(clean), 0700); err != nil {
		return err
	}
	output, err := os.OpenFile(clean, os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode&0600)
	if err != nil {
		return err
	}
	_, copyErr := io.Copy(output, io.LimitReader(source, 128<<20))
	closeErr := output.Close()
	if copyErr != nil {
		return copyErr
	}
	return closeErr
}

func fileDigest(path string) (string, error) {
	file, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer file.Close()
	value := sha256.New()
	if _, err := io.Copy(value, file); err != nil {
		return "", err
	}
	return hex.EncodeToString(value.Sum(nil)), nil
}
