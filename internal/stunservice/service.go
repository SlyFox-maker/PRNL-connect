// Package stunservice implements bounded STUN Binding over shared libp2p UDP sockets.
package stunservice

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"strings"
	"sync"
	"time"

	"github.com/pion/stun/v3"
)

const (
	MaxPacketSize = 1200
	maxPending    = 64
	maxRatePeers  = 1024
)

var ErrRateLimited = errors.New("STUN request rate limited")

// ErrHairpinNotObserved means that neither bounded nonce packet returned.
// It is not proof that the endpoint is unreachable; packet loss and NAT policy
// cannot be distinguished by this one-sided observation.
var ErrHairpinNotObserved = errors.New("self-discovery nonce was not returned")

// Mode controls whether this service answers incoming Binding requests.
type Mode string

const (
	ModeAuto     Mode = "auto"
	ModeEnabled  Mode = "enabled"
	ModeDisabled Mode = "disabled"
)

// Counters is a bounded snapshot of STUN activity.
type Counters struct {
	Requests  uint64
	Responses uint64
	Probes    uint64
	Failures  uint64
	Limited   uint64
}

type pendingResult struct {
	addr net.Addr
	msg  *stun.Message
	err  error
}

type pendingKey struct {
	socket int
	id     [stun.TransactionIDSize]byte
}

type bucket struct {
	tokens float64
	last   time.Time
}

// Service multiplexes STUN with libp2p QUIC through the supplied shared sockets.
// Each supplied socket must be a caller-provided shared non-QUIC view. New
// transfers its lifecycle to a dispatcher with one raw reader per socket.
type Service struct {
	ctx        context.Context
	cancel     context.CancelFunc
	socks      []net.PacketConn
	dispatcher *Dispatcher
	mu         sync.RWMutex
	mode       Mode
	pending    map[pendingKey]chan pendingResult
	counters   Counters
	global     bucket
	peers      map[string]bucket
	wg         sync.WaitGroup
	closeOnce  sync.Once
}

func New(parent context.Context, sockets []net.PacketConn, mode Mode) (*Service, error) {
	return NewForGeneration(parent, sockets, mode, 0)
}

// NewForGeneration creates the shared receive dispatcher and the PRNL STUN
// service endpoints for one current network generation.
func NewForGeneration(parent context.Context, sockets []net.PacketConn, mode Mode, networkGeneration uint64) (*Service, error) {
	if parent == nil {
		parent = context.Background()
	}
	if mode == "" {
		mode = ModeAuto
	}
	if !validMode(mode) {
		return nil, fmt.Errorf("invalid STUN mode %q", mode)
	}
	if len(sockets) == 0 {
		return nil, errors.New("no shared QUIC UDP sockets available")
	}
	for _, conn := range sockets {
		if conn == nil {
			return nil, errors.New("nil STUN packet socket")
		}
	}
	dispatcher, err := NewDispatcher(parent, sockets, networkGeneration)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(parent)
	s := &Service{ctx: ctx, cancel: cancel, socks: dispatcher.PRNLSockets(), dispatcher: dispatcher, mode: mode,
		pending: make(map[pendingKey]chan pendingResult), peers: make(map[string]bucket), global: bucket{tokens: 100, last: time.Now()}}
	for socket := range s.socks {
		s.wg.Add(1)
		go s.readLoop(socket)
	}
	return s, nil
}

func validMode(mode Mode) bool {
	return mode == ModeAuto || mode == ModeEnabled || mode == ModeDisabled
}

func (s *Service) SetMode(mode Mode) error {
	if !validMode(mode) {
		return fmt.Errorf("invalid STUN mode %q", mode)
	}
	s.mu.Lock()
	s.mode = mode
	s.mu.Unlock()
	return nil
}

func (s *Service) Mode() Mode { s.mu.RLock(); defer s.mu.RUnlock(); return s.mode }

// OpenICESession reserves a bounded per-session endpoint for one local ICE
// username fragment and shared socket generation. Outbound Binding Request
// transaction IDs are registered before writes; unsolicited responses remain
// blocked by the dispatcher.
func (s *Service) OpenICESession(ctx context.Context, socket int, networkGeneration uint64, localUfrag string) (*ICESession, error) {
	return s.dispatcher.OpenICESession(ctx, socket, networkGeneration, localUfrag)
}

