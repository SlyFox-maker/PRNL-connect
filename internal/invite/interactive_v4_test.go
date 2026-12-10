package invite

import (
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"
	"time"

	libcrypto "github.com/libp2p/go-libp2p/core/crypto"
	"github.com/libp2p/go-libp2p/core/peer"
)

func v4TestPair(t *testing.T, withCoordinator bool) (inviterKey, responderKey, coordinatorKey libcrypto.PrivKey, inviterID, responderID peer.ID, inviteValue InteractiveInviteV4, acceptValue InteractiveAcceptV4) {
	t.Helper()
	inviter := v3FixedKey(0x31)
	responder := v3FixedKey(0x32)
	coordinator := v3FixedKey(0x33)
	idA, _ := peer.IDFromPrivateKey(inviter)
	idB, _ := peer.IDFromPrivateKey(responder)
	idC, _ := peer.IDFromPrivateKey(coordinator)
	sessionID, challenge, err := NewInteractiveInviteV4Session()
	if err != nil {
		t.Fatal(err)
	}
	var entries []InteractiveCoordinatorEntryV4
	if withCoordinator {
		candidate := InteractiveCandidateV3{ObservationID: "101112131415161718191a1b1c1d1e1f", Multiaddr: "/ip4/9.9.9.9/udp/4403/quic-v1/p2p/" + idC.String(), Transport: "quic-v1", Family: "ipv4", Source: "listener", Claim: "observed-unverified", NetworkGeneration: 9, SocketGeneration: 2}
		entry, entryErr := NewInteractiveCoordinatorEntryV4(coordinator, idA.String(), sessionID, "202122232425262728292a2b2c2d2e2f", "303132333435363738393a3b3c3d3e3f404142434445464748494a4b4c4d4e4f", 15*time.Minute, 9, []string{"connection-coordination-v2"}, []InteractiveCandidateV3{candidate})
		if entryErr != nil {
			t.Fatal(entryErr)
		}
		entries = []InteractiveCoordinatorEntryV4{entry}
	}
	inviteValue, err = NewInteractiveInviteV4(inviter, sessionID, challenge, v3TestState(inviter, "8.8.4.4", "4101", "404142434445464748494a4b4c4d4e4f"), entries)
	if err != nil {
		t.Fatal(err)
	}
	acceptValue, err = NewInteractiveAcceptV4(responder, inviteValue, v3TestState(responder, "1.1.1.1", "4202", "505152535455565758595a5b5c5d5e5f"))
	if err != nil {
		t.Fatal(err)
	}
	return inviter, responder, coordinator, idA, idB, inviteValue, acceptValue
}

func TestInteractiveV4UnpinnedInviteAcceptAndProof(t *testing.T) {
	inviterKey, responderKey, _, inviterID, responderID, inviteValue, acceptValue := v4TestPair(t, true)
	if inviteValue.Initiator != inviterID.String() {
		t.Fatal("Invite initiator Peer ID does not match its signer")
	}
	inviteJSON, err := json.Marshal(inviteValue)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(inviteJSON), "expected_responder") {
		t.Fatal("v4 must not expose a pinned responder field")
	}
	if err := VerifyInteractiveInviteV4(inviteValue); err != nil {
		t.Fatal(err)
	}
	inviteURI, err := FormatInteractiveInviteV4URI(inviteValue)
	if err != nil {
		t.Fatal(err)
	}
	parsedInvite, err := ParseInteractiveInviteV4URI(inviteURI)
	if err != nil || !sameCanonicalV4Test(parsedInvite, inviteValue) {
		t.Fatalf("Invite v4 round trip failed: %v", err)
	}
	acceptURI, err := FormatInteractiveAcceptV4URI(acceptValue, inviteValue)
	if err != nil {
		t.Fatal(err)
	}
	parsedAccept, err := ParseInteractiveAcceptV4URI(acceptURI)
	if err != nil {
		t.Fatal(err)
	}
	if err := VerifyInteractiveAcceptV4(parsedAccept, parsedInvite); err != nil {
		t.Fatal(err)
	}
	transcript, err := InteractiveTranscriptDigestV4(parsedInvite, parsedAccept)
	if err != nil || len(transcript) != 64 {
		t.Fatalf("v4 transcript invalid: %q %v", transcript, err)
	}
	request, err := NewInteractiveSessionProofRequestV4(inviterKey, parsedInvite, parsedAccept)
	if err != nil {
		t.Fatal(err)
	}
	if err := VerifyInteractiveSessionProofRequestV4(request, parsedInvite, parsedAccept, inviterID); err != nil {
		t.Fatal(err)
	}
	response, err := NewInteractiveSessionProofResponseV4(responderKey, request, parsedInvite, parsedAccept)
	if err != nil {
		t.Fatal(err)
	}
	if err := VerifyInteractiveSessionProofResponseV4(response, request, responderID); err != nil {
		t.Fatal(err)
	}
	if err := VerifyInteractiveSessionProofResponseV4(response, request, inviterID); err == nil {
		t.Fatal("proof response accepted the wrong authenticated Peer ID")
	}
}

