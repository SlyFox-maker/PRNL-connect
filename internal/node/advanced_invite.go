package node

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/libp2p/go-libp2p/core/peerstore"
	"github.com/multiformats/go-multiaddr"
	"github.com/pornaul/pornaul/internal/control"
	"github.com/pornaul/pornaul/internal/invite"
	"github.com/pornaul/pornaul/internal/netpolicy"
	"github.com/pornaul/pornaul/internal/networkclock"
)

// ErrSelfAdvancedInvite reports an attempt to import an Advanced Invite for
// the local node's own identity.
var ErrSelfAdvancedInvite = errors.New("cannot import an advanced invite for this node's own Peer ID")

const (
	inviteObservedCandidateTTL = 2 * time.Minute
	inviteRelayCandidateTTL    = 2 * time.Minute
	inviteClockSkew            = 2 * time.Minute
	maxPeerAssistedObservers   = 3
	peerObservationTimeout     = 1200 * time.Millisecond
	peerObservationTotalLimit  = 4 * time.Second
	peerAssistedCandidateTTL   = peerAssistedObservationLifetime
)

// CreateAdvancedInvite collects only this node's bounded address evidence and
// signs it with the identity already held by the libp2p host.
func (n *Node) CreateAdvancedInvite() (invite.AdvancedInvite, error) {
	if n == nil {
		return invite.AdvancedInvite{}, errors.New("node is not running")
	}
	return n.CreateAdvancedInviteContext(n.ctx)
}

// CreateAdvancedInviteContext creates a signed invite while allowing callers
// such as the TUI to cancel bounded discovery and external fallback work.
func (n *Node) CreateAdvancedInviteContext(ctx context.Context) (invite.AdvancedInvite, error) {
	if n == nil {
		return invite.AdvancedInvite{}, errors.New("node is not running")
	}
	if ctx == nil {
		ctx = n.ctx
	}
	return n.createAdvancedInvite(ctx, true, true)
}

func (n *Node) createAdvancedInvite(parent context.Context, allowPeerAssisted, allowExternal bool) (invite.AdvancedInvite, error) {
	if n == nil || n.ctx.Err() != nil || n.control == nil {
		return invite.AdvancedInvite{}, errors.New("node is not running")
	}
	if err := parent.Err(); err != nil {
		return invite.AdvancedInvite{}, err
	}
	if err := n.waitForInitialNetworkBaseline(parent); err != nil {
		return invite.AdvancedInvite{}, fmt.Errorf("wait for initial network baseline: %w", err)
	}
	now := time.Now()
	reachability := n.reachability.snapshot(now, n.currentSocketGenerations())
	networkGeneration := reachability.NetworkGeneration
	candidates := n.filterAdvancedInviteCandidates(n.collectInternalAdvancedInviteCandidates(now, reachability, false))
	if len(candidates) == 0 {
		if allowPeerAssisted && len(n.host.Network().Peers()) > 0 {
			ctx, cancel := context.WithTimeout(parent, peerObservationTotalLimit)
			n.refreshPeerAssistedObservations(ctx)
			cancel()
			return n.createAdvancedInvite(parent, false, allowExternal)
		}
	}
	var external ExternalSTUNSnapshot
	if n.externalSTUN != nil {
		external = n.externalSTUN.snapshot(now, networkGeneration)
	}
	// External observations remain a last resort: refresh candidates from an
	// already-connected Direct peer first, and use cached external data only if
	// the local and peer-assisted mechanisms still have no eligible candidate.
	if len(candidates) == 0 {
		candidates = n.filterAdvancedInviteCandidates(n.collectInternalAdvancedInviteCandidates(now, reachability, true))
	}
	if len(candidates) == 0 {
		if allowExternal && n.externalSTUN != nil {
			policy := n.externalSTUN.snapshot(now, networkGeneration).Policy
			if policy.Mode == "auto" {
				if err := n.runExternalSTUN(parent, false, "no eligible internal candidates for invitation"); err == nil {
					return n.createAdvancedInvite(parent, false, false)
				} else {
					return invite.AdvancedInvite{}, fmt.Errorf("no eligible public candidate; external STUN fallback failed: %w", err)
				}
			}
		}
		if external.Policy.Mode == "manual" {
			return invite.AdvancedInvite{}, errors.New("no eligible public candidate; external STUN is in manual mode, run `stun external` and retry")
		}
		return invite.AdvancedInvite{}, errors.New("no eligible public candidate: no fresh public AutoNAT confirmation, public Identify/STUN observation, active finite mapping, literal public listener, or confirmed relay reservation is available")
	}
	preferredFamily := ""
	if n.natProfiler != nil {
		profile := n.natProfiler.snapshot(now, networkGeneration, nil, nil)
		preferredFamily = preferredDirectInboundFamily(profile)
	}
	candidates = rankInviteCandidatesWithFamily(candidates, preferredFamily)
	state := n.control.LocalState()
	key := n.host.Peerstore().PrivKey(n.host.ID())
	if key == nil {
		return invite.AdvancedInvite{}, errors.New("the running host identity key is unavailable")
	}
	for count := len(candidates); count > 0; count-- {
		created, err := invite.NewAdvancedInvite(key, state.Version, state.ControlProtocols, state.Transports, state.Capabilities, state.ProxyProtocols, networkGeneration, candidates[:count], now)
		if err != nil {
			return invite.AdvancedInvite{}, err
		}
		if _, err := invite.FormatAdvancedInviteURI(created); err == nil {
			sources := make([]string, 0, len(created.Candidates))
			for _, candidate := range created.Candidates {
				sources = append(sources, candidate.Source)
			}
			n.emit(Event{Kind: "invite-candidates-selected", CandidateSources: sources, ConnectionDetail: created.SessionID})
			return created, nil
		} else if !strings.Contains(err.Error(), "exceeds") {
			return invite.AdvancedInvite{}, err
		}
	}
	return invite.AdvancedInvite{}, errors.New("eligible candidates do not fit within the 8 KiB invite size limit")
}

