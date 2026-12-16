// Package natprediction evaluates bounded, unverified hypotheses from mapping
// observations already collected by the caller. It sends no packets and never
// classifies an unseen mapping.
package natprediction

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"math"
	mathrand "math/rand"
	"net/netip"
	"sort"
	"time"
)

const (
	MaxObservations             = 8
	MinNPlusOne                 = 4
	MinEVM                      = 6
	MinPSM                      = 6
	MinVariableIncrement        = 5
	MinAdaptiveStatistical      = 7
	MaxCandidateOffset          = 8
	MaxPortfolioCandidateBudget = 4
	MaxObservedIncrement        = 8
	MaxObservationAge           = 15 * time.Second
	maxPoissonMean              = 8.0
)

// MappingObservation is an already-recorded mapping result from an approved
// production STUN transaction. The caller must bind observations to the same
// socket and current network/socket generations before passing them here.
type MappingObservation struct {
	Destination netip.AddrPort
	Mapped      netip.AddrPort
	At          time.Time
}

// Hypothesis is a single unverified endpoint hint. It is not proof of mapping
// ownership, endpoint reachability, Peer ID authentication, or session proof.
type Hypothesis struct {
	Model         string
	Endpoint      netip.AddrPort
	BasisSHA256   string
	SampleCount   int
	RatePerSecond float64
	Confidence    float64
}

// Strategy is intentionally small so bounded models can be added without
// changing the Candidate Manager or connection scheduler.
type Strategy interface {
	Name() string
	Evaluate([]MappingObservation, time.Time) (Hypothesis, bool)
}

// ReasonedStrategy reports a bounded reason only for opt-in local diagnostics.
// The reason must never contain an endpoint, Peer ID, or observation value.
type ReasonedStrategy interface {
	Strategy
	EvaluateWithReason([]MappingObservation, time.Time) (Hypothesis, bool, string)
}

// Portfolio evaluates registered models against one normalized evidence set.
// It owns no mutable network state and emits only the candidate count allowed
// by the caller's existing session budget.
type Portfolio struct {
	strategies []Strategy
}

// ModelEvaluation is a bounded diagnostic result for one portfolio evaluator.
// It deliberately excludes the predicted endpoint and reports only a bounded
// reason code for a model that does not emit a hypothesis.
type ModelEvaluation struct {
	Model          string
	Outcome        string
	ReasonCode     string
	CandidateIndex int
}

// ProductionPortfolio registers all bounded production models. Registration
// does not make a model applicable: each evaluator must independently reject
// insufficient, stale, ambiguous, or unsupported evidence.
func ProductionPortfolio() Portfolio {
	return NewPortfolio(NPlusOne{}, VariableIncrement{}, EVM{}, AdaptiveStatistical{}, PSM{}, CombinedPortfolio{})
}

// NewPortfolio copies the provided ordered strategy list.
func NewPortfolio(strategies ...Strategy) Portfolio {
	return Portfolio{strategies: append([]Strategy(nil), strategies...)}
}

// Names returns the registered strategy identifiers in stable order. It is a
// capability inventory only; it does not imply that any model has sufficient
// observations for the current session.
func (p Portfolio) Names() []string {
	names := make([]string, 0, len(p.strategies))
	for _, strategy := range p.strategies {
		if strategy != nil {
			names = append(names, strategy.Name())
		}
	}
	sort.Strings(names)
	return names
}

// Select chooses the best distinct hypothesis, preserving the existing v6
// single-prediction wire and attempt budget. Callers must filter source,
// socket, transport and generation before selection.
func (p Portfolio) Select(observations []MappingObservation, now time.Time) (Hypothesis, bool) {
	candidates := p.SelectCandidates(observations, now, 1)
	if len(candidates) == 0 {
		return Hypothesis{}, false
	}
	return candidates[0], true
}

// SelectCandidates evaluates all registered models, deduplicates identical
// endpoints, sorts the remaining hypotheses by evidence confidence, and then
// applies the caller's shared candidate budget. No model gets a private retry
// or dial allowance.
func (p Portfolio) SelectCandidates(observations []MappingObservation, now time.Time, budget int) []Hypothesis {
	selected, _ := p.selectCandidates(observations, now, budget, false)
	return selected
}

