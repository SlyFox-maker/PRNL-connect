package node

import (
	"context"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/libp2p/go-libp2p/core/crypto"
	"github.com/libp2p/go-libp2p/core/event"
	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/libp2p/go-libp2p/p2p/host/eventbus"
	"github.com/multiformats/go-multiaddr"
)

func TestReachabilityUnknownIndependentFamiliesAndExpiry(t *testing.T) {
	m := newReachabilityManager()
	now := time.Now()
	if state := m.snapshot(now); state.Global != "unknown" || state.IPv4 != "unknown" || state.IPv6 != "unknown" || state.Current {
		t.Fatalf("initial state: %+v", state)
	}
	v4 := multiaddr.StringCast("/ip4/8.8.8.8/tcp/4001")
	v6 := multiaddr.StringCast("/ip6/2606:4700:4700::1111/tcp/4001")
	local := multiaddr.StringCast("/ip4/192.168.1.2/tcp/4001")
	relay := multiaddr.StringCast("/ip4/8.8.8.8/tcp/4001/p2p-circuit")
	if publicIPFamily(relay) != 0 {
		t.Fatal("relayed address was classified as directly public")
	}
	m.setListening([]multiaddr.Multiaddr{v4, v6, local})
	if !m.updateConfirmed([]multiaddr.Multiaddr{v4, local}, []multiaddr.Multiaddr{v6}, nil, now) {
		t.Fatal("first confirmed update did not change state")
	}
	state := m.snapshot(now)
	if state.Global != "public" || state.IPv4 != "public" || state.IPv6 != "unreachable" || !slices.Equal(state.PublicAddresses, []string{v4.String()}) {
		t.Fatalf("independent family state: %+v", state)
	}
	for _, address := range state.Addresses {
		if address.Address == v6.String() && (address.Status != "unreachable" || !address.Current) {
			t.Fatalf("failed AutoNAT v2 dial-back was not represented as address-specific unreachable: %+v", address)
		}
	}
	for _, address := range state.Addresses {
		if address.Address == local.String() && (address.Status != "unknown" || address.Current) {
			t.Fatalf("private listening address was marked externally reachable: %+v", address)
		}
	}
	if m.updateConfirmed([]multiaddr.Multiaddr{v4, local}, []multiaddr.Multiaddr{v6}, nil, now.Add(time.Second)) {
		t.Fatal("unchanged statuses triggered state change")
	}
	stale := m.snapshot(now.Add(reachabilityLifetime + 2*time.Second))
	if stale.Global != "unknown" || stale.IPv4 != "unknown" || stale.IPv6 != "unknown" || len(stale.PublicAddresses) != 0 {
		t.Fatalf("expired result remained authoritative: %+v", stale)
	}
	for _, address := range stale.Addresses {
		if address.Address == v4.String() && (address.Status != "unknown" || address.Source != "stale") {
			t.Fatalf("expired address did not retain stale provenance: %+v", address)
		}
	}
	onlyV1 := newReachabilityManager()
	if !onlyV1.updateGlobal(network.ReachabilityPrivate, now) || onlyV1.snapshot(now).Global != "private" || onlyV1.snapshot(now).IPv4 != "unknown" {
		t.Fatal("v1 global update was not recorded")
	}
	onlyV2Negative := newReachabilityManager()
	if !onlyV2Negative.updateConfirmed(nil, []multiaddr.Multiaddr{v4, v6}, nil, now) {
		t.Fatal("negative v2 results were not recorded")
	}
	negative := onlyV2Negative.snapshot(now)
	if negative.Global != "unknown" || negative.IPv4 != "unreachable" || negative.IPv6 != "unreachable" {
		t.Fatalf("per-address dial-back failures incorrectly implied global private reachability: %+v", negative)
	}
}

