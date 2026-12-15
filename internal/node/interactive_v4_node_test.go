package node

import (
	"context"
	"fmt"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/libp2p/go-libp2p/core/peer"
	ma "github.com/multiformats/go-multiaddr"
	"github.com/pornaul/pornaul/internal/invite"
)

func TestInteractiveV4ProofRateBucketAllowsBoundedBurstAndRefills(t *testing.T) {
	node := &Node{}
	runtime := &interactiveV3Runtime{}
	remote := peer.ID("test-proof-peer")
	if err := node.checkInteractiveV4ProofRateLocked(runtime, remote, 0); err != nil {
		t.Fatalf("initial non-consuming rate check failed: %v", err)
	}
	if len(runtime.proofV4Rate) != 0 {
		t.Fatal("non-consuming check allocated rate state")
	}
	for index := 0; index < interactiveV4ProofPeerBurst; index++ {
		if err := node.consumeInteractiveV4ProofRateLocked(runtime, remote, 0); err != nil {
			t.Fatalf("bounded burst token %d rejected: %v", index+1, err)
		}
	}
	if err := node.consumeInteractiveV4ProofRateLocked(runtime, remote, 0); err == nil {
		t.Fatal("proof burst exceeded the per-peer bound")
	}
	if err := node.consumeInteractiveV4ProofRateLocked(runtime, remote, interactiveV3ProofPeerInterval); err != nil {
		t.Fatalf("one token did not refill at the existing interval: %v", err)
	}
	if got := runtime.proofV4Rate[remote].tokens; got != 0 {
		t.Fatalf("unexpected token count after one refill/use: %d", got)
	}
}

func TestInteractiveV4ProofRateBucketSerializesConcurrentValidSessions(t *testing.T) {
	node := &Node{}
	runtime := &interactiveV3Runtime{}
	remote := peer.ID("concurrent-proof-peer")
	errCh := make(chan error, interactiveV4ProofPeerBurst)
	var workers sync.WaitGroup
	for range interactiveV4ProofPeerBurst {
		workers.Add(1)
		go func() {
			defer workers.Done()
			node.interactiveMu.Lock()
			err := node.consumeInteractiveV4ProofRateLocked(runtime, remote, 0)
			node.interactiveMu.Unlock()
			errCh <- err
		}()
	}
	workers.Wait()
	close(errCh)
	for err := range errCh {
		if err != nil {
			t.Fatalf("one of the admitted concurrent sessions was rate-limited: %v", err)
		}
	}
	if got := runtime.proofV4Rate[remote].tokens; got != 0 {
		t.Fatalf("concurrent admission did not consume the entire bounded burst: %d tokens remain", got)
	}
	if err := node.consumeInteractiveV4ProofRateLocked(runtime, remote, 0); err == nil {
		t.Fatal("concurrent burst allowed more sessions than the per-peer cap")
	}
}

func TestSharedQUICAndPRNLSTUNDispatchConcurrentlyWithoutPacketTheft(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	keyA, idA := newInteractiveNodeKey(t)
	keyB, idB := newInteractiveNodeKey(t)
	options := Options{ListenAddresses: []string{"/ip4/127.0.0.1/udp/0/quic-v1"},
		RelayDiagnostic: true, STUNMode: "enabled", RelayMode: "disabled", DisableHolePunching: true, Version: "0.5.17.5.2"}
	a, err := StartWithOptions(ctx, keyA, options)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = a.Close() })
	b, err := StartWithOptions(ctx, keyB, options)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = b.Close() })

	inviteURI, session, err := a.CreateInteractiveInviteV4(ctx)
	if err != nil {
		t.Fatal(err)
	}
	acceptURI, _, err := b.AcceptInteractiveInviteV4(ctx, inviteURI, idA)
	if err != nil {
		t.Fatal(err)
	}
	remoteSTUN, err := b.stun.LocalAddr(0)
	if err != nil {
		t.Fatal(err)
	}
	provider, ok := remoteSTUN.(*net.UDPAddr)
	if !ok {
		t.Fatalf("shared socket did not preserve UDP local endpoint: %T", remoteSTUN)
	}

	const concurrentProbes = 8
	probeResults := make(chan error, concurrentProbes)
	var probes sync.WaitGroup
	for i := 0; i < concurrentProbes; i++ {
		probes.Add(1)
		go func(index int) {
			defer probes.Done()
			probeCtx, probeCancel := context.WithTimeout(ctx, 3*time.Second)
			defer probeCancel()
			mapped, _, err := a.stun.Probe(probeCtx, 0, provider)
			if err == nil && (mapped.Port < 1 || len(mapped.IP) == 0) {
				err = fmt.Errorf("probe %d returned invalid mapped endpoint", index)
			}
			probeResults <- err
		}(i)
	}
	connectDone := make(chan error, 1)
	go func() {
		_, err := a.ConnectInteractiveInviteV4(ctx, acceptURI, idB)
		connectDone <- err
	}()
	for i := 0; i < concurrentProbes; i++ {
		if err := <-probeResults; err != nil {
			t.Errorf("concurrent PRNL STUN probe: %v", err)
		}
	}
	probes.Wait()
	if err := <-connectDone; err != nil {
		t.Fatalf("authenticated Invite v4 connection during STUN traffic: %v", err)
	}
	if err := waitFor(5*time.Second, func() bool {
		return a.interactiveSession(session.ID).State == "session authenticated" && a.Connected(idB) && b.Connected(idA)
	}); err != nil {
		t.Fatalf("QUIC connection did not retain authenticated target proof: state=%+v: %v", a.interactiveSession(session.ID), err)
	}
	if _, err := a.Ping(ctx, idB); err != nil {
		t.Fatalf("Control/Ping after concurrent QUIC and STUN: %v", err)
	}
	if counts := a.stun.Counters(); counts.Probes != concurrentProbes || counts.Failures != 0 {
		t.Fatalf("PRNL STUN probe results were lost or duplicated: %+v", counts)
	}
}

