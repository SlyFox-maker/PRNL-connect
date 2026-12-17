package node

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"testing"
	"time"

	ma "github.com/multiformats/go-multiaddr"
	"github.com/pornaul/pornaul/internal/invite"
)

func TestInteractiveV5ICEGatherFailureDiagnosticCodesAreBounded(t *testing.T) {
	for _, test := range []struct {
		name string
		err  error
		want string
	}{
		{name: "endpoint binding", err: errors.New("ICE produced no candidate allowed by the signed v4 endpoint set"), want: "no-ice-candidate-matches-signed-endpoint"},
		{name: "shared socket", err: errors.New("shared QUIC UDP socket is unavailable"), want: "shared-udp-socket-unavailable"},
		{name: "gather timeout", err: context.DeadlineExceeded, want: "ice-gather-deadline"},
		{name: "unknown error", err: errors.New("private endpoint 10.0.0.2:1234 refused"), want: "ice-gather-failed"},
	} {
		t.Run(test.name, func(t *testing.T) {
			if got := interactiveV5ICEGatherFailureCode(test.err); got != test.want {
				t.Fatalf("gather failure code = %q, want %q", got, test.want)
			}
		})
	}
}

func TestInteractiveICEGatherDiagnosticReasonRequiresObservedEndpointMismatch(t *testing.T) {
	cases := []struct {
		name    string
		summary interactiveICEGatherSummary
		want    string
	}{
		{name: "candidate type was filtered before matching", summary: interactiveICEGatherSummary{gathered: 3, typeRejections: 3}, want: "no-eligible-ice-candidate"},
		{name: "endpoint mismatch was measured", summary: interactiveICEGatherSummary{gathered: 1, srflx: 1, endpointMismatches: 1}, want: "endpoint-mismatch-rejected"},
		{name: "address policy rejected candidate", summary: interactiveICEGatherSummary{gathered: 1, srflx: 1, policyRejections: 1}, want: "candidate-policy-rejected"},
		{name: "STUN-only source filter rejected host candidate", summary: interactiveICEGatherSummary{gathered: 1, sourceRejections: 1}, want: "ice-source-filtered"},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			if got := interactiveICEGatherReason(test.summary); got != test.want {
				t.Fatalf("gather reason = %q, want %q", got, test.want)
			}
		})
	}
}

func TestInteractiveV5ICERejectsGatheredCandidateOutsideCandidateStateEndpointSet(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	key, _ := newInteractiveNodeKey(t)
	n := startV3DiagnosticNode(t, ctx, key)
	if err := waitFor(10*time.Second, func() bool {
		return n.reachability.snapshot(n.wallNow()).NetworkGeneration > 0
	}); err != nil {
		t.Fatalf("network monitor did not establish a generation: %v", err)
	}

	state, _, err := n.localInteractiveCandidateStateV3(ctx)
	if err != nil {
		t.Fatalf("could not collect the baseline signed-endpoint candidate state: %v", err)
	}
	matched, matchedEngine, _, _, _, _, err := n.gatherInteractiveV5ICE(ctx, "endpoint-match-control", "controlling", state)
	if err != nil {
		t.Fatalf("same-generation local endpoint control did not gather ICE: %v", err)
	}
	if matchedEngine != nil {
		_ = matchedEngine.Close()
	}
	if len(matched.Candidates) == 0 {
		t.Fatal("same-generation endpoint control returned no ICE candidates")
	}

	// Model a candidate snapshot collected just before ICE gathering whose
	// observed endpoint no longer agrees with a candidate gathered from the
	// shared socket. This isolates the endpoint allow-list used before the
	// caller signs the resulting v7 snapshot.
	changed := 0
	for i := range state.Candidates {
		candidate := &state.Candidates[i]
		if candidate.Transport != "quic-v1" {
			continue
		}
		address, parseErr := ma.NewMultiaddr(candidate.Multiaddr)
		if parseErr != nil {
			t.Fatalf("baseline QUIC endpoint is malformed: %v", parseErr)
		}
		var replacement string
		if _, valueErr := address.ValueForProtocol(ma.P_IP4); valueErr == nil {
			replacement = "/ip4/192.0.2.1/udp/65535/quic-v1"
		} else if _, valueErr := address.ValueForProtocol(ma.P_IP6); valueErr == nil {
			replacement = "/ip6/2001:db8::1/udp/65535/quic-v1"
		} else {
			t.Fatalf("baseline QUIC endpoint has no IP family: %s", candidate.Multiaddr)
		}
		candidate.Multiaddr = replacement
		changed++
	}
	if changed == 0 {
		t.Fatal("test setup produced no QUIC endpoint to make stale/mismatched")
	}

	params, engine, _, _, _, _, gatherErr := n.gatherInteractiveV5ICE(ctx, "endpoint-mismatch-test", "controlling", state)
	if engine != nil {
		_ = engine.Close()
	}
	if gatherErr == nil {
		t.Fatalf("ICE returned candidates outside the signed QUIC endpoint set: %+v", params.Candidates)
	}
	if !strings.Contains(gatherErr.Error(), "ICE produced no candidate allowed by the signed v4 endpoint set") {
		t.Fatalf("mismatched endpoint failed at an unexpected stage: %v", gatherErr)
	}
}

