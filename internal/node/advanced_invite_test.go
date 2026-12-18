package node

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/libp2p/go-libp2p/core/crypto"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/multiformats/go-multiaddr"
	"github.com/pornaul/pornaul/internal/invite"
)

func TestAddAdvancedInviteReturnsTypedErrorForOwnPeerID(t *testing.T) {
	key, _, err := crypto.GenerateEd25519Key(nil)
	if err != nil {
		t.Fatal(err)
	}
	n, err := StartWithOptions(context.Background(), key, Options{
		ListenAddresses: []string{"/ip4/127.0.0.1/tcp/0", "/ip4/127.0.0.1/udp/0/quic-v1"},
		STUNMode:        "disabled", RelayMode: "disabled", DisableHolePunching: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = n.Close() })

	now := time.Now()
	candidate := invite.InviteCandidate{
		Multiaddr: fmt.Sprintf("/ip4/8.8.8.8/tcp/4101/p2p/%s", n.PeerID()),
		Family:    "ipv4", Transport: "tcp", Source: "listener", Claim: "observed-unverified",
		ObservedAt: now.UnixMilli(), ExpiresAt: now.Add(time.Minute).UnixMilli(),
	}
	value, err := invite.NewAdvancedInvite(key, "test", []string{"/pornaul/control/1.0.0"}, []string{"tcp"}, []string{}, []string{}, 1, []invite.InviteCandidate{candidate}, now)
	if err != nil {
		t.Fatalf("create signed self-invite: %v", err)
	}
	if err := n.AddAdvancedInvite(value); !errors.Is(err, ErrSelfAdvancedInvite) {
		t.Fatalf("self-invite error = %v, want ErrSelfAdvancedInvite", err)
	}
}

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

func TestExternalSelfSTUNOnlySignsOnlyFreshExternalSTUNCandidates(t *testing.T) {
	key, _, err := crypto.GenerateEd25519Key(nil)
	if err != nil {
		t.Fatal(err)
	}
	n, err := StartWithOptions(context.Background(), key, Options{
		ListenAddresses: []string{"/ip4/127.0.0.1/udp/0/quic-v1"},
		STUNMode:        "disabled", ExternalSTUN: ExternalSTUNPolicy{Mode: "manual"}, RelayMode: "disabled",
		DisableHolePunching: true, Version: "connectivity-lab-external", ExternalSelfSTUNOnly: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = n.Close() })
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	if err := n.waitForInitialNetworkBaseline(ctx); err != nil {
		cancel()
		t.Fatalf("initial network baseline: %v", err)
	}
	cancel()
	if len(n.stunLocalSockets) == 0 {
		t.Fatal("test Core has no shared QUIC UDP socket")
	}
	now := time.Now()
	generation := n.currentNetworkGeneration(now)
	socketID := n.stunSocketID(0)
	n.externalSTUN.mu.Lock()
	n.externalSTUN.observations[socketID] = ExternalSTUNObservation{
		Endpoint: "/ip4/8.8.8.8/udp/41001/quic-v1", SocketID: socketID,
		SocketGeneration: 1, NetworkGeneration: generation, Checked: now,
		ExpiresAt: now.Add(externalSTUNCandidateTTL), Status: "observed · unverified",
	}
	n.externalSTUN.mu.Unlock()

	advanced, err := n.CreateAdvancedInviteContext(context.Background())
	if err != nil {
		t.Fatalf("create restricted signed candidate snapshot: %v", err)
	}
	uri, err := invite.FormatAdvancedInviteURI(advanced)
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := invite.ParseAdvancedInviteURI(uri, time.Now())
	if err != nil {
		t.Fatalf("verify signed restricted snapshot: %v", err)
	}
	if len(parsed.Candidates) != 1 || parsed.Candidates[0].Source != "external-stun" || parsed.Candidates[0].Transport != "quic-v1" {
		t.Fatalf("signed diagnostic candidate set = %+v; want exactly one External-STUN QUIC endpoint", parsed.Candidates)
	}
	filtered := n.filterAdvancedInviteCandidates([]invite.InviteCandidate{{Source: "listener"}, {Source: "distributed-stun"}})
	if len(filtered) != 0 {
		t.Fatalf("non-External-STUN candidate survived diagnostic filter: %+v", filtered)
	}
}

