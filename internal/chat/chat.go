// Package chat implements bounded, authenticated one-to-one application messaging
// over an existing libp2p host.
package chat

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/libp2p/go-libp2p/core/host"
	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/libp2p/go-libp2p/core/protocol"
)

const (
	ProtocolID protocol.ID = "/pornaul/chat/1.0.0"
	Version                = "1.0.0"

	MaxPayloadBytes             = 4 << 10
	MaxFrameBytes               = 32 << 10
	MaxMessagesPerConversation  = 50
	MaxConversations            = 64
	MaxHistoryMessages          = 1024
	MaxHistoryBytes             = 2 << 20
	MaxConcurrentStreams        = 32
	MaxMessagesPerPeerPerMinute = 60
	MaxMessagesGlobalPerMinute  = 300
	MaxDedupEntries             = 2048
	DedupLifetime               = 30 * time.Minute
	streamTimeout               = 12 * time.Second
)

var (
	ErrClosed      = errors.New("chat service is closed")
	ErrInvalidPeer = errors.New("a remote Peer ID is required")
)

// Message is local process state. The authenticated peer ID is always obtained
// from the stream connection and is never accepted from the wire.
type Message struct {
	ID        string    `json:"id"`
	PeerID    string    `json:"peer_id"`
	Direction string    `json:"direction"`
	Payload   string    `json:"payload"`
	Timestamp time.Time `json:"timestamp"`
	Status    string    `json:"status"`
}

// Conversation contains metadata only; it never includes a message preview.
type Conversation struct {
	PeerID       string    `json:"peer_id"`
	MessageCount int       `json:"message_count"`
	Unread       int       `json:"unread"`
	LastActivity time.Time `json:"last_activity"`
}

// Event deliberately excludes message payloads so callers can refresh history
// without copying user content into generic logs or diagnostics.
type Event struct {
	PeerID    string    `json:"peer_id"`
	MessageID string    `json:"message_id"`
	Direction string    `json:"direction"`
	Status    string    `json:"status"`
	At        time.Time `json:"at"`
}

type wireMessage struct {
	Version   string    `json:"version"`
	ID        string    `json:"id"`
	Type      string    `json:"type"`
	Payload   string    `json:"payload,omitempty"`
	Timestamp time.Time `json:"timestamp,omitempty"`
	Accepted  bool      `json:"accepted,omitempty"`
	Code      string    `json:"code,omitempty"`
}

type storedMessage struct {
	value     Message
	createdAt time.Time
	bytes     int
}

type conversation struct {
	messages []storedMessage
	unread   int
	lastAt   time.Time
}

type dedupKey struct {
	peer peer.ID
	id   string
}
type dedupEntry struct {
	digest  [32]byte
	expires time.Time
	seen    time.Time
}

// Service owns protocol streams and bounded in-memory chat state for one Core.
type Service struct {
	host          host.Host
	ctx           context.Context
	cancel        context.CancelFunc
	connect       func(context.Context, peer.ID) error
	mu            sync.Mutex
	closed        bool
	workers       sync.WaitGroup
	sem           chan struct{}
	conversations map[peer.ID]*conversation
	dedup         map[dedupKey]dedupEntry
	rate          map[peer.ID][]time.Time
	rateSeen      map[peer.ID]time.Time
	globalRate    []time.Time
	messageCount  int
	historyBytes  int
	events        chan Event
}

func New(parent context.Context, h host.Host, connect func(context.Context, peer.ID) error) (*Service, error) {
	if parent == nil {
		return nil, errors.New("chat context is required")
	}
	if h == nil {
		return nil, errors.New("libp2p host is required")
	}
	ctx, cancel := context.WithCancel(parent)
	s := &Service{host: h, ctx: ctx, cancel: cancel, connect: connect, sem: make(chan struct{}, MaxConcurrentStreams), conversations: make(map[peer.ID]*conversation), dedup: make(map[dedupKey]dedupEntry), rate: make(map[peer.ID][]time.Time), rateSeen: make(map[peer.ID]time.Time), events: make(chan Event, 256)}
	h.SetStreamHandler(ProtocolID, s.handle)
	return s, nil
}

