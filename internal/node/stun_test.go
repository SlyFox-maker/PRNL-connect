package node

import (
	"context"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/libp2p/go-libp2p/core/crypto"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/pornaul/pornaul/internal/control"
)

func TestNodeSharesQUICSocketForSTUNAndChangesPolicy(t *testing.T) {
	key, _, err := crypto.GenerateEd25519Key(nil)
	if err != nil {
		t.Fatal(err)
	}
	n, err := StartWithOptions(context.Background(), key, Options{ListenAddresses: []string{"/ip4/127.0.0.1/udp/0/quic-v1"}, STUNMode: "disabled", DisableHolePunching: true})
	if err != nil {
		t.Fatal(err)
	}
	defer n.Close()
	initialID := n.PeerID()
	snapshot := n.Snapshot().STUN
	if !snapshot.Supported || len(snapshot.LocalSockets) != 1 {
		t.Fatalf("STUN did not use the QUIC listener: %+v", snapshot)
	}
	state := n.Snapshot()
	if len(state.ConfiguredListenAddresses) != 1 || state.ConfiguredListenAddresses[0] != "/ip4/127.0.0.1/udp/0/quic-v1" {
		t.Fatalf("configured listen addresses were not preserved: %v", state.ConfiguredListenAddresses)
	}
	if len(state.ListeningAddresses) != 1 || strings.Contains(state.ListeningAddresses[0], "/udp/0/") {
		t.Fatalf("active listener addresses do not show the assigned port: %v", state.ListeningAddresses)
	}
	if err := n.SetSTUNMode(context.Background(), "enabled"); err != nil {
		t.Fatal(err)
	}
	if got := n.Snapshot().STUN.ServiceStatus; got != "active · unverified" {
		t.Fatalf("unexpected enabled status %q", got)
	}
	if n.PeerID() != initialID {
		t.Fatal("STUN policy change altered Peer ID")
	}
	local, err := n.stun.LocalAddr(0)
	if err != nil {
		t.Fatal(err)
	}
	target := local.(*net.UDPAddr)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := n.waitForInitialNetworkBaseline(ctx); err != nil {
		t.Fatalf("wait for initial network baseline: %v", err)
	}
	if _, _, err := n.stun.Probe(ctx, 0, target); err != nil {
		t.Fatalf("STUN over the shared libp2p QUIC socket failed: %v", err)
	}
	if err := n.SetSTUNMode(context.Background(), "disabled"); err != nil {
		t.Fatal(err)
	}
	if got := n.Snapshot().STUN.ServiceStatus; got != "disabled" {
		t.Fatalf("unexpected disabled status %q", got)
	}
}

func TestControlStateExchangesSTUNCapabilityBetweenNodes(t *testing.T) {
	start := func() *Node {
		t.Helper()
		key, _, err := crypto.GenerateEd25519Key(nil)
		if err != nil {
			t.Fatal(err)
		}
		n, err := StartWithOptions(context.Background(), key, Options{ListenAddresses: []string{"/ip4/127.0.0.1/udp/0/quic-v1"}, STUNMode: "enabled", DisableHolePunching: true})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = n.Close() })
		return n
	}
	a, b := start(), start()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := b.host.Connect(ctx, peer.AddrInfo{ID: a.host.ID(), Addrs: a.host.Addrs()}); err != nil {
		t.Fatal(err)
	}
	state, err := b.ControlState(ctx, a.host.ID())
	if err != nil {
		t.Fatal(err)
	}
	if state.STUN == nil || !state.STUN.Supported || !state.STUN.ServiceReady {
		t.Fatalf("STUN state did not cross authenticated Control Protocol: %+v", state.STUN)
	}
	if len(state.STUN.Candidates) != 0 {
		t.Fatalf("loopback candidates must not be published: %v", state.STUN.Candidates)
	}
}

func TestDiagnosticSTUNBindingBetweenConnectedPeers(t *testing.T) {
	start := func() *Node {
		t.Helper()
		key, _, err := crypto.GenerateEd25519Key(nil)
		if err != nil {
			t.Fatal(err)
		}
		n, err := StartWithOptions(context.Background(), key, Options{
			ListenAddresses: []string{"/ip4/127.0.0.1/udp/0/quic-v1"},
			STUNMode:        "enabled", STUNDiagnostic: true, DisableHolePunching: true,
		})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = n.Close() })
		return n
	}
	a, b := start(), start()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := b.host.Connect(ctx, peer.AddrInfo{ID: a.host.ID(), Addrs: a.host.Addrs()}); err != nil {
		t.Fatal(err)
	}
	if _, err := b.ControlState(ctx, a.host.ID()); err != nil {
		t.Fatal(err)
	}
	observation, err := b.ProbeSTUNPeer(ctx, a.host.ID())
	if err != nil {
		t.Fatalf("diagnostic STUN Binding failed: %v", err)
	}
	if observation.Endpoint == "" || observation.Status != "diagnostic · observed, unverified" || observation.RTT <= 0 {
		t.Fatalf("unexpected diagnostic observation: %+v", observation)
	}
	if len(b.Snapshot().STUN.Observations) == 0 {
		t.Fatal("diagnostic STUN observation was not included in the local snapshot")
	}
}

