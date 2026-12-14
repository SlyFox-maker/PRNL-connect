// Package iceconnectivity adapts pinned Pion ICE to PRNL's shared-socket
// dispatcher. It provides path checks only; callers must still authenticate
// the target with libp2p and complete the PRNL Invite proof.
package iceconnectivity

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"net"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	ice "github.com/pion/ice/v4"
	"github.com/pion/stun/v3"
	"github.com/pornaul/pornaul/internal/stunservice"
)

const (
	maxCandidates        = 16
	maxSTUNServers       = 4
	maxCandidateBytes    = 512
	maxCredentialBytes   = 256
	maxGatheringDuration = 8 * time.Second
	maxCheckingDuration  = 20 * time.Second
	stunGatherDuration   = 3 * time.Second
	maxBindingRequests   = uint16(7)
)

var (
	ErrClosed          = errors.New("ICE connectivity session is closed")
	ErrGathering       = errors.New("ICE candidate gathering has not completed")
	ErrCandidatesLimit = errors.New("ICE candidate count exceeds the session limit")
	ErrCheckStarted    = errors.New("ICE connectivity checks have already started")
)

// Config selects one existing PRNL shared QUIC UDP socket and its network
// generation. STUN servers are explicit, caller-approved endpoints; the engine
// does not select providers or perform external requests by itself.
type Config struct {
	Service           *stunservice.Service
	Socket            int
	NetworkGeneration uint64
	STUNServers       []string
	Role              Role
	// ValidateRemoteCandidate must apply the current PRNL endpoint policy to
	// each peer-supplied candidate before Pion can send a connectivity check.
	// NAT.6.2 does not duplicate or bypass that policy.
	ValidateRemoteCandidate func(ice.Candidate) error

	// includeLoopback exists for package-local tests only. Production callers
	// cannot enable loopback candidates through the exported configuration.
	includeLoopback bool
}

// Parameters are short-lived ICE signalling material. Password and candidates
// must not be logged or persisted. ICE credentials do not authenticate a PRNL
// identity or replace Invite proof.
type Parameters struct {
	UsernameFragment string
	Password         string
	Candidates       []string
	Role             Role
}

// Role is the preferred ICE role exchanged with session parameters. If both
// peers report the same preference, Session.Connect deterministically assigns
// complementary roles from the two unpredictable username fragments before
// Pion starts checks. Pion v4.0.10 drops same-role requests and does not repair
// conflicts itself.
type Role uint8

const (
	RoleUnspecified Role = iota
	RoleControlling
	RoleControlled
)

// CandidatePair records the Pion-nominated pair. It is evidence of ICE path
// connectivity only, not authenticated libp2p connectivity.
type CandidatePair struct {
	Local      string
	Remote     string
	LocalType  ice.CandidateType
	RemoteType ice.CandidateType
}

// PairChecks contains bounded counters for the nominated checklist pair.
// Pion v4.0.10 does not expose failed-pair history or retransmission counters
// through its public stats API; callers must not interpret missing values as 0.
type PairChecks struct {
	StatsAvailable    bool
	CountersAvailable bool
	State             string
	Nominated         bool
	RequestsSent      uint64
	RequestsReceived  uint64
	ResponsesSent     uint64
	ResponsesReceived uint64
}

// Result contains the ICE-nominated path. This is connectivity evidence only;
// PRNL will continue to use authenticated libp2p transports for application data.
type Result struct {
	Pair   CandidatePair
	Checks PairChecks
	Role   Role
}

// Session owns a Pion Agent and its Pion UDP mux over one dispatcher-managed
// shared socket. Closing its mux closes only the logical ICE endpoint; the
// dispatcher remains the sole owner of the shared raw receive queue.
type Session struct {
	mu        sync.Mutex
	cancel    context.CancelFunc
	done      chan struct{}
	closed    bool
	gathering bool
	gathered  bool
	checking  bool
	close     sync.Once

	local          Parameters
	localErr       error
	candidatesDone chan struct{}
	candidatesOnce sync.Once

	agent                 *ice.Agent
	mux                   *ice.UniversalUDPMuxDefault
	remoteCandidatePolicy func(ice.Candidate) error
}

