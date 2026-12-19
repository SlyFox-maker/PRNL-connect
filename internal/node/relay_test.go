package node

import (
	"context"
	"errors"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	libp2p "github.com/libp2p/go-libp2p"
	"github.com/libp2p/go-libp2p/core/crypto"
	"github.com/libp2p/go-libp2p/core/event"
	"github.com/libp2p/go-libp2p/core/host"
	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/libp2p/go-libp2p/p2p/host/eventbus"
	"github.com/libp2p/go-libp2p/p2p/protocol/circuitv2/client"
	"github.com/libp2p/go-libp2p/p2p/protocol/ping"
	"github.com/multiformats/go-multiaddr"
	"github.com/pornaul/pornaul/internal/control"
)

func TestRelayClientStatusUsesActiveReservationAndReachability(t *testing.T) {
	tests := []struct {
		name         string
		verified     bool
		reachability string
		active       int
		eligible     int
		wantStatus   string
	}{
		{name: "unverified state", verified: false, active: 1, wantStatus: "unknown"},
		{name: "no reservation", verified: true, reachability: "private", wantStatus: "unavailable"},
		{name: "reservation without eligible address", verified: true, reachability: "unknown", active: 1, wantStatus: "unavailable"},
		{name: "eligible active reservation", verified: true, reachability: "private", active: 1, eligible: 1, wantStatus: "ready"},
		{name: "public reachability does not imply relay failure", verified: true, reachability: "public", wantStatus: "not-required"},
		{name: "eligible relay remains ready when public", verified: true, reachability: "public", active: 1, eligible: 1, wantStatus: "ready"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			status, _ := relayClientStatus(test.verified, test.reachability, test.active, test.eligible)
			if status != test.wantStatus {
				t.Fatalf("status = %q, want %q", status, test.wantStatus)
			}
		})
	}
}

func relayTestNode(t *testing.T, options Options) *Node {
	t.Helper()
	key, _, err := crypto.GenerateEd25519Key(nil)
	if err != nil {
		t.Fatal(err)
	}
	options.ListenAddresses = []string{"/ip4/127.0.0.1/tcp/0"}
	n, err := StartWithOptions(context.Background(), key, options)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = n.Close() })
	return n
}

