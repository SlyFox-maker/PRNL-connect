package node

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"sort"
	"strings"
	"time"

	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peer"
	ma "github.com/multiformats/go-multiaddr"
	ice "github.com/pion/ice/v4"
	"github.com/pornaul/pornaul/internal/coordination"
	"github.com/pornaul/pornaul/internal/iceconnectivity"
	"github.com/pornaul/pornaul/internal/invite"
)

const interactiveV5ICECheckTimeout = 20 * time.Second

// CreateInteractiveInviteV5 adds bounded ICE evidence around a normal signed
// v4 Invite. If ICE gathering is unavailable, v5 carries an unavailable marker
// and the unchanged v4 connectivity paths remain available.
func (n *Node) CreateInteractiveInviteV5(ctx context.Context) (string, invite.InteractiveSession, error) {
	if n == nil || n.ctx == nil || n.ctx.Err() != nil {
		return "", invite.InteractiveSession{}, errors.New("node is not running")
	}
	if ctx == nil {
		ctx = n.ctx
	}
	coreURI, view, err := n.CreateInteractiveInviteV4(ctx)
	if err != nil {
		return "", invite.InteractiveSession{}, err
	}
	core, err := invite.ParseInteractiveInviteV4URI(coreURI)
	if err != nil {
		return "", invite.InteractiveSession{}, err
	}
	local, engine, socketIndex, socketID, socketGeneration, networkGeneration, gatherErr := n.gatherInteractiveV5ICE(ctx, view.ID, "controlling", core.State)
	if gatherErr != nil {
		local = invite.InteractiveICEParametersV5{}
	}
	value, err := invite.NewInteractiveInviteV5(n.host.Peerstore().PrivKey(n.host.ID()), coreURI, local)
	if err != nil {
		if engine != nil {
			_ = engine.Close()
		}
		return "", invite.InteractiveSession{}, err
	}
	uri, err := invite.FormatInteractiveInviteV5URI(value)
	if err != nil {
		if engine != nil {
			_ = engine.Close()
		}
		return "", invite.InteractiveSession{}, err
	}
	if err := n.attachInteractiveV5Local(view.ID, invite.InteractiveV5Digest(uri), local, engine, socketIndex, socketID, socketGeneration, networkGeneration); err != nil {
		if engine != nil {
			_ = engine.Close()
		}
		return "", invite.InteractiveSession{}, err
	}
	if gatherErr != nil {
		n.setInteractiveV5ICEStatus(view.ID, "unavailable · v4 fallback", gatherErr)
	}
	return uri, n.interactiveSession(view.ID), nil
}

// AcceptInteractiveInviteV5 preserves v4's identity confirmation and consent
// transcript, then signs the responder's short-lived ICE offer.
func (n *Node) AcceptInteractiveInviteV5(ctx context.Context, raw string, confirmedInitiator peer.ID) (string, invite.InteractiveSession, error) {
	return n.acceptInteractiveInviteV5(ctx, raw, confirmedInitiator, true)
}

// acceptInteractiveInviteV5 allows the separately signed v6 wrapper to install
// its optional unverified prediction before the shared v4 checks worker
// snapshots remote ICE parameters. Public v5 calls still start checks
// immediately and preserve their wire and runtime behavior.
func (n *Node) acceptInteractiveInviteV5(ctx context.Context, raw string, confirmedInitiator peer.ID, startChecks bool) (string, invite.InteractiveSession, error) {
	if n == nil || n.ctx == nil || n.ctx.Err() != nil {
		return "", invite.InteractiveSession{}, errors.New("node is not running")
	}
	value, err := invite.ParseInteractiveInviteV5URI(raw)
	if err != nil {
		return "", invite.InteractiveSession{}, err
	}
	if confirmedInitiator == "" || confirmedInitiator.String() != value.Initiator {
		return "", invite.InteractiveSession{}, errors.New("the full v5 Invite signer Peer ID must be explicitly confirmed")
	}
	if ctx == nil {
		ctx = n.ctx
	}
	if existing := n.interactiveV5Accept(value.SessionID, raw); existing != "" {
		return existing, n.interactiveSession(value.SessionID), nil
	}
	coreURI, view, err := n.acceptInteractiveInviteV4(ctx, value.CoreInviteURI, confirmedInitiator, false)
	if err != nil {
		return "", invite.InteractiveSession{}, err
	}
	coreAccept, err := invite.ParseInteractiveAcceptV4URI(coreURI)
	if err != nil {
		return "", invite.InteractiveSession{}, err
	}
	local, engine, socketIndex, socketID, socketGeneration, networkGeneration, gatherErr := n.gatherInteractiveV5ICE(ctx, view.ID, "controlled", coreAccept.State)
	if gatherErr != nil {
		local = invite.InteractiveICEParametersV5{}
	}
	answer, err := invite.NewInteractiveAcceptV5(n.host.Peerstore().PrivKey(n.host.ID()), raw, coreURI, local)
	if err != nil {
		if engine != nil {
			_ = engine.Close()
		}
		return "", invite.InteractiveSession{}, err
	}
	uri, err := invite.FormatInteractiveAcceptV5URI(answer, raw)
	if err != nil {
		if engine != nil {
			_ = engine.Close()
		}
		return "", invite.InteractiveSession{}, err
	}
	if err := n.attachInteractiveV5Local(view.ID, invite.InteractiveV5Digest(raw), local, engine, socketIndex, socketID, socketGeneration, networkGeneration); err != nil {
		if engine != nil {
			_ = engine.Close()
		}
		return "", invite.InteractiveSession{}, err
	}
	if err := n.attachInteractiveV5Remote(view.ID, invite.InteractiveV5Digest(raw), invite.InteractiveV5Digest(uri), uri, value.Initiator, value.ICE); err != nil {
		n.expireInteractiveV5ICE(view.ID, "remote ICE offer rejected")
		return "", invite.InteractiveSession{}, err
	}
	if gatherErr != nil {
		n.setInteractiveV5ICEStatus(view.ID, "unavailable · v4 fallback", gatherErr)
	}
	if startChecks {
		if err := n.startInteractiveV4Checks(view.ID); err != nil {
			return "", invite.InteractiveSession{}, err
		}
	}
	return uri, n.interactiveSession(view.ID), nil
}

// ConnectInteractiveInviteV5 confirms the responder identity, validates the
// signed extension against the exact local Invite, and then starts the shared
// v4 checks worker with ICE first and existing fallbacks unchanged.
func (n *Node) ConnectInteractiveInviteV5(ctx context.Context, raw string, confirmedResponder peer.ID) (invite.InteractiveSession, error) {
	return n.connectInteractiveInviteV5(ctx, raw, confirmedResponder, true)
}

