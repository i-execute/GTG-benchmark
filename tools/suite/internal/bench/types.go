package bench

import (
	"context"
	"time"
)

type Mode string

const (
	Fast Mode = "fast"
	Full Mode = "full"
)

type Direction string

const (
	Encrypt Direction = "encrypt"
	Decrypt Direction = "decrypt"
)

type CacheMode string

const (
	Hot  CacheMode = "hot"
	Cold CacheMode = "cold"
)

type OutputMode string

const (
	OutputAllocated    OutputMode = "allocated"
	OutputCallerBuffer OutputMode = "caller_buffer"
)

type Sample struct {
	Library           string     `json:"library"`
	PairTarget        string     `json:"pair_target"`
	Operation         string     `json:"operation"`
	Direction         Direction  `json:"direction"`
	Cache             CacheMode  `json:"cache"`
	Output            OutputMode `json:"output_mode"`
	Size              int        `json:"size"`
	Round             int        `json:"round"`
	Position          int        `json:"position"`
	Order             string     `json:"order"`
	ElapsedNS         int64      `json:"elapsed_ns"`
	Iterations        int        `json:"iterations_per_worker"`
	Workers           int        `json:"workers"`
	TargetNS          int64      `json:"target_ns"`
	DurationQualified bool       `json:"duration_qualified"`
	Checksum          uint64     `json:"checksum"`
	At                time.Time  `json:"at"`
}

type Qualification struct {
	Library   string `json:"library"`
	Available bool   `json:"available"`
	Qualified bool   `json:"qualified"`
	Version   string `json:"version,omitempty"`
	Reason    string `json:"reason,omitempty"`
}

type PairResult struct {
	Library       string    `json:"library"`
	PairTarget    string    `json:"pair_target"`
	Direction     Direction `json:"direction"`
	Cache         CacheMode `json:"cache"`
	Size          int       `json:"size"`
	Rounds        int       `json:"rounds"`
	Eligible      int       `json:"eligible_rounds"`
	Ratios        []float64 `json:"ratios"`
	GeometricMean float64   `json:"geometric_mean"`
	CILow         float64   `json:"ci_low"`
	CIHigh        float64   `json:"ci_high"`
	Verdict       string    `json:"verdict"`
	Noise         string    `json:"noise,omitempty"`
	Drift         string    `json:"drift,omitempty"`
}

type LibraryProvenance struct {
	Name      string `json:"name"`
	Version   string `json:"version"`
	Source    string `json:"source"`
	Compiler  string `json:"compiler"`
	Flags     string `json:"flags"`
	Execution string `json:"execution"`
}

type Provenance struct {
	Commit           string              `json:"commit"`
	ToolVersion      string              `json:"tool_version"`
	GTGTag           string              `json:"gtg_tag"`
	GoVersion        string              `json:"go_version"`
	PythonVersion    string              `json:"python_version"`
	Libraries        []LibraryProvenance `json:"libraries"`
	Command          []string            `json:"command"`
	Mode             Mode                `json:"mode"`
	EnvironmentFlags map[string]string   `json:"environment_flags"`
	OS               string              `json:"os"`
	Kernel           string              `json:"kernel"`
	Architecture     string              `json:"architecture"`
	Virtualization   string              `json:"virtualization"`
	WSL              string              `json:"wsl"`
	Started          time.Time           `json:"started"`
	Finished         time.Time           `json:"finished"`
	ExecutableSHA256 string              `json:"executable_sha256"`
}

type Environment struct {
	OS                string   `json:"os"`
	Arch              string   `json:"arch"`
	GoVersion         string   `json:"go_version"`
	CPUs              int      `json:"cpus"`
	PhysicalCores     string   `json:"physical_cores"`
	Threads           string   `json:"threads"`
	CPUModel          string   `json:"cpu_model"`
	CPUFrequencyHz    int64    `json:"cpu_frequency_hz"`
	CPUFrequency      string   `json:"cpu_frequency"`
	CacheSizes        string   `json:"cache_sizes"`
	MemoryBytes       uint64   `json:"memory_bytes"`
	Memory            string   `json:"memory"`
	OSVersion         string   `json:"os_version"`
	TimerResolutionNS int64    `json:"timer_resolution_ns"`
	Acceleration      string   `json:"acceleration"`
	AES               string   `json:"aes"`
	SHA               string   `json:"sha"`
	AVX2              string   `json:"avx2"`
	AVX512            string   `json:"avx512"`
	VAES              string   `json:"vaes"`
	Virtualization    string   `json:"virtualization"`
	WSL               string   `json:"wsl"`
	Power             string   `json:"power"`
	PowerPlan         string   `json:"power_plan"`
	Battery           string   `json:"battery"`
	Load              string   `json:"load"`
	Warnings          []string `json:"warnings"`
}

type Report struct {
	Schema            string          `json:"schema"`
	ReportFormat      string          `json:"report_format"`
	PairingGuaranteed bool            `json:"pairing_guaranteed"`
	Started           time.Time       `json:"started"`
	Finished          time.Time       `json:"finished"`
	Mode              Mode            `json:"mode"`
	Rounds            int             `json:"rounds"`
	FastApproximate   bool            `json:"fast_approximate"`
	Workers           int             `json:"workers"`
	Environment       Environment     `json:"environment"`
	Provenance        Provenance      `json:"provenance"`
	Qualifications    []Qualification `json:"qualifications"`
	Samples           []Sample        `json:"samples"`
	Pairs             []PairResult    `json:"pairs"`
	Warnings          []string        `json:"warnings"`
	Methodology       string          `json:"methodology"`
	Resumed           bool            `json:"resumed,omitempty"`
	ResumeCount       int             `json:"resume_count,omitempty"`
}

type Options struct {
	Mode        Mode
	NoPython    bool
	Workers     int
	Progress    func(string)
	Context     context.Context
	Resume      *Report
	Checkpoint  func(Report) error
	Command     []string
	ToolVersion string
}
