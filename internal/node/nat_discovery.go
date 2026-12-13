package node

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"strconv"
	"strings"
	"time"

	"github.com/multiformats/go-multiaddr"
	"github.com/pornaul/pornaul/internal/netpolicy"
	"github.com/pornaul/pornaul/internal/portmapping"
	"github.com/pornaul/pornaul/internal/stunservice"
)

// NATDiscoveryFact describes one local observation without promoting an
// endpoint, signed claim, or absence of packets into reachability proof.
type NATDiscoveryFact struct {
	Status            string    `json:"status"` // checking, observed, or unknown
	Value             string    `json:"value,omitempty"`
	Confidence        string    `json:"confidence"`
	Provenance        string    `json:"provenance,omitempty"`
	ObservedAt        time.Time `json:"observed_at,omitempty"`
	ExpiresAt         time.Time `json:"expires_at,omitempty"`
	NetworkGeneration uint64    `json:"network_generation,omitempty"`
	SocketGeneration  uint64    `json:"socket_generation,omitempty"`
	Reason            string    `json:"reason,omitempty"`
}

// NATTransportDiscovery contains only summarized facts for one family and
// transport. It intentionally omits mapped endpoints and raw observation history.
type NATTransportDiscovery struct {
	LocalAvailability NATDiscoveryFact `json:"local_availability"`
	Transport         string           `json:"transport"`
	Mapping           NATDiscoveryFact `json:"mapping"`
	Filtering         NATDiscoveryFact `json:"filtering"`
	EndpointStability NATDiscoveryFact `json:"endpoint_stability"`
	AllocatorPattern  NATDiscoveryFact `json:"allocator_pattern"`
}

// NATFamilyDiscovery summarizes observations for one address family. A
// successful authenticated path is evidence for that path only, not a general
// reachability classification.
type NATFamilyDiscovery struct {
	Family                      string                  `json:"family"`
	LocalAddressAvailability    NATDiscoveryFact        `json:"local_address_availability"`
	AutoNAT                     NATDiscoveryFact        `json:"autonat"`
	AuthenticatedInboundDirect  NATDiscoveryFact        `json:"authenticated_inbound_direct"`
	AuthenticatedOutboundDirect NATDiscoveryFact        `json:"authenticated_outbound_direct"`
	Transports                  []NATTransportDiscovery `json:"transports"`
}

// NATSelfDiscoveryReport is a bounded, on-demand view over observations the
// standard Core already owns. It sends no probe and never blocks Invite creation.
type NATSelfDiscoveryReport struct {
	UpdatedAt           time.Time                        `json:"updated_at,omitempty"`
	NetworkGeneration   uint64                           `json:"network_generation"`
	IPv4                NATFamilyDiscovery               `json:"ipv4"`
	IPv6                NATFamilyDiscovery               `json:"ipv6"`
	Hairpin             NATDiscoveryFact                 `json:"hairpin"`
	NestedNAT           NATDiscoveryFact                 `json:"nested_nat"`
	GatewayCapabilities []portmapping.ProtocolCapability `json:"gateway_capabilities,omitempty"`
}

type natHairpinProbe struct {
	socket            int
	socketID          string
	socketGeneration  uint64
	networkGeneration uint64
	target            net.UDPAddr
	observedAt        time.Time
	expiresAt         time.Time
}

type natHairpinObservation struct {
	fact     NATDiscoveryFact
	endpoint string // private local correlation key; never included in snapshots
}

// NATSelfDiscovery returns a sanitized snapshot from the ordinary Core
// observation lifecycle. It performs no network operation. Unsupported facts
// remain UNKNOWN until the Core has a safe, attributable observation source.
func (n *Node) NATSelfDiscovery() NATSelfDiscoveryReport {
	if n == nil {
		return emptyNATSelfDiscovery()
	}
	return n.Snapshot().NATDiscovery
}

