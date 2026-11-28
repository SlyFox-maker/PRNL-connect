// Package control exchanges bounded node state over authenticated libp2p streams.
package control

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sync"
	"time"

	"github.com/libp2p/go-libp2p/core/host"
	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/libp2p/go-libp2p/core/protocol"
	"github.com/multiformats/go-multiaddr"
)

const ProtocolID protocol.ID = "/pornaul/control/1.0.0"
const MaxMessageSize = 16 * 1024
const streamTimeout = 5 * time.Second

// State is a peer's untrusted declaration of its current control capabilities.
type State struct {
	PeerID           string   `json:"peer_id"`
	Version          string   `json:"version"`
	Roles            []string `json:"roles"`
	Capabilities     []string `json:"capabilities"`
	ControlProtocols []string `json:"control_protocols"`
	ProxyProtocols   []string `json:"proxy_protocols"`
	Transports       []string `json:"transports,omitempty"`
	ListenAddresses  []string `json:"listening_multiaddresses"`
	Revision         uint64   `json:"revision"`
	Incarnation      string   `json:"incarnation,omitempty"`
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
	host        host.Host
	version     string
	roles       []string
	revision    uint64
	incarnation string
	mu          sync.RWMutex
	remote      map[peer.ID]State
	onState     func(peer.ID, State)
	provide     func() ([]PeerHint, []RouteAdvertisement)
	onExchange  func(peer.ID, []PeerHint, []RouteAdvertisement)
	limits      map[peer.ID]requestWindow
}

func New(h host.Host, version string, roles []string) *Service {
	s := &Service{host: h, version: version, roles: append([]string(nil), roles...), revision: 1, incarnation: rand.Text(), remote: make(map[peer.ID]State), limits: make(map[peer.ID]requestWindow)}
	h.SetStreamHandler(ProtocolID, s.handle)
	return s
}

func (s *Service) LocalState() State {
	s.mu.RLock()
	roles := append([]string(nil), s.roles...)
	revision := s.revision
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
	return State{PeerID: s.host.ID().String(), Version: s.version, Roles: roles, Capabilities: []string{"dht", "ping", "control"}, ControlProtocols: []string{string(ProtocolID)}, ProxyProtocols: []string{}, Transports: transportList, ListenAddresses: addresses, Revision: revision, Incarnation: s.incarnation}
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
	return state, ok
}

// Fetch requests a fresh state and verifies it against the stream's authenticated peer.
func (s *Service) Fetch(ctx context.Context, id peer.ID) (State, error) {
	ctx, cancel := context.WithTimeout(ctx, streamTimeout)
	defer cancel()
	stream, err := s.host.NewStream(ctx, id, ProtocolID)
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
	return nil
}