// connectInteractiveInviteV5 is the shared v5 validation path; the v6 wrapper
// may defer starting the worker until it installs its signed prediction.
// Ordinary v5 calls retain immediate start semantics.
func (n *Node) connectInteractiveInviteV5(ctx context.Context, raw string, confirmedResponder peer.ID, startChecks bool) (invite.InteractiveSession, error) {
	if n == nil || n.ctx == nil || n.ctx.Err() != nil || ctx == nil {
		return invite.InteractiveSession{}, errors.New("node and bounded connection context are required")
	}
	answer, err := invite.ParseInteractiveAcceptV5URI(raw)
	if err != nil {
		return invite.InteractiveSession{}, err
	}
	if confirmedResponder == "" || confirmedResponder.String() != answer.Responder {
		return invite.InteractiveSession{}, errors.New("the full v5 responder Peer ID must be explicitly confirmed")
	}
	n.interactiveMu.Lock()
	entry := n.interactiveSessions[answer.SessionID]
	if entry == nil || entry.v4 == nil || entry.v4.invite == nil || entry.v5 == nil || entry.view.Direction != "initiator" {
		n.interactiveMu.Unlock()
		return invite.InteractiveSession{}, errors.New("no active local v5 Invite matches this Accept")
	}
	coreInvite := *entry.v4.invite
	inviteDigest := entry.v5.inviteDigest
	if inviteDigest != answer.InviteDigest {
		n.interactiveMu.Unlock()
		return invite.InteractiveSession{}, fmt.Errorf("%w: v5 Accept references another exact Invite", invite.ErrReplayDetected)
	}
	n.interactiveMu.Unlock()
	if err := invite.VerifyInteractiveAcceptV5ForInvite(answer, inviteDigest, coreInvite); err != nil {
		return invite.InteractiveSession{}, err
	}
	view, err := n.connectInteractiveInviteV4(ctx, answer.CoreAcceptURI, confirmedResponder, false)
	if err != nil {
		return view, err
	}
	if view.State == "session authenticated" {
		return view, nil
	}
	if err := n.attachInteractiveV5Remote(answer.SessionID, inviteDigest, invite.InteractiveV5Digest(raw), raw, answer.Responder, answer.ICE); err != nil {
		return view, err
	}
	if startChecks {
		if err := n.startInteractiveV4Checks(answer.SessionID); err != nil {
			return view, err
		}
	}
	return n.interactiveSession(answer.SessionID), nil
}

func (n *Node) interactiveV5Accept(sessionID, exactInvite string) string {
	n.interactiveMu.Lock()
	defer n.interactiveMu.Unlock()
	entry := n.interactiveSessions[sessionID]
	if entry == nil || entry.v5 == nil || entry.v5.inviteDigest != invite.InteractiveV5Digest(exactInvite) {
		return ""
	}
	return entry.v5.acceptURI
}

func cloneInteractiveICE(value invite.InteractiveICEParametersV5) invite.InteractiveICEParametersV5 {
	value.Candidates = append([]string(nil), value.Candidates...)
	return value
}

func (n *Node) hasInteractiveV5(sessionID string) bool {
	n.interactiveMu.Lock()
	defer n.interactiveMu.Unlock()
	entry := n.interactiveSessions[sessionID]
	return entry != nil && entry.v5 != nil
}

// interactiveV5ICEPlanReady is an inexpensive readiness hint for Genesis
// ordering. runInteractiveV5ICE repeats all generation, expiry, policy and
// authentication-path checks before performing network work.
func (n *Node) interactiveV5ICEPlanReady(sessionID string) bool {
	ready, _ := n.interactiveV5ICEPlanEligibility(sessionID)
	return ready
}

// interactiveV5ICEPlanEligibility keeps the planner's existing readiness
// decision and reports which local prerequisite prevented ICE scheduling.
// It is diagnostic only; runInteractiveV5ICE repeats the authoritative
// generation, freshness, policy and authentication checks before network work.
func (n *Node) interactiveV5ICEPlanEligibility(sessionID string) (bool, string) {
	if n == nil {
		return false, "ice-node-unavailable"
	}
	n.interactiveMu.Lock()
	entry := n.interactiveSessions[sessionID]
	if entry == nil || entry.v5 == nil {
		n.interactiveMu.Unlock()
		return false, "ice-session-unavailable"
	}
	state := entry.v5
	switch {
	case state.engine == nil:
		if state.iceGatherSkipReason != "" {
			reason := state.iceGatherSkipReason
			n.interactiveMu.Unlock()
			return false, reason
		}
		n.interactiveMu.Unlock()
		return false, "ice-engine-unavailable"
	case state.target == "":
		n.interactiveMu.Unlock()
		return false, "peer-unconfirmed"
	case !state.localICE.Available:
		n.interactiveMu.Unlock()
		return false, "local-ice-unavailable"
	case !state.remoteICE.Available:
		n.interactiveMu.Unlock()
		return false, "remote-ice-unavailable"
	}
	localDeadline, remoteDeadline := state.deadlineElapsed, state.remoteDeadlineElapsed
	if state.inviteV6Protocol == invite.InteractiveSessionV7ProtocolID {
		elapsed := n.monotonicElapsed()
		if !state.remoteProfileRequired || state.remoteProfile == nil {
			n.interactiveMu.Unlock()
			return false, "remote-profile-missing"
		}
		if state.remoteProfileDeadline <= elapsed {
			n.interactiveMu.Unlock()
			return false, "remote-profile-expired"
		}
		if state.remoteProfileDeadline < remoteDeadline || remoteDeadline == 0 {
			remoteDeadline = state.remoteProfileDeadline
		}
	}
	n.interactiveMu.Unlock()
	elapsed := n.monotonicElapsed()
	remaining := localDeadline - elapsed
	if remoteDeadline < localDeadline {
		remaining = remoteDeadline - elapsed
		if remaining <= 0 {
			return false, "remote-ice-expired"
		}
	}
	if remaining <= 0 {
		return false, "local-ice-expired"
	}
	return true, ""
}

