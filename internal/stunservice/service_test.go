package stunservice

import (
	"context"
	"errors"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/pion/stun/v3"
)

func TestBindingProbeUsesSharedPacketSocket(t *testing.T) {
	packet, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	svc, err := New(context.Background(), []net.PacketConn{packet}, ModeEnabled)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Close() })

	target := packet.LocalAddr().(*net.UDPAddr)
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	mapped, rtt, err := svc.Probe(ctx, 0, target)
	if err != nil {
		t.Fatal(err)
	}
	if !mapped.IP.Equal(net.IPv4(127, 0, 0, 1)) || mapped.Port != target.Port {
		t.Fatalf("unexpected mapped endpoint: %s", mapped)
	}
	// The Windows clock may resolve this loopback exchange to zero duration.
	if rtt < 0 {
		t.Fatalf("expected non-negative RTT, got %s", rtt)
	}
	counts := svc.Counters()
	if counts.Requests != 1 || counts.Responses != 1 || counts.Probes != 1 || counts.Failures != 0 {
		t.Fatalf("unexpected counters: %+v", counts)
	}
}

func TestHairpinProbeRoutesOneUseNonceToGenerationBoundSharedSocket(t *testing.T) {
	shared, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	svc, err := NewForGeneration(context.Background(), []net.PacketConn{shared}, ModeDisabled, 7)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Close() })

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := svc.ProbeHairpin(ctx, 0, 7, shared.LocalAddr().(*net.UDPAddr)); err != nil {
		t.Fatalf("returned one-use nonce was not recognized by the sole shared-socket dispatcher: %v", err)
	}
	if err := svc.ProbeHairpin(ctx, 0, 8, shared.LocalAddr().(*net.UDPAddr)); !errors.Is(err, ErrNetworkGenerationChanged) {
		t.Fatalf("stale network generation was not rejected: %v", err)
	}
}

func TestBindingProbeIPv6WhenAvailable(t *testing.T) {
	packet, err := net.ListenUDP("udp6", &net.UDPAddr{IP: net.ParseIP("::1")})
	if err != nil {
		t.Skipf("IPv6 loopback is unavailable: %v", err)
	}
	svc, err := New(context.Background(), []net.PacketConn{packet}, ModeEnabled)
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	mapped, _, err := svc.Probe(ctx, 0, packet.LocalAddr().(*net.UDPAddr))
	if err != nil {
		t.Fatal(err)
	}
	if mapped.IP.To4() != nil || !mapped.IP.Equal(net.ParseIP("::1")) {
		t.Fatalf("unexpected IPv6 mapped address %s", mapped)
	}
}

func TestMalformedAndOversizeDatagramsReceiveNoReply(t *testing.T) {
	server, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	svc, err := New(context.Background(), []net.PacketConn{server}, ModeEnabled)
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	client, err := net.DialUDP("udp4", nil, server.LocalAddr().(*net.UDPAddr))
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	for _, payload := range [][]byte{[]byte("not stun"), make([]byte, MaxPacketSize+1)} {
		if _, err := client.Write(payload); err != nil {
			t.Fatal(err)
		}
		_ = client.SetReadDeadline(time.Now().Add(40 * time.Millisecond))
		var response [64]byte
		if _, err := client.Read(response[:]); err == nil {
			t.Fatal("malformed or oversized datagram received a response")
		}
	}
}

func TestProbeRejectsWrongTransactionIDAndWrongResponseSource(t *testing.T) {
	for _, test := range []struct {
		name      string
		wrongTxID bool
		wrongFrom bool
	}{
		{name: "transaction id", wrongTxID: true},
		{name: "response source", wrongFrom: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			shared, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
			if err != nil {
				t.Fatal(err)
			}
			provider, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
			if err != nil {
				_ = shared.Close()
				t.Fatal(err)
			}
			spoof, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
			if err != nil {
				_ = shared.Close()
				_ = provider.Close()
				t.Fatal(err)
			}
			t.Cleanup(func() {
				_ = shared.Close()
				_ = provider.Close()
				_ = spoof.Close()
			})
			svc, err := New(context.Background(), []net.PacketConn{shared}, ModeDisabled)
			if err != nil {
				t.Fatal(err)
			}
			defer svc.Close()

			responseDone := make(chan error, 1)
			go func() {
				buffer := make([]byte, 2048)
				_ = provider.SetReadDeadline(time.Now().Add(time.Second))
				n, source, err := provider.ReadFromUDP(buffer)
				if err != nil {
					responseDone <- err
					return
				}
				request := stun.New()
				if err := stun.Decode(buffer[:n], request); err != nil {
					responseDone <- err
					return
				}
				response := stun.New()
				if err := response.Build(request, stun.BindingSuccess, &stun.XORMappedAddress{IP: net.IPv4(8, 8, 8, 8), Port: source.Port}); err != nil {
					responseDone <- err
					return
				}
				sender := provider
				if test.wrongTxID {
					response.Raw[8] ^= 0xff
				}
				if test.wrongFrom {
					sender = spoof
				}
				_, err = sender.WriteToUDP(response.Raw, source)
				responseDone <- err
			}()

			ctx, cancel := context.WithTimeout(context.Background(), 350*time.Millisecond)
			defer cancel()
			_, _, err = svc.Probe(ctx, 0, provider.LocalAddr().(*net.UDPAddr))
			if err == nil {
				t.Fatal("invalid response was accepted")
			}
			if test.wrongFrom && !strings.Contains(err.Error(), "source did not match") {
				t.Fatalf("wrong source was not classified: %v", err)
			}
			if test.wrongTxID && !errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("wrong transaction response should be ignored until timeout: %v", err)
			}
			if err := <-responseDone; err != nil {
				t.Fatalf("fake provider response: %v", err)
			}
		})
	}
}

