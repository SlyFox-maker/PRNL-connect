package node

import (
	"context"
	"net"
	"net/netip"
	"testing"
	"time"

	"github.com/libp2p/go-libp2p/core/peer"
	ice "github.com/pion/ice/v4"
	"github.com/pornaul/pornaul/internal/invite"
	"github.com/pornaul/pornaul/internal/natprediction"
)

func TestInteractiveV6LifecycleKeepsAuthenticatedV5Fallback(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 35*time.Second)
	defer cancel()
	keyA, idA := newInteractiveNodeKey(t)
	keyB, idB := newInteractiveNodeKey(t)
	a := startV3DiagnosticNode(t, ctx, keyA)
	b := startV3DiagnosticNode(t, ctx, keyB)

	inviteURI, inviter, err := a.CreateInteractiveInviteV6(ctx)
	if err != nil {
		t.Fatal(err)
	}
	outer, err := invite.ParseInteractiveInviteV6URI(inviteURI)
	if err != nil || outer.Initiator != idA.String() || outer.Protocol != invite.InteractiveSessionV61ProtocolID || outer.Profile == nil {
		t.Fatalf("v6 Invite did not verify against its signer: %v", err)
	}
	acceptURI, responder, err := b.AcceptInteractiveInviteV6(ctx, inviteURI, idA)
	if err != nil {
		t.Fatal(err)
	}
	answer, err := invite.ParseInteractiveAcceptV6URI(acceptURI)
	if err != nil || answer.Responder != idB.String() {
		t.Fatalf("v6 Accept did not verify against its responder: %v", err)
	}
	if _, err := a.ConnectInteractiveInviteV6(ctx, acceptURI, idB); err != nil {
		t.Fatal(err)
	}
	if err := waitFor(20*time.Second, func() bool {
		return a.interactiveSession(inviter.ID).State == "session authenticated" &&
			b.interactiveSession(responder.ID).State == "proof response sent · peer receipt unknown" && a.Connected(idB) && b.Connected(idA)
	}); err != nil {
		t.Fatalf("v6 did not complete the wrapped authenticated Genesis and proof path: initiator=%+v responder=%+v: %v",
			a.interactiveSession(inviter.ID), b.interactiveSession(responder.ID), err)
	}
	if got := a.interactiveSession(inviter.ID).ProtocolVersion; got != invite.InteractiveSessionV6Schema {
		t.Fatalf("session protocol version=%d, want v6", got)
	}
	if _, err := a.Ping(ctx, idB); err != nil {
		t.Fatalf("Control/Ping after v6 fallback connection: %v", err)
	}
	if _, err := b.Ping(ctx, idA); err != nil {
		t.Fatalf("reverse Control/Ping after v6 fallback connection: %v", err)
	}
	for _, pair := range []struct {
		from *Node
		to   peer.ID
		text string
	}{{a, idB, "v6 invite lifecycle A to B"}, {b, idA, "v6 invite lifecycle B to A"}} {
		message, err := pair.from.SendChat(ctx, pair.to, pair.text)
		if err != nil || message.Status != "delivered" {
			t.Fatalf("bidirectional Chat after v6 fallback connection: message=%+v err=%v", message, err)
		}
	}
	if a.connectionCounts(idB).direct == 0 || b.connectionCounts(idA).direct == 0 {
		t.Fatalf("v6 session did not retain authenticated Direct paths: A=%+v B=%+v",
			a.connectionCounts(idB), b.connectionCounts(idA))
	}
}