func TestExternalSelfSTUNOnlyCannotBeEnabledOutsideConnectivityLab(t *testing.T) {
	key, _, err := crypto.GenerateEd25519Key(nil)
	if err != nil {
		t.Fatal(err)
	}
	_, err = StartWithOptions(context.Background(), key, Options{
		ListenAddresses: []string{"/ip4/127.0.0.1/udp/0/quic-v1"}, ExternalSelfSTUNOnly: true, Version: "production",
	})
	if err == nil || !strings.Contains(err.Error(), "disposable Connectivity Lab Cores") {
		t.Fatalf("diagnostic-only scope outside lab Core = %v", err)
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
		ListenAddresses: []string{"/ip4/127.0.0.1/tcp/0", "/ip4/127.0.0.1/udp/0/quic-v1"}, STUNMode: "disabled", RelayMode: "disabled", DisableHolePunching: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = n.Close() })
	baselineCtx, baselineCancel := context.WithTimeout(context.Background(), 5*time.Second)
	if err := n.waitForInitialNetworkBaseline(baselineCtx); err != nil {
		baselineCancel()
		t.Fatalf("initial network baseline was not ready: %v", err)
	}
	baselineCancel()
	baselineGeneration := n.reachability.snapshot(time.Now()).NetworkGeneration
	now := time.Now()
	observed, err := multiaddr.NewMultiaddr("/ip4/8.8.8.8/tcp/4101")
	if err != nil {
		t.Fatal(err)
	}
	n.reachability.observeOnSocket(observed, observerID, tcpTransport, "", 0, now)
	peerAssistedObserverKey, _, err := crypto.GenerateEd25519Key(nil)
	if err != nil {
		t.Fatal(err)
	}
	peerAssistedObserver, err := peer.IDFromPrivateKey(peerAssistedObserverKey)
	if err != nil {
		t.Fatal(err)
	}
	peerAssistedAddress := multiaddr.StringCast("/ip4/9.9.9.9/tcp/4102")
	n.reachability.observePeerAssisted(peerAssistedAddress, peerAssistedObserver, tcpTransport, "", 0, now)
	// Internal observations must suppress cached external endpoints entirely.
	quicSocket := -1
	for index := range n.stunLocalSockets {
		if strings.Contains(n.stunLocalSockets[index], "/udp/") {
			quicSocket = index
			break
		}
	}
	if quicSocket < 0 {
		t.Fatal("node did not retain a shared QUIC UDP socket")
	}
	external := n.makeExternalObservation("fake-provider:3478", &net.UDPAddr{IP: net.IPv4(8, 8, 4, 4), Port: 4103}, time.Millisecond, quicSocket, 0)
	n.externalSTUN.mu.Lock()
	n.externalSTUN.observations[external.SocketID] = external
	n.externalSTUN.mu.Unlock()
	value, err := n.CreateAdvancedInvite()
	if err != nil {
		t.Fatalf("fresh own Identify observation did not produce an invite: %v", err)
	}
	if got := n.Snapshot().ExternalSTUN.Requests; got != 0 {
		t.Fatalf("internal Identify/peer-assisted candidates triggered external STUN: %d requests", got)
	}
	if err := invite.VerifyAdvancedInvite(value, time.Now()); err != nil {
		t.Fatalf("collector produced an invalid signed envelope: %v", err)
	}
	if len(value.Candidates) != 2 {
		t.Fatalf("collector did not include both fresh Identify and peer-assisted observations: %+v", value.Candidates)
	}
	for _, candidate := range value.Candidates {
		if candidate.Source != "identify" && candidate.Source != "peer-assisted" || candidate.Claim != "observed-unverified" || candidate.NetworkEpoch != baselineGeneration {
			t.Fatalf("collector changed unverified observation provenance: %+v", candidate)
		}
	}
	encoded, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(encoded), observerID.String()) || strings.Contains(string(encoded), peerAssistedObserver.String()) {
		t.Fatal("observer identities leaked into Advanced Invite")
	}
	if !slices.ContainsFunc(value.Candidates, func(candidate invite.InviteCandidate) bool {
		return candidate.Multiaddr == "/ip4/9.9.9.9/tcp/4102/p2p/"+n.PeerID()
	}) {
		t.Fatalf("collector altered Identify provenance: %+v", value.Candidates)
	}
	n.reachability.setNetworkGeneration(baselineGeneration + 1)
	if _, err := n.CreateAdvancedInvite(); err == nil || !strings.Contains(err.Error(), "no eligible public candidate") {
		t.Fatalf("old-generation observation remained eligible: %v", err)
	}
}

