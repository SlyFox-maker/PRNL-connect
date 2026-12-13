//go:build pornaul_lab && linux

package node

import (
	"context"
	"errors"
	"fmt"
	"math"
	"math/rand"
	"net"
	"net/netip"
	"strconv"
	"sync"
	"time"

	"github.com/libp2p/go-libp2p/core/peer"
	ice "github.com/pion/ice/v4"
	"github.com/pornaul/pornaul/internal/invite"
)

const (
	labPredictiveProbeCount = 21
	labPredictiveFirstPort  = 3479
	labPredictiveInterval   = 20 * time.Millisecond
	labPredictiveDelay      = 80 * time.Millisecond
	labPredictiveMaxOffset  = 32
)

// Lab-only serialization prevents two concurrent copies of the same Invite
// from both claiming the otherwise idempotent v5 responder session.
var labInteractiveV6AcceptMu sync.Mutex

type LabPredictionSummary struct {
	Model                      string `json:"model"`
	Status                     string `json:"status"`
	Provenance                 string `json:"provenance"`
	SampleCount                int    `json:"sample_count"`
	CandidateCount             int    `json:"candidate_count"`
	CandidatePort              int    `json:"candidate_port,omitempty"`
	Offset                     int    `json:"offset,omitempty"`
	Confidence                 string `json:"confidence"`
	SignedHostCandidateCount   int    `json:"signed_host_candidate_count"`
	SignedSrflxCandidateCount  int    `json:"signed_srflx_candidate_count"`
	SharedSocketPortMatchCount int    `json:"shared_socket_port_match_count"`
	IPv4SharedSocketMatchCount int    `json:"ipv4_shared_socket_match_count"`
}

func (n *Node) CreateInteractiveInviteV6Lab(ctx context.Context, model string, seed int64) (string, invite.InteractiveSession, LabPredictionSummary, error) {
	uri, session, err := n.CreateInteractiveInviteV5(ctx)
	if err != nil {
		return "", invite.InteractiveSession{}, LabPredictionSummary{}, err
	}
	prediction, summary, err := n.labPredictCandidate(ctx, session.ID, model, seed)
	if err != nil {
		n.expireInteractiveV5ICE(session.ID, "laboratory prediction unavailable")
		return "", session, summary, err
	}
	v, err := invite.NewInteractiveInviteV6Lab(n.host.Peerstore().PrivKey(n.host.ID()), uri, prediction)
	if err != nil {
		n.expireInteractiveV5ICE(session.ID, "laboratory v6 creation failed")
		return "", session, summary, err
	}
	wrapped, err := invite.FormatInteractiveInviteV6LabURI(v)
	if err != nil {
		n.expireInteractiveV5ICE(session.ID, "laboratory v6 formatting failed")
		return "", session, summary, err
	}
	n.interactiveMu.Lock()
	entry := n.interactiveSessions[session.ID]
	if entry == nil || entry.v5 == nil || entry.v5.inviteDigest != invite.InteractiveV5Digest(uri) {
		n.interactiveMu.Unlock()
		n.expireInteractiveV5ICE(session.ID, "laboratory v6 session changed")
		return "", session, summary, errors.New("laboratory v6 session changed while creating Invite")
	}
	entry.v5.inviteV6Digest = invite.InteractiveV5Digest(wrapped)
	entry.view.ProtocolVersion = invite.InteractiveSessionV6LabSchema
	entry.view.UpdatedAt = n.wallNow()
	view := entry.view
	n.interactiveMu.Unlock()
	return wrapped, view, summary, nil
}

