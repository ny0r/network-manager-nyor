package main

import (
	"encoding/csv"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestGameSessionDetailEndpointReturnsFullTimeline(t *testing.T) {
	app := &App{
		gameSessions: []GameSession{{
			ID: "session-1", GameExe: "dota2.exe", Status: "completed",
			StartedAt: 100, EndedAt: 110, LastSampleAt: 110, SampleCount: 1,
			Samples: []GameSessionSample{{At: 110, FPS: 144, HaveFPS: true}},
		}},
	}
	server := &Server{app: app}
	req := httptest.NewRequest(http.MethodGet, "/api/sessions/detail?id=session-1", nil)
	rec := httptest.NewRecorder()
	server.handleGameSessionDetail(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%q, want 200", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "\"fps\":144") {
		t.Fatalf("full sample timeline missing from response: %s", rec.Body.String())
	}
}

func TestGameSessionDetailEndpointRejectsUnknownSession(t *testing.T) {
	server := &Server{app: &App{}}
	req := httptest.NewRequest(http.MethodGet, "/api/sessions/detail?id=missing", nil)
	rec := httptest.NewRecorder()
	server.handleGameSessionDetail(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status=%d, want 404", rec.Code)
	}
}

func TestGameSessionCSVExportLeavesUnavailableSensorsBlank(t *testing.T) {
	app := &App{
		gameSessions: []GameSession{{
			ID: "session-2", GameExe: "dota2.exe", Status: "completed",
			StartedAt: 100, EndedAt: 105, LastSampleAt: 105, SampleCount: 1,
			Samples: []GameSessionSample{{
				At: 105, CPUPercent: 50, HaveCPU: true,
				MemoryPercent: 72, HaveMemory: true,
				PingMS: 36, HavePing: true,
			}},
		}},
	}
	server := &Server{app: app}
	req := httptest.NewRequest(http.MethodGet, "/api/sessions/export", nil)
	rec := httptest.NewRecorder()
	server.handleGameSessionsExport(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d, want 200", rec.Code)
	}
	if got := rec.Header().Get("Content-Type"); !strings.Contains(got, "text/csv") {
		t.Fatalf("Content-Type=%q, want CSV", got)
	}
	records, err := csv.NewReader(strings.NewReader(rec.Body.String())).ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	if len(records) != 2 {
		t.Fatalf("got %d CSV records, want header and one sample", len(records))
	}
	header := make(map[string]int, len(records[0]))
	for i, name := range records[0] {
		header[name] = i
	}
	row := records[1]
	if row[header["cpu_percent"]] != "50.00" || row[header["memory_percent"]] != "72.00" {
		t.Fatalf("valid metrics missing from export: %v", row)
	}
	if row[header["fps"]] != "" || row[header["cpu_temperature_c"]] != "" || row[header["gpu_temperature_c"]] != "" {
		t.Fatalf("unavailable sensor values must be blank, not zero: %v", row)
	}
	if row[header["internet_ping_ms"]] != "36.00" {
		t.Fatalf("valid ping sample missing from export: %v", row)
	}
	if row[header["download_bytes_per_second"]] != "" || row[header["upload_bytes_per_second"]] != "" {
		t.Fatalf("bandwidth without a valid counter interval must remain blank: %v", row)
	}
}

func TestGameSessionCSVExportKeepsEmptySessionRowsAligned(t *testing.T) {
	app := &App{
		gameSessions: []GameSession{{
			ID: "empty-session", GameExe: "dnplayer.exe", Status: "interrupted",
			StartedAt: 100, EndedAt: 100,
		}},
	}
	server := &Server{app: app}
	req := httptest.NewRequest(http.MethodGet, "/api/sessions/export", nil)
	rec := httptest.NewRecorder()
	server.handleGameSessionsExport(rec, req)
	records, err := csv.NewReader(strings.NewReader(rec.Body.String())).ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	if len(records) != 2 || len(records[0]) != len(records[1]) {
		t.Fatalf("empty-session row should match header width: records=%v", records)
	}
	if records[1][0] != "empty-session" || records[1][1] != "dnplayer.exe" {
		t.Fatalf("empty session metadata missing: %v", records[1])
	}
}
