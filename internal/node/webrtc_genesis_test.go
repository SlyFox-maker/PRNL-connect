package node

import (
	"context"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"github.com/libp2p/go-libp2p/core/peer"
	ma "github.com/multiformats/go-multiaddr"
	"github.com/pornaul/pornaul/internal/coordination"
	"github.com/pornaul/pornaul/internal/invite"
)

// This test exercises the production libp2p WebRTC Direct transport through
// the ordinary signed Invite v6.1 lifecycle. Loopback is allowed only through
// RelayDiagnostic and is not evidence of NAT traversal.
type webrtcGenesisGater struct {
	recoveryAddressPolicy
	target peer.ID
	denied atomic.Int32
}

func (g *webrtcGenesisGater) InterceptAddrDial(id peer.ID, address ma.Multiaddr) bool {
	if id == g.target && transportFor(address) == "libp2p-quic-v1" {
		g.denied.Add(1)
		return false
	}
	return true
}

type webrtcCoordinatorGater struct {
	recoveryAddressPolicy
	target  peer.ID
	allowed atomic.Bool
	denied  atomic.Int32
}

func (g *webrtcCoordinatorGater) InterceptAddrDial(id peer.ID, address ma.Multiaddr) bool {
	if id != g.target {
		return true
	}
	if !g.allowed.Load() || transportFor(address) == "libp2p-quic-v1" {
		g.denied.Add(1)
		return false
	}
	return true
}

func testConnectionPaths(n *Node, id peer.ID) string {
	var paths []string
	for _, connection := range n.host.Network().ConnsToPeer(id) {
		paths = append(paths, fmt.Sprintf("%s/%s/local=%s/remote=%s", connection.Stat().Direction, connectionTransport(connection), connection.LocalMultiaddr(), connection.RemoteMultiaddr()))
	}
	return fmt.Sprint(paths)
}

func TestInteractiveV61WebRTCDirectGenesisUsesHostAndProofLifecycle(t *testing.T) {
	setTestConfigRootForGenesis(t)
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	keyA, idA := newInteractiveNodeKey(t)
	keyB, idB := newInteractiveNodeKey(t)
	listen := []string{"/ip4/127.0.0.1/udp/0/quic-v1", "/ip4/127.0.0.1/udp/0/webrtc-direct"}
	gateA, gateB := &webrtcGenesisGater{target: idB}, &webrtcGenesisGater{target: idA}
	options := Options{ListenAddresses: listen, PortMappingMode: "disabled", RelayDiagnostic: true,
		STUNMode: "disabled", ExternalSTUN: ExternalSTUNPolicy{Mode: "disabled"}, RelayMode: "disabled",
		DisableHolePunching: true, testConnectionGater: gateA}
	a, err := StartWithOptions(ctx, keyA, options)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = a.Close() })
	options.testConnectionGater = gateB
	b, err := StartWithOptions(ctx, keyB, options)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = b.Close() })
	if err := waitFor(10*time.Second, func() bool {
		return a.currentNetworkGeneration(a.wallNow()) != 0 && b.currentNetworkGeneration(b.wallNow()) != 0
	}); err != nil {
		t.Fatalf("network monitor did not become ready: %v", err)
	}

	inviteURI, inviter, err := a.CreateInteractiveInviteV6(ctx)
	if err != nil {
		t.Fatal(err)
	}
	outer, err := invite.ParseInteractiveInviteV6URI(inviteURI)
	if err != nil || outer.Profile == nil || outer.Profile.SchemaVersion != invite.ConnectivityProfileV61SchemaWebRTC || len(outer.Profile.WebRTCDirectCandidates) == 0 {
		t.Fatalf("Invite v6.1 did not carry its signed diagnostic WebRTC endpoint: err=%v profile=%+v", err, outer.Profile)
	}
	acceptURI, responder, err := b.AcceptInteractiveInviteV6(ctx, inviteURI, idA)
	if err != nil {
		t.Fatal(err)
	}
	answer, err := invite.ParseInteractiveAcceptV6URI(acceptURI)
	if err != nil || answer.Profile == nil || len(answer.Profile.WebRTCDirectCandidates) == 0 {
		t.Fatalf("Accept v6.1 did not carry its signed diagnostic WebRTC endpoint: err=%v", err)
	}
	if _, err := a.ConnectInteractiveInviteV6(ctx, acceptURI, idB); err != nil {
		t.Fatal(err)
	}
	if err := waitFor(30*time.Second, func() bool {
		return a.interactiveSession(inviter.ID).State == "session authenticated" &&
			b.interactiveSession(responder.ID).State == "proof response sent · peer receipt unknown" &&
			a.hasInteractiveTransport(idB, "libp2p-webrtc-direct")
	}); err != nil {
		t.Fatalf("v6.1 did not authenticate over WebRTC Direct and complete target proof: A=%+v B=%+v transports=%v/%v QUIC-denials=%d/%d: %v",
			a.interactiveSession(inviter.ID), b.interactiveSession(responder.ID), interactiveConnectedTransport(a, idB.String()),
			interactiveConnectedTransport(b, idA.String()), gateA.denied.Load(), gateB.denied.Load(), err)
	}
	if gateA.denied.Load() == 0 || gateB.denied.Load() == 0 {
		t.Fatal("test did not block the preferred QUIC route on both peers")
	}
	if _, err := a.Ping(ctx, idB); err != nil {
		t.Fatalf("Control/Ping over WebRTC Direct: %v", err)
	}
	if _, err := b.Ping(ctx, idA); err != nil {
		t.Fatalf("reverse Control/Ping over WebRTC Direct: %v", err)
	}
	for _, pair := range []struct {
		from *Node
		to   peer.ID
		text string
	}{{a, idB, "v6.1 WebRTC Direct A to B"}, {b, idA, "v6.1 WebRTC Direct B to A"}} {
		message, err := pair.from.SendChat(ctx, pair.to, pair.text)
		if err != nil || message.Status != "delivered" {
			t.Fatalf("Chat over authenticated WebRTC Direct: message=%+v err=%v", message, err)
		}
	}
}