func (n *Node) AcceptInteractiveInviteV6Lab(ctx context.Context, raw string, confirmedInitiator peer.ID, model string, seed int64) (string, invite.InteractiveSession, LabPredictionSummary, error) {
	v, err := invite.ParseInteractiveInviteV6LabURI(raw)
	if err != nil {
		return "", invite.InteractiveSession{}, LabPredictionSummary{}, err
	}
	if confirmedInitiator == "" || confirmedInitiator.String() != v.Initiator {
		return "", invite.InteractiveSession{}, LabPredictionSummary{}, errors.New("the full laboratory v6 signer Peer ID must be explicitly confirmed")
	}
	labInteractiveV6AcceptMu.Lock()
	defer labInteractiveV6AcceptMu.Unlock()
	n.interactiveMu.Lock()
	if existing := n.interactiveSessions[v.SessionID]; existing != nil {
		n.interactiveMu.Unlock()
		return "", invite.InteractiveSession{}, LabPredictionSummary{}, invite.ErrReplayDetected
	}
	n.interactiveMu.Unlock()
	if ctx == nil {
		ctx = n.ctx
	}
	_, view, err := n.acceptInteractiveInviteV5(ctx, v.CoreInviteURI, confirmedInitiator, false)
	if err != nil {
		return "", view, LabPredictionSummary{}, err
	}
	prediction, summary, err := n.labPredictCandidate(ctx, view.ID, model, seed)
	if err != nil {
		n.expireInteractiveV5ICE(view.ID, "laboratory prediction unavailable")
		return "", view, summary, err
	}
	answer, err := invite.NewInteractiveAcceptV6Lab(n.host.Peerstore().PrivKey(n.host.ID()), raw, n.interactiveV5AcceptURI(view.ID), prediction)
	if err != nil {
		n.expireInteractiveV5ICE(view.ID, "laboratory v6 Accept creation failed")
		return "", view, summary, err
	}
	acceptURI, err := invite.FormatInteractiveAcceptV6LabURI(answer, raw)
	if err != nil {
		n.expireInteractiveV5ICE(view.ID, "laboratory v6 Accept formatting failed")
		return "", view, summary, err
	}
	if err := n.bindInteractiveV6LabInvite(view.ID, invite.InteractiveV5Digest(raw)); err != nil {
		return "", view, summary, err
	}
	if err := n.installInteractiveV6LabPrediction(view.ID, invite.InteractiveV5Digest(v.CoreInviteURI), invite.InteractiveV5Digest(n.interactiveV5AcceptURI(view.ID)), v.Initiator, v.Prediction); err != nil {
		n.expireInteractiveV5ICE(view.ID, "laboratory v6 prediction rejected")
		return "", view, summary, err
	}
	if err := n.startInteractiveV4Checks(view.ID); err != nil {
		return "", view, summary, err
	}
	n.setInteractiveV6LabVersion(view.ID)
	return acceptURI, n.interactiveSession(view.ID), summary, nil
}

func (n *Node) ConnectInteractiveInviteV6Lab(ctx context.Context, raw string, confirmedResponder peer.ID) (invite.InteractiveSession, LabPredictionSummary, error) {
	if n == nil || ctx == nil {
		return invite.InteractiveSession{}, LabPredictionSummary{}, errors.New("laboratory v6 connection requires a running node and bounded context")
	}
	answer, err := invite.ParseInteractiveAcceptV6LabURI(raw)
	if err != nil {
		return invite.InteractiveSession{}, LabPredictionSummary{}, err
	}
	if confirmedResponder == "" || confirmedResponder.String() != answer.Responder {
		return invite.InteractiveSession{}, LabPredictionSummary{}, errors.New("the full laboratory v6 responder Peer ID must be explicitly confirmed")
	}
	n.interactiveMu.Lock()
	entry := n.interactiveSessions[answer.SessionID]
	if entry == nil || entry.v5 == nil || entry.v4 == nil || entry.v4.invite == nil || entry.v5.inviteV6Digest == "" {
		n.interactiveMu.Unlock()
		return invite.InteractiveSession{}, LabPredictionSummary{}, errors.New("no active laboratory v6 Invite matches this Accept")
	}
	expectedDigest := entry.v5.inviteV6Digest
	coreDigest := entry.v5.inviteDigest
	n.interactiveMu.Unlock()
	// Recreate the canonical v5 wrapper only to verify its exact digest. The
	// signed inner Accept is separately checked by connectInteractiveInviteV5.
	if expectedDigest != answer.InviteDigest {
		return invite.InteractiveSession{}, LabPredictionSummary{}, errors.New("laboratory v6 Accept references another exact Invite")
	}
	if err := invite.VerifyInteractiveAcceptV6LabBound(answer, expectedDigest, coreDigest, n.host.ID().String()); err != nil {
		return invite.InteractiveSession{}, LabPredictionSummary{}, err
	}
	view, err := n.connectInteractiveInviteV5(ctx, answer.CoreAcceptURI, confirmedResponder, false)
	if err != nil {
		return view, LabPredictionSummary{}, err
	}
	if view.State == "session authenticated" {
		return view, LabPredictionSummary{Model: "none", Status: "already-authenticated", Confidence: "unknown"}, nil
	}
	if err := n.bindInteractiveV6LabInvite(answer.SessionID, expectedDigest); err != nil {
		return view, LabPredictionSummary{}, err
	}
	if err := n.installInteractiveV6LabPrediction(answer.SessionID, coreDigest, invite.InteractiveV5Digest(answer.CoreAcceptURI), answer.Responder, answer.Prediction); err != nil {
		n.expireInteractiveV5ICE(answer.SessionID, "laboratory v6 prediction rejected")
		return view, LabPredictionSummary{}, err
	}
	if err := n.startInteractiveV4Checks(answer.SessionID); err != nil {
		return view, LabPredictionSummary{}, err
	}
	n.setInteractiveV6LabVersion(answer.SessionID)
	return n.interactiveSession(answer.SessionID), LabPredictionSummary{Model: modelOfPrediction(answer.Prediction), Status: predictionStatus(answer.Prediction), Provenance: "predicted-unverified", CandidateCount: boolCount(answer.Prediction != nil), Confidence: "low"}, nil
}