func TestInteractiveV7ICEAddsFreshSharedSocketCandidateBeforeSigning(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	key, peerID := newInteractiveNodeKey(t)
	n := startV3DiagnosticNode(t, ctx, key)
	if err := waitFor(10*time.Second, func() bool {
		return n.reachability.snapshot(n.wallNow()).NetworkGeneration > 0
	}); err != nil {
		t.Fatalf("network monitor did not establish a generation: %v", err)
	}
	coreURI, session, err := n.createInteractiveInviteV4(ctx, true)
	if err != nil {
		t.Fatalf("create unpublished v7 v4 core: %v", err)
	}
	core, err := invite.ParseInteractiveInviteV4URI(coreURI)
	if err != nil {
		t.Fatalf("parse unpublished v4 core: %v", err)
	}
	state := core.State
	initialCount := len(state.Candidates)
	index := -1
	for i := range state.Candidates {
		if state.Candidates[i].Transport == "quic-v1" {
			index = i
			break
		}
	}
	if index < 0 {
		t.Fatal("diagnostic profile produced no QUIC candidate to model pre-gather state")
	}
	old := state.Candidates[index]
	address, err := ma.NewMultiaddr(old.Multiaddr)
	if err != nil {
		t.Fatalf("parse local QUIC endpoint: %v", err)
	}
	portValue, err := address.ValueForProtocol(ma.P_UDP)
	if err != nil {
		t.Fatalf("read local QUIC UDP port: %v", err)
	}
	port := 1
	if portValue == "1" {
		port = 2
	}
	staleAddress := fmt.Sprintf("/ip4/127.0.0.1/udp/%d/quic-v1/p2p/%s", port, peerID)
	now := n.wallNow()
	inviteCandidate := invite.InviteCandidate{Multiaddr: staleAddress, Transport: "quic-v1", Family: "ipv4", Source: "diagnostic",
		Claim: "diagnostic-loopback", ObservedAt: now.UnixMilli(), ExpiresAt: now.Add(invite.InteractiveSessionV5ICEMaxTTL).UnixMilli(),
		NetworkEpoch: state.NetworkGeneration, SocketGeneration: 1}
	staleID, err := n.interactiveV3ObservationID(inviteCandidate)
	if err != nil {
		t.Fatalf("create scoped stale observation ID: %v", err)
	}
	state.Diagnostic = true
	state.Candidates[index].ObservationID = staleID
	state.Candidates[index].Multiaddr = staleAddress
	state.Candidates[index].Source = "diagnostic"
	state.Candidates[index].Claim = "diagnostic-loopback"
	state.Candidates[index].SocketGeneration = 1
	sort.Slice(state.Candidates, func(i, j int) bool { return state.Candidates[i].ObservationID < state.Candidates[j].ObservationID })
	preGatherState := state
	preGatherState.Candidates = append([]invite.InteractiveCandidateV3(nil), state.Candidates...)
	policyDeniedState := state
	policyDeniedState.Candidates = append([]invite.InteractiveCandidateV3(nil), state.Candidates...)
	policyDeniedState.Diagnostic = false
	deadline := n.monotonicElapsed() + invite.InteractiveSessionV5ICEMaxTTL
	n.interactiveMu.Lock()
	n.interactiveSessions[session.ID].candidateExpiryElapsed[interactiveV4CandidateDeadlineKey(peerID.String(), staleID)] = deadline
	n.interactiveMu.Unlock()
	deadlines := map[string]time.Duration{staleID: deadline}
	iceParameters, engine, socketIndex, socketID, socketGeneration, networkGeneration, gatherErr :=
		n.gatherInteractiveV7ICE(ctx, session.ID, "controlling", &state, deadlines)
	if engine != nil {
		defer engine.Close()
	}
	if gatherErr != nil {
		t.Fatalf("v7 gather did not add the same-generation shared-socket candidate: %v", gatherErr)
	}
	if len(state.Candidates) <= initialCount || !iceParameters.Available {
		t.Fatalf("fresh ICE candidate was not added to the pending signed state: initial=%d current=%d ICE=%+v", initialCount, len(state.Candidates), iceParameters)
	}
	if state.NetworkGeneration != networkGeneration || iceParameters.NetworkGeneration != networkGeneration ||
		iceParameters.SocketGeneration != socketGeneration || socketGeneration != 1 || n.stunSocketID(socketIndex) != socketID {
		t.Fatalf("ICE candidate was not bound to the gathered shared socket/generation: state=%d ICE=%+v socket=%q/%q", state.NetworkGeneration, iceParameters, socketID, n.stunSocketID(socketIndex))
	}
	updatedCore, updatedCoreURI, err := n.resignInteractiveV7InviteState(session.ID, state)
	if err != nil {
		t.Fatalf("updated endpoint set could not be signed into v4 core: %v", err)
	}
	profile := n.interactiveV7ConnectivityProfile(session.ID, invite.InteractiveV5Digest(updatedCoreURI), state, iceParameters, nil)
	issued, err := interactiveV7SnapshotIssuedAt(profile)
	if err != nil {
		t.Fatalf("read v7 snapshot issue time: %v", err)
	}
	v7, err := invite.NewInteractiveInviteV7(key, updatedCore, issued, iceParameters, nil, profile)
	if err != nil {
		t.Fatalf("fresh same-generation ICE candidate could not be bound by the v7 signature: %v", err)
	}
	encoded, err := invite.FormatInteractiveInviteV7URI(v7)
	if err != nil {
		t.Fatalf("format updated signed v7 Invite: %v", err)
	}
	parsed, err := invite.ParseInteractiveInviteV7URI(encoded)
	if err != nil {
		t.Fatalf("verify updated signed v7 Invite: %v", err)
	}
	if len(parsed.Core.State.Candidates) != len(state.Candidates) || len(parsed.ICE.Candidates) != len(iceParameters.Candidates) {
		t.Fatalf("signed v7 snapshot lost gathered candidate data: state=%d/%d ICE=%d/%d", len(parsed.Core.State.Candidates), len(state.Candidates), len(parsed.ICE.Candidates), len(iceParameters.Candidates))
	}
	if engine != nil {
		_ = engine.Close()
	}
	// Exercise the responder's corresponding pre-publication path: the old
	// Accept omits the just-gathered endpoint, then v7 re-signs the new state
	// against the exact inviter core before the outer Accept is signed.
	remoteKey, remotePeerID := newInteractiveNodeKey(t)
	remoteSessionID, remoteChallenge, err := invite.NewInteractiveInviteV4Session()
	if err != nil {
		t.Fatal(err)
	}
	remoteState := invite.InteractiveCandidateStateV3{PeerID: remotePeerID.String(), NetworkID: invite.InteractiveNetworkID,
		AppVersion: "test", Roles: []string{}, Protocols: []string{}, Transports: []string{}, Capabilities: []string{},
		ProxyProtocols: []string{}, NetworkGeneration: networkGeneration,
		Candidates: []invite.InteractiveCandidateV3{{ObservationID: "0102030405060708090a0b0c0d0e0f10",
			Multiaddr: "/ip4/8.8.8.8/udp/40000/quic-v1/p2p/" + remotePeerID.String(), Transport: "quic-v1", Family: "ipv4",
			Source: "listener", Claim: "observed-unverified", NetworkGeneration: networkGeneration, SocketGeneration: 1,
			FreshnessTTLMillis: uint32(invite.InteractiveSessionV5ICEMaxTTL / time.Millisecond)}}}
	remoteCore, err := invite.NewInteractiveInviteV4(remoteKey, remoteSessionID, remoteChallenge, remoteState, nil)
	if err != nil {
		t.Fatalf("create transcript-bound remote v4 core for Accept control: %v", err)
	}
	responderProfile := invite.ConnectivityProfileV61{SchemaVersion: invite.ConnectivityProfileV61SchemaBase,
		Capabilities: []string{}, EnabledCapabilities: []string{}, AvailableCapabilities: []string{}}
	remoteV7, err := invite.NewInteractiveInviteV7(remoteKey, remoteCore, n.wallNow(), invite.InteractiveICEParametersV5{}, nil, responderProfile)
	if err != nil {
		t.Fatalf("create signed v7 Invite for responder control: %v", err)
	}
	remoteInviteURI, err := invite.FormatInteractiveInviteV7URI(remoteV7)
	if err != nil {
		t.Fatal(err)
	}
	oldAccept, err := invite.NewInteractiveAcceptV4(key, remoteCore, preGatherState)
	if err != nil {
		t.Fatalf("create pre-gather responder Accept: %v", err)
	}
	n.interactiveMu.Lock()
	entry := n.interactiveSessions[session.ID]
	entry.view.Direction = "responder"
	entry.v4.invite, entry.v4.accept = &remoteCore, &oldAccept
	entry.v4.responderConfirmed = true
	entry.v4.checksRunning = false
	entry.v5.inviteV6Protocol = invite.InteractiveSessionV7ProtocolID
	n.interactiveMu.Unlock()
	updatedAccept, updatedAcceptURI, err := n.resignInteractiveV7AcceptState(session.ID, remoteCore, state)
	if err != nil {
		t.Fatalf("fresh same-socket candidate could not be re-signed into v7 responder Accept: %v", err)
	}
	parsedCoreAccept, err := invite.ParseInteractiveAcceptV4URI(updatedAcceptURI)
	if err != nil || invite.VerifyInteractiveAcceptV4(parsedCoreAccept, remoteCore) != nil ||
		len(parsedCoreAccept.State.Candidates) != len(state.Candidates) {
		t.Fatalf("updated responder core did not verify with the fresh candidate: %v", err)
	}
	acceptV7, err := invite.NewInteractiveAcceptV7(key, remoteInviteURI, updatedAccept, n.wallNow(),
		invite.InteractiveICEParametersV5{}, nil, responderProfile)
	if err != nil {
		t.Fatalf("outer v7 Accept did not bind the updated responder core: %v", err)
	}
	acceptV7URI, err := invite.FormatInteractiveAcceptV7URI(acceptV7, remoteInviteURI)
	if err != nil {
		t.Fatal(err)
	}
	parsedAcceptV7, err := invite.ParseInteractiveAcceptV7URI(acceptV7URI, remoteInviteURI)
	if err != nil || len(parsedAcceptV7.Core.State.Candidates) != len(state.Candidates) {
		t.Fatalf("signed v7 Accept lost or failed to verify the fresh candidate: %v", err)
	}
	_, rejectedEngine, _, _, _, _, rejectErr := n.gatherInteractiveV7ICE(ctx, session.ID, "controlling", &policyDeniedState, nil)
	if rejectedEngine != nil {
		_ = rejectedEngine.Close()
	}
	if rejectErr == nil || !strings.Contains(rejectErr.Error(), "ICE produced no candidate allowed by the signed v4 endpoint set") {
		t.Fatalf("private/loopback candidate outside explicit diagnostic policy was not rejected: %v", rejectErr)
	}
}