// Close prevents new work, cancels active sends, removes the stream handler,
// and waits for in-flight handlers and sends to finish.
func (s *Service) Close() error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	s.host.RemoveStreamHandler(ProtocolID)
	s.cancel()
	s.mu.Unlock()
	s.workers.Wait()
	return nil
}

func (s *Service) Events() <-chan Event { return s.events }

// Send records the attempt before dialing and returns Delivered only after the
// remote Chat Protocol stores the message and returns an application ACK.
func (s *Service) Send(ctx context.Context, id peer.ID, payload string) (Message, error) {
	if id == "" || id == s.host.ID() {
		return Message{}, ErrInvalidPeer
	}
	if err := ValidatePayload(payload); err != nil {
		return Message{}, err
	}
	if ctx == nil {
		return Message{}, errors.New("chat send context is required")
	}
	connectedness := s.host.Network().Connectedness(id)
	if noDial, _ := network.GetNoDial(ctx); noDial && connectedness != network.Connected && connectedness != network.Limited {
		return Message{}, errors.New("peer is not connected; the caller prohibited dialing")
	}
	if !s.begin() {
		return Message{}, ErrClosed
	}
	defer s.workers.Done()

	messageID, err := newMessageID()
	if err != nil {
		return Message{}, fmt.Errorf("create message ID: %w", err)
	}
	now := time.Now().UTC()
	message := Message{ID: messageID, PeerID: id.String(), Direction: "outgoing", Payload: payload, Timestamp: now, Status: "sending"}
	s.storeMessage(id, message, false)
	s.emit(Event{PeerID: id.String(), MessageID: messageID, Direction: "outgoing", Status: "sending", At: now})
	fail := func(err error) (Message, error) {
		message.Status = "failed"
		s.updateStatus(id, message.ID, "failed")
		s.emit(Event{PeerID: id.String(), MessageID: message.ID, Direction: "outgoing", Status: "failed", At: time.Now().UTC()})
		return message, err
	}
	if connectedness != network.Connected && connectedness != network.Limited {
		if noDial, _ := network.GetNoDial(ctx); noDial {
			return fail(errors.New("peer disconnected before the stream opened; the caller prohibited dialing"))
		}
		if s.connect == nil {
			return fail(errors.New("peer is not connected and no Core dialer is available"))
		}
		connectCtx, cancel := s.operationContext(ctx)
		err := s.connect(connectCtx, id)
		cancel()
		if err != nil {
			return fail(fmt.Errorf("connect to peer: %w", err))
		}
	}
	streamCtx, cancel := s.operationContext(ctx)
	defer cancel()
	stream, err := s.host.NewStream(network.WithAllowLimitedConn(streamCtx, "pornaul chat"), id, ProtocolID)
	if err != nil {
		return fail(fmt.Errorf("open chat stream: %w", err))
	}
	defer stream.Close()
	_ = stream.SetDeadline(time.Now().Add(streamTimeout))
	frame := wireMessage{Version: Version, ID: message.ID, Type: "message", Payload: payload, Timestamp: now}
	if err := writeFrame(stream, frame); err != nil {
		_ = stream.Reset()
		return fail(fmt.Errorf("write chat message: %w", err))
	}
	response, err := readFrame(stream)
	if err != nil {
		_ = stream.Reset()
		return fail(fmt.Errorf("read chat acknowledgement: %w", err))
	}
	if response.Version != Version || response.Type != "ack" || response.ID != message.ID {
		return fail(errors.New("invalid chat acknowledgement"))
	}
	if !response.Accepted {
		code := response.Code
		if code == "" {
			code = "rejected"
		}
		return fail(fmt.Errorf("remote Chat Protocol rejected the message: %s", code))
	}
	message.Status = "delivered"
	s.updateStatus(id, message.ID, "delivered")
	s.emit(Event{PeerID: id.String(), MessageID: message.ID, Direction: "outgoing", Status: "delivered", At: time.Now().UTC()})
	return message, nil
}

