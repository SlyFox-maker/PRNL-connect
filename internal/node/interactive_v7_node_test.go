package node

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"slices"
	"strings"
	"testing"
	"time"

	libcrypto "github.com/libp2p/go-libp2p/core/crypto"
	libhost "github.com/libp2p/go-libp2p/core/host"
	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peer"
	ma "github.com/multiformats/go-multiaddr"
	ice "github.com/pion/ice/v4"
	"github.com/pornaul/pornaul/internal/iceconnectivity"
	"github.com/pornaul/pornaul/internal/invite"
	"github.com/pornaul/pornaul/internal/networkclock"
)

func TestInteractiveV7SnapshotIssueTimeUsesCollectedProfileTimestamp(t *testing.T) {
	lifecycleStarted := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
	profileIssued := lifecycleStarted.Add(3 * time.Second)
	profile := invite.ConnectivityProfileV61{IssuedAtUnixMillis: profileIssued.UnixMilli()}

	issued, err := interactiveV7SnapshotIssuedAt(profile)
	if err != nil {
		t.Fatal(err)
	}
	if !issued.Equal(profileIssued) || issued.Equal(lifecycleStarted) {
		t.Fatalf("v7 signed issue time = %s, want exact collected-profile time %s", issued, profileIssued)
	}
	if _, err := interactiveV7SnapshotIssuedAt(invite.ConnectivityProfileV61{}); err == nil {
		t.Fatal("missing snapshot issue time was accepted")
	}
}

func TestInteractiveV7SignedRelayCandidateCountExcludesStaleAndNonReservationHints(t *testing.T) {
	state := invite.InteractiveCandidateStateV3{Candidates: []invite.InteractiveCandidateV3{
		{Transport: "relay-v2", Source: "relay-reservation", Claim: "active-relay-unverified", FreshnessTTLMillis: 1000},
		{Transport: "relay-v2", Source: "relay-reservation", Claim: "active-relay-unverified"},
		{Transport: "relay-v2", Source: "identify", Claim: "observed-unverified", FreshnessTTLMillis: 1000},
		{Transport: "quic-v1", Source: "relay-reservation", Claim: "active-relay-unverified", FreshnessTTLMillis: 1000},
	}}
	if got := interactiveV7SignedRelayCandidateCount(state); got != 1 {
		t.Fatalf("signed Relay reservation candidate count = %d, want exactly one current relay-v2 reservation", got)
	}
}

func TestInteractiveV7LateRelayCandidateMergePreservesGenerationOwnerAndFreshness(t *testing.T) {
	_, owner := newInteractiveNodeKey(t)
	_, helper := newInteractiveNodeKey(t)
	address := "/ip4/8.8.8.8/tcp/4001/p2p/" + helper.String() + "/p2p-circuit/p2p/" + owner.String()
	parsedAddress, parseErr := ma.NewMultiaddr(address)
	if parseErr != nil {
		t.Fatalf("test relay multiaddr invalid: %v", parseErr)
	}
	_, parsedOwner := peer.SplitAddr(parsedAddress)
	if parsedOwner != owner {
		t.Fatalf("test relay multiaddr owner = %s, want %s", parsedOwner, owner)
	}
	if !interactiveV7AddressOwnerMatches(parsedAddress, owner.String()) {
		t.Fatal("relay candidate owner was not matched against the signed textual Peer ID")
	}
	if interactiveV7AddressOwnerMatches(parsedAddress, helper.String()) {
		t.Fatal("relay candidate was accepted for the helper instead of the signed target")
	}
	if got := interactiveV7RelayCandidateFingerprint(invite.InteractiveCandidateStateV3{
		PeerID: owner.String(), NetworkGeneration: 7,
		Candidates: []invite.InteractiveCandidateV3{{
			Multiaddr: address, Transport: "relay-v2", Source: "relay-reservation", Claim: "active-relay-unverified",
			NetworkGeneration: 7, FreshnessTTLMillis: uint32(time.Minute / time.Millisecond),
		}},
	}); got == "" {
		t.Fatal("fresh Relay candidate with its signed owner produced no fingerprint")
	}
	currentAddress, err := ma.NewMultiaddr("/ip4/8.8.8.8/tcp/4001/p2p/" + helper.String() + "/p2p-circuit")
	if err != nil {
		t.Fatal(err)
	}
	ownerState := invite.InteractiveCandidateStateV3{PeerID: owner.String(), NetworkGeneration: 7,
		Candidates: []invite.InteractiveCandidateV3{{
			Multiaddr: address, Transport: "relay-v2", Source: "relay-reservation", Claim: "active-relay-unverified",
			NetworkGeneration: 7,
		}},
	}
	if !interactiveV7HasCurrentRelayAddress(ownerState, []ma.Multiaddr{currentAddress}, 1, 1, 1) {
		t.Fatal("matching current helper reservation was rejected")
	}
	wrongNetworkGeneration := ownerState
	wrongNetworkGeneration.NetworkGeneration++
	if interactiveV7HasCurrentRelayAddress(wrongNetworkGeneration, []ma.Multiaddr{currentAddress}, 1, 1, 1) {
		t.Fatal("Relay address from another network generation was accepted")
	}
	if interactiveV7HasCurrentRelayAddress(ownerState, []ma.Multiaddr{currentAddress}, 0, 1, 1) {
		t.Fatal("candidate was accepted without a currently advertised reservation")
	}
	const observationID = "late-relay-observation"
	now := 40 * time.Second
	current := invite.InteractiveCandidateStateV3{PeerID: owner.String(), NetworkGeneration: 7}
	refreshed := invite.InteractiveCandidateStateV3{PeerID: owner.String(), NetworkGeneration: 7, Candidates: []invite.InteractiveCandidateV3{{
		ObservationID: observationID, Multiaddr: address, Transport: "relay-v2", Family: "ipv4", Source: "relay-reservation",
		Claim: "active-relay-unverified", NetworkGeneration: 7, FreshnessTTLMillis: uint32(invite.InteractiveV6MaxTTL / time.Millisecond),
	}}}
	if !interactiveV7RelayCandidateFresh(refreshed, map[string]time.Duration{observationID: now + 75*time.Second}, now) {
		t.Fatal("v7 Relay candidate was rejected because the legacy v6 view shortened its display TTL")
	}
	if interactiveV7RelayCandidateFresh(refreshed, map[string]time.Duration{observationID: now + interactiveCandidateMinTTL - time.Millisecond}, now) {
		t.Fatal("Relay candidate below the minimum remaining freshness was accepted")
	}
	merged, added := mergeInteractiveV7RelayCandidates(current, refreshed,
		map[string]time.Duration{observationID: now + 75*time.Second}, now)
	if added != 1 || len(merged.Candidates) != 1 {
		t.Fatalf("fresh current-generation Relay candidate was not merged: added=%d candidates=%+v", added, merged.Candidates)
	}
	if got := time.Duration(merged.Candidates[0].FreshnessTTLMillis) * time.Millisecond; got != 75*time.Second {
		t.Fatalf("signed TTL = %s, want remaining monotonic freshness %s", got, 75*time.Second)
	}

	staleDeadline, staleAdded := mergeInteractiveV7RelayCandidates(current, refreshed,
		map[string]time.Duration{observationID: now}, now)
	if staleAdded != 0 || len(staleDeadline.Candidates) != 0 {
		t.Fatalf("expired monotonic deadline was accepted: added=%d candidates=%+v", staleAdded, staleDeadline.Candidates)
	}
	wrongGeneration := refreshed
	wrongGeneration.NetworkGeneration++
	if _, got := mergeInteractiveV7RelayCandidates(current, wrongGeneration,
		map[string]time.Duration{observationID: now + time.Minute}, now); got != 0 {
		t.Fatalf("candidate from a different generation was merged: %d", got)
	}
	wrongOwner := refreshed
	wrongOwner.Candidates = append([]invite.InteractiveCandidateV3(nil), refreshed.Candidates...)
	wrongOwner.Candidates[0].Multiaddr = "/ip4/8.8.8.8/tcp/4001/p2p/" + helper.String() + "/p2p-circuit/p2p/" + helper.String()
	if _, got := mergeInteractiveV7RelayCandidates(current, wrongOwner,
		map[string]time.Duration{observationID: now + time.Minute}, now); got != 0 {
		t.Fatalf("candidate owned by another identity was merged: %d", got)
	}
}

func TestInteractiveV7StateWithCurrentFreshnessUsesCollectedRelayDeadline(t *testing.T) {
	_, owner := newInteractiveNodeKey(t)
	_, helper := newInteractiveNodeKey(t)
	source := networkclock.NewManualSource(time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC))
	n := &Node{clock: networkclock.NewMonitor(source), interactiveSessions: make(map[string]*interactiveSessionEntry)}
	const sessionID = "00112233445566778899aabbccddeeff"
	const observationID = "101112131415161718191a1b1c1d1e1f"
	address := "/ip4/8.8.8.8/tcp/4001/p2p/" + helper.String() + "/p2p-circuit/p2p/" + owner.String()
	entry := &interactiveSessionEntry{v4: &interactiveV4Session{}, candidateExpiryElapsed: make(map[string]time.Duration)}
	n.interactiveSessions[sessionID] = entry
	state := invite.InteractiveCandidateStateV3{PeerID: owner.String(), NetworkGeneration: 7, Candidates: []invite.InteractiveCandidateV3{{
		ObservationID: observationID, Multiaddr: address, Transport: "relay-v2", Family: "ipv4", Source: "relay-reservation",
		Claim: "active-relay-unverified", NetworkGeneration: 7, FreshnessTTLMillis: uint32(invite.InteractiveV6MaxTTL / time.Millisecond),
	}}}
	deadline := source.MonotonicElapsed() + 75*time.Second
	got, err := n.interactiveV7StateWithCurrentFreshness(sessionID, state,
		map[string]time.Duration{observationID: deadline})
	if err != nil {
		t.Fatalf("v7 state rejected the collected reservation deadline before signing: %v", err)
	}
	if ttl := time.Duration(got.Candidates[0].FreshnessTTLMillis) * time.Millisecond; ttl != 75*time.Second {
		t.Fatalf("v7 snapshot TTL = %s, want exact remaining collector lifetime 75s", ttl)
	}
	got, err = n.interactiveV7StateWithCurrentFreshness(sessionID, state,
		map[string]time.Duration{observationID: source.MonotonicElapsed()})
	if err == nil {
		t.Fatalf("expired collector deadline was refreshed into a signed candidate: %+v", got.Candidates[0])
	}
}

func TestInteractiveV7LateRelaySessionRequiresActiveAuthorizedWorker(t *testing.T) {
	tests := []struct {
		name    string
		entry   *interactiveSessionEntry
		elapsed time.Duration
		want    bool
	}{
		{name: "active initiator", entry: activeLateRelayTestSession("initiator"), elapsed: time.Second, want: true},
		{name: "active responder", entry: activeLateRelayTestSession("responder"), elapsed: time.Second, want: true},
		{name: "worker complete", entry: func() *interactiveSessionEntry {
			e := activeLateRelayTestSession("initiator")
			e.v4.checksRunning = false
			return e
		}(), elapsed: time.Second},
		{name: "deadline expired", entry: activeLateRelayTestSession("initiator"), elapsed: 11 * time.Second},
		{name: "proof write pending", entry: func() *interactiveSessionEntry {
			e := activeLateRelayTestSession("initiator")
			e.v4.proofResponseWritesPending = 1
			return e
		}(), elapsed: time.Second},
		{name: "proof sent", entry: func() *interactiveSessionEntry {
			e := activeLateRelayTestSession("initiator")
			e.v4.proofResponseSent = true
			return e
		}(), elapsed: time.Second},
		{name: "cancelled", entry: func() *interactiveSessionEntry {
			e := activeLateRelayTestSession("initiator")
			e.view.State = "cancelled"
			return e
		}(), elapsed: time.Second},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := interactiveV7LateRelaySessionActive(test.entry, test.elapsed); got != test.want {
				t.Fatalf("active = %t, want %t", got, test.want)
			}
		})
	}
}

func TestInteractiveV7LateRelayRefreshAcceptsExpectedPausedWorker(t *testing.T) {
	tests := []struct {
		name    string
		entry   *interactiveSessionEntry
		elapsed time.Duration
		want    bool
	}{
		{name: "initiator paused inside original deadline", entry: func() *interactiveSessionEntry {
			e := activeLateRelayTestSession("initiator")
			e.v4.checksRunning = false
			return e
		}(), elapsed: time.Second, want: true},
		{name: "responder cannot create standalone revision", entry: func() *interactiveSessionEntry {
			e := activeLateRelayTestSession("responder")
			e.v4.checksRunning = false
			return e
		}(), elapsed: time.Second},
		{name: "worker still running", entry: activeLateRelayTestSession("initiator"), elapsed: time.Second},
		{name: "deadline expired", entry: func() *interactiveSessionEntry {
			e := activeLateRelayTestSession("initiator")
			e.v4.checksRunning = false
			return e
		}(), elapsed: 11 * time.Second},
		{name: "proof response sent", entry: func() *interactiveSessionEntry {
			e := activeLateRelayTestSession("initiator")
			e.v4.checksRunning = false
			e.v4.proofResponseSent = true
			return e
		}(), elapsed: time.Second},
		{name: "terminal session", entry: func() *interactiveSessionEntry {
			e := activeLateRelayTestSession("initiator")
			e.v4.checksRunning = false
			e.view.State = "cancelled"
			return e
		}(), elapsed: time.Second},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := interactiveV7LateRelaySessionPaused(test.entry, test.elapsed); got != test.want {
				t.Fatalf("paused and refreshable = %t, want %t", got, test.want)
			}
		})
	}
}

func TestInteractiveV7ExpectedPlannerPauseDoesNotTerminalizeSession(t *testing.T) {
	n := &Node{interactiveSessions: make(map[string]*interactiveSessionEntry)}
	entry := activeLateRelayTestSession("initiator")
	entry.view.ID = "late-relay-pause"
	entry.view.State = "bounded connectivity checks"
	entry.v5.v7PlannerPauseRequested = true
	n.interactiveSessions[entry.view.ID] = entry
	n.finishInteractiveV4(entry.view.ID, "unreachable", context.Canceled)
	if entry.view.State != "bounded connectivity checks" || entry.view.LastError != "" {
		t.Fatalf("intentional v7 planner pause changed session terminal state: %+v", entry.view)
	}
}

func activeLateRelayTestSession(direction string) *interactiveSessionEntry {
	return &interactiveSessionEntry{
		view: invite.InteractiveSession{Direction: direction, State: "bounded connectivity checks"},
		v4:   &interactiveV4Session{checksRunning: true, checkDeadlineSet: true, checkDeadlineElapsed: 10 * time.Second},
		v5:   &interactiveV5Session{inviteV6Protocol: invite.InteractiveSessionV7ProtocolID, v7Phase: "attempt started"},
	}
}

