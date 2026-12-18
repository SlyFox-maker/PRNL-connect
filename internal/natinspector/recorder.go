// Package natinspector contains the bounded, local-only diagnostic event
// format used by the NAT Inspector and its offline bundle analyzer.
package natinspector

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/libp2p/go-libp2p/core/peer"
)

const (
	SchemaVersion = 1
	MaxEvents     = 1024
	MaxEventBytes = 512 << 10
	MaxRecordAge  = 30 * time.Minute
)

var safeToken = regexp.MustCompile(`^[a-zA-Z0-9_.-]{1,64}$`)
var safePseudonym = regexp.MustCompile(`^(session|peer)-[a-f0-9]{16}$`)

var allowedAttributes = map[string]struct{}{
	"invite_role": {}, "actor": {}, "direction": {}, "dial_initiator": {}, "dial_mode": {}, "connectivity_phase": {}, "path": {}, "transport": {},
	"strategy": {}, "candidate_origin": {}, "proof_state": {}, "authorization": {}, "ice_status": {},
	"predictor_model": {}, "prediction_index": {},
	"candidate_index": {},
	"capability":      {}, "capability_supported": {}, "capability_enabled": {}, "capability_available": {},
	"ice_pair_local_type": {}, "ice_pair_remote_type": {}, "ice_pair_state": {}, "attempt_elapsed_ms": {}, "network_generation": {},
	"socket_generation": {}, "attempts": {}, "attempt_index": {}, "candidates": {}, "ice_checks": {},
	"ice_gathered_candidates": {}, "ice_host_candidates": {}, "ice_srflx_candidates": {},
	"ice_endpoint_matches": {}, "ice_endpoint_mismatches": {}, "ice_policy_rejections": {},
	"ice_parse_rejections": {}, "ice_transport_rejections": {}, "ice_component_rejections": {},
	"ice_type_rejections": {}, "ice_source_rejections": {}, "ice_address_rejections": {},
	"ice_snapshot_candidate_additions": {}, "ice_candidate_freshness_remaining_ms": {},
	"strategy_index": {}, "strategy_elapsed_ms": {}, "candidate_sequence": {}, "control_validated": {},
	"ice_nominated": {}, "ping_rtt_ms": {},
	"relay_addresses_advertised": {}, "relay_reservations_confirmed": {}, "relay_endpoints_policy_accepted": {},
}

// Event is a sanitized diagnostic fact. It deliberately has no wall-clock
// timestamp, address, raw peer ID, invite/session token, or free-form error.
type Event struct {
	SchemaVersion int            `json:"schema_version"`
	Sequence      uint64         `json:"sequence"`
	ElapsedMillis int64          `json:"elapsed_ms"`
	Session       string         `json:"session,omitempty"`
	Peer          string         `json:"peer,omitempty"`
	Component     string         `json:"component"`
	Type          string         `json:"type"`
	Attributes    map[string]any `json:"attributes,omitempty"`
	Confidence    string         `json:"confidence,omitempty"`
	Outcome       string         `json:"outcome,omitempty"`
	ReasonCode    string         `json:"reason_code,omitempty"`
}

