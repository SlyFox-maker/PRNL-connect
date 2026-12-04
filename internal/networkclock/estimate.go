package networkclock

import (
	"encoding/hex"
	"errors"
	"math"
	"sort"
	"strings"
	"time"
)

const (
	PeerObservationTTL      = 10 * time.Minute
	MaxPeerObservations     = 32
	MaxPeerObservationRTT   = 4 * time.Second
	MaxPeerUncertainty      = 2 * time.Second
	MinimumConsensusSources = 3
	maxPeerOffset           = 365 * 24 * time.Hour
	outlierFloor            = 2 * time.Second
	maxPeerClockResidual    = 2 * time.Second
	timestampTolerance      = 2 * time.Millisecond
)

const (
	PeerStateUnknown     = "unknown"
	PeerStateCollecting  = "collecting"
	PeerStateConsensus   = "peer-consensus"
	PeerStateConflicting = "conflicting"
	PeerStateStale       = "stale"
	PeerStateAnchored    = "anchored" // Reserved; this implementation never assigns it.
)

var (
	ErrInvalidPeerObservation = errors.New("invalid peer time observation")
	ErrLocalClockJump         = errors.New("local wall clock changed during peer time measurement")
	ErrRemoteClockJump        = errors.New("responder wall clock changed during peer time measurement")
	ErrStaleNetworkGeneration = errors.New("peer time observation crossed a network generation")
	ErrDuplicateObservation   = errors.New("replayed peer time observation")
	ErrExcessiveUncertainty   = errors.New("peer time measurement uncertainty is excessive")
)

// Exchange contains the four wall timestamps and process-local monotonic
// measurements for one authenticated Control request/response. Monotonic
// values must never be put on the wire or persisted.
type Exchange struct {
	RequestID                      string
	RequesterPeerID                string
	ResponderPeerID                string
	WallSentAt                     time.Time
	ResponderReceivedAt            time.Time
	ResponderSentAt                time.Time
	LocalWallReceivedAt            time.Time
	LocalElapsedSent               time.Duration
	LocalElapsedReceived           time.Duration
	ResponderProcessing            time.Duration
	RequestNetworkGeneration       uint64
	LocalNetworkGenerationReceived uint64
	ResponderGenerationStart       uint64
	ResponderGenerationEnd         uint64
	LocalClockEpochSent            uint64
	LocalClockEpochReceived        uint64
}

// PeerMeasurement is ephemeral diagnostic evidence from one authenticated
// Peer ID. Authentication identifies the reporter, not the correctness of its
// clock or its independence from other reporters.
type PeerMeasurement struct {
	RequestID           string
	Offset              time.Duration
	RTT                 time.Duration
	Uncertainty         time.Duration
	ObservedAt          time.Time
	ReceivedElapsed     time.Duration
	LocalGeneration     uint64
	ResponderGeneration uint64
	ClockEpoch          uint64
}

type ObservationUpdate struct {
	Accepted      bool
	StateChanged  bool
	Discontinuity *Discontinuity
}

type aggregate struct {
	offset      time.Duration
	uncertainty time.Duration
	conflicts   int
}

