package node

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/libp2p/go-libp2p/core/peer"
	ma "github.com/multiformats/go-multiaddr"
	"github.com/pornaul/pornaul/internal/invite"
)

const lateRelayCollectionLimit = 12 * time.Second

// wakeLateRelayRecovery coalesces AutoRelay address changes. Reservation
// events are state notifications, not permission to restart arbitrary or
// completed Invite sessions.
func (n *Node) wakeLateRelayRecovery() {
	if n == nil || n.lateRelayRecoveryWake == nil {
		return
	}
	select {
	case n.lateRelayRecoveryWake <- struct{}{}:
	default:
	}
}

func (n *Node) runLateRelayRecovery() {
	defer n.workers.Done()
	for {
		select {
		case <-n.ctx.Done():
			return
		case <-n.lateRelayRecoveryWake:
			n.recoverLateRelayCandidates()
		}
	}
}

func (n *Node) recoverLateRelayCandidates() {
	if n == nil || n.ctx.Err() != nil || !n.relayEventsReady.Load() || !n.relayStateObserved.Load() {
		return
	}
	n.relayMu.RLock()
	active := len(n.usedRelays)
	n.relayMu.RUnlock()
	if active == 0 {
		return
	}
	ids := n.lateRelayRecoverySessionIDs()
	for _, id := range ids {
		if n.ctx.Err() != nil {
			return
		}
		n.recoverLateRelayCandidate(id)
	}
}

func (n *Node) lateRelayRecoverySessionIDs() []string {
	n.interactiveMu.Lock()
	defer n.interactiveMu.Unlock()
	ids := make([]string, 0)
	for id, entry := range n.interactiveSessions {
		if entry == nil || entry.v4 == nil || entry.v5 == nil ||
			entry.v5.inviteV6Protocol != invite.InteractiveSessionV7ProtocolID ||
			!interactiveV7LateRelaySessionActive(entry, n.monotonicElapsed()) ||
			n.sessionExpiredLocked(entry, n.wallNow()) ||
			entry.v5.v7RelayRecoveryInFlight {
			continue
		}
		ids = append(ids, id)
	}
	slices.Sort(ids)
	return ids
}

func interactiveV7LateRelaySessionActive(entry *interactiveSessionEntry, elapsed time.Duration) bool {
	if entry == nil || entry.v4 == nil || entry.v5 == nil ||
		(entry.view.Direction != "initiator" && entry.view.Direction != "responder") ||
		interactiveV4SessionTerminal(entry.view.State) || entry.view.State == "waiting for fresh candidates" ||
		!entry.v4.checksRunning || !entry.v4.checkDeadlineSet || elapsed >= entry.v4.checkDeadlineElapsed ||
		entry.v4.proofResponseWritesPending > 0 || entry.v4.proofResponseSent ||
		entry.v5.v7Phase == "authenticated" || entry.v5.v7Phase == "proof-response-sent" {
		return false
	}
	return true
}

// interactiveV7LateRelaySessionPaused accepts the single-worker state after
// pauseInteractiveV7Planner has completed. The reservation refresh must run
// only while the original attempt deadline is live and before proof or a
// terminal transition, but the canceled worker itself must no longer be
// marked as running before a signed CandidateRevision can be created.
func interactiveV7LateRelaySessionPaused(entry *interactiveSessionEntry, elapsed time.Duration) bool {
	if entry == nil || entry.v4 == nil || entry.v5 == nil || entry.view.Direction != "initiator" ||
		interactiveV4SessionTerminal(entry.view.State) || entry.view.State == "waiting for fresh candidates" ||
		entry.v4.checksRunning || !entry.v4.checkDeadlineSet || elapsed >= entry.v4.checkDeadlineElapsed ||
		entry.v4.proofResponseWritesPending > 0 || entry.v4.proofResponseSent ||
		entry.v5.v7Phase == "authenticated" || entry.v5.v7Phase == "proof-response-sent" {
		return false
	}
	return entry.v5.v7Phase == "attempt started" || entry.v5.v7Phase == "connecting"
}