// queueNATHairpinProbe schedules a bounded check against an endpoint returned
// for this node's own shared UDP socket. It never performs a probe inline with
// Invite creation or external STUN, and only one fresh check per socket is
// queued at a time.
func (n *Node) queueNATHairpinProbe(socket int, observation ExternalSTUNObservation, mapped *net.UDPAddr) {
	if n == nil || n.stun == nil || n.ctx == nil || n.ctx.Err() != nil || mapped == nil || socket < 0 ||
		observation.Status != "observed · unverified" || observation.SocketGeneration == 0 || observation.NetworkGeneration == 0 ||
		n.stunSocketID(socket) == "" || n.stunSocketID(socket) != observation.SocketID || !matchesExternalSTUNMapping(observation, mapped) {
		return
	}
	now := n.wallNow()
	if observation.NetworkGeneration != n.currentNetworkGeneration(now) || n.stun.NetworkGeneration() != observation.NetworkGeneration ||
		n.currentSocketGenerations()[observation.SocketID] != observation.SocketGeneration || !freshDiscoveryTime(observation.Checked, now, externalSTUNCandidateTTL) {
		return
	}
	addr, ok := netip.AddrFromSlice(mapped.IP)
	if !ok || mapped.Port < 1 || mapped.Port > 65535 {
		return
	}
	addr = addr.Unmap()
	protocol := "ip4"
	if addr.Is6() {
		protocol = "ip6"
	}
	endpoint := netip.AddrPortFrom(addr, uint16(mapped.Port))
	base, err := multiaddr.NewMultiaddr("/" + protocol + "/" + addr.String() + "/udp/" + strconv.Itoa(mapped.Port) + "/quic-v1")
	if err != nil || !netpolicy.IsPublicMultiaddr(base) {
		return
	}
	key := observation.SocketID
	n.natDiscoveryMu.Lock()
	if existing, ok := n.natHairpinBySocket[key]; ok && existing.fact.NetworkGeneration == observation.NetworkGeneration &&
		existing.fact.SocketGeneration == observation.SocketGeneration && now.Before(existing.fact.ExpiresAt) {
		n.natDiscoveryMu.Unlock()
		return
	}
	fact := NATDiscoveryFact{Status: "checking", Value: "bounded-self-mapping-check", Confidence: "pending",
		Provenance: "shared-socket-self-nonce", ObservedAt: observation.Checked, ExpiresAt: observation.ExpiresAt,
		NetworkGeneration: observation.NetworkGeneration, SocketGeneration: observation.SocketGeneration,
		Reason: "two bounded nonce packets are being sent to the node's fresh observed UDP mapping"}
	n.natHairpinBySocket[key] = natHairpinObservation{fact: fact, endpoint: endpoint.String()}
	n.natDiscoveryMu.Unlock()
	probe := natHairpinProbe{socket: socket, socketID: observation.SocketID, socketGeneration: observation.SocketGeneration,
		networkGeneration: observation.NetworkGeneration, target: *net.UDPAddrFromAddrPort(endpoint), observedAt: observation.Checked,
		expiresAt: observation.ExpiresAt}
	select {
	case n.natDiscoveryQueue <- probe:
	default:
		n.setNATHairpinResult(probe, NATDiscoveryFact{Status: "unknown", Value: "unknown", Confidence: "unknown",
			ObservedAt: observation.Checked, ExpiresAt: observation.ExpiresAt, NetworkGeneration: observation.NetworkGeneration,
			SocketGeneration: observation.SocketGeneration, Reason: "the bounded self-discovery queue was full"})
	}
}

