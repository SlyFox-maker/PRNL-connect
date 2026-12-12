package node

import (
	"context"
	crand "crypto/rand"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	libcrypto "github.com/libp2p/go-libp2p/core/crypto"
	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/multiformats/go-multiaddr"
	"github.com/pornaul/pornaul/internal/coordination"
)

type natEvidenceTestConn struct {
	remotePeer peer.ID
	remoteKey  libcrypto.PubKey
	local      multiaddr.Multiaddr
	remote     multiaddr.Multiaddr
	transport  string
	direction  network.Direction
}

func (c natEvidenceTestConn) Close() error                               { return nil }
func (c natEvidenceTestConn) CloseWithError(network.ConnErrorCode) error { return nil }
func (c natEvidenceTestConn) LocalPeer() peer.ID                         { return "local-peer" }
func (c natEvidenceTestConn) RemotePeer() peer.ID                        { return c.remotePeer }
func (c natEvidenceTestConn) RemotePublicKey() libcrypto.PubKey          { return c.remoteKey }
func (c natEvidenceTestConn) ConnState() network.ConnectionState {
	return network.ConnectionState{Transport: c.transport}
}
func (c natEvidenceTestConn) LocalMultiaddr() multiaddr.Multiaddr  { return c.local }
func (c natEvidenceTestConn) RemoteMultiaddr() multiaddr.Multiaddr { return c.remote }
func (c natEvidenceTestConn) Stat() network.ConnStats {
	return network.ConnStats{Stats: network.Stats{Direction: c.direction}}
}
func (c natEvidenceTestConn) Scope() network.ConnScope                          { return nil }
func (c natEvidenceTestConn) ID() string                                        { return "test-connection" }
func (c natEvidenceTestConn) NewStream(context.Context) (network.Stream, error) { return nil, nil }
func (c natEvidenceTestConn) GetStreams() []network.Stream                      { return nil }
func (c natEvidenceTestConn) IsClosed() bool                                    { return false }
func (c natEvidenceTestConn) As(any) bool                                       { return false }

