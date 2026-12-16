package natprediction

import (
	mathrand "math/rand"
	"net/netip"
	"testing"
	"time"
)

func TestProductionPortfolioSelectsNPlusOneBeforeEVM(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	values := observations(now, []uint16{43000, 43001, 43002, 43003})
	got, ok := ProductionPortfolio().Select(values, now)
	if !ok || got.Model != "n_plus_1" || got.Endpoint.Port() != 43004 || got.SampleCount != MinNPlusOne {
		t.Fatalf("strict unit-step model was not selected: %+v, ok=%v", got, ok)
	}
}

func TestProductionPortfolioSelectsEVMFromObservedMixedGaps(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	values := observations(now, []uint16{43000, 43001, 43003, 43004, 43007, 43008})
	got, ok := ProductionPortfolio().Select(values, now)
	if !ok || got.Model != "evm" || got.Endpoint.Port() != 43010 || got.SampleCount != MinEVM {
		t.Fatalf("applicable EVM was not selected: %+v, ok=%v", got, ok)
	}
	if got.RatePerSecond != 0.6 || len(got.BasisSHA256) != 64 {
		t.Fatalf("EVM evidence summary is incomplete: %+v", got)
	}
}

func TestEVMIsSkippedWhenEvidenceCannotIdentifyItsModel(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	tests := map[string][]MappingObservation{
		"too few observations":        observations(now, []uint16{43000, 43001, 43003, 43004, 43007}),
		"constant variable increment": observations(now, []uint16{43000, 43002, 43004, 43006, 43008, 43010}),
		"stale": func() []MappingObservation {
			values := observations(now, []uint16{43000, 43001, 43003, 43004, 43007, 43008})
			values[0].At = now.Add(-MaxObservationAge - time.Second)
			return values
		}(),
		"duplicate destination": func() []MappingObservation {
			values := observations(now, []uint16{43000, 43001, 43003, 43004, 43007, 43008})
			values[5].Destination = values[4].Destination
			return values
		}(),
		"different mapped IP": func() []MappingObservation {
			values := observations(now, []uint16{43000, 43001, 43003, 43004, 43007, 43008})
			values[5].Mapped = netip.AddrPortFrom(netip.MustParseAddr("9.9.9.10"), 43008)
			return values
		}(),
		"future observation": func() []MappingObservation {
			values := observations(now, []uint16{43000, 43001, 43003, 43004, 43007, 43008})
			values[5].At = now.Add(time.Second)
			return values
		}(),
	}
	for name, values := range tests {
		t.Run(name, func(t *testing.T) {
			if got, ok := NewPortfolio(EVM{}).Select(values, now); ok {
				t.Fatalf("unsupported or ambiguous evidence produced a hint: %+v", got)
			}
		})
	}
}

func TestPortfolioCanAddStrategyAndSelectByConfidence(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	custom := testStrategy{}
	portfolio := NewPortfolio(custom, NPlusOne{})
	got, ok := portfolio.Select(observations(now, []uint16{43000, 43001, 43002, 43003}), now)
	if !ok || got.Model != custom.Name() {
		t.Fatalf("registered higher-confidence strategy was not selected: %+v, ok=%v", got, ok)
	}
}

type testStrategy struct{}

func (testStrategy) Name() string { return "test" }

func (testStrategy) Evaluate(values []MappingObservation, now time.Time) (Hypothesis, bool) {
	if len(values) == 0 {
		return Hypothesis{}, false
	}
	return Hypothesis{Model: "test", Endpoint: values[len(values)-1].Mapped, Confidence: 0.99}, true
}

func TestVariableIncrementRequiresRepeatedBoundedCycle(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	values := observations(now, []uint16{43000, 43001, 43004, 43006, 43007, 43010, 43012}) // 1,3,2 repeated twice.
	got, ok := (VariableIncrement{}).Evaluate(values, now)
	if !ok || got.Model != "variable_increment" || got.Endpoint.Port() != 43013 || got.SampleCount != 7 {
		t.Fatalf("repeated increment cycle was not predicted: %+v, ok=%v", got, ok)
	}
	values = observations(now, []uint16{43000, 43001, 43003, 43004, 43007, 43009, 43013}) // no repeated cycle.
	if got, ok := (VariableIncrement{}).Evaluate(values, now); ok {
		t.Fatalf("non-repeating increments produced a prediction: %+v", got)
	}
}

