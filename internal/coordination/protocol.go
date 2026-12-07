package coordination

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/libp2p/go-libp2p/core/crypto"
	"github.com/libp2p/go-libp2p/core/host"
	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/libp2p/go-libp2p/core/protocol"
	ma "github.com/multiformats/go-multiaddr"
)

const (
	ProtocolID          protocol.ID = "/pornaul/connection-coordination/1.0.0"
	MaxMessageSize                  = 16 * 1024
	maxSessions                     = 32
	maxRetainedSessions             = 128
	maxSessionsPerPeer              = 4
	maxCoordinators                 = 3
	maxCandidates                   = MaxCandidatesPerPeer
	maxRequestRate                  = 8
	maxRatePeers                    = 512
	sessionTTL                      = 20 * time.Second
	messageTimeout                  = 5 * time.Second
	dialTimeout                     = 8 * time.Second
	coordinationWindow              = 1200 * time.Millisecond
	terminalRetention               = 5 * time.Minute
)

var ErrNoCoordinator = errors.New("no connected peer supports connection coordination")

type SessionState string

const (
	StatePending           SessionState = "pending"
	StateCandidateExchange SessionState = "candidate exchange"
	StateAwaitingReadiness SessionState = "awaiting readiness"
	StateScheduled         SessionState = "scheduled"
	StateConnecting        SessionState = "connecting"
	StateConnected         SessionState = "connected"
	StateFailed            SessionState = "failed"
	StateCancelled         SessionState = "cancelled"
	StateExpired           SessionState = "expired"
)

type Session struct {
	ID             string       `json:"id"`
	Peer           string       `json:"peer"`
	Coordinator    string       `json:"coordinator,omitempty"`
	State          SessionState `json:"state"`
	CandidateCount int          `json:"candidate_count"`
	Transport      string       `json:"transport,omitempty"`
	StartedAt      time.Time    `json:"started_at"`
	UpdatedAt      time.Time    `json:"updated_at"`
	ExpiresAt      time.Time    `json:"expires_at"`
	LastError      string       `json:"last_error,omitempty"`
	Attempted      int          `json:"attempted"`
	Succeeded      int          `json:"succeeded"`
}

type Event struct {
	Kind    string
	Session Session
	Err     error
}

type Stats struct {
	RejectedRequests uint64               `json:"rejected_requests"`
	FailedSessions   uint64               `json:"failed_sessions"`
	LastRejected     string               `json:"last_rejected,omitempty"`
	LastRejectedAt   time.Time            `json:"last_rejected_at,omitempty"`
	Candidates       CandidateDiagnostics `json:"candidates"`
}

type DialFunc func(context.Context, peer.ID, []Candidate) error
type CandidateFunc func(context.Context, peer.ID) []Candidate

type signedOffer struct {
	SessionID  string      `json:"session_id"`
	PeerID     string      `json:"peer_id"`
	TargetID   string      `json:"target_id"`
	Nonce      string      `json:"nonce"`
	TTLMillis  uint32      `json:"ttl_ms"`
	Candidates []Candidate `json:"candidates"`
	PublicKey  []byte      `json:"public_key"`
	Signature  []byte      `json:"signature"`
}

type wireMessage struct {
	Type        string       `json:"type"`
	SessionID   string       `json:"session_id,omitempty"`
	TargetID    string       `json:"target_id,omitempty"`
	Requester   string       `json:"requester,omitempty"`
	Reason      string       `json:"reason,omitempty"`
	DelayMS     uint32       `json:"delay_ms,omitempty"`
	Offer       *signedOffer `json:"offer,omitempty"`
	TargetOffer *signedOffer `json:"target_offer,omitempty"`
}

type rateWindow struct {
	start time.Time
	count int
}
type sessionEntry struct {
	view      Session
	pair      string
	requester peer.ID
	target    peer.ID
	ctx       context.Context
	cancel    context.CancelFunc
}

// Service coordinates a direct connection over authenticated libp2p streams.
// The intermediary only forwards signed endpoint offers and relative schedules.
type Service struct {
	host             host.Host
	key              crypto.PrivKey
	manager          *CandidateManager
	policy           CandidatePolicy
	dial             DialFunc
	localCandidates  CandidateFunc
	ctx              context.Context
	cancel           context.CancelFunc
	mu               sync.Mutex
	sessions         map[string]sessionEntry
	pairs            map[string]string
	rates            map[peer.ID]rateWindow
	events           chan Event
	wg               sync.WaitGroup
	closed           bool
	rejectedRequests uint64
	failedSessions   uint64
	lastRejected     string
	lastRejectedAt   time.Time
}

func NewService(parent context.Context, h host.Host, key crypto.PrivKey, manager *CandidateManager, allowLocal bool, candidates CandidateFunc, dial DialFunc) (*Service, error) {
	return NewServiceWithPolicy(parent, h, key, manager, localCandidatePolicy(allowLocal), candidates, dial)
}

