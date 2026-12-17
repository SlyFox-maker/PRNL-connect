package node

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"slices"
	"sort"
	"strconv"
	"time"

	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peer"
	ma "github.com/multiformats/go-multiaddr"
	ice "github.com/pion/ice/v4"
	"github.com/pornaul/pornaul/internal/invite"
	"github.com/pornaul/pornaul/internal/natprediction"
	"github.com/pornaul/pornaul/internal/netpolicy"
	"github.com/pornaul/pornaul/internal/portmapping"
)

// CreateInteractiveInviteV6 preserves the established v5/ICE/Genesis path and
// adds a bounded, signed v6.1 portfolio only when production observations on
// the exact shared UDP socket support one or more registered models.
func (n *Node) CreateInteractiveInviteV6(ctx context.Context) (string, invite.InteractiveSession, error) {
	if n == nil || n.ctx == nil || n.ctx.Err() != nil {
		return "", invite.InteractiveSession{}, errors.New("node is not running")
	}
	if ctx == nil {
		ctx = n.ctx
	}
	if err := n.prepareInteractiveV6PredictiveEvidence(ctx); err != nil && ctx.Err() != nil {
		return "", invite.InteractiveSession{}, err
	}
	coreURI, view, err := n.CreateInteractiveInviteV5(ctx)
	if err != nil {
		return "", view, err
	}
	predictions := n.interactiveV6Predictions(view.ID)
	profile := n.interactiveV6ConnectivityProfile(view.ID, invite.InteractiveV5Digest(coreURI))
	value, err := invite.NewInteractiveInviteV61At(n.host.Peerstore().PrivKey(n.host.ID()), coreURI, predictions, profile, n.wallNow())
	if err != nil {
		n.expireInteractiveV5ICE(view.ID, "v6 Invite creation failed")
		return "", view, err
	}
	uri, err := invite.FormatInteractiveInviteV6URI(value)
	if err != nil {
		n.expireInteractiveV5ICE(view.ID, "v6 Invite formatting failed")
		return "", view, err
	}
	n.interactiveMu.Lock()
	entry := n.interactiveSessions[view.ID]
	if entry == nil || entry.v5 == nil || entry.v5.inviteDigest != invite.InteractiveV5Digest(coreURI) {
		n.interactiveMu.Unlock()
		n.expireInteractiveV5ICE(view.ID, "v6 session changed while creating Invite")
		return "", view, errors.New("Interactive v6 session changed while creating Invite")
	}
	entry.v5.inviteV6Digest = invite.InteractiveV5Digest(uri)
	entry.v5.inviteV6Protocol = value.Protocol
	entry.view.ProtocolVersion = invite.InteractiveSessionV6Schema
	entry.view.UpdatedAt = n.wallNow()
	n.interactiveMu.Unlock()
	if value.Protocol == invite.InteractiveSessionV61ProtocolID {
		if err := n.setInteractiveV61ParentLifetime(view.ID, &profile, n.wallNow(), n.monotonicElapsed(), false); err != nil {
			n.expireInteractiveV5ICE(view.ID, "v6.1 parent Invite expired during creation")
			return "", invite.InteractiveSession{}, err
		}
	}
	view = n.interactiveSession(view.ID)
	return uri, view, nil
}

// prepareInteractiveV6PredictiveEvidence uses the existing on-demand External
// STUN fallback to collect a bounded sequence only when v6 has no eligible
// internal invite candidate. It never runs in manual/disabled mode, never
// probes while another peer is connected, and never bypasses the standard
// provider catalog or its request/cooldown limits.
func (n *Node) prepareInteractiveV6PredictiveEvidence(ctx context.Context) error {
	if n == nil || n.externalSelfSTUNOnly || n.externalSTUN == nil || n.stun == nil || n.natProfiler == nil || ctx == nil {
		return nil
	}
	if err := n.waitForInitialNetworkBaseline(ctx); err != nil {
		return err
	}
	if n.hasFreshInternalAdvancedInviteCandidate() || len(n.host.Network().Peers()) != 0 {
		return nil
	}
	now := n.wallNow()
	generation := n.currentNetworkGeneration(now)
	policy := n.externalSTUN.snapshot(now, generation).Policy
	if policy.Mode != "auto" || generation == 0 {
		return nil
	}
	for index := range n.stunLocalSockets {
		local, err := n.stun.LocalAddr(index)
		if err != nil || packetConnFamily(local) == 0 {
			continue
		}
		udp, ok := local.(*net.UDPAddr)
		if !ok || udp.Port < 1 || udp.Port > 65535 {
			return nil
		}
		socketID := n.stunSocketID(index)
		socketGeneration := n.currentSocketGenerations()[socketID]
		if socketGeneration == 0 || n.stun.NetworkGeneration() != generation {
			return nil
		}
		n.natProfiler.mu.RLock()
		samples := append([]natMappingSample(nil), n.natProfiler.samples...)
		n.natProfiler.mu.RUnlock()
		mappingSamples := interactiveV6MappingObservations(samples, socketID, uint16(udp.Port), socketGeneration, generation, now)
		if _, ok := natprediction.ProductionPortfolio().Select(mappingSamples, now); ok {
			return nil
		}
		return n.runExternalSTUNForPrediction(ctx, index)
	}
	return nil
}