func TestInteractiveV7ICEWindowPreservesFreshCoordinatorFallback(t *testing.T) {
	for _, test := range []struct {
		name                 string
		iceRemaining         time.Duration
		coordinatorRemaining time.Duration
		want                 time.Duration
	}{
		{name: "no coordinator route", iceRemaining: time.Minute, want: interactiveV5ICECheckTimeout},
		{name: "fresh coordinator leaves full ICE window", iceRemaining: time.Minute, coordinatorRemaining: operationTimeout + interactiveV5ICECheckTimeout, want: interactiveV5ICECheckTimeout},
		{name: "short-lived coordinator reserves its attempt window", iceRemaining: time.Minute, coordinatorRemaining: 15 * time.Second, want: 3 * time.Second},
		{name: "coordinator window is not consumed by ICE", iceRemaining: time.Minute, coordinatorRemaining: operationTimeout, want: 0},
		{name: "shorter ICE credentials remain the bound", iceRemaining: 2 * time.Second, coordinatorRemaining: time.Minute, want: 2 * time.Second},
	} {
		t.Run(test.name, func(t *testing.T) {
			if got := interactiveV7ICECheckWindow(test.iceRemaining, test.coordinatorRemaining); got != test.want {
				t.Fatalf("ICE check window = %s, want %s", got, test.want)
			}
		})
	}
}