func (n *Node) collectInternalAdvancedInviteCandidates(now time.Time, reachability ReachabilitySnapshot, includeExternal bool) []invite.InviteCandidate {
	networkGeneration := reachability.NetworkGeneration
	candidates := make([]invite.InviteCandidate, 0, invite.AdvancedInviteMaxCandidates)
	seen := make(map[string]int)
	relayAddressesAdvertised, relayReservationsConfirmed, relayEndpointsPolicyAccepted := 0, 0, 0
	add := func(base multiaddr.Multiaddr, source, claim string, observed, expires time.Time, epoch, socketGeneration uint64) {
		if base == nil || observed.IsZero() || expires.IsZero() || !expires.After(now) || observed.After(now.Add(inviteClockSkew)) {
			return
		}
		if expires.After(now.Add(invite.AdvancedInviteLifetime)) {
			expires = now.Add(invite.AdvancedInviteLifetime)
		}
		if expires.After(observed.Add(invite.AdvancedCandidateMaxAge)) {
			expires = observed.Add(invite.AdvancedCandidateMaxAge)
		}
		if !expires.After(now) || !publicInviteEndpoint(base) {
			return
		}
		full := base.Encapsulate(multiaddr.StringCast("/p2p/" + n.host.ID().String()))
		transport := inviteTransport(base)
		family := inviteFamily(base)
		if transport == "" || family == "" {
			return
		}
		candidate := invite.InviteCandidate{
			Multiaddr: full.String(), Transport: transport, Family: family,
			Source: source, Claim: claim, ObservedAt: observed.UnixMilli(),
			ExpiresAt: expires.UnixMilli(), NetworkEpoch: epoch, SocketGeneration: socketGeneration,
		}
		if index, ok := seen[full.String()]; ok {
			previous := candidates[index]
			if inviteCandidateRank(candidate) < inviteCandidateRank(previous) || inviteCandidateRank(candidate) == inviteCandidateRank(previous) && candidate.ObservedAt > previous.ObservedAt {
				candidates[index] = candidate
			}
			return
		}
		seen[full.String()] = len(candidates)
		candidates = append(candidates, candidate)
	}
	inviteExpiry := now.Add(invite.AdvancedInviteLifetime)

	// Public literal listener endpoints are merely unverified hints: being bound
	// locally is not evidence that an inbound path works from the Internet.
	for _, address := range n.host.Network().ListenAddresses() {
		if publicInviteEndpoint(address) {
			add(address, "listener", "observed-unverified", now, minTime(inviteExpiry, now.Add(inviteObservedCandidateTTL)), networkGeneration, 0)
		}
	}
	for _, raw := range reachability.PublicAddresses {
		address, err := multiaddr.NewMultiaddr(raw)
		if err == nil {
			checkTime := reachability.LastChecked
			for _, check := range reachability.Addresses {
				if check.Address == raw && check.Source == "autonat-v2" {
					checkTime = check.LastChecked
					break
				}
			}
			add(address, "autonat", "confirmed-for-address", checkTime, minTime(inviteExpiry, checkTime.Add(30*time.Minute)), networkGeneration, 0)
		}
	}
	for _, observation := range reachability.Observed {
		age := now.Sub(observation.LastObserved)
		if observation.Scope != "global-looking" || observation.Status != "observed · unconfirmed" || observation.NetworkGeneration != networkGeneration || age < 0 || age > inviteObservedCandidateTTL {
			continue
		}
		if observation.Transport == "libp2p-quic-v1" {
			if observation.SocketID == "" || observation.SocketGeneration == 0 {
				continue
			}
			validSocket := false
			for index := range n.stunLocalSockets {
				if observation.SocketID == n.stunSocketID(index) && observation.SocketGeneration == 1 {
					validSocket = true
					break
				}
			}
			if !validSocket {
				continue
			}
		} else if observation.Transport != tcpTransport {
			continue
		}
		address, err := multiaddr.NewMultiaddr(observation.Address)
		if err != nil {
			continue
		}
		if base, target := peer.SplitAddr(address); target != "" && target != n.host.ID() {
			continue
		} else if base != nil {
			address = base
		}
		source := "identify"
		if observation.Provenance == "peer-assisted" {
			source = "peer-assisted"
		}
		add(address, source, "observed-unverified", observation.LastObserved, minTime(inviteExpiry, observation.LastObserved.Add(inviteObservedCandidateTTL)), networkGeneration, observation.SocketGeneration)
	}
	for _, observation := range n.stunSnapshot().Observations {
		age := now.Sub(observation.Checked)
		if observation.Status != "observed · unverified" || observation.NetworkGeneration != networkGeneration || age < 0 || age > stunObservationTTL || observation.SocketGeneration == 0 {
			continue
		}
		validSocket := false
		for index := range n.stunLocalSockets {
			if observation.SocketID == n.stunSocketID(index) && observation.SocketGeneration == 1 {
				validSocket = true
				break
			}
		}
		if !validSocket {
			continue
		}
		endpoint, err := netip.ParseAddrPort(observation.Endpoint)
		if err != nil || endpoint.Port() == 0 {
			continue
		}
		protocol := "ip4"
		if endpoint.Addr().Is6() {
			protocol = "ip6"
		}
		address, err := multiaddr.NewMultiaddr(fmt.Sprintf("/%s/%s/udp/%d/quic-v1", protocol, endpoint.Addr(), endpoint.Port()))
		if err == nil {
			add(address, "distributed-stun", "observed-unverified", observation.Checked, minTime(inviteExpiry, observation.Checked.Add(stunObservationTTL)), networkGeneration, observation.SocketGeneration)
		}
	}
	if n.portMapping != nil {
		mappingSnapshot := n.portMapping.Snapshot()
		for _, listener := range n.host.Network().ListenAddresses() {
			mapped := n.portMapping.GetMapping(listener)
			if mapped == nil {
				continue
			}
			var observed, expires time.Time
			for _, mapping := range mappingSnapshot.Mappings {
				if mapping.Status != "mapped · unverified" {
					continue
				}
				mappedIP, mappedPort, ok := multiaddrEndpoint(mapped)
				if !ok || mapping.External != netip.AddrPortFrom(mappedIP, mappedPort).String() {
					continue
				}
				observed, expires = mapping.LastRenewal, mapping.ExpiresAt
				break
			}
			if observed.IsZero() || !expires.After(now) {
				continue
			}
			add(mapped, "port-mapping", "mapped-unverified", observed, minTime(inviteExpiry, expires), networkGeneration, 0)
		}
	}
	relayAddresses, relayAddressesAdvertised, relayReservationsConfirmed, relayEndpointsPolicyAccepted := n.currentRelayInviteAddresses()
	for _, address := range relayAddresses {
		add(address, "relay-reservation", "active-relay-unverified", now, minTime(inviteExpiry, now.Add(inviteRelayCandidateTTL)), networkGeneration, 0)
	}
	if includeExternal && n.externalSTUN != nil {
		for _, observation := range n.externalSTUN.snapshot(now, networkGeneration).Observations {
			if observation.Status != "observed · unverified" || now.Sub(observation.Checked) < 0 || now.Sub(observation.Checked) > externalSTUNCandidateTTL || observation.SocketGeneration != 1 {
				continue
			}
			address, err := multiaddr.NewMultiaddr(observation.Endpoint)
			if err == nil {
				add(address, "external-stun", "observed-unverified", observation.Checked, minTime(inviteExpiry, observation.ExpiresAt), networkGeneration, observation.SocketGeneration)
			}
		}
	}
	relayCandidateCount := 0
	for _, candidate := range candidates {
		if candidate.Source == "relay-reservation" && candidate.Transport == "relay-v2" {
			relayCandidateCount++
		}
	}
	n.recordAdvancedInviteRelayCollection(networkGeneration, relayAddressesAdvertised, relayReservationsConfirmed,
		relayEndpointsPolicyAccepted, relayCandidateCount)
	return candidates
}

