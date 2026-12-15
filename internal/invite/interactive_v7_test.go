package invite

import (
	"encoding/base64"
	"errors"
	"fmt"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/libp2p/go-libp2p/core/peer"
	ma "github.com/multiformats/go-multiaddr"
	ice "github.com/pion/ice/v4"
)

func v7TestProfile(sessionID, transcript string, now time.Time) ConnectivityProfileV61 {
	capabilities := []string{
		"automatic-port-mapping", "coordination-v2", "dcutr", "direct-genesis", "distributed-stun", "external-stun",
		"ice-assisted-quic", "ipv4", "ipv6", "nat-self-discovery", "peer-assisted-coordination", "predictive-traversal",
		"predictor-adaptive-statistical", "predictor-combined-portfolio", "predictor-evm", "predictor-n-plus-one",
		"predictor-psm", "predictor-variable-increment", "quic", "recovery", "relay-v2", "tcp", "webrtc-direct", "wss", "wss-coordinator-underlay",
	}
	return ConnectivityProfileV61{SchemaVersion: connectivityProfileV61SchemaBase, SessionID: sessionID,
		TranscriptSHA256: transcript, IssuedAtUnixMillis: now.UnixMilli(), TTLMillis: uint32(InteractiveV6MaxTTL / time.Millisecond),
		OwnerNetworkGeneration: 9, OwnerSocketGeneration: 2,
		Capabilities: capabilities, EnabledCapabilities: append([]string(nil), capabilities...)}
}

func v7ProfileForPredictions(profile ConnectivityProfileV61, predictions []PredictedCandidateV6) ConnectivityProfileV61 {
	for _, prediction := range predictions {
		if capability, ok := PredictionCapabilityV7(prediction.Model); ok {
			profile.AvailableCapabilities = append(profile.AvailableCapabilities, capability, "predictive-traversal")
		}
	}
	sort.Strings(profile.AvailableCapabilities)
	profile.AvailableCapabilities = compactStrings(profile.AvailableCapabilities)
	return profile
}

func compactStrings(values []string) []string {
	if len(values) < 2 {
		return values
	}
	out := values[:1]
	for _, value := range values[1:] {
		if value != out[len(out)-1] {
			out = append(out, value)
		}
	}
	return out
}

func v7TestFreshState(state InteractiveCandidateStateV3) InteractiveCandidateStateV3 {
	for index := range state.Candidates {
		state.Candidates[index].FreshnessTTLMillis = uint32(InteractiveV6MaxTTL / time.Millisecond)
	}
	return state
}

func TestInteractiveV7CompactInviteAcceptRoundTripAndTranscriptBinding(t *testing.T) {
	keyA, keyB, _, _, coreInvite, coreAccept := v5TestPair(t)
	coreInvite.State, coreAccept.State = v7TestFreshState(coreInvite.State), v7TestFreshState(coreAccept.State)
	wireCore, err := v7EncodeInviteCore(coreInvite)
	if err != nil {
		t.Fatal(err)
	}
	decodedCore, err := v7DecodeInviteCore(wireCore)
	if err != nil {
		t.Fatal(err)
	}
	beforeURI, err := FormatInteractiveInviteV4URI(coreInvite)
	if err != nil {
		t.Fatal(err)
	}
	afterURI, err := FormatInteractiveInviteV4URI(decodedCore)
	if err != nil {
		t.Fatal(err)
	}
	if beforeURI != afterURI {
		t.Fatalf("v4 reconstruction changed signed transcript: before=%d after=%d", len(beforeURI), len(afterURI))
	}
	now := time.Now().UTC().Truncate(time.Millisecond)
	inviteValue, err := NewInteractiveInviteV7(keyA, coreInvite, now, v5TestICE("controlling", "8.8.8.8", 4101), nil,
		v7TestProfile(coreInvite.SessionID, "", now))
	if err != nil {
		t.Fatal(err)
	}
	inviteURI, err := FormatInteractiveInviteV7URI(inviteValue)
	if err != nil {
		t.Fatal(err)
	}
	parsedInvite, err := ParseInteractiveInviteV7URI(inviteURI)
	if err != nil {
		t.Fatal(err)
	}
	if parsedInvite.Core.Initiator != coreInvite.Initiator || parsedInvite.Core.State.Candidates[0].Multiaddr != coreInvite.State.Candidates[0].Multiaddr {
		t.Fatal("compact v7 Invite did not reconstruct the signed v4 identity/candidate core")
	}
	if got := parsedInvite.Core.State.Candidates[0].FreshnessTTLMillis; got != uint32(InteractiveV6MaxTTL/time.Millisecond) {
		t.Fatalf("signed per-candidate TTL = %dms, want %dms", got, InteractiveV6MaxTTL.Milliseconds())
	}
	tamperedCandidate := parsedInvite
	tamperedCandidate.Core.State.Candidates = append([]InteractiveCandidateV3(nil), parsedInvite.Core.State.Candidates...)
	tamperedCandidate.Core.State.Candidates[0].FreshnessTTLMillis--
	if err := VerifyInteractiveInviteV7(tamperedCandidate); err == nil {
		t.Fatal("a modified per-candidate freshness claim was accepted")
	}
	acceptValue, err := NewInteractiveAcceptV7(keyB, inviteURI, coreAccept, now, v5TestICE("controlled", "1.1.1.1", 4202), nil,
		v7TestProfile(coreInvite.SessionID, "", now))
	if err != nil {
		t.Fatal(err)
	}
	acceptURI, err := FormatInteractiveAcceptV7URI(acceptValue, inviteURI)
	if err != nil {
		t.Fatal(err)
	}
	parsedAccept, err := ParseInteractiveAcceptV7URI(acceptURI, inviteURI)
	if err != nil {
		t.Fatal(err)
	}
	if parsedAccept.Core.Responder != coreAccept.Responder || !parsedAccept.Core.Consent {
		t.Fatal("compact v7 Accept did not preserve responder identity and explicit consent")
	}
	if _, err := ParseInteractiveAcceptV7URI(acceptURI, inviteURI+"x"); err == nil {
		t.Fatal("Accept was accepted against a different exact Invite URI")
	}
	parsedInvite.Profile.Capabilities[0] = "relay-v2"
	if err := VerifyInteractiveInviteV7(parsedInvite); err == nil {
		t.Fatal("tampered v7 profile was accepted")
	}
}

