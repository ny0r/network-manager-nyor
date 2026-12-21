package main

import (
	"testing"
	"time"
)

func TestPerformanceAlertRequiresSustainedThreshold(t *testing.T) {
	now := time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC)
	condition := alertCondition{
		key: "cpu", title: "High CPU usage", unit: "%",
		value: 95, threshold: 90, recoveryAt: 85,
		higherIsBad: true,
	}

	alerts, trackers := updatePerformanceAlerts(now, []alertCondition{condition}, nil)
	if len(alerts) != 0 {
		t.Fatalf("alert fired immediately: %+v", alerts)
	}
	alerts, trackers = updatePerformanceAlerts(now.Add(14*time.Second), []alertCondition{condition}, trackers)
	if len(alerts) != 0 {
		t.Fatalf("alert fired before sustain interval: %+v", alerts)
	}
	alerts, trackers = updatePerformanceAlerts(now.Add(15*time.Second), []alertCondition{condition}, trackers)
	if len(alerts) != 1 {
		t.Fatalf("got %d alerts after sustain interval, want 1", len(alerts))
	}
	if alerts[0].StartedAt != now.Unix() {
		t.Fatalf("alert started at %d, want %d", alerts[0].StartedAt, now.Unix())
	}
}

func TestPerformanceAlertUsesHysteresisForRecovery(t *testing.T) {
	now := time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC)
	condition := alertCondition{
		key: "cpu", title: "High CPU usage", unit: "%",
		value: 95, threshold: 90, recoveryAt: 85,
		higherIsBad: true,
	}
	_, trackers := updatePerformanceAlerts(now, []alertCondition{condition}, nil)
	alerts, trackers := updatePerformanceAlerts(now.Add(performanceAlertSustain), []alertCondition{condition}, trackers)
	if len(alerts) != 1 {
		t.Fatal("expected sustained alert to become active")
	}

	condition.value = 87 // Between trigger and recovery thresholds.
	alerts, trackers = updatePerformanceAlerts(now.Add(20*time.Second), []alertCondition{condition}, trackers)
	if len(alerts) != 1 || alerts[0].StartedAt != now.Unix() {
		t.Fatal("alert should remain active with its original timestamp inside hysteresis band")
	}

	condition.value = 80
	alerts, trackers = updatePerformanceAlerts(now.Add(21*time.Second), []alertCondition{condition}, trackers)
	if len(alerts) != 1 {
		t.Fatal("alert cleared before the recovery window")
	}
	alerts, _ = updatePerformanceAlerts(now.Add(21*time.Second+performanceAlertRecover), []alertCondition{condition}, trackers)
	if len(alerts) != 0 {
		t.Fatal("alert should clear after sustained recovery")
	}
}

func TestPerformanceAlertConditionsRequireValidSources(t *testing.T) {
	cfg := PerformanceAlertSettings{
		Enabled: true, CPUPercent: 90, MemoryPercent: 90, CPUTempC: 90,
		GPUTempC: 85, FPSBelow: 45, PingMS: 150, PacketLossPercent: 3,
	}
	system := systemStats{HaveCPU: true, CPUPercent: 20, HaveMemory: true, MemoryPercent: 30}
	hardware := hardwareMetrics{
		HWiNFO: hwInfoMetrics{Connected: false, CPUTempC: 110, HaveCPUTemp: true},
		RTSS: frameMetrics{Connected: false, FPS: 1, HaveFPS: true},
	}
	ping := pingStats{Target: "1.1.1.1", Have: true, Avg: 300, Loss: 100}
	conditions := performanceAlertConditions(cfg, system, hardware, ping, 40)
	for _, condition := range conditions {
		if condition.key == "cpu-temp" || condition.key == "gpu-temp" || condition.key == "low-fps" {
			t.Fatalf("unavailable external sensor generated condition %q", condition.key)
		}
	}
}

func TestPerformanceAlertNetworkRequiresTenSamples(t *testing.T) {
	cfg := PerformanceAlertSettings{Enabled: true, CPUPercent: 90, MemoryPercent: 90, CPUTempC: 90, GPUTempC: 85, FPSBelow: 45, PingMS: 150, PacketLossPercent: 3}
	ping := pingStats{Target: "1.1.1.1", Have: true, Avg: 250, Loss: 10}
	conditions := performanceAlertConditions(cfg, systemStats{}, hardwareMetrics{}, ping, 9)
	if len(conditions) != 0 {
		t.Fatalf("got %d network conditions with only 9 samples, want 0", len(conditions))
	}
	conditions = performanceAlertConditions(cfg, systemStats{}, hardwareMetrics{}, ping, 10)
	if len(conditions) != 2 {
		t.Fatalf("got %d network conditions with 10 samples, want 2", len(conditions))
	}
}

func TestPerformanceAlertSettingsAreClamped(t *testing.T) {
	def := PerformanceAlertSettings{Enabled: true, CPUPercent: 90, MemoryPercent: 90, CPUTempC: 90, GPUTempC: 85, FPSBelow: 45, PingMS: 150, PacketLossPercent: 3}
	got := PerformanceAlertSettings{
		Enabled: true, CPUPercent: 10, MemoryPercent: 150, CPUTempC: 10,
		GPUTempC: 200, FPSBelow: 0, PingMS: 5000, PacketLossPercent: 0,
	}
	got.sanitize(def)
	if got.CPUPercent != 90 || got.MemoryPercent != 90 || got.CPUTempC != 90 ||
		got.GPUTempC != 85 || got.FPSBelow != 45 || got.PingMS != 150 || got.PacketLossPercent != 3 {
		t.Fatalf("invalid thresholds were not reset to defaults: %+v", got)
	}
}
