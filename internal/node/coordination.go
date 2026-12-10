package node

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"sort"
	"strings"
	"time"

	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peer"
	ma "github.com/multiformats/go-multiaddr"
	"github.com/pornaul/pornaul/internal/coordination"
	"github.com/pornaul/pornaul/internal/invite"
	"github.com/pornaul/pornaul/internal/netpolicy"
)

// localCoordinationV4Candidates adapts the existing signed candidate collector
// for a coordinator entry. It never invents reachability evidence and caps the
// advertised set independently of the general Invite candidate limit.
func (n *Node) localCoordinationV4Candidates(ctx context.Context) (uint64, []invite.InteractiveCandidateV3, error) {
	if n == nil || n.ctx.Err() != nil {
		return 0, nil, errors.New("node is not running")
	}
	if ctx == nil {
		ctx = n.ctx
	}
	state, _, err := n.localInteractiveCandidateStateV3(ctx)
	if err != nil {
		return 0, nil, err
	}
	candidates := make([]invite.InteractiveCandidateV3, 0, invite.InteractiveSessionV4MaxCoordCandidates)
	for _, candidate := range state.Candidates {
		if candidate.Transport != "quic-v1" && candidate.Transport != "relay-v2" && candidate.Transport != "wss" {
			continue
		}
		candidates = append(candidates, candidate)
		if len(candidates) == invite.InteractiveSessionV4MaxCoordCandidates {
			break
		}
	}
	if state.NetworkGeneration != 0 && len(candidates) < invite.InteractiveSessionV4MaxCoordCandidates {
		for _, address := range n.host.Addrs() {
			candidate, ok := n.localWSSCoordinatorCandidate(address, state.NetworkGeneration)
			if !ok {
				continue
			}
			duplicate := false
			for _, current := range candidates {
				if current.Multiaddr == candidate.Multiaddr {
					duplicate = true
					break
				}
			}
			if !duplicate {
				candidates = append(candidates, candidate)
			}
			if len(candidates) == invite.InteractiveSessionV4MaxCoordCandidates {
				break
			}
		}
	}
	if len(candidates) == 0 || state.NetworkGeneration == 0 {
		return 0, nil, errors.New("no current public QUIC, WSS, or Relay coordinator candidate is available")
	}
	sort.Slice(candidates, func(i, j int) bool { return candidates[i].ObservationID < candidates[j].ObservationID })
	return state.NetworkGeneration, candidates, nil
}

func (n *Node) localWSSCoordinatorCandidate(address ma.Multiaddr, generation uint64) (invite.InteractiveCandidateV3, bool) {
	if n == nil || n.host == nil || generation == 0 || !isSecureWebsocketAddress(address) || !publicInviteEndpoint(address) {
		return invite.InteractiveCandidateV3{}, false
	}
	if _, err := address.ValueForProtocol(ma.P_CIRCUIT); err == nil {
		return invite.InteractiveCandidateV3{}, false
	}
	if _, err := address.ValueForProtocol(ma.P_P2P); err == nil {
		return invite.InteractiveCandidateV3{}, false
	}
	full := address.Encapsulate(ma.StringCast("/p2p/" + n.host.ID().String()))
	identity := invite.InviteCandidate{Multiaddr: full.String(), Transport: "wss", Family: inviteFamily(address),
		Source: "listener", Claim: "observed-unverified", NetworkEpoch: generation}
	observationID, err := n.interactiveV3ObservationID(identity)
	if err != nil {
		return invite.InteractiveCandidateV3{}, false
	}
	return invite.InteractiveCandidateV3{ObservationID: observationID, Multiaddr: full.String(),
		Transport: "wss", Family: inviteFamily(address), Source: "listener", Claim: "observed-unverified",
		NetworkGeneration: generation}, true
}