// New opens a generation-bound dispatcher endpoint, then gives that logical
// PacketConn to Pion's maintained UniversalUDPMuxDefault. Pion owns its one
// reader of the logical queue; the PRNL dispatcher remains the only raw socket
// reader. No additional UDP socket is opened.
func New(parent context.Context, config Config) (*Session, error) {
	if parent == nil {
		parent = context.Background()
	}
	if config.Service == nil {
		return nil, errors.New("shared STUN service is required")
	}
	if config.Role != RoleControlling && config.Role != RoleControlled {
		return nil, errors.New("an explicit preferred ICE role is required")
	}
	if config.ValidateRemoteCandidate == nil {
		return nil, errors.New("the current PRNL remote-candidate policy is required")
	}
	if len(config.STUNServers) > maxSTUNServers {
		return nil, fmt.Errorf("at most %d STUN servers are allowed", maxSTUNServers)
	}
	servers, err := validateSTUNServers(config.STUNServers)
	if err != nil {
		return nil, err
	}
	if err := parent.Err(); err != nil {
		return nil, err
	}
	localAddr, err := config.Service.LocalAddr(config.Socket)
	if err != nil {
		return nil, err
	}
	if _, ok := localAddr.(*net.UDPAddr); !ok {
		return nil, errors.New("ICE requires an existing UDP shared socket")
	}
	ufrag, password, err := newCredentials()
	if err != nil {
		return nil, fmt.Errorf("generate ICE credentials: %w", err)
	}
	packetConn, err := config.Service.OpenICESession(parent, config.Socket, config.NetworkGeneration, ufrag)
	if err != nil {
		return nil, err
	}
	mux := ice.NewUniversalUDPMuxDefault(ice.UniversalUDPMuxParams{UDPConn: packetConn})
	candidateTypes := []ice.CandidateType{ice.CandidateTypeHost}
	if len(servers) > 0 {
		candidateTypes = append(candidateTypes, ice.CandidateTypeServerReflexive)
	}
	maxRequests := maxBindingRequests
	gatherTimeout := stunGatherDuration
	agent, err := ice.NewAgent(&ice.AgentConfig{
		LocalUfrag:         ufrag,
		LocalPwd:           password,
		Urls:               servers,
		UDPMux:             mux,
		UDPMuxSrflx:        mux,
		CandidateTypes:     candidateTypes,
		NetworkTypes:       []ice.NetworkType{ice.NetworkTypeUDP4, ice.NetworkTypeUDP6},
		MulticastDNSMode:   ice.MulticastDNSModeDisabled,
		MaxBindingRequests: &maxRequests,
		STUNGatherTimeout:  &gatherTimeout,
		IncludeLoopback:    config.includeLoopback,
	})
	if err != nil {
		_ = mux.Close()
		return nil, fmt.Errorf("create Pion ICE agent: %w", err)
	}
	ctx, cancel := context.WithCancel(parent)
	session := &Session{
		cancel: cancel, done: make(chan struct{}),
		local:          Parameters{UsernameFragment: ufrag, Password: password},
		candidatesDone: make(chan struct{}), agent: agent, mux: mux,
		remoteCandidatePolicy: config.ValidateRemoteCandidate,
	}
	if err := agent.OnCandidate(session.onCandidate); err != nil {
		_ = agent.GracefulClose()
		_ = mux.Close()
		cancel()
		return nil, fmt.Errorf("register Pion ICE candidate handler: %w", err)
	}
	session.local.Role = config.Role
	go func() {
		select {
		case <-ctx.Done():
			_ = session.Close()
		case <-packetConn.Done():
			// The dispatcher closes this generation-bound endpoint when the
			// network changes. Stop Pion workers and release its session state
			// instead of leaving keepalives attached to a stale socket epoch.
			_ = session.Close()
		case <-session.done:
		}
	}()
	return session, nil
}

// Gather starts Pion's bounded host and optional server-reflexive gathering.
// A STUN server is contacted only when explicitly supplied by the caller.
func (s *Session) Gather(ctx context.Context) (Parameters, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return Parameters{}, ErrClosed
	}
	if s.gathered {
		params := cloneParameters(s.local)
		s.mu.Unlock()
		return params, nil
	}
	if s.checking {
		s.mu.Unlock()
		return Parameters{}, ErrCheckStarted
	}
	startGathering := !s.gathering
	s.gathering = true
	s.mu.Unlock()

	bounded, cancel := withMaximum(ctx, maxGatheringDuration)
	defer cancel()
	if startGathering {
		if err := s.agent.GatherCandidates(); err != nil {
			_ = s.Close()
			return Parameters{}, fmt.Errorf("start ICE candidate gathering: %w", err)
		}
	}
	select {
	case <-s.candidatesDone:
	case <-bounded.Done():
		_ = s.Close()
		return Parameters{}, fmt.Errorf("ICE candidate gathering deadline: %w", bounded.Err())
	case <-s.done:
		return Parameters{}, ErrClosed
	}
	s.mu.Lock()
	s.gathering = false
	s.gathered = true
	localErr := s.localErr
	params := cloneParameters(s.local)
	s.mu.Unlock()
	if localErr != nil {
		_ = s.Close()
		return Parameters{}, localErr
	}
	if len(params.Candidates) == 0 {
		_ = s.Close()
		return Parameters{}, errors.New("ICE gathered no usable candidates")
	}
	return params, nil
}

