package chat

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	libp2p "github.com/libp2p/go-libp2p"
	"github.com/libp2p/go-libp2p/core/host"
	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peer"
)

func TestValidatePayloadAndMessageID(t *testing.T) {
	for _, value := range []string{"Hello", "Привет", "Hola, mundo", "日本語"} {
		if err := ValidatePayload(value); err != nil {
			t.Errorf("valid UTF-8 payload %q rejected: %v", value, err)
		}
	}
	if err := ValidatePayload(""); err == nil {
		t.Fatal("empty message accepted")
	}
	if err := ValidatePayload(string([]byte{0xff})); err == nil {
		t.Fatal("invalid UTF-8 accepted")
	}
	if err := ValidatePayload(strings.Repeat("é", MaxPayloadBytes/2+1)); err == nil {
		t.Fatal("oversized UTF-8 payload accepted")
	}
	if err := ValidateMessageID(strings.Repeat("a", 32)); err != nil {
		t.Fatalf("valid ID rejected: %v", err)
	}
	for _, id := range []string{"", strings.Repeat("A", 32), strings.Repeat("a", 30), strings.Repeat("g", 32)} {
		if err := ValidateMessageID(id); err == nil {
			t.Errorf("invalid message ID accepted: %q", id)
		}
	}
}

func TestFrameRejectsOversizeUnknownAndTrailingData(t *testing.T) {
	var oversized bytes.Buffer
	oversized.Write([]byte{0, 1, 0, 1})
	if _, err := readFrame(&oversized); err == nil {
		t.Fatal("oversized frame accepted")
	}
	for _, raw := range []string{
		`{"version":"1.0.0","id":"00000000000000000000000000000000","type":"message","payload":"x","timestamp":"2026-01-01T00:00:00Z","unexpected":true}`,
		`{"version":"1.0.0"}{"version":"1.0.0"}`,
	} {
		var encoded bytes.Buffer
		encoded.Write([]byte{0, 0, 0, byte(len(raw))})
		encoded.WriteString(raw)
		if _, err := readFrame(&encoded); err == nil {
			t.Errorf("invalid frame accepted: %s", raw)
		}
	}
}

func TestDeduplicationAndRateLimit(t *testing.T) {
	s := &Service{conversations: make(map[peer.ID]*conversation), dedup: make(map[dedupKey]dedupEntry), rate: make(map[peer.ID][]time.Time), rateSeen: make(map[peer.ID]time.Time)}
	id := peer.ID("remote-peer")
	base := time.Now().UTC()
	for i := 0; i < MaxMessagesPerPeerPerMinute; i++ {
		request := wireMessage{ID: fmt.Sprintf("%032x", i+1), Payload: "hello", Timestamp: base}
		accepted, _, duplicate := s.accept(id, request)
		if !accepted || duplicate {
			t.Fatalf("message %d was not accepted", i)
		}
	}
	request := wireMessage{ID: fmt.Sprintf("%032x", MaxMessagesPerPeerPerMinute+1), Payload: "hello", Timestamp: base}
	if accepted, code, _ := s.accept(id, request); accepted || code != "rate_limited" {
		t.Fatalf("rate limit result: accepted=%t code=%q", accepted, code)
	}
	if got := len(s.History(id)); got != MaxMessagesPerConversation {
		t.Fatalf("stored %d messages, want bounded conversation size %d", got, MaxMessagesPerConversation)
	}

	duplicate := wireMessage{ID: fmt.Sprintf("%032x", 1), Payload: "hello", Timestamp: base}
	accepted, _, wasDuplicate := s.accept(id, duplicate)
	if !accepted || !wasDuplicate || len(s.History(id)) != MaxMessagesPerConversation {
		t.Fatal("duplicate message was not acknowledged without re-delivery")
	}
	duplicate.Payload = "different"
	if accepted, code, _ := s.accept(id, duplicate); accepted || code != "message_id_conflict" {
		t.Fatalf("conflicting duplicate result: accepted=%t code=%q", accepted, code)
	}
}

func TestHistoryRemainsBoundedAndMarkRead(t *testing.T) {
	s := &Service{conversations: make(map[peer.ID]*conversation)}
	id := peer.ID("peer-one")
	for i := 0; i < MaxHistoryMessages+25; i++ {
		s.storeMessage(id, Message{ID: fmt.Sprintf("%032x", i+1), PeerID: id.String(), Payload: "x", Direction: "incoming", Status: "received", Timestamp: time.Now()}, true)
	}
	if got := len(s.History(id)); got > MaxMessagesPerConversation {
		t.Fatalf("conversation history unbounded: %d", got)
	}
	s.mu.Lock()
	count, unread := s.messageCount, s.conversations[id].unread
	s.mu.Unlock()
	if count > MaxHistoryMessages || unread > count {
		t.Fatalf("history accounting invalid: count=%d unread=%d", count, unread)
	}
	s.MarkRead(id)
	if got := s.Conversations()[0].Unread; got != 0 {
		t.Fatalf("unread count after mark-read = %d", got)
	}
}

