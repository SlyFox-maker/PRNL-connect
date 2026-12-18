package node

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/libp2p/go-libp2p/core/protocol"
	"github.com/pornaul/pornaul/internal/invite"
)

const interactiveV7FastPathProtocolID protocol.ID = "/pornaul/interactive-invite/7.0.0/fast-path"

// handleInteractiveV7FastPathAccept stages a signed Accept only for an active
// local Invite and only when the authenticated libp2p stream peer is its
// signer. Staging never confirms identity or starts Invite proof.
func (n *Node) handleInteractiveV7FastPathAccept(stream network.Stream) {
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
	_ = stream.SetDeadline(time.Now().Add(operationTimeout))
	frame, err := readV3Frame(stream, invite.InteractiveV7MaxBytes)
	if err != nil {
		_ = stream.Reset()
		return
	}
	staged := n.stageInteractiveV7FastPathAccept(string(frame), stream.Conn().RemotePeer())
	result := byte(0)
	if staged {
		result = 1
	}
	if writeV3Frame(stream, []byte{result}, 1) != nil {
		_ = stream.Reset()
	}
}

func (n *Node) stageInteractiveV7FastPathAccept(raw string, transportPeer peer.ID) bool {
	if invite.InteractiveV7URIType(raw) != "accept" || transportPeer == "" {
		return false
	}
	sessionID, err := invite.InteractiveV7MessageSessionID(raw)
	if err != nil {
		return false
	}
	n.interactiveMu.Lock()
	entry := n.interactiveSessions[sessionID]
	if entry == nil || entry.v4 == nil || entry.v4.invite == nil || entry.v5 == nil ||
		entry.v5.inviteV6Protocol != invite.InteractiveSessionV7ProtocolID || entry.view.Direction != "initiator" ||
		entry.v4.invite.Initiator != n.host.ID().String() || entry.v4.accept != nil ||
		n.sessionExpiredLocked(entry, n.wallNow()) {
		n.interactiveMu.Unlock()
		return false
	}
	inviteURI := entry.v5.v7InviteURI
	n.interactiveMu.Unlock()
	if inviteURI == "" {
		return false
	}
	answer, err := invite.ParseInteractiveAcceptV7URI(raw, inviteURI)
	if err != nil || answer.Core.SessionID != sessionID || answer.Core.Initiator != n.host.ID().String() ||
		answer.Core.Responder != transportPeer.String() {
		return false
	}
	n.interactiveMu.Lock()
	entry = n.interactiveSessions[sessionID]
	if entry == nil || entry.v4 == nil || entry.v4.invite == nil || entry.v5 == nil ||
		entry.v5.v7InviteURI != inviteURI || entry.view.Direction != "initiator" || entry.v4.accept != nil ||
		n.sessionExpiredLocked(entry, n.wallNow()) {
		n.interactiveMu.Unlock()
		return false
	}
	if entry.v5.v7FastPathAcceptURI != "" {
		staged := entry.v5.v7FastPathAcceptURI == raw && entry.v5.v7FastPathPeer == transportPeer
		n.interactiveMu.Unlock()
		return staged
	}
	entry.v5.v7FastPathAcceptURI = raw
	entry.v5.v7FastPathPeer = transportPeer
	entry.v5.v7Phase = "awaiting responder identity confirmation"
	entry.view.PeerID = transportPeer.String()
	entry.view.State = "awaiting responder identity confirmation"
	entry.view.UpdatedAt = n.wallNow()
	view := n.sessionViewLocked(entry, n.wallNow())
	n.interactiveMu.Unlock()
	n.emitInteractive("interactive-v7-fast-path-identity-review", view, nil)
	return true
}

