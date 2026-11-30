package node

import (
	"context"
	"slices"
	"testing"
	"time"

	libp2p "github.com/libp2p/go-libp2p"
	"github.com/libp2p/go-libp2p/core/host"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/libp2p/go-libp2p/p2p/protocol/circuitv2/client"
	"github.com/libp2p/go-libp2p/p2p/protocol/ping"
	"github.com/multiformats/go-multiaddr"
)

func TestAutoRelayPolicyRequiresConfirmedReachabilityDemandAndHeadroom(t *testing.T) {
	reach := ReachabilitySnapshot{Global: "public", Current: true}
	resources := RelayResourceSnapshot{Available: true, MemoryLimit: 100, ConnectionLimit: 100, StreamLimit: 100}
	limits := DefaultRelayLimits()
	if !relayPolicyEligible(reach, true, resources, limits, 1, 0) {
		t.Fatal("eligible public node was rejected")
	}
	if !relayPolicyEligible(ReachabilitySnapshot{Global: "public", Current: true, IPv4: "unreachable"}, true, resources, limits, 1, 0) {
		t.Fatal("an unreachable v2 UDP address incorrectly overruled separate positive global reachability")
	}
	for _, check := range []struct {
		name                    string
		reach                   ReachabilitySnapshot
		public                  bool
		resources               RelayResourceSnapshot
		connected, alternatives int
	}{
		{"unknown reachability", ReachabilitySnapshot{Global: "unknown"}, true, resources, 1, 0},
		{"no confirmed public address", reach, false, resources, 1, 0},
		{"no network demand", reach, true, resources, 0, 0},
		{"two alternatives", reach, true, resources, 1, 2},
		{"memory saturated", reach, true, RelayResourceSnapshot{Available: true, MemoryLimit: 100, MemoryBytes: 75, ConnectionLimit: 100, StreamLimit: 100}, 1, 0},
		{"resource limits unknown", reach, true, RelayResourceSnapshot{}, 1, 0},
	} {
		if relayPolicyEligible(check.reach, check.public, check.resources, limits, check.connected, check.alternatives) {
			t.Errorf("%s incorrectly activated Relay", check.name)
		}
		if eligible, reason := relayPolicyDecision(check.reach, check.public, check.resources, limits, check.connected, check.alternatives); eligible || reason == "" {
			t.Errorf("%s did not produce an ineligibility reason: eligible=%t reason=%q", check.name, eligible, reason)
		}
	}
}

func TestCoordinatorRejectionDelayUsesBoundedExponentialBackoff(t *testing.T) {
	first := coordinatorRejectionDelay(1)
	second := coordinatorRejectionDelay(2)
	late := coordinatorRejectionDelay(8)
	if first < coordinatorRejectCooldown || first > coordinatorRejectCooldown*5/4 {
		t.Fatalf("first delay outside base+jitter: %s", first)
	}
	if second < 2*coordinatorRejectCooldown || second > 2*coordinatorRejectCooldown*5/4 {
		t.Fatalf("second delay outside exponential+jitter range: %s", second)
	}
	if late > coordinatorRejectMaxDelay || late < coordinatorRejectMaxDelay*3/4 {
		t.Fatalf("maximum delay outside bounded range: %s", late)
	}
}

func TestAutoRelayTransitionHysteresisAndIdentity(t *testing.T) {
	n := relayTestNode(t, Options{})
	id, addrs := n.PeerID(), n.ListenAddresses()
	if n.RelayMode() != "auto" || slices.Contains(n.ActiveRoles(), "relay") {
		t.Fatal("default Relay mode is not inactive Auto")
	}
	state := &relayPolicyState{}
	now := time.Now()
	n.reconcileRelayPolicy(state, true, now)
	if slices.Contains(n.ActiveRoles(), "relay") {
		t.Fatal("activated without hysteresis")
	}
	n.reconcileRelayPolicy(state, true, now.Add(relayPolicyInterval))
	if !slices.Contains(n.ActiveRoles(), "relay") || n.PeerID() != id || !slices.Equal(n.ListenAddresses(), addrs) {
		t.Fatal("automatic activation changed host or failed")
	}
	for i := 0; i < 3; i++ {
		n.reconcileRelayPolicy(state, false, now.Add(time.Duration(i+2)*relayPolicyInterval))
	}
	if !slices.Contains(n.ActiveRoles(), "relay") {
		t.Fatal("deactivated before cooldown")
	}
	n.roleMu.Lock()
	n.relayLastSwitch = now.Add(-relaySwitchCooldown)
	n.roleMu.Unlock()
	n.reconcileRelayPolicy(state, false, now.Add(relaySwitchCooldown+relayPolicyInterval))
	if slices.Contains(n.ActiveRoles(), "relay") || n.PeerID() != id {
		t.Fatal("Auto did not deactivate after cooldown")
	}
	if err := n.SetRelayMode(context.Background(), "disabled"); err != nil {
		t.Fatal(err)
	}
	n.reconcileRelayPolicy(state, true, now.Add(2*relaySwitchCooldown))
	n.reconcileRelayPolicy(state, true, now.Add(2*relaySwitchCooldown+relayPolicyInterval))
	if slices.Contains(n.ActiveRoles(), "relay") {
		t.Fatal("Disabled policy activated Relay")
	}
	if err := n.SetRelayMode(context.Background(), "enabled"); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(n.ActiveRoles(), "relay") || n.PeerID() != id {
		t.Fatal("Enabled policy did not activate on the same host")
	}
	if err := n.SetRelayMode(context.Background(), "bad"); err == nil || n.RelayMode() != "enabled" {
		t.Fatal("invalid policy changed committed mode")
	}
}

