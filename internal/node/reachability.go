package node

import (
	"net/netip"
	"slices"
	"sort"
	"sync"
	"time"

	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/multiformats/go-multiaddr"
	"github.com/pornaul/pornaul/internal/netpolicy"
)

const reachabilityLifetime = 30 * time.Minute
const maxReachabilityAddresses = 50
const peerAssistedObservationLifetime = 30 * time.Second

// AddressReachability records a local check result, not a live connection.
type AddressReachability struct {
	Address     string
	Status      string
	Source      string
	LastChecked time.Time
	Current     bool
}

// ObservedExternalAddress is an unverified endpoint reported by a connected
// peer through Identify or an authenticated peer-assisted observation. It
// remains unverified and may only be used as a bounded coordination hint
// after transport, socket, and freshness checks.
type ObservedExternalAddress struct {
	Address             string
	SourcePeerID        string
	Provenance          string
	Destination         string
	ConnectionDirection string
	Scope               string
	Status              string
	LastObserved        time.Time
	ExpiresAt           time.Time
	Fresh               bool
	Transport           string
	SocketID            string
	SocketGeneration    uint64
	NetworkGeneration   uint64
}

// ReachabilitySnapshot is a copy of local observations at one point in time.
type ReachabilitySnapshot struct {
	NetworkGeneration uint64
	Global            string
	IPv4              string
	IPv6              string
	Source            string
	LastChecked       time.Time
	Current           bool
	Addresses         []AddressReachability
	PublicAddresses   []string
	Observed          []ObservedExternalAddress
}

type reachabilityCheck struct {
	status            string
	at                time.Time
	networkGeneration uint64
}

// reachabilityManager keeps v1 global and v2 address results independent.
type reachabilityManager struct {
	mu                sync.RWMutex
	global            reachabilityCheck
	confirmed         map[string]reachabilityCheck
	listening         []string
	observed          map[string]ObservedExternalAddress
	networkGeneration uint64
}

func newReachabilityManager() *reachabilityManager {
	return &reachabilityManager{confirmed: make(map[string]reachabilityCheck), observed: make(map[string]ObservedExternalAddress)}
}

func observedScope(address multiaddr.Multiaddr) string {
	if address == nil {
		return "invalid"
	}
	if _, err := address.ValueForProtocol(multiaddr.P_CIRCUIT); err == nil {
		return "relay path"
	}
	for _, protocol := range []int{multiaddr.P_IP4, multiaddr.P_IP6} {
		raw, err := address.ValueForProtocol(protocol)
		if err != nil {
			continue
		}
		ip, err := netip.ParseAddr(raw)
		if err != nil {
			return "invalid"
		}
		if ip.Is4In6() {
			return "IPv4-mapped"
		}
		switch {
		case ip.IsLoopback():
			return "loopback"
		case ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsUnspecified():
			return "private/local"
		case ip.IsGlobalUnicast() && !ip.IsMulticast() && netpolicy.IsPublicMultiaddr(address):
			return "global-looking"
		default:
			return "non-public"
		}
	}
	return "non-IP"
}

func (m *reachabilityManager) observe(address multiaddr.Multiaddr, source peer.ID, at time.Time) bool {
	return m.observeOnSocket(address, source, "", "", 0, at)
}

func (m *reachabilityManager) observeOnSocket(address multiaddr.Multiaddr, source peer.ID, transport, socketID string, generation uint64, at time.Time) bool {
	return m.observeOnSocketWithProvenance(address, source, transport, socketID, generation, "identify", at)
}

func (m *reachabilityManager) observePeerAssisted(address multiaddr.Multiaddr, source peer.ID, transport, socketID string, generation uint64, at time.Time) bool {
	return m.observeOnSocketWithProvenance(address, source, transport, socketID, generation, "peer-assisted", at)
}

func (m *reachabilityManager) observeOnSocketWithProvenance(address multiaddr.Multiaddr, source peer.ID, transport, socketID string, generation uint64, provenance string, at time.Time) bool {
	return m.observeOnSocketWithEvidence(address, source, transport, socketID, generation, provenance, "", "", at)
}

