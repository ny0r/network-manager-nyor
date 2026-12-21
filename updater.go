package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	updateRepo = "ny0r/network-manager-nyor"
	exeAsset   = "NYOR-Network-Manager.exe"
)

// Dev/test overrides (never needed in normal use).
func updateAPIURL() string {
	if v := os.Getenv("NYOR_UPDATE_API"); v != "" {
		return v
	}
	return "https://api.github.com/repos/" + updateRepo + "/releases/latest"
}

func updateAssetPrefix() string {
	if v := os.Getenv("NYOR_UPDATE_ASSET_PREFIX"); v != "" {
		return v
	}
	return "https://github.com/" + updateRepo + "/releases/download/"
}

type UpdateInfo struct {
	Status    string  `json:"status"` // idle | checking | uptodate | available | downloading | installing | error
	Current   string  `json:"current"`
	Latest    string  `json:"latest"`
	Notes     string  `json:"notes"`
	Progress  float64 `json:"progress"` // 0..1 while downloading
	Error     string  `json:"error"`
	CheckedAt int64   `json:"checkedAt"`
}

type Updater struct {
	mu       sync.Mutex
	info     UpdateInfo
	assetURL string
	hashURL  string
	size     int64
	client   *http.Client
	app      *App
}

func newUpdater(a *App) *Updater {
	return &Updater{
		app:    a,
		info:   UpdateInfo{Status: "idle", Current: version},
		client: &http.Client{Timeout: 0},
	}
}

func (u *Updater) Info() UpdateInfo {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.info
}

func (u *Updater) set(f func(i *UpdateInfo)) {
	u.mu.Lock()
	f(&u.info)
	u.mu.Unlock()
}

// parseVer turns "v1.2.3" into [1 2 3]; ok=false if it isn't a plain version.
func parseVer(s string) (v [3]int, ok bool) {
	s = strings.TrimPrefix(strings.TrimSpace(s), "v")
	parts := strings.Split(s, ".")
	if len(parts) < 1 || len(parts) > 3 {
		return v, false
	}
	for i, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 {
			return v, false
		}
		v[i] = n
	}
	return v, true
}

func newer(latest, current string) bool {
	a, ok1 := parseVer(latest)
	b, ok2 := parseVer(current)
	if !ok1 || !ok2 {
		return false
	}
	for i := 0; i < 3; i++ {
		if a[i] != b[i] {
			return a[i] > b[i]
		}
	}
	return false
}

type ghRelease struct {
	Tag    string `json:"tag_name"`
	Body   string `json:"body"`
	Assets []struct {
		Name string `json:"name"`
		URL  string `json:"browser_download_url"`
		Size int64  `json:"size"`
	} `json:"assets"`
}

// Check asks GitHub for the latest release. Safe to call repeatedly.
func (u *Updater) Check() {
	u.mu.Lock()
	if u.info.Status == "checking" || u.info.Status == "downloading" || u.info.Status == "installing" {
		u.mu.Unlock()
		return
	}
	u.info.Status, u.info.Error = "checking", ""
	u.mu.Unlock()

	rel, err := u.fetchLatest()
	now := time.Now().Unix()
	if err != nil {
		log.Println("update check:", err)
		u.set(func(i *UpdateInfo) {
			i.Status, i.Error, i.CheckedAt = "error", "Couldn't check for updates (are you online?)", now
		})
		return
	}
	if rel == nil || !newer(rel.Tag, version) {
		u.set(func(i *UpdateInfo) { i.Status, i.CheckedAt = "uptodate", now; i.Latest = version })
		return
	}
	var asset, hash string
	var size int64
	for _, a := range rel.Assets {
		switch a.Name {
		case exeAsset:
			asset, size = a.URL, a.Size
		case exeAsset + ".sha256":
			hash = a.URL
		}
	}
	prefix := updateAssetPrefix()
	if asset == "" || hash == "" || !strings.HasPrefix(asset, prefix) || !strings.HasPrefix(hash, prefix) {
		u.set(func(i *UpdateInfo) {
			i.Status, i.CheckedAt, i.Latest = "error", now, rel.Tag
			i.Error = "The new release is missing its EXE or checksum file, so it can't be installed safely."
		})
		return
	}
	notes := strings.TrimSpace(rel.Body)
	if r := []rune(notes); len(r) > 600 {
		notes = string(r[:600]) + "…"
	}
	u.mu.Lock()
	u.assetURL, u.hashURL, u.size = asset, hash, size
	u.info.Status, u.info.Latest, u.info.Notes, u.info.CheckedAt = "available", strings.TrimPrefix(rel.Tag, "v"), notes, now
	u.mu.Unlock()
	log.Println("update available:", rel.Tag)
	if u.app.Settings().AutoCheckUpdates {
		go u.installAutomaticallyWhenIdle()
	}
}


