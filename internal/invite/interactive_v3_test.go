package invite

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	libcrypto "github.com/libp2p/go-libp2p/core/crypto"
	"github.com/libp2p/go-libp2p/core/peer"
)

func v3FixedKey(seed byte) libcrypto.PrivKey {
	material := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{seed}, ed25519.SeedSize))
	key, err := libcrypto.UnmarshalEd25519PrivateKey(material)
	if err != nil {
		panic(err)
	}
	return key
}

func v3TestState(key libcrypto.PrivKey, ip, port, observation string) InteractiveCandidateStateV3 {
	id, _ := peer.IDFromPrivateKey(key)
	return InteractiveCandidateStateV3{PeerID: id.String(), NetworkID: InteractiveNetworkID, AppVersion: "0.5.17.5.2",
		Roles: []string{"peer"}, Protocols: []string{"/pornaul/control/1.0.0"}, Transports: []string{"libp2p-tcp"},
		Capabilities: []string{"control"}, ProxyProtocols: []string{}, Revision: 7, NetworkGeneration: 9,
		Candidates: []InteractiveCandidateV3{{ObservationID: observation, Multiaddr: fmt.Sprintf("/ip4/%s/tcp/%s/p2p/%s", ip, port, id),
			Transport: "tcp", Family: "ipv4", Source: "listener", Claim: "observed-unverified", NetworkGeneration: 9, SocketGeneration: 2}}}
}

func v3GoldenPair(t *testing.T) (libcrypto.PrivKey, libcrypto.PrivKey, InteractiveInviteV3, InteractiveAcceptV3) {
	t.Helper()
	initiatorKey, responderKey := v3FixedKey(0x11), v3FixedKey(0x22)
	initiatorID, _ := peer.IDFromPrivateKey(initiatorKey)
	responderID, _ := peer.IDFromPrivateKey(responderKey)
	initiatorPub, _ := libcrypto.MarshalPublicKey(initiatorKey.GetPublic())
	responderPub, _ := libcrypto.MarshalPublicKey(responderKey.GetPublic())
	inviteValue := InteractiveInviteV3{SchemaVersion: InteractiveSessionV3Schema, MessageType: "invite-v3", Protocol: InteractiveSessionV3ProtocolID,
		SessionID: "000102030405060708090a0b0c0d0e0f", Initiator: initiatorID.String(), ExpectedResponder: responderID.String(),
		InitiatorChallenge: "000102030405060708090a0b0c0d0e0f101112131415161718191a1b1c1d1e1f",
		State:              v3TestState(initiatorKey, "8.8.8.8", "4101", "101112131415161718191a1b1c1d1e1f"), PublicKey: initiatorPub}
	if err := signV3(initiatorKey, interactiveV3InviteDomain, inviteValue.payload(), &inviteValue.Signature); err != nil {
		t.Fatal(err)
	}
	inviteDigest, err := digestV3(inviteValue)
	if err != nil {
		t.Fatal(err)
	}
	consentDigest, err := candidateSetDigestV3(inviteValue.State)
	if err != nil {
		t.Fatal(err)
	}
	acceptValue := InteractiveAcceptV3{SchemaVersion: InteractiveSessionV3Schema, MessageType: "accept-v3", Protocol: InteractiveSessionV3ProtocolID,
		SessionID: inviteValue.SessionID, InviteDigest: inviteDigest, Initiator: initiatorID.String(), Responder: responderID.String(),
		InitiatorChallenge: inviteValue.InitiatorChallenge, ResponderChallenge: "202122232425262728292a2b2c2d2e2f303132333435363738393a3b3c3d3e3f",
		ConsentedCandidates: consentDigest, State: v3TestState(responderKey, "1.1.1.1", "4202", "202122232425262728292a2b2c2d2e2f"), Consent: true, PublicKey: responderPub}
	if err := signV3(responderKey, interactiveV3AcceptDomain, acceptValue.payload(), &acceptValue.Signature); err != nil {
		t.Fatal(err)
	}
	return initiatorKey, responderKey, inviteValue, acceptValue
}

