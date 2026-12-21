package main

import (
	"crypto/rand"
	"crypto/subtle"
	_ "embed"
	"encoding/csv"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"
)

//go:embed web/index.html
var indexHTML []byte

const basePort = 47653

type Server struct {
	app   *App
	token string
	port  int
	srv   *http.Server
}

func newToken() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func startServer(app *App) (*Server, error) {
	var ln net.Listener
	var err error
	port := 0
	for p := basePort; p < basePort+20; p++ {
		ln, err = net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", p))
		if err == nil {
			port = p
			break
		}
	}
	if ln == nil {
		if ln, err = net.Listen("tcp", "127.0.0.1:0"); err != nil {
			return nil, err
		}
		port = ln.Addr().(*net.TCPAddr).Port
	}
	s := &Server{app: app, token: newToken(), port: port}
	mux := http.NewServeMux()
	mux.HandleFunc("/", s.handleIndex)
	mux.HandleFunc("/api/state", s.api(http.MethodGet, s.handleState))
	mux.HandleFunc("/api/sessions/detail", s.api(http.MethodGet, s.handleGameSessionDetail))
	mux.HandleFunc("/api/sessions/export", s.api(http.MethodGet, s.handleGameSessionsExport))
	mux.HandleFunc("/api/mode", s.api(http.MethodPost, s.handleMode))
	mux.HandleFunc("/api/settings", s.api(http.MethodPost, s.handleSettings))
	mux.HandleFunc("/api/processes", s.api(http.MethodGet, s.handleProcesses))
	mux.HandleFunc("/api/system/processes", s.api(http.MethodGet, s.handleSystemProcesses))
	mux.HandleFunc("/api/system/terminate", s.api(http.MethodPost, s.handleTerminateProcess))
	mux.HandleFunc("/api/system/security/check", s.api(http.MethodPost, s.handleSecurityCheck))
	mux.HandleFunc("/api/sensors/hwinfo/browse", s.api(http.MethodPost, s.handleHWiNFOBrowse))
	mux.HandleFunc("/api/network/traceroute", s.api(http.MethodPost, s.handleNetworkTraceroute))
	mux.HandleFunc("/api/network/dns", s.api(http.MethodPost, s.handleNetworkDNS))
	mux.HandleFunc("/api/downloads/add", s.api(http.MethodPost, s.handleDLAdd))
	mux.HandleFunc("/api/downloads/action", s.api(http.MethodPost, s.handleDLAction))
	mux.HandleFunc("/api/update/check", s.api(http.MethodPost, func(w http.ResponseWriter, r *http.Request) {
		go s.app.updater.Check()
		writeJSON(w, 200, map[string]bool{"ok": true})
	}))
	mux.HandleFunc("/api/update/apply", s.api(http.MethodPost, func(w http.ResponseWriter, r *http.Request) {
		s.app.updater.Apply()
		writeJSON(w, 200, map[string]bool{"ok": true})
	}))
	mux.HandleFunc("/api/show", s.api(http.MethodPost, s.handleShow))
	mux.HandleFunc("/api/quit", s.api(http.MethodPost, s.handleQuit))
	s.srv = &http.Server{Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	go func() { _ = s.srv.Serve(ln) }()
	return s, nil
}

func (s *Server) URL() string {
	return fmt.Sprintf("http://127.0.0.1:%d/?t=%s", s.port, s.token)
}

func (s *Server) hostOK(r *http.Request) bool {
	h := strings.ToLower(r.Host)
	return h == fmt.Sprintf("127.0.0.1:%d", s.port) || h == fmt.Sprintf("localhost:%d", s.port)
}

func (s *Server) tokenOK(r *http.Request) bool {
	if t := r.Header.Get("X-NYOR-Token"); t != "" {
		return subtle.ConstantTimeCompare([]byte(t), []byte(s.token)) == 1
	}
	if c, err := r.Cookie("nyor"); err == nil {
		return subtle.ConstantTimeCompare([]byte(c.Value), []byte(s.token)) == 1
	}
	return false
}

func (s *Server) handleIndex(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" || r.Method != http.MethodGet || !s.hostOK(r) {
		http.NotFound(w, r)
		return
	}
	q := r.URL.Query().Get("t")
	if q != "" && subtle.ConstantTimeCompare([]byte(q), []byte(s.token)) == 1 {
		http.SetCookie(w, &http.Cookie{Name: "nyor", Value: s.token, Path: "/", HttpOnly: true, SameSite: http.SameSiteStrictMode})
	} else if !s.tokenOK(r) {
		http.Error(w, "NYOR Network Manager: open it from the app or tray icon.", http.StatusForbidden)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "default-src 'self'; style-src 'self' 'unsafe-inline'; script-src 'self' 'unsafe-inline'; img-src 'self' data:; connect-src 'self'")
	_, _ = w.Write(indexHTML)
}

