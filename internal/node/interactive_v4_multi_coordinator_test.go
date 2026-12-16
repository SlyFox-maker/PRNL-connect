package node

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/libp2p/go-libp2p/core/peer"
	ma "github.com/multiformats/go-multiaddr"
	"github.com/pornaul/pornaul/internal/coordination"
	"github.com/pornaul/pornaul/internal/invite"
)

// This gater is confined to loopback Core integration tests. It prevents test
// fixture addresses from escaping the process and can be opened after a signed
// grant arrives. It is not used as NAT or reachability evidence.
type v4CoordinatorFixtureGater struct {
	recoveryAddressPolicy
	mu      sync.RWMutex
	blocked map[peer.ID]struct{}
	denied  atomic.Int32
}

func newV4CoordinatorFixtureGater() *v4CoordinatorFixtureGater {
	return &v4CoordinatorFixtureGater{blocked: make(map[peer.ID]struct{})}
}

func (g *v4CoordinatorFixtureGater) Block(id peer.ID) {
	g.mu.Lock()
	g.blocked[id] = struct{}{}
	g.mu.Unlock()
}

func (g *v4CoordinatorFixtureGater) Allow(id peer.ID) {
	g.mu.Lock()
	delete(g.blocked, id)
	g.mu.Unlock()
}

func (g *v4CoordinatorFixtureGater) InterceptAddrDial(id peer.ID, _ ma.Multiaddr) bool {
	g.mu.RLock()
	_, blocked := g.blocked[id]
	g.mu.RUnlock()
	if blocked {
		g.denied.Add(1)
		return false
	}
	return true
}

type v4CoordinatorFixture struct {
	ctx          context.Context
	cancel       context.CancelFunc
	a, b         *Node
	c1, c2       *Node
	idA, idB     peer.ID
	idC1, idC2   peer.ID
	gateA, gateB *v4CoordinatorFixtureGater
}

func newV4CoordinatorFixture(t *testing.T, timeout time.Duration) *v4CoordinatorFixture {
	t.Helper()
	setTestConfigRootForGenesis(t)
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	t.Cleanup(cancel)
	f := &v4CoordinatorFixture{ctx: ctx, cancel: cancel, gateA: newV4CoordinatorFixtureGater(), gateB: newV4CoordinatorFixtureGater()}
	keyA, idA := newInteractiveNodeKey(t)
	keyB, idB := newInteractiveNodeKey(t)
	keyC1, idC1 := newInteractiveNodeKey(t)
	keyC2, idC2 := newInteractiveNodeKey(t)
	f.idA, f.idB, f.idC1, f.idC2 = idA, idB, idC1, idC2
	base := Options{
		ListenAddresses: []string{"/ip4/127.0.0.1/udp/0/quic-v1"},
		PortMappingMode: "disabled", RelayDiagnostic: true,
		RelayMode: "disabled", STUNMode: "disabled",
		ExternalSTUN: ExternalSTUNPolicy{Mode: "disabled"}, DisableHolePunching: true,
	}
	var err error
	opts := base
	opts.testConnectionGater = f.gateA
	f.a, err = StartWithOptions(ctx, keyA, opts)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.a.Close() })
	opts = base
	opts.testConnectionGater = f.gateB
	f.b, err = StartWithOptions(ctx, keyB, opts)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.b.Close() })
	// Coordinators may exchange authenticated peer hints. Keep the target path
	// closed from the beginning so the test proves the grant-driven retry.
	f.gateA.Block(f.idB)
	f.gateB.Block(f.idA)
	opts = base
	opts.CoordinationService = true
	f.c1, err = StartWithOptions(ctx, keyC1, opts)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.c1.Close() })
	f.c2, err = StartWithOptions(ctx, keyC2, opts)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.c2.Close() })
	if err := waitFor(5*time.Second, func() bool {
		return f.a.currentNetworkGeneration(f.a.wallNow()) > 0 &&
			f.b.currentNetworkGeneration(f.b.wallNow()) > 0 &&
			f.c1.currentNetworkGeneration(f.c1.wallNow()) > 0 &&
			f.c2.currentNetworkGeneration(f.c2.wallNow()) > 0
	}); err != nil {
		t.Fatalf("Core network monitors did not become ready: %v", err)
	}
	installV4CoordinatorFixtureService(t, f.c1)
	installV4CoordinatorFixtureService(t, f.c2)

	for _, pair := range []struct{ local, remote *Node }{
		{f.a, f.c1}, {f.a, f.c2}, {f.b, f.c1}, {f.b, f.c2},
	} {
		if err := pair.local.host.Connect(ctx, peer.AddrInfo{ID: pair.remote.host.ID(), Addrs: pair.remote.host.Addrs()}); err != nil {
			t.Fatalf("establish loopback authenticated coordinator connection: %v", err)
		}
	}
	if err := waitFor(5*time.Second, func() bool {
		for _, pair := range []struct {
			node *Node
			id   peer.ID
		}{{f.a, f.idC1}, {f.a, f.idC2}} {
			state, ok := pair.node.CachedControlState(pair.id)
			if !ok || !controlSupportsV4Coordination(state) {
				return false
			}
		}
		return true
	}); err != nil {
		t.Fatalf("Control did not expose both opted-in coordinators: %v", err)
	}
	return f
}

