package node

import (
	"context"
	"errors"
	"testing"
	"time"

	libcrypto "github.com/libp2p/go-libp2p/core/crypto"
)

func TestInitialNetworkBaselineWaitsForMonitorSignal(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	n := &Node{ctx: ctx, networkMonitor: newNetworkChangeMonitor(nil), networkReady: make(chan struct{})}

	ready := make(chan error, 1)
	go func() { ready <- n.waitForInitialNetworkBaseline(ctx) }()
	select {
	case err := <-ready:
		t.Fatalf("wait returned before baseline signal: %v", err)
	case <-time.After(10 * time.Millisecond):
	}
	n.markInitialNetworkBaselineReady()
	if err := <-ready; err != nil {
		t.Fatalf("wait after baseline signal: %v", err)
	}
}

func TestStartedNodeSignalsInitialNetworkBaseline(t *testing.T) {
	key, _, err := libcrypto.GenerateEd25519Key(nil)
	if err != nil {
		t.Fatal(err)
	}
	n, err := StartWithOptions(context.Background(), key, Options{
		ListenAddresses: []string{"/ip4/127.0.0.1/tcp/0"},
		STUNMode:        "disabled", RelayMode: "disabled", PortMappingMode: "disabled", DisableHolePunching: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = n.Close() })
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := n.waitForInitialNetworkBaseline(ctx); err != nil {
		t.Fatalf("initial network baseline was not published: %v", err)
	}
	status := n.networkMonitor.Snapshot()
	if status.Monitoring != "active" || status.Generation == 0 {
		t.Fatalf("baseline signal preceded a usable monitor snapshot: %+v", status)
	}
}

func TestCancelledInviteDoesNotUseLocalDiagnosticFallback(t *testing.T) {
	key, _, err := libcrypto.GenerateEd25519Key(nil)
	if err != nil {
		t.Fatal(err)
	}
	n, err := StartWithOptions(context.Background(), key, Options{
		ListenAddresses: []string{"/ip4/127.0.0.1/udp/0/quic-v1"},
		RelayDiagnostic: true, STUNMode: "disabled", RelayMode: "disabled",
		PortMappingMode: "disabled", DisableHolePunching: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = n.Close() })
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, _, err = n.CreateInteractiveInviteV2(ctx)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled invite creation returned %v, want context.Canceled", err)
	}
}

func TestInitialNetworkBaselineWaitCanBeCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	n := &Node{ctx: context.Background(), networkMonitor: newNetworkChangeMonitor(nil), networkReady: make(chan struct{})}
	done := make(chan error, 1)
	go func() { done <- n.waitForInitialNetworkBaseline(ctx) }()
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled wait returned %v, want context.Canceled", err)
	}
}