// Observation is an in-memory input. IDs are pseudonymized before an Event is
// retained; callers must pass only static, bounded diagnostic values.
type Observation struct {
	SessionID                        string
	PeerID                           string
	Component                        string
	Type                             string
	InviteRole                       string
	Actor                            string
	Direction                        string
	DialInitiator                    string
	DialMode                         string
	ConnectivityPhase                string
	Path                             string
	Transport                        string
	Strategy                         string
	PredictorModel                   string
	CandidateOrigin                  string
	Outcome                          string
	ReasonCode                       string
	ProofState                       string
	Authorization                    string
	ICEStatus                        string
	ICEPairLocalType                 string
	ICEPairRemoteType                string
	ICEPairState                     string
	Confidence                       string
	NetworkGeneration                uint64
	SocketGeneration                 uint64
	Attempts                         int
	AttemptIndex                     int
	AttemptElapsedMS                 int64
	Candidates                       int
	ICEChecks                        int
	ControlValidated                 bool
	ControlKnown                     bool
	ICENominated                     bool
	ICEKnown                         bool
	PingRTTMillis                    int64
	StrategyIndex                    int
	StrategyElapsedMS                int64
	CandidateSequence                uint64
	CandidateIndex                   int
	CandidateIndexKnown              bool
	PredictionIndex                  int
	PredictionIndexKnown             bool
	ICEGatherMetricsKnown            bool
	ICEGatheredCandidates            int
	ICEHostCandidates                int
	ICEServerReflexiveCandidates     int
	ICEEndpointMatches               int
	ICEEndpointMismatches            int
	ICEPolicyRejections              int
	ICEParseRejections               int
	ICETransportRejections           int
	ICEComponentRejections           int
	ICETypeRejections                int
	ICESourceRejections              int
	ICEAddressRejections             int
	ICESnapshotCandidateAdditions    int
	ICECandidateFreshnessRemainingMS int64
	Capability                       string
	CapabilityStateKnown             bool
	CapabilitySupported              bool
	CapabilityEnabled                bool
	CapabilityAvailable              bool
	RelayCandidateMetricsKnown       bool
	RelayAddressesAdvertised         int
	RelayReservationsConfirmed       int
	RelayEndpointsPolicyAccepted     int
}

type RecorderStatus struct {
	Enabled       bool   `json:"enabled"`
	EventCount    int    `json:"event_count"`
	ByteCount     int    `json:"byte_count"`
	DroppedEvents uint64 `json:"dropped_events"`
	ElapsedMillis int64  `json:"elapsed_ms"`
}

// Recorder is a single, explicit, in-memory recording per Core. Its queue is
// a fixed slice, so recording creates no goroutine and cannot grow unbounded.
type Recorder struct {
	mu           sync.Mutex
	active       bool
	started      time.Time
	lastElapsed  int64
	nextSequence uint64
	key          [32]byte
	bytes        int
	dropped      uint64
	events       []Event
}

func NewRecorder() *Recorder { return &Recorder{} }

// Start explicitly begins a fresh recording and discards only the prior
// in-memory recording owned by this recorder.
func (r *Recorder) Start(now time.Time) error {
	if r == nil {
		return nil
	}
	if now.IsZero() {
		now = time.Now()
	}
	var key [32]byte
	if _, err := rand.Read(key[:]); err != nil {
		return err
	}
	r.mu.Lock()
	clear(r.events)
	r.active, r.started, r.key = true, now, key
	r.lastElapsed, r.nextSequence = 0, 0
	r.bytes, r.dropped = 0, 0
	r.events = nil
	r.mu.Unlock()
	return nil
}

func (r *Recorder) Stop() RecorderStatus {
	if r == nil {
		return RecorderStatus{}
	}
	r.mu.Lock()
	r.active = false
	status := r.statusLocked(time.Now())
	clear(r.key[:])
	r.mu.Unlock()
	return status
}