func (m *reachabilityManager) observeOnSocketWithEvidence(address multiaddr.Multiaddr, source peer.ID, transport, socketID string, generation uint64, provenance, destination, direction string, at time.Time) bool {
	if address == nil || source == "" {
		return false
	}
	raw := address.String()
	key := source.String() + "\x00" + raw
	m.mu.Lock()
	defer m.mu.Unlock()
	if existing, ok := m.observed[key]; ok {
		changed := existing.NetworkGeneration != m.networkGeneration || existing.Provenance != provenance || existing.Transport != transport || existing.SocketID != socketID || existing.SocketGeneration != generation || existing.Destination != destination || existing.ConnectionDirection != direction
		existing.LastObserved = at
		existing.Provenance = provenance
		existing.Destination = destination
		existing.ConnectionDirection = direction
		existing.Transport = transport
		existing.SocketID = socketID
		existing.SocketGeneration = generation
		existing.NetworkGeneration = m.networkGeneration
		m.observed[key] = existing
		return changed
	}
	if len(m.observed) >= maxReachabilityAddresses {
		var oldestKey string
		var oldest time.Time
		for candidate, item := range m.observed {
			if oldestKey == "" || item.LastObserved.Before(oldest) {
				oldestKey, oldest = candidate, item.LastObserved
			}
		}
		delete(m.observed, oldestKey)
	}
	m.observed[key] = ObservedExternalAddress{
		Address: raw, SourcePeerID: source.String(), Provenance: provenance, Destination: destination, ConnectionDirection: direction, Scope: observedScope(address),
		Status: "observed · unconfirmed", LastObserved: at, Transport: transport,
		SocketID: socketID, SocketGeneration: generation, NetworkGeneration: m.networkGeneration,
	}
	return true
}

func reachabilityName(value network.Reachability) string {
	switch value {
	case network.ReachabilityPublic:
		return "public"
	case network.ReachabilityPrivate:
		return "private"
	default:
		return "unknown"
	}
}

func (m *reachabilityManager) updateGlobal(value network.Reachability, at time.Time) bool {
	status := reachabilityName(value)
	m.mu.Lock()
	defer m.mu.Unlock()
	changed := m.global.status != status || m.global.networkGeneration != m.networkGeneration
	m.global = reachabilityCheck{status: status, at: at, networkGeneration: m.networkGeneration}
	return changed
}

// publicIPFamily ignores DNS and non-public IPs for per-family proof.
func publicIPFamily(address multiaddr.Multiaddr) int {
	if address == nil || !netpolicy.IsPublicMultiaddr(address) {
		return 0
	}
	if _, err := address.ValueForProtocol(multiaddr.P_CIRCUIT); err == nil {
		return 0
	}
	if raw, err := address.ValueForProtocol(multiaddr.P_IP4); err == nil {
		if ip, err := netip.ParseAddr(raw); err == nil && ip.Is4() && ip.IsGlobalUnicast() && !ip.IsPrivate() {
			return 4
		}
	}
	if raw, err := address.ValueForProtocol(multiaddr.P_IP6); err == nil {
		if ip, err := netip.ParseAddr(raw); err == nil && netpolicy.IsPublicIPv6(ip) {
			return 6
		}
	}
	return 0
}

func (m *reachabilityManager) updateConfirmed(reachable, unreachable, unknown []multiaddr.Multiaddr, at time.Time) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	next := make(map[string]reachabilityCheck)
	add := func(addresses []multiaddr.Multiaddr, status string) {
		for _, address := range addresses {
			if len(next) >= maxReachabilityAddresses || publicIPFamily(address) == 0 {
				continue
			}
			next[address.String()] = reachabilityCheck{status: status, at: at, networkGeneration: m.networkGeneration}
		}
	}
	add(unknown, "unknown")
	add(unreachable, "unreachable")
	add(reachable, "public")
	changed := len(m.confirmed) != len(next)
	for address, check := range next {
		if old, ok := m.confirmed[address]; !ok || old.status != check.status || old.networkGeneration != check.networkGeneration {
			changed = true
		}
	}
	m.confirmed = next
	return changed
}

// setNetworkGeneration makes previous reachability and Identify observations
// stale without deleting their local history.
func (m *reachabilityManager) setNetworkGeneration(generation uint64) {
	m.mu.Lock()
	m.networkGeneration = generation
	m.mu.Unlock()
}

func (m *reachabilityManager) hasEvidenceForCurrentNetwork() bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if !m.global.at.IsZero() && m.global.networkGeneration == m.networkGeneration {
		return true
	}
	for _, check := range m.confirmed {
		if !check.at.IsZero() && check.networkGeneration == m.networkGeneration {
			return true
		}
	}
	return false
}

func (m *reachabilityManager) setListening(addresses []multiaddr.Multiaddr) {
	listening := make([]string, 0, len(addresses))
	for _, address := range addresses {
		if address != nil && len(listening) < maxReachabilityAddresses {
			listening = append(listening, address.String())
		}
	}
	sort.Strings(listening)
	m.mu.Lock()
	m.listening = listening
	m.mu.Unlock()
}

