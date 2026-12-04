package invite

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestInviteVersionsKeepAbsoluteExpiryChecksAcrossClockOffsets(t *testing.T) {
	base := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	keyA, idA := interactiveTestKey(t)
	keyB, idB := interactiveTestKey(t)
	advancedCandidate := candidateForTest(t, idA, "/ip4/8.8.8.8/tcp/4101/p2p/", "tcp", "ipv4", "listener", "observed-unverified", base)
	advanced, err := NewAdvancedInvite(keyA, "test", []string{"/pornaul/control/1.0.0"}, []string{"tcp"}, nil, nil, 1, []InviteCandidate{advancedCandidate}, base)
	if err != nil {
		t.Fatal(err)
	}
	legacyState := interactiveTestState(t, idA, base, "/ip4/8.8.8.8/tcp/4101/p2p/"+idA.String(), "tcp")
	legacy, err := NewInteractiveInviteFromState(keyA, strings.Repeat("1", 32), legacyState, base, base.Add(InteractiveSessionLifetime))
	if err != nil {
		t.Fatal(err)
	}
	v2StateA := interactiveTestState(t, idA, base, "/ip4/8.8.8.8/udp/4101/quic-v1/p2p/"+idA.String(), "quic-v1")
	v2, err := SignInteractiveInviteV2(keyA, strings.Repeat("2", 32), v2StateA, base, base.Add(InteractiveSessionV2MaxLifetime), true)
	if err != nil {
		t.Fatal(err)
	}
	acceptAt := base.Add(time.Minute)
	v2StateB := interactiveTestState(t, idB, acceptAt, "/ip4/1.1.1.1/udp/4102/quic-v1/p2p/"+idB.String(), "quic-v1")
	accept, err := NewInteractiveAcceptV2(keyB, v2, v2StateB, acceptAt)
	if err != nil {
		t.Fatal(err)
	}
	updateAt := base.Add(2 * time.Minute)
	updateState := interactiveTestState(t, idA, updateAt, "/ip4/8.8.4.4/udp/4103/quic-v1/p2p/"+idA.String(), "quic-v1")
	update, err := NewInteractiveCandidateUpdateV2(keyA, v2, accept, 1, updateState, updateAt)
	if err != nil {
		t.Fatal(err)
	}

	offsets := []time.Duration{-365 * 24 * time.Hour, -30 * 24 * time.Hour, -24 * time.Hour, -6 * time.Hour, -time.Hour, -5 * time.Minute,
		5 * time.Minute, time.Hour, 6 * time.Hour, 24 * time.Hour, 30 * 24 * time.Hour, 365 * 24 * time.Hour}
	for _, test := range []struct {
		name    string
		check   func(time.Time) error
		validAt time.Duration
	}{
		{name: "Advanced Invite v2", check: func(now time.Time) error { return VerifyAdvancedInvite(advanced, now) }, validAt: 5 * time.Minute},
		{name: "Interactive Invite v1", check: func(now time.Time) error { return VerifyInteractiveInvite(legacy, now) }, validAt: 5 * time.Minute},
		{name: "Interactive Invite v2", check: func(now time.Time) error { return VerifyInteractiveInviteV2(v2, now) }, validAt: time.Hour},
		{name: "Interactive Candidate Update v2", check: func(now time.Time) error { return VerifyInteractiveCandidateUpdateV2(update, v2, accept, idB, now) }, validAt: 5 * time.Minute},
	} {
		t.Run(test.name, func(t *testing.T) {
			for _, offset := range offsets {
				err := test.check(base.Add(offset))
				if offset <= -5*time.Minute {
					if !errors.Is(err, ErrIssuedInFuture) && !errors.Is(err, ErrClockUncertain) {
						t.Errorf("offset %s: want future/clock-uncertain rejection, got %v", offset, err)
					}
					continue
				}
				if offset <= test.validAt {
					if err != nil {
						t.Errorf("offset %s: expected valid signed time window, got %v", offset, err)
					}
					continue
				}
				if err == nil {
					t.Errorf("offset %s: expired message was accepted", offset)
				}
			}
		})
	}
}

