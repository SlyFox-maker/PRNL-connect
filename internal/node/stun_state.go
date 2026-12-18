package node

import (
	"context"
	"fmt"
	"math/rand"
	"net"
	"net/netip"
	"slices"
	"strings"
	"time"

	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/multiformats/go-multiaddr"
	manet "github.com/multiformats/go-multiaddr/net"
	"github.com/pornaul/pornaul/internal/control"
	"github.com/pornaul/pornaul/internal/netpolicy"
	"github.com/pornaul/pornaul/internal/stunservice"
)

const stunObservationTTL = 10 * time.Minute

type STUNObservation struct {
	Provider          string
	ProbeTarget       string
	Endpoint          string
	SocketID          string
	SocketGeneration  uint64
	NetworkGeneration uint64
	Checked           time.Time
	RTT               time.Duration
	Status            string
	Error             string
}

type STUNSnapshot struct {
	Mode                 string
	ServiceStatus        string
	PolicyReason         string
	UnavailableReason    string
	Supported            bool
	KnownProviders       int
	PublicQUICCandidates int
	LocalSockets         []string
	Observations         []STUNObservation
	Requests             uint64
	Responses            uint64
	Probes               uint64
	Failures             uint64
	RateLimited          uint64
	UpdatedAt            time.Time
}

type stunProbe struct {
	peer              peer.ID
	candidate         string
	networkGeneration uint64
}

type stunProbeBackoff struct {
	attempts          uint8
	next              time.Time
	networkGeneration uint64
}

func (n *Node) currentSTUNMode() string {
	n.stunMu.RLock()
	defer n.stunMu.RUnlock()
	return n.stunMode
}

func (n *Node) storeSTUNMode(mode string) { n.stunMu.Lock(); n.stunMode = mode; n.stunMu.Unlock() }

func (n *Node) localSTUNCandidates(confirmedOnly bool) []string {
	allowed := make(map[string]bool)
	if confirmedOnly {
		for _, raw := range n.reachability.snapshot(time.Now()).PublicAddresses {
			allowed[raw] = true
		}
	}
	var candidates []string
	for _, raw := range n.host.Addrs() {
		address := raw
		if _, err := address.ValueForProtocol(multiaddr.P_QUIC_V1); err == nil {
			address = address.Decapsulate(multiaddr.StringCast("/quic-v1"))
		}
		if _, err := address.ValueForProtocol(multiaddr.P_P2P); err == nil {
			address = address.Decapsulate(multiaddr.StringCast("/p2p/" + n.PeerID()))
		}
		if _, err := address.ValueForProtocol(multiaddr.P_UDP); err != nil {
			continue
		}
		if confirmedOnly {
			confirmed := false
			for source := range allowed {
				ma, err := multiaddr.NewMultiaddr(source)
				if err != nil {
					continue
				}
				if _, err := ma.ValueForProtocol(multiaddr.P_QUIC_V1); err == nil {
					ma = ma.Decapsulate(multiaddr.StringCast("/quic-v1"))
				}
				if _, err := ma.ValueForProtocol(multiaddr.P_P2P); err == nil {
					ma = ma.Decapsulate(multiaddr.StringCast("/p2p/" + n.PeerID()))
				}
				if ma.String() == address.String() {
					confirmed = true
					break
				}
			}
			if !confirmed {
				continue
			}
		}
		if !publicUDPAddress(address) {
			continue
		}
		candidates = append(candidates, address.String())
	}
	slices.Sort(candidates)
	candidates = slices.Compact(candidates)
	return candidates[:min(len(candidates), 8)]
}

func publicUDPAddress(address multiaddr.Multiaddr) bool {
	if address == nil {
		return false
	}
	// STUN advertisements name the shared UDP socket, not a transport layered
	// over another UDP listener (for example WebRTC Direct with a certificate).
	// Keep sender collection consistent with Control's bare IP/UDP validation.
	protocols := address.Protocols()
	if len(protocols) != 2 || (protocols[0].Code != multiaddr.P_IP4 && protocols[0].Code != multiaddr.P_IP6) || protocols[1].Code != multiaddr.P_UDP {
		return false
	}
	if _, err := address.ValueForProtocol(multiaddr.P_UDP); err != nil {
		return false
	}
	for _, protocol := range []int{multiaddr.P_IP4, multiaddr.P_IP6} {
		if value, err := address.ValueForProtocol(protocol); err == nil {
			ip, err := netip.ParseAddr(value)
			return err == nil && ip.IsGlobalUnicast() && !ip.IsPrivate() && !ip.IsLoopback() && !ip.IsLinkLocalUnicast() && !ip.IsUnspecified() && netpolicy.IsPublicMultiaddr(address)
		}
	}
	return false
}

