package node

import (
	"net"
	"net/netip"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	connmgr "github.com/libp2p/go-libp2p/core/connmgr"
	libp2pcontrol "github.com/libp2p/go-libp2p/core/control"
	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/libp2p/go-libp2p/p2p/net/swarm"
	ma "github.com/multiformats/go-multiaddr"
	manet "github.com/multiformats/go-multiaddr/net"
	"github.com/pornaul/pornaul/internal/netpolicy"
)

const localInterfaceCacheTTL = 30 * time.Second

type interfacePrefix struct {
	prefix  netip.Prefix
	virtual bool
}

// recoveryAddressPolicy keeps libp2p's normal transport ranker and backoff,
// while applying narrowly scoped provenance checks to peerstore dial hints.
type recoveryAddressPolicy struct {
	mu          sync.RWMutex
	registry    *registry
	diagnostic  bool
	manualDials map[peer.ID]map[string]int

	interfacesMu sync.Mutex
	interfacesAt time.Time
	interfaces   []interfacePrefix
}

var _ connmgr.ConnectionGater = (*recoveryAddressPolicy)(nil)

func (p *recoveryAddressPolicy) setRegistry(r *registry) {
	p.mu.Lock()
	p.registry = r
	p.mu.Unlock()
}

func (p *recoveryAddressPolicy) InterceptPeerDial(peer.ID) bool { return true }

func (p *recoveryAddressPolicy) InterceptAddrDial(id peer.ID, address ma.Multiaddr) bool {
	// The automatic WSS SNI is a compact encoding of the authenticated server
	// identity. Check it against libp2p's expected dial Peer ID before the TLS
	// handshake so the outer TLS identity and inner libp2p identity cannot diverge.
	if !wssAddressMatchesExpectedPeer(address, id) {
		return false
	}
	p.mu.RLock()
	r := p.registry
	diagnostic := p.diagnostic
	manual := p.manualDials[id][canonicalDialAddress(address)] > 0
	p.mu.RUnlock()
	if manual {
		return true
	}
	if r == nil {
		return true
	}
	record, ok := r.peerRecord(id.String())
	if !ok {
		return true
	}
	return recoveryAddressAllowed(record, address, time.Now(), diagnostic, p.localPrefixes(time.Now()))
}

func (p *recoveryAddressPolicy) authorizeManualDial(id peer.ID, addresses []ma.Multiaddr) func() {
	keys := make([]string, 0, len(addresses))
	for _, address := range addresses {
		if address != nil {
			keys = append(keys, canonicalDialAddress(address))
		}
	}
	if len(keys) > recoveryMaxAddressesPerPeer {
		keys = keys[:recoveryMaxAddressesPerPeer]
	}
	p.mu.Lock()
	if p.manualDials == nil {
		p.manualDials = make(map[peer.ID]map[string]int)
	}
	if p.manualDials[id] == nil {
		p.manualDials[id] = make(map[string]int)
	}
	for _, key := range keys {
		p.manualDials[id][key]++
	}
	p.mu.Unlock()
	return func() {
		p.mu.Lock()
		for _, key := range keys {
			if count := p.manualDials[id][key]; count <= 1 {
				delete(p.manualDials[id], key)
			} else {
				p.manualDials[id][key] = count - 1
			}
		}
		if len(p.manualDials[id]) == 0 {
			delete(p.manualDials, id)
		}
		p.mu.Unlock()
	}
}

func canonicalDialAddress(address ma.Multiaddr) string {
	if base, _ := peer.SplitAddr(address); base != nil {
		address = base
	}
	return address.String()
}

func (*recoveryAddressPolicy) InterceptAccept(network.ConnMultiaddrs) bool { return true }
func (*recoveryAddressPolicy) InterceptSecured(network.Direction, peer.ID, network.ConnMultiaddrs) bool {
	return true
}
func (*recoveryAddressPolicy) InterceptUpgraded(network.Conn) (bool, libp2pcontrol.DisconnectReason) {
	return true, 0
}

func (p *recoveryAddressPolicy) localPrefixes(now time.Time) []interfacePrefix {
	p.interfacesMu.Lock()
	defer p.interfacesMu.Unlock()
	if !p.interfacesAt.IsZero() && now.Sub(p.interfacesAt) < localInterfaceCacheTTL {
		return slices.Clone(p.interfaces)
	}
	var result []interfacePrefix
	interfaces, err := net.Interfaces()
	if err == nil {
		for _, iface := range interfaces {
			addresses, err := iface.Addrs()
			if err != nil {
				continue
			}
			virtual := isContainerInterface(iface.Name)
			for _, address := range addresses {
				prefix, err := netip.ParsePrefix(address.String())
				if err != nil || !prefix.IsValid() {
					continue
				}
				result = append(result, interfacePrefix{prefix: prefix.Masked(), virtual: virtual})
			}
		}
	}
	p.interfacesAt = now
	p.interfaces = result
	return slices.Clone(result)
}