func TestInteractiveV7CandidateAndProfileFreshnessUseLocalMonotonicTime(t *testing.T) {
	key, target := newInteractiveNodeKey(t)
	_ = key
	source := networkclock.NewManualSource(time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC))
	n := &Node{clock: networkclock.NewMonitor(source), interactiveSessions: make(map[string]*interactiveSessionEntry)}
	const sessionID = "00112233445566778899aabbccddeeff"
	entry := &interactiveSessionEntry{v5: &interactiveV5Session{inviteV6Protocol: invite.InteractiveSessionV7ProtocolID}}
	n.interactiveSessions[sessionID] = entry
	issued := source.WallNow()
	address := "/ip4/8.8.8.8/udp/3478/webrtc-direct/certhash/uEiAsGPzpiPGQzSlVHRXrUCT5EkTV7YFrV4VZ3hpEKTd_zg/p2p/" + target.String()
	profile := invite.ConnectivityProfileV61{SchemaVersion: invite.ConnectivityProfileV61SchemaWebRTC,
		SessionID: sessionID, IssuedAtUnixMillis: issued.UnixMilli(), TTLMillis: uint32(10 * time.Second / time.Millisecond),
		OwnerNetworkGeneration: 1, Capabilities: []string{"ice-assisted-quic", "webrtc-direct"},
		WebRTCDirectCandidates: []invite.WebRTCDirectCandidateV61{{Address: address, Provenance: "owned-public-listener",
			IssuedAtUnixMillis: issued.UnixMilli(), TTLMillis: uint32(5 * time.Second / time.Millisecond), OwnerNetworkGeneration: 1}}}
	freshness := invite.InteractiveV7SnapshotFreshness{ProfileRemaining: 10 * time.Second,
		WebRTCRemaining: map[string]time.Duration{address + "|1": 5 * time.Second}}
	if !n.installInteractiveV7Profile(sessionID, profile, freshness) {
		t.Fatal("v7 signed profile was not installed")
	}
	if !n.interactiveV6RemoteSupportsICE(sessionID) || len(n.interactiveV6WebRTCCandidates(sessionID, target)) != 1 {
		t.Fatal("fresh v7 ICE and WebRTC observations were not available")
	}
	source.JumpWall(3 * time.Hour)
	if !n.interactiveV6RemoteSupportsICE(sessionID) || len(n.interactiveV6WebRTCCandidates(sessionID, target)) != 1 {
		t.Fatal("v7 freshness incorrectly depended on synchronized calendar clocks")
	}
	source.Advance(6 * time.Second)
	if got := len(n.interactiveV6WebRTCCandidates(sessionID, target)); got != 0 {
		t.Fatalf("expired per-candidate WebRTC observation remained usable after monotonic expiry: %d", got)
	}
	if !n.interactiveV6RemoteSupportsICE(sessionID) {
		t.Fatal("shorter WebRTC candidate TTL incorrectly expired the longer ICE profile")
	}
	source.Advance(5 * time.Second)
	if n.interactiveV6RemoteSupportsICE(sessionID) {
		t.Fatal("expired v7 profile remained usable after monotonic expiry")
	}
}

func TestInteractiveV7ColdJoinResponderUsesInviterRelayFallback(t *testing.T) {
	setTestConfigRootForGenesis(t)
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()

	relay := relayTestNode(t, Options{Relay: true, DisableHolePunching: true})
	keyA, idA := newInteractiveNodeKey(t) // New joiner, with no known peers.
	keyB, idB := newInteractiveNodeKey(t) // Invite creator, already reserved at C.
	base := Options{ListenAddresses: []string{"/ip4/127.0.0.1/tcp/0"}, RelayDiagnostic: true,
		PortMappingMode: "disabled", STUNMode: "disabled", RelayMode: "disabled", DisableHolePunching: true,
		ExternalSTUN: ExternalSTUNPolicy{Mode: "disabled"}, Version: "0.5.17.5.2"}
	joinerOptions := base
	joinerOptions.testConnectionGater = &genesisDirectDenyGater{target: idB}
	joiner, err := StartWithOptions(ctx, keyA, joinerOptions)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = joiner.Close() })
	inviterOptions := base
	inviterOptions.ForceRelay = relay.ListenAddresses()[0]
	inviterOptions.RelayOnlyPeer = relay.PeerID()
	inviterOptions.testConnectionGater = &genesisDirectDenyGater{target: idA}
	inviter, err := StartWithOptions(ctx, keyB, inviterOptions)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = inviter.Close() })
	if len(joiner.host.Network().Peers()) != 0 {
		t.Fatalf("new joiner unexpectedly knew peers before receiving the Invite: %v", joiner.host.Network().Peers())
	}
	if err := waitFor(12*time.Second, func() bool {
		return inviter.Snapshot().Relay.ForcedAddress != "" && relay.Snapshot().Relay.Reservations > 0 &&
			joiner.currentNetworkGeneration(joiner.wallNow()) != 0 && inviter.currentNetworkGeneration(inviter.wallNow()) != 0
	}); err != nil {
		t.Fatalf("inviter's actual Relay reservation or network baseline was not ready: %v; relay=%+v inviter=%+v",
			err, relay.Snapshot().Relay, inviter.Snapshot().Relay)
	}
	if joiner.Connected(idB) || inviter.Connected(idA) {
		t.Fatal("participants connected before the Invite exchange")
	}

	inviteURI, created, err := inviter.CreateInteractiveInviteV7(ctx)
	if err != nil {
		t.Fatalf("create current v7 Invite: %v", err)
	}
	acceptURI, accepted, err := joiner.ProcessInteractiveInviteV7(ctx, inviteURI, idB)
	if err != nil || acceptURI == "" {
		t.Fatalf("new joiner did not accept the signed v7 Invite: accept=%t err=%v", acceptURI != "", err)
	}
	// Keep only the final focused worker run below. This cancellation does not
	// revoke consent or terminalize either v7 session.
	cancelInteractiveChecksForTest(t, joiner, accepted.ID)
	updateURI, _, err := inviter.ProcessInteractiveInviteV7(ctx, acceptURI, idA)
	if err != nil || updateURI == "" {
		t.Fatalf("Invite creator did not create the normal signed v7 candidate revision: update=%t err=%v", updateURI != "", err)
	}
	readinessURI, _, err := joiner.ProcessInteractiveInviteV7(ctx, updateURI, "")
	if err != nil || readinessURI == "" {
		t.Fatalf("new joiner did not create normal signed v7 readiness: ready=%t err=%v", readinessURI != "", err)
	}
	cancelInteractiveChecksForTest(t, joiner, accepted.ID)
	ackURI, _, err := inviter.ProcessInteractiveInviteV7(ctx, readinessURI, "")
	if err != nil || ackURI == "" {
		t.Fatalf("Invite creator did not accept readiness and create its signed acknowledgement: ack=%t err=%v", ackURI != "", err)
	}
	if _, _, err := joiner.ProcessInteractiveInviteV7(ctx, ackURI, ""); err != nil {
		t.Fatalf("new joiner did not accept the signed readiness acknowledgement: %v", err)
	}

	// The local test fixture's loopback reservation is deliberately excluded
	// from user-facing signed candidate collection. Inject it only into the
	// already-consented worker state to isolate the production role-to-planner
	// execution boundary; this is not evidence of a public signed Relay route.
	relayCandidate, err := ma.NewMultiaddr(inviter.Snapshot().Relay.ForcedAddress)
	if err != nil {
		t.Fatalf("parse inviter's confirmed test reservation: %v", err)
	}
	const relayObservation = "aabbccddeeff00112233445566778899"
	joiner.interactiveMu.Lock()
	entry := joiner.interactiveSessions[accepted.ID]
	if entry == nil || entry.v4 == nil || entry.v5 == nil || entry.view.PeerID != idB.String() ||
		entry.view.Direction != "responder" || entry.v4.proofResponseSent {
		joiner.interactiveMu.Unlock()
		t.Fatalf("v7 responder session was not active for the Invite creator: %+v", joiner.interactiveSession(accepted.ID))
	}
	remote := joiner.interactiveV4StateLocked(entry, idB.String())
	remote.Candidates = append([]invite.InteractiveCandidateV3(nil), remote.Candidates...)
	remote.Candidates = append(remote.Candidates, invite.InteractiveCandidateV3{ObservationID: relayObservation,
		Multiaddr: relayCandidate.String(), Transport: "relay-v2", Family: "ipv4", Source: "relay-reservation",
		Claim: "active-relay-unverified", NetworkGeneration: remote.NetworkGeneration,
		FreshnessTTLMillis: uint32(20 * time.Second / time.Millisecond)})
	entry.v4.candidateOverrides[idB.String()] = remote
	if entry.candidateExpiryElapsed == nil {
		entry.candidateExpiryElapsed = make(map[string]time.Duration)
	}
	entry.candidateExpiryElapsed[interactiveV4CandidateDeadlineKey(idB.String(), relayObservation)] = joiner.monotonicElapsed() + 20*time.Second
	entry.v5.v7Phase = "connecting"
	entry.v5.v6AttemptActive = false
	entry.v4.checkDeadlineElapsed = joiner.monotonicElapsed() + 20*time.Second
	entry.v4.checkDeadlineSet = true
	entry.v5.v6AttemptDeadline = entry.v4.checkDeadlineElapsed
	joiner.interactiveMu.Unlock()

	if err := joiner.startInteractiveV4Checks(accepted.ID); err != nil {
		t.Fatalf("start bounded responder Genesis worker with the fresh inviter Relay candidate: %v", err)
	}
	if err := waitFor(15*time.Second, func() bool {
		return joiner.connectionType(idB) == "Relayed" && inviter.connectionType(idA) == "Relayed" &&
			inviter.interactiveSession(created.ID).State == "session authenticated"
	}); err != nil {
		t.Fatalf("new responder did not use inviter's Relay reservation and complete v7 proof: %v; joiner=%+v inviter=%+v",
			err, joiner.interactiveSession(accepted.ID), inviter.interactiveSession(created.ID))
	}
	joinerStrategies := joiner.interactiveSession(accepted.ID).ConnectivityStrategyTrace
	if !strings.Contains(joinerStrategies, string(strategyInteractiveRelay)+"|connected|") {
		t.Fatalf("authenticated Relay path was not attributed to the responder Relay strategy: %q", joinerStrategies)
	}
	if err := joiner.verifyControlAndPing(ctx, idB); err != nil {
		t.Fatalf("Control/Ping over the authenticated v7 Relay path: %v", err)
	}
	if err := inviter.verifyControlAndPing(ctx, idA); err != nil {
		t.Fatalf("reverse Control/Ping over the authenticated v7 Relay path: %v", err)
	}
	for _, pair := range []struct {
		from *Node
		to   peer.ID
	}{{joiner, idB}, {inviter, idA}} {
		message, err := pair.from.SendChat(ctx, pair.to, "v7 cold-join Relay check")
		if err != nil || message.Status != "delivered" {
			t.Fatalf("bidirectional Chat over Relay: status=%q err=%v", message.Status, err)
		}
	}
}

func cancelInteractiveChecksForTest(t *testing.T, n *Node, sessionID string) {
	t.Helper()
	n.interactiveMu.Lock()
	entry := n.interactiveSessions[sessionID]
	if entry == nil || entry.v4 == nil || !entry.v4.checksRunning {
		n.interactiveMu.Unlock()
		return
	}
	cancel, done := entry.cancel, entry.v4.checksDone
	n.interactiveMu.Unlock()
	if cancel == nil || done == nil {
		t.Fatal("active v7 checks did not retain cancellable worker state")
	}
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("v7 test worker did not stop after bounded cancellation")
	}
}

func TestInteractiveV7RemoteSnapshotInstallsOnlyRemainingMonotonicFreshness(t *testing.T) {
	_, target := newInteractiveNodeKey(t)
	source := networkclock.NewManualSource(time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC))
	n := &Node{clock: networkclock.NewMonitor(source), interactiveSessions: make(map[string]*interactiveSessionEntry)}
	const sessionID = "00112233445566778899aabbccddeeff"
	const observationID = "101112131415161718191a1b1c1d1e1f"
	entry := &interactiveSessionEntry{v4: &interactiveV4Session{}, v5: &interactiveV5Session{}, candidateExpiryElapsed: make(map[string]time.Duration)}
	n.interactiveSessions[sessionID] = entry
	state := invite.InteractiveCandidateStateV3{PeerID: target.String(), Candidates: []invite.InteractiveCandidateV3{{ObservationID: observationID, FreshnessTTLMillis: 120_000}}}
	remaining := map[string]time.Duration{observationID: 20 * time.Second}
	receivedElapsed := source.MonotonicElapsed()
	source.Advance(3 * time.Second)
	n.interactiveMu.Lock()
	n.refreshInteractiveV7RemoteCandidateDeadlinesLocked(entry, state, remaining, receivedElapsed)
	n.interactiveMu.Unlock()
	profile := invite.ConnectivityProfileV61{SessionID: sessionID, TTLMillis: 15_000, IssuedAtUnixMillis: source.WallNow().UnixMilli()}
	freshness := invite.InteractiveV7SnapshotFreshness{ProfileRemaining: 4 * time.Second}
	if !n.installInteractiveV7Profile(sessionID, profile, freshness) {
		t.Fatal("fresh v7 remote profile was not installed")
	}
	key := interactiveV4CandidateDeadlineKey(target.String(), observationID)
	if got := entry.candidateExpiryElapsed[key] - source.MonotonicElapsed(); got != 17*time.Second {
		t.Fatalf("remote candidate TTL did not preserve the signed remaining freshness across processing: got=%s want=17s", got)
	}
	if got := entry.v5.remoteProfileDeadline - source.MonotonicElapsed(); got != 4*time.Second {
		t.Fatalf("remote profile TTL was restarted at its signed maximum: got=%s want=4s", got)
	}
	source.Advance(17 * time.Second)
	if entry.candidateExpiryElapsed[key] > source.MonotonicElapsed() || entry.v5.remoteProfileDeadline > source.MonotonicElapsed() {
		t.Fatal("remote snapshot remained fresh after its signed remaining TTL elapsed")
	}
}

