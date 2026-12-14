package node

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sort"
	"time"

	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peer"
	libp2pswarm "github.com/libp2p/go-libp2p/p2p/net/swarm"
	ma "github.com/multiformats/go-multiaddr"
	"github.com/pornaul/pornaul/internal/invite"
)

const (
	interactiveV3MaxSessionDialCalls = interactiveDialRounds
	interactiveV3MaxUpdates          = 16
	interactiveV3SeenObservations    = invite.InteractiveSessionV3MaxPeers * 4
	interactiveV3ProofsPerSession    = 4
	interactiveV3ProofPeers          = 256
	interactiveV3ProofPeerInterval   = time.Second
)

const interactiveV3ObservationIDDomain = "PRNL CONNECT Interactive Invite v3 observation ID\x00"

// CreateInteractiveInviteV3 creates a timestamp-free, signed Invite. An empty
// expectedResponder allows an unpinned recipient; its identity must later be
// explicitly confirmed with ConfirmInteractiveInviteV3Responder.
func (n *Node) CreateInteractiveInviteV3(ctx context.Context, expectedResponder string) (string, invite.InteractiveSession, error) {
	if n == nil || n.ctx.Err() != nil || n.control == nil {
		return "", invite.InteractiveSession{}, errors.New("node is not running")
	}
	if ctx == nil {
		ctx = n.ctx
	}
	state, localDeadlines, err := n.localInteractiveCandidateStateV3(ctx)
	if err != nil {
		return "", invite.InteractiveSession{}, err
	}
	key := n.host.Peerstore().PrivKey(n.host.ID())
	value, err := invite.NewInteractiveInviteV3(key, expectedResponder, state)
	if err != nil {
		return "", invite.InteractiveSession{}, err
	}
	uri, err := invite.FormatInteractiveInviteV3URI(value)
	if err != nil {
		return "", invite.InteractiveSession{}, err
	}
	now := n.wallNow()
	entry := &interactiveSessionEntry{view: invite.InteractiveSession{ID: value.SessionID, ProtocolVersion: invite.InteractiveSessionV3Schema,
		PeerID: expectedResponder, Direction: "initiator", State: "awaiting v3 accept", CandidateCount: len(state.Candidates),
		IssuedAt: now, ExpiresAt: now.Add(invite.InteractiveSessionV3MaxLifetime), UpdatedAt: now},
		v3: &interactiveV3Session{invite: &value, localCandidateState: &state, proofRequests: make(map[string]interactiveV3ProofReplay), seenCandidatePayloads: make(map[string]string)}}
	n.interactiveMu.Lock()
	if n.interactiveClosing || n.ctx.Err() != nil {
		n.interactiveMu.Unlock()
		return "", invite.InteractiveSession{}, errors.New("node is shutting down")
	}
	n.pruneInteractiveLocked(now)
	if err := n.checkInteractiveCapacityLocked(expectedResponder, now); err != nil {
		n.interactiveMu.Unlock()
		return "", invite.InteractiveSession{}, err
	}
	if n.interactiveSessions[value.SessionID] != nil || n.interactiveStarted[value.SessionID] > n.monotonicElapsed() {
		n.interactiveMu.Unlock()
		return "", invite.InteractiveSession{}, errors.New("interactive v3 Session ID collision")
	}
	if err := n.initializeV3EntryLocked(entry, now, localDeadlines); err != nil {
		n.interactiveMu.Unlock()
		return "", invite.InteractiveSession{}, err
	}
	entry.v3.manualDeadlineElapsed = n.monotonicElapsed() + invite.InteractiveSessionV3ActionLimit
	n.interactiveSessions[value.SessionID] = entry
	if n.interactiveStarted == nil {
		n.interactiveStarted = make(map[string]time.Duration)
	}
	n.interactiveStarted[value.SessionID] = entry.localExpiryElapsed
	view := entry.view
	n.interactiveMu.Unlock()
	n.emitInteractive("interactive-v3-invite-created", view, nil)
	return uri, view, nil
}

// ImportInteractiveInviteV3 verifies and stores a pending Invite. It does not
// gather candidates, dial, probe external STUN, or create Relay reservations.
func (n *Node) ImportInteractiveInviteV3(raw string) (invite.InteractiveSession, error) {
	if n == nil || n.ctx.Err() != nil {
		return invite.InteractiveSession{}, errors.New("node is not running")
	}
	value, err := invite.ParseInteractiveInviteV3URI(raw)
	if err != nil {
		return invite.InteractiveSession{}, err
	}
	if value.Initiator == n.host.ID().String() {
		return invite.InteractiveSession{}, errors.New("cannot import an Invite created by this node")
	}
	if value.State.Diagnostic && !n.relayDiagnostic {
		return invite.InteractiveSession{}, errors.New("loopback diagnostic candidates require -relay-diagnostic")
	}
	now := n.wallNow()
	entry := &interactiveSessionEntry{view: invite.InteractiveSession{ID: value.SessionID, ProtocolVersion: invite.InteractiveSessionV3Schema,
		PeerID: value.Initiator, Direction: "responder", State: "pending explicit accept", CandidateCount: len(value.State.Candidates),
		IssuedAt: now, ExpiresAt: now.Add(invite.InteractiveSessionV3MaxLifetime), UpdatedAt: now},
		v3: &interactiveV3Session{invite: &value, responderConfirmed: true, proofRequests: make(map[string]interactiveV3ProofReplay), seenCandidatePayloads: make(map[string]string)}}
	n.interactiveMu.Lock()
	n.pruneInteractiveLocked(now)
	if n.interactiveClosing || n.ctx.Err() != nil {
		n.interactiveMu.Unlock()
		return invite.InteractiveSession{}, errors.New("node is shutting down")
	}
	if existing := n.interactiveSessions[value.SessionID]; existing != nil {
		if existing.v3 == nil || !sameInteractiveInviteV3(*existing.v3.invite, value) {
			n.interactiveMu.Unlock()
			return invite.InteractiveSession{}, fmt.Errorf("%w: Session ID is already bound to different protocol state", invite.ErrReplayDetected)
		}
		view := existing.view
		n.interactiveMu.Unlock()
		return view, nil
	}
	if n.interactiveStarted[value.SessionID] > n.monotonicElapsed() {
		n.interactiveMu.Unlock()
		return invite.InteractiveSession{}, fmt.Errorf("%w: this v3 Session ID was already used in this process", invite.ErrReplayDetected)
	}
	if err := n.checkInteractiveCapacityLocked(value.Initiator, now); err != nil {
		n.interactiveMu.Unlock()
		return invite.InteractiveSession{}, err
	}
	if err := n.initializeV3EntryLocked(entry, now, nil); err != nil {
		n.interactiveMu.Unlock()
		return invite.InteractiveSession{}, err
	}
	n.interactiveSessions[value.SessionID] = entry
	if n.interactiveStarted == nil {
		n.interactiveStarted = make(map[string]time.Duration)
	}
	n.interactiveStarted[value.SessionID] = entry.localExpiryElapsed
	view := entry.view
	n.interactiveMu.Unlock()
	n.emitInteractive("interactive-v3-invite-imported", view, nil)
	return view, nil
}

