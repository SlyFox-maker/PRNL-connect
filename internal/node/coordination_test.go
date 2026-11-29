package node

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/libp2p/go-libp2p/core/crypto"
	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/pornaul/pornaul/internal/coordination"
)

func TestNodeCoordinationUsesConnectedCoordinatorAndSharedQUIC(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	newKey := func() crypto.PrivKey {
		t.Helper()
		key, _, err := crypto.GenerateEd25519Key(nil)
		if err != nil {
			t.Fatal(err)
		}
		return key
	}
	keyC, keyA, keyB := newKey(), newKey(), newKey()
	idA, err := peer.IDFromPrivateKey(keyA)
	if err != nil {
		t.Fatal(err)
	}
	idB, err := peer.IDFromPrivateKey(keyB)
	if err != nil {
		t.Fatal(err)
	}
	start := func(key crypto.PrivKey, blocked peer.ID) *Node {
		t.Helper()
		n, err := StartWithOptions(ctx, key, Options{
			ListenAddresses: []string{"/ip4/127.0.0.1/udp/0/quic-v1"},
			Version:         "0.5.8", RelayDiagnostic: true,
			BlockDirectPeer: blocked.String(), DisableHolePunching: true,
		})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = n.Close() })
		return n
	}
	coordinator := start(keyC, "")
	peerA := start(keyA, idB)
	peerB := start(keyB, idA)
	if got := peerA.Snapshot().CoordinationStats.Candidates.Accepted; got == 0 {
		t.Fatalf("relay diagnostic did not admit the loopback QUIC candidate: %+v", peerA.Snapshot().CoordinationStats.Candidates)
	}
	if got := peerA.Snapshot().CoordinationStats.Candidates.Rejected; got != 0 {
		t.Fatalf("loopback-only test unexpectedly rejected candidates: %+v", peerA.Snapshot().CoordinationStats.Candidates)
	}
	connect := func(from, to *Node) {
		t.Helper()
		if err := from.host.Connect(ctx, peer.AddrInfo{ID: to.host.ID(), Addrs: to.host.Addrs()}); err != nil {
			t.Fatal(err)
		}
	}
	connect(peerA, coordinator)
	connect(peerB, coordinator)
	state, err := peerA.ControlState(ctx, coordinator.host.ID())
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(state.Capabilities, "connection-coordination-v1") || !slices.Contains(state.ControlProtocols, string(coordination.ProtocolID)) {
		t.Fatalf("coordinator did not advertise connection coordination: %+v", state)
	}
	if peerA.host.Network().Connectedness(peerB.host.ID()) != network.NotConnected || peerB.host.Network().Connectedness(peerA.host.ID()) != network.NotConnected {
		t.Fatal("diagnostic gate did not prevent initial endpoint connection")
	}
	session, err := peerA.CoordinatePeer(ctx, peerB.host.ID())
	if err != nil {
		t.Fatalf("coordinate peer through connected intermediary: %v", err)
	}
	if session.State != coordination.StateConnected {
		t.Fatalf("coordination state %q", session.State)
	}
	if peerA.host.Network().Connectedness(peerB.host.ID()) != network.Connected || peerB.host.Network().Connectedness(peerA.host.ID()) != network.Connected {
		t.Fatal("coordination did not establish the direct QUIC connection")
	}
}