// invalidateInterfaceCache makes the next address-policy check use the OS's
// current interfaces after the network monitor advances its generation.
func (p *recoveryAddressPolicy) invalidateInterfaceCache() {
	if p == nil {
		return
	}
	p.interfacesMu.Lock()
	p.interfacesAt = time.Time{}
	p.interfaces = nil
	p.interfacesMu.Unlock()
}

func isContainerInterface(name string) bool {
	name = strings.ToLower(name)
	for _, prefix := range []string{"docker", "br-", "veth", "virbr", "podman", "cni", "flannel", "lxc", "containerd", "vboxnet", "vmnet", "vethernet"} {
		if strings.HasPrefix(name, prefix) {
			return true
		}
	}
	return false
}

func recoveryAddressAllowed(record PeerRecord, address ma.Multiaddr, now time.Time, diagnostic bool, prefixes []interfacePrefix) bool {
	if address == nil {
		return false
	}
	if transportFor(address) == "libp2p-relay-v2" {
		return true
	}
	explicit := record.Source == "manual" || record.Source == "configuration"
	successful := recentSuccessfulAddress(record, address, now)
	if _, err := address.ValueForProtocol(ma.P_IP4); err != nil {
		if _, err := address.ValueForProtocol(ma.P_IP6); err != nil {
			if explicit || successful {
				return true
			}
			if hasDNSComponent(address) {
				return false
			}
			// Preserve non-IP transports; this policy only scopes literal IP hints.
			return true
		}
	}
	ip, ok := multiaddrIP(address)
	if !ok || ip.IsUnspecified() || ip.IsMulticast() {
		return false
	}
	if explicit || successful {
		return true
	}
	if ip.IsLoopback() || ip.IsLinkLocalUnicast() {
		return diagnostic && isLocalhostAddress(ip)
	}
	if ip.IsPrivate() || isSharedAddress(ip) {
		if matchesVirtualPrefix(ip, prefixes) {
			// Avoid mistaking a local container subnet for the remote peer's LAN.
			return false
		}
		// A fresh Control State received directly from this authenticated peer
		// may supply a LAN candidate. DHT/gossip hints alone may not initiate
		// dials into a private network. This is eligibility, not reachability
		// evidence; the connection still needs libp2p identity authentication.
		if record.Confidence == "direct" && record.Source == record.PeerID &&
			now.Sub(record.LastSeen) >= 0 && now.Sub(record.LastSeen) <= coordinatorStateFreshness &&
			!matchesVirtualPrefix(ip, prefixes) {
			return true
		}
		// Diagnostic mode is opt-in and permits only an address on a local,
		// non-container interface. A subnet match is not recorded as proof that
		// the peer shares that LAN; it only permits this single advertised hint.
		if diagnostic && matchesPhysicalPrefix(ip, prefixes) {
			return true
		}
		return false
	}
	if ip.Is6() && !netpolicy.IsPublicIPv6(ip) {
		return false
	}
	return manet.IsPublicAddr(address)
}

func hasDNSComponent(address ma.Multiaddr) bool {
	for _, code := range []int{ma.P_DNS, ma.P_DNS4, ma.P_DNS6, ma.P_DNSADDR} {
		if _, err := address.ValueForProtocol(code); err == nil {
			return true
		}
	}
	return false
}

func isLocalhostAddress(ip netip.Addr) bool {
	return ip == netip.MustParseAddr("127.0.0.1") || ip == netip.IPv6Loopback()
}

func matchesPhysicalPrefix(ip netip.Addr, prefixes []interfacePrefix) bool {
	for _, local := range prefixes {
		if !local.virtual && local.prefix.Addr().Is4() == ip.Is4() && local.prefix.Contains(ip) {
			return true
		}
	}
	return false
}

func matchesVirtualPrefix(ip netip.Addr, prefixes []interfacePrefix) bool {
	for _, local := range prefixes {
		if local.virtual && local.prefix.Addr().Is4() == ip.Is4() && local.prefix.Contains(ip) {
			return true
		}
	}
	return false
}

func isSharedAddress(ip netip.Addr) bool {
	return ip.Is4() && netip.MustParsePrefix("100.64.0.0/10").Contains(ip)
}

func recentSuccessfulAddress(record PeerRecord, address ma.Multiaddr, now time.Time) bool {
	canonical := address.String()
	if base, _ := peer.SplitAddr(address); base != nil {
		canonical = base.String()
	}
	for _, entry := range record.LastSuccessfulAddresses {
		age := now.Sub(entry.LastSuccessful)
		if entry.Address == canonical && !entry.LastSuccessful.IsZero() && age >= 0 && age <= successfulAddressLifetime {
			return true
		}
	}
	return false
}