func NewServiceWithPolicy(parent context.Context, h host.Host, key crypto.PrivKey, manager *CandidateManager, policy CandidatePolicy, candidates CandidateFunc, dial DialFunc) (*Service, error) {
	if h == nil || key == nil || manager == nil || candidates == nil || dial == nil {
		return nil, errors.New("coordination service dependencies are required")
	}
	if id, err := peer.IDFromPrivateKey(key); err != nil || id != h.ID() {
		return nil, errors.New("coordination key does not match host identity")
	}
	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel := context.WithCancel(parent)
	s := &Service{host: h, key: key, manager: manager, policy: policy, localCandidates: candidates, dial: dial, ctx: ctx, cancel: cancel, sessions: make(map[string]sessionEntry), pairs: make(map[string]string), rates: make(map[peer.ID]rateWindow), events: make(chan Event, 64)}
	h.SetStreamHandler(ProtocolID, s.handleStream)
	s.wg.Add(1)
	go s.sweep()
	return s, nil
}

func (s *Service) Events() <-chan Event { return s.events }

func (s *Service) Stats() Stats {
	s.mu.Lock()
	stats := Stats{RejectedRequests: s.rejectedRequests, FailedSessions: s.failedSessions, LastRejected: s.lastRejected, LastRejectedAt: s.lastRejectedAt}
	s.mu.Unlock()
	if s.manager != nil {
		stats.Candidates = s.manager.Diagnostics(s.host.ID())
	}
	return stats
}

func (s *Service) Snapshot() []Session {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pruneLocked(time.Now())
	result := make([]Session, 0, len(s.sessions))
	for _, e := range s.sessions {
		result = append(result, e.view)
	}
	slices.SortFunc(result, func(a, b Session) int { return a.StartedAt.Compare(b.StartedAt) })
	return result
}

func (s *Service) Coordinate(ctx context.Context, target peer.ID, coordinators []peer.ID) (Session, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	callCtx, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(s.ctx, cancel)
	defer func() { stop(); cancel() }()
	ctx = callCtx
	if err := ctx.Err(); err != nil {
		return Session{}, s.rejectRequest(target, err)
	}
	if target == "" || target == s.host.ID() {
		return Session{}, s.rejectRequest(target, errors.New("cannot coordinate a connection to this node"))
	}
	if s.host.Network().Connectedness(target) == network.Connected {
		return Session{}, s.rejectRequest(target, errors.New("peer is already directly or relayed connected"))
	}
	if len(coordinators) > maxCoordinators {
		coordinators = coordinators[:maxCoordinators]
	}
	var lastErr error
	var last Session
	for _, coordinator := range coordinators {
		if coordinator == target || coordinator == s.host.ID() || !isConnected(s.host.Network().Connectedness(coordinator)) {
			continue
		}
		if s.ctx.Err() != nil {
			lastErr = s.ctx.Err()
			break
		}
		sessionID, err := newSessionID()
		if err != nil {
			lastErr = err
			break
		}
		local, err := s.makeOffer(ctx, sessionID, target)
		if err != nil {
			return Session{}, s.rejectRequest(target, err)
		}
		now := time.Now()
		view := Session{ID: sessionID, Peer: target.String(), State: StatePending, CandidateCount: len(local.Candidates), StartedAt: now, UpdatedAt: now, ExpiresAt: now.Add(sessionTTL)}
		if err := s.insert(view, target, ctx); err != nil {
			return Session{}, s.rejectRequest(target, err)
		}
		s.emit("coordination-started", sessionID, nil)
		activeEntry, _ := s.lookup(sessionID)
		attemptCtx := activeEntry.ctx
		if attemptCtx == nil {
			attemptCtx = ctx
		}
		view.Coordinator = coordinator.String()
		view.State = StateCandidateExchange
		s.update(view)
		request := wireMessage{Type: "coordinate", SessionID: sessionID, TargetID: target.String(), Offer: &local}
		response, rpcErr := s.rpc(attemptCtx, coordinator, request)
		if rpcErr != nil {
			lastErr = rpcErr
			state := StateFailed
			if attemptCtx.Err() != nil {
				state = StateCancelled
			}
			s.finish(sessionID, state, rpcErr)
			last = s.get(sessionID)
			if state == StateCancelled {
				break
			}
			continue
		}
		if response.Type != "schedule-caller" || response.TargetOffer == nil {
			lastErr = errors.New(nonempty(response.Reason, "coordinator returned an invalid schedule"))
			s.finish(sessionID, StateFailed, lastErr)
			last = s.get(sessionID)
			continue
		}
		if err := s.verifyOffer(*response.TargetOffer, target, s.host.ID(), sessionID); err != nil {
			lastErr = err
			s.finish(sessionID, StateFailed, err)
			last = s.get(sessionID)
			continue
		}
		if err := s.manager.ReplaceWithPolicy(target, response.TargetOffer.Candidates, time.Now(), s.policy); err != nil {
			lastErr = err
			s.finish(sessionID, StateFailed, err)
			last = s.get(sessionID)
			continue
		}
		view.Coordinator = coordinator.String()
		view.State = StateScheduled
		view.CandidateCount = len(local.Candidates) + len(response.TargetOffer.Candidates)
		view.Transport = "quic-v1"
		view.UpdatedAt = time.Now()
		s.update(view)
		delay := boundedDelay(response.DelayMS)
		if err := waitContext(attemptCtx, delay); err != nil {
			lastErr = err
			s.cancelRemote(coordinator, sessionID)
			s.finish(sessionID, StateCancelled, err)
			last = s.get(sessionID)
			break
		}
		view.State = StateConnecting
		view.Attempted++
		view.UpdatedAt = time.Now()
		s.update(view)
		dialCtx, cancel := context.WithTimeout(attemptCtx, dialTimeout)
		err = s.dial(dialCtx, target, response.TargetOffer.Candidates)
		cancel()
		if err == nil {
			view.State = StateConnected
			view.Succeeded++
			view.LastError = ""
			view.UpdatedAt = time.Now()
			s.update(view)
			s.sendResult(coordinator, sessionID, "connected", "")
			s.emit("coordination-connected", sessionID, nil)
			activeEntry.cancel()
			return view, nil
		}
		lastErr = err
		if ctx.Err() != nil || attemptCtx.Err() != nil {
			s.cancelRemote(coordinator, sessionID)
			cancelErr := attemptCtx.Err()
			if cancelErr == nil {
				cancelErr = ctx.Err()
			}
			s.finish(sessionID, StateCancelled, cancelErr)
			last = s.get(sessionID)
			break
		}
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			s.cancelRemote(coordinator, sessionID)
		}
		s.finish(sessionID, StateFailed, err)
		s.sendResult(coordinator, sessionID, "failed", err.Error())
		last = s.get(sessionID)
	}
	if lastErr == nil {
		lastErr = ErrNoCoordinator
	}
	if last.ID == "" {
		lastErr = s.rejectRequest(target, lastErr)
	}
	if last.ID != "" && !terminal(last.State) {
		s.finish(last.ID, StateFailed, lastErr)
		last = s.get(last.ID)
	}
	return last, lastErr
}