// currentRelayInviteAddresses is the shared source for both Invite candidate
// collection and Overview readiness. An address qualifies only when it comes
// from this Host's current advertised address set, libp2p's active AutoRelay
// event state confirms its helper, and the normal signed-Invite endpoint
// policy accepts it.
func (n *Node) currentRelayInviteAddresses() (eligible []multiaddr.Multiaddr, advertised, confirmed, policyAccepted int) {
	if n == nil || n.host == nil || n.relayDiagnostic {
		return nil, 0, 0, 0
	}
	for _, address := range n.host.Addrs() {
		if inviteTransport(address) != "relay-v2" {
			continue
		}
		advertised++
		if !n.relayAddressConfirmed(address) {
			continue
		}
		confirmed++
		if !publicInviteEndpoint(address) {
			continue
		}
		policyAccepted++
		eligible = append(eligible, address)
	}
	return eligible, advertised, confirmed, policyAccepted
}

func (n *Node) hasFreshInternalAdvancedInviteCandidate() bool {
	if n == nil || n.host == nil || n.reachability == nil {
		return false
	}
	now := time.Now()
	reachability := n.reachability.snapshot(now, n.currentSocketGenerations())
	return len(n.filterAdvancedInviteCandidates(n.collectInternalAdvancedInviteCandidates(now, reachability, false))) > 0
}

