//go:build windows && amd64

package main

import "unsafe"

// Compile-time checks that our hand-written Win32 structs match the sizes
// Windows expects on 64-bit. The build fails if any of them is off.
var (
	_ [860]byte = [unsafe.Sizeof(mibIfRow{})]byte{}       // MIB_IFROW
	_ [976]byte = [unsafe.Sizeof(notifyIconData{})]byte{} // NOTIFYICONDATAW
	_ [80]byte  = [unsafe.Sizeof(wndClassEx{})]byte{}     // WNDCLASSEXW
	_ [48]byte  = [unsafe.Sizeof(winMsg{})]byte{}         // MSG
)
