//go:build windows

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"
	"unsafe"
)

var (
	systemKernel32 = syscall.NewLazyDLL("kernel32.dll")
	systemPSAPI    = syscall.NewLazyDLL("psapi.dll")

	pSystemGetSystemTimes      = systemKernel32.NewProc("GetSystemTimes")
	pSystemGlobalMemoryStatus = systemKernel32.NewProc("GlobalMemoryStatusEx")
	pSystemQueryProcessImage  = systemKernel32.NewProc("QueryFullProcessImageNameW")
	pSystemTerminateProcess   = systemKernel32.NewProc("TerminateProcess")
	pSystemGetCurrentProcessID = systemKernel32.NewProc("GetCurrentProcessId")
	pSystemProcessIDToSession  = systemKernel32.NewProc("ProcessIdToSessionId")
	pSystemGetProcessMemInfo  = systemPSAPI.NewProc("GetProcessMemoryInfo")
)

type systemFileTime struct {
	Low  uint32
	High uint32
}

func (f systemFileTime) value() uint64 {
	return uint64(f.High)<<32 | uint64(f.Low)
}

type memoryStatusEx struct {
	Length                uint32
	MemoryLoad            uint32
	TotalPhys             uint64
	AvailPhys             uint64
	TotalPageFile         uint64
	AvailPageFile         uint64
	TotalVirtual          uint64
	AvailVirtual          uint64
	AvailExtendedVirtual  uint64
}

type processMemoryCountersEx struct {
	CB                         uint32
	PageFaultCount             uint32
	PeakWorkingSetSize         uintptr
	WorkingSetSize             uintptr
	QuotaPeakPagedPoolUsage    uintptr
	QuotaPagedPoolUsage        uintptr
	QuotaPeakNonPagedPoolUsage uintptr
	QuotaNonPagedPoolUsage     uintptr
	PagefileUsage              uintptr
	PeakPagefileUsage          uintptr
	PrivateUsage               uintptr
}

func readPlatformCounters() (platformCounters, error) {
	var idle, kernel, user systemFileTime
	r, _, err := pSystemGetSystemTimes.Call(
		uintptr(unsafe.Pointer(&idle)),
		uintptr(unsafe.Pointer(&kernel)),
		uintptr(unsafe.Pointer(&user)),
	)
	if r == 0 {
		return platformCounters{}, fmt.Errorf("GetSystemTimes: %w", err)
	}

	mem := memoryStatusEx{Length: uint32(unsafe.Sizeof(memoryStatusEx{}))}
	if r, _, err := pSystemGlobalMemoryStatus.Call(uintptr(unsafe.Pointer(&mem))); r == 0 {
		return platformCounters{}, fmt.Errorf("GlobalMemoryStatusEx: %w", err)
	}

	used := uint64(0)
	if mem.TotalPhys >= mem.AvailPhys {
		used = mem.TotalPhys - mem.AvailPhys
	}
	return platformCounters{
		Idle:        idle.value(),
		Kernel:      kernel.value(),
		User:        user.value(),
		MemoryUsed:  used,
		MemoryTotal: mem.TotalPhys,
	}, nil
}

func processSessionID(pid uint32) (uint32, bool) {
	var sessionID uint32
	r, _, _ := pSystemProcessIDToSession.Call(uintptr(pid), uintptr(unsafe.Pointer(&sessionID)))
	return sessionID, r != 0
}

func currentProcessSessionID() (uint32, bool) {
	pid, _, _ := pSystemGetCurrentProcessID.Call()
	if pid == 0 {
		return 0, false
	}
	return processSessionID(uint32(pid))
}

func processMemoryBytes(pid uint32) uint64 {
	h, err := syscall.OpenProcess(0x0400|0x0010, false, pid) // PROCESS_QUERY_INFORMATION | PROCESS_VM_READ
	if err != nil {
		return 0
	}
	defer syscall.CloseHandle(h)

	counters := processMemoryCountersEx{CB: uint32(unsafe.Sizeof(processMemoryCountersEx{}))}
	r, _, _ := pSystemGetProcessMemInfo.Call(
		uintptr(h),
		uintptr(unsafe.Pointer(&counters)),
		uintptr(counters.CB),
	)
	if r == 0 {
		return 0
	}
	if counters.WorkingSetSize != 0 {
		return uint64(counters.WorkingSetSize)
	}
	return uint64(counters.PrivateUsage)
}

func listProcessDetails() []processDetails {
	procs := listProcesses()
	out := make([]processDetails, 0, len(procs))
	currentSession, haveSession := currentProcessSessionID()
	if !haveSession {
		return out
	}
	for _, p := range procs {
		name := strings.ToLower(p.Name)
		session, ok := processSessionID(p.PID)
		if p.PID <= 4 || !ok || session != currentSession || isProtectedProcess(name) || name == "nyor.exe" || name == "nyor-network-manager.exe" {
			continue
		}
		out = append(out, processDetails{
			PID:          p.PID,
			Name:         p.Name,
			MemoryBytes:  processMemoryBytes(p.PID),
			CanTerminate: true,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].MemoryBytes == out[j].MemoryBytes {
			return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name)
		}
		return out[i].MemoryBytes > out[j].MemoryBytes
	})
	if len(out) > 100 {
		out = out[:100]
	}
	return out
}

