package node

import (
	"net/netip"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/libp2p/go-libp2p/core/network"
	ma "github.com/multiformats/go-multiaddr"
)

const maxPeerAddressDetails = 32

func makePeerAddressDetails(connections []network.Conn, peerstoreAddrs []ma.Multiaddr, registryAddrs []string, successful []SuccessfulPeerAddress, registrySource string, now time.Time) []PeerAddressSummary {
	byAddress := make(map[string]PeerAddressSummary)
	for _, conn := range connections {
		address := conn.RemoteMultiaddr()
		if address == nil {
			continue
		}
		status := "active direct"
		if _, err := address.ValueForProtocol(ma.P_CIRCUIT); err == nil {
			status = "active relayed"
		}
		byAddress[address.String()] = PeerAddressSummary{Address: address.String(), Status: status, Source: "authenticated connection"}
	}
	for _, entry := range successful {
		if entry.Address == "" || entry.LastSuccessful.IsZero() {
			continue
		}
		age := now.Sub(entry.LastSuccessful)
		status := "last successful · " + age.Round(time.Minute).String() + " ago"
		if age < 0 || age > successfulAddressLifetime {
			status = "stale · last successful " + entry.LastSuccessful.Local().Format("2006-01-02 15:04")
		}
		addPeerAddressHint(byAddress, entry.Address, "previous authenticated connection")
		if previous, exists := byAddress[entry.Address]; !exists || peerAddressRank(previous) > 2 {
			byAddress[entry.Address] = PeerAddressSummary{Address: entry.Address, Status: status, Source: "previous authenticated connection"}
		}
	}
	for _, address := range peerstoreAddrs {
		if address == nil {
			continue
		}
		addPeerAddressHint(byAddress, address.String(), "peerstore")
	}
	source := registrySource
	if source == "" {
		source = "peer registry"
	}
	for _, address := range registryAddrs {
		addPeerAddressHint(byAddress, address, source)
	}

	result := make([]PeerAddressSummary, 0, min(len(byAddress), maxPeerAddressDetails))
	for _, entry := range byAddress {
		result = append(result, entry)
	}
	sort.Slice(result, func(i, j int) bool {
		ri, rj := peerAddressRank(result[i]), peerAddressRank(result[j])
		if ri != rj {
			return ri < rj
		}
		if result[i].Address != result[j].Address {
			return result[i].Address < result[j].Address
		}
		return result[i].Source < result[j].Source
	})
	if len(result) > maxPeerAddressDetails {
		result = result[:maxPeerAddressDetails]
	}
	return result
}

func addDiscoveryAddressHints(existing []PeerAddressSummary, addresses []ma.Multiaddr) []PeerAddressSummary {
	byAddress := make(map[string]PeerAddressSummary, len(existing)+len(addresses))
	for _, entry := range existing {
		byAddress[entry.Address] = entry
	}
	for _, address := range addresses {
		if address == nil {
			continue
		}
		key := address.String()
		if _, exists := byAddress[key]; !exists {
			byAddress[key] = PeerAddressSummary{Address: key, Status: "candidate · unverified", Source: "DHT Discovery"}
		}
	}
	result := make([]PeerAddressSummary, 0, min(len(byAddress), maxPeerAddressDetails))
	for _, entry := range byAddress {
		result = append(result, entry)
	}
	sort.Slice(result, func(i, j int) bool {
		ri, rj := peerAddressRank(result[i]), peerAddressRank(result[j])
		if ri != rj {
			return ri < rj
		}
		if result[i].Address != result[j].Address {
			return result[i].Address < result[j].Address
		}
		return result[i].Source < result[j].Source
	})
	if len(result) > maxPeerAddressDetails {
		result = result[:maxPeerAddressDetails]
	}
	return result
}

func activeConnectionPaths(connections []network.Conn) []string {
	paths := make([]string, 0, len(connections))
	for _, conn := range connections {
		if path := activeConnectionPath(conn.RemoteMultiaddr()); path != "" {
			paths = append(paths, path)
		}
	}
	sort.Strings(paths)
	return slices.Compact(paths)
}

func summarizePeerConnections(connections []network.Conn) []PeerConnectionSummary {
	result := make([]PeerConnectionSummary, 0, len(connections))
	for _, conn := range connections {
		if conn == nil {
			continue
		}
		stats := conn.Stat()
		remote := conn.RemoteMultiaddr()
		connectionType := "Direct"
		if remote != nil {
			if _, err := remote.ValueForProtocol(ma.P_CIRCUIT); err == nil {
				connectionType = "Relayed"
			}
		}
		transport := "unknown"
		if remote != nil {
			if isSecureWebsocketAddress(remote) {
				transport = "WSS"
			} else if _, err := remote.ValueForProtocol(ma.P_QUIC_V1); err == nil {
				transport = "QUIC"
			} else if _, err := remote.ValueForProtocol(ma.P_TCP); err == nil {
				transport = "TCP"
			}
		}
		if transport == "unknown" && conn.ConnState().Transport != "" {
			transport = conn.ConnState().Transport
		}
		securityProtocol := string(conn.ConnState().Security)
		if securityProtocol == "" {
			switch {
			case connectionType == "Relayed":
				// The dialing endpoint's stock Circuit Relay v2 wrapper exposes
				// only the circuit transport. Do not report the hop connection's
				// security as the endpoint security protocol.
			case transport == "QUIC":
				// go-libp2p's QUIC transport uses its built-in TLS 1.3 handshake,
				// but does not expose a security protocol ID in ConnState.
				securityProtocol = "TLS 1.3 (QUIC; implicit)"
			}
		}
		direction := "unknown"
		switch stats.Direction {
		case network.DirInbound:
			direction = "inbound"
		case network.DirOutbound:
			direction = "outbound"
		}
		localAddress, remoteAddress := "", ""
		if address := conn.LocalMultiaddr(); address != nil {
			localAddress = address.String()
		}
		if remote != nil {
			remoteAddress = remote.String()
		}
		result = append(result, PeerConnectionSummary{
			ConnectionType:   connectionType,
			Transport:        transport,
			SecurityProtocol: securityProtocol,
			Direction:        direction,
			Opened:           stats.Opened,
			LocalAddress:     localAddress,
			RemoteAddress:    remoteAddress,
			Streams:          stats.NumStreams,
			Limited:          stats.Limited,
		})
	}
	sort.Slice(result, func(i, j int) bool {
		if result[i].ConnectionType != result[j].ConnectionType {
			return result[i].ConnectionType < result[j].ConnectionType
		}
		if result[i].Transport != result[j].Transport {
			return result[i].Transport < result[j].Transport
		}
		if result[i].RemoteAddress != result[j].RemoteAddress {
			return result[i].RemoteAddress < result[j].RemoteAddress
		}
		return result[i].Opened.Before(result[j].Opened)
	})
	return result
}