func TestInteractiveV7CapabilityPortfolioSemanticRoundTrip(t *testing.T) {
	key, _, idA, _, coreInvite, _ := v5TestPair(t)
	coreInvite.State = v7TestFreshState(coreInvite.State)
	now := time.Now().UTC().Truncate(time.Millisecond)
	coordinators := v7SizeCoordinators(t, idA, coreInvite.SessionID, 1, 1, now)
	coreInvite, err := NewInteractiveInviteV4(key, coreInvite.SessionID, coreInvite.InitiatorChallenge, coreInvite.State, coordinators)
	if err != nil {
		t.Fatal(err)
	}
	profile := v7TestProfile(coreInvite.SessionID, "", now)
	profile.Capabilities = []string{
		"automatic-port-mapping", "coordination-v2", "dcutr", "direct-genesis", "distributed-stun",
		"external-stun", "ice-assisted-quic", "ipv4", "ipv6", "nat-self-discovery",
		"peer-assisted-coordination", "predictive-traversal", "predictor-adaptive-statistical", "predictor-combined-portfolio",
		"predictor-evm", "predictor-n-plus-one", "predictor-psm", "predictor-variable-increment",
		"quic", "recovery", "relay-v2", "tcp", "webrtc-direct", "wss", "wss-coordinator-underlay",
	}
	profile.EnabledCapabilities = append([]string(nil), profile.Capabilities...)
	profile.AvailableCapabilities = []string{"coordination-v2", "direct-genesis", "ice-assisted-quic", "peer-assisted-coordination",
		"predictive-traversal", "predictor-evm", "predictor-n-plus-one", "predictor-psm", "predictor-variable-increment",
		"quic", "tcp", "wss-coordinator-underlay"}
	sort.Strings(profile.Capabilities)
	sort.Strings(profile.EnabledCapabilities)
	sort.Strings(profile.AvailableCapabilities)
	iceParams := v5TestICE("controlling", "8.8.8.8", 4101)
	predictions := v7SizePredictions(t, iceParams, InteractiveV6MaxPredictions, now, 12)
	value, err := NewInteractiveInviteV7(key, coreInvite, now, iceParams, predictions, profile)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := FormatInteractiveInviteV7URI(value)
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := ParseInteractiveInviteV7URI(raw)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(parsed.Profile.Capabilities, profile.Capabilities) ||
		!reflect.DeepEqual(parsed.Profile.EnabledCapabilities, profile.EnabledCapabilities) ||
		!reflect.DeepEqual(parsed.Profile.AvailableCapabilities, profile.AvailableCapabilities) {
		t.Fatalf("compact v7 capability portfolio changed semantically: got supported=%v enabled=%v available=%v",
			parsed.Profile.Capabilities, parsed.Profile.EnabledCapabilities, parsed.Profile.AvailableCapabilities)
	}
	if !reflect.DeepEqual(parsed.Predictions, predictions) {
		t.Fatalf("compact v7 predictor portfolio changed semantically: got=%+v want=%+v", parsed.Predictions, predictions)
	}
	if !containsString(parsed.Profile.Capabilities, "webrtc-direct") || len(parsed.Profile.WebRTCDirectCandidates) != 0 {
		t.Fatal("a supported WebRTC Direct mechanism was dropped when this snapshot had no current candidate")
	}
	invalid := parsed
	invalid.Profile.AvailableCapabilities = append(invalid.Profile.AvailableCapabilities, "automatic-port-mapping")
	sort.Strings(invalid.Profile.AvailableCapabilities)
	if err := VerifyInteractiveInviteV7(invalid); err == nil {
		t.Fatal("an available mechanism absent from enabled capabilities was accepted")
	}
	invalid = parsed
	invalid.Profile.AvailableCapabilities = append(invalid.Profile.AvailableCapabilities, "predictor-combined-portfolio")
	sort.Strings(invalid.Profile.AvailableCapabilities)
	if err := VerifyInteractiveInviteV7(invalid); err == nil {
		t.Fatal("a predictor was marked available without a signed candidate from that model")
	}
}

func TestInteractiveV7CoordinatorFreshnessIsCoordinatorSignedAndAgesConservatively(t *testing.T) {
	_, _, idA, _, coreInvite, _ := v5TestPair(t)
	issued := time.Now().UTC().Truncate(time.Millisecond)
	entries := v7SizeCoordinators(t, idA, coreInvite.SessionID, 1, 1, issued)
	entry := entries[0]
	if entry.FreshnessV7 == nil {
		t.Fatal("fixture did not include coordinator-signed freshness")
	}
	profileIssued := issued.Add(time.Second)
	remaining, err := InteractiveCoordinatorFreshnessRemainingV7(*entry.FreshnessV7, entry, profileIssued)
	if err != nil {
		t.Fatal(err)
	}
	if got := remaining[entry.Candidates[0].ObservationID]; got == 0 || got > uint32(14*time.Second/time.Millisecond) {
		t.Fatalf("coordinator TTL was not reduced at profile issue: %d ms", got)
	}
	entry.Candidates[0].FreshnessTTLMillis = remaining[entry.Candidates[0].ObservationID]
	atNow, err := InteractiveCoordinatorFreshnessAtV7(*entry.FreshnessV7, entry, profileIssued, issued.Add(3*time.Second))
	if err != nil {
		t.Fatal(err)
	}
	if got := atNow[entry.Candidates[0].ObservationID]; got == 0 || got > uint32(12*time.Second/time.Millisecond) {
		t.Fatalf("coordinator and snapshot age did not both bound current TTL: %d ms", got)
	}
	profile := v7TestProfile(entry.SessionID, "", profileIssued)
	profile.AvailableCapabilities = []string{"coordination-v2", "peer-assisted-coordination", "wss-coordinator-underlay"}
	if err := validateV7CoordinatorCapabilities(&profile, []InteractiveCoordinatorEntryV4{entry}, profileIssued); err != nil {
		t.Fatalf("valid coordinator-signed candidate set was rejected: %v", err)
	}

	withoutAttestation := entry
	withoutAttestation.FreshnessV7 = nil
	if err := validateV7CoordinatorCapabilities(&profile, []InteractiveCoordinatorEntryV4{withoutAttestation}, profileIssued); err == nil {
		t.Fatal("v7 available coordinator capability accepted positive unsigned freshness")
	}

	tampered := *entry.FreshnessV7
	tampered.Signature = append([]byte(nil), tampered.Signature...)
	tampered.Signature[0] ^= 0x80
	if err := VerifyInteractiveCoordinatorFreshnessV7(tampered, entry, mustPeerID(t, entry.Coordinator), idA, entry.SessionID); err == nil {
		t.Fatal("tampered coordinator freshness signature was accepted")
	}
}

