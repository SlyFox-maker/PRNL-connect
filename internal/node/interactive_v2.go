package node

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peer"
	libp2pswarm "github.com/libp2p/go-libp2p/p2p/net/swarm"
	"github.com/pornaul/pornaul/internal/invite"
)

// InteractiveCandidateSnapshot returns the current signed candidate claims
// associated with the bounded local session table, including stale claims so
// diagnostics can distinguish expired hints from missing observations.
func (n *Node) InteractiveCandidateSnapshot(now time.Time) []InteractiveCandidateDiagnostic {
	if n == nil {
		return nil
	}
	if now.IsZero() {
		now = time.Now()
	}
	n.interactiveMu.Lock()
	defer n.interactiveMu.Unlock()
	result := make([]InteractiveCandidateDiagnostic, 0, len(n.interactiveSessions)*4)
	for id, entry := range n.interactiveSessions {
		if !entry.view.ExpiresAt.IsZero() && n.sessionExpiredLocked(entry, now) {
			continue
		}
		if entry.v5 != nil && entry.v5.inviteV6Protocol == invite.InteractiveSessionV7ProtocolID && entry.v4 != nil {
			elapsed := n.monotonicElapsed()
			for owner, state := range entry.v4.candidateOverrides {
				side := "remote"
				if owner == n.host.ID().String() {
					side = "local"
				}
				sequence := entry.v5.v7RemoteRevision
				if side == "local" {
					sequence = entry.v5.v7LocalRevision
				}
				for _, candidate := range state.Candidates {
					deadline := entry.candidateExpiryElapsed[interactiveV4CandidateDeadlineKey(owner, candidate.ObservationID)]
					freshness, freshnessSource := "unknown", "unknown"
					expiresAt := time.Time{}
					if deadline > 0 {
						freshnessSource = "local-monotonic-deadline"
						remaining := deadline - elapsed
						if remaining > 0 {
							freshness = "fresh"
							expiresAt = now.Add(remaining)
						} else {
							freshness = "expired"
						}
					}
					result = append(result, InteractiveCandidateDiagnostic{SessionID: id, Direction: entry.view.Direction,
						Side: side, PeerID: owner, Address: candidate.Multiaddr, Transport: candidate.Transport,
						Family: candidate.Family, Source: candidate.Source, Claim: candidate.Claim,
						ExpiresAt: expiresAt, Sequence: sequence, NetworkGeneration: candidate.NetworkGeneration,
						SocketGeneration: candidate.SocketGeneration, Freshness: freshness, FreshnessSource: freshnessSource})
				}
			}
			continue
		}
		var local, remote *invite.InteractiveCandidateState
		var localSequence, remoteSequence uint64
		if entry.inviteV2 != nil {
			local, remote = entry.localV2State, entry.remoteV2State
			localSequence, remoteSequence = entry.localV2Sequence, entry.remoteV2Sequence
			if local == nil {
				if entry.view.Direction == "initiator" {
					local = &entry.inviteV2.State
				} else if entry.acceptV2 != nil {
					local = &entry.acceptV2.State
				}
			}
			if remote == nil {
				if entry.view.Direction == "initiator" && entry.acceptV2 != nil {
					remote = &entry.acceptV2.State
				} else if entry.view.Direction == "responder" {
					remote = &entry.inviteV2.State
				}
			}
		} else {
			if entry.view.Direction == "initiator" {
				local = &entry.invite.State
				if entry.accept != nil {
					remote = &entry.accept.State
				}
			} else {
				remote = &entry.invite.State
				if entry.accept != nil {
					local = &entry.accept.State
				}
			}
		}
		appendState := func(side string, sequence uint64, state *invite.InteractiveCandidateState) {
			if state == nil {
				return
			}
			for _, candidate := range state.Candidates {
				freshness, freshnessSource := "unknown", "unknown"
				deadlineKey := interactiveCandidateDeadlineKey(state.PeerID, candidate)
				if deadline, ok := entry.candidateExpiryElapsed[deadlineKey]; ok {
					freshnessSource = "local-monotonic-deadline"
					if n.monotonicElapsed() < deadline {
						freshness = "fresh"
					} else {
						freshness = "expired"
					}
				} else if candidate.ExpiresAt > 0 {
					freshnessSource = "signed-wall-expiry"
					if now.Before(time.UnixMilli(candidate.ExpiresAt)) {
						freshness = "fresh"
					} else {
						freshness = "expired"
					}
				}
				result = append(result, InteractiveCandidateDiagnostic{SessionID: id, Direction: entry.view.Direction,
					Side: side, PeerID: state.PeerID, Address: candidate.Multiaddr, Transport: candidate.Transport,
					Family: candidate.Family, Source: candidate.Source, Claim: candidate.Claim,
					ObservedAt: time.UnixMilli(candidate.ObservedAt), ExpiresAt: time.UnixMilli(candidate.ExpiresAt),
					Sequence: sequence, NetworkGeneration: candidate.NetworkEpoch, SocketGeneration: candidate.SocketGeneration,
					Freshness: freshness, FreshnessSource: freshnessSource})
			}
		}
		appendState("local", localSequence, local)
		appendState("remote", remoteSequence, remote)
	}
	sort.Slice(result, func(i, j int) bool {
		if result[i].SessionID != result[j].SessionID {
			return result[i].SessionID < result[j].SessionID
		}
		if result[i].Side != result[j].Side {
			return result[i].Side < result[j].Side
		}
		return result[i].Address < result[j].Address
	})
	return result
}

