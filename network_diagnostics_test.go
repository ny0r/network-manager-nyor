package main

import (
	"testing"
)

func TestValidateNetworkTargetAcceptsIPsAndHostnames(t *testing.T) {
	tests := []struct {
		input string
		want  string
	}{
		{"1.1.1.1", "1.1.1.1"},
		{"2001:4860:4860::8888", "2001:4860:4860::8888"},
		{" Example.COM ", "example.com"},
		{"router.local.", "router.local"},
	}
	for _, test := range tests {
		got, err := validateNetworkTarget(test.input)
		if err != nil {
			t.Errorf("validateNetworkTarget(%q): %v", test.input, err)
			continue
		}
		if got != test.want {
			t.Errorf("validateNetworkTarget(%q)=%q, want %q", test.input, got, test.want)
		}
	}
}

func TestValidateNetworkTargetRejectsCommandAndPathInput(t *testing.T) {
	tests := []string{
		"",
		"  ",
		"host name",
		"host;whoami",
		"host&whoami",
		"host|whoami",
		"../host",
		"https://example.com",
		"-h",
		"a..b",
		"-bad.example",
		"bad-.example",
	}
	for _, input := range tests {
		if _, err := validateNetworkTarget(input); err == nil {
			t.Errorf("validateNetworkTarget(%q) unexpectedly succeeded", input)
		}
	}
}

func TestCalculatePingStats(t *testing.T) {
	samples := []float64{10, 20, -1, 30, 40}
	history := []float64{10, 20, -1, 30, 40}
	got := calculatePingStats(40, true, history, samples, "1.1.1.1")
	if !got.Have || !got.OK {
		t.Fatalf("expected available successful ping stats: %+v", got)
	}
	if got.Loss != 20 {
		t.Fatalf("loss=%v, want 20%%", got.Loss)
	}
	if got.Avg != 25 {
		t.Fatalf("average=%v, want 25", got.Avg)
	}
	if got.Min != 10 || got.Max != 40 {
		t.Fatalf("min/max=%v/%v, want 10/40", got.Min, got.Max)
	}
	if got.Jitter != 10 {
		t.Fatalf("jitter=%v, want 10", got.Jitter)
	}
	if got.Target != "1.1.1.1" {
		t.Fatalf("target=%q", got.Target)
	}
}

func TestCalculatePingStatsHandlesNoSamples(t *testing.T) {
	got := calculatePingStats(-1, false, nil, nil, "")
	if got.Have || got.Loss != 0 || got.Avg != 0 {
		t.Fatalf("unexpected empty stats: %+v", got)
	}
}
