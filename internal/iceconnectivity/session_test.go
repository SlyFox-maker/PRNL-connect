package iceconnectivity

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"strings"
	"sync"
	"testing"
	"time"

	ice "github.com/pion/ice/v4"
	"github.com/pion/stun/v3"
	"github.com/pornaul/pornaul/internal/natprediction"
	"github.com/pornaul/pornaul/internal/stunservice"
)

func TestSharedSocketICEChecksCoexistWithPRNLSTUN(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	first, second := newICEPair(t)
	firstParams, err := first.session.Gather(ctx)
	if err != nil {
		t.Fatal(err)
	}
	secondParams, err := second.session.Gather(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(firstParams.Candidates) == 0 || len(secondParams.Candidates) == 0 {
		t.Fatalf("ICE candidates were not gathered: first=%d second=%d", len(firstParams.Candidates), len(secondParams.Candidates))
	}
	if !sameAddr(first.raw.LocalAddr(), first.session.mux.LocalAddr()) || !sameAddr(second.raw.LocalAddr(), second.session.mux.LocalAddr()) {
		t.Fatalf("ICE mux changed shared socket identity: first=%s/%s second=%s/%s", first.raw.LocalAddr(), first.session.mux.LocalAddr(), second.raw.LocalAddr(), second.session.mux.LocalAddr())
	}
	if controllingRole(firstParams, secondParams) != RoleControlling {
		first, second = second, first
		firstParams, secondParams = secondParams, firstParams
	}
	if controllingRole(firstParams, secondParams) != RoleControlling || controllingRole(secondParams, firstParams) != RoleControlled {
		t.Fatal("same preferred roles did not resolve to complementary ICE roles")
	}

	probeResults := make(chan error, 2)
	go func() {
		_, _, err := first.service.Probe(ctx, 0, second.raw.LocalAddr().(*net.UDPAddr))
		probeResults <- err
	}()
	go func() {
		_, _, err := second.service.Probe(ctx, 0, first.raw.LocalAddr().(*net.UDPAddr))
		probeResults <- err
	}()

	type connectResult struct {
		result *Result
		err    error
	}
	controllingResult := make(chan connectResult, 1)
	go func() {
		result, err := first.session.Connect(ctx, secondParams)
		controllingResult <- connectResult{result: result, err: err}
	}()
	if err := waitUntil(ctx, func() bool { return second.service.DispatcherStats().ICERouted > 0 }); err != nil {
		t.Fatalf("controlled shared socket received no initial ICE check: %v", err)
	}
	second.count.mu.Lock()
	requestsBeforeAccept := second.count.requests
	second.count.mu.Unlock()
	if requestsBeforeAccept != 0 {
		t.Fatalf("controlled peer sent ICE checks before accepting the session: %d", requestsBeforeAccept)
	}
	controlledResult := make(chan connectResult, 1)
	go func() {
		result, err := second.session.Connect(ctx, firstParams)
		controlledResult <- connectResult{result: result, err: err}
	}()
	left, right := <-controllingResult, <-controlledResult
	if left.err != nil || right.err != nil {
		t.Fatalf("ICE checks failed: controlling=%v controlled=%v first-stats=%+v second-stats=%+v", left.err, right.err, first.service.DispatcherStats(), second.service.DispatcherStats())
	}
	if left.result == nil || right.result == nil || left.result.Pair.Local == "" || right.result.Pair.Remote == "" {
		t.Fatalf("selected ICE pair missing: controlling=%+v controlled=%+v", left.result, right.result)
	}
	if left.result.Role != RoleControlling || right.result.Role != RoleControlled {
		t.Fatalf("unexpected nominated roles: controlling=%v controlled=%v", left.result.Role, right.result.Role)
	}
	second.count.mu.Lock()
	triggeredRequests := second.count.requests
	second.count.mu.Unlock()
	if triggeredRequests == 0 {
		t.Fatal("controlled peer emitted no triggered ICE Binding Request after the inbound check")
	}
	if first.service.DispatcherStats().ICERouted == 0 || second.service.DispatcherStats().ICERouted == 0 {
		t.Fatalf("ICE checks were not delivered on both shared sockets: first=%+v second=%+v", first.service.DispatcherStats(), second.service.DispatcherStats())
	}
	for range 2 {
		if err := <-probeResults; err != nil {
			t.Fatalf("PRNL STUN probe failed during ICE checks: %v", err)
		}
	}

	if err := first.session.Close(); err != nil {
		t.Fatalf("close controlling ICE session: %v", err)
	}
	if err := second.session.Close(); err != nil {
		t.Fatalf("close controlled ICE session: %v", err)
	}
	// Closing Pion's mux closes only the logical endpoint, not the dispatcher-
	// owned socket or the PRNL STUN service.
	if _, _, err := first.service.Probe(ctx, 0, second.raw.LocalAddr().(*net.UDPAddr)); err != nil {
		t.Fatalf("shared socket or PRNL service closed with ICE mux: %v", err)
	}
}

func TestICEChecklistFallsThroughFromFailedPredictionToNextCandidate(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	first, second := newICEPair(t)
	firstParams, err := first.session.Gather(ctx)
	if err != nil {
		t.Fatal(err)
	}
	secondParams, err := second.session.Gather(ctx)
	if err != nil {
		t.Fatal(err)
	}
	firstRole, err := resolveRole(firstParams, secondParams)
	if err != nil {
		t.Fatal(err)
	}
	controlledParams := &secondParams
	controlledPeer := second
	if firstRole == RoleControlled {
		controlledParams = &firstParams
		controlledPeer = first
	}
	if len(controlledParams.Candidates) == 0 {
		t.Fatal("controlled peer gathered no candidate")
	}
	reserved, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	dead := *reserved.LocalAddr().(*net.UDPAddr)
	if err := reserved.Close(); err != nil {
		t.Fatal(err)
	}
	firstPrediction := candidateWithPriorityAndFoundation(t, rewriteCandidateAddress(t, controlledParams.Candidates[0], &dead), 1000, "dead0")
	secondPrediction := candidateWithPriorityAndFoundation(t, controlledParams.Candidates[0], 999, "live1")
	firstCandidate, err := ice.UnmarshalCandidate(firstPrediction)
	if err != nil {
		t.Fatal(err)
	}
	secondCandidate, err := ice.UnmarshalCandidate(secondPrediction)
	if err != nil {
		t.Fatal(err)
	}
	if firstCandidate.Foundation() == secondCandidate.Foundation() {
		t.Fatal("different predicted endpoints must use distinct ICE foundations so one failed pair cannot suppress the next")
	}
	controlledParams.Candidates = []string{firstPrediction, secondPrediction}
	if firstParams.UsernameFragment == secondParams.UsernameFragment {
		t.Fatal("test ICE credentials unexpectedly collided")
	}
	type outcome struct {
		result *Result
		err    error
	}
	left, right := make(chan outcome, 1), make(chan outcome, 1)
	go func() {
		value, connectErr := first.session.Connect(ctx, secondParams)
		left <- outcome{result: value, err: connectErr}
	}()
	go func() {
		value, connectErr := second.session.Connect(ctx, firstParams)
		right <- outcome{result: value, err: connectErr}
	}()
	firstResult, secondResult := <-left, <-right
	if firstResult.err != nil || secondResult.err != nil {
		t.Fatalf("ICE did not fall through to the usable candidate: first=%v second=%v", firstResult.err, secondResult.err)
	}
	winner := firstResult.result
	if firstRole == RoleControlled {
		winner = secondResult.result
	}
	selected, err := ice.UnmarshalCandidate(winner.Pair.Remote)
	if err != nil || selected == nil || selected.Port() != controlledPeer.raw.LocalAddr().(*net.UDPAddr).Port {
		t.Fatalf("ICE did not nominate the second, reachable prediction: pair=%+v err=%v", winner.Pair, err)
	}
}

func TestProductionPredictionPortfolioFallsThroughWithinOneICEChecklist(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	first, second := newICEPair(t)
	firstParams, err := first.session.Gather(ctx)
	if err != nil {
		t.Fatal(err)
	}
	secondParams, err := second.session.Gather(ctx)
	if err != nil {
		t.Fatal(err)
	}
	firstRole, err := resolveRole(firstParams, secondParams)
	if err != nil {
		t.Fatal(err)
	}
	controlledParams := &secondParams
	controlledPeer := second
	if firstRole == RoleControlled {
		controlledParams = &firstParams
		controlledPeer = first
	}
	targetPort := uint16(controlledPeer.raw.LocalAddr().(*net.UDPAddr).Port)
	if targetPort < 1100 {
		t.Fatalf("unexpectedly low test UDP port %d", targetPort)
	}
	dead, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: int(targetPort - 1)})
	if err != nil {
		t.Fatalf("reserve the first predicted endpoint as an intentionally silent local socket: %v", err)
	}
	defer dead.Close()

	// The last four observations form a unit-step sequence, while the earlier
	// allocations make the independently eligible EVM offset land on the live
	// controlled socket. This is a bounded test fixture, not production NAT data.
	ports := []uint16{targetPort - 17, targetPort - 14, targetPort - 11, targetPort - 8,
		targetPort - 5, targetPort - 4, targetPort - 3, targetPort - 2}
	now := time.Now()
	observations := make([]natprediction.MappingObservation, 0, len(ports))
	for index, port := range ports {
		observations = append(observations, natprediction.MappingObservation{
			Destination: netip.AddrPortFrom(netip.MustParseAddr("1.1.1.1"), uint16(3478+index)),
			Mapped:      netip.AddrPortFrom(netip.MustParseAddr("127.0.0.1"), port),
			At:          now.Add(-time.Duration(len(ports)-1-index) * 100 * time.Millisecond),
		})
	}
	predictions := natprediction.ProductionPortfolio().SelectCandidates(observations, now, natprediction.MaxPortfolioCandidateBudget)
	if len(predictions) < 2 || predictions[0].Model != "n_plus_1" || predictions[0].Endpoint.Port() != targetPort-1 ||
		predictions[1].Model != "evm" || predictions[1].Endpoint.Port() != targetPort {
		t.Fatalf("production portfolio did not provide the intended bounded fallthrough order: %+v", predictions)
	}

	controlledParams.Candidates = make([]string, 0, len(predictions))
	for index, prediction := range predictions {
		candidate, candidateErr := ice.NewCandidateServerReflexive(&ice.CandidateServerReflexiveConfig{
			Network: "udp4", Address: prediction.Endpoint.Addr().String(), Port: int(prediction.Endpoint.Port()), Component: 1,
			Priority: uint32(natprediction.MaxPortfolioCandidateBudget + 1 - index), Foundation: fmt.Sprintf("portfolio%d", index),
			RelAddr: "127.0.0.1", RelPort: int(targetPort),
		})
		if candidateErr != nil {
			t.Fatalf("convert production %s hypothesis to a bounded ICE candidate: %v", prediction.Model, candidateErr)
		}
		controlledParams.Candidates = append(controlledParams.Candidates, candidate.Marshal())
	}
	firstResult := make(chan struct {
		result *Result
		err    error
	}, 1)
	secondResult := make(chan struct {
		result *Result
		err    error
	}, 1)
	go func() {
		result, connectErr := first.session.Connect(ctx, secondParams)
		firstResult <- struct {
			result *Result
			err    error
		}{result: result, err: connectErr}
	}()
	go func() {
		result, connectErr := second.session.Connect(ctx, firstParams)
		secondResult <- struct {
			result *Result
			err    error
		}{result: result, err: connectErr}
	}()
	left, right := <-firstResult, <-secondResult
	if left.err != nil || right.err != nil {
		t.Fatalf("ICE did not continue from the failed N+1 prediction to EVM: first=%v second=%v", left.err, right.err)
	}
	controllingResult := left.result
	if firstRole == RoleControlled {
		controllingResult = right.result
	}
	selected, err := ice.UnmarshalCandidate(controllingResult.Pair.Remote)
	if err != nil || selected == nil || selected.Port() != int(targetPort) || selected.Address() != "127.0.0.1" {
		t.Fatalf("ICE did not nominate the next applicable production prediction: pair=%+v candidate=%+v err=%v", left.result.Pair, selected, err)
	}
}