// SetNetworkGeneration invalidates pending transactions and ICE sessions from
// the previous local network epoch.
func (s *Service) SetNetworkGeneration(generation uint64) {
	s.dispatcher.SetNetworkGeneration(generation)
}

// NetworkGeneration returns the active generation bound to the dispatcher.
func (s *Service) NetworkGeneration() uint64 { return s.dispatcher.NetworkGeneration() }

func (s *Service) DispatcherStats() DispatcherStats { return s.dispatcher.Stats() }

// LocalAddr returns the bound address of a shared listener, if present.
func (s *Service) LocalAddr(socket int) (net.Addr, error) {
	if socket < 0 || socket >= len(s.socks) {
		return nil, errors.New("invalid STUN socket index")
	}
	return s.socks[socket].LocalAddr(), nil
}

func (s *Service) Counters() Counters { s.mu.RLock(); defer s.mu.RUnlock(); return s.counters }

// Probe sends a single Binding request from the selected shared socket.
func (s *Service) Probe(ctx context.Context, socket int, target *net.UDPAddr) (*net.UDPAddr, time.Duration, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if target == nil || socket < 0 || socket >= len(s.socks) {
		return nil, 0, errors.New("invalid STUN probe endpoint")
	}
	if len(target.IP) == 0 || target.Port < 1 || target.Port > 65535 {
		return nil, 0, errors.New("invalid STUN probe endpoint")
	}
	msg := stun.MustBuild(stun.TransactionID, stun.BindingRequest)
	ch := make(chan pendingResult, 1)
	key := pendingKey{socket: socket, id: msg.TransactionID}
	s.mu.Lock()
	if len(s.pending) >= maxPending {
		s.mu.Unlock()
		return nil, 0, errors.New("too many pending STUN probes")
	}
	s.pending[key] = ch
	s.counters.Probes++
	s.mu.Unlock()
	generation := s.dispatcher.NetworkGeneration()
	unregister, err := s.dispatcher.registerPRNLTransaction(ctx, socket, msg.TransactionID, func(err error) {
		select {
		case ch <- pendingResult{err: err}:
		default:
		}
	})
	if err != nil {
		s.mu.Lock()
		delete(s.pending, key)
		s.counters.Failures++
		s.mu.Unlock()
		return nil, 0, err
	}
	defer func() {
		unregister()
		s.mu.Lock()
		delete(s.pending, key)
		s.mu.Unlock()
	}()
	started := time.Now()
	if _, err := s.socks[socket].WriteTo(msg.Raw, target); err != nil {
		s.bumpFailure()
		return nil, 0, err
	}
	select {
	case result := <-ch:
		if result.err != nil {
			s.bumpFailure()
			return nil, 0, result.err
		}
		if s.dispatcher.NetworkGeneration() != generation {
			s.bumpFailure()
			return nil, 0, ErrNetworkGenerationChanged
		}
		if !sameUDP(result.addr, target) {
			s.bumpFailure()
			return nil, 0, errors.New("STUN response source did not match provider endpoint")
		}
		var mapped stun.XORMappedAddress
		if err := mapped.GetFrom(result.msg); err != nil {
			s.bumpFailure()
			return nil, 0, fmt.Errorf("decode STUN mapped address: %w", err)
		}
		ip := append(net.IP(nil), mapped.IP...)
		if len(ip) == 0 || ip.IsUnspecified() || ip.IsMulticast() || mapped.Port < 1 || mapped.Port > 65535 {
			s.bumpFailure()
			return nil, 0, errors.New("STUN provider returned an invalid mapped endpoint")
		}
		return &net.UDPAddr{IP: ip, Port: mapped.Port}, time.Since(started), nil
	case <-ctx.Done():
		s.bumpFailure()
		return nil, 0, ctx.Err()
	case <-s.ctx.Done():
		s.bumpFailure()
		return nil, 0, errors.New("STUN service is closed")
	}
}

