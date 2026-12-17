// Package connectivitylab orchestrates bounded diagnostics through the
// existing Pornaul Core. Local test hosts use ephemeral identities and never
// share the running user's identity or connection state.
package connectivitylab

import (
	"archive/zip"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	libcrypto "github.com/libp2p/go-libp2p/core/crypto"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/multiformats/go-multiaddr"
	"github.com/pornaul/pornaul/internal/invite"
	"github.com/pornaul/pornaul/internal/natinspector"
	"github.com/pornaul/pornaul/internal/node"
)

const (
	SchemaVersion         = 1
	maxReportBytes        = 1 << 20
	maxBundleBytes        = 6 << 20
	localSetupWait        = 15 * time.Second
	recoveryWait          = invite.InteractiveV7ConnectWindow
	ownedHairpinWaitLimit = 2100 * time.Millisecond
)

var (
	ipv4Pattern       = regexp.MustCompile(`\b(?:\d{1,3}\.){3}\d{1,3}(?::\d{1,5})?\b`)
	ipv6Pattern       = regexp.MustCompile(`(?i)\b(?:[0-9a-f]{1,4}:){2,}[0-9a-f:.%]+\b`)
	peerIDPattern     = regexp.MustCompile(`\b(?:12D3KooW[a-zA-Z0-9]{20,}|Qm[a-zA-Z0-9]{40,})\b`)
	multiaddrPattern  = regexp.MustCompile(`/(?:ip4|ip6|dns4?|dns6?)/[^\s]+`)
	invitePattern     = regexp.MustCompile(`(?i)(?:connect://)?invite/v\d+/[^\s]+`)
	longTokenPattern  = regexp.MustCompile(`\b[A-Za-z0-9_=-]{48,}\b`)
	credentialPattern = regexp.MustCompile(`(?i)\b(password|credential|secret|token)\s*[:=]\s*[^\s,;]+`)
)

type Status string

const (
	Pending      Status = "PENDING"
	Running      Status = "RUNNING"
	Pass         Status = "PASS"
	Fail         Status = "FAIL"
	Skipped      Status = "SKIPPED"
	Unknown      Status = "UNKNOWN"
	NotRun       Status = "NOT RUN"
	Inconclusive Status = "INCONCLUSIVE"
)

type Stage struct {
	ID             string   `json:"id"`
	Name           string   `json:"name"`
	Status         Status   `json:"status"`
	Summary        string   `json:"summary,omitempty"`
	Details        []string `json:"details,omitempty"`
	ElapsedMillis  int64    `json:"elapsed_ms,omitempty"`
	ProgressDone   int      `json:"progress_done,omitempty"`
	ProgressTotal  int      `json:"progress_total,omitempty"`
	ProgressKnown  bool     `json:"progress_known,omitempty"`
	StartedElapsed int64    `json:"started_elapsed_ms,omitempty"`
	startedAt      time.Time
}

type Report struct {
	SchemaVersion int       `json:"schema_version"`
	Scope         string    `json:"scope"`
	Outcome       string    `json:"outcome"`
	StartedAt     time.Time `json:"started_at"`
	FinishedAt    time.Time `json:"finished_at,omitempty"`
	Stages        []Stage   `json:"stages"`
}

type InspectorCore interface {
	Snapshot() node.Snapshot
	NATInspectorTest(context.Context, bool) (node.NATInspectorStatus, error)
	NATInspectorStatus() node.NATInspectorStatus
	CancelNATInspector() bool
}

type Recorder interface {
	StartNATDiagnosticRecording() error
	StopNATDiagnosticRecording() natinspector.RecorderStatus
	NATDiagnosticRecordingStatus() natinspector.RecorderStatus
}

type ProgressFunc func(Stage)

type stageDef struct{ id, name string }

var fullStages = []stageDef{
	{"local-core", "Local Core and listeners"},
	{"direct-ipv6", "Local v7 Direct · IPv6 loopback"},
	{"direct-quic", "Local v7 Direct · QUIC"},
	{"direct-wss", "Local v7 Direct · WSS"},
	{"direct-webrtc", "Local v7 Direct · WebRTC"},
	{"direct-tcp", "Local v7 Direct · TCP"},
	{"recovery", "Isolated Recovery"},
	{"nat-discovery", "NAT discovery and observations"},
	{"external-self-test", "External endpoint self-tests · public baseline + STUN-derived-only"},
	{"path-stability", "Candidate, socket, and path consistency"},
	{"relay-fallback", "Authenticated Relay fallback"},
	{"v7-relay-candidate", "Invite v7 Relay candidate eligibility"},
	{"dcutr", "Isolated DCUtR upgrade and Direct retention"},
	{"revision-readiness", "Candidate revision and readiness"},
	{"coordination", "Consenting third-party coordination"},
	{"remote-peer", "Selected authenticated peer"},
	{"remote-wan", "Remote peer and WAN"},
	{"mapping-lifetime", "Mapping stability and lifetime"},
	{"generation-change", "Network-generation Recovery"},
	{"final-cleanup", "Stop test workers and release temporary resources"},
}

func NewReport(now time.Time) Report {
	stages := make([]Stage, len(fullStages))
	for i, def := range fullStages {
		stages[i] = Stage{ID: def.id, Name: def.name, Status: Pending}
	}
	return Report{SchemaVersion: SchemaVersion, Scope: "LOCAL", Outcome: "RUNNING", StartedAt: now, Stages: stages}
}

