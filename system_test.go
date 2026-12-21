package main

import (
	"reflect"
	"testing"
)

func TestCPUPercent(t *testing.T) {
	previous := platformCounters{Kernel: 100, User: 100, Idle: 80}
	current := platformCounters{Kernel: 160, User: 120, Idle: 100}
	got, ok := cpuPercent(previous, current)
	if !ok {
		t.Fatal("expected a valid CPU sample")
	}
	if got < 74.99 || got > 75.01 {
		t.Fatalf("cpuPercent() = %.2f, want 75.00", got)
	}
}

func TestCPUPercentRejectsCounterReset(t *testing.T) {
	previous := platformCounters{Kernel: 100, User: 100, Idle: 80}
	current := platformCounters{Kernel: 90, User: 110, Idle: 85}
	if _, ok := cpuPercent(previous, current); ok {
		t.Fatal("expected counter reset to be rejected")
	}
}

func TestGameProfilesAreSanitized(t *testing.T) {
	def := defaultSettings(t.TempDir())
	s := Settings{
		Mode:            "auto",
		GamingAction:    "limit",
		GamingLimitKBps: 256,
		GameProfiles: map[string]GameProfile{
			`C:\Games\Dota2.exe`: {
				Action: "invalid",
				LimitKBps: 1,
				BoostPriority: true,
			},
			"RobloxPlayerBeta.exe": {
				Action: "pause",
				LimitKBps: 2000000,
			},
			".": {
				Action: "pause",
				LimitKBps: 128,
			},
		},
	}
	s.sanitize(def)

	if len(s.GameProfiles) != 2 {
		t.Fatalf("got %d game profiles, want 2", len(s.GameProfiles))
	}
	dota, ok := s.GameProfiles["dota2.exe"]
	if !ok {
		t.Fatal("Dota 2 profile was not normalized")
	}
	if dota.Action != "limit" || dota.LimitKBps != 256 || !dota.BoostPriority {
		t.Fatalf("unexpected sanitized Dota 2 profile: %+v", dota)
	}
	roblox, ok := s.GameProfiles["robloxplayerbeta.exe"]
	if !ok {
		t.Fatal("Roblox profile was not preserved")
	}
	if roblox.Action != "pause" || roblox.LimitKBps != 1000000 {
		t.Fatalf("unexpected sanitized Roblox profile: %+v", roblox)
	}
}

func TestPerGameProfileOverridesGlobalDownloadBehavior(t *testing.T) {
	throttle := &Throttle{}
	a := &App{
		set: Settings{
			Mode:            "auto",
			GamingAction:    "limit",
			GamingLimitKBps: 256,
			GameProfiles: map[string]GameProfile{
				"dota2.exe": {Action: "limit", LimitKBps: 768},
			},
		},
		gameNames: []string{"dota2.exe"},
		throttle:  throttle,
	}
	a.applyThrottleLocked()
	if got, want := throttle.Rate(), int64(768*1024); got != want {
		t.Fatalf("profile rate = %d, want %d", got, want)
	}

	a.set.Mode = "normal"
	a.applyThrottleLocked()
	if got := throttle.Rate(); got != 0 {
		t.Fatalf("normal mode rate = %d, want unlimited (0)", got)
	}
}

func TestProtectedProcessNames(t *testing.T) {
	for _, name := range []string{
		"csrss.exe", "lsass.exe", "services.exe",
		"msmpeng.exe", "nyor-network-manager.exe",
	} {
		if !isProtectedProcess(name) {
			t.Errorf("%q should be protected", name)
		}
	}
}