func TestSharedSocketICEResolvesEqualRolePreferences(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	first, second := newICEPair(t)
	firstParams, err := first.session.Gather(ctx)
	if err != nil {
		t.Fatal(err)
	}
	secondParams, err := second.session.Gather(ctx)
	if err != nil {
		t.Fatal(err)
	}
	type connectResult struct {
		result *Result
		err    error
	}
	connect := func(session *Session, remote Parameters) <-chan connectResult {
		result := make(chan connectResult, 1)
		go func() {
			value, err := session.Connect(ctx, remote)
			result <- connectResult{result: value, err: err}
		}()
		return result
	}
	left, right := connect(first.session, secondParams), connect(second.session, firstParams)
	leftResult, rightResult := <-left, <-right
	if leftResult.err != nil || rightResult.err != nil {
		t.Fatalf("equal preferred roles did not connect: first=%v second=%v", leftResult.err, rightResult.err)
	}
	if leftResult.result.Role == rightResult.result.Role {
		t.Fatalf("role resolver returned the same role at both peers: %v", leftResult.result.Role)
	}
}

func TestICERejectsInvalidRemoteCandidatesAndCredentials(t *testing.T) {
	invalidCases := []struct {
		name   string
		remote Parameters
	}{
		{name: "missing password", remote: Parameters{UsernameFragment: "remoteUfrag", Role: RoleControlled, Candidates: []string{"candidate:1 1 udp 100 127.0.0.1 4000 typ host"}}},
		{name: "too many candidates", remote: Parameters{UsernameFragment: "remoteUfrag", Password: "0123456789abcdef", Role: RoleControlled, Candidates: makeCandidates(maxCandidates + 1)}},
		{name: "malformed candidate", remote: Parameters{UsernameFragment: "remoteUfrag", Password: "0123456789abcdef", Role: RoleControlled, Candidates: []string{"invalid"}}},
		{name: "TCP candidate", remote: Parameters{UsernameFragment: "remoteUfrag", Password: "0123456789abcdef", Role: RoleControlled, Candidates: []string{"candidate:1 1 tcp 100 127.0.0.1 4000 typ host"}}},
	}
	for _, test := range invalidCases {
		t.Run(test.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			first, _ := newICEPair(t)
			if _, err := first.session.Gather(ctx); err != nil {
				t.Fatal(err)
			}
			if _, err := first.session.Connect(ctx, test.remote); err == nil {
				t.Fatal("invalid ICE remote parameters were accepted")
			}
		})
	}
}