// The temporary coordinator carries only the existing signed, one-use v2
// grant/wakeup. The WebRTC Direct target path is established by the two
// session-bound v6.1 endpoint claims and remains authenticated on the same
// Host after the coordinator disappears.
func TestInteractiveV61WebRTCDirectSurvivesTemporaryCoordinatorLoss(t *testing.T) {
	setTestConfigRootForGenesis(t)
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	keyA, idA := newInteractiveNodeKey(t)
	keyB, idB := newInteractiveNodeKey(t)
	keyC, _ := newInteractiveNodeKey(t)
	listen := []string{"/ip4/127.0.0.1/udp/0/quic-v1", "/ip4/127.0.0.1/udp/0/webrtc-direct"}
	gateA, gateB := &webrtcCoordinatorGater{target: idB}, &webrtcCoordinatorGater{target: idA}
	base := Options{ListenAddresses: listen, PortMappingMode: "disabled", RelayDiagnostic: true,
		STUNMode: "disabled", ExternalSTUN: ExternalSTUNPolicy{Mode: "disabled"}, RelayMode: "disabled",
		DisableHolePunching: true}
	options := base
	options.testConnectionGater = gateA
	a, err := StartWithOptions(ctx, keyA, options)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = a.Close() })
	options = base
	options.testConnectionGater = gateB
	b, err := StartWithOptions(ctx, keyB, options)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = b.Close() })
	options = Options{ListenAddresses: []string{"/ip4/127.0.0.1/udp/0/quic-v1"},
		PortMappingMode: "disabled", RelayMode: "disabled", STUNMode: "disabled", DisableHolePunching: true, CoordinationService: true}
	c, err := StartWithOptions(ctx, keyC, options)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	for _, node := range []*Node{a, b, c} {
		if err := waitFor(10*time.Second, func() bool { return node.currentNetworkGeneration(node.wallNow()) != 0 }); err != nil {
			t.Fatalf("network monitor did not become ready: %v", err)
		}
	}
	installV4CoordinatorFixtureService(t, c)
	for _, pair := range []struct{ local, remote *Node }{{a, c}, {b, c}} {
		if err := pair.local.host.Connect(ctx, peer.AddrInfo{ID: pair.remote.host.ID(), Addrs: pair.remote.host.Addrs()}); err != nil {
			t.Fatalf("connect target to temporary authenticated coordinator: %v", err)
		}
	}
	if err := waitFor(5*time.Second, func() bool {
		state, ok := a.CachedControlState(c.host.ID())
		return ok && controlSupportsV4Coordination(state)
	}); err != nil {
		t.Fatalf("temporary peer did not advertise its explicit v2 coordination service: %v", err)
	}
	if err := b.coordinationV2.Close(); err != nil {
		t.Fatal(err)
	}
	grantService, err := coordination.NewV2Service(b.ctx, b.host, b.host.Peerstore().PrivKey(idB), coordination.V2ServiceOptions{
		ConnectCoordinator: b.connectV4Coordinator,
		ValidateGrant:      b.validateV4Grant,
		HandleGrant: func(ctx context.Context, coordinator peer.ID, grant coordination.GrantV2) error {
			if coordinator != c.host.ID() {
				return fmt.Errorf("unexpected coordinator identity")
			}
			// Release the controlled address gate only after the signed grant
			// passed the existing session, identity, and replay checks.
			gateA.allowed.Store(true)
			gateB.allowed.Store(true)
			return b.receiveV4Grant(ctx, coordinator, grant)
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	b.coordinationV2 = grantService

	inviteURI, inviter, err := a.CreateInteractiveInviteV6(ctx)
	if err != nil {
		t.Fatal(err)
	}
	outer, err := invite.ParseInteractiveInviteV6URI(inviteURI)
	if err != nil || len(outer.Profile.WebRTCDirectCandidates) == 0 {
		t.Fatalf("signed v6.1 WebRTC candidate was unavailable: %v", err)
	}
	coreV5, err := invite.ParseInteractiveInviteV5URI(outer.CoreInviteURI)
	if err != nil {
		t.Fatalf("v6.1 wrapped v5 Invite was invalid: %v", err)
	}
	coreInvite, err := invite.ParseInteractiveInviteV4URI(coreV5.CoreInviteURI)
	if err != nil || len(coreInvite.Coordinators) != 1 || coreInvite.Coordinators[0].Coordinator != c.host.ID().String() {
		t.Fatalf("v6.1 did not preserve the bounded temporary-coordinator entry: err=%v entries=%d", err, len(coreInvite.Coordinators))
	}
	gateA.allowed.Store(false)
	gateB.allowed.Store(false)
	acceptURI, responder, err := b.AcceptInteractiveInviteV6(ctx, inviteURI, idA)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.ConnectInteractiveInviteV6(ctx, acceptURI, idB); err != nil {
		t.Fatal(err)
	}
	if err := waitFor(30*time.Second, func() bool {
		return gateA.allowed.Load() && gateB.allowed.Load() && a.Connected(idB) && b.Connected(idA) &&
			a.interactiveSession(inviter.ID).State == "session authenticated" &&
			b.interactiveSession(responder.ID).State == "proof response sent · peer receipt unknown" &&
			a.hasInteractiveTransport(idB, "libp2p-webrtc-direct") && b.hasInteractiveTransport(idA, "libp2p-webrtc-direct")
	}); err != nil {
		t.Fatalf("temporary coordinator did not wake the authenticated WebRTC Direct lifecycle: A=%+v B=%+v connected=%t/%t transport=%t/%t paths=%s gates=%t/%t denials=%d/%d: %v",
			a.interactiveSession(inviter.ID), b.interactiveSession(responder.ID), a.Connected(idB), b.Connected(idA),
			a.hasInteractiveTransport(idB, "libp2p-webrtc-direct"), b.hasInteractiveTransport(idA, "libp2p-webrtc-direct"),
			testConnectionPaths(b, idA), gateA.allowed.Load(), gateB.allowed.Load(), gateA.denied.Load(), gateB.denied.Load(), err)
	}
	if !gateA.allowed.Load() || !gateB.allowed.Load() {
		t.Fatal("WebRTC Direct succeeded before the authenticated coordinator grant opened the controlled path")
	}
	if gateA.denied.Load() == 0 || gateB.denied.Load() == 0 {
		t.Fatal("controlled initial target failures were not observed before coordinator grant")
	}
	if err := c.Close(); err != nil {
		t.Fatalf("disconnect temporary coordinator: %v", err)
	}
	if err := waitFor(3*time.Second, func() bool { return !a.Connected(c.host.ID()) && !b.Connected(c.host.ID()) }); err != nil {
		t.Fatalf("temporary coordinator connection did not close: %v", err)
	}
	if !a.Connected(idB) || !b.Connected(idA) || !a.hasInteractiveTransport(idB, "libp2p-webrtc-direct") || !b.hasInteractiveTransport(idA, "libp2p-webrtc-direct") {
		t.Fatalf("authenticated WebRTC Direct target path depended on the coordinator after grant: paths A=%s B=%s", testConnectionPaths(a, idB), testConnectionPaths(b, idA))
	}
	if _, err := a.Ping(ctx, idB); err != nil {
		t.Fatalf("Control/Ping after coordinator loss: %v", err)
	}
	if message, err := b.SendChat(ctx, idA, "WebRTC Direct survives coordinator loss"); err != nil || message.Status != "delivered" {
		t.Fatalf("Chat after coordinator loss: message=%+v err=%v", message, err)
	}
}

func TestRecoveryReconnectsOverWebRTCDirectWhenQUICIsUnavailable(t *testing.T) {
	setTestConfigRootForGenesis(t)
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	keyA, _ := newInteractiveNodeKey(t)
	keyB, idB := newInteractiveNodeKey(t)
	listen := []string{"/ip4/127.0.0.1/udp/0/webrtc-direct"}
	gater := &webrtcGenesisGater{target: idB}
	base := Options{ListenAddresses: listen, PortMappingMode: "disabled", RelayDiagnostic: true,
		STUNMode: "disabled", ExternalSTUN: ExternalSTUNPolicy{Mode: "disabled"}, RelayMode: "disabled",
		DisableHolePunching: true}
	localOptions := base
	localOptions.testConnectionGater = gater
	local, err := StartWithOptions(ctx, keyA, localOptions)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = local.Close() })
	remote, err := StartWithOptions(ctx, keyB, base)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = remote.Close() })

	addresses := make([]string, 0, len(remote.host.Addrs()))
	for _, address := range remote.host.Addrs() {
		if _, err := address.ValueForProtocol(ma.P_WEBRTC_DIRECT); err != nil {
			continue
		}
		addresses = append(addresses, address.String()+"/p2p/"+idB.String())
	}
	if len(addresses) == 0 {
		t.Fatal("remote Host did not expose its WebRTC Direct recovery address")
	}
	local.registry.setManualEntry(idB.String(), addresses, time.Now())
	local.wakeRecovery()
	if err := waitFor(20*time.Second, func() bool {
		return local.Connected(idB) && local.hasInteractiveTransport(idB, "libp2p-webrtc-direct")
	}); err != nil {
		t.Fatalf("Recovery did not authenticate over WebRTC Direct with QUIC unavailable: recovery=%+v paths=%s QUIC-denials=%d: %v",
			local.Snapshot().Recovery, testConnectionPaths(local, idB), gater.denied.Load(), err)
	}
	if gater.denied.Load() != 0 {
		t.Fatal("Recovery unexpectedly attempted QUIC despite a WebRTC-only recovery hint")
	}
	if _, err := local.Ping(ctx, idB); err != nil {
		t.Fatalf("Control/Ping over recovered WebRTC Direct path: %v", err)
	}
}
