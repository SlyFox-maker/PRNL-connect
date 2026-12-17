package node

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	libp2pcrypto "github.com/libp2p/go-libp2p/core/crypto"
	"github.com/multiformats/go-multiaddr"
	"github.com/pion/stun/v3"
)

func TestExternalSTUNProviderOrderAndRussianHardDeny(t *testing.T) {
	base := externalSTUNProviders(ExternalSTUNPolicy{AllowRussian: true, CustomServers: []string{
		"custom.example:3478", "stun1.l.google.com:19302", "stun.nextcloud.com:443",
		"stun.rtc.yandex.net:3478", "ru@custom.ru:3478",
	}})
	want := []string{
		"stun.cloudflare.com:3478", "stun.l.google.com:19302", "stunserver2025.stunprotocol.org:3478",
		"eu-stun.xcally.com:15349", "us-stun.xcally.com:15349", "sg-stun.xcally.com:15349",
		"stun.flashdance.cx:3478", "global.stun.twilio.com:3478", "stun.nextcloud.com:3478",
		"stun.telnyx.com:3478", "stun.freeswitch.org:3478", "stun.sip.us:3478",
		"custom.example:3478", "stun.nextcloud.com:443",
		"stun.sipnet.net:3478", "stun.rtc.yandex.net:3478", "custom.ru:3478",
	}
	if len(base) != len(want) {
		t.Fatalf("unexpected default/custom provider order: %+v", base)
	}
	for i, provider := range base {
		if provider.address != want[i] {
			t.Fatalf("provider[%d] = %+v, want %q: %+v", i, provider, want[i], base)
		}
		if i >= 14 && !provider.russian {
			t.Fatalf("Russian provider was not classified/placed last: %+v", provider)
		}
	}
	disabledByDefault := externalSTUNProviders(ExternalSTUNPolicy{CustomServers: []string{"stun.sipnet.net:3478", "stun.rtc.yandex.net:3478"}})
	if len(disabledByDefault) != 12 {
		t.Fatalf("known Russian providers were not excluded by default: %+v", disabledByDefault)
	}
	allowed := externalSTUNProviders(ExternalSTUNPolicy{AllowRussian: true, CustomServers: []string{"ru@custom.ru:3478", "stun.sipnet.net:3478"}})
	if len(allowed) != 14 || !allowed[len(allowed)-1].russian || allowed[len(allowed)-1].address != "custom.ru:3478" {
		t.Fatalf("Russian providers were not placed last: %+v", allowed)
	}
	denied := externalSTUNProviders(ExternalSTUNPolicy{AllowRussian: true, DenyRussian: true, CustomServers: []string{"ru@custom.ru:3478", "mangosip.ru:3478"}})
	if len(denied) != 12 {
		t.Fatalf("deny-Russian did not override allow: %+v", denied)
	}
}

func TestExternalSTUNAutomaticFallbackExcludesOptionalAndCustomProviders(t *testing.T) {
	policy := ExternalSTUNPolicy{Mode: "auto", CustomServers: []string{"custom.example:3478", "ru@custom.ru:3478"}}
	providers := externalSTUNAutomaticProviders(policy)
	want := []string{
		"stun.cloudflare.com:3478", "stun.l.google.com:19302", "stunserver2025.stunprotocol.org:3478",
		"eu-stun.xcally.com:15349", "us-stun.xcally.com:15349", "sg-stun.xcally.com:15349",
	}
	if len(providers) != len(want) {
		t.Fatalf("automatic providers = %+v, want only reviewed public group %+v", providers, want)
	}
	for i, provider := range providers {
		if provider.address != want[i] || provider.group != ExternalSTUNGroupAutomatic {
			t.Fatalf("automatic provider[%d] = %+v, want %q in automatic group", i, provider, want[i])
		}
	}
	policy.AllowRussian = true
	providers = externalSTUNAutomaticProviders(policy)
	if len(providers) != len(want)+2 || providers[len(providers)-2].address != "stun.sipnet.net:3478" || providers[len(providers)-1].address != "custom.ru:3478" || providers[len(providers)-2].group != ExternalSTUNGroupRussian || providers[len(providers)-1].group != ExternalSTUNGroupRussian {
		t.Fatalf("explicit Russian permission did not append Russian endpoints last: %+v", providers)
	}
	policy.DenyRussian = true
	if got := externalSTUNAutomaticProviders(policy); len(got) != len(want) {
		t.Fatalf("Russian hard deny did not override allow: %+v", got)
	}
}

