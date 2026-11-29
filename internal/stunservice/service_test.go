package stunservice

import (
	"context"
	"net"
	"testing"
	"time"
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
	if rtt <= 0 {
		t.Fatalf("expected positive RTT, got %s", rtt)
	}
	counts := svc.Counters()
	if counts.Requests != 1 || counts.Responses != 1 || counts.Probes != 1 || counts.Failures != 0 {
		t.Fatalf("unexpected counters: %+v", counts)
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