func (s *Service) rejectRequest(target peer.ID, err error) error {
	if err == nil {
		return nil
	}
	now := time.Now()
	s.mu.Lock()
	s.rejectedRequests++
	s.lastRejected = err.Error()
	s.lastRejectedAt = now
	s.mu.Unlock()
	peerText := target.String()
	if target == "" {
		peerText = ""
	}
	view := Session{Peer: peerText, State: StateFailed, LastError: err.Error(), StartedAt: now, UpdatedAt: now}
	select {
	case s.events <- Event{Kind: "coordination-rejected", Session: view, Err: err}:
	default:
	}
	return err
}

func (s *Service) recordRejected(peerID peer.ID, err error) {
	if err == nil {
		return
	}
	now := time.Now()
	s.mu.Lock()
	s.rejectedRequests++
	s.lastRejected = err.Error()
	s.lastRejectedAt = now
	s.mu.Unlock()
	view := Session{Peer: peerID.String(), State: StateFailed, LastError: err.Error(), StartedAt: now, UpdatedAt: now}
	select {
	case s.events <- Event{Kind: "coordination-rejected", Session: view, Err: err}:
	default:
	}
}

func (s *Service) Cancel(id string) bool {
	s.mu.Lock()
	entry, ok := s.sessions[id]
	if !ok || terminal(entry.view.State) {
		s.mu.Unlock()
		return false
	}
	entry.view.State = StateCancelled
	entry.view.UpdatedAt = time.Now()
	if entry.cancel != nil {
		entry.cancel()
	}
	s.sessions[id] = entry
	s.mu.Unlock()
	s.emit("coordination-cancelled", id, nil)
	if entry.view.Coordinator == s.host.ID().String() {
		for _, endpoint := range []peer.ID{entry.requester, entry.target} {
			if endpoint != "" && endpoint != s.host.ID() {
				s.cancelRemote(endpoint, id)
			}
		}
	} else if coordinator, err := peer.Decode(entry.view.Coordinator); err == nil {
		s.cancelRemote(coordinator, id)
	}
	return true
}

func (s *Service) Close() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	s.mu.Unlock()
	s.cancel()
	s.host.RemoveStreamHandler(ProtocolID)
	s.wg.Wait()
	return nil
}

func (s *Service) startTask() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return false
	}
	s.wg.Add(1)
	return true
}

func (s *Service) handleStream(stream network.Stream) {
	defer stream.Close()
	_ = stream.SetDeadline(time.Now().Add(messageTimeout))
	message, err := readMessage(stream)
	if err != nil {
		_ = stream.Reset()
		return
	}
	remote := stream.Conn().RemotePeer()
	if err := s.allowRequest(remote, message); err != nil {
		s.recordRejected(remote, err)
		_ = writeMessage(stream, wireMessage{Type: "error", SessionID: message.SessionID, Reason: err.Error()})
		return
	}
	var response wireMessage
	switch message.Type {
	case "coordinate":
		response = s.handleCoordinate(remote, message)
	case "offer-request":
		response = s.handleOfferRequest(remote, message)
	case "schedule-target":
		response = s.handleSchedule(remote, message)
	case "result":
		s.handleResult(remote, message)
		response = wireMessage{Type: "ack", SessionID: message.SessionID}
	case "cancel":
		s.handleCancel(remote, message)
		response = wireMessage{Type: "ack", SessionID: message.SessionID}
	default:
		response = wireMessage{Type: "error", SessionID: message.SessionID, Reason: "unknown coordination message type"}
	}
	if response.Type == "error" {
		s.recordRejected(remote, errors.New(nonempty(response.Reason, "coordination request rejected")))
	}
	if err := writeMessage(stream, response); err != nil {
		_ = stream.Reset()
		return
	}
	_ = stream.CloseWrite()
}