func installV4CoordinatorFixtureService(t *testing.T, n *Node) {
	t.Helper()
	if n.coordinationV2 != nil {
		if err := n.coordinationV2.Close(); err != nil {
			t.Fatalf("close default coordination v2 service: %v", err)
		}
	}
	generation := n.currentNetworkGeneration(n.wallNow())
	if generation == 0 {
		t.Fatal("loopback network monitor has no generation")
	}
	// The signed public-shaped address is never dialed by this fixture: both
	// participants establish real authenticated connections to coordinators
	// first, and the unavailable coordinator is denied by the local test gater.
	// It only lets the production entry/grant code exercise its signed shape.
	candidate := invite.InteractiveCandidateV3{
		ObservationID: "0102030405060708090a0b0c0d0e0f10",
		Multiaddr:     fmt.Sprintf("/ip4/9.9.9.9/udp/443/quic-v1/p2p/%s", n.PeerID()),
		Transport:     "quic-v1", Family: "ipv4", Source: "listener", Claim: "observed-unverified",
		NetworkGeneration: generation, SocketGeneration: 1,
		FreshnessTTLMillis: uint32(invite.InteractiveV6MaxTTL / time.Millisecond),
	}
	service, err := coordination.NewV2Service(n.ctx, n.host, n.host.Peerstore().PrivKey(n.host.ID()), coordination.V2ServiceOptions{
		CoordinatorOptIn:  true,
		NetworkGeneration: func() uint64 { return generation },
		LocalCandidates: func(context.Context) (uint64, []invite.InteractiveCandidateV3, error) {
			return generation, []invite.InteractiveCandidateV3{candidate}, nil
		},
	})
	if err != nil {
		t.Fatalf("install opted-in coordination v2 integration service: %v", err)
	}
	n.coordinationV2 = service
}

func installV7WSSCoordinatorFixtureService(t *testing.T, n *Node) {
	t.Helper()
	if n.coordinationV2 != nil {
		if err := n.coordinationV2.Close(); err != nil {
			t.Fatalf("close default coordination v2 service: %v", err)
		}
	}
	generation := n.currentNetworkGeneration(n.wallNow())
	if generation == 0 {
		t.Fatal("loopback network monitor has no generation")
	}
	id := n.host.ID()
	address := fmt.Sprintf("/ip4/9.9.9.9/tcp/443/tls/sni/%s/ws/p2p/%s", wssPeerSNI(id), id)
	candidate := invite.InteractiveCandidateV3{
		ObservationID: "1112131415161718191a1b1c1d1e1f20", Multiaddr: address,
		Transport: "wss", Family: "ipv4", Source: "listener", Claim: "observed-unverified",
		NetworkGeneration:  generation,
		FreshnessTTLMillis: uint32(invite.InteractiveV6MaxTTL / time.Millisecond),
	}
	service, err := coordination.NewV2Service(n.ctx, n.host, n.host.Peerstore().PrivKey(n.host.ID()), coordination.V2ServiceOptions{
		CoordinatorOptIn:  true,
		NetworkGeneration: func() uint64 { return generation },
		LocalCandidates: func(context.Context) (uint64, []invite.InteractiveCandidateV3, error) {
			return generation, []invite.InteractiveCandidateV3{candidate}, nil
		},
	})
	if err != nil {
		t.Fatalf("install opted-in WSS coordination v2 fixture: %v", err)
	}
	n.coordinationV2 = service
}