// filterAdvancedInviteCandidates applies only the explicit temporary-Core
// External Self diagnostic scope. It runs before callers sign Invite/Accept
// snapshots; ordinary Core instances retain the complete production set.
func (n *Node) filterAdvancedInviteCandidates(candidates []invite.InviteCandidate) []invite.InviteCandidate {
	if n == nil || !n.externalSelfSTUNOnly {
		return candidates
	}
	filtered := make([]invite.InviteCandidate, 0, len(candidates))
	for _, candidate := range candidates {
		if candidate.Source == "external-stun" && candidate.Transport == "quic-v1" {
			filtered = append(filtered, candidate)
		}
	}
	return filtered
}

// refreshPeerAssistedObservations asks only a small deterministic set of
// already-connected direct peers. The request is authenticated by the
// existing Control stream; it cannot name or query a third-party subject.
func (n *Node) refreshPeerAssistedObservations(parent context.Context) {
	if parent == nil || n == nil || n.control == nil || parent.Err() != nil {
		return
	}
	peers := n.host.Network().Peers()
	slices.SortFunc(peers, func(a, b peer.ID) int { return strings.Compare(a.String(), b.String()) })
	queried := 0
	for _, id := range peers {
		if queried >= maxPeerAssistedObservers || parent.Err() != nil {
			return
		}
		hasDirect := false
		for _, conn := range n.host.Network().ConnsToPeer(id) {
			if conn != nil && connectionTransport(conn) != "libp2p-relay-v2" {
				hasDirect = true
				break
			}
		}
		if !hasDirect {
			continue
		}
		queried++
		n.emit(Event{Kind: "peer-assisted-request", PeerID: id, Connections: n.ConnectionCount()})
		ctx, cancel := context.WithTimeout(parent, peerObservationTimeout)
		observation, conn, err := n.control.ObserveEndpoint(ctx, id)
		cancel()
		if err != nil {
			reason := peerAssistedControlFailureCode(err)
			if n.natProfiler != nil {
				n.natProfiler.recordPeerAssisted(false, id.String(), "control-response", reason, time.Now())
			}
			n.emit(Event{Kind: "peer-assisted-request-failed", PeerID: id, ConnectionDetail: reason, Err: err})
			continue
		}
		if reason := n.acceptPeerAssistedObservationReason(observation, conn); reason != "" {
			n.emit(Event{Kind: "peer-assisted-response-rejected", PeerID: id, ConnectionDetail: reason, Err: fmt.Errorf("peer-assisted response rejected: %s", reason)})
			continue
		}
		n.emit(Event{Kind: "peer-assisted-response", PeerID: id, Connections: n.ConnectionCount()})
		n.emit(Event{Kind: "peer-assisted-endpoint-observed", PeerID: id, Connections: n.ConnectionCount()})
	}
}

