package node

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/libp2p/go-libp2p/core/crypto"
	"github.com/libp2p/go-libp2p/core/peer"
	ma "github.com/multiformats/go-multiaddr"
	"github.com/pornaul/pornaul/internal/networkclock"
)

func discoveryMetadataTestIDs(t *testing.T, count int) []peer.ID {
	t.Helper()
	ids := make([]peer.ID, 0, count)
	for len(ids) < count {
		key, _, err := crypto.GenerateEd25519Key(nil)
		if err != nil {
			t.Fatal(err)
		}
		id, err := peer.IDFromPrivateKey(key)
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i].String() < ids[j].String() })
	return ids
}

func discoveryTestAddress(t *testing.T, index int) ma.Multiaddr {
	t.Helper()
	address, err := ma.NewMultiaddr(fmt.Sprintf("/ip4/8.8.4.%d/tcp/%d", index%250+1, 4000+index%2000))
	if err != nil {
		t.Fatal(err)
	}
	return address
}

func TestDiscoveryMetadataCapacityEvictsDeterministicallyWithoutTouchingRegistry(t *testing.T) {
	ids := discoveryMetadataTestIDs(t, discoveryMetadataCapacity+1)
	local := discoveryMetadataTestIDs(t, 1)[0]
	registry := newRegistry(local.String())
	protectedAddress := "/ip4/8.8.8.8/tcp/4001"
	if !registry.addConfiguredEntry(ids[0].String(), []string{protectedAddress}, time.Now()) {
		t.Fatal("failed to create configured registry entry")
	}
	n := &Node{discovered: make(map[peer.ID]discoveredPeerMetadata), registry: registry}
	for index, id := range ids {
		n.noteDiscoveryMetadata(id, []ma.Multiaddr{discoveryTestAddress(t, index)})
	}
	entries, snapshot := n.discoveryMetadataSnapshot()
	if len(entries) != discoveryMetadataCapacity || snapshot.TemporaryPeers != discoveryMetadataCapacity {
		t.Fatalf("temporary metadata exceeded capacity: entries=%d snapshot=%+v", len(entries), snapshot)
	}
	if entries[0].id == ids[0] {
		t.Fatalf("equal-age eviction was not deterministic; lexicographically oldest peer %s remains", ids[0])
	}
	if snapshot.Admitted != discoveryMetadataCapacity+1 || snapshot.Evicted != 1 || snapshot.Expired != 0 {
		t.Fatalf("unexpected capacity counters: %+v", snapshot)
	}
	if record, ok := registry.peerRecord(ids[0].String()); !ok || len(record.Addresses) != 1 || record.Addresses[0] != protectedAddress {
		t.Fatalf("temporary metadata eviction altered configured registry data: record=%+v exists=%t", record, ok)
	}
}

func TestDiscoveryMetadataExpiryUsesMonotonicTimeAcrossWallClockJumps(t *testing.T) {
	base := time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)
	source := networkclock.NewManualSource(base)
	n := &Node{clock: networkclock.NewMonitor(source)}
	id := discoveryMetadataTestIDs(t, 1)[0]
	n.noteDiscoveryMetadata(id, []ma.Multiaddr{discoveryTestAddress(t, 1)})
	source.JumpWall(48 * time.Hour)
	if _, snapshot := n.discoveryMetadataSnapshot(); snapshot.TemporaryPeers != 1 {
		t.Fatalf("forward wall-clock jump expired monotonic metadata: %+v", snapshot)
	}
	source.JumpWall(-96 * time.Hour)
	if _, snapshot := n.discoveryMetadataSnapshot(); snapshot.TemporaryPeers != 1 {
		t.Fatalf("backward wall-clock jump extended or removed metadata: %+v", snapshot)
	}
	source.Advance(discoveryMetadataTTL - time.Nanosecond)
	if _, snapshot := n.discoveryMetadataSnapshot(); snapshot.TemporaryPeers != 1 {
		t.Fatalf("metadata expired before the monotonic retention boundary: %+v", snapshot)
	}
	source.Advance(time.Nanosecond)
	if _, snapshot := n.discoveryMetadataSnapshot(); snapshot.TemporaryPeers != 0 || snapshot.Expired != 1 {
		t.Fatalf("metadata did not expire at its monotonic retention boundary: %+v", snapshot)
	}
}

