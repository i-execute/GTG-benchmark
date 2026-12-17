package bench

import (
	"bufio"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
)

func DetectEnvironment() Environment {
	env := Environment{
		OS:                runtime.GOOS,
		Arch:              runtime.GOARCH,
		GoVersion:         runtime.Version(),
		CPUs:              runtime.NumCPU(),
		TimerResolutionNS: int64(timerResolution()),
		Acceleration:      acceleration(),
		Virtualization:    virtualization(),
		Power:             powerState(),
		Load:              loadState(),
	}
	env.CPUModel = cpuModel()
	env.CPUFrequencyHz = cpuFrequencyHz()
	env.MemoryBytes = memoryBytes()
	env.PhysicalCores = physicalCores()
	env.Threads = strconv.Itoa(env.CPUs)
	env.CPUFrequency = availabilityInt(env.CPUFrequencyHz)
	env.CacheSizes = cacheSizes()
	env.Memory = availabilityUint(env.MemoryBytes)
	env.OSVersion = operatingSystemVersion()
	env.AES, env.SHA, env.AVX2, env.AVX512, env.VAES = instructionFlags()
	env.WSL = wslState()
	env.PowerPlan = "unavailable"
	env.Battery = env.Power
	platformEnvironment(&env)
	if env.TimerResolutionNS > int64(time.Microsecond) {
		env.Warnings = append(env.Warnings, "timer resolution is above one microsecond; short-call calibration will increase work per sample")
	}
	if env.Virtualization != "none detected" || env.WSL == "detected" {
		env.Warnings = append(env.Warnings, "not bare metal: virtualization or WSL was detected")
		env.Warnings = append(env.Warnings, "virtualized execution detected; compare only runs made in a similar guest configuration")
	}
	if env.CPUs < 2 {
		env.Warnings = append(env.Warnings, "one logical CPU is visible; scheduler noise can dominate small-call measurements")
	}
	if env.Load != "unavailable" && env.Load != "low" {
		env.Warnings = append(env.Warnings, "host load is not low; no observations are removed, but confidence intervals can widen")
	}
	if env.Power != "AC or unavailable" {
		env.Warnings = append(env.Warnings, "battery power is reported; frequency policy can affect timing")
	}
	return env
}

func cpuModel() string {
	file, err := os.Open("/proc/cpuinfo")
	if err != nil {
		return "unavailable"
	}
	defer file.Close()
	fallback := ""
	s := bufio.NewScanner(file)
	for s.Scan() {
		parts := strings.SplitN(s.Text(), ":", 2)
		if len(parts) != 2 {
			continue
		}
		name := strings.TrimSpace(strings.ToLower(parts[0]))
		value := strings.TrimSpace(parts[1])
		if name == "model name" || name == "hardware" {
			return value
		}
		if name == "processor" && fallback == "" {
			fallback = value
		}
	}
	if fallback != "" {
		return fallback
	}
	return "unavailable"
}

func cpuFrequencyHz() int64 {
	data, err := os.ReadFile("/proc/cpuinfo")
	if err != nil {
		return 0
	}
	for _, line := range strings.Split(string(data), "\n") {
		parts := strings.SplitN(line, ":", 2)
		if len(parts) != 2 || strings.TrimSpace(strings.ToLower(parts[0])) != "cpu mhz" {
			continue
		}
		mhz, err := strconv.ParseFloat(strings.TrimSpace(parts[1]), 64)
		if err == nil && mhz > 0 {
			return int64(mhz * 1000 * 1000)
		}
	}
	return 0
}

func memoryBytes() uint64 {
	data, err := os.ReadFile("/proc/meminfo")
	if err != nil {
		return 0
	}
	for _, line := range strings.Split(string(data), "\n") {
		parts := strings.Fields(line)
		if len(parts) < 2 || parts[0] != "MemTotal:" {
			continue
		}
		kib, err := strconv.ParseUint(parts[1], 10, 64)
		if err == nil {
			return kib * 1024
		}
	}
	return 0
}

func availabilityInt(value int64) string {
	if value <= 0 {
		return "unavailable"
	}
	return strconv.FormatInt(value, 10)
}

func availabilityUint(value uint64) string {
	if value == 0 {
		return "unavailable"
	}
	return strconv.FormatUint(value, 10)
}

func physicalCores() string {
	data, err := os.ReadFile("/proc/cpuinfo")
	if err != nil {
		return "unavailable"
	}
	physical := ""
	core := ""
	seen := make(map[string]struct{})
	for _, line := range strings.Split(string(data), "\n") {
		if strings.TrimSpace(line) == "" {
			if physical != "" && core != "" {
				seen[physical+":"+core] = struct{}{}
			}
			physical, core = "", ""
			continue
		}
		parts := strings.SplitN(line, ":", 2)
		if len(parts) != 2 {
			continue
		}
		switch strings.TrimSpace(strings.ToLower(parts[0])) {
		case "physical id":
			physical = strings.TrimSpace(parts[1])
		case "core id":
			core = strings.TrimSpace(parts[1])
		}
	}
	if physical != "" && core != "" {
		seen[physical+":"+core] = struct{}{}
	}
	if len(seen) == 0 {
		return "unavailable"
	}
	return strconv.Itoa(len(seen))
}

