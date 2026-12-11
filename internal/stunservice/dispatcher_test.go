package stunservice

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/pion/stun/v3"
)

func TestDispatcherRoutesRegisteredTransactionsAndICEUsername(t *testing.T) {
	raw, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	dispatcher, err := NewDispatcher(context.Background(), []net.PacketConn{raw}, 7)
	if err != nil {
		_ = raw.Close()
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = dispatcher.Close() })
	client, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = client.Close() })

	ice, err := dispatcher.OpenICESession(context.Background(), 0, 7, "localUfrag")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ice.Close() })
	if !sameUDP(ice.LocalAddr(), raw.LocalAddr()) || !sameUDP(dispatcher.PRNLSockets()[0].LocalAddr(), raw.LocalAddr()) {
		t.Fatalf("logical endpoints changed the shared socket address: raw=%s ICE=%s PRNL=%s", raw.LocalAddr(), ice.LocalAddr(), dispatcher.PRNLSockets()[0].LocalAddr())
	}
	if _, err := ice.WriteTo([]byte("not STUN"), client.LocalAddr()); err == nil {
		t.Fatal("dispatcher allowed a non-STUN datagram on the shared socket")
	}
	outbound := makeBindingRequest(t, "")
	if _, err := ice.WriteTo(outbound, client.LocalAddr()); err != nil {
		t.Fatalf("write on shared socket: %v", err)
	}
	_ = client.SetReadDeadline(time.Now().Add(time.Second))
	var outboundBuf [MaxPacketSize]byte
	if n, source, err := client.ReadFromUDP(outboundBuf[:]); err != nil {
		t.Fatalf("read shared-socket write: %v", err)
	} else if !sameUDP(source, raw.LocalAddr()) {
		t.Fatalf("outgoing ICE datagram changed local socket identity: got %s, want %s", source, raw.LocalAddr())
	} else {
		request := stun.New()
		if err := stun.Decode(outboundBuf[:n], request); err != nil {
			t.Fatalf("decode outgoing ICE request: %v", err)
		}
		writeToDispatcher(t, client, raw.LocalAddr(), makeBindingSuccess(t, request.TransactionID))
		assertRead(t, ice, client.LocalAddr())
	}

	transaction := stun.NewTransactionID()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if _, err := ice.RegisterTransaction(ctx, transaction); err != nil {
		t.Fatal(err)
	}
	writeToDispatcher(t, client, raw.LocalAddr(), makeBindingSuccess(t, transaction))
	assertRead(t, ice, client.LocalAddr())

	unknown := stun.NewTransactionID()
	writeToDispatcher(t, client, raw.LocalAddr(), makeBindingSuccess(t, unknown))
	_ = ice.SetReadDeadline(time.Now().Add(30 * time.Millisecond))
	var buf [MaxPacketSize]byte
	if _, _, err := ice.ReadFrom(buf[:]); !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("unregistered ICE response was delivered: %v", err)
	}
	_ = ice.SetReadDeadline(time.Time{})

	writeToDispatcher(t, client, raw.LocalAddr(), makeBindingRequest(t, "localUfrag:remoteUfrag"))
	assertRead(t, ice, client.LocalAddr())
	writeToDispatcher(t, client, raw.LocalAddr(), makeBindingRequest(t, "localUfrag:otherRemote"))
	assertRead(t, ice, client.LocalAddr())
	writeToDispatcher(t, client, raw.LocalAddr(), makeBindingRequest(t, "localUfrag:"))
	writeToDispatcher(t, client, raw.LocalAddr(), makeBindingRequest(t, "unknown:session"))
	writeToDispatcher(t, client, raw.LocalAddr(), makeBindingRequest(t, ""))
	assertRead(t, dispatcher.PRNLSockets()[0], client.LocalAddr())

	writeToDispatcher(t, client, raw.LocalAddr(), []byte("not a STUN message"))
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		stats := dispatcher.Stats()
		if stats.UnknownDropped >= 2 && stats.MalformedDropped >= 1 {
			if stats.ICERouted < 3 || stats.PRNLRouted < 1 {
				t.Fatalf("unexpected routing counters: %+v", stats)
			}
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatalf("dispatcher did not record unknown and malformed drops: %+v", dispatcher.Stats())
}

