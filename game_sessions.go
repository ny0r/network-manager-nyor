package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const (
	maxStoredGameSessions  = 30
	maxGameSessionSamples  = 360 // 30 minutes at one sample every five seconds
	maxGameSessionTotalSamples = 6000 // keep the persisted JSON file comfortably bounded
	maxGameSessionAlerts   = 100
	maxGameSessionAlertKeys = 50
	maxGameSessionFileSize = 8 << 20
	gameSessionSampleEvery = 5 * time.Second
	gameSessionSaveEvery   = 30 * time.Second
)

type GameSessionMetric struct {
	Count   int     `json:"count"`
	Average float64 `json:"average"`
	Minimum float64 `json:"minimum"`
	Maximum float64 `json:"maximum"`
}

func (m *GameSessionMetric) add(value float64) {
	if math.IsNaN(value) || math.IsInf(value, 0) {
		return
	}
	if m.Count <= 0 {
		m.Count = 1
		m.Average, m.Minimum, m.Maximum = value, value, value
		return
	}
	m.Average += (value - m.Average) / float64(m.Count+1)
	m.Count++
	m.Minimum = math.Min(m.Minimum, value)
	m.Maximum = math.Max(m.Maximum, value)
}

func (m GameSessionMetric) valid(minimum, maximum float64) bool {
	return m.Count > 0 &&
		m.Count <= 10_000_000 &&
		!math.IsNaN(m.Average) && !math.IsInf(m.Average, 0) &&
		!math.IsNaN(m.Minimum) && !math.IsInf(m.Minimum, 0) &&
		!math.IsNaN(m.Maximum) && !math.IsInf(m.Maximum, 0) &&
		m.Minimum >= minimum && m.Maximum <= maximum &&
		m.Minimum <= m.Average && m.Average <= m.Maximum
}

type GameSessionMetrics struct {
	CPUPercent              GameSessionMetric `json:"cpuPercent"`
	MemoryPercent           GameSessionMetric `json:"memoryPercent"`
	FPS                     GameSessionMetric `json:"fps"`
	FrameTimeMS             GameSessionMetric `json:"frameTimeMs"`
	OnePercentLow           GameSessionMetric `json:"onePercentLow"`
	ZeroPointOneLow         GameSessionMetric `json:"zeroPointOneLow"`
	PingMS                  GameSessionMetric `json:"pingMs"`
	PingJitterMS            GameSessionMetric `json:"pingJitterMs"`
	PacketLossPercent       GameSessionMetric `json:"packetLossPercent"`
	GatewayPingMS           GameSessionMetric `json:"gatewayPingMs"`
	GatewayPacketLossPercent GameSessionMetric `json:"gatewayPacketLossPercent"`
	CPUTempC                GameSessionMetric `json:"cpuTempC"`
	GPUTempC                GameSessionMetric `json:"gpuTempC"`
	GPULoadPercent          GameSessionMetric `json:"gpuLoadPercent"`
	DownloadBps             GameSessionMetric `json:"downloadBps"`
	UploadBps               GameSessionMetric `json:"uploadBps"`
}

