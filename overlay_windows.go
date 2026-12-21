//go:build windows

package main

import (
	"fmt"
	"log"
	"runtime"
	"strings"
	"syscall"
	"unsafe"
)

const (
	overlayWidth  = 420
	overlayHeight = 204

	overlayWSExTopmost     = 0x00000008
	overlayWSExTransparent = 0x00000020
	overlayWSExToolWindow  = 0x00000080
	overlayWSExLayered     = 0x00080000
	overlayWSExNoActivate  = 0x08000000
	overlayWSPopup         = 0x80000000

	overlayWMNCDestroy  = 0x0082
	overlayWMEraseBkgnd = 0x0014
	overlayWMPaint      = 0x000F
	overlayWMClose      = 0x0010
	overlayWMTimer      = 0x0113
	overlayWMHotkey     = 0x0312
	overlayWMNCHitTest  = 0x0084
	overlayTimerID      = 1
	overlayHotkeyID     = 1

	overlayModControl = 0x0002
	overlayModShift   = 0x0004
	overlayModNoRepeat = 0x4000

	overlaySWHide           = 0
	overlaySWShowNoActivate = 4

	overlayLWAAlpha    = 0x00000002
	overlaySWPNoActivate = 0x0010
	overlaySWPShowWindow = 0x0040

	overlayMonitorDefaultNearest = 2
	overlaySMCXScreen            = 0
	overlaySMCYScreen            = 1
	overlayDtVCenter             = 0x0004
	overlayDtSingleLine          = 0x0020
)

var (
	overlayUser32 = syscall.NewLazyDLL("user32.dll")
	overlayGDI32  = syscall.NewLazyDLL("gdi32.dll")

	pOverlayRegisterClassExW        = overlayUser32.NewProc("RegisterClassExW")
	pOverlayCreateWindowExW         = overlayUser32.NewProc("CreateWindowExW")
	pOverlayDefWindowProcW           = overlayUser32.NewProc("DefWindowProcW")
	pOverlayGetMessageW              = overlayUser32.NewProc("GetMessageW")
	pOverlayTranslateMessage         = overlayUser32.NewProc("TranslateMessage")
	pOverlayDispatchMessageW         = overlayUser32.NewProc("DispatchMessageW")
	pOverlayPostQuitMessage          = overlayUser32.NewProc("PostQuitMessage")
	pOverlaySetLayeredWindowAttrs    = overlayUser32.NewProc("SetLayeredWindowAttributes")
	pOverlayRegisterHotKey           = overlayUser32.NewProc("RegisterHotKey")
	pOverlayUnregisterHotKey         = overlayUser32.NewProc("UnregisterHotKey")
	pOverlaySetTimer                 = overlayUser32.NewProc("SetTimer")
	pOverlayKillTimer                = overlayUser32.NewProc("KillTimer")
	pOverlayShowWindow               = overlayUser32.NewProc("ShowWindow")
	pOverlaySetWindowPos             = overlayUser32.NewProc("SetWindowPos")
	pOverlayInvalidateRect           = overlayUser32.NewProc("InvalidateRect")
	pOverlayBeginPaint               = overlayUser32.NewProc("BeginPaint")
	pOverlayEndPaint                 = overlayUser32.NewProc("EndPaint")
	pOverlayGetForegroundWindow      = overlayUser32.NewProc("GetForegroundWindow")
	pOverlayMonitorFromWindow        = overlayUser32.NewProc("MonitorFromWindow")
	pOverlayGetMonitorInfoW          = overlayUser32.NewProc("GetMonitorInfoW")
	pOverlayGetSystemMetrics         = overlayUser32.NewProc("GetSystemMetrics")

	pOverlayCreateSolidBrush = overlayGDI32.NewProc("CreateSolidBrush")
	pOverlayCreatePen        = overlayGDI32.NewProc("CreatePen")
	pOverlayCreateFontW      = overlayGDI32.NewProc("CreateFontW")
	pOverlayDeleteObject     = overlayGDI32.NewProc("DeleteObject")
	pOverlayGetStockObject   = overlayGDI32.NewProc("GetStockObject")
	pOverlaySelectObject     = overlayGDI32.NewProc("SelectObject")
	pOverlaySetTextColor     = overlayGDI32.NewProc("SetTextColor")
	pOverlaySetBkMode        = overlayGDI32.NewProc("SetBkMode")
	pOverlayFillRect         = overlayUser32.NewProc("FillRect")
	pOverlayFrameRect        = overlayUser32.NewProc("FrameRect")
	pOverlayDrawTextW        = overlayUser32.NewProc("DrawTextW")

	overlayWndProcCallback = syscall.NewCallback(overlayWndProc)
	overlayClassName       = syscall.StringToUTF16Ptr("NYORGameOverlayWindow")

	overlayApp    *App
	overlayHidden bool
	overlayVisible bool
)

