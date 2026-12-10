package node

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	libcrypto "github.com/libp2p/go-libp2p/core/crypto"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/pornaul/pornaul/internal/invite"
	"github.com/pornaul/pornaul/internal/networkclock"
)

func TestInteractiveV3ObservationIdentityIsStableAndBounded(t *testing.T) {
	n := &Node{}
	first := invite.InviteCandidate{Multiaddr: "/ip4/192.0.2.1/udp/1000/quic-v1", Transport: "quic", Family: "ipv4", Source: "identify", Claim: "observed-unverified", ObservedAt: 1000, ExpiresAt: 2000, NetworkEpoch: 4, SocketGeneration: 2}
	firstID, err := n.interactiveV3ObservationID(first)
	if err != nil {
		t.Fatal(err)
	}
	if len(firstID) != 32 {
		t.Fatalf("observation ID has %d hex characters, want 32", len(firstID))
	}
	for i := 0; i < 4096; i++ {
		candidate := invite.InviteCandidate{Multiaddr: fmt.Sprintf("/ip4/192.0.%d.%d/udp/%d/quic-v1", i/254, i%254+1, i+1001), Transport: "quic", Family: "ipv4", Source: "identify", Claim: "observed-unverified", ObservedAt: int64(i + 1), ExpiresAt: int64(i + 2000)}
		if _, err := n.interactiveV3ObservationID(candidate); err != nil {
			t.Fatalf("create identity for candidate %d: %v", i, err)
		}
	}
	if got, err := n.interactiveV3ObservationID(first); err != nil || got != firstID {
		t.Fatalf("existing observation identity changed after >256 candidates: id=%q err=%v", got, err)
	}
	if n.v3Runtime == nil || !n.v3Runtime.observationKeySet {
		t.Fatal("process-local observation key was not initialized")
	}
}

func TestInteractiveV3SessionViewReportsCheckLifecycle(t *testing.T) {
	n := &Node{}
	entry := &interactiveSessionEntry{
		view: invite.InteractiveSession{ID: "check-lifecycle", State: "session authenticated"},
		v3:   &interactiveV3Session{checksRunning: true},
	}

	n.interactiveMu.Lock()
	active := n.sessionViewLocked(entry, time.Now())
	entry.v3.checksRunning = false
	idle := n.sessionViewLocked(entry, time.Now())
	n.interactiveMu.Unlock()

	if !active.ChecksRunning {
		t.Fatal("session snapshot hid an active v3 connectivity-check worker")
	}
	if idle.ChecksRunning {
		t.Fatal("session snapshot reported a finished v3 connectivity-check worker as active")
	}
}

func TestInteractiveV3ObservationIdentityCanonicalization(t *testing.T) {
	n := &Node{}
	base := invite.InviteCandidate{Multiaddr: "/ip4/192.0.2.1/udp/1000/quic-v1", Transport: "quic", Family: "ipv4", Source: "identify", Claim: "observed-unverified", ObservedAt: 1000, ExpiresAt: 2000, NetworkEpoch: 4, SocketGeneration: 2}
	baseID, err := n.interactiveV3ObservationID(base)
	if err != nil {
		t.Fatal(err)
	}
	changedEnvelope := base
	changedEnvelope.ExpiresAt = 999999
	if got, err := n.interactiveV3ObservationID(changedEnvelope); err != nil || got != baseID {
		t.Fatalf("invite-local expiry changed source observation identity: got=%q err=%v want=%q", got, err, baseID)
	}
	changedObservation := base
	changedObservation.ObservedAt++
	if got, err := n.interactiveV3ObservationID(changedObservation); err != nil || got == baseID {
		t.Fatalf("new Identify observation reused old identity: got=%q err=%v", got, err)
	}
	for name, mutate := range map[string]func(*invite.InviteCandidate){
		"network generation": func(c *invite.InviteCandidate) { c.NetworkEpoch++ },
		"socket generation":  func(c *invite.InviteCandidate) { c.SocketGeneration++ },
		"claim":              func(c *invite.InviteCandidate) { c.Claim = "confirmed-for-address" },
		"source":             func(c *invite.InviteCandidate) { c.Source = "peer-assisted" },
	} {
		t.Run(name, func(t *testing.T) {
			candidate := base
			mutate(&candidate)
			got, err := n.interactiveV3ObservationID(candidate)
			if err != nil || got == baseID {
				t.Fatalf("metadata change did not change identity: got=%q err=%v", got, err)
			}
		})
	}
	for _, source := range []string{"listener", "relay-reservation", "diagnostic"} {
		t.Run(source+" current-state", func(t *testing.T) {
			candidate := base
			candidate.Source = source
			first, err := n.interactiveV3ObservationID(candidate)
			if err != nil {
				t.Fatal(err)
			}
			candidate.ObservedAt += 500
			candidate.ExpiresAt += 900
			second, err := n.interactiveV3ObservationID(candidate)
			if err != nil || first != second {
				t.Fatalf("collection-time metadata changed current-state identity: first=%q second=%q err=%v", first, second, err)
			}
		})
	}
	otherProcess := &Node{}
	otherID, err := otherProcess.interactiveV3ObservationID(base)
	if err != nil {
		t.Fatal(err)
	}
	if otherID == baseID {
		t.Fatal("independent process-local key produced a correlatable observation ID")
	}
}

