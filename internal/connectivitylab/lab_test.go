package connectivitylab

import (
	"archive/zip"
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/pornaul/pornaul/internal/natinspector"
	"github.com/pornaul/pornaul/internal/node"
)

func TestReportExportIsSanitizedBoundedAndNonOverwriting(t *testing.T) {
	path := filepath.Join(t.TempDir(), "connectivity.zip")
	report := NewReport(time.Now())
	report.Outcome = "completed"
	report.Stages[0].Status = Pass
	report.Stages[0].Summary = "peer 12D3KooWJ5dZ7EwyZ4VQ5WvT7BG8v2PR1XbZgNw4Y9T7Vzv6 /ip4/203.0.113.9/tcp/9000/p2p/QmYwAPJzv5CZsnAzt8auVTL4t5fjKQ4vZf8o7m5n7XnP9x connect://invite/v7/signed-sensitive-token"
	report.Stages[0].Details = []string{"password=private-secret-value"}
	if err := ExportZIP(path, report, []byte("sanitized-recorder")); err != nil {
		t.Fatal(err)
	}
	r, err := zip.OpenReader(path)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if len(r.File) != 2 || r.File[0].Name != "connectivity-report.json" || r.File[1].Name != "nat-inspector.zip" {
		t.Fatalf("unexpected ZIP entries: %+v", r.File)
	}
	file, err := r.File[0].Open()
	if err != nil {
		t.Fatal(err)
	}
	data, err := io.ReadAll(file)
	_ = file.Close()
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{"12D3KooW", "203.0.113.9", "QmYwAPJz", "signed-sensitive-token", "private-secret-value"} {
		if strings.Contains(string(data), secret) {
			t.Fatalf("export leaked %q", secret)
		}
	}
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := ExportZIP(path, report, nil); err == nil {
		t.Fatal("export overwrote an existing file")
	}
	after, err := os.ReadFile(path)
	if err != nil || string(after) != string(before) {
		t.Fatalf("existing export changed after rejected overwrite: err=%v", err)
	}
}

func TestReportExportExplainsMissingRecorderBundle(t *testing.T) {
	path := filepath.Join(t.TempDir(), "without-recorder.zip")
	if err := ExportZIPWithRecorderStatus(path, NewReport(time.Now()), nil, "NAT Inspector recorder export was unavailable."); err != nil {
		t.Fatal(err)
	}
	archive, err := zip.OpenReader(path)
	if err != nil {
		t.Fatal(err)
	}
	defer archive.Close()
	if len(archive.File) != 2 || archive.File[1].Name != "nat-inspector-status.txt" {
		t.Fatalf("missing recorder status entry: %+v", archive.File)
	}
	reader, err := archive.File[1].Open()
	if err != nil {
		t.Fatal(err)
	}
	data, err := io.ReadAll(reader)
	_ = reader.Close()
	if err != nil || !strings.Contains(string(data), "recorder export was unavailable") {
		t.Fatalf("missing recorder reason: %q err=%v", data, err)
	}
}

func TestCanceledRunMarksPartialAndDoesNotStartNetworkWorkers(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	report := Run(ctx, nil, nil, nil)
	if report.Outcome != "PARTIAL · CANCELED" || report.FinishedAt.IsZero() {
		t.Fatalf("canceled report = %+v", report)
	}
	for _, stage := range report.Stages {
		if stage.Status == Pending || stage.Status == Running {
			t.Fatalf("canceled report left stage %q unfinished: %s", stage.ID, stage.Status)
		}
	}
}