// Run performs local, isolated transport checks and current-profile NAT
// diagnostics. It never connects to, disconnects, or changes the user's peers.
func Run(ctx context.Context, current InspectorCore, recorder Recorder, progress ProgressFunc) Report {
	started := time.Now()
	report := NewReport(started)
	recordingOwned := false
	recordingWasAlreadyActive := recorder != nil && recorder.NATDiagnosticRecordingStatus().Enabled
	emit := func(stage Stage) {
		for i := range report.Stages {
			if report.Stages[i].ID == stage.ID {
				report.Stages[i] = cloneStage(stage)
				break
			}
		}
		if progress != nil {
			progress(cloneStage(stage))
		}
	}
	finish := func() Report {
		for i := range report.Stages {
			if report.Stages[i].ID != "final-cleanup" && report.Stages[i].Status == Pending {
				report.Stages[i].Status = NotRun
				if ctx.Err() != nil {
					report.Stages[i].Summary = "Not run because the Full Test was canceled before this stage began."
				} else {
					report.Stages[i].Summary = "Not run because its prerequisite was not met or the check was not applicable in this run."
				}
				emit(report.Stages[i])
			}
		}
		cleanup := beginStage("final-cleanup", "Stop test workers and release temporary resources", started)
		cleanup.ProgressKnown, cleanup.ProgressDone, cleanup.ProgressTotal = true, 0, 1
		cleanup.Summary = "Waiting for stage-owned test hosts to stop; preserving any pre-existing user recording."
		emit(cleanup)
		if recordingOwned {
			status := recorder.StopNATDiagnosticRecording()
			recordingOwned = false
			if status.Enabled {
				cleanup.Status, cleanup.Summary = Fail, "The Full Test could not confirm that its own diagnostic recording stopped."
			} else {
				cleanup.Status, cleanup.Summary, cleanup.ProgressDone = Pass, "All stage workers have returned and the Full Test's recording has stopped.", 1
			}
		} else if recordingWasAlreadyActive {
			cleanup.Status, cleanup.Summary, cleanup.ProgressDone = Pass, "All stage workers have returned; the pre-existing user recording was left untouched.", 1
		} else {
			cleanup.Status, cleanup.Summary, cleanup.ProgressDone = Pass, "All stage workers have returned; no test-owned recording or temporary Core remains active.", 1
		}
		cleanup = completeStage(cleanup, time.Now())
		emit(cleanup)
		if ctx.Err() != nil {
			report.Outcome = "PARTIAL · CANCELED"
		} else {
			passed, failed := 0, 0
			for _, stage := range report.Stages {
				if stage.Status == Pass {
					passed++
				}
				if stage.Status == Fail {
					failed++
				}
			}
			switch {
			case failed > 0:
				report.Outcome = "ISSUES FOUND"
			case passed > 0:
				report.Outcome = "LOCAL CHECKS COMPLETE · REMOTE EVIDENCE REQUIRED"
			default:
				report.Outcome = "INCONCLUSIVE"
			}
		}
		report.FinishedAt = time.Now()
		return report
	}

	if recorder != nil && ctx.Err() == nil {
		if !recordingWasAlreadyActive {
			if err := recorder.StartNATDiagnosticRecording(); err == nil {
				recordingOwned = true
			}
		}
	}

	stage := beginStage("local-core", "Local Core and listeners", started)
	if ctx.Err() != nil {
		stage.Status, stage.Summary = Unknown, "Canceled before local Core inspection."
		emit(stage)
		return finish()
	}
	if current == nil {
		stage.Status, stage.Summary = Unknown, "The running Core does not expose diagnostic status."
	} else {
		snapshot := current.Snapshot()
		stage.Status = Pass
		stage.Summary = "Read-only snapshot of the running profile; no active peer connection was changed."
		stage.Details = coreDetails(snapshot)
	}
	stage = completeStage(stage, time.Now())
	emit(stage)

	transportStages := []struct{ id, name, address, transport string }{
		{"direct-ipv6", "Local v7 Direct · IPv6 loopback", "/ip6/::1/tcp/0", "libp2p-tcp"},
		{"direct-quic", "Local v7 Direct · QUIC", "/ip4/127.0.0.1/udp/0/quic-v1", "libp2p-quic-v1"},
		{"direct-wss", "Local v7 Direct · WSS", "/ip4/127.0.0.1/tcp/0/tls/ws", "libp2p-wss"},
		{"direct-webrtc", "Local v7 Direct · WebRTC", "/ip4/127.0.0.1/udp/0/webrtc-direct", "libp2p-webrtc-direct"},
		// TCP runs last because its isolated control includes the bounded Recovery check.
		{"direct-tcp", "Local v7 Direct · TCP", "/ip4/127.0.0.1/tcp/0", "libp2p-tcp"},
	}
	for _, transport := range transportStages {
		if ctx.Err() != nil {
			break
		}
		if transport.id == "direct-ipv6" && !SupportsIPv6Loopback(ctx) {
			setStage(&report, emit, transport.id, Skipped, "IPv6 loopback is not available on this machine; no network configuration was changed.")
			continue
		}
		stage := beginStage(transport.id, transport.name, started)
		stage.ProgressKnown, stage.ProgressTotal = true, 8
		stage.Summary = "Preparing two isolated test identities and random listeners."
		stage.ProgressDone = 1
		emit(stage)
		var recoveryStage Stage
		result, recovery, err := runLocalTransport(ctx, transport.address, transport.transport, transport.id == "direct-tcp", func(done int, description string) {
			stage.ProgressDone = done
			stage.Summary = description
			emit(stage)
			if transport.id == "direct-tcp" && strings.HasPrefix(description, "Recovery:") && recoveryStage.ID == "" {
				recoveryStage = beginStage("recovery", "Isolated Recovery", started)
				recoveryStage.ProgressKnown, recoveryStage.ProgressDone, recoveryStage.ProgressTotal = true, 0, 2
				recoveryStage.Summary = description
				emit(recoveryStage)
			}
		})
		stage = completeStage(stage, time.Now())
		if err != nil {
			stage.Status, stage.Summary = classifyFailure(err)
			stage.Details = append(stage.Details, result.Details...)
			stage.Details = append(stage.Details, "Sanitized diagnostic error: "+safeText(err.Error()))
			stage.Details = append(stage.Details, "Scope: LOCAL loopback fixture; this is not WAN/NAT reachability evidence.")
		} else {
			stage.Status, stage.Summary, stage.Details = Pass, result.Summary, result.Details
			if recoveryStage.ID != "" {
				if recovery.err != nil {
					recoveryStage.Status, recoveryStage.Summary = classifyFailure(recovery.err)
					recoveryStage.Details = []string{"Sanitized Recovery diagnostic: " + safeText(recovery.err.Error())}
				} else {
					recoveryStage.Status, recoveryStage.Summary, recoveryStage.ProgressDone = Pass, "The isolated target reconnected through its saved candidate; proof state, Control, Ping, and Chat were rechecked.", 2
					recoveryStage.Details = recovery.details
				}
				recoveryStage = completeStage(recoveryStage, time.Now())
				emit(recoveryStage)
			}
		}
		emit(stage)
	}
	if ctx.Err() == nil {
		for _, stage := range report.Stages {
			if stage.ID == "recovery" && stage.Status == Pending {
				setStage(&report, emit, "recovery", NotRun, "Recovery was not attempted because the isolated TCP v7 Direct session did not complete.")
				break
			}
		}
	}

	if current == nil {
		setStage(&report, emit, "nat-discovery", Unknown, "NAT Inspector is unavailable on this Core.")
	} else {
		runNATStage(ctx, current, emit)
	}
	var externalEvidence externalSelfEvidence
	if current == nil {
		setStage(&report, emit, "external-self-test", NotRun, "External Self-Test requires a running Core snapshot to read the existing consent and provider policy.")
		setStage(&report, emit, "path-stability", Unknown, "The running Core snapshot is unavailable; network generation, mapping observations, and cache scope could not be inspected.")
	} else if ctx.Err() != nil {
		setStage(&report, emit, "external-self-test", Unknown, "External Self-Test did not start because Full Test was canceled.")
		setStage(&report, emit, "path-stability", NotRun, "Not run because Full Test was canceled before path evidence could be compared.")
	} else {
		snapshot := current.Snapshot()
		mode := snapshot.ExternalSTUN.Policy.Mode
		if mode == "auto" || mode == "manual" {
			report.Scope = "LOCAL + EXTERNAL SELF"
		}
		externalEvidence = runExternalSelfTest(ctx, snapshot, emit)
		runPathStabilityStage(current.Snapshot(), externalEvidence, emit)
	}

	if ctx.Err() == nil {
		runRelayStage(ctx, started, emit)
		if ctx.Err() == nil {
			runV7RelayCandidateStage(ctx, started, emit)
		}
		if ctx.Err() == nil {
			runDCUtRStage(ctx, started, emit)
		}
		setStage(&report, emit, "revision-readiness", NotRun, "Fresh local candidates completed the standard v7 exchange without requiring a signed revision/readiness round. Expired-candidate behavior is not induced by extending or falsifying freshness.")
		setStage(&report, emit, "coordination", NotRun, "No operator-selected third participant with explicit Coordination consent was supplied. A local Relay fixture cannot prove WAN coordinator eligibility or grant exchange.")
		setStage(&report, emit, "remote-peer", NotRun, "No existing authenticated peer was selected for a peer-health check.")
		setStage(&report, emit, "remote-wan", NotRun, "No remote participant or approved WAN endpoint was selected. Use the existing Invite v7 connect flow to start a consent-reviewed remote session.")
		setStage(&report, emit, "mapping-lifetime", Unknown, "A single local snapshot or STUN response cannot measure target-specific mapping stability or lifetime. A second controlled observer and a time-separated target flow are required.")
		setStage(&report, emit, "generation-change", NotRun, "Changing the real interface is not safe from this TUI. No isolated cross-platform network-generation fixture is attached to the running profile.")
	}
	return finish()
}

type localResult struct {
	Summary string
	Details []string
}
type recoveryResult struct {
	err     error
	details []string
}

func signedV7HasEndpoint(value invite.InteractiveInviteV7, transport string) bool {
	for _, candidate := range value.Core.State.Candidates {
		candidateTransport := strings.ToLower(candidate.Transport)
		if canonicalTransport(candidateTransport) == transport {
			return true
		}
	}
	if transport == "libp2p-webrtc-direct" {
		for _, candidate := range value.Profile.WebRTCDirectCandidates {
			address, err := multiaddr.NewMultiaddr(candidate.Address)
			if err == nil {
				if _, err = address.ValueForProtocol(multiaddr.P_WEBRTC_DIRECT); err == nil {
					return true
				}
			}
		}
	}
	return false
}

func hasSignedRelayCandidate(value invite.InteractiveInviteV7) bool {
	for _, candidate := range value.Core.State.Candidates {
		if canonicalTransport(candidate.Transport) == "libp2p-relay-v2" {
			return true
		}
	}
	return false
}