// Estimate computes a diagnostic peer-relative offset. Positive offsets mean
// the responder appears ahead of the requester. It is not an estimate of
// verified UTC and must not be used for authorization or protocol expiry.
func Estimate(exchange Exchange, currentGeneration uint64) (PeerMeasurement, error) {
	invalid := func() (PeerMeasurement, error) { return PeerMeasurement{}, ErrInvalidPeerObservation }
	if exchange.RequesterPeerID == "" || exchange.ResponderPeerID == "" || exchange.RequesterPeerID == exchange.ResponderPeerID || !validRequestID(exchange.RequestID) {
		return invalid()
	}
	if !validTimestamp(exchange.WallSentAt) || !validTimestamp(exchange.ResponderReceivedAt) || !validTimestamp(exchange.ResponderSentAt) || !validTimestamp(exchange.LocalWallReceivedAt) {
		return invalid()
	}
	if exchange.RequestNetworkGeneration != currentGeneration || exchange.LocalNetworkGenerationReceived != currentGeneration || exchange.ResponderGenerationStart != exchange.ResponderGenerationEnd {
		return PeerMeasurement{}, ErrStaleNetworkGeneration
	}
	if exchange.LocalClockEpochSent != exchange.LocalClockEpochReceived {
		return PeerMeasurement{}, ErrLocalClockJump
	}
	localRTT := exchange.LocalElapsedReceived - exchange.LocalElapsedSent
	if localRTT <= 0 || localRTT > MaxPeerObservationRTT || exchange.ResponderProcessing < 0 || exchange.ResponderProcessing > localRTT {
		return invalid()
	}
	localWallElapsed := exchange.LocalWallReceivedAt.Sub(exchange.WallSentAt)
	if localWallElapsed < 0 || localWallElapsed > localRTT+maxPeerClockResidual {
		return PeerMeasurement{}, ErrLocalClockJump
	}
	localResidual := localWallElapsed - localRTT
	if absDuration(localResidual) > maxPeerClockResidual {
		return PeerMeasurement{}, ErrLocalClockJump
	}
	remoteWallProcessing := exchange.ResponderSentAt.Sub(exchange.ResponderReceivedAt)
	if remoteWallProcessing < 0 || remoteWallProcessing > MaxPeerObservationRTT+maxPeerClockResidual || absDuration(remoteWallProcessing-exchange.ResponderProcessing) > maxPeerClockResidual {
		return PeerMeasurement{}, ErrRemoteClockJump
	}
	pathRTT := localRTT - exchange.ResponderProcessing
	if pathRTT < 0 {
		return invalid()
	}
	uncertainty := pathRTT/2 + timestampTolerance
	if uncertainty > MaxPeerUncertainty {
		return PeerMeasurement{}, ErrExcessiveUncertainty
	}
	// NTP's four-timestamp estimate. The unmeasured asymmetry of the two
	// network legs can bias this result by as much as half the path RTT.
	firstLeg := exchange.ResponderReceivedAt.Sub(exchange.WallSentAt)
	secondLeg := exchange.ResponderSentAt.Sub(exchange.LocalWallReceivedAt)
	if absDuration(firstLeg) > maxPeerOffset+MaxPeerObservationRTT || absDuration(secondLeg) > maxPeerOffset+MaxPeerObservationRTT {
		return invalid()
	}
	offset := firstLeg/2 + secondLeg/2 + (firstLeg%2+secondLeg%2)/2
	if absDuration(offset) > maxPeerOffset {
		return invalid()
	}
	return PeerMeasurement{
		RequestID: exchange.RequestID, Offset: offset, RTT: localRTT,
		Uncertainty: uncertainty, ObservedAt: exchange.LocalWallReceivedAt,
		ReceivedElapsed:     exchange.LocalElapsedReceived,
		LocalGeneration:     currentGeneration,
		ResponderGeneration: exchange.ResponderGenerationEnd,
		ClockEpoch:          exchange.LocalClockEpochReceived,
	}, nil
}

func validRequestID(id string) bool {
	if len(id) != 32 || id != strings.ToLower(id) {
		return false
	}
	_, err := hex.DecodeString(id)
	return err == nil
}

func validTimestamp(value time.Time) bool {
	return !value.IsZero() && value.Year() >= 1970 && value.Year() <= 9999
}

func absDuration(value time.Duration) time.Duration {
	if value < 0 {
		if value == time.Duration(math.MinInt64) {
			return time.Duration(math.MaxInt64)
		}
		return -value
	}
	return value
}

// Observe validates and stores one latest sample per peer. Storage remains
// bounded even if many authenticated identities are encountered.
func (m *Monitor) Observe(exchange Exchange, currentGeneration uint64) (ObservationUpdate, error) {
	measurement, err := Estimate(exchange, currentGeneration)
	if err != nil {
		m.mu.Lock()
		m.rejected = saturatingIncrement(m.rejected)
		update := ObservationUpdate{}
		if errors.Is(err, ErrLocalClockJump) && exchange.LocalClockEpochSent == exchange.LocalClockEpochReceived && exchange.LocalClockEpochReceived == m.status.DetectedJumps {
			delta := exchange.LocalWallReceivedAt.Sub(exchange.WallSentAt) - (exchange.LocalElapsedReceived - exchange.LocalElapsedSent)
			if absDuration(delta) > DefaultJumpThreshold {
				m.lastWall = exchange.LocalWallReceivedAt
				m.lastMono = exchange.LocalElapsedReceived
				m.sampled = true
				discontinuity := m.markDiscontinuityLocked(exchange.LocalWallReceivedAt, delta)
				update.Discontinuity = &discontinuity
				update.StateChanged = true
			}
		}
		m.mu.Unlock()
		return update, err
	}
	before := m.SnapshotForGeneration(currentGeneration)
	m.mu.Lock()
	if measurement.ClockEpoch != m.status.DetectedJumps {
		m.rejected = saturatingIncrement(m.rejected)
		m.mu.Unlock()
		return ObservationUpdate{}, ErrLocalClockJump
	}
	if previous, ok := m.peerSamples[exchange.ResponderPeerID]; ok && previous.RequestID == measurement.RequestID {
		m.rejected = saturatingIncrement(m.rejected)
		m.mu.Unlock()
		return ObservationUpdate{}, ErrDuplicateObservation
	}
	if _, exists := m.peerSamples[exchange.ResponderPeerID]; !exists && len(m.peerSamples) >= MaxPeerObservations {
		m.evictOldestPeerLocked()
	}
	m.peerSamples[exchange.ResponderPeerID] = measurement
	m.accepted = saturatingIncrement(m.accepted)
	m.mu.Unlock()
	after := m.SnapshotForGeneration(currentGeneration)
	return ObservationUpdate{Accepted: true, StateChanged: peerStateChanged(before, after)}, nil
}

