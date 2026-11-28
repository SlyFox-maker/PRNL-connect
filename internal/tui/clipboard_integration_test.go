package tui

import (
	"context"
	"os"
	"testing"
	"time"
)

func TestSystemClipboardRoundTrip(t *testing.T) {
	if os.Getenv("PRNL_CLIPBOARD_INTEGRATION") != "1" {
		t.Skip("set PRNL_CLIPBOARD_INTEGRATION=1 for a real system clipboard test")
	}
	service := systemClipboard{}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	previous, err := service.Paste(ctx)
	if err != nil {
		t.Skipf("cannot safely preserve the current clipboard: %v", err)
	}
	if len(previous) > 1<<20 {
		t.Skip("current clipboard is too large to preserve safely")
	}
	t.Cleanup(func() {
		restoreCtx, restoreCancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer restoreCancel()
		if _, err := service.Copy(restoreCtx, previous); err != nil {
			t.Errorf("restore clipboard: %v", err)
		}
	})
	address := "/ip4/127.0.0.1/tcp/4001/p2p/" + testPeerID(t).String()
	method, err := service.Copy(ctx, address)
	if err != nil {
		t.Fatalf("copy system clipboard: %v", err)
	}
	got, err := service.Paste(ctx)
	if err != nil || got != address {
		t.Fatalf("clipboard readback via %s: match=%t, err=%v", method, got == address, err)
	}
}