func TestAutoSTUNDoesNotRequireExistingProvider(t *testing.T) {
	if !autoSTUNEligible([]string{"/ip4/198.51.100.10/udp/4001"}) {
		t.Fatal("a locally confirmed public UDP endpoint should permit the first Auto STUN provider")
	}
	if autoSTUNEligible(nil) {
		t.Fatal("Auto STUN should remain inactive without a confirmed public endpoint")
	}
}

func TestNetworkGenerationStalesSTUNObservationsAndResetsProviderBackoff(t *testing.T) {
	old := STUNObservation{NetworkGeneration: 3, Status: "observed · unverified"}
	if got := withCurrentNetworkGeneration(old, 4); got.Status != "stale · unverified" || old.Status != "observed · unverified" {
		t.Fatalf("old STUN observation was not presented as stale without mutating history: got=%+v old=%+v", got, old)
	}
	current := STUNObservation{NetworkGeneration: 4, Status: "observed · unverified"}
	if got := withCurrentNetworkGeneration(current, 4); got.Status != "observed · unverified" {
		t.Fatalf("current STUN observation was incorrectly marked stale: %+v", got)
	}

	id := registryTestID(t)
	peerID, err := peer.Decode(id)
	if err != nil {
		t.Fatal(err)
	}
	candidate := "/ip4/1.1.1.1/udp/41000"
	state := control.State{
		PeerID:          id,
		ListenAddresses: []string{candidate + "/quic-v1/p2p/" + id},
		STUN:            &control.STUNState{Supported: true, ServiceReady: true, Candidates: []string{candidate}},
	}
	monitor := newNetworkChangeMonitor(nil)
	monitor.mu.Lock()
	monitor.status.Generation = 4
	monitor.mu.Unlock()
	key := id + "\x00" + candidate
	n := &Node{
		networkMonitor: monitor,
		stunBackoffs:   map[string]stunProbeBackoff{key: {attempts: 8, next: time.Now().Add(time.Hour), networkGeneration: 3}},
		stunProbeQueue: make(chan stunProbe, 1),
	}
	n.observeSTUNProvider(peerID, state)
	backoff := n.stunBackoffs[key]
	if backoff.networkGeneration != 4 || backoff.attempts != 1 || !backoff.next.After(time.Now()) {
		t.Fatalf("network change did not reset just this provider's bounded probe backoff: %+v", backoff)
	}
	select {
	case probe := <-n.stunProbeQueue:
		if probe.networkGeneration != 4 || probe.peer != peerID {
			t.Fatalf("queued STUN probe has stale provenance: %+v", probe)
		}
	default:
		t.Fatal("fresh-generation provider probe was not queued")
	}
	n.observeSTUNProvider(peerID, state)
	select {
	case probe := <-n.stunProbeQueue:
		t.Fatalf("provider backoff allowed an immediate duplicate probe: %+v", probe)
	default:
	}
}

func TestConcurrentSTUNPolicySnapshots(t *testing.T) {
	key, _, err := crypto.GenerateEd25519Key(nil)
	if err != nil {
		t.Fatal(err)
	}
	n, err := StartWithOptions(context.Background(), key, Options{ListenAddresses: []string{"/ip4/127.0.0.1/udp/0/quic-v1"}, STUNMode: "enabled", DisableHolePunching: true})
	if err != nil {
		t.Fatal(err)
	}
	defer n.Close()
	var workers sync.WaitGroup
	for i := 0; i < 3; i++ {
		workers.Add(1)
		go func(index int) {
			defer workers.Done()
			modes := []string{"auto", "enabled", "disabled"}
			for j := 0; j < 20; j++ {
				if index == 0 {
					_ = n.SetSTUNMode(context.Background(), modes[j%len(modes)])
				} else {
					_ = n.Snapshot()
				}
			}
		}(i)
	}
	workers.Wait()
}