func (s *Server) api(method string, h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != method || !s.hostOK(r) || !s.tokenOK(r) {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		if o := r.Header.Get("Origin"); o != "" && o != "http://"+r.Host {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		if method == http.MethodPost {
			r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
		}
		w.Header().Set("Cache-Control", "no-store")
		h(w, r)
	}
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}


func (s *Server) handleNetworkTraceroute(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Target string `json:"target"`
	}
	if json.NewDecoder(r.Body).Decode(&input) != nil {
		writeJSON(w, 400, map[string]string{"error": "invalid traceroute request"})
		return
	}
	target, err := validateNetworkTarget(input.Target)
	if err != nil {
		writeJSON(w, 400, map[string]string{"error": err.Error()})
		return
	}
	started := time.Now()
	output, traceErr := runTraceroute(target)
	result := tracerouteResult{
		Target: target, ElapsedMS: time.Since(started).Milliseconds(),
		Output: output,
	}
	if traceErr != nil {
		result.Error = traceErr.Error()
	}
	writeJSON(w, 200, result)
}

func (s *Server) handleNetworkDNS(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Target string `json:"target"`
	}
	if json.NewDecoder(r.Body).Decode(&input) != nil {
		writeJSON(w, 400, map[string]string{"error": "invalid DNS lookup request"})
		return
	}
	target, err := validateNetworkTarget(input.Target)
	if err != nil {
		writeJSON(w, 400, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, 200, lookupSystemDNS(target))
}

func (s *Server) handleState(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, s.app.Snapshot())
}

func (s *Server) handleMode(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Mode string `json:"mode"`
	}
	if json.NewDecoder(r.Body).Decode(&in) != nil || (in.Mode != "auto" && in.Mode != "gaming" && in.Mode != "normal") {
		writeJSON(w, 400, map[string]string{"error": "bad mode"})
		return
	}
	s.app.SetMode(in.Mode)
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (s *Server) handleSettings(w http.ResponseWriter, r *http.Request) {
	in := s.app.Settings() // start from current so missing fields keep their value
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeJSON(w, 400, map[string]string{"error": "bad settings"})
		return
	}
	out, err := s.app.UpdateSettings(in)
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, 200, out)
}

func (s *Server) handleProcesses(w http.ResponseWriter, r *http.Request) {
	seen := map[string]bool{}
	var names []string
	for _, p := range listProcesses() {
		n := strings.ToLower(p.Name)
		if !seen[n] && strings.HasSuffix(n, ".exe") && !systemExe[n] {
			seen[n] = true
			names = append(names, n)
		}
	}
	sort.Strings(names)
	writeJSON(w, 200, names)
}


func (s *Server) handleSystemProcesses(w http.ResponseWriter, r *http.Request) {
	s.app.mu.Lock()
	gamePIDs := make(map[uint32]bool, len(s.app.gamePIDs))
	for _, pid := range s.app.gamePIDs {
		gamePIDs[pid] = true
	}
	customGames := make(map[string]bool, len(s.app.set.CustomGames))
	for _, name := range s.app.set.CustomGames {
		customGames[name] = true
	}
	s.app.mu.Unlock()

	processes := listProcessDetails()
	for i := range processes {
		name := strings.ToLower(processes[i].Name)
		if gamePIDs[processes[i].PID] || builtinGames[name] || customGames[name] {
			processes[i].CanTerminate = false
		}
	}
	writeJSON(w, 200, processes)
}