func natEvidenceIdentity(t *testing.T) (peer.ID, libcrypto.PrivKey, libcrypto.PubKey) {
	t.Helper()
	privateKey, publicKey, err := libcrypto.GenerateEd25519Key(crand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	id, err := peer.IDFromPublicKey(publicKey)
	if err != nil {
		t.Fatal(err)
	}
	return id, privateKey, publicKey
}

func natEvidenceAddress(t *testing.T, raw string) multiaddr.Multiaddr {
	t.Helper()
	address, err := multiaddr.NewMultiaddr(raw)
	if err != nil {
		t.Fatal(err)
	}
	return address
}

func natEvidenceConnection(t *testing.T, id peer.ID, key libcrypto.PubKey, remote string) natEvidenceTestConn {
	t.Helper()
	return natEvidenceTestConn{
		remotePeer: id, remoteKey: key,
		local:     natEvidenceAddress(t, "/ip4/192.0.2.10/udp/41000/quic-v1"),
		remote:    natEvidenceAddress(t, remote),
		transport: "quic-v1", direction: network.DirOutbound,
	}
}

func natTestUDP(ip string, port int) string {
	return fmt.Sprintf("/ip4/%s/udp/%d", ip, port)
}

func recordNATTestSample(p *natBehaviorProfiler, targetIP string, targetPort int, mappedIP string, mappedPort int, at time.Time, generation uint64) {
	p.recordMapping("external-stun", natTestUDP(mappedIP, mappedPort), natTestUDP(targetIP, targetPort), "udp",
		"shared-udp-0-test", 1, generation, at)
}

func recordNATTestSampleWithLocalPort(p *natBehaviorProfiler, targetPort, mappedPort, localPort int, at time.Time, generation uint64) {
	p.recordMappingWithLocalPort("external-stun", natTestUDP("72.56.124.34", mappedPort), natTestUDP("1.1.1.1", targetPort), "udp",
		"shared-udp-0-test", 1, generation, uint16(localPort), at)
}

func TestNATBehaviorClassificationRequiresComparableCurrentSamples(t *testing.T) {
	now := time.Now()
	tests := []struct {
		name      string
		samples   [][4]any
		want      string
		stability string
	}{
		{
			name: "endpoint independent requires same-IP port and cross-IP evidence",
			samples: [][4]any{
				{"1.1.1.1", 3478, "72.56.124.34", 41000},
				{"1.1.1.1", 3479, "72.56.124.34", 41000},
				{"9.9.9.9", 3478, "72.56.124.34", 41000},
			}, want: "endpoint-independent", stability: "unknown",
		},
		{
			name: "address dependent",
			samples: [][4]any{
				{"1.1.1.1", 3478, "72.56.124.34", 41000},
				{"1.1.1.1", 3479, "72.56.124.34", 41000},
				{"9.9.9.9", 3478, "72.56.124.34", 41001},
			}, want: "address-dependent", stability: "unknown",
		},
		{
			name: "address and port dependent",
			samples: [][4]any{
				{"1.1.1.1", 3478, "72.56.124.34", 41000},
				{"1.1.1.1", 3479, "72.56.124.34", 41001},
			}, want: "address-and-port-dependent", stability: "unknown",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := newNATBehaviorProfiler()
			for i, sample := range tt.samples {
				recordNATTestSample(p, sample[0].(string), sample[1].(int), sample[2].(string), sample[3].(int), now.Add(time.Duration(i)*time.Second), 4)
			}
			profile := p.snapshot(now.Add(time.Minute), 4, nil, nil)
			udp := profile.IPv4.Mapping[1]
			if udp.MappingBehavior != tt.want || udp.MappingConfidence != "low" || udp.FilteringBehavior != "unknown" {
				t.Fatalf("unexpected conservative classification: %+v", udp)
			}
			if udp.EndpointStability != tt.stability {
				t.Fatalf("endpoint stability = %q, want %q", udp.EndpointStability, tt.stability)
			}
		})
	}
}

func TestNATBehaviorStabilityAndNetworkGenerationAreIndependent(t *testing.T) {
	now := time.Now()
	p := newNATBehaviorProfiler()
	target := natTestUDP("1.1.1.1", 3478)
	p.recordMapping("distributed-stun", natTestUDP("72.56.124.34", 41000), target, "udp", "shared-udp-0-test", 1, 2, now)
	p.recordMapping("peer-assisted", natTestUDP("72.56.124.34", 41002), target, "udp", "shared-udp-0-test", 1, 2, now.Add(time.Second))
	current := p.snapshot(now.Add(2*time.Second), 2, nil, nil).IPv4.Mapping[1]
	if current.EndpointStability != "changed" || current.MappingBehavior != "unknown" || current.LastChanged.IsZero() {
		t.Fatalf("temporal endpoint change was converted into a NAT mapping claim: %+v", current)
	}
	oldGeneration := p.snapshot(now.Add(2*time.Second), 3, nil, nil).IPv4.Mapping[1]
	if oldGeneration.MappingBehavior != "unknown" || oldGeneration.SampleCount != 0 || len(oldGeneration.RecentSamples) != 2 || oldGeneration.RecentSamples[0].Current {
		t.Fatalf("old-generation evidence was used as current: %+v", oldGeneration)
	}
}