func TestCircuitRelayControlWithoutDirectConnection(t *testing.T) {
	r := relayTestNode(t, Options{Relay: true})
	// Bare libp2p participants keep DHT discovery from creating a direct path
	// during this specific circuit-only protocol test.
	a, err := libp2p.New(libp2p.ListenAddrStrings("/ip4/127.0.0.1/tcp/0"), libp2p.Ping(true))
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	b, err := libp2p.New(libp2p.ListenAddrStrings("/ip4/127.0.0.1/tcp/0"), libp2p.Ping(true))
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	serviceA := control.New(a, "0.5.2", []string{"peer"})
	control.New(b, "0.5.2", []string{"peer"})
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	info := peer.AddrInfo{ID: r.host.ID(), Addrs: r.host.Addrs()}
	var firstExpiration time.Time
	for _, h := range []host.Host{a, b} {
		if err := h.Connect(ctx, info); err != nil {
			t.Fatal(err)
		}
		reservation, err := client.Reserve(ctx, h, info)
		if err != nil {
			t.Fatalf("reserve relay slot: %v", err)
		}
		if h == a {
			firstExpiration = reservation.Expiration
		}
	}
	renewed, err := client.Reserve(ctx, a, info)
	if err != nil || renewed.Expiration.Before(firstExpiration) {
		t.Fatalf("reservation renewal failed: %+v, %v", renewed, err)
	}
	if r.Snapshot().Relay.Reservations < 2 {
		t.Fatal("relay did not record both reservations")
	}
	if !r.LocalControlState().RelayServiceReady {
		t.Fatal("served reservation did not establish relay readiness")
	}
	relayState, err := serviceA.Fetch(ctx, r.host.ID())
	if err != nil || !relayState.RelayServiceReady || !slices.Contains(relayState.Roles, "relay") {
		t.Fatalf("remote relay state was not updated: %+v, %v", relayState, err)
	}
	base := r.host.Addrs()[0]
	circuit := base.Encapsulate(multiaddr.StringCast("/p2p/" + r.PeerID() + "/p2p-circuit"))
	full := circuit.Encapsulate(multiaddr.StringCast("/p2p/" + b.ID().String()))
	if !validAddresses([]string{full.String()}, b.ID().String()) {
		t.Fatal("registry rejected valid relay multiaddress")
	}
	if validAddresses([]string{full.String()}, a.ID().String()) {
		t.Fatal("registry accepted relay multiaddress for the wrong destination")
	}
	if len(usableRecordAddresses(PeerRecord{PeerID: b.ID().String(), Addresses: []string{full.String()}, LastSeen: time.Now()}, time.Now())) != 1 {
		t.Fatal("recovery rejected usable relay multiaddress")
	}
	if err := a.Connect(ctx, peer.AddrInfo{ID: b.ID(), Addrs: []multiaddr.Multiaddr{circuit}}); err != nil {
		t.Fatalf("dial through relay: %v", err)
	}
	if len(a.Network().ConnsToPeer(b.ID())) == 0 || len(b.Network().ConnsToPeer(a.ID())) == 0 {
		t.Fatalf("circuit did not create both endpoint connections: A=%v B=%v", a.Network().ConnsToPeer(b.ID()), b.Network().ConnsToPeer(a.ID()))
	}
	for _, h := range []host.Host{a, b} {
		other := b.ID()
		if h == b {
			other = a.ID()
		}
		for _, connection := range h.Network().ConnsToPeer(other) {
			if transportFor(connection.RemoteMultiaddr()) != "libp2p-relay-v2" {
				t.Fatal("participant has an unintended direct connection")
			}
		}
	}
	pingCtx, stopPing := context.WithCancel(ctx)
	select {
	case result := <-ping.Ping(pingCtx, a, b.ID()):
		if result.Error != nil {
			t.Fatalf("libp2p Ping across relay: %v", result.Error)
		}
		stopPing()
	case <-ctx.Done():
		stopPing()
		t.Fatal(ctx.Err())
	}
	state, err := serviceA.Fetch(ctx, b.ID())
	if err != nil || state.PeerID != b.ID().String() {
		t.Fatalf("control exchange across relay: %+v, %v", state, err)
	}
}