func (n *Node) recoverLateRelayCandidate(sessionID string) {
	n.interactiveMu.Lock()
	entry := n.interactiveSessions[sessionID]
	if entry == nil || entry.v4 == nil || entry.v5 == nil ||
		entry.v5.inviteV6Protocol != invite.InteractiveSessionV7ProtocolID ||
		!interactiveV7LateRelaySessionActive(entry, n.monotonicElapsed()) ||
		n.sessionExpiredLocked(entry, n.wallNow()) ||
		entry.v5.v7RelayRecoveryInFlight {
		n.interactiveMu.Unlock()
		n.recordInteractiveV7LateRelayRecovery(sessionID, "skipped", "session-not-active", 0, 0)
		return
	}
	target, err := peer.Decode(entry.view.PeerID)
	if err != nil {
		n.interactiveMu.Unlock()
		n.recordInteractiveV7LateRelayRecovery(sessionID, "skipped", "target-identity-invalid", 0, 0)
		return
	}
	remaining := entry.v4.checkDeadlineElapsed - n.monotonicElapsed()
	if remaining <= 0 {
		n.interactiveMu.Unlock()
		n.recordInteractiveV7LateRelayRecovery(sessionID, "skipped", "active-window-expired", 0, 0)
		return
	}
	baseline := entry.v5.v7LocalRelayFingerprint
	direction := entry.view.Direction
	entry.v5.v7RelayRecoveryInFlight = true
	n.interactiveMu.Unlock()
	defer n.clearLateRelayRecoveryInFlight(sessionID)

	if n.Connected(target) {
		n.recordInteractiveV7LateRelayRecovery(sessionID, "skipped", "target-already-connected", 0, 0)
		return
	}
	collectionWindow := min(lateRelayCollectionLimit, remaining)
	ctx, cancel := context.WithTimeout(n.ctx, collectionWindow)
	defer cancel()
	state, deadlines, collectErr := n.localInteractiveCandidateStateV3(ctx)
	if collectErr != nil || ctx.Err() != nil {
		reason := "candidate-collection-failed"
		if ctx.Err() != nil {
			reason = "candidate-collection-window-ended"
		}
		n.recordInteractiveV7LateRelayRecovery(sessionID, "skipped", reason, 0, 0)
		return
	}
	relayCandidateCount := interactiveV7SignedRelayCandidateCount(state)
	fingerprint := interactiveV7RelayCandidateFingerprint(state)
	if fingerprint == "" {
		n.recordInteractiveV7LateRelayRecovery(sessionID, "skipped", "no-eligible-relay-candidate", 0, state.NetworkGeneration)
		return
	}
	if fingerprint == baseline {
		n.recordInteractiveV7LateRelayRecovery(sessionID, "skipped", "relay-candidate-unchanged", relayCandidateCount, state.NetworkGeneration)
		return
	}
	if !interactiveV7RelayCandidateFresh(state, deadlines, n.monotonicElapsed()) {
		n.recordInteractiveV7LateRelayRecovery(sessionID, "skipped", "relay-candidate-freshness-insufficient", relayCandidateCount, state.NetworkGeneration)
		return
	}
	currentGeneration := n.currentNetworkGeneration(n.wallNow())
	if currentGeneration == 0 || state.NetworkGeneration != currentGeneration ||
		n.interactiveV7LocalGeneration(sessionID) != currentGeneration {
		n.recordInteractiveV7LateRelayRecovery(sessionID, "skipped", "network-generation-mismatch", relayCandidateCount, state.NetworkGeneration)
		return
	}

	if direction == "responder" {
		n.markLateRelayCandidateNeedsInvite(sessionID, target, fingerprint, state.NetworkGeneration)
		n.recordInteractiveV7LateRelayRecovery(sessionID, "deferred", "responder-needs-new-signed-invite", relayCandidateCount, state.NetworkGeneration)
		return
	}

	paused, pauseErr := n.pauseInteractiveV7Planner(sessionID)
	if pauseErr != nil || !paused {
		n.recordInteractiveV7LateRelayRecovery(sessionID, "skipped", "planner-pause-failed", relayCandidateCount, state.NetworkGeneration)
		return
	}
	if n.Connected(target) {
		n.recordInteractiveV7LateRelayRecovery(sessionID, "skipped", "target-connected-during-pause", relayCandidateCount, state.NetworkGeneration)
		n.resumeLateRelayPlanner(sessionID)
		return
	}
	if n.currentNetworkGeneration(n.wallNow()) != state.NetworkGeneration ||
		n.interactiveV7LocalGeneration(sessionID) != state.NetworkGeneration {
		n.recordInteractiveV7LateRelayRecovery(sessionID, "skipped", "network-generation-changed-during-pause", relayCandidateCount, state.NetworkGeneration)
		n.resumeLateRelayPlanner(sessionID)
		return
	}
	if !n.lateRelaySessionStillEligible(sessionID, target, baseline, fingerprint) {
		n.recordInteractiveV7LateRelayRecovery(sessionID, "skipped", "session-changed-during-pause", relayCandidateCount, state.NetworkGeneration)
		n.resumeLateRelayPlanner(sessionID)
		return
	}
	if err := n.expireInteractiveV5ICEForRefresh(sessionID); err != nil {
		n.recordInteractiveV7LateRelayRecovery(sessionID, "skipped", "ice-refresh-failed", relayCandidateCount, state.NetworkGeneration)
		n.resumeLateRelayPlanner(sessionID)
		return
	}
	_, view, err := n.createInteractiveV7Revision(ctx, sessionID, state, deadlines, invite.InteractiveICEParametersV5{})
	if err != nil {
		n.recordInteractiveV7LateRelayRecovery(sessionID, "skipped", "signed-revision-creation-failed", relayCandidateCount, state.NetworkGeneration)
		if n.lateRelayRevisionUnchanged(sessionID, baseline) {
			n.resumeLateRelayPlanner(sessionID)
		}
		return
	}
	n.markLateRelayRevisionReady(sessionID, view, fingerprint, state.NetworkGeneration)
	n.recordInteractiveV7LateRelayRecovery(sessionID, "signed", "out-of-band-transfer-required", relayCandidateCount, state.NetworkGeneration)
}

