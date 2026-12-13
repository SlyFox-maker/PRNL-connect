package invite

import (
	"fmt"
	"testing"
	"time"
)

func v6Prediction(relatedIP string, relatedPort uint16, mappedIP string, mappedPort uint16, issued time.Time) *PredictedCandidateV6 {
	return v6PredictionModel("n_plus_1", relatedIP, relatedPort, mappedIP, mappedPort, issued)
}

func v6PredictionModel(model, relatedIP string, relatedPort uint16, mappedIP string, mappedPort uint16, issued time.Time) *PredictedCandidateV6 {
	return &PredictedCandidateV6{
		Provenance: "predicted-unverified", Model: model,
		Candidate:          fmt.Sprintf("candidate:predicted 1 UDP 1 %s %d typ srflx raddr %s rport %d", mappedIP, mappedPort, relatedIP, relatedPort),
		BasisSHA256:        PredictionBasisDigestV6([]int{int(mappedPort) - 3, int(mappedPort) - 2, int(mappedPort) - 1, int(mappedPort)}),
		IssuedAtUnixMillis: issued.UnixMilli(), OwnerNetworkGeneration: 9, OwnerSocketGeneration: 2,
		TTLMillis: uint32(InteractiveV6MaxTTL / time.Millisecond),
	}
}

func TestInteractiveV6SignedPredictionRoundTripAndExactTranscriptBinding(t *testing.T) {
	inviter, responder, _, _, coreInvite, coreAccept := v5TestPair(t)
	coreInviteURI, err := FormatInteractiveInviteV4URI(coreInvite)
	if err != nil {
		t.Fatal(err)
	}
	coreInviteV5, err := NewInteractiveInviteV5(inviter, coreInviteURI, v5TestICE("controlling", "8.8.8.8", 4101))
	if err != nil {
		t.Fatal(err)
	}
	coreInviteV5URI, err := FormatInteractiveInviteV5URI(coreInviteV5)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	predictionA := v6Prediction("8.8.8.8", 4101, "9.9.9.9", 5105, now)
	value, err := NewInteractiveInviteV6(inviter, coreInviteV5URI, predictionA)
	if err != nil {
		t.Fatal(err)
	}
	inviteURI, err := FormatInteractiveInviteV6URI(value)
	if err != nil {
		t.Fatal(err)
	}
	parsedInvite, err := ParseInteractiveInviteV6URI(inviteURI)
	if err != nil || parsedInvite.Prediction == nil || InteractiveV6URIType(inviteURI) != "invite" {
		t.Fatalf("v6 Invite round trip failed: prediction=%+v err=%v", parsedInvite.Prediction, err)
	}
	coreAcceptURI, err := FormatInteractiveAcceptV4URI(coreAccept, coreInvite)
	if err != nil {
		t.Fatal(err)
	}
	coreAcceptV5, err := NewInteractiveAcceptV5(responder, coreInviteV5URI, coreAcceptURI, v5TestICE("controlled", "1.1.1.1", 4202))
	if err != nil {
		t.Fatal(err)
	}
	coreAcceptV5URI, err := FormatInteractiveAcceptV5URI(coreAcceptV5, coreInviteV5URI)
	if err != nil {
		t.Fatal(err)
	}
	predictionB := v6PredictionModel("evm", "1.1.1.1", 4202, "9.9.9.10", 6105, now)
	answer, err := NewInteractiveAcceptV6(responder, inviteURI, coreAcceptV5URI, predictionB)
	if err != nil {
		t.Fatal(err)
	}
	acceptURI, err := FormatInteractiveAcceptV6URI(answer, inviteURI)
	if err != nil {
		t.Fatal(err)
	}
	parsedAccept, err := ParseInteractiveAcceptV6URI(acceptURI)
	if err != nil || parsedAccept.Prediction == nil || InteractiveV6URIType(acceptURI) != "accept" {
		t.Fatalf("v6 Accept round trip failed: prediction=%+v err=%v", parsedAccept.Prediction, err)
	}
	if err := VerifyInteractiveAcceptV6Bound(parsedAccept, InteractiveV5Digest(inviteURI), InteractiveV5Digest(coreInviteV5URI), coreInvite.Initiator); err != nil {
		t.Fatalf("v6 Accept did not bind the exact outer and inner Invite: %v", err)
	}
	if err := VerifyInteractiveAcceptV6Bound(parsedAccept, InteractiveV5Digest(inviteURI+"x"), InteractiveV5Digest(coreInviteV5URI), coreInvite.Initiator); err == nil {
		t.Fatal("Accept v6 was not bound to the exact outer Invite")
	}
}

