package node

import (
	"context"
	"strings"
	"testing"
	"time"

	libp2p "github.com/libp2p/go-libp2p"
	"github.com/libp2p/go-libp2p/core/crypto"
	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/multiformats/go-multiaddr"
	"github.com/pornaul/pornaul/internal/control"
)

func startObservationTestNode(t *testing.T, listen string) *Node {
	t.Helper()
	key, _, err := crypto.GenerateEd25519Key(nil)
	if err != nil {
		t.Fatal(err)
	}
	h, err := libp2p.New(libp2p.Identity(key), libp2p.ListenAddrStrings(listen), libp2p.Ping(true))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	n := &Node{host: h, ctx: ctx, cancel: cancel, events: make(chan Event, 32), syncQueue: make(chan syncRequest, 32), reachability: newReachabilityManager(), natProfiler: newNATBehaviorProfiler()}
	n.control = control.New(h, "test", []string{"peer"})
	for _, address := range h.Network().ListenAddresses() {
		if _, err := address.ValueForProtocol(multiaddr.P_QUIC_V1); err == nil {
			n.stunLocalSockets = append(n.stunLocalSockets, address.Decapsulate(multiaddr.StringCast("/quic-v1")).String())
		}
	}
	t.Cleanup(func() {
		cancel()
		_ = h.Close()
	})
	return n
}

func TestPeerAssistedObservationUsesOnlyAuthenticatedDirectPeer(t *testing.T) {
	a := startObservationTestNode(t, "/ip4/127.0.0.1/tcp/0")
	b := startObservationTestNode(t, "/ip4/127.0.0.1/tcp/0")
	c := startObservationTestNode(t, "/ip4/127.0.0.1/tcp/0")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := a.host.Connect(ctx, peer.AddrInfo{ID: b.host.ID(), Addrs: b.host.Addrs()}); err != nil {
		t.Fatalf("establish controlled direct TCP connection: %v", err)
	}
	if err := c.host.Connect(ctx, peer.AddrInfo{ID: b.host.ID(), Addrs: b.host.Addrs()}); err != nil {
		t.Fatalf("establish second controlled direct TCP connection: %v", err)
	}
	if err := waitFor(3*time.Second, func() bool {
		return a.Connected(b.host.ID()) && b.Connected(a.host.ID()) && c.Connected(b.host.ID()) && b.Connected(c.host.ID())
	}); err != nil {
		t.Fatal(err)
	}
	if got := b.reachability.snapshot(time.Now()).Global; got != "unknown" {
		t.Fatalf("local test unexpectedly has confirmed reachability: %q", got)
	}
	// A regular observer with Private reachability is still allowed to report
	// only the authenticated direct connection endpoint it sees.
	a.reachability.updateGlobal(network.ReachabilityPrivate, time.Now())
	a.publishReachability()
	if state := a.control.LocalState(); state.Reachability == nil || state.Reachability.Global != "private" {
		t.Fatalf("test observer was not set to private reachability: %+v", state.Reachability)
	}

	observers := []struct {
		id       peer.ID
		peerID   string
		wantRole string
	}{{a.host.ID(), a.PeerID(), "private"}, {c.host.ID(), c.PeerID(), "unknown"}}
	receivedAtByPeer := make(map[string]time.Time)
	for _, observer := range observers {
		state := observer.id
		observerNode := a
		if observer.id == c.host.ID() {
			observerNode = c
		}
		if reach := observerNode.reachability.snapshot(time.Now()).Global; reach != observer.wantRole {
			t.Fatalf("observer reachability = %q, want %q", reach, observer.wantRole)
		}
		roles := observerNode.control.LocalState().Roles
		if len(roles) != 1 || roles[0] != "peer" {
			t.Fatalf("peer-assisted observation unexpectedly requires a special role: %v", roles)
		}
		observation, conn, err := b.control.ObserveEndpoint(ctx, state)
		if err != nil {
			t.Fatalf("request endpoint observation from direct peer %s: %v", observer.peerID, err)
		}
		if observation.SubjectPeerID != b.PeerID() || observation.ObserverPeerID != observer.peerID || observation.ConnectionType != "direct" {
			t.Fatalf("observation identity/path mismatch: %+v", observation)
		}
		receivedAt := time.Now()
		observation.ObservedAt = receivedAt.Add(-time.Second)
		receivedAtByPeer[observer.peerID] = receivedAt
		if !b.acceptPeerAssistedObservation(observation, conn) {
			t.Fatalf("eligible inbound TCP observation was rejected: %+v", observation)
		}
	}
	seenObservers := make(map[string]bool)
	for _, item := range b.reachability.snapshot(time.Now()).Observed {
		if item.Provenance == "peer-assisted" && item.Status == "observed · unconfirmed" {
			seenObservers[item.SourcePeerID] = true
			if item.Scope != "loopback" || item.NetworkGeneration != b.reachability.snapshot(time.Now()).NetworkGeneration {
				t.Fatalf("observation scope/generation was misrepresented: %+v", item)
			}
			if !item.Fresh || item.ExpiresAt.Sub(item.LastObserved) != peerAssistedObservationLifetime || item.LastObserved.Before(receivedAtByPeer[item.SourcePeerID]) {
				t.Fatalf("endpoint observation freshness was not anchored to local receipt: %+v", item)
			}
		}
	}
	if !seenObservers[a.PeerID()] || !seenObservers[c.PeerID()] {
		t.Fatalf("observations from independent ordinary peers were not retained: %v", seenObservers)
	}
	if _, err := b.CreateAdvancedInvite(); err == nil || !strings.Contains(err.Error(), "no eligible public candidate") {
		t.Fatalf("loopback observation was exported as an invite candidate: %v", err)
	}

	beforeGeneration := b.reachability.snapshot(time.Now()).NetworkGeneration
	b.reachability.setNetworkGeneration(beforeGeneration + 1)
	for _, item := range b.reachability.snapshot(time.Now()).Observed {
		if item.Provenance == "peer-assisted" && item.Status != "stale · unconfirmed" {
			t.Fatalf("network generation change did not stale peer-assisted observation: %+v", item)
		}
	}

	// A's outbound TCP source port is ephemeral. It must not be exported as a
	// listener candidate just because B can observe it on the connection.
	outboundObservation, outboundConn, err := a.control.ObserveEndpoint(ctx, b.host.ID())
	if err != nil {
		t.Fatalf("request reciprocal endpoint observation: %v", err)
	}
	if a.acceptPeerAssistedObservation(outboundObservation, outboundConn) {
		t.Fatalf("outbound TCP ephemeral endpoint was accepted as a listener candidate: %+v", outboundObservation)
	}

	unknownKey, _, err := crypto.GenerateEd25519Key(nil)
	if err != nil {
		t.Fatal(err)
	}
	unknownID, err := peer.IDFromPrivateKey(unknownKey)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := b.control.ObserveEndpoint(ctx, unknownID); err == nil || !strings.Contains(err.Error(), "existing direct connection") {
		t.Fatalf("observation unexpectedly queried a peer without an existing direct connection: %v", err)
	}
}

