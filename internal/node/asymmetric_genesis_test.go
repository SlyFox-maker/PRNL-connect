package node

import (
	"context"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"github.com/libp2p/go-libp2p/core/peer"
	ma "github.com/multiformats/go-multiaddr"
	"github.com/pornaul/pornaul/internal/invite"
)

// Restrict only outbound address dialing. Inbound authenticated connections
// remain usable in both directions, unlike a symmetric peer denial.
type asymmetricGenesisGater struct {
	recoveryAddressPolicy
	blocked  peer.ID
	attempts atomic.Int32
}

func (g *asymmetricGenesisGater) InterceptAddrDial(id peer.ID, _ ma.Multiaddr) bool {
	if id == g.blocked {
		g.attempts.Add(1)
		return false
	}
	return true
}

func TestInteractiveV3AsymmetricGenesis(t *testing.T) {
	for _, initiatorB := range []bool{false, true} {
		for _, pinned := range []bool{false, true} {
			for _, delayed := range []bool{false, true} {
				t.Run(fmt.Sprintf("initiatorB=%t/pinned=%t/delayed=%t", initiatorB, pinned, delayed), func(t *testing.T) {
					setTestConfigRootForGenesis(t)
					ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
					defer cancel()
					ka, ida := newInteractiveNodeKey(t)
					kb, idb := newInteractiveNodeKey(t)
					// Exercise both lexical QUIC roles deterministically across the matrix.
					if (ida.String() < idb.String()) == pinned {
						ka, kb = kb, ka
						ida, idb = idb, ida
					}
					gate := &asymmetricGenesisGater{blocked: idb}
					opts := Options{ListenAddresses: []string{"/ip4/127.0.0.1/udp/0/quic-v1"}, PortMappingMode: "disabled", RelayDiagnostic: true, STUNMode: "disabled", RelayMode: "disabled", DisableHolePunching: true}
					opts.testConnectionGater = gate
					a, err := StartWithOptions(ctx, ka, opts)
					if err != nil {
						t.Fatal(err)
					}
					defer a.Close()
					opts.testConnectionGater = nil
					b, err := StartWithOptions(ctx, kb, opts)
					if err != nil {
						t.Fatal(err)
					}
					defer b.Close()
					// Verify that the forbidden direction really is denied before v3.
					if err := a.host.Connect(ctx, peer.AddrInfo{ID: idb, Addrs: b.host.Addrs()}); err == nil {
						t.Fatal("A initiated forbidden connection")
					}
					if gate.attempts.Load() == 0 {
						t.Fatal("gater did not observe outbound denial")
					}
					initiator, responder := a, b
					if initiatorB {
						initiator, responder = b, a
					}
					expected := ""
					if pinned {
						expected = responder.host.ID().String()
					}
					uri, session, err := initiator.CreateInteractiveInviteV3(ctx, expected)
					if err != nil {
						t.Fatal(err)
					}
					if _, err = responder.ImportInteractiveInviteV3(uri); err != nil {
						t.Fatal(err)
					}
					accept, _, err := responder.AcceptInteractiveInviteV3(ctx, session.ID)
					if err != nil {
						t.Fatal(err)
					}
					if delayed { // Wait for responder's reverse transport, or one failed dial.
						if err := waitFor(10*time.Second, func() bool {
							return responder.Connected(initiator.host.ID()) || responder.interactiveSession(session.ID).Attempts > 0
						}); err != nil {
							t.Fatal(err)
						}
						select {
						case <-time.After(300 * time.Millisecond):
						case <-ctx.Done():
							t.Fatal(ctx.Err())
						}
					}
					if _, err = initiator.ImportInteractiveAcceptV3(ctx, accept); err != nil {
						t.Fatal(err)
					}
					if !pinned {
						if _, err = initiator.ConfirmInteractiveInviteV3Responder(ctx, session.ID, responder.host.ID()); err != nil {
							t.Fatal(err)
						}
					}
					if err := waitFor(15*time.Second, func() bool { return initiator.interactiveSession(session.ID).State == "session authenticated" }); err != nil {
						t.Fatalf("proof failed: initiator=%+v responder=%+v", initiator.interactiveSession(session.ID), responder.interactiveSession(session.ID))
					}
					if !a.Connected(idb) || !b.Connected(ida) {
						t.Fatal("missing bidirectional authenticated transport")
					}
					for _, pair := range [][2]*Node{{a, b}, {b, a}} {
						if err := pair[0].verifyControlAndPing(ctx, pair[1].host.ID()); err != nil {
							t.Fatal(err)
						}
						msg, err := pair[0].SendChat(ctx, pair[1].host.ID(), "asymmetric genesis ACK")
						if err != nil || msg.Status != "delivered" {
							t.Fatalf("Chat ACK: status=%s err=%v", msg.Status, err)
						}
					}
					if err := waitFor(3*time.Second, func() bool {
						a.interactiveMu.Lock()
						ra := a.interactiveSessions[session.ID].v3.checksRunning
						a.interactiveMu.Unlock()
						b.interactiveMu.Lock()
						rb := b.interactiveSessions[session.ID].v3.checksRunning
						b.interactiveMu.Unlock()
						return !ra && !rb
					}); err != nil {
						t.Fatal("checks workers did not finish")
					}
				})
			}
		}
	}
}
func setTestConfigRootForGenesis(t *testing.T) {
	t.Helper()
	root := t.TempDir()
	t.Setenv("APPDATA", root)
	t.Setenv("XDG_CONFIG_HOME", root)
}