func (n *Node) interactiveV5AcceptURI(sessionID string) string {
	n.interactiveMu.Lock()
	defer n.interactiveMu.Unlock()
	if entry := n.interactiveSessions[sessionID]; entry != nil && entry.v5 != nil {
		return entry.v5.acceptURI
	}
	return ""
}

func (n *Node) bindInteractiveV6LabInvite(sessionID, digest string) error {
	n.interactiveMu.Lock()
	defer n.interactiveMu.Unlock()
	entry := n.interactiveSessions[sessionID]
	if entry == nil || entry.v5 == nil || digest == "" {
		return errors.New("laboratory v6 session is unavailable")
	}
	if entry.v5.inviteV6Digest != "" && entry.v5.inviteV6Digest != digest {
		return errors.New("laboratory v6 session is bound to a different Invite")
	}
	entry.v5.inviteV6Digest = digest
	return nil
}

func (n *Node) installInteractiveV6LabPrediction(sessionID, inviteDigest, acceptDigest, target string, prediction *invite.PredictedCandidateV6Lab) error {
	if prediction == nil {
		return nil
	}
	candidate, err := ice.UnmarshalCandidate(prediction.Candidate)
	if err != nil || candidate == nil {
		return errors.New("laboratory predicted candidate is malformed")
	}
	id, err := peer.Decode(target)
	if err != nil || id == n.host.ID() {
		return errors.New("laboratory prediction target identity is invalid")
	}
	if err := validateInteractiveV5Candidate(candidate, id, n.coordinationCandidatePolicy()); err != nil {
		return fmt.Errorf("laboratory prediction rejected by existing endpoint policy: %w", err)
	}
	n.interactiveMu.Lock()
	entry := n.interactiveSessions[sessionID]
	if entry == nil || entry.v5 == nil || entry.v5.inviteDigest != inviteDigest || entry.v5.acceptDigest != acceptDigest || entry.v5.target != id || !entry.v5.localICE.Available || !entry.v5.remoteICE.Available {
		n.interactiveMu.Unlock()
		return errors.New("laboratory prediction is not bound to active v5 session state")
	}
	if len(entry.v5.remoteICE.Candidates) >= invite.InteractiveSessionV5MaxICECandidates {
		n.interactiveMu.Unlock()
		return errors.New("laboratory predicted candidate would exceed the existing ICE candidate limit")
	}
	for _, existing := range entry.v5.remoteICE.Candidates {
		if existing == prediction.Candidate {
			n.interactiveMu.Unlock()
			return errors.New("laboratory prediction duplicates an existing ICE candidate")
		}
	}
	entry.v5.remoteICE.Candidates = append(entry.v5.remoteICE.Candidates, prediction.Candidate)
	if prediction.TTLMillis < entry.v5.remoteICE.TTLMillis {
		entry.v5.remoteICE.TTLMillis = prediction.TTLMillis
	}
	entry.view.ICECandidateCount = len(entry.v5.remoteICE.Candidates)
	entry.view.UpdatedAt = n.wallNow()
	n.interactiveMu.Unlock()
	return nil
}