func TestDiagnosticForcedRelayCircuitOnly(t *testing.T) {
	r := relayTestNode(t, Options{Relay: true})
	relayAddress := r.ListenAddresses()[0]
	a := relayTestNode(t, Options{RelayDiagnostic: true, ForceRelay: relayAddress, RelayOnlyPeer: r.PeerID()})
	b := relayTestNode(t, Options{RelayDiagnostic: true, ForceRelay: relayAddress, RelayOnlyPeer: r.PeerID()})
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	if err := waitFor(12*time.Second, func() bool {
		return a.Snapshot().Relay.ForcedAddress != "" && b.Snapshot().Relay.ForcedAddress != ""
	}); err != nil {
		t.Fatalf("forced reservations were not obtained: A=%+v B=%+v", a.Snapshot().Relay, b.Snapshot().Relay)
	}
	if r.Snapshot().Relay.Reservations != 2 {
		t.Fatalf("relay served %d reservations, want 2", r.Snapshot().Relay.Reservations)
	}
	if err := a.AddEntryPoint(ctx, b.Snapshot().Relay.ForcedAddress); err != nil {
		t.Fatalf("dial forced circuit: %v", err)
	}
	for _, n := range []*Node{a, b} {
		other := b.host.ID()
		if n == b {
			other = a.host.ID()
		}
		if !n.Connected(other) || n.connectionType(other) != "Relayed" {
			t.Fatalf("peer %s has no relayed connection to %s: connected=%v type=%s conns=%v", n.PeerID(), other, n.Connected(other), n.connectionType(other), n.host.Network().ConnsToPeer(other))
		}
		for _, conn := range n.host.Network().ConnsToPeer(other) {
			if transportFor(conn.RemoteMultiaddr()) != "libp2p-relay-v2" {
				t.Fatal("unexpected direct connection between diagnostic participants")
			}
		}
	}
	if _, err := a.Ping(ctx, b.host.ID()); err != nil {
		t.Fatalf("Ping over circuit: %v", err)
	}
	if err := waitFor(8*time.Second, func() bool {
		return a.Snapshot().Clock.AcceptedObservations > 0 && b.Snapshot().Clock.AcceptedObservations > 0
	}); err != nil {
		t.Fatalf("peer time observations did not use the authenticated relay connection: A=%+v B=%+v", a.Snapshot().Clock, b.Snapshot().Clock)
	}
	for _, node := range []*Node{a, b} {
		clock := node.Snapshot().Clock
		if clock.PeerState != "collecting" || clock.PeerSources != 1 || clock.UTCAnchored {
			t.Fatalf("relay peer sample did not remain a single untrusted source: %+v", clock)
		}
	}
	state, err := a.ControlState(ctx, b.host.ID())
	if err != nil || state.PeerID != b.PeerID() {
		t.Fatalf("Control over circuit: state=%+v err=%v", state, err)
	}
	if err := waitFor(5*time.Second, func() bool {
		for _, route := range a.Snapshot().Routes {
			if route.Route.Destination == b.PeerID() && route.Status == "relayed" {
				return true
			}
		}
		return false
	}); err != nil {
		t.Fatal("route snapshot never identified the relay circuit")
	}
	seenRelayEvent := false
	for len(a.events) > 0 {
		event := <-a.events
		if event.Kind == "relay-connected" && event.PeerID == b.host.ID() {
			seenRelayEvent = true
		}
	}
	if !seenRelayEvent {
		t.Fatal("relayed connection event was not emitted")
	}
}

func TestDiagnosticGaterAndRecoveryError(t *testing.T) {
	r := relayTestNode(t, Options{})
	a := relayTestNode(t, Options{RelayDiagnostic: true, BlockDirectPeer: r.PeerID()})
	address, err := multiaddr.NewMultiaddr(r.ListenAddresses()[0])
	if err != nil {
		t.Fatal(err)
	}
	info, err := peer.AddrInfoFromP2pAddr(address)
	if err != nil {
		t.Fatal(err)
	}
	if a.host.Connect(context.Background(), *info) == nil {
		t.Fatal("diagnostic gater allowed a direct dial")
	}
	a.testGate.setCoordination(info.ID, true)
	loopback := multiaddr.StringCast("/ip4/127.0.0.1/udp/42001/quic-v1")
	if !a.testGate.allow(info.ID, loopback, network.DirOutbound) {
		t.Fatal("coordination diagnostic did not allow the intended loopback dial")
	}
	private := multiaddr.StringCast("/ip4/192.168.1.5/udp/42001/quic-v1")
	if a.testGate.allow(info.ID, private, network.DirOutbound) {
		t.Fatal("coordination diagnostic allowed a private non-loopback dial")
	}
	a.testGate.setCoordination(info.ID, false)
	b := relayTestNode(t, Options{})
	b.recoveryMu.Lock()
	b.recoveryStatus.LastError = "old failed dial"
	b.recoveryMu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := b.host.Connect(ctx, *info); err != nil {
		t.Fatal(err)
	}
	if err := waitFor(5*time.Second, func() bool { return b.Snapshot().Recovery.LastError == "" }); err != nil {
		t.Fatal("recovery retained an obsolete error after connection")
	}
}

