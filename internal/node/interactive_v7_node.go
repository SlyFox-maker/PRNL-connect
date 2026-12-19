package node

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/libp2p/go-libp2p/core/peer"
	ma "github.com/multiformats/go-multiaddr"
	ice "github.com/pion/ice/v4"
	"github.com/pornaul/pornaul/internal/invite"
	"github.com/pornaul/pornaul/internal/natprediction"
)

func interactiveV7SignedRelayCandidateCount(state invite.InteractiveCandidateStateV3) int {
	count := 0
	for _, candidate := range state.Candidates {
		if candidate.Transport == "relay-v2" && candidate.Source == "relay-reservation" &&
			candidate.Claim == "active-relay-unverified" && candidate.FreshnessTTLMillis > 0 {
			count++
		}
	}
	return count
}

func interactiveV7RelayCandidateFingerprint(state invite.InteractiveCandidateStateV3) string {
	expectedOwner, err := peer.Decode(state.PeerID)
	if err != nil {
		return ""
	}
	addresses := make([]string, 0, len(state.Candidates))
	for _, candidate := range state.Candidates {
		if candidate.Transport != "relay-v2" || candidate.Source != "relay-reservation" ||
			candidate.Claim != "active-relay-unverified" || candidate.FreshnessTTLMillis == 0 ||
			state.NetworkGeneration == 0 || candidate.NetworkGeneration != state.NetworkGeneration {
			continue
		}
		address, err := ma.NewMultiaddr(candidate.Multiaddr)
		if err != nil {
			continue
		}
		base, owner := peer.SplitAddr(address)
		if base == nil || owner != expectedOwner {
			continue
		}
		addresses = append(addresses, base.String())
	}
	return interactiveV7RelayAddressesFingerprint(addresses)
}

func interactiveV7AddressOwnerMatches(address ma.Multiaddr, expectedPeerID string) bool {
	expected, err := peer.Decode(expectedPeerID)
	if err != nil {
		return false
	}
	_, actual := peer.SplitAddr(address)
	return actual == expected
}

func interactiveV7RelayAddressesFingerprint(addresses []string) string {
	sort.Strings(addresses)
	addresses = slices.Compact(addresses)
	if len(addresses) == 0 {
		return ""
	}
	digest := sha256.Sum256([]byte(strings.Join(addresses, "\n")))
	return hex.EncodeToString(digest[:])
}

// CreateInteractiveInviteV7 creates the current self-contained compact Invite
// while retaining v4's candidate, coordinator, consent, and proof semantics.
func (n *Node) CreateInteractiveInviteV7(ctx context.Context) (string, invite.InteractiveSession, error) {
	if n == nil || n.ctx == nil || n.ctx.Err() != nil {
		return "", invite.InteractiveSession{}, errors.New("node is not running")
	}
	if ctx == nil {
		ctx = n.ctx
	}
	if err := n.prepareInteractiveV6PredictiveEvidence(ctx); err != nil && ctx.Err() != nil {
		return "", invite.InteractiveSession{}, err
	}
	coreURI, view, err := n.createInteractiveInviteV4(ctx, true)
	if err != nil {
		return "", view, err
	}
	core, err := invite.ParseInteractiveInviteV4URI(coreURI)
	if err != nil {
		return "", view, err
	}
	core.State, err = n.interactiveV7StateWithCurrentFreshness(view.ID, core.State)
	if err != nil {
		n.expireInteractiveV5ICE(view.ID, "v7 Invite candidate freshness unavailable")
		return "", view, err
	}
	initialCandidateCount := len(core.State.Candidates)
	localICE, engine, socketIndex, socketID, socketGeneration, networkGeneration, gatherErr := n.gatherInteractiveV7ICE(ctx, view.ID, "controlling", &core.State, nil)
	if gatherErr != nil {
		localICE = invite.InteractiveICEParametersV5{}
	} else if len(core.State.Candidates) != initialCandidateCount {
		core, coreURI, err = n.resignInteractiveV7InviteState(view.ID, core.State)
		if err != nil {
			if engine != nil {
				_ = engine.Close()
			}
			n.expireInteractiveV5ICE(view.ID, "v7 Invite candidate addition could not be signed")
			return "", n.interactiveSession(view.ID), err
		}
	}
	// AutoRelay may complete a genuine reservation while the Invite's bounded
	// ICE preparation is running. There is no reservation-in-flight signal in
	// the pinned API, so do not wait or display Preparing. If the state event
	// and a policy-eligible host address are already visible before signing,
	// run the existing collector once and add only its fresh Relay candidates.
	if n.relayClientSnapshot(n.usedRelaySnapshot()).Status == "ready" &&
		interactiveV7SignedRelayCandidateCount(core.State) == 0 {
		freshState, relayDeadlines, refreshErr := n.localInteractiveCandidateStateV3(ctx)
		if refreshErr != nil && ctx.Err() != nil {
			if engine != nil {
				_ = engine.Close()
			}
			return "", n.interactiveSession(view.ID), refreshErr
		}
		if refreshErr == nil {
			merged, added := mergeInteractiveV7RelayCandidates(core.State, freshState, relayDeadlines, n.monotonicElapsed())
			if added > 0 {
				core.State = merged
				core, coreURI, err = n.resignInteractiveV7InviteState(view.ID, core.State, relayDeadlines)
				if err != nil {
					if engine != nil {
						_ = engine.Close()
					}
					n.expireInteractiveV5ICE(view.ID, "late Relay candidate could not be included in the signed v7 Invite")
					return "", n.interactiveSession(view.ID), err
				}
			}
		}
	}
	placeholderDigest := invite.InteractiveV5Digest(coreURI)
	if err := n.attachInteractiveV5Local(view.ID, placeholderDigest, localICE, engine, socketIndex, socketID, socketGeneration, networkGeneration); err != nil {
		if engine != nil {
			_ = engine.Close()
		}
		return "", view, err
	}
	predictions := n.interactiveV6Predictions(view.ID)
	profile := n.interactiveV7ConnectivityProfile(view.ID, placeholderDigest, core.State, localICE, predictions)
	issued, err := interactiveV7SnapshotIssuedAt(profile)
	if err != nil {
		n.expireInteractiveV5ICE(view.ID, "v7 Invite snapshot issue time unavailable")
		return "", view, err
	}
	coordinatorSnapshotElapsed := n.monotonicElapsed()
	core.Coordinators = n.interactiveV7CoordinatorSnapshotAt(view.ID, issued)
	n.anchorInteractiveV7CoordinatorSnapshot(view.ID, core.Coordinators, coordinatorSnapshotElapsed)
	interactiveV7AdjustCoordinatorCapabilities(&profile, core.Coordinators)
	startedElapsed := n.monotonicElapsed()
	value, err := invite.NewInteractiveInviteV7(n.host.Peerstore().PrivKey(n.host.ID()), core, issued, localICE, predictions, profile)
	if err != nil {
		n.expireInteractiveV5ICE(view.ID, "v7 Invite creation failed")
		return "", view, err
	}
	uri, err := invite.FormatInteractiveInviteV7URI(value)
	if err != nil {
		n.expireInteractiveV5ICE(view.ID, "v7 Invite formatting failed")
		return "", view, err
	}
	n.recordInteractiveV7SignedCandidateAdditions(view.ID, len(core.State.Candidates)-initialCandidateCount)
	n.recordInteractiveV7Capabilities(view.ID, "local", value.Profile)
	n.recordInteractiveV7RelayCandidateSnapshot(view.ID, "invite-signed", "local", core.State, nil, "signed")
	digest := invite.InteractiveV5Digest(uri)
	n.interactiveMu.Lock()
	entry := n.interactiveSessions[view.ID]
	if entry == nil || entry.v4 == nil || entry.v4.invite == nil || entry.v5 == nil || entry.v5.inviteDigest != placeholderDigest {
		n.interactiveMu.Unlock()
		n.expireInteractiveV5ICE(view.ID, "v7 session changed while creating Invite")
		return "", view, errors.New("Interactive v7 session changed while creating Invite")
	}
	entry.v5.inviteDigest = digest
	entry.v5.inviteV6Digest = digest
	entry.v5.inviteV6Protocol = invite.InteractiveSessionV7ProtocolID
	entry.v5.v7InviteURI = uri
	entry.v5.v7Phase = "waiting for acceptance"
	entry.v5.v7LocalRelayFingerprint = interactiveV7RelayCandidateFingerprint(core.State)
	entry.view.SignedInviteRelayCandidateCount = interactiveV7SignedRelayCandidateCount(value.Core.State)
	entry.v4.candidateOverrides = map[string]invite.InteractiveCandidateStateV3{core.Initiator: core.State}
	entry.view.ProtocolVersion = invite.InteractiveSessionV7Schema
	entry.view.UpdatedAt = issued
	n.interactiveMu.Unlock()
	if err := n.setInteractiveV7ParentLifetime(view.ID, issued, startedElapsed+invite.InteractiveV7ParentLifetime); err != nil {
		n.expireInteractiveV5ICE(view.ID, "v7 parent Invite expired during creation")
		return "", invite.InteractiveSession{}, err
	}
	if gatherErr != nil {
		n.setInteractiveV5ICEStatus(view.ID, "unavailable · existing connectivity fallback", gatherErr)
	}
	return uri, n.interactiveSession(view.ID), nil
}

// resignInteractiveV7InviteState replaces the not-yet-published v4 core
// after ICE gathering found a fresh, policy-allowed candidate on the same
// shared socket and network generation. The outer v7 envelope then signs the
// resulting endpoint set together with its independent freshness values.
func (n *Node) resignInteractiveV7InviteState(sessionID string, state invite.InteractiveCandidateStateV3,
	localDeadlines ...map[string]time.Duration) (invite.InteractiveInviteV4, string, error) {
	n.interactiveMu.Lock()
	entry := n.interactiveSessions[sessionID]
	if entry == nil || entry.v4 == nil || entry.v4.invite == nil || entry.v5 == nil ||
		entry.v5.inviteV6Protocol != invite.InteractiveSessionV7ProtocolID || entry.v4.accept != nil || entry.v4.checksRunning {
		n.interactiveMu.Unlock()
		return invite.InteractiveInviteV4{}, "", errors.New("unpublished v7 Invite is unavailable for candidate signing")
	}
	original := *entry.v4.invite
	n.interactiveMu.Unlock()
	key := n.host.Peerstore().PrivKey(n.host.ID())
	updated, err := invite.NewInteractiveInviteV4(key, original.SessionID, original.InitiatorChallenge, state, original.Coordinators)
	if err != nil {
		return invite.InteractiveInviteV4{}, "", err
	}
	uri, err := invite.FormatInteractiveInviteV4URI(updated)
	if err != nil {
		return invite.InteractiveInviteV4{}, "", err
	}
	n.interactiveMu.Lock()
	entry = n.interactiveSessions[sessionID]
	if entry == nil || entry.v4 == nil || entry.v4.invite == nil || entry.v4.accept != nil || entry.v4.checksRunning ||
		entry.v4.invite.SessionID != original.SessionID || entry.v4.invite.InitiatorChallenge != original.InitiatorChallenge {
		n.interactiveMu.Unlock()
		return invite.InteractiveInviteV4{}, "", errors.New("v7 Invite changed while signing its gathered candidate")
	}
	entry.v4.invite = &updated
	if entry.v4.candidateOverrides == nil {
		entry.v4.candidateOverrides = make(map[string]invite.InteractiveCandidateStateV3)
	}
	entry.v4.candidateOverrides[state.PeerID] = state
	var deadlines map[string]time.Duration
	if len(localDeadlines) > 0 {
		deadlines = localDeadlines[0]
	}
	n.anchorInteractiveV4CandidatesLocked(entry, state, deadlines, false)
	n.refreshInteractiveV7LocalCandidateDeadlinesLocked(entry, state, deadlines)
	entry.view.CandidateCount = len(state.Candidates)
	entry.view.UpdatedAt = n.wallNow()
	n.interactiveMu.Unlock()
	return updated, uri, nil
}

func mergeInteractiveV7RelayCandidates(current, refreshed invite.InteractiveCandidateStateV3,
	deadlines map[string]time.Duration, nowElapsed time.Duration) (invite.InteractiveCandidateStateV3, int) {
	if current.PeerID == "" || current.PeerID != refreshed.PeerID || current.NetworkGeneration == 0 ||
		current.NetworkGeneration != refreshed.NetworkGeneration {
		return current, 0
	}
	result := current
	result.Candidates = append([]invite.InteractiveCandidateV3(nil), current.Candidates...)
	seen := make(map[string]struct{}, len(result.Candidates))
	for _, candidate := range result.Candidates {
		seen[candidate.ObservationID] = struct{}{}
	}
	added := 0
	minimum := interactiveCandidateMinTTL
	for _, candidate := range refreshed.Candidates {
		deadline := deadlines[candidate.ObservationID]
		if candidate.Transport != "relay-v2" || candidate.Source != "relay-reservation" ||
			candidate.Claim != "active-relay-unverified" || candidate.NetworkGeneration != current.NetworkGeneration ||
			candidate.FreshnessTTLMillis == 0 || deadline-nowElapsed < minimum {
			continue
		}
		address, err := ma.NewMultiaddr(candidate.Multiaddr)
		if err != nil {
			continue
		}
		if !interactiveV7AddressOwnerMatches(address, current.PeerID) {
			continue
		}
		if _, exists := seen[candidate.ObservationID]; exists {
			continue
		}
		if len(result.Candidates) >= invite.InteractiveSessionV3MaxPeers {
			break
		}
		remainingMillis := uint64((deadline - nowElapsed) / time.Millisecond)
		if remainingMillis > uint64(invite.InteractiveV7MaxSnapshotTTL/time.Millisecond) {
			remainingMillis = uint64(invite.InteractiveV7MaxSnapshotTTL / time.Millisecond)
		}
		candidate.FreshnessTTLMillis = uint32(remainingMillis)
		result.Candidates = append(result.Candidates, candidate)
		seen[candidate.ObservationID] = struct{}{}
		added++
	}
	return result, added
}

