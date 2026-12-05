// Package portmapping manages finite-lived mappings for active PRNL listeners.
package portmapping

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"net"
	"net/netip"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/libp2p/go-libp2p/core/network"
	basichost "github.com/libp2p/go-libp2p/p2p/host/basic"
	ma "github.com/multiformats/go-multiaddr"
	manet "github.com/multiformats/go-multiaddr/net"
	"github.com/pornaul/pornaul/internal/netpolicy"
)

const (
	// DefaultLease bounds how long a mapping can survive without renewal.
	DefaultLease = 2 * time.Hour
	maxMappings  = 8
)

var (
	ErrGatewayUnavailable = errors.New("no supported gateway found")
	ErrMappingRejected    = errors.New("gateway rejected the time-limited mapping")
	ErrInvalidLease       = errors.New("gateway returned an invalid or permanent lease")
	ErrPCPRetrySuppressed = errors.New("PCP retry suppressed by the gateway error lifetime")
)

type Protocol string

const (
	ProtocolNATPMP Protocol = "NAT-PMP"
	ProtocolUPnP   Protocol = "UPnP"
	ProtocolPCP    Protocol = "PCP"
)

// Listener identifies an active IPv4 TCP or UDP listener.
type Listener struct {
	Protocol              string
	InternalIP            netip.Addr
	InternalPort          uint16
	PreferredExternalPort uint16
}

func (l Listener) key() string {
	return l.Protocol + "/" + strconv.Itoa(int(l.InternalPort))
}

// Lease describes a time-limited mapping returned by a gateway.
type Lease struct {
	Protocol     Protocol
	Listener     Listener
	ExternalIP   netip.Addr
	ExternalPort uint16
	Lifetime     time.Duration
	CreatedAt    time.Time
	ExpiresAt    time.Time
	RenewAt      time.Time
	Generation   uint64
}

// Gateway exposes only finite-lived mappings. Implementations must verify
// ownership before removing a mapping.
type Gateway interface {
	Protocol() Protocol
	InternalAddress() netip.Addr
	Map(context.Context, Listener, time.Duration) (Lease, error)
	Remove(context.Context, Lease) error
}

type DiscoverFunc func(context.Context) (Gateway, error)

type listenNetwork interface {
	ListenAddresses() []ma.Multiaddr
	Notify(network.Notifiee)
	StopNotify(network.Notifiee)
}

// Manager implements libp2p's NATManager interface so mapped addresses are
// incorporated into the host's ordinary address lifecycle.
type Manager struct {
	network  listenNetwork
	discover DiscoverFunc
	ctx      context.Context
	cancel   context.CancelFunc
	wake     chan struct{}
	events   chan Event
	wg       sync.WaitGroup

	mu           sync.RWMutex
	gateway      Gateway
	generation   uint64
	leases       map[string]Lease
	mapRetries   map[string]retryState
	discovery    retryState
	snapshot     Snapshot
	lastEventKey string
	notifiee     *managerNotifiee
}

type retryState struct {
	attempt uint8
	next    time.Time
}

// Snapshot contains diagnostic state. Mapped endpoints remain unverified until
// separately confirmed by the existing libp2p reachability mechanisms.
type Snapshot struct {
	Mode           string
	GatewayStatus  string
	Protocol       string
	Capabilities   []ProtocolCapability `json:"protocol_capabilities,omitempty"`
	ActiveMappings int
	Mappings       []MappingSnapshot
	LastError      string
	LastChecked    time.Time
}

// ProtocolCapability reports whether a protocol was detected at the
// OS-selected default gateway. It is diagnostic only and does not prove that
// a mapping can be created or reached from the Internet.
type ProtocolCapability struct {
	Protocol string `json:"protocol"`
	Status   string `json:"status"`
	Reason   string `json:"reason,omitempty"`
}

type MappingSnapshot struct {
	Protocol    string
	Internal    string
	External    string
	Status      string
	ExpiresAt   time.Time
	LastRenewal time.Time
}

type Event struct {
	Kind     string
	Protocol string
	Internal string
	External string
	Reason   string
}

