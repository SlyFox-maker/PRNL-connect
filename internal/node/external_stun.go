package node

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/multiformats/go-multiaddr"
	"github.com/pornaul/pornaul/internal/netpolicy"
)

const (
	externalSTUNCandidateTTL    = 2 * time.Minute
	externalSTUNProviderTimeout = 900 * time.Millisecond
	externalSTUNRequestTimeout  = 8 * time.Second
	externalSTUNBackoff         = 45 * time.Second
	externalSTUNProviderBackoff = 2 * time.Minute
	externalSTUNSuccessWindow   = 15 * time.Minute
	externalSTUNMaxProbes       = 8
)

var errInternalInviteCandidateAvailable = errors.New("sufficient internal invite candidate became available")

// ExternalSTUNPolicy controls the bounded last-resort endpoint observation.
// Russian providers require AllowRussian and are always considered last;
// DenyRussian takes precedence over every other setting.
type ExternalSTUNPolicy struct {
	Mode          string // disabled, auto, or manual
	AllowRussian  bool
	DenyRussian   bool
	CustomServers []string // host:port, or ru@host:port for explicitly classified Russian services
	ProviderOnly  string   // optional per-run host:port allowlist; empty preserves catalog behavior
}

type ExternalSTUNObservation struct {
	Provider          string
	ProbeTarget       string
	Endpoint          string
	SocketID          string
	SocketGeneration  uint64
	NetworkGeneration uint64
	Checked           time.Time
	ExpiresAt         time.Time
	RTT               time.Duration
	Status            string
	Error             string
}

type ExternalSTUNSnapshot struct {
	Policy                ExternalSTUNPolicy
	Observations          []ExternalSTUNObservation
	LastResult            string
	LastError             string
	LastAt                time.Time
	Requests              uint64 // Aggregate operation count retained for compatibility.
	ProviderProbeAttempts uint64 // Calls to Probe, not a UDP datagram/retransmission count.
	ICEGatherReservations uint64 // Policy reservations for Pion gathering, not a packet count.
	FallbackCause         string
	InFlight              bool
}

type ExternalSTUNProviderGroup string

const (
	ExternalSTUNGroupAutomatic ExternalSTUNProviderGroup = "automatic"
	ExternalSTUNGroupOptional  ExternalSTUNProviderGroup = "optional"
	ExternalSTUNGroupRussian   ExternalSTUNProviderGroup = "russian"
)

// ExternalSTUNCatalogEntry describes a documented endpoint without implying
// that a response proves reachability or that the operator offers an SLA.
type ExternalSTUNCatalogEntry struct {
	Endpoint string
	Operator string
	Group    ExternalSTUNProviderGroup
}

var externalSTUNCatalog = []ExternalSTUNCatalogEntry{
	{Endpoint: "stun.cloudflare.com:3478", Operator: "Cloudflare", Group: ExternalSTUNGroupAutomatic},
	{Endpoint: "stun.l.google.com:19302", Operator: "Google", Group: ExternalSTUNGroupAutomatic},
	{Endpoint: "stunserver2025.stunprotocol.org:3478", Operator: "STUNProtocol", Group: ExternalSTUNGroupAutomatic},
	{Endpoint: "eu-stun.xcally.com:15349", Operator: "XCALLY", Group: ExternalSTUNGroupAutomatic},
	{Endpoint: "us-stun.xcally.com:15349", Operator: "XCALLY", Group: ExternalSTUNGroupAutomatic},
	{Endpoint: "sg-stun.xcally.com:15349", Operator: "XCALLY", Group: ExternalSTUNGroupAutomatic},
	{Endpoint: "stun.flashdance.cx:3478", Operator: "Flashdance", Group: ExternalSTUNGroupOptional},
	{Endpoint: "global.stun.twilio.com:3478", Operator: "Twilio", Group: ExternalSTUNGroupOptional},
	{Endpoint: "stun.nextcloud.com:3478", Operator: "Nextcloud", Group: ExternalSTUNGroupOptional},
	{Endpoint: "stun.telnyx.com:3478", Operator: "Telnyx", Group: ExternalSTUNGroupOptional},
	{Endpoint: "stun.freeswitch.org:3478", Operator: "FreeSWITCH", Group: ExternalSTUNGroupOptional},
	{Endpoint: "stun.sip.us:3478", Operator: "sip.us", Group: ExternalSTUNGroupOptional},
	{Endpoint: "stun.sipnet.net:3478", Operator: "SIPNET", Group: ExternalSTUNGroupRussian},
}

