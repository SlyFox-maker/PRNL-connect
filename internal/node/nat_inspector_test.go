package node

import (
	"archive/zip"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	libhost "github.com/libp2p/go-libp2p/core/host"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/pornaul/pornaul/internal/invite"
	"github.com/pornaul/pornaul/internal/natinspector"
	"github.com/pornaul/pornaul/internal/natprediction"
	"github.com/pornaul/pornaul/internal/networkclock"
)

func TestNATInspectorQuickModeAndOptInEventPrivacy(t *testing.T) {
	n := localTransportNode(t, "/ip4/127.0.0.1/udp/0/quic-v1", Options{
		DisableHolePunching: true, RelayMode: "disabled", PortMappingMode: "disabled",
		STUNMode: "disabled", ExternalSTUN: ExternalSTUNPolicy{Mode: "disabled"},
	})
	quick, err := n.NATInspectorTest(context.Background(), false)
	if err != nil {
		t.Fatal(err)
	}
	if quick.Report.Mode != "quick" || quick.Report.IPv4.Transports == nil || quick.Report.ListenerCounts["quic"] != 1 {
		t.Fatalf("quick Inspector report is incomplete: %+v", quick.Report)
	}
	capabilityState := make(map[string]NATInspectorCapability, len(quick.Report.Capabilities))
	for _, capability := range quick.Report.Capabilities {
		capabilityState[capability.Name] = capability
	}
	if capabilityState["quic"].Availability != "available" || !capabilityState["quic"].Available ||
		capabilityState["tcp"].Availability != "unavailable" || capabilityState["predictor-evm"].Availability != "unknown" ||
		capabilityState["predictor-evm"].Available {
		t.Fatalf("availability conflates local capability, missing evidence, and predictor eligibility: %+v", capabilityState)
	}
	serialized, err := json.Marshal(quick.Report)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(serialized), "127.0.0.1") || strings.Contains(string(serialized), n.host.ID().String()) {
		t.Fatalf("quick report exposed local endpoint or identity: %s", serialized)
	}
	if got := n.NATDiagnosticEvents(); len(got) != 0 {
		t.Fatalf("diagnostics were collected while recording was disabled: %+v", got)
	}
	if err := n.StartNATDiagnosticRecording(); err != nil {
		t.Fatal(err)
	}
	n.emit(Event{Kind: "interactive-v7-proof-response-written", PeerID: n.host.ID(), Err: context.DeadlineExceeded,
		InteractiveSession: &invite.InteractiveSession{ID: "private-session-secret", PeerID: n.host.ID().String(), Direction: "initiator",
			State: "session authenticated", ProofState: "verified", AuthorizationState: "confirmed", Attempts: 1, CandidateCount: 2}})
	status := n.StopNATDiagnosticRecording()
	if status.Enabled || status.EventCount != 1 {
		t.Fatalf("recording start/stop failed: %+v", status)
	}
	events := n.NATDiagnosticEvents()
	if len(events) != 1 || events[0].Peer == n.host.ID().String() || events[0].ReasonCode != "deadline-expired" {
		t.Fatalf("sanitized event facts missing: %+v", events)
	}
	archivePath := filepath.Join(t.TempDir(), "nat-inspector.zip")
	if err := n.ExportNATDiagnostics(archivePath, "revision-for-test"); err != nil {
		bundleSummary := natInspectorBundleSummary(n.natInspectorReport("export", "complete"), n.wallNow())
		t.Fatalf("Core export failed: %v; sanitized capabilities=%+v", err, bundleSummary.Capabilities)
	}
	archiveBytes, err := os.ReadFile(archivePath)
	if err != nil {
		t.Fatal(err)
	}
	reader, err := zip.NewReader(strings.NewReader(string(archiveBytes)), int64(len(archiveBytes)))
	if err != nil {
		t.Fatal(err)
	}
	var contents strings.Builder
	for _, entry := range reader.File {
		opened, err := entry.Open()
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(io.LimitReader(opened, natinspector.MaxBundleEntryBytes+1))
		closeErr := opened.Close()
		if err != nil || closeErr != nil || len(body) > natinspector.MaxBundleEntryBytes {
			t.Fatalf("invalid exported entry %q: read=%v close=%v bytes=%d", entry.Name, err, closeErr, len(body))
		}
		contents.Write(body)
	}
	for _, secret := range []string{n.host.ID().String(), "127.0.0.1", "private-session-secret", "password", "prnlconnect://"} {
		if strings.Contains(contents.String(), secret) {
			t.Fatalf("Core export leaked %q", secret)
		}
	}
	if _, err := natinspector.AnalyzeBundle(archiveBytes); err != nil {
		t.Fatalf("Core export was not consumable by the offline analyzer: %v", err)
	}
}

