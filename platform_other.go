//go:build !windows

package main

// Non-Windows build: lets the engine, download manager and UI be developed
// and tested on Linux. The shipped product is the Windows build.

import (
	"bufio"
	"fmt"
	"math/rand"
	"net"
	"os"
	"strconv"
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


// Game overlay is only available in the shipped Windows build.
func startGameOverlay(a *App) {}
