package node

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/libp2p/go-libp2p/core/crypto"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/libp2p/go-libp2p/p2p/protocol/holepunch"
)

func localTransportNode(t *testing.T, listen string, options Options) *Node {
	t.Helper()
	key, _, err := crypto.GenerateEd25519Key(nil)
	if err != nil {
		t.Fatal(err)
	}
	options.ListenAddresses = []string{listen}
	n, err := StartWithOptions(context.Background(), key, options)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = n.Close() })
	return n
}

func TestHolePunchDisabledAndTracerClassification(t *testing.T) {
	n := relayTestNode(t, Options{DisableHolePunching: true})
	if n.Snapshot().HolePunch.Enabled {
		t.Fatal("hole punching was not disabled")
	}
	if slices.Contains(n.host.Mux().Protocols(), holepunch.Protocol) {
		t.Fatal("disabled node registered DCUtR protocol")
	}
	monitor := newHolePunchMonitor(true, false, nil)
	remote := peer.ID("test-remote")
	monitor.Trace(&holepunch.Event{Remote: remote, Type: holepunch.DirectDialEvtT, Evt: &holepunch.DirectDialEvt{Success: true}})
	if monitor.snapshot().Successes != 0 {
		t.Fatal("direct dial was incorrectly classified as successful DCUtR")
	}
	monitor.Trace(&holepunch.Event{Remote: remote, Type: holepunch.StartHolePunchEvtT})
	monitor.Trace(&holepunch.Event{Remote: remote, Type: holepunch.HolePunchAttemptEvtT})
	monitor.Trace(&holepunch.Event{Remote: remote, Type: holepunch.EndHolePunchEvtT, Evt: &holepunch.EndHolePunchEvt{Success: false, Error: "dial rejected"}})
	if got := monitor.snapshot(); got.NegotiationsStarted != 1 || got.Attempts != 1 || got.Failures != 1 || got.Successes != 0 || got.DirectDialSuccesses != 1 {
		t.Fatalf("incorrect DCUtR counters: %+v", got)
	}
}

func TestHolePunchProtocolDiagnosticsDistinguishSetupAndCandidates(t *testing.T) {
	monitor := newHolePunchMonitor(true, false, nil)
	remote := peer.ID("test-remote")
	var eventKinds []string
	monitor.setReporter(func(kind string, _ peer.ID, _ error) { eventKinds = append(eventKinds, kind) })
	monitor.Trace(&holepunch.Event{Remote: remote, Type: holepunch.ProtocolErrorEvtT, Evt: &holepunch.ProtocolErrorEvt{Error: "rejecting hole punch request, as we don't have any public addresses"}})
	got := monitor.snapshot()
	if got.ProtocolErrors != 1 || got.SetupFailures != 1 || got.CandidateUnavailable != 1 || got.Attempts != 0 || got.Failures != 0 {
		t.Fatalf("protocol setup failure was misclassified: %+v", got)
	}
	if status := monitor.lastResult(remote); !strings.Contains(status, "candidate unavailable") {
		t.Fatalf("candidate failure is not explicit: %q", status)
	}
	if len(eventKinds) != 1 || eventKinds[0] != "hole-punch-candidate-unavailable" {
		t.Fatalf("unexpected event classification: %v", eventKinds)
	}

	other := peer.ID("direct-only-peer")
	monitor.noteDirectConnection(other)
	if status := monitor.lastResult(other); status != "Direct connection observed; DCUtR not confirmed" {
		t.Fatalf("ordinary direct connection was not distinguished: %q", status)
	}
}