func (s *Service) handleCoordinate(remote peer.ID, m wireMessage) wireMessage {
	target, err := peer.Decode(m.TargetID)
	if err != nil || target == remote || target == s.host.ID() {
		return wireMessage{Type: "error", SessionID: m.SessionID, Reason: "invalid target peer"}
	}
	if !isConnected(s.host.Network().Connectedness(target)) {
		return wireMessage{Type: "error", SessionID: m.SessionID, Reason: "coordinator is not connected to target"}
	}
	if m.Offer == nil {
		return wireMessage{Type: "error", SessionID: m.SessionID, Reason: "requester candidate offer is missing"}
	}
	if err = s.verifyOffer(*m.Offer, remote, target, m.SessionID); err != nil {
		return wireMessage{Type: "error", SessionID: m.SessionID, Reason: err.Error()}
	}
	if err = s.manager.ReplaceWithPolicy(remote, m.Offer.Candidates, time.Now(), s.policy); err != nil {
		return wireMessage{Type: "error", SessionID: m.SessionID, Reason: err.Error()}
	}
	if err = s.beginCoordinatorSession(m.SessionID, remote, target); err != nil {
		return wireMessage{Type: "error", SessionID: m.SessionID, Reason: err.Error()}
	}
	active, _ := s.lookup(m.SessionID)
	coordinatorCtx := active.ctx
	if coordinatorCtx == nil {
		coordinatorCtx = s.ctx
	}
	response, err := s.rpc(coordinatorCtx, target, wireMessage{Type: "offer-request", SessionID: m.SessionID, Requester: remote.String(), Offer: m.Offer})
	if err != nil {
		s.finish(m.SessionID, StateFailed, err)
		return wireMessage{Type: "error", SessionID: m.SessionID, Reason: err.Error()}
	}
	if response.Type != "offer" || response.Offer == nil {
		reason := nonempty(response.Reason, "target did not provide candidates")
		s.finish(m.SessionID, StateFailed, errors.New(reason))
		return wireMessage{Type: "error", SessionID: m.SessionID, Reason: reason}
	}
	if err = s.verifyOffer(*response.Offer, target, remote, m.SessionID); err != nil {
		s.finish(m.SessionID, StateFailed, err)
		return wireMessage{Type: "error", SessionID: m.SessionID, Reason: err.Error()}
	}
	if err = s.manager.ReplaceWithPolicy(target, response.Offer.Candidates, time.Now(), s.policy); err != nil {
		s.finish(m.SessionID, StateFailed, err)
		return wireMessage{Type: "error", SessionID: m.SessionID, Reason: err.Error()}
	}
	view := s.get(m.SessionID)
	view.State = StateAwaitingReadiness
	view.CandidateCount = len(m.Offer.Candidates) + len(response.Offer.Candidates)
	s.update(view)
	scheduleStarted := time.Now()
	_, err = s.rpc(coordinatorCtx, target, wireMessage{Type: "schedule-target", SessionID: m.SessionID, Requester: remote.String(), Offer: m.Offer, TargetOffer: response.Offer, DelayMS: uint32(coordinationWindow / time.Millisecond)})
	if err != nil {
		s.finish(m.SessionID, StateFailed, err)
		return wireMessage{Type: "error", SessionID: m.SessionID, Reason: err.Error()}
	}
	elapsed := time.Since(scheduleStarted)
	remaining := coordinationWindow - elapsed
	if remaining < 0 {
		remaining = 0
	}
	view = s.get(m.SessionID)
	view.State = StateScheduled
	view.UpdatedAt = time.Now()
	s.update(view)
	return wireMessage{Type: "schedule-caller", SessionID: m.SessionID, TargetOffer: response.Offer, DelayMS: uint32(remaining / time.Millisecond)}
}

func (s *Service) handleOfferRequest(remote peer.ID, m wireMessage) wireMessage {
	requester, err := peer.Decode(m.Requester)
	if err != nil || requester == remote || m.Offer == nil {
		return wireMessage{Type: "error", SessionID: m.SessionID, Reason: "invalid endpoint offer request"}
	}
	if err = s.verifyOffer(*m.Offer, requester, s.host.ID(), m.SessionID); err != nil {
		return wireMessage{Type: "error", SessionID: m.SessionID, Reason: err.Error()}
	}
	if err = s.manager.ReplaceWithPolicy(requester, m.Offer.Candidates, time.Now(), s.policy); err != nil {
		return wireMessage{Type: "error", SessionID: m.SessionID, Reason: err.Error()}
	}
	if err = s.beginRemoteSession(m.SessionID, requester, remote); err != nil {
		return wireMessage{Type: "error", SessionID: m.SessionID, Reason: err.Error()}
	}
	active, _ := s.lookup(m.SessionID)
	offer, err := s.makeOffer(active.ctx, m.SessionID, requester)
	if err != nil {
		s.finish(m.SessionID, StateFailed, err)
		return wireMessage{Type: "error", SessionID: m.SessionID, Reason: err.Error()}
	}
	view := s.get(m.SessionID)
	view.State = StateAwaitingReadiness
	view.CandidateCount = len(offer.Candidates) + len(m.Offer.Candidates)
	s.update(view)
	return wireMessage{Type: "offer", SessionID: m.SessionID, Offer: &offer}
}

