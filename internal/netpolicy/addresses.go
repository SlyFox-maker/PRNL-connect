// Package netpolicy contains shared IP and multiaddress classification used
// when PRNL decides whether an address may be advertised or automatically dialed.
package netpolicy

import (
	"net/netip"

	"github.com/multiformats/go-multiaddr"
	manet "github.com/multiformats/go-multiaddr/net"
)

var ipv6GlobalUnicast = netip.MustParsePrefix("2000::/3")

// IANA special-purpose ranges are excluded from ordinary peer endpoint
// candidates, including globally reachable anycast/service ranges that are not
// normal host addresses. This bounded list was audited against the IANA IPv4
// and IPv6 Special-Purpose Address Registries on 2026-12-17. It is not a
// reachability test.
var ipv4SpecialPurpose = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("10.0.0.0/8"),
	netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("127.0.0.0/8"),
	netip.MustParsePrefix("169.254.0.0/16"),
	netip.MustParsePrefix("172.16.0.0/12"),
	netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("192.0.2.0/24"),
	netip.MustParsePrefix("192.31.196.0/24"),
	netip.MustParsePrefix("192.52.193.0/24"),
	netip.MustParsePrefix("192.88.99.0/24"),
	netip.MustParsePrefix("192.168.0.0/16"),
	netip.MustParsePrefix("192.175.48.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("198.51.100.0/24"),
	netip.MustParsePrefix("203.0.113.0/24"),
	netip.MustParsePrefix("224.0.0.0/4"),
	netip.MustParsePrefix("240.0.0.0/4"),
	netip.MustParsePrefix("255.255.255.255/32"),
}

var ipv6SpecialPurpose = []netip.Prefix{
	netip.MustParsePrefix("64:ff9b::/96"),
	netip.MustParsePrefix("64:ff9b:1::/48"),
	netip.MustParsePrefix("100::/64"),
	netip.MustParsePrefix("100:0:0:1::/64"),
	netip.MustParsePrefix("2001::/23"),
	netip.MustParsePrefix("2001:db8::/32"),
	netip.MustParsePrefix("2002::/16"),
	netip.MustParsePrefix("2620:4f:8000::/48"),
	netip.MustParsePrefix("3fff::/20"),
	netip.MustParsePrefix("5f00::/16"),
}

// IsPublicIPv6 reports whether ip is an ordinary globally allocated IPv6
// unicast literal suitable as a public PRNL endpoint candidate. It deliberately
// excludes special-purpose ranges, IPv4-mapped addresses, and NAT64/6to4 paths.
// A true result does not prove inbound reachability; AutoNAT or a live
// authenticated connection is still required for that claim.
func IsPublicIPv6(ip netip.Addr) bool {
	if !ip.IsValid() || !ip.Is6() || ip.Is4In6() || !ipv6GlobalUnicast.Contains(ip) || ip.IsPrivate() || ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsMulticast() || ip.IsUnspecified() {
		return false
	}
	for _, prefix := range ipv6SpecialPurpose {
		if prefix.Contains(ip) {
			return false
		}
	}
	return true
}

// IsPublicIPv4 reports whether ip is an ordinary public host address suitable
// as a peer endpoint candidate. Special-purpose and anycast service ranges are
// excluded even where a registry entry is globally reachable. A true result
// does not prove that the endpoint is reachable.
func IsPublicIPv4(ip netip.Addr) bool {
	if !ip.IsValid() || !ip.Is4() || !ip.IsGlobalUnicast() || ip.IsPrivate() || ip.IsLoopback() ||
		ip.IsLinkLocalUnicast() || ip.IsMulticast() || ip.IsUnspecified() {
		return false
	}
	for _, prefix := range ipv4SpecialPurpose {
		if prefix.Contains(ip) {
			return false
		}
	}
	return true
}

// IsPublicMultiaddr applies libp2p's address policy plus the project's
// conservative IPv4/IPv6 special-purpose endpoint policy. DNS classification
// remains delegated to libp2p. A true result means only that the literal is an
// eligible public-looking candidate, not that it is externally reachable.
func IsPublicMultiaddr(address multiaddr.Multiaddr) bool {
	if address == nil || !manet.IsPublicAddr(address) {
		return false
	}
	raw4, err := address.ValueForProtocol(multiaddr.P_IP4)
	if err == nil {
		ip, parseErr := netip.ParseAddr(raw4)
		return parseErr == nil && IsPublicIPv4(ip)
	}
	raw, err := address.ValueForProtocol(multiaddr.P_IP6)
	if err != nil {
		return true
	}
	ip, err := netip.ParseAddr(raw)
	return err == nil && IsPublicIPv6(ip)
}