func (n *Node) installInteractiveV7ReceivedSnapshot(sessionID, inviteDigest, acceptDigest string, owner peer.ID,
	state invite.InteractiveCandidateStateV3, iceParameters invite.InteractiveICEParametersV5,
	predictions []invite.PredictedCandidateV6, profile invite.ConnectivityProfileV61) (invite.InteractiveV7SnapshotFreshness, error) {
	freshness, err := invite.InteractiveV7SnapshotFreshnessAt(owner.String(), sessionID, state, iceParameters, predictions, profile, n.wallNow())
	if err != nil {
		return invite.InteractiveV7SnapshotFreshness{}, err
	}
	n.interactiveMu.Lock()
	entry := n.interactiveSessions[sessionID]
	if entry == nil || entry.v4 == nil || entry.v5 == nil || entry.v4.candidateOverrides == nil {
		n.interactiveMu.Unlock()
		return invite.InteractiveV7SnapshotFreshness{}, errors.New("v7 session state is unavailable while installing received evidence")
	}
	if err := n.bindInteractiveV7SnapshotPeerLocked(entry, inviteDigest, acceptDigest, owner); err != nil {
		n.interactiveMu.Unlock()
		return invite.InteractiveV7SnapshotFreshness{}, err
	}
	entry.v4.candidateOverrides[owner.String()] = state
	if entry.candidateExpiryElapsed == nil {
		entry.candidateExpiryElapsed = make(map[string]time.Duration)
	}
	prefix := interactiveV4CandidateDeadlineKey(owner.String(), "")
	for key := range entry.candidateExpiryElapsed {
		if len(key) >= len(prefix) && key[:len(prefix)] == prefix {
			delete(entry.candidateExpiryElapsed, key)
		}
	}
	nowElapsed := n.monotonicElapsed()
	for _, candidate := range state.Candidates {
		remaining := freshness.CandidateRemaining[candidate.ObservationID]
		if remaining > 0 {
			entry.candidateExpiryElapsed[interactiveV4CandidateDeadlineKey(owner.String(), candidate.ObservationID)] = nowElapsed + remaining
		}
	}
	if freshness.ICERemaining <= 0 {
		entry.v5.remoteICE = invite.InteractiveICEParametersV5{}
		entry.v5.remoteDeadlineElapsed = nowElapsed
	} else {
		entry.v5.remoteDeadlineElapsed = nowElapsed + freshness.ICERemaining
	}
	n.interactiveMu.Unlock()

	if freshness.ProfileRemaining > 0 {
		n.installInteractiveV7Profile(sessionID, profile, freshness)
	}
	if freshness.ICERemaining > 0 {
		n.installInteractiveV7RemoteICEDeadline(sessionID, freshness.ICERemaining, true)
	}
	n.installInteractiveV7Predictions(sessionID, inviteDigest, acceptDigest, owner.String(), predictions, freshness.PredictionRemaining)
	n.recordInteractiveV7Capabilities(sessionID, "remote", profile)
	return freshness, nil
}

// bindInteractiveV7SnapshotPeerLocked records the identity already authorized
// by the exact v4 Invite/Accept transcript. The binding remains valid when
// optional ICE credentials expire before other signed v7 evidence; it does
// not make that evidence consent. The caller must have parsed and verified
// the signed v7 snapshot before calling this helper.
func (n *Node) bindInteractiveV7SnapshotPeerLocked(entry *interactiveSessionEntry, inviteDigest, acceptDigest string, owner peer.ID) error {
	if n == nil || n.host == nil || entry == nil || entry.v4 == nil || entry.v5 == nil || owner == "" ||
		!entry.v4.responderConfirmed || entry.v5.inviteV6Protocol != invite.InteractiveSessionV7ProtocolID ||
		n.sessionExpiredLocked(entry, n.wallNow()) ||
		inviteDigest == "" || acceptDigest == "" || entry.v5.inviteDigest != inviteDigest ||
		entry.v5.v7InviteURI == "" || invite.InteractiveV5Digest(entry.v5.v7InviteURI) != inviteDigest ||
		entry.v5.v7AcceptURI == "" || invite.InteractiveV5Digest(entry.v5.v7AcceptURI) != acceptDigest {
		return errors.New("v7 signed snapshot is not bound to the active, identity-confirmed transcript")
	}
	if entry.v5.acceptDigest != "" && entry.v5.acceptDigest != acceptDigest {
		return fmt.Errorf("%w: v7 snapshot Accept digest changed", invite.ErrReplayDetected)
	}
	if entry.v5.target != "" && entry.v5.target != owner {
		return fmt.Errorf("%w: v7 snapshot owner changed after identity confirmation", invite.ErrReplayDetected)
	}
	local := n.host.ID().String()
	switch entry.view.Direction {
	case "initiator":
		if entry.v4.invite == nil || entry.v4.accept == nil || entry.v4.invite.Initiator != local ||
			entry.v4.accept.Initiator != local || entry.v4.accept.Responder != owner.String() {
			return errors.New("v7 snapshot owner does not match the confirmed responder in the transcript")
		}
	case "responder":
		if entry.v4.invite == nil || entry.v4.accept == nil || entry.v4.invite.Initiator != owner.String() ||
			entry.v4.accept.Initiator != owner.String() || entry.v4.accept.Responder != local {
			return errors.New("v7 snapshot owner does not match the confirmed inviter in the transcript")
		}
	default:
		return errors.New("v7 session direction is unavailable for snapshot identity binding")
	}
	entry.v5.target = owner
	entry.v5.acceptDigest = acceptDigest
	return nil
}

