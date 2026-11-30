package node

import (
	"context"
	"fmt"
	"net"
	"net/netip"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	networkChangePollInterval = 10 * time.Second
	networkChangeDebounce     = 2 * time.Second
	networkResumeThreshold    = 90 * time.Second
	networkMaxInterfaces      = 128
)

// NetworkStatus is a compact local view. Route selection is not proof of
// Internet access or inbound reachability.
type NetworkStatus struct {
	State                    string
	IPv4Route                string
	IPv6Route                string
	Generation               uint64
	LastChange               time.Time
	ChangeReason             string
	ChangeConfirmed          bool
	RecoveryNotified         time.Time
	ReachabilityReassessment string
	Monitoring               string
}

type networkInterfaceSnapshot struct {
	id        string
	up        bool
	addresses []string
}

type networkRouteSnapshot struct {
	family      string
	sourceIP    string
	interfaceID string
}

type localNetworkSnapshot struct {
	state      string
	interfaces []networkInterfaceSnapshot
	routes     []networkRouteSnapshot
	localIPs   []string
}

type networkSnapshotSource func(context.Context) (localNetworkSnapshot, error)

type networkChange struct {
	status  NetworkStatus
	initial bool
}

// networkChangeMonitor samples OS network metadata and coalesces transitions.
// It owns no goroutine; the existing reachability worker drives Poll.
type networkChangeMonitor struct {
	mu                sync.RWMutex
	source            networkSnapshotSource
	current           localNetworkSnapshot
	pending           localNetworkSnapshot
	pendingAt         time.Time
	pendingSamples    int
	pendingAfterPause bool
	lastPoll          time.Time
	status            NetworkStatus
	ready             bool
}

func newNetworkChangeMonitor(source networkSnapshotSource) *networkChangeMonitor {
	if source == nil {
		source = captureLocalNetworkSnapshot
	}
	return &networkChangeMonitor{
		source: source,
		status: NetworkStatus{
			State:                    "unknown",
			ReachabilityReassessment: "not requested",
			Monitoring:               "starting",
		},
	}
}

func (m *networkChangeMonitor) Snapshot() NetworkStatus {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.status
}

func (m *networkChangeMonitor) SetRecoveryNotified(at time.Time) {
	m.mu.Lock()
	m.status.RecoveryNotified = at
	m.mu.Unlock()
}

func (m *networkChangeMonitor) SetReachabilityReassessment(value string) {
	m.mu.Lock()
	m.status.ReachabilityReassessment = value
	m.mu.Unlock()
}