// AcceptInteractiveInviteV6 applies the same explicit peer confirmation and
// consent path as v5. Predicted candidates are optional hints and are installed
// only after the signed outer envelope and wrapped v5 transcript are verified.
func (n *Node) AcceptInteractiveInviteV6(ctx context.Context, raw string, confirmedInitiator peer.ID) (string, invite.InteractiveSession, error) {
	if n == nil || n.ctx == nil || n.ctx.Err() != nil {
		return "", invite.InteractiveSession{}, errors.New("node is not running")
	}
	value, err := invite.ParseInteractiveInviteV6URI(raw)
	if err != nil {
		return "", invite.InteractiveSession{}, err
	}
	if confirmedInitiator == "" || confirmedInitiator.String() != value.Initiator {
		return "", invite.InteractiveSession{}, errors.New("the full v6 Invite signer Peer ID must be explicitly confirmed")
	}
	acceptStartedWall, acceptStartedElapsed := n.wallNow(), n.monotonicElapsed()
	if value.Protocol == invite.InteractiveSessionV61ProtocolID && !invite.InteractiveV61SessionFresh(value.Profile, acceptStartedWall) {
		return "", invite.InteractiveSession{}, fmt.Errorf("%w: signed v6.1 Invite parent lifetime has expired", invite.ErrSessionExpired)
	}
	if ctx == nil {
		ctx = n.ctx
	}
	n.interactiveV6AcceptMu.Lock()
	defer n.interactiveV6AcceptMu.Unlock()
	outerDigest := invite.InteractiveV5Digest(raw)
	n.interactiveMu.Lock()
	if existing := n.interactiveSessions[value.SessionID]; existing != nil {
		if existing.v5 != nil && existing.v5.inviteV6Digest == outerDigest && existing.v5.acceptV6URI != "" {
			uri, view := existing.v5.acceptV6URI, existing.view
			n.interactiveMu.Unlock()
			return uri, view, nil
		}
		n.interactiveMu.Unlock()
		return "", invite.InteractiveSession{}, invite.ErrReplayDetected
	}
	n.interactiveMu.Unlock()
	// The responder needs its own current evidence before the v5 Accept
	// snapshots local candidates. This runs only after the signed Invite and
	// explicitly confirmed initiator identity have been validated. Failure is
	// optional and preserves the ordinary v5 candidate/fallback path.
	if err := n.prepareInteractiveV6PredictiveEvidence(ctx); err != nil && ctx.Err() != nil {
		return "", invite.InteractiveSession{}, err
	}

	coreAcceptURI, view, err := n.acceptInteractiveInviteV5(ctx, value.CoreInviteURI, confirmedInitiator, false)
	if err != nil {
		return "", view, err
	}
	var answer invite.InteractiveAcceptV6
	if value.Protocol == invite.InteractiveSessionV61ProtocolID {
		predictions := n.interactiveV6Predictions(view.ID)
		profile := n.interactiveV6ConnectivityProfile(view.ID, invite.InteractiveV5Digest(coreAcceptURI))
		answer, err = invite.NewInteractiveAcceptV61At(n.host.Peerstore().PrivKey(n.host.ID()), raw, coreAcceptURI, predictions, profile, n.wallNow())
	} else {
		prediction := n.interactiveV6Prediction(view.ID)
		answer, err = invite.NewInteractiveAcceptV6(n.host.Peerstore().PrivKey(n.host.ID()), raw, coreAcceptURI, prediction)
	}
	if err != nil {
		n.expireInteractiveV5ICE(view.ID, "v6 Accept creation failed")
		return "", view, err
	}
	acceptURI, err := invite.FormatInteractiveAcceptV6URI(answer, raw)
	if err != nil {
		n.expireInteractiveV5ICE(view.ID, "v6 Accept formatting failed")
		return "", view, err
	}
	if err := n.bindInteractiveV6Invite(view.ID, outerDigest, acceptURI); err != nil {
		n.expireInteractiveV5ICE(view.ID, "v6 Accept binding failed")
		return "", view, err
	}
	n.setInteractiveV6Version(view.ID, value.Protocol)
	if value.Protocol == invite.InteractiveSessionV61ProtocolID {
		if err := n.setInteractiveV61ParentLifetime(view.ID, value.Profile, acceptStartedWall, acceptStartedElapsed, true); err != nil {
			n.expireInteractiveV5ICE(view.ID, "v6.1 parent Invite expired during Accept")
			return "", view, err
		}
		n.capInteractiveV61RemoteCandidates(view.ID, value.Profile.IssuedAtUnixMillis)
		n.anchorInteractiveV61RemoteICE(view.ID, value.Profile)
	}
	// A prediction is optional. If the signed hint is stale or the current
	// endpoint/generation/candidate policy no longer admits it, continue with
	// the exact wrapped v5 candidate set and budgets.
	n.installInteractiveV6Predictions(view.ID, invite.InteractiveV5Digest(value.CoreInviteURI), invite.InteractiveV5Digest(coreAcceptURI), value.Initiator, value.Predictions)
	if value.Prediction != nil {
		n.installInteractiveV6Prediction(view.ID, invite.InteractiveV5Digest(value.CoreInviteURI), invite.InteractiveV5Digest(coreAcceptURI), value.Initiator, value.Prediction)
	}
	n.installInteractiveV6Profile(view.ID, value.Profile)
	if err := n.startInteractiveV4Checks(view.ID); err != nil {
		n.endInteractiveV61Attempt(view.ID)
		return "", view, err
	}
	return acceptURI, n.interactiveSession(view.ID), nil
}

// ConnectInteractiveInviteV6 binds the Accept to the exact locally issued v6
// and v5 Invites before entering the shared v5/Genesis checks lifecycle.
func (n *Node) ConnectInteractiveInviteV6(ctx context.Context, raw string, confirmedResponder peer.ID) (invite.InteractiveSession, error) {
	if n == nil || ctx == nil || n.ctx == nil || n.ctx.Err() != nil {
		return invite.InteractiveSession{}, errors.New("node and bounded connection context are required")
	}
	answer, err := invite.ParseInteractiveAcceptV6URI(raw)
	if err != nil {
		return invite.InteractiveSession{}, err
	}
	if confirmedResponder == "" || confirmedResponder.String() != answer.Responder {
		return invite.InteractiveSession{}, errors.New("the full v6 responder Peer ID must be explicitly confirmed")
	}
	connectStartedElapsed := n.monotonicElapsed()
	n.interactiveMu.Lock()
	entry := n.interactiveSessions[answer.SessionID]
	if entry == nil || entry.v5 == nil || entry.v4 == nil || entry.v4.invite == nil || entry.view.Direction != "initiator" {
		n.interactiveMu.Unlock()
		return invite.InteractiveSession{}, errors.New("no active local v6 Invite matches this Accept")
	}
	outerDigest, coreDigest, expectedOuterProtocol := entry.v5.inviteV6Digest, entry.v5.inviteDigest, entry.v5.inviteV6Protocol
	parentExpiresAt, parentExpiryElapsed := entry.v5.v6ParentExpiresAt, entry.v5.v6ParentExpiryElapsed
	if outerDigest == "" || outerDigest != answer.InviteDigest {
		n.interactiveMu.Unlock()
		return invite.InteractiveSession{}, fmt.Errorf("%w: v6 Accept references another exact Invite", invite.ErrReplayDetected)
	}
	if expectedOuterProtocol == "" || answer.Protocol != expectedOuterProtocol {
		n.interactiveMu.Unlock()
		return invite.InteractiveSession{}, errors.New("v6 Accept protocol does not match the exact local Invite version")
	}
	localInvite := *entry.v4.invite
	n.interactiveMu.Unlock()
	if err := invite.VerifyInteractiveAcceptV6Bound(answer, outerDigest, coreDigest, n.host.ID().String()); err != nil {
		return invite.InteractiveSession{}, err
	}
	coreAccept, err := invite.ParseInteractiveAcceptV5URI(answer.CoreAcceptURI)
	if err != nil {
		return invite.InteractiveSession{}, err
	}
	if err := invite.VerifyInteractiveAcceptV5ForInvite(coreAccept, coreDigest, localInvite); err != nil {
		return invite.InteractiveSession{}, err
	}
	if answer.Protocol == invite.InteractiveSessionV61ProtocolID {
		if parentExpiryElapsed <= 0 || connectStartedElapsed >= parentExpiryElapsed || parentExpiresAt.IsZero() ||
			time.UnixMilli(answer.Profile.IssuedAtUnixMillis).After(parentExpiresAt) {
			return invite.InteractiveSession{}, fmt.Errorf("%w: v6.1 Accept is outside the signed parent Invite lifetime", invite.ErrSessionExpired)
		}
		if err := n.beginInteractiveV61Attempt(answer.SessionID, connectStartedElapsed); err != nil {
			return invite.InteractiveSession{}, err
		}
	}
	view, err := n.connectInteractiveInviteV5(ctx, answer.CoreAcceptURI, confirmedResponder, false)
	if err != nil {
		return view, err
	}
	if view.State == "session authenticated" {
		n.endInteractiveV61Attempt(answer.SessionID)
		n.setInteractiveV6Version(answer.SessionID, answer.Protocol)
		return n.interactiveSession(answer.SessionID), nil
	}
	if answer.Protocol == invite.InteractiveSessionV61ProtocolID {
		n.capInteractiveV61RemoteCandidates(answer.SessionID, answer.Profile.IssuedAtUnixMillis)
		n.anchorInteractiveV61RemoteICE(answer.SessionID, answer.Profile)
	}
	n.installInteractiveV6Predictions(answer.SessionID, coreDigest, invite.InteractiveV5Digest(answer.CoreAcceptURI), answer.Responder, answer.Predictions)
	if answer.Prediction != nil {
		n.installInteractiveV6Prediction(answer.SessionID, coreDigest, invite.InteractiveV5Digest(answer.CoreAcceptURI), answer.Responder, answer.Prediction)
	}
	n.installInteractiveV6Profile(answer.SessionID, answer.Profile)
	n.setInteractiveV6Version(answer.SessionID, answer.Protocol)
	if err := n.startInteractiveV4Checks(answer.SessionID); err != nil {
		n.endInteractiveV61Attempt(answer.SessionID)
		return view, err
	}
	return n.interactiveSession(answer.SessionID), nil
}

