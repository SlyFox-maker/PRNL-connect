package coordination

import (
	"context"
	"errors"
	"net/netip"
	"strings"
	"sync"
	"testing"
	"time"

	libp2p "github.com/libp2p/go-libp2p"
	"github.com/libp2p/go-libp2p/core/crypto"
	"github.com/libp2p/go-libp2p/core/host"
	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peer"
	ma "github.com/multiformats/go-multiaddr"
)

func TestCandidateValidationAndLocalExpiry(t *testing.T) {
	key, _, err := crypto.GenerateEd25519Key(nil)
	if err != nil {
		t.Fatal(err)
	}
	id, err := peer.IDFromPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	address, _ := ma.NewMultiaddr("/ip4/127.0.0.1/udp/43001/quic-v1")
	candidate, err := AddressCandidate(id, address, SourceLocal, 50, "socket-1", 1, true)
	if err != nil {
		t.Fatal(err)
	}
	if err := ValidateCandidate(candidate, id, true); err != nil {
		t.Fatal(err)
	}
	if err := ValidateCandidate(candidate, id, false); err == nil {
		t.Fatal("private candidate was accepted outside diagnostic mode")
	}
	manager := NewCandidateManager()
	now := time.Now()
	if err := manager.Replace(id, []Candidate{candidate}, now, true); err != nil {
		t.Fatal(err)
	}
	if got := manager.ForPeer(id, now.Add(time.Second)); len(got) != 1 {
		t.Fatalf("candidate missing before expiry: %d", len(got))
	}
	if got := manager.ForPeer(id, now.Add(3*time.Minute)); len(got) != 0 {
		t.Fatalf("expired candidate remained available: %d", len(got))
	}
	wrong, _, _ := crypto.GenerateEd25519Key(nil)
	wrongID, _ := peer.IDFromPrivateKey(wrong)
	if err := ValidateCandidate(candidate, wrongID, true); err == nil {
		t.Fatal("candidate with mismatched Peer ID was accepted")
	}
}

func TestIPv6CandidatePolicyClassifiesSpecialAndLocalAddresses(t *testing.T) {
	key, _, err := crypto.GenerateEd25519Key(nil)
	if err != nil {
		t.Fatal(err)
	}
	id, err := peer.IDFromPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	makeCandidate := func(raw string, source CandidateSource, policy CandidatePolicy) error {
		_, err := AddressCandidateWithPolicy(id, ma.StringCast(raw), source, 50, "socket-v6", 1, policy)
		return err
	}
	for _, raw := range []string{
		"/ip6/2001:db8::20/udp/42001",       // documentation prefix
		"/ip6/fe80::20/udp/42001",           // link-local has interface scope and no zone here
		"/ip6/ff02::1/udp/42001",            // multicast
		"/ip6/::ffff:8.8.8.8/udp/42001",     // IPv4-mapped
		"/ip6/fd12:3456:789a::20/udp/42001", // ULA without a matching local prefix
		"/ip6/2001:2::20/udp/42001",         // benchmarking special-use range
		"/ip6/3fff::20/udp/42001",           // current documentation prefix
		"/ip6/2002::20/udp/42001",           // legacy 6to4 transition range
	} {
		if err := makeCandidate(raw, SourceObserved, CandidatePolicy{AllowLoopback: true}); err == nil {
			t.Errorf("inadmissible IPv6 candidate %s was accepted", raw)
		}
	}
	if err := makeCandidate("/ip6/2606:4700:4700::1111/udp/42001", SourceObserved, CandidatePolicy{}); err != nil {
		t.Fatalf("public IPv6 candidate rejected: %v", err)
	}
	localPolicy := CandidatePolicy{AllowedLocalIPv6Ranges: []netip.Prefix{netip.MustParsePrefix("fd12:3456:789a::/64")}}
	if err := makeCandidate("/ip6/fd12:3456:789a::21/udp/42001", SourceLocal, localPolicy); err != nil {
		t.Fatalf("same-LAN ULA candidate rejected: %v", err)
	}
	if err := makeCandidate("/ip6/fd12:3456:789a::21/udp/42001", SourceSTUN, localPolicy); err == nil {
		t.Fatal("STUN observation incorrectly gained local-prefix authorization")
	}
	if err := makeCandidate("/ip6/2001:db8::20/udp/42001", SourceObserved, localPolicy); err == nil {
		t.Fatal("diagnostic loopback allowance bypassed special-range checks")
	}
}