func (n *Node) refreshSTUNPolicy() {
	if n.stun == nil {
		return
	}
	mode := n.currentSTUNMode()
	serve := mode == "enabled"
	if mode == "auto" && autoSTUNEligible(n.localSTUNCandidates(true)) {
		serve = true
	}
	serviceMode := stunservice.ModeDisabled
	if serve {
		serviceMode = stunservice.ModeEnabled
		if mode == "auto" {
			serviceMode = stunservice.ModeAuto
		}
	}
	_ = n.stun.SetMode(serviceMode)
	n.publishSTUNState()
}

func autoSTUNEligible(confirmedPublicCandidates []string) bool {
	return len(confirmedPublicCandidates) > 0
}

func (n *Node) publishSTUNState() {
	if n.control == nil {
		return
	}
	mode := n.currentSTUNMode()
	supported := n.stun != nil
	if !supported {
		return
	}
	ready := supported && n.stun.Mode() != stunservice.ModeDisabled
	candidates := []string(nil)
	if supported && mode != "disabled" {
		confirmedOnly := mode == "auto"
		candidates = n.localSTUNCandidates(confirmedOnly)
	}
	revision, changed := n.control.SetSTUNState(control.STUNState{Supported: supported, ServiceReady: ready, Candidates: candidates})
	if !changed {
		return
	}
	n.emit(Event{Kind: "stun-state-changed", PeerID: n.host.ID(), Revision: revision, Connections: n.ConnectionCount()})
	for _, id := range n.host.Network().Peers() {
		n.queueSync(id, true)
	}
}

func (n *Node) observeSTUNProvider(id peer.ID, state control.State) {
	if state.STUN == nil || !state.STUN.Supported || !state.STUN.ServiceReady {
		return
	}
	for _, candidate := range state.STUN.Candidates {
		if !candidateMatchesState(candidate, state) {
			continue
		}
		key := id.String() + "\x00" + candidate
		networkGeneration := uint64(0)
		if n.networkMonitor != nil {
			networkGeneration = n.networkMonitor.Snapshot().Generation
		}
		n.stunMu.Lock()
		backoff := n.stunBackoffs[key]
		if backoff.networkGeneration != networkGeneration {
			backoff = stunProbeBackoff{networkGeneration: networkGeneration}
		}
		if backoff.next.After(time.Now()) {
			n.stunMu.Unlock()
			continue
		}
		backoff.attempts = min(backoff.attempts+1, uint8(8))
		backoff.next = time.Now().Add(stunProbeDelay(backoff.attempts))
		n.stunBackoffs[key] = backoff
		if len(n.stunBackoffs) > 256 {
			var oldest string
			var earliest time.Time
			for oldKey, state := range n.stunBackoffs {
				if oldest == "" || state.next.Before(earliest) {
					oldest, earliest = oldKey, state.next
				}
			}
			delete(n.stunBackoffs, oldest)
		}
		n.stunMu.Unlock()
		select {
		case n.stunProbeQueue <- stunProbe{peer: id, candidate: candidate, networkGeneration: networkGeneration}:
		default:
			return
		}
	}
}

func candidateMatchesState(candidate string, state control.State) bool {
	address, err := multiaddr.NewMultiaddr(candidate)
	if err != nil || !publicUDPAddress(address) {
		return false
	}
	check := func(raw string) bool {
		declared, err := multiaddr.NewMultiaddr(raw)
		if err != nil {
			return false
		}
		if _, err := declared.ValueForProtocol(multiaddr.P_QUIC_V1); err == nil {
			declared = declared.Decapsulate(multiaddr.StringCast("/quic-v1"))
		}
		if _, err := declared.ValueForProtocol(multiaddr.P_P2P); err == nil {
			declared = declared.Decapsulate(multiaddr.StringCast("/p2p/" + state.PeerID))
		}
		return declared.String() == address.String()
	}
	for _, raw := range state.ListenAddresses {
		if check(raw) {
			return true
		}
	}
	if state.Reachability != nil {
		for _, raw := range state.Reachability.PublicAddresses {
			if check(raw) {
				return true
			}
		}
	}
	return false
}