// installAutomaticallyWhenIdle waits until no supported game is running and
// NYOR's own downloads are idle before replacing the running executable.
// This avoids interrupting gameplay or an active file transfer.
func (u *Updater) installAutomaticallyWhenIdle() {
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()

	for {
		if !u.app.Settings().AutoCheckUpdates {
			return
		}

		u.app.mu.Lock()
		gameRunning := len(u.app.gameNames) > 0
		u.app.mu.Unlock()

		downloadsBusy := false
		for _, d := range u.app.dm.List() {
			if d.Status == "downloading" || d.Status == "queued" {
				downloadsBusy = true
				break
			}
		}

		if !gameRunning && !downloadsBusy {
			if u.app.Settings().AutoCheckUpdates {
				u.Apply()
			}
			return
		}

		select {
		case <-ticker.C:
		case <-u.app.quit:
			return
		}
	}
}

func (u *Updater) get(rawURL string) (*http.Response, error) {
	pu, err := url.Parse(rawURL)
	if err != nil || (pu.Scheme != "https" && !(pu.Scheme == "http" && (pu.Hostname() == "127.0.0.1" || pu.Hostname() == "localhost"))) {
		return nil, errors.New("refusing non-https update URL")
	}
	req, _ := http.NewRequest("GET", rawURL, nil)
	req.Header.Set("User-Agent", "NYOR-Network-Manager/"+version)
	req.Header.Set("Accept", "application/vnd.github+json, application/octet-stream")
	return u.client.Do(req)
}

func (u *Updater) fetchLatest() (*ghRelease, error) {
	c := &http.Client{Timeout: 20 * time.Second}
	req, _ := http.NewRequest("GET", updateAPIURL(), nil)
	req.Header.Set("User-Agent", "NYOR-Network-Manager/"+version)
	req.Header.Set("Accept", "application/vnd.github+json")
	if pu, err := url.Parse(updateAPIURL()); err != nil || (pu.Scheme != "https" && pu.Hostname() != "127.0.0.1") {
		return nil, errors.New("bad update URL")
	}
	resp, err := c.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return nil, nil // no releases published yet
	}
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	var rel ghRelease
	if err := json.NewDecoder(io.LimitReader(resp.Body, 2<<20)).Decode(&rel); err != nil {
		return nil, err
	}
	return &rel, nil
}

// Apply downloads, verifies and swaps in the new EXE, then restarts the app.
func (u *Updater) Apply() {
	u.mu.Lock()
	if u.info.Status != "available" {
		u.mu.Unlock()
		return
	}
	u.info.Status, u.info.Progress, u.info.Error = "downloading", 0, ""
	assetURL, hashURL, size := u.assetURL, u.hashURL, u.size
	u.mu.Unlock()
	go func() {
		if err := u.apply(assetURL, hashURL, size); err != nil {
			log.Println("update failed:", err)
			u.set(func(i *UpdateInfo) { i.Status, i.Error = "error", err.Error() })
			return
		}
		u.set(func(i *UpdateInfo) { i.Status = "installing" })
		u.app.restart = true
		time.Sleep(600 * time.Millisecond) // let the UI show "restarting"
		u.app.Quit()
	}()
}

