// Package control exchanges bounded node state over authenticated libp2p streams.
package control

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/libp2p/go-libp2p/core/host"
	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/libp2p/go-libp2p/core/protocol"
	"github.com/multiformats/go-multiaddr"
	"github.com/pornaul/pornaul/internal/netpolicy"
	"github.com/pornaul/pornaul/internal/networkclock"
)

const ProtocolID protocol.ID = "/pornaul/control/1.0.0"
const MaxMessageSize = 16 * 1024
const MaxStateEntries = 64
const streamTimeout = 5 * time.Second
const MaxRemoteStateCacheEntries = 256

const (
	maxObservationPeers        = 256
	maxObservationIDsPerPeer   = 4
	maxConcurrentObservations  = 2
	observationRequestCooldown = 15 * time.Second
	observationReplayLifetime  = time.Minute
	endpointObservationTTL     = 30 * time.Second
	timeObservationCooldown    = time.Minute
	timeObservationWindow      = time.Minute
	maxTimeObservationsWindow  = 8
	timeObservationReplayTTL   = time.Minute
	maxTimeObservationIDs      = 4
)

var ErrInvalidClockObservation = errors.New("invalid peer time observation")

// State is a peer's untrusted declaration of its current control capabilities.
type State struct {
	PeerID            string             `json:"peer_id"`
	Version           string             `json:"version"`
	Roles             []string           `json:"roles"`
	Capabilities      []string           `json:"capabilities"`
	ControlProtocols  []string           `json:"control_protocols"`
	ProxyProtocols    []string           `json:"proxy_protocols"`
	Transports        []string           `json:"transports,omitempty"`
	ListenAddresses   []string           `json:"listening_multiaddresses"`
	Revision          uint64             `json:"revision"`
	Incarnation       string             `json:"incarnation,omitempty"`
	Reachability      *ReachabilityState `json:"reachability,omitempty"`
	RelayServiceReady bool               `json:"relay_service_ready,omitempty"`
	STUN              *STUNState         `json:"stun,omitempty"`
}

// RemoteStateCacheSnapshot contains bounded aggregate diagnostics for the
// process-local cache. It never includes peer identities or state payloads.
type RemoteStateCacheSnapshot struct {
	Current           int    `json:"current"`
	Capacity          int    `json:"capacity"`
	CapacityRejected  uint64 `json:"capacity_rejected"`
	RevisionRejected  uint64 `json:"revision_rejected"`
	DisconnectCleared uint64 `json:"disconnect_cleared"`
	ShutdownCleared   uint64 `json:"shutdown_cleared"`
}

// STUNState is a bounded, untrusted declaration of optional UDP Binding service.
type STUNState struct {
	Supported    bool     `json:"supported"`
	ServiceReady bool     `json:"service_ready"`
	Candidates   []string `json:"candidates,omitempty"`
}

// ReachabilityState is a bounded, untrusted declaration about public access.
type ReachabilityState struct {
	Global          string    `json:"global"`
	IPv4            string    `json:"ipv4"`
	IPv6            string    `json:"ipv6"`
	Source          string    `json:"source"`
	UpdatedAt       time.Time `json:"updated_at"`
	PublicAddresses []string  `json:"public_addresses,omitempty"`
}

// EndpointObservation is an unverified view of the authenticated requester's
// active direct endpoint as seen by one connected peer. It is never proof of
// public reachability and is not a third-party address lookup.
type EndpointObservation struct {
	RequestID           string    `json:"request_id"`
	ObserverPeerID      string    `json:"observer_peer_id"`
	SubjectPeerID       string    `json:"subject_peer_id"`
	ObservedMultiaddr   string    `json:"observed_multiaddr"`
	Transport           string    `json:"transport"`
	AddressFamily       string    `json:"address_family"`
	ConnectionDirection string    `json:"connection_direction"`
	ConnectionType      string    `json:"connection_type"`
	ObservedAt          time.Time `json:"observed_at"`
}

// ClockRequest is a versioned request-side timestamp and local generation.
// The local monotonic send time is retained only by the requester.
type ClockRequest struct {
	SchemaVersion     uint8     `json:"schema_version"`
	WallSentAt        time.Time `json:"wall_sent_at"`
	NetworkGeneration uint64    `json:"network_generation"`
}

// ClockObservation carries the responder-side timestamps and monotonic
// processing duration for one request. It is untrusted time evidence.
type ClockObservation struct {
	SchemaVersion            uint8     `json:"schema_version"`
	RequesterPeerID          string    `json:"requester_peer_id"`
	ResponderPeerID          string    `json:"responder_peer_id"`
	WallSentAt               time.Time `json:"wall_sent_at"`
	ResponderReceivedAt      time.Time `json:"responder_received_at"`
	ResponderSentAt          time.Time `json:"responder_sent_at"`
	ResponderProcessingNS    int64     `json:"responder_processing_ns"`
	RequestNetworkGeneration uint64    `json:"request_network_generation"`
	ResponderGenerationStart uint64    `json:"responder_generation_start"`
	ResponderGenerationEnd   uint64    `json:"responder_generation_end"`
}

type ClockExchange struct {
	Observation                    ClockObservation
	RequestID                      string
	LocalWallReceivedAt            time.Time
	LocalElapsedSent               time.Duration
	LocalElapsedReceived           time.Duration
	LocalNetworkGenerationReceived uint64
	LocalClockEpochSent            uint64
	LocalClockEpochReceived        uint64
}

type message struct {
	Type             string               `json:"type"`
	PeerID           string               `json:"peer_id,omitempty"`
	RequestID        string               `json:"request_id,omitempty"`
	Observation      *EndpointObservation `json:"observation,omitempty"`
	ObservationError string               `json:"observation_error,omitempty"`
	ClockRequest     *ClockRequest        `json:"clock_request,omitempty"`
	ClockObservation *ClockObservation    `json:"clock_observation,omitempty"`
	ClockError       string               `json:"clock_error,omitempty"`
	State            *State               `json:"state,omitempty"`
	Peers            []PeerHint           `json:"peers,omitempty"`
	Routes           []RouteAdvertisement `json:"routes,omitempty"`
}