func TestPRNLResponsePendingIsScopedToSharedSocket(t *testing.T) {
	first, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	second, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		_ = first.Close()
		t.Fatal(err)
	}
	svc, err := NewForGeneration(context.Background(), []net.PacketConn{first, second}, ModeDisabled, 1)
	if err != nil {
		_ = first.Close()
		_ = second.Close()
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Close() })

	transaction := stun.NewTransactionID()
	firstResult := make(chan pendingResult, 1)
	secondResult := make(chan pendingResult, 1)
	svc.mu.Lock()
	svc.pending[pendingKey{socket: 0, id: transaction}] = firstResult
	svc.pending[pendingKey{socket: 1, id: transaction}] = secondResult
	svc.mu.Unlock()
	message := stun.New()
	message.Type = stun.BindingSuccess
	message.TransactionID = transaction
	svc.handleResponse(1, second.LocalAddr(), message)

	select {
	case <-secondResult:
	default:
		t.Fatal("response was not delivered to its socket-scoped transaction")
	}
	select {
	case <-firstResult:
		t.Fatal("response crossed into a pending transaction on another socket")
	default:
	}
}

func TestProbeIsInvalidatedByNetworkGenerationChange(t *testing.T) {
	shared, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	provider, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		_ = shared.Close()
		t.Fatal(err)
	}
	svc, err := NewForGeneration(context.Background(), []net.PacketConn{shared}, ModeDisabled, 4)
	if err != nil {
		_ = shared.Close()
		_ = provider.Close()
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = svc.Close()
		_ = provider.Close()
	})
	probeDone := make(chan error, 1)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_, _, err := svc.Probe(ctx, 0, provider.LocalAddr().(*net.UDPAddr))
		probeDone <- err
	}()
	buffer := make([]byte, 128)
	_ = provider.SetReadDeadline(time.Now().Add(time.Second))
	if _, _, err := provider.ReadFromUDP(buffer); err != nil {
		t.Fatalf("probe did not send before network change: %v", err)
	}
	svc.SetNetworkGeneration(5)
	select {
	case err := <-probeDone:
		if !errors.Is(err, ErrNetworkGenerationChanged) {
			t.Fatalf("pending probe was not invalidated by network generation: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("pending probe remained alive after network generation changed")
	}
}

func TestDisabledModeDoesNotAnswer(t *testing.T) {
	packet, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	svc, err := New(context.Background(), []net.PacketConn{packet}, ModeDisabled)
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	if err := svc.SetMode(Mode("invalid")); err == nil {
		t.Fatal("expected invalid mode error")
	}
	if svc.Mode() != ModeDisabled {
		t.Fatalf("invalid mode changed state: %s", svc.Mode())
	}
}

func TestRateLimitMapRemainsBounded(t *testing.T) {
	svc := &Service{peers: make(map[string]bucket), global: bucket{tokens: 1000, last: time.Now()}}
	now := time.Now()
	for i := 0; i < maxRatePeers+25; i++ {
		svc.allowLocked(net.IPv4(byte(i>>16), byte(i>>8), byte(i), 1).String(), now)
	}
	if len(svc.peers) > maxRatePeers {
		t.Fatalf("source rate map grew to %d", len(svc.peers))
	}
}

func TestPerSourceRateLimitRejectsExcessRequests(t *testing.T) {
	svc := &Service{peers: make(map[string]bucket), global: bucket{tokens: 100, last: time.Now()}}
	now := time.Now()
	for i := 0; i < 10; i++ {
		if !svc.allowLocked("198.51.100.1", now) {
			t.Fatalf("request %d was rejected before the burst limit", i+1)
		}
	}
	if svc.allowLocked("198.51.100.1", now) {
		t.Fatal("request beyond per-source burst was accepted")
	}
}