func TestInteractiveV5ICEQUICPathAndProof(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	keyA, idA := newInteractiveNodeKey(t)
	keyB, idB := newInteractiveNodeKey(t)
	a := startV3DiagnosticNode(t, ctx, keyA)
	b := startV3DiagnosticNode(t, ctx, keyB)

	inviteURI, inviter, err := a.CreateInteractiveInviteV5(ctx)
	if err != nil {
		t.Fatal(err)
	}
	value, err := invite.ParseInteractiveInviteV5URI(inviteURI)
	if err != nil || value.Initiator != idA.String() {
		t.Fatalf("v5 Invite identity/signature invalid: %v", err)
	}
	acceptURI, responder, err := b.AcceptInteractiveInviteV5(ctx, inviteURI, idA)
	if err != nil {
		t.Fatal(err)
	}
	answer, err := invite.ParseInteractiveAcceptV5URI(acceptURI)
	if err != nil || answer.Responder != idB.String() {
		t.Fatalf("v5 Accept identity/signature invalid: %v", err)
	}
	if _, err := a.ConnectInteractiveInviteV5(ctx, acceptURI, idB); err != nil {
		t.Fatal(err)
	}
	if err := waitFor(15*time.Second, func() bool {
		return a.interactiveSession(inviter.ID).State == "session authenticated" && a.Connected(idB)
	}); err != nil {
		t.Fatalf("v5 did not preserve ordinary authenticated v4 path when ICE was unavailable: view=%+v: %v", a.interactiveSession(inviter.ID), err)
	}
	if err := waitFor(5*time.Second, func() bool {
		return b.interactiveSession(responder.ID).State == "proof response sent · peer receipt unknown"
	}); err != nil {
		t.Fatalf("responder did not complete the existing v4 proof response: view=%+v: %v", b.interactiveSession(responder.ID), err)
	}
	if view := a.interactiveSession(inviter.ID); view.ProtocolVersion != invite.InteractiveSessionV5Schema || !view.ICENominated || !view.ICEQUICPathMatched {
		t.Fatalf("ICE was not followed by QUIC on the nominated endpoint/shared socket: %+v", view)
	}
	if view := a.interactiveSession(inviter.ID); !view.ICENominated {
		t.Fatalf("ICE nomination missing: %+v", view)
	} else if !view.ICEPairStatsAvailable && (view.ICEPairState != "" || view.ICEPairCountersAvailable || view.ICEPairRequestsSent != 0 || view.ICEPairResponsesReceived != 0) {
		t.Fatalf("unavailable Pion pair stats were represented as measured counters: %+v", view)
	}
	if view := a.interactiveSession(inviter.ID); view.ICESelectedCandidateOrigin != "ordinary" || view.ICESelectedPredictionModel != "" {
		t.Fatalf("ordinary nominated candidate attribution incorrect: %+v", view)
	}
	if view := a.interactiveSession(inviter.ID); !strings.HasPrefix(view.ConnectivityStrategyTrace, "interactive-ice|connected|") {
		t.Fatalf("actual executed Genesis strategy was not recorded: %q", view.ConnectivityStrategyTrace)
	}
	if _, err := a.Ping(ctx, idB); err != nil {
		t.Fatalf("Control/Ping over the preserved fallback connection failed: %v", err)
	}
}