// Service manages control streams and a cache of validated remote declarations.
type Service struct {
	host                  host.Host
	version               string
	roles                 []string
	extraCapabilities     []string
	extraProtocols        []string
	revision              uint64
	incarnation           string
	reachability          ReachabilityState
	relayReady            bool
	stun                  *STUNState
	mu                    sync.RWMutex
	remote                map[peer.ID]State
	remoteConnections     map[peer.ID]map[string]struct{}
	remoteStateAdmission  func(peer.ID, State) bool
	remoteStateCacheStats RemoteStateCacheSnapshot
	notifier              *network.NotifyBundle
	closed                bool
	onState               func(peer.ID, State)
	provide               func() ([]PeerHint, []RouteAdvertisement)
	onExchange            func(peer.ID, []PeerHint, []RouteAdvertisement)
	limits                map[peer.ID]requestWindow
	observationLimits     map[peer.ID]observationWindow
	observationClientLast map[peer.ID]time.Time
	observeSem            chan struct{}
	clockContext          func() (networkclock.Point, uint64)
	clockClientLast       map[peer.ID]time.Duration
	clockServerLimits     map[peer.ID]clockRequestWindow
	clockClientStarts     []time.Duration
	clockServerStarts     []time.Duration
}

type observationWindow struct {
	lastAt time.Time
	seen   map[string]time.Time
}

type clockRequestWindow struct {
	lastElapsed time.Duration
	hasLast     bool
	seen        map[string]time.Duration
}

func New(h host.Host, version string, roles []string) *Service {
	clockSource := networkclock.NewSystemSource()
	s := &Service{host: h, version: version, roles: append([]string(nil), roles...), revision: 1, incarnation: rand.Text(), reachability: ReachabilityState{Global: "unknown", IPv4: "unknown", IPv6: "unknown", Source: "none"}, remote: make(map[peer.ID]State), remoteConnections: make(map[peer.ID]map[string]struct{}), remoteStateCacheStats: RemoteStateCacheSnapshot{Capacity: MaxRemoteStateCacheEntries}, limits: make(map[peer.ID]requestWindow), observationLimits: make(map[peer.ID]observationWindow), observationClientLast: make(map[peer.ID]time.Time), observeSem: make(chan struct{}, maxConcurrentObservations), clockClientLast: make(map[peer.ID]time.Duration), clockServerLimits: make(map[peer.ID]clockRequestWindow), clockContext: func() (networkclock.Point, uint64) { return clockSource.Point(), 0 }}
	s.notifier = &network.NotifyBundle{
		ConnectedF:    func(_ network.Network, conn network.Conn) { s.ConnectionOpened(conn) },
		DisconnectedF: func(_ network.Network, conn network.Conn) { s.ConnectionClosed(conn) },
	}
	h.Network().Notify(s.notifier)
	h.SetStreamHandler(ProtocolID, s.handle)
	return s
}

// ConfigureClock supplies the node's injectable local clock point and current
// network generation. It is called during startup before any observations.
func (s *Service) ConfigureClock(clockContext func() (networkclock.Point, uint64)) {
	if clockContext == nil {
		return
	}
	s.mu.Lock()
	s.clockContext = clockContext
	s.mu.Unlock()
}

// ConfigureRemoteStateAdmission installs a read-only high-water check. The
// caller can preserve revision validation in its bounded persistent Registry
// after this process-local live cache is cleared on disconnect.
func (s *Service) ConfigureRemoteStateAdmission(admit func(peer.ID, State) bool) {
	s.mu.Lock()
	s.remoteStateAdmission = admit
	s.mu.Unlock()
}

// ConnectionOpened records one authenticated live libp2p connection. The
// active-connection index mirrors the host's bounded connection set and is
// used only to decide when a peer's live state can be discarded.
func (s *Service) ConnectionOpened(conn network.Conn) {
	if conn == nil || conn.RemotePeer() == "" || conn.ID() == "" || conn.IsClosed() {
		return
	}
	s.connectionOpened(conn.RemotePeer(), conn.ID())
}

func (s *Service) connectionOpened(id peer.ID, connectionID string) {
	if id == "" || connectionID == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return
	}
	connections := s.remoteConnections[id]
	if connections == nil {
		connections = make(map[string]struct{})
		s.remoteConnections[id] = connections
	}
	connections[connectionID] = struct{}{}
}

// ConnectionClosed forgets live State only when the last authenticated
// connection for that peer has closed. Connection IDs make duplicate or
// delayed callbacks harmless across overlapping connections.
func (s *Service) ConnectionClosed(conn network.Conn) {
	if conn == nil || conn.RemotePeer() == "" || conn.ID() == "" {
		return
	}
	s.connectionClosed(conn.RemotePeer(), conn.ID())
}

func (s *Service) connectionClosed(id peer.ID, connectionID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	connections := s.remoteConnections[id]
	if connections == nil {
		return
	}
	if _, exists := connections[connectionID]; !exists {
		return
	}
	delete(connections, connectionID)
	if len(connections) != 0 {
		return
	}
	delete(s.remoteConnections, id)
	if _, exists := s.remote[id]; exists {
		delete(s.remote, id)
		s.remoteStateCacheStats.DisconnectCleared = incrementSaturating(s.remoteStateCacheStats.DisconnectCleared)
	}
}

