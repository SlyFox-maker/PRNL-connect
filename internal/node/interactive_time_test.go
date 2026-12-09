package node

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/pornaul/pornaul/internal/invite"
	"github.com/pornaul/pornaul/internal/networkclock"
)

func TestInteractiveSessionLocalExpiryIgnoresWallClockJumps(t *testing.T) {
	base := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	for _, jump := range []time.Duration{-365 * 24 * time.Hour, -30 * 24 * time.Hour, -24 * time.Hour, -6 * time.Hour, -time.Hour, -5 * time.Minute,
		5 * time.Minute, time.Hour, 6 * time.Hour, 24 * time.Hour, 30 * 24 * time.Hour, 365 * 24 * time.Hour} {
		t.Run(jump.String(), func(t *testing.T) {
			source := networkclock.NewManualSource(base)
			n := &Node{clock: networkclock.NewMonitor(source)}
			entry := &interactiveSessionEntry{view: invite.InteractiveSession{ProtocolVersion: invite.InteractiveSessionV2Schema, ExpiresAt: base.Add(time.Hour)}}
			n.initializeInteractiveDeadlinesLocked(entry, base)
			source.JumpWall(jump)
			if n.sessionExpiredLocked(entry, source.WallNow()) {
				t.Fatalf("wall jump %s changed a live monotonic session into an expired session", jump)
			}
			source.Advance(time.Hour - time.Second)
			if n.sessionExpiredLocked(entry, source.WallNow()) {
				t.Fatalf("session expired early after wall jump %s", jump)
			}
			source.Advance(time.Second)
			if !n.sessionExpiredLocked(entry, source.WallNow()) {
				t.Fatalf("session did not expire at its local monotonic deadline after wall jump %s", jump)
			}
		})
	}
}

func TestInteractiveLocalDeadlineCannotExceedVersionLifetime(t *testing.T) {
	base := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	for _, test := range []struct {
		name     string
		version  int
		v2       bool
		lifetime time.Duration
	}{
		{name: "v1", lifetime: invite.InteractiveSessionLifetime},
		{name: "v2", version: invite.InteractiveSessionV2Schema, v2: true, lifetime: invite.InteractiveSessionV2MaxLifetime},
	} {
		t.Run(test.name, func(t *testing.T) {
			source := networkclock.NewManualSource(base)
			n := &Node{clock: networkclock.NewMonitor(source)}
			entry := &interactiveSessionEntry{view: invite.InteractiveSession{ProtocolVersion: test.version, ExpiresAt: base.Add(2 * invite.InteractiveSessionV2MaxLifetime)}}
			if test.v2 {
				entry.inviteV2 = &invite.InteractiveInviteV2{}
			}
			n.initializeInteractiveDeadlinesLocked(entry, base)
			if got := entry.localExpiryElapsed; got != test.lifetime {
				t.Fatalf("local deadline = %s, want protocol lifetime cap %s", got, test.lifetime)
			}
		})
	}
}

func TestInteractiveV3CheckWindowIsCappedBySessionExpiry(t *testing.T) {
	for _, test := range []struct {
		name      string
		remaining time.Duration
		want      time.Duration
	}{
		{name: "ordinary window", remaining: 2 * time.Minute, want: invite.InteractiveSessionV3CheckWindow},
		{name: "near session expiry", remaining: 9 * time.Second, want: 9 * time.Second},
		{name: "expired session", remaining: 0, want: 0},
		{name: "already passed deadline", remaining: -time.Second, want: 0},
	} {
		t.Run(test.name, func(t *testing.T) {
			const nowElapsed = 10 * time.Second
			got := interactiveV3CheckWindow(nowElapsed, nowElapsed+test.remaining)
			if got != test.want {
				t.Fatalf("check window = %s, want %s", got, test.want)
			}
		})
	}
}

