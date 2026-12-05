package node

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/libp2p/go-libp2p/core/crypto"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/pornaul/pornaul/internal/control"
)

func registryTestID(t *testing.T) string {
	t.Helper()
	key, _, err := crypto.GenerateEd25519Key(nil)
	if err != nil {
		t.Fatal(err)
	}
	id, err := peer.IDFromPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	return id.String()
}

func TestRegistryControlRevisionHighWaterIsIndependentOfLiveCache(t *testing.T) {
	localID, remoteID := registryTestID(t), registryTestID(t)
	r := newRegistry(localID)
	state := control.State{PeerID: remoteID, Version: "test", Roles: []string{"peer"}, Revision: 9, Incarnation: "old-process"}
	if !r.observeState(state, remoteID, time.Now()) {
		t.Fatal("initial authenticated State was not stored")
	}
	id, err := peer.Decode(remoteID)
	if err != nil {
		t.Fatal(err)
	}
	state.Revision = 8
	if r.acceptsControlStateRevision(id, state) {
		t.Fatal("Registry accepted an older same-incarnation revision after the live cache could be cleared")
	}
	state.Revision = 9
	if !r.acceptsControlStateRevision(id, state) {
		t.Fatal("Registry rejected the current revision")
	}
	state.Incarnation, state.Revision = "new-process", 1
	if !r.acceptsControlStateRevision(id, state) {
		t.Fatal("Registry rejected revision reset from a distinct process incarnation")
	}
	record, ok := r.peerRecord(remoteID)
	if !ok || record.Revision != 9 || record.Incarnation != "old-process" {
		t.Fatalf("read-only revision admission changed persistent Registry high-water: %+v", record)
	}
}

type fakeTransport struct {
	supported map[string]bool
	reachable map[string]bool
}

func (f fakeTransport) Supports(name string) bool          { return f.supported[name] }
func (f fakeTransport) CanReach(nextHop, name string) bool { return f.reachable[nextHop+"|"+name] }

