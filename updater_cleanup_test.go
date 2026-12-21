package main

import (
	"os"
	"path/filepath"
	"testing"
)

func makeUpdateArtifact(t *testing.T, path string) {
	t.Helper()
	if err := os.WriteFile(path, []byte("test artifact"), 0o600); err != nil {
		t.Fatalf("create %s: %v", filepath.Base(path), err)
	}
}

func assertExists(t *testing.T, path string, want bool) {
	t.Helper()
	_, err := os.Stat(path)
	exists := err == nil
	if err != nil && !os.IsNotExist(err) {
		t.Fatalf("stat %s: %v", filepath.Base(path), err)
	}
	if exists != want {
		t.Fatalf("%s exists=%v, want %v", filepath.Base(path), exists, want)
	}
}

func TestCleanupUpdateArtifactsAfterSuccessfulRestart(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, exeAsset)
	makeUpdateArtifact(t, exe)
	makeUpdateArtifact(t, exe+".new")
	makeUpdateArtifact(t, exe+".old")
	unrelated := filepath.Join(dir, "NYOR-Network-Manager-v1.1.3.exe")
	makeUpdateArtifact(t, unrelated)

	if err := cleanupUpdateArtifacts(exe, true); err != nil {
		t.Fatalf("cleanupUpdateArtifacts: %v", err)
	}

	assertExists(t, exe, true)
	assertExists(t, exe+".new", false)
	assertExists(t, exe+".old", false)
	assertExists(t, unrelated, true)
}

func TestCleanupUpdateArtifactsKeepsBackupBeforeSuccessfulRestart(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, exeAsset)
	makeUpdateArtifact(t, exe)
	makeUpdateArtifact(t, exe+".new")
	makeUpdateArtifact(t, exe+".old")

	if err := cleanupUpdateArtifacts(exe, false); err != nil {
		t.Fatalf("cleanupUpdateArtifacts: %v", err)
	}

	assertExists(t, exe, true)
	assertExists(t, exe+".new", false)
	assertExists(t, exe+".old", true)
}

func TestCleanupUpdateArtifactsRejectsUnsafeExecutablePath(t *testing.T) {
	for _, path := range []string{
		"",
		"relative.exe",
		filepath.Join(t.TempDir(), "NYOR-Network-Manager.txt"),
	} {
		if err := cleanupUpdateArtifacts(path, true); err == nil {
			t.Errorf("cleanupUpdateArtifacts(%q) unexpectedly succeeded", path)
		}
	}
}
