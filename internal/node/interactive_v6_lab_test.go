//go:build pornaul_lab && linux

package node

import (
	"testing"
)

func TestLaboratoryPSMUsesPublishedBaseStepAndCandidateBound(t *testing.T) {
	offset, err := labPSMOffset(0, labPredictiveInterval.Seconds(), labPredictiveDelay.Seconds(), 641401)
	if err != nil || offset != 1 {
		t.Fatalf("zero hidden allocation rate must preserve the Eq. 4 base step: offset=%d err=%v", offset, err)
	}
	for seed := int64(0); seed < 16; seed++ {
		offset, err = labPSMOffset(25, labPredictiveInterval.Seconds(), labPredictiveDelay.Seconds(), seed)
		if err != nil || offset < 1 || offset > labPredictiveMaxOffset {
			t.Fatalf("PSM exceeded the single-candidate bound: offset=%d err=%v", offset, err)
		}
	}
}

func TestLaboratoryPredictionUsesSignedSharedSocketHostCandidate(t *testing.T) {
	candidates := []string{
		"candidate:host 1 UDP 100 10.64.11.2 41101 typ host",
		"candidate:srflx 1 UDP 90 8.8.8.21 43001 typ srflx raddr 10.64.11.2 rport 41101",
	}
	got, _, _, _, _, err := labPredictionRelatedSocket(candidates, 41101)
	if err != nil {
		t.Fatal(err)
	}
	if got.Address != "10.64.11.2" || got.Port != 41101 {
		t.Fatalf("prediction relation did not use the signed host socket tuple: %s:%d", got.Address, got.Port)
	}
}

func TestLaboratoryPredictionUsesSignedServerReflexiveRelatedTuple(t *testing.T) {
	candidates := []string{
		"candidate:srflx 1 UDP 90 8.8.8.21 43001 typ srflx raddr 10.64.11.2 rport 41101",
	}
	got, hosts, srflx, portMatches, ipv4Matches, err := labPredictionRelatedSocket(candidates, 41101)
	if err != nil {
		t.Fatal(err)
	}
	if got.Address != "10.64.11.2" || got.Port != 41101 || hosts != 0 || srflx != 1 || portMatches != 1 || ipv4Matches != 1 {
		t.Fatalf("signed srflx related tuple was not bound to the shared socket: tuple=%+v counts=%d/%d/%d/%d",
			got, hosts, srflx, portMatches, ipv4Matches)
	}
}

func TestLaboratoryPredictionRejectsUnboundRelatedSocket(t *testing.T) {
	for name, candidates := range map[string][]string{
		"wrong port":               {"candidate:host 1 UDP 100 10.64.11.2 41102 typ host"},
		"wrong srflx related port": {"candidate:srflx 1 UDP 90 8.8.8.21 43001 typ srflx raddr 10.64.11.2 rport 41102"},
		"missing related tuple":    {"candidate:srflx 1 UDP 90 8.8.8.21 43001 typ srflx"},
		"wildcard":                 {"candidate:host 1 UDP 100 0.0.0.0 41101 typ host"},
	} {
		t.Run(name, func(t *testing.T) {
			if _, _, _, _, _, err := labPredictionRelatedSocket(candidates, 41101); err == nil {
				t.Fatal("prediction accepted a host tuple not bound to the signed shared socket")
			}
		})
	}
}
