package main

import (
	"encoding/json"
	"math"
	"os"
	"strconv"
	"path/filepath"
	"testing"
	"time"
)

func TestGameSessionMetricSummary(t *testing.T) {
	var metric GameSessionMetric
	metric.add(40)
	metric.add(60)
	metric.add(50)
	if metric.Count != 3 || metric.Average != 50 || metric.Minimum != 40 || metric.Maximum != 60 {
		t.Fatalf("unexpected metric summary: %+v", metric)
	}
	if metric.valid(0, 100) != true || metric.valid(0, 45) {
		t.Fatalf("metric range validation failed: %+v", metric)
	}
	metric.add(math.NaN())
	metric.add(math.Inf(1))
	if metric.Count != 3 {
		t.Fatalf("invalid readings changed summary count: %+v", metric)
	}
}

func TestAppendGameSessionSampleStoresOnlyAvailableReadings(t *testing.T) {
	session := GameSession{
		ID: "123-dota2.exe", GameExe: "dota2.exe", Status: "active",
		StartedAt: 123, Samples: []GameSessionSample{},
	}
	sample := GameSessionSample{
		At: 128, CPUPercent: 75, HaveCPU: true,
		MemoryPercent: 82, HaveMemory: true,
		FPS: 120, HaveFPS: true,
		PingMS: 42, HavePing: true,
		PingJitterMS: 2.5, HavePingJitter: true,
		PacketLossPercent: 1, HavePacketLoss: true,
	}
	alerts := []PerformanceAlert{{Key: "cpu", Title: "High CPU", Message: "High CPU usage: 95%"}}
	appendGameSessionSample(&session, sample, alerts)
	appendGameSessionSample(&session, GameSessionSample{At: 133, HaveCPU: true, CPUPercent: 50}, nil)

	if session.SampleCount != 2 || len(session.Samples) != 2 {
		t.Fatalf("unexpected sample counts: count=%d samples=%d", session.SampleCount, len(session.Samples))
	}
	if session.Metrics.CPUPercent.Count != 2 || session.Metrics.CPUPercent.Average != 62.5 {
		t.Fatalf("CPU average incorrect: %+v", session.Metrics.CPUPercent)
	}
	if session.Metrics.FPS.Count != 1 || session.Metrics.PingMS.Count != 1 || session.Metrics.PingJitterMS.Count != 1 {
		t.Fatalf("unavailable metrics should not be counted: %+v", session.Metrics)
	}
	if len(session.Alerts) != 1 || session.Alerts[0].Key != "cpu" {
		t.Fatalf("expected one alert event: %+v", session.Alerts)
	}
	if session.Samples[1].HaveFPS {
		t.Fatal("missing FPS must remain unavailable, not become zero")
	}
}

func TestGameSessionRetainsOnlyLatestSamples(t *testing.T) {
	session := GameSession{GameExe: "dota2.exe", StartedAt: 1}
	for i := 1; i <= maxGameSessionSamples+20; i++ {
		appendGameSessionSample(&session, GameSessionSample{At: int64(i), CPUPercent: float64(i % 100), HaveCPU: true}, nil)
	}
	if len(session.Samples) != maxGameSessionSamples {
		t.Fatalf("retained %d samples, want %d", len(session.Samples), maxGameSessionSamples)
	}
	if session.Samples[0].At != 21 || session.Samples[len(session.Samples)-1].At != int64(maxGameSessionSamples+20) {
		t.Fatalf("history did not retain the most recent samples: first=%d last=%d", session.Samples[0].At, session.Samples[len(session.Samples)-1].At)
	}
	if session.SampleCount != maxGameSessionSamples+20 {
		t.Fatalf("total sample count=%d, want %d", session.SampleCount, maxGameSessionSamples+20)
	}
}

func TestGameSessionStorePersistsAndRecoversActiveSession(t *testing.T) {
	store := newGameSessionStore(t.TempDir())
	session := GameSession{
		ID: "123-dota2.exe", GameExe: "dota2.exe", Status: "active",
		StartedAt: 100, LastSampleAt: 110, SampleCount: 2,
		Samples: []GameSessionSample{{At: 105, CPUPercent: 70, HaveCPU: true}, {At: 110, CPUPercent: 80, HaveCPU: true}},
	}
	if err := store.save([]GameSession{session}); err != nil {
		t.Fatal(err)
	}
	loaded, recovered, err := store.load()
	if err != nil {
		t.Fatal(err)
	}
	if !recovered || len(loaded) != 1 {
		t.Fatalf("expected one recovered session: recovered=%v sessions=%d", recovered, len(loaded))
	}
	if loaded[0].Status != "interrupted" || loaded[0].EndedAt != 110 {
		t.Fatalf("active session should recover as interrupted at last sample: %+v", loaded[0])
	}
	if err := store.save(loaded); err != nil {
		t.Fatal(err)
	}
	reloaded, recovered, err := store.load()
	if err != nil {
		t.Fatal(err)
	}
	if recovered || reloaded[0].Status != "interrupted" {
		t.Fatalf("recovered session should not be re-marked: recovered=%v session=%+v", recovered, reloaded[0])
	}
}