func TestInteractiveV61CapabilityBoundsAndVocabularyRemainUnchanged(t *testing.T) {
	if err := validateCapabilitySetV7([]string{"wss-coordinator-underlay"}, nil, nil, InteractiveV6MaxCapabilities, false); err == nil {
		t.Fatal("v6.1 accepted a capability introduced for the v7 profile")
	}
	if err := validateCapabilitySetV7([]string{"ipv4"}, nil, nil, InteractiveV6MaxCapabilities, false); err == nil {
		t.Fatal("v6.1 accepted an expanded v7 capability vocabulary")
	}
	if err := validateCapabilitySetV7([]string{
		"coordination-v2", "dcutr", "direct-genesis", "ice-assisted-quic", "predictive-traversal", "relay-v2",
		"ipv4", "ipv6", "tcp", "quic", "wss", "webrtc-direct", "external-stun",
	}, nil, nil, InteractiveV6MaxCapabilities, false); err == nil {
		t.Fatal("v6.1 capability limit changed while extending the v7 profile")
	}
	if err := validateCapabilitySetV7([]string{"wss-coordinator-underlay"}, nil, nil, InteractiveV7MaxCapabilities, true); err != nil {
		t.Fatalf("v7 rejected its signed coordinator-underlay capability: %v", err)
	}
}

func TestInteractiveV7AcceptSigningUsesWebRTCSnapshotIssueTime(t *testing.T) {
	keyA, keyB, _, responderID, coreInvite, coreAccept := v5TestPair(t)
	coreInvite.State = v7TestFreshState(coreInvite.State)
	coreAccept.State = v7TestFreshState(coreAccept.State)
	inviteIssued := time.Now().UTC().Truncate(time.Millisecond)
	inviteValue, err := NewInteractiveInviteV7(keyA, coreInvite, inviteIssued,
		v5TestICE("controlling", "8.8.8.8", 4101), nil,
		v7TestProfile(coreInvite.SessionID, "", inviteIssued))
	if err != nil {
		t.Fatal(err)
	}
	inviteURI, err := FormatInteractiveInviteV7URI(inviteValue)
	if err != nil {
		t.Fatal(err)
	}

	// Model candidate collection completing after the Accept lifecycle began.
	// Production records WebRTC freshness when collecting the profile, so the
	// signed outer timestamp must use that same instant.
	snapshotIssued := inviteIssued.Add(time.Second)
	profile := v7TestProfile(coreAccept.SessionID, "", snapshotIssued)
	profile.SchemaVersion = connectivityProfileV61SchemaWebRTC
	profile.WebRTCDirectCandidates = v7SizeWebRTCProfile(t, responderID, snapshotIssued, 1)
	iceParameters := v5TestICE("controlled", "1.1.1.1", 4202)

	if _, err := NewInteractiveAcceptV7(keyB, inviteURI, coreAccept, inviteIssued,
		iceParameters, nil, profile); err == nil || !strings.Contains(err.Error(), "candidate freshness or generation") {
		t.Fatalf("Accept signed an observation snapshot with an earlier lifecycle-start timestamp: %v", err)
	}

	issued := time.UnixMilli(profile.IssuedAtUnixMillis)
	accept, err := NewInteractiveAcceptV7(keyB, inviteURI, coreAccept, issued, iceParameters, nil, profile)
	if err != nil {
		t.Fatalf("Accept rejected a WebRTC snapshot signed at its observation issue time: %v", err)
	}
	if accept.IssuedAtUnixMillis != profile.WebRTCDirectCandidates[0].IssuedAtUnixMillis {
		t.Fatal("signed Accept outer time diverged from its WebRTC candidate observation time")
	}
	acceptURI, err := FormatInteractiveAcceptV7URI(accept, inviteURI)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ParseInteractiveAcceptV7URI(acceptURI, inviteURI); err != nil {
		t.Fatalf("freshly signed delayed Accept did not round trip: %v", err)
	}
}

func TestInteractiveV7RejectsMalformedAndNoncanonicalMessages(t *testing.T) {
	keyA, _, _, _, coreInvite, _ := v5TestPair(t)
	coreInvite.State = v7TestFreshState(coreInvite.State)
	now := time.Now().UTC().Truncate(time.Millisecond)
	value, err := NewInteractiveInviteV7(keyA, coreInvite, now, v5TestICE("controlling", "8.8.8.8", 4101), nil,
		v7TestProfile(coreInvite.SessionID, "", now))
	if err != nil {
		t.Fatal(err)
	}
	uri, err := FormatInteractiveInviteV7URI(value)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ParseInteractiveInviteV7URI(uri + "="); err == nil {
		t.Fatal("noncanonical base64url was accepted")
	}
	if _, err := ParseInteractiveInviteV7URI(strings.Replace(uri, "/invite/", "/accept/", 1)); err == nil {
		t.Fatal("wrong v7 message kind was accepted")
	}
	if _, err := ParseInteractiveInviteV7URI("prnlconnect://session/v7/invite/" + base64.RawURLEncoding.EncodeToString([]byte{0x9f, 0xff, 0xff})); err == nil {
		t.Fatal("malformed/indefinite CBOR was accepted")
	}
}

func TestInteractiveV7CompactCoordinatorPreservesSignedWSSUnderlay(t *testing.T) {
	keyA, _, idA, _, coreInvite, _ := v5TestPair(t)
	coordinatorKey := v3FixedKey(0x63)
	coordinatorID, err := peer.IDFromPrivateKey(coordinatorKey)
	if err != nil {
		t.Fatal(err)
	}
	candidate := InteractiveCandidateV3{ObservationID: "101112131415161718191a1b1c1d1e1f",
		Multiaddr: "/ip4/9.9.9.9/tcp/443/tls/sni/relay.example.test/ws/p2p/" + coordinatorID.String(),
		Transport: "wss", Family: "ipv4", Source: "listener", Claim: "observed-unverified", NetworkGeneration: 9}
	coordinator, err := NewInteractiveCoordinatorEntryV4(coordinatorKey, idA.String(), coreInvite.SessionID,
		"303132333435363738393a3b3c3d3e3f", "404142434445464748494a4b4c4d4e4f505152535455565758595a5b5c5d5e5f",
		15*time.Minute, 9, []string{"connection-coordination-v2"}, []InteractiveCandidateV3{candidate})
	if err != nil {
		t.Fatal(err)
	}
	coreInvite, err = NewInteractiveInviteV4(keyA, coreInvite.SessionID, coreInvite.InitiatorChallenge,
		v7TestFreshState(coreInvite.State), []InteractiveCoordinatorEntryV4{coordinator})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Millisecond)
	value, err := NewInteractiveInviteV7(keyA, coreInvite, now, InteractiveICEParametersV5{}, nil,
		v7TestProfile(coreInvite.SessionID, "", now))
	if err != nil {
		t.Fatal(err)
	}
	uri, err := FormatInteractiveInviteV7URI(value)
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := ParseInteractiveInviteV7URI(uri)
	if err != nil {
		t.Fatalf("compact v7 coordinator WSS underlay did not round trip: %v", err)
	}
	if len(parsed.Core.Coordinators) != 1 || parsed.Core.Coordinators[0].Candidates[0].Transport != "wss" ||
		parsed.Core.Coordinators[0].Candidates[0].Multiaddr != candidate.Multiaddr {
		t.Fatalf("v7 compact encoding changed the signed coordinator WSS underlay: %+v", parsed.Core.Coordinators)
	}
}

