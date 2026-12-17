package node

import (
	"context"
	"fmt"
	"net"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/libp2p/go-libp2p/core/crypto"
	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/pornaul/pornaul/internal/chat"
)

func TestChatProtocolThroughRelayCircuit(t *testing.T) {
	relayNode := relayTestNode(t, Options{Relay: true, DisableHolePunching: true})
	relayAddress := relayNode.ListenAddresses()[0]
	options := Options{RelayDiagnostic: true, ForceRelay: relayAddress, RelayOnlyPeer: relayNode.host.ID().String(), DisableHolePunching: true}
	a := relayTestNode(t, options)
	c := relayTestNode(t, options)
	if err := waitFor(12*time.Second, func() bool { return a.Snapshot().Relay.ForcedAddress != "" && c.Snapshot().Relay.ForcedAddress != "" }); err != nil {
		t.Fatalf("relay reservations were not established: A=%+v C=%+v relay=%+v", a.Snapshot().Relay, c.Snapshot().Relay, relayNode.Snapshot().Relay)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	if err := a.AddEntryPoint(ctx, c.Snapshot().Relay.ForcedAddress); err != nil {
		t.Fatalf("connect A to C through Relay: %v", err)
	}
	if a.connectionType(c.host.ID()) != "Relayed" || c.connectionType(a.host.ID()) != "Relayed" {
		t.Fatalf("chat endpoints are not connected exclusively through Relay: A=%s C=%s", a.connectionType(c.host.ID()), c.connectionType(a.host.ID()))
	}
	for _, current := range []*Node{a, c} {
		remote := c.host.ID()
		if current == c {
			remote = a.host.ID()
		}
		for _, conn := range current.host.Network().ConnsToPeer(remote) {
			if transportFor(conn.RemoteMultiaddr()) != "libp2p-relay-v2" {
				t.Fatal("unexpected direct endpoint connection in relay-only chat test")
			}
		}
	}
	if _, err := a.Ping(ctx, c.host.ID()); err != nil {
		t.Fatalf("Ping over relay circuit: %v", err)
	}
	state, err := a.ControlState(ctx, c.host.ID())
	if err != nil || state.PeerID != c.PeerID() {
		t.Fatalf("Control Protocol over relay: state=%+v err=%v", state, err)
	}
	payload := "Relay payload · Привет · Hola · hello"
	message, err := a.SendChat(ctx, c.host.ID(), payload)
	if err != nil || message.Status != "delivered" {
		t.Fatalf("relay chat send: message=%+v err=%v", message, err)
	}
	history := c.ChatHistory(a.host.ID())
	if len(history) != 1 || history[0].Payload != payload || history[0].PeerID != a.PeerID() {
		t.Fatalf("relay recipient history mismatch: %+v", history)
	}
	reply, err := c.SendChat(ctx, a.host.ID(), "Acknowledged over Relay · 回复")
	if err != nil || reply.Status != "delivered" {
		t.Fatalf("relay chat reply: %+v err=%v", reply, err)
	}
	if got := a.ChatHistory(c.host.ID()); len(got) != 2 || got[1].Payload != "Acknowledged over Relay · 回复" {
		t.Fatalf("relay reply missing: %+v", got)
	}
	if got := relayNode.ChatHistory(a.host.ID()); len(got) != 0 {
		t.Fatalf("relay service terminated a Chat stream and saw application data: %+v", got)
	}
	if got := relayNode.ChatHistory(c.host.ID()); len(got) != 0 {
		t.Fatalf("relay service terminated a Chat stream and saw application data: %+v", got)
	}
	if !slices.Contains(state.ControlProtocols, string(chat.ProtocolID)) {
		t.Fatalf("remote control declaration does not advertise Chat Protocol: %v", state.ControlProtocols)
	}
}

func TestChatIdentitySurvivesCoreRestartAndRecovery(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	keyA, _, err := crypto.GenerateEd25519Key(nil)
	if err != nil {
		t.Fatal(err)
	}
	keyB, _, err := crypto.GenerateEd25519Key(nil)
	if err != nil {
		t.Fatal(err)
	}
	portA := reserveTestTCPPort(t)
	portB := reserveTestTCPPort(t)
	registryA := t.TempDir() + "/network-state.json"
	registryB := t.TempDir() + "/network-state.json"
	start := func(key crypto.PrivKey, port int, registry string) *Node {
		n, err := StartWithOptions(context.Background(), key, Options{ListenAddresses: []string{fmt.Sprintf("/ip4/127.0.0.1/tcp/%d", port)}, RegistryPath: registry, DisableHolePunching: true, STUNMode: "disabled"})
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	a := start(keyA, portA, registryA)
	b := start(keyB, portB, registryB)
	defer a.Close()
	defer func() {
		if b != nil {
			_ = b.Close()
		}
	}()
	aID, bID := a.host.ID(), b.host.ID()
	if err := a.AddEntryPoint(ctx, b.ListenAddresses()[0]); err != nil {
		_ = b.Close()
		_ = a.Close()
		t.Fatalf("initial connect: %v", err)
	}
	if message, err := a.SendChat(ctx, bID, "before restart"); err != nil || message.Status != "delivered" {
		_ = b.Close()
		_ = a.Close()
		t.Fatalf("initial chat: %+v %v", message, err)
	}
	if err := b.Close(); err != nil {
		_ = a.Close()
		t.Fatal(err)
	}
	b = start(keyB, portB, registryB)
	if b.host.ID() != bID {
		t.Fatalf("identity changed after restart: %s != %s", b.host.ID(), bID)
	}
	if err := waitFor(20*time.Second, func() bool { return b.Connected(aID) }); err != nil {
		t.Fatalf("existing Recovery did not reconnect same-identity peer: %v · %+v", err, b.Snapshot().Recovery)
	}
	message, err := b.SendChat(ctx, aID, "after recovery")
	if err != nil || message.Status != "delivered" {
		t.Fatalf("chat after Recovery: %+v %v", message, err)
	}
	if history := a.ChatHistory(bID); len(history) != 2 || history[1].Payload != "after recovery" {
		t.Fatalf("post-recovery message missing: %+v", history)
	}
	if a.host.ID() != peer.ID(aID) {
		t.Fatal("local identity changed unexpectedly")
	}
}

func TestPingNoDialRefusesDisconnectedPeerWithoutStartingConnection(t *testing.T) {
	localKey, _, err := crypto.GenerateEd25519Key(nil)
	if err != nil {
		t.Fatal(err)
	}
	remoteKey, _, err := crypto.GenerateEd25519Key(nil)
	if err != nil {
		t.Fatal(err)
	}
	remoteID, err := peer.IDFromPrivateKey(remoteKey)
	if err != nil {
		t.Fatal(err)
	}
	local, err := StartWithOptions(context.Background(), localKey, Options{
		ListenAddresses: []string{"/ip4/127.0.0.1/tcp/0"}, STUNMode: "disabled", RelayMode: "disabled", DisableHolePunching: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer local.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, err = local.Ping(network.WithNoDial(ctx, "Connectivity Lab test"), remoteID)
	if err == nil || !strings.Contains(err.Error(), "without dialing") {
		t.Fatalf("Ping without a live connection was not rejected by the no-dial guard: %v", err)
	}
	if local.Connected(remoteID) {
		t.Fatal("no-dial Ping established a new connection")
	}
}

func reserveTestTCPPort(t *testing.T) int {
	t.Helper()
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := listener.Addr().(*net.TCPAddr).Port
	if err := listener.Close(); err != nil {
		t.Fatal(err)
	}
	return port
}