func TestDiscoveryMetadataBoundsAddressesAndDiagnostics(t *testing.T) {
	id := discoveryMetadataTestIDs(t, 1)[0]
	n := &Node{}
	addresses := make([]ma.Multiaddr, 0, discoveryMetadataAddressesPerPeer+2)
	for i := 0; i < discoveryMetadataAddressesPerPeer+2; i++ {
		addresses = append(addresses, discoveryTestAddress(t, i))
	}
	invalid := ma.StringCast("/ip4/127.0.0.1/udp/9000")
	addresses = append(addresses, invalid)
	metadata, _, _ := n.noteDiscoveryMetadata(id, addresses)
	if len(metadata.addresses) != discoveryMetadataAddressesPerPeer {
		t.Fatalf("stored %d addresses for one peer, want %d", len(metadata.addresses), discoveryMetadataAddressesPerPeer)
	}
	for i := 1; i < len(metadata.addresses); i++ {
		if metadata.addresses[i-1].String() > metadata.addresses[i].String() {
			t.Fatal("stored address order is not deterministic")
		}
	}
	_, snapshot := n.discoveryMetadataSnapshot()
	if snapshot.Rejected != 3 { // two over the per-peer cap and the unsupported UDP address.
		t.Fatalf("rejected address count = %d, want 3", snapshot.Rejected)
	}
	raw, err := json.Marshal(snapshot)
	if err != nil {
		t.Fatal(err)
	}
	if len(raw) > 512 {
		t.Fatalf("aggregate diagnostics unexpectedly large: %d bytes", len(raw))
	}
}

func TestDHTDiscoveryIsTemporaryAndFeedsRecoveryAndManualConnect(t *testing.T) {
	key, _, err := crypto.GenerateEd25519Key(nil)
	if err != nil {
		t.Fatal(err)
	}
	clockSource := networkclock.NewManualSource(time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC))
	local, err := StartWithOptions(context.Background(), key, Options{ListenAddresses: []string{"/ip4/127.0.0.1/tcp/0"}, RelayDiagnostic: true, ClockSource: clockSource})
	if err != nil {
		t.Fatal(err)
	}
	defer local.Close()
	remoteID := discoveryMetadataTestIDs(t, 1)[0]
	address := ma.StringCast("/ip4/127.0.0.1/tcp/1")
	local.noteDiscovered(peer.AddrInfo{ID: remoteID, Addrs: []ma.Multiaddr{address}})
	if _, exists := local.registry.peerRecord(remoteID.String()); exists {
		t.Fatal("DHT-only discovery was persisted in the local peer registry")
	}
	if got := local.host.Peerstore().Addrs(remoteID); len(got) == 0 {
		t.Fatal("fresh DHT address was not installed as a temporary Peerstore hint")
	}
	candidates := local.recoveryCandidates(time.Now())
	found := false
	for _, candidate := range candidates {
		if candidate.id == remoteID {
			found = true
			if candidate.source != "dht" || candidate.confidence != "indirect" || len(candidate.info.Addrs) != 1 {
				t.Fatalf("DHT candidate was misclassified: %+v", candidate)
			}
		}
	}
	if !found {
		t.Fatal("fresh, policy-approved DHT candidate was not offered to Recovery")
	}
	if details := addDiscoveryAddressHints(nil, []ma.Multiaddr{address}); len(details) != 1 || details[0].Status != "candidate · unverified" || details[0].Source != "DHT Discovery" {
		t.Fatalf("Snapshot discovery candidate provenance was not preserved: %+v", details)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := local.Connect(ctx, remoteID); err == nil || strings.Contains(err.Error(), "no usable policy-approved addresses") {
		t.Fatalf("manual Connect was blocked before dialing its fresh DHT hint: %v", err)
	}
	snapshot := local.Snapshot()
	if snapshot.DiscoveryMetadata.TemporaryPeers != 1 {
		t.Fatalf("Snapshot did not report bounded discovery metadata: %+v", snapshot.DiscoveryMetadata)
	}
	if _, exists := local.registry.peerRecord(remoteID.String()); exists {
		t.Fatal("manual dial failure persisted a DHT-only peer")
	}
	clockSource.Advance(discoveryMetadataTTL)
	for _, candidate := range local.recoveryCandidates(time.Now()) {
		if candidate.id == remoteID {
			t.Fatal("expired temporary DHT metadata remained eligible for Recovery")
		}
	}
}