func TestRelayRoleAndAdmissionLimit(t *testing.T) {
	r := relayTestNode(t, Options{RelayLimits: RelayLimits{MaxReservations: 1, MaxCircuits: 1, CircuitDuration: time.Minute, CircuitBytes: 64 * 1024}})
	initialID, initialAddrs := r.PeerID(), r.ListenAddresses()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := r.EnableRole(ctx, "relay"); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(r.ActiveRoles(), "relay") || slices.Contains(r.ActiveRoles(), "bootstrap") {
		t.Fatal("Relay role was not independent of Bootstrap")
	}
	if err := r.EnableRole(ctx, "relay"); err != nil {
		t.Fatal(err)
	}
	if r.PeerID() != initialID || !slices.Equal(r.ListenAddresses(), initialAddrs) {
		t.Fatal("relay role changed identity or listening addresses")
	}
	info := peer.AddrInfo{ID: r.host.ID(), Addrs: r.host.Addrs()}
	// Use independent hosts to avoid the application's AutoRelay reserving slots in the background.
	clientA, err := libp2p.New(libp2p.ListenAddrStrings("/ip4/127.0.0.1/tcp/0"))
	if err != nil {
		t.Fatal(err)
	}
	defer clientA.Close()
	clientB, err := libp2p.New(libp2p.ListenAddrStrings("/ip4/127.0.0.1/tcp/0"))
	if err != nil {
		t.Fatal(err)
	}
	defer clientB.Close()
	if _, err := client.Reserve(ctx, clientA, info); err != nil {
		t.Fatalf("first reservation: %v", err)
	}
	if _, err := client.Reserve(ctx, clientB, info); err == nil {
		t.Fatal("second reservation exceeded limit without rejection")
	}
	if r.Snapshot().Relay.Reservations != 1 {
		t.Fatal("existing reservation was lost after rejecting a new one")
	}
	if r.Snapshot().Relay.RejectedReservations == 0 {
		t.Fatal("reservation refusal was not counted")
	}
	if err := clientA.Close(); err != nil {
		t.Fatal(err)
	}
	if err := waitFor(5*time.Second, func() bool { return r.Snapshot().Relay.Reservations == 0 }); err != nil {
		t.Fatal("reservation was not released when client disconnected")
	}
	if _, err := client.Reserve(ctx, clientB, info); err != nil {
		t.Fatalf("reservation was not accepted after slot release: %v", err)
	}
	if err := r.DisableRole(ctx, "relay"); err != nil {
		t.Fatal(err)
	}
	if slices.Contains(r.ActiveRoles(), "relay") || r.LocalControlState().RelayServiceReady {
		t.Fatal("relay role or readiness persisted after shutdown")
	}
	if _, err := client.Reserve(ctx, clientB, info); err == nil {
		t.Fatal("disabled relay accepted reservation")
	}
}

func TestPublicRelayHintPreferredButLocalCircuitNotGossiped(t *testing.T) {
	key, _, err := crypto.GenerateEd25519Key(nil)
	if err != nil {
		t.Fatal(err)
	}
	dest, _ := peer.IDFromPrivateKey(key)
	key, _, err = crypto.GenerateEd25519Key(nil)
	if err != nil {
		t.Fatal(err)
	}
	relayID, _ := peer.IDFromPrivateKey(key)
	private := "/ip4/127.0.0.1/tcp/4001/p2p/" + relayID.String() + "/p2p-circuit/p2p/" + dest.String()
	public := "/ip4/8.8.8.8/tcp/4001/p2p/" + relayID.String() + "/p2p-circuit/p2p/" + dest.String()
	direct := "/ip4/10.0.0.2/tcp/4001/p2p/" + dest.String()
	ula := "/ip6/fd00::2/tcp/4001/p2p/" + dest.String()
	got := shareableHintAddresses([]string{direct, ula, private, public})
	if len(got) != 1 || got[0] != public {
		t.Fatalf("incorrect relay hint selection: %v", got)
	}
}

