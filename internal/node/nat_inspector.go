package node

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/multiformats/go-multiaddr"
	"github.com/pornaul/pornaul/internal/invite"
	"github.com/pornaul/pornaul/internal/natinspector"
	"github.com/pornaul/pornaul/internal/natprediction"
)

const natInspectorFullDeadline = 30 * time.Second

type NATInspectorCapability struct {
	Name         string `json:"name"`
	Supported    bool   `json:"supported"`
	Enabled      bool   `json:"enabled"`
	Available    bool   `json:"available"`
	Availability string `json:"availability"`
	Eligibility  string `json:"eligibility"`
	Reason       string `json:"reason"`
}

type NATInspectorReport struct {
	SchemaVersion     int                        `json:"schema_version"`
	Mode              string                     `json:"mode"`
	State             string                     `json:"state"`
	NetworkGeneration uint64                     `json:"network_generation"`
	IPv4              NATFamilyDiscovery         `json:"ipv4"`
	IPv6              NATFamilyDiscovery         `json:"ipv6"`
	Hairpin           NATDiscoveryFact           `json:"hairpin"`
	NestedNAT         NATDiscoveryFact           `json:"nested_nat"`
	ListenerCounts    map[string]int             `json:"listener_counts"`
	LocalCandidates   map[string]int             `json:"fresh_local_candidate_counts"`
	CandidateState    NATInspectorCandidateState `json:"candidate_state"`
	PortMapping       NATInspectorPortMapping    `json:"port_mapping"`
	STUN              NATInspectorSTUN           `json:"stun"`
	Capabilities      []NATInspectorCapability   `json:"capabilities"`
	Confidence        string                     `json:"confidence"`
	Limitations       []string                   `json:"limitations"`
}

type NATInspectorCandidateState struct {
	FreshLocal                int `json:"fresh_local"`
	FreshRemote               int `json:"fresh_remote"`
	Expired                   int `json:"expired"`
	UnknownFreshness          int `json:"unknown_freshness"`
	NetworkGenerationMismatch int `json:"network_generation_mismatch"`
	SocketGenerationMismatch  int `json:"socket_generation_mismatch"`
}

type NATInspectorPortMapping struct {
	Mode            string `json:"mode"`
	GatewayStatus   string `json:"gateway_status"`
	Protocol        string `json:"protocol,omitempty"`
	ActiveMappings  int    `json:"active_mappings"`
	CapabilityCount int    `json:"capability_count"`
}

type NATInspectorSTUN struct {
	InternalMode       string `json:"internal_mode"`
	InternalState      string `json:"internal_state"`
	InternalFreshCount int    `json:"internal_fresh_count"`
	ExternalMode       string `json:"external_mode"`
	ExternalState      string `json:"external_state"`
	ExternalFreshCount int    `json:"external_fresh_count"`
	LastReason         string `json:"last_reason,omitempty"`
}

type NATInspectorStatus struct {
	State           string                      `json:"state"`
	RunID           string                      `json:"run_id,omitempty"`
	StartedMS       int64                       `json:"started_elapsed_ms,omitempty"`
	UpdatedAt       time.Time                   `json:"updated_at,omitempty"`
	Report          NATInspectorReport          `json:"report"`
	Recording       natinspector.RecorderStatus `json:"recording"`
	StartedByCaller bool                        `json:"-"`
}

type natInspectorRuntime struct {
	mu       sync.Mutex
	cancel   context.CancelFunc
	state    string
	runID    string
	started  time.Time
	updated  time.Time
	report   NATInspectorReport
	shutting bool
	recorder *natinspector.Recorder
}

func newNATInspectorRuntime() *natInspectorRuntime {
	return &natInspectorRuntime{state: "idle", recorder: natinspector.NewRecorder()}
}

func (n *Node) NATInspectorTest(ctx context.Context, full bool) (NATInspectorStatus, error) {
	if n == nil || n.ctx == nil || n.ctx.Err() != nil {
		return NATInspectorStatus{}, errors.New("Core is unavailable")
	}
	if n.natInspector == nil {
		return NATInspectorStatus{}, errors.New("NAT Inspector is unavailable")
	}
	if !full {
		report := n.natInspectorReport("quick", "complete")
		return NATInspectorStatus{State: "complete", UpdatedAt: time.Now(), Report: report,
			Recording: n.natInspector.recorder.Status(time.Now())}, nil
	}
	if ctx != nil && ctx.Err() != nil {
		return NATInspectorStatus{}, ctx.Err()
	}
	inspector := n.natInspector
	inspector.mu.Lock()
	if inspector.shutting || n.ctx.Err() != nil {
		inspector.mu.Unlock()
		return NATInspectorStatus{}, errors.New("Core is shutting down")
	}
	if inspector.state == "running" {
		status := n.natInspectorStatusLocked(inspector)
		inspector.mu.Unlock()
		status.Report = n.natInspectorReport(status.Report.Mode, status.State)
		return status, nil
	}
	var random [8]byte
	if _, err := rand.Read(random[:]); err != nil {
		inspector.mu.Unlock()
		return NATInspectorStatus{}, errors.New("could not allocate a local diagnostic session identifier")
	}
	runCtx, cancel := context.WithTimeout(n.ctx, natInspectorFullDeadline)
	inspector.cancel = cancel
	inspector.state = "running"
	inspector.runID = "natdiag-" + hex.EncodeToString(random[:])
	inspector.started, inspector.updated = time.Now(), time.Now()
	inspector.report = n.natInspectorReport("full", "running")
	n.workers.Add(1)
	status := n.natInspectorStatusLocked(inspector)
	status.StartedByCaller = true
	inspector.mu.Unlock()
	go func() {
		defer n.workers.Done()
		defer cancel()
		var runErr error
		if n.externalSTUN == nil {
			runErr = errors.New("shared UDP discovery is unavailable")
		} else if n.externalSTUN.snapshot(time.Now(), n.currentNetworkGeneration(time.Now())).Policy.Mode == "disabled" {
			runErr = errors.New("external STUN policy is disabled")
		} else {
			// Full mode is an explicit user request. It uses only the existing
			// bounded reviewed catalog and existing per-profile allow/deny policy.
			runErr = n.RequestExternalSTUN(runCtx)
		}
		state := "complete"
		if errors.Is(runCtx.Err(), context.Canceled) && n.ctx.Err() == nil {
			state = "canceled"
		} else if errors.Is(runCtx.Err(), context.DeadlineExceeded) {
			state = "inconclusive"
		} else if n.ctx.Err() != nil {
			state = "canceled"
		}
		report := n.natInspectorReport("full", state)
		if runErr != nil {
			report.Limitations = append(report.Limitations, inspectorReason(runErr))
			if state == "complete" {
				state = "inconclusive"
				report.State = state
			}
		}
		inspector.mu.Lock()
		if inspector.runID == status.RunID {
			inspector.state, inspector.report, inspector.updated = state, report, time.Now()
			inspector.cancel = nil
		}
		inspector.mu.Unlock()
	}()
	return status, nil
}

func (n *Node) NATInspectorStatus() NATInspectorStatus {
	if n == nil || n.natInspector == nil {
		return NATInspectorStatus{State: "unavailable", Report: NATInspectorReport{State: "unknown"}}
	}
	n.natInspector.mu.Lock()
	status := n.natInspectorStatusLocked(n.natInspector)
	n.natInspector.mu.Unlock()
	if n.ctx != nil && n.ctx.Err() == nil {
		status.Report = n.natInspectorReport(status.Report.Mode, status.State)
	}
	status.Recording = n.natInspector.recorder.Status(time.Now())
	return status
}

func (n *Node) natInspectorStatusLocked(inspector *natInspectorRuntime) NATInspectorStatus {
	started := int64(0)
	if !inspector.started.IsZero() {
		started = time.Since(inspector.started).Milliseconds()
	}
	return NATInspectorStatus{State: inspector.state, RunID: inspector.runID, StartedMS: started,
		UpdatedAt: inspector.updated, Report: inspector.report}
}

func (n *Node) CancelNATInspector() bool {
	if n == nil || n.natInspector == nil {
		return false
	}
	n.natInspector.mu.Lock()
	cancel := n.natInspector.cancel
	n.natInspector.mu.Unlock()
	if cancel == nil {
		return false
	}
	cancel()
	return true
}

func (n *Node) StartNATDiagnosticRecording() error {
	if n == nil || n.natInspector == nil || n.ctx == nil || n.ctx.Err() != nil {
		return errors.New("Core is unavailable")
	}
	return n.natInspector.recorder.Start(time.Now())
}

func (n *Node) StopNATDiagnosticRecording() natinspector.RecorderStatus {
	if n == nil || n.natInspector == nil {
		return natinspector.RecorderStatus{}
	}
	return n.natInspector.recorder.Stop()
}

func (n *Node) NATDiagnosticRecordingStatus() natinspector.RecorderStatus {
	if n == nil || n.natInspector == nil {
		return natinspector.RecorderStatus{}
	}
	return n.natInspector.recorder.Status(time.Now())
}