func (n *Node) setInteractiveV6LabVersion(sessionID string) {
	n.interactiveMu.Lock()
	if entry := n.interactiveSessions[sessionID]; entry != nil {
		entry.view.ProtocolVersion = invite.InteractiveSessionV6LabSchema
		entry.view.UpdatedAt = n.wallNow()
	}
	n.interactiveMu.Unlock()
}

func (n *Node) labPredictCandidate(ctx context.Context, sessionID, model string, seed int64) (*invite.PredictedCandidateV6Lab, LabPredictionSummary, error) {
	summary := LabPredictionSummary{Model: model, Confidence: "low", Provenance: "predicted-unverified"}
	if model == "none" {
		summary.Status, summary.Confidence = "omitted-control", "unknown"
		return nil, summary, nil
	}
	if model != "n_plus_1" && model != "evm" && model != "psm" {
		return nil, summary, errors.New("laboratory predictor model is outside the allowlist")
	}
	if n == nil || n.stun == nil || n.labSTUNProvider == "" || len(n.stunLocalSockets) == 0 {
		return nil, summary, errors.New("laboratory prediction requires the isolated shared-socket STUN observer")
	}
	if ctx == nil {
		ctx = n.ctx
	}
	if ctx == nil {
		return nil, summary, errors.New("laboratory prediction requires a bounded Core context")
	}
	host, configuredPort, err := net.SplitHostPort(n.labSTUNProvider)
	configured, portErr := strconv.Atoi(configuredPort)
	observer, ipErr := netip.ParseAddr(host)
	if err != nil || portErr != nil || ipErr != nil || configured != 3478 || !observer.Is4() || !netip.MustParsePrefix("8.8.8.0/24").Contains(observer) {
		return nil, summary, errors.New("laboratory predictor observer is outside its fixed isolated endpoint")
	}
	n.interactiveMu.Lock()
	entry := n.interactiveSessions[sessionID]
	if entry == nil || entry.v5 == nil || entry.v5.engine == nil || entry.v5.networkGeneration == 0 {
		n.interactiveMu.Unlock()
		return nil, summary, errors.New("laboratory predictor has no active shared-socket ICE session")
	}
	socket := entry.v5.socketIndex
	generation := entry.v5.networkGeneration
	socketGeneration := entry.v5.socketGeneration
	localCandidates := append([]string(nil), entry.v5.localICE.Candidates...)
	n.interactiveMu.Unlock()
	if generation != n.currentNetworkGeneration(n.wallNow()) || generation != n.stun.NetworkGeneration() {
		return nil, summary, errors.New("laboratory predictor network generation changed")
	}
	socketID := n.stunSocketID(socket)
	if socketID == "" || n.currentSocketGenerations()[socketID] != socketGeneration {
		return nil, summary, errors.New("laboratory predictor shared-socket generation is stale")
	}
	localAddr, err := n.stun.LocalAddr(socket)
	if err != nil || packetConnFamily(localAddr) != 4 {
		return nil, summary, errors.New("laboratory predictor requires the active IPv4 shared socket")
	}
	localUDP, ok := localAddr.(*net.UDPAddr)
	if !ok {
		return nil, summary, errors.New("laboratory shared socket address is unavailable")
	}
	relatedSocket, hostCount, srflxCount, portMatchCount, ipv4MatchCount, err := labPredictionRelatedSocket(localCandidates, localUDP.Port)
	summary.SignedHostCandidateCount = hostCount
	summary.SignedSrflxCandidateCount = srflxCount
	summary.SharedSocketPortMatchCount = portMatchCount
	summary.IPv4SharedSocketMatchCount = ipv4MatchCount
	if err != nil {
		return nil, summary, err
	}
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	ports := make([]int, 0, labPredictiveProbeCount)
	observedIP := netip.Addr{}
	for i := 0; i < labPredictiveProbeCount; i++ {
		if i > 0 {
			timer := time.NewTimer(labPredictiveInterval)
			select {
			case <-ctx.Done():
				timer.Stop()
				return nil, summary, ctx.Err()
			case <-timer.C:
			}
		}
		probePort := labPredictiveFirstPort + i
		target := &net.UDPAddr{IP: net.IP(observer.AsSlice()), Port: probePort}
		mapped, _, err := n.stun.Probe(ctx, socket, target)
		if err != nil {
			return nil, summary, fmt.Errorf("laboratory mapping observation %d failed: %w", i+1, err)
		}
		mappedIP, ok := netip.AddrFromSlice(mapped.IP)
		if !ok || !mappedIP.Is4() || !netip.MustParsePrefix("8.8.8.0/24").Contains(mappedIP) {
			return nil, summary, errors.New("laboratory observer returned a mapping outside the IX")
		}
		if observedIP.IsValid() && observedIP != mappedIP {
			return nil, summary, errors.New("laboratory predictor observed an external address change")
		}
		observedIP = mappedIP
		ports = append(ports, mapped.Port)
	}
	if generation != n.currentNetworkGeneration(n.wallNow()) || generation != n.stun.NetworkGeneration() ||
		n.currentSocketGenerations()[socketID] != socketGeneration {
		return nil, summary, errors.New("laboratory predictor generation changed during sampling")
	}
	if len(ports) != labPredictiveProbeCount {
		return nil, summary, errors.New("laboratory predictor sample set is incomplete")
	}
	deltas := make([]int, 0, len(ports)-1)
	for i := 1; i < len(ports); i++ {
		delta := ports[i] - ports[i-1]
		if delta < 1 {
			return nil, summary, errors.New("laboratory allocator samples wrapped or did not advance; prediction remains UNKNOWN")
		}
		deltas = append(deltas, delta)
	}
	interval := labPredictiveInterval.Seconds()
	totalElapsed := float64(len(deltas)) * interval
	var hidden float64
	for _, delta := range deltas {
		hidden += float64(delta - 1)
	}
	lambda := hidden / totalElapsed
	offset := 0
	switch model {
	case "n_plus_1":
		offset = 1
	case "evm":
		offset = int(math.Floor(1 + lambda*(interval+labPredictiveDelay.Seconds()) + 0.5))
	case "psm":
		offset, err = labPSMOffset(lambda, interval, labPredictiveDelay.Seconds(), seed)
		if err != nil {
			return nil, summary, err
		}
	}
	if offset < 0 || offset > labPredictiveMaxOffset || ports[len(ports)-1]+offset > 65535 {
		return nil, summary, errors.New("laboratory prediction exceeded the single-candidate offset bound")
	}
	foundation := "p" + sessionID[:min(8, len(sessionID))]
	candidateText := fmt.Sprintf("candidate:%s 1 UDP 1694498815 %s %d typ srflx raddr %s rport %d", foundation, observedIP, ports[len(ports)-1]+offset, relatedSocket.Address, relatedSocket.Port)
	candidate, err := ice.UnmarshalCandidate(candidateText)
	if err != nil || candidate == nil || candidate.Type() != ice.CandidateTypeServerReflexive {
		return nil, summary, errors.New("laboratory predictor generated an invalid ICE candidate")
	}
	basis := invite.PredictionBasisDigestV6Lab(ports)
	prediction := &invite.PredictedCandidateV6Lab{Provenance: "predicted-unverified", Model: model, Candidate: candidateText,
		BasisSHA256: basis, OwnerNetworkGeneration: generation, OwnerSocketGeneration: socketGeneration,
		TTLMillis: uint32(invite.InteractiveV6LabMaxTTL / time.Millisecond)}
	summary.Status, summary.SampleCount, summary.CandidateCount = "generated-low-confidence", len(ports), 1
	summary.CandidatePort, summary.Offset = ports[len(ports)-1]+offset, offset
	return prediction, summary, nil
}

