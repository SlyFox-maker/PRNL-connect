package node

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strings"
	"testing"
	"time"

	libcrypto "github.com/libp2p/go-libp2p/core/crypto"
	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peer"
	ma "github.com/multiformats/go-multiaddr"
	"github.com/pornaul/pornaul/internal/invite"
)

func TestInteractiveResultEventKindRequiresPostConnectValidation(t *testing.T) {
	validationErr := errors.New("libp2p Ping failed")
	for _, test := range []struct {
		name  string
		state string
		err   error
		want  string
	}{
		{name: "validated direct", state: "connected direct", want: "interactive-connectivity-succeeded"},
		{name: "direct ping failed", state: "connected direct", err: validationErr, want: "interactive-connectivity-failed"},
		{name: "validated relay", state: "connected via relay", want: "interactive-connectivity-succeeded"},
		{name: "relay ping failed", state: "connected via relay", err: validationErr, want: "interactive-connectivity-failed"},
		{name: "relay retained", state: "relay fallback retained", err: validationErr, want: "interactive-relay-fallback"},
	} {
		t.Run(test.name, func(t *testing.T) {
			if got := interactiveResultEventKind(test.state, test.err); got != test.want {
				t.Fatalf("interactiveResultEventKind(%q, %v) = %q, want %q", test.state, test.err, got, test.want)
			}
		})
	}
}

func TestInteractiveInviteRoundTripConnectsTwoNodesWithoutCoordinator(t *testing.T) {
	for _, test := range []struct{ name, listen, transport string }{
		{name: "quic", listen: "/ip4/127.0.0.1/udp/0/quic-v1", transport: "libp2p-quic-v1"},
		{name: "tcp", listen: "/ip4/127.0.0.1/tcp/0", transport: "libp2p-tcp"},
	} {
		t.Run(test.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 35*time.Second)
			defer cancel()
			keyA, idA := newInteractiveNodeKey(t)
			keyB, idB := newInteractiveNodeKey(t)
			start := func(key libcrypto.PrivKey, blocked peer.ID) *Node {
				t.Helper()
				n, err := StartWithOptions(ctx, key, Options{ListenAddresses: []string{test.listen},
					RelayDiagnostic: true, BlockDirectPeer: blocked.String(), STUNMode: "disabled", RelayMode: "disabled", DisableHolePunching: true,
					Version: "v0.5.13.3"})
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = n.Close() })
				return n
			}
			a := start(keyA, idB)
			b := start(keyB, idA)
			if a.PeerID() == b.PeerID() {
				t.Fatal("independent nodes share identity")
			}

			inviteURI, issued, err := a.CreateInteractiveInvite()
			if err != nil {
				t.Fatal(err)
			}
			if issued.State != "awaiting accept" {
				t.Fatalf("unexpected initial state: %+v", issued)
			}
			acceptURI, accepted, err := b.AcceptInteractiveInvite(inviteURI)
			if err != nil {
				t.Fatal(err)
			}
			if accepted.State != "awaiting confirm" {
				t.Fatalf("unexpected response state: %+v", accepted)
			}
			duplicateAccept, _, err := b.AcceptInteractiveInvite(inviteURI)
			if err != nil || duplicateAccept != acceptURI {
				t.Fatalf("duplicate Invite import did not return the same Accept: %v", err)
			}
			if a.Connected(idB) || b.Connected(idA) {
				t.Fatal("candidate import/Accept caused an unauthorized dial before Confirm")
			}

			confirmURI, ready, err := a.ConfirmInteractiveAccept(acceptURI)
			if err != nil {
				t.Fatal(err)
			}
			if ready.State != "ready to connect" {
				t.Fatalf("unexpected initiator confirmation state: %+v", ready)
			}
			if _, _, err := b.ReviewInteractiveConfirm(confirmURI); err != nil {
				t.Fatal(err)
			}
			if a.Connected(idB) || b.Connected(idA) {
				t.Fatal("reviewing Confirm initiated a connection before explicit start")
			}

			type result struct {
				view inviteSessionView
				err  error
			}
			results := make(chan result, 2)
			go func() {
				view, err := a.StartInteractiveConnection(ctx, confirmURI)
				results <- result{inviteSessionView{view.State, view.Transport}, err}
			}()
			go func() {
				view, err := b.StartInteractiveConnection(ctx, confirmURI)
				results <- result{inviteSessionView{view.State, view.Transport}, err}
			}()
			for range 2 {
				select {
				case got := <-results:
					if got.err != nil || got.view.state != "connected direct" {
						t.Fatalf("interactive attempt failed: state=%s transport=%s err=%v", got.view.state, got.view.transport, got.err)
					}
				case <-ctx.Done():
					t.Fatal("interactive attempts exceeded their bounded session: ", ctx.Err())
				}
			}
			if a.connectionCounts(idB).direct == 0 || b.connectionCounts(idA).direct == 0 {
				t.Fatal("session did not establish authenticated direct connections")
			}
			if test.transport == "libp2p-quic-v1" {
				connections := a.host.Network().ConnsToPeer(idB)
				if len(connections) == 0 {
					t.Fatal("QUIC direct connection disappeared before socket provenance check")
				}
				socketID, generation := a.identifySocket(connections[0].LocalMultiaddr())
				if socketID == "" || generation != 1 {
					t.Fatalf("direct QUIC local UDP socket did not match the shared STUN socket: local=%s socket=%q generation=%d", connections[0].LocalMultiaddr(), socketID, generation)
				}
			}
			if a.host.Network().Connectedness(idB) != network.Connected || b.host.Network().Connectedness(idA) != network.Connected {
				t.Fatal("direct libp2p neighbor state was not updated")
			}
			if _, ok := a.CachedControlState(idB); !ok {
				t.Fatal("Control Protocol state was not retained after interactive connection")
			}
			if _, err := a.Ping(ctx, idB); err != nil {
				t.Fatalf("Ping after interactive connection: %v", err)
			}
			if _, err := a.StartInteractiveConnection(ctx, confirmURI); !errors.Is(err, invite.ErrReplayDetected) || !strings.Contains(err.Error(), "already used") {
				t.Fatalf("replayed Confirm was not rejected: %v", err)
			}
		})
	}
}