func TestFullTestWaitsForItsOwnBoundedHairpinCheck(t *testing.T) {
	checkStarted := time.Now()
	before := hairpinTestSnapshot(7, node.NATDiscoveryFact{Status: "unknown", NetworkGeneration: 7}, false)
	checkingFact := node.NATDiscoveryFact{Status: "checking", Confidence: "pending", Provenance: "shared-socket-self-nonce",
		ObservedAt: checkStarted, NetworkGeneration: 7, SocketGeneration: 3}
	terminalFact := checkingFact
	terminalFact.Status, terminalFact.Confidence, terminalFact.Value = "observed", "packet-returned", "returned-to-own-socket"
	checking := hairpinTestSnapshot(7, checkingFact, true)
	terminal := hairpinTestSnapshot(7, terminalFact, true)
	readStarted := time.Now()
	fact, owned, finished, waited := awaitFullTestHairpinResult(context.Background(), true, before, func() node.Snapshot {
		if time.Since(readStarted) < 70*time.Millisecond {
			return checking
		}
		return terminal
	}, 250*time.Millisecond, nil)
	if !owned || !finished || fact.Status != "observed" || waited < 50*time.Millisecond {
		t.Fatalf("hairpin result = %+v owned=%t finished=%t waited=%s", fact, owned, finished, waited)
	}
}

func TestFullTestDoesNotWaitForPreexistingHairpinCheck(t *testing.T) {
	checked := time.Now().Add(-time.Second)
	prior := node.NATDiscoveryFact{Status: "checking", Confidence: "pending", Provenance: "shared-socket-self-nonce",
		ObservedAt: checked, NetworkGeneration: 7, SocketGeneration: 3}
	priorSnapshot := hairpinTestSnapshot(7, prior, true)
	calls := 0
	fact, owned, finished, waited := awaitFullTestHairpinResult(context.Background(), true, priorSnapshot, func() node.Snapshot {
		calls++
		return priorSnapshot
	}, 250*time.Millisecond, nil)
	if owned || !finished || waited != 0 || calls != 1 || fact.Status != "checking" {
		t.Fatalf("preexisting check was treated as test-owned: fact=%+v owned=%t finished=%t waited=%s reads=%d", fact, owned, finished, waited, calls)
	}
}

func TestFullTestHairpinWaitIsBounded(t *testing.T) {
	checked := time.Now()
	before := hairpinTestSnapshot(7, node.NATDiscoveryFact{Status: "unknown", NetworkGeneration: 7}, false)
	checking := node.NATDiscoveryFact{Status: "checking", Confidence: "pending", Provenance: "shared-socket-self-nonce",
		ObservedAt: checked, NetworkGeneration: 7, SocketGeneration: 3}
	checkingSnapshot := hairpinTestSnapshot(7, checking, true)
	fact, owned, finished, waited := awaitFullTestHairpinResult(context.Background(), true, before,
		func() node.Snapshot { return checkingSnapshot }, 40*time.Millisecond, nil)
	if !owned || finished || fact.Status != "checking" || waited < 30*time.Millisecond || waited > 150*time.Millisecond {
		t.Fatalf("still-running check result=%+v owned=%t finished=%t waited=%s", fact, owned, finished, waited)
	}
}

func TestFullTestRecognizesHairpinCheckCompletedBeforeSnapshot(t *testing.T) {
	checked := time.Now()
	before := hairpinTestSnapshot(7, node.NATDiscoveryFact{Status: "unknown", NetworkGeneration: 7}, false)
	terminal := node.NATDiscoveryFact{Status: "observed", Confidence: "packet-returned", Provenance: "shared-socket-self-nonce",
		Value: "returned-to-own-socket", ObservedAt: checked, NetworkGeneration: 7, SocketGeneration: 3}
	fact, owned, finished, waited := awaitFullTestHairpinResult(context.Background(), true, before,
		func() node.Snapshot { return hairpinTestSnapshot(7, terminal, true) }, 40*time.Millisecond, nil)
	if !owned || !finished || fact.Status != "observed" || waited != 0 {
		t.Fatalf("completed hairpin result = %+v owned=%t finished=%t waited=%s", fact, owned, finished, waited)
	}
}