func (s *Server) handleTerminateProcess(w http.ResponseWriter, r *http.Request) {
	var in struct {
		PID  uint32 `json:"pid"`
		Name string `json:"name"`
	}
	if json.NewDecoder(r.Body).Decode(&in) != nil || in.PID <= 4 || in.Name == "" {
		writeJSON(w, 400, map[string]string{"error": "bad process request"})
		return
	}

	name := strings.ToLower(strings.TrimSpace(in.Name))
	if isProtectedProcess(name) || builtinGames[name] || name == "nyor.exe" || name == "nyor-network-manager.exe" {
		writeJSON(w, 403, map[string]string{"error": "this process is protected"})
		return
	}

	s.app.mu.Lock()
	for _, pid := range s.app.gamePIDs {
		if pid == in.PID {
			s.app.mu.Unlock()
			writeJSON(w, 409, map[string]string{"error": "NYOR will not end a detected game process"})
			return
		}
	}
	customGame := false
	for _, game := range s.app.set.CustomGames {
		if game == name {
			customGame = true
			break
		}
	}
	s.app.mu.Unlock()
	if customGame {
		writeJSON(w, 403, map[string]string{"error": "this executable is registered as a game and is protected"})
		return
	}

	found := false
	for _, p := range listProcesses() {
		if p.PID == in.PID {
			found = strings.EqualFold(p.Name, name)
			break
		}
	}
	if !found {
		writeJSON(w, 409, map[string]string{"error": "process changed or closed; refresh the list"})
		return
	}
	if err := terminateProcess(in.PID, name); err != nil {
		writeJSON(w, 403, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (s *Server) handleSecurityCheck(w http.ResponseWriter, r *http.Request) {
	go s.app.RefreshSecurity()
	writeJSON(w, http.StatusAccepted, map[string]bool{"ok": true})
}


func (s *Server) handleHWiNFOBrowse(w http.ResponseWriter, r *http.Request) {
	path, err := browseHWiNFOLog()
	if err != nil {
		writeJSON(w, 400, map[string]string{"error": err.Error()})
		return
	}
	if path == "" {
		writeJSON(w, 200, map[string]any{"cancelled": true})
		return
	}

	settings := s.app.Settings()
	settings.HWiNFOLogPath = path
	updated, err := s.app.UpdateSettings(settings)
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, 200, map[string]any{"path": updated.HWiNFOLogPath, "cancelled": false})
}

func (s *Server) handleDLAdd(w http.ResponseWriter, r *http.Request) {
	var in struct {
		URL string `json:"url"`
	}
	if json.NewDecoder(r.Body).Decode(&in) != nil {
		writeJSON(w, 400, map[string]string{"error": "bad request"})
		return
	}
	d, err := s.app.dm.Add(in.URL)
	if err != nil {
		writeJSON(w, 400, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, 200, d)
}

func (s *Server) handleDLAction(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ID     string `json:"id"`
		Action string `json:"action"`
	}
	if json.NewDecoder(r.Body).Decode(&in) != nil {
		writeJSON(w, 400, map[string]string{"error": "bad request"})
		return
	}
	switch in.Action {
	case "pause":
		s.app.dm.Pause(in.ID)
	case "resume":
		s.app.dm.Resume(in.ID)
	case "remove":
		s.app.dm.Remove(in.ID)
	case "open":
		if p, ok := s.app.dm.FilePath(in.ID); ok {
			revealInFolder(p)
		}
	default:
		writeJSON(w, 400, map[string]string{"error": "bad action"})
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (s *Server) handleShow(w http.ResponseWriter, r *http.Request) {
	if s.app.showUI != nil {
		go s.app.showUI()
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (s *Server) handleQuit(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, map[string]bool{"ok": true})
	go func() { time.Sleep(150 * time.Millisecond); s.app.Quit() }()
}

// Processes that are never games; hidden from the "pick a running app" list.
var systemExe = map[string]bool{
	"system": true, "registry": true,
	"svchost.exe": true, "csrss.exe": true, "wininit.exe": true, "winlogon.exe": true,
	"services.exe": true, "lsass.exe": true, "smss.exe": true, "dwm.exe": true, "explorer.exe": true,
	"conhost.exe": true, "fontdrvhost.exe": true, "taskhostw.exe": true, "sihost.exe": true,
	"ctfmon.exe": true, "runtimebroker.exe": true, "searchhost.exe": true,
	"startmenuexperiencehost.exe": true, "textinputhost.exe": true, "shellexperiencehost.exe": true,
	"dllhost.exe": true, "audiodg.exe": true, "spoolsv.exe": true, "wudfhost.exe": true,
	"msedgewebview2.exe": true, "securityhealthsystray.exe": true, "securityhealthservice.exe": true,
	"searchindexer.exe": true, "msmpeng.exe": true, "mpdefendercoreservice.exe": true,
	"mpcmdrun.exe": true, "trustedinstaller.exe": true, "tiworker.exe": true,
	"wmiprvse.exe": true, "wmiapsrv.exe": true, "applicationframehost.exe": true,
	"nyor.exe": true, "nyor-network-manager.exe": true,
}


func (s *Server) handleGameSessionDetail(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.URL.Query().Get("id"))
	if id == "" || len(id) > 180 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid game session ID"})
		return
	}
	session, ok := s.app.GameSessionDetail(id)
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "game session not found"})
		return
	}
	writeJSON(w, http.StatusOK, session)
}

