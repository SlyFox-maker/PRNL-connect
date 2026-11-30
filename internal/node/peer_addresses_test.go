package node

import (
	"reflect"
	"testing"
	"time"

	ma "github.com/multiformats/go-multiaddr"
)

func TestPeerAddressDetailsAreSortedAndDoNotPromoteLocalHints(t *testing.T) {
	addrs := []ma.Multiaddr{
		ma.StringCast("/ip4/192.168.1.20/tcp/4001"),
		ma.StringCast("/ip4/1.1.1.1/udp/4001/quic-v1"),
		ma.StringCast("/ip4/127.0.0.1/tcp/4001"),
	}
	first := makePeerAddressDetails(nil, addrs, []string{addrs[1].String(), addrs[0].String()}, nil, "dht", time.Now())
	second := makePeerAddressDetails(nil, addrs, []string{addrs[0].String(), addrs[1].String()}, nil, "dht", time.Now())
	if !reflect.DeepEqual(first, second) {
		t.Fatalf("address ordering depends on source order:\n%+v\n%+v", first, second)
	}
	if len(first) != 3 || first[0].Address != addrs[1].String() || first[0].Status != "candidate · unverified" {
		t.Fatalf("global-looking address was not an explicitly unverified candidate: %+v", first)
	}
	if first[1].Status != "local hint · unverified" || first[2].Status != "local hint · unverified" {
		t.Fatalf("local endpoints were not demoted to local hints: %+v", first)
	}
}