// CreateInteractiveInviteV2 creates a long-lived signed session. Candidate
// timestamps are retained exactly as collected; this method never refreshes an
// old observation by changing its timestamp.
func (n *Node) CreateInteractiveInviteV2(ctx context.Context) (string, invite.InteractiveSession, error) {
	if n == nil || n.ctx.Err() != nil || n.control == nil {
		return "", invite.InteractiveSession{}, errors.New("node is not running")
	}
	if ctx == nil {
		ctx = n.ctx
	}
	now := time.Now()
	advanced, err := n.CreateAdvancedInviteContext(ctx)
	var value invite.InteractiveInviteV2
	if err == nil {
		value, err = invite.NewInteractiveInviteV2(n.host.Peerstore().PrivKey(n.host.ID()), advanced, n.control.LocalState().Revision, time.Now())
	} else if n.relayDiagnostic && ctx.Err() == nil && !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded) {
		legacy, legacyErr := n.newDiagnosticInteractiveInvite(now)
		if legacyErr != nil {
			return "", invite.InteractiveSession{}, err
		}
		value, err = invite.SignInteractiveInviteV2(n.host.Peerstore().PrivKey(n.host.ID()), legacy.SessionID, legacy.State,
			now, now.Add(invite.InteractiveSessionV2MaxLifetime), true)
	}
	if err != nil {
		return "", invite.InteractiveSession{}, err
	}
	uri, err := invite.FormatInteractiveInviteV2URI(value)
	if err != nil {
		return "", invite.InteractiveSession{}, err
	}
	view := invite.InteractiveSession{ID: value.SessionID, ProtocolVersion: invite.InteractiveSessionV2Schema,
		PeerID: value.State.PeerID, Direction: "initiator", State: "awaiting accept",
		CandidateCount: len(value.State.Candidates), IssuedAt: time.UnixMilli(value.IssuedAt),
		InteractionDeadline: time.UnixMilli(value.IssuedAt).Add(invite.InteractiveInteractionTimeout),
		ExpiresAt:           time.UnixMilli(value.ExpiresAt), CandidateFreshUntil: latestCandidateFreshUntil(value.State), UpdatedAt: now}
	entry := &interactiveSessionEntry{view: view, inviteV2: &value, localV2State: cloneInteractiveState(&value.State)}
	if err := n.storeInteractiveEntry(value.SessionID, entry, now); err != nil {
		return "", invite.InteractiveSession{}, err
	}
	n.emitInteractive("interactive-v2-invite-created", view, nil)
	return uri, view, nil
}