func (n *Node) attachInteractiveV5Local(sessionID, inviteDigest string, local invite.InteractiveICEParametersV5, engine *iceconnectivity.Session, socketIndex int, socketID string, socketGeneration, networkGeneration uint64) error {
	n.interactiveMu.Lock()
	entry := n.interactiveSessions[sessionID]
	if entry == nil || entry.v4 == nil || entry.v4.invite == nil {
		n.interactiveMu.Unlock()
		return errors.New("v5 local state has no active v4 transcript")
	}
	if entry.v5 == nil {
		entry.v5 = &interactiveV5Session{}
	}
	state := entry.v5
	if state.inviteDigest != "" && state.inviteDigest != inviteDigest {
		n.interactiveMu.Unlock()
		return fmt.Errorf("%w: v5 session is already bound to another Invite", invite.ErrReplayDetected)
	}
	if state.engine != nil && engine != nil && state.engine != engine {
		n.interactiveMu.Unlock()
		return errors.New("v5 session already owns an ICE engine")
	}
	if engine != nil && (n.stun == nil || networkGeneration == 0 || n.currentNetworkGeneration(n.wallNow()) != networkGeneration ||
		n.stun.NetworkGeneration() != networkGeneration || socketID != n.stunSocketID(socketIndex) || socketGeneration != 1) {
		n.interactiveMu.Unlock()
		return errors.New("v5 ICE engine no longer matches the active shared-socket generation")
	}
	state.inviteDigest = inviteDigest
	state.localICE = cloneInteractiveICE(local)
	if engine != nil {
		state.iceGatherSkipReason = ""
		state.engine = engine
		state.socketIndex = socketIndex
		state.socketID = socketID
		state.socketGeneration = socketGeneration
		state.networkGeneration = networkGeneration
		state.deadlineElapsed = n.monotonicElapsed() + time.Duration(local.TTLMillis)*time.Millisecond
		if state.expiryTimer != nil {
			state.expiryTimer.Stop()
		}
		state.expiryTimer = time.AfterFunc(time.Duration(local.TTLMillis)*time.Millisecond, func() {
			n.expireInteractiveV5ICECredentials(sessionID, "ICE credentials expired")
		})
	}
	if local.Available {
		state.status = "local ICE ready"
	} else {
		state.status = "unavailable · v4 fallback"
	}
	entry.view.ProtocolVersion = invite.InteractiveSessionV5Schema
	entry.view.ICEStatus = state.status
	entry.view.ICECandidateCount = len(state.localICE.Candidates)
	entry.view.UpdatedAt = n.wallNow()
	n.interactiveMu.Unlock()
	return nil
}

func (n *Node) attachInteractiveV5Remote(sessionID, inviteDigest, acceptDigest, acceptURI, target string, remote invite.InteractiveICEParametersV5) error {
	n.interactiveMu.Lock()
	defer n.interactiveMu.Unlock()
	entry := n.interactiveSessions[sessionID]
	if entry == nil || entry.v4 == nil || entry.v4.invite == nil || entry.v5 == nil || inviteDigest == "" || entry.v5.inviteDigest != inviteDigest {
		return errors.New("v5 remote state does not match the active session")
	}
	if entry.v5.acceptDigest != "" && entry.v5.acceptDigest != acceptDigest {
		return fmt.Errorf("%w: v5 session already accepted a different responder", invite.ErrReplayDetected)
	}
	if entry.v5.target != "" && entry.v5.target.String() != target {
		return errors.New("v5 target identity changed within the session")
	}
	id, err := peer.Decode(target)
	if err != nil || id == n.host.ID() {
		return errors.New("v5 target Peer ID is invalid")
	}
	if entry.view.Direction == "responder" && entry.v4.invite.Initiator != target {
		return errors.New("v5 target does not match the signed inviter identity")
	}
	if entry.view.Direction == "initiator" && (entry.v4.accept == nil || entry.v4.accept.Responder != target) {
		return errors.New("v5 target does not match the signed responder identity")
	}
	entry.v5.acceptDigest = acceptDigest
	entry.v5.acceptURI = acceptURI
	entry.v5.target = id
	entry.v5.remoteICE = cloneInteractiveICE(remote)
	entry.v5.remoteCandidateModels = make(map[string]string, len(remote.Candidates))
	if entry.v5.inviteV6Protocol == invite.InteractiveSessionV7ProtocolID {
		entry.v5.remoteProfile = nil
		entry.v5.remoteProfileRequired = true
		entry.v5.remoteProfileDeadline = 0
		entry.v5.remoteWebRTCCandidateDeadlines = make(map[string]time.Duration)
		entry.v5.remotePredictionDeadlines = make(map[string]time.Duration)
		entry.v5.remotePredictionOrder = nil
	}
	for _, candidate := range remote.Candidates {
		entry.v5.remoteCandidateModels[candidate] = "ordinary"
	}
	if remote.Available {
		entry.v5.remoteDeadlineElapsed = n.monotonicElapsed() + time.Duration(remote.TTLMillis)*time.Millisecond
	} else {
		entry.v5.remoteDeadlineElapsed = 0
	}
	if entry.v5.localICE.Available && entry.v5.remoteICE.Available && entry.v5.engine != nil {
		entry.v5.status = "ready"
	} else {
		entry.v5.status = "unavailable · v4 fallback"
	}
	entry.view.ICEStatus = entry.v5.status
	entry.view.UpdatedAt = n.wallNow()
	return nil
}

type interactiveV7ICEGatheredCandidate struct {
	candidate invite.InteractiveCandidateV3
	deadline  time.Duration
}

type interactiveICEGatherSummary struct {
	gathered, host, srflx, endpointMatches, endpointMismatches, policyRejections, snapshotAdditions                int
	parseRejections, transportRejections, componentRejections, typeRejections, sourceRejections, addressRejections int
	minimumFreshnessMS                                                                                             int64
	reasonCode                                                                                                     string
}

func (n *Node) gatherInteractiveV5ICE(ctx context.Context, sessionID, role string, coreState invite.InteractiveCandidateStateV3) (invite.InteractiveICEParametersV5, *iceconnectivity.Session, int, string, uint64, uint64, error) {
	local, engine, socketIndex, socketID, socketGeneration, networkGeneration, _, _, err := n.gatherInteractiveICE(ctx, sessionID, role, coreState, nil)
	return local, engine, socketIndex, socketID, socketGeneration, networkGeneration, err
}

// gatherInteractiveV7ICE may add a fresh Pion host/srflx observation to the
// exact snapshot that will be signed. It never dials an endpoint outside the
// signed state: additions are policy-checked, owner-bound, socket/generation
// bound, freshness-bounded, and included in that state before signing.
func (n *Node) gatherInteractiveV7ICE(ctx context.Context, sessionID, role string, state *invite.InteractiveCandidateStateV3,
	deadlines map[string]time.Duration) (invite.InteractiveICEParametersV5, *iceconnectivity.Session, int, string, uint64, uint64, error) {
	if state == nil {
		return invite.InteractiveICEParametersV5{}, nil, 0, "", 0, 0, errors.New("v7 candidate snapshot is unavailable")
	}
	working := *state
	working.Candidates = append([]invite.InteractiveCandidateV3(nil), state.Candidates...)
	local, engine, socketIndex, socketID, socketGeneration, networkGeneration, additions, _, err := n.gatherInteractiveICE(ctx, sessionID, role, working, &working)
	if err != nil {
		return local, engine, socketIndex, socketID, socketGeneration, networkGeneration, err
	}
	for _, addition := range additions {
		working.Candidates = append(working.Candidates, addition.candidate)
	}
	if len(additions) != 0 {
		sort.Slice(working.Candidates, func(i, j int) bool { return working.Candidates[i].ObservationID < working.Candidates[j].ObservationID })
	}
	for _, addition := range additions {
		n.interactiveV7AnchorGatheredCandidate(sessionID, working.PeerID, addition)
	}
	fresh, err := n.interactiveV7StateWithCurrentFreshness(sessionID, working, deadlines)
	if err != nil {
		n.interactiveV7UnanchorGatheredCandidates(sessionID, working.PeerID, additions)
		if engine != nil {
			_ = engine.Close()
		}
		return invite.InteractiveICEParametersV5{}, nil, 0, "", 0, 0, err
	}
	for _, addition := range additions {
		if deadlines != nil {
			deadlines[addition.candidate.ObservationID] = addition.deadline
		}
	}
	*state = fresh
	return local, engine, socketIndex, socketID, socketGeneration, networkGeneration, nil
}