func (n *Node) ExportNATDiagnostics(path, revision string) error {
	if n == nil || n.natInspector == nil || n.ctx == nil || n.ctx.Err() != nil {
		return errors.New("Core is unavailable")
	}
	report := n.natInspectorReport("export", "complete")
	events, status := n.natInspector.recorder.Snapshot(time.Now())
	manifest := natinspector.Manifest{GeneratedAt: time.Now().UTC().Format(time.RFC3339Nano), BuildRevision: revision,
		Platform: runtime.GOOS, Architecture: runtime.GOARCH, DroppedEvents: status.DroppedEvents}
	return natinspector.WriteBundle(path, manifest, natInspectorBundleSummary(report, n.wallNow()), events)
}

func natInspectorBundleSummary(report NATInspectorReport, now time.Time) natinspector.Summary {
	result := natinspector.Summary{SchemaVersion: natinspector.SchemaVersion,
		Mode: summaryMode(report.Mode), State: summaryRunState(report.State), NetworkGeneration: report.NetworkGeneration,
		Confidence: summaryConfidence(report.Confidence), Findings: make([]natinspector.Finding, 0, 32),
		Counts: make([]natinspector.NamedCount, 0, 24), Capabilities: make([]natinspector.CapabilitySummary, 0, len(report.Capabilities)),
		Limitations: []string{"filtering-unknown", "private-address-is-not-cgnat-proof", "hairpin-is-not-external-reachability",
			"listener-is-not-remote-reachability", "predictor-causality-unavailable", "candidate-socket-binding-limited",
			"mapping-allocation-history-unavailable", "full-mode-uses-reviewed-stun-policy"}}
	addFact := func(name string, fact NATDiscoveryFact) {
		finding := natinspector.Finding{Name: name, Status: summaryFactStatus(fact.Status), Value: summaryFactValue(fact.Value),
			Confidence: summaryConfidence(fact.Confidence), Provenance: summaryProvenance(fact.Provenance),
			ReasonCode: summaryFactReason(fact.Reason), NetworkGeneration: fact.NetworkGeneration, SocketGeneration: fact.SocketGeneration}
		if !fact.ObservedAt.IsZero() && !now.Before(fact.ObservedAt) {
			finding.AgeMillis = min(int64(now.Sub(fact.ObservedAt)/time.Millisecond), int64((24*time.Hour)/time.Millisecond))
		}
		if !fact.ExpiresAt.IsZero() && now.Before(fact.ExpiresAt) {
			finding.RemainingMillis = min(int64(fact.ExpiresAt.Sub(now)/time.Millisecond), int64((24*time.Hour)/time.Millisecond))
		}
		result.Findings = append(result.Findings, finding)
	}
	addFamily := func(name string, family NATFamilyDiscovery) {
		addFact(name+"-local-address", family.LocalAddressAvailability)
		addFact(name+"-autonat", family.AutoNAT)
		addFact(name+"-authenticated-inbound", family.AuthenticatedInboundDirect)
		addFact(name+"-authenticated-outbound", family.AuthenticatedOutboundDirect)
		for _, transport := range family.Transports {
			transportName := summaryTransport(transport.Transport)
			if transportName == "unknown" {
				continue
			}
			prefix := name + "-" + transportName
			addFact(prefix+"-local", transport.LocalAvailability)
			addFact(prefix+"-mapping", transport.Mapping)
			addFact(prefix+"-filtering", transport.Filtering)
			addFact(prefix+"-stability", transport.EndpointStability)
			addFact(prefix+"-allocator", transport.AllocatorPattern)
		}
	}
	addFamily("ipv4", report.IPv4)
	addFamily("ipv6", report.IPv6)
	addFact("hairpin", report.Hairpin)
	addFact("nested-nat", report.NestedNAT)
	addFact("port-mapping-mode", syntheticDiscoveryFact(report.PortMapping.Mode))
	addFact("port-mapping-gateway", syntheticDiscoveryFact(report.PortMapping.GatewayStatus))
	addFact("port-mapping-protocol", syntheticDiscoveryFact(report.PortMapping.Protocol))
	addFact("stun-internal-mode", syntheticDiscoveryFact(report.STUN.InternalMode))
	addFact("stun-internal-state", syntheticDiscoveryFact(report.STUN.InternalState))
	addFact("stun-external-mode", syntheticDiscoveryFact(report.STUN.ExternalMode))
	addFact("stun-external-state", syntheticDiscoveryFact(report.STUN.ExternalState))
	for _, count := range []natinspector.NamedCount{
		{Name: "listener-tcp", Count: report.ListenerCounts["tcp"]},
		{Name: "listener-quic", Count: report.ListenerCounts["quic"]},
		{Name: "listener-wss", Count: report.ListenerCounts["wss"]},
		{Name: "candidate-local-fresh", Count: report.CandidateState.FreshLocal},
		{Name: "candidate-remote-fresh", Count: report.CandidateState.FreshRemote},
		{Name: "candidate-expired", Count: report.CandidateState.Expired},
		{Name: "candidate-unknown-freshness", Count: report.CandidateState.UnknownFreshness},
		{Name: "candidate-network-generation-mismatch", Count: report.CandidateState.NetworkGenerationMismatch},
		{Name: "candidate-socket-generation-mismatch", Count: report.CandidateState.SocketGenerationMismatch},
		{Name: "port-mapping-active", Count: report.PortMapping.ActiveMappings},
		{Name: "port-mapping-capabilities", Count: report.PortMapping.CapabilityCount},
		{Name: "stun-internal-fresh", Count: report.STUN.InternalFreshCount},
		{Name: "stun-external-fresh", Count: report.STUN.ExternalFreshCount},
	} {
		result.Counts = append(result.Counts, count)
	}
	for transport, count := range report.LocalCandidates {
		name := summaryCandidateCountName(transport)
		if name != "" {
			result.Counts = append(result.Counts, natinspector.NamedCount{Name: name, Count: count})
		}
	}
	for _, capability := range report.Capabilities {
		name := safeDiagnosticToken(capability.Name)
		if name == "unknown" {
			continue
		}
		result.Capabilities = append(result.Capabilities, natinspector.CapabilitySummary{Name: name,
			Supported: capability.Supported, Enabled: capability.Enabled, Availability: summaryAvailability(capability.Availability),
			Eligibility: summaryAvailability(capability.Eligibility)})
	}
	sort.Slice(result.Findings, func(i, j int) bool { return result.Findings[i].Name < result.Findings[j].Name })
	sort.Slice(result.Counts, func(i, j int) bool { return result.Counts[i].Name < result.Counts[j].Name })
	sort.Slice(result.Capabilities, func(i, j int) bool { return result.Capabilities[i].Name < result.Capabilities[j].Name })
	return result
}

func syntheticDiscoveryFact(value string) NATDiscoveryFact {
	return NATDiscoveryFact{Status: "observed", Value: value, Confidence: "unknown", Provenance: "unknown"}
}

func summaryMode(value string) string {
	if value == "quick" || value == "full" || value == "export" {
		return value
	}
	return "export"
}

func summaryRunState(value string) string {
	switch value {
	case "idle", "running", "complete", "canceled", "inconclusive", "unavailable":
		return value
	default:
		return "unknown"
	}
}

func summaryFactStatus(value string) string {
	switch value {
	case "observed", "checking", "unknown":
		return value
	default:
		return "unknown"
	}
}

func summaryFactValue(value string) string {
	switch value {
	case "unknown", "checking", "observed", "public", "private", "authenticated-direct-success", "local-listener-present",
		"no-local-listener", "local-tcp-listener-present", "no-local-tcp-listener", "local-udp-listener-present",
		"no-local-udp-listener", "endpoint-independent", "address-dependent", "address-and-port-dependent",
		"endpoint-independent-filtering", "address-dependent-filtering", "address-and-port-dependent-filtering",
		"stable", "unstable", "bounded-self-mapping-check", "returned-to-own-socket", "disabled", "enabled", "auto",
		"discovering", "rechecking", "unavailable", "partial", "pcp", "nat-pmp", "upnp", "running", "cancelled",
		"failed", "observed-unverified", "rejected-non-public", "mapped-unverified", "udp", "tcp", "not-checked":
		return value
	case "observed · unverified":
		return "observed-unverified"
	case "rejected · non-public":
		return "rejected-non-public"
	case "enabled · no eligible listeners":
		return "unavailable"
	default:
		return "unknown"
	}
}

func summaryConfidence(value string) string {
	switch value {
	case "unknown", "low", "observation-scoped", "confirmed-path", "local-observation", "observed", "medium", "high", "packet-returned", "pending":
		return value
	default:
		return "unknown"
	}
}

func summaryProvenance(value string) string {
	switch value {
	case "unknown", "libp2p-autonat", "authenticated-connection", "bounded-stun-observations", "observed-mapping-port-sequence",
		"libp2p-listener-snapshot", "shared-socket-self-nonce":
		return value
	default:
		return "unknown"
	}
}