func TestInteractiveV61UsesAuthenticatedTCPWhenQUICIsUnavailable(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	keyA, idA := newInteractiveNodeKey(t)
	keyB, idB := newInteractiveNodeKey(t)
	a := startV3DiagnosticNodeOn(t, ctx, keyA, "/ip4/127.0.0.1/tcp/0")
	b := startV3DiagnosticNodeOn(t, ctx, keyB, "/ip4/127.0.0.1/tcp/0")

	inviteURI, inviter, err := a.CreateInteractiveInviteV6(ctx)
	if err != nil {
		t.Fatal(err)
	}
	outer, err := invite.ParseInteractiveInviteV6URI(inviteURI)
	if err != nil || outer.Protocol != invite.InteractiveSessionV61ProtocolID || outer.Profile == nil {
		t.Fatalf("ordinary Invite did not create the signed v6.1 profile: %v", err)
	}
	acceptURI, responder, err := b.AcceptInteractiveInviteV6(ctx, inviteURI, idA)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.ConnectInteractiveInviteV6(ctx, acceptURI, idB); err != nil {
		t.Fatal(err)
	}
	if err := waitFor(15*time.Second, func() bool {
		return a.interactiveSession(inviter.ID).State == "session authenticated" &&
			b.interactiveSession(responder.ID).State == "proof response sent · peer receipt unknown" &&
			a.Connected(idB) && b.Connected(idA)
	}); err != nil {
		t.Fatalf("v6.1 did not complete authenticated Genesis with QUIC unavailable: inviter=%+v responder=%+v: %v",
			a.interactiveSession(inviter.ID), b.interactiveSession(responder.ID), err)
	}
	view := a.interactiveSession(inviter.ID)
	if view.ProtocolVersion != invite.InteractiveSessionV6Schema || view.ICENominated || view.ICEQUICPathMatched || view.Transport != "libp2p-tcp" {
		t.Fatalf("TCP fallback was not accurately reported for v6.1: %+v", view)
	}
	if len(activeConnectionPaths(a.host.Network().ConnsToPeer(idB))) == 0 || a.connectionCounts(idB).direct == 0 {
		t.Fatal("v6.1 authenticated over TCP without retaining the expected Direct path")
	}
	if _, err := a.Ping(ctx, idB); err != nil {
		t.Fatalf("Control/Ping over authenticated TCP fallback: %v", err)
	}
	if _, err := b.Ping(ctx, idA); err != nil {
		t.Fatalf("reverse Control/Ping over authenticated TCP fallback: %v", err)
	}
	for _, pair := range []struct {
		from *Node
		to   peer.ID
		text string
	}{{a, idB, "v6.1 TCP Invite A to B"}, {b, idA, "v6.1 TCP Invite B to A"}} {
		message, err := pair.from.SendChat(ctx, pair.to, pair.text)
		if err != nil || message.Status != "delivered" {
			t.Fatalf("Chat over authenticated TCP fallback: message=%+v err=%v", message, err)
		}
	}
}

func TestInteractiveV6RetriesAfterFirstDirectAttemptFailure(t *testing.T) {
	setTestConfigRootForGenesis(t)
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	keyA, idA := newInteractiveNodeKey(t)
	keyB, idB := newInteractiveNodeKey(t)
	gateA := &v4TransientDialGate{target: idB}
	gateB := &v4TransientDialGate{target: idA}
	options := Options{
		ListenAddresses: []string{"/ip4/127.0.0.1/udp/0/quic-v1"},
		PortMappingMode: "disabled", RelayDiagnostic: true,
		STUNMode: "disabled", ExternalSTUN: ExternalSTUNPolicy{Mode: "disabled"},
		RelayMode: "disabled", DisableHolePunching: true,
		testConnectionGater: gateA,
	}
	a, err := StartWithOptions(ctx, keyA, options)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = a.Close() })
	options.testConnectionGater = gateB
	b, err := StartWithOptions(ctx, keyB, options)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = b.Close() })

	inviteURI, inviter, err := a.CreateInteractiveInviteV6(ctx)
	if err != nil {
		t.Fatal(err)
	}
	acceptURI, responder, err := b.AcceptInteractiveInviteV6(ctx, inviteURI, idA)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.ConnectInteractiveInviteV6(ctx, acceptURI, idB); err != nil {
		t.Fatal(err)
	}
	if err := waitFor(5*time.Second, func() bool {
		return gateA.attempts.Load() > 0 && gateB.attempts.Load() > 0 &&
			gateA.denials.Load() > 0 && gateB.denials.Load() > 0
	}); err != nil {
		t.Fatalf("both initial v6 Direct attempts were not denied by the test-local gates: A=%d/%d B=%d/%d: %v",
			gateA.attempts.Load(), gateA.denials.Load(), gateB.attempts.Load(), gateB.denials.Load(), err)
	}
	gateA.allowed.Store(true)
	gateB.allowed.Store(true)
	if err := waitFor(10*time.Second, func() bool {
		return a.interactiveSession(inviter.ID).State == "session authenticated" &&
			b.interactiveSession(responder.ID).State == "proof response sent · peer receipt unknown" &&
			a.Connected(idB) && b.Connected(idA)
	}); err != nil {
		t.Fatalf("v6 did not fall through after the controlled first Direct failures: A=%+v B=%+v: %v",
			a.interactiveSession(inviter.ID), b.interactiveSession(responder.ID), err)
	}
	if gateA.attempts.Load() < 2 || gateB.attempts.Load() < 2 {
		t.Fatalf("v6 authenticated without exercising the bounded retry: A attempts=%d B attempts=%d",
			gateA.attempts.Load(), gateB.attempts.Load())
	}
}

