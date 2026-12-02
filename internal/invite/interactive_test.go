package invite

import (
	"slices"
	"strings"
	"testing"
	"time"

	libcrypto "github.com/libp2p/go-libp2p/core/crypto"
	"github.com/libp2p/go-libp2p/core/peer"
)

func TestInteractiveInviteAcceptConfirmRoundTrip(t *testing.T) {
	now := time.Date(2026, 10, 3, 12, 0, 0, 0, time.UTC)
	keyA, idA := interactiveTestKey(t)
	keyB, idB := interactiveTestKey(t)
	inviteA := interactiveTestInvite(t, keyA, idA, now, "/ip4/8.8.8.8/tcp/4101/p2p/"+idA.String())
	inviteURI, err := FormatInteractiveInviteURI(inviteA)
	if err != nil {
		t.Fatal(err)
	}
	parsedInvite, err := ParseInteractiveInviteURI(inviteURI, now)
	if err != nil || parsedInvite.SessionID != inviteA.SessionID {
		t.Fatalf("parse Invite: %v", err)
	}
	if parsedInvite.State.Candidates[0].Source != "listener" || parsedInvite.State.Candidates[0].Claim != "observed-unverified" || parsedInvite.State.Candidates[0].NetworkEpoch != inviteA.State.Candidates[0].NetworkEpoch {
		t.Fatal("candidate provenance or generation was not preserved by serialization")
	}
	if _, err := ParseInteractiveInviteURI(inviteURI, now.Add(5*time.Minute)); err != nil {
		t.Fatalf("valid delayed Invite delivery was rejected: %v", err)
	}

	stateB := interactiveTestState(t, idB, now, "/ip4/1.1.1.1/udp/4102/quic-v1/p2p/"+idB.String(), "quic-v1")
	answer, err := NewInteractiveAccept(keyB, inviteA, stateB, now.Add(time.Second))
	if err != nil {
		t.Fatal(err)
	}
	answerURI, err := FormatInteractiveAcceptURI(answer, inviteA)
	if err != nil {
		t.Fatal(err)
	}
	parsedAnswer, err := ParseInteractiveAcceptURI(answerURI, inviteA, now.Add(2*time.Second))
	if err != nil || parsedAnswer.Responder != idB.String() {
		t.Fatalf("parse Accept: %v", err)
	}

	confirm, err := NewInteractiveConfirm(keyA, inviteA, answer, now.Add(3*time.Second))
	if err != nil {
		t.Fatal(err)
	}
	confirmURI, err := FormatInteractiveConfirmURI(confirm)
	if err != nil {
		t.Fatal(err)
	}
	parsedConfirm, err := ParseInteractiveConfirmURI(confirmURI, idB, now.Add(4*time.Second))
	if err != nil {
		t.Fatal(err)
	}
	if parsedConfirm.Initiator != idA.String() || parsedConfirm.Responder != idB.String() || parsedConfirm.SessionID != inviteA.SessionID {
		t.Fatalf("Confirm lost participant/session binding: %+v", parsedConfirm)
	}
	if len(confirmURI) > InteractiveSessionMaxBytes {
		t.Fatalf("confirm URI exceeded bound: %d", len(confirmURI))
	}
}