func TestDiagnosticCandidatePolicyIsLoopbackOnlyUnlessSTUNDiagnostic(t *testing.T) {
	key, _, err := crypto.GenerateEd25519Key(nil)
	if err != nil {
		t.Fatal(err)
	}
	id, err := peer.IDFromPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	loopback, err := AddressCandidateWithPolicy(id, ma.StringCast("/ip4/127.0.0.1/udp/42001"), SourceLocal, 50, "loopback", 1, CandidatePolicy{AllowLoopback: true})
	if err != nil {
		t.Fatalf("relay diagnostic should allow loopback: %v", err)
	}
	if err := ValidateCandidateWithPolicy(loopback, id, CandidatePolicy{}); err == nil || !strings.Contains(err.Error(), "loopback candidate rejected") {
		t.Fatalf("production policy should reject loopback with a clear reason, got %v", err)
	}
	_, err = AddressCandidateWithPolicy(id, ma.StringCast("/ip4/192.168.1.4/udp/42001"), SourceLocal, 50, "private", 1, CandidatePolicy{AllowLoopback: true})
	if err == nil {
		t.Fatal("relay diagnostic unexpectedly allowed a private LAN candidate")
	}
	if _, err := AddressCandidateWithPolicy(id, ma.StringCast("/ip4/192.168.1.4/udp/42001"), SourceLocal, 50, "private", 1, CandidatePolicy{AllowPrivate: true}); err != nil {
		t.Fatalf("explicit STUN diagnostic should allow a private candidate: %v", err)
	}
}

func TestNoCandidateFailureIsReportedAsRejectedRequest(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	newHost := func() host.Host {
		t.Helper()
		h, err := libp2p.New(libp2p.ListenAddrStrings("/ip4/127.0.0.1/udp/0/quic-v1"))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = h.Close() })
		return h
	}
	requester, coordinator := newHost(), newHost()
	if err := requester.Connect(ctx, peer.AddrInfo{ID: coordinator.ID(), Addrs: coordinator.Addrs()}); err != nil {
		t.Fatal(err)
	}
	manager := NewCandidateManager()
	manager.SetDiagnostics(requester.ID(), 0, 1, []string{"loopback candidate rejected; enable -relay-diagnostic for an explicit loopback test"}, time.Now())
	service, err := NewService(ctx, requester, requester.Peerstore().PrivKey(requester.ID()), manager, false, func(context.Context, peer.ID) []Candidate { return nil }, func(context.Context, peer.ID, []Candidate) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = service.Close() })
	targetKey, _, err := crypto.GenerateEd25519Key(nil)
	if err != nil {
		t.Fatal(err)
	}
	target, err := peer.IDFromPrivateKey(targetKey)
	if err != nil {
		t.Fatal(err)
	}
	_, err = service.Coordinate(ctx, target, []peer.ID{coordinator.ID()})
	if err == nil || !strings.Contains(err.Error(), "loopback candidate rejected") {
		t.Fatalf("missing candidate diagnostic: %v", err)
	}
	stats := service.Stats()
	if stats.RejectedRequests != 1 || stats.FailedSessions != 0 || stats.Candidates.Rejected != 1 {
		t.Fatalf("request rejection was not distinguished from session failure: %+v", stats)
	}
	select {
	case event := <-service.Events():
		if event.Kind != "coordination-rejected" {
			t.Fatalf("event kind %q, want coordination-rejected", event.Kind)
		}
	case <-time.After(time.Second):
		t.Fatal("request rejection event was not emitted")
	}
}

func TestCoordinationMessageBoundsAndValidation(t *testing.T) {
	if _, err := readMessage(strings.NewReader(strings.Repeat("x", MaxMessageSize+1))); err == nil {
		t.Fatal("oversized message accepted")
	}
	if _, err := readMessage(strings.NewReader(`{"type":"coordinate","session_id":"abcd","unknown":true}`)); err == nil {
		t.Fatal("unknown JSON field accepted")
	}
	if _, err := readMessage(strings.NewReader(`{} {}`)); err == nil {
		t.Fatal("trailing JSON accepted")
	}
	var output strings.Builder
	if err := writeMessage(&output, wireMessage{Type: "ok"}); err != nil {
		t.Fatal(err)
	}
	if _, err := readMessage(strings.NewReader(output.String())); err != nil {
		t.Fatal(err)
	}
}

