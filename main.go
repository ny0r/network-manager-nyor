package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"time"
)

// version can be overridden at build time: -ldflags "-X main.version=1.2.0"
var version = "1.1.0"

const appName = "NYOR Network Manager"

type runtimeInfo struct {
	Port  int    `json:"port"`
	Token string `json:"token"`
}

func runtimeFile() string { return filepath.Join(os.TempDir(), "nyor-network-manager.runtime.json") }

// signalExisting asks the already-running copy to open its window.
func signalExisting() bool {
	b, err := os.ReadFile(runtimeFile())
	if err != nil {
		return false
	}
	var ri runtimeInfo
	if json.Unmarshal(b, &ri) != nil || ri.Port == 0 {
		return false
	}
	req, _ := http.NewRequest("POST", "http://127.0.0.1:"+itoa(ri.Port)+"/api/show", bytes.NewReader(nil))
	req.Header.Set("X-NYOR-Token", ri.Token)
	c := &http.Client{Timeout: 3 * time.Second}
	resp, err := c.Do(req)
	if err != nil {
		return false
	}
	resp.Body.Close()
	return resp.StatusCode == 200
}

func itoa(n int) string {
	b, _ := json.Marshal(n)
	return string(b)
}

func main() {
	minimized := flag.Bool("minimized", false, "start in the tray without opening the window")
	noUI := flag.Bool("no-ui", false, "never open the window (testing)")
	restarted := flag.Bool("restarted", false, "internal: relaunched after an update")
	flag.Parse()

	defer func() {
		if r := recover(); r != nil {
			log.Printf("PANIC: %v", r)
			showFatal(fmt.Sprintf("NYOR crashed: %v\n\nDetails are in NYOR-Data\\nyor.log", r))
		}
	}()

	if *restarted { // the previous copy is still shutting down: wait for its lock
		for i := 0; i < 50 && !acquireSingleInstance(); i++ {
			time.Sleep(300 * time.Millisecond)
		}
	} else if !acquireSingleInstance() {
		if !signalExisting() {
			showFatal("NYOR is already running but is not responding.\n\nOpen Task Manager, end \"NYOR-Network-Manager.exe\", then start it again.")
		}
		return
	}

	dataDir := pickDataDir()
	if f, err := os.OpenFile(filepath.Join(dataDir, "nyor.log"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644); err == nil {
		if st, _ := f.Stat(); st != nil && st.Size() > 1<<20 {
			f.Truncate(0)
		}
		log.SetOutput(f)
	}
	log.Printf("%s %s starting", appName, version)

	exe, _ := os.Executable()
	app := newApp(dataDir, exe)

	srv, err := startServer(app)
	if err != nil {
		log.Println("server:", err)
		showFatal("Could not start the local service:\n" + err.Error())
		return
	}
	ri, _ := json.Marshal(runtimeInfo{Port: srv.port, Token: srv.token})
	_ = os.WriteFile(runtimeFile(), ri, 0o600)

	profile := filepath.Join(dataDir, "ui-profile")
	var uiMu = make(chan struct{}, 1)
	openWin := func(focus bool) {
		select { // debounce rapid double-clicks
		case uiMu <- struct{}{}:
			func() {
				defer func() {
					if r := recover(); r != nil {
						log.Printf("openUI PANIC: %v", r)
					}
				}()
				openUI(srv.URL(), profile, focus)
			}()
			time.Sleep(1500 * time.Millisecond)
			<-uiMu
		default:
		}
	}

	app.showUI = func() { openWin(true) }

	app.start()
	startTray(app)
	app.mu.Lock()
	app.applyThrottleLocked()
	app.mu.Unlock()

	if err := cleanupUpdateArtifacts(exe, *restarted); err != nil {
		log.Println("update cleanup:", err)
	}

	if !*minimized && !*noUI {
		go openWin(false)
	}
	log.Println("UI at", srv.URL())
	if *noUI {
		println(srv.URL())
	}

	<-app.quit

	log.Println("shutting down")
	app.dm.Shutdown()
	stopTray()
	app.mu.Lock()
	for pid, orig := range app.boosted {
		restoreProcess(pid, orig)
	}
	app.mu.Unlock()
	_ = os.Remove(runtimeFile())
	if app.restart {
		log.Println("restarting after update")
		cmd := exec.Command(exe, "--restarted")
		if err := cmd.Start(); err != nil {
			log.Println("restart failed:", err)
		}
	}
}