func (n *Node) resignInteractiveV7AcceptState(sessionID string, inviteCore invite.InteractiveInviteV4,
	state invite.InteractiveCandidateStateV3) (invite.InteractiveAcceptV4, string, error) {
	n.interactiveMu.Lock()
	entry := n.interactiveSessions[sessionID]
	if entry == nil || entry.v4 == nil || entry.v4.invite == nil || entry.v4.accept == nil || entry.v5 == nil ||
		entry.v5.inviteV6Protocol != invite.InteractiveSessionV7ProtocolID || !entry.v4.responderConfirmed || entry.v4.checksRunning {
		n.interactiveMu.Unlock()
		return invite.InteractiveAcceptV4{}, "", errors.New("unpublished v7 Accept is unavailable for candidate signing")
	}
	original := *entry.v4.accept
	n.interactiveMu.Unlock()
	updated, err := invite.NewInteractiveAcceptV4(n.host.Peerstore().PrivKey(n.host.ID()), inviteCore, state)
	if err != nil {
		return invite.InteractiveAcceptV4{}, "", err
	}
	uri, err := invite.FormatInteractiveAcceptV4URI(updated, inviteCore)
	if err != nil {
		return invite.InteractiveAcceptV4{}, "", err
	}
	n.interactiveMu.Lock()
	entry = n.interactiveSessions[sessionID]
	if entry == nil || entry.v4 == nil || entry.v4.accept == nil || entry.v4.checksRunning ||
		entry.v4.accept.Responder != original.Responder || entry.v4.accept.InitiatorChallenge != original.InitiatorChallenge {
		n.interactiveMu.Unlock()
		return invite.InteractiveAcceptV4{}, "", errors.New("v7 Accept changed while signing its gathered candidate")
	}
	entry.v4.accept = &updated
	entry.acceptURI = uri
	if entry.v4.candidateOverrides == nil {
		entry.v4.candidateOverrides = make(map[string]invite.InteractiveCandidateStateV3)
	}
	entry.v4.candidateOverrides[state.PeerID] = state
	n.anchorInteractiveV4CandidatesLocked(entry, state, nil, false)
	entry.view.CandidateCount = len(inviteCore.State.Candidates) + len(state.Candidates)
	entry.view.UpdatedAt = n.wallNow()
	n.interactiveMu.Unlock()
	return updated, uri, nil
}

// interactiveV7ConnectivityProfile reports the compiled mechanism portfolio,
// local policy switches, and evidence actually present in this signed
// snapshot as separate sets. Candidate endpoints and observations remain in
// their existing bounded fields; this profile never fabricates availability.
func (n *Node) interactiveV7ConnectivityProfile(sessionID, transcriptDigest string,
	state invite.InteractiveCandidateStateV3, localICE invite.InteractiveICEParametersV5,
	predictions []invite.PredictedCandidateV6) invite.ConnectivityProfileV61 {
	profile := n.interactiveV6ConnectivityProfile(sessionID, transcriptDigest)
	profile.Capabilities = []string{
		"automatic-port-mapping", "coordination-v2", "dcutr", "direct-genesis", "distributed-stun",
		"external-stun", "ice-assisted-quic", "ipv4", "ipv6", "nat-self-discovery",
		"peer-assisted-coordination", "predictive-traversal", "predictor-adaptive-statistical", "predictor-combined-portfolio",
		"predictor-evm", "predictor-n-plus-one", "predictor-psm", "predictor-variable-increment",
		"quic", "recovery", "relay-v2", "tcp", "webrtc-direct", "wss", "wss-coordinator-underlay",
	}
	portfolio := natprediction.ProductionPortfolio()
	modelCapabilities := make(map[string]struct{}, len(portfolio.Names()))
	for _, model := range portfolio.Names() {
		if capability, ok := invite.PredictionCapabilityV7(model); ok {
			modelCapabilities[capability] = struct{}{}
		}
	}

	enabled := map[string]bool{
		"direct-genesis": true, "ipv4": true, "ipv6": true, "tcp": true, "quic": true, "wss": true,
		"webrtc-direct": true, "ice-assisted-quic": n != nil && n.quicSockets != nil,
		"nat-self-discovery":         n != nil && n.natProfiler != nil,
		"peer-assisted-coordination": n != nil && n.coordinationV2 != nil,
		"coordination-v2":            n != nil && n.coordinationV2 != nil,
		"recovery":                   n != nil && n.ctx != nil && n.ctx.Err() == nil,
		"predictive-traversal":       n != nil && len(modelCapabilities) != 0,
		"automatic-port-mapping":     n != nil && n.portMapping != nil,
		"distributed-stun":           n != nil && n.stun != nil && string(n.stun.Mode()) != "disabled",
		"external-stun":              n != nil && n.externalSTUN != nil && n.externalSTUN.snapshot(n.wallNow(), state.NetworkGeneration).Policy.Mode != "disabled",
		"relay-v2":                   n != nil && n.relayModeValue() != "disabled",
		"dcutr":                      n != nil && n.holePunchLocal != nil,
		"wss-coordinator-underlay":   n != nil && n.coordinationV2 != nil,
	}
	for capability := range modelCapabilities {
		enabled[capability] = n != nil
	}
	for capability, isEnabled := range enabled {
		if isEnabled {
			profile.EnabledCapabilities = append(profile.EnabledCapabilities, capability)
		}
	}
	sort.Strings(profile.EnabledCapabilities)

	available := make(map[string]struct{})
	for _, candidate := range state.Candidates {
		if candidate.Family == "ipv4" || candidate.Family == "ipv6" {
			available[candidate.Family] = struct{}{}
		}
		switch candidate.Transport {
		case "tcp", "libp2p-tcp":
			available["tcp"] = struct{}{}
		case "quic", "quic-v1", "libp2p-quic-v1":
			available["quic"] = struct{}{}
		case "wss", "libp2p-websocket":
			available["wss"] = struct{}{}
		case "webrtc-direct", "libp2p-webrtc-direct":
			available["webrtc-direct"] = struct{}{}
		case "relay-v2", "libp2p-relay-v2":
			available["relay-v2"] = struct{}{}
		}
		if candidate.Transport != "relay-v2" && candidate.Transport != "libp2p-relay-v2" {
			available["direct-genesis"] = struct{}{}
		}
		switch candidate.Source {
		case "distributed-stun":
			available["distributed-stun"] = struct{}{}
		case "external-stun":
			available["external-stun"] = struct{}{}
		case "port-mapping":
			available["automatic-port-mapping"] = struct{}{}
		}
	}
	for _, coordinator := range n.interactiveV4CoordinatorEntries(sessionID) {
		if coordinator.FreshnessV7 == nil {
			continue
		}
		coordinatorFreshness, freshnessErr := invite.InteractiveCoordinatorFreshnessRemainingV7(
			*coordinator.FreshnessV7, coordinator, time.UnixMilli(profile.IssuedAtUnixMillis))
		if freshnessErr != nil {
			continue
		}
		freshCandidate := false
		for _, candidate := range coordinator.Candidates {
			if candidate.FreshnessTTLMillis > 0 && coordinatorFreshness[candidate.ObservationID] > 0 {
				freshCandidate = true
				break
			}
		}
		if freshCandidate {
			available["coordination-v2"] = struct{}{}
			available["peer-assisted-coordination"] = struct{}{}
		}
		for _, candidate := range coordinator.Candidates {
			if candidate.Transport == "wss" && candidate.FreshnessTTLMillis > 0 && coordinatorFreshness[candidate.ObservationID] > 0 {
				available["wss-coordinator-underlay"] = struct{}{}
				break
			}
		}
	}
	if localICE.Available {
		available["ice-assisted-quic"] = struct{}{}
	}
	if len(predictions) != 0 {
		available["predictive-traversal"] = struct{}{}
		for _, prediction := range predictions {
			if capability, ok := invite.PredictionCapabilityV7(prediction.Model); ok {
				available[capability] = struct{}{}
			}
		}
	}
	if len(profile.WebRTCDirectCandidates) != 0 {
		available["webrtc-direct"] = struct{}{}
	}
	if _, relay := available["relay-v2"]; relay {
		if _, direct := available["direct-genesis"]; direct && enabled["dcutr"] {
			available["dcutr"] = struct{}{}
		}
	}
	if len(state.Candidates) != 0 {
		available["recovery"] = struct{}{}
	}
	for capability := range available {
		if enabled[capability] {
			profile.AvailableCapabilities = append(profile.AvailableCapabilities, capability)
		}
	}
	sort.Strings(profile.Capabilities)
	sort.Strings(profile.AvailableCapabilities)
	return profile
}

func (n *Node) interactiveV7CoordinatorSnapshotAt(sessionID string, profileIssued time.Time) []invite.InteractiveCoordinatorEntryV4 {
	if n == nil || profileIssued.IsZero() {
		return nil
	}
	type candidateDeadline struct {
		coordinatorDeadline time.Duration
		candidateDeadline   time.Duration
	}
	n.interactiveMu.Lock()
	session := n.interactiveSessions[sessionID]
	if session == nil || session.v4 == nil || session.v4.invite == nil {
		n.interactiveMu.Unlock()
		return nil
	}
	elapsed := n.monotonicElapsed()
	entries := make([]invite.InteractiveCoordinatorEntryV4, len(session.v4.invite.Coordinators))
	deadlines := make([]map[string]candidateDeadline, len(entries))
	for index, original := range session.v4.invite.Coordinators {
		entries[index] = original
		entries[index].Candidates = append([]invite.InteractiveCandidateV3(nil), original.Candidates...)
		deadlines[index] = make(map[string]candidateDeadline, len(original.Candidates))
		coordinatorDeadline := session.v4.coordinatorDeadlines[original.Coordinator]
		for _, candidate := range original.Candidates {
			key := interactiveV4CandidateDeadlineKey(original.Coordinator, candidate.ObservationID)
			deadlines[index][candidate.ObservationID] = candidateDeadline{
				coordinatorDeadline: coordinatorDeadline,
				candidateDeadline:   session.candidateExpiryElapsed[key],
			}
		}
	}
	n.interactiveMu.Unlock()

	// The v4 coordinator entries are already covered by the signed v4 core.
	// Preserve their exact membership and signed fields in the v7 envelope;
	// only the separately v7-signed freshness overlay may expire. Filtering an
	// expired entry here would mutate the v4 transcript and make the nested
	// signature unverifiable.
	for index := range entries {
		entry := &entries[index]
		var signedRemaining map[string]uint32
		if entry.FreshnessV7 != nil {
			remaining, err := invite.InteractiveCoordinatorFreshnessRemainingV7(*entry.FreshnessV7, *entry, profileIssued)
			if err == nil {
				signedRemaining = remaining
			}
		}
		for candidateIndex := range entry.Candidates {
			candidate := &entry.Candidates[candidateIndex]
			deadline := deadlines[index][candidate.ObservationID]
			if entry.FreshnessV7 == nil || deadline.coordinatorDeadline <= elapsed || deadline.candidateDeadline <= elapsed {
				candidate.FreshnessTTLMillis = 0
				continue
			}
			monotonicRemaining := uint64((deadline.candidateDeadline - elapsed) / time.Millisecond)
			ttl := uint64(candidate.FreshnessTTLMillis)
			if monotonicRemaining < ttl {
				ttl = monotonicRemaining
			}
			if attested := uint64(signedRemaining[candidate.ObservationID]); attested < ttl {
				ttl = attested
			}
			candidate.FreshnessTTLMillis = uint32(ttl)
		}
	}
	return entries
}

// anchorInteractiveV7CoordinatorSnapshot intersects the local monotonic
// candidate deadlines with the exact freshness signed into the v7 snapshot.
// It can only shorten an existing deadline, never renew one.
func (n *Node) anchorInteractiveV7CoordinatorSnapshot(sessionID string,
	coordinators []invite.InteractiveCoordinatorEntryV4, snapshotElapsed time.Duration) {
	if n == nil {
		return
	}
	n.interactiveMu.Lock()
	defer n.interactiveMu.Unlock()
	entry := n.interactiveSessions[sessionID]
	if entry == nil || entry.v4 == nil || entry.v5 == nil || entry.v4.invite == nil ||
		entry.v5.inviteV6Protocol != invite.InteractiveSessionV7ProtocolID || entry.candidateExpiryElapsed == nil {
		return
	}
	for _, coordinator := range coordinators {
		for _, candidate := range coordinator.Candidates {
			key := interactiveV4CandidateDeadlineKey(coordinator.Coordinator, candidate.ObservationID)
			deadline, exists := entry.candidateExpiryElapsed[key]
			if !exists || deadline <= snapshotElapsed {
				continue
			}
			snapshotDeadline := snapshotElapsed + time.Duration(candidate.FreshnessTTLMillis)*time.Millisecond
			if candidate.FreshnessTTLMillis == 0 {
				snapshotDeadline = snapshotElapsed
			}
			if snapshotDeadline < deadline {
				entry.candidateExpiryElapsed[key] = snapshotDeadline
			}
		}
	}
}