func summaryFactReason(value string) string {
	text := strings.ToLower(value)
	switch {
	case strings.Contains(text, "stale") || strings.Contains(text, "expired"):
		return "stale-observation"
	case strings.Contains(text, "insufficient") || strings.Contains(text, "no fresh") || strings.Contains(text, "cannot distinguish"):
		return "insufficient-evidence"
	case strings.Contains(text, "local listener") || strings.Contains(text, "local socket"):
		return "local-only-evidence"
	case strings.Contains(text, "confirms only") || strings.Contains(text, "does not establish") || strings.Contains(text, "does not prove"):
		return "path-specific-evidence"
	case strings.Contains(text, "unsupported"):
		return "unsupported-observation"
	default:
		return "unknown"
	}
}

func summaryTransport(value string) string {
	switch value {
	case "tcp", "udp":
		return value
	default:
		return "unknown"
	}
}

func summaryAvailability(value string) string {
	switch value {
	case "available", "unavailable", "unknown", "disabled":
		return value
	default:
		return "unknown"
	}
}

func summaryCandidateCountName(value string) string {
	switch value {
	case "quic-v1", "quic", "tcp", "wss", "webrtc", "webrtc-direct", "relay-v2", "unknown":
		return "candidate-" + strings.ReplaceAll(value, "-", "-")
	default:
		return ""
	}
}

func (n *Node) NATDiagnosticEvents() []natinspector.Event {
	if n == nil || n.natInspector == nil {
		return nil
	}
	return n.natInspector.recorder.Events()
}

func (n *Node) recordNATDiagnostic(event Event) {
	if n == nil || n.natInspector == nil || n.natInspector.recorder == nil {
		return
	}
	if !n.natInspector.recorder.Status(event.At).Enabled {
		return
	}
	component := diagnosticComponent(event.Kind)
	outcome := diagnosticOutcome(event.Kind)
	reason := "unknown"
	if event.Err != nil {
		reason = inspectorReason(event.Err)
	}
	observation := natinspector.Observation{SessionID: event.inspectorSessionID,
		PeerID: event.PeerID.String(), Component: component, Type: safeDiagnosticToken(event.Kind),
		Actor: "local", Direction: event.inspectorDirection, DialMode: event.inspectorDialMode, Path: event.inspectorPath,
		Transport: event.inspectorTransport, Outcome: outcome, ReasonCode: reason,
		NetworkGeneration: event.NetworkGeneration, SocketGeneration: event.inspectorSocketGeneration,
		Attempts: -1, Candidates: -1, ICEChecks: -1}
	observation.DialInitiator = "unknown"
	if isInteractiveDialAttempt(event.Kind) {
		observation.DialInitiator = "local"
	}
	if event.Kind == "connected" || event.Kind == "bootstrap-connected" || event.Kind == "direct-connected" || event.Kind == "relay-connected" {
		observation.Confidence = "libp2p-peer-authenticated"
	}
	if view := event.InteractiveSession; view != nil {
		observation.SessionID = view.ID
		observation.InviteRole = diagnosticInviteRole(view.Direction)
		observation.ProofState = diagnosticState(view.ProofState)
		observation.Authorization = diagnosticState(view.AuthorizationState)
		observation.Transport = diagnosticTransport(view.Transport)
		observation.Attempts = max(0, view.Attempts)
		if isInteractiveDialAttempt(event.Kind) {
			observation.AttemptIndex = max(0, view.Attempts)
		}
		observation.Candidates = max(0, view.CandidateCount)
		observation.ICEChecks = max(0, int(view.ICEPairRequestsSent+view.ICEPairRequestsReceived))
		observation.CandidateSequence = view.CandidateSequence
		observation.ConnectivityPhase = n.interactiveDiagnosticPhase(*view)
		observation.CandidateOrigin = safeDiagnosticToken(view.ICESelectedCandidateOrigin)
		observation.ICEStatus = diagnosticState(view.ICEStatus)
		observation.ICEPairLocalType = diagnosticState(view.ICEPairLocalType)
		observation.ICEPairRemoteType = diagnosticState(view.ICEPairRemoteType)
		observation.ICEPairState = diagnosticState(view.ICEPairState)
		observation.ICEKnown = view.ICEStatus != "" || view.ICEPairStatsAvailable
		observation.ICENominated = view.ICENominated
		observation.ControlKnown = view.ControlValidated || event.Kind == "interactive-post-connect-validated"
		observation.ControlValidated = view.ControlValidated
		observation.PingRTTMillis = view.PingRTTMillis
		if view.ICESelectedPredictionModel != "" {
			observation.PredictorModel = diagnosticModel(view.ICESelectedPredictionModel)
		}
		if strings.Contains(event.Kind, "session-authenticated") || view.ProofState == "verified" {
			observation.Confidence = "invite-proof-observed"
		}
	}
	if event.Kind == "connected" || event.Kind == "disconnected" || event.Kind == "direct-connected" || event.Kind == "relay-connected" {
		observation.Direction = event.inspectorDirection
		observation.Transport = event.inspectorTransport
		observation.Path = event.inspectorPath
	}
	n.natInspector.recorder.Record(observation, event.At)
}

// recordControlStateLifecycle adds bounded, peer-pseudonymized Control sync
// boundaries only while the operator has explicitly enabled NAT recording.
// It records no state payload, address, raw error, or profile/session data.
func (n *Node) recordControlStateLifecycle(id peer.ID, eventType, outcome, reason string,
	controlKnown, controlValidated bool) {
	if n == nil || id == "" || n.natInspector == nil || n.natInspector.recorder == nil ||
		!n.natInspector.recorder.Status(time.Now()).Enabled {
		return
	}
	if reason == "" {
		reason = "unknown"
	}
	n.natInspector.recorder.Record(natinspector.Observation{
		PeerID: id.String(), Component: "control", Type: safeDiagnosticToken(eventType),
		Outcome: safeDiagnosticToken(outcome), ReasonCode: safeDiagnosticToken(reason),
		ControlKnown: controlKnown, ControlValidated: controlValidated,
		Attempts: -1, Candidates: -1, ICEChecks: -1, Confidence: "observed-control-lifecycle",
	}, time.Now())
}

func (n *Node) recordInteractiveStrategyBoundary(sessionID string, strategy connectivityStrategy, index int,
	outcome string, elapsed time.Duration, cause error) {
	if n == nil || n.natInspector == nil || !n.natInspector.recorder.Status(time.Now()).Enabled {
		return
	}
	view := n.interactiveSession(sessionID)
	strategyName := diagnosticStrategyName(string(strategy))
	if view.ID == "" || strategyName == "unknown" || index < 0 {
		return
	}
	typeName := "strategy-stage-started"
	if outcome != "started" {
		typeName = "strategy-stage-finished"
	}
	if elapsed < 0 {
		elapsed = 0
	}
	reason := "unknown"
	if outcome != "connected" && outcome != "succeeded" {
		reason = inspectorReason(cause)
	}
	n.natInspector.recorder.Record(natinspector.Observation{SessionID: view.ID, PeerID: view.PeerID,
		Component: diagnosticStrategyComponent(strategy), Type: typeName, InviteRole: diagnosticInviteRole(view.Direction), Actor: "local",
		Strategy: strategyName, Outcome: outcome, ReasonCode: reason,
		ProofState: diagnosticState(view.ProofState), Authorization: diagnosticState(view.AuthorizationState),
		ConnectivityPhase: n.interactiveDiagnosticPhase(view),
		NetworkGeneration: n.currentNetworkGeneration(time.Now()), SocketGeneration: n.interactiveSocketGenerationForSession(sessionID),
		Attempts: max(0, view.Attempts), Candidates: max(0, view.CandidateCount),
		ICEChecks:     max(0, int(view.ICEPairRequestsSent+view.ICEPairRequestsReceived)),
		StrategyIndex: index, StrategyElapsedMS: elapsed.Milliseconds(), CandidateSequence: view.CandidateSequence,
		Confidence: "local-execution-boundary"}, time.Now())
}

func (n *Node) recordInteractiveICEGather(sessionID string, summary interactiveICEGatherSummary, networkGeneration, socketGeneration uint64) {
	if n == nil || n.natInspector == nil || !n.natInspector.recorder.Status(time.Now()).Enabled {
		return
	}
	view := n.interactiveSession(sessionID)
	if view.ID == "" {
		return
	}
	outcome := "candidate-filtered"
	if summary.reasonCode == "fresh-candidate-added" || summary.reasonCode == "endpoint-match" {
		outcome = "candidate-available"
	} else if summary.reasonCode == "" {
		outcome = "unknown"
	}
	n.natInspector.recorder.Record(natinspector.Observation{SessionID: view.ID, PeerID: view.PeerID,
		Component: "ice", Type: "candidate-gathering", InviteRole: diagnosticInviteRole(view.Direction), Actor: "local",
		Outcome: outcome, ReasonCode: safeICEGatherReason(summary.reasonCode), ICEStatus: outcome,
		NetworkGeneration: networkGeneration, SocketGeneration: socketGeneration,
		Candidates: summary.gathered, ICEGatherMetricsKnown: true,
		ICEGatheredCandidates: summary.gathered, ICEHostCandidates: summary.host,
		ICEServerReflexiveCandidates: summary.srflx, ICEEndpointMatches: summary.endpointMatches,
		ICEEndpointMismatches: summary.endpointMismatches, ICEPolicyRejections: summary.policyRejections,
		ICEParseRejections: summary.parseRejections, ICETransportRejections: summary.transportRejections,
		ICEComponentRejections: summary.componentRejections, ICETypeRejections: summary.typeRejections,
		ICESourceRejections: summary.sourceRejections, ICEAddressRejections: summary.addressRejections,
		ICESnapshotCandidateAdditions:    summary.snapshotAdditions,
		ICECandidateFreshnessRemainingMS: summary.minimumFreshnessMS,
		Confidence:                       "local-gathering-boundary"}, time.Now())
}

