package tui

import (
	"fmt"
	"net"
	"net/netip"
	"slices"
	"sort"
	"strings"

	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/multiformats/go-multiaddr"
	"github.com/pornaul/pornaul/internal/config"
	"github.com/pornaul/pornaul/internal/node"
)

type topologyEndpoint struct {
	address    string
	ip         string
	transport  string
	relayed    bool
	historical bool
}

func topologySuffixes(ids []peer.ID) map[peer.ID]string {
	values := make([]string, len(ids))
	for index, id := range ids {
		values[index] = id.String()
	}
	suffixes := uniquePeerIDSuffixes(values)
	result := make(map[peer.ID]string, len(ids))
	for index, id := range ids {
		result[id] = suffixes[index]
	}
	return result
}

func uniquePeerIDSuffixes(ids []string) []string {
	result := make([]string, len(ids))
	for index, value := range ids {
		length := min(7, len(value))
		for length < len(value) {
			suffix := value[len(value)-length:]
			unique := true
			for otherIndex, candidate := range ids {
				if otherIndex == index {
					continue
				}
				if len(candidate) >= length && candidate[len(candidate)-length:] == suffix {
					unique = false
					break
				}
			}
			if unique {
				break
			}
			length++
		}
		result[index] = value[max(0, len(value)-length):]
	}
	return result
}

func (m model) topologyNodeLabel(item topologyNode, suffix string, width int) [3]string {
	width = max(1, width)
	if item.local {
		ip := item.localIP
		if ip == "" {
			ip = "unavailable"
		}
		identity := "YOU"
		if item.selected {
			identity = topologySelectionMark(topologyASCII()) + " YOU"
		}
		return [3]string{
			identity,
			"IP " + ip,
			"LOCAL",
		}
	}
	endpoint := topologyPeerEndpoint(item.info)
	identity := fmt.Sprintf("#%02d", item.number)
	if item.selected {
		identity = topologySelectionMark(topologyASCII()) + " " + identity
	}
	address := "IP " + endpoint.ip
	if endpoint.relayed {
		address = "Relay IP " + endpoint.ip
	}
	return [3]string{
		identity,
		address,
		topologyNodeMeta(item.info, endpoint, item.state, width),
	}
}

func topologyListenerIP(addresses []string) string {
	var loopback string
	for _, raw := range addresses {
		_, host, _, ok := topologyHostPort(raw)
		if !ok {
			continue
		}
		ip, err := netip.ParseAddr(host)
		if err != nil || ip.IsUnspecified() {
			continue
		}
		if !ip.IsLoopback() {
			return ip.String()
		}
		if loopback == "" {
			loopback = ip.String()
		}
	}
	if loopback != "" {
		return loopback
	}
	return "unavailable"
}

func topologyLocalAddress(snapshot node.Snapshot) string {
	addresses := slices.Clone(snapshot.AdvertisedAddresses)
	sort.Slice(addresses, func(i, j int) bool { return addresses[i].Address < addresses[j].Address })
	for _, address := range addresses {
		if address.Status != "public" {
			continue
		}
		multiaddress, err := multiaddr.NewMultiaddr(address.Address)
		if err != nil {
			continue
		}
		if _, err := multiaddress.ValueForProtocol(multiaddr.P_CIRCUIT); err == nil {
			continue
		}
		if _, ip, _, ok := topologyHostPort(address.Address); ok {
			return "External " + ip
		}
	}
	return "External IP unknown"
}

func topologyPeerEndpoint(info node.PeerSummary) topologyEndpoint {
	if info.Connected {
		bestRank := 100
		bestAddress := ""
		var best topologyEndpoint
		for _, connection := range info.ActiveConnections {
			full, host, _, ok := topologyHostPort(connection.RemoteAddress)
			if !ok {
				full = "Unknown"
			}
			relayed := strings.EqualFold(connection.ConnectionType, "Relayed")
			if address, err := multiaddr.NewMultiaddr(connection.RemoteAddress); err == nil {
				if _, err := address.ValueForProtocol(multiaddr.P_CIRCUIT); err == nil {
					relayed = true
				}
			}
			rank := 0
			if connection.Transport != "QUIC" {
				rank = 1
			}
			if relayed {
				rank += 2
			}
			if !ok {
				rank += 4
			}
			if rank > bestRank || (rank == bestRank && bestAddress != "" && full >= bestAddress) {
				continue
			}
			bestRank = rank
			bestAddress = full
			ip := host
			if !ok {
				ip = "unavailable"
			}
			best = topologyEndpoint{address: full, ip: ip, transport: connection.Transport, relayed: relayed}
		}
		if bestRank < 100 {
			return best
		}
		return topologyEndpoint{address: "Unknown", ip: "unavailable", transport: topologyTransport(info), relayed: info.RelayedConnections > 0}
	}
	for _, address := range info.AddressDetails {
		if address.Source != "previous authenticated connection" || !strings.Contains(address.Status, "last successful") {
			continue
		}
		_, ip, port, ok := topologyHostPort(address.Address)
		if !ok {
			continue
		}
		return topologyEndpoint{address: net.JoinHostPort(ip, port), ip: ip, transport: topologyTransportFromAddress(address.Address), historical: true}
	}
	return topologyEndpoint{address: "Unknown", ip: "unavailable"}
}

