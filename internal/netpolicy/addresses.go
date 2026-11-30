// Package netpolicy contains shared IP and multiaddress classification used
// when PRNL decides whether an address may be advertised or automatically dialed.
package netpolicy

import (
	"net/netip"

	"github.com/multiformats/go-multiaddr"
	manet "github.com/multiformats/go-multiaddr/net"
)

var ipv6GlobalUnicast = netip.MustParsePrefix("2000::/3")

// IPv6 prefixes reserved for non-host, transition, documentation, or other
// special-purpose uses. This bounded list follows the IANA IPv6 Special-Purpose
// Address Registry (last audited 2025-10-09). It is not a reachability test.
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

// IsPublicMultiaddr applies libp2p's public-address policy and additionally
// rejects IPv6 special-purpose literals that its generic classifier may treat
// as globally allocated. DNS and IPv4 behavior remains delegated to libp2p.
func IsPublicMultiaddr(address multiaddr.Multiaddr) bool {
	if address == nil || !manet.IsPublicAddr(address) {
		return false
	}
	raw, err := address.ValueForProtocol(multiaddr.P_IP6)
	if err != nil {
		return true
	}
	ip, err := netip.ParseAddr(raw)
	return err == nil && IsPublicIPv6(ip)
}