type overlayWndClassEx struct {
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

type overlayRect struct {
	Left   int32
	Top    int32
	Right  int32
	Bottom int32
}

type overlayPaintStruct struct {
	HDC         uintptr
	Erase       int32
	Paint       overlayRect
	Restore     int32
	IncUpdate   int32
	Reserved    [32]byte
}

type overlayMonitorInfo struct {
	Size    uint32
	Monitor overlayRect
	Work    overlayRect
	Flags   uint32
}

// startGameOverlay launches a native, click-through Win32 overlay. It does not
// inject into games, hook graphics APIs, or take keyboard/mouse focus.
func startGameOverlay(a *App) {
	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		defer func() {
			if recovered := recover(); recovered != nil {
				log.Printf("game overlay panic: %v", recovered)
			}
		}()
		overlayApp = a
		runGameOverlay()
	}()
}

func runGameOverlay() {
	instance, _, _ := pGetModuleHandleW.Call(0)
	wc := overlayWndClassEx{
		Style:      0x0001 | 0x0002, // CS_VREDRAW | CS_HREDRAW
		WndProc:    overlayWndProcCallback,
		Instance:   instance,
		ClassName:  overlayClassName,
	}
	wc.Size = uint32(unsafe.Sizeof(wc))
	if atom, _, err := pOverlayRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc))); atom == 0 {
		log.Printf("game overlay: RegisterClassExW failed: %v", err)
		return
	}

	exStyle := uintptr(overlayWSExTopmost | overlayWSExTransparent | overlayWSExToolWindow | overlayWSExLayered | overlayWSExNoActivate)
	hwnd, _, err := pOverlayCreateWindowExW.Call(
		exStyle,
		uintptr(unsafe.Pointer(overlayClassName)),
		uintptr(unsafe.Pointer(syscall.StringToUTF16Ptr("NYOR Game Overlay"))),
		uintptr(overlayWSPopup),
		0, 0, overlayWidth, overlayHeight,
		0, 0, instance, 0,
	)
	if hwnd == 0 {
		log.Printf("game overlay: CreateWindowExW failed: %v", err)
		return
	}

	alpha := uintptr(226) // approximately 89% opacity
	if r, _, e := pOverlaySetLayeredWindowAttrs.Call(hwnd, 0, alpha, overlayLWAAlpha); r == 0 {
		log.Printf("game overlay: SetLayeredWindowAttributes failed: %v", e)
	}
	if r, _, e := pOverlayRegisterHotKey.Call(hwnd, overlayHotkeyID, overlayModControl|overlayModShift|overlayModNoRepeat, 'O'); r == 0 {
		log.Printf("game overlay: Ctrl+Shift+O registration failed: %v", e)
	}
	pOverlaySetTimer.Call(hwnd, overlayTimerID, 500, 0)
	pOverlayShowWindow.Call(hwnd, overlaySWHide)

	var message winMsg
	for {
		result, _, _ := pOverlayGetMessageW.Call(uintptr(unsafe.Pointer(&message)), 0, 0, 0)
		if int32(result) <= 0 {
			break
		}
		pOverlayTranslateMessage.Call(uintptr(unsafe.Pointer(&message)))
		pOverlayDispatchMessageW.Call(uintptr(unsafe.Pointer(&message)))
	}
}

