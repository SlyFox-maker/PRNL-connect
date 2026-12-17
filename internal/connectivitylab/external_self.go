package connectivitylab

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/multiformats/go-multiaddr"
	ice "github.com/pion/ice/v4"
	"github.com/pornaul/pornaul/internal/invite"
	"github.com/pornaul/pornaul/internal/natinspector"
	"github.com/pornaul/pornaul/internal/netpolicy"
	"github.com/pornaul/pornaul/internal/node"
)

type publicEndpoint struct {
	address   netip.Addr
	port      uint16
	transport string
	source    string
	issuedAt  time.Time
	expiresAt time.Time
}

type signedEndpointEvidence struct {
	endpoints               []publicEndpoint
	socketGenerations       []uint64
	candidateCount          int
	publicCandidateCount    int
	externalCandidateCount  int
	iceCandidateCount       int
	predictedCandidateCount int
	webRTCCandidateCount    int
	generation              uint64
	profileRemaining        time.Duration
	ipv4CandidateCount      int
	ipv6CandidateCount      int
}

type externalOrientationEvidence struct {
	mode                      string
	orientation               string
	status                    Status
	summary                   string
	details                   []string
	stunRequests              uint64
	stunProviderProbes        uint64
	stunICEGatherReservations uint64
	freshExternalObservations int
	stunICECompared           int
	stunICEMatched            int
	cleanupOK                 bool
}

type externalSelfEvidence struct {
	attempted                 bool
	policy                    string
	orientations              []externalOrientationEvidence
	stunICECompared           int
	stunICEMatched            int
	freshExternalObservations int
}

func runExternalSelfTest(parent context.Context, current node.Snapshot, emit ProgressFunc) externalSelfEvidence {
	stage := beginStage("external-self-test", "External endpoint self-tests · public baseline + STUN-derived-only", time.Now())
	stage.ProgressKnown, stage.ProgressTotal = true, 64
	policy := current.ExternalSTUN.Policy
	if policy.Mode == "" {
		policy.Mode = "disabled"
	}
	evidence := externalSelfEvidence{policy: policy.Mode}
	if policy.Mode == "disabled" {
		stage.Status, stage.Summary = NotRun, "External STUN is disabled by the running profile; this stage made no external requests."
		stage.Details = []string{"No External STUN provider was contacted and no temporary Core was started for this stage.",
			"Existing NAT Inspector and local transport stages remain independent of this opt-in check."}
		stage = completeStage(stage, time.Now())
		if emit != nil {
			emit(cloneStage(stage))
		}
		return evidence
	}
	if policy.Mode != "auto" && policy.Mode != "manual" {
		stage.Status, stage.Summary = Unknown, "The running profile reports an unsupported External STUN policy; no temporary Core was started."
		stage = completeStage(stage, time.Now())
		if emit != nil {
			emit(cloneStage(stage))
		}
		return evidence
	}
	evidence.attempted = true
	stage.Status, stage.Summary = Running, "Starting disposable Core pairs for the standard public-endpoint check and the STUN-derived-only check; no profile contacts or saved routes are copied."
	if emit != nil {
		emit(cloneStage(stage))
	}
	progress := 0
	modes := []struct {
		name     string
		stunOnly bool
	}{
		{name: "public-endpoint baseline"},
		{name: "STUN-derived endpoint-only", stunOnly: true},
	}
	orientations := []string{"Invite creator → recipient", "Invite recipient → creator"}
	for _, mode := range modes {
		for index, orientation := range orientations {
			if parent.Err() != nil {
				break
			}
			base := progress
			lastDone := 0
			result := runExternalSelfOrientation(parent, current, policy, orientation, mode.stunOnly, func(done int, summary string) {
				lastDone = max(lastDone, min(done, 15))
				stage.Status = Running
				stage.ProgressDone = min(base+lastDone, stage.ProgressTotal)
				stage.Summary = fmt.Sprintf("%s · orientation %d/2 · %s", mode.name, index+1, summary)
				stage.ElapsedMillis = time.Since(stage.startedAt).Milliseconds()
				if emit != nil {
					emit(cloneStage(stage))
				}
			})
			result.mode, result.orientation = mode.name, orientation
			evidence.orientations = append(evidence.orientations, result)
			progress = min(base+lastDone+1, stage.ProgressTotal) // completed cleanup is the final operation
			stage.ProgressDone = progress
			stage.Summary = fmt.Sprintf("%s · orientation %d/2 finished; temporary identities, listeners, and registry files are released.", mode.name, index+1)
			if emit != nil {
				emit(cloneStage(stage))
			}
			evidence.freshExternalObservations += result.freshExternalObservations
			evidence.stunICECompared += result.stunICECompared
			evidence.stunICEMatched += result.stunICEMatched
		}
	}
	stage.Status = Unknown
	if parent.Err() != nil {
		stage.Summary = "External Self-Test stopped safely on cancellation; completed local evidence is retained. Same-device success would still not prove WAN reachability."
	} else {
		stage.Summary = "Public-endpoint and STUN-derived-only candidates were tested between disposable identities on this device; an independent peer is required to prove WAN reachability."
	}
	expectedRuns := []struct{ mode, orientation string }{
		{"public-endpoint baseline", "Invite creator → recipient"},
		{"public-endpoint baseline", "Invite recipient → creator"},
		{"STUN-derived endpoint-only", "Invite creator → recipient"},
		{"STUN-derived endpoint-only", "Invite recipient → creator"},
	}
	for _, expected := range expectedRuns {
		found := false
		for _, orientation := range evidence.orientations {
			if orientation.mode != expected.mode || orientation.orientation != expected.orientation {
				continue
			}
			found = true
			if orientation.status == Fail {
				stage.Status = Fail
			}
			stage.Details = append(stage.Details, fmt.Sprintf("%s · %s: %s — %s.", orientation.mode, orientation.orientation, orientation.status, safeText(orientation.summary)))
			stage.Details = append(stage.Details, orientation.details...)
			break
		}
		if !found {
			stage.Details = append(stage.Details, fmt.Sprintf("%s · %s: NOT RUN — Full Test was canceled before this independent temporary-Core run started.", expected.mode, expected.orientation))
		}
	}
	stage.Details = append(stage.Details,
		"Only signed, fresh endpoints accepted by the public-address candidate policy are eligible for external-path attribution. This classification does not prove global routing or reachability. The normal Invite v7 planner decides its candidate and transport order; each peer's network/socket generations are validated against that peer's own signed snapshot.",
		"An authenticated connection between two processes on this host may use NAT hairpinning or another same-host path. It is not a WAN or general peer-to-peer reachability result.",
		"Evidence scope: listener-endpoint and STUN-mapped-endpoint self-connections are attributed separately from signed provenance; hairpin is a separate active-profile packet-return observation; independent WAN reachability is NOT RUN without a peer on another network.",
		"A STUN-to-ICE comparison count of 0/0 means no eligible same-generation comparison pair was recorded, not that the mapping differed. External observations and ICE credentials have separate freshness and eligibility checks.",
		fmt.Sprintf("External STUN policy=%s; temporary-Core activity=%d operations (%d provider probe attempts + %d ICE gathering reservations; not UDP datagrams); fresh external observations=%d; STUN-to-ICE mapping comparisons=%d/%d matched.", policy.Mode,
			totalExternalSTUNRequests(evidence.orientations), totalExternalSTUNProviderProbes(evidence.orientations), totalExternalSTUNICEReservations(evidence.orientations), evidence.freshExternalObservations, evidence.stunICEMatched, evidence.stunICECompared))
	stage = completeStage(stage, time.Now())
	if emit != nil {
		emit(cloneStage(stage))
	}
	return evidence
}