func (n *Node) bindInteractiveV6Invite(sessionID, digest, acceptURI string) error {
	n.interactiveMu.Lock()
	defer n.interactiveMu.Unlock()
	entry := n.interactiveSessions[sessionID]
	if entry == nil || entry.v5 == nil || digest == "" || acceptURI == "" {
		return errors.New("v6 session is unavailable")
	}
	if entry.v5.inviteV6Digest != "" && entry.v5.inviteV6Digest != digest {
		return errors.New("v6 session is bound to another exact Invite")
	}
	entry.v5.inviteV6Digest = digest
	entry.v5.acceptV6URI = acceptURI
	return nil
}

func (n *Node) installInteractiveV6Prediction(sessionID, inviteDigest, acceptDigest, target string, prediction *invite.PredictedCandidateV6) bool {
	if prediction == nil || !invite.PredictionFreshV6(prediction, n.wallNow()) {
		return false // A stale or absent hint never blocks the wrapped v5 lifecycle.
	}
	candidate, err := ice.UnmarshalCandidate(prediction.Candidate)
	if err != nil || candidate == nil {
		return false
	}
	id, err := peer.Decode(target)
	if err != nil || id == n.host.ID() {
		return false
	}
	if err := validateInteractiveV5Candidate(candidate, id, n.coordinationCandidatePolicy()); err != nil {
		return false
	}
	// Read generation state before taking interactiveMu. These accessors may
	// consult the shared-socket monitor and must not be called while holding the
	// session lock.
	now := n.wallNow()
	currentNetworkGeneration := n.currentNetworkGeneration(now)
	var stunNetworkGeneration uint64
	if n.stun != nil {
		stunNetworkGeneration = n.stun.NetworkGeneration()
	}
	currentSocketGenerations := n.currentSocketGenerations()
	n.interactiveMu.Lock()
	entry := n.interactiveSessions[sessionID]
	if entry == nil || entry.v5 == nil || entry.v5.inviteDigest != inviteDigest || entry.v5.acceptDigest != acceptDigest || entry.v5.target != id || !entry.v5.localICE.Available || !entry.v5.remoteICE.Available {
		n.interactiveMu.Unlock()
		return false
	}
	state := entry.v5
	if state.networkGeneration == 0 || currentNetworkGeneration != state.networkGeneration || stunNetworkGeneration != state.networkGeneration ||
		currentSocketGenerations[state.socketID] != state.socketGeneration {
		n.interactiveMu.Unlock()
		return false
	}
	for _, existing := range state.remoteICE.Candidates {
		if existing == prediction.Candidate {
			n.interactiveMu.Unlock()
			return false
		}
	}
	if len(state.remoteICE.Candidates) >= invite.InteractiveSessionV5MaxICECandidates {
		n.interactiveMu.Unlock()
		return false
	}
	state.remoteICE.Candidates = append(state.remoteICE.Candidates, prediction.Candidate)
	if state.remoteCandidateModels == nil {
		state.remoteCandidateModels = make(map[string]string)
	}
	state.remoteCandidateModels[prediction.Candidate] = prediction.Model
	entry.view.ICECandidateCount = len(state.remoteICE.Candidates)
	entry.view.UpdatedAt = now
	n.interactiveMu.Unlock()
	return true
}

func (n *Node) installInteractiveV6Predictions(sessionID, inviteDigest, acceptDigest, target string, predictions []invite.PredictedCandidateV6) int {
	installed := 0
	for index := range predictions {
		if installed >= invite.InteractiveV6MaxPredictions {
			break
		}
		if n.installInteractiveV6Prediction(sessionID, inviteDigest, acceptDigest, target, &predictions[index]) {
			installed++
		}
	}
	return installed
}

func (n *Node) installInteractiveV6Profile(sessionID string, profile *invite.ConnectivityProfileV61) bool {
	if profile == nil || profile.SessionID != sessionID {
		return false
	}
	n.interactiveMu.Lock()
	defer n.interactiveMu.Unlock()
	entry := n.interactiveSessions[sessionID]
	if entry == nil || entry.v5 == nil {
		return false
	}
	entry.v5.remoteProfileRequired = true
	if !invite.ConnectivityProfileFreshV61(profile, n.wallNow()) {
		return false
	}
	copy := *profile
	copy.Capabilities = append([]string(nil), profile.Capabilities...)
	copy.EnabledCapabilities = append([]string(nil), profile.EnabledCapabilities...)
	copy.AvailableCapabilities = append([]string(nil), profile.AvailableCapabilities...)
	copy.WebRTCDirectCandidates = append([]invite.WebRTCDirectCandidateV61(nil), profile.WebRTCDirectCandidates...)
	entry.v5.remoteProfile = &copy
	return true
}

