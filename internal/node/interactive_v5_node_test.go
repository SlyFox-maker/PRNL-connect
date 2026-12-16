package node

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/pornaul/pornaul/internal/invite"
)

func TestInteractiveV5ICEGatherFailureDiagnosticCodesAreBounded(t *testing.T) {
	for _, test := range []struct {
		name string
		err  error
		want string
	}{
		{name: "endpoint binding", err: errors.New("ICE produced no candidate allowed by the signed v4 endpoint set"), want: "no-ice-candidate-matches-signed-endpoint"},
		{name: "shared socket", err: errors.New("shared QUIC UDP socket is unavailable"), want: "shared-udp-socket-unavailable"},
		{name: "gather timeout", err: context.DeadlineExceeded, want: "ice-gather-deadline"},
		{name: "unknown error", err: errors.New("private endpoint 10.0.0.2:1234 refused"), want: "ice-gather-failed"},
	} {
		t.Run(test.name, func(t *testing.T) {
			if got := interactiveV5ICEGatherFailureCode(test.err); got != test.want {
				t.Fatalf("gather failure code = %q, want %q", got, test.want)
			}
		})
	}
}

func TestInteractiveV7ICEWindowPreservesFreshCoordinatorFallback(t *testing.T) {
	for _, test := range []struct {
		name                 string
		iceRemaining         time.Duration
		coordinatorRemaining time.Duration
		want                 time.Duration
	}{
		{name: "no coordinator route", iceRemaining: time.Minute, want: interactiveV5ICECheckTimeout},
		{name: "fresh coordinator leaves full ICE window", iceRemaining: time.Minute, coordinatorRemaining: operationTimeout + interactiveV5ICECheckTimeout, want: interactiveV5ICECheckTimeout},
		{name: "short-lived coordinator reserves its attempt window", iceRemaining: time.Minute, coordinatorRemaining: 15 * time.Second, want: 3 * time.Second},
		{name: "coordinator window is not consumed by ICE", iceRemaining: time.Minute, coordinatorRemaining: operationTimeout, want: 0},
		{name: "shorter ICE credentials remain the bound", iceRemaining: 2 * time.Second, coordinatorRemaining: time.Minute, want: 2 * time.Second},
	} {
		t.Run(test.name, func(t *testing.T) {
			if got := interactiveV7ICECheckWindow(test.iceRemaining, test.coordinatorRemaining); got != test.want {
				t.Fatalf("ICE check window = %s, want %s", got, test.want)
			}
		})
	}
}

func TestInteractiveV5ICEQUICPathAndProof(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	keyA, idA := newInteractiveNodeKey(t)
	keyB, idB := newInteractiveNodeKey(t)
	a := startV3DiagnosticNode(t, ctx, keyA)
	b := startV3DiagnosticNode(t, ctx, keyB)

	inviteURI, inviter, err := a.CreateInteractiveInviteV5(ctx)
	if err != nil {
		t.Fatal(err)
	}
	value, err := invite.ParseInteractiveInviteV5URI(inviteURI)
	if err != nil || value.Initiator != idA.String() {
		t.Fatalf("v5 Invite identity/signature invalid: %v", err)
	}
	acceptURI, responder, err := b.AcceptInteractiveInviteV5(ctx, inviteURI, idA)
	if err != nil {
		t.Fatal(err)
	}
	answer, err := invite.ParseInteractiveAcceptV5URI(acceptURI)
	if err != nil || answer.Responder != idB.String() {
		t.Fatalf("v5 Accept identity/signature invalid: %v", err)
	}
	if _, err := a.ConnectInteractiveInviteV5(ctx, acceptURI, idB); err != nil {
		t.Fatal(err)
	}
	if err := waitFor(15*time.Second, func() bool {
		return a.interactiveSession(inviter.ID).State == "session authenticated" && a.Connected(idB)
	}); err != nil {
		t.Fatalf("v5 did not preserve ordinary authenticated v4 path when ICE was unavailable: view=%+v: %v", a.interactiveSession(inviter.ID), err)
	}
	if err := waitFor(5*time.Second, func() bool {
		return b.interactiveSession(responder.ID).State == "proof response sent · peer receipt unknown"
	}); err != nil {
		t.Fatalf("responder did not complete the existing v4 proof response: view=%+v: %v", b.interactiveSession(responder.ID), err)
	}
	if view := a.interactiveSession(inviter.ID); view.ProtocolVersion != invite.InteractiveSessionV5Schema || !view.ICENominated || !view.ICEQUICPathMatched {
		t.Fatalf("ICE was not followed by QUIC on the nominated endpoint/shared socket: %+v", view)
	}
	if view := a.interactiveSession(inviter.ID); !view.ICENominated {
		t.Fatalf("ICE nomination missing: %+v", view)
	} else if !view.ICEPairStatsAvailable && (view.ICEPairState != "" || view.ICEPairCountersAvailable || view.ICEPairRequestsSent != 0 || view.ICEPairResponsesReceived != 0) {
		t.Fatalf("unavailable Pion pair stats were represented as measured counters: %+v", view)
	}
	if view := a.interactiveSession(inviter.ID); view.ICESelectedCandidateOrigin != "ordinary" || view.ICESelectedPredictionModel != "" {
		t.Fatalf("ordinary nominated candidate attribution incorrect: %+v", view)
	}
	if view := a.interactiveSession(inviter.ID); !strings.HasPrefix(view.ConnectivityStrategyTrace, "interactive-ice|connected|") {
		t.Fatalf("actual executed Genesis strategy was not recorded: %q", view.ConnectivityStrategyTrace)
	}
	if _, err := a.Ping(ctx, idB); err != nil {
		t.Fatalf("Control/Ping over the preserved fallback connection failed: %v", err)
	}
}

