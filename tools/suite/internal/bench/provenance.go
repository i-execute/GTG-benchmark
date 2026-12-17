package bench

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strings"
	"time"
)

func collectProvenance(started time.Time, mode Mode, environment Environment, options Options) Provenance {
	command := append([]string(nil), options.Command...)
	if len(command) == 0 {
		command = append([]string(nil), os.Args...)
	}
	libraries := []LibraryProvenance{{Name: "GTG", Version: gtgVersion(), Source: "Go module", Compiler: runtime.Compiler, Flags: "CGO_ENABLED=" + valueOrUnavailable(os.Getenv("CGO_ENABLED")), Execution: "Go goroutines"}}
	libraries = append(libraries, pythonPackageProvenance("unavailable")...)
	value := Provenance{
		Commit:           buildCommit(),
		ToolVersion:      options.ToolVersion,
		GTGTag:           gtgVersion(),
		GoVersion:        runtime.Version(),
		PythonVersion:    pythonVersion(),
		Libraries:        libraries,
		Command:          redactCommand(command),
		Mode:             mode,
		EnvironmentFlags: selectedEnvironment(),
		OS:               environment.OS,
		Kernel:           kernelVersion(),
		Architecture:     environment.Arch,
		Virtualization:   environment.Virtualization,
		WSL:              wslState(),
		Started:          started,
		ExecutableSHA256: executableDigest(),
	}
	if value.ToolVersion == "" {
		value.ToolVersion = "0.1.0-dev"
	}
	return value
}

func mergeLibraryProvenance(value *Provenance, items []LibraryProvenance) {
	if value == nil {
		return
	}
	for _, item := range items {
		for index := range value.Libraries {
			if strings.EqualFold(value.Libraries[index].Name, item.Name) {
				value.Libraries[index] = item
				break
			}
		}
	}
}

func finalizeProvenance(value *Provenance, finished time.Time, qualifications []Qualification) {
	if value == nil {
		return
	}
	value.Finished = finished
	known := make(map[string]struct{}, len(value.Libraries))
	for _, item := range value.Libraries {
		known[item.Name] = struct{}{}
	}
	for _, qualification := range qualifications {
		if qualification.Library == "GTG" {
			continue
		}
		version := qualification.Version
		if version == "" {
			version = "unavailable"
		}
		if _, exists := known[qualification.Library]; exists {
			for index := range value.Libraries {
				if value.Libraries[index].Name == qualification.Library && value.Libraries[index].Version == "unavailable" {
					value.Libraries[index].Version = version
				}
			}
			continue
		}
		value.Libraries = append(value.Libraries, LibraryProvenance{Name: qualification.Library, Version: version, Source: "wheel or sdist unavailable", Compiler: "unavailable", Flags: "unavailable", Execution: "separate CPython process"})
		known[qualification.Library] = struct{}{}
	}
}

func buildCommit() string {
	if info, ok := debug.ReadBuildInfo(); ok {
		for _, setting := range info.Settings {
			if setting.Key == "vcs.revision" && setting.Value != "" {
				return setting.Value
			}
		}
	}
	output, err := exec.Command("git", "rev-parse", "HEAD").Output()
	if err == nil {
		value := strings.TrimSpace(string(output))
		if len(value) == 40 {
			return value
		}
	}
	return "unavailable"
}

func gtgVersion() string {
	info, ok := debug.ReadBuildInfo()
	if !ok {
		return "unavailable"
	}
	for _, dependency := range info.Deps {
		if dependency.Path == "github.com/i-execute/GTG" && dependency.Version != "" {
			return dependency.Version
		}
	}
	return "unavailable"
}

func pythonVersion() string {
	python := findPython()
	if python == "" {
		return "unavailable"
	}
	output, err := exec.Command(python, "-c", "import platform; print(platform.python_version())").Output()
	if err != nil {
		return "unavailable"
	}
	value := strings.TrimSpace(string(output))
	if value == "" {
		return "unavailable"
	}
	return value
}

func selectedEnvironment() map[string]string {
	result := make(map[string]string)
	for _, name := range []string{"CGO_ENABLED", "GOGC", "GOMAXPROCS", "GODEBUG"} {
		result[name] = valueOrUnavailable(os.Getenv(name))
	}
	return result
}

func redactCommand(command []string) []string {
	result := append([]string(nil), command...)
	for index, value := range result {
		lower := strings.ToLower(value)
		if index == 0 {
			result[index] = filepath.Base(value)
			continue
		}
		if strings.Contains(lower, "token") || strings.Contains(lower, "secret") || strings.Contains(lower, "password") || strings.Contains(lower, "api_hash") || strings.Contains(value, "/home/") || strings.HasPrefix(value, "/tmp/") {
			result[index] = "redacted"
		}
	}
	return result
}

func executableDigest() string {
	path, err := os.Executable()
	if err != nil {
		return "unavailable"
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return "unavailable"
	}
	digest := sha256.Sum256(data)
	clear(data)
	return hex.EncodeToString(digest[:])
}

func valueOrUnavailable(value string) string {
	if value == "" {
		return "unavailable"
	}
	return value
}