func (m *networkChangeMonitor) HasLocalAddress(address netip.Addr) bool {
	if !address.IsValid() {
		return false
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, raw := range m.current.localIPs {
		if current, err := netip.ParseAddr(raw); err == nil && current == address {
			return true
		}
	}
	return false
}

// LocalIPv6Prefixes returns only ULA prefixes observed on eligible local
// interfaces. They can scope same-LAN coordination hints without allowing
// arbitrary private IPv6 dial targets.
func (m *networkChangeMonitor) LocalIPv6Prefixes() []netip.Prefix {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var prefixes []netip.Prefix
	for _, iface := range m.current.interfaces {
		if !iface.up {
			continue
		}
		for _, raw := range iface.addresses {
			prefix, err := netip.ParsePrefix(raw)
			if err != nil {
				continue
			}
			ip := prefix.Addr()
			if !ip.Is6() || ip.Is4In6() || !ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsUnspecified() || ip.IsMulticast() {
				continue
			}
			prefixes = append(prefixes, prefix.Masked())
		}
	}
	sort.Slice(prefixes, func(i, j int) bool { return prefixes[i].String() < prefixes[j].String() })
	return slices.Compact(prefixes)
}

// Poll returns an initial baseline or one debounced change. A long process
// pause with an unchanged snapshot still triggers a conservative recheck.
func (m *networkChangeMonitor) Poll(ctx context.Context, now time.Time) (*networkChange, error) {
	snapshot, err := m.source(ctx)
	if err != nil {
		m.mu.Lock()
		m.status.Monitoring = "snapshot unavailable"
		m.mu.Unlock()
		return nil, err
	}
	now = now.Round(0)

	m.mu.Lock()
	defer m.mu.Unlock()
	m.status.Monitoring = "active"
	if !m.ready {
		m.current = snapshot
		m.ready = true
		m.lastPoll = now
		m.status.State = snapshot.state
		m.status.IPv4Route = routeFamilyStatus(snapshot.routes, "ipv4")
		m.status.IPv6Route = routeFamilyStatus(snapshot.routes, "ipv6")
		m.status.Generation = 1
		return &networkChange{status: m.status, initial: true}, nil
	}

	longPause := !m.lastPoll.IsZero() && now.Sub(m.lastPoll) >= networkResumeThreshold
	m.lastPoll = now
	if snapshot.equal(m.current) {
		m.pendingSamples = 0
		m.pending = localNetworkSnapshot{}
		m.pendingAt = time.Time{}
		m.pendingAfterPause = false
		if longPause {
			m.current = snapshot
			m.status.State = snapshot.state
			m.status.IPv4Route = routeFamilyStatus(snapshot.routes, "ipv4")
			m.status.IPv6Route = routeFamilyStatus(snapshot.routes, "ipv6")
			m.status.Generation++
			m.status.LastChange = now
			m.status.ChangeReason = "long-pause-recheck (possible suspend/resume or clock adjustment)"
			m.status.ChangeConfirmed = false
			m.status.ReachabilityReassessment = "pending fresh libp2p AutoNAT evidence"
			return &networkChange{status: m.status}, nil
		}
		return nil, nil
	}
	if m.pendingSamples == 0 || !snapshot.equal(m.pending) {
		afterPause := longPause || m.pendingAfterPause
		m.pending = snapshot
		m.pendingAt = now
		m.pendingSamples = 1
		m.pendingAfterPause = afterPause
		return nil, nil
	}
	m.pendingSamples++
	if m.pendingSamples < 2 || now.Sub(m.pendingAt) < networkChangeDebounce {
		return nil, nil
	}
	reason := classifyNetworkChange(m.current, snapshot)
	if longPause || m.pendingAfterPause {
		reason += " (after long pause)"
	}
	m.current = snapshot
	m.pending = localNetworkSnapshot{}
	m.pendingSamples = 0
	m.pendingAt = time.Time{}
	m.pendingAfterPause = false
	m.status.Generation++
	m.status.State = snapshot.state
	m.status.IPv4Route = routeFamilyStatus(snapshot.routes, "ipv4")
	m.status.IPv6Route = routeFamilyStatus(snapshot.routes, "ipv6")
	m.status.LastChange = now
	m.status.ChangeReason = reason
	m.status.ChangeConfirmed = true
	m.status.ReachabilityReassessment = "pending fresh libp2p AutoNAT evidence"
	return &networkChange{status: m.status}, nil
}

func routeFamilyStatus(routes []networkRouteSnapshot, family string) string {
	for _, route := range routes {
		if route.family == family {
			return "selected"
		}
	}
	return "not selected"
}

func captureLocalNetworkSnapshot(ctx context.Context) (localNetworkSnapshot, error) {
	interfaces, err := net.Interfaces()
	if err != nil {
		return localNetworkSnapshot{}, fmt.Errorf("enumerate local network interfaces: %w", err)
	}
	if len(interfaces) > networkMaxInterfaces {
		interfaces = interfaces[:networkMaxInterfaces]
	}
	snapshot := localNetworkSnapshot{}
	ipOwners := make(map[string]string)
	var hasUsableAddress bool
	for _, iface := range interfaces {
		if isVirtualNetworkInterface(iface.Name) {
			continue
		}
		entry := networkInterfaceSnapshot{id: fmt.Sprintf("%d:%s", iface.Index, iface.Name), up: iface.Flags&net.FlagUp != 0}
		if entry.up {
			addresses, err := iface.Addrs()
			if err == nil {
				for _, address := range addresses {
					prefix, err := netip.ParsePrefix(address.String())
					if err != nil {
						continue
					}
					ip := prefix.Addr().Unmap()
					if !usableLocalIP(ip) {
						continue
					}
					entry.addresses = append(entry.addresses, prefix.Masked().String())
					snapshot.localIPs = append(snapshot.localIPs, ip.String())
					ipOwners[ip.String()] = entry.id
					hasUsableAddress = true
				}
			}
		}
		sort.Strings(entry.addresses)
		snapshot.interfaces = append(snapshot.interfaces, entry)
	}
	sort.Slice(snapshot.interfaces, func(i, j int) bool { return snapshot.interfaces[i].id < snapshot.interfaces[j].id })

	// Connecting a UDP socket selects a local route in the OS; no datagram is
	// sent and no external HTTP, DNS, STUN, or reachability service is contacted.
	for _, probe := range []struct {
		network string
		family  string
		target  string
	}{{"udp4", "ipv4", "192.0.2.1:9"}, {"udp6", "ipv6", "[2001:db8::1]:9"}} {
		if err := ctx.Err(); err != nil {
			return localNetworkSnapshot{}, err
		}
		conn, err := (&net.Dialer{Timeout: 500 * time.Millisecond}).DialContext(ctx, probe.network, probe.target)
		if err != nil {
			continue
		}
		local, ok := conn.LocalAddr().(*net.UDPAddr)
		_ = conn.Close()
		if !ok || local.IP == nil {
			continue
		}
		ip, ok := netip.AddrFromSlice(local.IP)
		if !ok {
			continue
		}
		ip = ip.Unmap()
		if !usableLocalIP(ip) {
			continue
		}
		id := ipOwners[ip.String()]
		snapshot.routes = append(snapshot.routes, networkRouteSnapshot{family: probe.family, sourceIP: ip.String(), interfaceID: id})
		if id == "" {
			snapshot.localIPs = append(snapshot.localIPs, ip.String())
		}
	}
	sort.Slice(snapshot.routes, func(i, j int) bool { return snapshot.routes[i].family < snapshot.routes[j].family })
	sort.Strings(snapshot.localIPs)
	snapshot.localIPs = slices.Compact(snapshot.localIPs)
	switch {
	case len(snapshot.routes) > 0:
		snapshot.state = "route-selected"
	case hasUsableAddress:
		snapshot.state = "route-not-selected"
	default:
		snapshot.state = "no-usable-interface"
	}
	return snapshot, nil
}

func usableLocalIP(ip netip.Addr) bool {
	return ip.IsValid() && ip.IsGlobalUnicast() && !ip.IsLoopback() && !ip.IsLinkLocalUnicast() && !ip.IsMulticast() && !ip.IsUnspecified()
}

func isVirtualNetworkInterface(name string) bool {
	name = strings.ToLower(name)
	if isContainerInterface(name) {
		return true
	}
	for _, prefix := range []string{"lo", "tun", "tap", "wg", "utun", "ppp", "tailscale", "zt", "vbox", "vmnet"} {
		if strings.HasPrefix(name, prefix) {
			return true
		}
	}
	return false
}

func (s localNetworkSnapshot) equal(other localNetworkSnapshot) bool {
	if s.state != other.state || len(s.interfaces) != len(other.interfaces) || len(s.routes) != len(other.routes) || len(s.localIPs) != len(other.localIPs) {
		return false
	}
	for i := range s.interfaces {
		a, b := s.interfaces[i], other.interfaces[i]
		if a.id != b.id || a.up != b.up || len(a.addresses) != len(b.addresses) {
			return false
		}
		for j := range a.addresses {
			if a.addresses[j] != b.addresses[j] {
				return false
			}
		}
	}
	for i := range s.routes {
		if s.routes[i] != other.routes[i] {
			return false
		}
	}
	for i := range s.localIPs {
		if s.localIPs[i] != other.localIPs[i] {
			return false
		}
	}
	return true
}

func classifyNetworkChange(before, after localNetworkSnapshot) string {
	if before.state == "route-selected" && after.state != "route-selected" {
		return "local-route-lost"
	}
	if before.state != "route-selected" && after.state == "route-selected" {
		return "local-route-restored"
	}
	if !equalNetworkRoutes(before.routes, after.routes) {
		return "default-path-changed"
	}
	oldInterfaces := make(map[string]networkInterfaceSnapshot, len(before.interfaces))
	newInterfaces := make(map[string]networkInterfaceSnapshot, len(after.interfaces))
	for _, iface := range before.interfaces {
		oldInterfaces[iface.id] = iface
	}
	for _, iface := range after.interfaces {
		newInterfaces[iface.id] = iface
	}
	for id := range newInterfaces {
		if _, exists := oldInterfaces[id]; !exists {
			return "interface-added"
		}
	}
	for id := range oldInterfaces {
		if _, exists := newInterfaces[id]; !exists {
			return "interface-removed"
		}
	}
	for id, old := range oldInterfaces {
		current := newInterfaces[id]
		if old.up != current.up {
			return "interface-state-changed"
		}
		if !equalStrings(old.addresses, current.addresses) {
			return "interface-address-changed"
		}
	}
	return "local-network-state-changed"
}

func equalNetworkRoutes(a, b []networkRouteSnapshot) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