func TestInteractiveV7RemoteCandidateDeadlineHonorsParentAndSignedFreshness(t *testing.T) {
	_, target := newInteractiveNodeKey(t)
	source := networkclock.NewManualSource(time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC))
	n := &Node{clock: networkclock.NewMonitor(source), interactiveSessions: make(map[string]*interactiveSessionEntry)}
	const sessionID = "00112233445566778899aabbccddeeff"
	const observationID = "101112131415161718191a1b1c1d1e1f"
	receivedElapsed := source.MonotonicElapsed()
	entry := &interactiveSessionEntry{v4: &interactiveV4Session{},
		v5:                     &interactiveV5Session{v6ParentExpiryElapsed: receivedElapsed + 30*time.Second},
		candidateExpiryElapsed: make(map[string]time.Duration)}
	n.interactiveSessions[sessionID] = entry
	state := invite.InteractiveCandidateStateV3{PeerID: target.String(), Candidates: []invite.InteractiveCandidateV3{{
		ObservationID: observationID, FreshnessTTLMillis: uint32(time.Minute / time.Millisecond),
	}}}
	source.Advance(5 * time.Second)
	n.interactiveMu.Lock()
	n.refreshInteractiveV7RemoteCandidateDeadlinesLocked(entry, state,
		map[string]time.Duration{observationID: 45 * time.Second}, receivedElapsed)
	n.interactiveMu.Unlock()
	key := interactiveV4CandidateDeadlineKey(target.String(), observationID)
	if got := entry.candidateExpiryElapsed[key] - source.MonotonicElapsed(); got != 25*time.Second {
		t.Fatalf("remote deadline = %s, want remaining parent window 25s", got)
	}
	if got := entry.candidateExpiryElapsed[key]; got > receivedElapsed+45*time.Second {
		t.Fatalf("remote candidate was made fresher than its signed receipt deadline: deadline=%s", got)
	}
}

func TestInteractiveV7RemoteSnapshotKeepsProfileAfterICEAttachment(t *testing.T) {
	n := localTransportNode(t, "/ip4/127.0.0.1/udp/0/quic-v1", Options{
		DisableHolePunching: true, RelayMode: "disabled", PortMappingMode: "disabled",
		STUNMode: "disabled", ExternalSTUN: ExternalSTUNPolicy{Mode: "disabled"},
	})
	_, owner := newInteractiveNodeKey(t)
	const sessionID = "00112233445566778899aabbccddeeff"
	inviteURI, acceptURI := "signed-invite", "signed-accept"
	inviteDigest := invite.InteractiveV5Digest(inviteURI)
	acceptDigest := invite.InteractiveV5Digest(acceptURI)
	state := invite.InteractiveCandidateStateV3{PeerID: owner.String(), NetworkID: invite.InteractiveNetworkID,
		AppVersion: "test", Roles: []string{}, Protocols: []string{}, Transports: []string{}, Capabilities: []string{},
		ProxyProtocols: []string{}, Revision: 1, NetworkGeneration: 1, Candidates: []invite.InteractiveCandidateV3{{
			ObservationID: "101112131415161718191a1b1c1d1e1f",
			Multiaddr:     "/ip4/8.8.8.8/udp/40000/quic-v1/p2p/" + owner.String(),
			Transport:     "quic-v1", Family: "ipv4", Source: "external-stun", Claim: "observed-unverified",
			NetworkGeneration: 1, SocketGeneration: 1, FreshnessTTLMillis: uint32(time.Minute / time.Millisecond),
		}}}
	ice := invite.InteractiveICEParametersV5{Available: true, UsernameFragment: "remoteufrag", Password: "remote-ice-password-012345",
		Candidates: []string{"candidate:host 1 UDP 100 8.8.8.8 40000 typ host"}, Role: "controlled",
		NetworkGeneration: 1, SocketGeneration: 1, TTLMillis: uint32(time.Minute / time.Millisecond)}
	now := n.wallNow()
	profile := invite.ConnectivityProfileV61{SchemaVersion: invite.ConnectivityProfileV61SchemaBase,
		SessionID: sessionID, TranscriptSHA256: strings.Repeat("a", 64), IssuedAtUnixMillis: now.UnixMilli(),
		TTLMillis: uint32(time.Minute / time.Millisecond), OwnerNetworkGeneration: 1, OwnerSocketGeneration: 1,
		Capabilities: []string{"ice-assisted-quic"}, EnabledCapabilities: []string{"ice-assisted-quic"},
		AvailableCapabilities: []string{"ice-assisted-quic"}}
	entry := &interactiveSessionEntry{v4: &interactiveV4Session{
		invite:             &invite.InteractiveInviteV4{Initiator: owner.String()},
		accept:             &invite.InteractiveAcceptV4{Initiator: owner.String(), Responder: n.host.ID().String()},
		responderConfirmed: true, candidateOverrides: make(map[string]invite.InteractiveCandidateStateV3),
	}, v5: &interactiveV5Session{inviteDigest: inviteDigest, v7InviteURI: inviteURI, v7AcceptURI: acceptURI,
		inviteV6Protocol:      invite.InteractiveSessionV7ProtocolID,
		v6ParentExpiryElapsed: n.monotonicElapsed() + invite.InteractiveV7ParentLifetime}}
	entry.view.ID = sessionID
	entry.view.Direction = "responder"
	n.interactiveMu.Lock()
	n.interactiveSessions[sessionID] = entry
	n.interactiveMu.Unlock()

	if _, err := n.installInteractiveV7RemoteSnapshot(sessionID, inviteDigest, acceptDigest, acceptURI,
		owner, state, ice, nil, profile); err != nil {
		t.Fatalf("install fresh signed v7 snapshot: %v", err)
	}
	if !n.interactiveV6RemoteSupportsICE(sessionID) {
		_, reason := n.interactiveV6RemoteICEEligibility(sessionID)
		t.Fatalf("ICE attachment erased the fresh signed remote profile: %s", reason)
	}
	n.interactiveMu.Lock()
	remoteICEInstalled := entry.v5.remoteICE.Available && entry.v5.remoteICE.UsernameFragment == ice.UsernameFragment
	n.interactiveMu.Unlock()
	if !remoteICEInstalled {
		t.Fatal("fresh ICE credentials were not attached with the signed profile")
	}
	if entry.v5.target != owner || entry.v5.acceptDigest != acceptDigest {
		t.Fatal("validated v7 transcript did not retain its expected peer and Accept binding")
	}
}

func TestInteractiveV7SignedPredictionSurvivesICECredentialExpiry(t *testing.T) {
	start := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
	source := networkclock.NewManualSource(start)
	a := localTransportNode(t, "/ip4/127.0.0.1/udp/0/quic-v1", Options{
		DisableHolePunching: true, RelayMode: "disabled", PortMappingMode: "disabled", STUNMode: "disabled",
		ExternalSTUN: ExternalSTUNPolicy{Mode: "disabled"}, ClockSource: source,
	})
	keyA := a.host.Peerstore().PrivKey(a.host.ID())
	idA := a.host.ID()
	keyB, idB := newInteractiveNodeKey(t)
	_, idC := newInteractiveNodeKey(t)
	sessionID, challenge, err := invite.NewInteractiveInviteV4Session()
	if err != nil {
		t.Fatal(err)
	}
	issued := source.WallNow().UTC().Truncate(time.Millisecond)
	state := func(id peer.ID, address string, port int) invite.InteractiveCandidateStateV3 {
		candidates := []invite.InteractiveCandidateV3{}
		if address != "" {
			candidates = append(candidates, invite.InteractiveCandidateV3{
				ObservationID: strings.Repeat("1", 32),
				Multiaddr:     fmt.Sprintf("/ip4/%s/udp/%d/quic-v1/p2p/%s", address, port, id),
				Transport:     "quic-v1", Family: "ipv4", Source: "external-stun", Claim: "observed-unverified",
				NetworkGeneration: 1, SocketGeneration: 1,
				FreshnessTTLMillis: uint32(invite.InteractiveSessionV5ICEMaxTTL / time.Millisecond),
			})
		}
		return invite.InteractiveCandidateStateV3{PeerID: id.String(), NetworkID: invite.InteractiveNetworkID,
			AppVersion: "0.5.17.5.2", Roles: []string{}, Protocols: []string{}, Transports: []string{},
			Capabilities: []string{}, ProxyProtocols: []string{}, Revision: 1, NetworkGeneration: 1,
			Candidates: candidates}
	}
	stateA := state(idA, "8.8.4.4", 40001)
	stateB := state(idB, "8.8.8.8", 40000)
	coreInvite, err := invite.NewInteractiveInviteV4(keyA, sessionID, challenge, stateA, []invite.InteractiveCoordinatorEntryV4{})
	if err != nil {
		t.Fatal(err)
	}
	coreAccept, err := invite.NewInteractiveAcceptV4(keyB, coreInvite, stateB)
	if err != nil {
		t.Fatal(err)
	}
	iceA := invite.InteractiveICEParametersV5{Available: true, UsernameFragment: "inviteufrag", Password: "invite-ice-password-012345",
		Candidates: []string{"candidate:hosta 1 UDP 100 8.8.4.4 40001 typ host"}, Role: "controlling",
		NetworkGeneration: 1, SocketGeneration: 1, TTLMillis: uint32(30 * time.Second / time.Millisecond)}
	iceB := invite.InteractiveICEParametersV5{Available: true, UsernameFragment: "acceptufrag", Password: "accept-ice-password-012345",
		Candidates: []string{"candidate:hostb 1 UDP 100 8.8.8.8 40000 typ host"}, Role: "controlled",
		NetworkGeneration: 1, SocketGeneration: 1, TTLMillis: uint32(time.Second / time.Millisecond)}
	inviteProfile := invite.ConnectivityProfileV61{SchemaVersion: invite.ConnectivityProfileV61SchemaBase,
		Capabilities: []string{}, EnabledCapabilities: []string{}, AvailableCapabilities: []string{}}
	inviteValue, err := invite.NewInteractiveInviteV7(keyA, coreInvite, issued, iceA, nil, inviteProfile)
	if err != nil {
		t.Fatalf("create signed v7 Invite with a matching ICE socket: %v", err)
	}
	inviteURI, err := invite.FormatInteractiveInviteV7URI(inviteValue)
	if err != nil {
		t.Fatal(err)
	}
	modelCapability, ok := invite.PredictionCapabilityV7("n_plus_1")
	if !ok {
		t.Fatal("N+1 model is missing its signed capability identifier")
	}
	capabilities := []string{"predictive-traversal", modelCapability}
	slices.Sort(capabilities)
	prediction := invite.PredictedCandidateV6{Provenance: "predicted-unverified", Model: "n_plus_1",
		Candidate:   "candidate:predicted 1 UDP 1 9.9.9.9 41005 typ srflx raddr 8.8.8.8 rport 40000",
		BasisSHA256: strings.Repeat("c", 64), IssuedAtUnixMillis: issued.UnixMilli(),
		OwnerNetworkGeneration: 1, OwnerSocketGeneration: 1, TTLMillis: uint32(15 * time.Second / time.Millisecond)}
	acceptProfile := invite.ConnectivityProfileV61{SchemaVersion: invite.ConnectivityProfileV61SchemaBase,
		Capabilities: append([]string(nil), capabilities...), EnabledCapabilities: append([]string(nil), capabilities...),
		AvailableCapabilities: append([]string(nil), capabilities...)}
	acceptValue, err := invite.NewInteractiveAcceptV7(keyB, inviteURI, coreAccept, issued,
		iceB, []invite.PredictedCandidateV6{prediction}, acceptProfile)
	if err != nil {
		t.Fatalf("create signed v7 Accept with a short ICE TTL and a fresh prediction: %v", err)
	}
	acceptURI, err := invite.FormatInteractiveAcceptV7URI(acceptValue, inviteURI)
	if err != nil {
		t.Fatal(err)
	}
	parsedAccept, err := invite.ParseInteractiveAcceptV7URI(acceptURI, inviteURI)
	if err != nil {
		t.Fatalf("validate signed prediction transcript: %v", err)
	}
	source.Advance(2 * time.Second)
	freshness, err := invite.InteractiveV7SnapshotFreshnessAt(idB.String(), sessionID, parsedAccept.Core.State,
		parsedAccept.ICE, parsedAccept.Predictions, parsedAccept.Profile, source.WallNow())
	if err != nil {
		t.Fatal(err)
	}
	if freshness.ICERemaining != 0 || freshness.PredictionRemaining[prediction.Candidate] <= 0 {
		t.Fatalf("test did not isolate expired ICE with a fresh prediction: ICE=%s prediction=%s", freshness.ICERemaining,
			freshness.PredictionRemaining[prediction.Candidate])
	}

	inviteDigest := invite.InteractiveV5Digest(inviteURI)
	acceptDigest := invite.InteractiveV5Digest(acceptURI)
	base := a.monotonicElapsed()
	entry := &interactiveSessionEntry{view: invite.InteractiveSession{ID: sessionID, Direction: "initiator"},
		v4: &interactiveV4Session{invite: &coreInvite, accept: &coreAccept, responderConfirmed: true,
			checkDeadlineSet: true, checkDeadlineElapsed: base + invite.InteractiveV7ConnectWindow,
			candidateOverrides: make(map[string]invite.InteractiveCandidateStateV3)},
		v5: &interactiveV5Session{inviteDigest: inviteDigest, inviteV6Digest: inviteDigest,
			inviteV6Protocol: invite.InteractiveSessionV7ProtocolID, v7InviteURI: inviteURI, v7AcceptURI: acceptURI,
			remoteProfileRequired: true, v6ParentExpiryElapsed: base + invite.InteractiveV7ParentLifetime},
		candidateExpiryElapsed: make(map[string]time.Duration)}
	a.interactiveMu.Lock()
	a.interactiveSessions[sessionID] = entry
	a.interactiveMu.Unlock()

	if _, err := a.installInteractiveV7RemoteSnapshot(sessionID, inviteDigest, acceptDigest, acceptURI, idB,
		parsedAccept.Core.State, parsedAccept.ICE, parsedAccept.Predictions, parsedAccept.Profile); err != nil {
		t.Fatalf("install signed v7 Accept after its ICE credentials expired: %v", err)
	}
	if entry.v5.remoteICE.Available || entry.v5.engine != nil {
		t.Fatal("expired ICE credentials unexpectedly attached an ICE engine")
	}
	candidates, reason := a.interactiveV7PredictedDirectCandidatesWithReason(sessionID, idB)
	if reason != "" || len(candidates) != 1 || candidates[0].model != "n_plus_1" {
		t.Fatalf("fresh signed prediction was not eligible without ICE: candidates=%d reason=%q", len(candidates), reason)
	}
	a.interactiveMu.Lock()
	entry.v5.localICE = iceA
	predictionDeadline := entry.v5.remotePredictionDeadlines[prediction.Candidate]
	profileDeadline := entry.v5.remoteProfileDeadline
	a.interactiveMu.Unlock()
	a.expireInteractiveV5ICECredentials(sessionID, "test ICE credential expiry")
	if got := a.interactiveSession(sessionID).ICEStatus; got != "expired · v4 fallback" {
		t.Fatalf("actual ICE credential expiry was not distinguished from ordinary cleanup: %q", got)
	}
	if entry.v5.localICE.Available || entry.v5.remoteICE.Available || entry.v5.engine != nil {
		t.Fatal("ICE credential expiry retained ICE-only state")
	}
	candidates, reason = a.interactiveV7PredictedDirectCandidatesWithReason(sessionID, idB)
	if reason != "" || len(candidates) != 1 || candidates[0].model != "n_plus_1" {
		t.Fatalf("ICE credential expiry discarded an independently fresh signed prediction: candidates=%d reason=%q", len(candidates), reason)
	}
	if entry.v5.remotePredictionDeadlines[prediction.Candidate] != predictionDeadline || entry.v5.remoteProfileDeadline != profileDeadline {
		t.Fatal("ICE credential expiry restarted or extended signed candidate/profile freshness")
	}
	if entry.v5.target != idB || entry.v5.acceptDigest != acceptDigest {
		t.Fatal("signed Accept did not bind the already confirmed expected peer and transcript")
	}
	a.interactiveMu.Lock()
	err = a.bindInteractiveV7SnapshotPeerLocked(entry, inviteDigest, invite.InteractiveV5Digest("different-accept"), idB)
	a.interactiveMu.Unlock()
	if err == nil || entry.v5.target != idB || entry.v5.acceptDigest != acceptDigest {
		t.Fatal("snapshot with a different Accept digest changed the confirmed session binding")
	}

	a.interactiveMu.Lock()
	err = a.bindInteractiveV7SnapshotPeerLocked(entry, inviteDigest, acceptDigest, idC)
	a.interactiveMu.Unlock()
	if err == nil || entry.v5.target != idB {
		t.Fatal("snapshot from another peer changed the already confirmed target")
	}
	a.interactiveMu.Lock()
	entry.v4.responderConfirmed = false
	entry.v5.target = ""
	err = a.bindInteractiveV7SnapshotPeerLocked(entry, inviteDigest, acceptDigest, idB)
	a.interactiveMu.Unlock()
	if err == nil || entry.v5.target != "" {
		t.Fatal("unconfirmed v7 peer was bound from a signed snapshot")
	}
	a.expireInteractiveV5ICE(sessionID, "test full session cleanup")
	if len(entry.v5.remotePredictionOrder) != 0 || len(entry.v5.remotePredictionDeadlines) != 0 || len(entry.v5.remoteCandidateModels) != 0 {
		t.Fatal("full v7 session cleanup retained signed predictions")
	}
}