func (s *Service) handleSchedule(remote peer.ID, m wireMessage) wireMessage {
	requester, err := peer.Decode(m.Requester)
	if err != nil || m.Offer == nil || m.TargetOffer == nil || remote == requester {
		return wireMessage{Type: "error", SessionID: m.SessionID, Reason: "invalid scheduled connection plan"}
	}
	if err = s.verifyOffer(*m.Offer, requester, s.host.ID(), m.SessionID); err != nil {
		return wireMessage{Type: "error", SessionID: m.SessionID, Reason: err.Error()}
	}
	if err = s.verifyOffer(*m.TargetOffer, s.host.ID(), requester, m.SessionID); err != nil {
		return wireMessage{Type: "error", SessionID: m.SessionID, Reason: err.Error()}
	}
	if err = s.manager.ReplaceWithPolicy(requester, m.Offer.Candidates, time.Now(), s.policy); err != nil {
		return wireMessage{Type: "error", SessionID: m.SessionID, Reason: err.Error()}
	}
	entry, exists := s.lookup(m.SessionID)
	if !exists || entry.requester != requester || entry.target != remote || entry.view.State != StateAwaitingReadiness || !entry.view.ExpiresAt.After(time.Now()) {
		if exists && !entry.view.ExpiresAt.After(time.Now()) {
			s.finish(m.SessionID, StateExpired, context.DeadlineExceeded)
		}
		return wireMessage{Type: "error", SessionID: m.SessionID, Reason: "coordination session is not awaiting this schedule"}
	}
	view := s.get(m.SessionID)
	view.State = StateScheduled
	view.CandidateCount = len(m.Offer.Candidates) + len(m.TargetOffer.Candidates)
	view.Transport = "quic-v1"
	s.update(view)
	delay := boundedDelay(m.DelayMS)
	sessionCtx := entry.ctx
	if sessionCtx == nil {
		sessionCtx = s.ctx
	}
	if !s.startTask() {
		return wireMessage{Type: "error", SessionID: m.SessionID, Reason: "coordination service is stopping"}
	}
	go func() {
		defer s.wg.Done()
		if err := waitContext(sessionCtx, delay); err != nil {
			s.finish(m.SessionID, StateCancelled, err)
			return
		}
		view := s.get(m.SessionID)
		view.State = StateConnecting
		view.Attempted++
		view.UpdatedAt = time.Now()
		s.update(view)
		ctx, cancel := context.WithTimeout(sessionCtx, dialTimeout)
		err := s.dial(ctx, requester, m.Offer.Candidates)
		cancel()
		if err != nil {
			s.finish(m.SessionID, StateFailed, err)
			s.sendResult(remote, m.SessionID, "failed", err.Error())
			return
		}
		s.finish(m.SessionID, StateConnected, nil)
		s.sendResult(remote, m.SessionID, "connected", "")
	}()
	return wireMessage{Type: "ack", SessionID: m.SessionID}
}

func (s *Service) handleResult(remote peer.ID, m wireMessage) {
	entry, ok := s.lookup(m.SessionID)
	if !ok || entry.view.Coordinator != s.host.ID().String() || entry.view.State == StateConnected || entry.view.State == StateCancelled || entry.view.State == StateExpired {
		return
	}
	if entry.requester != remote && entry.target != remote {
		return
	}
	state := StateFailed
	var err error
	if m.TargetID == "connected" {
		state = StateConnected
	} else {
		err = errors.New(nonempty(m.Reason, "remote dial failed"))
	}
	s.finish(m.SessionID, state, err)
}

func (s *Service) handleCancel(remote peer.ID, m wireMessage) {
	entry, ok := s.lookup(m.SessionID)
	if !ok {
		return
	}
	if entry.view.Coordinator == remote.String() {
		s.finish(m.SessionID, StateCancelled, context.Canceled)
		return
	}
	if entry.view.Coordinator != s.host.ID().String() || (remote != entry.requester && remote != entry.target) {
		return
	}
	other := entry.requester
	if remote == entry.requester {
		other = entry.target
	}
	if other != "" && other != remote {
		ctx, cancel := context.WithTimeout(s.ctx, messageTimeout)
		_, _ = s.rpc(ctx, other, wireMessage{Type: "cancel", SessionID: m.SessionID})
		cancel()
	}
	s.finish(m.SessionID, StateCancelled, context.Canceled)
}

func (s *Service) cancelRemote(coordinator peer.ID, session string) {
	if coordinator == "" {
		return
	}
	ctx, cancel := context.WithTimeout(s.ctx, messageTimeout)
	defer cancel()
	_, _ = s.rpc(ctx, coordinator, wireMessage{Type: "cancel", SessionID: session})
}