func interactiveV7AdjustCoordinatorCapabilities(profile *invite.ConnectivityProfileV61,
	coordinators []invite.InteractiveCoordinatorEntryV4) {
	if profile == nil {
		return
	}
	hasCoordinator, hasWSS := false, false
	for _, coordinator := range coordinators {
		for _, candidate := range coordinator.Candidates {
			if coordinator.FreshnessV7 != nil && candidate.FreshnessTTLMillis > 0 {
				hasCoordinator = true
				if candidate.Transport == "wss" {
					hasWSS = true
				}
			}
		}
	}
	filtered := profile.AvailableCapabilities[:0]
	for _, capability := range profile.AvailableCapabilities {
		switch capability {
		case "coordination-v2", "peer-assisted-coordination":
			if !hasCoordinator {
				continue
			}
		case "wss-coordinator-underlay":
			if !hasWSS {
				continue
			}
		}
		filtered = append(filtered, capability)
	}
	profile.AvailableCapabilities = filtered
}

// installInteractiveV7CoordinatorSnapshot restores additive v7 data omitted
// by the legacy v4 JSON view and anchors its remaining lifetime to this
// process's monotonic clock. The signed coordinator payload remains intact.
func (n *Node) installInteractiveV7CoordinatorSnapshot(sessionID string,
	coordinators []invite.InteractiveCoordinatorEntryV4, profileIssued time.Time) error {
	if n == nil || profileIssued.IsZero() {
		return errors.New("v7 coordinator profile issue time is unavailable")
	}
	now, elapsed := n.wallNow(), n.monotonicElapsed()
	installed := make([]invite.InteractiveCoordinatorEntryV4, len(coordinators))
	deadlines := make(map[string]time.Duration)
	for index, original := range coordinators {
		installed[index] = original
		installed[index].Candidates = append([]invite.InteractiveCandidateV3(nil), original.Candidates...)
		if original.FreshnessV7 == nil {
			for candidateIndex := range installed[index].Candidates {
				installed[index].Candidates[candidateIndex].FreshnessTTLMillis = 0
			}
			continue
		}
		remaining, err := invite.InteractiveCoordinatorFreshnessAtV7(*original.FreshnessV7, original, profileIssued, now)
		if err != nil {
			return err
		}
		for candidateIndex := range installed[index].Candidates {
			candidate := &installed[index].Candidates[candidateIndex]
			ttl := remaining[candidate.ObservationID]
			candidate.FreshnessTTLMillis = ttl
			if ttl > 0 {
				deadlines[interactiveV4CandidateDeadlineKey(original.Coordinator, candidate.ObservationID)] =
					elapsed + time.Duration(ttl)*time.Millisecond
			}
		}
	}
	n.interactiveMu.Lock()
	defer n.interactiveMu.Unlock()
	entry := n.interactiveSessions[sessionID]
	if entry == nil || entry.v4 == nil || entry.v4.invite == nil {
		return errors.New("v7 session disappeared while installing coordinator candidates")
	}
	if entry.candidateExpiryElapsed == nil {
		entry.candidateExpiryElapsed = make(map[string]time.Duration)
	}
	if entry.v5 == nil {
		entry.v5 = &interactiveV5Session{}
	}
	entry.v5.inviteV6Protocol = invite.InteractiveSessionV7ProtocolID
	for key, deadline := range deadlines {
		entry.candidateExpiryElapsed[key] = deadline
	}
	entry.v4.invite.Coordinators = installed
	return nil
}

func (n *Node) relayModeValue() string {
	if n == nil {
		return "disabled"
	}
	value := n.relayMode.Load()
	mode, _ := value.(string)
	return mode
}

// interactiveV7SnapshotIssuedAt keeps the outer signed message timestamp
// identical to the timestamp used for its profile and WebRTC candidates.
// Candidate observations are created while collecting the profile; signing
// with an earlier lifecycle-start timestamp would make valid candidates fail
// the v6.1 generation/freshness checks.
func interactiveV7SnapshotIssuedAt(profile invite.ConnectivityProfileV61) (time.Time, error) {
	if profile.IssuedAtUnixMillis <= 0 {
		return time.Time{}, errors.New("v7 connectivity profile has no issue time")
	}
	return time.UnixMilli(profile.IssuedAtUnixMillis), nil
}

// ProcessInteractiveInviteV7 is the sole v7 message lifecycle used by ordinary
// `connect <URL>`. It returns the next signed message when the existing
// out-of-band channel is needed; an authenticated existing channel is used by
// the legacy shared Core lifecycle instead of being assumed here.
func (n *Node) ProcessInteractiveInviteV7(ctx context.Context, raw string, confirmedPeer peer.ID) (string, invite.InteractiveSession, error) {
	if n == nil || n.ctx == nil || n.ctx.Err() != nil {
		return "", invite.InteractiveSession{}, errors.New("node is not running")
	}
	if ctx == nil {
		ctx = n.ctx
	}
	switch invite.InteractiveV7URIType(raw) {
	case "invite":
		if sessionID, err := invite.InteractiveV7MessageSessionID(raw); err == nil {
			n.interactiveMu.Lock()
			entry := n.interactiveSessions[sessionID]
			pendingFastPath := entry != nil && entry.view.Direction == "initiator" && entry.v5 != nil &&
				entry.v5.v7InviteURI == raw && entry.v5.v7FastPathAcceptURI != ""
			n.interactiveMu.Unlock()
			if pendingFastPath {
				return n.confirmInteractiveV7FastPath(ctx, sessionID, raw, confirmedPeer)
			}
		}
		return n.acceptInteractiveInviteV7(ctx, raw, confirmedPeer)
	case "accept":
		return n.connectInteractiveAcceptV7(ctx, raw, confirmedPeer)
	case "update":
		return n.processInteractiveRevisionV7(ctx, raw)
	case "ready":
		return n.processInteractiveReadinessV7(ctx, raw)
	default:
		return "", invite.InteractiveSession{}, errors.New("unsupported Interactive Invite v7 message")
	}
}

// InteractiveV7ExpectedPeer returns the signed participant that must be
// reviewed for the initial Invite or Accept. Accept previews are verified
// against the creator's exact in-memory Invite transcript; follow-up messages
// are already bound to that reviewed session and do not prompt again.
func (n *Node) InteractiveV7ExpectedPeer(raw string) (peer.ID, error) {
	if n == nil || n.ctx == nil || n.ctx.Err() != nil {
		return "", errors.New("node is not running")
	}
	switch invite.InteractiveV7URIType(raw) {
	case "invite":
		value, err := invite.ParseInteractiveInviteV7URI(raw)
		if err != nil {
			return "", err
		}
		if value.Core.Initiator == n.host.ID().String() {
			n.interactiveMu.Lock()
			entry := n.interactiveSessions[value.Core.SessionID]
			if entry != nil && entry.view.Direction == "initiator" && entry.v5 != nil && entry.v5.v7InviteURI == raw &&
				entry.v5.v7FastPathAcceptURI != "" && entry.v5.v7FastPathPeer != "" {
				id := entry.v5.v7FastPathPeer
				n.interactiveMu.Unlock()
				return id, nil
			}
			n.interactiveMu.Unlock()
		}
		return peer.Decode(value.Core.Initiator)
	case "accept":
		sessionID, err := invite.InteractiveV7MessageSessionID(raw)
		if err != nil {
			return "", err
		}
		n.interactiveMu.Lock()
		entry := n.interactiveSessions[sessionID]
		if entry == nil || entry.v5 == nil || entry.v5.inviteV6Protocol != invite.InteractiveSessionV7ProtocolID ||
			entry.view.Direction != "initiator" || entry.v5.v7InviteURI == "" || n.sessionExpiredLocked(entry, n.wallNow()) {
			n.interactiveMu.Unlock()
			return "", errors.New("v7 Accept has no active local Invite transcript")
		}
		inviteURI := entry.v5.v7InviteURI
		n.interactiveMu.Unlock()
		value, err := invite.ParseInteractiveAcceptV7URI(raw, inviteURI)
		if err != nil {
			return "", err
		}
		return peer.Decode(value.Core.Responder)
	default:
		return "", errors.New("v7 follow-up message does not require a new identity review")
	}
}

func (n *Node) acceptInteractiveInviteV7(ctx context.Context, raw string, confirmed peer.ID) (string, invite.InteractiveSession, error) {
	value, err := invite.ParseInteractiveInviteV7URI(raw)
	if err != nil {
		return "", invite.InteractiveSession{}, err
	}
	if confirmed == "" || confirmed.String() != value.Core.Initiator {
		return "", invite.InteractiveSession{}, errors.New("the full v7 Invite signer Peer ID must be explicitly confirmed")
	}
	startedElapsed := n.monotonicElapsed()
	parentRemaining, err := invite.InteractiveV7ParentRemaining(value.IssuedAtUnixMillis, value.ParentTTLMillis, n.wallNow())
	if err != nil {
		return "", invite.InteractiveSession{}, err
	}
	parentIssuedAt := time.UnixMilli(value.IssuedAtUnixMillis)
	n.interactiveMu.Lock()
	if existing := n.interactiveSessions[value.Core.SessionID]; existing != nil {
		if existing.v5 == nil || existing.v5.inviteV6Protocol != invite.InteractiveSessionV7ProtocolID || existing.v5.v7InviteURI != raw {
			n.interactiveMu.Unlock()
			return "", invite.InteractiveSession{}, fmt.Errorf("%w: v7 session ID is already bound to another Invite", invite.ErrReplayDetected)
		}
		if existing.v5.v7AcceptURI != "" {
			uri, view := existing.v5.v7AcceptURI, n.sessionViewLocked(existing, n.wallNow())
			n.interactiveMu.Unlock()
			return uri, view, nil
		}
		n.interactiveMu.Unlock()
		return "", invite.InteractiveSession{}, errors.New("this v7 Invite is already being accepted")
	}
	n.interactiveMu.Unlock()
	// Match v6's responder lifecycle: after the v7 signer has been explicitly
	// confirmed, gather this peer's bounded current mapping observations before
	// snapshotting the signed Accept. Without this step, only the Invite creator
	// can enter the normal on-demand predictive-observation path, so a responder
	// without an eligible internal candidate can silently omit its locally
	// supported prediction candidates from the Accept/revision portfolio. This
	// remains optional: a non-cancellation probe failure preserves the existing
	// candidate path.
	if err := n.prepareInteractiveV6PredictiveEvidence(ctx); err != nil && ctx.Err() != nil {
		return "", invite.InteractiveSession{}, err
	}

	coreInviteURI, err := invite.FormatInteractiveInviteV4URI(value.Core)
	if err != nil {
		return "", invite.InteractiveSession{}, err
	}
	coreAcceptURI, view, err := n.acceptInteractiveInviteV4(ctx, coreInviteURI, confirmed, false)
	if err != nil {
		return "", view, err
	}
	coreAccept, err := invite.ParseInteractiveAcceptV4URI(coreAcceptURI)
	if err != nil {
		return "", view, err
	}
	if err := n.installInteractiveV7CoordinatorSnapshot(view.ID, value.Core.Coordinators,
		time.UnixMilli(value.Profile.IssuedAtUnixMillis)); err != nil {
		n.expireInteractiveV5ICE(view.ID, "v7 coordinator candidate snapshot validation failed")
		return "", n.interactiveSession(view.ID), err
	}
	coreAccept.State, err = n.interactiveV7StateWithCurrentFreshness(view.ID, coreAccept.State)
	if err != nil {
		n.expireInteractiveV5ICE(view.ID, "v7 Accept candidate freshness unavailable")
		return "", view, err
	}
	initialCandidateCount := len(coreAccept.State.Candidates)
	localICE, engine, socketIndex, socketID, socketGeneration, networkGeneration, gatherErr := n.gatherInteractiveV7ICE(ctx, view.ID, "controlled", &coreAccept.State, nil)
	if gatherErr != nil {
		localICE = invite.InteractiveICEParametersV5{}
	} else if len(coreAccept.State.Candidates) != initialCandidateCount {
		coreAccept, coreAcceptURI, err = n.resignInteractiveV7AcceptState(view.ID, value.Core, coreAccept.State)
		if err != nil {
			if engine != nil {
				_ = engine.Close()
			}
			n.expireInteractiveV5ICE(view.ID, "v7 Accept candidate addition could not be signed")
			return "", n.interactiveSession(view.ID), err
		}
	}
	inviteDigest := invite.InteractiveV5Digest(raw)
	if err := n.attachInteractiveV5Local(view.ID, inviteDigest, localICE, engine, socketIndex, socketID, socketGeneration, networkGeneration); err != nil {
		if engine != nil {
			_ = engine.Close()
		}
		n.expireInteractiveV5ICE(view.ID, "v7 Accept local state attachment failed")
		return "", view, err
	}
	predictions := n.interactiveV6Predictions(view.ID)
	profile := n.interactiveV7ConnectivityProfile(view.ID, invite.InteractiveV5Digest(coreAcceptURI), coreAccept.State, localICE, predictions)
	issued, err := interactiveV7SnapshotIssuedAt(profile)
	if err != nil {
		n.expireInteractiveV5ICE(view.ID, "v7 Accept snapshot issue time unavailable")
		return "", view, err
	}
	interactiveV7AdjustCoordinatorCapabilities(&profile, n.interactiveV7CoordinatorSnapshotAt(view.ID, issued))
	accept, err := invite.NewInteractiveAcceptV7(n.host.Peerstore().PrivKey(n.host.ID()), raw, coreAccept, issued, localICE, predictions, profile)
	if err != nil {
		n.expireInteractiveV5ICE(view.ID, "v7 Accept creation failed")
		return "", view, err
	}
	acceptURI, err := invite.FormatInteractiveAcceptV7URI(accept, raw)
	if err != nil {
		n.expireInteractiveV5ICE(view.ID, "v7 Accept formatting failed")
		return "", view, err
	}
	n.recordInteractiveV7SignedCandidateAdditions(view.ID, len(coreAccept.State.Candidates)-initialCandidateCount)
	n.recordInteractiveV7Capabilities(view.ID, "local", accept.Profile)
	n.recordInteractiveV7RelayCandidateSnapshot(view.ID, "accept-signed", "local", coreAccept.State, nil, "signed")
	n.interactiveMu.Lock()
	entry := n.interactiveSessions[view.ID]
	if entry == nil || entry.v4 == nil || entry.v4.invite == nil || entry.v5 == nil || entry.v5.inviteDigest != inviteDigest {
		n.interactiveMu.Unlock()
		return "", view, errors.New("v7 session changed while preparing its Accept")
	}
	entry.v5.inviteV6Digest = inviteDigest
	entry.v5.inviteV6Protocol = invite.InteractiveSessionV7ProtocolID
	entry.v5.v7InviteURI, entry.v5.v7AcceptURI = raw, acceptURI
	entry.v5.v7LocalRelayFingerprint = interactiveV7RelayCandidateFingerprint(coreAccept.State)
	entry.v5.v7Phase = "waiting for candidate revision"
	entry.v4.candidateOverrides = map[string]invite.InteractiveCandidateStateV3{
		value.Core.Initiator: value.Core.State,
		coreAccept.Responder: coreAccept.State,
	}
	entry.acceptURI = acceptURI
	entry.view.ProtocolVersion = invite.InteractiveSessionV7Schema
	entry.view.State = "waiting for peer candidate refresh"
	entry.view.UpdatedAt = n.wallNow()
	n.interactiveMu.Unlock()
	if err := n.setInteractiveV7ParentLifetime(view.ID, parentIssuedAt, startedElapsed+parentRemaining); err != nil {
		n.expireInteractiveV5ICE(view.ID, "v7 parent Invite expired during Accept")
		return "", invite.InteractiveSession{}, err
	}
	freshness, freshnessErr := n.installInteractiveV7RemoteSnapshot(view.ID, inviteDigest,
		invite.InteractiveV5Digest(acceptURI), acceptURI, confirmed, value.Core.State, value.ICE, value.Predictions, value.Profile)
	if freshnessErr != nil {
		n.expireInteractiveV5ICE(view.ID, "v7 Invite snapshot freshness validation failed")
		return "", n.interactiveSession(view.ID), freshnessErr
	}
	// A live libp2p connection to the explicitly confirmed inviter is itself a
	// usable contact route. Do not make Fast Path Accept delivery depend on the
	// freshness of an older dial candidate: the signed Accept below carries a
	// new local snapshot, while any expired remote observations remain expired.
	// When no authenticated connection exists, retain the stricter fresh-route
	// eligibility check before starting the planner.
	contactConnected := n.Connected(confirmed)
	freshCandidateRoute := freshness.ProfileRemaining > 0 &&
		n.interactiveV7FastPathHasFreshTargetRoute(view.ID, confirmed.String())
	if contactConnected || freshCandidateRoute {
		n.interactiveMu.Lock()
		if entry := n.interactiveSessions[view.ID]; entry != nil && entry.v4 != nil && entry.v5 != nil && !entry.v4.checksRunning {
			entry.v5.v7Phase = "fast-path-eligible"
			entry.view.State = "v7 fast path · shared Genesis planner starting"
			entry.view.UpdatedAt = n.wallNow()
		}
		n.interactiveMu.Unlock()
		if err := n.beginInteractiveV7FastAttempt(view.ID); err == nil {
			if err := n.startInteractiveV4Checks(view.ID); err != nil {
				n.endInteractiveV61Attempt(view.ID)
				n.interactiveMu.Lock()
				if entry := n.interactiveSessions[view.ID]; entry != nil && entry.v5 != nil {
					entry.v5.v7Phase = "waiting for candidate revision"
					entry.view.State = "waiting for signed candidate refresh"
				}
				n.interactiveMu.Unlock()
			}
		} else {
			n.interactiveMu.Lock()
			if entry := n.interactiveSessions[view.ID]; entry != nil && entry.v5 != nil {
				entry.v5.v7Phase = "waiting for candidate revision"
			}
			n.interactiveMu.Unlock()
		}
	}
	// The Invite may have spent most of its parent lifetime out of band. Its
	// signed candidate deadlines are installed only for the remaining lifetime;
	// an expired contact snapshot goes directly to the existing signed refresh
	// fallback and is never revived on receipt.
	if gatherErr != nil {
		n.setInteractiveV5ICEStatus(view.ID, "unavailable · existing connectivity fallback", gatherErr)
	}
	return acceptURI, n.interactiveSession(view.ID), nil
}