func TestPeerReflexiveObservationKeepsObserverProvenanceAndGenerationFreshness(t *testing.T) {
	_, publicKey, err := crypto.GenerateEd25519Key(nil)
	if err != nil {
		t.Fatal(err)
	}
	observer, err := peer.IDFromPublicKey(publicKey)
	if err != nil {
		t.Fatal(err)
	}
	manager := newReachabilityManager()
	manager.setNetworkGeneration(4)
	now := time.Now()
	observed := multiaddr.StringCast("/ip4/198.51.100.20/udp/51000/quic-v1")
	destination := multiaddr.StringCast("/ip4/203.0.113.10/udp/41000/quic-v1/p2p/" + observer.String())
	if !manager.observeOnSocketWithEvidence(observed, observer, "libp2p-quic-v1", "shared-udp-0", 2,
		"peer-assisted", destination.String(), "outbound", now) {
		t.Fatal("direct target observation was not retained")
	}
	current := manager.snapshot(now, map[string]uint64{"shared-udp-0": 2})
	if len(current.Observed) != 1 {
		t.Fatalf("target observation missing: %+v", current.Observed)
	}
	evidence := current.Observed[0]
	if evidence.SourcePeerID != observer.String() || evidence.Provenance != "peer-assisted" || evidence.Status != "observed · unconfirmed" ||
		!evidence.Fresh || evidence.ExpiresAt != now.Add(peerAssistedObservationLifetime) || evidence.Destination != destination.String() {
		t.Fatalf("target observer, freshness, or path provenance was lost: %+v", evidence)
	}
	manager.setNetworkGeneration(5)
	networkStale := manager.snapshot(now, map[string]uint64{"shared-udp-0": 2})
	if len(networkStale.Observed) != 1 || networkStale.Observed[0].Fresh || networkStale.Observed[0].Status != "stale · unconfirmed" {
		t.Fatalf("network generation change did not stale target observation: %+v", networkStale.Observed)
	}
	manager.setNetworkGeneration(4)
	socketStale := manager.snapshot(now, map[string]uint64{"shared-udp-0": 3})
	if len(socketStale.Observed) != 1 || socketStale.Observed[0].Fresh || socketStale.Observed[0].Status != "stale · unconfirmed" {
		t.Fatalf("socket generation change did not stale target observation: %+v", socketStale.Observed)
	}
}

type staticLibp2pReachability struct {
	global                 network.Reachability
	reachable, unreachable []multiaddr.Multiaddr
	unknown                []multiaddr.Multiaddr
}

func (s staticLibp2pReachability) Reachability() network.Reachability { return s.global }
func (s staticLibp2pReachability) ConfirmedAddrs() ([]multiaddr.Multiaddr, []multiaddr.Multiaddr, []multiaddr.Multiaddr) {
	return s.reachable, s.unreachable, s.unknown
}

func TestLibp2pReachabilityStateRefreshAndNetworkGeneration(t *testing.T) {
	manager := newReachabilityManager()
	checked := time.Now()
	address := multiaddr.StringCast("/ip4/8.8.8.8/udp/4001/quic-v1")
	manager.updateGlobal(network.ReachabilityPublic, checked)
	manager.updateConfirmed([]multiaddr.Multiaddr{address}, nil, nil, checked)

	provider := staticLibp2pReachability{global: network.ReachabilityPublic, reachable: []multiaddr.Multiaddr{address}}
	refreshedAt := checked.Add(31 * time.Minute)
	if state := manager.snapshot(refreshedAt); state.Current {
		t.Fatalf("expected old event snapshot to expire before libp2p state was read: %+v", state)
	}
	if !refreshReachabilityFromLibp2p(manager, provider, refreshedAt) {
		t.Fatal("current libp2p state was not reconciled")
	}
	state := manager.snapshot(refreshedAt)
	if state.Global != "public" || state.IPv4 != "public" || !state.Current || !state.LastChecked.Equal(refreshedAt) {
		t.Fatalf("libp2p's current state did not refresh the snapshot: %+v", state)
	}

	manager.setNetworkGeneration(1)
	if refreshReachabilityFromLibp2p(manager, provider, refreshedAt.Add(time.Minute)) {
		t.Fatal("old libp2p state was accepted after the local network generation changed")
	}
	if state := manager.snapshot(refreshedAt.Add(time.Minute)); state.Current || state.Global != "unknown" {
		t.Fatalf("network change did not invalidate previous evidence: %+v", state)
	}
}

