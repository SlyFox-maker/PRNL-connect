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

// SystemSource uses Go's monotonic component for elapsed time.
type SystemSource struct {
	started time.Time
}

func NewSystemSource() *SystemSource { return &SystemSource{started: time.Now()} }

func (s *SystemSource) WallNow() time.Time { return time.Now() }

func (s *SystemSource) MonotonicElapsed() time.Duration { return time.Since(s.started) }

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

// Snapshot contains local clock diagnostics. Offset and uncertainty are nil
// until a separately authorized and sufficiently trustworthy estimator exists.
type Snapshot struct {
	Status             string         `json:"status"`
	LocalWall          time.Time      `json:"local_wall"`
	MonotonicElapsed   time.Duration  `json:"monotonic_elapsed"`
	EstimatedOffset    *time.Duration `json:"estimated_offset,omitempty"`
	Uncertainty        *time.Duration `json:"uncertainty,omitempty"`
	Confidence         string         `json:"confidence"`
	SourceProvenance   string         `json:"source_provenance"`
	LastSuccessfulSync time.Time      `json:"last_successful_sync,omitempty"`
	DetectedJumps      uint64         `json:"detected_jumps"`
	LastJumpAt         time.Time      `json:"last_jump_at,omitempty"`
	LastJumpDelta      time.Duration  `json:"last_jump_delta,omitempty"`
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
	mu        sync.RWMutex
	source    Source
	threshold time.Duration
	sampled   bool
	lastWall  time.Time
	lastMono  time.Duration
	status    Snapshot
}

func NewMonitor(source Source) *Monitor {
	if source == nil {
		source = NewSystemSource()
	}
	m := &Monitor{source: source, threshold: DefaultJumpThreshold}
	m.status = Snapshot{
		Status:           "unknown",
		Confidence:       "unknown",
		SourceProvenance: "local system wall clock · unverified",
	}
	m.Sample() // Establish the baseline without reporting a discontinuity.
	return m
}

// Sample detects a wall-clock discontinuity relative to monotonic elapsed
// time. Each sample advances the baseline, including after a detected jump.
func (m *Monitor) Sample() (Discontinuity, bool) {
	wall := m.source.WallNow()
	mono := m.source.MonotonicElapsed()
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
	m.status.Status = "uncertain"
	m.status.DetectedJumps++
	m.status.LastJumpAt = wall
	m.status.LastJumpDelta = delta
	return Discontinuity{At: wall, Delta: delta}, true
}

func (m *Monitor) Snapshot() Snapshot {
	m.mu.RLock()
	value := m.status
	m.mu.RUnlock()
	value.LocalWall = m.source.WallNow()
	value.MonotonicElapsed = m.source.MonotonicElapsed()
	return value
}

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
