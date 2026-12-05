package control

import (
	"bytes"
	"fmt"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/libp2p/go-libp2p/core/crypto"
	"github.com/libp2p/go-libp2p/core/peer"
)

func generatedStatePeer(t *testing.T) peer.ID {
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

func remoteTestState(id peer.ID, revision uint64) State {
	return State{PeerID: id.String(), Version: "test", Roles: []string{"peer"}, Capabilities: []string{"control"}, ControlProtocols: []string{string(ProtocolID)}, ProxyProtocols: []string{}, Transports: []string{"libp2p-tcp"}, ListenAddresses: []string{}, Revision: revision, Incarnation: "test-process"}
}

func newRemoteStateTestService() *Service {
	return &Service{remote: make(map[peer.ID]State), remoteConnections: make(map[peer.ID]map[string]struct{}), remoteStateCacheStats: RemoteStateCacheSnapshot{Capacity: MaxRemoteStateCacheEntries}}
}

func TestRejectsInvalidAndOversizeMessages(t *testing.T) {
	if _, err := readMessage(strings.NewReader("{")); err == nil {
		t.Fatal("malformed JSON accepted")
	}
	if _, err := readMessage(bytes.NewReader(bytes.Repeat([]byte("x"), MaxMessageSize+1))); err == nil {
		t.Fatal("oversize message accepted")
	}
	key, _, err := crypto.GenerateEd25519Key(nil)
	if err != nil {
		t.Fatal(err)
	}
	id, err := peer.IDFromPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	state := State{PeerID: "forged", Version: "0.3.1", Roles: []string{"peer"}, Revision: 1}
	if err := validateState(state, id); err == nil {
		t.Fatal("forged Peer ID accepted")
	}
	state.PeerID = id.String()
	state.ListenAddresses = []string{"invalid"}
	if err := validateState(state, id); err == nil {
		t.Fatal("invalid multiaddress accepted")
	}
}

func TestExchangeBoundsAndIncarnationRevisions(t *testing.T) {
	key, _, err := crypto.GenerateEd25519Key(nil)
	if err != nil {
		t.Fatal(err)
	}
	id, err := peer.IDFromPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	s := newRemoteStateTestService()
	s.connectionOpened(id, "conn-a")
	if got := s.acceptRemoteForConnection(id, State{PeerID: id.String(), Revision: 7, Incarnation: "first"}, "conn-a"); got != remoteStateAccepted {
		t.Fatal("initial state rejected")
	}
	if got := s.acceptRemoteForConnection(id, State{PeerID: id.String(), Revision: 1, Incarnation: "first"}, "conn-a"); got != remoteStateStale {
		t.Fatal("stale state accepted")
	}
	if got := s.acceptRemoteForConnection(id, State{PeerID: id.String(), Revision: 1, Incarnation: "second"}, "conn-a"); got != remoteStateAccepted {
		t.Fatal("new process incarnation rejected")
	}
	hints := make([]PeerHint, MaxExchangeEntries+1)
	if validExchange(hints, nil) {
		t.Fatal("oversized exchange accepted")
	}
	otherKey, _, _ := crypto.GenerateEd25519Key(nil)
	other, _ := peer.IDFromPrivateKey(otherKey)
	bad := []PeerHint{{PeerID: id.String(), Addresses: []string{"/ip4/127.0.0.1/tcp/4001/p2p/" + other.String()}}}
	if validExchange(bad, nil) {
		t.Fatal("peer hint with mismatched address ID accepted")
	}
	relayHint := "/ip4/203.0.113.5/tcp/4001/p2p/" + other.String() + "/p2p-circuit/p2p/" + id.String()
	if !validExchange([]PeerHint{{PeerID: id.String(), Addresses: []string{relayHint}}}, nil) {
		t.Fatal("valid relay circuit hint was rejected because the first Peer ID belongs to the relay")
	}
	if validExchange([]PeerHint{{PeerID: other.String(), Addresses: []string{relayHint}}}, nil) {
		t.Fatal("circuit hint with a mismatched destination Peer ID was accepted")
	}
}

func TestRemoteStateCacheHardCapacityAndNonDisruptiveAdmission(t *testing.T) {
	s := newRemoteStateTestService()
	callbackCount := 0
	s.ConfigureExchange(func(peer.ID, State) { callbackCount++ }, nil, nil)
	ids := make([]peer.ID, MaxRemoteStateCacheEntries+12)
	for i := range ids {
		ids[i] = generatedStatePeer(t)
	}
	runtime.GC()
	var before runtime.MemStats
	runtime.ReadMemStats(&before)
	for i := range ids {
		state := remoteTestState(ids[i], 1)
		if err := validateState(state, ids[i]); err != nil {
			t.Fatalf("synthetic authenticated state %d failed protocol validation: %v", i, err)
		}
		connectionID := fmt.Sprintf("conn-%d", i)
		s.connectionOpened(ids[i], connectionID)
		result := s.acceptRemoteForConnection(ids[i], state, connectionID)
		if i < MaxRemoteStateCacheEntries && result != remoteStateAccepted {
			t.Fatalf("state %d was not cached: %v", i, result)
		}
		if i >= MaxRemoteStateCacheEntries && result != remoteStateCapacityReached {
			t.Fatalf("state %d was not rejected by the cache cap: %v", i, result)
		}
	}
	stats := s.RemoteStateCacheSnapshot()
	if stats.Current != MaxRemoteStateCacheEntries || stats.Capacity != MaxRemoteStateCacheEntries || stats.CapacityRejected != 12 {
		t.Fatalf("cache bounds/counters = %+v", stats)
	}
	if callbackCount != len(ids) {
		t.Fatalf("valid authenticated State callback count = %d, want %d; capacity rejection must not become a peer-wide protocol ban", callbackCount, len(ids))
	}
	if _, ok := s.RemoteState(ids[0]); !ok {
		t.Fatal("cache saturation evicted an existing state arbitrarily")
	}
	if got := s.acceptRemoteForConnection(ids[0], remoteTestState(ids[0], 2), "conn-0"); got != remoteStateAccepted {
		t.Fatalf("update for cached peer at capacity returned %v", got)
	}
	if got := s.RemoteStateCacheSnapshot().Current; got != MaxRemoteStateCacheEntries {
		t.Fatalf("updating one peer changed cache size to %d", got)
	}
	s.connectionClosed(ids[0], "conn-0")
	if got := s.RemoteStateCacheSnapshot().Current; got != MaxRemoteStateCacheEntries-1 {
		t.Fatalf("last disconnect cleanup left %d states, want %d", got, MaxRemoteStateCacheEntries-1)
	}
	s.connectionOpened(ids[MaxRemoteStateCacheEntries], "conn-after-capacity")
	if got := s.acceptRemoteForConnection(ids[MaxRemoteStateCacheEntries], remoteTestState(ids[MaxRemoteStateCacheEntries], 1), "conn-after-capacity"); got != remoteStateAccepted {
		t.Fatalf("peer was not admitted after live-state cleanup: %v", got)
	}
	finalStats := s.RemoteStateCacheSnapshot()
	if finalStats.Current != MaxRemoteStateCacheEntries || finalStats.CapacityRejected != 12 || finalStats.DisconnectCleared != 1 {
		t.Fatalf("post-cleanup admission stats = %+v", finalStats)
	}
	var after runtime.MemStats
	runtime.ReadMemStats(&after)
	t.Logf("AUD-02 bounded synthetic workload: inserted=%d cap=%d current=%d rejected_at_saturation=%d after_disconnect=%d after_re-admission=%d disconnect_cleared=%d alloc_delta=%d bytes heap_delta=%d bytes", len(ids), finalStats.Capacity, stats.Current, finalStats.CapacityRejected, MaxRemoteStateCacheEntries-1, finalStats.Current, finalStats.DisconnectCleared, after.TotalAlloc-before.TotalAlloc, int64(after.HeapAlloc)-int64(before.HeapAlloc))
}

func TestRemoteStateCacheConnectionLifecycleAndLateHandler(t *testing.T) {
	s := newRemoteStateTestService()
	id := generatedStatePeer(t)
	if got := s.acceptRemoteForConnection(id, remoteTestState(id, 1), ""); got != remoteStateDisconnected {
		t.Fatalf("State without an authenticated connection was admitted: %v", got)
	}
	state := remoteTestState(id, 3)
	s.connectionOpened(id, "conn-a")
	if got := s.acceptRemoteForConnection(id, state, "conn-a"); got != remoteStateAccepted {
		t.Fatalf("first connection State admission = %v", got)
	}
	s.connectionOpened(id, "conn-b")
	if got := s.acceptRemoteForConnection(id, remoteTestState(id, 4), "conn-b"); got != remoteStateAccepted {
		t.Fatalf("second connection State admission = %v", got)
	}
	s.connectionClosed(id, "conn-a")
	if _, ok := s.RemoteState(id); !ok {
		t.Fatal("closing one of two connections removed live remote State")
	}
	if got := s.acceptRemoteForConnection(id, remoteTestState(id, 5), "conn-a"); got != remoteStateDisconnected {
		t.Fatalf("late handler on closed connection returned %v", got)
	}
	if _, ok := s.RemoteState(id); !ok {
		t.Fatal("late handler on the old connection erased the current State")
	}
	s.connectionClosed(id, "conn-b")
	if _, ok := s.RemoteState(id); ok {
		t.Fatal("last disconnect left live remote State cached")
	}
	if got := s.RemoteStateCacheSnapshot().DisconnectCleared; got != 1 {
		t.Fatalf("disconnect cleanup count = %d, want 1", got)
	}
	s.connectionOpened(id, "conn-c")
	if got := s.acceptRemoteForConnection(id, remoteTestState(id, 6), "conn-c"); got != remoteStateAccepted {
		t.Fatalf("reconnected peer State admission = %v", got)
	}
	if _, ok := s.RemoteState(id); !ok {
		t.Fatal("reconnect did not repopulate the live State cache")
	}
	s.connectionClosed(id, "conn-c")
}

func TestRemoteStateCachePreservesExternalRevisionHighWater(t *testing.T) {
	s := newRemoteStateTestService()
	id := generatedStatePeer(t)
	highWater := remoteTestState(id, 9)
	s.ConfigureRemoteStateAdmission(func(candidate peer.ID, state State) bool {
		return candidate != id || state.Incarnation != highWater.Incarnation || state.Revision >= highWater.Revision
	})
	s.connectionOpened(id, "conn-a")
	if got := s.acceptRemoteForConnection(id, highWater, "conn-a"); got != remoteStateAccepted {
		t.Fatalf("high-water State admission = %v", got)
	}
	s.connectionClosed(id, "conn-a")
	s.connectionOpened(id, "conn-b")
	if got := s.acceptRemoteForConnection(id, remoteTestState(id, 8), "conn-b"); got != remoteStateStale {
		t.Fatalf("replayed older revision after disconnect returned %v", got)
	}
	if _, ok := s.RemoteState(id); ok {
		t.Fatal("older replay repopulated the live cache")
	}
	if got := s.acceptRemoteForConnection(id, highWater, "conn-b"); got != remoteStateAccepted {
		t.Fatalf("current revision reconnect admission = %v", got)
	}
	newIncarnation := remoteTestState(id, 1)
	newIncarnation.Incarnation = "new-process"
	if got := s.acceptRemoteForConnection(id, newIncarnation, "conn-b"); got != remoteStateAccepted {
		t.Fatalf("new incarnation with reset revision returned %v", got)
	}
	if got := s.RemoteStateCacheSnapshot().RevisionRejected; got != 1 {
		t.Fatalf("revision rejection counter = %d, want 1", got)
	}
}

func TestRemoteStateCacheCloneIsolation(t *testing.T) {
	s := newRemoteStateTestService()
	id := generatedStatePeer(t)
	state := remoteTestState(id, 1)
	state.Roles = []string{"peer", "bootstrap"}
	state.Reachability = &ReachabilityState{Global: "unknown", IPv4: "unknown", IPv6: "unknown", Source: "none", PublicAddresses: []string{"first"}}
	state.STUN = &STUNState{Supported: true, Candidates: []string{"candidate-a"}}
	s.ConfigureExchange(func(_ peer.ID, callbackState State) {
		callbackState.Roles[0] = "mutated-callback"
		callbackState.Reachability.PublicAddresses[0] = "mutated-callback"
		callbackState.STUN.Candidates[0] = "mutated-callback"
	}, nil, nil)
	s.connectionOpened(id, "conn-copy")
	if got := s.acceptRemoteForConnection(id, state, "conn-copy"); got != remoteStateAccepted {
		t.Fatal("valid state was rejected")
	}
	state.Roles[0] = "mutated-input"
	state.ListenAddresses = append(state.ListenAddresses, "mutated-input")
	state.Reachability.PublicAddresses[0] = "mutated-input"
	state.STUN.Candidates[0] = "mutated-input"
	got, ok := s.RemoteState(id)
	if !ok || got.Roles[0] != "peer" || len(got.ListenAddresses) != 0 || got.Reachability.PublicAddresses[0] != "first" || got.STUN.Candidates[0] != "candidate-a" {
		t.Fatalf("input/callback mutated cached state: %+v", got)
	}
	got.Roles[0] = "mutated-read"
	got.Capabilities[0] = "mutated-read"
	got.Reachability.PublicAddresses[0] = "mutated-read"
	got.STUN.Candidates[0] = "mutated-read"
	again, _ := s.RemoteState(id)
	if again.Roles[0] != "peer" || again.Capabilities[0] != "control" || again.Reachability.PublicAddresses[0] != "first" || again.STUN.Candidates[0] != "candidate-a" {
		t.Fatalf("caller mutated cached State through returned slice: %+v", again)
	}
}

func TestRemoteStateConcurrentAcceptReadLifecycleAndShutdown(t *testing.T) {
	s := newRemoteStateTestService()
	id := generatedStatePeer(t)
	s.connectionOpened(id, "anchor")
	if got := s.acceptRemoteForConnection(id, remoteTestState(id, 1), "anchor"); got != remoteStateAccepted {
		t.Fatalf("initial State admission = %v", got)
	}
	var wg sync.WaitGroup
	for worker := 0; worker < 8; worker++ {
		worker := worker
		wg.Add(1)
		go func() {
			defer wg.Done()
			for iteration := 0; iteration < 100; iteration++ {
				connectionID := fmt.Sprintf("transient-%d-%d", worker, iteration)
				s.connectionOpened(id, connectionID)
				state := remoteTestState(id, uint64(worker*100+iteration+2))
				_ = s.acceptRemoteForConnection(id, state, connectionID)
				cached, ok := s.RemoteState(id)
				if ok && len(cached.Roles) > 0 {
					cached.Roles[0] = "caller-copy"
				}
				s.connectionClosed(id, connectionID)
			}
		}()
	}
	wg.Wait()
	if _, ok := s.RemoteState(id); !ok {
		t.Fatal("closing transient connections removed State while anchor connection remained")
	}
	s.connectionClosed(id, "anchor")
	if _, ok := s.RemoteState(id); ok {
		t.Fatal("last connection did not clear remote State")
	}
	s.connectionOpened(id, "after-close")
	if got := s.acceptRemoteForConnection(id, remoteTestState(id, 1000), "after-close"); got != remoteStateAccepted {
		t.Fatalf("State before shutdown = %v", got)
	}
	s.Close()
	if got := s.RemoteStateCacheSnapshot(); got.Current != 0 || got.ShutdownCleared != 1 {
		t.Fatalf("shutdown did not clear live cache: %+v", got)
	}
	if got := s.acceptRemoteForConnection(id, remoteTestState(id, 1001), "after-close"); got != remoteStateServiceClosed {
		t.Fatalf("post-shutdown State admission = %v", got)
	}
}

func TestLegacyStateWithoutNewOptionalFields(t *testing.T) {
	key, _, err := crypto.GenerateEd25519Key(nil)
	if err != nil {
		t.Fatal(err)
	}
	id, err := peer.IDFromPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	state := State{PeerID: id.String(), Version: "0.3.1", Roles: []string{"peer"}, Revision: 1}
	if err := validateState(state, id); err != nil {
		t.Fatalf("legacy state rejected: %v", err)
	}
}

func TestSTUNCandidateValidationAndCompatibility(t *testing.T) {
	key, _, err := crypto.GenerateEd25519Key(nil)
	if err != nil {
		t.Fatal(err)
	}
	id, err := peer.IDFromPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	legacy := State{PeerID: id.String(), Version: "0.5.6", Roles: []string{"peer"}, Revision: 1}
	if err := validateState(legacy, id); err != nil {
		t.Fatalf("legacy Control State rejected: %v", err)
	}
	state := legacy
	state.STUN = &STUNState{Supported: true, Candidates: []string{"/ip4/8.8.8.8/udp/3478"}}
	if err := validateState(state, id); err != nil {
		t.Fatalf("valid STUN candidate rejected: %v", err)
	}
	state.STUN.Candidates = []string{"/ip6/2606:4700:4700::1111/udp/3478"}
	if err := validateState(state, id); err != nil {
		t.Fatalf("valid IPv6 STUN candidate rejected: %v", err)
	}
	state.STUN.Candidates = []string{"/ip6/3fff::1/udp/3478"}
	if err := validateState(state, id); err == nil {
		t.Fatal("IPv6 documentation STUN candidate accepted")
	}
	state.STUN.Candidates = []string{"/ip4/127.0.0.1/udp/3478"}
	if err := validateState(state, id); err == nil {
		t.Fatal("loopback STUN candidate accepted")
	}
	state.STUN.Candidates = make([]string, 9)
	if err := validateState(state, id); err == nil {
		t.Fatal("oversized STUN candidate list accepted")
	}
}

func TestReachabilityDeclarationValidation(t *testing.T) {
	key, _, _ := crypto.GenerateEd25519Key(nil)
	id, _ := peer.IDFromPrivateKey(key)
	otherKey, _, _ := crypto.GenerateEd25519Key(nil)
	otherID, _ := peer.IDFromPrivateKey(otherKey)
	base := ReachabilityState{Global: "public", IPv4: "public", IPv6: "unknown", Source: "autonat-v2", UpdatedAt: time.Now()}
	base.PublicAddresses = []string{"/ip4/8.8.8.8/tcp/4001/p2p/" + id.String()}
	if err := validateReachability(base, id); err != nil {
		t.Fatalf("valid public address rejected: %v", err)
	}
	for _, bad := range []ReachabilityState{
		{Global: "maybe", IPv4: "unknown", IPv6: "unknown", Source: "none"},
		{Global: "public", IPv4: "unknown", IPv6: "unknown", Source: "untrusted", PublicAddresses: base.PublicAddresses},
		{Global: "public", IPv4: "public", IPv6: "unknown", Source: "autonat-v2", PublicAddresses: []string{"/ip4/192.168.1.2/tcp/4001/p2p/" + id.String()}},
		{Global: "public", IPv4: "public", IPv6: "unknown", Source: "autonat-v2", PublicAddresses: []string{"/ip4/8.8.8.8/tcp/4001/p2p/" + otherID.String()}},
		{Global: "public", IPv4: "public", IPv6: "unknown", Source: "autonat-v2", PublicAddresses: []string{"/ip4/8.8.8.8/tcp/4001/p2p-circuit/p2p/" + id.String()}},
		{Global: "public", IPv4: "unknown", IPv6: "public", Source: "autonat-v2", PublicAddresses: []string{"/ip6/2001:2::1/tcp/4001/p2p/" + id.String()}},
		{Global: "public", IPv4: "unknown", IPv6: "public", Source: "autonat-v2", PublicAddresses: []string{"/ip6/3fff::1/tcp/4001/p2p/" + id.String()}},
	} {
		if err := validateReachability(bad, id); err == nil {
			t.Fatalf("invalid declaration accepted: %+v", bad)
		}
	}
}

func TestEndpointObservationValidationBindsIdentityTransportAndFreshness(t *testing.T) {
	observerKey, _, err := crypto.GenerateEd25519Key(nil)
	if err != nil {
		t.Fatal(err)
	}
	observer, err := peer.IDFromPrivateKey(observerKey)
	if err != nil {
		t.Fatal(err)
	}
	subjectKey, _, err := crypto.GenerateEd25519Key(nil)
	if err != nil {
		t.Fatal(err)
	}
	subject, err := peer.IDFromPrivateKey(subjectKey)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	requestID := "00000000000000000000000000000001"
	base := EndpointObservation{
		RequestID: requestID, ObserverPeerID: observer.String(), SubjectPeerID: subject.String(),
		ObservedMultiaddr: "/ip4/127.0.0.1/tcp/4001", Transport: "tcp", AddressFamily: "ipv4",
		ConnectionDirection: "outbound", ConnectionType: "direct", ObservedAt: now,
	}
	if err := validateEndpointObservation(base, requestID, observer, subject, now); err != nil {
		t.Fatalf("valid local direct observation rejected: %v", err)
	}
	for name, mutate := range map[string]func(*EndpointObservation){
		"observer mismatch":   func(v *EndpointObservation) { v.ObserverPeerID = subject.String() },
		"subject mismatch":    func(v *EndpointObservation) { v.SubjectPeerID = observer.String() },
		"relay path":          func(v *EndpointObservation) { v.ObservedMultiaddr = "/ip4/127.0.0.1/tcp/4001/p2p-circuit" },
		"wrong family":        func(v *EndpointObservation) { v.AddressFamily = "ipv6" },
		"wrong transport":     func(v *EndpointObservation) { v.Transport = "quic-v1" },
		"zero listening port": func(v *EndpointObservation) { v.ObservedMultiaddr = "/ip4/127.0.0.1/tcp/0" },
		"stale":               func(v *EndpointObservation) { v.ObservedAt = now.Add(-endpointObservationTTL - time.Second) },
		"unknown direction":   func(v *EndpointObservation) { v.ConnectionDirection = "unknown" },
	} {
		t.Run(name, func(t *testing.T) {
			value := base
			mutate(&value)
			if err := validateEndpointObservation(value, requestID, observer, subject, now); err == nil {
				t.Fatal("invalid endpoint observation was accepted")
			}
		})
	}
}

func TestEndpointObservationErrorCodesAreBounded(t *testing.T) {
	for _, reason := range []string{"not-direct", "unsupported-transport", "non-literal-endpoint", "unknown-connection-direction", "invalid-endpoint", "busy"} {
		if !validObservationError(reason) {
			t.Errorf("known observation error %q rejected", reason)
		}
	}
	for _, reason := range []string{"", "anything", strings.Repeat("x", MaxMessageSize)} {
		if validObservationError(reason) {
			t.Errorf("unbounded observation error %q accepted", reason)
		}
	}
}

func TestEndpointObservationRequestRateLimitAndReplay(t *testing.T) {
	key, _, err := crypto.GenerateEd25519Key(nil)
	if err != nil {
		t.Fatal(err)
	}
	id, err := peer.IDFromPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	service := &Service{observationLimits: make(map[peer.ID]observationWindow)}
	now := time.Now()
	first := "00000000000000000000000000000001"
	second := "00000000000000000000000000000002"
	if !service.allowObservationRequestAt(id, first, now) {
		t.Fatal("initial request was rejected")
	}
	if service.allowObservationRequestAt(id, first, now.Add(observationRequestCooldown+time.Second)) {
		t.Fatal("replayed request ID was accepted")
	}
	if !service.allowObservationRequestAt(id, second, now.Add(observationRequestCooldown+time.Second)) {
		t.Fatal("fresh request after cooldown was rejected")
	}
	third := "00000000000000000000000000000003"
	if service.allowObservationRequestAt(id, third, now.Add(observationRequestCooldown+2*time.Second)) {
		t.Fatal("per-peer observation cooldown was not enforced")
	}
}