// ProbeHairpin sends at most two one-use STUN-shaped nonces from a separate
// ephemeral socket to an endpoint previously observed for the selected shared
// socket. A nonce is considered returned only when the dispatcher delivers the
// exact transaction and ICE username to the generation-bound shared endpoint.
// The caller must verify that target came from a fresh observation of its own
// socket; this method deliberately does not classify reachability.
func (s *Service) ProbeHairpin(ctx context.Context, socket int, networkGeneration uint64, target *net.UDPAddr) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if target == nil || socket < 0 || socket >= len(s.socks) || len(target.IP) == 0 ||
		target.Port < 1 || target.Port > 65535 || target.IP.IsUnspecified() || target.IP.IsMulticast() {
		return errors.New("invalid self-mapping observation")
	}
	if networkGeneration == 0 || s.NetworkGeneration() != networkGeneration {
		return ErrNetworkGenerationChanged
	}
	local, err := s.LocalAddr(socket)
	if err != nil {
		return err
	}
	localUDP, ok := local.(*net.UDPAddr)
	if !ok || (localUDP.IP.To4() != nil) != (target.IP.To4() != nil) {
		return errors.New("self-mapping address family does not match the shared socket")
	}
	probeDeadline := time.Now().Add(1600 * time.Millisecond)
	if ctxDeadline, ok := ctx.Deadline(); ok && ctxDeadline.Before(probeDeadline) {
		probeDeadline = ctxDeadline
	}

	var secret [12]byte
	if _, err := rand.Read(secret[:]); err != nil {
		return errors.New("could not create a one-use self-discovery nonce")
	}
	localUfrag := "hp" + hex.EncodeToString(secret[:])
	session, err := s.OpenICESession(ctx, socket, networkGeneration, localUfrag)
	if err != nil {
		return err
	}
	defer session.Close()

	networkName := "udp6"
	bind := &net.UDPAddr{IP: net.IPv6unspecified}
	if target.IP.To4() != nil {
		networkName = "udp4"
		bind = &net.UDPAddr{IP: net.IPv4zero}
	}
	sender, err := net.ListenUDP(networkName, bind)
	if err != nil {
		return errors.New("could not open bounded self-discovery socket")
	}
	defer sender.Close()

	for attempt := 0; attempt < 2; attempt++ {
		var remote [12]byte
		if _, err := rand.Read(remote[:]); err != nil {
			return errors.New("could not create a one-use self-discovery nonce")
		}
		username := localUfrag + ":" + hex.EncodeToString(remote[:])
		message, err := stun.Build(stun.TransactionID, stun.BindingRequest, stun.NewUsername(username))
		if err != nil {
			return errors.New("could not encode the bounded self-discovery packet")
		}
		if _, err := sender.WriteToUDP(message.Raw, target); err != nil {
			return errors.New("could not send the bounded self-discovery packet")
		}
		deadline := time.Now().Add(700 * time.Millisecond)
		if probeDeadline.Before(deadline) {
			deadline = probeDeadline
		}
		if err := session.SetReadDeadline(deadline); err != nil {
			return err
		}
		for {
			buffer := make([]byte, MaxPacketSize+1)
			n, _, err := session.ReadFrom(buffer)
			if err != nil {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				break
			}
			if n < 20 || n > MaxPacketSize {
				continue
			}
			response := stun.NewWithOptions(stun.WithStrict(true))
			if stun.Decode(buffer[:n], response) != nil || response.Type != stun.BindingRequest || response.TransactionID != message.TransactionID {
				continue
			}
			var got stun.Username
			if got.GetFrom(response) == nil && string(got) == username {
				if s.NetworkGeneration() != networkGeneration {
					return ErrNetworkGenerationChanged
				}
				return nil
			}
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if !time.Now().Before(probeDeadline) {
			return ErrHairpinNotObserved
		}
	}
	return ErrHairpinNotObserved
}

func (s *Service) bumpFailure() { s.mu.Lock(); s.counters.Failures++; s.mu.Unlock() }