func TestInteractiveV6PredictionIsLowPriorityPublicFreshAndSocketBound(t *testing.T) {
	_, _, _, _, coreInvite, _ := v5TestPair(t)
	coreURI, _ := FormatInteractiveInviteV4URI(coreInvite)
	core, err := NewInteractiveInviteV5(v3FixedKey(0x71), coreURI, v5TestICE("controlling", "8.8.8.8", 4101))
	if err != nil {
		t.Fatal(err)
	}
	coreV5URI, _ := FormatInteractiveInviteV5URI(core)
	now := time.Now()
	for name, prediction := range map[string]*PredictedCandidateV6{
		"valid":            v6Prediction("8.8.8.8", 4101, "9.9.9.9", 5105, now),
		"valid EVM":        v6PredictionModel("evm", "8.8.8.8", 4101, "9.9.9.9", 5105, now),
		"private endpoint": v6Prediction("8.8.8.8", 4101, "10.1.2.3", 5105, now),
		"normal priority": func() *PredictedCandidateV6 {
			p := v6Prediction("8.8.8.8", 4101, "9.9.9.9", 5105, now)
			p.Candidate = "candidate:predicted 1 UDP 100 9.9.9.9 5105 typ srflx raddr 8.8.8.8 rport 4101"
			return p
		}(),
		"other model": func() *PredictedCandidateV6 {
			p := v6Prediction("8.8.8.8", 4101, "9.9.9.9", 5105, now)
			p.Model = "psm"
			return p
		}(),
		"missing generation": func() *PredictedCandidateV6 {
			p := v6Prediction("8.8.8.8", 4101, "9.9.9.9", 5105, now)
			p.OwnerSocketGeneration = 0
			return p
		}(),
	} {
		t.Run(name, func(t *testing.T) {
			_, err := NewInteractiveInviteV6(v3FixedKey(0x71), coreV5URI, prediction)
			if (name == "valid" || name == "valid EVM") && err != nil {
				t.Fatal(err)
			}
			if name != "valid" && name != "valid EVM" && err == nil {
				t.Fatal("invalid prediction metadata was accepted")
			}
		})
	}
	prediction := v6Prediction("8.8.8.8", 4101, "9.9.9.9", 5105, now.Add(-InteractiveV6MaxTTL-time.Second))
	if PredictionFreshV6(prediction, now) {
		t.Fatal("expired prediction remained usable")
	}
	if !PredictionFreshV6(v6Prediction("8.8.8.8", 4101, "9.9.9.9", 5105, now), now.Add(time.Second)) {
		t.Fatal("fresh prediction was rejected")
	}
}

func TestInteractiveV6ExpiredSignedHintParsesButIsNotUsable(t *testing.T) {
	key := v3FixedKey(0x71)
	_, _, _, _, coreInvite, _ := v5TestPair(t)
	coreURI, _ := FormatInteractiveInviteV4URI(coreInvite)
	core, err := NewInteractiveInviteV5(key, coreURI, v5TestICE("controlling", "8.8.8.8", 4101))
	if err != nil {
		t.Fatal(err)
	}
	coreV5URI, _ := FormatInteractiveInviteV5URI(core)
	value, err := NewInteractiveInviteV6(key, coreV5URI, v6Prediction("8.8.8.8", 4101, "9.9.9.9", 5105, time.Now()))
	if err != nil {
		t.Fatal(err)
	}
	value.Prediction.IssuedAtUnixMillis = time.Now().Add(-InteractiveV6MaxTTL - time.Second).UnixMilli()
	value.Signature = nil
	if err := signInteractiveV5(key, interactiveV6InviteDomain, value.payload(), &value.Signature); err != nil {
		t.Fatal(err)
	}
	uri, err := FormatInteractiveInviteV6URI(value)
	if err != nil {
		t.Fatalf("expired hint should not invalidate the wrapped signed v5 Invite: %v", err)
	}
	parsed, err := ParseInteractiveInviteV6URI(uri)
	if err != nil {
		t.Fatal(err)
	}
	if PredictionFreshV6(parsed.Prediction, time.Now()) {
		t.Fatal("expired signed prediction was accepted for use")
	}
}
