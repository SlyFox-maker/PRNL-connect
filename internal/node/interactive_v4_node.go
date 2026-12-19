package node

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peer"
	libp2pswarm "github.com/libp2p/go-libp2p/p2p/net/swarm"
	ma "github.com/multiformats/go-multiaddr"
	"github.com/pornaul/pornaul/internal/control"
	"github.com/pornaul/pornaul/internal/coordination"
	"github.com/pornaul/pornaul/internal/invite"
)

const (
	interactiveV4ProofsPerSession        = 4
	interactiveV4ProofPeerBurst          = interactiveSessionsPerPeer
	interactiveV4MaxCoordinatorAttempts  = 3
	interactiveV4MaxStrategyObservations = 8
)

// CreateInteractiveInviteV4 creates an unpinned Invite and automatically asks
// up to three currently connected, explicitly opted-in peers for signed
// coordinator entries. No recipient identity is needed or disclosed here.
func (n *Node) CreateInteractiveInviteV4(ctx context.Context) (string, invite.InteractiveSession, error) {
	return n.createInteractiveInviteV4(ctx, false)
}

func (n *Node) createInteractiveInviteV4(ctx context.Context, includeV7Freshness bool) (string, invite.InteractiveSession, error) {
	if n == nil || n.ctx == nil || n.ctx.Err() != nil || n.coordinationV2 == nil {
		return "", invite.InteractiveSession{}, errors.New("Interactive Invite v4 is unavailable")
	}
	if ctx == nil {
		ctx = n.ctx
	}
	state, localDeadlines, err := n.localInteractiveCandidateStateV3(ctx)
	if err != nil {
		return "", invite.InteractiveSession{}, err
	}
	sessionID, challenge, err := invite.NewInteractiveInviteV4Session()
	if err != nil {
		return "", invite.InteractiveSession{}, err
	}
	entries := n.requestV4CoordinatorEntries(ctx, sessionID, challenge, includeV7Freshness)
	key := n.host.Peerstore().PrivKey(n.host.ID())
	value, err := invite.NewInteractiveInviteV4(key, sessionID, challenge, state, entries)
	if err != nil {
		return "", invite.InteractiveSession{}, err
	}
	uri, err := invite.FormatInteractiveInviteV4URI(value)
	if err != nil {
		return "", invite.InteractiveSession{}, err
	}
	now := n.wallNow()
	view := invite.InteractiveSession{ID: sessionID, ProtocolVersion: invite.InteractiveSessionV4Schema, Direction: "initiator", State: "awaiting v4 Accept", CandidateCount: len(state.Candidates), IssuedAt: now, ExpiresAt: now.Add(invite.InteractiveSessionV4MaxLifetime), UpdatedAt: now}
	var v5 *interactiveV5Session
	if includeV7Freshness {
		v5 = &interactiveV5Session{inviteV6Protocol: invite.InteractiveSessionV7ProtocolID}
	}
	entry := &interactiveSessionEntry{view: view, v4: &interactiveV4Session{invite: &value, proofRequests: make(map[string]interactiveV4ProofReplay), grantWake: make(chan struct{}, 1), coordinatorDeadlines: make(map[string]time.Duration)}, v5: v5}
	n.interactiveMu.Lock()
	n.pruneInteractiveLocked(now)
	if n.interactiveClosing || n.ctx.Err() != nil {
		n.interactiveMu.Unlock()
		return "", invite.InteractiveSession{}, errors.New("node is shutting down")
	}
	if err := n.checkInteractiveCapacityLocked("", now); err != nil {
		n.interactiveMu.Unlock()
		return "", invite.InteractiveSession{}, err
	}
	if n.interactiveSessions[sessionID] != nil || n.interactiveStarted[sessionID] > n.monotonicElapsed() {
		n.interactiveMu.Unlock()
		return "", invite.InteractiveSession{}, errors.New("interactive v4 Session ID collision")
	}
	n.initializeInteractiveV4EntryLocked(entry, state, localDeadlines, nil)
	for _, coordinatorEntry := range value.Coordinators {
		entry.v4.coordinatorDeadlines[coordinatorEntry.Coordinator] = n.monotonicElapsed() + time.Duration(coordinatorEntry.TTLMillis)*time.Millisecond
		if includeV7Freshness {
			for _, candidate := range coordinatorEntry.Candidates {
				if candidate.FreshnessTTLMillis > 0 {
					entry.candidateExpiryElapsed[interactiveV4CandidateDeadlineKey(coordinatorEntry.Coordinator, candidate.ObservationID)] =
						n.monotonicElapsed() + time.Duration(candidate.FreshnessTTLMillis)*time.Millisecond
				}
			}
		}
	}
	n.interactiveSessions[sessionID] = entry
	n.interactiveStarted[sessionID] = entry.localExpiryElapsed
	view = n.sessionViewLocked(entry, now)
	n.interactiveMu.Unlock()
	n.emitInteractive("interactive-v4-invite-created", view, nil)
	if len(value.Coordinators) != 0 {
		n.emitInteractive("interactive-v4-coordinator-entries-created", view, nil)
	}
	return uri, view, nil
}

func (n *Node) requestV4CoordinatorEntries(ctx context.Context, sessionID, challenge string, includeV7Freshness bool) []invite.InteractiveCoordinatorEntryV4 {
	if n.coordinationV2 == nil || ctx.Err() != nil {
		return nil
	}
	peers := append([]peer.ID(nil), n.host.Network().Peers()...)
	sort.Slice(peers, func(i, j int) bool { return peers[i].String() < peers[j].String() })
	entries := make([]invite.InteractiveCoordinatorEntryV4, 0, interactiveV4MaxCoordinatorAttempts)
	attempts := 0
	for _, id := range peers {
		if id == n.host.ID() || attempts >= interactiveV4MaxCoordinatorAttempts || len(entries) >= invite.InteractiveSessionV4MaxCoordinators || ctx.Err() != nil {
			break
		}
		state, ok := n.control.RemoteState(id)
		if !ok || !controlSupportsV4Coordination(state) {
			continue
		}
		attempts++
		attemptCtx, cancel := context.WithTimeout(ctx, operationTimeout)
		var entry invite.InteractiveCoordinatorEntryV4
		var err error
		if includeV7Freshness {
			var freshness *invite.InteractiveCoordinatorFreshnessV7
			entry, freshness, err = n.coordinationV2.RequestEntryV7(attemptCtx, id, sessionID, challenge)
			entry.FreshnessV7 = freshness
		} else {
			entry, err = n.coordinationV2.RequestEntry(attemptCtx, id, sessionID, challenge)
		}
		cancel()
		if err == nil {
			entries = append(entries, entry)
		}
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Coordinator < entries[j].Coordinator })
	return entries
}

func controlSupportsV4Coordination(state control.State) bool {
	for _, capability := range state.Capabilities {
		if capability == "connection-coordination-v2" {
			for _, protocolID := range state.ControlProtocols {
				if protocolID == "/pornaul/connection-coordination/2.0.0" {
					return true
				}
			}
		}
	}
	return false
}

// AcceptInteractiveInviteV4 is the consent action for an unpinned Invite. It
// signs the recipient identity and automatically arms the bounded reverse
// path and coordinator wait lifecycle.
func (n *Node) AcceptInteractiveInviteV4(ctx context.Context, raw string, confirmedInitiator peer.ID) (string, invite.InteractiveSession, error) {
	return n.acceptInteractiveInviteV4(ctx, raw, confirmedInitiator, true)
}

func (n *Node) acceptInteractiveInviteV4(ctx context.Context, raw string, confirmedInitiator peer.ID, startChecks bool) (string, invite.InteractiveSession, error) {
	if n == nil || n.ctx == nil || n.ctx.Err() != nil {
		return "", invite.InteractiveSession{}, errors.New("node is not running")
	}
	if ctx == nil {
		ctx = n.ctx
	}
	value, err := invite.ParseInteractiveInviteV4URI(raw)
	if err != nil {
		return "", invite.InteractiveSession{}, err
	}
	if value.Initiator == n.host.ID().String() {
		return "", invite.InteractiveSession{}, errors.New("cannot accept an Invite created by this node")
	}
	if confirmedInitiator == "" || confirmedInitiator.String() != value.Initiator {
		return "", invite.InteractiveSession{}, errors.New("the full v4 Invite signer Peer ID must be explicitly confirmed")
	}
	if value.State.Diagnostic && !n.relayDiagnostic {
		return "", invite.InteractiveSession{}, errors.New("loopback diagnostic candidates require the explicit local diagnostic option")
	}
	n.interactiveMu.Lock()
	n.pruneInteractiveLocked(n.wallNow())
	if existing := n.interactiveSessions[value.SessionID]; existing != nil {
		if existing.v4 == nil || existing.v4.invite == nil || !sameInteractiveInviteV4(*existing.v4.invite, value) {
			n.interactiveMu.Unlock()
			return "", invite.InteractiveSession{}, fmt.Errorf("%w: Session ID is already bound to another v4 message", invite.ErrReplayDetected)
		}
		if existing.v4.accept != nil {
			token, view := existing.acceptURI, n.sessionViewLocked(existing, n.wallNow())
			n.interactiveMu.Unlock()
			if startChecks {
				_ = n.startInteractiveV4Checks(value.SessionID)
			}
			return token, view, nil
		}
		n.interactiveMu.Unlock()
		return "", invite.InteractiveSession{}, errors.New("this v4 Invite is already being accepted")
	}
	if n.interactiveStarted[value.SessionID] > n.monotonicElapsed() {
		n.interactiveMu.Unlock()
		return "", invite.InteractiveSession{}, fmt.Errorf("%w: this v4 Session ID was already used in this process", invite.ErrReplayDetected)
	}
	if err := n.checkInteractiveCapacityLocked(value.Initiator, n.wallNow()); err != nil {
		n.interactiveMu.Unlock()
		return "", invite.InteractiveSession{}, err
	}
	n.interactiveMu.Unlock()

	state, localDeadlines, err := n.localInteractiveCandidateStateV3(ctx)
	if err != nil {
		return "", invite.InteractiveSession{}, err
	}
	if value.State.Diagnostic && !state.Diagnostic {
		return "", invite.InteractiveSession{}, errors.New("diagnostic Invite state is not supported by this local profile")
	}
	answer, err := invite.NewInteractiveAcceptV4(n.host.Peerstore().PrivKey(n.host.ID()), value, state)
	if err != nil {
		return "", invite.InteractiveSession{}, err
	}
	uri, err := invite.FormatInteractiveAcceptV4URI(answer, value)
	if err != nil {
		return "", invite.InteractiveSession{}, err
	}
	now := n.wallNow()
	view := invite.InteractiveSession{ID: value.SessionID, ProtocolVersion: invite.InteractiveSessionV4Schema, PeerID: value.Initiator, Direction: "responder", State: "waiting for v4 initiator", AuthorizationState: "locally confirmed", ProofState: "awaiting peer proof request", CandidateCount: len(value.State.Candidates) + len(state.Candidates), IssuedAt: now, ExpiresAt: now.Add(invite.InteractiveSessionV4MaxLifetime), UpdatedAt: now}
	entry := &interactiveSessionEntry{view: view, acceptURI: uri, v4: &interactiveV4Session{invite: &value, accept: &answer, responderConfirmed: true, proofRequests: make(map[string]interactiveV4ProofReplay), grantWake: make(chan struct{}, 1), coordinatorDeadlines: make(map[string]time.Duration)}}
	n.interactiveMu.Lock()
	if n.interactiveClosing || n.ctx.Err() != nil {
		n.interactiveMu.Unlock()
		return "", invite.InteractiveSession{}, errors.New("node is shutting down")
	}
	if existing := n.interactiveSessions[value.SessionID]; existing != nil {
		n.interactiveMu.Unlock()
		return n.acceptInteractiveInviteV4(ctx, raw, confirmedInitiator, startChecks)
	}
	if err := n.checkInteractiveCapacityLocked(value.Initiator, now); err != nil {
		n.interactiveMu.Unlock()
		return "", invite.InteractiveSession{}, err
	}
	n.initializeInteractiveV4EntryLocked(entry, state, localDeadlines, &value.State)
	n.interactiveSessions[value.SessionID] = entry
	n.interactiveStarted[value.SessionID] = entry.localExpiryElapsed
	view = n.sessionViewLocked(entry, now)
	n.interactiveMu.Unlock()
	n.emitInteractive("interactive-v4-invite-accepted", view, nil)
	if startChecks {
		if err := n.startInteractiveV4Checks(value.SessionID); err != nil {
			n.finishInteractiveV4(value.SessionID, "waiting for v4 initiator", err)
		}
	}
	return uri, n.interactiveSession(value.SessionID), nil
}

