package node

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/pornaul/pornaul/internal/invite"
)

func TestRecentEventsAreBoundedAndRedactInvitePayloads(t *testing.T) {
	n := &Node{}
	for i := 0; i < 205; i++ {
		n.emit(Event{Kind: "test-event", ConnectionDetail: fmt.Sprint(i)})
	}
	n.emit(Event{Kind: "interactive-invalid", Err: errors.New("bad token prnlconnect://session/v2/invite/private-payload")})
	events := n.RecentEvents(500)
	if len(events) != 200 {
		t.Fatalf("event history length = %d, want 200", len(events))
	}
	last := events[len(events)-1]
	if strings.Contains(last.Error, "private-payload") || strings.Contains(last.Error, "prnlconnect://") {
		t.Fatalf("diagnostic history leaked invite material: %q", last.Error)
	}
	if last.At.IsZero() {
		t.Fatal("event timestamp was not recorded")
	}
}

func TestInteractiveSessionSnapshotCarriesVersionAndDeadline(t *testing.T) {
	now := time.Now()
	n := &Node{interactiveSessions: map[string]*interactiveSessionEntry{
		"session": {view: invite.InteractiveSession{ID: "session", ProtocolVersion: 2, InteractionDeadline: now.Add(20 * time.Minute), ExpiresAt: now.Add(90 * time.Minute)}},
	}}
	view := n.interactiveSession("session")
	if view.ProtocolVersion != 2 || view.InteractionDeadline.IsZero() || view.ExpiresAt.Sub(now) < 89*time.Minute {
		t.Fatalf("incomplete v2 session view: %+v", view)
	}
}