func runExternalSelfOrientation(parent context.Context, current node.Snapshot, policy node.ExternalSTUNPolicy,
	orientation string, stunOnly bool, update func(int, string)) (result externalOrientationEvidence) {
	ctx := parent
	var testNodes []*node.Node
	recording := make(map[*node.Node]bool, 2)
	tempDir, err := os.MkdirTemp("", "pornaul-connectivity-lab-external-")
	if err != nil {
		result.status, result.summary = Unknown, "temporary test setup failed"
		result.details = []string{"Setup category: temporary-directory-setup-failed."}
		return result
	}
	defer func() {
		var cleanupErr error
		for i := len(testNodes) - 1; i >= 0; i-- {
			if recording[testNodes[i]] {
				status := testNodes[i].StopNATDiagnosticRecording()
				result.details = append(result.details, temporaryICEGatherDiagnostics(testNodes[i].NATDiagnosticEvents())...)
				result.details = append(result.details, fmt.Sprintf("Temporary-Core recorder coverage: events=%d dropped=%d.", status.EventCount, status.DroppedEvents))
			}
			snapshot := testNodes[i].Snapshot()
			result.stunRequests += snapshot.ExternalSTUN.Requests
			result.stunProviderProbes += snapshot.ExternalSTUN.ProviderProbeAttempts
			result.stunICEGatherReservations += snapshot.ExternalSTUN.ICEGatherReservations
			cleanupErr = errors.Join(cleanupErr, testNodes[i].Close())
		}
		if result.stunRequests > 0 {
			result.details = append(result.details, fmt.Sprintf("This orientation's temporary-Core External STUN activity was %d operations (%d provider probe attempts + %d ICE gathering reservations); these are bounded operation counts, not UDP datagram counts.", result.stunRequests, result.stunProviderProbes, result.stunICEGatherReservations))
		}
		cleanupErr = errors.Join(cleanupErr, os.RemoveAll(tempDir))
		result.cleanupOK = cleanupErr == nil
		if cleanupErr != nil {
			result.status = Fail
			result.summary = "temporary resources did not clean up"
			result.details = append(result.details, "Cleanup category: cleanup-failed.")
		}
	}()
	if parent.Err() != nil {
		result.status, result.summary = Unknown, "canceled before temporary Core startup"
		return result
	}
	keyA, idA, err := newEphemeralKey()
	if err != nil {
		result.status, result.summary = Unknown, "temporary identity setup failed"
		result.details = []string{"Setup category: temporary-identity-generation-failed."}
		return result
	}
	keyB, idB, err := newEphemeralKey()
	if err != nil {
		result.status, result.summary = Unknown, "temporary identity setup failed"
		result.details = []string{"Setup category: temporary-identity-generation-failed."}
		return result
	}
	listen := []string{"/ip4/0.0.0.0/tcp/0", "/ip4/0.0.0.0/udp/0/quic-v1"}
	if hasIPv6Listener(current.ListeningAddresses) {
		listen = append(listen, "/ip6/::/tcp/0", "/ip6/::/udp/0/quic-v1")
	}
	portMapping := "disabled"
	if current.PortMapping.Mode == "enabled" {
		portMapping = "enabled"
	}
	stunMode := current.STUN.Mode
	if stunMode != "auto" && stunMode != "enabled" && stunMode != "disabled" {
		stunMode = "disabled"
	}
	policy.CustomServers = append([]string(nil), policy.CustomServers...)
	options := node.Options{ListenAddresses: listen, PortMappingMode: portMapping, RelayMode: "disabled",
		STUNMode: stunMode, ExternalSTUN: policy, Version: "connectivity-lab-external", ExternalSelfSTUNOnly: stunOnly}
	options.RegistryPath = filepath.Join(tempDir, "creator-registry.json")
	a, err := node.StartWithOptions(ctx, keyA, options)
	if err != nil {
		result.status, result.summary = Unknown, "temporary creator Core could not start"
		result.details = []string{"Setup category: test-core-start-failed: " + errorCode(err) + "."}
		return result
	}
	testNodes = append(testNodes, a)
	options.RegistryPath = filepath.Join(tempDir, "recipient-registry.json")
	b, err := node.StartWithOptions(ctx, keyB, options)
	if err != nil {
		result.status, result.summary = Unknown, "temporary recipient Core could not start"
		result.details = []string{"Setup category: test-core-start-failed: " + errorCode(err) + "."}
		return result
	}
	testNodes = append(testNodes, b)
	for _, core := range testNodes {
		if err := core.StartNATDiagnosticRecording(); err != nil {
			result.details = append(result.details, "Temporary-Core ICE gathering recorder unavailable; candidate-count attribution will be incomplete.")
			continue
		}
		recording[core] = true
	}
	if update != nil {
		update(1, "temporary Core pair is starting with fresh identities and random TCP/QUIC ports")
	}
	if err := waitContext(ctx, localSetupWait, func() bool {
		return a.Snapshot().Network.Generation > 0 && b.Snapshot().Network.Generation > 0
	}); err != nil {
		result.status, result.summary = Unknown, "temporary network generations did not become ready"
		result.details = []string{"Setup category: network-monitor-not-ready."}
		return result
	}
	if update != nil {
		update(2, "both temporary Cores are ready; applying the existing External STUN consent policy")
	}
	if policy.Mode == "manual" {
		if err := a.RequestExternalSTUN(ctx); err != nil {
			result.status, result.summary = Unknown, "explicit External STUN request failed on the temporary creator"
			result.details = []string{"External STUN category: " + errorCode(err) + "."}
			return result
		}
		if err := b.RequestExternalSTUN(ctx); err != nil {
			result.status, result.summary = Unknown, "explicit External STUN request failed on the temporary recipient"
			result.details = []string{"External STUN category: " + errorCode(err) + "."}
			return result
		}
	}
	if update != nil {
		update(3, "External STUN, if eligible, completed under the profile's existing bounded provider policy")
	}
	creator, recipient := a, b
	creatorID, recipientID := idA, idB
	if orientation == "Invite recipient → creator" {
		creator, recipient = b, a
		creatorID, recipientID = idB, idA
	}
	inviteURI, creatorSession, err := creator.CreateInteractiveInviteV7(ctx)
	if err != nil {
		result.status, result.summary = Unknown, "standard Invite v7 could not create a fresh candidate snapshot"
		result.details = []string{"Invite category: " + errorCode(err) + ".", "No manual endpoint or alternate transport was supplied."}
		return result
	}
	if update != nil {
		update(4, "standard Invite v7 was created; verifying its signed snapshot")
	}
	signedInvite, err := invite.ParseInteractiveInviteV7URI(inviteURI)
	if err != nil || signedInvite.Core.Initiator != creatorID.String() || signedInvite.Core.State.PeerID != creatorID.String() {
		result.status, result.summary = Fail, "the signed Invite identity or v7 snapshot could not be verified"
		result.details = []string{"Invite signature/transcript category: signed-v7-invite-validation-failed."}
		return result
	}
	if stunOnly {
		if err := validateSTUNOnlySignedEnvelope(signedInvite.Core.State.Candidates, signedInvite.ICE,
			signedInvite.Predictions, signedInvite.Profile, signedInvite.Core.Coordinators); err != nil {
			result.status, result.summary = Fail, "the signed Invite included a candidate outside the STUN-only diagnostic scope"
			result.details = []string{"Candidate-source invariant: " + safeText(err.Error()) + "."}
			return result
		}
	}
	result.freshExternalObservations += freshExternalObservationCount(creator.Snapshot().ExternalSTUN.Observations, time.Now())
	creatorEvidence, err := signedInviteEvidence(creatorID, signedInvite.Core.SessionID, signedInvite.Core.State,
		signedInvite.ICE, signedInvite.Predictions, signedInvite.Profile, time.Now())
	if err != nil {
		result.status, result.summary = Unknown, "the creator's signed public endpoint snapshot is not currently eligible"
		result.details = []string{"Candidate eligibility category: " + safeText(err.Error()) + "."}
		return result
	}
	if update != nil {
		update(5, "creator's signed v7 candidates, ICE, predictions, freshness, and generations are valid")
	}
	acceptURI, responderSession, err := recipient.ProcessInteractiveInviteV7(ctx, inviteURI, creatorID)
	if err != nil {
		result.status, result.summary = Unknown, "the temporary recipient could not produce a consent-bound signed Accept"
		result.details = []string{"Accept category: " + errorCode(err) + "."}
		return result
	}
	signedAccept, err := invite.ParseInteractiveAcceptV7URI(acceptURI, inviteURI)
	if err != nil || signedAccept.Core.Responder != recipientID.String() || signedAccept.Core.SessionID != signedInvite.Core.SessionID {
		result.status, result.summary = Fail, "the signed Accept identity or Invite binding could not be verified"
		result.details = []string{"Accept signature/transcript category: signed-v7-accept-validation-failed."}
		return result
	}
	if stunOnly {
		if err := validateSTUNOnlySignedEnvelope(signedAccept.Core.State.Candidates, signedAccept.ICE,
			signedAccept.Predictions, signedAccept.Profile, nil); err != nil {
			result.status, result.summary = Fail, "the signed Accept included a candidate outside the STUN-only diagnostic scope"
			result.details = []string{"Candidate-source invariant: " + safeText(err.Error()) + "."}
			return result
		}
	}
	result.freshExternalObservations += freshExternalObservationCount(recipient.Snapshot().ExternalSTUN.Observations, time.Now())
	recipientEvidence, err := signedInviteEvidence(recipientID, signedAccept.Core.SessionID, signedAccept.Core.State,
		signedAccept.ICE, signedAccept.Predictions, signedAccept.Profile, time.Now())
	if err != nil {
		result.status, result.summary = Unknown, "the recipient's signed public endpoint snapshot is not currently eligible"
		result.details = []string{"Candidate eligibility category: " + safeText(err.Error()) + "."}
		return result
	}
	if update != nil {
		update(6, "recipient's signed Accept and candidate snapshot are verified")
	}
	if update != nil {
		update(7, "starting the ordinary Invite v7 planner")
	}
	if _, _, err := creator.ProcessInteractiveInviteV7(ctx, acceptURI, recipientID); err != nil {
		result.status, result.summary = Unknown, "the ordinary initiator planner did not start"
		result.details = []string{"Planner category: " + errorCode(err) + "."}
		return result
	}
	waitErr := waitExternalSession(ctx, invite.InteractiveV7ConnectWindow, func() bool {
		left, right := sessionByID(creator.Snapshot().InteractiveSessions, creatorSession.ID), sessionByID(recipient.Snapshot().InteractiveSessions, responderSession.ID)
		return left.State == "session authenticated" && left.ProofState == "response verified locally" &&
			right.ProofState == "response sent · peer receipt unknown" && connectedPeer(creator.Snapshot(), recipientID) && connectedPeer(recipient.Snapshot(), creatorID)
	}, func(elapsed time.Duration) {
		if update != nil {
			update(7, fmt.Sprintf("standard 120-second connectivity window · waiting for authenticated Direct and Invite proof · %s elapsed", elapsed.Round(time.Second)))
		}
	})
	if waitErr != nil {
		result.status, result.summary = Unknown, "no two-sided authenticated path and local proof completion were confirmed within the standard active window"
		result.details = []string{"Attempt category: " + errorCode(waitErr) + ". A timeout is not a NAT, firewall, or carrier classification."}
		appendExternalSessionDetails(&result.details, creator.Snapshot(), recipient.Snapshot(), creatorSession.ID, responderSession.ID)
		return result
	}
	creatorSnapshot, recipientSnapshot := creator.Snapshot(), recipient.Snapshot()
	leftSession := sessionByID(creatorSnapshot.InteractiveSessions, creatorSession.ID)
	rightSession := sessionByID(recipientSnapshot.InteractiveSessions, responderSession.ID)
	creatorPath, creatorDirection, creatorSource, creatorOpened, creatorFreshness := matchedSignedDirectPath(creatorSnapshot, recipientID, recipientEvidence.endpoints)
	recipientPath, recipientDirection, recipientSource, recipientOpened, recipientFreshness := matchedSignedDirectPath(recipientSnapshot, creatorID, creatorEvidence.endpoints)
	if creatorSnapshot.Network.Generation != signedInvite.Core.State.NetworkGeneration || recipientSnapshot.Network.Generation != signedAccept.Core.State.NetworkGeneration {
		result.status, result.summary = Unknown, "network generation changed after the signed candidate snapshots"
		result.details = []string{"Freshness category: candidate-network-generation-changed-before-path-attribution."}
		return result
	}
	if creatorPath == "" || recipientPath == "" || creatorPath != recipientPath ||
		peerConnectionType(creatorSnapshot, recipientID) != "Direct" || peerConnectionType(recipientSnapshot, creatorID) != "Direct" {
		result.status, result.summary = Unknown, "authenticated connectivity did not match a two-sided Direct path to a fresh signed public endpoint"
		result.details = []string{
			"Path attribution category: no exact public signed candidate matched both active remote endpoints; no local/private path is counted as External Self success.",
			fmt.Sprintf("Actual authenticated path snapshot: creator=%s; recipient=%s.", actualPeerConnectionSummary(creatorSnapshot, recipientID), actualPeerConnectionSummary(recipientSnapshot, creatorID)),
			fmt.Sprintf("Session proof state: creator=%s; recipient=%s.", safeText(leftSession.ProofState), safeText(rightSession.ProofState)),
		}
		if peerConnectionType(creatorSnapshot, recipientID) == "Direct" && peerConnectionType(recipientSnapshot, creatorID) == "Direct" {
			if appErr := validateApplicationPairProgress(ctx, []*node.Node{creator, recipient}, []peer.ID{recipientID, creatorID}, "Direct", nil); appErr != nil {
				result.status, result.summary = Fail, "authenticated Direct existed but its Control/Ping/Chat checks failed"
				result.details = append(result.details, "Application check category: "+errorCode(appErr)+".")
			} else {
				result.details = append(result.details, "Control, bidirectional Ping, and Chat passed over the authenticated Direct path; endpoint provenance remains unattributed.")
			}
		} else {
			result.details = append(result.details, "Control/Ping/Chat were NOT RUN because a two-sided Direct path was not present for this self-test result.")
		}
		appendExternalSessionDetails(&result.details, creatorSnapshot, recipientSnapshot, creatorSession.ID, responderSession.ID)
		return result
	}
	if stunOnly && (!stunDerivedPathSource(creatorSource) || !stunDerivedPathSource(recipientSource)) {
		result.status, result.summary = Unknown, "a Direct path was established but its signed endpoint provenance was not attributable to a STUN-derived candidate"
		result.details = []string{"Path attribution category: endpoint provenance is ambiguous or unavailable; this is not counted as STUN-derived self-connection evidence."}
		return result
	}
	if update != nil {
		update(8, "both active Direct paths match fresh signed public endpoints; checking application protocols")
	}
	if err := validateApplicationPairProgress(ctx, []*node.Node{creator, recipient}, []peer.ID{recipientID, creatorID}, "Direct", func(done int, summary string) {
		if update != nil {
			update(8+done, summary)
		}
	}); err != nil {
		result.status, result.summary = Fail, "authenticated Direct was established but an application check failed"
		result.details = []string{"Application category: " + errorCode(err) + "."}
		return result
	}
	if update != nil {
		update(15, "Control, bidirectional Ping, and Chat passed; releasing this orientation's temporary Cores")
	}
	creatorSTUN := externalSTUNEvidence(creatorSnapshot, signedInvite.ICE, signedInvite.Profile,
		signedInvite.Core.State.NetworkGeneration, creatorOpened)
	recipientSTUN := externalSTUNEvidence(recipientSnapshot, signedAccept.ICE, signedAccept.Profile,
		signedAccept.Core.State.NetworkGeneration, recipientOpened)
	result.stunICECompared = creatorSTUN.compared + recipientSTUN.compared
	result.stunICEMatched = creatorSTUN.matched + recipientSTUN.matched
	proofComplete := leftSession.State == "session authenticated" && leftSession.ProofState == "response verified locally" &&
		rightSession.ProofState == "response sent · peer receipt unknown"
	result.status = externalSelfDisposition(proofComplete, proofComplete, true, creatorPath != "" && recipientPath != "", false)
	result.summary = "same-device authenticated Direct matched signed public candidate endpoints; external NAT traversal remains unproven"
	result.details = []string{
		fmt.Sprintf("Invite role=initiator on this orientation's creator; observed connection direction: creator=%s, recipient=%s.", nonempty(creatorDirection), nonempty(recipientDirection)),
		fmt.Sprintf("Actual path=Direct %s on both sides; signed candidate provenance: creator's remote endpoint=%s, recipient's remote endpoint=%s.", transportLabel(creatorPath), safeText(creatorSource), safeText(recipientSource)),
		fmt.Sprintf("Signed endpoint freshness remaining when each active path opened: creator=%s, recipient=%s. Owner generations: creator network=%d sockets=%v; recipient network=%d sockets=%v. Network generations are independently validated against each owner's own signed snapshot; socket generations are only present for candidate types that carry them.", creatorFreshness.Round(time.Millisecond), recipientFreshness.Round(time.Millisecond), creatorEvidence.generation, creatorEvidence.socketGenerations, recipientEvidence.generation, recipientEvidence.socketGenerations),
		fmt.Sprintf("Signed snapshots: creator public endpoints=%d/%d (external-STUN=%d, ICE=%d, predicted=%d, WebRTC=%d); recipient=%d/%d (external-STUN=%d, ICE=%d, predicted=%d, WebRTC=%d).",
			creatorEvidence.publicCandidateCount, creatorEvidence.candidateCount, creatorEvidence.externalCandidateCount, creatorEvidence.iceCandidateCount, creatorEvidence.predictedCandidateCount, creatorEvidence.webRTCCandidateCount,
			recipientEvidence.publicCandidateCount, recipientEvidence.candidateCount, recipientEvidence.externalCandidateCount, recipientEvidence.iceCandidateCount, recipientEvidence.predictedCandidateCount, recipientEvidence.webRTCCandidateCount),
		fmt.Sprintf("Fresh external observations at signed snapshot time=%d; same-generation STUN/ICE mapped endpoint matches=%d/%d.", result.freshExternalObservations, result.stunICEMatched, result.stunICECompared),
		fmt.Sprintf("Public-address-policy-eligible signed endpoint families (not reachability proof): creator IPv4=%d/IPv6=%d; recipient IPv4=%d/IPv6=%d.",
			creatorEvidence.ipv4CandidateCount, creatorEvidence.ipv6CandidateCount, recipientEvidence.ipv4CandidateCount, recipientEvidence.ipv6CandidateCount),
		fmt.Sprintf("Self-path source category: creator=%s; recipient=%s. Listener-source matches do not prove packets left this host; STUN-source matches do not by themselves prove traversal through an external NAT.",
			selfPathSourceCategory(creatorSource), selfPathSourceCategory(recipientSource)),
		fmt.Sprintf("Session proof: creator=%s; recipient=%s. Control and bidirectional Ping/Chat passed.", safeText(leftSession.ProofState), safeText(rightSession.ProofState)),
		fmt.Sprintf("Planner/ICE: creator attempts=%d, decision=%s, skip=%s, ICE=%s, nominated=%t, checks sent/received=%s, QUIC path matched=%t; recipient attempts=%d, decision=%s, skip=%s, ICE=%s, nominated=%t, checks sent/received=%s, QUIC path matched=%t.",
			leftSession.Attempts, nonempty(leftSession.ICEPlanDecision), nonempty(leftSession.ICEPlanSkipReason), nonempty(leftSession.ICEStatus), leftSession.ICENominated, iceCounterSummary(leftSession), leftSession.ICEQUICPathMatched,
			rightSession.Attempts, nonempty(rightSession.ICEPlanDecision), nonempty(rightSession.ICEPlanSkipReason), nonempty(rightSession.ICEStatus), rightSession.ICENominated, iceCounterSummary(rightSession), rightSession.ICEQUICPathMatched),
		fmt.Sprintf("Dispatched strategy trace: creator=%s; recipient=%s.", strategyTraceSummary(leftSession), strategyTraceSummary(rightSession)),
		fmt.Sprintf("Actual predictor attribution: creator=%s attempts=%d; recipient=%s attempts=%d.", predictorLabel(leftSession.ICESelectedPredictionModel), leftSession.Attempts, predictorLabel(rightSession.ICESelectedPredictionModel), rightSession.Attempts),
		"Both peers were created on one device. A matched public endpoint may reflect NAT hairpinning or another local topology; only an independent remote observer or separate remote peer can establish that packets crossed the external network boundary.",
	}
	if stunOnly {
		result.details = append(result.details, fmt.Sprintf("STUN-only path attribution: creator=%s; recipient=%s. Any ambiguity is between allowed External-STUN and ICE server-reflexive candidates; this remains same-device evidence and does not prove traversal of a NAT.", safeText(creatorSource), safeText(recipientSource)))
		result.details = append(result.details, "Signed source scope was enforced before Invite and Accept signing: only fresh External-STUN QUIC candidates and public ICE server-reflexive candidates; no listener, private/loopback, predictive, WebRTC-direct, coordinator, or Relay candidates. The ordinary Genesis planner and its policy were unchanged.")
	} else {
		result.details = append(result.details, "This is the ordinary public-endpoint baseline; candidate selection and transport order use the unmodified production v7 planner.")
	}
	return result
}