func runLocalTransport(parent context.Context, listen, expectedTransport string, runRecovery bool, update func(int, string)) (result localResult, recovery recoveryResult, runErr error) {
	ctx, cancel := context.WithTimeout(parent, invite.InteractiveV7ConnectWindow)
	defer cancel()
	tempDir, err := os.MkdirTemp("", "pornaul-connectivity-lab-")
	if err != nil {
		return localResult{}, recoveryResult{}, fmt.Errorf("temporary-directory-setup-failed: %w", err)
	}
	completed := false
	var testNodes []*node.Node
	defer func() {
		var cleanupErr error
		for i := len(testNodes) - 1; i >= 0; i-- {
			cleanupErr = errors.Join(cleanupErr, testNodes[i].Close())
		}
		cleanupErr = errors.Join(cleanupErr, os.RemoveAll(tempDir))
		if cleanupErr != nil {
			runErr = errors.Join(runErr, fmt.Errorf("cleanup-failed: %w", cleanupErr))
		} else if completed && update != nil {
			update(8, "Temporary identities, registry files, listeners, and workers have been cleaned up.")
		}
	}()
	keyA, idA, err := newEphemeralKey()
	if err != nil {
		return localResult{}, recoveryResult{}, err
	}
	keyB, idB, err := newEphemeralKey()
	if err != nil {
		return localResult{}, recoveryResult{}, err
	}
	options := node.Options{ListenAddresses: []string{listen}, RegistryPath: filepath.Join(tempDir, "a-registry.json"),
		PortMappingMode: "disabled", RelayMode: "disabled", RelayDiagnostic: true, STUNMode: "disabled",
		ExternalSTUN: node.ExternalSTUNPolicy{Mode: "disabled"}, DisableHolePunching: true, Version: "connectivity-lab"}
	a, err := node.StartWithOptions(ctx, keyA, options)
	if err != nil {
		return localResult{}, recoveryResult{}, fmt.Errorf("test-core-start-failed: %w", err)
	}
	testNodes = append(testNodes, a)
	options.RegistryPath = filepath.Join(tempDir, "b-registry.json")
	b, err := node.StartWithOptions(ctx, keyB, options)
	if err != nil {
		return localResult{}, recoveryResult{}, fmt.Errorf("test-core-start-failed: %w", err)
	}
	testNodes = append(testNodes, b)
	if err = waitContext(ctx, localSetupWait, func() bool { return a.Snapshot().Network.Generation > 0 && b.Snapshot().Network.Generation > 0 }); err != nil {
		return localResult{}, recoveryResult{}, fmt.Errorf("network-monitor-not-ready: %w", err)
	}
	update(2, "Both temporary Core instances are ready; creating a signed v7 Invite.")
	inviteURI, inviter, err := a.CreateInteractiveInviteV7(ctx)
	if err != nil {
		return localResult{}, recoveryResult{}, fmt.Errorf("invite-create-failed: %w", err)
	}
	signedInvite, err := invite.ParseInteractiveInviteV7URI(inviteURI)
	if err != nil {
		return localResult{}, recoveryResult{}, fmt.Errorf("invite-create-failed: signed v7 Invite did not parse: %w", err)
	}
	if !signedV7HasEndpoint(signedInvite, expectedTransport) {
		return localResult{Details: []string{"No signed v7 candidate uses the requested local transport. The test stopped before connectivity checks; it will not invent or sign a loopback endpoint outside the existing candidate policy."}}, recoveryResult{}, fmt.Errorf("diagnostic-not-applicable: no signed endpoint for requested transport")
	}
	update(3, "Responder is verifying the signed Invite and preparing its Accept.")
	acceptURI, responder, err := b.ProcessInteractiveInviteV7(ctx, inviteURI, idA)
	if err != nil {
		return localResult{}, recoveryResult{}, fmt.Errorf("invite-accept-failed: %w", err)
	}
	update(4, "Initiator is processing the transcript-bound Accept and running the normal v7 planner.")
	if _, _, err = a.ProcessInteractiveInviteV7(ctx, acceptURI, idB); err != nil {
		return localResult{}, recoveryResult{}, fmt.Errorf("invite-connect-failed: %w", err)
	}
	update(5, "Waiting for authenticated transport and Invite session proof.")
	if err = waitContext(ctx, invite.InteractiveV7ConnectWindow, func() bool {
		left, right := sessionByID(a.Snapshot().InteractiveSessions, inviter.ID), sessionByID(b.Snapshot().InteractiveSessions, responder.ID)
		return left.State == "session authenticated" && left.ProofState == "response verified locally" &&
			right.ProofState == "response sent · peer receipt unknown" && connectedPeer(a.Snapshot(), idB) && connectedPeer(b.Snapshot(), idA)
	}); err != nil {
		snapA, snapB := a.Snapshot(), b.Snapshot()
		left, right := sessionByID(snapA.InteractiveSessions, inviter.ID), sessionByID(snapB.InteractiveSessions, responder.ID)
		return localResult{}, recoveryResult{}, fmt.Errorf("proof-or-transport-timeout: %w (creator state=%s proof=%s candidates=%d attempts=%d ICE=%s; recipient state=%s proof=%s candidates=%d attempts=%d ICE=%s; connected=%t/%t)",
			err, safeText(left.State), safeText(left.ProofState), left.CandidateCount, left.Attempts, safeText(left.ICEStatus),
			safeText(right.State), safeText(right.ProofState), right.CandidateCount, right.Attempts, safeText(right.ICEStatus), connectedPeer(snapA, idB), connectedPeer(snapB, idA))
	}
	update(6, "Authenticated path established; validating Control, bidirectional Ping, and Chat.")
	for _, pair := range []struct {
		from *node.Node
		to   peer.ID
	}{{a, idB}, {b, idA}} {
		controlCtx, stop := context.WithTimeout(ctx, 5*time.Second)
		_, controlErr := pair.from.ControlState(controlCtx, pair.to)
		stop()
		if controlErr != nil {
			return localResult{}, recoveryResult{}, fmt.Errorf("control-failed: %w", controlErr)
		}
		pingCtx, stop := context.WithTimeout(ctx, 5*time.Second)
		_, pingErr := pair.from.Ping(pingCtx, pair.to)
		stop()
		if pingErr != nil {
			return localResult{}, recoveryResult{}, fmt.Errorf("ping-failed: %w", pingErr)
		}
		message := "Connectivity Lab local application check"
		chatCtx, stop := context.WithTimeout(ctx, 5*time.Second)
		result, chatErr := pair.from.SendChat(chatCtx, pair.to, message)
		stop()
		if chatErr != nil || result.Status != "delivered" {
			return localResult{}, recoveryResult{}, errors.Join(fmt.Errorf("chat-not-delivered"), chatErr)
		}
	}
	snapshotA, snapshotB := a.Snapshot(), b.Snapshot()
	pathA, directionA := authenticatedPath(snapshotA, idB)
	pathB, directionB := authenticatedPath(snapshotB, idA)
	if pathA == "" || pathA != expectedTransport || pathB != expectedTransport ||
		peerConnectionType(snapshotA, idB) != "Direct" || peerConnectionType(snapshotB, idA) != "Direct" {
		return localResult{}, recoveryResult{}, fmt.Errorf("unexpected-transport: authenticated path did not match requested local transport")
	}
	left, right := sessionByID(snapshotA.InteractiveSessions, inviter.ID), sessionByID(snapshotB.InteractiveSessions, responder.ID)
	result = localResult{Summary: fmt.Sprintf("LOCAL · authenticated Invite v7 · %s · Direct path · session proof verified · Control, bidirectional Ping and Chat PASS", transportLabel(pathA)),
		Details: []string{fmt.Sprintf("Invite roles: creator=initiator, recipient=responder. Observed connection directions: creator=%s, recipient=%s.", directionA, directionB),
			"Authentication: expected temporary Peer ID verified by libp2p and v7 Invite proof.",
			fmt.Sprintf("Creator session: proof=%s; candidates=%d; attempts=%d; ICE=%s, nominated=%t, checks=%d.", safeText(left.ProofState), left.CandidateCount, left.Attempts, nonempty(left.ICEStatus), left.ICENominated, left.ICEPairRequestsSent),
			fmt.Sprintf("Recipient session: authorization=%s; proof=%s; candidates=%d; attempts=%d; ICE=%s, nominated=%t, checks=%d.", safeText(right.AuthorizationState), safeText(right.ProofState), right.CandidateCount, right.Attempts, nonempty(right.ICEStatus), right.ICENominated, right.ICEPairRequestsSent),
			fmt.Sprintf("Predictor selected: creator=%s; recipient=%s. No model is forced when signed observations are insufficient.", predictorLabel(left.ICESelectedPredictionModel), predictorLabel(right.ICESelectedPredictionModel)),
			"Application checks: Control PASS; Ping PASS in both directions; diagnostic Chat delivered in both directions.",
			"Endpoints use loopback and random ports. This does not establish external reachability or NAT traversal."}}
	completed = true
	defer func() {
		if update != nil {
			update(7, "Application and Recovery checks completed; releasing temporary identities and listeners.")
		}
	}()
	if !runRecovery {
		return result, recoveryResult{}, nil
	}
	if update != nil {
		update(7, "Recovery: preparing a peer-scoped hint and controlled disconnect on the temporary participants.")
	}

	addr := firstAddressForPeer(b.ListenAddresses(), idB)
	if addr == "" {
		return result, recoveryResult{err: errors.New("isolated-peer-address-unavailable")}, nil
	}
	if err := a.AddEntryPoint(ctx, addr); err != nil {
		return result, recoveryResult{err: fmt.Errorf("recovery-hint-setup-failed: %w", err)}, nil
	}
	if err := a.Disconnect(idB); err != nil {
		return result, recoveryResult{err: fmt.Errorf("controlled-disconnect-failed: %w", err)}, nil
	}
	if update != nil {
		update(7, "Recovery: waiting within the normal bounded window for the existing Recovery worker to reconnect.")
	}
	if err := waitContext(ctx, recoveryWait, func() bool { return connectedPeer(a.Snapshot(), idB) }); err != nil {
		return result, recoveryResult{err: fmt.Errorf("recovery-timeout: %w", err)}, nil
	}
	leftAfterRecovery := sessionByID(a.Snapshot().InteractiveSessions, inviter.ID)
	rightAfterRecovery := sessionByID(b.Snapshot().InteractiveSessions, responder.ID)
	if leftAfterRecovery.ProofState != "response verified locally" || rightAfterRecovery.ProofState != "response sent · peer receipt unknown" {
		return result, recoveryResult{err: errors.New("session-proof-not-preserved-after-recovery")}, nil
	}
	if err := validateApplicationPair(ctx, []*node.Node{a, b}, []peer.ID{idB, idA}, "Direct"); err != nil {
		return result, recoveryResult{err: fmt.Errorf("application-after-recovery-failed: %w", err)}, nil
	}
	return result, recoveryResult{details: []string{"A controlled disconnect affected only the temporary test peer.", "The existing Recovery worker restored the authenticated local connection.", "Both local proof states remained valid; Control, Ping, and Chat passed in both directions after reconnection."}}, nil
}