func TestInteractiveV6RemoteCapabilityClaimIsFreshAndCannotForceICE(t *testing.T) {
	now := time.Now()
	n := &Node{interactiveSessions: map[string]*interactiveSessionEntry{
		"legacy":  {v5: &interactiveV5Session{}},
		"missing": {v5: &interactiveV5Session{remoteProfileRequired: true}},
		"supported": {v5: &interactiveV5Session{remoteProfileRequired: true, remoteProfile: &invite.ConnectivityProfileV61{
			IssuedAtUnixMillis: now.UnixMilli(), TTLMillis: uint32(time.Second / time.Millisecond), Capabilities: []string{"ice-assisted-quic"},
		}}},
		"unsupported": {v5: &interactiveV5Session{remoteProfileRequired: true, remoteProfile: &invite.ConnectivityProfileV61{
			IssuedAtUnixMillis: now.UnixMilli(), TTLMillis: uint32(time.Second / time.Millisecond), Capabilities: []string{"direct-genesis"},
		}}},
		"stale": {v5: &interactiveV5Session{remoteProfileRequired: true, remoteProfile: &invite.ConnectivityProfileV61{
			IssuedAtUnixMillis: now.Add(-2 * time.Second).UnixMilli(), TTLMillis: uint32(time.Second / time.Millisecond), Capabilities: []string{"ice-assisted-quic"},
		}}},
	}}
	for _, test := range []struct {
		name       string
		want       bool
		wantReason string
	}{{"legacy", true, ""}, {"supported", true, ""}, {"unsupported", false, "capability-disabled"},
		{"missing", false, "remote-profile-missing"}, {"stale", false, "stale-observation"}} {
		t.Run(test.name, func(t *testing.T) {
			got, reason := n.interactiveV6RemoteICEEligibility(test.name)
			if got != test.want {
				t.Fatalf("remote ICE capability = %t, want %t", got, test.want)
			}
			if reason != test.wantReason {
				t.Fatalf("remote ICE eligibility reason = %q, want %q", reason, test.wantReason)
			}
			if legacyBool := n.interactiveV6RemoteSupportsICE(test.name); legacyBool != test.want {
				t.Fatalf("legacy remote ICE predicate = %t, want %t", legacyBool, test.want)
			}
		})
	}
}

func TestInteractiveV6AcceptAfterICEExpiryKeepsTranscriptBinding(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 35*time.Second)
	defer cancel()
	keyA, idA := newInteractiveNodeKey(t)
	keyB, idB := newInteractiveNodeKey(t)
	a := startV3DiagnosticNode(t, ctx, keyA)
	b := startV3DiagnosticNode(t, ctx, keyB)

	inviteURI, inviter, err := a.CreateInteractiveInviteV6(ctx)
	if err != nil {
		t.Fatal(err)
	}
	acceptURI, responder, err := b.AcceptInteractiveInviteV6(ctx, inviteURI, idA)
	if err != nil {
		t.Fatal(err)
	}

	// ICE credentials are intentionally short lived. Their expiry must not
	// erase the longer-lived exact Invite binding needed for a delayed Accept.
	a.expireInteractiveV5ICE(inviter.ID, "test ICE expiry")
	a.interactiveMu.Lock()
	bound := a.interactiveSessions[inviter.ID].v5.inviteV6Digest
	a.interactiveMu.Unlock()
	if bound == "" {
		t.Fatal("ICE expiry erased the exact v6 Invite transcript binding")
	}
	if _, err := a.ConnectInteractiveInviteV6(ctx, acceptURI, idB); err != nil {
		t.Fatalf("delayed v6 Accept did not continue through the authenticated v4 fallback: %v", err)
	}
	if err := waitFor(20*time.Second, func() bool {
		return a.interactiveSession(inviter.ID).State == "session authenticated" &&
			b.interactiveSession(responder.ID).State == "proof response sent · peer receipt unknown" &&
			a.Connected(idB) && b.Connected(idA)
	}); err != nil {
		t.Fatalf("delayed v6 Accept did not complete authenticated fallback: initiator=%+v responder=%+v: %v",
			a.interactiveSession(inviter.ID), b.interactiveSession(responder.ID), err)
	}
}

