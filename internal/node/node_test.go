package node

import (
	"context"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	dht "github.com/libp2p/go-libp2p-kad-dht"
	"github.com/libp2p/go-libp2p/core/crypto"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/libp2p/go-libp2p/core/peerstore"
	"github.com/pornaul/pornaul/internal/control"
)

func TestStartListenAndClose(t *testing.T) {
	key, _, err := crypto.GenerateEd25519Key(nil)
	if err != nil {
		t.Fatal(err)
	}
	n, err := Start(key, []string{"/ip4/127.0.0.1/tcp/0"})
	if err != nil {
		t.Fatal(err)
	}
	if n.PeerID() == "" {
		t.Fatal("peer ID is empty")
	}
	if state := n.control.LocalState(); state.Version != "0.5.15" {
		t.Fatalf("default Core version = %q, want 0.5.15", state.Version)
	}
	addresses := n.ListenAddresses()
	if len(addresses) != 1 {
		t.Fatalf("got %d listen addresses, want 1", len(addresses))
	}
	if snapshot := n.Snapshot(); snapshot.PortMapping.Mode != "disabled" || snapshot.PortMapping.GatewayStatus != "disabled" {
		t.Fatalf("core API enabled port mapping without an explicit mode: %+v", snapshot.PortMapping)
	}
	if err := n.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestAutomaticTCPPortsDoNotConflict(t *testing.T) {
	keyA, _, _ := crypto.GenerateEd25519Key(nil)
	keyB, _, _ := crypto.GenerateEd25519Key(nil)
	a, err := Start(keyA, []string{"/ip4/127.0.0.1/tcp/0"})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	b, err := Start(keyB, []string{"/ip4/127.0.0.1/tcp/0"})
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	if a.PeerID() == b.PeerID() || a.ListenAddresses()[0] == b.ListenAddresses()[0] {
		t.Fatal("automatic ports or Peer IDs conflict")
	}
	if strings.Contains(a.ListenAddresses()[0], "/tcp/0/") || strings.Contains(b.ListenAddresses()[0], "/tcp/0/") {
		t.Fatal("actual assigned port was not displayed")
	}
}

func TestThreeNodesDiscoverPingAndRemainConnectedWithoutBootstrap(t *testing.T) {
	bootstrapKey, _, err := crypto.GenerateEd25519Key(nil)
	if err != nil {
		t.Fatal(err)
	}
	bootstrap, err := StartWithOptions(context.Background(), bootstrapKey, Options{
		ListenAddresses: []string{"/ip4/127.0.0.1/tcp/0"},
		Bootstrap:       true,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer bootstrap.Close()
	bootstrapAddress := bootstrap.ListenAddresses()[0]

	startParticipant := func() *Node {
		t.Helper()
		key, _, err := crypto.GenerateEd25519Key(nil)
		if err != nil {
			t.Fatal(err)
		}
		n, err := StartWithOptions(context.Background(), key, Options{
			ListenAddresses: []string{"/ip4/127.0.0.1/tcp/0"},
			BootstrapPeer:   bootstrapAddress,
		})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = n.Close() })
		return n
	}
	participantA := startParticipant()
	participantB := startParticipant()
	bootstrapID, err := peer.Decode(bootstrap.PeerID())
	if err != nil {
		t.Fatal(err)
	}
	state, err := participantA.ControlState(context.Background(), bootstrapID)
	if err != nil {
		t.Fatalf("control exchange: %v", err)
	}
	if state.PeerID != bootstrap.PeerID() || len(state.Roles) != 2 || len(state.ListenAddresses) == 0 {
		t.Fatalf("unexpected bootstrap control state: %#v", state)
	}

	peerB, err := peer.Decode(participantB.PeerID())
	if err != nil {
		t.Fatal(err)
	}
	if err := waitFor(45*time.Second, func() bool { return participantA.Connected(peerB) }); err != nil {
		t.Fatalf("participants did not discover and connect to each other: %v (A=%s B=%s)", err, participantA.PeerID(), participantB.PeerID())
	}
	if err := waitFor(10*time.Second, func() bool {
		state, ok := participantA.CachedControlState(peerB)
		return ok && state.PeerID == participantB.PeerID()
	}); err != nil {
		t.Fatalf("initial control exchange did not cache participant state: %v", err)
	}
	if err := waitForDiscoveryAndPing(participantA, peerB, 30*time.Second); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	rtt, err := participantA.Ping(ctx, peerB)
	cancel()
	if err != nil {
		t.Fatalf("libp2p ping between participants failed: %v", err)
	}
	if rtt <= 0 {
		t.Fatalf("ping RTT must be positive, got %s", rtt)
	}

	if err := bootstrap.Close(); err != nil {
		t.Fatalf("stop bootstrap node: %v", err)
	}
	if !participantA.Connected(peerB) {
		t.Fatal("direct participant connection was lost when bootstrap stopped")
	}
	ctx, cancel = context.WithTimeout(context.Background(), 5*time.Second)
	_, err = participantA.Ping(ctx, peerB)
	cancel()
	if err != nil {
		t.Fatalf("ping failed after bootstrap stopped: %v", err)
	}
}

func TestControlRemoteStateLifecyclePreservesRegistryAcrossDisconnect(t *testing.T) {
	remoteKey, _, err := crypto.GenerateEd25519Key(nil)
	if err != nil {
		t.Fatal(err)
	}
	remote, err := Start(remoteKey, []string{"/ip4/127.0.0.1/tcp/0"})
	if err != nil {
		t.Fatal(err)
	}
	localKey, _, err := crypto.GenerateEd25519Key(nil)
	if err != nil {
		t.Fatal(err)
	}
	local, err := Start(localKey, []string{"/ip4/127.0.0.1/tcp/0"})
	if err != nil {
		_ = remote.Close()
		t.Fatal(err)
	}
	defer local.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	remoteID := remote.host.ID()
	if err := local.host.Connect(ctx, peer.AddrInfo{ID: remoteID, Addrs: remote.host.Addrs()}); err != nil {
		_ = remote.Close()
		t.Fatalf("initial authenticated connection: %v", err)
	}
	if err := waitFor(8*time.Second, func() bool {
		_, ok := local.CachedControlState(remoteID)
		return ok && local.Snapshot().ControlRemoteStateCache.Current == 1
	}); err != nil {
		_ = remote.Close()
		t.Fatalf("live Control State was not cached: %v; stats=%+v", err, local.Snapshot().ControlRemoteStateCache)
	}
	if err := waitFor(3*time.Second, func() bool {
		local.recoveryMu.Lock()
		defer local.recoveryMu.Unlock()
		return local.retries[remoteID].lastSuccessfulStrategy != ""
	}); err != nil {
		_ = remote.Close()
		t.Fatalf("successful Recovery metadata was not recorded before disconnect: %v", err)
	}
	initial, ok := local.CachedControlState(remoteID)
	if !ok {
		t.Fatal("initial Control State disappeared before disconnect")
	}

	if err := remote.Close(); err != nil {
		t.Fatalf("close remote Core: %v", err)
	}
	if err := waitFor(5*time.Second, func() bool {
		_, cached := local.CachedControlState(remoteID)
		return !local.Connected(remoteID) && !cached
	}); err != nil {
		t.Fatalf("last disconnect did not clear live Control State: %v", err)
	}
	record, found := local.registry.peerRecord(remoteID.String())
	if !found || record.Confidence != "direct" || record.Revision != initial.Revision || record.Incarnation != initial.Incarnation {
		t.Fatalf("disconnect changed or removed persistent Registry high-water: found=%t record=%+v initial=%+v", found, record, initial)
	}
	if stats := local.Snapshot().ControlRemoteStateCache; stats.Current != 0 || stats.DisconnectCleared == 0 {
		t.Fatalf("Snapshot did not report an empty live Control cache after disconnect: %+v", stats)
	}
	local.recoveryMu.Lock()
	recoveryAfterDisconnect := local.retries[remoteID]
	local.recoveryMu.Unlock()
	if recoveryAfterDisconnect.lastSuccessfulStrategy == "" {
		t.Fatal("Control cache cleanup removed successful Recovery metadata")
	}

	restarted, err := Start(remoteKey, []string{"/ip4/127.0.0.1/tcp/0"})
	if err != nil {
		t.Fatalf("restart remote with same identity: %v", err)
	}
	defer restarted.Close()
	local.host.Peerstore().AddAddrs(remoteID, restarted.host.Addrs(), peerstore.PermanentAddrTTL)
	if err := local.Connect(ctx, remoteID); err != nil {
		t.Fatalf("reconnect same identity: %v", err)
	}
	if err := waitFor(8*time.Second, func() bool {
		state, cached := local.CachedControlState(remoteID)
		return cached && state.PeerID == remoteID.String() && local.Connected(remoteID)
	}); err != nil {
		t.Fatalf("Control State did not return after reconnect: %v; stats=%+v", err, local.Snapshot().ControlRemoteStateCache)
	}
	if local.PeerID() == remoteID.String() {
		t.Fatal("local and remote Peer IDs unexpectedly match")
	}
}

func TestOrdinaryPeerCanBeEntryPoint(t *testing.T) {
	key, _, err := crypto.GenerateEd25519Key(nil)
	if err != nil {
		t.Fatal(err)
	}
	entry, err := Start(key, []string{"/ip4/127.0.0.1/tcp/0"})
	if err != nil {
		t.Fatal(err)
	}
	defer entry.Close()
	if entry.dht.Mode() != dht.ModeAutoServer || !entry.Snapshot().DHTServing {
		t.Fatal("ordinary reachable peer cannot serve DHT requests")
	}
	startJoiningPeer := func(bootstrapRole bool) *Node {
		t.Helper()
		key, _, err := crypto.GenerateEd25519Key(nil)
		if err != nil {
			t.Fatal(err)
		}
		n, err := StartWithOptions(context.Background(), key, Options{
			ListenAddresses: []string{"/ip4/127.0.0.1/tcp/0"},
			Bootstrap:       bootstrapRole,
			BootstrapPeer:   entry.ListenAddresses()[0],
		})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = n.Close() })
		return n
	}
	a, b := startJoiningPeer(false), startJoiningPeer(true)
	if !reflect.DeepEqual(b.ActiveRoles(), []string{"peer", "bootstrap"}) {
		t.Fatal("joining through an entry peer lost the Bootstrap role")
	}
	if err := waitFor(45*time.Second, func() bool { return a.Connected(b.host.ID()) }); err != nil {
		t.Fatalf("peers did not discover each other through an ordinary entry point: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	state, err := a.ControlState(ctx, entry.host.ID())
	if err != nil || !reflect.DeepEqual(state.Roles, []string{"peer"}) {
		t.Fatalf("ordinary entry point control state: %#v, %v", state, err)
	}
	if _, err := a.Ping(ctx, b.host.ID()); err != nil {
		t.Fatalf("direct peer ping: %v", err)
	}
}

func TestUnavailableBootstrapDoesNotPreventStartup(t *testing.T) {
	key, _, err := crypto.GenerateEd25519Key(nil)
	if err != nil {
		t.Fatal(err)
	}
	// The listener is valid but no process is expected to own this port.
	fakeKey, _, err := crypto.GenerateEd25519Key(nil)
	if err != nil {
		t.Fatal(err)
	}
	unavailableID, err := peer.IDFromPrivateKey(fakeKey)
	if err != nil {
		t.Fatal(err)
	}
	bootstrapAddress := fmt.Sprintf("/ip4/127.0.0.1/tcp/1/p2p/%s", unavailableID)
	n, err := StartWithOptions(context.Background(), key, Options{
		ListenAddresses: []string{"/ip4/127.0.0.1/tcp/0"},
		BootstrapPeer:   bootstrapAddress,
	})
	if err != nil {
		t.Fatalf("node should start while bootstrap is unavailable: %v", err)
	}
	defer n.Close()
	select {
	case event := <-n.Events():
		if event.Kind != "bootstrap-connect-failed" {
			t.Fatalf("event kind = %q, want bootstrap-connect-failed", event.Kind)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("expected an unavailable bootstrap event")
	}
}

func TestConnectUsesKnownPeerAddresses(t *testing.T) {
	newNode := func() *Node {
		t.Helper()
		key, _, err := crypto.GenerateEd25519Key(nil)
		if err != nil {
			t.Fatal(err)
		}
		n, err := Start(key, []string{"/ip4/127.0.0.1/tcp/0"})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = n.Close() })
		return n
	}
	local, remote := newNode(), newNode()
	if err := local.Connect(context.Background(), remote.host.ID()); err == nil {
		t.Fatal("connect should fail when no remote address is known")
	}
	local.host.Peerstore().AddAddrs(remote.host.ID(), remote.host.Addrs(), peerstore.PermanentAddrTTL)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := local.Connect(ctx, remote.host.ID()); err != nil {
		t.Fatalf("connect using peerstore addresses: %v", err)
	}
	if !local.Connected(remote.host.ID()) {
		t.Fatal("Connect returned without an active peer connection")
	}
	indirect := newNode()
	if !indirect.registry.observeHint(control.PeerHint{PeerID: remote.PeerID(), Addresses: remote.ListenAddresses()}, "gossip", time.Now()) {
		t.Fatal("indirect address was not recorded")
	}
	indirectCtx, stopIndirect := context.WithTimeout(context.Background(), 5*time.Second)
	defer stopIndirect()
	if err := indirect.Connect(indirectCtx, remote.host.ID()); err != nil {
		t.Fatalf("manual connect using registry address: %v", err)
	}
	if !indirect.Connected(remote.host.ID()) {
		t.Fatal("manual registry connection is not active")
	}
}

