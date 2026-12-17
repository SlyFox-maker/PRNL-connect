package node

import (
	"testing"

	"github.com/pornaul/pornaul/internal/invite"
)

func TestInteractivePlannerUsesRecentDirectEvidenceBeforeICE(t *testing.T) {
	plan := planInteractiveGenesis(interactivePlanFacts{
		ICEReady: true, DirectCandidates: true, PredictedDirectCandidates: 2, WebRTCCandidates: true, Coordinator: true,
		RelayCandidates: true, PreviousDirectPath: true,
	})
	want := []connectivityStrategy{strategyInteractiveDirect, strategyInteractiveICE, strategyInteractivePredictedDirect, strategyInteractiveWebRTC, strategyInteractiveCoordination,
		strategyInteractiveDirectRetry, strategyInteractiveRelay}
	if len(plan) != len(want) {
		t.Fatalf("plan=%v, want %v", plan, want)
	}
	for i := range want {
		if plan[i] != want[i] {
			t.Fatalf("plan=%v, want %v", plan, want)
		}
	}
}

func TestInteractivePlannerRunsSignedPredictionsAfterOrdinaryPaths(t *testing.T) {
	plan := planInteractiveGenesis(interactivePlanFacts{DirectCandidates: true, PredictedDirectCandidates: 2,
		ICEReady: true, RelayCandidates: true})
	want := []connectivityStrategy{strategyInteractiveICE, strategyInteractiveDirect, strategyInteractivePredictedDirect,
		strategyInteractiveDirectRetry, strategyInteractiveRelay}
	if len(plan) != len(want) {
		t.Fatalf("prediction plan=%v, want %v", plan, want)
	}
	for i := range want {
		if plan[i] != want[i] {
			t.Fatalf("prediction plan=%v, want %v", plan, want)
		}
	}
	withoutCandidates := planInteractiveGenesis(interactivePlanFacts{DirectCandidates: true})
	if connectivityPlanHas(withoutCandidates, strategyInteractivePredictedDirect) {
		t.Fatalf("planner scheduled signed prediction strategy without a fresh candidate: %v", withoutCandidates)
	}
	predictionOnly := planInteractiveGenesis(interactivePlanFacts{PredictedDirectCandidates: 1})
	if len(predictionOnly) != 1 || predictionOnly[0] != strategyInteractivePredictedDirect {
		t.Fatalf("prediction-only session plan=%v, want one bounded predicted-direct stage", predictionOnly)
	}
	coordinated := planInteractiveGenesis(interactivePlanFacts{PredictedDirectCandidates: 1, Coordinator: true})
	wantCoordinated := []connectivityStrategy{strategyInteractivePredictedDirect, strategyInteractiveCoordination, strategyInteractiveDirectRetry}
	if len(coordinated) != len(wantCoordinated) {
		t.Fatalf("coordinated prediction plan=%v, want %v", coordinated, wantCoordinated)
	}
	for i := range wantCoordinated {
		if coordinated[i] != wantCoordinated[i] {
			t.Fatalf("coordinated prediction plan=%v, want %v", coordinated, wantCoordinated)
		}
	}
}

func TestInteractivePlannerPreservesShortLivedV7DirectCandidatesBeforeICE(t *testing.T) {
	plan := planInteractiveGenesis(interactivePlanFacts{ICEReady: true, DirectCandidates: true,
		DirectBeforeICE: true, RelayCandidates: true})
	want := []connectivityStrategy{strategyInteractiveDirect, strategyInteractiveICE, strategyInteractiveDirectRetry, strategyInteractiveRelay}
	if len(plan) != len(want) {
		t.Fatalf("short-lived v7 candidate plan=%v, want %v", plan, want)
	}
	for i := range want {
		if plan[i] != want[i] {
			t.Fatalf("short-lived v7 candidate plan=%v, want %v", plan, want)
		}
	}
}

func TestInteractivePlannerIncludesOnlyAvailableWebRTCStage(t *testing.T) {
	without := planInteractiveGenesis(interactivePlanFacts{DirectCandidates: true})
	if connectivityPlanHas(without, strategyInteractiveWebRTC) {
		t.Fatal("planner selected WebRTC Direct without a session-bound candidate")
	}
	with := planInteractiveGenesis(interactivePlanFacts{WebRTCCandidates: true, RelayCandidates: true})
	want := []connectivityStrategy{strategyInteractiveWebRTC, strategyInteractiveRelay}
	if len(with) != len(want) || with[0] != want[0] || with[1] != want[1] {
		t.Fatalf("WebRTC-only candidate plan=%v, want %v", with, want)
	}
}