func TestInteractiveV7CandidateRevisionAndReadinessAreTranscriptBound(t *testing.T) {
	keyA, keyB, idA, idB, coreInvite, coreAccept := v5TestPair(t)
	coreInvite.State, coreAccept.State = v7TestFreshState(coreInvite.State), v7TestFreshState(coreAccept.State)
	now := time.Now().UTC().Truncate(time.Millisecond)
	inviteValue, err := NewInteractiveInviteV7(keyA, coreInvite, now,
		v5TestICE("controlling", "8.8.8.8", 4101), nil, v7TestProfile(coreInvite.SessionID, "", now))
	if err != nil {
		t.Fatal(err)
	}
	inviteURI, err := FormatInteractiveInviteV7URI(inviteValue)
	if err != nil {
		t.Fatal(err)
	}
	acceptValue, err := NewInteractiveAcceptV7(keyB, inviteURI, coreAccept, now,
		v5TestICE("controlled", "1.1.1.1", 4202), nil, v7TestProfile(coreInvite.SessionID, "", now))
	if err != nil {
		t.Fatal(err)
	}
	acceptURI, err := FormatInteractiveAcceptV7URI(acceptValue, inviteURI)
	if err != nil {
		t.Fatal(err)
	}

	updatedStateA := coreInvite.State
	updatedStateA.Revision++
	revision, err := NewInteractiveCandidateRevisionV7(keyA, inviteURI, acceptURI, 1, updatedStateA,
		v5TestICE("controlling", "8.8.8.8", 4101), nil, v7TestProfile(coreInvite.SessionID, "", now), now)
	if err != nil {
		t.Fatal(err)
	}
	updateURI, err := FormatInteractiveCandidateRevisionV7URI(revision, inviteURI, acceptURI)
	if err != nil {
		t.Fatal(err)
	}
	parsedRevision, err := ParseInteractiveCandidateRevisionV7URI(updateURI, inviteURI, acceptURI, idB, 0)
	if err != nil || parsedRevision.Revision != 1 {
		t.Fatalf("valid candidate revision did not parse: revision=%d err=%v", parsedRevision.Revision, err)
	}
	if _, err := ParseInteractiveCandidateRevisionV7URI(updateURI, inviteURI, acceptURI, idB, 1); err == nil {
		t.Fatal("duplicate candidate revision was accepted")
	}
	if _, err := ParseInteractiveCandidateRevisionV7URI(updateURI, inviteURI, acceptURI, idA, 0); err == nil {
		t.Fatal("candidate revision for a different recipient was accepted")
	}

	updatedStateB := coreAccept.State
	updatedStateB.Revision++
	ready, err := NewInteractiveReadinessV7(keyB, inviteURI, acceptURI, updateURI, updatedStateB,
		v5TestICE("controlled", "1.1.1.1", 4202), nil, v7TestProfile(coreInvite.SessionID, "", now), now)
	if err != nil {
		t.Fatal(err)
	}
	readyURI, err := FormatInteractiveReadinessV7URI(ready, inviteURI, acceptURI, updateURI)
	if err != nil {
		t.Fatal(err)
	}
	parsedReady, err := ParseInteractiveReadinessV7URI(readyURI, inviteURI, acceptURI, updateURI, idA)
	if err != nil || parsedReady.UpdateDigest != digestString([]byte(updateURI)) {
		t.Fatalf("valid readiness did not bind the exact update: %v", err)
	}
	for _, item := range []struct {
		name    string
		profile ConnectivityProfileV61
	}{
		{name: "Invite", profile: inviteValue.Profile},
		{name: "Accept", profile: acceptValue.Profile},
		{name: "candidate revision", profile: parsedRevision.Profile},
		{name: "responder readiness", profile: parsedReady.Profile},
	} {
		if item.profile.SessionID != coreInvite.SessionID ||
			!reflect.DeepEqual(item.profile.Capabilities, inviteValue.Profile.Capabilities) ||
			!reflect.DeepEqual(item.profile.EnabledCapabilities, inviteValue.Profile.EnabledCapabilities) {
			t.Fatalf("%s did not preserve its signer's symmetric v7 capability profile: %+v", item.name, item.profile)
		}
	}
	readyAck, err := NewInteractiveReadinessAckV7(keyA, inviteURI, acceptURI, updateURI, readyURI)
	if err != nil {
		t.Fatal(err)
	}
	readyAckURI, err := FormatInteractiveReadinessAckV7URI(readyAck, inviteURI, acceptURI, updateURI, readyURI)
	if err != nil {
		t.Fatal(err)
	}
	parsedAck, err := ParseInteractiveReadinessAckV7URI(readyAckURI, inviteURI, acceptURI, updateURI, readyURI, idB)
	if err != nil || parsedAck.Stage != "initiator-ready-ack" || parsedAck.ReadyDigest != digestString([]byte(readyURI)) {
		t.Fatalf("valid readiness acknowledgement did not bind the exact offer: %v", err)
	}
	if _, err := ParseInteractiveReadinessAckV7URI(readyAckURI, inviteURI, acceptURI, updateURI, readyURI+"x", idB); err == nil {
		t.Fatal("readiness acknowledgement was accepted for a different offer")
	}

	otherUpdate := updateURI + "x"
	if _, err := ParseInteractiveReadinessV7URI(readyURI, inviteURI, acceptURI, otherUpdate, idA); err == nil {
		t.Fatal("readiness was accepted for a different exact update")
	}
	if _, err := ParseInteractiveReadinessV7URI(readyURI, inviteURI, acceptURI, updateURI, idB); err == nil {
		t.Fatal("readiness was accepted by a different recipient")
	}
	parsedReady.Challenge = strings.Repeat("0", 64)
	if err := VerifyInteractiveReadinessV7(parsedReady, inviteURI, acceptURI, updateURI, idA); err == nil {
		t.Fatal("tampered readiness challenge was accepted")
	}
}

