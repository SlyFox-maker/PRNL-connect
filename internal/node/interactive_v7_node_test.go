package node

import (
	"context"
	"strings"
	"testing"
	"time"

	libcrypto "github.com/libp2p/go-libp2p/core/crypto"
	"github.com/libp2p/go-libp2p/core/peer"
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

func TestInteractiveV7RemoteSnapshotInstallsOnlyRemainingMonotonicFreshness(t *testing.T) {
	_, target := newInteractiveNodeKey(t)
	source := networkclock.NewManualSource(time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC))
	n := &Node{clock: networkclock.NewMonitor(source), interactiveSessions: make(map[string]*interactiveSessionEntry)}
	const sessionID = "00112233445566778899aabbccddeeff"
	const observationID = "101112131415161718191a1b1c1d1e1f"
	entry := &interactiveSessionEntry{v4: &interactiveV4Session{}, v5: &interactiveV5Session{}, candidateExpiryElapsed: make(map[string]time.Duration)}
	n.interactiveSessions[sessionID] = entry
	state := invite.InteractiveCandidateStateV3{PeerID: target.String(), Candidates: []invite.InteractiveCandidateV3{{ObservationID: observationID, FreshnessTTLMillis: 15_000}}}
	remaining := map[string]time.Duration{observationID: 4 * time.Second}
	n.interactiveMu.Lock()
	n.refreshInteractiveV7RemoteCandidateDeadlinesLocked(entry, state, remaining)
	n.interactiveMu.Unlock()
	profile := invite.ConnectivityProfileV61{SessionID: sessionID, TTLMillis: 15_000, IssuedAtUnixMillis: source.WallNow().UnixMilli()}
	freshness := invite.InteractiveV7SnapshotFreshness{ProfileRemaining: 4 * time.Second}
	if !n.installInteractiveV7Profile(sessionID, profile, freshness) {
		t.Fatal("fresh v7 remote profile was not installed")
	}
	key := interactiveV4CandidateDeadlineKey(target.String(), observationID)
	if got := entry.candidateExpiryElapsed[key] - source.MonotonicElapsed(); got != 4*time.Second {
		t.Fatalf("remote candidate TTL was restarted at its signed maximum: got=%s want=4s", got)
	}
	if got := entry.v5.remoteProfileDeadline - source.MonotonicElapsed(); got != 4*time.Second {
		t.Fatalf("remote profile TTL was restarted at its signed maximum: got=%s want=4s", got)
	}
	source.Advance(4 * time.Second)
	if entry.candidateExpiryElapsed[key] > source.MonotonicElapsed() || entry.v5.remoteProfileDeadline > source.MonotonicElapsed() {
		t.Fatal("remote snapshot remained fresh after its signed remaining TTL elapsed")
	}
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

func TestInteractiveV7ReadinessUsesSharedAuthenticatedTCPGenesis(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	keyA, idA := newInteractiveNodeKey(t)
	keyB, idB := newInteractiveNodeKey(t)
	a := startV3DiagnosticNodeOn(t, ctx, keyA, "/ip4/127.0.0.1/tcp/0")
	b := startV3DiagnosticNodeOn(t, ctx, keyB, "/ip4/127.0.0.1/tcp/0")

	inviteURI, inviter, err := a.CreateInteractiveInviteV7(ctx)
	if err != nil {
		t.Fatal(err)
	}
	parsedInvite, err := invite.ParseInteractiveInviteV7URI(inviteURI)
	if err != nil || parsedInvite.Core.Initiator != idA.String() || parsedInvite.ICE.Available {
		t.Fatalf("v7 Invite did not preserve signed identity or report unavailable ICE: %v", err)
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
	if responder.ChecksRunning || responder.ProtocolVersion != invite.InteractiveSessionV7Schema || b.ConnectionCount() != 0 {
		t.Fatalf("v7 Invite acceptance started connectivity before readiness: session=%+v connections=%d", responder, b.ConnectionCount())
	}
	updateURI, _, err := a.ProcessInteractiveInviteV7(ctx, acceptURI, idB)
	if err != nil {
		t.Fatal(err)
	}
	if a.interactiveSession(inviter.ID).ChecksRunning || a.ConnectionCount() != 0 {
		t.Fatal("v7 initiator started connectivity before receiving responder readiness")
	}
	readyURI, _, err := b.ProcessInteractiveInviteV7(ctx, updateURI, "")
	if err != nil {
		t.Fatal(err)
	}
	if !a.interactiveV7LocalSnapshotCurrent(inviter.ID) {
		t.Fatal("fresh v7 candidate snapshot was rejected before readiness")
	}
	if b.interactiveSession(responder.ID).ChecksRunning || b.ConnectionCount() != 0 {
		t.Fatal("v7 responder started connectivity before signed readiness acknowledgement")
	}
	ackURI, _, err := a.ProcessInteractiveInviteV7(ctx, readyURI, "")
	if err != nil {
		t.Fatal(err)
	}
	if ackURI == "" || !a.interactiveSession(inviter.ID).ChecksRunning {
		t.Fatalf("initiator did not begin the bounded shared worker after acknowledging readiness: token=%t session=%+v", ackURI != "", a.interactiveSession(inviter.ID))
	}
	if _, _, err := b.ProcessInteractiveInviteV7(ctx, ackURI, ""); err != nil {
		t.Fatal(err)
	}
	if _, _, err := b.ProcessInteractiveInviteV7(ctx, ackURI+"x", ""); err == nil {
		t.Fatal("a changed replay of the consumed readiness acknowledgement was accepted")
	}
	if _, _, err := b.ProcessInteractiveInviteV7(ctx, ackURI, ""); err != nil {
		t.Fatalf("an exact duplicate acknowledgement was not handled idempotently: %v", err)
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
}

func TestInteractiveV7AcceptAtRequestedDelaysKeepsSignedParentDeadline(t *testing.T) {
	delays := []time.Duration{30 * time.Second, 2 * time.Minute, 5 * time.Minute, 15 * time.Minute, 29*time.Minute + 59*time.Second}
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
			if answer.Profile.IssuedAtUnixMillis != acceptedAt.UnixMilli() || !invite.ConnectivityProfileFreshV61(&answer.Profile, acceptedAt) {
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
			b.interactiveMu.Unlock()
			if gotRemaining != remaining {
				t.Fatalf("parent deadline was renewed on receipt after %s: remaining=%s want=%s", delay, gotRemaining, remaining)
			}
			if remoteProfileInstalled {
				t.Fatal("expired initial Invite profile was installed before the signed freshness exchange")
			}

			updateURI, _, err := a.ProcessInteractiveInviteV7(ctx, acceptURI, idB)
			if err != nil {
				t.Fatalf("initiator could not refresh after delayed Accept at %s: %v", delay, err)
			}
			readyURI, _, err := b.ProcessInteractiveInviteV7(ctx, updateURI, "")
			if err != nil {
				t.Fatalf("responder could not prepare readiness after %s: %v", delay, err)
			}
			if !a.interactiveV7LocalSnapshotCurrent(created.ID) {
				a.interactiveMu.Lock()
				entry := a.interactiveSessions[created.ID]
				state := entry.v4.candidateOverrides[idA.String()]
				deadlines := make(map[string]time.Duration, len(state.Candidates))
				for _, candidate := range state.Candidates {
					deadlines[candidate.ObservationID] = entry.candidateExpiryElapsed[interactiveV4CandidateDeadlineKey(idA.String(), candidate.ObservationID)]
				}
				generation, localICE := entry.v5.networkGeneration, entry.v5.localICE.Available
				elapsed := a.monotonicElapsed()
				a.interactiveMu.Unlock()
				t.Fatalf("initiator's refreshed local snapshot is stale at %s: state-generation=%d entry-generation=%d current-generation=%d elapsed=%s candidates=%d deadlines=%v local-ice=%t", delay,
					state.NetworkGeneration, generation, a.currentNetworkGeneration(a.wallNow()), elapsed, len(state.Candidates), deadlines, localICE)
			}
			ackURI, _, err := a.ProcessInteractiveInviteV7(ctx, readyURI, "")
			if err != nil {
				t.Fatalf("initiator could not acknowledge readiness after %s: %v", delay, err)
			}
			if _, _, err := b.ProcessInteractiveInviteV7(ctx, ackURI, ""); err != nil {
				t.Fatalf("responder could not start after readiness acknowledgement at %s: %v", delay, err)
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