// Close releases all process-local live remote State. Persistent Registry and
// route revision records are owned by the Node and are deliberately untouched.
func (s *Service) Close() {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.closed = true
	notifier := s.notifier
	s.mu.Unlock()
	if s.host != nil && notifier != nil {
		s.host.Network().StopNotify(notifier)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.remoteStateCacheStats.ShutdownCleared = incrementSaturating(s.remoteStateCacheStats.ShutdownCleared, uint64(len(s.remote)))
	s.remote = make(map[peer.ID]State)
	s.remoteConnections = make(map[peer.ID]map[string]struct{})
}

func incrementSaturating(value uint64, add ...uint64) uint64 {
	amount := uint64(1)
	if len(add) > 0 {
		amount = add[0]
	}
	if ^uint64(0)-value < amount {
		return ^uint64(0)
	}
	return value + amount
}

func (s *Service) LocalState() State {
	s.mu.RLock()
	roles := append([]string(nil), s.roles...)
	extraCapabilities := slices.Clone(s.extraCapabilities)
	extraProtocols := slices.Clone(s.extraProtocols)
	revision := s.revision
	reachability := s.reachability
	relayReady := s.relayReady
	var stunState *STUNState
	if s.stun != nil {
		copy := *s.stun
		copy.Candidates = slices.Clone(copy.Candidates)
		stunState = &copy
	}
	reachability.PublicAddresses = slices.Clone(reachability.PublicAddresses)
	s.mu.RUnlock()
	addresses := make([]string, 0, len(s.host.Addrs()))
	transports := map[string]bool{}
	for _, address := range s.host.Addrs() {
		addresses = append(addresses, address.Encapsulate(multiaddr.StringCast("/p2p/"+s.host.ID().String())).String())
		_, wsErr := address.ValueForProtocol(multiaddr.P_WS)
		_, tlsErr := address.ValueForProtocol(multiaddr.P_TLS)
		_, wssErr := address.ValueForProtocol(multiaddr.P_WSS)
		if wssErr == nil || wsErr == nil && tlsErr == nil {
			transports["libp2p-wss"] = true
		} else if _, err := address.ValueForProtocol(multiaddr.P_TCP); err == nil {
			transports["libp2p-tcp"] = true
		}
		if _, err := address.ValueForProtocol(multiaddr.P_QUIC_V1); err == nil {
			transports["libp2p-quic-v1"] = true
		}
	}
	transportList := make([]string, 0, len(transports))
	if transports["libp2p-tcp"] {
		transportList = append(transportList, "libp2p-tcp")
	}
	if transports["libp2p-wss"] {
		transportList = append(transportList, "libp2p-wss")
	}
	if transports["libp2p-quic-v1"] {
		transportList = append(transportList, "libp2p-quic-v1")
	}
	capabilities := []string{"dht", "ping", "control", "autonat-v2", "relay-client-v2"}
	if slices.Contains(roles, "relay") {
		capabilities = append(capabilities, "relay-service-v2")
	}
	if stunState != nil && stunState.Supported {
		capabilities = append(capabilities, "pornaul-stun-binding-v1")
	}
	capabilities = append(capabilities, extraCapabilities...)
	protocols := append([]string{string(ProtocolID)}, extraProtocols...)
	return State{PeerID: s.host.ID().String(), Version: s.version, Roles: roles, Capabilities: capabilities, ControlProtocols: protocols, ProxyProtocols: []string{}, Transports: transportList, ListenAddresses: addresses, Revision: revision, Incarnation: s.incarnation, Reachability: &reachability, RelayServiceReady: relayReady, STUN: stunState}
}

// AddSupport adds local protocol and capability declarations without exposing session data.
func (s *Service) AddSupport(capabilities, protocols []string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, value := range capabilities {
		if value != "" && !slices.Contains(s.extraCapabilities, value) {
			s.extraCapabilities = append(s.extraCapabilities, value)
		}
	}
	for _, value := range protocols {
		if value != "" && !slices.Contains(s.extraProtocols, value) {
			s.extraProtocols = append(s.extraProtocols, value)
		}
	}
}

// SetSTUNState updates the optional local service declaration and revision.
func (s *Service) SetSTUNState(state STUNState) (uint64, bool) {
	if len(state.Candidates) > 8 {
		state.Candidates = state.Candidates[:8]
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stun != nil && s.stun.Supported == state.Supported && s.stun.ServiceReady == state.ServiceReady && slices.Equal(s.stun.Candidates, state.Candidates) {
		return s.revision, false
	}
	copy := state
	copy.Candidates = slices.Clone(state.Candidates)
	s.stun = &copy
	s.revision++
	return s.revision, true
}

// SetRelayReady records observed service readiness separately from the role.
func (s *Service) SetRelayReady(ready bool) (uint64, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.relayReady == ready {
		return s.revision, false
	}
	s.relayReady = ready
	s.revision++
	return s.revision, true
}

// SetReachability commits a changed declaration without replacing the host or roles.
func (s *Service) SetReachability(value ReachabilityState) (uint64, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	old := s.reachability
	changed := old.Global != value.Global || old.IPv4 != value.IPv4 || old.IPv6 != value.IPv6 || !slices.Equal(old.PublicAddresses, value.PublicAddresses)
	value.PublicAddresses = slices.Clone(value.PublicAddresses)
	s.reachability = value
	if !changed {
		return s.revision, false
	}
	s.revision++
	return s.revision, true
}

// SetRoles publishes a committed local role change and increments the revision.
func (s *Service) SetRoles(roles []string) uint64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.roles = append([]string(nil), roles...)
	s.revision++
	return s.revision
}

// BumpRevision records a change to public state other than roles, such as addresses.
func (s *Service) BumpRevision() uint64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.revision++
	return s.revision
}

func (s *Service) RemoteState(id peer.ID) (State, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	state, ok := s.remote[id]
	return cloneState(state), ok
}

// RemoteStateCacheSnapshot returns only bounded aggregate cache information.
func (s *Service) RemoteStateCacheSnapshot() RemoteStateCacheSnapshot {
	s.mu.RLock()
	defer s.mu.RUnlock()
	result := s.remoteStateCacheStats
	result.Current = len(s.remote)
	result.Capacity = MaxRemoteStateCacheEntries
	return result
}

func cloneState(state State) State {
	state.Roles = slices.Clone(state.Roles)
	state.Capabilities = slices.Clone(state.Capabilities)
	state.ControlProtocols = slices.Clone(state.ControlProtocols)
	state.ProxyProtocols = slices.Clone(state.ProxyProtocols)
	state.Transports = slices.Clone(state.Transports)
	state.ListenAddresses = slices.Clone(state.ListenAddresses)
	if state.Reachability != nil {
		copy := *state.Reachability
		copy.PublicAddresses = slices.Clone(copy.PublicAddresses)
		state.Reachability = &copy
	}
	if state.STUN != nil {
		copy := *state.STUN
		copy.Candidates = slices.Clone(copy.Candidates)
		state.STUN = &copy
	}
	return state
}

func validSTUNCandidate(address multiaddr.Multiaddr) bool {
	if address == nil {
		return false
	}
	if _, err := address.ValueForProtocol(multiaddr.P_CIRCUIT); err == nil {
		return false
	}
	if _, err := address.ValueForProtocol(multiaddr.P_UDP); err != nil {
		return false
	}
	if _, err := address.ValueForProtocol(multiaddr.P_TCP); err == nil {
		return false
	}
	if _, err := address.ValueForProtocol(multiaddr.P_QUIC_V1); err == nil {
		return false
	}
	port, err := address.ValueForProtocol(multiaddr.P_UDP)
	if err != nil {
		return false
	}
	if value, err := address.ValueForProtocol(multiaddr.P_IP4); err == nil {
		return address.String() == fmt.Sprintf("/ip4/%s/udp/%s", value, port) && netpolicy.IsPublicMultiaddr(address)
	}
	if value, err := address.ValueForProtocol(multiaddr.P_IP6); err == nil {
		return address.String() == fmt.Sprintf("/ip6/%s/udp/%s", value, port) && netpolicy.IsPublicMultiaddr(address)
	}
	return false
}