func TestInteractiveV7WSSCoordinatorFreshnessPreservesInviteSignature(t *testing.T) {
	f := newV4CoordinatorFixture(t, 30*time.Second)
	installV7WSSCoordinatorFixtureService(t, f.c1)

	uri, _, err := f.a.CreateInteractiveInviteV7(f.ctx)
	if err != nil {
		t.Fatalf("create v7 Invite with a fresh signed WSS coordinator candidate: %v", err)
	}
	value, err := invite.ParseInteractiveInviteV7URI(uri)
	if err != nil {
		t.Fatalf("parse v7 Invite with WSS coordinator candidate: %v", err)
	}
	if err := invite.VerifyInteractiveInviteV7(value); err != nil {
		t.Fatalf("verify v7 Invite with WSS coordinator candidate: %v", err)
	}
	foundWSS := false
	for _, coordinator := range value.Core.Coordinators {
		if coordinator.Coordinator != f.idC1.String() {
			continue
		}
		for _, candidate := range coordinator.Candidates {
			if candidate.Transport == "wss" && candidate.FreshnessTTLMillis > 0 && coordinator.FreshnessV7 != nil {
				foundWSS = true
			}
		}
	}
	if !foundWSS {
		t.Fatal("v7 Invite did not retain the coordinator-signed fresh WSS candidate")
	}
}

func TestInteractiveV7CoordinatorSnapshotKeepsExpiredSignedEntries(t *testing.T) {
	f := newV4CoordinatorFixture(t, 30*time.Second)
	installV7WSSCoordinatorFixtureService(t, f.c1)
	uri, session, err := f.a.createInteractiveInviteV4(f.ctx, true)
	if err != nil {
		t.Fatalf("create signed v4 core with v7 coordinator freshness: %v", err)
	}
	core, err := invite.ParseInteractiveInviteV4URI(uri)
	if err != nil || invite.VerifyInteractiveInviteV4(core) != nil {
		t.Fatalf("initial signed v4 coordinator core is invalid: %v", err)
	}
	if len(core.Coordinators) != 2 {
		t.Fatalf("v4 core has %d coordinator entries, want 2", len(core.Coordinators))
	}
	var expiring invite.InteractiveCoordinatorEntryV4
	for _, coordinator := range core.Coordinators {
		if coordinator.Coordinator == f.idC1.String() {
			expiring = coordinator
			break
		}
	}
	if expiring.Coordinator == "" || len(expiring.Candidates) != 1 || expiring.Candidates[0].Transport != "wss" {
		t.Fatalf("fixture did not produce the intended signed WSS coordinator entry: %+v", expiring)
	}

	// Model a short-lived coordinator candidate expiring between v4 core
	// signing and construction of the enclosing v7 snapshot.
	f.a.interactiveMu.Lock()
	stored := f.a.interactiveSessions[session.ID]
	if stored == nil || stored.v4 == nil || stored.v4.invite == nil {
		f.a.interactiveMu.Unlock()
		t.Fatal("signed v4 invite session was not retained")
	}
	for _, candidate := range expiring.Candidates {
		stored.candidateExpiryElapsed[interactiveV4CandidateDeadlineKey(expiring.Coordinator, candidate.ObservationID)] = f.a.monotonicElapsed() - time.Millisecond
	}
	f.a.interactiveMu.Unlock()

	snapshot := f.a.interactiveV7CoordinatorSnapshotAt(session.ID, f.a.wallNow())
	if len(snapshot) != len(core.Coordinators) {
		t.Fatalf("v7 freshness overlay changed signed v4 coordinator count: got %d want %d", len(snapshot), len(core.Coordinators))
	}
	core.Coordinators = snapshot
	if err := invite.VerifyInteractiveInviteV4(core); err != nil {
		t.Fatalf("freshness overlay invalidated the already signed v4 core: %v", err)
	}
	for _, entry := range snapshot {
		if entry.Coordinator != expiring.Coordinator {
			continue
		}
		for _, candidate := range entry.Candidates {
			if candidate.FreshnessTTLMillis != 0 {
				t.Fatalf("expired coordinator candidate retained %d ms freshness", candidate.FreshnessTTLMillis)
			}
		}
		if entry.Candidates[0].Transport != "wss" {
			t.Fatalf("expired coordinator candidate changed transport: %+v", entry.Candidates[0])
		}
		return
	}
	t.Fatal("expired WSS coordinator entry was removed from the signed v4 core")
}