func overlayWndProc(hwnd, message, wParam, lParam uintptr) uintptr {
	switch uint32(message) {
	case overlayWMTimer:
		refreshGameOverlay(hwnd)
		return 0
	case overlayWMHotkey:
		if wParam == overlayHotkeyID && overlayApp != nil {
			d := overlayApp.OverlaySnapshot()
			if d.Enabled && len(d.GamePIDs) > 0 {
				overlayHidden = !overlayHidden
				refreshGameOverlay(hwnd)
			}
		}
		return 0
	case overlayWMPaint:
		paintGameOverlay(hwnd)
		return 0
	case overlayWMEraseBkgnd:
		return 1
	case overlayWMNCHitTest:
		return ^uintptr(0) // HTTRANSPARENT: pass all mouse input to the game
	case overlayWMClose:
		pOverlayShowWindow.Call(hwnd, overlaySWHide)
		return 0
	case overlayWMNCDestroy:
		pOverlayKillTimer.Call(hwnd, overlayTimerID)
		pOverlayUnregisterHotKey.Call(hwnd, overlayHotkeyID)
		pOverlayPostQuitMessage.Call(0)
		return 0
	}
	result, _, _ := pOverlayDefWindowProcW.Call(hwnd, message, wParam, lParam)
	return result
}

func overlayDimensions(d overlayData) (int32, int32) {
	if d.Layout == "compact" {
		return 360, 126
	}
	return overlayWidth, overlayHeight
}

func refreshGameOverlay(hwnd uintptr) {
	if overlayApp == nil {
		return
	}
	d := overlayApp.OverlaySnapshot()
	if len(d.GamePIDs) == 0 {
		overlayHidden = false
	}
	foreground := overlayForegroundGameWindow(d.GamePIDs)
	wantVisible := d.Enabled && !overlayHidden && foreground != 0

	if !wantVisible {
		if overlayVisible {
			pOverlayShowWindow.Call(hwnd, overlaySWHide)
			overlayVisible = false
		}
		return
	}

	width, height := overlayDimensions(d)
	opacity := d.Opacity
	if opacity < 40 {
		opacity = 40
	}
	if opacity > 100 {
		opacity = 100
	}
	alpha := uintptr(opacity * 255 / 100)
	pOverlaySetLayeredWindowAttrs.Call(hwnd, 0, alpha, overlayLWAAlpha)

	x, y := overlayPosition(foreground, d.Position, width, height)
	flags := uintptr(overlaySWPNoActivate)
	if !overlayVisible {
		flags |= overlaySWPShowWindow
	}
	pOverlaySetWindowPos.Call(
		hwnd, ^uintptr(0),
		uintptr(uint32(x)), uintptr(uint32(y)),
		uintptr(width), uintptr(height), flags,
	)
	if !overlayVisible {
		pOverlayShowWindow.Call(hwnd, overlaySWShowNoActivate)
		overlayVisible = true
	}
	pOverlayInvalidateRect.Call(hwnd, 0, 1)
}

func overlayForegroundGameWindow(gamePIDs []uint32) uintptr {
	if len(gamePIDs) == 0 {
		return 0
	}
	hwnd, _, _ := pOverlayGetForegroundWindow.Call()
	if hwnd == 0 {
		return 0
	}
	var pid uint32
	pGetWindowThreadPID.Call(hwnd, uintptr(unsafe.Pointer(&pid)))
	if pid == 0 {
		return 0
	}
	for _, gamePID := range gamePIDs {
		if pid == gamePID {
			return hwnd
		}
	}
	return 0
}

