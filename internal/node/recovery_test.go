package node

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/libp2p/go-libp2p/core/crypto"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/libp2p/go-libp2p/p2p/net/swarm"
	"github.com/multiformats/go-multiaddr"
	"github.com/pornaul/pornaul/internal/coordination"
)

func TestUsableRecordAddressesChecksIdentityScopeAndAge(t *testing.T) {
	now := time.Now()
	id, other := registryTestID(t), registryTestID(t)
	record := PeerRecord{PeerID: id, LastSeen: now, Addresses: []string{
		"/ip4/127.0.0.1/tcp/4101/p2p/" + id,
		"/ip4/127.0.0.1/tcp/4102/p2p/" + other,
		"/ip4/0.0.0.0/tcp/4103",
		"/ip4/192.168.1.4/tcp/0",
	}}
	record.AddressesObservedAt = now
	addresses := usableRecordAddresses(record, now)
	if len(addresses) != 1 || addresses[0].String() != "/ip4/127.0.0.1/tcp/4101" {
		t.Fatalf("usable addresses = %v", addresses)
	}
	record.LastSeen = now
	record.AddressesObservedAt = now.Add(-peerLifetime - time.Second)
	if len(usableRecordAddresses(record, now)) != 0 {
		t.Fatal("expired addresses remained dialable")
	}
}

func TestUsableRecordAddressesRetainsSupportedTransportFallbacks(t *testing.T) {
	now := time.Now()
	id := registryTestID(t)
	record := PeerRecord{
		PeerID: id, Source: "configuration", LastSeen: now, AddressesObservedAt: now,
		Addresses: []string{
			"/ip4/8.8.4.1/udp/4101", // UDP without a supported libp2p transport.
			"/ip4/8.8.4.2/tcp/4102",
			"/ip6/2606:4700:4700::1111/udp/4103/quic-v1",
			"/ip4/8.8.4.3/udp/4104/webrtc-direct/certhash/uEiAsGPzpiPGQzSlVHRXrUCT5EkTV7YFrV4VZ3hpEKTd_zg/p2p/" + id,
		},
	}
	addresses := usableRecordAddresses(record, now)
	got := make(map[string]bool, len(addresses))
	for _, address := range addresses {
		got[address.String()] = true
	}
	if got["/ip4/8.8.4.1/udp/4101"] || !got["/ip4/8.8.4.2/tcp/4102"] ||
		!got["/ip6/2606:4700:4700::1111/udp/4103/quic-v1"] ||
		!got["/ip4/8.8.4.3/udp/4104/webrtc-direct/certhash/uEiAsGPzpiPGQzSlVHRXrUCT5EkTV7YFrV4VZ3hpEKTd_zg"] {
		t.Fatalf("supported TCP/QUIC/WebRTC fallbacks after unsupported UDP hint = %v", addresses)
	}
}

func TestUsableRecordAddressesReservesCapacityForCurrentAlternatives(t *testing.T) {
	now := time.Now()
	id := registryTestID(t)
	current := []string{
		"/ip4/8.8.8.1/tcp/4101", "/ip4/8.8.8.2/tcp/4102",
		"/ip4/8.8.4.1/udp/4103/quic-v1", "/ip4/8.8.4.2/udp/4104/quic-v1",
		"/ip6/2001:4860:4860::8888/tcp/4105", "/ip6/2001:4860:4860::8844/tcp/4106",
		"/ip6/2001:4860:4860::8888/udp/4107/quic-v1", "/ip6/2001:4860:4860::8844/udp/4108/quic-v1",
	}
	successful := make([]SuccessfulPeerAddress, 8)
	for i := range successful {
		successful[i] = SuccessfulPeerAddress{Address: fmt.Sprintf("/ip4/9.9.9.%d/tcp/%d", i+1, 4200+i), LastSuccessful: now.Add(-time.Duration(i) * time.Minute)}
	}
	record := PeerRecord{PeerID: id, Addresses: current, AddressesObservedAt: now, LastSuccessfulAddresses: successful}
	got := usableRecordAddresses(record, now)
	if len(got) != recoveryMaxAddressesPerPeer {
		t.Fatalf("recovery address bound was not applied: %v", got)
	}
	currentCount, hasV6, hasQUIC := 0, false, false
	for _, address := range got {
		if strings.Contains(address.String(), "/8.8.") || strings.Contains(address.String(), "/2001:") {
			currentCount++
		}
		hasV6 = hasV6 || strings.Contains(address.String(), "/ip6/")
		hasQUIC = hasQUIC || strings.Contains(address.String(), "/quic-v1")
	}
	if currentCount < recoveryMaxAddressesPerPeer/2 || !hasV6 || !hasQUIC {
		t.Fatalf("recent history crowded out current family/transport alternatives: %v", got)
	}
}

func TestAddressFreshnessUsesSeparateBoundedTimestamp(t *testing.T) {
	now := time.Now()
	id := registryTestID(t)
	address := "/ip4/8.8.8.8/tcp/4100"
	ages := []struct {
		age time.Duration
		ok  bool
	}{
		{10 * time.Minute, true},
		{30 * time.Minute, true},
		{time.Hour, true},
		{24 * time.Hour, true},
		{peerLifetime, true},
		{peerLifetime + time.Second, false},
		{14 * 24 * time.Hour, false},
		{21 * 24 * time.Hour, false},
	}
	for _, test := range ages {
		record := PeerRecord{
			PeerID: id, LastSeen: now, AddressesObservedAt: now.Add(-test.age),
			Addresses: []string{address},
		}
		got := len(usableRecordAddresses(record, now)) > 0
		if got != test.ok {
			t.Errorf("address age %s: usable=%t, want %t", test.age, got, test.ok)
		}
	}
	// The independently timestamped authenticated endpoint remains usable for
	// its existing shorter lifetime even if general peer metadata is older.
	record := PeerRecord{
		PeerID: id, LastSeen: now.Add(-21 * 24 * time.Hour),
		LastSuccessfulAddresses: []SuccessfulPeerAddress{{Address: address, LastSuccessful: now.Add(-time.Hour)}},
	}
	if got := len(usableRecordAddresses(record, now)); got != 1 {
		t.Fatalf("recent authenticated endpoint was coupled to old peer metadata: got %d addresses", got)
	}
	record.LastSuccessfulAddresses[0].LastSuccessful = now.Add(-successfulAddressLifetime - time.Second)
	if got := len(usableRecordAddresses(record, now)); got != 0 {
		t.Fatalf("expired authenticated endpoint remained usable: got %d addresses", got)
	}
}

func TestHistoricalPeerWithRecentSuccessfulConnectionRemainsRecoveryCandidate(t *testing.T) {
	now := time.Now()
	addressed := PeerRecord{
		PeerID:        registryTestID(t),
		Source:        "connection",
		Confidence:    "historical",
		LastSeen:      now.Add(-time.Hour),
		LastConnected: now.Add(-time.Hour),
	}
	if !historicalRecoveryEligible(addressed, now) {
		t.Fatal("recent previously connected peer should be retried even while another peer is connected")
	}
	addressed.LastConnected = now.Add(-recoveryHistoryLifetime - time.Second)
	if historicalRecoveryEligible(addressed, now) {
		t.Fatal("expired historical recovery candidate remained eligible")
	}
	addressed.Source = "configuration"
	if !historicalRecoveryEligible(addressed, now) {
		t.Fatal("explicitly configured entry point should remain eligible")
	}
	addressed.Source = "connection"
	addressed.LastConnected = time.Time{}
	if historicalRecoveryEligible(addressed, now) {
		t.Fatal("third-party historic hint without a successful connection should not be dialed automatically")
	}
}