// Connect adds a bounded remote candidate list after the configured PRNL
// endpoint-policy check, then runs Pion's RFC 8445 checks. Equal preferred
// roles are resolved deterministically before Pion starts; Pion handles the
// authenticated checks, triggered checks, peer-reflexive discovery, and
// nomination.
func (s *Session) Connect(ctx context.Context, remote Parameters) (*Result, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	remote = cloneParameters(remote)
	if err := ctx.Err(); err != nil {
		_ = s.Close()
		return nil, err
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil, ErrClosed
	}
	if !s.gathered {
		s.mu.Unlock()
		return nil, ErrGathering
	}
	if s.checking {
		s.mu.Unlock()
		return nil, ErrCheckStarted
	}
	if err := validateRemoteParameters(remote); err != nil {
		s.mu.Unlock()
		return nil, err
	}
	s.checking = true
	local := cloneParameters(s.local)
	role, err := resolveRole(local, remote)
	s.mu.Unlock()
	if err != nil {
		_ = s.Close()
		return nil, err
	}

	for _, encoded := range remote.Candidates {
		candidate, err := ice.UnmarshalCandidate(encoded)
		if err != nil {
			_ = s.Close()
			return nil, fmt.Errorf("parse remote ICE candidate: %w", err)
		}
		if err := validateCandidate(candidate); err != nil {
			_ = s.Close()
			return nil, err
		}
		if err := s.remoteCandidatePolicy(candidate); err != nil {
			_ = s.Close()
			return nil, fmt.Errorf("remote ICE candidate rejected by PRNL policy: %w", err)
		}
		if err := s.agent.AddRemoteCandidate(candidate); err != nil {
			_ = s.Close()
			return nil, fmt.Errorf("add remote ICE candidate: %w", err)
		}
	}
	bounded, cancel := withMaximum(ctx, maxCheckingDuration)
	defer cancel()
	if role == RoleControlling {
		_, err = s.agent.Dial(bounded, remote.UsernameFragment, remote.Password)
	} else {
		_, err = s.agent.Accept(bounded, remote.UsernameFragment, remote.Password)
	}
	if err != nil {
		_ = s.Close()
		return nil, fmt.Errorf("ICE connectivity checks failed: %w", err)
	}
	pair, err := s.agent.GetSelectedCandidatePair()
	if err != nil || pair == nil {
		_ = s.Close()
		if err != nil {
			return nil, fmt.Errorf("read nominated ICE candidate pair: %w", err)
		}
		return nil, errors.New("ICE connected without a nominated candidate pair")
	}
	checks := PairChecks{}
	for _, stats := range s.agent.GetCandidatePairsStats() {
		if stats.LocalCandidateID != pair.Local.ID() || stats.RemoteCandidateID != pair.Remote.ID() {
			continue
		}
		checks = PairChecks{StatsAvailable: true, CountersAvailable: true, State: stats.State.String(), Nominated: stats.Nominated,
			RequestsSent: stats.RequestsSent, RequestsReceived: stats.RequestsReceived,
			ResponsesSent: stats.ResponsesSent, ResponsesReceived: stats.ResponsesReceived}
		break
	}
	if !checks.StatsAvailable {
		if selected, ok := s.agent.GetSelectedCandidatePairStats(); ok &&
			selected.LocalCandidateID == pair.Local.ID() && selected.RemoteCandidateID == pair.Remote.ID() {
			checks = PairChecks{StatsAvailable: true, State: selected.State.String(), Nominated: selected.Nominated,
				ResponsesReceived: selected.ResponsesReceived}
		}
	}
	return &Result{Pair: CandidatePair{
		Local: pair.Local.Marshal(), Remote: pair.Remote.Marshal(),
		LocalType: pair.Local.Type(), RemoteType: pair.Remote.Type(),
	}, Checks: checks, Role: role}, nil
}

// Close stops Pion workers and closes the logical ICE endpoint without
// closing or replacing the dispatcher-owned raw socket.
func (s *Session) Close() error {
	var closeErr error
	s.close.Do(func() {
		s.mu.Lock()
		s.closed = true
		close(s.done)
		s.cancel()
		s.local.Password = ""
		s.local.UsernameFragment = ""
		s.local.Candidates = nil
		s.mu.Unlock()
		if s.agent != nil {
			closeErr = s.agent.GracefulClose()
		}
		if s.mux != nil {
			if err := s.mux.Close(); err != nil && closeErr == nil {
				closeErr = err
			}
		}
	})
	return closeErr
}