func TestInteractiveV3ObservationIdentityConcurrentInitialization(t *testing.T) {
	n := &Node{}
	candidate := invite.InviteCandidate{Multiaddr: "/ip4/192.0.2.1/udp/1000/quic-v1", Transport: "quic", Family: "ipv4", Source: "identify", Claim: "observed-unverified", ObservedAt: 1000, ExpiresAt: 2000}
	const workers = 32
	ids := make(chan string, workers)
	errs := make(chan error, workers)
	for range workers {
		go func() {
			id, err := n.interactiveV3ObservationID(candidate)
			ids <- id
			errs <- err
		}()
	}
	var want string
	for range workers {
		if err := <-errs; err != nil {
			t.Fatal(err)
		}
		id := <-ids
		if want == "" {
			want = id
		} else if id != want {
			t.Fatalf("concurrent identity initialization produced different IDs: %q != %q", id, want)
		}
	}
}

func TestInteractiveV3RepeatedCandidateUpdateCannotRenewExpiredObservation(t *testing.T) {
	base := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	source := networkclock.NewManualSource(base)
	n := &Node{clock: networkclock.NewMonitor(source)}
	_, id := newInteractiveNodeKey(t)
	candidateAddress := fmt.Sprintf("/ip4/8.8.8.8/udp/4101/quic-v1/p2p/%s", id)
	state := invite.InteractiveCandidateStateV3{
		PeerID: id.String(), NetworkID: invite.InteractiveNetworkID, NetworkGeneration: 4,
		Candidates: []invite.InteractiveCandidateV3{{ObservationID: "0102030405060708090a0b0c0d0e0f10", Multiaddr: candidateAddress,
			Transport: "quic-v1", Family: "ipv4", Source: "identify", Claim: "observed-unverified", NetworkGeneration: 4, SocketGeneration: 1}},
	}
	entry := &interactiveSessionEntry{view: invite.InteractiveSession{ID: "bounded-expiry", PeerID: id.String(), Direction: "initiator"},
		v3: &interactiveV3Session{seenCandidatePayloads: make(map[string]string)}, candidateExpiryElapsed: make(map[string]time.Duration),
		localExpirySet: true, localExpiryElapsed: 90 * time.Minute}
	n.interactiveMu.Lock()
	if err := n.anchorV3CandidatesLocked(entry, state, nil, true); err != nil {
		n.interactiveMu.Unlock()
		t.Fatal(err)
	}
	firstDeadline := entry.candidateExpiryElapsed["v3:"+state.Candidates[0].ObservationID]
	n.interactiveSessions = map[string]*interactiveSessionEntry{entry.view.ID: entry}
	n.interactiveMu.Unlock()
	if firstDeadline != 2*time.Minute {
		t.Fatalf("initial remote candidate deadline = %s, want 2m", firstDeadline)
	}
	source.Advance(2 * time.Minute)
	source.JumpWall(-365 * 24 * time.Hour)
	n.interactiveMu.Lock()
	if err := n.anchorV3CandidatesLocked(entry, state, nil, true); err != nil {
		n.interactiveMu.Unlock()
		t.Fatalf("repeat expired observation should remain a no-op, got error: %v", err)
	}
	secondDeadline := entry.candidateExpiryElapsed["v3:"+state.Candidates[0].ObservationID]
	n.interactiveMu.Unlock()
	if secondDeadline != firstDeadline {
		t.Fatalf("replayed expired observation renewed monotonic deadline: got=%s want=%s", secondDeadline, firstDeadline)
	}
	direct, relay := n.interactiveV3AddressesForSession(entry.view.ID, state, id)
	if len(direct)+len(relay) != 0 {
		t.Fatal("expired observation became dialable after replay and wall-clock jump")
	}
}