func TestSharedHintsPreferRecentAuthenticatedPublicEndpointAndRejectLoopback(t *testing.T) {
	now := time.Now()
	record := PeerRecord{
		Addresses: []string{
			"/ip4/127.0.0.1/tcp/4001",
			"/ip4/10.0.0.2/tcp/4001",
		},
		LastSuccessfulAddresses: []SuccessfulPeerAddress{{Address: "/ip4/8.8.8.8/udp/43430/quic-v1", LastSuccessful: now}},
	}
	got := shareablePeerAddresses(record, now, false)
	if len(got) != 1 || got[0] != "/ip4/8.8.8.8/udp/43430/quic-v1" {
		t.Fatalf("unexpected shared address hints: %v", got)
	}
	record.LastSuccessfulAddresses[0].LastSuccessful = now.Add(-successfulAddressLifetime - time.Second)
	got = shareablePeerAddresses(record, now, false)
	if slices.Contains(got, "/ip4/8.8.8.8/udp/43430/quic-v1") || slices.Contains(got, "/ip4/127.0.0.1/tcp/4001") {
		t.Fatalf("stale or loopback address was shared: %v", got)
	}
}

func TestNodeTreatsLimitedCircuitAsConnected(t *testing.T) {
	r := relayTestNode(t, Options{Relay: true})
	a := relayTestNode(t, Options{})
	// Stop this test node's discovery workers to isolate its circuit connection.
	a.cancel()
	a.workers.Wait()
	b, err := libp2p.New(libp2p.ListenAddrStrings("/ip4/127.0.0.1/tcp/0"))
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	info := peer.AddrInfo{ID: r.host.ID(), Addrs: r.host.Addrs()}
	for _, h := range []host.Host{a.host, b} {
		if err := h.Connect(ctx, info); err != nil {
			t.Fatal(err)
		}
		if _, err := client.Reserve(ctx, h, info); err != nil {
			t.Fatal(err)
		}
	}
	circuit := r.host.Addrs()[0].Encapsulate(multiaddr.StringCast("/p2p/" + r.PeerID() + "/p2p-circuit"))
	full := circuit.Encapsulate(multiaddr.StringCast("/p2p/" + b.ID().String()))
	if !a.registry.setEntryPoint(b.ID().String(), []string{full.String()}, "manual", time.Now()) {
		t.Fatal("could not store relay entry point")
	}
	a.host.Peerstore().ClearAddrs(b.ID())
	if err := a.Connect(ctx, b.ID()); err != nil {
		t.Fatal(err)
	}
	if got := a.host.Network().Connectedness(b.ID()); got != network.Limited || !a.Connected(b.ID()) {
		t.Fatalf("limited relay circuit was not considered connected: %s", got)
	}
	if err := waitFor(5*time.Second, func() bool {
		for _, neighbor := range a.Neighbors() {
			if neighbor.PeerID == b.ID().String() && neighbor.ConnectionType == "Relayed" && neighbor.Connections["libp2p-relay-v2"] > 0 {
				return true
			}
		}
		return false
	}); err != nil {
		t.Fatal("neighbor registry did not classify limited circuit")
	}
	for _, entry := range a.Snapshot().KnownPeers {
		if entry.PeerID == b.ID() && (!entry.Connected || entry.ConnectionType != "Relayed") {
			t.Fatalf("snapshot did not classify relay peer: %+v", entry)
		}
	}
	ad := control.RouteAdvertisement{Destination: b.ID().String(), Advertiser: b.ID().String(), Path: []string{b.ID().String()}, Hops: 0, Cost: 1, Plane: "control", Revision: uint64(time.Now().UnixNano()), Expires: time.Now().Add(2 * time.Minute), State: "reachable"}
	if err := a.registry.acceptRoute(ad, b.ID().String(), "libp2p-relay-v2", time.Now()); err != nil {
		t.Fatal(err)
	}
	routes := a.routeSummaries(a.Neighbors(), time.Now())
	found := false
	for _, route := range routes {
		if route.Route.Destination == b.ID().String() && route.Route.LocalTransport == "libp2p-relay-v2" && route.Status == "relayed" {
			found = true
		}
	}
	if !found {
		t.Fatalf("next-hop route did not report relay transport: %+v", routes)
	}
}