type v4TransientDialGate struct {
	recoveryAddressPolicy
	target   peer.ID
	allowed  atomic.Bool
	attempts atomic.Int32
	denials  atomic.Int32
}

func (g *v4TransientDialGate) InterceptAddrDial(id peer.ID, address ma.Multiaddr) bool {
	if id == g.target {
		g.attempts.Add(1)
		if !g.allowed.Load() {
			g.denials.Add(1)
			return false
		}
	}
	return g.recoveryAddressPolicy.InterceptAddrDial(id, address)
}

func TestInteractiveV4UnpinnedConsentConnectAndProof(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 35*time.Second)
	defer cancel()
	keyA, idA := newInteractiveNodeKey(t)
	keyB, idB := newInteractiveNodeKey(t)
	a := startV3DiagnosticNode(t, ctx, keyA)
	b := startV3DiagnosticNode(t, ctx, keyB)

	inviteURI, inviterSession, err := a.CreateInteractiveInviteV4(ctx)
	if err != nil {
		t.Fatal(err)
	}
	parsedInvite, err := invite.ParseInteractiveInviteV4URI(inviteURI)
	if err != nil || parsedInvite.Initiator != idA.String() || len(parsedInvite.Coordinators) != 0 {
		t.Fatalf("v4 creation did not produce a valid unpinned Invite: coordinators=%d err=%v", len(parsedInvite.Coordinators), err)
	}
	if inviterSession.ProtocolVersion != invite.InteractiveSessionV4Schema || inviterSession.PeerID != "" {
		t.Fatalf("new Invite unexpectedly pinned a recipient: %+v", inviterSession)
	}

	if _, _, err := b.AcceptInteractiveInviteV4(ctx, inviteURI, idB); err == nil || !strings.Contains(err.Error(), "signer Peer ID") {
		t.Fatalf("responder accepted without confirming the signed inviter identity: %v", err)
	}
	if b.Connected(idA) {
		t.Fatal("wrong-identity rejection initiated a connection")
	}
	acceptURI, responderSession, err := b.AcceptInteractiveInviteV4(ctx, inviteURI, idA)
	if err != nil {
		t.Fatal(err)
	}
	parsedAccept, err := invite.ParseInteractiveAcceptV4URI(acceptURI)
	if err != nil || parsedAccept.Responder != idB.String() || parsedAccept.Initiator != idA.String() {
		t.Fatalf("Accept did not bind both confirmed identities: err=%v", err)
	}
	if responderSession.ID != inviterSession.ID || responderSession.Direction != "responder" {
		t.Fatalf("responder session is not bound to the Invite: %+v", responderSession)
	}
	if _, err := a.ConnectInteractiveInviteV4(ctx, acceptURI, idA); err == nil || !strings.Contains(err.Error(), "responder Peer ID") {
		t.Fatalf("initiator connected without confirming the signed responder identity: %v", err)
	}
	if got := a.interactiveSession(inviterSession.ID); got.Attempts != 0 {
		t.Fatalf("wrong responder confirmation consumed the initiator's dial budget: %+v", got)
	}
	if _, err := a.ConnectInteractiveInviteV4(ctx, acceptURI, idB); err != nil {
		t.Fatal(err)
	}
	if err := waitFor(12*time.Second, func() bool {
		return a.interactiveSession(inviterSession.ID).State == "session authenticated" && a.Connected(idB)
	}); err != nil {
		t.Fatalf("v4 did not complete authenticated target proof: session=%+v connected=%t: %v", a.interactiveSession(inviterSession.ID), a.Connected(idB), err)
	}
	if got := a.interactiveSession(inviterSession.ID); got.PeerID != idB.String() || got.Transport == "" {
		t.Fatalf("authenticated v4 session lost peer or transport: %+v", got)
	}
	if got := b.interactiveSession(responderSession.ID); got.PeerID != idA.String() || !strings.Contains(got.State, "proof response sent") {
		t.Fatalf("responder did not retain the authenticated Invite proof result: %+v", got)
	}
	a.interactiveMu.Lock()
	coordinatorAttempts := a.interactiveSessions[inviterSession.ID].v4.coordinatorAttempts
	a.interactiveMu.Unlock()
	if coordinatorAttempts != 0 {
		t.Fatalf("direct v4 success attempted unnecessary coordinators: %d", coordinatorAttempts)
	}
	attempts := a.interactiveSession(inviterSession.ID).Attempts
	if _, err := a.ConnectInteractiveInviteV4(ctx, acceptURI, idB); err != nil {
		t.Fatalf("repeated connect for the authenticated Accept should be idempotent: %v", err)
	}
	if got := a.interactiveSession(inviterSession.ID); got.Attempts != attempts || got.State != "session authenticated" {
		t.Fatalf("repeated connect restarted an authenticated v4 session: before=%d after=%+v", attempts, got)
	}
	proofRequest, err := invite.NewInteractiveSessionProofRequestV4(keyA, parsedInvite, parsedAccept)
	if err != nil {
		t.Fatal(err)
	}
	proofFrame, err := invite.MarshalInteractiveSessionProofRequestV4(proofRequest)
	if err != nil {
		t.Fatal(err)
	}
	b.interactiveMu.Lock()
	initialRate, hadRate := b.interactiveV3RuntimeLocked().proofV4Rate[idA]
	b.interactiveMu.Unlock()
	badSignature := proofRequest
	badSignature.Signature = append([]byte(nil), proofRequest.Signature...)
	badSignature.Signature[0] ^= 0x80
	if _, err := b.acceptInteractiveV4Proof(badSignature, proofFrame, idA); err == nil {
		t.Fatal("proof with an invalid signature was accepted")
	}
	b.interactiveMu.Lock()
	currentRate, hasRate := b.interactiveV3RuntimeLocked().proofV4Rate[idA]
	if hasRate != hadRate || hadRate && currentRate.tokens != initialRate.tokens {
		b.interactiveMu.Unlock()
		t.Fatal("invalid proof consumed or allocated peer rate-limit state")
	}
	b.interactiveMu.Unlock()
	firstResponse, err := b.acceptInteractiveV4Proof(proofRequest, proofFrame, idA)
	if err != nil {
		t.Fatalf("valid proof request was rejected after invalid signature: %v", err)
	}
	replayedResponse, err := b.acceptInteractiveV4Proof(proofRequest, proofFrame, idA)
	if err != nil || string(firstResponse.Signature) != string(replayedResponse.Signature) {
		t.Fatalf("identical proof retry was not idempotent: err=%v", err)
	}
	changedNoncePayload := proofRequest
	changedNoncePayload.TranscriptHash = strings.Repeat("0", 64)
	changedFrame := append(append([]byte(nil), proofFrame...), 0)
	if _, err := b.acceptInteractiveV4Proof(changedNoncePayload, changedFrame, idA); err == nil || !strings.Contains(err.Error(), "nonce was replayed") {
		t.Fatalf("same proof nonce with changed signed bytes was not rejected: %v", err)
	}
}

