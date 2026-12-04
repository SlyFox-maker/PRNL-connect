package node

import (
	"testing"
	"time"

	"github.com/pornaul/pornaul/internal/networkclock"
)

func TestClockDiscontinuityBecomesLocalDiagnosticEvent(t *testing.T) {
	source := networkclock.NewManualSource(time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC))
	n := &Node{clock: networkclock.NewMonitor(source), events: make(chan Event, 2)}
	source.JumpWall(-6 * time.Hour)
	n.sampleClock()
	select {
	case event := <-n.Events():
		if event.Kind != "clock-discontinuity-detected" || event.ConnectionDetail == "" {
			t.Fatalf("unexpected diagnostic event: %+v", event)
		}
	case <-time.After(time.Second):
		t.Fatal("clock discontinuity event was not emitted")
	}
	if got := n.clock.Snapshot(); got.Status != "uncertain" || got.DetectedJumps != 1 || got.EstimatedOffset != nil {
		t.Fatalf("unexpected clock snapshot after jump: %+v", got)
	}
}