func TestInteractiveV3ImportConsentConnectionAndOnlineProof(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	keyA, idA := newInteractiveNodeKey(t)
	keyB, idB := newInteractiveNodeKey(t)
	a := startV3DiagnosticNode(t, ctx, keyA)
	b := startV3DiagnosticNode(t, ctx, keyB)
	if err := a.host.Connect(ctx, peer.AddrInfo{ID: idB, Addrs: b.host.Addrs()}); err != nil {
		t.Fatalf("prepare existing authenticated Direct QUIC connection: %v", err)
	}
	if a.connectionCounts(idB).direct == 0 || b.connectionCounts(idA).direct == 0 {
		t.Fatal("test setup did not establish a Direct QUIC connection")
	}
	connectionsBeforeImport := b.ConnectionCount()
	inviteURI, issued, err := a.CreateInteractiveInviteV3(ctx, idB.String())
	if err != nil {
		t.Fatal(err)
	}
	if issued.ProtocolVersion != invite.InteractiveSessionV3Schema || issued.State != "awaiting v3 accept" {
		t.Fatalf("unexpected v3 issued state: %+v", issued)
	}
	if strings.Contains(inviteURI, "issued_at") || strings.Contains(inviteURI, "expires_at") {
		t.Fatal("v3 Invite leaked a calendar timestamp")
	}
	if _, err := b.ImportInteractiveInviteV3(inviteURI); err != nil {
		t.Fatal(err)
	}
	if b.ConnectionCount() != connectionsBeforeImport {
		t.Fatal("importing an Invite performed an additional dial")
	}
	acceptURI, _, err := b.AcceptInteractiveInviteV3(ctx, issued.ID)
	if err != nil {
		t.Fatal(err)
	}
	if b.ConnectionCount() != connectionsBeforeImport {
		t.Fatalf("Accept unexpectedly replaced the existing connection count: before=%d after=%d", connectionsBeforeImport, b.ConnectionCount())
	}
	acceptResults := make(chan error, 2)
	for range 2 {
		go func() {
			_, importErr := a.ImportInteractiveAcceptV3(ctx, acceptURI)
			acceptResults <- importErr
		}()
	}
	for range 2 {
		if err := <-acceptResults; err != nil {
			t.Fatalf("concurrent duplicate Accept import failed: %v", err)
		}
	}
	if err := waitFor(10*time.Second, func() bool { return a.interactiveSession(issued.ID).State == "session authenticated" }); err != nil {
		t.Fatalf("online proof did not authenticate the active v3 session: state=%+v err=%v A_events=%+v B_events=%+v", a.interactiveSession(issued.ID), err, drainNodeEvents(a), drainNodeEvents(b))
	}
	if err := waitFor(5*time.Second, func() bool {
		return b.interactiveSession(issued.ID).State == "proof response sent · peer receipt unknown"
	}); err != nil {
		t.Fatalf("responder did not report the one-way proof response accurately: state=%+v events=%+v", b.interactiveSession(issued.ID), drainNodeEvents(b))
	}
	if !b.setV3TransportAuthenticated(issued.ID, idA) {
		t.Fatal("late authenticated connection was not accepted for the active v3 responder session")
	}
	if got := b.interactiveSession(issued.ID).State; got != "proof response sent · peer receipt unknown" {
		t.Fatalf("late authenticated connection rewound responder proof state: got=%q", got)
	}
	if a.connectionCounts(idB).direct == 0 || b.connectionCounts(idA).direct == 0 {
		t.Fatal("v3 checks did not establish a direct authenticated transport")
	}
	// Sender sequence spaces are independent; a remote sequence does not
	// constrain the first locally generated Candidate Update.
	b.interactiveMu.Lock()
	b.interactiveSessions[issued.ID].v3.remoteSequence = 91
	remoteInvite := *b.interactiveSessions[issued.ID].v3.invite
	remoteAccept := *b.interactiveSessions[issued.ID].v3.accept
	b.interactiveMu.Unlock()
	proofRequest, err := invite.NewInteractiveSessionProofRequestV3(keyA, remoteInvite, remoteAccept)
	if err != nil {
		t.Fatal(err)
	}
	proofFrame, err := invite.MarshalInteractiveProofRequestV3(proofRequest)
	if err != nil {
		t.Fatal(err)
	}
	b.interactiveMu.Lock()
	b.v3Runtime.proofLast[idA] = b.monotonicElapsed() - 2*time.Second
	b.interactiveMu.Unlock()
	proofResults := make(chan invite.InteractiveSessionProofResponseV3, 2)
	proofErrors := make(chan error, 2)
	for range 2 {
		go func() {
			response, proofErr := b.acceptInteractiveV3ProofRequest(proofRequest, proofFrame, idA)
			proofResults <- response
			proofErrors <- proofErr
		}()
	}
	response1, response2 := <-proofResults, <-proofResults
	for range 2 {
		if err := <-proofErrors; err != nil {
			t.Fatalf("identical proof retry was not idempotent: %v", err)
		}
	}
	encoded1, _ := json.Marshal(response1)
	encoded2, _ := json.Marshal(response2)
	if string(encoded1) != string(encoded2) {
		t.Fatal("identical proof retry did not return the cached response")
	}
	if got := b.interactiveSession(issued.ID).State; got == "session authenticated" {
		// The responder cannot infer that its proof response was received. It
		// may reach this state only if it separately received a valid response.
		t.Log("both sides independently completed online proof")
	}
	beforeAttempts := a.interactiveSession(issued.ID).Attempts
	updateURI, _, err := b.CreateInteractiveCandidateUpdateV3(ctx, issued.ID)
	if err != nil {
		t.Fatal(err)
	}
	updateValue, err := invite.ParseInteractiveCandidateUpdateV3URI(updateURI)
	if err != nil {
		t.Fatal(err)
	}
	a.interactiveMu.Lock()
	deadlineBefore := a.interactiveSessions[issued.ID].candidateExpiryElapsed["v3:"+updateValue.State.Candidates[0].ObservationID]
	a.interactiveMu.Unlock()
	if _, err := a.ImportInteractiveCandidateUpdateV3(updateURI); err != nil {
		t.Fatal(err)
	}
	a.interactiveMu.Lock()
	deadlineAfter := a.interactiveSessions[issued.ID].candidateExpiryElapsed["v3:"+updateValue.State.Candidates[0].ObservationID]
	a.interactiveMu.Unlock()
	if deadlineBefore != deadlineAfter {
		t.Fatal("repeated candidate observation renewed its local monotonic TTL")
	}
	if got := a.interactiveSession(issued.ID); got.State != "candidate update awaiting local consent" || got.Attempts != beforeAttempts {
		t.Fatalf("signed candidate update caused a dial or lost pending-consent state: %+v", got)
	}
	if _, err := b.SendInteractiveCandidateUpdateV3(ctx, issued.ID); err != nil {
		t.Fatal(err)
	}
	if err := waitFor(5*time.Second, func() bool {
		got := a.interactiveSession(issued.ID)
		return got.State == "candidate update awaiting local consent" && got.CandidateSequence == 2
	}); err != nil {
		t.Fatalf("candidate update was not delivered over existing authenticated connection: %v", err)
	}
	if got := a.interactiveSession(issued.ID); got.Attempts != beforeAttempts {
		t.Fatalf("automatic update delivery started a dial without consent: %+v", got)
	}
	conflictingState := updateValue.State
	conflictingState.Candidates = append([]invite.InteractiveCandidateV3(nil), updateValue.State.Candidates...)
	conflictingState.Candidates[0].Multiaddr = strings.Replace(conflictingState.Candidates[0].Multiaddr, "/ip4/127.0.0.1", "/ip4/127.0.0.2", 1)
	conflict, err := invite.NewInteractiveCandidateUpdateV3(keyB, remoteInvite, remoteAccept, 3, conflictingState)
	if err != nil {
		t.Fatal(err)
	}
	conflictURI, err := invite.FormatInteractiveCandidateUpdateV3URI(conflict)
	if err != nil {
		t.Fatal(err)
	}
	a.interactiveMu.Lock()
	beforeConflict := a.interactiveSessions[issued.ID].v3
	remoteSequenceBefore, updateCountBefore, seenBefore := beforeConflict.remoteSequence, beforeConflict.updateCount, len(beforeConflict.seenCandidatePayloads)
	a.interactiveMu.Unlock()
	if _, err := a.ImportInteractiveCandidateUpdateV3(conflictURI); err == nil || !strings.Contains(err.Error(), "conflicting address or provenance") {
		t.Fatalf("same observation ID with changed candidate data was accepted: %v", err)
	}
	a.interactiveMu.Lock()
	afterConflict := a.interactiveSessions[issued.ID].v3
	remoteSequenceAfter, updateCountAfter, seenAfter := afterConflict.remoteSequence, afterConflict.updateCount, len(afterConflict.seenCandidatePayloads)
	a.interactiveMu.Unlock()
	if remoteSequenceAfter != remoteSequenceBefore || updateCountAfter != updateCountBefore || seenAfter != seenBefore {
		t.Fatal("rejected conflicting candidate update partially mutated active session state")
	}
	if _, err := a.ApproveInteractiveCandidateUpdateV3(ctx, issued.ID); err != nil {
		t.Fatal(err)
	}
	if got := a.interactiveSession(issued.ID); got.Attempts != beforeAttempts {
		t.Fatalf("approving candidates for an existing connection consumed dial budget: %+v", got)
	}
}

