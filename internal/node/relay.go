package node

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peer"
	rcmgr "github.com/libp2p/go-libp2p/p2p/host/resource-manager"
	pb "github.com/libp2p/go-libp2p/p2p/protocol/circuitv2/pb"
	"github.com/libp2p/go-libp2p/p2p/protocol/circuitv2/relay"
	"github.com/multiformats/go-multiaddr"
)

// RelayLimits are enforced by libp2p Circuit Relay v2 and a conservative
// global admission gate. libp2p also applies MaxCircuits per peer.
type RelayLimits struct {
	MaxReservations    int
	MaxCircuits        int
	MaxCircuitsPerPeer int
	ReservationTTL     time.Duration
	CircuitDuration    time.Duration
	CircuitBytes       int64
}

// displayError removes a malformed fmt artifact emitted by older libp2p
// error paths while preserving the actual transport or protocol cause.
func displayError(err error) error {
	if err == nil {
		return nil
	}
	message := strings.ReplaceAll(err.Error(), "%!s(<nil>)", "no additional detail")
	return errors.New(message)
}

func DefaultRelayLimits() RelayLimits {
	r := relay.DefaultResources()
	return RelayLimits{MaxReservations: r.MaxReservations, MaxCircuits: r.MaxCircuits, MaxCircuitsPerPeer: min(4, r.MaxCircuits), ReservationTTL: r.ReservationTTL, CircuitDuration: r.Limit.Duration, CircuitBytes: r.Limit.Data}
}

func (l RelayLimits) withDefaults() RelayLimits {
	if l.MaxCircuitsPerPeer == 0 {
		l.MaxCircuitsPerPeer = min(l.MaxCircuits, DefaultRelayLimits().MaxCircuitsPerPeer)
	}
	if l.ReservationTTL == 0 {
		l.ReservationTTL = relay.DefaultResources().ReservationTTL
	}
	return l
}

func (l RelayLimits) validate() error {
	if l.MaxReservations < 1 || l.MaxReservations > 4096 || l.MaxCircuits < 1 || l.MaxCircuits > 128 || l.MaxCircuitsPerPeer < 1 || l.MaxCircuitsPerPeer > l.MaxCircuits || l.ReservationTTL < time.Minute || l.ReservationTTL > 24*time.Hour || l.CircuitDuration < time.Second || l.CircuitDuration > time.Hour || l.CircuitBytes < 1024 || l.CircuitBytes > 1<<30 {
		return errors.New("relay limits are outside supported bounds")
	}
	return nil
}

func (l RelayLimits) resources() relay.Resources {
	r := relay.DefaultResources()
	r.MaxReservations = l.MaxReservations
	r.MaxCircuits = l.MaxCircuitsPerPeer
	r.ReservationTTL = l.ReservationTTL
	r.Limit.Duration = l.CircuitDuration
	r.Limit.Data = l.CircuitBytes
	return r
}

// RelaySnapshot separates an enabled service from proven reservations.
type RelaySnapshot struct {
	Mode                 string
	ServiceStatus        string
	CapacityStatus       string
	PolicyEligible       bool
	PolicyReason         string
	Reservations         int
	Circuits             int
	RejectedReservations uint64
	RejectedCircuits     uint64
	LastRejection        string
	Resources            RelayResourceSnapshot
	UsedRelays           []string
	Client               RelayClientSnapshot
	Limits               RelayLimits
	Diagnostic           bool
	ForcedAddress        string
	ForcedExpiry         time.Time
	ForcedError          string
}

// RelayClientSnapshot describes confirmed reservations this node holds on
// other Relay services. It is deliberately separate from Reservations, which
// counts reservations served by this node when it runs the Relay service.
type RelayClientSnapshot struct {
	Status               string
	Reason               string
	ActiveReservations   int
	EligibleReservations int
	CandidateAddresses   int
}

// RelayResourceSnapshot reports libp2p's system-wide resource accounting.
type RelayResourceSnapshot struct {
	Available       bool
	MemoryBytes     int64
	MemoryLimit     int64
	Connections     int
	ConnectionLimit int
	Streams         int
	StreamLimit     int
}

type relayCandidateSource struct {
	mu       sync.RWMutex
	registry *registry
	retries  map[peer.ID]retryState
	reporter func(string, peer.ID, string)
	reported map[string]time.Time
}

func (s *relayCandidateSource) setReporter(report func(string, peer.ID, string)) {
	s.mu.Lock()
	s.reporter = report
	s.reported = make(map[string]time.Time)
	s.mu.Unlock()
}