func (s *Service) handle(stream network.Stream) {
	if !s.begin() {
		_ = stream.Reset()
		return
	}
	defer s.workers.Done()
	select {
	case s.sem <- struct{}{}:
		defer func() { <-s.sem }()
	default:
		_ = stream.Reset()
		return
	}
	defer stream.Close()
	_ = stream.SetDeadline(time.Now().Add(streamTimeout))
	remote := stream.Conn().RemotePeer()
	if remote == "" || remote == s.host.ID() {
		_ = stream.Reset()
		return
	}
	request, err := readFrame(stream)
	if err != nil {
		_ = stream.Reset()
		return
	}
	if request.Type != "message" {
		_ = writeFrame(stream, wireMessage{Version: Version, ID: request.ID, Type: "ack", Code: "unknown_message_type"})
		return
	}
	if request.Version != Version {
		_ = writeFrame(stream, wireMessage{Version: Version, ID: request.ID, Type: "ack", Code: "version_mismatch"})
		return
	}
	if err := ValidateMessageID(request.ID); err != nil || ValidatePayload(request.Payload) != nil || request.Timestamp.IsZero() {
		_ = stream.Reset()
		return
	}
	accepted, code, duplicate := s.accept(remote, request)
	if err := writeFrame(stream, wireMessage{Version: Version, ID: request.ID, Type: "ack", Accepted: accepted, Code: code}); err != nil {
		_ = stream.Reset()
		return
	}
	if accepted && !duplicate {
		s.emit(Event{PeerID: remote.String(), MessageID: request.ID, Direction: "incoming", Status: "received", At: time.Now().UTC()})
	}
}

func (s *Service) accept(remote peer.ID, request wireMessage) (bool, string, bool) {
	now := time.Now().UTC()
	key := dedupKey{peer: remote, id: request.ID}
	digest := sha256.Sum256([]byte(request.Payload))
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return false, "service_closing", false
	}
	s.pruneDedupLocked(now)
	if old, ok := s.dedup[key]; ok {
		if old.digest != digest {
			return false, "message_id_conflict", false
		}
		old.seen = now
		s.dedup[key] = old
		return true, "", true
	}
	if !s.allowPeerLocked(remote, now) {
		return false, "rate_limited", false
	}
	if len(s.dedup) >= MaxDedupEntries {
		s.evictOldestDedupLocked()
	}
	s.dedup[key] = dedupEntry{digest: digest, expires: now.Add(DedupLifetime), seen: now}
	message := Message{ID: request.ID, PeerID: remote.String(), Direction: "incoming", Payload: request.Payload, Timestamp: now, Status: "received"}
	s.storeMessageLocked(remote, message, true, now)
	return true, "", false
}

func (s *Service) allowPeerLocked(id peer.ID, now time.Time) bool {
	cutoff := now.Add(-time.Minute)
	globalFirst := 0
	for globalFirst < len(s.globalRate) && !s.globalRate[globalFirst].After(cutoff) {
		globalFirst++
	}
	s.globalRate = append(s.globalRate[:0], s.globalRate[globalFirst:]...)
	if len(s.globalRate) >= MaxMessagesGlobalPerMinute {
		return false
	}
	entries := s.rate[id]
	first := 0
	for first < len(entries) && !entries[first].After(cutoff) {
		first++
	}
	entries = append(entries[:0], entries[first:]...)
	if len(entries) >= MaxMessagesPerPeerPerMinute {
		s.rate[id] = entries
		return false
	}
	entries = append(entries, now)
	s.rate[id], s.rateSeen[id] = entries, now
	s.globalRate = append(s.globalRate, now)
	if len(s.rate) > 256 {
		var oldest peer.ID
		var at time.Time
		for candidate, seen := range s.rateSeen {
			if oldest == "" || seen.Before(at) {
				oldest, at = candidate, seen
			}
		}
		delete(s.rate, oldest)
		delete(s.rateSeen, oldest)
	}
	return true
}

