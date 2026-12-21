package main

import (
	"fmt"
	"log"
	"math"
	"net"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	histLen  = 60 // seconds of chart history
	pingWin  = 40 // samples used for ping stats
	scanEach = 2 * time.Second
)

type App struct {
	mu       sync.Mutex
	store    *settingsStore
	set      Settings
	dataDir  string
	exePath  string
	dm       *DownloadManager
	throttle *Throttle
	quit     chan struct{}
	quitOnce sync.Once
	showUI   func()
	updater  *Updater
	restart  bool // relaunch after quitting (set by the updater)

	// Lightweight system and security health telemetry.
	system            systemStats
	security          securityStatus
	hardware          hardwareMetrics
	performanceAlerts []PerformanceAlert
	performanceAlertTrackers map[string]alertTracker
	gameSessionStore *gameSessionStore
	gameSessions []GameSession
	sessionLastPersist time.Time
	securityRefreshMu sync.Mutex

	// game detection
	gameNames    []string
	gamePIDs     []uint32 // detected game process IDs, used to scope the overlay to the foreground game
	gamePIDNames map[uint32]string // PID-to-executable mapping for foreground profile selection
	lastGameSeen time.Time
	boosted      map[uint32]uint32 // pid -> original priority class

	// bandwidth
	rxBps, txBps     float64
	haveBandwidth    bool
	rxTotal, txTotal uint64
	rxHist, txHist   []float64

	// latency
	pingSamples []float64 // -1 = lost
	pingHist    []float64
	pingLast    float64
	pingOK      bool

	gatewaySamples []float64
	gatewayHist    []float64
	gatewayLast    float64
	gatewayOK      bool
	gatewayTarget  string
}

func newApp(dataDir, exePath string) *App {
	def := defaultSettings(dataDir)
	st := &settingsStore{path: dataDir + "/settings.json", def: def}
	sessionStore := newGameSessionStore(dataDir)
	sessions, recoveredSessions, sessionErr := sessionStore.load()
	if sessionErr != nil {
		log.Println("load game session history:", sessionErr)
		sessions = []GameSession{}
	}
	a := &App{
		store:    st,
		set:      st.load(),
		dataDir:  dataDir,
		exePath:  exePath,
		throttle: &Throttle{},
		quit:     make(chan struct{}),
		boosted:  map[uint32]uint32{},
		gamePIDNames: map[uint32]string{},
		rxHist:   make([]float64, histLen),
		txHist:   make([]float64, histLen),
		pingHist:    make([]float64, histLen),
		gatewayHist: make([]float64, histLen),
		performanceAlertTrackers: map[string]alertTracker{},
		gameSessionStore: sessionStore,
		gameSessions: sessions,
	}
	for i := range a.pingHist {
		a.pingHist[i] = -2 // "no data yet" marker for the chart
		a.gatewayHist[i] = -2
	}
	a.updater = newUpdater(a)
	a.set.StartWithWindows = isStartupEnabled() // registry is the source of truth
	a.dm = newDownloadManager(a.throttle, dataDir, func() string {
		a.mu.Lock()
		defer a.mu.Unlock()
		return a.set.DownloadDir
	})
	if recoveredSessions {
		if err := sessionStore.save(sessions); err != nil {
			log.Println("save recovered game session history:", err)
		}
	}
	return a
}

func (a *App) start() {
	go a.scanLoop()
	go a.netLoop()
	go a.pingLoop()
	go a.gatewayPingLoop()
	go a.updater.loop()
	go a.systemLoop()
	go a.securityLoop()
	go a.sensorLoop()
	go a.performanceAlertLoop()
	go a.gameSessionLoop()
	startGameOverlay(a)
}

func (a *App) Quit() {
	a.quitOnce.Do(func() {
		close(a.quit)
		// Stop the recorder first, then finalize under the same app mutex so
		// a tick already in flight cannot reopen a session after shutdown.
		a.finishActiveGameSession(time.Now(), "stopped")
	})
}

// ---------- modes ----------