func TestInteractiveV7ParentLifetimeDoesNotDependOnRemoteWallClock(t *testing.T) {
	key, _, _, _, coreInvite, _ := v5TestPair(t)
	coreInvite.State = v7TestFreshState(coreInvite.State)
	issued := time.Date(2036, 1, 2, 3, 4, 5, 0, time.UTC)
	value, err := NewInteractiveInviteV7(key, coreInvite, issued, v5TestICE("controlling", "8.8.8.8", 4101), nil,
		v7TestProfile(coreInvite.SessionID, "", issued))
	if err != nil {
		t.Fatal(err)
	}
	uri, err := FormatInteractiveInviteV7URI(value)
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := ParseInteractiveInviteV7URI(uri)
	if err != nil {
		t.Fatalf("a valid signed Invite could not be parsed under an unrelated receiver clock: %v", err)
	}
	if parsed.ParentTTLMillis != uint32(InteractiveV7ParentLifetime/time.Millisecond) {
		t.Fatalf("parent lifetime = %dms, want %dms", parsed.ParentTTLMillis, InteractiveV7ParentLifetime.Milliseconds())
	}
	if parsed.ParentTTLMillis != uint32((90*time.Minute)/time.Millisecond) ||
		parsed.Profile.TTLMillis != uint32(InteractiveV7MaxSnapshotTTL/time.Millisecond) ||
		InteractiveV7MaxSnapshotTTL != 30*time.Minute || InteractiveV7ConnectWindow != 120*time.Second {
		t.Fatalf("v7 parent, snapshot, or active window limits changed unexpectedly: parent=%s snapshot=%s connect=%s",
			time.Duration(parsed.ParentTTLMillis)*time.Millisecond, time.Duration(parsed.Profile.TTLMillis)*time.Millisecond, InteractiveV7ConnectWindow)
	}
}

func TestInteractiveV7ParentRemainingHonorsSignedExpiryAndClockResilience(t *testing.T) {
	issued := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
	ttl := uint32(InteractiveV7ParentLifetime / time.Millisecond)
	for _, test := range []struct {
		name      string
		now       time.Time
		want      time.Duration
		wantError error
	}{
		{name: "fresh", now: issued, want: InteractiveV7ParentLifetime},
		{name: "delayed 30 minutes", now: issued.Add(30 * time.Minute), want: 60 * time.Minute},
		{name: "delayed 60 minutes", now: issued.Add(60 * time.Minute), want: 30 * time.Minute},
		{name: "delayed 89 minutes 59 seconds", now: issued.Add(89*time.Minute + 59*time.Second), want: time.Second},
		{name: "near expiry", now: issued.Add(InteractiveV7ParentLifetime - time.Second), want: time.Second},
		{name: "expired", now: issued.Add(InteractiveV7ParentLifetime), wantError: ErrSessionExpired},
		{name: "expired after 90 minutes", now: issued.Add(InteractiveV7ParentLifetime + time.Second), wantError: ErrSessionExpired},
		{name: "clock behind beyond tolerance", now: issued.Add(-5 * time.Minute), wantError: ErrIssuedInFuture},
		{name: "clock ahead shortens validity", now: issued.Add(5 * time.Minute), want: 85 * time.Minute},
	} {
		t.Run(test.name, func(t *testing.T) {
			got, err := InteractiveV7ParentRemaining(issued.UnixMilli(), ttl, test.now)
			if test.wantError != nil {
				if !errors.Is(err, test.wantError) {
					t.Fatalf("error = %v, want %v", err, test.wantError)
				}
				return
			}
			if err != nil || got != test.want {
				t.Fatalf("remaining = %s, error=%v; want %s", got, err, test.want)
			}
		})
	}
}

type v7SizeFixture struct {
	name             string
	candidateCount   int
	dualStack        bool
	iceCount         int
	predictionCount  int
	webRTCCount      int
	coordinatorCount int
	coordCandidates  int
}

func v7SizeCandidates(t *testing.T, owner peer.ID, count int, dualStack bool, seed int) InteractiveCandidateStateV3 {
	t.Helper()
	state := InteractiveCandidateStateV3{PeerID: owner.String(), NetworkID: InteractiveNetworkID, AppVersion: "0.5.17.5.2",
		Roles: []string{"peer"}, Protocols: []string{"/pornaul/control/1.0.0"}, Transports: []string{"libp2p-tcp"},
		Capabilities: []string{"control"}, ProxyProtocols: []string{}, Revision: 7, NetworkGeneration: 9,
		Candidates: make([]InteractiveCandidateV3, 0, count)}
	for i := 0; i < count; i++ {
		ipv6 := dualStack && i%2 == 1
		transport := "quic-v1"
		if dualStack && i%4 >= 2 {
			transport = "tcp"
		}
		port := 4100 + seed*100 + i
		ip, family, protocol := fmt.Sprintf("8.8.%d.%d", seed+1, i+1), "ipv4", "ip4"
		if seed == 2 {
			ip = fmt.Sprintf("1.1.%d.%d", seed+1, i+1)
		}
		if ipv6 {
			ip, family, protocol = fmt.Sprintf("2001:4860:4860::%x", seed*100+i+1), "ipv6", "ip6"
		}
		address := fmt.Sprintf("/%s/%s", protocol, ip)
		if transport == "tcp" {
			address += fmt.Sprintf("/tcp/%d", port)
		} else {
			address += fmt.Sprintf("/udp/%d/quic-v1", port)
		}
		address += "/p2p/" + owner.String()
		state.Candidates = append(state.Candidates, InteractiveCandidateV3{
			ObservationID: fmt.Sprintf("%032x", i+1), Multiaddr: address, Transport: transport, Family: family,
			Source: "listener", Claim: "observed-unverified", NetworkGeneration: 9, SocketGeneration: 2,
		})
	}
	return state
}

