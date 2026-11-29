// Package control exchanges bounded node state over authenticated libp2p streams.
package control

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"slices"
	"sync"
	"time"

	"github.com/libp2p/go-libp2p/core/host"
	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/libp2p/go-libp2p/core/protocol"
	"github.com/multiformats/go-multiaddr"
	manet "github.com/multiformats/go-multiaddr/net"
)

const ProtocolID protocol.ID = "/pornaul/control/1.0.0"
const MaxMessageSize = 16 * 1024
const streamTimeout = 5 * time.Second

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

type message struct {
	Type   string               `json:"type"`
	PeerID string               `json:"peer_id,omitempty"`
	State  *State               `json:"state,omitempty"`
	Peers  []PeerHint           `json:"peers,omitempty"`
	Routes []RouteAdvertisement `json:"routes,omitempty"`
}

// Service manages control streams and a cache of validated remote declarations.
type Service struct {
	host              host.Host
	version           string
	roles             []string
	extraCapabilities []string
	extraProtocols    []string
	revision          uint64
	incarnation       string
	reachability      ReachabilityState
	relayReady        bool
	stun              *STUNState
	mu                sync.RWMutex
	remote            map[peer.ID]State
	onState           func(peer.ID, State)
	provide           func() ([]PeerHint, []RouteAdvertisement)
	onExchange        func(peer.ID, []PeerHint, []RouteAdvertisement)
	limits            map[peer.ID]requestWindow
}

func New(h host.Host, version string, roles []string) *Service {
	s := &Service{host: h, version: version, roles: append([]string(nil), roles...), revision: 1, incarnation: rand.Text(), reachability: ReachabilityState{Global: "unknown", IPv4: "unknown", IPv6: "unknown", Source: "none"}, remote: make(map[peer.ID]State), limits: make(map[peer.ID]requestWindow)}
	h.SetStreamHandler(ProtocolID, s.handle)
	return s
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
		if _, err := address.ValueForProtocol(multiaddr.P_TCP); err == nil {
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
	return state, ok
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
		ip := net.ParseIP(value)
		return address.String() == fmt.Sprintf("/ip4/%s/udp/%s", value, port) && ip != nil && ip.IsGlobalUnicast() && !ip.IsPrivate() && !ip.IsLoopback()
	}
	if value, err := address.ValueForProtocol(multiaddr.P_IP6); err == nil {
		ip := net.ParseIP(value)
		return address.String() == fmt.Sprintf("/ip6/%s/udp/%s", value, port) && ip != nil && ip.IsGlobalUnicast() && !ip.IsPrivate() && !ip.IsLoopback()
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
	if !s.acceptRemote(id, *msg.State) {
		return State{}, errors.New("stale control state revision")
	}
	return *msg.State, nil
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
		if msg.State != nil || len(msg.Peers) != 0 || len(msg.Routes) != 0 {
			_ = stream.Reset()
			return
		}
		response = message{Type: "state", State: ptr(s.LocalState())}
	case "state_changed", "sync":
		if msg.State == nil || validateState(*msg.State, remote) != nil || !validExchange(msg.Peers, msg.Routes) {
			_ = stream.Reset()
			return
		}
		if msg.Type == "state_changed" && (len(msg.Peers) != 0 || len(msg.Routes) != 0) {
			_ = stream.Reset()
			return
		}
		s.acceptRemote(remote, *msg.State)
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
		if len(list) > 64 {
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
		if err != nil || !manet.IsPublicAddr(address) {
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