// New starts one bounded manager worker. Passing a nil network or discover
// function creates an inert manager, useful to callers that disable mapping.
func New(parent context.Context, n listenNetwork, discover DiscoverFunc) *Manager {
	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel := context.WithCancel(parent)
	m := &Manager{
		network:    n,
		discover:   discover,
		ctx:        ctx,
		cancel:     cancel,
		wake:       make(chan struct{}, 1),
		events:     make(chan Event, 32),
		leases:     make(map[string]Lease),
		mapRetries: make(map[string]retryState),
		snapshot:   Snapshot{Mode: "enabled", GatewayStatus: "discovering"},
	}
	if n != nil {
		m.notifiee = &managerNotifiee{manager: m}
		n.Notify(m.notifiee)
	}
	m.wg.Add(1)
	go m.run()
	m.signal()
	return m
}

var _ basichost.NATManager = (*Manager)(nil)

func (m *Manager) Events() <-chan Event { return m.events }

// Refresh discards old address hints after a network change. Their finite
// gateway leases are allowed to expire; stale addresses are never returned.
func (m *Manager) Refresh(generation uint64) {
	m.mu.Lock()
	if generation != m.generation {
		clear(m.leases)
		m.mapRetries = make(map[string]retryState)
		m.gateway = nil
		m.generation = generation
		m.discovery = retryState{}
		m.snapshot.GatewayStatus = "rechecking"
		m.snapshot.Protocol = ""
		m.snapshot.Capabilities = nil
		m.snapshot.Mappings = nil
		m.snapshot.ActiveMappings = 0
		m.snapshot.LastError = ""
	}
	m.mu.Unlock()
	m.signal()
}

func (m *Manager) Snapshot() Snapshot {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := m.snapshot
	out.Mappings = append([]MappingSnapshot(nil), m.snapshot.Mappings...)
	out.Capabilities = append([]ProtocolCapability(nil), m.snapshot.Capabilities...)
	return out
}

func (m *Manager) HasDiscoveredNAT() bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.gateway != nil
}

// GetMapping returns only a live finite lease with a globally routable IPv4
// endpoint. It preserves transport suffixes such as /quic-v1.
func (m *Manager) GetMapping(address ma.Multiaddr) ma.Multiaddr {
	if address == nil {
		return nil
	}
	base, rest := ma.SplitFirst(address)
	if base == nil || rest == nil || base.Protocol().Code != ma.P_IP4 {
		return nil
	}
	transport, suffix := ma.SplitFirst(rest)
	if transport == nil {
		return nil
	}
	protocol := ""
	switch transport.Protocol().Code {
	case ma.P_TCP:
		protocol = "tcp"
	case ma.P_UDP:
		protocol = "udp"
	default:
		return nil
	}
	port, err := strconv.ParseUint(transport.Value(), 10, 16)
	if err != nil || port == 0 {
		return nil
	}
	bindIP, err := netip.ParseAddr(base.Value())
	if err != nil {
		return nil
	}
	m.mu.RLock()
	lease, ok := m.leases[(Listener{Protocol: protocol, InternalPort: uint16(port)}).key()]
	generation := m.generation
	m.mu.RUnlock()
	if !ok || lease.Generation != generation || !time.Now().Before(lease.ExpiresAt) || !publicIPv4(lease.ExternalIP) || lease.ExternalPort == 0 {
		return nil
	}
	if !bindIP.IsUnspecified() && bindIP != lease.Listener.InternalIP {
		return nil
	}
	var mapped ma.Multiaddr
	if protocol == "tcp" {
		mapped, err = manet.FromNetAddr(&net.TCPAddr{IP: net.IP(lease.ExternalIP.AsSlice()), Port: int(lease.ExternalPort)})
	} else {
		mapped, err = manet.FromNetAddr(&net.UDPAddr{IP: net.IP(lease.ExternalIP.AsSlice()), Port: int(lease.ExternalPort)})
	}
	if err != nil {
		return nil
	}
	if suffix != nil {
		mapped = ma.Join(mapped, suffix)
	}
	return mapped
}

func (m *Manager) Close() error {
	m.cancel()
	m.wg.Wait()
	return nil
}

func (m *Manager) signal() {
	select {
	case m.wake <- struct{}{}:
	default:
	}
}

func (m *Manager) run() {
	defer m.wg.Done()
	defer close(m.events)
	defer func() {
		if m.network != nil {
			m.network.StopNotify(m.notifiee)
		}
		m.cleanup()
	}()
	for {
		m.reconcile()
		timer := time.NewTimer(m.nextDelay())
		select {
		case <-m.ctx.Done():
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
			return
		case <-m.wake:
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
		case <-timer.C:
		}
	}
}