// AcceptInteractiveInviteV2 requires explicit responder approval and returns a
// signed response. If the received candidate set is already stale, the session
// remains open and waits for an in-session signed candidate update.
func (n *Node) AcceptInteractiveInviteV2(ctx context.Context, raw string) (string, invite.InteractiveSession, error) {
	if n == nil || n.ctx.Err() != nil {
		return "", invite.InteractiveSession{}, errors.New("node is not running")
	}
	if ctx == nil {
		ctx = n.ctx
	}
	value, err := invite.ParseInteractiveInviteV2URI(raw, time.Now())
	if err != nil {
		return "", invite.InteractiveSession{}, n.invitationTimeError(err)
	}
	if value.State.PeerID == n.host.ID().String() {
		return "", invite.InteractiveSession{}, errors.New("cannot accept an Invite created by this node")
	}
	if value.State.Diagnostic && !n.relayDiagnostic {
		return "", invite.InteractiveSession{}, errors.New("loopback diagnostic candidates require -relay-diagnostic")
	}
	now := time.Now()
	n.interactiveMu.Lock()
	n.pruneInteractiveLocked(now)
	if current := n.interactiveSessions[value.SessionID]; current != nil {
		if current.inviteV2 == nil || !sameInteractiveInviteV2(*current.inviteV2, value) {
			n.interactiveMu.Unlock()
			return "", invite.InteractiveSession{}, fmt.Errorf("%w: session ID was already used by a different Invite", invite.ErrReplayDetected)
		}
		if current.acceptV2 != nil {
			uri, view := current.acceptURI, current.view
			n.interactiveMu.Unlock()
			return uri, view, nil
		}
		n.interactiveMu.Unlock()
		return "", invite.InteractiveSession{}, errors.New("duplicate Invite import is already being processed")
	}
	if err := n.checkInteractiveCapacityLocked(value.State.PeerID, now); err != nil {
		n.interactiveMu.Unlock()
		return "", invite.InteractiveSession{}, err
	}
	n.interactiveMu.Unlock()
	localState, err := n.localInteractiveStateContext(ctx, now)
	if err != nil {
		return "", invite.InteractiveSession{}, err
	}
	// Candidate expiry may be shortened to the session envelope, never
	// extended. The original observed/issued timestamps remain untouched.
	for i := range localState.Candidates {
		if localState.Candidates[i].ExpiresAt > value.ExpiresAt {
			localState.Candidates[i].ExpiresAt = value.ExpiresAt
		}
	}
	now = time.Now()
	if err := ctx.Err(); err != nil {
		return "", invite.InteractiveSession{}, err
	}
	answer, err := invite.NewInteractiveAcceptV2(n.host.Peerstore().PrivKey(n.host.ID()), value, localState, now)
	if err != nil {
		return "", invite.InteractiveSession{}, err
	}
	uri, err := invite.FormatInteractiveAcceptV2URI(answer, value)
	if err != nil {
		return "", invite.InteractiveSession{}, err
	}
	view := invite.InteractiveSession{ID: value.SessionID, ProtocolVersion: invite.InteractiveSessionV2Schema,
		PeerID: value.State.PeerID, Direction: "responder", State: "awaiting initiator response",
		CandidateCount: len(value.State.Candidates) + len(answer.State.Candidates), IssuedAt: time.UnixMilli(value.IssuedAt),
		InteractionDeadline: time.UnixMilli(answer.IssuedAt).Add(invite.InteractiveInteractionTimeout),
		ExpiresAt:           time.UnixMilli(answer.ExpiresAt), CandidateFreshUntil: latestCandidateFreshUntil(value.State, answer.State), UpdatedAt: now}
	entry := &interactiveSessionEntry{view: view, inviteV2: &value, acceptV2: &answer, acceptURI: uri,
		localV2State: cloneInteractiveState(&answer.State), remoteV2State: cloneInteractiveState(&value.State)}
	n.interactiveMu.Lock()
	if existing := n.interactiveSessions[value.SessionID]; existing != nil {
		n.interactiveMu.Unlock()
		return n.AcceptInteractiveInviteV2(ctx, raw)
	}
	if err := n.checkInteractiveCapacityLocked(value.State.PeerID, now); err != nil {
		n.interactiveMu.Unlock()
		return "", invite.InteractiveSession{}, err
	}
	n.initializeInteractiveDeadlinesLocked(entry, now)
	n.interactiveSessions[value.SessionID] = entry
	n.interactiveMu.Unlock()
	n.emitInteractive("interactive-v2-invite-accepted", view, nil)
	// The signed Invite explicitly pre-authorized bounded checks, and the
	// responder has now explicitly consented. Start only while both signed
	// candidate sets remain fresh; otherwise wait for a signed update.
	if value.Preauthorized && n.sessionCandidatesHaveMinTTL(value.SessionID, value.State, interactiveCandidateMinTTL) &&
		n.sessionCandidatesHaveMinTTL(value.SessionID, answer.State, interactiveCandidateMinTTL) {
		_ = n.startInteractiveV2Checks(value.SessionID, localState, value.State)
	} else if value.Preauthorized {
		n.setInteractiveWaiting(value.SessionID, "candidate set is stale; awaiting a signed candidate update")
	}
	return uri, n.interactiveSession(value.SessionID), nil
}