func TestRegistryRoutesAlternativesAndSafety(t *testing.T) {
	local, a, b, destination := registryTestID(t), registryTestID(t), registryTestID(t), registryTestID(t)
	r := newRegistry(local)
	now := time.Now()
	r.setNeighbor(NeighborRecord{PeerID: a, Connections: map[string]int{tcpTransport: 1}, VerifiedTransports: []string{tcpTransport}})
	r.setNeighbor(NeighborRecord{PeerID: b, Connections: map[string]int{tcpTransport: 1}, VerifiedTransports: []string{tcpTransport}})
	makeAd := func(sender string, cost uint32, revision uint64) control.RouteAdvertisement {
		return control.RouteAdvertisement{Destination: destination, Advertiser: sender, Path: []string{sender, destination}, Hops: 1, Cost: cost, Plane: "control", Revision: revision, Expires: now.Add(time.Minute), State: "reachable"}
	}
	if err := r.acceptRoute(makeAd(a, 5, 1), a, tcpTransport, now); err != nil {
		t.Fatal(err)
	}
	if err := r.acceptRoute(makeAd(b, 2, 1), b, tcpTransport, now); err != nil {
		t.Fatal(err)
	}
	if len(r.routeSnapshot(now)) != 2 {
		t.Fatal("alternative routes were lost")
	}
	adapter := fakeTransport{supported: map[string]bool{tcpTransport: true}, reachable: map[string]bool{a + "|" + tcpTransport: true, b + "|" + tcpTransport: true}}
	if _, ok := r.selectRoute(destination, "control", adapter, now); ok {
		t.Fatal("selected transit without forwarding permission/service")
	}
	// Mock future forwarding services; the runtime does not enable these grants.
	r.setNeighbor(NeighborRecord{PeerID: a, Connections: map[string]int{tcpTransport: 1}, TransitControl: true})
	r.setNeighbor(NeighborRecord{PeerID: b, Connections: map[string]int{tcpTransport: 1}, TransitControl: true})
	viaA, viaB := makeAd(a, 5, 2), makeAd(b, 2, 2)
	viaA.TransitAllowed, viaB.TransitAllowed = true, true
	if err := r.acceptRoute(viaA, a, tcpTransport, now); err != nil {
		t.Fatal(err)
	}
	if err := r.acceptRoute(viaB, b, tcpTransport, now); err != nil {
		t.Fatal(err)
	}
	if route, ok := r.selectRoute(destination, "control", adapter, now); !ok || route.NextHop != b || route.Cost != 3 {
		t.Fatalf("wrong next hop: %#v, %t", route, ok)
	}
	r.removeNeighbor(b)
	if route, ok := r.selectRoute(destination, "control", adapter, now); !ok || route.NextHop != a {
		t.Fatalf("alternative next hop was not selected: %#v, %t", route, ok)
	}
	r.setNeighbor(NeighborRecord{PeerID: b, Connections: map[string]int{tcpTransport: 1}, TransitControl: true})
	// A direct destination is eligible; subsequent hops are never inferred from a transport match.
	direct := control.RouteAdvertisement{Destination: a, Advertiser: a, Path: []string{a}, Hops: 0, Cost: 1, Plane: "control", Revision: 1, Expires: now.Add(time.Minute), State: "reachable"}
	if err := r.acceptRoute(direct, a, tcpTransport, now); err != nil {
		t.Fatal(err)
	}
	if route, ok := r.selectRoute(a, "control", adapter, now); !ok || route.NextHop != a || route.LocalTransport != tcpTransport {
		t.Fatalf("direct route not selected: %#v, %t", route, ok)
	}
	r.setNeighbor(NeighborRecord{PeerID: a, Connections: map[string]int{tcpTransport: 1, "test-transport": 1}, TransitControl: true})
	if err := r.acceptRoute(direct, a, "test-transport", now); err != nil {
		t.Fatal(err)
	}
	testAdapter := fakeTransport{supported: map[string]bool{"test-transport": true}, reachable: map[string]bool{a + "|test-transport": true}}
	if route, ok := r.selectRoute(a, "control", testAdapter, now); !ok || route.LocalTransport != "test-transport" {
		t.Fatalf("compatible local transport not chosen: %#v, %t", route, ok)
	}
	if _, ok := r.selectRoute(a, "control", fakeTransport{}, now); ok {
		t.Fatal("selected unsupported transport")
	}
	if _, ok := r.selectRoute(a, "control", adapter, now.Add(2*time.Minute)); ok {
		t.Fatal("selected expired route")
	}
	loop := makeAd(a, 1, 2)
	loop.Path = []string{a, local, destination}
	loop.Hops = 2
	if err := r.acceptRoute(loop, a, tcpTransport, now); err == nil {
		t.Fatal("accepted cyclic route")
	}
	stale := makeAd(a, 3, 2)
	if err := r.acceptRoute(stale, a, tcpTransport, now); err == nil {
		t.Fatal("accepted replayed route")
	}
	r.removeNeighbor(a)
	if _, ok := r.selectRoute(a, "control", adapter, now); ok {
		t.Fatal("selected disconnected next hop")
	}
	withdraw := makeAd(b, 2, 3)
	withdraw.State = "withdrawn"
	if err := r.acceptRoute(withdraw, b, tcpTransport, now); err != nil {
		t.Fatal(err)
	}
	if len(r.routeSnapshot(now)) != 3 {
		t.Fatal("withdrawal did not remove route")
	}
}

func TestRegistryPersistenceAndRestartRevision(t *testing.T) {
	local, remote := registryTestID(t), registryTestID(t)
	r := newRegistry(local)
	now := time.Now()
	address := "/ip4/127.0.0.1/tcp/4001/p2p/" + remote
	state := control.State{PeerID: remote, Version: "0.3.3", Roles: []string{"peer"}, ListenAddresses: []string{address}, Revision: 9, Incarnation: "old"}
	if !r.observeState(state, remote, now) {
		t.Fatal("state not observed")
	}
	state.Revision = 1
	if r.observeState(state, remote, now) {
		t.Fatal("stale revision accepted")
	}
	state.Incarnation = "new"
	if !r.observeState(state, remote, now) {
		t.Fatal("new incarnation rejected")
	}
	ad := control.RouteAdvertisement{Destination: remote, Advertiser: remote, Path: []string{remote}, Hops: 0, Cost: 1, Plane: "control", Revision: 1, Expires: now.Add(time.Minute), State: "reachable"}
	if err := r.acceptRoute(ad, remote, tcpTransport, now); err != nil {
		t.Fatal(err)
	}
	withdraw := ad
	withdraw.Revision, withdraw.State = 2, "withdrawn"
	if err := r.acceptRoute(withdraw, remote, tcpTransport, now); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "profile", "network.json")
	if err := r.save(path, now); err != nil {
		t.Fatal(err)
	}
	loaded := newRegistry(local)
	if err := loaded.load(path, now); err != nil {
		t.Fatal(err)
	}
	peers := loaded.peerSnapshot()
	if len(peers) != 1 || peers[0].Confidence != "historical" || peers[0].Incarnation != "new" || !reflect.DeepEqual(peers[0].Addresses, []string{address}) {
		t.Fatalf("incorrect restored registry: %#v", peers)
	}
	if len(loaded.neighborSnapshot()) != 0 {
		t.Fatal("restored active neighbor")
	}
	if err := loaded.acceptRoute(ad, remote, tcpTransport, now); err == nil {
		t.Fatal("replayed withdrawn route after restart")
	}
	if err := os.WriteFile(path, []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := loaded.load(path, now); err == nil {
		t.Fatal("accepted corrupt registry")
	}
}