func safeICEGatherReason(value string) string {
	switch value {
	case "endpoint-mismatch-rejected", "endpoint-mismatch-not-added", "fresh-candidate-added", "endpoint-match",
		"candidate-policy-rejected", "ice-source-filtered", "no-eligible-ice-candidate",
		"network-generation-changed", "ice-gather-deadline", "shared-udp-socket-unavailable", "ice-gather-failed":
		return value
	default:
		return "unknown"
	}
}

func (n *Node) recordInteractiveV7SignedCandidateAdditions(sessionID string, count int) {
	if n == nil || count <= 0 || n.natInspector == nil || !n.natInspector.recorder.Status(time.Now()).Enabled {
		return
	}
	view := n.interactiveSession(sessionID)
	if view.ID == "" {
		return
	}
	n.natInspector.recorder.Record(natinspector.Observation{SessionID: view.ID, PeerID: view.PeerID,
		Component: "invite", Type: "candidate-snapshot-signed", InviteRole: diagnosticInviteRole(view.Direction), Actor: "local",
		Outcome: "signed", ReasonCode: "fresh-shared-socket-candidate", ICEGatherMetricsKnown: true,
		ICESnapshotCandidateAdditions: count, NetworkGeneration: n.currentNetworkGeneration(n.wallNow()),
		SocketGeneration: n.interactiveSocketGenerationForSession(sessionID),
		Confidence:       "local-signature-boundary"}, time.Now())
}

// recordInteractiveGenesisPlan records the exact bounded strategy plan and
// only those skip reasons that follow directly from the planner's inputs. It
// does not synthesize dial attempts or claim why an opaque lower-level dial
// failed.
func (n *Node) recordInteractiveGenesisPlan(sessionID string, plan []connectivityStrategy,
	directCandidates, predictedDirectCandidates int, predictedDirectSkipReason string, relayCandidates, webRTCCandidates, coordinatorCandidates int, iceSkipReason string) {
	if n == nil || n.natInspector == nil || !n.natInspector.recorder.Status(time.Now()).Enabled {
		return
	}
	candidateCount := func(strategy connectivityStrategy) int {
		switch strategy {
		case strategyInteractiveDirect, strategyInteractiveDirectRetry:
			return directCandidates
		case strategyInteractivePredictedDirect:
			return predictedDirectCandidates
		case strategyInteractiveWebRTC:
			return webRTCCandidates
		case strategyInteractiveRelay:
			return relayCandidates
		case strategyInteractiveCoordination:
			return coordinatorCandidates
		default:
			return -1
		}
	}
	recordDecision := func(strategy connectivityStrategy, index int, scheduled bool) {
		name := diagnosticStrategyName(string(strategy))
		if name == "unknown" {
			return
		}
		typeName, outcome, reason := "strategy-stage-skipped", "skipped", "unknown"
		if scheduled {
			typeName, outcome, reason = "strategy-stage-scheduled", "scheduled", "unknown"
		} else {
			switch strategy {
			case strategyInteractiveICE:
				reason = iceSkipReason
			case strategyInteractiveDirect:
				if directCandidates == 0 {
					reason = "missing-candidate"
				}
			case strategyInteractivePredictedDirect:
				if predictedDirectSkipReason != "" {
					reason = safeDiagnosticToken(predictedDirectSkipReason)
				} else if predictedDirectCandidates == 0 {
					reason = "no-signed-prediction"
				}
			case strategyInteractiveWebRTC:
				if webRTCCandidates == 0 {
					reason = "missing-candidate"
				}
			case strategyInteractiveDirectRetry:
				if directCandidates == 0 {
					reason = "missing-candidate"
				}
			case strategyInteractiveCoordination:
				if coordinatorCandidates == 0 {
					reason = "missing-candidate"
				}
			case strategyInteractiveRelay:
				if relayCandidates == 0 {
					reason = "relay-unavailable"
				}
			}
		}
		view := n.interactiveSession(sessionID)
		if view.ID == "" {
			return
		}
		n.natInspector.recorder.Record(natinspector.Observation{SessionID: view.ID, PeerID: view.PeerID,
			Component: "planner", Type: typeName, InviteRole: diagnosticInviteRole(view.Direction), Actor: "local",
			ConnectivityPhase: n.interactiveDiagnosticPhase(view), Strategy: name, StrategyIndex: index,
			Outcome: outcome, ReasonCode: reason, NetworkGeneration: n.currentNetworkGeneration(time.Now()),
			SocketGeneration: n.interactiveSocketGenerationForSession(sessionID), Attempts: max(0, view.Attempts),
			Candidates: candidateCount(strategy), ICEChecks: max(0, int(view.ICEPairRequestsSent+view.ICEPairRequestsReceived)),
			CandidateSequence: view.CandidateSequence, Confidence: "observed-planner-inputs"}, time.Now())
	}
	// Schedule events follow the exact order returned by the production planner.
	for index, strategy := range plan {
		recordDecision(strategy, index, true)
	}
	// Skips have no plan position. Emit them after scheduled entries in a stable
	// order and preserve only reasons derived from the planner's actual inputs.
	for _, strategy := range []connectivityStrategy{strategyInteractiveICE, strategyInteractiveDirect, strategyInteractivePredictedDirect, strategyInteractiveWebRTC,
		strategyInteractiveCoordination, strategyInteractiveDirectRetry, strategyInteractiveRelay} {
		if !connectivityPlanHas(plan, strategy) {
			recordDecision(strategy, -1, false)
		}
	}
}

func (n *Node) recordInteractivePredictedDirectAttribution(sessionID, model string, candidateCount int) {
	if n == nil || n.natInspector == nil || !n.natInspector.recorder.Status(time.Now()).Enabled {
		return
	}
	view := n.interactiveSession(sessionID)
	if view.ID == "" {
		return
	}
	reason := "remote-endpoint-match"
	if model == "" {
		model = "unknown"
		reason = "authenticated-path-unattributed"
	}
	n.natInspector.recorder.Record(natinspector.Observation{SessionID: view.ID, PeerID: view.PeerID,
		Component: "planner", Type: "predictor-direct-attribution", InviteRole: diagnosticInviteRole(view.Direction), Actor: "local",
		Direction: "outbound", DialInitiator: "local", Strategy: "predicted-direct", PredictorModel: diagnosticModel(model),
		CandidateOrigin: "predicted-unverified", Path: "direct", Transport: "quic-v1", Outcome: "authenticated-connection",
		ReasonCode: reason, ProofState: diagnosticState(view.ProofState), Authorization: diagnosticState(view.AuthorizationState),
		ConnectivityPhase: n.interactiveDiagnosticPhase(view), NetworkGeneration: n.currentNetworkGeneration(time.Now()),
		SocketGeneration: n.interactiveSocketGenerationForSession(sessionID), Attempts: max(0, view.Attempts),
		Candidates: max(0, candidateCount), Confidence: "authenticated-peer-and-remote-endpoint-match"}, time.Now())
}

func (n *Node) recordInteractivePredictiveCandidates(sessionID string, predictions []invite.PredictedCandidateV6,
	networkGeneration, socketGeneration uint64) {
	if n == nil || n.natInspector == nil || len(predictions) == 0 || !n.natInspector.recorder.Status(time.Now()).Enabled {
		return
	}
	view := n.interactiveSession(sessionID)
	if view.ID == "" {
		return
	}
	for index, prediction := range predictions {
		model := diagnosticModel(prediction.Model)
		if model == "unknown" {
			continue
		}
		n.natInspector.recorder.Record(natinspector.Observation{SessionID: view.ID, PeerID: view.PeerID,
			Component: "predictor", Type: "candidate-generated", InviteRole: diagnosticInviteRole(view.Direction), Actor: "local",
			PredictorModel: model, CandidateOrigin: "predicted-unverified", Outcome: "generated", ReasonCode: "unknown",
			NetworkGeneration: networkGeneration, SocketGeneration: socketGeneration, PredictionIndex: index, PredictionIndexKnown: true,
			Candidates: len(predictions), Confidence: "unverified-hypothesis"}, time.Now())
	}
}