func runRelayStage(parent context.Context, started time.Time, emit ProgressFunc) {
	stage := beginStage("relay-fallback", "Authenticated Relay fallback", started)
	stage.ProgressKnown, stage.ProgressTotal = true, 6
	stage.Summary = "Starting an isolated temporary Relay and two participants with independent identities."
	emit(stage)
	var cleanupErr error
	defer func() { finalizeLabStageAfterCleanup(&stage, emit, cleanupErr) }()
	ctx, cancel := context.WithTimeout(parent, invite.InteractiveV7ConnectWindow)
	defer cancel()
	tempDir, err := os.MkdirTemp("", "pornaul-connectivity-relay-core-")
	if err != nil {
		finishLabStage(&stage, emit, Unknown, "Temporary Relay fixture setup failed: "+errorCode(err), nil)
		return
	}
	defer func() { cleanupErr = errors.Join(cleanupErr, os.RemoveAll(tempDir)) }()
	keyR, _, err := newEphemeralKey()
	if err != nil {
		finishLabStage(&stage, emit, Unknown, "Temporary Relay identity setup failed.", nil)
		return
	}
	relayNode, err := node.StartWithOptions(ctx, keyR, node.Options{ListenAddresses: []string{"/ip4/127.0.0.1/tcp/0"},
		RegistryPath: filepath.Join(tempDir, "relay.json"), Relay: true, RelayDiagnostic: true,
		PortMappingMode: "disabled", STUNMode: "disabled", ExternalSTUN: node.ExternalSTUNPolicy{Mode: "disabled"}})
	if err != nil {
		finishLabStage(&stage, emit, Unknown, "Temporary Relay service could not start: "+errorCode(err), nil)
		return
	}
	defer func() { cleanupErr = errors.Join(cleanupErr, relayNode.Close()) }()
	keyA, idA, err := newEphemeralKey()
	if err != nil {
		finishLabStage(&stage, emit, Unknown, "Temporary participant identity setup failed.", nil)
		return
	}
	keyB, idB, err := newEphemeralKey()
	if err != nil {
		finishLabStage(&stage, emit, Unknown, "Temporary participant identity setup failed.", nil)
		return
	}
	options := node.Options{ListenAddresses: []string{"/ip4/127.0.0.1/tcp/0"}, RelayDiagnostic: true,
		ForceRelay: relayNode.ListenAddresses()[0], RelayOnlyPeer: relayNode.PeerID(), DisableHolePunching: true,
		PortMappingMode: "disabled", RelayMode: "disabled", STUNMode: "disabled",
		ExternalSTUN: node.ExternalSTUNPolicy{Mode: "disabled"}, Version: "connectivity-lab"}
	options.RegistryPath = filepath.Join(tempDir, "a.json")
	a, err := node.StartWithOptions(ctx, keyA, options)
	if err != nil {
		finishLabStage(&stage, emit, Unknown, "Temporary participant Core could not start: "+errorCode(err), nil)
		return
	}
	defer func() { cleanupErr = errors.Join(cleanupErr, a.Close()) }()
	options.RegistryPath = filepath.Join(tempDir, "b.json")
	b, err := node.StartWithOptions(ctx, keyB, options)
	if err != nil {
		finishLabStage(&stage, emit, Unknown, "Temporary participant Core could not start: "+errorCode(err), nil)
		return
	}
	defer func() { cleanupErr = errors.Join(cleanupErr, b.Close()) }()
	stage.ProgressDone, stage.Summary = 2, "Waiting for live, time-limited reservations from the isolated Relay."
	emit(stage)
	if err = waitContext(ctx, localSetupWait, func() bool {
		return a.Snapshot().Relay.ForcedAddress != "" && b.Snapshot().Relay.ForcedAddress != "" && relayNode.Snapshot().Relay.Reservations >= 2
	}); err != nil {
		finishLabStage(&stage, emit, NotRun, "The local Relay service did not provide both reservations: "+errorCode(err), nil)
		return
	}
	stage.ProgressDone, stage.Summary = 3, "Both participants hold real Relay reservations; the fixture blocks direct dialing and disables DCUtR."
	emit(stage)
	if err = a.AddEntryPoint(ctx, b.Snapshot().Relay.ForcedAddress); err != nil {
		status, summary := classifyFailure(err)
		finishLabStage(&stage, emit, status, "The bounded authenticated Relay dial failed: "+errorCode(err), []string{summary})
		return
	}
	if err = waitContext(ctx, invite.InteractiveV7ConnectWindow, func() bool {
		snapA, snapB := a.Snapshot(), b.Snapshot()
		return connectedPeer(snapA, idB) && connectedPeer(snapB, idA) && peerConnectionType(snapA, idB) == "Relayed" &&
			peerConnectionType(snapB, idA) == "Relayed" && relayNode.Snapshot().Relay.Circuits > 0
	}); err != nil {
		status, summary := classifyFailure(err)
		finishLabStage(&stage, emit, status, "A two-sided authenticated Relayed target path was not observed: "+errorCode(err), []string{summary})
		return
	}
	stage.ProgressDone, stage.Summary = 4, "A real Relay circuit is active; checking Control, Ping, and Chat in both directions."
	emit(stage)
	if err = validateApplicationPair(ctx, []*node.Node{a, b}, []peer.ID{idB, idA}, "Relayed"); err != nil {
		finishLabStage(&stage, emit, Fail, "The authenticated Relay path failed an application check: "+errorCode(err), nil)
		return
	}
	stage.ProgressDone = stage.ProgressTotal - 1
	finishLabStage(&stage, emit, Pass, "LOCAL · authenticated libp2p Relay fallback PASS · Control, bidirectional Ping and Chat PASS", []string{
		fmt.Sprintf("The temporary third Core held %d reservations and recorded %d active circuit(s).", relayNode.Snapshot().Relay.Reservations, relayNode.Snapshot().Relay.Circuits),
		"Both participants held live, expiring reservations when the authenticated target path was tested.",
		"Both target connections were actually Relayed; direct dialing and DCUtR were disabled in this isolated transport control.",
		"Control, Ping, and the bounded diagnostic Chat message passed in both directions over Circuit Relay v2.",
		"This Core transport control does not itself create an Invite session or prove v7 session proof; v7 candidate eligibility is reported separately.",
		"LOCAL loopback evidence only; this is not WAN/NAT reachability evidence."})
}

func runV7RelayCandidateStage(parent context.Context, started time.Time, emit ProgressFunc) {
	stage := beginStage("v7-relay-candidate", "Invite v7 Relay candidate eligibility", started)
	stage.ProgressKnown, stage.ProgressDone, stage.ProgressTotal = true, 0, 5
	stage.Summary = "Starting a temporary local relay and two isolated participants."
	emit(stage)
	var cleanupErr error
	defer func() { finalizeLabStageAfterCleanup(&stage, emit, cleanupErr) }()
	ctx, cancel := context.WithTimeout(parent, invite.InteractiveV7ConnectWindow)
	defer cancel()
	tempDir, err := os.MkdirTemp("", "pornaul-connectivity-relay-lab-")
	if err != nil {
		stage.Status, stage.Summary = classifyFailure(err)
		return
	}
	defer func() { cleanupErr = errors.Join(cleanupErr, os.RemoveAll(tempDir)) }()
	keyR, _, err := newEphemeralKey()
	if err != nil {
		stage.Status, stage.Summary = classifyFailure(err)
		return
	}
	relayNode, err := node.StartWithOptions(ctx, keyR, node.Options{ListenAddresses: []string{"/ip4/127.0.0.1/tcp/0"},
		RegistryPath: filepath.Join(tempDir, "relay-registry.json"), Relay: true, RelayDiagnostic: true,
		PortMappingMode: "disabled", STUNMode: "disabled", ExternalSTUN: node.ExternalSTUNPolicy{Mode: "disabled"}})
	if err != nil {
		stage.Status, stage.Summary = classifyFailure(err)
		return
	}
	defer func() { cleanupErr = errors.Join(cleanupErr, relayNode.Close()) }()
	stage.ProgressDone = 1
	stage.Summary = "Temporary relay service started; preparing reserved participant paths."
	emit(stage)
	keyA, idA, err := newEphemeralKey()
	if err != nil {
		stage.Status, stage.Summary = classifyFailure(err)
		return
	}
	keyB, idB, err := newEphemeralKey()
	if err != nil {
		stage.Status, stage.Summary = classifyFailure(err)
		return
	}
	base := node.Options{ListenAddresses: []string{"/ip4/127.0.0.1/tcp/0"}, RelayDiagnostic: true,
		ForceRelay: relayNode.ListenAddresses()[0], RelayOnlyPeer: relayNode.PeerID(),
		DisableHolePunching: true, PortMappingMode: "disabled", RelayMode: "disabled", STUNMode: "disabled",
		ExternalSTUN: node.ExternalSTUNPolicy{Mode: "disabled"}, Version: "connectivity-lab"}
	base.RegistryPath = filepath.Join(tempDir, "a-registry.json")
	a, err := node.StartWithOptions(ctx, keyA, base)
	if err != nil {
		stage.Status, stage.Summary = classifyFailure(err)
		return
	}
	defer func() { cleanupErr = errors.Join(cleanupErr, a.Close()) }()
	base.RegistryPath = filepath.Join(tempDir, "b-registry.json")
	b, err := node.StartWithOptions(ctx, keyB, base)
	if err != nil {
		stage.Status, stage.Summary = classifyFailure(err)
		return
	}
	defer func() { cleanupErr = errors.Join(cleanupErr, b.Close()) }()
	stage.ProgressDone = 2
	stage.Summary = "Waiting for both real Relay reservations in the isolated fixture."
	emit(stage)
	if err = waitContext(ctx, localSetupWait, func() bool {
		return a.Snapshot().Relay.ForcedAddress != "" && b.Snapshot().Relay.ForcedAddress != "" && relayNode.Snapshot().Relay.Reservations >= 2
	}); err != nil {
		stage.Status, stage.Summary = Unknown, "The isolated Relay reservation was not available: "+errorCode(err)
		return
	}
	inviteURI, inviter, err := a.CreateInteractiveInviteV7(ctx)
	if err != nil {
		stage.Status, stage.Summary = classifyFailure(err)
		return
	}
	signedInvite, err := invite.ParseInteractiveInviteV7URI(inviteURI)
	if err != nil {
		finishLabStage(&stage, emit, Unknown, "The signed v7 Invite could not be inspected safely: "+errorCode(err), nil)
		return
	}
	if !hasSignedRelayCandidate(signedInvite) {
		stage.Status, stage.Summary = NotRun, "Live diagnostic reservations were absent from the signed v7 endpoint set; no v7 Relay dial was attempted."
		stage.Details = []string{"The temporary participant had a real expiring ForceRelay reservation, but the signed v7 candidate state did not contain a Relay endpoint.",
			"Production candidate collection intentionally excludes forced diagnostic Relay addresses so local-only hints cannot be represented as user-facing reachability claims.",
			"This confirms the v7 Relay fallback cannot be validated using this diagnostic-only fixture; it does not establish a production Relay defect.",
			"The separate authenticated libp2p Relay transport control passed/failed independently in the preceding stage."}
		return
	}
	acceptURI, responder, err := b.ProcessInteractiveInviteV7(ctx, inviteURI, idA)
	if err != nil {
		stage.Status, stage.Summary = classifyFailure(err)
		return
	}
	stage.ProgressDone = 3
	stage.Summary = "Signed v7 messages exchanged; verifying actual target path and proof."
	emit(stage)
	if _, _, err = a.ProcessInteractiveInviteV7(ctx, acceptURI, idB); err != nil {
		stage.Status, stage.Summary = classifyFailure(err)
		return
	}
	var relayPathObserved, authenticated bool
	err = waitContext(ctx, invite.InteractiveV7ConnectWindow, func() bool {
		snapA, snapB := a.Snapshot(), b.Snapshot()
		pathA, _ := authenticatedPath(snapA, idB)
		pathB, _ := authenticatedPath(snapB, idA)
		if pathA == "libp2p-relay-v2" || pathB == "libp2p-relay-v2" || peerConnectionType(snapA, idB) == "Relayed" || peerConnectionType(snapB, idA) == "Relayed" {
			relayPathObserved = true
		}
		left, right := sessionByID(snapA.InteractiveSessions, inviter.ID), sessionByID(snapB.InteractiveSessions, responder.ID)
		authenticated = left.State == "session authenticated" && left.ProofState == "response verified locally" && right.ProofState == "response sent · peer receipt unknown"
		return authenticated && connectedPeer(snapA, idB) && connectedPeer(snapB, idA)
	})
	if err != nil || !authenticated {
		stage.Status = Unknown
		if err != nil {
			stage.Summary = "No authenticated v7 target session was observed in the isolated Relay fixture: " + errorCode(err)
		} else {
			stage.Summary = "Session proof state did not reach its expected local terminal states."
		}
		return
	}
	if !relayPathObserved {
		stage.Status, stage.Summary = NotRun, "This isolated diagnostic Relay reservation was not an eligible candidate in the standard v7 snapshot; no authenticated v7 Relay attempt was observed."
		stage.Details = []string{"The temporary Relay service and both diagnostic reservations were live, but this local fixture uses RelayDiagnostic/ForceRelay options.",
			"Production v7 candidate discovery intentionally excludes forced diagnostic Relay addresses. They must not be signed as user-facing reachability claims.",
			"The authenticated target path observed was " + peerConnectionType(a.Snapshot(), idB) + "/" + peerConnectionType(b.Snapshot(), idA) + "; reservation presence alone is not a Relay result.",
			"A production-policy Relay test requires a genuinely eligible signed reservation/address or a consenting reachable third peer. Neither was available to this LOCAL self-test."}
		return
	}
	for _, pair := range []struct {
		from *node.Node
		to   peer.ID
	}{{a, idB}, {b, idA}} {
		if _, err = pair.from.ControlState(ctx, pair.to); err != nil {
			stage.Status, stage.Summary = Fail, "Authenticated Relay path did not pass Control: "+errorCode(err)
			return
		}
		if _, err = pair.from.Ping(ctx, pair.to); err != nil {
			stage.Status, stage.Summary = Fail, "Authenticated Relay path did not pass Ping: "+errorCode(err)
			return
		}
		msg, chatErr := pair.from.SendChat(ctx, pair.to, "Connectivity Lab Relay check")
		if chatErr != nil || msg.Status != "delivered" {
			stage.Status, stage.Summary = Fail, "Authenticated Relay path did not deliver diagnostic Chat."
			return
		}
	}
	stage.ProgressDone = stage.ProgressTotal - 1
	finishLabStage(&stage, emit, Pass, "LOCAL · authenticated Invite v7 target path used the signed Relay candidate · session proof, Control, bidirectional Ping and Chat PASS", []string{
		"A live Relay reservation was present in the signed v7 endpoint set and the authenticated target path was observed as Relayed on both sides.",
		"Session proof was verified locally by the Invite creator; responder records a successful proof response write with remote receipt unknown.",
		"Control, Ping, and Chat passed in both directions over the authenticated Relayed path.",
		"DCUtR is tested independently in the next stage. This controlled loopback result is not WAN/NAT evidence."})
}