// Fetch requests a fresh state and verifies it against the stream's authenticated peer.
func (s *Service) Fetch(ctx context.Context, id peer.ID) (State, error) {
	ctx, cancel := context.WithTimeout(ctx, streamTimeout)
	defer cancel()
	stream, err := s.host.NewStream(network.WithAllowLimitedConn(ctx, "control state"), id, ProtocolID)
	if err != nil {
		return State{}, err
	}
	defer stream.Close()
	if err := stream.SetDeadline(time.Now().Add(streamTimeout)); err != nil {
		return State{}, err
	}
	if err := writeMessage(stream, message{Type: "get_state", PeerID: s.host.ID().String()}); err != nil {
		return State{}, err
	}
	if err := stream.CloseWrite(); err != nil {
		return State{}, err
	}
	msg, err := readMessage(stream)
	if err != nil {
		return State{}, err
	}
	if msg.Type != "state" || msg.State == nil {
		return State{}, errors.New("unexpected control response")
	}
	if err := validateState(*msg.State, stream.Conn().RemotePeer()); err != nil {
		return State{}, err
	}
	result := s.acceptRemoteFromConn(stream.Conn(), *msg.State)
	switch result {
	case remoteStateStale:
		return State{}, errors.New("stale control state revision")
	case remoteStateDisconnected:
		return State{}, errors.New("control state connection closed before it could be accepted")
	case remoteStateServiceClosed:
		return State{}, errors.New("control service is closed")
	default:
		return cloneState(*msg.State), nil
	}
}

// ObserveEndpoint asks one already-connected peer to report the direct
// endpoint it currently sees for this node. The result is an unverified hint.
func (s *Service) ObserveEndpoint(ctx context.Context, id peer.ID) (EndpointObservation, network.Conn, error) {
	if ctx == nil || id == "" || id == s.host.ID() {
		return EndpointObservation{}, nil, errors.New("a connected remote peer and context are required")
	}
	var directConn network.Conn
	for _, conn := range s.host.Network().ConnsToPeer(id) {
		if conn != nil && !conn.IsClosed() && conn.RemotePeer() == id && !containsCircuit(conn.RemoteMultiaddr()) {
			directConn = conn
			break
		}
	}
	if directConn == nil {
		return EndpointObservation{}, nil, errors.New("peer-assisted observation requires an existing direct connection")
	}
	select {
	case s.observeSem <- struct{}{}:
		defer func() { <-s.observeSem }()
	case <-ctx.Done():
		return EndpointObservation{}, nil, ctx.Err()
	default:
		return EndpointObservation{}, nil, errors.New("peer-assisted observation concurrency limit reached")
	}
	if !s.allowObservationClientRequest(id, time.Now()) {
		return EndpointObservation{}, nil, errors.New("peer-assisted observation request is rate limited")
	}
	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return EndpointObservation{}, nil, fmt.Errorf("create observation request ID: %w", err)
	}
	requestID := hex.EncodeToString(nonce[:])
	requestCtx, cancel := context.WithTimeout(ctx, streamTimeout)
	defer cancel()
	streamCtx := network.WithAllowLimitedConn(requestCtx, "control endpoint observation")
	streamCtx = network.WithNoDial(streamCtx, "peer-assisted endpoint observation requires an existing connection")
	stream, err := s.host.NewStream(streamCtx, id, ProtocolID)
	if err != nil {
		return EndpointObservation{}, nil, err
	}
	defer stream.Close()
	if stream.Conn().RemotePeer() != id || containsCircuit(stream.Conn().RemoteMultiaddr()) {
		_ = stream.Reset()
		return EndpointObservation{}, nil, errors.New("observation request did not use the authenticated direct peer connection")
	}
	deadline := time.Now().Add(streamTimeout)
	if ctxDeadline, ok := ctx.Deadline(); ok && ctxDeadline.Before(deadline) {
		deadline = ctxDeadline
	}
	if err := stream.SetDeadline(deadline); err != nil {
		return EndpointObservation{}, nil, err
	}
	stopCancel := context.AfterFunc(ctx, func() { _ = stream.Reset() })
	defer stopCancel()
	if err := writeMessage(stream, message{Type: "observe_endpoint", PeerID: s.host.ID().String(), RequestID: requestID}); err != nil {
		return EndpointObservation{}, nil, err
	}
	if err := stream.CloseWrite(); err != nil {
		return EndpointObservation{}, nil, err
	}
	response, err := readMessage(stream)
	if err != nil {
		return EndpointObservation{}, nil, err
	}
	if response.Type != "observation_result" || response.RequestID != requestID {
		return EndpointObservation{}, nil, errors.New("unexpected or mismatched endpoint observation response")
	}
	if response.ObservationError != "" {
		if response.Observation != nil || response.State != nil || response.PeerID != "" || len(response.Peers) != 0 || len(response.Routes) != 0 {
			return EndpointObservation{}, nil, errors.New("invalid endpoint observation error response")
		}
		if !validObservationError(response.ObservationError) {
			return EndpointObservation{}, nil, errors.New("peer returned an invalid endpoint observation error")
		}
		return EndpointObservation{}, nil, fmt.Errorf("peer observation unavailable: %s", response.ObservationError)
	}
	if response.Observation == nil || response.State != nil || response.PeerID != "" || len(response.Peers) != 0 || len(response.Routes) != 0 {
		return EndpointObservation{}, nil, errors.New("endpoint observation response is empty")
	}
	if err := validateEndpointObservation(*response.Observation, requestID, id, s.host.ID(), time.Now()); err != nil {
		return EndpointObservation{}, nil, err
	}
	return *response.Observation, stream.Conn(), nil
}