func (n *Node) gatherInteractiveICE(ctx context.Context, sessionID, role string, coreState invite.InteractiveCandidateStateV3,
	v7Snapshot *invite.InteractiveCandidateStateV3) (invite.InteractiveICEParametersV5, *iceconnectivity.Session, int, string, uint64, uint64, []interactiveV7ICEGatheredCandidate, interactiveICEGatherSummary, error) {
	if n == nil || n.stun == nil || len(n.stunLocalSockets) == 0 {
		return invite.InteractiveICEParametersV5{}, nil, 0, "", 0, 0, nil, interactiveICEGatherSummary{}, errors.New("shared QUIC UDP socket is unavailable")
	}
	if ctx == nil {
		ctx = n.ctx
	}
	if err := n.waitForInitialNetworkBaseline(ctx); err != nil {
		return invite.InteractiveICEParametersV5{}, nil, 0, "", 0, 0, nil, interactiveICEGatherSummary{}, err
	}
	generation := n.currentNetworkGeneration(n.wallNow())
	if generation == 0 {
		return invite.InteractiveICEParametersV5{}, nil, 0, "", 0, 0, nil, interactiveICEGatherSummary{}, errors.New("network generation is unavailable")
	}
	if coreState.NetworkGeneration != generation {
		return invite.InteractiveICEParametersV5{}, nil, 0, "", 0, 0, nil, interactiveICEGatherSummary{}, errors.New("candidate state network generation changed before ICE gathering")
	}
	allowed := make(map[string]struct{}, len(coreState.Candidates))
	families := make(map[int]bool)
	for _, candidate := range coreState.Candidates {
		address, err := ma.NewMultiaddr(candidate.Multiaddr)
		if err != nil || candidate.Transport != "quic-v1" {
			continue
		}
		base := stripInteractiveV5Transport(address)
		allowed[base.String()] = struct{}{}
		if _, err := base.ValueForProtocol(ma.P_IP4); err == nil {
			families[4] = true
		} else if _, err := base.ValueForProtocol(ma.P_IP6); err == nil {
			families[6] = true
		}
	}
	if len(allowed) == 0 {
		return invite.InteractiveICEParametersV5{}, nil, 0, "", 0, 0, nil, interactiveICEGatherSummary{}, errors.New("v4 Invite has no eligible QUIC endpoint for ICE")
	}
	index := -1
	for i := range n.stunLocalSockets {
		local, err := n.stun.LocalAddr(i)
		if err == nil && families[packetConnFamily(local)] {
			index = i
			break
		}
	}
	if index < 0 {
		return invite.InteractiveICEParametersV5{}, nil, 0, "", 0, 0, nil, interactiveICEGatherSummary{}, errors.New("no shared QUIC socket matches an eligible candidate family")
	}
	iceRole := iceconnectivity.RoleControlled
	if role == "controlling" {
		iceRole = iceconnectivity.RoleControlling
	} else if role != "controlled" {
		return invite.InteractiveICEParametersV5{}, nil, 0, "", 0, 0, nil, interactiveICEGatherSummary{}, errors.New("ICE role is invalid")
	}
	engine, err := iceconnectivity.New(n.ctx, iceconnectivity.Config{
		Service: n.stun, Socket: index, NetworkGeneration: generation, STUNServers: n.interactiveV5STUNServers(), Role: iceRole,
		ValidateRemoteCandidate: func(candidate ice.Candidate) error {
			n.interactiveMu.Lock()
			entry := n.interactiveSessions[sessionID]
			var target peer.ID
			if entry != nil && entry.v5 != nil {
				target = entry.v5.target
			}
			n.interactiveMu.Unlock()
			if target == "" || target == n.host.ID() {
				return errors.New("ICE target identity has not been confirmed")
			}
			return validateInteractiveV5Candidate(candidate, target, n.coordinationCandidatePolicy())
		},
	})
	if err != nil {
		return invite.InteractiveICEParametersV5{}, nil, 0, "", 0, 0, nil, interactiveICEGatherSummary{}, err
	}
	gatherCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	gatherStartedElapsed, gatherStartedWall := n.monotonicElapsed(), n.wallNow()
	params, err := engine.Gather(gatherCtx)
	if err != nil {
		_ = engine.Close()
		summary := interactiveICEGatherSummary{reasonCode: interactiveV5ICEGatherFailureCode(err)}
		n.recordInteractiveICEGather(sessionID, summary, generation, 1)
		return invite.InteractiveICEParametersV5{}, nil, 0, "", 0, 0, nil, interactiveICEGatherSummary{}, err
	}
	if n.currentNetworkGeneration(n.wallNow()) != generation || n.stun.NetworkGeneration() != generation {
		_ = engine.Close()
		n.recordInteractiveICEGather(sessionID, interactiveICEGatherSummary{reasonCode: "network-generation-changed"}, generation, 1)
		return invite.InteractiveICEParametersV5{}, nil, 0, "", 0, 0, nil, interactiveICEGatherSummary{}, errors.New("network generation changed during ICE gathering")
	}
	filtered := make([]string, 0, len(params.Candidates))
	additionCapacity := max(0, invite.InteractiveSessionV3MaxPeers-len(coreState.Candidates))
	additions := make([]interactiveV7ICEGatheredCandidate, 0, min(additionCapacity, len(params.Candidates)))
	summary := interactiveICEGatherSummary{gathered: len(params.Candidates)}
	newCandidateSlots := 0
	if v7Snapshot != nil {
		newCandidateSlots = max(0, invite.InteractiveSessionV3MaxPeers-len(coreState.Candidates))
	}
	for _, encoded := range params.Candidates {
		candidate, err := ice.UnmarshalCandidate(encoded)
		if err != nil || candidate == nil {
			summary.parseRejections++
			continue
		}
		if !candidate.NetworkType().IsUDP() {
			summary.transportRejections++
			continue
		}
		if candidate.Component() != 1 {
			summary.componentRejections++
			continue
		}
		if candidate.Type() != ice.CandidateTypeHost && candidate.Type() != ice.CandidateTypeServerReflexive {
			summary.typeRejections++
			continue
		}
		if candidate.Type() == ice.CandidateTypeHost {
			summary.host++
		} else {
			summary.srflx++
		}
		if n.externalSelfSTUNOnly && candidate.Type() != ice.CandidateTypeServerReflexive {
			summary.sourceRejections++
			continue
		}
		address, err := interactiveV5CandidateAddress(candidate)
		if err != nil {
			summary.addressRejections++
			continue
		}
		_, endpointMatches := allowed[stripInteractiveV5Transport(address).String()]
		if endpointMatches {
			summary.endpointMatches++
		} else {
			summary.endpointMismatches++
			if v7Snapshot == nil || len(additions) >= newCandidateSlots {
				continue
			}
		}
		source := coordination.SourceLocal
		wireSource, claim := "listener", "observed-unverified"
		if candidate.Type() == ice.CandidateTypeServerReflexive {
			source = coordination.SourceSTUN
			wireSource = "external-stun"
		}
		policy := n.coordinationCandidatePolicy()
		metadata, err := coordination.AddressCandidateWithPolicy(n.host.ID(), address, source, 50, n.stunSocketID(index), 1, policy)
		if err != nil {
			summary.policyRejections++
			continue
		}
		metadata.TTLMillis = uint32(invite.InteractiveSessionV5ICEMaxTTL / time.Millisecond)
		if err := coordination.ValidateCandidateWithPolicy(metadata, n.host.ID(), n.coordinationCandidatePolicy()); err != nil {
			summary.policyRejections++
			continue
		}
		if v7Snapshot != nil && !endpointMatches {
			isDiagnosticLoopback := false
			if rawIP, ipErr := address.ValueForProtocol(ma.P_IP4); ipErr == nil {
				parsed, _ := netip.ParseAddr(rawIP)
				isDiagnosticLoopback = parsed.IsLoopback()
			} else if rawIP, ipErr := address.ValueForProtocol(ma.P_IP6); ipErr == nil {
				parsed, _ := netip.ParseAddr(rawIP)
				isDiagnosticLoopback = parsed.IsLoopback()
			}
			if !publicInviteEndpoint(address) && !(isDiagnosticLoopback && v7Snapshot.Diagnostic && policy.AllowLoopback) {
				summary.policyRejections++
				continue
			}
			if isDiagnosticLoopback && v7Snapshot.Diagnostic && policy.AllowLoopback {
				wireSource, claim = "diagnostic", "diagnostic-loopback"
			}
			ttl := invite.InteractiveSessionV5ICEMaxTTL
			deadline := gatherStartedElapsed + ttl
			inviteCandidate := invite.InviteCandidate{Multiaddr: metadata.Address, Transport: "quic-v1", Family: metadata.Family,
				Source: wireSource, Claim: claim, ObservedAt: gatherStartedWall.UnixMilli(), ExpiresAt: gatherStartedWall.Add(ttl).UnixMilli(),
				NetworkEpoch: generation, SocketGeneration: 1}
			observationID, idErr := n.interactiveV3ObservationID(inviteCandidate)
			if idErr != nil {
				_ = engine.Close()
				return invite.InteractiveICEParametersV5{}, nil, 0, "", 0, 0, nil, summary, idErr
			}
			parsedAddress, parseErr := ma.NewMultiaddr(metadata.Address)
			if parseErr != nil {
				summary.policyRejections++
				continue
			}
			observation := invite.InteractiveCandidateV3{ObservationID: observationID, Multiaddr: parsedAddress.String(), Transport: "quic-v1",
				Family: metadata.Family, Source: wireSource, Claim: claim, NetworkGeneration: generation, SocketGeneration: 1,
				FreshnessTTLMillis: uint32(ttl / time.Millisecond)}
			if err := coordination.ValidateCandidateWithPolicy(metadata, n.host.ID(), policy); err != nil {
				summary.policyRejections++
				continue
			}
			additions = append(additions, interactiveV7ICEGatheredCandidate{candidate: observation, deadline: deadline})
			allowed[stripInteractiveV5Transport(address).String()] = struct{}{}
			summary.snapshotAdditions++
		}
		filtered = append(filtered, candidate.Marshal())
		if len(filtered) == invite.InteractiveSessionV5MaxICECandidates {
			break
		}
	}
	if len(filtered) == 0 {
		_ = engine.Close()
		summary.reasonCode = interactiveICEGatherReason(summary)
		minimumFreshness := n.interactiveV7GatherFreshnessRemaining(sessionID, coreState)
		summary.minimumFreshnessMS = minimumFreshness.Milliseconds()
		n.recordInteractiveICEGather(sessionID, summary, generation, 1)
		return invite.InteractiveICEParametersV5{}, nil, 0, "", 0, 0, nil, summary, errors.New("ICE produced no candidate allowed by the signed v4 endpoint set")
	}
	if summary.endpointMismatches != 0 && summary.snapshotAdditions == 0 {
		summary.reasonCode = "endpoint-mismatch-not-added"
	} else if summary.snapshotAdditions != 0 {
		summary.reasonCode = "fresh-candidate-added"
	} else {
		summary.reasonCode = "endpoint-match"
	}
	minimumFreshness := n.interactiveV7GatherFreshnessRemaining(sessionID, coreState)
	summary.minimumFreshnessMS = minimumFreshness.Milliseconds()
	n.recordInteractiveICEGather(sessionID, summary, generation, 1)
	params.Role = iceRole
	params.Candidates = filtered
	local := invite.InteractiveICEParametersV5{Available: true, UsernameFragment: params.UsernameFragment, Password: params.Password,
		Candidates: filtered, Role: role, NetworkGeneration: generation, SocketGeneration: 1,
		TTLMillis: uint32(invite.InteractiveSessionV5ICEMaxTTL / time.Millisecond)}
	return local, engine, index, n.stunSocketID(index), 1, generation, additions, summary, nil
}