func runDCUtRStage(parent context.Context, started time.Time, emit ProgressFunc) {
	stage := beginStage("dcutr", "Isolated DCUtR upgrade and Direct retention", started)
	stage.ProgressKnown, stage.ProgressTotal = true, 5
	stage.Summary = "Starting a temporary Relay and isolated loopback DCUtR peers."
	emit(stage)
	var cleanupErr error
	defer func() { finalizeLabStageAfterCleanup(&stage, emit, cleanupErr) }()
	ctx, cancel := context.WithTimeout(parent, invite.InteractiveV7ConnectWindow)
	defer cancel()
	tempDir, err := os.MkdirTemp("", "pornaul-connectivity-dcutr-lab-")
	if err != nil {
		finishLabStage(&stage, emit, Unknown, "Temporary DCUtR fixture setup failed: "+errorCode(err), nil)
		return
	}
	defer func() { cleanupErr = errors.Join(cleanupErr, os.RemoveAll(tempDir)) }()
	keyR, _, err := newEphemeralKey()
	if err != nil {
		finishLabStage(&stage, emit, Unknown, "Temporary Relay identity setup failed.", nil)
		return
	}
	relayNode, err := node.StartWithOptions(ctx, keyR, node.Options{ListenAddresses: []string{"/ip4/127.0.0.1/tcp/0"},
		RegistryPath: filepath.Join(tempDir, "relay.json"), Relay: true, RelayDiagnostic: true,
		PortMappingMode: "disabled", STUNMode: "disabled", ExternalSTUN: node.ExternalSTUNPolicy{Mode: "disabled"}})
	if err != nil {
		finishLabStage(&stage, emit, Unknown, "Temporary Relay service could not start: "+errorCode(err), nil)
		return
	}
	defer func() { cleanupErr = errors.Join(cleanupErr, relayNode.Close()) }()
	keyA, idA, err := newEphemeralKey()
	if err != nil {
		finishLabStage(&stage, emit, Unknown, "Temporary participant identity setup failed.", nil)
		return
	}
	keyB, idB, err := newEphemeralKey()
	if err != nil {
		finishLabStage(&stage, emit, Unknown, "Temporary participant identity setup failed.", nil)
		return
	}
	options := node.Options{ListenAddresses: []string{"/ip4/127.0.0.1/tcp/0"}, RelayDiagnostic: true,
		ForceRelay: relayNode.ListenAddresses()[0], RelayOnlyPeer: relayNode.PeerID(), HolePunchLocalTest: true,
		PortMappingMode: "disabled", RelayMode: "disabled", STUNMode: "disabled",
		ExternalSTUN: node.ExternalSTUNPolicy{Mode: "disabled"}, Version: "connectivity-lab"}
	options.RegistryPath = filepath.Join(tempDir, "a.json")
	a, err := node.StartWithOptions(ctx, keyA, options)
	if err != nil {
		finishLabStage(&stage, emit, Unknown, "Temporary participant Core could not start: "+errorCode(err), nil)
		return
	}
	defer func() { cleanupErr = errors.Join(cleanupErr, a.Close()) }()
	options.RegistryPath = filepath.Join(tempDir, "b.json")
	b, err := node.StartWithOptions(ctx, keyB, options)
	if err != nil {
		finishLabStage(&stage, emit, Unknown, "Temporary participant Core could not start: "+errorCode(err), nil)
		return
	}
	defer func() { cleanupErr = errors.Join(cleanupErr, b.Close()) }()
	stage.ProgressDone, stage.Summary = 2, "Waiting for real Relay reservations before the independent DCUtR control."
	emit(stage)
	if err = waitContext(ctx, localSetupWait, func() bool {
		return a.Snapshot().Relay.ForcedAddress != "" && b.Snapshot().Relay.ForcedAddress != "" && relayNode.Snapshot().Relay.Reservations >= 2
	}); err != nil {
		finishLabStage(&stage, emit, NotRun, "No live reservation was available for this DCUtR fixture: "+errorCode(err), nil)
		return
	}
	stage.ProgressDone, stage.Summary = 3, "Connecting through the third Core and waiting for the bounded libp2p DCUtR tracer."
	emit(stage)
	if err = a.AddEntryPoint(ctx, b.Snapshot().Relay.ForcedAddress); err != nil {
		finishLabStage(&stage, emit, Fail, "Initial Relay circuit setup failed: "+errorCode(err), nil)
		return
	}
	if err = waitContext(ctx, invite.InteractiveV7ConnectWindow, func() bool {
		return a.Snapshot().HolePunch.Successes+b.Snapshot().HolePunch.Successes > 0 && directPeer(a.Snapshot(), idB) && directPeer(b.Snapshot(), idA)
	}); err != nil {
		status := Unknown
		summary := "Tracer-confirmed DCUtR completion was not observed: " + errorCode(err)
		if !errors.Is(err, context.Canceled) && a.Snapshot().HolePunch.Attempts+b.Snapshot().HolePunch.Attempts > 0 {
			status, summary = Fail, "DCUtR ran but did not establish a Direct connection: "+errorCode(err)
		}
		finishLabStage(&stage, emit, status, summary, []string{"An ordinary Direct connection without a successful DCUtR tracer event is not reported as DCUtR PASS."})
		return
	}
	stage.ProgressDone, stage.Summary = 4, "Tracer-confirmed Direct is active; shutting down only the temporary Relay and checking that Direct remains."
	emit(stage)
	if err = relayNode.Close(); err != nil {
		finishLabStage(&stage, emit, Fail, "Temporary Relay shutdown failed: "+errorCode(err), nil)
		return
	}
	if err = waitContext(ctx, invite.InteractiveV7ConnectWindow, func() bool {
		return directPeer(a.Snapshot(), idB) && directPeer(b.Snapshot(), idA)
	}); err != nil {
		finishLabStage(&stage, emit, Fail, "Direct did not remain available after the temporary Relay service stopped: "+errorCode(err), []string{
			directStateSummary(a.Snapshot(), idB),
			directStateSummary(b.Snapshot(), idA),
		})
		return
	}
	if err = validateApplicationPair(ctx, []*node.Node{a, b}, []peer.ID{idB, idA}, "Direct"); err != nil {
		finishLabStage(&stage, emit, Fail, "Retained Direct failed an application check: "+errorCode(err), []string{
			"Sanitized local diagnostic: " + safeText(err.Error()),
			directStateSummary(a.Snapshot(), idB),
			directStateSummary(b.Snapshot(), idA),
		})
		return
	}
	stage.ProgressDone = stage.ProgressTotal - 1
	finishLabStage(&stage, emit, Pass, "LOCAL · tracer-confirmed DCUtR Direct survived temporary Relay shutdown · Control, bidirectional Ping and Chat PASS", []string{
		"Two ephemeral Core peers used a third temporary Core with live Relay reservations; the DCUtR tracer confirmed a Direct upgrade.",
		"The temporary Relay service was stopped after the Direct upgrade. Both peers retained a Direct connection and passed Control, Ping, and diagnostic Chat in both directions.",
		directStateSummary(a.Snapshot(), idB), directStateSummary(b.Snapshot(), idA),
		"This is an isolated Host-level check; it does not claim Invite v7 proof or WAN/NAT reachability."})
}

func finishLabStage(stage *Stage, _ ProgressFunc, status Status, summary string, details []string) {
	stage.Status, stage.Summary = status, summary
	stage.Details = append([]string(nil), details...)
}