func (r *Recorder) Status(now time.Time) RecorderStatus {
	if r == nil {
		return RecorderStatus{}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.statusLocked(now)
}

func (r *Recorder) statusLocked(now time.Time) RecorderStatus {
	r.expireLocked(now)
	elapsed := int64(0)
	if !r.started.IsZero() && !now.Before(r.started) {
		elapsed = now.Sub(r.started).Milliseconds()
	}
	return RecorderStatus{Enabled: r.active, EventCount: len(r.events), ByteCount: r.bytes,
		DroppedEvents: r.dropped, ElapsedMillis: elapsed}
}

func (r *Recorder) expireLocked(now time.Time) {
	if !r.started.IsZero() && !now.Before(r.started.Add(MaxRecordAge)) {
		r.active = false
		clear(r.events)
		r.events = nil
		r.bytes = 0
		r.key = [32]byte{}
	}
}

func (r *Recorder) Record(input Observation, now time.Time) {
	if r == nil {
		return
	}
	if now.IsZero() {
		now = time.Now()
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.expireLocked(now)
	if !r.active {
		return
	}
	if now.Before(r.started) {
		r.dropped++
		return
	}
	elapsed := now.Sub(r.started).Milliseconds()
	if elapsed < r.lastElapsed {
		elapsed = r.lastElapsed
	}
	r.lastElapsed = elapsed
	r.nextSequence++
	event := Event{SchemaVersion: SchemaVersion, Sequence: r.nextSequence,
		ElapsedMillis: elapsed, Component: safeValue(input.Component, "core"),
		Type: safeValue(input.Type, "unknown"), Outcome: safeValue(input.Outcome, "unknown"),
		ReasonCode: safeValue(input.ReasonCode, "unknown"), Confidence: safeValue(input.Confidence, "unknown")}
	if input.SessionID != "" {
		event.Session = r.pseudonym("session", input.SessionID)
	}
	if input.PeerID != "" {
		event.Peer = r.pseudonym("peer", input.PeerID)
	}
	event.Attributes = make(map[string]any, 12)
	for key, value := range map[string]string{
		"invite_role": input.InviteRole, "actor": input.Actor, "direction": input.Direction,
		"dial_initiator": input.DialInitiator, "dial_mode": input.DialMode, "connectivity_phase": input.ConnectivityPhase, "path": input.Path, "transport": input.Transport,
		"strategy": input.Strategy, "predictor_model": input.PredictorModel, "candidate_origin": input.CandidateOrigin,
		"proof_state": input.ProofState, "authorization": input.Authorization,
		"ice_status": input.ICEStatus, "ice_pair_local_type": input.ICEPairLocalType,
		"ice_pair_remote_type": input.ICEPairRemoteType, "ice_pair_state": input.ICEPairState,
	} {
		if value != "" {
			event.Attributes[key] = safeValue(value, "unknown")
		}
	}
	if input.NetworkGeneration != 0 {
		event.Attributes["network_generation"] = input.NetworkGeneration
	}
	if input.SocketGeneration != 0 {
		event.Attributes["socket_generation"] = input.SocketGeneration
	}
	if input.Attempts >= 0 {
		event.Attributes["attempts"] = input.Attempts
	}
	if input.AttemptIndex > 0 {
		event.Attributes["attempt_index"] = input.AttemptIndex
	}
	if input.AttemptElapsedMS > 0 {
		event.Attributes["attempt_elapsed_ms"] = input.AttemptElapsedMS
	}
	if input.Candidates >= 0 {
		event.Attributes["candidates"] = input.Candidates
	}
	if input.ICEChecks >= 0 {
		event.Attributes["ice_checks"] = input.ICEChecks
	}
	if input.Strategy != "" && input.StrategyIndex >= 0 {
		event.Attributes["strategy_index"] = input.StrategyIndex
	}
	if input.Strategy != "" && input.StrategyElapsedMS >= 0 {
		event.Attributes["strategy_elapsed_ms"] = input.StrategyElapsedMS
	}
	if input.CandidateSequence != 0 {
		event.Attributes["candidate_sequence"] = input.CandidateSequence
	}
	if input.CandidateIndexKnown && input.CandidateIndex >= 0 {
		event.Attributes["candidate_index"] = input.CandidateIndex
	}
	if input.PredictionIndexKnown && input.PredictionIndex >= 0 {
		event.Attributes["prediction_index"] = input.PredictionIndex
	}
	if input.Capability != "" {
		event.Attributes["capability"] = safeValue(input.Capability, "unknown")
	}
	if input.CapabilityStateKnown {
		event.Attributes["capability_supported"] = input.CapabilitySupported
		event.Attributes["capability_enabled"] = input.CapabilityEnabled
		event.Attributes["capability_available"] = input.CapabilityAvailable
	}
	if input.RelayCandidateMetricsKnown {
		event.Attributes["relay_addresses_advertised"] = boundedCount(input.RelayAddressesAdvertised)
		event.Attributes["relay_reservations_confirmed"] = boundedCount(input.RelayReservationsConfirmed)
		event.Attributes["relay_endpoints_policy_accepted"] = boundedCount(input.RelayEndpointsPolicyAccepted)
	}
	if input.ControlKnown {
		event.Attributes["control_validated"] = input.ControlValidated
	}
	if input.ICEKnown {
		event.Attributes["ice_nominated"] = input.ICENominated
	}
	if input.PingRTTMillis > 0 {
		event.Attributes["ping_rtt_ms"] = input.PingRTTMillis
	}
	if input.ICEGatherMetricsKnown {
		event.Attributes["ice_gathered_candidates"] = boundedCount(input.ICEGatheredCandidates)
		event.Attributes["ice_host_candidates"] = boundedCount(input.ICEHostCandidates)
		event.Attributes["ice_srflx_candidates"] = boundedCount(input.ICEServerReflexiveCandidates)
		event.Attributes["ice_endpoint_matches"] = boundedCount(input.ICEEndpointMatches)
		event.Attributes["ice_endpoint_mismatches"] = boundedCount(input.ICEEndpointMismatches)
		event.Attributes["ice_policy_rejections"] = boundedCount(input.ICEPolicyRejections)
		event.Attributes["ice_parse_rejections"] = boundedCount(input.ICEParseRejections)
		event.Attributes["ice_transport_rejections"] = boundedCount(input.ICETransportRejections)
		event.Attributes["ice_component_rejections"] = boundedCount(input.ICEComponentRejections)
		event.Attributes["ice_type_rejections"] = boundedCount(input.ICETypeRejections)
		event.Attributes["ice_source_rejections"] = boundedCount(input.ICESourceRejections)
		event.Attributes["ice_address_rejections"] = boundedCount(input.ICEAddressRejections)
		event.Attributes["ice_snapshot_candidate_additions"] = boundedCount(input.ICESnapshotCandidateAdditions)
		if input.ICECandidateFreshnessRemainingMS > 0 {
			event.Attributes["ice_candidate_freshness_remaining_ms"] = input.ICECandidateFreshnessRemainingMS
		}
	}
	if len(event.Attributes) == 0 {
		event.Attributes = nil
	}
	encoded, err := json.Marshal(event)
	eventSize := len(encoded) + 1
	if err != nil || len(r.events) >= MaxEvents || r.bytes+eventSize > MaxEventBytes {
		r.dropped++
		return
	}
	r.events = append(r.events, event)
	r.bytes += eventSize
}

func boundedCount(value int) int {
	if value < 0 {
		return 0
	}
	if value > 16 {
		return 16
	}
	return value
}

func (r *Recorder) Events() []Event {
	if r == nil {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.statusLocked(time.Now())
	result := slices.Clone(r.events)
	for i := range result {
		if result[i].Attributes != nil {
			attributes := make(map[string]any, len(result[i].Attributes))
			for key, value := range result[i].Attributes {
				attributes[key] = value
			}
			result[i].Attributes = attributes
		}
	}
	return result
}

// Snapshot returns the retained records and their counters under one lock so
// an export cannot pair an older event list with newer drop accounting.
func (r *Recorder) Snapshot(now time.Time) ([]Event, RecorderStatus) {
	if r == nil {
		return nil, RecorderStatus{}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	status := r.statusLocked(now)
	result := slices.Clone(r.events)
	for i := range result {
		if result[i].Attributes == nil {
			continue
		}
		attributes := make(map[string]any, len(result[i].Attributes))
		for key, value := range result[i].Attributes {
			attributes[key] = value
		}
		result[i].Attributes = attributes
	}
	return result, status
}

func (r *Recorder) pseudonym(domain, value string) string {
	mac := hmac.New(sha256.New, r.key[:])
	_, _ = mac.Write([]byte(domain))
	_, _ = mac.Write([]byte{0})
	_, _ = mac.Write([]byte(value))
	return domain + "-" + hex.EncodeToString(mac.Sum(nil)[:8])
}

func safeValue(value, fallback string) string {
	if len(value) > 64 || !safeToken.MatchString(value) || strings.ContainsAny(value, ".:/\\") || strings.Contains(value, "..") {
		return fallback
	}
	if _, err := peer.Decode(value); err == nil {
		return fallback
	}
	return value
}