func TestNATInspectorLateRelayRecoveryIsOptInAndSanitized(t *testing.T) {
	n := localTransportNode(t, "/ip4/127.0.0.1/udp/0/quic-v1", Options{
		DisableHolePunching: true, RelayMode: "disabled", PortMappingMode: "disabled",
		STUNMode: "disabled", ExternalSTUN: ExternalSTUNPolicy{Mode: "disabled"},
	})
	const sessionID = "private-late-relay-session"
	n.interactiveMu.Lock()
	n.interactiveSessions[sessionID] = &interactiveSessionEntry{
		view: invite.InteractiveSession{ID: sessionID, PeerID: n.host.ID().String(), Direction: "initiator", CandidateSequence: 2},
	}
	n.interactiveMu.Unlock()
	n.recordInteractiveV7LateRelayRecovery(sessionID, "signed", "out-of-band-transfer-required", 2, 7)
	if got := n.NATDiagnosticEvents(); len(got) != 0 {
		t.Fatalf("late Relay lifecycle was recorded while diagnostics were disabled: %+v", got)
	}
	if err := n.StartNATDiagnosticRecording(); err != nil {
		t.Fatal(err)
	}
	n.recordInteractiveV7LateRelayRecovery(sessionID, "signed", "out-of-band-transfer-required", 2, 7)
	n.StopNATDiagnosticRecording()
	events := n.NATDiagnosticEvents()
	if len(events) != 1 || events[0].Type != "late-relay-recovery" ||
		events[0].Outcome != "signed" || events[0].ReasonCode != "out-of-band-transfer-required" ||
		events[0].Attributes["candidates"] != 2 || events[0].Attributes["network_generation"] != uint64(7) {
		t.Fatalf("late Relay lifecycle event was incomplete: %+v", events)
	}
	encoded, err := json.Marshal(events)
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{n.host.ID().String(), sessionID, "127.0.0.1", "candidate addresses"} {
		if strings.Contains(string(encoded), secret) {
			t.Fatalf("late Relay lifecycle diagnostic exposed %q: %s", secret, encoded)
		}
	}
}

func TestNATInspectorReportDistinguishesFullModeActiveProbeLimits(t *testing.T) {
	n := localTransportNode(t, "/ip4/127.0.0.1/udp/0/quic-v1", Options{
		DisableHolePunching: true, RelayMode: "disabled", PortMappingMode: "disabled",
		STUNMode: "disabled", ExternalSTUN: ExternalSTUNPolicy{Mode: "disabled"},
	})
	report := n.natInspectorReport("full", "complete")
	joined := strings.Join(report.Limitations, " ")
	for _, expected := range []string{"Full mode uses only the existing bounded", "does not independently probe filtering behavior or mapping lifetime"} {
		if !strings.Contains(joined, expected) {
			t.Fatalf("Full-mode limitations omitted %q: %s", expected, joined)
		}
	}
}

