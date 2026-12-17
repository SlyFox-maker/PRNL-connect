package connectivitylab

import (
	"context"
	"crypto/rand"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	libcrypto "github.com/libp2p/go-libp2p/core/crypto"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/pornaul/pornaul/internal/invite"
	"github.com/pornaul/pornaul/internal/node"
)

func TestSignedExternalCandidateEvidenceRequiresFreshMatchingGeneration(t *testing.T) {
	key, _, err := libcrypto.GenerateEd25519Key(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	id, err := peer.IDFromPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().Truncate(time.Millisecond)
	sessionID, challenge, err := invite.NewInteractiveInviteV4Session()
	if err != nil {
		t.Fatal(err)
	}
	state := invite.InteractiveCandidateStateV3{
		PeerID: id.String(), NetworkID: invite.InteractiveNetworkID, AppVersion: "test",
		Roles: []string{"peer"}, Protocols: []string{"/pornaul/control/1.0.0"}, Transports: []string{"libp2p-quic-v1"},
		Capabilities: []string{"control"}, ProxyProtocols: []string{}, Revision: 1, NetworkGeneration: 9,
		Candidates: []invite.InteractiveCandidateV3{{ObservationID: "6162636465666768696a6b6c6d6e6f70",
			Multiaddr: fmt.Sprintf("/ip4/8.8.8.8/udp/4101/quic-v1/p2p/%s", id), Transport: "quic-v1", Family: "ipv4",
			Source: "external-stun", Claim: "observed-unverified", NetworkGeneration: 9, SocketGeneration: 1,
			FreshnessTTLMillis: 60_000}},
	}
	core, err := invite.NewInteractiveInviteV4(key, sessionID, challenge, state, nil)
	if err != nil {
		t.Fatal(err)
	}
	v7, err := invite.NewInteractiveInviteV7(key, core, now, invite.InteractiveICEParametersV5{}, nil,
		invite.ConnectivityProfileV61{SchemaVersion: invite.ConnectivityProfileV61SchemaBase, Capabilities: []string{}, EnabledCapabilities: []string{}, AvailableCapabilities: []string{}})
	if err != nil {
		t.Fatal(err)
	}
	evidence, err := signedInviteEvidence(id, v7.Core.SessionID, v7.Core.State, v7.ICE, v7.Predictions, v7.Profile, now)
	if err != nil {
		t.Fatal(err)
	}
	if evidence.candidateCount != 1 || evidence.publicCandidateCount != 1 || evidence.externalCandidateCount != 1 ||
		evidence.ipv4CandidateCount != 1 || evidence.ipv6CandidateCount != 0 || len(evidence.endpoints) != 1 {
		t.Fatalf("signed public candidate evidence = %+v", evidence)
	}
	if _, err := signedInviteEvidence(id, v7.Core.SessionID, v7.Core.State, v7.ICE, v7.Predictions, v7.Profile, now.Add(2*time.Minute)); err == nil {
		t.Fatal("expired signed candidate was treated as eligible")
	}
	changedGeneration := v7.Core.State
	changedGeneration.NetworkGeneration++
	if _, err := signedInviteEvidence(id, v7.Core.SessionID, changedGeneration, v7.ICE, v7.Predictions, v7.Profile, now); err == nil {
		t.Fatal("candidate from a different network generation was accepted")
	}
}

func TestExternalPathAttributionRejectsLocalPrivateOrMismatchedPath(t *testing.T) {
	if _, ok := publicEndpointFromMultiaddr("/ip4/127.0.0.1/udp/4101/quic-v1", "quic-v1", "test"); ok {
		t.Fatal("loopback endpoint was classified as public")
	}
	if _, ok := publicEndpointFromMultiaddr("/ip4/192.168.1.20/udp/4101/quic-v1", "quic-v1", "test"); ok {
		t.Fatal("private endpoint was classified as public")
	}
	endpoint, ok := publicEndpointFromMultiaddr("/ip4/8.8.8.8/udp/4101/quic-v1", "quic-v1", "external-stun")
	if !ok {
		t.Fatal("endpoint accepted by the public-address candidate policy was rejected")
	}
	opened := time.Now()
	endpoint.issuedAt = opened.Add(-time.Second)
	endpoint.expiresAt = endpoint.issuedAt.Add(time.Minute)
	id := peer.ID("test-peer")
	snapshot := node.Snapshot{KnownPeers: []node.PeerSummary{{PeerID: id, Connected: true, ConnectionType: "Direct",
		ActiveConnections: []node.PeerConnectionSummary{{ConnectionType: "Direct", Transport: "libp2p-quic-v1", Direction: "outbound",
			RemoteAddress: "/ip4/8.8.8.8/udp/4101/quic-v1", Opened: opened}}}}}
	transport, direction, source, matchedAt, remaining := matchedSignedDirectPath(snapshot, id, []publicEndpoint{endpoint})
	if transport != "libp2p-quic-v1" || direction != "outbound" || source != "external-stun" {
		t.Fatalf("matching path = %q/%q/%q", transport, direction, source)
	}
	if !matchedAt.Equal(opened) {
		t.Fatalf("matched path opening time = %s, want %s", matchedAt, opened)
	}
	if remaining != time.Minute-time.Second {
		t.Fatalf("remaining signed candidate freshness = %s", remaining)
	}
	listenerEndpoint := endpoint
	listenerEndpoint.source = "listener"
	_, _, source, _, _ = matchedSignedDirectPath(snapshot, id, []publicEndpoint{listenerEndpoint, endpoint})
	if source != "ambiguous:external-stun+listener" {
		t.Fatalf("same active tuple with two signed provenances = %q, want explicit ambiguity", source)
	}
	if got := selfPathSourceCategory(source); !strings.Contains(got, "ambiguous") && !strings.Contains(got, "non-listener") {
		t.Fatalf("ambiguous candidate source category = %q", got)
	}
	snapshot.KnownPeers[0].ActiveConnections = append(snapshot.KnownPeers[0].ActiveConnections, node.PeerConnectionSummary{
		ConnectionType: "Direct", Transport: "libp2p-quic-v1", Direction: "inbound",
		RemoteAddress: "/ip4/8.8.8.8/udp/4101/quic-v1", Opened: opened.Add(time.Second),
	})
	transport, direction, source, _, _ = matchedSignedDirectPath(snapshot, id, []publicEndpoint{endpoint})
	if transport != "" || direction != "unknown" || !strings.HasPrefix(source, "ambiguous:") {
		t.Fatalf("multiple active matching paths were arbitrarily attributed: transport=%q direction=%q source=%q", transport, direction, source)
	}
	snapshot.KnownPeers[0].ActiveConnections = snapshot.KnownPeers[0].ActiveConnections[:1]
	snapshot.KnownPeers[0].ActiveConnections[0].RemoteAddress = "/ip4/192.168.1.20/udp/4101/quic-v1"
	if transport, _, _, _, _ := matchedSignedDirectPath(snapshot, id, []publicEndpoint{endpoint}); transport != "" {
		t.Fatalf("private local fallback matched public signed candidate: %q", transport)
	}
	snapshot.KnownPeers[0].ActiveConnections[0].RemoteAddress = "/ip4/8.8.8.8/udp/4102/quic-v1"
	if transport, _, _, _, _ := matchedSignedDirectPath(snapshot, id, []publicEndpoint{endpoint}); transport != "" {
		t.Fatalf("different port matched public signed candidate: %q", transport)
	}
	snapshot.KnownPeers[0].ActiveConnections[0].RemoteAddress = "/ip4/8.8.8.8/udp/4101/quic-v1"
	snapshot.KnownPeers[0].ActiveConnections[0].Opened = endpoint.expiresAt
	if transport, _, _, _, _ := matchedSignedDirectPath(snapshot, id, []publicEndpoint{endpoint}); transport != "" {
		t.Fatalf("path opened at/after candidate expiry matched: %q", transport)
	}
	snapshot.KnownPeers[0].ActiveConnections[0].Opened = endpoint.issuedAt.Add(-time.Nanosecond)
	if transport, _, _, _, _ := matchedSignedDirectPath(snapshot, id, []publicEndpoint{endpoint}); transport != "" {
		t.Fatalf("path opened before candidate issuance matched: %q", transport)
	}
}

func TestExternalSTUNEvidenceUsesPathOpenTimeAndOwnerGeneration(t *testing.T) {
	opened := time.Now().Truncate(time.Millisecond).Add(time.Second)
	issued := opened.Add(-time.Second)
	params := invite.InteractiveICEParametersV5{Available: true, NetworkGeneration: 4, SocketGeneration: 7, TTLMillis: 10_000,
		Candidates: []string{"candidate:srflx 1 UDP 90 8.8.8.8 4101 typ srflx raddr 10.0.0.2 rport 4000"}}
	profile := invite.ConnectivityProfileV61{IssuedAtUnixMillis: issued.UnixMilli(), TTLMillis: 90_000, OwnerNetworkGeneration: 4, OwnerSocketGeneration: 7}
	snapshot := node.Snapshot{ExternalSTUN: node.ExternalSTUNSnapshot{Observations: []node.ExternalSTUNObservation{{
		Endpoint: "8.8.8.8:4101", NetworkGeneration: 4, SocketGeneration: 7,
		Checked: opened.Add(-time.Second), ExpiresAt: opened.Add(time.Second), Status: "observed · unverified",
	}}}}
	matched := externalSTUNEvidence(snapshot, params, profile, 4, opened)
	if matched.observations != 1 || matched.compared != 1 || matched.matched != 1 {
		t.Fatalf("fresh same-generation STUN/ICE evidence = %+v", matched)
	}
	if got := externalSTUNEvidence(snapshot, params, profile, 5, opened); got != (stunICEMappingEvidence{}) {
		t.Fatalf("foreign owner generation was compared: %+v", got)
	}
	if got := externalSTUNEvidence(snapshot, params, profile, 4, opened.Add(10*time.Second)); got != (stunICEMappingEvidence{}) {
		t.Fatalf("expired ICE credential was compared: %+v", got)
	}
}

func TestExternalSelfSameDeviceEvidenceCannotBecomeWANPass(t *testing.T) {
	if got := externalSelfDisposition(true, true, true, true, false); got != Unknown {
		t.Fatalf("same-device authenticated path status = %s, want UNKNOWN", got)
	}
	if got := externalSelfDisposition(true, true, true, true, true); got != Pass {
		t.Fatalf("independently observed path status = %s, want PASS", got)
	}
}

func TestDisabledExternalPolicySkipsWithoutStartingExternalSelfTest(t *testing.T) {
	var terminal Stage
	evidence := runExternalSelfTest(context.Background(), node.Snapshot{ExternalSTUN: node.ExternalSTUNSnapshot{Policy: node.ExternalSTUNPolicy{Mode: "disabled"}}},
		func(stage Stage) {
			if stage.Status != Running {
				terminal = stage
			}
		})
	if evidence.attempted || terminal.Status != NotRun || !strings.Contains(terminal.Summary, "no external requests") {
		t.Fatalf("disabled policy started or misreported external self-test: attempted=%t stage=%+v", evidence.attempted, terminal)
	}
}

func TestCanceledExternalOrientationRemovesItsTemporaryDirectory(t *testing.T) {
	before, err := filepath.Glob(filepath.Join(os.TempDir(), "pornaul-connectivity-lab-external-*"))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	result := runExternalSelfOrientation(ctx, node.Snapshot{}, node.ExternalSTUNPolicy{Mode: "manual"}, "Invite creator → recipient", nil)
	after, err := filepath.Glob(filepath.Join(os.TempDir(), "pornaul-connectivity-lab-external-*"))
	if err != nil {
		t.Fatal(err)
	}
	if !result.cleanupOK || len(after) != len(before) {
		t.Fatalf("canceled temporary Core setup leaked task state: cleanup=%t before=%d after=%d summary=%q", result.cleanupOK, len(before), len(after), result.summary)
	}
}

func TestCanceledExternalOrientationAfterCoreStartupCleansTemporaryCores(t *testing.T) {
	before, err := filepath.Glob(filepath.Join(os.TempDir(), "pornaul-connectivity-lab-external-*"))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var canceled bool
	result := runExternalSelfOrientation(ctx, node.Snapshot{}, node.ExternalSTUNPolicy{Mode: "disabled"}, "Invite creator → recipient", func(done int, _ string) {
		if done == 2 && !canceled {
			canceled = true
			cancel()
		}
	})
	after, err := filepath.Glob(filepath.Join(os.TempDir(), "pornaul-connectivity-lab-external-*"))
	if err != nil {
		t.Fatal(err)
	}
	if !canceled || !result.cleanupOK || len(after) != len(before) {
		t.Fatalf("canceled live temporary Cores were not joined and cleaned: callback=%t cleanup=%t before=%d after=%d summary=%q", canceled, result.cleanupOK, len(before), len(after), result.summary)
	}
}

func TestTemporaryExternalSTUNRequestCountIsAggregated(t *testing.T) {
	orientations := []externalOrientationEvidence{
		{stunRequests: 3, stunProviderProbes: 2, stunICEGatherReservations: 1},
		{},
		{stunRequests: 5, stunProviderProbes: 3, stunICEGatherReservations: 2},
	}
	got := totalExternalSTUNRequests(orientations)
	if got != 8 {
		t.Fatalf("temporary External STUN aggregate operation count = %d, want 8", got)
	}
	if got := totalExternalSTUNProviderProbes(orientations); got != 5 {
		t.Fatalf("provider probe attempts = %d, want 5", got)
	}
	if got := totalExternalSTUNICEReservations(orientations); got != 3 {
		t.Fatalf("ICE gathering reservations = %d, want 3", got)
	}
}

func TestICECounterSummaryDoesNotPresentUnavailableCountersAsZero(t *testing.T) {
	if got := iceCounterSummary(invite.InteractiveSession{}); got != "unavailable (no counters captured)" {
		t.Fatalf("unavailable ICE counters were rendered as %q", got)
	}
	if got := iceCounterSummary(invite.InteractiveSession{ICEPairCountersAvailable: true, ICEPairRequestsSent: 2, ICEPairRequestsReceived: 3}); got != "2/3" {
		t.Fatalf("available ICE counters rendered as %q", got)
	}
}

func TestExternalSessionDetailsPreserveICEPlannerAndDispatchEvidence(t *testing.T) {
	creator := node.Snapshot{InteractiveSessions: []invite.InteractiveSession{{
		ID: "creator-session", State: "connected", ICEStatus: "cleared · v4 fallback",
		ICEPlanDecision: "skipped", ICEPlanSkipReason: "remote-ice-unavailable",
	}}}
	recipient := node.Snapshot{InteractiveSessions: []invite.InteractiveSession{{
		ID: "recipient-session", State: "connected", ICEStatus: "cleared · v4 fallback",
		ICEPlanDecision: "scheduled", ConnectivityStrategyTrace: "interactive-direct|connected|7",
	}}}
	var details []string
	appendExternalSessionDetails(&details, creator, recipient, "creator-session", "recipient-session")
	joined := strings.Join(details, "\n")
	for _, want := range []string{"decision=skipped skip=remote-ice-unavailable checks=unavailable (no counters captured)",
		"decision=scheduled skip=unknown", "creator=not captured; recipient=interactive-direct|connected|7"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("external session diagnostic omitted %q:\n%s", want, joined)
		}
	}
}
