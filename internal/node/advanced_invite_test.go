package node

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/libp2p/go-libp2p/core/crypto"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/multiformats/go-multiaddr"
	"github.com/pornaul/pornaul/internal/invite"
)

func TestAdvancedInviteCollectorDoesNotExportPrivateListeners(t *testing.T) {
	key, _, err := crypto.GenerateEd25519Key(nil)
	if err != nil {
		t.Fatal(err)
	}
	n, err := StartWithOptions(context.Background(), key, Options{
		ListenAddresses: []string{"/ip4/127.0.0.1/tcp/0", "/ip4/0.0.0.0/udp/0/quic-v1"},
		STUNMode:        "disabled", RelayMode: "disabled", DisableHolePunching: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = n.Close() })
	_, err = n.CreateAdvancedInvite()
	if err == nil || !strings.Contains(err.Error(), "no eligible public candidate") {
		t.Fatalf("collector result = %v; want no eligible public candidate", err)
	}
}

func TestAdvancedInviteCollectorUsesFreshIdentifyEvidenceAndInvalidatesOldGeneration(t *testing.T) {
	key, _, err := crypto.GenerateEd25519Key(nil)
	if err != nil {
		t.Fatal(err)
	}
	observerKey, _, err := crypto.GenerateEd25519Key(nil)
	if err != nil {
		t.Fatal(err)
	}
	observerID, err := peer.IDFromPrivateKey(observerKey)
	if err != nil {
		t.Fatal(err)
	}
	n, err := StartWithOptions(context.Background(), key, Options{
		ListenAddresses: []string{"/ip4/127.0.0.1/tcp/0"}, STUNMode: "disabled", RelayMode: "disabled", DisableHolePunching: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = n.Close() })
	now := time.Now()
	observed, err := multiaddr.NewMultiaddr("/ip4/8.8.8.8/tcp/4101")
	if err != nil {
		t.Fatal(err)
	}
	n.reachability.observeOnSocket(observed, observerID, tcpTransport, "", 0, now)
	value, err := n.CreateAdvancedInvite()
	if err != nil {
		t.Fatalf("fresh own Identify observation did not produce an invite: %v", err)
	}
	if err := invite.VerifyAdvancedInvite(value, time.Now()); err != nil {
		t.Fatalf("collector produced an invalid signed envelope: %v", err)
	}
	if len(value.Candidates) != 1 || value.Candidates[0].Source != "identify" || value.Candidates[0].Claim != "observed-unverified" || value.Candidates[0].NetworkEpoch != 0 {
		t.Fatalf("collector altered Identify provenance: %+v", value.Candidates)
	}
	n.reachability.setNetworkGeneration(1)
	if _, err := n.CreateAdvancedInvite(); err == nil || !strings.Contains(err.Error(), "no eligible public candidate") {
		t.Fatalf("old-generation observation remained eligible: %v", err)
	}
}

func TestAdvancedInviteCandidateRankingIsDeterministicAndDiverse(t *testing.T) {
	candidates := make([]invite.InviteCandidate, 0, 20)
	for index := 0; index < 20; index++ {
		family, transport, source, claim := "ipv4", "tcp", "identify", "observed-unverified"
		if index%2 != 0 {
			family, transport, source, claim = "ipv6", "quic-v1", "autonat", "confirmed-for-address"
		}
		if index == 2 {
			transport, source, claim = "relay-v2", "relay-reservation", "active-relay-unverified"
		}
		candidates = append(candidates, invite.InviteCandidate{Multiaddr: fmt.Sprintf("candidate-%02d", index), Family: family, Transport: transport, Source: source, Claim: claim, ObservedAt: int64(100 - index)})
	}
	first := rankInviteCandidates(slices.Clone(candidates))
	second := rankInviteCandidates(slices.Clone(candidates))
	if len(first) != invite.AdvancedInviteMaxCandidates || !slices.EqualFunc(first, second, func(a, b invite.InviteCandidate) bool { return a == b }) {
		t.Fatalf("candidate cap/order are unstable: len=%d", len(first))
	}
	families, transports := map[string]bool{}, map[string]bool{}
	for _, candidate := range first {
		families[candidate.Family] = true
		transports[candidate.Transport] = true
	}
	if !families["ipv4"] || !families["ipv6"] || !transports["tcp"] || !transports["quic-v1"] || !transports["relay-v2"] {
		t.Fatalf("candidate cap lost useful family/transport diversity: families=%v transports=%v", families, transports)
	}
}
