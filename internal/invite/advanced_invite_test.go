package invite

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/libp2p/go-libp2p/core/crypto"
	"github.com/libp2p/go-libp2p/core/peer"
)

func TestAdvancedInviteCanonicalSignedRoundTrip(t *testing.T) {
	key, _, err := crypto.GenerateEd25519Key(nil)
	if err != nil {
		t.Fatal(err)
	}
	id, err := peer.IDFromPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	value := candidateForTest(t, id, "/ip4/8.8.8.8/tcp/4101/p2p/", "tcp", "ipv4", "listener", "observed-unverified", now)
	invite, err := NewAdvancedInvite(key, "test", []string{"/pornaul/control/1.0.0"}, []string{"tcp"}, []string{"discovery"}, nil, 7, []InviteCandidate{value}, now)
	if err != nil {
		t.Fatal(err)
	}
	uri, err := FormatAdvancedInviteURI(invite)
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := ParseAdvancedInviteURI(uri, now.Add(time.Second))
	if err != nil {
		t.Fatal(err)
	}
	if parsed.PeerID != id.String() || len(parsed.UsableCandidates(now.Add(time.Second))) != 1 {
		t.Fatalf("round-trip invite = %+v", parsed)
	}
	firstJSON, err := json.Marshal(invite)
	if err != nil {
		t.Fatal(err)
	}
	secondJSON, err := json.Marshal(invite)
	if err != nil {
		t.Fatal(err)
	}
	if string(firstJSON) != string(secondJSON) {
		t.Fatal("canonical envelope serialization is unstable")
	}
	publicKey := key.GetPublic()
	signature, err := base64.RawURLEncoding.DecodeString(invite.Signature)
	if err != nil {
		t.Fatal(err)
	}
	unsignedPayload, err := json.Marshal(invite.payload())
	if err != nil {
		t.Fatal(err)
	}
	valid, err := publicKey.Verify(unsignedPayload, signature)
	if err != nil {
		t.Fatal(err)
	}
	if valid {
		t.Fatal("domain-separated signature also verified without its domain prefix")
	}
	encoded := strings.TrimPrefix(uri, "prnlconnect://invite/v2/")
	body, err := base64.RawURLEncoding.DecodeString(encoded)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(body), "PRIVATE KEY") || strings.Contains(uri, "identity.key") {
		t.Fatal("invite contains private identity or profile data")
	}
}

func TestAdvancedInvitePeerAssistedAndExternalSTUNSourcesRoundTrip(t *testing.T) {
	key, _, err := crypto.GenerateEd25519Key(nil)
	if err != nil {
		t.Fatal(err)
	}
	id, err := peer.IDFromPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Millisecond)
	peerAssisted := candidateForTest(t, id, "/ip4/8.8.8.8/udp/4101/quic-v1/p2p/", "quic-v1", "ipv4", "peer-assisted", "observed-unverified", now)
	external := candidateForTest(t, id, "/ip4/9.9.9.9/udp/4102/quic-v1/p2p/", "quic-v1", "ipv4", "external-stun", "observed-unverified", now)
	value, err := NewAdvancedInvite(key, "test", []string{"/pornaul/control/1.0.0"}, []string{"quic-v1"}, nil, nil, 1, []InviteCandidate{peerAssisted, external}, now)
	if err != nil {
		t.Fatal(err)
	}
	uri, err := FormatAdvancedInviteURI(value)
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := ParseAdvancedInviteURI(uri, now.Add(time.Second))
	if err != nil || parsed.Candidates[0].Source != "peer-assisted" || parsed.Candidates[1].Source != "external-stun" {
		t.Fatalf("candidate sources did not round-trip: %+v, %v", parsed.Candidates, err)
	}
	parsed.Candidates[1].Source = "identify"
	if err := VerifyAdvancedInvite(parsed, now); err == nil {
		t.Fatal("tampered external candidate source was accepted")
	}
}