// gamingActive reports whether downloads should currently be restricted.
// Caller must hold a.mu.
func (a *App) gamingActiveLocked() (active bool, restoring bool, restoreIn int) {
	switch a.set.Mode {
	case "gaming":
		return true, false, 0
	case "normal":
		return false, false, 0
	}
	if len(a.gameNames) > 0 {
		return true, false, 0
	}
	if !a.lastGameSeen.IsZero() {
		left := time.Duration(a.set.RestoreDelaySec)*time.Second - time.Since(a.lastGameSeen)
		if left > 0 {
			return true, true, int(math.Ceil(left.Seconds()))
		}
	}
	return false, false, 0
}

// activeGameProfileLocked prefers the profile for the detected process that
// owns the foreground window. If Windows cannot identify a matching foreground
// process, it falls back to the sorted detected-game list. Caller holds a.mu.
func (a *App) activeGameProfileLocked() (string, GameProfile, bool) {
	return selectActiveGameProfile(
		a.gameNames,
		a.gamePIDNames,
		foregroundGamePID(a.gamePIDs),
		a.set.GameProfiles,
	)
}

func (a *App) applyThrottleLocked() {
	active, _, _ := a.gamingActiveLocked()
	action, limit := a.set.GamingAction, a.set.GamingLimitKBps
	if _, profile, ok := a.activeGameProfileLocked(); ok {
		action, limit = profile.Action, profile.LimitKBps
	}
	var rate int64
	if active {
		if action == "pause" {
			rate = -1
		} else {
			rate = int64(limit) * 1024
		}
	}
	a.throttle.SetRate(rate)
}

func (a *App) SetMode(m string) {
	a.mu.Lock()
	switch m {
	case "auto", "gaming", "normal":
		a.set.Mode = m
	default:
		a.mu.Unlock()
		return
	}
	a.applyThrottleLocked()
	s := a.set
	a.mu.Unlock()
	if err := a.store.save(s); err != nil {
		log.Println("save settings:", err)
	}
	a.refreshTray()
}

func (a *App) Mode() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.set.Mode
}

func (a *App) Settings() Settings {
	a.mu.Lock()
	defer a.mu.Unlock()
	s := a.set
	s.CustomGames = append([]string{}, s.CustomGames...)
	s.GameProfiles = make(map[string]GameProfile, len(a.set.GameProfiles))
	for k, v := range a.set.GameProfiles {
		s.GameProfiles[k] = v
	}
	return s
}

func (a *App) UpdateSettings(n Settings) (Settings, error) {
	a.mu.Lock()
	n.sanitize(a.store.def)
	prevStartup := a.set.StartWithWindows
	a.set = n
	a.applyThrottleLocked()
	a.mu.Unlock()

	if n.StartWithWindows != prevStartup {
		if err := setStartup(n.StartWithWindows, a.exePath); err != nil {
			log.Println("startup toggle:", err)
			a.mu.Lock()
			a.set.StartWithWindows = isStartupEnabled()
			n = a.set
			a.mu.Unlock()
		}
	}
	err := a.store.save(n)
	a.refreshTray()
	return n, err
}

func (a *App) ToggleStartup() {
	s := a.Settings()
	s.StartWithWindows = !s.StartWithWindows
	_, _ = a.UpdateSettings(s)
}

// ---------- loops ----------

func (a *App) scanLoop() {
	t := time.NewTicker(scanEach)
	defer t.Stop()
	for {
		a.scanOnce()
		select {
		case <-t.C:
		case <-a.quit:
			return
		}
	}
}