func TestPeerAssistedQUICObservationRequiresCurrentSharedSocket(t *testing.T) {
	a := startObservationTestNode(t, "/ip4/127.0.0.1/udp/0/quic-v1")
	b := startObservationTestNode(t, "/ip4/127.0.0.1/udp/0/quic-v1")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := a.host.Connect(ctx, peer.AddrInfo{ID: b.host.ID(), Addrs: b.host.Addrs()}); err != nil {
		t.Fatalf("establish controlled direct QUIC connection: %v", err)
	}
	if err := waitFor(3*time.Second, func() bool { return a.Connected(b.host.ID()) && b.Connected(a.host.ID()) }); err != nil {
		t.Fatal(err)
	}
	var inboundQUIC bool
	for _, conn := range b.host.Network().ConnsToPeer(a.host.ID()) {
		if conn.Stat().Direction == network.DirInbound && transportFor(conn.LocalMultiaddr()) == "libp2p-quic-v1" {
			inboundQUIC = true
		}
	}
	if !inboundQUIC {
		t.Fatal("test did not establish the expected inbound QUIC listener path")
	}
	observation, conn, err := b.control.ObserveEndpoint(ctx, a.host.ID())
	if err != nil {
		t.Fatalf("request QUIC endpoint observation: %v", err)
	}
	if !b.acceptPeerAssistedObservation(observation, conn) {
		t.Fatalf("current shared QUIC socket observation was rejected: %+v", observation)
	}
	now := time.Now()
	validationCases := []struct {
		name   string
		mutate func(*control.EndpointObservation)
		want   string
	}{
		{name: "observer identity", mutate: func(value *control.EndpointObservation) { value.ObserverPeerID = b.PeerID() }, want: "observer_peer_id_mismatch"},
		{name: "subject identity", mutate: func(value *control.EndpointObservation) { value.SubjectPeerID = a.PeerID() }, want: "subject_peer_id_mismatch"},
		{name: "future timestamp", mutate: func(value *control.EndpointObservation) { value.ObservedAt = now.Add(3 * time.Minute) }, want: "observed_at_in_future"},
		{name: "expired timestamp", mutate: func(value *control.EndpointObservation) {
			value.ObservedAt = now.Add(-peerAssistedCandidateTTL - time.Second)
		}, want: "observation_expired"},
		{name: "invalid endpoint", mutate: func(value *control.EndpointObservation) { value.ObservedMultiaddr = "not-a-multiaddress" }, want: "observed_multiaddress_invalid"},
		{name: "transport mismatch", mutate: func(value *control.EndpointObservation) { value.Transport = "tcp" }, want: "transport_mismatch"},
		{name: "family mismatch", mutate: func(value *control.EndpointObservation) { value.AddressFamily = "ipv6" }, want: "address_family_mismatch"},
		{name: "direction mismatch", mutate: func(value *control.EndpointObservation) { value.ConnectionDirection = "inbound" }, want: "connection_direction_mismatch"},
	}
	for _, test := range validationCases {
		t.Run("peer-assisted rejection/"+test.name, func(t *testing.T) {
			mutated := observation
			test.mutate(&mutated)
			if got := b.acceptPeerAssistedObservationReason(mutated, conn); got != test.want {
				t.Fatalf("rejection reason = %q, want %q", got, test.want)
			}
		})
	}
	if b.natProfiler.snapshot(now, 0, nil, nil).PeerAssisted.FailureCounts["transport_mismatch"] != 1 {
		t.Fatal("peer-assisted validation failures were not exposed to local diagnostics")
	}
	items := b.reachability.snapshot(time.Now()).Observed
	if len(items) == 0 || items[0].Transport != "libp2p-quic-v1" || items[0].SocketID == "" || items[0].SocketGeneration == 0 {
		t.Fatalf("QUIC observation lost shared-socket provenance: %+v", items)
	}
	if b.reachability.setNetworkGeneration(b.reachability.snapshot(time.Now()).NetworkGeneration + 1); b.reachability.snapshot(time.Now()).Observed[0].Status != "stale · unconfirmed" {
		t.Fatal("QUIC observation remained current after a network generation change")
	}
}