func TestCorrectedPSMIncludesBaseStepAndBoundsOffset(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	values := observations(now, []uint16{43000, 43001, 43003, 43004, 43007, 43008})
	got, ok := evaluatePSM(values, now, mathrand.New(mathrand.NewSource(641411)))
	if !ok || got.Model != "psm" || got.Endpoint.Port() < 43009 || got.Endpoint.Port() > 43016 {
		t.Fatalf("corrected PSM candidate was invalid or omitted the base step: %+v, ok=%v", got, ok)
	}
	if _, ok := (PSM{}).Evaluate(values[:MinPSM-1], now); ok {
		t.Fatal("PSM accepted insufficient observations")
	}
}

func TestAdaptiveStatisticalRequiresStableRatesAndFreshSamples(t *testing.T) {
	base := time.Unix(1_800_000_000, 0)
	now := base.Add(4 * time.Second)
	values := observations(base, []uint16{43000, 43001, 43003, 43006, 43007, 43008, 43010, 43013})
	got, ok := (AdaptiveStatistical{}).Evaluate(values, now)
	if !ok || got.Model != "adaptive_statistical" || got.Endpoint.Port() < 43014 || got.Endpoint.Port() > 43021 {
		t.Fatalf("stable-rate evidence did not produce a bounded statistical hypothesis: %+v, ok=%v", got, ok)
	}
	shifted := observations(base, []uint16{43000, 43001, 43003, 43006, 43007, 43015, 43030, 43045})
	if got, ok := (AdaptiveStatistical{}).Evaluate(shifted, now); ok {
		t.Fatalf("rate-shifted sequence produced a statistical prediction: %+v", got)
	}
}

func TestCombinedPortfolioRequiresExactConsensusAndSharedBudget(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	values := observations(now, []uint16{43000, 43001, 43003, 43006, 43007, 43008, 43010, 43013})
	combined, ok := (CombinedPortfolio{}).Evaluate(values, now)
	if !ok || combined.Model != "combined" {
		t.Fatalf("deterministic models did not agree on the exact candidate: %+v, ok=%v", combined, ok)
	}
	portfolio := NewPortfolio(NPlusOne{}, VariableIncrement{}, EVM{}, AdaptiveStatistical{}, CombinedPortfolio{})
	if got := portfolio.SelectCandidates(values, now, 1); len(got) != 1 {
		t.Fatalf("one-candidate session budget was exceeded: %+v", got)
	}
	if got := portfolio.SelectCandidates(values, now, MaxPortfolioCandidateBudget+1); len(got) != 0 {
		t.Fatalf("unbounded candidate budget was accepted: %+v", got)
	}
}

func TestPortfolioTracePreservesSelectionDeduplicationAndBudget(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	values := observations(now, []uint16{43000, 43001, 43002, 43003})
	endpointA := netip.MustParseAddrPort("8.8.4.4:43010")
	endpointB := netip.MustParseAddrPort("8.8.4.4:43011")
	portfolio := NewPortfolio(
		fixedStrategy{name: "first", endpoint: endpointA, confidence: .8},
		fixedStrategy{name: "second", endpoint: endpointA, confidence: .7},
		fixedStrategy{name: "third", endpoint: endpointB, confidence: .9},
	)
	selected, trace := portfolio.SelectCandidatesWithTrace(values, now, 2)
	if len(selected) != 2 || selected[0].Model != "third" || selected[1].Model != "first" {
		t.Fatalf("trace API changed portfolio selection: %+v", selected)
	}
	byModel := make(map[string]ModelEvaluation, len(trace))
	for _, evaluation := range trace {
		byModel[evaluation.Model] = evaluation
	}
	if byModel["third"].Outcome != "candidate-selected" || byModel["third"].CandidateIndex != 0 ||
		byModel["first"].Outcome != "candidate-selected" || byModel["first"].CandidateIndex != 1 ||
		byModel["second"].Outcome != "candidate-deduplicated" || byModel["second"].CandidateIndex != 1 {
		t.Fatalf("model-source deduplication attribution is incomplete: %+v", trace)
	}
	if selectedAgain := portfolio.SelectCandidates(values, now, 2); len(selectedAgain) != len(selected) ||
		selectedAgain[0].Model != selected[0].Model || selectedAgain[1].Model != selected[1].Model {
		t.Fatalf("legacy selector diverged from its traced implementation: %+v vs %+v", selectedAgain, selected)
	}
}