func finalizeLabStageAfterCleanup(stage *Stage, emit ProgressFunc, cleanupErr error) {
	if cleanupErr != nil {
		stage.Status = Fail
		stage.Summary = "Temporary test resources did not clean up successfully."
		stage.Details = append(stage.Details, "Cleanup error category: "+errorCode(fmt.Errorf("cleanup-failed: %w", cleanupErr))+".")
	} else {
		stage.Details = append(stage.Details, "All stage-owned Cores, listeners, workers, reservations, and temporary files were released before this result was reported.")
	}
	if stage.Status == Running {
		stage.Status = Unknown
		stage.Summary = "The diagnostic stopped before it produced a terminal result."
	}
	if cleanupErr == nil && stage.ProgressKnown && stage.ProgressDone < stage.ProgressTotal {
		stage.ProgressDone++ // cleanup is the final counted stage operation
	}
	*stage = completeStage(*stage, time.Now())
	if emit != nil {
		emit(cloneStage(*stage))
	}
}

func directPeer(snapshot node.Snapshot, id peer.ID) bool {
	for _, summary := range snapshot.KnownPeers {
		if summary.PeerID == id {
			return summary.DirectConnections > 0
		}
	}
	return false
}

func directStateSummary(snapshot node.Snapshot, id peer.ID) string {
	for _, summary := range snapshot.KnownPeers {
		if summary.PeerID == id {
			return fmt.Sprintf("Direct-retention snapshot: connected=%t path=%s direct-connections=%d relayed-connections=%d.",
				summary.Connected, nonempty(summary.ConnectionType), summary.DirectConnections, summary.RelayedConnections)
		}
	}
	return "Direct-retention snapshot: target peer state is unavailable."
}

func validateApplicationPair(ctx context.Context, nodes []*node.Node, peers []peer.ID, expectedPath string) error {
	return validateApplicationPairProgress(ctx, nodes, peers, expectedPath, nil)
}

func validateApplicationPairProgress(ctx context.Context, nodes []*node.Node, peers []peer.ID, expectedPath string, progress func(int, string)) error {
	done := 0
	for i, current := range nodes {
		target := peers[i]
		if expectedPath != "" && !pathMatches(peerConnectionType(current.Snapshot(), target), expectedPath) {
			return fmt.Errorf("application-path-changed: expected %s", expectedPath)
		}
		if _, err := current.ControlState(ctx, target); err != nil {
			return fmt.Errorf("control-failed: %w", err)
		}
		done++
		if progress != nil {
			progress(done, "Control passed for one participant; checking Ping")
		}
		if _, err := current.Ping(ctx, target); err != nil {
			return fmt.Errorf("ping-failed: %w", err)
		}
		done++
		if progress != nil {
			progress(done, "Ping passed in one direction; checking diagnostic Chat")
		}
		message, err := current.SendChat(ctx, target, "Connectivity Lab agreed diagnostic check")
		if err != nil || message.Status != "delivered" {
			return errors.Join(errors.New("chat-not-delivered"), err)
		}
		done++
		if progress != nil {
			progress(done, "Control, Ping, and diagnostic Chat passed for one participant")
		}
		if expectedPath != "" && !pathMatches(peerConnectionType(current.Snapshot(), target), expectedPath) {
			return fmt.Errorf("application-path-changed: expected %s", expectedPath)
		}
	}
	return nil
}

func pathMatches(actual, expected string) bool {
	actual = strings.ToLower(actual)
	switch expected {
	case "Direct":
		return strings.Contains(actual, "direct")
	case "Relayed":
		return strings.Contains(actual, "relayed") && !strings.Contains(actual, "direct")
	default:
		return actual == strings.ToLower(expected)
	}
}

func runNATStage(ctx context.Context, current InspectorCore, emit ProgressFunc) {
	stage := beginStage("nat-discovery", "NAT discovery and observations", time.Now())
	stage.Summary = "Reading the current profile's NAT Inspector under its configured policy."
	emit(stage)
	if ctx.Err() != nil {
		stage.Status, stage.Summary = Unknown, "NAT discovery was not started because the Full Test was canceled."
		stage = completeStage(stage, time.Now())
		emit(stage)
		return
	}
	quick, err := current.NATInspectorTest(ctx, false)
	if err != nil {
		stage.Status, stage.Summary = Unknown, "NAT Inspector snapshot unavailable: "+errorCode(err)
		stage.Details = append(stage.Details, "Sanitized diagnostic error: "+safeText(err.Error()))
		stage = completeStage(stage, time.Now())
		emit(stage)
		return
	}
	stage.Details = inspectorDetails(quick.Report)
	beforeActive := current.Snapshot()
	full, err := current.NATInspectorTest(ctx, true)
	if err != nil {
		stage.Status, stage.Summary = Unknown, "Active discovery could not start under the existing policy: "+errorCode(err)
		stage.Details = append(stage.Details, "Sanitized diagnostic error: "+safeText(err.Error()))
		stage = completeStage(stage, time.Now())
		emit(stage)
		return
	}
	ownedInspectorRun := full.StartedByCaller
	started := time.Now()
	for full.State == "running" {
		stage.Status, stage.Summary = Running, "Bounded external observations are running under the existing STUN policy; reachability is not inferred from a response."
		stage.ElapsedMillis = time.Since(started).Milliseconds()
		emit(stage)
		select {
		case <-ctx.Done():
			partial := current.NATInspectorStatus()
			stage.Details = inspectorDetails(partial.Report)
			if ownedInspectorRun {
				cancelAccepted := current.CancelNATInspector()
				if !cancelAccepted || waitNATInspectorStop(current, full.RunID) {
					stage.Status, stage.Summary = Unknown, "This test canceled its own active discovery; partial local observations are retained and the Inspector worker stopped."
				} else {
					stage.Status, stage.Summary = Unknown, "This test requested cancellation of its own discovery, but worker shutdown was not confirmed before the bounded cleanup deadline."
				}
			} else {
				stage.Status, stage.Summary = Unknown, "Stopped waiting for an existing NAT Inspector run without canceling that operation; partial local observations are retained."
			}
			stage = completeStage(stage, time.Now())
			emit(stage)
			return
		case <-time.After(500 * time.Millisecond):
		}
		full = current.NATInspectorStatus()
	}
	hairpin, hairpinOwned, hairpinFinished, hairpinWaited := awaitFullTestHairpinResult(
		ctx, ownedInspectorRun, beforeActive, current.Snapshot, ownedHairpinWaitLimit,
		func(elapsed time.Duration) {
			stage.Status = Running
			stage.Summary = "Waiting for the bounded hairpin check started by this Full Test's own observation; no reachability is inferred."
			stage.ElapsedMillis = time.Since(started).Milliseconds()
			stage.Details = []string{fmt.Sprintf("Hairpin result wait: %s of the existing bounded check window.", elapsed.Round(100*time.Millisecond))}
			emit(stage)
		})
	if hairpinOwned && !hairpinFinished {
		stage.Status = Unknown
		if ctx.Err() != nil {
			stage.Summary = "Full Test was canceled while waiting for its own bounded hairpin result; partial diagnostics are retained."
		} else {
			stage.Summary = "The Full Test's bounded hairpin worker did not publish a terminal result within its expected limit; support remains UNKNOWN."
		}
		stage.Details = append(inspectorDetails(current.NATInspectorStatus().Report),
			"Own-mapping hairpin check remains in progress after the bounded wait. The Full Test does not classify that as unsupported.")
		stage = completeStage(stage, time.Now())
		emit(stage)
		return
	}
	if hairpinOwned {
		full = current.NATInspectorStatus()
	}
	stage.Details = inspectorDetails(full.Report)
	if hairpinOwned {
		stage.Details = append(stage.Details, fmt.Sprintf("Hairpin check started during this Full Test: status=%s, confidence=%s, same network generation=%t; %s; waited=%s.",
			nonempty(hairpin.Status), nonempty(hairpin.Confidence), hairpin.NetworkGeneration == beforeActive.Network.Generation,
			safeText(nonempty(hairpin.Reason)), hairpinWaited.Round(100*time.Millisecond)))
	}
	switch full.State {
	case "complete":
		stage.Status, stage.Summary = Pass, "NAT diagnostics completed. External observation does not prove inbound reachability or target-specific mapping."
	case "canceled":
		stage.Status, stage.Summary = Unknown, "NAT diagnostics were canceled by the running Core or user."
	case "inconclusive", "unavailable":
		stage.Status, stage.Summary = Unknown, "NAT observations were insufficient for a reliable classification."
	default:
		stage.Status, stage.Summary = Unknown, "NAT Inspector returned an unrecognized state; no NAT classification is made."
	}
	stage = completeStage(stage, time.Now())
	emit(stage)
}

func awaitFullTestHairpinResult(ctx context.Context, ownsInspectorRun bool, before node.Snapshot, read func() node.Snapshot,
	maxWait time.Duration, progress func(time.Duration)) (fact node.NATDiscoveryFact, owned, finished bool, waited time.Duration) {
	snapshot := read()
	fact = snapshot.NATDiscovery.Hairpin
	if !ownsInspectorRun || !fullTestOwnsHairpinCheck(before, snapshot) {
		return fact, false, true, 0
	}
	owned = true
	generation := snapshot.Network.Generation
	if fact.Status != "checking" || fact.NetworkGeneration != generation {
		return fact, owned, true, 0
	}
	if ctx == nil {
		return fact, owned, false, 0
	}
	if maxWait <= 0 {
		return fact, owned, false, 0
	}
	startedWait := time.Now()
	deadline := time.NewTimer(maxWait)
	ticker := time.NewTicker(100 * time.Millisecond)
	defer deadline.Stop()
	defer ticker.Stop()
	for fact.Status == "checking" && fact.NetworkGeneration == generation {
		select {
		case <-ctx.Done():
			return fact, owned, false, time.Since(startedWait)
		case <-deadline.C:
			snapshot = read()
			fact = snapshot.NATDiscovery.Hairpin
			return fact, owned, fact.Status != "checking" || fact.NetworkGeneration != generation || snapshot.Network.Generation != generation, time.Since(startedWait)
		case <-ticker.C:
			snapshot = read()
			fact = snapshot.NATDiscovery.Hairpin
			if progress != nil {
				progress(time.Since(startedWait))
			}
		}
	}
	return fact, owned, true, time.Since(startedWait)
}

