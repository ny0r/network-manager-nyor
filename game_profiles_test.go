package main

import (
	"reflect"
	"testing"
)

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
