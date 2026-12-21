package main

import (
	"fmt"
	"time"
)

const (
	performanceAlertSustain = 15 * time.Second
	performanceAlertRecover = 8 * time.Second
)

type PerformanceAlertSettings struct {
	Enabled           bool "json:\"enabled\""
	CPUPercent        int  "json:\"cpuPercent\""
	MemoryPercent     int  "json:\"memoryPercent\""
	CPUTempC          int  "json:\"cpuTempC\""
	GPUTempC          int  "json:\"gpuTempC\""
	FPSBelow          int  "json:\"fpsBelow\""
	PingMS            int  "json:\"pingMs\""
	PacketLossPercent int  "json:\"packetLossPercent\""
}

func (s *PerformanceAlertSettings) sanitize(def PerformanceAlertSettings) {
	if s.CPUPercent < 50 || s.CPUPercent > 100 {
		s.CPUPercent = def.CPUPercent
	}
	if s.MemoryPercent < 50 || s.MemoryPercent > 100 {
		s.MemoryPercent = def.MemoryPercent
	}
	if s.CPUTempC < 60 || s.CPUTempC > 110 {
		s.CPUTempC = def.CPUTempC
	}
	if s.GPUTempC < 60 || s.GPUTempC > 110 {
		s.GPUTempC = def.GPUTempC
	}
	if s.FPSBelow < 10 || s.FPSBelow > 120 {
		s.FPSBelow = def.FPSBelow
	}
	if s.PingMS < 20 || s.PingMS > 1000 {
		s.PingMS = def.PingMS
	}
	if s.PacketLossPercent < 1 || s.PacketLossPercent > 100 {
		s.PacketLossPercent = def.PacketLossPercent
	}
}

type PerformanceAlert struct {
	Key       string "json:\"key\""
	Title     string "json:\"title\""
	Message   string "json:\"message\""
	StartedAt int64  "json:\"startedAt\""
}

type alertCondition struct {
	key         string
	title       string
	unit        string
	value       float64
	threshold   float64
	recoveryAt  float64
	higherIsBad bool
	decimals    int
}

type alertTracker struct {
	since      time.Time
	clearSince time.Time
	active     bool
}

func (c alertCondition) triggered() bool {
	if c.higherIsBad {
		return c.value >= c.threshold
	}
	return c.value <= c.threshold
}

func (c alertCondition) recovered() bool {
	if c.higherIsBad {
		return c.value <= c.recoveryAt
	}
	return c.value >= c.recoveryAt
}

func alertNumber(value float64, decimals int, unit string) string {
	return fmt.Sprintf("%.*f%s", decimals, value, unit)
}

func performanceAlertConditions(
	cfg PerformanceAlertSettings,
	system systemStats,
	hardware hardwareMetrics,
	ping pingStats,
	pingSampleCount int,
) []alertCondition {
	if !cfg.Enabled {
		return nil
	}

	conditions := make([]alertCondition, 0, 7)
	addHigh := func(key, title, unit string, value float64, threshold, recovery float64, decimals int) {
		conditions = append(conditions, alertCondition{
			key: key, title: title, unit: unit, value: value,
			threshold: threshold, recoveryAt: recovery,
			higherIsBad: true, decimals: decimals,
		})
	}
	if system.HaveCPU {
		limit := float64(cfg.CPUPercent)
		addHigh("cpu", "High CPU usage", "%", system.CPUPercent, limit, limit-5, 0)
	}
	if system.HaveMemory {
		limit := float64(cfg.MemoryPercent)
		addHigh("memory", "High memory usage", "%", system.MemoryPercent, limit, limit-5, 0)
	}
	if hardware.HWiNFO.Connected && hardware.HWiNFO.HaveCPUTemp {
		limit := float64(cfg.CPUTempC)
		addHigh("cpu-temp", "High CPU temperature", "°C", hardware.HWiNFO.CPUTempC, limit, limit-3, 1)
	}
	if hardware.HWiNFO.Connected && hardware.HWiNFO.HaveGPUTemp {
		limit := float64(cfg.GPUTempC)
		addHigh("gpu-temp", "High GPU temperature", "°C", hardware.HWiNFO.GPUTempC, limit, limit-3, 1)
	}
	if hardware.RTSS.Connected && hardware.RTSS.HaveFPS && hardware.RTSS.FPS > 0 {
		limit := float64(cfg.FPSBelow)
		conditions = append(conditions, alertCondition{
			key: "low-fps", title: "Low game FPS", unit: " FPS",
			value: hardware.RTSS.FPS, threshold: limit, recoveryAt: limit + 5,
			higherIsBad: false, decimals: 0,
		})
	}
	// Wait for a meaningful sample window before alerting on Internet quality.
	if pingSampleCount >= 10 && ping.Have && ping.Target != "" {
		limit := float64(cfg.PingMS)
		addHigh("ping", "High Internet latency", " ms", ping.Avg, limit, limit-20, 0)
		limit = float64(cfg.PacketLossPercent)
		addHigh("packet-loss", "Internet packet loss", "%", ping.Loss, limit, limit-1, 1)
	}
	return conditions
}