// installInteractiveV7RemoteSnapshot binds fresh ICE parameters before
// installing the corresponding signed profile. attachInteractiveV5Remote
// intentionally clears v7 profile state because a bare v5 ICE attachment is
// not signed v7 capability evidence; reversing this order would erase the
// profile just validated from the same v7 snapshot.
func (n *Node) installInteractiveV7RemoteSnapshot(sessionID, inviteDigest, acceptDigest, acceptURI string,
	owner peer.ID, state invite.InteractiveCandidateStateV3, iceParameters invite.InteractiveICEParametersV5,
	predictions []invite.PredictedCandidateV6, profile invite.ConnectivityProfileV61) (invite.InteractiveV7SnapshotFreshness, error) {
	freshness, err := invite.InteractiveV7SnapshotFreshnessAt(owner.String(), sessionID, state,
		iceParameters, predictions, profile, n.wallNow())
	if err != nil {
		n.recordInteractiveV7RelayCandidateSnapshot(sessionID, "remote-rejected", "remote", state, nil, "rejected")
		return invite.InteractiveV7SnapshotFreshness{}, err
	}
	if freshness.ICERemaining > 0 && iceParameters.Available {
		if err := n.attachInteractiveV5Remote(sessionID, inviteDigest, acceptDigest, acceptURI, owner.String(), iceParameters); err != nil {
			n.recordInteractiveV7RelayCandidateSnapshot(sessionID, "remote-rejected", "remote", state, nil, "rejected")
			return invite.InteractiveV7SnapshotFreshness{}, err
		}
	}
	installed, err := n.installInteractiveV7ReceivedSnapshot(sessionID, inviteDigest, acceptDigest, owner,
		state, iceParameters, predictions, profile)
	if err != nil {
		n.recordInteractiveV7RelayCandidateSnapshot(sessionID, "remote-rejected", "remote", state, nil, "rejected")
		return invite.InteractiveV7SnapshotFreshness{}, err
	}
	n.recordInteractiveV7RelayCandidateSnapshot(sessionID, "remote-accepted", "remote", state,
		freshness.CandidateRemaining, "accepted")
	return installed, nil
}

func (n *Node) interactiveV7FastPathHasFreshTargetRoute(sessionID, target string) bool {
	n.interactiveMu.Lock()
	defer n.interactiveMu.Unlock()
	entry := n.interactiveSessions[sessionID]
	if entry == nil || entry.v4 == nil || entry.v4.candidateOverrides == nil {
		return false
	}
	state, ok := entry.v4.candidateOverrides[target]
	if !ok || state.PeerID != target || len(state.Candidates) == 0 {
		return false
	}
	now := n.monotonicElapsed()
	for _, candidate := range state.Candidates {
		if entry.candidateExpiryElapsed[interactiveV4CandidateDeadlineKey(target, candidate.ObservationID)] > now {
			return true
		}
	}
	return false
}

// sendInteractiveV7FastPathAccept uses the already authenticated target
// connection. It is a one-shot bounded contact attempt; failure leaves the
// signed Accept available for the existing out-of-band fallback.
func (n *Node) sendInteractiveV7FastPathAccept(ctx context.Context, sessionID string, target peer.ID) error {
	if ctx == nil || ctx.Err() != nil || target == "" {
		return errors.New("v7 fast path has no active authenticated target connection")
	}
	n.interactiveMu.Lock()
	entry := n.interactiveSessions[sessionID]
	if entry == nil || entry.v4 == nil || entry.v5 == nil || entry.view.Direction != "responder" ||
		entry.v5.inviteV6Protocol != invite.InteractiveSessionV7ProtocolID || entry.v5.v7AcceptURI == "" ||
		entry.v5.v7FastPathAcceptSent || entry.v5.v7FastPathAcceptAttempted || entry.v4.invite == nil ||
		entry.v4.invite.Initiator != target.String() || !n.Connected(target) {
		n.interactiveMu.Unlock()
		return nil
	}
	raw := entry.v5.v7AcceptURI
	entry.v5.v7FastPathAcceptAttempted = true
	n.interactiveMu.Unlock()

	streamCtx, cancel := context.WithTimeout(ctx, operationTimeout)
	defer cancel()
	stream, err := n.host.NewStream(streamCtx, target, interactiveV7FastPathProtocolID)
	if err != nil {
		return err
	}
	defer stream.Close()
	_ = stream.SetDeadline(time.Now().Add(operationTimeout))
	if err := writeV3Frame(stream, []byte(raw), invite.InteractiveV7MaxBytes); err != nil {
		_ = stream.Reset()
		return err
	}
	response, err := readV3Frame(stream, 1)
	if err != nil {
		_ = stream.Reset()
		return err
	}
	if len(response) != 1 || response[0] != 1 {
		return fmt.Errorf("remote Invite session did not stage the fast path Accept")
	}
	n.interactiveMu.Lock()
	if current := n.interactiveSessions[sessionID]; current != nil && current.v5 != nil && current.v5.v7AcceptURI == raw {
		current.v5.v7FastPathAcceptSent = true
		current.view.UpdatedAt = n.wallNow()
	}
	view := invite.InteractiveSession{}
	if current := n.interactiveSessions[sessionID]; current != nil {
		view = n.sessionViewLocked(current, n.wallNow())
	}
	n.interactiveMu.Unlock()
	n.emitInteractive("interactive-v7-fast-path-accept-delivered", view, nil)
	return nil
}