// ObserveTime performs one bounded four-timestamp measurement over an
// already-established authenticated connection. It never dials a peer.
func (s *Service) ObserveTime(ctx context.Context, id peer.ID) (ClockExchange, error) {
	if ctx == nil || id == "" || id == s.host.ID() {
		return ClockExchange{}, errors.New("a connected remote peer and context are required")
	}
	connected := false
	for _, conn := range s.host.Network().ConnsToPeer(id) {
		if conn != nil && !conn.IsClosed() && conn.RemotePeer() == id {
			connected = true
			break
		}
	}
	if !connected {
		return ClockExchange{}, errors.New("peer time observation requires an existing authenticated connection")
	}
	select {
	case s.observeSem <- struct{}{}:
		defer func() { <-s.observeSem }()
	case <-ctx.Done():
		return ClockExchange{}, ctx.Err()
	default:
		return ClockExchange{}, errors.New("peer time observation concurrency limit reached")
	}
	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return ClockExchange{}, fmt.Errorf("create time observation request ID: %w", err)
	}
	requestID := hex.EncodeToString(nonce[:])
	requestCtx, cancel := context.WithTimeout(ctx, streamTimeout)
	defer cancel()
	streamCtx := network.WithAllowLimitedConn(requestCtx, "peer time observation")
	streamCtx = network.WithNoDial(streamCtx, "peer time observation requires an existing connection")
	stream, err := s.host.NewStream(streamCtx, id, ProtocolID)
	if err != nil {
		return ClockExchange{}, err
	}
	defer stream.Close()
	if stream.Conn().RemotePeer() != id {
		_ = stream.Reset()
		return ClockExchange{}, errors.New("time observation used an unexpected authenticated peer")
	}
	deadline := time.Now().Add(streamTimeout)
	if ctxDeadline, ok := ctx.Deadline(); ok && ctxDeadline.Before(deadline) {
		deadline = ctxDeadline
	}
	if err := stream.SetDeadline(deadline); err != nil {
		return ClockExchange{}, err
	}
	stopCancel := context.AfterFunc(ctx, func() { _ = stream.Reset() })
	defer stopCancel()
	sent, generation := s.currentClockContext()
	if err := s.allowClockClientRequest(id, sent.Elapsed); err != nil {
		_ = stream.Reset()
		return ClockExchange{}, err
	}
	request := ClockRequest{SchemaVersion: 1, WallSentAt: sent.Wall, NetworkGeneration: generation}
	if err := writeMessage(stream, message{Type: "time_observe", PeerID: s.host.ID().String(), RequestID: requestID, ClockRequest: &request}); err != nil {
		return ClockExchange{}, err
	}
	if err := stream.CloseWrite(); err != nil {
		return ClockExchange{}, err
	}
	response, err := readMessage(stream)
	if err != nil {
		return ClockExchange{}, err
	}
	received, receivedGeneration := s.currentClockContext()
	if response.RequestID != requestID || response.PeerID != id.String() {
		return ClockExchange{}, fmt.Errorf("%w: response identity or request ID mismatch", ErrInvalidClockObservation)
	}
	if response.Type == "time_observation_error" {
		if response.ClockObservation != nil || response.ClockRequest != nil || response.ClockError == "" || response.State != nil || response.Observation != nil || response.ObservationError != "" || len(response.Peers) != 0 || len(response.Routes) != 0 || !validClockError(response.ClockError) {
			return ClockExchange{}, fmt.Errorf("%w: malformed error response", ErrInvalidClockObservation)
		}
		if response.ClockError == "clock-unstable" {
			return ClockExchange{}, fmt.Errorf("%w: responder clock is unstable", ErrInvalidClockObservation)
		}
		return ClockExchange{}, fmt.Errorf("peer time observation unavailable: %s", response.ClockError)
	}
	if response.Type != "time_observation" || response.ClockObservation == nil || response.ClockRequest != nil || response.ClockError != "" || response.State != nil || response.Observation != nil || response.ObservationError != "" || len(response.Peers) != 0 || len(response.Routes) != 0 {
		return ClockExchange{}, fmt.Errorf("%w: unexpected or malformed response", ErrInvalidClockObservation)
	}
	observation := *response.ClockObservation
	if observation.SchemaVersion != 1 || observation.RequesterPeerID != s.host.ID().String() || observation.ResponderPeerID != id.String() || !observation.WallSentAt.Equal(sent.Wall) || observation.RequestNetworkGeneration != generation {
		return ClockExchange{}, fmt.Errorf("%w: response identity, schema, timestamp, or request generation mismatch", ErrInvalidClockObservation)
	}
	if receivedGeneration != generation || observation.ResponderGenerationStart != observation.ResponderGenerationEnd {
		return ClockExchange{}, networkclock.ErrStaleNetworkGeneration
	}
	if observation.ResponderProcessingNS < 0 || observation.ResponderProcessingNS > int64(streamTimeout) {
		return ClockExchange{}, fmt.Errorf("%w: invalid monotonic processing duration", ErrInvalidClockObservation)
	}
	return ClockExchange{
		Observation: observation, RequestID: requestID,
		LocalWallReceivedAt: received.Wall,
		LocalElapsedSent:    sent.Elapsed, LocalElapsedReceived: received.Elapsed,
		LocalNetworkGenerationReceived: receivedGeneration,
		LocalClockEpochSent:            sent.Epoch, LocalClockEpochReceived: received.Epoch,
	}, nil
}

func validClockError(reason string) bool {
	switch reason {
	case "busy", "rate-limited", "network-changed", "clock-unstable", "unsupported":
		return true
	default:
		return false
	}
}

func (s *Service) currentClockContext() (networkclock.Point, uint64) {
	s.mu.RLock()
	clockContext := s.clockContext
	s.mu.RUnlock()
	if clockContext == nil {
		return networkclock.Point{Wall: time.Now()}, 0
	}
	return clockContext()
}

func validObservationError(reason string) bool {
	switch reason {
	case "not-direct", "unsupported-transport", "non-literal-endpoint", "unknown-connection-direction", "invalid-endpoint", "busy":
		return true
	default:
		return false
	}
}

