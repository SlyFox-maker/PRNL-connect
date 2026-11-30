package node

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/libp2p/go-libp2p/core/crypto"
	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peer"
	ma "github.com/multiformats/go-multiaddr"
	"github.com/pornaul/pornaul/internal/coordination"
)

func TestRecoveryAutomaticallyCoordinatesAfterDirectDialFailure(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	newKey := func() crypto.PrivKey {
		t.Helper()
		key, _, err := crypto.GenerateEd25519Key(nil)
		if err != nil {
			t.Fatal(err)
		}
		return key
	}
	keyA, keyB, keyC1, keyC2 := newKey(), newKey(), newKey(), newKey()
	idA, _ := peer.IDFromPrivateKey(keyA)
	idB, _ := peer.IDFromPrivateKey(keyB)
	idC1, _ := peer.IDFromPrivateKey(keyC1)
	idC2, _ := peer.IDFromPrivateKey(keyC2)
	start := func(key crypto.PrivKey, blocked peer.ID) *Node {
		t.Helper()
		n, err := StartWithOptions(ctx, key, Options{
			ListenAddresses: []string{"/ip4/127.0.0.1/udp/0/quic-v1"},
			Version:         "0.5.9", RelayDiagnostic: true, BlockDirectPeer: blocked.String(), DisableHolePunching: true,
		})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = n.Close() })
		return n
	}
	badKey, goodKey := keyC1, keyC2
	if idC1.String() > idC2.String() {
		badKey, goodKey = keyC2, keyC1
		idC1, idC2 = idC2, idC1
	}
	badCoordinator, goodCoordinator := start(badKey, idB), start(goodKey, "")
	a := start(keyA, idB)
	b := start(keyB, idA)
	// Hold both Recovery attempts until the fixture has installed the intended
	// coordinator ranking. Discovery can now learn B as soon as the DHT links
	// are formed, so relying on a later explicit hint would race the test setup.
	a.recoveryMu.Lock()
	a.retries[b.host.ID()] = retryState{next: time.Now().Add(time.Minute)}
	a.recoveryMu.Unlock()
	b.recoveryMu.Lock()
	b.retries[a.host.ID()] = retryState{next: time.Now().Add(time.Minute)}
	b.recoveryMu.Unlock()
	connect := func(from, to *Node) {
		t.Helper()
		if err := from.host.Connect(ctx, peer.AddrInfo{ID: to.host.ID(), Addrs: to.host.Addrs()}); err != nil {
			t.Fatal(err)
		}
	}
	connect(a, badCoordinator)
	connect(a, goodCoordinator)
	connect(b, goodCoordinator)
	if err := waitFor(5*time.Second, func() bool {
		_, badKnown := a.control.RemoteState(badCoordinator.host.ID())
		_, goodKnown := a.control.RemoteState(goodCoordinator.host.ID())
		return badKnown && goodKnown
	}); err != nil {
		t.Fatalf("coordinator control states were not ready: %v", err)
	}
	// Simulate an authenticated DHT hint. The direct connection remains
	// blocked by the per-peer test gate until Recovery invokes coordination.
	a.noteDiscovered(peer.AddrInfo{ID: b.host.ID(), Addrs: b.host.Addrs()})
	// Seed one controlled negative result before enabling A's automatic
	// Recovery. Discovery can learn B immediately now, so waiting for the
	// background worker to race into the unsuitable coordinator was flaky.
	if _, err := a.coordination.Coordinate(ctx, b.host.ID(), []peer.ID{badCoordinator.host.ID()}); err == nil || !strings.Contains(err.Error(), "coordinator is not connected to target") {
		t.Fatalf("expected the coordinator to reject a target it cannot reach, got %v", err)
	}
	a.cacheCoordinatorRejections(b.host.ID())
	negativeKey := coordinationNegativeKey(b.host.ID(), badCoordinator.host.ID())
	a.recoveryMu.Lock()
	negative := a.coordinationNegative[negativeKey]
	delete(a.retries, b.host.ID())
	a.recoveryMu.Unlock()
	if negative.failures != 1 || !negative.next.After(time.Now()) {
		t.Fatalf("first target-connectivity rejection was not cached with backoff: %+v", negative)
	}
	a.wakeRecovery()
	if err := waitFor(20*time.Second, func() bool {
		return a.host.Network().Connectedness(b.host.ID()) == network.Connected && b.host.Network().Connectedness(a.host.ID()) == network.Connected
	}); err != nil {
		t.Fatalf("automatic recovery did not coordinate the peer: recovery=%+v sessions=%+v stats=%+v", a.Snapshot().Recovery, a.Snapshot().Coordination, a.Snapshot().CoordinationStats)
	}
	if a.testGate.blocked != b.host.ID() {
		t.Fatal("test invariant lost: ordinary direct dialing was not blocked")
	}
	if a.connectionCounts(b.host.ID()).direct == 0 {
		t.Fatal("coordination did not establish a direct QUIC connection")
	}
	if _, err := a.Ping(ctx, b.host.ID()); err != nil {
		t.Fatalf("Ping after automatic coordination: %v", err)
	}
	var status PeerRecoveryStatus
	if err := waitFor(5*time.Second, func() bool {
		for _, summary := range a.Snapshot().KnownPeers {
			if summary.PeerID == b.host.ID() {
				status = summary.Recovery
				return status.LastSuccessfulStrategy == "coordinated-quic"
			}
		}
		return false
	}); err != nil {
		t.Fatalf("automatic coordinated strategy was not recorded: %+v", status)
	}
	if status.LastSuccessfulStrategy != "coordinated-quic" {
		t.Fatalf("automatic strategy was not recorded: %+v", status)
	}
	var successfulCoordinator peer.ID
	for _, session := range a.Snapshot().Coordination {
		if session.Peer == b.PeerID() && session.State == coordination.StateConnected {
			successfulCoordinator = parsePeer(session.Coordinator)
		}
	}
	if successfulCoordinator != goodCoordinator.host.ID() {
		t.Fatalf("Recovery did not fall back to the alternate coordinator: got %s want %s; sessions=%+v", successfulCoordinator, goodCoordinator.PeerID(), a.Snapshot().Coordination)
	}
	a.cacheCoordinatorRejections(b.host.ID())
	a.recoveryMu.Lock()
	unchanged := a.coordinationNegative[negativeKey]
	a.recoveryMu.Unlock()
	if unchanged.failures != negative.failures {
		t.Fatalf("same retained rejection was counted repeatedly: before=%+v after=%+v", negative, unchanged)
	}
	for _, candidate := range a.coordinationCoordinators(b.host.ID()) {
		if candidate == badCoordinator.host.ID() {
			t.Fatal("coordinator that rejected target connectivity was not temporarily suppressed")
		}
	}
}

