package node

import (
	"net/netip"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/multiformats/go-multiaddr"
	"github.com/pornaul/pornaul/internal/coordination"
	"github.com/pornaul/pornaul/internal/netpolicy"
	"github.com/pornaul/pornaul/internal/portmapping"
)

const (
	maxNATProfileSamples          = 128
	maxNATProfileSummary          = 16
	maxPeerAssistedRejections     = 32
	maxPeerConnectivityHistory    = 128
	maxPeerConnectivityPerPeer    = 8
	maxPeerConnectivitySummary    = 8
	maxConnectivityEndpointLength = 512
	natProfileSampleTTL           = 10 * time.Minute
	peerConnectivityEvidenceTTL   = 30 * time.Minute
)

// NATBehaviorProfile is a local, in-memory summary. It is diagnostic metadata
// and is never added to ControlState, the peer registry, or state propagation.
type NATBehaviorProfile struct {
	UpdatedAt          time.Time                      `json:"updated_at,omitempty"`
	NetworkGeneration  uint64                         `json:"network_generation"`
	IPv4               NATFamilyProfile               `json:"ipv4"`
	IPv6               NATFamilyProfile               `json:"ipv6"`
	PortMappings       []NATPortMappingEvidence       `json:"port_mappings,omitempty"`
	CandidateFreshness []CandidateFreshnessDiagnostic `json:"candidate_freshness,omitempty"`
	PeerAssisted       PeerAssistedProfile            `json:"peer_assisted"`
	PeerConnectivity   []PeerConnectivityEvidence     `json:"peer_connectivity,omitempty"`
	EvidenceLimits     []string                       `json:"evidence_limits"`
}

// PeerConnectivityEvidence is a local observation about one peer and one
// attempted or authenticated path. Fresh means the evidence is recent and
// belongs to current generations; it does not mean the path is still live.
type PeerConnectivityEvidence struct {
	PeerID                  string    `json:"peer_id"`
	EvidenceType            string    `json:"evidence_type"`
	Transport               string    `json:"transport,omitempty"`
	AddressFamily           string    `json:"address_family,omitempty"`
	LocalEndpoint           string    `json:"local_endpoint,omitempty"`
	RemoteEndpoint          string    `json:"remote_endpoint,omitempty"`
	SocketID                string    `json:"socket_id,omitempty"`
	SocketGeneration        uint64    `json:"socket_generation,omitempty"`
	SocketProvenance        string    `json:"socket_provenance,omitempty"`
	NetworkGeneration       uint64    `json:"network_generation"`
	Source                  string    `json:"source"`
	Direction               string    `json:"direction,omitempty"`
	ObservedAt              time.Time `json:"observed_at"`
	ExpiresAt               time.Time `json:"expires_at"`
	Fresh                   bool      `json:"fresh"`
	Freshness               string    `json:"freshness"`
	AuthenticatedConnection bool      `json:"authenticated_connection"`
	ConnectionType          string    `json:"connection_type"`
	Outcome                 string    `json:"outcome"`
	DCUtRResult             string    `json:"dcutr_result,omitempty"`
	FailureReason           string    `json:"failure_reason,omitempty"`
}

type NATFamilyProfile struct {
	Family                  string                `json:"family"`
	AutoNATStatus           string                `json:"autonat_status"`
	AutoNATSource           string                `json:"autonat_source,omitempty"`
	AutoNATCheckedAt        time.Time             `json:"autonat_checked_at,omitempty"`
	AutoNATCurrent          bool                  `json:"autonat_current"`
	AutoNATConfirmedAddrs   int                   `json:"autonat_confirmed_addresses"`
	Mapping                 []NATTransportProfile `json:"mapping"`
	InboundDirectSuccesses  int                   `json:"inbound_direct_successes"`
	OutboundDirectSuccesses int                   `json:"outbound_direct_successes"`
	LastInboundDirect       time.Time             `json:"last_inbound_direct,omitempty"`
	LastOutboundDirect      time.Time             `json:"last_outbound_direct,omitempty"`
	AsymmetricAccessibility string                `json:"asymmetric_accessibility"`
	AsymmetryEvidence       string                `json:"asymmetry_evidence"`
}

type NATPortMappingEvidence struct {
	Protocol     string    `json:"protocol"`
	Family       string    `json:"family"`
	Internal     string    `json:"internal_endpoint"`
	External     string    `json:"external_endpoint,omitempty"`
	Status       string    `json:"status"`
	LastRenewal  time.Time `json:"last_renewal,omitempty"`
	ExpiresAt    time.Time `json:"expires_at,omitempty"`
	Reachability string    `json:"reachability"`
}

type NATTransportProfile struct {
	Transport               string                    `json:"transport"`
	SocketID                string                    `json:"socket_id,omitempty"`
	SocketGeneration        uint64                    `json:"socket_generation,omitempty"`
	MappingBehavior         string                    `json:"mapping_behavior"`
	MappingConfidence       string                    `json:"mapping_confidence"`
	FilteringBehavior       string                    `json:"filtering_behavior"`
	FilteringConfidence     string                    `json:"filtering_confidence"`
	EndpointStability       string                    `json:"endpoint_stability"`
	SampleCount             int                       `json:"sample_count"`
	DistinctDestinations    int                       `json:"distinct_destinations"`
	DistinctMappedEndpoints int                       `json:"distinct_mapped_endpoints"`
	LastObserved            time.Time                 `json:"last_observed,omitempty"`
	LastChanged             time.Time                 `json:"last_changed,omitempty"`
	AllocatorEvidence       NATAllocatorEvidence      `json:"allocator_evidence"`
	Reason                  string                    `json:"reason"`
	RecentSamples           []NATMappingSampleSummary `json:"recent_samples,omitempty"`
	currentSamples          []natMappingSample
}

