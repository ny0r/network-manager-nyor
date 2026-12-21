package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const maxConcurrent = 3

type Download struct {
	ID       string `json:"id"`
	URL      string `json:"url"`
	FileName string `json:"fileName"`
	Dir      string `json:"dir"`
	Status   string `json:"status"` // queued | downloading | paused | done | error
	Total    int64  `json:"total"`  // -1 unknown
	Err      string `json:"error,omitempty"`
	Added    int64  `json:"added"`

	received int64 // atomic
	speed    float64
	lastRecv int64
	cancel   context.CancelFunc
}

type DLStatus struct {
	ID       string  `json:"id"`
	URL      string  `json:"url"`
	FileName string  `json:"fileName"`
	Status   string  `json:"status"`
	Total    int64   `json:"total"`
	Received int64   `json:"received"`
	Speed    float64 `json:"speed"`
	Err      string  `json:"error,omitempty"`
}

type DownloadManager struct {
	mu       sync.Mutex
	items    []*Download
	thr      *Throttle
	file     string
	dirFn    func() string
	client   *http.Client
	dirty    bool
	quitting bool
}

func newDownloadManager(thr *Throttle, dataDir string, dirFn func() string) *DownloadManager {
	m := &DownloadManager{
		thr:   thr,
		file:  filepath.Join(dataDir, "downloads.json"),
		dirFn: dirFn,
		client: &http.Client{Transport: &http.Transport{
			Proxy:                 http.ProxyFromEnvironment,
			ResponseHeaderTimeout: 30 * time.Second,
			TLSHandshakeTimeout:   15 * time.Second,
			IdleConnTimeout:       30 * time.Second,
		}},
	}
	m.load()
	go m.ticker()
	return m
}

func (m *DownloadManager) load() {
	b, err := os.ReadFile(m.file)
	if err != nil {
		return
	}
	var items []*Download
	if json.Unmarshal(b, &items) != nil {
		return
	}
	for _, d := range items {
		if d.ID == "" || d.URL == "" || d.FileName == "" {
			continue
		}
		switch d.Status {
		case "downloading", "queued":
			d.Status = "paused"
		}
		if d.Status != "done" {
			if st, err := os.Stat(d.partPath()); err == nil {
				d.received = st.Size()
			} else {
				d.received = 0
			}
		} else if st, err := os.Stat(d.finalPath()); err == nil {
			d.received = st.Size()
		}
		m.items = append(m.items, d)
	}
}

func (m *DownloadManager) saveLocked() {
	type persist struct {
		*Download
	}
	b, err := json.MarshalIndent(m.items, "", "  ")
	if err != nil {
		return
	}
	tmp := m.file + ".tmp"
	if os.WriteFile(tmp, b, 0o644) == nil {
		_ = os.Rename(tmp, m.file)
	}
	m.dirty = false
}

func (d *Download) finalPath() string { return filepath.Join(d.Dir, d.FileName) }
func (d *Download) partPath() string  { return d.finalPath() + ".part" }

// ticker computes per-download speeds and persists progress.
func (m *DownloadManager) ticker() {
	n := 0
	for range time.Tick(time.Second) {
		m.mu.Lock()
		for _, d := range m.items {
			cur := atomic.LoadInt64(&d.received)
			if d.Status == "downloading" {
				inst := float64(cur - d.lastRecv)
				d.speed = d.speed*0.5 + inst*0.5
				m.dirty = true
			} else {
				d.speed = 0
			}
			d.lastRecv = cur
		}
		n++
		if m.dirty && n%5 == 0 {
			m.saveLocked()
		}
		m.mu.Unlock()
	}
}

func (m *DownloadManager) List() []*DLStatus {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]*DLStatus, 0, len(m.items))
	for i := len(m.items) - 1; i >= 0; i-- { // newest first
		d := m.items[i]
		out = append(out, &DLStatus{
			ID: d.ID, URL: d.URL, FileName: d.FileName, Status: d.Status,
			Total: d.Total, Received: atomic.LoadInt64(&d.received),
			Speed: d.speed, Err: d.Err,
		})
	}
	return out
}

func (m *DownloadManager) find(id string) *Download {
	for _, d := range m.items {
		if d.ID == id {
			return d
		}
	}
	return nil
}