func (a *App) scanOnce() {
	procs := listProcesses()
	a.mu.Lock()
	custom := map[string]bool{}
	for _, g := range a.set.CustomGames {
		custom[g] = true
	}
	found := map[string]bool{}
	pids := map[uint32]bool{}
	pidNames := make(map[uint32]string)
	alive := map[uint32]bool{}
	for _, p := range procs {
		alive[p.PID] = true
		n := strings.ToLower(p.Name)
		if builtinGames[n] || custom[n] {
			found[n] = true
			pids[p.PID] = true
			pidNames[p.PID] = n
		}
	}
	names := make([]string, 0, len(found))
	for n := range found {
		names = append(names, n)
	}
	sort.Strings(names)
	gamePIDs := make([]uint32, 0, len(pids))
	for pid := range pids {
		gamePIDs = append(gamePIDs, pid)
	}
	changed := fmt.Sprint(names) != fmt.Sprint(a.gameNames)
	a.gameNames = names
	a.gamePIDs = gamePIDs
	a.gamePIDNames = pidNames
	if len(names) > 0 {
		a.lastGameSeen = time.Now()
	}
	a.applyThrottleLocked()
	active, _, _ := a.gamingActiveLocked()
	boostPriority := a.set.BoostPriority
	boostPIDs := gamePIDs
	if profileName, profile, ok := a.activeGameProfileLocked(); ok {
		boostPriority = profile.BoostPriority
		boostPIDs = gameProfileProcessIDs(gamePIDs, pidNames, profileName)
	}
	want := active && boostPriority && len(boostPIDs) > 0

	// Restore processes that are no longer covered by the selected profile,
	// including when the foreground game changes but gaming remains active.
	boostTargets := make(map[uint32]bool, len(boostPIDs))
	if want {
		for _, pid := range boostPIDs {
			boostTargets[pid] = true
		}
	}
	var toBoost []uint32
	var toRestore [][2]uint32
	for pid, orig := range a.boosted {
		if !alive[pid] {
			delete(a.boosted, pid)
			continue
		}
		if !boostTargets[pid] {
			toRestore = append(toRestore, [2]uint32{pid, orig})
			delete(a.boosted, pid)
		}
	}
	if want {
		for _, pid := range boostPIDs {
			if _, ok := a.boosted[pid]; !ok {
				toBoost = append(toBoost, pid)
			}
		}
	}
	a.mu.Unlock()

	for _, pid := range toBoost {
		if orig, ok := boostProcess(pid); ok {
			a.mu.Lock()
			a.boosted[pid] = orig
			a.mu.Unlock()
		}
	}
	for _, r := range toRestore {
		restoreProcess(r[0], r[1])
	}
	if changed {
		a.refreshTray()
	}
}

func (a *App) netLoop() {
	var lastRx, lastTx uint64
	var last time.Time
	primed := false
	t := time.NewTicker(time.Second)
	defer t.Stop()
	for {
		select {
		case <-t.C:
		case <-a.quit:
			return
		}
		rx, tx, err := readNetBytes()
		now := time.Now()
		if err != nil {
			continue
		}
		if primed && rx >= lastRx && tx >= lastTx {
			dt := now.Sub(last).Seconds()
			if dt > 0 {
				a.mu.Lock()
				a.rxBps = float64(rx-lastRx) / dt
				a.txBps = float64(tx-lastTx) / dt
				a.haveBandwidth = true
				a.rxTotal += rx - lastRx
				a.txTotal += tx - lastTx
				a.rxHist = push(a.rxHist, a.rxBps)
				a.txHist = push(a.txHist, a.txBps)
				a.mu.Unlock()
			}
		}
		lastRx, lastTx, last, primed = rx, tx, now, true
	}
}

func push(h []float64, v float64) []float64 {
	copy(h, h[1:])
	h[len(h)-1] = v
	return h
}

func (a *App) pingLoop() {
	var ip net.IP
	var host string
	var resolved time.Time
	t := time.NewTicker(time.Second)
	defer t.Stop()
	for {
		select {
		case <-t.C:
		case <-a.quit:
			return
		}
		a.mu.Lock()
		target := a.set.PingTarget
		a.mu.Unlock()
		if ip == nil || host != target || time.Since(resolved) > 5*time.Minute {
			host = target
			ip = resolveV4(target)
			resolved = time.Now()
			if ip == nil {
				resolved = time.Now().Add(-4*time.Minute - 30*time.Second) // retry in ~30s
			}
		}
		ms, ok := -1.0, false
		if ip != nil {
			if d, good := pingOnce(ip, 1500*time.Millisecond); good {
				ms, ok = float64(d.Microseconds())/1000.0, true
			}
		}
		a.mu.Lock()
		a.pingSamples = append(a.pingSamples, ms)
		if len(a.pingSamples) > pingWin {
			a.pingSamples = a.pingSamples[1:]
		}
		a.pingHist = push(a.pingHist, ms)
		a.pingLast, a.pingOK = ms, ok
		a.mu.Unlock()
	}
}