func TestFullTestDoesNotWaitForAnotherInspectorsHairpinCheck(t *testing.T) {
	checked := time.Now()
	fact := node.NATDiscoveryFact{Status: "checking", Confidence: "pending", Provenance: "shared-socket-self-nonce",
		ObservedAt: checked, NetworkGeneration: 7, SocketGeneration: 3}
	before := hairpinTestSnapshot(7, node.NATDiscoveryFact{Status: "unknown", NetworkGeneration: 7}, false)
	readCalls := 0
	_, owned, finished, waited := awaitFullTestHairpinResult(context.Background(), false, before, func() node.Snapshot {
		readCalls++
		return hairpinTestSnapshot(7, fact, true)
	}, 250*time.Millisecond, nil)
	if owned || !finished || waited != 0 || readCalls != 1 {
		t.Fatalf("another run's check was treated as test-owned: owned=%t finished=%t waited=%s reads=%d", owned, finished, waited, readCalls)
	}
}

func TestFullTestHairpinWaitHonorsCancellation(t *testing.T) {
	checked := time.Now()
	fact := node.NATDiscoveryFact{Status: "checking", Confidence: "pending", Provenance: "shared-socket-self-nonce",
		ObservedAt: checked, NetworkGeneration: 7, SocketGeneration: 3}
	before := hairpinTestSnapshot(7, node.NATDiscoveryFact{Status: "unknown", NetworkGeneration: 7}, false)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, owned, finished, _ := awaitFullTestHairpinResult(ctx, true, before,
		func() node.Snapshot { return hairpinTestSnapshot(7, fact, true) }, 250*time.Millisecond, nil)
	if !owned || finished {
		t.Fatalf("canceled hairpin wait = owned %t, finished %t; want owned and unfinished", owned, finished)
	}
}

func hairpinTestSnapshot(generation uint64, fact node.NATDiscoveryFact, hasObservation bool) node.Snapshot {
	snapshot := node.Snapshot{Network: node.NetworkStatus{Generation: generation}, NATDiscovery: node.NATSelfDiscoveryReport{Hairpin: fact}}
	if hasObservation {
		snapshot.ExternalSTUN.Observations = []node.ExternalSTUNObservation{{
			Endpoint: "198.51.100.7:4000", SocketID: "test-socket", SocketGeneration: fact.SocketGeneration,
			NetworkGeneration: fact.NetworkGeneration, Checked: fact.ObservedAt, Status: "observed · unverified",
		}}
	}
	return snapshot
}

func TestFullConnectivityStagesAreUniqueAndFollowExecutionPhases(t *testing.T) {
	report := NewReport(time.Now())
	positions := make(map[string]int, len(report.Stages))
	for i, stage := range report.Stages {
		if _, exists := positions[stage.ID]; exists {
			t.Fatalf("stage ID %q occurs more than once", stage.ID)
		}
		positions[stage.ID] = i
	}
	ordered := []string{"local-core", "direct-ipv6", "direct-quic", "direct-wss", "direct-webrtc", "direct-tcp", "recovery",
		"nat-discovery", "external-self-test", "path-stability", "relay-fallback", "v7-relay-candidate", "dcutr", "final-cleanup"}
	for i := 1; i < len(ordered); i++ {
		if positions[ordered[i-1]] >= positions[ordered[i]] {
			t.Fatalf("Full Test stage order does not match execution phases: %s=%d, %s=%d", ordered[i-1], positions[ordered[i-1]], ordered[i], positions[ordered[i]])
		}
	}
}

type inspectorStub struct {
	status      node.NATInspectorStatus
	cancelCalls int
	testCalls   int
}

func (s *inspectorStub) Snapshot() node.Snapshot { return node.Snapshot{} }
func (s *inspectorStub) NATInspectorTest(_ context.Context, full bool) (node.NATInspectorStatus, error) {
	s.testCalls++
	if !full {
		return node.NATInspectorStatus{State: "complete"}, nil
	}
	if s.status.State != "running" {
		s.status = node.NATInspectorStatus{State: "running", RunID: "lab-owned-run", StartedByCaller: true}
	}
	return s.status, nil
}
func (s *inspectorStub) NATInspectorStatus() node.NATInspectorStatus { return s.status }
func (s *inspectorStub) CancelNATInspector() bool {
	s.cancelCalls++
	s.status.State = "canceled"
	return true
}