func TestExternalSTUNProviderOnlyRestrictsCatalogAndHonorsRussianDeny(t *testing.T) {
	policy := ExternalSTUNPolicy{
		Mode: "manual", AllowRussian: true,
		CustomServers: []string{"stun.nextcloud.com:3478", "ru@custom.example:3478"},
		ProviderOnly:  "stun.cloudflare.com:3478",
	}
	for name, providers := range map[string][]externalSTUNProvider{
		"manual": externalSTUNProviders(policy),
		"automatic": externalSTUNAutomaticProviders(ExternalSTUNPolicy{
			Mode: "auto", AllowRussian: policy.AllowRussian, CustomServers: policy.CustomServers, ProviderOnly: policy.ProviderOnly,
		}),
	} {
		if len(providers) != 1 || providers[0].address != "stun.cloudflare.com:3478" {
			t.Errorf("%s provider-only selection = %+v, want Cloudflare only", name, providers)
		}
	}
	policy.ProviderOnly = "stun.sipnet.net:3478"
	policy.DenyRussian = true
	if got := externalSTUNProviders(policy); len(got) != 0 {
		t.Fatalf("provider-only selection bypassed Russian hard deny: %+v", got)
	}
	if got := externalSTUNAutomaticProviders(ExternalSTUNPolicy{Mode: "auto", ProviderOnly: "stun.cloudflare.com:3479"}); len(got) != 0 {
		t.Fatalf("provider-only endpoint ignored its port: %+v", got)
	}
	if _, err := newExternalSTUNState(ExternalSTUNPolicy{Mode: "manual", ProviderOnly: "ru@stun.sipnet.net:3478"}); err == nil {
		t.Fatal("provider-only endpoint accepted a classification prefix")
	}
}

func TestExternalSTUNCatalogContainsReviewedGroupsAndXCALLYRegions(t *testing.T) {
	catalog := ExternalSTUNProviderCatalog()
	counts := map[ExternalSTUNProviderGroup]int{}
	xcally := 0
	for _, entry := range catalog {
		counts[entry.Group]++
		if entry.Operator == "XCALLY" {
			xcally++
		}
	}
	if len(catalog) != 13 || counts[ExternalSTUNGroupAutomatic] != 6 || counts[ExternalSTUNGroupOptional] != 6 || counts[ExternalSTUNGroupRussian] != 1 {
		t.Fatalf("unexpected provider catalog groups: total=%d groups=%v", len(catalog), counts)
	}
	if xcally != 3 {
		t.Fatalf("XCALLY must be one operator group with three regional endpoints, got %d", xcally)
	}
	catalog[0].Endpoint = "mutated.example:1"
	if ExternalSTUNProviderCatalog()[0].Endpoint == "mutated.example:1" {
		t.Fatal("provider catalog exposed mutable internal state")
	}
}

func TestExternalSTUNRecentSuccessOnlyReordersWithinProviderGroup(t *testing.T) {
	state, err := newExternalSTUNState(ExternalSTUNPolicy{Mode: "auto"})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	state.providerOK["stunserver2025.stunprotocol.org:3478"] = now.Add(-time.Minute)
	state.providerOK["stun.l.google.com:19302"] = now.Add(-time.Second)
	state.providerOK["stun.sip.us:3478"] = now.Add(-time.Second)
	state.providerOK["custom.ru:3478"] = now
	providers := state.preferRecentSuccess(externalSTUNProviders(ExternalSTUNPolicy{
		AllowRussian:  true,
		CustomServers: []string{"ru@custom.ru:3478", "custom.example:3478"},
	}), now)
	if providers[0].address != "stun.l.google.com:19302" || providers[1].address != "stunserver2025.stunprotocol.org:3478" {
		t.Fatalf("recent international successes were not preferred: %+v", providers)
	}
	if providers[6].address != "stun.sip.us:3478" || providers[6].group != ExternalSTUNGroupOptional {
		t.Fatalf("recent optional success did not move within its group: %+v", providers)
	}
	if !providers[len(providers)-1].russian || providers[len(providers)-1].address != "stun.sipnet.net:3478" {
		t.Fatalf("Russian provider escaped last-priority group: %+v", providers)
	}
	state.providerOK["stun.l.google.com:19302"] = now.Add(-externalSTUNSuccessWindow - time.Second)
	state.providerOK["stunserver2025.stunprotocol.org:3478"] = now.Add(-externalSTUNSuccessWindow - time.Second)
	providers = state.preferRecentSuccess(externalSTUNProviders(ExternalSTUNPolicy{}), now)
	if providers[0].address != "stun.cloudflare.com:3478" {
		t.Fatalf("expired success still changed default provider order: %+v", providers)
	}
}