func TestICERequiresAndAppliesPRNLRemoteCandidatePolicy(t *testing.T) {
	first, second := newICEPair(t)
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	_, err := first.session.Gather(ctx)
	if err != nil {
		t.Fatal(err)
	}
	secondParams, err := second.session.Gather(ctx)
	if err != nil {
		t.Fatal(err)
	}
	first.session.remoteCandidatePolicy = func(ice.Candidate) error {
		return errors.New("candidate is not policy-approved")
	}
	if _, err := first.session.Connect(ctx, secondParams); err == nil || !strings.Contains(err.Error(), "PRNL policy") {
		t.Fatalf("unapproved peer candidate was not rejected by the required PRNL policy: %v", err)
	}
	if second.service.DispatcherStats().ICERouted != 0 {
		t.Fatalf("candidate policy rejection emitted ICE checks: %+v", second.service.DispatcherStats())
	}
}

func TestICEConnectAndCloseConcurrent(t *testing.T) {
	first, second := newICEPair(t)
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	_, err := first.session.Gather(ctx)
	if err != nil {
		t.Fatal(err)
	}
	secondParams, err := second.session.Gather(ctx)
	if err != nil {
		t.Fatal(err)
	}
	start := make(chan struct{})
	connectDone := make(chan error, 1)
	closeDone := make(chan error, 1)
	go func() {
		<-start
		_, connectErr := first.session.Connect(ctx, secondParams)
		connectDone <- connectErr
	}()
	go func() {
		<-start
		closeDone <- first.session.Close()
	}()
	close(start)
	<-connectDone
	if err := <-closeDone; err != nil {
		t.Fatal(err)
	}
}

