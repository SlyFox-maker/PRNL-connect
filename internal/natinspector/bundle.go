package natinspector

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"
	"time"
)

const (
	MaxBundleBytes      = 4 << 20
	MaxBundleEntryBytes = 2 << 20
	MaxBundleFiles      = 4
)

type Manifest struct {
	SchemaVersion int    `json:"schema_version"`
	Format        string `json:"format"`
	GeneratedAt   string `json:"generated_at,omitempty"`
	BuildRevision string `json:"build_revision,omitempty"`
	Platform      string `json:"platform,omitempty"`
	Architecture  string `json:"architecture,omitempty"`
	EventCount    int    `json:"event_count"`
	DroppedEvents uint64 `json:"dropped_events"`
	Limitations   string `json:"limitations"`
}

type BundleSummary struct {
	SchemaVersion int     `json:"schema_version"`
	Diagnostic    Summary `json:"diagnostic"`
}

// Summary is the only diagnostic report shape permitted in an exported bundle.
// It has no endpoint, free-form text, filesystem path, or identity fields.
type Summary struct {
	SchemaVersion     int                 `json:"schema_version"`
	Mode              string              `json:"mode"`
	State             string              `json:"state"`
	NetworkGeneration uint64              `json:"network_generation"`
	Confidence        string              `json:"confidence"`
	Findings          []Finding           `json:"findings"`
	Counts            []NamedCount        `json:"counts"`
	Capabilities      []CapabilitySummary `json:"capabilities"`
	Limitations       []string            `json:"limitations"`
}

type Finding struct {
	Name              string `json:"name"`
	Status            string `json:"status"`
	Value             string `json:"value"`
	Confidence        string `json:"confidence"`
	Provenance        string `json:"provenance"`
	ReasonCode        string `json:"reason_code"`
	AgeMillis         int64  `json:"age_ms,omitempty"`
	RemainingMillis   int64  `json:"remaining_ms,omitempty"`
	NetworkGeneration uint64 `json:"network_generation,omitempty"`
	SocketGeneration  uint64 `json:"socket_generation,omitempty"`
}

type NamedCount struct {
	Name  string `json:"name"`
	Count int    `json:"count"`
}

type CapabilitySummary struct {
	Name         string `json:"name"`
	Supported    bool   `json:"supported"`
	Enabled      bool   `json:"enabled"`
	Availability string `json:"availability"`
	Eligibility  string `json:"eligibility"`
}

// WriteBundle writes a fixed-path, bounded ZIP archive without overwriting an
// existing file. The caller must supply a sanitized summary and events.
func WriteBundle(path string, manifest Manifest, summary Summary, events []Event) (err error) {
	if strings.TrimSpace(path) == "" {
		return errors.New("an export destination is required")
	}
	if len(events) > MaxEvents {
		return fmt.Errorf("event count exceeds %d", MaxEvents)
	}
	if manifest.SchemaVersion == 0 {
		manifest.SchemaVersion = SchemaVersion
	}
	if manifest.SchemaVersion != SchemaVersion {
		return errors.New("unsupported diagnostic schema version")
	}
	manifest.BuildRevision = boundedToken(manifest.BuildRevision)
	manifest.Platform = boundedToken(manifest.Platform)
	manifest.Architecture = boundedToken(manifest.Architecture)
	if manifest.GeneratedAt != "" {
		if _, parseErr := time.Parse(time.RFC3339Nano, manifest.GeneratedAt); parseErr != nil {
			return errors.New("diagnostic generation time is malformed")
		}
	}
	manifest.Format = "prnl-nat-inspector"
	manifest.EventCount = len(events)
	manifest.Limitations = "Local observations only; network reachability, NAT subtype, remote receipt, and causal strategy contribution remain unknown unless explicitly evidenced. Bundle identifiers are randomized per recording."
	manifestBytes, err := json.Marshal(manifest)
	if err != nil {
		return fmt.Errorf("encode diagnostic manifest: %w", err)
	}
	if err := validateSummary(summary); err != nil {
		return err
	}
	summaryBytes, err := json.Marshal(BundleSummary{SchemaVersion: SchemaVersion, Diagnostic: summary})
	if err != nil {
		return fmt.Errorf("encode diagnostic summary: %w", err)
	}
	var eventBytes bytes.Buffer
	for _, event := range events {
		if !validEvent(event) {
			return errors.New("event is invalid or contains attributes outside the sanitized schema")
		}
		line, marshalErr := json.Marshal(event)
		if marshalErr != nil {
			return fmt.Errorf("encode diagnostic event: %w", marshalErr)
		}
		if eventBytes.Len()+len(line)+1 > MaxEventBytes {
			return errors.New("event stream exceeds the export byte limit")
		}
		eventBytes.Write(line)
		eventBytes.WriteByte('\n')
	}
	entries := map[string][]byte{"manifest.json": manifestBytes, "summary.json": summaryBytes, "events.jsonl": eventBytes.Bytes()}
	var archiveBytes bytes.Buffer
	writer := zip.NewWriter(&archiveBytes)
	for _, name := range []string{"manifest.json", "summary.json", "events.jsonl"} {
		entry, createErr := writer.Create(name)
		if createErr == nil {
			_, createErr = entry.Write(entries[name])
		}
		if createErr != nil {
			_ = writer.Close()
			return fmt.Errorf("write diagnostic bundle entry: %w", createErr)
		}
	}
	if err = writer.Close(); err != nil {
		return fmt.Errorf("close diagnostic bundle: %w", err)
	}
	if archiveBytes.Len() > MaxBundleBytes {
		return errors.New("diagnostic bundle exceeds the size limit")
	}
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return fmt.Errorf("create diagnostic bundle without overwriting: %w", err)
	}
	created := true
	defer func() {
		if created {
			_ = os.Remove(path)
		}
	}()
	if _, err = file.Write(archiveBytes.Bytes()); err != nil {
		_ = file.Close()
		return errors.New("write diagnostic bundle file")
	}
	if err = file.Close(); err != nil {
		return errors.New("close diagnostic bundle file")
	}
	created = false
	return nil
}