func TestInteractiveV3ResponderAcceptsProofAfterNoCandidateChecks(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	keyA, _ := newInteractiveNodeKey(t)
	keyB, idB := newInteractiveNodeKey(t)
	a := startV3DiagnosticNode(t, ctx, keyA)
	b := startV3DiagnosticNode(t, ctx, keyB)

	stateA, _, err := a.localInteractiveCandidateStateV3(ctx)
	if err != nil {
		t.Fatal(err)
	}
	stateA.Candidates = []invite.InteractiveCandidateV3{}
	inviteValue, err := invite.NewInteractiveInviteV3(keyA, idB.String(), stateA)
	if err != nil {
		t.Fatal(err)
	}
	inviteURI, err := invite.FormatInteractiveInviteV3URI(inviteValue)
	if err != nil {
		t.Fatal(err)
	}
	imported, err := b.ImportInteractiveInviteV3(inviteURI)
	if err != nil {
		t.Fatal(err)
	}
	acceptURI, _, err := b.AcceptInteractiveInviteV3(ctx, imported.ID)
	if err != nil {
		t.Fatal(err)
	}
	acceptValue, err := invite.ParseInteractiveAcceptV3URI(acceptURI)
	if err != nil {
		t.Fatal(err)
	}
	if err := waitFor(5*time.Second, func() bool {
		b.interactiveMu.Lock()
		defer b.interactiveMu.Unlock()
		entry := b.interactiveSessions[imported.ID]
		return entry != nil && entry.v3 != nil && !entry.v3.checksRunning
	}); err != nil {
		t.Fatal(err)
	}
	if got := b.interactiveSession(imported.ID); got.State != "waiting for initiator connection" || got.Attempts != 0 {
		t.Fatalf("responder did not preserve the accepted no-candidate session without dialing: %+v", got)
	}

	if err := a.host.Connect(ctx, peer.AddrInfo{ID: idB, Addrs: b.host.Addrs()}); err != nil {
		t.Fatalf("establish authenticated Direct connection after the no-candidate result: %v", err)
	}
	request, err := invite.NewInteractiveSessionProofRequestV3(keyA, inviteValue, acceptValue)
	if err != nil {
		t.Fatal(err)
	}
	frame, err := invite.MarshalInteractiveProofRequestV3(request)
	if err != nil {
		t.Fatal(err)
	}
	stream, err := a.host.NewStream(ctx, idB, invite.InteractiveSessionV3ProtocolID)
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Close()
	if err := writeV3Frame(stream, frame, invite.InteractiveSessionV3ProofFrame); err != nil {
		t.Fatal(err)
	}
	responseFrame, err := readV3Frame(stream, invite.InteractiveSessionV3ProofFrame)
	if err != nil {
		t.Fatalf("read proof response after authenticated connection: state=%+v err=%v", b.interactiveSession(imported.ID), err)
	}
	response, err := invite.ParseInteractiveProofResponseV3(responseFrame)
	if err != nil {
		t.Fatal(err)
	}
	if err := invite.VerifyInteractiveSessionProofResponseV3(response, request, idB); err != nil {
		t.Fatal(err)
	}
	if got := b.interactiveSession(imported.ID).State; got != "proof response sent · peer receipt unknown" {
		t.Fatalf("responder did not retain the accepted v3 session for proof: state=%q", got)
	}
}

