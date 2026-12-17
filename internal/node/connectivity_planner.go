package node

type connectivityStrategy string

const (
	strategyInteractiveICE             connectivityStrategy = "interactive-ice"
	strategyInteractiveDirect          connectivityStrategy = "interactive-direct"
	strategyInteractivePredictedDirect connectivityStrategy = "interactive-predicted-direct"
	strategyInteractiveWebRTC          connectivityStrategy = "interactive-webrtc-direct"
	strategyInteractiveCoordination    connectivityStrategy = "interactive-coordination"
	strategyInteractiveDirectRetry     connectivityStrategy = "interactive-direct-retry"
	strategyInteractiveRelay           connectivityStrategy = "interactive-relay"
	strategyRecoveryDirect             connectivityStrategy = "recovery-direct"
	strategyRecoveryRefresh            connectivityStrategy = "recovery-refresh"
	strategyRecoveryDirectRetry        connectivityStrategy = "recovery-direct-retry"
	strategyRecoveryCoordination       connectivityStrategy = "recovery-coordination"
)

type interactivePlanFacts struct {
	ICEReady                  bool
	DirectCandidates          bool
	PredictedDirectCandidates int
	DirectBeforeICE           bool
	WebRTCCandidates          bool
	Coordinator               bool
	RelayCandidates           bool
	PreviousDirectPath        bool
}

// planInteractiveGenesis returns the per-session fallthrough order. The
// existing Invite worker executes each stage under one shared budget, proof,
// cancellation, coordinator grants, and Relay fallback.
func planInteractiveGenesis(facts interactivePlanFacts) []connectivityStrategy {
	plan := make([]connectivityStrategy, 0, 7)
	if facts.DirectBeforeICE && facts.DirectCandidates {
		plan = append(plan, strategyInteractiveDirect)
		if facts.ICEReady {
			plan = append(plan, strategyInteractiveICE)
		}
	} else if facts.PreviousDirectPath && facts.DirectCandidates {
		plan = append(plan, strategyInteractiveDirect)
		if facts.ICEReady {
			plan = append(plan, strategyInteractiveICE)
		}
	} else {
		if facts.ICEReady {
			plan = append(plan, strategyInteractiveICE)
		}
		if facts.DirectCandidates {
			plan = append(plan, strategyInteractiveDirect)
		}
	}
	if facts.PredictedDirectCandidates > 0 {
		plan = append(plan, strategyInteractivePredictedDirect)
	}
	if facts.WebRTCCandidates {
		plan = append(plan, strategyInteractiveWebRTC)
	}
	if facts.Coordinator {
		plan = append(plan, strategyInteractiveCoordination)
	}
	if facts.DirectCandidates || facts.Coordinator {
		plan = append(plan, strategyInteractiveDirectRetry)
	}
	if facts.RelayCandidates {
		plan = append(plan, strategyInteractiveRelay)
	}
	return plan
}

type recoveryPlanFacts struct {
	HasCurrentCandidate bool
	CoordinatorReady    bool
}

// planRecovery uses cached approved candidates first and makes the refresh and
// post-refresh direct retry explicit. The native libp2p dialer still selects
// among supported transports; this plan owns only the higher-level Genesis
// fallthrough under the existing single Recovery worker and per-peer backoff.
func planRecovery(facts recoveryPlanFacts) []connectivityStrategy {
	plan := make([]connectivityStrategy, 0, 4)
	if !facts.HasCurrentCandidate {
		plan = append(plan, strategyRecoveryRefresh)
	}
	if facts.HasCurrentCandidate {
		plan = append(plan, strategyRecoveryDirect, strategyRecoveryRefresh, strategyRecoveryDirectRetry)
	} else {
		plan = append(plan, strategyRecoveryDirect)
	}
	if facts.CoordinatorReady {
		plan = append(plan, strategyRecoveryCoordination)
	}
	return plan
}

func firstRecoveryAction(plan []connectivityStrategy) connectivityStrategy {
	if len(plan) == 0 {
		return ""
	}
	return plan[0]
}

func connectivityPlanHas(plan []connectivityStrategy, wanted connectivityStrategy) bool {
	for _, strategy := range plan {
		if strategy == wanted {
			return true
		}
	}
	return false
}

func interactiveICEPlanDiagnostic(plan []connectivityStrategy, ready bool, skipReason string) (decision, reason string) {
	if connectivityPlanHas(plan, strategyInteractiveICE) {
		return "scheduled", ""
	}
	if ready {
		return "skipped", "planner-not-selected"
	}
	if skipReason == "" {
		skipReason = "insufficient-evidence"
	}
	return "skipped", skipReason
}