func TestCanceledLabDoesNotCancelExistingNATInspectorRun(t *testing.T) {
	for _, test := range []struct {
		name       string
		initial    node.NATInspectorStatus
		wantCancel int
		wantText   string
	}{
		{name: "existing run", initial: node.NATInspectorStatus{State: "running", RunID: "user-owned-run"}, wantCancel: 0, wantText: "without canceling that operation"},
		{name: "lab-owned run", initial: node.NATInspectorStatus{State: "idle"}, wantCancel: 1, wantText: "Inspector worker stopped"},
	} {
		t.Run(test.name, func(t *testing.T) {
			core := &inspectorStub{status: test.initial}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			var terminal Stage
			runNATStage(ctx, core, func(stage Stage) {
				if stage.Status == Running && strings.Contains(stage.Summary, "Bounded external observations") {
					cancel()
				}
				if stage.Status != Running {
					terminal = stage
				}
			})
			if core.cancelCalls != test.wantCancel {
				t.Fatalf("CancelNATInspector calls=%d, want %d", core.cancelCalls, test.wantCancel)
			}
			if !strings.Contains(terminal.Summary, test.wantText) {
				t.Fatalf("unexpected cancellation result: %+v", terminal)
			}
		})
	}
}

type recorderStub struct{ starts, stops int }

func (r *recorderStub) StartNATDiagnosticRecording() error { r.starts++; return nil }
func (r *recorderStub) StopNATDiagnosticRecording() natinspector.RecorderStatus {
	r.stops++
	return natinspector.RecorderStatus{}
}
func (r *recorderStub) NATDiagnosticRecordingStatus() natinspector.RecorderStatus {
	return natinspector.RecorderStatus{}
}

func TestPreCanceledFullTestDoesNotStartRecorderOrNATInspector(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	core := &inspectorStub{status: node.NATInspectorStatus{State: "idle"}}
	recorder := &recorderStub{}
	report := Run(ctx, core, recorder, nil)
	if recorder.starts != 0 || recorder.stops != 0 {
		t.Fatalf("pre-canceled Full Test changed recorder state: starts=%d stops=%d", recorder.starts, recorder.stops)
	}
	if core.testCalls != 0 {
		t.Fatalf("pre-canceled Full Test started NAT Inspector: calls=%d", core.testCalls)
	}
	if report.Outcome != "PARTIAL · CANCELED" {
		t.Fatalf("pre-canceled Full Test outcome=%q", report.Outcome)
	}
}

func TestCancelAfterLocalSnapshotStopsBeforeActiveDiscoveryAndClosesOwnedRecording(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	core := &inspectorStub{status: node.NATInspectorStatus{State: "idle"}}
	recorder := &recorderStub{}
	report := Run(ctx, core, recorder, func(stage Stage) {
		if stage.ID == "local-core" && stage.Status == Pass {
			cancel()
		}
	})
	if recorder.starts != 1 || recorder.stops != 1 {
		t.Fatalf("owned recording lifecycle was not closed after cancellation: starts=%d stops=%d", recorder.starts, recorder.stops)
	}
	if core.testCalls != 0 {
		t.Fatalf("Full Test started active NAT discovery after cancellation: calls=%d", core.testCalls)
	}
	if report.Outcome != "PARTIAL · CANCELED" {
		t.Fatalf("canceled report outcome=%q", report.Outcome)
	}
}