func fullTestOwnsHairpinCheck(before, after node.Snapshot) bool {
	fact := after.NATDiscovery.Hairpin
	if before.Network.Generation == 0 || after.Network.Generation != before.Network.Generation ||
		fact.Status == "" || fact.Provenance != "shared-socket-self-nonce" ||
		fact.NetworkGeneration != after.Network.Generation || fact.SocketGeneration == 0 || fact.ObservedAt.IsZero() {
		return false
	}
	for _, observation := range after.ExternalSTUN.Observations {
		if observation.Status != "observed · unverified" || observation.Checked.IsZero() ||
			!observation.Checked.Equal(fact.ObservedAt) || observation.NetworkGeneration != fact.NetworkGeneration ||
			observation.SocketGeneration != fact.SocketGeneration || observation.SocketID == "" {
			continue
		}
		foundBefore := false
		for _, previous := range before.ExternalSTUN.Observations {
			if previous.SocketID == observation.SocketID && previous.SocketGeneration == observation.SocketGeneration &&
				previous.NetworkGeneration == observation.NetworkGeneration && previous.Checked.Equal(observation.Checked) &&
				previous.Endpoint == observation.Endpoint {
				foundBefore = true
				break
			}
		}
		if !foundBefore {
			return true
		}
	}
	return false
}

func waitNATInspectorStop(current InspectorCore, runID string) bool {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for {
		status := current.NATInspectorStatus()
		if status.State != "running" || status.RunID != runID {
			return true
		}
		select {
		case <-ctx.Done():
			return false
		case <-ticker.C:
		}
	}
}

func coreDetails(s node.Snapshot) []string {
	transports, families := map[string]int{}, map[string]bool{}
	for _, raw := range s.ListeningAddresses {
		address, err := multiaddr.NewMultiaddr(raw)
		if err != nil {
			continue
		}
		if _, err := address.ValueForProtocol(multiaddr.P_IP4); err == nil {
			families["IPv4"] = true
		}
		if _, err := address.ValueForProtocol(multiaddr.P_IP6); err == nil {
			families["IPv6"] = true
		}
		for _, proto := range []struct {
			code int
			name string
		}{{multiaddr.P_TCP, "TCP"}, {multiaddr.P_UDP, "UDP"}, {multiaddr.P_WS, "WebSocket"}, {multiaddr.P_WSS, "WSS"}, {multiaddr.P_WEBRTC_DIRECT, "WebRTC Direct"}, {multiaddr.P_QUIC_V1, "QUIC"}} {
			if _, err := address.ValueForProtocol(proto.code); err == nil {
				transports[proto.name]++
			}
		}
	}
	familyNames := []string{}
	if families["IPv4"] {
		familyNames = append(familyNames, "IPv4")
	}
	if families["IPv6"] {
		familyNames = append(familyNames, "IPv6")
	}
	if len(familyNames) == 0 {
		familyNames = append(familyNames, "no classified listener family")
	}
	transportNames := []string{}
	for name, count := range transports {
		transportNames = append(transportNames, fmt.Sprintf("%s=%d", name, count))
	}
	if len(transportNames) == 0 {
		transportNames = append(transportNames, "none detected")
	}
	return []string{fmt.Sprintf("Core network monitor: %s; generation known: %t.", nonempty(s.Network.State), s.Network.Generation > 0),
		fmt.Sprintf("Local identity loaded: %t (identifier omitted from report).", s.PeerID != ""),
		fmt.Sprintf("Protocol readiness: Control=%t, DHT=%t; listening sockets=%d.", s.ControlReady, s.DHTServing, len(s.ListeningAddresses)),
		"Listener families: " + strings.Join(familyNames, ", ") + ". Transports: " + strings.Join(transportNames, ", ") + ".",
		fmt.Sprintf("Relay: mode=%s, service=%s, confirmed reservations=%d; coordination candidates=%d.", nonempty(s.Relay.Mode), nonempty(s.Relay.ServiceStatus), s.Relay.Reservations, s.CoordinationCoordinators),
		fmt.Sprintf("Port mapping: mode=%s, gateway=%s, active mappings=%d; Recovery=%s with %d candidates.", nonempty(s.PortMapping.Mode), nonempty(s.PortMapping.GatewayStatus), s.PortMapping.ActiveMappings, nonempty(s.Recovery.State), s.Recovery.Candidates),
		fmt.Sprintf("Current v7 sessions=%d; no peer identifiers or endpoint addresses are exported.", countV7(s.InteractiveSessions))}
}

func inspectorDetails(r node.NATInspectorReport) []string {
	details := []string{fmt.Sprintf("Inspector state=%s; confidence=%s; network generation present=%t.", nonempty(r.State), nonempty(r.Confidence), r.NetworkGeneration > 0),
		familyDetails("IPv4", r.IPv4), familyDetails("IPv6", r.IPv6),
		fmt.Sprintf("Hairpin: %s (%s); port mapping: mode=%s, gateway=%s, active=%d.", factValue(r.Hairpin), nonempty(r.Hairpin.Reason), nonempty(r.PortMapping.Mode), nonempty(r.PortMapping.GatewayStatus), r.PortMapping.ActiveMappings),
		fmt.Sprintf("Candidates: local=%d, remote=%d, expired=%d, unknown freshness=%d, network generation mismatch=%d, socket generation mismatch=%d.", r.CandidateState.FreshLocal, r.CandidateState.FreshRemote, r.CandidateState.Expired, r.CandidateState.UnknownFreshness, r.CandidateState.NetworkGenerationMismatch, r.CandidateState.SocketGenerationMismatch),
		fmt.Sprintf("STUN policy: internal=%s/%s (%d fresh), external=%s/%s (%d fresh).", nonempty(r.STUN.InternalMode), nonempty(r.STUN.InternalState), r.STUN.InternalFreshCount, nonempty(r.STUN.ExternalMode), nonempty(r.STUN.ExternalState), r.STUN.ExternalFreshCount)}
	for _, limit := range r.Limitations {
		details = append(details, "Limitation: "+safeText(limit))
	}
	for _, capability := range r.Capabilities {
		if strings.HasPrefix(capability.Name, "predictor-") || capability.Name == "predictive-traversal" {
			details = append(details, fmt.Sprintf("Strategy %s: supported=%t enabled=%t available=%t eligibility=%s reason=%s.", safeText(capability.Name), capability.Supported, capability.Enabled, capability.Available, nonempty(capability.Eligibility), nonempty(capability.Reason)))
		}
	}
	return details
}

func familyDetails(name string, family node.NATFamilyDiscovery) string {
	values := []string{}
	if len(family.Transports) == 0 {
		values = append(values, "no transport observations")
	}
	for _, transport := range family.Transports {
		values = append(values, fmt.Sprintf("%s mapping=%s/%s filtering=%s/%s stability=%s/%s",
			safeText(transport.Transport), factValue(transport.Mapping), nonempty(transport.Mapping.Confidence),
			factValue(transport.Filtering), nonempty(transport.Filtering.Confidence),
			factValue(transport.EndpointStability), nonempty(transport.EndpointStability.Confidence)))
	}
	return name + ": " + strings.Join(values, "; ") + "."
}

func newEphemeralKey() (libcrypto.PrivKey, peer.ID, error) {
	key, _, err := libcrypto.GenerateEd25519Key(rand.Reader)
	if err != nil {
		return nil, "", errors.New("temporary-identity-generation-failed")
	}
	id, err := peer.IDFromPrivateKey(key)
	if err != nil {
		return nil, "", errors.New("temporary-peer-id-derivation-failed")
	}
	return key, id, nil
}