// SelectCandidatesWithTrace preserves SelectCandidates' selection semantics
// while returning model-level outcomes for opt-in local diagnostics. Each
// strategy is still evaluated exactly once, including randomized PSM.
func (p Portfolio) SelectCandidatesWithTrace(observations []MappingObservation, now time.Time, budget int) ([]Hypothesis, []ModelEvaluation) {
	return p.selectCandidates(observations, now, budget, true)
}

func (p Portfolio) selectCandidates(observations []MappingObservation, now time.Time, budget int, trace bool) ([]Hypothesis, []ModelEvaluation) {
	if budget <= 0 || budget > MaxPortfolioCandidateBudget {
		return nil, nil
	}
	values := normalize(observations, now)
	var evaluations []ModelEvaluation
	var sources map[netip.AddrPort][]string
	if trace {
		evaluations = make([]ModelEvaluation, 0, len(p.strategies))
		sources = make(map[netip.AddrPort][]string, len(p.strategies))
		for _, strategy := range p.strategies {
			if strategy == nil {
				continue
			}
			evaluations = append(evaluations, ModelEvaluation{Model: strategy.Name(), Outcome: "not-evaluated", ReasonCode: "insufficient-evidence", CandidateIndex: -1})
		}
	}
	if len(values) == 0 {
		return nil, evaluations
	}
	candidates := make([]Hypothesis, 0, len(p.strategies))
	for _, strategy := range p.strategies {
		if strategy == nil {
			continue
		}
		var hypothesis Hypothesis
		var ok bool
		reason := "unknown"
		if trace {
			if detailed, supported := strategy.(ReasonedStrategy); supported {
				hypothesis, ok, reason = detailed.EvaluateWithReason(values, now)
			} else {
				hypothesis, ok = strategy.Evaluate(values, now)
				if !ok {
					reason = insufficientReason(strategy.Name(), len(values))
				}
			}
		} else {
			hypothesis, ok = strategy.Evaluate(values, now)
		}
		resultIndex := -1
		if trace {
			resultIndex = evaluationIndex(evaluations, strategy.Name())
		}
		if !ok {
			if resultIndex >= 0 {
				evaluations[resultIndex].Outcome = "no-hypothesis"
				evaluations[resultIndex].ReasonCode = reason
			}
			continue
		}
		if hypothesis.Model != strategy.Name() || !hypothesis.Endpoint.IsValid() || hypothesis.Endpoint.Port() == 0 {
			if resultIndex >= 0 {
				evaluations[resultIndex].Outcome = "candidate-rejected"
				evaluations[resultIndex].ReasonCode = "unknown"
			}
			continue
		}
		if resultIndex >= 0 {
			evaluations[resultIndex].Outcome = "candidate-generated"
			evaluations[resultIndex].ReasonCode = "unknown"
		}
		if trace {
			key := netip.AddrPortFrom(hypothesis.Endpoint.Addr().Unmap(), hypothesis.Endpoint.Port())
			sources[key] = append(sources[key], strategy.Name())
		}
		candidates = append(candidates, hypothesis)
	}
	candidates = deduplicate(candidates)
	sort.SliceStable(candidates, func(i, j int) bool {
		if candidates[i].Confidence != candidates[j].Confidence {
			return candidates[i].Confidence > candidates[j].Confidence
		}
		if candidates[i].Model != candidates[j].Model {
			return modelRank(candidates[i].Model) < modelRank(candidates[j].Model)
		}
		return candidates[i].Endpoint.String() < candidates[j].Endpoint.String()
	})
	if trace {
		for index, candidate := range candidates {
			key := netip.AddrPortFrom(candidate.Endpoint.Addr().Unmap(), candidate.Endpoint.Port())
			for _, source := range sources[key] {
				if resultIndex := evaluationIndex(evaluations, source); resultIndex >= 0 {
					evaluations[resultIndex].CandidateIndex = index
					switch {
					case index >= budget:
						evaluations[resultIndex].Outcome = "candidate-budgeted-out"
						evaluations[resultIndex].ReasonCode = "attempt-budget-exhausted"
					case source == candidate.Model:
						evaluations[resultIndex].Outcome = "candidate-selected"
						evaluations[resultIndex].ReasonCode = "unknown"
					default:
						evaluations[resultIndex].Outcome = "candidate-deduplicated"
						evaluations[resultIndex].ReasonCode = "unknown"
					}
				}
			}
		}
	}
	if len(candidates) > budget {
		candidates = candidates[:budget]
	}
	return candidates, evaluations
}