func matchesExternalSTUNMapping(observation ExternalSTUNObservation, mapped *net.UDPAddr) bool {
	if mapped == nil || len(mapped.IP) == 0 || mapped.Port < 1 || mapped.Port > 65535 {
		return false
	}
	observed, err := multiaddr.NewMultiaddr(observation.Endpoint)
	if err != nil {
		return false
	}
	if _, err := observed.ValueForProtocol(multiaddr.P_QUIC_V1); err != nil {
		return false
	}
	port, err := observed.ValueForProtocol(multiaddr.P_UDP)
	if err != nil || port != strconv.Itoa(mapped.Port) {
		return false
	}
	address, err := observed.ValueForProtocol(multiaddr.P_IP4)
	if err != nil {
		address, err = observed.ValueForProtocol(multiaddr.P_IP6)
	}
	if err != nil {
		return false
	}
	parsed, err := netip.ParseAddr(address)
	if err != nil {
		return false
	}
	actual, ok := netip.AddrFromSlice(mapped.IP)
	return ok && parsed.Unmap() == actual.Unmap()
}

func (n *Node) runNATHairpinDiscovery() {
	defer n.workers.Done()
	for {
		select {
		case <-n.ctx.Done():
			return
		case probe := <-n.natDiscoveryQueue:
			if n.stun == nil || !n.natHairpinProbeCurrent(probe) {
				n.setNATHairpinResult(probe, NATDiscoveryFact{Status: "unknown", Value: "unknown", Confidence: "unknown",
					ObservedAt: probe.observedAt, ExpiresAt: probe.expiresAt, NetworkGeneration: probe.networkGeneration,
					SocketGeneration: probe.socketGeneration, Reason: "the observed endpoint or socket generation became stale before the check"})
				continue
			}
			ctx, cancel := context.WithTimeout(n.ctx, 1800*time.Millisecond)
			err := n.stun.ProbeHairpin(ctx, probe.socket, probe.networkGeneration, &probe.target)
			cancel()
			fact := NATDiscoveryFact{Status: "unknown", Value: "unknown", Confidence: "unknown", Provenance: "shared-socket-self-nonce",
				ObservedAt: probe.observedAt, ExpiresAt: probe.expiresAt, NetworkGeneration: probe.networkGeneration,
				SocketGeneration: probe.socketGeneration}
			if err == nil && n.natHairpinProbeCurrent(probe) {
				fact.Status, fact.Value, fact.Confidence = "observed", "returned-to-own-socket", "packet-returned"
				fact.Reason = "a one-use packet sent to the node's own observed mapping returned to the generation-bound shared socket; this does not establish external reachability"
			} else if errors.Is(err, stunservice.ErrHairpinNotObserved) {
				fact.Reason = "two bounded self-nonce packets were not observed; packet loss and NAT behavior cannot be distinguished from this result"
			} else if errors.Is(err, stunservice.ErrNetworkGenerationChanged) || !n.natHairpinProbeCurrent(probe) {
				fact.Reason = "the network or socket generation changed during the bounded check"
			} else if err != nil {
				fact.Reason = "the bounded self-mapping check could not complete"
			} else {
				fact.Reason = "the observed mapping expired before the check completed"
			}
			n.setNATHairpinResult(probe, fact)
		}
	}
}

func (n *Node) natHairpinProbeCurrent(probe natHairpinProbe) bool {
	if n == nil || n.stun == nil || n.currentNetworkGeneration(n.wallNow()) != probe.networkGeneration || n.stun.NetworkGeneration() != probe.networkGeneration ||
		n.currentSocketGenerations()[probe.socketID] != probe.socketGeneration || !n.wallNow().Before(probe.expiresAt) {
		return false
	}
	if n.externalSTUN == nil {
		return false
	}
	for _, observation := range n.externalSTUN.snapshot(n.wallNow(), probe.networkGeneration).Observations {
		if observation.SocketID == probe.socketID && observation.SocketGeneration == probe.socketGeneration &&
			observation.NetworkGeneration == probe.networkGeneration && observation.Status == "observed · unverified" &&
			observation.ExpiresAt.After(n.wallNow()) {
			return true
		}
	}
	return false
}

