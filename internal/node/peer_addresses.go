package node

import (
	"net/netip"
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
		return ip, err == nil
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