func TestNATAllocatorSequenceRemainsUnknownWithoutAllocationEventProvenance(t *testing.T) {
	now := time.Now()
	tests := []struct {
		name  string
		ports []int
	}{
		{name: "constant increment", ports: []int{42000, 42001, 42002, 42003}},
		{name: "variable increment", ports: []int{42000, 42002, 42005, 42009}},
		{name: "non monotonic", ports: []int{42000, 42002, 42001, 42004}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := newNATBehaviorProfiler()
			for index, port := range tt.ports {
				recordNATTestSampleWithLocalPort(p, 3478+index, port, 41000, now.Add(time.Duration(index)*time.Second), 7)
			}
			got := p.snapshot(now.Add(time.Minute), 7, nil, nil).IPv4.Mapping[1].AllocatorEvidence
			if got.ObservedSequence != "unknown" || got.EvidenceSufficient || got.Confidence != "unknown" ||
				got.PredictionEligible || got.SequenceSampleCount != 0 {
				t.Fatalf("unattributed observation sequence was classified: %+v", got)
			}
			if got.PreservationObservation != "no-match-in-observed-samples" || got.PreservationConfidence != "low" {
				t.Fatalf("observed local/mapped port comparison was not retained: %+v", got)
			}
		})
	}
}

func TestNATAllocatorEvidenceDoesNotInferSequenceFromOnePreservedPort(t *testing.T) {
	now := time.Now()
	p := newNATBehaviorProfiler()
	recordNATTestSampleWithLocalPort(p, 3478, 41000, 41000, now, 3)
	got := p.snapshot(now.Add(time.Second), 3, nil, nil).IPv4.Mapping[1].AllocatorEvidence
	if got.ObservedSequence != "unknown" || got.EvidenceSufficient || got.PredictionEligible ||
		got.PreservationObservation != "matched-in-all-observed-samples" || got.PreservationConfidence != "low" || got.PreservationMatchCount != 1 {
		t.Fatalf("one port-preserving sample was over-interpreted: %+v", got)
	}
}

func TestNATBehaviorExpiredSamplesRemainHistoricalButDoNotClassify(t *testing.T) {
	now := time.Now()
	p := newNATBehaviorProfiler()
	old := now.Add(-natProfileSampleTTL - time.Second)
	recordNATTestSample(p, "1.1.1.1", 3478, "72.56.124.34", 41000, old, 2)
	recordNATTestSample(p, "1.1.1.1", 3479, "72.56.124.34", 41000, old, 2)
	recordNATTestSample(p, "9.9.9.9", 3478, "72.56.124.34", 41000, old, 2)

	profile := p.snapshot(now, 2, nil, nil)
	udp := profile.IPv4.Mapping[1]
	if udp.MappingBehavior != "unknown" || udp.SampleCount != 0 {
		t.Fatalf("expired observations contributed to the current mapping profile: %+v", udp)
	}
	if len(udp.RecentSamples) != 3 {
		t.Fatalf("expired observations were discarded instead of retained as history: %+v", udp.RecentSamples)
	}
	for _, sample := range udp.RecentSamples {
		if sample.Current || sample.Status != "expired" {
			t.Fatalf("expired observation was reported current: %+v", sample)
		}
	}
}

func TestCandidateFreshnessUsesOriginalExpiryAndGeneration(t *testing.T) {
	now := time.Now()
	p := newNATBehaviorProfiler()
	target := natTestUDP("1.1.1.1", 3478)
	p.recordMapping("distributed-stun", natTestUDP("72.56.124.34", 41000), target, "udp", "shared-udp-0-test", 1, 3, now.Add(-3*time.Second))
	p.recordMapping("distributed-stun", natTestUDP("72.56.124.34", 41001), target, "udp", "shared-udp-0-test", 1, 3, now.Add(-time.Second))
	candidate := coordination.Candidate{PeerID: "peer", Family: "ipv4", Transport: "quic-v1", Source: coordination.SourceObserved,
		ObservedAt: now.Add(-2 * time.Second), ExpiresAt: now.Add(20 * time.Second), NetworkGeneration: 3, SocketID: "shared-udp-0-test", SocketGeneration: 1}
	remote := InteractiveCandidateDiagnostic{PeerID: "remote", Side: "remote", Family: "ipv4", Transport: "quic-v1", Source: "identify",
		ObservedAt: now.Add(-3 * time.Second), ExpiresAt: now.Add(20 * time.Second), NetworkGeneration: 99, SocketGeneration: 1}
	decisions := buildCandidateFreshness(now, 3, []coordination.Candidate{candidate}, []InteractiveCandidateDiagnostic{remote}, p.samples)
	if len(decisions) != 2 {
		t.Fatalf("freshness diagnostics length = %d", len(decisions))
	}
	byPeer := map[string]CandidateFreshnessDiagnostic{}
	for _, decision := range decisions {
		byPeer[decision.PeerID] = decision
	}
	if got := byPeer["peer"]; got.Decision != "refresh_before_use" || got.Reason != "the mapped endpoint changed after this candidate was observed" || got.ExpiresAt != candidate.ExpiresAt {
		t.Fatalf("local candidate freshness was extended or change was missed: %+v", got)
	}
	if got := byPeer["remote"]; got.Decision != "use_until_original_expiry" || got.NetworkGeneration != 99 {
		t.Fatalf("remote generation was compared to local generation: %+v", got)
	}
}