// ExternalSTUNProviderCatalog returns a copy of the reviewed built-in
// endpoints. Optional endpoints are only included after an explicit request.
func ExternalSTUNProviderCatalog() []ExternalSTUNCatalogEntry {
	return slices.Clone(externalSTUNCatalog)
}

type externalSTUNProvider struct {
	address string
	russian bool
	group   ExternalSTUNProviderGroup
}

type externalSTUNState struct {
	mu              sync.Mutex
	policy          ExternalSTUNPolicy
	observations    map[string]ExternalSTUNObservation
	providerNext    map[string]time.Time
	providerOK      map[string]time.Time
	nextAttempt     time.Time
	iceNextAttempt  time.Time
	lastResult      string
	lastError       string
	lastAt          time.Time
	requests        uint64
	providerProbes  uint64
	iceReservations uint64
	fallbackCause   string
	inFlight        chan struct{}
	cancel          context.CancelFunc
}

func newExternalSTUNState(policy ExternalSTUNPolicy) (*externalSTUNState, error) {
	if policy.Mode == "" {
		policy.Mode = "disabled"
	}
	if err := validateExternalSTUNPolicy(policy); err != nil {
		return nil, err
	}
	policy.CustomServers = slices.Clone(policy.CustomServers)
	return &externalSTUNState{
		policy: policy, observations: make(map[string]ExternalSTUNObservation),
		providerNext: make(map[string]time.Time), providerOK: make(map[string]time.Time),
	}, nil
}

func validateExternalSTUNPolicy(policy ExternalSTUNPolicy) error {
	if policy.Mode != "disabled" && policy.Mode != "auto" && policy.Mode != "manual" {
		return fmt.Errorf("external STUN mode must be disabled, auto, or manual")
	}
	if len(policy.CustomServers) > 8 {
		return errors.New("at most 8 custom external STUN providers are supported")
	}
	for _, raw := range policy.CustomServers {
		endpoint := strings.TrimPrefix(raw, "ru@")
		if strings.Contains(raw, "@") && !strings.HasPrefix(raw, "ru@") {
			return fmt.Errorf("invalid external STUN provider classification %q", raw)
		}
		host, portText, err := net.SplitHostPort(endpoint)
		port, portErr := strconv.Atoi(portText)
		if err != nil || host == "" || strings.ContainsAny(host, "/\\ \t\r\n") || portErr != nil || port < 1 || port > 65535 {
			return fmt.Errorf("invalid external STUN provider %q: expected host:port", raw)
		}
	}
	if policy.ProviderOnly != "" {
		if strings.Contains(policy.ProviderOnly, "@") {
			return errors.New("external STUN provider-only value must be host:port")
		}
		host, portText, err := net.SplitHostPort(policy.ProviderOnly)
		port, portErr := strconv.Atoi(portText)
		if err != nil || host == "" || strings.ContainsAny(host, "/\\ \t\r\n") || portErr != nil || port < 1 || port > 65535 {
			return errors.New("external STUN provider-only value must be a valid host:port")
		}
	}
	return nil
}

func (s *externalSTUNState) setPolicy(policy ExternalSTUNPolicy) error {
	if err := validateExternalSTUNPolicy(policy); err != nil {
		return err
	}
	policy.CustomServers = slices.Clone(policy.CustomServers)
	s.mu.Lock()
	changed := s.policy.Mode != policy.Mode || s.policy.AllowRussian != policy.AllowRussian || s.policy.DenyRussian != policy.DenyRussian || s.policy.ProviderOnly != policy.ProviderOnly || !slices.Equal(s.policy.CustomServers, policy.CustomServers)
	s.policy = policy
	if changed && s.cancel != nil {
		s.cancel()
	}
	s.mu.Unlock()
	return nil
}