func (s *Service) Conversations() []Conversation {
	s.mu.Lock()
	defer s.mu.Unlock()
	items := make([]Conversation, 0, len(s.conversations))
	for id, value := range s.conversations {
		items = append(items, Conversation{PeerID: id.String(), MessageCount: len(value.messages), Unread: value.unread, LastActivity: value.lastAt})
	}
	slices.SortFunc(items, func(a, b Conversation) int { return b.LastActivity.Compare(a.LastActivity) })
	return items
}

func (s *Service) History(id peer.ID) []Message {
	s.mu.Lock()
	defer s.mu.Unlock()
	value := s.conversations[id]
	if value == nil {
		return nil
	}
	items := make([]Message, len(value.messages))
	for i, message := range value.messages {
		items[i] = message.value
	}
	return items
}

func (s *Service) MarkRead(id peer.ID) {
	s.mu.Lock()
	if value := s.conversations[id]; value != nil {
		value.unread = 0
	}
	s.mu.Unlock()
}

func (s *Service) storeMessage(id peer.ID, message Message, unread bool) {
	s.mu.Lock()
	s.storeMessageLocked(id, message, unread, time.Now().UTC())
	s.mu.Unlock()
}

func (s *Service) storeMessageLocked(id peer.ID, message Message, unread bool, now time.Time) {
	value := s.conversations[id]
	if value == nil {
		if len(s.conversations) >= MaxConversations {
			s.evictOldestConversationLocked()
		}
		value = &conversation{}
		s.conversations[id] = value
	}
	stored := storedMessage{value: message, createdAt: now, bytes: len(message.Payload)}
	value.messages = append(value.messages, stored)
	value.lastAt = now
	if unread {
		value.unread++
	}
	s.messageCount++
	s.historyBytes += stored.bytes
	for len(value.messages) > MaxMessagesPerConversation {
		s.removeMessageLocked(id, value, 0)
	}
	for s.messageCount > MaxHistoryMessages || s.historyBytes > MaxHistoryBytes {
		s.evictOldestMessageLocked()
	}
}

func (s *Service) updateStatus(id peer.ID, messageID, status string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	value := s.conversations[id]
	if value == nil {
		return
	}
	for i := range value.messages {
		if value.messages[i].value.ID == messageID {
			value.messages[i].value.Status = status
			return
		}
	}
}

func (s *Service) evictOldestConversationLocked() {
	var oldest peer.ID
	var at time.Time
	for id, value := range s.conversations {
		if oldest == "" || value.lastAt.Before(at) {
			oldest, at = id, value.lastAt
		}
	}
	if oldest != "" {
		value := s.conversations[oldest]
		for _, message := range value.messages {
			s.messageCount--
			s.historyBytes -= message.bytes
		}
		delete(s.conversations, oldest)
	}
}

func (s *Service) evictOldestMessageLocked() {
	var oldest peer.ID
	var at time.Time
	for id, value := range s.conversations {
		if len(value.messages) > 0 && (oldest == "" || value.messages[0].createdAt.Before(at)) {
			oldest, at = id, value.messages[0].createdAt
		}
	}
	if oldest != "" {
		s.removeMessageLocked(oldest, s.conversations[oldest], 0)
	}
}

func (s *Service) removeMessageLocked(id peer.ID, value *conversation, index int) {
	if value == nil || index < 0 || index >= len(value.messages) {
		return
	}
	message := value.messages[index]
	s.messageCount--
	s.historyBytes -= message.bytes
	value.messages = append(value.messages[:index], value.messages[index+1:]...)
	if value.unread > len(value.messages) {
		value.unread = len(value.messages)
	}
	if len(value.messages) == 0 {
		delete(s.conversations, id)
	}
}

