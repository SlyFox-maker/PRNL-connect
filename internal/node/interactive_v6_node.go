package node

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"time"

	"github.com/libp2p/go-libp2p/core/peer"
	ice "github.com/pion/ice/v4"
	"github.com/pornaul/pornaul/internal/invite"
	"github.com/pornaul/pornaul/internal/natprediction"
)

// CreateInteractiveInviteV6 preserves the established v5/ICE/Genesis path and
// adds at most one short-lived, signed N+1 or EVM hypothesis when recent
// production observations on the exact shared UDP socket support a model.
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
	prediction := n.interactiveV6Prediction(view.ID)
	value, err := invite.NewInteractiveInviteV6(n.host.Peerstore().PrivKey(n.host.ID()), coreURI, prediction)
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
	entry.view.ProtocolVersion = invite.InteractiveSessionV6Schema
	entry.view.UpdatedAt = n.wallNow()
	view = entry.view
	n.interactiveMu.Unlock()
	return uri, view, nil
}

// prepareInteractiveV6PredictiveEvidence uses the existing on-demand External
// STUN fallback to collect a bounded sequence only when v6 has no eligible
// internal invite candidate. It never runs in manual/disabled mode, never
// probes while another peer is connected, and never bypasses the standard
// provider catalog or its request/cooldown limits.
func (n *Node) prepareInteractiveV6PredictiveEvidence(ctx context.Context) error {
	if n == nil || n.externalSTUN == nil || n.stun == nil || n.natProfiler == nil || ctx == nil {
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
	localPrediction := n.interactiveV6Prediction(view.ID)
	answer, err := invite.NewInteractiveAcceptV6(n.host.Peerstore().PrivKey(n.host.ID()), raw, coreAcceptURI, localPrediction)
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
	// A prediction is optional. If the signed hint is stale or the current
	// endpoint/generation/candidate policy no longer admits it, continue with
	// the exact wrapped v5 candidate set and budgets.
	n.installInteractiveV6Prediction(view.ID, invite.InteractiveV5Digest(value.CoreInviteURI), invite.InteractiveV5Digest(coreAcceptURI), value.Initiator, value.Prediction)
	n.setInteractiveV6Version(view.ID)
	if err := n.startInteractiveV4Checks(view.ID); err != nil {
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
	n.interactiveMu.Lock()
	entry := n.interactiveSessions[answer.SessionID]
	if entry == nil || entry.v5 == nil || entry.v4 == nil || entry.v4.invite == nil || entry.view.Direction != "initiator" {
		n.interactiveMu.Unlock()
		return invite.InteractiveSession{}, errors.New("no active local v6 Invite matches this Accept")
	}
	outerDigest, coreDigest := entry.v5.inviteV6Digest, entry.v5.inviteDigest
	if outerDigest == "" || outerDigest != answer.InviteDigest {
		n.interactiveMu.Unlock()
		return invite.InteractiveSession{}, fmt.Errorf("%w: v6 Accept references another exact Invite", invite.ErrReplayDetected)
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
	view, err := n.connectInteractiveInviteV5(ctx, answer.CoreAcceptURI, confirmedResponder, false)
	if err != nil {
		return view, err
	}
	if view.State == "session authenticated" {
		n.setInteractiveV6Version(answer.SessionID)
		return n.interactiveSession(answer.SessionID), nil
	}
	n.installInteractiveV6Prediction(answer.SessionID, coreDigest, invite.InteractiveV5Digest(answer.CoreAcceptURI), answer.Responder, answer.Prediction)
	n.setInteractiveV6Version(answer.SessionID)
	if err := n.startInteractiveV4Checks(answer.SessionID); err != nil {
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
	entry.view.ICECandidateCount = len(state.remoteICE.Candidates)
	entry.view.UpdatedAt = now
	n.interactiveMu.Unlock()
	return true
}

func (n *Node) setInteractiveV6Version(sessionID string) {
	n.interactiveMu.Lock()
	if entry := n.interactiveSessions[sessionID]; entry != nil {
		entry.view.ProtocolVersion = invite.InteractiveSessionV6Schema
		entry.view.UpdatedAt = n.wallNow()
	}
	n.interactiveMu.Unlock()
}

func (n *Node) interactiveV6Prediction(sessionID string) *invite.PredictedCandidateV6 {
	if n == nil || n.natProfiler == nil || n.stun == nil {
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
	return interactivePredictionV6(samples, socketID, uint16(localUDP.Port), socketGeneration, networkGeneration, related, now, sessionID)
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
	if related == nil || localPort == 0 || related.Port != int(localPort) || len(sessionID) < 8 || now.IsZero() {
		return nil
	}
	current := interactiveV6MappingObservations(samples, socketID, localPort, socketGeneration, networkGeneration, now)
	hypothesis, ok := natprediction.ProductionPortfolio().Select(current, now)
	if !ok || hypothesis.Model == "" || !hypothesis.Endpoint.IsValid() {
		return nil
	}
	address, port := hypothesis.Endpoint.Addr(), int(hypothesis.Endpoint.Port())
	relatedIP, err := netip.ParseAddr(related.Address)
	if err != nil || related.Port < 1 || related.Port > 65535 || relatedIP.Is4() != address.Is4() || relatedIP.Is6() != address.Is6() {
		return nil
	}
	network := "udp4"
	if address.Is6() {
		network = "udp6"
	}
	candidate, err := ice.NewCandidateServerReflexive(&ice.CandidateServerReflexiveConfig{
		Network: network, Address: address.String(), Port: int(port), Component: 1, Priority: 1,
		Foundation: "pred" + sessionID[:8], RelAddr: related.Address, RelPort: related.Port,
	})
	if err != nil || candidate == nil {
		return nil
	}
	encoded := candidate.Marshal()
	return &invite.PredictedCandidateV6{Provenance: "predicted-unverified", Model: hypothesis.Model, Candidate: encoded,
		BasisSHA256: hypothesis.BasisSHA256, IssuedAtUnixMillis: now.UnixMilli(),
		OwnerNetworkGeneration: networkGeneration, OwnerSocketGeneration: socketGeneration,
		TTLMillis: uint32(invite.InteractiveV6MaxTTL / time.Millisecond)}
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