func (s *externalSTUNState) snapshot(now time.Time, generation uint64) ExternalSTUNSnapshot {
	s.mu.Lock()
	defer s.mu.Unlock()
	result := ExternalSTUNSnapshot{
		Policy:     ExternalSTUNPolicy{Mode: s.policy.Mode, AllowRussian: s.policy.AllowRussian, DenyRussian: s.policy.DenyRussian, CustomServers: slices.Clone(s.policy.CustomServers), ProviderOnly: s.policy.ProviderOnly},
		LastResult: s.lastResult, LastError: s.lastError, LastAt: s.lastAt, Requests: s.requests,
		ProviderProbeAttempts: s.providerProbes, ICEGatherReservations: s.iceReservations,
		FallbackCause: s.fallbackCause, InFlight: s.inFlight != nil,
	}
	for _, observation := range s.observations {
		if observation.NetworkGeneration != generation || observation.SocketGeneration != 1 {
			continue
		}
		if !observation.ExpiresAt.After(now) {
			continue
		}
		result.Observations = append(result.Observations, observation)
	}
	slices.SortFunc(result.Observations, func(a, b ExternalSTUNObservation) int {
		if a.Provider < b.Provider {
			return -1
		}
		if a.Provider > b.Provider {
			return 1
		}
		return strings.Compare(a.SocketID, b.SocketID)
	})
	return result
}