func TestInteractiveV6AcceptCollectsBoundedLocalSTUNBeforeCandidateSnapshot(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	a := startExternalSTUNTestNode(t)
	b := startExternalSTUNTestNode(t)
	observerA := newLocalExternalSTUNResponder(t, net.IPv4(8, 8, 8, 8))
	observerB := newLocalExternalSTUNResponder(t, net.IPv4(8, 8, 4, 4))
	for node, observer := range map[*Node]*localExternalSTUNResponder{a: observerA, b: observerB} {
		if err := node.SetExternalSTUNPolicy(ctx, ExternalSTUNPolicy{
			Mode: "auto", CustomServers: []string{observer.endpoint}, ProviderOnly: observer.endpoint,
		}); err != nil {
			t.Fatal(err)
		}
	}
	idA := a.host.ID()
	inviteURI, _, err := a.CreateInteractiveInviteV6(ctx)
	if err != nil {
		t.Fatal(err)
	}
	acceptURI, responder, err := b.AcceptInteractiveInviteV6(ctx, inviteURI, idA)
	if err != nil {
		t.Fatal(err)
	}
	observerA.wait(t)
	observerB.wait(t)
	answer, err := invite.ParseInteractiveAcceptV6URI(acceptURI)
	if err != nil {
		t.Fatal(err)
	}
	v5Accept, err := invite.ParseInteractiveAcceptV5URI(answer.CoreAcceptURI)
	if err != nil {
		t.Fatal(err)
	}
	coreAccept, err := invite.ParseInteractiveAcceptV4URI(v5Accept.CoreAcceptURI)
	if err != nil {
		t.Fatal(err)
	}
	if len(coreAccept.State.Candidates) == 0 || responder.CandidateCount == 0 {
		t.Fatalf("v6 responder signed Accept before retaining its permitted local observation: candidates=%d session=%+v",
			len(coreAccept.State.Candidates), responder)
	}
	state := b.Snapshot().ExternalSTUN
	if len(state.Observations) != 1 || observerB.requests.Load() != 1 {
		t.Fatalf("responder did not retain exactly one real local-observer response: observations=%d local_requests=%d",
			len(state.Observations), observerB.requests.Load())
	}
}