func TestNATInspectorFullModeRespectsDisabledPolicyAndCanCancel(t *testing.T) {
	n := localTransportNode(t, "/ip4/127.0.0.1/udp/0/quic-v1", Options{
		DisableHolePunching: true, RelayMode: "disabled", PortMappingMode: "disabled",
		STUNMode: "disabled", ExternalSTUN: ExternalSTUNPolicy{Mode: "disabled"},
	})
	if n.externalSTUN != nil {
		n.externalSTUN.mu.Lock()
		n.externalSTUN.policy.Mode = "auto"
		done := make(chan struct{})
		n.externalSTUN.inFlight = done
		n.externalSTUN.mu.Unlock()
		t.Cleanup(func() {
			n.externalSTUN.mu.Lock()
			if n.externalSTUN.inFlight == done {
				close(done)
				n.externalSTUN.inFlight = nil
			}
			n.externalSTUN.mu.Unlock()
		})
	}
	status, err := n.NATInspectorTest(context.Background(), true)
	if err != nil {
		t.Fatal(err)
	}
	if status.State != "running" || status.RunID == "" {
		t.Fatalf("full diagnostic did not enter its bounded running state: %+v", status)
	}
	if !status.StartedByCaller {
		t.Fatal("newly created full Inspector run was not attributed to this caller")
	}
	encoded, err := json.Marshal(status)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(encoded), "StartedByCaller") || strings.Contains(string(encoded), "started_by_caller") {
		t.Fatalf("internal run ownership marker leaked through the status JSON: %s", encoded)
	}
	joined, err := n.NATInspectorTest(context.Background(), true)
	if err != nil {
		t.Fatal(err)
	}
	if joined.StartedByCaller || joined.RunID != status.RunID {
		t.Fatalf("second caller was incorrectly marked as run owner: first=%+v second=%+v", status, joined)
	}
	if !n.CancelNATInspector() {
		t.Fatal("full diagnostic was not cancellable")
	}
	if err := waitFor(3*time.Second, func() bool {
		state := n.NATInspectorStatus().State
		return state == "canceled" || state == "inconclusive"
	}); err != nil {
		t.Fatalf("full diagnostic did not finish after cancellation: %+v", n.NATInspectorStatus())
	}
}

func TestNATInspectorRecordsPlannerBoundariesAndDirectVsRelayAttempts(t *testing.T) {
	_, target := newInteractiveNodeKey(t)
	const sessionID = "0123456789abcdef0123456789abcdef"
	entry := &interactiveSessionEntry{view: invite.InteractiveSession{ID: sessionID, PeerID: target.String(), Direction: "initiator",
		Attempts: 2, CandidateCount: 3, ProofState: "response verified locally", AuthorizationState: "confirmed"}}
	n := &Node{natInspector: newNATInspectorRuntime(), interactiveSessions: map[string]*interactiveSessionEntry{sessionID: entry}}
	if err := n.natInspector.recorder.Start(time.Now()); err != nil {
		t.Fatal(err)
	}
	index, started := n.beginInteractiveStrategyObservation(sessionID, strategyInteractiveICE)
	n.finishInteractiveStrategyObservation(sessionID, index, started, context.DeadlineExceeded, false, false)
	n.recordInteractiveDialAttempt(sessionID, 2, "direct", "simultaneous", "quic-v1", "failed", 45*time.Millisecond, context.DeadlineExceeded)
	n.recordInteractiveDialAttempt(sessionID, 3, "relay", "ordinary", "relay-v2", "completed", 30*time.Millisecond, nil)
	n.recordInteractivePredictiveCandidates(sessionID, []invite.PredictedCandidateV6{{Model: "evm", Candidate: "secret-endpoint-candidate"}}, 4, 2)
	n.recordInteractiveV7PredictedCandidateSubmitted(sessionID, target, interactiveV7PredictedDirectCandidate{
		serialized: "secret-endpoint-candidate", model: "n_plus_1", predictionIndex: 2,
	}, 3, 1)
	events := n.NATDiagnosticEvents()
	if len(events) != 6 {
		t.Fatalf("expected strategy start/finish, two attempts, one generated prediction, and one dial submission, got %+v", events)
	}
	if events[0].Component != "planner" || events[0].Type != "strategy-stage-started" || events[0].Attributes["strategy"] != "ice" ||
		events[1].Type != "strategy-stage-finished" || events[1].Outcome != "failed" || events[1].ReasonCode != "deadline-expired" ||
		events[2].Type != "dial-attempt-finished" || events[2].Attributes["path"] != "direct" || events[2].Attributes["dial_mode"] != "simultaneous" || events[2].Attributes["dial_initiator"] != "local" || events[2].Attributes["transport"] != "quic-v1" || events[2].Outcome != "failed" || events[2].Attributes["attempt_index"] != 2 || events[2].Attributes["attempt_elapsed_ms"] != int64(45) ||
		events[3].Attributes["path"] != "relay" || events[3].Attributes["dial_mode"] != "ordinary" || events[3].Attributes["transport"] != "relay-v2" || events[3].Outcome != "completed" {
		t.Fatalf("actual planner/attempt boundaries or paths are missing: %+v", events)
	}
	encodedPredictor, err := json.Marshal(events[4])
	if err != nil {
		t.Fatal(err)
	}
	if events[4].Component != "predictor" || events[4].Type != "candidate-generated" || events[4].Attributes["predictor_model"] != "evm" ||
		events[4].Attributes["prediction_index"] != 0 || events[4].Attributes["strategy_index"] != nil ||
		strings.Contains(string(encodedPredictor), "secret-endpoint-candidate") {
		t.Fatalf("predictor attribution leaked its candidate or missed the model: %s", encodedPredictor)
	}
	encodedSubmission, err := json.Marshal(events[5])
	if err != nil {
		t.Fatal(err)
	}
	if events[5].Component != "planner" || events[5].Type != "predictor-candidate-submitted" ||
		events[5].Attributes["predictor_model"] != "n_plus_1" ||
		events[5].Attributes["candidate_origin"] != "predicted-unverified" ||
		events[5].Attributes["attempt_index"] != 3 || events[5].Attributes["prediction_index"] != 2 ||
		events[5].Outcome != "scheduled" || events[5].Confidence != "signed-candidate-submitted-to-dial-api" ||
		strings.Contains(string(encodedSubmission), "secret-endpoint-candidate") {
		t.Fatalf("signed predictor-to-dial attribution is incomplete or exposed endpoint data: %s", encodedSubmission)
	}
	for _, event := range events {
		if event.Peer == target.String() || event.Session == sessionID {
			t.Fatalf("execution boundary retained an unredacted identifier: %+v", event)
		}
	}
}