func (s *externalSTUNState) cancelOnConnection() {
	s.mu.Lock()
	cancel := s.cancel
	s.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

func (s *externalSTUNState) wait() {
	s.mu.Lock()
	done := s.inFlight
	s.mu.Unlock()
	if done != nil {
		<-done
	}
}

func (s *externalSTUNState) invalidateNetwork() {
	s.mu.Lock()
	s.nextAttempt = time.Time{}
	s.iceNextAttempt = time.Time{}
	s.providerNext = make(map[string]time.Time)
	s.providerOK = make(map[string]time.Time)
	cancel := s.cancel
	s.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

// reserveICEGather bounds Pion's use of an already-approved STUN provider.
// The ICE engine sends its own bounded Binding transactions, so the operation
// shares the external-STUN policy and has a separate per-node cooldown.
func (s *externalSTUNState) reserveICEGather(now time.Time) bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.policy.Mode == "disabled" || s.inFlight != nil || now.Before(s.iceNextAttempt) {
		return false
	}
	s.iceNextAttempt = now.Add(externalSTUNBackoff)
	s.requests++
	s.iceReservations++
	return true
}

func (n *Node) SetExternalSTUNPolicy(ctx context.Context, policy ExternalSTUNPolicy) error {
	if n == nil || n.externalSTUN == nil || n.ctx.Err() != nil {
		return errors.New("node is not running")
	}
	if ctx != nil && ctx.Err() != nil {
		return ctx.Err()
	}
	if err := n.externalSTUN.setPolicy(policy); err != nil {
		return err
	}
	n.emit(Event{Kind: "external-stun-policy-changed", ConnectionDetail: policy.Mode})
	return nil
}

// RequestExternalSTUN performs a bounded, one-shot request. Manual mode is
// honored by the caller: this method represents an explicit user action.
func (n *Node) RequestExternalSTUN(ctx context.Context) error {
	if n == nil || n.ctx.Err() != nil || n.externalSTUN == nil {
		return errors.New("node is not running")
	}
	return n.runExternalSTUN(ctx, true, "manual request")
}

func (n *Node) runExternalSTUN(parent context.Context, manual bool, cause string) error {
	return n.runExternalSTUNMode(parent, manual, cause, -1)
}

// runExternalSTUNForPrediction collects a bounded set of additional mapping
// observations on one shared socket when v6 has no usable internal candidate.
// It uses the same provider policy, single-flight lock, cooldown, 8-probe cap,
// and request deadline as ordinary External STUN.
func (n *Node) runExternalSTUNForPrediction(parent context.Context, socketIndex int) error {
	if socketIndex < 0 || n == nil || socketIndex >= len(n.stunLocalSockets) {
		return errors.New("predictive STUN socket is unavailable")
	}
	return n.runExternalSTUNMode(parent, false, "v6 bounded NAT mapping discovery", socketIndex)
}

func (n *Node) runExternalSTUNMode(parent context.Context, manual bool, cause string, predictionSocketIndex int) error {
	if n == nil || n.stun == nil || n.externalSTUN == nil {
		return errors.New("shared QUIC UDP socket is unavailable; external STUN cannot run")
	}
	s := n.externalSTUN
	if parent == nil {
		parent = context.Background()
	}
	now := time.Now()
	s.mu.Lock()
	policy := s.policy
	if policy.Mode == "disabled" {
		s.mu.Unlock()
		return errors.New("external STUN is disabled")
	}
	if !manual && policy.Mode != "auto" {
		s.mu.Unlock()
		return errors.New("external STUN is in manual mode; run `stun external` to request it")
	}
	if s.inFlight != nil {
		done := s.inFlight
		s.mu.Unlock()
		select {
		case <-done:
			state := s.snapshot(time.Now(), n.reachability.snapshot(time.Now()).NetworkGeneration)
			if len(state.Observations) > 0 {
				return nil
			}
			if state.LastError != "" {
				return errors.New(state.LastError)
			}
			return errors.New("external STUN request ended without a fresh observation")
		case <-parent.Done():
			return parent.Err()
		case <-n.ctx.Done():
			return n.ctx.Err()
		}
	}
	if !manual && now.Before(s.nextAttempt) {
		err := fmt.Errorf("external STUN fallback is rate limited until %s", s.nextAttempt.Format(time.RFC3339))
		s.mu.Unlock()
		return err
	}
	ctx, cancel := context.WithTimeout(parent, externalSTUNRequestTimeout)
	stopNodeCancel := context.AfterFunc(n.ctx, cancel)
	originalCancel := cancel
	cancel = func() { stopNodeCancel(); originalCancel() }
	done := make(chan struct{})
	s.cancel, s.inFlight = cancel, done
	s.fallbackCause = cause
	s.lastResult, s.lastError, s.lastAt = "running", "", now
	if !manual {
		s.nextAttempt = now.Add(externalSTUNBackoff)
	}
	s.mu.Unlock()
	n.emit(Event{Kind: "external-stun-started", ConnectionDetail: cause})
	err := n.performExternalSTUN(ctx, policy, manual, predictionSocketIndex)
	requestErr := ctx.Err()
	parentErr := parent.Err()
	cancel()
	s.mu.Lock()
	s.lastAt = time.Now()
	internalCandidateAvailable := errors.Is(err, errInternalInviteCandidateAvailable)
	if internalCandidateAvailable {
		s.lastResult, s.lastError = "cancelled", errInternalInviteCandidateAvailable.Error()
	} else if err != nil || requestErr != nil {
		if (errors.Is(err, context.Canceled) || requestErr != nil) && n.ctx.Err() == nil {
			s.lastResult, s.lastError = "cancelled", "authenticated peer connection or request cancellation"
		} else {
			if err == nil {
				err = requestErr
			}
			s.lastResult, s.lastError = "failed", err.Error()
		}
	} else {
		s.lastResult, s.lastError = "observed-unverified", ""
	}
	s.cancel = nil
	close(done)
	s.inFlight = nil
	s.mu.Unlock()
	if err != nil || requestErr != nil {
		if internalCandidateAvailable {
			n.emit(Event{Kind: "external-stun-cancelled", ConnectionDetail: "internal-candidate-available"})
			return nil
		}
		kind := "external-stun-failed"
		if (errors.Is(err, context.Canceled) || requestErr != nil) && n.ctx.Err() == nil {
			kind = "external-stun-cancelled"
		}
		causeErr := err
		if causeErr == nil {
			causeErr = requestErr
		}
		n.emit(Event{Kind: kind, Err: causeErr})
		if parentErr == nil && n.ctx.Err() == nil && len(s.snapshot(time.Now(), n.reachability.snapshot(time.Now()).NetworkGeneration).Observations) > 0 {
			return nil // A valid observation was retained; only remaining probes were cancelled.
		}
		return causeErr
	}
	n.emit(Event{Kind: "external-stun-succeeded"})
	return nil
}

func (n *Node) performExternalSTUN(ctx context.Context, policy ExternalSTUNPolicy, explicitRequest bool, predictionSocketIndex int) error {
	var providers []externalSTUNProvider
	if predictionSocketIndex >= 0 {
		providers = externalSTUNPredictiveProviders(policy)
	} else {
		providers = runtimeExternalSTUNProviders(n.labSTUNProvider, policy, explicitRequest)
	}
	if n != nil && n.externalSTUN != nil {
		providers = n.externalSTUN.preferRecentSuccess(providers, time.Now())
	}
	return n.performExternalSTUNWithProviderOptions(ctx, policy, providers, predictionSocketIndex)
}

// externalSTUNPredictiveProviders preserves the automatic catalog and adds
// only custom endpoints that the user explicitly configured. Russian entries
// remain opt-in and deny always wins. It does not add the optional catalog.
func externalSTUNPredictiveProviders(policy ExternalSTUNPolicy) []externalSTUNProvider {
	if policy.Mode != "auto" {
		return nil
	}
	providers := externalSTUNAutomaticProviders(ExternalSTUNPolicy{Mode: "auto", DenyRussian: policy.DenyRussian})
	if len(policy.CustomServers) > 0 {
		// Explicit custom configuration is an allowlist for v6 behavior
		// discovery. Do not mix its task/user-selected endpoints with public
		// catalog providers that the caller did not request for this mode.
		providers = nil
	}
	seen := make(map[string]struct{}, len(providers)+len(policy.CustomServers))
	for _, provider := range providers {
		seen[externalSTUNEndpointKey(provider.address)] = struct{}{}
	}
	for _, raw := range policy.CustomServers {
		declaredRussian := strings.HasPrefix(raw, "ru@")
		address := strings.TrimPrefix(raw, "ru@")
		key := externalSTUNEndpointKey(address)
		if _, exists := seen[key]; exists {
			continue
		}
		seen[key] = struct{}{}
		russian := declaredRussian || knownRussianSTUNProvider(address)
		if (policy.DenyRussian || !policy.AllowRussian) && russian {
			continue
		}
		providers = append(providers, externalSTUNProvider{address: address, russian: russian, group: ExternalSTUNGroupOptional})
	}
	if policy.ProviderOnly != "" {
		selected := providers[:0]
		only := externalSTUNEndpointKey(policy.ProviderOnly)
		for _, provider := range providers {
			if externalSTUNEndpointKey(provider.address) == only {
				selected = append(selected, provider)
			}
		}
		providers = selected
	}
	return providers
}

func (n *Node) performExternalSTUNWithProviders(ctx context.Context, policy ExternalSTUNPolicy, providers []externalSTUNProvider) error {
	return n.performExternalSTUNWithProviderOptions(ctx, policy, providers, -1)
}

func (n *Node) performExternalSTUNWithProviderOptions(ctx context.Context, policy ExternalSTUNPolicy, providers []externalSTUNProvider, predictionSocketIndex int) error {
	if len(providers) == 0 {
		if n.hasFreshInternalAdvancedInviteCandidate() {
			return errInternalInviteCandidateAvailable
		}
		return errors.New("no external STUN providers are permitted by the current policy")
	}
	generation := n.reachability.snapshot(time.Now()).NetworkGeneration
	var failures []string
	probes := 0
	socketCount := len(n.stunLocalSockets)
	socketFamilies := make([]int, socketCount)
	socketDone := make([]bool, socketCount)
	if predictionSocketIndex >= socketCount {
		return errors.New("predictive STUN socket is outside the shared socket set")
	}
	for index := range socketFamilies {
		local, err := n.stun.LocalAddr(index)
		if err == nil {
			socketFamilies[index] = packetConnFamily(local)
		}
		socketDone[index] = socketFamilies[index] == 0 || (predictionSocketIndex >= 0 && index != predictionSocketIndex)
	}
	if predictionSocketIndex < 0 {
		for _, observation := range n.externalSTUN.snapshot(time.Now(), generation).Observations {
			for index := range socketDone {
				if observation.SocketID == n.stunSocketID(index) && observation.Status == "observed · unverified" {
					socketDone[index] = true
				}
			}
		}
	}
	seenTargets := make(map[netip.AddrPort]struct{}, externalSTUNMaxProbes)
	allSocketFamiliesObserved := func() bool {
		usable := false
		for index, family := range socketFamilies {
			if family == 0 {
				continue
			}
			usable = true
			if !socketDone[index] {
				return false
			}
		}
		return usable
	}
	for _, provider := range providers {
		if probes >= externalSTUNMaxProbes || ctx.Err() != nil || allSocketFamiliesObserved() {
			break
		}
		if n.hasFreshInternalAdvancedInviteCandidate() {
			return errInternalInviteCandidateAvailable
		}
		if (policy.DenyRussian && provider.russian) || (provider.russian && !policy.AllowRussian) {
			continue
		}
		if n.providerCoolingDown(provider.address, time.Now()) {
			continue
		}
		resolveCtx, cancelResolve := context.WithTimeout(ctx, externalSTUNProviderTimeout)
		addresses, resolveErr := resolveSTUNProvider(resolveCtx, provider.address)
		cancelResolve()
		if n.hasFreshInternalAdvancedInviteCandidate() {
			return errInternalInviteCandidateAvailable
		}
		if resolveErr != nil {
			n.noteProviderFailure(provider.address, time.Now())
			failures = append(failures, provider.address+": "+resolveErr.Error())
			continue
		}
		for socketIndex := 0; socketIndex < socketCount; socketIndex++ {
			if probes >= externalSTUNMaxProbes || ctx.Err() != nil || allSocketFamiliesObserved() {
				break
			}
			if socketDone[socketIndex] {
				continue
			}
			if n.hasFreshInternalAdvancedInviteCandidate() {
				return errInternalInviteCandidateAvailable
			}
			family := socketFamilies[socketIndex]
			if family == 0 {
				continue
			}
			var target *net.UDPAddr
			for _, address := range addresses {
				if (family == 4 && address.Is4()) || (family == 6 && address.Is6()) {
					target = net.UDPAddrFromAddrPort(netip.AddrPortFrom(address, providerPort(provider.address)))
					break
				}
			}
			if target == nil {
				continue
			}
			targetTuple := target.AddrPort()
			if _, seen := seenTargets[targetTuple]; seen {
				continue
			}
			seenTargets[targetTuple] = struct{}{}
			probes++
			n.externalSTUN.mu.Lock()
			n.externalSTUN.requests++
			n.externalSTUN.providerProbes++
			n.externalSTUN.mu.Unlock()
			probeCtx, cancel := context.WithTimeout(ctx, externalSTUNProviderTimeout)
			mapped, rtt, probeErr := n.stun.Probe(probeCtx, socketIndex, target)
			cancel()
			if n.hasFreshInternalAdvancedInviteCandidate() {
				return errInternalInviteCandidateAvailable
			}
			if probeErr != nil {
				n.noteProviderFailure(provider.address, time.Now())
				failures = append(failures, provider.address+": "+probeErr.Error())
				continue
			}
			noteExternalObservation := n.makeExternalObservation(provider.address, mapped, rtt, socketIndex, generation)
			noteExternalObservation.ProbeTarget = target.String()
			if noteExternalObservation.Status != "observed · unverified" {
				n.noteProviderFailure(provider.address, time.Now())
				failures = append(failures, provider.address+": mapped endpoint is not globally routable")
				continue
			}
			n.externalSTUN.mu.Lock()
			n.externalSTUN.observations[noteExternalObservation.SocketID] = noteExternalObservation
			delete(n.externalSTUN.providerNext, provider.address)
			n.externalSTUN.providerOK[provider.address] = time.Now()
			n.externalSTUN.mu.Unlock()
			n.queueNATHairpinProbe(socketIndex, noteExternalObservation, mapped)
			if n.natProfiler != nil {
				n.natProfiler.recordMappingWithLocalPort("external-stun", noteExternalObservation.Endpoint, noteExternalObservation.ProbeTarget, "udp",
					noteExternalObservation.SocketID, noteExternalObservation.SocketGeneration, noteExternalObservation.NetworkGeneration, n.stunLocalPort(socketIndex), noteExternalObservation.Checked)
			}
			if predictionSocketIndex < 0 {
				socketDone[socketIndex] = true
			}
		}
	}
	snapshot := n.externalSTUN.snapshot(time.Now(), generation)
	if len(snapshot.Observations) > 0 {
		return nil
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if len(failures) == 0 {
		return errors.New("no compatible shared QUIC UDP socket or provider was eligible")
	}
	return errors.New(strings.Join(failures, "; "))
}

func (n *Node) makeExternalObservation(provider string, mapped *net.UDPAddr, rtt time.Duration, socket int, generation uint64) ExternalSTUNObservation {
	now := time.Now()
	result := ExternalSTUNObservation{Provider: provider, SocketID: n.stunSocketID(socket), SocketGeneration: 1, NetworkGeneration: generation, Checked: now, ExpiresAt: now.Add(externalSTUNCandidateTTL), RTT: rtt, Status: "rejected · non-public"}
	if mapped == nil {
		result.Error = "provider returned no mapped endpoint"
		return result
	}
	address, ok := netip.AddrFromSlice(mapped.IP)
	if !ok || mapped.Port < 1 || mapped.Port > 65535 {
		result.Error = "invalid mapped endpoint"
		return result
	}
	address = address.Unmap()
	if address.Is4() {
		result.Endpoint = "/ip4/" + address.String() + "/udp/" + fmt.Sprint(mapped.Port) + "/quic-v1"
	} else {
		result.Endpoint = "/ip6/" + address.String() + "/udp/" + fmt.Sprint(mapped.Port) + "/quic-v1"
	}
	ma, err := multiaddr.NewMultiaddr(result.Endpoint)
	if err != nil || !netpolicy.IsPublicMultiaddr(ma) {
		result.Error = "mapped endpoint is not globally routable"
		return result
	}
	result.Status = "observed · unverified"
	return result
}

func externalSTUNProviders(policy ExternalSTUNPolicy) []externalSTUNProvider {
	return externalSTUNProviderList(policy, true)
}

func externalSTUNAutomaticProviders(policy ExternalSTUNPolicy) []externalSTUNProvider {
	return externalSTUNProviderList(policy, false)
}

func externalSTUNProviderList(policy ExternalSTUNPolicy, includeOptional bool) []externalSTUNProvider {
	var automatic, optional, russian []externalSTUNProvider
	seen := make(map[string]struct{}, len(externalSTUNCatalog)+len(policy.CustomServers))
	for _, entry := range externalSTUNCatalog {
		provider := externalSTUNProvider{address: entry.Endpoint, group: entry.Group, russian: entry.Group == ExternalSTUNGroupRussian}
		if provider.group == ExternalSTUNGroupOptional && !includeOptional {
			continue
		}
		key := externalSTUNProviderKey(provider.address)
		if _, exists := seen[key]; exists {
			continue
		}
		seen[key] = struct{}{}
		switch provider.group {
		case ExternalSTUNGroupRussian:
			russian = append(russian, provider)
		case ExternalSTUNGroupOptional:
			optional = append(optional, provider)
		default:
			automatic = append(automatic, provider)
		}
	}
	for _, raw := range policy.CustomServers {
		declaredRussian := strings.HasPrefix(raw, "ru@")
		address := strings.TrimPrefix(raw, "ru@")
		key := externalSTUNProviderKey(address)
		if _, exists := seen[key]; exists {
			continue
		}
		seen[key] = struct{}{}
		p := externalSTUNProvider{address: address, russian: declaredRussian || knownRussianSTUNProvider(address), group: ExternalSTUNGroupOptional}
		if p.russian {
			p.group = ExternalSTUNGroupRussian
			russian = append(russian, p)
		} else if includeOptional {
			optional = append(optional, p)
		}
	}
	providers := append(automatic, optional...)
	if policy.AllowRussian && !policy.DenyRussian {
		providers = append(providers, russian...)
	}
	if policy.ProviderOnly != "" {
		selected := providers[:0]
		providerKey := externalSTUNEndpointKey(policy.ProviderOnly)
		for _, provider := range providers {
			if externalSTUNEndpointKey(provider.address) == providerKey {
				selected = append(selected, provider)
			}
		}
		providers = selected
	}
	return providers
}

func knownRussianSTUNProvider(endpoint string) bool {
	host, _, err := net.SplitHostPort(endpoint)
	if err != nil {
		return false
	}
	switch strings.ToLower(strings.TrimSuffix(host, ".")) {
	case "stun.sipnet.net", "stun.sipnet.ru", "mangosip.ru", "stun.rtc.yandex.net":
		return true
	default:
		return false
	}
}

func externalSTUNProviderKey(endpoint string) string {
	host, port, err := net.SplitHostPort(strings.TrimPrefix(endpoint, "ru@"))
	if err != nil {
		return strings.ToLower(endpoint)
	}
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	// Multiple public names for one operator are not independent providers.
	switch host {
	case "stun.l.google.com", "stun1.l.google.com":
		return "operator:google"
	case "stun.cloudflare.com":
		return "operator:cloudflare"
	case "stunserver2025.stunprotocol.org":
		return "operator:stunprotocol"
	case "stun.sipnet.net", "stun.sipnet.ru":
		return "operator:sipnet"
	case "mangosip.ru":
		return "operator:mango"
	case "stun.rtc.yandex.net":
		return "operator:yandex"
	}
	return net.JoinHostPort(host, port)
}

func externalSTUNEndpointKey(endpoint string) string {
	host, portText, err := net.SplitHostPort(strings.TrimPrefix(endpoint, "ru@"))
	if err != nil {
		return strings.ToLower(endpoint)
	}
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	port, err := strconv.Atoi(portText)
	if err != nil {
		return net.JoinHostPort(host, portText)
	}
	return net.JoinHostPort(host, strconv.Itoa(port))
}

func (s *externalSTUNState) preferRecentSuccess(providers []externalSTUNProvider, now time.Time) []externalSTUNProvider {
	ordered := slices.Clone(providers)
	s.mu.Lock()
	successes := make(map[string]time.Time, len(s.providerOK))
	for address, at := range s.providerOK {
		if !at.IsZero() && !now.Before(at) && now.Sub(at) <= externalSTUNSuccessWindow {
			successes[address] = at
		}
	}
	s.mu.Unlock()
	sort.SliceStable(ordered, func(i, j int) bool {
		if ordered[i].group != ordered[j].group {
			return externalSTUNGroupRank(ordered[i].group) < externalSTUNGroupRank(ordered[j].group)
		}
		iTime, jTime := successes[ordered[i].address], successes[ordered[j].address]
		if iTime.IsZero() != jTime.IsZero() {
			return !iTime.IsZero()
		}
		if !iTime.Equal(jTime) {
			return iTime.After(jTime)
		}
		return false
	})
	return ordered
}

func externalSTUNGroupRank(group ExternalSTUNProviderGroup) int {
	switch group {
	case ExternalSTUNGroupAutomatic:
		return 0
	case ExternalSTUNGroupOptional:
		return 1
	case ExternalSTUNGroupRussian:
		return 2
	default:
		return 1
	}
}

func resolveSTUNProvider(ctx context.Context, endpoint string) ([]netip.Addr, error) {
	host, _, err := net.SplitHostPort(strings.TrimPrefix(endpoint, "ru@"))
	if err != nil {
		return nil, err
	}
	if ip, err := netip.ParseAddr(host); err == nil {
		return []netip.Addr{ip.Unmap()}, nil
	}
	addresses, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
	if err != nil {
		return nil, err
	}
	if len(addresses) == 0 {
		return nil, errors.New("DNS returned no addresses")
	}
	return addresses, nil
}

func providerPort(endpoint string) uint16 {
	_, raw, _ := net.SplitHostPort(strings.TrimPrefix(endpoint, "ru@"))
	var port uint16
	_, _ = fmt.Sscan(raw, &port)
	return port
}
func packetConnFamily(address net.Addr) int {
	udp, ok := address.(*net.UDPAddr)
	if !ok {
		return 0
	}
	if udp.IP.To4() != nil {
		return 4
	}
	if udp.IP.To16() != nil {
		return 6
	}
	return 0
}

func (n *Node) providerCoolingDown(provider string, now time.Time) bool {
	n.externalSTUN.mu.Lock()
	defer n.externalSTUN.mu.Unlock()
	return now.Before(n.externalSTUN.providerNext[provider])
}
func (n *Node) noteProviderFailure(provider string, now time.Time) {
	n.externalSTUN.mu.Lock()
	n.externalSTUN.providerNext[provider] = now.Add(externalSTUNProviderBackoff)
	delete(n.externalSTUN.providerOK, provider)
	n.externalSTUN.mu.Unlock()
}
