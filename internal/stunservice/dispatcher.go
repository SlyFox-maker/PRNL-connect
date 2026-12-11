package stunservice

import (
	"context"
	"errors"
	"fmt"
	"net"
	"sync"
	"time"

	"github.com/pion/stun/v3"
)

const (
	maxSharedSockets    = 64
	maxICESessions      = 16
	maxDispatchPending  = 64
	prnlQueueSize       = 64
	iceQueueSize        = 32
	iceUsernameMaxBytes = 512
)

var (
	ErrDispatcherClosed         = errors.New("shared UDP dispatcher is closed")
	ErrNetworkGenerationChanged = errors.New("network generation changed during STUN transaction")
	ErrStaleNetworkGeneration   = errors.New("ICE session network generation is stale")
)

type dispatchClass uint8

const (
	dispatchPRNL dispatchClass = iota + 1
	dispatchICE
)

type datagram struct {
	data       []byte
	addr       net.Addr
	generation uint64
}

type transactionKey struct {
	socket int
	id     [stun.TransactionIDSize]byte
}

type iceSessionKey struct {
	socket   int
	username string
}

type transactionRoute struct {
	endpoint       *packetEndpoint
	generation     uint64
	registrationID uint64
	stopContext    func() bool
	onInvalidated  func(error)
}

// Dispatcher is the sole reader of each supplied shared non-QUIC socket. It
// keeps QUIC demultiplexing in quic-go and routes only registered STUN traffic
// to bounded PRNL or ICE endpoints. The supplied sockets are owned until Close.
type Dispatcher struct {
	ctx        context.Context
	cancel     context.CancelFunc
	stopParent func() bool
	raw        []net.PacketConn
	prnl       []*packetEndpoint

	mu           sync.Mutex
	closed       bool
	generation   uint64
	nextID       uint64
	sessions     map[uint64]*packetEndpoint
	sessionStops map[uint64]func() bool
	iceByUser    map[iceSessionKey]*packetEndpoint
	transactions map[transactionKey]transactionRoute
	stats        DispatcherStats
	wg           sync.WaitGroup
	closeOnce    sync.Once
}

// DispatcherStats is a bounded snapshot of packet-routing outcomes.
type DispatcherStats struct {
	Received         uint64
	PRNLRouted       uint64
	ICERouted        uint64
	MalformedDropped uint64
	UnknownDropped   uint64
	StaleDropped     uint64
	QueueFullDropped uint64
}

// NewDispatcher takes ownership of one shared non-QUIC PacketConn per socket.
// Each socket gets exactly one raw reader. QUIC packets must already have been
// consumed by the transport's own demultiplexer and never enter this dispatcher.
func NewDispatcher(parent context.Context, sockets []net.PacketConn, networkGeneration uint64) (*Dispatcher, error) {
	if parent == nil {
		parent = context.Background()
	}
	if len(sockets) == 0 || len(sockets) > maxSharedSockets {
		return nil, fmt.Errorf("shared UDP socket count must be between 1 and %d", maxSharedSockets)
	}
	for _, socket := range sockets {
		if socket == nil || socket.LocalAddr() == nil {
			return nil, errors.New("shared UDP socket is unavailable")
		}
	}
	ctx, cancel := context.WithCancel(parent)
	d := &Dispatcher{
		ctx: ctx, cancel: cancel, raw: append([]net.PacketConn(nil), sockets...),
		generation: networkGeneration, sessions: make(map[uint64]*packetEndpoint), sessionStops: make(map[uint64]func() bool),
		iceByUser:    make(map[iceSessionKey]*packetEndpoint),
		transactions: make(map[transactionKey]transactionRoute),
	}
	for socket := range sockets {
		d.prnl = append(d.prnl, newPacketEndpoint(d, socket, dispatchPRNL, "", 0, prnlQueueSize))
	}
	for socket := range sockets {
		d.wg.Add(1)
		go d.readLoop(socket)
	}
	d.stopParent = context.AfterFunc(parent, func() { _ = d.Close() })
	return d, nil
}

// PRNLSockets returns the logical PRNL STUN endpoints in the same order as
// the supplied sockets. Closing these endpoints does not close the shared UDP
// socket; Dispatcher.Close owns that lifecycle.
func (d *Dispatcher) PRNLSockets() []net.PacketConn {
	result := make([]net.PacketConn, len(d.prnl))
	for i, endpoint := range d.prnl {
		result[i] = endpoint
	}
	return result
}