func validateEndpointObservation(observation EndpointObservation, requestID string, observer, subject peer.ID, now time.Time) error {
	if observation.RequestID != requestID || observation.ObserverPeerID != observer.String() || observation.SubjectPeerID != subject.String() {
		return errors.New("endpoint observation identity or request ID mismatch")
	}
	if observation.ConnectionType != "direct" || observation.ConnectionDirection != "inbound" && observation.ConnectionDirection != "outbound" {
		return errors.New("endpoint observation connection metadata is invalid")
	}
	if observation.Transport != "tcp" && observation.Transport != "quic-v1" {
		return errors.New("endpoint observation transport is unsupported")
	}
	address, err := multiaddr.NewMultiaddr(observation.ObservedMultiaddr)
	if err != nil || containsCircuit(address) {
		return errors.New("endpoint observation multiaddress is invalid or relayed")
	}
	var family, ip string
	if ip, err = address.ValueForProtocol(multiaddr.P_IP4); err == nil {
		family = "ipv4"
	} else if ip, err = address.ValueForProtocol(multiaddr.P_IP6); err == nil {
		family = "ipv6"
	} else {
		return errors.New("endpoint observation must use a literal IP address")
	}
	if family != observation.AddressFamily {
		return errors.New("endpoint observation address family does not match its multiaddress")
	}
	want := ""
	if observation.Transport == "tcp" {
		port, portErr := address.ValueForProtocol(multiaddr.P_TCP)
		if validEndpointPort(port, portErr) {
			want = fmt.Sprintf("/%s/%s/tcp/%s", map[string]string{"ipv4": "ip4", "ipv6": "ip6"}[family], ip, port)
		}
	} else {
		port, portErr := address.ValueForProtocol(multiaddr.P_UDP)
		if validEndpointPort(port, portErr) {
			want = fmt.Sprintf("/%s/%s/udp/%s/quic-v1", map[string]string{"ipv4": "ip4", "ipv6": "ip6"}[family], ip, port)
		}
	}
	if want == "" || address.String() != want {
		return errors.New("endpoint observation address does not match its declared transport")
	}
	if observation.ObservedAt.IsZero() || observation.ObservedAt.After(now.Add(2*time.Minute)) || now.Sub(observation.ObservedAt) > endpointObservationTTL {
		return errors.New("endpoint observation is stale or has an invalid timestamp")
	}
	return nil
}

func validEndpointPort(port string, err error) bool {
	if err != nil {
		return false
	}
	value, err := strconv.ParseUint(port, 10, 16)
	return err == nil && value > 0
}

func containsCircuit(address multiaddr.Multiaddr) bool {
	if address == nil {
		return false
	}
	_, err := address.ValueForProtocol(multiaddr.P_CIRCUIT)
	return err == nil
}

func observedEndpoint(conn network.Conn, requestID string, now time.Time) (EndpointObservation, string) {
	if conn == nil || conn.RemotePeer() == "" || containsCircuit(conn.RemoteMultiaddr()) {
		return EndpointObservation{}, "not-direct"
	}
	address := conn.RemoteMultiaddr()
	base, _ := peer.SplitAddr(address)
	if base != nil {
		address = base
	}
	transport := ""
	if _, err := address.ValueForProtocol(multiaddr.P_TCP); err == nil {
		transport = "tcp"
	} else if _, err := address.ValueForProtocol(multiaddr.P_QUIC_V1); err == nil {
		transport = "quic-v1"
	} else {
		return EndpointObservation{}, "unsupported-transport"
	}
	family := ""
	if _, err := address.ValueForProtocol(multiaddr.P_IP4); err == nil {
		family = "ipv4"
	} else if _, err := address.ValueForProtocol(multiaddr.P_IP6); err == nil {
		family = "ipv6"
	} else {
		return EndpointObservation{}, "non-literal-endpoint"
	}
	direction := ""
	switch conn.Stat().Direction {
	case network.DirInbound:
		direction = "inbound"
	case network.DirOutbound:
		direction = "outbound"
	default:
		return EndpointObservation{}, "unknown-connection-direction"
	}
	observation := EndpointObservation{
		RequestID: requestID, ObserverPeerID: conn.LocalPeer().String(), SubjectPeerID: conn.RemotePeer().String(),
		ObservedMultiaddr: address.String(), Transport: transport, AddressFamily: family,
		ConnectionDirection: direction, ConnectionType: "direct", ObservedAt: now,
	}
	if err := validateEndpointObservation(observation, requestID, conn.LocalPeer(), conn.RemotePeer(), now); err != nil {
		return EndpointObservation{}, "invalid-endpoint"
	}
	return observation, ""
}

func (s *Service) allowObservationRequest(id peer.ID, requestID string) bool {
	return s.allowObservationRequestAt(id, requestID, time.Now())
}

func (s *Service) allowObservationRequestAt(id peer.ID, requestID string, now time.Time) bool {
	if len(requestID) != 32 {
		return false
	}
	if _, err := hex.DecodeString(requestID); err != nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for peerID, state := range s.observationLimits {
		for request, expires := range state.seen {
			if !now.Before(expires) {
				delete(state.seen, request)
			}
		}
		if len(state.seen) == 0 && now.Sub(state.lastAt) >= observationReplayLifetime {
			delete(s.observationLimits, peerID)
		} else {
			s.observationLimits[peerID] = state
		}
	}
	state, exists := s.observationLimits[id]
	if !exists && len(s.observationLimits) >= maxObservationPeers {
		return false
	}
	if !exists {
		state = observationWindow{seen: make(map[string]time.Time)}
	}
	if !state.lastAt.IsZero() && now.Sub(state.lastAt) < observationRequestCooldown {
		return false
	}
	if _, replay := state.seen[requestID]; replay {
		return false
	}
	state.seen[requestID] = now.Add(observationReplayLifetime)
	state.lastAt = now
	if len(state.seen) > maxObservationIDsPerPeer {
		var oldestID string
		var oldest time.Time
		for candidate, expires := range state.seen {
			if oldestID == "" || expires.Before(oldest) {
				oldestID, oldest = candidate, expires
			}
		}
		delete(state.seen, oldestID)
	}
	s.observationLimits[id] = state
	return true
}

func (s *Service) allowObservationClientRequest(id peer.ID, now time.Time) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for peerID, at := range s.observationClientLast {
		if now.Sub(at) >= observationReplayLifetime {
			delete(s.observationClientLast, peerID)
		}
	}
	last, exists := s.observationClientLast[id]
	if exists && now.Sub(last) < observationRequestCooldown {
		return false
	}
	if !exists && len(s.observationClientLast) >= maxObservationPeers {
		return false
	}
	s.observationClientLast[id] = now
	return true
}