func topologyConnectionMeta(info node.PeerSummary, endpoint topologyEndpoint) string {
	transport := endpoint.transport
	if transport == "" || transport == "unknown" {
		transport = topologyTransport(info)
	}
	if endpoint.historical {
		if transport == "unknown" {
			return "Historical"
		}
		return "Historical · Last " + transport
	}
	if endpoint.relayed {
		transport = "Relay server · " + transport
	}
	if transport == "" || transport == "unknown" {
		transport = "Unknown transport"
	}
	if info.RTT > 0 {
		return transport + " · " + compactDuration(info.RTT)
	}
	return transport
}

func topologyHostPort(raw string) (full, host, port string, ok bool) {
	address, err := multiaddr.NewMultiaddr(raw)
	if err != nil {
		return "", "", "", false
	}
	var ip netip.Addr
	if value, err := address.ValueForProtocol(multiaddr.P_IP4); err == nil {
		ip, _ = netip.ParseAddr(value)
	} else if value, err := address.ValueForProtocol(multiaddr.P_IP6); err == nil {
		ip, _ = netip.ParseAddr(value)
	}
	if !ip.IsValid() {
		return "", "", "", false
	}
	if portValue, err := address.ValueForProtocol(multiaddr.P_TCP); err == nil {
		port = portValue
	} else if portValue, err := address.ValueForProtocol(multiaddr.P_UDP); err == nil {
		port = portValue
	}
	host = ip.String()
	if port != "" {
		full = net.JoinHostPort(host, port)
	} else {
		full = host
	}
	return full, host, port, true
}

func topologyTransportFromAddress(raw string) string {
	address, err := multiaddr.NewMultiaddr(raw)
	if err != nil {
		return "unknown"
	}
	if _, err := address.ValueForProtocol(multiaddr.P_QUIC_V1); err == nil {
		return "QUIC"
	}
	if _, err := address.ValueForProtocol(multiaddr.P_TCP); err == nil {
		return "TCP"
	}
	return "unknown"
}

func (m model) topologyConnectLink(id peer.ID) (string, error) {
	if id == "" {
		return "", fmt.Errorf("select a participant first")
	}
	var addresses []string
	if id == m.status.PeerID {
		if m.status.Relay.Diagnostic {
			return "", fmt.Errorf("diagnostic relay paths are not shareable")
		}
		for _, entry := range m.status.AdvertisedAddresses {
			if entry.Status != "public" && entry.Status != "reservation confirmed" {
				continue
			}
			addresses = append(addresses, entry.Address)
		}
	} else if info, ok := m.peers[id]; ok {
		if info.Connected {
			for _, connection := range info.ActiveConnections {
				address, err := appendTopologyPeerID(connection.RemoteAddress, id)
				if err == nil {
					addresses = append(addresses, address)
				}
			}
		}
		for _, detail := range info.AddressDetails {
			if detail.Source != "previous authenticated connection" || !strings.Contains(detail.Status, "last successful") {
				continue
			}
			address, err := appendTopologyPeerID(detail.Address, id)
			if err == nil {
				addresses = append(addresses, address)
			}
		}
	}
	sort.Strings(addresses)
	addresses = slices.Compact(addresses)
	addresses = addresses[:min(len(addresses), config.ConnectURIMaxAddresses)]
	if len(addresses) == 0 {
		return "", fmt.Errorf("no confirmed local endpoint or authenticated peer address is available")
	}
	return config.FormatConnectURI(id, addresses)
}

func appendTopologyPeerID(raw string, id peer.ID) (string, error) {
	address, err := multiaddr.NewMultiaddr(raw)
	if err != nil {
		return "", err
	}
	if info, err := peer.AddrInfoFromP2pAddr(address); err == nil {
		if info.ID != id {
			if _, circuitErr := address.ValueForProtocol(multiaddr.P_CIRCUIT); circuitErr != nil {
				return "", fmt.Errorf("authenticated address has a different peer ID")
			}
			return address.Encapsulate(multiaddr.StringCast("/p2p/" + id.String())).String(), nil
		}
		return raw, nil
	}
	return address.Encapsulate(multiaddr.StringCast("/p2p/" + id.String())).String(), nil
}
