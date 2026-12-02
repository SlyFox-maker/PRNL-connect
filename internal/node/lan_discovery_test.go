package node

import (
	"net/netip"
	"testing"
	"time"

	"github.com/libp2p/go-libp2p/core/crypto"
	"github.com/libp2p/go-libp2p/core/peer"
	ma "github.com/multiformats/go-multiaddr"
)

func TestLANDiscoveryFiltersToPrivateAddressesOnLocalSubnets(t *testing.T) {
	key, _, err := crypto.GenerateEd25519Key(nil)
	if err != nil {
		t.Fatal(err)
	}
	id, err := peer.IDFromPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	otherKey, _, err := crypto.GenerateEd25519Key(nil)
	if err != nil {
		t.Fatal(err)
	}
	otherID, err := peer.IDFromPrivateKey(otherKey)
	if err != nil {
		t.Fatal(err)
	}
	info := peer.AddrInfo{ID: id, Addrs: []ma.Multiaddr{
		ma.StringCast("/ip4/192.168.40.21/udp/42001/quic-v1"),
		ma.StringCast("/ip6/fd12:3456::22/tcp/42002"),
		ma.StringCast("/ip4/192.168.41.23/tcp/42003"),
		ma.StringCast("/ip4/8.8.8.8/udp/42004/quic-v1"),
		ma.StringCast("/ip4/127.0.0.1/tcp/42005"),
		ma.StringCast("/ip4/192.168.40.24/tcp/42006/p2p/" + otherID.String()),
		ma.StringCast("/ip4/192.168.40.25/udp/42007/udp"),
	}}
	prefixes := []netip.Prefix{netip.MustParsePrefix("192.168.40.0/24"), netip.MustParsePrefix("fd12:3456::/64")}
	got := filterLANPeerAddresses(info, prefixes)
	if len(got) != 2 || got[0].String() != "/ip4/192.168.40.21/udp/42001/quic-v1" || got[1].String() != "/ip6/fd12:3456::22/tcp/42002" {
		t.Fatalf("LAN address filter = %v, want only matching private TCP/QUIC endpoints", got)
	}
}

func TestLANDiscoveryRejectsPeersWithoutMatchingLocalSubnet(t *testing.T) {
	key, _, err := crypto.GenerateEd25519Key(nil)
	if err != nil {
		t.Fatal(err)
	}
	id, err := peer.IDFromPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	info := peer.AddrInfo{ID: id, Addrs: []ma.Multiaddr{ma.StringCast("/ip4/192.168.40.21/tcp/42001")}}
	if got := filterLANPeerAddresses(info, []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8")}); len(got) != 0 {
		t.Fatalf("address outside local subnet accepted: %v", got)
	}
}

func TestExpiredLANHintIsRemovedBeforeRecoveryDial(t *testing.T) {
	id := peer.ID("expired-lan-peer")
	now := time.Unix(1_800_000_000, 0)
	n := &Node{lanHints: map[peer.ID]lanRecoveryHint{
		id: {addresses: []ma.Multiaddr{ma.StringCast("/ip4/192.168.40.21/tcp/42001")}, expiresAt: now},
	}}
	if got := n.localLANAddresses(id, now); len(got) != 0 {
		t.Fatalf("expired LAN candidates remained eligible: %v", got)
	}
	if _, ok := n.lanHints[id]; ok {
		t.Fatal("expired LAN hint was not removed")
	}
}