func TestNATInspectorRecordsPerModelEvaluationWithoutCandidateEndpoints(t *testing.T) {
	_, target := newInteractiveNodeKey(t)
	const sessionID = "2123456789abcdef0123456789abcdef"
	entry := &interactiveSessionEntry{view: invite.InteractiveSession{ID: sessionID, PeerID: target.String(), Direction: "responder"}}
	n := &Node{natInspector: newNATInspectorRuntime(), interactiveSessions: map[string]*interactiveSessionEntry{sessionID: entry}}
	if err := n.natInspector.recorder.Start(time.Now()); err != nil {
		t.Fatal(err)
	}
	evaluations := []natprediction.ModelEvaluation{
		{Model: "n_plus_1", Outcome: "candidate-selected", ReasonCode: "unknown", CandidateIndex: 0},
		{Model: "evm", Outcome: "candidate-deduplicated", ReasonCode: "unknown", CandidateIndex: 0},
		{Model: "psm", Outcome: "no-hypothesis", ReasonCode: "insufficient-evidence", CandidateIndex: -1},
		{Model: "variable_increment", Outcome: "not-evaluated", ReasonCode: "insufficient-evidence", CandidateIndex: -1},
		{Model: "adaptive_statistical", Outcome: "candidate-budgeted-out", ReasonCode: "attempt-budget-exhausted", CandidateIndex: 1},
		{Model: "combined", Outcome: "candidate-rejected", ReasonCode: "unknown", CandidateIndex: -1},
	}
	n.recordInteractivePredictorEvaluations(sessionID, evaluations, 7, 3)
	events := n.NATDiagnosticEvents()
	if len(events) != len(evaluations) {
		t.Fatalf("expected one sanitized event per registered production model, got %+v", events)
	}
	byModel := make(map[string]natinspector.Event, len(events))
	for _, event := range events {
		byModel[event.Attributes["predictor_model"].(string)] = event
	}
	if len(byModel) != 6 || byModel["combined_portfolio"].Outcome != "candidate-rejected" ||
		byModel["n_plus_1"].Attributes["candidate_index"] != 0 ||
		byModel["evm"].Attributes["candidate_index"] != 0 ||
		byModel["psm"].ReasonCode != "insufficient-evidence" ||
		byModel["adaptive_statistical"].Attributes["candidate_index"] != nil {
		t.Fatalf("per-model outcomes or shared candidate-index semantics are incomplete: %+v", byModel)
	}
	encoded, err := json.Marshal(events)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(encoded), target.String()) || strings.Contains(string(encoded), "203.0.113.") || strings.Contains(string(encoded), "8.8.8.8") {
		t.Fatalf("model trace exposed an identity or candidate endpoint: %s", encoded)
	}
}