func TestGameSessionStoreRejectsOversizedHistoryFile(t *testing.T) {
	dir := t.TempDir()
	store := newGameSessionStore(dir)
	path := filepath.Join(dir, "game-sessions.json")
	if err := os.WriteFile(path, make([]byte, maxGameSessionFileSize+1), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.load(); err == nil {
		t.Fatal("expected oversized history file to be rejected")
	}
}

func TestGameSessionSanitizerRejectsInvalidMetricValues(t *testing.T) {
	session := GameSession{
		ID: "safe", GameExe: "dota2.exe", Status: "completed",
		StartedAt: 100, EndedAt: 105, LastSampleAt: 105,
		SampleCount: 1,
		Samples: []GameSessionSample{{
			At: 105, CPUPercent: math.NaN(), HaveCPU: true,
			FPS: 2500, HaveFPS: true, PingMS: 20, HavePing: true,
		}},
	}
	clean := sanitizeGameSessionHistory([]GameSession{session})
	if len(clean) != 1 {
		t.Fatalf("session should be retained: %+v", clean)
	}
	if clean[0].Samples[0].HaveCPU || clean[0].Samples[0].HaveFPS {
		t.Fatalf("invalid values should be unavailable: %+v", clean[0].Samples[0])
	}
	if !clean[0].Samples[0].HavePing || clean[0].Samples[0].PingMS != 20 {
		t.Fatalf("valid readings should remain: %+v", clean[0].Samples[0])
	}
}

func TestGameSessionAppTracksGameSwitchesAndStops(t *testing.T) {
	store := newGameSessionStore(t.TempDir())
	app := &App{
		gameSessionStore: store,
		gameNames: []string{"dota2.exe"},
		gamePIDNames: map[uint32]string{},
		gamePIDs: []uint32{},
	}
	start := time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC)
	app.system = systemStats{HaveCPU: true, CPUPercent: 65, HaveMemory: true, MemoryPercent: 70}
	app.recordGameSessionSample(start)
	if len(app.gameSessions) != 1 || app.gameSessions[0].Status != "active" {
		t.Fatalf("Dota session was not started: %+v", app.gameSessions)
	}

	app.gameNames = []string{"dnplayer.exe"}
	app.recordGameSessionSample(start.Add(5 * time.Second))
	if len(app.gameSessions) != 2 ||
		app.gameSessions[0].Status != "completed" ||
		app.gameSessions[1].Status != "active" {
		t.Fatalf("foreground game switch not recorded: %+v", app.gameSessions)
	}

	app.gameNames = nil
	app.recordGameSessionSample(start.Add(10 * time.Second))
	if app.gameSessions[1].Status != "completed" || app.gameSessions[1].EndedAt != start.Add(10*time.Second).Unix() {
		t.Fatalf("game exit did not close active session: %+v", app.gameSessions[1])
	}
	onDisk, recovered, err := store.load()
	if err != nil {
		t.Fatal(err)
	}
	if recovered || len(onDisk) != 2 || onDisk[0].GameExe != "dota2.exe" || onDisk[1].GameExe != "dnplayer.exe" {
		t.Fatalf("session transitions were not persisted immediately: %+v", onDisk)
	}
}

func TestGameSessionHistoryJSONRoundTrip(t *testing.T) {
	session := GameSession{
		ID: "id", GameExe: "dota2.exe", Status: "completed",
		StartedAt: 10, EndedAt: 20, LastSampleAt: 20, SampleCount: 1,
		Samples: []GameSessionSample{{At: 20, FPS: 144, HaveFPS: true, ActiveAlerts: []string{"cpu"}}},
		Alerts: []GameSessionAlert{{At: 20, Key: "cpu", Message: "High CPU usage"}},
	}
	data, err := json.Marshal(session)
	if err != nil {
		t.Fatal(err)
	}
	var decoded GameSession
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded.GameExe != session.GameExe || decoded.Samples[0].FPS != 144 || decoded.Alerts[0].Key != "cpu" {
		t.Fatalf("unexpected JSON round trip: %+v", decoded)
	}
}