func TestRelayCandidateSourceUsesAuthenticatedRoles(t *testing.T) {
	newID := func() peer.ID {
		key, _, err := crypto.GenerateEd25519Key(nil)
		if err != nil {
			t.Fatal(err)
		}
		id, err := peer.IDFromPrivateKey(key)
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	local, direct, indirect := newID(), newID(), newID()
	r := newRegistry(local.String())
	now := time.Now()
	for _, id := range []peer.ID{direct, indirect} {
		addresses := []string{"/ip4/127.0.0.1/tcp/4001/p2p/" + id.String()}
		if id == direct {
			addresses = append(addresses, "/ip4/8.8.8.80/tcp/443/tls/sni/relay.example.test/ws/p2p/"+id.String())
		}
		r.observeState(control.State{PeerID: id.String(), Roles: []string{"peer", "relay"}, ListenAddresses: addresses, Revision: 1}, id.String(), now)
	}
	source := &relayCandidateSource{}
	source.setRegistry(r)
	result := source.peers(context.Background(), 8)
	if len(result) != 2 {
		t.Fatalf("got %d candidates, want 2", len(result))
	}
	wssOffered := false
	for candidate := range result {
		if candidate.ID != direct {
			continue
		}
		for _, address := range candidate.Addrs {
			wssOffered = wssOffered || isSecureWebsocketAddress(address)
		}
	}
	if !wssOffered {
		t.Fatal("authenticated relay-role discovery filtered the eligible WSS address")
	}
	if len(source.peers(context.Background(), 8)) != 0 {
		t.Fatal("candidate source ignored retry delay")
	}
	source.markReserved(direct)
	if len(source.peers(context.Background(), 8)) != 1 {
		t.Fatal("confirmed reservation did not reset candidate delay")
	}
}

func TestRelayAdmissionBoundsConcurrentCircuits(t *testing.T) {
	a := &relayAdmission{limit: 2}
	var accepted atomic.Int64
	var workers sync.WaitGroup
	for i := 0; i < 20; i++ {
		workers.Add(1)
		go func() {
			defer workers.Done()
			if a.AllowConnect("", nil, "") {
				accepted.Add(1)
			}
		}()
	}
	workers.Wait()
	if accepted.Load() != 2 {
		t.Fatalf("accepted %d circuits with limit 2", accepted.Load())
	}
	a.opened()
	a.opened()
	if a.AllowConnect("", nil, "") {
		t.Fatal("admitted third circuit while two were active")
	}
	a.closed()
	if !a.AllowConnect("", nil, "") {
		t.Fatal("did not free admission slot after circuit closed")
	}
}

func TestRelayAdmissionReleasesRepeatedExpiredCircuits(t *testing.T) {
	a := &relayAdmission{limit: 1}
	for i := 0; i < 50; i++ {
		if !a.AllowConnect("", nil, "") {
			t.Fatalf("cycle %d: did not admit circuit after prior expiry", i+1)
		}
		a.opened()
		a.closed()
		// A denied request's completion can arrive after a circuit closes. It
		// must not leave a phantom active/denied slot in the global gate.
		a.requestFailed()
	}
	a.mu.Lock()
	active, pending := a.active, len(a.pending)
	a.mu.Unlock()
	if active != 0 || pending != 0 {
		t.Fatalf("admission leaked slots after 50 circuit lifecycles: active=%d pending=%d", active, pending)
	}
	if !a.AllowConnect("", nil, "") {
		t.Fatal("admission did not recover after repeated circuit expiries")
	}
}

func TestDisplayErrorReplacesMalformedNilFormatting(t *testing.T) {
	got := displayError(errors.New("reservation failed: %!s(<nil>)")).Error()
	if got != "reservation failed: no additional detail" {
		t.Fatalf("unexpected displayed network error: %q", got)
	}
}

func TestRelayCircuitLimitReleaseAndReadmission(t *testing.T) {
	r := relayTestNode(t, Options{Relay: true, RelayLimits: RelayLimits{MaxReservations: 3, MaxCircuits: 1, MaxCircuitsPerPeer: 1, ReservationTTL: time.Minute, CircuitDuration: time.Minute, CircuitBytes: 64 * 1024}})
	newHost := func() host.Host {
		t.Helper()
		h, err := libp2p.New(libp2p.ListenAddrStrings("/ip4/127.0.0.1/tcp/0"))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = h.Close() })
		return h
	}
	a, b, c, d := newHost(), newHost(), newHost(), newHost()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	info := peer.AddrInfo{ID: r.host.ID(), Addrs: r.host.Addrs()}
	for _, h := range []host.Host{a, b, c, d} {
		if err := h.Connect(ctx, info); err != nil {
			t.Fatal(err)
		}
	}
	for _, h := range []host.Host{b, d} {
		reservation, err := client.Reserve(ctx, h, info)
		if err != nil {
			t.Fatal(err)
		}
		if remaining := time.Until(reservation.Expiration); remaining < 45*time.Second || remaining > 65*time.Second {
			t.Fatalf("reservation TTL not applied: %s", remaining)
		}
	}
	if resources := r.Snapshot().Relay.Resources; !resources.Available || resources.ConnectionLimit < 1 || resources.StreamLimit < 1 || resources.MemoryLimit < 1 {
		t.Fatalf("libp2p resource manager limits unavailable: %+v", resources)
	}
	circuit := r.host.Addrs()[0].Encapsulate(multiaddr.StringCast("/p2p/" + r.PeerID() + "/p2p-circuit"))
	if err := a.Connect(ctx, peer.AddrInfo{ID: b.ID(), Addrs: []multiaddr.Multiaddr{circuit}}); err != nil {
		t.Fatalf("first circuit: %v", err)
	}
	if err := waitFor(5*time.Second, func() bool { return r.Snapshot().Relay.Circuits == 1 }); err != nil {
		t.Fatal("first circuit was not recorded")
	}
	if err := c.Connect(ctx, peer.AddrInfo{ID: d.ID(), Addrs: []multiaddr.Multiaddr{circuit}}); err == nil {
		t.Fatal("second circuit exceeded global limit")
	}
	if snap := r.Snapshot().Relay; snap.Circuits != 1 || snap.RejectedCircuits == 0 || snap.LastRejection == "" {
		t.Fatalf("existing circuit or rejection accounting changed: %+v", snap)
	}
	if got := r.Snapshot().Relay.CapacityStatus; got != "global capacity reached" {
		t.Fatalf("incorrect Relay capacity status: %q", got)
	}
	if result := <-ping.Ping(ctx, a, b.ID()); result.Error != nil {
		t.Fatalf("existing circuit failed after refusal: %v", result.Error)
	}
	if err := a.Network().ClosePeer(b.ID()); err != nil {
		t.Fatal(err)
	}
	if err := b.Network().ClosePeer(a.ID()); err != nil {
		t.Fatal(err)
	}
	if err := waitFor(5*time.Second, func() bool { return r.Snapshot().Relay.Circuits == 0 }); err != nil {
		t.Fatal("closed circuit did not release its slot")
	}
	if got := r.Snapshot().Relay.CapacityStatus; got != "global slots available; per-peer limits still apply" {
		t.Fatalf("Relay capacity did not recover: %q", got)
	}
	// A fresh source has no swarm dial backoff from the deliberately rejected attempt.
	e := newHost()
	if err := e.Connect(ctx, info); err != nil {
		t.Fatal(err)
	}
	if err := e.Connect(ctx, peer.AddrInfo{ID: d.ID(), Addrs: []multiaddr.Multiaddr{circuit}}); err != nil {
		t.Fatalf("new circuit after release: %v", err)
	}
	if err := waitFor(5*time.Second, func() bool { return r.Snapshot().Relay.Circuits == 1 }); err != nil {
		t.Fatal("replacement circuit was not recorded")
	}
}