func validateSummary(summary Summary) error {
	if summary.SchemaVersion != SchemaVersion || !enum(summary.Mode, "quick", "full", "export") ||
		!enum(summary.State, "idle", "running", "complete", "canceled", "inconclusive", "unavailable", "unknown") ||
		!enum(summary.Confidence, "unknown", "low", "observation-scoped") || len(summary.Findings) > 64 ||
		len(summary.Counts) > 64 || len(summary.Capabilities) > 32 || len(summary.Limitations) > 16 {
		return errors.New("diagnostic summary is invalid or exceeds its schema bounds")
	}
	seen := make(map[string]struct{}, len(summary.Findings))
	for _, finding := range summary.Findings {
		if !summaryFindingName(finding.Name) || !enum(finding.Status, "unknown", "observed", "checking") ||
			!summaryValue(finding.Value) || !summaryConfidence(finding.Confidence) || !summaryProvenance(finding.Provenance) ||
			!summaryReason(finding.ReasonCode) || finding.AgeMillis < 0 || finding.AgeMillis > int64((24*time.Hour)/time.Millisecond) ||
			finding.RemainingMillis < 0 || finding.RemainingMillis > int64((24*time.Hour)/time.Millisecond) ||
			finding.NetworkGeneration > 1e9 || finding.SocketGeneration > 1e9 {
			return errors.New("diagnostic summary contains an unsupported finding")
		}
		if _, exists := seen[finding.Name]; exists {
			return errors.New("diagnostic summary contains duplicate findings")
		}
		seen[finding.Name] = struct{}{}
	}
	seen = make(map[string]struct{}, len(summary.Counts))
	for _, count := range summary.Counts {
		if !summaryCountName(count.Name) || count.Count < 0 || count.Count > 1e6 {
			return errors.New("diagnostic summary contains an unsupported count")
		}
		if _, exists := seen[count.Name]; exists {
			return errors.New("diagnostic summary contains duplicate counts")
		}
		seen[count.Name] = struct{}{}
	}
	seen = make(map[string]struct{}, len(summary.Capabilities))
	for _, capability := range summary.Capabilities {
		if !summaryCapabilityName(capability.Name) {
			return errors.New("diagnostic summary contains an unsupported capability name")
		}
		if !enum(capability.Availability, "available", "unavailable", "unknown", "disabled") ||
			!enum(capability.Eligibility, "available", "unavailable", "unknown", "disabled") {
			return errors.New("diagnostic summary contains an unsupported capability state")
		}
		if _, exists := seen[capability.Name]; exists {
			return errors.New("diagnostic summary contains duplicate capabilities")
		}
		seen[capability.Name] = struct{}{}
	}
	for _, limitation := range summary.Limitations {
		if !enum(limitation, "filtering-unknown", "private-address-is-not-cgnat-proof", "hairpin-is-not-external-reachability",
			"listener-is-not-remote-reachability", "predictor-causality-unavailable", "candidate-socket-binding-limited",
			"mapping-allocation-history-unavailable", "full-mode-uses-reviewed-stun-policy") {
			return errors.New("diagnostic summary contains an unsupported limitation")
		}
	}
	return nil
}