type GameSessionSample struct {
	At                       int64    `json:"at"`
	CPUPercent               float64  `json:"cpuPercent,omitempty"`
	HaveCPU                  bool     `json:"haveCpu,omitempty"`
	MemoryPercent            float64  `json:"memoryPercent,omitempty"`
	HaveMemory               bool     `json:"haveMemory,omitempty"`
	FPS                      float64  `json:"fps,omitempty"`
	HaveFPS                  bool     `json:"haveFps,omitempty"`
	FrameTimeMS              float64  `json:"frameTimeMs,omitempty"`
	HaveFrameTime            bool     `json:"haveFrameTime,omitempty"`
	OnePercentLow            float64  `json:"onePercentLow,omitempty"`
	HaveOnePercentLow        bool     `json:"haveOnePercentLow,omitempty"`
	ZeroPointOneLow          float64  `json:"zeroPointOneLow,omitempty"`
	HaveZeroPointOneLow      bool     `json:"haveZeroPointOneLow,omitempty"`
	PingMS                   float64  `json:"pingMs,omitempty"`
	HavePing                 bool     `json:"havePing,omitempty"`
	PingJitterMS             float64  `json:"pingJitterMs,omitempty"`
	HavePingJitter            bool     `json:"havePingJitter,omitempty"`
	PacketLossPercent        float64  `json:"packetLossPercent,omitempty"`
	HavePacketLoss           bool     `json:"havePacketLoss,omitempty"`
	GatewayPingMS            float64  `json:"gatewayPingMs,omitempty"`
	HaveGatewayPing          bool     `json:"haveGatewayPing,omitempty"`
	GatewayPacketLossPercent float64  `json:"gatewayPacketLossPercent,omitempty"`
	HaveGatewayPacketLoss    bool     `json:"haveGatewayPacketLoss,omitempty"`
	CPUTempC                 float64  `json:"cpuTempC,omitempty"`
	HaveCPUTemp              bool     `json:"haveCpuTemp,omitempty"`
	GPUTempC                 float64  `json:"gpuTempC,omitempty"`
	HaveGPUTemp              bool     `json:"haveGpuTemp,omitempty"`
	GPULoadPercent           float64  `json:"gpuLoadPercent,omitempty"`
	HaveGPULoad              bool     `json:"haveGpuLoad,omitempty"`
	DownloadBps              float64  `json:"downloadBps,omitempty"`
	UploadBps                float64  `json:"uploadBps,omitempty"`
	HaveBandwidth             bool     `json:"haveBandwidth,omitempty"`
	ActiveAlerts             []string `json:"activeAlerts,omitempty"`
}

type GameSessionAlert struct {
	At      int64  `json:"at"`
	Key     string `json:"key"`
	Message string `json:"message"`
}

type GameSession struct {
	ID              string              `json:"id"`
	GameExe         string              `json:"gameExe"`
	Status          string              `json:"status"` // active | completed | stopped | interrupted
	StartedAt       int64               `json:"startedAt"`
	EndedAt         int64               `json:"endedAt,omitempty"`
	LastSampleAt    int64               `json:"lastSampleAt"`
	SampleCount     int                 `json:"sampleCount"`
	AlertCount      int                 `json:"alertCount"`
	Metrics         GameSessionMetrics  `json:"metrics"`
	Samples         []GameSessionSample `json:"samples"`
	Alerts          []GameSessionAlert  `json:"alerts,omitempty"`
	ActiveAlertKeys []string            `json:"activeAlertKeys,omitempty"`
}

func appendGameSessionSample(session *GameSession, sample GameSessionSample, activeAlerts []PerformanceAlert) {
	if session == nil {
		return
	}
	if sample.At <= 0 {
		sample.At = time.Now().Unix()
	}
	sample.ActiveAlerts = mergeSessionAlertKeys(nil, activeAlerts)
	session.SampleCount++
	session.LastSampleAt = sample.At
	session.Samples = append(session.Samples, sample)
	if len(session.Samples) > maxGameSessionSamples {
		session.Samples = append([]GameSessionSample(nil), session.Samples[len(session.Samples)-maxGameSessionSamples:]...)
	}

	add := func(metric *GameSessionMetric, value float64, valid bool) {
		if valid {
			metric.add(value)
		}
	}
	m := &session.Metrics
	add(&m.CPUPercent, sample.CPUPercent, sample.HaveCPU)
	add(&m.MemoryPercent, sample.MemoryPercent, sample.HaveMemory)
	add(&m.FPS, sample.FPS, sample.HaveFPS)
	add(&m.FrameTimeMS, sample.FrameTimeMS, sample.HaveFrameTime)
	add(&m.OnePercentLow, sample.OnePercentLow, sample.HaveOnePercentLow)
	add(&m.ZeroPointOneLow, sample.ZeroPointOneLow, sample.HaveZeroPointOneLow)
	add(&m.PingMS, sample.PingMS, sample.HavePing)
	add(&m.PingJitterMS, sample.PingJitterMS, sample.HavePingJitter)
	add(&m.PacketLossPercent, sample.PacketLossPercent, sample.HavePacketLoss)
	add(&m.GatewayPingMS, sample.GatewayPingMS, sample.HaveGatewayPing)
	add(&m.GatewayPacketLossPercent, sample.GatewayPacketLossPercent, sample.HaveGatewayPacketLoss)
	add(&m.CPUTempC, sample.CPUTempC, sample.HaveCPUTemp)
	add(&m.GPUTempC, sample.GPUTempC, sample.HaveGPUTemp)
	add(&m.GPULoadPercent, sample.GPULoadPercent, sample.HaveGPULoad)
	add(&m.DownloadBps, sample.DownloadBps, sample.HaveBandwidth)
	add(&m.UploadBps, sample.UploadBps, sample.HaveBandwidth)

	activeKeys := mergeSessionAlertKeys(nil, activeAlerts)
	for _, alert := range activeAlerts {
		if alert.Key == "" || containsString(session.ActiveAlertKeys, alert.Key) {
			continue
		}
		session.AlertCount++
		if len(session.Alerts) < maxGameSessionAlerts {
			session.Alerts = append(session.Alerts, GameSessionAlert{
				At: sample.At, Key: alert.Key, Message: alert.Message,
			})
		}
	}
	session.ActiveAlertKeys = activeKeys
}