func TestRegistryAcceptsControlStateWithMoreThanPeerRegistryAddressLimit(t *testing.T) {
	local, remote := registryTestID(t), registryTestID(t)
	addresses := make([]string, 17)
	for i := range addresses {
		addresses[i] = fmt.Sprintf("/ip4/198.51.100.%d/tcp/%d/p2p/%s", i+1, 4100+i, remote)
	}
	state := control.State{
		PeerID: remote, Version: "0.5.11.10.2", Roles: []string{"peer", "relay"},
		Capabilities: []string{"control", "ping"}, ListenAddresses: addresses,
		Revision: 7, Incarnation: "address-overflow-test",
	}
	if len(state.ListenAddresses) > control.MaxStateEntries {
		t.Fatal("test state exceeds the Control Protocol address bound")
	}
	registry := newRegistry(local)
	if !registry.observeState(state, remote, time.Now()) {
		t.Fatal("valid ControlState was rejected when it exceeded the smaller registry storage bound")
	}
	peers := registry.peerSnapshot()
	if len(peers) != 1 {
		t.Fatalf("expected one stored peer, got %d", len(peers))
	}
	got := peers[0]
	if got.Confidence != "direct" || got.Revision != state.Revision || !slices.Equal(got.Roles, state.Roles) {
		t.Fatalf("authenticated peer metadata was not retained: %+v", got)
	}
	if len(got.Addresses) != 16 {
		t.Fatalf("registry should retain its 16-address storage bound, got %d", len(got.Addresses))
	}
}

func TestControlStateAddressLimitIsDeterministicAndPreservesEndpointDiversity(t *testing.T) {
	local, remote := registryTestID(t), registryTestID(t)
	var relayIDs []string
	for range 2 {
		relayIDs = append(relayIDs, registryTestID(t))
	}
	addresses := make([]string, 0, 28)
	for i := 1; i <= 20; i++ {
		addresses = append(addresses, fmt.Sprintf("/ip4/198.51.100.%d/tcp/%d/p2p/%s", i, 4000+i, remote))
	}
	addresses = append(addresses,
		"/ip4/8.8.8.8/udp/4001/quic-v1/p2p/"+remote,
		"/ip6/2001:4860:4860::8888/tcp/4002/p2p/"+remote,
		"/ip6/2001:4860:4860::8844/udp/4003/quic-v1/p2p/"+remote,
	)
	for i, relayID := range relayIDs {
		addresses = append(addresses, fmt.Sprintf("/ip4/72.56.124.%d/tcp/4100/p2p/%s/p2p-circuit/p2p/%s", 34+i, relayID, remote))
	}
	first := validatedPeerAddresses(addresses, remote)
	for left, right := 0, len(addresses)-1; left < right; left, right = left+1, right-1 {
		addresses[left], addresses[right] = addresses[right], addresses[left]
	}
	second := validatedPeerAddresses(addresses, remote)
	if len(first) != 16 || !reflect.DeepEqual(first, second) {
		t.Fatalf("bounded address selection is not stable: first=%v second=%v", first, second)
	}
	var hasV6, hasQUIC bool
	for _, address := range first {
		hasV6 = hasV6 || strings.Contains(address, "/ip6/")
		hasQUIC = hasQUIC || strings.Contains(address, "/quic-v1")
	}
	if !hasV6 || !hasQUIC {
		t.Fatalf("bounded selection lost transport/family diversity: %v", first)
	}

	state := control.State{PeerID: remote, ListenAddresses: addresses, Revision: 1, Incarnation: "stable"}
	r := newRegistry(local)
	if !r.observeState(state, remote, time.Now()) {
		t.Fatal("oversized but valid state was not retained")
	}
	record, ok := r.peerRecord(remote)
	direct, _ := splitRelayAddresses(addresses, remote)
	wantDirect := selectPeerAddressSubset(direct, 16)
	if !ok || !reflect.DeepEqual(record.Addresses, wantDirect) {
		t.Fatalf("registry did not apply deterministic selection: %+v", record)
	}
	if len(record.RoutingAddressHints) != len(relayIDs) {
		t.Fatalf("relay paths were not kept as separate bounded hints: %+v", record.RoutingAddressHints)
	}
}