func TestSanitizeDisplayKeepsUnicodeAndMakesControlsVisible(t *testing.T) {
	got := SanitizeDisplay("Привет\x1b[31mred\r\x7f\nnext\t✓")
	if strings.ContainsRune(got, '\x1b') || strings.ContainsRune(got, '\r') || strings.ContainsRune(got, '\x7f') {
		t.Fatalf("terminal controls remain: %q", got)
	}
	if !strings.Contains(got, "␍") || !strings.Contains(got, "Привет") || !strings.Contains(got, "✓") || !strings.Contains(got, "↵") {
		t.Fatalf("unexpected sanitized text: %q", got)
	}
}

func TestDirectAuthenticatedChatAndAcknowledgement(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	a, err := libp2p.New(libp2p.ListenAddrStrings("/ip4/127.0.0.1/tcp/0"))
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	b, err := libp2p.New(libp2p.ListenAddrStrings("/ip4/127.0.0.1/tcp/0"))
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	serviceA, err := New(ctx, a, func(callCtx context.Context, id peer.ID) error {
		return a.Connect(callCtx, peer.AddrInfo{ID: id, Addrs: a.Peerstore().Addrs(id)})
	})
	if err != nil {
		t.Fatal(err)
	}
	defer serviceA.Close()
	serviceB, err := New(ctx, b, func(callCtx context.Context, id peer.ID) error {
		return b.Connect(callCtx, peer.AddrInfo{ID: id, Addrs: b.Peerstore().Addrs(id)})
	})
	if err != nil {
		t.Fatal(err)
	}
	defer serviceB.Close()
	if err := a.Connect(ctx, peer.AddrInfo{ID: b.ID(), Addrs: b.Addrs()}); err != nil {
		t.Fatal(err)
	}
	payload := "Привет, mundo — hello 世界"
	sent, err := serviceA.Send(ctx, b.ID(), payload)
	if err != nil {
		t.Fatalf("send: %v", err)
	}
	if sent.Status != "delivered" {
		t.Fatalf("status=%q, want delivered", sent.Status)
	}
	history := serviceB.History(a.ID())
	if len(history) != 1 || history[0].Payload != payload || history[0].PeerID != a.ID().String() {
		t.Fatalf("authenticated incoming history mismatch: %+v", history)
	}
	reply, err := serviceB.Send(ctx, a.ID(), "Ответ recibido")
	if err != nil || reply.Status != "delivered" {
		t.Fatalf("reply: %+v, %v", reply, err)
	}
	if got := serviceA.History(b.ID()); len(got) != 2 || got[1].Payload != "Ответ recibido" {
		t.Fatalf("reply was not received: %+v", got)
	}
}

func TestSendNoDialDoesNotInvokeConnectorForDisconnectedPeer(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	a, err := libp2p.New(libp2p.ListenAddrStrings("/ip4/127.0.0.1/tcp/0"))
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	b, err := libp2p.New(libp2p.ListenAddrStrings("/ip4/127.0.0.1/tcp/0"))
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	connectCalls := 0
	service, err := New(ctx, a, func(context.Context, peer.ID) error {
		connectCalls++
		return errors.New("unexpected dial")
	})
	if err != nil {
		t.Fatal(err)
	}
	defer service.Close()

	noDialCtx := network.WithNoDial(ctx, "test must use an existing connection")
	if _, err := service.Send(noDialCtx, b.ID(), "bounded no-dial test"); err == nil {
		t.Fatal("Chat send unexpectedly succeeded without a connection")
	}
	if connectCalls != 0 {
		t.Fatalf("no-dial Chat invoked the Core connector %d times", connectCalls)
	}
	if got := service.History(b.ID()); len(got) != 0 {
		t.Fatalf("no-dial Chat recorded an unsent user message: %+v", got)
	}
	if got := a.Network().Connectedness(b.ID()); got == network.Connected || got == network.Limited {
		t.Fatal("no-dial Chat unexpectedly established a connection")
	}
}

func TestDirectQUICChat(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	a, err := libp2p.New(libp2p.ListenAddrStrings("/ip4/127.0.0.1/udp/0/quic-v1"))
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	b, err := libp2p.New(libp2p.ListenAddrStrings("/ip4/127.0.0.1/udp/0/quic-v1"))
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	serviceA, err := New(ctx, a, func(callCtx context.Context, id peer.ID) error {
		return a.Connect(callCtx, peer.AddrInfo{ID: id, Addrs: a.Peerstore().Addrs(id)})
	})
	if err != nil {
		t.Fatal(err)
	}
	defer serviceA.Close()
	serviceB, err := New(ctx, b, func(callCtx context.Context, id peer.ID) error {
		return b.Connect(callCtx, peer.AddrInfo{ID: id, Addrs: b.Peerstore().Addrs(id)})
	})
	if err != nil {
		t.Fatal(err)
	}
	defer serviceB.Close()
	if err := a.Connect(ctx, peer.AddrInfo{ID: b.ID(), Addrs: b.Addrs()}); err != nil {
		t.Fatalf("connect via QUIC listener: %v", err)
	}
	message, err := serviceA.Send(ctx, b.ID(), "QUIC application data · Привет")
	if err != nil || message.Status != "delivered" {
		t.Fatalf("QUIC message: %+v err=%v", message, err)
	}
	if len(serviceB.History(a.ID())) != 1 {
		t.Fatal("QUIC application message was not stored by the recipient")
	}
}

