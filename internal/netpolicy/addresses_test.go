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