func (s *relayCandidateSource) report(kind string, id peer.ID, reason string) {
	s.mu.Lock()
	key := id.String() + kind + reason
	now := time.Now()
	last := s.reported[key]
	if s.reported != nil && now.Sub(last) < time.Minute {
		s.mu.Unlock()
		return
	}
	if len(s.reported) > 64 {
		clear(s.reported)
	}
	if s.reported != nil {
		s.reported[key] = now
	}
	callback := s.reporter
	s.mu.Unlock()
	if callback != nil {
		callback(kind, id, reason)
	}
}

func (s *relayCandidateSource) setRegistry(registry *registry) {
	s.mu.Lock()
	s.registry = registry
	if s.retries == nil {
		s.retries = make(map[peer.ID]retryState)
	}
	s.mu.Unlock()
}

func (s *relayCandidateSource) markReserved(id peer.ID) {
	s.mu.Lock()
	delete(s.retries, id)
	s.mu.Unlock()
}

// peers supplies directly authenticated relay-role peers to libp2p AutoRelay.
// AutoRelay itself checks protocol support, connects, reserves, refreshes, and backs off.
func (s *relayCandidateSource) peers(ctx context.Context, num int) <-chan peer.AddrInfo {
	if num < 0 {
		num = 0
	}
	result := make(chan peer.AddrInfo, min(num, 8))
	defer close(result)
	s.mu.RLock()
	registry := s.registry
	s.mu.RUnlock()
	if registry == nil {
		return result
	}
	now := time.Now()
	offered := 0
	for _, record := range registry.peerSnapshot() {
		if len(result) == cap(result) || ctx.Err() != nil {
			break
		}
		id, err := peer.Decode(record.PeerID)
		if err != nil {
			continue
		}
		if !slices.Contains(record.Roles, "relay") {
			continue
		}
		if record.Confidence != "direct" {
			s.report("relay-candidate-skipped", id, "relay role is not authenticated directly")
			continue
		}
		if now.Sub(record.LastSeen) > 10*time.Minute {
			s.report("relay-candidate-skipped", id, "authenticated relay state is stale")
			continue
		}
		s.mu.Lock()
		state := s.retries[id]
		if state.next.After(now) {
			s.mu.Unlock()
			s.report("relay-candidate-skipped", id, "candidate retry backoff is active")
			continue
		}
		s.mu.Unlock()
		var addrs []multiaddr.Multiaddr
		for _, address := range usableRecordAddresses(record, now) {
			if transportFor(address) != "libp2p-relay-v2" {
				addrs = append(addrs, address)
			}
		}
		if len(addrs) > 0 {
			result <- peer.AddrInfo{ID: id, Addrs: addrs}
			offered++
			s.report("relay-candidate-offered", id, "candidate sent to libp2p AutoRelay; protocol check and reservation are owned by libp2p")
			s.mu.Lock()
			state = s.retries[id]
			state.failures++
			state.next = now.Add(retryDelay(state.failures))
			s.retries[id] = state
			s.mu.Unlock()
		} else {
			s.report("relay-candidate-skipped", id, "no usable direct relay address")
		}
	}
	if offered == 0 {
		s.report("relay-source-empty", "", "no eligible relay candidate offered; check role, authenticated state, usable direct address, and retry backoff")
	}
	return result
}

// relayServiceStats observes bounded libp2p service activity for snapshots and events.
type relayServiceStats struct {
	reservations         atomic.Int64
	circuits             atomic.Int64
	rejectedReservations atomic.Uint64
	rejectedCircuits     atomic.Uint64
	rejectionMu          sync.RWMutex
	lastRejection        string
	onEvent              func(string, error)
	admission            *relayAdmission
}

func (s *relayServiceStats) RelayStatus(bool) {}
func (s *relayServiceStats) ConnectionOpened() {
	s.admission.opened()
	s.circuits.Add(1)
}
func (s *relayServiceStats) ConnectionClosed(time.Duration) {
	s.admission.closed()
	s.circuits.Add(-1)
}
func (s *relayServiceStats) ConnectionRequestHandled(status pb.Status) {
	if status != pb.Status_OK {
		s.admission.requestFailed()
	}
	if status == pb.Status_RESOURCE_LIMIT_EXCEEDED {
		s.reject(false, "libp2p circuit resource limit reached")
	}
}
func (s *relayServiceStats) ReservationAllowed(renewal bool) {
	if !renewal {
		s.reservations.Add(1)
	}
}
func (s *relayServiceStats) ReservationClosed(count int) {
	if count <= 0 {
		return
	}
	s.reservations.Add(-int64(count))
	if s.onEvent != nil {
		s.onEvent("relay-reservation-ended", nil)
	}
}
func (s *relayServiceStats) ReservationRequestHandled(status pb.Status) {
	if status == pb.Status_OK && s.onEvent != nil {
		s.onEvent("relay-reservation-served", nil)
	}
	if status == pb.Status_RESERVATION_REFUSED || status == pb.Status_RESOURCE_LIMIT_EXCEEDED {
		s.reject(true, "libp2p reservation capacity or address limit reached")
	}
}
func (s *relayServiceStats) BytesTransferred(int) {}