func TestNATInspectorCorrelatesAuthenticatedConnectionDirection(t *testing.T) {
	options := Options{DisableHolePunching: true, RelayMode: "disabled", PortMappingMode: "disabled",
		STUNMode: "disabled", ExternalSTUN: ExternalSTUNPolicy{Mode: "disabled"}}
	local := localTransportNode(t, "/ip4/127.0.0.1/tcp/0", options)
	remote := localTransportNode(t, "/ip4/127.0.0.1/tcp/0", options)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := remote.host.Connect(ctx, peer.AddrInfo{ID: local.host.ID(), Addrs: local.host.Addrs()}); err != nil {
		t.Fatalf("establish authenticated test connection: %v", err)
	}
	if err := local.StartNATDiagnosticRecording(); err != nil {
		t.Fatal(err)
	}
	local.emitInteractive("test-session-update", invite.InteractiveSession{ID: "3123456789abcdef0123456789abcdef",
		PeerID: remote.host.ID().String(), Direction: "responder"}, nil)
	events := local.NATDiagnosticEvents()
	var pathEvent *natinspector.Event
	for index := range events {
		if events[index].Component == "transport" && events[index].Type == "connection-path-observed" {
			pathEvent = &events[index]
		}
	}
	if pathEvent == nil || pathEvent.Confidence != "libp2p-peer-authenticated" || pathEvent.Attributes["direction"] != "inbound" ||
		pathEvent.Attributes["dial_initiator"] != "unknown" || pathEvent.Attributes["transport"] != "tcp" {
		t.Fatalf("authenticated path direction was not recorded as a local connection fact: %+v", events)
	}
}

func TestNATInspectorRecordsICEAndQUICBoundariesWithPredictorAttribution(t *testing.T) {
	_, target := newInteractiveNodeKey(t)
	const sessionID = "4123456789abcdef0123456789abcdef"
	entry := &interactiveSessionEntry{view: invite.InteractiveSession{ID: sessionID, PeerID: target.String(), Direction: "initiator",
		ICEStatus: "nominated · QUIC pending", ICENominated: true, ICEPairLocalType: "host", ICEPairRemoteType: "server-reflexive",
		ICEPairState: "succeeded", ICEPairStatsAvailable: true, ICESelectedCandidateOrigin: "predicted",
		ICESelectedPredictionModel: "combined"}}
	n := &Node{natInspector: newNATInspectorRuntime(), interactiveSessions: map[string]*interactiveSessionEntry{sessionID: entry}}
	if err := n.natInspector.recorder.Start(time.Now()); err != nil {
		t.Fatal(err)
	}
	n.recordInteractiveICEBoundary(sessionID, "ice-nomination", "nominated", nil)
	n.recordInteractiveDialAttempt(sessionID, 4, "direct", "simultaneous", "quic-v1", "connected", 17*time.Millisecond, nil)
	events := n.NATDiagnosticEvents()
	if len(events) != 2 || events[0].Component != "ice" || events[0].Outcome != "nominated" ||
		events[0].Attributes["ice_nominated"] != true || events[0].Attributes["predictor_model"] != "combined_portfolio" ||
		events[1].Component != "invite" || events[1].Attributes["path"] != "direct" ||
		events[1].Attributes["transport"] != "quic-v1" || events[1].Attributes["dial_mode"] != "simultaneous" ||
		events[1].Outcome != "connected" || events[1].Attributes["predictor_model"] != "combined_portfolio" {
		t.Fatalf("ICE nomination, actual QUIC path attempt, or predictor attribution was lost: %+v", events)
	}
}