func (u *Updater) apply(assetURL, hashURL string, size int64) error {
	exe, err := filepath.EvalSymlinks(u.app.exePath)
	if err != nil {
		exe = u.app.exePath
	}
	newPath := exe + ".new"
	oldPath := exe + ".old"

	// 1. published checksum
	hr, err := u.get(hashURL)
	if err != nil {
		return fmt.Errorf("couldn't fetch checksum: %v", err)
	}
	hb, _ := io.ReadAll(io.LimitReader(hr.Body, 4096))
	hr.Body.Close()
	fields := strings.Fields(string(hb))
	if hr.StatusCode != 200 || len(fields) == 0 || len(fields[0]) != 64 {
		return errors.New("checksum file is invalid")
	}
	want := strings.ToLower(fields[0])

	// 2. download while hashing
	resp, err := u.get(assetURL)
	if err != nil {
		return fmt.Errorf("download failed: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return fmt.Errorf("download failed: HTTP %d", resp.StatusCode)
	}
	f, err := os.OpenFile(newPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
	if err != nil {
		return errors.New("can't write next to the EXE. Move NYOR to a normal folder (not Program Files) and try again")
	}
	h := sha256.New()
	total := resp.ContentLength
	if total <= 0 {
		total = size
	}
	var got int64
	buf := make([]byte, 64*1024)
	for {
		n, rerr := resp.Body.Read(buf)
		if n > 0 {
			if _, werr := f.Write(buf[:n]); werr != nil {
				f.Close()
				os.Remove(newPath)
				return werr
			}
			h.Write(buf[:n])
			got += int64(n)
			if total > 0 {
				p := float64(got) / float64(total)
				u.set(func(i *UpdateInfo) { i.Progress = p })
			}
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			f.Close()
			os.Remove(newPath)
			return fmt.Errorf("download interrupted: %v", rerr)
		}
	}
	if err := f.Close(); err != nil {
		os.Remove(newPath)
		return err
	}

	// 3. verify
	if got < 1<<20 || (size > 0 && got != size) {
		os.Remove(newPath)
		return errors.New("downloaded file has the wrong size")
	}
	if hex.EncodeToString(h.Sum(nil)) != want {
		os.Remove(newPath)
		return errors.New("checksum mismatch: the download was corrupted or tampered with, so it was not installed")
	}
	if runtime.GOOS == "windows" {
		head := make([]byte, 2)
		if ff, err := os.Open(newPath); err == nil {
			ff.Read(head)
			ff.Close()
		}
		if string(head) != "MZ" {
			os.Remove(newPath)
			return errors.New("downloaded file is not a Windows program")
		}
	}

	// 4. swap (a running EXE can be renamed but not overwritten)
	_ = os.Remove(oldPath)
	if err := os.Rename(exe, oldPath); err != nil {
		os.Remove(newPath)
		return errors.New("can't replace the EXE. Move NYOR to a normal folder and try again")
	}
	if err := os.Rename(newPath, exe); err != nil {
		_ = os.Rename(oldPath, exe) // roll back
		return fmt.Errorf("couldn't install update: %v", err)
	}
	return nil
}


 // cleanupUpdateArtifacts removes only files created beside the installed NYOR
 // executable by this updater. The old executable is retained during ordinary
 // launches and is deleted only after the replacement has successfully started.
func cleanupUpdateArtifacts(exePath string, afterSuccessfulUpdate bool) error {
	if strings.TrimSpace(exePath) == "" || !filepath.IsAbs(exePath) || !strings.EqualFold(filepath.Ext(exePath), ".exe") {
		return errors.New("refusing to clean update artifacts for an invalid executable path")
	}

	candidates := []string{exePath + ".new"}
	if afterSuccessfulUpdate {
		candidates = append(candidates, exePath+".old")
	}

	for _, path := range candidates {
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("could not remove obsolete update file %q: %w", filepath.Base(path), err)
		}
	}
	return nil
}

// loop checks on start-up and every hour when enabled.
func (u *Updater) loop() {
	select {
	case <-time.After(15 * time.Second):
	case <-u.app.quit:
		return
	}
	for {
		if u.app.Settings().AutoCheckUpdates {
			u.Check()
		}
		select {
		case <-time.After(time.Hour):
		case <-u.app.quit:
			return
		}
	}
}