func (n *Node) connectInteractiveAcceptV7(ctx context.Context, raw string, confirmed peer.ID) (string, invite.InteractiveSession, error) {
	sessionID, err := invite.InteractiveV7MessageSessionID(raw)
	if err != nil {
		return "", invite.InteractiveSession{}, err
	}
	n.interactiveMu.Lock()
	entry := n.interactiveSessions[sessionID]
	if entry == nil || entry.v4 == nil || entry.v4.invite == nil || entry.v5 == nil || entry.v5.inviteV6Protocol != invite.InteractiveSessionV7ProtocolID || entry.view.Direction != "initiator" {
		n.interactiveMu.Unlock()
		return "", invite.InteractiveSession{}, errors.New("no active local v7 Invite matches this Accept")
	}
	inviteURI := entry.v5.v7InviteURI
	if entry.v5.v7AcceptURI != "" {
		if entry.v5.v7AcceptURI != raw {
			n.interactiveMu.Unlock()
			return "", invite.InteractiveSession{}, fmt.Errorf("%w: v7 session already accepted a different responder", invite.ErrReplayDetected)
		}
		if entry.v5.v7UpdateURI != "" {
			update, view := entry.v5.v7UpdateURI, n.sessionViewLocked(entry, n.wallNow())
			n.interactiveMu.Unlock()
			return update, view, nil
		}
	}
	if n.sessionExpiredLocked(entry, n.wallNow()) {
		n.interactiveMu.Unlock()
		return "", invite.InteractiveSession{}, fmt.Errorf("%w: v7 Invite parent lifetime expired", invite.ErrSessionExpired)
	}
	if confirmed == "" {
		answer, parseErr := invite.ParseInteractiveAcceptV7URI(raw, inviteURI)
		n.interactiveMu.Unlock()
		if parseErr != nil {
			return "", invite.InteractiveSession{}, parseErr
		}
		return "", invite.InteractiveSession{ID: sessionID, PeerID: answer.Core.Responder}, errors.New("the full v7 responder Peer ID must be explicitly confirmed")
	}
	n.interactiveMu.Unlock()
	answer, err := invite.ParseInteractiveAcceptV7URI(raw, inviteURI)
	if err != nil {
		return "", invite.InteractiveSession{}, err
	}
	if confirmed.String() != answer.Core.Responder {
		return "", invite.InteractiveSession{}, errors.New("confirmed Peer ID does not match the signed v7 Accept responder")
	}
	coreInvite, err := invite.ParseInteractiveInviteV7URI(inviteURI)
	if err != nil {
		return "", n.interactiveSession(sessionID), err
	}
	coreAcceptURI, err := invite.FormatInteractiveAcceptV4URI(answer.Core, coreInvite.Core)
	if err != nil {
		return "", n.interactiveSession(sessionID), err
	}
	if _, err := n.connectInteractiveInviteV4(ctx, coreAcceptURI, confirmed, false); err != nil {
		return "", n.interactiveSession(sessionID), err
	}
	n.interactiveMu.Lock()
	entry = n.interactiveSessions[sessionID]
	if entry == nil || entry.v4 == nil || entry.v5 == nil || n.sessionExpiredLocked(entry, n.wallNow()) {
		n.interactiveMu.Unlock()
		return "", n.interactiveSession(sessionID), errors.New("v7 session expired while confirming its signed Accept")
	}
	if entry.v5.v7AcceptURI != "" && entry.v5.v7AcceptURI != raw {
		n.interactiveMu.Unlock()
		return "", n.interactiveSession(sessionID), fmt.Errorf("%w: v7 session already accepted another exact response", invite.ErrReplayDetected)
	}
	entry.v5.v7AcceptURI = raw
	entry.view.ProtocolVersion = invite.InteractiveSessionV7Schema
	entry.view.State = "identity confirmed · refreshing candidates"
	entry.view.UpdatedAt = n.wallNow()
	n.interactiveMu.Unlock()
	if err := n.expireInteractiveV5ICEForRefresh(sessionID); err != nil {
		return "", n.interactiveSession(sessionID), err
	}
	state, deadlines, err := n.localInteractiveCandidateStateV3(ctx)
	if err != nil {
		return "", n.interactiveSession(sessionID), err
	}
	return n.createInteractiveV7Revision(ctx, sessionID, state, deadlines, answer.ICE)
}

func (n *Node) createInteractiveV7Revision(ctx context.Context, sessionID string, state invite.InteractiveCandidateStateV3,
	deadlines map[string]time.Duration, remoteICE invite.InteractiveICEParametersV5) (string, invite.InteractiveSession, error) {
	n.interactiveMu.Lock()
	entry := n.interactiveSessions[sessionID]
	if entry == nil || entry.v4 == nil || entry.v4.invite == nil || entry.v4.accept == nil || entry.v5 == nil ||
		entry.v5.inviteV6Protocol != invite.InteractiveSessionV7ProtocolID || entry.view.Direction != "initiator" ||
		entry.v5.v7LocalRevision >= invite.InteractiveV7MaxCandidateRevisions || n.sessionExpiredLocked(entry, n.wallNow()) ||
		entry.v4.checksRunning || entry.v5.v7Phase == "authenticated" {
		n.interactiveMu.Unlock()
		return "", invite.InteractiveSession{}, errors.New("v7 session is unavailable or candidate revision budget is exhausted")
	}
	inviteURI, acceptURI := entry.v5.v7InviteURI, entry.v5.v7AcceptURI
	outerDigest := entry.v5.inviteV6Digest
	responderPeer := entry.v4.accept.Responder
	revision := entry.v5.v7LocalRevision + 1
	resumeExistingAttempt := entry.v4.checkDeadlineSet
	n.interactiveMu.Unlock()
	if ctx == nil {
		ctx = n.ctx
	}
	answer, err := invite.ParseInteractiveAcceptV7URI(acceptURI, inviteURI)
	if err != nil {
		n.expireInteractiveV5ICE(sessionID, "v7 signed Accept could not be revalidated before candidate refresh")
		return "", n.interactiveSession(sessionID), err
	}
	responderID, err := peer.Decode(responderPeer)
	if err != nil {
		return "", n.interactiveSession(sessionID), err
	}
	freshness, err := n.installInteractiveV7RemoteSnapshot(sessionID, outerDigest, invite.InteractiveV5Digest(acceptURI), acceptURI,
		responderID, answer.Core.State, answer.ICE, answer.Predictions, answer.Profile)
	if err != nil {
		return "", n.interactiveSession(sessionID), err
	}
	remoteICE = answer.ICE
	if freshness.ICERemaining <= 0 {
		remoteICE = invite.InteractiveICEParametersV5{}
	}
	initialCandidateCount := len(state.Candidates)
	localICE, engine, socketIndex, socketID, socketGeneration, networkGeneration, gatherErr := n.gatherInteractiveV7ICE(ctx, sessionID, "controlling", &state, deadlines)
	if gatherErr != nil {
		localICE = invite.InteractiveICEParametersV5{}
	}
	if err := n.attachInteractiveV5Local(sessionID, outerDigest, localICE, engine, socketIndex, socketID, socketGeneration, networkGeneration); err != nil {
		if engine != nil {
			_ = engine.Close()
		}
		return "", n.interactiveSession(sessionID), err
	}
	predictions := n.interactiveV6Predictions(sessionID)
	profile := n.interactiveV7ConnectivityProfile(sessionID, interactiveV7TranscriptDigestNode(inviteURI, acceptURI), state, localICE, predictions)
	issued, err := interactiveV7SnapshotIssuedAt(profile)
	if err != nil {
		n.expireInteractiveV5ICE(sessionID, "v7 candidate revision snapshot issue time unavailable")
		return "", n.interactiveSession(sessionID), err
	}
	interactiveV7AdjustCoordinatorCapabilities(&profile, n.interactiveV7CoordinatorSnapshotAt(sessionID, issued))
	value, err := invite.NewInteractiveCandidateRevisionV7(n.host.Peerstore().PrivKey(n.host.ID()), inviteURI, acceptURI,
		revision, state, localICE, predictions, profile, issued)
	if err != nil {
		n.expireInteractiveV5ICE(sessionID, "v7 candidate revision signing failed")
		return "", n.interactiveSession(sessionID), err
	}
	uri, err := invite.FormatInteractiveCandidateRevisionV7URI(value, inviteURI, acceptURI)
	if err != nil {
		n.expireInteractiveV5ICE(sessionID, "v7 candidate revision formatting failed")
		return "", n.interactiveSession(sessionID), err
	}
	n.recordInteractiveV7SignedCandidateAdditions(sessionID, len(state.Candidates)-initialCandidateCount)
	n.recordInteractiveV7Capabilities(sessionID, "local", value.Profile)
	n.recordInteractiveV7RelayCandidateSnapshot(sessionID, "revision-signed", "local", state, nil, "signed")
	n.interactiveMu.Lock()
	entry = n.interactiveSessions[sessionID]
	if entry == nil || entry.v4 == nil || entry.v5 == nil || entry.v5.v7LocalRevision+1 != revision || n.sessionExpiredLocked(entry, n.wallNow()) || entry.v4.checksRunning {
		n.interactiveMu.Unlock()
		n.expireInteractiveV5ICE(sessionID, "v7 candidate revision session changed")
		return "", n.interactiveSession(sessionID), errors.New("v7 session changed while refreshing candidate state")
	}
	entry.v4.candidateOverrides[n.host.ID().String()] = state
	n.anchorInteractiveV4CandidatesLocked(entry, state, deadlines, false)
	n.refreshInteractiveV7LocalCandidateDeadlinesLocked(entry, state, deadlines)
	entry.v5.v7LocalRevision = revision
	entry.v5.v7LocalRelayFingerprint = interactiveV7RelayCandidateFingerprint(state)
	entry.v5.v7RelayRefreshPending = false
	entry.view.RelayCandidateRefreshStatus = ""
	entry.v5.v7FallbackStarted = true
	entry.v5.v7UpdateURI = uri
	entry.v5.v7ReadinessURI = ""
	entry.v5.v7ReadyURI = ""
	entry.v5.v7ReadyAckURI = ""
	entry.v5.v7Phase = "revision sent"
	entry.view.CandidateSequence = revision
	entry.view.State = "signed candidate refresh sent · Genesis starting"
	entry.view.UpdatedAt = n.wallNow()
	n.interactiveMu.Unlock()
	if gatherErr != nil {
		n.setInteractiveV5ICEStatus(sessionID, "unavailable · existing connectivity fallback", gatherErr)
	}
	if resumeExistingAttempt {
		err = n.resumeInteractiveV7Attempt(sessionID)
	} else {
		err = n.beginInteractiveV7Attempt(sessionID)
	}
	if err != nil {
		return "", n.interactiveSession(sessionID), err
	}
	if err := n.startInteractiveV4Checks(sessionID); err != nil {
		n.endInteractiveV61Attempt(sessionID)
		return "", n.interactiveSession(sessionID), err
	}
	view := n.interactiveSession(sessionID)
	n.emitInteractive("interactive-v7-candidate-revision-created", view, nil)
	return uri, view, nil
}