func TestBoundedInteractiveRetryDelaySharesRemainingDirectBudget(t *testing.T) {
	for _, test := range []struct {
		name              string
		requested         time.Duration
		remainingDirect   time.Duration
		attemptsRemaining int
		dialTimeout       time.Duration
		want              time.Duration
	}{
		{name: "ordinary no RTT fallback", requested: 2150 * time.Millisecond, remainingDirect: 53 * time.Second, attemptsRemaining: 4, dialTimeout: 7 * time.Second, want: 2150 * time.Millisecond},
		{name: "reduced slack is shared fairly", requested: 2150 * time.Millisecond, remainingDirect: 31 * time.Second, attemptsRemaining: 4, dialTimeout: 7 * time.Second, want: 750 * time.Millisecond},
		{name: "no slack means immediate next decision", requested: 2 * time.Second, remainingDirect: 28 * time.Second, attemptsRemaining: 4, dialTimeout: 7 * time.Second, want: 0},
		{name: "no remaining attempt", requested: 2 * time.Second, remainingDirect: 20 * time.Second, attemptsRemaining: 0, dialTimeout: 7 * time.Second, want: 0},
	} {
		t.Run(test.name, func(t *testing.T) {
			got := boundedInteractiveRetryDelay(test.requested, test.remainingDirect, test.attemptsRemaining, test.dialTimeout)
			if got != test.want {
				t.Fatalf("retry delay = %s, want %s", got, test.want)
			}
			if got > test.requested {
				t.Fatalf("retry delay %s exceeds requested backoff %s", got, test.requested)
			}
		})
	}
}

func TestInviteTimeErrorReportsClockJumpWithoutRelaxingValidation(t *testing.T) {
	source := networkclock.NewManualSource(time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC))
	n := &Node{clock: networkclock.NewMonitor(source), events: make(chan Event, 2)}
	source.JumpWall(6 * time.Hour)
	err := n.invitationTimeError(invite.ErrInviteExpired)
	if !errors.Is(err, invite.ErrClockUncertain) || !errors.Is(err, invite.ErrInviteExpired) || !strings.Contains(err.Error(), "detected clock jump") {
		t.Fatalf("temporal validation diagnostic = %v", err)
	}
	if snapshot := n.clock.Snapshot(); snapshot.Status != "uncertain" || snapshot.DetectedJumps != 1 {
		t.Fatalf("clock jump was not recorded: %+v", snapshot)
	}
}

func TestInteractiveCandidateMonotonicTTLCannotBeRenewedByResigningOldObservation(t *testing.T) {
	base := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	source := networkclock.NewManualSource(base)
	n := &Node{clock: networkclock.NewMonitor(source)}
	candidate := invite.InviteCandidate{Multiaddr: "/ip4/8.8.8.8/udp/4101/quic-v1/p2p/12D3KooWExample", ObservedAt: base.UnixMilli(), ExpiresAt: base.Add(2 * time.Minute).UnixMilli()}
	state := invite.InteractiveCandidateState{PeerID: "peer-a", Candidates: []invite.InviteCandidate{candidate}}
	entry := &interactiveSessionEntry{view: invite.InteractiveSession{ExpiresAt: base.Add(90 * time.Minute)}}
	entry.inviteV2 = &invite.InteractiveInviteV2{State: state}
	n.initializeInteractiveDeadlinesLocked(entry, base)
	key := interactiveCandidateDeadlineKey(state.PeerID, candidate)
	firstDeadline, ok := entry.candidateExpiryElapsed[key]
	if !ok {
		t.Fatal("initial fresh observation was not anchored")
	}
	source.Advance(30 * time.Second)
	resigned := state
	resigned.Candidates = append([]invite.InviteCandidate(nil), state.Candidates...)
	resigned.Candidates[0].ExpiresAt = base.Add(20 * time.Minute).UnixMilli()
	n.anchorInteractiveCandidatesLocked(entry, resigned, source.WallNow())
	if got := entry.candidateExpiryElapsed[key]; got != firstDeadline {
		t.Fatalf("re-signing the same observation extended local candidate deadline: got %s, want %s", got, firstDeadline)
	}
	source.JumpWall(-365 * 24 * time.Hour)
	source.Advance(90 * time.Second)
	if filtered := filteredSessionCandidates(entry, state, n.monotonicElapsed()); len(filtered.Candidates) != 0 {
		t.Fatal("candidate stayed usable after its originally anchored monotonic TTL")
	}
}