func (n *Node) confirmInteractiveV7FastPath(ctx context.Context, sessionID, inviteURI string, confirmed peer.ID) (string, invite.InteractiveSession, error) {
	n.interactiveMu.Lock()
	entry := n.interactiveSessions[sessionID]
	if entry == nil || entry.v4 == nil || entry.v4.invite == nil || entry.v5 == nil ||
		entry.view.Direction != "initiator" || entry.v5.v7InviteURI != inviteURI ||
		entry.v5.v7FastPathAcceptURI == "" || entry.v5.v7FastPathPeer == "" ||
		entry.v5.v7FastPathPeer != confirmed || n.sessionExpiredLocked(entry, n.wallNow()) {
		n.interactiveMu.Unlock()
		return "", invite.InteractiveSession{}, errors.New("no matching authenticated v7 fast path identity review is pending")
	}
	acceptURI := entry.v5.v7FastPathAcceptURI
	originalInvite := *entry.v4.invite
	n.interactiveMu.Unlock()

	answer, err := invite.ParseInteractiveAcceptV7URI(acceptURI, inviteURI)
	if err != nil || answer.Core.Responder != confirmed.String() {
		return "", n.interactiveSession(sessionID), errors.New("pending v7 fast path Accept failed transcript or identity validation")
	}
	coreAcceptURI, err := invite.FormatInteractiveAcceptV4URI(answer.Core, originalInvite)
	if err != nil {
		return "", n.interactiveSession(sessionID), err
	}
	if _, err := n.connectInteractiveInviteV4(ctx, coreAcceptURI, confirmed, false); err != nil {
		return "", n.interactiveSession(sessionID), err
	}
	n.interactiveMu.Lock()
	entry = n.interactiveSessions[sessionID]
	if entry == nil || entry.v4 == nil || entry.v5 == nil || n.sessionExpiredLocked(entry, n.wallNow()) ||
		(entry.v5.v7AcceptURI != "" && entry.v5.v7AcceptURI != acceptURI) {
		n.interactiveMu.Unlock()
		return "", n.interactiveSession(sessionID), errors.New("v7 session changed while binding its confirmed Fast Path Accept")
	}
	entry.v5.v7AcceptURI = acceptURI
	n.interactiveMu.Unlock()
	_, err = n.installInteractiveV7RemoteSnapshot(sessionID, invite.InteractiveV5Digest(inviteURI),
		invite.InteractiveV5Digest(acceptURI), acceptURI, confirmed, answer.Core.State, answer.ICE, answer.Predictions, answer.Profile)
	if err != nil {
		return "", n.interactiveSession(sessionID), err
	}
	n.interactiveMu.Lock()
	entry = n.interactiveSessions[sessionID]
	if entry == nil || entry.v4 == nil || entry.v5 == nil || entry.v5.v7FastPathAcceptURI != acceptURI ||
		entry.v5.v7FastPathPeer != confirmed || n.sessionExpiredLocked(entry, n.wallNow()) {
		n.interactiveMu.Unlock()
		return "", n.interactiveSession(sessionID), errors.New("v7 session changed during identity confirmation")
	}
	entry.v5.v7AcceptURI = acceptURI
	entry.v5.v7FastPathAcceptURI = ""
	entry.v5.v7Phase = "fast-path-confirmed"
	entry.view.State = "v7 responder identity confirmed · session proof pending"
	entry.view.UpdatedAt = n.wallNow()
	n.interactiveMu.Unlock()
	if err := n.beginInteractiveV7FastAttempt(sessionID); err != nil {
		return "", n.interactiveSession(sessionID), err
	}
	if err := n.startInteractiveV4Checks(sessionID); err != nil {
		n.endInteractiveV61Attempt(sessionID)
		return "", n.interactiveSession(sessionID), err
	}
	return "", n.interactiveSession(sessionID), nil
}