func (a *App) gatewayPingLoop() {
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()

	var target string
	var gatewayIP net.IP
	var lastDiscovery time.Time
	for {
		if lastDiscovery.IsZero() || time.Since(lastDiscovery) >= 30*time.Second {
			ip, err := defaultGatewayIPv4()
			if err == nil && ip != nil && ip.To4() != nil {
				gatewayIP = ip.To4()
				target = gatewayIP.String()
			} else {
				gatewayIP = nil
				target = ""
			}
			lastDiscovery = time.Now()
			a.mu.Lock()
			a.gatewayTarget = target
			a.mu.Unlock()
		}

		ms, ok := -2.0, false // -2 means no gateway route; -1 means a probe was lost
		if gatewayIP != nil {
			ms = -1
			if elapsed, good := pingOnce(gatewayIP, 700*time.Millisecond); good {
				ms, ok = float64(elapsed.Microseconds())/1000.0, true
			}
		}

		a.mu.Lock()
		if gatewayIP != nil {
			a.gatewaySamples = append(a.gatewaySamples, ms)
			if len(a.gatewaySamples) > pingWin {
				a.gatewaySamples = a.gatewaySamples[1:]
			}
		}
		a.gatewayHist = push(a.gatewayHist, ms)
		a.gatewayLast, a.gatewayOK = ms, ok
		a.mu.Unlock()

		select {
		case <-ticker.C:
		case <-a.quit:
			return
		}
	}
}

func resolveV4(host string) net.IP {
	if ip := net.ParseIP(host); ip != nil {
		return ip.To4()
	}
	ips, err := net.LookupIP(host)
	if err != nil {
		return nil
	}
	for _, ip := range ips {
		if v4 := ip.To4(); v4 != nil {
			return v4
		}
	}
	return nil
}


 // ---------- system and security health ----------

func cpuPercent(previous, current platformCounters) (float64, bool) {
	if current.Kernel < previous.Kernel || current.User < previous.User || current.Idle < previous.Idle {
		return 0, false
	}
	total := (current.Kernel - previous.Kernel) + (current.User - previous.User)
	if total == 0 {
		return 0, false
	}
	idle := current.Idle - previous.Idle
	if idle > total {
		idle = total
	}
	return math.Max(0, math.Min(100, (float64(total)-float64(idle))*100/float64(total))), true
}

func (a *App) systemLoop() {
	t := time.NewTicker(2 * time.Second)
	defer t.Stop()

	var previous platformCounters
	havePrevious := false
	for {
		current, err := readPlatformCounters()
		if err == nil {
			a.mu.Lock()
			a.system.MemoryUsed = current.MemoryUsed
			a.system.MemoryTotal = current.MemoryTotal
			a.system.HaveMemory = current.MemoryTotal > 0
			if current.MemoryTotal > 0 {
				a.system.MemoryPercent = math.Max(0, math.Min(100, float64(current.MemoryUsed)*100/float64(current.MemoryTotal)))
			}
			if havePrevious {
				if percent, ok := cpuPercent(previous, current); ok {
					a.system.CPUPercent = percent
					a.system.HaveCPU = true
				}
			}
			a.mu.Unlock()
			previous, havePrevious = current, true
		}
		select {
		case <-t.C:
		case <-a.quit:
			return
		}
	}
}


func (a *App) sensorLoop() {
	t := time.NewTicker(time.Second)
	defer t.Stop()

	for {
		settings := a.Settings()
		var hw hwInfoMetrics
		if settings.HWiNFOLogPath == "" {
			hw.Status = "Not configured"
		} else {
			var err error
			hw, err = readHWiNFOCSV(settings.HWiNFOLogPath, time.Now())
			if err != nil && hw.Status == "" {
				hw.Status = err.Error()
			}
		}

		a.mu.Lock()
		a.hardware.HWiNFO = hw
		gamePIDs := append([]uint32(nil), a.gamePIDs...)
		a.mu.Unlock()

		rtss := readRTSSFrameMetrics(foregroundGamePID(gamePIDs), time.Now())
		a.mu.Lock()
		a.hardware.RTSS = rtss
		a.mu.Unlock()

		select {
		case <-t.C:
		case <-a.quit:
			return
		}
	}
}

