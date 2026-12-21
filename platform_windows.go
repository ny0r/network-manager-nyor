//go:build windows

package main

import (
	"context"
	"encoding/binary"
	"errors"
	"log"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"syscall"
	"time"
	"unsafe"
)

var (
	kernel32 = syscall.NewLazyDLL("kernel32.dll")
	advapi32 = syscall.NewLazyDLL("advapi32.dll")
	iphlpapi = syscall.NewLazyDLL("iphlpapi.dll")
	user32   = syscall.NewLazyDLL("user32.dll")
	shell32  = syscall.NewLazyDLL("shell32.dll")

	pCreateMutexW     = kernel32.NewProc("CreateMutexW")
	pGetPriorityClass = kernel32.NewProc("GetPriorityClass")
	pSetPriorityClass = kernel32.NewProc("SetPriorityClass")
	pGetModuleHandleW = kernel32.NewProc("GetModuleHandleW")
	pRegOpenKeyExW    = advapi32.NewProc("RegOpenKeyExW")
	pRegSetValueExW   = advapi32.NewProc("RegSetValueExW")
	pRegDeleteValueW  = advapi32.NewProc("RegDeleteValueW")
	pRegQueryValueExW = advapi32.NewProc("RegQueryValueExW")
	pRegCloseKey      = advapi32.NewProc("RegCloseKey")
	pGetIfTable       = iphlpapi.NewProc("GetIfTable")
	pGetIpForwardTable = iphlpapi.NewProc("GetIpForwardTable")
	pIcmpCreateFile   = iphlpapi.NewProc("IcmpCreateFile")
	pIcmpSendEcho     = iphlpapi.NewProc("IcmpSendEcho")
	pMessageBoxW      = user32.NewProc("MessageBoxW")
)

type procInfo struct {
	PID  uint32
	Name string
}

// ---------- processes ----------

func listProcesses() []procInfo {
	snap, err := syscall.CreateToolhelp32Snapshot(syscall.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil
	}
	defer syscall.CloseHandle(snap)
	var pe syscall.ProcessEntry32
	pe.Size = uint32(unsafe.Sizeof(pe))
	if syscall.Process32First(snap, &pe) != nil {
		return nil
	}
	var out []procInfo
	for {
		out = append(out, procInfo{pe.ProcessID, syscall.UTF16ToString(pe.ExeFile[:])})
		if syscall.Process32Next(snap, &pe) != nil {
			break
		}
	}
	return out
}

const (
	procQueryLimited = 0x1000
	procSetInfo      = 0x0200
	prioAboveNormal  = 0x8000
	prioHigh         = 0x0080
	prioRealtime     = 0x0100
)

// boostProcess raises a game's priority class to Above Normal. Protected
// (anti-cheat) processes refuse the request; that is fine and ignored.
func boostProcess(pid uint32) (uint32, bool) {
	h, err := syscall.OpenProcess(procQueryLimited|procSetInfo, false, pid)
	if err != nil {
		return 0, false
	}
	defer syscall.CloseHandle(h)
	orig, _, _ := pGetPriorityClass.Call(uintptr(h))
	if orig == 0 || orig == prioAboveNormal || orig == prioHigh || orig == prioRealtime {
		return 0, false
	}
	if r, _, _ := pSetPriorityClass.Call(uintptr(h), prioAboveNormal); r == 0 {
		return 0, false
	}
	return uint32(orig), true
}

func restoreProcess(pid, orig uint32) {
	h, err := syscall.OpenProcess(procSetInfo, false, pid)
	if err != nil {
		return
	}
	defer syscall.CloseHandle(h)
	pSetPriorityClass.Call(uintptr(h), uintptr(orig))
}

// ---------- network counters ----------

type mibIfRow struct {
	Name            [256]uint16
	Index           uint32
	Type            uint32
	Mtu             uint32
	Speed           uint32
	PhysAddrLen     uint32
	PhysAddr        [8]byte
	AdminStatus     uint32
	OperStatus      uint32
	LastChange      uint32
	InOctets        uint32
	InUcastPkts     uint32
	InNUcastPkts    uint32
	InDiscards      uint32
	InErrors        uint32
	InUnknownProtos uint32
	OutOctets       uint32
	OutUcastPkts    uint32
	OutNUcastPkts   uint32
	OutDiscards     uint32
	OutErrors       uint32
	OutQLen         uint32
	DescrLen        uint32
	Descr           [256]byte
}

type ifLast struct{ in, out uint32 }

var (
	netMu        sync.Mutex
	netLast      = map[uint32]ifLast{}
	netRx, netTx uint64
)