func TestDiscoveryMetadataConcurrentSnapshotAndShutdown(t *testing.T) {
	key, _, err := crypto.GenerateEd25519Key(nil)
	if err != nil {
		t.Fatal(err)
	}
	n, err := StartWithOptions(context.Background(), key, Options{ListenAddresses: []string{"/ip4/127.0.0.1/tcp/0"}})
	if err != nil {
		t.Fatal(err)
	}
	ids := discoveryMetadataTestIDs(t, 128)
	address := discoveryTestAddress(t, 4)
	start := time.Now()
	var workers sync.WaitGroup
	for writer := 0; writer < 4; writer++ {
		workers.Add(1)
		go func(offset int) {
			defer workers.Done()
			for index := offset; index < len(ids); index += 4 {
				n.noteDiscoveryMetadata(ids[index], []ma.Multiaddr{address})
			}
		}(writer)
	}
	workers.Add(1)
	go func() {
		defer workers.Done()
		for i := 0; i < 12; i++ {
			_ = n.Snapshot()
		}
	}()
	workers.Wait()
	below := n.Snapshot()
	belowJSON, err := json.Marshal(below)
	if err != nil {
		t.Fatal(err)
	}
	belowDuration := time.Since(start)
	moreIDs := discoveryMetadataTestIDs(t, discoveryMetadataCapacity)
	for i, id := range moreIDs {
		n.noteDiscoveryMetadata(id, []ma.Multiaddr{discoveryTestAddress(t, i)})
	}
	start = time.Now()
	above := n.Snapshot()
	aboveJSON, err := json.Marshal(above)
	if err != nil {
		t.Fatal(err)
	}
	aboveDuration := time.Since(start)
	if above.DiscoveryMetadata.TemporaryPeers != discoveryMetadataCapacity || above.DiscoveryMetadata.Evicted == 0 {
		t.Fatalf("Snapshot did not reflect bounded saturation: %+v", above.DiscoveryMetadata)
	}
	t.Logf("synthetic snapshot: below cap peers=%d bytes=%d duration=%s; saturated peers=%d bytes=%d duration=%s", below.DiscoveryMetadata.TemporaryPeers, len(belowJSON), belowDuration, above.DiscoveryMetadata.TemporaryPeers, len(aboveJSON), aboveDuration)
	if len(above.KnownPeers) > discoveryMetadataCapacity+len(n.host.Network().Peers())+1 {
		t.Fatalf("Snapshot peer list grew beyond bounded metadata plus live/configured peers: %d", len(above.KnownPeers))
	}
	if err := n.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-n.ctx.Done():
	default:
		t.Fatal("node context remained active after Close")
	}
}

func TestLivePeerActivityMapsRetainUntilLastConnectionAndThenClear(t *testing.T) {
	keyA, _, err := crypto.GenerateEd25519Key(nil)
	if err != nil {
		t.Fatal(err)
	}
	keyB, _, err := crypto.GenerateEd25519Key(nil)
	if err != nil {
		t.Fatal(err)
	}
	a, err := StartWithOptions(context.Background(), keyA, Options{ListenAddresses: []string{"/ip4/127.0.0.1/tcp/0"}})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	b, err := StartWithOptions(context.Background(), keyB, Options{ListenAddresses: []string{"/ip4/127.0.0.1/tcp/0"}})
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := a.host.Connect(ctx, peer.AddrInfo{ID: b.host.ID(), Addrs: b.host.Addrs()}); err != nil {
		t.Fatalf("connect test peers: %v", err)
	}
	if _, err := a.Ping(ctx, b.host.ID()); err != nil {
		t.Fatalf("ping test peer: %v", err)
	}
	if err := waitFor(2*time.Second, func() bool {
		a.stateMu.RLock()
		defer a.stateMu.RUnlock()
		return !a.lastActivity[b.host.ID()].IsZero() && a.latencies[b.host.ID()] > 0
	}); err != nil {
		t.Fatalf("live peer activity was not recorded: %v", err)
	}
	connections := a.host.Network().ConnsToPeer(b.host.ID())
	if len(connections) == 0 {
		t.Fatal("test peers have no active connection")
	}
	a.connectionChanged("connection-removed", b.host.ID(), connections[0])
	a.stateMu.RLock()
	retained := !a.lastActivity[b.host.ID()].IsZero() && a.latencies[b.host.ID()] > 0
	a.stateMu.RUnlock()
	if !retained || !a.Connected(b.host.ID()) {
		t.Fatal("activity was cleared while a connection to the peer remained")
	}
	a.recoveryMu.Lock()
	a.retries[b.host.ID()] = retryState{next: time.Now().Add(time.Hour)}
	a.recoveryMu.Unlock()
	b.recoveryMu.Lock()
	b.retries[a.host.ID()] = retryState{next: time.Now().Add(time.Hour)}
	b.recoveryMu.Unlock()
	// Stop both nodes' cancellable workers so their normal Recovery loops do
	// not intentionally establish a replacement while this lifecycle is tested.
	a.cancel()
	b.cancel()
	if err := b.Close(); err != nil {
		t.Fatalf("close remote peer: %v", err)
	}
	if err := a.host.Network().ClosePeer(b.host.ID()); err != nil {
		t.Fatalf("close test peer connection: %v", err)
	}
	if err := waitFor(3*time.Second, func() bool {
		a.stateMu.RLock()
		_, activity := a.lastActivity[b.host.ID()]
		_, latency := a.latencies[b.host.ID()]
		a.stateMu.RUnlock()
		return !activity && !latency && !a.Connected(b.host.ID())
	}); err != nil {
		a.stateMu.RLock()
		activity, latency := a.lastActivity[b.host.ID()], a.latencies[b.host.ID()]
		a.stateMu.RUnlock()
		t.Fatalf("live peer activity maps were not cleared after the last connection: %v (connected=%t last_activity=%s latency=%s)", err, a.Connected(b.host.ID()), activity, latency)
	}
}