// connectV4Coordinator uses only the coordinator addresses covered by its
// signed v4 entry. A coordinator connection is an intermediate path and never
// completes the target Invite session.
func (n *Node) connectV4Coordinator(ctx context.Context, coordinator peer.ID, candidates []invite.InteractiveCandidateV3) error {
	if n == nil || n.host == nil || coordinator == "" || coordinator == n.host.ID() || len(candidates) == 0 || len(candidates) > invite.InteractiveSessionV4MaxCoordCandidates {
		return errors.New("coordination v2 coordinator candidate set is invalid")
	}
	if ctx == nil {
		ctx = n.ctx
	}
	ctx, cancel := context.WithTimeout(ctx, operationTimeout)
	defer cancel()
	if n.Connected(coordinator) {
		return nil
	}
	var failures []error
	for _, candidate := range candidates {
		if err := ctx.Err(); err != nil {
			return err
		}
		if candidate.NetworkGeneration == 0 || candidate.Multiaddr == "" {
			continue
		}
		address, err := ma.NewMultiaddr(candidate.Multiaddr)
		if err != nil {
			continue
		}
		info, err := peer.AddrInfoFromP2pAddr(address)
		if err != nil || info.ID != coordinator || len(info.Addrs) != 1 {
			continue
		}
		base := info.Addrs[0]
		if candidate.Transport == "quic-v1" {
			if candidate.SocketGeneration == 0 {
				continue
			}
			if _, err := base.ValueForProtocol(ma.P_QUIC_V1); err != nil || !netpolicy.IsPublicMultiaddr(base) {
				continue
			}
		} else if candidate.Transport == "relay-v2" {
			if _, err := base.ValueForProtocol(ma.P_CIRCUIT); err != nil || candidate.Source != "relay-reservation" {
				continue
			}
		} else if candidate.Transport == "wss" {
			if !isSecureWebsocketAddress(base) || candidate.Source != "listener" ||
				candidate.Claim != "observed-unverified" || !publicInviteEndpoint(base) {
				continue
			}
		} else {
			continue
		}
		select {
		case n.dialSem <- struct{}{}:
		case <-ctx.Done():
			return ctx.Err()
		}
		err = n.connectHost(ctx, *info, "interactive-v4-coordinator")
		<-n.dialSem
		if err == nil && n.Connected(coordinator) {
			return nil
		}
		if err != nil {
			failures = append(failures, err)
		}
	}
	if len(failures) == 0 {
		return errors.New("coordination v2 has no policy-approved current coordinator address")
	}
	return fmt.Errorf("could not reach signed coordination v2 candidate: %w", errors.Join(failures...))
}

// CoordinatePeer manually prepares and attempts one bounded direct QUIC connection plan.
// Automatic Recovery uses the same service after ordinary libp2p dialing fails.
func (n *Node) CoordinatePeer(ctx context.Context, target peer.ID) (coordination.Session, error) {
	if n.coordination == nil {
		return coordination.Session{}, errors.New("connection coordination is unavailable")
	}
	n.refreshCoordinationCandidates()
	session, err := n.coordination.Coordinate(ctx, target, n.coordinationCoordinators(target))
	if err != nil {
		n.cacheCoordinatorRejections(target)
	}
	return session, err
}