func TestInteractiveV7SignedPredictionFeedsDirectWhenICEUnavailable(t *testing.T) {
	start := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
	source := networkclock.NewManualSource(start)
	n := localTransportNode(t, "/ip4/127.0.0.1/udp/0/quic-v1", Options{
		DisableHolePunching: true, RelayMode: "disabled", PortMappingMode: "disabled", STUNMode: "disabled",
		ExternalSTUN: ExternalSTUNPolicy{Mode: "disabled"}, ClockSource: source,
	})
	_, target := newInteractiveNodeKey(t)
	const sessionID = "00112233445566778899aabbccddeeff"
	inviteDigest, acceptDigest := strings.Repeat("a", 64), strings.Repeat("b", 64)
	base := n.monotonicElapsed()
	v5 := &interactiveV5Session{inviteDigest: inviteDigest, acceptDigest: acceptDigest, inviteV6Protocol: invite.InteractiveSessionV7ProtocolID,
		target: target, remoteProfileRequired: true,
		v6ParentExpiryElapsed: base + time.Hour, v6AttemptDeadline: base + 120*time.Second, v6AttemptActive: true}
	entry := &interactiveSessionEntry{v4: &interactiveV4Session{checkDeadlineSet: true, checkDeadlineElapsed: base + 120*time.Second}, v5: v5}
	n.interactiveMu.Lock()
	n.interactiveSessions[sessionID] = entry
	n.interactiveMu.Unlock()
	if v5.localICE.Available || v5.remoteICE.Available || v5.engine != nil {
		t.Fatal("test unexpectedly has an active ICE engine")
	}
	models := []string{"n_plus_1", "evm", "psm", "variable_increment", "adaptive_statistical", "combined"}
	lastCandidate := ""
	for index, model := range models {
		candidate, err := ice.NewCandidateServerReflexive(&ice.CandidateServerReflexiveConfig{
			Network: "udp4", Address: "8.8.8.8", Port: 41005 + index, Component: 1, Priority: 2,
			Foundation: "predtest", RelAddr: "192.0.2.10", RelPort: 4100,
		})
		if err != nil {
			t.Fatal(err)
		}
		prediction := invite.PredictedCandidateV6{Provenance: "predicted-unverified", Model: model, Candidate: candidate.Marshal(),
			BasisSHA256: strings.Repeat("c", 64), IssuedAtUnixMillis: source.WallNow().UnixMilli(), OwnerNetworkGeneration: 4,
			OwnerSocketGeneration: 9, TTLMillis: uint32(15 * time.Second / time.Millisecond)}
		capability, ok := invite.PredictionCapabilityV7(model)
		if !ok {
			t.Fatalf("production predictive model %q has no signed capability", model)
		}
		profile := invite.ConnectivityProfileV61{SessionID: sessionID, IssuedAtUnixMillis: source.WallNow().UnixMilli(),
			TTLMillis: uint32(60 * time.Second / time.Millisecond), AvailableCapabilities: []string{"predictive-traversal", capability}}
		if !n.installInteractiveV7Profile(sessionID, profile, invite.InteractiveV7SnapshotFreshness{ProfileRemaining: 60 * time.Second}) {
			t.Fatalf("fresh signed profile for %s was not installed", model)
		}
		installed := n.installInteractiveV7Predictions(sessionID, inviteDigest, acceptDigest, target.String(),
			[]invite.PredictedCandidateV6{prediction}, map[string]time.Duration{prediction.Candidate: 9 * time.Second})
		if installed != 1 {
			t.Fatalf("fresh signed %s prediction install count = %d, want 1", model, installed)
		}
		got, reason := n.interactiveV7PredictedDirectCandidatesWithReason(sessionID, target)
		if reason != "" || len(got) != 1 || got[0].model != model || got[0].address.String() != fmt.Sprintf("/ip4/8.8.8.8/udp/%d/quic-v1", 41005+index) {
			t.Fatalf("signed %s prediction was not available to the bounded Direct stage", model)
		}
		lastCandidate = prediction.Candidate
		if remaining := v5.remotePredictionDeadlines[lastCandidate] - n.monotonicElapsed(); remaining != 9*time.Second {
			t.Fatalf("%s prediction deadline used %s, want signed remaining freshness 9s", model, remaining)
		}
	}
	source.Advance(10 * time.Second)
	if got, reason := n.interactiveV7PredictedDirectCandidatesWithReason(sessionID, target); len(got) != 0 || reason != "stale-observation" {
		t.Fatalf("expired predicted candidate remained dialable: %+v", got)
	}
	profile := invite.ConnectivityProfileV61{SessionID: sessionID, IssuedAtUnixMillis: source.WallNow().UnixMilli(),
		TTLMillis: uint32(10 * time.Second / time.Millisecond), AvailableCapabilities: []string{"direct-genesis"}}
	if !n.installInteractiveV7Profile(sessionID, profile, invite.InteractiveV7SnapshotFreshness{ProfileRemaining: 10 * time.Second}) {
		t.Fatal("fresh replacement profile was not installed")
	}
	if installed := n.installInteractiveV7Predictions(sessionID, inviteDigest, acceptDigest, target.String(), nil, nil); installed != 0 {
		t.Fatalf("empty signed revision installed %d predictions", installed)
	}
	if got, reason := n.interactiveV7PredictedDirectCandidatesWithReason(sessionID, target); len(got) != 0 || reason != "capability-disabled" {
		t.Fatalf("signed profile without predictor capability remains eligible: candidates=%v reason=%q", got, reason)
	}
	if len(v5.remotePredictionOrder) != 0 || len(v5.remotePredictionDeadlines) != 0 || v5.remoteCandidateModels[lastCandidate] != "" {
		t.Fatal("empty signed revision retained the prior prediction portfolio")
	}
}

func TestInteractiveV5ICEPlannerReportsPrerequisiteSkipReason(t *testing.T) {
	_, target := newInteractiveNodeKey(t)
	cases := []struct {
		name   string
		mutate func(*interactiveV5Session, time.Duration)
		want   string
	}{
		{name: "engine unavailable", mutate: func(s *interactiveV5Session, _ time.Duration) { s.engine = nil }, want: "ice-engine-unavailable"},
		{name: "peer unconfirmed", mutate: func(s *interactiveV5Session, _ time.Duration) { s.target = "" }, want: "peer-unconfirmed"},
		{name: "local credentials unavailable", mutate: func(s *interactiveV5Session, _ time.Duration) { s.localICE.Available = false }, want: "local-ice-unavailable"},
		{name: "remote credentials unavailable", mutate: func(s *interactiveV5Session, _ time.Duration) { s.remoteICE.Available = false }, want: "remote-ice-unavailable"},
		{name: "profile missing", mutate: func(s *interactiveV5Session, _ time.Duration) { s.remoteProfile = nil }, want: "remote-profile-missing"},
		{name: "profile expired", mutate: func(s *interactiveV5Session, now time.Duration) { s.remoteProfileDeadline = now }, want: "remote-profile-expired"},
		{name: "local credentials expired", mutate: func(s *interactiveV5Session, now time.Duration) { s.deadlineElapsed = now }, want: "local-ice-expired"},
		{name: "remote credentials expired", mutate: func(s *interactiveV5Session, now time.Duration) { s.remoteDeadlineElapsed = now - time.Second }, want: "remote-ice-expired"},
		{name: "ready", mutate: func(*interactiveV5Session, time.Duration) {}, want: ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			const sessionID = "00112233445566778899aabbccddeeff"
			source := networkclock.NewManualSource(time.Now().UTC())
			n := &Node{clock: networkclock.NewMonitor(source), interactiveSessions: make(map[string]*interactiveSessionEntry)}
			elapsed := n.monotonicElapsed()
			state := &interactiveV5Session{
				inviteV6Protocol:      invite.InteractiveSessionV7ProtocolID,
				engine:                &iceconnectivity.Session{},
				target:                target,
				localICE:              invite.InteractiveICEParametersV5{Available: true},
				remoteICE:             invite.InteractiveICEParametersV5{Available: true},
				deadlineElapsed:       elapsed + time.Minute,
				remoteDeadlineElapsed: elapsed + time.Minute,
				remoteProfileRequired: true,
				remoteProfile:         &invite.ConnectivityProfileV61{SessionID: "00112233445566778899aabbccddeeff"},
				remoteProfileDeadline: elapsed + time.Minute,
			}
			tc.mutate(state, elapsed)
			n.interactiveSessions[sessionID] = &interactiveSessionEntry{v5: state}
			gotReady, gotReason := n.interactiveV5ICEPlanEligibility(sessionID)
			wantReady := tc.want == ""
			if gotReady != wantReady || gotReason != tc.want {
				t.Fatalf("ICE planner eligibility = (%t, %q), want (%t, %q)", gotReady, gotReason, wantReady, tc.want)
			}
			if legacyReady := n.interactiveV5ICEPlanReady(sessionID); legacyReady != wantReady {
				t.Fatalf("legacy ICE planner readiness = %t, want %t", legacyReady, wantReady)
			}
		})
	}
}

func TestInteractiveV7RefreshesOnlyStillListeningStableCandidates(t *testing.T) {
	_, id := newInteractiveNodeKey(t)
	listenerBase := ma.StringCast("/ip4/8.8.8.8/tcp/40230")
	const generation = uint64(7)
	clockSource := networkclock.NewManualSource(time.Now().UTC().Round(time.Millisecond))
	reachability := newReachabilityManager()
	reachability.setNetworkGeneration(generation)
	n := &Node{
		host:                v7ListenOverrideHost{addresses: []ma.Multiaddr{listenerBase}},
		clock:               networkclock.NewMonitor(clockSource),
		reachability:        reachability,
		interactiveSessions: make(map[string]*interactiveSessionEntry),
	}
	listener := listenerBase.Encapsulate(ma.StringCast("/p2p/" + id.String()))
	mapped := ma.StringCast("/ip4/203.0.113.17/tcp/40231/p2p/" + id.String())
	state := invite.InteractiveCandidateStateV3{PeerID: id.String(), NetworkGeneration: generation, Candidates: []invite.InteractiveCandidateV3{
		{ObservationID: "0102030405060708090a0b0c0d0e0f10", Multiaddr: listener.String(), Transport: "tcp", Family: "ipv4",
			Source: "listener", Claim: "observed-unverified", NetworkGeneration: generation, SocketGeneration: 1},
		{ObservationID: "1112131415161718191a1b1c1d1e1f20", Multiaddr: mapped.String(), Transport: "tcp", Family: "ipv4",
			Source: "external-stun", Claim: "observed-unverified", NetworkGeneration: generation, SocketGeneration: 1},
	}}
	nowElapsed := n.monotonicElapsed()
	entry := &interactiveSessionEntry{v4: &interactiveV4Session{candidateOverrides: map[string]invite.InteractiveCandidateStateV3{id.String(): state}}, candidateExpiryElapsed: map[string]time.Duration{
		interactiveV4CandidateDeadlineKey(id.String(), state.Candidates[0].ObservationID): nowElapsed + 5*time.Second,
		interactiveV4CandidateDeadlineKey(id.String(), state.Candidates[1].ObservationID): nowElapsed + 5*time.Second,
	}}
	const sessionID = "00112233445566778899aabbccddeeff"
	n.interactiveMu.Lock()
	n.interactiveSessions[sessionID] = entry
	n.interactiveMu.Unlock()

	refreshed, err := n.interactiveV7StateWithCurrentFreshness(sessionID, state)
	if err != nil {
		t.Fatal(err)
	}
	if got := refreshed.Candidates[0].FreshnessTTLMillis; got < uint32(29*time.Minute/time.Millisecond) {
		t.Fatalf("still-active listener did not receive its current bounded lease: %dms", got)
	}
	if got := refreshed.Candidates[1].FreshnessTTLMillis; got < uint32(4900) || got > uint32(5000) {
		t.Fatalf("external mapping was extended with the stable-listener lease: %dms", got)
	}
	if got := entry.candidateExpiryElapsed[interactiveV4CandidateDeadlineKey(id.String(), state.Candidates[1].ObservationID)]; got != nowElapsed+5*time.Second {
		t.Fatalf("external mapping monotonic deadline changed during signing: %s", got-nowElapsed)
	}
}

type v7ListenOverrideHost struct {
	libhost.Host
	addresses []ma.Multiaddr
}

func (h v7ListenOverrideHost) Network() network.Network {
	var base network.Network
	if h.Host != nil {
		base = h.Host.Network()
	}
	return v7ListenOverrideNetwork{Network: base, addresses: h.addresses}
}