func labPSMOffset(lambda, intervalSeconds, exchangeDelaySeconds float64, seed int64) (int, error) {
	if math.IsNaN(lambda) || math.IsInf(lambda, 0) || lambda < 0 ||
		math.IsNaN(intervalSeconds) || math.IsInf(intervalSeconds, 0) || intervalSeconds <= 0 ||
		math.IsNaN(exchangeDelaySeconds) || math.IsInf(exchangeDelaySeconds, 0) || exchangeDelaySeconds < 0 ||
		lambda*intervalSeconds > 250 {
		return 0, errors.New("laboratory PSM parameters are outside bounds")
	}
	rng := rand.New(rand.NewSource(seed))
	// Huang et al. Eq. 4 uses s=1: one baseline port step, two Poisson
	// interval samples, then the bounded exchange-delay adjustment.
	offset := 1
	for i := 0; i < 2; i++ {
		draw, err := labPoissonCount(lambda*intervalSeconds, rng)
		if err != nil {
			return 0, err
		}
		offset += draw
	}
	offset += int(math.Floor(lambda*exchangeDelaySeconds + 0.5))
	if offset < 1 || offset > labPredictiveMaxOffset {
		return 0, errors.New("laboratory PSM result exceeds the single-candidate bound")
	}
	return offset, nil
}

