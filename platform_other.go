//go:build !windows

package main

// Non-Windows build: lets the engine, download manager and UI be developed
// and tested on Linux. The shipped product is the Windows build.

import (
	"bufio"
	"errors"
	"fmt"
	"math/rand"
	"net"
	"os"
	"strconv"
	"sort"
	"strings"
	"sync"
	"time"
)

type procInfo struct {
	PID  uint32
	Name string
}

func listProcesses() []procInfo {
	ents, err := os.ReadDir("/proc")
	if err != nil {
		return nil
	}
	var out []procInfo
	for _, e := range ents {
		pid, err := strconv.Atoi(e.Name())
		if err != nil {
			continue
		}
		b, err := os.ReadFile("/proc/" + e.Name() + "/comm")
		if err != nil {
			continue
		}
		out = append(out, procInfo{uint32(pid), strings.TrimSpace(string(b))})
	}
	return out
}

func readNetBytes() (uint64, uint64, error) {
	f, err := os.Open("/proc/net/dev")
	if err != nil {
		return 0, 0, err
	}
	defer f.Close()
	var rx, tx uint64
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := sc.Text()
		i := strings.Index(line, ":")
		if i < 0 || strings.TrimSpace(line[:i]) == "lo" {
			continue
		}
		fs := strings.Fields(line[i+1:])
		if len(fs) >= 9 {
			a, _ := strconv.ParseUint(fs[0], 10, 64)
			b, _ := strconv.ParseUint(fs[8], 10, 64)
			rx += a
			tx += b
		}
	}
	return rx, tx, nil
}

func pingOnce(ip net.IP, timeout time.Duration) (time.Duration, bool) {
	if rand.Intn(25) == 0 {
		return 0, false
	}
	return time.Duration(20+rand.Intn(25)) * time.Millisecond, true
}

var (
	startupMu sync.Mutex
	startupOn bool
)

func setStartup(on bool, exe string) error {
	startupMu.Lock()
	startupOn = on
	startupMu.Unlock()
	return nil
}
func isStartupEnabled() bool { startupMu.Lock(); defer startupMu.Unlock(); return startupOn }

func acquireSingleInstance() bool               { return true }
func boostProcess(pid uint32) (uint32, bool)    { return 0, false }
func restoreProcess(pid, orig uint32)           {}
func openUI(url, profileDir string, focus bool) { fmt.Println("open UI:", url) }
func revealInFolder(p string)                   {}
func startTray(a *App)                          {}
func stopTray()                                 {}
func updateTray(tip string, gaming bool)        {}
func showFatal(msg string)                      { fmt.Fprintln(os.Stderr, msg) }


// Game overlay and Windows security integration are only available in the shipped Windows build.
func startGameOverlay(a *App) {}


func readPlatformCounters() (platformCounters, error) {
	f, err := os.Open("/proc/stat")
	if err != nil {
		return platformCounters{}, err
	}
	sc := bufio.NewScanner(f)
	var idle, kernel, user uint64
	if sc.Scan() {
		fields := strings.Fields(sc.Text())
		if len(fields) >= 5 && fields[0] == "cpu" {
			parse := func(i int) uint64 {
				v, _ := strconv.ParseUint(fields[i], 10, 64)
				return v
			}
			user = parse(1) + parse(2)
			kernel = parse(3) + parse(4) + parse(5) + parse(6) + parse(7) + parse(8)
			idle = parse(4) + parse(5)
		}
	}
	f.Close()
	if kernel == 0 && user == 0 {
		return platformCounters{}, errors.New("CPU counters unavailable")
	}

	memFile, err := os.Open("/proc/meminfo")
	if err != nil {
		return platformCounters{}, err
	}
	defer memFile.Close()
	var total, available uint64
	memScan := bufio.NewScanner(memFile)
	for memScan.Scan() {
		fields := strings.Fields(memScan.Text())
		if len(fields) < 2 {
			continue
		}
		value, _ := strconv.ParseUint(fields[1], 10, 64)
		switch strings.TrimSuffix(fields[0], ":") {
		case "MemTotal":
			total = value * 1024
		case "MemAvailable":
			available = value * 1024
		}
	}
	used := uint64(0)
	if total >= available {
		used = total - available
	}
	return platformCounters{
		Idle: idle, Kernel: kernel, User: user,
		MemoryUsed: used, MemoryTotal: total,
	}, nil
}

func listProcessDetails() []processDetails {
	procs := listProcesses()
	out := make([]processDetails, 0, len(procs))
	for _, p := range procs {
		if p.PID <= 1 {
			continue
		}
		out = append(out, processDetails{
			PID: p.PID, Name: p.Name, MemoryBytes: processMemoryBytes(p.PID), CanTerminate: false,
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].MemoryBytes > out[j].MemoryBytes })
	return out
}

func processMemoryBytes(pid uint32) uint64 {
	b, err := os.ReadFile(fmt.Sprintf("/proc/%d/statm", pid))
	if err != nil {
		return 0
	}
	fields := strings.Fields(string(b))
	if len(fields) < 2 {
		return 0
	}
	pages, err := strconv.ParseUint(fields[1], 10, 64)
	if err != nil {
		return 0
	}
	return pages * uint64(os.Getpagesize())
}

func terminateProcess(pid uint32, expectedName string) error {
	return errors.New("ending background processes is only supported in the Windows build")
}

func readSecurityStatus() (securityStatus, error) {
	return securityStatus{}, errors.New("Windows security checks are only available in the Windows build")
}


 
func foregroundGamePID(gamePIDs []uint32) uint32 { return 0 }

func readRTSSFrameMetrics(pid uint32, now time.Time) frameMetrics {
	return frameMetrics{Status: "RTSS shared memory is available only in the Windows build"}
}

func browseHWiNFOLog() (string, error) {
	return "", errors.New("HWiNFO CSV file selection is available only in the Windows build")
}

func defaultGatewayIPv4() (net.IP, error) {
	return nil, errors.New("gateway route discovery is only available in the Windows build")
}

func runTraceroute(target string) (string, error) {
	return "", errors.New("traceroute is only available in the Windows build")
}