func TestAutoRelayReservationsSurviveOneRelayFailure(t *testing.T) {
	first := relayTestNode(t, Options{Relay: true})
	second := relayTestNode(t, Options{Relay: true})
	participant := relayTestNode(t, Options{})
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	for _, relayNode := range []*Node{first, second} {
		if err := participant.host.Connect(ctx, peer.AddrInfo{ID: relayNode.host.ID(), Addrs: relayNode.host.Addrs()}); err != nil {
			t.Fatal(err)
		}
		state, err := participant.ControlState(ctx, relayNode.host.ID())
		if err != nil || !slices.Contains(state.Roles, "relay") {
			t.Fatalf("relay candidate state: %+v, %v", state, err)
		}
	}
	// Local loopback has no external AutoNAT observers. The synthetic libp2p
	// event exercises AutoRelay's private-node path without claiming NAT traversal.
	emitter, err := participant.host.EventBus().Emitter(new(event.EvtLocalReachabilityChanged), eventbus.Stateful)
	if err != nil {
		t.Fatal(err)
	}
	defer emitter.Close()
	if err := emitter.Emit(event.EvtLocalReachabilityChanged{Reachability: network.ReachabilityPrivate}); err != nil {
		t.Fatal(err)
	}
	if err := waitFor(20*time.Second, func() bool {
		return first.Snapshot().Relay.Reservations > 0 && second.Snapshot().Relay.Reservations > 0
	}); err != nil {
		t.Fatalf("AutoRelay did not obtain two reservations: relay=%+v first=%+v second=%+v reachability=%s candidates=%d records=%+v", participant.Snapshot().Relay, first.Snapshot().Relay, second.Snapshot().Relay, participant.Snapshot().Reachability, len(participant.relaySource.peers(context.Background(), 8)), participant.RegistryPeers())
	}
	if len(participant.Snapshot().Relay.UsedRelays) != 0 {
		t.Log("loopback relay addresses were advertised; public-address filtering changed")
	}
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	if err := waitFor(15*time.Second, func() bool { return second.Snapshot().Relay.Reservations > 0 }); err != nil {
		t.Fatalf("remaining relay reservation was not retained: %+v", second.Snapshot().Relay)
	}
}