// AcceptInteractiveInviteV3 is the explicit recipient consent action. It
// gathers a bounded local candidate snapshot, signs the exact transcript and
// starts a single shared-budget connectivity worker after storing the Accept.
func (n *Node) AcceptInteractiveInviteV3(ctx context.Context, sessionID string) (string, invite.InteractiveSession, error) {
	if n == nil || n.ctx.Err() != nil {
		return "", invite.InteractiveSession{}, errors.New("node is not running")
	}
	if ctx == nil {
		ctx = n.ctx
	}
	if err := ctx.Err(); err != nil {
		return "", invite.InteractiveSession{}, err
	}
	n.interactiveMu.Lock()
	entry := n.interactiveSessions[sessionID]
	if entry != nil && entry.v3 != nil && n.sessionExpiredLocked(entry, n.wallNow()) {
		n.interactiveMu.Unlock()
		return "", invite.InteractiveSession{}, errors.New("interactive v3 session expired")
	}
	if entry == nil || entry.v3 == nil || entry.v3.invite == nil || entry.view.State != "pending explicit accept" {
		if entry != nil && entry.v3 != nil && entry.v3.accept != nil && entry.acceptURI != "" {
			uri, view := entry.acceptURI, entry.view
			n.interactiveMu.Unlock()
			return uri, view, nil
		}
		n.interactiveMu.Unlock()
		return "", invite.InteractiveSession{}, errors.New("no pending v3 Invite is available for explicit acceptance")
	}
	if n.sessionExpiredLocked(entry, n.wallNow()) {
		n.interactiveMu.Unlock()
		return "", invite.InteractiveSession{}, errors.New("interactive v3 session expired")
	}
	if entry.v3.manualDeadlineElapsed > 0 && n.monotonicElapsed() >= entry.v3.manualDeadlineElapsed {
		n.interactiveMu.Unlock()
		return "", invite.InteractiveSession{}, errors.New("the local 20-minute manual Accept window expired; request a new Invite")
	}
	original := *entry.v3.invite
	entry.view.State = "collecting candidates for v3 accept"
	entry.view.UpdatedAt = n.wallNow()
	n.interactiveMu.Unlock()

	actionCtx, actionCancel := context.WithTimeout(ctx, invite.InteractiveSessionV3ActionLimit)
	defer actionCancel()
	state, localDeadlines, err := n.localInteractiveCandidateStateV3(actionCtx)
	if err != nil {
		n.resetV3Accepting(sessionID, err)
		return "", n.interactiveSession(sessionID), err
	}
	answer, err := invite.NewInteractiveAcceptV3(n.host.Peerstore().PrivKey(n.host.ID()), original, state)
	if err != nil {
		n.resetV3Accepting(sessionID, err)
		return "", n.interactiveSession(sessionID), err
	}
	uri, err := invite.FormatInteractiveAcceptV3URI(answer, original)
	if err != nil {
		n.resetV3Accepting(sessionID, err)
		return "", n.interactiveSession(sessionID), err
	}
	transcript, err := invite.InteractiveTranscriptDigestV3(original, answer)
	if err != nil {
		n.resetV3Accepting(sessionID, err)
		return "", n.interactiveSession(sessionID), err
	}
	now := n.wallNow()
	n.interactiveMu.Lock()
	entry = n.interactiveSessions[sessionID]
	if entry == nil || entry.v3 == nil || entry.v3.accept != nil || entry.view.State != "collecting candidates for v3 accept" || n.sessionExpiredLocked(entry, now) {
		n.interactiveMu.Unlock()
		return "", invite.InteractiveSession{}, errors.New("v3 Invite changed or expired while the explicit Accept was being prepared")
	}
	if err := n.anchorV3CandidateSetsLocked(entry,
		interactiveV3CandidateAnchor{state: state, deadlines: localDeadlines},
		interactiveV3CandidateAnchor{state: original.State, remote: true}); err != nil {
		entry.view.State = "pending explicit accept"
		entry.view.LastError = err.Error()
		entry.view.UpdatedAt = now
		n.interactiveMu.Unlock()
		return "", invite.InteractiveSession{}, err
	}
	entry.v3.accept = &answer
	entry.v3.transcript = transcript
	entry.v3.localCandidateState = &state
	entry.v3.responderConfirmed = true
	entry.view.State = "accepted · checking candidates"
	entry.acceptURI = uri
	entry.view.CandidateCount = len(original.State.Candidates) + len(answer.State.Candidates)
	entry.view.UpdatedAt = now
	view := entry.view
	n.interactiveMu.Unlock()
	n.emitInteractive("interactive-v3-accept-created", view, nil)
	if err := n.startInteractiveV3Checks(sessionID, original.State); err != nil {
		return uri, n.interactiveSession(sessionID), err
	}
	return uri, n.interactiveSession(sessionID), nil
}

// ImportInteractiveAcceptV3 binds a response to an active locally issued
// session. A pinned identity starts checks automatically; an unpinned Invite
// requires an explicit ConfirmInteractiveInviteV3Responder call.
func (n *Node) ImportInteractiveAcceptV3(ctx context.Context, raw string) (invite.InteractiveSession, error) {
	if n == nil || n.ctx.Err() != nil {
		return invite.InteractiveSession{}, errors.New("node is not running")
	}
	if ctx == nil {
		ctx = n.ctx
	}
	answer, err := invite.ParseInteractiveAcceptV3URI(raw)
	if err != nil {
		return invite.InteractiveSession{}, err
	}
	if answer.Responder == n.host.ID().String() {
		return invite.InteractiveSession{}, errors.New("Accept responder cannot be this node")
	}
	now := n.wallNow()
	n.interactiveMu.Lock()
	n.pruneInteractiveLocked(now)
	entry := n.interactiveSessions[answer.SessionID]
	if entry == nil || entry.v3 == nil || entry.v3.invite == nil || entry.view.Direction != "initiator" {
		n.interactiveMu.Unlock()
		return invite.InteractiveSession{}, errors.New("no active local v3 Invite matches this Accept")
	}
	if interactiveTerminal(entry.view.State) {
		n.interactiveMu.Unlock()
		return invite.InteractiveSession{}, errors.New("the local v3 session is no longer active")
	}
	if n.sessionExpiredLocked(entry, now) {
		n.interactiveMu.Unlock()
		return invite.InteractiveSession{}, errors.New("the local v3 session expired before this Accept arrived")
	}
	if entry.v3.manualDeadlineElapsed > 0 && n.monotonicElapsed() >= entry.v3.manualDeadlineElapsed {
		n.interactiveMu.Unlock()
		return invite.InteractiveSession{}, errors.New("the local 20-minute Accept action window expired")
	}
	if entry.v3.accept != nil {
		if !sameInteractiveAcceptV3(*entry.v3.accept, answer) {
			n.interactiveMu.Unlock()
			return invite.InteractiveSession{}, fmt.Errorf("%w: the v3 session already selected a different Accept", invite.ErrReplayDetected)
		}
		view := entry.view
		n.interactiveMu.Unlock()
		return view, nil
	}
	original := *entry.v3.invite
	if err := invite.VerifyInteractiveAcceptV3(answer, original); err != nil {
		n.interactiveMu.Unlock()
		return invite.InteractiveSession{}, err
	}
	if n.interactivePeerCountLocked(answer.Responder, answer.SessionID, now) >= interactiveSessionsPerPeer {
		n.interactiveMu.Unlock()
		return invite.InteractiveSession{}, errors.New("interactive per-peer session limit reached")
	}
	if answer.State.Diagnostic && !n.relayDiagnostic {
		n.interactiveMu.Unlock()
		return invite.InteractiveSession{}, errors.New("loopback diagnostic candidates require -relay-diagnostic")
	}
	transcript, err := invite.InteractiveTranscriptDigestV3(original, answer)
	if err != nil {
		n.interactiveMu.Unlock()
		return invite.InteractiveSession{}, err
	}
	if err := n.anchorV3CandidateSetsLocked(entry, interactiveV3CandidateAnchor{state: answer.State, remote: true}); err != nil {
		n.interactiveMu.Unlock()
		return invite.InteractiveSession{}, err
	}
	entry.v3.accept = &answer
	entry.v3.transcript = transcript
	entry.v3.responderConfirmed = original.ExpectedResponder != "" && original.ExpectedResponder == answer.Responder
	entry.v3.localCandidateState = &original.State
	entry.view.PeerID = answer.Responder
	entry.view.State = "awaiting responder identity confirmation"
	if entry.v3.responderConfirmed {
		entry.view.State = "accepted · bounded checks pending"
	} else {
		entry.v3.identityConfirmUntil = n.monotonicElapsed() + invite.InteractiveSessionV3ActionLimit
	}
	entry.view.CandidateCount = len(original.State.Candidates) + len(answer.State.Candidates)
	entry.view.UpdatedAt = now
	view := entry.view
	n.interactiveMu.Unlock()
	n.emitInteractive("interactive-v3-accept-imported", view, nil)
	if view.State == "accepted · bounded checks pending" {
		if err := n.startInteractiveV3Checks(answer.SessionID, answer.State); err != nil {
			return n.interactiveSession(answer.SessionID), err
		}
	}
	return n.interactiveSession(answer.SessionID), nil
}

// ConfirmInteractiveInviteV3Responder explicitly pins the first selected
// Accept identity for an Invite that did not name an expected responder.
func (n *Node) ConfirmInteractiveInviteV3Responder(ctx context.Context, sessionID string, responder peer.ID) (invite.InteractiveSession, error) {
	if n == nil || responder == "" || n.ctx == nil || n.ctx.Err() != nil {
		return invite.InteractiveSession{}, errors.New("a running node and responder Peer ID are required")
	}
	if ctx == nil {
		ctx = n.ctx
	}
	if err := ctx.Err(); err != nil {
		return invite.InteractiveSession{}, err
	}
	n.interactiveMu.Lock()
	entry := n.interactiveSessions[sessionID]
	if entry == nil || entry.v3 == nil || entry.v3.invite == nil || entry.v3.accept == nil || entry.view.Direction != "initiator" || interactiveTerminal(entry.view.State) {
		n.interactiveMu.Unlock()
		return invite.InteractiveSession{}, errors.New("no unconfirmed v3 Accept identity is available")
	}
	if entry.v3.invite.ExpectedResponder != "" {
		n.interactiveMu.Unlock()
		return invite.InteractiveSession{}, errors.New("this v3 Invite already pins an expected responder")
	}
	if entry.v3.accept.Responder != responder.String() {
		n.interactiveMu.Unlock()
		return invite.InteractiveSession{}, errors.New("selected Peer ID does not match the first accepted response; create a new Invite to change identity")
	}
	if entry.v3.responderConfirmed {
		view := entry.view
		n.interactiveMu.Unlock()
		return view, nil
	}
	if entry.v3.identityConfirmUntil > 0 && n.monotonicElapsed() >= entry.v3.identityConfirmUntil {
		n.interactiveMu.Unlock()
		return invite.InteractiveSession{}, errors.New("the local 20-minute responder confirmation window expired; create a new Invite")
	}
	if n.sessionExpiredLocked(entry, n.wallNow()) {
		n.interactiveMu.Unlock()
		return invite.InteractiveSession{}, errors.New("interactive v3 session expired before identity confirmation")
	}
	entry.v3.responderConfirmed = true
	entry.view.State = "accepted · bounded checks pending"
	entry.view.UpdatedAt = n.wallNow()
	remoteState := entry.v3.accept.State
	view := entry.view
	n.interactiveMu.Unlock()
	n.emitInteractive("interactive-v3-responder-confirmed", view, nil)
	if err := n.startInteractiveV3Checks(sessionID, remoteState); err != nil {
		return n.interactiveSession(sessionID), err
	}
	return n.interactiveSession(sessionID), nil
}