func (n *Node) processInteractiveRevisionV7(ctx context.Context, raw string) (string, invite.InteractiveSession, error) {
	sessionID, err := invite.InteractiveV7MessageSessionID(raw)
	if err != nil {
		return "", invite.InteractiveSession{}, err
	}
	n.interactiveMu.Lock()
	entry := n.interactiveSessions[sessionID]
	if entry == nil || entry.v4 == nil || entry.v4.invite == nil || entry.v4.accept == nil || entry.v5 == nil ||
		entry.v5.inviteV6Protocol != invite.InteractiveSessionV7ProtocolID || entry.view.Direction != "responder" ||
		entry.v5.v7Phase == "authenticated" || n.sessionExpiredLocked(entry, n.wallNow()) {
		n.interactiveMu.Unlock()
		return "", invite.InteractiveSession{}, errors.New("candidate revision has no active consented v7 session")
	}
	inviteURI, acceptURI := entry.v5.v7InviteURI, entry.v5.v7AcceptURI
	lastRevision := entry.v5.v7RemoteRevision
	if entry.v5.v7UpdateURI == raw && entry.v5.v7ReadinessURI != "" {
		ready, view := entry.v5.v7ReadinessURI, n.sessionViewLocked(entry, n.wallNow())
		n.interactiveMu.Unlock()
		return ready, view, nil
	}
	n.interactiveMu.Unlock()
	update, err := invite.ParseInteractiveCandidateRevisionV7URI(raw, inviteURI, acceptURI, n.host.ID(), lastRevision)
	if err != nil {
		return "", n.interactiveSession(sessionID), err
	}
	freshnessReceivedElapsed := n.monotonicElapsed()
	freshness, err := invite.InteractiveV7SnapshotFreshnessAt(update.Sender, sessionID, update.State,
		update.ICE, update.Predictions, update.Profile, n.wallNow())
	if err != nil {
		return "", n.interactiveSession(sessionID), err
	}
	n.interactiveMu.Lock()
	entry = n.interactiveSessions[sessionID]
	if entry == nil || entry.v4 == nil || entry.v5 == nil || entry.v5.v7RemoteRevision != lastRevision || n.sessionExpiredLocked(entry, n.wallNow()) {
		n.interactiveMu.Unlock()
		return "", n.interactiveSession(sessionID), errors.New("v7 session changed while validating candidate revision")
	}
	if entry.v4.proofResponseWritesPending > 0 {
		n.interactiveMu.Unlock()
		return "", n.interactiveSession(sessionID), errors.New("v7 proof response write is still in progress; candidate revision was not consumed")
	}
	if entry.v4.proofResponseSent {
		entry.v5.v7RemoteRevision = update.Revision
		entry.v5.v7UpdateURI = raw
		entry.view.CandidateSequence = update.Revision
		entry.view.UpdatedAt = n.wallNow()
		view := n.sessionViewLocked(entry, n.wallNow())
		n.interactiveMu.Unlock()
		return "", view, nil
	}
	n.interactiveMu.Unlock()
	pausedAttempt, err := n.pauseInteractiveV7Planner(sessionID)
	if err != nil {
		n.interactiveMu.Lock()
		entry := n.interactiveSessions[sessionID]
		if entry != nil && entry.v4 != nil && entry.v4.proofResponseSent {
			entry.v5.v7RemoteRevision = update.Revision
			entry.v5.v7UpdateURI = raw
			entry.view.CandidateSequence = update.Revision
			entry.view.UpdatedAt = n.wallNow()
			view := n.sessionViewLocked(entry, n.wallNow())
			n.interactiveMu.Unlock()
			return "", view, nil
		}
		view := invite.InteractiveSession{}
		if entry != nil {
			view = n.sessionViewLocked(entry, n.wallNow())
		}
		n.interactiveMu.Unlock()
		return "", view, err
	}
	if err := n.expireInteractiveV5ICEForRefresh(sessionID); err != nil {
		return "", n.interactiveSession(sessionID), err
	}
	state, deadlines, err := n.localInteractiveCandidateStateV3(ctx)
	if err != nil {
		return "", n.interactiveSession(sessionID), err
	}
	initialCandidateCount := len(state.Candidates)
	localICE, engine, socketIndex, socketID, socketGeneration, networkGeneration, gatherErr := n.gatherInteractiveV7ICE(ctx, sessionID, "controlled", &state, deadlines)
	if gatherErr != nil {
		localICE = invite.InteractiveICEParametersV5{}
	}
	if err := n.attachInteractiveV5Local(sessionID, invite.InteractiveV5Digest(inviteURI), localICE, engine, socketIndex, socketID, socketGeneration, networkGeneration); err != nil {
		if engine != nil {
			_ = engine.Close()
		}
		return "", n.interactiveSession(sessionID), err
	}
	if freshness.ICERemaining > 0 && update.ICE.Available {
		if err := n.attachInteractiveV5Remote(sessionID, invite.InteractiveV5Digest(inviteURI), invite.InteractiveV5Digest(acceptURI), acceptURI,
			update.Sender, update.ICE); err != nil {
			n.expireInteractiveV5ICE(sessionID, "v7 revision remote ICE binding failed")
			return "", n.interactiveSession(sessionID), err
		}
	}
	predictions := n.interactiveV6Predictions(sessionID)
	profile := n.interactiveV7ConnectivityProfile(sessionID, interactiveV7TranscriptDigestNode(inviteURI, acceptURI), state, localICE, predictions)
	issued, err := interactiveV7SnapshotIssuedAt(profile)
	if err != nil {
		if engine != nil {
			_ = engine.Close()
		}
		return "", n.interactiveSession(sessionID), err
	}
	interactiveV7AdjustCoordinatorCapabilities(&profile, n.interactiveV7CoordinatorSnapshotAt(sessionID, issued))
	readiness, err := invite.NewInteractiveReadinessV7(n.host.Peerstore().PrivKey(n.host.ID()), inviteURI, acceptURI,
		raw, state, localICE, predictions, profile, issued)
	if err != nil {
		if engine != nil {
			_ = engine.Close()
		}
		return "", n.interactiveSession(sessionID), err
	}
	readinessURI, err := invite.FormatInteractiveReadinessV7URI(readiness, inviteURI, acceptURI, raw)
	if err != nil {
		if engine != nil {
			_ = engine.Close()
		}
		return "", n.interactiveSession(sessionID), err
	}
	n.recordInteractiveV7SignedCandidateAdditions(sessionID, len(state.Candidates)-initialCandidateCount)
	n.recordInteractiveV7Capabilities(sessionID, "local", readiness.Profile)
	n.recordInteractiveV7RelayCandidateSnapshot(sessionID, "readiness-signed", "local", state, nil, "signed")
	n.interactiveMu.Lock()
	entry = n.interactiveSessions[sessionID]
	if entry == nil || entry.v4 == nil || entry.v5 == nil || entry.v5.v7RemoteRevision != lastRevision || entry.v4.checksRunning || n.sessionExpiredLocked(entry, n.wallNow()) {
		n.interactiveMu.Unlock()
		n.expireInteractiveV5ICE(sessionID, "v7 session changed while preparing readiness")
		return "", n.interactiveSession(sessionID), errors.New("v7 session changed while preparing readiness")
	}
	if entry.v4.proofResponseWritesPending > 0 || entry.v4.proofResponseSent {
		if entry.v4.proofResponseSent {
			entry.v5.v7RemoteRevision = update.Revision
			entry.v5.v7UpdateURI = raw
			entry.view.CandidateSequence = update.Revision
			entry.view.UpdatedAt = n.wallNow()
			n.sessionViewLocked(entry, n.wallNow())
			n.interactiveMu.Unlock()
			n.expireInteractiveV5ICE(sessionID, "v7 proof completed before candidate revision installation")
			return "", n.interactiveSession(sessionID), nil
		}
		n.interactiveMu.Unlock()
		n.expireInteractiveV5ICE(sessionID, "v7 candidate refresh overlapped proof response write")
		return "", n.interactiveSession(sessionID), errors.New("v7 proof response write is still in progress; candidate revision was not consumed")
	}
	entry.v4.candidateOverrides[update.Sender] = update.State
	entry.v4.candidateOverrides[n.host.ID().String()] = state
	n.anchorInteractiveV4CandidatesLocked(entry, update.State, nil, true)
	n.anchorInteractiveV4CandidatesLocked(entry, state, deadlines, false)
	n.refreshInteractiveV7LocalCandidateDeadlinesLocked(entry, state, deadlines)
	n.refreshInteractiveV7RemoteCandidateDeadlinesLocked(entry, update.State, freshness.CandidateRemaining, freshnessReceivedElapsed)
	entry.v5.v7RemoteRevision = update.Revision
	entry.v5.v7LocalRelayFingerprint = interactiveV7RelayCandidateFingerprint(state)
	entry.v5.v7RelayRefreshPending = false
	entry.view.RelayCandidateRefreshStatus = ""
	entry.v5.v7FallbackStarted = true
	entry.v5.v7UpdateURI = raw
	entry.v5.v7ReadinessURI = readinessURI
	entry.v5.v7ReadyURI = ""
	entry.v5.v7ReadyAckURI = ""
	entry.v5.v7Phase = "waiting for readiness acknowledgement"
	entry.view.CandidateSequence = update.Revision
	entry.view.State = "signed candidate refresh accepted · responder readiness prepared"
	entry.view.UpdatedAt = n.wallNow()
	n.interactiveMu.Unlock()
	n.installInteractiveV7RemoteICEDeadline(sessionID, freshness.ICERemaining, update.ICE.Available)
	n.installInteractiveV7Profile(sessionID, update.Profile, freshness)
	n.installInteractiveV7Predictions(sessionID, invite.InteractiveV5Digest(inviteURI), invite.InteractiveV5Digest(acceptURI), update.Sender, update.Predictions, freshness.PredictionRemaining)
	if gatherErr != nil {
		n.setInteractiveV5ICEStatus(sessionID, "unavailable · existing connectivity fallback", gatherErr)
	}
	if pausedAttempt {
		err = n.resumeInteractiveV7Attempt(sessionID)
	} else {
		err = n.beginInteractiveV7Attempt(sessionID)
	}
	if err != nil {
		return "", n.interactiveSession(sessionID), err
	}
	if err := n.startInteractiveV4Checks(sessionID); err != nil {
		n.endInteractiveV61Attempt(sessionID)
		return "", n.interactiveSession(sessionID), err
	}
	view := n.interactiveSession(sessionID)
	n.emitInteractive("interactive-v7-candidate-revision-received", view, nil)
	n.emitInteractive("interactive-v7-readiness-created", view, nil)
	return readinessURI, view, nil
}

