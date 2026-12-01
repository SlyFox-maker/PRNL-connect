package node

import (
	"context"
	"fmt"
	"net"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/libp2p/go-libp2p/core/crypto"
	"github.com/libp2p/go-libp2p/core/peer"
)

func coldJoinTestNode(t *testing.T, key crypto.PrivKey, options Options) *Node {
	t.Helper()
	if len(options.ListenAddresses) == 0 {
		options.ListenAddresses = []string{"/ip4/127.0.0.1/tcp/0"}
	}
	options.RelayDiagnostic = true // Explicitly permits loopback only in this local test topology.
	options.Version = "test-cold-join"
	n, err := StartWithOptions(context.Background(), key, options)
	if err != nil {
		t.Fatalf("start local test node: %v", err)
	}
	t.Cleanup(func() {
		if err := n.Close(); err != nil {
			t.Errorf("close local test node: %v", err)
		}
	})
	return n
}

func coldJoinKey(t *testing.T) crypto.PrivKey {
	t.Helper()
	key, _, err := crypto.GenerateEd25519Key(nil)
	if err != nil {
		t.Fatal(err)
	}
	return key
}

func TestColdJoinThroughOrdinaryPeerAfterBootstrapStops(t *testing.T) {
	bootstrap := coldJoinTestNode(t, coldJoinKey(t), Options{
		ListenAddresses: []string{"/ip4/127.0.0.1/tcp/0"}, Bootstrap: true,
	})
	bootstrapAddress := bootstrap.ListenAddresses()[0]
	peerB := coldJoinTestNode(t, coldJoinKey(t), Options{
		ListenAddresses: []string{"/ip4/127.0.0.1/tcp/0"}, BootstrapPeer: bootstrapAddress,
	})
	peerD := coldJoinTestNode(t, coldJoinKey(t), Options{
		ListenAddresses: []string{"/ip4/127.0.0.1/tcp/0"}, BootstrapPeer: bootstrapAddress,
	})
	dID := peerD.host.ID()
	if err := waitForDiscoveryAndPing(peerB, dID, 35*time.Second); err != nil {
		t.Fatalf("form existing B/D network through C: %v", err)
	}
	if !peerB.Connected(dID) {
		t.Fatal("ordinary entry peer B did not retain its participant connection")
	}
	var activeSummary *PeerSummary
	for _, summary := range peerB.Snapshot().KnownPeers {
		if summary.PeerID == dID {
			copy := summary
			activeSummary = &copy
			break
		}
	}
	if activeSummary == nil || !activeSummary.Connected || len(activeSummary.ActiveConnections) == 0 {
		t.Fatalf("Snapshot omitted authenticated active connection details for %s: %+v", dID, activeSummary)
	}
	connection := activeSummary.ActiveConnections[0]
	if connection.Direction == "unknown" || connection.Transport == "unknown" || connection.Opened.IsZero() || connection.LocalAddress == "" || connection.RemoteAddress == "" {
		t.Fatalf("Snapshot active connection is missing measured libp2p facts: %+v", connection)
	}
	if slices.Contains(peerB.ActiveRoles(), "bootstrap") {
		t.Fatal("ordinary entry peer unexpectedly has a Bootstrap role")
	}
	if err := bootstrap.Close(); err != nil {
		t.Fatalf("stop the original Bootstrap: %v", err)
	}

	registryPath := filepath.Join(t.TempDir(), "new-peer-network-state.json")
	newIdentity := coldJoinKey(t)
	joining := coldJoinTestNode(t, newIdentity, Options{
		ListenAddresses: []string{"/ip4/127.0.0.1/tcp/0"},
		EntryPoints:     []string{peerB.ListenAddresses()[0]}, RegistryPath: registryPath,
	})
	if joining.PeerID() == peerB.PeerID() || joining.PeerID() == peerD.PeerID() || joining.PeerID() == bootstrap.PeerID() {
		t.Fatal("cold join reused an existing participant identity")
	}
	if err := waitFor(15*time.Second, func() bool { return joining.Connected(peerB.host.ID()) }); err != nil {
		t.Fatalf("cold join did not authenticate ordinary entry peer B: %v; recovery=%+v", err, joining.Snapshot().Recovery)
	}
	if !joining.dhtRoutingReady() {
		t.Fatal("authenticated entry connection did not restore DHT routing")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	state, err := joining.ControlState(ctx, peerB.host.ID())
	if err != nil || state.PeerID != peerB.PeerID() {
		cancel()
		t.Fatalf("Cold Join Control State exchange: peer=%q err=%v", state.PeerID, err)
	}
	cancel()
	if err := waitForDiscoveryAndPing(joining, dID, 45*time.Second); err != nil {
		t.Fatalf("cold join did not discover and authenticate another participant: %v; recovery=%+v", err, joining.Snapshot().Recovery)
	}
	if !joining.dhtRoutingReady() || !joining.Connected(dID) {
		t.Fatal("new peer did not join the DHT-backed network")
	}
	ctx, cancel = context.WithTimeout(context.Background(), 8*time.Second)
	if _, err := joining.Ping(ctx, dID); err != nil {
		cancel()
		t.Fatalf("Ping between cold joiner and discovered participant: %v", err)
	}
	cancel()

	if err := peerB.Close(); err != nil {
		t.Fatalf("stop inviting peer B: %v", err)
	}
	if !joining.Connected(dID) {
		t.Fatal("stopping the inviting peer disconnected the independent D path")
	}
	ctx, cancel = context.WithTimeout(context.Background(), 8*time.Second)
	if _, err := joining.Ping(ctx, dID); err != nil {
		cancel()
		t.Fatalf("Ping after the inviting peer stopped: %v", err)
	}
	cancel()

	if err := joining.Close(); err != nil {
		t.Fatalf("stop cold joiner before restart: %v", err)
	}
	restarted := coldJoinTestNode(t, newIdentity, Options{
		ListenAddresses: []string{"/ip4/127.0.0.1/tcp/0"}, RegistryPath: registryPath,
	})
	if restarted.PeerID() != joining.PeerID() {
		t.Fatal("Peer ID changed when restarting the cold-joined profile")
	}
	if err := waitFor(25*time.Second, func() bool { return restarted.Connected(dID) }); err != nil {
		t.Fatalf("cold-joined profile did not recover from its saved participant after restart: %v; recovery=%+v", err, restarted.Snapshot().Recovery)
	}
	ctx, cancel = context.WithTimeout(context.Background(), 8*time.Second)
	if _, err := restarted.Ping(ctx, dID); err != nil {
		cancel()
		t.Fatalf("Ping after cold-joined profile restart: %v", err)
	}
	cancel()
}

func TestColdJoinWaitsWithoutEntryPointThenUsesAlternative(t *testing.T) {
	// Pick the minimum and maximum of a small generated key set so the test
	// always has an unavailable Peer ID ordered before the live peer. Repeatedly
	// hoping a random ID sorts below an already selected peer made this test
	// flaky for peers near the bottom of the ID ordering.
	var lowestKey, highestKey crypto.PrivKey
	var lowestID, highestID peer.ID
	for lowestKey == nil || lowestID == highestID {
		key := coldJoinKey(t)
		id, err := peer.IDFromPrivateKey(key)
		if err != nil {
			t.Fatal(err)
		}
		if lowestKey == nil || id < lowestID {
			lowestKey, lowestID = key, id
		}
		if highestKey == nil || id > highestID {
			highestKey, highestID = key, id
		}
	}
	entry := coldJoinTestNode(t, highestKey, Options{})
	registryPath := filepath.Join(t.TempDir(), "cold-profile-network-state.json")
	joining := coldJoinTestNode(t, coldJoinKey(t), Options{RegistryPath: registryPath})
	initial := joining.Snapshot().Recovery
	if initial.State != "no usable candidates" || initial.Candidates != 0 || joining.ConnectionCount() != 0 {
		t.Fatalf("empty profile did not wait without claiming a connection: %+v", initial)
	}

	port := 1
	listener, err := net.Listen("tcp6", "[::1]:0")
	if err == nil {
		port = listener.Addr().(*net.TCPAddr).Port
		if err := listener.Close(); err != nil {
			t.Fatal(err)
		}
	}
	offlineID := lowestID
	// A local IPv6-only first candidate must not prevent fallback to the live
	// IPv4 peer on hosts where IPv6 has no usable route or listener.
	offline := fmt.Sprintf("/ip6/::1/tcp/%d/p2p/%s", port, offlineID)
	if err := joining.AddEntryPoints([]string{offline, entry.ListenAddresses()[0]}); err != nil {
		t.Fatalf("add offline and available entry points: %v", err)
	}
	if err := waitFor(20*time.Second, func() bool {
		joining.recoveryMu.Lock()
		defer joining.recoveryMu.Unlock()
		return joining.retries[offlineID].failures > 0 && joining.Connected(entry.host.ID())
	}); err != nil {
		joining.recoveryMu.Lock()
		failed := joining.retries[offlineID]
		joining.recoveryMu.Unlock()
		t.Fatalf("Recovery did not skip the failed first point for the available alternative: failed=%+v snapshot=%+v err=%v", failed, joining.Snapshot().Recovery, err)
	}
	state := joining.Snapshot().Recovery
	if state.Candidates != 2 || !joining.Connected(entry.host.ID()) {
		t.Fatalf("alternative entry point was not selected from the bounded candidate set: recovery=%+v", state)
	}
	joining.recoveryMu.Lock()
	offlineRetry := joining.retries[offlineID]
	joining.recoveryMu.Unlock()
	if offlineRetry.next.IsZero() || !offlineRetry.next.After(time.Now()) {
		t.Fatalf("unavailable entry point has no bounded retry cooldown: %+v", offlineRetry)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	if _, err := joining.ControlState(ctx, entry.host.ID()); err != nil {
		cancel()
		t.Fatalf("Control State after alternative cold join: %v", err)
	}
	if _, err := joining.Ping(ctx, entry.host.ID()); err != nil {
		cancel()
		t.Fatalf("Ping after alternative cold join: %v", err)
	}
	cancel()
}

func TestColdJoinRejectsPeerIDMismatch(t *testing.T) {
	remote := coldJoinTestNode(t, coldJoinKey(t), Options{})
	wrongKey := coldJoinKey(t)
	wrongID, err := peer.IDFromPrivateKey(wrongKey)
	if err != nil {
		t.Fatal(err)
	}
	address := remote.ListenAddresses()[0]
	address = address[:len(address)-len("/p2p/"+remote.PeerID())] + "/p2p/" + wrongID.String()
	joining := coldJoinTestNode(t, coldJoinKey(t), Options{EntryPoints: []string{address}})
	if err := waitFor(15*time.Second, func() bool {
		joining.recoveryMu.Lock()
		defer joining.recoveryMu.Unlock()
		return joining.retries[wrongID].failures > 0
	}); err != nil {
		t.Fatalf("mismatched invitation was not attempted and rejected: %v", err)
	}
	if joining.Connected(wrongID) || joining.Connected(remote.host.ID()) {
		t.Fatal("Cold Join authenticated an endpoint under a different Peer ID")
	}
	if len(joining.Neighbors()) != 0 {
		t.Fatalf("mismatched endpoint became a live neighbor: %+v", joining.Neighbors())
	}
}

func TestColdJoinOverTCPAndQUIC(t *testing.T) {
	for _, test := range []struct {
		name         string
		listen       string
		transport    string
		wantPathPart string
	}{
		{name: "tcp", listen: "/ip4/127.0.0.1/tcp/0", transport: "tcp", wantPathPart: "Direct · TCP"},
		{name: "quic", listen: "/ip4/127.0.0.1/udp/0/quic-v1", transport: "udp", wantPathPart: "Direct · QUIC"},
	} {
		t.Run(test.name, func(t *testing.T) {
			entry := coldJoinTestNode(t, coldJoinKey(t), Options{ListenAddresses: []string{test.listen}})
			joining := coldJoinTestNode(t, coldJoinKey(t), Options{ListenAddresses: []string{test.listen}, EntryPoints: []string{entry.ListenAddresses()[0]}})
			if err := waitFor(12*time.Second, func() bool { return joining.Connected(entry.host.ID()) }); err != nil {
				t.Fatalf("automatic %s Cold Join: %v; recovery=%+v", test.transport, err, joining.Snapshot().Recovery)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
			defer cancel()
			state, err := joining.ControlState(ctx, entry.host.ID())
			if err != nil || state.PeerID != entry.PeerID() {
				t.Fatalf("%s Control Protocol authentication: peer=%q err=%v", test.transport, state.PeerID, err)
			}
			if _, err := joining.Ping(ctx, entry.host.ID()); err != nil {
				t.Fatalf("%s libp2p Ping: %v", test.transport, err)
			}
			var paths []string
			for _, summary := range joining.Snapshot().KnownPeers {
				if summary.PeerID == entry.host.ID() {
					paths = summary.ActivePaths
				}
			}
			matched := false
			for _, path := range paths {
				if len(path) >= len(test.wantPathPart) && path[:len(test.wantPathPart)] == test.wantPathPart {
					matched = true
				}
			}
			if !matched {
				t.Fatalf("active path %v does not show %s", paths, test.wantPathPart)
			}
		})
	}
}

func TestColdJoinConfigurationRejectsUDPWithoutQUIC(t *testing.T) {
	key := coldJoinKey(t)
	remoteKey := coldJoinKey(t)
	remoteID, err := peer.IDFromPrivateKey(remoteKey)
	if err != nil {
		t.Fatal(err)
	}
	_, err = StartWithOptions(context.Background(), key, Options{
		ListenAddresses: []string{"/ip4/127.0.0.1/tcp/0"},
		EntryPoints:     []string{"/ip4/203.0.113.9/udp/9000/p2p/" + remoteID.String()},
	})
	if err == nil {
		t.Fatal("Cold Join accepted a UDP address without a supported transport protocol")
	}
}

func TestColdJoinThroughRelayCircuitWithoutOwnReservation(t *testing.T) {
	relay := relayTestNode(t, Options{Relay: true})
	relayAddress := relay.ListenAddresses()[0]
	entry := relayTestNode(t, Options{
		BootstrapPeer: relayAddress, RelayDiagnostic: true, ForceRelay: relayAddress,
		RelayOnlyPeer: relay.PeerID(), DisableHolePunching: true,
	})
	if err := waitFor(10*time.Second, func() bool { return entry.Snapshot().Relay.ForcedAddress != "" }); err != nil {
		t.Fatalf("inviting peer did not acquire a relay reservation: %v; relay=%+v", err, entry.Snapshot().Relay)
	}
	joining := coldJoinTestNode(t, coldJoinKey(t), Options{
		EntryPoints:         []string{entry.Snapshot().Relay.ForcedAddress},
		RelayOnlyPeer:       relay.PeerID(),
		DisableHolePunching: true,
	})
	if err := waitFor(15*time.Second, func() bool {
		return joining.Connected(entry.host.ID()) && joining.connectionCounts(entry.host.ID()).relayed > 0
	}); err != nil {
		t.Fatalf("new participant did not Cold Join through the supplied circuit address: %v; peers=%+v", err, joining.RegistryPeers())
	}
	if joining.Snapshot().Relay.ForcedAddress != "" {
		t.Fatal("joining peer unexpectedly required its own relay reservation")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	state, err := joining.ControlState(ctx, entry.host.ID())
	if err != nil || state.PeerID != entry.PeerID() {
		t.Fatalf("Control Protocol over cold-join relay circuit: peer=%q err=%v", state.PeerID, err)
	}
	if _, err := joining.Ping(ctx, entry.host.ID()); err != nil {
		t.Fatalf("Ping over cold-join relay circuit: %v", err)
	}
}