// recordInteractiveV7PredictedCandidateSubmitted records the signed candidate
// model and its bounded portfolio index at the Host dial API boundary. It
// does not claim that the transport emitted a packet or that the candidate
// established a connection.
func (n *Node) recordInteractiveV7PredictedCandidateSubmitted(sessionID string, target peer.ID,
	prediction interactiveV7PredictedDirectCandidate, attempt, candidateCount int) {
	if n == nil || n.natInspector == nil || n.natInspector.recorder == nil ||
		!n.natInspector.recorder.Status(time.Now()).Enabled || target == "" || attempt <= 0 || candidateCount <= 0 {
		return
	}
	view := n.interactiveSession(sessionID)
	if view.ID == "" {
		return
	}
	model := diagnosticModel(prediction.model)
	reason := "candidate-submitted-to-dial-api"
	if model == "unknown" {
		reason = "model-ambiguous-after-deduplication"
	}
	n.natInspector.recorder.Record(natinspector.Observation{SessionID: view.ID, PeerID: target.String(),
		Component: "planner", Type: "predictor-candidate-submitted", InviteRole: diagnosticInviteRole(view.Direction),
		Actor: "local", Direction: "outbound", DialInitiator: "local", DialMode: "signed-prediction-portfolio",
		ConnectivityPhase: n.interactiveDiagnosticPhase(view), Path: "predicted-direct", Transport: "quic-v1",
		Strategy: "predicted-direct", PredictorModel: model, CandidateOrigin: "predicted-unverified",
		Outcome: "scheduled", ReasonCode: reason, ProofState: diagnosticState(view.ProofState),
		Authorization: diagnosticState(view.AuthorizationState), NetworkGeneration: n.currentNetworkGeneration(time.Now()),
		SocketGeneration: n.interactiveSocketGenerationForSession(sessionID), Attempts: max(0, view.Attempts),
		AttemptIndex: attempt, Candidates: candidateCount, CandidateSequence: view.CandidateSequence,
		PredictionIndex: prediction.predictionIndex, PredictionIndexKnown: prediction.predictionIndex >= 0,
		Confidence: "signed-candidate-submitted-to-dial-api"}, time.Now())
}

func (n *Node) recordInteractivePredictorEvaluations(sessionID string, evaluations []natprediction.ModelEvaluation,
	networkGeneration, socketGeneration uint64) {
	if n == nil || n.natInspector == nil || len(evaluations) == 0 || !n.natInspector.recorder.Status(time.Now()).Enabled {
		return
	}
	view := n.interactiveSession(sessionID)
	if view.ID == "" {
		return
	}
	for _, evaluation := range evaluations {
		model := diagnosticModel(evaluation.Model)
		if model == "unknown" {
			continue
		}
		candidateIndexKnown := evaluation.CandidateIndex >= 0 &&
			(evaluation.Outcome == "candidate-selected" || evaluation.Outcome == "candidate-deduplicated")
		n.natInspector.recorder.Record(natinspector.Observation{SessionID: view.ID, PeerID: view.PeerID,
			Component: "predictor", Type: "model-evaluated", InviteRole: diagnosticInviteRole(view.Direction), Actor: "local",
			PredictorModel: model, CandidateOrigin: diagnosticPredictionOrigin(candidateIndexKnown),
			Outcome: safeDiagnosticToken(evaluation.Outcome), ReasonCode: safeDiagnosticToken(evaluation.ReasonCode),
			NetworkGeneration: networkGeneration, SocketGeneration: socketGeneration,
			CandidateIndex: evaluation.CandidateIndex, CandidateIndexKnown: candidateIndexKnown,
			Confidence: "model-evaluation"}, time.Now())
	}
}

func (n *Node) recordInteractiveV7Capabilities(sessionID, actor string, profile invite.ConnectivityProfileV61) {
	if n == nil || n.natInspector == nil || !n.natInspector.recorder.Status(time.Now()).Enabled ||
		(actor != "local" && actor != "remote") {
		return
	}
	view := n.interactiveSession(sessionID)
	if view.ID == "" {
		return
	}
	supported := make(map[string]struct{}, len(profile.Capabilities))
	enabled := make(map[string]struct{}, len(profile.EnabledCapabilities))
	available := make(map[string]struct{}, len(profile.AvailableCapabilities))
	for _, name := range profile.Capabilities {
		if diagnosticCapability(name) {
			supported[name] = struct{}{}
		}
	}
	for _, name := range profile.EnabledCapabilities {
		if diagnosticCapability(name) {
			enabled[name] = struct{}{}
		}
	}
	for _, name := range profile.AvailableCapabilities {
		if diagnosticCapability(name) {
			available[name] = struct{}{}
		}
	}
	all := make(map[string]struct{}, len(supported)+len(enabled)+len(available))
	for name := range supported {
		all[name] = struct{}{}
	}
	for name := range enabled {
		all[name] = struct{}{}
	}
	for name := range available {
		all[name] = struct{}{}
	}
	names := make([]string, 0, len(all))
	for name := range all {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		_, isSupported := supported[name]
		_, isEnabled := enabled[name]
		_, isAvailable := available[name]
		n.natInspector.recorder.Record(natinspector.Observation{SessionID: view.ID, PeerID: view.PeerID,
			Component: "capability", Type: "signed-profile-state", InviteRole: diagnosticInviteRole(view.Direction), Actor: actor,
			Capability: name, CapabilityStateKnown: true, CapabilitySupported: isSupported,
			CapabilityEnabled: isEnabled, CapabilityAvailable: isAvailable, Outcome: "observed", ReasonCode: "unknown",
			NetworkGeneration: profile.OwnerNetworkGeneration, SocketGeneration: profile.OwnerSocketGeneration,
			CandidateSequence: view.CandidateSequence, ConnectivityPhase: n.interactiveDiagnosticPhase(view),
			Confidence: "validated-signed-profile"}, time.Now())
	}
}

// recordInteractiveV7RelayCandidateSnapshot records only the count of real
// relay-reservation candidates at a signed or freshness-validated v7 boundary.
// Candidate addresses, owner Peer IDs, and invitation values are never stored.
func (n *Node) recordInteractiveV7RelayCandidateSnapshot(sessionID, stage, actor string,
	state invite.InteractiveCandidateStateV3, fresh map[string]time.Duration, outcome string) {
	if n == nil || n.natInspector == nil || !n.natInspector.recorder.Status(time.Now()).Enabled ||
		(actor != "local" && actor != "remote") {
		return
	}
	typeName := map[string]string{
		"invite-signed":    "relay-candidate-invite-signed",
		"accept-signed":    "relay-candidate-accept-signed",
		"revision-signed":  "relay-candidate-revision-signed",
		"readiness-signed": "relay-candidate-readiness-signed",
		"remote-accepted":  "relay-candidate-remote-accepted",
		"remote-rejected":  "relay-candidate-remote-rejected",
	}[stage]
	if typeName == "" {
		return
	}
	count := 0
	for _, candidate := range state.Candidates {
		if candidate.Transport != "relay-v2" || candidate.Source != "relay-reservation" || candidate.Claim != "active-relay-unverified" {
			continue
		}
		if fresh != nil && fresh[candidate.ObservationID] <= 0 {
			continue
		}
		count++
	}
	reason := "candidate-present"
	if count == 0 {
		reason = "no-fresh-candidate"
	}
	if stage == "remote-rejected" {
		outcome, reason, count = "rejected", "snapshot-validation-rejected", 0
	}
	view := n.interactiveSession(sessionID)
	if view.ID == "" {
		return
	}
	n.natInspector.recorder.Record(natinspector.Observation{SessionID: view.ID, PeerID: state.PeerID,
		Component: "invite", Type: typeName, InviteRole: diagnosticInviteRole(view.Direction), Actor: actor,
		Strategy: "signed-relay-candidate", CandidateOrigin: "relay-reservation", Candidates: count,
		CandidateSequence: state.Revision, Outcome: outcome, ReasonCode: reason,
		NetworkGeneration: state.NetworkGeneration, Confidence: "signed-or-freshness-validated-count"}, time.Now())
}

// recordRelayCandidateSourceDiagnostic is fed by libp2p AutoRelay's bounded
// peer-source callback. Its recorder is inactive unless an operator explicitly
// starts NAT diagnostics. Protocol checks and reservation request results are
// not exposed by libp2p's public peer-source API and remain separately UNKNOWN
// unless an active reservation event or Relay server response is observed.
func (n *Node) recordRelayCandidateSourceDiagnostic(kind string, id peer.ID, detail string) {
	if n == nil || n.natInspector == nil || !n.natInspector.recorder.Status(time.Now()).Enabled {
		return
	}
	outcome, reason, candidates := "unknown", "unknown", 0
	switch kind {
	case "relay-candidate-offered":
		outcome, candidates = "offered", 1
		switch detail {
		case "candidate sent to libp2p AutoRelay; protocol check and reservation are owned by libp2p":
			reason = "offered-to-libp2p"
		}
	case "relay-candidate-skipped":
		outcome = "skipped"
		switch detail {
		case "relay role is not authenticated directly":
			reason = "unauthenticated-role"
		case "authenticated relay state is stale":
			reason = "stale-role"
		case "candidate retry backoff is active":
			reason = "retry-backoff"
		case "no usable direct relay address":
			reason = "no-usable-direct-address"
		}
	case "relay-source-empty":
		outcome, reason = "skipped", "no-eligible-candidate"
	default:
		return
	}
	peerID := ""
	if id != "" {
		peerID = id.String()
	}
	n.natInspector.recorder.Record(natinspector.Observation{PeerID: peerID, Component: "relay",
		Type: "autorelay-candidate-source", Strategy: "libp2p-autorelay", CandidateOrigin: "authenticated-control-peer",
		Outcome: outcome, ReasonCode: reason, Candidates: candidates, Confidence: "observed-peer-source-callback"}, time.Now())
}

