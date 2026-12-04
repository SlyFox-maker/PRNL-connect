package networkclock

import (
	"sync"
	"testing"
	"time"
)

func TestMonitorKeepsAbsoluteTimeUnknownWithoutTrustedSource(t *testing.T) {
	manual := NewManualSource(time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC))
	monitor := NewMonitor(manual)
	manual.Advance(30 * time.Second)
	if _, changed := monitor.Sample(); changed {
		t.Fatal("ordinary elapsed time was reported as a clock jump")
	}
	got := monitor.Snapshot()
	if got.Status != "unknown" || got.Confidence != "unknown" || got.EstimatedOffset != nil || got.Uncertainty != nil || !got.LastSuccessfulSync.IsZero() {
		t.Fatalf("untrusted local clock was reported as synchronized: %+v", got)
	}
}

func TestMonitorDetectsRequestedClockOffsets(t *testing.T) {
	units := []time.Duration{5 * time.Minute, time.Hour, 6 * time.Hour, 24 * time.Hour, 30 * 24 * time.Hour, 365 * 24 * time.Hour}
	for _, unit := range units {
		for _, sign := range []time.Duration{-1, 1} {
			delta := sign * unit
			t.Run(delta.String(), func(t *testing.T) {
				manual := NewManualSource(time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC))
				monitor := NewMonitor(manual)
				manual.Advance(10 * time.Second)
				if _, changed := monitor.Sample(); changed {
					t.Fatal("normal progression triggered discontinuity")
				}
				manual.JumpWall(delta)
				jump, changed := monitor.Sample()
				if !changed || jump.Delta != delta {
					t.Fatalf("detected = (%+v, %t), want delta %s", jump, changed, delta)
				}
				got := monitor.Snapshot()
				if got.Status != "uncertain" || got.DetectedJumps != 1 || got.LastJumpDelta != delta {
					t.Fatalf("snapshot did not retain discontinuity: %+v", got)
				}
			})
		}
	}
}

func TestAnchorExpiryBoundsAndPreservesNowBase(t *testing.T) {
	now := time.Now()
	serializedExpiry := time.UnixMilli(now.Add(45 * time.Minute).UnixMilli()) // No monotonic component.
	deadline, ok := AnchorExpiry(now, serializedExpiry, 15*time.Minute)
	if !ok {
		t.Fatal("fresh expiry was rejected")
	}
	want := now.Add(15 * time.Minute)
	if deadline != want || deadline.Sub(now) != 15*time.Minute {
		t.Fatalf("deadline = %v with remaining %s, want local anchored %v", deadline, deadline.Sub(now), want)
	}
	if _, ok := AnchorExpiry(now, now.Add(-time.Second), time.Hour); ok {
		t.Fatal("expired timestamp was accepted")
	}
}

func TestMonitorConcurrentSamplingAndSnapshots(t *testing.T) {
	manual := NewManualSource(time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC))
	monitor := NewMonitor(manual)
	var workers sync.WaitGroup
	for range 4 {
		workers.Add(1)
		go func() {
			defer workers.Done()
			for range 250 {
				manual.Advance(time.Millisecond)
				monitor.Sample()
			}
		}()
	}
	for range 4 {
		workers.Add(1)
		go func() {
			defer workers.Done()
			for range 250 {
				_ = monitor.Snapshot()
			}
		}()
	}
	workers.Wait()
	if got := monitor.Snapshot(); got.DetectedJumps != 0 || got.Status != "unknown" {
		t.Fatalf("normal concurrent monotonic progress changed clock state: %+v", got)
	}
}