func evaluationIndex(evaluations []ModelEvaluation, name string) int {
	for index := range evaluations {
		if evaluations[index].Model == name {
			return index
		}
	}
	return -1
}

func insufficientReason(model string, observations int) string {
	minimum := 0
	switch model {
	case "n_plus_1":
		minimum = MinNPlusOne
	case "evm":
		minimum = MinEVM
	case "psm":
		minimum = MinPSM
	case "variable_increment":
		minimum = MinVariableIncrement
	case "adaptive_statistical":
		minimum = MinAdaptiveStatistical
	case "combined":
		// The combined model needs two independent component hypotheses; the
		// smallest possible pair is N+1 and Variable Increment.
		minimum = MinVariableIncrement
	}
	if minimum > 0 && observations < minimum {
		return "insufficient-evidence"
	}
	return "unknown"
}

func deduplicate(candidates []Hypothesis) []Hypothesis {
	byEndpoint := make(map[netip.AddrPort]Hypothesis, len(candidates))
	for _, candidate := range candidates {
		key := netip.AddrPortFrom(candidate.Endpoint.Addr().Unmap(), candidate.Endpoint.Port())
		if previous, ok := byEndpoint[key]; !ok || candidate.Confidence > previous.Confidence {
			candidate.Endpoint = key
			byEndpoint[key] = candidate
		}
	}
	result := make([]Hypothesis, 0, len(byEndpoint))
	for _, candidate := range byEndpoint {
		result = append(result, candidate)
	}
	return result
}

func modelRank(name string) int {
	switch name {
	case "n_plus_1":
		return 0
	case "variable_increment":
		return 1
	case "combined":
		return 2
	case "evm":
		return 3
	case "adaptive_statistical":
		return 4
	case "psm":
		return 5
	default:
		return 99
	}
}

// NPlusOne models only an observed strict unit-step sequence.
type NPlusOne struct{}

func (NPlusOne) Name() string { return "n_plus_1" }

func (NPlusOne) Evaluate(values []MappingObservation, now time.Time) (Hypothesis, bool) {
	hypothesis, ok, _ := (NPlusOne{}).EvaluateWithReason(values, now)
	return hypothesis, ok
}

func (NPlusOne) EvaluateWithReason(values []MappingObservation, now time.Time) (Hypothesis, bool, string) {
	if len(values) < MinNPlusOne {
		return Hypothesis{}, false, "insufficient-evidence"
	}
	values = values[len(values)-MinNPlusOne:]
	if !sameMappedIP(values) {
		return Hypothesis{}, false, "mapping-address-varied"
	}
	if !strictUnitStep(values) {
		return Hypothesis{}, false, "allocation-sequence-not-unit-step"
	}
	hypothesis, ok := makeHypothesis("n_plus_1", values[len(values)-1].Mapped, 1, 0, values, now, 0.84)
	if !ok {
		return Hypothesis{}, false, "prediction-out-of-range"
	}
	return hypothesis, true, "unknown"
}

// EVM implements the published expected-value equation only when a bounded
// unit-step allocator sequence with observed zero and non-zero gaps is
// identifiable from current mapping samples.
type EVM struct{}

func (EVM) Name() string { return "evm" }

func (EVM) Evaluate(values []MappingObservation, now time.Time) (Hypothesis, bool) {
	hypothesis, ok, _ := (EVM{}).EvaluateWithReason(values, now)
	return hypothesis, ok
}

func (EVM) EvaluateWithReason(values []MappingObservation, now time.Time) (Hypothesis, bool, string) {
	if len(values) < MinEVM || !sameMappedIP(values) {
		if len(values) < MinEVM {
			return Hypothesis{}, false, "insufficient-evidence"
		}
		return Hypothesis{}, false, "mapping-address-varied"
	}
	return evaluateEVMWithReason(values, now)
}