func enum(value string, allowed ...string) bool {
	for _, candidate := range allowed {
		if value == candidate {
			return true
		}
	}
	return false
}

func summaryFindingName(value string) bool {
	if enum(value, "hairpin", "nested-nat", "port-mapping-mode", "port-mapping-gateway", "port-mapping-protocol",
		"stun-internal-mode", "stun-internal-state", "stun-external-mode", "stun-external-state") {
		return true
	}
	for _, family := range []string{"ipv4", "ipv6"} {
		for _, suffix := range []string{"local-address", "autonat", "authenticated-inbound", "authenticated-outbound",
			"tcp-local", "tcp-mapping", "tcp-filtering", "tcp-stability", "tcp-allocator", "udp-local", "udp-mapping",
			"udp-filtering", "udp-stability", "udp-allocator"} {
			if value == family+"-"+suffix {
				return true
			}
		}
	}
	return false
}

func summaryCountName(value string) bool {
	return enum(value, "listener-tcp", "listener-quic", "listener-wss", "candidate-quic-v1", "candidate-quic",
		"candidate-tcp", "candidate-wss", "candidate-webrtc", "candidate-webrtc-direct", "candidate-relay-v2",
		"candidate-unknown", "candidate-local-fresh", "candidate-remote-fresh", "candidate-expired",
		"candidate-unknown-freshness", "candidate-network-generation-mismatch", "candidate-socket-generation-mismatch",
		"port-mapping-active", "port-mapping-capabilities", "stun-internal-fresh", "stun-external-fresh")
}

func summaryCapabilityName(value string) bool {
	return enum(value, "ipv4", "ipv6", "tcp", "quic", "wss", "ice", "ice-assisted-quic", "distributed-stun", "external-stun",
		"automatic-port-mapping", "coordination", "coordination-v2", "relay-v2", "dcutr", "webrtc-direct", "recovery",
		"direct-genesis", "nat-self-discovery", "peer-assisted-coordination", "predictive-traversal", "wss-coordinator-underlay",
		"predictor-n_plus_1", "predictor-evm", "predictor-psm", "predictor-variable_increment", "predictor-adaptive_statistical", "predictor-combined",
		"predictor-n-plus-one", "predictor-variable-increment", "predictor-adaptive-statistical", "predictor-combined-portfolio")
}

func profileCapabilityName(value string) bool {
	return enum(value, "automatic-port-mapping", "coordination-v2", "dcutr", "direct-genesis", "distributed-stun", "external-stun",
		"ice-assisted-quic", "ipv4", "ipv6", "nat-self-discovery", "peer-assisted-coordination", "predictive-traversal",
		"predictor-adaptive-statistical", "predictor-combined-portfolio", "predictor-evm", "predictor-n-plus-one",
		"predictor-psm", "predictor-variable-increment", "quic", "recovery", "relay-v2", "tcp", "webrtc-direct", "wss",
		"wss-coordinator-underlay")
}

func summaryValue(value string) bool {
	return enum(value, "unknown", "checking", "observed", "public", "private", "authenticated-direct-success",
		"local-listener-present", "no-local-listener", "local-tcp-listener-present", "no-local-tcp-listener",
		"local-udp-listener-present", "no-local-udp-listener", "endpoint-independent", "address-dependent",
		"address-and-port-dependent", "endpoint-independent-filtering", "address-dependent-filtering",
		"address-and-port-dependent-filtering", "stable", "unstable", "bounded-self-mapping-check",
		"returned-to-own-socket", "disabled", "enabled", "auto", "discovering", "rechecking", "unavailable",
		"partial", "pcp", "nat-pmp", "upnp", "running", "cancelled", "failed", "observed-unverified",
		"rejected-non-public", "mapped-unverified", "udp", "tcp", "not-checked")
}

func summaryConfidence(value string) bool {
	return enum(value, "unknown", "low", "observation-scoped", "confirmed-path", "local-observation", "observed",
		"medium", "high", "packet-returned", "pending")
}

func summaryProvenance(value string) bool {
	return enum(value, "unknown", "libp2p-autonat", "authenticated-connection", "bounded-stun-observations",
		"observed-mapping-port-sequence", "libp2p-listener-snapshot", "shared-socket-self-nonce")
}

func summaryReason(value string) bool {
	return enum(value, "unknown", "insufficient-evidence", "stale-observation", "local-only-evidence",
		"path-specific-evidence", "unsupported-observation")
}

func boundedToken(value string) string {
	if value == "" || len(value) > 64 || !safeDiagnosticToken(value) {
		return "unknown"
	}
	return value
}