// ProbeSTUNPeer performs one explicit diagnostic Binding probe against a
// connected peer's authenticated ControlState UDP/QUIC listen addresses.
func (n *Node) ProbeSTUNPeer(ctx context.Context, id peer.ID) (STUNObservation, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if !n.stunDiagnostic {
		return STUNObservation{}, fmt.Errorf("STUN diagnostics are disabled; restart with -stun-diagnostic")
	}
	if n.stun == nil {
		return STUNObservation{}, fmt.Errorf("STUN probe unavailable: %s", n.stunUnavailable)
	}
	if id == "" || id == n.host.ID() {
		return STUNObservation{}, fmt.Errorf("select another participant Peer ID")
	}
	if len(n.host.Network().ConnsToPeer(id)) == 0 {
		return STUNObservation{}, fmt.Errorf("STUN diagnostics require an active authenticated connection to %s", id)
	}
	state, ok := n.control.RemoteState(id)
	if !ok || state.PeerID != id.String() {
		return STUNObservation{}, fmt.Errorf("no authenticated ControlState is available for %s", id)
	}
	networkGeneration := uint64(0)
	if n.networkMonitor != nil {
		networkGeneration = n.networkMonitor.Snapshot().Generation
	}
	var lastErr error
	probes := 0
	for _, raw := range state.ListenAddresses {
		if probes >= 4 {
			break
		}
		address, err := multiaddr.NewMultiaddr(raw)
		if err != nil {
			continue
		}
		info, err := peer.AddrInfoFromP2pAddr(address)
		if err != nil || info.ID != id {
			continue
		}
		if _, err := address.ValueForProtocol(multiaddr.P_QUIC_V1); err != nil {
			continue
		}
		base := address.Decapsulate(multiaddr.StringCast("/quic-v1"))
		base = base.Decapsulate(multiaddr.StringCast("/p2p/" + id.String()))
		if _, err := base.ValueForProtocol(multiaddr.P_UDP); err != nil {
			continue
		}
		if _, err := base.ValueForProtocol(multiaddr.P_IP4); err != nil {
			if _, err := base.ValueForProtocol(multiaddr.P_IP6); err != nil {
				continue
			}
		}
		remote, err := manet.ToNetAddr(base)
		if err != nil {
			continue
		}
		target, ok := remote.(*net.UDPAddr)
		if !ok || target.Port < 1 || target.Port > 65535 || target.IP.IsUnspecified() || target.IP.IsMulticast() {
			continue
		}
		if !target.IP.IsLoopback() && !target.IP.IsPrivate() && !target.IP.IsLinkLocalUnicast() {
			continue
		}
		socket := n.stunSocketFor(target)
		if socket < 0 {
			lastErr = fmt.Errorf("no local QUIC UDP socket matches address family of %s", target)
			continue
		}
		probes++
		probeCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
		mapped, rtt, probeErr := n.stun.Probe(probeCtx, socket, target)
		cancel()
		if probeErr != nil {
			lastErr = fmt.Errorf("probe %s: %w", target, probeErr)
			continue
		}
		observation := STUNObservation{Provider: id.String(), ProbeTarget: target.String(), Endpoint: stunservice.EndpointString(mapped), SocketID: n.stunSocketID(socket), SocketGeneration: 1, NetworkGeneration: networkGeneration, Checked: time.Now(), RTT: rtt, Status: "diagnostic · observed, unverified"}
		if n.networkMonitor != nil && n.networkMonitor.Snapshot().Generation != networkGeneration {
			observation.Status = "stale · unverified"
		}
		key := id.String() + "\x00diagnostic\x00" + raw
		n.stunMu.Lock()
		n.stunObservations[key] = observation
		if len(n.stunObservations) > 256 {
			var oldestKey string
			var oldest time.Time
			for candidate, current := range n.stunObservations {
				if oldestKey == "" || current.Checked.Before(oldest) {
					oldestKey, oldest = candidate, current.Checked
				}
			}
			delete(n.stunObservations, oldestKey)
		}
		n.stunUpdated = observation.Checked
		n.stunMu.Unlock()
		if n.natProfiler != nil {
			n.natProfiler.recordMappingWithLocalPort("distributed-stun-diagnostic", observation.Endpoint, observation.ProbeTarget, "udp",
				observation.SocketID, observation.SocketGeneration, observation.NetworkGeneration, n.stunLocalPort(socket), observation.Checked)
		}
		n.emit(Event{Kind: "stun-diagnostic-probe-succeeded", PeerID: id, RTT: rtt, Connections: n.ConnectionCount()})
		return observation, nil
	}
	if probes == 0 && lastErr == nil {
		lastErr = fmt.Errorf("peer %s has no usable local UDP/QUIC listen address in authenticated ControlState", id)
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("no STUN response received from %s UDP/QUIC addresses", id)
	}
	n.emit(Event{Kind: "stun-diagnostic-probe-failed", PeerID: id, Err: lastErr, Connections: n.ConnectionCount()})
	return STUNObservation{}, lastErr
}