// CreateInteractiveCandidateUpdateV3 creates a signed update for one active
// transcript. The caller must carry the full URI to its peer; receipt alone
// never permits dialing its newly introduced addresses.
func (n *Node) CreateInteractiveCandidateUpdateV3(ctx context.Context, sessionID string) (string, invite.InteractiveSession, error) {
	if n == nil || n.ctx == nil || n.ctx.Err() != nil {
		return "", invite.InteractiveSession{}, errors.New("node is not running")
	}
	if ctx == nil {
		ctx = n.ctx
	}
	actionCtx, actionCancel := context.WithTimeout(ctx, invite.InteractiveSessionV3ActionLimit)
	defer actionCancel()
	state, localDeadlines, err := n.localInteractiveCandidateStateV3(actionCtx)
	if err != nil {
		return "", invite.InteractiveSession{}, err
	}
	if err := actionCtx.Err(); err != nil {
		return "", invite.InteractiveSession{}, err
	}
	n.interactiveMu.Lock()
	entry := n.interactiveSessions[sessionID]
	if entry == nil || entry.v3 == nil || entry.v3.accept == nil || !entry.v3.responderConfirmed || entry.v3.checksRunning || entry.v3.updateCreating || n.sessionExpiredLocked(entry, n.wallNow()) || interactiveTerminal(entry.view.State) {
		n.interactiveMu.Unlock()
		return "", invite.InteractiveSession{}, errors.New("no active, confirmed v3 session is available for candidate update")
	}
	if entry.v3.updateCount >= interactiveV3MaxUpdates {
		n.interactiveMu.Unlock()
		return "", invite.InteractiveSession{}, errors.New("interactive v3 candidate update limit reached")
	}
	original, answer := *entry.v3.invite, *entry.v3.accept
	if entry.v3.localSequence == ^uint64(0) {
		n.interactiveMu.Unlock()
		return "", invite.InteractiveSession{}, errors.New("local candidate update sequence is exhausted")
	}
	sequence := entry.v3.localSequence + 1
	entry.v3.updateCreating = true
	n.interactiveMu.Unlock()
	committed := false
	defer func() {
		if committed {
			return
		}
		n.interactiveMu.Lock()
		if current := n.interactiveSessions[sessionID]; current != nil && current.v3 != nil && current.v3.localSequence+1 == sequence {
			current.v3.updateCreating = false
		}
		n.interactiveMu.Unlock()
	}()
	update, err := invite.NewInteractiveCandidateUpdateV3(n.host.Peerstore().PrivKey(n.host.ID()), original, answer, sequence, state)
	if err != nil {
		return "", invite.InteractiveSession{}, err
	}
	uri, err := invite.FormatInteractiveCandidateUpdateV3URI(update)
	if err != nil {
		return "", invite.InteractiveSession{}, err
	}
	n.interactiveMu.Lock()
	current := n.interactiveSessions[sessionID]
	if current == nil || current.v3 == nil || !current.v3.responderConfirmed || !current.v3.updateCreating || current.v3.localSequence+1 != sequence || interactiveTerminal(current.view.State) || n.sessionExpiredLocked(current, n.wallNow()) || current.v3.checksRunning || current.v3.updateCount >= interactiveV3MaxUpdates {
		n.interactiveMu.Unlock()
		return "", invite.InteractiveSession{}, errors.New("v3 session changed, expired, or reached its candidate update limit")
	}
	if err := actionCtx.Err(); err != nil {
		n.interactiveMu.Unlock()
		return "", invite.InteractiveSession{}, err
	}
	if err := n.anchorV3CandidateSetsLocked(current, interactiveV3CandidateAnchor{state: state, deadlines: localDeadlines}); err != nil {
		n.interactiveMu.Unlock()
		return "", invite.InteractiveSession{}, err
	}
	current.v3.updateCount++
	current.v3.localSequence = sequence
	current.v3.updateCreating = false
	current.v3.localCandidateState = &state
	current.view.CandidateSequence = sequence
	current.view.UpdatedAt = n.wallNow()
	n.interactiveMu.Unlock()
	committed = true
	return uri, n.interactiveSession(sessionID), nil
}

// ImportInteractiveCandidateUpdateV3 verifies and stores a signed update. It
// starts no network operation; explicit approval is required separately.
func (n *Node) ImportInteractiveCandidateUpdateV3(raw string) (invite.InteractiveSession, error) {
	if n == nil || n.ctx == nil || n.ctx.Err() != nil {
		return invite.InteractiveSession{}, errors.New("node is not running")
	}
	update, err := invite.ParseInteractiveCandidateUpdateV3URI(raw)
	if err != nil {
		return invite.InteractiveSession{}, err
	}
	return n.storeInteractiveCandidateUpdateV3(update, "")
}

// SendInteractiveCandidateUpdateV3 creates and sends one signed update over an
// already-authenticated connection. The stream uses NoDial. Successful write
// is not a receipt acknowledgement; the receiver still requires local consent
// before dialing any newly introduced address.
func (n *Node) SendInteractiveCandidateUpdateV3(ctx context.Context, sessionID string) (invite.InteractiveSession, error) {
	if n == nil || n.ctx.Err() != nil {
		return invite.InteractiveSession{}, errors.New("node is not running")
	}
	if ctx == nil {
		ctx = n.ctx
	}
	n.interactiveMu.Lock()
	entry := n.interactiveSessions[sessionID]
	if entry == nil || entry.v3 == nil || entry.view.PeerID == "" {
		n.interactiveMu.Unlock()
		return invite.InteractiveSession{}, errors.New("no active v3 session is available for candidate update")
	}
	remote, err := peer.Decode(entry.view.PeerID)
	n.interactiveMu.Unlock()
	if err != nil {
		return invite.InteractiveSession{}, errors.New("candidate update recipient Peer ID is invalid")
	}
	if len(n.host.Network().ConnsToPeer(remote)) == 0 {
		return n.interactiveSession(sessionID), errors.New("candidate update requires an existing authenticated connection; no dial was attempted")
	}
	uri, view, err := n.CreateInteractiveCandidateUpdateV3(ctx, sessionID)
	if err != nil {
		return view, err
	}
	update, err := invite.ParseInteractiveCandidateUpdateV3URI(uri)
	if err != nil {
		return view, err
	}
	remote, err = peer.Decode(update.Recipient)
	if err != nil {
		return view, errors.New("candidate update recipient Peer ID is invalid")
	}
	if len(n.host.Network().ConnsToPeer(remote)) == 0 {
		return view, errors.New("candidate update requires an existing authenticated connection; no dial was attempted")
	}
	frame, err := invite.MarshalInteractiveCandidateUpdateV3(update)
	if err != nil {
		return view, err
	}
	operationCtx, cancel := context.WithTimeout(ctx, invite.InteractiveSessionV3ProofLimit)
	defer cancel()
	noDialCtx := network.WithNoDial(operationCtx, "candidate update requires an existing authenticated connection")
	streamCtx := network.WithAllowLimitedConn(noDialCtx, "candidate update may use an existing authenticated relay circuit")
	stream, err := n.host.NewStream(streamCtx, remote, invite.InteractiveSessionV3ProtocolID)
	if err != nil {
		return view, fmt.Errorf("open existing-connection candidate update stream: %w", err)
	}
	defer stream.Close()
	_ = stream.SetDeadline(time.Now().Add(invite.InteractiveSessionV3ProofLimit))
	if err := writeV3Frame(stream, frame, invite.InteractiveSessionV3MaxPayload); err != nil {
		return view, fmt.Errorf("send candidate update: %w", err)
	}
	return n.interactiveSession(sessionID), nil
}