type Analysis struct {
	SchemaVersion        int                           `json:"schema_version"`
	EventCount           int                           `json:"event_count"`
	SessionCount         int                           `json:"session_count"`
	DroppedEvents        uint64                        `json:"dropped_events"`
	FirstEventMS         int64                         `json:"first_event_ms,omitempty"`
	LastEventMS          int64                         `json:"last_event_ms,omitempty"`
	Components           map[string]int                `json:"components"`
	Outcomes             map[string]int                `json:"outcomes"`
	Reasons              map[string]int                `json:"reason_counts"`
	Strategies           []StrategyAnalysis            `json:"strategies"`
	Capabilities         []CapabilityAnalysis          `json:"capabilities,omitempty"`
	Predictors           []PredictorAnalysis           `json:"predictors,omitempty"`
	PredictionCandidates []PredictionCandidateAnalysis `json:"prediction_candidates,omitempty"`
	Sessions             []SessionAnalysis             `json:"sessions"`
	Gaps                 []string                      `json:"diagnostic_gaps"`
}

// CapabilityAnalysis keeps signed profile observations separate from
// execution boundaries. Snapshot counters count observations, so revisions
// may contribute more than once.
type CapabilityAnalysis struct {
	Name                     string `json:"name"`
	Supported                bool   `json:"local_supported"`
	Enabled                  bool   `json:"local_enabled"`
	Availability             string `json:"local_availability"`
	Eligibility              string `json:"local_eligibility"`
	LocalProfileSnapshots    int    `json:"local_profile_snapshots"`
	LocalAdvertised          int    `json:"local_advertised_snapshots"`
	LocalEnabledSnapshots    int    `json:"local_enabled_snapshots"`
	LocalAvailableSnapshots  int    `json:"local_available_snapshots"`
	RemoteProfileSnapshots   int    `json:"remote_profile_snapshots"`
	RemoteAdvertised         int    `json:"remote_advertised_snapshots"`
	RemoteEnabledSnapshots   int    `json:"remote_enabled_snapshots"`
	RemoteAvailableSnapshots int    `json:"remote_available_snapshots"`
	Scheduled                int    `json:"scheduled_stages"`
	Started                  int    `json:"started_stages"`
	Attempts                 int    `json:"attempts"`
	ICENominations           int    `json:"ice_nominations"`
	AuthenticatedPaths       int    `json:"authenticated_paths"`
}

// StrategyAnalysis summarizes only strategy stages present in the captured
// Core trace. It does not infer skipped or eligible strategies from absence.
type StrategyAnalysis struct {
	Name        string         `json:"name"`
	Scheduled   int            `json:"scheduled_events"`
	Started     int            `json:"started_events"`
	Finished    int            `json:"finished_events"`
	Skipped     int            `json:"skipped_events"`
	SkipReasons map[string]int `json:"skip_reasons,omitempty"`
	Outcomes    map[string]int `json:"outcomes"`
}

// PredictorAnalysis contains only candidate-generation observations present
// in the bundle; absence does not imply that a model was evaluated or skipped.
type PredictorAnalysis struct {
	Model     string         `json:"model"`
	Evaluated int            `json:"evaluated_events"`
	Generated int            `json:"generated_candidates"`
	Outcomes  map[string]int `json:"outcomes"`
	Reasons   map[string]int `json:"reason_counts,omitempty"`
}

// PredictionCandidateAnalysis groups model evaluations that referred to one
// serialized, unverified candidate. It does not claim which model caused a
// later ICE nomination or authenticated connection.
type PredictionCandidateAnalysis struct {
	Session          string   `json:"session"`
	Index            int      `json:"prediction_index"`
	EvaluatedModels  []string `json:"evaluated_models,omitempty"`
	SerializedModels []string `json:"serialized_models,omitempty"`
}

type SessionAnalysis struct {
	Session                string   `json:"session"`
	EventCount             int      `json:"event_count"`
	FirstBoundary          string   `json:"first_observed_boundary"`
	LastBoundary           string   `json:"last_observed_boundary"`
	LastConfirmedBoundary  string   `json:"last_confirmed_boundary,omitempty"`
	LastProofState         string   `json:"last_proof_state,omitempty"`
	LastAuthorizationState string   `json:"last_authorization_state,omitempty"`
	InviteRoles            []string `json:"invite_roles,omitempty"`
	Directions             []string `json:"connection_directions,omitempty"`
	DialInitiators         []string `json:"dial_initiators,omitempty"`
	Paths                  []string `json:"paths,omitempty"`
	ConnectivityPhases     []string `json:"connectivity_phases,omitempty"`
	Transports             []string `json:"transports,omitempty"`
	Outcomes               []string `json:"outcomes,omitempty"`
}