func TestExternalSTUNFallbackContinuesAfterRejectedProvider(t *testing.T) {
	first := newLocalExternalSTUNResponder(t, net.IPv4(192, 168, 1, 8))
	second := newLocalExternalSTUNResponder(t, net.IPv4(8, 8, 8, 8))
	n := startExternalSTUNTestNode(t)
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	err := n.performExternalSTUNWithProviders(ctx, ExternalSTUNPolicy{Mode: "manual"}, []externalSTUNProvider{
		{address: first.endpoint}, {address: second.endpoint},
	})
	if err != nil {
		t.Fatalf("fallback to second provider: %v", err)
	}
	first.wait(t)
	second.wait(t)
	if first.requests.Load() != 1 || second.requests.Load() != 1 {
		t.Fatalf("provider attempts = first:%d second:%d; want one each", first.requests.Load(), second.requests.Load())
	}
	n.externalSTUN.mu.Lock()
	requestCount := n.externalSTUN.requests
	var stored []ExternalSTUNObservation
	for _, observation := range n.externalSTUN.observations {
		stored = append(stored, observation)
	}
	n.externalSTUN.mu.Unlock()
	if requestCount != 2 || len(stored) != 1 || stored[0].Provider != second.endpoint {
		t.Fatalf("fallback did not retain the valid second response: requests=%d observations=%+v", requestCount, stored)
	}
	if !n.providerCoolingDown(first.endpoint, time.Now()) || n.providerCoolingDown(second.endpoint, time.Now()) {
		t.Fatal("provider failure backoff was not isolated to the failed provider")
	}
	n.externalSTUN.mu.Lock()
	_, firstStillPreferred := n.externalSTUN.providerOK[first.endpoint]
	_, secondPreferred := n.externalSTUN.providerOK[second.endpoint]
	n.externalSTUN.mu.Unlock()
	if firstStillPreferred || !secondPreferred {
		t.Fatal("provider timeout/rejection did not clear only that provider's success preference")
	}
}

func TestExternalSTUNTotalProbeBudgetIsBounded(t *testing.T) {
	const providersCount = externalSTUNMaxProbes + 1
	providers := make([]externalSTUNProvider, 0, providersCount)
	responders := make([]*localExternalSTUNResponder, 0, providersCount)
	for range providersCount {
		responder := newLocalExternalSTUNResponder(t, net.IPv4(192, 168, 1, 9))
		responders = append(responders, responder)
		providers = append(providers, externalSTUNProvider{address: responder.endpoint})
	}
	n := startExternalSTUNTestNode(t)
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	if err := n.performExternalSTUNWithProviders(ctx, ExternalSTUNPolicy{Mode: "manual"}, providers); err == nil {
		t.Fatal("private mapped endpoints unexpectedly produced a usable observation")
	}
	total := 0
	for _, responder := range responders {
		total += int(responder.requests.Load())
	}
	snapshot := n.Snapshot().ExternalSTUN
	if snapshot.Requests != externalSTUNMaxProbes || snapshot.ProviderProbeAttempts != externalSTUNMaxProbes || snapshot.ICEGatherReservations != 0 || total != externalSTUNMaxProbes {
		t.Fatalf("snapshot=%+v observed by providers=%d; want %d provider probes and no ICE reservations", snapshot, total, externalSTUNMaxProbes)
	}
}

func TestExternalSTUNSnapshotSeparatesICEGatherReservationFromProviderProbe(t *testing.T) {
	state, err := newExternalSTUNState(ExternalSTUNPolicy{Mode: "manual"})
	if err != nil {
		t.Fatal(err)
	}
	if !state.reserveICEGather(time.Now()) {
		t.Fatal("eligible ICE gathering reservation was rejected")
	}
	snapshot := state.snapshot(time.Now(), 1)
	if snapshot.Requests != 1 || snapshot.ProviderProbeAttempts != 0 || snapshot.ICEGatherReservations != 1 {
		t.Fatalf("ICE reservation was misclassified as a provider probe: %+v", snapshot)
	}
}