func TestRelayDrainRejectsNewRequestsWithoutClosingActiveCircuit(t *testing.T) {
	a := &relayAdmission{limit: 2}
	if !a.AllowConnect("", nil, "") {
		t.Fatal("first circuit rejected")
	}
	a.opened()
	a.setDraining(true)
	if a.AllowReserve("", nil) || a.AllowConnect("", nil, "") {
		t.Fatal("draining accepted new request")
	}
	if a.active != 1 {
		t.Fatal("drain removed existing circuit")
	}
	a.closed()
	if a.active != 0 {
		t.Fatal("closed circuit was not released")
	}
	a.setDraining(false)
	if !a.AllowReserve("", nil) || !a.AllowConnect("", nil, "") {
		t.Fatal("drain cancellation did not restore admission")
	}
}

func TestAutoRelayDrainPreservesExistingCircuit(t *testing.T) {
	r := relayTestNode(t, Options{Relay: true})
	newHost := func() host.Host {
		t.Helper()
		h, err := libp2p.New(libp2p.ListenAddrStrings("/ip4/127.0.0.1/tcp/0"))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = h.Close() })
		return h
	}
	a, b := newHost(), newHost()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	info := peer.AddrInfo{ID: r.host.ID(), Addrs: r.host.Addrs()}
	for _, h := range []host.Host{a, b} {
		if err := h.Connect(ctx, info); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := client.Reserve(ctx, b, info); err != nil {
		t.Fatal(err)
	}
	circuit := r.host.Addrs()[0].Encapsulate(multiaddr.StringCast("/p2p/" + r.PeerID() + "/p2p-circuit"))
	if err := a.Connect(ctx, peer.AddrInfo{ID: b.ID(), Addrs: []multiaddr.Multiaddr{circuit}}); err != nil {
		t.Fatal(err)
	}
	if err := waitFor(5*time.Second, func() bool { return r.Snapshot().Relay.Circuits == 1 }); err != nil {
		t.Fatal(err)
	}
	if err := r.SetRelayMode(ctx, "auto"); err != nil {
		t.Fatal(err)
	}
	r.roleMu.Lock()
	r.relayLastSwitch = time.Now().Add(-relaySwitchCooldown)
	r.roleMu.Unlock()
	state := &relayPolicyState{}
	for i := 0; i < 3; i++ {
		r.reconcileRelayPolicy(state, false, time.Now())
	}
	if snapshot := r.Snapshot().Relay; snapshot.Circuits != 1 || snapshot.ServiceStatus != "draining · existing circuits retained" || !slices.Contains(r.ActiveRoles(), "relay") {
		t.Fatalf("active circuit was not preserved during drain: %+v", snapshot)
	}
	if result := <-ping.Ping(ctx, a, b.ID()); result.Error != nil {
		t.Fatalf("Ping on draining circuit: %v", result.Error)
	}
	if err := a.Network().ClosePeer(b.ID()); err != nil {
		t.Fatal(err)
	}
	if err := b.Network().ClosePeer(a.ID()); err != nil {
		t.Fatal(err)
	}
	if err := waitFor(5*time.Second, func() bool { return r.Snapshot().Relay.Circuits == 0 }); err != nil {
		t.Fatal(err)
	}
	r.reconcileRelayPolicy(state, false, time.Now())
	if slices.Contains(r.ActiveRoles(), "relay") || r.PeerID() == "" {
		t.Fatal("Relay did not stop after circuit drained")
	}
}
