package node

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peer"
	ma "github.com/multiformats/go-multiaddr"
	"github.com/pornaul/pornaul/internal/invite"
)

const interactiveCandidateDeadlineLimit = 64

type interactiveWaitReason string

const (
	interactiveWaitDelayElapsed    interactiveWaitReason = "delay_elapsed"
	interactiveWaitPeerConnected   interactiveWaitReason = "authenticated_peer_connected"
	interactiveWaitContextDeadline interactiveWaitReason = "context_deadline"
	interactiveWaitCancelled       interactiveWaitReason = "cancelled"
)

// monotonicElapsed is process-local and must never be serialized. Production
// nodes get it from the same injectable source used by NetworkClock.
func (n *Node) monotonicElapsed() time.Duration {
	if n != nil && n.clock != nil {
		return n.clock.Point().Elapsed
	}
	// Partial test fixtures may not initialize NetworkClock. They still get a
	// monotonic process duration from time.Now's monotonic component.
	return time.Since(monotonicFallbackOrigin)
}

var monotonicFallbackOrigin = time.Now()

func monotonicDeadline(nowWall time.Time, nowElapsed time.Duration, expires time.Time, maximum time.Duration) (time.Duration, bool) {
	if nowWall.IsZero() || expires.IsZero() {
		return 0, false
	}
	remaining := expires.Sub(nowWall)
	if remaining <= 0 {
		return 0, false
	}
	if maximum > 0 && remaining > maximum {
		remaining = maximum
	}
	return nowElapsed + remaining, true
}

func interactiveV3CheckWindow(nowElapsed, sessionDeadlineElapsed time.Duration) time.Duration {
	remaining := sessionDeadlineElapsed - nowElapsed
	if remaining <= 0 {
		return 0
	}
	return min(invite.InteractiveSessionV3CheckWindow, remaining)
}

// boundedInteractiveRetryDelay preserves one full timeout for every remaining
// direct attempt. It spends only the slack left in the monotonic direct window.
func boundedInteractiveRetryDelay(requested, directRemaining time.Duration, attemptsRemaining int, dialTimeout time.Duration) time.Duration {
	if requested <= 0 || directRemaining <= 0 || attemptsRemaining <= 0 || dialTimeout <= 0 {
		return 0
	}
	slack := directRemaining - time.Duration(attemptsRemaining)*dialTimeout
	if slack <= 0 {
		return 0
	}
	perAttempt := slack / time.Duration(attemptsRemaining)
	return min(requested, perAttempt)
}

// waitInteractiveForPeerOrDelay waits without holding the dial semaphore. A
// matching ConnectedF is emitted only after libp2p authenticates the Peer ID.
func (n *Node) waitInteractiveForPeerOrDelay(ctx context.Context, target peer.ID, duration time.Duration) (interactiveWaitReason, error) {
	if n == nil || n.host == nil || target == "" || target == n.host.ID() {
		return "", errors.New("a running node and remote peer are required")
	}
	if ctx == nil {
		return "", errors.New("interactive wait context is required")
	}
	if n.Connected(target) {
		return interactiveWaitPeerConnected, nil
	}
	if duration <= 0 {
		return interactiveWaitDelayElapsed, nil
	}
	connected := make(chan struct{}, 1)
	notifier := &network.NotifyBundle{ConnectedF: func(_ network.Network, conn network.Conn) {
		if conn.RemotePeer() == target {
			select {
			case connected <- struct{}{}:
			default:
			}
		}
	}}
	n.host.Network().Notify(notifier)
	defer n.host.Network().StopNotify(notifier)
	if n.Connected(target) {
		return interactiveWaitPeerConnected, nil
	}
	timer := time.NewTimer(duration)
	defer timer.Stop()
	select {
	case <-connected:
		return interactiveWaitPeerConnected, nil
	case <-timer.C:
		if n.Connected(target) {
			return interactiveWaitPeerConnected, nil
		}
		return interactiveWaitDelayElapsed, nil
	case <-ctx.Done():
		if n.Connected(target) {
			return interactiveWaitPeerConnected, nil
		}
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return interactiveWaitContextDeadline, ctx.Err()
		}
		return interactiveWaitCancelled, ctx.Err()
	}
}

// contextUntilInteractivePeerConnection cancels one bounded coordination
// attempt once the target Peer ID has authenticated a connection. The caller
// still completes the v4 session proof before reporting success.
func (n *Node) contextUntilInteractivePeerConnection(parent context.Context, target peer.ID) (context.Context, func()) {
	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel := context.WithCancel(parent)
	if n == nil || n.host == nil || target == "" || target == n.host.ID() {
		return ctx, cancel
	}
	notifier := &network.NotifyBundle{ConnectedF: func(_ network.Network, conn network.Conn) {
		if conn.RemotePeer() == target {
			cancel()
		}
	}}
	n.host.Network().Notify(notifier)
	if n.Connected(target) {
		cancel()
	}
	return ctx, func() {
		n.host.Network().StopNotify(notifier)
		cancel()
	}
}