// temporaryICEGatherDiagnostics copies only bounded scalar fields from each
// disposable Core's sanitized recorder. Pseudonyms and unrecognized
// attributes are intentionally dropped from the user-facing test report.
func temporaryICEGatherDiagnostics(events []natinspector.Event) []string {
	var details []string
	for _, event := range events {
		if event.Component != "ice" || event.Type != "candidate-gathering" {
			continue
		}
		attributes := event.Attributes
		get := func(key string) int64 { return diagnosticInteger(attributes[key]) }
		role := "unknown"
		if value, ok := attributes["invite_role"].(string); ok {
			switch value {
			case "invite-creator":
				role = "creator"
			case "invite-recipient":
				role = "recipient"
			}
		}
		reason := "unknown"
		switch event.ReasonCode {
		case "endpoint-mismatch-rejected", "endpoint-mismatch-not-added", "fresh-candidate-added", "endpoint-match",
			"candidate-policy-rejected", "ice-source-filtered", "no-eligible-ice-candidate",
			"network-generation-changed", "ice-gather-deadline", "shared-udp-socket-unavailable", "ice-gather-failed":
			reason = event.ReasonCode
		}
		outcome := "unknown"
		switch event.Outcome {
		case "candidate-available", "candidate-filtered":
			outcome = event.Outcome
		}
		freshness := get("ice_candidate_freshness_remaining_ms")
		freshnessLabel := "unavailable"
		if freshness > 0 {
			freshnessLabel = fmt.Sprintf("%dms", freshness)
		}
		details = append(details, fmt.Sprintf("Temporary-Core ICE gathering · role=%s · outcome=%s · reason=%s · gathered=%d (host=%d, srflx=%d) · signed-endpoint matches=%d mismatches=%d · filters before match=parse:%d transport:%d component:%d type:%d STUN-source:%d address:%d; candidate-policy:%d · pending-snapshot additions=%d · candidate freshness remaining=%s · owner generations network=%d socket=%d · elapsed=%dms.",
			role, outcome, reason, diagnosticCount(get("ice_gathered_candidates")), diagnosticCount(get("ice_host_candidates")),
			diagnosticCount(get("ice_srflx_candidates")), diagnosticCount(get("ice_endpoint_matches")), diagnosticCount(get("ice_endpoint_mismatches")),
			diagnosticCount(get("ice_parse_rejections")), diagnosticCount(get("ice_transport_rejections")), diagnosticCount(get("ice_component_rejections")),
			diagnosticCount(get("ice_type_rejections")), diagnosticCount(get("ice_source_rejections")), diagnosticCount(get("ice_address_rejections")),
			diagnosticCount(get("ice_policy_rejections")), diagnosticCount(get("ice_snapshot_candidate_additions")), freshnessLabel,
			max(int64(0), get("network_generation")), max(int64(0), get("socket_generation")), max(int64(0), event.ElapsedMillis)))
	}
	if len(details) == 0 {
		return []string{"Temporary-Core ICE gathering metrics: no sanitized gathering event was recorded; gathering may not have been reached."}
	}
	if len(details) > 4 {
		details = append(details[:4], "Additional ICE gathering events omitted at the per-orientation report bound.")
	}
	return details
}