func TestHistoricalDirectEndpointRemainsBoundedRecoveryHint(t *testing.T) {
	now := time.Now()
	peerID := registryTestID(t)
	address := "/ip4/8.8.8.8/tcp/4100"
	record := PeerRecord{
		PeerID: peerID, Source: peerID, Confidence: "historical",
		LastSeen: now.Add(-6 * 24 * time.Hour), AddressesObservedAt: now.Add(-6 * 24 * time.Hour),
		LastConnected: now.Add(-6 * 24 * time.Hour), Addresses: []string{address},
	}
	if !historicalRecoveryEligible(record, now) || len(usableRecordAddresses(record, now)) != 1 {
		t.Fatal("a previously authenticated endpoint inside the existing seven-day address policy was not retained as a bounded hint")
	}
	record.AddressesObservedAt = now.Add(-peerLifetime - time.Second)
	if historicalRecoveryEligible(record, now) || len(usableRecordAddresses(record, now)) != 0 {
		t.Fatal("an endpoint past its address lifetime remained dialable")
	}
	record.AddressesObservedAt = now.Add(-time.Hour)
	record.LastConnected = time.Time{}
	if historicalRecoveryEligible(record, now) {
		t.Fatal("authenticated state without a successful local connection became a recovery entry point")
	}
}

func TestColdLookupSelectionRotatesAcrossHistoricalPeers(t *testing.T) {
	now := time.Now()
	records := make([]PeerRecord, 18)
	lastLookup := make(map[string]time.Time, len(records))
	queried := make(map[string]struct{}, maxColdLookupCandidates)
	for i := range records {
		records[i] = PeerRecord{
			PeerID: registryTestID(t), LastSeen: now.Add(-21 * 24 * time.Hour),
			LastConnected: now.Add(-21 * 24 * time.Hour),
		}
		if i < maxColdLookupCandidates {
			lastLookup[records[i].PeerID] = now
			queried[records[i].PeerID] = struct{}{}
		}
	}
	orderColdLookupCandidates(records, lastLookup)
	for i := 0; i < maxColdLookupCandidates; i++ {
		if _, seen := queried[records[i].PeerID]; seen {
			t.Fatalf("previously queried peer %s was selected ahead of never-queried history", records[i].PeerID)
		}
	}
	if len(records) < maxColdLookupCandidates {
		t.Fatal("test setup did not include the bounded lookup batch")
	}
}

func TestRecoveryCandidateRankingPrioritizesFreshEvidenceAndRotatesHistory(t *testing.T) {
	now := time.Now()
	newCandidate := func(record PeerRecord, relay bool, retry retryState) recoveryCandidate {
		t.Helper()
		id, err := peer.Decode(record.PeerID)
		if err != nil {
			t.Fatal(err)
		}
		return makeRecoveryCandidate(record, id, []multiaddr.Multiaddr{multiaddr.StringCast("/ip4/8.8.8.8/tcp/4001")}, relay, retry, now)
	}

	manualID, freshID, previousID, relayID := registryTestID(t), registryTestID(t), registryTestID(t), registryTestID(t)
	manual := newCandidate(PeerRecord{PeerID: manualID, Source: "manual", Confidence: "historical", LastSeen: now.Add(-time.Hour)}, false, retryState{})
	fresh := newCandidate(PeerRecord{PeerID: freshID, Source: freshID, Confidence: "direct", AddressesObservedAt: now, LastSeen: now}, false, retryState{})
	previous := newCandidate(PeerRecord{PeerID: previousID, Source: "connection", Confidence: "historical", LastSeen: now.Add(-time.Hour), LastSuccessfulAddresses: []SuccessfulPeerAddress{{Address: "/ip4/8.8.8.8/tcp/4001", LastSuccessful: now.Add(-time.Hour)}}}, false, retryState{})
	relay := newCandidate(PeerRecord{PeerID: relayID, Source: "connection", Confidence: "historical", LastSeen: now, RoutingAddressHints: []PeerAddressHint{{Address: "/ip4/8.8.8.8/tcp/4001", Source: "control-relay", Received: now, Expires: now.Add(time.Minute)}}}, true, retryState{})

	// A full historical profile set must not crowd out a peer with current
	// authenticated state. Old entries remain ordered and therefore reachable
	// by subsequent attempts instead of being permanently discarded.
	candidates := []recoveryCandidate{previous, relay, manual, fresh}
	for i := 0; i < 64; i++ {
		id := registryTestID(t)
		stale := newCandidate(PeerRecord{PeerID: id, Source: "connection", Confidence: "historical", LastSeen: now.Add(-time.Duration(i+1) * time.Hour), LastConnected: now.Add(-time.Duration(i+1) * time.Hour), AddressesObservedAt: now.Add(-6 * 24 * time.Hour)}, false, retryState{})
		candidates = append(candidates, stale)
	}
	sortRecoveryCandidates(candidates)
	if candidates[0].id.String() != manualID || candidates[1].id.String() != freshID || candidates[2].id.String() != previousID || candidates[3].id.String() != relayID {
		t.Fatalf("recovery evidence order = [%s %s %s %s], want explicit, fresh authenticated, recent success, fresh relay", candidates[0].id, candidates[1].id, candidates[2].id, candidates[3].id)
	}

	oldestID, recentID, unseenID := registryTestID(t), registryTestID(t), registryTestID(t)
	fair := []recoveryCandidate{
		newCandidate(PeerRecord{PeerID: recentID, Source: "connection", Confidence: "historical", LastSeen: now.Add(-time.Hour)}, false, retryState{lastAttemptAt: now.Add(-time.Minute)}),
		newCandidate(PeerRecord{PeerID: oldestID, Source: "connection", Confidence: "historical", LastSeen: now.Add(-time.Hour)}, false, retryState{lastAttemptAt: now.Add(-20 * time.Minute)}),
		newCandidate(PeerRecord{PeerID: unseenID, Source: "connection", Confidence: "historical", LastSeen: now.Add(-time.Hour)}, false, retryState{}),
	}
	sortRecoveryCandidates(fair)
	if fair[0].id.String() != unseenID || fair[1].id.String() != oldestID || fair[2].id.String() != recentID {
		t.Fatalf("retry fairness order = [%s %s %s], want unattempted then oldest attempt", fair[0].id, fair[1].id, fair[2].id)
	}
}

func TestRecoveryPathRankRequiresFreshPeerSpecificAuthenticatedEndpoint(t *testing.T) {
	target, err := peer.Decode(registryTestID(t))
	if err != nil {
		t.Fatal(err)
	}
	other, err := peer.Decode(registryTestID(t))
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	address := multiaddr.StringCast("/ip4/203.0.113.12/udp/51100/quic-v1")
	candidate := recoveryCandidate{id: target, info: peer.AddrInfo{ID: target, Addrs: []multiaddr.Multiaddr{address}}}
	evidence := PeerConnectivityEvidence{
		PeerID: target.String(), EvidenceType: "connection-path", Transport: "quic-v1", AddressFamily: "ipv4",
		RemoteEndpoint: address.String(), SocketID: "shared-udp-0", SocketGeneration: 4,
		SocketProvenance: "shared-quic-udp-listener", NetworkGeneration: 7,
		Source: "libp2p-connection-event", Direction: "outbound", ObservedAt: now.Add(-time.Second),
		AuthenticatedConnection: true, ConnectionType: "direct", Outcome: "authenticated-connection-success",
	}
	sockets := map[string]uint64{"shared-udp-0": 4}
	if rank, at := recoveryCandidatePathRank(candidate, []PeerConnectivityEvidence{evidence}, now, 7, sockets); rank != 4 || !at.Equal(evidence.ObservedAt) {
		t.Fatalf("fresh matching outbound path rank = %d at %s, want rank 4 at %s", rank, at, evidence.ObservedAt)
	}

	cases := []struct {
		name     string
		mutate   func(*PeerConnectivityEvidence)
		gen      uint64
		sockets  map[string]uint64
		wantRank uint8
	}{
		{name: "different peer", mutate: func(item *PeerConnectivityEvidence) { item.PeerID = other.String() }},
		{name: "different endpoint", mutate: func(item *PeerConnectivityEvidence) { item.RemoteEndpoint = "/ip4/203.0.113.13/udp/51100/quic-v1" }},
		{name: "different transport", mutate: func(item *PeerConnectivityEvidence) { item.Transport = "tcp" }},
		{name: "different family", mutate: func(item *PeerConnectivityEvidence) { item.AddressFamily = "ipv6" }},
		{name: "unauthenticated", mutate: func(item *PeerConnectivityEvidence) { item.AuthenticatedConnection = false }},
		{name: "relay path", mutate: func(item *PeerConnectivityEvidence) { item.ConnectionType = "relay" }},
		{name: "unattributed failed attempt", mutate: func(item *PeerConnectivityEvidence) {
			item.EvidenceType, item.Outcome, item.RemoteEndpoint = "recovery-attempt", "attempt-failed", ""
		}},
		{name: "stale network generation", gen: 8},
		{name: "stale socket generation", sockets: map[string]uint64{"shared-udp-0": 5}},
		{name: "expired", mutate: func(item *PeerConnectivityEvidence) {
			item.ObservedAt = now.Add(-peerConnectivityEvidenceTTL - time.Second)
		}},
		{name: "future timestamp", mutate: func(item *PeerConnectivityEvidence) { item.ObservedAt = now.Add(time.Second) }},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			item := evidence
			if test.mutate != nil {
				test.mutate(&item)
			}
			generation := test.gen
			if generation == 0 {
				generation = 7
			}
			activeSockets := test.sockets
			if activeSockets == nil {
				activeSockets = sockets
			}
			if rank, _ := recoveryCandidatePathRank(candidate, []PeerConnectivityEvidence{item}, now, generation, activeSockets); rank != test.wantRank {
				t.Fatalf("path rank = %d, want %d", rank, test.wantRank)
			}
		})
	}
	if rank, _ := recoveryCandidatePathRank(candidate, []PeerConnectivityEvidence{{
		PeerID: target.String(), EvidenceType: "connection-path", Transport: "quic-v1", AddressFamily: "ipv4",
		RemoteEndpoint: address.String(), NetworkGeneration: 7, ObservedAt: now.Add(-time.Second),
		AuthenticatedConnection: true, ConnectionType: "direct", Outcome: "authenticated-connection-success", Direction: "inbound",
	}}, now, 7, sockets); rank != 1 {
		t.Fatalf("current inbound path without socket provenance rank = %d, want 1", rank)
	}
}