func TestSharedSocketICELearnsPeerReflexiveCandidateAndTriggeredCheck(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	first, second := newICEPair(t)
	firstParams, err := first.session.Gather(ctx)
	if err != nil {
		t.Fatal(err)
	}
	secondParams, err := second.session.Gather(ctx)
	if err != nil {
		t.Fatal(err)
	}
	relay, err := newUDPPacketRelay(first.raw.LocalAddr().(*net.UDPAddr), second.raw.LocalAddr().(*net.UDPAddr))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = relay.Close() })
	firstRole, err := resolveRole(firstParams, secondParams)
	if err != nil {
		t.Fatal(err)
	}
	if firstRole == RoleControlling {
		secondParams.Candidates = []string{rewriteCandidateAddress(t, secondParams.Candidates[0], relay.LocalAddr().(*net.UDPAddr))}
	} else {
		firstParams.Candidates = []string{rewriteCandidateAddress(t, firstParams.Candidates[0], relay.LocalAddr().(*net.UDPAddr))}
	}
	type outcome struct {
		result *Result
		err    error
	}
	firstResult, secondResult := make(chan outcome, 1), make(chan outcome, 1)
	go func() {
		result, connectErr := first.session.Connect(ctx, secondParams)
		firstResult <- outcome{result: result, err: connectErr}
	}()
	go func() {
		result, connectErr := second.session.Connect(ctx, firstParams)
		secondResult <- outcome{result: result, err: connectErr}
	}()
	left, right := <-firstResult, <-secondResult
	if left.err != nil || right.err != nil {
		t.Fatalf("ICE failed through the source-rewriting fixture: first=%v second=%v", left.err, right.err)
	}
	if left.result.Pair.RemoteType != ice.CandidateTypePeerReflexive &&
		right.result.Pair.RemoteType != ice.CandidateTypePeerReflexive {
		t.Fatalf("selected pairs did not expose peer-reflexive learning: first=%v second=%v",
			left.result.Pair.RemoteType, right.result.Pair.RemoteType)
	}
	if first.count.requestCount() == 0 || second.count.requestCount() == 0 {
		t.Fatalf("both peers did not send connectivity checks after inbound checks: first=%d second=%d",
			first.count.requestCount(), second.count.requestCount())
	}
	if relay.forwarded() == 0 {
		t.Fatal("the nominated path did not traverse the packet-level source-rewriting fixture")
	}
}

