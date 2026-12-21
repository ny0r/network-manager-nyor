package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
)

// GameProfile overrides the global gaming behavior for one executable.
type GameProfile struct {
	Action         string `json:"action"`         // limit | pause
	LimitKBps      int    `json:"limitKBps"`
	BoostPriority  bool   `json:"boostPriority"`
	OverlayLayout  string `json:"overlayLayout,omitempty"`  // inherit | compact | expanded
	OverlayPosition string `json:"overlayPosition,omitempty"` // inherit | top-right | top-left | bottom-right | bottom-left
}

// Settings are stored locally in settings.json next to the EXE (portable).
type Settings struct {
	Mode             string   `json:"mode"`             // auto | gaming | normal
	GamingAction     string   `json:"gamingAction"`     // limit | pause
	GamingLimitKBps  int      `json:"gamingLimitKBps"`  // download cap while gaming
	RestoreDelaySec  int      `json:"restoreDelaySec"`  // wait after game closes before restoring speed
	CustomGames      []string               `json:"customGames"`      // extra exe names
	GameProfiles     map[string]GameProfile `json:"gameProfiles"`     // per-game overrides
	PingTarget       string   `json:"pingTarget"`       // host or IP
	StartWithWindows bool     `json:"startWithWindows"` // mirrors the Run registry key
	BoostPriority    bool     `json:"boostPriority"`    // raise game process priority while gaming
	OverlayEnabled      bool   `json:"overlayEnabled"`      // show the click-through in-game network overlay
	OverlayPosition     string `json:"overlayPosition"`     // top-right | top-left | bottom-right | bottom-left
	OverlayLayout       string `json:"overlayLayout"`       // compact | expanded
	OverlayOpacity      int    `json:"overlayOpacity"`      // 40..100
	OverlayShowNetwork  bool   `json:"overlayShowNetwork"`
	OverlayShowHardware bool   `json:"overlayShowHardware"`
	DownloadDir         string `json:"downloadDir"`
	HWiNFOLogPath    string   `json:"hwinfoLogPath"` // optional live sensor CSV selected from HWiNFO
	AutoCheckUpdates bool     `json:"autoCheckUpdates"`
	PerformanceAlerts PerformanceAlertSettings `json:"performanceAlerts"`
}

func defaultSettings(dataDir string) Settings {
	home, _ := os.UserHomeDir()
	dl := filepath.Join(home, "Downloads", "NYOR")
	if home == "" {
		dl = filepath.Join(dataDir, "Downloads")
	}
	return Settings{
		Mode:             "auto",
		GamingAction:     "limit",
		GamingLimitKBps:  256,
		RestoreDelaySec:  8,
		CustomGames:      []string{},
		GameProfiles:     map[string]GameProfile{},
		PingTarget:       "1.1.1.1",
		BoostPriority:    true,
		OverlayEnabled:      true,
		OverlayPosition:     "top-right",
		OverlayLayout:       "expanded",
		OverlayOpacity:      88,
		OverlayShowNetwork:  true,
		OverlayShowHardware: true,
		AutoCheckUpdates:    true,
		PerformanceAlerts: PerformanceAlertSettings{Enabled: true, CPUPercent: 90, MemoryPercent: 90, CPUTempC: 90, GPUTempC: 85, FPSBelow: 45, PingMS: 150, PacketLossPercent: 3},
		DownloadDir:      dl,
	}
}


func validOverlayPosition(position string) bool {
	switch position {
	case "top-right", "top-left", "bottom-right", "bottom-left":
		return true
	default:
		return false
	}
}

// normalizeExe lowercases and makes sure the name ends in .exe.
func normalizeExe(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	s = filepath.Base(strings.ReplaceAll(s, "\\", "/"))
	if s == "" || s == "." || s == ".." || s == "/" || strings.ContainsAny(s, `<>:"|?*`) || strings.ContainsAny(s, "\x00\r\n") {
		return ""
	}
	if !strings.HasSuffix(s, ".exe") {
		s += ".exe"
	}
	if len(s) > 120 {
		return ""
	}
	return s
}