func (n *Node) refreshCoordinationCandidates() {
	if n.coordCandidates == nil {
		return
	}
	now := time.Now()
	var candidates []coordination.Candidate
	var rejected []string
	rejectedCount := 0
	policy := n.coordinationCandidatePolicy()
	reachability := n.reachability.snapshot(now)
	networkGeneration := reachability.NetworkGeneration
	addrs := make(map[string]struct{})
	confirmed := make(map[string]bool)
	currentObserved := make(map[string]bool)
	for _, raw := range reachability.PublicAddresses {
		confirmed[raw] = true
	}
	for _, observation := range reachability.Observed {
		if observation.NetworkGeneration == networkGeneration && observation.Status == "observed · unconfirmed" {
			currentObserved[coordinationAddressKey(observation.Address)] = true
		}
	}
	for _, raw := range n.host.Network().ListenAddresses() {
		address := raw
		if _, err := address.ValueForProtocol(ma.P_QUIC_V1); err != nil {
			continue
		}
		address = address.Decapsulate(ma.StringCast("/quic-v1"))
		if _, err := address.ValueForProtocol(ma.P_UDP); err != nil {
			continue
		}
		socketID := address.String()
		for i, local := range n.stunLocalSockets {
			if sameUDPFamily(local, address) {
				socketID = fmt.Sprintf("shared-udp-%d-%s", i, local)
				break
			}
		}
		candidate, err := coordination.AddressCandidateWithPolicy(n.host.ID(), address, coordination.SourceLocal, 50, socketID, 1, policy)
		if err == nil {
			candidate.NetworkGeneration = networkGeneration
			candidates = append(candidates, candidate)
			addrs[candidate.Address] = struct{}{}
		} else {
			rejectedCount++
			rejected = appendReason(rejected, err.Error())
		}
	}
	for _, raw := range n.host.Addrs() {
		address := raw
		if _, err := address.ValueForProtocol(ma.P_QUIC_V1); err != nil {
			continue
		}
		address = address.Decapsulate(ma.StringCast("/quic-v1"))
		if _, err := address.ValueForProtocol(ma.P_UDP); err != nil {
			continue
		}
		source := coordination.SourceObserved
		for confirmedAddress := range confirmed {
			validated, err := ma.NewMultiaddr(confirmedAddress)
			if err != nil {
				continue
			}
			validated = validated.Decapsulate(ma.StringCast("/quic-v1"))
			if address.Equal(validated) {
				source = coordination.SourceVerified
				break
			}
		}
		if source != coordination.SourceVerified && !currentObserved[coordinationAddressKey(address.String())] && !n.isCurrentLocalNetworkAddress(address) {
			continue
		}
		socketID := address.String()
		for i, local := range n.stunLocalSockets {
			if sameUDPFamily(local, address) {
				socketID = fmt.Sprintf("shared-udp-%d-%s", i, local)
				break
			}
		}
		candidate, err := coordination.AddressCandidateWithPolicy(n.host.ID(), address, source, 70, socketID, 1, policy)
		if err == nil {
			candidate.NetworkGeneration = networkGeneration
			if source == coordination.SourceVerified {
				candidate.Verification = "verified"
			}
			if _, exists := addrs[candidate.Address]; !exists {
				candidates = append(candidates, candidate)
				addrs[candidate.Address] = struct{}{}
			}
		} else {
			rejectedCount++
			rejected = appendReason(rejected, err.Error())
		}
	}
	for _, observation := range n.reachability.snapshot(now).Observed {
		age := now.Sub(observation.LastObserved)
		if observation.NetworkGeneration != networkGeneration || observation.Scope != "global-looking" || observation.Status != "observed · unconfirmed" || observation.Transport != "libp2p-quic-v1" || observation.SocketID == "" || observation.SocketGeneration == 0 || age < 0 || age > 2*time.Minute {
			continue
		}
		observed, err := ma.NewMultiaddr(observation.Address)
		if err != nil {
			continue
		}
		ip, errIP := observed.ValueForProtocol(ma.P_IP4)
		if errIP != nil {
			ip, errIP = observed.ValueForProtocol(ma.P_IP6)
		}
		port, errPort := observed.ValueForProtocol(ma.P_UDP)
		if errIP != nil || errPort != nil {
			continue
		}
		address, err := observedQUICAddress(net.JoinHostPort(ip, port))
		if err != nil {
			continue
		}
		candidate, err := coordination.AddressCandidateWithPolicy(n.host.ID(), address, coordination.SourceObserved, 60, observation.SocketID, observation.SocketGeneration, policy)
		if err != nil {
			rejectedCount++
			rejected = appendReason(rejected, err.Error())
			continue
		}
		remaining := 2*time.Minute - age
		if remaining < coordination.MinCandidateLifetime {
			continue
		}
		candidate.TTLMillis = uint32(remaining / time.Millisecond)
		candidate.ObservedAt = observation.LastObserved
		candidate.NetworkGeneration = observation.NetworkGeneration
		if _, exists := addrs[candidate.Address]; !exists {
			candidates = append(candidates, candidate)
			addrs[candidate.Address] = struct{}{}
		}
	}
	n.stunMu.RLock()
	observations := make([]STUNObservation, 0, len(n.stunObservations))
	for _, observation := range n.stunObservations {
		observations = append(observations, observation)
	}
	n.stunMu.RUnlock()
	for _, observation := range observations {
		age := now.Sub(observation.Checked)
		if observation.NetworkGeneration != networkGeneration || observation.Status == "failed" || observation.Status == "stale · unverified" || observation.Checked.IsZero() || age < 0 || age > 2*time.Minute || observation.SocketID == "" || observation.SocketGeneration == 0 {
			continue
		}
		address, err := observedQUICAddress(observation.Endpoint)
		if err != nil {
			continue
		}
		candidate, err := coordination.AddressCandidateWithPolicy(n.host.ID(), address, coordination.SourceSTUN, 75, observation.SocketID, observation.SocketGeneration, policy)
		if err == nil {
			remaining := 2*time.Minute - age
			remaining = min(remaining, 20*time.Second)
			if remaining < coordination.MinCandidateLifetime {
				continue
			}
			candidate.TTLMillis = uint32(remaining / time.Millisecond)
			candidate.ObservedAt = observation.Checked
			candidate.NetworkGeneration = observation.NetworkGeneration
			candidates = append(candidates, candidate)
		} else {
			rejectedCount++
			rejected = appendReason(rejected, err.Error())
		}
	}
	if len(candidates) == 0 && len(rejected) == 0 {
		rejected = append(rejected, "no active UDP/QUIC listener or fresh observed candidate was found")
	}
	_ = n.coordCandidates.ReplaceWithPolicy(n.host.ID(), candidates, now, policy)
	n.coordCandidates.SetDiagnostics(n.host.ID(), len(candidates), rejectedCount, rejected, now)
}