func updatePerformanceAlerts(
	now time.Time,
	conditions []alertCondition,
	previous map[string]alertTracker,
) ([]PerformanceAlert, map[string]alertTracker) {
	next := make(map[string]alertTracker, len(conditions))
	alerts := make([]PerformanceAlert, 0, len(conditions))

	for _, condition := range conditions {
		tracker := previous[condition.key]
		if condition.triggered() {
			tracker.clearSince = time.Time{}
			if tracker.since.IsZero() {
				tracker.since = now
			}
			if !tracker.active && now.Sub(tracker.since) >= performanceAlertSustain {
				tracker.active = true
			}
		} else {
			if tracker.active {
				// Keep the original alert start time while readings sit in the
				// hysteresis band; clear only after a sustained recovery.
				if condition.recovered() {
					if tracker.clearSince.IsZero() {
						tracker.clearSince = now
					}
					if now.Sub(tracker.clearSince) >= performanceAlertRecover {
						tracker.active = false
						tracker.since = time.Time{}
						tracker.clearSince = time.Time{}
					}
				} else {
					tracker.clearSince = time.Time{}
				}
			} else {
				tracker.since = time.Time{}
				tracker.clearSince = time.Time{}
			}
		}

		if tracker.active {
			message := fmt.Sprintf("%s: %s (limit %s)",
				condition.title,
				alertNumber(condition.value, condition.decimals, condition.unit),
				alertNumber(condition.threshold, condition.decimals, condition.unit),
			)
			alerts = append(alerts, PerformanceAlert{
				Key: condition.key, Title: condition.title,
				Message: message, StartedAt: tracker.since.Unix(),
			})
		}
		if tracker.active || !tracker.since.IsZero() {
			next[condition.key] = tracker
		}
	}
	return alerts, next
}

func (a *App) performanceAlertLoop() {
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()

	for {
		a.refreshPerformanceAlerts(time.Now())
		select {
		case <-ticker.C:
		case <-a.quit:
			return
		}
	}
}

func (a *App) refreshPerformanceAlerts(now time.Time) {
	a.mu.Lock()
	defer a.mu.Unlock()

	if !a.set.PerformanceAlerts.Enabled {
		a.performanceAlerts = nil
		a.performanceAlertTrackers = nil
		return
	}
	ping := calculatePingStats(a.pingLast, a.pingOK, a.pingHist, a.pingSamples, a.set.PingTarget)
	conditions := performanceAlertConditions(
		a.set.PerformanceAlerts, a.system, a.hardware, ping, len(a.pingSamples),
	)
	alerts, trackers := updatePerformanceAlerts(now, conditions, a.performanceAlertTrackers)
	a.performanceAlerts = alerts
	a.performanceAlertTrackers = trackers
}