func (n *Node) storeInteractiveCandidateUpdateV3(update invite.InteractiveCandidateUpdateV3, authenticatedSender string) (invite.InteractiveSession, error) {
	n.interactiveMu.Lock()
	entry := n.interactiveSessions[update.SessionID]
	if entry == nil || entry.v3 == nil || entry.v3.accept == nil || !entry.v3.responderConfirmed || interactiveTerminal(entry.view.State) || n.sessionExpiredLocked(entry, n.wallNow()) {
		n.interactiveMu.Unlock()
		return invite.InteractiveSession{}, errors.New("candidate update has no active v3 session")
	}
	if entry.v3.checksRunning {
		n.interactiveMu.Unlock()
		return invite.InteractiveSession{}, errors.New("candidate update cannot replace candidates while an explicitly authorized connectivity check is active")
	}
	if entry.v3.updateCount >= interactiveV3MaxUpdates {
		n.interactiveMu.Unlock()
		return invite.InteractiveSession{}, errors.New("interactive v3 candidate update limit reached")
	}
	if err := invite.VerifyInteractiveCandidateUpdateV3(update, *entry.v3.invite, *entry.v3.accept, n.host.ID(), entry.v3.remoteSequence); err != nil {
		n.interactiveMu.Unlock()
		return invite.InteractiveSession{}, err
	}
	if authenticatedSender != "" && update.Sender != authenticatedSender {
		n.interactiveMu.Unlock()
		return invite.InteractiveSession{}, errors.New("candidate update signer does not match authenticated stream Peer ID")
	}
	if update.State.Diagnostic && !n.relayDiagnostic {
		n.interactiveMu.Unlock()
		return invite.InteractiveSession{}, errors.New("loopback diagnostic candidates require -relay-diagnostic")
	}
	if err := n.checkV3CandidateIdentityLocked(entry, update.State); err != nil {
		n.interactiveMu.Unlock()
		return invite.InteractiveSession{}, err
	}
	if err := n.anchorV3CandidateSetsLocked(entry, interactiveV3CandidateAnchor{state: update.State, remote: true}); err != nil {
		n.interactiveMu.Unlock()
		return invite.InteractiveSession{}, err
	}
	entry.v3.pendingUpdate = &update
	entry.v3.remoteSequence = update.Sequence
	entry.v3.updateCount++
	entry.v3.updateDeadlineElapsed = n.monotonicElapsed() + invite.InteractiveSessionV3ActionLimit
	entry.view.CandidateSequence = update.Sequence
	entry.view.State = "candidate update awaiting local consent"
	entry.view.UpdatedAt = n.wallNow()
	view := entry.view
	n.interactiveMu.Unlock()
	n.emitInteractive("interactive-v3-candidate-update-pending", view, nil)
	return view, nil
}

// ApproveInteractiveCandidateUpdateV3 grants local consent to dial only the
// newly signed candidate state of the selected active session.
func (n *Node) ApproveInteractiveCandidateUpdateV3(ctx context.Context, sessionID string) (invite.InteractiveSession, error) {
	if n == nil || n.ctx == nil || n.ctx.Err() != nil {
		return invite.InteractiveSession{}, errors.New("node is not running")
	}
	if ctx == nil {
		ctx = n.ctx
	}
	if err := ctx.Err(); err != nil {
		return invite.InteractiveSession{}, err
	}
	n.interactiveMu.Lock()
	entry := n.interactiveSessions[sessionID]
	if entry == nil || entry.v3 == nil || entry.v3.pendingUpdate == nil || interactiveTerminal(entry.view.State) || n.sessionExpiredLocked(entry, n.wallNow()) {
		n.interactiveMu.Unlock()
		return invite.InteractiveSession{}, errors.New("there is no pending v3 candidate update to approve")
	}
	if entry.v3.updateDeadlineElapsed > 0 && n.monotonicElapsed() >= entry.v3.updateDeadlineElapsed {
		n.interactiveMu.Unlock()
		return invite.InteractiveSession{}, errors.New("the local 20-minute candidate approval window expired")
	}
	state := entry.v3.pendingUpdate.State
	entry.v3.pendingUpdate = nil
	entry.view.State = "candidate update approved · bounded checks pending"
	entry.view.UpdatedAt = n.wallNow()
	n.interactiveMu.Unlock()
	if err := n.startInteractiveV3Checks(sessionID, state); err != nil {
		return n.interactiveSession(sessionID), err
	}
	return n.interactiveSession(sessionID), nil
}

func (n *Node) localInteractiveCandidateStateV3(ctx context.Context) (invite.InteractiveCandidateStateV3, map[string]time.Duration, error) {
	if n == nil || n.control == nil {
		return invite.InteractiveCandidateStateV3{}, nil, errors.New("node is not running")
	}
	if ctx == nil {
		ctx = n.ctx
	}
	now := n.wallNow()
	var candidates []invite.InviteCandidate
	advanced, err := n.CreateAdvancedInviteContext(ctx)
	if err == nil {
		candidates = slicesCloneInviteCandidates(advanced.Candidates)
	}
	if err != nil && (ctx.Err() != nil || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)) {
		return invite.InteractiveCandidateStateV3{}, nil, err
	}
	if err != nil && n.relayDiagnostic {
		if diagnostic, diagErr := n.newDiagnosticInteractiveInvite(now); diagErr == nil {
			candidates = slicesCloneInviteCandidates(diagnostic.State.Candidates)
		}
	}
	controlState := n.control.LocalState()
	generation := n.reachability.snapshot(now).NetworkGeneration
	if err == nil && advanced.NetworkEpoch != 0 {
		generation = advanced.NetworkEpoch
	}
	state := invite.InteractiveCandidateStateV3{PeerID: n.host.ID().String(), NetworkID: invite.InteractiveNetworkID, AppVersion: controlState.Version,
		Roles: interactiveSortedCopy(controlState.Roles), Protocols: interactiveSortedCopy(controlState.ControlProtocols), Transports: interactiveSortedCopy(controlState.Transports),
		Capabilities: interactiveSortedCopy(controlState.Capabilities), ProxyProtocols: interactiveSortedCopy(controlState.ProxyProtocols), Revision: controlState.Revision,
		NetworkGeneration: generation, Candidates: make([]invite.InteractiveCandidateV3, 0, len(candidates))}
	deadlines := make(map[string]time.Duration, len(candidates))
	point := n.clock.Point()
	for _, candidate := range candidates {
		if candidate.NetworkEpoch != 0 && generation != 0 && candidate.NetworkEpoch != generation {
			continue
		}
		id, idErr := n.interactiveV3ObservationID(candidate)
		if idErr != nil {
			return invite.InteractiveCandidateStateV3{}, nil, idErr
		}
		networkGeneration := candidate.NetworkEpoch
		if networkGeneration == 0 {
			networkGeneration = generation
		}
		deadline, ok := monotonicDeadline(now, point.Elapsed, time.UnixMilli(candidate.ExpiresAt), invite.AdvancedCandidateMaxAge)
		if ok && candidate.Source == "diagnostic" {
			diagnosticDeadline := point.Elapsed + invite.InteractiveV6MaxTTL
			if deadline > diagnosticDeadline {
				deadline = diagnosticDeadline
			}
		}
		var freshnessTTL uint32
		if ok && deadline > point.Elapsed {
			remainingMillis := uint64((deadline - point.Elapsed) / time.Millisecond)
			if remainingMillis > uint64(invite.InteractiveV6MaxTTL/time.Millisecond) {
				remainingMillis = uint64(invite.InteractiveV6MaxTTL / time.Millisecond)
			}
			freshnessTTL = uint32(remainingMillis)
			if freshnessTTL != 0 {
				deadlines[id] = deadline
			}
		}
		v3Candidate := invite.InteractiveCandidateV3{ObservationID: id, Multiaddr: candidate.Multiaddr, Transport: candidate.Transport, Family: candidate.Family,
			Source: candidate.Source, Claim: candidate.Claim, NetworkGeneration: networkGeneration, SocketGeneration: candidate.SocketGeneration,
			FreshnessTTLMillis: freshnessTTL}
		state.Candidates = append(state.Candidates, v3Candidate)
	}
	sort.Slice(state.Candidates, func(i, j int) bool { return state.Candidates[i].ObservationID < state.Candidates[j].ObservationID })
	if len(state.Candidates) > invite.InteractiveSessionV3MaxPeers {
		state.Candidates = state.Candidates[:invite.InteractiveSessionV3MaxPeers]
	}
	for _, candidate := range candidates {
		if candidate.Source == "diagnostic" {
			state.Diagnostic = true
			break
		}
	}
	return state, deadlines, nil
}

func slicesCloneInviteCandidates(values []invite.InviteCandidate) []invite.InviteCandidate {
	return append([]invite.InviteCandidate(nil), values...)
}

func (n *Node) interactiveV3ObservationID(candidate invite.InviteCandidate) (string, error) {
	identity := candidate
	// ExpiresAt is the invite-local envelope deadline, not part of the source
	// observation. It can move when the same observation is collected again.
	identity.ExpiresAt = 0
	// These candidates represent current local resources rather than timestamped
	// observations. Their eligibility is rechecked against the active listener,
	// reservation, or diagnostic source on every collection.
	switch identity.Source {
	case "listener", "relay-reservation", "diagnostic":
		identity.ObservedAt = 0
	}
	fingerprintBytes, err := json.Marshal(identity)
	if err != nil {
		return "", err
	}
	n.interactiveMu.Lock()
	defer n.interactiveMu.Unlock()
	if n.interactiveClosing {
		return "", errors.New("node is shutting down")
	}
	runtime := n.interactiveV3RuntimeLocked()
	if !runtime.observationKeySet {
		if _, err := rand.Read(runtime.observationKey[:]); err != nil {
			return "", fmt.Errorf("initialize candidate observation identity key: %w", err)
		}
		runtime.observationKeySet = true
	}
	mac := hmac.New(sha256.New, runtime.observationKey[:])
	_, _ = mac.Write([]byte(interactiveV3ObservationIDDomain))
	_, _ = mac.Write(fingerprintBytes)
	return hex.EncodeToString(mac.Sum(nil)[:16]), nil
}