func v7SizeICE(t *testing.T, state InteractiveCandidateStateV3, role string, count int) InteractiveICEParametersV5 {
	t.Helper()
	if count == 0 {
		return InteractiveICEParametersV5{}
	}
	params := v5TestICE(role, "8.8.8.8", 4101)
	params.Candidates = make([]string, 0, count)
	for _, candidate := range state.Candidates {
		if candidate.Transport != "quic-v1" || len(params.Candidates) == count {
			continue
		}
		address, err := ma.NewMultiaddr(candidate.Multiaddr)
		if err != nil {
			t.Fatal(err)
		}
		ip := ""
		if value, err := address.ValueForProtocol(ma.P_IP6); err == nil {
			ip = value
		} else if value, err := address.ValueForProtocol(ma.P_IP4); err == nil {
			ip = value
		} else {
			t.Fatalf("candidate has no literal IP: %s", candidate.Multiaddr)
		}
		portProtocol := ma.P_UDP
		port, err := address.ValueForProtocol(portProtocol)
		if err != nil {
			t.Fatal(err)
		}
		priority := 2122260223 - len(params.Candidates)
		params.Candidates = append(params.Candidates, fmt.Sprintf("candidate:%d 1 udp %d %s %s typ host", len(params.Candidates)+1, priority, ip, port))
	}
	if len(params.Candidates) != count {
		t.Fatalf("size fixture requested %d ICE candidates but only found %d QUIC endpoints", count, len(params.Candidates))
	}
	return params
}

func v7SizePredictions(t *testing.T, iceParams InteractiveICEParametersV5, count int, now time.Time, seed int) []PredictedCandidateV6 {
	t.Helper()
	if count == 0 {
		return nil
	}
	parsed, err := ice.UnmarshalCandidate(iceParams.Candidates[0])
	if err != nil {
		t.Fatal(err)
	}
	models := []string{"n_plus_1", "evm", "psm", "variable_increment"}
	predictions := make([]PredictedCandidateV6, 0, count)
	for i := 0; i < count; i++ {
		predictions = append(predictions, *v6PredictionModel(models[i], parsed.Address(), uint16(parsed.Port()),
			fmt.Sprintf("9.9.%d.%d", seed+1, i+1), uint16(5100+seed*100+i), now))
	}
	return predictions
}

func v7SizeWebRTCProfile(t *testing.T, owner peer.ID, now time.Time, count int) []WebRTCDirectCandidateV61 {
	t.Helper()
	if count == 0 {
		return nil
	}
	values := make([]WebRTCDirectCandidateV61, 0, count)
	for i := 0; i < count; i++ {
		values = append(values, WebRTCDirectCandidateV61{
			Address:    fmt.Sprintf("/ip4/9.9.%d.%d/udp/%d/webrtc-direct/certhash/uEiAsGPzpiPGQzSlVHRXrUCT5EkTV7YFrV4VZ3hpEKTd_zg/p2p/%s", i+1, i+1, 5400+i, owner),
			Provenance: "owned-public-listener", IssuedAtUnixMillis: now.UnixMilli(), TTLMillis: uint32(InteractiveV6MaxTTL / time.Millisecond), OwnerNetworkGeneration: 9,
		})
	}
	return values
}

func v7SizeCoordinators(t *testing.T, inviter peer.ID, sessionID string, count, candidates int, issued time.Time) []InteractiveCoordinatorEntryV4 {
	t.Helper()
	entries := make([]InteractiveCoordinatorEntryV4, 0, count)
	for index := 0; index < count; index++ {
		key := v3FixedKey(byte(0x63 + index))
		coordinatorID, err := peer.IDFromPrivateKey(key)
		if err != nil {
			t.Fatal(err)
		}
		endpoints := make([]InteractiveCandidateV3, 0, candidates)
		for candidateIndex := 0; candidateIndex < candidates; candidateIndex++ {
			endpoints = append(endpoints, InteractiveCandidateV3{
				ObservationID: fmt.Sprintf("%032x", candidateIndex+1),
				Multiaddr:     fmt.Sprintf("/ip4/9.9.%d.%d/tcp/%d/tls/sni/relay.example.test/ws/p2p/%s", index+1, candidateIndex+1, 443+candidateIndex, coordinatorID),
				Transport:     "wss", Family: "ipv4", Source: "listener", Claim: "observed-unverified", NetworkGeneration: 9,
				FreshnessTTLMillis: uint32(InteractiveV6MaxTTL / time.Millisecond),
			})
		}
		entry, err := NewInteractiveCoordinatorEntryV4(key, inviter.String(), sessionID,
			fmt.Sprintf("%032x", 0x100+index), fmt.Sprintf("%064x", 0x200+index), 15*time.Minute, 9,
			[]string{"connection-coordination-v2"}, endpoints)
		if err != nil {
			t.Fatal(err)
		}
		freshness, err := NewInteractiveCoordinatorFreshnessV7(key, entry, issued)
		if err != nil {
			t.Fatal(err)
		}
		entry.FreshnessV7 = &freshness
		entries = append(entries, entry)
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Coordinator < entries[j].Coordinator })
	return entries
}

func v7SizePayloadBytes(t *testing.T, uri string) int {
	t.Helper()
	encoded := uri[strings.LastIndex(uri, "/")+1:]
	body, err := base64.RawURLEncoding.DecodeString(encoded)
	if err != nil {
		t.Fatal(err)
	}
	return len(body)
}