func (n *Node) invitationTimeError(err error) error {
	if err == nil || n == nil || n.clock == nil {
		return err
	}
	if invite.IsTemporalError(err) {
		n.sampleClock()
	}
	if errors.Is(err, invite.ErrClockUncertain) {
		return err
	}
	if n.clock.Snapshot().Status == "uncertain" && invite.IsTemporalError(err) {
		return fmt.Errorf("%w after a detected clock jump; signed expiry checks were kept strict: %w", invite.ErrClockUncertain, err)
	}
	return err
}

func (n *Node) initializeInteractiveDeadlinesLocked(entry *interactiveSessionEntry, now time.Time) {
	if entry == nil {
		return
	}
	elapsed := n.monotonicElapsed()
	if !entry.localExpirySet {
		maximum := invite.InteractiveSessionLifetime
		if entry.inviteV2 != nil || entry.acceptV2 != nil || entry.view.ProtocolVersion == invite.InteractiveSessionV2Schema {
			maximum = invite.InteractiveSessionV2MaxLifetime
		}
		deadline, ok := monotonicDeadline(now, elapsed, entry.view.ExpiresAt, maximum)
		if ok {
			entry.localExpiryElapsed = deadline
		} else {
			entry.localExpiryElapsed = elapsed
		}
		entry.localExpirySet = true
	}
	if entry.candidateExpiryElapsed == nil {
		entry.candidateExpiryElapsed = make(map[string]time.Duration)
	}
	for _, state := range interactiveEntryCandidateStates(entry) {
		n.anchorInteractiveCandidatesLocked(entry, state, now)
	}
}

func interactiveEntryCandidateStates(entry *interactiveSessionEntry) []invite.InteractiveCandidateState {
	if entry == nil {
		return nil
	}
	var states []invite.InteractiveCandidateState
	if entry.invite.SessionID != "" {
		states = append(states, entry.invite.State)
	}
	if entry.accept != nil {
		states = append(states, entry.accept.State)
	}
	if entry.confirm != nil {
		states = append(states, entry.confirm.Invite.State, entry.confirm.Accept.State)
	}
	if entry.inviteV2 != nil {
		states = append(states, entry.inviteV2.State)
	}
	if entry.acceptV2 != nil {
		states = append(states, entry.acceptV2.State)
	}
	if entry.localV2State != nil {
		states = append(states, *entry.localV2State)
	}
	if entry.remoteV2State != nil {
		states = append(states, *entry.remoteV2State)
	}
	return states
}

func interactiveCandidateDeadlineKey(statePeer string, candidate invite.InviteCandidate) string {
	// The observation identity deliberately excludes expiry. Re-signing the
	// same endpoint/observation with a later expiry cannot renew its local TTL.
	return fmt.Sprintf("%s\x00%s\x00%d", statePeer, candidate.Multiaddr, candidate.ObservedAt)
}

func (n *Node) anchorInteractiveCandidatesLocked(entry *interactiveSessionEntry, state invite.InteractiveCandidateState, now time.Time) {
	if entry == nil {
		return
	}
	if entry.candidateExpiryElapsed == nil {
		entry.candidateExpiryElapsed = make(map[string]time.Duration)
	}
	elapsed := n.monotonicElapsed()
	for _, candidate := range state.Candidates {
		key := interactiveCandidateDeadlineKey(state.PeerID, candidate)
		deadline, ok := monotonicDeadline(now, elapsed, time.UnixMilli(candidate.ExpiresAt), invite.AdvancedCandidateMaxAge)
		if !ok {
			continue
		}
		if sessionDeadline := entry.localExpiryElapsed; entry.localExpirySet && deadline > sessionDeadline {
			deadline = sessionDeadline
		}
		if previous, exists := entry.candidateExpiryElapsed[key]; exists {
			if deadline > previous {
				deadline = previous
			}
		} else if len(entry.candidateExpiryElapsed) >= interactiveCandidateDeadlineLimit {
			for oldKey, oldDeadline := range entry.candidateExpiryElapsed {
				if oldDeadline <= elapsed {
					delete(entry.candidateExpiryElapsed, oldKey)
				}
			}
			if len(entry.candidateExpiryElapsed) >= interactiveCandidateDeadlineLimit {
				continue
			}
		}
		entry.candidateExpiryElapsed[key] = deadline
	}
}

func (n *Node) sessionExpiredLocked(entry *interactiveSessionEntry, now time.Time) bool {
	if entry == nil {
		return true
	}
	if entry.v5 != nil && isInteractiveV61OrV7(entry.v5.inviteV6Protocol) && entry.v5.v6ParentExpiryElapsed > 0 {
		elapsed := n.monotonicElapsed()
		if elapsed < entry.v5.v6ParentExpiryElapsed {
			return false
		}
		// Only an attempt started while the signed parent Invite was valid may
		// finish inside its original bounded connection window.
		return !entry.v5.v6AttemptActive || elapsed >= entry.v5.v6AttemptDeadline
	}
	if !entry.localExpirySet {
		return !now.Before(entry.view.ExpiresAt)
	}
	return n.monotonicElapsed() >= entry.localExpiryElapsed
}