func overlayPosition(foreground uintptr, position string, width, height int32) (int32, int32) {
	var bounds overlayRect
	monitor, _, _ := pOverlayMonitorFromWindow.Call(foreground, overlayMonitorDefaultNearest)
	if monitor != 0 {
		info := overlayMonitorInfo{Size: uint32(unsafe.Sizeof(overlayMonitorInfo{}))}
		if result, _, _ := pOverlayGetMonitorInfoW.Call(monitor, uintptr(unsafe.Pointer(&info))); result != 0 {
			bounds = info.Work
		}
	}
	if bounds.Right <= bounds.Left || bounds.Bottom <= bounds.Top {
		screenWidth, _, _ := pOverlayGetSystemMetrics.Call(overlaySMCXScreen)
		screenHeight, _, _ := pOverlayGetSystemMetrics.Call(overlaySMCYScreen)
		bounds = overlayRect{Left: 0, Top: 0, Right: int32(screenWidth), Bottom: int32(screenHeight)}
	}
	const marginX, marginY int32 = 22, 24
	x, y := bounds.Right-width-marginX, bounds.Top+marginY
	switch position {
	case "top-left":
		x = bounds.Left + marginX
	case "bottom-right":
		y = bounds.Bottom - height - marginY
	case "bottom-left":
		x, y = bounds.Left+marginX, bounds.Bottom-height-marginY
	}
	return x, y
}