func waitFor(timeout time.Duration, condition func() bool) error {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if condition() {
			return nil
		}
		time.Sleep(250 * time.Millisecond)
	}
	return fmt.Errorf("condition not met within %s", timeout)
}

func waitForDiscoveryAndPing(n *Node, id peer.ID, timeout time.Duration) error {
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	var observed []string
	discovered, pinged := false, false
	for {
		select {
		case event := <-n.Events():
			observed = append(observed, event.Kind+":"+event.PeerID.String())
			if event.PeerID == id && event.Kind == "peer-discovered" {
				discovered = true
			}
			if event.PeerID == id && event.Kind == "ping-succeeded" {
				pinged = true
			}
			if event.Kind == "ping-failed" && event.PeerID == id {
				return fmt.Errorf("automatic ping failed for %s: %w", id, event.Err)
			}
			if discovered && pinged {
				return nil
			}
		case <-timer.C:
			return fmt.Errorf("discovery/ping events missing for %s (discovered=%t pinged=%t); events: %v", id, discovered, pinged, observed)
		}
	}
}

func TestStartRejectsInvalidAddress(t *testing.T) {
	key, _, err := crypto.GenerateEd25519Key(nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Start(key, []string{"not-a-multiaddress"}); err == nil {
		t.Fatal("expected invalid multiaddress to fail")
	}
}