func TestInteractiveV2TwoExchangeAndSignedCandidateRefresh(t *testing.T) {
	started := time.Date(2026, 10, 3, 12, 0, 0, 0, time.UTC)
	keyA, idA := interactiveTestKey(t)
	keyB, idB := interactiveTestKey(t)
	stateA := interactiveTestState(t, idA, started, "/ip4/8.8.8.8/udp/4101/quic-v1/p2p/"+idA.String(), "quic-v1")
	inviteValue, err := SignInteractiveInviteV2(keyA, strings.Repeat("a", 32), stateA, started, started.Add(InteractiveSessionV2MaxLifetime), true)
	if err != nil {
		t.Fatal(err)
	}
	inviteURI, err := FormatInteractiveInviteV2URI(inviteValue)
	if err != nil {
		t.Fatal(err)
	}
	parsedInvite, err := ParseInteractiveInviteV2URI(inviteURI, started.Add(19*time.Minute))
	if err != nil {
		t.Fatalf("20-minute Invite interaction window was not preserved: %v", err)
	}

	acceptAt := started.Add(19 * time.Minute)
	stateB := interactiveTestState(t, idB, acceptAt, "/ip4/1.1.1.1/udp/4102/quic-v1/p2p/"+idB.String(), "quic-v1")
	acceptValue, err := NewInteractiveAcceptV2(keyB, parsedInvite, stateB, acceptAt)
	if err != nil {
		t.Fatalf("responder could not explicitly accept within the 20-minute stage: %v", err)
	}
	acceptURI, err := FormatInteractiveAcceptV2URI(acceptValue, parsedInvite)
	if err != nil {
		t.Fatal(err)
	}
	decodedAccept, err := DecodeInteractiveAcceptV2URI(acceptURI)
	if err != nil {
		t.Fatal(err)
	}
	if err := VerifyInteractiveAcceptV2(decodedAccept, parsedInvite, acceptAt.Add(19*time.Minute)); err != nil {
		t.Fatalf("initiator could not import Accept during its own 20-minute stage: %v", err)
	}
	if err := VerifyInteractiveAcceptV2(decodedAccept, parsedInvite, acceptAt.Add(20*time.Minute)); err == nil {
		t.Fatal("Accept remained importable beyond its 20-minute interaction deadline")
	}

	refreshAt := acceptAt.Add(25 * time.Minute)
	refreshState := interactiveTestState(t, idA, refreshAt, "/ip4/8.8.4.4/udp/4103/quic-v1/p2p/"+idA.String(), "quic-v1")
	update, err := NewInteractiveCandidateUpdateV2(keyA, parsedInvite, decodedAccept, 1, refreshState, refreshAt)
	if err != nil {
		t.Fatalf("candidate refresh was incorrectly bound to the expired Accept import stage: %v", err)
	}
	updateURI, err := FormatInteractiveCandidateUpdateV2URI(update, parsedInvite, decodedAccept)
	if err != nil {
		t.Fatal(err)
	}
	decodedUpdate, err := DecodeInteractiveCandidateUpdateV2URI(updateURI)
	if err != nil {
		t.Fatal(err)
	}
	if err := VerifyInteractiveCandidateUpdateV2(decodedUpdate, parsedInvite, decodedAccept, idB, refreshAt.Add(time.Second)); err != nil {
		t.Fatalf("fresh signed candidate update did not verify in the same logical session: %v", err)
	}
	if err := VerifyInteractiveCandidateUpdateV2(decodedUpdate, parsedInvite, decodedAccept, idB, time.UnixMilli(decodedUpdate.ExpiresAt)); err == nil {
		t.Fatal("candidate update remained valid at its exact expiry")
	}
}

func TestInteractiveInviteMustUsePostRefreshIssueTime(t *testing.T) {
	started := time.Date(2026, 10, 3, 12, 0, 0, 0, time.UTC)
	refreshedAt := started.Add(2 * time.Second)
	key, id := interactiveTestKey(t)
	candidate := candidateForTest(t, id, "/ip4/8.8.8.8/udp/4101/quic-v1/p2p/", "quic-v1", "ipv4", "identify", "observed-unverified", refreshedAt)
	advanced, err := NewAdvancedInvite(key, "test", []string{"/pornaul/control/1.0.0"}, []string{"quic-v1"}, nil, nil, 1, []InviteCandidate{candidate}, refreshedAt)
	if err != nil {
		t.Fatal(err)
	}
	tooLong, err := NewInteractiveInvite(key, advanced, 1, started)
	if err != nil {
		t.Fatalf("construct pre-refresh regression value: %v", err)
	}
	if _, err := FormatInteractiveInviteURI(tooLong); err == nil {
		t.Fatal("Interactive Invite accepted a pre-refresh issue time that extends beyond the Advanced Invite lifetime")
	}
	current, err := NewInteractiveInvite(key, advanced, 1, refreshedAt)
	if err != nil {
		t.Fatalf("Interactive Invite rejected the post-refresh issue time: %v", err)
	}
	if _, err := FormatInteractiveInviteURI(current); err != nil {
		t.Fatalf("post-refresh Interactive Invite did not serialize: %v", err)
	}
}