func (s *Service) readLoop(socket int) {
	defer s.wg.Done()
	conn := s.socks[socket]
	buf := make([]byte, MaxPacketSize+1)
	for {
		n, addr, err := conn.ReadFrom(buf)
		if err != nil {
			if s.ctx.Err() != nil {
				return
			}
			if ne, ok := err.(net.Error); ok && ne.Timeout() {
				continue
			}
			return
		}
		if n < 20 || n > MaxPacketSize || !stun.IsMessage(buf[:n]) {
			continue
		}
		msg := stun.NewWithOptions(stun.WithStrict(true))
		if err := stun.Decode(buf[:n], msg); err != nil {
			continue
		}
		switch msg.Type {
		case stun.BindingRequest:
			s.handleRequest(conn, addr, msg)
		case stun.BindingSuccess, stun.BindingError:
			s.handleResponse(socket, addr, msg)
		}
	}
}

func (s *Service) handleRequest(conn net.PacketConn, addr net.Addr, request *stun.Message) {
	udp, ok := addr.(*net.UDPAddr)
	if !ok || udp.Port < 1 {
		return
	}
	s.mu.Lock()
	s.counters.Requests++
	mode := s.mode
	allowed := mode == ModeEnabled || mode == ModeAuto
	if allowed {
		allowed = s.allowLocked(udp.IP.String(), time.Now())
	}
	if !allowed {
		if mode != ModeDisabled {
			s.counters.Limited++
		}
		s.mu.Unlock()
		return
	}
	s.mu.Unlock()
	response := stun.New()
	if err := response.Build(request, stun.BindingSuccess, &stun.XORMappedAddress{IP: append(net.IP(nil), udp.IP...), Port: udp.Port}); err != nil {
		return
	}
	if _, err := conn.WriteTo(response.Raw, addr); err == nil {
		s.mu.Lock()
		s.counters.Responses++
		s.mu.Unlock()
	}
}

func (s *Service) allowLocked(ip string, now time.Time) bool {
	refill := func(b bucket, rate, burst float64) bucket {
		if elapsed := now.Sub(b.last).Seconds(); elapsed > 0 {
			b.tokens += elapsed * rate
			if b.tokens > burst {
				b.tokens = burst
			}
		}
		b.last = now
		return b
	}
	s.global = refill(s.global, 20, 100)
	if s.global.tokens < 1 {
		return false
	}
	b, ok := s.peers[ip]
	if !ok && len(s.peers) >= maxRatePeers {
		var oldestKey string
		var oldest time.Time
		for k, v := range s.peers {
			if oldestKey == "" || v.last.Before(oldest) {
				oldestKey, oldest = k, v.last
			}
		}
		delete(s.peers, oldestKey)
	}
	if !ok {
		b = bucket{tokens: 10, last: now}
	}
	b = refill(b, 2, 10)
	if b.tokens < 1 {
		s.peers[ip] = b
		return false
	}
	b.tokens--
	s.global.tokens--
	s.peers[ip] = b
	return true
}

func (s *Service) handleResponse(socket int, addr net.Addr, msg *stun.Message) {
	s.mu.RLock()
	ch := s.pending[pendingKey{socket: socket, id: msg.TransactionID}]
	s.mu.RUnlock()
	if ch == nil {
		return
	}
	select {
	case ch <- pendingResult{addr: addr, msg: msg}:
	default:
	}
}

func sameUDP(a, b net.Addr) bool {
	left, lok := a.(*net.UDPAddr)
	right, rok := b.(*net.UDPAddr)
	return lok && rok && left.Port == right.Port && left.IP.Equal(right.IP)
}

// Close cancels readers and releases references to the libp2p-owned sockets.
func (s *Service) Close() error {
	s.closeOnce.Do(func() {
		s.cancel()
		for _, conn := range s.socks {
			_ = conn.Close()
		}
		_ = s.dispatcher.Close()
		s.wg.Wait()
	})
	return nil
}

// EndpointString returns a stable textual endpoint without exposing credentials or payloads.
func EndpointString(addr *net.UDPAddr) string {
	if addr == nil {
		return ""
	}
	return strings.TrimSpace(addr.String())
}