func TestInteractiveV7SnapshotFreshnessDoesNotRestartAtReceipt(t *testing.T) {
	keyA, _, _, _, coreInvite, _ := v5TestPair(t)
	coreInvite.State = v7TestFreshState(coreInvite.State)
	now := time.Now().UTC().Truncate(time.Millisecond)
	iceParams := v5TestICE("controlling", "8.8.8.8", 4101)
	prediction := v6PredictionModel("n_plus_1", "8.8.8.8", 4101, "9.9.9.9", 5101, now)
	predictions := []PredictedCandidateV6{*prediction}
	value, err := NewInteractiveInviteV7(keyA, coreInvite, now, iceParams, predictions,
		v7ProfileForPredictions(v7TestProfile(coreInvite.SessionID, "", now), predictions))
	if err != nil {
		t.Fatal(err)
	}
	state := value.Core.State
	fractional, err := InteractiveV7SnapshotFreshnessAt(value.Core.Initiator, value.Core.SessionID,
		state, value.ICE, value.Predictions, value.Profile, now.Add(500*time.Millisecond))
	if err != nil || fractional.ProfileRemaining != InteractiveV7MaxSnapshotTTL-500*time.Millisecond {
		t.Fatalf("fractional receipt time extended signed TTL: remaining=%s err=%v", fractional.ProfileRemaining, err)
	}
	fresh, err := InteractiveV7SnapshotFreshnessAt(value.Core.Initiator, value.Core.SessionID,
		state, value.ICE, value.Predictions, value.Profile, now.Add(5*time.Second))
	if err != nil {
		t.Fatal(err)
	}
	if fresh.ProfileRemaining != InteractiveV7MaxSnapshotTTL-5*time.Second || fresh.ICERemaining != 55*time.Second ||
		fresh.CandidateRemaining[state.Candidates[0].ObservationID] != 10*time.Second ||
		fresh.PredictionRemaining[value.Predictions[0].Candidate] != 10*time.Second {
		t.Fatalf("receipt restarted rather than reduced the signed TTLs: %+v", fresh)
	}
	delayed, err := InteractiveV7SnapshotFreshnessAt(value.Core.Initiator, value.Core.SessionID,
		state, value.ICE, value.Predictions, value.Profile, now.Add(16*time.Second))
	if err != nil {
		t.Fatal(err)
	}
	if delayed.ProfileRemaining <= 0 || delayed.ICERemaining != 44*time.Second || len(delayed.CandidateRemaining) != 0 || len(delayed.PredictionRemaining) != 0 {
		t.Fatalf("expired signed snapshot was revived at receipt: %+v", delayed)
	}
	clockBehind, err := InteractiveV7SnapshotFreshnessAt(value.Core.Initiator, value.Core.SessionID,
		state, value.ICE, value.Predictions, value.Profile, now.Add(-5*time.Second))
	if err != nil {
		t.Fatal(err)
	}
	if clockBehind.ProfileRemaining != InteractiveV7MaxSnapshotTTL-5*time.Second {
		t.Fatalf("clock uncertainty was not handled conservatively: remaining=%s", clockBehind.ProfileRemaining)
	}
}

