package node

import (
	"context"
	"fmt"
	"net"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/libp2p/go-libp2p/core/crypto"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/libp2p/go-libp2p/core/peerstore"
	"github.com/multiformats/go-multiaddr"
)

func TestRoutingAddressHintsAreBoundedUnverifiedAndPersistent(t *testing.T) {
	local, target, other := registryTestID(t), registryTestID(t), registryTestID(t)
	r := newRegistry(local)
	now := time.Now()
	address := "/ip4/8.8.8.8/tcp/4101/p2p/" + target
	if !r.observeRoutingAddressHints(target, []string{address}, "dht-peer-routing", now) {
		t.Fatal("new valid routing hint was not recorded")
	}
	if r.observeRoutingAddressHints(target, []string{address}, "dht-peer-routing", now.Add(time.Minute)) {
		t.Fatal("an identical observation refreshed or changed the stored hint")
	}
	record, ok := r.peerRecord(target)
	if !ok || record.Confidence != "indirect" || len(record.RoutingAddressHints) != 1 {
		t.Fatalf("routing hint overwrote or disappeared from peer state: %+v", record)
	}
	if record.RoutingAddressHints[0].Received != now || !record.RoutingAddressHints[0].Expires.Equal(now.Add(routingAddressHintTTL)) {
		t.Fatalf("identical lookup altered hint lifetime: %+v", record.RoutingAddressHints[0])
	}
	if r.observeRoutingAddressHints(target, []string{"/ip4/8.8.8.8/tcp/4101/p2p/" + other}, "dht-peer-routing", now) {
		t.Fatal("Peer ID-mismatched address was accepted")
	}
	if r.observeRoutingAddressHints(target, []string{"not-a-multiaddress"}, "dht-peer-routing", now) {
		t.Fatal("invalid address was accepted")
	}
	if r.observeRoutingAddressHints(target, []string{address}, "control", now) {
		t.Fatal("unrecognized routing source was accepted")
	}

	path := filepath.Join(t.TempDir(), "network-state.json")
	if err := r.save(path, now); err != nil {
		t.Fatal(err)
	}
	restored := newRegistry(local)
	if err := restored.load(path, now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	restoredRecord, ok := restored.peerRecord(target)
	if !ok || len(restoredRecord.RoutingAddressHints) != 1 || restoredRecord.Confidence != "historical" {
		t.Fatalf("persisted hint was not restored as historical metadata: %+v", restoredRecord)
	}
	if len(restored.peerSnapshot()[0].RoutingAddressHints) > maxRoutingAddressHints {
		t.Fatal("restored hint count exceeded configured bound")
	}

	// A duplicate address from another allowed DHT path remains one candidate.
	if restored.observeRoutingAddressHints(target, []string{address}, "dht-provider", now.Add(2*time.Minute)) {
		t.Fatal("same address from a second DHT path duplicated or renewed the hint")
	}
	peerstoreTarget := registryTestID(t)
	peerstoreAddress := "/ip4/8.8.4.4/tcp/4102"
	if !restored.observeRoutingAddressHints(peerstoreTarget, []string{peerstoreAddress}, "libp2p-peerstore", now) {
		t.Fatal("new Peerstore-only candidate was not recorded")
	}
	peerstoreRecord, ok := restored.peerRecord(peerstoreTarget)
	if !ok || len(peerstoreRecord.RoutingAddressHints) != 1 || !peerstoreRecord.RoutingAddressHints[0].Expires.Equal(now.Add(peerstoreAddressHintTTL)) {
		t.Fatalf("Peerstore-only candidate did not receive its shorter bound: %+v", peerstoreRecord)
	}
}

func TestAdvancedInviteRegistryHintsPreserveSignedFreshnessAndRejectReplayRefresh(t *testing.T) {
	local, target := registryTestID(t), registryTestID(t)
	r := newRegistry(local)
	now := time.Now().UTC().Truncate(time.Millisecond)
	address := "/ip4/8.8.8.8/udp/4102/quic-v1/p2p/" + target
	hint := PeerAddressHint{Address: address, Source: "invite-v2/identify", Transport: "quic-v1", Family: "ipv4", Claim: "observed-unverified", NetworkEpoch: 9, SocketGeneration: 3, Received: now.Add(-time.Minute), Expires: now.Add(4 * time.Minute)}
	if !r.observeAdvancedInviteHints(target, []PeerAddressHint{hint}, now) {
		t.Fatal("fresh signed candidate was not retained")
	}
	record, ok := r.peerRecord(target)
	if !ok || len(record.RoutingAddressHints) != 1 || record.Confidence != "indirect" {
		t.Fatalf("advanced invite hint record = %+v", record)
	}
	if record.RoutingAddressHints[0] != hint {
		t.Fatalf("signed observation times changed: got %+v want %+v", record.RoutingAddressHints[0], hint)
	}
	if r.observeAdvancedInviteHints(target, []PeerAddressHint{hint}, now.Add(time.Minute)) {
		t.Fatal("reimported invitation refreshed its original observation time")
	}
	stored, _ := r.peerRecord(target)
	if stored.RoutingAddressHints[0] != hint {
		t.Fatalf("replay altered candidate lifetime: %+v", stored.RoutingAddressHints[0])
	}
	path := filepath.Join(t.TempDir(), "invite-registry.json")
	if err := r.save(path, now); err != nil {
		t.Fatal(err)
	}
	restored := newRegistry(local)
	if err := restored.load(path, now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	restoredRecord, ok := restored.peerRecord(target)
	if !ok || len(restoredRecord.RoutingAddressHints) != 1 || restoredRecord.RoutingAddressHints[0] != hint {
		t.Fatalf("persisted invite provenance/freshness changed: %+v", restoredRecord)
	}
	bad := hint
	bad.Source = "invite-v2/unknown-source"
	if r.observeAdvancedInviteHints(registryTestID(t), []PeerAddressHint{bad}, now) {
		t.Fatal("unknown invite provenance was accepted")
	}
}

func TestExpiredRoutingHintIsNotRecoveryEligible(t *testing.T) {
	now := time.Now()
	record := PeerRecord{
		PeerID:        registryTestID(t),
		Confidence:    "historical",
		LastConnected: now.Add(-48 * time.Hour),
		RoutingAddressHints: []PeerAddressHint{{
			Address: "/ip4/8.8.8.8/tcp/4101", Source: "dht-peer-routing",
			Received: now.Add(-routingAddressHintTTL - time.Minute), Expires: now.Add(-time.Minute),
		}},
	}
	if historicalRecoveryEligible(record, now) {
		t.Fatal("expired DHT hint made an old historical peer recoverable")
	}
	if len(validRoutingAddressHints(record.RoutingAddressHints, record.PeerID, now)) != 0 {
		t.Fatal("expired hint survived registry validation")
	}
}

func TestRecoveryRefreshesChangedEndpointThroughDHTPeerRouting(t *testing.T) {
	keyA, _, err := crypto.GenerateEd25519Key(nil)
	if err != nil {
		t.Fatal(err)
	}
	keyB, _, err := crypto.GenerateEd25519Key(nil)
	if err != nil {
		t.Fatal(err)
	}
	keyC, _, err := crypto.GenerateEd25519Key(nil)
	if err != nil {
		t.Fatal(err)
	}
	c, err := StartWithOptions(context.Background(), keyC, Options{ListenAddresses: []string{"/ip4/127.0.0.1/tcp/0"}, Bootstrap: true, RelayDiagnostic: true})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	entry := c.ListenAddresses()[0]
	registryPath := filepath.Join(t.TempDir(), "a-network-state.json")
	startPeer := func(key crypto.PrivKey, bootstrap string, registry string) *Node {
		t.Helper()
		n, err := StartWithOptions(context.Background(), key, Options{ListenAddresses: []string{"/ip4/127.0.0.1/tcp/0"}, BootstrapPeer: bootstrap, RegistryPath: registry, RelayDiagnostic: true})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = n.Close() })
		return n
	}
	a := startPeer(keyA, entry, registryPath)
	b1 := startPeer(keyB, entry, "")
	bID := b1.host.ID()
	if err := waitFor(30*time.Second, func() bool { return a.Connected(bID) }); err != nil {
		t.Fatalf("A and original B did not establish their initial connection: %v", err)
	}
	if err := waitFor(15*time.Second, func() bool {
		return a.dht.RoutingTable().Size() > 0 && c.dht.RoutingTable().Size() > 0
	}); err != nil {
		t.Fatalf("local DHT routing tables did not become usable: %v (A=%d C=%d)", err, a.dht.RoutingTable().Size(), c.dht.RoutingTable().Size())
	}
	oldAddr, err := multiaddr.NewMultiaddr(b1.ListenAddresses()[0])
	if err != nil {
		t.Fatal(err)
	}
	oldInfo, err := peer.AddrInfoFromP2pAddr(oldAddr)
	if err != nil || len(oldInfo.Addrs) != 1 {
		t.Fatalf("parse old B endpoint: info=%+v err=%v", oldInfo, err)
	}
	oldPort, err := oldInfo.Addrs[0].ValueForProtocol(multiaddr.P_TCP)
	if err != nil {
		t.Fatalf("old B address has no TCP port: %v", err)
	}
	newListener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	newPort := newListener.Addr().(*net.TCPAddr).Port
	if err := newListener.Close(); err != nil {
		t.Fatal(err)
	}
	newEndpoint := fmt.Sprintf("/ip4/127.0.0.1/tcp/%d", newPort)
	// C's current peerstore entry models an address it learned earlier. It is
	// deliberately absent from Control State and the namespace provider cache.
	c.host.Peerstore().AddAddrs(bID, []multiaddr.Multiaddr{multiaddr.StringCast(newEndpoint)}, peerstore.TempAddrTTL)
	if err := b1.Close(); err != nil {
		t.Fatal(err)
	}
	if !a.Connected(c.host.ID()) {
		t.Fatal("A lost its only DHT entry peer before endpoint refresh")
	}
	// Model an endpoint last seen weeks ago while retaining B's Peer ID. The
	// ordinary address must now be non-dialable; Recovery should use the cold
	// historical identity to ask the reachable DHT for a fresh candidate.
	agedAt := time.Now().Add(-21 * 24 * time.Hour)
	a.registry.mu.Lock()
	staleRecord := a.registry.peers[bID.String()]
	staleRecord.Confidence = "historical"
	staleRecord.LastSeen = agedAt
	staleRecord.AddressesObservedAt = agedAt
	staleRecord.LastConnected = agedAt
	for i := range staleRecord.LastSuccessfulAddresses {
		staleRecord.LastSuccessfulAddresses[i].LastSuccessful = agedAt
	}
	a.registry.peers[bID.String()] = staleRecord
	a.registry.mu.Unlock()
	oldPortNum, err := net.LookupPort("tcp", oldPort)
	if err != nil {
		t.Fatal(err)
	}
	reservation, err := net.Listen("tcp4", fmt.Sprintf("127.0.0.1:%d", oldPortNum))
	if err != nil {
		t.Fatalf("reserve B's old local port: %v", err)
	}
	defer reservation.Close()
	if err := waitFor(12*time.Second, func() bool {
		record, ok := a.registry.peerRecord(bID.String())
		return ok && len(record.RoutingAddressHints) > 0
	}); err != nil {
		record, _ := a.registry.peerRecord(bID.String())
		t.Fatalf("Recovery did not find B's changed endpoint through C: %v; recovery=%+v; record=%+v; peerstore=%v; expected=%s", err, a.peerRecoverySnapshot(bID), record, a.host.Peerstore().Addrs(bID), newEndpoint)
	}
	if a.Connected(bID) {
		t.Fatal("Recovery claimed a live connection while the refreshed endpoint was still offline")
	}
	record, ok := a.registry.peerRecord(bID.String())
	if !ok || len(record.RoutingAddressHints) == 0 {
		t.Fatalf("A did not persist an unverified DHT address hint: %+v", record)
	}
	if !strings.Contains(record.RoutingAddressHints[0].Address, fmt.Sprintf("/tcp/%d", newPort)) {
		t.Fatalf("new DHT endpoint was not retained: %+v", record.RoutingAddressHints)
	}
	lookup := a.peerRecoverySnapshot(bID)
	if !strings.HasPrefix(lookup.AddressLookupStatus, "found ") || lookup.LastAddressLookup.IsZero() || lookup.NextAddressLookup.IsZero() {
		t.Fatalf("DHT lookup result or cooldown was not reported: %+v", lookup)
	}
	lookupCtx, lookupCancel := context.WithTimeout(context.Background(), operationTimeout)
	repeated, repeatedErr := a.refreshPeerAddressesFromDHT(lookupCtx, bID)
	lookupCancel()
	if repeated || repeatedErr != nil {
		t.Fatalf("per-peer cooldown did not suppress an immediate duplicate lookup: refreshed=%t err=%v", repeated, repeatedErr)
	}
	if after := a.peerRecoverySnapshot(bID); !after.LastAddressLookup.Equal(lookup.LastAddressLookup) || !after.NextAddressLookup.Equal(lookup.NextAddressLookup) {
		t.Fatalf("duplicate lookup changed the recorded cooldown: before=%+v after=%+v", lookup, after)
	}
	if record.Confidence == "direct" && record.Source != bID.String() {
		t.Fatalf("DHT refresh changed authenticated peer provenance: %+v", record)
	}
	b2, err := StartWithOptions(context.Background(), keyB, Options{ListenAddresses: []string{newEndpoint}, RelayDiagnostic: true})
	if err != nil {
		t.Fatalf("restart B with its changed endpoint: %v", err)
	}
	defer b2.Close()
	if b2.PeerID() != bID.String() {
		t.Fatal("restarted B did not preserve its Peer ID")
	}
	if err := waitFor(20*time.Second, func() bool { return a.Connected(bID) }); err != nil {
		t.Fatalf("existing Recovery did not dial the refreshed endpoint: %v; recovery=%+v", err, a.peerRecoverySnapshot(bID))
	}
	ctx, cancel := context.WithTimeout(context.Background(), operationTimeout)
	if _, err := a.Ping(ctx, bID); err != nil {
		cancel()
		t.Fatalf("Ping after endpoint refresh: %v", err)
	}
	cancel()
	if err := c.Close(); err != nil {
		t.Fatalf("stop the rendezvous helper after A-B connects: %v", err)
	}
	ctx, cancel = context.WithTimeout(context.Background(), operationTimeout)
	if _, err := a.Ping(ctx, bID); err != nil {
		cancel()
		t.Fatalf("A-B connection did not survive C stopping: %v", err)
	}
	cancel()
}