func TestInteractiveV3GoldenTranscript(t *testing.T) {
	initiatorKey, responderKey, inviteValue, acceptValue := v3GoldenPair(t)
	if err := VerifyInteractiveInviteV3(inviteValue); err != nil {
		t.Fatal(err)
	}
	if err := VerifyInteractiveAcceptV3(acceptValue, inviteValue); err != nil {
		t.Fatal(err)
	}
	inviteJSON, _ := CanonicalInteractiveInviteV3(inviteValue)
	acceptJSON, _ := CanonicalInteractiveAcceptV3(acceptValue)
	transcript, err := InteractiveTranscriptDigestV3(inviteValue, acceptValue)
	if err != nil {
		t.Fatal(err)
	}
	update, err := NewInteractiveCandidateUpdateV3(initiatorKey, inviteValue, acceptValue, 1, v3TestState(initiatorKey, "9.9.9.9", "4301", "404142434445464748494a4b4c4d4e4f"))
	if err != nil {
		t.Fatal(err)
	}
	updateJSON, _ := json.Marshal(update)
	initiatorID, _ := peer.IDFromPrivateKey(initiatorKey)
	responderID, _ := peer.IDFromPrivateKey(responderKey)
	initiatorPub, _ := libcrypto.MarshalPublicKey(initiatorKey.GetPublic())
	proofRequest := InteractiveSessionProofRequestV3{SchemaVersion: InteractiveSessionV3Schema, MessageType: "session-proof-request-v3", Protocol: InteractiveSessionV3ProtocolID,
		SessionID: inviteValue.SessionID, TranscriptHash: transcript, Initiator: initiatorID.String(), Responder: responderID.String(), InitiatorChallenge: inviteValue.InitiatorChallenge,
		ResponderChallenge: acceptValue.ResponderChallenge, Requester: initiatorID.String(), Recipient: responderID.String(), Nonce: "404142434445464748494a4b4c4d4e4f505152535455565758595a5b5c5d5e5f", PublicKey: initiatorPub}
	if err := signV3(initiatorKey, interactiveV3ProofReqDomain, proofRequest.payload(), &proofRequest.Signature); err != nil {
		t.Fatal(err)
	}
	proofRequestJSON, _ := json.Marshal(proofRequest)
	responderPub, _ := libcrypto.MarshalPublicKey(responderKey.GetPublic())
	proofResponse := InteractiveSessionProofResponseV3{SchemaVersion: InteractiveSessionV3Schema, MessageType: "session-proof-response-v3", Protocol: InteractiveSessionV3ProtocolID,
		SessionID: inviteValue.SessionID, TranscriptHash: transcript, Initiator: initiatorID.String(), Responder: responderID.String(), InitiatorChallenge: inviteValue.InitiatorChallenge,
		ResponderChallenge: acceptValue.ResponderChallenge, Requester: initiatorID.String(), ResponderPeer: responderID.String(), Nonce: proofRequest.Nonce, PublicKey: responderPub}
	if err := signV3(responderKey, interactiveV3ProofResDomain, proofResponse.payload(), &proofResponse.Signature); err != nil {
		t.Fatal(err)
	}
	proofResponseJSON, _ := json.Marshal(proofResponse)
	inviteHash := sha256Hex(inviteJSON)
	acceptHash := sha256Hex(acceptJSON)
	updateHash := sha256Hex(updateJSON)
	requestHash := sha256Hex(proofRequestJSON)
	responseHash := sha256Hex(proofResponseJSON)
	if inviteHash != "647038dab0f164a37e808fc8011423b684113661df7998d6177ee785f1fb6e7a" || acceptHash != "5eef3a554d50fc51156da0ce61074384ca68bafd64b01402619c21b4d0486a24" || transcript != "fc2d815e7217bcdff0f7bce9f5e6e61fdb814ba663bd9420a0fb6d320e29295f" || updateHash != "297153e83acc1d1a19c2f9a9f5bae5bf1026ea4fca66c3911ac262cf47ca3f55" || requestHash != "4a0abf3279cde9049301173e5ea901316d4565e2b58fd45476e51e081c8bf5f7" || responseHash != "86ec628f8c1d2bde206faf40291d58df5abc8383ae119f810498e3a981c4939d" {
		t.Fatalf("golden vector mismatch: invite=%s accept=%s transcript=%s update=%s proof-request=%s proof-response=%s", inviteHash, acceptHash, transcript, updateHash, requestHash, responseHash)
	}
	if bytes.Contains(inviteJSON, []byte("issued_at")) || bytes.Contains(inviteJSON, []byte("expires_at")) || bytes.Contains(acceptJSON, []byte("issued_at")) {
		t.Fatal("v3 wire messages contain calendar time fields")
	}
}