func (n *Node) processInteractiveReadinessV7(ctx context.Context, raw string) (string, invite.InteractiveSession, error) {
	sessionID, err := invite.InteractiveV7MessageSessionID(raw)
	if err != nil {
		return "", invite.InteractiveSession{}, err
	}
	n.interactiveMu.Lock()
	entry := n.interactiveSessions[sessionID]
	if entry == nil || entry.v4 == nil || entry.v4.invite == nil || entry.v4.accept == nil || entry.v5 == nil ||
		entry.v5.inviteV6Protocol != invite.InteractiveSessionV7ProtocolID || n.sessionExpiredLocked(entry, n.wallNow()) {
		n.interactiveMu.Unlock()
		return "", invite.InteractiveSession{}, errors.New("readiness message has no active v7 session")
	}
	inviteURI, acceptURI, updateURI := entry.v5.v7InviteURI, entry.v5.v7AcceptURI, entry.v5.v7UpdateURI
	direction, readyURI, ackURI, expectedPeer := entry.view.Direction, entry.v5.v7ReadinessURI, entry.v5.v7ReadyAckURI, entry.view.PeerID
	if ackURI != "" {
		if direction == "responder" {
			if ackURI != raw {
				n.interactiveMu.Unlock()
				return "", invite.InteractiveSession{}, fmt.Errorf("%w: v7 readiness acknowledgement changed after use", invite.ErrReplayDetected)
			}
			view := n.sessionViewLocked(entry, n.wallNow())
			n.interactiveMu.Unlock()
			return "", view, nil
		}
		if entry.v5.v7ReadyURI == raw {
			view := n.sessionViewLocked(entry, n.wallNow())
			n.interactiveMu.Unlock()
			return ackURI, view, nil
		}
		n.interactiveMu.Unlock()
		return "", invite.InteractiveSession{}, fmt.Errorf("%w: v7 readiness offer changed after acknowledgement", invite.ErrReplayDetected)
	}
	n.interactiveMu.Unlock()
	if direction == "initiator" {
		ready, err := invite.ParseInteractiveReadinessV7URI(raw, inviteURI, acceptURI, updateURI, n.host.ID())
		if err != nil {
			return "", n.interactiveSession(sessionID), err
		}
		freshnessReceivedElapsed := n.monotonicElapsed()
		freshness, err := invite.InteractiveV7SnapshotFreshnessAt(ready.Sender, sessionID, ready.State,
			ready.ICE, ready.Predictions, ready.Profile, n.wallNow())
		if err != nil {
			return "", n.interactiveSession(sessionID), err
		}
		if ready.Sender != confirmedV7Peer(expectedPeer) {
			return "", n.interactiveSession(sessionID), errors.New("readiness signer differs from the explicitly confirmed v7 responder")
		}
		n.interactiveMu.Lock()
		entry = n.interactiveSessions[sessionID]
		if entry == nil || entry.v4 == nil || entry.v5 == nil || n.sessionExpiredLocked(entry, n.wallNow()) {
			n.interactiveMu.Unlock()
			return "", n.interactiveSession(sessionID), errors.New("v7 session changed while validating readiness")
		}
		if entry.v4.proofResponseWritesPending > 0 {
			n.interactiveMu.Unlock()
			return "", n.interactiveSession(sessionID), errors.New("v7 proof response write is still in progress; readiness was not consumed")
		}
		if entry.v4.proofResponseSent || entry.v5.v7Phase == "authenticated" {
			view := n.sessionViewLocked(entry, n.wallNow())
			n.interactiveMu.Unlock()
			return "", view, nil
		}
		n.interactiveMu.Unlock()
		if !n.interactiveV7LocalSnapshotCurrent(sessionID) {
			if _, err := n.pauseInteractiveV7Planner(sessionID); err != nil {
				return "", n.interactiveSession(sessionID), err
			}
			state, deadlines, stateErr := n.localInteractiveCandidateStateV3(ctx)
			if stateErr != nil {
				return "", n.interactiveSession(sessionID), stateErr
			}
			if err := n.expireInteractiveV5ICEForRefresh(sessionID); err != nil {
				return "", n.interactiveSession(sessionID), err
			}
			return n.createInteractiveV7Revision(ctx, sessionID, state, deadlines, ready.ICE)
		}
		_, err = n.pauseInteractiveV7Planner(sessionID)
		if err != nil {
			return "", n.interactiveSession(sessionID), err
		}
		if !n.interactiveV7LocalSnapshotCurrent(sessionID) {
			return "", n.interactiveSession(sessionID), errors.New("local v7 candidate or socket generation changed while accepting readiness")
		}
		n.interactiveMu.Lock()
		entry = n.interactiveSessions[sessionID]
		if entry == nil || entry.v4 == nil || entry.v5 == nil || entry.v5.v7UpdateURI != updateURI ||
			n.sessionExpiredLocked(entry, n.wallNow()) || entry.v4.proofResponseWritesPending > 0 || entry.v4.proofResponseSent {
			n.interactiveMu.Unlock()
			return "", n.interactiveSession(sessionID), errors.New("v7 proof or session state changed while pausing for readiness")
		}
		if entry.v5.v7ReadyURI != "" && entry.v5.v7ReadyURI != raw {
			n.interactiveMu.Unlock()
			return "", n.interactiveSession(sessionID), fmt.Errorf("%w: responder readiness changed for the current revision", invite.ErrReplayDetected)
		}
		if entry.v5.v7ReadyURI == raw && entry.v5.v7ReadyAckURI == "" && entry.v5.v7Phase == "readiness installing" {
			n.interactiveMu.Unlock()
			return "", n.interactiveSession(sessionID), errors.New("v7 responder readiness is already being installed")
		}
		entry.v5.v7ReadyURI = raw
		entry.v5.v7Phase = "readiness installing"
		n.interactiveMu.Unlock()
		if err := n.attachInteractiveV5Remote(sessionID, invite.InteractiveV5Digest(inviteURI), invite.InteractiveV5Digest(acceptURI), acceptURI, ready.Sender, ready.ICE); err != nil {
			return "", n.interactiveSession(sessionID), err
		}
		n.interactiveMu.Lock()
		entry = n.interactiveSessions[sessionID]
		if entry == nil || entry.v4 == nil || entry.v5 == nil || entry.v5.v7UpdateURI != updateURI || entry.v4.checksRunning ||
			n.sessionExpiredLocked(entry, n.wallNow()) || entry.v4.proofResponseWritesPending > 0 || entry.v4.proofResponseSent {
			n.interactiveMu.Unlock()
			return "", n.interactiveSession(sessionID), errors.New("v7 session changed before readiness acknowledgement")
		}
		entry.v4.candidateOverrides[ready.Sender] = ready.State
		n.anchorInteractiveV4CandidatesLocked(entry, ready.State, nil, true)
		n.refreshInteractiveV7RemoteCandidateDeadlinesLocked(entry, ready.State, freshness.CandidateRemaining, freshnessReceivedElapsed)
		entry.v5.v7RelayRefreshPending = false
		entry.view.RelayCandidateRefreshStatus = ""
		entry.v5.v7FallbackStarted = true
		entry.v5.v7Phase = "revision received"
		entry.view.State = "signed responder readiness accepted · shared Genesis resuming"
		entry.view.UpdatedAt = n.wallNow()
		n.interactiveMu.Unlock()
		n.installInteractiveV7RemoteICEDeadline(sessionID, freshness.ICERemaining, ready.ICE.Available)
		n.installInteractiveV7Profile(sessionID, ready.Profile, freshness)
		n.installInteractiveV7Predictions(sessionID, invite.InteractiveV5Digest(inviteURI), invite.InteractiveV5Digest(acceptURI), ready.Sender, ready.Predictions, freshness.PredictionRemaining)
		ack, err := invite.NewInteractiveReadinessAckV7(n.host.Peerstore().PrivKey(n.host.ID()), inviteURI, acceptURI, updateURI, raw)
		if err != nil {
			return "", n.interactiveSession(sessionID), err
		}
		ackURI, err := invite.FormatInteractiveReadinessAckV7URI(ack, inviteURI, acceptURI, updateURI, raw)
		if err != nil {
			return "", n.interactiveSession(sessionID), err
		}
		n.interactiveMu.Lock()
		entry = n.interactiveSessions[sessionID]
		resumeExistingAttempt := entry != nil && entry.v4 != nil && entry.v4.checkDeadlineSet
		n.interactiveMu.Unlock()
		if resumeExistingAttempt {
			err = n.resumeInteractiveV7Attempt(sessionID)
		} else {
			err = n.beginInteractiveV7Attempt(sessionID)
		}
		if err != nil {
			return "", n.interactiveSession(sessionID), err
		}
		if err := n.startInteractiveV4Checks(sessionID); err != nil {
			n.endInteractiveV61Attempt(sessionID)
			return ackURI, n.interactiveSession(sessionID), err
		}
		n.interactiveMu.Lock()
		if current := n.interactiveSessions[sessionID]; current != nil && current.v5 != nil {
			current.v5.v7ReadyAckURI = ackURI
			current.v5.v7FallbackStarted = true
			current.v5.v7Phase = "attempt started"
		}
		n.interactiveMu.Unlock()
		view := n.interactiveSession(sessionID)
		n.emitInteractive("interactive-v7-readiness-ack-created", view, nil)
		return ackURI, view, nil
	}

	ack, err := invite.ParseInteractiveReadinessAckV7URI(raw, inviteURI, acceptURI, updateURI, readyURI, n.host.ID())
	if err != nil {
		return "", n.interactiveSession(sessionID), err
	}
	if ack.Sender != confirmedV7Peer(expectedPeer) {
		return "", n.interactiveSession(sessionID), errors.New("readiness acknowledgement signer differs from the explicitly confirmed v7 initiator")
	}
	n.interactiveMu.Lock()
	entry = n.interactiveSessions[sessionID]
	if entry == nil || entry.v4 == nil || entry.v5 == nil || n.sessionExpiredLocked(entry, n.wallNow()) {
		n.interactiveMu.Unlock()
		return "", n.interactiveSession(sessionID), errors.New("v7 session changed while validating readiness acknowledgement")
	}
	if entry.v4.proofResponseWritesPending > 0 {
		n.interactiveMu.Unlock()
		return "", n.interactiveSession(sessionID), errors.New("v7 proof response write is still in progress; readiness acknowledgement was not consumed")
	}
	if entry.v4.proofResponseSent || entry.v5.v7Phase == "authenticated" {
		view := n.sessionViewLocked(entry, n.wallNow())
		n.interactiveMu.Unlock()
		return "", view, nil
	}
	n.interactiveMu.Unlock()
	if !n.interactiveV7LocalSnapshotCurrent(sessionID) {
		return "", n.interactiveSession(sessionID), errors.New("local v7 readiness snapshot expired; exchange a fresh candidate revision")
	}
	n.interactiveMu.Lock()
	if current := n.interactiveSessions[sessionID]; current != nil && current.v5 != nil {
		current.v5.v7ReadyAckURI = raw
		current.v5.v7FallbackStarted = true
	}
	n.interactiveMu.Unlock()
	view := n.interactiveSession(sessionID)
	n.emitInteractive("interactive-v7-readiness-ack-accepted", view, nil)
	return "", view, nil
}

func (n *Node) setInteractiveV7ParentLifetime(sessionID string, issuedAt time.Time, deadlineElapsed time.Duration) error {
	if issuedAt.IsZero() || deadlineElapsed <= n.monotonicElapsed() {
		return fmt.Errorf("%w: v7 parent Invite issue point is unavailable", invite.ErrSessionExpired)
	}
	expires := issuedAt.Add(invite.InteractiveV7ParentLifetime)
	n.interactiveMu.Lock()
	defer n.interactiveMu.Unlock()
	entry := n.interactiveSessions[sessionID]
	if entry == nil || entry.v4 == nil || entry.v5 == nil || entry.v5.inviteV6Protocol != invite.InteractiveSessionV7ProtocolID {
		return errors.New("active v7 session is unavailable")
	}
	entry.v5.v6ParentExpiresAt = expires
	entry.v5.v6ParentExpiryElapsed = deadlineElapsed
	connectExpiry := deadlineElapsed + invite.InteractiveV7ConnectWindow
	entry.localExpiryElapsed, entry.localExpirySet = connectExpiry, true
	entry.v4.manualDeadlineElapsed = connectExpiry
	entry.view.IssuedAt, entry.view.ExpiresAt, entry.view.UpdatedAt = issuedAt, expires, n.wallNow()
	n.interactiveStarted[sessionID] = connectExpiry
	return nil
}

func (n *Node) beginInteractiveV7Attempt(sessionID string) error {
	n.interactiveMu.Lock()
	defer n.interactiveMu.Unlock()
	entry := n.interactiveSessions[sessionID]
	if entry == nil || entry.v4 == nil || entry.v5 == nil || entry.v5.inviteV6Protocol != invite.InteractiveSessionV7ProtocolID ||
		entry.v4.proofResponseWritesPending > 0 || entry.v4.proofResponseSent ||
		entry.v5.v7Phase != "readiness acknowledged" && entry.v5.v7Phase != "waiting for readiness acknowledgement" &&
			entry.v5.v7Phase != "revision sent" && entry.v5.v7Phase != "revision received" ||
		entry.v5.v6ParentExpiryElapsed <= n.monotonicElapsed() || entry.v5.v6AttemptActive || n.sessionExpiredLocked(entry, n.wallNow()) {
		return fmt.Errorf("%w: v7 participants have not completed bounded session readiness", invite.ErrSessionExpired)
	}
	deadline := n.monotonicElapsed() + invite.InteractiveV7ConnectWindow
	connectExpiry := entry.v5.v6ParentExpiryElapsed + invite.InteractiveV7ConnectWindow
	if deadline > connectExpiry {
		deadline = connectExpiry
	}
	if deadline <= n.monotonicElapsed() {
		return fmt.Errorf("%w: v7 connectivity window expired", invite.ErrSessionExpired)
	}
	entry.v5.v6AttemptActive = true
	entry.v5.v6AttemptDeadline = deadline
	entry.localExpiryElapsed, entry.localExpirySet = connectExpiry, true
	entry.v4.manualDeadlineElapsed = connectExpiry
	entry.v4.checkDeadlineElapsed, entry.v4.checkDeadlineSet = deadline, true
	entry.v4.manualDeadlineElapsed = deadline
	entry.v5.v7Phase = "connecting"
	return nil
}

