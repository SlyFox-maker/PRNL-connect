package node

import (
	"net"
	"net/netip"
	"sort"
	"time"

	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/libp2p/go-libp2p/core/peerstore"
	ma "github.com/multiformats/go-multiaddr"
)

const (
	lanDiscoveryServiceName = "_pornaul-connect._udp"
	lanDiscoveryHintTTL     = 2 * time.Minute
	lanDiscoveryPeerLimit   = 64
	lanDiscoveryAddrLimit   = 8
)

type lanRecoveryHint struct {
	addresses []ma.Multiaddr
	expiresAt time.Time
}

type lanDiscoveryNotifee struct{ node *Node }

func (notifee lanDiscoveryNotifee) HandlePeerFound(info peer.AddrInfo) {
	if notifee.node != nil {
		notifee.node.rememberLANPeer(info, time.Now())
	}
}

func (n *Node) rememberLANPeer(info peer.AddrInfo, now time.Time) bool {
	if n == nil || n.host == nil || info.ID == "" || info.ID == n.host.ID() {
		return false
	}
	addresses := filterLANPeerAddresses(info, activeLANPrefixes())
	if len(addresses) == 0 {
		return false
	}
	if now.IsZero() {
		now = time.Now()
	}

	n.lanHintsMu.Lock()
	for id, hint := range n.lanHints {
		if !now.Before(hint.expiresAt) {
			delete(n.lanHints, id)
		}
	}
	if _, exists := n.lanHints[info.ID]; !exists && len(n.lanHints) >= lanDiscoveryPeerLimit {
		var oldest peer.ID
		var expiry time.Time
		for id, hint := range n.lanHints {
			if expiry.IsZero() || hint.expiresAt.Before(expiry) {
				oldest, expiry = id, hint.expiresAt
			}
		}
		delete(n.lanHints, oldest)
	}
	n.lanHints[info.ID] = lanRecoveryHint{addresses: addresses, expiresAt: now.Add(lanDiscoveryHintTTL)}
	n.lanHintsMu.Unlock()

	n.host.Peerstore().AddAddrs(info.ID, addresses, peerstore.TempAddrTTL)
	n.emit(Event{Kind: "lan-peer-found", PeerID: info.ID})
	n.wakeRecovery()
	return true
}

func filterLANPeerAddresses(info peer.AddrInfo, prefixes []netip.Prefix) []ma.Multiaddr {
	if info.ID == "" || len(prefixes) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, min(len(info.Addrs), lanDiscoveryAddrLimit))
	result := make([]ma.Multiaddr, 0, min(len(info.Addrs), lanDiscoveryAddrLimit))
	for _, address := range info.Addrs {
		if address == nil {
			continue
		}
		if _, err := address.ValueForProtocol(ma.P_IP4); err != nil {
			if _, err := address.ValueForProtocol(ma.P_IP6); err != nil {
				continue
			}
		}
		transport := transportFor(address)
		if transport != tcpTransport && transport != "libp2p-quic-v1" {
			continue
		}
		if value, err := address.ValueForProtocol(ma.P_P2P); err == nil {
			if value != info.ID.String() {
				continue
			}
			address = address.Decapsulate(ma.StringCast("/p2p/" + value))
		}
		ip, ok := multiaddrIP(address)
		if !ok || !ip.IsPrivate() || ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsMulticast() || ip.IsUnspecified() {
			continue
		}
		local := false
		for _, prefix := range prefixes {
			if prefix.Contains(ip) {
				local = true
				break
			}
		}
		if !local {
			continue
		}
		if _, exists := seen[address.String()]; exists {
			continue
		}
		seen[address.String()] = struct{}{}
		result = append(result, address)
		if len(result) >= lanDiscoveryAddrLimit {
			break
		}
	}
	return result
}

func activeLANPrefixes() []netip.Prefix {
	interfaces, err := net.Interfaces()
	if err != nil {
		return nil
	}
	prefixes := make([]netip.Prefix, 0, len(interfaces)*2)
	for _, iface := range interfaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		addresses, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, address := range addresses {
			ipNet, ok := address.(*net.IPNet)
			if !ok {
				continue
			}
			ip, ok := netip.AddrFromSlice(ipNet.IP)
			if !ok {
				continue
			}
			ip = ip.Unmap()
			if !ip.IsPrivate() || ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsMulticast() || ip.IsUnspecified() {
				continue
			}
			bits, maskBits := ipNet.Mask.Size()
			if maskBits == 0 {
				continue
			}
			if ip.Is4() && bits > 32 {
				bits -= 96
			}
			maxBits := 128
			if ip.Is4() {
				maxBits = 32
			}
			if bits < 0 || bits > maxBits {
				continue
			}
			prefix := netip.PrefixFrom(ip, bits).Masked()
			if !containsPrefix(prefixes, prefix) {
				prefixes = append(prefixes, prefix)
			}
		}
	}
	sort.Slice(prefixes, func(i, j int) bool { return prefixes[i].String() < prefixes[j].String() })
	return prefixes
}

func containsPrefix(prefixes []netip.Prefix, target netip.Prefix) bool {
	for _, prefix := range prefixes {
		if prefix == target {
			return true
		}
	}
	return false
}

func (n *Node) lanRecoveryCandidates(now time.Time) []recoveryCandidate {
	n.lanHintsMu.Lock()
	hints := make(map[peer.ID]lanRecoveryHint, len(n.lanHints))
	for id, hint := range n.lanHints {
		if !now.Before(hint.expiresAt) {
			delete(n.lanHints, id)
			continue
		}
		hints[id] = lanRecoveryHint{addresses: append([]ma.Multiaddr(nil), hint.addresses...), expiresAt: hint.expiresAt}
	}
	n.lanHintsMu.Unlock()

	var candidates []recoveryCandidate
	for id, hint := range hints {
		if id == n.host.ID() || n.Connected(id) || n.interactivePeerChecking(id) {
			continue
		}
		addresses := filterLANPeerAddresses(peer.AddrInfo{ID: id, Addrs: hint.addresses}, activeLANPrefixes())
		if len(addresses) == 0 {
			continue
		}
		candidates = append(candidates, recoveryCandidate{
			id: id, info: peer.AddrInfo{ID: id, Addrs: addresses}, priority: 0,
			observedAt: hint.expiresAt.Add(-lanDiscoveryHintTTL), lastSeen: hint.expiresAt.Add(-lanDiscoveryHintTTL),
			source: "mdns-lan", confidence: "local",
		})
	}
	return candidates
}

func (n *Node) localLANAddresses(id peer.ID, now time.Time) []ma.Multiaddr {
	if n == nil || id == "" {
		return nil
	}
	n.lanHintsMu.Lock()
	hint, ok := n.lanHints[id]
	if !ok || !now.Before(hint.expiresAt) {
		delete(n.lanHints, id)
		n.lanHintsMu.Unlock()
		return nil
	}
	addresses := append([]ma.Multiaddr(nil), hint.addresses...)
	n.lanHintsMu.Unlock()
	return filterLANPeerAddresses(peer.AddrInfo{ID: id, Addrs: addresses}, activeLANPrefixes())
}