// AnalyzeBundle validates and summarizes an untrusted archive entirely
// offline. It does not execute files, follow paths, or make network requests.
func AnalyzeBundle(data []byte) (Analysis, error) {
	var result Analysis
	if len(data) == 0 || len(data) > MaxBundleBytes {
		return result, errors.New("bundle size is empty or exceeds the limit")
	}
	archive, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return result, errors.New("invalid diagnostic ZIP archive")
	}
	if len(archive.File) > MaxBundleFiles {
		return result, errors.New("diagnostic archive contains too many files")
	}
	contents := make(map[string][]byte, len(archive.File))
	var totalUncompressed int
	for _, file := range archive.File {
		if file.Name != "manifest.json" && file.Name != "summary.json" && file.Name != "events.jsonl" {
			return result, errors.New("diagnostic archive contains an unsupported path")
		}
		if file.Mode()&os.ModeSymlink != 0 || file.FileInfo().IsDir() {
			return result, errors.New("diagnostic archive contains a non-regular entry")
		}
		if _, exists := contents[file.Name]; exists {
			return result, errors.New("diagnostic archive contains duplicate entries")
		}
		reader, openErr := file.Open()
		if openErr != nil {
			return result, errors.New("cannot open diagnostic archive entry")
		}
		limited := io.LimitReader(reader, MaxBundleEntryBytes+1)
		body, readErr := io.ReadAll(limited)
		closeErr := reader.Close()
		if readErr != nil || closeErr != nil || len(body) > MaxBundleEntryBytes {
			return result, errors.New("diagnostic archive entry is invalid or exceeds the limit")
		}
		totalUncompressed += len(body)
		if totalUncompressed > MaxBundleBytes {
			return result, errors.New("diagnostic archive exceeds the uncompressed size limit")
		}
		contents[file.Name] = body
	}
	if len(contents) != 3 {
		return result, errors.New("diagnostic archive is missing required files")
	}
	var manifest Manifest
	if err := decodeStrict(contents["manifest.json"], &manifest); err != nil || manifest.SchemaVersion != SchemaVersion || manifest.Format != "prnl-nat-inspector" {
		return result, errors.New("unsupported or malformed diagnostic manifest")
	}
	var summary BundleSummary
	if err := decodeStrict(contents["summary.json"], &summary); err != nil || summary.SchemaVersion != SchemaVersion || validateSummary(summary.Diagnostic) != nil {
		return result, errors.New("unsupported or malformed diagnostic summary")
	}
	result = Analysis{SchemaVersion: SchemaVersion, DroppedEvents: manifest.DroppedEvents,
		Components: make(map[string]int), Outcomes: make(map[string]int), Reasons: make(map[string]int)}
	sessionIndex := make(map[string]int)
	strategyIndex := make(map[string]int)
	predictorIndex := make(map[string]int)
	predictionCandidateIndex := make(map[string]int)
	capabilityIndex := make(map[string]int, len(summary.Diagnostic.Capabilities))
	for _, capability := range summary.Diagnostic.Capabilities {
		capabilityIndex[capability.Name] = len(result.Capabilities)
		result.Capabilities = append(result.Capabilities, CapabilityAnalysis{Name: capability.Name,
			Supported: capability.Supported, Enabled: capability.Enabled, Availability: capability.Availability,
			Eligibility: capability.Eligibility})
	}
	lines := bytes.Split(contents["events.jsonl"], []byte{'\n'})
	var previousSequence uint64
	var previousElapsed int64
	for _, line := range lines {
		if len(bytes.TrimSpace(line)) == 0 {
			continue
		}
		if result.EventCount >= MaxEvents {
			return Analysis{}, errors.New("event stream contains too many records")
		}
		var event Event
		if err := decodeStrict(line, &event); err != nil || !validEvent(event) {
			return Analysis{}, errors.New("diagnostic event is malformed or contains unsupported fields")
		}
		if event.Sequence <= previousSequence || event.ElapsedMillis < previousElapsed {
			return Analysis{}, errors.New("diagnostic event order is invalid")
		}
		previousSequence, previousElapsed = event.Sequence, event.ElapsedMillis
		result.EventCount++
		result.Components[event.Component]++
		result.Outcomes[event.Outcome]++
		if event.ReasonCode != "unknown" {
			result.Reasons[event.ReasonCode]++
		}
		if event.Component == "planner" && (event.Type == "strategy-stage-scheduled" || event.Type == "strategy-stage-started" ||
			event.Type == "strategy-stage-finished" || event.Type == "strategy-stage-skipped") {
			name := attributeString(event, "strategy")
			if name != "" {
				index, ok := strategyIndex[name]
				if !ok {
					index = len(result.Strategies)
					strategyIndex[name] = index
					result.Strategies = append(result.Strategies, StrategyAnalysis{Name: name, Outcomes: make(map[string]int), SkipReasons: make(map[string]int)})
				}
				strategy := &result.Strategies[index]
				if capability := diagnosticStrategyCapability(name); capability != "" {
					if capabilityPosition, exists := capabilityIndex[capability]; exists {
						if event.Type == "strategy-stage-scheduled" {
							result.Capabilities[capabilityPosition].Scheduled++
						} else if event.Type == "strategy-stage-started" {
							result.Capabilities[capabilityPosition].Started++
						}
					}
				}
				switch event.Type {
				case "strategy-stage-scheduled":
					strategy.Scheduled++
				case "strategy-stage-started":
					strategy.Started++
				case "strategy-stage-skipped":
					strategy.Skipped++
					if event.ReasonCode != "unknown" {
						strategy.SkipReasons[event.ReasonCode]++
					}
				case "strategy-stage-finished":
					strategy.Finished++
					strategy.Outcomes[event.Outcome]++
				}
			}
		}
		if event.Component == "capability" && event.Type == "signed-profile-state" {
			name := attributeString(event, "capability")
			capabilityPosition, exists := capabilityIndex[name]
			if !exists && profileCapabilityName(name) {
				capabilityPosition = len(result.Capabilities)
				capabilityIndex[name] = capabilityPosition
				result.Capabilities = append(result.Capabilities, CapabilityAnalysis{Name: name, Availability: "unknown", Eligibility: "unknown"})
				exists = true
			}
			if exists {
				supported, supportedKnown := attributeBool(event, "capability_supported")
				enabled, enabledKnown := attributeBool(event, "capability_enabled")
				available, availableKnown := attributeBool(event, "capability_available")
				if supportedKnown && enabledKnown && availableKnown {
					capability := &result.Capabilities[capabilityPosition]
					switch attributeString(event, "actor") {
					case "local":
						capability.LocalProfileSnapshots++
						if supported {
							capability.LocalAdvertised++
						}
						if enabled {
							capability.LocalEnabledSnapshots++
						}
						if available {
							capability.LocalAvailableSnapshots++
						}
					case "remote":
						capability.RemoteProfileSnapshots++
						if supported {
							capability.RemoteAdvertised++
						}
						if enabled {
							capability.RemoteEnabledSnapshots++
						}
						if available {
							capability.RemoteAvailableSnapshots++
						}
					}
				}
			}
		}
		if event.Component == "invite" && event.Type == "dial-attempt-finished" {
			if capability := diagnosticTransportCapability(attributeString(event, "transport")); capability != "" {
				if capabilityPosition, exists := capabilityIndex[capability]; exists {
					result.Capabilities[capabilityPosition].Attempts++
				}
			}
		}
		if event.Component == "ice" && event.Type == "ice-nomination" {
			if capabilityPosition, exists := capabilityIndex["ice-assisted-quic"]; exists {
				result.Capabilities[capabilityPosition].ICENominations++
			}
		}
		if event.Component == "transport" && event.Type == "connection-path-observed" && event.Confidence == "libp2p-peer-authenticated" {
			if capability := diagnosticTransportCapability(attributeString(event, "transport")); capability != "" {
				if capabilityPosition, exists := capabilityIndex[capability]; exists {
					result.Capabilities[capabilityPosition].AuthenticatedPaths++
				}
			}
		}
		if event.Component == "predictor" && (event.Type == "candidate-generated" || event.Type == "model-evaluated") {
			model := attributeString(event, "predictor_model")
			if model != "" {
				index, ok := predictorIndex[model]
				if !ok {
					index = len(result.Predictors)
					predictorIndex[model] = index
					result.Predictors = append(result.Predictors, PredictorAnalysis{Model: model, Outcomes: make(map[string]int), Reasons: make(map[string]int)})
				}
				prediction := &result.Predictors[index]
				if event.Type == "candidate-generated" {
					prediction.Generated++
				} else {
					prediction.Evaluated++
				}
				prediction.Outcomes[event.Outcome]++
				if event.ReasonCode != "unknown" {
					prediction.Reasons[event.ReasonCode]++
				}
				if event.Session != "" {
					candidateIndex, known := diagnosticIndex(event, "candidate_index")
					if event.Type == "candidate-generated" {
						candidateIndex, known = diagnosticIndex(event, "prediction_index")
					}
					if known {
						key := fmt.Sprintf("%s:%d", event.Session, candidateIndex)
						groupIndex, exists := predictionCandidateIndex[key]
						if !exists {
							groupIndex = len(result.PredictionCandidates)
							predictionCandidateIndex[key] = groupIndex
							result.PredictionCandidates = append(result.PredictionCandidates, PredictionCandidateAnalysis{
								Session: event.Session, Index: candidateIndex})
						}
						group := &result.PredictionCandidates[groupIndex]
						if event.Type == "candidate-generated" {
							group.SerializedModels = appendUnique(group.SerializedModels, model)
						} else if event.Outcome == "candidate-selected" || event.Outcome == "candidate-deduplicated" {
							group.EvaluatedModels = appendUnique(group.EvaluatedModels, model)
						}
					}
				}
			}
		}
		if result.EventCount == 1 {
			result.FirstEventMS = event.ElapsedMillis
		}
		result.LastEventMS = event.ElapsedMillis
		if event.Session == "" {
			continue
		}
		index, ok := sessionIndex[event.Session]
		if !ok {
			index = len(result.Sessions)
			sessionIndex[event.Session] = index
			result.Sessions = append(result.Sessions, SessionAnalysis{Session: event.Session,
				FirstBoundary: boundary(event), LastBoundary: boundary(event)})
		}
		session := &result.Sessions[index]
		session.EventCount++
		session.LastBoundary = boundary(event)
		if confirmed := confirmedBoundary(event); confirmed != "" {
			session.LastConfirmedBoundary = confirmed
		}
		if state := attributeString(event, "proof_state"); state != "" {
			session.LastProofState = state
		}
		if state := attributeString(event, "authorization"); state != "" {
			session.LastAuthorizationState = state
		}
		session.InviteRoles = appendUnique(session.InviteRoles, attributeString(event, "invite_role"))
		session.Directions = appendUnique(session.Directions, attributeString(event, "direction"))
		session.DialInitiators = appendUnique(session.DialInitiators, attributeString(event, "dial_initiator"))
		session.Paths = appendUnique(session.Paths, attributeString(event, "path"))
		session.ConnectivityPhases = appendUnique(session.ConnectivityPhases, attributeString(event, "connectivity_phase"))
		session.Transports = appendUnique(session.Transports, attributeString(event, "transport"))
		session.Outcomes = appendUnique(session.Outcomes, event.Outcome)
	}
	result.SessionCount = len(result.Sessions)
	if result.EventCount == 0 {
		result.Gaps = append(result.Gaps, "no diagnostic events were recorded")
	}
	if result.DroppedEvents > 0 {
		result.Gaps = append(result.Gaps, "one or more events were dropped at the configured resource bound")
	}
	if result.Outcomes["unknown"] > 0 {
		result.Gaps = append(result.Gaps, "some event outcomes remain unknown")
	}
	result.Gaps = append(result.Gaps, "planner and predictor traces report recorded execution boundaries only; absence of an event is not evidence that a mechanism was eligible, attempted, rejected, or causally selected")
	if manifest.EventCount != result.EventCount {
		return Analysis{}, errors.New("manifest event count does not match event stream")
	}
	for _, session := range result.Sessions {
		sort.Strings(session.InviteRoles)
		sort.Strings(session.Directions)
		sort.Strings(session.DialInitiators)
		sort.Strings(session.Paths)
		sort.Strings(session.ConnectivityPhases)
		sort.Strings(session.Transports)
		sort.Strings(session.Outcomes)
	}
	sort.Slice(result.Strategies, func(i, j int) bool { return result.Strategies[i].Name < result.Strategies[j].Name })
	sort.Slice(result.Predictors, func(i, j int) bool { return result.Predictors[i].Model < result.Predictors[j].Model })
	sort.Slice(result.Capabilities, func(i, j int) bool { return result.Capabilities[i].Name < result.Capabilities[j].Name })
	for index := range result.PredictionCandidates {
		sort.Strings(result.PredictionCandidates[index].EvaluatedModels)
		sort.Strings(result.PredictionCandidates[index].SerializedModels)
	}
	sort.Slice(result.PredictionCandidates, func(i, j int) bool {
		if result.PredictionCandidates[i].Session != result.PredictionCandidates[j].Session {
			return result.PredictionCandidates[i].Session < result.PredictionCandidates[j].Session
		}
		return result.PredictionCandidates[i].Index < result.PredictionCandidates[j].Index
	})
	return result, nil
}