func diagnosticInteger(value any) int64 {
	switch number := value.(type) {
	case int:
		return int64(number)
	case int64:
		return number
	case uint64:
		if number <= uint64(^uint64(0)>>1) {
			return int64(number)
		}
	case float64:
		if number >= 0 && number <= float64(^uint64(0)>>1) {
			return int64(number)
		}
	}
	return 0
}

func diagnosticCount(value int64) int64 {
	if value < 0 {
		return 0
	}
	if value > 10_000 {
		return 10_000
	}
	return value
}

func validateSTUNOnlySignedEnvelope(candidates []invite.InteractiveCandidateV3,
	iceParameters invite.InteractiveICEParametersV5, predictions []invite.PredictedCandidateV6,
	profile invite.ConnectivityProfileV61, coordinators []invite.InteractiveCoordinatorEntryV4) error {
	if len(candidates) == 0 {
		return errors.New("signed candidate set is empty")
	}
	for _, candidate := range candidates {
		if candidate.Source != "external-stun" || candidate.Transport != "quic-v1" {
			return errors.New("signed candidate set contains a non-External-STUN source")
		}
		if _, ok := publicEndpointFromMultiaddr(candidate.Multiaddr, candidate.Transport, candidate.Source); !ok {
			return errors.New("signed External-STUN candidate is not public-policy-eligible")
		}
	}
	if iceParameters.Available {
		if len(iceParameters.Candidates) == 0 {
			return errors.New("available ICE envelope has no candidates")
		}
		for _, raw := range iceParameters.Candidates {
			candidate, err := ice.UnmarshalCandidate(raw)
			if err != nil || candidate == nil || candidate.Type() != ice.CandidateTypeServerReflexive {
				return errors.New("ICE envelope contains a non-server-reflexive candidate")
			}
			if _, ok := publicEndpointFromICE(candidate, "ice"); !ok {
				return errors.New("ICE server-reflexive candidate is not public-policy-eligible")
			}
		}
	}
	if len(predictions) != 0 {
		return errors.New("signed envelope contains predictive candidates")
	}
	if len(profile.WebRTCDirectCandidates) != 0 {
		return errors.New("signed profile contains WebRTC direct candidates")
	}
	if len(coordinators) != 0 {
		return errors.New("signed Invite contains coordinator candidates")
	}
	return nil
}