func interactiveV7RelayCandidateFresh(state invite.InteractiveCandidateStateV3, deadlines map[string]time.Duration, nowElapsed time.Duration) bool {
	minimum := interactiveCandidateMinTTL
	for _, candidate := range state.Candidates {
		if candidate.Transport == "relay-v2" && candidate.Source == "relay-reservation" &&
			candidate.Claim == "active-relay-unverified" && candidate.FreshnessTTLMillis > 0 &&
			deadlines[candidate.ObservationID]-nowElapsed >= minimum &&
			state.NetworkGeneration != 0 && candidate.NetworkGeneration == state.NetworkGeneration {
			return true
		}
	}
	return false
}

func (n *Node) clearLateRelayRecoveryInFlight(sessionID string) {
	n.interactiveMu.Lock()
	if entry := n.interactiveSessions[sessionID]; entry != nil && entry.v5 != nil {
		entry.v5.v7RelayRecoveryInFlight = false
	}
	n.interactiveMu.Unlock()
}

func (n *Node) lateRelaySessionStillEligible(sessionID string, target peer.ID, baseline, fingerprint string) bool {
	n.interactiveMu.Lock()
	defer n.interactiveMu.Unlock()
	entry := n.interactiveSessions[sessionID]
	return entry != nil && entry.v4 != nil && entry.v5 != nil &&
		entry.v5.v7LocalRelayFingerprint == baseline && fingerprint != baseline &&
		interactiveV7LateRelaySessionPaused(entry, n.monotonicElapsed()) &&
		!n.sessionExpiredLocked(entry, n.wallNow()) && !n.Connected(target)
}

func (n *Node) interactiveV7LocalGeneration(sessionID string) uint64 {
	n.interactiveMu.Lock()
	defer n.interactiveMu.Unlock()
	entry := n.interactiveSessions[sessionID]
	if entry == nil || entry.v4 == nil {
		return 0
	}
	if entry.v4.candidateOverrides != nil {
		if local, ok := entry.v4.candidateOverrides[n.host.ID().String()]; ok {
			return local.NetworkGeneration
		}
	}
	if entry.view.Direction == "initiator" && entry.v4.invite != nil {
		return entry.v4.invite.State.NetworkGeneration
	}
	if entry.view.Direction == "responder" && entry.v4.accept != nil {
		return entry.v4.accept.State.NetworkGeneration
	}
	return 0
}

func (n *Node) lateRelayRevisionUnchanged(sessionID, baseline string) bool {
	n.interactiveMu.Lock()
	defer n.interactiveMu.Unlock()
	entry := n.interactiveSessions[sessionID]
	return entry != nil && entry.v4 != nil && entry.v5 != nil && entry.v5.v7LocalRelayFingerprint == baseline &&
		interactiveV7LateRelaySessionActive(entry, n.monotonicElapsed()) && !n.sessionExpiredLocked(entry, n.wallNow())
}

