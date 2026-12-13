package natprediction

import (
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
			if got, ok := ProductionPortfolio().Select(values, now); ok {
				t.Fatalf("unsupported or ambiguous evidence produced a hint: %+v", got)
			}
		})
	}
}

func TestPortfolioCanAddAnOrderedStrategyWithoutChangingSelection(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	custom := testStrategy{}
	portfolio := NewPortfolio(custom, NPlusOne{})
	got, ok := portfolio.Select(observations(now, []uint16{43000, 43001, 43002, 43003}), now)
	if !ok || got.Model != custom.Name() {
		t.Fatalf("registered strategy was not evaluated in declared order: %+v, ok=%v", got, ok)
	}
}

type testStrategy struct{}

func (testStrategy) Name() string { return "test" }

func (testStrategy) Evaluate(values []MappingObservation, now time.Time) (Hypothesis, bool) {
	if len(values) == 0 {
		return Hypothesis{}, false
	}
	return Hypothesis{Model: "test", Endpoint: values[len(values)-1].Mapped}, true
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
