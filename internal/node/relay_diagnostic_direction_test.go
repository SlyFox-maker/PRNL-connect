package node

import (
	"context"
	"testing"
	"time"

	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/multiformats/go-multiaddr"
)

type diagnosticRemoteAddr struct {
	local  multiaddr.Multiaddr
	remote multiaddr.Multiaddr
}

func (a diagnosticRemoteAddr) LocalMultiaddr() multiaddr.Multiaddr  { return a.local }
func (a diagnosticRemoteAddr) RemoteMultiaddr() multiaddr.Multiaddr { return a.remote }

func TestRelayDiagnosticBlocksOnlySelectedOutboundDirect(t *testing.T) {
	target := peer.ID("target-peer")
	other := peer.ID("other-peer")
	direct := multiaddr.StringCast("/ip4/198.51.100.8/udp/4000/quic-v1")
	relay := multiaddr.StringCast("/ip4/198.51.100.9/tcp/4001/p2p-circuit")
	gater := &relayTestGater{blockedOutboundDirect: target}
	addrs := diagnosticRemoteAddr{local: multiaddr.StringCast("/ip4/192.0.2.2/udp/4000/quic-v1"), remote: direct}

	if gater.InterceptAddrDial(target, direct) {
		t.Fatal("selected outbound direct dial was not blocked")
	}
	if !gater.InterceptAddrDial(other, direct) {
		t.Fatal("outbound direct dial to another peer was blocked")
	}
	if !gater.InterceptSecured(network.DirInbound, target, addrs) {
		t.Fatal("inbound direct connection to selected peer was blocked")
	}
	if gater.InterceptSecured(network.DirOutbound, target, addrs) {
		t.Fatal("outbound direct connection passed the secured-connection gate")
	}
	addrs.remote = relay
	if !gater.InterceptSecured(network.DirOutbound, target, addrs) {
		t.Fatal("Relay circuit to selected peer was blocked")
	}
}

func TestRelayDiagnosticOutboundBlockPreservesInboundDirect(t *testing.T) {
	base := Options{
		RelayMode: "disabled", STUNMode: "disabled", PortMappingMode: "disabled",
		ExternalSTUN: ExternalSTUNPolicy{Mode: "disabled"}, DisableHolePunching: true,
	}
	a := relayTestNode(t, base)
	bOptions := base
	bOptions.RelayDiagnostic = true
	bOptions.BlockOutboundDirectPeer = a.PeerID()
	b := relayTestNode(t, bOptions)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := b.host.Connect(ctx, peer.AddrInfo{ID: a.host.ID(), Addrs: a.host.Addrs()}); err == nil {
		t.Fatal("selected peer's outbound direct dial unexpectedly succeeded")
	}

	ctxInbound, cancelInbound := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancelInbound()
	if err := a.host.Connect(ctxInbound, peer.AddrInfo{ID: b.host.ID(), Addrs: b.host.Addrs()}); err != nil {
		t.Fatalf("inbound direct connection was rejected by the outbound-only gate: %v", err)
	}

	for _, check := range []struct {
		name string
		node *Node
		peer peer.ID
		want network.Direction
	}{{name: "dialer", node: a, peer: b.host.ID(), want: network.DirOutbound}, {name: "receiver", node: b, peer: a.host.ID(), want: network.DirInbound}} {
		connections := check.node.host.Network().ConnsToPeer(check.peer)
		if len(connections) != 1 {
			t.Fatalf("%s has %d connections to the peer, want one direct path", check.name, len(connections))
		}
		if connections[0].Stat().Direction != check.want || transportFor(connections[0].RemoteMultiaddr()) == "libp2p-relay-v2" {
			t.Fatalf("%s path = direction %s, transport %s; want direct %s", check.name, connections[0].Stat().Direction, transportFor(connections[0].RemoteMultiaddr()), check.want)
		}
	}
}