// PSM implements the corrected bounded interpretation of Huang et al. Eq. 4.
// A fresh cryptographic seed is used only for the bounded Poisson sample; it
// does not authorize additional network attempts.
type PSM struct{}

func (PSM) Name() string { return "psm" }

func (PSM) Evaluate(values []MappingObservation, now time.Time) (Hypothesis, bool) {
	hypothesis, ok, _ := (PSM{}).EvaluateWithReason(values, now)
	return hypothesis, ok
}

func (PSM) EvaluateWithReason(values []MappingObservation, now time.Time) (Hypothesis, bool, string) {
	if len(values) < MinPSM || !sameMappedIP(values) {
		if len(values) < MinPSM {
			return Hypothesis{}, false, "insufficient-evidence"
		}
		return Hypothesis{}, false, "mapping-address-varied"
	}
	seedBytes := make([]byte, 8)
	if _, err := rand.Read(seedBytes); err != nil {
		return Hypothesis{}, false, "random-source-unavailable"
	}
	return evaluatePSMWithReason(values, now,
		mathrand.New(mathrand.NewSource(int64(binary.LittleEndian.Uint64(seedBytes)))))
}

// VariableIncrement predicts a repeated bounded allocation increment only
// after at least two complete cycles are visible. Hidden allocations can still
// invalidate the hypothesis; it remains an unverified single candidate.
type VariableIncrement struct{}

func (VariableIncrement) Name() string { return "variable_increment" }

func (VariableIncrement) Evaluate(values []MappingObservation, now time.Time) (Hypothesis, bool) {
	hypothesis, ok, _ := (VariableIncrement{}).EvaluateWithReason(values, now)
	return hypothesis, ok
}

func (VariableIncrement) EvaluateWithReason(values []MappingObservation, now time.Time) (Hypothesis, bool, string) {
	if len(values) < MinVariableIncrement || !sameMappedIP(values) {
		if len(values) < MinVariableIncrement {
			return Hypothesis{}, false, "insufficient-evidence"
		}
		return Hypothesis{}, false, "mapping-address-varied"
	}
	increments, ok := mappedIncrements(values)
	if !ok || len(increments) == 0 {
		return Hypothesis{}, false, "allocation-sequence-not-monotonic"
	}
	period := repeatedIncrementPeriod(increments)
	if period == 0 || (period == 1 && increments[len(increments)-1] == 1) {
		return Hypothesis{}, false, "increment-pattern-not-repeated"
	}
	next := increments[len(increments)-period]
	if next < 1 || next > MaxObservedIncrement {
		return Hypothesis{}, false, "increment-out-of-range"
	}
	confidence := 0.70 + min(0.15, 0.03*float64(len(increments)-period))
	hypothesis, ok := makeHypothesis("variable_increment", values[len(values)-1].Mapped, next, 0, values, now, confidence)
	if !ok {
		return Hypothesis{}, false, "prediction-out-of-range"
	}
	return hypothesis, true, "unknown"
}

// AdaptiveStatistical applies a conservative rate-stability gate before using
// the EVM expectation. Sparse or materially shifting observations are skipped.
type AdaptiveStatistical struct{}

func (AdaptiveStatistical) Name() string { return "adaptive_statistical" }

func (AdaptiveStatistical) Evaluate(values []MappingObservation, now time.Time) (Hypothesis, bool) {
	hypothesis, ok, _ := (AdaptiveStatistical{}).EvaluateWithReason(values, now)
	return hypothesis, ok
}