func (n *Node) markLateRelayCandidateNeedsInvite(sessionID string, target peer.ID, fingerprint string, generation uint64) {
	if generation == 0 || n.currentNetworkGeneration(n.wallNow()) != generation {
		return
	}
	n.interactiveMu.Lock()
	entry := n.interactiveSessions[sessionID]
	if entry == nil || entry.v4 == nil || entry.v5 == nil || entry.view.Direction != "responder" ||
		!interactiveV7LateRelaySessionActive(entry, n.monotonicElapsed()) || n.sessionExpiredLocked(entry, n.wallNow()) ||
		entry.v5.v7LocalRelayFingerprint == fingerprint || n.Connected(target) {
		n.interactiveMu.Unlock()
		return
	}
	entry.view.RelayCandidateRefreshStatus = "active reservation ready · v7 responder cannot initiate a candidate revision; a new signed Invite is required"
	entry.view.UpdatedAt = n.wallNow()
	view := n.sessionViewLocked(entry, n.wallNow())
	n.interactiveMu.Unlock()
	n.emitInteractive("interactive-v7-late-relay-candidate-needs-invite", view, nil)
}

func (n *Node) markLateRelayRevisionReady(sessionID string, view invite.InteractiveSession, fingerprint string, generation uint64) {
	if generation == 0 || n.currentNetworkGeneration(n.wallNow()) != generation {
		return
	}
	n.interactiveMu.Lock()
	entry := n.interactiveSessions[sessionID]
	if entry == nil || entry.v4 == nil || entry.v5 == nil || entry.view.Direction != "initiator" ||
		entry.v5.v7LocalRelayFingerprint != fingerprint || entry.v5.v7UpdateURI == "" ||
		!interactiveV7LateRelaySessionActive(entry, n.monotonicElapsed()) || n.sessionExpiredLocked(entry, n.wallNow()) ||
		n.Connected(lateRelayPeerID(entry.view.PeerID)) {
		n.interactiveMu.Unlock()
		return
	}
	entry.v5.v7RelayRefreshPending = true
	entry.view.RelayCandidateRefreshStatus = "signed candidate revision ready · transfer required"
	entry.view.UpdatedAt = n.wallNow()
	view = n.sessionViewLocked(entry, n.wallNow())
	n.interactiveMu.Unlock()
	n.emitInteractive("interactive-v7-late-relay-revision-ready", view, nil)
}

func (n *Node) resumeLateRelayPlanner(sessionID string) {
	n.interactiveMu.Lock()
	entry := n.interactiveSessions[sessionID]
	if entry == nil || entry.v4 == nil || entry.v5 == nil || entry.v4.checksRunning ||
		entry.v4.proofResponseWritesPending > 0 || entry.v4.proofResponseSent ||
		!entry.v4.checkDeadlineSet || n.monotonicElapsed() >= entry.v4.checkDeadlineElapsed ||
		n.sessionExpiredLocked(entry, n.wallNow()) || n.Connected(lateRelayPeerID(entry.view.PeerID)) {
		n.interactiveMu.Unlock()
		return
	}
	entry.v5.v7Phase = "connecting"
	entry.v5.v6AttemptActive = true
	entry.v4.manualDeadlineElapsed = entry.v4.checkDeadlineElapsed
	entry.view.State = "existing v7 Genesis resumed after candidate refresh check"
	entry.view.UpdatedAt = n.wallNow()
	n.interactiveMu.Unlock()
	_ = n.startInteractiveV4Checks(sessionID)
}

func lateRelayPeerID(raw string) peer.ID {
	id, _ := peer.Decode(raw)
	return id
}