func (a *App) securityLoop() {
	a.RefreshSecurity()
	t := time.NewTicker(10 * time.Minute)
	defer t.Stop()
	for {
		select {
		case <-t.C:
			a.RefreshSecurity()
		case <-a.quit:
			return
		}
	}
}

// RefreshSecurity is deliberately read-only. It reports unknown when Windows
// cannot provide Defender or firewall state; it never changes security policy.
func (a *App) RefreshSecurity() {
	a.securityRefreshMu.Lock()
	defer a.securityRefreshMu.Unlock()

	status, err := readSecurityStatus()
	if err != nil {
		status.Error = err.Error()
	}
	status.CheckedAt = time.Now().Unix()
	a.mu.Lock()
	a.security = status
	a.mu.Unlock()
}

// ---------- snapshot for the UI ----------

type pingStats struct {
	Last   float64   `json:"last"`
	OK     bool      `json:"ok"`
	Avg    float64   `json:"avg"`
	Min    float64   `json:"min"`
	Max    float64   `json:"max"`
	Jitter float64   `json:"jitter"`
	Loss   float64   `json:"loss"`
	Hist   []float64 `json:"hist"`
	Target string    `json:"target"`
	Have   bool      `json:"have"`
}


func calculatePingStats(last float64, ok bool, hist, samples []float64, target string) pingStats {
	p := pingStats{Last: last, OK: ok, Hist: append([]float64(nil), hist...), Target: target}
	lost := 0
	var values []float64
	for _, sample := range samples {
		if sample < 0 {
			lost++
		} else {
			values = append(values, sample)
		}
	}
	if len(samples) > 0 {
		p.Have = true
		p.Loss = float64(lost) * 100 / float64(len(samples))
	}
	if len(values) > 0 {
		sum, minimum, maximum := 0.0, values[0], values[0]
		for _, value := range values {
			sum += value
			minimum = math.Min(minimum, value)
			maximum = math.Max(maximum, value)
		}
		p.Avg, p.Min, p.Max = sum/float64(len(values)), minimum, maximum
		if len(values) > 1 {
			var changes float64
			for i := 1; i < len(values); i++ {
				changes += math.Abs(values[i] - values[i-1])
			}
			p.Jitter = changes / float64(len(values)-1)
		}
	}
	return p
}

type stateDTO struct {
	Version   string      `json:"version"`
	Settings  Settings    `json:"settings"`
	Gaming    bool        `json:"gaming"`
	Restoring bool        `json:"restoring"`
	RestoreIn int         `json:"restoreIn"`
	Games          []string       `json:"games"`
	ActiveProfile  string         `json:"activeProfile"`
	Limit          int64          `json:"limitBps"` // 0 unlimited, -1 paused
	System         systemStats    `json:"system"`
	Security       securityStatus  `json:"security"`
	Hardware       hardwareMetrics `json:"hardware"`
	PerformanceAlerts []PerformanceAlert `json:"performanceAlerts"`
	GameSessions []GameSession `json:"gameSessions"`
	RxBps     float64     `json:"rxBps"`
	TxBps     float64     `json:"txBps"`
	RxTotal   uint64      `json:"rxTotal"`
	TxTotal   uint64      `json:"txTotal"`
	RxHist    []float64   `json:"rxHist"`
	TxHist    []float64   `json:"txHist"`
	Ping      pingStats   `json:"ping"`
	Gateway   pingStats   `json:"gateway"`
	Downloads []*DLStatus `json:"downloads"`
	DataDir   string      `json:"dataDir"`
	Builtin   int         `json:"builtinCount"`
	Update    UpdateInfo  `json:"update"`
}