func coordinationAddressKey(raw string) string {
	address, err := ma.NewMultiaddr(raw)
	if err != nil {
		return raw
	}
	if _, err := address.ValueForProtocol(ma.P_QUIC_V1); err == nil {
		address = address.Decapsulate(ma.StringCast("/quic-v1"))
	}
	if _, err := address.ValueForProtocol(ma.P_P2P); err == nil {
		if info, err := peer.AddrInfoFromP2pAddr(address); err == nil {
			address = address.Decapsulate(ma.StringCast("/p2p/" + info.ID.String()))
		}
	}
	return address.String()
}

func (n *Node) isCurrentLocalNetworkAddress(address ma.Multiaddr) bool {
	if n.networkMonitor == nil || address == nil {
		return false
	}
	for _, protocol := range []int{ma.P_IP4, ma.P_IP6} {
		raw, err := address.ValueForProtocol(protocol)
		if err != nil {
			continue
		}
		ip, err := netip.ParseAddr(raw)
		return err == nil && n.networkMonitor.HasLocalAddress(ip.Unmap())
	}
	return false
}

// identifySocket binds a remote Identify observation to the currently shared
// local QUIC UDP socket. Generation is fixed for this host lifetime because
// libp2p does not replace its listening socket in place.
func (n *Node) identifySocket(local ma.Multiaddr) (string, uint64) {
	if local == nil || transportFor(local) != "libp2p-quic-v1" {
		return "", 0
	}
	localPort, err := local.ValueForProtocol(ma.P_UDP)
	if err != nil {
		return "", 0
	}
	for index, socket := range n.stunLocalSockets {
		address, err := ma.NewMultiaddr(socket)
		if err != nil || !sameUDPFamily(socket, local) {
			continue
		}
		port, err := address.ValueForProtocol(ma.P_UDP)
		if err == nil && port == localPort {
			return n.stunSocketID(index), 1
		}
	}
	return "", 0
}

func (n *Node) connectionSocketEvidence(local ma.Multiaddr) (string, uint64, string) {
	switch transportFor(local) {
	case "libp2p-quic-v1":
		if id, generation := n.identifySocket(local); id != "" && generation != 0 {
			return id, generation, "shared-quic-udp-listener"
		}
	case "libp2p-tcp":
		if id, generation := n.identifyTCPSocket(local); id != "" && generation != 0 {
			return id, generation, "tcp-listener"
		}
	}
	if local != nil {
		return "", 0, "transport-reported-local-endpoint"
	}
	return "", 0, "transport-socket-unavailable"
}

