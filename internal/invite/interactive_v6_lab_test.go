//go:build pornaul_lab && linux

package invite

import (
	"strings"
	"testing"
	"time"
)

func TestLaboratoryInviteV6NormalizationIsBoundedAndTestOnly(t *testing.T) {
	canonical := InteractiveV6LabURIPath + "invite/QUJDREVGR0hJSktMTU5PUA"
	wrapped := InteractiveV6LabURIPath + "invite/QUJD\nREVGR0hJSktMTU5PUA"
	if got, err := NormalizeInteractiveV6LabText(canonical); err != nil || got != canonical {
		t.Fatalf("canonical v6 text normalization = %q, %v", got, err)
	}
	if got, err := NormalizeInteractiveV6LabText(wrapped); err != nil || got != canonical {
		t.Fatalf("wrapped v6 text normalization = %q, %v", got, err)
	}
	for _, raw := range []string{
		InteractiveV6LabURIPath + "unknown/QUJD",
		strings.Repeat("x", InteractiveV6LabMaxBytes+1),
		" " + canonical,
		canonical + "\n" + canonical,
	} {
		if _, err := NormalizeInteractiveV6LabText(raw); err == nil {
			t.Fatalf("unsafe v6 text was normalized: %q", raw[:min(len(raw), 80)])
		}
	}
}

func v6LabPrediction(candidate, model string) *PredictedCandidateV6Lab {
	return &PredictedCandidateV6Lab{Provenance: "predicted-unverified", Model: model, Candidate: candidate,
		BasisSHA256:            PredictionBasisDigestV6Lab([]int{43001, 43002, 43004}),
		OwnerNetworkGeneration: 9, OwnerSocketGeneration: 2, TTLMillis: uint32(InteractiveV6LabMaxTTL / time.Millisecond)}
}

func TestLaboratoryInviteV6BindsPredictionToSignedV5AndExactSession(t *testing.T) {
	inviter, responder, inviterID, responderID, coreInvite, coreAccept := v5TestPair(t)
	coreInviteURI, err := FormatInteractiveInviteV4URI(coreInvite)
	if err != nil {
		t.Fatal(err)
	}
	v5Invite, err := NewInteractiveInviteV5(inviter, coreInviteURI, v5TestICE("controlling", "8.8.8.8", 4101))
	if err != nil {
		t.Fatal(err)
	}
	v5InviteURI, err := FormatInteractiveInviteV5URI(v5Invite)
	if err != nil {
		t.Fatal(err)
	}
	prediction := v6LabPrediction("candidate:pred641 1 UDP 1694498815 8.8.8.8 4102 typ srflx raddr 8.8.8.8 rport 4101", "psm")
	v6Invite, err := NewInteractiveInviteV6Lab(inviter, v5InviteURI, prediction)
	if err != nil {
		t.Fatal(err)
	}
	v6InviteURI, err := FormatInteractiveInviteV6LabURI(v6Invite)
	if err != nil {
		t.Fatal(err)
	}
	parsedInvite, err := ParseInteractiveInviteV6LabURI(v6InviteURI)
	if err != nil || parsedInvite.Initiator != inviterID.String() || parsedInvite.Prediction == nil {
		t.Fatalf("laboratory v6 Invite did not preserve its prediction: %v", err)
	}
	coreAcceptURI, err := FormatInteractiveAcceptV4URI(coreAccept, coreInvite)
	if err != nil {
		t.Fatal(err)
	}
	v5Accept, err := NewInteractiveAcceptV5(responder, v5InviteURI, coreAcceptURI, v5TestICE("controlled", "1.1.1.1", 4202))
	if err != nil {
		t.Fatal(err)
	}
	v5AcceptURI, err := FormatInteractiveAcceptV5URI(v5Accept, v5InviteURI)
	if err != nil {
		t.Fatal(err)
	}
	responsePrediction := v6LabPrediction("candidate:pred642 1 UDP 1694498815 8.8.8.9 4203 typ srflx raddr 1.1.1.1 rport 4202", "n_plus_1")
	v6Accept, err := NewInteractiveAcceptV6Lab(responder, v6InviteURI, v5AcceptURI, responsePrediction)
	if err != nil {
		t.Fatal(err)
	}
	v6AcceptURI, err := FormatInteractiveAcceptV6LabURI(v6Accept, v6InviteURI)
	if err != nil {
		t.Fatal(err)
	}
	parsedAccept, err := ParseInteractiveAcceptV6LabURI(v6AcceptURI)
	if err != nil || parsedAccept.Responder != responderID.String() {
		t.Fatalf("laboratory v6 Accept failed: %v", err)
	}
	if err := VerifyInteractiveAcceptV6Lab(parsedAccept, v6InviteURI); err != nil {
		t.Fatal(err)
	}
	if err := VerifyInteractiveAcceptV6LabBound(parsedAccept, digestString([]byte(v6InviteURI)), digestString([]byte(v5InviteURI)), inviterID.String()); err != nil {
		t.Fatal(err)
	}
	if err := VerifyInteractiveAcceptV6LabBound(parsedAccept, digestString([]byte(v6InviteURI+"x")), digestString([]byte(v5InviteURI)), inviterID.String()); err == nil {
		t.Fatal("laboratory v6 Accept accepted a different outer Invite")
	}
	if err := VerifyInteractiveAcceptV5(v5Accept, v5InviteURI); err != nil {
		t.Fatalf("v5 transcript changed under v6 wrapper: %v", err)
	}
}