func TestInteractiveParserRejectsMalformedWrongTypeAndOversizedMessages(t *testing.T) {
	now := time.Date(2026, 10, 3, 12, 0, 0, 0, time.UTC)
	for _, raw := range []string{
		"not-an-invite",
		"prnlconnect://session/v1/accept/AAAA",
		"prnlconnect://session/v1/invite/AAAA?unexpected=true",
		"prnlconnect://session/v1/invite/" + strings.Repeat("A", InteractiveSessionMaxBytes),
	} {
		if _, err := ParseInteractiveInviteURI(raw, now); err == nil {
			t.Fatalf("malformed or oversized Interactive Invite was accepted: prefix=%q", raw[:min(len(raw), 48)])
		}
	}
}

func TestInteractiveMessagesRejectTamperingWrongIdentityAndReplayWindowExpiry(t *testing.T) {
	now := time.Date(2026, 10, 3, 12, 0, 0, 0, time.UTC)
	keyA, idA := interactiveTestKey(t)
	keyB, idB := interactiveTestKey(t)
	keyC, _ := interactiveTestKey(t)
	value := interactiveTestInvite(t, keyA, idA, now, "/ip4/8.8.8.8/tcp/4101/p2p/"+idA.String())
	uri, err := FormatInteractiveInviteURI(value)
	if err != nil {
		t.Fatal(err)
	}
	replacement := "A"
	if strings.HasSuffix(uri, replacement) {
		replacement = "B"
	}
	tampered := uri[:len(uri)-1] + replacement
	if _, err := ParseInteractiveInviteURI(tampered, now); err == nil {
		t.Fatal("tampered invitation was accepted")
	}
	if _, err := ParseInteractiveInviteURI(uri, now.Add(InteractiveSessionLifetime+time.Second)); err == nil {
		t.Fatal("expired Invite was accepted")
	}
	if _, err := ParseInteractiveInviteURI(uri, now.Add(-3*time.Minute)); err == nil {
		t.Fatal("excessive clock skew was accepted")
	}

	wrongAcceptState := interactiveTestState(t, idB, now, "/ip4/1.1.1.1/tcp/4102/p2p/"+idB.String(), "tcp")
	answer, err := NewInteractiveAccept(keyB, value, wrongAcceptState, now.Add(time.Second))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := NewInteractiveConfirm(keyC, value, answer, now.Add(2*time.Second)); err == nil {
		t.Fatal("wrong initiator identity was accepted")
	}
	wrongInvite := value
	wrongInvite.SessionID = strings.Repeat("a", 32)
	if err := VerifyInteractiveAccept(answer, wrongInvite, now.Add(2*time.Second)); err == nil {
		t.Fatal("Accept bound to a different Invite was accepted")
	}

	_ = peer.ID(idA)
}

func TestInteractiveCandidateScopeAndFakeClockExpiry(t *testing.T) {
	now := time.Date(2026, 10, 3, 12, 0, 0, 0, time.UTC)
	key, id := interactiveTestKey(t)
	localCandidate := "/ip4/127.0.0.1/tcp/4101/p2p/" + id.String()
	state := interactiveTestState(t, id, now, localCandidate, "tcp")
	state.Diagnostic = true
	state.Candidates[0].ExpiresAt = now.Add(time.Minute).UnixMilli()
	state.Candidates[0].Source = "diagnostic"
	state.Candidates[0].Claim = "diagnostic-loopback"
	value, err := NewInteractiveInviteFromState(key, strings.Repeat("b", 32), state, now, now.Add(time.Minute))
	if err != nil {
		t.Fatalf("explicit loopback diagnostic state rejected: %v", err)
	}
	if err := VerifyInteractiveInvite(value, now.Add(61*time.Second)); err == nil {
		t.Fatal("expired diagnostic candidate was accepted")
	}

	state.Diagnostic = false
	state.Candidates[0].Source = "listener"
	state.Candidates[0].Claim = "observed-unverified"
	if _, err := NewInteractiveInviteFromState(key, strings.Repeat("c", 32), state, now, now.Add(time.Minute)); err == nil {
		t.Fatal("loopback candidate was accepted outside diagnostic mode")
	}

	state.Diagnostic = true
	state.Candidates[0].Multiaddr = "/ip4/10.20.30.40/tcp/4101/p2p/" + id.String()
	if _, err := NewInteractiveInviteFromState(key, strings.Repeat("d", 32), state, now, now.Add(time.Minute)); err == nil {
		t.Fatal("diagnostic mode allowed a non-loopback private endpoint")
	}
}