func paintGameOverlay(hwnd uintptr) {
	var ps overlayPaintStruct
	hdc, _, _ := pOverlayBeginPaint.Call(hwnd, uintptr(unsafe.Pointer(&ps)))
	if hdc == 0 {
		return
	}
	defer pOverlayEndPaint.Call(hwnd, uintptr(unsafe.Pointer(&ps)))

	d := overlayData{}
	if overlayApp != nil {
		d = overlayApp.OverlaySnapshot()
	}
	width, height := overlayDimensions(d)
	full := overlayRect{Left: 0, Top: 0, Right: width, Bottom: height}
	background := createOverlayBrush(overlayRGB(12, 15, 19))
	border := createOverlayBrush(overlayRGB(48, 58, 68))
	accent := createOverlayBrush(overlayRGB(255, 145, 0))
	if !d.Enabled {
		accent = createOverlayBrush(overlayRGB(0, 230, 118))
	}
	defer pOverlayDeleteObject.Call(background)
	defer pOverlayDeleteObject.Call(border)
	defer pOverlayDeleteObject.Call(accent)

	pOverlayFillRect.Call(hdc, uintptr(unsafe.Pointer(&full)), border)
	inner := overlayRect{Left: 1, Top: 1, Right: width - 1, Bottom: height - 1}
	pOverlayFillRect.Call(hdc, uintptr(unsafe.Pointer(&inner)), background)
	topLine := overlayRect{Left: 1, Top: 1, Right: width - 1, Bottom: 4}
	pOverlayFillRect.Call(hdc, uintptr(unsafe.Pointer(&topLine)), accent)

	labelFont := createOverlayFont(12, 600)
	mainFont := createOverlayFont(21, 700)
	valueFont := createOverlayFont(22, 700)
	stockLabelFont := false
	if labelFont == 0 {
		labelFont, _, _ = pOverlayGetStockObject.Call(17)
		stockLabelFont = true
	}
	if mainFont == 0 {
		mainFont = labelFont
	}
	if valueFont == 0 {
		valueFont = mainFont
	}
	defer func() {
		if valueFont != 0 && valueFont != mainFont && valueFont != labelFont {
			pOverlayDeleteObject.Call(valueFont)
		}
		if mainFont != 0 && mainFont != labelFont {
			pOverlayDeleteObject.Call(mainFont)
		}
		if labelFont != 0 && !stockLabelFont {
			pOverlayDeleteObject.Call(labelFont)
		}
	}()

	drawOverlayText(hdc, "NYOR  /  GAME OVERLAY", 16, 10, width-112, 20, overlayRGB(255, 145, 0), labelFont)
	drawOverlayText(hdc, "LIVE", width-58, 10, 42, 20, overlayRGB(0, 230, 118), labelFont)

	gameLabel := "Waiting for game"
	if len(d.Games) > 0 {
		gameLabel = friendlyOverlayGame(d.Games[0])
		if len(d.Games) > 1 {
			gameLabel = fmt.Sprintf("%s  +%d", gameLabel, len(d.Games)-1)
		}
	}
	drawOverlayText(hdc, gameLabel, 16, 34, width-32, 28, overlayRGB(244, 247, 250), mainFont)

	separatorBrush := createOverlayBrush(overlayRGB(42, 49, 57))
	defer pOverlayDeleteObject.Call(separatorBrush)

	if d.Layout == "compact" {
		var lines []string
		if d.ShowNetwork {
			ping := "--"
			if d.PingHave {
				if d.PingOK {
					ping = fmt.Sprintf("%.0f ms", d.PingLast)
				} else {
					ping = "LOST"
				}
			}
			lines = append(lines, fmt.Sprintf("DOWN %s   UP %s   PING %s", fmtRate(d.RxBps), fmtRate(d.TxBps), ping))
		}
		if d.ShowHardware {
			frame := d.Hardware.RTSS
			fps := "--"
			if frame.Connected && frame.HaveFPS {
				fps = fmt.Sprintf("%.0f FPS", frame.FPS)
			}
			sensors := d.Hardware.HWiNFO
			gpu := "--"
			if sensors.Connected && sensors.HaveGPUTemp {
				gpu = fmt.Sprintf("%.0f°C", sensors.GPUTempC)
			}
			lines = append(lines, fmt.Sprintf("%s   GPU %s", fps, gpu))
		}
		if len(lines) == 0 {
			lines = append(lines, "Overlay metrics are hidden in Settings")
		}
		drawOverlayText(hdc, strings.Join(lines, "   ·   "), 16, 75, width-32, 28, overlayRGB(204, 212, 220), labelFont)
		return
	}

	if d.ShowNetwork {
		drawOverlayText(hdc, "DOWNLOAD", 16, 68, 150, 16, overlayRGB(145, 155, 166), labelFont)
		drawOverlayText(hdc, "UPLOAD", 198, 68, 150, 16, overlayRGB(145, 155, 166), labelFont)
		drawOverlayText(hdc, fmtRate(d.RxBps), 16, 84, 168, 27, overlayRGB(0, 230, 118), valueFont)
		drawOverlayText(hdc, fmtRate(d.TxBps), 198, 84, 166, 27, overlayRGB(64, 196, 255), valueFont)

		separator := overlayRect{Left: 16, Top: 119, Right: width - 16, Bottom: 120}
		pOverlayFillRect.Call(hdc, uintptr(unsafe.Pointer(&separator)), separatorBrush)

		ping := "--"
		if d.PingHave {
			if d.PingOK {
				ping = fmt.Sprintf("%.0f ms", d.PingLast)
			} else {
				ping = "LOST"
			}
		}
		metrics := fmt.Sprintf("PING  %s     JITTER  %.1f ms     LOSS  %.1f%%", ping, d.Jitter, d.Loss)
		drawOverlayText(hdc, metrics, 16, 128, width-32, 18, overlayRGB(204, 212, 220), labelFont)
	}

	if d.ShowHardware {
		separator2 := overlayRect{Left: 16, Top: 151, Right: width - 16, Bottom: 152}
		pOverlayFillRect.Call(hdc, uintptr(unsafe.Pointer(&separator2)), separatorBrush)

		frame := d.Hardware.RTSS
		fps, frameTime, low := "--", "--", "--"
		if frame.Connected && frame.HaveFPS {
			fps = fmt.Sprintf("%.0f", frame.FPS)
		}
		if frame.Connected && frame.HaveFrameTime {
			frameTime = fmt.Sprintf("%.1f ms", frame.FrameTimeMS)
		}
		if frame.Connected && frame.HaveOnePercent {
			low = fmt.Sprintf("%.0f", frame.OnePercentLow)
		}
		frameLine := fmt.Sprintf("FPS  %s     FRAME  %s     1%% LOW  %s", fps, frameTime, low)
		drawOverlayText(hdc, frameLine, 16, 157, width-32, 18, overlayRGB(255, 213, 74), labelFont)

		sensors := d.Hardware.HWiNFO
		cpuTemp, gpuTemp, gpuLoad := "--", "--", "--"
		if sensors.Connected && sensors.HaveCPUTemp {
			cpuTemp = fmt.Sprintf("%.0f°C", sensors.CPUTempC)
		}
		if sensors.Connected && sensors.HaveGPUTemp {
			gpuTemp = fmt.Sprintf("%.0f°C", sensors.GPUTempC)
		}
		if sensors.Connected && sensors.HaveGPUUsage {
			gpuLoad = fmt.Sprintf("%.0f%%", sensors.GPUUsage)
		}
		sensorLine := fmt.Sprintf("CPU  %s     GPU  %s     GPU LOAD  %s", cpuTemp, gpuTemp, gpuLoad)
		drawOverlayText(hdc, sensorLine, 16, 180, width-32, 18, overlayRGB(204, 212, 220), labelFont)
	}
}