func TestPredictivePortfolioRequiresFreshDistinctSameSocketObservations(t *testing.T) {
	now := time.Now()
	baseDest := netip.MustParseAddr("1.1.1.1")
	baseMapped := netip.MustParseAddr("9.9.9.9")
	samples := make([]natMappingSample, 0, natprediction.MinNPlusOne)
	for i := 0; i < natprediction.MinNPlusOne; i++ {
		samples = append(samples, natMappingSample{Source: "external-stun", Transport: "udp", LocalPort: 42000, SocketID: "quic-v4",
			SocketGeneration: 2, NetworkGeneration: 9, Destination: netip.AddrPortFrom(baseDest, uint16(3478+i)),
			Mapped: netip.AddrPortFrom(baseMapped, uint16(43000+i)), At: now.Add(-time.Duration(4-i) * time.Second)})
	}
	related := &ice.CandidateRelatedAddress{Address: "192.168.1.8", Port: 42000}
	got := interactivePredictionV6(samples, "quic-v4", 42000, 2, 9, related, now, "0123456789abcdef")
	if got == nil || got.Model != "n_plus_1" || got.Provenance != "predicted-unverified" || got.TTLMillis != uint32(invite.InteractiveV6MaxTTL/time.Millisecond) {
		t.Fatalf("strict observed sequence did not produce one bounded hypothesis: %+v", got)
	}
	candidate, err := ice.UnmarshalCandidate(got.Candidate)
	if err != nil || candidate.Port() != 43004 || candidate.Priority() != 5 || candidate.RelatedAddress() == nil || candidate.RelatedAddress().Port != 42000 {
		t.Fatalf("prediction is not low priority or socket bound: candidate=%+v err=%v", candidate, err)
	}
	for name, mutate := range map[string]func([]natMappingSample){
		"stale": func(values []natMappingSample) {
			values[0].At = now.Add(-natprediction.MaxObservationAge - time.Second)
		},
		"wrong generation":        func(values []natMappingSample) { values[0].NetworkGeneration++ },
		"different socket":        func(values []natMappingSample) { values[0].SocketID = "other-socket" },
		"different local port":    func(values []natMappingSample) { values[0].LocalPort++ },
		"duplicate destination":   func(values []natMappingSample) { values[3].Destination = values[2].Destination },
		"nonsequential mapping":   func(values []natMappingSample) { values[2].Mapped = netip.AddrPortFrom(baseMapped, 44000) },
		"untrusted source":        func(values []natMappingSample) { values[0].Source = "identify" },
		"distributed observation": func(values []natMappingSample) { values[0].Source = "distributed-stun" },
	} {
		t.Run(name, func(t *testing.T) {
			copy := append([]natMappingSample(nil), samples...)
			mutate(copy)
			if prediction := interactivePredictionV6(copy, "quic-v4", 42000, 2, 9, related, now, "0123456789abcdef"); prediction != nil {
				t.Fatalf("unsupported evidence produced a candidate: %+v", prediction)
			}
		})
	}
}

func TestInteractiveV61SignsMultipleApplicableModelsWithinSharedBudget(t *testing.T) {
	now := time.Now()
	ports := []uint16{43000, 43001, 43003, 43004, 43006, 43007}
	samples := make([]natMappingSample, 0, len(ports))
	for index, port := range ports {
		samples = append(samples, natMappingSample{Source: "external-stun", Transport: "udp", LocalPort: 42000,
			SocketID: "quic-v4", SocketGeneration: 2, NetworkGeneration: 9,
			Destination: netip.AddrPortFrom(netip.MustParseAddr("1.1.1.1"), uint16(3478+index)),
			Mapped:      netip.AddrPortFrom(netip.MustParseAddr("9.9.9.9"), port), At: now.Add(-time.Duration(len(ports)-index-1) * time.Second)})
	}
	related := &ice.CandidateRelatedAddress{Address: "192.168.1.8", Port: 42000}
	predictions := interactivePredictionsV61(samples, "quic-v4", 42000, 2, 9, related, now, "0123456789abcdef", invite.InteractiveV6MaxPredictions)
	models := make(map[string]netip.AddrPort, len(predictions))
	previousPriority := uint32(^uint32(0))
	for _, prediction := range predictions {
		candidate, err := ice.UnmarshalCandidate(prediction.Candidate)
		if err != nil {
			t.Fatal(err)
		}
		if candidate.Priority() >= previousPriority {
			t.Fatalf("signed predictive candidates do not preserve model portfolio order: previous=%d current=%d model=%s", previousPriority, candidate.Priority(), prediction.Model)
		}
		previousPriority = candidate.Priority()
		models[prediction.Model] = netip.AddrPortFrom(netip.MustParseAddr(candidate.Address()), uint16(candidate.Port()))
	}
	if len(predictions) < 2 || models["evm"] == models["variable_increment"] || models["evm"].Port() == 0 || models["variable_increment"].Port() == 0 {
		t.Fatalf("v6.1 did not preserve multiple distinct applicable strategy hypotheses: %+v", models)
	}
	if len(predictions) > invite.InteractiveV6MaxPredictions {
		t.Fatalf("shared prediction budget exceeded: %d", len(predictions))
	}

	legacy := interactivePredictionsV61FromPortfolio(samples, "quic-v4", 42000, 2, 9, related, now,
		"0123456789abcdef", invite.InteractiveV6MaxPredictions, natprediction.NewPortfolio(natprediction.NPlusOne{}, natprediction.EVM{}))
	for _, prediction := range legacy {
		if prediction.Model != "n_plus_1" && prediction.Model != "evm" {
			t.Fatalf("legacy v6.0 candidate portfolio contains a model unknown to that protocol: %q", prediction.Model)
		}
	}
}

