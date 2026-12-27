package loadgen

import (
	"os"
	"runtime"
	"strings"
)

type MachineSpecs struct {
	OS         string `json:"os"`
	Arch       string `json:"arch"`
	GoVersion  string `json:"go_version"`
	NumCPU     int    `json:"num_cpu"`
	Hostname   string `json:"hostname,omitempty"`
	HostLabel  string `json:"host_label,omitempty"`
	CPUModel   string `json:"cpu_model,omitempty"`
	MemTotalKB string `json:"mem_total_kb,omitempty"`
	Kernel     string `json:"kernel,omitempty"`
}

func CollectMachineSpecs() MachineSpecs {
	specs := MachineSpecs{
		OS:        runtime.GOOS,
		Arch:      runtime.GOARCH,
		GoVersion: runtime.Version(),
		NumCPU:    runtime.NumCPU(),
	}
	if label := strings.TrimSpace(os.Getenv("HOST_LABEL")); label != "" {
		specs.HostLabel = label
	} else if host, err := os.Hostname(); err == nil {
		specs.Hostname = host
	}
	if data, err := os.ReadFile("/proc/cpuinfo"); err == nil {
		for _, line := range strings.Split(string(data), "\n") {
			if strings.HasPrefix(line, "model name") {
				if _, val, ok := strings.Cut(line, ":"); ok {
					specs.CPUModel = strings.TrimSpace(val)
					break
				}
			}
		}
	}
	if data, err := os.ReadFile("/proc/meminfo"); err == nil {
		for _, line := range strings.Split(string(data), "\n") {
			if strings.HasPrefix(line, "MemTotal:") {
				if _, val, ok := strings.Cut(line, ":"); ok {
					specs.MemTotalKB = strings.TrimSpace(val)
					break
				}
			}
		}
	}
	if data, err := os.ReadFile("/proc/sys/kernel/osrelease"); err == nil {
		specs.Kernel = strings.TrimSpace(string(data))
	}
	return specs
}
