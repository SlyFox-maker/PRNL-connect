//go:build !linux && !windows

package tui

func availableClipboardBackends() []clipboardBackend { return nil }