func TestRelayAddressHintLifetimeIsNotRefreshedByNewPeerState(t *testing.T) {
	local, remote, relay := registryTestID(t), registryTestID(t), registryTestID(t)
	r := newRegistry(local)
	now := time.Now()
	relayAddress := "/ip4/72.56.124.34/tcp/4100/p2p/" + relay + "/p2p-circuit/p2p/" + remote
	directAddress := "/ip4/8.8.8.8/tcp/4101/p2p/" + remote
	if !r.observeState(control.State{PeerID: remote, ListenAddresses: []string{directAddress, relayAddress}, Revision: 1}, remote, now) {
		t.Fatal("initial state was not stored")
	}
	first, _ := r.peerRecord(remote)
	if slices.Contains(first.Addresses, relayAddress) || len(first.RoutingAddressHints) != 1 {
		t.Fatalf("relay path was not separated from direct listening addresses: %+v", first)
	}
	originalExpiry := first.RoutingAddressHints[0].Expires
	if !originalExpiry.Equal(now.Add(relayAddressHintTTL)) {
		t.Fatalf("unexpected initial relay hint expiry: %s", originalExpiry)
	}
	if !r.observeState(control.State{PeerID: remote, ListenAddresses: []string{directAddress}, Revision: 2}, remote, now.Add(10*time.Minute)) {
		t.Fatal("updated peer state was not applied")
	}
	second, _ := r.peerRecord(remote)
	if len(second.RoutingAddressHints) != 1 || !second.RoutingAddressHints[0].Expires.Equal(originalExpiry) {
		t.Fatalf("new state improperly extended old relay address: %+v", second.RoutingAddressHints)
	}
	if !r.observeState(control.State{PeerID: remote, ListenAddresses: []string{directAddress}, Revision: 3}, remote, now.Add(31*time.Minute)) {
		t.Fatal("later peer state was not applied")
	}
	third, _ := r.peerRecord(remote)
	if len(third.RoutingAddressHints) != 0 {
		t.Fatalf("expired relay candidate remained usable: %+v", third.RoutingAddressHints)
	}
}

func TestAuthenticatedEndpointSurvivesStateReplacementAndRegistryRestart(t *testing.T) {
	local, remote := registryTestID(t), registryTestID(t)
	r := newRegistry(local)
	now := time.Now()
	used := "/ip4/198.51.100.20/udp/43430/quic-v1"
	if !r.markConnected(remote, []string{used}, now) {
		t.Fatal("authenticated direct endpoint was not recorded")
	}
	declared := "/ip4/192.168.1.5/tcp/4100/p2p/" + remote
	if !r.observeState(control.State{PeerID: remote, ListenAddresses: []string{declared}, Revision: 2, Incarnation: "restart"}, remote, now.Add(time.Second)) {
		t.Fatal("remote state address update was not observed")
	}
	path := filepath.Join(t.TempDir(), "network-state.json")
	if err := r.save(path, now.Add(2*time.Second)); err != nil {
		t.Fatal(err)
	}
	loaded := newRegistry(local)
	if err := loaded.load(path, now.Add(2*time.Second)); err != nil {
		t.Fatal(err)
	}
	peers := loaded.peerSnapshot()
	if len(peers) != 1 || len(peers[0].LastSuccessfulAddresses) != 1 {
		t.Fatalf("authenticated address missing after restart: %+v", peers)
	}
	entry := peers[0].LastSuccessfulAddresses[0]
	if entry.Address != used || !entry.LastSuccessful.Equal(now) {
		t.Fatalf("unexpected persisted endpoint: %+v", entry)
	}
	usable := usableRecordAddresses(peers[0], now.Add(3*time.Second))
	if len(usable) != 2 || usable[0].String() != used || usable[1].String() != "/ip4/192.168.1.5/tcp/4100" {
		t.Fatalf("authenticated historical endpoint was not prioritized as a dial hint: %v", usable)
	}
}