func interactiveICEGatherReason(summary interactiveICEGatherSummary) string {
	switch {
	case summary.endpointMismatches > 0:
		return "endpoint-mismatch-rejected"
	case summary.policyRejections > 0:
		return "candidate-policy-rejected"
	case summary.sourceRejections > 0:
		return "ice-source-filtered"
	default:
		return "no-eligible-ice-candidate"
	}
}

func (n *Node) interactiveV7UnanchorGatheredCandidates(sessionID, owner string, candidates []interactiveV7ICEGatheredCandidate) {
	if n == nil || owner == "" || len(candidates) == 0 {
		return
	}
	n.interactiveMu.Lock()
	defer n.interactiveMu.Unlock()
	entry := n.interactiveSessions[sessionID]
	if entry == nil {
		return
	}
	for _, candidate := range candidates {
		delete(entry.candidateExpiryElapsed, interactiveV4CandidateDeadlineKey(owner, candidate.candidate.ObservationID))
	}
}

func (n *Node) interactiveV7AnchorGatheredCandidate(sessionID, owner string, candidate interactiveV7ICEGatheredCandidate) {
	if n == nil || owner == "" || candidate.deadline <= n.monotonicElapsed() {
		return
	}
	n.interactiveMu.Lock()
	defer n.interactiveMu.Unlock()
	entry := n.interactiveSessions[sessionID]
	if entry == nil {
		return
	}
	if entry.candidateExpiryElapsed == nil {
		entry.candidateExpiryElapsed = make(map[string]time.Duration)
	}
	entry.candidateExpiryElapsed[interactiveV4CandidateDeadlineKey(owner, candidate.candidate.ObservationID)] = candidate.deadline
}