// NATAllocatorEvidence describes only the port sequence visible in the
// profiler's bounded observations. It is not a classification of all NAT
// allocations or a complete allocation trace; observed patterns remain
// hypotheses and must never be reported as certain NAT behavior.
type NATAllocatorEvidence struct {
	ObservedSequence        string `json:"observed_sequence"`
	SequenceSampleCount     int    `json:"sequence_sample_count"`
	Confidence              string `json:"confidence"`
	EvidenceSufficient      bool   `json:"evidence_sufficient"`
	PreservationObservation string `json:"port_preservation_observation"`
	PreservationConfidence  string `json:"port_preservation_confidence"`
	PreservationSampleCount int    `json:"port_preservation_sample_count"`
	PreservationMatchCount  int    `json:"port_preservation_match_count"`
	PredictionEligible      bool   `json:"prediction_eligible"`
	Reason                  string `json:"reason"`
}

type NATMappingSampleSummary struct {
	Source            string    `json:"source"`
	Destination       string    `json:"destination,omitempty"`
	MappedEndpoint    string    `json:"mapped_endpoint"`
	LocalPort         uint16    `json:"local_port,omitempty"`
	ObservedAt        time.Time `json:"observed_at"`
	NetworkGeneration uint64    `json:"network_generation"`
	SocketGeneration  uint64    `json:"socket_generation,omitempty"`
	SocketID          string    `json:"socket_id,omitempty"`
	Status            string    `json:"status"`
	Current           bool      `json:"current"`
}

type CandidateFreshnessDiagnostic struct {
	PeerID            string    `json:"peer_id"`
	Side              string    `json:"side,omitempty"`
	Family            string    `json:"family"`
	Transport         string    `json:"transport"`
	Source            string    `json:"source"`
	ObservedAt        time.Time `json:"observed_at"`
	ExpiresAt         time.Time `json:"expires_at"`
	Remaining         string    `json:"remaining"`
	NetworkGeneration uint64    `json:"network_generation"`
	SocketGeneration  uint64    `json:"socket_generation,omitempty"`
	Decision          string    `json:"decision"`
	Reason            string    `json:"reason"`
}

type PeerAssistedProfile struct {
	AcceptedCount  uint64                          `json:"accepted_count"`
	RejectedCount  uint64                          `json:"rejected_count"`
	FailureCounts  map[string]uint64               `json:"failure_counts,omitempty"`
	RecentFailures []PeerAssistedFailureDiagnostic `json:"recent_failures,omitempty"`
}

type PeerAssistedFailureDiagnostic struct {
	At     time.Time `json:"at"`
	PeerID string    `json:"peer_id,omitempty"`
	Stage  string    `json:"stage"`
	Reason string    `json:"reason"`
}

type natMappingSample struct {
	Family            string
	Transport         string
	Source            string
	Destination       netip.AddrPort
	Mapped            netip.AddrPort
	LocalPort         uint16
	SocketID          string
	SocketGeneration  uint64
	NetworkGeneration uint64
	At                time.Time
}

type natBehaviorProfiler struct {
	mu               sync.RWMutex
	samples          []natMappingSample
	peerConnectivity []PeerConnectivityEvidence
	accepted         uint64
	rejected         uint64
	failureCounts    map[string]uint64
	recentFailures   []PeerAssistedFailureDiagnostic
	updatedAt        time.Time
}

func newNATBehaviorProfiler() *natBehaviorProfiler {
	return &natBehaviorProfiler{failureCounts: make(map[string]uint64)}
}

func (p *natBehaviorProfiler) recordMapping(source, mappedAddress, targetAddress, transport, socketID string, socketGeneration, networkGeneration uint64, at time.Time) {
	p.recordMappingWithLocalPort(source, mappedAddress, targetAddress, transport, socketID, socketGeneration, networkGeneration, 0, at)
}

func (p *natBehaviorProfiler) recordMappingWithLocalPort(source, mappedAddress, targetAddress, transport, socketID string, socketGeneration, networkGeneration uint64, localPort uint16, at time.Time) {
	if p == nil {
		return
	}
	mapped, family, normalizedTransport, ok := natEndpoint(mappedAddress, transport)
	if !ok {
		return
	}
	destination, destinationFamily, destinationTransport, ok := natEndpoint(targetAddress, transport)
	if !ok || family != destinationFamily || normalizedTransport != destinationTransport || socketID == "" || socketGeneration == 0 || at.IsZero() {
		return
	}
	p.mu.Lock()
	p.samples = append(p.samples, natMappingSample{Family: family, Transport: normalizedTransport, Source: source,
		Destination: destination, Mapped: mapped, LocalPort: localPort, SocketID: socketID, SocketGeneration: socketGeneration,
		NetworkGeneration: networkGeneration, At: at})
	if len(p.samples) > maxNATProfileSamples {
		p.samples = append([]natMappingSample(nil), p.samples[len(p.samples)-maxNATProfileSamples:]...)
	}
	p.updatedAt = at
	p.mu.Unlock()
}