// readNetBytes returns cumulative bytes received/sent across all active,
// non-loopback adapters. 32-bit hardware counters are unwrapped per adapter.
func readNetBytes() (uint64, uint64, error) {
	netMu.Lock()
	defer netMu.Unlock()
	var size uint32
	pGetIfTable.Call(0, uintptr(unsafe.Pointer(&size)), 0)
	if size == 0 {
		return 0, 0, errors.New("GetIfTable: no size")
	}
	buf := make([]byte, size+8192)
	size = uint32(len(buf))
	if r, _, _ := pGetIfTable.Call(uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&size)), 0); r != 0 {
		return 0, 0, syscall.Errno(r)
	}
	n := binary.LittleEndian.Uint32(buf[0:4])
	rowSize := unsafe.Sizeof(mibIfRow{})
	seen := map[uint32]bool{}
	for i := uint32(0); i < n; i++ {
		off := 4 + uintptr(i)*rowSize
		if off+rowSize > uintptr(len(buf)) {
			break
		}
		row := (*mibIfRow)(unsafe.Pointer(&buf[off]))
		if row.Type == 24 || (row.OperStatus != 4 && row.OperStatus != 5) { // loopback / not connected
			continue
		}
		seen[row.Index] = true
		if last, ok := netLast[row.Index]; ok {
			netRx += uint64(row.InOctets - last.in) // uint32 subtraction handles wrap
			netTx += uint64(row.OutOctets - last.out)
		}
		netLast[row.Index] = ifLast{row.InOctets, row.OutOctets}
	}
	for idx := range netLast {
		if !seen[idx] {
			delete(netLast, idx)
		}
	}
	return netRx, netTx, nil
}


type mibIPForwardRow struct {
	Dest       uint32
	Mask       uint32
	Policy     uint32
	NextHop    uint32
	IfIndex    uint32
	Type       uint32
	Proto      uint32
	Age        uint32
	NextHopAS  uint32
	Metric1    uint32
	Metric2    uint32
	Metric3    uint32
	Metric4    uint32
	Metric5    uint32
}

// defaultGatewayIPv4 returns the lowest-metric IPv4 default route's next hop.
// The route table is queried infrequently by gatewayPingLoop, not per frame.
func defaultGatewayIPv4() (net.IP, error) {
	var size uint32
	result, _, _ := pGetIpForwardTable.Call(0, uintptr(unsafe.Pointer(&size)), 0)
	if size < 4 || size > 1<<20 {
		if result != 0 && result != 122 {
			return nil, syscall.Errno(result)
		}
		return nil, errors.New("IPv4 route table is unavailable")
	}
	buffer := make([]byte, size)
	result, _, _ = pGetIpForwardTable.Call(
		uintptr(unsafe.Pointer(&buffer[0])),
		uintptr(unsafe.Pointer(&size)),
		0,
	)
	if result != 0 {
		return nil, syscall.Errno(result)
	}
	if size > uint32(len(buffer)) || size < 4 {
		return nil, errors.New("IPv4 route table returned an invalid size")
	}
	count := binary.LittleEndian.Uint32(buffer[:4])
	rowSize := unsafe.Sizeof(mibIPForwardRow{})
	if uint64(4)+uint64(count)*uint64(rowSize) > uint64(size) {
		return nil, errors.New("IPv4 route table is truncated")
	}

	var bestIP net.IP
	bestMetric := ^uint32(0)
	for i := uint32(0); i < count; i++ {
		offset := uintptr(4) + uintptr(i)*rowSize
		row := (*mibIPForwardRow)(unsafe.Pointer(&buffer[offset]))
		if row.Dest != 0 || row.Mask != 0 || row.NextHop == 0 || row.Type != 4 {
			continue
		}
		if row.Metric1 < bestMetric {
			nextHop := row.NextHop
			bestIP = net.IPv4(
				byte(nextHop), byte(nextHop>>8),
				byte(nextHop>>16), byte(nextHop>>24),
			)
			bestMetric = row.Metric1
		}
	}
	if bestIP == nil {
		return nil, errors.New("no IPv4 default gateway route was found")
	}
	return bestIP, nil
}

// ---------- ICMP ping (no admin rights needed) ----------

var (
	icmpMu     sync.Mutex
	icmpHandle uintptr
)

