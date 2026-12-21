package main

import (
	"encoding/csv"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func writeLE32(dst []byte, offset int, value uint32) {
	dst[offset] = byte(value)
	dst[offset+1] = byte(value >> 8)
	dst[offset+2] = byte(value >> 16)
	dst[offset+3] = byte(value >> 24)
}

func TestHWiNFOCSVReadsLiveSensors(t *testing.T) {
	path := filepath.Join(t.TempDir(), "game-sensors.csv")
	file, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	writer := csv.NewWriter(file)
	rows := [][]string{
		{"Date", "Time", "CPU (Tctl/Tdie) [°C]", "GPU Temperature [°C]", "GPU Core Load [%]"},
		{"", "", "[°C]", "[°C]", "[%]"}, // HWiNFO units row
		{"21.12.2026", "20:03:01.100", "61.5", "66.0", "73.2"},
	}
	for _, row := range rows {
		if err := writer.Write(row); err != nil {
			t.Fatal(err)
		}
	}
	writer.Flush()
	if err := writer.Error(); err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}

	now := time.Now()
	result, err := readHWiNFOCSV(path, now)
	if err != nil {
		t.Fatalf("readHWiNFOCSV returned error: %v", err)
	}
	if !result.Connected || !result.HaveCPUTemp || !result.HaveGPUTemp || !result.HaveGPUUsage {
		t.Fatalf("expected all three live sensor values, got %+v", result)
	}
	if result.CPUTempC != 61.5 || result.GPUTempC != 66 || result.GPUUsage != 73.2 {
		t.Fatalf("unexpected values: %+v", result)
	}
	if result.Status != "Live · HWiNFO CSV" {
		t.Fatalf("unexpected status: %q", result.Status)
	}
}

func TestHWiNFOCSVRejectsStaleLog(t *testing.T) {
	path := filepath.Join(t.TempDir(), "stale.csv")
	data := "Date,Time,CPU (Tctl/Tdie) [°C],GPU Temperature [°C],GPU Core Load [%]\n" +
		"21.12.2026,20:03:01.100,55.0,60.0,40.0\n"
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-time.Minute)
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatal(err)
	}
	result, err := readHWiNFOCSV(path, time.Now())
	if err == nil {
		t.Fatal("expected stale log to be rejected")
	}
	if result.Connected {
		t.Fatalf("stale log must not be presented as live: %+v", result)
	}
	if result.Status == "" {
		t.Fatal("expected a stale status message")
	}
}

func TestHWiNFOCSVRejectsUnknownColumns(t *testing.T) {
	path := filepath.Join(t.TempDir(), "unrelated.csv")
	data := "Date,Time,Disk Read [MB/s]\n21.12.2026,20:03:01.100,15.0\n"
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := readHWiNFOCSV(path, time.Now()); err == nil {
		t.Fatal("expected missing supported sensor columns to be rejected")
	}
}

func TestRTSSDecodesFPSFrameTimeAndPercentileLows(t *testing.T) {
	const entrySize = rtssZeroPointOneLowOffset + 4
	entry := make([]byte, entrySize)
	writeLE32(entry, rtssPIDOffset, 4321)
	writeLE32(entry, rtssTime0Offset, 1000)
	writeLE32(entry, rtssTime1Offset, 2000)
	writeLE32(entry, rtssFramesOffset, 100)
	writeLE32(entry, rtssFrameTimeOffset, 10000) // 10 ms
	writeLE32(entry, rtssOnePercentLowOffset, 830)
	writeLE32(entry, rtssZeroPointOneLowOffset, 720)

	now := time.Now()
	got, ok := decodeRTSSEntry(entry, 0x00020015, 4321, now)
	if !ok {
		t.Fatal("expected RTSS process entry to match PID")
	}
	if !got.Connected || !got.HaveFPS || !got.HaveFrameTime {
		t.Fatalf("expected valid FPS and frame-time: %+v", got)
	}
	if got.FPS != 100 || got.FrameTimeMS != 10 {
		t.Fatalf("unexpected FPS/frame time: %+v", got)
	}
	if !got.HaveOnePercent || got.OnePercentLow != 83 {
		t.Fatalf("unexpected 1%% low: %+v", got)
	}
	if !got.HaveZeroPointOne || got.ZeroPointOneLow != 72 {
		t.Fatalf("unexpected 0.1%% low: %+v", got)
	}
}

func TestRTSSDoesNotMatchAnotherPID(t *testing.T) {
	entry := make([]byte, rtssEntryMinSize)
	writeLE32(entry, rtssPIDOffset, 99)
	if _, ok := decodeRTSSEntry(entry, 0x00020015, 100, time.Now()); ok {
		t.Fatal("unexpected match for a different process ID")
	}
}

func TestRTSSRejectsInvalidHeaderAndBounds(t *testing.T) {
	header := make([]byte, rtssHeaderSize+4)
	writeLE32(header, 0, rtssSignature)
	writeLE32(header, 4, 0x00020015)
	writeLE32(header, 8, 1000)
	writeLE32(header, 12, rtssHeaderSize+4)
	writeLE32(header, 16, 2)
	if _, err := decodeRTSSHeader(header); err == nil {
		t.Fatal("expected invalid array bounds to be rejected")
	}

	writeLE32(header, 0, 0)
	if _, err := decodeRTSSHeader(header); err == nil {
		t.Fatal("expected invalid signature to be rejected")
	}
}

func TestRTSSFindMetricsUsesVersionedEntryArray(t *testing.T) {
	const entrySize = rtssZeroPointOneLowOffset + 4
	offset := rtssHeaderSize + 4 // v2.14+ header includes dwBusy
	data := make([]byte, offset+entrySize)
	writeLE32(data, 0, rtssSignature)
	writeLE32(data, 4, 0x00020015)
	writeLE32(data, 8, entrySize)
	writeLE32(data, 12, uint32(offset))
	writeLE32(data, 16, 1)
	writeLE32(data, offset+rtssPIDOffset, 8765)
	writeLE32(data, offset+rtssTime0Offset, 1)
	writeLE32(data, offset+rtssTime1Offset, 1001)
	writeLE32(data, offset+rtssFramesOffset, 60)
	writeLE32(data, offset+rtssFrameTimeOffset, 16667)

	got, err := findRTSSGameMetrics(data, 8765, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if !got.Connected || !got.HaveFPS || got.FPS < 59.9 || got.FPS > 60.1 {
		t.Fatalf("unexpected RTSS metrics: %+v", got)
	}
}


func TestSettingsSanitizesHWiNFOCSVPath(t *testing.T) {
	def := defaultSettings(t.TempDir())
	valid := filepath.Join(t.TempDir(), "sensors.csv")
	s := Settings{
		Mode: "auto",
		GamingAction: "limit",
		GamingLimitKBps: 256,
		HWiNFOLogPath: valid,
		DownloadDir: def.DownloadDir,
	}
	s.sanitize(def)
	if s.HWiNFOLogPath != valid {
		t.Fatalf("valid absolute CSV path was changed: %q", s.HWiNFOLogPath)
	}

	s.HWiNFOLogPath = "relative\\sensors.csv"
	s.sanitize(def)
	if s.HWiNFOLogPath != def.HWiNFOLogPath {
		t.Fatalf("relative CSV path was not reset to default: %q", s.HWiNFOLogPath)
	}

	s.HWiNFOLogPath = filepath.Join(t.TempDir(), "sensors.txt")
	s.sanitize(def)
	if s.HWiNFOLogPath != def.HWiNFOLogPath {
		t.Fatalf("non-CSV path was not reset to default: %q", s.HWiNFOLogPath)
	}
}
