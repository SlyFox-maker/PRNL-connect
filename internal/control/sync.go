package control

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/multiformats/go-multiaddr"
)

const MaxExchangeEntries = 16

// PeerHint is unverified third-party knowledge, never a replacement for State.
type PeerHint struct {
	PeerID      string   `json:"peer_id"`
	Addresses   []string `json:"addresses,omitempty"`
	Revision    uint64   `json:"revision"`
	Incarnation string   `json:"incarnation,omitempty"`
}

// RouteAdvertisement is a path-vector claim by the authenticated sender.
// It does not imply permission or ability to forward traffic.
type RouteAdvertisement struct {
	Destination    string    `json:"destination"`
	Advertiser     string    `json:"advertiser"`
	Path           []string  `json:"path"`
	Hops           int       `json:"hops"`
	Cost           uint32    `json:"cost"`
	Plane          string    `json:"plane"`
	Revision       uint64    `json:"revision"`
	Expires        time.Time `json:"expires"`
	State          string    `json:"state"`
	TransitAllowed bool      `json:"transit_allowed"`
}

type requestWindow struct {
	start time.Time
	count int
}

type remoteStateAcceptResult uint8

const (
	remoteStateAccepted remoteStateAcceptResult = iota
	remoteStateStale
	remoteStateCapacityReached
	remoteStateDisconnected
	remoteStateServiceClosed
)

func (s *Service) allow(id peer.ID) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	if len(s.limits) >= 256 {
		for peerID, old := range s.limits {
			if now.Sub(old.start) >= 10*time.Second {
				delete(s.limits, peerID)
			}
		}
		if len(s.limits) >= 256 {
			if _, known := s.limits[id]; !known {
				return false
			}
		}
	}
	window := s.limits[id]
	if now.Sub(window.start) >= 10*time.Second {
		window = requestWindow{start: now}
	}
	window.count++
	s.limits[id] = window
	return window.count <= 32
}

// ConfigureExchange installs callbacks before peers connect. Callbacks must not
// block on this service; they receive authenticated sender IDs.
func (s *Service) ConfigureExchange(onState func(peer.ID, State), provide func() ([]PeerHint, []RouteAdvertisement), onExchange func(peer.ID, []PeerHint, []RouteAdvertisement)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.onState, s.provide, s.onExchange = onState, provide, onExchange
}

func (s *Service) acceptRemoteFromConn(conn network.Conn, state State) remoteStateAcceptResult {
	if conn == nil || conn.RemotePeer() == "" || conn.ID() == "" {
		return remoteStateDisconnected
	}
	return s.acceptRemoteState(conn.RemotePeer(), state, conn.ID(), conn)
}

func (s *Service) acceptRemoteForConnection(id peer.ID, state State, connectionID string) remoteStateAcceptResult {
	return s.acceptRemoteState(id, state, connectionID, nil)
}

// acceptRemoteState commits only validated State from the current connection
// lifecycle. A full cache rejects storage, not the authenticated Control
// exchange or connection. onState still receives an accepted declaration so
// the separate bounded Registry can apply its own policy.
func (s *Service) acceptRemoteState(id peer.ID, state State, connectionID string, conn network.Conn) remoteStateAcceptResult {
	if id == "" || state.PeerID != id.String() {
		return remoteStateStale
	}
	if connectionID == "" {
		return remoteStateDisconnected
	}
	if conn != nil && (conn.RemotePeer() != id || conn.ID() != connectionID || conn.IsClosed()) {
		return remoteStateDisconnected
	}
	s.mu.RLock()
	closed := s.closed
	admit := s.remoteStateAdmission
	s.mu.RUnlock()
	if closed {
		return remoteStateServiceClosed
	}
	if admit != nil && !admit(id, state) {
		s.mu.Lock()
		s.remoteStateCacheStats.RevisionRejected = incrementSaturating(s.remoteStateCacheStats.RevisionRejected)
		s.mu.Unlock()
		return remoteStateStale
	}
	state = cloneState(state)
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return remoteStateServiceClosed
	}
	if conn != nil {
		if conn.IsClosed() {
			s.mu.Unlock()
			return remoteStateDisconnected
		}
		connections := s.remoteConnections[id]
		if _, connected := connections[connectionID]; !connected {
			s.mu.Unlock()
			return remoteStateDisconnected
		}
	} else {
		if _, connected := s.remoteConnections[id][connectionID]; !connected {
			s.mu.Unlock()
			return remoteStateDisconnected
		}
	}
	previous, known := s.remote[id]
	if known && state.Incarnation == previous.Incarnation && state.Revision < previous.Revision {
		s.remoteStateCacheStats.RevisionRejected = incrementSaturating(s.remoteStateCacheStats.RevisionRejected)
		s.mu.Unlock()
		return remoteStateStale
	}
	onState := s.onState
	result := remoteStateAccepted
	if !known && len(s.remote) >= MaxRemoteStateCacheEntries {
		s.remoteStateCacheStats.CapacityRejected = incrementSaturating(s.remoteStateCacheStats.CapacityRejected)
		result = remoteStateCapacityReached
	} else {
		s.remote[id] = state
	}
	s.mu.Unlock()
	if onState != nil {
		onState(id, cloneState(state))
	}
	return result
}