func TestRegistryRestoreAnchorsPersistedTimesToMonotonicBase(t *testing.T) {
	local, remote := registryTestID(t), registryTestID(t)
	r := newRegistry(local)
	now := time.Now()
	used := "/ip4/198.51.100.21/udp/43430/quic-v1"
	if !r.markConnected(remote, []string{used}, now.Add(-5*time.Minute)) {
		t.Fatal("authenticated address was not recorded")
	}
	path := filepath.Join(t.TempDir(), "network-state.json")
	if err := r.save(path, now); err != nil {
		t.Fatal(err)
	}
	loaded := newRegistry(local)
	loadAt := time.Now()
	if err := loaded.load(path, loadAt); err != nil {
		t.Fatal(err)
	}
	peers := loaded.peerSnapshot()
	if len(peers) != 1 || len(peers[0].LastSuccessfulAddresses) != 1 {
		t.Fatalf("restored peer metadata missing: %+v", peers)
	}
	got := peers[0].LastSuccessfulAddresses[0].LastSuccessful
	persistedWall := time.Unix(0, now.Add(-5*time.Minute).UnixNano())
	want := loadAt.Add(-loadAt.Sub(persistedWall))
	if !got.Equal(want) || got != want {
		t.Fatalf("restored timestamp was not re-anchored from its persisted age: got %v want %v", got, want)
	}
}