func TestNATProfilerBoundsEvidenceAndKeepsReachabilityUnknown(t *testing.T) {
	now := time.Now()
	p := newNATBehaviorProfiler()
	for i := 0; i < maxNATProfileSamples+20; i++ {
		recordNATTestSample(p, "1.1.1.1", 3478+i, "72.56.124.34", 41000, now.Add(time.Duration(i)*time.Millisecond), 1)
	}
	for i := 0; i < maxPeerAssistedRejections+9; i++ {
		p.recordPeerAssisted(false, "peer", "local-validation", "observation_expired", now.Add(time.Duration(i)*time.Second))
	}
	profile := p.snapshot(now.Add(time.Minute), 1, nil, nil)
	udp := profile.IPv4.Mapping[1]
	if udp.SampleCount > maxNATProfileSamples || len(udp.RecentSamples) > maxNATProfileSamples {
		t.Fatalf("mapping samples are not bounded: %+v", udp)
	}
	if profile.IPv4.Mapping[1].FilteringBehavior != "unknown" || profile.IPv6.Mapping[1].MappingBehavior != "unknown" || profile.IPv4.AsymmetricAccessibility != "unknown" {
		t.Fatalf("incomplete evidence produced a classification: %+v", profile)
	}
	if profile.PeerAssisted.RejectedCount != maxPeerAssistedRejections+9 || len(profile.PeerAssisted.RecentFailures) != maxPeerAssistedRejections {
		t.Fatalf("peer-assisted diagnostics bounds/counters incorrect: %+v", profile.PeerAssisted)
	}
}

func TestPeerAssistedControlFailureCodesAreStable(t *testing.T) {
	tests := map[string]string{
		"endpoint observation identity or request ID mismatch":      "request_or_identity_mismatch",
		"endpoint observation is stale or has an invalid timestamp": "response_timestamp_invalid",
		"endpoint observation transport is unsupported":             "response_transport_invalid",
		"peer observation request is rate limited":                  "request_rate_limited",
		"peer observation requires an existing direct connection":   "no_authenticated_direct_connection",
		"open control stream failed":                                "control_stream_failure",
	}
	for message, want := range tests {
		if got := peerAssistedControlFailureCode(fmt.Errorf("%s", message)); got != want {
			t.Errorf("peerAssistedControlFailureCode(%q) = %q, want %q", message, got, want)
		}
	}
}