func TestNATInspectorRecordsSanitizedSignedCapabilityProfiles(t *testing.T) {
	_, target := newInteractiveNodeKey(t)
	const sessionID = "5123456789abcdef0123456789abcdef"
	entry := &interactiveSessionEntry{view: invite.InteractiveSession{ID: sessionID, PeerID: target.String(), Direction: "initiator"}}
	n := &Node{natInspector: newNATInspectorRuntime(), interactiveSessions: map[string]*interactiveSessionEntry{sessionID: entry}}
	if err := n.natInspector.recorder.Start(time.Now()); err != nil {
		t.Fatal(err)
	}
	profile := invite.ConnectivityProfileV61{OwnerNetworkGeneration: 9, OwnerSocketGeneration: 2,
		Capabilities: []string{"quic", "predictor-n-plus-one"}, EnabledCapabilities: []string{"quic"}, AvailableCapabilities: []string{"quic"}}
	n.recordInteractiveV7Capabilities(sessionID, "local", profile)
	profile.AvailableCapabilities = nil
	n.recordInteractiveV7Capabilities(sessionID, "remote", profile)
	events := n.NATDiagnosticEvents()
	if len(events) != 4 {
		t.Fatalf("expected bounded local/remote capability facts for two supported capabilities: %+v", events)
	}
	var localQUIC, remoteQUIC natinspector.Event
	for _, event := range events {
		if event.Attributes["capability"] == "quic" {
			if event.Attributes["actor"] == "local" {
				localQUIC = event
			} else {
				remoteQUIC = event
			}
		}
	}
	if localQUIC.Component != "capability" || localQUIC.Attributes["capability_supported"] != true ||
		localQUIC.Attributes["capability_enabled"] != true || localQUIC.Attributes["capability_available"] != true ||
		remoteQUIC.Component != "capability" || remoteQUIC.Attributes["capability_supported"] != true ||
		remoteQUIC.Attributes["capability_enabled"] != true || remoteQUIC.Attributes["capability_available"] != false {
		t.Fatalf("signed profile capability state was not split by participant: %+v", events)
	}
	encoded, err := json.Marshal(events)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(encoded), target.String()) || strings.Contains(string(encoded), "203.0.113.") || strings.Contains(string(encoded), "quic://") {
		t.Fatalf("capability event serialization leaked peer identity or endpoint: %s", encoded)
	}
}

func TestNATInspectorRecordsSignedRelayCandidateBoundariesWithoutEndpoints(t *testing.T) {
	_, target := newInteractiveNodeKey(t)
	const sessionID = "6123456789abcdef0123456789abcdef"
	entry := &interactiveSessionEntry{view: invite.InteractiveSession{ID: sessionID, PeerID: target.String(), Direction: "responder"}}
	n := &Node{natInspector: newNATInspectorRuntime(), interactiveSessions: map[string]*interactiveSessionEntry{sessionID: entry}}
	if err := n.natInspector.recorder.Start(time.Now()); err != nil {
		t.Fatal(err)
	}
	state := invite.InteractiveCandidateStateV3{PeerID: target.String(), NetworkGeneration: 7, Revision: 2,
		Candidates: []invite.InteractiveCandidateV3{
			{ObservationID: "fresh-private-observation-id", Multiaddr: "/ip4/203.0.113.10/tcp/4001/p2p/peer-secret/p2p-circuit/p2p/target-secret",
				Transport: "relay-v2", Source: "relay-reservation", Claim: "active-relay-unverified"},
			{ObservationID: "expired-private-observation-id", Multiaddr: "/ip4/203.0.113.11/tcp/4001/p2p/peer-secret/p2p-circuit/p2p/target-secret",
				Transport: "relay-v2", Source: "relay-reservation", Claim: "active-relay-unverified"},
		}}
	n.recordInteractiveV7RelayCandidateSnapshot(sessionID, "invite-signed", "local", state, nil, "signed")
	n.recordInteractiveV7RelayCandidateSnapshot(sessionID, "remote-accepted", "remote", state,
		map[string]time.Duration{"fresh-private-observation-id": time.Second}, "accepted")
	n.recordRelayCandidateSourceDiagnostic("relay-candidate-offered", target, "candidate sent to libp2p AutoRelay; protocol check and reservation are owned by libp2p")
	events := n.NATDiagnosticEvents()
	if len(events) != 3 {
		t.Fatalf("signed candidate/source boundaries = %d events, want three: %+v", len(events), events)
	}
	if events[0].Type != "relay-candidate-invite-signed" || events[0].Attributes["candidates"] != 2 ||
		events[1].Type != "relay-candidate-remote-accepted" || events[1].Attributes["candidates"] != 1 ||
		events[2].Type != "autorelay-candidate-source" || events[2].Outcome != "offered" ||
		events[2].ReasonCode != "offered-to-libp2p" {
		t.Fatalf("candidate signature/freshness/source evidence is incorrect: %+v", events)
	}
	encoded, err := json.Marshal(events)
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{target.String(), "203.0.113.10", "203.0.113.11", "peer-secret", "target-secret",
		"fresh-private-observation-id", "expired-private-observation-id"} {
		if strings.Contains(string(encoded), secret) {
			t.Fatalf("Relay candidate diagnostics leaked %q: %s", secret, encoded)
		}
	}
}