// interactiveV3RuntimeLocked initializes bounded process-local state. The
// caller must hold interactiveMu.
func (n *Node) interactiveV3RuntimeLocked() *interactiveV3Runtime {
	if n.v3Runtime == nil {
		n.v3Runtime = &interactiveV3Runtime{}
	}
	if n.v3Runtime.proofLast == nil {
		n.v3Runtime.proofLast = make(map[peer.ID]time.Duration)
	}
	if n.v3Runtime.handlerSem == nil {
		n.v3Runtime.handlerSem = make(chan struct{}, 2)
	}
	return n.v3Runtime
}

func (n *Node) initializeV3EntryLocked(entry *interactiveSessionEntry, now time.Time, localDeadlines map[string]time.Duration) error {
	if entry == nil {
		return errors.New("v3 session entry is required")
	}
	entry.localExpiryElapsed = n.monotonicElapsed() + invite.InteractiveSessionV3MaxLifetime
	entry.localExpirySet = true
	if entry.v3.manualDeadlineElapsed == 0 && entry.view.State == "pending explicit accept" {
		entry.v3.manualDeadlineElapsed = n.monotonicElapsed() + invite.InteractiveSessionV3ActionLimit
	}
	entry.candidateExpiryElapsed = make(map[string]time.Duration)
	if localDeadlines != nil {
		for id, deadline := range localDeadlines {
			entry.candidateExpiryElapsed["v3:"+id] = deadline
		}
	}
	if entry.v3.proofRequests == nil {
		entry.v3.proofRequests = make(map[string]interactiveV3ProofReplay)
	}
	if entry.v3.seenCandidatePayloads == nil {
		entry.v3.seenCandidatePayloads = make(map[string]string)
	}
	n.interactiveV3RuntimeLocked()
	if entry.v3.invite != nil {
		local := entry.view.Direction == "initiator"
		if err := n.anchorV3CandidatesLocked(entry, entry.v3.invite.State, localDeadlines, !local); err != nil {
			return err
		}
	}
	_ = now // wall time is display-only for v3 and is not an authorization input.
	return nil
}

type interactiveV3CandidateAnchor struct {
	state     invite.InteractiveCandidateStateV3
	deadlines map[string]time.Duration
	remote    bool
}

// anchorV3CandidateSetsLocked validates a multi-message state transition on
// private copies, then commits freshness and identity maps together. A bad
// second set cannot leave the first set partially anchored.
func (n *Node) anchorV3CandidateSetsLocked(entry *interactiveSessionEntry, sets ...interactiveV3CandidateAnchor) error {
	if entry == nil || entry.v3 == nil {
		return errors.New("v3 session state is unavailable")
	}
	staged := *entry
	stagedV3 := *entry.v3
	staged.v3 = &stagedV3
	staged.candidateExpiryElapsed = make(map[string]time.Duration, len(entry.candidateExpiryElapsed))
	for key, deadline := range entry.candidateExpiryElapsed {
		staged.candidateExpiryElapsed[key] = deadline
	}
	stagedV3.seenCandidatePayloads = make(map[string]string, len(entry.v3.seenCandidatePayloads))
	for id, payload := range entry.v3.seenCandidatePayloads {
		stagedV3.seenCandidatePayloads[id] = payload
	}
	for _, set := range sets {
		if err := n.anchorV3CandidatesLocked(&staged, set.state, set.deadlines, set.remote); err != nil {
			return err
		}
	}
	entry.candidateExpiryElapsed = staged.candidateExpiryElapsed
	entry.v3.seenCandidatePayloads = staged.v3.seenCandidatePayloads
	return nil
}

func (n *Node) anchorV3CandidatesLocked(entry *interactiveSessionEntry, state invite.InteractiveCandidateStateV3, sourceDeadlines map[string]time.Duration, remote bool) error {
	if entry.v3.seenCandidatePayloads == nil {
		entry.v3.seenCandidatePayloads = make(map[string]string)
	}
	newIDs := 0
	for _, candidate := range state.Candidates {
		payload, _ := json.Marshal(candidate)
		encoded := string(payload)
		if previous, exists := entry.v3.seenCandidatePayloads[candidate.ObservationID]; exists {
			if previous != encoded {
				return errors.New("candidate observation ID was reused with conflicting address or provenance")
			}
		} else {
			newIDs++
		}
	}
	if len(entry.v3.seenCandidatePayloads)+newIDs > interactiveV3SeenObservations {
		return errors.New("v3 candidate observation retention limit reached")
	}
	nowElapsed := n.monotonicElapsed()
	for _, candidate := range state.Candidates {
		payload, _ := json.Marshal(candidate)
		encoded := string(payload)
		entry.v3.seenCandidatePayloads[candidate.ObservationID] = encoded
		key := "v3:" + candidate.ObservationID
		if _, exists := entry.candidateExpiryElapsed[key]; exists {
			continue
		}
		deadline := time.Duration(0)
		if remote {
			deadline = nowElapsed + interactiveCandidateTTL
		} else if sourceDeadlines != nil {
			deadline = sourceDeadlines[candidate.ObservationID]
		}
		if deadline <= nowElapsed {
			continue
		}
		if entry.localExpirySet && deadline > entry.localExpiryElapsed {
			deadline = entry.localExpiryElapsed
		}
		entry.candidateExpiryElapsed[key] = deadline
	}
	return nil
}

func (n *Node) checkV3CandidateIdentityLocked(entry *interactiveSessionEntry, state invite.InteractiveCandidateStateV3) error {
	if entry == nil || entry.v3 == nil || entry.view.PeerID == "" {
		return errors.New("v3 session participant identity is unavailable")
	}
	if state.PeerID != entry.view.PeerID {
		return errors.New("candidate update identity does not match the selected v3 session peer")
	}
	if state.NetworkID != invite.InteractiveNetworkID {
		return errors.New("candidate update belongs to a different PRNL network")
	}
	return nil
}

func (n *Node) interactivePeerCountLocked(peerID, exceptSession string, now time.Time) int {
	count := 0
	for id, current := range n.interactiveSessions {
		if id == exceptSession || current == nil || current.view.PeerID != peerID || interactiveTerminal(current.view.State) || n.sessionExpiredLocked(current, now) {
			continue
		}
		count++
	}
	return count
}

func (n *Node) resetV3Accepting(sessionID string, cause error) {
	n.interactiveMu.Lock()
	if entry := n.interactiveSessions[sessionID]; entry != nil && entry.v3 != nil && entry.v3.accept == nil {
		entry.view.State = "pending explicit accept"
		entry.view.LastError = cause.Error()
		entry.view.UpdatedAt = n.wallNow()
	}
	n.interactiveMu.Unlock()
}

func sameInteractiveInviteV3(a, b invite.InteractiveInviteV3) bool {
	x, e1 := invite.CanonicalInteractiveInviteV3(a)
	y, e2 := invite.CanonicalInteractiveInviteV3(b)
	return e1 == nil && e2 == nil && string(x) == string(y)
}
func sameInteractiveAcceptV3(a, b invite.InteractiveAcceptV3) bool {
	x, e1 := json.Marshal(a)
	y, e2 := json.Marshal(b)
	return e1 == nil && e2 == nil && string(x) == string(y)
}

