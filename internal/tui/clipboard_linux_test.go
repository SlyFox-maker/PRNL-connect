//go:build linux

package tui

import (
	"context"
	"testing"
	"time"
)

func TestSystemClipboardAbsentDoesNotPreventExplicitFallbacks(t *testing.T) {
	t.Setenv("DISPLAY", "")
	t.Setenv("WAYLAND_DISPLAY", "")
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if _, err := (systemClipboard{}).Copy(ctx, "complete invitation"); err == nil {
		t.Fatal("expected native clipboard absence in a display-free environment")
	}
	if err := validateOSC52Payload("complete invitation"); err != nil {
		t.Fatalf("terminal fallback rejected a complete payload: %v", err)
	}
}