func diagnosticStrategyCapability(strategy string) string {
	switch strategy {
	case "ice":
		return "ice-assisted-quic"
	case "direct", "direct-retry":
		return "direct-genesis"
	case "webrtc-direct":
		return "webrtc-direct"
	case "coordination", "recovery-coordination":
		return "coordination-v2"
	case "relay":
		return "relay-v2"
	case "recovery-direct", "recovery-refresh", "recovery-direct-retry":
		return "recovery"
	default:
		return ""
	}
}

func diagnosticTransportCapability(transport string) string {
	switch transport {
	case "quic", "quic-v1":
		return "quic"
	case "tcp":
		return "tcp"
	case "wss":
		return "wss"
	case "webrtc", "webrtc-direct":
		return "webrtc-direct"
	case "relay-v2":
		return "relay-v2"
	default:
		return ""
	}
}

func attributeBool(event Event, key string) (bool, bool) {
	value, ok := event.Attributes[key].(bool)
	return value, ok
}

func diagnosticIndex(event Event, key string) (int, bool) {
	value, ok := event.Attributes[key]
	if !ok {
		return 0, false
	}
	switch number := value.(type) {
	case float64:
		if number < 0 || number != float64(int(number)) || number > float64(MaxEvents) {
			return 0, false
		}
		return int(number), true
	case int:
		if number < 0 || number > MaxEvents {
			return 0, false
		}
		return number, true
	case json.Number:
		parsed, err := number.Int64()
		if err != nil || parsed < 0 || parsed > MaxEvents {
			return 0, false
		}
		return int(parsed), true
	default:
		return 0, false
	}
}

