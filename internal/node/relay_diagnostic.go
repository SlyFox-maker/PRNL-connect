package node

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"sync"
	"time"

	connmgr "github.com/libp2p/go-libp2p/core/connmgr"
	libp2pcontrol "github.com/libp2p/go-libp2p/core/control"
	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/libp2p/go-libp2p/p2p/protocol/circuitv2/client"
	pb "github.com/libp2p/go-libp2p/p2p/protocol/circuitv2/pb"
	"github.com/multiformats/go-multiaddr"
)

// relayTestGater rejects a specified peer's direct connections in diagnostic mode.
// The relay remains reachable; authenticated circuit connections are permitted.
type relayTestGater struct {
	blocked               peer.ID
	blockedOutboundDirect peer.ID
	only                  peer.ID
	mu                    sync.RWMutex
	punch                 map[peer.ID]time.Time
	coordination          map[peer.ID]time.Time
}

var _ connmgr.ConnectionGater = (*relayTestGater)(nil)

func (*relayTestGater) InterceptPeerDial(peer.ID) bool { return true }
func (g *relayTestGater) InterceptAddrDial(id peer.ID, addr multiaddr.Multiaddr) bool {
	return g.allow(id, addr, network.DirOutbound)
}
func (*relayTestGater) InterceptAccept(network.ConnMultiaddrs) bool { return true }
func (g *relayTestGater) InterceptSecured(direction network.Direction, id peer.ID, addrs network.ConnMultiaddrs) bool {
	return g.allow(id, addrs.RemoteMultiaddr(), direction)
}
func (g *relayTestGater) InterceptUpgraded(conn network.Conn) (bool, libp2pcontrol.DisconnectReason) {
	return g.allow(conn.RemotePeer(), conn.RemoteMultiaddr(), conn.Stat().Direction), 0
}

func (g *relayTestGater) allow(id peer.ID, address multiaddr.Multiaddr, direction network.Direction) bool {
	if transportFor(address) == "libp2p-relay-v2" {
		return true
	}
	g.mu.RLock()
	allowedPunch := time.Now().Before(g.punch[id])
	allowedCoordination := time.Now().Before(g.coordination[id]) && isLoopbackAddress(address)
	g.mu.RUnlock()
	return (g.only == "" || id == g.only || allowedPunch || allowedCoordination) &&
		(id != g.blocked || allowedCoordination) &&
		(id != g.blockedOutboundDirect || direction != network.DirOutbound)
}

func isLoopbackAddress(address multiaddr.Multiaddr) bool {
	if address == nil {
		return false
	}
	if raw, err := address.ValueForProtocol(multiaddr.P_IP4); err == nil {
		ip, parseErr := netip.ParseAddr(raw)
		return parseErr == nil && ip.Is4() && ip.IsLoopback()
	}
	if raw, err := address.ValueForProtocol(multiaddr.P_IP6); err == nil {
		ip, parseErr := netip.ParseAddr(raw)
		return parseErr == nil && ip.Is6() && ip.IsLoopback()
	}
	return false
}

func (g *relayTestGater) setCoordination(id peer.ID, allowed bool) {
	g.mu.Lock()
	if g.coordination == nil {
		g.coordination = make(map[peer.ID]time.Time)
	}
	if allowed {
		if len(g.coordination) >= 256 {
			clear(g.coordination)
		}
		g.coordination[id] = time.Now().Add(15 * time.Second)
	} else {
		delete(g.coordination, id)
	}
	g.mu.Unlock()
}

func (g *relayTestGater) setPunch(id peer.ID, allowed bool) {
	g.mu.Lock()
	if g.punch == nil {
		g.punch = make(map[peer.ID]time.Time)
	}
	if allowed {
		if len(g.punch) >= 256 {
			clear(g.punch)
		}
		g.punch[id] = time.Now().Add(45 * time.Second)
	} else {
		delete(g.punch, id)
	}
	g.mu.Unlock()
}

type forcedRelayState struct {
	mu        sync.RWMutex
	relayID   peer.ID
	base      multiaddr.Multiaddr
	wake      chan struct{}
	address   string
	expires   time.Time
	lastError string
	lastTry   time.Time
	attempts  int
}

// circuitHint constructs a local-only dial candidate. The source does not need
// its own reservation to dial a destination reserved on this relay.
func (s *forcedRelayState) circuitHint(destination peer.ID) multiaddr.Multiaddr {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.base == nil || destination == "" || destination == s.relayID {
		return nil
	}
	return s.base.Encapsulate(multiaddr.StringCast("/p2p/" + s.relayID.String() + "/p2p-circuit"))
}

func (s *forcedRelayState) relayPeer() peer.ID {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.relayID
}

