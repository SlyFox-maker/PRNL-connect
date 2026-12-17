package node

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peer"
	libp2pswarm "github.com/libp2p/go-libp2p/p2p/net/swarm"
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

func TestInteractiveV3DirectRetryStopsOnLibp2pBackoff(t *testing.T) {
	if v3DirectDialRetryAllowed(fmt.Errorf("wrapped: %w", libp2pswarm.ErrDialBackoff), 1, true) {
		t.Fatal("native libp2p dial backoff should stop a repeated direct plan")
	}
	if !v3DirectDialRetryAllowed(errors.New("temporary transport failure"), 1, true) {
		t.Fatal("a normal candidate failure should leave the remaining direct budget available")
	}
	if v3DirectDialRetryAllowed(errors.New("temporary transport failure"), interactiveV3MaxSessionDialCalls-1, true) {
		t.Fatal("the reserved Relay call must not be consumed by another direct plan")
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

func TestInteractiveV3DirectBudgetFallsBackToRelay(t *testing.T) {
	setTestConfigRootForGenesis(t)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	relay := relayTestNode(t, Options{Relay: true, DisableHolePunching: true})
	keyA, idA := newInteractiveNodeKey(t)
	keyB, idB := newInteractiveNodeKey(t)
	options := Options{
		ListenAddresses: []string{"/ip4/127.0.0.1/tcp/0"},
		PortMappingMode: "disabled", RelayDiagnostic: true,
		ForceRelay: relay.ListenAddresses()[0], RelayOnlyPeer: relay.PeerID(),
		STUNMode: "disabled", DisableHolePunching: true,
	}
	a, err := StartWithOptions(ctx, keyA, options)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	b, err := StartWithOptions(ctx, keyB, options)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	for _, pair := range []struct {
		node *Node
		peer peer.ID
	}{{a, idB}, {b, idA}} {
		pair.node.interactiveMu.Lock()
		pair.node.interactiveSessions["fixture-hold-direct-relay"] = &interactiveSessionEntry{
			view: invite.InteractiveSession{PeerID: pair.peer.String(), State: "bounded connectivity checks"},
			v3:   &interactiveV3Session{checksRunning: true},
		}
		pair.node.interactiveMu.Unlock()
	}
	if err := waitFor(15*time.Second, func() bool {
		return a.Snapshot().Relay.ForcedAddress != "" && b.Snapshot().Relay.ForcedAddress != ""
	}); err != nil {
		t.Fatalf("test relay reservations were not established: %v", err)
	}
	if err := waitFor(10*time.Second, func() bool {
		return a.reachability.snapshot(a.wallNow()).NetworkGeneration > 0 && b.reachability.snapshot(b.wallNow()).NetworkGeneration > 0
	}); err != nil {
		t.Fatalf("network monitor did not establish a generation: %v", err)
	}
	if a.Connected(idB) || b.Connected(idA) {
		t.Fatal("test endpoints connected before the Interactive v3 checks")
	}

	// Sign a diagnostic loopback-only Invite so this test never dials a public
	// address. The local Relay circuit hint below is injected only into the
	// worker fixture: v3 correctly rejects private circuit hints in signed data.
	var direct ma.Multiaddr
	for _, address := range a.host.Network().ListenAddresses() {
		if _, err := address.ValueForProtocol(ma.P_TCP); err == nil {
			direct = address.Encapsulate(ma.StringCast("/p2p/" + idA.String()))
			break
		}
	}
	if direct == nil {
		t.Fatal("initiator has no local TCP listener for diagnostic Invite")
	}
	generation := a.reachability.snapshot(a.wallNow()).NetworkGeneration
	controlState := a.control.LocalState()
	const directObservation = "0102030405060708090a0b0c0d0e0f10"
	state := invite.InteractiveCandidateStateV3{
		PeerID: idA.String(), NetworkID: invite.InteractiveNetworkID, AppVersion: controlState.Version,
		Roles: interactiveSortedCopy(controlState.Roles), Protocols: interactiveSortedCopy(controlState.ControlProtocols),
		Transports: interactiveSortedCopy(controlState.Transports), Capabilities: interactiveSortedCopy(controlState.Capabilities),
		ProxyProtocols: interactiveSortedCopy(controlState.ProxyProtocols), Revision: controlState.Revision,
		NetworkGeneration: generation, Diagnostic: true,
		Candidates: []invite.InteractiveCandidateV3{{ObservationID: directObservation, Multiaddr: direct.String(), Transport: "tcp", Family: "ipv4",
			Source: "diagnostic", Claim: "diagnostic-loopback", NetworkGeneration: generation}},
	}
	inviteValue, err := invite.NewInteractiveInviteV3(keyA, idB.String(), state)
	if err != nil {
		t.Fatalf("create signed diagnostic Invite: %v", err)
	}
	inviteURI, err := invite.FormatInteractiveInviteV3URI(inviteValue)
	if err != nil {
		t.Fatal(err)
	}
	now := a.wallNow()
	entry := &interactiveSessionEntry{
		view: invite.InteractiveSession{ID: inviteValue.SessionID, ProtocolVersion: invite.InteractiveSessionV3Schema,
			PeerID: idB.String(), Direction: "initiator", State: "awaiting v3 accept", CandidateCount: len(state.Candidates),
			IssuedAt: now, ExpiresAt: now.Add(invite.InteractiveSessionV3MaxLifetime), UpdatedAt: now},
		v3: &interactiveV3Session{invite: &inviteValue, localCandidateState: &state,
			proofRequests: make(map[string]interactiveV3ProofReplay), seenCandidatePayloads: make(map[string]string)},
	}
	a.interactiveMu.Lock()
	if err := a.initializeV3EntryLocked(entry, now, map[string]time.Duration{directObservation: a.monotonicElapsed() + interactiveCandidateTTL}); err != nil {
		a.interactiveMu.Unlock()
		t.Fatalf("initialize initiator session: %v", err)
	}
	entry.v3.manualDeadlineElapsed = a.monotonicElapsed() + invite.InteractiveSessionV3ActionLimit
	a.interactiveSessions[inviteValue.SessionID] = entry
	if a.interactiveStarted == nil {
		a.interactiveStarted = make(map[string]time.Duration)
	}
	a.interactiveStarted[inviteValue.SessionID] = entry.localExpiryElapsed
	a.interactiveMu.Unlock()
	if _, err := b.ImportInteractiveInviteV3(inviteURI); err != nil {
		t.Fatalf("import signed diagnostic Invite: %v", err)
	}

	// Use the real Accept creation and transcript path, but hold its automatic
	// worker start so the local Relay-only fixture can be added to that worker.
	b.interactiveMu.Lock()
	b.interactiveSessions[inviteValue.SessionID].v3.checksRunning = true
	b.interactiveMu.Unlock()
	acceptURI, _, acceptErr := b.AcceptInteractiveInviteV3(ctx, inviteValue.SessionID)
	if acceptErr == nil || acceptURI == "" {
		t.Fatalf("expected only the deliberate worker-start hold, got URI=%t err=%v", acceptURI != "", acceptErr)
	}
	b.interactiveMu.Lock()
	entryB := b.interactiveSessions[inviteValue.SessionID]
	entryB.v3.checksRunning = false
	remote := entryB.v3.invite.State
	relayAddress, err := ma.NewMultiaddr(a.Snapshot().Relay.ForcedAddress)
	if err != nil {
		b.interactiveMu.Unlock()
		t.Fatalf("could not parse local diagnostic Relay reservation (%T)", err)
	}
	const relayObservation = "ffffffffffffffffffffffffffffffff"
	remote.Candidates = append(remote.Candidates, invite.InteractiveCandidateV3{ObservationID: relayObservation,
		Multiaddr: relayAddress.String(), Transport: "relay-v2", Family: "ipv4", Source: "relay-reservation",
		Claim: "active-relay-unverified", NetworkGeneration: remote.NetworkGeneration})
	entryB.candidateExpiryElapsed["v3:"+relayObservation] = b.monotonicElapsed() + interactiveCandidateTTL
	if entryB.v3.dialAttempts != 0 {
		b.interactiveMu.Unlock()
		t.Fatalf("Accept hold unexpectedly consumed dial budget: %d", entryB.v3.dialAttempts)
	}
	b.interactiveMu.Unlock()

	directAddresses, relayAddresses := interactiveV3Addresses(remote, idA)
	if len(directAddresses) != 1 || len(relayAddresses) != 1 {
		t.Fatalf("worker fixture has %d direct and %d Relay routes, want one each", len(directAddresses), len(relayAddresses))
	}
	if b.testGate == nil || b.testGate.allow(idA, directAddresses[0], network.DirOutbound) || !b.testGate.allow(idA, relayAddresses[0], network.DirOutbound) {
		t.Fatal("test gate does not reject direct routes while allowing the local Relay circuit")
	}
	drainNodeEvents(b)
	if err := b.startInteractiveV3Checks(inviteValue.SessionID, remote); err != nil {
		t.Fatalf("start bounded direct-to-Relay checks: %v", err)
	}
	if err := waitFor(30*time.Second, func() bool {
		return b.connectionType(idA) == "Relayed" && !b.interactiveSession(inviteValue.SessionID).ChecksRunning
	}); err != nil {
		view := b.interactiveSession(inviteValue.SessionID)
		t.Fatalf("direct-budget worker did not finish on Relay: %v state=%q attempts=%d checks_running=%t",
			err, view.State, view.Attempts, view.ChecksRunning)
	}
	directAttempts := 0
	for _, event := range drainNodeEvents(b) {
		if event.Kind == "interactive-v3-connectivity-attempt" && event.InteractiveSession != nil && event.InteractiveSession.ID == inviteValue.SessionID {
			directAttempts++
		}
	}
	if got, want := b.interactiveSession(inviteValue.SessionID).Attempts, interactiveV3MaxSessionDialCalls; got != want {
		b.interactiveMu.Lock()
		internalAttempts := b.interactiveSessions[inviteValue.SessionID].v3.dialAttempts
		b.interactiveMu.Unlock()
		t.Fatalf("session snapshot counted %d dials, want %d including the reserved Relay call; internal=%d direct_events=%d state=%q",
			got, want, internalAttempts, directAttempts, b.interactiveSession(inviteValue.SessionID).State)
	}
	if want := interactiveV3MaxSessionDialCalls - 1; directAttempts != want {
		t.Fatalf("worker emitted %d direct-dial attempts before Relay, want %d", directAttempts, want)
	}
	if b.connectionCounts(idA).direct != 0 || b.connectionCounts(idA).relayed == 0 {
		t.Fatalf("expected authenticated Relay-only transport: %+v", b.connectionCounts(idA))
	}

	if _, err := a.ImportInteractiveAcceptV3(ctx, acceptURI); err != nil {
		t.Fatalf("import signed Accept after Relay connection: %v", err)
	}
	if err := waitFor(10*time.Second, func() bool {
		return a.interactiveSession(inviteValue.SessionID).State == "session authenticated"
	}); err != nil {
		initiator, responder := a.interactiveSession(inviteValue.SessionID), b.interactiveSession(inviteValue.SessionID)
		t.Fatalf("v3 proof did not complete over the fallback circuit: %v initiator_state=%q responder_state=%q transport=%q/%q",
			err, initiator.State, responder.State, initiator.Transport, responder.Transport)
	}
	for _, current := range []*Node{a, b} {
		current.interactiveMu.Lock()
		delete(current.interactiveSessions, "fixture-hold-direct-relay")
		current.interactiveMu.Unlock()
	}
	if err := waitFor(3*time.Second, func() bool { return !b.interactivePeerChecking(idA) }); err != nil {
		t.Fatalf("test Recovery hold was not released: %v", err)
	}
	if err := b.verifyControlAndPing(ctx, idA); err != nil {
		t.Fatalf("Control/Ping over fallback Relay: %v", err)
	}
	message, err := b.SendChat(ctx, idA, "v3 direct-budget Relay fallback ACK")
	if err != nil || message.Status != "delivered" {
		t.Fatalf("Chat over fallback Relay: status=%q err=%v", message.Status, err)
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