func (n *Node) startInteractiveV3Checks(sessionID string, remote invite.InteractiveCandidateStateV3) error {
	n.interactiveMu.Lock()
	entry := n.interactiveSessions[sessionID]
	if n.interactiveClosing || n.ctx.Err() != nil || entry == nil || entry.v3 == nil || entry.v3.accept == nil || !entry.v3.responderConfirmed || interactiveTerminal(entry.view.State) || n.sessionExpiredLocked(entry, n.wallNow()) {
		n.interactiveMu.Unlock()
		return errors.New("interactive v3 session is not active and identity-confirmed")
	}
	if entry.v3.checksRunning {
		n.interactiveMu.Unlock()
		return errors.New("interactive v3 connectivity checks are already active for this session")
	}
	if entry.v3.dialAttempts >= interactiveV3MaxSessionDialCalls {
		entry.view.State = "connectivity budget exhausted"
		entry.view.LastError = "the session-wide connectivity check budget is exhausted"
		entry.view.UpdatedAt = n.wallNow()
		view := entry.view
		n.interactiveMu.Unlock()
		n.emitInteractive("interactive-v3-budget-exhausted", view, errors.New(view.LastError))
		return errors.New(view.LastError)
	}
	if !n.v3LocalGenerationCurrentLocked(entry) {
		entry.view.State = "waiting for fresh local candidates"
		entry.view.LastError = "local network generation changed since v3 candidates were collected"
		entry.view.UpdatedAt = n.wallNow()
		view := entry.view
		n.interactiveMu.Unlock()
		n.emitInteractive("interactive-v3-candidates-stale", view, errors.New(view.LastError))
		return errors.New(view.LastError)
	}
	elapsed := n.monotonicElapsed()
	checkWindow := invite.InteractiveSessionV3CheckWindow
	if entry.localExpirySet {
		checkWindow = interactiveV3CheckWindow(elapsed, entry.localExpiryElapsed)
	}
	if checkWindow <= 0 {
		n.interactiveMu.Unlock()
		return errors.New("interactive v3 session has no remaining monotonic connectivity window")
	}
	checkDeadlineElapsed := elapsed + checkWindow
	ctx, cancel := context.WithTimeout(n.ctx, checkWindow)
	stopCancel := context.AfterFunc(n.ctx, cancel)
	entry.cancel = cancel
	entry.v3.checkRunID++
	runID := entry.v3.checkRunID
	entry.v3.checksRunning = true
	entry.view.State = "bounded connectivity checks"
	entry.view.LastError = ""
	entry.view.UpdatedAt = n.wallNow()
	entry.view.CandidateCount = len(remote.Candidates)
	entry.view.Attempts = entry.v3.dialAttempts
	target, decodeErr := peer.Decode(entry.view.PeerID)
	if decodeErr != nil || target == n.host.ID() {
		entry.cancel = nil
		entry.v3.checksRunning = false
		cancel()
		n.interactiveMu.Unlock()
		return errors.New("v3 session target Peer ID is invalid")
	}
	n.workers.Add(1)
	view := entry.view
	n.interactiveMu.Unlock()
	n.cancelRecoveryForInteractivePeer(target)
	n.emitInteractive("interactive-v3-checks-started", view, nil)
	go n.runInteractiveV3Checks(sessionID, target, remote, ctx, cancel, stopCancel, runID, checkDeadlineElapsed)
	return nil
}

func (n *Node) runInteractiveV3Checks(sessionID string, target peer.ID, remote invite.InteractiveCandidateStateV3, ctx context.Context, cancel context.CancelFunc, stopCancel func() bool, runID uint64, checkDeadlineElapsed time.Duration) {
	defer n.workers.Done()
	defer n.completeInteractiveV3Checks(sessionID, runID, cancel, stopCancel)
	if target == "" || target == n.host.ID() {
		n.finishV3(sessionID, "rejected", errors.New("v3 target identity is invalid"))
		return
	}
	if interactiveConnectedness(n.host.Network().Connectedness(target)) {
		if n.setV3TransportAuthenticated(sessionID, target) && n.interactiveV3ShouldInitiateProof(sessionID) {
			if err := n.runInteractiveV3Proof(sessionID, target, ctx, cancel, stopCancel); err != nil {
				n.finishV3(sessionID, "proof failed", err)
			}
		}
		return
	}
	direct, relayed := n.interactiveV3AddressesForSession(sessionID, remote, target)
	if len(direct)+len(relayed) == 0 {
		n.interactiveMu.Lock()
		entry := n.interactiveSessions[sessionID]
		waitForInitiator := entry != nil && entry.view.Direction == "responder"
		n.interactiveMu.Unlock()
		state := "unreachable"
		if waitForInitiator {
			state = "waiting for initiator connection"
		}
		n.finishV3(sessionID, state, errors.New("the accepted v3 session contains no usable candidates"))
		return
	}
	var lastErr error
	attempted := false
	directCtx := ctx
	directDeadlineElapsed := checkDeadlineElapsed
	if len(relayed) > 0 {
		// Reserve one dial's time as well as one call for relay fallback.
		directDeadlineElapsed -= interactiveDialTimeout
		if deadline, ok := ctx.Deadline(); ok {
			var directCancel context.CancelFunc
			directCtx, directCancel = context.WithDeadline(ctx, deadline.Add(-interactiveDialTimeout))
			defer directCancel()
		}
	}
	for len(direct) > 0 {
		if err := directCtx.Err(); err != nil {
			lastErr = err
			break
		}
		if ctx.Err() == nil && interactiveConnectedness(n.host.Network().Connectedness(target)) {
			if n.setV3TransportAuthenticated(sessionID, target) {
				if n.interactiveV3ShouldInitiateProof(sessionID) {
					if err := n.runInteractiveV3Proof(sessionID, target, ctx, cancel, stopCancel); err != nil {
						n.finishV3(sessionID, "proof failed", err)
					}
				}
				return
			}
		}
		direct, relayed = n.interactiveV3AddressesForSession(sessionID, remote, target)
		if len(direct) == 0 {
			lastErr = errors.New("accepted remote candidates expired in the local monotonic retention window")
			break
		}
		n.interactiveMu.Lock()
		entry := n.interactiveSessions[sessionID]
		if entry == nil || entry.v3 == nil || n.sessionExpiredLocked(entry, n.wallNow()) {
			n.interactiveMu.Unlock()
			lastErr = errors.New("active v3 session expired before dial")
			break
		}
		if !n.v3LocalGenerationCurrentLocked(entry) {
			entry.view.State = "waiting for fresh local candidates"
			entry.view.LastError = "local network generation changed during v3 checks"
			entry.view.UpdatedAt = n.wallNow()
			n.interactiveMu.Unlock()
			lastErr = errors.New("local network generation changed during v3 checks")
			break
		}
		if !v3DirectDialAvailable(entry.v3.dialAttempts, len(relayed) > 0) {
			n.interactiveMu.Unlock()
			lastErr = errors.New("session-wide v3 connectivity check budget exhausted")
			break
		}
		entry.v3.dialAttempts++
		attempt := entry.v3.dialAttempts
		entry.view.Attempts = attempt
		entry.view.UpdatedAt = n.wallNow()
		n.interactiveMu.Unlock()
		n.emitInteractive("interactive-v3-connectivity-attempt", n.interactiveSession(sessionID), nil)
		dialCtx, dialCancel := context.WithTimeout(directCtx, interactiveDialTimeout)
		// QUIC's simultaneous server role waits for an incoming handshake.
		// Alternate with ordinary outbound dialing so the reachable direction
		// is not determined solely by the lexical ordering of Peer IDs.
		attempted = true
		lastErr = n.dialInteractiveAddressesMode(dialCtx, target, direct, true, attempt%2 == 0)
		dialCancel()
		if ctx.Err() == nil && interactiveConnectedness(n.host.Network().Connectedness(target)) {
			if n.setV3TransportAuthenticated(sessionID, target) {
				if n.interactiveV3ShouldInitiateProof(sessionID) {
					if err := n.runInteractiveV3Proof(sessionID, target, ctx, cancel, stopCancel); err != nil {
						n.finishV3(sessionID, "proof failed", err)
					}
				}
				return
			}
		}
		if lastErr == nil {
			lastErr = errors.New("libp2p dial did not establish an authenticated connection")
		}
		if ctx.Err() == nil {
			n.recordConnectivityAttemptFailure(target, "interactive-v3-direct-attempt", "interactive-invite-v3", "", lastErr)
		}
		if errors.Is(lastErr, libp2pswarm.ErrDialBackoff) {
			n.emitInteractive("interactive-v3-direct-dial-backoff", n.interactiveSession(sessionID), nil)
		}
		if !v3DirectDialRetryAllowed(lastErr, attempt, len(relayed) > 0) {
			break
		}
		attemptsRemaining := v3DirectDialLimit(len(relayed) > 0) - attempt
		requestedDelay := time.Second + time.Duration(attempt)*time.Second + time.Duration(attempt%3)*150*time.Millisecond
		delay := boundedInteractiveRetryDelay(requestedDelay, directDeadlineElapsed-n.monotonicElapsed(), attemptsRemaining, interactiveDialTimeout)
		if delay > 0 {
			if _, err := n.waitInteractiveForPeerOrDelay(directCtx, target, delay); err != nil {
				lastErr = err
				break
			}
		}
	}
	if ctx.Err() == nil && interactiveConnectedness(n.host.Network().Connectedness(target)) {
		if n.setV3TransportAuthenticated(sessionID, target) {
			if n.interactiveV3ShouldInitiateProof(sessionID) {
				if err := n.runInteractiveV3Proof(sessionID, target, ctx, cancel, stopCancel); err != nil {
					n.finishV3(sessionID, "proof failed", err)
				}
			}
			return
		}
	}
	if ctx.Err() == nil && len(relayed) > 0 {
		_, relayed = n.interactiveV3AddressesForSession(sessionID, remote, target)
	}
	if ctx.Err() == nil && len(relayed) > 0 {
		n.interactiveMu.Lock()
		entry := n.interactiveSessions[sessionID]
		canTry := entry != nil && entry.v3 != nil && entry.v3.dialAttempts < interactiveV3MaxSessionDialCalls
		if canTry {
			entry.v3.dialAttempts++
			entry.view.Attempts = entry.v3.dialAttempts
		}
		n.interactiveMu.Unlock()
		if canTry {
			dialCtx, dialCancel := context.WithTimeout(ctx, interactiveDialTimeout)
			attempted = true
			relayErr := n.dialInteractiveAddresses(dialCtx, target, relayed, false)
			dialCancel()
			if relayErr == nil && interactiveConnectedness(n.host.Network().Connectedness(target)) && n.setV3TransportAuthenticated(sessionID, target) {
				if n.interactiveV3ShouldInitiateProof(sessionID) {
					if err := n.runInteractiveV3Proof(sessionID, target, ctx, cancel, stopCancel); err != nil {
						n.finishV3(sessionID, "proof failed", err)
					}
				}
				return
			}
			if relayErr != nil {
				n.recordConnectivityAttemptFailure(target, "interactive-v3-relay-attempt", "interactive-invite-v3", "libp2p-relay-v2", relayErr)
				lastErr = fmt.Errorf("direct candidates failed (%v); relay candidate failed: %w", lastErr, relayErr)
			} else if !interactiveConnectedness(n.host.Network().Connectedness(target)) {
				lastErr = errors.New("libp2p Relay dial did not establish an authenticated connection")
				n.recordConnectivityAttemptFailure(target, "interactive-v3-relay-attempt", "interactive-invite-v3", "libp2p-relay-v2", lastErr)
			}
		}
	}
	if ctx.Err() != nil {
		lastErr = ctx.Err()
	}
	if lastErr == nil {
		lastErr = errors.New("bounded v3 connectivity attempts did not establish a transport")
	}
	if attempted && ctx.Err() == nil && n.natProfiler != nil {
		n.recordConnectivityAttemptFailure(target, "interactive-v3-attempt", "interactive-invite-v3", "", lastErr)
	}
	n.interactiveMu.Lock()
	entry := n.interactiveSessions[sessionID]
	waitForInitiator := entry != nil && entry.view.Direction == "responder"
	n.interactiveMu.Unlock()
	if waitForInitiator {
		// Accept is transferred out of band. Exhausting outbound checks must
		// not revoke that consent before the initiator receives the Accept.
		// No worker or retry remains: proof is allowed only on an incoming
		// authenticated connection while this same session is still valid.
		n.finishV3(sessionID, "waiting for initiator connection", lastErr)
	} else {
		n.finishV3(sessionID, "unreachable", lastErr)
	}
}