func TestInteractiveV4InviteWithoutCoordinatorsIsValid(t *testing.T) {
	inviter := v3FixedKey(0x41)
	sessionID, challenge, err := NewInteractiveInviteV4Session()
	if err != nil {
		t.Fatal(err)
	}
	value, err := NewInteractiveInviteV4(inviter, sessionID, challenge, v3TestState(inviter, "8.8.8.8", "4102", "6162636465666768696a6b6c6d6e6f70"), nil)
	if err != nil {
		t.Fatal(err)
	}
	if value.Coordinators == nil || len(value.Coordinators) != 0 {
		t.Fatalf("coordinator list is not canonical empty array: %#v", value.Coordinators)
	}
	if err := VerifyInteractiveInviteV4(value); err != nil {
		t.Fatal(err)
	}
}

func TestInteractiveV4CoordinatorEntryIsBoundToSignerInviterAndSession(t *testing.T) {
	_, _, coordinatorKey, inviterID, _, inviteValue, _ := v4TestPair(t, true)
	entry := inviteValue.Coordinators[0]
	coordinatorID, _ := peer.IDFromPrivateKey(coordinatorKey)
	if err := VerifyInteractiveInviteV4(inviteValue); err != nil {
		t.Fatal(err)
	}
	wrongInviter := peer.ID("12D3KooWQn8WwYv8MVLTrR7e3ZQWZxXfB6Kk4w9u6c7y6r6q6h1q")
	if err := VerifyInteractiveCoordinatorEntryV4(entry, coordinatorID, wrongInviter, inviteValue.SessionID); err == nil {
		t.Fatal("coordinator entry accepted the wrong inviter binding")
	}
	if err := VerifyInteractiveCoordinatorEntryV4(entry, coordinatorID, inviterID, "00000000000000000000000000000000"); err == nil {
		t.Fatal("coordinator entry accepted the wrong session binding")
	}
	entry.Capabilities = []string{"connection-coordination-v1"}
	if err := VerifyInteractiveCoordinatorEntryV4(entry, coordinatorID, inviterID, inviteValue.SessionID); err == nil {
		t.Fatal("coordinator entry without v2 capability was accepted")
	}
	entry = inviteValue.Coordinators[0]
	entry.Candidates[0].Multiaddr = "/ip4/9.9.9.10/udp/4403/quic-v1/p2p/" + coordinatorID.String()
	if err := VerifyInteractiveCoordinatorEntryV4(entry, coordinatorID, inviterID, inviteValue.SessionID); err == nil {
		t.Fatal("coordinator candidate changed without invalidating its signature")
	}
}

func TestInteractiveV4CoordinatorEntrySupportsWSSRelayUnderlayOnly(t *testing.T) {
	coordinatorKey := v3FixedKey(0x53)
	inviterKey := v3FixedKey(0x54)
	coordinatorID, err := peer.IDFromPrivateKey(coordinatorKey)
	if err != nil {
		t.Fatal(err)
	}
	inviterID, err := peer.IDFromPrivateKey(inviterKey)
	if err != nil {
		t.Fatal(err)
	}
	candidate := InteractiveCandidateV3{
		ObservationID: "101112131415161718191a1b1c1d1e1f",
		Multiaddr:     "/ip4/9.9.9.9/tcp/443/tls/sni/relay.example.test/ws/p2p/" + coordinatorID.String(),
		Transport:     "wss", Family: "ipv4", Source: "listener", Claim: "observed-unverified",
		NetworkGeneration: 7,
	}
	entry, err := NewInteractiveCoordinatorEntryV4(coordinatorKey, inviterID.String(),
		"202122232425262728292a2b2c2d2e2f", "303132333435363738393a3b3c3d3e3f",
		"404142434445464748494a4b4c4d4e4f505152535455565758595a5b5c5d5e5f",
		15*time.Minute, 7, []string{"connection-coordination-v2"}, []InteractiveCandidateV3{candidate})
	if err != nil {
		t.Fatalf("signed v4 coordinator entry rejected a valid WSS underlay: %v", err)
	}
	if err := VerifyInteractiveCoordinatorEntryV4(entry, coordinatorID, inviterID, entry.SessionID); err != nil {
		t.Fatalf("valid signed WSS coordinator entry failed verification: %v", err)
	}

	state := v3TestState(inviterKey, "8.8.4.4", "4101", "505152535455565758595a5b5c5d5e5f")
	state.Candidates = append(state.Candidates, InteractiveCandidateV3{
		ObservationID: "606162636465666768696a6b6c6d6e6f",
		Multiaddr:     "/ip4/9.9.9.8/tcp/443/tls/sni/relay.example.test/ws/p2p/" + inviterID.String(),
		Transport:     "wss", Family: "ipv4", Source: "listener", Claim: "observed-unverified",
		NetworkGeneration: state.NetworkGeneration,
	})
	if _, err := NewInteractiveInviteV4(inviterKey, "707172737475767778797a7b7c7d7e7f",
		"808182838485868788898a8b8c8d8e8f909192939495969798999a9b9c9d9e9f", state, nil); err == nil {
		t.Fatal("WSS coordinator-only transport escaped into the Invite target candidate state")
	}
}