func TestFinalCleanupProgressFollowsOwnedRecorderStop(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	core := &inspectorStub{status: node.NATInspectorStatus{State: "idle"}}
	recorder := &recorderStub{}
	var running, terminal Stage
	report := Run(ctx, core, recorder, func(stage Stage) {
		if stage.ID == "local-core" && stage.Status == Pass {
			cancel()
		}
		if stage.ID == "final-cleanup" {
			if stage.Status == Running {
				running = stage
			}
			if stage.Status != Running {
				terminal = stage
				if recorder.stops != 1 {
					t.Errorf("cleanup reported terminal before stopping owned recording: stops=%d", recorder.stops)
				}
			}
		}
	})
	if recorder.starts != 1 || recorder.stops != 1 {
		t.Fatalf("owned recording lifecycle starts=%d stops=%d", recorder.starts, recorder.stops)
	}
	if running.ProgressDone != 0 || running.ProgressTotal != 1 || terminal.Status != Pass || terminal.ProgressDone != terminal.ProgressTotal {
		t.Fatalf("cleanup progress was not tied to actual stop: running=%+v terminal=%+v", running, terminal)
	}
	for _, stage := range report.Stages {
		if stage.Status == Pending || stage.Status == Running {
			t.Fatalf("final report left stage %q unfinished: %s", stage.ID, stage.Status)
		}
	}
}

func TestLocalInviteTransportProofApplicationAndRecovery(t *testing.T) {
	transports := []struct {
		name, address, expected string
		recovery                bool
	}{
		{"tcp", "/ip4/127.0.0.1/tcp/0", "libp2p-tcp", true},
		{"quic", "/ip4/127.0.0.1/udp/0/quic-v1", "libp2p-quic-v1", false},
		{"webrtc-direct", "/ip4/127.0.0.1/udp/0/webrtc-direct", "libp2p-webrtc-direct", false},
	}
	if SupportsIPv6Loopback(context.Background()) {
		transports = append(transports, struct {
			name, address, expected string
			recovery                bool
		}{"ipv6-tcp", "/ip6/::1/tcp/0", "libp2p-tcp", false})
	}
	for _, transport := range transports {
		t.Run(transport.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
			defer cancel()
			before, err := filepath.Glob(filepath.Join(os.TempDir(), "pornaul-connectivity-lab-*"))
			if err != nil {
				t.Fatal(err)
			}
			var progress []int
			var descriptions []string
			result, recovery, err := runLocalTransport(ctx, transport.address, transport.expected, transport.recovery, func(done int, description string) {
				progress = append(progress, done)
				descriptions = append(descriptions, description)
				if done == 8 {
					after, globErr := filepath.Glob(filepath.Join(os.TempDir(), "pornaul-connectivity-lab-*"))
					if globErr != nil || len(after) != len(before) {
						t.Errorf("cleanup was reported before temporary state was removed: before=%d after=%d err=%v", len(before), len(after), globErr)
					}
				}
			})
			if err != nil {
				t.Fatalf("local authenticated v7 lifecycle: %v", err)
			}
			if len(progress) == 0 || progress[len(progress)-1] != 8 {
				t.Fatalf("local self-test did not report its cleanup step last: %v", progress)
			}
			if !strings.Contains(result.Summary, "authenticated Invite v7") || recovery.err != nil {
				t.Fatalf("local self-test or recovery incomplete: result=%+v recovery=%+v", result, recovery)
			}
			if transport.recovery {
				sequence := strings.Join(descriptions, "\n")
				preparing := strings.Index(sequence, "Recovery: preparing")
				waiting := strings.Index(sequence, "Recovery: waiting")
				cleanup := strings.Index(sequence, "Application and Recovery checks completed")
				if preparing < 0 || waiting <= preparing || cleanup <= waiting {
					t.Fatalf("Recovery progress did not reflect its actual lifecycle before cleanup: %q", sequence)
				}
			}
			if !strings.Contains(strings.Join(result.Details, "\n"), "creator=") || !strings.Contains(strings.Join(result.Details, "\n"), "attempts=") {
				t.Fatalf("report omitted role/direction or attempt evidence: %+v", result.Details)
			}
		})
	}
}