func v3DirectDialAvailable(attempts int, hasRelay bool) bool {
	return attempts < v3DirectDialLimit(hasRelay)
}

func v3DirectDialLimit(hasRelay bool) int {
	limit := interactiveV3MaxSessionDialCalls
	if hasRelay {
		limit--
	}
	return limit
}

func v3DirectDialRetryAllowed(err error, attempts int, hasRelay bool) bool {
	return !errors.Is(err, libp2pswarm.ErrDialBackoff) && v3DirectDialAvailable(attempts, hasRelay)
}

func (n *Node) completeInteractiveV3Checks(sessionID string, runID uint64, cancel context.CancelFunc, stopCancel func() bool) {
	stopCancel()
	cancel()
	n.interactiveMu.Lock()
	if entry := n.interactiveSessions[sessionID]; entry != nil && entry.v3 != nil && entry.v3.checkRunID == runID {
		entry.v3.checksRunning = false
		entry.cancel = nil
	}
	n.interactiveMu.Unlock()
	n.wakeRecovery()
}

func (n *Node) v3LocalGenerationCurrentLocked(entry *interactiveSessionEntry) bool {
	if entry == nil || entry.v3 == nil || entry.v3.localCandidateState == nil {
		return true
	}
	state := entry.v3.localCandidateState
	if state.NetworkGeneration == 0 {
		return len(state.Candidates) == 0
	}
	return n.reachability.snapshot(n.wallNow()).NetworkGeneration == state.NetworkGeneration
}

func interactiveV3Addresses(state invite.InteractiveCandidateStateV3, target peer.ID) (direct, relay []ma.Multiaddr) {
	for _, candidate := range state.Candidates {
		address, err := ma.NewMultiaddr(candidate.Multiaddr)
		if err != nil {
			continue
		}
		info, err := peer.AddrInfoFromP2pAddr(address)
		if err != nil || info.ID != target || len(info.Addrs) != 1 {
			continue
		}
		if candidate.Transport == "relay-v2" {
			relay = append(relay, info.Addrs[0])
		} else {
			direct = append(direct, info.Addrs[0])
		}
	}
	return direct, relay
}

func (n *Node) interactiveV3AddressesForSession(sessionID string, state invite.InteractiveCandidateStateV3, target peer.ID) (direct, relay []ma.Multiaddr) {
	n.interactiveMu.Lock()
	entry := n.interactiveSessions[sessionID]
	if entry == nil || entry.v3 == nil {
		n.interactiveMu.Unlock()
		return nil, nil
	}
	elapsed := n.monotonicElapsed()
	filtered := state
	filtered.Candidates = make([]invite.InteractiveCandidateV3, 0, len(state.Candidates))
	for _, candidate := range state.Candidates {
		if deadline, ok := entry.candidateExpiryElapsed["v3:"+candidate.ObservationID]; ok && deadline > elapsed {
			filtered.Candidates = append(filtered.Candidates, candidate)
		}
	}
	n.interactiveMu.Unlock()
	return interactiveV3Addresses(filtered, target)
}

func (n *Node) setV3TransportAuthenticated(sessionID string, target peer.ID) bool {
	n.interactiveMu.Lock()
	entry := n.interactiveSessions[sessionID]
	if entry == nil || entry.v3 == nil || entry.v3.accept == nil || !entry.v3.responderConfirmed || interactiveTerminal(entry.view.State) || n.sessionExpiredLocked(entry, n.wallNow()) {
		n.interactiveMu.Unlock()
		return false
	}
	if entry.view.Direction == "initiator" {
		if entry.view.State != "session authenticated" {
			entry.view.State = "authenticated transport · proof pending"
		}
	} else if entry.view.State != "proof response sent · peer receipt unknown" {
		// A second authenticated connection can arrive after the responder has
		// already answered the session proof. Do not rewind that later proof
		// state when a concurrent/late dial reports transport authentication.
		entry.view.State = "authenticated transport · awaiting initiator proof"
	}
	entry.view.Transport = interactiveConnectedTransport(n, target.String())
	entry.view.UpdatedAt = n.wallNow()
	view := entry.view
	n.interactiveMu.Unlock()
	n.emitInteractive("interactive-v3-transport-authenticated", view, nil)
	return true
}

func (n *Node) interactiveV3ShouldInitiateProof(sessionID string) bool {
	n.interactiveMu.Lock()
	defer n.interactiveMu.Unlock()
	entry := n.interactiveSessions[sessionID]
	return entry != nil && entry.v3 != nil && entry.view.Direction == "initiator" && !interactiveTerminal(entry.view.State) && !n.sessionExpiredLocked(entry, n.wallNow())
}

func (n *Node) runInteractiveV3Proof(sessionID string, target peer.ID, ctx context.Context, cancel context.CancelFunc, stopCancel func() bool) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if len(n.host.Network().ConnsToPeer(target)) == 0 {
		return errors.New("session proof requires an already-authenticated connection; no dial was attempted")
	}
	n.interactiveMu.Lock()
	entry := n.interactiveSessions[sessionID]
	if entry == nil || entry.v3 == nil || entry.v3.invite == nil || entry.v3.accept == nil || !entry.v3.responderConfirmed || interactiveTerminal(entry.view.State) || n.sessionExpiredLocked(entry, n.wallNow()) {
		n.interactiveMu.Unlock()
		return errors.New("session proof has no active, confirmed v3 transcript")
	}
	original, answer := *entry.v3.invite, *entry.v3.accept
	if entry.view.PeerID != target.String() {
		n.interactiveMu.Unlock()
		return errors.New("session proof target differs from the selected Peer ID")
	}
	if entry.v3.outgoingProofs >= interactiveV3ProofsPerSession {
		n.interactiveMu.Unlock()
		return errors.New("per-session outbound proof limit reached")
	}
	entry.v3.outgoingProofs++
	n.interactiveMu.Unlock()
	request, err := invite.NewInteractiveSessionProofRequestV3(n.host.Peerstore().PrivKey(n.host.ID()), original, answer)
	if err != nil {
		return err
	}
	frame, err := invite.MarshalInteractiveProofRequestV3(request)
	if err != nil {
		return err
	}
	proofCtx, proofCancel := context.WithTimeout(ctx, invite.InteractiveSessionV3ProofLimit)
	defer proofCancel()
	noDialCtx := network.WithNoDial(proofCtx, "interactive v3 proof requires an existing connection")
	streamCtx := network.WithAllowLimitedConn(noDialCtx, "interactive v3 proof may use an authenticated relay circuit")
	stream, err := n.host.NewStream(streamCtx, target, invite.InteractiveSessionV3ProtocolID)
	if err != nil {
		return fmt.Errorf("open proof stream over existing authenticated connection: %w", err)
	}
	defer stream.Close()
	_ = stream.SetDeadline(time.Now().Add(invite.InteractiveSessionV3ProofLimit))
	if err := writeV3Frame(stream, frame, invite.InteractiveSessionV3ProofFrame); err != nil {
		return fmt.Errorf("write session proof request: %w", err)
	}
	responseFrame, err := readV3Frame(stream, invite.InteractiveSessionV3ProofFrame)
	if err != nil {
		return fmt.Errorf("read session proof response: %w", err)
	}
	response, err := invite.ParseInteractiveProofResponseV3(responseFrame)
	if err != nil {
		return err
	}
	if err := invite.VerifyInteractiveSessionProofResponseV3(response, request, target); err != nil {
		return err
	}
	n.interactiveMu.Lock()
	entry = n.interactiveSessions[sessionID]
	if entry == nil || entry.v3 == nil || entry.v3.transcript == "" || entry.v3.transcript != request.TranscriptHash || !entry.v3.responderConfirmed || interactiveTerminal(entry.view.State) || n.sessionExpiredLocked(entry, n.wallNow()) {
		n.interactiveMu.Unlock()
		return errors.New("v3 session ended before proof completion")
	}
	entry.view.State = "session authenticated"
	entry.view.LastError = ""
	entry.view.UpdatedAt = n.wallNow()
	entry.view.Transport = interactiveConnectedTransport(n, target.String())
	view := entry.view
	n.interactiveMu.Unlock()
	n.emitInteractive("interactive-v3-session-authenticated", view, nil)
	return nil
}