func TestThreePeersCoordinateDirectQUIC(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	makePeer := func() host.Host {
		t.Helper()
		h, err := libp2p.New(libp2p.ListenAddrStrings("/ip4/127.0.0.1/udp/0/quic-v1"))
		if err != nil {
			t.Fatal(err)
		}
		return h
	}
	a, b, c, d := makePeer(), makePeer(), makePeer(), makePeer()
	defer a.Close()
	defer b.Close()
	defer c.Close()
	defer d.Close()
	connect := func(from, to host.Host) {
		t.Helper()
		if err := from.Connect(ctx, peer.AddrInfo{ID: to.ID(), Addrs: to.Addrs()}); err != nil {
			t.Fatal(err)
		}
	}
	connect(a, c)
	connect(b, c)
	connect(a, d) // D is reachable to A but has no path to B.
	newService := func(h host.Host) *Service {
		t.Helper()
		key := h.Peerstore().PrivKey(h.ID())
		manager := NewCandidateManager()
		provide := func(_ context.Context, _ peer.ID) []Candidate {
			var result []Candidate
			for _, addr := range h.Network().ListenAddresses() {
				base := addr.Decapsulate(ma.StringCast("/quic-v1"))
				candidate, err := AddressCandidate(h.ID(), base, SourceLocal, 50, "test-socket", 1, true)
				if err == nil {
					result = append(result, candidate)
				}
			}
			return result
		}
		dial := func(dialCtx context.Context, id peer.ID, candidates []Candidate) error {
			var addrs []ma.Multiaddr
			for _, candidate := range candidates {
				full, err := ma.NewMultiaddr(candidate.Address)
				if err != nil {
					continue
				}
				info, err := peer.AddrInfoFromP2pAddr(full)
				if err == nil && info.ID == id {
					addrs = append(addrs, info.Addrs...)
				}
			}
			if len(addrs) == 0 {
				return errors.New("no candidates")
			}
			dialCtx = network.WithForceDirectDial(dialCtx, "test coordination")
			dialCtx = network.WithSimultaneousConnect(dialCtx, h.ID().String() < id.String(), "test coordination")
			return h.Connect(dialCtx, peer.AddrInfo{ID: id, Addrs: addrs})
		}
		svc, err := NewService(ctx, h, key, manager, true, provide, dial)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = svc.Close() })
		return svc
	}
	serviceA, serviceB, serviceC, serviceD := newService(a), newService(b), newService(c), newService(d)
	_ = serviceB
	_ = serviceC
	_ = serviceD
	if a.Network().Connectedness(b.ID()) != network.NotConnected || b.Network().Connectedness(a.ID()) != network.NotConnected {
		t.Fatal("endpoints were connected before coordination")
	}
	session, err := serviceA.Coordinate(ctx, b.ID(), []peer.ID{d.ID(), c.ID()})
	if err != nil {
		t.Fatalf("coordinate peers: %v", err)
	}
	if session.State != StateConnected {
		t.Fatalf("session state %q", session.State)
	}
	if a.Network().Connectedness(b.ID()) != network.Connected || b.Network().Connectedness(a.ID()) != network.Connected {
		t.Fatal("coordination did not establish a direct connection")
	}
	if len(serviceA.Snapshot()) == 0 {
		t.Fatal("completed session was not retained for diagnostics")
	}
}