func TestInteractiveRelayCandidateRequiresFreshPublicReservationPath(t *testing.T) {
	now := time.Date(2026, 10, 3, 12, 0, 0, 0, time.UTC)
	key, id := interactiveTestKey(t)
	_, relayID := interactiveTestKey(t)
	address := "/ip4/8.8.4.4/tcp/4001/p2p/" + relayID.String() + "/p2p-circuit/p2p/" + id.String()
	state := interactiveTestState(t, id, now, address, "relay-v2")
	state.Candidates[0].Source = "relay-reservation"
	state.Candidates[0].Claim = "active-relay-unverified"
	value, err := NewInteractiveInviteFromState(key, strings.Repeat("e", 32), state, now, now.Add(InteractiveSessionLifetime))
	if err != nil {
		t.Fatalf("fresh public relay candidate rejected: %v", err)
	}
	uri, err := FormatInteractiveInviteURI(value)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ParseInteractiveInviteURI(uri, now.Add(time.Second)); err != nil {
		t.Fatalf("round-trip relay candidate rejected: %v", err)
	}

	private := state
	private.Candidates = slices.Clone(state.Candidates)
	private.Candidates[0].Multiaddr = strings.Replace(address, "/ip4/8.8.4.4/", "/ip4/10.0.0.2/", 1)
	if _, err := NewInteractiveInviteFromState(key, strings.Repeat("f", 32), private, now, now.Add(InteractiveSessionLifetime)); err == nil {
		t.Fatal("private relay endpoint was accepted")
	}

	wrongPeer := state
	wrongPeer.Candidates = slices.Clone(state.Candidates)
	wrongPeer.Candidates[0].Multiaddr = strings.Replace(address, "/p2p/"+id.String(), "/p2p/"+relayID.String(), 1)
	if _, err := NewInteractiveInviteFromState(key, strings.Repeat("0", 32), wrongPeer, now, now.Add(InteractiveSessionLifetime)); err == nil {
		t.Fatal("relay candidate with an incorrect destination Peer ID was accepted")
	}
}

func interactiveTestKey(t *testing.T) (libcrypto.PrivKey, peer.ID) {
	t.Helper()
	key, _, err := libcrypto.GenerateEd25519Key(nil)
	if err != nil {
		t.Fatal(err)
	}
	id, err := peer.IDFromPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	return key, id
}

func interactiveTestInvite(t *testing.T, key libcrypto.PrivKey, id peer.ID, now time.Time, address string) InteractiveInvite {
	t.Helper()
	state := interactiveTestState(t, id, now, address, "tcp")
	value, err := NewInteractiveInviteFromState(key, strings.Repeat("1", 32), state, now, now.Add(InteractiveSessionLifetime))
	if err != nil {
		t.Fatal(err)
	}
	return value
}

func interactiveTestState(t *testing.T, id peer.ID, now time.Time, address, transport string) InteractiveCandidateState {
	t.Helper()
	family := "ipv4"
	state := InteractiveCandidateState{PeerID: id.String(), NetworkID: InteractiveNetworkID, AppVersion: "v0.5.13.3", Protocols: []string{"/pornaul/control/1.0.0"},
		Transports: []string{transport}, Capabilities: []string{}, ProxyProtocols: []string{}, Revision: 7, NetworkEpoch: 2,
		Candidates: []InviteCandidate{{Multiaddr: address, Transport: transport, Family: family, Source: "listener", Claim: "observed-unverified",
			ObservedAt: now.UnixMilli(), ExpiresAt: now.Add(9 * time.Minute).UnixMilli()}}}
	return state
}