func mergeSessionAlertKeys(_ []string, alerts []PerformanceAlert) []string {
	keys := make([]string, 0, len(alerts))
	seen := make(map[string]bool, len(alerts))
	for _, alert := range alerts {
		key := strings.TrimSpace(alert.Key)
		if key == "" || seen[key] || len(keys) >= maxGameSessionAlertKeys {
			continue
		}
		seen[key] = true
		keys = append(keys, key)
	}
	return keys
}

func containsString(values []string, wanted string) bool {
	for _, value := range values {
		if value == wanted {
			return true
		}
	}
	return false
}

type gameSessionStore struct {
	mu   sync.Mutex
	path string
}

func newGameSessionStore(dataDir string) *gameSessionStore {
	return &gameSessionStore{path: filepath.Join(dataDir, "game-sessions.json")}
}

func (st *gameSessionStore) load() ([]GameSession, bool, error) {
	st.mu.Lock()
	defer st.mu.Unlock()

	info, err := os.Stat(st.path)
	if errors.Is(err, os.ErrNotExist) {
		return []GameSession{}, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	if info.IsDir() || info.Size() > maxGameSessionFileSize {
		return nil, false, errors.New("game session history file is outside supported size limits")
	}
	data, err := os.ReadFile(st.path)
	if err != nil {
		return nil, false, err
	}
	var sessions []GameSession
	if err := json.Unmarshal(data, &sessions); err != nil {
		return nil, false, fmt.Errorf("could not read game session history: %w", err)
	}
	sessions = sanitizeGameSessionHistory(sessions)
	recovered := false
	for i := range sessions {
		if sessions[i].Status == "active" {
			sessions[i].Status = "interrupted"
			sessions[i].EndedAt = sessions[i].LastSampleAt
			if sessions[i].EndedAt < sessions[i].StartedAt {
				sessions[i].EndedAt = sessions[i].StartedAt
			}
			sessions[i].ActiveAlertKeys = nil
			recovered = true
		}
	}
	return sessions, recovered, nil
}

func (st *gameSessionStore) save(sessions []GameSession) error {
	st.mu.Lock()
	defer st.mu.Unlock()

	sessions = sanitizeGameSessionHistory(cloneGameSessions(sessions))
	data, err := json.MarshalIndent(sessions, "", "  ")
	if err != nil {
		return err
	}
	if len(data) > maxGameSessionFileSize {
		return errors.New("game session history exceeds the 8 MB storage limit")
	}
	if err := os.MkdirAll(filepath.Dir(st.path), 0o755); err != nil {
		return err
	}
	tmp := st.path + ".tmp"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, st.path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

func sanitizeGameSessionHistory(sessions []GameSession) []GameSession {
	if len(sessions) > maxStoredGameSessions {
		sessions = sessions[len(sessions)-maxStoredGameSessions:]
	}
	out := make([]GameSession, 0, len(sessions))
	for _, session := range sessions {
		session.GameExe = normalizeExe(session.GameExe)
		if session.GameExe == "" || session.StartedAt <= 0 {
			continue
		}
		if len(session.ID) > 180 {
			session.ID = session.ID[:180]
		}
		if session.ID == "" {
			session.ID = fmt.Sprintf("%d-%s", session.StartedAt, session.GameExe)
		}
		switch session.Status {
		case "active", "completed", "stopped", "interrupted":
		default:
			session.Status = "completed"
		}
		if session.LastSampleAt < session.StartedAt {
			session.LastSampleAt = session.StartedAt
		}
		if session.EndedAt > 0 {
			if session.EndedAt < session.StartedAt {
				session.EndedAt = session.StartedAt
			}
			if session.EndedAt < session.LastSampleAt {
				session.LastSampleAt = session.EndedAt
			}
		}
		if len(session.Samples) > maxGameSessionSamples {
			session.Samples = append([]GameSessionSample(nil), session.Samples[len(session.Samples)-maxGameSessionSamples:]...)
		}
		for i := range session.Samples {
			sample := &session.Samples[i]
			if sample.At < session.StartedAt || (session.EndedAt > 0 && sample.At > session.EndedAt) {
				*sample = GameSessionSample{}
				continue
			}
			sanitizeSessionSample(sample)
		}
		filtered := session.Samples[:0]
		for _, sample := range session.Samples {
			if sample.At > 0 {
				filtered = append(filtered, sample)
			}
		}
		session.Samples = filtered
		if session.SampleCount < len(session.Samples) {
			session.SampleCount = len(session.Samples)
		}
		if session.SampleCount > 10_000_000 {
			session.SampleCount = 10_000_000
		}
		session.ActiveAlertKeys = sanitizeAlertKeys(session.ActiveAlertKeys)
		if session.AlertCount < len(session.Alerts) { session.AlertCount = len(session.Alerts) }
		if session.AlertCount > 10_000_000 { session.AlertCount = 10_000_000 }
		if len(session.Alerts) > maxGameSessionAlerts {
			session.Alerts = session.Alerts[len(session.Alerts)-maxGameSessionAlerts:]
		}
		alerts := session.Alerts[:0]
		for _, alert := range session.Alerts {
			if alert.At >= session.StartedAt && alert.Key != "" && len(alert.Key) <= 64 {
				if len(alert.Message) > 512 {
					alert.Message = alert.Message[:512]
				}
				alerts = append(alerts, alert)
			}
		}
		session.Alerts = alerts
		sanitizeSessionMetrics(&session.Metrics)
		out = append(out, session)
	}

	// Keep the most recent timeline points across all sessions. Older session
	// summaries and whole-session aggregates remain available after their
	// detailed sample arrays are trimmed.
	remaining := maxGameSessionTotalSamples
	for i := len(out) - 1; i >= 0; i-- {
		if len(out[i].Samples) > remaining {
			out[i].Samples = append([]GameSessionSample(nil), out[i].Samples[len(out[i].Samples)-remaining:]...)
		}
		remaining -= len(out[i].Samples)
		if remaining <= 0 {
			for older := i - 1; older >= 0; older-- {
				out[older].Samples = nil
			}
			break
		}
	}
	return out
}

func sanitizeAlertKeys(keys []string) []string {
	out := make([]string, 0, minInt(len(keys), maxGameSessionAlertKeys))
	seen := map[string]bool{}
	for _, key := range keys {
		key = strings.TrimSpace(key)
		if key == "" || len(key) > 64 || seen[key] || len(out) >= maxGameSessionAlertKeys {
			continue
		}
		seen[key] = true
		out = append(out, key)
	}
	return out
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func sanitizeSessionSample(s *GameSessionSample) {
	check := func(value *float64, valid *bool, min, max float64) {
		if !*valid {
			*value = 0
			return
		}
		if math.IsNaN(*value) || math.IsInf(*value, 0) || *value < min || *value > max {
			*value = 0
			*valid = false
		}
	}
	check(&s.CPUPercent, &s.HaveCPU, 0, 100)
	check(&s.MemoryPercent, &s.HaveMemory, 0, 100)
	check(&s.FPS, &s.HaveFPS, 0.1, 1000)
	check(&s.FrameTimeMS, &s.HaveFrameTime, 0.01, 1000)
	check(&s.OnePercentLow, &s.HaveOnePercentLow, 0.1, 1000)
	check(&s.ZeroPointOneLow, &s.HaveZeroPointOneLow, 0.1, 1000)
	check(&s.PingMS, &s.HavePing, 0, 10000)
	check(&s.PingJitterMS, &s.HavePingJitter, 0, 10000)
	check(&s.PacketLossPercent, &s.HavePacketLoss, 0, 100)
	check(&s.GatewayPingMS, &s.HaveGatewayPing, 0, 10000)
	check(&s.GatewayPacketLossPercent, &s.HaveGatewayPacketLoss, 0, 100)
	check(&s.CPUTempC, &s.HaveCPUTemp, -10, 150)
	check(&s.GPUTempC, &s.HaveGPUTemp, -10, 150)
	check(&s.GPULoadPercent, &s.HaveGPULoad, 0, 100)
	check(&s.DownloadBps, &s.HaveBandwidth, 0, 1e15)
	check(&s.UploadBps, &s.HaveBandwidth, 0, 1e15)
	s.ActiveAlerts = sanitizeAlertKeys(s.ActiveAlerts)
}

func sanitizeSessionMetrics(metrics *GameSessionMetrics) {
	metrics.CPUPercent = sanitizeSummary(metrics.CPUPercent, 0, 100)
	metrics.MemoryPercent = sanitizeSummary(metrics.MemoryPercent, 0, 100)
	metrics.FPS = sanitizeSummary(metrics.FPS, 0.1, 1000)
	metrics.FrameTimeMS = sanitizeSummary(metrics.FrameTimeMS, 0.01, 1000)
	metrics.OnePercentLow = sanitizeSummary(metrics.OnePercentLow, 0.1, 1000)
	metrics.ZeroPointOneLow = sanitizeSummary(metrics.ZeroPointOneLow, 0.1, 1000)
	metrics.PingMS = sanitizeSummary(metrics.PingMS, 0, 10000)
	metrics.PingJitterMS = sanitizeSummary(metrics.PingJitterMS, 0, 10000)
	metrics.PacketLossPercent = sanitizeSummary(metrics.PacketLossPercent, 0, 100)
	metrics.GatewayPingMS = sanitizeSummary(metrics.GatewayPingMS, 0, 10000)
	metrics.GatewayPacketLossPercent = sanitizeSummary(metrics.GatewayPacketLossPercent, 0, 100)
	metrics.CPUTempC = sanitizeSummary(metrics.CPUTempC, -10, 150)
	metrics.GPUTempC = sanitizeSummary(metrics.GPUTempC, -10, 150)
	metrics.GPULoadPercent = sanitizeSummary(metrics.GPULoadPercent, 0, 100)
	metrics.DownloadBps = sanitizeSummary(metrics.DownloadBps, 0, 1e15)
	metrics.UploadBps = sanitizeSummary(metrics.UploadBps, 0, 1e15)
}

func sanitizeSummary(metric GameSessionMetric, minimum, maximum float64) GameSessionMetric {
	if !metric.valid(minimum, maximum) {
		return GameSessionMetric{}
	}
	return metric
}

func cloneGameSessions(sessions []GameSession) []GameSession {
	out := make([]GameSession, len(sessions))
	copy(out, sessions)
	for i := range out {
		out[i].Samples = append([]GameSessionSample(nil), sessions[i].Samples...)
		for j := range out[i].Samples {
			out[i].Samples[j].ActiveAlerts = append([]string(nil), sessions[i].Samples[j].ActiveAlerts...)
		}
		out[i].Alerts = append([]GameSessionAlert(nil), sessions[i].Alerts...)
		out[i].ActiveAlertKeys = append([]string(nil), sessions[i].ActiveAlertKeys...)
	}
	return out
}

func gameSessionDuration(session GameSession, now time.Time) time.Duration {
	if session.StartedAt <= 0 {
		return 0
	}
	end := session.EndedAt
	if end == 0 {
		end = now.Unix()
	}
	if end < session.StartedAt {
		return 0
	}
	return time.Duration(end-session.StartedAt) * time.Second
}


// cloneGameSessionSummaries returns only lightweight metadata for the dashboard's
// frequent state poll. Full samples and alert messages are fetched on demand.
func cloneGameSessionSummaries(sessions []GameSession) []GameSession {
	out := make([]GameSession, len(sessions))
	for i := range sessions {
		out[i] = sessions[i]
		out[i].Samples = nil
		out[i].ActiveAlertKeys = nil
		out[i].AlertCount = maxInt(out[i].AlertCount, len(sessions[i].Alerts))
		out[i].Alerts = nil
	}
	return out
}

func maxInt(a, b int) int {
	if a > b { return a }
	return b
}
