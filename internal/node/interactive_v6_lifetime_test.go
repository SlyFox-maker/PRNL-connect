package node

import (
	"context"
	"errors"
	"testing"
	"time"

	libcrypto "github.com/libp2p/go-libp2p/core/crypto"
	"github.com/pornaul/pornaul/internal/invite"
	"github.com/pornaul/pornaul/internal/networkclock"
)

func TestInteractiveV61ParentLifetimeAndActiveConnectWindow(t *testing.T) {
	base := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	source := networkclock.NewManualSource(base)
	entry := &interactiveSessionEntry{
		view: invite.InteractiveSession{ID: "session-v61", Direction: "initiator", ProtocolVersion: invite.InteractiveSessionV6Schema},
		v4:   &interactiveV4Session{invite: &invite.InteractiveInviteV4{}},
		v5:   &interactiveV5Session{inviteV6Protocol: invite.InteractiveSessionV61ProtocolID},
	}
	n := &Node{clock: networkclock.NewMonitor(source), interactiveSessions: map[string]*interactiveSessionEntry{entry.view.ID: entry}, interactiveStarted: make(map[string]time.Duration)}
	profile := &invite.ConnectivityProfileV61{IssuedAtUnixMillis: base.UnixMilli(), TTLMillis: uint32(invite.InteractiveV6MaxTTL / time.Millisecond)}
	if err := n.setInteractiveV61ParentLifetime(entry.view.ID, profile, base, 0, false); err != nil {
		t.Fatal(err)
	}
	if !entry.view.ExpiresAt.Equal(base.Add(invite.InteractiveV61SessionLifetime)) {
		t.Fatalf("parent Invite expires at %s, want %s", entry.view.ExpiresAt, base.Add(invite.InteractiveV61SessionLifetime))
	}

	source.Advance(29*time.Minute + 59*time.Second)
	if n.sessionExpiredLocked(entry, source.WallNow()) {
		t.Fatal("v6.1 parent Invite expired before the signed 30-minute boundary")
	}
	started := n.monotonicElapsed()
	if err := n.beginInteractiveV61Attempt(entry.view.ID, started); err != nil {
		t.Fatalf("connection attempt was rejected just before parent expiry: %v", err)
	}
	if got := entry.v4.checkDeadlineElapsed - started; got != invite.InteractiveV61ConnectWindow {
		t.Fatalf("active v6.1 connection window = %s, want %s", got, invite.InteractiveV61ConnectWindow)
	}
	source.Advance(time.Second)
	if n.sessionExpiredLocked(entry, source.WallNow()) {
		t.Fatal("active connection attempt was cancelled at parent Invite expiry")
	}
	source.Advance(invite.InteractiveV61ConnectWindow - time.Second - time.Millisecond)
	if n.sessionExpiredLocked(entry, source.WallNow()) {
		t.Fatal("active connection attempt expired before its bounded 120-second window")
	}
	source.Advance(time.Millisecond)
	if !n.sessionExpiredLocked(entry, source.WallNow()) {
		t.Fatal("active connection attempt remained valid beyond its deadline")
	}
}