func (f *v4CoordinatorFixture) createV7Invite(t *testing.T) (string, invite.InteractiveSession, []peer.ID) {
	t.Helper()
	uri, session, err := f.a.CreateInteractiveInviteV7(f.ctx)
	if err != nil {
		t.Fatalf("create default v7 Invite through opted-in coordinators: %v", err)
	}
	value, err := invite.ParseInteractiveInviteV7URI(uri)
	if err != nil {
		t.Fatalf("parse v7 Invite: %v", err)
	}
	if !containsString(value.Profile.AvailableCapabilities, "coordination-v2") ||
		!containsString(value.Profile.AvailableCapabilities, "peer-assisted-coordination") {
		t.Fatalf("v7 Invite omitted the fresh signed coordinator availability: %v", value.Profile.AvailableCapabilities)
	}
	ids := make([]peer.ID, 0, len(value.Core.Coordinators))
	for _, entry := range value.Core.Coordinators {
		if entry.FreshnessV7 == nil || len(entry.Candidates) == 0 || entry.Candidates[0].FreshnessTTLMillis == 0 {
			t.Fatalf("v7 coordinator entry omitted signed current candidate freshness: %+v", entry)
		}
		id, err := peer.Decode(entry.Coordinator)
		if err != nil {
			t.Fatalf("decode signed v7 coordinator ID: %v", err)
		}
		ids = append(ids, id)
	}
	if len(ids) != 2 || ids[0] == ids[1] {
		t.Fatalf("v7 coordinator count=%d, want two distinct signed entries", len(ids))
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i].String() < ids[j].String() })
	return uri, session, ids
}

func (f *v4CoordinatorFixture) createInvite(t *testing.T) (string, invite.InteractiveSession, []peer.ID) {
	t.Helper()
	uri, session, err := f.a.CreateInteractiveInviteV4(f.ctx)
	if err != nil {
		t.Fatalf("create v4 Invite through two opted-in coordinators: %v", err)
	}
	value, err := invite.ParseInteractiveInviteV4URI(uri)
	if err != nil {
		t.Fatalf("parse v4 Invite: %v", err)
	}
	ids := make([]peer.ID, 0, len(value.Coordinators))
	for _, entry := range value.Coordinators {
		id, err := peer.Decode(entry.Coordinator)
		if err != nil {
			t.Fatalf("decode signed coordinator ID: %v", err)
		}
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i].String() < ids[j].String() })
	if len(ids) != 2 || ids[0] == ids[1] {
		t.Fatalf("v4 Invite coordinator count=%d, want two distinct signed entries", len(ids))
	}
	return uri, session, ids
}

func (f *v4CoordinatorFixture) replaceResponderGrantHandler(t *testing.T, expectedCoordinator peer.ID) {
	t.Helper()
	if err := f.b.coordinationV2.Close(); err != nil {
		t.Fatalf("close responder's default coordination v2 service: %v", err)
	}
	service, err := coordination.NewV2Service(f.b.ctx, f.b.host, f.b.host.Peerstore().PrivKey(f.idB), coordination.V2ServiceOptions{
		ConnectCoordinator: f.b.connectV4Coordinator,
		ValidateGrant:      f.b.validateV4Grant,
		HandleGrant: func(ctx context.Context, coordinator peer.ID, grant coordination.GrantV2) error {
			if coordinator != expectedCoordinator {
				return fmt.Errorf("grant arrived from unexpected coordinator %s", coordinator)
			}
			// The gate opens only after the authenticated coordinator delivers a
			// session-bound grant; the production target dial and proof follow.
			f.gateB.Allow(f.idA)
			return f.b.receiveV4Grant(ctx, coordinator, grant)
		},
	})
	if err != nil {
		t.Fatalf("install responder coordination v2 grant handler: %v", err)
	}
	f.b.coordinationV2 = service
}