func (n *Node) acceptPeerAssistedObservation(observation control.EndpointObservation, conn network.Conn) bool {
	return n.acceptPeerAssistedObservationReason(observation, conn) == ""
}

func (n *Node) acceptPeerAssistedObservationReason(observation control.EndpointObservation, conn network.Conn) string {
	reject := func(reason string) string {
		if n != nil && n.natProfiler != nil {
			peerID := observation.ObserverPeerID
			n.natProfiler.recordPeerAssisted(false, peerID, "local-validation", reason, time.Now())
		}
		return reason
	}
	if n == nil || n.host == nil {
		return "local_node_unavailable"
	}
	if conn == nil {
		return reject("connection_missing")
	}
	if conn.IsClosed() {
		return reject("connection_closed")
	}
	if conn.RemotePeer().String() != observation.ObserverPeerID {
		return reject("observer_peer_id_mismatch")
	}
	if observation.SubjectPeerID != n.host.ID().String() {
		return reject("subject_peer_id_mismatch")
	}
	if observation.ConnectionType != "direct" || connectionTransport(conn) == "libp2p-relay-v2" {
		return reject("connection_not_direct")
	}
	now := time.Now()
	if observation.ObservedAt.IsZero() {
		return reject("observed_at_missing")
	}
	if observation.ObservedAt.After(now.Add(inviteClockSkew)) {
		return reject("observed_at_in_future")
	}
	if now.Sub(observation.ObservedAt) > peerAssistedCandidateTTL {
		return reject("observation_expired")
	}
	address, err := multiaddr.NewMultiaddr(observation.ObservedMultiaddr)
	if err != nil {
		return reject("observed_multiaddress_invalid")
	}
	if transportFor(address) != "libp2p-"+observation.Transport {
		return reject("transport_mismatch")
	}
	if inviteFamily(address) != observation.AddressFamily {
		return reject("address_family_mismatch")
	}
	localDirection := conn.Stat().Direction
	observerDirection := observation.ConnectionDirection
	if localDirection == network.DirInbound && observerDirection != "outbound" || localDirection == network.DirOutbound && observerDirection != "inbound" {
		return reject("connection_direction_mismatch")
	}
	localAddress := conn.LocalMultiaddr()
	if inviteFamily(localAddress) != observation.AddressFamily {
		return reject("local_connection_family_mismatch")
	}
	socketID := ""
	var socketGeneration uint64
	switch observation.Transport {
	case "tcp":
		if localDirection != network.DirInbound || !n.matchesTCPListener(localAddress) {
			return reject("tcp_observation_not_on_inbound_listener")
		}
		socketID, socketGeneration = n.identifyTCPSocket(localAddress)
		if socketID == "" || socketGeneration == 0 {
			return reject("tcp_listener_provenance_missing")
		}
	case "quic-v1":
		socketID, socketGeneration = n.identifySocket(localAddress)
		if socketID == "" || socketGeneration == 0 {
			return reject("quic_shared_socket_provenance_missing")
		}
	default:
		return reject("transport_unsupported")
	}
	remoteAddress := conn.RemoteMultiaddr()
	changed := n.reachability.observeOnSocketWithEvidence(address, conn.RemotePeer(), "libp2p-"+observation.Transport, socketID, socketGeneration,
		"peer-assisted", remoteAddress.String(), observation.ConnectionDirection, now)
	if n.natProfiler != nil {
		generation := n.reachability.snapshot(now).NetworkGeneration
		transport := "libp2p-" + observation.Transport
		n.natProfiler.recordMappingWithLocalPort("peer-assisted", address.String(), remoteAddress.String(), transport,
			socketID, socketGeneration, generation, natLocalPortFromMultiaddr(localAddress, transport), now)
		n.natProfiler.recordPeerAssisted(true, conn.RemotePeer().String(), "local-validation", "", now)
	}
	if changed {
		n.publishReachability()
	} else {
		n.refreshCoordinationCandidates()
	}
	return ""
}

