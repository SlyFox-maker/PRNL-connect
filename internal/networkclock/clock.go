// Package networkclock provides an injectable view of local wall and
// monotonic time plus diagnostics about discontinuities between them.
// It does not establish trusted UTC time.
package networkclock

import (
	"sync"
	"time"
)

const DefaultJumpThreshold = 2 * time.Second

// Source separates the adjustable local wall clock from process-local elapsed
// time. MonotonicElapsed must never be serialized or compared across processes.
type Source interface {
	WallNow() time.Time
	MonotonicElapsed() time.Duration
}

// Point captures local wall time and process-local monotonic elapsed time.
// Epoch changes when this monitor detects a local wall-clock discontinuity.
type Point struct {
	Wall    time.Time
	Elapsed time.Duration
	Epoch   uint64
}

// SystemSource uses Go's monotonic component for elapsed time.
type SystemSource struct {
	started time.Time
}

func NewSystemSource() *SystemSource { return &SystemSource{started: time.Now()} }

func (s *SystemSource) WallNow() time.Time { return time.Now() }

func (s *SystemSource) MonotonicElapsed() time.Duration { return time.Since(s.started) }

func (s *SystemSource) Point() Point {
	now := time.Now()
	return Point{Wall: now, Elapsed: now.Sub(s.started)}
}

// ManualSource is a deterministic test clock. Advance moves wall and elapsed
// time together; JumpWall changes only the wall clock.
type ManualSource struct {
	mu      sync.RWMutex
	wall    time.Time
	elapsed time.Duration
}

func NewManualSource(wall time.Time) *ManualSource { return &ManualSource{wall: wall} }

func (s *ManualSource) WallNow() time.Time {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.wall
}

func (s *ManualSource) MonotonicElapsed() time.Duration {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.elapsed
}

func (s *ManualSource) Point() Point {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return Point{Wall: s.wall, Elapsed: s.elapsed}
}

func (s *ManualSource) Advance(d time.Duration) {
	s.mu.Lock()
	s.wall = s.wall.Add(d)
	s.elapsed += d
	s.mu.Unlock()
}

func (s *ManualSource) JumpWall(d time.Duration) {
	s.mu.Lock()
	s.wall = s.wall.Add(d)
	s.mu.Unlock()
}

// Snapshot contains local clock diagnostics and explicitly untrusted
// peer-relative estimates. Peer agreement never establishes absolute UTC.
type Snapshot struct {
	Status               string         `json:"status"`
	PeerState            string         `json:"peer_state"`
	LocalWall            time.Time      `json:"local_wall"`
	MonotonicElapsed     time.Duration  `json:"monotonic_elapsed"`
	EstimatedOffset      *time.Duration `json:"estimated_offset,omitempty"`
	Uncertainty          *time.Duration `json:"uncertainty,omitempty"`
	Confidence           string         `json:"confidence"`
	SourceProvenance     string         `json:"source_provenance"`
	LastSuccessfulSync   time.Time      `json:"last_successful_sync,omitempty"`
	LastPeerObservation  time.Time      `json:"last_peer_observation,omitempty"`
	PeerSources          int            `json:"peer_sources"`
	AcceptedObservations uint64         `json:"accepted_observations"`
	RejectedObservations uint64         `json:"rejected_observations"`
	ConflictingSources   int            `json:"conflicting_sources"`
	UTCAnchored          bool           `json:"utc_anchored"`
	DetectedJumps        uint64         `json:"detected_jumps"`
	LastJumpAt           time.Time      `json:"last_jump_at,omitempty"`
	LastJumpDelta        time.Duration  `json:"last_jump_delta,omitempty"`
}

// Discontinuity reports a difference between wall-clock movement and
// monotonic elapsed time. It cannot distinguish manual clock changes from
// suspend/resume behavior on platforms where the monotonic clock pauses.
type Discontinuity struct {
	At    time.Time
	Delta time.Duration
}

// Monitor samples the injected source. It deliberately leaves absolute time
// confidence unknown: agreement between two local clocks is not UTC evidence.
type Monitor struct {
	mu          sync.RWMutex
	source      Source
	threshold   time.Duration
	sampled     bool
	lastWall    time.Time
	lastMono    time.Duration
	status      Snapshot
	peerSamples map[string]PeerMeasurement
	accepted    uint64
	rejected    uint64
}

func NewMonitor(source Source) *Monitor {
	if source == nil {
		source = NewSystemSource()
	}
	m := &Monitor{source: source, threshold: DefaultJumpThreshold, peerSamples: make(map[string]PeerMeasurement)}
	m.status = Snapshot{
		Status:           "unknown",
		PeerState:        PeerStateUnknown,
		Confidence:       "unknown",
		SourceProvenance: "local system wall clock · unverified",
	}
	m.Sample() // Establish the baseline without reporting a discontinuity.
	return m
}

