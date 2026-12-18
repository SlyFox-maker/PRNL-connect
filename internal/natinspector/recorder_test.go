package natinspector

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/libp2p/go-libp2p/core/peer"
)

func TestRecorderIsOptInBoundedAndPseudonymizesBeforeRetention(t *testing.T) {
	r := NewRecorder()
	base := time.Now()
	r.Record(Observation{SessionID: "invite-session-secret", PeerID: "12D3KooW-private-peer", Component: "invite", Type: "proof-completed", Outcome: "succeeded"}, base)
	if got := r.Status(base); got.EventCount != 0 || got.Enabled {
		t.Fatalf("disabled recorder retained an event: %+v", got)
	}
	if err := r.Start(base); err != nil {
		t.Fatal(err)
	}
	input := Observation{SessionID: "invite-session-secret", PeerID: "12D3KooW-private-peer", Component: "invite", Type: "proof-completed",
		InviteRole: "invite-creator", Direction: "outbound", Path: "direct", Transport: "quic-v1", Strategy: "evm",
		Outcome: "succeeded", ReasonCode: "unknown", ProofState: "verified", Authorization: "confirmed",
		NetworkGeneration: 4, SocketGeneration: 9, Attempts: 2, Candidates: 3}
	r.Record(input, base.Add(time.Second))
	got := r.Events()
	if len(got) != 1 || !strings.HasPrefix(got[0].Session, "session-") || !strings.HasPrefix(got[0].Peer, "peer-") {
		t.Fatalf("expected scoped pseudonyms: %+v", got)
	}
	encoded, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{"invite-session-secret", "12D3KooW-private-peer", "203.0.113.10", "password", "prnlconnect://"} {
		if bytes.Contains(encoded, []byte(secret)) {
			t.Fatalf("retained event leaked %q: %s", secret, encoded)
		}
	}
	if got[0].ElapsedMillis != 1000 || got[0].Attributes["transport"] != "quic-v1" {
		t.Fatalf("monotonic timeline or transport missing: %+v", got[0])
	}
	for i := 0; i < MaxEvents+1; i++ {
		r.Record(Observation{Component: "core", Type: "observed", Outcome: "observed"}, base.Add(2*time.Second+time.Duration(i)*time.Millisecond))
	}
	status := r.Status(base.Add(4 * time.Second))
	if status.EventCount != MaxEvents || status.DroppedEvents == 0 || status.ByteCount > MaxEventBytes {
		t.Fatalf("recorder limits were not enforced: %+v", status)
	}
	byteBound := NewRecorder()
	if err := byteBound.Start(base); err != nil {
		t.Fatal(err)
	}
	byteBound.mu.Lock()
	byteBound.bytes = MaxEventBytes
	byteBound.mu.Unlock()
	byteBound.Record(Observation{Component: "core", Type: "overflow", Outcome: "observed"}, base.Add(5*time.Second))
	if byteBound.Status(base.Add(5*time.Second)).DroppedEvents == 0 {
		t.Fatal("byte-bound overflow was not counted")
	}
	stopped := r.Stop()
	if stopped.Enabled {
		t.Fatalf("recording remained enabled after stop: %+v", stopped)
	}
}

func TestRecorderAutoStopsAtRetentionBound(t *testing.T) {
	r := NewRecorder()
	started := time.Now()
	if err := r.Start(started); err != nil {
		t.Fatal(err)
	}
	r.Record(Observation{Component: "core", Type: "retained", Outcome: "observed"}, started.Add(time.Second))
	status := r.Status(started.Add(MaxRecordAge))
	if status.Enabled || status.EventCount != 0 || status.ByteCount != 0 {
		t.Fatalf("recording exceeded retention bound: %+v", status)
	}
	if got := r.Events(); len(got) != 0 {
		t.Fatalf("expired diagnostics remained retained in memory: %+v", got)
	}
	r.Record(Observation{Component: "core", Type: "too-late", Outcome: "observed"}, started.Add(MaxRecordAge+time.Second))
	if got := r.Status(started.Add(MaxRecordAge + time.Second)); got.EventCount != 0 || got.DroppedEvents != 0 {
		t.Fatalf("post-retention event was retained or counted as overflow: %+v", got)
	}
}