// ConnectInteractiveInviteV4 accepts a signed Accept only after the exact
// responder Peer ID has been shown to and confirmed by the local user.
func (n *Node) ConnectInteractiveInviteV4(ctx context.Context, raw string, confirmedResponder peer.ID) (invite.InteractiveSession, error) {
	return n.connectInteractiveInviteV4(ctx, raw, confirmedResponder, true)
}

func (n *Node) connectInteractiveInviteV4(ctx context.Context, raw string, confirmedResponder peer.ID, startChecks bool) (invite.InteractiveSession, error) {
	if n == nil || n.ctx == nil || n.ctx.Err() != nil || ctx == nil {
		return invite.InteractiveSession{}, errors.New("node and bounded connection context are required")
	}
	acceptValue, err := invite.ParseInteractiveAcceptV4URI(raw)
	if err != nil {
		return invite.InteractiveSession{}, err
	}
	if confirmedResponder == "" || confirmedResponder.String() != acceptValue.Responder {
		return invite.InteractiveSession{}, errors.New("the full v4 responder Peer ID must be explicitly confirmed")
	}
	n.interactiveMu.Lock()
	n.pruneInteractiveLocked(n.wallNow())
	entry := n.interactiveSessions[acceptValue.SessionID]
	if entry == nil || entry.v4 == nil || entry.v4.invite == nil || entry.view.Direction != "initiator" || entry.v4.invite.Initiator != n.host.ID().String() {
		n.interactiveMu.Unlock()
		return invite.InteractiveSession{}, errors.New("no active local v4 Invite matches this Accept")
	}
	original := *entry.v4.invite
	if entry.v4.accept != nil {
		if entry.v4.accept.Responder != acceptValue.Responder || !sameInteractiveAcceptV4(*entry.v4.accept, acceptValue) {
			n.interactiveMu.Unlock()
			return invite.InteractiveSession{}, fmt.Errorf("%w: this v4 session already accepted a different responder", invite.ErrReplayDetected)
		}
		view := n.sessionViewLocked(entry, n.wallNow())
		n.interactiveMu.Unlock()
		if view.State == "session authenticated" {
			return view, nil
		}
		if startChecks {
			if err := n.startInteractiveV4Checks(acceptValue.SessionID); err != nil {
				return view, err
			}
		}
		return n.interactiveSession(acceptValue.SessionID), nil
	}
	n.interactiveMu.Unlock()
	if err := invite.VerifyInteractiveAcceptV4(acceptValue, original); err != nil {
		return invite.InteractiveSession{}, err
	}
	if acceptValue.Initiator != n.host.ID().String() {
		return invite.InteractiveSession{}, errors.New("v4 Accept names another Invite initiator")
	}
	n.interactiveMu.Lock()
	entry = n.interactiveSessions[acceptValue.SessionID]
	if entry == nil || entry.v4 == nil || entry.v4.accept != nil || n.sessionExpiredLocked(entry, n.wallNow()) {
		n.interactiveMu.Unlock()
		return invite.InteractiveSession{}, errors.New("v4 Invite expired or changed while confirming its Accept")
	}
	entry.v4.accept = &acceptValue
	entry.v4.responderConfirmed = true
	entry.view.PeerID = acceptValue.Responder
	entry.view.State = "v4 identity confirmed · connectivity checks pending"
	entry.view.CandidateCount = len(original.State.Candidates) + len(acceptValue.State.Candidates)
	entry.view.UpdatedAt = n.wallNow()
	n.anchorInteractiveV4CandidatesLocked(entry, acceptValue.State, nil, true)
	view := n.sessionViewLocked(entry, n.wallNow())
	n.interactiveMu.Unlock()
	n.emitInteractive("interactive-v4-responder-confirmed", view, nil)
	if startChecks {
		if err := n.startInteractiveV4Checks(acceptValue.SessionID); err != nil {
			return view, err
		}
	}
	return n.interactiveSession(acceptValue.SessionID), nil
}

func (n *Node) initializeInteractiveV4EntryLocked(entry *interactiveSessionEntry, local invite.InteractiveCandidateStateV3, deadlines map[string]time.Duration, remote *invite.InteractiveCandidateStateV3) {
	nowElapsed := n.monotonicElapsed()
	entry.localExpiryElapsed = nowElapsed + invite.InteractiveSessionV4MaxLifetime
	entry.localExpirySet = true
	entry.candidateExpiryElapsed = make(map[string]time.Duration)
	entry.v4.manualDeadlineElapsed = nowElapsed + invite.InteractiveSessionV4ActionLimit
	entry.v4.coordinatorDeadlines = make(map[string]time.Duration)
	if entry.v4.invite != nil {
		for _, coordinatorEntry := range entry.v4.invite.Coordinators {
			entry.v4.coordinatorDeadlines[coordinatorEntry.Coordinator] = nowElapsed + time.Duration(coordinatorEntry.TTLMillis)*time.Millisecond
		}
	}
	entry.v4.grantWake = make(chan struct{}, 1)
	if entry.v4.proofRequests == nil {
		entry.v4.proofRequests = make(map[string]interactiveV4ProofReplay)
	}
	n.anchorInteractiveV4CandidatesLocked(entry, local, deadlines, false)
	if remote != nil {
		n.anchorInteractiveV4CandidatesLocked(entry, *remote, nil, true)
	}
}

func (n *Node) anchorInteractiveV4CandidatesLocked(entry *interactiveSessionEntry, state invite.InteractiveCandidateStateV3, localDeadlines map[string]time.Duration, remote bool) {
	if entry == nil || entry.v4 == nil {
		return
	}
	nowElapsed := n.monotonicElapsed()
	for _, candidate := range state.Candidates {
		key := interactiveV4CandidateDeadlineKey(state.PeerID, candidate.ObservationID)
		if _, exists := entry.candidateExpiryElapsed[key]; exists {
			continue
		}
		deadline := nowElapsed + interactiveCandidateTTL
		if !remote && localDeadlines != nil {
			deadline = localDeadlines[candidate.ObservationID]
		}
		if deadline > nowElapsed {
			entry.candidateExpiryElapsed[key] = deadline
		}
	}
}

func interactiveV4CandidateDeadlineKey(peerID, observationID string) string {
	return "v4:" + peerID + ":" + observationID
}

func sameInteractiveInviteV4(a, b invite.InteractiveInviteV4) bool {
	left, errA := invite.CanonicalInteractiveInviteV4(a)
	right, errB := invite.CanonicalInteractiveInviteV4(b)
	return errA == nil && errB == nil && string(left) == string(right)
}

func sameInteractiveAcceptV4(a, b invite.InteractiveAcceptV4) bool {
	left, errA := invite.CanonicalInteractiveAcceptV4(a)
	right, errB := invite.CanonicalInteractiveAcceptV4(b)
	return errA == nil && errB == nil && string(left) == string(right)
}

