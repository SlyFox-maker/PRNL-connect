package tui

import (
	"context"
	"errors"
	"fmt"
	"syscall"
	"time"
	"unicode/utf16"
	"unsafe"
)

const (
	cfUnicodeText = 13
	gmMoveable    = 0x0002
)

var (
	user32           = syscall.NewLazyDLL("user32.dll")
	kernel32         = syscall.NewLazyDLL("kernel32.dll")
	openClipboard    = user32.NewProc("OpenClipboard")
	closeClipboard   = user32.NewProc("CloseClipboard")
	emptyClipboard   = user32.NewProc("EmptyClipboard")
	setClipboardData = user32.NewProc("SetClipboardData")
	getClipboardData = user32.NewProc("GetClipboardData")
	globalAlloc      = kernel32.NewProc("GlobalAlloc")
	globalLock       = kernel32.NewProc("GlobalLock")
	globalUnlock     = kernel32.NewProc("GlobalUnlock")
	globalFree       = kernel32.NewProc("GlobalFree")
	globalSize       = kernel32.NewProc("GlobalSize")
)

type windowsClipboard struct{}

func (windowsClipboard) name() string { return "Windows clipboard" }

func (windowsClipboard) copy(ctx context.Context, value string) error {
	units, err := syscall.UTF16FromString(value)
	if err != nil {
		return err
	}
	if err := openWindowsClipboard(ctx); err != nil {
		return err
	}
	defer closeClipboard.Call()
	if ok, _, _ := emptyClipboard.Call(); ok == 0 {
		return errors.New("EmptyClipboard failed")
	}
	bytes := uintptr(len(units) * 2)
	handle, _, _ := globalAlloc.Call(gmMoveable, bytes)
	if handle == 0 {
		return errors.New("GlobalAlloc failed")
	}
	owned := true
	defer func() {
		if owned {
			globalFree.Call(handle)
		}
	}()
	ptr, _, _ := globalLock.Call(handle)
	if ptr == 0 {
		return errors.New("GlobalLock failed")
	}
	copy(unsafe.Slice((*uint16)(unsafe.Pointer(ptr)), len(units)), units)
	globalUnlock.Call(handle)
	if result, _, _ := setClipboardData.Call(cfUnicodeText, handle); result == 0 {
		return errors.New("SetClipboardData failed")
	}
	owned = false
	return nil
}

func (windowsClipboard) paste(ctx context.Context) (string, error) {
	if err := openWindowsClipboard(ctx); err != nil {
		return "", err
	}
	defer closeClipboard.Call()
	handle, _, _ := getClipboardData.Call(cfUnicodeText)
	if handle == 0 {
		return "", errors.New("Unicode text is unavailable in clipboard")
	}
	ptr, _, _ := globalLock.Call(handle)
	if ptr == 0 {
		return "", errors.New("GlobalLock failed")
	}
	defer globalUnlock.Call(handle)
	bytes, _, _ := globalSize.Call(handle)
	if bytes < 2 || bytes > 16<<20 {
		return "", fmt.Errorf("clipboard text size is invalid: %d", bytes)
	}
	units := unsafe.Slice((*uint16)(unsafe.Pointer(ptr)), int(bytes/2))
	end := 0
	for end < len(units) && units[end] != 0 {
		end++
	}
	return string(utf16.Decode(units[:end])), nil
}

func openWindowsClipboard(ctx context.Context) error {
	for {
		if ok, _, _ := openClipboard.Call(0); ok != 0 {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(25 * time.Millisecond):
		}
	}
}

func availableClipboardBackends() []clipboardBackend {
	return []clipboardBackend{windowsClipboard{}}
}