func TestCoordinatorRejectionRechecksAfterMaterialTargetHintChange(t *testing.T) {
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	state := coordinatorRejectionState{
		failures:          4,
		next:              now.Add(5 * time.Minute),
		lastFailureSeen:   now,
		lastHintRecheck:   now,
		targetFingerprint: "revision-1/address-a",
	}
	if coordinatorTargetHintChanged(&state, "revision-1/address-a", now.Add(10*time.Second)) {
		t.Fatal("duplicate target information changed the rejection cache")
	}
	if !coordinatorTargetHintChanged(&state, "revision-2/address-b", now.Add(10*time.Second)) {
		t.Fatal("changed target dial hint did not trigger a re-evaluation")
	}
	if want := now.Add(45 * time.Second); !state.next.Equal(want) {
		t.Fatalf("first re-evaluation time = %s, want bounded cooldown %s", state.next, want)
	}
	if state.failures != 4 {
		t.Fatalf("fresh hint reset coordinator failure history: %d", state.failures)
	}
	if !coordinatorTargetHintChanged(&state, "revision-3/address-c", now.Add(20*time.Second)) {
		t.Fatal("second material target hint change was ignored")
	}
	if want := now.Add(55 * time.Second); !state.next.Equal(want) {
		t.Fatalf("repeated hint change bypassed pair cooldown: next=%s want=%s", state.next, want)
	}
}