func (n *Node) setNATHairpinResult(probe natHairpinProbe, fact NATDiscoveryFact) {
	n.natDiscoveryMu.Lock()
	if current, ok := n.natHairpinBySocket[probe.socketID]; ok && current.fact.NetworkGeneration == probe.networkGeneration &&
		current.fact.SocketGeneration == probe.socketGeneration {
		current.fact = fact
		n.natHairpinBySocket[probe.socketID] = current
	}
	n.natDiscoveryMu.Unlock()
}

func (n *Node) natHairpinSnapshot(networkGeneration uint64, now time.Time) NATDiscoveryFact {
	if n == nil {
		return unknownNATFact("unknown", "node is unavailable")
	}
	n.natDiscoveryMu.RLock()
	defer n.natDiscoveryMu.RUnlock()
	var selected NATDiscoveryFact
	for _, observation := range n.natHairpinBySocket {
		fact := observation.fact
		if fact.NetworkGeneration != networkGeneration || !freshDiscoveryTime(fact.ObservedAt, now, externalSTUNCandidateTTL) ||
			(!fact.ExpiresAt.IsZero() && !now.Before(fact.ExpiresAt)) {
			continue
		}
		if selected.ObservedAt.IsZero() || fact.ObservedAt.After(selected.ObservedAt) {
			selected = fact
		}
	}
	if selected.Status == "" {
		return unknownNATFact("unknown", "no fresh own external UDP mapping has been actively checked")
	}
	return selected
}

func buildNATSelfDiscovery(profile NATBehaviorProfile, mapping portmapping.Snapshot, listeners []string, now time.Time) NATSelfDiscoveryReport {
	if now.IsZero() {
		now = time.Now()
	}
	result := NATSelfDiscoveryReport{
		UpdatedAt: profile.UpdatedAt, NetworkGeneration: profile.NetworkGeneration,
		IPv4:                buildNATFamilyDiscovery(profile.IPv4, profile.NetworkGeneration, "ipv4", listeners, now),
		IPv6:                buildNATFamilyDiscovery(profile.IPv6, profile.NetworkGeneration, "ipv6", listeners, now),
		Hairpin:             unknownNATFact("unknown", "no fresh own external UDP mapping has been actively checked"),
		NestedNAT:           unknownNATFact("unknown", "available observations cannot distinguish nested NAT or CGNAT reliably"),
		GatewayCapabilities: append([]portmapping.ProtocolCapability(nil), mapping.Capabilities...),
	}
	if len(result.GatewayCapabilities) == 0 {
		result.GatewayCapabilities = []portmapping.ProtocolCapability{}
	}
	return result
}

func buildNATFamilyDiscovery(family NATFamilyProfile, networkGeneration uint64, familyName string, listeners []string, now time.Time) NATFamilyDiscovery {
	result := NATFamilyDiscovery{
		Family:                      family.Family,
		LocalAddressAvailability:    localListenerAvailability(listeners, familyName, networkGeneration),
		AutoNAT:                     unknownNATFact("unknown", "no current AutoNAT observation for this network generation"),
		AuthenticatedInboundDirect:  unknownNATFact("unknown", "no fresh authenticated inbound Direct path has been recorded"),
		AuthenticatedOutboundDirect: unknownNATFact("unknown", "no fresh authenticated outbound Direct path has been recorded"),
		Transports:                  make([]NATTransportDiscovery, 0, len(family.Mapping)),
	}
	if family.AutoNATCurrent && family.AutoNATStatus != "" && family.AutoNATStatus != "unknown" &&
		freshDiscoveryTime(family.AutoNATCheckedAt, now, reachabilityLifetime) {
		result.AutoNAT = NATDiscoveryFact{Status: "observed", Value: family.AutoNATStatus, Confidence: "observed",
			Provenance: family.AutoNATSource, ObservedAt: family.AutoNATCheckedAt,
			ExpiresAt: family.AutoNATCheckedAt.Add(reachabilityLifetime), NetworkGeneration: networkGeneration,
			Reason: "AutoNAT result is scoped to the recorded observer and current network generation"}
	}
	if family.InboundDirectSuccesses > 0 && freshDiscoveryTime(family.LastInboundDirect, now, peerConnectivityEvidenceTTL) {
		result.AuthenticatedInboundDirect = NATDiscoveryFact{Status: "observed", Value: "authenticated-direct-success", Confidence: "confirmed-path",
			Provenance: "authenticated-connection", ObservedAt: family.LastInboundDirect, ExpiresAt: family.LastInboundDirect.Add(peerConnectivityEvidenceTTL),
			NetworkGeneration: networkGeneration, Reason: "confirms only the observed peer/path, not general inbound reachability"}
	}
	if family.OutboundDirectSuccesses > 0 && freshDiscoveryTime(family.LastOutboundDirect, now, peerConnectivityEvidenceTTL) {
		result.AuthenticatedOutboundDirect = NATDiscoveryFact{Status: "observed", Value: "authenticated-direct-success", Confidence: "confirmed-path",
			Provenance: "authenticated-connection", ObservedAt: family.LastOutboundDirect, ExpiresAt: family.LastOutboundDirect.Add(peerConnectivityEvidenceTTL),
			NetworkGeneration: networkGeneration, Reason: "confirms only the observed peer/path, not general outbound reachability"}
	}
	for _, transport := range family.Mapping {
		result.Transports = append(result.Transports, buildNATTransportDiscovery(transport, networkGeneration,
			localTransportAvailability(listeners, familyName, transport.Transport, networkGeneration), now))
	}
	return result
}