func (s *Service) emit(event Event) {
	select {
	case s.events <- event:
	default:
	}
}

func (s *Service) begin() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return false
	}
	s.workers.Add(1)
	return true
}

func (s *Service) operationContext(parent context.Context) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithTimeout(parent, streamTimeout)
	stop := context.AfterFunc(s.ctx, cancel)
	return ctx, func() { stop(); cancel() }
}

func (s *Service) pruneDedupLocked(now time.Time) {
	for key, entry := range s.dedup {
		if !entry.expires.After(now) {
			delete(s.dedup, key)
		}
	}
}

func (s *Service) evictOldestDedupLocked() {
	var oldest dedupKey
	var at time.Time
	for key, entry := range s.dedup {
		if oldest.id == "" || entry.seen.Before(at) {
			oldest, at = key, entry.seen
		}
	}
	delete(s.dedup, oldest)
}

func ValidatePayload(payload string) error {
	if !utf8.ValidString(payload) {
		return errors.New("chat payload must be valid UTF-8")
	}
	if len(payload) == 0 {
		return errors.New("chat message must not be empty")
	}
	if len(payload) > MaxPayloadBytes {
		return fmt.Errorf("chat payload exceeds %d UTF-8 bytes", MaxPayloadBytes)
	}
	return nil
}

func ValidateMessageID(id string) error {
	decoded, err := hex.DecodeString(id)
	if err != nil || len(decoded) != 16 || strings.ToLower(id) != id {
		return errors.New("chat message ID must be 32 lowercase hexadecimal characters")
	}
	return nil
}

func newMessageID() (string, error) {
	var value [16]byte
	if _, err := rand.Read(value[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(value[:]), nil
}

func writeFrame(writer io.Writer, value wireMessage) error {
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}
	if len(data) == 0 || len(data) > MaxFrameBytes {
		return fmt.Errorf("chat frame exceeds %d bytes", MaxFrameBytes)
	}
	var header [4]byte
	binary.BigEndian.PutUint32(header[:], uint32(len(data)))
	if err := writeAll(writer, header[:]); err != nil {
		return err
	}
	return writeAll(writer, data)
}

func writeAll(writer io.Writer, data []byte) error {
	for len(data) > 0 {
		written, err := writer.Write(data)
		if err != nil {
			return err
		}
		if written <= 0 {
			return io.ErrShortWrite
		}
		data = data[written:]
	}
	return nil
}

func readFrame(reader io.Reader) (wireMessage, error) {
	var value wireMessage
	var header [4]byte
	if _, err := io.ReadFull(reader, header[:]); err != nil {
		return value, err
	}
	size := binary.BigEndian.Uint32(header[:])
	if size == 0 || size > MaxFrameBytes {
		return value, fmt.Errorf("invalid chat frame size %d", size)
	}
	data := make([]byte, int(size))
	if _, err := io.ReadFull(reader, data); err != nil {
		return value, err
	}
	if !utf8.Valid(data) {
		return value, errors.New("chat frame is not valid UTF-8")
	}
	decoder := json.NewDecoder(strings.NewReader(string(data)))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&value); err != nil {
		return value, fmt.Errorf("decode chat frame: %w", err)
	}
	if err := decoder.Decode(new(any)); !errors.Is(err, io.EOF) {
		return value, errors.New("chat frame has trailing JSON data")
	}
	return value, nil
}

// SanitizeDisplay makes terminal control characters visible without modifying
// the stored or transmitted message payload.
func SanitizeDisplay(value string) string {
	var result strings.Builder
	for _, r := range value {
		switch r {
		case '\n':
			result.WriteString("↵ ")
		case '\t':
			result.WriteString("    ")
		case '\r':
			result.WriteString("␍")
		default:
			if unicode.IsControl(r) {
				result.WriteRune('�')
			} else {
				result.WriteRune(r)
			}
		}
	}
	return result.String()
}