func TestIdentifyQUICObservationBecomesUnverifiedCoordinationHint(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	newNode := func() *Node {
		t.Helper()
		key, _, err := crypto.GenerateEd25519Key(nil)
		if err != nil {
			t.Fatal(err)
		}
		n, err := StartWithOptions(ctx, key, Options{ListenAddresses: []string{"/ip4/127.0.0.1/udp/0/quic-v1"}, DisableHolePunching: true})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = n.Close() })
		return n
	}
	a, b := newNode(), newNode()
	if err := a.host.Connect(ctx, peer.AddrInfo{ID: b.host.ID(), Addrs: b.host.Addrs()}); err != nil {
		t.Fatal(err)
	}
	connections := a.host.Network().ConnsToPeer(b.host.ID())
	if len(connections) == 0 {
		t.Fatal("expected an authenticated QUIC connection")
	}
	socketID, generation := a.identifySocket(connections[0].LocalMultiaddr())
	if socketID == "" || generation == 0 {
		t.Fatalf("could not bind Identify to the local shared UDP socket: %s", connections[0].LocalMultiaddr())
	}
	observed := ma.StringCast("/ip4/1.1.1.1/udp/53000/quic-v1")
	if !a.reachability.observeOnSocket(observed, b.host.ID(), "libp2p-quic-v1", socketID, generation, time.Now()) {
		t.Fatal("Identify observation was not recorded")
	}
	a.refreshCoordinationCandidates()
	candidates := a.coordCandidates.ForPeer(a.host.ID(), time.Now())
	var observedCandidate coordination.Candidate
	for _, candidate := range candidates {
		if candidate.Source != coordination.SourceObserved {
			continue
		}
		if candidate.Verification != "unverified" || candidate.SocketID != socketID || candidate.SocketGeneration != generation {
			t.Fatalf("candidate did not preserve unverified socket provenance: %+v", candidate)
		}
		observedCandidate = candidate
		break
	}
	if observedCandidate.PeerID == "" {
		t.Fatalf("no unverified observed endpoint candidate was created: %+v", a.coordCandidates.Diagnostics(a.host.ID()))
	}
	a.reachability.setNetworkGeneration(a.reachability.snapshot(time.Now()).NetworkGeneration + 1)
	a.refreshCoordinationCandidates()
	if got := a.reachability.snapshot(time.Now()).Observed[0].Status; got != "stale · unconfirmed" {
		t.Fatalf("previous-generation endpoint did not remain marked stale: %q", got)
	}
	for _, candidate := range a.coordCandidates.ForPeer(a.host.ID(), time.Now()) {
		if candidate.Source == coordination.SourceObserved && candidate.Address == observedCandidate.Address {
			t.Fatalf("stale observation remained eligible for coordination: %+v", candidate)
		}
	}
	if !a.reachability.observeOnSocket(observed, b.host.ID(), "libp2p-quic-v1", socketID, generation, time.Now()) {
		t.Fatal("fresh Identify observation after a network change was not recognized")
	}
	a.refreshCoordinationCandidates()
	time.Sleep(5 * time.Millisecond)
	if a.reachability.observeOnSocket(observed, b.host.ID(), "libp2p-quic-v1", socketID, generation, time.Now()) {
		t.Fatal("refreshing a duplicate Identify observation unexpectedly created a new record")
	}
	a.refreshCoordinationCandidates()
	refreshed := false
	for _, candidate := range a.coordCandidates.ForPeer(a.host.ID(), time.Now()) {
		if candidate.Source == coordination.SourceObserved && candidate.Address == observedCandidate.Address {
			if !candidate.ExpiresAt.After(observedCandidate.ExpiresAt) {
				t.Fatalf("duplicate Identify observation did not extend candidate expiry: before=%s after=%s", observedCandidate.ExpiresAt, candidate.ExpiresAt)
			}
			refreshed = true
			break
		}
	}
	if !refreshed {
		t.Fatal("refreshed Identify candidate was missing")
	}
}