func (n *Node) recordAdvancedInviteRelayCollection(networkGeneration uint64, advertised, confirmed,
	policyAccepted, included int) {
	if n == nil || n.natInspector == nil || !n.natInspector.recorder.Status(time.Now()).Enabled {
		return
	}
	reason := "candidate-eligible"
	outcome := "available"
	switch {
	case n.relayDiagnostic:
		reason, outcome = "diagnostic-candidate-suppressed", "unavailable"
	case advertised == 0:
		reason, outcome = "no-relay-address", "unavailable"
	case confirmed == 0:
		reason, outcome = "reservation-unconfirmed", "unavailable"
	case policyAccepted == 0:
		reason, outcome = "endpoint-policy-rejected", "unavailable"
	case included == 0:
		reason, outcome = "candidate-rejected", "unavailable"
	}
	n.natInspector.recorder.Record(natinspector.Observation{PeerID: n.host.ID().String(), Component: "invite", Type: "relay-candidate-collection",
		Actor: "local", CandidateOrigin: "relay-reservation", Candidates: included, Outcome: outcome,
		ReasonCode: reason, NetworkGeneration: networkGeneration, RelayCandidateMetricsKnown: true,
		RelayAddressesAdvertised: advertised, RelayReservationsConfirmed: confirmed,
		RelayEndpointsPolicyAccepted: policyAccepted, Confidence: "observed-local-candidate-collector"}, time.Now())
}

// recordInteractiveV7LateRelayRecovery emits only allowlisted lifecycle state
// when the operator explicitly enabled NAT recording. It never includes
// candidate addresses, Peer IDs, or signed message values.
func (n *Node) recordInteractiveV7LateRelayRecovery(sessionID, outcome, reason string, candidates int, generation uint64) {
	if n == nil || n.natInspector == nil || !n.natInspector.recorder.Status(time.Now()).Enabled {
		return
	}
	view := n.interactiveSession(sessionID)
	if view.ID == "" {
		return
	}
	n.natInspector.recorder.Record(natinspector.Observation{
		SessionID: view.ID, Component: "invite", Type: "late-relay-recovery",
		InviteRole: diagnosticInviteRole(view.Direction), CandidateOrigin: "relay-reservation",
		CandidateSequence: view.CandidateSequence, NetworkGeneration: generation,
		Candidates: candidates, Outcome: outcome, ReasonCode: reason,
		Confidence: "observed-local-lifecycle-gate",
	}, time.Now())
}

func diagnosticCapability(value string) bool {
	switch value {
	case "automatic-port-mapping", "coordination-v2", "dcutr", "direct-genesis", "distributed-stun", "external-stun",
		"ice-assisted-quic", "ipv4", "ipv6", "nat-self-discovery", "peer-assisted-coordination", "predictive-traversal",
		"predictor-adaptive-statistical", "predictor-combined-portfolio", "predictor-evm", "predictor-n-plus-one",
		"predictor-psm", "predictor-variable-increment", "quic", "recovery", "relay-v2", "tcp", "webrtc-direct", "wss",
		"wss-coordinator-underlay":
		return true
	default:
		return false
	}
}

func diagnosticPredictionOrigin(included bool) string {
	if included {
		return "predicted-unverified"
	}
	return ""
}

func (n *Node) recordInteractiveICEBoundary(sessionID, eventType, outcome string, cause error) {
	if n == nil || n.natInspector == nil || !n.natInspector.recorder.Status(time.Now()).Enabled {
		return
	}
	view := n.interactiveSession(sessionID)
	if view.ID == "" {
		return
	}
	reason := "unknown"
	if outcome != "nominated" {
		reason = inspectorReason(cause)
	}
	model := ""
	if view.ICESelectedPredictionModel != "" {
		model = diagnosticModel(view.ICESelectedPredictionModel)
	}
	n.natInspector.recorder.Record(natinspector.Observation{SessionID: view.ID, PeerID: view.PeerID,
		Component: "ice", Type: safeDiagnosticToken(eventType), InviteRole: diagnosticInviteRole(view.Direction), Actor: "local",
		PredictorModel: model, CandidateOrigin: diagnosticState(view.ICESelectedCandidateOrigin),
		Outcome: safeDiagnosticToken(outcome), ReasonCode: reason, ProofState: diagnosticState(view.ProofState),
		Authorization: diagnosticState(view.AuthorizationState), ConnectivityPhase: n.interactiveDiagnosticPhase(view),
		NetworkGeneration: n.currentNetworkGeneration(time.Now()), SocketGeneration: n.interactiveSocketGenerationForSession(sessionID),
		Attempts: max(0, view.Attempts), Candidates: max(0, view.CandidateCount),
		ICEChecks:        max(0, int(view.ICEPairRequestsSent+view.ICEPairRequestsReceived)),
		ICEPairLocalType: diagnosticState(view.ICEPairLocalType), ICEPairRemoteType: diagnosticState(view.ICEPairRemoteType),
		ICEPairState: diagnosticState(view.ICEPairState), ICENominated: view.ICENominated, ICEKnown: true,
		Confidence: "ice-engine-result"}, time.Now())
}

func (n *Node) recordInteractiveDialAttempt(sessionID string, attempt int, path, dialMode, transport, outcome string, elapsed time.Duration, cause error) {
	if n == nil || n.natInspector == nil || !n.natInspector.recorder.Status(time.Now()).Enabled {
		return
	}
	view := n.interactiveSession(sessionID)
	if view.ID == "" {
		return
	}
	if elapsed < 0 {
		elapsed = 0
	}
	observation := natinspector.Observation{SessionID: view.ID, PeerID: view.PeerID,
		Component: "invite", Type: "dial-attempt-finished", InviteRole: diagnosticInviteRole(view.Direction),
		Actor: "local", Direction: "outbound", DialInitiator: "local", DialMode: safeDiagnosticToken(dialMode), Path: safeDiagnosticToken(path),
		Transport: diagnosticTransport(transport), Outcome: outcome, ReasonCode: inspectorReason(cause),
		ProofState: diagnosticState(view.ProofState), Authorization: diagnosticState(view.AuthorizationState),
		CandidateOrigin: diagnosticState(view.ICESelectedCandidateOrigin), ICEStatus: diagnosticState(view.ICEStatus),
		ICEPairLocalType: diagnosticState(view.ICEPairLocalType), ICEPairRemoteType: diagnosticState(view.ICEPairRemoteType),
		ICEPairState: diagnosticState(view.ICEPairState), ICENominated: view.ICENominated, ICEKnown: view.ICEStatus != "" || view.ICEPairStatsAvailable,
		ConnectivityPhase: n.interactiveDiagnosticPhase(view), AttemptElapsedMS: elapsed.Milliseconds(),
		NetworkGeneration: n.currentNetworkGeneration(time.Now()), SocketGeneration: n.interactiveSocketGenerationForSession(sessionID),
		Attempts: max(0, view.Attempts), AttemptIndex: attempt, Candidates: max(0, view.CandidateCount),
		ICEChecks:         max(0, int(view.ICEPairRequestsSent+view.ICEPairRequestsReceived)),
		CandidateSequence: view.CandidateSequence, Confidence: "local-execution-boundary"}
	if view.ICESelectedPredictionModel != "" {
		observation.PredictorModel = diagnosticModel(view.ICESelectedPredictionModel)
	}
	n.natInspector.recorder.Record(observation, time.Now())
}

func (n *Node) interactiveConnectivityPhase(sessionID string) string {
	if n == nil || sessionID == "" {
		return "unknown"
	}
	n.interactiveMu.Lock()
	defer n.interactiveMu.Unlock()
	entry := n.interactiveSessions[sessionID]
	if entry == nil || entry.v5 == nil || entry.v5.inviteV6Protocol != invite.InteractiveSessionV7ProtocolID {
		return "unknown"
	}
	if entry.v5.v7FallbackStarted {
		return "interactive-fallback"
	}
	switch entry.v5.v7Phase {
	case "fast-path-eligible", "fast-path-confirmed", "awaiting responder identity confirmation", "attempt started", "connecting", "proof-response-sent", "authenticated":
		return "fast-path"
	default:
		return "unknown"
	}
}