func activeConnectionPath(address ma.Multiaddr) string {
	if address == nil {
		return ""
	}
	connectionType := "Direct"
	if _, err := address.ValueForProtocol(ma.P_CIRCUIT); err == nil {
		connectionType = "Relayed"
	}
	transport := "unknown transport"
	if isSecureWebsocketAddress(address) {
		transport = "WSS"
	} else if _, err := address.ValueForProtocol(ma.P_QUIC_V1); err == nil {
		transport = "QUIC"
	} else if _, err := address.ValueForProtocol(ma.P_TCP); err == nil {
		transport = "TCP"
	}
	family := "unknown family"
	if _, err := address.ValueForProtocol(ma.P_IP6); err == nil {
		family = "IPv6"
	} else if _, err := address.ValueForProtocol(ma.P_IP4); err == nil {
		family = "IPv4"
	}
	if connectionType == "Relayed" {
		family = "relay endpoint " + family
	}
	return connectionType + " · " + transport + " · " + family
}

func addRoutingAddressHints(details []PeerAddressSummary, hints []PeerAddressHint, expected string, now time.Time) []PeerAddressSummary {
	byAddress := make(map[string]PeerAddressSummary, len(details)+len(hints))
	for _, detail := range details {
		byAddress[detail.Address] = detail
	}
	for _, hint := range hints {
		if !validRoutingHintSource(hint.Source) || hint.Received.IsZero() || hint.Received.After(now.Add(time.Minute)) || hint.Expires.After(hint.Received.Add(routingAddressHintTTLForSource(hint.Source))) || !validAddresses([]string{hint.Address}, expected) {
			continue
		}
		status := "candidate · unverified"
		if !hint.Expires.After(now) {
			status = "stale · DHT hint expired"
		}
		if existing, ok := byAddress[hint.Address]; ok {
			if peerAddressRank(existing) <= 2 {
				continue
			}
		}
		byAddress[hint.Address] = PeerAddressSummary{Address: hint.Address, Status: status, Source: hint.Source}
	}
	result := make([]PeerAddressSummary, 0, min(len(byAddress), maxPeerAddressDetails))
	for _, entry := range byAddress {
		result = append(result, entry)
	}
	sort.Slice(result, func(i, j int) bool {
		ri, rj := peerAddressRank(result[i]), peerAddressRank(result[j])
		if ri != rj {
			return ri < rj
		}
		if result[i].Address != result[j].Address {
			return result[i].Address < result[j].Address
		}
		return result[i].Source < result[j].Source
	})
	if len(result) > maxPeerAddressDetails {
		result = result[:maxPeerAddressDetails]
	}
	return result
}

func addPeerAddressHint(addresses map[string]PeerAddressSummary, raw, source string) {
	if raw == "" {
		return
	}
	if _, exists := addresses[raw]; exists {
		return
	}
	status := "candidate · unverified"
	if address, err := ma.NewMultiaddr(raw); err == nil {
		if _, err := address.ValueForProtocol(ma.P_CIRCUIT); err == nil {
			status = "relay candidate · unverified"
		} else if ip, ok := multiaddrIP(address); ok {
			if ip.IsPrivate() || ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsUnspecified() {
				status = "local hint · unverified"
			} else if publicIPFamily(address) == 0 {
				status = "unclassified hint · unverified"
			}
		} else {
			status = "unclassified hint · unverified"
		}
	} else {
		status = "invalid hint"
	}
	addresses[raw] = PeerAddressSummary{Address: raw, Status: status, Source: source}
}

func multiaddrIP(address ma.Multiaddr) (netip.Addr, bool) {
	for _, protocol := range []int{ma.P_IP4, ma.P_IP6} {
		raw, err := address.ValueForProtocol(protocol)
		if err != nil {
			continue
		}
		ip, err := netip.ParseAddr(raw)
		return ip.Unmap(), err == nil
	}
	return netip.Addr{}, false
}

func peerAddressRank(address PeerAddressSummary) int {
	if strings.HasPrefix(address.Status, "last successful ·") {
		return 2
	}
	switch address.Status {
	case "active direct":
		return 0
	case "active relayed":
		return 1
	case "candidate · unverified", "relay candidate · unverified":
		return 3
	case "local hint · unverified":
		return 4
	default:
		return 4
	}
}