func (n *Node) handleInteractiveV3Proof(stream network.Stream) {
	defer stream.Close()
	n.interactiveMu.Lock()
	handlerSem := n.interactiveV3RuntimeLocked().handlerSem
	n.interactiveMu.Unlock()
	select {
	case handlerSem <- struct{}{}:
		defer func() { <-handlerSem }()
	default:
		n.emitInteractiveV3StreamError(stream, errors.New("interactive v3 stream handler capacity exhausted"))
		_ = stream.Reset()
		return
	}
	_ = stream.SetDeadline(time.Now().Add(invite.InteractiveSessionV3ProofLimit))
	frame, err := readV3Frame(stream, invite.InteractiveSessionV3MaxPayload)
	if err != nil {
		n.emitInteractiveV3StreamError(stream, fmt.Errorf("read bounded v3 frame: %w", err))
		_ = stream.Reset()
		return
	}
	request, err := invite.ParseInteractiveProofRequestV3(frame)
	if err != nil {
		update, updateErr := invite.ParseInteractiveCandidateUpdateV3(frame)
		if updateErr != nil {
			n.emitInteractiveV3StreamError(stream, errors.New("frame is neither a valid v3 proof request nor candidate update"))
			_ = stream.Reset()
			return
		}
		if _, updateErr = n.storeInteractiveCandidateUpdateV3(update, stream.Conn().RemotePeer().String()); updateErr != nil {
			n.emitInteractiveV3StreamError(stream, fmt.Errorf("reject candidate update: %w", updateErr))
			_ = stream.Reset()
		}
		return
	}
	remote := stream.Conn().RemotePeer()
	response, err := n.acceptInteractiveV3ProofRequest(request, frame, remote)
	if err != nil {
		n.emitInteractiveV3StreamError(stream, fmt.Errorf("reject session proof request: %w", err))
		_ = stream.Reset()
		return
	}
	encoded, err := invite.MarshalInteractiveProofResponseV3(response)
	if err != nil {
		n.emitInteractiveV3StreamError(stream, fmt.Errorf("encode session proof response: %w", err))
		_ = stream.Reset()
		return
	}
	if err := writeV3Frame(stream, encoded, invite.InteractiveSessionV3ProofFrame); err != nil {
		n.emitInteractiveV3StreamError(stream, fmt.Errorf("write session proof response: %w", err))
		_ = stream.Reset()
	}
}

func (n *Node) emitInteractiveV3StreamError(stream network.Stream, err error) {
	if n == nil || stream == nil || err == nil {
		return
	}
	var remote peer.ID
	if connection := stream.Conn(); connection != nil {
		remote = connection.RemotePeer()
	}
	n.emit(Event{Kind: "interactive-v3-stream-rejected", PeerID: remote, Connections: n.ConnectionCount(), Err: err})
}

func (n *Node) acceptInteractiveV3ProofRequest(request invite.InteractiveSessionProofRequestV3, raw []byte, remote peer.ID) (invite.InteractiveSessionProofResponseV3, error) {
	if n.ctx.Err() != nil {
		return invite.InteractiveSessionProofResponseV3{}, errors.New("node is shutting down")
	}
	digest := sha256.Sum256(raw)
	requestDigest := hex.EncodeToString(digest[:])
	n.interactiveMu.Lock()
	defer n.interactiveMu.Unlock()
	entry := n.interactiveSessions[request.SessionID]
	if entry == nil || entry.v3 == nil || entry.v3.invite == nil || entry.v3.accept == nil || !entry.v3.responderConfirmed || interactiveTerminal(entry.view.State) || n.sessionExpiredLocked(entry, n.wallNow()) {
		return invite.InteractiveSessionProofResponseV3{}, errors.New("no active v3 session state for proof")
	}
	if request.Requester != remote.String() || entry.view.PeerID != remote.String() {
		return invite.InteractiveSessionProofResponseV3{}, errors.New("proof stream Peer ID does not match the selected session participant")
	}
	if cached, ok := entry.v3.proofRequests[request.Nonce]; ok {
		if cached.requestDigest != requestDigest {
			return invite.InteractiveSessionProofResponseV3{}, errors.New("proof nonce was replayed with different signed bytes")
		}
		return cached.response, nil
	}
	if len(entry.v3.proofRequests) >= interactiveV3ProofsPerSession {
		return invite.InteractiveSessionProofResponseV3{}, errors.New("per-session proof request limit reached")
	}
	runtime := n.interactiveV3RuntimeLocked()
	elapsed := n.monotonicElapsed()
	for id, seenAt := range runtime.proofLast {
		if elapsed-seenAt > time.Minute {
			delete(runtime.proofLast, id)
		}
	}
	last, hasLast := runtime.proofLast[remote]
	if hasLast && elapsed-last < interactiveV3ProofPeerInterval {
		return invite.InteractiveSessionProofResponseV3{}, errors.New("proof request rate limit reached")
	}
	if !hasLast && len(runtime.proofLast) >= interactiveV3ProofPeers {
		return invite.InteractiveSessionProofResponseV3{}, errors.New("global proof request peer limit reached")
	}
	if err := invite.VerifyInteractiveSessionProofRequestV3(request, *entry.v3.invite, *entry.v3.accept, remote); err != nil {
		return invite.InteractiveSessionProofResponseV3{}, err
	}
	response, err := invite.NewInteractiveSessionProofResponseV3(n.host.Peerstore().PrivKey(n.host.ID()), request)
	if err != nil {
		return invite.InteractiveSessionProofResponseV3{}, err
	}
	entry.v3.proofRequests[request.Nonce] = interactiveV3ProofReplay{requestDigest: requestDigest, response: response}
	runtime.proofLast[remote] = elapsed
	if entry.view.State != "session authenticated" {
		entry.view.State = "proof response sent · peer receipt unknown"
		entry.view.UpdatedAt = n.wallNow()
	}
	return response, nil
}

func writeV3Frame(writer io.Writer, payload []byte, maximum int) error {
	if len(payload) == 0 || len(payload) > maximum {
		return errors.New("interactive v3 frame is empty or oversized")
	}
	var size [4]byte
	binary.BigEndian.PutUint32(size[:], uint32(len(payload)))
	if _, err := writer.Write(size[:]); err != nil {
		return err
	}
	_, err := writer.Write(payload)
	return err
}
func readV3Frame(reader io.Reader, maximum int) ([]byte, error) {
	var size [4]byte
	if _, err := io.ReadFull(reader, size[:]); err != nil {
		return nil, err
	}
	length := binary.BigEndian.Uint32(size[:])
	if length == 0 || length > uint32(maximum) {
		return nil, errors.New("interactive v3 frame length exceeds bound")
	}
	result := make([]byte, int(length))
	if _, err := io.ReadFull(reader, result); err != nil {
		return nil, err
	}
	return result, nil
}

func (n *Node) finishV3(sessionID, state string, cause error) {
	n.interactiveMu.Lock()
	entry := n.interactiveSessions[sessionID]
	if entry == nil || entry.v3 == nil {
		n.interactiveMu.Unlock()
		return
	}
	if interactiveTerminal(entry.view.State) || entry.view.State == "waiting for fresh local candidates" || entry.view.State == "candidate update awaiting local consent" {
		n.interactiveMu.Unlock()
		return
	}
	entry.view.State = state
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
		n.emitInteractive("interactive-v3-connectivity-failed", view, cause)
	} else {
		n.emitInteractive("interactive-v3-state-changed", view, nil)
	}
}

func (n *Node) wallNow() time.Time {
	if n != nil && n.clock != nil {
		return n.clock.Point().Wall
	}
	return time.Now()
}

// InteractiveV3Compatibility checks that a received version-3 message is
// dispatched only to the exact v3 core contract; legacy parsing remains
// untouched and no failed v3 message falls back to v1/v2.
