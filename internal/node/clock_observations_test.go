package node

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/libp2p/go-libp2p/core/crypto"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/pornaul/pornaul/internal/networkclock"
)

func TestConnectedPeersExchangeUntrustedClockObservationsAndStop(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	start := func() *Node {
		t.Helper()
		key, _, err := crypto.GenerateEd25519Key(nil)
		if err != nil {
			t.Fatal(err)
		}
		n, err := StartWithOptions(ctx, key, Options{
			ListenAddresses: []string{"/ip4/127.0.0.1/tcp/0"},
			RelayMode:       "disabled", STUNMode: "disabled", DisableHolePunching: true,
			Version: "test-clock-observation",
		})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = n.Close() })
		return n
	}
	first, second := start(), start()
	connectCtx, connectCancel := context.WithTimeout(ctx, 8*time.Second)
	defer connectCancel()
	if err := first.host.Connect(connectCtx, peer.AddrInfo{ID: second.host.ID(), Addrs: second.host.Addrs()}); err != nil {
		t.Fatalf("connect test peers: %v", err)
	}
	if err := waitFor(8*time.Second, func() bool {
		firstState, firstOK := first.control.RemoteState(second.host.ID())
		secondState, secondOK := second.control.RemoteState(first.host.ID())
		return firstOK && secondOK && slices.Contains(firstState.Capabilities, "peer-time-observation-v1") && slices.Contains(secondState.Capabilities, "peer-time-observation-v1")
	}); err != nil {
		t.Fatalf("optional time-observation capability was not exchanged: %v", err)
	}
	if err := waitFor(8*time.Second, func() bool {
		return first.Snapshot().Clock.AcceptedObservations > 0 && second.Snapshot().Clock.AcceptedObservations > 0
	}); err != nil {
		t.Fatalf("authenticated peers did not complete a time observation: first=%+v second=%+v", first.Snapshot().Clock, second.Snapshot().Clock)
	}
	for _, node := range []*Node{first, second} {
		clock := node.Snapshot().Clock
		if clock.PeerState != networkclock.PeerStateCollecting || clock.PeerSources != 1 || clock.UTCAnchored || clock.EstimatedOffset == nil || clock.Uncertainty == nil {
			t.Fatalf("single authenticated peer was not represented as an untrusted relative sample: %+v", clock)
		}
		if clock.Confidence == "verified" || clock.Confidence == "trusted" {
			t.Fatalf("peer data was assigned a trusted confidence: %+v", clock)
		}
	}
	closeStarted := time.Now()
	if err := first.Close(); err != nil {
		t.Fatalf("stop first Core after clock exchange: %v", err)
	}
	if err := second.Close(); err != nil {
		t.Fatalf("stop second Core after clock exchange: %v", err)
	}
	if elapsed := time.Since(closeStarted); elapsed > 8*time.Second {
		t.Fatalf("clock observation worker delayed Core shutdown: %s", elapsed)
	}
}
