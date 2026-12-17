package netpolicy

import (
	"net/netip"
	"testing"

	ma "github.com/multiformats/go-multiaddr"
)

func TestIPv6PublicEndpointClassification(t *testing.T) {
	for _, raw := range []string{"2606:4700:4700::1111", "2001:4860:4860::8888"} {
		if ip := netip.MustParseAddr(raw); !IsPublicIPv6(ip) {
			t.Errorf("ordinary global IPv6 address %s was rejected", raw)
		}
	}
	for _, raw := range []string{
		"::",
		"::1",
		"::ffff:8.8.8.8",
		"fd12:3456:789a::1",
		"fe80::1",
		"ff02::1",
		"2001:db8::1",
		"2001:2::1",
		"2002::1",
		"3fff::1",
		"5f00::1",
		"64:ff9b:1::1",
		"100::1",
	} {
		if ip := netip.MustParseAddr(raw); IsPublicIPv6(ip) {
			t.Errorf("special or local IPv6 address %s was accepted", raw)
		}
	}
}

func TestPublicMultiaddrCombinesLibp2pAndIPv6Policy(t *testing.T) {
	for _, test := range []struct {
		address string
		want    bool
	}{
		{"/ip4/8.8.8.8/tcp/4001", true},
		{"/ip4/192.0.2.1/tcp/4001", false},
		{"/ip6/2606:4700:4700::1111/tcp/4001", true},
		{"/ip6/2001:db8::1/tcp/4001", false},
		{"/ip6/3fff::1/tcp/4001", false},
		{"/ip6/::ffff:8.8.8.8/tcp/4001", false},
	} {
		address, err := ma.NewMultiaddr(test.address)
		if err != nil {
			t.Fatalf("parse %s: %v", test.address, err)
		}
		if got := IsPublicMultiaddr(address); got != test.want {
			t.Errorf("IsPublicMultiaddr(%s) = %t, want %t", test.address, got, test.want)
		}
	}
}

func TestPublicMultiaddrRejectsIPv4SpecialPurposeAddresses(t *testing.T) {
	for _, raw := range []string{
		"192.0.0.9",    // PCP anycast; special-use service address, not a peer host endpoint
		"192.0.0.10",   // TURN anycast; special-use service address, not a peer host endpoint
		"192.0.0.170",  // NAT64/DNS64 discovery
		"192.0.0.171",  // NAT64/DNS64 discovery
		"192.31.196.1", // AS112 anycast
		"192.52.193.1", // AMT special-use block
		"192.175.48.1", // AS112 anycast
	} {
		address, err := ma.NewMultiaddr("/ip4/" + raw + "/udp/4001/quic-v1")
		if err != nil {
			t.Fatalf("parse %s: %v", raw, err)
		}
		if IsPublicMultiaddr(address) {
			t.Errorf("special-purpose IPv4 address %s was accepted as a public peer endpoint", raw)
		}
	}
	for _, raw := range []string{"8.8.8.8", "1.1.1.1"} {
		address, err := ma.NewMultiaddr("/ip4/" + raw + "/udp/4001/quic-v1")
		if err != nil {
			t.Fatalf("parse %s: %v", raw, err)
		}
		if !IsPublicMultiaddr(address) {
			t.Errorf("ordinary public IPv4 address %s was rejected", raw)
		}
	}
}

func TestIPv4PeerEndpointClassificationSeparatesOrdinaryFromSpecialRanges(t *testing.T) {
	cases := []struct {
		address string
		want    bool
	}{
		{"8.8.8.8", true},
		{"1.1.1.1", true},
		{"10.1.2.3", false},     // RFC 1918 private
		{"172.16.1.1", false},   // RFC 1918 private
		{"192.168.1.1", false},  // RFC 1918 private
		{"100.64.0.1", false},   // shared address space / CGN
		{"127.0.0.1", false},    // loopback
		{"169.254.1.1", false},  // link-local
		{"192.0.2.1", false},    // documentation
		{"198.18.0.1", false},   // benchmarking
		{"224.0.0.1", false},    // multicast
		{"240.0.0.1", false},    // reserved
		{"192.31.196.1", false}, // AS112 anycast
		{"192.52.193.1", false}, // AMT special-purpose block
		{"192.175.48.1", false}, // AS112 anycast
		{"192.0.0.170", false},  // NAT64/DNS64 discovery
		{"192.0.0.9", false},    // PCP anycast, not an ordinary peer host
		{"192.0.0.10", false},   // TURN anycast, not an ordinary peer host
	}
	for _, test := range cases {
		if got := IsPublicIPv4(netip.MustParseAddr(test.address)); got != test.want {
			t.Errorf("IsPublicIPv4(%s) = %t, want %t", test.address, got, test.want)
		}
	}
}