func TestIPv6ReachabilityRejectsMappedAndSpecialRanges(t *testing.T) {
	cases := []struct {
		address string
		family  int
		scope   string
	}{
		{"/ip6/2606:4700:4700::1111/tcp/4001", 6, "global-looking"},
		{"/ip6/2001:db8::20/tcp/4001", 0, "non-public"},
		{"/ip6/fd12:3456:789a::20/tcp/4001", 0, "private/local"},
		{"/ip6/fe80::20/tcp/4001", 0, "private/local"},
		{"/ip6/::1/tcp/4001", 0, "loopback"},
		{"/ip6/::/tcp/4001", 0, "private/local"},
		{"/ip6/ff02::1/tcp/4001", 0, "non-public"},
		{"/ip6/::ffff:8.8.8.8/tcp/4001", 0, "IPv4-mapped"},
		{"/ip6/2001:2::20/tcp/4001", 0, "non-public"},
		{"/ip6/3fff::20/tcp/4001", 0, "non-public"},
	}
	for _, test := range cases {
		address, err := multiaddr.NewMultiaddr(test.address)
		if err != nil {
			t.Fatalf("parse %s: %v", test.address, err)
		}
		if got := publicIPFamily(address); got != test.family {
			t.Errorf("publicIPFamily(%s) = %d, want %d", test.address, got, test.family)
		}
		if got := observedScope(address); got != test.scope {
			t.Errorf("observedScope(%s) = %q, want %q", test.address, got, test.scope)
		}
	}
	mapped, ok := multiaddrIP(multiaddr.StringCast("/ip6/::ffff:192.168.10.20/tcp/4001"))
	if !ok || !mapped.Is4() || mapped.String() != "192.168.10.20" {
		t.Fatalf("IPv4-mapped multiaddress normalization = %s, %t", mapped, ok)
	}
}

func TestReachabilityManagerConcurrentSnapshots(t *testing.T) {
	m := newReachabilityManager()
	address := multiaddr.StringCast("/ip4/8.8.8.8/tcp/4001")
	m.setListening([]multiaddr.Multiaddr{address})
	var workers sync.WaitGroup
	for i := 0; i < 4; i++ {
		workers.Add(1)
		go func(i int) {
			defer workers.Done()
			for j := 0; j < 100; j++ {
				if i%2 == 0 {
					m.updateConfirmed([]multiaddr.Multiaddr{address}, nil, nil, time.Now())
					m.setNetworkGeneration(uint64(j + 1))
				} else {
					_ = m.snapshot(time.Now())
				}
			}
		}(i)
	}
	workers.Wait()
}