func stunDerivedPathSource(source string) bool {
	if source == "external-stun" || source == "ice" {
		return true
	}
	if !strings.HasPrefix(source, "ambiguous:") || strings.TrimPrefix(source, "ambiguous:") == "" {
		return false
	}
	for _, candidateSource := range strings.Split(strings.TrimPrefix(source, "ambiguous:"), "+") {
		if candidateSource != "external-stun" && candidateSource != "ice" {
			return false
		}
	}
	return true
}

func actualPeerConnectionSummary(snapshot node.Snapshot, id peer.ID) string {
	for _, known := range snapshot.KnownPeers {
		if known.PeerID != id || !known.Connected {
			continue
		}
		if len(known.ActiveConnections) == 0 {
			return nonempty(known.ConnectionType) + " · transport/direction unavailable"
		}
		paths := make([]string, 0, len(known.ActiveConnections))
		for _, connection := range known.ActiveConnections {
			if connection.Transport == "" {
				continue
			}
			paths = append(paths, safeText(connection.ConnectionType)+" "+safeText(canonicalTransport(connection.Transport))+" "+safeText(nonempty(connection.Direction)))
		}
		if len(paths) == 0 {
			return nonempty(known.ConnectionType) + " · transport/direction unavailable"
		}
		return strings.Join(paths, ", ")
	}
	return "no active authenticated connection observed"
}