func (a *App) Snapshot() stateDTO {
	a.mu.Lock()
	active, restoring, left := a.gamingActiveLocked()
	s := a.set
	s.CustomGames = append([]string{}, s.CustomGames...)
	s.GameProfiles = make(map[string]GameProfile, len(a.set.GameProfiles))
	for k, v := range a.set.GameProfiles {
		s.GameProfiles[k] = v
	}
	d := stateDTO{
		Version:   version,
		Settings:  s,
		Gaming:    active,
		Restoring: restoring,
		RestoreIn: left,
		Games:     append([]string{}, a.gameNames...),
		RxBps:     a.rxBps,
		TxBps:     a.txBps,
		RxTotal:   a.rxTotal,
		TxTotal:   a.txTotal,
		RxHist:    append([]float64(nil), a.rxHist...),
		TxHist:    append([]float64(nil), a.txHist...),
		DataDir:   a.dataDir,
		Builtin:   len(builtinGames),
		System:    a.system,
		Security:  a.security,
		Hardware:  a.hardware,
		PerformanceAlerts: append([]PerformanceAlert(nil), a.performanceAlerts...),
		GameSessions: cloneGameSessionSummaries(a.gameSessions),
	}
	if profileName, _, ok := a.activeGameProfileLocked(); ok {
		d.ActiveProfile = profileName
	}
	d.Ping = calculatePingStats(a.pingLast, a.pingOK, a.pingHist, a.pingSamples, s.PingTarget)
	d.Gateway = calculatePingStats(a.gatewayLast, a.gatewayOK, a.gatewayHist, a.gatewaySamples, a.gatewayTarget)
	a.mu.Unlock()
	d.Limit = a.throttle.Rate()
	d.Downloads = a.dm.List()
	d.Update = a.updater.Info()
	return d
}


type overlayData struct {
	Enabled      bool
	Games        []string
	GamePIDs     []uint32
	RxBps        float64
	TxBps        float64
	PingLast     float64
	PingOK       bool
	PingHave     bool
	Jitter       float64
	Loss         float64
	Hardware     hardwareMetrics
	Gateway      pingStats
	Position     string
	Layout       string
	Opacity      int
	ShowNetwork  bool
	ShowHardware bool
}

// OverlaySnapshot returns only the small, lock-protected set of values needed
// by the native overlay. It deliberately avoids download/updater snapshots.
func (a *App) OverlaySnapshot() overlayData {
	a.mu.Lock()
	defer a.mu.Unlock()

	d := overlayData{
		Enabled:  a.set.OverlayEnabled,
		Games:    append([]string(nil), a.gameNames...),
		GamePIDs: append([]uint32(nil), a.gamePIDs...),
		RxBps:    a.rxBps,
		TxBps:    a.txBps,
		PingLast: a.pingLast,
		PingOK:   a.pingOK,
		PingHave:     len(a.pingSamples) > 0,
		Hardware:     a.hardware,
		Gateway:      calculatePingStats(a.gatewayLast, a.gatewayOK, a.gatewayHist, a.gatewaySamples, a.gatewayTarget),
		Position:     a.set.OverlayPosition,
		Layout:       a.set.OverlayLayout,
		Opacity:      a.set.OverlayOpacity,
		ShowNetwork:  a.set.OverlayShowNetwork,
		ShowHardware: a.set.OverlayShowHardware,
	}

	var valid []float64
	lost := 0
	for _, sample := range a.pingSamples {
		if sample < 0 {
			lost++
		} else {
			valid = append(valid, sample)
		}
	}
	if n := len(a.pingSamples); n > 0 {
		d.Loss = float64(lost) * 100 / float64(n)
	}
	if len(valid) > 1 {
		total := 0.0
		for i := 1; i < len(valid); i++ {
			total += math.Abs(valid[i] - valid[i-1])
		}
		d.Jitter = total / float64(len(valid)-1)
	}
	if _, profile, ok := a.activeGameProfileLocked(); ok {
		if profile.OverlayPosition != "" {
			d.Position = profile.OverlayPosition
		}
		if profile.OverlayLayout != "" {
			d.Layout = profile.OverlayLayout
		}
	}
	return d
}

// tray tooltip text
func (a *App) trayTip() (string, bool) {
	a.mu.Lock()
	active, _, _ := a.gamingActiveLocked()
	rx, tx, mode := a.rxBps, a.txBps, a.set.Mode
	games := len(a.gameNames)
	a.mu.Unlock()
	state := "Normal"
	if active {
		state = "Gaming"
	}
	tip := fmt.Sprintf("NYOR - %s (%s)\nDown %s  Up %s", state, mode, fmtRate(rx), fmtRate(tx))
	if games > 0 {
		tip += fmt.Sprintf("\n%d game(s) detected", games)
	}
	return tip, active
}