func confirmedBoundary(event Event) string {
	switch {
	case event.Component == "transport" && event.Type == "connection-path-observed" && event.Confidence == "libp2p-peer-authenticated":
		return "libp2p-peer-authenticated-path-observed"
	case event.Component == "invite" && event.Type == "interactive-v4-proof-response-written":
		return "proof-response-written-locally-remote-receipt-unknown"
	case event.Component == "invite" && event.Type == "interactive-v4-session-authenticated":
		return "invite-proof-verified-locally"
	case event.Component == "invite" && event.Type == "interactive-post-connect-validated":
		return "post-connect-control-validated"
	default:
		return ""
	}
}

func decodeStrict(data []byte, target any) error {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return err
	}
	if decoder.Decode(new(any)) != io.EOF {
		return errors.New("trailing JSON data")
	}
	return nil
}

func validEvent(event Event) bool {
	if event.SchemaVersion != SchemaVersion || event.Sequence == 0 || event.ElapsedMillis < 0 ||
		!safeDiagnosticToken(event.Component) || !safeDiagnosticToken(event.Type) ||
		!safeDiagnosticToken(event.Outcome) || !safeDiagnosticToken(event.ReasonCode) ||
		!safeDiagnosticToken(event.Confidence) {
		return false
	}
	for _, id := range []string{event.Session, event.Peer} {
		if id != "" && !safePseudonym.MatchString(id) {
			return false
		}
	}
	for key, value := range event.Attributes {
		if _, ok := allowedAttributes[key]; !ok {
			return false
		}
		switch typed := value.(type) {
		case string:
			if !safeDiagnosticToken(typed) || key == "capability" && !profileCapabilityName(typed) {
				return false
			}
		case bool:
			if key != "control_validated" && key != "ice_nominated" && key != "capability_supported" && key != "capability_enabled" && key != "capability_available" {
				return false
			}
		case float64:
			if typed < 0 || typed > 1e9 || typed != float64(int64(typed)) {
				return false
			}
		case json.Number:
			integer, err := typed.Int64()
			if err != nil || integer < 0 || integer > 1e9 {
				return false
			}
		case int:
			if typed < 0 || typed > 1e9 {
				return false
			}
		case int64:
			if typed < 0 || typed > 1e9 {
				return false
			}
		case uint64:
			if typed > 1e9 {
				return false
			}
		default:
			return false
		}
	}
	return true
}

func boundary(event Event) string {
	if event.Outcome == "unknown" || event.Type == "unknown" {
		return "unknown"
	}
	return event.Component + ":" + event.Type + ":" + event.Outcome
}

func attributeString(event Event, key string) string {
	value, _ := event.Attributes[key].(string)
	return value
}

func appendUnique(values []string, value string) []string {
	if value == "" {
		return values
	}
	for _, existing := range values {
		if existing == value {
			return values
		}
	}
	return append(values, value)
}

func safeDiagnosticToken(value string) bool {
	return safeToken.MatchString(value) && !strings.ContainsAny(value, ".:/\\") && !strings.Contains(value, "..")
}