func pingOnce(ip net.IP, timeout time.Duration) (time.Duration, bool) {
	v4 := ip.To4()
	if v4 == nil {
		return 0, false
	}
	icmpMu.Lock()
	defer icmpMu.Unlock()
	if icmpHandle == 0 {
		h, _, _ := pIcmpCreateFile.Call()
		if h == 0 || h == ^uintptr(0) {
			return 0, false
		}
		icmpHandle = h
	}
	payload := []byte("NYOR-network-manager-ping-000000")
	reply := make([]byte, 256)
	addr := binary.LittleEndian.Uint32(v4) // bytes stay in network order in memory
	ret, _, _ := pIcmpSendEcho.Call(
		icmpHandle, uintptr(addr),
		uintptr(unsafe.Pointer(&payload[0])), uintptr(len(payload)),
		0,
		uintptr(unsafe.Pointer(&reply[0])), uintptr(len(reply)),
		uintptr(timeout.Milliseconds()),
	)
	if ret == 0 {
		return 0, false
	}
	status := binary.LittleEndian.Uint32(reply[4:8])
	rtt := binary.LittleEndian.Uint32(reply[8:12])
	if status != 0 {
		return 0, false
	}
	return time.Duration(rtt) * time.Millisecond, true
}


func runTraceroute(target string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 14*time.Second)
	defer cancel()

	command := exec.CommandContext(ctx, "tracert.exe", "-d", "-h", "12", "-w", "350", target)
	output, err := command.CombinedOutput()
	if len(output) > 48<<10 {
		output = output[:48<<10]
	}
	if ctx.Err() != nil {
		return string(output), errors.New("traceroute timed out after 14 seconds")
	}
	if err != nil && len(output) == 0 {
		return "", err
	}
	return string(output), nil
}

// ---------- start with Windows (HKCU Run key) ----------

const (
	runKeyPath = `Software\Microsoft\Windows\CurrentVersion\Run`
	runValue   = "NYOR Network Manager"
	hkcu       = 0x80000001
)

func openRunKey(access uintptr) (uintptr, error) {
	var k uintptr
	r, _, _ := pRegOpenKeyExW.Call(hkcu, uintptr(unsafe.Pointer(syscall.StringToUTF16Ptr(runKeyPath))), 0, access, uintptr(unsafe.Pointer(&k)))
	if r != 0 {
		return 0, syscall.Errno(r)
	}
	return k, nil
}

func setStartup(on bool, exe string) error {
	k, err := openRunKey(0x0002) // KEY_SET_VALUE
	if err != nil {
		return err
	}
	defer pRegCloseKey.Call(k)
	name := syscall.StringToUTF16Ptr(runValue)
	if !on {
		r, _, _ := pRegDeleteValueW.Call(k, uintptr(unsafe.Pointer(name)))
		if r != 0 && r != 2 { // 2 = not found
			return syscall.Errno(r)
		}
		return nil
	}
	val := syscall.StringToUTF16(`"` + exe + `" --minimized`)
	r, _, _ := pRegSetValueExW.Call(k, uintptr(unsafe.Pointer(name)), 0, 1, // REG_SZ
		uintptr(unsafe.Pointer(&val[0])), uintptr(len(val)*2))
	if r != 0 {
		return syscall.Errno(r)
	}
	return nil
}

func isStartupEnabled() bool {
	k, err := openRunKey(0x0001) // KEY_QUERY_VALUE
	if err != nil {
		return false
	}
	defer pRegCloseKey.Call(k)
	var size uint32
	r, _, _ := pRegQueryValueExW.Call(k, uintptr(unsafe.Pointer(syscall.StringToUTF16Ptr(runValue))), 0, 0, 0, uintptr(unsafe.Pointer(&size)))
	return r == 0
}

// ---------- single instance ----------

var mutexHandle uintptr

func acquireSingleInstance() bool {
	h, _, e := pCreateMutexW.Call(0, 0, uintptr(unsafe.Pointer(syscall.StringToUTF16Ptr(`Local\NYOR-Network-Manager-Singleton`))))
	if h == 0 {
		return true // can't tell; allow
	}
	if en, ok := e.(syscall.Errno); ok && en == 183 { // ERROR_ALREADY_EXISTS
		syscall.CloseHandle(syscall.Handle(h)) // else our handle would keep the lock alive
		return false
	}
	mutexHandle = h
	return true
}

// ---------- UI window ----------

