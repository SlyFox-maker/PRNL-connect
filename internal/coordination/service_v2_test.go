package coordination

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	libp2p "github.com/libp2p/go-libp2p"
	"github.com/libp2p/go-libp2p/core/host"
	"github.com/libp2p/go-libp2p/core/peer"

	"github.com/pornaul/pornaul/internal/invite"
)

func newV2TestHost(t *testing.T) host.Host {
	t.Helper()
	h, err := libp2p.New(libp2p.ListenAddrStrings("/ip4/127.0.0.1/udp/0/quic-v1"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = h.Close() })
	return h
}

func TestCoordinationV2HostFlowIssuesAndRedeemsConfirmedGrant(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	hostA, hostB, hostC := newV2TestHost(t), newV2TestHost(t), newV2TestHost(t)
	keyA, keyB := hostA.Peerstore().PrivKey(hostA.ID()), hostB.Peerstore().PrivKey(hostB.ID())
	idA, idB := hostA.ID(), hostB.ID()
	keyC := hostC.Peerstore().PrivKey(hostC.ID())
	if err := hostA.Connect(ctx, peer.AddrInfo{ID: hostC.ID(), Addrs: hostC.Addrs()}); err != nil {
		t.Fatal(err)
	}
	grantReceived := make(chan GrantV2, 1)
	serviceC, err := NewV2Service(ctx, hostC, keyC, V2ServiceOptions{
		CoordinatorOptIn:  true,
		NetworkGeneration: func() uint64 { return 7 },
		LocalCandidates: func(context.Context) (uint64, []invite.InteractiveCandidateV3, error) {
			candidate := invite.InteractiveCandidateV3{
				ObservationID: "101112131415161718191a1b1c1d1e1f",
				Multiaddr:     "/ip4/9.9.9.9/udp/4403/quic-v1/p2p/" + hostC.ID().String(),
				Transport:     "quic-v1", Family: "ipv4", Source: "listener", Claim: "observed-unverified",
				NetworkGeneration: 7, SocketGeneration: 2,
			}
			return 7, []invite.InteractiveCandidateV3{candidate}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = serviceC.Close() })
	serviceA, err := NewV2Service(ctx, hostA, keyA, V2ServiceOptions{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = serviceA.Close() })
	var inviteValue invite.InteractiveInviteV4
	var acceptValue invite.InteractiveAcceptV4
	serviceB, err := NewV2Service(ctx, hostB, keyB, V2ServiceOptions{
		ConnectCoordinator: func(ctx context.Context, id peer.ID, _ []invite.InteractiveCandidateV3) error {
			if id != hostC.ID() {
				t.Fatalf("unexpected coordinator %s", id)
			}
			return hostB.Connect(ctx, peer.AddrInfo{ID: hostC.ID(), Addrs: hostC.Addrs()})
		},
		ValidateGrant: func(_ context.Context, remote peer.ID, grant GrantV2) error {
			if remote != hostC.ID() {
				return errors.New("unexpected grant coordinator")
			}
			return VerifyGrantForSessionV2(grant, inviteValue, acceptValue)
		},
		HandleGrant: func(_ context.Context, remote peer.ID, grant GrantV2) error {
			if remote != hostC.ID() {
				return errors.New("unexpected grant coordinator")
			}
			grantReceived <- grant
			return nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = serviceB.Close() })

	sessionID, challenge, err := invite.NewInteractiveInviteV4Session()
	if err != nil {
		t.Fatal(err)
	}
	entry, err := serviceA.RequestEntry(ctx, hostC.ID(), sessionID, challenge)
	if err != nil {
		t.Fatal(err)
	}
	inviteValue, err = invite.NewInteractiveInviteV4(keyA, sessionID, challenge, v2State(idA), []invite.InteractiveCoordinatorEntryV4{entry})
	if err != nil {
		t.Fatal(err)
	}
	acceptValue, err = invite.NewInteractiveAcceptV4(keyB, inviteValue, v2State(idB))
	if err != nil {
		t.Fatal(err)
	}
	if ready, err := serviceB.AwaitGrant(ctx, entry, inviteValue, acceptValue); err != nil || ready {
		t.Fatalf("await should register pending before confirmation: ready=%v err=%v", ready, err)
	}
	if err := serviceA.Authorize(ctx, hostC.ID(), idB, inviteValue, acceptValue); err != nil {
		t.Fatal(err)
	}
	var delivered GrantV2
	select {
	case grant := <-grantReceived:
		delivered = grant
		if grant.Responder != idB.String() || grant.Inviter != idA.String() || grant.Coordinator != hostC.ID().String() {
			t.Fatalf("grant has wrong participant binding: %+v", grant)
		}
	case <-ctx.Done():
		t.Fatal("responder did not receive the authorized grant")
	}
	if err := serviceC.grants.ConsumeGrant(idB, delivered, 7, time.Now()); err == nil {
		t.Fatal("coordinator accepted a replayed grant")
	}
}

func TestCoordinationV2RejectsEntryRequestWithoutCoordinatorOptIn(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	hostA, hostC := newV2TestHost(t), newV2TestHost(t)
	keyA := hostA.Peerstore().PrivKey(hostA.ID())
	keyC := hostC.Peerstore().PrivKey(hostC.ID())
	serviceC, err := NewV2Service(ctx, hostC, keyC, V2ServiceOptions{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = serviceC.Close() })
	serviceA, err := NewV2Service(ctx, hostA, keyA, V2ServiceOptions{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = serviceA.Close() })
	if err := hostA.Connect(ctx, peer.AddrInfo{ID: hostC.ID(), Addrs: hostC.Addrs()}); err != nil {
		t.Fatal(err)
	}
	sessionID, challenge, err := invite.NewInteractiveInviteV4Session()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := serviceA.RequestEntry(ctx, hostC.ID(), sessionID, challenge); err == nil {
		t.Fatal("opt-out coordinator issued an Invite entry")
	}
}

func TestCoordinationV2PreconfirmationMessagesContainNoCandidateArtifacts(t *testing.T) {
	await, err := json.Marshal(v2WireMessage{Type: "await", SessionID: strings.Repeat("1", 32), PermitID: strings.Repeat("2", 32)})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(await), "invite") || strings.Contains(string(await), "accept") || strings.Contains(string(await), "candidate") {
		t.Fatalf("preconfirmation wait message contains session artifacts: %s", await)
	}
	authorization, err := json.Marshal(v2WireMessage{Type: "authorize", SessionID: strings.Repeat("1", 32), PermitID: strings.Repeat("2", 32), Authorization: &ParticipantAuthorizationV2{Protocol: string(ProtocolV2ID)}})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(authorization), "invite\"") || strings.Contains(string(authorization), "accept\"") || strings.Contains(string(authorization), "candidates") {
		t.Fatalf("authorization envelope disclosed Invite or Accept before envelope validation: %s", authorization)
	}
}