func TestInteractiveV4CoordinatorEntryRejectsInvalidTTLBeforeEncoding(t *testing.T) {
	coordinatorKey := v3FixedKey(0x44)
	inviterID, err := peer.IDFromPrivateKey(v3FixedKey(0x45))
	if err != nil {
		t.Fatal(err)
	}
	for _, ttl := range []time.Duration{-time.Second, InteractiveSessionV4MaxLifetime + time.Millisecond, time.Duration(1<<63 - 1)} {
		if _, err := NewInteractiveCoordinatorEntryV4(coordinatorKey, inviterID.String(), strings.Repeat("1", 32), strings.Repeat("2", 32), strings.Repeat("3", 64), ttl, 1, []string{"connection-coordination-v2"}, []InteractiveCandidateV3{}); err == nil {
			t.Fatalf("coordinator entry accepted invalid TTL %s", ttl)
		}
	}
}

func TestInteractiveV4RejectsTamperingDuplicatesAndUnknownFields(t *testing.T) {
	_, _, _, _, _, inviteValue, acceptValue := v4TestPair(t, true)
	tampered := inviteValue
	tampered.State = v3TestState(v3FixedKey(0x31), "9.9.9.9", "4900", "7172737475767778797a7b7c7d7e7f80")
	if err := VerifyInteractiveInviteV4(tampered); err == nil {
		t.Fatal("tampered Invite state was accepted")
	}
	duplicate := inviteValue
	duplicate.Coordinators = []InteractiveCoordinatorEntryV4{inviteValue.Coordinators[0], inviteValue.Coordinators[0]}
	if err := VerifyInteractiveInviteV4(duplicate); err == nil {
		t.Fatal("duplicate coordinator entry was accepted")
	}
	modifiedAccept := acceptValue
	modifiedAccept.ConsentedCoordinators = strings.Repeat("0", 64)
	if err := VerifyInteractiveAcceptV4(modifiedAccept, inviteValue); err == nil {
		t.Fatal("Accept with a modified coordinator consent digest was accepted")
	}
	body, err := json.Marshal(inviteValue)
	if err != nil {
		t.Fatal(err)
	}
	var object map[string]any
	if err := json.Unmarshal(body, &object); err != nil {
		t.Fatal(err)
	}
	object["unexpected"] = true
	body, err = json.Marshal(object)
	if err != nil {
		t.Fatal(err)
	}
	uri := InteractiveSessionV4URIPath + "invite/" + base64.RawURLEncoding.EncodeToString(body)
	if _, err := ParseInteractiveInviteV4URI(uri); err == nil {
		t.Fatal("unknown Invite v4 field was accepted")
	}
}

func TestNormalizeInvitationTextAcceptsV4ButRejectsUnknownKind(t *testing.T) {
	_, _, _, _, _, inviteValue, _ := v4TestPair(t, false)
	uri, err := FormatInteractiveInviteV4URI(inviteValue)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := NormalizeInvitationText(uri); err != nil || got != uri {
		t.Fatalf("normalize v4 Invite: got %q, err %v", got, err)
	}
	if kind := InteractiveInviteV4URIType(uri); kind != "invite" {
		t.Fatalf("unexpected v4 URI type %q", kind)
	}
	if kind := InteractiveInviteV4URIType(strings.Replace(uri, "/invite/", "/candidate-update/", 1)); kind != "" {
		t.Fatalf("unsupported v4 kind classified as %q", kind)
	}
}

func sameCanonicalV4Test(a, b InteractiveInviteV4) bool {
	left, errLeft := json.Marshal(a)
	right, errRight := json.Marshal(b)
	return errLeft == nil && errRight == nil && string(left) == string(right)
}
