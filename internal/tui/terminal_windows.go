//go:build windows

package tui

import (
	"strings"
	"sync"
	"syscall"
	"unsafe"
)

var (
	getConsoleOutputCodePage = syscall.NewLazyDLL("kernel32.dll").NewProc("GetConsoleOutputCP")
	getConsoleStdHandle      = syscall.NewLazyDLL("kernel32.dll").NewProc("GetStdHandle")
	getConsoleFont           = syscall.NewLazyDLL("kernel32.dll").NewProc("GetCurrentConsoleFontEx")
	createConsoleFont        = syscall.NewLazyDLL("gdi32.dll").NewProc("CreateFontW")
	selectConsoleFont        = syscall.NewLazyDLL("gdi32.dll").NewProc("SelectObject")
	getConsoleGlyphs         = syscall.NewLazyDLL("gdi32.dll").NewProc("GetGlyphIndicesW")
	deleteConsoleFont        = syscall.NewLazyDLL("gdi32.dll").NewProc("DeleteObject")
	getConsoleDeviceContext  = syscall.NewLazyDLL("user32.dll").NewProc("GetDC")
	releaseConsoleDevice     = syscall.NewLazyDLL("user32.dll").NewProc("ReleaseDC")
)

type consoleCoord struct {
	x int16
	y int16
}

type consoleFontInfo struct {
	size     uint32
	index    uint32
	fontSize consoleCoord
	family   uint32
	weight   uint32
	faceName [32]uint16
}

var (
	consoleGlyphsOnce sync.Once
	consoleGlyphsOK   bool
)

func terminalUnicodeGlyphsAvailable() bool {
	consoleGlyphsOnce.Do(func() {
		consoleGlyphsOK = detectConsoleUnicodeGlyphs()
	})
	return consoleGlyphsOK
}

func detectConsoleUnicodeGlyphs() bool {
	codePage, _, _ := getConsoleOutputCodePage.Call()
	if codePage != 65001 {
		return false
	}
	stdout, _, _ := getConsoleStdHandle.Call(^uintptr(10)) // STD_OUTPUT_HANDLE (-11).
	if stdout == 0 || stdout == ^uintptr(0) {
		return false
	}
	fontInfo := consoleFontInfo{size: uint32(unsafe.Sizeof(consoleFontInfo{}))}
	if result, _, _ := getConsoleFont.Call(stdout, 0, uintptr(unsafe.Pointer(&fontInfo))); result == 0 {
		return false
	}
	faceName := syscall.UTF16ToString(fontInfo.faceName[:])
	if strings.TrimSpace(faceName) == "" {
		return false
	}

	deviceContext, _, _ := getConsoleDeviceContext.Call(0)
	if deviceContext == 0 {
		return false
	}
	defer releaseConsoleDevice.Call(0, deviceContext)

	faceNamePointer, err := syscall.UTF16PtrFromString(faceName)
	if err != nil {
		return false
	}
	fontHeight := uintptr(int32(-int(fontInfo.fontSize.y)))
	fontWidth := uintptr(max(0, int(fontInfo.fontSize.x)))
	font, _, _ := createConsoleFont.Call(
		fontHeight, fontWidth, 0, 0, uintptr(fontInfo.weight), 0, 0, 0, 1, 0, 0, 5,
		uintptr(fontInfo.family), uintptr(unsafe.Pointer(faceNamePointer)),
	)
	if font == 0 {
		return false
	}
	defer deleteConsoleFont.Call(font)

	previousFont, _, _ := selectConsoleFont.Call(deviceContext, font)
	if previousFont == 0 || previousFont == ^uintptr(0) {
		return false
	}
	defer selectConsoleFont.Call(deviceContext, previousFont)

	// The shared topology uses Braille pixels, a filled circle, a local diamond,
	// a selection mark, and a middle dot. UTF-8 output alone does not guarantee
	// that the active classic Console Host font can render those glyphs.
	characters := []uint16{0x2801, 0x25CF, 0x25C6, 0x203A, 0x00B7}
	glyphs := make([]uint16, len(characters))
	result, _, _ := getConsoleGlyphs.Call(
		deviceContext,
		uintptr(unsafe.Pointer(&characters[0])),
		uintptr(len(characters)),
		uintptr(unsafe.Pointer(&glyphs[0])),
		1, // GGI_MARK_NONEXISTING_GLYPHS.
	)
	if result == 0xffffffff {
		return false
	}
	return topologyConsoleGlyphsSupported(glyphs)
}

func topologyConsoleGlyphsSupported(glyphs []uint16) bool {
	if len(glyphs) < 5 {
		return false
	}
	for _, glyph := range glyphs[:5] {
		if glyph == 0xffff {
			return false
		}
	}
	return true
}