type v7ListenOverrideNetwork struct {
	network.Network
	addresses []ma.Multiaddr
}

func (n v7ListenOverrideNetwork) ListenAddresses() []ma.Multiaddr {
	return append([]ma.Multiaddr(nil), n.addresses...)
}

func TestInteractiveV7ReadinessBeforeParentExpiryGetsFullActiveWindow(t *testing.T) {
	parent := networkclock.NewManualSource(time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC))
	n := &Node{clock: networkclock.NewMonitor(parent), interactiveSessions: make(map[string]*interactiveSessionEntry)}
	const sessionID = "00112233445566778899aabbccddeeff"
	entry := &interactiveSessionEntry{v4: &interactiveV4Session{}, v5: &interactiveV5Session{
		inviteV6Protocol:      invite.InteractiveSessionV7ProtocolID,
		v7Phase:               "readiness acknowledged",
		v6ParentExpiryElapsed: time.Second,
	}}
	n.interactiveSessions[sessionID] = entry
	if err := n.beginInteractiveV7Attempt(sessionID); err != nil {
		t.Fatalf("readiness before the signed parent expiry did not start an active window: %v", err)
	}
	if got := entry.v5.v6AttemptDeadline - n.monotonicElapsed(); got != invite.InteractiveV7ConnectWindow {
		t.Fatalf("active deadline was shortened by the parent Invite's final second: got=%s want=%s", got, invite.InteractiveV7ConnectWindow)
	}
	parent.Advance(2 * time.Second)
	if n.sessionExpiredLocked(entry, n.wallNow()) {
		t.Fatal("active v7 connectivity attempt was cancelled at the parent Invite expiry")
	}
	parent.Advance(invite.InteractiveV7ConnectWindow - 2*time.Second)
	if !n.sessionExpiredLocked(entry, n.wallNow()) {
		t.Fatal("active v7 connectivity attempt remained alive beyond its 120-second bound")
	}
}

func TestInteractiveV7AcceptCollectsBoundedLocalSTUNBeforeCandidateSnapshot(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	keyA, idA := newInteractiveNodeKey(t)
	sessionID, challenge, err := invite.NewInteractiveInviteV4Session()
	if err != nil {
		t.Fatal(err)
	}
	coreState := invite.InteractiveCandidateStateV3{
		NetworkID: invite.InteractiveNetworkID, AppVersion: "test",
		Roles: []string{}, Protocols: []string{}, Transports: []string{}, Capabilities: []string{}, ProxyProtocols: []string{},
		Candidates: []invite.InteractiveCandidateV3{},
	}
	core, err := invite.NewInteractiveInviteV4(keyA, sessionID, challenge, coreState, nil)
	if err != nil {
		t.Fatal(err)
	}
	capabilities := []string{"direct-genesis", "ipv4", "quic"}
	profile := invite.ConnectivityProfileV61{SchemaVersion: invite.ConnectivityProfileV61SchemaBase,
		Capabilities: capabilities, EnabledCapabilities: capabilities, AvailableCapabilities: []string{}}
	v7, err := invite.NewInteractiveInviteV7(keyA, core, time.Now(), invite.InteractiveICEParametersV5{}, nil, profile)
	if err != nil {
		t.Fatal(err)
	}
	inviteURI, err := invite.FormatInteractiveInviteV7URI(v7)
	if err != nil {
		t.Fatal(err)
	}
	b := startExternalSTUNTestNode(t)
	observerB := newLocalExternalSTUNResponder(t, net.IPv4(8, 8, 4, 4))
	if err := b.SetExternalSTUNPolicy(ctx, ExternalSTUNPolicy{
		Mode: "auto", CustomServers: []string{observerB.endpoint}, ProviderOnly: observerB.endpoint,
	}); err != nil {
		t.Fatal(err)
	}
	_, unconfirmedPeer := newInteractiveNodeKey(t)
	if _, _, err := b.ProcessInteractiveInviteV7(ctx, inviteURI, unconfirmedPeer); err == nil {
		t.Fatal("v7 responder accepted an Invite before explicit signer confirmation")
	}
	if got := observerB.requests.Load(); got != 0 {
		t.Fatalf("v7 responder probed STUN before explicit signer confirmation: requests=%d", got)
	}
	acceptURI, responder, err := b.ProcessInteractiveInviteV7(ctx, inviteURI, idA)
	if err != nil {
		t.Fatal(err)
	}
	observerB.wait(t)
	answer, err := invite.ParseInteractiveAcceptV7URI(acceptURI, inviteURI)
	if err != nil {
		t.Fatal(err)
	}
	if len(answer.Core.State.Candidates) == 0 || responder.CandidateCount == 0 {
		t.Fatalf("v7 responder signed Accept before retaining its permitted local observation: candidates=%d session=%+v",
			len(answer.Core.State.Candidates), responder)
	}
	var externalCandidate bool
	for _, candidate := range answer.Core.State.Candidates {
		if candidate.Source == "external-stun" && candidate.Claim == "observed-unverified" {
			externalCandidate = true
			break
		}
	}
	if !externalCandidate {
		t.Fatal("v7 responder Accept omitted the bounded external-STUN observation from its signed candidate state")
	}
	state := b.Snapshot().ExternalSTUN
	if len(state.Observations) != 1 || observerB.requests.Load() != 1 {
		t.Fatalf("v7 responder did not retain exactly one real local-observer response: observations=%d local_requests=%d",
			len(state.Observations), observerB.requests.Load())
	}
	if answer.Profile.SessionID != responder.ID {
		t.Fatalf("v7 responder profile was not bound to the accepted session: profile=%q session=%q",
			answer.Profile.SessionID, responder.ID)
	}
}

func TestInteractiveV7FastPathUsesAuthenticatedBootstrapAndExplicitPeerReview(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	keyA, idA := newInteractiveNodeKey(t)
	keyB, idB := newInteractiveNodeKey(t)
	a := startV3DiagnosticNodeOn(t, ctx, keyA, "/ip4/127.0.0.1/tcp/0")
	b := startV3DiagnosticNodeOn(t, ctx, keyB, "/ip4/127.0.0.1/tcp/0")
	if err := a.StartNATDiagnosticRecording(); err != nil {
		t.Fatal(err)
	}
	if err := b.StartNATDiagnosticRecording(); err != nil {
		t.Fatal(err)
	}

	inviteURI, inviter, err := a.CreateInteractiveInviteV7(ctx)
	if err != nil {
		t.Fatal(err)
	}
	parsedInvite, err := invite.ParseInteractiveInviteV7URI(inviteURI)
	if err != nil || parsedInvite.Core.Initiator != idA.String() || parsedInvite.ICE.Available {
		t.Fatalf("v7 Invite did not preserve signed identity or report unavailable ICE: %v", err)
	}
	for _, capability := range []string{"ipv4", "ipv6", "tcp", "quic", "wss", "webrtc-direct", "ice-assisted-quic",
		"distributed-stun", "external-stun", "automatic-port-mapping", "nat-self-discovery", "peer-assisted-coordination",
		"relay-v2", "dcutr", "recovery", "predictive-traversal", "predictor-n-plus-one", "predictor-evm", "predictor-psm",
		"predictor-variable-increment", "predictor-adaptive-statistical", "predictor-combined-portfolio", "wss-coordinator-underlay"} {
		if !slices.Contains(parsedInvite.Profile.Capabilities, capability) {
			t.Fatalf("v7 signed capability profile omitted supported mechanism %q", capability)
		}
	}
	for _, capability := range []string{"direct-genesis", "ipv4", "ipv6", "tcp", "quic", "wss", "webrtc-direct",
		"predictive-traversal", "predictor-n-plus-one", "predictor-evm", "predictor-psm", "predictor-variable-increment",
		"predictor-adaptive-statistical", "predictor-combined-portfolio"} {
		if !slices.Contains(parsedInvite.Profile.EnabledCapabilities, capability) {
			t.Fatalf("v7 signed profile omitted enabled production mechanism %q", capability)
		}
	}
	for _, capability := range []string{"predictive-traversal", "predictor-n-plus-one", "predictor-evm", "predictor-psm",
		"predictor-variable-increment", "predictor-adaptive-statistical", "predictor-combined-portfolio"} {
		if slices.Contains(parsedInvite.Profile.AvailableCapabilities, capability) {
			t.Fatalf("v7 claimed current evidence for %q without a signed prediction", capability)
		}
	}
	for _, capability := range []string{"direct-genesis", "ipv4", "tcp", "recovery"} {
		if !slices.Contains(parsedInvite.Profile.AvailableCapabilities, capability) {
			t.Fatalf("v7 omitted current candidate-derived availability %q", capability)
		}
	}
	if slices.Contains(parsedInvite.Profile.AvailableCapabilities, "webrtc-direct") {
		t.Fatal("v7 advertised WebRTC Direct as currently available without a signed WebRTC candidate")
	}
	if inviter.ProtocolVersion != invite.InteractiveSessionV7Schema || a.ConnectionCount() != 0 {
		t.Fatalf("Invite creation changed the protocol version or started connectivity: session=%+v connections=%d", inviter, a.ConnectionCount())
	}
	if _, _, err := b.ProcessInteractiveInviteV7(ctx, inviteURI, ""); err == nil || !strings.Contains(err.Error(), "explicitly confirmed") {
		t.Fatalf("v7 Invite was accepted without explicit identity confirmation: %v", err)
	}
	acceptURI, responder, err := b.ProcessInteractiveInviteV7(ctx, inviteURI, idA)
	if err != nil {
		t.Fatal(err)
	}
	if !responder.ChecksRunning || responder.ProtocolVersion != invite.InteractiveSessionV7Schema {
		t.Fatalf("v7 did not start its shared planner on a fresh signed contact route: session=%+v", responder)
	}
	parsedAccept, err := invite.ParseInteractiveAcceptV7URI(acceptURI, inviteURI)
	if err != nil || parsedAccept.Core.Responder != idB.String() {
		t.Fatalf("responder did not create a transcript-bound signed Accept: %v", err)
	}
	if err := waitFor(15*time.Second, func() bool {
		peerID, expectedErr := a.InteractiveV7ExpectedPeer(inviteURI)
		return expectedErr == nil && peerID == idB && a.interactiveSession(inviter.ID).State == "awaiting responder identity confirmation"
	}); err != nil {
		t.Fatalf("authenticated Fast Path did not stage the Accept for explicit responder identity review: session=%+v: %v", a.interactiveSession(inviter.ID), err)
	}
	a.interactiveMu.Lock()
	entry := a.interactiveSessions[inviter.ID]
	if entry == nil || entry.v4.accept != nil || entry.v5.v7FastPathAcceptURI == "" {
		a.interactiveMu.Unlock()
		t.Fatal("transport-authenticated contact bypassed explicit Invite identity confirmation")
	}
	a.interactiveMu.Unlock()
	if _, _, err := a.ProcessInteractiveInviteV7(ctx, inviteURI, idB); err != nil {
		t.Fatalf("explicit responder identity confirmation over the existing `connect <URL>` lifecycle failed: %v", err)
	}
	if !a.interactiveSession(inviter.ID).ChecksRunning {
		t.Fatalf("Invite creator did not start the shared Genesis worker after identity confirmation: %+v", a.interactiveSession(inviter.ID))
	}
	if err := waitFor(20*time.Second, func() bool {
		return a.interactiveSession(inviter.ID).State == "session authenticated" &&
			b.interactiveSession(responder.ID).State == "proof response sent · peer receipt unknown" &&
			a.Connected(idB) && b.Connected(idA)
	}); err != nil {
		t.Fatalf("v7 did not complete authenticated TCP Genesis and Invite proof: inviter=%+v responder=%+v: %v",
			a.interactiveSession(inviter.ID), b.interactiveSession(responder.ID), err)
	}
	for _, pair := range []struct {
		from *Node
		to   peer.ID
		text string
	}{{a, idB, "v7 readiness A to B"}, {b, idA, "v7 readiness B to A"}} {
		if _, err := pair.from.Ping(ctx, pair.to); err != nil {
			t.Fatalf("Control/Ping after v7 authenticated Genesis: %v", err)
		}
		message, err := pair.from.SendChat(ctx, pair.to, pair.text)
		if err != nil || message.Status != "delivered" {
			t.Fatalf("Chat after v7 authenticated Genesis: message=%+v err=%v", message, err)
		}
	}
	if view := a.interactiveSession(inviter.ID); view.Transport != "libp2p-tcp" || view.ICENominated || view.ICEQUICPathMatched {
		t.Fatalf("v7 fallback was misreported as ICE/QUIC connectivity: %+v", view)
	}
	for _, pair := range []struct {
		name                string
		node                *Node
		peerID              peer.ID
		proofEvent          string
		proofState          string
		connectionDirection string
		dialInitiator       string
		authorizationState  string
	}{
		{name: "creator", node: a, peerID: idB, proofEvent: "interactive-v4-session-authenticated", proofState: "response-verified-locally",
			connectionDirection: "inbound", dialInitiator: "unknown", authorizationState: "responder-peer-id-confirmed-locally"},
		{name: "recipient", node: b, peerID: idA, proofEvent: "interactive-v4-proof-response-written", proofState: "response-sent-peer-receipt-unknown",
			connectionDirection: "outbound", dialInitiator: "unknown", authorizationState: "invite-consent-confirmed-locally"},
	} {
		events := pair.node.NATDiagnosticEvents()
		var pathObserved, authorizedPathObserved, proofBoundaryObserved, directionObserved bool
		for _, event := range events {
			if event.Peer == pair.peerID.String() || event.Session == inviter.ID || event.Session == responder.ID {
				t.Fatalf("%s NAT diagnostics retained a raw identity/session: %+v", pair.name, event)
			}
			if event.Type == "connection-path-observed" && event.Attributes["direction"] != nil && event.Attributes["transport"] == "tcp" && event.Attributes["path"] == "direct" {
				pathObserved = true
				directionObserved = event.Attributes["direction"] == pair.connectionDirection && event.Attributes["dial_initiator"] == pair.dialInitiator
				if event.Attributes["connectivity_phase"] != "fast-path" {
					t.Fatalf("current v7 direct connection was misattributed to a different phase: %+v", event)
				}
				if event.Attributes["authorization"] == "unknown" {
					t.Fatalf("local invite authorization state was omitted from the path record: %+v", event)
				}
				if event.Attributes["authorization"] == pair.authorizationState {
					authorizedPathObserved = true
				}
			}
			if event.Type == pair.proofEvent && event.Attributes["proof_state"] == pair.proofState {
				proofBoundaryObserved = true
			}
		}
		// This scenario starts with an already authenticated transport connection, so it must
		// report its observed connection direction without inventing a session dial initiator
		// or an attempt boundary. Explicit dial-attempt attribution is covered separately by
		// TestNATInspectorRecordsPlannerBoundariesAndDirectVsRelayAttempts.
		if !pathObserved || !authorizedPathObserved || !proofBoundaryObserved || !directionObserved {
			t.Fatalf("%s opt-in recording missed actual path/direction/proof boundary: path=%t direction=%t proof=%t events=%+v", pair.name, pathObserved, directionObserved, proofBoundaryObserved, events)
		}
	}
	b.interactiveMu.Lock()
	entry = b.interactiveSessions[responder.ID]
	sent := entry != nil && entry.v5 != nil && entry.v5.v7FastPathAcceptSent
	b.interactiveMu.Unlock()
	if !sent {
		t.Fatal("signed Accept was not delivered over the authenticated fast path")
	}
}