func TestLocalRouteRevisionSurvivesWallRollbackAndRestart(t *testing.T) {
	local := registryTestID(t)
	base := time.Now()
	r := newRegistry(local)
	first := r.nextLocalRouteRevision(base)
	second := r.nextLocalRouteRevision(base.Add(-24 * time.Hour))
	if second <= first {
		t.Fatalf("route revision went backwards after wall rollback: %d then %d", first, second)
	}
	path := filepath.Join(t.TempDir(), "network-state.json")
	if err := r.save(path, base); err != nil {
		t.Fatal(err)
	}
	loaded := newRegistry(local)
	if err := loaded.load(path, base.Add(-365*24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	third := loaded.nextLocalRouteRevision(base.Add(-365 * 24 * time.Hour))
	if third <= second {
		t.Fatalf("route revision went backwards after restart with an old wall clock: %d then %d", second, third)
	}
}

func TestRegistryRetainsPeerHistoryAfterEndpointExpiry(t *testing.T) {
	local, remote, malformed := registryTestID(t), registryTestID(t), registryTestID(t)
	r := newRegistry(local)
	now := time.Now()
	address := "/ip4/8.8.8.8/tcp/4100/p2p/" + remote
	observed := now.Add(-21 * 24 * time.Hour)
	if !r.observeState(control.State{PeerID: remote, ListenAddresses: []string{address}, Revision: 1}, remote, observed) {
		t.Fatal("initial peer state was not recorded")
	}
	r.mu.Lock()
	r.peers[malformed] = PeerRecord{PeerID: malformed, LastSeen: observed, Addresses: []string{"not-a-multiaddress"}}
	r.mu.Unlock()
	path := filepath.Join(t.TempDir(), "network-state.json")
	if err := r.save(path, now); err != nil {
		t.Fatal(err)
	}
	loaded := newRegistry(local)
	if err := loaded.load(path, now); err != nil {
		t.Fatal(err)
	}
	peers := loaded.peerSnapshot()
	if len(peers) != 2 || peers[0].Confidence != "historical" || peers[1].Confidence != "historical" {
		t.Fatalf("old peer identity/history was discarded: %+v", peers)
	}
	var directRecord, malformedRecord PeerRecord
	for _, record := range peers {
		if record.PeerID == remote {
			directRecord = record
		} else if record.PeerID == malformed {
			malformedRecord = record
		}
	}
	if !directRecord.AddressesObservedAt.Equal(observed) {
		t.Fatalf("endpoint observation time changed during persistence: got %s want %s", directRecord.AddressesObservedAt, observed)
	}
	if usable := usableRecordAddresses(directRecord, now); len(usable) != 0 {
		t.Fatalf("weeks-old endpoint remained dialable: %v", usable)
	}
	if historicalRecoveryEligible(directRecord, now) {
		t.Fatal("stale endpoint was treated as a current recovery candidate")
	}
	if !historicalLookupEligible(directRecord, now) || len(malformedRecord.Addresses) != 0 || !historicalLookupEligible(malformedRecord, now) {
		t.Fatal("historical Peer ID was not eligible for bounded DHT refresh")
	}
}

func TestRegistryMigratesLegacyAddressTimestamp(t *testing.T) {
	local, remote := registryTestID(t), registryTestID(t)
	now := time.Now()
	lastSeen := now.Add(-8 * 24 * time.Hour)
	legacy := registryDisk{Schema: 1, Peers: []PeerRecord{{
		PeerID: remote, Source: remote, LastSeen: lastSeen,
		Addresses: []string{"/ip4/8.8.8.8/tcp/4100"}, Confidence: "direct",
	}}}
	data, err := json.Marshal(legacy)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "network-state.json")
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	loaded := newRegistry(local)
	if err := loaded.load(path, now); err != nil {
		t.Fatal(err)
	}
	record, ok := loaded.peerRecord(remote)
	if !ok || !record.AddressesObservedAt.Equal(lastSeen) {
		t.Fatalf("legacy address freshness was not migrated: %+v", record)
	}
	if len(usableRecordAddresses(record, now)) != 0 {
		t.Fatal("legacy expired endpoint was made fresh during migration")
	}
}

func TestRepeatedIndirectHintDoesNotRefreshEndpointAge(t *testing.T) {
	local, target, source := registryTestID(t), registryTestID(t), registryTestID(t)
	r := newRegistry(local)
	now := time.Now()
	hint := control.PeerHint{PeerID: target, Addresses: []string{"/ip4/8.8.8.8/tcp/4100"}, Revision: 1, Incarnation: "same"}
	if !r.observeHint(hint, source, now) {
		t.Fatal("initial indirect hint was not stored")
	}
	hint.Revision++
	secondSeen := now.Add(recoveryHistoryLifetime + time.Minute)
	if !r.observeHint(hint, source, secondSeen) {
		t.Fatal("new peer metadata revision was not recorded")
	}
	record, ok := r.peerRecord(target)
	if !ok {
		t.Fatal("indirect peer history disappeared")
	}
	if !record.LastSeen.Equal(secondSeen) {
		t.Fatalf("peer metadata timestamp was not updated: %s", record.LastSeen)
	}
	if !record.AddressesObservedAt.Equal(now) {
		t.Fatalf("identical indirect endpoint was incorrectly refreshed: %s", record.AddressesObservedAt)
	}
	if historicalRecoveryEligible(record, secondSeen) {
		t.Fatal("replayed indirect metadata renewed an expired endpoint's recovery eligibility")
	}
}

func TestStateAddressNormalizationDetectsRealChangesWithoutOrderChurn(t *testing.T) {
	local, remote := registryTestID(t), registryTestID(t)
	r := newRegistry(local)
	now := time.Now()
	first := "/ip4/192.168.1.10/tcp/4100/p2p/" + remote
	second := "/ip4/192.168.1.11/tcp/4100/p2p/" + remote
	state := control.State{PeerID: remote, ListenAddresses: []string{first, second}, Revision: 4, Incarnation: "same"}
	if !r.observeState(state, remote, now) {
		t.Fatal("initial state was not recorded")
	}
	state.ListenAddresses = []string{second, first}
	if r.observeState(state, remote, now.Add(time.Second)) {
		t.Fatal("address order alone caused a registry update")
	}
	state.ListenAddresses = []string{first}
	if !r.observeState(state, remote, now.Add(2*time.Second)) {
		t.Fatal("same-revision address replacement was not detected")
	}
}

func TestCorruptRegistryIsPreserved(t *testing.T) {
	path := filepath.Join(t.TempDir(), "profile", "network.json")
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	key, _, err := crypto.GenerateEd25519Key(nil)
	if err != nil {
		t.Fatal(err)
	}
	n, err := StartWithOptions(context.Background(), key, Options{ListenAddresses: []string{"/ip4/127.0.0.1/tcp/0"}, RegistryPath: path})
	if err != nil {
		t.Fatal(err)
	}
	if n.registryLoadErr == nil {
		t.Fatal("corrupt registry was not reported")
	}
	if err := n.Close(); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil || string(data) != "{" {
		t.Fatalf("corrupt file was overwritten: %q, %v", data, err)
	}
}

func TestStatePropagationAndIndirectPeer(t *testing.T) {
	start := func(diagnostic bool) *Node {
		t.Helper()
		key, _, err := crypto.GenerateEd25519Key(nil)
		if err != nil {
			t.Fatal(err)
		}
		n, err := StartWithOptions(context.Background(), key, Options{ListenAddresses: []string{"/ip4/127.0.0.1/tcp/0"}, Version: "0.3.3", RelayDiagnostic: diagnostic})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = n.Close() })
		return n
	}
	a, b := start(true), start(false)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	// This test verifies metadata propagation only. An explicit diagnostic node
	// may share a loopback hint; recovery's dial therefore remains local.
	cID := registryTestID(t)
	a.registry.mu.Lock()
	a.registry.peers[cID] = PeerRecord{
		PeerID: cID, Addresses: []string{"/ip4/127.0.0.1/tcp/1"},
		Source: "authenticated test fixture", LastSeen: time.Now(),
		LastConnected: time.Now(), Revision: 1, Incarnation: "test",
		Confidence: "direct",
	}
	a.registry.mu.Unlock()
	if err := b.host.Connect(ctx, peer.AddrInfo{ID: a.host.ID(), Addrs: a.host.Addrs()}); err != nil {
		t.Fatal(err)
	}
	a.registry.mu.Lock()
	cRecord := a.registry.peers[cID]
	a.registry.mu.Unlock()
	if peers, _ := a.provideExchange(); len(peers) == 0 || peers[0].PeerID != cID {
		t.Fatalf("connected peer was not eligible for Control Protocol propagation: record=%+v hints=%+v", cRecord, peers)
	}
	if err := a.control.Sync(ctx, b.host.ID()); err != nil {
		t.Fatal(err)
	}
	if err := waitFor(5*time.Second, func() bool {
		for _, record := range b.RegistryPeers() {
			if record.PeerID == cID && record.Confidence == "indirect" {
				return true
			}
		}
		return false
	}); err != nil {
		aHints, _ := a.provideExchange()
		t.Fatalf("indirect peer was not propagated: registry=%+v outgoing hints=%+v", b.RegistryPeers(), aHints)
	}
	if err := a.EnableRole(ctx, "bootstrap"); err != nil {
		t.Fatal(err)
	}
	if err := waitFor(5*time.Second, func() bool {
		state, ok := b.CachedControlState(a.host.ID())
		return ok && state.Revision == 2 && reflect.DeepEqual(state.Roles, []string{"peer", "bootstrap"})
	}); err != nil {
		t.Fatal("role change was not propagated")
	}
	if len(b.Neighbors()) == 0 {
		t.Fatal("direct neighbor not recorded")
	}
}