func (AdaptiveStatistical) EvaluateWithReason(values []MappingObservation, now time.Time) (Hypothesis, bool, string) {
	if len(values) < MinAdaptiveStatistical || !sameMappedIP(values) {
		if len(values) < MinAdaptiveStatistical {
			return Hypothesis{}, false, "insufficient-evidence"
		}
		return Hypothesis{}, false, "mapping-address-varied"
	}
	counts, ok := extraAllocationCounts(values)
	if !ok || len(counts) < 2 {
		return Hypothesis{}, false, "allocation-sequence-not-monotonic"
	}
	mid := len(counts) / 2
	firstRate, firstDuration := rateAndDuration(counts[:mid], values, 0, mid)
	secondRate, secondDuration := rateAndDuration(counts[mid:], values, mid, len(counts))
	if firstRate <= 0 || secondRate <= 0 {
		return Hypothesis{}, false, "allocation-rate-unavailable"
	}
	if firstDuration <= 0 || secondDuration <= 0 {
		return Hypothesis{}, false, "observation-window-invalid"
	}
	ratio := max(firstRate, secondRate) / min(firstRate, secondRate)
	if ratio > 1.5 {
		return Hypothesis{}, false, "allocation-rate-unstable"
	}
	totalDuration := values[len(values)-1].At.Sub(values[0].At).Seconds()
	if totalDuration <= 0 {
		return Hypothesis{}, false, "observation-window-invalid"
	}
	globalRate := sumCounts(counts) / totalDuration
	recentRate := secondRate
	weightedRate := (globalRate + 2*recentRate) / 3
	meanInterval := totalDuration / float64(len(values)-1)
	age := now.Sub(values[len(values)-1].At).Seconds()
	if age < 0 || weightedRate*meanInterval > maxPoissonMean {
		return Hypothesis{}, false, "allocation-rate-out-of-range"
	}
	offset := 1 + int(weightedRate*(meanInterval+age)+0.5)
	if offset < 2 || offset > MaxCandidateOffset {
		return Hypothesis{}, false, "prediction-out-of-range"
	}
	confidence := 0.52 + min(0.12, 0.04*float64(len(values)-MinAdaptiveStatistical))
	hypothesis, ok := makeHypothesis("adaptive_statistical", values[len(values)-1].Mapped, offset, weightedRate, values, now, confidence)
	if !ok {
		return Hypothesis{}, false, "prediction-out-of-range"
	}
	return hypothesis, true, "unknown"
}

// CombinedPortfolio is applicable only when at least two independent bounded
// models agree on the exact endpoint. It emits one consensus candidate rather
// than a union of guesses, so it cannot increase the session's candidate cost.
type CombinedPortfolio struct{}

func (CombinedPortfolio) Name() string { return "combined" }

func (CombinedPortfolio) Evaluate(values []MappingObservation, now time.Time) (Hypothesis, bool) {
	hypothesis, ok, _ := (CombinedPortfolio{}).EvaluateWithReason(values, now)
	return hypothesis, ok
}

func (CombinedPortfolio) EvaluateWithReason(values []MappingObservation, now time.Time) (Hypothesis, bool, string) {
	if len(values) < MinVariableIncrement {
		return Hypothesis{}, false, "insufficient-evidence"
	}
	if !sameMappedIP(values) {
		return Hypothesis{}, false, "mapping-address-varied"
	}
	models := []Strategy{NPlusOne{}, VariableIncrement{}, EVM{}, AdaptiveStatistical{}}
	votes := make(map[netip.AddrPort][]Hypothesis)
	for _, model := range models {
		hypothesis, ok := model.Evaluate(values, now)
		if !ok || !hypothesis.Endpoint.IsValid() {
			continue
		}
		key := netip.AddrPortFrom(hypothesis.Endpoint.Addr().Unmap(), hypothesis.Endpoint.Port())
		votes[key] = append(votes[key], hypothesis)
	}
	var best []Hypothesis
	for _, group := range votes {
		if len(group) > len(best) {
			best = group
		}
	}
	if len(best) < 2 {
		return Hypothesis{}, false, "model-consensus-unavailable"
	}
	sort.Slice(best, func(i, j int) bool { return best[i].Confidence > best[j].Confidence })
	consensus := best[0]
	consensus.Model = "combined"
	consensus.Confidence = min(0.99, consensus.Confidence+0.08*float64(len(best)-1))
	return consensus, true, "unknown"
}

func normalize(observations []MappingObservation, now time.Time) []MappingObservation {
	if now.IsZero() {
		return nil
	}
	values := make([]MappingObservation, 0, len(observations))
	for _, observation := range observations {
		if !observation.Destination.IsValid() || !observation.Mapped.IsValid() ||
			observation.Destination.Port() == 0 || observation.Mapped.Port() < 1024 ||
			observation.At.IsZero() || observation.At.After(now) || now.Sub(observation.At) > MaxObservationAge {
			continue
		}
		values = append(values, observation)
	}
	sort.SliceStable(values, func(i, j int) bool { return values[i].At.Before(values[j].At) })
	values = uniqueDestinations(values)
	if len(values) > MaxObservations {
		values = values[len(values)-MaxObservations:]
	}
	return values
}