func randID() string {
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

var reservedNames = map[string]bool{"con": true, "prn": true, "aux": true, "nul": true,
	"com1": true, "com2": true, "com3": true, "com4": true, "com5": true, "com6": true, "com7": true, "com8": true, "com9": true,
	"lpt1": true, "lpt2": true, "lpt3": true, "lpt4": true, "lpt5": true, "lpt6": true, "lpt7": true, "lpt8": true, "lpt9": true}

func sanitizeFileName(s string) string {
	s = strings.ReplaceAll(s, "\\", "/")
	s = path.Base(s)
	var b strings.Builder
	for _, r := range s {
		switch {
		case r < 32, strings.ContainsRune(`<>:"/\|?*`, r):
			b.WriteRune('_')
		default:
			b.WriteRune(r)
		}
	}
	s = strings.TrimRight(b.String(), ". ")
	s = strings.TrimLeft(s, " ")
	if r := []rune(s); len(r) > 150 {
		ext := filepath.Ext(s)
		if len([]rune(ext)) > 20 {
			ext = ""
		}
		s = string(r[:150-len([]rune(ext))]) + ext
	}
	if s == "" || s == "." || s == ".." {
		return "download"
	}
	base := strings.ToLower(strings.TrimSuffix(s, filepath.Ext(s)))
	if reservedNames[base] {
		s = "_" + s
	}
	return s
}

func nameFromURL(u *url.URL) string {
	n, err := url.PathUnescape(path.Base(u.Path))
	if err != nil || n == "" || n == "/" || n == "." {
		return "download"
	}
	return sanitizeFileName(n)
}

// uniqueName avoids overwriting existing files or colliding with other entries.
func (m *DownloadManager) uniqueNameLocked(dir, name string) string {
	ext := filepath.Ext(name)
	base := strings.TrimSuffix(name, ext)
	cand := name
	for i := 1; ; i++ {
		taken := false
		for _, d := range m.items {
			if d.Dir == dir && strings.EqualFold(d.FileName, cand) {
				taken = true
			}
		}
		if !taken {
			if _, err := os.Stat(filepath.Join(dir, cand)); err == nil {
				taken = true
			} else if _, err := os.Stat(filepath.Join(dir, cand+".part")); err == nil {
				taken = true
			}
		}
		if !taken {
			return cand
		}
		cand = fmt.Sprintf("%s (%d)%s", base, i, ext)
	}
}

func (m *DownloadManager) Add(raw string) (*DLStatus, error) {
	raw = strings.TrimSpace(raw)
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, errors.New("Enter a valid http:// or https:// link")
	}
	dir := m.dirFn()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, fmt.Errorf("Can't use download folder: %v", err)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	d := &Download{
		ID: randID(), URL: u.String(), Dir: dir, Status: "queued", Total: -1,
		FileName: m.uniqueNameLocked(dir, nameFromURL(u)), Added: time.Now().Unix(),
	}
	m.items = append(m.items, d)
	m.scheduleLocked()
	m.saveLocked()
	return &DLStatus{ID: d.ID, FileName: d.FileName, Status: d.Status, Total: -1}, nil
}

func (m *DownloadManager) activeLocked() int {
	n := 0
	for _, d := range m.items {
		if d.Status == "downloading" {
			n++
		}
	}
	return n
}

func (m *DownloadManager) scheduleLocked() {
	if m.quitting {
		return
	}
	for _, d := range m.items {
		if m.activeLocked() >= maxConcurrent {
			return
		}
		if d.Status == "queued" {
			m.startLocked(d)
		}
	}
}

func (m *DownloadManager) startLocked(d *Download) {
	ctx, cancel := context.WithCancel(context.Background())
	d.cancel = cancel
	d.Status = "downloading"
	d.Err = ""
	go m.run(ctx, d)
}

func (m *DownloadManager) setStatus(d *Download, st, errMsg string) {
	m.mu.Lock()
	d.Status, d.Err = st, errMsg
	d.speed = 0
	d.cancel = nil
	m.scheduleLocked()
	m.saveLocked()
	m.mu.Unlock()
}

func (m *DownloadManager) run(ctx context.Context, d *Download) {
	var err error
	for attempt := 0; attempt < 6; attempt++ {
		err = m.transfer(ctx, d)
		if err == nil {
			m.setStatus(d, "done", "")
			return
		}
		if ctx.Err() != nil {
			return // paused or cancelled; caller already set the status
		}
		var fe fatalErr
		if errors.As(err, &fe) {
			break
		}
		if sleepCtx(ctx, time.Duration(attempt+1)*2*time.Second) != nil {
			return
		}
	}
	m.setStatus(d, "error", err.Error())
}

type fatalErr struct{ msg string }

func (e fatalErr) Error() string { return e.msg }

