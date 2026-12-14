package node

import "testing"

func TestInteractivePlannerUsesRecentDirectEvidenceBeforeICE(t *testing.T) {
	plan := planInteractiveGenesis(interactivePlanFacts{
		ICEReady: true, DirectCandidates: true, WebRTCCandidates: true, Coordinator: true,
		RelayCandidates: true, PreviousDirectPath: true,
	})
	want := []connectivityStrategy{strategyInteractiveDirect, strategyInteractiveICE, strategyInteractiveWebRTC, strategyInteractiveCoordination,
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