func TestInteractiveV7FastPathAutomaticallySynchronizesControlState(t *testing.T) {
	for _, inviteDirection := range []string{"a-creates-invite", "b-creates-invite"} {
		t.Run(inviteDirection, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
			defer cancel()
			keyA, idA := newInteractiveNodeKey(t)
			keyB, idB := newInteractiveNodeKey(t)
			a := startV3DiagnosticNodeOn(t, ctx, keyA, "/ip4/127.0.0.1/tcp/0")
			b := startV3DiagnosticNodeOn(t, ctx, keyB, "/ip4/127.0.0.1/tcp/0")
			if err := a.StartNATDiagnosticRecording(); err != nil {
				t.Fatal(err)
			}
			if err := b.StartNATDiagnosticRecording(); err != nil {
				t.Fatal(err)
			}
			inviter, responder, inviterID, responderID := a, b, idA, idB
			if inviteDirection == "b-creates-invite" {
				inviter, responder, inviterID, responderID = b, a, idB, idA
			}

			inviteURI, inviterSession, err := inviter.CreateInteractiveInviteV7(ctx)
			if err != nil {
				t.Fatalf("create default v7 Invite: %v", err)
			}
			acceptURI, responderSession, err := responder.ProcessInteractiveInviteV7(ctx, inviteURI, inviterID)
			if err != nil || acceptURI == "" {
				t.Fatalf("explicitly accept v7 Invite: accept=%t err=%v", acceptURI != "", err)
			}
			if err := waitFor(15*time.Second, func() bool {
				id, expectedErr := inviter.InteractiveV7ExpectedPeer(inviteURI)
				return expectedErr == nil && id == responderID &&
					inviter.interactiveSession(inviterSession.ID).State == "awaiting responder identity confirmation"
			}); err != nil {
				t.Fatalf("responder Accept was not delivered over the authenticated Fast Path: %v", err)
			}
			if _, _, err := inviter.ProcessInteractiveInviteV7(ctx, inviteURI, responderID); err != nil {
				t.Fatalf("confirm responder identity through the standard v7 lifecycle: %v", err)
			}
			if err := waitFor(15*time.Second, func() bool {
				return inviter.interactiveSession(inviterSession.ID).State == "session authenticated" &&
					responder.interactiveSession(responderSession.ID).State == "proof response sent · peer receipt unknown" &&
					inviter.Connected(responderID) && responder.Connected(inviterID)
			}); err != nil {
				t.Fatalf("v7 Fast Path did not reach authenticated proof: inviter=%+v responder=%+v: %v",
					inviter.interactiveSession(inviterSession.ID), responder.interactiveSession(responderSession.ID), err)
			}

			// Do not call ControlState here: the test checks the ordinary connection
			// notification → bounded background Fetch/Sync path used by AutoRelay.
			if err := waitFor(8*time.Second, func() bool {
				_, inviterKnows := inviter.CachedControlState(responderID)
				_, responderKnows := responder.CachedControlState(inviterID)
				return inviterKnows && responderKnows
			}); err != nil {
				aState, aKnown := inviter.CachedControlState(responderID)
				bState, bKnown := responder.CachedControlState(inviterID)
				t.Fatalf("authenticated v7 Fast Path did not automatically synchronize Control state: inviter known=%t roles=%v revision=%d; responder known=%t roles=%v revision=%d; error=%v",
					aKnown, aState.Roles, aState.Revision, bKnown, bState.Roles, bState.Revision, err)
			}
			for _, side := range []struct {
				name string
				node *Node
				peer peer.ID
			}{
				{name: "inviter", node: inviter, peer: responderID},
				{name: "responder", node: responder, peer: inviterID},
			} {
				state, ok := side.node.CachedControlState(side.peer)
				if !ok || state.PeerID != side.peer.String() || state.Revision == 0 || len(state.Roles) == 0 {
					t.Fatalf("%s did not retain authenticated remote Control declaration: ok=%t state=%+v", side.name, ok, state)
				}
				found := false
				for _, record := range side.node.RegistryPeers() {
					if record.PeerID == side.peer.String() {
						found = record.Confidence == "direct" && record.Revision == state.Revision &&
							len(record.Roles) > 0 && len(record.Capabilities) > 0
						break
					}
				}
				if !found {
					t.Fatalf("%s Registry did not reflect authenticated Control roles/capabilities/revision", side.name)
				}
				var queued, started, fetched, registryReflected, synced bool
				for _, event := range side.node.NATDiagnosticEvents() {
					if event.Peer == side.peer.String() {
						t.Fatalf("%s Control diagnostics retained a raw Peer ID: %+v", side.name, event)
					}
					switch event.Type {
					case "control-sync-queued":
						queued = queued || event.Outcome == "queued"
					case "control-sync-started":
						started = true
					case "control-state-fetch":
						fetched = fetched || event.Outcome == "succeeded" && event.Attributes["control_validated"] == true
					case "control-state-registry":
						registryReflected = registryReflected || event.Outcome == "reflected"
					case "control-state-sync":
						synced = synced || event.Outcome == "succeeded"
					}
				}
				if !queued || !started || !fetched || !registryReflected || !synced {
					t.Fatalf("%s sanitized Control lifecycle trace incomplete: queued=%t started=%t fetched=%t registry=%t synced=%t events=%+v",
						side.name, queued, started, fetched, registryReflected, synced, side.node.NATDiagnosticEvents())
				}
			}
		})
	}
}

func TestInteractiveV7FastPathUsesAuthenticatedContactWithoutFreshPeerCandidates(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	keyA, idA := newInteractiveNodeKey(t)
	keyB, idB := newInteractiveNodeKey(t)
	a := startV3DiagnosticNodeOn(t, ctx, keyA, "/ip4/127.0.0.1/tcp/0")
	b := startV3DiagnosticNodeOn(t, ctx, keyB, "/ip4/127.0.0.1/tcp/0")

	// Model a previously authenticated connection whose old peer endpoint is no
	// longer advertised as a fresh candidate. The live, Peer-ID-authenticated
	// connection remains a valid bounded contact route for this new session.
	if err := a.host.Connect(ctx, peer.AddrInfo{ID: idB, Addrs: b.host.Addrs()}); err != nil && !a.Connected(idB) {
		t.Fatalf("establish the pre-existing authenticated contact connection: %v", err)
	}
	if err := waitFor(5*time.Second, func() bool { return a.Connected(idB) && b.Connected(idA) }); err != nil {
		t.Fatalf("pre-existing authenticated contact route was not ready: %v", err)
	}

	_, created, err := a.CreateInteractiveInviteV7(ctx)
	if err != nil {
		t.Fatal(err)
	}
	originalURI := ""
	a.interactiveMu.Lock()
	if entry := a.interactiveSessions[created.ID]; entry != nil && entry.v5 != nil {
		originalURI = entry.v5.v7InviteURI
	}
	a.interactiveMu.Unlock()
	parsed, err := invite.ParseInteractiveInviteV7URI(originalURI)
	if err != nil {
		t.Fatalf("parse test-created signed v7 Invite: %v", err)
	}

	// Produce a correctly signed v7 Invite with an empty dial-candidate set.
	// This models expired/insufficient endpoint evidence without fabricating a
	// replacement observation or changing the authenticated target connection.
	state := parsed.Core.State
	state.Candidates = []invite.InteractiveCandidateV3{}
	core, err := invite.NewInteractiveInviteV4(keyA, parsed.Core.SessionID, parsed.Core.InitiatorChallenge,
		state, parsed.Core.Coordinators)
	if err != nil {
		t.Fatalf("re-sign the empty-candidate v4 core: %v", err)
	}
	coreURI, err := invite.FormatInteractiveInviteV4URI(core)
	if err != nil {
		t.Fatal(err)
	}
	issued := time.UnixMilli(parsed.IssuedAtUnixMillis)
	profile := a.interactiveV7ConnectivityProfile(created.ID, invite.InteractiveV5Digest(coreURI), core.State,
		invite.InteractiveICEParametersV5{}, nil)
	value, err := invite.NewInteractiveInviteV7(keyA, core, issued, invite.InteractiveICEParametersV5{}, nil, profile)
	if err != nil {
		t.Fatalf("sign v7 Invite without peer dial candidates: %v", err)
	}
	inviteURI, err := invite.FormatInteractiveInviteV7URI(value)
	if err != nil {
		t.Fatal(err)
	}
	signedWithoutCandidates, err := invite.ParseInteractiveInviteV7URI(inviteURI)
	if err != nil || len(signedWithoutCandidates.Core.State.Candidates) != 0 {
		t.Fatalf("test Invite unexpectedly retained dial candidates: %v", err)
	}
	digest := invite.InteractiveV5Digest(inviteURI)
	a.interactiveMu.Lock()
	entry := a.interactiveSessions[created.ID]
	if entry == nil || entry.v4 == nil || entry.v5 == nil {
		a.interactiveMu.Unlock()
		t.Fatal("created v7 session disappeared while installing the signed test Invite")
	}
	entry.v4.invite = &core
	entry.v4.candidateOverrides = map[string]invite.InteractiveCandidateStateV3{idA.String(): core.State}
	entry.candidateExpiryElapsed = make(map[string]time.Duration)
	entry.v5.inviteDigest, entry.v5.inviteV6Digest = digest, digest
	entry.v5.v7InviteURI = inviteURI
	entry.v5.v7Phase = "waiting for acceptance"
	entry.view.State = "waiting for acceptance"
	a.interactiveMu.Unlock()

	if _, _, err := b.ProcessInteractiveInviteV7(ctx, inviteURI, ""); err == nil {
		t.Fatal("authenticated transport bypassed explicit Invite identity confirmation")
	}
	acceptURI, responder, err := b.ProcessInteractiveInviteV7(ctx, inviteURI, idA)
	if err != nil {
		t.Fatalf("accept v7 Invite over an authenticated contact route: %v", err)
	}
	if _, err := invite.ParseInteractiveAcceptV7URI(acceptURI, inviteURI); err != nil {
		t.Fatalf("responder did not create a transcript-bound Accept: %v", err)
	}
	if !b.Connected(idA) {
		t.Fatal("test no longer has the intended authenticated contact route")
	}
	if err := waitFor(10*time.Second, func() bool {
		return a.interactiveSession(created.ID).State == "awaiting responder identity confirmation"
	}); err != nil {
		t.Fatalf("authenticated contact did not carry Accept despite missing fresh peer candidates: inviter=%+v responder=%+v: %v",
			a.interactiveSession(created.ID), b.interactiveSession(responder.ID), err)
	}
	a.interactiveMu.Lock()
	entry = a.interactiveSessions[created.ID]
	stagedWithoutAuthorization := entry != nil && entry.v4.accept == nil && entry.v5.v7FastPathAcceptURI != "" && entry.v5.v7FastPathPeer == idB
	a.interactiveMu.Unlock()
	if !stagedWithoutAuthorization {
		t.Fatal("authenticated contact did not stage the signed Accept for explicit identity review")
	}
	if _, _, err := a.ProcessInteractiveInviteV7(ctx, inviteURI, idB); err != nil {
		t.Fatalf("explicitly confirm the staged Fast Path Accept: %v", err)
	}
	if err := waitFor(15*time.Second, func() bool {
		return a.interactiveSession(created.ID).State == "session authenticated" &&
			b.interactiveSession(responder.ID).State == "proof response sent · peer receipt unknown"
	}); err != nil {
		t.Fatalf("Fast Path did not complete the separately authenticated Invite proof: inviter=%+v responder=%+v: %v",
			a.interactiveSession(created.ID), b.interactiveSession(responder.ID), err)
	}
	b.interactiveMu.Lock()
	entry = b.interactiveSessions[responder.ID]
	sent := entry != nil && entry.v5 != nil && entry.v5.v7FastPathAcceptSent
	b.interactiveMu.Unlock()
	if !sent || !a.Connected(idB) || !b.Connected(idA) {
		t.Fatal("authenticated contact Fast Path did not preserve the target connection")
	}
	if _, err := a.Ping(ctx, idB); err != nil {
		t.Fatalf("Control/Ping failed after the Fast Path proof: %v", err)
	}
	if _, err := b.Ping(ctx, idA); err != nil {
		t.Fatalf("reverse Control/Ping failed after the Fast Path proof: %v", err)
	}
}