func totalExternalSTUNRequests(orientations []externalOrientationEvidence) uint64 {
	var total uint64
	for _, orientation := range orientations {
		total += orientation.stunRequests
	}
	return total
}

func totalExternalSTUNProviderProbes(orientations []externalOrientationEvidence) uint64 {
	var total uint64
	for _, orientation := range orientations {
		total += orientation.stunProviderProbes
	}
	return total
}

func totalExternalSTUNICEReservations(orientations []externalOrientationEvidence) uint64 {
	var total uint64
	for _, orientation := range orientations {
		total += orientation.stunICEGatherReservations
	}
	return total
}

func iceCounterSummary(session invite.InteractiveSession) string {
	if !session.ICEPairCountersAvailable {
		return "unavailable (no counters captured)"
	}
	return fmt.Sprintf("%d/%d", session.ICEPairRequestsSent, session.ICEPairRequestsReceived)
}

func strategyTraceSummary(session invite.InteractiveSession) string {
	if strings.TrimSpace(session.ConnectivityStrategyTrace) == "" {
		return "not captured"
	}
	return safeText(session.ConnectivityStrategyTrace)
}

func signedInviteEvidence(owner peer.ID, sessionID string, state invite.InteractiveCandidateStateV3,
	iceParameters invite.InteractiveICEParametersV5, predictions []invite.PredictedCandidateV6,
	profile invite.ConnectivityProfileV61, now time.Time) (signedEndpointEvidence, error) {
	var result signedEndpointEvidence
	if owner == "" || sessionID == "" || state.PeerID != owner.String() || state.NetworkGeneration == 0 || now.IsZero() {
		return result, errors.New("signed candidate owner or network generation is unavailable")
	}
	freshness, err := invite.InteractiveV7SnapshotFreshnessAt(owner.String(), sessionID, state, iceParameters, predictions, profile, now)
	if err != nil {
		return result, fmt.Errorf("signed snapshot validation failed: %w", err)
	}
	if freshness.ProfileRemaining <= 0 {
		return result, errors.New("signed connectivity profile is expired")
	}
	result.generation, result.profileRemaining = state.NetworkGeneration, freshness.ProfileRemaining
	profileIssuedAt := time.UnixMilli(profile.IssuedAtUnixMillis)
	profileExpiresAt := profileIssuedAt.Add(time.Duration(profile.TTLMillis) * time.Millisecond)
	seen := make(map[string]struct{})
	seenSocketGenerations := make(map[uint64]struct{})
	addSocketGeneration := func(generation uint64) {
		if generation == 0 {
			return
		}
		if _, exists := seenSocketGenerations[generation]; exists {
			return
		}
		seenSocketGenerations[generation] = struct{}{}
		result.socketGenerations = append(result.socketGenerations, generation)
	}
	add := func(endpoint publicEndpoint) {
		key := endpoint.address.String() + ":" + strconv.Itoa(int(endpoint.port)) + ":" + endpoint.transport + ":" +
			endpoint.source + ":" + endpoint.issuedAt.Format(time.RFC3339Nano) + ":" + endpoint.expiresAt.Format(time.RFC3339Nano)
		if _, exists := seen[key]; exists {
			return
		}
		seen[key] = struct{}{}
		result.endpoints = append(result.endpoints, endpoint)
		if endpoint.address.Is4() {
			result.ipv4CandidateCount++
		} else if endpoint.address.Is6() {
			result.ipv6CandidateCount++
		}
	}
	result.candidateCount = len(state.Candidates)
	for _, candidate := range state.Candidates {
		remaining := freshness.CandidateRemaining[candidate.ObservationID]
		if remaining <= 0 || candidate.NetworkGeneration != state.NetworkGeneration {
			continue
		}
		addSocketGeneration(candidate.SocketGeneration)
		if candidate.Source == "external-stun" {
			result.externalCandidateCount++
		}
		endpoint, ok := publicEndpointFromMultiaddr(candidate.Multiaddr, candidate.Transport, candidate.Source)
		if ok {
			endpoint.issuedAt = profileIssuedAt
			endpoint.expiresAt = profileIssuedAt.Add(time.Duration(candidate.FreshnessTTLMillis) * time.Millisecond)
			result.publicCandidateCount++
			add(endpoint)
		}
	}
	if iceParameters.Available && freshness.ICERemaining > 0 && iceParameters.NetworkGeneration == state.NetworkGeneration &&
		iceParameters.SocketGeneration > 0 && profile.OwnerNetworkGeneration == state.NetworkGeneration &&
		profile.OwnerSocketGeneration == iceParameters.SocketGeneration {
		for _, raw := range iceParameters.Candidates {
			candidate, parseErr := ice.UnmarshalCandidate(raw)
			if parseErr != nil || candidate == nil || !candidate.NetworkType().IsUDP() || candidate.Type() == ice.CandidateTypeRelay {
				continue
			}
			endpoint, ok := publicEndpointFromICE(candidate, "ice")
			if !ok {
				continue
			}
			addSocketGeneration(iceParameters.SocketGeneration)
			endpoint.issuedAt = profileIssuedAt
			endpoint.expiresAt = minTime(profileIssuedAt.Add(time.Duration(iceParameters.TTLMillis)*time.Millisecond), profileExpiresAt)
			result.iceCandidateCount++
			add(endpoint)
		}
	}
	for _, prediction := range predictions {
		if freshness.PredictionRemaining[prediction.Candidate] <= 0 || prediction.OwnerNetworkGeneration != state.NetworkGeneration || prediction.OwnerSocketGeneration == 0 {
			continue
		}
		addSocketGeneration(prediction.OwnerSocketGeneration)
		candidate, parseErr := ice.UnmarshalCandidate(prediction.Candidate)
		if parseErr != nil || candidate == nil || !candidate.NetworkType().IsUDP() || candidate.Type() == ice.CandidateTypeRelay {
			continue
		}
		endpoint, ok := publicEndpointFromICE(candidate, "prediction:"+prediction.Model)
		if ok {
			predictionIssuedAt := time.UnixMilli(prediction.IssuedAtUnixMillis)
			endpoint.issuedAt = maxTime(predictionIssuedAt, profileIssuedAt)
			endpoint.expiresAt = minTime(predictionIssuedAt.Add(time.Duration(prediction.TTLMillis)*time.Millisecond), profileExpiresAt)
			result.predictedCandidateCount++
			add(endpoint)
		}
	}
	for _, candidate := range profile.WebRTCDirectCandidates {
		key := candidate.Address + "|" + strconv.FormatUint(candidate.OwnerNetworkGeneration, 10)
		if freshness.WebRTCRemaining[key] <= 0 || candidate.OwnerNetworkGeneration != state.NetworkGeneration {
			continue
		}
		endpoint, ok := publicEndpointFromMultiaddr(candidate.Address, "libp2p-webrtc-direct", "webrtc-profile")
		if ok {
			candidateIssuedAt := time.UnixMilli(candidate.IssuedAtUnixMillis)
			endpoint.issuedAt = maxTime(candidateIssuedAt, profileIssuedAt)
			endpoint.expiresAt = minTime(candidateIssuedAt.Add(time.Duration(candidate.TTLMillis)*time.Millisecond), profileExpiresAt)
			result.webRTCCandidateCount++
			add(endpoint)
		}
	}
	if len(result.endpoints) == 0 {
		return result, errors.New("no fresh public-policy-eligible signed candidate is available")
	}
	return result, nil
}