func TestPeerConnectivityEvidenceIsPeerSpecificAndRequiresAuthenticatedKey(t *testing.T) {
	peerA, _, keyA := natEvidenceIdentity(t)
	peerB, _, keyB := natEvidenceIdentity(t)
	now := time.Now()
	profiler := newNATBehaviorProfiler()
	profiler.recordAuthenticatedConnection(natEvidenceConnection(t, peerA,
		keyA, "/ip4/198.51.100.20/udp/51000/quic-v1/p2p/"+peerA.String()), 3,
		"shared-udp-0", 1, "shared-quic-udp-listener", now)
	profiler.recordAuthenticatedConnection(natEvidenceConnection(t, peerB,
		keyB, "/ip4/198.51.100.30/udp/52000/quic-v1/p2p/"+peerB.String()), 3,
		"shared-udp-0", 1, "shared-quic-udp-listener", now.Add(time.Second))
	profiler.recordRecoveryFailure(peerA.String(), "quic-v1", "connection_attempt_timed_out", 3, now.Add(2*time.Second))
	// A Peer ID/public-key mismatch is rejected even if the caller supplies
	// plausible connection addresses and transport metadata.
	profiler.recordAuthenticatedConnection(natEvidenceConnection(t, peerA, keyB,
		"/ip4/198.51.100.20/udp/51000/quic-v1/p2p/"+peerA.String()), 3,
		"shared-udp-0", 1, "shared-quic-udp-listener", now.Add(3*time.Second))

	profile := profiler.snapshot(now.Add(4*time.Second), 3, nil, nil, map[string]uint64{"shared-udp-0": 1})
	byPeer := map[string][]PeerConnectivityEvidence{}
	for _, evidence := range profile.PeerConnectivity {
		byPeer[evidence.PeerID] = append(byPeer[evidence.PeerID], evidence)
	}
	if len(byPeer[peerA.String()]) != 2 || len(byPeer[peerB.String()]) != 1 {
		t.Fatalf("peer evidence was mixed or unauthenticated evidence was accepted: %+v", byPeer)
	}
	var connected PeerConnectivityEvidence
	for _, evidence := range byPeer[peerA.String()] {
		if evidence.EvidenceType == "connection-path" {
			connected = evidence
		}
	}
	if connected.PeerID != peerA.String() || connected.Transport != "quic-v1" || connected.AddressFamily != "ipv4" ||
		connected.LocalEndpoint == "" || connected.RemoteEndpoint == "" || connected.SocketID != "shared-udp-0" ||
		connected.SocketProvenance != "shared-quic-udp-listener" || !connected.AuthenticatedConnection ||
		connected.ConnectionType != "direct" || connected.Outcome != "authenticated-connection-success" || !connected.Fresh {
		t.Fatalf("authenticated direct path evidence incomplete: %+v", connected)
	}
	for _, evidence := range byPeer[peerA.String()] {
		if evidence.EvidenceType == "recovery-attempt" && (evidence.FailureReason != "connection_attempt_timed_out" || evidence.RemoteEndpoint != "") {
			t.Fatalf("aggregate recovery failure was misattributed to an endpoint: %+v", evidence)
		}
	}
}

func TestPeerConnectivityAttemptFailureStoresOnlyPeerBoundCategory(t *testing.T) {
	remote, _, _ := natEvidenceIdentity(t)
	profiler := newNATBehaviorProfiler()
	node := &Node{natProfiler: profiler, reachability: newReachabilityManager()}
	node.recordConnectivityAttemptFailure(remote, "interactive-v3-attempt", "interactive-invite-v3", "",
		errors.New("dial to 198.51.100.20:51000 failed with sensitive detail"))
	profile := profiler.snapshot(time.Now(), 0, nil, nil)
	if len(profile.PeerConnectivity) != 1 {
		t.Fatalf("failed attempt evidence missing: %+v", profile.PeerConnectivity)
	}
	evidence := profile.PeerConnectivity[0]
	if evidence.PeerID != remote.String() || evidence.EvidenceType != "interactive-v3-attempt" || evidence.Source != "interactive-invite-v3" ||
		evidence.Outcome != "attempt-failed" || evidence.FailureReason != "connection_attempt_failed" ||
		evidence.LocalEndpoint != "" || evidence.RemoteEndpoint != "" || strings.Contains(evidence.FailureReason, "198.51.100.20") {
		t.Fatalf("attempt evidence leaked or misattributed error details: %+v", evidence)
	}
}