func TestLocalDCUtRUpgradeThroughRelay(t *testing.T) {
	r := relayTestNode(t, Options{Relay: true})
	addr := r.ListenAddresses()[0]
	opts := Options{RelayDiagnostic: true, ForceRelay: addr, RelayOnlyPeer: r.PeerID(), HolePunchLocalTest: true}
	a := relayTestNode(t, opts)
	b := relayTestNode(t, opts)
	if !a.Snapshot().HolePunch.Enabled || !a.Snapshot().HolePunch.LocalTest {
		t.Fatal("local DCUtR service was not enabled")
	}
	if err := waitFor(5*time.Second, func() bool {
		return slices.Contains(a.host.Mux().Protocols(), holepunch.Protocol) && slices.Contains(b.host.Mux().Protocols(), holepunch.Protocol)
	}); err != nil {
		t.Fatal("local DCUtR handlers did not start")
	}
	if err := waitFor(10*time.Second, func() bool {
		return a.Snapshot().Relay.ForcedAddress != "" && b.Snapshot().Relay.ForcedAddress != ""
	}); err != nil {
		t.Fatal("relay reservations did not become available")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if !a.Connected(b.host.ID()) {
		if err := a.AddEntryPoint(ctx, b.Snapshot().Relay.ForcedAddress); err != nil {
			t.Fatalf("initial relay circuit: %v", err)
		}
	}
	if err := waitFor(10*time.Second, func() bool {
		return a.connectionCounts(b.host.ID()).direct > 0 && a.Snapshot().HolePunch.Successes+b.Snapshot().HolePunch.Successes > 0
	}); err != nil {
		t.Fatalf("DCUtR upgrade not confirmed: A=%+v B=%+v A links=%+v A events=%+v B events=%+v", a.Snapshot().HolePunch, b.Snapshot().HolePunch, a.connectionCounts(b.host.ID()), drainNodeEvents(a), drainNodeEvents(b))
	}
	// relayTestNode listens on TCP only. Require the upgraded path itself to be
	// TCP so this cannot pass on an unrelated QUIC or ordinary direct dial.
	var directTCP bool
	for _, conn := range a.host.Network().ConnsToPeer(b.host.ID()) {
		if conn.Stat().Limited || transportFor(conn.RemoteMultiaddr()) != "libp2p-tcp" {
			continue
		}
		directTCP = true
	}
	if !directTCP {
		t.Fatalf("DCUtR reported success without a direct TCP path: %+v", a.connectionCounts(b.host.ID()))
	}
	if _, err := a.Ping(ctx, b.host.ID()); err != nil {
		t.Fatalf("Ping after upgrade: %v", err)
	}
	state, err := a.ControlState(ctx, b.host.ID())
	if err != nil || state.PeerID != b.PeerID() {
		t.Fatalf("Control after upgrade: state=%+v err=%v", state, err)
	}
	message, err := a.SendChat(ctx, b.host.ID(), "TCP DCUtR direct path")
	if err != nil || message.Status != "delivered" {
		t.Fatalf("Chat over direct TCP DCUtR: message=%+v err=%v", message, err)
	}
	if err := waitFor(5*time.Second, func() bool {
		for _, route := range a.Snapshot().Routes {
			if route.Route.Destination == b.PeerID() && route.Status == "direct" {
				return true
			}
		}
		return false
	}); err != nil {
		t.Fatalf("direct route did not appear after upgrade: %+v", a.Snapshot().Routes)
	}
	if a.Snapshot().Relay.ForcedAddress == "" || b.Snapshot().Relay.ForcedAddress == "" {
		t.Fatal("relay reservation was lost during direct upgrade")
	}
	for _, conn := range a.host.Network().ConnsToPeer(b.host.ID()) {
		if transportFor(conn.RemoteMultiaddr()) != "libp2p-relay-v2" {
			if err := conn.Close(); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := waitFor(5*time.Second, func() bool { return a.connectionCounts(b.host.ID()).direct == 0 }); err != nil {
		t.Fatal("direct connection did not close")
	}
	if !a.Connected(b.host.ID()) {
		if err := a.Connect(ctx, b.host.ID()); err != nil {
			t.Fatalf("relay reconnection after direct loss: %v", err)
		}
	}
	if a.connectionCounts(b.host.ID()).relayed == 0 {
		t.Fatal("relay fallback was not available after direct loss")
	}
	if _, err := a.Ping(ctx, b.host.ID()); err != nil {
		t.Fatalf("Ping after relay fallback: %v", err)
	}
	message, err = b.SendChat(ctx, a.host.ID(), "TCP DCUtR relay fallback")
	if err != nil || message.Status != "delivered" {
		t.Fatalf("Chat over preserved Relay: message=%+v err=%v", message, err)
	}
}

func TestLocalDCUtRFailurePreservesRelay(t *testing.T) {
	r := relayTestNode(t, Options{Relay: true})
	addr := r.ListenAddresses()[0]
	a := relayTestNode(t, Options{RelayDiagnostic: true, ForceRelay: addr, RelayOnlyPeer: r.PeerID(), HolePunchLocalTest: true})
	b := relayTestNode(t, Options{RelayDiagnostic: true, ForceRelay: addr, RelayOnlyPeer: r.PeerID(), HolePunchLocalTest: true, BlockDirectPeer: a.PeerID()})
	if err := waitFor(10*time.Second, func() bool { return b.Snapshot().Relay.ForcedAddress != "" }); err != nil {
		t.Fatal("relay reservation was not obtained")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := a.AddEntryPoint(ctx, b.Snapshot().Relay.ForcedAddress); err != nil {
		t.Fatalf("initial relay circuit: %v", err)
	}
	if err := waitFor(10*time.Second, func() bool { return a.Snapshot().HolePunch.Failures+b.Snapshot().HolePunch.Failures > 0 }); err != nil {
		t.Fatal("no failed DCUtR attempt was reported")
	}
	if a.connectionCounts(b.host.ID()).direct != 0 || !a.Connected(b.host.ID()) || a.connectionCounts(b.host.ID()).relayed == 0 {
		t.Fatalf("failed DCUtR removed relay fallback: %+v", a.connectionCounts(b.host.ID()))
	}
	if _, err := a.Ping(ctx, b.host.ID()); err != nil {
		t.Fatalf("Ping over retained relay: %v", err)
	}
	message, err := a.SendChat(ctx, b.host.ID(), "TCP DCUtR failed; Relay retained")
	if err != nil || message.Status != "delivered" {
		t.Fatalf("Chat over retained Relay: message=%+v err=%v", message, err)
	}
}

func TestLocalQUICDCUtRUpgradeThroughRelay(t *testing.T) {
	listen := "/ip4/127.0.0.1/udp/0/quic-v1"
	r := localTransportNode(t, listen, Options{Relay: true})
	addr := r.ListenAddresses()[0]
	opts := Options{RelayDiagnostic: true, ForceRelay: addr, RelayOnlyPeer: r.PeerID(), HolePunchLocalTest: true}
	a := localTransportNode(t, listen, opts)
	b := localTransportNode(t, listen, opts)
	if err := waitFor(10*time.Second, func() bool { return a.Snapshot().Relay.ForcedAddress != "" && b.Snapshot().Relay.ForcedAddress != "" }); err != nil {
		t.Fatalf("QUIC relay reservation failed: A=%+v B=%+v", a.Snapshot().Relay, b.Snapshot().Relay)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := a.AddEntryPoint(ctx, b.Snapshot().Relay.ForcedAddress); err != nil {
		t.Fatalf("QUIC relay circuit: %v", err)
	}
	if err := waitFor(10*time.Second, func() bool {
		return a.connectionCounts(b.host.ID()).direct > 0 && a.Snapshot().HolePunch.Successes+b.Snapshot().HolePunch.Successes > 0
	}); err != nil {
		t.Fatalf("QUIC DCUtR upgrade not confirmed: A=%+v B=%+v A events=%+v B events=%+v", a.Snapshot().HolePunch, b.Snapshot().HolePunch, drainNodeEvents(a), drainNodeEvents(b))
	}
}
