package config

import (
	"net/netip"
	"slices"
	"strings"

	ma "github.com/multiformats/go-multiaddr"
)

// ApplyPreferredUDPListenAddresses reuses this profile's previous QUIC ports
// only for configured OS-assigned UDP listeners. Other listen settings remain
// unchanged.
func ApplyPreferredUDPListenAddresses(configured, preferred []string) ([]string, bool) {
	result := slices.Clone(configured)
	used := false
	consumed := make(map[int]struct{}, len(preferred))
	for i, raw := range result {
		address, err := ma.NewMultiaddr(raw)
		if err != nil || !isQUICUDP(address) {
			continue
		}
		port, err := address.ValueForProtocol(ma.P_UDP)
		if err != nil || port != "0" {
			continue
		}
		ip, family, ok := ipComponent(address)
		if !ok {
			continue
		}
		configuredIP, err := netip.ParseAddr(ip)
		if err != nil {
			continue
		}
		configuredWildcard := configuredIP.IsUnspecified()
		var fallback *ma.Multiaddr
		fallbackIndex := -1
		selected := false
		for preferredIndex, savedRaw := range preferred {
			if _, alreadyUsed := consumed[preferredIndex]; alreadyUsed {
				continue
			}
			saved, err := ma.NewMultiaddr(savedRaw)
			if err != nil || !isQUICUDP(saved) {
				continue
			}
			savedIP, savedFamily, ok := ipComponent(saved)
			if !ok || family != savedFamily {
				continue
			}
			savedIPValue, err := netip.ParseAddr(savedIP)
			if err != nil || (!configuredWildcard && ip != savedIP) {
				continue
			}
			if configuredWildcard && !savedIPValue.IsUnspecified() {
				if fallback == nil && portIsValid(saved) {
					copy := saved
					fallback = &copy
					fallbackIndex = preferredIndex
				}
				continue
			}
			savedPort, err := saved.ValueForProtocol(ma.P_UDP)
			if err != nil || savedPort == "0" {
				continue
			}
			result[i] = strings.Replace(raw, "/udp/0/", "/udp/"+savedPort+"/", 1)
			used = true
			selected = true
			consumed[preferredIndex] = struct{}{}
			break
		}
		if !selected && configuredWildcard && fallback != nil {
			savedPort, err := fallback.ValueForProtocol(ma.P_UDP)
			if err == nil && savedPort != "0" {
				result[i] = strings.Replace(raw, "/udp/0/", "/udp/"+savedPort+"/", 1)
				used = true
				consumed[fallbackIndex] = struct{}{}
			}
		}
	}
	return result, used
}

// AssignedUDPListenAddresses extracts active QUIC listener addresses for a
// profile that was configured with an OS-assigned UDP port. Peer IDs are
// removed because these values are local bind settings, not dial addresses.
func AssignedUDPListenAddresses(configured, active []string, localPeerID string) []string {
	var auto []ma.Multiaddr
	for _, raw := range configured {
		address, err := ma.NewMultiaddr(raw)
		if err != nil || !isQUICUDP(address) {
			continue
		}
		if port, err := address.ValueForProtocol(ma.P_UDP); err == nil && port == "0" {
			auto = append(auto, address)
		}
	}
	if len(auto) == 0 {
		return nil
	}

	var result []string
	consumedActive := make(map[string]struct{}, len(active))
	peerSuffix, _ := ma.NewMultiaddr("/p2p/" + localPeerID)
	for _, configuredAddress := range auto {
		configuredIP, family, ok := ipComponent(configuredAddress)
		if !ok {
			continue
		}
		configuredIPValue, err := netip.ParseAddr(configuredIP)
		if err != nil {
			continue
		}
		var matches []ma.Multiaddr
		for _, raw := range active {
			address, err := ma.NewMultiaddr(raw)
			if err != nil || !isQUICUDP(address) {
				continue
			}
			if _, err := address.ValueForProtocol(ma.P_CIRCUIT); err == nil {
				continue
			}
			if localPeerID != "" && peerSuffix != nil {
				address = address.Decapsulate(peerSuffix)
			}
			if _, alreadyUsed := consumedActive[address.String()]; alreadyUsed {
				continue
			}
			activeIP, activeFamily, ok := ipComponent(address)
			if !ok || activeFamily != family {
				continue
			}
			_, err = netip.ParseAddr(activeIP)
			if err != nil || (!configuredIPValue.IsUnspecified() && configuredIP != activeIP) {
				continue
			}
			if portIsValid(address) {
				matches = append(matches, address)
			}
		}
		if len(matches) == 0 {
			continue
		}
		slices.SortFunc(matches, func(a, b ma.Multiaddr) int {
			ai, _, _ := ipComponent(a)
			bi, _, _ := ipComponent(b)
			aw, bw := isWildcardIP(ai), isWildcardIP(bi)
			if aw != bw {
				if aw {
					return -1
				}
				return 1
			}
			return strings.Compare(a.String(), b.String())
		})
		chosen := matches[0]
		value := chosen.String()
		consumedActive[value] = struct{}{}
		if !slices.Contains(result, value) {
			result = append(result, value)
		}
	}
	slices.Sort(result)
	if len(result) > 8 {
		result = result[:8]
	}
	return result
}

func isWildcardIP(raw string) bool {
	ip, err := netip.ParseAddr(raw)
	return err == nil && ip.IsUnspecified()
}

func portIsValid(address ma.Multiaddr) bool {
	port, err := address.ValueForProtocol(ma.P_UDP)
	return err == nil && port != "0"
}

func isQUICUDP(address ma.Multiaddr) bool {
	if address == nil {
		return false
	}
	_, udpErr := address.ValueForProtocol(ma.P_UDP)
	_, quicErr := address.ValueForProtocol(ma.P_QUIC_V1)
	return udpErr == nil && quicErr == nil
}

func ipComponent(address ma.Multiaddr) (string, int, bool) {
	if value, err := address.ValueForProtocol(ma.P_IP4); err == nil {
		return value, ma.P_IP4, true
	}
	if value, err := address.ValueForProtocol(ma.P_IP6); err == nil {
		return value, ma.P_IP6, true
	}
	return "", 0, false
}