func TestInteractiveV3URIRejectsNonCanonicalAndMalformedJSON(t *testing.T) {
	_, _, inviteValue, _ := v3GoldenPair(t)
	body, _ := CanonicalInteractiveInviteV3(inviteValue)
	tests := []struct {
		name   string
		mutate func([]byte) []byte
	}{
		{name: "duplicate key", mutate: func(in []byte) []byte {
			return bytes.Replace(in, []byte(`"schema":3`), []byte(`"schema":3,"schema":3`), 1)
		}},
		{name: "unknown field", mutate: func(in []byte) []byte {
			return bytes.Replace(in, []byte(`"schema":3`), []byte(`"unknown":1,"schema":3`), 1)
		}},
		{name: "trailing data", mutate: func(in []byte) []byte { return append(bytes.Clone(in), []byte(` {}`)...) }},
		{name: "noncanonical whitespace", mutate: func(in []byte) []byte { return append(bytes.Clone(in), '\n') }},
		{name: "overflow", mutate: func(in []byte) []byte {
			return bytes.Replace(in, []byte(`"revision":7`), []byte(`"revision":18446744073709551616`), 1)
		}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			changed := test.mutate(bytes.Clone(body))
			raw := InteractiveSessionV3URIPath + "invite/" + base64.RawURLEncoding.EncodeToString(changed)
			if _, err := ParseInteractiveInviteV3URI(raw); err == nil {
				t.Fatal("malformed/noncanonical input was accepted")
			}
		})
	}
	badBase64 := InteractiveSessionV3URIPath + "invite/%%%"
	if _, err := ParseInteractiveInviteV3URI(badBase64); err == nil {
		t.Fatal("invalid base64 was accepted")
	}
	oversized := InteractiveSessionV3URIPath + "invite/" + base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{'a'}, InteractiveSessionV3MaxPayload+1))
	if _, err := ParseInteractiveInviteV3URI(oversized); err == nil {
		t.Fatal("oversized payload was accepted")
	}
}

func TestInteractiveV3IdentityTranscriptAndMessageDomainBinding(t *testing.T) {
	initiatorKey, responderKey, inviteValue, acceptValue := v3GoldenPair(t)
	otherInvite := inviteValue
	otherInvite.SessionID = "101102030405060708090a0b0c0d0e0f"
	if err := VerifyInteractiveAcceptV3(acceptValue, otherInvite); err == nil {
		t.Fatal("Accept replay across Session ID was accepted")
	}
	otherInvite = inviteValue
	otherInvite.State.NetworkID = "other-network"
	if err := VerifyInteractiveAcceptV3(acceptValue, otherInvite); err == nil {
		t.Fatal("cross-network transcript was accepted")
	}
	request, err := NewInteractiveSessionProofRequestV3(initiatorKey, inviteValue, acceptValue)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := NewInteractiveSessionProofRequestV3(responderKey, inviteValue, acceptValue); err == nil {
		t.Fatal("the Accept responder was allowed to start a second v3 proof direction")
	}
	if err := VerifyInteractiveSessionProofRequestV3(request, inviteValue, acceptValue, mustPeerID(t, request.Requester)); err != nil {
		t.Fatal(err)
	}
	response, err := NewInteractiveSessionProofResponseV3(responderKey, request)
	if err != nil {
		t.Fatal(err)
	}
	if err := VerifyInteractiveSessionProofResponseV3(response, request, mustPeerID(t, acceptValue.Responder)); err != nil {
		t.Fatal(err)
	}
	response.Nonce = strings.Repeat("0", 64)
	if err := VerifyInteractiveSessionProofResponseV3(response, request, mustPeerID(t, acceptValue.Responder)); err == nil {
		t.Fatal("proof response nonce substitution was accepted")
	}
	request.PublicKey = response.PublicKey
	if err := VerifyInteractiveSessionProofRequestV3(request, inviteValue, acceptValue, mustPeerID(t, inviteValue.Initiator)); err == nil {
		t.Fatal("cross-message signature substitution was accepted")
	}
}