func TestInteractivePlannerSkipsUnavailableStrategies(t *testing.T) {
	plan := planInteractiveGenesis(interactivePlanFacts{DirectCandidates: true})
	want := []connectivityStrategy{strategyInteractiveDirect, strategyInteractiveDirectRetry}
	if len(plan) != len(want) || plan[0] != want[0] || plan[1] != want[1] {
		t.Fatalf("plan=%v, want %v", plan, want)
	}
	if got := planInteractiveGenesis(interactivePlanFacts{}); len(got) != 0 {
		t.Fatalf("unavailable strategies were scheduled: %v", got)
	}
}

func TestInteractiveICEPlanDiagnosticSeparatesSchedulingFromPrerequisiteSkips(t *testing.T) {
	for _, tc := range []struct {
		name   string
		plan   []connectivityStrategy
		ready  bool
		reason string
		wantD  string
		wantR  string
	}{
		{name: "scheduled", plan: []connectivityStrategy{strategyInteractiveICE}, ready: true, wantD: "scheduled"},
		{name: "prerequisite skip", plan: []connectivityStrategy{strategyInteractiveDirect}, reason: "remote-ice-unavailable", wantD: "skipped", wantR: "remote-ice-unavailable"},
		{name: "planner skip", plan: []connectivityStrategy{strategyInteractiveDirect}, ready: true, wantD: "skipped", wantR: "planner-not-selected"},
		{name: "missing reason remains explicit", plan: nil, wantD: "skipped", wantR: "insufficient-evidence"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			gotDecision, gotReason := interactiveICEPlanDiagnostic(tc.plan, tc.ready, tc.reason)
			if gotDecision != tc.wantD || gotReason != tc.wantR {
				t.Fatalf("diagnostic=(%q,%q), want (%q,%q)", gotDecision, gotReason, tc.wantD, tc.wantR)
			}
		})
	}
}

func TestInteractiveGenesisPlanPublishesExactICESkipReason(t *testing.T) {
	_, target := newInteractiveNodeKey(t)
	const sessionID = "00112233445566778899aabbccddeeff"
	entry := &interactiveSessionEntry{
		view: invite.InteractiveSession{ID: sessionID, Direction: "initiator"},
		v4: &interactiveV4Session{
			invite: &invite.InteractiveInviteV4{Initiator: "other-peer"},
			accept: &invite.InteractiveAcceptV4{Responder: target.String()},
		},
		v5: &interactiveV5Session{iceGatherSkipReason: "no-ice-candidate-matches-signed-endpoint"},
	}
	n := &Node{interactiveSessions: map[string]*interactiveSessionEntry{sessionID: entry}}
	n.interactiveGenesisPlan(sessionID, target, false)
	view := n.interactiveSession(sessionID)
	if view.ICEPlanDecision != "skipped" || view.ICEPlanSkipReason != "no-ice-candidate-matches-signed-endpoint" {
		t.Fatalf("planner did not preserve its ICE skip decision: %+v", view)
	}
}

func TestRecoveryPlannerRefreshesOnlyWhenNeeded(t *testing.T) {
	without := planRecovery(recoveryPlanFacts{CoordinatorReady: true})
	wantWithout := []connectivityStrategy{strategyRecoveryRefresh, strategyRecoveryDirect, strategyRecoveryCoordination}
	if len(without) != len(wantWithout) {
		t.Fatalf("no-candidate recovery plan=%v, want %v", without, wantWithout)
	}
	for i := range wantWithout {
		if without[i] != wantWithout[i] {
			t.Fatalf("no-candidate recovery plan=%v, want %v", without, wantWithout)
		}
	}
	with := planRecovery(recoveryPlanFacts{HasCurrentCandidate: true, CoordinatorReady: true})
	wantWith := []connectivityStrategy{strategyRecoveryDirect, strategyRecoveryRefresh, strategyRecoveryDirectRetry, strategyRecoveryCoordination}
	if len(with) != len(wantWith) {
		t.Fatalf("candidate recovery plan=%v, want %v", with, wantWith)
	}
	for i := range wantWith {
		if with[i] != wantWith[i] {
			t.Fatalf("candidate recovery plan=%v, want %v", with, wantWith)
		}
	}
}
