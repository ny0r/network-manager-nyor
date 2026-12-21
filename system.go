package main

import "time"

type platformCounters struct {
	Idle       uint64
	Kernel     uint64
	User       uint64
	MemoryUsed uint64
	MemoryTotal uint64
}

type systemStats struct {
	CPUPercent     float64 `json:"cpuPercent"`
	MemoryUsed     uint64  `json:"memoryUsed"`
	MemoryTotal    uint64  `json:"memoryTotal"`
	MemoryPercent  float64 `json:"memoryPercent"`
	HaveCPU        bool    `json:"haveCPU"`
	HaveMemory     bool    `json:"haveMemory"`
}

type processDetails struct {
	PID         uint32  `json:"pid"`
	Name        string  `json:"name"`
	MemoryBytes uint64  `json:"memoryBytes"`
	CanTerminate bool   `json:"canTerminate"`
}

type securityStatus struct {
	Supported                  bool   `json:"supported"`
	CheckedAt                  int64  `json:"checkedAt"`
	AntivirusEnabled           *bool  `json:"antivirusEnabled,omitempty"`
	RealTimeProtectionEnabled  *bool  `json:"realTimeProtectionEnabled,omitempty"`
	FirewallEnabled            *bool  `json:"firewallEnabled,omitempty"`
	SignatureLastUpdated       string `json:"signatureLastUpdated,omitempty"`
	Error                      string `json:"error,omitempty"`
}

func boolPtr(v bool) *bool { return &v }

func isProtectedProcess(name string) bool {
	return systemExe[name]
}

func securityAge(s securityStatus) string {
	if s.CheckedAt == 0 {
		return "Not checked"
	}
	return time.Unix(s.CheckedAt, 0).Local().Format("Jan 2, 2006 3:04 PM")
}