func TestInteractiveV3RecoveryExclusion(t *testing.T) {
	_, id := newInteractiveNodeKey(t)
	n := &Node{interactiveSessions: map[string]*interactiveSessionEntry{"active": {view: invite.InteractiveSession{PeerID: id.String(), State: "bounded connectivity checks"}, v3: &interactiveV3Session{checksRunning: true}}}}
	if !n.interactivePeerChecking(id) {
		t.Fatal("Recovery does not exclude active v3 checks")
	}
}

func TestInteractiveV3RelayBudgetReservation(t *testing.T) {
	for attempts := 0; attempts <= interactiveV3MaxSessionDialCalls; attempts++ {
		if got := v3DirectDialAvailable(attempts, true); got != (attempts < interactiveV3MaxSessionDialCalls-1) {
			t.Fatalf("relay reservation lost at attempt %d", attempts)
		}
		if got := v3DirectDialAvailable(attempts, false); got != (attempts < interactiveV3MaxSessionDialCalls) {
			t.Fatalf("direct-only budget changed at attempt %d", attempts)
		}
	}
}

func TestInteractiveV3LateAcceptAfterResponderDialBudget(t *testing.T) {
	setTestConfigRootForGenesis(t)
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	ka, ida := newInteractiveNodeKey(t)
	kb, idb := newInteractiveNodeKey(t)
	opts := Options{ListenAddresses: []string{"/ip4/127.0.0.1/udp/0/quic-v1"}, PortMappingMode: "disabled", RelayDiagnostic: true, STUNMode: "disabled", RelayMode: "disabled", DisableHolePunching: true}
	opts.testConnectionGater = &asymmetricGenesisGater{blocked: idb}
	a, err := StartWithOptions(ctx, ka, opts)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	opts.testConnectionGater = nil
	b, err := StartWithOptions(ctx, kb, opts)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	uri, session, err := b.CreateInteractiveInviteV3(ctx, ida.String())
	if err != nil {
		t.Fatal(err)
	}
	if _, err = a.ImportInteractiveInviteV3(uri); err != nil {
		t.Fatal(err)
	}
	// Model prior failed attempts within the same session, retaining only its
	// final allowed call. This does not extend any production deadline/budget.
	a.interactiveMu.Lock()
	a.interactiveSessions[session.ID].v3.dialAttempts = interactiveV3MaxSessionDialCalls - 1
	a.interactiveMu.Unlock()
	accept, _, err := a.AcceptInteractiveInviteV3(ctx, session.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := waitFor(10*time.Second, func() bool {
		a.interactiveMu.Lock()
		defer a.interactiveMu.Unlock()
		return !a.interactiveSessions[session.ID].v3.checksRunning
	}); err != nil {
		t.Fatal(err)
	}
	if _, err = b.ImportInteractiveAcceptV3(ctx, accept); err != nil {
		t.Fatal(err)
	}
	if err := waitFor(12*time.Second, func() bool { return b.interactiveSession(session.ID).State == "session authenticated" }); err != nil {
		t.Fatalf("late reverse transport=%t proof=%s responder=%s", b.Connected(ida), b.interactiveSession(session.ID).State, a.interactiveSession(session.ID).State)
	}
}

func TestInteractiveV3CancelStopsChecksWithoutRevivingSession(t *testing.T) {
	setTestConfigRootForGenesis(t)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	ka, ida := newInteractiveNodeKey(t)
	kb, idb := newInteractiveNodeKey(t)
	opts := Options{ListenAddresses: []string{"/ip4/127.0.0.1/udp/0/quic-v1"}, PortMappingMode: "disabled", RelayDiagnostic: true, STUNMode: "disabled", RelayMode: "disabled", DisableHolePunching: true, testConnectionGater: &asymmetricGenesisGater{blocked: idb}}
	a, err := StartWithOptions(ctx, ka, opts)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	opts.testConnectionGater = &asymmetricGenesisGater{blocked: ida}
	b, err := StartWithOptions(ctx, kb, opts)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	uri, session, err := a.CreateInteractiveInviteV3(ctx, idb.String())
	if err != nil {
		t.Fatal(err)
	}
	if _, err = b.ImportInteractiveInviteV3(uri); err != nil {
		t.Fatal(err)
	}
	accept, _, err := b.AcceptInteractiveInviteV3(ctx, session.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !b.CancelInteractiveSession(session.ID) {
		t.Fatal("active checks were not cancelled")
	}
	if err := waitFor(3*time.Second, func() bool { return !b.interactivePeerChecking(ida) }); err != nil {
		t.Fatal("cancelled checks still exclude Recovery")
	}
	// A can learn the delayed Accept, but B's revoked consent remains terminal.
	if _, err = a.ImportInteractiveAcceptV3(ctx, accept); err != nil {
		t.Fatal(err)
	}
	a.interactiveMu.Lock()
	entry := a.interactiveSessions[session.ID]
	original, answer := *entry.v3.invite, *entry.v3.accept
	a.interactiveMu.Unlock()
	request, err := invite.NewInteractiveSessionProofRequestV3(ka, original, answer)
	if err != nil {
		t.Fatal(err)
	}
	frame, err := invite.MarshalInteractiveProofRequestV3(request)
	if err != nil {
		t.Fatal(err)
	}
	for _, state := range []string{"cancelled", "expired", "rejected"} {
		b.interactiveMu.Lock()
		b.interactiveSessions[session.ID].view.State = state
		b.interactiveMu.Unlock()
		if _, err := b.acceptInteractiveV3ProofRequest(request, frame, ida); err == nil {
			t.Fatalf("%s accepted late proof", state)
		}
		if err := b.startInteractiveV3Checks(session.ID, original.State); err == nil {
			t.Fatalf("%s restarted checks", state)
		}
		if got := b.interactiveSession(session.ID).State; got != state {
			t.Fatalf("terminal state changed: %s", got)
		}
	}
	a.CancelInteractiveSession(session.ID)
	if err := waitFor(3*time.Second, func() bool { return !a.interactivePeerChecking(idb) }); err != nil {
		t.Fatal("initiator worker did not stop")
	}
}
