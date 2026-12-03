//go:build !windows

package tui

func terminalUnicodeGlyphsAvailable() bool { return true }