func TestPeerConnectivityClassifiesDirectRelayAndDCUtRSeparately(t *testing.T) {
	target, _, targetKey := natEvidenceIdentity(t)
	relay, _, _ := natEvidenceIdentity(t)
	now := time.Now()
	profiler := newNATBehaviorProfiler()
	direct := natEvidenceConnection(t, target, targetKey,
		"/ip4/198.51.100.20/udp/51000/quic-v1/p2p/"+target.String())
	relayed := natEvidenceConnection(t, target, targetKey,
		"/ip4/203.0.113.10/tcp/4001/p2p/"+relay.String()+"/p2p-circuit/p2p/"+target.String())
	profiler.recordAuthenticatedConnection(direct, 5, "shared-udp-0", 1, "shared-quic-udp-listener", now)
	profiler.recordAuthenticatedConnection(relayed, 5, "shared-udp-0", 1, "shared-quic-udp-listener", now.Add(time.Second))
	profiler.recordDCUtRResult(target.String(), "direct-dial-succeeded", 5, now.Add(2*time.Second))
	profiler.recordDCUtRResult(target.String(), "hole-punch-succeeded", 5, now.Add(3*time.Second))
	profile := profiler.snapshot(now.Add(4*time.Second), 5, nil, nil, map[string]uint64{"shared-udp-0": 1})
	var sawDirectPath, sawRelayPath, sawOrdinaryDial, sawHolePunch bool
	for _, evidence := range profile.PeerConnectivity {
		switch {
		case evidence.EvidenceType == "connection-path" && evidence.ConnectionType == "direct":
			sawDirectPath = true
			if evidence.DCUtRResult != "not-confirmed" {
				t.Fatalf("ordinary Direct path was misreported as confirmed DCUtR: %+v", evidence)
			}
		case evidence.EvidenceType == "connection-path" && evidence.ConnectionType == "relay":
			sawRelayPath = true
			if evidence.DCUtRResult != "not-applicable" {
				t.Fatalf("Relay path was classified as DCUtR: %+v", evidence)
			}
		case evidence.EvidenceType == "dcutr-tracer" && evidence.DCUtRResult == "not-required":
			sawOrdinaryDial = true
		case evidence.EvidenceType == "dcutr-tracer" && evidence.DCUtRResult == "succeeded" && evidence.Outcome == "dcutr-succeeded":
			sawHolePunch = true
		}
	}
	if !sawDirectPath || !sawRelayPath || !sawOrdinaryDial || !sawHolePunch {
		t.Fatalf("Direct/Relay/DCUtR evidence was not kept distinct: %+v", profile.PeerConnectivity)
	}
}

func TestPeerConnectivityFreshnessTracksTTLAndNetworkSocketGenerations(t *testing.T) {
	remote, _, remoteKey := natEvidenceIdentity(t)
	profiler := newNATBehaviorProfiler()
	now := time.Now()
	profiler.recordAuthenticatedConnection(natEvidenceConnection(t, remote, remoteKey,
		"/ip4/198.51.100.20/udp/51000/quic-v1/p2p/"+remote.String()), 7,
		"shared-udp-0", 1, "shared-quic-udp-listener", now.Add(-time.Second))
	caseSnapshot := func(at time.Time, networkGeneration uint64, sockets map[string]uint64) PeerConnectivityEvidence {
		t.Helper()
		profile := profiler.snapshot(at, networkGeneration, nil, nil, sockets)
		if len(profile.PeerConnectivity) != 1 {
			t.Fatalf("peer evidence missing from snapshot: %+v", profile.PeerConnectivity)
		}
		return profile.PeerConnectivity[0]
	}
	if evidence := caseSnapshot(now, 7, map[string]uint64{"shared-udp-0": 1}); !evidence.Fresh {
		t.Fatalf("fresh path marked stale: %+v", evidence)
	}
	if evidence := caseSnapshot(now, 8, map[string]uint64{"shared-udp-0": 1}); evidence.Fresh || evidence.Freshness != "network-generation-stale" {
		t.Fatalf("network change did not stale path evidence: %+v", evidence)
	}
	if evidence := caseSnapshot(now, 7, map[string]uint64{"shared-udp-0": 2}); evidence.Fresh || evidence.Freshness != "socket-generation-stale" {
		t.Fatalf("socket replacement did not stale path evidence: %+v", evidence)
	}
	if evidence := caseSnapshot(now.Add(peerConnectivityEvidenceTTL+time.Second), 7, map[string]uint64{"shared-udp-0": 1}); evidence.Fresh || evidence.Freshness != "expired" {
		t.Fatalf("expired path evidence stayed fresh: %+v", evidence)
	}
}