func (m *Manager) reconcile() {
	if m.ctx.Err() != nil || m.network == nil || m.discover == nil {
		return
	}
	now := time.Now()
	if !hasPotentialListener(m.network.ListenAddresses()) {
		m.removeUnwanted(nil, now)
		m.setState("enabled · no eligible listeners", "", "")
		return
	}
	m.mu.RLock()
	gateway := m.gateway
	discoveryRetry := m.discovery
	generation := m.generation
	m.mu.RUnlock()
	if gateway == nil {
		if now.Before(discoveryRetry.next) {
			return
		}
		m.setState("discovering", "", "")
		ctx, cancel := context.WithTimeout(m.ctx, 6*time.Second)
		found, err := m.discover(ctx)
		cancel()
		if err != nil || found == nil || !usableInternalIP(found.InternalAddress()) {
			m.mu.Lock()
			m.discovery = nextRetry(m.discovery, time.Now())
			m.snapshot.Capabilities = gatewayCapabilities(err)
			m.mu.Unlock()
			m.setState("unavailable", "", safeReason(err))
			m.emitIfChanged(Event{Kind: "gateway-unavailable", Reason: safeReason(err)})
			return
		}
		gateway = found
		m.mu.Lock()
		m.gateway = gateway
		m.discovery = retryState{}
		m.snapshot.Capabilities = gatewayCapabilities(gateway)
		m.mu.Unlock()
		m.emitIfChanged(Event{Kind: "gateway-discovered", Protocol: string(gateway.Protocol())})
	}
	listeners := m.activeListeners(gateway.InternalAddress())
	if len(listeners) == 0 {
		m.removeUnwanted(nil, now)
		m.setState("unavailable", string(gateway.Protocol()), "no active IPv4 listener matches the selected gateway interface")
		return
	}
	wanted := make(map[string]struct{}, len(listeners))
	for _, listener := range listeners {
		wanted[listener.key()] = struct{}{}
	}
	m.mu.Lock()
	for key := range m.mapRetries {
		if _, keep := wanted[key]; !keep {
			delete(m.mapRetries, key)
		}
	}
	m.mu.Unlock()
	m.removeUnwanted(wanted, now)
	mappingFailed := false
	failureReason := ""
	for _, listener := range listeners {
		if m.ctx.Err() != nil {
			return
		}
		key := listener.key()
		m.mu.RLock()
		lease, exists := m.leases[key]
		retry := m.mapRetries[key]
		m.mu.RUnlock()
		if exists && lease.Generation == generation && now.Before(lease.RenewAt) && now.Before(lease.ExpiresAt) {
			continue
		}
		if exists && lease.Generation == generation {
			// Preserve the gateway-selected external port when renewing a live
			// mapping, as required by NAT-PMP and useful after gateway restarts.
			listener.PreferredExternalPort = lease.ExternalPort
		}
		if now.Before(retry.next) {
			continue
		}
		ctx, cancel := context.WithTimeout(m.ctx, 5*time.Second)
		mapped, err := gateway.Map(ctx, listener, DefaultLease)
		cancel()
		if err != nil {
			mappingFailed = true
			failureReason = safeReason(err)
			m.mu.Lock()
			m.mapRetries[key] = nextRetry(m.mapRetries[key], time.Now())
			m.mu.Unlock()
			m.setState("partial", string(gateway.Protocol()), safeReason(err))
			m.emitIfChanged(Event{Kind: "mapping-failed", Protocol: string(gateway.Protocol()), Internal: listener.String(), Reason: safeReason(err)})
			continue
		}
		if mapped.Lifetime <= 0 || mapped.Lifetime > DefaultLease || mapped.ExternalPort == 0 || !mapped.ExternalIP.Is4() {
			cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 3*time.Second)
			_ = gateway.Remove(cleanupCtx, mapped)
			cleanupCancel()
			mappingFailed = true
			failureReason = ErrInvalidLease.Error()
			m.mu.Lock()
			m.mapRetries[key] = nextRetry(m.mapRetries[key], time.Now())
			m.mu.Unlock()
			m.setState("partial", string(gateway.Protocol()), ErrInvalidLease.Error())
			m.emitIfChanged(Event{Kind: "mapping-failed", Protocol: string(gateway.Protocol()), Internal: listener.String(), Reason: ErrInvalidLease.Error()})
			continue
		}
		mapped.Listener = listener
		mapped.Generation = generation
		mapped.CreatedAt = now
		mapped.ExpiresAt = now.Add(mapped.Lifetime)
		mapped.RenewAt = now.Add(renewalDelay(mapped.Lifetime))
		m.mu.Lock()
		if generation != m.generation {
			m.mu.Unlock()
			cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 3*time.Second)
			_ = gateway.Remove(cleanupCtx, mapped)
			cleanupCancel()
			m.signal()
			continue
		}
		m.leases[key] = mapped
		delete(m.mapRetries, key)
		m.mu.Unlock()
		m.emitIfChanged(Event{Kind: "mapping-active", Protocol: string(mapped.Protocol), Internal: listener.String(), External: mapped.ExternalIP.String() + ":" + strconv.Itoa(int(mapped.ExternalPort))})
	}
	m.mu.RLock()
	for key, retry := range m.mapRetries {
		if _, active := wanted[key]; active && !retry.next.IsZero() {
			mappingFailed = true
			failureReason = m.snapshot.LastError
			break
		}
	}
	m.mu.RUnlock()
	if mappingFailed && failureReason == "" {
		failureReason = "mapping retry scheduled"
	}
	status := "active"
	if mappingFailed {
		status = "partial"
	}
	m.refreshSnapshot(status, string(gateway.Protocol()), failureReason)
}