func TestAdvancedInviteRejectsTamperingKeyMismatchAndNonCanonicalJSON(t *testing.T) {
	key, _, err := crypto.GenerateEd25519Key(nil)
	if err != nil {
		t.Fatal(err)
	}
	id, err := peer.IDFromPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Millisecond)
	candidate := candidateForTest(t, id, "/ip4/8.8.8.8/tcp/4101/p2p/", "tcp", "ipv4", "listener", "observed-unverified", now)
	invite, err := NewAdvancedInvite(key, "test", []string{"/pornaul/control/1.0.0"}, []string{"tcp"}, nil, nil, 1, []InviteCandidate{candidate}, now)
	if err != nil {
		t.Fatal(err)
	}
	uri, err := FormatAdvancedInviteURI(invite)
	if err != nil {
		t.Fatal(err)
	}
	encoded := strings.TrimPrefix(uri, "prnlconnect://invite/v2/")
	body, err := base64.RawURLEncoding.DecodeString(encoded)
	if err != nil {
		t.Fatal(err)
	}
	modified := strings.Replace(string(body), `"app_version":"test"`, `"app_version":"evil"`, 1)
	if modified == string(body) {
		t.Fatal("test fixture did not modify payload")
	}
	if _, err := ParseAdvancedInviteURI("prnlconnect://invite/v2/"+base64.RawURLEncoding.EncodeToString([]byte(modified)), now); err == nil || !strings.Contains(err.Error(), "signature") {
		t.Fatalf("tampered invite error = %v", err)
	}
	pretty := string(body[:len(body)-1]) + " }"
	if _, err := ParseAdvancedInviteURI("prnlconnect://invite/v2/"+base64.RawURLEncoding.EncodeToString([]byte(pretty)), now); err == nil || !strings.Contains(err.Error(), "canonical") {
		t.Fatalf("non-canonical invite error = %v", err)
	}
	other, _, err := crypto.GenerateEd25519Key(nil)
	if err != nil {
		t.Fatal(err)
	}
	invite.PublicKey = base64.RawURLEncoding.EncodeToString(mustMarshalPublicKey(t, other.GetPublic()))
	if err := VerifyAdvancedInvite(invite, now); err == nil || !strings.Contains(err.Error(), "Peer ID") {
		t.Fatalf("public key mismatch error = %v", err)
	}
}

func TestAdvancedInviteExpiryAndCandidateFreshnessAreIndependent(t *testing.T) {
	key, _, err := crypto.GenerateEd25519Key(nil)
	if err != nil {
		t.Fatal(err)
	}
	id, err := peer.IDFromPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Millisecond)
	issued := now.Add(-20 * time.Minute)
	candidate := candidateForTest(t, id, "/ip4/8.8.8.8/tcp/4101/p2p/", "tcp", "ipv4", "listener", "observed-unverified", issued)
	invite, err := NewAdvancedInvite(key, "test", []string{"/pornaul/control/1.0.0"}, []string{"tcp"}, nil, nil, 1, []InviteCandidate{candidate}, issued)
	if err != nil {
		t.Fatal(err)
	}
	if got := len(invite.UsableCandidates(now)); got != 0 {
		t.Fatalf("expired candidates usable = %d", got)
	}
	if err := VerifyAdvancedInvite(invite, now); err == nil || !strings.Contains(err.Error(), "expired") {
		t.Fatalf("expired invite error = %v", err)
	}
}

func TestAdvancedInviteClockSkewAndDelayedCandidateExpiry(t *testing.T) {
	key, _, err := crypto.GenerateEd25519Key(nil)
	if err != nil {
		t.Fatal(err)
	}
	id, err := peer.IDFromPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Millisecond)
	issued := now.Add(time.Minute)
	candidate := candidateForTest(t, id, "/ip4/8.8.8.8/tcp/4101/p2p/", "tcp", "ipv4", "listener", "observed-unverified", now.Add(-12*time.Minute))
	candidate.ExpiresAt = now.Add(-time.Minute).UnixMilli()
	value, err := NewAdvancedInvite(key, "test", []string{"/pornaul/control/1.0.0"}, []string{"tcp"}, nil, nil, 1, []InviteCandidate{candidate}, issued)
	if err != nil {
		t.Fatal(err)
	}
	if err := VerifyAdvancedInvite(value, now); err != nil {
		t.Fatalf("one-minute clock skew was rejected: %v", err)
	}
	if len(value.UsableCandidates(now)) != 0 {
		t.Fatal("delayed import revived an expired candidate")
	}
	if err := VerifyAdvancedInvite(value, issued.Add(AdvancedInviteLifetime+time.Second)); err == nil || !strings.Contains(err.Error(), "expired") {
		t.Fatalf("expired invitation error = %v", err)
	}
}

func TestAdvancedInviteRejectsPrivateAndUnsupportedCandidates(t *testing.T) {
	key, _, err := crypto.GenerateEd25519Key(nil)
	if err != nil {
		t.Fatal(err)
	}
	id, err := peer.IDFromPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Millisecond)
	tests := []struct{ name, address, transport string }{
		{"private", "/ip4/192.168.1.2/tcp/4101/p2p/", "tcp"},
		{"loopback", "/ip4/127.0.0.1/tcp/4101/p2p/", "tcp"},
		{"plain udp", "/ip4/8.8.8.8/udp/4101/p2p/", "udp"},
		{"transport mismatch", "/ip4/8.8.8.8/udp/4101/quic-v1/p2p/", "tcp"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			candidate := candidateForTest(t, id, test.address, test.transport, "ipv4", "listener", "observed-unverified", now)
			if _, err := NewAdvancedInvite(key, "test", []string{"/pornaul/control/1.0.0"}, []string{test.transport}, nil, nil, 1, []InviteCandidate{candidate}, now); err == nil {
				t.Fatal("accepted an invalid candidate")
			}
		})
	}
}

