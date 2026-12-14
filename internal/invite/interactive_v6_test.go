package invite

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/libp2p/go-libp2p/core/peer"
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

func TestInteractiveV61ParentLifetimeDoesNotRenewShortLivedEvidence(t *testing.T) {
	issued := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	profile := &ConnectivityProfileV61{IssuedAtUnixMillis: issued.UnixMilli(), TTLMillis: uint32(InteractiveV6MaxTTL / time.Millisecond)}
	for _, delay := range []time.Duration{30 * time.Second, 2 * time.Minute, 5 * time.Minute, 15 * time.Minute, 29*time.Minute + 59*time.Second} {
		t.Run(delay.String(), func(t *testing.T) {
			now := issued.Add(delay)
			if !InteractiveV61SessionFresh(profile, now) {
				t.Fatalf("parent Invite was rejected after %s, before its 30-minute expiry", delay)
			}
			if ConnectivityProfileFreshV61(profile, now) {
				t.Fatalf("15-second connectivity profile was artificially refreshed after %s", delay)
			}
			if expiry, ok := InteractiveV61SessionExpiry(profile); !ok || !expiry.Equal(issued.Add(InteractiveV61SessionLifetime)) {
				t.Fatalf("signed parent expiry = %v, valid=%t", expiry, ok)
			}
		})
	}
	if InteractiveV61SessionFresh(profile, issued.Add(InteractiveV61SessionLifetime)) {
		t.Fatal("parent Invite remained valid at the exact 30-minute boundary")
	}
	if InteractiveV61SessionFresh(profile, issued.Add(InteractiveV61SessionLifetime+time.Nanosecond)) {
		t.Fatal("parent Invite remained valid after its 30-minute boundary")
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
		"legacy PSM model": v6PredictionModel("psm", "8.8.8.8", 4101, "9.9.9.9", 5105, now),
		"private endpoint": v6Prediction("8.8.8.8", 4101, "10.1.2.3", 5105, now),
		"normal priority": func() *PredictedCandidateV6 {
			p := v6Prediction("8.8.8.8", 4101, "9.9.9.9", 5105, now)
			p.Candidate = "candidate:predicted 1 UDP 100 9.9.9.9 5105 typ srflx raddr 8.8.8.8 rport 4101"
			return p
		}(),
		"unknown model": func() *PredictedCandidateV6 {
			p := v6Prediction("8.8.8.8", 4101, "9.9.9.9", 5105, now)
			p.Model = "blind_spray"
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

func TestInteractiveV61AllowsProductionPortfolioModelsAndKeepsV60Allowlist(t *testing.T) {
	inviter, _, _, _, coreInvite, _ := v5TestPair(t)
	coreV4URI, err := FormatInteractiveInviteV4URI(coreInvite)
	if err != nil {
		t.Fatal(err)
	}
	coreV5, err := NewInteractiveInviteV5(inviter, coreV4URI, v5TestICE("controlling", "8.8.8.8", 4101))
	if err != nil {
		t.Fatal(err)
	}
	coreURI, err := FormatInteractiveInviteV5URI(coreV5)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	profile := ConnectivityProfileV61{SchemaVersion: connectivityProfileV61SchemaBase, SessionID: coreV5.SessionID,
		TranscriptSHA256: InteractiveV5Digest(coreURI), IssuedAtUnixMillis: now.UnixMilli(),
		TTLMillis: uint32(InteractiveV6MaxTTL / time.Millisecond), OwnerNetworkGeneration: 9, OwnerSocketGeneration: 2,
		Capabilities: []string{"predictive-traversal"}}
	models := []string{"n_plus_1", "evm", "psm", "variable_increment", "adaptive_statistical", "combined"}
	for _, model := range models {
		t.Run(model, func(t *testing.T) {
			prediction := v6PredictionModel(model, "8.8.8.8", 4101, "9.9.9.9", 5105, now)
			if _, err := NewInteractiveInviteV61(inviter, coreURI, []PredictedCandidateV6{*prediction}, profile); err != nil {
				t.Fatalf("registered production strategy was rejected by signed v6.1: %v", err)
			}
			_, legacyErr := NewInteractiveInviteV6(inviter, coreURI, prediction)
			if model == "n_plus_1" || model == "evm" {
				if legacyErr != nil {
					t.Fatalf("v6.0 legacy model %q was rejected: %v", model, legacyErr)
				}
			} else if legacyErr == nil {
				t.Fatalf("v6.0 unexpectedly accepted v6.1 portfolio model %q", model)
			}
		})
	}
}

func TestInteractiveV61SignedProfileAndPredictionPortfolioRoundTrip(t *testing.T) {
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
	predictions := []PredictedCandidateV6{
		*v6PredictionModel("n_plus_1", "8.8.8.8", 4101, "9.9.9.9", 5105, now),
		*v6PredictionModel("evm", "8.8.8.8", 4101, "9.9.9.10", 6105, now),
	}
	profile := ConnectivityProfileV61{SchemaVersion: connectivityProfileV61SchemaBase, SessionID: coreInvite.SessionID,
		TranscriptSHA256: InteractiveV5Digest(coreInviteV5URI), IssuedAtUnixMillis: now.UnixMilli(),
		TTLMillis: uint32(InteractiveV6MaxTTL / time.Millisecond), OwnerNetworkGeneration: 9, OwnerSocketGeneration: 2,
		Capabilities: []string{"coordination-v2", "dcutr", "direct-genesis", "ice-assisted-quic", "predictive-traversal", "relay-v2"}}
	value, err := NewInteractiveInviteV61(inviter, coreInviteV5URI, predictions, profile)
	if err != nil {
		t.Fatal(err)
	}
	inviteURI, err := FormatInteractiveInviteV6URI(value)
	if err != nil {
		t.Fatal(err)
	}
	parsedInvite, err := ParseInteractiveInviteV6URI(inviteURI)
	if err != nil || parsedInvite.Protocol != InteractiveSessionV61ProtocolID || len(parsedInvite.Predictions) != 2 || parsedInvite.Profile == nil {
		t.Fatalf("v6.1 Invite round trip failed: protocol=%q predictions=%d profile=%+v err=%v", parsedInvite.Protocol, len(parsedInvite.Predictions), parsedInvite.Profile, err)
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
	acceptProfile := ConnectivityProfileV61{SchemaVersion: connectivityProfileV61SchemaBase, SessionID: coreInvite.SessionID,
		TranscriptSHA256: InteractiveV5Digest(coreAcceptV5URI), IssuedAtUnixMillis: now.UnixMilli(),
		TTLMillis: uint32(InteractiveV6MaxTTL / time.Millisecond), OwnerNetworkGeneration: 9, OwnerSocketGeneration: 2,
		Capabilities: append([]string(nil), profile.Capabilities...)}
	answer, err := NewInteractiveAcceptV61(responder, inviteURI, coreAcceptV5URI,
		[]PredictedCandidateV6{*v6PredictionModel("psm", "1.1.1.1", 4202, "9.9.9.11", 7105, now)}, acceptProfile)
	if err != nil {
		t.Fatal(err)
	}
	acceptURI, err := FormatInteractiveAcceptV6URI(answer, inviteURI)
	if err != nil {
		t.Fatal(err)
	}
	parsedAccept, err := ParseInteractiveAcceptV6URI(acceptURI)
	if err != nil || parsedAccept.Protocol != InteractiveSessionV61ProtocolID || len(parsedAccept.Predictions) != 1 || parsedAccept.Profile == nil {
		t.Fatalf("v6.1 Accept round trip failed: protocol=%q predictions=%d profile=%+v err=%v", parsedAccept.Protocol, len(parsedAccept.Predictions), parsedAccept.Profile, err)
	}
	if err := VerifyInteractiveAcceptV6Bound(parsedAccept, InteractiveV5Digest(inviteURI), InteractiveV5Digest(coreInviteV5URI), coreInvite.Initiator); err != nil {
		t.Fatalf("v6.1 Accept was not bound to the exact active Invite: %v", err)
	}
	parsedAccept.Profile.Capabilities[0] = "relay-v2"
	if err := VerifyInteractiveAcceptV6(parsedAccept, inviteURI); err == nil {
		t.Fatal("modified signed connectivity profile was accepted")
	}
}

func TestInteractiveV61SignsVersionedWebRTCCandidatesAndBindsPeer(t *testing.T) {
	initer, responderKey, _, _, coreInvite, _ := v5TestPair(t)
	coreInviteURI, err := FormatInteractiveInviteV4URI(coreInvite)
	if err != nil {
		t.Fatal(err)
	}
	coreV5, err := NewInteractiveInviteV5(initer, coreInviteURI, v5TestICE("controlling", "8.8.8.8", 4101))
	if err != nil {
		t.Fatal(err)
	}
	coreV5URI, err := FormatInteractiveInviteV5URI(coreV5)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().Truncate(time.Millisecond)
	id, err := peer.IDFromPrivateKey(initer)
	if err != nil {
		t.Fatal(err)
	}
	candidate := WebRTCDirectCandidateV61{
		Address:    "/ip4/8.8.8.8/udp/5000/webrtc-direct/certhash/uEiAsGPzpiPGQzSlVHRXrUCT5EkTV7YFrV4VZ3hpEKTd_zg/p2p/" + id.String(),
		Provenance: "owned-public-listener", IssuedAtUnixMillis: now.UnixMilli(), TTLMillis: uint32(10 * time.Second / time.Millisecond),
		OwnerNetworkGeneration: 9,
	}
	profile := ConnectivityProfileV61{SchemaVersion: connectivityProfileV61SchemaWebRTC, SessionID: coreV5.SessionID,
		TranscriptSHA256: InteractiveV5Digest(coreV5URI), IssuedAtUnixMillis: now.UnixMilli(),
		TTLMillis: uint32(InteractiveV6MaxTTL / time.Millisecond), OwnerNetworkGeneration: 9, OwnerSocketGeneration: 2,
		Capabilities:           []string{"coordination-v2", "dcutr", "direct-genesis", "ice-assisted-quic", "predictive-traversal", "relay-v2", "webrtc-direct"},
		WebRTCDirectCandidates: []WebRTCDirectCandidateV61{candidate}}
	value, err := NewInteractiveInviteV61(initer, coreV5URI, nil, profile)
	if err != nil {
		t.Fatal(err)
	}
	uri, err := FormatInteractiveInviteV6URI(value)
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := ParseInteractiveInviteV6URI(uri)
	if err != nil || parsed.Profile == nil || parsed.Profile.SchemaVersion != connectivityProfileV61SchemaWebRTC ||
		len(parsed.Profile.WebRTCDirectCandidates) != 1 || parsed.Profile.WebRTCDirectCandidates[0] != candidate {
		t.Fatalf("signed v6.1 WebRTC extension did not round-trip: profile=%+v err=%v", parsed.Profile, err)
	}
	parsed.Profile.WebRTCDirectCandidates[0].Address = strings.Replace(candidate.Address, "8.8.8.8", "9.9.9.9", 1)
	if err := VerifyInteractiveInviteV6(parsed); err == nil {
		t.Fatal("modified signed WebRTC endpoint was accepted")
	}

	wrongOwner := candidate
	otherID, err := peer.IDFromPrivateKey(responderKey)
	if err != nil {
		t.Fatal(err)
	}
	wrongOwner.Address = strings.Replace(candidate.Address, id.String(), otherID.String(), 1)
	profile.WebRTCDirectCandidates = []WebRTCDirectCandidateV61{wrongOwner}
	if _, err := NewInteractiveInviteV61(initer, coreV5URI, nil, profile); err == nil {
		t.Fatal("WebRTC endpoint bound to another Peer ID was accepted")
	}
}

func TestInteractiveV61RejectsUnmarkedPrivateWebRTCCandidate(t *testing.T) {
	initer, _, _, _, coreInvite, _ := v5TestPair(t)
	coreInviteV4, _ := FormatInteractiveInviteV4URI(coreInvite)
	coreV5, err := NewInteractiveInviteV5(initer, coreInviteV4, v5TestICE("controlling", "8.8.8.8", 4101))
	if err != nil {
		t.Fatal(err)
	}
	coreV5URI, _ := FormatInteractiveInviteV5URI(coreV5)
	id, _ := peer.IDFromPrivateKey(initer)
	now := time.Now().Truncate(time.Millisecond)
	profile := ConnectivityProfileV61{SchemaVersion: connectivityProfileV61SchemaWebRTC, SessionID: coreV5.SessionID,
		TranscriptSHA256: InteractiveV5Digest(coreV5URI), IssuedAtUnixMillis: now.UnixMilli(), TTLMillis: uint32(time.Second / time.Millisecond),
		OwnerNetworkGeneration: 1, Capabilities: []string{"webrtc-direct"},
		WebRTCDirectCandidates: []WebRTCDirectCandidateV61{{Address: "/ip4/192.168.1.10/udp/5000/webrtc-direct/certhash/uEiAsGPzpiPGQzSlVHRXrUCT5EkTV7YFrV4VZ3hpEKTd_zg/p2p/" + id.String(),
			Provenance: "owned-public-listener", IssuedAtUnixMillis: now.UnixMilli(), TTLMillis: uint32(time.Second / time.Millisecond), OwnerNetworkGeneration: 1}}}
	if _, err := NewInteractiveInviteV61(initer, coreV5URI, nil, profile); err == nil {
		t.Fatal("unmarked private WebRTC endpoint was accepted")
	}
}

func TestInteractiveV61RejectsDuplicateOrOversizedPredictionPortfolio(t *testing.T) {
	inviter, _, _, _, coreInvite, _ := v5TestPair(t)
	coreInviteV4, _ := FormatInteractiveInviteV4URI(coreInvite)
	coreInviteV5, err := NewInteractiveInviteV5(inviter, coreInviteV4, v5TestICE("controlling", "8.8.8.8", 4101))
	if err != nil {
		t.Fatal(err)
	}
	coreURI, _ := FormatInteractiveInviteV5URI(coreInviteV5)
	now := time.Now()
	profile := ConnectivityProfileV61{SchemaVersion: connectivityProfileV61SchemaBase, SessionID: coreInvite.SessionID,
		TranscriptSHA256: InteractiveV5Digest(coreURI), IssuedAtUnixMillis: now.UnixMilli(),
		TTLMillis: uint32(InteractiveV6MaxTTL / time.Millisecond), OwnerNetworkGeneration: 9, OwnerSocketGeneration: 2,
		Capabilities: []string{"ice-assisted-quic"}}
	duplicate := []PredictedCandidateV6{
		*v6PredictionModel("n_plus_1", "8.8.8.8", 4101, "9.9.9.9", 5105, now),
		*v6PredictionModel("evm", "8.8.8.8", 4101, "9.9.9.9", 5105, now),
	}
	if _, err := NewInteractiveInviteV61(inviter, coreURI, duplicate, profile); err == nil {
		t.Fatal("duplicate predicted endpoint was accepted")
	}
	tooMany := make([]PredictedCandidateV6, InteractiveV6MaxPredictions+1)
	for index := range tooMany {
		port := 5100 + index
		tooMany[index] = *v6PredictionModel("n_plus_1", "8.8.8.8", 4101, "9.9.9.9", uint16(port), now)
	}
	if _, err := NewInteractiveInviteV61(inviter, coreURI, tooMany, profile); err == nil {
		t.Fatal("portfolio beyond the shared candidate budget was accepted")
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