func buildNATTransportDiscovery(transport NATTransportProfile, networkGeneration uint64, localAvailability NATDiscoveryFact, now time.Time) NATTransportDiscovery {
	result := NATTransportDiscovery{Transport: transport.Transport,
		LocalAvailability: localAvailability,
		Mapping:           unknownNATFact("unknown", "insufficient fresh observations to classify mapping behavior"),
		Filtering:         unknownNATFact("unknown", "passive observations do not distinguish filtering behavior"),
		EndpointStability: unknownNATFact("unknown", "insufficient fresh observations to classify endpoint stability"),
		AllocatorPattern:  unknownNATFact("unknown", "observations do not reveal unrelated or hidden NAT allocations"),
	}
	fresh := transport.SampleCount > 0 && freshDiscoveryTime(transport.LastObserved, now, natProfileSampleTTL)
	fact := func(value, confidence, source string, socketGeneration uint64) NATDiscoveryFact {
		return NATDiscoveryFact{Status: "observed", Value: value, Confidence: confidence, Provenance: source,
			ObservedAt: transport.LastObserved, ExpiresAt: transport.LastObserved.Add(natProfileSampleTTL),
			NetworkGeneration: networkGeneration, SocketGeneration: socketGeneration}
	}
	if fresh && transport.MappingBehavior != "" && transport.MappingBehavior != "unknown" {
		result.Mapping = fact(transport.MappingBehavior, transport.MappingConfidence, "bounded-stun-observations", transport.SocketGeneration)
	}
	if fresh && transport.EndpointStability != "" && transport.EndpointStability != "unknown" {
		result.EndpointStability = fact(transport.EndpointStability, transport.MappingConfidence, "bounded-stun-observations", transport.SocketGeneration)
	}
	allocator := transport.AllocatorEvidence
	if fresh && allocator.SequenceSampleCount > 0 && allocator.ObservedSequence != "" && allocator.ObservedSequence != "unknown" {
		result.AllocatorPattern = fact(allocator.ObservedSequence, allocator.Confidence, "observed-mapping-port-sequence", transport.SocketGeneration)
		result.AllocatorPattern.Reason = allocator.Reason
	}
	if !fresh && transport.SampleCount > 0 {
		result.Mapping.Reason = "previous mapping observations are stale for the current self-discovery snapshot"
		result.EndpointStability.Reason = result.Mapping.Reason
		result.AllocatorPattern.Reason = result.Mapping.Reason
	}
	return result
}