func TestTimeFailureCategoriesRemainSpecific(t *testing.T) {
	key, id := interactiveTestKey(t)
	now := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	state := interactiveTestState(t, id, now, "/ip4/8.8.8.8/tcp/4101/p2p/"+id.String(), "tcp")
	value, err := NewInteractiveInviteFromState(key, strings.Repeat("3", 32), state, now, now.Add(InteractiveSessionLifetime))
	if err != nil {
		t.Fatal(err)
	}
	if err := VerifyInteractiveInvite(value, now.Add(InteractiveSessionLifetime)); !errors.Is(err, ErrSessionExpired) {
		t.Fatalf("expiry category = %v; want ErrSessionExpired", err)
	}
	if err := VerifyInteractiveInvite(value, now.Add(-5*time.Minute)); !errors.Is(err, ErrIssuedInFuture) && !errors.Is(err, ErrClockUncertain) {
		t.Fatalf("future category = %v; want future/clock uncertainty", err)
	}
	if err := VerifyInteractiveInvite(value, now.Add(time.Minute)); err != nil {
		t.Fatal(fmt.Errorf("valid bounded skew case: %w", err))
	}
	if err := VerifyInteractiveInvite(value, time.UnixMilli(value.ExpiresAt)); !errors.Is(err, ErrSessionExpired) {
		t.Fatalf("interactive session expiry category = %v", err)
	}

	staleState := interactiveTestState(t, id, now, "/ip4/8.8.4.4/udp/4102/quic-v1/p2p/"+id.String(), "quic-v1")
	staleState.Candidates[0].ExpiresAt = now.Add(time.Minute).UnixMilli()
	stale, err := NewInteractiveInviteFromState(key, strings.Repeat("4", 32), staleState, now, now.Add(InteractiveSessionLifetime))
	if err != nil {
		t.Fatal(err)
	}
	if err := VerifyInteractiveInvite(stale, now.Add(time.Minute)); !errors.Is(err, ErrCandidateStale) {
		t.Fatalf("candidate freshness category = %v", err)
	}

	advancedCandidate := candidateForTest(t, id, "/ip4/8.8.8.8/tcp/4101/p2p/", "tcp", "ipv4", "listener", "observed-unverified", now)
	advanced, err := NewAdvancedInvite(key, "test", []string{"/pornaul/control/1.0.0"}, []string{"tcp"}, nil, nil, 1, []InviteCandidate{advancedCandidate}, now)
	if err != nil {
		t.Fatal(err)
	}
	if err := VerifyAdvancedInvite(advanced, time.UnixMilli(advanced.ExpiresAt)); !errors.Is(err, ErrInviteExpired) {
		t.Fatalf("Advanced Invite expiry category = %v", err)
	}

	v2, err := SignInteractiveInviteV2(key, strings.Repeat("5", 32), state, now,
		now.Add(InteractiveSessionV2MaxLifetime), true)
	if err != nil {
		t.Fatal(err)
	}
	if err := VerifyInteractiveInviteV2(v2, time.UnixMilli(v2.ExpiresAt)); !errors.Is(err, ErrSessionExpired) {
		t.Fatalf("Interactive v2 expiry category = %v", err)
	}
	keyB, idB := interactiveTestKey(t)
	accept, err := NewInteractiveAcceptV2(keyB, v2,
		interactiveTestState(t, idB, now, "/ip4/1.1.1.1/udp/4103/quic-v1/p2p/"+idB.String(), "quic-v1"), now)
	if err != nil {
		t.Fatal(err)
	}
	updateState := interactiveTestState(t, id, now.Add(time.Minute), "/ip4/8.8.4.4/udp/4104/quic-v1/p2p/"+id.String(), "quic-v1")
	update, err := NewInteractiveCandidateUpdateV2(key, v2, accept, 1, updateState, now.Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if err := VerifyInteractiveCandidateUpdateV2(update, v2, accept, idB, time.UnixMilli(update.ExpiresAt)); !errors.Is(err, ErrSessionExpired) {
		t.Fatalf("Candidate Update expiry category = %v", err)
	}
}
