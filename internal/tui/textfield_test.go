package tui

import (
	"testing"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
)

func TestTextFieldEditingAndLongPaste(t *testing.T) {
	f := newTextField("ab")
	f.Key(tea.Key{Code: tea.KeyLeft})
	f.Insert("/ip4/127.0.0.1/tcp/4001/p2p/long-peer-id\n")
	if got := f.String(); got != "a/ip4/127.0.0.1/tcp/4001/p2p/long-peer-idb" {
		t.Fatalf("insert at cursor: %q", got)
	}
	f.Key(tea.Key{Code: tea.KeyHome})
	f.Key(tea.Key{Code: tea.KeyDelete})
	f.Key(tea.Key{Code: tea.KeyEnd})
	f.Key(tea.Key{Code: tea.KeyBackspace})
	if got := f.String(); got != "/ip4/127.0.0.1/tcp/4001/p2p/long-peer-id" {
		t.Fatalf("delete/backspace: %q", got)
	}
	if f.View(12) == "" {
		t.Fatal("input view is empty")
	}
	if got := lipgloss.Width(f.View(12)); got > 12 {
		t.Fatalf("input width = %d, want at most 12", got)
	}
}

func TestCtrlVRequestsTerminalClipboard(t *testing.T) {
	if !clipboardPasteKey(tea.Key{Code: 'v', Mod: tea.ModCtrl}) {
		t.Fatal("Ctrl+V did not request clipboard")
	}
	if !clipboardPasteKey(tea.Key{Code: 'v', Mod: tea.ModCtrl | tea.ModShift}) {
		t.Fatal("Ctrl+Shift+V did not request clipboard")
	}
	if !clipboardPasteKey(tea.Key{Code: tea.KeyInsert, Mod: tea.ModShift}) {
		t.Fatal("Shift+Insert did not request clipboard")
	}
}