func localListenerAvailability(listeners []string, family string, networkGeneration uint64) NATDiscoveryFact {
	if listeners == nil {
		return unknownNATFact("unknown", "local listener snapshot is unavailable")
	}
	for _, raw := range listeners {
		address, err := multiaddr.NewMultiaddr(raw)
		if err == nil && addressMatchesFamily(address, family) {
			return NATDiscoveryFact{Status: "observed", Value: "local-listener-present", Confidence: "local-observation",
				Provenance: "libp2p-listener-snapshot", NetworkGeneration: networkGeneration,
				Reason: "local listener presence does not establish external reachability"}
		}
	}
	return NATDiscoveryFact{Status: "observed", Value: "no-local-listener", Confidence: "local-observation",
		Provenance: "libp2p-listener-snapshot", NetworkGeneration: networkGeneration,
		Reason: "absence of a local listener does not classify NAT or remote reachability"}
}

func localTransportAvailability(listeners []string, family, transport string, networkGeneration uint64) NATDiscoveryFact {
	if listeners == nil {
		return unknownNATFact("unknown", "local listener snapshot is unavailable")
	}
	wantTCP, wantUDP := transport == "tcp", transport == "udp"
	if !wantTCP && !wantUDP {
		return unknownNATFact("unknown", "transport is not a local TCP or UDP socket classification")
	}
	for _, raw := range listeners {
		address, err := multiaddr.NewMultiaddr(raw)
		if err != nil || !addressMatchesFamily(address, family) {
			continue
		}
		if wantTCP {
			if _, err := address.ValueForProtocol(multiaddr.P_TCP); err == nil {
				return localTransportFact("tcp", networkGeneration)
			}
		} else if _, err := address.ValueForProtocol(multiaddr.P_UDP); err == nil {
			return localTransportFact("udp", networkGeneration)
		}
	}
	value := "no-local-udp-listener"
	if wantTCP {
		value = "no-local-tcp-listener"
	}
	return NATDiscoveryFact{Status: "observed", Value: value, Confidence: "local-observation",
		Provenance: "libp2p-listener-snapshot", NetworkGeneration: networkGeneration,
		Reason: "local socket availability does not establish remote connectivity"}
}

func localTransportFact(transport string, networkGeneration uint64) NATDiscoveryFact {
	return NATDiscoveryFact{Status: "observed", Value: "local-" + transport + "-listener-present", Confidence: "local-observation",
		Provenance: "libp2p-listener-snapshot", NetworkGeneration: networkGeneration,
		Reason: "local listener presence does not establish external reachability"}
}

func addressMatchesFamily(address multiaddr.Multiaddr, family string) bool {
	if family == "ipv4" {
		_, err := address.ValueForProtocol(multiaddr.P_IP4)
		return err == nil
	}
	if family == "ipv6" {
		_, err := address.ValueForProtocol(multiaddr.P_IP6)
		return err == nil
	}
	return false
}

func freshDiscoveryTime(observedAt, now time.Time, ttl time.Duration) bool {
	return !observedAt.IsZero() && !observedAt.After(now) && now.Sub(observedAt) <= ttl
}

func unknownNATFact(value, reason string) NATDiscoveryFact {
	if strings.TrimSpace(reason) == "" {
		reason = "no supported observation is available"
	}
	return NATDiscoveryFact{Status: "unknown", Value: value, Confidence: "unknown", Reason: reason}
}

func emptyNATSelfDiscovery() NATSelfDiscoveryReport {
	return NATSelfDiscoveryReport{IPv4: NATFamilyDiscovery{Family: "ipv4", LocalAddressAvailability: unknownNATFact("unknown", "node is unavailable")}, IPv6: NATFamilyDiscovery{Family: "ipv6", LocalAddressAvailability: unknownNATFact("unknown", "node is unavailable")},
		Hairpin: unknownNATFact("unknown", "node is unavailable"), NestedNAT: unknownNATFact("unknown", "node is unavailable"),
		GatewayCapabilities: []portmapping.ProtocolCapability{}}
}