func TestInteractiveV4DirectTCPGenesisProof(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	keyA, idA := newInteractiveNodeKey(t)
	keyB, idB := newInteractiveNodeKey(t)
	a := startV3DiagnosticNodeOn(t, ctx, keyA, "/ip4/127.0.0.1/tcp/0")
	b := startV3DiagnosticNodeOn(t, ctx, keyB, "/ip4/127.0.0.1/tcp/0")
	inviteURI, session, err := a.CreateInteractiveInviteV4(ctx)
	if err != nil {
		t.Fatal(err)
	}
	acceptURI, _, err := b.AcceptInteractiveInviteV4(ctx, inviteURI, idA)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.ConnectInteractiveInviteV4(ctx, acceptURI, idB); err != nil {
		t.Fatal(err)
	}
	if err := waitFor(12*time.Second, func() bool {
		return a.interactiveSession(session.ID).State == "session authenticated" && a.Connected(idB)
	}); err != nil {
		t.Fatalf("v4 TCP Genesis did not complete proof: %v state=%+v", err, a.interactiveSession(session.ID))
	}
	for _, conn := range a.host.Network().ConnsToPeer(b.host.ID()) {
		if conn.Stat().Limited {
			continue
		}
		if transportFor(conn.RemoteMultiaddr()) != "libp2p-tcp" {
			t.Fatalf("v4 TCP-only Genesis used unexpected transport: %s", conn.RemoteMultiaddr())
		}
		return
	}
	t.Fatal("v4 authenticated session has no direct TCP connection")
}