// ImportInteractiveAcceptV2 imports the response to a local Invite and starts
// bounded checks. When the original local candidates have expired, it refreshes
// them through the existing candidate collector and returns a signed update URI
// that must be delivered to the responder out of band.
func (n *Node) ImportInteractiveAcceptV2(ctx context.Context, raw string) (string, invite.InteractiveSession, error) {
	if n == nil || n.ctx.Err() != nil {
		return "", invite.InteractiveSession{}, errors.New("node is not running")
	}
	if ctx == nil {
		ctx = n.ctx
	}
	answer, err := invite.DecodeInteractiveAcceptV2URI(raw)
	if err != nil {
		return "", invite.InteractiveSession{}, err
	}
	n.interactiveMu.Lock()
	n.pruneInteractiveLocked(time.Now())
	entry := n.interactiveSessions[answer.SessionID]
	if entry == nil || entry.view.Direction != "initiator" || entry.inviteV2 == nil {
		n.interactiveMu.Unlock()
		return "", invite.InteractiveSession{}, errors.New("no live local v2 Invite matches this Accept")
	}
	original := *entry.inviteV2
	if entry.acceptV2 != nil {
		if !sameInteractiveAcceptV2(*entry.acceptV2, answer, original) {
			n.interactiveMu.Unlock()
			return "", invite.InteractiveSession{}, fmt.Errorf("%w: session ID was already used with a different Accept", invite.ErrReplayDetected)
		}
		if entry.startedV2SequenceSet {
			current := n.sessionViewLocked(entry, time.Now())
			n.interactiveMu.Unlock()
			return "", current, fmt.Errorf("%w: this Interactive v2 Accept already started its one-shot connectivity attempt", invite.ErrReplayDetected)
		}
	} else if err := invite.VerifyInteractiveAcceptV2(answer, original, time.Now()); err != nil {
		n.interactiveMu.Unlock()
		return "", invite.InteractiveSession{}, n.invitationTimeError(err)
	}
	n.interactiveMu.Unlock()
	if answer.Responder == n.host.ID().String() {
		return "", invite.InteractiveSession{}, errors.New("Accept signer is this node; expected a remote responder")
	}
	if answer.State.Diagnostic && !n.relayDiagnostic {
		return "", invite.InteractiveSession{}, errors.New("loopback diagnostic candidates require -relay-diagnostic")
	}
	now := time.Now()
	localState := original.State
	var updateURI string
	if !interactiveCandidatesHaveMinTTL(localState, now, interactiveCandidateMinTTL) ||
		(localState.NetworkEpoch != 0 && localState.NetworkEpoch != n.reachability.snapshot(now).NetworkGeneration) {
		localState, err = n.localInteractiveStateContext(ctx, now)
		if err != nil {
			return "", invite.InteractiveSession{}, fmt.Errorf("refresh stale local candidates for this session: %w", err)
		}
		clipInteractiveCandidates(&localState, time.UnixMilli(original.ExpiresAt))
		if !interactiveCandidatesHaveMinTTL(localState, time.Now(), interactiveCandidateMinTTL) {
			return "", invite.InteractiveSession{}, fmt.Errorf("%w: candidate collector did not provide a fresh endpoint for the 60-second connectivity window", invite.ErrCandidateStale)
		}
	}
	now = time.Now()
	n.interactiveMu.Lock()
	entry = n.interactiveSessions[answer.SessionID]
	if entry == nil {
		n.interactiveMu.Unlock()
		return "", invite.InteractiveSession{}, fmt.Errorf("%w: interactive session expired during candidate collection", invite.ErrSessionExpired)
	}
	entry.acceptV2 = &answer
	entry.remoteV2State = cloneInteractiveState(&answer.State)
	entry.localV2State = cloneInteractiveState(&localState)
	n.anchorInteractiveCandidatesLocked(entry, localState, now)
	n.anchorInteractiveCandidatesLocked(entry, answer.State, now)
	entry.view.PeerID = answer.Responder
	entry.view.CandidateCount = len(localState.Candidates) + len(answer.State.Candidates)
	entry.view.CandidateFreshUntil = latestCandidateFreshUntil(localState, answer.State)
	entry.view.InteractionDeadline = time.UnixMilli(answer.IssuedAt).Add(invite.InteractiveInteractionTimeout)
	entry.view.State = "ready to connect"
	entry.view.UpdatedAt = now
	if !sameCandidateState(original.State, localState) {
		update, updateErr := invite.NewInteractiveCandidateUpdateV2(n.host.Peerstore().PrivKey(n.host.ID()), original, answer,
			entry.localV2Sequence+1, localState, now)
		if updateErr != nil {
			n.interactiveMu.Unlock()
			return "", invite.InteractiveSession{}, updateErr
		}
		updateURI, updateErr = invite.FormatInteractiveCandidateUpdateV2URI(update, original, answer)
		if updateErr != nil {
			n.interactiveMu.Unlock()
			return "", invite.InteractiveSession{}, updateErr
		}
		entry.localV2Sequence = update.Sequence
		entry.view.CandidateSequence = update.Sequence
		entry.view.InteractionDeadline = time.UnixMilli(update.IssuedAt).Add(invite.InteractiveInteractionTimeout)
	}
	view := entry.view
	n.interactiveMu.Unlock()
	if updateURI != "" {
		n.emitInteractive("interactive-v2-candidates-refreshed", view, nil)
	}
	if err := n.startInteractiveV2Checks(answer.SessionID, localState, answer.State); err != nil {
		return updateURI, n.interactiveSession(answer.SessionID), err
	}
	return updateURI, n.interactiveSession(answer.SessionID), nil
}