func TestLocalWSSWithoutSignedV7EndpointIsNotRun(t *testing.T) {
	transport := struct{ name, address, expected string }{"wss", "/ip4/127.0.0.1/tcp/0/tls/ws", "libp2p-wss"}
	t.Run(transport.name, func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		result, _, err := runLocalTransport(ctx, transport.address, transport.expected, false, func(int, string) {})
		if err == nil || errorCode(err) != "diagnostic-not-applicable" {
			t.Fatalf("WSS without a signed endpoint was treated as a completed attempt: result=%+v err=%v", result, err)
		}
		status, _ := classifyFailure(err)
		if status != NotRun || len(result.Details) == 0 {
			t.Fatalf("missing endpoint should be NOT RUN with explanation: status=%s result=%+v", status, result)
		}
	})
}

func TestCancellationDuringLocalSetupCleansTemporaryState(t *testing.T) {
	before, err := filepath.Glob(filepath.Join(os.TempDir(), "pornaul-connectivity-lab-*"))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	_, _, runErr := runLocalTransport(ctx, "/ip4/127.0.0.1/tcp/0", "libp2p-tcp", false, func(done int, _ string) {
		if done >= 2 {
			cancel()
		}
	})
	cancel()
	if runErr == nil {
		t.Fatal("canceled setup unexpectedly succeeded")
	}
	after, err := filepath.Glob(filepath.Join(os.TempDir(), "pornaul-connectivity-lab-*"))
	if err != nil {
		t.Fatal(err)
	}
	if len(after) != len(before) {
		t.Fatalf("temporary identities or registry state leaked after mid-setup cancellation: before=%d after=%d", len(before), len(after))
	}
}

func TestLocalRelayFallbackAndV7EligibilityHaveSeparateEvidence(t *testing.T) {
	started := time.Now()
	beforeRelay, err := filepath.Glob(filepath.Join(os.TempDir(), "pornaul-connectivity-relay-core-*"))
	if err != nil {
		t.Fatal(err)
	}
	var relay Stage
	runRelayStage(context.Background(), started, func(stage Stage) { relay = cloneStage(stage) })
	if relay.Status != Pass || !strings.Contains(relay.Summary, "authenticated libp2p Relay fallback PASS") {
		t.Fatalf("local authenticated Relay fallback did not pass: %+v", relay)
	}
	if relay.ProgressDone != relay.ProgressTotal {
		t.Fatalf("Relay stage reported completion before cleanup: %+v", relay)
	}
	afterRelay, err := filepath.Glob(filepath.Join(os.TempDir(), "pornaul-connectivity-relay-core-*"))
	if err != nil || len(afterRelay) != len(beforeRelay) {
		t.Fatalf("Relay stage reported terminal status before cleanup: before=%d after=%d err=%v", len(beforeRelay), len(afterRelay), err)
	}

	beforeV7, err := filepath.Glob(filepath.Join(os.TempDir(), "pornaul-connectivity-relay-lab-*"))
	if err != nil {
		t.Fatal(err)
	}
	var v7 Stage
	runV7RelayCandidateStage(context.Background(), started, func(stage Stage) { v7 = cloneStage(stage) })
	if v7.Status != NotRun || !strings.Contains(v7.Summary, "absent from the signed v7 endpoint set") || !strings.Contains(strings.Join(v7.Details, "\n"), "intentionally excludes forced diagnostic Relay addresses") {
		t.Fatalf("diagnostic reservation was not kept separate from v7 signed candidate evidence: %+v", v7)
	}
	afterV7, err := filepath.Glob(filepath.Join(os.TempDir(), "pornaul-connectivity-relay-lab-*"))
	if err != nil || len(afterV7) != len(beforeV7) {
		t.Fatalf("v7 candidate stage reported terminal status before cleanup: before=%d after=%d err=%v", len(beforeV7), len(afterV7), err)
	}
}