func TestPredictivePortfolioIssuesEVMOnlyFromObservedProductionSampleShape(t *testing.T) {
	now := time.Now()
	baseDest := netip.MustParseAddr("1.1.1.1")
	baseMapped := netip.MustParseAddr("9.9.9.9")
	ports := []uint16{43000, 43001, 43003, 43004, 43007, 43008}
	samples := make([]natMappingSample, 0, len(ports))
	for index, port := range ports {
		samples = append(samples, natMappingSample{Source: "external-stun", Transport: "udp", LocalPort: 42000, SocketID: "quic-v4",
			SocketGeneration: 2, NetworkGeneration: 9, Destination: netip.AddrPortFrom(baseDest, uint16(3478+index)),
			Mapped: netip.AddrPortFrom(baseMapped, port), At: now.Add(-time.Duration(len(ports)-1-index) * time.Second)})
	}
	got := interactivePredictionV6(samples, "quic-v4", 42000, 2, 9,
		&ice.CandidateRelatedAddress{Address: "192.168.1.8", Port: 42000}, now, "0123456789abcdef")
	if got == nil || got.Model != "evm" {
		t.Fatalf("eligible EVM observation series did not produce a signed-hint input: %+v", got)
	}
	candidate, err := ice.UnmarshalCandidate(got.Candidate)
	if err != nil || candidate.Port() != 43010 || candidate.Priority() != 5 {
		t.Fatalf("EVM candidate is not the expected low-priority endpoint: candidate=%+v err=%v", candidate, err)
	}
}

func TestInteractiveV6InviteCarriesOnlySocketBoundProductionObservations(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	key, _ := newInteractiveNodeKey(t)
	n := startV3DiagnosticNode(t, ctx, key)
	if err := waitFor(10*time.Second, func() bool { return n.currentNetworkGeneration(n.wallNow()) != 0 }); err != nil {
		t.Fatalf("network monitor did not publish a generation: %v", err)
	}
	local, err := n.stun.LocalAddr(0)
	if err != nil {
		t.Fatal(err)
	}
	localUDP, ok := local.(*net.UDPAddr)
	if !ok || localUDP.Port < 1 || localUDP.Port > 65535 {
		t.Fatalf("shared socket local endpoint is unavailable: %v", local)
	}
	now := n.wallNow()
	socketID := n.stunSocketID(0)
	socketGeneration := n.currentSocketGenerations()[socketID]
	networkGeneration := n.currentNetworkGeneration(now)
	targetIPs := []string{"1.1.1.1", "1.0.0.1", "9.9.9.10", "8.8.8.8"}
	for index := 0; index < natprediction.MinNPlusOne; index++ {
		target := netip.AddrPortFrom(netip.MustParseAddr(targetIPs[index]), uint16(3478+index))
		mapped := netip.AddrPortFrom(netip.MustParseAddr("9.9.9.9"), uint16(45000+index))
		n.natProfiler.recordMappingWithLocalPort("external-stun", mapped.String(), target.String(), "udp", socketID,
			socketGeneration, networkGeneration, uint16(localUDP.Port), now.Add(-time.Duration(natprediction.MinNPlusOne-index)*time.Second))
	}
	uri, session, err := n.CreateInteractiveInviteV6(ctx)
	if err != nil {
		t.Fatal(err)
	}
	value, err := invite.ParseInteractiveInviteV6URI(uri)
	if err != nil {
		t.Fatal(err)
	}
	if len(value.Predictions) != 1 {
		t.Fatalf("fresh, same-socket external observations did not produce one bounded N+1 hypothesis: count=%d", len(value.Predictions))
	}
	candidate, err := ice.UnmarshalCandidate(value.Predictions[0].Candidate)
	if err != nil || candidate.Port() != 45004 || candidate.Priority() != 5 {
		t.Fatalf("v6 Invite did not carry the expected one-step low-priority hypothesis: candidate=%+v err=%v", candidate, err)
	}
	if session.ProtocolVersion != invite.InteractiveSessionV6Schema || n.ConnectionCount() != 0 {
		t.Fatalf("Invite creation changed protocol state or started a dial before consent: session=%+v connections=%d", session, n.ConnectionCount())
	}
}