func TestExternalSTUNUsesSharedQUICSocketAndKeepsObservationUnverified(t *testing.T) {
	server, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = server.Close() })
	serverDone := make(chan error, 1)
	go func() {
		_ = server.SetReadDeadline(time.Now().Add(4 * time.Second))
		buffer := make([]byte, 2048)
		n, source, err := server.ReadFromUDP(buffer)
		if err != nil {
			serverDone <- err
			return
		}
		request := stun.New()
		if err := stun.Decode(buffer[:n], request); err != nil {
			serverDone <- err
			return
		}
		if len(request.Attributes) != 0 {
			serverDone <- errors.New("minimal Binding request included unexpected attributes")
			return
		}
		response := stun.New()
		if err := response.Build(request, stun.BindingSuccess, &stun.XORMappedAddress{IP: net.IPv4(8, 8, 8, 8), Port: source.Port}); err != nil {
			serverDone <- err
			return
		}
		_, err = server.WriteToUDP(response.Raw, source)
		serverDone <- err
	}()

	key, _, err := libp2pcrypto.GenerateEd25519Key(nil)
	if err != nil {
		t.Fatal(err)
	}
	n, err := StartWithOptions(context.Background(), key, Options{ListenAddresses: []string{"/ip4/127.0.0.1/udp/0/quic-v1"}, STUNMode: "disabled", RelayMode: "disabled", DisableHolePunching: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = n.Close() })
	endpoint := server.LocalAddr().(*net.UDPAddr).String()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := n.waitForInitialNetworkBaseline(ctx); err != nil {
		t.Fatalf("wait for initial network baseline: %v", err)
	}
	err = n.performExternalSTUNWithProviders(ctx, ExternalSTUNPolicy{Mode: "manual"}, []externalSTUNProvider{{address: endpoint}, {address: endpoint}})
	if err != nil {
		t.Fatalf("one-shot external STUN probe: %v", err)
	}
	if err := <-serverDone; err != nil {
		t.Fatalf("fake local provider: %v", err)
	}
	n.externalSTUN.mu.Lock()
	var stored ExternalSTUNObservation
	for _, value := range n.externalSTUN.observations {
		stored = value
	}
	n.externalSTUN.mu.Unlock()
	if stored.Provider == "" {
		t.Fatal("external observation was not retained")
	}
	snapshot := n.externalSTUN.snapshot(time.Now(), stored.NetworkGeneration)
	if len(snapshot.Observations) != 1 {
		t.Fatalf("observations = %+v", snapshot.Observations)
	}
	observation := snapshot.Observations[0]
	if observation.Status != "observed · unverified" || !strings.Contains(observation.Endpoint, "/ip4/8.8.8.8/udp/") || observation.SocketID == "" || observation.SocketGeneration != 1 {
		t.Fatalf("unexpected shared-socket observation: %+v", observation)
	}
	if observation.ExpiresAt.Sub(observation.Checked) > externalSTUNCandidateTTL {
		t.Fatalf("external observation TTL exceeded bound: %+v", observation)
	}
	matchedSharedSocket := false
	for index := range n.stunLocalSockets {
		if observation.SocketID == n.stunSocketID(index) {
			matchedSharedSocket = true
			break
		}
	}
	if !matchedSharedSocket {
		t.Fatalf("external STUN observation provenance does not identify a live shared QUIC socket: %+v", observation)
	}
	if snapshot.Requests != 1 {
		t.Fatalf("queried another provider after obtaining a fresh endpoint: %d requests", snapshot.Requests)
	}
}