func hasPotentialListener(addresses []ma.Multiaddr) bool {
	for _, address := range addresses {
		ipRaw, err := address.ValueForProtocol(ma.P_IP4)
		if err != nil {
			continue
		}
		ip, err := netip.ParseAddr(ipRaw)
		if err != nil || !ip.Is4() || ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsMulticast() || !ip.IsUnspecified() && !ip.IsPrivate() {
			continue
		}
		portRaw, err := address.ValueForProtocol(ma.P_TCP)
		if err != nil {
			portRaw, err = address.ValueForProtocol(ma.P_UDP)
		}
		if err != nil {
			continue
		}
		port, err := strconv.ParseUint(portRaw, 10, 16)
		if err == nil && port > 0 {
			return true
		}
	}
	return false
}

func (m *Manager) activeListeners(gatewayIP netip.Addr) []Listener {
	byKey := make(map[string]Listener)
	ambiguous := make(map[string]struct{})
	for _, address := range m.network.ListenAddresses() {
		ipRaw, err := address.ValueForProtocol(ma.P_IP4)
		if err != nil {
			continue
		}
		ip, err := netip.ParseAddr(ipRaw)
		if err != nil || !ip.Is4() || ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsMulticast() || !ip.IsUnspecified() && !ip.IsPrivate() {
			continue
		}
		protocol := ""
		portRaw := ""
		if port, err := address.ValueForProtocol(ma.P_TCP); err == nil {
			protocol, portRaw = "tcp", port
		} else if port, err := address.ValueForProtocol(ma.P_UDP); err == nil {
			protocol, portRaw = "udp", port
		} else {
			continue
		}
		port, err := strconv.ParseUint(portRaw, 10, 16)
		if err != nil || port == 0 {
			continue
		}
		internalIP := ip
		if internalIP.IsUnspecified() {
			internalIP = gatewayIP
		} else if gatewayIP.IsValid() && internalIP != gatewayIP {
			continue
		}
		if !usableInternalIP(internalIP) {
			continue
		}
		listener := Listener{Protocol: protocol, InternalIP: internalIP, InternalPort: uint16(port)}
		key := listener.key()
		if existing, exists := byKey[key]; exists && existing.InternalIP != listener.InternalIP {
			ambiguous[key] = struct{}{}
			continue
		}
		byKey[key] = listener
	}
	for key := range ambiguous {
		delete(byKey, key)
	}
	result := make([]Listener, 0, min(len(byKey), maxMappings))
	for _, listener := range byKey {
		result = append(result, listener)
	}
	sortListeners(result)
	if len(result) > maxMappings {
		result = result[:maxMappings]
	}
	return result
}