func TestCaptureGameSessionSampleDoesNotInventPingOrBandwidth(t *testing.T) {
	app := &App{
		set: Settings{PingTarget: "1.1.1.1"},
		pingSamples: []float64{-1, -1, -1},
		pingHist: []float64{},
		gatewaySamples: []float64{-1, -1},
		rxBps: 1024,
		txBps: 512,
	}
	sample := app.captureGameSessionSampleLocked(time.Unix(100, 0))
	if sample.HavePing || sample.HavePingJitter {
		t.Fatalf("100%% loss must not create an RTT or jitter value: %+v", sample)
	}
	if !sample.HavePacketLoss || sample.PacketLossPercent != 100 {
		t.Fatalf("100%% packet loss should remain available: %+v", sample)
	}
	if sample.HaveGatewayPing || !sample.HaveGatewayPacketLoss || sample.GatewayPacketLossPercent != 100 {
		t.Fatalf("gateway loss must be separate from unavailable gateway RTT: %+v", sample)
	}
	if sample.HaveBandwidth {
		t.Fatal("bandwidth should remain unavailable before a valid counter interval")
	}

	app.haveBandwidth = true
	sample = app.captureGameSessionSampleLocked(time.Unix(105, 0))
	if !sample.HaveBandwidth || sample.DownloadBps != 1024 || sample.UploadBps != 512 {
		t.Fatalf("valid network counter rates were not captured: %+v", sample)
	}
}

func TestGameSessionSummariesOmitDetailedSamples(t *testing.T) {
	sessions := []GameSession{{
		ID: "summary", GameExe: "dota2.exe", Status: "active",
		StartedAt: 100, LastSampleAt: 105, SampleCount: 1, AlertCount: 2,
		Samples: []GameSessionSample{{At: 105, FPS: 120, HaveFPS: true}},
		Alerts: []GameSessionAlert{{At: 105, Key: "cpu", Message: "High CPU"}},
		ActiveAlertKeys: []string{"cpu"},
	}}
	summaries := cloneGameSessionSummaries(sessions)
	if len(summaries) != 1 {
		t.Fatalf("got %d summaries, want 1", len(summaries))
	}
	if len(summaries[0].Samples) != 0 || len(summaries[0].Alerts) != 0 || len(summaries[0].ActiveAlertKeys) != 0 {
		t.Fatalf("summary response included detailed sample data: %+v", summaries[0])
	}
	if summaries[0].AlertCount != 2 || summaries[0].SampleCount != 1 {
		t.Fatalf("summary lost metadata: %+v", summaries[0])
	}
	if len(sessions[0].Samples) != 1 || len(sessions[0].Alerts) != 1 {
		t.Fatal("summarization mutated the stored session")
	}
}

func TestGameSessionQuitFinalizesWithoutRecorderRestart(t *testing.T) {
	store := newGameSessionStore(t.TempDir())
	started := time.Now().Add(-10 * time.Second)
	app := &App{
		quit: make(chan struct{}),
		gameSessionStore: store,
		gameSessions: []GameSession{{
			ID: "active", GameExe: "dota2.exe", Status: "active",
			StartedAt: started.Unix(), LastSampleAt: started.Unix() + 5,
		}},
	}
	app.Quit()
	select {
	case <-app.quit:
	default:
		t.Fatal("Quit did not close the app signal")
	}
	if got := app.gameSessions[0].Status; got != "stopped" {
		t.Fatalf("session status after Quit=%q, want stopped", got)
	}
	saved, recovered, err := store.load()
	if err != nil {
		t.Fatal(err)
	}
	if recovered || len(saved) != 1 || saved[0].Status != "stopped" {
		t.Fatalf("session was not finalized cleanly on disk: recovered=%v sessions=%+v", recovered, saved)
	}
}


func TestGameSessionHistoryCapsTotalTimelineSamples(t *testing.T) {
	sessions := make([]GameSession, maxStoredGameSessions)
	for i := range sessions {
		session := GameSession{
			ID: "session-" + strconv.Itoa(i), GameExe: "dota2.exe",
			Status: "completed", StartedAt: int64(i+1),
			EndedAt: int64(i+maxGameSessionSamples+1),
			LastSampleAt: int64(i+maxGameSessionSamples+1),
			SampleCount: maxGameSessionSamples,
			Samples: make([]GameSessionSample, maxGameSessionSamples),
		}
		for j := range session.Samples {
			session.Samples[j] = GameSessionSample{At: int64(i+j+1), CPUPercent: 50, HaveCPU: true}
		}
		sessions[i] = session
	}
	clean := sanitizeGameSessionHistory(sessions)
	total := 0
	for _, session := range clean {
		total += len(session.Samples)
	}
	if total > maxGameSessionTotalSamples {
		t.Fatalf("retained %d total samples, max %d", total, maxGameSessionTotalSamples)
	}
	if len(clean) != maxStoredGameSessions {
		t.Fatalf("session summaries were dropped while trimming samples: got %d want %d", len(clean), maxStoredGameSessions)
	}
	if clean[len(clean)-1].SampleCount != maxGameSessionSamples {
		t.Fatalf("whole-session sample count should remain intact: %+v", clean[len(clean)-1])
	}
}