func friendlyOverlayGame(exe string) string {
	name := strings.ToLower(strings.TrimSuffix(exe, ".exe"))
	switch name {
	case "valorant-win64-shipping":
		return "VALORANT"
	case "cs2":
		return "COUNTER-STRIKE 2"
	case "hd-player", "dnplayer":
		return "LDPLAYER"
	case "robloxplayerbeta":
		return "ROBLOX"
	case "genshinimpact", "yuanshen":
		return "GENSHIN IMPACT"
	case "starrail":
		return "HONKAI: STAR RAIL"
	case "league of legends":
		return "LEAGUE OF LEGENDS"
	}
	name = strings.ReplaceAll(name, "-", " ")
	return strings.ToUpper(name)
}

func createOverlayBrush(color uintptr) uintptr {
	brush, _, _ := pOverlayCreateSolidBrush.Call(color)
	return brush
}

func createOverlayFont(height, weight int32) uintptr {
	face := syscall.StringToUTF16Ptr("Segoe UI")
	font, _, _ := pOverlayCreateFontW.Call(
		uintptr(uint32(height)), 0, 0, 0, uintptr(uint32(weight)),
		0, 0, 0, 1, 0, 0, 4, 0,
		uintptr(unsafe.Pointer(face)),
	)
	return font
}

func drawOverlayText(hdc uintptr, value string, x, y, width, height int32, color, font uintptr) {
	if value == "" || font == 0 {
		return
	}
	units := syscall.StringToUTF16(value)
	rect := overlayRect{Left: x, Top: y, Right: x + width, Bottom: y + height}
	oldFont, _, _ := pOverlaySelectObject.Call(hdc, font)
	pOverlaySetTextColor.Call(hdc, color)
	pOverlaySetBkMode.Call(hdc, 1) // TRANSPARENT
	pOverlayDrawTextW.Call(
		hdc,
		uintptr(unsafe.Pointer(&units[0])),
		^uintptr(0),
		uintptr(unsafe.Pointer(&rect)),
		overlayDtVCenter|overlayDtSingleLine,
	)
	if oldFont != 0 {
		pOverlaySelectObject.Call(hdc, oldFont)
	}
}

func overlayRGB(r, g, b uintptr) uintptr {
	return r | (g << 8) | (b << 16)
}