func TestRecoveryCandidateRankingUsesFreshPathWithoutBreakingFairnessOrRelayFallback(t *testing.T) {
	first, err := peer.Decode(registryTestID(t))
	if err != nil {
		t.Fatal(err)
	}
	second, err := peer.Decode(registryTestID(t))
	if err != nil {
		t.Fatal(err)
	}
	relayOnly, err := peer.Decode(registryTestID(t))
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	candidates := []recoveryCandidate{
		{id: second, priority: 2, directPath: true},
		{id: relayOnly, priority: 2, relayPath: true},
		{id: first, priority: 2, directPath: true, pathRank: 4, pathRankAt: now},
	}
	sortRecoveryCandidates(candidates)
	if candidates[0].id != first || candidates[1].id != second || candidates[2].id != relayOnly {
		t.Fatalf("adaptive candidate order = [%s %s %s], want fresh direct evidence, other direct candidate, relay-only fallback", candidates[0].id, candidates[1].id, candidates[2].id)
	}

	// An earlier attempt remains an input to the existing fair scheduler; a
	// stronger path score cannot monopolize each retry turn or remove a peer.
	candidates[0].lastAttempt = now.Add(-time.Minute)
	candidates[1].lastAttempt = time.Time{}
	sortRecoveryCandidates(candidates)
	if len(candidates) != 3 || candidates[0].id != second || !slices.ContainsFunc(candidates, func(candidate recoveryCandidate) bool { return candidate.id == first }) {
		t.Fatalf("retry fairness discarded or starved an eligible candidate: %+v", candidates)
	}
}

func TestRecoverySuccessfulEndpointHistoryUsesBoundedAge(t *testing.T) {
	now := time.Now()
	id, err := peer.Decode(registryTestID(t))
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name string
		age  time.Duration
		want uint8
	}{
		{name: "five minutes", age: 5 * time.Minute, want: 2},
		{name: "one hour", age: time.Hour, want: 2},
		{name: "twenty four hours", age: 24 * time.Hour, want: 2},
		{name: "past lifetime", age: 24*time.Hour + time.Second, want: 4},
	} {
		t.Run(test.name, func(t *testing.T) {
			record := PeerRecord{PeerID: id.String(), Source: "connection", Confidence: "historical", LastSuccessfulAddresses: []SuccessfulPeerAddress{{Address: "/ip4/8.8.8.8/tcp/4001", LastSuccessful: now.Add(-test.age)}}}
			candidate := makeRecoveryCandidate(record, id, []multiaddr.Multiaddr{multiaddr.StringCast("/ip4/8.8.8.8/tcp/4001")}, false, retryState{}, now)
			if candidate.priority != test.want {
				t.Fatalf("priority for successful endpoint age %s = %d, want %d", test.age, candidate.priority, test.want)
			}
		})
	}
}

func TestRecoveryFailureClassificationUsesNativeLibp2pCauses(t *testing.T) {
	tests := []struct {
		err  error
		want string
	}{
		{swarm.ErrDialBackoff, "libp2p dial backoff"},
		{swarm.ErrDialRefusedBlackHole, "libp2p UDP black-hole suppression"},
		{swarm.ErrNoAddresses, "no usable endpoint"},
		{context.DeadlineExceeded, "connection attempt timed out"},
		{errors.New("coordinator is not connected to target"), "coordinator unavailable for target"},
		{errors.New("connection refused"), "connection attempt failed"},
	}
	for _, test := range tests {
		if got := recoveryFailureClass(test.err); got != test.want {
			t.Errorf("recoveryFailureClass(%v) = %q, want %q", test.err, got, test.want)
		}
	}
}

func TestRecoveryUnavailableReasonSeparatesUnknownStaleAndPolicyRejected(t *testing.T) {
	now := time.Now()
	local := registryTestID(t)
	registry := newRegistry(local)
	n := &Node{registry: registry, recoveryPolicy: &recoveryAddressPolicy{}}
	if class, _ := n.recoveryUnavailableReason(now); class != "no known peers" {
		t.Fatalf("empty registry class = %q, want no known peers", class)
	}
	staleID := registryTestID(t)
	registry.mu.Lock()
	registry.peers[staleID] = PeerRecord{PeerID: staleID, Source: "connection", Confidence: "historical", LastSeen: now, AddressesObservedAt: now.Add(-peerLifetime - time.Hour), Addresses: []string{"/ip4/8.8.8.8/tcp/4001"}}
	registry.mu.Unlock()
	if class, _ := n.recoveryUnavailableReason(now); class != "stale endpoint" {
		t.Fatalf("stale registry class = %q, want stale endpoint", class)
	}

	privateID := registryTestID(t)
	registry.mu.Lock()
	registry.peers[privateID] = PeerRecord{PeerID: privateID, Source: "gossip", Confidence: "indirect", LastSeen: now, AddressesObservedAt: now, Addresses: []string{"/ip4/10.249.248.247/tcp/4001"}}
	registry.mu.Unlock()
	if class, _ := n.recoveryUnavailableReason(now); class != "address rejected by recovery policy" {
		t.Fatalf("policy-rejected registry class = %q, want address rejected by recovery policy", class)
	}
}

func TestHistoricalPeerHintFromAuthenticatedNeighborRemainsEntryPointCandidate(t *testing.T) {
	now := time.Now()
	target, source := registryTestID(t), registryTestID(t)
	record := PeerRecord{
		PeerID: target, Source: source, Confidence: "historical",
		LastSeen:  now.Add(-time.Hour),
		Addresses: []string{"/ip4/8.8.8.8/tcp/4001"},
	}
	if !historicalRecoveryEligible(record, now) {
		t.Fatal("fresh peer hint from an authenticated neighbor was not eligible after restart")
	}
	record.LastSeen = now.Add(-recoveryHistoryLifetime - time.Second)
	if historicalRecoveryEligible(record, now) {
		t.Fatal("expired peer hint remained eligible after restart")
	}
	record.LastSeen = now.Add(-time.Minute)
	record.Source = target
	if historicalRecoveryEligible(record, now) {
		t.Fatal("self-sourced historical state without a successful connection was treated as an entry point")
	}
	record.Source = "dht-peer-routing"
	if historicalRecoveryEligible(record, now) {
		t.Fatal("invalid source without a separately validated routing hint was eligible")
	}
}