func fmtRate(bps float64) string {
	switch {
	case bps >= 1<<20:
		return fmt.Sprintf("%.1f MB/s", bps/(1<<20))
	case bps >= 1<<10:
		return fmt.Sprintf("%.0f KB/s", bps/(1<<10))
	}
	return fmt.Sprintf("%.0f B/s", bps)
}

func (a *App) refreshTray() {
	tip, active := a.trayTip()
	updateTray(tip, active)
}

func (a *App) activeSessionGameLocked() string {
	if len(a.gameNames) == 0 {
		return ""
	}
	if pid := foregroundGamePID(a.gamePIDs); pid != 0 {
		if name := a.gamePIDNames[pid]; name != "" {
			return name
		}
	}
	// If Windows foreground detection temporarily points outside a game,
	// keep recording the last selected game while its process remains alive.
	if len(a.gameSessions) > 0 {
		last := a.gameSessions[len(a.gameSessions)-1]
		if last.Status == "active" {
			for _, name := range a.gameNames {
				if name == last.GameExe {
					return name
				}
			}
		}
	}
	return a.gameNames[0]
}

func (a *App) captureGameSessionSampleLocked(now time.Time) GameSessionSample {
	sample := GameSessionSample{
		At: now.Unix(),
		DownloadBps: math.Max(0, a.rxBps),
		UploadBps: math.Max(0, a.txBps),
		HaveBandwidth: a.haveBandwidth,
	}
	if a.system.HaveCPU {
		sample.CPUPercent, sample.HaveCPU = a.system.CPUPercent, true
	}
	if a.system.HaveMemory {
		sample.MemoryPercent, sample.HaveMemory = a.system.MemoryPercent, true
	}

	ping := calculatePingStats(a.pingLast, a.pingOK, a.pingHist, a.pingSamples, a.set.PingTarget)
	if ping.Have && len(a.pingSamples) > 0 {
		sample.PacketLossPercent, sample.HavePacketLoss = ping.Loss, true
		successful := 0
		for _, value := range a.pingSamples {
			if value >= 0 {
				successful++
			}
		}
		if successful > 0 {
			sample.PingMS, sample.HavePing = ping.Avg, true
		}
		if successful > 1 {
			sample.PingJitterMS, sample.HavePingJitter = ping.Jitter, true
		}
	}
	gateway := calculatePingStats(a.gatewayLast, a.gatewayOK, a.gatewayHist, a.gatewaySamples, a.gatewayTarget)
	if gateway.Have {
		sample.GatewayPacketLossPercent, sample.HaveGatewayPacketLoss = gateway.Loss, true
		successful := 0
		for _, value := range a.gatewaySamples {
			if value >= 0 {
				successful++
			}
		}
		if successful > 0 {
			sample.GatewayPingMS, sample.HaveGatewayPing = gateway.Avg, true
		}
	}

	hw := a.hardware
	if hw.RTSS.Connected && hw.RTSS.UpdatedAt > 0 && now.Unix()-hw.RTSS.UpdatedAt <= int64(hwInfoFreshWindow.Seconds()) {
		if hw.RTSS.HaveFPS && hw.RTSS.FPS > 0 {
			sample.FPS, sample.HaveFPS = hw.RTSS.FPS, true
		}
		if hw.RTSS.HaveFrameTime && hw.RTSS.FrameTimeMS > 0 {
			sample.FrameTimeMS, sample.HaveFrameTime = hw.RTSS.FrameTimeMS, true
		}
		if hw.RTSS.HaveOnePercent && hw.RTSS.OnePercentLow > 0 {
			sample.OnePercentLow, sample.HaveOnePercentLow = hw.RTSS.OnePercentLow, true
		}
		if hw.RTSS.HaveZeroPointOne && hw.RTSS.ZeroPointOneLow > 0 {
			sample.ZeroPointOneLow, sample.HaveZeroPointOneLow = hw.RTSS.ZeroPointOneLow, true
		}
	}
	if hw.HWiNFO.Connected && hw.HWiNFO.UpdatedAt > 0 && now.Unix()-hw.HWiNFO.UpdatedAt <= int64(hwInfoFreshWindow.Seconds()) {
		if hw.HWiNFO.HaveCPUTemp {
			sample.CPUTempC, sample.HaveCPUTemp = hw.HWiNFO.CPUTempC, true
		}
		if hw.HWiNFO.HaveGPUTemp {
			sample.GPUTempC, sample.HaveGPUTemp = hw.HWiNFO.GPUTempC, true
		}
		if hw.HWiNFO.HaveGPUUsage {
			sample.GPULoadPercent, sample.HaveGPULoad = hw.HWiNFO.GPUUsage, true
		}
	}
	return sample
}