func TestInteractiveV61AcceptAtRequestedDelaysUsesParentExpiryAndFreshness(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 75*time.Second)
	defer cancel()
	keyA, idA := newInteractiveNodeKey(t)
	keyB, _ := newInteractiveNodeKey(t)
	source := networkclock.NewManualSource(time.Now().UTC().Round(time.Millisecond))
	start := func(key libcrypto.PrivKey) *Node {
		t.Helper()
		n, err := StartWithOptions(ctx, key, Options{ListenAddresses: []string{"/ip4/127.0.0.1/udp/0/quic-v1"},
			RelayDiagnostic: true, STUNMode: "disabled", RelayMode: "disabled", DisableHolePunching: true, Version: "0.5.17.5.2", ClockSource: source})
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

	delays := []time.Duration{30 * time.Second, 2 * time.Minute, 5 * time.Minute, 15 * time.Minute, 29*time.Minute + 59*time.Second}
	for _, delay := range delays {
		t.Run(delay.String(), func(t *testing.T) {
			b.interactiveMu.Lock()
			var priorCancels []context.CancelFunc
			for _, prior := range b.interactiveSessions {
				if prior.view.PeerID == idA.String() || prior.v4 != nil && prior.v4.invite != nil && prior.v4.invite.Initiator == idA.String() {
					if prior.cancel != nil {
						priorCancels = append(priorCancels, prior.cancel)
					}
					prior.view.State = "cancelled"
				}
			}
			b.interactiveMu.Unlock()
			for _, stop := range priorCancels {
				stop()
			}
			raw, created, err := a.CreateInteractiveInviteV6(ctx)
			if err != nil {
				t.Fatal(err)
			}
			a.expireInteractiveV5ICE(created.ID, "test delayed-Accept fixture")
			a.interactiveMu.Lock()
			if entry := a.interactiveSessions[created.ID]; entry != nil {
				entry.view.State = "cancelled"
			}
			a.interactiveMu.Unlock()
			outer, err := invite.ParseInteractiveInviteV6URI(raw)
			if err != nil || outer.Protocol != invite.InteractiveSessionV61ProtocolID || outer.Profile == nil {
				t.Fatalf("ordinary production Invite was not v6.1: %v", err)
			}
			profile := *outer.Profile
			source.Advance(delay)
			acceptURI, session, err := b.AcceptInteractiveInviteV6(ctx, raw, idA)
			if err != nil {
				t.Fatalf("valid parent Invite was rejected after %s: %v", delay, err)
			}
			acceptedEnvelope, err := invite.ParseInteractiveAcceptV6URI(acceptURI)
			if err != nil || acceptedEnvelope.Protocol != invite.InteractiveSessionV61ProtocolID || acceptedEnvelope.Profile == nil {
				t.Fatalf("delayed acceptance did not return a signed v6.1 profile: %v", err)
			}
			acceptedAt := source.WallNow()
			if acceptedEnvelope.Profile.IssuedAtUnixMillis != acceptedAt.UnixMilli() ||
				!invite.ConnectivityProfileFreshV61(acceptedEnvelope.Profile, acceptedAt) {
				t.Fatalf("responder profile was not freshly issued at acceptance after %s", delay)
			}
			for _, candidate := range acceptedEnvelope.Profile.WebRTCDirectCandidates {
				if candidate.IssuedAtUnixMillis != acceptedEnvelope.Profile.IssuedAtUnixMillis ||
					candidate.TTLMillis == 0 || candidate.TTLMillis > uint32(invite.InteractiveV6MaxTTL/time.Millisecond) {
					t.Fatalf("responder WebRTC endpoint did not retain bounded fresh provenance after %s", delay)
				}
			}
			for _, prediction := range acceptedEnvelope.Predictions {
				if !invite.PredictionFreshV6(&prediction, acceptedAt) {
					t.Fatalf("responder prediction was stale at acceptance after %s", delay)
				}
			}
			acceptedCore, err := invite.ParseInteractiveAcceptV5URI(acceptedEnvelope.CoreAcceptURI)
			if err != nil {
				t.Fatalf("parse delayed Accept's v5 transcript: %v", err)
			}
			if acceptedCore.ICE.Available && (acceptedCore.ICE.TTLMillis == 0 || acceptedCore.ICE.TTLMillis > uint32(invite.InteractiveSessionV5ICEMaxTTL/time.Millisecond)) {
				t.Fatalf("responder ICE credentials exceeded their bounded lifetime after %s", delay)
			}
			if acceptURI == "" || !session.ExpiresAt.Equal(time.UnixMilli(profile.IssuedAtUnixMillis).Add(invite.InteractiveV61SessionLifetime)) {
				t.Fatalf("Accept did not retain the signed 30-minute parent expiry: session=%+v", session)
			}
			b.interactiveMu.Lock()
			entry := b.interactiveSessions[session.ID]
			var stop context.CancelFunc
			if entry != nil {
				stop = entry.cancel
			}
			b.interactiveMu.Unlock()
			if entry == nil {
				t.Fatal("Accept did not create the bounded v6.1 session state")
			}
			if stop != nil {
				stop()
			}
			if err := waitFor(3*time.Second, func() bool { return !b.interactiveSession(session.ID).ChecksRunning }); err != nil {
				t.Fatalf("task-owned delayed-Accept check worker did not stop: %v", err)
			}
			b.interactiveMu.Lock()
			if entry.v5 == nil || entry.v4 == nil {
				b.interactiveMu.Unlock()
				t.Fatal("Accept did not create the v5/v4 session state")
			}
			remoteICEAvailable := entry.v5.remoteICE.Available
			remoteProfileStored := entry.v5.remoteProfile != nil
			checkDeadline := entry.v4.checkDeadlineElapsed
			b.interactiveMu.Unlock()
			remote := b.interactiveV4RemoteState(session.ID, true)
			if delay < 2*time.Minute && len(remote.Candidates) == 0 {
				t.Fatalf("candidate with remaining freshness was discarded after %s", delay)
			}
			if delay >= 2*time.Minute && len(remote.Candidates) != 0 {
				t.Fatalf("stale v4 candidates were rebased at Accept after %s: %d remain", delay, len(remote.Candidates))
			}
			if remoteProfileStored {
				t.Fatalf("15-second capability profile was refreshed after %s", delay)
			}
			if delay >= invite.InteractiveSessionV5ICEMaxTTL && remoteICEAvailable {
				t.Fatalf("expired ICE credentials were rebased at Accept after %s", delay)
			}
			remainingCheck := checkDeadline - b.monotonicElapsed()
			if remainingCheck <= 0 || remainingCheck > invite.InteractiveV61ConnectWindow {
				t.Fatalf("active connection deadline is outside its 120-second bound: %s", remainingCheck)
			}

			b.interactiveMu.Lock()
			entry.view.State = "cancelled"
			b.interactiveMu.Unlock()
		})
	}

	raw, created, err := a.CreateInteractiveInviteV6(ctx)
	if err != nil {
		t.Fatal(err)
	}
	a.expireInteractiveV5ICE(created.ID, "test expired Invite boundary fixture")
	a.interactiveMu.Lock()
	if entry := a.interactiveSessions[created.ID]; entry != nil {
		entry.view.State = "cancelled"
	}
	a.interactiveMu.Unlock()
	outer, err := invite.ParseInteractiveInviteV6URI(raw)
	if err != nil || outer.Profile == nil {
		t.Fatalf("create expiry-boundary Invite: %v", err)
	}
	source.Advance(invite.InteractiveV61SessionLifetime)
	if _, _, err := b.AcceptInteractiveInviteV6(ctx, raw, idA); !errors.Is(err, invite.ErrSessionExpired) {
		t.Fatalf("Invite at the exact 30-minute boundary was not rejected: %v", err)
	}
}

