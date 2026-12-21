package main

import (
	"bufio"
	"bytes"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"strconv"
	"strings"
	"time"
)

const (
	hwInfoCSVMaxHeader = 2 << 20
	hwInfoCSVTailBytes = 512 << 10
	hwInfoFreshWindow  = 15 * time.Second
)

// frameMetrics represents RTSS measurements for the foreground game.
// Values are valid only when their corresponding Have flags are true.
type frameMetrics struct {
	Connected       bool    `json:"connected"`
	UpdatedAt       int64   `json:"updatedAt"`
	FPS             float64 `json:"fps"`
	FrameTimeMS     float64 `json:"frameTimeMs"`
	OnePercentLow   float64 `json:"onePercentLow"`
	ZeroPointOneLow float64 `json:"zeroPointOneLow"`
	HaveFPS         bool    `json:"haveFPS"`
	HaveFrameTime   bool    `json:"haveFrameTime"`
	HaveOnePercent  bool    `json:"haveOnePercent"`
	HaveZeroPointOne bool   `json:"haveZeroPointOne"`
	Status          string  `json:"status"`
}

// hwInfoMetrics contains only selected HWiNFO sensors, not the full hardware
// inventory. NYOR reads the CSV sensor log the user selects in Settings.
type hwInfoMetrics struct {
	Connected   bool    `json:"connected"`
	UpdatedAt   int64   `json:"updatedAt"`
	CPUtempC    float64 `json:"cpuTempC"`
	GPUtempC    float64 `json:"gpuTempC"`
	GPUusage    float64 `json:"gpuUsage"`
	HaveCPUTemp bool    `json:"haveCpuTemp"`
	HaveGPUTemp bool    `json:"haveGpuTemp"`
	HaveGPUUsage bool   `json:"haveGpuUsage"`
	Status      string  `json:"status"`
}

type hardwareMetrics struct {
	RTSS  frameMetrics `json:"rtss"`
	HWiNFO hwInfoMetrics `json:"hwinfo"`
}

type sensorColumn struct {
	cpuTemp  int
	gpuTemp  int
	gpuUsage int
}

func emptySensorColumns() sensorColumn {
	return sensorColumn{cpuTemp: -1, gpuTemp: -1, gpuUsage: -1}
}

func countDelimiters(line []byte) (commas, semicolons int) {
	inQuotes := false
	for i := 0; i < len(line); i++ {
		switch line[i] {
		case '"':
			if inQuotes && i+1 < len(line) && line[i+1] == '"' {
				i++
			} else {
				inQuotes = !inQuotes
			}
		case ',':
			if !inQuotes {
				commas++
			}
		case ';':
			if !inQuotes {
				semicolons++
			}
		}
	}
	return
}

func csvDelimiter(headerLine []byte) rune {
	commas, semicolons := countDelimiters(headerLine)
	if semicolons > commas {
		return ';'
	}
	return ','
}

func readCSVHeader(path string) ([]string, rune, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, ',', err
	}
	defer f.Close()

	reader := bufio.NewReaderSize(f, 64*1024)
	line, err := reader.ReadBytes('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, ',', err
	}
	if len(line) == 0 {
		return nil, ',', errors.New("HWiNFO CSV log is empty")
	}
	if len(line) > hwInfoCSVMaxHeader {
		return nil, ',', errors.New("HWiNFO CSV header is larger than the supported 2 MB limit")
	}
	line = bytes.TrimPrefix(line, []byte{0xEF, 0xBB, 0xBF})
	delim := csvDelimiter(line)
	cr := csv.NewReader(bytes.NewReader(line))
	cr.Comma = delim
	cr.FieldsPerRecord = -1
	cr.LazyQuotes = true
	header, err := cr.Read()
	if err != nil {
		return nil, delim, fmt.Errorf("could not read HWiNFO CSV header: %w", err)
	}
	if len(header) < 3 {
		return nil, delim, errors.New("HWiNFO CSV header has too few columns")
	}
	return header, delim, nil
}

func findSensorColumns(headers []string) sensorColumn {
	cols := emptySensorColumns()
	bestCPU, bestGPU, bestLoad := -1, -1, -1

	for i, raw := range headers {
		h := strings.ToLower(strings.TrimSpace(raw))
		if h == "" {
			continue
		}
		isTemp := strings.Contains(h, "°c") || strings.Contains(h, "celsius")
		isPercent := strings.Contains(h, "%") || strings.Contains(h, "percent")

		if isTemp && strings.Contains(h, "cpu") {
			score := 1
			switch {
			case strings.Contains(h, "tctl/tdie"):
				score = 100
			case strings.Contains(h, "package"):
				score = 90
			case strings.Contains(h, "die (average)"), strings.Contains(h, "die average"):
				score = 80
			case strings.Contains(h, "cpu") && strings.Contains(h, "temperature"):
				score = 70
			}
			if score > bestCPU {
				bestCPU, cols.cpuTemp = score, i
			}
		}

		if isTemp && strings.Contains(h, "gpu") && !strings.Contains(h, "hot spot") && !strings.Contains(h, "hotspot") {
			score := 1
			switch {
			case strings.Contains(h, "gpu temperature"):
				score = 100
			case strings.Contains(h, "gpu core") && strings.Contains(h, "temperature"):
				score = 90
			case strings.Contains(h, "gpu") && strings.Contains(h, "temp"):
				score = 80
			}
			if score > bestGPU {
				bestGPU, cols.gpuTemp = score, i
			}
		}

		if isPercent && strings.Contains(h, "gpu") {
			score := 1
			switch {
			case strings.Contains(h, "gpu core load"):
				score = 100
			case strings.Contains(h, "gpu utilization"), strings.Contains(h, "gpu usage"):
				score = 90
			case strings.Contains(h, "gpu d3d usage"):
				score = 80
			case strings.Contains(h, "gpu d3d") && strings.Contains(h, "load"):
				score = 70
			}
			if score > bestLoad {
				bestLoad, cols.gpuUsage = score, i
			}
		}
	}
	return cols
}