func (n *Node) runSTUNProbes() {
	defer n.workers.Done()
	for {
		select {
		case <-n.ctx.Done():
			return
		case probe := <-n.stunProbeQueue:
			if n.stun == nil {
				continue
			}
			address, err := multiaddr.NewMultiaddr(probe.candidate)
			if err != nil || !publicUDPAddress(address) {
				continue
			}
			if probe.networkGeneration == 0 && n.networkMonitor != nil {
				probe.networkGeneration = n.networkMonitor.Snapshot().Generation
			}
			if n.networkMonitor != nil && probe.networkGeneration != n.networkMonitor.Snapshot().Generation {
				continue
			}
			ip, errIP := address.ValueForProtocol(multiaddr.P_IP4)
			if errIP != nil {
				ip, errIP = address.ValueForProtocol(multiaddr.P_IP6)
			}
			port, errPort := address.ValueForProtocol(multiaddr.P_UDP)
			if errIP != nil || errPort != nil {
				continue
			}
			portNumber, err := net.LookupPort("udp", port)
			if err != nil {
				continue
			}
			remote := &net.UDPAddr{IP: net.ParseIP(ip), Port: portNumber}
			local := n.stunSocketFor(remote)
			if local < 0 {
				continue
			}
			ctx, cancel := context.WithTimeout(n.ctx, 4*time.Second)
			mapped, rtt, err := n.stun.Probe(ctx, local, remote)
			cancel()
			observation := STUNObservation{Provider: probe.peer.String(), ProbeTarget: probe.candidate, Endpoint: probe.candidate, SocketID: n.stunSocketID(local), SocketGeneration: 1, NetworkGeneration: probe.networkGeneration, Checked: time.Now(), RTT: rtt, Status: "observed · unverified"}
			kind := "stun-probe-succeeded"
			if err != nil {
				observation.Status = "failed"
				observation.Error = err.Error()
				kind = "stun-probe-failed"
			} else {
				observation.Endpoint = mapped.String()
				if n.natProfiler != nil {
					n.natProfiler.recordMappingWithLocalPort("distributed-stun", observation.Endpoint, observation.ProbeTarget, "udp",
						observation.SocketID, observation.SocketGeneration, observation.NetworkGeneration, n.stunLocalPort(local), observation.Checked)
				}
			}
			if n.networkMonitor != nil && n.networkMonitor.Snapshot().Generation != probe.networkGeneration {
				observation.Status = "stale · unverified"
			}
			n.stunMu.Lock()
			key := probe.peer.String() + "\x00" + probe.candidate
			n.stunObservations[key] = observation
			n.stunUpdated = observation.Checked
			backoff := n.stunBackoffs[key]
			if err == nil {
				backoff.attempts = 0
				backoff.next = time.Now().Add(10 * time.Minute)
				backoff.networkGeneration = probe.networkGeneration
				n.stunBackoffs[key] = backoff
			}
			n.stunMu.Unlock()
			n.emit(Event{Kind: kind, PeerID: probe.peer, RTT: rtt, Err: err, Connections: n.ConnectionCount()})
			n.refreshCoordinationCandidates()
			n.wakeRecovery()
		}
	}
}