func (m *Manager) removeUnwanted(wanted map[string]struct{}, now time.Time) {
	m.mu.RLock()
	gateway := m.gateway
	generation := m.generation
	var stale []Lease
	for key, lease := range m.leases {
		_, keep := wanted[key]
		if !keep || lease.Generation != generation || !now.Before(lease.ExpiresAt) {
			stale = append(stale, lease)
		}
	}
	m.mu.RUnlock()
	for _, lease := range stale {
		if gateway != nil && lease.Generation == generation && now.Before(lease.ExpiresAt) {
			ctx, cancel := context.WithTimeout(m.ctx, 3*time.Second)
			_ = gateway.Remove(ctx, lease)
			cancel()
		}
		m.mu.Lock()
		delete(m.leases, lease.Listener.key())
		m.mu.Unlock()
		m.emitIfChanged(Event{Kind: "mapping-removed", Protocol: string(lease.Protocol), Internal: lease.Listener.String()})
	}
}

func (m *Manager) cleanup() {
	m.mu.RLock()
	gateway := m.gateway
	leases := make([]Lease, 0, len(m.leases))
	for _, lease := range m.leases {
		if time.Now().Before(lease.ExpiresAt) {
			leases = append(leases, lease)
		}
	}
	m.mu.RUnlock()
	if gateway == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for _, lease := range leases {
		if ctx.Err() != nil {
			return
		}
		_ = gateway.Remove(ctx, lease)
	}
}

func (m *Manager) nextDelay() time.Duration {
	var next time.Time
	m.mu.RLock()
	if m.gateway == nil && !m.discovery.next.IsZero() {
		next = m.discovery.next
	}
	for _, retry := range m.mapRetries {
		if !retry.next.IsZero() && (next.IsZero() || retry.next.Before(next)) {
			next = retry.next
		}
	}
	for _, lease := range m.leases {
		if lease.Generation != m.generation {
			continue
		}
		if next.IsZero() || lease.RenewAt.Before(next) {
			next = lease.RenewAt
		}
		if lease.ExpiresAt.Before(next) {
			next = lease.ExpiresAt
		}
	}
	m.mu.RUnlock()
	if next.IsZero() {
		return 24 * time.Hour
	}
	if delay := time.Until(next); delay > 0 {
		return delay
	}
	return time.Millisecond
}

func (m *Manager) setState(status, protocol, reason string) {
	m.refreshSnapshot(status, protocol, reason)
}

func (m *Manager) refreshSnapshot(status, protocol, reason string) {
	now := time.Now()
	m.mu.RLock()
	gateway := m.gateway
	m.mu.RUnlock()
	capabilities := gatewayCapabilities(gateway)
	m.mu.Lock()
	m.snapshot.Mode = "enabled"
	m.snapshot.GatewayStatus = status
	m.snapshot.Protocol = protocol
	m.snapshot.LastError = reason
	m.snapshot.LastChecked = now
	if capabilities != nil {
		m.snapshot.Capabilities = capabilities
	}
	m.snapshot.Mappings = m.snapshot.Mappings[:0]
	for _, lease := range m.leases {
		if lease.Generation != m.generation || !now.Before(lease.ExpiresAt) {
			continue
		}
		m.snapshot.Mappings = append(m.snapshot.Mappings, MappingSnapshot{
			Protocol:    string(lease.Protocol),
			Internal:    lease.Listener.String(),
			External:    net.JoinHostPort(lease.ExternalIP.String(), strconv.Itoa(int(lease.ExternalPort))),
			Status:      "mapped · unverified",
			ExpiresAt:   lease.ExpiresAt,
			LastRenewal: lease.CreatedAt,
		})
	}
	activeProtocols := make(map[string]struct{})
	for _, mapping := range m.snapshot.Mappings {
		activeProtocols[mapping.Protocol] = struct{}{}
	}
	if len(activeProtocols) == 1 {
		for activeProtocol := range activeProtocols {
			m.snapshot.Protocol = activeProtocol
		}
	} else if len(activeProtocols) > 1 {
		m.snapshot.Protocol = "mixed"
	}
	sortMappingSnapshots(m.snapshot.Mappings)
	m.snapshot.ActiveMappings = len(m.snapshot.Mappings)
	m.mu.Unlock()
}