func TestAdvancedInviteAcceptsIPv6QUICAndPublicRelayHints(t *testing.T) {
	key, _, err := crypto.GenerateEd25519Key(nil)
	if err != nil {
		t.Fatal(err)
	}
	id, err := peer.IDFromPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	relayKey, _, err := crypto.GenerateEd25519Key(nil)
	if err != nil {
		t.Fatal(err)
	}
	relayID, err := peer.IDFromPrivateKey(relayKey)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Millisecond)
	candidates := []InviteCandidate{
		candidateForTest(t, id, "/ip6/2001:4860:4860::8888/udp/4102/quic-v1/p2p/", "quic-v1", "ipv6", "identify", "observed-unverified", now),
		candidateForTest(t, id, "/ip4/8.8.4.4/tcp/5001/p2p/"+relayID.String()+"/p2p-circuit/p2p/", "relay-v2", "ipv4", "relay-reservation", "active-relay-unverified", now),
	}
	if _, err := NewAdvancedInvite(key, "test", []string{"/pornaul/control/1.0.0"}, []string{"quic-v1", "relay-v2"}, nil, nil, 1, candidates, now); err != nil {
		t.Fatalf("valid IPv6 QUIC and Relay candidates rejected: %v", err)
	}
}

func TestAdvancedInviteRejectsUnknownFieldsAndOversizedCandidateSets(t *testing.T) {
	key, _, err := crypto.GenerateEd25519Key(nil)
	if err != nil {
		t.Fatal(err)
	}
	id, err := peer.IDFromPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Millisecond)
	candidate := candidateForTest(t, id, "/ip4/8.8.8.8/tcp/4101/p2p/", "tcp", "ipv4", "listener", "observed-unverified", now)
	tooMany := make([]InviteCandidate, AdvancedInviteMaxCandidates+1)
	for index := range tooMany {
		tooMany[index] = candidate
		tooMany[index].Multiaddr = strings.Replace(candidate.Multiaddr, "/tcp/4101", "/tcp/"+fmt.Sprint(4101+index), 1)
	}
	if _, err := NewAdvancedInvite(key, "test", []string{"/pornaul/control/1.0.0"}, []string{"tcp"}, nil, nil, 1, tooMany, now); err == nil {
		t.Fatal("accepted an oversized candidate set")
	}
	if _, err := ParseAdvancedInviteURI(strings.Repeat("x", AdvancedInviteMaxBytes+1), now); err == nil {
		t.Fatal("accepted an oversized URI")
	}
	value, err := NewAdvancedInvite(key, "test", []string{"/pornaul/control/1.0.0"}, []string{"tcp"}, nil, nil, 1, []InviteCandidate{candidate}, now)
	if err != nil {
		t.Fatal(err)
	}
	uri, err := FormatAdvancedInviteURI(value)
	if err != nil {
		t.Fatal(err)
	}
	encoded := strings.TrimPrefix(uri, "prnlconnect://invite/v2/")
	body, err := base64.RawURLEncoding.DecodeString(encoded)
	if err != nil {
		t.Fatal(err)
	}
	withUnknown := strings.Replace(string(body), `"signature":`, `"unknown":"x","signature":`, 1)
	if withUnknown == string(body) {
		t.Fatal("test fixture did not add an unknown field")
	}
	if _, err := ParseAdvancedInviteURI("prnlconnect://invite/v2/"+base64.RawURLEncoding.EncodeToString([]byte(withUnknown)), now); err == nil {
		t.Fatal("accepted an unknown schema field")
	}
}

func candidateForTest(t *testing.T, id peer.ID, prefix, transport, family, source, claim string, at time.Time) InviteCandidate {
	t.Helper()
	return InviteCandidate{Multiaddr: prefix + id.String(), Transport: transport, Family: family, Source: source, Claim: claim, ObservedAt: at.UnixMilli(), ExpiresAt: at.Add(AdvancedInviteLifetime).UnixMilli(), NetworkEpoch: 1}
}

func mustMarshalPublicKey(t *testing.T, key crypto.PubKey) []byte {
	t.Helper()
	value, err := crypto.MarshalPublicKey(key)
	if err != nil {
		t.Fatal(err)
	}
	return value
}