// pauseInteractiveV7Planner cancels one existing shared-worker run so a fresh
// signed revision can replace stale evidence. The parent attempt deadline and
// accumulated dial count remain unchanged; the caller must resume that same
// window rather than starting a new one.
func (n *Node) pauseInteractiveV7Planner(sessionID string) (bool, error) {
	n.interactiveMu.Lock()
	entry := n.interactiveSessions[sessionID]
	if entry == nil || entry.v4 == nil || entry.v5 == nil ||
		entry.v5.inviteV6Protocol != invite.InteractiveSessionV7ProtocolID || entry.v5.v7Phase == "authenticated" ||
		entry.v4.proofResponseWritesPending > 0 || entry.v4.proofResponseSent {
		n.interactiveMu.Unlock()
		return false, errors.New("v7 planner cannot be paused for a changed or completed session")
	}
	if !entry.v4.checksRunning {
		n.interactiveMu.Unlock()
		return false, nil
	}
	cancel, done := entry.cancel, entry.v4.checksDone
	entry.v5.v7PlannerPauseRequested = true
	n.interactiveMu.Unlock()
	defer func() {
		n.interactiveMu.Lock()
		if current := n.interactiveSessions[sessionID]; current != nil && current.v5 != nil {
			current.v5.v7PlannerPauseRequested = false
		}
		n.interactiveMu.Unlock()
	}()
	if cancel == nil || done == nil {
		return false, errors.New("v7 planner cancellation state is incomplete")
	}
	cancel()
	timer := time.NewTimer(operationTimeout)
	defer timer.Stop()
	select {
	case <-done:
		return true, nil
	case <-timer.C:
		return false, errors.New("v7 shared planner did not stop after cancellation")
	case <-n.ctx.Done():
		return false, errors.New("node closed while pausing v7 planner")
	}
}

func (n *Node) resumeInteractiveV7Attempt(sessionID string) error {
	n.interactiveMu.Lock()
	defer n.interactiveMu.Unlock()
	entry := n.interactiveSessions[sessionID]
	phaseCanResume := entry != nil && entry.v5 != nil &&
		(entry.v5.v7Phase == "revision sent" || entry.v5.v7Phase == "revision received" ||
			entry.v5.v7Phase == "waiting for readiness acknowledgement")
	if entry == nil || entry.v4 == nil || entry.v5 == nil || entry.v5.inviteV6Protocol != invite.InteractiveSessionV7ProtocolID ||
		entry.v4.proofResponseWritesPending > 0 || entry.v4.proofResponseSent ||
		!phaseCanResume || entry.v5.v6AttemptActive || !entry.v4.checkDeadlineSet ||
		n.sessionExpiredLocked(entry, n.wallNow()) {
		return fmt.Errorf("%w: v7 attempt cannot resume from its current state", invite.ErrSessionExpired)
	}
	now := n.monotonicElapsed()
	if entry.v4.checkDeadlineElapsed <= now || entry.v5.v6AttemptDeadline != entry.v4.checkDeadlineElapsed {
		return fmt.Errorf("%w: original v7 connectivity deadline expired during revision exchange", invite.ErrSessionExpired)
	}
	entry.v5.v6AttemptActive = true
	entry.v4.manualDeadlineElapsed = entry.v4.checkDeadlineElapsed
	entry.v5.v7Phase = "connecting"
	entry.view.State = "fresh signed candidate revision · shared Genesis resumed"
	entry.view.UpdatedAt = n.wallNow()
	return nil
}

func (n *Node) beginInteractiveV7FastAttempt(sessionID string) error {
	n.interactiveMu.Lock()
	defer n.interactiveMu.Unlock()
	entry := n.interactiveSessions[sessionID]
	if entry == nil || entry.v4 == nil || entry.v5 == nil || entry.v5.inviteV6Protocol != invite.InteractiveSessionV7ProtocolID ||
		entry.v4.proofResponseWritesPending > 0 || entry.v4.proofResponseSent ||
		(entry.v5.v7Phase != "fast-path-eligible" && entry.v5.v7Phase != "fast-path-confirmed") ||
		entry.v5.v6ParentExpiryElapsed <= n.monotonicElapsed() || entry.v5.v6AttemptActive || n.sessionExpiredLocked(entry, n.wallNow()) {
		return fmt.Errorf("%w: v7 fast path is unavailable or its bounded window has expired", invite.ErrSessionExpired)
	}
	now := n.monotonicElapsed()
	deadline := now + invite.InteractiveV7ConnectWindow
	parentLimit := entry.v5.v6ParentExpiryElapsed + invite.InteractiveV7ConnectWindow
	if deadline > parentLimit {
		deadline = parentLimit
	}
	if deadline <= now {
		return fmt.Errorf("%w: v7 fast path connectivity window expired", invite.ErrSessionExpired)
	}
	entry.v5.v6AttemptActive = true
	entry.v5.v6AttemptDeadline = deadline
	entry.localExpiryElapsed = parentLimit
	entry.localExpirySet = true
	entry.v4.checkDeadlineElapsed = deadline
	entry.v4.checkDeadlineSet = true
	entry.v4.manualDeadlineElapsed = deadline
	entry.v5.v7Phase = "connecting"
	return nil
}

func (n *Node) interactiveV7LocalSnapshotCurrent(sessionID string) bool {
	n.interactiveMu.Lock()
	entry := n.interactiveSessions[sessionID]
	if entry == nil || entry.v5 == nil || entry.v4 == nil {
		n.interactiveMu.Unlock()
		return false
	}
	id := n.host.ID().String()
	state, ok := entry.v4.candidateOverrides[id]
	if !ok {
		if entry.view.Direction == "initiator" && entry.v4.invite != nil {
			state = entry.v4.invite.State
		} else if entry.v4.accept != nil {
			state = entry.v4.accept.State
		}
	}
	elapsed := n.monotonicElapsed()
	fresh := len(state.Candidates) == 0
	for _, candidate := range state.Candidates {
		if entry.candidateExpiryElapsed[interactiveV4CandidateDeadlineKey(id, candidate.ObservationID)] <= elapsed {
			fresh = false
			break
		}
		fresh = true
	}
	generation, socketGeneration, socketID, socketIndex := entry.v5.networkGeneration, entry.v5.socketGeneration, entry.v5.socketID, entry.v5.socketIndex
	localICEAvailable := entry.v5.localICE.Available
	iceDeadline := entry.v5.deadlineElapsed
	engineAvailable := entry.v5.engine != nil
	if generation == 0 {
		generation = state.NetworkGeneration
	}
	n.interactiveMu.Unlock()
	if !fresh || generation == 0 || state.NetworkGeneration != generation || n.currentNetworkGeneration(n.wallNow()) != generation {
		return false
	}
	if !localICEAvailable {
		return true // Ordinary candidates still permit Direct and Relay fallbacks.
	}
	return n.stun != nil && n.stun.NetworkGeneration() == generation && engineAvailable && iceDeadline > elapsed && socketGeneration != 0 &&
		n.currentSocketGenerations()[socketID] == socketGeneration && socketIndex >= 0 && socketID == n.stunSocketID(socketIndex)
}

// A new v7 signed revision may repeat the stable observation ID of an active
// local listener while carrying a freshly collected expiry. The v4 helper
// intentionally preserves first-seen deadlines; v7 must advance only local
// candidate deadlines that the collector independently revalidated and
// returned with an explicit fresh monotonic deadline. Remote observations are
// never extended here.
func (n *Node) refreshInteractiveV7LocalCandidateDeadlinesLocked(entry *interactiveSessionEntry,
	state invite.InteractiveCandidateStateV3, deadlines map[string]time.Duration) {
	if entry == nil || entry.v4 == nil || len(deadlines) == 0 {
		return
	}
	if entry.candidateExpiryElapsed == nil {
		entry.candidateExpiryElapsed = make(map[string]time.Duration)
	}
	now := n.monotonicElapsed()
	for _, candidate := range state.Candidates {
		deadline, ok := deadlines[candidate.ObservationID]
		if ok && deadline > now {
			entry.candidateExpiryElapsed[interactiveV4CandidateDeadlineKey(state.PeerID, candidate.ObservationID)] = deadline
		}
	}
}

func (n *Node) interactiveV7StateWithCurrentFreshness(sessionID string, state invite.InteractiveCandidateStateV3,
	collectedDeadlines ...map[string]time.Duration) (invite.InteractiveCandidateStateV3, error) {
	stableListeners := make(map[string]struct{})
	if n != nil && n.host != nil {
		for _, address := range n.host.Network().ListenAddresses() {
			if publicInviteEndpoint(address) {
				stableListeners[address.String()] = struct{}{}
			}
		}
	}
	currentGeneration := n.currentNetworkGeneration(n.wallNow())
	n.interactiveMu.Lock()
	defer n.interactiveMu.Unlock()
	entry := n.interactiveSessions[sessionID]
	if entry == nil || entry.v4 == nil || entry.candidateExpiryElapsed == nil {
		return invite.InteractiveCandidateStateV3{}, errors.New("v7 candidate freshness state is unavailable")
	}
	elapsed := n.monotonicElapsed()
	for index := range state.Candidates {
		candidate := &state.Candidates[index]
		key := interactiveV4CandidateDeadlineKey(state.PeerID, candidate.ObservationID)
		deadline := entry.candidateExpiryElapsed[key]
		if len(collectedDeadlines) > 0 && collectedDeadlines[0] != nil {
			if collectedDeadline := collectedDeadlines[0][candidate.ObservationID]; collectedDeadline > 0 &&
				(deadline == 0 || collectedDeadline < deadline) {
				// Candidate collection retains the source's monotonic expiry. Use
				// it for a newly observed item before the signed snapshot anchors
				// that deadline into session state.
				deadline = collectedDeadline
			}
		}
		if candidate.Source == "listener" && candidate.Claim == "observed-unverified" &&
			candidate.NetworkGeneration != 0 && candidate.NetworkGeneration == currentGeneration {
			if address, err := ma.NewMultiaddr(candidate.Multiaddr); err == nil {
				base, target := peer.SplitAddr(address)
				if base != nil && target.String() == state.PeerID {
					if _, stillListening := stableListeners[base.String()]; stillListening {
						// The listener is actively rechecked at signing time and remains
						// bound to this network generation. This extends only the stable
						// listener hint; observed mappings retain their signed lease.
						deadline = elapsed + invite.InteractiveV7ParentLifetime
						entry.candidateExpiryElapsed[key] = deadline
					}
				}
			}
		}
		remaining := deadline - elapsed
		millis := uint64(remaining / time.Millisecond)
		if deadline <= elapsed || millis == 0 {
			return invite.InteractiveCandidateStateV3{}, fmt.Errorf("v7 candidate freshness is unavailable for candidate %d", index)
		}
		if millis > uint64(invite.InteractiveV7MaxSnapshotTTL/time.Millisecond) {
			millis = uint64(invite.InteractiveV7MaxSnapshotTTL / time.Millisecond)
		}
		candidate.FreshnessTTLMillis = uint32(millis)
	}
	return state, nil
}

// The compact timestamp-free v4 candidate core is protected by the v7
// signature. Its signed remaining TTL is transferred to a local monotonic
// deadline without applying the shorter legacy v6 freshness ceiling.
// A newer signed revision replaces these deadlines; the initial offline
// Invite/Accept snapshots are deliberately never installed as fresh.
func (n *Node) refreshInteractiveV7RemoteCandidateDeadlinesLocked(entry *interactiveSessionEntry, state invite.InteractiveCandidateStateV3,
	remaining map[string]time.Duration, receivedElapsed time.Duration) {
	if entry == nil || entry.candidateExpiryElapsed == nil || state.PeerID == "" {
		return
	}
	now := n.monotonicElapsed()
	if receivedElapsed > now {
		return
	}
	prefix := interactiveV4CandidateDeadlineKey(state.PeerID, "")
	for key := range entry.candidateExpiryElapsed {
		if strings.HasPrefix(key, prefix) {
			delete(entry.candidateExpiryElapsed, key)
		}
	}
	processingElapsed := now - receivedElapsed
	for _, candidate := range state.Candidates {
		ttl := remaining[candidate.ObservationID] - processingElapsed
		if ttl <= 0 {
			continue
		}
		if maximum := time.Duration(invite.InteractiveV7MaxSnapshotTTL); ttl > maximum {
			ttl = maximum
		}
		if entry.v5 != nil && entry.v5.v6ParentExpiryElapsed > 0 {
			parentRemaining := entry.v5.v6ParentExpiryElapsed - now
			if parentRemaining <= 0 {
				continue
			}
			if ttl > parentRemaining {
				ttl = parentRemaining
			}
		}
		deadline := now + ttl
		if deadline > now {
			entry.candidateExpiryElapsed[interactiveV4CandidateDeadlineKey(state.PeerID, candidate.ObservationID)] = deadline
		}
	}
}

func (n *Node) expireInteractiveV5ICEForRefresh(sessionID string) error {
	n.interactiveMu.Lock()
	entry := n.interactiveSessions[sessionID]
	if entry == nil || entry.v5 == nil || entry.v4 == nil || entry.v4.checksRunning || n.sessionExpiredLocked(entry, n.wallNow()) {
		n.interactiveMu.Unlock()
		return errors.New("v7 session cannot refresh connectivity state while inactive or checks are running")
	}
	n.interactiveMu.Unlock()
	n.expireInteractiveV5ICE(sessionID, "v7 candidate refresh")
	return nil
}