func parseSensorNumber(row []string, index int, min, max float64) (float64, bool) {
	if index < 0 || index >= len(row) {
		return 0, false
	}
	raw := strings.TrimSpace(row[index])
	if raw == "" || raw == "-" || strings.EqualFold(raw, "n/a") {
		return 0, false
	}
	value, err := strconv.ParseFloat(strings.ReplaceAll(raw, ",", "."), 64)
	if err != nil || math.IsNaN(value) || math.IsInf(value, 0) || value < min || value > max {
		return 0, false
	}
	return value, true
}

// parseHWiNFORow parses one sensor row using the labels from the log's first
// CSV record. HWiNFO may include a units row after the header; it is ignored
// naturally because the selected sensor fields are not numeric in that row.
func parseHWiNFORow(headers, row []string, cols sensorColumn) hwInfoMetrics {
	result := hwInfoMetrics{}
	if len(row) < len(headers) {
		return result
	}
	if value, ok := parseSensorNumber(row, cols.cpuTemp, -10, 150); ok {
		result.CPUtempC, result.HaveCPUTemp = value, true
	}
	if value, ok := parseSensorNumber(row, cols.gpuTemp, -10, 150); ok {
		result.GPUtempC, result.HaveGPUTemp = value, true
	}
	if value, ok := parseSensorNumber(row, cols.gpuUsage, 0, 100); ok {
		result.GPUusage, result.HaveGPUUsage = value, true
	}
	result.Connected = result.HaveCPUTemp || result.HaveGPUTemp || result.HaveGPUUsage
	return result
}

// readHWiNFOCSV reads only the header and a bounded tail of the selected CSV.
// It handles the two-column Date/Time prefix and optional unit rows written by
// HWiNFO. A log must be actively updating; stale values are not presented as
// live game telemetry.
func readHWiNFOCSV(path string, now time.Time) (hwInfoMetrics, error) {
	if strings.TrimSpace(path) == "" {
		return hwInfoMetrics{Status: "Not configured"}, nil
	}
	info, err := os.Stat(path)
	if err != nil {
		return hwInfoMetrics{Status: "CSV log not found"}, err
	}
	if info.IsDir() {
		return hwInfoMetrics{Status: "Selected path is a folder"}, errors.New("the HWiNFO log path must be a CSV file")
	}
	if info.Size() <= 0 {
		return hwInfoMetrics{Status: "Waiting for HWiNFO log data"}, errors.New("HWiNFO CSV log is empty")
	}

	headers, delim, err := readCSVHeader(path)
	if err != nil {
		return hwInfoMetrics{Status: err.Error()}, err
	}
	columns := findSensorColumns(headers)
	if columns.cpuTemp < 0 && columns.gpuTemp < 0 && columns.gpuUsage < 0 {
		return hwInfoMetrics{Status: "No supported CPU/GPU sensors found in CSV header"}, errors.New("no supported CPU temperature, GPU temperature, or GPU load columns were found")
	}

	f, err := os.Open(path)
	if err != nil {
		return hwInfoMetrics{Status: "Could not open HWiNFO CSV log"}, err
	}
	defer f.Close()

	start := info.Size() - hwInfoCSVTailBytes
	if start < 0 {
		start = 0
	}
	if _, err := f.Seek(start, io.SeekStart); err != nil {
		return hwInfoMetrics{Status: "Could not seek HWiNFO CSV log"}, err
	}
	tail, err := io.ReadAll(io.LimitReader(f, hwInfoCSVTailBytes+1))
	if err != nil {
		return hwInfoMetrics{Status: "Could not read HWiNFO CSV log"}, err
	}
	if len(tail) > hwInfoCSVTailBytes {
		tail = tail[:hwInfoCSVTailBytes]
	}
	if start > 0 {
		if pos := bytes.IndexByte(tail, '\n'); pos >= 0 {
			tail = tail[pos+1:]
		} else {
			return hwInfoMetrics{Status: "No complete HWiNFO CSV row found"}, errors.New("no complete CSV row was found in the recent log data")
		}
	}

	lines := bytes.Split(tail, []byte{ '\n' })
	var latest hwInfoMetrics
	for _, line := range lines {
		line = bytes.TrimSpace(line)
		if len(line) == 0 {
			continue
		}
		cr := csv.NewReader(bytes.NewReader(line))
		cr.Comma = delim
		cr.FieldsPerRecord = -1
		cr.LazyQuotes = true
		row, readErr := cr.Read()
		if readErr != nil || len(row) < len(headers) {
			continue
		}
		parsed := parseHWiNFORow(headers, row, columns)
		if parsed.Connected {
			latest = parsed
		}
	}
	if !latest.Connected {
		return hwInfoMetrics{Status: "Waiting for the next HWiNFO sensor row"}, errors.New("no valid CPU or GPU sensor values were found in the recent log rows")
	}

	age := now.Sub(info.ModTime())
	if age < 0 {
		age = 0
	}
	if age > hwInfoFreshWindow {
		latest.Status = fmt.Sprintf("CSV log is stale (last write %s ago)", age.Round(time.Second))
		latest.UpdatedAt = info.ModTime().Unix()
		return latest, errors.New("HWiNFO sensor log has not updated in the last 15 seconds")
	}
	latest.Connected = true
	latest.UpdatedAt = info.ModTime().Unix()
	latest.Status = "Live · HWiNFO CSV"
	return latest, nil
}