func TestInteractiveV7MatchedV61SizeMatrix(t *testing.T) {
	fixtures := []v7SizeFixture{
		{name: "minimal", candidateCount: 0},
		{name: "ipv4-ipv6-tcp-quic", candidateCount: 4, dualStack: true, iceCount: 1},
		{name: "ice-predictive-portfolio", candidateCount: 4, dualStack: true, iceCount: 2, predictionCount: 4},
		{name: "webrtc-four-candidates", candidateCount: 2, dualStack: true, iceCount: 1, webRTCCount: InteractiveV6MaxWebRTCCandidates},
		{name: "coordinator-three-by-twelve-wss", candidateCount: 2, dualStack: true, iceCount: 1, coordinatorCount: InteractiveSessionV4MaxCoordinators, coordCandidates: InteractiveSessionV4MaxCoordCandidates},
		{name: "maximum-peer-candidates-and-ice", candidateCount: InteractiveSessionV3MaxPeers, iceCount: InteractiveSessionV5MaxICECandidates,
			predictionCount: InteractiveV6MaxPredictions, webRTCCount: InteractiveV6MaxWebRTCCandidates},
	}
	for _, fixture := range fixtures {
		t.Run(fixture.name, func(t *testing.T) {
			keyA, keyB, idA, idB, originalInvite, _ := v5TestPair(t)
			stateA := v7SizeCandidates(t, idA, fixture.candidateCount, fixture.dualStack, 1)
			stateB := v7SizeCandidates(t, idB, fixture.candidateCount, fixture.dualStack, 2)
			// The all-QUIC maximum fixture supplies exactly the endpoints needed by its full ICE set.
			if fixture.iceCount > len(stateA.Candidates) {
				stateA = v7SizeCandidates(t, idA, fixture.iceCount, false, 1)
				stateB = v7SizeCandidates(t, idB, fixture.iceCount, false, 2)
			}
			stateA = v7TestFreshState(stateA)
			stateB = v7TestFreshState(stateB)
			now := time.Now().UTC().Truncate(time.Millisecond)
			coordinators := v7SizeCoordinators(t, idA, originalInvite.SessionID, fixture.coordinatorCount, fixture.coordCandidates, now)
			coreInvite, err := NewInteractiveInviteV4(keyA, originalInvite.SessionID, originalInvite.InitiatorChallenge, stateA, coordinators)
			if err != nil {
				t.Fatal(err)
			}
			coreAccept, err := NewInteractiveAcceptV4(keyB, coreInvite, stateB)
			if err != nil {
				t.Fatal(err)
			}
			iceA, iceB := v7SizeICE(t, stateA, "controlling", fixture.iceCount), v7SizeICE(t, stateB, "controlled", fixture.iceCount)
			predA, predB := v7SizePredictions(t, iceA, fixture.predictionCount, now, 1), v7SizePredictions(t, iceB, fixture.predictionCount, now, 2)
			caps := []string{"direct-genesis"}
			if fixture.iceCount > 0 {
				caps = []string{"direct-genesis", "ice-assisted-quic"}
			}
			if fixture.predictionCount > 0 {
				caps = append(caps, "predictive-traversal")
			}
			if fixture.coordinatorCount > 0 {
				caps = append(caps, "coordination-v2")
			}
			if fixture.webRTCCount > 0 {
				caps = append(caps, "webrtc-direct")
			}
			sort.Strings(caps)
			profileA := ConnectivityProfileV61{SchemaVersion: connectivityProfileV61SchemaBase, OwnerNetworkGeneration: 9, OwnerSocketGeneration: 2, Capabilities: caps}
			profileB := ConnectivityProfileV61{SchemaVersion: connectivityProfileV61SchemaBase, OwnerNetworkGeneration: 9, OwnerSocketGeneration: 2, Capabilities: append([]string(nil), caps...)}
			if fixture.webRTCCount > 0 {
				profileA.SchemaVersion, profileB.SchemaVersion = connectivityProfileV61SchemaWebRTC, connectivityProfileV61SchemaWebRTC
				profileA.WebRTCDirectCandidates = v7SizeWebRTCProfile(t, idA, now, fixture.webRTCCount)
				profileB.WebRTCDirectCandidates = v7SizeWebRTCProfile(t, idB, now, fixture.webRTCCount)
				// The profile requires canonical lexical ordering, independent of insertion order.
				sort.Slice(profileA.WebRTCDirectCandidates, func(i, j int) bool {
					return profileA.WebRTCDirectCandidates[i].Address < profileA.WebRTCDirectCandidates[j].Address
				})
				sort.Slice(profileB.WebRTCDirectCandidates, func(i, j int) bool {
					return profileB.WebRTCDirectCandidates[i].Address < profileB.WebRTCDirectCandidates[j].Address
				})
			}

			coreInviteURI, err := FormatInteractiveInviteV4URI(coreInvite)
			if err != nil {
				t.Fatal(err)
			}
			coreV5, err := NewInteractiveInviteV5(keyA, coreInviteURI, iceA)
			if err != nil {
				t.Fatal(err)
			}
			coreV5URI, err := FormatInteractiveInviteV5URI(coreV5)
			if err != nil {
				t.Fatal(err)
			}
			oldProfileA := profileA
			oldProfileA.SessionID, oldProfileA.TTLMillis = coreInvite.SessionID, uint32(InteractiveV6MaxTTL/time.Millisecond)
			oldProfileA.TranscriptSHA256, oldProfileA.IssuedAtUnixMillis = InteractiveV5Digest(coreV5URI), now.UnixMilli()
			oldInvite, err := NewInteractiveInviteV61(keyA, coreV5URI, predA, oldProfileA)
			if err != nil {
				t.Fatal(err)
			}
			oldInviteURI, err := FormatInteractiveInviteV6URI(oldInvite)
			if err != nil {
				t.Fatal(err)
			}
			coreAcceptURI, err := FormatInteractiveAcceptV4URI(coreAccept, coreInvite)
			if err != nil {
				t.Fatal(err)
			}
			coreAcceptV5, err := NewInteractiveAcceptV5(keyB, coreV5URI, coreAcceptURI, iceB)
			if err != nil {
				t.Fatal(err)
			}
			coreAcceptV5URI, err := FormatInteractiveAcceptV5URI(coreAcceptV5, coreV5URI)
			if err != nil {
				t.Fatal(err)
			}
			oldProfileB := profileB
			oldProfileB.SessionID, oldProfileB.TTLMillis = coreInvite.SessionID, uint32(InteractiveV6MaxTTL/time.Millisecond)
			oldProfileB.TranscriptSHA256, oldProfileB.IssuedAtUnixMillis = InteractiveV5Digest(coreAcceptV5URI), now.UnixMilli()
			oldAccept, err := NewInteractiveAcceptV61(keyB, oldInviteURI, coreAcceptV5URI, predB, oldProfileB)
			if err != nil {
				t.Fatal(err)
			}
			oldAcceptURI, err := FormatInteractiveAcceptV6URI(oldAccept, oldInviteURI)
			if err != nil {
				t.Fatal(err)
			}

			profileV7A := v7TestProfile(coreInvite.SessionID, "", now)
			profileV7B := v7TestProfile(coreInvite.SessionID, "", now)
			profileV7A.SchemaVersion, profileV7B.SchemaVersion = profileA.SchemaVersion, profileB.SchemaVersion
			profileV7A.OwnerNetworkGeneration, profileV7B.OwnerNetworkGeneration = profileA.OwnerNetworkGeneration, profileB.OwnerNetworkGeneration
			profileV7A.OwnerSocketGeneration, profileV7B.OwnerSocketGeneration = profileA.OwnerSocketGeneration, profileB.OwnerSocketGeneration
			profileV7A.WebRTCDirectCandidates = append([]WebRTCDirectCandidateV61(nil), profileA.WebRTCDirectCandidates...)
			profileV7B.WebRTCDirectCandidates = append([]WebRTCDirectCandidateV61(nil), profileB.WebRTCDirectCandidates...)
			profileV7A.AvailableCapabilities = append(profileV7A.AvailableCapabilities, caps...)
			profileV7B.AvailableCapabilities = append(profileV7B.AvailableCapabilities, caps...)
			if fixture.coordinatorCount > 0 {
				coordinatorCapabilities := []string{"coordination-v2", "peer-assisted-coordination", "wss-coordinator-underlay"}
				profileV7A.AvailableCapabilities = append(profileV7A.AvailableCapabilities, coordinatorCapabilities...)
				profileV7B.AvailableCapabilities = append(profileV7B.AvailableCapabilities, coordinatorCapabilities...)
			}
			profileV7A = v7ProfileForPredictions(profileV7A, predA)
			profileV7B = v7ProfileForPredictions(profileV7B, predB)
			profileV7A.AvailableCapabilities = compactStrings(profileV7A.AvailableCapabilities)
			profileV7B.AvailableCapabilities = compactStrings(profileV7B.AvailableCapabilities)
			newInvite, err := NewInteractiveInviteV7(keyA, coreInvite, now, iceA, predA, profileV7A)
			if err != nil {
				t.Fatal(err)
			}
			newInviteURI, err := FormatInteractiveInviteV7URI(newInvite)
			if err != nil {
				t.Fatal(err)
			}
			newAccept, err := NewInteractiveAcceptV7(keyB, newInviteURI, coreAccept, now, iceB, predB, profileV7B)
			if err != nil {
				t.Fatal(err)
			}
			newAcceptURI, err := FormatInteractiveAcceptV7URI(newAccept, newInviteURI)
			if err != nil {
				t.Fatal(err)
			}
			oldInvitePayload, newInvitePayload := v7SizePayloadBytes(t, oldInviteURI), v7SizePayloadBytes(t, newInviteURI)
			oldAcceptPayload, newAcceptPayload := v7SizePayloadBytes(t, oldAcceptURI), v7SizePayloadBytes(t, newAcceptURI)
			invitePayloadReduction := 100 * (1 - float64(newInvitePayload)/float64(oldInvitePayload))
			acceptPayloadReduction := 100 * (1 - float64(newAcceptPayload)/float64(oldAcceptPayload))
			inviteURIReduction := 100 * (1 - float64(len(newInviteURI))/float64(len(oldInviteURI)))
			acceptURIReduction := 100 * (1 - float64(len(newAcceptURI))/float64(len(oldAcceptURI)))
			t.Logf("matched v6.1→v7 size: invite payload %d→%d bytes (%+.1f%%), URI %d→%d chars (%+.1f%%); accept payload %d→%d bytes (%+.1f%%), URI %d→%d chars (%+.1f%%)",
				oldInvitePayload, newInvitePayload, invitePayloadReduction, len(oldInviteURI), len(newInviteURI), inviteURIReduction,
				oldAcceptPayload, newAcceptPayload, acceptPayloadReduction, len(oldAcceptURI), len(newAcceptURI), acceptURIReduction)
			if (fixture.name != "minimal") && (newInvitePayload >= oldInvitePayload || newAcceptPayload >= oldAcceptPayload || len(newInviteURI) >= len(oldInviteURI) || len(newAcceptURI) >= len(oldAcceptURI)) {
				t.Fatalf("v7 did not reduce both payload and final URI sizes for fixture %q", fixture.name)
			}
		})
	}
}
