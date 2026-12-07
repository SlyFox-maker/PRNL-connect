package node

import (
	"context"
	"fmt"
	ma "github.com/multiformats/go-multiaddr"
	"sync/atomic"
	"testing"
	"time"

	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/pornaul/pornaul/internal/coordination"
	"github.com/pornaul/pornaul/internal/invite"
)

func TestPeerAssistedGenesisUsesAuthenticatedCoordinator(t *testing.T) {
	for _, blockedSide := range []string{"B", "C"} {
		t.Run(blockedSide, func(t *testing.T) {
			setTestConfigRootForGenesis(t)
			ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
			defer cancel()
			ka, _ := newInteractiveNodeKey(t)
			kb, idb := newInteractiveNodeKey(t)
			kc, idc := newInteractiveNodeKey(t)
			opts := Options{ListenAddresses: []string{"/ip4/127.0.0.1/udp/0/quic-v1"}, PortMappingMode: "disabled", RelayDiagnostic: true, STUNMode: "disabled", RelayMode: "disabled", DisableHolePunching: true}
			a, err := StartWithOptions(ctx, ka, opts)
			if err != nil {
				t.Fatal(err)
			}
			defer a.Close()
			// Arrange the permitted dialer's lexical ID as simultaneous-server.
			if (idb.String() < idc.String()) != (blockedSide == "B") {
				kb, kc = kc, kb
				idb, idc = idc, idb
			}
			if blockedSide == "B" {
				opts.testConnectionGater = &asymmetricGenesisGater{blocked: idc}
			} else {
				opts.BlockDirectPeer = idc.String()
			}
			b, err := StartWithOptions(ctx, kb, opts)
			if err != nil {
				t.Fatal(err)
			}
			defer b.Close()
			opts.testConnectionGater = nil
			opts.BlockDirectPeer = ""
			if blockedSide == "C" {
				opts.testConnectionGater = &asymmetricGenesisGater{blocked: idb}
			} else {
				opts.BlockDirectPeer = idb.String()
			}
			c, err := StartWithOptions(ctx, kc, opts)
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			if len(b.host.Peerstore().Addrs(idc)) != 0 || len(c.host.Peerstore().Addrs(idb)) != 0 {
				t.Fatal("endpoints knew each other at startup")
			}
			// Hold automatic Recovery while establishing the intended hub topology.
			for _, pair := range []struct {
				n  *Node
				id peer.ID
			}{{b, idc}, {c, idb}} {
				pair.n.recoveryMu.Lock()
				pair.n.retries[pair.id] = retryState{next: time.Now().Add(time.Minute)}
				pair.n.recoveryMu.Unlock()
				// Hold automatic recovery independently of network-change timer
				// acceleration until the explicit introduction is requested.
				pair.n.interactiveMu.Lock()
				pair.n.interactiveSessions["fixture-hold"] = &interactiveSessionEntry{view: invite.InteractiveSession{PeerID: pair.id.String()}, v3: &interactiveV3Session{checksRunning: true}}
				pair.n.interactiveMu.Unlock()
			}
			for _, endpoint := range []*Node{b, c} {
				if err := endpoint.host.Connect(ctx, peer.AddrInfo{ID: a.host.ID(), Addrs: a.host.Addrs()}); err != nil {
					t.Fatal(err)
				}
			}
			if err := waitFor(5*time.Second, func() bool {
				_, okb := b.control.RemoteState(a.host.ID())
				_, okc := c.control.RemoteState(a.host.ID())
				return okb && okc
			}); err != nil {
				t.Fatal(err)
			}
			listenersB, listenersC := fmt.Sprint(b.stunLocalSockets), fmt.Sprint(c.stunLocalSockets)
			// Make an explicit authorized request by Peer ID with no reusable target
			// address. Candidate exchange must use A, not an Invite or another parser.
			b.host.Peerstore().ClearAddrs(idc)
			b.registry.mu.Lock()
			delete(b.registry.peers, idc.String())
			b.registry.mu.Unlock()
			if b.Connected(idc) {
				t.Fatal("unexpected endpoint connection before introduction")
			}
			requester, target := b, c
			if blockedSide == "C" {
				requester, target = c, b
			}
			if err := requester.Connect(ctx, target.host.ID()); err != nil {
				t.Fatalf("introduction: %v sessions=%+v", err, requester.coordination.Snapshot())
			}
			var session coordination.Session
			for _, candidate := range requester.coordination.Snapshot() {
				if candidate.State == coordination.StateConnected {
					session = candidate
				}
			}
			if session.State != coordination.StateConnected || !b.Connected(idc) || !c.Connected(idb) {
				t.Fatalf("not authenticated direct: %+v", session)
			}
			for _, endpoint := range []*Node{b, c} {
				endpoint.interactiveMu.Lock()
				delete(endpoint.interactiveSessions, "fixture-hold")
				endpoint.interactiveMu.Unlock()
			}
			if fmt.Sprint(b.stunLocalSockets) != listenersB || fmt.Sprint(c.stunLocalSockets) != listenersC {
				t.Fatal("coordination allocated a new listener")
			}
			for _, pair := range [][2]*Node{{b, c}, {c, b}} {
				for _, conn := range pair[0].host.Network().ConnsToPeer(pair[1].host.ID()) {
					local := conn.LocalMultiaddr().Decapsulate(ma.StringCast("/quic-v1")).String()
					matched := false
					for _, socket := range pair[0].stunLocalSockets {
						if socket == local {
							matched = true
						}
					}
					if !matched {
						t.Fatal("new peer did not use the existing shared UDP listener")
					}
				}
			}
			// Duplicate explicit requests use the existing transport.
			if err := b.Connect(ctx, idc); err != nil {
				t.Fatal(err)
			}
			if err := a.Close(); err != nil {
				t.Fatal(err)
			}
			for _, pair := range [][2]*Node{{b, c}, {c, b}} {
				if err := pair[0].verifyControlAndPing(ctx, pair[1].host.ID()); err != nil {
					t.Fatal(err)
				}
				msg, err := pair[0].SendChat(ctx, pair[1].host.ID(), "independent after introduction")
				if err != nil || msg.Status != "delivered" {
					t.Fatalf("Chat: %s %v", msg.Status, err)
				}
			}
		})
	}
}