func TestConcurrentSessionsDeduplicateTarget(t *testing.T) {
	h, err := libp2p.New(libp2p.NoListenAddrs)
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	key := h.Peerstore().PrivKey(h.ID())
	svc, err := NewService(context.Background(), h, key, NewCandidateManager(), true, func(context.Context, peer.ID) []Candidate { return nil }, func(context.Context, peer.ID, []Candidate) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	key2, _, err := crypto.GenerateEd25519Key(nil)
	if err != nil {
		t.Fatal(err)
	}
	target, err := peer.IDFromPrivateKey(key2)
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	var mu sync.Mutex
	accepted := 0
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			id, err := newSessionID()
			if err != nil {
				t.Error(err)
				return
			}
			now := time.Now()
			err = svc.insert(Session{ID: id, Peer: target.String(), State: StatePending, StartedAt: now, UpdatedAt: now, ExpiresAt: now.Add(sessionTTL)}, target)
			if err == nil {
				mu.Lock()
				accepted++
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	if accepted != 1 {
		t.Fatalf("accepted %d simultaneous sessions for one peer, want 1", accepted)
	}
}

func TestCancelSessionCancelsItsContext(t *testing.T) {
	h, err := libp2p.New(libp2p.NoListenAddrs)
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	service, err := NewService(context.Background(), h, h.Peerstore().PrivKey(h.ID()), NewCandidateManager(), true, func(context.Context, peer.ID) []Candidate { return nil }, func(context.Context, peer.ID, []Candidate) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	defer service.Close()
	targetKey, _, err := crypto.GenerateEd25519Key(nil)
	if err != nil {
		t.Fatal(err)
	}
	target, err := peer.IDFromPrivateKey(targetKey)
	if err != nil {
		t.Fatal(err)
	}
	id, err := newSessionID()
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	if err := service.insert(Session{ID: id, Peer: target.String(), State: StatePending, StartedAt: now, UpdatedAt: now, ExpiresAt: now.Add(sessionTTL)}, target); err != nil {
		t.Fatal(err)
	}
	if !service.Cancel(id) {
		t.Fatal("active session was not cancelled")
	}
	entry, ok := service.lookup(id)
	if !ok || entry.view.State != StateCancelled || entry.ctx.Err() == nil {
		t.Fatal("cancellation did not update and cancel session state")
	}
	if service.Cancel(id) {
		t.Fatal("terminal session was cancelled a second time")
	}
}

func TestOfferSignatureBindsPeersAndSession(t *testing.T) {
	h, err := libp2p.New(libp2p.NoListenAddrs)
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	key := h.Peerstore().PrivKey(h.ID())
	targetKey, _, err := crypto.GenerateEd25519Key(nil)
	if err != nil {
		t.Fatal(err)
	}
	target, err := peer.IDFromPrivateKey(targetKey)
	if err != nil {
		t.Fatal(err)
	}
	address, _ := ma.NewMultiaddr("/ip4/127.0.0.1/udp/41000")
	candidate, err := AddressCandidate(h.ID(), address, SourceLocal, 50, "socket", 1, true)
	if err != nil {
		t.Fatal(err)
	}
	manager := NewCandidateManager()
	service, err := NewService(context.Background(), h, key, manager, true, func(context.Context, peer.ID) []Candidate { return []Candidate{candidate} }, func(context.Context, peer.ID, []Candidate) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	defer service.Close()
	session, err := newSessionID()
	if err != nil {
		t.Fatal(err)
	}
	offer, err := service.makeOffer(context.Background(), session, target)
	if err != nil {
		t.Fatal(err)
	}
	if err := service.verifyOffer(offer, h.ID(), target, session); err != nil {
		t.Fatalf("valid offer rejected: %v", err)
	}
	forged := offer
	forged.TargetID = h.ID().String()
	if err := service.verifyOffer(forged, h.ID(), target, session); err == nil {
		t.Fatal("offer with altered target accepted")
	}
	forged = offer
	forged.Candidates = append([]Candidate(nil), offer.Candidates...)
	forged.Candidates[0].Address = "/ip4/127.0.0.1/udp/41001/quic-v1/p2p/" + h.ID().String()
	if err := service.verifyOffer(forged, h.ID(), target, session); err == nil {
		t.Fatal("tampered signed candidate accepted")
	}
	if err := service.verifyOffer(offer, h.ID(), target, "another-session"); err == nil {
		t.Fatal("offer replayed into another session")
	}
}

func TestCandidateCollectionUsesCallerDeadline(t *testing.T) {
	h, err := libp2p.New(libp2p.NoListenAddrs)
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	calls := 0
	service, err := NewService(context.Background(), h, h.Peerstore().PrivKey(h.ID()), NewCandidateManager(), true, func(ctx context.Context, _ peer.ID) []Candidate { calls++; <-ctx.Done(); return nil }, func(context.Context, peer.ID, []Candidate) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	defer service.Close()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := service.makeOffer(ctx, strings.Repeat("a", 32), h.ID()); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled offer: %v", err)
	}
	if calls != 0 {
		t.Fatal("cancelled request queried observations")
	}
	ctx, cancel = context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if _, err := service.makeOffer(ctx, strings.Repeat("b", 32), h.ID()); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("collection exceeded caller deadline: %v", err)
	}
	if calls != 1 {
		t.Fatalf("candidate callback count=%d", calls)
	}
}
func TestIntroductionRequestsRemainRateBounded(t *testing.T) {
	h, err := libp2p.New(libp2p.NoListenAddrs)
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	s := &Service{rates: make(map[peer.ID]rateWindow), sessions: make(map[string]sessionEntry)}
	for i := 0; i < maxRequestRate; i++ {
		if err := s.allowRequest(h.ID(), wireMessage{Type: "offer-request", SessionID: strings.Repeat("a", 32)}); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.allowRequest(h.ID(), wireMessage{Type: "offer-request", SessionID: strings.Repeat("b", 32)}); err == nil {
		t.Fatal("introduction request limit was bypassed")
	}
}