func labPredictionRelatedSocket(encodedCandidates []string, sharedSocketPort int) (*ice.CandidateRelatedAddress, int, int, int, int, error) {
	if sharedSocketPort < 1 || sharedSocketPort > 65535 {
		return nil, 0, 0, 0, 0, errors.New("laboratory shared socket port is invalid")
	}
	hostCount, srflxCount, portMatchCount, ipv4MatchCount := 0, 0, 0, 0
	for _, encoded := range encodedCandidates {
		candidate, err := ice.UnmarshalCandidate(encoded)
		if err != nil || candidate == nil || !candidate.NetworkType().IsUDP() || candidate.Component() != 1 {
			continue
		}
		var related *ice.CandidateRelatedAddress
		switch candidate.Type() {
		case ice.CandidateTypeHost:
			hostCount++
			if candidate.Port() != sharedSocketPort {
				continue
			}
			related = &ice.CandidateRelatedAddress{Address: candidate.Address(), Port: candidate.Port()}
		case ice.CandidateTypeServerReflexive:
			srflxCount++
			related = candidate.RelatedAddress()
			if related == nil || related.Port != sharedSocketPort {
				continue
			}
		default:
			continue
		}
		portMatchCount++
		address, err := netip.ParseAddr(related.Address)
		if err == nil && address.Is4() {
			ipv4MatchCount++
			if !address.IsUnspecified() && !address.IsLoopback() {
				return related, hostCount, srflxCount, portMatchCount, ipv4MatchCount, nil
			}
		}
	}
	return nil, hostCount, srflxCount, portMatchCount, ipv4MatchCount,
		errors.New("laboratory prediction has no signed IPv4 ICE candidate related to the shared socket")
}

func labPoissonCount(mean float64, rng *rand.Rand) (int, error) {
	if math.IsNaN(mean) || math.IsInf(mean, 0) || mean < 0 || mean > 250 || rng == nil {
		return 0, errors.New("laboratory PSM rate is outside bounds")
	}
	if mean == 0 {
		return 0, nil
	}
	threshold := math.Exp(-mean)
	product, count := 1.0, 0
	for product > threshold {
		product *= rng.Float64()
		count++
		if count > 252 {
			return 0, errors.New("laboratory PSM sample exceeded its work bound")
		}
	}
	return count - 1, nil
}

func modelOfPrediction(prediction *invite.PredictedCandidateV6Lab) string {
	if prediction == nil {
		return "none"
	}
	return prediction.Model
}
func predictionStatus(prediction *invite.PredictedCandidateV6Lab) string {
	if prediction == nil {
		return "omitted-control"
	}
	return "signed-predicted-unverified"
}
func boolCount(value bool) int {
	if value {
		return 1
	}
	return 0
}