func (n *Node) startInteractiveV4Checks(sessionID string) error {
	n.interactiveMu.Lock()
	entry := n.interactiveSessions[sessionID]
	if n.interactiveClosing || n.ctx.Err() != nil || entry == nil || entry.v4 == nil || entry.v4.invite == nil || entry.v4.accept == nil || !entry.v4.responderConfirmed || interactiveV4SessionTerminal(entry.view.State) || n.sessionExpiredLocked(entry, n.wallNow()) {
		n.interactiveMu.Unlock()
		return errors.New("interactive v4 session is not active and identity-confirmed")
	}
	if entry.v4.checksRunning {
		n.interactiveMu.Unlock()
		return nil
	}
	if entry.v5 != nil && entry.v5.inviteV6Protocol == invite.InteractiveSessionV7ProtocolID &&
		(entry.v4.proofResponseWritesPending > 0 || entry.v4.proofResponseSent) {
		n.interactiveMu.Unlock()
		return errors.New("interactive v7 session proof response is already in progress or sent")
	}
	if entry.v5 != nil && entry.v5.inviteV6Protocol == invite.InteractiveSessionV7ProtocolID && entry.v5.v7Phase != "connecting" {
		n.interactiveMu.Unlock()
		return errors.New("interactive v7 session has not completed signed readiness")
	}
	elapsed := n.monotonicElapsed()
	if entry.v4.checkDeadlineSet && elapsed >= entry.v4.checkDeadlineElapsed {
		n.interactiveMu.Unlock()
		return errors.New("the v4 connectivity check window has expired")
	}
	if !entry.v4.checkDeadlineSet {
		window := invite.InteractiveSessionV4CheckWindow
		if entry.v5 != nil && isInteractiveV61OrV7(entry.v5.inviteV6Protocol) {
			window = invite.InteractiveV61ConnectWindow
		}
		entry.v4.checkDeadlineElapsed = elapsed + window
		entry.v4.checkDeadlineSet = true
	}
	remaining := entry.v4.checkDeadlineElapsed - elapsed
	if remaining <= 0 {
		n.interactiveMu.Unlock()
		return errors.New("the v4 connectivity check window has expired")
	}
	if entry.v4.dialAttempts >= interactiveDialRounds {
		n.interactiveMu.Unlock()
		return errors.New("the shared v4 dial budget is exhausted")
	}
	checkCtx, cancel := context.WithTimeout(n.ctx, remaining)
	stopCancel := context.AfterFunc(n.ctx, cancel)
	entry.cancel = cancel
	entry.v4.checkRunID++
	runID := entry.v4.checkRunID
	entry.v4.checksRunning = true
	entry.v4.checksDone = make(chan struct{})
	if entry.v5 != nil && entry.v5.inviteV6Protocol == invite.InteractiveSessionV7ProtocolID {
		entry.v5.v7Phase = "attempt started"
	}
	entry.view.State = "v4 bounded connectivity checks"
	entry.view.LastError = ""
	entry.view.UpdatedAt = n.wallNow()
	initiator := entry.view.Direction == "initiator"
	targetString := entry.v4.invite.Initiator
	if initiator {
		targetString = entry.v4.accept.Responder
	}
	target, err := peer.Decode(targetString)
	if err != nil || target == n.host.ID() {
		entry.cancel = nil
		entry.v4.checksRunning = false
		cancel()
		n.interactiveMu.Unlock()
		return errors.New("v4 session participant Peer ID is invalid")
	}
	n.workers.Add(1)
	view := entry.view
	n.interactiveMu.Unlock()
	n.cancelRecoveryForInteractivePeer(target)
	n.emitInteractive("interactive-v4-checks-started", view, nil)
	go n.runInteractiveV4Checks(sessionID, target, initiator, checkCtx, cancel, stopCancel, runID)
	return nil
}

func (n *Node) runInteractiveV4Checks(sessionID string, target peer.ID, initiator bool, ctx context.Context, cancel context.CancelFunc, stopCancel func() bool, runID uint64) {
	defer n.workers.Done()
	defer func() {
		n.expireInteractiveV5ICE(sessionID, "session checks completed")
		stopCancel()
		cancel()
		n.interactiveMu.Lock()
		if entry := n.interactiveSessions[sessionID]; entry != nil && entry.v4 != nil && entry.v4.checkRunID == runID {
			entry.v4.checksRunning = false
			entry.cancel = nil
			if entry.v4.checksDone != nil {
				close(entry.v4.checksDone)
				entry.v4.checksDone = nil
			}
			if entry.v5 != nil && isInteractiveV61OrV7(entry.v5.inviteV6Protocol) {
				entry.v5.v6AttemptActive = false
			}
		}
		n.interactiveMu.Unlock()
		n.wakeRecovery()
	}()
	if n.Connected(target) {
		if initiator {
			if err := n.runInteractiveV4Proof(sessionID, target, ctx); err != nil {
				n.finishInteractiveV4(sessionID, "proof failed", err)
			}
		}
		if !initiator {
			_ = n.sendInteractiveV7FastPathAccept(ctx, sessionID, target)
			n.waitInteractiveV4Responder(ctx, sessionID, target)
			n.finishInteractiveV4Wait(sessionID, initiator, ctx)
		}
		return
	}
	if !n.v4LocalGenerationCurrent(sessionID) {
		n.finishInteractiveV4(sessionID, "waiting for fresh candidates", errors.New("the local network generation changed after v4 candidates were collected"))
		return
	}
	remoteInvite := !initiator
	var lastErr error
	plan := n.interactiveGenesisPlan(sessionID, target, remoteInvite)
	for _, strategy := range plan {
		if strategy != strategyInteractiveICE && strategy != strategyInteractiveDirect && strategy != strategyInteractivePredictedDirect && strategy != strategyInteractiveWebRTC {
			break // Later stages remain owned by this existing bounded worker below.
		}
		if ctx.Err() != nil || n.Connected(target) {
			break
		}
		observation, strategyStarted := n.beginInteractiveStrategyObservation(sessionID, strategy)
		switch strategy {
		case strategyInteractiveICE:
			lastErr = n.runInteractiveV5ICE(ctx, sessionID, target)
		case strategyInteractiveDirect:
			lastErr = n.dialInteractiveV4State(ctx, sessionID, target, remoteInvite, false)
		case strategyInteractivePredictedDirect:
			lastErr = n.dialInteractiveV7PredictedDirectState(ctx, sessionID, target, remoteInvite)
		case strategyInteractiveWebRTC:
			lastErr = n.dialInteractiveV6WebRTCState(ctx, sessionID, target)
		}
		n.finishInteractiveStrategyObservation(sessionID, observation, strategyStarted, lastErr, ctx.Err() != nil, n.Connected(target))
		if strategy == strategyInteractivePredictedDirect && n.Connected(target) {
			model := n.interactiveV7AuthenticatedPredictionModel(sessionID, target)
			n.recordInteractivePredictedDirectAttribution(sessionID, model, n.interactiveV7PredictedDirectCandidateCount(sessionID, target))
		}
	}
	if n.Connected(target) {
		if initiator {
			if proofErr := n.runInteractiveV4Proof(sessionID, target, ctx); proofErr != nil {
				n.finishInteractiveV4(sessionID, "proof failed", proofErr)
			}
		} else {
			_ = n.sendInteractiveV7FastPathAccept(ctx, sessionID, target)
			n.waitInteractiveV4Responder(ctx, sessionID, target)
			n.finishInteractiveV4Wait(sessionID, initiator, ctx)
		}
		return
	}
	// Direct Genesis is the primary path. Give both sides an immediate direct
	// attempt before a responder waits for coordinator grants; coordinator
	// availability must not decide whether the ordinary candidate path runs.
	if !initiator && connectivityPlanHas(plan, strategyInteractiveCoordination) {
		observation, strategyStarted := n.beginInteractiveStrategyObservation(sessionID, strategyInteractiveCoordination)
		n.runInteractiveV4CoordinatorWaits(ctx, sessionID)
		if ctx.Err() != nil {
			n.finishInteractiveStrategyObservation(sessionID, observation, strategyStarted, ctx.Err(), true, false)
			n.finishInteractiveV4Wait(sessionID, initiator, ctx)
			return
		}
		n.finishInteractiveStrategyObservation(sessionID, observation, strategyStarted, nil, false, n.Connected(target))
	}
	if n.Connected(target) {
		if initiator {
			if err := n.runInteractiveV4Proof(sessionID, target, ctx); err != nil {
				n.finishInteractiveV4(sessionID, "proof failed", err)
			}
		} else {
			_ = n.sendInteractiveV7FastPathAccept(ctx, sessionID, target)
			n.waitInteractiveV4Responder(ctx, sessionID, target)
			n.finishInteractiveV4Wait(sessionID, initiator, ctx)
		}
		return
	}
	if connectivityPlanHas(plan, strategyInteractiveCoordination) {
		observation, strategyStarted := -1, time.Time{}
		if initiator {
			observation, strategyStarted = n.beginInteractiveStrategyObservation(sessionID, strategyInteractiveCoordination)
		}
		for _, coordinatorEntry := range n.interactiveV4CoordinatorEntries(sessionID) {
			if !initiator {
				break
			}
			if ctx.Err() != nil || n.Connected(target) {
				break
			}
			if !n.v4CoordinatorCurrent(sessionID, coordinatorEntry.Coordinator) {
				continue
			}
			coordinator, err := peer.Decode(coordinatorEntry.Coordinator)
			if err != nil {
				continue
			}
			attemptCtx, attemptCancel := context.WithTimeout(ctx, operationTimeout)
			attemptCtx, stopOnTarget := n.contextUntilInteractivePeerConnection(attemptCtx, target)
			_ = n.connectV4Coordinator(attemptCtx, coordinator, n.interactiveV4CoordinatorCandidates(sessionID, coordinatorEntry))
			if attemptCtx.Err() == nil && !n.Connected(target) {
				inviteValue, acceptValue := n.interactiveV4Invite(sessionID), n.interactiveV4Accept(sessionID)
				if inviteValue == nil || acceptValue == nil {
					err = errors.New("v4 session transcript disappeared before coordinator authorization")
				} else {
					err = n.coordinationV2.Authorize(attemptCtx, coordinator, target, *inviteValue, *acceptValue)
				}
			} else {
				err = attemptCtx.Err()
			}
			stopOnTarget()
			attemptCancel()
			targetConnected := n.Connected(target)
			if err != nil && !targetConnected {
				n.emitInteractive("interactive-v4-coordinator-attempt-failed", n.interactiveSession(sessionID), err)
			} else if err == nil {
				n.emitInteractive("interactive-v4-coordinator-grant-authorized", n.interactiveSession(sessionID), nil)
			}
			n.incrementInteractiveV4CoordinatorAttempt(sessionID)
			if targetConnected {
				break
			}
			_, _ = n.waitInteractiveForPeerOrDelay(ctx, target, boundedWait(ctx, 2*time.Second))
		}
		if initiator {
			n.finishInteractiveStrategyObservation(sessionID, observation, strategyStarted, nil, ctx.Err() != nil, n.Connected(target))
		}
	}
	if connectivityPlanHas(plan, strategyInteractiveDirectRetry) && ctx.Err() == nil && !n.Connected(target) {
		observation, strategyStarted := n.beginInteractiveStrategyObservation(sessionID, strategyInteractiveDirectRetry)
		lastErr = n.retryInteractiveV4Direct(ctx, sessionID, target, remoteInvite, lastErr)
		n.finishInteractiveStrategyObservation(sessionID, observation, strategyStarted, lastErr, ctx.Err() != nil, n.Connected(target))
	}
	if n.Connected(target) {
		if initiator {
			if err := n.runInteractiveV4Proof(sessionID, target, ctx); err != nil {
				n.finishInteractiveV4(sessionID, "proof failed", err)
			}
		} else {
			n.waitInteractiveV4Responder(ctx, sessionID, target)
			n.finishInteractiveV4Wait(sessionID, initiator, ctx)
		}
		return
	}
	if !initiator {
		// The remote Relay candidate may belong to the Invite creator and be
		// present only in the signed Invite snapshot. The responder/new joiner
		// must be able to dial that fresh route too; the same worker, attempt
		// counter, deadline, candidate validation, and cancellation still apply.
		if connectivityPlanHas(plan, strategyInteractiveRelay) && ctx.Err() == nil && !n.Connected(target) {
			observation, strategyStarted := n.beginInteractiveStrategyObservation(sessionID, strategyInteractiveRelay)
			relayErr := n.dialInteractiveV4State(ctx, sessionID, target, remoteInvite, true)
			n.finishInteractiveStrategyObservation(sessionID, observation, strategyStarted, relayErr, ctx.Err() != nil, n.Connected(target))
		}
		if n.Connected(target) {
			_ = n.sendInteractiveV7FastPathAccept(ctx, sessionID, target)
		}
		n.waitInteractiveV4Responder(ctx, sessionID, target)
		n.finishInteractiveV4Wait(sessionID, initiator, ctx)
		return
	}
	if connectivityPlanHas(plan, strategyInteractiveRelay) && ctx.Err() == nil && !n.Connected(target) {
		observation, strategyStarted := n.beginInteractiveStrategyObservation(sessionID, strategyInteractiveRelay)
		relayErr := n.dialInteractiveV4State(ctx, sessionID, target, false, true)
		n.finishInteractiveStrategyObservation(sessionID, observation, strategyStarted, relayErr, ctx.Err() != nil, n.Connected(target))
		if relayErr == nil && n.Connected(target) {
			if proofErr := n.runInteractiveV4Proof(sessionID, target, ctx); proofErr != nil {
				n.finishInteractiveV4(sessionID, "proof failed", proofErr)
			}
			return
		}
	}
	for ctx.Err() == nil && !n.Connected(target) {
		_, _ = n.waitInteractiveForPeerOrDelay(ctx, target, boundedWait(ctx, time.Second))
	}
	if ctx.Err() == nil && n.Connected(target) {
		if err := n.runInteractiveV4Proof(sessionID, target, ctx); err != nil {
			n.finishInteractiveV4(sessionID, "proof failed", err)
		}
		return
	}
	state := "unreachable"
	if !initiator {
		state = "waiting for v4 initiator"
	}
	n.finishInteractiveV4(sessionID, state, ctx.Err())
}