func TestSharedSocketICECancellationReleasesSession(t *testing.T) {
	parent, cancel := context.WithCancel(context.Background())
	raw, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	service, err := stunservice.NewForGeneration(context.Background(), []net.PacketConn{raw}, stunservice.ModeEnabled, 11)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = service.Close() })
	if _, err := New(parent, Config{Service: service, Socket: 0, NetworkGeneration: 11, Role: RoleControlling}); err == nil {
		t.Fatal("ICE session opened without an explicit PRNL candidate policy")
	}
	session, err := New(parent, Config{Service: service, Socket: 0, NetworkGeneration: 11, Role: RoleControlling,
		ValidateRemoteCandidate: func(ice.Candidate) error { return nil }})
	if err != nil {
		t.Fatal(err)
	}
	ufrag := session.local.UsernameFragment
	cancel()
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		reopened, openErr := service.OpenICESession(context.Background(), 0, 11, ufrag)
		if openErr == nil {
			_ = reopened.Close()
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("cancelled ICE session did not release dispatcher username reservation")
}

func TestSharedSocketICEGenerationChangeClosesAgentAndReleasesEndpoint(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	first, _ := newICEPair(t)
	if _, err := first.session.Gather(ctx); err != nil {
		t.Fatal(err)
	}
	oldUfrag := first.session.local.UsernameFragment
	first.service.SetNetworkGeneration(12)
	select {
	case <-first.session.Done():
	case <-time.After(time.Second):
		t.Fatal("network generation change did not close the ICE agent")
	}
	if _, err := first.service.OpenICESession(ctx, 0, 11, oldUfrag); err == nil {
		t.Fatal("stale generation was allowed to open a new ICE endpoint")
	}
	newSession, err := New(ctx, Config{Service: first.service, Socket: 0, NetworkGeneration: 12, Role: RoleControlling,
		ValidateRemoteCandidate: func(ice.Candidate) error { return nil }})
	if err != nil {
		t.Fatalf("new generation could not start a fresh ICE session: %v", err)
	}
	if err := newSession.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestICEBindingAuthenticationRejectsWrongPassword(t *testing.T) {
	first, second := newICEPair(t)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	firstParams, err := first.session.Gather(ctx)
	if err != nil {
		t.Fatal(err)
	}
	secondParams, err := second.session.Gather(ctx)
	if err != nil {
		t.Fatal(err)
	}
	controlling, roleErr := resolveRole(firstParams, secondParams)
	if roleErr != nil {
		t.Fatal(roleErr)
	}
	if controlling == RoleControlling {
		secondParams.Password = "incorrectpassword0123456789"
	} else {
		firstParams.Password = "incorrectpassword0123456789"
	}
	type outcome struct{ err error }
	firstResult, secondResult := make(chan outcome, 1), make(chan outcome, 1)
	go func() {
		_, err := first.session.Connect(ctx, secondParams)
		firstResult <- outcome{err: err}
	}()
	go func() {
		_, err := second.session.Connect(ctx, firstParams)
		secondResult <- outcome{err: err}
	}()
	for _, result := range []<-chan outcome{firstResult, secondResult} {
		select {
		case value := <-result:
			if value.err == nil {
				t.Fatal("ICE accepted a peer using an incorrect MESSAGE-INTEGRITY password")
			}
		case <-time.After(3 * time.Second):
			t.Fatal("ICE checks did not terminate under the bounded test deadline")
		}
	}
}

func TestICEPolicyRejectsRelayAndNonUDPSTUN(t *testing.T) {
	relay, err := ice.NewCandidateRelay(&ice.CandidateRelayConfig{Network: "udp", Address: "127.0.0.1", Port: 4000, Component: ice.ComponentRTP, RelAddr: "127.0.0.1", RelPort: 3000})
	if err == nil {
		if err := validateCandidate(relay); err == nil {
			t.Fatal("ICE Relay candidate was accepted in NAT.6.2")
		}
	}
	for _, uri := range []string{"turn:observer.test:3478", "stuns:observer.test:5349"} {
		if _, err := validateSTUNServers([]string{uri}); err == nil {
			t.Fatalf("unsupported STUN/TURN URI was accepted: %s", uri)
		}
	}
}

func TestICECredentialsMeetPionMinimums(t *testing.T) {
	ufrag, password, err := newCredentials()
	if err != nil {
		t.Fatal(err)
	}
	if len(ufrag)*8 < 24 || len(password)*8 < 128 {
		t.Fatalf("generated credentials do not meet Pion's RFC minimums: ufrag length=%d password length=%d", len(ufrag), len(password))
	}
}

type iceTestPeer struct {
	raw     *net.UDPConn
	count   *countPacketConn
	service *stunservice.Service
	session *Session
}

func newICEPair(t *testing.T) (iceTestPeer, iceTestPeer) {
	t.Helper()
	newPeer := func() iceTestPeer {
		t.Helper()
		raw, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
		if err != nil {
			t.Fatal(err)
		}
		count := &countPacketConn{conn: raw}
		service, err := stunservice.NewForGeneration(context.Background(), []net.PacketConn{count}, stunservice.ModeEnabled, 11)
		if err != nil {
			_ = raw.Close()
			t.Fatal(err)
		}
		session, err := New(context.Background(), Config{Service: service, Socket: 0, NetworkGeneration: 11,
			Role: RoleControlling, includeLoopback: true,
			ValidateRemoteCandidate: func(ice.Candidate) error { return nil }})
		if err != nil {
			_ = service.Close()
			t.Fatal(err)
		}
		peer := iceTestPeer{raw: raw, count: count, service: service, session: session}
		t.Cleanup(func() {
			_ = session.Close()
			_ = service.Close()
		})
		return peer
	}
	return newPeer(), newPeer()
}

type countPacketConn struct {
	mu       sync.Mutex
	requests int
	conn     net.PacketConn
}

func (c *countPacketConn) requestCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.requests
}