func peerAssistedControlFailureCode(err error) string {
	if err == nil {
		return "unknown_control_failure"
	}
	message := strings.ToLower(err.Error())
	switch {
	case strings.Contains(message, "request id") || strings.Contains(message, "mismatched"):
		return "request_or_identity_mismatch"
	case strings.Contains(message, "timestamp") || strings.Contains(message, "stale"):
		return "response_timestamp_invalid"
	case strings.Contains(message, "transport"):
		return "response_transport_invalid"
	case strings.Contains(message, "multiaddress") || strings.Contains(message, "endpoint"):
		return "response_endpoint_invalid"
	case strings.Contains(message, "rate limit"):
		return "request_rate_limited"
	case strings.Contains(message, "direct connection"):
		return "no_authenticated_direct_connection"
	case strings.Contains(message, "stream"):
		return "control_stream_failure"
	case strings.Contains(message, "context deadline") || strings.Contains(message, "timeout"):
		return "request_timeout"
	default:
		return "control_observation_request_failed"
	}
}

func (n *Node) matchesTCPListener(local multiaddr.Multiaddr) bool {
	if local == nil {
		return false
	}
	localPort, err := local.ValueForProtocol(multiaddr.P_TCP)
	if err != nil {
		return false
	}
	for _, listener := range n.host.Network().ListenAddresses() {
		listenerPort, err := listener.ValueForProtocol(multiaddr.P_TCP)
		if err != nil || listenerPort != localPort || inviteFamily(listener) != inviteFamily(local) {
			continue
		}
		listenerIP, listenerOK := addressIP(listener)
		localIP, localOK := addressIP(local)
		if listenerOK && localOK && (listenerIP.IsUnspecified() || listenerIP == localIP) {
			return true
		}
	}
	return false
}

func (n *Node) identifyTCPSocket(local multiaddr.Multiaddr) (string, uint64) {
	if !n.matchesTCPListener(local) {
		return "", 0
	}
	port, err := local.ValueForProtocol(multiaddr.P_TCP)
	if err != nil {
		return "", 0
	}
	family := inviteFamily(local)
	if family != "ipv4" && family != "ipv6" {
		return "", 0
	}
	return fmt.Sprintf("tcp-listener-%s-%s", family, port), 1
}

func addressIP(address multiaddr.Multiaddr) (netip.Addr, bool) {
	if address == nil {
		return netip.Addr{}, false
	}
	for _, code := range []int{multiaddr.P_IP4, multiaddr.P_IP6} {
		if raw, err := address.ValueForProtocol(code); err == nil {
			ip, err := netip.ParseAddr(raw)
			return ip, err == nil
		}
	}
	return netip.Addr{}, false
}