func TestInteractiveInviteV2ConnectsAfterTwoManualExchanges(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 35*time.Second)
	defer cancel()
	keyA, idA := newInteractiveNodeKey(t)
	keyB, idB := newInteractiveNodeKey(t)
	start := func(key libcrypto.PrivKey, blocked peer.ID) *Node {
		t.Helper()
		n, err := StartWithOptions(ctx, key, Options{ListenAddresses: []string{"/ip4/127.0.0.1/udp/0/quic-v1"},
			RelayDiagnostic: true, BlockDirectPeer: blocked.String(), STUNMode: "disabled", RelayMode: "disabled", DisableHolePunching: true,
			Version: "v0.5.13.4.4"})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = n.Close() })
		return n
	}
	a, b := start(keyA, idB), start(keyB, idA)
	inviteURI, issued, err := a.CreateInteractiveInviteV2(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if issued.ProtocolVersion != invite.InteractiveSessionV2Schema || issued.ExpiresAt.Sub(issued.IssuedAt) != invite.InteractiveSessionV2MaxLifetime {
		t.Fatalf("v2 session was not long-lived: %+v", issued)
	}
	acceptURI, accepted, err := b.AcceptInteractiveInviteV2(ctx, inviteURI)
	if err != nil {
		t.Fatal(err)
	}
	parsedInvite, err := invite.ParseInteractiveInviteV2URI(inviteURI, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	conflictingState := parsedInvite.State
	conflictingState.Revision++
	conflictIssuedAt := time.Now()
	conflictingInvite, err := invite.SignInteractiveInviteV2(keyA, parsedInvite.SessionID, conflictingState,
		conflictIssuedAt, conflictIssuedAt.Add(invite.InteractiveSessionV2MaxLifetime), true)
	if err != nil {
		t.Fatal(err)
	}
	conflictingURI, err := invite.FormatInteractiveInviteV2URI(conflictingInvite)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := b.AcceptInteractiveInviteV2(ctx, conflictingURI); !errors.Is(err, invite.ErrReplayDetected) {
		t.Fatalf("reused session ID with a different signed Invite was not classified as replay: %v", err)
	}
	if accepted.ProtocolVersion != invite.InteractiveSessionV2Schema || accepted.InteractionDeadline.IsZero() {
		t.Fatalf("v2 Accept did not expose an interaction deadline: %+v", accepted)
	}
	if _, _, err := a.ImportInteractiveAcceptV2(ctx, acceptURI); err != nil {
		t.Fatal(err)
	}
	validated := func(n *Node) bool {
		for _, session := range n.interactiveSnapshot() {
			if session.ID == issued.ID {
				return session.ControlValidated && (session.State == "connected direct" || session.State == "connected via relay")
			}
		}
		return false
	}
	deadline := time.NewTimer(30 * time.Second)
	ticker := time.NewTicker(100 * time.Millisecond)
	defer deadline.Stop()
	defer ticker.Stop()
	for !a.Connected(idB) || !b.Connected(idA) || !validated(a) || !validated(b) {
		select {
		case <-ctx.Done():
			t.Fatalf("two-exchange v2 session did not connect: A=%+v B=%+v; %v", a.interactiveSnapshot(), b.interactiveSnapshot(), ctx.Err())
		case <-deadline.C:
			t.Fatalf("two-exchange v2 session timed out: A=%+v B=%+v", a.interactiveSnapshot(), b.interactiveSnapshot())
		case <-ticker.C:
		}
	}
	if a.connectionCounts(idB).direct == 0 || b.connectionCounts(idA).direct == 0 {
		t.Fatal("v2 session did not establish direct connections")
	}
	if _, _, err := a.ImportInteractiveAcceptV2(ctx, acceptURI); !errors.Is(err, invite.ErrReplayDetected) {
		t.Fatalf("replayed Interactive v2 Accept did not reuse the bounded one-shot attempt: %v", err)
	}
	if _, err := a.Ping(ctx, idB); err != nil {
		t.Fatalf("Ping over v2 session: %v", err)
	}
	initiatorSession := a.interactiveSnapshot()[0]
	if !initiatorSession.ControlValidated || initiatorSession.FailureStage != "" {
		t.Fatalf("successful session did not record Control and Ping validation: %+v", initiatorSession)
	}
	var localCandidate, remoteCandidate bool
	for _, candidate := range a.InteractiveCandidateSnapshot(time.Now()) {
		localCandidate = localCandidate || candidate.SessionID == initiatorSession.ID && candidate.Side == "local" && candidate.Source != ""
		remoteCandidate = remoteCandidate || candidate.SessionID == initiatorSession.ID && candidate.Side == "remote" && candidate.Source != ""
	}
	if !localCandidate || !remoteCandidate {
		t.Fatalf("structured diagnostics omitted signed local or remote candidate provenance: local=%t remote=%t", localCandidate, remoteCandidate)
	}
	updateURI, _, err := a.RefreshInteractiveSessionV2(ctx, initiatorSession.ID)
	if err != nil {
		t.Fatalf("refresh candidate set in the same session: %v", err)
	}
	if _, err := b.ApplyInteractiveCandidateUpdateV2(updateURI); err != nil {
		t.Fatalf("apply signed candidate update: %v", err)
	}
	if _, err := b.ApplyInteractiveCandidateUpdateV2(updateURI); !errors.Is(err, invite.ErrReplayDetected) {
		t.Fatal("replayed candidate update was accepted")
	}
}

func TestInteractiveV2StaleInviteRefreshesCandidatesWithoutNewSession(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	keyA, idA := newInteractiveNodeKey(t)
	keyB, idB := newInteractiveNodeKey(t)
	start := func(key libcrypto.PrivKey, blocked peer.ID) *Node {
		t.Helper()
		n, err := StartWithOptions(ctx, key, Options{ListenAddresses: []string{"/ip4/127.0.0.1/udp/0/quic-v1"},
			RelayDiagnostic: true, BlockDirectPeer: blocked.String(), STUNMode: "disabled", RelayMode: "disabled", DisableHolePunching: true,
			Version: "v0.5.13.4.4"})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = n.Close() })
		return n
	}
	a, b := start(keyA, idB), start(keyB, idA)
	state, err := a.localInteractiveState(time.Now())
	if err != nil {
		t.Fatal(err)
	}
	state.Candidates[0].ExpiresAt = time.Now().Add(time.Second).UnixMilli()
	now := time.Now()
	inviteValue, err := invite.SignInteractiveInviteV2(keyA, strings.Repeat("c", 32), state, now,
		now.Add(invite.InteractiveSessionV2MaxLifetime), true)
	if err != nil {
		t.Fatal(err)
	}
	view := invite.InteractiveSession{ID: inviteValue.SessionID, ProtocolVersion: invite.InteractiveSessionV2Schema,
		PeerID: idA.String(), Direction: "initiator", State: "awaiting accept", IssuedAt: now,
		InteractionDeadline: now.Add(invite.InteractiveInteractionTimeout), ExpiresAt: time.UnixMilli(inviteValue.ExpiresAt),
		CandidateFreshUntil: latestCandidateFreshUntil(state), UpdatedAt: now}
	if err := a.storeInteractiveEntry(inviteValue.SessionID, &interactiveSessionEntry{view: view, inviteV2: &inviteValue, localV2State: cloneInteractiveState(&state)}, now); err != nil {
		t.Fatal(err)
	}
	uri, err := invite.FormatInteractiveInviteV2URI(inviteValue)
	if err != nil {
		t.Fatal(err)
	}
	if err := waitInteractive(ctx, 1200*time.Millisecond); err != nil {
		t.Fatal(err)
	}
	acceptURI, _, err := b.AcceptInteractiveInviteV2(ctx, uri)
	if err != nil {
		t.Fatalf("responder did not accept an in-session refreshable Invite: %v", err)
	}
	updateURI, session, err := a.ImportInteractiveAcceptV2(ctx, acceptURI)
	if err != nil {
		t.Fatalf("initiator did not automatically refresh stale candidates: %v", err)
	}
	if updateURI == "" || session.ID != inviteValue.SessionID {
		t.Fatalf("expired candidates did not produce a same-session update: update=%t session=%s", updateURI != "", session.ID)
	}
	if _, err := b.ApplyInteractiveCandidateUpdateV2(updateURI); err != nil {
		t.Fatalf("responder rejected fresh signed candidates: %v", err)
	}
	for !a.Connected(idB) || !b.Connected(idA) {
		select {
		case <-ctx.Done():
			t.Fatalf("refreshed session did not connect: A=%+v B=%+v; %v", a.interactiveSnapshot(), b.interactiveSnapshot(), ctx.Err())
		case <-time.After(50 * time.Millisecond):
		}
	}
}

