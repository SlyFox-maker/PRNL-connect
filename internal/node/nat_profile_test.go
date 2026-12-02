package node

import (
	"fmt"
	"testing"
	"time"

	"github.com/pornaul/pornaul/internal/coordination"
)

func natTestUDP(ip string, port int) string {
	return fmt.Sprintf("/ip4/%s/udp/%d", ip, port)
}

func recordNATTestSample(p *natBehaviorProfiler, targetIP string, targetPort int, mappedIP string, mappedPort int, at time.Time, generation uint64) {
	p.recordMapping("external-stun", natTestUDP(mappedIP, mappedPort), natTestUDP(targetIP, targetPort), "udp",
		"shared-udp-0-test", 1, generation, at)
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