func natEndpoint(raw, transport string) (netip.AddrPort, string, string, bool) {
	if endpoint, err := netip.ParseAddrPort(raw); err == nil {
		ip := endpoint.Addr().Unmap()
		if endpoint.Port() == 0 || !ip.IsValid() || ip.Is4In6() {
			return netip.AddrPort{}, "", "", false
		}
		family := "ipv6"
		if ip.Is4() {
			family = "ipv4"
		}
		normalized := "udp"
		if transport == "tcp" || transport == "libp2p-tcp" {
			normalized = "tcp"
		} else if transport != "udp" && transport != "quic-v1" && transport != "libp2p-quic-v1" {
			return netip.AddrPort{}, "", "", false
		}
		return netip.AddrPortFrom(ip, endpoint.Port()), family, normalized, true
	}
	address, err := multiaddr.NewMultiaddr(raw)
	if err != nil || address == nil {
		return netip.AddrPort{}, "", "", false
	}
	if _, err := address.ValueForProtocol(multiaddr.P_CIRCUIT); err == nil {
		return netip.AddrPort{}, "", "", false
	}
	if base, _ := peer.SplitAddr(address); base != nil {
		address = base
	}
	var rawIP string
	if value, valueErr := address.ValueForProtocol(multiaddr.P_IP4); valueErr == nil {
		rawIP = value
	} else if value, valueErr := address.ValueForProtocol(multiaddr.P_IP6); valueErr == nil {
		rawIP = value
	} else {
		return netip.AddrPort{}, "", "", false
	}
	ip, err := netip.ParseAddr(rawIP)
	if err != nil || !ip.IsValid() || ip.Is4In6() {
		return netip.AddrPort{}, "", "", false
	}
	portProtocol := multiaddr.P_UDP
	normalizedTransport := "udp"
	if transport == "tcp" || transport == "libp2p-tcp" {
		portProtocol = multiaddr.P_TCP
		normalizedTransport = "tcp"
	} else if transport != "udp" && transport != "quic-v1" && transport != "libp2p-quic-v1" {
		return netip.AddrPort{}, "", "", false
	}
	portText, err := address.ValueForProtocol(portProtocol)
	port, parseErr := strconv.ParseUint(portText, 10, 16)
	if err != nil || parseErr != nil || port == 0 {
		return netip.AddrPort{}, "", "", false
	}
	family := "ipv6"
	if ip.Is4() {
		family = "ipv4"
	}
	return netip.AddrPortFrom(ip, uint16(port)), family, normalizedTransport, true
}

func natLocalPortFromMultiaddr(address multiaddr.Multiaddr, transport string) uint16 {
	if address == nil {
		return 0
	}
	protocol := multiaddr.P_UDP
	if transport == "tcp" || transport == "libp2p-tcp" {
		protocol = multiaddr.P_TCP
	}
	text, err := address.ValueForProtocol(protocol)
	port, parseErr := strconv.ParseUint(text, 10, 16)
	if err != nil || parseErr != nil || port == 0 {
		return 0
	}
	return uint16(port)
}

func isPublicNATEndpoint(endpoint netip.AddrPort) bool {
	ip := endpoint.Addr()
	if !endpoint.IsValid() || !ip.IsGlobalUnicast() || ip.IsPrivate() || ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsUnspecified() || ip.IsMulticast() {
		return false
	}
	if ip.Is6() {
		return netpolicy.IsPublicIPv6(ip)
	}
	return true
}

func (p *natBehaviorProfiler) recordAuthenticatedConnection(conn network.Conn, networkGeneration uint64, socketID string, socketGeneration uint64, socketProvenance string, at time.Time) {
	if p == nil || conn == nil || at.IsZero() {
		return
	}
	remotePeer, remoteKey := conn.RemotePeer(), conn.RemotePublicKey()
	if remotePeer == "" || remoteKey == nil {
		return
	}
	derivedPeer, err := peer.IDFromPublicKey(remoteKey)
	if err != nil || derivedPeer != remotePeer {
		return
	}
	local, remote := conn.LocalMultiaddr(), conn.RemoteMultiaddr()
	if local == nil || remote == nil {
		return
	}
	localEndpoint, remoteEndpoint := local.String(), remote.String()
	if len(localEndpoint) > maxConnectivityEndpointLength || len(remoteEndpoint) > maxConnectivityEndpointLength {
		return
	}
	transport := conn.ConnState().Transport
	if isSecureWebsocketAddress(remote) {
		transport = "wss"
	}
	if !validEvidenceToken(transport, 64) {
		transport = strings.TrimPrefix(transportFor(remote), "libp2p-")
	}
	if !validEvidenceToken(transport, 64) {
		transport = ""
	}
	family := evidenceAddressFamily(local)
	if family == "" {
		family = evidenceAddressFamily(remote)
	}
	if family == "" {
		return
	}
	direction := "unknown"
	if conn.Stat().Direction == network.DirInbound {
		direction = "inbound"
	} else if conn.Stat().Direction == network.DirOutbound {
		direction = "outbound"
	}
	connectionType := "direct"
	if _, err := remote.ValueForProtocol(multiaddr.P_CIRCUIT); err == nil {
		connectionType = "relay"
	}
	evidence := PeerConnectivityEvidence{
		PeerID: remotePeer.String(), EvidenceType: "connection-path", Transport: transport, AddressFamily: family,
		LocalEndpoint: localEndpoint, RemoteEndpoint: remoteEndpoint, SocketID: socketID, SocketGeneration: socketGeneration,
		SocketProvenance: boundedEvidenceText(socketProvenance, 64), NetworkGeneration: networkGeneration,
		Source: "libp2p-connection-event", Direction: direction, ObservedAt: at, AuthenticatedConnection: true,
		ConnectionType: connectionType, Outcome: "authenticated-connection-success",
	}
	if connectionType == "direct" {
		evidence.DCUtRResult = "not-confirmed"
	} else {
		evidence.DCUtRResult = "not-applicable"
	}
	p.recordPeerConnectivity(evidence)
}

func evidenceAddressFamily(address multiaddr.Multiaddr) string {
	if address == nil {
		return ""
	}
	if _, err := address.ValueForProtocol(multiaddr.P_IP4); err == nil {
		return "ipv4"
	}
	if _, err := address.ValueForProtocol(multiaddr.P_IP6); err == nil {
		return "ipv6"
	}
	return ""
}

func validEvidenceToken(value string, maxLength int) bool {
	if value == "" || len(value) > maxLength {
		return false
	}
	for _, char := range value {
		if !(char >= 'a' && char <= 'z' || char >= 'A' && char <= 'Z' || char >= '0' && char <= '9' || char == '-' || char == '_' || char == '.') {
			return false
		}
	}
	return true
}