func TestRecorderKeepsICEGatherMetricsOptInBoundedAndSanitized(t *testing.T) {
	r := NewRecorder()
	started := time.Now()
	input := Observation{SessionID: "ice-session-private", PeerID: "12D3KooW-private-peer", Component: "ice", Type: "candidate-gathering",
		Outcome: "candidate-filtered", ReasonCode: "endpoint-mismatch-rejected", NetworkGeneration: 17, SocketGeneration: 1,
		ICEGatherMetricsKnown: true, ICEGatheredCandidates: 100, ICEHostCandidates: 2, ICEServerReflexiveCandidates: 3,
		ICEEndpointMatches: 0, ICEEndpointMismatches: 5, ICEPolicyRejections: 80,
		ICEParseRejections: 1, ICETransportRejections: 2, ICEComponentRejections: 3,
		ICETypeRejections: 40, ICESourceRejections: 5, ICEAddressRejections: 6,
		ICESnapshotCandidateAdditions:    1,
		ICECandidateFreshnessRemainingMS: 42123}
	r.Record(input, started)
	if status := r.Status(started); status.EventCount != 0 || status.Enabled {
		t.Fatalf("ICE gather details were retained while recording was disabled: %+v", status)
	}
	if err := r.Start(started); err != nil {
		t.Fatal(err)
	}
	r.Record(input, started.Add(time.Second))
	events := r.Events()
	if len(events) != 1 {
		t.Fatalf("enabled recorder retained %d ICE gather events, want one", len(events))
	}
	attrs := events[0].Attributes
	if attrs["ice_gathered_candidates"] != 16 || attrs["ice_host_candidates"] != 2 || attrs["ice_srflx_candidates"] != 3 ||
		attrs["ice_endpoint_mismatches"] != 5 || attrs["ice_policy_rejections"] != 16 || attrs["ice_snapshot_candidate_additions"] != 1 ||
		attrs["ice_parse_rejections"] != 1 || attrs["ice_transport_rejections"] != 2 || attrs["ice_component_rejections"] != 3 ||
		attrs["ice_type_rejections"] != 16 || attrs["ice_source_rejections"] != 5 || attrs["ice_address_rejections"] != 6 ||
		attrs["ice_candidate_freshness_remaining_ms"] != int64(42123) || attrs["network_generation"] != uint64(17) {
		t.Fatalf("ICE gather metrics were missing, unbounded, or changed type: %+v", attrs)
	}
	encoded, err := json.Marshal(events)
	if err != nil {
		t.Fatal(err)
	}
	for _, forbidden := range []string{"ice-session-private", "12D3KooW-private-peer", "10.0.0.1", "203.0.113.1", "invite-token"} {
		if bytes.Contains(encoded, []byte(forbidden)) {
			t.Fatalf("ICE gather metrics leaked %q: %s", forbidden, encoded)
		}
	}
}

func TestRecorderKeepsRelayCollectionCountsBoundedAndSanitized(t *testing.T) {
	r := NewRecorder()
	started := time.Now()
	input := Observation{Component: "invite", Type: "relay-candidate-collection", CandidateOrigin: "relay-reservation",
		Outcome: "unavailable", ReasonCode: "endpoint-policy-rejected", Candidates: 0,
		RelayCandidateMetricsKnown: true, RelayAddressesAdvertised: 48,
		RelayReservationsConfirmed: 47, RelayEndpointsPolicyAccepted: 35}
	if err := r.Start(started); err != nil {
		t.Fatal(err)
	}
	r.Record(input, started)
	events := r.Events()
	if len(events) != 1 || events[0].Attributes["relay_addresses_advertised"] != 16 ||
		events[0].Attributes["relay_reservations_confirmed"] != 16 ||
		events[0].Attributes["relay_endpoints_policy_accepted"] != 16 ||
		events[0].ReasonCode != "endpoint-policy-rejected" {
		t.Fatalf("Relay collection counts were not bounded or retained: %+v", events)
	}
	encoded, err := json.Marshal(events)
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{"203.0.113.", "12D3KooW", "p2p-circuit", "prnlconnect://"} {
		if bytes.Contains(encoded, []byte(secret)) {
			t.Fatalf("Relay collection diagnostics leaked %q: %s", secret, encoded)
		}
	}
}