func TestRecoveryAddressPolicyUsesProvenanceAndKeepsExplicitLANPaths(t *testing.T) {
	now := time.Now()
	id := registryTestID(t)
	physical := []interfacePrefix{{prefix: netip.MustParsePrefix("192.168.10.0/24"), virtual: false}}
	virtual := []interfacePrefix{{prefix: netip.MustParsePrefix("172.17.0.0/16"), virtual: true}}
	address := func(raw string) multiaddr.Multiaddr { return multiaddr.StringCast(raw) }
	lan := address("/ip4/192.168.10.25/tcp/4001")
	loopback := address("/ip4/127.0.0.1/tcp/4001")
	otherLoopback := address("/ip4/127.0.0.2/tcp/4001")
	public := address("/ip4/8.8.8.8/tcp/4001")
	documentation := address("/ip4/203.0.113.20/tcp/4001")
	publicIPv6 := address("/ip6/2606:4700:4700::1111/tcp/4001")
	documentationIPv6 := address("/ip6/2001:db8::20/tcp/4001")
	shared := address("/ip4/100.64.10.2/tcp/4001")
	container := address("/ip4/172.17.0.5/tcp/4001")
	dnsHint := address("/dns4/peer.example/tcp/4001")

	indirect := PeerRecord{PeerID: id, Source: "dht", Confidence: "indirect", LastSeen: now}
	if recoveryAddressAllowed(indirect, lan, now, false, physical) {
		t.Fatal("a third-party private hint was accepted based only on subnet overlap")
	}
	if !recoveryAddressAllowed(indirect, public, now, false, nil) {
		t.Fatal("a public dial hint was unexpectedly rejected")
	}
	if recoveryAddressAllowed(indirect, documentation, now, false, nil) {
		t.Fatal("a documentation-only address was accepted as public")
	}
	if !recoveryAddressAllowed(indirect, publicIPv6, now, false, nil) {
		t.Fatal("a public IPv6 dial hint was unexpectedly rejected")
	}
	if recoveryAddressAllowed(indirect, documentationIPv6, now, false, nil) {
		t.Fatal("an IPv6 documentation-only address was accepted as public")
	}
	if recoveryAddressAllowed(indirect, shared, now, false, nil) {
		t.Fatal("a shared-address-space hint was accepted as public")
	}
	if recoveryAddressAllowed(indirect, dnsHint, now, false, nil) {
		t.Fatal("an indirect DNS hint was accepted without a public-address check")
	}
	if recoveryAddressAllowed(indirect, otherLoopback, now, true, nil) {
		t.Fatal("diagnostic mode accepted a loopback other than 127.0.0.1")
	}
	if !recoveryAddressAllowed(indirect, loopback, now, true, nil) {
		t.Fatal("diagnostic mode rejected the explicit localhost address")
	}
	if !recoveryAddressAllowed(indirect, lan, now, true, physical) {
		t.Fatal("diagnostic mode rejected a private candidate on a local physical interface")
	}
	if recoveryAddressAllowed(indirect, lan, now, true, nil) {
		t.Fatal("diagnostic mode accepted a private candidate without local interface scope")
	}
	if recoveryAddressAllowed(indirect, container, now, false, virtual) {
		t.Fatal("an address overlapping a local container subnet was accepted")
	}

	direct := PeerRecord{PeerID: id, Source: id, Confidence: "direct", LastSeen: now}
	if !recoveryAddressAllowed(direct, lan, now, false, physical) {
		t.Fatal("fresh authenticated peer state should retain a LAN candidate")
	}
	direct.LastSeen = now.Add(-coordinatorStateFreshness - time.Second)
	if recoveryAddressAllowed(direct, lan, now, false, physical) {
		t.Fatal("stale authenticated state should not authorize an unverified LAN hint")
	}
	direct.LastSeen = now
	direct.LastSuccessfulAddresses = []SuccessfulPeerAddress{{Address: lan.String(), LastSuccessful: now.Add(-time.Hour)}}
	direct.Confidence = "historical"
	if !recoveryAddressAllowed(direct, lan, now, false, nil) {
		t.Fatal("recent authenticated success should retain the LAN endpoint")
	}
	configured := PeerRecord{PeerID: id, Source: "configuration", Confidence: "indirect"}
	if !recoveryAddressAllowed(configured, lan, now, false, nil) {
		t.Fatal("explicitly configured LAN endpoint should remain usable")
	}
	if !recoveryAddressAllowed(configured, dnsHint, now, false, nil) {
		t.Fatal("explicitly configured DNS endpoint should remain usable")
	}
}

func TestManualDialAddressAllowanceIsPeerScopedAndTemporary(t *testing.T) {
	first, err := peer.Decode(registryTestID(t))
	if err != nil {
		t.Fatal(err)
	}
	second, err := peer.Decode(registryTestID(t))
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	r := newRegistry(registryTestID(t))
	r.mu.Lock()
	r.peers[first.String()] = PeerRecord{PeerID: first.String(), Source: "dht", Confidence: "indirect", LastSeen: now}
	r.peers[second.String()] = PeerRecord{PeerID: second.String(), Source: "dht", Confidence: "indirect", LastSeen: now}
	r.mu.Unlock()
	policy := &recoveryAddressPolicy{}
	policy.setRegistry(r)
	address := multiaddr.StringCast("/ip4/10.254.253.252/tcp/4001")
	if policy.InterceptAddrDial(first, address) {
		t.Fatal("untrusted private hint was allowed before explicit connect")
	}
	release := policy.authorizeManualDial(first, []multiaddr.Multiaddr{address})
	if !policy.InterceptAddrDial(first, address) {
		t.Fatal("explicit connect did not temporarily allow the selected peer address")
	}
	if policy.InterceptAddrDial(second, address) {
		t.Fatal("manual allowance leaked to another Peer ID")
	}
	release()
	if policy.InterceptAddrDial(first, address) {
		t.Fatal("manual allowance remained after the connection attempt ended")
	}
}

func TestRecoveryNewAddressExpeditesPeerBackoffOncePerCooldown(t *testing.T) {
	now := time.Now()
	old := multiaddr.StringCast("/ip4/8.8.8.8/udp/4001/quic-v1")
	newAddress := multiaddr.StringCast("/ip4/9.9.9.9/udp/4002/quic-v1")
	state := retryState{
		failures:             6,
		next:                 now.Add(time.Minute),
		lastAttemptAt:        now.Add(-time.Minute),
		lastAttemptAddresses: recoveryAddressStrings([]multiaddr.Multiaddr{old}),
	}
	if !expediteRecoveryForNewAddress(&state, []multiaddr.Multiaddr{old, newAddress}, now) {
		t.Fatal("new endpoint did not make a backed-off peer eligible")
	}
	if !state.next.Equal(now) || state.failures != 6 {
		t.Fatalf("expedite state = %+v; next should be now and failure count preserved", state)
	}
	if expediteRecoveryForNewAddress(&state, []multiaddr.Multiaddr{old, newAddress}, now.Add(time.Second)) {
		t.Fatal("same endpoint set repeatedly expedited recovery")
	}
	secondAddress := multiaddr.StringCast("/ip4/1.1.1.1/udp/4003/quic-v1")
	state.next = now.Add(time.Minute)
	if !expediteRecoveryForNewAddress(&state, []multiaddr.Multiaddr{old, newAddress, secondAddress}, now.Add(2*time.Second)) {
		t.Fatal("another new endpoint did not schedule an expedited attempt")
	}
	if want := now.Add(recoveryNewAddressCooldown); !state.next.Equal(want) {
		t.Fatalf("cooldown next attempt = %s, want %s", state.next, want)
	}
}