func publicEndpointFromMultiaddr(raw, transport, source string) (publicEndpoint, bool) {
	address, err := multiaddr.NewMultiaddr(raw)
	if err != nil {
		return publicEndpoint{}, false
	}
	if base, _ := peer.SplitAddr(address); base != nil {
		address = base
	}
	canonical := canonicalTransport(transport)
	if canonical == "" || canonical == "libp2p-relay-v2" {
		return publicEndpoint{}, false
	}
	rawIP, err := address.ValueForProtocol(multiaddr.P_IP4)
	if err != nil {
		rawIP, err = address.ValueForProtocol(multiaddr.P_IP6)
	}
	if err != nil {
		return publicEndpoint{}, false
	}
	ip, err := netip.ParseAddr(rawIP)
	if err != nil || !endpointIPIsPublic(ip) || !netpolicy.IsPublicMultiaddr(address) {
		return publicEndpoint{}, false
	}
	portProtocol := multiaddr.P_TCP
	if canonical == "libp2p-quic-v1" || canonical == "libp2p-webrtc-direct" {
		portProtocol = multiaddr.P_UDP
	}
	portText, err := address.ValueForProtocol(portProtocol)
	if err != nil {
		return publicEndpoint{}, false
	}
	port, err := strconv.ParseUint(portText, 10, 16)
	if err != nil || port == 0 {
		return publicEndpoint{}, false
	}
	return publicEndpoint{address: ip.Unmap(), port: uint16(port), transport: canonical, source: source}, true
}

func publicEndpointFromICE(candidate ice.Candidate, source string) (publicEndpoint, bool) {
	if candidate == nil || !candidate.NetworkType().IsUDP() || candidate.Port() < 1 || candidate.Port() > 65535 {
		return publicEndpoint{}, false
	}
	ip, err := netip.ParseAddr(candidate.Address())
	if err != nil || !endpointIPIsPublic(ip) {
		return publicEndpoint{}, false
	}
	protocol := "ip4"
	if ip.Is6() {
		protocol = "ip6"
	}
	address, err := multiaddr.NewMultiaddr(fmt.Sprintf("/%s/%s/udp/%d/quic-v1", protocol, ip, candidate.Port()))
	if err != nil || !netpolicy.IsPublicMultiaddr(address) {
		return publicEndpoint{}, false
	}
	return publicEndpoint{address: ip.Unmap(), port: uint16(candidate.Port()), transport: "libp2p-quic-v1", source: source}, true
}

func endpointIPIsPublic(ip netip.Addr) bool {
	if !ip.IsValid() || ip.IsPrivate() || ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsMulticast() || ip.IsUnspecified() {
		return false
	}
	protocol := "ip4"
	if ip.Is6() {
		protocol = "ip6"
	}
	address, err := multiaddr.NewMultiaddr(fmt.Sprintf("/%s/%s/udp/1/quic-v1", protocol, ip))
	return err == nil && netpolicy.IsPublicMultiaddr(address)
}

func matchedSignedDirectPath(snapshot node.Snapshot, id peer.ID, signed []publicEndpoint) (transport, direction, source string, opened time.Time, freshness time.Duration) {
	sources := make(map[string]struct{})
	matchedConnections := 0
	var selectedTransport, selectedDirection string
	var selectedOpened time.Time
	var selectedFreshness time.Duration
	for _, summary := range snapshot.KnownPeers {
		if summary.PeerID != id || !summary.Connected || summary.ConnectionType != "Direct" {
			continue
		}
		for _, conn := range summary.ActiveConnections {
			if conn.ConnectionType != "Direct" || conn.Opened.IsZero() {
				continue
			}
			actual, ok := publicEndpointFromMultiaddr(conn.RemoteAddress, conn.Transport, "")
			if !ok {
				continue
			}
			connectionMatched := false
			for _, endpoint := range signed {
				if actual.address == endpoint.address && actual.port == endpoint.port && actual.transport == endpoint.transport &&
					!endpoint.issuedAt.IsZero() && !endpoint.expiresAt.IsZero() &&
					!conn.Opened.Before(endpoint.issuedAt) && conn.Opened.Before(endpoint.expiresAt) {
					connectionMatched = true
					if endpoint.source != "" {
						sources[endpoint.source] = struct{}{}
					}
					if selectedOpened.IsZero() {
						selectedTransport, selectedDirection = actual.transport, conn.Direction
						selectedOpened, selectedFreshness = conn.Opened, endpoint.expiresAt.Sub(conn.Opened)
					}
				}
			}
			if connectionMatched {
				matchedConnections++
			}
		}
	}
	if matchedConnections == 0 {
		return "", "unknown", "unknown", time.Time{}, 0
	}
	matchedSources := make([]string, 0, len(sources))
	for source := range sources {
		matchedSources = append(matchedSources, source)
	}
	sort.Strings(matchedSources)
	if matchedConnections != 1 {
		return "", "unknown", "ambiguous:" + strings.Join(matchedSources, "+"), time.Time{}, 0
	}
	if len(matchedSources) != 1 {
		return selectedTransport, selectedDirection, "ambiguous:" + strings.Join(matchedSources, "+"), selectedOpened, selectedFreshness
	}
	return selectedTransport, selectedDirection, matchedSources[0], selectedOpened, selectedFreshness
}

func selfPathSourceCategory(source string) string {
	switch source {
	case "listener":
		return "listener candidate matched; same-host routing versus NAT hairpin is UNKNOWN"
	case "external-stun":
		return "STUN-derived endpoint matched; external NAT traversal is still unproven"
	case "", "unknown":
		return "no signed public candidate matched"
	default:
		return "candidate source ambiguous or non-listener: " + safeText(source)
	}
}