func TestInteractiveV4RetriesDirectGenesisAfterTransientDialDenial(t *testing.T) {
	setTestConfigRootForGenesis(t)
	ctx, cancel := context.WithTimeout(context.Background(), 22*time.Second)
	defer cancel()
	keyA, idA := newInteractiveNodeKey(t)
	keyB, idB := newInteractiveNodeKey(t)
	gateA := &v4TransientDialGate{target: idB}
	gateB := &v4TransientDialGate{target: idA}
	options := Options{
		ListenAddresses: []string{"/ip4/127.0.0.1/udp/0/quic-v1"},
		PortMappingMode: "disabled", RelayDiagnostic: true,
		STUNMode: "disabled", RelayMode: "disabled", DisableHolePunching: true,
		testConnectionGater: gateA,
	}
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

	inviteURI, session, err := a.CreateInteractiveInviteV4(ctx)
	if err != nil {
		t.Fatal(err)
	}
	value, err := invite.ParseInteractiveInviteV4URI(inviteURI)
	if err != nil || len(value.Coordinators) != 0 || len(value.State.Candidates) == 0 {
		t.Fatalf("the no-coordinator fixture must contain direct candidates: candidates=%d coordinators=%d err=%v", len(value.State.Candidates), len(value.Coordinators), err)
	}
	acceptURI, _, err := b.AcceptInteractiveInviteV4(ctx, inviteURI, idA)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.ConnectInteractiveInviteV4(ctx, acceptURI, idB); err != nil {
		t.Fatal(err)
	}
	if err := waitFor(5*time.Second, func() bool {
		return gateA.attempts.Load() > 0 && gateB.attempts.Load() > 0
	}); err != nil {
		t.Fatal("both initial direct dials were not observed by the task-local gates")
	}
	if gateA.denials.Load() == 0 || gateB.denials.Load() == 0 {
		t.Fatal("the test did not deny the first direct dial from each participant")
	}
	gateA.allowed.Store(true)
	gateB.allowed.Store(true)

	if err := waitFor(6*time.Second, func() bool {
		return a.interactiveSession(session.ID).Attempts >= 2 || b.interactiveSession(session.ID).Attempts >= 2 || a.interactiveSession(session.ID).State == "session authenticated"
	}); err != nil {
		a.CancelInteractiveSession(session.ID)
		b.CancelInteractiveSession(session.ID)
		t.Fatal("v4 did not make a bounded retry after the first direct dials were denied")
	}
	if !a.Connected(idB) || a.interactiveSession(session.ID).State != "session authenticated" {
		if err := waitFor(6*time.Second, func() bool {
			return a.Connected(idB) && a.interactiveSession(session.ID).State == "session authenticated"
		}); err != nil {
			a.CancelInteractiveSession(session.ID)
			b.CancelInteractiveSession(session.ID)
			t.Fatal("v4 did not complete authenticated target proof after its direct retry")
		}
	}
	if !a.Connected(idB) || a.interactiveSession(session.ID).State != "session authenticated" {
		a.CancelInteractiveSession(session.ID)
		b.CancelInteractiveSession(session.ID)
		t.Fatal("v4 did not retry direct Genesis after the transient first-dial denial")
	}
	if err := a.verifyControlAndPing(ctx, idB); err != nil {
		t.Fatalf("Control/Ping failed after v4 target proof: %v", err)
	}
}