func TestNetworkChangeWakesOnlyExistingRecoveryRetriesWithCooldown(t *testing.T) {
	first, second, untouched := registryTestID(t), registryTestID(t), registryTestID(t)
	firstID, err := peer.Decode(first)
	if err != nil {
		t.Fatal(err)
	}
	secondID, err := peer.Decode(second)
	if err != nil {
		t.Fatal(err)
	}
	untouchedID, err := peer.Decode(untouched)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	n := &Node{
		retries: map[peer.ID]retryState{
			firstID:     {failures: 5, next: now.Add(time.Minute), lastAttemptAt: now.Add(-time.Minute)},
			secondID:    {failures: 7, next: now.Add(time.Minute), lastAttemptAt: now.Add(-time.Minute), lastHintWake: now.Add(-5 * time.Second)},
			untouchedID: {failures: 2, next: now.Add(time.Minute)},
		},
		recoveryWake: make(chan struct{}, 1),
	}
	n.wakeRecoveryAfterNetworkChange(now)
	if got := n.retries[firstID]; !got.next.Equal(now) || got.failures != 5 {
		t.Fatalf("eligible retry was not accelerated without resetting backoff: %+v", got)
	}
	if got := n.retries[secondID]; !got.next.Equal(now.Add(10*time.Second)) || got.failures != 7 {
		t.Fatalf("recent hint cooldown was not respected: %+v", got)
	}
	if got := n.retries[untouchedID]; !got.next.Equal(now.Add(time.Minute)) || got.failures != 2 {
		t.Fatalf("retry with no previous attempt was changed: %+v", got)
	}
	select {
	case <-n.recoveryWake:
	default:
		t.Fatal("existing Recovery worker was not notified")
	}
}

func TestRecoveryDialsNewConfiguredEndpointDuringPeerBackoff(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	newNode := func() *Node {
		t.Helper()
		key, _, err := crypto.GenerateEd25519Key(nil)
		if err != nil {
			t.Fatal(err)
		}
		n, err := StartWithOptions(ctx, key, Options{ListenAddresses: []string{"/ip4/127.0.0.1/tcp/0"}, DisableHolePunching: true})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = n.Close() })
		return n
	}
	local, remote := newNode(), newNode()
	peerID := remote.host.ID()
	oldBase := multiaddr.StringCast("/ip4/127.0.0.1/tcp/1")
	oldHint := oldBase.Encapsulate(multiaddr.StringCast("/p2p/" + peerID.String()))
	newHints, err := peer.AddrInfoToP2pAddrs(&peer.AddrInfo{ID: peerID, Addrs: remote.host.Addrs()})
	if err != nil || len(newHints) == 0 {
		t.Fatalf("build fresh address hint: addresses=%v err=%v", newHints, err)
	}
	if !local.registry.addConfiguredEntry(peerID.String(), []string{oldHint.String()}, time.Now()) {
		t.Fatal("could not install initial recovery hint")
	}
	local.recoveryMu.Lock()
	local.retries[peerID] = retryState{
		failures:             5,
		next:                 time.Now().Add(time.Minute),
		lastAttemptAt:        time.Now().Add(-time.Minute),
		lastAttemptAddresses: recoveryAddressStrings([]multiaddr.Multiaddr{oldBase}),
	}
	local.recoveryMu.Unlock()
	if !local.registry.addConfiguredEntry(peerID.String(), []string{newHints[0].String()}, time.Now()) {
		t.Fatal("could not add replacement endpoint")
	}
	local.wakeRecovery()
	if err := waitFor(8*time.Second, func() bool { return local.Connected(peerID) }); err != nil {
		state := local.peerRecoverySnapshot(peerID)
		t.Fatalf("Recovery did not use the new endpoint during app backoff: status=%+v last_error=%q", state, local.recoverySnapshot().LastError)
	}
}

func TestRecoveryRankerPrefersRecentSuccessfulEndpoint(t *testing.T) {
	id := registryTestID(t)
	now := time.Now()
	r := newRegistry(registryTestID(t))
	r.mu.Lock()
	r.peers[id] = PeerRecord{PeerID: id, LastSeen: now, LastSuccessfulAddresses: []SuccessfulPeerAddress{{
		Address:        "/ip4/9.9.9.9/udp/4002/quic-v1",
		LastSuccessful: now,
	}}}
	r.mu.Unlock()
	policy := &recoveryAddressPolicy{}
	policy.setRegistry(r)
	ranked := policy.rank([]multiaddr.Multiaddr{
		multiaddr.StringCast("/ip4/8.8.8.8/udp/4001/quic-v1"),
		multiaddr.StringCast("/ip4/9.9.9.9/udp/4002/quic-v1"),
	})
	if len(ranked) != 2 || ranked[0].Addr.String() != "/ip4/9.9.9.9/udp/4002/quic-v1" {
		t.Fatalf("recent successful endpoint was not preferred: %+v", ranked)
	}
}

func TestRecoveryRankerKeepsNativeIPv6ToIPv4FallbackSchedule(t *testing.T) {
	ipv6 := multiaddr.StringCast("/ip6/2606:4700:4700::1111/udp/4001/quic-v1")
	ipv4 := multiaddr.StringCast("/ip4/1.1.1.1/udp/4001/quic-v1")
	ranked := (&recoveryAddressPolicy{}).rank([]multiaddr.Multiaddr{ipv4, ipv6})
	if len(ranked) != 2 || ranked[0].Addr.String() != ipv6.String() || ranked[1].Addr.String() != ipv4.String() {
		t.Fatalf("dual-stack QUIC order = %+v, want IPv6 first and IPv4 fallback", ranked)
	}
	if ranked[1].Delay <= ranked[0].Delay || ranked[1].Delay > 300*time.Millisecond {
		t.Fatalf("IPv4 fallback delay = %s; want bounded native Happy Eyeballs delay", ranked[1].Delay)
	}
}

func TestRecoveryRankerPreservesSingleStackAndTransportFallbacks(t *testing.T) {
	tests := []struct {
		name          string
		addresses     []string
		first         string
		second        string
		secondMinWait time.Duration
	}{
		{
			name:      "IPv4 only",
			addresses: []string{"/ip4/1.1.1.1/udp/4001/quic-v1"},
			first:     "/ip4/1.1.1.1/udp/4001/quic-v1",
		},
		{
			name:      "IPv6 only",
			addresses: []string{"/ip6/2606:4700:4700::1111/udp/4001/quic-v1"},
			first:     "/ip6/2606:4700:4700::1111/udp/4001/quic-v1",
		},
		{
			name:          "QUIC preferred while TCP remains a fallback",
			addresses:     []string{"/ip4/1.1.1.1/tcp/4001", "/ip4/1.1.1.1/udp/4001/quic-v1"},
			first:         "/ip4/1.1.1.1/udp/4001/quic-v1",
			second:        "/ip4/1.1.1.1/tcp/4001",
			secondMinWait: swarm.PublicTCPDelay,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			addresses := make([]multiaddr.Multiaddr, 0, len(test.addresses))
			for _, raw := range test.addresses {
				addresses = append(addresses, multiaddr.StringCast(raw))
			}
			ranked := (&recoveryAddressPolicy{}).rank(addresses)
			if len(ranked) != len(test.addresses) || ranked[0].Addr.String() != test.first {
				t.Fatalf("ranked addresses = %+v, want first %s", ranked, test.first)
			}
			if test.second != "" && (ranked[1].Addr.String() != test.second || ranked[1].Delay < test.secondMinWait) {
				t.Fatalf("second fallback = %+v, want %s delayed by at least %s", ranked[1], test.second, test.secondMinWait)
			}
		})
	}
}

func TestRecoveryAddressPolicyRefreshesInterfaceCacheAfterInvalidation(t *testing.T) {
	now := time.Now()
	stalePrefix := netip.MustParsePrefix("192.0.2.0/24")
	policy := &recoveryAddressPolicy{
		interfacesAt: now.Add(-time.Second),
		interfaces:   []interfacePrefix{{prefix: stalePrefix, virtual: true}},
	}
	if cached := policy.localPrefixes(now); len(cached) != 1 || cached[0].prefix != stalePrefix {
		t.Fatalf("recent interface snapshot was not reused: %+v", cached)
	}
	policy.invalidateInterfaceCache()
	if !policy.interfacesAt.IsZero() || len(policy.interfaces) != 0 {
		t.Fatalf("network-generation invalidation retained stale prefixes: at=%s prefixes=%+v", policy.interfacesAt, policy.interfaces)
	}
	_ = policy.localPrefixes(now)
	if !policy.interfacesAt.Equal(now) {
		t.Fatalf("invalidated interface snapshot was not refreshed, timestamp=%s want=%s", policy.interfacesAt, now)
	}
}