func TestLocalDCUtRStageReportsActualOutcomeAndCleansUp(t *testing.T) {
	before, err := filepath.Glob(filepath.Join(os.TempDir(), "pornaul-connectivity-dcutr-lab-*"))
	if err != nil {
		t.Fatal(err)
	}
	var terminal Stage
	started := time.Now()
	ctx, cancel := context.WithTimeout(context.Background(), 130*time.Second)
	defer cancel()
	runDCUtRStage(ctx, started, func(stage Stage) { terminal = cloneStage(stage) })
	if terminal.Status == Pending || terminal.Status == Running {
		t.Fatalf("DCUtR stage did not publish a terminal status: %+v", terminal)
	}
	after, err := filepath.Glob(filepath.Join(os.TempDir(), "pornaul-connectivity-dcutr-lab-*"))
	if err != nil || len(after) != len(before) {
		t.Fatalf("DCUtR stage returned before temporary state was cleaned up: before=%d after=%d err=%v", len(before), len(after), err)
	}
	if terminal.Status == Pass && (!strings.Contains(terminal.Summary, "tracer-confirmed DCUtR Direct") || terminal.ProgressDone != terminal.ProgressTotal) {
		t.Fatalf("DCUtR PASS lacks tracer evidence or cleanup completion: %+v", terminal)
	}
	if terminal.Status != Pass && strings.Contains(terminal.Summary, "PASS") {
		t.Fatalf("failed DCUtR stage claimed PASS: %+v", terminal)
	}
	t.Logf("isolated DCUtR result: %s — %s", terminal.Status, terminal.Summary)
}

func TestCanceledLocalSetupRemovesTemporaryState(t *testing.T) {
	before, err := filepath.Glob(filepath.Join(os.TempDir(), "pornaul-connectivity-lab-*"))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, _, runErr := runLocalTransport(ctx, "/ip4/127.0.0.1/tcp/0", "libp2p-tcp", false, func(int, string) {})
	if runErr == nil {
		t.Fatal("canceled setup unexpectedly succeeded")
	}
	after, err := filepath.Glob(filepath.Join(os.TempDir(), "pornaul-connectivity-lab-*"))
	if err != nil {
		t.Fatal(err)
	}
	if len(after) != len(before) {
		t.Fatalf("temporary self-test state leaked: before=%d after=%d", len(before), len(after))
	}
}

func TestCompletedStageDoesNotInventProgressOnFailure(t *testing.T) {
	stage := Stage{Status: Fail, ProgressKnown: true, ProgressDone: 3, ProgressTotal: 8, startedAt: time.Now().Add(-time.Second)}
	stage = completeStage(stage, time.Now())
	if stage.ProgressDone != 3 || stage.ProgressTotal != 8 {
		t.Fatalf("failed stage progress was fabricated as complete: %+v", stage)
	}
}

func TestFailedCleanupDoesNotCompleteStageProgress(t *testing.T) {
	stage := Stage{Status: Pass, Summary: "operation completed", ProgressKnown: true, ProgressDone: 4, ProgressTotal: 5, startedAt: time.Now().Add(-time.Second)}
	var final Stage
	finalizeLabStageAfterCleanup(&stage, func(update Stage) { final = cloneStage(update) }, os.ErrPermission)
	if final.Status != Fail || final.ProgressDone != 4 || final.ProgressTotal != 5 {
		t.Fatalf("failed cleanup was reported as complete: %+v", final)
	}
}

func TestDirectPathRemainsRecognizedInMixedConnectionSnapshot(t *testing.T) {
	if !pathMatches("Direct + Relayed", "Direct") {
		t.Fatal("an aggregate connection summary containing a live Direct path was rejected")
	}
	if pathMatches("Direct + Relayed", "Relayed") {
		t.Fatal("a mixed Direct/Relay state was incorrectly treated as a Relay-only control")
	}
	if !pathMatches("Relayed", "Relayed") {
		t.Fatal("Relay-only connection state was not recognized")
	}
}