func TestInteractiveV7SnapshotRejectsStaleSocketAndOtherPeerObservations(t *testing.T) {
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
		ListenAddresses: []string{"/ip4/0.0.0.0/tcp/0", "/ip4/127.0.0.1/udp/0/quic-v1"},
		STUNMode:        "disabled", ExternalSTUN: ExternalSTUNPolicy{Mode: "disabled"},
		RelayMode: "disabled", DisableHolePunching: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = n.Close() })

	baselineCtx, baselineCancel := context.WithTimeout(context.Background(), 5*time.Second)
	if err := n.waitForInitialNetworkBaseline(baselineCtx); err != nil {
		baselineCancel()
		t.Fatalf("initial network baseline was not ready: %v", err)
	}
	baselineCancel()
	now := time.Now()
	generation := n.currentNetworkGeneration(now)
	if generation == 0 {
		t.Fatal("network generation is unavailable")
	}
	var tcpListener multiaddr.Multiaddr
	for _, address := range n.host.Network().ListenAddresses() {
		if transportFor(address) == "libp2p-tcp" {
			tcpListener = address
			break
		}
	}
	if tcpListener == nil {
		t.Fatal("test Core has no TCP listener")
	}
	socketID, socketGeneration := n.identifyTCPSocket(tcpListener)
	if socketID == "" || socketGeneration == 0 {
		t.Fatal("test TCP listener has no socket provenance")
	}
	validAddress := multiaddr.StringCast("/ip4/8.8.4.4/tcp/4101")
	if !n.reachability.observeOnSocket(validAddress, observerID, tcpTransport, socketID, socketGeneration, now) {
		t.Fatal("fresh observation on the active TCP listener was not recorded")
	}
	staleSocketAddress := multiaddr.StringCast("/ip4/9.9.9.9/tcp/4102")
	if !n.reachability.observeOnSocket(staleSocketAddress, observerID, tcpTransport, socketID+"-stale", socketGeneration, now) {
		t.Fatal("fresh observation from the obsolete TCP listener was not recorded")
	}
	otherPeerAddress := multiaddr.StringCast("/ip4/1.1.1.1/tcp/4103/p2p/" + observerID.String())
	if !n.reachability.observeOnSocket(otherPeerAddress, observerID, tcpTransport, socketID, socketGeneration, now) {
		t.Fatal("other-peer address observation was not recorded")
	}
	expiredAddress := multiaddr.StringCast("/ip4/208.67.222.222/tcp/4104")
	if !n.reachability.observeOnSocket(expiredAddress, observerID, tcpTransport, socketID, socketGeneration,
		now.Add(-inviteObservedCandidateTTL-time.Second)) {
		t.Fatal("expired observation was not recorded")
	}

	uri, session, err := n.CreateInteractiveInviteV7(context.Background())
	if err != nil {
		t.Fatalf("create current production v7 Invite from fresh active-socket evidence: %v", err)
	}
	if session.ID == "" || session.PeerID != "" {
		t.Fatalf("v7 Invite session was not left unpinned: %+v", session)
	}
	signed, err := invite.ParseInteractiveInviteV7URI(uri)
	if err != nil {
		t.Fatalf("verify final signed v7 Invite: %v", err)
	}
	if len(signed.Core.State.Candidates) != 1 {
		t.Fatalf("signed candidate set has %d entries, want only the current active-socket observation: %+v",
			len(signed.Core.State.Candidates), signed.Core.State.Candidates)
	}
	candidate := signed.Core.State.Candidates[0]
	if candidate.Source != "identify" || candidate.NetworkGeneration != generation || candidate.SocketGeneration != socketGeneration ||
		candidate.Multiaddr != validAddress.Encapsulate(multiaddr.StringCast("/p2p/"+n.PeerID())).String() {
		t.Fatalf("signed v7 candidate did not preserve current local observation provenance: %+v", candidate)
	}
	if session.SignedInviteRelayCandidateCount != interactiveV7SignedRelayCandidateCount(signed.Core.State) {
		t.Fatalf("local operator Relay status %d differs from exact signed snapshot count %d", session.SignedInviteRelayCandidateCount,
			interactiveV7SignedRelayCandidateCount(signed.Core.State))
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

func TestAdvancedInviteFamilyPreferenceIsOnlyATrustTieBreaker(t *testing.T) {
	candidates := []invite.InviteCandidate{
		{Multiaddr: "identify-v4", Family: "ipv4", Source: "identify", ObservedAt: 20},
		{Multiaddr: "identify-v6", Family: "ipv6", Source: "identify", ObservedAt: 10},
		{Multiaddr: "autonat-v6", Family: "ipv6", Source: "autonat", Claim: "confirmed-for-address", ObservedAt: 1},
	}

	ranked := rankInviteCandidatesWithFamily(slices.Clone(candidates), "ipv6")
	if ranked[0].Multiaddr != "autonat-v6" {
		t.Fatalf("family preference outranked a more trusted source: %+v", ranked)
	}
	if ranked[1].Multiaddr != "identify-v6" || ranked[2].Multiaddr != "identify-v4" {
		t.Fatalf("authenticated inbound family was not used as a same-trust tie-breaker: %+v", ranked)
	}

	withoutPreference := rankInviteCandidatesWithFamily(slices.Clone(candidates), "")
	if withoutPreference[0].Multiaddr != "autonat-v6" || withoutPreference[1].Multiaddr != "identify-v4" {
		t.Fatalf("default source/freshness ordering changed: %+v", withoutPreference)
	}
}