func TestRecorderConcurrentCollectionIsBounded(t *testing.T) {
	r := NewRecorder()
	if err := r.Start(time.Now()); err != nil {
		t.Fatal(err)
	}
	var group sync.WaitGroup
	for worker := 0; worker < 16; worker++ {
		group.Add(1)
		go func() {
			defer group.Done()
			for i := 0; i < 100; i++ {
				r.Record(Observation{Component: "recovery", Type: "attempt", Outcome: "started", Attempts: i}, time.Now())
			}
		}()
	}
	group.Wait()
	status := r.Status(time.Now())
	if status.EventCount > MaxEvents || status.ByteCount > MaxEventBytes || status.EventCount+int(status.DroppedEvents) != 1600 {
		t.Fatalf("concurrent collector violated its bounds/accounting: %+v", status)
	}
}

func TestBundleExportAndOfflineAnalysis(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nat.zip")
	events := []Event{{SchemaVersion: SchemaVersion, Sequence: 1, ElapsedMillis: 5, Session: "session-0123456789abcdef", Peer: "peer-0123456789abcdef",
		Component: "invite", Type: "transport-connected", Outcome: "succeeded", ReasonCode: "unknown", Confidence: "observed",
		Attributes: map[string]any{"transport": "quic-v1", "path": "direct", "connectivity_phase": "fast-path"}},
		{SchemaVersion: SchemaVersion, Sequence: 2, ElapsedMillis: 12, Session: "session-0123456789abcdef",
			Component: "planner", Type: "strategy-stage-started", Outcome: "started", ReasonCode: "unknown", Confidence: "observed",
			Attributes: map[string]any{"strategy": "ice", "strategy_index": 0}},
		{SchemaVersion: SchemaVersion, Sequence: 3, ElapsedMillis: 22, Session: "session-0123456789abcdef",
			Component: "planner", Type: "strategy-stage-finished", Outcome: "failed", ReasonCode: "unknown", Confidence: "observed",
			Attributes: map[string]any{"strategy": "ice", "strategy_index": 0}},
		{SchemaVersion: SchemaVersion, Sequence: 4, ElapsedMillis: 25, Session: "session-0123456789abcdef",
			Component: "invite", Type: "proof-verified", Outcome: "succeeded", ReasonCode: "unknown", Confidence: "observed",
			Attributes: map[string]any{"connectivity_phase": "interactive-fallback"}}}
	summary := testSummary()
	if err := WriteBundle(path, Manifest{BuildRevision: "abcdef"}, summary, events); err != nil {
		t.Fatal(err)
	}
	if err := WriteBundle(path, Manifest{}, summary, events); err == nil {
		t.Fatal("export overwrote an existing bundle")
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm()&0077 != 0 {
		t.Fatalf("bundle permissions are broader than owner-only: %o", info.Mode().Perm())
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	analysis, err := AnalyzeBundle(data)
	if err != nil {
		t.Fatal(err)
	}
	if analysis.EventCount != 4 || analysis.SessionCount != 1 || analysis.Sessions[0].FirstBoundary != "invite:transport-connected:succeeded" || analysis.Sessions[0].LastBoundary != "invite:proof-verified:succeeded" {
		t.Fatalf("unexpected bounded offline analysis: %+v", analysis)
	}
	if strings.Join(analysis.Sessions[0].ConnectivityPhases, ",") != "fast-path,interactive-fallback" {
		t.Fatalf("analyzer did not distinguish observed Fast Path and Interactive Fallback: %+v", analysis.Sessions[0])
	}
	if len(analysis.Strategies) != 1 || analysis.Strategies[0].Name != "ice" || analysis.Strategies[0].Started != 1 ||
		analysis.Strategies[0].Finished != 1 || analysis.Strategies[0].Outcomes["failed"] != 1 {
		t.Fatalf("strategy stage attribution was not summarized: %+v", analysis.Strategies)
	}
	if len(analysis.Gaps) == 0 || !strings.Contains(strings.Join(analysis.Gaps, " "), "absence of an event") {
		t.Fatalf("analyzer inferred completeness from absent planner events: %+v", analysis.Gaps)
	}
	if strings.Contains(string(data), "203.0.113.") || strings.Contains(string(data), "12D3Koo") || strings.Contains(string(data), "prnlconnect://") {
		t.Fatalf("bundle contains forbidden network/user identifiers")
	}
}

func TestAnalyzerRejectsTraversalMalformedAndOversizedBundles(t *testing.T) {
	var archive bytes.Buffer
	writer := zip.NewWriter(&archive)
	entry, err := writer.Create("../escape.txt")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = entry.Write([]byte("no execution"))
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := AnalyzeBundle(archive.Bytes()); err == nil {
		t.Fatal("archive path traversal was accepted")
	}
	if _, err := AnalyzeBundle([]byte("not a zip")); err == nil {
		t.Fatal("malformed archive was accepted")
	}
	if _, err := AnalyzeBundle(make([]byte, MaxBundleBytes+1)); err == nil {
		t.Fatal("oversized archive was accepted")
	}
}

func TestAnalyzerSummarizesScheduledAndSkippedStrategies(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nat-plan.zip")
	events := []Event{
		{SchemaVersion: SchemaVersion, Sequence: 1, ElapsedMillis: 1, Session: "session-0123456789abcdef", Component: "planner",
			Type: "strategy-stage-scheduled", Outcome: "scheduled", ReasonCode: "unknown", Confidence: "observed-planner-inputs",
			Attributes: map[string]any{"strategy": "ice", "strategy_index": 0}},
		{SchemaVersion: SchemaVersion, Sequence: 2, ElapsedMillis: 2, Session: "session-0123456789abcdef", Component: "planner",
			Type: "strategy-stage-skipped", Outcome: "skipped", ReasonCode: "relay-unavailable", Confidence: "observed-planner-inputs",
			Attributes: map[string]any{"strategy": "relay", "strategy_index": 5}},
		{SchemaVersion: SchemaVersion, Sequence: 3, ElapsedMillis: 3, Session: "session-0123456789abcdef", Component: "predictor",
			Type: "candidate-generated", Outcome: "generated", ReasonCode: "unknown", Confidence: "unverified-hypothesis",
			Attributes: map[string]any{"predictor_model": "evm", "prediction_index": 0, "candidate_origin": "predicted-unverified"}},
	}
	if err := WriteBundle(path, Manifest{}, testSummary(), events); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	analysis, err := AnalyzeBundle(data)
	if err != nil {
		t.Fatal(err)
	}
	byName := make(map[string]StrategyAnalysis)
	for _, strategy := range analysis.Strategies {
		byName[strategy.Name] = strategy
	}
	if byName["ice"].Scheduled != 1 || byName["ice"].Started != 0 ||
		byName["relay"].Skipped != 1 || byName["relay"].SkipReasons["relay-unavailable"] != 1 {
		t.Fatalf("analyzer lost planner schedule/skip evidence: %+v", byName)
	}
	if len(analysis.Predictors) != 1 || analysis.Predictors[0].Model != "evm" || analysis.Predictors[0].Generated != 1 {
		t.Fatalf("analyzer lost model-level candidate generation evidence: %+v", analysis.Predictors)
	}
}

func TestAnalyzerSeparatesPredictorEvaluationsFromSerializedSources(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nat-predictors.zip")
	session := "session-0123456789abcdef"
	events := []Event{
		{SchemaVersion: SchemaVersion, Sequence: 1, ElapsedMillis: 1, Session: session, Component: "predictor", Type: "model-evaluated",
			Outcome: "candidate-selected", ReasonCode: "unknown", Confidence: "model-evaluation",
			Attributes: map[string]any{"predictor_model": "evm", "candidate_index": 0}},
		{SchemaVersion: SchemaVersion, Sequence: 2, ElapsedMillis: 2, Session: session, Component: "predictor", Type: "model-evaluated",
			Outcome: "candidate-deduplicated", ReasonCode: "unknown", Confidence: "model-evaluation",
			Attributes: map[string]any{"predictor_model": "n_plus_1", "candidate_index": 0}},
		{SchemaVersion: SchemaVersion, Sequence: 3, ElapsedMillis: 3, Session: session, Component: "predictor", Type: "model-evaluated",
			Outcome: "no-hypothesis", ReasonCode: "insufficient-evidence", Confidence: "model-evaluation",
			Attributes: map[string]any{"predictor_model": "psm"}},
		{SchemaVersion: SchemaVersion, Sequence: 4, ElapsedMillis: 4, Session: session, Component: "predictor", Type: "candidate-generated",
			Outcome: "generated", ReasonCode: "unknown", Confidence: "unverified-hypothesis",
			Attributes: map[string]any{"predictor_model": "evm", "prediction_index": 0, "candidate_origin": "predicted-unverified"}},
		{SchemaVersion: SchemaVersion, Sequence: 5, ElapsedMillis: 5, Session: session, Component: "capability", Type: "signed-profile-state",
			Outcome: "observed", ReasonCode: "unknown", Confidence: "validated-signed-profile",
			Attributes: map[string]any{"actor": "local", "capability": "quic", "capability_supported": true,
				"capability_enabled": true, "capability_available": true}},
		{SchemaVersion: SchemaVersion, Sequence: 6, ElapsedMillis: 6, Session: session, Component: "capability", Type: "signed-profile-state",
			Outcome: "observed", ReasonCode: "unknown", Confidence: "validated-signed-profile",
			Attributes: map[string]any{"actor": "remote", "capability": "quic", "capability_supported": true,
				"capability_enabled": true, "capability_available": false}},
	}
	if err := WriteBundle(path, Manifest{}, testSummary(), events); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	analysis, err := AnalyzeBundle(data)
	if err != nil {
		t.Fatal(err)
	}
	byModel := make(map[string]PredictorAnalysis, len(analysis.Predictors))
	for _, predictor := range analysis.Predictors {
		byModel[predictor.Model] = predictor
	}
	if byModel["evm"].Evaluated != 1 || byModel["evm"].Generated != 1 ||
		byModel["n_plus_1"].Outcomes["candidate-deduplicated"] != 1 ||
		byModel["psm"].Reasons["insufficient-evidence"] != 1 {
		t.Fatalf("model evaluation and generation evidence were conflated: %+v", byModel)
	}
	if len(analysis.PredictionCandidates) != 1 {
		t.Fatalf("expected one grouped signed candidate: %+v", analysis.PredictionCandidates)
	}
	group := analysis.PredictionCandidates[0]
	if group.Session != session || group.Index != 0 || strings.Join(group.EvaluatedModels, ",") != "evm,n_plus_1" ||
		strings.Join(group.SerializedModels, ",") != "evm" {
		t.Fatalf("candidate source set was not preserved independently of serialization: %+v", group)
	}
	var quic CapabilityAnalysis
	for _, capability := range analysis.Capabilities {
		if capability.Name == "quic" {
			quic = capability
		}
	}
	if quic.Name != "quic" || quic.LocalAdvertised != 1 || quic.LocalEnabledSnapshots != 1 || quic.LocalAvailableSnapshots != 1 ||
		quic.RemoteAdvertised != 1 || quic.RemoteEnabledSnapshots != 1 || quic.RemoteAvailableSnapshots != 0 {
		t.Fatalf("signed local and remote capability states were conflated: %+v", analysis.Capabilities)
	}
}

func TestAnalyzerSeparatesAuthenticatedTransportAndLocalProofReceiptState(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nat-proof.zip")
	session := "session-0123456789abcdef"
	events := []Event{
		{SchemaVersion: SchemaVersion, Sequence: 1, ElapsedMillis: 1, Session: session, Component: "transport",
			Type: "connection-path-observed", Outcome: "observed", ReasonCode: "unknown", Confidence: "libp2p-peer-authenticated",
			Attributes: map[string]any{"invite_role": "invite-recipient", "direction": "inbound", "dial_initiator": "remote", "path": "direct", "transport": "quic-v1"}},
		{SchemaVersion: SchemaVersion, Sequence: 2, ElapsedMillis: 2, Session: session, Component: "invite",
			Type: "interactive-v4-proof-response-written", Outcome: "succeeded", ReasonCode: "unknown", Confidence: "unknown",
			Attributes: map[string]any{"proof_state": "response-sent-peer-receipt-unknown", "authorization": "confirmed", "connectivity_phase": "fast-path"}},
	}
	if err := WriteBundle(path, Manifest{}, testSummary(), events); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	analysis, err := AnalyzeBundle(data)
	if err != nil {
		t.Fatal(err)
	}
	if len(analysis.Sessions) != 1 {
		t.Fatalf("session correlation was lost: %+v", analysis)
	}
	got := analysis.Sessions[0]
	if got.LastConfirmedBoundary != "proof-response-written-locally-remote-receipt-unknown" ||
		got.LastProofState != "response-sent-peer-receipt-unknown" || got.LastAuthorizationState != "confirmed" ||
		strings.Join(got.Directions, ",") != "inbound" || strings.Join(got.DialInitiators, ",") != "remote" || strings.Join(got.Paths, ",") != "direct" {
		t.Fatalf("analyzer conflated local proof write, remote receipt, authorization, or connection direction: %+v", got)
	}
	if got.LastConfirmedBoundary == "invite-proof-verified-locally" {
		t.Fatal("local proof response write was misreported as verified by the remote peer")
	}
}

func TestBundleWriterRejectsUnredactedOrUnboundedAttributes(t *testing.T) {
	base := Event{SchemaVersion: SchemaVersion, Sequence: 1, ElapsedMillis: 1, Session: "session-0123456789abcdef",
		Component: "planner", Type: "candidate-observed", Outcome: "observed", ReasonCode: "unknown"}
	for name, attributes := range map[string]map[string]any{
		"identity-like-key": {"peer_id": "12D3KooW-private"},
		"path-like-value":   {"strategy": "../private"},
		"oversized-counter": {"network_generation": uint64(1<<63 - 1)},
	} {
		t.Run(name, func(t *testing.T) {
			event := base
			event.Attributes = attributes
			path := filepath.Join(t.TempDir(), "nat.zip")
			if err := WriteBundle(path, Manifest{}, testSummary(), []Event{event}); err == nil {
				t.Fatal("bundle writer accepted a value outside the bounded sanitized schema")
			}
			if _, err := os.Stat(path); !os.IsNotExist(err) {
				t.Fatalf("rejected export left a partial archive: %v", err)
			}
		})
	}
}

func TestBundleSummaryRejectsEndpointAndFreeTextValues(t *testing.T) {
	base := testSummary()
	base.Findings = []Finding{{Name: "hairpin", Status: "observed", Value: "203.0.113.44", Confidence: "observed",
		Provenance: "shared-socket-self-nonce", ReasonCode: "unknown"}}
	path := filepath.Join(t.TempDir(), "unsafe.zip")
	if err := WriteBundle(path, Manifest{}, base, nil); err == nil {
		t.Fatal("bundle writer accepted an endpoint in a typed summary")
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("rejected summary left a bundle: %v", err)
	}
	base = testSummary()
	base.Limitations = []string{"home-directory /home/alice is private"}
	if err := WriteBundle(path, Manifest{}, base, nil); err == nil {
		t.Fatal("bundle writer accepted free text that could disclose a local path")
	}
	base = testSummary()
	base.Findings = []Finding{{Name: "hairpin", Status: "observed", Value: "returned-to-own-socket", Confidence: "observed",
		Provenance: "shared-socket-self-nonce", ReasonCode: "unknown"}}
	if err := WriteBundle(path, Manifest{GeneratedAt: "/home/alice/run"}, base, nil); err == nil {
		t.Fatal("bundle writer accepted a non-timestamp manifest field")
	}
}

func TestRecorderRejectsAddressLikeObservationTokens(t *testing.T) {
	r := NewRecorder()
	started := time.Now()
	if err := r.Start(started); err != nil {
		t.Fatal(err)
	}
	r.Record(Observation{SessionID: "s", PeerID: "p", Component: "transport", Type: "connection-observed",
		Transport: "203.0.113.44", Path: "[2001:db8::1]", Outcome: "observed"}, started.Add(time.Millisecond))
	events := r.Events()
	if len(events) != 1 || events[0].Attributes["transport"] != "unknown" || events[0].Attributes["path"] != "unknown" {
		t.Fatalf("address-like diagnostic values were retained: %+v", events)
	}
}

func TestRecorderRejectsPeerIDShapedAttributeValues(t *testing.T) {
	r := NewRecorder()
	started := time.Now()
	if err := r.Start(started); err != nil {
		t.Fatal(err)
	}
	peerID, err := peer.Decode("12D3KooWQ6zvB9VwD4NnM3Jr1dDgQ6oVGQh39u8A1Uk8mA2RxYxG")
	if err != nil {
		t.Fatalf("test peer ID is invalid: %v", err)
	}
	r.Record(Observation{PeerID: "peer-correlation", Component: "transport", Type: "connection-observed",
		Transport: peerID.String(), Outcome: "observed"}, started.Add(time.Millisecond))
	events := r.Events()
	if len(events) != 1 || events[0].Attributes["transport"] != "unknown" {
		t.Fatalf("peer identity was retained as a diagnostic token: %+v", events)
	}
	encoded, err := json.Marshal(events)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(encoded), peerID.String()) {
		t.Fatalf("recorded event contains a full peer identity: %s", encoded)
	}
}

func testSummary() Summary {
	return Summary{SchemaVersion: SchemaVersion, Mode: "export", State: "complete", Confidence: "low",
		Findings: []Finding{{Name: "hairpin", Status: "unknown", Value: "unknown", Confidence: "unknown",
			Provenance: "unknown", ReasonCode: "insufficient-evidence"}},
		Counts: []NamedCount{}, Capabilities: []CapabilitySummary{}, Limitations: []string{"filtering-unknown"}}
}