func TestInteractiveV7LateRevisionAfterProofDoesNotRestartGenesis(t *testing.T) {
	setTestConfigRootForGenesis(t)
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Second)
	defer cancel()
	keyA, idA := newInteractiveNodeKey(t)
	keyB, idB := newInteractiveNodeKey(t)
	gateB := &asymmetricGenesisGater{blocked: idA}
	start := func(key libcrypto.PrivKey, gate *asymmetricGenesisGater) *Node {
		opts := Options{ListenAddresses: []string{"/ip4/127.0.0.1/tcp/0"}, PortMappingMode: "disabled",
			RelayDiagnostic: true, STUNMode: "disabled", RelayMode: "disabled", DisableHolePunching: true,
			Version: "0.5.17.5.2"}
		if gate != nil {
			opts.testConnectionGater = gate
		}
		n, err := StartWithOptions(ctx, key, opts)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = n.Close() })
		return n
	}
	a, b := start(keyA, nil), start(keyB, gateB)
	for _, n := range []*Node{a, b} {
		if err := waitFor(10*time.Second, func() bool { return n.reachability.snapshot(n.wallNow()).NetworkGeneration > 0 }); err != nil {
			t.Fatalf("network monitor did not become ready: %v", err)
		}
	}

	inviteURI, created, err := a.CreateInteractiveInviteV7(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := b.ProcessInteractiveInviteV7(ctx, inviteURI, ""); err == nil {
		t.Fatal("v7 responder accepted the Invite before explicit local identity confirmation")
	}
	if a.Connected(idB) || b.Connected(idA) || len(b.interactiveSnapshot()) != 0 {
		t.Fatal("unconfirmed Invite created a target connection or local accepted session")
	}
	acceptURI, responder, err := b.ProcessInteractiveInviteV7(ctx, inviteURI, idA)
	if err != nil {
		t.Fatalf("confirmed v7 Invite could not be accepted: %v", err)
	}
	if responder.AuthorizationState != "invite consent confirmed locally" || !responder.ChecksRunning {
		t.Fatalf("local responder consent or bounded planner start was not visible: %+v", responder)
	}
	if err := waitFor(10*time.Second, func() bool { return gateB.attempts.Load() > 0 }); err != nil {
		t.Fatalf("blocked responder-first dial was not observed: %v", err)
	}

	// This models the delayed OOB Accept/revision ordering: the recipient's
	// first outbound attempt cannot reach the Invite creator, so the creator
	// imports the signed Accept and connects in the opposite direction.
	revisionURI, connected, err := a.ProcessInteractiveInviteV7(ctx, acceptURI, idB)
	if err != nil || revisionURI == "" {
		t.Fatalf("Invite creator did not produce the signed delayed candidate revision: session=%+v err=%v", connected, err)
	}
	if err := waitFor(20*time.Second, func() bool {
		return a.interactiveSession(created.ID).State == "session authenticated" &&
			b.interactiveSession(responder.ID).State == "proof response sent · peer receipt unknown" &&
			!b.interactiveSession(responder.ID).ChecksRunning && a.Connected(idB) && b.Connected(idA)
	}); err != nil {
		t.Fatalf("opposite-direction Genesis did not finish the local proof lifecycle: creator=%+v recipient=%+v: %v",
			a.interactiveSession(created.ID), b.interactiveSession(responder.ID), err)
	}

	before := b.interactiveSession(responder.ID)
	if before.ProofState != "response sent · peer receipt unknown" || before.AuthorizationState != "invite consent confirmed locally" {
		t.Fatalf("responder did not expose its local authorization/proof boundary: %+v", before)
	}
	if revisionURI == "" {
		t.Fatal("delayed candidate revision was not available for the regression check")
	}
	message, after, err := b.ProcessInteractiveInviteV7(ctx, revisionURI, "")
	if err != nil {
		t.Fatalf("valid late candidate revision should be safely consumed after local proof response: %v", err)
	}
	if message != "" || after.State != before.State || after.ProofState != before.ProofState ||
		after.AuthorizationState != before.AuthorizationState || after.ChecksRunning || after.Attempts != before.Attempts {
		t.Fatalf("late revision changed completed proof state or restarted Genesis: before=%+v after=%+v message=%q", before, after, message)
	}
	b.interactiveMu.Lock()
	phase := b.interactiveSessions[responder.ID].v5.v7Phase
	b.interactiveMu.Unlock()
	if phase != "proof-response-sent" {
		t.Fatalf("responder v7 phase = %q, want local proof response sent", phase)
	}

	for _, direction := range []struct {
		from  *Node
		to    peer.ID
		label string
	}{{a, idB, "creator to recipient"}, {b, idA, "recipient to creator"}} {
		state, err := direction.from.ControlState(ctx, direction.to)
		if err != nil || state.PeerID != direction.to.String() {
			t.Fatalf("Control failed %s after proof: state=%+v err=%v", direction.label, state, err)
		}
		if _, err := direction.from.Ping(ctx, direction.to); err != nil {
			t.Fatalf("Ping failed %s after proof: %v", direction.label, err)
		}
		chat, err := direction.from.SendChat(ctx, direction.to, "late v7 revision proof state "+direction.label)
		if err != nil || chat.Status != "delivered" {
			t.Fatalf("Chat failed %s after proof: message=%+v err=%v", direction.label, chat, err)
		}
	}

	const failedWriteSession = "proof-write-failure"
	requestFrame := []byte("synthetic signed proof frame for write-failure state test")
	digest := sha256.Sum256(requestFrame)
	requestDigest := hex.EncodeToString(digest[:])
	b.interactiveMu.Lock()
	b.interactiveSessions[failedWriteSession] = &interactiveSessionEntry{
		view: invite.InteractiveSession{ID: failedWriteSession, PeerID: idA.String(), Direction: "responder", State: "waiting for v4 initiator"},
		v4: &interactiveV4Session{proofRequests: map[string]interactiveV4ProofReplay{
			"nonce": {requestDigest: requestDigest},
		}, proofResponseWritesPending: 1, proofState: "request verified · response prepared for write"},
		v5: &interactiveV5Session{inviteV6Protocol: invite.InteractiveSessionV7ProtocolID, v7Phase: "revision received"},
	}
	b.interactiveMu.Unlock()
	b.completeInteractiveV4ProofResponseWrite(failedWriteSession, "nonce", requestFrame, errors.New("test-only response write failure"))
	failedWrite := b.interactiveSession(failedWriteSession)
	b.interactiveMu.Lock()
	failedPhase := b.interactiveSessions[failedWriteSession].v5.v7Phase
	delete(b.interactiveSessions, failedWriteSession)
	b.interactiveMu.Unlock()
	if failedWrite.State != "waiting for v4 initiator" || failedWrite.ProofState != "response write failed" || failedPhase != "revision received" {
		t.Fatalf("failed local write was reported as a sent proof response: session=%+v phase=%q", failedWrite, failedPhase)
	}

	const cancelledSession = "cancelled-during-proof-write"
	b.interactiveMu.Lock()
	b.interactiveSessions[cancelledSession] = &interactiveSessionEntry{
		view: invite.InteractiveSession{ID: cancelledSession, PeerID: idA.String(), Direction: "responder", State: "cancelled"},
		v4: &interactiveV4Session{proofRequests: map[string]interactiveV4ProofReplay{
			"nonce": {requestDigest: requestDigest},
		}, proofResponseWritesPending: 1, proofState: "request verified · response prepared for write"},
		v5: &interactiveV5Session{inviteV6Protocol: invite.InteractiveSessionV7ProtocolID, v7Phase: "revision received"},
	}
	b.interactiveMu.Unlock()
	b.completeInteractiveV4ProofResponseWrite(cancelledSession, "nonce", requestFrame, nil)
	cancelled := b.interactiveSession(cancelledSession)
	b.interactiveMu.Lock()
	cancelledPhase := b.interactiveSessions[cancelledSession].v5.v7Phase
	delete(b.interactiveSessions, cancelledSession)
	b.interactiveMu.Unlock()
	if cancelled.State != "cancelled" || cancelled.ProofState != "response sent · peer receipt unknown" || cancelledPhase != "proof-response-sent" {
		t.Fatalf("successful proof write resurrected or erased a terminal session state: session=%+v phase=%q", cancelled, cancelledPhase)
	}
}

func TestInteractiveV7FastPathFailureFallsBackToFreshRevisionWithinSameBudget(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	keyA, idA := newInteractiveNodeKey(t)
	keyB, idB := newInteractiveNodeKey(t)
	start := func(key libcrypto.PrivKey, blocked peer.ID) *Node {
		options := Options{ListenAddresses: []string{"/ip4/127.0.0.1/tcp/0"}, RelayDiagnostic: true,
			STUNMode: "disabled", RelayMode: "disabled", DisableHolePunching: true, Version: "0.5.17.5.2"}
		if blocked != "" {
			// Unlike the relay diagnostic gate, this address-only fixture rejects
			// every target path, including a relay multiaddress, for both peers.
			options.testConnectionGater = &asymmetricGenesisGater{blocked: blocked}
		}
		n, err := StartWithOptions(ctx, key, options)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = n.Close() })
		return n
	}
	// Block both dial directions so simultaneous Genesis cannot turn this
	// fallback test into an accidental successful Fast Path control.
	a, b := start(keyA, idB), start(keyB, idA)
	if err := b.StartNATDiagnosticRecording(); err != nil {
		t.Fatal(err)
	}
	if err := waitFor(10*time.Second, func() bool {
		return a.currentNetworkGeneration(a.wallNow()) != 0 && b.currentNetworkGeneration(b.wallNow()) != 0
	}); err != nil {
		t.Fatal(err)
	}
	inviteURI, inviter, err := a.CreateInteractiveInviteV7(ctx)
	if err != nil {
		t.Fatal(err)
	}
	acceptURI, recipient, err := b.ProcessInteractiveInviteV7(ctx, inviteURI, idA)
	if err != nil || acceptURI == "" {
		t.Fatalf("recipient did not produce the signed Accept: accept=%t session=%+v err=%v", acceptURI != "", recipient, err)
	}
	if err := waitFor(8*time.Second, func() bool {
		b.interactiveMu.Lock()
		defer b.interactiveMu.Unlock()
		entry := b.interactiveSessions[recipient.ID]
		if entry == nil || entry.v4 == nil || !entry.v4.checksRunning || entry.v4.dialAttempts == 0 {
			return false
		}
		for _, observation := range entry.connectivityStrategies {
			if observation.name == strategyInteractiveDirect && (observation.outcome == "failed" || observation.outcome == "cancelled") {
				return true
			}
		}
		return false
	}); err != nil {
		t.Fatalf("eligible Fast Path did not start the shared Genesis worker: %+v %v", b.interactiveSession(recipient.ID), err)
	}
	b.interactiveMu.Lock()
	before := b.interactiveSessions[recipient.ID].v4.checkDeadlineElapsed
	beforeAttempts := b.interactiveSessions[recipient.ID].v4.dialAttempts
	if beforeAttempts == 0 {
		b.interactiveMu.Unlock()
		t.Fatal("Fast Path failure was not observed after a real shared-budget dial attempt")
	}
	b.interactiveMu.Unlock()
	revisionURI, _, err := a.ProcessInteractiveInviteV7(ctx, acceptURI, idB)
	if err != nil || revisionURI == "" {
		t.Fatalf("inviter did not produce a fresh signed revision for fallback: revision=%t err=%v", revisionURI != "", err)
	}
	readinessURI, resumed, err := b.ProcessInteractiveInviteV7(ctx, revisionURI, "")
	if err != nil {
		t.Fatalf("active Fast Path worker did not yield to the signed fallback revision: %v", err)
	}
	if readinessURI == "" || !resumed.ChecksRunning {
		t.Fatalf("responder did not return signed readiness and resume shared Genesis after revision: readiness=%t session=%+v", readinessURI != "", resumed)
	}
	b.interactiveMu.Lock()
	after := b.interactiveSessions[recipient.ID].v4.checkDeadlineElapsed
	afterAttempts := b.interactiveSessions[recipient.ID].v4.dialAttempts
	priorDirectFailed := false
	for _, observation := range b.interactiveSessions[recipient.ID].connectivityStrategies {
		if observation.name == strategyInteractiveDirect && (observation.outcome == "failed" || observation.outcome == "cancelled") {
			priorDirectFailed = true
		}
	}
	b.interactiveMu.Unlock()
	if after != before || afterAttempts < beforeAttempts || !priorDirectFailed {
		t.Fatalf("fallback reset the common deadline/budget or lost the failed Direct trace: deadline %s -> %s, dials %d -> %d, trace=%+v",
			before, after, beforeAttempts, afterAttempts, b.interactiveSession(recipient.ID).ConnectivityStrategyTrace)
	}
	parsedReadiness, err := invite.ParseInteractiveReadinessV7URI(readinessURI, inviteURI, acceptURI, revisionURI, idA)
	if err != nil {
		t.Fatalf("responder readiness was not bound to the active Invite/Accept/revision: %v", err)
	}
	if parsedReadiness.Sender != idB.String() {
		t.Fatalf("readiness signer = %q, want responder %q", parsedReadiness.Sender, idB)
	}
	a.interactiveMu.Lock()
	initiatorEntry := a.interactiveSessions[inviter.ID]
	initiatorBefore := initiatorEntry.v4.checkDeadlineElapsed
	initiatorAttempts := initiatorEntry.v4.dialAttempts
	initiatorRunID := initiatorEntry.v4.checkRunID
	localState, hasLocalState := initiatorEntry.v4.candidateOverrides[idA.String()]
	if !hasLocalState || len(localState.Candidates) == 0 {
		a.interactiveMu.Unlock()
		t.Fatalf("initiator has no local candidate state to expire for the stale-snapshot control: %+v", localState)
	}
	for _, candidate := range localState.Candidates {
		initiatorEntry.candidateExpiryElapsed[interactiveV4CandidateDeadlineKey(idA.String(), candidate.ObservationID)] = a.monotonicElapsed() - time.Second
	}
	a.interactiveMu.Unlock()
	updatedRevisionURI, refreshedInitiator, err := a.ProcessInteractiveInviteV7(ctx, readinessURI, "")
	if err != nil || updatedRevisionURI == "" || !refreshedInitiator.ChecksRunning {
		t.Fatalf("stale local snapshot was not refreshed through a signed revision within the active attempt: revision=%t session=%+v err=%v", updatedRevisionURI != "", refreshedInitiator, err)
	}
	a.interactiveMu.Lock()
	initiatorEntry = a.interactiveSessions[inviter.ID]
	initiatorAfter := initiatorEntry.v4.checkDeadlineElapsed
	initiatorAfterAttempts := initiatorEntry.v4.dialAttempts
	initiatorAfterRunID := initiatorEntry.v4.checkRunID
	a.interactiveMu.Unlock()
	if initiatorAfter != initiatorBefore ||
		initiatorAfterAttempts < initiatorAttempts || initiatorAfterRunID != initiatorRunID+1 {
		t.Fatalf("stale-snapshot refresh reset the common attempt: deadline %s -> %s, dials %d -> %d, runs %d -> %d",
			initiatorBefore, initiatorAfter, initiatorAttempts, initiatorAfterAttempts, initiatorRunID, initiatorAfterRunID)
	}
	b.interactiveMu.Lock()
	responderBeforeSecondRevision := b.interactiveSessions[recipient.ID].v4.checkRunID
	b.interactiveMu.Unlock()
	secondReadinessURI, resumedResponder, err := b.ProcessInteractiveInviteV7(ctx, updatedRevisionURI, "")
	if err != nil || secondReadinessURI == "" || !resumedResponder.ChecksRunning {
		t.Fatalf("responder did not refresh its signed snapshot for the new candidate revision: readiness=%t session=%+v err=%v", secondReadinessURI != "", resumedResponder, err)
	}
	parsedSecondReadiness, err := invite.ParseInteractiveReadinessV7URI(secondReadinessURI, inviteURI, acceptURI, updatedRevisionURI, idA)
	if err != nil || parsedSecondReadiness.Sender != idB.String() {
		t.Fatalf("second responder readiness was not transcript-bound to the replacement revision: sender=%q err=%v", parsedSecondReadiness.Sender, err)
	}
	b.interactiveMu.Lock()
	responderAfterSecondRevision := b.interactiveSessions[recipient.ID].v4.checkRunID
	b.interactiveMu.Unlock()
	if responderAfterSecondRevision != responderBeforeSecondRevision+1 {
		t.Fatalf("new candidate revision did not resume exactly one responder worker: runs %d -> %d", responderBeforeSecondRevision, responderAfterSecondRevision)
	}
	ackURI, resumedInitiator, err := a.ProcessInteractiveInviteV7(ctx, secondReadinessURI, "")
	if err != nil || ackURI == "" || !resumedInitiator.ChecksRunning {
		t.Fatalf("initiator did not install fresh readiness after its signed candidate refresh: ack=%t session=%+v err=%v", ackURI != "", resumedInitiator, err)
	}
	a.interactiveMu.Lock()
	initiatorEntry = a.interactiveSessions[inviter.ID]
	installedState, hasInstalledState := initiatorEntry.v4.candidateOverrides[idB.String()]
	initiatorFinalDeadline := initiatorEntry.v4.checkDeadlineElapsed
	initiatorFinalRuns := initiatorEntry.v4.checkRunID
	a.interactiveMu.Unlock()
	if !hasInstalledState || installedState.PeerID != parsedSecondReadiness.State.PeerID ||
		len(installedState.Candidates) != len(parsedSecondReadiness.State.Candidates) || initiatorFinalDeadline != initiatorBefore ||
		initiatorFinalRuns != initiatorAfterRunID+1 {
		t.Fatalf("fresh responder readiness was not installed with one same-deadline resume: installed=%t deadline %s -> %s runs %d -> %d",
			hasInstalledState, initiatorBefore, initiatorFinalDeadline, initiatorAfterRunID, initiatorFinalRuns)
	}
	if _, _, err := b.ProcessInteractiveInviteV7(ctx, ackURI, ""); err != nil {
		t.Fatalf("responder did not accept the signed readiness acknowledgement: %v", err)
	}
	b.interactiveMu.Lock()
	responderAfterAckRunID := b.interactiveSessions[recipient.ID].v4.checkRunID
	b.interactiveMu.Unlock()
	if responderAfterAckRunID != responderAfterSecondRevision {
		t.Fatalf("readiness acknowledgement launched a duplicate responder worker: run %d -> %d", responderAfterSecondRevision, responderAfterAckRunID)
	}
	if inviter.State == "session authenticated" {
		t.Fatal("blocked contact path unexpectedly completed the Fast Path")
	}
	var directStarted, directFinished, revisionObserved bool
	for _, event := range b.NATDiagnosticEvents() {
		if event.Type == "interactive-v4-connectivity-attempt" && event.Attributes["path"] == "direct" && event.Attributes["attempt_index"] == 1 {
			directStarted = true
		}
		if event.Type == "dial-attempt-finished" && event.Attributes["path"] == "direct" && event.Outcome == "failed" {
			directFinished = true
		}
		if event.Type == "interactive-v7-candidate-revision-received" && event.Attributes["candidate_sequence"] != nil && event.Attributes["connectivity_phase"] == "interactive-fallback" {
			revisionObserved = true
		}
	}
	if !directStarted || !directFinished || !revisionObserved {
		t.Fatalf("opt-in diagnostics did not preserve the failed Fast Path and signed-revision boundary: started=%t finished=%t revision=%t events=%+v",
			directStarted, directFinished, revisionObserved, b.NATDiagnosticEvents())
	}
}