func (p *recoveryAddressPolicy) filterRecordAddresses(record PeerRecord, now time.Time) []ma.Multiaddr {
	addresses := usableRecordAddresses(record, now)
	p.mu.RLock()
	diagnostic := p.diagnostic
	p.mu.RUnlock()
	prefixes := p.localPrefixes(now)
	filtered := addresses[:0]
	for _, address := range addresses {
		if recoveryAddressAllowed(record, address, now, diagnostic, prefixes) {
			filtered = append(filtered, address)
		}
	}
	return slices.Clone(filtered)
}

// rank starts with libp2p's transport and Happy Eyeballs schedule. A unique,
// recent authenticated endpoint gets a bounded timing preference; address
// backoff and black-hole suppression remain owned by libp2p.
func (p *recoveryAddressPolicy) rank(addresses []ma.Multiaddr) []network.AddrDelay {
	ranked := swarm.DefaultDialRanker(slices.Clone(addresses))
	p.mu.RLock()
	r := p.registry
	p.mu.RUnlock()
	if r == nil || len(ranked) < 2 {
		return ranked
	}
	preferences := uniqueSuccessfulAddressTimes(r.peerSnapshot(), time.Now())
	hasPreferred := false
	for _, candidate := range ranked {
		if _, ok := preferences[candidate.Addr.String()]; ok {
			hasPreferred = true
			break
		}
	}
	if !hasPreferred {
		return ranked
	}
	for i := range ranked {
		lastSuccess, ok := preferences[ranked[i].Addr.String()]
		if !ok {
			ranked[i].Delay += 100 * time.Millisecond
			continue
		}
		age := time.Since(lastSuccess)
		if age < 0 || age > successfulAddressLifetime {
			continue
		}
		boost := time.Duration(float64(250*time.Millisecond) * (1 - float64(age)/float64(successfulAddressLifetime)))
		ranked[i].Delay = max(time.Duration(0), ranked[i].Delay-boost)
	}
	sort.SliceStable(ranked, func(i, j int) bool { return ranked[i].Delay < ranked[j].Delay })
	return ranked
}

func uniqueSuccessfulAddressTimes(records []PeerRecord, now time.Time) map[string]time.Time {
	result := make(map[string]time.Time)
	owners := make(map[string]string)
	ambiguous := make(map[string]bool)
	for _, record := range records {
		for _, entry := range record.LastSuccessfulAddresses {
			age := now.Sub(entry.LastSuccessful)
			address, err := ma.NewMultiaddr(entry.Address)
			if err != nil || age < 0 || age > successfulAddressLifetime {
				continue
			}
			if base, _ := peer.SplitAddr(address); base != nil {
				address = base
			}
			key := address.String()
			if owner, exists := owners[key]; exists && owner != record.PeerID {
				ambiguous[key] = true
				delete(result, key)
				continue
			}
			owners[key] = record.PeerID
			if !ambiguous[key] && entry.LastSuccessful.After(result[key]) {
				result[key] = entry.LastSuccessful
			}
		}
	}
	return result
}

// recoveryGaterChain keeps the relay diagnostic gate opt-in and composes it
// with Recovery address-scope checks when both are configured.
type recoveryGaterChain []connmgr.ConnectionGater

var _ connmgr.ConnectionGater = recoveryGaterChain{}

func (g recoveryGaterChain) InterceptPeerDial(id peer.ID) bool {
	for _, gate := range g {
		if !gate.InterceptPeerDial(id) {
			return false
		}
	}
	return true
}

func (g recoveryGaterChain) InterceptAddrDial(id peer.ID, address ma.Multiaddr) bool {
	for _, gate := range g {
		if !gate.InterceptAddrDial(id, address) {
			return false
		}
	}
	return true
}

func (g recoveryGaterChain) InterceptAccept(addrs network.ConnMultiaddrs) bool {
	for _, gate := range g {
		if !gate.InterceptAccept(addrs) {
			return false
		}
	}
	return true
}

func (g recoveryGaterChain) InterceptSecured(direction network.Direction, id peer.ID, addrs network.ConnMultiaddrs) bool {
	for _, gate := range g {
		if !gate.InterceptSecured(direction, id, addrs) {
			return false
		}
	}
	return true
}

func (g recoveryGaterChain) InterceptUpgraded(conn network.Conn) (bool, libp2pcontrol.DisconnectReason) {
	for _, gate := range g {
		ok, reason := gate.InterceptUpgraded(conn)
		if !ok {
			return false, reason
		}
	}
	return true, 0
}

func (r *registry) peerRecord(id string) (PeerRecord, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	record, ok := r.peers[id]
	if !ok {
		return PeerRecord{}, false
	}
	record.Addresses = append([]string(nil), record.Addresses...)
	record.RoutingAddressHints = append([]PeerAddressHint(nil), record.RoutingAddressHints...)
	record.LastSuccessfulAddresses = cloneSuccessfulAddresses(record.LastSuccessfulAddresses)
	return record, true
}