func TestPortfolioTraceUsesUnknownWhenEvaluatorReasonIsUnavailable(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	values := observations(now, []uint16{43000, 43001, 43003})
	_, trace := NewPortfolio(NPlusOne{}).SelectCandidatesWithTrace(values, now, 1)
	if len(trace) != 1 || trace[0].Outcome != "no-hypothesis" || trace[0].ReasonCode != "insufficient-evidence" {
		t.Fatalf("proven minimum-observation rejection was not classified: %+v", trace)
	}
	values = observations(now, []uint16{43000, 43001, 43002, 43003})
	_, trace = NewPortfolio(EVM{}).SelectCandidatesWithTrace(values, now, 1)
	if len(trace) != 1 || trace[0].Outcome != "no-hypothesis" || trace[0].ReasonCode != "insufficient-evidence" {
		t.Fatalf("model-specific reason was inferred without sufficient samples: %+v", trace)
	}
}

func TestProductionPortfolioTraceExplainsModelRejectionsWithoutEndpoints(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	unitSteps := observations(now, []uint16{43000, 43001, 43002, 43003, 43004, 43005, 43006, 43007})
	_, trace := ProductionPortfolio().SelectCandidatesWithTrace(unitSteps, now, MaxPortfolioCandidateBudget)
	reasons := make(map[string]string, len(trace))
	for _, evaluation := range trace {
		reasons[evaluation.Model] = evaluation.ReasonCode
	}
	want := map[string]string{
		"n_plus_1":             "unknown",
		"variable_increment":   "increment-pattern-not-repeated",
		"evm":                  "allocation-gaps-not-identifiable",
		"adaptive_statistical": "allocation-rate-unavailable",
		"psm":                  "allocation-gaps-not-identifiable",
		"combined":             "model-consensus-unavailable",
	}
	for model, reason := range want {
		if reasons[model] != reason {
			t.Fatalf("%s rejection reason = %q, want %q; all=%+v", model, reasons[model], reason, trace)
		}
	}
	if len(trace) != len(want) {
		t.Fatalf("production portfolio trace omitted a registered model: %+v", trace)
	}
	for _, evaluation := range trace {
		if evaluation.Outcome == "no-hypothesis" && evaluation.CandidateIndex != -1 {
			t.Fatalf("rejected model unexpectedly retained a candidate index: %+v", evaluation)
		}
	}
}

func TestNPlusOneTraceExplainsNonUnitAllocationSequence(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	values := observations(now, []uint16{43000, 43001, 43003, 43004})
	_, trace := NewPortfolio(NPlusOne{}).SelectCandidatesWithTrace(values, now, 1)
	if len(trace) != 1 || trace[0].Outcome != "no-hypothesis" ||
		trace[0].ReasonCode != "allocation-sequence-not-unit-step" {
		t.Fatalf("N+1 failure did not expose its bounded rejection reason: %+v", trace)
	}
}

type fixedStrategy struct {
	name       string
	endpoint   netip.AddrPort
	confidence float64
}

func (s fixedStrategy) Name() string { return s.name }

func (s fixedStrategy) Evaluate(values []MappingObservation, now time.Time) (Hypothesis, bool) {
	if len(values) == 0 {
		return Hypothesis{}, false
	}
	return Hypothesis{Model: s.name, Endpoint: s.endpoint, Confidence: s.confidence}, true
}

func observations(now time.Time, ports []uint16) []MappingObservation {
	values := make([]MappingObservation, len(ports))
	for index, port := range ports {
		values[index] = MappingObservation{
			Destination: netip.AddrPortFrom(netip.MustParseAddr("1.1.1.1"), uint16(3478+index)),
			Mapped:      netip.AddrPortFrom(netip.MustParseAddr("9.9.9.9"), port),
			At:          now.Add(-time.Duration(len(ports)-1-index) * time.Second),
		}
	}
	return values
}