func (n *Node) interactiveV7GatherFreshnessRemaining(sessionID string, state invite.InteractiveCandidateStateV3) time.Duration {
	if n == nil || state.PeerID == "" {
		return 0
	}
	n.interactiveMu.Lock()
	defer n.interactiveMu.Unlock()
	entry := n.interactiveSessions[sessionID]
	if entry == nil {
		return 0
	}
	now := n.monotonicElapsed()
	minimum := time.Duration(0)
	for _, candidate := range state.Candidates {
		deadline := entry.candidateExpiryElapsed[interactiveV4CandidateDeadlineKey(state.PeerID, candidate.ObservationID)]
		remaining := deadline - now
		if deadline <= now {
			continue
		}
		if minimum == 0 || remaining < minimum {
			minimum = remaining
		}
	}
	return minimum
}

func (n *Node) interactiveV5STUNServers() []string {
	if n == nil || n.externalSTUN == nil {
		return nil
	}
	now := n.wallNow()
	generation := n.currentNetworkGeneration(now)
	snapshot := n.externalSTUN.snapshot(now, generation)
	if snapshot.Policy.Mode == "disabled" || snapshot.InFlight {
		return nil
	}
	providers := runtimeExternalSTUNProviders(n.labSTUNProvider, snapshot.Policy, snapshot.Policy.Mode == "manual")
	if snapshot.Policy.Mode == "auto" {
		providers = externalSTUNPredictiveProviders(snapshot.Policy)
	}
	for _, observation := range snapshot.Observations {
		if observation.Status != "observed · unverified" || observation.SocketGeneration != 1 || observation.NetworkGeneration != generation ||
			now.Sub(observation.Checked) < 0 || now.Sub(observation.Checked) > externalSTUNCandidateTTL {
			continue
		}
		for _, provider := range providers {
			if externalSTUNEndpointKey(observation.Provider) == externalSTUNEndpointKey(provider.address) {
				if !n.externalSTUN.reserveICEGather(now) {
					return nil
				}
				return []string{"stun:" + provider.address}
			}
		}
	}
	return nil
}

func (n *Node) expireInteractiveV5ICE(sessionID, reason string) {
	n.expireInteractiveV5ICEState(sessionID, reason, false)
}

// expireInteractiveV5ICECredentials expires only ICE-scoped credentials and
// engine state. A v7 signed prediction has its own transcript binding and
// monotonic candidate/profile deadlines, so an ICE credential timeout must
// not erase an independently fresh Direct candidate before its planner stage.
func (n *Node) expireInteractiveV5ICECredentials(sessionID, reason string) {
	n.expireInteractiveV5ICEState(sessionID, reason, true)
}

func (n *Node) expireInteractiveV5ICEState(sessionID, reason string, preserveFreshV7Predictions bool) {
	if n == nil {
		return
	}
	n.interactiveMu.Lock()
	entry := n.interactiveSessions[sessionID]
	if entry == nil || entry.v5 == nil {
		n.interactiveMu.Unlock()
		return
	}
	state := entry.v5
	engine, timer := state.engine, state.expiryTimer
	state.engine, state.expiryTimer = nil, nil
	state.localICE, state.remoteICE = invite.InteractiveICEParametersV5{}, invite.InteractiveICEParametersV5{}
	nowElapsed := n.monotonicElapsed()
	preservePredictions := preserveFreshV7Predictions && state.inviteV6Protocol == invite.InteractiveSessionV7ProtocolID &&
		state.remoteProfileRequired && state.remoteProfile != nil && state.remoteProfileDeadline > nowElapsed
	if preservePredictions {
		order := make([]string, 0, len(state.remotePredictionOrder))
		deadlines := make(map[string]time.Duration, len(state.remotePredictionDeadlines))
		models := make(map[string]string, len(state.remotePredictionOrder))
		for _, candidate := range state.remotePredictionOrder {
			deadline, model := state.remotePredictionDeadlines[candidate], state.remoteCandidateModels[candidate]
			if deadline <= nowElapsed || model == "" {
				continue
			}
			order = append(order, candidate)
			deadlines[candidate] = deadline
			models[candidate] = model
		}
		preservePredictions = len(order) > 0
		if preservePredictions {
			state.remotePredictionOrder = order
			state.remotePredictionDeadlines = deadlines
			state.remoteCandidateModels = models
		}
	}
	if !preservePredictions {
		state.remotePredictionDeadlines = nil
		state.remotePredictionOrder = nil
		state.remoteCandidateModels = nil
	}
	// ICE credentials and candidates have a short TTL, but the exact signed
	// Invite binding belongs to the enclosing Interactive session. Keep that
	// binding so a delayed Accept can continue through the existing v4 fallback.
	state.acceptV6URI = ""
	if entry.view.ICEQUICPathMatched {
		state.status = "completed · ICE credentials cleared"
	} else if entry.view.ICENominated {
		state.status = "completed · nominated path retained"
	} else if preserveFreshV7Predictions {
		state.status = "expired · v4 fallback"
	} else {
		state.status = "cleared · v4 fallback"
	}
	entry.view.ICEStatus = state.status
	entry.view.ICECandidateCount = 0
	entry.view.UpdatedAt = n.wallNow()
	n.interactiveMu.Unlock()
	if timer != nil {
		timer.Stop()
	}
	if engine != nil {
		_ = engine.Close()
	}
	_ = reason // Never emit ICE credentials or endpoints with lifecycle reasons.
}

func (n *Node) setInteractiveV5ICEStatus(sessionID, status string, err error) {
	n.interactiveMu.Lock()
	if entry := n.interactiveSessions[sessionID]; entry != nil {
		if entry.v5 == nil {
			entry.v5 = &interactiveV5Session{}
		}
		entry.v5.status = status
		entry.view.ICEStatus = status
		if err != nil {
			entry.view.LastError = "ICE unavailable; retaining existing connectivity fallbacks"
			if entry.v5.engine == nil {
				entry.v5.iceGatherSkipReason = interactiveV5ICEGatherFailureCode(err)
			}
		}
		entry.view.UpdatedAt = n.wallNow()
	}
	n.interactiveMu.Unlock()
}