func (n *Node) currentSocketGenerations() map[string]uint64 {
	result := make(map[string]uint64)
	if n == nil || n.host == nil {
		return result
	}
	for _, local := range n.host.Network().ListenAddresses() {
		id, generation, _ := n.connectionSocketEvidence(local)
		if id != "" && generation != 0 {
			result[id] = generation
		}
	}
	return result
}

func (n *Node) coordinationCandidatePolicy() coordination.CandidatePolicy {
	policy := coordination.CandidatePolicy{
		AllowLoopback: n.relayDiagnostic || n.stunDiagnostic,
		AllowPrivate:  n.stunDiagnostic,
	}
	if n.networkMonitor != nil {
		policy.AllowedLocalIPv6Ranges = n.networkMonitor.LocalIPv6Prefixes()
	}
	return policy
}

func appendReason(reasons []string, reason string) []string {
	for _, existing := range reasons {
		if existing == reason {
			return reasons
		}
	}
	return append(reasons, reason)
}

func (n *Node) localCoordinationCandidates(parent context.Context, _ peer.ID) []coordination.Candidate {
	if n.coordCandidates == nil {
		return nil
	}
	n.refreshCoordinationCandidates()
	candidates := n.coordCandidates.ForPeer(n.host.ID(), time.Now())
	if len(candidates) == 0 && n.ctx.Err() == nil {
		// Reuse the existing authenticated Control observation path and its
		// cooldown/concurrency bounds. Never start External STUN here.
		ctx, cancel := context.WithTimeout(parent, peerObservationTotalLimit)
		n.refreshPeerAssistedObservations(ctx)
		cancel()
		n.refreshCoordinationCandidates()
		candidates = n.coordCandidates.ForPeer(n.host.ID(), time.Now())
	}
	return candidates
}

func (n *Node) dialCoordinationCandidate(ctx context.Context, target peer.ID, candidates []coordination.Candidate) error {
	if ctx == nil {
		ctx = n.ctx
	}
	// Keep this callback bounded even when invoked without a service deadline.
	ctx, cancel := context.WithTimeout(ctx, operationTimeout)
	defer cancel()
	addresses := make([]ma.Multiaddr, 0, len(candidates))
	seen := make(map[string]struct{})
	for _, candidate := range candidates {
		if err := coordination.ValidateCandidateWithPolicy(candidate, target, n.coordinationCandidatePolicy()); err != nil {
			continue
		}
		if candidate.Transport != "quic-v1" {
			continue
		}
		full, err := ma.NewMultiaddr(candidate.Address)
		if err != nil {
			continue
		}
		info, err := peer.AddrInfoFromP2pAddr(full)
		if err != nil || info.ID != target {
			continue
		}
		for _, address := range info.Addrs {
			if _, ok := seen[address.String()]; ok {
				continue
			}
			seen[address.String()] = struct{}{}
			addresses = append(addresses, address)
		}
	}
	if len(addresses) == 0 {
		return errors.New("coordination plan has no current usable QUIC addresses")
	}
	select {
	case n.dialSem <- struct{}{}:
		defer func() { <-n.dialSem }()
	case <-ctx.Done():
		return ctx.Err()
	}
	ctx = network.WithForceDirectDial(ctx, "pornaul connection coordination")
	if n.relayDiagnostic && n.testGate != nil && n.testGate.blocked == target && n.testGate.only == "" {
		// A diagnostic block normally denies this peer. Lift it only for this
		// authenticated, bounded coordination dial and restore it immediately.
		n.testGate.setCoordination(target, true)
		defer n.testGate.setCoordination(target, false)
	}
	// First use the available outbound direction. QUIC's simultaneous server
	// role can otherwise wait for an impossible incoming handshake. Reserve
	// the rest of this same bounded dial window for simultaneous traversal.
	firstCtx := ctx
	var firstCancel context.CancelFunc
	if deadline, ok := ctx.Deadline(); ok {
		firstCtx, firstCancel = context.WithTimeout(ctx, time.Until(deadline)/2)
	} else {
		firstCtx, firstCancel = context.WithTimeout(ctx, interactiveDialTimeout/2)
	}
	err := n.connectHost(firstCtx, peer.AddrInfo{ID: target, Addrs: addresses}, "coordination")
	firstCancel()
	if err == nil || n.Connected(target) {
		return nil
	}
	if ctx.Err() != nil {
		return fmt.Errorf("direct coordinated QUIC dial: %w", err)
	}
	client := n.host.ID().String() < target.String()
	ctx = network.WithSimultaneousConnect(ctx, client, "pornaul connection coordination")
	if err := n.connectHost(ctx, peer.AddrInfo{ID: target, Addrs: addresses}, "coordination"); err != nil {
		// A local denial can complete before the scheduled remote outbound
		// attempt. Retain the same slot and deadline while allowing that
		// authenticated reverse connection to satisfy this plan.
		ticker := time.NewTicker(50 * time.Millisecond)
		defer ticker.Stop()
		for {
			if n.Connected(target) {
				return nil
			}
			select {
			case <-ctx.Done():
				return fmt.Errorf("direct coordinated QUIC dial: %w", err)
			case <-ticker.C:
			}
		}
	}
	return nil
}