func (n *Node) beginInteractiveStrategyObservation(sessionID string, strategy connectivityStrategy) (int, time.Time) {
	started := time.Now()
	n.interactiveMu.Lock()
	entry := n.interactiveSessions[sessionID]
	if entry == nil || len(entry.connectivityStrategies) >= interactiveV4MaxStrategyObservations {
		n.interactiveMu.Unlock()
		return -1, started
	}
	entry.connectivityStrategies = append(entry.connectivityStrategies, connectivityStrategyObservation{
		name: strategy, outcome: "running",
	})
	entry.view.UpdatedAt = n.wallNow()
	index := len(entry.connectivityStrategies) - 1
	planIndex := index
	if entry.v4 != nil {
		for candidateIndex, candidate := range entry.v4.connectivityPlan {
			if candidate == strategy {
				planIndex = candidateIndex
				break
			}
		}
	}
	entry.connectivityStrategies[index].planIndex = planIndex
	n.interactiveMu.Unlock()
	n.recordInteractiveStrategyBoundary(sessionID, strategy, planIndex, "started", 0, nil)
	return index, started
}

func (n *Node) finishInteractiveStrategyObservation(sessionID string, index int, started time.Time, err error, cancelled, connected bool) {
	if index < 0 {
		return
	}
	outcome := "completed"
	switch {
	case connected:
		outcome = "connected"
	case cancelled:
		outcome = "cancelled"
	case err != nil:
		outcome = "failed"
	}
	elapsed := time.Since(started).Milliseconds()
	if elapsed < 0 {
		elapsed = 0
	}
	n.interactiveMu.Lock()
	entry := n.interactiveSessions[sessionID]
	if entry == nil || index >= len(entry.connectivityStrategies) {
		n.interactiveMu.Unlock()
		return
	}
	entry.connectivityStrategies[index].outcome = outcome
	entry.connectivityStrategies[index].elapsed = time.Duration(elapsed) * time.Millisecond
	entry.view.UpdatedAt = n.wallNow()
	strategy := entry.connectivityStrategies[index].name
	planIndex := entry.connectivityStrategies[index].planIndex
	n.interactiveMu.Unlock()
	n.recordInteractiveStrategyBoundary(sessionID, strategy, planIndex, outcome, time.Duration(elapsed)*time.Millisecond, err)
}

func (n *Node) interactiveGenesisPlan(sessionID string, target peer.ID, remoteInvite bool) []connectivityStrategy {
	state := n.interactiveV4RemoteState(sessionID, remoteInvite)
	var direct, relay bool
	var directCandidates, relayCandidates, coordinatorCandidates int
	if state != nil {
		directAddresses, relayAddresses := interactiveV3Addresses(*state, target)
		directCandidates, relayCandidates = len(directAddresses), len(relayAddresses)
		direct, relay = directCandidates > 0, relayCandidates > 0
	}
	localICEReady, localICESkipReason := n.interactiveV5ICEPlanEligibility(sessionID)
	remoteICESupported, remoteICESkipReason := n.interactiveV6RemoteICEEligibility(sessionID)
	iceReady := localICEReady && remoteICESupported
	iceSkipReason := "insufficient-evidence"
	if !localICEReady {
		iceSkipReason = localICESkipReason
	} else if !remoteICESupported {
		iceSkipReason = remoteICESkipReason
	}
	webRTCCandidates := len(n.interactiveV6WebRTCCandidates(sessionID, target))
	coordinatorCandidates = len(n.interactiveV4CoordinatorEntries(sessionID))
	coordinator := coordinatorCandidates > 0
	predictions, predictedDirectSkipReason := n.interactiveV7PredictedDirectCandidatesWithReason(sessionID, target)
	predictedDirectCandidates := len(predictions)
	facts := interactivePlanFacts{
		ICEReady:                  iceReady,
		DirectCandidates:          direct,
		PredictedDirectCandidates: predictedDirectCandidates,
		DirectBeforeICE:           n.interactiveV7ShortLivedDirectCandidates(sessionID),
		WebRTCCandidates:          webRTCCandidates > 0,
		Coordinator:               coordinator,
		RelayCandidates:           relay,
		PreviousDirectPath:        n.hasFreshAuthenticatedDirectPath(target),
	}
	plan := planInteractiveGenesis(facts)
	iceDecision, iceDecisionReason := interactiveICEPlanDiagnostic(plan, iceReady, iceSkipReason)
	n.interactiveMu.Lock()
	if entry := n.interactiveSessions[sessionID]; entry != nil && entry.v4 != nil {
		entry.v4.connectivityPlan = append([]connectivityStrategy(nil), plan...)
		entry.view.ICEPlanDecision = iceDecision
		entry.view.ICEPlanSkipReason = iceDecisionReason
		entry.view.UpdatedAt = n.wallNow()
	}
	n.interactiveMu.Unlock()
	n.recordInteractiveGenesisPlan(sessionID, plan, directCandidates, predictedDirectCandidates, predictedDirectSkipReason, relayCandidates,
		webRTCCandidates, coordinatorCandidates, iceSkipReason)
	return plan
}