func (n *Node) interactiveDiagnosticPhase(view invite.InteractiveSession) string {
	if phase := n.interactiveConnectivityPhase(view.ID); phase != "unknown" {
		return phase
	}
	state := strings.ToLower(view.State)
	if view.ProtocolVersion == invite.InteractiveSessionV7Schema && state == "checking direct candidates" {
		// v7 starts the shared Genesis planner directly from its fresh Fast Path
		// snapshot. During the common v4 checks the UI state is intentionally
		// generic, so the protocol version plus this state is the narrow fallback
		// when the internal v7 phase has already been retired from the session.
		return "fast-path"
	}
	switch {
	case state == "awaiting responder identity confirmation" || strings.Contains(state, "fast path") || strings.Contains(state, "fast-path"):
		return "fast-path"
	case strings.Contains(state, "candidate refresh") || strings.Contains(state, "candidate revision") || strings.Contains(state, "readiness"):
		return "interactive-fallback"
	default:
		return "unknown"
	}
}

func (n *Node) natInspectorReport(mode, state string) NATInspectorReport {
	snapshot := n.Snapshot()
	self := snapshot.NATDiscovery
	listeners := snapshot.ListeningAddresses
	counts := map[string]int{"tcp": 0, "quic": 0, "wss": 0}
	for _, raw := range listeners {
		address, err := multiaddr.NewMultiaddr(raw)
		if err != nil {
			continue
		}
		if isSecureWebsocketAddress(address) {
			counts["wss"]++
		} else if _, err := address.ValueForProtocol(multiaddr.P_TCP); err == nil {
			counts["tcp"]++
		}
		if _, err := address.ValueForProtocol(multiaddr.P_QUIC_V1); err == nil {
			counts["quic"]++
		}
	}
	external := snapshot.ExternalSTUN
	internalFresh := 0
	activeSocketGenerations := n.currentSocketGenerations()
	now := n.wallNow()
	for _, observation := range snapshot.STUN.Observations {
		if observation.NetworkGeneration == snapshot.NATDiscovery.NetworkGeneration &&
			activeSocketGenerations[observation.SocketID] == observation.SocketGeneration &&
			freshDiscoveryTime(observation.Checked, now, stunObservationTTL) {
			internalFresh++
		}
	}
	externalFresh := 0
	for _, observation := range external.Observations {
		if observation.Status == "observed · unverified" && now.Before(observation.ExpiresAt) &&
			observation.NetworkGeneration == snapshot.NATDiscovery.NetworkGeneration {
			externalFresh++
		}
	}
	port := snapshot.PortMapping
	candidateCounts := make(map[string]int, 8)
	candidates := n.InteractiveCandidateSnapshot(now)
	for _, candidate := range candidates {
		if candidate.Side != "local" || candidate.Freshness != "fresh" || candidate.NetworkGeneration != self.NetworkGeneration {
			continue
		}
		if candidate.SocketGeneration == 0 {
			continue
		}
		if !hasCurrentSocketGeneration(activeSocketGenerations, candidate.SocketGeneration) {
			continue
		}
		candidateCounts[diagnosticTransport(candidate.Transport)]++
	}
	candidateState := summarizeInspectorCandidates(candidates, self.NetworkGeneration, activeSocketGenerations, now)
	capabilities := inspectorCapabilities(snapshot, counts, internalFresh, externalFresh, n.coordinationV2 != nil, n.quicSockets != nil, n.host != nil, candidateCounts)
	confidence := "low"
	if self.IPv4.AutoNAT.Status == "observed" || self.IPv6.AutoNAT.Status == "observed" {
		confidence = "observation-scoped"
	}
	return NATInspectorReport{SchemaVersion: natinspector.SchemaVersion, Mode: mode, State: state,
		NetworkGeneration: self.NetworkGeneration, IPv4: self.IPv4, IPv6: self.IPv6, Hairpin: self.Hairpin, NestedNAT: self.NestedNAT,
		ListenerCounts: counts, LocalCandidates: candidateCounts, CandidateState: candidateState,
		PortMapping: NATInspectorPortMapping{Mode: safeDiagnosticToken(port.Mode), GatewayStatus: safeDiagnosticToken(port.GatewayStatus),
			Protocol: safeDiagnosticToken(port.Protocol), ActiveMappings: port.ActiveMappings, CapabilityCount: len(port.Capabilities)},
		STUN: NATInspectorSTUN{InternalMode: safeDiagnosticToken(snapshot.STUN.Mode), InternalState: safeDiagnosticToken(snapshot.STUN.ServiceStatus),
			InternalFreshCount: internalFresh, ExternalMode: external.Policy.Mode, ExternalState: external.LastResult,
			ExternalFreshCount: externalFresh, LastReason: inspectorReasonValue(external.LastError)},
		Capabilities: capabilities, Confidence: confidence,
		Limitations: []string{"Filtering behavior is UNKNOWN without an independent authorized probe; mapping observations do not imply filtering.",
			"Private addresses alone do not prove CGNAT or nested NAT; hairpin success does not prove external reachability.",
			"Listener presence proves only local socket availability; candidate availability and remote reachability are separate.",
			"Predictor eligibility and causal contribution are session-specific; availability does not prove a model was used.",
			"Opt-in session traces report model evaluation outcomes and signed candidate source sets when those boundaries execute; candidate-policy rejection details and causal predictor contribution may remain unknown.",
			"Candidate socket generation is reported separately; a signed candidate snapshot does not always bind the hint to a specific local socket identity.",
			"The current snapshot does not identify hidden NAT allocations or measure general mapping lifetime.",
			"Full mode uses only the existing bounded, reviewed External STUN policy; it does not independently probe filtering behavior or mapping lifetime, and may skip a provider when current observations are sufficient."}}
}

func hasCurrentSocketGeneration(generations map[string]uint64, candidateGeneration uint64) bool {
	if candidateGeneration == 0 {
		return false
	}
	for _, generation := range generations {
		if generation == candidateGeneration {
			return true
		}
	}
	return false
}

func summarizeInspectorCandidates(candidates []InteractiveCandidateDiagnostic, networkGeneration uint64, socketGenerations map[string]uint64, now time.Time) NATInspectorCandidateState {
	var state NATInspectorCandidateState
	for _, candidate := range candidates {
		if candidate.Freshness == "unknown" || candidate.NetworkGeneration == 0 {
			state.UnknownFreshness++
			continue
		}
		if candidate.Side == "local" {
			if networkGeneration == 0 {
				state.UnknownFreshness++
				continue
			}
			if candidate.NetworkGeneration != networkGeneration {
				state.NetworkGenerationMismatch++
				continue
			}
			if candidate.SocketGeneration == 0 {
				state.UnknownFreshness++
				continue
			}
			if !hasCurrentSocketGeneration(socketGenerations, candidate.SocketGeneration) {
				state.SocketGenerationMismatch++
				continue
			}
		}
		if candidate.Freshness == "expired" {
			state.Expired++
			continue
		}
		if candidate.Freshness != "fresh" {
			state.UnknownFreshness++
			continue
		}
		switch candidate.Side {
		case "local":
			state.FreshLocal++
		case "remote":
			state.FreshRemote++
		default:
			state.UnknownFreshness++
		}
	}
	return state
}

