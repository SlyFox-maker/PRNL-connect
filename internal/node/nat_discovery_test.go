package node

import (
	"net"
	"strings"
	"testing"
	"time"

	"github.com/pornaul/pornaul/internal/portmapping"
)

func TestHairpinProbeRequiresExactOwnObservedMapping(t *testing.T) {
	observation := ExternalSTUNObservation{Status: "observed · unverified",
		Endpoint: "/ip4/8.8.4.4/udp/4100/quic-v1"}
	if !matchesExternalSTUNMapping(observation, &net.UDPAddr{IP: net.IPv4(8, 8, 4, 4), Port: 4100}) {
		t.Fatal("exact external observation was not tied to its own UDP socket mapping")
	}
	for name, mapped := range map[string]*net.UDPAddr{
		"different address": {IP: net.IPv4(8, 8, 8, 8), Port: 4100},
		"different port":    {IP: net.IPv4(8, 8, 4, 4), Port: 4101},
		"nil mapping":       nil,
	} {
		t.Run(name, func(t *testing.T) {
			if matchesExternalSTUNMapping(observation, mapped) {
				t.Fatal("hairpin probe accepted an endpoint other than its exact own STUN observation")
			}
		})
	}
}

func TestNATSelfDiscoveryPreservesGenerationProvenance(t *testing.T) {
	now := time.Date(2026, time.January, 2, 3, 4, 5, 0, time.UTC)
	profile := NATBehaviorProfile{UpdatedAt: now, NetworkGeneration: 17,
		IPv4: NATFamilyProfile{Family: "ipv4", AutoNATStatus: "public", AutoNATSource: "libp2p-autonat",
			AutoNATCheckedAt: now.Add(-time.Minute), AutoNATCurrent: true,
			InboundDirectSuccesses: 1, LastInboundDirect: now.Add(-time.Minute),
			Mapping: []NATTransportProfile{{Transport: "udp", SocketGeneration: 4,
				MappingBehavior: "endpoint-independent", MappingConfidence: "medium",
				EndpointStability: "stable", SampleCount: 3, LastObserved: now.Add(-time.Minute)}}},
		IPv6: emptyNATFamily("ipv6")}

	listeners := []string{"/ip4/0.0.0.0/tcp/1000", "/ip4/0.0.0.0/udp/1001/quic-v1"}
	report := buildNATSelfDiscovery(profile, portmapping.Snapshot{}, listeners, now)
	if got := report.IPv4.AutoNAT.NetworkGeneration; got != 17 {
		t.Fatalf("AutoNAT network generation = %d, want profile generation 17", got)
	}
	if got := report.IPv4.AuthenticatedInboundDirect.NetworkGeneration; got != 17 {
		t.Fatalf("authenticated path network generation = %d, want profile generation 17", got)
	}
	transport := report.IPv4.Transports[0]
	if report.IPv4.LocalAddressAvailability.Value != "local-listener-present" || transport.LocalAvailability.Value != "local-udp-listener-present" {
		t.Fatalf("local listener evidence was not summarized safely: family=%+v transport=%+v", report.IPv4.LocalAddressAvailability, transport.LocalAvailability)
	}
	if got := transport.Mapping.NetworkGeneration; got != 17 {
		t.Fatalf("mapping network generation = %d, want profile generation 17", got)
	}
	if got := transport.Mapping.SocketGeneration; got != 4 {
		t.Fatalf("mapping socket generation = %d, want socket generation 4", got)
	}
	if transport.Filtering.Status != "unknown" || report.Hairpin.Status != "unknown" || report.NestedNAT.Status != "unknown" {
		t.Fatal("unsupported behavior was promoted from unknown")
	}
	if strings.Contains(transport.Mapping.Value, ".") {
		t.Fatalf("self-discovery exposed an endpoint-like value: %q", transport.Mapping.Value)
	}
}

func TestNATSelfDiscoveryExpiresUnsupportedAndStaleObservations(t *testing.T) {
	now := time.Date(2026, time.January, 2, 3, 4, 5, 0, time.UTC)
	profile := NATBehaviorProfile{NetworkGeneration: 8,
		IPv4: NATFamilyProfile{Family: "ipv4", AutoNATCurrent: true, AutoNATStatus: "public",
			AutoNATCheckedAt:       now.Add(-reachabilityLifetime - time.Second),
			InboundDirectSuccesses: 1, LastInboundDirect: now.Add(-peerConnectivityEvidenceTTL - time.Second),
			Mapping: []NATTransportProfile{{Transport: "udp", SocketGeneration: 2, MappingBehavior: "endpoint-independent",
				EndpointStability: "stable", SampleCount: 2, LastObserved: now.Add(-natProfileSampleTTL - time.Second)}},
		},
		IPv6: NATFamilyProfile{Family: "ipv6", AutoNATCurrent: true, AutoNATStatus: "unknown", AutoNATCheckedAt: now}}

	report := buildNATSelfDiscovery(profile, portmapping.Snapshot{}, nil, now)
	if report.IPv4.AutoNAT.Status != "unknown" || report.IPv4.AuthenticatedInboundDirect.Status != "unknown" {
		t.Fatal("expired observations must remain unknown")
	}
	if report.IPv4.Transports[0].Mapping.Status != "unknown" {
		t.Fatal("stale mapping profile must remain unknown")
	}
	if report.IPv6.AutoNAT.Status != "unknown" {
		t.Fatal("AutoNAT's unknown value must not be presented as an observation")
	}
	if report.IPv4.LocalAddressAvailability.Status != "unknown" {
		t.Fatal("missing local listener snapshot must remain unknown")
	}
}

func TestNATSelfDiscoveryPublishesOnlyFreshHairpinResult(t *testing.T) {
	now := time.Date(2026, time.January, 2, 3, 4, 5, 0, time.UTC)
	n := &Node{natHairpinBySocket: map[string]natHairpinObservation{
		"socket-1": {fact: NATDiscoveryFact{Status: "observed", Value: "returned-to-own-socket", Confidence: "packet-returned",
			Provenance: "shared-socket-self-nonce", ObservedAt: now.Add(-time.Second), ExpiresAt: now.Add(time.Minute),
			NetworkGeneration: 7, SocketGeneration: 3,
			Reason: "the nonce returned to the generation-bound socket; this does not establish external reachability"}},
		"socket-old": {fact: NATDiscoveryFact{Status: "observed", Value: "returned-to-own-socket", Confidence: "packet-returned",
			ObservedAt: now.Add(-externalSTUNCandidateTTL - time.Second), ExpiresAt: now.Add(-time.Second),
			NetworkGeneration: 7, SocketGeneration: 2}},
	}}

	fresh := n.natHairpinSnapshot(7, now)
	if fresh.Status != "observed" || fresh.Provenance != "shared-socket-self-nonce" || fresh.SocketGeneration != 3 {
		t.Fatalf("fresh same-generation hairpin packet evidence was not retained: %+v", fresh)
	}
	if strings.Contains(fresh.Value, ":") || strings.Contains(fresh.Value, ".") {
		t.Fatalf("hairpin summary exposed an endpoint: %q", fresh.Value)
	}
	if !strings.Contains(fresh.Reason, "does not establish external reachability") {
		t.Fatalf("hairpin result lacks the reachability boundary: %q", fresh.Reason)
	}

	stale := n.natHairpinSnapshot(8, now)
	if stale.Status != "unknown" {
		t.Fatalf("old network generation must not be reported as a current hairpin result: %+v", stale)
	}
}