// openUI shows the dashboard in a chromeless Edge/Chrome "app" window using a
// private profile inside the portable data folder. Falls back to the default
// browser if neither is installed.
func openUI(url, profileDir string, focus bool) {
	log.Println("openUI: start")
	if focus && safeFocusExisting() {
		log.Println("openUI: focused existing window")
		return
	}
	log.Println("openUI: launching browser")
	var cands []string
	for _, env := range []string{"ProgramFiles(x86)", "ProgramFiles", "LocalAppData"} {
		base := os.Getenv(env)
		if base == "" {
			continue
		}
		cands = append(cands,
			filepath.Join(base, `Microsoft\Edge\Application\msedge.exe`),
			filepath.Join(base, `Google\Chrome\Application\chrome.exe`),
			filepath.Join(base, `BraveSoftware\Brave-Browser\Application\brave.exe`),
		)
	}
	for _, c := range cands {
		if st, err := os.Stat(c); err == nil && !st.IsDir() {
			cmd := exec.Command(c,
				"--app="+url,
				"--user-data-dir="+profileDir,
				"--window-size=1180,800",
				"--no-first-run",
				"--no-default-browser-check",
				"--disable-session-crashed-bubble",
			)
			if err := cmd.Start(); err == nil {
				log.Println("window opened with", c)
				uiMu2.Lock()
				uiPID = uint32(cmd.Process.Pid)
				uiMu2.Unlock()
				go func() {
					cmd.Wait()
					uiMu2.Lock()
					uiPID = 0
					uiMu2.Unlock()
				}()
				return
			} else {
				log.Println("could not start", c, err)
			}
		}
	}
	log.Println("no Edge/Chrome found or startable; using default browser")
	cmd := exec.Command("rundll32.exe", "url.dll,FileProtocolHandler", url)
	if cmd.Start() == nil {
		go cmd.Wait()
	}
}

var (
	pEnumWindows      = user32.NewProc("EnumWindows")
	pGetWindowTextW   = user32.NewProc("GetWindowTextW")
	pGetClassNameW    = user32.NewProc("GetClassNameW")
	pIsWindowVisible  = user32.NewProc("IsWindowVisible")
	pShowWindow       = user32.NewProc("ShowWindow")
	pIsIconic         = user32.NewProc("IsIconic")
	pSetForegroundWnd = user32.NewProc("SetForegroundWindow")
	enumCb            = syscall.NewCallback(enumProc)
	foundWnd          uintptr
)

var (
	pGetWindowThreadPID = user32.NewProc("GetWindowThreadProcessId")
	uiPID               uint32 // PID of the browser process we launched (0 = none running)
	uiMu2               sync.Mutex
)

func enumProc(hwnd, _ uintptr) uintptr {
	if v, _, _ := pIsWindowVisible.Call(hwnd); v == 0 {
		return 1
	}
	var pid uint32
	pGetWindowThreadPID.Call(hwnd, uintptr(unsafe.Pointer(&pid)))
	if pid == 0 || pid != uiPID {
		return 1
	}
	cls := make([]uint16, 64)
	pGetClassNameW.Call(hwnd, uintptr(unsafe.Pointer(&cls[0])), 64)
	if c := syscall.UTF16ToString(cls); len(c) < 17 || c[:17] != "Chrome_WidgetWin_" {
		return 1
	}
	title := make([]uint16, 128)
	pGetWindowTextW.Call(hwnd, uintptr(unsafe.Pointer(&title[0])), 128)
	if syscall.UTF16ToString(title) == "" {
		return 1
	}
	foundWnd = hwnd
	return 0
}

// safeFocusExisting runs the focus attempt with crash protection and a timeout
// so a problem there can never stop the window from opening.
func safeFocusExisting() bool {
	res := make(chan bool, 1)
	go func() {
		defer func() {
			if r := recover(); r != nil {
				log.Println("focus panic:", r)
				res <- false
			}
		}()
		res <- focusExistingWindow()
	}()
	select {
	case ok := <-res:
		return ok
	case <-time.After(2 * time.Second):
		log.Println("focus check timed out")
		return false
	}
}

// focusExistingWindow brings an already-open NYOR window to the front.
func focusExistingWindow() bool {
	foundWnd = 0
	uiMu2.Lock()
	pid := uiPID
	uiMu2.Unlock()
	if pid == 0 {
		return false
	}
	pEnumWindows.Call(enumCb, 0)
	if foundWnd == 0 {
		return false
	}
	if ic, _, _ := pIsIconic.Call(foundWnd); ic != 0 {
		pShowWindow.Call(foundWnd, 9) // SW_RESTORE
	}
	pSetForegroundWnd.Call(foundWnd)
	return true
}

func revealInFolder(p string) {
	var cmd *exec.Cmd
	if _, err := os.Stat(p); err == nil {
		cmd = exec.Command("explorer.exe")
		cmd.SysProcAttr = &syscall.SysProcAttr{CmdLine: `explorer.exe /select,"` + p + `"`}
	} else {
		cmd = exec.Command("explorer.exe", filepath.Dir(p))
	}
	if cmd.Start() == nil {
		go cmd.Wait()
	}
}

func showFatal(msg string) {
	pMessageBoxW.Call(0,
		uintptr(unsafe.Pointer(syscall.StringToUTF16Ptr(msg))),
		uintptr(unsafe.Pointer(syscall.StringToUTF16Ptr(appName))),
		0x10)
}