func (n *Node) sessionViewLocked(entry *interactiveSessionEntry, now time.Time) invite.InteractiveSession {
	view := entry.view
	if entry.v4 != nil {
		switch {
		case view.Direction == "responder" && entry.v4.responderConfirmed:
			view.AuthorizationState = "invite consent confirmed locally"
		case view.Direction == "responder":
			view.AuthorizationState = "awaiting local invite consent"
		case view.Direction == "initiator" && entry.v4.responderConfirmed:
			view.AuthorizationState = "responder Peer ID confirmed locally"
		case view.Direction == "initiator":
			view.AuthorizationState = "awaiting responder Peer ID confirmation"
		}
		if entry.v4.proofState != "" {
			view.ProofState = entry.v4.proofState
		}
	}
	if entry.v5 != nil && entry.v5.inviteV6Protocol == invite.InteractiveSessionV7ProtocolID {
		view.ProtocolVersion = invite.InteractiveSessionV7Schema
	}
	view.ChecksRunning = entry.v3 != nil && entry.v3.checksRunning || entry.v4 != nil && entry.v4.checksRunning
	var strategyTrace strings.Builder
	for index, observation := range entry.connectivityStrategies {
		if index > 0 {
			strategyTrace.WriteByte(';')
		}
		_, _ = fmt.Fprintf(&strategyTrace, "%s|%s|%d", observation.name, observation.outcome, observation.elapsed.Milliseconds())
	}
	view.ConnectivityStrategyTrace = strategyTrace.String()
	elapsed := n.monotonicElapsed()
	if entry.v5 != nil && isInteractiveV61OrV7(entry.v5.inviteV6Protocol) && !entry.v5.v6ParentExpiresAt.IsZero() {
		view.ExpiresAt = entry.v5.v6ParentExpiresAt
	} else if entry.localExpirySet {
		remaining := entry.localExpiryElapsed - elapsed
		if remaining < 0 {
			remaining = 0
		}
		view.ExpiresAt = now.Add(remaining)
	}
	var candidateRemaining time.Duration
	for _, deadline := range entry.candidateExpiryElapsed {
		remaining := deadline - elapsed
		if remaining > candidateRemaining {
			candidateRemaining = remaining
		}
	}
	if candidateRemaining > 0 {
		view.CandidateFreshUntil = now.Add(candidateRemaining)
	} else {
		view.CandidateFreshUntil = now
	}
	return view
}

func (n *Node) sessionCandidatesHaveMinTTL(id string, state invite.InteractiveCandidateState, minimum time.Duration) bool {
	n.interactiveMu.Lock()
	defer n.interactiveMu.Unlock()
	entry := n.interactiveSessions[id]
	if entry == nil {
		return false
	}
	elapsed := n.monotonicElapsed()
	for _, candidate := range state.Candidates {
		if deadline, ok := entry.candidateExpiryElapsed[interactiveCandidateDeadlineKey(state.PeerID, candidate)]; ok && deadline > elapsed && deadline-elapsed >= minimum {
			return true
		}
	}
	return false
}

func (n *Node) interactiveAddressesForSession(id string, state invite.InteractiveCandidateState, target peer.ID) (direct, relay []ma.Multiaddr) {
	n.interactiveMu.Lock()
	entry := n.interactiveSessions[id]
	if entry == nil {
		n.interactiveMu.Unlock()
		return nil, nil
	}
	elapsed := n.monotonicElapsed()
	filtered := filteredSessionCandidates(entry, state, elapsed)
	n.interactiveMu.Unlock()
	return interactiveAddressesUnexpired(filtered, target)
}

func (n *Node) sessionHasCandidateWindowLocked(entry *interactiveSessionEntry, state invite.InteractiveCandidateState, minimum time.Duration) bool {
	if entry == nil {
		return false
	}
	elapsed := n.monotonicElapsed()
	for _, candidate := range state.Candidates {
		if deadline, ok := entry.candidateExpiryElapsed[interactiveCandidateDeadlineKey(state.PeerID, candidate)]; ok && deadline > elapsed && deadline-elapsed >= minimum {
			return true
		}
	}
	return false
}

func filteredSessionCandidates(entry *interactiveSessionEntry, state invite.InteractiveCandidateState, elapsed time.Duration) invite.InteractiveCandidateState {
	filtered := state
	filtered.Candidates = make([]invite.InviteCandidate, 0, len(state.Candidates))
	if entry == nil {
		return filtered
	}
	for _, candidate := range state.Candidates {
		if deadline, ok := entry.candidateExpiryElapsed[interactiveCandidateDeadlineKey(state.PeerID, candidate)]; ok && deadline > elapsed {
			filtered.Candidates = append(filtered.Candidates, candidate)
		}
	}
	return filtered
}