func (n *Node) interactiveV6ConnectivityProfile(sessionID, transcriptDigest string) invite.ConnectivityProfileV61 {
	now := n.wallNow()
	profile := invite.ConnectivityProfileV61{SchemaVersion: invite.ConnectivityProfileV61SchemaBase, SessionID: sessionID,
		TranscriptSHA256: transcriptDigest, IssuedAtUnixMillis: now.UnixMilli(),
		TTLMillis:    uint32(invite.InteractiveV6MaxTTL / time.Millisecond),
		Capabilities: []string{"coordination-v2", "dcutr", "direct-genesis", "ice-assisted-quic", "predictive-traversal", "relay-v2"}}
	profile.WebRTCDirectCandidates = n.localInteractiveV6WebRTCCandidates(now)
	if len(profile.WebRTCDirectCandidates) != 0 {
		profile.SchemaVersion = invite.ConnectivityProfileV61SchemaWebRTC
		profile.Capabilities = append(profile.Capabilities, "webrtc-direct")
	}
	if generation := n.currentNetworkGeneration(now); generation != 0 {
		profile.OwnerNetworkGeneration = generation
	}
	n.interactiveMu.Lock()
	if entry := n.interactiveSessions[sessionID]; entry != nil && entry.v5 != nil {
		if entry.v5.localICE.Available {
			profile.OwnerNetworkGeneration = entry.v5.networkGeneration
			profile.OwnerSocketGeneration = entry.v5.socketGeneration
		}
	}
	n.interactiveMu.Unlock()
	return profile
}

func (n *Node) localInteractiveV6WebRTCCandidates(now time.Time) []invite.WebRTCDirectCandidateV61 {
	if n == nil || n.externalSelfSTUNOnly || n.host == nil || now.IsZero() {
		return nil
	}
	generation := n.currentNetworkGeneration(now)
	if generation == 0 {
		return nil
	}
	knownPublic := make(map[string]struct{})
	if n.reachability != nil {
		for _, address := range n.reachability.snapshot(now, n.currentSocketGenerations()).PublicAddresses {
			knownPublic[address] = struct{}{}
		}
	}
	var mappings portmapping.Snapshot
	if n.portMapping != nil {
		mappings = n.portMapping.Snapshot()
	}
	seen := make(map[string]struct{})
	result := make([]invite.WebRTCDirectCandidateV61, 0, invite.InteractiveV6MaxWebRTCCandidates)
	for _, address := range n.host.Addrs() {
		if len(result) >= invite.InteractiveV6MaxWebRTCCandidates {
			break
		}
		if _, err := address.ValueForProtocol(ma.P_WEBRTC_DIRECT); err != nil {
			continue
		}
		base := address
		if _, err := address.ValueForProtocol(ma.P_P2P); err == nil {
			info, parseErr := peer.AddrInfoFromP2pAddr(address)
			if parseErr != nil || info.ID != n.host.ID() || len(info.Addrs) != 1 {
				continue
			}
			base = info.Addrs[0]
		}
		if len(base.String()) == 0 || len(base.String()) > invite.InteractiveV6WebRTCCandidateMaxBytes {
			continue
		}
		var provenance string
		diagnostic := false
		if _, ok := knownPublic[base.String()]; ok {
			provenance = "autonat-confirmed"
		} else if multiaddrHasPublicIP(base) {
			if interactiveV6AddressHasActiveMapping(base, mappings, now) {
				provenance = "active-port-mapping-lease"
			} else {
				provenance = "owned-public-listener"
			}
		} else if n.relayDiagnostic && multiaddrHasLoopbackIP(base) {
			provenance, diagnostic = "diagnostic-loopback", true
		} else {
			continue
		}
		full := base.Encapsulate(mustPeerID(n.host.ID().String())).String()
		if _, exists := seen[full]; exists {
			continue
		}
		seen[full] = struct{}{}
		result = append(result, invite.WebRTCDirectCandidateV61{Address: full, Provenance: provenance,
			IssuedAtUnixMillis: now.UnixMilli(), TTLMillis: uint32(invite.InteractiveV6MaxTTL / time.Millisecond),
			OwnerNetworkGeneration: generation, DiagnosticLoopback: diagnostic})
	}
	sort.Slice(result, func(i, j int) bool { return result[i].Address < result[j].Address })
	return result
}

func interactiveV6AddressHasActiveMapping(address ma.Multiaddr, mapping portmapping.Snapshot, now time.Time) bool {
	if mapping.Mode != "enabled" {
		return false
	}
	rawIP, err := address.ValueForProtocol(ma.P_IP4)
	if err != nil {
		rawIP, err = address.ValueForProtocol(ma.P_IP6)
	}
	portText, portErr := address.ValueForProtocol(ma.P_UDP)
	if err != nil || portErr != nil {
		return false
	}
	wantIP, ipErr := netip.ParseAddr(rawIP)
	wantPort, parseErr := strconv.Atoi(portText)
	if ipErr != nil || parseErr != nil {
		return false
	}
	for _, lease := range mapping.Mappings {
		if lease.Status != "mapped · unverified" || !lease.ExpiresAt.After(now) {
			continue
		}
		host, port, splitErr := net.SplitHostPort(lease.External)
		if splitErr != nil {
			continue
		}
		ip, err := netip.ParseAddr(host)
		if err != nil {
			continue
		}
		externalPort, err := strconv.Atoi(port)
		if err == nil && ip == wantIP && externalPort == wantPort {
			return true
		}
	}
	return false
}

func multiaddrHasPublicIP(address ma.Multiaddr) bool {
	return netpolicy.IsPublicMultiaddr(address)
}

func multiaddrHasLoopbackIP(address ma.Multiaddr) bool {
	for _, code := range []int{ma.P_IP4, ma.P_IP6} {
		raw, err := address.ValueForProtocol(code)
		if err != nil {
			continue
		}
		ip, err := netip.ParseAddr(raw)
		return err == nil && ip.IsLoopback()
	}
	return false
}

func (n *Node) interactiveV6RemoteSupportsICE(sessionID string) bool {
	supported, _ := n.interactiveV6RemoteICEEligibility(sessionID)
	return supported
}

