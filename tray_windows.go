//go:build windows

package main

import (
	"log"
	"runtime"
	"sync"
	"syscall"
	"unsafe"
)

var (
	pRegisterClassExW       = user32.NewProc("RegisterClassExW")
	pCreateWindowExW        = user32.NewProc("CreateWindowExW")
	pDefWindowProcW         = user32.NewProc("DefWindowProcW")
	pGetMessageW            = user32.NewProc("GetMessageW")
	pTranslateMessage       = user32.NewProc("TranslateMessage")
	pDispatchMessageW       = user32.NewProc("DispatchMessageW")
	pPostQuitMessage        = user32.NewProc("PostQuitMessage")
	pPostMessageW           = user32.NewProc("PostMessageW")
	pCreatePopupMenu        = user32.NewProc("CreatePopupMenu")
	pAppendMenuW            = user32.NewProc("AppendMenuW")
	pTrackPopupMenu         = user32.NewProc("TrackPopupMenu")
	pDestroyMenu            = user32.NewProc("DestroyMenu")
	pGetCursorPos           = user32.NewProc("GetCursorPos")
	pSetForegroundWindow    = user32.NewProc("SetForegroundWindow")
	pRegisterWindowMessageW = user32.NewProc("RegisterWindowMessageW")
	pCreateIconFromRes      = user32.NewProc("CreateIconFromResourceEx")
	pShellNotifyIconW       = shell32.NewProc("Shell_NotifyIconW")
)

const (
	wmDestroy     = 0x0002
	wmNull        = 0x0000
	wmLButtonUp   = 0x0202
	wmLButtonDbl  = 0x0203
	wmRButtonUp   = 0x0205
	wmContextMenu = 0x007B
	trayMsg       = 0x0400 + 1

	nimAdd    = 0
	nimModify = 1
	nimDelete = 2
	nifMsg    = 0x1
	nifIcon   = 0x2
	nifTip    = 0x4

	mfString    = 0x0
	mfGrayed    = 0x1
	mfChecked   = 0x8
	mfSeparator = 0x800

	tpmRightButton = 0x2
	tpmNoNotify    = 0x80
	tpmReturnCmd   = 0x100

	idOpen    = 1
	idAuto    = 2
	idGaming  = 3
	idNormal  = 4
	idStartup = 5
	idExit    = 6
)

type wndClassEx struct {
	Size       uint32
	Style      uint32
	WndProc    uintptr
	ClsExtra   int32
	WndExtra   int32
	Instance   uintptr
	Icon       uintptr
	Cursor     uintptr
	Background uintptr
	MenuName   *uint16
	ClassName  *uint16
	IconSm     uintptr
}

type guid struct {
	D1 uint32
	D2 uint16
	D3 uint16
	D4 [8]byte
}

type notifyIconData struct {
	Size            uint32
	Wnd             uintptr
	ID              uint32
	Flags           uint32
	CallbackMessage uint32
	Icon            uintptr
	Tip             [128]uint16
	State           uint32
	StateMask       uint32
	Info            [256]uint16
	Version         uint32
	InfoTitle       [64]uint16
	InfoFlags       uint32
	GuidItem        guid
	BalloonIcon     uintptr
}

type winMsg struct {
	Wnd     uintptr
	Message uint32
	WParam  uintptr
	LParam  uintptr
	Time    uint32
	PtX     int32
	PtY     int32
	Private uint32
}

var (
	trayMu         sync.Mutex
	trayApp        *App
	trayWnd        uintptr
	iconNormal     uintptr
	iconGaming     uintptr
	curGaming      bool
	curTip         = appName
	taskbarCreated uint32
	trayClassName  = syscall.StringToUTF16Ptr("NYORTrayWindow")
	trayWndProcCb  = syscall.NewCallback(trayWndProc)
)

func makeHIcon(r, g, b byte) uintptr {
	bits := makeIconBits(r, g, b)
	h, _, _ := pCreateIconFromRes.Call(uintptr(unsafe.Pointer(&bits[0])), uintptr(len(bits)), 1, 0x00030000, 32, 32, 0)
	return h
}

func startTray(a *App) {
	trayApp = a
	ready := make(chan struct{})
	go func() {
		runtime.LockOSThread()
		defer func() {
			if r := recover(); r != nil {
				log.Printf("tray PANIC: %v", r)
				select {
				case <-ready:
				default:
					close(ready)
				}
			}
		}()
		trayInit()
		close(ready)
		var m winMsg
		for {
			r, _, _ := pGetMessageW.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
			if int32(r) <= 0 {
				return
			}
			pTranslateMessage.Call(uintptr(unsafe.Pointer(&m)))
			pDispatchMessageW.Call(uintptr(unsafe.Pointer(&m)))
		}
	}()
	<-ready
	a.refreshTray()
}