func (n *Node) installInteractiveV7RemoteICEDeadline(sessionID string, remaining time.Duration, available bool) {
	if !available {
		return
	}
	n.interactiveMu.Lock()
	defer n.interactiveMu.Unlock()
	entry := n.interactiveSessions[sessionID]
	if entry == nil || entry.v5 == nil {
		return
	}
	deadline := n.monotonicElapsed() + remaining
	if remaining <= 0 {
		deadline = n.monotonicElapsed()
	}
	if entry.v5.remoteDeadlineElapsed == 0 || deadline < entry.v5.remoteDeadlineElapsed {
		entry.v5.remoteDeadlineElapsed = deadline
	}
}

func (n *Node) installInteractiveV7Profile(sessionID string, profile invite.ConnectivityProfileV61,
	freshness invite.InteractiveV7SnapshotFreshness) bool {
	n.interactiveMu.Lock()
	defer n.interactiveMu.Unlock()
	entry := n.interactiveSessions[sessionID]
	if entry == nil || entry.v5 == nil || profile.SessionID != sessionID || profile.TTLMillis == 0 || time.Duration(profile.TTLMillis)*time.Millisecond > invite.InteractiveV7MaxSnapshotTTL {
		return false
	}
	state := entry.v5
	state.remoteProfileRequired = true
	now := n.monotonicElapsed()
	state.remoteWebRTCCandidateDeadlines = make(map[string]time.Duration, len(freshness.WebRTCRemaining))
	for _, candidate := range profile.WebRTCDirectCandidates {
		key := candidate.Address + "|" + fmt.Sprint(candidate.OwnerNetworkGeneration)
		remaining := freshness.WebRTCRemaining[key]
		if remaining > 0 {
			state.remoteWebRTCCandidateDeadlines[key] = now + remaining
		}
	}
	copy := profile
	copy.Capabilities = append([]string(nil), profile.Capabilities...)
	copy.EnabledCapabilities = append([]string(nil), profile.EnabledCapabilities...)
	copy.AvailableCapabilities = append([]string(nil), profile.AvailableCapabilities...)
	copy.WebRTCDirectCandidates = append([]invite.WebRTCDirectCandidateV61(nil), profile.WebRTCDirectCandidates...)
	state.remoteProfile = &copy
	state.remoteProfileDeadline = now + freshness.ProfileRemaining
	entry.view.UpdatedAt = n.wallNow()
	return true
}

func (n *Node) installInteractiveV7Predictions(sessionID, inviteDigest, acceptDigest, target string,
	predictions []invite.PredictedCandidateV6, freshness map[string]time.Duration) int {
	if n == nil || n.host == nil {
		return 0
	}
	id, err := peer.Decode(target)
	if err != nil || id == n.host.ID() {
		return 0
	}
	type preparedPrediction struct {
		serialized string
		model      string
		capability string
		remaining  time.Duration
	}
	prepared := make([]preparedPrediction, 0, min(len(predictions), invite.InteractiveV6MaxPredictions))
	seen := make(map[string]struct{}, len(predictions))
	for index := range predictions {
		if len(prepared) >= invite.InteractiveV6MaxPredictions {
			break
		}
		prediction := &predictions[index]
		remaining := freshness[prediction.Candidate]
		capability, modelOK := invite.PredictionCapabilityV7(prediction.Model)
		if remaining <= 0 || remaining > invite.InteractiveV6MaxTTL || prediction.Provenance != "predicted-unverified" ||
			!modelOK || prediction.OwnerNetworkGeneration == 0 || prediction.OwnerSocketGeneration == 0 || prediction.TTLMillis == 0 ||
			prediction.TTLMillis > uint32(invite.InteractiveV6MaxTTL/time.Millisecond) {
			continue
		}
		candidate, err := ice.UnmarshalCandidate(prediction.Candidate)
		if err != nil || candidate == nil || validateInteractiveV5Candidate(candidate, id, n.coordinationCandidatePolicy()) != nil {
			continue
		}
		if _, err := interactiveV5CandidateAddress(candidate); err != nil {
			continue
		}
		if _, duplicate := seen[prediction.Candidate]; duplicate {
			continue
		}
		seen[prediction.Candidate] = struct{}{}
		prepared = append(prepared, preparedPrediction{serialized: prediction.Candidate, model: prediction.Model,
			capability: capability, remaining: remaining})
	}

	nowElapsed := n.monotonicElapsed()
	now := n.wallNow()
	n.interactiveMu.Lock()
	entry := n.interactiveSessions[sessionID]
	if entry == nil || entry.v4 == nil || entry.v5 == nil || entry.v5.inviteV6Protocol != invite.InteractiveSessionV7ProtocolID ||
		entry.v5.inviteDigest != inviteDigest || entry.v5.acceptDigest != acceptDigest || entry.v5.target != id ||
		entry.v5.remoteProfile == nil || entry.v5.remoteProfile.SessionID != sessionID || entry.v5.remoteProfileDeadline <= nowElapsed ||
		n.sessionExpiredLocked(entry, now) {
		n.interactiveMu.Unlock()
		return 0
	}
	state := entry.v5
	// A newly signed v7 snapshot replaces the old prediction portfolio. It
	// must not leave an earlier revision's hints eligible after refresh.
	for _, serialized := range state.remotePredictionOrder {
		delete(state.remoteCandidateModels, serialized)
	}
	state.remotePredictionOrder = nil
	state.remotePredictionDeadlines = make(map[string]time.Duration, len(prepared))
	models := make(map[string]string, len(state.remoteCandidateModels)+len(prepared))
	for serialized, model := range state.remoteCandidateModels {
		if model == "ordinary" {
			models[serialized] = model
		}
	}
	state.remoteCandidateModels = models
	if state.remoteICE.Available {
		ordinary := state.remoteICE.Candidates[:0]
		for _, serialized := range state.remoteICE.Candidates {
			if state.remoteCandidateModels[serialized] == "ordinary" {
				ordinary = append(ordinary, serialized)
			}
		}
		state.remoteICE.Candidates = ordinary
	}
	iceUsable := state.localICE.Available && state.remoteICE.Available && state.engine != nil
	for _, prediction := range prepared {
		if !interactiveV7ProfileHasCapability(state.remoteProfile, prediction.capability) {
			continue
		}
		deadline := nowElapsed + prediction.remaining
		if deadline > state.remoteProfileDeadline {
			deadline = state.remoteProfileDeadline
		}
		if deadline <= nowElapsed {
			continue
		}
		state.remoteCandidateModels[prediction.serialized] = prediction.model
		state.remotePredictionDeadlines[prediction.serialized] = deadline
		state.remotePredictionOrder = append(state.remotePredictionOrder, prediction.serialized)
		// Keep the ICE portfolio behavior when an ICE agent is available, while
		// retaining the same signed hypotheses for the bounded QUIC Direct
		// fallback when candidate gathering or the ICE engine is unavailable.
		if iceUsable && len(state.remoteICE.Candidates) < invite.InteractiveSessionV5MaxICECandidates {
			state.remoteICE.Candidates = append(state.remoteICE.Candidates, prediction.serialized)
		}
	}
	entry.view.ICECandidateCount = len(state.remoteICE.Candidates)
	entry.view.UpdatedAt = now
	installed := len(state.remotePredictionOrder)
	n.interactiveMu.Unlock()
	return installed
}

func interactiveV7ProfileHasCapability(profile *invite.ConnectivityProfileV61, capability string) bool {
	if profile == nil || capability == "" {
		return false
	}
	for _, available := range profile.AvailableCapabilities {
		if available == capability {
			return true
		}
	}
	return false
}

type interactiveV7PredictedDirectCandidate struct {
	serialized      string
	model           string
	predictionIndex int
	candidate       ice.Candidate
	address         ma.Multiaddr
}

func (n *Node) interactiveV7PredictedDirectCandidates(sessionID string, target peer.ID) []interactiveV7PredictedDirectCandidate {
	candidates, _ := n.interactiveV7PredictedDirectCandidatesWithReason(sessionID, target)
	return candidates
}

func (n *Node) interactiveV7PredictedDirectCandidatesWithReason(sessionID string, target peer.ID) ([]interactiveV7PredictedDirectCandidate, string) {
	if n == nil || n.host == nil || target == "" || target == n.host.ID() {
		return nil, "peer-unconfirmed"
	}
	type signedPrediction struct {
		serialized      string
		model           string
		deadline        time.Duration
		predictionIndex int
	}
	n.interactiveMu.Lock()
	entry := n.interactiveSessions[sessionID]
	if entry == nil || entry.v4 == nil || entry.v5 == nil {
		n.interactiveMu.Unlock()
		return nil, "v7-session-unavailable"
	}
	if entry.v5.inviteV6Protocol != invite.InteractiveSessionV7ProtocolID {
		n.interactiveMu.Unlock()
		return nil, "protocol-not-v7"
	}
	if entry.v5.target != target {
		n.interactiveMu.Unlock()
		return nil, "peer-unconfirmed"
	}
	if !entry.v5.remoteProfileRequired || entry.v5.remoteProfile == nil {
		n.interactiveMu.Unlock()
		return nil, "remote-profile-missing"
	}
	elapsed := n.monotonicElapsed()
	if n.sessionExpiredLocked(entry, n.wallNow()) {
		n.interactiveMu.Unlock()
		return nil, "session-expired"
	}
	if !entry.v4.checkDeadlineSet || elapsed >= entry.v4.checkDeadlineElapsed {
		n.interactiveMu.Unlock()
		return nil, "deadline-expired"
	}
	if entry.v5.remoteProfileDeadline <= elapsed {
		n.interactiveMu.Unlock()
		return nil, "stale-observation"
	}
	if !interactiveV7ProfileHasCapability(entry.v5.remoteProfile, "predictive-traversal") {
		n.interactiveMu.Unlock()
		return nil, "capability-disabled"
	}
	if len(entry.v5.remotePredictionOrder) == 0 {
		n.interactiveMu.Unlock()
		return nil, "no-signed-prediction"
	}
	predictions := make([]signedPrediction, 0, min(len(entry.v5.remotePredictionOrder), invite.InteractiveV6MaxPredictions))
	stale := false
	for predictionIndex, serialized := range entry.v5.remotePredictionOrder {
		deadline := entry.v5.remotePredictionDeadlines[serialized]
		model := entry.v5.remoteCandidateModels[serialized]
		if deadline > elapsed && model != "" {
			predictions = append(predictions, signedPrediction{serialized: serialized, model: model, deadline: deadline,
				predictionIndex: predictionIndex})
		} else {
			stale = true
		}
		if len(predictions) >= invite.InteractiveV6MaxPredictions {
			break
		}
	}
	n.interactiveMu.Unlock()
	if len(predictions) == 0 {
		if stale {
			return nil, "stale-observation"
		}
		return nil, "no-signed-prediction"
	}

	result := make([]interactiveV7PredictedDirectCandidate, 0, len(predictions))
	seenAddresses := make(map[string]int, len(predictions))
	policyRejected := false
	for _, prediction := range predictions {
		candidate, err := ice.UnmarshalCandidate(prediction.serialized)
		if err != nil || candidate == nil || validateInteractiveV5Candidate(candidate, target, n.coordinationCandidatePolicy()) != nil {
			policyRejected = true
			continue
		}
		address, err := interactiveV5CandidateAddress(candidate)
		if err != nil {
			policyRejected = true
			continue
		}
		if prediction.deadline <= n.monotonicElapsed() {
			stale = true
			continue
		}
		if previous, duplicate := seenAddresses[address.String()]; duplicate {
			if result[previous].model != prediction.model {
				result[previous].model = ""
			}
			continue
		}
		seenAddresses[address.String()] = len(result)
		result = append(result, interactiveV7PredictedDirectCandidate{serialized: prediction.serialized,
			model: prediction.model, predictionIndex: prediction.predictionIndex, candidate: candidate, address: address})
	}
	if len(result) == 0 {
		if stale {
			return nil, "stale-observation"
		}
		if policyRejected {
			return nil, "candidate-policy-rejected"
		}
		return nil, "no-signed-prediction"
	}
	return result, ""
}

func (n *Node) interactiveV7AuthenticatedPredictionModel(sessionID string, target peer.ID) string {
	if n == nil || n.host == nil || target == "" {
		return ""
	}
	predictions := n.interactiveV7PredictedDirectCandidates(sessionID, target)
	for _, connection := range n.host.Network().ConnsToPeer(target) {
		if connection.RemotePeer() != target || connection.Stat().Limited || transportFor(connection.RemoteMultiaddr()) != "libp2p-quic-v1" {
			continue
		}
		for _, prediction := range predictions {
			if interactiveV5AddressMatchesCandidate(connection.RemoteMultiaddr(), prediction.candidate) {
				return prediction.model
			}
		}
	}
	return ""
}

func (n *Node) interactiveV4StateLocked(entry *interactiveSessionEntry, peerID string) invite.InteractiveCandidateStateV3 {
	if entry == nil || entry.v4 == nil {
		return invite.InteractiveCandidateStateV3{}
	}
	if state, ok := entry.v4.candidateOverrides[peerID]; ok {
		return state
	}
	if entry.v4.invite != nil && entry.v4.invite.Initiator == peerID {
		return entry.v4.invite.State
	}
	if entry.v4.accept != nil && entry.v4.accept.Responder == peerID {
		return entry.v4.accept.State
	}
	return invite.InteractiveCandidateStateV3{}
}

func isInteractiveV61OrV7(protocol string) bool {
	return protocol == invite.InteractiveSessionV61ProtocolID || protocol == invite.InteractiveSessionV7ProtocolID
}

func interactiveV7TranscriptDigestNode(inviteURI, acceptURI string) string {
	// Profile signatures bind to both exact v7 messages. Keep the hash
	// construction in sync with internal/invite's public revision constructors.
	return invite.InteractiveV7TranscriptDigest(inviteURI, acceptURI)
}

func confirmedV7Peer(value string) string { return value }