func maxTime(a, b time.Time) time.Time {
	if a.After(b) {
		return a
	}
	return b
}

func minTime(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}

type stunICEMappingEvidence struct{ observations, compared, matched int }

func externalSTUNEvidence(snapshot node.Snapshot, iceParameters invite.InteractiveICEParametersV5,
	profile invite.ConnectivityProfileV61, networkGeneration uint64, at time.Time) stunICEMappingEvidence {
	var result stunICEMappingEvidence
	if !iceParameters.Available || iceParameters.NetworkGeneration != networkGeneration || iceParameters.SocketGeneration == 0 ||
		profile.OwnerNetworkGeneration != networkGeneration || profile.OwnerSocketGeneration != iceParameters.SocketGeneration ||
		profile.IssuedAtUnixMillis <= 0 || profile.TTLMillis == 0 || iceParameters.TTLMillis == 0 || at.IsZero() {
		return result
	}
	issuedAt := time.UnixMilli(profile.IssuedAtUnixMillis)
	iceExpires := issuedAt.Add(time.Duration(iceParameters.TTLMillis) * time.Millisecond)
	profileExpires := issuedAt.Add(time.Duration(profile.TTLMillis) * time.Millisecond)
	if at.Before(issuedAt) || !at.Before(iceExpires) || !at.Before(profileExpires) {
		return result
	}
	for _, observation := range snapshot.ExternalSTUN.Observations {
		if observation.Status != "observed · unverified" || observation.NetworkGeneration != networkGeneration ||
			observation.SocketGeneration != iceParameters.SocketGeneration || observation.Checked.IsZero() || observation.Checked.After(at) ||
			observation.ExpiresAt.IsZero() || !at.Before(observation.ExpiresAt) {
			continue
		}
		result.observations++
		mapped, err := netip.ParseAddrPort(observation.Endpoint)
		if err != nil || !endpointIPIsPublic(mapped.Addr()) {
			continue
		}
		result.compared++
		for _, raw := range iceParameters.Candidates {
			candidate, parseErr := ice.UnmarshalCandidate(raw)
			if parseErr != nil || candidate == nil || candidate.Type() != ice.CandidateTypeServerReflexive ||
				!candidate.NetworkType().IsUDP() {
				continue
			}
			ip, parseErr := netip.ParseAddr(candidate.Address())
			if parseErr == nil && ip.Unmap() == mapped.Addr().Unmap() && candidate.Port() == int(mapped.Port()) {
				result.matched++
				break
			}
		}
	}
	return result
}

func freshExternalObservationCount(observations []node.ExternalSTUNObservation, now time.Time) int {
	count := 0
	for _, observation := range observations {
		if observation.Status == "observed · unverified" && !observation.Checked.IsZero() && !observation.Checked.After(now) &&
			!observation.ExpiresAt.IsZero() && now.Before(observation.ExpiresAt) && observation.NetworkGeneration > 0 && observation.SocketGeneration > 0 {
			count++
		}
	}
	return count
}

func hasIPv6Listener(listeners []string) bool {
	for _, raw := range listeners {
		address, err := multiaddr.NewMultiaddr(raw)
		if err == nil {
			if _, err := address.ValueForProtocol(multiaddr.P_IP6); err == nil {
				return true
			}
		}
	}
	return false
}

func waitExternalSession(parent context.Context, maxDuration time.Duration, condition func() bool, progress func(time.Duration)) error {
	ctx, cancel := context.WithTimeout(parent, maxDuration)
	defer cancel()
	started := time.Now()
	ticker := time.NewTicker(500 * time.Millisecond)
	defer ticker.Stop()
	for {
		if condition() {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
			if progress != nil {
				progress(time.Since(started))
			}
		}
	}
}

func runPathStabilityStage(current node.Snapshot, evidence externalSelfEvidence, emit ProgressFunc) {
	stage := beginStage("path-stability", "Candidate, socket, and path consistency", time.Now())
	stage.Status = Unknown
	stage.Summary = "Freshness and same-socket mapping can be compared, but this run cannot infer mapping lifetime or destination-dependent behavior."
	stage.Details = []string{
		fmt.Sprintf("Current profile hairpin self-check: status=%s, confidence=%s, current network generation=%t. Hairpin success is not external reachability proof.",
			factValue(current.NATDiscovery.Hairpin), nonempty(current.NATDiscovery.Hairpin.Confidence),
			current.NATDiscovery.Hairpin.NetworkGeneration != 0 && current.NATDiscovery.Hairpin.NetworkGeneration == current.Network.Generation),
		fmt.Sprintf("Temporary Core same-generation external-STUN/ICE mapping comparisons: %d/%d matched.", evidence.stunICEMatched, evidence.stunICECompared),
		"A STUN-to-ICE endpoint match is only a short same-generation consistency observation. The signed v7 wire snapshot carries socket generation but not a private socket identifier; the production ICE path uses the existing shared QUIC UDP socket.",
		"No time-separated independent target flow was created, so mapping lifetime and destination-dependent mapping remain UNKNOWN. A STUN response alone does not establish inbound reachability.",
		"Path reuse audit: the temporary Cores use new identities and have no copied contact route, Recovery hint, or authenticated session. Their candidate observations and connections are destroyed at cleanup and are never written into the user's planner or profile.",
		"The current Core's active connectivity and Recovery state were read only. No existing peer, connection, candidate cache, or user recording was changed."}
	stage = completeStage(stage, time.Now())
	if emit != nil {
		emit(cloneStage(stage))
	}
}

func appendExternalSessionDetails(details *[]string, creator, recipient node.Snapshot, creatorID, recipientID string) {
	left, right := sessionByID(creator.InteractiveSessions, creatorID), sessionByID(recipient.InteractiveSessions, recipientID)
	*details = append(*details, fmt.Sprintf("Local session states: creator=%s proof=%s attempts=%d ICE=%s decision=%s skip=%s checks=%s; recipient=%s proof=%s attempts=%d ICE=%s decision=%s skip=%s checks=%s.",
		safeText(left.State), safeText(left.ProofState), left.Attempts, nonempty(left.ICEStatus), nonempty(left.ICEPlanDecision), nonempty(left.ICEPlanSkipReason), iceCounterSummary(left),
		safeText(right.State), safeText(right.ProofState), right.Attempts, nonempty(right.ICEStatus), nonempty(right.ICEPlanDecision), nonempty(right.ICEPlanSkipReason), iceCounterSummary(right)))
	*details = append(*details, fmt.Sprintf("Dispatched strategy trace: creator=%s; recipient=%s.", strategyTraceSummary(left), strategyTraceSummary(right)))
}

func externalSelfDisposition(authenticated, proof, application, matchedSignedPublicDirect, independentObserver bool) Status {
	if authenticated && proof && application && matchedSignedPublicDirect && independentObserver {
		return Pass
	}
	return Unknown
}