func validExchange(peers []PeerHint, routes []RouteAdvertisement) bool {
	if len(peers) > MaxExchangeEntries || len(routes) > MaxExchangeEntries {
		return false
	}
	for _, hint := range peers {
		if _, err := peer.Decode(hint.PeerID); err != nil || len(hint.Addresses) > 8 {
			return false
		}
		for _, raw := range hint.Addresses {
			if len(raw) > 512 {
				return false
			}
			addr, err := multiaddr.NewMultiaddr(raw)
			if err != nil {
				return false
			}
			if _, err := addr.ValueForProtocol(multiaddr.P_P2P); err == nil {
				info, err := peer.AddrInfoFromP2pAddr(addr)
				if err != nil || info.ID.String() != hint.PeerID || len(info.Addrs) != 1 {
					return false
				}
			}
		}
	}
	for _, ad := range routes {
		if len(ad.Path) > 9 || len(ad.Path) == 0 || len(ad.Plane) > 16 || len(ad.State) > 16 {
			return false
		}
		if _, err := peer.Decode(ad.Destination); err != nil {
			return false
		}
		if _, err := peer.Decode(ad.Advertiser); err != nil {
			return false
		}
		for _, raw := range ad.Path {
			if _, err := peer.Decode(raw); err != nil {
				return false
			}
		}
	}
	return true
}

func (s *Service) exchange(ctx context.Context, id peer.ID, typ string) error {
	if ctx == nil {
		return errors.New("control exchange context is required")
	}
	ctx, cancel := context.WithTimeout(ctx, streamTimeout)
	defer cancel()
	stream, err := s.host.NewStream(network.WithAllowLimitedConn(ctx, "control sync"), id, ProtocolID)
	if err != nil {
		return err
	}
	defer stream.Close()
	if err := stream.SetDeadline(time.Now().Add(streamTimeout)); err != nil {
		return err
	}
	msg := message{Type: typ, PeerID: s.host.ID().String(), State: ptr(s.LocalState())}
	if typ == "sync" {
		s.mu.RLock()
		provide := s.provide
		s.mu.RUnlock()
		if provide != nil {
			msg.Peers, msg.Routes = provide()
		}
	}
	if !validExchange(msg.Peers, msg.Routes) {
		return errors.New("invalid local exchange entries")
	}
	if err := writeMessage(stream, msg); err != nil {
		return err
	}
	if err := stream.CloseWrite(); err != nil {
		return err
	}
	response, err := readMessage(stream)
	if err != nil {
		return err
	}
	if typ == "state_changed" {
		if response.Type != "ack" {
			return errors.New("unexpected control acknowledgement")
		}
		return nil
	}
	if response.Type != "sync_result" || response.State == nil {
		return errors.New("unexpected sync response")
	}
	if err := validateState(*response.State, stream.Conn().RemotePeer()); err != nil {
		return err
	}
	if !validExchange(response.Peers, response.Routes) {
		return fmt.Errorf("invalid sync entries")
	}
	_ = s.acceptRemoteFromConn(stream.Conn(), *response.State)
	s.mu.RLock()
	onExchange := s.onExchange
	s.mu.RUnlock()
	if onExchange != nil {
		onExchange(id, response.Peers, response.Routes)
	}
	return nil
}

// Notify sends this node's current public state to one direct neighbor.
func (s *Service) Notify(ctx context.Context, id peer.ID) error {
	return s.exchange(ctx, id, "state_changed")
}

// Sync exchanges bounded peer hints and route claims with one direct neighbor.
func (s *Service) Sync(ctx context.Context, id peer.ID) error { return s.exchange(ctx, id, "sync") }