func (n *Node) runCoordinationEvents() {
	defer n.workers.Done()
	if n.coordination == nil {
		return
	}
	for {
		select {
		case <-n.ctx.Done():
			return
		case event := <-n.coordination.Events():
			session := event.Session
			id := parsePeer(session.Peer)
			if id != "" {
				n.recoveryMu.Lock()
				state := n.retries[id]
				if event.Kind == "coordination-started" || session.State == coordination.StateCandidateExchange || session.State == coordination.StateScheduled || session.State == coordination.StateConnecting {
					state.currentStrategy = "coordinated-quic"
					state.coordinationSession = session.ID
				} else if state.coordinationSession == session.ID {
					state.coordinationSession = ""
				}
				if event.Kind == "coordination-connected" && session.Coordinator != n.host.ID().String() && n.Connected(id) {
					state.currentStrategy = ""
					state.lastSuccessfulStrategy = "coordinated-quic"
					state.selectedTransport = "quic-v1"
					state.lastErr = ""
					state.next = time.Time{}
					state.failures = 0
				}
				n.retries[id] = state
				n.recoveryMu.Unlock()
			}
			n.emit(Event{Kind: event.Kind, PeerID: id, Err: event.Err, Connections: n.ConnectionCount(), Coordination: &session})
		}
	}
}

func sameUDPFamily(local string, address ma.Multiaddr) bool {
	parsed, err := ma.NewMultiaddr(local)
	if err != nil {
		return false
	}
	_, local4 := parsed.ValueForProtocol(ma.P_IP4)
	_, addr4 := address.ValueForProtocol(ma.P_IP4)
	_, local6 := parsed.ValueForProtocol(ma.P_IP6)
	_, addr6 := address.ValueForProtocol(ma.P_IP6)
	return local4 == nil && addr4 == nil || local6 == nil && addr6 == nil
}

func observedQUICAddress(endpoint string) (ma.Multiaddr, error) {
	host, port, err := net.SplitHostPort(endpoint)
	if err != nil {
		return nil, err
	}
	ip, err := netip.ParseAddr(strings.Trim(host, "[]"))
	if err != nil {
		return nil, err
	}
	if ip.IsPrivate() || ip.IsLoopback() || ip.IsLinkLocalUnicast() || !ip.IsGlobalUnicast() || ip.Is6() && !netpolicy.IsPublicIPv6(ip) {
		return nil, errors.New("observed endpoint is not globally routable")
	}
	protocolName := "ip6"
	if ip.Is4() {
		protocolName = "ip4"
	}
	address, err := ma.NewMultiaddr(fmt.Sprintf("/%s/%s/udp/%s/quic-v1", protocolName, ip.String(), port))
	if err != nil {
		return nil, err
	}
	if !netpolicy.IsPublicMultiaddr(address) {
		return nil, errors.New("observed endpoint is not publicly routable")
	}
	return address, nil
}

func parsePeer(raw string) peer.ID { id, _ := peer.Decode(raw); return id }