func uniqueDestinations(values []MappingObservation) []MappingObservation {
	result := make([]MappingObservation, 0, len(values))
	seen := make(map[netip.AddrPort]struct{}, len(values))
	for i := len(values) - 1; i >= 0; i-- {
		key := values[i].Destination
		if _, exists := seen[key]; exists {
			continue
		}
		seen[key] = struct{}{}
		result = append(result, values[i])
	}
	for i, j := 0, len(result)-1; i < j; i, j = i+1, j-1 {
		result[i], result[j] = result[j], result[i]
	}
	return result
}

func sameMappedIP(values []MappingObservation) bool {
	if len(values) == 0 {
		return false
	}
	address := values[0].Mapped.Addr().Unmap()
	for _, sample := range values[1:] {
		if sample.Mapped.Addr().Unmap() != address {
			return false
		}
	}
	return true
}

func strictUnitStep(values []MappingObservation) bool {
	if len(values) < MinNPlusOne {
		return false
	}
	for i := 1; i < len(values); i++ {
		previous := values[i-1].Mapped.Port()
		if previous == 65535 || values[i].Mapped.Port() != previous+1 {
			return false
		}
	}
	return true
}

func evaluateEVM(values []MappingObservation, now time.Time) (Hypothesis, bool) {
	hypothesis, ok, _ := evaluateEVMWithReason(values, now)
	return hypothesis, ok
}

func evaluateEVMWithReason(values []MappingObservation, now time.Time) (Hypothesis, bool, string) {
	counts, ok := extraAllocationCounts(values)
	if !ok || len(counts) == 0 {
		return Hypothesis{}, false, "allocation-sequence-not-monotonic"
	}
	zeroCount, nonzeroCount := 0, 0
	for _, count := range counts {
		if count == 0 {
			zeroCount++
		} else {
			nonzeroCount++
		}
	}
	if zeroCount == 0 || nonzeroCount < 2 || sumCounts(counts) == 0 {
		return Hypothesis{}, false, "allocation-gaps-not-identifiable"
	}
	totalSeconds := values[len(values)-1].At.Sub(values[0].At).Seconds()
	if totalSeconds <= 0 {
		return Hypothesis{}, false, "observation-window-invalid"
	}
	lambda := sumCounts(counts) / totalSeconds
	meanInterval := totalSeconds / float64(len(values)-1)
	observedAge := now.Sub(values[len(values)-1].At).Seconds()
	if observedAge < 0 || lambda*meanInterval > maxPoissonMean {
		return Hypothesis{}, false, "allocation-rate-out-of-range"
	}
	offset := int(1 + lambda*(meanInterval+observedAge) + 0.5)
	if offset < 1 || offset > MaxCandidateOffset {
		return Hypothesis{}, false, "prediction-out-of-range"
	}
	hypothesis, ok := makeHypothesis("evm", values[len(values)-1].Mapped, offset, lambda, values, now, 0.68)
	if !ok {
		return Hypothesis{}, false, "prediction-out-of-range"
	}
	return hypothesis, true, "unknown"
}

func evaluatePSM(values []MappingObservation, now time.Time, rng *mathrand.Rand) (Hypothesis, bool) {
	hypothesis, ok, _ := evaluatePSMWithReason(values, now, rng)
	return hypothesis, ok
}