func (n *Node) stunLocalPort(socket int) uint16 {
	if n == nil || n.stun == nil {
		return 0
	}
	address, err := n.stun.LocalAddr(socket)
	if err != nil {
		return 0
	}
	udp, ok := address.(*net.UDPAddr)
	if !ok || udp.Port < 1 || udp.Port > 65535 {
		return 0
	}
	return uint16(udp.Port)
}

func (n *Node) stunSocketID(index int) string {
	if index < 0 || index >= len(n.stunLocalSockets) {
		return ""
	}
	return fmt.Sprintf("shared-udp-%d-%s", index, n.stunLocalSockets[index])
}

func stunProbeDelay(attempt uint8) time.Duration {
	shift := min(attempt-1, uint8(7))
	delay := 15 * time.Second * time.Duration(1<<shift)
	if delay > 30*time.Minute {
		delay = 30 * time.Minute
	}
	return delay + time.Duration(rand.Int63n(int64(delay/4)+1))
}

func (n *Node) stunSocketFor(remote *net.UDPAddr) int {
	if n.stun == nil {
		return -1
	}
	// QUIC shared packet sockets preserve their local family; snapshots record these in the same order.
	for i, raw := range n.stunSocketAddresses() {
		isV4 := strings.HasPrefix(raw, "/ip4/")
		if isV4 == (remote.IP.To4() != nil) {
			return i
		}
	}
	return -1
}

func (n *Node) stunSocketAddresses() []string {
	// Filled by the node snapshot from the actual shared sockets.
	n.stunMu.RLock()
	defer n.stunMu.RUnlock()
	return slices.Clone(n.stunLocalSockets)
}

func (n *Node) stunSnapshot() STUNSnapshot {
	policyMode := n.currentSTUNMode()
	currentNetworkGeneration := uint64(0)
	if n.networkMonitor != nil {
		currentNetworkGeneration = n.networkMonitor.Snapshot().Generation
	}
	result := STUNSnapshot{Mode: policyMode, ServiceStatus: "unavailable", Supported: n.stun != nil}
	result.UnavailableReason = n.stunUnavailable
	result.PublicQUICCandidates = len(n.localSTUNCandidates(true))
	if n.stun != nil {
		serviceMode := n.stun.Mode()
		switch {
		case serviceMode == stunservice.ModeDisabled && policyMode == "auto":
			result.ServiceStatus = "standby · waiting for reachability and provider"
			if result.PublicQUICCandidates == 0 {
				result.PolicyReason = "waiting for per-address AutoNAT confirmation of a public UDP/QUIC endpoint"
			}
		case serviceMode == stunservice.ModeDisabled:
			result.ServiceStatus = "disabled"
		case policyMode == "enabled":
			result.ServiceStatus = "active · unverified"
		default:
			result.ServiceStatus = "active"
		}
		c := n.stun.Counters()
		result.Requests = c.Requests
		result.Responses = c.Responses
		result.Probes = c.Probes
		result.Failures = c.Failures
		result.RateLimited = c.Limited
	}
	for _, id := range n.host.Network().Peers() {
		if state, ok := n.control.RemoteState(id); ok && state.STUN != nil && state.STUN.Supported && state.STUN.ServiceReady && len(state.STUN.Candidates) > 0 {
			result.KnownProviders++
		}
	}
	n.stunMu.RLock()
	result.LocalSockets = slices.Clone(n.stunLocalSockets)
	result.UpdatedAt = n.stunUpdated
	for _, observation := range n.stunObservations {
		if time.Since(observation.Checked) <= stunObservationTTL {
			result.Observations = append(result.Observations, withCurrentNetworkGeneration(observation, currentNetworkGeneration))
		}
	}
	n.stunMu.RUnlock()
	slices.SortFunc(result.Observations, func(a, b STUNObservation) int { return a.Checked.Compare(b.Checked) })
	return result
}

func withCurrentNetworkGeneration(observation STUNObservation, generation uint64) STUNObservation {
	if observation.NetworkGeneration != generation {
		observation.Status = "stale · unverified"
	}
	return observation
}

func stunSocketLabel(addr net.Addr) string {
	if addr == nil {
		return ""
	}
	return fmt.Sprint(addr.String())
}