func (m *Manager) emitIfChanged(event Event) {
	key := fmt.Sprintf("%s\x00%s\x00%s\x00%s\x00%s", event.Kind, event.Protocol, event.Internal, event.External, event.Reason)
	m.mu.Lock()
	if key == m.lastEventKey {
		m.mu.Unlock()
		return
	}
	m.lastEventKey = key
	m.mu.Unlock()
	select {
	case m.events <- event:
	default:
	}
}

func safeReason(err error) string {
	var pcpError *pcpResultError
	var discoveryError *gatewayDiscoveryError
	switch {
	case errors.As(err, &discoveryError):
		return discoveryError.Error()
	case err == nil || errors.Is(err, ErrGatewayUnavailable):
		return ErrGatewayUnavailable.Error()
	case errors.Is(err, ErrInvalidLease):
		return ErrInvalidLease.Error()
	case errors.Is(err, ErrMappingRejected):
		return ErrMappingRejected.Error()
	case errors.Is(err, ErrPCPRetrySuppressed):
		return ErrPCPRetrySuppressed.Error()
	case errors.Is(err, context.DeadlineExceeded):
		return "gateway request timed out"
	case errors.As(err, &pcpError):
		return pcpError.Error()
	default:
		return "gateway request failed"
	}
}

type capabilityReporter interface {
	ProtocolCapabilities() []ProtocolCapability
}

func gatewayCapabilities(value any) []ProtocolCapability {
	reporter, ok := value.(capabilityReporter)
	if !ok {
		return nil
	}
	return append([]ProtocolCapability(nil), reporter.ProtocolCapabilities()...)
}

func nextRetry(state retryState, now time.Time) retryState {
	state.attempt++
	delay := 15 * time.Second * time.Duration(1<<min(state.attempt-1, 5))
	if delay > 8*time.Minute {
		delay = 8 * time.Minute
	}
	state.next = now.Add(delay + time.Duration(rand.Int64N(int64(max(delay/4, time.Second)))))
	return state
}

func renewalDelay(lifetime time.Duration) time.Duration {
	base := lifetime / 2
	spread := lifetime / 8
	if spread <= 0 {
		return base
	}
	return base + time.Duration(rand.Int64N(int64(spread)))
}

func publicIPv4(ip netip.Addr) bool {
	if !ip.IsValid() || !ip.Is4() || ip.IsPrivate() || ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsMulticast() || ip.IsUnspecified() {
		return false
	}
	if netip.MustParsePrefix("100.64.0.0/10").Contains(ip) {
		return false
	}
	address, err := ma.NewMultiaddr("/ip4/" + ip.String() + "/tcp/1")
	return err == nil && netpolicy.IsPublicMultiaddr(address)
}

func usableInternalIP(ip netip.Addr) bool {
	return internalIPValidationReason(ip) == ""
}

func internalIPValidationReason(ip netip.Addr) string {
	if !ip.IsValid() {
		return "is invalid"
	}
	if !ip.Is4() {
		return "is not IPv4"
	}
	if !ip.IsPrivate() {
		return "is not private"
	}
	if ip.IsLoopback() {
		return "is loopback"
	}
	if ip.IsLinkLocalUnicast() {
		return "is link-local"
	}
	if ip.IsUnspecified() {
		return "is unspecified"
	}
	if ip.IsMulticast() {
		return "is multicast"
	}
	return ""
}

func sortListeners(listeners []Listener) {
	sort.Slice(listeners, func(i, j int) bool { return listeners[i].key() < listeners[j].key() })
}

func sortMappingSnapshots(mappings []MappingSnapshot) {
	sort.Slice(mappings, func(i, j int) bool {
		if mappings[i].Protocol != mappings[j].Protocol {
			return mappings[i].Protocol < mappings[j].Protocol
		}
		return mappings[i].Internal < mappings[j].Internal
	})
}

func (l Listener) String() string {
	return net.JoinHostPort(l.InternalIP.String(), strconv.Itoa(int(l.InternalPort))) + "/" + strings.ToUpper(l.Protocol)
}

type managerNotifiee struct {
	network.NotifyBundle
	manager *Manager
}

func (n *managerNotifiee) Listen(network.Network, ma.Multiaddr)      { n.manager.signal() }
func (n *managerNotifiee) ListenClose(network.Network, ma.Multiaddr) { n.manager.signal() }