func TestNATInspectorRecordsPlannerOrderAndConservativeSkipReasons(t *testing.T) {
	_, target := newInteractiveNodeKey(t)
	const sessionID = "1123456789abcdef0123456789abcdef"
	entry := &interactiveSessionEntry{view: invite.InteractiveSession{ID: sessionID, PeerID: target.String(), Direction: "initiator"}}
	n := &Node{natInspector: newNATInspectorRuntime(), interactiveSessions: map[string]*interactiveSessionEntry{sessionID: entry}}
	if err := n.natInspector.recorder.Start(time.Now()); err != nil {
		t.Fatal(err)
	}
	plan := []connectivityStrategy{strategyInteractiveDirect, strategyInteractiveRelay}
	n.recordInteractiveGenesisPlan(sessionID, plan, 1, 0, "capability-disabled", 1, 0, 0, "capability-disabled")
	events := n.NATDiagnosticEvents()
	if len(events) != 7 || events[0].Type != "strategy-stage-scheduled" || events[0].Attributes["strategy"] != "direct" || events[0].Attributes["strategy_index"] != 0 ||
		events[1].Type != "strategy-stage-scheduled" || events[1].Attributes["strategy"] != "relay" || events[1].Attributes["strategy_index"] != 1 ||
		events[2].Type != "strategy-stage-skipped" || events[2].Attributes["strategy"] != "ice" || events[2].ReasonCode != "capability-disabled" || events[2].Attributes["strategy_index"] != nil ||
		events[3].Type != "strategy-stage-skipped" || events[3].Attributes["strategy"] != "predicted-direct" || events[3].ReasonCode != "capability-disabled" ||
		events[5].Attributes["strategy"] != "coordination" || events[5].ReasonCode != "missing-candidate" ||
		events[6].Attributes["strategy"] != "direct-retry" || events[6].ReasonCode != "unknown" {
		t.Fatalf("planner diagnostic order or conservative skips are incorrect: %+v", events)
	}
}

func TestNATInspectorCandidateSummaryKeepsRemoteGenerationSeparate(t *testing.T) {
	candidates := []InteractiveCandidateDiagnostic{
		{Side: "local", NetworkGeneration: 4, SocketGeneration: 2, Freshness: "fresh"},
		{Side: "remote", NetworkGeneration: 91, SocketGeneration: 7, Freshness: "fresh"},
		{Side: "local", NetworkGeneration: 3, SocketGeneration: 2, Freshness: "fresh"},
		{Side: "local", NetworkGeneration: 4, SocketGeneration: 8, Freshness: "fresh"},
		{Side: "remote", NetworkGeneration: 91, Freshness: "expired"},
		{Side: "remote", Freshness: "unknown"},
	}
	state := summarizeInspectorCandidates(candidates, 4, map[string]uint64{"udp-a": 2}, time.Now())
	if state.FreshLocal != 1 || state.FreshRemote != 1 || state.NetworkGenerationMismatch != 1 ||
		state.SocketGenerationMismatch != 1 || state.Expired != 1 || state.UnknownFreshness != 1 {
		t.Fatalf("candidate freshness/generation summary is wrong: %+v", state)
	}
}