func csvFloat(value float64, available bool) string {
	if !available {
		return ""
	}
	return strconv.FormatFloat(value, 'f', 2, 64)
}

func (s *Server) handleGameSessionsExport(w http.ResponseWriter, r *http.Request) {
	s.app.mu.Lock()
	sessions := sanitizeGameSessionHistory(cloneGameSessions(s.app.gameSessions))
	s.app.mu.Unlock()

	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", "attachment; filename=nyor-game-sessions.csv")
	w.Header().Set("Cache-Control", "no-store")
	writer := csv.NewWriter(w)
	header := []string{
		"session_id", "game_executable", "status", "started_at_utc", "ended_at_utc",
		"sample_at_utc", "cpu_percent", "memory_percent", "fps", "frame_time_ms",
		"one_percent_low", "zero_point_one_low", "internet_ping_ms", "ping_jitter_ms",
		"packet_loss_percent", "gateway_ping_ms", "gateway_packet_loss_percent",
		"cpu_temperature_c", "gpu_temperature_c", "gpu_load_percent",
		"download_bytes_per_second", "upload_bytes_per_second",
		"active_alerts", "alert_events",
	}
	if err := writer.Write(header); err != nil {
		return
	}

	formatTime := func(value int64) string {
		if value <= 0 {
			return ""
		}
		return time.Unix(value, 0).UTC().Format(time.RFC3339)
	}
	for _, session := range sessions {
		started, ended := formatTime(session.StartedAt), formatTime(session.EndedAt)
		eventsByTime := make(map[int64][]string, len(session.Alerts))
		for _, alert := range session.Alerts {
			eventsByTime[alert.At] = append(eventsByTime[alert.At], alert.Key+": "+alert.Message)
		}
		if len(session.Samples) == 0 {
			row := make([]string, len(header))
			row[0], row[1], row[2], row[3], row[4] = session.ID, session.GameExe, session.Status, started, ended
			_ = writer.Write(row)
			continue
		}
		for _, sample := range session.Samples {
			row := []string{
				session.ID, session.GameExe, session.Status, started, ended,
				formatTime(sample.At),
				csvFloat(sample.CPUPercent, sample.HaveCPU),
				csvFloat(sample.MemoryPercent, sample.HaveMemory),
				csvFloat(sample.FPS, sample.HaveFPS),
				csvFloat(sample.FrameTimeMS, sample.HaveFrameTime),
				csvFloat(sample.OnePercentLow, sample.HaveOnePercentLow),
				csvFloat(sample.ZeroPointOneLow, sample.HaveZeroPointOneLow),
				csvFloat(sample.PingMS, sample.HavePing),
				csvFloat(sample.PingJitterMS, sample.HavePingJitter),
				csvFloat(sample.PacketLossPercent, sample.HavePacketLoss),
				csvFloat(sample.GatewayPingMS, sample.HaveGatewayPing),
				csvFloat(sample.GatewayPacketLossPercent, sample.HaveGatewayPacketLoss),
				csvFloat(sample.CPUTempC, sample.HaveCPUTemp),
				csvFloat(sample.GPUTempC, sample.HaveGPUTemp),
				csvFloat(sample.GPULoadPercent, sample.HaveGPULoad),
				csvFloat(sample.DownloadBps, sample.HaveBandwidth),
				csvFloat(sample.UploadBps, sample.HaveBandwidth),
				strings.Join(sample.ActiveAlerts, "; "),
				strings.Join(eventsByTime[sample.At], "; "),
			}
			if err := writer.Write(row); err != nil {
				return
			}
		}
	}
	writer.Flush()
}