func (n *Node) dialInteractiveV7PredictedDirectState(ctx context.Context, sessionID string, target peer.ID, remoteInvite bool) error {
	if ctx == nil {
		return errors.New("predicted Direct dial context is required")
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if !n.v4LocalGenerationCurrent(sessionID) {
		return errors.New("local network generation changed before predicted Direct dial")
	}
	predictions := n.interactiveV7PredictedDirectCandidates(sessionID, target)
	if len(predictions) == 0 {
		return errors.New("no fresh signed predicted Direct candidate is available")
	}
	state := n.interactiveV4RemoteState(sessionID, remoteInvite)
	if state == nil {
		return errors.New("signed v7 candidate state is unavailable for predicted Direct dial")
	}
	_, relay := interactiveV3Addresses(*state, target)
	if n.interactiveV4DialAttempts(sessionID) >= interactiveV4DirectDialLimit(len(relay) > 0) {
		return errors.New("shared v4 Direct attempt budget exhausted; remaining slot retained for Relay or proof")
	}
	attempt, err := n.incrementInteractiveV4DialAttempt(sessionID)
	if err != nil {
		return err
	}
	addresses := make([]ma.Multiaddr, 0, len(predictions))
	for _, prediction := range predictions {
		addresses = append(addresses, prediction.address)
	}
	view := n.interactiveSession(sessionID)
	for _, prediction := range predictions {
		n.recordInteractiveV7PredictedCandidateSubmitted(sessionID, target, prediction, attempt, len(predictions))
	}
	n.emit(Event{Kind: "interactive-v4-predicted-direct-attempt", PeerID: target, Connections: n.ConnectionCount(),
		InteractiveSession: &view, inspectorSessionID: sessionID, NetworkGeneration: n.currentNetworkGeneration(time.Now()),
		inspectorDirection: "outbound", inspectorDialMode: "signed-prediction-portfolio", inspectorPath: "direct",
		inspectorTransport: "quic-v1", inspectorSocketGeneration: n.interactiveSocketGenerationForSession(sessionID)})
	started := time.Now()
	dialCtx, cancel := context.WithTimeout(ctx, interactiveDialTimeout)
	err = n.dialInteractiveAddressesMode(dialCtx, target, addresses, true, attempt%2 == 0)
	cancel()
	outcome := "failed"
	if err == nil && n.Connected(target) {
		outcome = "completed"
	} else if err == nil {
		err = errors.New("predicted Direct dial did not establish the expected authenticated peer")
	}
	n.recordInteractiveDialAttempt(sessionID, attempt, "predicted-direct", "signed-prediction-portfolio", "quic-v1",
		outcome, time.Since(started), err)
	return err
}

func (n *Node) interactiveV7PredictedDirectCandidateCount(sessionID string, target peer.ID) int {
	return len(n.interactiveV7PredictedDirectCandidates(sessionID, target))
}

func (n *Node) interactiveV7ShortLivedDirectCandidates(sessionID string) bool {
	n.interactiveMu.Lock()
	defer n.interactiveMu.Unlock()
	entry := n.interactiveSessions[sessionID]
	return entry != nil && entry.v5 != nil && entry.v5.inviteV6Protocol == invite.InteractiveSessionV7ProtocolID
}

func (n *Node) hasFreshAuthenticatedDirectPath(target peer.ID) bool {
	if n == nil || n.natProfiler == nil || target == "" {
		return false
	}
	now := n.wallNow()
	generation := n.currentNetworkGeneration(now)
	sockets := n.currentSocketGenerations()
	for _, evidence := range n.natProfiler.peerConnectivityFor(target.String()) {
		if evidence.EvidenceType == "connection-path" && evidence.AuthenticatedConnection &&
			evidence.ConnectionType == "direct" && evidence.Outcome == "authenticated-connection-success" &&
			peerConnectivityFreshness(evidence, now, generation, sockets) == "fresh" {
			return true
		}
	}
	return false
}

func (n *Node) runInteractiveV4CoordinatorWaits(ctx context.Context, sessionID string) {
	if n.coordinationV2 == nil {
		return
	}
	inviteValue, acceptValue := n.interactiveV4Invite(sessionID), n.interactiveV4Accept(sessionID)
	if inviteValue == nil || acceptValue == nil {
		return
	}
	target, err := peer.Decode(acceptValue.Initiator)
	if err != nil || target == n.host.ID() {
		return
	}
	for _, entry := range n.interactiveV4CoordinatorEntries(sessionID) {
		if ctx.Err() != nil || n.Connected(target) || n.interactiveV4CoordinatorAttempts(sessionID) >= interactiveV4MaxCoordinatorAttempts {
			return
		}
		if !n.v4CoordinatorCurrent(sessionID, entry.Coordinator) {
			continue
		}
		attempts := n.interactiveV4CoordinatorAttempts(sessionID)
		if attempts >= interactiveV4MaxCoordinatorAttempts {
			return
		}
		coordinator, err := peer.Decode(entry.Coordinator)
		if err != nil {
			continue
		}
		attemptCtx, cancel := context.WithTimeout(ctx, operationTimeout)
		attemptCtx, stopOnTarget := n.contextUntilInteractivePeerConnection(attemptCtx, target)
		_, err = n.coordinationV2.AwaitGrant(attemptCtx, entry, *inviteValue, *acceptValue)
		stopOnTarget()
		cancel()
		n.incrementInteractiveV4CoordinatorAttempt(sessionID)
		if n.Connected(target) {
			return
		}
		if err != nil {
			n.emitInteractive("interactive-v4-coordinator-wait-failed", n.interactiveSession(sessionID), err)
		}
		_ = coordinator // entry verification and the service bind the authenticated coordinator identity.
	}
}

func (n *Node) dialInteractiveV4State(ctx context.Context, sessionID string, target peer.ID, remoteInvite, relayOnly bool) error {
	state := n.interactiveV4RemoteState(sessionID, remoteInvite)
	if state == nil {
		return errors.New("no v4 candidate state is available for the requested direction")
	}
	direct, relay := interactiveV3Addresses(*state, target)
	addresses := direct
	if relayOnly {
		addresses = relay
	}
	if len(addresses) == 0 {
		return errors.New("v4 session has no fresh approved candidate for this path")
	}
	attempt, err := n.incrementInteractiveV4DialAttempt(sessionID)
	if err != nil {
		return err
	}
	view := n.interactiveSession(sessionID)
	var id peer.ID
	if view.PeerID != "" {
		id, _ = peer.Decode(view.PeerID)
	}
	path := "direct"
	if relayOnly {
		path = "relay"
	}
	dialMode := "ordinary"
	simultaneous := !relayOnly && attempt%2 == 0
	if simultaneous {
		dialMode = "simultaneous"
	}
	n.emit(Event{Kind: "interactive-v4-connectivity-attempt", PeerID: id, Connections: n.ConnectionCount(),
		InteractiveSession: &view, inspectorSessionID: sessionID, NetworkGeneration: n.currentNetworkGeneration(time.Now()),
		inspectorDirection: "outbound", inspectorDialMode: dialMode, inspectorPath: path, inspectorTransport: "unknown",
		inspectorSocketGeneration: n.interactiveSocketGenerationForSession(sessionID)})
	started := time.Now()
	dialCtx, cancel := context.WithTimeout(ctx, interactiveDialTimeout)
	err = n.dialInteractiveAddressesMode(dialCtx, target, addresses, !relayOnly, simultaneous)
	cancel()
	outcome := "completed"
	if err != nil {
		outcome = "failed"
	}
	transport := "unknown"
	if len(addresses) == 1 {
		transport = diagnosticTransport(transportFor(addresses[0]))
	}
	n.recordInteractiveDialAttempt(sessionID, attempt, path, dialMode, transport, outcome, time.Since(started), err)
	return err
}

func (n *Node) waitInteractiveV4Responder(ctx context.Context, sessionID string, target peer.ID) {
	for ctx.Err() == nil {
		if n.Connected(target) {
			_ = n.sendInteractiveV7FastPathAccept(ctx, sessionID, target)
		}
		if n.interactiveSession(sessionID).State == "session authenticated" {
			return
		}
		wake := n.interactiveV4GrantWake(sessionID)
		select {
		case <-ctx.Done():
			return
		case <-wake:
			var err error
			if len(n.interactiveV6WebRTCCandidates(sessionID, target)) > 0 {
				err = n.dialInteractiveV6WebRTCState(ctx, sessionID, target)
			}
			if !n.Connected(target) {
				err = n.dialInteractiveV4State(ctx, sessionID, target, true, false)
			}
			if err != nil && ctx.Err() == nil {
				n.emitInteractive("interactive-v4-reverse-attempt-failed", n.interactiveSession(sessionID), err)
			}
		case <-time.After(100 * time.Millisecond):
			if n.Connected(target) && n.interactiveSession(sessionID).State == "proof response sent · peer receipt unknown" {
				return
			}
		}
	}
}

func boundedWait(ctx context.Context, maximum time.Duration) time.Duration {
	if ctx == nil {
		return maximum
	}
	if deadline, ok := ctx.Deadline(); ok {
		return max(0, min(maximum, time.Until(deadline)))
	}
	return maximum
}

func (n *Node) runInteractiveV4Proof(sessionID string, target peer.ID, ctx context.Context) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if len(n.host.Network().ConnsToPeer(target)) == 0 {
		return errors.New("v4 session proof requires an already-authenticated connection")
	}
	n.interactiveMu.Lock()
	entry := n.interactiveSessions[sessionID]
	if entry == nil || entry.v4 == nil || entry.v4.invite == nil || entry.v4.accept == nil || entry.view.Direction != "initiator" || !entry.v4.responderConfirmed || interactiveV4SessionTerminal(entry.view.State) || n.sessionExpiredLocked(entry, n.wallNow()) {
		n.interactiveMu.Unlock()
		return errors.New("no active, identity-confirmed v4 transcript is available for proof")
	}
	if entry.view.PeerID != target.String() || entry.v4.invite.Initiator != n.host.ID().String() || entry.v4.accept.Responder != target.String() || entry.v4.proofRequests == nil {
		n.interactiveMu.Unlock()
		return errors.New("v4 session proof target does not match its transcript")
	}
	if entry.v4.dialAttempts >= interactiveDialRounds || entry.v4.manualDeadlineElapsed <= n.monotonicElapsed() {
		n.interactiveMu.Unlock()
		return errors.New("v4 session proof is outside its bounded session budget")
	}
	original, answer := *entry.v4.invite, *entry.v4.accept
	entry.v4.dialAttempts++ // one bounded proof stream per authenticated attempt
	entry.view.Attempts = entry.v4.dialAttempts
	entry.v4.proofState = "request created"
	entry.view.ProofState = entry.v4.proofState
	entry.view.UpdatedAt = n.wallNow()
	n.interactiveMu.Unlock()
	request, err := invite.NewInteractiveSessionProofRequestV4(n.host.Peerstore().PrivKey(n.host.ID()), original, answer)
	if err != nil {
		return err
	}
	frame, err := invite.MarshalInteractiveSessionProofRequestV4(request)
	if err != nil {
		return err
	}
	proofCtx, cancel := context.WithTimeout(ctx, invite.InteractiveSessionV4ProofLimit)
	defer cancel()
	proofCtx = network.WithNoDial(proofCtx, "interactive v4 proof requires an existing authenticated connection")
	proofCtx = network.WithAllowLimitedConn(proofCtx, "interactive v4 proof may use an authenticated relay circuit")
	stream, err := n.host.NewStream(proofCtx, target, invite.InteractiveSessionV4ProtocolID)
	if err != nil {
		return fmt.Errorf("open v4 proof stream over authenticated connection: %w", err)
	}
	defer stream.Close()
	_ = stream.SetDeadline(time.Now().Add(invite.InteractiveSessionV4ProofLimit))
	if err := writeV3Frame(stream, frame, invite.InteractiveSessionV4ProofFrame); err != nil {
		return err
	}
	n.setInteractiveV4ProofState(sessionID, "request sent · awaiting signed response")
	responseFrame, err := readV3Frame(stream, invite.InteractiveSessionV4ProofFrame)
	if err != nil {
		return err
	}
	response, err := invite.ParseInteractiveSessionProofResponseV4(responseFrame)
	if err != nil {
		return err
	}
	if err := invite.VerifyInteractiveSessionProofResponseV4(response, request, target); err != nil {
		return err
	}
	n.interactiveMu.Lock()
	entry = n.interactiveSessions[sessionID]
	if entry == nil || entry.v4 == nil || entry.v4.invite == nil || entry.v4.accept == nil || !entry.v4.responderConfirmed || interactiveV4SessionTerminal(entry.view.State) || n.sessionExpiredLocked(entry, n.wallNow()) {
		n.interactiveMu.Unlock()
		return errors.New("v4 session ended before proof completion")
	}
	entry.view.State = "session authenticated"
	entry.v4.proofState = "response verified locally"
	entry.view.ProofState = entry.v4.proofState
	entry.view.LastError = ""
	entry.view.Transport = interactiveConnectedTransport(n, target.String())
	if entry.v5 != nil && entry.v5.inviteV6Protocol == invite.InteractiveSessionV7ProtocolID {
		entry.v5.v7Phase = "authenticated"
		entry.v5.v7RelayRefreshPending = false
		entry.view.RelayCandidateRefreshStatus = ""
	}
	entry.view.UpdatedAt = n.wallNow()
	view := entry.view
	n.interactiveMu.Unlock()
	n.emitInteractive("interactive-v4-session-authenticated", view, nil)
	return nil
}