func (s *relayServiceStats) reject(reservation bool, reason string) {
	if reservation {
		s.rejectedReservations.Add(1)
	} else {
		s.rejectedCircuits.Add(1)
	}
	s.rejectionMu.Lock()
	s.lastRejection = reason
	s.rejectionMu.Unlock()
	if s.onEvent != nil {
		s.onEvent("relay-resource-rejected", errors.New(reason))
	}
}

func (s *relayServiceStats) rejection() string {
	s.rejectionMu.RLock()
	defer s.rejectionMu.RUnlock()
	return s.lastRejection
}

// relayAdmission reserves bounded slots while a HOP request becomes an active
// circuit. Pending permits expire if a request exits before libp2p reports it.
type relayAdmission struct {
	mu       sync.Mutex
	limit    int
	active   int
	pending  []time.Time
	draining bool
	onReject func()
}

func (a *relayAdmission) AllowReserve(peer.ID, multiaddr.Multiaddr) bool {
	a.mu.Lock()
	allowed := !a.draining
	a.mu.Unlock()
	return allowed
}

func (a *relayAdmission) setDraining(value bool) {
	a.mu.Lock()
	a.draining = value
	a.mu.Unlock()
}

func (a *relayAdmission) isDraining() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.draining
}

func (a *relayAdmission) AllowConnect(peer.ID, multiaddr.Multiaddr, peer.ID) bool {
	a.mu.Lock()
	if a.draining {
		a.mu.Unlock()
		return false
	}
	now := time.Now()
	live := a.pending[:0]
	for _, expiry := range a.pending {
		if expiry.After(now) {
			live = append(live, expiry)
		}
	}
	a.pending = live
	if a.active+len(a.pending) >= a.limit {
		a.mu.Unlock()
		if a.onReject != nil {
			a.onReject()
		}
		return false
	}
	a.pending = append(a.pending, now.Add(30*time.Second))
	a.mu.Unlock()
	return true
}

// requestFailed releases a provisional ACL slot when libp2p refuses a circuit
// after AllowConnect. The ACL and tracer APIs do not share a request token, so
// rejected requests must never be tracked as slots: doing so could consume a
// different concurrent request's completion and permanently leak capacity.
func (a *relayAdmission) requestFailed() {
	a.mu.Lock()
	defer a.mu.Unlock()
	if len(a.pending) > 0 {
		a.pending = a.pending[1:]
	}
}

func (a *relayAdmission) opened() {
	a.mu.Lock()
	if len(a.pending) > 0 {
		a.pending = a.pending[1:]
	}
	a.active++
	a.mu.Unlock()
}

func (a *relayAdmission) closed() {
	a.mu.Lock()
	if a.active > 0 {
		a.active--
	}
	a.mu.Unlock()
}

func (n *Node) relaySnapshot() RelaySnapshot {
	n.relayMu.RLock()
	service := n.relayService
	stats := n.relayStats
	used := slices.Clone(n.usedRelays)
	n.relayMu.RUnlock()
	status := "disabled"
	capacity := "service disabled"
	reservations, circuits := 0, 0
	if service != nil {
		status = "active · unverified"
		reservations = int(max(0, stats.reservations.Load()))
		circuits = int(max(0, stats.circuits.Load()))
		capacity = "global slots available; per-peer limits still apply"
		if reservations >= n.relayLimits.MaxReservations || circuits >= n.relayLimits.MaxCircuits {
			capacity = "global capacity reached"
		}
		if n.control.LocalState().RelayServiceReady {
			status = "active · reservation verified"
		}
	}
	forced, expiry, forcedError := "", time.Time{}, ""
	if n.forcedRelay != nil {
		forced, expiry, forcedError = n.forcedRelay.snapshot()
	}
	result := RelaySnapshot{Mode: n.RelayMode(), ServiceStatus: status, CapacityStatus: capacity, Reservations: reservations, Circuits: circuits, UsedRelays: used, Client: n.relayClientSnapshot(used), Limits: n.relayLimits, Diagnostic: n.relayDiagnostic, ForcedAddress: forced, ForcedExpiry: expiry, ForcedError: forcedError}
	if stats != nil {
		if service != nil && stats.admission.isDraining() {
			result.ServiceStatus = "draining · existing circuits retained"
			result.CapacityStatus = "not accepting new requests"
		}
		result.RejectedReservations = stats.rejectedReservations.Load()
		result.RejectedCircuits = stats.rejectedCircuits.Load()
		result.LastRejection = stats.rejection()
	}
	_ = n.host.Network().ResourceManager().ViewSystem(func(scope network.ResourceScope) error {
		limiter, ok := scope.(rcmgr.ResourceScopeLimiter)
		if !ok {
			return nil
		}
		stat := scope.Stat()
		limit := limiter.Limit()
		result.Resources = RelayResourceSnapshot{
			Available:   true,
			MemoryBytes: stat.Memory, MemoryLimit: limit.GetMemoryLimit(),
			Connections: stat.NumConnsInbound + stat.NumConnsOutbound, ConnectionLimit: limit.GetConnTotalLimit(),
			Streams: stat.NumStreamsInbound + stat.NumStreamsOutbound, StreamLimit: limit.GetStreamTotalLimit(),
		}
		return nil
	})
	return result
}