// AddAdvancedInvite adds only fresh, signed, public candidates to this node's
// local recovery hints. It does not dial or persist the invite envelope.
func (n *Node) AddAdvancedInvite(value invite.AdvancedInvite) error {
	if n == nil || n.ctx.Err() != nil {
		return errors.New("node is closed")
	}
	now := time.Now()
	if err := invite.VerifyAdvancedInvite(value, now); err != nil {
		return n.invitationTimeError(err)
	}
	id, err := peer.Decode(value.PeerID)
	if err != nil || id == n.host.ID() {
		return ErrSelfAdvancedInvite
	}
	candidates := value.UsableCandidates(now)
	if len(candidates) == 0 {
		return fmt.Errorf("%w: valid advanced invite has no fresh candidates; request a newly generated invite", invite.ErrCandidateStale)
	}
	hints := make([]PeerAddressHint, 0, min(len(candidates), maxRoutingAddressHints))
	addrs := make([]multiaddr.Multiaddr, 0, cap(hints))
	addressExpiry := make(map[string]time.Time, cap(hints))
	for _, candidate := range candidates {
		if len(hints) == maxRoutingAddressHints {
			break
		}
		address, err := multiaddr.NewMultiaddr(candidate.Multiaddr)
		if err != nil {
			return fmt.Errorf("parse signed invite candidate: %w", err)
		}
		info, err := peer.AddrInfoFromP2pAddr(address)
		if err != nil || info.ID != id || len(info.Addrs) != 1 {
			return errors.New("signed invite candidate identity mismatch")
		}
		expires, ok := networkclock.AnchorExpiry(now, time.UnixMilli(candidate.ExpiresAt), advancedInviteHintTTL)
		if !ok {
			continue
		}
		hints = append(hints, PeerAddressHint{
			Address: candidate.Multiaddr, Source: "invite-v2/" + candidate.Source,
			Transport: candidate.Transport, Family: candidate.Family, Claim: candidate.Claim,
			NetworkEpoch: candidate.NetworkEpoch, SocketGeneration: candidate.SocketGeneration,
			Received: time.UnixMilli(candidate.ObservedAt), Expires: expires,
		})
		addrs = append(addrs, info.Addrs[0])
		addressExpiry[candidate.Multiaddr] = expires
	}
	changed := n.registry.observeAdvancedInviteHints(id.String(), hints, now)
	record, ok := n.registry.peerRecord(id.String())
	if !ok {
		return errors.New("advanced invite candidates were rejected by the local Peer Registry")
	}
	stored := make(map[string]struct{}, len(record.RoutingAddressHints))
	for _, hint := range record.RoutingAddressHints {
		if validRoutingAddressHint(hint, id.String(), now) {
			stored[hint.Address] = struct{}{}
		}
	}
	accepted := make([]multiaddr.Multiaddr, 0, len(addrs))
	for index, hint := range hints {
		if _, ok := stored[hint.Address]; ok && index < len(addrs) {
			accepted = append(accepted, addrs[index])
		}
	}
	if len(accepted) == 0 {
		return errors.New("advanced invite candidates were rejected or superseded in the local Peer Registry")
	}
	for _, address := range uniqueMultiaddrs(accepted) {
		fullAddress := address.Encapsulate(multiaddr.StringCast("/p2p/" + id.String())).String()
		expires := addressExpiry[fullAddress]
		inviteExpiry, ok := networkclock.AnchorExpiry(now, time.UnixMilli(value.ExpiresAt), invite.AdvancedInviteLifetime)
		if ok && inviteExpiry.Before(expires) {
			expires = inviteExpiry
		}
		ttl := min(time.Until(expires), peerstore.TempAddrTTL)
		if ttl > 0 {
			n.host.Peerstore().AddAddrs(id, []multiaddr.Multiaddr{address}, ttl)
		}
	}
	if changed {
		n.requestRegistrySave()
	}
	n.wakeRecovery()
	n.emit(Event{Kind: "advanced-invite-imported", PeerID: id, Connections: n.ConnectionCount()})
	return nil
}

func publicInviteEndpoint(address multiaddr.Multiaddr) bool {
	if address == nil {
		return false
	}
	if inviteTransport(address) == "relay-v2" {
		beforeCircuit := strings.SplitN(address.String(), "/p2p-circuit", 2)[0]
		peerIndex := strings.LastIndex(beforeCircuit, "/p2p/")
		if peerIndex < 0 {
			return false
		}
		base, err := multiaddr.NewMultiaddr(beforeCircuit[:peerIndex])
		if err != nil {
			return false
		}
		_, tcpErr := base.ValueForProtocol(multiaddr.P_TCP)
		_, quicErr := base.ValueForProtocol(multiaddr.P_QUIC_V1)
		return (tcpErr == nil || quicErr == nil) && netpolicy.IsPublicMultiaddr(base)
	}
	if _, err := address.ValueForProtocol(multiaddr.P_QUIC_V1); err == nil {
		if _, udpErr := address.ValueForProtocol(multiaddr.P_UDP); udpErr != nil {
			return false
		}
	} else if _, err := address.ValueForProtocol(multiaddr.P_TCP); err != nil {
		return false
	}
	if _, err := address.ValueForProtocol(multiaddr.P_IP4); err != nil {
		if _, err6 := address.ValueForProtocol(multiaddr.P_IP6); err6 != nil {
			return false
		}
	}
	return netpolicy.IsPublicMultiaddr(address)
}

func inviteTransport(address multiaddr.Multiaddr) string {
	if address == nil {
		return ""
	}
	if _, err := address.ValueForProtocol(multiaddr.P_CIRCUIT); err == nil {
		return "relay-v2"
	}
	// NAT.5 adds WSS as a way to reach an existing Relay service. It is not a
	// direct Invite candidate type; keeping it out avoids describing a WSS path
	// as ordinary direct TCP in the current signed candidate schema.
	if isSecureWebsocketAddress(address) {
		return ""
	}
	if _, err := address.ValueForProtocol(multiaddr.P_QUIC_V1); err == nil {
		if _, udpErr := address.ValueForProtocol(multiaddr.P_UDP); udpErr == nil {
			return "quic-v1"
		}
	}
	if _, err := address.ValueForProtocol(multiaddr.P_TCP); err == nil {
		return "tcp"
	}
	return ""
}