func (s *forcedRelayState) lost(id peer.ID) bool {
	s.mu.Lock()
	if id != s.relayID || s.address == "" {
		s.mu.Unlock()
		return false
	}
	s.address = ""
	s.expires = time.Time{}
	s.lastError = "relay connection lost; retrying reservation"
	s.mu.Unlock()
	select {
	case s.wake <- struct{}{}:
	default:
	}
	return true
}

func (s *forcedRelayState) snapshot() (string, time.Time, string) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if time.Now().After(s.expires) {
		return "", time.Time{}, s.lastError
	}
	return s.address, s.expires, s.lastError
}

// runForcedRelay explicitly reserves and renews one local-test relay slot.
// It never emits synthetic reachability events or changes production AutoRelay.
func (n *Node) runForcedRelay(info peer.AddrInfo, base multiaddr.Multiaddr) {
	defer n.workers.Done()
	n.forcedRelay.mu.Lock()
	n.forcedRelay.relayID = info.ID
	n.forcedRelay.mu.Unlock()
	for n.ctx.Err() == nil {
		n.forcedRelay.mu.Lock()
		n.forcedRelay.attempts++
		attempt := n.forcedRelay.attempts
		n.forcedRelay.lastTry = time.Now()
		n.forcedRelay.mu.Unlock()
		n.emit(Event{Kind: "relay-reservation-attempt", PeerID: info.ID, Connections: n.ConnectionCount()})
		ctx, cancel := context.WithTimeout(n.ctx, operationTimeout)
		err := n.connectHost(ctx, info, "relay-diagnostic")
		var reservation *client.Reservation
		if err == nil {
			reservation, err = client.Reserve(ctx, n.host, info)
		}
		cancel()
		wait := retryDelay(attempt)
		lost := false
		n.forcedRelay.mu.Lock()
		if err == nil {
			address := base.Encapsulate(multiaddr.StringCast("/p2p/" + info.ID.String() + "/p2p-circuit/p2p/" + n.PeerID())).String()
			n.forcedRelay.address = address
			n.forcedRelay.expires = reservation.Expiration
			n.forcedRelay.lastError = ""
			n.forcedRelay.attempts = 0
			// Renew after three quarters of the granted lifetime. A fixed
			// one-minute lead would retry every five seconds for a 1m TTL.
			wait = time.Until(reservation.Expiration) * 3 / 4
			if wait < 5*time.Second {
				wait = 5 * time.Second
			}
		} else {
			n.forcedRelay.lastError = relayClientError(err)
			if time.Now().After(n.forcedRelay.expires) {
				lost = n.forcedRelay.address != ""
				n.forcedRelay.address = ""
			}
		}
		n.forcedRelay.mu.Unlock()
		if lost {
			n.emit(Event{Kind: "relay-reservation-lost", PeerID: info.ID, Connections: n.ConnectionCount()})
		}
		if err != nil {
			n.emit(Event{Kind: "relay-reservation-failed", PeerID: info.ID, Err: displayError(err), Connections: n.ConnectionCount()})
		} else {
			n.emit(Event{Kind: "relay-reservation-established", PeerID: info.ID, Connections: n.ConnectionCount()})
		}
		timer := time.NewTimer(wait)
		select {
		case <-n.ctx.Done():
			if !timer.Stop() {
				<-timer.C
			}
			return
		case <-timer.C:
		case <-n.forcedRelay.wake:
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
		}
	}
}

func relayClientError(err error) string {
	if err == nil {
		return ""
	}
	var reservation client.ReservationError
	if errors.As(err, &reservation) {
		reason := reservation.Reason
		if reason == "" {
			reason = "no additional detail from relay"
		}
		status := pb.Status_name[int32(reservation.Status)]
		if status == "" {
			status = "unknown status"
		}
		return fmt.Sprintf("reservation refused (%s): %s", status, reason)
	}
	return displayError(err).Error()
}

func validateForcedRelay(raw string, local peer.ID) (peer.AddrInfo, multiaddr.Multiaddr, error) {
	addr, err := multiaddr.NewMultiaddr(raw)
	if err != nil {
		return peer.AddrInfo{}, nil, fmt.Errorf("invalid forced relay multiaddress: %w", err)
	}
	info, err := peer.AddrInfoFromP2pAddr(addr)
	if err != nil || len(info.Addrs) != 1 {
		return peer.AddrInfo{}, nil, errors.New("forced relay address must end in /p2p/<relay-id>")
	}
	if info.ID == local || transportFor(info.Addrs[0]) == "libp2p-relay-v2" {
		return peer.AddrInfo{}, nil, errors.New("forced relay must be another directly reachable peer")
	}
	return *info, info.Addrs[0], nil
}
