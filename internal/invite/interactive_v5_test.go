package invite

import (
	"fmt"
	"strings"
	"testing"
	"time"

	libcrypto "github.com/libp2p/go-libp2p/core/crypto"
	"github.com/libp2p/go-libp2p/core/peer"
)

func v5TestPair(t *testing.T) (inviter, responder libcrypto.PrivKey, inviterID, responderID peer.ID, coreInvite InteractiveInviteV4, coreAccept InteractiveAcceptV4) {
	t.Helper()
	inviter, responder = v3FixedKey(0x71), v3FixedKey(0x72)
	inviterID, _ = peer.IDFromPrivateKey(inviter)
	responderID, _ = peer.IDFromPrivateKey(responder)
	sessionID, challenge, err := NewInteractiveInviteV4Session()
	if err != nil {
		t.Fatal(err)
	}
	stateA := v3TestState(inviter, "8.8.8.8", "4101", "6162636465666768696a6b6c6d6e6f70")
	stateA.Candidates[0].Multiaddr = fmt.Sprintf("/ip4/8.8.8.8/udp/4101/quic-v1/p2p/%s", inviterID)
	stateA.Candidates[0].Transport = "quic-v1"
	stateB := v3TestState(responder, "1.1.1.1", "4202", "7172737475767778797a7b7c7d7e7f80")
	stateB.Candidates[0].Multiaddr = fmt.Sprintf("/ip4/1.1.1.1/udp/4202/quic-v1/p2p/%s", responderID)
	stateB.Candidates[0].Transport = "quic-v1"
	coreInvite, err = NewInteractiveInviteV4(inviter, sessionID, challenge, stateA, nil)
	if err != nil {
		t.Fatal(err)
	}
	coreAccept, err = NewInteractiveAcceptV4(responder, coreInvite, stateB)
	if err != nil {
		t.Fatal(err)
	}
	return
}

func v5TestICE(role, ip string, port uint16) InteractiveICEParametersV5 {
	return InteractiveICEParametersV5{
		Available: true, UsernameFragment: "localUfrag123", Password: "0123456789abcdef0123456789abcdef",
		Candidates: []string{fmt.Sprintf("candidate:1 1 udp 2122260223 %s %d typ host", ip, port)}, Role: role,
		NetworkGeneration: 9, SocketGeneration: 2, TTLMillis: uint32(InteractiveSessionV5ICEMaxTTL / time.Millisecond),
	}
}

func TestInteractiveV5SignedICEExtensionRoundTripAndLegacyV4RemainsUnchanged(t *testing.T) {
	inviter, responder, inviterID, responderID, coreInvite, coreAccept := v5TestPair(t)
	coreInviteURI, err := FormatInteractiveInviteV4URI(coreInvite)
	if err != nil {
		t.Fatal(err)
	}
	inviteValue, err := NewInteractiveInviteV5(inviter, coreInviteURI, v5TestICE("controlling", "8.8.8.8", 4101))
	if err != nil {
		t.Fatal(err)
	}
	inviteURI, err := FormatInteractiveInviteV5URI(inviteValue)
	if err != nil {
		t.Fatal(err)
	}
	parsedInvite, err := ParseInteractiveInviteV5URI(inviteURI)
	if err != nil || parsedInvite.Initiator != inviterID.String() || parsedInvite.ICE.Password == "" {
		t.Fatalf("Invite v5 round trip lost its signed ICE offer: %v", err)
	}
	acceptURIv4, err := FormatInteractiveAcceptV4URI(coreAccept, coreInvite)
	if err != nil {
		t.Fatal(err)
	}
	acceptValue, err := NewInteractiveAcceptV5(responder, inviteURI, acceptURIv4, v5TestICE("controlled", "1.1.1.1", 4202))
	if err != nil {
		t.Fatal(err)
	}
	acceptURI, err := FormatInteractiveAcceptV5URI(acceptValue, inviteURI)
	if err != nil {
		t.Fatal(err)
	}
	parsedAccept, err := ParseInteractiveAcceptV5URI(acceptURI)
	if err != nil || parsedAccept.Responder != responderID.String() {
		t.Fatalf("Accept v5 round trip failed: %v", err)
	}
	if err := VerifyInteractiveAcceptV5(parsedAccept, inviteURI); err != nil {
		t.Fatal(err)
	}
	if err := VerifyInteractiveAcceptV5(parsedAccept, inviteURI+"x"); err == nil {
		t.Fatal("Accept v5 was not bound to the exact Invite URI")
	}
	if InteractiveInviteV5URIType(inviteURI) != "invite" || InteractiveInviteV5URIType(acceptURI) != "accept" {
		t.Fatal("v5 URI type detection failed")
	}
	if _, err := ParseInteractiveInviteV4URI(coreInviteURI); err != nil || InteractiveInviteV4URIType(coreInviteURI) != "invite" {
		t.Fatalf("legacy v4 format changed while adding v5: %v", err)
	}
}