func inviteFamily(address multiaddr.Multiaddr) string {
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

func multiaddrEndpoint(address multiaddr.Multiaddr) (netip.Addr, uint16, bool) {
	if address == nil {
		return netip.Addr{}, 0, false
	}
	var ip netip.Addr
	if raw, err := address.ValueForProtocol(multiaddr.P_IP4); err == nil {
		ip, err = netip.ParseAddr(raw)
		if err != nil {
			return netip.Addr{}, 0, false
		}
	} else if raw, err := address.ValueForProtocol(multiaddr.P_IP6); err == nil {
		ip, err = netip.ParseAddr(raw)
		if err != nil {
			return netip.Addr{}, 0, false
		}
	} else {
		return netip.Addr{}, 0, false
	}
	portText, err := address.ValueForProtocol(multiaddr.P_TCP)
	if err != nil {
		portText, err = address.ValueForProtocol(multiaddr.P_UDP)
	}
	if err != nil {
		return netip.Addr{}, 0, false
	}
	port, err := netip.ParseAddrPort(net.JoinHostPort(ip.String(), portText))
	if err != nil {
		return netip.Addr{}, 0, false
	}
	return ip, port.Port(), true
}

func inviteCandidateRank(candidate invite.InviteCandidate) int {
	if candidate.Claim == "confirmed-for-address" {
		return 0
	}
	switch candidate.Source {
	case "port-mapping":
		return 1
	case "relay-reservation":
		return 2
	case "listener":
		return 3
	case "identify":
		return 4
	case "peer-assisted":
		return 5
	case "distributed-stun":
		return 6
	case "external-stun":
		return 7
	case "authenticated-history":
		return 8
	default:
		return 9
	}
}

func rankInviteCandidates(candidates []invite.InviteCandidate) []invite.InviteCandidate {
	return rankInviteCandidatesWithFamily(candidates, "")
}

// rankInviteCandidatesWithFamily uses only authenticated inbound direct
// connection history as a tie-breaker. Candidate source trust remains primary,
// and the preference never turns an unverified endpoint into a verified one.
func rankInviteCandidatesWithFamily(candidates []invite.InviteCandidate, preferredFamily string) []invite.InviteCandidate {
	less := func(a, b invite.InviteCandidate) bool {
		if inviteCandidateRank(a) != inviteCandidateRank(b) {
			return inviteCandidateRank(a) < inviteCandidateRank(b)
		}
		if preferredFamily != "" && (a.Family == preferredFamily) != (b.Family == preferredFamily) {
			return a.Family == preferredFamily
		}
		if a.ObservedAt != b.ObservedAt {
			return a.ObservedAt > b.ObservedAt
		}
		return a.Multiaddr < b.Multiaddr
	}
	sort.Slice(candidates, func(i, j int) bool {
		return less(candidates[i], candidates[j])
	})
	if len(candidates) <= invite.AdvancedInviteMaxCandidates {
		return candidates
	}
	selected := make([]invite.InviteCandidate, 0, invite.AdvancedInviteMaxCandidates)
	used := make(map[string]struct{}, invite.AdvancedInviteMaxCandidates)
	families, transports := map[string]bool{}, map[string]bool{}
	for _, candidate := range candidates {
		if !families[candidate.Family] || !transports[candidate.Transport] {
			selected = append(selected, candidate)
			used[candidate.Multiaddr] = struct{}{}
			families[candidate.Family], transports[candidate.Transport] = true, true
			if len(selected) == invite.AdvancedInviteMaxCandidates {
				return selected
			}
		}
	}
	for _, candidate := range candidates {
		if len(selected) == invite.AdvancedInviteMaxCandidates {
			break
		}
		if _, exists := used[candidate.Multiaddr]; !exists {
			selected = append(selected, candidate)
		}
	}
	slices.SortFunc(selected, func(a, b invite.InviteCandidate) int {
		if less(a, b) {
			return -1
		}
		if less(b, a) {
			return 1
		}
		return 0
	})
	return selected
}

func minTime(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}