func TestRecoveryAddressPolicyInterfaceRefreshAndInvalidationAreConcurrentSafe(t *testing.T) {
	policy := &recoveryAddressPolicy{}
	start := make(chan struct{})
	var workers sync.WaitGroup
	workers.Add(2)
	go func() {
		defer workers.Done()
		<-start
		for range 12 {
			policy.localPrefixes(time.Now())
		}
	}()
	go func() {
		defer workers.Done()
		<-start
		for range 12 {
			policy.invalidateInterfaceCache()
		}
	}()
	close(start)
	workers.Wait()
}

func TestCoordinatorRankingUsesRecentSuccessThenFreshAuthenticatedState(t *testing.T) {
	now := time.Now()
	decodeID := func() peer.ID {
		t.Helper()
		id, err := peer.Decode(registryTestID(t))
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	target := decodeID()
	first, second, third := decodeID(), decodeID(), decodeID()
	ids := []peer.ID{first, second, third}
	records := []PeerRecord{
		{PeerID: first.String(), Source: first.String(), Confidence: "direct", LastSeen: now.Add(-time.Minute)},
		{PeerID: second.String(), Source: second.String(), Confidence: "direct", LastSeen: now.Add(-time.Second)},
		{PeerID: third.String(), Source: third.String(), Confidence: "direct", LastSeen: now.Add(-2 * time.Minute)},
	}
	sessions := []coordination.Session{{Peer: target.String(), Coordinator: third.String(), State: coordination.StateConnected, UpdatedAt: now.Add(-time.Minute)}}
	ranked := rankCoordinationCoordinators(ids, target, sessions, records, now)
	if len(ranked) != 3 || ranked[0] != third || ranked[1] != second || ranked[2] != first {
		t.Fatalf("coordinator order = %v, want [%s %s %s] (recent success, freshest direct state, then freshness)", ranked, third, second, first)
	}
	sessions[0].UpdatedAt = now.Add(-coordinatorSuccessLifetime - time.Second)
	ranked = rankCoordinationCoordinators(ids, target, sessions, records, now)
	if ranked[0] != second {
		t.Fatalf("expired coordination success affected selection: %v", ranked)
	}
}

func TestRegistryAutosavesEndpointBeforeShutdown(t *testing.T) {
	key, _, err := crypto.GenerateEd25519Key(nil)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "profile", "network-state.json")
	n, err := StartWithOptions(context.Background(), key, Options{ListenAddresses: []string{"/ip4/127.0.0.1/tcp/0"}, RegistryPath: path})
	if err != nil {
		t.Fatal(err)
	}
	defer n.Close()
	remote := registryTestID(t)
	endpoint := "/ip4/198.51.100.21/udp/43430/quic-v1"
	if !n.registry.markConnected(remote, []string{endpoint}, time.Now()) {
		t.Fatal("endpoint was not added to local registry")
	}
	n.requestRegistrySave()
	if err := waitFor(3*time.Second, func() bool {
		loaded := newRegistry(n.PeerID())
		if err := loaded.load(path, time.Now()); err != nil {
			return false
		}
		for _, record := range loaded.peerSnapshot() {
			if record.PeerID == remote && len(record.LastSuccessfulAddresses) == 1 && record.LastSuccessfulAddresses[0].Address == endpoint {
				return true
			}
		}
		return false
	}); err != nil {
		t.Fatalf("registry did not persist authenticated endpoint before shutdown: %v", err)
	}
}

func TestRecoveryReconnectsPersistedDirectPeerWhileAnotherPeerIsConnected(t *testing.T) {
	newNode := func(registryPath string) *Node {
		t.Helper()
		key, _, err := crypto.GenerateEd25519Key(nil)
		if err != nil {
			t.Fatal(err)
		}
		n, err := StartWithOptions(context.Background(), key, Options{ListenAddresses: []string{"/ip4/127.0.0.1/tcp/0"}, RegistryPath: registryPath})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = n.Close() })
		return n
	}
	registryPath := filepath.Join(t.TempDir(), "profile", "network-state.json")
	local, coordinator, historical := newNode(registryPath), newNode(""), newNode("")
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	if err := local.host.Connect(ctx, peer.AddrInfo{ID: coordinator.host.ID(), Addrs: coordinator.host.Addrs()}); err != nil {
		t.Fatalf("connect current entry peer: %v", err)
	}
	if err := waitFor(3*time.Second, func() bool { return local.Connected(coordinator.host.ID()) }); err != nil {
		t.Fatal(err)
	}
	now := time.Now().Add(-time.Minute)
	local.registry.markConnected(historical.PeerID(), historical.ListenAddresses(), now)
	local.registry.mu.Lock()
	record := local.registry.peers[historical.PeerID()]
	record.Confidence = "historical"
	record.Source = "connection"
	record.LastSeen = now
	local.registry.peers[historical.PeerID()] = record
	local.registry.mu.Unlock()
	local.wakeRecovery()
	remote, _ := peer.Decode(historical.PeerID())
	if err := waitFor(8*time.Second, func() bool { return local.Connected(remote) }); err != nil {
		t.Fatalf("historical peer was not recovered while another peer stayed connected: %v", err)
	}
}

func TestRestartedNodeAutomaticallyReconnectsPersistedPeer(t *testing.T) {
	localKey, _, err := crypto.GenerateEd25519Key(nil)
	if err != nil {
		t.Fatal(err)
	}
	remoteKey, _, err := crypto.GenerateEd25519Key(nil)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "profile", "network-state.json")
	local, err := StartWithOptions(context.Background(), localKey, Options{ListenAddresses: []string{"/ip4/127.0.0.1/tcp/0"}, RegistryPath: path})
	if err != nil {
		t.Fatal(err)
	}
	remote, err := StartWithOptions(context.Background(), remoteKey, Options{ListenAddresses: []string{"/ip4/127.0.0.1/tcp/0"}})
	if err != nil {
		_ = local.Close()
		t.Fatal(err)
	}
	defer remote.Close()
	localID := local.PeerID()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	if err := local.host.Connect(ctx, peer.AddrInfo{ID: remote.host.ID(), Addrs: remote.host.Addrs()}); err != nil {
		cancel()
		_ = local.Close()
		t.Fatalf("initial direct connection: %v", err)
	}
	if err := waitFor(3*time.Second, func() bool { return local.Connected(remote.host.ID()) }); err != nil {
		cancel()
		_ = local.Close()
		t.Fatal(err)
	}
	if err := local.Close(); err != nil {
		cancel()
		t.Fatal(err)
	}
	restarted, err := StartWithOptions(context.Background(), localKey, Options{ListenAddresses: []string{"/ip4/127.0.0.1/tcp/0"}, RegistryPath: path})
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	defer restarted.Close()
	if restarted.PeerID() != localID {
		cancel()
		t.Fatalf("Peer ID changed on restart: got %s want %s", restarted.PeerID(), localID)
	}
	if err := waitFor(8*time.Second, func() bool { return restarted.Connected(remote.host.ID()) }); err != nil {
		cancel()
		t.Fatalf("node did not restore its saved direct peer without manual Ping: %v", err)
	}
	cancel()
}

func TestRecoveryDefersCoordinationForLibp2pBackoffAndUDPBlackHole(t *testing.T) {
	for _, test := range []struct {
		err  error
		want string
	}{
		{swarm.ErrDialBackoff, "libp2p per-address backoff"},
		{swarm.ErrDialRefusedBlackHole, "black-hole detection"},
		{errors.New("connection refused"), ""},
	} {
		if got := coordinationDeferralReason(test.err); !strings.Contains(got, test.want) {
			t.Fatalf("coordination deferral reason for %v = %q, want contains %q", test.err, got, test.want)
		}
	}
}