func (s *Service) makeOffer(ctx context.Context, session string, target peer.ID) (signedOffer, error) {
	if err := ctx.Err(); err != nil {
		return signedOffer{}, err
	}
	candidates := s.localCandidates(ctx, target)
	if err := ctx.Err(); err != nil {
		return signedOffer{}, err
	}
	if len(candidates) > maxCandidates {
		candidates = candidates[:maxCandidates]
	}
	for i := range candidates {
		candidates[i].PeerID = s.host.ID().String()
		if candidates[i].TTLMillis > uint32(sessionTTL/time.Millisecond) {
			candidates[i].TTLMillis = uint32(sessionTTL / time.Millisecond)
		}
	}
	if len(candidates) == 0 {
		diagnostics := s.manager.Diagnostics(s.host.ID())
		if len(diagnostics.Reasons) > 0 {
			return signedOffer{}, fmt.Errorf("no eligible direct QUIC candidates are available: %s", strings.Join(diagnostics.Reasons, "; "))
		}
		return signedOffer{}, errors.New("no eligible direct QUIC candidates are available: no active UDP/QUIC listener or fresh candidate was found")
	}
	pub, err := crypto.MarshalPublicKey(s.key.GetPublic())
	if err != nil {
		return signedOffer{}, err
	}
	o := signedOffer{SessionID: session, PeerID: s.host.ID().String(), TargetID: target.String(), Nonce: randomToken(), TTLMillis: uint32(sessionTTL / time.Millisecond), Candidates: candidates, PublicKey: pub}
	body, err := offerBytes(o)
	if err != nil {
		return signedOffer{}, err
	}
	o.Signature, err = s.key.Sign(append([]byte("PRNL-CONNECTION-COORDINATION-v1\x00"), body...))
	return o, err
}

func (s *Service) verifyOffer(o signedOffer, owner, target peer.ID, session string) error {
	if o.SessionID != session || o.PeerID != owner.String() || o.TargetID != target.String() || len(o.Candidates) == 0 || len(o.Candidates) > maxCandidates || len(o.Nonce) < 16 || len(o.Nonce) > 128 || o.TTLMillis < uint32(time.Second/time.Millisecond) || o.TTLMillis > uint32(sessionTTL/time.Millisecond) {
		return errors.New("candidate offer metadata is invalid")
	}
	key, err := crypto.UnmarshalPublicKey(o.PublicKey)
	if err != nil {
		return errors.New("candidate offer public key is invalid")
	}
	id, err := peer.IDFromPublicKey(key)
	if err != nil || id != owner {
		return errors.New("candidate offer key does not match authenticated endpoint")
	}
	body, err := offerBytes(o)
	if err != nil {
		return err
	}
	valid, err := key.Verify(append([]byte("PRNL-CONNECTION-COORDINATION-v1\x00"), body...), o.Signature)
	if err != nil || !valid {
		return errors.New("candidate offer signature is invalid")
	}
	for _, candidate := range o.Candidates {
		if candidate.TTLMillis > o.TTLMillis {
			return errors.New("candidate lifetime exceeds signed offer lifetime")
		}
		if err := ValidateCandidateWithPolicy(candidate, owner, s.policy); err != nil {
			return err
		}
		if candidate.Transport != "quic-v1" {
			return errors.New("coordination plan supports direct QUIC candidates only")
		}
	}
	return nil
}

func offerBytes(o signedOffer) ([]byte, error) {
	return json.Marshal(struct {
		SessionID  string      `json:"session_id"`
		PeerID     string      `json:"peer_id"`
		TargetID   string      `json:"target_id"`
		Nonce      string      `json:"nonce"`
		TTLMillis  uint32      `json:"ttl_ms"`
		Candidates []Candidate `json:"candidates"`
		PublicKey  []byte      `json:"public_key"`
	}{o.SessionID, o.PeerID, o.TargetID, o.Nonce, o.TTLMillis, o.Candidates, o.PublicKey})
}

func (s *Service) rpc(ctx context.Context, id peer.ID, m wireMessage) (wireMessage, error) {
	if ctx == nil {
		ctx = s.ctx
	}
	callCtx, cancel := context.WithTimeout(ctx, messageTimeout)
	defer cancel()
	stream, err := s.host.NewStream(callCtx, id, ProtocolID)
	if err != nil {
		return wireMessage{}, fmt.Errorf("open coordination stream to %s: %w", id, err)
	}
	defer stream.Close()
	_ = stream.SetDeadline(time.Now().Add(messageTimeout))
	if err = writeMessage(stream, m); err != nil {
		return wireMessage{}, fmt.Errorf("write coordination request: %w", err)
	}
	if err = stream.CloseWrite(); err != nil {
		return wireMessage{}, fmt.Errorf("finish coordination request: %w", err)
	}
	response, err := readMessage(stream)
	if err != nil {
		return wireMessage{}, fmt.Errorf("read coordination response: %w", err)
	}
	if response.SessionID != "" && m.SessionID != "" && response.SessionID != m.SessionID {
		return wireMessage{}, errors.New("coordination response session ID mismatch")
	}
	if response.Type == "error" {
		return response, errors.New(nonempty(response.Reason, "coordination request rejected"))
	}
	return response, nil
}