// RefreshInteractiveSessionV2 returns a newly signed candidate set for the
// current session. It does not alter the original Invite or Accept.
func (n *Node) RefreshInteractiveSessionV2(ctx context.Context, id string) (string, invite.InteractiveSession, error) {
	if n == nil || n.ctx.Err() != nil {
		return "", invite.InteractiveSession{}, errors.New("node is not running")
	}
	if ctx == nil {
		ctx = n.ctx
	}
	n.interactiveMu.Lock()
	entry := n.interactiveSessions[id]
	if entry == nil || entry.inviteV2 == nil || entry.acceptV2 == nil {
		n.interactiveMu.Unlock()
		return "", invite.InteractiveSession{}, errors.New("candidate refresh requires an accepted v2 session")
	}
	original, answer := *entry.inviteV2, *entry.acceptV2
	sequence := entry.localV2Sequence + 1
	n.interactiveMu.Unlock()
	state, err := n.localInteractiveStateContext(ctx, time.Now())
	if err != nil {
		return "", invite.InteractiveSession{}, err
	}
	now := time.Now()
	clipInteractiveCandidates(&state, time.UnixMilli(original.ExpiresAt))
	update, err := invite.NewInteractiveCandidateUpdateV2(n.host.Peerstore().PrivKey(n.host.ID()), original, answer, sequence, state, now)
	if err != nil {
		return "", invite.InteractiveSession{}, err
	}
	uri, err := invite.FormatInteractiveCandidateUpdateV2URI(update, original, answer)
	if err != nil {
		return "", invite.InteractiveSession{}, err
	}
	n.interactiveMu.Lock()
	entry = n.interactiveSessions[id]
	if entry == nil || entry.inviteV2 == nil || entry.acceptV2 == nil || entry.localV2Sequence+1 != sequence {
		n.interactiveMu.Unlock()
		return "", invite.InteractiveSession{}, errors.New("interactive session changed during candidate refresh; retry")
	}
	entry.localV2Sequence = sequence
	entry.localV2State = cloneInteractiveState(&state)
	n.anchorInteractiveCandidatesLocked(entry, state, now)
	entry.view.CandidateSequence = sequence
	entry.view.InteractionDeadline = time.UnixMilli(update.IssuedAt).Add(invite.InteractiveInteractionTimeout)
	entry.view.CandidateFreshUntil = latestCandidateFreshUntil(state)
	entry.view.CandidateCount = len(state.Candidates)
	entry.view.State = "awaiting candidate update delivery"
	entry.view.LastError = ""
	entry.view.UpdatedAt = now
	view := entry.view
	n.interactiveMu.Unlock()
	n.emitInteractive("interactive-v2-candidates-refreshed", view, nil)
	return uri, view, nil
}