// interactiveV6RemoteICEEligibility preserves the existing ICE gate while
// returning the exact local reason used by the planner when remote evidence
// cannot authorize checks. In particular, a signed profile that declared ICE
// support but was not installed because its freshness had expired is not
// reported as a peer that disabled the capability.
func (n *Node) interactiveV6RemoteICEEligibility(sessionID string) (bool, string) {
	n.interactiveMu.Lock()
	entry := n.interactiveSessions[sessionID]
	if entry == nil || entry.v5 == nil || !entry.v5.remoteProfileRequired {
		n.interactiveMu.Unlock()
		return true, "" // v6.0 and v5 peers retain their established ICE behavior.
	}
	if entry.v5.remoteProfile == nil {
		n.interactiveMu.Unlock()
		return false, "remote-profile-missing"
	}
	profile := *entry.v5.remoteProfile
	profile.Capabilities = append([]string(nil), entry.v5.remoteProfile.Capabilities...)
	profile.EnabledCapabilities = append([]string(nil), entry.v5.remoteProfile.EnabledCapabilities...)
	profile.AvailableCapabilities = append([]string(nil), entry.v5.remoteProfile.AvailableCapabilities...)
	v7 := entry.v5.inviteV6Protocol == invite.InteractiveSessionV7ProtocolID
	monotonicDeadline := entry.v5.remoteProfileDeadline
	n.interactiveMu.Unlock()
	if v7 && monotonicDeadline <= n.monotonicElapsed() || !v7 && !invite.ConnectivityProfileFreshV61(&profile, n.wallNow()) {
		return false, "stale-observation"
	}
	for _, capability := range profile.Capabilities {
		if capability == "ice-assisted-quic" {
			return true, ""
		}
	}
	return false, "capability-disabled"
}

func (n *Node) interactiveV6WebRTCCandidates(sessionID string, target peer.ID) []ma.Multiaddr {
	if n == nil || target == "" {
		return nil
	}
	n.interactiveMu.Lock()
	entry := n.interactiveSessions[sessionID]
	if entry == nil || entry.v5 == nil || !entry.v5.remoteProfileRequired || entry.v5.remoteProfile == nil {
		n.interactiveMu.Unlock()
		return nil
	}
	profile := *entry.v5.remoteProfile
	profile.Capabilities = append([]string(nil), profile.Capabilities...)
	profile.EnabledCapabilities = append([]string(nil), profile.EnabledCapabilities...)
	profile.AvailableCapabilities = append([]string(nil), profile.AvailableCapabilities...)
	profile.WebRTCDirectCandidates = append([]invite.WebRTCDirectCandidateV61(nil), profile.WebRTCDirectCandidates...)
	v7 := entry.v5.inviteV6Protocol == invite.InteractiveSessionV7ProtocolID
	profileDeadline := entry.v5.remoteProfileDeadline
	webRTCCandidateDeadlines := make(map[string]time.Duration, len(entry.v5.remoteWebRTCCandidateDeadlines))
	for candidate, deadline := range entry.v5.remoteWebRTCCandidateDeadlines {
		webRTCCandidateDeadlines[candidate] = deadline
	}
	n.interactiveMu.Unlock()
	now := n.wallNow()
	if profile.SchemaVersion != invite.ConnectivityProfileV61SchemaWebRTC || profile.OwnerNetworkGeneration == 0 ||
		(v7 && profileDeadline <= n.monotonicElapsed()) || (!v7 && !invite.ConnectivityProfileFreshV61(&profile, now)) {
		return nil
	}
	if !slices.Contains(profile.Capabilities, "webrtc-direct") {
		return nil
	}
	result := make([]ma.Multiaddr, 0, len(profile.WebRTCDirectCandidates))
	for _, candidate := range profile.WebRTCDirectCandidates {
		if candidate.OwnerNetworkGeneration != profile.OwnerNetworkGeneration || candidate.IssuedAtUnixMillis <= 0 || candidate.TTLMillis == 0 {
			continue
		}
		if v7 {
			key := candidate.Address + "|" + fmt.Sprint(candidate.OwnerNetworkGeneration)
			if webRTCCandidateDeadlines[key] <= n.monotonicElapsed() {
				continue
			}
		} else {
			issued := time.UnixMilli(candidate.IssuedAtUnixMillis)
			if issued.After(now) || !now.Before(issued.Add(time.Duration(candidate.TTLMillis)*time.Millisecond)) {
				continue
			}
		}
		address, err := ma.NewMultiaddr(candidate.Address)
		if err != nil {
			continue
		}
		info, err := peer.AddrInfoFromP2pAddr(address)
		if err != nil || info.ID != target || len(info.Addrs) != 1 {
			continue
		}
		base := info.Addrs[0]
		if _, err := base.ValueForProtocol(ma.P_WEBRTC_DIRECT); err != nil {
			continue
		}
		if !netpolicy.IsPublicMultiaddr(base) && !(candidate.DiagnosticLoopback && n.relayDiagnostic && multiaddrHasLoopbackIP(base)) {
			continue
		}
		result = append(result, base)
	}
	return result
}