func TestInteractiveV61RemoteCandidateAndICEFreshnessIsNotRebased(t *testing.T) {
	base := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	for _, delay := range []time.Duration{30 * time.Second, 2 * time.Minute, 5 * time.Minute, 15 * time.Minute, 29*time.Minute + 59*time.Second} {
		t.Run(delay.String(), func(t *testing.T) {
			source := networkclock.NewManualSource(base)
			source.Advance(delay)
			candidate := invite.InteractiveCandidateV3{ObservationID: "0102030405060708090a0b0c0d0e0f10", Multiaddr: "/ip4/8.8.8.8/udp/4101/quic-v1/p2p/12D3KooWExample", Transport: "quic-v1"}
			state := invite.InteractiveCandidateStateV3{PeerID: "peer-a", Candidates: []invite.InteractiveCandidateV3{candidate}}
			entry := &interactiveSessionEntry{view: invite.InteractiveSession{ID: "candidate-v61", Direction: "responder"},
				v4: &interactiveV4Session{invite: &invite.InteractiveInviteV4{State: state}},
				v5: &interactiveV5Session{inviteV6Protocol: invite.InteractiveSessionV61ProtocolID,
					remoteICE:             invite.InteractiveICEParametersV5{Available: true, TTLMillis: uint32(invite.InteractiveSessionV5ICEMaxTTL / time.Millisecond)},
					remoteDeadlineElapsed: source.MonotonicElapsed() + invite.InteractiveSessionV5ICEMaxTTL},
				candidateExpiryElapsed: map[string]time.Duration{interactiveV4CandidateDeadlineKey(state.PeerID, candidate.ObservationID): source.MonotonicElapsed() + interactiveCandidateTTL}}
			n := &Node{clock: networkclock.NewMonitor(source), interactiveSessions: map[string]*interactiveSessionEntry{entry.view.ID: entry}}
			profile := &invite.ConnectivityProfileV61{IssuedAtUnixMillis: base.UnixMilli(), TTLMillis: uint32(invite.InteractiveV6MaxTTL / time.Millisecond)}
			n.capInteractiveV61RemoteCandidates(entry.view.ID, profile.IssuedAtUnixMillis)
			n.anchorInteractiveV61RemoteICE(entry.view.ID, profile)

			candidateRemaining := entry.candidateExpiryElapsed[interactiveV4CandidateDeadlineKey(state.PeerID, candidate.ObservationID)] - source.MonotonicElapsed()
			wantCandidateRemaining := interactiveCandidateTTL - delay
			if wantCandidateRemaining <= 0 {
				if candidateRemaining > 0 {
					t.Fatalf("candidate was renewed at delay %s; remaining=%s", delay, candidateRemaining)
				}
			} else if candidateRemaining != wantCandidateRemaining {
				t.Fatalf("candidate remaining freshness = %s after %s, want %s", candidateRemaining, delay, wantCandidateRemaining)
			}

			iceRemaining := entry.v5.remoteDeadlineElapsed - source.MonotonicElapsed()
			wantICERemaining := invite.InteractiveSessionV5ICEMaxTTL - delay
			if wantICERemaining <= 0 {
				if entry.v5.remoteICE.Available || iceRemaining > 0 {
					t.Fatalf("expired ICE credentials were renewed at delay %s: available=%t remaining=%s", delay, entry.v5.remoteICE.Available, iceRemaining)
				}
			} else if !entry.v5.remoteICE.Available || iceRemaining != wantICERemaining {
				t.Fatalf("ICE freshness after %s = available:%t remaining:%s, want remaining:%s", delay, entry.v5.remoteICE.Available, iceRemaining, wantICERemaining)
			}
		})
	}
}