func boundedEvidenceText(value string, maxLength int) string {
	if validEvidenceToken(value, maxLength) {
		return value
	}
	return ""
}

func (p *natBehaviorProfiler) recordPeerConnectivity(evidence PeerConnectivityEvidence) {
	if p == nil || evidence.ObservedAt.IsZero() {
		return
	}
	if _, err := peer.Decode(evidence.PeerID); err != nil {
		return
	}
	if !validEvidenceToken(evidence.EvidenceType, 64) || !validEvidenceToken(evidence.Source, 64) || !validEvidenceToken(evidence.Outcome, 64) {
		return
	}
	if len(evidence.LocalEndpoint) > maxConnectivityEndpointLength || len(evidence.RemoteEndpoint) > maxConnectivityEndpointLength {
		return
	}
	evidence.Transport = boundedEvidenceText(evidence.Transport, 64)
	evidence.SocketID = boundedEvidenceText(evidence.SocketID, 128)
	evidence.SocketProvenance = boundedEvidenceText(evidence.SocketProvenance, 64)
	evidence.FailureReason = boundedEvidenceText(evidence.FailureReason, 64)
	if !validEvidenceToken(evidence.ConnectionType, 16) {
		evidence.ConnectionType = "unknown"
	}
	if evidence.AddressFamily != "ipv4" && evidence.AddressFamily != "ipv6" {
		evidence.AddressFamily = ""
	}
	if evidence.Direction != "inbound" && evidence.Direction != "outbound" {
		evidence.Direction = ""
	}
	evidence.DCUtRResult = boundedEvidenceText(evidence.DCUtRResult, 32)
	evidence.ExpiresAt = evidence.ObservedAt.Add(peerConnectivityEvidenceTTL)
	p.mu.Lock()
	p.appendPeerConnectivityLocked(evidence)
	p.updatedAt = evidence.ObservedAt
	p.mu.Unlock()
}

func (p *natBehaviorProfiler) peerConnectivityFor(peerID string) []PeerConnectivityEvidence {
	if p == nil || peerID == "" {
		return nil
	}
	p.mu.RLock()
	defer p.mu.RUnlock()
	result := make([]PeerConnectivityEvidence, 0, maxPeerConnectivityPerPeer)
	for _, item := range p.peerConnectivity {
		if item.PeerID == peerID {
			result = append(result, item)
		}
	}
	return result
}

func (p *natBehaviorProfiler) appendPeerConnectivityLocked(evidence PeerConnectivityEvidence) {
	peerCount := 0
	for _, previous := range p.peerConnectivity {
		if previous.PeerID == evidence.PeerID {
			peerCount++
		}
	}
	if peerCount >= maxPeerConnectivityPerPeer {
		for index, previous := range p.peerConnectivity {
			if previous.PeerID == evidence.PeerID {
				p.peerConnectivity = append(p.peerConnectivity[:index], p.peerConnectivity[index+1:]...)
				break
			}
		}
	}
	if len(p.peerConnectivity) >= maxPeerConnectivityHistory {
		p.peerConnectivity = append([]PeerConnectivityEvidence(nil), p.peerConnectivity[1:]...)
	}
	p.peerConnectivity = append(p.peerConnectivity, evidence)
}

func (p *natBehaviorProfiler) recordRecoveryFailure(peerID, transport, reason string, networkGeneration uint64, at time.Time) {
	p.recordFailedAttempt(peerID, "recovery-attempt", "recovery", transport, reason, networkGeneration, at)
}

func (p *natBehaviorProfiler) recordFailedAttempt(peerID, evidenceType, source, transport, reason string, networkGeneration uint64, at time.Time) {
	if !validEvidenceToken(reason, 64) {
		return
	}
	p.recordPeerConnectivity(PeerConnectivityEvidence{
		PeerID: peerID, EvidenceType: evidenceType, Transport: transport, NetworkGeneration: networkGeneration,
		Source: source, ObservedAt: at, ConnectionType: "unknown", Outcome: "attempt-failed", FailureReason: reason,
	})
}

func (p *natBehaviorProfiler) recordDCUtRResult(peerID, event string, networkGeneration uint64, at time.Time) {
	result, outcome, connectionType, failureReason, ok := dcutrEvidenceResult(event)
	if !ok {
		return
	}
	p.recordPeerConnectivity(PeerConnectivityEvidence{
		PeerID: peerID, EvidenceType: "dcutr-tracer", NetworkGeneration: networkGeneration, Source: "libp2p-dcutr-tracer",
		ObservedAt: at, ConnectionType: connectionType, Outcome: outcome, DCUtRResult: result, FailureReason: failureReason,
	})
}

func dcutrEvidenceResult(event string) (result, outcome, connectionType, failureReason string, ok bool) {
	switch event {
	case "direct-dial-succeeded":
		return "not-required", "direct-dial-succeeded", "direct", "", true
	case "direct-dial-failed":
		return "fallback-pending", "direct-dial-failed", "unknown", "direct_dial_failed", true
	case "hole-punch-coordinated":
		return "coordinated", "dcutr-coordinated", "unknown", "", true
	case "hole-punch-attempt-started":
		return "attempt-started", "dcutr-attempt-started", "unknown", "", true
	case "hole-punch-succeeded":
		return "succeeded", "dcutr-succeeded", "direct", "", true
	case "hole-punch-failed":
		return "failed", "dcutr-failed", "unknown", "dcutr_failed", true
	case "hole-punch-candidate-unavailable":
		return "candidate-unavailable", "dcutr-setup-failed", "unknown", "candidate_unavailable", true
	case "hole-punch-setup-failed":
		return "setup-failed", "dcutr-setup-failed", "unknown", "setup_failed", true
	default:
		return "", "", "", "", false
	}
}

