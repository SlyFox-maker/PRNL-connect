package stunservice

import (
	"errors"
	"net"
	"os"
	"sync"
	"time"

	"github.com/pion/stun/v3"
)

type packetEndpoint struct {
	dispatcher *Dispatcher
	socket     int
	class      dispatchClass
	username   string
	generation uint64
	queue      chan datagram
	done       chan struct{}
	closeOnce  sync.Once

	deadlineMu      sync.Mutex
	readDeadline    time.Time
	writeDeadline   time.Time
	deadlineChanged chan struct{}
}

func newPacketEndpoint(dispatcher *Dispatcher, socket int, class dispatchClass, username string, generation uint64, queueSize int) *packetEndpoint {
	return &packetEndpoint{
		dispatcher: dispatcher, socket: socket, class: class, username: username,
		generation: generation, queue: make(chan datagram, queueSize), done: make(chan struct{}),
		deadlineChanged: make(chan struct{}, 1),
	}
}

func (e *packetEndpoint) ReadFrom(p []byte) (int, net.Addr, error) {
	for {
		if e.isClosed() {
			return 0, nil, net.ErrClosed
		}
		e.dispatcher.mu.Lock()
		closed := e.dispatcher.closed
		generation := e.dispatcher.generation
		e.dispatcher.mu.Unlock()
		if closed {
			return 0, nil, net.ErrClosed
		}
		if e.class == dispatchICE && e.generation != generation {
			return 0, nil, ErrStaleNetworkGeneration
		}
		e.deadlineMu.Lock()
		deadline := e.readDeadline
		e.deadlineMu.Unlock()
		var timer *time.Timer
		var timeout <-chan time.Time
		if !deadline.IsZero() {
			remaining := time.Until(deadline)
			if remaining <= 0 {
				return 0, nil, os.ErrDeadlineExceeded
			}
			timer = time.NewTimer(remaining)
			timeout = timer.C
		}
		select {
		case packet := <-e.queue:
			if timer != nil {
				timer.Stop()
			}
			e.dispatcher.mu.Lock()
			currentGeneration := e.dispatcher.generation
			e.dispatcher.mu.Unlock()
			if packet.generation != currentGeneration {
				e.dispatcher.mu.Lock()
				e.dispatcher.stats.StaleDropped++
				e.dispatcher.mu.Unlock()
				continue
			}
			return copy(p, packet.data), packet.addr, nil
		case <-e.done:
			if timer != nil {
				timer.Stop()
			}
			return 0, nil, net.ErrClosed
		case <-e.dispatcher.ctx.Done():
			if timer != nil {
				timer.Stop()
			}
			return 0, nil, net.ErrClosed
		case <-timeout:
			return 0, nil, os.ErrDeadlineExceeded
		case <-e.deadlineChanged:
			if timer != nil {
				timer.Stop()
			}
		}
	}
}

func (e *packetEndpoint) WriteTo(p []byte, addr net.Addr) (int, error) {
	if e.isClosed() {
		return 0, net.ErrClosed
	}
	if len(p) == 0 || len(p) > MaxPacketSize {
		return 0, errors.New("shared STUN datagram exceeds the packet limit")
	}
	if !supportedOutboundSTUN(p) {
		return 0, errors.New("shared UDP dispatcher accepts only supported STUN messages")
	}
	udp, ok := addr.(*net.UDPAddr)
	if !ok || udp.Port < 1 || udp.Port > 65535 || len(udp.IP) == 0 || udp.IP.IsUnspecified() || udp.IP.IsMulticast() {
		return 0, errors.New("invalid shared UDP destination")
	}
	e.deadlineMu.Lock()
	writeDeadline := e.writeDeadline
	e.deadlineMu.Unlock()
	if !writeDeadline.IsZero() && !time.Now().Before(writeDeadline) {
		return 0, os.ErrDeadlineExceeded
	}
	e.dispatcher.mu.Lock()
	closed := e.dispatcher.closed
	currentGeneration := e.dispatcher.generation
	e.dispatcher.mu.Unlock()
	if closed {
		return 0, net.ErrClosed
	}
	if e.class == dispatchICE && e.generation != currentGeneration {
		return 0, ErrStaleNetworkGeneration
	}
	return e.dispatcher.raw[e.socket].WriteTo(p, addr)
}

func supportedOutboundSTUN(packet []byte) bool {
	if len(packet) < 20 || len(packet) > MaxPacketSize || !stun.IsMessage(packet) {
		return false
	}
	message := stun.NewWithOptions(stun.WithStrict(true))
	if err := stun.Decode(packet, message); err != nil {
		return false
	}
	return message.Type == stun.BindingRequest || message.Type == stun.BindingSuccess || message.Type == stun.BindingError
}

func (e *packetEndpoint) Close() error {
	e.dispatcher.closeEndpoint(e)
	return nil
}

func (e *packetEndpoint) LocalAddr() net.Addr {
	return e.dispatcher.raw[e.socket].LocalAddr()
}

func (e *packetEndpoint) SetDeadline(t time.Time) error {
	e.deadlineMu.Lock()
	e.readDeadline = t
	e.writeDeadline = t
	e.deadlineMu.Unlock()
	e.signalDeadlineChange()
	return nil
}

func (e *packetEndpoint) SetReadDeadline(t time.Time) error {
	e.deadlineMu.Lock()
	e.readDeadline = t
	e.deadlineMu.Unlock()
	e.signalDeadlineChange()
	return nil
}

func (e *packetEndpoint) SetWriteDeadline(t time.Time) error {
	e.deadlineMu.Lock()
	e.writeDeadline = t
	e.deadlineMu.Unlock()
	return nil
}

func (e *packetEndpoint) signalDeadlineChange() {
	select {
	case e.deadlineChanged <- struct{}{}:
	default:
	}
}

func (e *packetEndpoint) isClosed() bool {
	select {
	case <-e.done:
		return true
	default:
		return false
	}
}

func (e *packetEndpoint) close() {
	e.closeOnce.Do(func() { close(e.done) })
}

var _ net.PacketConn = (*packetEndpoint)(nil)
