//go:build windows

package main

import (
	"errors"
	"fmt"
	"path/filepath"
	"syscall"
	"time"
	"unsafe"
)

const (
	rtssFileMapRead = 0x0004

	ofnFileMustExist = 0x00001000
	ofnPathMustExist = 0x00000800
	ofnExplorer      = 0x00080000
	ofnHideReadOnly  = 0x00000004
)

var (
	sensorKernel32 = syscall.NewLazyDLL("kernel32.dll")
	sensorComdlg32 = syscall.NewLazyDLL("comdlg32.dll")

	pSensorOpenFileMapping = sensorKernel32.NewProc("OpenFileMappingW")
	pSensorMapViewOfFile   = sensorKernel32.NewProc("MapViewOfFile")
	pSensorUnmapView       = sensorKernel32.NewProc("UnmapViewOfFile")
	pSensorVirtualQuery    = sensorKernel32.NewProc("VirtualQuery")
	pSensorCloseHandle     = sensorKernel32.NewProc("CloseHandle")
	pSensorGetForeground   = user32.NewProc("GetForegroundWindow")
	pSensorGetOpenFileName = sensorComdlg32.NewProc("GetOpenFileNameW")
	pSensorCommDlgError    = sensorComdlg32.NewProc("CommDlgExtendedError")
)

type sensorMemoryBasicInfo struct {
	BaseAddress       uintptr
	AllocationBase    uintptr
	AllocationProtect uint32
	PartitionID       uint16
	RegionSize        uintptr
	State             uint32
	Protect           uint32
	Type              uint32
}

type openFileNameW struct {
	StructSize       uint32
	Owner            uintptr
	Instance         uintptr
	Filter           *uint16
	CustomFilter     *uint16
	MaxCustFilter    uint32
	FilterIndex      uint32
	File             *uint16
	MaxFile          uint32
	FileTitle        *uint16
	MaxFileTitle     uint32
	InitialDir       *uint16
	Title            *uint16
	Flags            uint32
	FileOffset       uint16
	FileExtension    uint16
	DefaultExtension *uint16
	CustData         uintptr
	Hook             uintptr
	TemplateName     *uint16
	Reserved         uintptr
	Reserved2        uint32
	FlagsEx          uint32
}

func foregroundGamePID(gamePIDs []uint32) uint32 {
	if len(gamePIDs) == 0 {
		return 0
	}
	hwnd, _, _ := pSensorGetForeground.Call()
	if hwnd == 0 {
		return 0
	}
	var pid uint32
	pGetWindowThreadPID.Call(hwnd, uintptr(unsafe.Pointer(&pid)))
	for _, candidate := range gamePIDs {
		if candidate == pid && pid != 0 {
			return pid
		}
	}
	return 0
}

// readRTSSFrameMetrics maps RTSSSharedMemoryV2 with read-only access. No OSD
// slots are written and no RTSS configuration is changed.
func readRTSSFrameMetrics(pid uint32, now time.Time) frameMetrics {
	if pid == 0 {
		return frameMetrics{Status: "Waiting for a detected game in the foreground"}
	}

	name := syscall.StringToUTF16Ptr("RTSSSharedMemoryV2")
	mapping, _, _ := pSensorOpenFileMapping.Call(rtssFileMapRead, 0, uintptr(unsafe.Pointer(name)))
	if mapping == 0 {
		return frameMetrics{Status: "RTSS not running or shared-memory access unavailable"}
	}
	defer pSensorCloseHandle.Call(mapping)

	view, _, _ := pSensorMapViewOfFile.Call(mapping, rtssFileMapRead, 0, 0, 0)
	if view == 0 {
		return frameMetrics{Status: "Could not map RTSS shared memory"}
	}
	defer pSensorUnmapView.Call(view)

	var mbi sensorMemoryBasicInfo
	queried, _, _ := pSensorVirtualQuery.Call(
		view,
		uintptr(unsafe.Pointer(&mbi)),
		unsafe.Sizeof(mbi),
	)
	if queried == 0 || mbi.RegionSize < rtssHeaderSize || mbi.RegionSize > 64<<20 {
		return frameMetrics{Status: "RTSS shared-memory region size is invalid"}
	}

	data := unsafe.Slice((*byte)(unsafe.Pointer(view)), int(mbi.RegionSize))
	metrics, err := findRTSSGameMetrics(data, pid, now)
	if err != nil {
		return frameMetrics{Status: err.Error()}
	}
	return metrics
}

// browseHWiNFOLog opens a standard Windows file picker. It does not start,
// stop, or modify HWiNFO logging.
func browseHWiNFOLog() (string, error) {
	filter, _ := syscall.UTF16FromString("HWiNFO sensor logs (*.csv)\x00*.csv\x00All files (*.*)\x00*.*\x00")
	title := syscall.StringToUTF16Ptr("Select HWiNFO sensor CSV log")
	fileBuffer := make([]uint16, 32768)

	ofn := openFileNameW{
		StructSize: uint32(unsafe.Sizeof(openFileNameW{})),
		Filter:     &filter[0],
		File:       &fileBuffer[0],
		MaxFile:    uint32(len(fileBuffer)),
		Title:      title,
		Flags:      ofnFileMustExist | ofnPathMustExist | ofnExplorer | ofnHideReadOnly,
	}
	ok, _, _ := pSensorGetOpenFileName.Call(uintptr(unsafe.Pointer(&ofn)))
	if ok == 0 {
		code, _, _ := pSensorCommDlgError.Call()
		if code == 0 {
			return "", nil // user cancelled
		}
		return "", fmt.Errorf("Windows file picker failed (code %d)", code)
	}
	path := syscall.UTF16ToString(fileBuffer)
	if path == "" || !filepath.IsAbs(path) || !filepath.Ext(pathIsCSV(path)) {
		return "", errors.New("selected file is not a supported HWiNFO CSV log")
	}
	return filepath.Clean(path), nil
}

func pathIsCSV(path string) string {
	if filepath.Ext(path) != ".csv" && filepath.Ext(path) != ".CSV" {
		return ""
	}
	return path
}
