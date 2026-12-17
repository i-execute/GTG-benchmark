package bench

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

type ManifestEntry struct {
	Name      string            `json:"name"`
	Kind      string            `json:"kind"`
	Mode      Mode              `json:"mode"`
	Workers   int               `json:"workers"`
	Completed bool              `json:"completed"`
	Files     map[string]string `json:"files"`
	Error     string            `json:"error,omitempty"`
}

type WorkerSummary struct {
	Workers             int     `json:"workers"`
	Repeats             int     `json:"repeats"`
	MedianMiBPS         float64 `json:"median_mib_per_s"`
	Spread              float64 `json:"spread"`
	Efficiency          float64 `json:"efficiency"`
	Execution           string  `json:"execution"`
	Reliable            bool    `json:"reliable"`
	MemoryRequiredBytes uint64  `json:"memory_required_bytes"`
	NoiseWarning        string  `json:"noise_warning,omitempty"`
}

type Manifest struct {
	Format       string          `json:"format"`
	Started      time.Time       `json:"started"`
	Finished     time.Time       `json:"finished"`
	Environment  Environment     `json:"environment"`
	Warnings     []string        `json:"warnings"`
	Plan         []string        `json:"plan"`
	Entries      []ManifestEntry `json:"entries"`
	Workers      []WorkerSummary `json:"workers,omitempty"`
	Verification string          `json:"verification,omitempty"`
	Resumed      bool            `json:"resumed,omitempty"`
	Reduced      bool            `json:"reduced,omitempty"`
}

func writeManifest(path string, value Manifest) error {
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	return atomicWrite(path, append(data, '\n'), 0600)
}

func readManifest(path string) (Manifest, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return Manifest{}, err
	}
	var value Manifest
	if err := json.Unmarshal(data, &value); err != nil || value.Format != "gtg-bench-suite/v1" {
		return Manifest{}, errors.New("invalid suite manifest")
	}
	return value, nil
}

func verifyManifest(directory string) error {
	path := filepath.Join(directory, "manifest.json")
	if _, err := os.Stat(path); os.IsNotExist(err) {
		return nil
	} else if err != nil {
		return err
	}
	manifest, err := readManifest(path)
	if err != nil {
		return err
	}
	return verifyManifestEntries(directory, manifest.Entries, true)
}

func verifyManifestEntries(directory string, entries []ManifestEntry, requireComplete bool) error {
	for _, entry := range entries {
		if requireComplete && !entry.Completed {
			return fmt.Errorf("suite entry %s is incomplete", entry.Name)
		}
		if entry.Name == "" || filepath.IsAbs(entry.Name) || strings.Contains(filepath.Clean(entry.Name), "..") {
			return errors.New("unsafe suite manifest entry")
		}
		for relative, expected := range entry.Files {
			if filepath.IsAbs(relative) || strings.Contains(filepath.Clean(relative), "..") || expected == "" {
				return errors.New("unsafe suite manifest file")
			}
			actual, err := fileDigest(filepath.Join(directory, entry.Name, relative))
			if err != nil {
				return err
			}
			if actual != expected {
				return fmt.Errorf("manifest hash mismatch for %s/%s", entry.Name, relative)
			}
		}
	}
	return nil
}

func atomicWrite(path string, data []byte, mode os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	file, err := os.CreateTemp(filepath.Dir(path), ".gtg-bench-")
	if err != nil {
		return err
	}
	name := file.Name()
	defer os.Remove(name)
	if err := file.Chmod(mode); err != nil {
		file.Close()
		return err
	}
	if _, err := file.Write(data); err != nil {
		file.Close()
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	return os.Rename(name, path)
}