func TestPeerAssistedObservationProvenanceConflictsAndGeneration(t *testing.T) {
	newID := func() peer.ID {
		t.Helper()
		key, _, err := crypto.GenerateEd25519Key(nil)
		if err != nil {
			t.Fatal(err)
		}
		id, err := peer.IDFromPrivateKey(key)
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	one, two := newID(), newID()
	first := multiaddr.StringCast("/ip4/8.8.8.8/udp/41001/quic-v1")
	second := multiaddr.StringCast("/ip4/1.1.1.1/udp/41002/quic-v1")
	now := time.Now()
	manager := newReachabilityManager()
	if !manager.observePeerAssisted(first, one, "libp2p-quic-v1", "shared-udp-0", 1, now) ||
		!manager.observePeerAssisted(second, two, "libp2p-quic-v1", "shared-udp-0", 1, now.Add(time.Millisecond)) {
		t.Fatal("new independent observations were not recorded")
	}
	snapshot := manager.snapshot(now.Add(time.Millisecond))
	if len(snapshot.Observed) != 2 {
		t.Fatalf("conflicting observers were collapsed: %+v", snapshot.Observed)
	}
	for _, item := range snapshot.Observed {
		if item.Provenance != "peer-assisted" || item.Status != "observed · unconfirmed" || item.Scope != "global-looking" {
			t.Fatalf("peer-assisted evidence was misclassified: %+v", item)
		}
	}
	if snapshot.Global != "unknown" || len(snapshot.PublicAddresses) != 0 {
		t.Fatalf("observations were promoted to reachability proof: %+v", snapshot)
	}
	manager.setNetworkGeneration(2)
	for _, item := range manager.snapshot(now.Add(time.Second)).Observed {
		if item.Status != "stale · unconfirmed" {
			t.Fatalf("network generation did not invalidate the observation: %+v", item)
		}
	}
	if got := manager.snapshot(now.Add(peerAssistedCandidateTTL + time.Second)).Observed; len(got) != 0 {
		t.Fatalf("expired observations remained available: %+v", got)
	}
}

func TestNetworkGenerationMakesPreviousReachabilityAndIdentifyObservationsStale(t *testing.T) {
	m := newReachabilityManager()
	key, _, err := crypto.GenerateEd25519Key(nil)
	if err != nil {
		t.Fatal(err)
	}
	source, err := peer.IDFromPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	public := multiaddr.StringCast("/ip4/8.8.8.8/udp/4001/quic-v1")
	observed := multiaddr.StringCast("/ip4/93.184.216.34/udp/4001/quic-v1")
	m.setListening([]multiaddr.Multiaddr{public})
	m.updateGlobal(network.ReachabilityPublic, now)
	m.updateConfirmed([]multiaddr.Multiaddr{public}, nil, nil, now)
	if !m.observe(observed, source, now) {
		t.Fatal("Identify observation was not recorded")
	}
	if snapshot := m.snapshot(now); snapshot.Global != "public" || !snapshot.Current || len(snapshot.PublicAddresses) != 1 {
		t.Fatalf("initial reachability evidence = %+v", snapshot)
	}
	m.setNetworkGeneration(1)
	snapshot := m.snapshot(now.Add(time.Second))
	if snapshot.NetworkGeneration != 1 || snapshot.Global != "unknown" || snapshot.Current || len(snapshot.PublicAddresses) != 0 {
		t.Fatalf("previous reachability was trusted in new network generation: %+v", snapshot)
	}
	if len(snapshot.Observed) != 1 || snapshot.Observed[0].Status != "stale · unconfirmed" {
		t.Fatalf("Identify observation was not retained as stale history: %+v", snapshot.Observed)
	}
	for _, address := range snapshot.Addresses {
		if address.Status != "unknown" || address.Source != "stale" || address.Current {
			t.Fatalf("old address check remained current: %+v", address)
		}
	}
	if !m.updateConfirmed([]multiaddr.Multiaddr{public}, nil, nil, now.Add(2*time.Second)) {
		t.Fatal("fresh confirmation in the new generation was not a state change")
	}
	snapshot = m.snapshot(now.Add(2 * time.Second))
	if snapshot.Global != "public" || !snapshot.Current || len(snapshot.PublicAddresses) != 1 {
		t.Fatalf("fresh reachability did not restore the current result: %+v", snapshot)
	}
}

func TestControlFamilyReachabilityDoesNotPublishNegativeV2AsPrivate(t *testing.T) {
	for _, test := range []struct {
		input string
		want  string
	}{
		{input: "public", want: "public"},
		{input: "unreachable", want: "unknown"},
		{input: "private", want: "unknown"},
		{input: "unknown", want: "unknown"},
	} {
		if got := controlFamilyReachability(test.input); got != test.want {
			t.Fatalf("control family status for %q = %q, want %q", test.input, got, test.want)
		}
	}
}

func TestIdentifyObservationRemainsUnconfirmedAndExpires(t *testing.T) {
	m := newReachabilityManager()
	key, _, err := crypto.GenerateEd25519Key(nil)
	if err != nil {
		t.Fatal(err)
	}
	source, err := peer.IDFromPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	observed := multiaddr.StringCast("/ip4/93.184.216.34/tcp/43000")
	if !m.observe(observed, source, now) {
		t.Fatal("first observation was not recorded")
	}
	snapshot := m.snapshot(now)
	if len(snapshot.Observed) != 1 || snapshot.Observed[0].Status != "observed · unconfirmed" || snapshot.Observed[0].Scope != "global-looking" {
		t.Fatalf("Identify observation was incorrectly classified: %+v", snapshot.Observed)
	}
	if len(snapshot.PublicAddresses) != 0 {
		t.Fatalf("unverified Identify address became a confirmed public address: %v", snapshot.PublicAddresses)
	}
	if m.observe(observed, source, now.Add(time.Second)) {
		t.Fatal("duplicate observation should update its timestamp without creating a new record")
	}
	if len(m.snapshot(now.Add(reachabilityLifetime+2*time.Second)).Observed) != 0 {
		t.Fatal("expired observation remained visible")
	}
	private := multiaddr.StringCast("/ip4/192.168.1.5/tcp/43000")
	m.observe(private, source, now.Add(2*time.Second))
	if got := m.snapshot(now.Add(2 * time.Second)).Observed[0].Scope; got != "private/local" {
		t.Fatalf("private observation scope = %q", got)
	}
}

func TestIdentifyEventIsDiagnosticOnly(t *testing.T) {
	start := func() *Node {
		t.Helper()
		key, _, err := crypto.GenerateEd25519Key(nil)
		if err != nil {
			t.Fatal(err)
		}
		n, err := StartWithOptions(context.Background(), key, Options{ListenAddresses: []string{"/ip4/127.0.0.1/tcp/0"}})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = n.Close() })
		return n
	}
	a, b := start(), start()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := a.host.Connect(ctx, peer.AddrInfo{ID: b.host.ID(), Addrs: b.host.Addrs()}); err != nil {
		t.Fatal(err)
	}
	connections := a.host.Network().ConnsToPeer(b.host.ID())
	if len(connections) == 0 {
		t.Fatal("test peers did not establish a connection")
	}
	if err := waitFor(5*time.Second, func() bool {
		return len(a.Snapshot().ObservedExternalAddresses) > 0 || len(b.Snapshot().ObservedExternalAddresses) > 0
	}); err != nil {
		t.Fatal("libp2p Identify did not produce an observed address event")
	}
	identified := a.Snapshot().ObservedExternalAddresses
	if len(identified) == 0 {
		identified = b.Snapshot().ObservedExternalAddresses
	}
	if identified[0].Status != "observed · unconfirmed" {
		t.Fatalf("real Identify observation was not marked unconfirmed: %+v", identified[0])
	}
	emitter, err := a.host.EventBus().Emitter(new(event.EvtPeerIdentificationCompleted))
	if err != nil {
		t.Fatal(err)
	}
	defer emitter.Close()
	observed := multiaddr.StringCast("/ip4/93.184.216.35/tcp/43001")
	if err := emitter.Emit(event.EvtPeerIdentificationCompleted{Peer: b.host.ID(), Conn: connections[0], ObservedAddr: observed}); err != nil {
		t.Fatal(err)
	}
	if err := waitFor(5*time.Second, func() bool {
		for _, entry := range a.Snapshot().ObservedExternalAddresses {
			if entry.Address == observed.String() {
				return true
			}
		}
		return false
	}); err != nil {
		t.Fatal("Identify observation did not reach Snapshot")
	}
	snapshot := a.Snapshot()
	if snapshot.ObservedExternalAddresses[0].Address != observed.String() || snapshot.ObservedExternalAddresses[0].Status != "observed · unconfirmed" {
		t.Fatalf("unexpected observation in snapshot: %+v", snapshot.ObservedExternalAddresses[0])
	}
	if slices.Contains(a.reachability.snapshot(time.Now()).PublicAddresses, observed.String()) || slices.Contains(a.ExportableEntryPoints(), observed.Encapsulate(mustPeerID(a.PeerID())).String()) {
		t.Fatal("unverified Identify observation was published as a confirmed endpoint")
	}
	if len(snapshot.ListeningAddresses) == 0 || len(snapshot.AdvertisedAddresses) == 0 {
		t.Fatalf("listening/advertised address views missing: listening=%v advertised=%v", snapshot.ListeningAddresses, snapshot.AdvertisedAddresses)
	}
	for _, address := range snapshot.AdvertisedAddresses {
		if address.Status == "local only" && address.Source == "libp2p local address" {
			return
		}
	}
	t.Fatal("loopback advertised address was not labeled local-only")
}