type natInspectorTestHost struct {
	libhost.Host
	id peer.ID
}

func (h natInspectorTestHost) ID() peer.ID { return h.id }

func TestNATInspectorReadsSignedV7RevisionCandidateFreshnessFromMonotonicDeadlines(t *testing.T) {
	_, localID := newInteractiveNodeKey(t)
	_, remoteID := newInteractiveNodeKey(t)
	source := networkclock.NewManualSource(time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC))
	const sessionID = "00112233445566778899aabbccddeeff"
	const localObservation = "10112233445566778899aabbccddeeff"
	const remoteObservation = "20112233445566778899aabbccddeeff"
	entry := &interactiveSessionEntry{view: invite.InteractiveSession{ID: sessionID, PeerID: remoteID.String(), Direction: "initiator"},
		v4: &interactiveV4Session{candidateOverrides: map[string]invite.InteractiveCandidateStateV3{
			localID.String():  {PeerID: localID.String(), NetworkGeneration: 4, Candidates: []invite.InteractiveCandidateV3{{ObservationID: localObservation, Multiaddr: "/ip4/192.0.2.1/udp/40000/quic-v1", Transport: "quic-v1", NetworkGeneration: 4, SocketGeneration: 2}}},
			remoteID.String(): {PeerID: remoteID.String(), NetworkGeneration: 91, Candidates: []invite.InteractiveCandidateV3{{ObservationID: remoteObservation, Multiaddr: "/ip4/198.51.100.1/udp/41000/quic-v1", Transport: "quic-v1", NetworkGeneration: 91, SocketGeneration: 7}}},
		}},
		candidateExpiryElapsed: map[string]time.Duration{
			interactiveV4CandidateDeadlineKey(localID.String(), localObservation):   10 * time.Second,
			interactiveV4CandidateDeadlineKey(remoteID.String(), remoteObservation): 5 * time.Second,
		},
		v5: &interactiveV5Session{inviteV6Protocol: invite.InteractiveSessionV7ProtocolID, v7LocalRevision: 3, v7RemoteRevision: 8}}
	n := &Node{host: natInspectorTestHost{id: localID}, clock: networkclock.NewMonitor(source), interactiveSessions: map[string]*interactiveSessionEntry{sessionID: entry}}
	read := func() []InteractiveCandidateDiagnostic { return n.InteractiveCandidateSnapshot(source.WallNow()) }
	initial := read()
	if len(initial) != 2 || initial[0].Freshness != "fresh" || initial[1].Freshness != "fresh" {
		t.Fatalf("signed v7 revisions were omitted or not fresh: %+v", initial)
	}
	for _, candidate := range initial {
		if candidate.FreshnessSource != "local-monotonic-deadline" || candidate.Sequence == 0 {
			t.Fatalf("candidate freshness lost its local monotonic source or revision: %+v", candidate)
		}
		if candidate.Side == "remote" && candidate.NetworkGeneration == 91 && candidate.Sequence != 8 {
			t.Fatalf("remote revision/generation was rebound to local state: %+v", candidate)
		}
		if candidate.Side == "local" && candidate.NetworkGeneration == 4 && candidate.Sequence != 3 {
			t.Fatalf("local revision attribution is wrong: %+v", candidate)
		}
	}
	source.Advance(6 * time.Second)
	after := read()
	for _, candidate := range after {
		want := "expired"
		if candidate.Side == "local" {
			want = "fresh"
		}
		if candidate.Freshness != want {
			t.Fatalf("candidate freshness changed outside its signed monotonic deadline: want %s, got %+v", want, candidate)
		}
	}
}