func (f *v4CoordinatorFixture) makeFirstCoordinatorUnavailable(ids []peer.ID) {
	first := ids[0]
	if first == f.idC1 {
		_ = f.c1.Close()
	} else {
		_ = f.c2.Close()
	}
	f.gateA.Block(first)
	f.gateB.Block(first)
	f.gateA.Block(f.idB)
	f.gateB.Block(f.idA)
}

func TestInteractiveV4MultiCoordinatorFailoverCoreIntegration(t *testing.T) {
	f := newV4CoordinatorFixture(t, 35*time.Second)
	uri, inviterSession, coordinators := f.createInvite(t)
	other := coordinators[1]
	if other != f.idC1 && other != f.idC2 {
		t.Fatalf("Invite authorized unexpected coordinator %s", other)
	}
	f.makeFirstCoordinatorUnavailable(coordinators)
	f.replaceResponderGrantHandler(t, coordinators[1])
	if f.a.Connected(f.idB) || f.b.Connected(f.idA) {
		t.Fatal("target connected before the multi-coordinator flow began")
	}
	started := time.Now()
	acceptURI, responderSession, err := f.b.AcceptInteractiveInviteV4(f.ctx, uri, f.idA)
	if err != nil {
		t.Fatalf("accept v4 Invite with confirmed inviter identity: %v", err)
	}
	if _, err := f.a.ConnectInteractiveInviteV4(f.ctx, acceptURI, f.idB); err != nil {
		t.Fatalf("start v4 connectivity checks with confirmed responder identity: %v", err)
	}
	if err := waitFor(20*time.Second, func() bool {
		return f.a.interactiveSession(inviterSession.ID).State == "session authenticated" &&
			f.b.interactiveSession(responderSession.ID).State != "" && f.a.Connected(f.idB) && f.b.Connected(f.idA)
	}); err != nil {
		t.Fatalf("second coordinator did not complete authenticated target session: A=%+v B=%+v deniedA=%d deniedB=%d: %v",
			f.a.interactiveSession(inviterSession.ID), f.b.interactiveSession(responderSession.ID), f.gateA.denied.Load(), f.gateB.denied.Load(), err)
	}
	if elapsed := time.Since(started); elapsed >= invite.InteractiveSessionV4CheckWindow {
		t.Fatalf("multi-coordinator session exceeded the shared check deadline: %s", elapsed)
	}
	if f.gateA.denied.Load() == 0 || f.gateB.denied.Load() == 0 {
		t.Fatalf("fixture did not block failed coordinator/direct paths before failover: denied A=%d B=%d", f.gateA.denied.Load(), f.gateB.denied.Load())
	}
	for _, node := range []*Node{f.a, f.b} {
		if got := node.interactiveV4CoordinatorAttempts(inviterSession.ID); got > interactiveV4MaxCoordinatorAttempts {
			t.Fatalf("coordinator attempt budget exceeded: %d", got)
		}
	}
	if f.a.connectionType(f.idB) != "Direct" || f.b.connectionType(f.idA) != "Direct" {
		t.Fatalf("target path was not Direct QUIC: A=%s B=%s", f.a.connectionType(f.idB), f.b.connectionType(f.idA))
	}
	for _, pair := range []struct {
		local, remote *Node
		expected      peer.ID
	}{{f.a, f.b, f.idB}, {f.b, f.a, f.idA}} {
		state, err := pair.local.ControlState(f.ctx, pair.expected)
		if err != nil || state.PeerID != pair.expected.String() {
			t.Fatalf("Control identity mismatch: got=%q expected=%q err=%v", state.PeerID, pair.expected, err)
		}
		if _, err := pair.local.Ping(f.ctx, pair.expected); err != nil {
			t.Fatalf("bidirectional Ping to authenticated target: %v", err)
		}
		message, err := pair.local.SendChat(f.ctx, pair.expected, "multi-coordinator integration ACK")
		if err != nil || message.Status != "delivered" {
			t.Fatalf("bidirectional Chat status=%q err=%v", message.Status, err)
		}
	}
	if got := f.a.interactiveSession(inviterSession.ID); got.PeerID != f.idB.String() || got.Transport == "" {
		t.Fatalf("initiator proof omitted exact target or transport: %+v", got)
	}
	if got := f.b.interactiveSession(responderSession.ID); got.PeerID != f.idA.String() || got.Direction != "responder" {
		t.Fatalf("responder session omitted confirmed inviter: %+v", got)
	}
}