func (s *Service) allowRequest(id peer.ID, m wireMessage) error {
	if id == "" || len(m.SessionID) < 32 || len(m.SessionID) > 64 {
		return errors.New("invalid coordination request identity")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	s.pruneLocked(now)
	if m.Type == "coordinate" || m.Type == "offer-request" {
		if _, exists := s.rates[id]; !exists && len(s.rates) >= maxRatePeers {
			var oldest peer.ID
			var started time.Time
			for candidate, window := range s.rates {
				if oldest == "" || window.start.Before(started) {
					oldest, started = candidate, window.start
				}
			}
			delete(s.rates, oldest)
		}
		window := s.rates[id]
		if now.Sub(window.start) >= time.Minute || window.start.IsZero() {
			window = rateWindow{start: now}
		}
		window.count++
		s.rates[id] = window
		if window.count > maxRequestRate {
			return errors.New("coordination request rate limit exceeded")
		}
	}
	if m.Type == "coordinate" {
		if _, exists := s.sessions[m.SessionID]; exists {
			return errors.New("replayed coordination session ID")
		}
		if len(s.sessions) >= maxRetainedSessions || s.activeSessionsLocked() >= maxSessions {
			return errors.New("coordination session capacity reached")
		}
	}
	return nil
}

func (s *Service) beginRemoteSession(id string, peerID, coordinator peer.ID) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pruneLocked(time.Now())
	if _, ok := s.sessions[id]; ok {
		return errors.New("replayed coordination session ID")
	}
	count := 0
	for _, e := range s.sessions {
		if e.view.Peer == peerID.String() && !terminal(e.view.State) {
			count++
		}
	}
	if count > 0 {
		return errors.New("coordination already active for this peer")
	}
	if count >= maxSessionsPerPeer || len(s.sessions) >= maxRetainedSessions || s.activeSessionsLocked() >= maxSessions {
		return errors.New("coordination session capacity reached")
	}
	now := time.Now()
	sessionCtx, sessionCancel := context.WithCancel(s.ctx)
	s.sessions[id] = sessionEntry{view: Session{ID: id, Peer: peerID.String(), Coordinator: coordinator.String(), State: StateCandidateExchange, StartedAt: now, UpdatedAt: now, ExpiresAt: now.Add(sessionTTL)}, requester: peerID, target: coordinator, ctx: sessionCtx, cancel: sessionCancel}
	return nil
}

func (s *Service) beginCoordinatorSession(id string, requester, target peer.ID) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pruneLocked(time.Now())
	if _, ok := s.sessions[id]; ok {
		return errors.New("replayed coordination session ID")
	}
	count := 0
	for _, entry := range s.sessions {
		if entry.requester == requester && !terminal(entry.view.State) {
			count++
		}
	}
	if count > 0 {
		return errors.New("coordination already active for this peer")
	}
	if count >= maxSessionsPerPeer {
		return errors.New("coordination session limit for peer reached")
	}
	if len(s.sessions) >= maxRetainedSessions || s.activeSessionsLocked() >= maxSessions {
		return errors.New("coordination session capacity reached")
	}
	now := time.Now()
	sessionCtx, sessionCancel := context.WithCancel(s.ctx)
	s.sessions[id] = sessionEntry{view: Session{ID: id, Peer: target.String(), Coordinator: s.host.ID().String(), State: StateCandidateExchange, StartedAt: now, UpdatedAt: now, ExpiresAt: now.Add(sessionTTL), Attempted: 1}, requester: requester, target: target, ctx: sessionCtx, cancel: sessionCancel}
	return nil
}

func (s *Service) activeSessionsLocked() int {
	count := 0
	for _, entry := range s.sessions {
		if !terminal(entry.view.State) {
			count++
		}
	}
	return count
}

func (s *Service) insert(view Session, target peer.ID, parents ...context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pruneLocked(time.Now())
	pair := target.String()
	if id, ok := s.pairs[pair]; ok {
		if old, exists := s.sessions[id]; exists && !terminal(old.view.State) {
			return errors.New("coordination is already active for this peer")
		}
		delete(s.pairs, pair)
	}
	if len(s.sessions) >= maxRetainedSessions || s.activeSessionsLocked() >= maxSessions {
		return errors.New("coordination session capacity reached")
	}
	parent := s.ctx
	if len(parents) > 0 && parents[0] != nil {
		parent = parents[0]
	}
	sessionCtx, sessionCancel := context.WithCancel(parent)
	s.sessions[view.ID] = sessionEntry{view: view, pair: pair, requester: s.host.ID(), target: target, ctx: sessionCtx, cancel: sessionCancel}
	s.pairs[pair] = view.ID
	return nil
}
func (s *Service) update(view Session) {
	s.mu.Lock()
	if entry, ok := s.sessions[view.ID]; ok {
		if (entry.view.State != StateCancelled && entry.view.State != StateExpired) || terminal(view.State) {
			entry.view = view
			s.sessions[view.ID] = entry
		}
	}
	s.mu.Unlock()
	s.emit("coordination-state", view.ID, nil)
}
func (s *Service) finish(id string, state SessionState, err error) {
	s.mu.Lock()
	entry, ok := s.sessions[id]
	if ok {
		if terminal(entry.view.State) {
			s.mu.Unlock()
			return
		}
		if state == StateFailed {
			s.failedSessions++
		}
		if state == StateConnected && entry.view.State != StateConnected {
			entry.view.Succeeded++
		}
		if entry.cancel != nil {
			entry.cancel()
		}
		entry.view.State = state
		entry.view.UpdatedAt = time.Now()
		if err != nil {
			entry.view.LastError = err.Error()
		} else if state == StateConnected {
			entry.view.LastError = ""
		}
		s.sessions[id] = entry
	}
	s.mu.Unlock()
	if ok {
		s.emit("coordination-"+string(state), id, err)
	}
}
func (s *Service) get(id string) Session {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.sessions[id].view
}
func (s *Service) lookup(id string) (sessionEntry, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	e, ok := s.sessions[id]
	return e, ok
}
func (s *Service) emit(kind, id string, err error) {
	entry, ok := s.lookup(id)
	if !ok {
		return
	}
	select {
	case s.events <- Event{Kind: kind, Session: entry.view, Err: err}:
	default:
	}
}
func (s *Service) sendResult(id peer.ID, session, result, reason string) {
	if id == "" {
		return
	}
	ctx, cancel := context.WithTimeout(s.ctx, messageTimeout)
	defer cancel()
	_, _ = s.rpc(ctx, id, wireMessage{Type: "result", SessionID: session, TargetID: result, Reason: reason})
}