func TestInteractiveSessionCancellationIsBounded(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	keyA, idA := newInteractiveNodeKey(t)
	keyB, idB := newInteractiveNodeKey(t)
	start := func(key libcrypto.PrivKey, blocked peer.ID) *Node {
		t.Helper()
		n, err := StartWithOptions(ctx, key, Options{ListenAddresses: []string{"/ip4/127.0.0.1/udp/0/quic-v1"},
			RelayDiagnostic: true, BlockDirectPeer: blocked.String(), STUNMode: "disabled", RelayMode: "disabled", DisableHolePunching: true})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = n.Close() })
		return n
	}
	a := start(keyA, idB)
	b := start(keyB, idA)
	uri, _, err := a.CreateInteractiveInvite()
	if err != nil {
		t.Fatal(err)
	}
	original, err := invite.ParseInteractiveInviteURI(uri, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	stateB, err := b.localInteractiveState(time.Now())
	if err != nil {
		t.Fatal(err)
	}
	stateB.Candidates[0].Multiaddr = strings.Replace(stateB.Candidates[0].Multiaddr, "/ip4/127.0.0.1/", "/ip4/127.0.0.2/", 1)
	for index := range stateB.Candidates {
		if stateB.Candidates[index].ExpiresAt > original.ExpiresAt {
			stateB.Candidates[index].ExpiresAt = original.ExpiresAt
		}
	}
	answerValue, err := invite.NewInteractiveAccept(b.host.Peerstore().PrivKey(b.host.ID()), original, stateB, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	answer, err := invite.FormatInteractiveAcceptURI(answerValue, original)
	if err != nil {
		t.Fatal(err)
	}
	confirm, _, err := a.ConfirmInteractiveAccept(answer)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := b.ReviewInteractiveConfirm(confirm); err != nil {
		t.Fatal(err)
	}
	attemptCtx, stop := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() { defer close(done); _, _ = a.StartInteractiveConnection(attemptCtx, confirm) }()
	time.Sleep(40 * time.Millisecond)
	if !a.CancelInteractiveSession(a.interactiveSnapshot()[0].ID) {
		stop()
		t.Fatal("active session could not be cancelled")
	}
	stop()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("cancelled interactive dial did not stop promptly")
	}
	if got := a.interactiveSnapshot()[0].State; got != "cancelled" {
		t.Fatalf("cancelled state was overwritten: %q", got)
	}
}