func TestPredictiveSTUNCollectionUsesBoundedDistinctApprovedDestinations(t *testing.T) {
	n := startExternalSTUNTestNode(t)
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	providers := make([]externalSTUNProvider, 0, 6)
	responders := make([]*localExternalSTUNResponder, 0, 6)
	for index := 0; index < 6; index++ {
		responder := newLocalExternalSTUNResponder(t, net.IPv4(8, 8, 8, 8))
		responders = append(responders, responder)
		providers = append(providers, externalSTUNProvider{address: responder.endpoint, group: ExternalSTUNGroupOptional})
	}
	if err := n.performExternalSTUNWithProviderOptions(ctx, ExternalSTUNPolicy{Mode: "auto"}, providers, 0); err != nil {
		t.Fatal(err)
	}
	if got := n.Snapshot().ExternalSTUN.Requests; got != uint64(len(responders)) {
		t.Fatalf("predictive discovery sent %d requests, want one bounded request per distinct observer", got)
	}
	n.natProfiler.mu.RLock()
	var samples []natMappingSample
	for _, sample := range n.natProfiler.samples {
		if sample.Source == "external-stun" && sample.SocketID == n.stunSocketID(0) {
			samples = append(samples, sample)
		}
	}
	n.natProfiler.mu.RUnlock()
	if len(samples) != len(responders) {
		t.Fatalf("recorded %d same-socket mapping observations, want %d", len(samples), len(responders))
	}
	seen := make(map[netip.AddrPort]struct{}, len(samples))
	for _, sample := range samples {
		seen[sample.Destination] = struct{}{}
		if sample.Source != "external-stun" || sample.Transport != "udp" || sample.NetworkGeneration == 0 || sample.SocketGeneration == 0 {
			t.Fatalf("mapping sample lost production provenance: %+v", sample)
		}
	}
	if len(seen) != len(responders) {
		t.Fatalf("only %d distinct STUN destinations were recorded, want %d", len(seen), len(responders))
	}
}

func TestPredictiveSTUNProvidersIncludeOnlyExplicitCustomAndHonorRussianPolicy(t *testing.T) {
	policy := ExternalSTUNPolicy{Mode: "auto", CustomServers: []string{"lab-observer.example:3478", "ru@custom.ru:3478"}}
	providers := externalSTUNPredictiveProviders(policy)
	var customFound, russianFound bool
	for _, provider := range providers {
		customFound = customFound || provider.address == "lab-observer.example:3478"
		russianFound = russianFound || provider.address == "custom.ru:3478"
	}
	if !customFound || russianFound || len(providers) != 1 {
		t.Fatalf("explicit custom/Russian policy was not preserved: %+v", providers)
	}
	policy.AllowRussian = true
	providers = externalSTUNPredictiveProviders(policy)
	russianFound = false
	for _, provider := range providers {
		russianFound = russianFound || provider.address == "custom.ru:3478"
	}
	if !russianFound || len(providers) != 2 {
		t.Fatalf("explicitly permitted Russian custom provider was not included: %+v", providers)
	}
	policy.DenyRussian = true
	providers = externalSTUNPredictiveProviders(policy)
	for _, provider := range providers {
		if provider.address == "custom.ru:3478" {
			t.Fatal("Russian deny did not take precedence")
		}
	}
}

func TestExternalSTUNDisabledDoesNotSendRequests(t *testing.T) {
	key, _, err := libp2pcrypto.GenerateEd25519Key(nil)
	if err != nil {
		t.Fatal(err)
	}
	n, err := StartWithOptions(context.Background(), key, Options{
		ListenAddresses: []string{"/ip4/127.0.0.1/udp/0/quic-v1"},
		STUNMode:        "disabled", RelayMode: "disabled", DisableHolePunching: true,
		ExternalSTUN: ExternalSTUNPolicy{Mode: "disabled"},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = n.Close() })
	if err := n.RequestExternalSTUN(context.Background()); err == nil || !strings.Contains(err.Error(), "disabled") {
		t.Fatalf("disabled external STUN request returned %v", err)
	}
	if got := n.Snapshot().ExternalSTUN.Requests; got != 0 {
		t.Fatalf("disabled policy sent %d external requests", got)
	}
}

type localExternalSTUNResponder struct {
	server    *net.UDPConn
	endpoint  string
	requests  atomic.Int32
	onRequest func()
	done      chan struct{}
	err       error
}

func newLocalExternalSTUNResponder(t *testing.T, mappedIP net.IP) *localExternalSTUNResponder {
	return newLocalExternalSTUNResponderWithHook(t, mappedIP, nil)
}