func TestOverlaySettingsAreSanitized(t *testing.T) {
	def := defaultSettings(t.TempDir())
	s := Settings{
		Mode: "auto",
		GamingAction: "limit",
		GamingLimitKBps: 256,
		OverlayPosition: "center",
		OverlayLayout: "wide",
		OverlayOpacity: 140,
		OverlayShowNetwork: false,
		OverlayShowHardware: false,
		GameProfiles: map[string]GameProfile{
			"dota2.exe": {
				Action: "limit",
				LimitKBps: 512,
				OverlayLayout: "compact",
				OverlayPosition: "invalid",
			},
		},
	}
	s.sanitize(def)
	if s.OverlayPosition != def.OverlayPosition {
		t.Fatalf("invalid global position=%q, want %q", s.OverlayPosition, def.OverlayPosition)
	}
	if s.OverlayLayout != def.OverlayLayout {
		t.Fatalf("invalid global layout=%q, want %q", s.OverlayLayout, def.OverlayLayout)
	}
	if s.OverlayOpacity != 100 {
		t.Fatalf("opacity=%d, want 100", s.OverlayOpacity)
	}
	if s.OverlayShowNetwork || s.OverlayShowHardware {
		t.Fatal("explicitly disabled metrics should remain disabled")
	}
	profile := s.GameProfiles["dota2.exe"]
	if profile.OverlayLayout != "compact" {
		t.Fatalf("profile layout=%q, want compact", profile.OverlayLayout)
	}
	if profile.OverlayPosition != "" {
		t.Fatalf("invalid profile position should inherit global position, got %q", profile.OverlayPosition)
	}
}

func TestOverlayOpacityLowerBound(t *testing.T) {
	def := defaultSettings(t.TempDir())
	s := def
	s.OverlayOpacity = 0
	s.sanitize(def)
	if s.OverlayOpacity != 40 {
		t.Fatalf("opacity=%d, want 40", s.OverlayOpacity)
	}
}


func TestSelectActiveGameProfileUsesForegroundProcess(t *testing.T) {
	profiles := map[string]GameProfile{
		"dnplayer.exe": {Action: "pause", LimitKBps: 256},
		"dota2.exe":    {Action: "limit", LimitKBps: 768},
	}
	names := []string{"dnplayer.exe", "dota2.exe"}
	pidNames := map[uint32]string{101: "dnplayer.exe", 202: "dota2.exe"}

	name, profile, ok := selectActiveGameProfile(names, pidNames, 202, profiles)
	if !ok || name != "dota2.exe" || profile.LimitKBps != 768 {
		t.Fatalf("foreground Dota profile not selected: name=%q profile=%+v ok=%v", name, profile, ok)
	}
	name, profile, ok = selectActiveGameProfile(names, pidNames, 101, profiles)
	if !ok || name != "dnplayer.exe" || profile.Action != "pause" {
		t.Fatalf("foreground emulator profile not selected: name=%q profile=%+v ok=%v", name, profile, ok)
	}
}

func TestSelectActiveGameProfileFallsBackDeterministically(t *testing.T) {
	profiles := map[string]GameProfile{
		"dota2.exe":    {Action: "limit", LimitKBps: 768},
		"dnplayer.exe": {Action: "pause", LimitKBps: 256},
	}
	names := []string{"dnplayer.exe", "dota2.exe"}
	pidNames := map[uint32]string{101: "dnplayer.exe", 202: "dota2.exe"}

	name, profile, ok := selectActiveGameProfile(names, pidNames, 999, profiles)
	if !ok || name != "dnplayer.exe" || profile.Action != "pause" {
		t.Fatalf("unexpected deterministic fallback: name=%q profile=%+v ok=%v", name, profile, ok)
	}
}

func TestForegroundGameWithoutProfileUsesExistingProfileFallback(t *testing.T) {
	profiles := map[string]GameProfile{
		"dnplayer.exe": {Action: "pause", LimitKBps: 256},
	}
	names := []string{"dota2.exe", "dnplayer.exe"}
	pidNames := map[uint32]string{202: "dota2.exe", 101: "dnplayer.exe"}

	name, profile, ok := selectActiveGameProfile(names, pidNames, 202, profiles)
	if !ok || name != "dnplayer.exe" || profile.LimitKBps != 256 {
		t.Fatalf("expected fallback to existing configured profile: name=%q profile=%+v ok=%v", name, profile, ok)
	}
}

func TestGameProfilePriorityOnlyTargetsSelectedExecutable(t *testing.T) {
	pids := []uint32{303, 101, 202, 404}
	names := map[uint32]string{
		101: "dota2.exe",
		202: "dnplayer.exe",
		303: "dota2.exe",
		404: "steam.exe",
	}
	got := gameProfileProcessIDs(pids, names, "dota2.exe")
	want := []uint32{101, 303}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("gameProfileProcessIDs()=%v, want %v", got, want)
	}
	if got := gameProfileProcessIDs(pids, names, ""); len(got) != 0 {
		t.Fatalf("empty profile name should select no processes, got %v", got)
	}
}