func TestInteractiveV5UnavailableICEPreservesAuthenticatedV4Fallback(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	keyA, idA := newInteractiveNodeKey(t)
	keyB, idB := newInteractiveNodeKey(t)
	a := startV3DiagnosticNodeOn(t, ctx, keyA, "/ip4/127.0.0.1/tcp/0")
	b := startV3DiagnosticNodeOn(t, ctx, keyB, "/ip4/127.0.0.1/tcp/0")
	inviteURI, inviter, err := a.CreateInteractiveInviteV5(ctx)
	if err != nil {
		t.Fatal(err)
	}
	value, err := invite.ParseInteractiveInviteV5URI(inviteURI)
	if err != nil || value.ICE.Available {
		t.Fatalf("TCP-only nodes unexpectedly advertised shared-socket ICE: %v", err)
	}
	acceptURI, _, err := b.AcceptInteractiveInviteV5(ctx, inviteURI, idA)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.ConnectInteractiveInviteV5(ctx, acceptURI, idB); err != nil {
		t.Fatal(err)
	}
	if err := waitFor(15*time.Second, func() bool {
		return a.interactiveSession(inviter.ID).State == "session authenticated" && a.Connected(idB)
	}); err != nil {
		t.Fatalf("v5 did not preserve ordinary authenticated TCP Genesis when ICE was unavailable: view=%+v: %v", a.interactiveSession(inviter.ID), err)
	}
	if view := a.interactiveSession(inviter.ID); view.ICENominated || view.ICEQUICPathMatched || view.Transport != "libp2p-tcp" {
		t.Fatalf("TCP fallback was misreported as ICE/QUIC success: %+v", view)
	}
}