func TestInteractiveV5RejectsTamperingIdentityAndUnboundedICE(t *testing.T) {
	inviter, responder, _, _, coreInvite, coreAccept := v5TestPair(t)
	coreInviteURI, _ := FormatInteractiveInviteV4URI(coreInvite)
	value, err := NewInteractiveInviteV5(inviter, coreInviteURI, v5TestICE("controlling", "8.8.8.8", 4101))
	if err != nil {
		t.Fatal(err)
	}
	value.ICE.Candidates[0] = "candidate:1 1 udp 2122260223 9.9.9.9 4100 typ host"
	if err := VerifyInteractiveInviteV5(value); err == nil {
		t.Fatal("tampered ICE candidate was accepted")
	}
	if _, err := NewInteractiveInviteV5(responder, coreInviteURI, v5TestICE("controlling", "8.8.8.8", 4101)); err == nil {
		t.Fatal("Invite v5 signed by a different identity was accepted")
	}
	if _, err := NewInteractiveInviteV5(inviter, coreInviteURI, InteractiveICEParametersV5{
		Available: true, UsernameFragment: "localUfrag123", Password: "0123456789abcdef0123456789abcdef", Role: "controlling",
		NetworkGeneration: 9, SocketGeneration: 2, TTLMillis: uint32(InteractiveSessionV5ICEMaxTTL/time.Millisecond) + 1,
		Candidates: []string{"candidate:1 1 udp 2122260223 8.8.8.8 4101 typ host"},
	}); err == nil {
		t.Fatal("ICE offer beyond its hard TTL was accepted")
	}
	inviteURI, _ := FormatInteractiveInviteV5URI(value)
	coreAcceptURI, _ := FormatInteractiveAcceptV4URI(coreAccept, coreInvite)
	accept, err := NewInteractiveAcceptV5(responder, inviteURI, coreAcceptURI, v5TestICE("controlled", "1.1.1.1", 4202))
	if err == nil {
		t.Fatal("tampered ICE candidate was accepted while creating Accept v5")
	}
	// A valid extension is then modified after signing; the signature must fail.
	value, _ = NewInteractiveInviteV5(inviter, coreInviteURI, v5TestICE("controlling", "8.8.8.8", 4101))
	inviteURI, _ = FormatInteractiveInviteV5URI(value)
	accept, err = NewInteractiveAcceptV5(responder, inviteURI, coreAcceptURI, v5TestICE("controlled", "1.1.1.1", 4202))
	if err != nil {
		t.Fatal(err)
	}
	accept.Responder = coreInvite.Initiator
	if err := VerifyInteractiveAcceptV5(accept, inviteURI); err == nil {
		t.Fatal("tampered Accept v5 identity was accepted")
	}
}

func TestInteractiveV5AllowsBoundedICEUnavailableFallback(t *testing.T) {
	key, _, _, _, _, coreInvite, _ := v4TestPair(t, false)
	coreURI, _ := FormatInteractiveInviteV4URI(coreInvite)
	value, err := NewInteractiveInviteV5(key, coreURI, InteractiveICEParametersV5{})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(value.CoreInviteURI, InteractiveSessionV4URIPath) || value.ICE.Available {
		t.Fatal("v5 no-ICE fallback changed its base Invite or claimed ICE availability")
	}
	value.ICE.Password = "unexpected"
	if err := VerifyInteractiveInviteV5(value); err == nil {
		t.Fatal("unavailable ICE extension retained a credential")
	}
}