func TestInteractiveV4ConnectivityAttemptsReserveProofAndRelay(t *testing.T) {
	if got, want := interactiveV4DirectDialLimit(false), interactiveDialRounds-1; got != want {
		t.Fatalf("v4 direct dial limit without Relay=%d, want %d to reserve proof", got, want)
	}
	if got, want := interactiveV4DirectDialLimit(true), interactiveDialRounds-2; got != want {
		t.Fatalf("v4 direct dial limit with Relay=%d, want %d to reserve Relay and proof", got, want)
	}
}

func TestInteractiveV4CoordinatorAttemptsAreCappedAtThree(t *testing.T) {
	n := &Node{interactiveSessions: map[string]*interactiveSessionEntry{
		"bounded": {v4: &interactiveV4Session{}},
	}}
	for i := 0; i < interactiveV4MaxCoordinatorAttempts+4; i++ {
		n.incrementInteractiveV4CoordinatorAttempt("bounded")
	}
	if got := n.interactiveV4CoordinatorAttempts("bounded"); got != interactiveV4MaxCoordinatorAttempts {
		t.Fatalf("coordinator attempts=%d, want hard limit %d", got, interactiveV4MaxCoordinatorAttempts)
	}
	if got := n.interactiveV4CoordinatorAttempts("missing"); got != interactiveV4MaxCoordinatorAttempts {
		t.Fatalf("missing v4 session must report exhausted coordinator budget, got %d", got)
	}
}

func TestInteractiveV4CoordinatorContextCancelsAfterAuthenticatedTargetConnect(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	keyA, _ := newInteractiveNodeKey(t)
	keyB, _ := newInteractiveNodeKey(t)
	a := startV3DiagnosticNode(t, ctx, keyA)
	b := startV3DiagnosticNode(t, ctx, keyB)

	attemptCtx, stopWatching := a.contextUntilInteractivePeerConnection(ctx, b.host.ID())
	defer stopWatching()
	connectErr := a.host.Connect(attemptCtx, peer.AddrInfo{ID: b.host.ID(), Addrs: b.host.Addrs()})
	if connectErr != nil && !a.Connected(b.host.ID()) {
		t.Fatalf("direct authenticated target connection failed: %v", connectErr)
	}
	if err := waitFor(3*time.Second, func() bool {
		return a.Connected(b.host.ID()) && attemptCtx.Err() == context.Canceled
	}); err != nil {
		t.Fatalf("authenticated target connection did not cancel the coordinator attempt context: connected=%t context=%v: %v",
			a.Connected(b.host.ID()), attemptCtx.Err(), err)
	}
}