func TestInteractiveV5ExpiryClearsCredentialsAndClosesICEEngine(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	key, _ := newInteractiveNodeKey(t)
	n := startV3DiagnosticNode(t, ctx, key)
	uri, session, err := n.CreateInteractiveInviteV5(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := invite.ParseInteractiveInviteV5URI(uri); err != nil {
		t.Fatal(err)
	}
	n.interactiveMu.Lock()
	entry := n.interactiveSessions[session.ID]
	if entry == nil || entry.v5 == nil {
		n.interactiveMu.Unlock()
		t.Fatal("v5 session state was not retained")
	}
	entry.v5.localICE = invite.InteractiveICEParametersV5{Available: true, UsernameFragment: "temporaryUfrag", Password: "temporary-password-value"}
	entry.v5.remoteICE = invite.InteractiveICEParametersV5{Available: true, UsernameFragment: "remoteUfrag", Password: "remote-password-value"}
	n.interactiveMu.Unlock()
	n.expireInteractiveV5ICE(session.ID, "test cleanup")
	n.interactiveMu.Lock()
	cleared := entry.v5.engine == nil && entry.v5.localICE.Password == "" && entry.v5.localICE.UsernameFragment == "" &&
		entry.v5.remoteICE.Password == "" && entry.v5.remoteICE.UsernameFragment == ""
	n.interactiveMu.Unlock()
	if !cleared {
		t.Fatal("v5 ICE state retained credentials after expiry cleanup")
	}
	if got := n.interactiveSession(session.ID).ICEStatus; got != "cleared · v4 fallback" {
		t.Fatalf("ordinary ICE cleanup was labeled as credential expiry: %q", got)
	}
}

func TestInteractiveV5NetworkGenerationChangeClearsICEState(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	key, _ := newInteractiveNodeKey(t)
	n := startV3DiagnosticNode(t, ctx, key)
	_, session, err := n.CreateInteractiveInviteV5(ctx)
	if err != nil {
		t.Fatal(err)
	}
	n.interactiveMu.Lock()
	entry := n.interactiveSessions[session.ID]
	if entry == nil || entry.v5 == nil || entry.v5.engine == nil || entry.v5.networkGeneration == 0 {
		n.interactiveMu.Unlock()
		t.Fatal("v5 Invite did not retain generation-bound ICE state")
	}
	generation := entry.v5.networkGeneration
	n.interactiveMu.Unlock()

	n.invalidateInteractiveSessions(generation + 1)
	view := n.interactiveSession(session.ID)
	n.interactiveMu.Lock()
	cleared := entry.v5.engine == nil && entry.v5.localICE.Password == "" && entry.v5.localICE.UsernameFragment == ""
	n.interactiveMu.Unlock()
	if !cleared || view.State != "waiting for fresh candidates" || view.ICEStatus != "cleared · v4 fallback" {
		t.Fatalf("network generation change retained stale v5 ICE state: cleared=%t view=%+v", cleared, view)
	}
}