func TestInteractiveV7ImmediateWarmFastPathConsecutiveSessions(t *testing.T) {
	for _, direction := range []string{"a-to-b", "b-to-a"} {
		t.Run(direction, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
			defer cancel()
			keyA, idA := newInteractiveNodeKey(t)
			keyB, idB := newInteractiveNodeKey(t)
			a := startV3DiagnosticNodeOn(t, ctx, keyA, "/ip4/127.0.0.1/tcp/0")
			b := startV3DiagnosticNodeOn(t, ctx, keyB, "/ip4/127.0.0.1/tcp/0")
			initiator, responder, initiatorID, responderID := a, b, idA, idB
			if direction == "b-to-a" {
				initiator, responder, initiatorID, responderID = b, a, idB, idA
			}
			for sessionIndex := 0; sessionIndex < 2; sessionIndex++ {
				inviteURI, inviter, err := initiator.CreateInteractiveInviteV7(ctx)
				if err != nil {
					t.Fatalf("session %d: create default v7 Invite: %v", sessionIndex+1, err)
				}
				acceptURI, responderSession, err := responder.ProcessInteractiveInviteV7(ctx, inviteURI, initiatorID)
				if err != nil {
					t.Fatalf("session %d: accept v7 Invite: %v", sessionIndex+1, err)
				}
				if _, _, err := initiator.ProcessInteractiveInviteV7(ctx, acceptURI, responderID); err != nil {
					t.Fatalf("session %d: process signed v7 Accept: %v", sessionIndex+1, err)
				}
				if err := waitFor(12*time.Second, func() bool {
					state := initiator.interactiveSession(inviter.ID).State
					return state == "session authenticated" || state == "proof failed"
				}); err != nil {
					t.Fatalf("session %d: v7 proof did not reach a terminal result: %+v: %v", sessionIndex+1, initiator.interactiveSession(inviter.ID), err)
				}
				if got := initiator.interactiveSession(inviter.ID); got.State != "session authenticated" {
					t.Fatalf("session %d: immediate warm v7 proof failed: initiator=%+v responder=%+v events=%+v",
						sessionIndex+1, got, responder.interactiveSession(responderSession.ID), drainNodeEvents(responder))
				}
				if !initiator.Connected(responderID) || !responder.Connected(initiatorID) {
					t.Fatalf("session %d: authenticated v7 proof did not preserve the warm connection", sessionIndex+1)
				}
			}
		})
	}
}

func TestInteractiveV7AcceptAtRequestedDelaysKeepsSignedParentDeadline(t *testing.T) {
	delays := []time.Duration{30 * time.Minute, 60 * time.Minute, 89*time.Minute + 59*time.Second}
	for _, delay := range delays {
		t.Run(delay.String(), func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
			defer cancel()
			keyA, idA := newInteractiveNodeKey(t)
			keyB, idB := newInteractiveNodeKey(t)
			source := networkclock.NewManualSource(time.Now().UTC().Round(time.Millisecond))
			start := func(key libcrypto.PrivKey) *Node {
				t.Helper()
				n, err := StartWithOptions(ctx, key, Options{ListenAddresses: []string{"/ip4/127.0.0.1/tcp/0"},
					RelayDiagnostic: true, STUNMode: "disabled", RelayMode: "disabled", DisableHolePunching: true,
					Version: "0.5.17.5.2", ClockSource: source})
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = n.Close() })
				return n
			}
			a, b := start(keyA), start(keyB)
			if err := waitFor(10*time.Second, func() bool {
				return a.currentNetworkGeneration(a.wallNow()) != 0 && b.currentNetworkGeneration(b.wallNow()) != 0
			}); err != nil {
				t.Fatalf("manual-clock test nodes did not become ready: %v", err)
			}
			inviteURI, created, err := a.CreateInteractiveInviteV7(ctx)
			if err != nil {
				t.Fatal(err)
			}
			outer, err := invite.ParseInteractiveInviteV7URI(inviteURI)
			if err != nil {
				t.Fatal(err)
			}
			a.expireInteractiveV5ICE(created.ID, "test delayed v7 Accept")
			source.Advance(delay)
			acceptURI, accepted, err := b.ProcessInteractiveInviteV7(ctx, inviteURI, idA)
			if err != nil {
				t.Fatalf("v7 Invite was rejected after %s: %v", delay, err)
			}
			answer, err := invite.ParseInteractiveAcceptV7URI(acceptURI, inviteURI)
			if err != nil {
				t.Fatal(err)
			}
			acceptedAt := source.WallNow()
			if answer.Profile.IssuedAtUnixMillis != acceptedAt.UnixMilli() || !invite.ConnectivityProfileFreshV7(&answer.Profile, acceptedAt) {
				t.Fatalf("Accept did not carry a new local snapshot at delayed acceptance %s", delay)
			}
			if accepted.ChecksRunning || accepted.ProtocolVersion != invite.InteractiveSessionV7Schema || b.ConnectionCount() != 0 {
				t.Fatalf("delayed v7 acceptance started a connectivity attempt: session=%+v connections=%d", accepted, b.ConnectionCount())
			}
			remaining, err := invite.InteractiveV7ParentRemaining(outer.IssuedAtUnixMillis, outer.ParentTTLMillis, acceptedAt)
			if err != nil {
				t.Fatal(err)
			}
			b.interactiveMu.Lock()
			entry := b.interactiveSessions[accepted.ID]
			if entry == nil || entry.v5 == nil {
				b.interactiveMu.Unlock()
				t.Fatal("accepted v7 session state was not retained")
			}
			gotRemaining := entry.v5.v6ParentExpiryElapsed - b.monotonicElapsed()
			remoteProfileInstalled := entry.v5.remoteProfile != nil
			remoteICEAvailable := entry.v5.remoteICE.Available
			b.interactiveMu.Unlock()
			if gotRemaining != remaining {
				t.Fatalf("parent deadline was renewed on receipt after %s: remaining=%s want=%s", delay, gotRemaining, remaining)
			}
			initialFreshness, err := invite.InteractiveV7SnapshotFreshnessAt(outer.Core.Initiator, outer.Core.SessionID,
				outer.Core.State, outer.ICE, outer.Predictions, outer.Profile, acceptedAt)
			if err != nil {
				t.Fatalf("could not classify the original Invite evidence after %s: %v", delay, err)
			}
			if remoteProfileInstalled != (initialFreshness.ProfileRemaining > 0) {
				t.Fatalf("original profile availability=%t disagrees with remaining snapshot freshness %s after %s", remoteProfileInstalled, initialFreshness.ProfileRemaining, delay)
			}
			if len(initialFreshness.CandidateRemaining) != 0 && delay >= invite.InteractiveV6MaxTTL {
				t.Fatalf("expired short-lived candidates were retained after %s: %v", delay, initialFreshness.CandidateRemaining)
			}
			if remoteICEAvailable != (initialFreshness.ICERemaining > 0) {
				t.Fatalf("initial ICE credentials availability=%t disagrees with remaining freshness %s after %s", remoteICEAvailable, initialFreshness.ICERemaining, delay)
			}

			updateURI, _, err := a.ProcessInteractiveInviteV7(ctx, acceptURI, idB)
			if err != nil {
				t.Fatalf("initiator could not refresh after delayed Accept at %s: %v", delay, err)
			}
			if updateURI == "" || !a.interactiveSession(created.ID).ChecksRunning {
				t.Fatalf("initiator did not start the shared planner after its single signed candidate revision at %s: session=%+v", delay, a.interactiveSession(created.ID))
			}
			_, acceptedRevision, err := b.ProcessInteractiveInviteV7(ctx, updateURI, "")
			if err != nil {
				t.Fatalf("responder could not install the signed revision and start Genesis after %s: %v", delay, err)
			}
			if !acceptedRevision.ChecksRunning {
				t.Fatalf("responder did not start the shared planner after its single signed revision at %s: %+v", delay, acceptedRevision)
			}
			if err := waitFor(15*time.Second, func() bool {
				return a.interactiveSession(created.ID).State == "session authenticated" &&
					b.interactiveSession(accepted.ID).State == "proof response sent · peer receipt unknown" &&
					a.Connected(idB) && b.Connected(idA)
			}); err != nil {
				t.Fatalf("delayed v7 exchange at %s did not complete authenticated Genesis and session proof: A=%+v B=%+v: %v",
					delay, a.interactiveSession(created.ID), b.interactiveSession(accepted.ID), err)
			}
			for _, view := range []invite.InteractiveSession{a.interactiveSession(created.ID), b.interactiveSession(accepted.ID)} {
				if view.Transport != "libp2p-tcp" || view.ICENominated || view.ICEQUICPathMatched {
					t.Fatalf("delayed v7 lifecycle reported a path other than its authenticated TCP Direct connection at %s: %+v", delay, view)
				}
			}
			for _, direction := range []struct {
				from *Node
				to   peer.ID
				name string
			}{{a, idB, "A to B"}, {b, idA, "B to A"}} {
				state, err := direction.from.ControlState(ctx, direction.to)
				if err != nil || state.PeerID != direction.to.String() {
					t.Fatalf("delayed authenticated v7 connection failed Control %s after %s: state=%+v err=%v", direction.name, delay, state, err)
				}
				if _, err := direction.from.Ping(ctx, direction.to); err != nil {
					t.Fatalf("delayed authenticated v7 connection failed Ping %s after %s: %v", direction.name, delay, err)
				}
				chat, err := direction.from.SendChat(ctx, direction.to, "delayed v7 readiness "+direction.name+" "+delay.String())
				if err != nil || chat.Status != "delivered" {
					t.Fatalf("delayed authenticated v7 connection failed Chat %s after %s: message=%+v err=%v", direction.name, delay, chat, err)
				}
			}
		})
	}
}

func TestInteractiveV7AcceptRejectsInviteAfterParentLifetime(t *testing.T) {
	for _, delay := range []time.Duration{invite.InteractiveV7ParentLifetime, invite.InteractiveV7ParentLifetime + time.Second} {
		t.Run(delay.String(), func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			keyA, idA := newInteractiveNodeKey(t)
			keyB, _ := newInteractiveNodeKey(t)
			source := networkclock.NewManualSource(time.Now().UTC().Round(time.Millisecond))
			start := func(key libcrypto.PrivKey) *Node {
				t.Helper()
				n, err := StartWithOptions(ctx, key, Options{ListenAddresses: []string{"/ip4/127.0.0.1/tcp/0"},
					RelayDiagnostic: true, STUNMode: "disabled", RelayMode: "disabled", DisableHolePunching: true,
					Version: "0.5.17.5.2", ClockSource: source})
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = n.Close() })
				return n
			}
			a, b := start(keyA), start(keyB)
			if err := waitFor(10*time.Second, func() bool {
				return a.currentNetworkGeneration(a.wallNow()) != 0 && b.currentNetworkGeneration(b.wallNow()) != 0
			}); err != nil {
				t.Fatalf("manual-clock test nodes did not become ready: %v", err)
			}
			inviteURI, created, err := a.CreateInteractiveInviteV7(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if created.ExpiresAt.Sub(created.IssuedAt) != invite.InteractiveV7ParentLifetime {
				t.Fatalf("created v7 parent lifetime = %s, want %s", created.ExpiresAt.Sub(created.IssuedAt), invite.InteractiveV7ParentLifetime)
			}
			source.Advance(delay)
			acceptURI, _, err := b.ProcessInteractiveInviteV7(ctx, inviteURI, idA)
			if !errors.Is(err, invite.ErrSessionExpired) {
				t.Fatalf("v7 Invite accepted after %s or returned the wrong error: accept=%t err=%v", delay, acceptURI != "", err)
			}
			if acceptURI != "" || len(b.Snapshot().InteractiveSessions) != 0 {
				t.Fatalf("expired v7 Invite created an Accept/session after %s: accept=%t sessions=%+v", delay, acceptURI != "", b.Snapshot().InteractiveSessions)
			}
		})
	}
}