// interactiveV5ICEGatherFailureCode maps gather failures to bounded diagnostic
// codes. It deliberately does not preserve or report lower-level error text,
// which may contain endpoint or implementation details.
func interactiveV5ICEGatherFailureCode(err error) string {
	if err == nil {
		return ""
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "ice-gather-deadline"
	}
	message := err.Error()
	switch {
	case strings.Contains(message, "shared QUIC UDP socket is unavailable"), strings.Contains(message, "ICE requires an existing UDP shared socket"):
		return "shared-udp-socket-unavailable"
	case strings.Contains(message, "v4 Invite has no eligible QUIC endpoint"):
		return "no-signed-quic-endpoint"
	case strings.Contains(message, "no shared QUIC socket matches an eligible candidate family"):
		return "no-shared-socket-for-candidate-family"
	case strings.Contains(message, "network generation is unavailable"):
		return "network-generation-unavailable"
	case strings.Contains(message, "network generation changed during ICE gathering"):
		return "network-generation-changed"
	case strings.Contains(message, "ICE produced no candidate allowed by the signed v4 endpoint set"):
		return "no-ice-candidate-matches-signed-endpoint"
	case strings.Contains(message, "ICE gathered no usable candidates"):
		return "ice-gathered-no-candidates"
	case strings.Contains(message, "ICE candidate gathering deadline"):
		return "ice-gather-deadline"
	case strings.Contains(message, "ICE network generation changed"):
		return "network-generation-changed"
	default:
		return "ice-gather-failed"
	}
}

func (n *Node) runInteractiveV5ICE(ctx context.Context, sessionID string, target peer.ID) error {
	n.interactiveMu.Lock()
	entry := n.interactiveSessions[sessionID]
	if entry == nil || entry.v5 == nil {
		n.interactiveMu.Unlock()
		return errors.New("v5 ICE state is unavailable")
	}
	state := entry.v5
	engine, remote := state.engine, cloneInteractiveICE(state.remoteICE)
	socketIndex, socketID, socketGeneration, generation, expires, remoteExpires := state.socketIndex, state.socketID, state.socketGeneration, state.networkGeneration, state.deadlineElapsed, state.remoteDeadlineElapsed
	protocol, profileDeadline := state.inviteV6Protocol, state.remoteProfileDeadline
	predictionDeadlines := make(map[string]time.Duration, len(state.remotePredictionDeadlines))
	for candidate, deadline := range state.remotePredictionDeadlines {
		predictionDeadlines[candidate] = deadline
	}
	candidateModels := make(map[string]string, len(state.remoteCandidateModels))
	for candidate, model := range state.remoteCandidateModels {
		candidateModels[candidate] = model
	}
	ready := state.localICE.Available && remote.Available && engine != nil && state.target == target
	n.interactiveMu.Unlock()
	if protocol == invite.InteractiveSessionV7ProtocolID {
		if profileDeadline < remoteExpires || remoteExpires == 0 {
			remoteExpires = profileDeadline
		}
		elapsed := n.monotonicElapsed()
		freshCandidates := remote.Candidates[:0]
		for _, candidate := range remote.Candidates {
			if candidateModels[candidate] != "ordinary" && predictionDeadlines[candidate] <= elapsed {
				continue
			}
			freshCandidates = append(freshCandidates, candidate)
		}
		remote.Candidates = freshCandidates
		ready = ready && profileDeadline > elapsed && len(remote.Candidates) > 0
	}
	if !ready {
		return errors.New("signed ICE parameters or local ICE engine are unavailable")
	}
	if n.currentNetworkGeneration(n.wallNow()) != generation || n.stun == nil || n.stun.NetworkGeneration() != generation || socketGeneration != 1 || socketID != n.stunSocketID(socketIndex) {
		n.expireInteractiveV5ICE(sessionID, "network or socket generation changed")
		return errors.New("ICE network or shared-socket generation changed")
	}
	remaining := expires - n.monotonicElapsed()
	if remoteExpires < expires {
		remaining = remoteExpires - n.monotonicElapsed()
	}
	if remaining <= 0 {
		n.expireInteractiveV5ICECredentials(sessionID, "ICE offer expired")
		return errors.New("ICE candidate evidence expired")
	}
	checkWindow := min(remaining, interactiveV5ICECheckTimeout)
	if protocol == invite.InteractiveSessionV7ProtocolID {
		coordinatorRemaining := n.interactiveV7CoordinatorCandidateRemaining(sessionID)
		if coordinatorRemaining > 0 {
			checkWindow = interactiveV7ICECheckWindow(remaining, coordinatorRemaining)
			if checkWindow <= 0 {
				err := errors.New("ICE check deferred to preserve fresh signed coordinator candidates")
				n.setInteractiveV5ICEStatus(sessionID, "skipped · preserving coordinator freshness", err)
				return err
			}
		}
	}
	attempt, err := n.incrementInteractiveV4DialAttempt(sessionID)
	if err != nil {
		return err
	}
	n.setInteractiveV5ICEStatus(sessionID, "checking", nil)
	checkCtx, cancel := context.WithTimeout(ctx, checkWindow)
	defer cancel()
	if err := waitInteractiveV5LabCheckBarrier(checkCtx); err != nil {
		n.setInteractiveV5ICEStatus(sessionID, "failed · v4 fallback", err)
		return fmt.Errorf("wait for ICE connectivity check start: %w", err)
	}
	iceStarted := time.Now()
	result, err := engine.Connect(checkCtx, iceconnectivity.Parameters{UsernameFragment: remote.UsernameFragment, Password: remote.Password,
		Candidates: remote.Candidates, Role: interactiveV5Role(remote.Role)})
	if err != nil {
		n.setInteractiveV5ICEStatus(sessionID, "failed · v4 fallback", err)
		n.recordInteractiveICEBoundary(sessionID, "ice-connectivity-finished", "failed", err)
		return fmt.Errorf("ICE connectivity checks failed: %w", err)
	}
	n.interactiveMu.Lock()
	if entry := n.interactiveSessions[sessionID]; entry != nil && entry.v5 != nil {
		entry.view.ICENominated = true
		entry.view.ICEPairLocalType = result.Pair.LocalType.String()
		entry.view.ICEPairRemoteType = result.Pair.RemoteType.String()
		entry.view.ICEPairState = result.Checks.State
		entry.view.ICEPairStatsAvailable = result.Checks.StatsAvailable
		entry.view.ICEPairCountersAvailable = result.Checks.CountersAvailable
		entry.view.ICEPairRequestsSent = result.Checks.RequestsSent
		entry.view.ICEPairRequestsReceived = result.Checks.RequestsReceived
		entry.view.ICEPairResponsesSent = result.Checks.ResponsesSent
		entry.view.ICEPairResponsesReceived = result.Checks.ResponsesReceived
		entry.view.ICEElapsedMillis = time.Since(iceStarted).Milliseconds()
		if model, ok := candidateModels[result.Pair.Remote]; ok {
			if model == "ordinary" {
				entry.view.ICESelectedCandidateOrigin = "ordinary"
			} else {
				entry.view.ICESelectedCandidateOrigin = "predicted"
				entry.view.ICESelectedPredictionModel = model
			}
		} else {
			entry.view.ICESelectedCandidateOrigin = "unattributed"
		}
		entry.v5.status = "nominated · QUIC pending"
		entry.view.ICEStatus = entry.v5.status
		entry.view.UpdatedAt = n.wallNow()
	}
	n.interactiveMu.Unlock()
	n.recordInteractiveICEBoundary(sessionID, "ice-nomination", "nominated", nil)
	if n.currentNetworkGeneration(n.wallNow()) != generation || n.stun.NetworkGeneration() != generation {
		n.expireInteractiveV5ICE(sessionID, "network generation changed after nomination")
		return errors.New("network generation changed after ICE nomination")
	}
	remoteCandidate, err := ice.UnmarshalCandidate(result.Pair.Remote)
	if err != nil || remoteCandidate == nil {
		return errors.New("ICE nominated an invalid QUIC endpoint")
	}
	if err := validateInteractiveV5Candidate(remoteCandidate, target, n.coordinationCandidatePolicy()); err != nil {
		return fmt.Errorf("nominated ICE endpoint no longer passes PRNL candidate policy: %w", err)
	}
	address, err := interactiveV5CandidateAddress(remoteCandidate)
	if err != nil {
		return err
	}
	address = address.Encapsulate(ma.StringCast("/p2p/" + target.String()))
	select {
	case n.dialSem <- struct{}{}:
		defer func() { <-n.dialSem }()
	case <-checkCtx.Done():
		return checkCtx.Err()
	}
	dialCtx := network.WithForceDirectDial(checkCtx, "pornaul ICE nominated QUIC Genesis")
	dialCtx = network.WithSimultaneousConnect(dialCtx, n.host.ID().String() < target.String(), "pornaul ICE nominated QUIC Genesis")
	dialStarted := time.Now()
	if err := n.connectInteractiveDirectHost(dialCtx, peer.AddrInfo{ID: target, Addrs: []ma.Multiaddr{address}}, "interactive-v5-ice"); err != nil {
		n.recordInteractiveDialAttempt(sessionID, attempt, "direct", "simultaneous", "quic-v1", "failed", time.Since(dialStarted), err)
		return fmt.Errorf("QUIC dial to nominated ICE endpoint failed: %w", err)
	}
	matched := n.interactiveV5QUICPathMatches(target, remoteCandidate, socketID, socketGeneration)
	n.interactiveMu.Lock()
	if entry := n.interactiveSessions[sessionID]; entry != nil && entry.v5 != nil {
		entry.view.ICEQUICPathMatched = matched
		if matched {
			entry.v5.status = "QUIC path matched"
			entry.view.ICEStatus = entry.v5.status
		}
		entry.view.UpdatedAt = n.wallNow()
	}
	n.interactiveMu.Unlock()
	if matched {
		n.recordInteractiveDialAttempt(sessionID, attempt, "direct", "simultaneous", "quic-v1", "connected", time.Since(dialStarted), nil)
	} else {
		n.recordInteractiveDialAttempt(sessionID, attempt, "direct", "simultaneous", "quic-v1", "completed", time.Since(dialStarted),
			errors.New("nominated endpoint and shared socket did not match the established QUIC path"))
	}
	if !matched {
		return errors.New("QUIC connection did not match the nominated endpoint and shared socket")
	}
	return nil
}