func TestInteractiveDialCancelsAfterAuthenticatedInboundConnection(t *testing.T) {
	setTestConfigRootForGenesis(t)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	keyA, _ := newInteractiveNodeKey(t)
	keyB, idB := newInteractiveNodeKey(t)
	a := startV3DiagnosticNodeOn(t, ctx, keyA, "/ip4/127.0.0.1/tcp/0")
	b := startV3DiagnosticNodeOn(t, ctx, keyB, "/ip4/127.0.0.1/tcp/0")

	stub, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = stub.Close() })
	accepted := make(chan net.Conn, 1)
	acceptErr := make(chan error, 1)
	go func() {
		conn, err := stub.Accept()
		if err != nil {
			acceptErr <- err
			return
		}
		accepted <- conn
	}()
	port := stub.Addr().(*net.TCPAddr).Port
	address, err := ma.NewMultiaddr(fmt.Sprintf("/ip4/127.0.0.1/tcp/%d", port))
	if err != nil {
		t.Fatal(err)
	}
	dialDone := make(chan error, 1)
	go func() {
		dialDone <- a.dialInteractiveAddressesMode(ctx, idB, []ma.Multiaddr{address}, true, false)
	}()

	var stubConn net.Conn
	select {
	case stubConn = <-accepted:
		t.Cleanup(func() { _ = stubConn.Close() })
	case err := <-acceptErr:
		t.Fatalf("local handshake stub did not accept the bounded dial: %v", err)
	case err := <-dialDone:
		t.Fatalf("candidate dial ended before another authenticated path existed: %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("candidate dial did not reach the local handshake stub")
	}

	connectedAt := time.Now()
	if err := b.host.Connect(ctx, peer.AddrInfo{ID: a.host.ID(), Addrs: a.host.Addrs()}); err != nil {
		t.Fatalf("establish the authenticated reverse connection: %v", err)
	}
	if !a.Connected(idB) {
		t.Fatal("the reverse path did not become authenticated and visible to the node")
	}
	select {
	case err := <-dialDone:
		if err != nil {
			t.Fatalf("the redundant in-flight dial was not satisfied by the authenticated peer connection: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("the in-flight candidate dial was not cancelled after the authenticated connection arrived")
	}
	if elapsed := time.Since(connectedAt); elapsed > 3*time.Second {
		t.Fatalf("in-flight dial cancellation took %s after authenticated connectivity", elapsed)
	}
}

func TestInteractiveWaitWakesForTargetAndDoesNotBlockOtherPeers(t *testing.T) {
	setTestConfigRootForGenesis(t)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	keyA, _ := newInteractiveNodeKey(t)
	keyB, idB := newInteractiveNodeKey(t)
	keyC, idC := newInteractiveNodeKey(t)
	listen := "/ip4/127.0.0.1/tcp/0"
	a := startV3DiagnosticNodeOn(t, ctx, keyA, listen)
	b := startV3DiagnosticNodeOn(t, ctx, keyB, listen)
	c := startV3DiagnosticNodeOn(t, ctx, keyC, listen)
	if err := b.host.Connect(ctx, peer.AddrInfo{ID: a.host.ID(), Addrs: a.host.Addrs()}); err != nil {
		t.Fatalf("establish unrelated authenticated peer: %v", err)
	}

	type waitResult struct {
		reason interactiveWaitReason
		err    error
	}
	waitStarted := make(chan struct{})
	waitDone := make(chan waitResult, 1)
	waitCtx, cancelWait := context.WithCancel(ctx)
	defer cancelWait()
	go func() {
		close(waitStarted)
		reason, err := a.waitInteractiveForPeerOrDelay(waitCtx, idC, 10*time.Second)
		waitDone <- waitResult{reason: reason, err: err}
	}()
	<-waitStarted

	pingCtx, cancelPing := context.WithTimeout(ctx, 3*time.Second)
	if _, err := a.Ping(pingCtx, idB); err != nil {
		cancelPing()
		t.Fatalf("unrelated peer Ping stalled during the bounded wait: %v", err)
	}
	cancelPing()
	select {
	case result := <-waitDone:
		t.Fatalf("wait for %s ended on an unrelated peer event: %+v", idC, result)
	default:
	}

	if err := c.host.Connect(ctx, peer.AddrInfo{ID: a.host.ID(), Addrs: a.host.Addrs()}); err != nil {
		t.Fatalf("establish delayed authenticated reverse connection: %v", err)
	}
	select {
	case result := <-waitDone:
		if result.err != nil || result.reason != interactiveWaitPeerConnected {
			t.Fatalf("wait result = %+v, want authenticated target connection", result)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("authenticated target connection did not end the bounded wait")
	}
	if !a.Connected(idC) {
		t.Fatal("target connection event was not backed by authenticated Connected state")
	}

	if err := a.Disconnect(idB); err != nil {
		t.Fatalf("disconnect test peer before cancellation check: %v", err)
	}
	if err := waitFor(3*time.Second, func() bool { return !a.Connected(idB) }); err != nil {
		t.Fatal("unrelated peer did not disconnect before cancellation check")
	}
	cancelStarted := make(chan struct{})
	cancelDone := make(chan waitResult, 1)
	cancelCtx, cancelWaitCtx := context.WithCancel(ctx)
	go func() {
		close(cancelStarted)
		reason, err := a.waitInteractiveForPeerOrDelay(cancelCtx, idB, time.Hour)
		cancelDone <- waitResult{reason: reason, err: err}
	}()
	<-cancelStarted
	cancelWaitCtx()
	select {
	case result := <-cancelDone:
		if result.reason != interactiveWaitCancelled || !errors.Is(result.err, context.Canceled) {
			t.Fatalf("cancelled wait result = %+v", result)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("cancel did not stop the bounded wait promptly")
	}
}

func TestInteractiveNetworkGenerationInvalidatesPendingSession(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	key, _ := newInteractiveNodeKey(t)
	n, err := StartWithOptions(ctx, key, Options{ListenAddresses: []string{"/ip4/127.0.0.1/udp/0/quic-v1"}, RelayDiagnostic: true,
		STUNMode: "disabled", RelayMode: "disabled", DisableHolePunching: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = n.Close() })
	if _, _, err := n.CreateInteractiveInvite(); err != nil {
		t.Fatal(err)
	}
	before := n.interactiveSnapshot()[0]
	n.invalidateInteractiveSessions(n.reachability.snapshot(time.Now()).NetworkGeneration + 1)
	after := n.interactiveSnapshot()[0]
	if after.State != "waiting for fresh candidates" || !strings.Contains(after.LastError, "network generation changed") {
		t.Fatalf("network-generation change did not invalidate the pending signed candidates: before=%+v after=%+v", before, after)
	}
}

func TestInteractiveSessionsHaveGlobalAndPerPeerBounds(t *testing.T) {
	now := time.Now()
	n := &Node{interactiveSessions: make(map[string]*interactiveSessionEntry)}
	peerID := "peer-candidate"
	n.interactiveSessions["one"] = &interactiveSessionEntry{view: invite.InteractiveSession{PeerID: peerID, State: "awaiting accept", ExpiresAt: now.Add(time.Minute)}}
	n.interactiveSessions["two"] = &interactiveSessionEntry{view: invite.InteractiveSession{PeerID: peerID, State: "awaiting accept", ExpiresAt: now.Add(time.Minute)}}
	n.interactiveSessions["three"] = &interactiveSessionEntry{view: invite.InteractiveSession{PeerID: peerID, State: "awaiting accept", ExpiresAt: now.Add(time.Minute)}}
	n.interactiveSessions["four"] = &interactiveSessionEntry{view: invite.InteractiveSession{PeerID: peerID, State: "awaiting accept", ExpiresAt: now.Add(time.Minute)}}
	n.interactiveMu.Lock()
	err := n.checkInteractiveCapacityLocked(peerID, now)
	n.interactiveMu.Unlock()
	if err == nil || !strings.Contains(err.Error(), "per-peer") {
		t.Fatalf("per-peer session bound was not enforced: %v", err)
	}
	missing := interactiveSessionLimit - len(n.interactiveSessions)
	for index := 0; index < missing; index++ {
		id := fmt.Sprintf("other-%02d", index)
		n.interactiveSessions[id] = &interactiveSessionEntry{view: invite.InteractiveSession{PeerID: id, State: "awaiting accept", ExpiresAt: now.Add(time.Minute)}}
	}
	n.interactiveMu.Lock()
	err = n.checkInteractiveCapacityLocked("new-peer", now)
	n.interactiveMu.Unlock()
	if err == nil || !strings.Contains(err.Error(), "session limit") {
		t.Fatalf("global session bound was not enforced: %v", err)
	}
}

func TestInteractiveDirectFailureRetainsExistingRelayConnection(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	relay := relayTestNode(t, Options{Relay: true})
	relayAddress := relay.ListenAddresses()[0]
	keyA, idA := newInteractiveNodeKey(t)
	keyB, idB := newInteractiveNodeKey(t)
	start := func(key libcrypto.PrivKey, blocked peer.ID) *Node {
		t.Helper()
		n, err := StartWithOptions(ctx, key, Options{ListenAddresses: []string{"/ip4/127.0.0.1/tcp/0"},
			BootstrapPeer: relayAddress, RelayDiagnostic: true, ForceRelay: relayAddress, RelayOnlyPeer: relay.PeerID(),
			BlockDirectPeer: blocked.String(), STUNMode: "disabled", RelayMode: "disabled", DisableHolePunching: true, Version: "v0.5.13.3"})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = n.Close() })
		return n
	}
	a := start(keyA, idB)
	b := start(keyB, idA)
	if err := waitFor(12*time.Second, func() bool {
		return a.Snapshot().Relay.ForcedAddress != "" && b.Snapshot().Relay.ForcedAddress != ""
	}); err != nil {
		t.Fatalf("test peers did not obtain their Relay reservations: %v", err)
	}
	if err := a.AddEntryPoint(ctx, b.Snapshot().Relay.ForcedAddress); err != nil {
		t.Fatalf("establish initial Relay connection: %v", err)
	}
	if err := waitFor(5*time.Second, func() bool { return a.connectionCounts(idB).relayed > 0 }); err != nil {
		t.Fatal("initial authenticated Relay connection was not established")
	}
	if a.connectionCounts(idB).direct != 0 {
		t.Fatal("diagnostic test unexpectedly established a direct connection")
	}

	inviteURI, _, err := a.CreateInteractiveInvite()
	if err != nil {
		t.Fatal(err)
	}
	original, err := invite.ParseInteractiveInviteURI(inviteURI, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	stateB, err := b.localInteractiveState(time.Now())
	if err != nil {
		t.Fatal(err)
	}
	for index := range stateB.Candidates {
		stateB.Candidates[index].Multiaddr = strings.Replace(stateB.Candidates[index].Multiaddr, "/ip4/127.0.0.1/", "/ip4/127.0.0.2/", 1)
		if stateB.Candidates[index].ExpiresAt > original.ExpiresAt {
			stateB.Candidates[index].ExpiresAt = original.ExpiresAt
		}
	}
	answer, err := invite.NewInteractiveAccept(b.host.Peerstore().PrivKey(b.host.ID()), original, stateB, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	acceptURI, err := invite.FormatInteractiveAcceptURI(answer, original)
	if err != nil {
		t.Fatal(err)
	}
	confirmURI, _, err := a.ConfirmInteractiveAccept(acceptURI)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := b.ReviewInteractiveConfirm(confirmURI); err != nil {
		t.Fatal(err)
	}
	view, err := a.StartInteractiveConnection(ctx, confirmURI)
	if err == nil || view.State != "relay fallback retained" {
		t.Fatalf("failed direct attempt should report retained Relay fallback: state=%q err=%v", view.State, err)
	}
	if a.connectionCounts(idB).relayed == 0 || a.connectionCounts(idB).direct != 0 {
		t.Fatal("direct candidate failure closed the existing Relay path or established an unverified path")
	}
	if _, err := a.Ping(ctx, idB); err != nil {
		t.Fatalf("existing Relay stopped carrying Ping after failed direct check: %v", err)
	}
}

type inviteSessionView struct{ state, transport string }

func TestInteractiveCandidateFreshnessRequiresResidualAttemptWindow(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	candidate := func(expires time.Time) invite.InviteCandidate {
		return invite.InviteCandidate{ExpiresAt: expires.UnixMilli()}
	}
	state := invite.InteractiveCandidateState{Candidates: []invite.InviteCandidate{candidate(now.Add(interactiveCandidateMinTTL - time.Millisecond))}}
	if interactiveCandidatesHaveMinTTL(state, now, interactiveCandidateMinTTL) {
		t.Fatal("candidate below the required residual lifetime was treated as fresh")
	}
	state.Candidates = append(state.Candidates, candidate(now.Add(interactiveCandidateMinTTL)))
	if !interactiveCandidatesHaveMinTTL(state, now, interactiveCandidateMinTTL) {
		t.Fatal("candidate at the minimum residual lifetime was treated as stale")
	}
	state.Candidates = append(state.Candidates, candidate(now.Add(2*interactiveCandidateMinTTL)))
	if got := latestCandidateFreshUntil(state); !got.Equal(now.Add(2 * interactiveCandidateMinTTL)) {
		t.Fatalf("candidate freshness display = %s, want the last usable candidate expiry", got)
	}
}

func TestInteractiveSessionRefreshCreatesFreshSignedSession(t *testing.T) {
	key, _ := newInteractiveNodeKey(t)
	n, err := StartWithOptions(context.Background(), key, Options{
		ListenAddresses: []string{"/ip4/127.0.0.1/tcp/0"}, RelayDiagnostic: true,
		STUNMode: "disabled", RelayMode: "disabled", DisableHolePunching: true, Version: "v0.5.13.4.3",
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = n.Close() })

	firstURI, firstView, err := n.CreateInteractiveInvite()
	if err != nil {
		t.Fatalf("create initial Invite: %v", err)
	}
	first, err := invite.ParseInteractiveInviteURI(firstURI, time.Now())
	if err != nil {
		t.Fatalf("parse initial Invite: %v", err)
	}

	refreshedURI, refreshedView, err := n.RefreshInteractiveInvite()
	if err != nil {
		t.Fatalf("refresh Invite candidates: %v", err)
	}
	refreshed, err := invite.ParseInteractiveInviteURI(refreshedURI, time.Now())
	if err != nil {
		t.Fatalf("parse refreshed Invite: %v", err)
	}
	if firstView.ID != first.SessionID || refreshedView.ID != refreshed.SessionID {
		t.Fatal("session views do not match their signed Invite IDs")
	}
	if first.SessionID == refreshed.SessionID || firstURI == refreshedURI {
		t.Fatal("refresh reused the old session identity or signed token")
	}
	if !interactiveCandidatesHaveMinTTL(refreshed.State, time.Now(), interactiveCandidateMinTTL) {
		t.Fatal("refreshed Invite did not contain a candidate with enough remaining lifetime")
	}
	firstAgain, err := invite.ParseInteractiveInviteURI(firstURI, time.Now())
	if err != nil || !sameInteractiveInvite(first, firstAgain) {
		t.Fatalf("refresh mutated the original signed transcript: err=%v", err)
	}
}

func TestInteractiveCheckCancelsRecoveryDialForSamePeer(t *testing.T) {
	id := peer.ID("peer-with-recovery-dial")
	ctx, cancel := context.WithCancel(context.Background())
	n := &Node{
		recoveryCancels: map[peer.ID]context.CancelFunc{id: cancel},
		interactiveSessions: map[string]*interactiveSessionEntry{
			"session": {view: invite.InteractiveSession{PeerID: id.String(), State: "checking direct candidates"}},
		},
	}
	n.cancelRecoveryForInteractivePeer(id)
	if !errors.Is(ctx.Err(), context.Canceled) || !n.interactivePeerChecking(id) {
		t.Fatal("Interactive checks did not cancel and take priority over Recovery for the same peer")
	}
}

func newInteractiveNodeKey(t *testing.T) (libcrypto.PrivKey, peer.ID) {
	t.Helper()
	key, _, err := libcrypto.GenerateEd25519Key(nil)
	if err != nil {
		t.Fatal(err)
	}
	id, err := peer.IDFromPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	return key, id
}