type udpPacketRelay struct {
	conn       *net.UDPConn
	first      *net.UDPAddr
	second     *net.UDPAddr
	done       chan struct{}
	close      sync.Once
	mu         sync.Mutex
	forwardedN int
}

func newUDPPacketRelay(first, second *net.UDPAddr) (*udpPacketRelay, error) {
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		return nil, err
	}
	relay := &udpPacketRelay{conn: conn, first: first, second: second, done: make(chan struct{})}
	go relay.readLoop()
	return relay, nil
}

func (r *udpPacketRelay) readLoop() {
	defer close(r.done)
	buffer := make([]byte, 1500)
	for {
		n, source, err := r.conn.ReadFromUDP(buffer)
		if err != nil {
			return
		}
		var destination *net.UDPAddr
		switch {
		case sameAddr(source, r.first):
			destination = r.second
		case sameAddr(source, r.second):
			destination = r.first
		default:
			continue
		}
		if _, err := r.conn.WriteToUDP(append([]byte(nil), buffer[:n]...), destination); err == nil {
			r.mu.Lock()
			r.forwardedN++
			r.mu.Unlock()
		}
	}
}

func (r *udpPacketRelay) LocalAddr() net.Addr { return r.conn.LocalAddr() }

func (r *udpPacketRelay) forwarded() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.forwardedN
}