func TestRouteSnapshotDistinguishesDirectUnavailableAndStale(t *testing.T) {
	start := func() *Node {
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
	a, b := start(), start()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := b.host.Connect(ctx, peer.AddrInfo{ID: a.host.ID(), Addrs: a.host.Addrs()}); err != nil {
		t.Fatal(err)
	}
	if err := b.control.Sync(ctx, a.host.ID()); err != nil {
		t.Fatal(err)
	}
	statusFor := func() string {
		for _, entry := range a.Snapshot().Routes {
			if entry.Route.Destination == b.PeerID() {
				return entry.Status
			}
		}
		return ""
	}
	if err := waitFor(5*time.Second, func() bool { return statusFor() == "direct" }); err != nil {
		t.Fatalf("direct route missing: %s", statusFor())
	}
	if !a.Snapshot().ControlReady {
		t.Fatal("Control Protocol handler not reported as active")
	}
	if err := b.Close(); err != nil {
		t.Fatal(err)
	}
	if err := waitFor(5*time.Second, func() bool { return statusFor() == "unavailable" }); err != nil {
		t.Fatalf("disconnected route not marked unavailable: %s", statusFor())
	}
	a.registry.mu.Lock()
	for key, route := range a.registry.routes {
		if route.Destination == b.PeerID() {
			route.Expires = time.Now().Add(-time.Second)
			a.registry.routes[key] = route
		}
	}
	a.registry.mu.Unlock()
	if got := statusFor(); got != "stale" {
		t.Fatalf("expired route status = %q", got)
	}
}
