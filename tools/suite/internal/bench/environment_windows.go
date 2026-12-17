//go:build windows

package bench

import (
	"os/exec"
	"strconv"
	"strings"

	"golang.org/x/sys/windows/registry"
)

func platformEnvironment(env *Environment) {
	key, err := registry.OpenKey(registry.LOCAL_MACHINE, `HARDWARE\DESCRIPTION\System\CentralProcessor\0`, registry.QUERY_VALUE)
	if err == nil {
		defer key.Close()
		if value, _, err := key.GetStringValue("ProcessorNameString"); err == nil && strings.TrimSpace(value) != "" {
			env.CPUModel = strings.TrimSpace(value)
		}
		if value, _, err := key.GetIntegerValue("~MHz"); err == nil && value > 0 {
			env.CPUFrequencyHz = int64(value) * 1000000
			env.CPUFrequency = strconv.FormatInt(env.CPUFrequencyHz, 10)
		}
		cache := make([]string, 0, 2)
		if value, _, err := key.GetIntegerValue("L2CacheSize"); err == nil && value > 0 {
			cache = append(cache, "L2="+strconv.FormatUint(value, 10)+" KiB")
		}
		if value, _, err := key.GetIntegerValue("L3CacheSize"); err == nil && value > 0 {
			cache = append(cache, "L3="+strconv.FormatUint(value, 10)+" KiB")
		}
		if len(cache) != 0 {
			env.CacheSizes = strings.Join(cache, ", ")
		}
	}
	env.OSVersion = commandOutput("cmd", "/c", "ver")
	env.PowerPlan = commandOutput("powercfg", "/getactivescheme")
	cores, threads := wmiCPUCounts()
	env.PhysicalCores = cores
	if threads != "unavailable" {
		env.Threads = threads
	}
	env.Battery = wmiBatteryState()
	env.Power = env.Battery
	env.WSL = "not applicable"
	env.AES = "unavailable"
	env.SHA = "unavailable"
	env.AVX2 = "unavailable"
	env.AVX512 = "unavailable"
	env.VAES = "unavailable"
}

func commandOutput(name string, arguments ...string) string {
	output, err := exec.Command(name, arguments...).Output()
	if err != nil {
		return "unavailable"
	}
	value := strings.TrimSpace(string(output))
	if value == "" {
		return "unavailable"
	}
	return value
}

func wmiCPUCounts() (string, string) {
	output := commandOutput("wmic", "cpu", "get", "NumberOfCores,NumberOfLogicalProcessors", "/format:csv")
	if output == "unavailable" {
		return "unavailable", "unavailable"
	}
	lines := strings.Split(output, "\n")
	for _, line := range lines {
		parts := strings.Split(strings.TrimSpace(line), ",")
		if len(parts) < 3 || strings.EqualFold(parts[1], "NumberOfCores") {
			continue
		}
		cores := strings.TrimSpace(parts[len(parts)-2])
		threads := strings.TrimSpace(parts[len(parts)-1])
		if cores != "" && threads != "" {
			return cores, threads
		}
	}
	return "unavailable", "unavailable"
}

func wmiBatteryState() string {
	output := commandOutput("wmic", "Path", "Win32_Battery", "Get", "BatteryStatus", "/format:csv")
	if output == "unavailable" {
		return "AC or unavailable"
	}
	return output
}