// Done closes when the caller cancels, the session is closed, or the shared
// socket's network generation is invalidated.
func (s *Session) Done() <-chan struct{} { return s.done }

func (s *Session) onCandidate(candidate ice.Candidate) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return
	}
	if candidate == nil {
		s.candidatesOnce.Do(func() { close(s.candidatesDone) })
		return
	}
	encoded := candidate.Marshal()
	if len(encoded) == 0 || len(encoded) > maxCandidateBytes {
		s.localErr = errors.New("ICE candidate exceeds the encoding limit")
		return
	}
	for _, existing := range s.local.Candidates {
		if existing == encoded {
			return
		}
	}
	if len(s.local.Candidates) >= maxCandidates {
		s.localErr = ErrCandidatesLimit
		return
	}
	s.local.Candidates = append(s.local.Candidates, encoded)
}

func validateSTUNServers(values []string) ([]*stun.URI, error) {
	servers := make([]*stun.URI, 0, len(values))
	for _, value := range values {
		if len(value) > maxCandidateBytes {
			return nil, errors.New("STUN server URI exceeds the size limit")
		}
		server, err := stun.ParseURI(value)
		if err != nil {
			return nil, fmt.Errorf("invalid STUN server URI: %w", err)
		}
		if server.Scheme != stun.SchemeTypeSTUN || server.Proto != stun.ProtoTypeUDP || server.Username != "" || server.Password != "" || server.Port < 1 || server.Port > 65535 {
			return nil, errors.New("only credential-free UDP STUN URIs are supported by the shared socket engine")
		}
		servers = append(servers, server)
	}
	return servers, nil
}

func newCredentials() (string, string, error) {
	var ufragBytes [12]byte
	var passwordBytes [24]byte
	if _, err := rand.Read(ufragBytes[:]); err != nil {
		return "", "", err
	}
	if _, err := rand.Read(passwordBytes[:]); err != nil {
		return "", "", err
	}
	return base64.RawURLEncoding.EncodeToString(ufragBytes[:]), base64.RawURLEncoding.EncodeToString(passwordBytes[:]), nil
}

func validateRemoteParameters(remote Parameters) error {
	if remote.Role != RoleControlling && remote.Role != RoleControlled {
		return errors.New("remote ICE role is invalid")
	}
	if !validCredential(remote.UsernameFragment, 3) || !validCredential(remote.Password, 16) || strings.Contains(remote.UsernameFragment, ":") {
		return errors.New("remote ICE credentials are invalid")
	}
	if len(remote.Candidates) == 0 || len(remote.Candidates) > maxCandidates {
		return fmt.Errorf("remote ICE candidate count must be between 1 and %d", maxCandidates)
	}
	for _, candidate := range remote.Candidates {
		if len(candidate) == 0 || len(candidate) > maxCandidateBytes {
			return errors.New("remote ICE candidate exceeds the size limit")
		}
	}
	return nil
}

func resolveRole(local, remote Parameters) (Role, error) {
	if local.UsernameFragment == remote.UsernameFragment {
		return RoleUnspecified, errors.New("ICE username fragment collision")
	}
	if local.Role != remote.Role {
		return local.Role, nil
	}
	if local.UsernameFragment > remote.UsernameFragment {
		return RoleControlling, nil
	}
	return RoleControlled, nil
}

func validateCandidate(candidate ice.Candidate) error {
	if candidate == nil || !candidate.NetworkType().IsUDP() || candidate.Component() != 1 {
		return errors.New("only UDP ICE candidates are supported")
	}
	ip := net.ParseIP(candidate.Address())
	if ip == nil || ip.IsUnspecified() || ip.IsMulticast() || candidate.Port() < 1 || candidate.Port() > 65535 {
		return errors.New("ICE candidate address is invalid")
	}
	switch candidate.Type() {
	case ice.CandidateTypeHost, ice.CandidateTypeServerReflexive, ice.CandidateTypePeerReflexive:
		return nil
	default:
		return errors.New("ICE relay candidates are outside this stage")
	}
}

func validCredential(value string, min int) bool {
	if !utf8.ValidString(value) || len(value) < min || len(value) > maxCredentialBytes {
		return false
	}
	for i := 0; i < len(value); i++ {
		if value[i] < 0x21 || value[i] > 0x7e {
			return false
		}
	}
	return true
}

func withMaximum(ctx context.Context, maximum time.Duration) (context.Context, context.CancelFunc) {
	if deadline, ok := ctx.Deadline(); ok && time.Until(deadline) <= maximum {
		return context.WithCancel(ctx)
	}
	return context.WithTimeout(ctx, maximum)
}

func cloneParameters(parameters Parameters) Parameters {
	parameters.Candidates = append([]string(nil), parameters.Candidates...)
	return parameters
}