func inspectorCapabilities(snapshot Snapshot, listenerCounts map[string]int, internalFresh, externalFresh int, coordinationEnabled, iceEnabled, webRTCEnabled bool, candidateCounts map[string]int) []NATInspectorCapability {
	result := make([]NATInspectorCapability, 0, 18)
	add := func(name string, supported, enabled bool, availability, reason string) {
		result = append(result, NATInspectorCapability{Name: name, Supported: supported, Enabled: enabled,
			Available: availability == "available", Availability: availability, Eligibility: "unknown", Reason: reason})
	}
	localFamily := func(family NATFamilyDiscovery) string {
		switch family.LocalAddressAvailability.Value {
		case "local-listener-present":
			return "available"
		}
		if family.LocalAddressAvailability.Value == "no-local-listener" {
			return "unavailable"
		}
		return "unknown"
	}
	listener := func(count int) string {
		if count > 0 {
			return "available"
		}
		return "unavailable"
	}
	when := func(enabled bool, observed bool) string {
		if !enabled {
			return "disabled"
		}
		if observed {
			return "available"
		}
		return "unknown"
	}
	add("ipv4", true, true, localFamily(snapshot.NATDiscovery.IPv4), "availability is local-interface/listener evidence only; it does not prove external reachability")
	add("ipv6", true, true, localFamily(snapshot.NATDiscovery.IPv6), "availability is local-interface/listener evidence only; it does not prove external reachability")
	add("tcp", true, true, listener(listenerCounts["tcp"]), "availability is based on active local TCP listeners")
	add("quic", true, true, listener(listenerCounts["quic"]), "availability is based on active local QUIC listeners")
	add("wss", true, true, listener(listenerCounts["wss"]), "WSS requires a reachable candidate and does not create reachability")
	add("ice", true, iceEnabled, when(iceEnabled, candidateCounts["quic-v1"] > 0 || candidateCounts["quic"] > 0), "current local QUIC candidates are only path hints; ICE checks are not PRNL identity authentication")
	add("distributed-stun", true, snapshot.STUN.Mode != "disabled", when(snapshot.STUN.Mode != "disabled", internalFresh > 0), "only current observations for the active socket generation are available")
	add("external-stun", true, snapshot.ExternalSTUN.Policy.Mode != "disabled", when(snapshot.ExternalSTUN.Policy.Mode != "disabled", externalFresh > 0), "external observations remain unverified and disclose the requesting IP/UDP endpoint to the selected provider")
	portMappingAvailability := when(snapshot.PortMapping.Mode != "disabled", snapshot.PortMapping.ActiveMappings > 0)
	add("automatic-port-mapping", true, snapshot.PortMapping.Mode != "disabled", portMappingAvailability, "gateway detection or mapping does not prove Internet reachability")
	add("coordination-v2", true, coordinationEnabled, when(coordinationEnabled, snapshot.CoordinationCoordinators > 0), "coordinator connectivity is separate from target connectivity")
	add("relay-v2", true, snapshot.Relay.Mode != "disabled", when(snapshot.Relay.Mode != "disabled", snapshot.Relay.Reservations > 0), "Relay is a fallback path and is not Direct connectivity")
	add("dcutr", true, snapshot.HolePunch.Enabled, when(snapshot.HolePunch.Enabled, snapshot.HolePunch.Attempts > 0), "only tracer-confirmed DCUtR events count as hole-punch evidence")
	add("webrtc-direct", true, webRTCEnabled, when(webRTCEnabled, candidateCounts["webrtc-direct"] > 0 || candidateCounts["webrtc"] > 0), "availability requires a fresh local WebRTC Direct candidate; transport support does not imply NAT traversal")
	add("recovery", true, true, when(true, snapshot.Recovery.Candidates > 0), "Recovery uses the existing bounded planner and remains separate from a new Invite session")
	for _, model := range natprediction.ProductionPortfolio().Names() {
		if capability, ok := invite.PredictionCapabilityV7(model); ok {
			add(capability, true, true, "unknown", "model-specific eligibility is session-scoped and remains UNKNOWN in the global snapshot; opted-in session events record selected model and existing planner stages")
		}
	}
	return result
}

func (n *Node) inspectorShutdown() {
	if n == nil || n.natInspector == nil {
		return
	}
	n.natInspector.mu.Lock()
	n.natInspector.shutting = true
	cancel := n.natInspector.cancel
	n.natInspector.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	n.natInspector.recorder.Stop()
}

func inspectorReason(err error) string {
	if err == nil {
		return "unknown"
	}
	text := strings.ToLower(err.Error())
	switch {
	case errors.Is(err, context.Canceled), strings.Contains(text, "canceled"):
		return "canceled"
	case errors.Is(err, context.DeadlineExceeded), strings.Contains(text, "deadline"), strings.Contains(text, "timeout"):
		return "deadline-expired"
	case strings.Contains(text, "disabled"):
		return "capability-disabled"
	case strings.Contains(text, "unavailable"):
		return "transport-unavailable"
	case strings.Contains(text, "budget exhausted") || strings.Contains(text, "budget is exhausted"):
		return "attempt-budget-exhausted"
	case strings.Contains(text, "superseded by authenticated success"):
		return "superseded-by-authenticated-success"
	default:
		return "unknown"
	}
}

func inspectorReasonValue(value string) string {
	if value == "" {
		return ""
	}
	return inspectorReason(errors.New(value))
}

func diagnosticComponent(kind string) string {
	switch {
	case strings.HasPrefix(kind, "interactive-"):
		return "invite"
	case strings.HasPrefix(kind, "recovery-"):
		return "recovery"
	case strings.HasPrefix(kind, "relay-"):
		return "relay"
	case strings.HasPrefix(kind, "hole-punch-"):
		return "dcutr"
	case strings.Contains(kind, "stun"):
		return "stun"
	case strings.HasPrefix(kind, "network-") || strings.Contains(kind, "generation"):
		return "network"
	default:
		return "core"
	}
}

func diagnosticOutcome(kind string) string {
	switch {
	case strings.Contains(kind, "failed"), strings.Contains(kind, "rejected"), strings.Contains(kind, "unavailable"):
		return "failed"
	case strings.Contains(kind, "canceled"), strings.Contains(kind, "cancelled"):
		return "canceled"
	case strings.Contains(kind, "succeeded"), strings.Contains(kind, "authenticated"), strings.Contains(kind, "written"), strings.Contains(kind, "connected"), strings.Contains(kind, "delivered"):
		return "succeeded"
	case strings.Contains(kind, "attempt") || strings.Contains(kind, "started") || strings.Contains(kind, "checking"):
		return "started"
	case strings.Contains(kind, "skipped"):
		return "skipped"
	default:
		return "observed"
	}
}

func isInteractiveDialAttempt(kind string) bool {
	switch kind {
	case "interactive-v4-connectivity-attempt", "interactive-v4-reverse-attempt-started", "interactive-v4-predicted-direct-attempt", "interactive-v6-webrtc-direct-attempt":
		return true
	default:
		return false
	}
}

func diagnosticInviteRole(value string) string {
	switch value {
	case "initiator", "inviter":
		return "invite-creator"
	case "responder", "recipient":
		return "invite-recipient"
	default:
		return "unknown"
	}
}

func diagnosticState(value string) string {
	if value == "" {
		return "unknown"
	}
	value = strings.ReplaceAll(value, "·", " ")
	return safeDiagnosticToken(strings.Join(strings.Fields(value), "-"))
}

func diagnosticTransport(value string) string {
	value = strings.TrimPrefix(value, "libp2p-")
	switch value {
	case "quic-v1", "quic", "tcp", "wss", "webrtc", "webrtc-direct", "relay-v2", "libp2p-relay-v2", "unknown":
		return value
	default:
		return "unknown"
	}
}

func diagnosticModel(value string) string {
	switch value {
	case "n_plus_1", "evm", "psm", "variable_increment", "adaptive_statistical":
		return value
	case "combined", "combined_portfolio":
		return "combined_portfolio"
	default:
		return "unknown"
	}
}

func diagnosticStrategyName(value string) string {
	switch connectivityStrategy(value) {
	case strategyInteractiveICE:
		return "ice"
	case strategyInteractiveDirect:
		return "direct"
	case strategyInteractivePredictedDirect:
		return "predicted-direct"
	case strategyInteractiveWebRTC:
		return "webrtc-direct"
	case strategyInteractiveCoordination:
		return "coordination"
	case strategyInteractiveDirectRetry:
		return "direct-retry"
	case strategyInteractiveRelay:
		return "relay"
	case strategyRecoveryDirect:
		return "recovery-direct"
	case strategyRecoveryRefresh:
		return "recovery-refresh"
	case strategyRecoveryDirectRetry:
		return "recovery-direct-retry"
	case strategyRecoveryCoordination:
		return "recovery-coordination"
	default:
		return "unknown"
	}
}

func diagnosticStrategyComponent(strategy connectivityStrategy) string {
	switch strategy {
	case strategyRecoveryDirect, strategyRecoveryRefresh, strategyRecoveryDirectRetry, strategyRecoveryCoordination:
		return "recovery"
	default:
		return "planner"
	}
}

func safeDiagnosticToken(value string) string {
	if strings.ContainsAny(value, ".:/\\") {
		return "unknown"
	}
	var out strings.Builder
	for _, r := range strings.ToLower(value) {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-' || r == '_' || r == '.' {
			out.WriteRune(r)
		} else if r == ' ' || r == '·' || r == '/' {
			out.WriteByte('-')
		}
		if out.Len() >= 64 {
			break
		}
	}
	if out.Len() == 0 {
		return "unknown"
	}
	return out.String()
}

func localConnectionDirection(conn network.Conn) string {
	if conn == nil {
		return "unknown"
	}
	switch conn.Stat().Direction {
	case network.DirInbound:
		return "inbound"
	case network.DirOutbound:
		return "outbound"
	default:
		return "unknown"
	}
}

func localConnectionPath(conn network.Conn) string {
	if conn == nil {
		return "unknown"
	}
	if connectionTransport(conn) == "libp2p-relay-v2" {
		return "relay"
	}
	return "direct"
}

func (n *Node) interactiveSocketGenerationForSession(sessionID string) uint64 {
	if n == nil || sessionID == "" {
		return 0
	}
	n.interactiveMu.Lock()
	defer n.interactiveMu.Unlock()
	if entry := n.interactiveSessions[sessionID]; entry != nil && entry.v5 != nil {
		return entry.v5.socketGeneration
	}
	return 0
}

func connectionSocketGeneration(n *Node, connection network.Conn) uint64 {
	if n == nil || connection == nil {
		return 0
	}
	_, generation, _ := n.connectionSocketEvidence(connection.LocalMultiaddr())
	return generation
}

func inspectorFamilyStatus(report NATFamilyDiscovery) string {
	if report.Family == "" {
		return "unknown"
	}
	return report.LocalAddressAvailability.Value
}