func TestWaitDiscoveryWakeAndCancellation(t *testing.T) {
	wake := make(chan struct{}, 1)
	wake <- struct{}{}
	called := false
	if !waitDiscovery(context.Background(), time.Hour, wake, func() { called = true }) || !called {
		t.Fatal("discovery wake did not run its scheduling callback")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if waitDiscovery(ctx, time.Hour, make(chan struct{}), nil) {
		t.Fatal("discovery wait ignored context cancellation")
	}
}

func TestDHTAddressRefreshWithoutFreshSourceDoesNotClaimRecovery(t *testing.T) {
	keyA, _, err := crypto.GenerateEd25519Key(nil)
	if err != nil {
		t.Fatal(err)
	}
	keyC, _, err := crypto.GenerateEd25519Key(nil)
	if err != nil {
		t.Fatal(err)
	}
	c, err := StartWithOptions(context.Background(), keyC, Options{ListenAddresses: []string{"/ip4/127.0.0.1/tcp/0"}, Bootstrap: true, RelayDiagnostic: true})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	a, err := StartWithOptions(context.Background(), keyA, Options{ListenAddresses: []string{"/ip4/127.0.0.1/tcp/0"}, BootstrapPeer: c.ListenAddresses()[0], RelayDiagnostic: true})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	if err := waitFor(10*time.Second, func() bool { return a.dht.RoutingTable().Size() > 0 }); err != nil {
		t.Fatal("A did not establish a DHT routing path through C")
	}
	keyOffline, _, err := crypto.GenerateEd25519Key(nil)
	if err != nil {
		t.Fatal(err)
	}
	offlineID, err := peer.IDFromPrivateKey(keyOffline)
	if err != nil {
		t.Fatal(err)
	}
	stale := "/ip4/127.0.0.1/tcp/1/p2p/" + offlineID.String()
	now := time.Now()
	a.registry.setManualEntry(offlineID.String(), []string{stale}, now.Add(-time.Hour))
	a.registry.markConnected(offlineID.String(), nil, now.Add(-time.Hour))
	staleAddr, err := multiaddr.NewMultiaddr(stale)
	if err != nil {
		t.Fatal(err)
	}
	a.host.Peerstore().AddAddrs(offlineID, []multiaddr.Multiaddr{staleAddr}, peerstore.TempAddrTTL)
	ctx, cancel := context.WithTimeout(context.Background(), operationTimeout)
	refreshed, lookupErr := a.refreshPeerAddressesFromDHT(ctx, offlineID)
	cancel()
	if refreshed || a.Connected(offlineID) {
		t.Fatalf("no-source DHT query produced a false recovery: refreshed=%t connected=%t err=%v", refreshed, a.Connected(offlineID), lookupErr)
	}
	if status := a.peerRecoverySnapshot(offlineID).AddressLookupStatus; !strings.Contains(status, "no new") && !strings.Contains(status, "lookup") {
		t.Fatalf("missing-source lookup reason is not visible: %q", status)
	}
}

func TestDistributedEntryPointRecoveryAfterOriginalBootstrapStops(t *testing.T) {
	keyA, _, err := crypto.GenerateEd25519Key(nil)
	if err != nil {
		t.Fatal(err)
	}
	keyB, _, err := crypto.GenerateEd25519Key(nil)
	if err != nil {
		t.Fatal(err)
	}
	keyC, _, err := crypto.GenerateEd25519Key(nil)
	if err != nil {
		t.Fatal(err)
	}
	idA, err := peer.IDFromPrivateKey(keyA)
	if err != nil {
		t.Fatal(err)
	}
	idB, err := peer.IDFromPrivateKey(keyB)
	if err != nil {
		t.Fatal(err)
	}
	c, err := StartWithOptions(context.Background(), keyC, Options{
		ListenAddresses: []string{"/ip4/127.0.0.1/tcp/0"}, Bootstrap: true, RelayDiagnostic: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	idC := c.host.ID()
	cAddress := c.ListenAddresses()[0]
	registryPath := filepath.Join(t.TempDir(), "a-network-state.json")
	startPeer := func(key crypto.PrivKey, blocked peer.ID, registry string) *Node {
		t.Helper()
		options := Options{
			ListenAddresses: []string{"/ip4/127.0.0.1/tcp/0"},
			BootstrapPeer:   cAddress, RegistryPath: registry, RelayDiagnostic: true,
		}
		if blocked != "" {
			options.BlockDirectPeer = blocked.String()
		}
		n, err := StartWithOptions(context.Background(), key, options)
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	a := startPeer(keyA, idB, registryPath)
	// Only A blocks B during the first session. This keeps A's registry hint
	// indirect while avoiding a direct path that could mask the restart case.
	b := startPeer(keyB, "", "")
	defer func() {
		_ = a.Close()
		_ = b.Close()
		_ = c.Close()
	}()
	if err := waitFor(20*time.Second, func() bool {
		record, ok := a.registry.peerRecord(idB.String())
		return ok && record.Confidence == "indirect" && record.Source == c.PeerID() && len(record.Addresses) > 0
	}); err != nil {
		t.Fatalf("A did not learn B as an alternative through C: %v; peers=%+v", err, a.RegistryPeers())
	}
	if a.Connected(idB) {
		t.Fatal("A established a direct connection through its diagnostic gate before restart")
	}
	if err := a.Close(); err != nil {
		t.Fatal(err)
	}
	if err := waitFor(5*time.Second, func() bool { return !b.Connected(idA) }); err != nil {
		t.Fatalf("B retained a connection after A stopped: %v; conns=%v", err, b.host.Network().ConnsToPeer(idA))
	}
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	// Reopen A with the same identity and saved registry. Its original
	// configured entry C is unavailable; B is the only live alternative and
	// does not need a Bootstrap role or an active C connection. B stayed online
	// at the same endpoint throughout A's restart.
	a = startPeer(keyA, "", registryPath)
	if a.PeerID() != idA.String() {
		t.Fatalf("Peer ID changed across restart: got %s want %s", a.PeerID(), idA)
	}
	if err := waitFor(20*time.Second, func() bool { return a.Connected(idB) }); err != nil {
		t.Fatalf("A did not recover through ordinary peer B after C stopped: %v; recovery=%+v; peer=%+v; Bconnected=%t; Blisten=%v; candidates=%+v", err, a.Snapshot().Recovery, a.peerRecoverySnapshot(idB), b.Connected(idA), b.ListenAddresses(), a.RegistryPeers())
	}
	if a.Connected(idC) {
		t.Fatal("A unexpectedly reported a connection to stopped original bootstrap C")
	}
	if err := waitFor(10*time.Second, func() bool {
		state, ok := a.CachedControlState(idB)
		return ok && state.PeerID == idB.String()
	}); err != nil {
		t.Fatalf("Control State did not synchronize over recovered entry point: %v", err)
	}
	if err := waitFor(10*time.Second, func() bool { return a.dhtRoutingReady() }); err != nil {
		t.Fatalf("DHT routing did not resume over recovered entry point: %v", err)
	}
	var pingErr error
	if err := waitFor(5*time.Second, func() bool {
		pingCtx, pingCancel := context.WithTimeout(context.Background(), time.Second)
		defer pingCancel()
		_, pingErr = a.Ping(pingCtx, idB)
		return pingErr == nil
	}); err != nil {
		t.Fatalf("recovered Control/Ping path did not become usable: wait=%v ping=%v A=%+v B=%+v", err, pingErr, a.Snapshot().KnownPeers, b.Snapshot().KnownPeers)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := a.Ping(ctx, idB); err != nil {
		t.Fatalf("Ping through recovered alternative entry point: %v", err)
	}
}

func TestLongTermRecoveryUsesBoundedHistoricalDirectEndpoint(t *testing.T) {
	keyA, _, err := crypto.GenerateEd25519Key(nil)
	if err != nil {
		t.Fatal(err)
	}
	keyB, _, err := crypto.GenerateEd25519Key(nil)
	if err != nil {
		t.Fatal(err)
	}
	registryPath := filepath.Join(t.TempDir(), "profile", "network-state.json")
	options := Options{ListenAddresses: []string{"/ip4/127.0.0.1/tcp/0"}, DisableHolePunching: true, RelayDiagnostic: true}
	b, err := StartWithOptions(context.Background(), keyB, options)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	aOptions := options
	aOptions.RegistryPath = registryPath
	a, err := StartWithOptions(context.Background(), keyA, aOptions)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if a != nil {
			_ = a.Close()
		}
	}()
	bID := b.host.ID()
	addrs := make([]multiaddr.Multiaddr, 0)
	for _, raw := range b.ListenAddresses() {
		address, parseErr := multiaddr.NewMultiaddr(raw)
		if parseErr != nil {
			t.Fatal(parseErr)
		}
		if info, parseErr := peer.AddrInfoFromP2pAddr(address); parseErr == nil {
			addrs = append(addrs, info.Addrs...)
		}
	}
	a.host.Peerstore().AddAddrs(bID, addrs, peerstore.PermanentAddrTTL)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	if err := a.Connect(ctx, bID); err != nil {
		cancel()
		t.Fatalf("initial direct connection: %v", err)
	}
	if err := waitFor(10*time.Second, func() bool {
		record, ok := a.registry.peerRecord(bID.String())
		return ok && record.Source == bID.String() && record.LastConnected.After(time.Time{}) && len(record.Addresses) > 0
	}); err != nil {
		cancel()
		t.Fatalf("authenticated peer state was not persisted: %v; peers=%+v", err, a.RegistryPeers())
	}
	cancel()
	savedRegistry := a.registry
	if err := a.Close(); err != nil {
		t.Fatal(err)
	}
	a = nil

	// Simulate a six-day interruption without waiting: this is inside the
	// existing seven-day address-hint lifetime but beyond the 24-hour successful
	// connection lifetime.
	now := time.Now()
	old := now.Add(-6 * 24 * time.Hour)
	record, ok := savedRegistry.peerRecord(bID.String())
	if !ok {
		t.Fatal("saved registry did not contain B")
	}
	record.LastSeen = old
	record.AddressesObservedAt = old
	record.LastConnected = old
	for i := range record.LastSuccessfulAddresses {
		record.LastSuccessfulAddresses[i].LastSuccessful = old
	}
	// Rewrite through the registry's bounded atomic writer to retain the normal
	// format, mode, and file-size checks while aging only test-owned timestamps.
	savedRegistry.mu.Lock()
	savedRegistry.peers[bID.String()] = record
	savedRegistry.mu.Unlock()
	if err := savedRegistry.save(registryPath, now); err != nil {
		t.Fatal(err)
	}

	a, err = StartWithOptions(context.Background(), keyA, aOptions)
	if err != nil {
		t.Fatal(err)
	}
	if a.PeerID() != keyPeerID(t, keyA) {
		t.Fatalf("identity changed during long-term restart: %s", a.PeerID())
	}
	if err := waitFor(20*time.Second, func() bool { return a.Connected(bID) }); err != nil {
		t.Fatalf("Recovery did not dial the usable historical endpoint: %v; status=%+v; peer=%+v", err, a.recoverySnapshot(), a.peerRecoverySnapshot(bID))
	}
	ctx, cancel = context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := a.Ping(ctx, bID); err != nil {
		t.Fatalf("Ping after long-term recovery: %v", err)
	}
}

func keyPeerID(t *testing.T, key crypto.PrivKey) string {
	t.Helper()
	id, err := peer.IDFromPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	return id.String()
}