func (r *udpPacketRelay) Close() error {
	var closeErr error
	r.close.Do(func() {
		closeErr = r.conn.Close()
		<-r.done
	})
	return closeErr
}

func rewriteCandidateAddress(t *testing.T, candidate string, address *net.UDPAddr) string {
	t.Helper()
	fields := strings.Fields(candidate)
	if len(fields) < 8 {
		t.Fatalf("Pion candidate has an unexpected format: %q", candidate)
	}
	fields[4] = address.IP.String()
	fields[5] = fmt.Sprint(address.Port)
	return strings.Join(fields, " ")
}

func candidateWithPriorityAndFoundation(t *testing.T, candidate string, priority uint32, foundation string) string {
	t.Helper()
	fields := strings.Fields(candidate)
	if len(fields) < 8 {
		t.Fatalf("Pion candidate has an unexpected format: %q", candidate)
	}
	if foundation == "" || strings.ContainsAny(foundation, " \t\r\n") {
		t.Fatal("candidate foundation must be a non-empty token")
	}
	fields[0] = "candidate:" + foundation
	fields[3] = fmt.Sprint(priority)
	return strings.Join(fields, " ")
}

func (c *countPacketConn) ReadFrom(p []byte) (int, net.Addr, error) { return c.conn.ReadFrom(p) }
func (c *countPacketConn) WriteTo(p []byte, addr net.Addr) (int, error) {
	message := stun.New()
	if stun.Decode(p, message) == nil && message.Type == stun.BindingRequest && message.Contains(stun.AttrUsername) {
		c.mu.Lock()
		c.requests++
		c.mu.Unlock()
	}
	return c.conn.WriteTo(p, addr)
}
func (c *countPacketConn) Close() error                       { return c.conn.Close() }
func (c *countPacketConn) LocalAddr() net.Addr                { return c.conn.LocalAddr() }
func (c *countPacketConn) SetDeadline(t time.Time) error      { return c.conn.SetDeadline(t) }
func (c *countPacketConn) SetReadDeadline(t time.Time) error  { return c.conn.SetReadDeadline(t) }
func (c *countPacketConn) SetWriteDeadline(t time.Time) error { return c.conn.SetWriteDeadline(t) }

func controllingRole(local, remote Parameters) Role {
	role, _ := resolveRole(local, remote)
	return role
}

func makeCandidates(count int) []string {
	result := make([]string, count)
	for i := range result {
		result[i] = fmt.Sprintf("candidate:%d 1 udp 100 127.0.0.1 %d typ host", i+1, 4000+i)
	}
	return result
}

func waitUntil(ctx context.Context, predicate func() bool) error {
	ticker := time.NewTicker(time.Millisecond)
	defer ticker.Stop()
	for {
		if predicate() {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}

func sameAddr(first, second net.Addr) bool {
	left, leftOK := first.(*net.UDPAddr)
	right, rightOK := second.(*net.UDPAddr)
	return leftOK && rightOK && left.Port == right.Port && left.IP.Equal(right.IP)
}