func fresh(check reachabilityCheck, now time.Time, generation uint64) bool {
	return check.networkGeneration == generation && !check.at.IsZero() && !check.at.After(now.Add(time.Minute)) && now.Sub(check.at) <= reachabilityLifetime
}

func (m *reachabilityManager) snapshot(now time.Time, currentSocketGenerations ...map[string]uint64) ReachabilitySnapshot {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var activeSocketGenerations map[string]uint64
	if len(currentSocketGenerations) > 0 {
		activeSocketGenerations = currentSocketGenerations[0]
	}
	result := ReachabilitySnapshot{NetworkGeneration: m.networkGeneration, Global: "unknown", IPv4: "unknown", IPv6: "unknown", Source: "none"}
	if fresh(m.global, now, m.networkGeneration) {
		result.Global = m.global.status
		result.Source = "autonat-v1"
		result.LastChecked = m.global.at
		result.Current = true
	} else if !m.global.at.IsZero() {
		result.Source = "stale"
		result.LastChecked = m.global.at
	}
	var v4Public, v6Public, v4Unreachable, v6Unreachable, v4Unknown, v6Unknown bool
	for address, check := range m.confirmed {
		multiaddress, err := multiaddr.NewMultiaddr(address)
		if err != nil || !fresh(check, now, m.networkGeneration) {
			continue
		}
		switch publicIPFamily(multiaddress) {
		case 4:
			v4Public = v4Public || check.status == "public"
			v4Unreachable = v4Unreachable || check.status == "unreachable"
			v4Unknown = v4Unknown || check.status == "unknown"
		case 6:
			v6Public = v6Public || check.status == "public"
			v6Unreachable = v6Unreachable || check.status == "unreachable"
			v6Unknown = v6Unknown || check.status == "unknown"
		}
		if check.status == "public" {
			result.PublicAddresses = append(result.PublicAddresses, address)
		}
		if check.at.After(result.LastChecked) {
			result.LastChecked = check.at
		}
	}
	if v4Public {
		result.IPv4 = "public"
	} else if v4Unreachable && !v4Unknown {
		result.IPv4 = "unreachable"
	}
	if v6Public {
		result.IPv6 = "public"
	} else if v6Unreachable && !v6Unknown {
		result.IPv6 = "unreachable"
	}
	if v4Public || v6Public {
		result.Global = "public"
		result.Source = "autonat-v2"
		result.Current = true
	}
	if (v4Unreachable || v4Unknown || v6Unreachable || v6Unknown) && !fresh(m.global, now, m.networkGeneration) && result.Source != "autonat-v2" {
		result.Source = "autonat-v2"
		result.Current = true
	}
	for _, address := range m.listening {
		entry := AddressReachability{Address: address, Status: "unknown", Source: "none"}
		if check, ok := m.confirmed[address]; ok {
			entry.LastChecked = check.at
			if fresh(check, now, m.networkGeneration) {
				entry.Status = check.status
				entry.Source = "autonat-v2"
				entry.Current = true
			} else {
				entry.Source = "stale"
			}
		}
		result.Addresses = append(result.Addresses, entry)
	}
	for _, item := range m.observed {
		if now.Sub(item.LastObserved) > reachabilityLifetime || item.LastObserved.After(now.Add(time.Minute)) {
			continue
		}
		if item.Provenance == "peer-assisted" && now.Sub(item.LastObserved) > peerAssistedObservationLifetime {
			continue
		}
		lifetime := reachabilityLifetime
		if item.Provenance == "peer-assisted" {
			lifetime = peerAssistedObservationLifetime
		}
		item.ExpiresAt = item.LastObserved.Add(lifetime)
		socketCurrent := true
		if item.SocketID != "" && item.SocketGeneration != 0 && activeSocketGenerations != nil {
			currentGeneration, exists := activeSocketGenerations[item.SocketID]
			socketCurrent = exists && currentGeneration == item.SocketGeneration
		}
		item.Fresh = item.NetworkGeneration == m.networkGeneration && !item.LastObserved.After(now) && now.Sub(item.LastObserved) <= lifetime && socketCurrent
		if !item.Fresh {
			item.Status = "stale · unconfirmed"
		}
		result.Observed = append(result.Observed, item)
	}
	sort.Slice(result.Observed, func(i, j int) bool {
		if result.Observed[i].LastObserved.Equal(result.Observed[j].LastObserved) {
			if result.Observed[i].Address == result.Observed[j].Address {
				return result.Observed[i].SourcePeerID < result.Observed[j].SourcePeerID
			}
			return result.Observed[i].Address < result.Observed[j].Address
		}
		return result.Observed[i].LastObserved.After(result.Observed[j].LastObserved)
	})
	slices.Sort(result.PublicAddresses)
	return result
}
