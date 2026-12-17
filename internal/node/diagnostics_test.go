package node

import (
	"encoding/json"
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

func TestInteractiveSessionICEObservabilityIsSanitized(t *testing.T) {
	const secretEndpoint = "198.51.100.77:45678"
	view := invite.InteractiveSession{
		ID: "session", ICEPairState: "succeeded", ICEPairStatsAvailable: true,
		ICEPairRequestsSent: 2, ICEPairRequestsReceived: 1,
		ICEPairResponsesSent: 1, ICEPairResponsesReceived: 2,
		ICEElapsedMillis: 42, ICESelectedCandidateOrigin: "predicted",
		ICESelectedPredictionModel: "n_plus_1", ConnectivityStrategyTrace: "interactive-ice|connected|42",
		ICEPlanDecision: "skipped", ICEPlanSkipReason: "remote-ice-unavailable",
	}
	data, err := json.Marshal(view)
	if err != nil {
		t.Fatal(err)
	}
	serialized := string(data)
	for _, want := range []string{`"ice_pair_state":"succeeded"`, `"ice_pair_stats_available":true`, `"ice_pair_requests_sent":2`, `"ice_elapsed_ms":42`, `"ice_selected_prediction_model":"n_plus_1"`, `"connectivity_strategy_trace":"interactive-ice|connected|42"`, `"ice_plan_decision":"skipped"`, `"ice_plan_skip_reason":"remote-ice-unavailable"`} {
		if !strings.Contains(serialized, want) {
			t.Fatalf("ICE diagnostic field %q missing from %s", want, serialized)
		}
	}
	if strings.Contains(serialized, secretEndpoint) || strings.Contains(serialized, "local_candidate") || strings.Contains(serialized, "remote_candidate") {
		t.Fatalf("interactive session diagnostic serialized endpoint identity: %s", serialized)
	}
}

func TestInteractiveStrategyDiagnosticSnapshotIsImmutable(t *testing.T) {
	n := &Node{interactiveSessions: map[string]*interactiveSessionEntry{
		"session": {view: invite.InteractiveSession{ID: "session"}},
	}}
	index, started := n.beginInteractiveStrategyObservation("session", strategyInteractiveICE)
	if index != 0 {
		t.Fatalf("unexpected strategy observation index: %d", index)
	}
	snapshot := n.interactiveSession("session")
	n.finishInteractiveStrategyObservation("session", index, started, nil, false, false)
	current := n.interactiveSession("session")
	if snapshot.ConnectivityStrategyTrace != "interactive-ice|running|0" {
		t.Fatalf("previous session snapshot changed after later diagnostic update: %q", snapshot.ConnectivityStrategyTrace)
	}
	if !strings.HasPrefix(current.ConnectivityStrategyTrace, "interactive-ice|completed|") {
		t.Fatalf("current session snapshot omitted completed diagnostic update: %q", current.ConnectivityStrategyTrace)
	}
}