func TestPeerConnectivityEvidenceResourceBoundsAndEviction(t *testing.T) {
	profiler := newNATBehaviorProfiler()
	now := time.Now()
	for index := 0; index < maxPeerConnectivityHistory/maxPeerConnectivityPerPeer+2; index++ {
		id, _, _ := natEvidenceIdentity(t)
		for sample := 0; sample < maxPeerConnectivityPerPeer+2; sample++ {
			profiler.recordRecoveryFailure(id.String(), "", "connection_attempt_timed_out", 1,
				now.Add(time.Duration(index*20+sample)*time.Millisecond))
		}
	}
	profiler.mu.RLock()
	counts := make(map[string]int)
	for _, evidence := range profiler.peerConnectivity {
		counts[evidence.PeerID]++
	}
	stored := len(profiler.peerConnectivity)
	profiler.mu.RUnlock()
	if stored > maxPeerConnectivityHistory {
		t.Fatalf("history exceeded global limit: %d", stored)
	}
	for id, count := range counts {
		if count > maxPeerConnectivityPerPeer {
			t.Fatalf("peer %s exceeded per-peer limit: %d", id, count)
		}
	}
	profile := profiler.snapshot(now.Add(time.Second), 1, nil, nil)
	if len(profile.PeerConnectivity) > maxPeerConnectivitySummary {
		t.Fatalf("diagnostic snapshot exceeded its cap: %d", len(profile.PeerConnectivity))
	}
	if recoveryFailureEvidenceCode(fmt.Errorf("connect 198.51.100.20:51000 failed: secret-token")) != "connection_attempt_failed" {
		t.Fatal("raw error details leaked into evidence failure codes")
	}
}

func TestPeerConnectivityConcurrentUpdatesAndCleanup(t *testing.T) {
	remote, _, _ := natEvidenceIdentity(t)
	profiler := newNATBehaviorProfiler()
	now := time.Now()
	var workers sync.WaitGroup
	for worker := 0; worker < 16; worker++ {
		workers.Add(1)
		go func(worker int) {
			defer workers.Done()
			for sample := 0; sample < 16; sample++ {
				at := now.Add(time.Duration(worker*16+sample) * time.Millisecond)
				profiler.recordRecoveryFailure(remote.String(), "quic-v1", "connection_attempt_timed_out", 2, at)
				profiler.recordDCUtRResult(remote.String(), "hole-punch-failed", 2, at.Add(time.Microsecond))
				_ = profiler.snapshot(at.Add(time.Second), 2, nil, nil)
			}
		}(worker)
	}
	workers.Wait()
	profiler.mu.RLock()
	stored := len(profiler.peerConnectivity)
	profiler.mu.RUnlock()
	if stored > maxPeerConnectivityPerPeer {
		t.Fatalf("concurrent evidence updates exceeded per-peer bound: %d", stored)
	}
	profiler.clear()
	profile := profiler.snapshot(now, 2, nil, nil)
	if len(profile.PeerConnectivity) != 0 || !profile.UpdatedAt.IsZero() {
		t.Fatalf("profiler cleanup retained endpoint evidence or timestamps: %+v", profile)
	}
}
