package node

import (
	"context"
	"net"
	"net/netip"
	"testing"
	"time"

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
	if err != nil || outer.Initiator != idA.String() {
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
	if err != nil || candidate.Port() != 43004 || candidate.Priority() != 1 || candidate.RelatedAddress() == nil || candidate.RelatedAddress().Port != 42000 {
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
	if err != nil || candidate.Port() != 43010 || candidate.Priority() != 1 {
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
	if value.Prediction == nil {
		t.Fatal("fresh, same-socket external observations did not produce the bounded N+1 hint")
	}
	candidate, err := ice.UnmarshalCandidate(value.Prediction.Candidate)
	if err != nil || candidate.Port() != 45004 || candidate.Priority() != 1 {
		t.Fatalf("v6 Invite did not carry the expected one-step low-priority hypothesis: candidate=%+v err=%v", candidate, err)
	}
	if session.ProtocolVersion != invite.InteractiveSessionV6Schema || n.ConnectionCount() != 0 {
		t.Fatalf("Invite creation changed protocol state or started a dial before consent: session=%+v connections=%d", session, n.ConnectionCount())
	}
}