func TestInteractiveV4CoordinatorWaitsSkipAlreadyConnectedTarget(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	keyA, idA := newInteractiveNodeKey(t)
	keyB, idB := newInteractiveNodeKey(t)
	keyC, idC := newInteractiveNodeKey(t)
	a := startV3DiagnosticNode(t, ctx, keyA)
	b := startV3DiagnosticNode(t, ctx, keyB)
	if err := a.host.Connect(ctx, peer.AddrInfo{ID: idB, Addrs: b.host.Addrs()}); err != nil {
		t.Fatalf("prepare authenticated direct target connection: %v", err)
	}

	sessionID, challenge, err := invite.NewInteractiveInviteV4Session()
	if err != nil {
		t.Fatal(err)
	}
	coordinatorCandidate := invite.InteractiveCandidateV3{
		ObservationID: "101112131415161718191a1b1c1d1e1f",
		Multiaddr:     "/ip4/9.9.9.10/udp/4403/quic-v1/p2p/" + idC.String(),
		Transport:     "quic-v1", Family: "ipv4", Source: "listener",
		Claim: "observed-unverified", NetworkGeneration: 1, SocketGeneration: 2,
	}
	coordinatorEntry, err := invite.NewInteractiveCoordinatorEntryV4(
		keyC, idA.String(), sessionID, "202122232425262728292a2b2c2d2e2f",
		"303132333435363738393a3b3c3d3e3f404142434445464748494a4b4c4d4e4f",
		15*time.Minute, 1, []string{"connection-coordination-v2"},
		[]invite.InteractiveCandidateV3{coordinatorCandidate})
	if err != nil {
		t.Fatal(err)
	}
	makeState := func(id peer.ID, ip, port, observation string) invite.InteractiveCandidateStateV3 {
		return invite.InteractiveCandidateStateV3{
			PeerID: id.String(), NetworkID: invite.InteractiveNetworkID, AppVersion: "0.5.17.5.2",
			Roles: []string{"peer"}, Protocols: []string{"/pornaul/control/1.0.0"},
			Transports: []string{"libp2p-quic-v1"}, Capabilities: []string{"control"},
			ProxyProtocols: []string{}, NetworkGeneration: 1,
			Candidates: []invite.InteractiveCandidateV3{{
				ObservationID: observation,
				Multiaddr:     "/ip4/" + ip + "/udp/" + port + "/quic-v1/p2p/" + id.String(),
				Transport:     "quic-v1", Family: "ipv4", Source: "listener",
				Claim: "observed-unverified", NetworkGeneration: 1, SocketGeneration: 2,
			}},
		}
	}
	inviteState := makeState(idA, "8.8.4.4", "4101", "404142434445464748494a4b4c4d4e4f")
	acceptState := makeState(idB, "1.1.1.1", "4202", "505152535455565758595a5b5c5d5e5f")
	inviteValue, err := invite.NewInteractiveInviteV4(keyA, sessionID, challenge, inviteState,
		[]invite.InteractiveCoordinatorEntryV4{coordinatorEntry})
	if err != nil {
		t.Fatal(err)
	}
	acceptValue, err := invite.NewInteractiveAcceptV4(keyB, inviteValue, acceptState)
	if err != nil {
		t.Fatal(err)
	}

	entry := &interactiveSessionEntry{
		view: invite.InteractiveSession{ID: sessionID, PeerID: idA.String(), Direction: "responder", State: "bounded connectivity checks"},
		v4:   &interactiveV4Session{invite: &inviteValue, accept: &acceptValue},
	}
	b.interactiveMu.Lock()
	b.initializeInteractiveV4EntryLocked(entry, acceptState, nil, nil)
	b.interactiveSessions[sessionID] = entry
	b.interactiveMu.Unlock()
	b.runInteractiveV4CoordinatorWaits(ctx, sessionID)
	if attempts := b.interactiveV4CoordinatorAttempts(sessionID); attempts != 0 {
		t.Fatalf("already authenticated target consumed %d coordinator attempts", attempts)
	}
}

func TestInteractiveV4CancellationStopsBoundedWorker(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	keyA, idA := newInteractiveNodeKey(t)
	keyB, _ := newInteractiveNodeKey(t)
	a := startV3DiagnosticNode(t, ctx, keyA)
	b := startV3DiagnosticNode(t, ctx, keyB)

	uri, session, err := a.CreateInteractiveInviteV4(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := b.AcceptInteractiveInviteV4(ctx, uri, idA); err != nil {
		t.Fatal(err)
	}
	if !b.CancelInteractiveSession(session.ID) {
		t.Fatal("active v4 connectivity worker could not be cancelled")
	}
	if err := waitFor(3*time.Second, func() bool {
		b.interactiveMu.Lock()
		defer b.interactiveMu.Unlock()
		entry := b.interactiveSessions[session.ID]
		return entry != nil && entry.view.State == "cancelled" && entry.v4 != nil && !entry.v4.checksRunning
	}); err != nil {
		t.Fatalf("cancelled v4 worker did not clean up: session=%+v: %v", b.interactiveSession(session.ID), err)
	}
}

func TestInteractiveV4WrongConfirmedPeerIDsDoNotCreateSessionOrDial(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	keyA, idA := newInteractiveNodeKey(t)
	keyB, _ := newInteractiveNodeKey(t)
	_, wrongID := newInteractiveNodeKey(t)
	a := startV3DiagnosticNode(t, ctx, keyA)
	b := startV3DiagnosticNode(t, ctx, keyB)

	uri, session, err := a.CreateInteractiveInviteV4(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := b.AcceptInteractiveInviteV4(ctx, uri, wrongID); err == nil {
		t.Fatal("Invite acceptance accepted an unrelated confirmed Peer ID")
	}
	if got := b.interactiveSession(session.ID); got.ID != "" {
		t.Fatalf("wrong Invite confirmation created session state: %+v", got)
	}
	acceptURI, _, err := b.AcceptInteractiveInviteV4(ctx, uri, idA)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.ConnectInteractiveInviteV4(ctx, acceptURI, wrongID); err == nil {
		t.Fatal("Accept connection accepted an unrelated confirmed Peer ID")
	}
	if got := a.interactiveSession(session.ID); got.Attempts != 0 {
		t.Fatalf("wrong Accept confirmation consumed the initiator's dial budget: %+v", got)
	}
}
