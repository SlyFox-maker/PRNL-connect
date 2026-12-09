package coordination

import (
	"crypto/rand"
	"strings"
	"sync"
	"testing"
	"time"

	libcrypto "github.com/libp2p/go-libp2p/core/crypto"
	"github.com/libp2p/go-libp2p/core/peer"

	"github.com/pornaul/pornaul/internal/invite"
)

func v2Key(t *testing.T) (libcrypto.PrivKey, peer.ID) {
	t.Helper()
	key, _, err := libcrypto.GenerateEd25519Key(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	id, err := peer.IDFromPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	return key, id
}

func v2State(id peer.ID) invite.InteractiveCandidateStateV3 {
	return invite.InteractiveCandidateStateV3{
		PeerID: id.String(), NetworkID: invite.InteractiveNetworkID,
		Roles: []string{}, Protocols: []string{}, Transports: []string{},
		Capabilities: []string{}, ProxyProtocols: []string{}, Candidates: []invite.InteractiveCandidateV3{},
	}
}

func v2Session(t *testing.T, now time.Time, ttl time.Duration) (*GrantService, libcrypto.PrivKey, peer.ID, libcrypto.PrivKey, peer.ID, invite.InteractiveInviteV4, invite.InteractiveAcceptV4, invite.InteractiveCoordinatorEntryV4) {
	t.Helper()
	coordinatorKey, coordinatorID := v2Key(t)
	inviterKey, inviterID := v2Key(t)
	responderKey, responderID := v2Key(t)
	service, err := NewGrantService(coordinatorKey, true)
	if err != nil {
		t.Fatal(err)
	}
	sessionID, challenge, err := invite.NewInteractiveInviteV4Session()
	if err != nil {
		t.Fatal(err)
	}
	coordinatorCandidate := invite.InteractiveCandidateV3{
		ObservationID: "101112131415161718191a1b1c1d1e1f",
		Multiaddr:     "/ip4/9.9.9.9/udp/4403/quic-v1/p2p/" + coordinatorID.String(),
		Transport:     "quic-v1", Family: "ipv4", Source: "listener",
		Claim: "observed-unverified", NetworkGeneration: 4, SocketGeneration: 2,
	}
	entry, err := service.IssueEntry(inviterID, sessionID, challenge, ttl, 4, []invite.InteractiveCandidateV3{coordinatorCandidate}, now)
	if err != nil {
		t.Fatal(err)
	}
	inviteValue, err := invite.NewInteractiveInviteV4(inviterKey, sessionID, challenge, v2State(inviterID), []invite.InteractiveCoordinatorEntryV4{entry})
	if err != nil {
		t.Fatal(err)
	}
	acceptValue, err := invite.NewInteractiveAcceptV4(responderKey, inviteValue, v2State(responderID))
	if err != nil {
		t.Fatal(err)
	}
	return service, inviterKey, inviterID, responderKey, responderID, inviteValue, acceptValue, entry
}

func v2Authorization(t *testing.T, key libcrypto.PrivKey, responder, coordinator peer.ID, entry invite.InteractiveCoordinatorEntryV4, inviteValue invite.InteractiveInviteV4, accept invite.InteractiveAcceptV4) ParticipantAuthorizationV2 {
	t.Helper()
	authorization, err := NewParticipantAuthorizationV2(key, responder, coordinator, entry.PermitID, inviteValue, accept)
	if err != nil {
		t.Fatal(err)
	}
	return authorization
}

func TestCoordinationV2GrantIsOptInRecipientBoundAndOneUse(t *testing.T) {
	now := time.Now()
	service, inviterKey, inviterID, _, responderID, inviteValue, acceptValue, entry := v2Session(t, now, 10*time.Minute)
	coordinatorKey := service.key
	coordinatorID := service.id
	disabled, err := NewGrantService(coordinatorKey, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := disabled.IssueEntry(inviterID, inviteValue.SessionID, inviteValue.InitiatorChallenge, time.Minute, 4, entry.Candidates, now); err == nil {
		t.Fatal("coordinator issued an entry without explicit opt-in")
	}
	authorization := v2Authorization(t, inviterKey, responderID, coordinatorID, entry, inviteValue, acceptValue)
	grant, err := service.Authorize(inviterID, authorization, inviteValue, acceptValue, 4, now)
	if err != nil {
		t.Fatal(err)
	}
	if err := VerifyGrantV2(grant, responderID, coordinatorID); err != nil {
		t.Fatalf("signed grant was not recipient-bound: %v", err)
	}
	if err := VerifyGrantForSessionV2(grant, inviteValue, acceptValue); err != nil {
		t.Fatalf("signed grant did not match the exact v4 session: %v", err)
	}
	otherInvite := inviteValue
	otherInvite.SessionID = strings.Repeat("f", 32)
	if err := VerifyGrantForSessionV2(grant, otherInvite, acceptValue); err == nil {
		t.Fatal("grant was accepted for a different Invite session")
	}
	if err := VerifyGrantV2(grant, inviterID, coordinatorID); err == nil {
		t.Fatal("grant was accepted for the wrong recipient")
	}
	if err := service.ConsumeGrant(responderID, grant, 4, now); err != nil {
		t.Fatal(err)
	}
	if err := service.ConsumeGrant(responderID, grant, 4, now); err == nil {
		t.Fatal("grant replay was accepted")
	}
	if err := service.ConsumeGrant(responderID, grant, 5, now); err == nil {
		t.Fatal("grant remained valid after coordinator network generation changed")
	}
}

func TestCoordinationV2AuthorizationRequiresSignedAcceptAndConfirmedIdentity(t *testing.T) {
	now := time.Now()
	service, inviterKey, inviterID, _, responderID, inviteValue, acceptValue, entry := v2Session(t, now, time.Minute)
	authorization := v2Authorization(t, inviterKey, responderID, service.id, entry, inviteValue, acceptValue)
	if _, err := NewParticipantAuthorizationV2(inviterKey, inviterID, service.id, entry.PermitID, inviteValue, acceptValue); err == nil {
		t.Fatal("authorization accepted a confirmed identity different from the signed Accept responder")
	}
	wrongRemote, _ := v2Key(t)
	wrongRemoteID, _ := peer.IDFromPrivateKey(wrongRemote)
	if _, err := service.Authorize(wrongRemoteID, authorization, inviteValue, acceptValue, 4, now); err == nil {
		t.Fatal("authorization accepted a stream from a non-inviter")
	}
	modified := acceptValue
	modified.ResponderChallenge = strings.Repeat("0", 64)
	if _, err := service.Authorize(inviterID, authorization, inviteValue, modified, 4, now); err == nil {
		t.Fatal("coordinator accepted a modified signed Accept")
	}
	modifiedAuthorization := authorization
	modifiedAuthorization.Responder = inviterID.String()
	if _, err := service.Authorize(inviterID, modifiedAuthorization, inviteValue, acceptValue, 4, now); err == nil {
		t.Fatal("coordinator accepted authorization for a different responder")
	}
}

func TestCoordinationV2PermitExpiryGenerationAndRestartInvalidation(t *testing.T) {
	now := time.Now()
	service, inviterKey, inviterID, _, responderID, inviteValue, acceptValue, entry := v2Session(t, now, time.Second)
	authorization := v2Authorization(t, inviterKey, responderID, service.id, entry, inviteValue, acceptValue)
	if _, err := service.Authorize(inviterID, authorization, inviteValue, acceptValue, 5, now); err == nil {
		t.Fatal("coordinator accepted a permit from a stale network generation")
	}
	if _, err := service.Authorize(inviterID, authorization, inviteValue, acceptValue, 4, now.Add(2*time.Second)); err == nil {
		t.Fatal("coordinator accepted an expired permit")
	}
	restarted, err := NewGrantService(service.key, true)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := restarted.Authorize(inviterID, authorization, inviteValue, acceptValue, 4, now); err == nil {
		t.Fatal("new coordinator process accepted volatile state from before restart")
	}
	service.Close()
	if service.Enabled() {
		t.Fatal("closed grant service still reports coordinator opt-in as active")
	}
	if _, err := service.Authorize(inviterID, authorization, inviteValue, acceptValue, 4, now); err == nil {
		t.Fatal("closed grant service accepted authorization")
	}
}

func TestCoordinationV2BoundsPermitsPerInviter(t *testing.T) {
	now := time.Now()
	service, _, inviterID, _, _, _, _, entry := v2Session(t, now, time.Minute)
	for i := 0; i < V2MaxPermitsPerPeer-1; i++ {
		sessionID, challenge, err := invite.NewInteractiveInviteV4Session()
		if err != nil {
			t.Fatal(err)
		}
		candidate := entry.Candidates[0]
		candidate.ObservationID = strings.Repeat("a", 30) + "0" + string(rune('0'+i))
		if _, err := service.IssueEntry(inviterID, sessionID, challenge, time.Minute, 4, []invite.InteractiveCandidateV3{candidate}, now); err != nil {
			t.Fatalf("entry %d: %v", i, err)
		}
	}
	sessionID, challenge, err := invite.NewInteractiveInviteV4Session()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := service.IssueEntry(inviterID, sessionID, challenge, time.Minute, 4, entry.Candidates, now); err == nil {
		t.Fatal("per-inviter permit limit was not enforced")
	}
}

func TestCoordinationV2GrantSignatureRejectsTampering(t *testing.T) {
	now := time.Now()
	service, inviterKey, inviterID, _, responderID, inviteValue, acceptValue, entry := v2Session(t, now, time.Minute)
	authorization := v2Authorization(t, inviterKey, responderID, service.id, entry, inviteValue, acceptValue)
	grant, err := service.Authorize(inviterID, authorization, inviteValue, acceptValue, 4, now)
	if err != nil {
		t.Fatal(err)
	}
	grant.SessionID = "ffffffffffffffffffffffffffffffff"
	if err := VerifyGrantV2(grant, responderID, service.id); err == nil {
		t.Fatal("tampered grant was accepted")
	}
}

func TestCoordinationV2ConcurrentAuthorizationAndRedemptionAreSingleUse(t *testing.T) {
	now := time.Now()
	service, inviterKey, inviterID, _, responderID, inviteValue, acceptValue, entry := v2Session(t, now, time.Minute)
	authorization := v2Authorization(t, inviterKey, responderID, service.id, entry, inviteValue, acceptValue)
	const workers = 16
	var wg sync.WaitGroup
	var mu sync.Mutex
	var grants []GrantV2
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			grant, err := service.Authorize(inviterID, authorization, inviteValue, acceptValue, 4, now)
			if err == nil {
				mu.Lock()
				grants = append(grants, grant)
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	if len(grants) != 1 {
		t.Fatalf("successful concurrent authorizations=%d, want 1", len(grants))
	}
	var redeemed int
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := service.ConsumeGrant(responderID, grants[0], 4, now); err == nil {
				mu.Lock()
				redeemed++
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	if redeemed != 1 {
		t.Fatalf("successful concurrent grant redemptions=%d, want 1", redeemed)
	}
}