func TestDispatcherScopesDuplicateTransactionIDsBySocket(t *testing.T) {
	first, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	second, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		_ = first.Close()
		t.Fatal(err)
	}
	dispatcher, err := NewDispatcher(context.Background(), []net.PacketConn{first, second}, 5)
	if err != nil {
		_ = first.Close()
		_ = second.Close()
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = dispatcher.Close() })
	iceA, err := dispatcher.OpenICESession(context.Background(), 0, 5, "localA")
	if err != nil {
		t.Fatal(err)
	}
	iceB, err := dispatcher.OpenICESession(context.Background(), 1, 5, "localB")
	if err != nil {
		_ = iceA.Close()
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = iceA.Close(); _ = iceB.Close() })
	var id [stun.TransactionIDSize]byte
	for i := range id {
		id[i] = byte(i + 1)
	}
	for _, session := range []*ICESession{iceA, iceB} {
		if _, err := session.RegisterTransaction(context.Background(), id); err != nil {
			t.Fatal(err)
		}
	}
	clientA, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = clientA.Close() })
	clientB, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = clientB.Close() })
	writeToDispatcher(t, clientA, first.LocalAddr(), makeBindingSuccess(t, id))
	writeToDispatcher(t, clientB, second.LocalAddr(), makeBindingSuccess(t, id))
	assertRead(t, iceA, clientA.LocalAddr())
	assertRead(t, iceB, clientB.LocalAddr())
}

func TestDispatcherBoundsQueuesAndInvalidatesNetworkGeneration(t *testing.T) {
	raw, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	dispatcher, err := NewDispatcher(context.Background(), []net.PacketConn{raw}, 3)
	if err != nil {
		_ = raw.Close()
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = dispatcher.Close() })
	client, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = client.Close() })
	ice, err := dispatcher.OpenICESession(context.Background(), 0, 3, "local")
	if err != nil {
		t.Fatal(err)
	}
	transaction := stun.NewTransactionID()
	if _, err := ice.RegisterTransaction(context.Background(), transaction); err != nil {
		t.Fatal(err)
	}
	response := makeBindingSuccess(t, transaction)
	for i := 0; i < iceQueueSize+4; i++ {
		writeToDispatcher(t, client, raw.LocalAddr(), response)
	}
	deadline := time.Now().Add(time.Second)
	for dispatcher.Stats().QueueFullDropped == 0 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if dispatcher.Stats().QueueFullDropped == 0 {
		t.Fatalf("ICE receive queue did not enforce its bound: %+v", dispatcher.Stats())
	}

	dispatcher.SetNetworkGeneration(4)
	_ = ice.SetReadDeadline(time.Now().Add(100 * time.Millisecond))
	var buf [MaxPacketSize]byte
	if _, _, err := ice.ReadFrom(buf[:]); !errors.Is(err, net.ErrClosed) {
		t.Fatalf("old-generation ICE session remained usable: %v", err)
	}
	if _, err := dispatcher.OpenICESession(context.Background(), 0, 3, "stale"); !errors.Is(err, ErrStaleNetworkGeneration) {
		t.Fatalf("stale generation was accepted: %v", err)
	}
	if _, err := dispatcher.OpenICESession(context.Background(), 0, 4, "new"); err != nil {
		t.Fatalf("current generation was rejected: %v", err)
	}
}

func TestDispatcherLimitsSessionsAndTransactionRegistrations(t *testing.T) {
	raw, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	dispatcher, err := NewDispatcher(context.Background(), []net.PacketConn{raw}, 1)
	if err != nil {
		_ = raw.Close()
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = dispatcher.Close() })
	sessions := make([]*ICESession, 0, maxICESessions)
	for i := 0; i < maxICESessions; i++ {
		session, err := dispatcher.OpenICESession(context.Background(), 0, 1, fmt.Sprintf("local-%d", i))
		if err != nil {
			t.Fatalf("open bounded session %d: %v", i, err)
		}
		sessions = append(sessions, session)
	}
	for i, session := range sessions {
		t.Cleanup(func() { _ = session.Close() })
		for transactionIndex := 0; transactionIndex < maxDispatchPending/maxICESessions; transactionIndex++ {
			id := stun.NewTransactionID()
			if _, err := session.RegisterTransaction(context.Background(), id); err != nil {
				t.Fatalf("register bounded transaction %d/%d: %v", i, transactionIndex, err)
			}
		}
	}
	if _, err := sessions[0].RegisterTransaction(context.Background(), stun.NewTransactionID()); err == nil {
		t.Fatal("dispatcher accepted more than its global transaction limit")
	}
	if _, err := dispatcher.OpenICESession(context.Background(), 0, 1, "overflow:session"); err == nil {
		t.Fatal("dispatcher accepted more than its concurrent session limit")
	}
}

func TestDispatcherConcurrentCancellationGenerationAndShutdown(t *testing.T) {
	raw, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	dispatcher, err := NewDispatcher(context.Background(), []net.PacketConn{raw}, 9)
	if err != nil {
		_ = raw.Close()
		t.Fatal(err)
	}
	sessions := make([]*ICESession, 4)
	for i := range sessions {
		sessions[i], err = dispatcher.OpenICESession(context.Background(), 0, 9, fmt.Sprintf("local-%d", i))
		if err != nil {
			_ = dispatcher.Close()
			t.Fatal(err)
		}
	}
	var wg sync.WaitGroup
	for _, session := range sessions {
		wg.Add(1)
		go func(session *ICESession) {
			defer wg.Done()
			for i := 0; i < 20; i++ {
				id := stun.NewTransactionID()
				if unregister, err := session.RegisterTransaction(context.Background(), id); err == nil {
					unregister()
				}
			}
		}(session)
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		for generation := uint64(10); generation < 15; generation++ {
			dispatcher.SetNetworkGeneration(generation)
		}
	}()
	wg.Wait()
	_ = dispatcher.Close()
	for _, session := range sessions {
		_ = session.Close()
	}
	if _, err := dispatcher.OpenICESession(context.Background(), 0, 14, "closed"); !errors.Is(err, ErrDispatcherClosed) {
		t.Fatalf("closed dispatcher accepted a session: %v", err)
	}
}