// interactiveV7ICECheckWindow reserves the existing coordinator attempt
// deadline when the signed coordinator candidate would otherwise expire while
// ICE checks are running. It never extends either freshness or the ICE window.
func interactiveV7ICECheckWindow(iceRemaining, coordinatorRemaining time.Duration) time.Duration {
	window := min(iceRemaining, interactiveV5ICECheckTimeout)
	if coordinatorRemaining <= 0 {
		return window
	}
	coordinatorWindow := coordinatorRemaining - operationTimeout
	if coordinatorWindow <= 0 {
		return 0
	}
	return min(window, coordinatorWindow)
}

func interactiveV5Role(value string) iceconnectivity.Role {
	if value == "controlling" {
		return iceconnectivity.RoleControlling
	}
	return iceconnectivity.RoleControlled
}

func validateInteractiveV5Candidate(candidate ice.Candidate, target peer.ID, policy coordination.CandidatePolicy) error {
	address, err := interactiveV5CandidateAddress(candidate)
	if err != nil {
		return err
	}
	source := coordination.SourceLocal
	if candidate.Type() == ice.CandidateTypeServerReflexive || candidate.Type() == ice.CandidateTypePeerReflexive {
		source = coordination.SourceSTUN
	}
	metadata, err := coordination.AddressCandidateWithPolicy(target, address, source, 50, "ice-remote", 1, policy)
	if err != nil {
		return err
	}
	metadata.TTLMillis = uint32(invite.InteractiveSessionV5ICEMaxTTL / time.Millisecond)
	return coordination.ValidateCandidateWithPolicy(metadata, target, policy)
}

func interactiveV5CandidateAddress(candidate ice.Candidate) (ma.Multiaddr, error) {
	if candidate == nil || !candidate.NetworkType().IsUDP() || candidate.Component() != 1 || candidate.Port() < 1 || candidate.Port() > 65535 {
		return nil, errors.New("ICE candidate is not a usable UDP endpoint")
	}
	address, err := netip.ParseAddr(candidate.Address())
	if err != nil || address.IsUnspecified() || address.IsMulticast() || address.Is4In6() {
		return nil, errors.New("ICE candidate is not a concrete IP endpoint")
	}
	protocol := "ip6"
	if address.Is4() {
		protocol = "ip4"
	}
	return ma.NewMultiaddr(fmt.Sprintf("/%s/%s/udp/%d/quic-v1", protocol, address.String(), candidate.Port()))
}

func stripInteractiveV5Transport(address ma.Multiaddr) ma.Multiaddr {
	if address == nil {
		return nil
	}
	if id, err := address.ValueForProtocol(ma.P_P2P); err == nil {
		address = address.Decapsulate(ma.StringCast("/p2p/" + id))
	}
	if _, err := address.ValueForProtocol(ma.P_QUIC_V1); err == nil {
		address = address.Decapsulate(ma.StringCast("/quic-v1"))
	}
	return address
}

func (n *Node) interactiveV5QUICPathMatches(target peer.ID, nominated ice.Candidate, socketID string, socketGeneration uint64) bool {
	if n == nil || nominated == nil || n.host == nil {
		return false
	}
	for _, connection := range n.host.Network().ConnsToPeer(target) {
		remote := connection.RemoteMultiaddr()
		if connection.Stat().Limited || transportFor(remote) != "libp2p-quic-v1" || !interactiveV5AddressMatchesCandidate(remote, nominated) {
			continue
		}
		actualID, actualGeneration, _ := n.connectionSocketEvidence(connection.LocalMultiaddr())
		if actualID == socketID && actualGeneration == socketGeneration {
			return true
		}
	}
	return false
}

func interactiveV5AddressMatchesCandidate(address ma.Multiaddr, candidate ice.Candidate) bool {
	if address == nil || candidate == nil {
		return false
	}
	ip := ""
	if value, err := address.ValueForProtocol(ma.P_IP4); err == nil {
		ip = value
	} else if value, err := address.ValueForProtocol(ma.P_IP6); err == nil {
		ip = value
	}
	port, err := address.ValueForProtocol(ma.P_UDP)
	return err == nil && ip == candidate.Address() && port == fmt.Sprint(candidate.Port())
}