func TestInteractiveV3CandidateUpdateSequenceAndObservationIdentity(t *testing.T) {
	initiatorKey, _, inviteValue, acceptValue := v3GoldenPair(t)
	state := v3TestState(initiatorKey, "8.8.4.4", "4303", "303132333435363738393a3b3c3d3e3f")
	update, err := NewInteractiveCandidateUpdateV3(initiatorKey, inviteValue, acceptValue, 1, state)
	if err != nil {
		t.Fatal(err)
	}
	if err := VerifyInteractiveCandidateUpdateV3(update, inviteValue, acceptValue, mustPeerID(t, acceptValue.Responder), 0); err != nil {
		t.Fatal(err)
	}
	if err := VerifyInteractiveCandidateUpdateV3(update, inviteValue, acceptValue, mustPeerID(t, acceptValue.Responder), 1); err == nil {
		t.Fatal("replayed sequence was accepted")
	}
	conflict := update
	conflict.State.Candidates = append([]InteractiveCandidateV3(nil), update.State.Candidates...)
	conflict.State.Candidates[0].Multiaddr = strings.Replace(conflict.State.Candidates[0].Multiaddr, "8.8.4.4", "8.8.8.8", 1)
	if err := VerifyInteractiveCandidateUpdateV3(conflict, inviteValue, acceptValue, mustPeerID(t, acceptValue.Responder), 0); err == nil {
		t.Fatal("candidate mutation under existing signed observation was accepted")
	}
}

func TestInteractiveV3CandidateSequencesArePerSender(t *testing.T) {
	initiatorKey, responderKey, inviteValue, acceptValue := v3GoldenPair(t)
	initiatorID := mustPeerID(t, inviteValue.Initiator)
	responderID := mustPeerID(t, acceptValue.Responder)
	initiatorUpdate, err := NewInteractiveCandidateUpdateV3(initiatorKey, inviteValue, acceptValue, 1,
		v3TestState(initiatorKey, "8.8.8.8", "4101", "303132333435363738393a3b3c3d3e3f"))
	if err != nil {
		t.Fatal(err)
	}
	responderUpdate, err := NewInteractiveCandidateUpdateV3(responderKey, inviteValue, acceptValue, 1,
		v3TestState(responderKey, "1.1.1.1", "4202", "404142434445464748494a4b4c4d4e4f"))
	if err != nil {
		t.Fatal(err)
	}
	if err := VerifyInteractiveCandidateUpdateV3(initiatorUpdate, inviteValue, acceptValue, responderID, 0); err != nil {
		t.Fatalf("initiator's first sequence was invalid: %v", err)
	}
	if err := VerifyInteractiveCandidateUpdateV3(responderUpdate, inviteValue, acceptValue, initiatorID, 0); err != nil {
		t.Fatalf("responder's independent first sequence was invalid: %v", err)
	}
}

func mustPeerID(t *testing.T, raw string) peer.ID {
	t.Helper()
	id, err := peer.Decode(raw)
	if err != nil {
		t.Fatal(err)
	}
	return id
}
func sha256Hex(data []byte) string { sum := sha256.Sum256(data); return hex.EncodeToString(sum[:]) }

func TestInteractiveV3GoldenJSONIsValidCanonicalJSON(t *testing.T) {
	_, _, inviteValue, _ := v3GoldenPair(t)
	body, err := json.Marshal(inviteValue)
	if err != nil {
		t.Fatal(err)
	}
	var decoded InteractiveInviteV3
	if err := parseCanonical(body, InteractiveSessionV3MaxPayload, &decoded); err != nil {
		t.Fatal(err)
	}
	if same := bytes.Equal(body, mustJSON(t, decoded)); !same {
		t.Fatal("canonical JSON round-trip changed bytes")
	}
}

func mustJSON(t *testing.T, value any) []byte {
	t.Helper()
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}