func (s *Service) handle(stream network.Stream) {
	defer stream.Close()
	if err := stream.SetDeadline(time.Now().Add(streamTimeout)); err != nil {
		return
	}
	msg, err := readMessage(stream)
	remote := stream.Conn().RemotePeer()
	if err != nil || msg.PeerID != remote.String() || !s.allow(remote) {
		_ = stream.Reset()
		return
	}
	var response message
	switch msg.Type {
	case "get_state":
		if msg.State != nil || msg.Observation != nil || msg.RequestID != "" || msg.ObservationError != "" || msg.ClockRequest != nil || msg.ClockObservation != nil || msg.ClockError != "" || len(msg.Peers) != 0 || len(msg.Routes) != 0 {
			_ = stream.Reset()
			return
		}
		response = message{Type: "state", State: ptr(s.LocalState())}
	case "observe_endpoint":
		if msg.State != nil || msg.Observation != nil || msg.ObservationError != "" || msg.ClockRequest != nil || msg.ClockObservation != nil || msg.ClockError != "" || len(msg.Peers) != 0 || len(msg.Routes) != 0 {
			_ = stream.Reset()
			return
		}
		response = message{Type: "observation_result", RequestID: msg.RequestID}
		select {
		case s.observeSem <- struct{}{}:
			if !s.allowObservationRequest(remote, msg.RequestID) {
				<-s.observeSem
				_ = stream.Reset()
				return
			}
			observation, reason := observedEndpoint(stream.Conn(), msg.RequestID, time.Now())
			<-s.observeSem
			response.ObservationError = reason
			if reason == "" {
				response.Observation = &observation
			}
		default:
			response.ObservationError = "busy"
		}
	case "time_observe":
		if msg.ClockRequest == nil || !validControlRequestID(msg.RequestID) || msg.ClockObservation != nil || msg.ClockError != "" || msg.State != nil || msg.Observation != nil || msg.ObservationError != "" || len(msg.Peers) != 0 || len(msg.Routes) != 0 {
			_ = stream.Reset()
			return
		}
		response = s.handleTimeObservation(stream, msg)
	case "state_changed", "sync":
		if msg.RequestID != "" || msg.Observation != nil || msg.ObservationError != "" || msg.ClockRequest != nil || msg.ClockObservation != nil || msg.ClockError != "" || msg.State == nil || validateState(*msg.State, remote) != nil || !validExchange(msg.Peers, msg.Routes) {
			_ = stream.Reset()
			return
		}
		if msg.Type == "state_changed" && (len(msg.Peers) != 0 || len(msg.Routes) != 0) {
			_ = stream.Reset()
			return
		}
		_ = s.acceptRemoteFromConn(stream.Conn(), *msg.State)
		s.mu.RLock()
		onExchange, provide := s.onExchange, s.provide
		s.mu.RUnlock()
		if onExchange != nil {
			onExchange(remote, msg.Peers, msg.Routes)
		}
		response = message{Type: "ack"}
		if msg.Type == "sync" {
			response = message{Type: "sync_result", State: ptr(s.LocalState())}
			if provide != nil {
				response.Peers, response.Routes = provide()
			}
		}
	default:
		_ = stream.Reset()
		return
	}
	if err := writeMessage(stream, response); err != nil {
		_ = stream.Reset()
		return
	}
	_ = stream.CloseWrite()
}

func (s *Service) handleTimeObservation(stream network.Stream, request message) message {
	if request.ClockRequest == nil || request.ClockRequest.SchemaVersion != 1 || !validControlRequestID(request.RequestID) || !validClockTimestamp(request.ClockRequest.WallSentAt) {
		return clockObservationError(s.host.ID().String(), request.RequestID, "unsupported")
	}
	select {
	case s.observeSem <- struct{}{}:
		defer func() { <-s.observeSem }()
	default:
		return clockObservationError(s.host.ID().String(), request.RequestID, "busy")
	}
	start, generationStart := s.currentClockContext()
	remote := stream.Conn().RemotePeer()
	if err := s.allowClockServerRequest(remote, request.RequestID, start.Elapsed); err != nil {
		return clockObservationError(s.host.ID().String(), request.RequestID, "rate-limited")
	}
	end, generationEnd := s.currentClockContext()
	processing := end.Elapsed - start.Elapsed
	remoteWallProcessing := end.Wall.Sub(start.Wall)
	if processing < 0 || processing > streamTimeout || absControlDuration(remoteWallProcessing-processing) > networkclock.DefaultJumpThreshold {
		return clockObservationError(s.host.ID().String(), request.RequestID, "clock-unstable")
	}
	if generationStart != generationEnd {
		return clockObservationError(s.host.ID().String(), request.RequestID, "network-changed")
	}
	observation := &ClockObservation{
		SchemaVersion:   1,
		RequesterPeerID: remote.String(), ResponderPeerID: s.host.ID().String(),
		WallSentAt:          request.ClockRequest.WallSentAt,
		ResponderReceivedAt: start.Wall, ResponderSentAt: end.Wall,
		ResponderProcessingNS:    int64(processing),
		RequestNetworkGeneration: request.ClockRequest.NetworkGeneration,
		ResponderGenerationStart: generationStart,
		ResponderGenerationEnd:   generationEnd,
	}
	return message{Type: "time_observation", PeerID: s.host.ID().String(), RequestID: request.RequestID, ClockObservation: observation}
}

func clockObservationError(peerID, requestID, reason string) message {
	return message{Type: "time_observation_error", PeerID: peerID, RequestID: requestID, ClockError: reason}
}

func validControlRequestID(value string) bool {
	if len(value) != 32 || value != strings.ToLower(value) {
		return false
	}
	_, err := hex.DecodeString(value)
	return err == nil
}

func validClockTimestamp(value time.Time) bool {
	return !value.IsZero() && value.Year() >= 1970 && value.Year() <= 9999
}

func absControlDuration(value time.Duration) time.Duration {
	if value < 0 {
		if value == time.Duration(-1<<63) {
			return time.Duration(1<<63 - 1)
		}
		return -value
	}
	return value
}

func (s *Service) allowClockClientRequest(id peer.ID, elapsed time.Duration) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for peerID, last := range s.clockClientLast {
		if elapsed >= last && elapsed-last >= 10*time.Minute {
			delete(s.clockClientLast, peerID)
		}
	}
	if previous, exists := s.clockClientLast[id]; exists {
		if elapsed < previous || elapsed-previous < timeObservationCooldown {
			return errors.New("peer time observation is rate limited")
		}
	} else if len(s.clockClientLast) >= maxObservationPeers {
		return errors.New("peer time observation peer limit reached")
	}
	s.clockClientStarts = pruneElapsedWindow(s.clockClientStarts, elapsed, timeObservationWindow)
	if len(s.clockClientStarts) >= maxTimeObservationsWindow {
		return errors.New("global peer time observation rate limit reached")
	}
	s.clockClientLast[id] = elapsed
	s.clockClientStarts = append(s.clockClientStarts, elapsed)
	return nil
}