func (a *App) gameSessionLoop() {
	ticker := time.NewTicker(gameSessionSampleEvery)
	defer ticker.Stop()
	for {
		select {
		case <-ticker.C:
			a.recordGameSessionSample(time.Now())
		case <-a.quit:
			return
		}
	}
}

func (a *App) recordGameSessionSample(now time.Time) {
	a.mu.Lock()
	defer a.mu.Unlock()
	select {
	case <-a.quit:
		return
	default:
	}

	game := a.activeSessionGameLocked()
	lastIndex := len(a.gameSessions) - 1
	lastIsActive := lastIndex >= 0 && a.gameSessions[lastIndex].Status == "active"
	changed := false
	transitioned := false

	if lastIsActive && (game == "" || a.gameSessions[lastIndex].GameExe != game) {
		session := &a.gameSessions[lastIndex]
		session.Status = "completed"
		session.EndedAt = now.Unix()
		session.ActiveAlertKeys = nil
		changed = true
		transitioned = true
		lastIsActive = false
	}
	if game != "" && !lastIsActive {
		session := GameSession{
			ID: fmt.Sprintf("%d-%s", now.UnixNano(), game),
			GameExe: game,
			Status: "active",
			StartedAt: now.Unix(),
			LastSampleAt: now.Unix(),
			Samples: []GameSessionSample{},
			ActiveAlertKeys: []string{},
		}
		a.gameSessions = append(a.gameSessions, session)
		if len(a.gameSessions) > maxStoredGameSessions {
			a.gameSessions = append([]GameSession(nil), a.gameSessions[len(a.gameSessions)-maxStoredGameSessions:]...)
		}
		lastIndex = len(a.gameSessions) - 1
		lastIsActive = true
		changed = true
		transitioned = true
	}
	if game != "" && lastIsActive {
		sample := a.captureGameSessionSampleLocked(now)
		appendGameSessionSample(&a.gameSessions[lastIndex], sample, a.performanceAlerts)
		changed = true
	}

	if changed && (transitioned || now.Sub(a.sessionLastPersist) >= gameSessionSaveEvery || a.sessionLastPersist.IsZero()) {
		a.persistGameSessionsLocked(now)
	}
}

func (a *App) finishActiveGameSession(now time.Time, status string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if len(a.gameSessions) == 0 {
		return
	}
	last := &a.gameSessions[len(a.gameSessions)-1]
	if last.Status != "active" {
		return
	}
	if status != "stopped" && status != "interrupted" {
		status = "stopped"
	}
	last.Status = status
	last.EndedAt = now.Unix()
	last.ActiveAlertKeys = nil
	a.persistGameSessionsLocked(now)
}

func (a *App) persistGameSessionsLocked(now time.Time) {
	if a.gameSessionStore == nil {
		return
	}
	if err := a.gameSessionStore.save(a.gameSessions); err != nil {
		log.Println("save game session history:", err)
		return
	}
	a.sessionLastPersist = now
}


// GameSessionDetail returns one full sample series for on-demand history viewing.
func (a *App) GameSessionDetail(id string) (GameSession, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	for i := range a.gameSessions {
		if a.gameSessions[i].ID == id {
			return cloneGameSessions([]GameSession{a.gameSessions[i]})[0], true
		}
	}
	return GameSession{}, false
}