func (m *Monitor) RejectObservation() {
	m.mu.Lock()
	m.rejected = saturatingIncrement(m.rejected)
	m.mu.Unlock()
}

func (m *Monitor) evictOldestPeerLocked() {
	oldestPeer := ""
	oldestElapsed := time.Duration(math.MaxInt64)
	for id, sample := range m.peerSamples {
		if sample.ReceivedElapsed < oldestElapsed {
			oldestPeer, oldestElapsed = id, sample.ReceivedElapsed
		}
	}
	if oldestPeer != "" {
		delete(m.peerSamples, oldestPeer)
	}
}

func (m *Monitor) markDiscontinuityLocked(at time.Time, delta time.Duration) Discontinuity {
	m.status.Status = "uncertain"
	m.status.DetectedJumps = saturatingIncrement(m.status.DetectedJumps)
	m.status.LastJumpAt = at
	m.status.LastJumpDelta = delta
	return Discontinuity{At: at, Delta: delta}
}

func peerStateChanged(before, after Snapshot) bool {
	return before.PeerState != after.PeerState || before.PeerSources != after.PeerSources || before.ConflictingSources != after.ConflictingSources
}

func latestPeerObservation(samples []PeerMeasurement) time.Time {
	var latest time.Time
	for _, sample := range samples {
		if sample.ObservedAt.After(latest) {
			latest = sample.ObservedAt
		}
	}
	return latest
}

func aggregatePeerMeasurements(samples []PeerMeasurement) aggregate {
	if len(samples) == 0 {
		return aggregate{}
	}
	medianOffset := weightedMedian(samples, func(sample PeerMeasurement) time.Duration { return sample.Offset })
	medianUncertainty := weightedMedian(samples, func(sample PeerMeasurement) time.Duration { return sample.Uncertainty })
	threshold := max(outlierFloor, medianUncertainty*3)
	inliers := make([]PeerMeasurement, 0, len(samples))
	conflicts := 0
	for _, sample := range samples {
		if absDuration(sample.Offset-medianOffset) > threshold {
			conflicts++
			continue
		}
		inliers = append(inliers, sample)
	}
	if len(inliers) == 0 {
		return aggregate{offset: medianOffset, uncertainty: medianUncertainty, conflicts: conflicts}
	}
	return aggregate{
		offset:      weightedMedian(inliers, func(sample PeerMeasurement) time.Duration { return sample.Offset }),
		uncertainty: weightedMedian(inliers, func(sample PeerMeasurement) time.Duration { return sample.Uncertainty }),
		conflicts:   conflicts,
	}
}

func weightedMedian(samples []PeerMeasurement, value func(PeerMeasurement) time.Duration) time.Duration {
	ordered := append([]PeerMeasurement(nil), samples...)
	sort.Slice(ordered, func(i, j int) bool { return value(ordered[i]) < value(ordered[j]) })
	weights := make([]float64, len(ordered))
	total := 0.0
	for index, sample := range ordered {
		uncertaintyMillis := float64(sample.Uncertainty) / float64(time.Millisecond)
		weight := 1 / math.Max(1, uncertaintyMillis)
		weights[index] = weight
		total += weight
	}
	threshold := total / 2
	accumulated := 0.0
	for index, sample := range ordered {
		accumulated += weights[index]
		if accumulated >= threshold {
			return value(sample)
		}
	}
	return value(ordered[len(ordered)-1])
}

func saturatingIncrement(value uint64) uint64 {
	if value < math.MaxUint64 {
		return value + 1
	}
	return value
}