// sanitize clamps every field to a sane value.
func (s *Settings) sanitize(def Settings) {
	switch s.Mode {
	case "auto", "gaming", "normal":
	default:
		s.Mode = "auto"
	}
	if s.GamingAction != "limit" && s.GamingAction != "pause" {
		s.GamingAction = "limit"
	}
	if s.GamingLimitKBps < 16 {
		s.GamingLimitKBps = 16
	}
	if s.GamingLimitKBps > 1000000 {
		s.GamingLimitKBps = 1000000
	}
	if s.RestoreDelaySec < 0 {
		s.RestoreDelaySec = 0
	}
	if s.RestoreDelaySec > 300 {
		s.RestoreDelaySec = 300
	}
	seen := map[string]bool{}
	games := []string{}
	for _, g := range s.CustomGames {
		if n := normalizeExe(g); n != "" && !seen[n] {
			seen[n] = true
			games = append(games, n)
		}
	}
	sort.Strings(games)
	s.CustomGames = games

	profiles := make(map[string]GameProfile)
	for exe, profile := range s.GameProfiles {
		n := normalizeExe(exe)
		if n == "" || len(profiles) >= 100 {
			continue
		}
		if profile.Action != "limit" && profile.Action != "pause" {
			profile.Action = s.GamingAction
		}
		if profile.LimitKBps < 16 {
			profile.LimitKBps = s.GamingLimitKBps
		}
		if profile.LimitKBps > 1000000 {
			profile.LimitKBps = 1000000
		}
		if profile.OverlayLayout != "compact" && profile.OverlayLayout != "expanded" {
			profile.OverlayLayout = ""
		}
		if !validOverlayPosition(profile.OverlayPosition) {
			profile.OverlayPosition = ""
		}
		profiles[n] = profile
	}
	s.GameProfiles = profiles

	s.PingTarget = strings.TrimSpace(s.PingTarget)
	if s.PingTarget == "" || len(s.PingTarget) > 253 || strings.ContainsAny(s.PingTarget, " /\\\"'") {
		s.PingTarget = def.PingTarget
	}
	if s.OverlayLayout != "compact" && s.OverlayLayout != "expanded" {
		s.OverlayLayout = def.OverlayLayout
	}
	if !validOverlayPosition(s.OverlayPosition) {
		s.OverlayPosition = def.OverlayPosition
	}
	if s.OverlayOpacity < 40 {
		s.OverlayOpacity = 40
	}
	if s.OverlayOpacity > 100 {
		s.OverlayOpacity = 100
	}

	s.PerformanceAlerts.sanitize(def.PerformanceAlerts)

	s.HWiNFOLogPath = strings.TrimSpace(s.HWiNFOLogPath)
	if s.HWiNFOLogPath != "" {
		s.HWiNFOLogPath = filepath.Clean(s.HWiNFOLogPath)
		if !filepath.IsAbs(s.HWiNFOLogPath) || len(s.HWiNFOLogPath) > 1024 || !strings.EqualFold(filepath.Ext(s.HWiNFOLogPath), ".csv") {
			s.HWiNFOLogPath = def.HWiNFOLogPath
		}
	}
	s.DownloadDir = strings.TrimSpace(s.DownloadDir)
	if s.DownloadDir == "" || !filepath.IsAbs(s.DownloadDir) {
		s.DownloadDir = def.DownloadDir
	}
}

type settingsStore struct {
	mu   sync.Mutex
	path string
	def  Settings
}

func (st *settingsStore) load() Settings {
	st.mu.Lock()
	defer st.mu.Unlock()
	s := st.def
	if b, err := os.ReadFile(st.path); err == nil {
		_ = json.Unmarshal(b, &s)
	}
	s.sanitize(st.def)
	return s
}

func (st *settingsStore) save(s Settings) error {
	st.mu.Lock()
	defer st.mu.Unlock()
	b, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	tmp := st.path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, st.path)
}

// pickDataDir prefers a folder next to the EXE (portable); falls back to %APPDATA%.
func pickDataDir() string {
	exe, err := os.Executable()
	if err == nil {
		dir := filepath.Join(filepath.Dir(exe), "NYOR-Data")
		if os.MkdirAll(dir, 0o755) == nil {
			probe := filepath.Join(dir, ".w")
			if os.WriteFile(probe, []byte("x"), 0o644) == nil {
				_ = os.Remove(probe)
				return dir
			}
		}
	}
	base, err := os.UserConfigDir()
	if err != nil || base == "" {
		base = os.TempDir()
	}
	dir := filepath.Join(base, "NYOR")
	_ = os.MkdirAll(dir, 0o755)
	return dir
}