func TestLaboratoryInviteV6RejectsPredictionOutsideSignedSocketGeneration(t *testing.T) {
	inviter, _, _, _, coreInvite, _ := v5TestPair(t)
	coreInviteURI, err := FormatInteractiveInviteV4URI(coreInvite)
	if err != nil {
		t.Fatal(err)
	}
	v5Invite, err := NewInteractiveInviteV5(inviter, coreInviteURI, v5TestICE("controlling", "8.8.8.8", 4101))
	if err != nil {
		t.Fatal(err)
	}
	v5InviteURI, err := FormatInteractiveInviteV5URI(v5Invite)
	if err != nil {
		t.Fatal(err)
	}
	wrongGeneration := v6LabPrediction("candidate:pred643 1 UDP 1694498815 8.8.8.8 4102 typ srflx raddr 8.8.8.8 rport 4101", "psm")
	wrongGeneration.OwnerSocketGeneration++
	if _, err := NewInteractiveInviteV6Lab(inviter, v5InviteURI, wrongGeneration); err == nil {
		t.Fatal("laboratory v6 accepted a prediction from another shared-socket generation")
	}
	wrongBase := v6LabPrediction("candidate:pred644 1 UDP 1694498815 8.8.8.8 4102 typ srflx raddr 10.64.1.2 rport 41101", "psm")
	if _, err := NewInteractiveInviteV6Lab(inviter, v5InviteURI, wrongBase); err == nil {
		t.Fatal("laboratory v6 accepted a prediction unrelated to the signed shared UDP candidate")
	}
}

func TestLaboratoryInviteV6BindsPredictionToSignedSrflxRelatedSocketTuple(t *testing.T) {
	parameters := v5TestICE("controlling", "8.8.8.8", 4101)
	parameters.Candidates = []string{
		"candidate:srflx 1 UDP 1694498815 8.8.8.8 42001 typ srflx raddr 10.64.1.2 rport 4101",
	}
	prediction := v6LabPrediction("candidate:pred645 1 UDP 1694498815 8.8.8.9 42002 typ srflx raddr 10.64.1.2 rport 4101", "psm")
	if err := validatePredictionBindingV6Lab(prediction, parameters); err != nil {
		t.Fatalf("prediction was not bound to signed srflx related tuple: %v", err)
	}

	wrongSocket := v6LabPrediction("candidate:pred646 1 UDP 1694498815 8.8.8.9 42002 typ srflx raddr 10.64.1.2 rport 4102", "psm")
	if err := validatePredictionBindingV6Lab(wrongSocket, parameters); err == nil {
		t.Fatal("prediction bound to a different local socket port")
	}
}

func TestLaboratoryInviteV6RejectsUnsafeOrUnboundedPredictions(t *testing.T) {
	for name, value := range map[string]PredictedCandidateV6Lab{
		"wrong provenance": {Provenance: "observed", Model: "psm", Candidate: "candidate:pred1 1 UDP 1694498815 8.8.8.8 43001 typ srflx raddr 10.64.1.2 rport 41101", BasisSHA256: PredictionBasisDigestV6Lab([]int{43000, 43001}), OwnerNetworkGeneration: 1, OwnerSocketGeneration: 1, TTLMillis: 1000},
		"unknown model":    {Provenance: "predicted-unverified", Model: "spray", Candidate: "candidate:pred1 1 UDP 1694498815 8.8.8.8 43001 typ srflx raddr 10.64.1.2 rport 41101", BasisSHA256: PredictionBasisDigestV6Lab([]int{43000, 43001}), OwnerNetworkGeneration: 1, OwnerSocketGeneration: 1, TTLMillis: 1000},
		"outside IX":       {Provenance: "predicted-unverified", Model: "psm", Candidate: "candidate:pred1 1 UDP 1694498815 1.1.1.1 43001 typ srflx raddr 10.64.1.2 rport 41101", BasisSHA256: PredictionBasisDigestV6Lab([]int{43000, 43001}), OwnerNetworkGeneration: 1, OwnerSocketGeneration: 1, TTLMillis: 1000},
		"expired TTL":      {Provenance: "predicted-unverified", Model: "psm", Candidate: "candidate:pred1 1 UDP 1694498815 8.8.8.8 43001 typ srflx raddr 10.64.1.2 rport 41101", BasisSHA256: PredictionBasisDigestV6Lab([]int{43000, 43001}), OwnerNetworkGeneration: 1, OwnerSocketGeneration: 1, TTLMillis: uint32(InteractiveV6LabMaxTTL/time.Millisecond) + 1},
	} {
		t.Run(name, func(t *testing.T) {
			if err := validatePredictionV6Lab(&value); err == nil {
				t.Fatal("unsafe prediction was accepted")
			}
		})
	}
}