func (m *DownloadManager) transfer(ctx context.Context, d *Download) error {
	if err := os.MkdirAll(d.Dir, 0o755); err != nil {
		return fatalErr{"Can't create folder: " + err.Error()}
	}
	part := d.partPath()
	var offset int64
	if st, err := os.Stat(part); err == nil {
		offset = st.Size()
	}
	req, err := http.NewRequestWithContext(ctx, "GET", d.URL, nil)
	if err != nil {
		return fatalErr{err.Error()}
	}
	req.Header.Set("User-Agent", "NYOR-Network-Manager/"+version)
	if offset > 0 {
		req.Header.Set("Range", fmt.Sprintf("bytes=%d-", offset))
	}
	resp, err := m.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	switch {
	case resp.StatusCode == http.StatusRequestedRangeNotSatisfiable && offset > 0:
		// Already have everything the server can give us.
		m.mu.Lock()
		d.Total = offset
		m.mu.Unlock()
		return os.Rename(part, d.finalPath())
	case resp.StatusCode == http.StatusPartialContent:
		// resuming
	case resp.StatusCode == http.StatusOK:
		if offset > 0 { // server ignored Range: start over
			offset = 0
		}
	case resp.StatusCode >= 400 && resp.StatusCode < 500 && resp.StatusCode != 408 && resp.StatusCode != 429:
		return fatalErr{fmt.Sprintf("Server said %s", resp.Status)}
	default:
		return fmt.Errorf("server said %s", resp.Status)
	}

	total := int64(-1)
	if resp.ContentLength >= 0 {
		total = resp.ContentLength + offset
	}
	flags := os.O_CREATE | os.O_WRONLY
	if offset == 0 {
		flags |= os.O_TRUNC
		// Nice name from Content-Disposition on a fresh start.
		if cd := resp.Header.Get("Content-Disposition"); cd != "" {
			if _, p, err := mime.ParseMediaType(cd); err == nil && p["filename"] != "" {
				m.renameFresh(d, sanitizeFileName(p["filename"]))
				part = d.partPath()
			}
		}
	}
	f, err := os.OpenFile(part, flags, 0o644)
	if err != nil {
		return fatalErr{"Can't write file: " + err.Error()}
	}
	if offset > 0 {
		if _, err := f.Seek(offset, io.SeekStart); err != nil {
			f.Close()
			return fatalErr{err.Error()}
		}
	}
	m.mu.Lock()
	d.Total = total
	m.mu.Unlock()
	atomic.StoreInt64(&d.received, offset)

	buf := make([]byte, 32*1024)
	for {
		if err := m.thr.Wait(ctx, len(buf)); err != nil {
			f.Close()
			return err
		}
		n, rerr := resp.Body.Read(buf)
		if n > 0 {
			if _, werr := f.Write(buf[:n]); werr != nil {
				f.Close()
				return fatalErr{"Write failed: " + werr.Error()}
			}
			atomic.AddInt64(&d.received, int64(n))
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			f.Close()
			return rerr
		}
	}
	if err := f.Close(); err != nil {
		return fatalErr{err.Error()}
	}
	got := atomic.LoadInt64(&d.received)
	if total >= 0 && got != total {
		return fmt.Errorf("incomplete download (%d of %d bytes)", got, total)
	}
	m.mu.Lock()
	d.Total = got
	m.mu.Unlock()
	return os.Rename(part, d.finalPath())
}

func (m *DownloadManager) renameFresh(d *Download, name string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if strings.EqualFold(name, d.FileName) {
		d.FileName = name
		return
	}
	// temporarily hide this entry's own name from the collision check
	old := d.FileName
	d.FileName = "\x00"
	d.FileName = m.uniqueNameLocked(d.Dir, name)
	_ = os.Remove(filepath.Join(d.Dir, old+".part"))
}

func (m *DownloadManager) Pause(id string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	d := m.find(id)
	if d == nil {
		return
	}
	switch d.Status {
	case "downloading":
		if d.cancel != nil {
			d.cancel()
		}
		d.Status, d.speed, d.cancel = "paused", 0, nil
	case "queued":
		d.Status = "paused"
	default:
		return
	}
	m.scheduleLocked()
	m.saveLocked()
}

func (m *DownloadManager) Resume(id string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	d := m.find(id)
	if d == nil || (d.Status != "paused" && d.Status != "error") {
		return
	}
	d.Status, d.Err = "queued", ""
	m.scheduleLocked()
	m.saveLocked()
}

// Remove cancels a running download, deletes its partial file and drops the
// entry. Finished files are never deleted.
func (m *DownloadManager) Remove(id string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i, d := range m.items {
		if d.ID != id {
			continue
		}
		if d.cancel != nil {
			d.cancel()
		}
		if d.Status != "done" {
			go func(p string) { time.Sleep(300 * time.Millisecond); _ = os.Remove(p) }(d.partPath())
		}
		m.items = append(m.items[:i], m.items[i+1:]...)
		break
	}
	m.scheduleLocked()
	m.saveLocked()
}

func (m *DownloadManager) FilePath(id string) (string, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	d := m.find(id)
	if d == nil {
		return "", false
	}
	if d.Status == "done" {
		return d.finalPath(), true
	}
	return d.partPath(), true
}

// Shutdown pauses everything so progress is kept for next launch.
func (m *DownloadManager) Shutdown() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.quitting = true
	for _, d := range m.items {
		if d.cancel != nil {
			d.cancel()
		}
		if d.Status == "downloading" || d.Status == "queued" {
			d.Status = "paused"
		}
	}
	m.saveLocked()
}