func (p *natBehaviorProfiler) clear() {
	if p == nil {
		return
	}
	p.mu.Lock()
	p.samples = nil
	p.peerConnectivity = nil
	p.accepted = 0
	p.rejected = 0
	p.failureCounts = make(map[string]uint64)
	p.recentFailures = nil
	p.updatedAt = time.Time{}
	p.mu.Unlock()
}

func (p *natBehaviorProfiler) recordPeerAssisted(accepted bool, peerID, stage, reason string, at time.Time) {
	if p == nil {
		return
	}
	if at.IsZero() {
		at = time.Now()
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if accepted {
		p.accepted++
		p.updatedAt = at
		return
	}
	if reason == "" {
		reason = "unspecified"
	}
	p.rejected++
	p.failureCounts[reason]++
	p.recentFailures = append(p.recentFailures, PeerAssistedFailureDiagnostic{At: at, PeerID: peerID, Stage: stage, Reason: reason})
	if len(p.recentFailures) > maxPeerAssistedRejections {
		p.recentFailures = append([]PeerAssistedFailureDiagnostic(nil), p.recentFailures[len(p.recentFailures)-maxPeerAssistedRejections:]...)
	}
	p.updatedAt = at
}

func (p *natBehaviorProfiler) snapshot(now time.Time, networkGeneration uint64, candidates []coordination.Candidate, interactive []InteractiveCandidateDiagnostic, currentSocketGenerations ...map[string]uint64) NATBehaviorProfile {
	result := NATBehaviorProfile{NetworkGeneration: networkGeneration, IPv4: emptyNATFamily("ipv4"), IPv6: emptyNATFamily("ipv6"),
		EvidenceLimits: []string{
			"Filtering behavior remains Unknown: passive observations and successful connections cannot distinguish filtering subtypes; no additional probes are sent.",
			"A mapped endpoint observation is not proof of inbound reachability or a reusable endpoint for another peer.",
			"Only observations from the current network and matching transport socket generations contribute to current classification; prior evidence is retained as history.",
			"Peer connectivity evidence is local, bounded, and expires; freshness is not proof that a path remains live. Only the active Neighbor state represents a live connection.",
		}}
	if now.IsZero() {
		now = time.Now()
	}
	if p == nil {
		return result
	}
	p.mu.RLock()
	result.UpdatedAt = p.updatedAt
	samples := slices.Clone(p.samples)
	peerConnectivity := slices.Clone(p.peerConnectivity)
	result.PeerAssisted = PeerAssistedProfile{AcceptedCount: p.accepted, RejectedCount: p.rejected,
		FailureCounts: make(map[string]uint64, len(p.failureCounts)), RecentFailures: slices.Clone(p.recentFailures)}
	for reason, count := range p.failureCounts {
		result.PeerAssisted.FailureCounts[reason] = count
	}
	p.mu.RUnlock()
	var activeSocketGenerations map[string]uint64
	if len(currentSocketGenerations) > 0 {
		activeSocketGenerations = currentSocketGenerations[0]
	}
	for _, sample := range samples {
		family := &result.IPv6
		if sample.Family == "ipv4" {
			family = &result.IPv4
		}
		transport := getNATTransport(family, sample.Transport)
		socketCurrent := true
		if sample.SocketID != "" && sample.SocketGeneration != 0 && activeSocketGenerations != nil {
			currentGeneration, exists := activeSocketGenerations[sample.SocketID]
			socketCurrent = exists && currentGeneration == sample.SocketGeneration
		}
		current := sample.NetworkGeneration == networkGeneration && !sample.At.After(now) && now.Sub(sample.At) <= natProfileSampleTTL && socketCurrent
		status := "current"
		if sample.NetworkGeneration != networkGeneration {
			status = "network-generation-stale"
		} else if sample.At.After(now) {
			status = "invalid-future-timestamp"
		} else if now.Sub(sample.At) > natProfileSampleTTL {
			status = "expired"
		} else if !socketCurrent {
			status = "socket-generation-stale"
		}
		transport.RecentSamples = append(transport.RecentSamples, NATMappingSampleSummary{Source: sample.Source,
			Destination: sample.Destination.String(), MappedEndpoint: sample.Mapped.String(), LocalPort: sample.LocalPort, ObservedAt: sample.At,
			NetworkGeneration: sample.NetworkGeneration, SocketGeneration: sample.SocketGeneration, SocketID: sample.SocketID, Status: status, Current: current})
		if !current || !isPublicNATEndpoint(sample.Destination) || !isPublicNATEndpoint(sample.Mapped) {
			continue
		}
		transport.currentSamples = append(transport.currentSamples, sample)
	}
	for _, family := range []*NATFamilyProfile{&result.IPv4, &result.IPv6} {
		for i := range family.Mapping {
			classifyNATTransport(&family.Mapping[i], now)
		}
	}
	connectivityHistory := make([]PeerConnectivityEvidence, 0, len(peerConnectivity))
	for _, item := range peerConnectivity {
		item.ExpiresAt = item.ObservedAt.Add(peerConnectivityEvidenceTTL)
		item.Freshness = peerConnectivityFreshness(item, now, networkGeneration, activeSocketGenerations)
		item.Fresh = item.Freshness == "fresh"
		connectivityHistory = append(connectivityHistory, item)
		if !item.Fresh || item.EvidenceType != "connection-path" || !item.AuthenticatedConnection || item.Outcome != "authenticated-connection-success" || item.ConnectionType != "direct" {
			continue
		}
		family := &result.IPv6
		if item.AddressFamily == "ipv4" {
			family = &result.IPv4
		}
		if item.Direction == "inbound" {
			family.InboundDirectSuccesses++
			if item.ObservedAt.After(family.LastInboundDirect) {
				family.LastInboundDirect = item.ObservedAt
			}
		} else if item.Direction == "outbound" {
			family.OutboundDirectSuccesses++
			if item.ObservedAt.After(family.LastOutboundDirect) {
				family.LastOutboundDirect = item.ObservedAt
			}
		}
	}
	sort.Slice(connectivityHistory, func(i, j int) bool {
		if connectivityHistory[i].ObservedAt.Equal(connectivityHistory[j].ObservedAt) {
			return connectivityHistory[i].PeerID < connectivityHistory[j].PeerID
		}
		return connectivityHistory[i].ObservedAt.After(connectivityHistory[j].ObservedAt)
	})
	if len(connectivityHistory) > maxPeerConnectivitySummary {
		connectivityHistory = connectivityHistory[:maxPeerConnectivitySummary]
	}
	result.PeerConnectivity = connectivityHistory
	for _, family := range []*NATFamilyProfile{&result.IPv4, &result.IPv6} {
		family.AsymmetricAccessibility = "unknown"
		family.AsymmetryEvidence = "Successful inbound/outbound direct connection counts are shown as observations only; failed inbound attempts are not observable here."
	}
	result.CandidateFreshness = buildCandidateFreshness(now, networkGeneration, candidates, interactive, samples)
	return result
}

func peerConnectivityFreshness(item PeerConnectivityEvidence, now time.Time, networkGeneration uint64, activeSocketGenerations map[string]uint64) string {
	switch {
	case item.ObservedAt.IsZero() || item.ObservedAt.After(now):
		return "invalid-future-timestamp"
	case now.Sub(item.ObservedAt) > peerConnectivityEvidenceTTL:
		return "expired"
	case item.NetworkGeneration != networkGeneration:
		return "network-generation-stale"
	case item.SocketID != "" && item.SocketGeneration != 0 && activeSocketGenerations != nil:
		currentGeneration, exists := activeSocketGenerations[item.SocketID]
		if !exists || currentGeneration != item.SocketGeneration {
			return "socket-generation-stale"
		}
	}
	return "fresh"
}

type natTransportAccumulator struct {
	currentSamples []natMappingSample
}

func emptyNATFamily(family string) NATFamilyProfile {
	return NATFamilyProfile{Family: family, AutoNATStatus: "unknown", Mapping: []NATTransportProfile{
		emptyNATTransport("tcp"), emptyNATTransport("udp"),
	}, AsymmetricAccessibility: "unknown", AsymmetryEvidence: "No complete directional connectivity matrix is available."}
}

func enrichNATBehaviorProfile(profile *NATBehaviorProfile, reachability ReachabilitySnapshot, mapping portmapping.Snapshot) {
	if profile == nil {
		return
	}
	for _, family := range []*NATFamilyProfile{&profile.IPv4, &profile.IPv6} {
		family.AutoNATStatus = reachability.IPv4
		if family.Family == "ipv6" {
			family.AutoNATStatus = reachability.IPv6
		}
		family.AutoNATSource = reachability.Source
		family.AutoNATCheckedAt = reachability.LastChecked
		family.AutoNATCurrent = reachability.Current && reachability.NetworkGeneration == profile.NetworkGeneration
		family.AutoNATConfirmedAddrs = 0
		for _, raw := range reachability.PublicAddresses {
			address, err := multiaddr.NewMultiaddr(raw)
			if err != nil {
				continue
			}
			if family.Family == "ipv4" {
				if _, err := address.ValueForProtocol(multiaddr.P_IP4); err == nil {
					family.AutoNATConfirmedAddrs++
				}
			} else if _, err := address.ValueForProtocol(multiaddr.P_IP6); err == nil {
				family.AutoNATConfirmedAddrs++
			}
		}
	}
	for _, current := range mapping.Mappings {
		family := "unknown"
		if address, err := multiaddr.NewMultiaddr(current.Internal); err == nil {
			if _, err := address.ValueForProtocol(multiaddr.P_IP4); err == nil {
				family = "ipv4"
			} else if _, err := address.ValueForProtocol(multiaddr.P_IP6); err == nil {
				family = "ipv6"
			}
		}
		profile.PortMappings = append(profile.PortMappings, NATPortMappingEvidence{Protocol: current.Protocol, Family: family,
			Internal: current.Internal, External: current.External, Status: current.Status, LastRenewal: current.LastRenewal,
			ExpiresAt: current.ExpiresAt, Reachability: "unverified; mapping does not prove inbound reachability"})
	}
	sort.Slice(profile.PortMappings, func(i, j int) bool {
		if profile.PortMappings[i].Family != profile.PortMappings[j].Family {
			return profile.PortMappings[i].Family < profile.PortMappings[j].Family
		}
		if profile.PortMappings[i].Protocol != profile.PortMappings[j].Protocol {
			return profile.PortMappings[i].Protocol < profile.PortMappings[j].Protocol
		}
		return profile.PortMappings[i].Internal < profile.PortMappings[j].Internal
	})
}

func emptyNATTransport(transport string) NATTransportProfile {
	return NATTransportProfile{Transport: transport, MappingBehavior: "unknown", MappingConfidence: "unknown",
		FilteringBehavior: "unknown", FilteringConfidence: "unknown", EndpointStability: "unknown",
		AllocatorEvidence: NATAllocatorEvidence{ObservedSequence: "unknown", Confidence: "unknown", PreservationObservation: "unknown", PreservationConfidence: "unknown", PredictionEligible: false,
			Reason: "current observations do not identify each NAT allocation event or exclude concurrent allocations"},
		Reason: "insufficient comparable destination and mapped-endpoint observations"}
}

func getNATTransport(family *NATFamilyProfile, transport string) *NATTransportProfile {
	for index := range family.Mapping {
		if family.Mapping[index].Transport == transport {
			return &family.Mapping[index]
		}
	}
	family.Mapping = append(family.Mapping, emptyNATTransport(transport))
	return &family.Mapping[len(family.Mapping)-1]
}

func classifyNATTransport(profile *NATTransportProfile, now time.Time) {
	if profile == nil {
		return
	}
	// Classification is scoped to one currently active socket identity. Mixing
	// observations from different UDP sockets would create false mapping claims.
	bySocket := make(map[string][]natMappingSample)
	for _, sample := range profile.currentSamples {
		key := sample.SocketID + "\x00" + strconv.FormatUint(sample.SocketGeneration, 10)
		bySocket[key] = append(bySocket[key], sample)
	}
	keys := make([]string, 0, len(bySocket))
	for key := range bySocket {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	var chosen []natMappingSample
	var chosenLatest time.Time
	for _, key := range keys {
		samples := bySocket[key]
		sort.SliceStable(samples, func(i, j int) bool { return samples[i].At.Before(samples[j].At) })
		latest := samples[len(samples)-1].At
		if len(samples) > len(chosen) || len(samples) == len(chosen) && latest.After(chosenLatest) {
			chosen = samples
			chosenLatest = latest
		}
	}
	profile.SampleCount = len(chosen)
	if len(chosen) == 0 {
		return
	}
	profile.SocketID = chosen[0].SocketID
	profile.SocketGeneration = chosen[0].SocketGeneration
	destinations := make(map[netip.AddrPort]struct{})
	mapped := make(map[netip.AddrPort]struct{})
	for _, sample := range chosen {
		destinations[sample.Destination] = struct{}{}
		mapped[sample.Mapped] = struct{}{}
		if sample.At.After(profile.LastObserved) {
			profile.LastObserved = sample.At
		}
	}
	profile.DistinctDestinations = len(destinations)
	profile.DistinctMappedEndpoints = len(mapped)
	profile.EndpointStability = endpointStability(chosen, &profile.LastChanged)
	profile.AllocatorEvidence = analyzeNATAllocatorEvidence(chosen)
	if profile.EndpointStability == "changed" {
		profile.MappingBehavior = "unknown"
		profile.MappingConfidence = "unknown"
		profile.Reason = "the mapped endpoint changed for a repeated destination; destination-dependent behavior cannot be separated from temporal instability"
		profile.FilteringBehavior = "unknown"
		profile.FilteringConfidence = "unknown"
		return
	}

	// Detect only behavior demonstrated by destination pairs. STUN results from
	// unrelated destinations cannot establish address-dependent behavior unless
	// same-address/different-port observations are also present.
	var sameIPDifferentPortSame bool
	var sameIPDifferentPortDifferent bool
	var differentIPSameMapping bool
	var differentIPDifferentMapping bool
	for i := range chosen {
		for j := i + 1; j < len(chosen); j++ {
			a, b := chosen[i], chosen[j]
			if a.Destination == b.Destination {
				continue
			}
			if a.Destination.Addr() == b.Destination.Addr() && a.Destination.Port() != b.Destination.Port() {
				if a.Mapped == b.Mapped {
					sameIPDifferentPortSame = true
				} else {
					sameIPDifferentPortDifferent = true
				}
			}
			if a.Destination.Addr() != b.Destination.Addr() {
				if a.Mapped == b.Mapped {
					differentIPSameMapping = true
				} else {
					differentIPDifferentMapping = true
				}
			}
		}
	}
	switch {
	case sameIPDifferentPortDifferent:
		profile.MappingBehavior = "address-and-port-dependent"
		profile.MappingConfidence = "low"
		profile.Reason = "different mapped endpoints were observed for one destination IP at different destination ports; passive evidence only"
	case sameIPDifferentPortSame && differentIPDifferentMapping:
		profile.MappingBehavior = "address-dependent"
		profile.MappingConfidence = "low"
		profile.Reason = "same-IP alternate ports reused a mapping while a different destination IP produced another mapping; passive evidence only"
	case sameIPDifferentPortSame && differentIPSameMapping && !differentIPDifferentMapping:
		profile.MappingBehavior = "endpoint-independent"
		profile.MappingConfidence = "low"
		profile.Reason = "one mapped endpoint was observed across different destination IPs and ports; controlled RFC 5780 validation was not performed"
	default:
		profile.MappingBehavior = "unknown"
		profile.MappingConfidence = "unknown"
		profile.Reason = "no destination matrix distinguishes endpoint-, address-, and address-and-port-dependent mapping"
	}
	profile.FilteringBehavior = "unknown"
	profile.FilteringConfidence = "unknown"
	if profile.LastObserved.IsZero() {
		profile.LastObserved = now
	}
}

func analyzeNATAllocatorEvidence(samples []natMappingSample) NATAllocatorEvidence {
	evidence := NATAllocatorEvidence{
		ObservedSequence: "unknown", Confidence: "unknown", PreservationObservation: "unknown",
		PreservationConfidence: "unknown",
		PredictionEligible:     false,
		Reason:                 "passive STUN and connection observations do not identify each new NAT allocation or exclude concurrent allocations; allocator sequence remains unknown",
	}
	if len(samples) == 0 {
		return evidence
	}
	localPortSamples := 0
	preserved := 0
	for _, sample := range samples {
		if sample.LocalPort == 0 {
			continue
		}
		localPortSamples++
		if sample.Mapped.Port() == sample.LocalPort {
			preserved++
		}
	}
	evidence.PreservationSampleCount = localPortSamples
	evidence.PreservationMatchCount = preserved
	switch {
	case localPortSamples == 0:
		evidence.PreservationObservation = "unknown"
	case preserved == localPortSamples:
		evidence.PreservationObservation = "matched-in-all-observed-samples"
		evidence.PreservationConfidence = "low"
	case preserved == 0:
		evidence.PreservationObservation = "no-match-in-observed-samples"
		evidence.PreservationConfidence = "low"
	default:
		evidence.PreservationObservation = "mixed-observations"
		evidence.PreservationConfidence = "low"
	}
	// STUN/Identify observations are not an allocation-event trace. They may
	// reuse an existing mapping, target different destinations, or omit NAT
	// allocations created by other applications. Keep the sequence unknown
	// until a source can establish a complete, ordered allocation trace.
	return evidence
}

func endpointStability(samples []natMappingSample, lastChanged *time.Time) string {
	byDestination := make(map[netip.AddrPort][]natMappingSample)
	for _, sample := range samples {
		byDestination[sample.Destination] = append(byDestination[sample.Destination], sample)
	}
	stableTargetSeen := false
	for _, targetSamples := range byDestination {
		if len(targetSamples) < 2 {
			continue
		}
		sort.SliceStable(targetSamples, func(i, j int) bool { return targetSamples[i].At.Before(targetSamples[j].At) })
		stableTargetSeen = true
		for i := 1; i < len(targetSamples); i++ {
			if targetSamples[i].Mapped != targetSamples[i-1].Mapped {
				*lastChanged = targetSamples[i].At
				return "changed"
			}
		}
	}
	if stableTargetSeen {
		return "stable-for-repeated-targets"
	}
	return "unknown"
}

func buildCandidateFreshness(now time.Time, generation uint64, candidates []coordination.Candidate, interactive []InteractiveCandidateDiagnostic, samples []natMappingSample) []CandidateFreshnessDiagnostic {
	result := make([]CandidateFreshnessDiagnostic, 0, len(candidates)+len(interactive))
	add := func(peerID, side, family, transport, source string, observedAt, expiresAt time.Time, networkGeneration, socketGeneration uint64, socketID string) {
		item := CandidateFreshnessDiagnostic{PeerID: peerID, Side: side, Family: family, Transport: transport, Source: source, ObservedAt: observedAt,
			ExpiresAt: expiresAt, NetworkGeneration: networkGeneration, SocketGeneration: socketGeneration, Decision: "use_until_original_expiry",
			Reason: "the signed observation TTL is authoritative; profiling never extends it"}
		if !expiresAt.After(now) {
			item.Decision = "refresh_before_use"
			item.Reason = "candidate is already expired"
		} else if networkGeneration != 0 && networkGeneration != generation && side != "remote" {
			item.Decision = "refresh_before_use"
			item.Reason = "candidate belongs to an older network generation"
		} else if networkGeneration == 0 {
			item.Reason = "candidate schema does not carry a network generation; original TTL remains authoritative"
		} else if side == "remote" {
			item.Reason = "candidate generation belongs to the remote node; original signed TTL remains authoritative"
		} else if socketID != "" && socketGeneration > 0 && socketChangedAfter(samples, socketID, socketGeneration, generation, observedAt) {
			item.Decision = "refresh_before_use"
			item.Reason = "the mapped endpoint changed after this candidate was observed"
		}
		remaining := expiresAt.Sub(now).Round(time.Millisecond)
		if remaining < 0 {
			remaining = 0
		}
		item.Remaining = remaining.String()
		result = append(result, item)
	}
	for _, candidate := range candidates {
		add(candidate.PeerID, "local", candidate.Family, candidate.Transport, string(candidate.Source), candidate.ObservedAt, candidate.ExpiresAt,
			candidate.NetworkGeneration, candidate.SocketGeneration, candidate.SocketID)
	}
	for _, candidate := range interactive {
		add(candidate.PeerID, candidate.Side, candidate.Family, candidate.Transport, candidate.Source, candidate.ObservedAt, candidate.ExpiresAt,
			candidate.NetworkGeneration, candidate.SocketGeneration, "")
	}
	sort.Slice(result, func(i, j int) bool {
		if result[i].PeerID != result[j].PeerID {
			return result[i].PeerID < result[j].PeerID
		}
		if result[i].Family != result[j].Family {
			return result[i].Family < result[j].Family
		}
		if result[i].Source != result[j].Source {
			return result[i].Source < result[j].Source
		}
		return result[i].ObservedAt.Before(result[j].ObservedAt)
	})
	if len(result) > maxNATProfileSummary {
		result = result[:maxNATProfileSummary]
	}
	return result
}

func socketChangedAfter(samples []natMappingSample, socketID string, socketGeneration, networkGeneration uint64, observedAt time.Time) bool {
	if socketID == "" || observedAt.IsZero() {
		return false
	}
	var latestByTarget = make(map[netip.AddrPort]natMappingSample)
	for _, sample := range samples {
		if sample.SocketID != socketID || sample.SocketGeneration != socketGeneration || sample.NetworkGeneration != networkGeneration || sample.At.Before(observedAt) {
			continue
		}
		previous, ok := latestByTarget[sample.Destination]
		if !ok || sample.At.After(previous.At) {
			latestByTarget[sample.Destination] = sample
		}
	}
	for _, sample := range latestByTarget {
		if sample.Mapped.IsValid() && sample.At.After(observedAt) {
			// A single later mapping from a different target is not evidence of
			// change for this candidate. Require a repeated target lineage below.
			for _, earlier := range samples {
				if earlier.SocketID == socketID && earlier.SocketGeneration == socketGeneration && earlier.NetworkGeneration == networkGeneration && earlier.Destination == sample.Destination && earlier.At.Before(observedAt) && earlier.Mapped != sample.Mapped {
					return true
				}
			}
		}
	}
	return false
}

func preferredDirectInboundFamily(profile NATBehaviorProfile) string {
	if profile.IPv4.InboundDirectSuccesses > profile.IPv6.InboundDirectSuccesses {
		return "ipv4"
	}
	if profile.IPv6.InboundDirectSuccesses > profile.IPv4.InboundDirectSuccesses {
		return "ipv6"
	}
	return ""
}