func TestInteractiveV4AllCoordinatorsUnavailableTerminatesOnDeadline(t *testing.T) {
	f := newV4CoordinatorFixture(t, 12*time.Second)
	uri, inviterSession, coordinators := f.createInvite(t)
	f.makeFirstCoordinatorUnavailable(coordinators)
	for _, id := range coordinators[1:] {
		if id == f.idC1 {
			_ = f.c1.Close()
		} else if id == f.idC2 {
			_ = f.c2.Close()
		}
		f.gateA.Block(id)
		f.gateB.Block(id)
	}
	acceptURI, responderSession, err := f.b.AcceptInteractiveInviteV4(f.ctx, uri, f.idA)
	if err != nil {
		t.Fatalf("accept v4 Invite for bounded all-coordinator failure: %v", err)
	}
	if _, err := f.a.ConnectInteractiveInviteV4(f.ctx, acceptURI, f.idB); err != nil {
		t.Fatalf("start bounded all-coordinator failure checks: %v", err)
	}
	<-f.ctx.Done()
	if err := waitFor(3*time.Second, func() bool {
		return !f.a.interactiveSession(inviterSession.ID).ChecksRunning && !f.b.interactiveSession(responderSession.ID).ChecksRunning
	}); err != nil {
		t.Fatalf("all-unavailable coordinator workers did not clean up at the common deadline: %v", err)
	}
	if f.a.Connected(f.idB) || f.b.Connected(f.idA) {
		t.Fatal("all-coordinator-unavailable control established an authenticated target connection")
	}
	for _, node := range []*Node{f.a, f.b} {
		if got := node.interactiveV4CoordinatorAttempts(inviterSession.ID); got > interactiveV4MaxCoordinatorAttempts {
			t.Fatalf("all-unavailable coordinator attempts exceeded the hard cap: %d", got)
		}
		if got := node.interactiveSession(inviterSession.ID); got.State == "session authenticated" {
			t.Fatal("all-unavailable control incorrectly completed session proof")
		}
	}
}