func newLocalExternalSTUNResponderWithHook(t *testing.T, mappedIP net.IP, onRequest func()) *localExternalSTUNResponder {
	t.Helper()
	server, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	responder := &localExternalSTUNResponder{server: server, endpoint: server.LocalAddr().String(), onRequest: onRequest, done: make(chan struct{})}
	go func() {
		defer close(responder.done)
		_ = server.SetReadDeadline(time.Now().Add(5 * time.Second))
		buffer := make([]byte, 2048)
		n, source, err := server.ReadFromUDP(buffer)
		if err != nil {
			responder.err = err
			return
		}
		responder.requests.Add(1)
		if responder.onRequest != nil {
			responder.onRequest()
		}
		request := stun.New()
		if err := stun.Decode(buffer[:n], request); err != nil {
			responder.err = err
			return
		}
		response := stun.New()
		if err := response.Build(request, stun.BindingSuccess, &stun.XORMappedAddress{IP: mappedIP, Port: source.Port}); err != nil {
			responder.err = err
			return
		}
		_, responder.err = server.WriteToUDP(response.Raw, source)
	}()
	t.Cleanup(func() {
		_ = server.Close()
		<-responder.done
	})
	return responder
}

func TestExternalSTUNStopsAfterFreshInternalCandidateAppears(t *testing.T) {
	n := startExternalSTUNTestNode(t)
	first := newLocalExternalSTUNResponderWithHook(t, net.IPv4(8, 8, 8, 8), func() {
		address, err := multiaddr.NewMultiaddr("/ip4/8.8.8.8/tcp/4101")
		if err != nil {
			t.Errorf("parse internal test observation: %v", err)
			return
		}
		n.reachability.observeOnSocket(address, n.host.ID(), tcpTransport, "", 0, time.Now())
	})
	second := newLocalExternalSTUNResponder(t, net.IPv4(8, 8, 4, 4))
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	err := n.performExternalSTUNWithProviders(ctx, ExternalSTUNPolicy{Mode: "auto"}, []externalSTUNProvider{
		{address: first.endpoint}, {address: second.endpoint},
	})
	if !errors.Is(err, errInternalInviteCandidateAvailable) {
		t.Fatalf("fallback result = %v, want cancellation after internal candidate became available", err)
	}
	first.wait(t)
	if first.requests.Load() != 1 || second.requests.Load() != 0 {
		t.Fatalf("provider requests = first:%d second:%d; want one request before stopping", first.requests.Load(), second.requests.Load())
	}
	if !n.hasFreshInternalAdvancedInviteCandidate() {
		t.Fatal("new internal observation was not accepted as an eligible invite candidate")
	}
	if got := n.Snapshot().ExternalSTUN.Requests; got != 1 {
		t.Fatalf("external request count = %d, want exactly one bounded in-flight request", got)
	}
	if observations := n.Snapshot().ExternalSTUN.Observations; len(observations) != 0 {
		t.Fatalf("redundant external observation was retained after internal evidence appeared: %+v", observations)
	}
}

func (r *localExternalSTUNResponder) wait(t *testing.T) {
	t.Helper()
	select {
	case <-r.done:
		if r.err != nil {
			t.Fatalf("local STUN responder %s: %v", r.endpoint, r.err)
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("local STUN responder %s did not finish", r.endpoint)
	}
}

func startExternalSTUNTestNode(t *testing.T) *Node {
	t.Helper()
	key, _, err := libp2pcrypto.GenerateEd25519Key(nil)
	if err != nil {
		t.Fatal(err)
	}
	n, err := StartWithOptions(context.Background(), key, Options{
		ListenAddresses: []string{"/ip4/127.0.0.1/udp/0/quic-v1"},
		STUNMode:        "disabled", RelayMode: "disabled", DisableHolePunching: true,
		ExternalSTUN: ExternalSTUNPolicy{Mode: "disabled"},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = n.Close() })
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	t.Cleanup(cancel)
	if err := n.waitForInitialNetworkBaseline(ctx); err != nil {
		t.Fatalf("wait for initial network baseline: %v", err)
	}
	return n
}

func TestExternalSTUNRejectsPrivateMappedEndpoint(t *testing.T) {
	n := &Node{stunLocalSockets: []string{"/ip4/0.0.0.0/udp/1234/quic-v1"}}
	result := n.makeExternalObservation("fake", &net.UDPAddr{IP: net.IPv4(192, 168, 1, 2), Port: 1234}, time.Millisecond, 0, 0)
	if result.Status == "observed · unverified" || result.Error == "" {
		t.Fatalf("private mapped endpoint was accepted: %+v", result)
	}
}