func TestConfiguredHintKeepsSavedAddressForSamePeer(t *testing.T) {
	id := registryTestID(t)
	r := newRegistry(registryTestID(t))
	now := time.Now()
	saved := "/ip4/127.0.0.1/tcp/4102/p2p/" + id
	configured := "/ip4/127.0.0.1/tcp/4101"
	r.setManualEntry(id, []string{saved}, now.Add(-time.Minute))
	if !r.addConfiguredEntry(id, []string{configured}, now) {
		t.Fatal("configured hint was rejected")
	}
	addresses := usableRecordAddresses(r.peerSnapshot()[0], now)
	if len(addresses) != 2 {
		t.Fatalf("configured hint discarded saved address: %v", addresses)
	}
}

func TestConfiguredEntryPointsRestorePeerstoreHintsWithoutMarkingConnected(t *testing.T) {
	key, _, err := crypto.GenerateEd25519Key(nil)
	if err != nil {
		t.Fatal(err)
	}
	id := registryTestID(t)
	address := "/ip4/127.0.0.1/tcp/1/p2p/" + id
	n, err := StartWithOptions(context.Background(), key, Options{ListenAddresses: []string{"/ip4/127.0.0.1/tcp/0"}, EntryPoints: []string{address}})
	if err != nil {
		t.Fatal(err)
	}
	defer n.Close()
	remote, err := peer.Decode(id)
	if err != nil {
		t.Fatal(err)
	}
	if len(n.host.Peerstore().Addrs(remote)) == 0 {
		t.Fatal("configured entry point was not restored to the libp2p Peerstore")
	}
	if n.Connected(remote) {
		t.Fatal("restored address hint was incorrectly marked as a live connection")
	}
	if record := n.registry.peerSnapshot(); len(record) != 1 || record[0].Confidence != "indirect" || record[0].Source != "configuration" {
		t.Fatalf("configured entry point has incorrect registry state: %+v", record)
	}
}

func TestAddEntryPointsValidatesWholeBatchAndStoresHints(t *testing.T) {
	key, _, err := crypto.GenerateEd25519Key(nil)
	if err != nil {
		t.Fatal(err)
	}
	n, err := StartWithOptions(context.Background(), key, Options{ListenAddresses: []string{"/ip4/127.0.0.1/tcp/0"}})
	if err != nil {
		t.Fatal(err)
	}
	defer n.Close()
	id := registryTestID(t)
	good := "/ip4/127.0.0.1/tcp/1/p2p/" + id
	if err := n.AddEntryPoints([]string{good, "not-a-multiaddress"}); err == nil {
		t.Fatal("invalid batch was accepted")
	}
	if len(n.registry.peerSnapshot()) != 0 {
		t.Fatal("invalid batch partially modified the peer registry")
	}
	if err := n.AddEntryPoints([]string{good}); err != nil {
		t.Fatal(err)
	}
	remote, _ := peer.Decode(id)
	if len(n.host.Peerstore().Addrs(remote)) == 0 || n.Connected(remote) {
		t.Fatal("entry point was not stored as an inactive peerstore hint")
	}
}

func TestConnectFallsBackAcrossTransportAddressesFromOneInvitation(t *testing.T) {
	t.Run("failed TCP address falls back to QUIC", func(t *testing.T) {
		localKey, _, err := crypto.GenerateEd25519Key(nil)
		if err != nil {
			t.Fatal(err)
		}
		remoteKey, _, err := crypto.GenerateEd25519Key(nil)
		if err != nil {
			t.Fatal(err)
		}
		local, err := StartWithOptions(context.Background(), localKey, Options{ListenAddresses: []string{"/ip4/127.0.0.1/tcp/0"}})
		if err != nil {
			t.Fatal(err)
		}
		defer local.Close()
		remote, err := StartWithOptions(context.Background(), remoteKey, Options{ListenAddresses: []string{"/ip4/127.0.0.1/udp/0/quic-v1"}})
		if err != nil {
			t.Fatal(err)
		}
		defer remote.Close()
		remoteID := remote.host.ID()
		quicAddress := ""
		for _, address := range remote.ListenAddresses() {
			if strings.Contains(address, "/quic-v1/") {
				quicAddress = address
				break
			}
		}
		if quicAddress == "" {
			t.Fatal("remote did not expose its active QUIC listener")
		}
		failedTCP := fmt.Sprintf("/ip4/127.0.0.1/tcp/1/p2p/%s", remoteID)
		if err := local.AddEntryPoints([]string{failedTCP, quicAddress}); err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := local.Connect(ctx, remoteID); err != nil {
			t.Fatalf("connect using alternate QUIC invitation endpoint: %v", err)
		}
		connections := local.host.Network().ConnsToPeer(remoteID)
		if len(connections) == 0 || !strings.Contains(connections[0].RemoteMultiaddr().String(), "/quic-v1") {
			t.Fatalf("connection did not use the working QUIC endpoint: %v", activeConnectionPaths(connections))
		}
	})

	t.Run("failed QUIC address falls back to TCP", func(t *testing.T) {
		localKey, _, err := crypto.GenerateEd25519Key(nil)
		if err != nil {
			t.Fatal(err)
		}
		remoteKey, _, err := crypto.GenerateEd25519Key(nil)
		if err != nil {
			t.Fatal(err)
		}
		local, err := StartWithOptions(context.Background(), localKey, Options{ListenAddresses: []string{"/ip4/127.0.0.1/tcp/0"}})
		if err != nil {
			t.Fatal(err)
		}
		defer local.Close()
		remote, err := StartWithOptions(context.Background(), remoteKey, Options{ListenAddresses: []string{"/ip4/127.0.0.1/tcp/0"}})
		if err != nil {
			t.Fatal(err)
		}
		defer remote.Close()
		remoteID := remote.host.ID()
		var tcpAddress string
		for _, address := range remote.ListenAddresses() {
			if strings.Contains(address, "/tcp/") {
				tcpAddress = address
				break
			}
		}
		if tcpAddress == "" {
			t.Fatal("remote did not expose its active TCP listener")
		}
		failedQUIC := fmt.Sprintf("/ip4/127.0.0.1/udp/1/quic-v1/p2p/%s", remoteID)
		if err := local.AddEntryPoints([]string{failedQUIC, tcpAddress}); err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := local.Connect(ctx, remoteID); err != nil {
			t.Fatalf("connect using alternate TCP invitation endpoint: %v", err)
		}
		connections := local.host.Network().ConnsToPeer(remoteID)
		if len(connections) == 0 || !strings.Contains(connections[0].RemoteMultiaddr().String(), "/tcp/") {
			t.Fatalf("connection did not use the working TCP endpoint: %v", activeConnectionPaths(connections))
		}
	})
}

func TestExportableEntryPointsOmitLocalAndDiagnosticPaths(t *testing.T) {
	keyA, _, _ := crypto.GenerateEd25519Key(nil)
	keyB, _, _ := crypto.GenerateEd25519Key(nil)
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
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := a.host.Connect(ctx, peer.AddrInfo{ID: b.host.ID(), Addrs: b.host.Addrs()}); err != nil {
		t.Fatal(err)
	}
	if points := a.ExportableEntryPoints(); len(points) != 0 {
		t.Fatalf("loopback endpoint was exported: %v", points)
	}
	lan, err := multiaddr.NewMultiaddr("/ip4/192.168.1.5/tcp/4001")
	if err != nil {
		t.Fatal(err)
	}
	if !exportableIP(lan) {
		t.Fatal("LAN address was not recognized as portable for a LAN invitation")
	}
}

func TestRetryDelayIsBoundedAndExponential(t *testing.T) {
	previous := time.Duration(0)
	for failures := 1; failures <= 12; failures++ {
		base := recoveryBaseDelay
		for i := 1; i < failures; i++ {
			base = min(base*2, recoveryMaxDelay)
		}
		delay := retryDelay(failures)
		if delay < base || delay > base+base/4 {
			t.Fatalf("attempt %d delay %s outside [%s,%s]", failures, delay, base, base+base/4)
		}
		if failures < 7 && delay <= previous {
			t.Fatalf("backoff did not increase: %s then %s", previous, delay)
		}
		previous = delay
	}
}