// terminateProcess is intentionally conservative: it opens the exact PID,
// checks its current image name to reduce PID-reuse risk, and never elevates.
func terminateProcess(pid uint32, expectedName string) error {
	expectedName = strings.ToLower(filepath.Base(expectedName))
	if pid <= 4 || expectedName == "" || isProtectedProcess(expectedName) ||
		expectedName == "nyor.exe" || expectedName == "nyor-network-manager.exe" {
		return errors.New("this process is protected and cannot be ended from NYOR")
	}
	currentSession, currentOK := currentProcessSessionID()
	targetSession, targetOK := processSessionID(pid)
	if !currentOK || !targetOK || currentSession != targetSession {
		return errors.New("NYOR can only end applications in its own Windows session")
	}

	h, err := syscall.OpenProcess(procQueryLimited|0x0001, false, pid) // PROCESS_TERMINATE
	if err != nil {
		return fmt.Errorf("Windows denied access to this process: %w", err)
	}
	defer syscall.CloseHandle(h)

	buf := make([]uint16, 32768)
	size := uint32(len(buf))
	r, _, callErr := pSystemQueryProcessImage.Call(
		uintptr(h),
		0,
		uintptr(unsafe.Pointer(&buf[0])),
		uintptr(unsafe.Pointer(&size)),
	)
	if r == 0 {
		return fmt.Errorf("could not verify process identity: %w", callErr)
	}
	actual := strings.ToLower(filepath.Base(syscall.UTF16ToString(buf[:size])))
	if actual != expectedName {
		return errors.New("process identity changed; refresh the list and try again")
	}

	r, _, callErr = pSystemTerminateProcess.Call(uintptr(h), 1)
	if r == 0 {
		return fmt.Errorf("could not end process: %w", callErr)
	}
	return nil
}

func readSecurityStatus() (securityStatus, error) {
	const script = `
$ErrorActionPreference = 'Stop'
$result = [ordered]@{}
try {
  $mp = Get-MpComputerStatus -ErrorAction Stop
  $result['antivirusEnabled'] = [bool]$mp.AntivirusEnabled
  $result['realTimeProtectionEnabled'] = [bool]$mp.RealTimeProtectionEnabled
  if ($mp.AntivirusSignatureLastUpdated) {
    $result['signatureLastUpdated'] = $mp.AntivirusSignatureLastUpdated.ToString('o')
  }
} catch {
  $result['defenderError'] = $_.Exception.Message
}
try {
  $profiles = @(Get-NetFirewallProfile -ErrorAction Stop)
  if ($profiles.Count -gt 0) {
    $result['firewallEnabled'] = (@($profiles | Where-Object { -not $_.Enabled }).Count -eq 0)
  }
} catch {
  $result['firewallError'] = $_.Exception.Message
}
$result | ConvertTo-Json -Compress
`

	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "powershell.exe", "-NoProfile", "-NonInteractive", "-Command", script)
	output, err := cmd.Output()
	if err != nil {
		if ctx.Err() != nil {
			return securityStatus{}, errors.New("Windows security check timed out")
		}
		return securityStatus{}, fmt.Errorf("Windows security status unavailable: %w", err)
	}

	var raw struct {
		AntivirusEnabled          *bool  `json:"antivirusEnabled"`
		RealTimeProtectionEnabled *bool  `json:"realTimeProtectionEnabled"`
		FirewallEnabled           *bool  `json:"firewallEnabled"`
		SignatureLastUpdated      string `json:"signatureLastUpdated"`
		DefenderError             string `json:"defenderError"`
		FirewallError             string `json:"firewallError"`
	}
	if err := json.Unmarshal(output, &raw); err != nil {
		return securityStatus{}, fmt.Errorf("could not parse Windows security status: %w", err)
	}
	status := securityStatus{
		Supported:                 raw.AntivirusEnabled != nil || raw.RealTimeProtectionEnabled != nil || raw.FirewallEnabled != nil,
		AntivirusEnabled:          raw.AntivirusEnabled,
		RealTimeProtectionEnabled: raw.RealTimeProtectionEnabled,
		FirewallEnabled:           raw.FirewallEnabled,
		SignatureLastUpdated:      raw.SignatureLastUpdated,
	}
	if !status.Supported {
		details := strings.TrimSpace(strings.TrimSpace(raw.DefenderError + " " + raw.FirewallError))
		if details == "" {
			details = "Windows did not return Defender or firewall status"
		}
		return status, errors.New(details)
	}
	return status, nil
}