func trayInit() {
	iconNormal = makeHIcon(0x00, 0xE6, 0x76) // green
	iconGaming = makeHIcon(0xFF, 0x91, 0x00) // orange
	r, _, _ := pRegisterWindowMessageW.Call(uintptr(unsafe.Pointer(syscall.StringToUTF16Ptr("TaskbarCreated"))))
	taskbarCreated = uint32(r)

	hinst, _, _ := pGetModuleHandleW.Call(0)
	wc := wndClassEx{
		WndProc:   trayWndProcCb,
		Instance:  hinst,
		ClassName: trayClassName,
	}
	wc.Size = uint32(unsafe.Sizeof(wc))
	pRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc)))
	trayWnd, _, _ = pCreateWindowExW.Call(0,
		uintptr(unsafe.Pointer(trayClassName)),
		uintptr(unsafe.Pointer(syscall.StringToUTF16Ptr(appName))),
		0, 0, 0, 0, 0, 0, 0, hinst, 0)
	trayNotify(nimAdd)
}

func trayNotify(msg uintptr) {
	trayMu.Lock()
	defer trayMu.Unlock()
	if trayWnd == 0 {
		return
	}
	var nid notifyIconData
	nid.Size = uint32(unsafe.Sizeof(nid))
	nid.Wnd = trayWnd
	nid.ID = 1
	nid.Flags = nifMsg | nifIcon | nifTip
	nid.CallbackMessage = trayMsg
	nid.Icon = iconNormal
	if curGaming {
		nid.Icon = iconGaming
	}
	tip := syscall.StringToUTF16(curTip)
	if len(tip) > len(nid.Tip) {
		tip = tip[:len(nid.Tip)]
		tip[len(tip)-1] = 0
	}
	copy(nid.Tip[:], tip)
	pShellNotifyIconW.Call(msg, uintptr(unsafe.Pointer(&nid)))
}

func updateTray(tip string, gaming bool) {
	trayMu.Lock()
	changed := tip != curTip || gaming != curGaming
	curTip, curGaming = tip, gaming
	have := trayWnd != 0
	trayMu.Unlock()
	if have && changed {
		trayNotify(nimModify)
	}
}

func stopTray() {
	trayNotify(nimDelete)
	trayMu.Lock()
	trayWnd = 0
	trayMu.Unlock()
}

func trayWndProc(hwnd, msg, wp, lp uintptr) uintptr {
	switch uint32(msg) {
	case trayMsg:
		switch uint32(lp) {
		case wmLButtonUp, wmLButtonDbl:
			if trayApp != nil && trayApp.showUI != nil {
				go trayApp.showUI()
			}
		case wmRButtonUp, wmContextMenu:
			trayMenu(hwnd)
		}
		return 0
	case wmDestroy:
		pPostQuitMessage.Call(0)
		return 0
	}
	if taskbarCreated != 0 && uint32(msg) == taskbarCreated {
		trayNotify(nimAdd) // Explorer restarted: put the icon back
		return 0
	}
	r, _, _ := pDefWindowProcW.Call(hwnd, msg, wp, lp)
	return r
}

func trayMenu(hwnd uintptr) {
	a := trayApp
	if a == nil {
		return
	}
	s := a.Settings()
	menu, _, _ := pCreatePopupMenu.Call()
	if menu == 0 {
		return
	}
	defer pDestroyMenu.Call(menu)
	add := func(flags uintptr, id uintptr, text string) {
		var p uintptr
		if text != "" {
			p = uintptr(unsafe.Pointer(syscall.StringToUTF16Ptr(text)))
		}
		pAppendMenuW.Call(menu, flags, id, p)
	}
	chk := func(on bool) uintptr {
		if on {
			return mfString | mfChecked
		}
		return mfString
	}
	add(mfString, idOpen, "Open NYOR Network Manager")
	add(mfSeparator, 0, "")
	add(chk(s.Mode == "auto"), idAuto, "Mode: Auto")
	add(chk(s.Mode == "gaming"), idGaming, "Mode: Gaming")
	add(chk(s.Mode == "normal"), idNormal, "Mode: Normal")
	add(mfSeparator, 0, "")
	add(chk(s.StartWithWindows), idStartup, "Start with Windows")
	add(mfSeparator, 0, "")
	add(mfString, idExit, "Exit")

	var pt struct{ X, Y int32 }
	pGetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))
	pSetForegroundWindow.Call(hwnd)
	cmd, _, _ := pTrackPopupMenu.Call(menu, tpmRightButton|tpmReturnCmd|tpmNoNotify, uintptr(pt.X), uintptr(pt.Y), 0, hwnd, 0)
	pPostMessageW.Call(hwnd, wmNull, 0, 0)

	switch cmd {
	case idOpen:
		if a.showUI != nil {
			go a.showUI()
		}
	case idAuto:
		go a.SetMode("auto")
	case idGaming:
		go a.SetMode("gaming")
	case idNormal:
		go a.SetMode("normal")
	case idStartup:
		go a.ToggleStartup()
	case idExit:
		go a.Quit()
	}
}