func TestReachabilityConsumesLibp2pEvent(t *testing.T) {
	key, _, _ := crypto.GenerateEd25519Key(nil)
	n, err := StartWithOptions(context.Background(), key, Options{ListenAddresses: []string{"/ip4/127.0.0.1/tcp/0"}})
	if err != nil {
		t.Fatal(err)
	}
	defer n.Close()
	emitter, err := n.host.EventBus().Emitter(new(event.EvtLocalReachabilityChanged), eventbus.Stateful)
	if err != nil {
		t.Fatal(err)
	}
	defer emitter.Close()
	if err := emitter.Emit(event.EvtLocalReachabilityChanged{Reachability: network.ReachabilityPrivate}); err != nil {
		t.Fatal(err)
	}
	if err := waitFor(5*time.Second, func() bool { return n.Snapshot().Reachability == "private" }); err != nil {
		t.Fatal("libp2p event was not reflected in snapshot")
	}
}

func TestReachabilityControlPropagationAndShutdown(t *testing.T) {
	start := func() *Node {
		t.Helper()
		key, _, err := crypto.GenerateEd25519Key(nil)
		if err != nil {
			t.Fatal(err)
		}
		n, err := StartWithOptions(context.Background(), key, Options{ListenAddresses: []string{"/ip4/127.0.0.1/tcp/0"}, Version: "0.5.1"})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = n.Close() })
		return n
	}
	a, b := start(), start()
	if a.Snapshot().Reachability != "unknown" {
		t.Fatal("loopback listening address must not prove public reachability")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := b.host.Connect(ctx, peer.AddrInfo{ID: a.host.ID(), Addrs: a.host.Addrs()}); err != nil {
		t.Fatal(err)
	}
	before := a.LocalControlState().Revision
	a.reachability.updateGlobal(network.ReachabilityPrivate, time.Now())
	a.publishReachability()
	if a.LocalControlState().Revision != before+1 || a.Snapshot().Reachability != "private" {
		t.Fatal("local control revision or snapshot did not update")
	}
	if err := waitFor(5*time.Second, func() bool {
		state, ok := b.CachedControlState(a.host.ID())
		return ok && state.Reachability != nil && state.Reachability.Global == "private"
	}); err != nil {
		t.Fatal("reachability change was not propagated")
	}
	state, err := b.ControlState(ctx, a.host.ID())
	if err != nil || state.Reachability == nil || state.Reachability.Global != "private" {
		t.Fatalf("fresh remote state: %+v, %v", state.Reachability, err)
	}
	if err := waitFor(5*time.Second, func() bool {
		for _, record := range b.RegistryPeers() {
			if record.PeerID == a.PeerID() && record.ReportedReachability != nil && record.ReportedReachability.Global == "private" {
				return true
			}
		}
		return false
	}); err != nil {
		t.Fatal("peer registry did not receive reported reachability")
	}
	if !b.Connected(a.host.ID()) || len(b.Neighbors()) == 0 {
		t.Fatal("reachability update disrupted direct connection")
	}
	if err := a.Close(); err != nil {
		t.Fatalf("reachability worker did not shut down: %v", err)
	}
}