// ApplyInteractiveCandidateUpdateV2 authenticates and applies a peer's latest
// candidate state, rejecting replayed or out-of-order updates.
func (n *Node) ApplyInteractiveCandidateUpdateV2(raw string) (invite.InteractiveSession, error) {
	update, err := invite.DecodeInteractiveCandidateUpdateV2URI(raw)
	if err != nil {
		return invite.InteractiveSession{}, err
	}
	n.interactiveMu.Lock()
	entry := n.interactiveSessions[update.SessionID]
	if entry == nil || entry.inviteV2 == nil || entry.acceptV2 == nil {
		n.interactiveMu.Unlock()
		return invite.InteractiveSession{}, errors.New("candidate update has no matching live accepted session")
	}
	original, answer := *entry.inviteV2, *entry.acceptV2
	if update.State.Diagnostic && !n.relayDiagnostic {
		n.interactiveMu.Unlock()
		return invite.InteractiveSession{}, errors.New("loopback diagnostic candidates require -relay-diagnostic")
	}
	if err := invite.VerifyInteractiveCandidateUpdateV2(update, original, answer, n.host.ID(), time.Now()); err != nil {
		n.interactiveMu.Unlock()
		return invite.InteractiveSession{}, n.invitationTimeError(err)
	}
	if update.Sequence <= entry.remoteV2Sequence {
		n.interactiveMu.Unlock()
		return invite.InteractiveSession{}, fmt.Errorf("%w: candidate update was replayed or is out of order", invite.ErrReplayDetected)
	}
	entry.remoteV2Sequence = update.Sequence
	entry.remoteV2State = cloneInteractiveState(&update.State)
	n.anchorInteractiveCandidatesLocked(entry, update.State, time.Now())
	entry.view.CandidateSequence = update.Sequence
	entry.view.InteractionDeadline = time.UnixMilli(update.IssuedAt).Add(invite.InteractiveInteractionTimeout)
	entry.view.CandidateFreshUntil = latestCandidateFreshUntil(update.State)
	entry.view.CandidateCount = len(update.State.Candidates)
	entry.view.State = "ready to connect"
	entry.view.LastError = ""
	entry.view.UpdatedAt = time.Now()
	local := entry.localV2State
	if local == nil {
		if entry.view.Direction == "initiator" {
			local = cloneInteractiveState(&original.State)
		} else {
			local = cloneInteractiveState(&answer.State)
		}
		entry.localV2State = local
	}
	view := entry.view
	n.interactiveMu.Unlock()
	n.emitInteractive("interactive-v2-candidates-updated", view, nil)
	if !n.sessionCandidatesHaveMinTTL(update.SessionID, *local, interactiveCandidateMinTTL) || !n.sessionCandidatesHaveMinTTL(update.SessionID, update.State, interactiveCandidateMinTTL) {
		n.setInteractiveWaiting(update.SessionID, "signed candidate update is valid but has insufficient remaining freshness")
		return n.interactiveSession(update.SessionID), fmt.Errorf("%w: candidate update needs another refresh before connectivity checks can run", invite.ErrCandidateStale)
	}
	if err := n.startInteractiveV2Checks(update.SessionID, *local, update.State); err != nil {
		return n.interactiveSession(update.SessionID), err
	}
	return n.interactiveSession(update.SessionID), nil
}