// OpenICESession registers one bounded ICE endpoint. ICE Binding requests are
// routed only when their exact USERNAME matches this live session; responses
// require a separately registered transaction ID. Credentials are supplied by
// the future ICE engine and are not generated or persisted by this dispatcher.
func (d *Dispatcher) OpenICESession(ctx context.Context, socket int, networkGeneration uint64, username string) (*ICESession, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if socket < 0 || socket >= len(d.raw) || !validICEUsername(username) {
		return nil, errors.New("invalid ICE session parameters")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	d.mu.Lock()
	if d.closed {
		d.mu.Unlock()
		return nil, ErrDispatcherClosed
	}
	if networkGeneration != d.generation {
		d.mu.Unlock()
		return nil, ErrStaleNetworkGeneration
	}
	if len(d.sessions) >= maxICESessions {
		d.mu.Unlock()
		return nil, errors.New("too many concurrent ICE sessions")
	}
	key := iceSessionKey{socket: socket, username: username}
	if _, exists := d.iceByUser[key]; exists {
		d.mu.Unlock()
		return nil, errors.New("ICE session username is already registered")
	}
	d.nextID++
	endpoint := newPacketEndpoint(d, socket, dispatchICE, username, networkGeneration, iceQueueSize)
	id := d.nextID
	d.sessions[id] = endpoint
	d.iceByUser[key] = endpoint
	session := &ICESession{dispatcher: d, endpoint: endpoint, id: id}
	session.stopContext = context.AfterFunc(ctx, func() { d.closeSession(id, endpoint) })
	d.sessionStops[id] = session.stopContext
	d.mu.Unlock()
	return session, nil
}

// SetNetworkGeneration invalidates all old ICE sessions and registered
// transactions. Queued datagrams are tagged and stale PRNL packets are dropped
// when read, so data from a previous network epoch cannot satisfy new work.
func (d *Dispatcher) SetNetworkGeneration(generation uint64) {
	d.mu.Lock()
	if d.closed || generation == d.generation {
		d.mu.Unlock()
		return
	}
	d.generation = generation
	var invalidated []func(error)
	for key, route := range d.transactions {
		delete(d.transactions, key)
		if route.stopContext != nil {
			route.stopContext()
		}
		if route.onInvalidated != nil {
			invalidated = append(invalidated, route.onInvalidated)
		}
	}
	var sessions []*packetEndpoint
	for id, endpoint := range d.sessions {
		delete(d.sessions, id)
		if stop := d.sessionStops[id]; stop != nil {
			stop()
			delete(d.sessionStops, id)
		}
		sessions = append(sessions, endpoint)
	}
	d.iceByUser = make(map[iceSessionKey]*packetEndpoint)
	d.mu.Unlock()
	for _, invalidate := range invalidated {
		invalidate(ErrNetworkGenerationChanged)
	}
	for _, endpoint := range sessions {
		endpoint.close()
	}
}

// Stats returns a bounded snapshot of receive and routing counters.
func (d *Dispatcher) Stats() DispatcherStats {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.stats
}

// NetworkGeneration returns the active local network epoch.
func (d *Dispatcher) NetworkGeneration() uint64 {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.generation
}

func (d *Dispatcher) registerPRNLTransaction(ctx context.Context, socket int, id [stun.TransactionIDSize]byte, onInvalidated func(error)) (func(), error) {
	if socket < 0 || socket >= len(d.prnl) {
		return nil, errors.New("invalid shared UDP socket index")
	}
	return d.registerTransaction(ctx, d.prnl[socket], id, onInvalidated)
}

func (d *Dispatcher) registerTransaction(ctx context.Context, endpoint *packetEndpoint, id [stun.TransactionIDSize]byte, onInvalidated func(error)) (func(), error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	key := transactionKey{socket: endpoint.socket, id: id}
	d.mu.Lock()
	if d.closed || endpoint.isClosed() {
		d.mu.Unlock()
		return nil, ErrDispatcherClosed
	}
	if endpoint.class == dispatchICE && endpoint.generation != d.generation {
		d.mu.Unlock()
		return nil, ErrStaleNetworkGeneration
	}
	if len(d.transactions) >= maxDispatchPending {
		d.mu.Unlock()
		return nil, errors.New("too many shared UDP transactions")
	}
	if _, exists := d.transactions[key]; exists {
		d.mu.Unlock()
		return nil, errors.New("STUN transaction ID is already registered on this socket")
	}
	d.nextID++
	registrationID := d.nextID
	route := transactionRoute{endpoint: endpoint, generation: d.generation, registrationID: registrationID, onInvalidated: onInvalidated}
	d.transactions[key] = route
	d.mu.Unlock()
	stop := context.AfterFunc(ctx, func() { d.unregisterTransaction(key, registrationID) })
	d.mu.Lock()
	if current, ok := d.transactions[key]; ok && current.registrationID == registrationID {
		current.stopContext = stop
		d.transactions[key] = current
	} else {
		stop()
	}
	d.mu.Unlock()
	var once sync.Once
	return func() {
		once.Do(func() {
			stop()
			d.unregisterTransaction(key, registrationID)
		})
	}, nil
}

func (d *Dispatcher) unregisterTransaction(key transactionKey, registrationID uint64) {
	d.mu.Lock()
	if route, ok := d.transactions[key]; ok && route.registrationID == registrationID {
		delete(d.transactions, key)
	}
	d.mu.Unlock()
}

func (d *Dispatcher) closeSession(id uint64, endpoint *packetEndpoint) {
	d.mu.Lock()
	if current := d.sessions[id]; current != endpoint {
		d.mu.Unlock()
		return
	}
	delete(d.sessions, id)
	if stop := d.sessionStops[id]; stop != nil {
		stop()
		delete(d.sessionStops, id)
	}
	key := iceSessionKey{socket: endpoint.socket, username: endpoint.username}
	delete(d.iceByUser, key)
	var invalidated []func(error)
	for tx, route := range d.transactions {
		if route.endpoint == endpoint {
			delete(d.transactions, tx)
			if route.stopContext != nil {
				route.stopContext()
			}
			if route.onInvalidated != nil {
				invalidated = append(invalidated, route.onInvalidated)
			}
		}
	}
	d.mu.Unlock()
	endpoint.close()
	for _, invalidate := range invalidated {
		invalidate(ErrDispatcherClosed)
	}
}

func (d *Dispatcher) closeEndpoint(endpoint *packetEndpoint) {
	d.mu.Lock()
	for id, current := range d.sessions {
		if current == endpoint {
			delete(d.sessions, id)
			if stop := d.sessionStops[id]; stop != nil {
				stop()
				delete(d.sessionStops, id)
			}
			delete(d.iceByUser, iceSessionKey{socket: endpoint.socket, username: endpoint.username})
		}
	}
	for key, route := range d.transactions {
		if route.endpoint == endpoint {
			delete(d.transactions, key)
			if route.stopContext != nil {
				route.stopContext()
			}
		}
	}
	d.mu.Unlock()
	endpoint.close()
}

func (d *Dispatcher) readLoop(socket int) {
	defer d.wg.Done()
	buffer := make([]byte, MaxPacketSize+1)
	for {
		n, addr, err := d.raw[socket].ReadFrom(buffer)
		if err != nil {
			if d.ctx.Err() != nil {
				return
			}
			if networkErr, ok := err.(net.Error); ok && networkErr.Timeout() {
				continue
			}
			return
		}
		d.mu.Lock()
		d.stats.Received++
		d.mu.Unlock()
		if n < 20 || n > MaxPacketSize || !stun.IsMessage(buffer[:n]) {
			d.dropMalformed()
			continue
		}
		message := stun.NewWithOptions(stun.WithStrict(true))
		if err := stun.Decode(buffer[:n], message); err != nil {
			d.dropMalformed()
			continue
		}
		udp, ok := addr.(*net.UDPAddr)
		if !ok || udp.Port < 1 || udp.Port > 65535 {
			d.dropMalformed()
			continue
		}
		var endpoint *packetEndpoint
		d.mu.Lock()
		if d.closed {
			d.mu.Unlock()
			return
		}
		generation := d.generation
		key := transactionKey{socket: socket, id: message.TransactionID}
		switch message.Type {
		case stun.BindingSuccess, stun.BindingError:
			route, exists := d.transactions[key]
			if exists && route.generation == generation && !route.endpoint.isClosed() {
				endpoint = route.endpoint
			} else if exists {
				d.stats.StaleDropped++
			} else {
				d.stats.UnknownDropped++
			}
		case stun.BindingRequest:
			username, hasUsername, validUsername := stunUsername(message)
			if hasUsername {
				iceKey := iceSessionKey{socket: socket, username: username}
				if validUsername {
					candidate := d.iceByUser[iceKey]
					if candidate != nil && candidate.generation == generation && !candidate.isClosed() {
						endpoint = candidate
					} else {
						d.stats.UnknownDropped++
					}
				} else {
					d.stats.MalformedDropped++
				}
			} else {
				endpoint = d.prnl[socket]
			}
		default:
			d.stats.UnknownDropped++
		}
		if endpoint != nil {
			if endpoint.class == dispatchICE && endpoint.generation != generation {
				d.stats.StaleDropped++
				endpoint = nil
			} else if endpoint.class == dispatchPRNL {
				d.stats.PRNLRouted++
			} else {
				d.stats.ICERouted++
			}
		}
		d.mu.Unlock()
		if endpoint == nil {
			continue
		}
		packet := datagram{data: append([]byte(nil), buffer[:n]...), addr: cloneUDPAddr(udp), generation: generation}
		select {
		case endpoint.queue <- packet:
		default:
			d.mu.Lock()
			d.stats.QueueFullDropped++
			d.mu.Unlock()
		}
	}
}

func (d *Dispatcher) dropMalformed() {
	d.mu.Lock()
	d.stats.MalformedDropped++
	d.mu.Unlock()
}

func stunUsername(message *stun.Message) (string, bool, bool) {
	usernameCount := 0
	for _, attribute := range message.Attributes {
		if attribute.Type == stun.AttrUsername {
			usernameCount++
		}
	}
	if usernameCount == 0 {
		return "", false, true
	}
	if usernameCount != 1 {
		return "", true, false
	}
	var username stun.Username
	if err := username.GetFrom(message); err != nil || len(username) == 0 || !validICEUsername(string(username)) {
		return "", true, false
	}
	return string(username), true, true
}

func validICEUsername(username string) bool {
	if len(username) == 0 || len(username) > iceUsernameMaxBytes {
		return false
	}
	for i := 0; i < len(username); i++ {
		if username[i] < 0x21 || username[i] > 0x7e {
			return false
		}
	}
	return true
}

func cloneUDPAddr(addr *net.UDPAddr) *net.UDPAddr {
	copy := *addr
	copy.IP = append(net.IP(nil), addr.IP...)
	return &copy
}

// Close stops the sole raw readers, closes logical endpoints, and releases the
// shared-socket references. It is safe to call more than once.
func (d *Dispatcher) Close() error {
	d.closeOnce.Do(func() {
		d.mu.Lock()
		d.closed = true
		if d.stopParent != nil {
			d.stopParent()
		}
		d.cancel()
		endpoints := append([]*packetEndpoint(nil), d.prnl...)
		for _, endpoint := range d.sessions {
			endpoints = append(endpoints, endpoint)
		}
		raw := append([]net.PacketConn(nil), d.raw...)
		d.transactions = make(map[transactionKey]transactionRoute)
		d.sessions = make(map[uint64]*packetEndpoint)
		for id, stop := range d.sessionStops {
			stop()
			delete(d.sessionStops, id)
		}
		d.iceByUser = make(map[iceSessionKey]*packetEndpoint)
		d.mu.Unlock()
		for _, endpoint := range endpoints {
			endpoint.close()
		}
		for _, socket := range raw {
			_ = socket.Close()
		}
		d.wg.Wait()
	})
	return nil
}

// ICESession is a session-scoped PacketConn endpoint for a future ICE engine.
// The caller must register each expected STUN transaction before writing it.
type ICESession struct {
	dispatcher  *Dispatcher
	endpoint    *packetEndpoint
	id          uint64
	stopContext func() bool
}

// RegisterTransaction permits one response transaction on this session's
// bound socket and current network generation.
func (s *ICESession) RegisterTransaction(ctx context.Context, id [stun.TransactionIDSize]byte) (func(), error) {
	return s.dispatcher.registerTransaction(ctx, s.endpoint, id, nil)
}

func (s *ICESession) ReadFrom(p []byte) (int, net.Addr, error) { return s.endpoint.ReadFrom(p) }
func (s *ICESession) WriteTo(p []byte, addr net.Addr) (int, error) {
	return s.endpoint.WriteTo(p, addr)
}
func (s *ICESession) Close() error {
	if s.stopContext != nil {
		s.stopContext()
	}
	s.dispatcher.closeSession(s.id, s.endpoint)
	return nil
}
func (s *ICESession) LocalAddr() net.Addr                { return s.endpoint.LocalAddr() }
func (s *ICESession) SetDeadline(t time.Time) error      { return s.endpoint.SetDeadline(t) }
func (s *ICESession) SetReadDeadline(t time.Time) error  { return s.endpoint.SetReadDeadline(t) }
func (s *ICESession) SetWriteDeadline(t time.Time) error { return s.endpoint.SetWriteDeadline(t) }

var _ net.PacketConn = (*ICESession)(nil)