func TestAutoRelayConsidersAlternativeAfterReservationRefusal(t *testing.T) {
	full := relayTestNode(t, Options{Relay: true, RelayLimits: RelayLimits{MaxReservations: 1, MaxCircuits: 2, CircuitDuration: time.Minute, CircuitBytes: 64 * 1024}})
	alternative := relayTestNode(t, Options{Relay: true})
	filler, err := libp2p.New(libp2p.ListenAddrStrings("/ip4/127.0.0.1/tcp/0"))
	if err != nil {
		t.Fatal(err)
	}
	defer filler.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	fullInfo := peer.AddrInfo{ID: full.host.ID(), Addrs: full.host.Addrs()}
	if err := filler.Connect(ctx, fullInfo); err != nil {
		t.Fatal(err)
	}
	if _, err := client.Reserve(ctx, filler, fullInfo); err != nil {
		t.Fatal(err)
	}
	participant := relayTestNode(t, Options{})
	for _, candidate := range []*Node{full, alternative} {
		info := peer.AddrInfo{ID: candidate.host.ID(), Addrs: candidate.host.Addrs()}
		if err := participant.host.Connect(ctx, info); err != nil {
			t.Fatal(err)
		}
		if _, err := participant.ControlState(ctx, info.ID); err != nil {
			t.Fatal(err)
		}
	}
	emitter, err := participant.host.EventBus().Emitter(new(event.EvtLocalReachabilityChanged), eventbus.Stateful)
	if err != nil {
		t.Fatal(err)
	}
	defer emitter.Close()
	if err := emitter.Emit(event.EvtLocalReachabilityChanged{Reachability: network.ReachabilityPrivate}); err != nil {
		t.Fatal(err)
	}
	if err := waitFor(20*time.Second, func() bool {
		return full.Snapshot().Relay.RejectedReservations > 0 && alternative.Snapshot().Relay.Reservations > 0
	}); err != nil {
		t.Fatalf("AutoRelay did not try the alternative after refusal: full=%+v alternative=%+v", full.Snapshot().Relay, alternative.Snapshot().Relay)
	}
}