func TestInteractiveV3CandidateUpdateSendWithoutExistingPathDoesNotDial(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	keyA, _ := newInteractiveNodeKey(t)
	keyB, idB := newInteractiveNodeKey(t)
	a := startV3DiagnosticNode(t, ctx, keyA)
	b := startV3DiagnosticNode(t, ctx, keyB)
	inviteURI, session, err := a.CreateInteractiveInviteV3(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	original, err := invite.ParseInteractiveInviteV3URI(inviteURI)
	if err != nil {
		t.Fatal(err)
	}
	stateB, _, err := b.localInteractiveCandidateStateV3(ctx)
	if err != nil {
		t.Fatal(err)
	}
	answer, err := invite.NewInteractiveAcceptV3(keyB, original, stateB)
	if err != nil {
		t.Fatal(err)
	}
	transcript, err := invite.InteractiveTranscriptDigestV3(original, answer)
	if err != nil {
		t.Fatal(err)
	}
	// Install only the already-validated transcript state needed to exercise
	// the public send precondition, without running any dial/check workflow.
	a.interactiveMu.Lock()
	entry := a.interactiveSessions[session.ID]
	entry.v3.accept = &answer
	entry.v3.transcript = transcript
	entry.v3.responderConfirmed = true
	entry.v3.localCandidateState = &original.State
	entry.view.PeerID = idB.String()
	entry.view.State = "bounded connectivity checks"
	beforeAttempts := entry.view.Attempts
	a.interactiveMu.Unlock()

	if a.Connected(idB) || b.Connected(peer.ID(a.PeerID())) {
		t.Fatal("no-path test unexpectedly has an authenticated connection")
	}
	view, err := a.SendInteractiveCandidateUpdateV3(ctx, session.ID)
	if err == nil || !strings.Contains(err.Error(), "no dial was attempted") {
		t.Fatalf("candidate update send without a path did not return the bounded no-dial error: view=%+v err=%v", view, err)
	}
	if a.Connected(idB) || view.Attempts != beforeAttempts {
		t.Fatalf("candidate update send initiated a dial or consumed attempt budget: connected=%t before=%d after=%d", a.Connected(idB), beforeAttempts, view.Attempts)
	}
}

func TestInteractiveV3UnknownResponderRequiresExplicitIdentityPin(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	keyA, _ := newInteractiveNodeKey(t)
	keyB, idB := newInteractiveNodeKey(t)
	_, otherID := newInteractiveNodeKey(t)
	a := startV3DiagnosticNode(t, ctx, keyA)
	b := startV3DiagnosticNode(t, ctx, keyB)
	uri, session, err := a.CreateInteractiveInviteV3(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	a.interactiveMu.Lock()
	manualDeadline := a.interactiveSessions[session.ID].v3.manualDeadlineElapsed
	a.interactiveMu.Unlock()
	if _, err := b.ImportInteractiveInviteV3(uri); err != nil {
		t.Fatal(err)
	}
	accept, _, err := b.AcceptInteractiveInviteV3(ctx, session.ID)
	if err != nil {
		t.Fatal(err)
	}
	view, err := a.ImportInteractiveAcceptV3(ctx, accept)
	if err != nil {
		t.Fatal(err)
	}
	if view.State != "awaiting responder identity confirmation" {
		t.Fatalf("unpinned responder was accepted without confirmation: %+v", view)
	}
	a.interactiveMu.Lock()
	unchangedManualDeadline := a.interactiveSessions[session.ID].v3.manualDeadlineElapsed
	identityConfirmDeadline := a.interactiveSessions[session.ID].v3.identityConfirmUntil
	a.interactiveMu.Unlock()
	if unchangedManualDeadline != manualDeadline || identityConfirmDeadline <= a.monotonicElapsed() {
		t.Fatal("Accept reset the original action deadline or omitted the separate bounded identity-confirmation window")
	}
	if _, err := a.ConfirmInteractiveInviteV3Responder(ctx, session.ID, otherID); err == nil {
		t.Fatal("a different responder identity replaced the first Accept")
	}
	if _, err := a.ConfirmInteractiveInviteV3Responder(ctx, session.ID, idB); err != nil {
		t.Fatal(err)
	}
	if err := waitFor(10*time.Second, func() bool { return a.interactiveSession(session.ID).State == "session authenticated" }); err != nil {
		t.Fatalf("explicit responder identity confirmation did not start proof workflow: %v state=%+v", err, a.interactiveSession(session.ID))
	}
}

func TestInteractiveV3DirectTCPProof(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	keyA, idA := newInteractiveNodeKey(t)
	keyB, idB := newInteractiveNodeKey(t)
	a := startV3DiagnosticNodeOn(t, ctx, keyA, "/ip4/127.0.0.1/tcp/0")
	b := startV3DiagnosticNodeOn(t, ctx, keyB, "/ip4/127.0.0.1/tcp/0")
	uri, session, err := a.CreateInteractiveInviteV3(ctx, idB.String())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.ImportInteractiveInviteV3(uri); err != nil {
		t.Fatal(err)
	}
	accept, _, err := b.AcceptInteractiveInviteV3(ctx, session.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.ImportInteractiveAcceptV3(ctx, accept); err != nil {
		t.Fatal(err)
	}
	if err := waitFor(10*time.Second, func() bool { return a.interactiveSession(session.ID).State == "session authenticated" }); err != nil {
		t.Fatalf("v3 TCP session proof failed: %v state=%+v", err, a.interactiveSession(session.ID))
	}
	if a.connectionCounts(idB).direct == 0 || b.connectionCounts(idA).direct == 0 {
		t.Fatal("v3 session did not establish a direct TCP connection")
	}
}

func TestInteractiveV3ProofOverRelayCircuit(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 35*time.Second)
	defer cancel()
	relayNode := relayTestNode(t, Options{Relay: true, DisableHolePunching: true})
	options := Options{ListenAddresses: []string{"/ip4/127.0.0.1/tcp/0"}, RelayDiagnostic: true, ForceRelay: relayNode.ListenAddresses()[0], RelayOnlyPeer: relayNode.PeerID(), DisableHolePunching: true,
		STUNMode: "disabled", Version: "0.5.17.5.2"}
	keyA, idA := newInteractiveNodeKey(t)
	keyB, idB := newInteractiveNodeKey(t)
	start := func(key libcrypto.PrivKey) *Node {
		t.Helper()
		n, err := StartWithOptions(ctx, key, options)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = n.Close() })
		return n
	}
	a, b := start(keyA), start(keyB)
	if err := waitFor(12*time.Second, func() bool { return a.Snapshot().Relay.ForcedAddress != "" && b.Snapshot().Relay.ForcedAddress != "" }); err != nil {
		t.Fatalf("test relay reservations were not ready: %v", err)
	}
	if err := a.AddEntryPoint(ctx, b.Snapshot().Relay.ForcedAddress); err != nil {
		t.Fatalf("initial relayed connection: %v", err)
	}
	if a.connectionType(idB) != "Relayed" || b.connectionType(idA) != "Relayed" {
		t.Fatalf("test peers did not connect exclusively through relay: A=%s B=%s", a.connectionType(idB), b.connectionType(idA))
	}
	observedRelayedNoise := false
	for _, pair := range []struct {
		node *Node
		peer peer.ID
	}{{a, idB}, {b, idA}} {
		connections := pair.node.host.Network().ConnsToPeer(pair.peer)
		if len(connections) == 0 {
			t.Fatalf("missing authenticated circuit connection for %s", pair.peer)
		}
		for _, connection := range connections {
			state := connection.ConnState()
			if transportFor(connection.RemoteMultiaddr()) == "libp2p-relay-v2" {
				if state.Security == "/noise" {
					observedRelayedNoise = true
				} else if state.Security != "" {
					t.Fatalf("Circuit Relay ConnState reports unexpected security protocol %q", state.Security)
				}
			}
		}
	}
	if !observedRelayedNoise {
		t.Fatal("neither relay endpoint exposed the negotiated Noise protocol through ConnState")
	}
	for _, connection := range a.host.Network().ConnsToPeer(idB) {
		if transportFor(connection.RemoteMultiaddr()) != "libp2p-relay-v2" {
			t.Fatalf("unexpected direct connection before v3 proof: %s", connection.RemoteMultiaddr())
		}
	}
	uri, session, err := a.CreateInteractiveInviteV3(ctx, idB.String())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.ImportInteractiveInviteV3(uri); err != nil {
		t.Fatal(err)
	}
	accept, _, err := b.AcceptInteractiveInviteV3(ctx, session.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.ImportInteractiveAcceptV3(ctx, accept); err != nil {
		t.Fatal(err)
	}
	if err := waitFor(10*time.Second, func() bool { return a.interactiveSession(session.ID).State == "session authenticated" }); err != nil {
		t.Fatalf("online proof over relay circuit failed: %v state=%+v", err, a.interactiveSession(session.ID))
	}
	if a.connectionType(idB) != "Relayed" || b.connectionType(idA) != "Relayed" {
		t.Fatal("v3 proof unexpectedly replaced the relay transport")
	}
	if _, err := b.SendInteractiveCandidateUpdateV3(ctx, session.ID); err != nil {
		t.Fatalf("candidate update did not use the existing authenticated relay circuit: %v", err)
	}
	if err := waitFor(5*time.Second, func() bool {
		return a.interactiveSession(session.ID).State == "candidate update awaiting local consent"
	}); err != nil {
		t.Fatalf("candidate update was not delivered over the existing relay circuit: %v state=%+v", err, a.interactiveSession(session.ID))
	}
}

func TestInteractiveV3SessionStateDoesNotSurviveRestart(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	keyA, _ := newInteractiveNodeKey(t)
	keyB, idB := newInteractiveNodeKey(t)
	a := startV3DiagnosticNode(t, ctx, keyA)
	b := startV3DiagnosticNode(t, ctx, keyB)
	uri, session, err := a.CreateInteractiveInviteV3(ctx, idB.String())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.ImportInteractiveInviteV3(uri); err != nil {
		t.Fatal(err)
	}
	if b.ConnectionCount() != 0 {
		t.Fatal("Invite import dialed before explicit Accept")
	}
	acceptURI, _, err := b.AcceptInteractiveInviteV3(ctx, session.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := a.Close(); err != nil {
		t.Fatal(err)
	}
	restarted := startV3DiagnosticNode(t, ctx, keyA)
	if _, err := restarted.ImportInteractiveAcceptV3(ctx, acceptURI); err == nil || !strings.Contains(err.Error(), "no active local v3 Invite") {
		t.Fatalf("old Accept restored state after restart: %v", err)
	}
	if restarted.interactiveSession(session.ID).ID != "" {
		t.Fatal("restart unexpectedly retained ephemeral session state")
	}
}

func TestInteractiveV3SameProcessReplayRemainsBlockedAfterViewPruning(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	keyA, _ := newInteractiveNodeKey(t)
	keyB, idB := newInteractiveNodeKey(t)
	a := startV3DiagnosticNode(t, ctx, keyA)
	b := startV3DiagnosticNode(t, ctx, keyB)
	uri, session, err := a.CreateInteractiveInviteV3(ctx, idB.String())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.ImportInteractiveInviteV3(uri); err != nil {
		t.Fatal(err)
	}
	if !b.CancelInteractiveSession(session.ID) {
		t.Fatal("pending v3 Invite could not be cancelled")
	}
	b.interactiveMu.Lock()
	entry := b.interactiveSessions[session.ID]
	entry.terminalRetainUntilElapsed = b.monotonicElapsed() - time.Second
	entry.terminalRetentionSet = true
	b.pruneInteractiveLocked(b.wallNow())
	_, stillActive := b.interactiveSessions[session.ID]
	b.interactiveMu.Unlock()
	if stillActive {
		t.Fatal("cancelled session view was not pruned")
	}
	if _, err := b.ImportInteractiveInviteV3(uri); err == nil || !strings.Contains(err.Error(), "already used in this process") {
		t.Fatalf("pruned same-process Session ID became reusable: %v", err)
	}
}

func startV3DiagnosticNode(t *testing.T, ctx context.Context, key libcrypto.PrivKey) *Node {
	return startV3DiagnosticNodeOn(t, ctx, key, "/ip4/127.0.0.1/udp/0/quic-v1")
}

func startV3DiagnosticNodeOn(t *testing.T, ctx context.Context, key libcrypto.PrivKey, listen string) *Node {
	t.Helper()
	n, err := StartWithOptions(ctx, key, Options{ListenAddresses: []string{listen},
		RelayDiagnostic: true, STUNMode: "disabled", RelayMode: "disabled", DisableHolePunching: true, Version: "0.5.17.5.2"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = n.Close() })
	return n
}

func TestInteractiveV3NetworkGenerationInvalidatesLocalCandidateSnapshot(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	key, peerID := newInteractiveNodeKey(t)
	n := startV3DiagnosticNode(t, ctx, key)
	if err := waitFor(10*time.Second, func() bool {
		return n.reachability.snapshot(n.wallNow()).NetworkGeneration > 0
	}); err != nil {
		t.Fatalf("network monitor did not establish a generation: %v", err)
	}
	generation := n.reachability.snapshot(n.wallNow()).NetworkGeneration
	entry := &interactiveSessionEntry{
		view: invite.InteractiveSession{ID: "generation-change", PeerID: peerID.String(), Direction: "initiator", State: "bounded connectivity checks"},
		v3: &interactiveV3Session{localCandidateState: &invite.InteractiveCandidateStateV3{
			PeerID: peerID.String(), NetworkGeneration: generation,
			Candidates: []invite.InteractiveCandidateV3{{ObservationID: "0102030405060708090a0b0c0d0e0f10", NetworkGeneration: generation, SocketGeneration: 1}},
		}},
		localExpirySet:     true,
		localExpiryElapsed: n.monotonicElapsed() + time.Hour,
	}
	var cancelled bool
	entry.cancel = func() { cancelled = true }
	n.interactiveMu.Lock()
	n.interactiveSessions[entry.view.ID] = entry
	n.interactiveMu.Unlock()
	n.reachability.setNetworkGeneration(generation + 1)
	n.invalidateInteractiveSessions(generation + 1)
	got := n.interactiveSession(entry.view.ID)
	if !cancelled || got.State != "waiting for fresh local candidates" || !strings.Contains(got.LastError, "network generation changed") {
		t.Fatalf("network generation change did not cancel checks and stale the local candidate snapshot: cancelled=%v session=%+v", cancelled, got)
	}
}

func TestInteractiveV3ExchangeIgnoresLargePeerWallClockOffsets(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	keyA, idA := newInteractiveNodeKey(t)
	keyB, idB := newInteractiveNodeKey(t)
	base := time.Now().UTC().Round(time.Second)
	clockA := networkclock.NewManualSource(base.Add(30 * 24 * time.Hour))
	clockB := networkclock.NewManualSource(base.Add(-30 * 24 * time.Hour))
	start := func(key libcrypto.PrivKey, source *networkclock.ManualSource) *Node {
		t.Helper()
		n, err := StartWithOptions(ctx, key, Options{ListenAddresses: []string{"/ip4/127.0.0.1/udp/0/quic-v1"},
			RelayDiagnostic: true, STUNMode: "disabled", RelayMode: "disabled", DisableHolePunching: true, Version: "0.5.17.5.2", ClockSource: source})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = n.Close() })
		return n
	}
	a, b := start(keyA, clockA), start(keyB, clockB)
	if err := a.host.Connect(ctx, peer.AddrInfo{ID: idB, Addrs: b.host.Addrs()}); err != nil {
		t.Fatalf("prepare existing authenticated connection: %v", err)
	}
	uri, session, err := a.CreateInteractiveInviteV3(ctx, idB.String())
	if err != nil {
		t.Fatal(err)
	}
	clockB.JumpWall(40 * 365 * 24 * time.Hour)
	if _, err := b.ImportInteractiveInviteV3(uri); err != nil {
		t.Fatalf("peer with a large independent wall-clock offset rejected timestamp-free Invite: %v", err)
	}
	accept, _, err := b.AcceptInteractiveInviteV3(ctx, session.ID)
	if err != nil {
		t.Fatal(err)
	}
	clockA.JumpWall(-60 * 365 * 24 * time.Hour)
	if _, err := a.ImportInteractiveAcceptV3(ctx, accept); err != nil {
		t.Fatalf("initiator with a large backward wall-clock jump rejected timestamp-free Accept: %v", err)
	}
	if err := waitFor(10*time.Second, func() bool { return a.interactiveSession(session.ID).State == "session authenticated" }); err != nil {
		t.Fatalf("online proof depended on peer calendar clocks: %v state=%+v", err, a.interactiveSession(session.ID))
	}
	clockB.JumpWall(-50 * 365 * 24 * time.Hour)
	update, _, err := b.CreateInteractiveCandidateUpdateV3(ctx, session.ID)
	if err != nil {
		t.Fatalf("candidate update creation after a wall-clock jump: %v", err)
	}
	clockA.JumpWall(70 * 365 * 24 * time.Hour)
	if _, err := a.ImportInteractiveCandidateUpdateV3(update); err != nil {
		t.Fatalf("candidate update validation depended on peer calendar clocks: %v", err)
	}
	if got := a.interactiveSession(session.ID); got.State != "candidate update awaiting local consent" {
		t.Fatalf("candidate update did not remain pending explicit local approval: %+v", got)
	}
	if a.connectionCounts(idB).direct == 0 || b.connectionCounts(idA).direct == 0 {
		t.Fatal("clock-offset test did not retain its already authenticated direct transport")
	}
}