func TestIndependentConversationsAmongThreeDirectPeers(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	hosts := make([]host.Host, 3)
	services := make([]*Service, 3)
	for i := range hosts {
		h, err := libp2p.New(libp2p.ListenAddrStrings("/ip4/127.0.0.1/tcp/0"))
		if err != nil {
			t.Fatal(err)
		}
		hosts[i] = h
		t.Cleanup(func() { _ = h.Close() })
	}
	for i, h := range hosts {
		current := h
		s, err := New(ctx, current, func(callCtx context.Context, id peer.ID) error {
			return current.Connect(callCtx, peer.AddrInfo{ID: id, Addrs: current.Peerstore().Addrs(id)})
		})
		if err != nil {
			t.Fatal(err)
		}
		services[i] = s
		t.Cleanup(func() { _ = s.Close() })
	}
	for i := range hosts {
		for j := i + 1; j < len(hosts); j++ {
			if err := hosts[i].Connect(ctx, peer.AddrInfo{ID: hosts[j].ID(), Addrs: hosts[j].Addrs()}); err != nil {
				t.Fatalf("connect peers %d and %d: %v", i, j, err)
			}
		}
	}
	for _, item := range []struct {
		from, to int
		text     string
	}{{0, 1, "A → B"}, {2, 1, "C → B"}, {1, 0, "B → A"}} {
		message, err := services[item.from].Send(ctx, hosts[item.to].ID(), item.text)
		if err != nil || message.Status != "delivered" {
			t.Fatalf("peer %d to %d: %+v %v", item.from, item.to, message, err)
		}
	}
	if got := services[1].History(hosts[0].ID()); len(got) != 2 || got[0].Payload != "A → B" || got[1].Payload != "B → A" {
		t.Fatalf("A/B conversation contaminated: %+v", got)
	}
	if got := services[1].History(hosts[2].ID()); len(got) != 1 || got[0].Payload != "C → B" {
		t.Fatalf("C/B conversation contaminated: %+v", got)
	}
	if got := services[0].History(hosts[1].ID()); len(got) != 2 || got[1].Payload != "B → A" {
		t.Fatalf("A/B reply missing: %+v", got)
	}
}

func TestUnsupportedProtocolVersionIsRejected(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	a, err := libp2p.New(libp2p.ListenAddrStrings("/ip4/127.0.0.1/tcp/0"))
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	b, err := libp2p.New(libp2p.ListenAddrStrings("/ip4/127.0.0.1/tcp/0"))
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	service, err := New(ctx, b, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer service.Close()
	if err := a.Connect(ctx, peer.AddrInfo{ID: b.ID(), Addrs: b.Addrs()}); err != nil {
		t.Fatal(err)
	}
	stream, err := a.NewStream(ctx, b.ID(), ProtocolID)
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Close()
	request := wireMessage{Version: "9.9.9", ID: "0123456789abcdef0123456789abcdef", Type: "message", Payload: "test", Timestamp: time.Now().UTC()}
	if err := writeFrame(stream, request); err != nil {
		t.Fatal(err)
	}
	ack, err := readFrame(stream)
	if err != nil {
		t.Fatal(err)
	}
	if ack.Type != "ack" || ack.Accepted || ack.Code != "version_mismatch" {
		t.Fatalf("unsupported version response: %+v", ack)
	}
}

func TestSendFailureIsNotMarkedDelivered(t *testing.T) {
	h, err := libp2p.New(libp2p.ListenAddrStrings("/ip4/127.0.0.1/tcp/0"))
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	s, err := New(context.Background(), h, func(context.Context, peer.ID) error { return errors.New("peer unavailable") })
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	remote := peer.ID("unavailable-peer")
	message, err := s.Send(context.Background(), remote, "not delivered")
	if err == nil || message.Status != "failed" {
		t.Fatalf("failed dial state: %+v err=%v", message, err)
	}
	if got := s.History(remote); len(got) != 1 || got[0].Status != "failed" {
		t.Fatalf("failed message history: %+v", got)
	}
}

func TestCloseRejectsNewSends(t *testing.T) {
	h, err := libp2p.New(libp2p.ListenAddrStrings("/ip4/127.0.0.1/tcp/0"))
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	s, err := New(context.Background(), h, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Send(context.Background(), peer.ID("remote"), "hello"); !errors.Is(err, ErrClosed) {
		t.Fatalf("send after close: %v", err)
	}
}