func TestRecoveryUsesAlternativeAndPersistsIdentity(t *testing.T) {
	keyA, _, err := crypto.GenerateEd25519Key(nil)
	if err != nil {
		t.Fatal(err)
	}
	keyB, _, err := crypto.GenerateEd25519Key(nil)
	if err != nil {
		t.Fatal(err)
	}
	keyOffline, _, err := crypto.GenerateEd25519Key(nil)
	if err != nil {
		t.Fatal(err)
	}
	offlineID, err := peer.IDFromPrivateKey(keyOffline)
	if err != nil {
		t.Fatal(err)
	}
	a, err := Start(keyA, []string{"/ip4/127.0.0.1/tcp/0"})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	localID, err := peer.IDFromPrivateKey(keyB)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "registry.json")
	r := newRegistry(localID.String())
	now := time.Now()
	r.setManualEntry(a.PeerID(), a.ListenAddresses(), now.Add(-2*time.Minute))
	r.markConnected(a.PeerID(), nil, now.Add(-2*time.Minute))
	offlineAddress := "/ip4/127.0.0.1/tcp/1/p2p/" + offlineID.String()
	r.setManualEntry(offlineID.String(), []string{offlineAddress}, now.Add(-time.Minute))
	r.markConnected(offlineID.String(), nil, now.Add(-time.Minute))
	if err := r.save(path, now); err != nil {
		t.Fatal(err)
	}
	startB := func() *Node {
		t.Helper()
		b, err := StartWithOptions(context.Background(), keyB, Options{ListenAddresses: []string{"/ip4/127.0.0.1/tcp/0"}, RegistryPath: path, BootstrapPeer: offlineAddress})
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	b := startB()
	if err := waitFor(15*time.Second, func() bool { return b.Connected(a.host.ID()) }); err != nil {
		_ = b.Close()
		t.Fatalf("saved alternative was not connected after first candidate failed: %v; recovery=%+v", err, b.Snapshot().Recovery)
	}
	if b.Snapshot().Recovery.Candidates != 2 {
		t.Fatalf("candidate count = %d, want 2", b.Snapshot().Recovery.Candidates)
	}
	b.recoveryMu.Lock()
	firstFailed := b.retries[offlineID].failures > 0
	b.recoveryMu.Unlock()
	if !firstFailed {
		t.Fatal("the unavailable first candidate was not attempted")
	}
	if err := waitFor(5*time.Second, func() bool {
		state, ok := b.CachedControlState(a.host.ID())
		if !ok || state.PeerID != a.PeerID() {
			return false
		}
		for _, route := range b.Snapshot().Routes {
			if route.Route.Destination == a.PeerID() && route.Status == "direct" {
				return true
			}
		}
		return false
	}); err != nil {
		t.Fatal("ControlState or direct route did not recover")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	_, err = b.Ping(ctx, a.host.ID())
	cancel()
	if err != nil {
		_ = b.Close()
		t.Fatalf("ping after automatic recovery: %v", err)
	}
	if err := b.Close(); err != nil {
		t.Fatal(err)
	}
	restarted := startB()
	defer restarted.Close()
	if restarted.PeerID() != localID.String() {
		t.Fatal("Peer ID changed after restart")
	}
	if len(restarted.host.Peerstore().Addrs(a.host.ID())) == 0 {
		t.Fatal("saved addresses were not restored to libp2p Peerstore")
	}
	if err := waitFor(15*time.Second, func() bool { return restarted.Connected(a.host.ID()) }); err != nil {
		t.Fatalf("restart did not recover through an ordinary peer: %v", err)
	}
	if restarted.Snapshot().Recovery.LastError != "" {
		t.Fatal("recovery error was not cleared after successful connection")
	}
}

func TestManualEntryPointUpdatesChangedAddress(t *testing.T) {
	keyA, _, _ := crypto.GenerateEd25519Key(nil)
	keyB, _, _ := crypto.GenerateEd25519Key(nil)
	a, err := Start(keyA, []string{"/ip4/127.0.0.1/tcp/0"})
	if err != nil {
		t.Fatal(err)
	}
	b, err := Start(keyB, []string{"/ip4/127.0.0.1/tcp/0"})
	if err != nil {
		_ = a.Close()
		t.Fatal(err)
	}
	defer b.Close()
	oldAddress := a.ListenAddresses()[0]
	if err := a.Close(); err != nil {
		t.Fatal(err)
	}
	b.registry.setManualEntry(a.PeerID(), []string{oldAddress}, time.Now())
	newPort := 0
	for i := 0; i < 5; i++ {
		listener, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		candidate := listener.Addr().(*net.TCPAddr).Port
		_ = listener.Close()
		if !strings.Contains(oldAddress, fmt.Sprintf("/tcp/%d/", candidate)) {
			newPort = candidate
			break
		}
	}
	if newPort == 0 {
		t.Fatal("could not allocate a distinct test port")
	}
	a, err = Start(keyA, []string{fmt.Sprintf("/ip4/127.0.0.1/tcp/%d", newPort)})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := b.AddEntryPoint(ctx, a.ListenAddresses()[0]); err != nil {
		t.Fatalf("manual entry with changed address: %v", err)
	}
	if !b.Connected(a.host.ID()) {
		t.Fatal("new address was not used")
	}
	if err := b.AddEntryPoint(ctx, "/ip4/127.0.0.1/tcp/1"); err == nil || !strings.Contains(err.Error(), "peer") {
		t.Fatalf("missing peer ID error = %v", err)
	}
	if err := b.AddEntryPoint(ctx, b.ListenAddresses()[0]); err == nil || !strings.Contains(err.Error(), "own Peer ID") {
		t.Fatalf("self connection error = %v", err)
	}
}

func TestDialConcurrencyIsBounded(t *testing.T) {
	key, _, _ := crypto.GenerateEd25519Key(nil)
	n, err := Start(key, []string{"/ip4/127.0.0.1/tcp/0"})
	if err != nil {
		t.Fatal(err)
	}
	defer n.Close()
	id, err := peer.Decode(registryTestID(t))
	if err != nil {
		t.Fatal(err)
	}
	n.registry.setManualEntry(id.String(), []string{"/ip4/127.0.0.1/tcp/1/p2p/" + id.String()}, time.Now())
	n.dialSem <- struct{}{}
	n.dialSem <- struct{}{}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	err = n.Connect(ctx, id)
	<-n.dialSem
	<-n.dialSem
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("dial semaphore did not honor timeout: %v", err)
	}
}

func TestPingUsesSavedAddressWhenDisconnected(t *testing.T) {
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
	b.registry.setManualEntry(a.PeerID(), a.ListenAddresses(), time.Now())
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := b.Ping(ctx, a.host.ID()); err != nil {
		t.Fatalf("Ping did not dial saved address: %v", err)
	}
	if !b.Connected(a.host.ID()) {
		t.Fatal("Ping did not establish a real connection")
	}
}

func TestRecoveryConnectsWhenSavedPeerAppears(t *testing.T) {
	keyA, _, _ := crypto.GenerateEd25519Key(nil)
	keyB, _, _ := crypto.GenerateEd25519Key(nil)
	idA, err := peer.IDFromPrivateKey(keyA)
	if err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := listener.Addr().(*net.TCPAddr).Port
	_ = listener.Close()
	address := fmt.Sprintf("/ip4/127.0.0.1/tcp/%d/p2p/%s", port, idA)
	b, err := StartWithOptions(context.Background(), keyB, Options{ListenAddresses: []string{"/ip4/127.0.0.1/tcp/0"}, BootstrapPeer: address})
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	if err := waitFor(5*time.Second, func() bool { return b.Snapshot().Recovery.LastError != "" }); err != nil {
		t.Fatal("initial unavailable peer was not reported")
	}
	if b.Snapshot().Recovery.NextAttempt.IsZero() {
		t.Fatal("no next attempt scheduled")
	}
	a, err := Start(keyA, []string{fmt.Sprintf("/ip4/127.0.0.1/tcp/%d", port)})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	if err := waitFor(10*time.Second, func() bool { return b.Connected(idA) }); err != nil {
		t.Fatalf("saved peer did not recover after appearing: %v; status=%+v", err, b.Snapshot().Recovery)
	}
	if b.Snapshot().Recovery.LastError != "" {
		t.Fatal("last recovery error remained after successful connection")
	}
}