func (s *Service) allowClockServerRequest(id peer.ID, requestID string, elapsed time.Duration) error {
	if !validControlRequestID(requestID) {
		return errors.New("invalid peer time observation request ID")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for peerID, state := range s.clockServerLimits {
		for seenID, expires := range state.seen {
			if elapsed >= expires {
				delete(state.seen, seenID)
			}
		}
		if len(state.seen) == 0 && elapsed >= state.lastElapsed && elapsed-state.lastElapsed >= 10*time.Minute {
			delete(s.clockServerLimits, peerID)
		} else {
			s.clockServerLimits[peerID] = state
		}
	}
	state, exists := s.clockServerLimits[id]
	if !exists && len(s.clockServerLimits) >= maxObservationPeers {
		return errors.New("peer time observation peer limit reached")
	}
	if !exists {
		state = clockRequestWindow{seen: make(map[string]time.Duration)}
	}
	if previous, replay := state.seen[requestID]; replay && elapsed < previous {
		return errors.New("peer time observation request replayed")
	} else if replay {
		return errors.New("peer time observation request replayed")
	}
	if state.hasLast && (elapsed < state.lastElapsed || elapsed-state.lastElapsed < timeObservationCooldown) {
		return errors.New("peer time observation is rate limited")
	}
	s.clockServerStarts = pruneElapsedWindow(s.clockServerStarts, elapsed, timeObservationWindow)
	if len(s.clockServerStarts) >= maxTimeObservationsWindow {
		return errors.New("global peer time observation rate limit reached")
	}
	state.lastElapsed = elapsed
	state.hasLast = true
	state.seen[requestID] = elapsed + timeObservationReplayTTL
	for len(state.seen) > maxTimeObservationIDs {
		var oldest string
		var oldestAt time.Duration
		for candidate, expires := range state.seen {
			if oldest == "" || expires < oldestAt {
				oldest, oldestAt = candidate, expires
			}
		}
		delete(state.seen, oldest)
	}
	s.clockServerLimits[id] = state
	s.clockServerStarts = append(s.clockServerStarts, elapsed)
	return nil
}

func pruneElapsedWindow(values []time.Duration, now time.Duration, window time.Duration) []time.Duration {
	kept := values[:0]
	for _, value := range values {
		if now >= value && now-value < window {
			kept = append(kept, value)
		}
	}
	return kept
}

func ptr(value State) *State { return &value }

func writeMessage(w io.Writer, msg message) error {
	data, err := json.Marshal(msg)
	if err != nil {
		return err
	}
	if len(data) > MaxMessageSize {
		return errors.New("control message too large")
	}
	_, err = w.Write(data)
	return err
}

func readMessage(r io.Reader) (message, error) {
	data, err := io.ReadAll(io.LimitReader(r, MaxMessageSize+1))
	if err != nil {
		return message{}, err
	}
	if len(data) > MaxMessageSize {
		return message{}, errors.New("control message too large")
	}
	var msg message
	if err := json.Unmarshal(data, &msg); err != nil {
		return message{}, fmt.Errorf("invalid control JSON: %w", err)
	}
	return msg, nil
}

func validateState(state State, remote peer.ID) error {
	if state.PeerID != remote.String() {
		return errors.New("claimed Peer ID does not match authenticated connection")
	}
	if state.Version == "" || len(state.Version) > 64 || state.Revision == 0 || len(state.Roles) == 0 {
		return errors.New("invalid control state metadata")
	}
	if len(state.Incarnation) > 64 {
		return errors.New("invalid incarnation")
	}
	for _, list := range [][]string{state.Roles, state.Capabilities, state.ControlProtocols, state.ProxyProtocols, state.Transports, state.ListenAddresses} {
		if len(list) > MaxStateEntries {
			return errors.New("too many control state entries")
		}
		for _, value := range list {
			if value == "" || len(value) > 512 {
				return errors.New("invalid control state entry")
			}
		}
	}
	for _, raw := range state.ListenAddresses {
		addr, err := multiaddr.NewMultiaddr(raw)
		if err != nil {
			return fmt.Errorf("invalid listening multiaddress: %w", err)
		}
		info, err := peer.AddrInfoFromP2pAddr(addr)
		if err != nil || info.ID != remote {
			return errors.New("listening multiaddress does not match authenticated peer")
		}
	}
	if state.Reachability != nil {
		if err := validateReachability(*state.Reachability, remote); err != nil {
			return err
		}
	}
	if state.STUN != nil {
		if len(state.STUN.Candidates) > 8 {
			return errors.New("too many STUN candidates")
		}
		if state.STUN.ServiceReady && !state.STUN.Supported {
			return errors.New("STUN service readiness requires STUN support")
		}
		for _, raw := range state.STUN.Candidates {
			addr, err := multiaddr.NewMultiaddr(raw)
			if err != nil || !validSTUNCandidate(addr) {
				return errors.New("invalid STUN UDP candidate")
			}
		}
	}
	if state.RelayServiceReady && !slices.Contains(state.Roles, "relay") {
		return errors.New("relay readiness requires an active relay role")
	}
	return nil
}

func validateReachability(value ReachabilityState, remote peer.ID) error {
	validStatus := func(status string) bool { return status == "unknown" || status == "public" || status == "private" }
	validSource := value.Source == "none" || value.Source == "stale" || value.Source == "autonat-v1" || value.Source == "autonat-v2"
	if !validStatus(value.Global) || !validStatus(value.IPv4) || !validStatus(value.IPv6) || !validSource || len(value.PublicAddresses) > 16 || value.UpdatedAt.After(time.Now().Add(time.Minute)) {
		return errors.New("invalid reachability declaration")
	}
	for _, raw := range value.PublicAddresses {
		if len(raw) > 512 {
			return errors.New("public address is too long")
		}
		address, err := multiaddr.NewMultiaddr(raw)
		if err != nil || !netpolicy.IsPublicMultiaddr(address) {
			return errors.New("invalid public address declaration")
		}
		if _, err := address.ValueForProtocol(multiaddr.P_CIRCUIT); err == nil {
			return errors.New("relayed address is not direct public reachability")
		}
		info, err := peer.AddrInfoFromP2pAddr(address)
		if err != nil || info.ID != remote || len(info.Addrs) != 1 {
			return errors.New("public address does not match authenticated peer")
		}
		if _, err4 := info.Addrs[0].ValueForProtocol(multiaddr.P_IP4); err4 != nil {
			if _, err6 := info.Addrs[0].ValueForProtocol(multiaddr.P_IP6); err6 != nil {
				return errors.New("public address requires an IP literal")
			}
		}
	}
	return nil
}