func (n *Node) startInteractiveV2Checks(id string, local, remote invite.InteractiveCandidateState) error {
	if n == nil || n.ctx.Err() != nil {
		return errors.New("node is stopping")
	}
	now := time.Now()
	if local.NetworkEpoch != 0 && n.reachability.snapshot(now).NetworkGeneration != local.NetworkEpoch {
		n.setInteractiveWaiting(id, "local network generation changed; refresh candidates before dialing")
		return errors.New("local network changed since candidates were collected")
	}
	target, err := peer.Decode(remote.PeerID)
	if err != nil || target == n.host.ID() {
		return errors.New("interactive target Peer ID is invalid or refers to this node")
	}
	n.interactiveMu.Lock()
	if n.interactiveClosing || n.ctx.Err() != nil {
		n.interactiveMu.Unlock()
		return errors.New("node is stopping")
	}
	entry := n.interactiveSessions[id]
	if entry == nil || n.sessionExpiredLocked(entry, now) {
		n.interactiveMu.Unlock()
		return fmt.Errorf("%w: interactive session expired before connectivity checks", invite.ErrSessionExpired)
	}
	if !n.sessionHasCandidateWindowLocked(entry, local, interactiveCandidateMinTTL) || !n.sessionHasCandidateWindowLocked(entry, remote, interactiveCandidateMinTTL) {
		n.interactiveMu.Unlock()
		n.setInteractiveWaiting(id, "signed candidates do not remain fresh for the bounded connectivity window")
		return fmt.Errorf("%w: signed candidates need refresh before connectivity checks", invite.ErrCandidateStale)
	}
	if entry.view.State == "checking direct candidates" {
		n.interactiveMu.Unlock()
		return errors.New("connectivity checks are already active for this session")
	}
	if entry.startedV2SequenceSet && entry.startedV2LocalSequence == entry.localV2Sequence && entry.startedV2RemoteSequence == entry.remoteV2Sequence {
		n.interactiveMu.Unlock()
		return fmt.Errorf("%w: this Interactive v2 candidate sequence already started connectivity checks", invite.ErrReplayDetected)
	}
	active := 0
	for _, current := range n.interactiveSessions {
		if current.view.State == "checking direct candidates" {
			active++
			if current.view.PeerID == target.String() {
				n.interactiveMu.Unlock()
				return errors.New("another interactive check for this participant is already active")
			}
		}
	}
	if active >= cap(n.dialSem) {
		n.interactiveMu.Unlock()
		return errors.New("interactive connectivity concurrency limit reached")
	}
	select {
	case n.dialSem <- struct{}{}:
	default:
		n.interactiveMu.Unlock()
		return errors.New("shared dial concurrency limit reached; retry after an active attempt finishes")
	}
	ctx, cancel := context.WithTimeout(n.ctx, interactiveAttemptWindow)
	stopNodeCancel := context.AfterFunc(n.ctx, cancel)
	if entry.cancel != nil {
		entry.cancel()
	}
	entry.cancel = cancel
	entry.localV2State = cloneInteractiveState(&local)
	entry.remoteV2State = cloneInteractiveState(&remote)
	entry.view.State = "checking direct candidates"
	entry.view.Attempts = 0
	entry.view.LastError = ""
	entry.view.FailureStage = ""
	entry.view.NativeDialBackoff = false
	entry.view.ControlValidated = false
	entry.view.PingRTTMillis = 0
	entry.view.CandidateCount = len(local.Candidates) + len(remote.Candidates)
	entry.view.CandidateFreshUntil = latestCandidateFreshUntil(local, remote)
	entry.view.UpdatedAt = now
	n.initializeInteractiveDeadlinesLocked(entry, now)
	n.interactiveStarted[id] = entry.localExpiryElapsed
	entry.startedV2LocalSequence = entry.localV2Sequence
	entry.startedV2RemoteSequence = entry.remoteV2Sequence
	entry.startedV2SequenceSet = true
	view := entry.view
	n.workers.Add(1)
	n.interactiveMu.Unlock()
	n.cancelRecoveryForInteractivePeer(target)
	n.emitInteractive("interactive-v2-connectivity-started", view, nil)
	go func() {
		defer n.workers.Done()
		defer func() {
			stopNodeCancel()
			cancel()
			<-n.dialSem
			n.wakeRecovery()
		}()
		if n.host.Network().Connectedness(target) == network.Connected && n.connectionCounts(target).direct > 0 {
			if err := n.verifyControlAndPing(ctx, target); err != nil {
				_, _ = n.finishInteractive(id, "already connected directly", fmt.Errorf("existing direct connection failed Control/Ping validation: %w", err))
				return
			}
			_, _ = n.finishInteractive(id, "already connected directly", nil)
			return
		}
		direct, relayed := n.interactiveAddressesForSession(id, remote, target)
		var lastErr error
		for attempt := 0; attempt < interactiveDialRounds && len(direct) > 0; attempt++ {
			if err := ctx.Err(); err != nil {
				lastErr = err
				break
			}
			if local.NetworkEpoch != 0 && n.reachability.snapshot(time.Now()).NetworkGeneration != local.NetworkEpoch {
				lastErr = errors.New("local network generation changed during the interactive session")
				break
			}
			direct, relayed = n.interactiveAddressesForSession(id, remote, target)
			if len(direct) == 0 {
				lastErr = fmt.Errorf("%w: candidate endpoints expired during bounded connectivity checks", invite.ErrCandidateStale)
				break
			}
			n.updateInteractiveAttempt(id, attempt+1)
			dialCtx, cancelDial := context.WithTimeout(ctx, interactiveDialTimeout)
			lastErr = n.dialInteractiveAddresses(dialCtx, target, direct, true)
			cancelDial()
			if n.host.Network().Connectedness(target) == network.Connected && n.connectionCounts(target).direct > 0 {
				if err := n.verifyControlAndPing(ctx, target); err != nil {
					_, _ = n.finishInteractive(id, "connected direct", fmt.Errorf("direct connection established, post-connect validation failed: %w", err))
					return
				}
				_, _ = n.finishInteractive(id, "connected direct", nil)
				return
			}
			if errors.Is(lastErr, libp2pswarm.ErrDialBackoff) {
				lastErr = fmt.Errorf("libp2p native dial backoff is active: %w", lastErr)
				break
			}
			if lastErr == nil {
				lastErr = errors.New("dial completed without an authenticated direct connection")
			}
			if attempt+1 < interactiveDialRounds {
				if err := waitInteractive(ctx, time.Second+time.Duration(attempt)*time.Second); err != nil {
					lastErr = err
					break
				}
			}
		}
		if interactiveConnectedness(n.host.Network().Connectedness(target)) && n.connectionCounts(target).relayed > 0 {
			_, _ = n.finishInteractive(id, "relay fallback retained", fmt.Errorf("direct candidates failed; existing Relay path remains active: %w", lastErr))
			return
		}
		if ctx.Err() == nil && len(relayed) > 0 {
			dialCtx, cancelDial := context.WithTimeout(ctx, interactiveDialTimeout)
			relayErr := n.dialInteractiveAddresses(dialCtx, target, relayed, false)
			cancelDial()
			if relayErr == nil && interactiveConnectedness(n.host.Network().Connectedness(target)) && n.connectionCounts(target).relayed > 0 {
				if err := n.verifyControlAndPing(ctx, target); err != nil {
					_, _ = n.finishInteractive(id, "connected via relay", fmt.Errorf("relay connection established, post-connect validation failed: %w", err))
					return
				}
				_, _ = n.finishInteractive(id, "connected via relay", nil)
				return
			}
			if relayErr != nil {
				lastErr = fmt.Errorf("direct candidates failed (%v); relay candidate failed: %w", lastErr, relayErr)
			}
		}
		if lastErr == nil {
			lastErr = errors.New("no direct or relay candidates remained usable")
		}
		_, _ = n.finishInteractive(id, "unreachable", fmt.Errorf("interactive connectivity checks failed: %w", lastErr))
	}()
	return nil
}

