// Package natprediction evaluates bounded, unverified hypotheses from mapping
// observations already collected by the caller. It sends no packets and never
// classifies an unseen mapping.
package natprediction

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/netip"
	"sort"
	"time"
)

const (
	MaxObservations    = 8
	MinNPlusOne        = 4
	MinEVM             = 6
	MaxCandidateOffset = 8
	MaxObservationAge  = 15 * time.Second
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
}

// Strategy is intentionally small so that future models can be added without
// changing the Candidate Manager or the connection scheduler.
type Strategy interface {
	Name() string
	Evaluate([]MappingObservation, time.Time) (Hypothesis, bool)
}

// Portfolio evaluates strategies in an explicit, deterministic preference
// order and returns at most one candidate. It owns no mutable network state.
type Portfolio struct {
	strategies []Strategy
}

// ProductionPortfolio contains only models with authenticated Core evidence
// and a bounded deterministic candidate cost. Other researched models remain
// out of production until they demonstrate additional safe utility.
func ProductionPortfolio() Portfolio {
	return NewPortfolio(NPlusOne{}, EVM{})
}

// NewPortfolio copies the provided ordered strategy list.
func NewPortfolio(strategies ...Strategy) Portfolio {
	return Portfolio{strategies: append([]Strategy(nil), strategies...)}
}

// Select chooses the first applicable strategy after shared evidence checks.
// Missing, stale, duplicate, cross-generation, or ambiguous evidence produces
// no hint. Callers must filter source, socket, transport and generation first.
func (p Portfolio) Select(observations []MappingObservation, now time.Time) (Hypothesis, bool) {
	values := normalize(observations, now)
	if len(values) == 0 {
		return Hypothesis{}, false
	}
	for _, strategy := range p.strategies {
		if strategy == nil {
			continue
		}
		hypothesis, ok := strategy.Evaluate(values, now)
		if !ok || hypothesis.Model != strategy.Name() {
			continue
		}
		return hypothesis, true
	}
	return Hypothesis{}, false
}

// NPlusOne models only an observed strict unit-step sequence.
type NPlusOne struct{}

func (NPlusOne) Name() string { return "n_plus_1" }

func (NPlusOne) Evaluate(values []MappingObservation, now time.Time) (Hypothesis, bool) {
	if len(values) < MinNPlusOne {
		return Hypothesis{}, false
	}
	values = values[len(values)-MinNPlusOne:]
	if !sameMappedIP(values) || !strictUnitStep(values) {
		return Hypothesis{}, false
	}
	return makeHypothesis("n_plus_1", values[len(values)-1].Mapped, 1, 0, values, now)
}

// EVM implements the printed Expected Value Method equation only when a
// bounded unit-step allocator sequence with observed zero and nonzero gaps is
// identifiable from real samples. It deliberately refuses constant-step
// allocation models, which require a different estimator.
type EVM struct{}

func (EVM) Name() string { return "evm" }

func (EVM) Evaluate(values []MappingObservation, now time.Time) (Hypothesis, bool) {
	if len(values) < MinEVM || !sameMappedIP(values) {
		return Hypothesis{}, false
	}
	return evaluateEVM(values, now)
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
	extraAllocations := 0
	zeroCount, nonzeroCount := 0, 0
	firstGap, allSame := -1, true
	for i := 1; i < len(values); i++ {
		previous, current := values[i-1], values[i]
		if !current.At.After(previous.At) || previous.Mapped.Port() >= current.Mapped.Port() {
			return Hypothesis{}, false
		}
		count := int(current.Mapped.Port()-previous.Mapped.Port()) - 1
		if count < 0 || count > MaxCandidateOffset {
			return Hypothesis{}, false
		}
		if count == 0 {
			zeroCount++
		} else {
			nonzeroCount++
			extraAllocations += count
		}
		if firstGap < 0 {
			firstGap = count
		} else if count != firstGap {
			allSame = false
		}
	}
	// A mixture of observed empty and non-empty intervals is the minimum
	// evidence for the Poisson-interleaving assumption. A constant non-unit
	// increment instead belongs to an unvalidated variable-increment model.
	if allSame || zeroCount == 0 || nonzeroCount < 2 || extraAllocations == 0 {
		return Hypothesis{}, false
	}
	totalSeconds := values[len(values)-1].At.Sub(values[0].At).Seconds()
	if totalSeconds <= 0 {
		return Hypothesis{}, false
	}
	lambda := float64(extraAllocations) / totalSeconds
	meanInterval := totalSeconds / float64(len(values)-1)
	observedAge := now.Sub(values[len(values)-1].At).Seconds()
	if observedAge < 0 {
		return Hypothesis{}, false
	}
	// The lifecycle exposes only elapsed time from the last observation to
	// candidate issuance. It cannot know future out-of-band Invite/Accept delay;
	// EVM is therefore a best-effort hint and the signed TTL remains authoritative.
	offset := int(1 + lambda*(meanInterval+observedAge) + 0.5)
	if offset < 1 || offset > MaxCandidateOffset {
		return Hypothesis{}, false
	}
	return makeHypothesis("evm", values[len(values)-1].Mapped, offset, lambda, values, now)
}

func makeHypothesis(model string, last netip.AddrPort, offset int, rate float64, values []MappingObservation, now time.Time) (Hypothesis, bool) {
	port := int(last.Port()) + offset
	if port > 65535 || port < 1024 || len(values) == 0 || now.Sub(values[len(values)-1].At) > MaxObservationAge {
		return Hypothesis{}, false
	}
	hash := sha256.New()
	for _, sample := range values {
		_, _ = fmt.Fprintf(hash, "%s\x00%s\x00%d\n", sample.Destination, sample.Mapped, sample.At.UTC().UnixNano())
	}
	return Hypothesis{Model: model, Endpoint: netip.AddrPortFrom(last.Addr().Unmap(), uint16(port)),
		BasisSHA256: hex.EncodeToString(hash.Sum(nil)), SampleCount: len(values), RatePerSecond: rate}, true
}