func TestInteractiveV3SessionAndActionDeadlinesIgnoreWallClockJumps(t *testing.T) {
	base := time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)
	source := networkclock.NewManualSource(base)
	n := &Node{clock: networkclock.NewMonitor(source), interactiveSessions: make(map[string]*interactiveSessionEntry), v3Runtime: &interactiveV3Runtime{proofLast: make(map[peer.ID]time.Duration)}}
	entry := &interactiveSessionEntry{v3: &interactiveV3Session{}, view: invite.InteractiveSession{ID: "session", State: "pending explicit accept", ExpiresAt: base.Add(invite.InteractiveSessionV3MaxLifetime)}}
	n.interactiveMu.Lock()
	if err := n.initializeV3EntryLocked(entry, base, nil); err != nil {
		n.interactiveMu.Unlock()
		t.Fatal(err)
	}
	n.interactiveSessions["session"] = entry
	n.interactiveMu.Unlock()
	actionDeadline := entry.v3.manualDeadlineElapsed
	source.JumpWall(10 * 365 * 24 * time.Hour)
	if n.sessionExpiredLocked(entry, source.WallNow()) || n.monotonicElapsed() >= actionDeadline {
		t.Fatal("wall-clock jump expired a monotonic v3 session or manual action")
	}
	source.JumpWall(-20 * 365 * 24 * time.Hour)
	if n.sessionExpiredLocked(entry, source.WallNow()) || n.monotonicElapsed() >= actionDeadline {
		t.Fatal("backward wall-clock jump changed v3 authorization state")
	}
	source.Advance(invite.InteractiveSessionV3ActionLimit)
	if n.sessionExpiredLocked(entry, source.WallNow()) {
		t.Fatal("manual action deadline incorrectly expired the whole session")
	}
	if n.monotonicElapsed() < actionDeadline {
		t.Fatal("manual action deadline did not advance with monotonic time")
	}
	source.Advance(invite.InteractiveSessionV3MaxLifetime - invite.InteractiveSessionV3ActionLimit)
	if !n.sessionExpiredLocked(entry, source.WallNow()) {
		t.Fatal("90-minute monotonic session lifetime did not expire")
	}
}