// PendingInteractiveV7RelayRevision exposes only the locally generated,
// transcript-bound update that the TUI has been told still needs OOB delivery.
func (n *Node) PendingInteractiveV7RelayRevision(sessionID string) (string, error) {
	if n == nil || n.host == nil {
		return "", errors.New("no active v7 Relay candidate revision is waiting for transfer")
	}
	n.interactiveMu.Lock()
	entry := n.interactiveSessions[sessionID]
	if entry == nil || entry.v4 == nil || entry.v5 == nil || entry.view.Direction != "initiator" ||
		!entry.v5.v7RelayRefreshPending || entry.v5.v7UpdateURI == "" ||
		interactiveV4SessionTerminal(entry.view.State) || n.sessionExpiredLocked(entry, n.wallNow()) ||
		!entry.v4.checkDeadlineSet || n.monotonicElapsed() >= entry.v4.checkDeadlineElapsed ||
		entry.v4.proofResponseWritesPending > 0 || entry.v4.proofResponseSent {
		n.interactiveMu.Unlock()
		return "", errors.New("no active v7 Relay candidate revision is waiting for transfer")
	}
	uri, inviteURI, acceptURI := entry.v5.v7UpdateURI, entry.v5.v7InviteURI, entry.v5.v7AcceptURI
	revision, peerID := entry.v5.v7LocalRevision, entry.view.PeerID
	baseline := entry.v5.v7LocalRelayFingerprint
	n.interactiveMu.Unlock()
	target, targetErr := peer.Decode(peerID)
	if targetErr == nil && n.Connected(target) {
		n.clearPendingInteractiveV7RelayRevision(sessionID)
		return "", errors.New("the v7 peer is already connected; no Relay candidate transfer is needed")
	}
	if revision == 0 {
		n.clearPendingInteractiveV7RelayRevision(sessionID)
		return "", errors.New("the pending v7 Relay candidate revision has no valid sequence")
	}
	update, err := invite.ParseInteractiveCandidateRevisionV7URI(uri, inviteURI, acceptURI, n.host.ID(), revision-1)
	if err != nil || interactiveV7RelayCandidateFingerprint(update.State) != baseline {
		n.clearPendingInteractiveV7RelayRevision(sessionID)
		return "", errors.New("the pending signed Relay candidate revision could not be revalidated")
	}
	if _, err := invite.InteractiveV7SnapshotFreshnessAt(update.Sender, sessionID, update.State,
		update.ICE, update.Predictions, update.Profile, n.wallNow()); err != nil ||
		update.State.NetworkGeneration == 0 || update.State.NetworkGeneration != n.currentNetworkGeneration(n.wallNow()) {
		n.clearPendingInteractiveV7RelayRevision(sessionID)
		return "", errors.New("the signed Relay candidate revision expired before transfer")
	}
	current, advertised, confirmed, eligible := n.currentRelayInviteAddresses()
	if !interactiveV7HasCurrentRelayAddress(update.State, current, advertised, confirmed, eligible) {
		n.clearPendingInteractiveV7RelayRevision(sessionID)
		return "", errors.New("the active Relay reservation no longer matches the signed candidate")
	}
	n.interactiveMu.Lock()
	defer n.interactiveMu.Unlock()
	entry = n.interactiveSessions[sessionID]
	if entry == nil || entry.v4 == nil || entry.v5 == nil || !entry.v5.v7RelayRefreshPending || entry.v5.v7UpdateURI != uri ||
		interactiveV4SessionTerminal(entry.view.State) || n.sessionExpiredLocked(entry, n.wallNow()) ||
		!entry.v4.checkDeadlineSet || n.monotonicElapsed() >= entry.v4.checkDeadlineElapsed ||
		entry.v4.proofResponseWritesPending > 0 || entry.v4.proofResponseSent {
		return "", errors.New("no active v7 Relay candidate revision is waiting for transfer")
	}
	return uri, nil
}

func interactiveV7HasCurrentRelayAddress(state invite.InteractiveCandidateStateV3,
	current []ma.Multiaddr, advertised, confirmed, policyAccepted int) bool {
	if advertised == 0 || confirmed == 0 || policyAccepted == 0 {
		return false
	}
	currentSet := make(map[string]struct{}, len(current))
	for _, address := range current {
		if address != nil {
			base := address
			if stripped, _ := peer.SplitAddr(address); interactiveV7AddressOwnerMatches(address, state.PeerID) && stripped != nil {
				base = stripped
			}
			currentSet[base.String()] = struct{}{}
		}
	}
	for _, candidate := range state.Candidates {
		if candidate.Transport != "relay-v2" || candidate.Source != "relay-reservation" ||
			candidate.Claim != "active-relay-unverified" || candidate.NetworkGeneration != state.NetworkGeneration {
			continue
		}
		address, err := ma.NewMultiaddr(candidate.Multiaddr)
		if err != nil {
			continue
		}
		base, _ := peer.SplitAddr(address)
		if base == nil || !interactiveV7AddressOwnerMatches(address, state.PeerID) {
			continue
		}
		if _, ok := currentSet[base.String()]; ok {
			return true
		}
	}
	return false
}

func (n *Node) clearPendingInteractiveV7RelayRevision(sessionID string) {
	n.interactiveMu.Lock()
	if entry := n.interactiveSessions[sessionID]; entry != nil && entry.v5 != nil {
		entry.v5.v7RelayRefreshPending = false
		entry.view.RelayCandidateRefreshStatus = ""
		entry.view.UpdatedAt = n.wallNow()
	}
	n.interactiveMu.Unlock()
}