func (s *Service) sweep() {
	defer s.wg.Done()
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-s.ctx.Done():
			return
		case now := <-ticker.C:
			s.mu.Lock()
			s.pruneLocked(now)
			s.mu.Unlock()
		}
	}
}
func (s *Service) pruneLocked(now time.Time) {
	for id, e := range s.sessions {
		if !e.view.ExpiresAt.After(now) {
			if !terminal(e.view.State) {
				e.view.State = StateExpired
				e.view.UpdatedAt = now
				if e.cancel != nil {
					e.cancel()
				}
			}
			if now.Sub(e.view.UpdatedAt) > terminalRetention {
				delete(s.sessions, id)
				if e.pair != "" && s.pairs[e.pair] == id {
					delete(s.pairs, e.pair)
				}
			} else {
				s.sessions[id] = e
			}
		}
	}
	for id, w := range s.rates {
		if now.Sub(w.start) > 2*time.Minute {
			delete(s.rates, id)
		}
	}
}

func readMessage(r io.Reader) (wireMessage, error) {
	data, err := io.ReadAll(io.LimitReader(r, MaxMessageSize+1))
	if err != nil {
		return wireMessage{}, err
	}
	if len(data) == 0 || len(data) > MaxMessageSize {
		return wireMessage{}, errors.New("coordination message is empty or exceeds size limit")
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	var m wireMessage
	if err = decoder.Decode(&m); err != nil {
		return wireMessage{}, fmt.Errorf("invalid coordination message: %w", err)
	}
	if decoder.Decode(new(any)) != io.EOF {
		return wireMessage{}, errors.New("coordination message contains trailing data")
	}
	return m, nil
}
func writeMessage(w io.Writer, m wireMessage) error {
	data, err := json.Marshal(m)
	if err != nil {
		return err
	}
	if len(data) > MaxMessageSize {
		return errors.New("coordination message exceeds size limit")
	}
	_, err = w.Write(data)
	return err
}
func newSessionID() (string, error) {
	var b [24]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(b[:]), nil
}
func randomToken() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return ""
	}
	return hex.EncodeToString(b[:])
}
func boundedDelay(ms uint32) time.Duration {
	d := time.Duration(ms) * time.Millisecond
	if d < 0 {
		return 0
	}
	if d > coordinationWindow {
		return coordinationWindow
	}
	return d
}
func waitContext(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return nil
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
func terminal(s SessionState) bool {
	return s == StateConnected || s == StateFailed || s == StateCancelled || s == StateExpired
}
func nonempty(value, fallback string) string {
	if value == "" {
		return fallback
	}
	return value
}

// AddressCandidate builds a candidate from a concrete shared QUIC UDP socket.
func AddressCandidate(id peer.ID, address ma.Multiaddr, source CandidateSource, priority uint8, socketID string, generation uint64, allowLocal bool) (Candidate, error) {
	return AddressCandidateWithPolicy(id, address, source, priority, socketID, generation, localCandidatePolicy(allowLocal))
}

func AddressCandidateWithPolicy(id peer.ID, address ma.Multiaddr, source CandidateSource, priority uint8, socketID string, generation uint64, policy CandidatePolicy) (Candidate, error) {
	if address == nil {
		return Candidate{}, errors.New("candidate address is required")
	}
	if _, err := address.ValueForProtocol(ma.P_QUIC_V1); err != nil {
		address = address.Encapsulate(ma.StringCast("/quic-v1"))
	}
	full := address.Encapsulate(ma.StringCast("/p2p/" + id.String()))
	family := "ipv6"
	if _, err := address.ValueForProtocol(ma.P_IP4); err == nil {
		family = "ipv4"
	} else if _, err := address.ValueForProtocol(ma.P_IP6); err != nil {
		return Candidate{}, errors.New("candidate must use an IP address")
	}
	c := Candidate{PeerID: id.String(), Transport: "quic-v1", Address: full.String(), Family: family, Source: source, Priority: priority, ObservedAt: time.Now(), TTLMillis: uint32((2 * time.Minute) / time.Millisecond), Verification: "unverified", SocketID: socketID, SocketGeneration: generation}
	if source == SourceVerified {
		c.Verification = "verified"
	}
	if err := ValidateCandidateWithPolicy(c, id, policy); err != nil {
		return Candidate{}, err
	}
	return c, nil
}