func TestDispatcherParentCancellationClosesSharedSocket(t *testing.T) {
	raw, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	parent, cancel := context.WithCancel(context.Background())
	dispatcher, err := NewDispatcher(parent, []net.PacketConn{raw}, 1)
	if err != nil {
		_ = raw.Close()
		t.Fatal(err)
	}
	cancel()
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		if _, err := raw.WriteTo([]byte("x"), raw.LocalAddr()); err != nil {
			if errors.Is(err, net.ErrClosed) {
				return
			}
			t.Fatalf("unexpected write error after parent cancellation: %v", err)
		}
		time.Sleep(time.Millisecond)
	}
	_ = dispatcher.Close()
	t.Fatal("parent cancellation did not close the shared socket")
}

func TestICESessionAndTransactionContextCancellationReleaseState(t *testing.T) {
	raw, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	dispatcher, err := NewDispatcher(context.Background(), []net.PacketConn{raw}, 2)
	if err != nil {
		_ = raw.Close()
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = dispatcher.Close() })
	sessionCtx, cancelSession := context.WithCancel(context.Background())
	session, err := dispatcher.OpenICESession(sessionCtx, 0, 2, "local")
	if err != nil {
		t.Fatal(err)
	}
	txCtx, cancelTransaction := context.WithCancel(context.Background())
	id := stun.NewTransactionID()
	if _, err := session.RegisterTransaction(txCtx, id); err != nil {
		t.Fatal(err)
	}
	cancelTransaction()
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		dispatcher.mu.Lock()
		_, exists := dispatcher.transactions[transactionKey{socket: 0, id: id}]
		dispatcher.mu.Unlock()
		if !exists {
			break
		}
		time.Sleep(time.Millisecond)
	}
	dispatcher.mu.Lock()
	_, transactionStillRegistered := dispatcher.transactions[transactionKey{socket: 0, id: id}]
	dispatcher.mu.Unlock()
	if transactionStillRegistered {
		t.Fatal("transaction remained registered after its context was cancelled")
	}
	cancelSession()
	deadline = time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		dispatcher.mu.Lock()
		count := len(dispatcher.sessions)
		dispatcher.mu.Unlock()
		if count == 0 {
			break
		}
		time.Sleep(time.Millisecond)
	}
	if _, err := dispatcher.OpenICESession(context.Background(), 0, 2, "local"); err != nil {
		t.Fatalf("cancelled session did not release its username registration: %v", err)
	}
}

func writeToDispatcher(t *testing.T, client *net.UDPConn, target net.Addr, packet []byte) {
	t.Helper()
	udp, ok := target.(*net.UDPAddr)
	if !ok {
		t.Fatalf("unexpected target address %T", target)
	}
	if _, err := client.WriteToUDP(packet, udp); err != nil {
		t.Fatal(err)
	}
}

func makeBindingSuccess(t *testing.T, id [stun.TransactionIDSize]byte) []byte {
	t.Helper()
	message := stun.New()
	message.Type = stun.BindingSuccess
	message.TransactionID = id
	if err := (&stun.XORMappedAddress{IP: net.IPv4(192, 0, 2, 10), Port: 40000}).AddTo(message); err != nil {
		t.Fatal(err)
	}
	message.Encode()
	return append([]byte(nil), message.Raw...)
}

func makeBindingRequest(t *testing.T, username string) []byte {
	t.Helper()
	message := stun.New()
	message.Type = stun.BindingRequest
	message.TransactionID = stun.NewTransactionID()
	if username != "" {
		if err := stun.Username(username).AddTo(message); err != nil {
			t.Fatal(err)
		}
	}
	message.Encode()
	return append([]byte(nil), message.Raw...)
}

func assertRead(t *testing.T, conn net.PacketConn, expectedSource net.Addr) {
	t.Helper()
	_ = conn.SetReadDeadline(time.Now().Add(time.Second))
	var buf [MaxPacketSize]byte
	_, source, err := conn.ReadFrom(buf[:])
	if err != nil {
		t.Fatalf("expected routed datagram: %v", err)
	}
	if !sameUDP(source, expectedSource) {
		t.Fatalf("routed datagram source changed: got %v, want %v", source, expectedSource)
	}
	_ = conn.SetReadDeadline(time.Time{})
}