// retryInteractiveV4Direct applies the same bounded, alternating QUIC dial
// roles used by v3. The path budget reserves one v4 attempt for proof and, if
// present, one for Relay fallback. Coordinator work and direct retries share
// the existing monotonic check deadline.
func (n *Node) retryInteractiveV4Direct(ctx context.Context, sessionID string, target peer.ID, remoteInvite bool, lastErr error) error {
	if ctx == nil {
		return errors.New("v4 direct retry context is required")
	}
	if target == "" || ctx.Err() != nil {
		return ctx.Err()
	}
	state := n.interactiveV4RemoteState(sessionID, remoteInvite)
	if state == nil {
		return errors.New("no v4 candidate state is available for direct retries")
	}
	direct, relay := interactiveV3Addresses(*state, target)
	if len(direct) == 0 && len(n.interactiveV7PredictedDirectCandidates(sessionID, target)) == 0 {
		return errors.New("no fresh signed candidate is available for direct retries")
	}
	directLimit := interactiveV4DirectDialLimit(len(relay) > 0)
	deadline := n.interactiveV4CheckDeadline(sessionID)
	var attempt int
	for ctx.Err() == nil && !n.Connected(target) {
		if !n.v4LocalGenerationCurrent(sessionID) {
			return errors.New("local network generation changed during v4 checks")
		}
		state = n.interactiveV4RemoteState(sessionID, remoteInvite)
		if state == nil {
			return errors.New("v4 candidate state expired during direct retries")
		}
		direct, relay := interactiveV3Addresses(*state, target)
		predictedOnly := len(direct) == 0
		if predictedOnly && len(n.interactiveV7PredictedDirectCandidates(sessionID, target)) == 0 {
			if lastErr == nil {
				lastErr = errors.New("signed direct candidates expired in the local monotonic retention window")
			}
			return lastErr
		}
		attempt = n.interactiveV4DialAttempts(sessionID)
		if attempt >= directLimit {
			if lastErr == nil {
				lastErr = errors.New("v4 direct connectivity attempt budget exhausted")
			}
			return lastErr
		}
		var attemptErr error
		if predictedOnly {
			attemptErr = n.dialInteractiveV7PredictedDirectState(ctx, sessionID, target, remoteInvite)
		} else {
			attemptErr = n.dialInteractiveV4State(ctx, sessionID, target, remoteInvite, false)
		}
		if n.Connected(target) {
			return nil
		}
		if attemptErr != nil {
			lastErr = attemptErr
		} else {
			lastErr = errors.New("libp2p v4 dial did not establish an authenticated connection")
		}
		if errors.Is(attemptErr, libp2pswarm.ErrDialBackoff) {
			return attemptErr
		}
		attempt = n.interactiveV4DialAttempts(sessionID)
		attemptsRemaining := directLimit - attempt
		if attemptsRemaining <= 0 || ctx.Err() != nil {
			return lastErr
		}
		requestedDelay := time.Second + time.Duration(attempt)*time.Second + time.Duration(attempt%3)*150*time.Millisecond
		directRemaining := deadline - n.monotonicElapsed()
		if len(relay) > 0 {
			directRemaining -= interactiveDialTimeout
		}
		delay := boundedInteractiveRetryDelay(requestedDelay, directRemaining, attemptsRemaining, interactiveDialTimeout)
		if delay <= 0 {
			return lastErr
		}
		if _, err := n.waitInteractiveForPeerOrDelay(ctx, target, delay); err != nil {
			return err
		}
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return lastErr
}

func interactiveV4DirectDialLimit(hasRelay bool) int {
	// The shared v4 attempt budget includes the target session proof stream.
	limit := interactiveDialRounds - 1
	if hasRelay {
		limit--
	}
	return max(0, limit)
}

func (n *Node) interactiveV4CheckDeadline(sessionID string) time.Duration {
	n.interactiveMu.Lock()
	defer n.interactiveMu.Unlock()
	if entry := n.interactiveSessions[sessionID]; entry != nil && entry.v4 != nil && entry.v4.checkDeadlineSet {
		return entry.v4.checkDeadlineElapsed
	}
	return 0
}

func (n *Node) interactiveV4DialAttempts(sessionID string) int {
	n.interactiveMu.Lock()
	defer n.interactiveMu.Unlock()
	if entry := n.interactiveSessions[sessionID]; entry != nil && entry.v4 != nil {
		return entry.v4.dialAttempts
	}
	return interactiveDialRounds
}

func (n *Node) handleInteractiveV4Proof(stream network.Stream) {
	defer stream.Close()
	n.interactiveMu.Lock()
	handlerSem := n.interactiveV3RuntimeLocked().handlerSem
	n.interactiveMu.Unlock()
	select {
	case handlerSem <- struct{}{}:
		defer func() { <-handlerSem }()
	default:
		_ = stream.Reset()
		return
	}
	_ = stream.SetDeadline(time.Now().Add(invite.InteractiveSessionV4ProofLimit))
	frame, err := readV3Frame(stream, invite.InteractiveSessionV4ProofFrame)
	if err != nil {
		_ = stream.Reset()
		return
	}
	request, err := invite.ParseInteractiveSessionProofRequestV4(frame)
	if err != nil {
		_ = stream.Reset()
		return
	}
	response, err := n.acceptInteractiveV4Proof(request, frame, stream.Conn().RemotePeer())
	if err != nil {
		n.emit(Event{Kind: "interactive-v4-proof-rejected", PeerID: stream.Conn().RemotePeer(), Connections: n.ConnectionCount(), Err: err})
		_ = stream.Reset()
		return
	}
	encoded, err := invite.MarshalInteractiveSessionProofResponseV4(response)
	if err != nil {
		n.completeInteractiveV4ProofResponseWrite(request.SessionID, request.Nonce, frame, err)
		_ = stream.Reset()
		return
	}
	if err := writeV3Frame(stream, encoded, invite.InteractiveSessionV4ProofFrame); err != nil {
		n.completeInteractiveV4ProofResponseWrite(request.SessionID, request.Nonce, frame, err)
		_ = stream.Reset()
		return
	}
	n.completeInteractiveV4ProofResponseWrite(request.SessionID, request.Nonce, frame, nil)
}

func (n *Node) acceptInteractiveV4Proof(request invite.InteractiveSessionProofRequestV4, raw []byte, remote peer.ID) (invite.InteractiveSessionProofResponseV4, error) {
	if n.ctx.Err() != nil {
		return invite.InteractiveSessionProofResponseV4{}, errors.New("node is shutting down")
	}
	digest := sha256.Sum256(raw)
	requestDigest := hex.EncodeToString(digest[:])
	n.interactiveMu.Lock()
	defer n.interactiveMu.Unlock()
	entry := n.interactiveSessions[request.SessionID]
	if entry == nil || entry.v4 == nil || entry.v4.invite == nil || entry.v4.accept == nil || !entry.v4.responderConfirmed || entry.view.Direction != "responder" || interactiveV4SessionTerminal(entry.view.State) || n.sessionExpiredLocked(entry, n.wallNow()) {
		return invite.InteractiveSessionProofResponseV4{}, errors.New("no active accepted v4 session state for proof")
	}
	if entry.view.PeerID != remote.String() || entry.v4.invite.Initiator != remote.String() || entry.v4.accept.Responder != n.host.ID().String() {
		return invite.InteractiveSessionProofResponseV4{}, errors.New("v4 proof stream identity does not match the accepted session")
	}
	if cached, ok := entry.v4.proofRequests[request.Nonce]; ok {
		if cached.requestDigest != requestDigest {
			return invite.InteractiveSessionProofResponseV4{}, errors.New("v4 proof nonce was replayed with different signed bytes")
		}
		runtime := n.interactiveV3RuntimeLocked()
		elapsed := n.monotonicElapsed()
		if err := n.consumeInteractiveV4ProofRateLocked(runtime, remote, elapsed); err != nil {
			return invite.InteractiveSessionProofResponseV4{}, err
		}
		entry.v4.proofResponseWritesPending++
		if !entry.v4.proofResponseSent {
			entry.v4.proofState = "response prepared for write"
			entry.view.ProofState = entry.v4.proofState
		}
		return cached.response, nil
	}
	if len(entry.v4.proofRequests) >= interactiveV4ProofsPerSession {
		return invite.InteractiveSessionProofResponseV4{}, errors.New("per-session v4 proof request limit reached")
	}
	runtime := n.interactiveV3RuntimeLocked()
	elapsed := n.monotonicElapsed()
	if err := n.checkInteractiveV4ProofRateLocked(runtime, remote, elapsed); err != nil {
		return invite.InteractiveSessionProofResponseV4{}, err
	}
	if err := invite.VerifyInteractiveSessionProofRequestV4(request, *entry.v4.invite, *entry.v4.accept, remote); err != nil {
		return invite.InteractiveSessionProofResponseV4{}, err
	}
	response, err := invite.NewInteractiveSessionProofResponseV4(n.host.Peerstore().PrivKey(n.host.ID()), request, *entry.v4.invite, *entry.v4.accept)
	if err != nil {
		return invite.InteractiveSessionProofResponseV4{}, err
	}
	// The peer-wide limiter permits a bounded burst matching the existing
	// per-peer active-session limit, then refills at the prior one-proof-per-
	// second rate. This preserves anti-abuse pressure without rejecting the
	// immediate warm Fast Path for a second separately consented session.
	if err := n.consumeInteractiveV4ProofRateLocked(runtime, remote, elapsed); err != nil {
		return invite.InteractiveSessionProofResponseV4{}, err
	}
	entry.v4.proofRequests[request.Nonce] = interactiveV4ProofReplay{requestDigest: requestDigest, response: response}
	entry.v4.proofResponseWritesPending++
	entry.v4.proofState = "request verified · response prepared for write"
	entry.view.ProofState = entry.v4.proofState
	entry.view.Transport = interactiveConnectedTransport(n, remote.String())
	entry.view.UpdatedAt = n.wallNow()
	return response, nil
}

// consumeInteractiveV4ProofRateLocked applies a bounded per-peer token bucket.
// The caller holds interactiveMu. Four burst tokens match the existing
// per-peer session admission limit; subsequent valid proof responses refill at
// one token per existing peer interval. Cached identical retries are bounded
// by the same bucket, while v3 retains its original limiter unchanged.
func (n *Node) consumeInteractiveV4ProofRateLocked(runtime *interactiveV3Runtime, remote peer.ID, elapsed time.Duration) error {
	return n.interactiveV4ProofRateLocked(runtime, remote, elapsed, true)
}

func (n *Node) checkInteractiveV4ProofRateLocked(runtime *interactiveV3Runtime, remote peer.ID, elapsed time.Duration) error {
	return n.interactiveV4ProofRateLocked(runtime, remote, elapsed, false)
}

func (n *Node) interactiveV4ProofRateLocked(runtime *interactiveV3Runtime, remote peer.ID, elapsed time.Duration, consume bool) error {
	if runtime == nil || remote == "" {
		return errors.New("proof rate limiter is unavailable")
	}
	if runtime.proofV4Rate == nil {
		runtime.proofV4Rate = make(map[peer.ID]interactiveV4ProofRate)
	}
	for id, state := range runtime.proofV4Rate {
		if elapsed-state.lastSeen > time.Minute {
			delete(runtime.proofV4Rate, id)
		}
	}
	state, exists := runtime.proofV4Rate[remote]
	if !exists {
		if len(runtime.proofV4Rate) >= interactiveV3ProofPeers {
			return errors.New("global proof request peer limit reached")
		}
		state = interactiveV4ProofRate{tokens: interactiveV4ProofPeerBurst, lastRefill: elapsed}
	} else if elapsed > state.lastRefill {
		refills := uint64((elapsed - state.lastRefill) / interactiveV3ProofPeerInterval)
		if refills > 0 {
			available := uint64(state.tokens) + refills
			if available > uint64(interactiveV4ProofPeerBurst) {
				available = uint64(interactiveV4ProofPeerBurst)
			}
			state.tokens = uint8(available)
			state.lastRefill += time.Duration(refills) * interactiveV3ProofPeerInterval
		}
	}
	if state.tokens == 0 {
		return errors.New("proof request rate limit reached")
	}
	if consume {
		state.tokens--
		state.lastSeen = elapsed
	}
	if exists || consume {
		runtime.proofV4Rate[remote] = state
	}
	return nil
}

func (n *Node) completeInteractiveV4ProofResponseWrite(sessionID, nonce string, raw []byte, writeErr error) {
	digest := sha256.Sum256(raw)
	requestDigest := hex.EncodeToString(digest[:])
	n.interactiveMu.Lock()
	entry := n.interactiveSessions[sessionID]
	if entry == nil || entry.v4 == nil || entry.v4.proofResponseWritesPending <= 0 {
		n.interactiveMu.Unlock()
		return
	}
	replay, ok := entry.v4.proofRequests[nonce]
	if !ok || replay.requestDigest != requestDigest {
		n.interactiveMu.Unlock()
		return
	}
	entry.v4.proofResponseWritesPending--
	if writeErr == nil {
		entry.v4.proofResponseSent = true
		entry.v4.proofState = "response sent · peer receipt unknown"
		entry.view.ProofState = entry.v4.proofState
		if !interactiveV4SessionTerminal(entry.view.State) {
			entry.view.State = "proof response sent · peer receipt unknown"
		}
		entry.view.Transport = interactiveConnectedTransport(n, entry.view.PeerID)
		if entry.v5 != nil && entry.v5.inviteV6Protocol == invite.InteractiveSessionV7ProtocolID {
			entry.v5.v7Phase = "proof-response-sent"
			entry.v5.v7RelayRefreshPending = false
			entry.view.RelayCandidateRefreshStatus = ""
		}
	} else if !entry.v4.proofResponseSent && entry.v4.proofResponseWritesPending == 0 {
		entry.v4.proofState = "response write failed"
		entry.view.ProofState = entry.v4.proofState
	}
	entry.view.UpdatedAt = n.wallNow()
	view := n.sessionViewLocked(entry, n.wallNow())
	n.interactiveMu.Unlock()
	if writeErr == nil {
		n.emitInteractive("interactive-v4-proof-response-written", view, nil)
	} else {
		n.emitInteractive("interactive-v4-proof-response-write-failed", view, writeErr)
	}
}

func (n *Node) setInteractiveV4ProofState(sessionID, state string) {
	n.interactiveMu.Lock()
	if entry := n.interactiveSessions[sessionID]; entry != nil && entry.v4 != nil {
		entry.v4.proofState = state
		entry.view.ProofState = state
		entry.view.UpdatedAt = n.wallNow()
	}
	n.interactiveMu.Unlock()
}

func (n *Node) validateV4Grant(_ context.Context, coordinator peer.ID, grant coordination.GrantV2) error {
	if n == nil || n.coordinationV2 == nil || coordinator == "" {
		return errors.New("no active v4 session can receive a coordinator grant")
	}
	n.interactiveMu.Lock()
	entry := n.interactiveSessions[grant.SessionID]
	if entry == nil || entry.v4 == nil || entry.v4.invite == nil || entry.v4.accept == nil || entry.view.Direction != "responder" || entry.v4.accept.Responder != n.host.ID().String() || entry.v4.invite.Initiator != grant.Inviter || entry.v4.accept.Responder != grant.Responder || interactiveV4SessionTerminal(entry.view.State) || n.sessionExpiredLocked(entry, n.wallNow()) {
		n.interactiveMu.Unlock()
		return errors.New("coordinator grant has no matching live accepted v4 session")
	}
	original, answer := *entry.v4.invite, *entry.v4.accept
	n.interactiveMu.Unlock()
	if grant.Coordinator != coordinator.String() {
		return errors.New("v4 coordinator grant sender does not match the authenticated peer")
	}
	if !v4HasCoordinator(original, coordinator) {
		return errors.New("v4 coordinator grant is not named in the accepted Invite")
	}
	return coordination.VerifyGrantForSessionV2(grant, original, answer)
}

func (n *Node) receiveV4Grant(ctx context.Context, coordinator peer.ID, grant coordination.GrantV2) error {
	if err := n.validateV4Grant(ctx, coordinator, grant); err != nil {
		return err
	}
	n.interactiveMu.Lock()
	entry := n.interactiveSessions[grant.SessionID]
	if entry == nil || entry.v4 == nil || interactiveV4SessionTerminal(entry.view.State) || n.sessionExpiredLocked(entry, n.wallNow()) {
		n.interactiveMu.Unlock()
		return errors.New("v4 session ended before coordinator grant delivery")
	}
	wake := entry.v4.grantWake
	running := entry.v4.checksRunning
	n.interactiveMu.Unlock()
	select {
	case wake <- struct{}{}:
	default:
	}
	n.emitInteractive("interactive-v4-coordinator-grant-received", n.interactiveSession(grant.SessionID), nil)
	if !running {
		return n.startInteractiveV4Checks(grant.SessionID)
	}
	return nil
}

func v4HasCoordinator(value invite.InteractiveInviteV4, id peer.ID) bool {
	for _, entry := range value.Coordinators {
		if entry.Coordinator == id.String() {
			return true
		}
	}
	return false
}

func (n *Node) v4LocalGenerationCurrent(sessionID string) bool {
	n.interactiveMu.Lock()
	defer n.interactiveMu.Unlock()
	entry := n.interactiveSessions[sessionID]
	if entry == nil || entry.v4 == nil {
		return false
	}
	var state invite.InteractiveCandidateStateV3
	if entry.view.Direction == "initiator" && entry.v4.invite != nil {
		state = n.interactiveV4StateLocked(entry, entry.v4.invite.Initiator)
	} else if entry.v4.accept != nil {
		state = n.interactiveV4StateLocked(entry, entry.v4.accept.Responder)
	}
	return state.NetworkGeneration == 0 || state.NetworkGeneration == n.currentNetworkGeneration(n.wallNow())
}

func (n *Node) interactiveV4RemoteState(sessionID string, remoteInvite bool) *invite.InteractiveCandidateStateV3 {
	n.interactiveMu.Lock()
	defer n.interactiveMu.Unlock()
	entry := n.interactiveSessions[sessionID]
	if entry == nil || entry.v4 == nil || entry.v4.invite == nil || entry.v4.accept == nil {
		return nil
	}
	state := n.interactiveV4StateLocked(entry, entry.v4.accept.Responder)
	if remoteInvite {
		state = n.interactiveV4StateLocked(entry, entry.v4.invite.Initiator)
	}
	filtered := state
	filtered.Candidates = make([]invite.InteractiveCandidateV3, 0, len(state.Candidates))
	elapsed := n.monotonicElapsed()
	for _, candidate := range state.Candidates {
		if entry.candidateExpiryElapsed[interactiveV4CandidateDeadlineKey(state.PeerID, candidate.ObservationID)] > elapsed {
			filtered.Candidates = append(filtered.Candidates, candidate)
		}
	}
	return &filtered
}

func (n *Node) interactiveV4Invite(sessionID string) *invite.InteractiveInviteV4 {
	n.interactiveMu.Lock()
	defer n.interactiveMu.Unlock()
	if entry := n.interactiveSessions[sessionID]; entry != nil && entry.v4 != nil && entry.v4.invite != nil {
		copyValue := *entry.v4.invite
		return &copyValue
	}
	return nil
}

func (n *Node) interactiveV4Accept(sessionID string) *invite.InteractiveAcceptV4 {
	n.interactiveMu.Lock()
	defer n.interactiveMu.Unlock()
	if entry := n.interactiveSessions[sessionID]; entry != nil && entry.v4 != nil && entry.v4.accept != nil {
		copyValue := *entry.v4.accept
		return &copyValue
	}
	return nil
}

func (n *Node) interactiveV4CoordinatorEntries(sessionID string) []invite.InteractiveCoordinatorEntryV4 {
	if n == nil {
		return nil
	}
	n.interactiveMu.Lock()
	defer n.interactiveMu.Unlock()
	entry := n.interactiveSessions[sessionID]
	if entry == nil || entry.v4 == nil || entry.v4.invite == nil {
		return nil
	}
	isV7 := entry.v5 != nil && entry.v5.inviteV6Protocol == invite.InteractiveSessionV7ProtocolID
	elapsed := n.monotonicElapsed()
	result := make([]invite.InteractiveCoordinatorEntryV4, 0, len(entry.v4.invite.Coordinators))
	for _, original := range entry.v4.invite.Coordinators {
		if entry.v4.coordinatorDeadlines[original.Coordinator] <= elapsed {
			continue
		}
		copyEntry := original
		copyEntry.Candidates = append([]invite.InteractiveCandidateV3(nil), original.Candidates...)
		freshCandidates := 0
		requiresFreshness := isV7 || original.FreshnessV7 != nil
		for index := range copyEntry.Candidates {
			if !requiresFreshness {
				freshCandidates++
				continue
			}
			key := interactiveV4CandidateDeadlineKey(original.Coordinator, copyEntry.Candidates[index].ObservationID)
			remaining := entry.candidateExpiryElapsed[key] - elapsed
			if remaining <= 0 {
				copyEntry.Candidates[index].FreshnessTTLMillis = 0
				continue
			}
			millis := uint64(remaining / time.Millisecond)
			if millis == 0 {
				copyEntry.Candidates[index].FreshnessTTLMillis = 0
				continue
			}
			if millis > uint64(copyEntry.Candidates[index].FreshnessTTLMillis) {
				millis = uint64(copyEntry.Candidates[index].FreshnessTTLMillis)
			}
			copyEntry.Candidates[index].FreshnessTTLMillis = uint32(millis)
			freshCandidates++
		}
		if requiresFreshness && (original.FreshnessV7 == nil || freshCandidates == 0) {
			continue
		}
		result = append(result, copyEntry)
	}
	return result
}

// interactiveV7CoordinatorCandidateRemaining returns the longest still-fresh
// signed coordinator candidate that the current session plan may use. The
// result is anchored to local monotonic deadlines installed from the signed
// v7 snapshot; it never renews observations from wall-clock time.
func (n *Node) interactiveV7CoordinatorCandidateRemaining(sessionID string) time.Duration {
	if n == nil {
		return 0
	}
	n.interactiveMu.Lock()
	defer n.interactiveMu.Unlock()
	entry := n.interactiveSessions[sessionID]
	if entry == nil || entry.v4 == nil || entry.v4.invite == nil || entry.v5 == nil ||
		entry.v5.inviteV6Protocol != invite.InteractiveSessionV7ProtocolID ||
		!connectivityPlanHas(entry.v4.connectivityPlan, strategyInteractiveCoordination) {
		return 0
	}
	elapsed := n.monotonicElapsed()
	var best time.Duration
	for _, coordinator := range entry.v4.invite.Coordinators {
		if coordinator.FreshnessV7 == nil {
			continue
		}
		coordinatorRemaining := entry.v4.coordinatorDeadlines[coordinator.Coordinator] - elapsed
		if coordinatorRemaining <= 0 {
			continue
		}
		for _, candidate := range coordinator.Candidates {
			if candidate.FreshnessTTLMillis == 0 {
				continue
			}
			remaining := entry.candidateExpiryElapsed[interactiveV4CandidateDeadlineKey(coordinator.Coordinator, candidate.ObservationID)] - elapsed
			if remaining > coordinatorRemaining {
				remaining = coordinatorRemaining
			}
			candidateTTL := time.Duration(candidate.FreshnessTTLMillis) * time.Millisecond
			if remaining > candidateTTL {
				remaining = candidateTTL
			}
			if remaining > best {
				best = remaining
			}
		}
	}
	return best
}

func (n *Node) interactiveV4CoordinatorCandidates(sessionID string, entry invite.InteractiveCoordinatorEntryV4) []invite.InteractiveCandidateV3 {
	candidates := append([]invite.InteractiveCandidateV3(nil), entry.Candidates...)
	n.interactiveMu.Lock()
	session := n.interactiveSessions[sessionID]
	isV7 := session != nil && session.v5 != nil && session.v5.inviteV6Protocol == invite.InteractiveSessionV7ProtocolID
	elapsed := n.monotonicElapsed()
	if isV7 {
		filtered := candidates[:0]
		for _, candidate := range candidates {
			if session.candidateExpiryElapsed[interactiveV4CandidateDeadlineKey(entry.Coordinator, candidate.ObservationID)] > elapsed && candidate.FreshnessTTLMillis > 0 {
				filtered = append(filtered, candidate)
			}
		}
		candidates = filtered
	}
	n.interactiveMu.Unlock()
	return candidates
}

func (n *Node) interactiveV7CoordinatorSnapshot(sessionID string) []invite.InteractiveCoordinatorEntryV4 {
	return n.interactiveV4CoordinatorEntries(sessionID)
}

func (n *Node) v4CoordinatorCurrent(sessionID, coordinator string) bool {
	n.interactiveMu.Lock()
	defer n.interactiveMu.Unlock()
	entry := n.interactiveSessions[sessionID]
	return entry != nil && entry.v4 != nil && entry.v4.coordinatorDeadlines[coordinator] > n.monotonicElapsed()
}

func (n *Node) interactiveV4CoordinatorAttempts(sessionID string) int {
	n.interactiveMu.Lock()
	defer n.interactiveMu.Unlock()
	if entry := n.interactiveSessions[sessionID]; entry != nil && entry.v4 != nil {
		return entry.v4.coordinatorAttempts
	}
	return interactiveV4MaxCoordinatorAttempts
}

func (n *Node) incrementInteractiveV4CoordinatorAttempt(sessionID string) {
	n.interactiveMu.Lock()
	if entry := n.interactiveSessions[sessionID]; entry != nil && entry.v4 != nil && entry.v4.coordinatorAttempts < interactiveV4MaxCoordinatorAttempts {
		entry.v4.coordinatorAttempts++
	}
	n.interactiveMu.Unlock()
}

func (n *Node) incrementInteractiveV4DialAttempt(sessionID string) (int, error) {
	n.interactiveMu.Lock()
	defer n.interactiveMu.Unlock()
	entry := n.interactiveSessions[sessionID]
	if entry == nil || entry.v4 == nil || n.sessionExpiredLocked(entry, n.wallNow()) || !entry.v4.checkDeadlineSet || n.monotonicElapsed() >= entry.v4.checkDeadlineElapsed {
		return 0, errors.New("v4 session check deadline has expired")
	}
	// Keep one of the six shared session attempts available for signed target
	// proof after a transport authenticates.
	if entry.v4.dialAttempts >= interactiveDialRounds-1 {
		return 0, errors.New("v4 session-wide connectivity attempt budget exhausted")
	}
	entry.v4.dialAttempts++
	entry.view.Attempts = entry.v4.dialAttempts
	entry.view.UpdatedAt = n.wallNow()
	return entry.v4.dialAttempts, nil
}

func (n *Node) interactiveV4GrantWake(sessionID string) <-chan struct{} {
	n.interactiveMu.Lock()
	defer n.interactiveMu.Unlock()
	if entry := n.interactiveSessions[sessionID]; entry != nil && entry.v4 != nil && entry.v4.grantWake != nil {
		return entry.v4.grantWake
	}
	return nil
}

func (n *Node) finishInteractiveV4(sessionID, state string, cause error) {
	n.interactiveMu.Lock()
	entry := n.interactiveSessions[sessionID]
	if entry == nil || entry.v4 == nil || interactiveV4SessionTerminal(entry.view.State) || entry.view.State == "waiting for fresh candidates" {
		n.interactiveMu.Unlock()
		return
	}
	if entry.v5 != nil && entry.v5.v7PlannerPauseRequested && errors.Is(cause, context.Canceled) {
		n.interactiveMu.Unlock()
		return
	}
	entry.view.State = state
	if state == "proof failed" {
		entry.v4.proofState = "failed"
		entry.view.ProofState = entry.v4.proofState
	}
	entry.view.UpdatedAt = n.wallNow()
	if cause != nil {
		entry.view.LastError = cause.Error()
	}
	if entry.cancel != nil {
		entry.cancel()
		entry.cancel = nil
	}
	view := entry.view
	n.interactiveMu.Unlock()
	if cause != nil {
		n.emitInteractive("interactive-v4-connectivity-ended", view, cause)
	} else {
		n.emitInteractive("interactive-v4-state-changed", view, nil)
	}
}

func (n *Node) finishInteractiveV4Wait(sessionID string, initiator bool, ctx context.Context) {
	if ctx == nil || ctx.Err() == nil {
		return
	}
	n.interactiveMu.Lock()
	entry := n.interactiveSessions[sessionID]
	pausedForV7Refresh := entry != nil && entry.v5 != nil && entry.v5.v7PlannerPauseRequested && errors.Is(ctx.Err(), context.Canceled)
	n.interactiveMu.Unlock()
	if pausedForV7Refresh {
		return
	}
	view := n.interactiveSession(sessionID)
	if view.State == "proof response sent · peer receipt unknown" {
		return
	}
	state := "unreachable"
	if !initiator {
		state = "waiting for v4 initiator"
	}
	n.finishInteractiveV4(sessionID, state, ctx.Err())
}

func interactiveV4SessionTerminal(state string) bool {
	return interactiveTerminal(state) || state == "session authenticated"
}

// Keep the imported scheduler error referenced in this file's diagnostics;
// v4 stops retrying once libp2p reports its native per-peer dial backoff.
var _ = libp2pswarm.ErrDialBackoff