func (n *Node) setInteractiveWaiting(id, reason string) {
	n.interactiveMu.Lock()
	if entry := n.interactiveSessions[id]; entry != nil {
		entry.view.State = "waiting for fresh candidates"
		entry.view.LastError = reason
		entry.view.FailureStage = "candidate_freshness"
		entry.view.UpdatedAt = time.Now()
		view := entry.view
		n.interactiveMu.Unlock()
		n.emitInteractive("interactive-v2-candidates-stale", view, errors.New(reason))
		return
	}
	n.interactiveMu.Unlock()
}

func sameInteractiveInviteV2(a, b invite.InteractiveInviteV2) bool {
	left, errA := invite.FormatInteractiveInviteV2URI(a)
	right, errB := invite.FormatInteractiveInviteV2URI(b)
	return errA == nil && errB == nil && left == right
}

func sameInteractiveAcceptV2(a, b invite.InteractiveAcceptV2, original invite.InteractiveInviteV2) bool {
	left, errA := invite.FormatInteractiveAcceptV2URI(a, original)
	right, errB := invite.FormatInteractiveAcceptV2URI(b, original)
	return errA == nil && errB == nil && left == right
}

func cloneInteractiveState(state *invite.InteractiveCandidateState) *invite.InteractiveCandidateState {
	if state == nil {
		return nil
	}
	copyState := *state
	copyState.Protocols = append([]string{}, state.Protocols...)
	copyState.Transports = append([]string{}, state.Transports...)
	copyState.Capabilities = append([]string{}, state.Capabilities...)
	copyState.ProxyProtocols = append([]string{}, state.ProxyProtocols...)
	copyState.Candidates = append([]invite.InviteCandidate{}, state.Candidates...)
	return &copyState
}

func clipInteractiveCandidates(state *invite.InteractiveCandidateState, expires time.Time) {
	if state == nil || expires.IsZero() {
		return
	}
	for i := range state.Candidates {
		if state.Candidates[i].ExpiresAt > expires.UnixMilli() {
			state.Candidates[i].ExpiresAt = expires.UnixMilli()
		}
	}
}

func sameCandidateState(a, b invite.InteractiveCandidateState) bool {
	if a.PeerID != b.PeerID || a.NetworkEpoch != b.NetworkEpoch || len(a.Candidates) != len(b.Candidates) {
		return false
	}
	for i := range a.Candidates {
		if a.Candidates[i] != b.Candidates[i] {
			return false
		}
	}
	return true
}