func (n *Node) usedRelaySnapshot() []string {
	if n == nil {
		return nil
	}
	n.relayMu.RLock()
	defer n.relayMu.RUnlock()
	return slices.Clone(n.usedRelays)
}

func relayClientStatus(eventStateVerified bool, reachability string, active, eligible int) (string, string) {
	if !eventStateVerified {
		return "unknown", "active AutoRelay reservation state is not verified yet"
	}
	if eligible > 0 {
		return "ready", "a confirmed client reservation has a current policy-eligible Invite address"
	}
	if reachability == "public" {
		return "not-required", "public reachability is confirmed; AutoRelay is not required for inbound attempts"
	}
	if active > 0 {
		return "unavailable", "active reservation has no current policy-eligible Invite address"
	}
	return "unavailable", "no active client reservation is confirmed"
}

func (n *Node) relayClientSnapshot(activeHelpers []string) RelayClientSnapshot {
	result := RelayClientSnapshot{Status: "unknown", ActiveReservations: len(activeHelpers)}
	if n == nil || n.host == nil || !n.relayEventsReady.Load() || !n.relayStateObserved.Load() {
		result.Reason = "active AutoRelay reservation state is not verified yet"
		return result
	}
	addresses, _, _, _ := n.currentRelayInviteAddresses()
	helperSet := make(map[string]struct{}, len(activeHelpers))
	eligible := make(map[string]struct{})
	for _, id := range activeHelpers {
		helperSet[id] = struct{}{}
	}
	for _, address := range addresses {
		id, err := address.ValueForProtocol(multiaddr.P_P2P)
		if err != nil {
			continue
		}
		if _, active := helperSet[id]; active {
			eligible[id] = struct{}{}
		}
	}
	result.CandidateAddresses = len(addresses)
	result.EligibleReservations = len(eligible)
	reachability := "unknown"
	if n.reachability != nil {
		reachability = n.reachability.snapshot(time.Now(), n.currentSocketGenerations()).Global
	}
	result.Status, result.Reason = relayClientStatus(true, reachability, result.ActiveReservations, result.EligibleReservations)
	return result
}

func (n *Node) startRelayService() error {
	stats := &relayServiceStats{}
	stats.admission = &relayAdmission{limit: n.relayLimits.MaxCircuits, onReject: func() {
		stats.reject(false, "global circuit admission limit reached")
	}}
	stats.onEvent = func(kind string, reason error) {
		if kind == "relay-reservation-served" || kind == "relay-reservation-ended" {
			if revision, changed := n.control.SetRelayReady(!stats.admission.isDraining() && stats.reservations.Load() > 0); changed {
				for _, id := range n.host.Network().Peers() {
					n.queueSync(id, true)
				}
				n.emit(Event{Kind: "relay-readiness-changed", PeerID: n.host.ID(), Revision: revision, Connections: n.ConnectionCount()})
			}
		}
		n.emit(Event{Kind: kind, PeerID: n.host.ID(), Err: reason, Connections: n.ConnectionCount()})
	}
	service, err := relay.New(n.host, relay.WithResources(n.relayLimits.resources()), relay.WithACL(stats.admission), relay.WithMetricsTracer(stats))
	if err != nil {
		return err
	}
	n.relayMu.Lock()
	n.relayService = service
	n.relayStats = stats
	n.relayMu.Unlock()
	return nil
}

func (n *Node) stopRelayService() error {
	n.relayMu.Lock()
	service := n.relayService
	n.relayService = nil
	n.relayMu.Unlock()
	if service != nil {
		return service.Close()
	}
	return nil
}