func evaluatePSMWithReason(values []MappingObservation, now time.Time, rng *mathrand.Rand) (Hypothesis, bool, string) {
	if rng == nil {
		return Hypothesis{}, false, "random-source-unavailable"
	}
	counts, ok := extraAllocationCounts(values)
	if !ok || len(counts) == 0 || sumCounts(counts) == 0 {
		return Hypothesis{}, false, "allocation-gaps-not-identifiable"
	}
	totalSeconds := values[len(values)-1].At.Sub(values[0].At).Seconds()
	if totalSeconds <= 0 {
		return Hypothesis{}, false, "observation-window-invalid"
	}
	lambda := sumCounts(counts) / totalSeconds
	interval := totalSeconds / float64(len(values)-1)
	age := now.Sub(values[len(values)-1].At).Seconds()
	if age < 0 || lambda*interval > maxPoissonMean {
		return Hypothesis{}, false, "allocation-rate-out-of-range"
	}
	// Corrected Eq. 4 for s=1: last+s+sum(n_0..n_s)+s*lambda*t_s.
	// The previously published test implementation omitted the base +s step.
	sampled := poissonCount(lambda*interval, rng) + poissonCount(lambda*interval, rng)
	delay := int(lambda*age + 0.5)
	offset := 1 + sampled + delay
	if offset < 1 || offset > MaxCandidateOffset {
		return Hypothesis{}, false, "prediction-out-of-range"
	}
	hypothesis, ok := makeHypothesis("psm", values[len(values)-1].Mapped, offset, lambda, values, now, 0.40)
	if !ok {
		return Hypothesis{}, false, "prediction-out-of-range"
	}
	return hypothesis, true, "unknown"
}

func poissonCount(mean float64, rng *mathrand.Rand) int {
	if mean <= 0 || mean > maxPoissonMean || rng == nil {
		return 0
	}
	limit := math.Exp(-mean)
	product := 1.0
	for count := 0; count < 32; count++ {
		product *= rng.Float64()
		if product <= limit {
			return count
		}
	}
	return 32 // hard bounded; the caller's candidate offset cap rejects this.
}

func mappedIncrements(values []MappingObservation) ([]int, bool) {
	if len(values) < 2 {
		return nil, false
	}
	increments := make([]int, 0, len(values)-1)
	for i := 1; i < len(values); i++ {
		previous, current := values[i-1].Mapped.Port(), values[i].Mapped.Port()
		if current <= previous || !values[i].At.After(values[i-1].At) {
			return nil, false
		}
		increment := int(current - previous)
		if increment > MaxObservedIncrement {
			return nil, false
		}
		increments = append(increments, increment)
	}
	return increments, true
}

func repeatedIncrementPeriod(increments []int) int {
	for period := 1; period <= 3; period++ {
		if len(increments) < period*2 {
			continue
		}
		start := len(increments) - period*2
		matches := true
		for i := 0; i < period; i++ {
			if increments[start+i] != increments[start+period+i] {
				matches = false
				break
			}
		}
		if matches {
			return period
		}
	}
	return 0
}

func extraAllocationCounts(values []MappingObservation) ([]int, bool) {
	increments, ok := mappedIncrements(values)
	if !ok {
		return nil, false
	}
	counts := make([]int, len(increments))
	for i, increment := range increments {
		counts[i] = increment - 1
	}
	return counts, true
}

func sumCounts(values []int) float64 {
	total := 0
	for _, value := range values {
		total += value
	}
	return float64(total)
}

func rateAndDuration(counts []int, values []MappingObservation, first, end int) (float64, float64) {
	if len(counts) == 0 || first < 0 || end >= len(values) || end <= first {
		return 0, 0
	}
	duration := values[end].At.Sub(values[first].At).Seconds()
	if duration <= 0 {
		return 0, 0
	}
	return sumCounts(counts) / duration, duration
}

func makeHypothesis(model string, last netip.AddrPort, offset int, rate float64, values []MappingObservation, now time.Time, confidence float64) (Hypothesis, bool) {
	port := int(last.Port()) + offset
	if port > 65535 || port < 1024 || len(values) == 0 || now.Sub(values[len(values)-1].At) > MaxObservationAge || now.Before(values[len(values)-1].At) {
		return Hypothesis{}, false
	}
	hash := sha256.New()
	for _, sample := range values {
		_, _ = fmt.Fprintf(hash, "%s\x00%s\x00%d\n", sample.Destination, sample.Mapped, sample.At.UTC().UnixNano())
	}
	return Hypothesis{Model: model, Endpoint: netip.AddrPortFrom(last.Addr().Unmap(), uint16(port)),
		BasisSHA256: hex.EncodeToString(hash.Sum(nil)), SampleCount: len(values), RatePerSecond: rate, Confidence: confidence}, true
}