func cacheSizes() string {
	entries, err := filepath.Glob("/sys/devices/system/cpu/cpu0/cache/index*/size")
	if err != nil || len(entries) == 0 {
		return "unavailable"
	}
	values := make([]string, 0, len(entries))
	for _, entry := range entries {
		data, err := os.ReadFile(entry)
		if err != nil {
			continue
		}
		value := strings.TrimSpace(string(data))
		if value != "" {
			values = append(values, value)
		}
	}
	if len(values) == 0 {
		return "unavailable"
	}
	return strings.Join(values, ", ")
}

func operatingSystemVersion() string {
	data, err := os.ReadFile("/etc/os-release")
	if err != nil {
		return "unavailable"
	}
	for _, line := range strings.Split(string(data), "\n") {
		if strings.HasPrefix(line, "PRETTY_NAME=") {
			return strings.Trim(strings.TrimPrefix(line, "PRETTY_NAME="), "\"")
		}
	}
	return "unavailable"
}

func instructionFlags() (string, string, string, string, string) {
	data, err := os.ReadFile("/proc/cpuinfo")
	if err != nil {
		return "unavailable", "unavailable", "unavailable", "unavailable", "unavailable"
	}
	flags := " " + strings.ToLower(string(data)) + " "
	present := func(name string) string {
		if strings.Contains(flags, " "+name+" ") || strings.Contains(flags, " "+name+"\n") {
			return "reported"
		}
		return "not reported"
	}
	return present("aes"), present("sha_ni"), present("avx2"), present("avx512f"), present("vaes")
}

func acceleration() string {
	if runtime.GOARCH == "amd64" {
		data, err := os.ReadFile("/proc/cpuinfo")
		if err == nil {
			flags := strings.ToLower(string(data))
			if strings.Contains(flags, " aes ") || strings.Contains(flags, " aes\n") {
				return "AES instructions reported"
			}
		}
		return "AES instruction status unavailable"
	}
	if runtime.GOARCH == "arm64" {
		return "arm64 acceleration is platform-selected; inspect native run metadata"
	}
	return "architecture-specific acceleration not classified"
}

func virtualization() string {
	data, err := os.ReadFile("/proc/cpuinfo")
	if err == nil && strings.Contains(strings.ToLower(string(data)), "hypervisor") {
		return "hypervisor CPU flag"
	}
	for _, path := range []string{"/sys/class/dmi/id/product_name", "/sys/class/dmi/id/sys_vendor"} {
		data, err := os.ReadFile(path)
		if err == nil {
			value := strings.ToLower(string(data))
			if strings.Contains(value, "kvm") || strings.Contains(value, "virtual") || strings.Contains(value, "vmware") || strings.Contains(value, "amazon") {
				return "DMI virtualization indicator"
			}
		}
	}
	return "none detected"
}

func powerState() string {
	entries, err := filepath.Glob("/sys/class/power_supply/*/status")
	if err != nil || len(entries) == 0 {
		return "AC or unavailable"
	}
	for _, entry := range entries {
		data, err := os.ReadFile(entry)
		if err == nil && strings.TrimSpace(strings.ToLower(string(data))) == "discharging" {
			return "battery discharging"
		}
	}
	return "AC or unavailable"
}

func kernelVersion() string {
	for _, path := range []string{"/proc/sys/kernel/osrelease", "/proc/version"} {
		data, err := os.ReadFile(path)
		if err == nil {
			value := strings.TrimSpace(string(data))
			if value != "" {
				return value
			}
		}
	}
	return "unavailable"
}

func wslState() string {
	data, err := os.ReadFile("/proc/version")
	if err != nil {
		return "not detected or unavailable"
	}
	value := strings.ToLower(string(data))
	if strings.Contains(value, "microsoft") || strings.Contains(value, "wsl") {
		return "detected"
	}
	return "not detected"
}

func loadState() string {
	data, err := os.ReadFile("/proc/loadavg")
	if err != nil {
		return "unavailable"
	}
	value := strings.Fields(string(data))
	if len(value) == 0 {
		return "unavailable"
	}
	load, err := strconv.ParseFloat(value[0], 64)
	if err != nil {
		return "unavailable"
	}
	if load <= float64(runtime.NumCPU())*0.35 {
		return "low"
	}
	if load <= float64(runtime.NumCPU()) {
		return "moderate"
	}
	return "high"
}