func TestInteractiveV7CoordinatorFreshnessAndFailoverCoreIntegration(t *testing.T) {
	f := newV4CoordinatorFixture(t, 35*time.Second)
	uri, inviterSession, coordinators := f.createV7Invite(t)
	f.makeFirstCoordinatorUnavailable(coordinators)
	f.replaceResponderGrantHandler(t, coordinators[1])
	acceptURI, responderSession, err := f.b.ProcessInteractiveInviteV7(f.ctx, uri, f.idA)
	if err != nil {
		t.Fatalf("accept v7 Invite with coordinator snapshot: %v", err)
	}
	accept, err := invite.ParseInteractiveAcceptV7URI(acceptURI, uri)
	if err != nil {
		t.Fatalf("verify v7 Accept: %v", err)
	}
	if !containsString(accept.Profile.AvailableCapabilities, "coordination-v2") {
		t.Fatalf("v7 Accept did not preserve symmetric coordinator capability: %v", accept.Profile.AvailableCapabilities)
	}
	if _, _, err := f.a.ProcessInteractiveInviteV7(f.ctx, acceptURI, f.idB); err != nil {
		t.Fatalf("process v7 Accept: %v", err)
	}
	if err := waitFor(20*time.Second, func() bool {
		return f.a.interactiveSession(inviterSession.ID).State == "session authenticated" &&
			f.b.interactiveSession(responderSession.ID).State != "" && f.a.Connected(f.idB) && f.b.Connected(f.idA)
	}); err != nil {
		t.Fatalf("fresh v7 coordinator failover did not complete target proof: A=%+v B=%+v coordinator_attempts=%d/%d fresh_entries=%d/%d coordinator_events=%v/%v deniedA=%d deniedB=%d: %v",
			f.a.interactiveSession(inviterSession.ID), f.b.interactiveSession(responderSession.ID),
			f.a.interactiveV4CoordinatorAttempts(inviterSession.ID), f.b.interactiveV4CoordinatorAttempts(responderSession.ID),
			len(f.a.interactiveV4CoordinatorEntries(inviterSession.ID)), len(f.b.interactiveV4CoordinatorEntries(responderSession.ID)),
			interactiveCoordinatorFailureEvents(f.a), interactiveCoordinatorFailureEvents(f.b),
			f.gateA.denied.Load(), f.gateB.denied.Load(), err)
	}
	if f.a.connectionType(f.idB) != "Direct" || f.b.connectionType(f.idA) != "Direct" {
		t.Fatalf("coordinator path incorrectly replaced authenticated target Direct: A=%s B=%s", f.a.connectionType(f.idB), f.b.connectionType(f.idA))
	}
	if f.gateA.denied.Load() == 0 || f.gateB.denied.Load() == 0 {
		t.Fatalf("fixture did not fail the first coordinator/direct paths: denied A=%d B=%d", f.gateA.denied.Load(), f.gateB.denied.Load())
	}
	if f.a.interactiveV4CoordinatorAttempts(inviterSession.ID) == 0 || f.b.interactiveV4CoordinatorAttempts(responderSession.ID) == 0 {
		t.Fatalf("v7 ICE delayed the still-fresh coordinator stage: attempts=%d/%d",
			f.a.interactiveV4CoordinatorAttempts(inviterSession.ID), f.b.interactiveV4CoordinatorAttempts(responderSession.ID))
	}
	if !strings.Contains(f.a.interactiveSession(inviterSession.ID).ConnectivityStrategyTrace, "interactive-ice|failed|") ||
		!strings.Contains(f.b.interactiveSession(responderSession.ID).ConnectivityStrategyTrace, "interactive-ice|failed|") {
		t.Fatalf("bounded ICE stage was not attempted before coordinator failover: A=%s B=%s",
			f.a.interactiveSession(inviterSession.ID).ConnectivityStrategyTrace,
			f.b.interactiveSession(responderSession.ID).ConnectivityStrategyTrace)
	}
	if !hasInteractiveCoordinatorEvent(f.a, "interactive-v4-coordinator-grant-authorized") ||
		!hasInteractiveCoordinatorEvent(f.b, "interactive-v4-coordinator-grant-received") {
		t.Fatalf("authenticated coordinator grant path was not exercised: A=%v B=%v",
			interactiveCoordinatorFailureEvents(f.a), interactiveCoordinatorFailureEvents(f.b))
	}
	for _, pair := range []struct {
		local, remote *Node
		expected      peer.ID
	}{{f.a, f.b, f.idB}, {f.b, f.a, f.idA}} {
		if _, err := pair.local.Ping(f.ctx, pair.expected); err != nil {
			t.Fatalf("post-proof target Ping: %v", err)
		}
	}
}

func interactiveCoordinatorFailureEvents(n *Node) []string {
	var events []string
	for _, event := range n.RecentEvents(200) {
		if strings.HasPrefix(event.Kind, "interactive-v4-coordinator-") {
			if event.Error != "" {
				events = append(events, event.Kind+":"+event.Error)
			} else {
				events = append(events, event.Kind)
			}
		}
	}
	return events
}

func hasInteractiveCoordinatorEvent(n *Node, kind string) bool {
	for _, event := range n.RecentEvents(200) {
		if event.Kind == kind {
			return true
		}
	}
	return false
}

func containsString(values []string, value string) bool {
	for _, current := range values {
		if current == value {
			return true
		}
	}
	return false
}