// Sample detects a wall-clock discontinuity relative to monotonic elapsed
// time. Each sample advances the baseline, including after a detected jump.
func (m *Monitor) Sample() (Discontinuity, bool) {
	point := m.readPoint()
	wall, mono := point.Wall, point.Elapsed
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.sampled {
		m.lastWall, m.lastMono, m.sampled = wall, mono, true
		return Discontinuity{}, false
	}
	wallElapsed := wall.Sub(m.lastWall)
	monoElapsed := mono - m.lastMono
	delta := wallElapsed - monoElapsed
	m.lastWall, m.lastMono = wall, mono
	if delta <= m.threshold && delta >= -m.threshold {
		return Discontinuity{}, false
	}
	return m.markDiscontinuityLocked(wall, delta), true
}

func (m *Monitor) Snapshot() Snapshot {
	return m.SnapshotForGeneration(0)
}

// Point returns a synchronized local wall/monotonic sample for a bounded
// measurement. The monotonic value is process-local and must not be serialized.
func (m *Monitor) Point() Point {
	point := m.readPoint()
	m.mu.RLock()
	epoch := m.status.DetectedJumps
	m.mu.RUnlock()
	point.Epoch = epoch
	return point
}

func (m *Monitor) readPoint() Point {
	if source, ok := m.source.(interface{ Point() Point }); ok {
		return source.Point()
	}
	return Point{Wall: m.source.WallNow(), Elapsed: m.source.MonotonicElapsed()}
}

// SnapshotForGeneration returns clock diagnostics using only peer samples
// collected in the current local network generation.
func (m *Monitor) SnapshotForGeneration(generation uint64) Snapshot {
	point := m.Point()
	m.mu.RLock()
	value := m.status
	value.LocalWall = point.Wall
	value.MonotonicElapsed = point.Elapsed
	value.AcceptedObservations = m.accepted
	value.RejectedObservations = m.rejected
	value.UTCAnchored = false
	fresh := make([]PeerMeasurement, 0, len(m.peerSamples))
	hasSamples := len(m.peerSamples) > 0
	for _, sample := range m.peerSamples {
		age := point.Elapsed - sample.ReceivedElapsed
		if sample.LocalGeneration == generation && sample.ClockEpoch == point.Epoch && age >= 0 && age <= PeerObservationTTL {
			fresh = append(fresh, sample)
		}
	}
	m.mu.RUnlock()
	value.PeerSources = len(fresh)
	value.EstimatedOffset = nil
	value.Uncertainty = nil
	value.ConflictingSources = 0
	value.LastPeerObservation = time.Time{}
	value.Confidence = "unknown"
	if len(fresh) == 0 {
		if hasSamples || value.AcceptedObservations > 0 {
			value.PeerState = PeerStateStale
		} else {
			value.PeerState = PeerStateUnknown
		}
		return value
	}
	value.LastPeerObservation = latestPeerObservation(fresh)
	aggregate := aggregatePeerMeasurements(fresh)
	value.EstimatedOffset = durationPointer(aggregate.offset)
	value.Uncertainty = durationPointer(aggregate.uncertainty)
	value.ConflictingSources = aggregate.conflicts
	if aggregate.conflicts > 0 {
		value.PeerState = PeerStateConflicting
		value.Confidence = "conflicting authenticated peer observations · untrusted as UTC"
	} else if len(fresh) >= MinimumConsensusSources {
		value.PeerState = PeerStateConsensus
		value.Confidence = "peer agreement only · untrusted as UTC"
	} else {
		value.PeerState = PeerStateCollecting
		value.Confidence = "provisional peer-relative estimate · untrusted as UTC"
	}
	value.SourceProvenance = "authenticated PRNL peers · not an absolute UTC source"
	return value
}

func durationPointer(value time.Duration) *time.Duration { return &value }

// AnchorExpiry validates an absolute expiry at receipt time and returns a
// process-local deadline derived from now. When now came from time.Now, its
// monotonic component is preserved by Add, so later wall-clock jumps do not
// shorten or extend the in-memory TTL. The original signed/serialized expiry
// must still be retained separately where the protocol requires it.
func AnchorExpiry(now, expiry time.Time, maximum time.Duration) (time.Time, bool) {
	if now.IsZero() || expiry.IsZero() {
		return time.Time{}, false
	}
	remaining := expiry.Sub(now)
	if remaining <= 0 {
		return time.Time{}, false
	}
	if maximum > 0 && remaining > maximum {
		remaining = maximum
	}
	return now.Add(remaining), true
}

// AnchorPast converts a validated persisted wall-clock timestamp to an
// in-process monotonic timestamp while preserving its age at load time.
func AnchorPast(now, timestamp time.Time) (time.Time, bool) {
	if now.IsZero() || timestamp.IsZero() {
		return time.Time{}, false
	}
	age := now.Sub(timestamp)
	if age < 0 {
		return time.Time{}, false
	}
	return now.Add(-age), true
}