func TestInteractiveV5UnavailableICEPreservesAuthenticatedV4Fallback(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	keyA, idA := newInteractiveNodeKey(t)
	keyB, idB := newInteractiveNodeKey(t)
	a := startV3DiagnosticNodeOn(t, ctx, keyA, "/ip4/127.0.0.1/tcp/0")
	b := startV3DiagnosticNodeOn(t, ctx, keyB, "/ip4/127.0.0.1/tcp/0")
	inviteURI, inviter, err := a.CreateInteractiveInviteV5(ctx)
	if err != nil {
		t.Fatal(err)
	}
	value, err := invite.ParseInteractiveInviteV5URI(inviteURI)
	if err != nil || value.ICE.Available {
		t.Fatalf("TCP-only nodes unexpectedly advertised shared-socket ICE: %v", err)
	}
	acceptURI, _, err := b.AcceptInteractiveInviteV5(ctx, inviteURI, idA)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.ConnectInteractiveInviteV5(ctx, acceptURI, idB); err != nil {
		t.Fatal(err)
	}
	if err := waitFor(15*time.Second, func() bool {
		return a.interactiveSession(inviter.ID).State == "session authenticated" && a.Connected(idB)
	}); err != nil {
		t.Fatalf("v5 did not preserve ordinary authenticated TCP Genesis when ICE was unavailable: view=%+v: %v", a.interactiveSession(inviter.ID), err)
	}
	if view := a.interactiveSession(inviter.ID); view.ICENominated || view.ICEQUICPathMatched || view.Transport != "libp2p-tcp" {
		t.Fatalf("TCP fallback was misreported as ICE/QUIC success: %+v", view)
	}
}

func TestInteractiveV5ExpiryClearsCredentialsAndClosesICEEngine(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	key, _ := newInteractiveNodeKey(t)
	n := startV3DiagnosticNode(t, ctx, key)
	uri, session, err := n.CreateInteractiveInviteV5(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := invite.ParseInteractiveInviteV5URI(uri); err != nil {
		t.Fatal(err)
	}
	n.interactiveMu.Lock()
	entry := n.interactiveSessions[session.ID]
	if entry == nil || entry.v5 == nil {
		n.interactiveMu.Unlock()
		t.Fatal("v5 session state was not retained")
	}
	entry.v5.localICE = invite.InteractiveICEParametersV5{Available: true, UsernameFragment: "temporaryUfrag", Password: "temporary-password-value"}
	entry.v5.remoteICE = invite.InteractiveICEParametersV5{Available: true, UsernameFragment: "remoteUfrag", Password: "remote-password-value"}
	n.interactiveMu.Unlock()
	n.expireInteractiveV5ICE(session.ID, "test cleanup")
	n.interactiveMu.Lock()
	cleared := entry.v5.engine == nil && entry.v5.localICE.Password == "" && entry.v5.localICE.UsernameFragment == "" &&
		entry.v5.remoteICE.Password == "" && entry.v5.remoteICE.UsernameFragment == ""
	n.interactiveMu.Unlock()
	if !cleared {
		t.Fatal("v5 ICE state retained credentials after expiry cleanup")
	}
}

func TestInteractiveV5NetworkGenerationChangeClearsICEState(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	key, _ := newInteractiveNodeKey(t)
	n := startV3DiagnosticNode(t, ctx, key)
	_, session, err := n.CreateInteractiveInviteV5(ctx)
	if err != nil {
		t.Fatal(err)
	}
	n.interactiveMu.Lock()
	entry := n.interactiveSessions[session.ID]
	if entry == nil || entry.v5 == nil || entry.v5.engine == nil || entry.v5.networkGeneration == 0 {
		n.interactiveMu.Unlock()
		t.Fatal("v5 Invite did not retain generation-bound ICE state")
	}
	generation := entry.v5.networkGeneration
	n.interactiveMu.Unlock()

	n.invalidateInteractiveSessions(generation + 1)
	view := n.interactiveSession(session.ID)
	n.interactiveMu.Lock()
	cleared := entry.v5.engine == nil && entry.v5.localICE.Password == "" && entry.v5.localICE.UsernameFragment == ""
	n.interactiveMu.Unlock()
	if !cleared || view.State != "waiting for fresh candidates" || view.ICEStatus != "expired · v4 fallback" {
		t.Fatalf("network generation change retained stale v5 ICE state: cleared=%t view=%+v", cleared, view)
	}
}