func TestPeerAssistedGenesisDiscardsCachedSocketGeneration(t *testing.T) {
	setTestConfigRootForGenesis(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	key, _ := newInteractiveNodeKey(t)
	n, err := StartWithOptions(ctx, key, Options{ListenAddresses: []string{"/ip4/127.0.0.1/udp/0/quic-v1"}, PortMappingMode: "disabled", RelayDiagnostic: true, STUNMode: "disabled", RelayMode: "disabled", DisableHolePunching: true})
	if err != nil {
		t.Fatal(err)
	}
	defer n.Close()
	old, err := coordination.AddressCandidate(n.host.ID(), ma.StringCast("/ip4/8.8.8.8/udp/31000"), coordination.SourceObserved, 60, "old-socket", 99, false)
	if err != nil {
		t.Fatal(err)
	}
	old.NetworkGeneration = 99
	if err := n.coordCandidates.ReplaceWithPolicy(n.host.ID(), []coordination.Candidate{old}, time.Now(), n.coordinationCandidatePolicy()); err != nil {
		t.Fatal(err)
	}
	for _, candidate := range n.localCoordinationCandidates(ctx, n.host.ID()) {
		if candidate.SocketGeneration == 99 || candidate.SocketID == "old-socket" || candidate.NetworkGeneration == 99 {
			t.Fatal("stale cached endpoint was reused")
		}
	}
	cancelled, stop := context.WithCancel(ctx)
	stop()
	_, target := newInteractiveNodeKey(t)
	before := len(n.coordination.Snapshot())
	if err := n.Connect(cancelled, target); err == nil {
		t.Fatal("cancelled request succeeded")
	}
	if len(n.coordination.Snapshot()) != before {
		t.Fatal("cancelled request created introduction")
	}
}

type genesisDirectDenyGater struct {
	recoveryAddressPolicy
	target peer.ID
	denied atomic.Int32
}

func (g *genesisDirectDenyGater) InterceptAddrDial(id peer.ID, addr ma.Multiaddr) bool {
	if id == g.target && transportFor(addr) != "libp2p-relay-v2" {
		g.denied.Add(1)
		return false
	}
	return true
}
func TestPeerAssistedGenesisRetainsRelayFallback(t *testing.T) {
	setTestConfigRootForGenesis(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	ka, _ := newInteractiveNodeKey(t)
	kb, idb := newInteractiveNodeKey(t)
	kc, idc := newInteractiveNodeKey(t)
	opts := Options{ListenAddresses: []string{"/ip4/127.0.0.1/tcp/0"}, PortMappingMode: "disabled", RelayDiagnostic: true, STUNMode: "disabled", RelayMode: "enabled", Relay: true, DisableHolePunching: true}
	a, err := StartWithOptions(ctx, ka, opts)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	opts.Relay = false
	opts.RelayMode = "disabled"
	opts.ForceRelay = a.ListenAddresses()[0]
	opts.RelayOnlyPeer = a.PeerID()
	gate := &genesisDirectDenyGater{target: idc}
	opts.testConnectionGater = gate
	b, err := StartWithOptions(ctx, kb, opts)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	opts.testConnectionGater = &genesisDirectDenyGater{target: idb}
	c, err := StartWithOptions(ctx, kc, opts)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if err := waitFor(10*time.Second, func() bool { return c.Snapshot().Relay.ForcedAddress != "" }); err != nil {
		t.Fatal(err)
	}
	// Model already-received, local diagnostic hints, not public gossip.
	circuit, err := ma.NewMultiaddr(c.Snapshot().Relay.ForcedAddress)
	if err != nil {
		t.Fatal(err)
	}
	info, err := peer.AddrInfoFromP2pAddr(circuit)
	if err != nil {
		t.Fatal(err)
	}
	if err := b.host.Connect(network.WithForceDirectDial(ctx, "test direct denial"), peer.AddrInfo{ID: idc, Addrs: c.host.Addrs()}); err == nil {
		t.Fatal("direct denial did not apply")
	}
	b.host.Peerstore().AddAddrs(idc, info.Addrs, time.Minute)
	if err := b.Connect(ctx, idc); err != nil {
		t.Fatal(err)
	}
	if b.connectionType(idc) != "Relayed" || b.connectionCounts(idc).direct != 0 {
		t.Fatal("expected refused direct plus retained relay transport")
	}
	if err := b.verifyControlAndPing(ctx, idc); err != nil {
		t.Fatal(err)
	}
	msg, err := b.SendChat(ctx, idc, "relay fallback ACK")
	if err != nil || msg.Status != "delivered" {
		t.Fatalf("relay Chat: %s %v", msg.Status, err)
	}
}