func waitContext(parent context.Context, maxDuration time.Duration, condition func() bool) error {
	ctx, cancel := context.WithTimeout(parent, maxDuration)
	defer cancel()
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for {
		if condition() {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}

func connectedPeer(s node.Snapshot, id peer.ID) bool {
	for _, p := range s.KnownPeers {
		if p.PeerID == id {
			return p.Connected
		}
	}
	return false
}
func peerConnectionType(s node.Snapshot, id peer.ID) string {
	for _, p := range s.KnownPeers {
		if p.PeerID == id {
			return p.ConnectionType
		}
	}
	return ""
}
func authenticatedTransport(s node.Snapshot, id peer.ID) string {
	t, _ := authenticatedPath(s, id)
	return t
}
func authenticatedPath(s node.Snapshot, id peer.ID) (string, string) {
	for _, p := range s.KnownPeers {
		if p.PeerID == id && p.Connected {
			for _, c := range p.ActiveConnections {
				if c.Transport != "" {
					return canonicalTransport(c.Transport), c.Direction
				}
			}
			for _, path := range p.ActivePaths {
				switch {
				case strings.Contains(path, "relay"):
					return "libp2p-relay-v2", "unknown"
				case strings.Contains(path, "quic"):
					return "libp2p-quic-v1", "unknown"
				case strings.Contains(path, "websocket"):
					return "libp2p-wss", "unknown"
				case strings.Contains(path, "webrtc"):
					return "libp2p-webrtc-direct", "unknown"
				case strings.Contains(path, "tcp"):
					return "libp2p-tcp", "unknown"
				}
			}
		}
	}
	return "", "unknown"
}

func canonicalTransport(value string) string {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "tcp", "libp2p-tcp":
		return "libp2p-tcp"
	case "quic", "quic-v1", "libp2p-quic-v1":
		return "libp2p-quic-v1"
	case "wss", "websocket", "websocket-secure", "libp2p-websocket", "libp2p-wss":
		return "libp2p-wss"
	case "webrtc-direct", "libp2p-webrtc-direct":
		return "libp2p-webrtc-direct"
	case "relay", "circuit-relay-v2", "libp2p-relay-v2":
		return "libp2p-relay-v2"
	default:
		return value
	}
}

func sessionByID(sessions []invite.InteractiveSession, id string) invite.InteractiveSession {
	for _, s := range sessions {
		if s.ID == id {
			return s
		}
	}
	return invite.InteractiveSession{}
}
func firstAddressForPeer(addresses []string, id peer.ID) string {
	for _, raw := range addresses {
		if strings.HasSuffix(raw, "/p2p/"+id.String()) {
			return raw
		}
	}
	return ""
}
func countV7(sessions []invite.InteractiveSession) int {
	count := 0
	for _, s := range sessions {
		if s.ProtocolVersion == invite.InteractiveSessionV7Schema {
			count++
		}
	}
	return count
}
func transportLabel(value string) string {
	switch value {
	case "libp2p-tcp":
		return "TCP"
	case "libp2p-quic-v1":
		return "QUIC"
	case "libp2p-wss":
		return "WSS"
	case "libp2p-webrtc-direct":
		return "WebRTC Direct"
	case "libp2p-relay-v2":
		return "Circuit Relay v2"
	default:
		return "unknown transport"
	}
}
func predictorLabel(value string) string {
	switch value {
	case "n-plus-one", "evm", "psm", "variable-increment", "adaptive-statistical", "combined-portfolio":
		return value
	default:
		return "none/unknown"
	}
}
func classifyFailure(err error) (Status, string) {
	if err == nil {
		return Pass, "complete"
	}
	if errors.Is(err, context.Canceled) {
		return Unknown, "Canceled; temporary resources are being cleaned up."
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return Fail, "Bounded operation expired before authenticated success (deadline-expired)."
	}
	code := errorCode(err)
	if code == "diagnostic-not-applicable" {
		return NotRun, "No policy-eligible signed endpoint exists for this isolated transport test; no connection attempt was made."
	}
	if code == "listener-setup-failed" || code == "network-monitor-not-ready" || code == "temporary-identity-generation-failed" || code == "temporary-peer-id-derivation-failed" || code == "temporary-directory-setup-failed" || code == "test-core-start-failed" || strings.HasPrefix(code, "invite-create-failed") {
		return Unknown, "Local test setup did not reach a network attempt (" + code + ")."
	}
	return Fail, "Local test failed before all required checks passed (" + code + ")."
}
func errorCode(err error) string {
	if err == nil {
		return "none"
	}
	if errors.Is(err, context.Canceled) {
		return "canceled"
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "deadline-expired"
	}
	s := strings.ToLower(err.Error())
	for _, token := range []string{"diagnostic-not-applicable", "network-monitor-not-ready", "temporary-identity-generation-failed", "temporary-peer-id-derivation-failed", "temporary-directory-setup-failed", "test-core-start-failed", "invite-create-failed", "invite-accept-failed", "invite-connect-failed", "proof-or-transport-timeout", "control-failed", "ping-failed", "chat-not-delivered", "application-path-changed", "cleanup-failed", "unexpected-transport", "recovery-timeout", "relay-reservation"} {
		if strings.Contains(s, token) {
			return strings.ReplaceAll(token, "_", "-")
		}
	}
	if strings.Contains(s, "listen") || strings.Contains(s, "bind") {
		return "listener-setup-failed"
	}
	if strings.Contains(s, "candidate") {
		return "candidate-unavailable"
	}
	return "operation-failed"
}
func nonempty(s string) string {
	if strings.TrimSpace(s) == "" {
		return "unknown"
	}
	return safeText(s)
}
func factValue(f node.NATDiscoveryFact) string {
	value := f.Status
	if value == "" {
		value = f.Confidence
	}
	if value == "" {
		return "unknown"
	}
	return safeText(value)
}
func safeText(s string) string {
	s = strings.TrimSpace(strings.ReplaceAll(strings.ReplaceAll(s, "\n", " "), "\r", " "))
	s = multiaddrPattern.ReplaceAllString(s, "[endpoint redacted]")
	s = ipv4Pattern.ReplaceAllString(s, "[address redacted]")
	s = ipv6Pattern.ReplaceAllString(s, "[address redacted]")
	s = peerIDPattern.ReplaceAllString(s, "[peer redacted]")
	s = invitePattern.ReplaceAllString(s, "[invite redacted]")
	s = longTokenPattern.ReplaceAllString(s, "[token redacted]")
	s = credentialPattern.ReplaceAllString(s, "$1=[redacted]")
	if len(s) > 240 {
		s = s[:240]
	}
	return s
}

// SanitizeText redacts common endpoint, identity, Invite and credential forms
// from a technical error before it is displayed in a report.
func SanitizeText(value string) string { return safeText(value) }

func beginStage(id, name string, started time.Time) Stage {
	now := time.Now()
	return Stage{ID: id, Name: name, Status: Running, StartedElapsed: now.Sub(started).Milliseconds(), startedAt: now}
}
func completeStage(s Stage, ended time.Time) Stage {
	if !s.startedAt.IsZero() {
		s.ElapsedMillis = max(int64(0), ended.Sub(s.startedAt).Milliseconds())
	}
	if s.Status == Running {
		s.Status = Pass
	}
	return s
}
func setStage(report *Report, emit ProgressFunc, id string, status Status, summary string) {
	for i := range report.Stages {
		if report.Stages[i].ID == id {
			s := report.Stages[i]
			s.Status, s.Summary = status, summary
			s.StartedElapsed = 0
			s.ElapsedMillis = 0
			report.Stages[i] = s
			if emit != nil {
				emit(cloneStage(s))
			}
			return
		}
	}
}
func cloneStage(s Stage) Stage { s.Details = append([]string(nil), s.Details...); return s }

func sanitizeReport(report Report) Report {
	report.SchemaVersion = SchemaVersion
	switch report.Scope {
	case "LOCAL", "EXISTING PEER", "LOCAL + EXISTING PEER", "LOCAL + EXTERNAL SELF", "LOCAL + EXTERNAL SELF + EXISTING PEER":
	default:
		report.Scope = "UNKNOWN"
	}
	report.Outcome = safeText(report.Outcome)
	if len(report.Stages) > 64 {
		report.Stages = report.Stages[:64]
	}
	clean := make([]Stage, len(report.Stages))
	for i, stage := range report.Stages {
		stage.ID, stage.Name, stage.Summary = safeText(stage.ID), safeText(stage.Name), safeText(stage.Summary)
		switch stage.Status {
		case Pending, Running, Pass, Fail, Skipped, Unknown, NotRun:
		default:
			stage.Status = Unknown
		}
		if len(stage.Details) > 32 {
			stage.Details = stage.Details[:32]
		}
		for j := range stage.Details {
			stage.Details[j] = safeText(stage.Details[j])
		}
		stage.startedAt = time.Time{}
		clean[i] = stage
	}
	report.Stages = clean
	return report
}

// ExportZIP writes a sanitized report and optional already-sanitized recorder
// bundle without overwriting an existing user file.
func ExportZIP(path string, report Report, recorderBundle []byte) error {
	return ExportZIPWithRecorderStatus(path, report, recorderBundle, "No NAT Inspector recorder bundle was supplied for this export.")
}

func ExportZIPWithRecorderStatus(path string, report Report, recorderBundle []byte, recorderStatus string) error {
	if path == "" {
		return errors.New("export path is required")
	}
	if len(recorderBundle) > 5<<20 {
		return errors.New("recorder bundle exceeds the Connectivity Lab export limit")
	}
	report = sanitizeReport(report)
	jsonData, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		return errors.New("could not encode diagnostic report")
	}
	if len(jsonData) > maxReportBytes {
		return errors.New("diagnostic report exceeds the export limit")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return errors.New("could not prepare export directory")
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return fmt.Errorf("create export without overwriting: %w", err)
	}
	defer f.Close()
	zw := zip.NewWriter(f)
	write := func(name string, data []byte) error {
		w, e := zw.Create(name)
		if e != nil {
			return e
		}
		_, e = w.Write(data)
		return e
	}
	if err = write("connectivity-report.json", jsonData); err == nil && len(recorderBundle) > 0 {
		err = write("nat-inspector.zip", recorderBundle)
	} else if err == nil {
		recorderStatus = safeText(recorderStatus)
		if recorderStatus == "" {
			recorderStatus = "No NAT Inspector recorder bundle was available."
		}
		err = write("nat-inspector-status.txt", []byte(recorderStatus+"\n"))
	}
	if closeErr := zw.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		_ = f.Close()
		_ = os.Remove(path)
		return errors.New("could not create diagnostic ZIP")
	}
	info, err := os.Stat(path)
	if err != nil {
		_ = os.Remove(path)
		return errors.New("could not verify diagnostic ZIP")
	}
	if info.Size() > maxBundleBytes {
		_ = os.Remove(path)
		return errors.New("diagnostic ZIP exceeds the export limit")
	}
	return nil
}

func TextReport(report Report) string {
	report = sanitizeReport(report)
	var b strings.Builder
	fmt.Fprintf(&b, "Connectivity Lab · %s · %s\nStarted: %s\n", report.Scope, report.Outcome, report.StartedAt.Local().Format(time.RFC3339))
	if !report.FinishedAt.IsZero() {
		fmt.Fprintf(&b, "Elapsed: %s\n", report.FinishedAt.Sub(report.StartedAt).Round(time.Second))
	}
	for _, stage := range report.Stages {
		fmt.Fprintf(&b, "\n[%s] %s — %s\n", stage.Status, stage.Name, safeText(stage.Summary))
		for _, detail := range stage.Details {
			fmt.Fprintf(&b, "  - %s\n", safeText(detail))
		}
	}
	b.WriteString("\nScope note: LOCAL loopback results do not establish WAN or NAT traversal. External Self-Test runs separate public-endpoint baseline and STUN-derived-only checks with temporary identities on this device; without an independent peer it cannot prove that packets crossed an external NAT. An existing-peer check uses only an already authenticated connection and does not prove cold private-to-private Genesis. Export omits peer IDs, endpoint addresses, Invite values, and credentials.\n")
	return b.String()
}

// ReadBounded reads an existing recorder export into a bounded nested archive.
func ReadBounded(path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, (5<<20)+1))
	if err != nil {
		return nil, err
	}
	if len(data) > 5<<20 {
		return nil, errors.New("recorder bundle is oversized")
	}
	return data, nil
}

func SupportsIPv6Loopback(ctx context.Context) bool {
	var lc net.ListenConfig
	listener, err := lc.Listen(ctx, "tcp6", "[::1]:0")
	if err != nil {
		return false
	}
	_ = listener.Close()
	return true
}