func (n *Node) dialInteractiveV6WebRTCState(ctx context.Context, sessionID string, target peer.ID) error {
	if ctx == nil || target == "" {
		return errors.New("WebRTC Direct requires a bounded session and expected Peer ID")
	}
	addresses := n.interactiveV6WebRTCCandidates(sessionID, target)
	if len(addresses) == 0 {
		return errors.New("no fresh signed WebRTC Direct candidate is available")
	}
	const maxCandidatesPerStage = 2
	var lastErr error
	for attempted := 0; attempted < maxCandidatesPerStage && ctx.Err() == nil && !n.Connected(target); attempted++ {
		n.interactiveMu.Lock()
		entry := n.interactiveSessions[sessionID]
		if entry == nil || entry.v4 == nil || entry.v5 == nil || entry.v5.target != target || entry.v4.webRTCCandidateOffset >= len(addresses) {
			n.interactiveMu.Unlock()
			break
		}
		index := entry.v4.webRTCCandidateOffset
		n.interactiveMu.Unlock()

		attempt, err := n.incrementInteractiveV4DialAttempt(sessionID)
		if err != nil {
			return err
		}
		n.interactiveMu.Lock()
		entry = n.interactiveSessions[sessionID]
		if entry == nil || entry.v4 == nil || entry.v4.webRTCCandidateOffset != index {
			n.interactiveMu.Unlock()
			return errors.New("WebRTC candidate session changed before its bounded dial")
		}
		entry.v4.webRTCCandidateOffset++
		n.interactiveMu.Unlock()

		view := n.interactiveSession(sessionID)
		n.emit(Event{Kind: "interactive-v6-webrtc-direct-attempt", PeerID: target, Connections: n.ConnectionCount(),
			InteractiveSession: &view, inspectorSessionID: sessionID, NetworkGeneration: n.currentNetworkGeneration(time.Now()),
			inspectorDirection: "outbound", inspectorDialMode: "ordinary", inspectorPath: "direct",
			inspectorTransport: "webrtc-direct", inspectorSocketGeneration: n.interactiveSocketGenerationForSession(sessionID)})
		started := time.Now()
		dialCtx, cancel := context.WithTimeout(ctx, interactiveDialTimeout)
		dialCtx = network.WithForceDirectDial(dialCtx, "session-bound WebRTC Direct candidate")
		select {
		case n.dialSem <- struct{}{}:
		case <-dialCtx.Done():
			cancel()
			n.recordInteractiveDialAttempt(sessionID, attempt, "direct", "ordinary", "webrtc-direct", "failed",
				time.Since(started), dialCtx.Err())
			return dialCtx.Err()
		}
		err = n.host.Connect(dialCtx, peer.AddrInfo{ID: target, Addrs: []ma.Multiaddr{addresses[index]}})
		<-n.dialSem
		cancel()
		if n.hasInteractiveTransport(target, "libp2p-webrtc-direct") {
			n.recordInteractiveDialAttempt(sessionID, attempt, "direct", "ordinary", "webrtc-direct", "connected", time.Since(started), nil)
			return nil // Host transport completed DTLS and its built-in Noise Peer ID authentication.
		}
		if n.Connected(target) {
			n.recordInteractiveDialAttempt(sessionID, attempt, "direct", "ordinary", "webrtc-direct", "superseded",
				time.Since(started), errors.New("superseded by authenticated success"))
			return nil // A concurrent authenticated Core path won; keep that connection and stop dialing.
		}
		outcome := "completed"
		if err != nil {
			outcome = "failed"
		}
		n.recordInteractiveDialAttempt(sessionID, attempt, "direct", "ordinary", "webrtc-direct", outcome, time.Since(started), err)
		if err != nil {
			lastErr = errors.New("bounded WebRTC Direct candidate attempt failed")
			n.emitInteractive("interactive-v6-webrtc-direct-attempt-failed", n.interactiveSession(sessionID), lastErr)
		}
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if lastErr == nil {
		lastErr = errors.New("bounded WebRTC Direct candidates did not establish the expected Host connection")
	}
	return lastErr
}

func (n *Node) hasInteractiveTransport(target peer.ID, transport string) bool {
	if n == nil || n.host == nil || target == "" {
		return false
	}
	for _, connection := range n.host.Network().ConnsToPeer(target) {
		if connectionTransport(connection) == transport {
			return true
		}
	}
	return false
}

func (n *Node) setInteractiveV6Version(sessionID, protocol string) {
	n.interactiveMu.Lock()
	if entry := n.interactiveSessions[sessionID]; entry != nil {
		if entry.v5 != nil {
			entry.v5.inviteV6Protocol = protocol
		}
		entry.view.ProtocolVersion = invite.InteractiveSessionV6Schema
		entry.view.UpdatedAt = n.wallNow()
	}
	n.interactiveMu.Unlock()
}

// setInteractiveV61ParentLifetime separates the signed user-facing session
// lifetime from every shorter candidate/credential lifetime. The monotonic
// local deadline is anchored at the action's start, while the signed profile
// supplies the common 30-minute parent expiry.
func (n *Node) setInteractiveV61ParentLifetime(sessionID string, profile *invite.ConnectivityProfileV61,
	startedWall time.Time, startedElapsed time.Duration, startAttempt bool) error {
	expiresAt, ok := invite.InteractiveV61SessionExpiry(profile)
	if !ok || startedWall.Before(time.UnixMilli(profile.IssuedAtUnixMillis)) || !startedWall.Before(expiresAt) {
		return fmt.Errorf("%w: invalid or expired signed v6.1 parent Invite", invite.ErrSessionExpired)
	}
	parentExpiryElapsed := startedElapsed + expiresAt.Sub(startedWall)
	n.interactiveMu.Lock()
	defer n.interactiveMu.Unlock()
	entry := n.interactiveSessions[sessionID]
	if entry == nil || entry.v4 == nil || entry.v5 == nil || entry.v5.inviteV6Protocol != invite.InteractiveSessionV61ProtocolID {
		return errors.New("active v6.1 session is unavailable")
	}
	entry.v5.v6ParentExpiresAt = expiresAt
	entry.v5.v6ParentExpiryElapsed = parentExpiryElapsed
	entry.view.IssuedAt = time.UnixMilli(profile.IssuedAtUnixMillis)
	entry.view.ExpiresAt = expiresAt
	entry.localExpiryElapsed = parentExpiryElapsed + invite.InteractiveV61ConnectWindow
	entry.localExpirySet = true
	entry.v4.manualDeadlineElapsed = entry.localExpiryElapsed
	if entry.candidateExpiryElapsed == nil {
		entry.candidateExpiryElapsed = make(map[string]time.Duration)
	}
	if startAttempt {
		attemptDeadline := startedElapsed + invite.InteractiveV61ConnectWindow
		if attemptDeadline > entry.localExpiryElapsed {
			attemptDeadline = entry.localExpiryElapsed
		}
		if attemptDeadline <= n.monotonicElapsed() {
			return fmt.Errorf("%w: v6.1 connection window expired before connectivity checks started", invite.ErrSessionExpired)
		}
		entry.v5.v6AttemptActive = true
		entry.v5.v6AttemptDeadline = attemptDeadline
		entry.v4.checkDeadlineElapsed = attemptDeadline
		entry.v4.checkDeadlineSet = true
	}
	entry.view.UpdatedAt = n.wallNow()
	n.interactiveStarted[sessionID] = entry.localExpiryElapsed
	return nil
}

func (n *Node) beginInteractiveV61Attempt(sessionID string, startedElapsed time.Duration) error {
	n.interactiveMu.Lock()
	defer n.interactiveMu.Unlock()
	entry := n.interactiveSessions[sessionID]
	if entry == nil || entry.v4 == nil || entry.v5 == nil || entry.v5.inviteV6Protocol != invite.InteractiveSessionV61ProtocolID ||
		entry.v5.v6ParentExpiryElapsed <= 0 || startedElapsed >= entry.v5.v6ParentExpiryElapsed {
		return fmt.Errorf("%w: v6.1 Invite is no longer valid", invite.ErrSessionExpired)
	}
	deadline := startedElapsed + invite.InteractiveV61ConnectWindow
	if deadline > entry.localExpiryElapsed {
		deadline = entry.localExpiryElapsed
	}
	if deadline <= n.monotonicElapsed() {
		return fmt.Errorf("%w: v6.1 connection window expired", invite.ErrSessionExpired)
	}
	entry.v5.v6AttemptActive = true
	entry.v5.v6AttemptDeadline = deadline
	entry.v4.checkDeadlineElapsed = deadline
	entry.v4.checkDeadlineSet = true
	entry.v4.manualDeadlineElapsed = deadline
	return nil
}

func (n *Node) endInteractiveV61Attempt(sessionID string) {
	n.interactiveMu.Lock()
	if entry := n.interactiveSessions[sessionID]; entry != nil && entry.v5 != nil {
		entry.v5.v6AttemptActive = false
	}
	n.interactiveMu.Unlock()
}

// capInteractiveV61RemoteCandidates preserves the original signed envelope
// age. v4 candidate claims lack their own issue timestamps; the v6.1 signed
// profile is the only available receipt-independent age anchor.
func (n *Node) capInteractiveV61RemoteCandidates(sessionID string, issuedAtUnixMillis int64) {
	if n == nil || issuedAtUnixMillis <= 0 {
		return
	}
	issued := time.UnixMilli(issuedAtUnixMillis)
	now, elapsed := n.wallNow(), n.monotonicElapsed()
	deadline, ok := monotonicDeadline(now, elapsed, issued.Add(interactiveCandidateTTL), 0)
	n.interactiveMu.Lock()
	defer n.interactiveMu.Unlock()
	entry := n.interactiveSessions[sessionID]
	if entry == nil || entry.v4 == nil {
		return
	}
	var state invite.InteractiveCandidateStateV3
	if entry.view.Direction == "responder" && entry.v4.invite != nil {
		state = entry.v4.invite.State
	} else if entry.view.Direction == "initiator" && entry.v4.accept != nil {
		state = entry.v4.accept.State
	}
	for _, candidate := range state.Candidates {
		key := interactiveV4CandidateDeadlineKey(state.PeerID, candidate.ObservationID)
		if !ok || deadline <= elapsed {
			delete(entry.candidateExpiryElapsed, key)
			continue
		}
		if current, exists := entry.candidateExpiryElapsed[key]; !exists || current > deadline {
			entry.candidateExpiryElapsed[key] = deadline
		}
	}
}

// anchorInteractiveV61RemoteICE uses the sender's signed envelope issue time
// as the only timestamp available for the nested v5 credentials. It never
// restarts their TTL at local receipt; an expired offer is omitted and the
// unchanged v4/Genesis fallback remains available.
func (n *Node) anchorInteractiveV61RemoteICE(sessionID string, profile *invite.ConnectivityProfileV61) {
	if n == nil || profile == nil || profile.IssuedAtUnixMillis <= 0 {
		return
	}
	now, elapsed := n.wallNow(), n.monotonicElapsed()
	n.interactiveMu.Lock()
	defer n.interactiveMu.Unlock()
	entry := n.interactiveSessions[sessionID]
	if entry == nil || entry.v5 == nil || !entry.v5.remoteICE.Available {
		return
	}
	expires := time.UnixMilli(profile.IssuedAtUnixMillis).Add(time.Duration(entry.v5.remoteICE.TTLMillis) * time.Millisecond)
	deadline, ok := monotonicDeadline(now, elapsed, expires, 0)
	if !ok || deadline <= elapsed {
		entry.v5.remoteICE = invite.InteractiveICEParametersV5{}
		entry.v5.remoteDeadlineElapsed = elapsed
		entry.v5.status = "expired · v4 fallback"
		entry.view.ICEStatus = entry.v5.status
	} else {
		entry.v5.remoteDeadlineElapsed = deadline
	}
}

func (n *Node) interactiveV6Prediction(sessionID string) *invite.PredictedCandidateV6 {
	// A response to a legacy v6.0 Invite must stay within the models that v6.0
	// peers understand. New ordinary Invites use the separately versioned v6.1
	// portfolio below.
	predictions := n.interactiveV6PredictionsWithPortfolio(sessionID, 1,
		natprediction.NewPortfolio(natprediction.NPlusOne{}, natprediction.EVM{}))
	if len(predictions) == 0 {
		return nil
	}
	return &predictions[0]
}

func (n *Node) interactiveV6Predictions(sessionID string) []invite.PredictedCandidateV6 {
	return n.interactiveV6PredictionsWithBudget(sessionID, invite.InteractiveV6MaxPredictions)
}

func (n *Node) interactiveV6PredictionsWithBudget(sessionID string, budget int) []invite.PredictedCandidateV6 {
	return n.interactiveV6PredictionsWithPortfolio(sessionID, budget, natprediction.ProductionPortfolio())
}

func (n *Node) interactiveV6PredictionsWithPortfolio(sessionID string, budget int, portfolio natprediction.Portfolio) []invite.PredictedCandidateV6 {
	if n == nil || n.externalSelfSTUNOnly || n.natProfiler == nil || n.stun == nil {
		return nil
	}
	n.interactiveMu.Lock()
	entry := n.interactiveSessions[sessionID]
	if entry == nil || entry.v5 == nil || !entry.v5.localICE.Available || entry.v5.networkGeneration == 0 || entry.v5.socketID == "" {
		n.interactiveMu.Unlock()
		return nil
	}
	socketID, socketIndex := entry.v5.socketID, entry.v5.socketIndex
	socketGeneration, networkGeneration := entry.v5.socketGeneration, entry.v5.networkGeneration
	candidates := append([]string(nil), entry.v5.localICE.Candidates...)
	n.interactiveMu.Unlock()
	now := n.wallNow()
	if n.currentNetworkGeneration(now) != networkGeneration || n.stun.NetworkGeneration() != networkGeneration || n.currentSocketGenerations()[socketID] != socketGeneration {
		return nil
	}
	localAddress, err := n.stun.LocalAddr(socketIndex)
	if err != nil {
		return nil
	}
	localUDP, ok := localAddress.(*net.UDPAddr)
	if !ok || localUDP.Port < 1 || localUDP.Port > 65535 {
		return nil
	}
	related := interactiveV6RelatedSocket(candidates, localUDP.Port)
	if related == nil {
		return nil
	}
	n.natProfiler.mu.RLock()
	samples := append([]natMappingSample(nil), n.natProfiler.samples...)
	n.natProfiler.mu.RUnlock()
	if budget <= 0 {
		return nil
	}
	if remaining := invite.InteractiveSessionV5MaxICECandidates - len(candidates); remaining < budget {
		budget = remaining
	}
	if budget <= 0 {
		return nil
	}
	var predictions []invite.PredictedCandidateV6
	var evaluations []natprediction.ModelEvaluation
	if n.natInspector != nil && n.natInspector.recorder.Status(now).Enabled {
		predictions, evaluations = interactivePredictionsV61FromPortfolioTrace(samples, socketID, uint16(localUDP.Port), socketGeneration,
			networkGeneration, related, now, sessionID, budget, portfolio)
		n.recordInteractivePredictorEvaluations(sessionID, evaluations, networkGeneration, socketGeneration)
	} else {
		predictions = interactivePredictionsV61FromPortfolio(samples, socketID, uint16(localUDP.Port), socketGeneration,
			networkGeneration, related, now, sessionID, budget, portfolio)
	}
	n.recordInteractivePredictiveCandidates(sessionID, predictions, networkGeneration, socketGeneration)
	return predictions
}

func interactiveV6RelatedSocket(candidates []string, localPort int) *ice.CandidateRelatedAddress {
	for _, encoded := range candidates {
		candidate, err := ice.UnmarshalCandidate(encoded)
		if err != nil || candidate == nil || !candidate.NetworkType().IsUDP() || candidate.Component() != 1 {
			continue
		}
		if candidate.Type() == ice.CandidateTypeHost && candidate.Port() == localPort {
			return &ice.CandidateRelatedAddress{Address: candidate.Address(), Port: candidate.Port()}
		}
		if candidate.Type() == ice.CandidateTypeServerReflexive {
			related := candidate.RelatedAddress()
			if related != nil && related.Port == localPort {
				return related
			}
		}
	}
	return nil
}

func interactivePredictionV6(samples []natMappingSample, socketID string, localPort uint16, socketGeneration, networkGeneration uint64, related *ice.CandidateRelatedAddress, now time.Time, sessionID string) *invite.PredictedCandidateV6 {
	values := interactivePredictionsV61(samples, socketID, localPort, socketGeneration, networkGeneration, related, now, sessionID, 1)
	if len(values) == 0 {
		return nil
	}
	return &values[0]
}

func interactivePredictionsV61(samples []natMappingSample, socketID string, localPort uint16, socketGeneration, networkGeneration uint64,
	related *ice.CandidateRelatedAddress, now time.Time, sessionID string, budget int) []invite.PredictedCandidateV6 {
	return interactivePredictionsV61FromPortfolio(samples, socketID, localPort, socketGeneration, networkGeneration,
		related, now, sessionID, budget, natprediction.ProductionPortfolio())
}

func interactivePredictionsV61FromPortfolio(samples []natMappingSample, socketID string, localPort uint16, socketGeneration, networkGeneration uint64,
	related *ice.CandidateRelatedAddress, now time.Time, sessionID string, budget int, portfolio natprediction.Portfolio) []invite.PredictedCandidateV6 {
	predictions, _ := interactivePredictionsV61FromPortfolioTrace(samples, socketID, localPort, socketGeneration, networkGeneration,
		related, now, sessionID, budget, portfolio)
	return predictions
}

func interactivePredictionsV61FromPortfolioTrace(samples []natMappingSample, socketID string, localPort uint16, socketGeneration, networkGeneration uint64,
	related *ice.CandidateRelatedAddress, now time.Time, sessionID string, budget int, portfolio natprediction.Portfolio) ([]invite.PredictedCandidateV6, []natprediction.ModelEvaluation) {
	if related == nil || localPort == 0 || related.Port != int(localPort) || len(sessionID) < 8 || now.IsZero() {
		return nil, nil
	}
	if budget <= 0 || budget > invite.InteractiveV6MaxPredictions {
		return nil, nil
	}
	current := interactiveV6MappingObservations(samples, socketID, localPort, socketGeneration, networkGeneration, now)
	relatedIP, err := netip.ParseAddr(related.Address)
	if err != nil || related.Port < 1 || related.Port > 65535 {
		return nil, nil
	}
	hypotheses, evaluations := portfolio.SelectCandidatesWithTrace(current, now, budget)
	result := make([]invite.PredictedCandidateV6, 0, len(hypotheses))
	serializedIndices := make(map[int]int, len(hypotheses))
	for index, hypothesis := range hypotheses {
		address, port := hypothesis.Endpoint.Addr(), int(hypothesis.Endpoint.Port())
		if hypothesis.Model == "" || !hypothesis.Endpoint.IsValid() || address.Is4() != relatedIP.Is4() || address.Is6() != relatedIP.Is6() {
			continue
		}
		network := "udp4"
		if address.Is6() {
			network = "udp6"
		}
		// Pion runs one bounded RFC 8445 checklist for the signed portfolio.
		// Encode the registry order as candidate priority so a failed higher
		// ranked hypothesis falls through to the next applicable hypothesis
		// within that same ICE attempt and shared Genesis budget.
		priority := uint32(invite.InteractiveV6MaxPredictions + 1 - index)
		candidate, err := ice.NewCandidateServerReflexive(&ice.CandidateServerReflexiveConfig{
			Network: network, Address: address.String(), Port: port, Component: 1, Priority: priority,
			Foundation: fmt.Sprintf("pred%s%d", sessionID[:8], index), RelAddr: related.Address, RelPort: related.Port,
		})
		if err != nil || candidate == nil {
			continue
		}
		serializedIndices[index] = len(result)
		result = append(result, invite.PredictedCandidateV6{Provenance: "predicted-unverified", Model: hypothesis.Model,
			Candidate: candidate.Marshal(), BasisSHA256: hypothesis.BasisSHA256, IssuedAtUnixMillis: now.UnixMilli(),
			OwnerNetworkGeneration: networkGeneration, OwnerSocketGeneration: socketGeneration,
			TTLMillis: uint32(invite.InteractiveV6MaxTTL / time.Millisecond)})
	}
	for index := range evaluations {
		evaluation := &evaluations[index]
		if evaluation.Outcome == "candidate-selected" || evaluation.Outcome == "candidate-deduplicated" {
			if serialized, ok := serializedIndices[evaluation.CandidateIndex]; ok {
				evaluation.CandidateIndex = serialized
			} else {
				evaluation.Outcome = "candidate-rejected"
				evaluation.ReasonCode = "unknown"
				evaluation.CandidateIndex = -1
			}
		} else {
			evaluation.CandidateIndex = -1
		}
	}
	return result, evaluations
}

func interactiveV6MappingObservations(samples []natMappingSample, socketID string, localPort uint16,
	socketGeneration, networkGeneration uint64, now time.Time) []natprediction.MappingObservation {
	current := make([]natprediction.MappingObservation, 0, natprediction.MaxObservations)
	for _, sample := range samples {
		if sample.Source != "external-stun" || sample.Transport != "udp" || sample.LocalPort != localPort ||
			sample.SocketID != socketID || sample.SocketGeneration != socketGeneration || sample.NetworkGeneration != networkGeneration ||
			sample.At.IsZero() || sample.At.After(now) || now.Sub(sample.At) > natprediction.MaxObservationAge ||
			!isPublicNATEndpoint(sample.Destination) || !isPublicNATEndpoint(sample.Mapped) {
			continue
		}
		current = append(current, natprediction.MappingObservation{Destination: sample.Destination, Mapped: sample.Mapped, At: sample.At})
	}
	return current
}
