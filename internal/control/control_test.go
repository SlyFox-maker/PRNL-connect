package control

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/libp2p/go-libp2p/core/crypto"
	"github.com/libp2p/go-libp2p/core/peer"
)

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
	s := &Service{remote: make(map[peer.ID]State)}
	if !s.acceptRemote(id, State{PeerID: id.String(), Revision: 7, Incarnation: "first"}) {
		t.Fatal("initial state rejected")
	}
	if s.acceptRemote(id, State{PeerID: id.String(), Revision: 1, Incarnation: "first"}) {
		t.Fatal("stale state accepted")
	}
	if !s.acceptRemote(id, State{PeerID: id.String(), Revision: 1, Incarnation: "second"}) {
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
