package coordination

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sync"
	"time"

	libcrypto "github.com/libp2p/go-libp2p/core/crypto"
	"github.com/libp2p/go-libp2p/core/host"
	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peer"

	"github.com/pornaul/pornaul/internal/invite"
)

const (
	v2MessageTimeout       = 8 * time.Second
	v2MaxRatePeers         = 512
	v2MaxRequestsPerMinute = 8
	v2MaxPendingWaiters    = 128
	v2MaxWaitersPerPeer    = 4
	v2MaxPendingAuth       = 128
	v2MaxAuthPerPeer       = 4
	v2WaitRetention        = invite.InteractiveSessionV4MaxLifetime
	v2AuthorizationWindow  = 8 * time.Second
)

type v2WireMessage struct {
	Type               string                                    `json:"type"`
	SessionID          string                                    `json:"session_id,omitempty"`
	Challenge          string                                    `json:"challenge,omitempty"`
	PermitID           string                                    `json:"permit_id,omitempty"`
	TTLMillis          uint32                                    `json:"ttl_ms,omitempty"`
	Entry              *invite.InteractiveCoordinatorEntryV4     `json:"entry,omitempty"`
	CandidateFreshness *invite.InteractiveCoordinatorFreshnessV7 `json:"candidate_freshness_v7,omitempty"`
	Invite             *invite.InteractiveInviteV4               `json:"invite,omitempty"`
	Accept             *invite.InteractiveAcceptV4               `json:"accept,omitempty"`
	Authorization      *ParticipantAuthorizationV2               `json:"authorization,omitempty"`
	Grant              *GrantV2                                  `json:"grant,omitempty"`
	Reason             string                                    `json:"reason,omitempty"`
}

type v2Waiter struct {
	peer      peer.ID
	sessionID string
	expiresAt time.Time
}

type v2PendingAuth struct {
	remote        peer.ID
	authorization ParticipantAuthorizationV2
	expiresAt     time.Time
}

type v2RateWindow struct {
	started time.Time
	count   int
}

type V2CandidateProvider func(context.Context) (uint64, []invite.InteractiveCandidateV3, error)
type V2CoordinatorConnector func(context.Context, peer.ID, []invite.InteractiveCandidateV3) error
type V2GrantValidator func(context.Context, peer.ID, GrantV2) error
type V2GrantHandler func(context.Context, peer.ID, GrantV2) error

type V2ServiceOptions struct {
	CoordinatorOptIn   bool
	LocalCandidates    V2CandidateProvider
	NetworkGeneration  func() uint64
	ConnectCoordinator V2CoordinatorConnector
	ValidateGrant      V2GrantValidator
	HandleGrant        V2GrantHandler
}

// V2Service hosts the additive Coordination v2 streams and uses the same
// libp2p Host as the existing Connectivity Core. It adds no worker for
// Recovery; it only tracks bounded pending grants and in-flight delivery RPCs.
type V2Service struct {
	host    host.Host
	key     libcrypto.PrivKey
	grants  *GrantService
	opts    V2ServiceOptions
	ctx     context.Context
	cancel  context.CancelFunc
	mu      sync.Mutex
	waiters map[string]v2Waiter
	auths   map[string]v2PendingAuth
	rates   map[peer.ID]v2RateWindow
	wg      sync.WaitGroup
	closed  bool
}

func NewV2Service(parent context.Context, h host.Host, key libcrypto.PrivKey, opts V2ServiceOptions) (*V2Service, error) {
	if h == nil || key == nil {
		return nil, errors.New("coordination v2 host and identity are required")
	}
	keyID, err := peer.IDFromPrivateKey(key)
	if err != nil || keyID != h.ID() {
		return nil, errors.New("coordination v2 identity key does not match the Host")
	}
	if opts.CoordinatorOptIn && (opts.LocalCandidates == nil || opts.NetworkGeneration == nil) {
		return nil, errors.New("coordination v2 opt-in requires candidate and network-generation providers")
	}
	if parent == nil {
		parent = context.Background()
	}
	grants, err := NewGrantService(key, opts.CoordinatorOptIn)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(parent)
	s := &V2Service{host: h, key: key, grants: grants, opts: opts, ctx: ctx, cancel: cancel, waiters: make(map[string]v2Waiter), auths: make(map[string]v2PendingAuth), rates: make(map[peer.ID]v2RateWindow)}
	h.SetStreamHandler(ProtocolV2ID, s.handleStream)
	return s, nil
}

func (s *V2Service) CoordinatorOptIn() bool { return s != nil && s.grants.Enabled() }

// RequestEntry requests one signed entry from a coordinator already selected
// by the caller from its authenticated Control peers.
func (s *V2Service) RequestEntry(ctx context.Context, coordinator peer.ID, sessionID, challenge string) (invite.InteractiveCoordinatorEntryV4, error) {
	entry, _, err := s.requestEntry(ctx, coordinator, sessionID, challenge)
	return entry, err
}

// RequestEntryV7 returns the unchanged v4 entry plus its optional coordinator-
// signed v7 freshness supplement. Older coordination peers remain usable for
// v4; without the supplement their candidates stay unavailable in v7.
func (s *V2Service) RequestEntryV7(ctx context.Context, coordinator peer.ID, sessionID, challenge string) (invite.InteractiveCoordinatorEntryV4, *invite.InteractiveCoordinatorFreshnessV7, error) {
	entry, freshness, err := s.requestEntry(ctx, coordinator, sessionID, challenge)
	if err != nil || freshness == nil {
		return entry, freshness, err
	}
	if err := invite.VerifyInteractiveCoordinatorFreshnessV7(*freshness, entry, coordinator, s.host.ID(), sessionID); err != nil {
		return invite.InteractiveCoordinatorEntryV4{}, nil, err
	}
	remaining, err := invite.InteractiveCoordinatorFreshnessRemainingV7(*freshness, entry, time.Now())
	if err != nil {
		return invite.InteractiveCoordinatorEntryV4{}, nil, err
	}
	for index := range entry.Candidates {
		entry.Candidates[index].FreshnessTTLMillis = remaining[entry.Candidates[index].ObservationID]
	}
	entry.FreshnessV7 = freshness
	return entry, freshness, nil
}

func (s *V2Service) requestEntry(ctx context.Context, coordinator peer.ID, sessionID, challenge string) (invite.InteractiveCoordinatorEntryV4, *invite.InteractiveCoordinatorFreshnessV7, error) {
	if s == nil || s.ctx.Err() != nil || coordinator == "" || coordinator == s.host.ID() {
		return invite.InteractiveCoordinatorEntryV4{}, nil, errors.New("coordination v2 coordinator is unavailable")
	}
	if !isConnected(s.host.Network().Connectedness(coordinator)) {
		if err := s.host.Connect(ctxOrV2(ctx, s.ctx), peer.AddrInfo{ID: coordinator}); err != nil {
			return invite.InteractiveCoordinatorEntryV4{}, nil, fmt.Errorf("connect to opted-in coordinator: %w", err)
		}
	}
	request := v2WireMessage{Type: "entry-request", SessionID: sessionID, Challenge: challenge, TTLMillis: uint32(V2PermitMaxLifetime / time.Millisecond)}
	response, err := s.rpc(ctx, coordinator, request)
	if err != nil {
		return invite.InteractiveCoordinatorEntryV4{}, nil, err
	}
	if response.Type != "entry" || response.Entry == nil {
		return invite.InteractiveCoordinatorEntryV4{}, nil, errors.New("coordination v2 coordinator returned no entry")
	}
	if err := invite.VerifyInteractiveCoordinatorEntryV4(*response.Entry, coordinator, s.host.ID(), sessionID); err != nil {
		return invite.InteractiveCoordinatorEntryV4{}, nil, err
	}
	if response.Entry.Challenge != challenge {
		return invite.InteractiveCoordinatorEntryV4{}, nil, errors.New("coordination v2 entry challenge mismatch")
	}
	return *response.Entry, response.CandidateFreshness, nil
}

// Authorize sends a signed participant confirmation to one coordinator only
// after the caller has confirmed the responder for this exact v4 session.
func (s *V2Service) Authorize(ctx context.Context, coordinator peer.ID, confirmedResponder peer.ID, inviteValue invite.InteractiveInviteV4, acceptValue invite.InteractiveAcceptV4) error {
	if s == nil || s.ctx.Err() != nil || coordinator == "" {
		return errors.New("coordination v2 service is unavailable")
	}
	entry, ok := v2InviteEntry(inviteValue, coordinator)
	if !ok || entry.Inviter != s.host.ID().String() {
		return errors.New("coordination v2 coordinator is not in this Invite")
	}
	authorization, err := NewParticipantAuthorizationV2(s.key, confirmedResponder, coordinator, entry.PermitID, inviteValue, acceptValue)
	if err != nil {
		return err
	}
	request := v2WireMessage{Type: "authorize", SessionID: inviteValue.SessionID, PermitID: entry.PermitID, Authorization: &authorization}
	response, err := s.rpc(ctx, coordinator, request)
	if err != nil {
		return err
	}
	if response.Type != "proof-required" {
		return errors.New("coordination v2 coordinator did not validate the authorization envelope")
	}
	request.Type = "authorize-proof"
	request.Invite = &inviteValue
	request.Accept = &acceptValue
	response, err = s.rpc(ctx, coordinator, request)
	if err != nil {
		return err
	}
	if response.Type != "authorized" {
		return errors.New("coordination v2 authorization was not acknowledged")
	}
	return nil
}

// AwaitGrant registers a candidate-free readiness signal after the local user
// accepted the Invite. A returned false means the coordinator has only stored
// a bounded pending waiter; it has not authorized a dial.
func (s *V2Service) AwaitGrant(ctx context.Context, entry invite.InteractiveCoordinatorEntryV4, inviteValue invite.InteractiveInviteV4, acceptValue invite.InteractiveAcceptV4) (bool, error) {
	if s == nil || s.ctx.Err() != nil || s.opts.ConnectCoordinator == nil {
		return false, errors.New("coordination v2 coordinator connector is unavailable")
	}
	if err := invite.VerifyInteractiveAcceptV4(acceptValue, inviteValue); err != nil {
		return false, err
	}
	coordinator, err := peer.Decode(entry.Coordinator)
	if err != nil || entry.SessionID != inviteValue.SessionID || entry.Inviter != inviteValue.Initiator || acceptValue.Responder != s.host.ID().String() {
		return false, errors.New("coordination v2 wait signal is not bound to this accepted Invite")
	}
	if err := invite.VerifyInteractiveCoordinatorEntryV4(entry, coordinator, mustDecodePeerV2(inviteValue.Initiator), inviteValue.SessionID); err != nil {
		return false, err
	}
	candidates := entry.Candidates
	if entry.FreshnessV7 != nil {
		filtered := make([]invite.InteractiveCandidateV3, 0, len(candidates))
		for _, candidate := range candidates {
			if candidate.FreshnessTTLMillis > 0 {
				filtered = append(filtered, candidate)
			}
		}
		if len(filtered) == 0 {
			return false, errors.New("v7 coordinator candidates have expired")
		}
		candidates = filtered
	}
	if err := s.opts.ConnectCoordinator(ctxOrV2(ctx, s.ctx), coordinator, candidates); err != nil {
		return false, fmt.Errorf("reach invited coordinator: %w", err)
	}
	response, err := s.rpc(ctx, coordinator, v2WireMessage{Type: "await", SessionID: inviteValue.SessionID, PermitID: entry.PermitID})
	if err != nil {
		return false, err
	}
	switch response.Type {
	case "pending":
		return false, nil
	case "grant":
		if response.Grant == nil {
			return false, errors.New("coordination v2 response omitted its grant")
		}
		return true, s.acceptGrant(ctx, coordinator, *response.Grant, inviteValue, acceptValue)
	default:
		return false, errors.New("coordination v2 returned an invalid wait response")
	}
}

func (s *V2Service) acceptGrant(ctx context.Context, coordinator peer.ID, grant GrantV2, inviteValue invite.InteractiveInviteV4, acceptValue invite.InteractiveAcceptV4) error {
	if err := VerifyGrantForSessionV2(grant, inviteValue, acceptValue); err != nil {
		return err
	}
	if grant.Coordinator != coordinator.String() {
		return errors.New("coordination v2 grant arrived from a different coordinator")
	}
	if s.opts.ValidateGrant != nil {
		if err := s.opts.ValidateGrant(ctx, coordinator, grant); err != nil {
			return err
		}
	}
	response, err := s.rpc(ctx, coordinator, v2WireMessage{Type: "redeem", SessionID: grant.SessionID, PermitID: grant.PermitID, Grant: &grant})
	if err != nil {
		return err
	}
	if response.Type != "redeemed" {
		return errors.New("coordination v2 grant redemption was not acknowledged")
	}
	if s.opts.HandleGrant != nil {
		return s.opts.HandleGrant(ctx, coordinator, grant)
	}
	return nil
}

func (s *V2Service) handleStream(stream network.Stream) {
	defer stream.Close()
	_ = stream.SetDeadline(time.Now().Add(v2MessageTimeout))
	m, err := readV2Message(stream)
	if err != nil {
		_ = stream.Reset()
		return
	}
	remote := stream.Conn().RemotePeer()
	if err := s.allowV2Request(remote, m.Type); err != nil {
		_ = writeV2Message(stream, v2WireMessage{Type: "error", SessionID: m.SessionID, Reason: "coordination request rejected"})
		return
	}
	var response v2WireMessage
	var push *v2GrantPush
	switch m.Type {
	case "entry-request":
		response = s.handleEntryRequest(remote, m)
	case "authorize":
		response = s.handleAuthorizationEnvelope(remote, m)
	case "authorize-proof":
		response, push = s.handleAuthorizationProof(remote, m)
	case "await":
		response = s.handleAwait(remote, m)
	case "redeem":
		response = s.handleRedemption(remote, m)
	case "grant-offer":
		response = s.handleGrantOffer(s.ctx, remote, m)
	default:
		response = v2WireMessage{Type: "error", SessionID: m.SessionID, Reason: "unknown coordination v2 message type"}
	}
	if err := writeV2Message(stream, response); err != nil {
		_ = stream.Reset()
		return
	}
	_ = stream.CloseWrite()
	if push != nil && s.startTask() {
		go func() {
			defer s.wg.Done()
			ctx, cancel := context.WithTimeout(s.ctx, v2MessageTimeout)
			defer cancel()
			_, _ = s.rpc(ctx, push.responder, v2WireMessage{Type: "grant-offer", SessionID: push.grant.SessionID, PermitID: push.grant.PermitID, Grant: &push.grant})
		}()
	}
}

type v2GrantPush struct {
	responder peer.ID
	grant     GrantV2
}

func (s *V2Service) handleEntryRequest(remote peer.ID, m v2WireMessage) v2WireMessage {
	if !s.grants.Enabled() {
		return v2ErrorV2(m.SessionID, ErrCoordinatorOptInRequired)
	}
	if m.Type != "entry-request" || m.PermitID != "" || !validHexTokenV2(m.SessionID, 16) || !validHexTokenV2(m.Challenge, 32) || m.TTLMillis == 0 || time.Duration(m.TTLMillis)*time.Millisecond > V2PermitMaxLifetime || s.opts.LocalCandidates == nil {
		return v2ErrorV2(m.SessionID, errors.New("coordination v2 entry request is invalid"))
	}
	ctx, cancel := context.WithTimeout(s.ctx, v2MessageTimeout)
	defer cancel()
	candidateCollectionStarted := time.Now()
	generation, candidates, err := s.opts.LocalCandidates(ctx)
	if err != nil {
		return v2ErrorV2(m.SessionID, err)
	}
	entry, err := s.grants.IssueEntry(remote, m.SessionID, m.Challenge, time.Duration(m.TTLMillis)*time.Millisecond, generation, candidates, time.Now())
	if err != nil {
		return v2ErrorV2(m.SessionID, err)
	}
	issued := time.Now()
	elapsedMillis := uint64((issued.Sub(candidateCollectionStarted) + time.Millisecond - 1) / time.Millisecond)
	for index := range entry.Candidates {
		ttl := uint64(entry.Candidates[index].FreshnessTTLMillis)
		if ttl <= elapsedMillis {
			entry.Candidates[index].FreshnessTTLMillis = 0
		} else {
			entry.Candidates[index].FreshnessTTLMillis = uint32(ttl - elapsedMillis)
		}
	}
	freshness, freshnessErr := invite.NewInteractiveCoordinatorFreshnessV7(s.key, entry, issued)
	if freshnessErr != nil {
		return v2ErrorV2(m.SessionID, freshnessErr)
	}
	return v2WireMessage{Type: "entry", SessionID: m.SessionID, Entry: &entry, CandidateFreshness: &freshness}
}

func (s *V2Service) handleAuthorizationEnvelope(remote peer.ID, m v2WireMessage) v2WireMessage {
	if !s.grants.Enabled() {
		return v2ErrorV2(m.SessionID, ErrCoordinatorOptInRequired)
	}
	if m.Type != "authorize" || m.Invite != nil || m.Accept != nil || m.Authorization == nil || m.SessionID != m.Authorization.SessionID || m.PermitID != m.Authorization.PermitID {
		return v2ErrorV2(m.SessionID, errors.New("coordination v2 authorization envelope is invalid"))
	}
	now := time.Now()
	if err := s.grants.ValidateAuthorizationEnvelope(remote, *m.Authorization, now); err != nil {
		return v2ErrorV2(m.SessionID, err)
	}
	key := v2WaiterKey(m.SessionID, m.PermitID)
	s.mu.Lock()
	s.pruneWaitersLocked(now)
	s.pruneAuthorizationsLocked(now)
	if old, exists := s.auths[key]; exists {
		if old.remote != remote || !sameAuthorizationV2(old.authorization, *m.Authorization) {
			s.mu.Unlock()
			return v2ErrorV2(m.SessionID, errors.New("coordination v2 authorization is bound to another inviter or transcript"))
		}
		s.mu.Unlock()
		return v2WireMessage{Type: "proof-required", SessionID: m.SessionID, PermitID: m.PermitID}
	}
	if len(s.auths) >= v2MaxPendingAuth || s.authorizationCountLocked(remote) >= v2MaxAuthPerPeer {
		s.mu.Unlock()
		return v2ErrorV2(m.SessionID, errors.New("coordination v2 authorization proof capacity is full"))
	}
	s.auths[key] = v2PendingAuth{remote: remote, authorization: *m.Authorization, expiresAt: now.Add(v2AuthorizationWindow)}
	s.mu.Unlock()
	return v2WireMessage{Type: "proof-required", SessionID: m.SessionID, PermitID: m.PermitID}
}

func (s *V2Service) handleAuthorizationProof(remote peer.ID, m v2WireMessage) (v2WireMessage, *v2GrantPush) {
	if !s.grants.Enabled() {
		return v2ErrorV2(m.SessionID, ErrCoordinatorOptInRequired), nil
	}
	if m.Type != "authorize-proof" || m.Invite == nil || m.Accept == nil || m.Authorization == nil || m.SessionID != m.Invite.SessionID || m.SessionID != m.Authorization.SessionID || m.PermitID != m.Authorization.PermitID {
		return v2ErrorV2(m.SessionID, errors.New("coordination v2 authorization proof is incomplete")), nil
	}
	key := v2WaiterKey(m.SessionID, m.PermitID)
	now := time.Now()
	s.mu.Lock()
	s.pruneAuthorizationsLocked(now)
	pending, exists := s.auths[key]
	if !exists || pending.remote != remote || !pending.expiresAt.After(now) || !sameAuthorizationV2(pending.authorization, *m.Authorization) {
		s.mu.Unlock()
		return v2ErrorV2(m.SessionID, errors.New("coordination v2 authorization proof has no matching verified envelope")), nil
	}
	delete(s.auths, key)
	s.mu.Unlock()
	grant, err := s.grants.Authorize(remote, *m.Authorization, *m.Invite, *m.Accept, s.localGeneration(), now)
	if err != nil {
		return v2ErrorV2(m.SessionID, err), nil
	}
	waiterKey := v2WaiterKey(grant.SessionID, grant.PermitID)
	s.mu.Lock()
	s.pruneWaitersLocked(time.Now())
	waiter, waiting := s.waiters[waiterKey]
	if waiting && waiter.peer != mustDecodePeerV2(grant.Responder) {
		delete(s.waiters, waiterKey)
		waiting = false
	}
	if waiting {
		delete(s.waiters, waiterKey)
	}
	s.mu.Unlock()
	if waiting {
		return v2WireMessage{Type: "authorized", SessionID: m.SessionID}, &v2GrantPush{responder: waiter.peer, grant: grant}
	}
	return v2WireMessage{Type: "authorized", SessionID: m.SessionID}, nil
}

func (s *V2Service) handleAwait(remote peer.ID, m v2WireMessage) v2WireMessage {
	if !s.grants.Enabled() {
		return v2ErrorV2(m.SessionID, ErrCoordinatorOptInRequired)
	}
	if m.Type != "await" || !validHexTokenV2(m.SessionID, 16) || !validHexTokenV2(m.PermitID, 16) || remote == s.host.ID() {
		return v2ErrorV2(m.SessionID, errors.New("coordination v2 wait signal is invalid"))
	}
	entry, ok := s.permitForWait(m.PermitID, m.SessionID, remote)
	if !ok {
		return v2ErrorV2(m.SessionID, errors.New("coordination v2 permit is unavailable"))
	}
	key := v2WaiterKey(m.SessionID, m.PermitID)
	now := time.Now()
	s.mu.Lock()
	s.pruneWaitersLocked(now)
	if current, exists := s.waiters[key]; exists && current.peer != remote {
		s.mu.Unlock()
		return v2ErrorV2(m.SessionID, errors.New("coordination v2 wait is already bound to another peer"))
	}
	if _, exists := s.waiters[key]; !exists && (len(s.waiters) >= v2MaxPendingWaiters || s.waiterCountLocked(remote) >= v2MaxWaitersPerPeer) {
		s.mu.Unlock()
		return v2ErrorV2(m.SessionID, errors.New("coordination v2 wait capacity is full"))
	}
	s.waiters[key] = v2Waiter{peer: remote, sessionID: entry.entry.SessionID, expiresAt: minTimeV2(entry.expiresAt, now.Add(v2WaitRetention))}
	// Keep the readiness registration and this grant check under the same
	// waiter lock used by authorization delivery. This prevents a grant from
	// being committed between the initial check and waiter insertion.
	grant, granted := s.grants.pendingGrant(m.PermitID, remote, now)
	if granted {
		delete(s.waiters, key)
	}
	s.mu.Unlock()
	if granted {
		return v2WireMessage{Type: "grant", SessionID: m.SessionID, PermitID: m.PermitID, Grant: &grant}
	}
	return v2WireMessage{Type: "pending", SessionID: m.SessionID, PermitID: m.PermitID}
}

func (s *V2Service) handleRedemption(remote peer.ID, m v2WireMessage) v2WireMessage {
	if m.Type != "redeem" || m.Grant == nil || m.SessionID != m.Grant.SessionID || m.PermitID != m.Grant.PermitID {
		return v2ErrorV2(m.SessionID, errors.New("coordination v2 grant redemption is invalid"))
	}
	if err := s.grants.ConsumeGrant(remote, *m.Grant, s.localGeneration(), time.Now()); err != nil {
		return v2ErrorV2(m.SessionID, err)
	}
	return v2WireMessage{Type: "redeemed", SessionID: m.SessionID, PermitID: m.PermitID}
}

func (s *V2Service) handleGrantOffer(ctx context.Context, remote peer.ID, m v2WireMessage) v2WireMessage {
	if m.Type != "grant-offer" || m.Grant == nil || m.SessionID != m.Grant.SessionID || m.PermitID != m.Grant.PermitID {
		return v2ErrorV2(m.SessionID, errors.New("coordination v2 grant offer is invalid"))
	}
	if s.opts.ValidateGrant == nil || s.opts.HandleGrant == nil {
		return v2ErrorV2(m.SessionID, errors.New("no active v4 session can receive the coordination grant"))
	}
	coordinator, err := peer.Decode(m.Grant.Coordinator)
	if err != nil || coordinator != remote {
		return v2ErrorV2(m.SessionID, errors.New("coordination v2 grant sender identity is invalid"))
	}
	if err := s.opts.ValidateGrant(ctx, remote, *m.Grant); err != nil {
		return v2ErrorV2(m.SessionID, err)
	}
	response, err := s.rpc(ctx, remote, v2WireMessage{Type: "redeem", SessionID: m.SessionID, PermitID: m.PermitID, Grant: m.Grant})
	if err != nil || response.Type != "redeemed" {
		if err == nil {
			err = errors.New("coordination v2 grant redemption was not acknowledged")
		}
		return v2ErrorV2(m.SessionID, err)
	}
	if err := s.opts.HandleGrant(ctx, remote, *m.Grant); err != nil {
		return v2ErrorV2(m.SessionID, err)
	}
	return v2WireMessage{Type: "ack", SessionID: m.SessionID, PermitID: m.PermitID}
}

func (s *V2Service) permitForWait(permitID, sessionID string, remote peer.ID) (v2Permit, bool) {
	s.grants.mu.Lock()
	defer s.grants.mu.Unlock()
	if s.grants.closed || !s.grants.enabled {
		return v2Permit{}, false
	}
	now := time.Now()
	s.grants.pruneLocked(now)
	permit, ok := s.grants.permits[permitID]
	if !ok || permit.entry.SessionID != sessionID || permit.inviter == remote || !permit.expiresAt.After(now) {
		return v2Permit{}, false
	}
	return permit, true
}

func (s *V2Service) localGeneration() uint64 {
	if s.opts.NetworkGeneration == nil {
		return 0
	}
	return s.opts.NetworkGeneration()
}

func (s *V2Service) allowV2Request(remote peer.ID, kind string) error {
	if remote == "" {
		return errors.New("authenticated peer identity is required")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	s.pruneWaitersLocked(now)
	if kind != "entry-request" && kind != "authorize" && kind != "authorize-proof" && kind != "await" && kind != "redeem" && kind != "grant-offer" {
		return errors.New("unsupported coordination v2 request")
	}
	if _, exists := s.rates[remote]; !exists && len(s.rates) >= v2MaxRatePeers {
		var oldest peer.ID
		var started time.Time
		for id, rate := range s.rates {
			if oldest == "" || rate.started.Before(started) {
				oldest, started = id, rate.started
			}
		}
		delete(s.rates, oldest)
	}
	window := s.rates[remote]
	if window.started.IsZero() || now.Sub(window.started) >= time.Minute {
		window = v2RateWindow{started: now}
	}
	window.count++
	s.rates[remote] = window
	if window.count > v2MaxRequestsPerMinute {
		return errors.New("coordination v2 request rate exceeded")
	}
	return nil
}

func (s *V2Service) pruneWaitersLocked(now time.Time) {
	for key, waiter := range s.waiters {
		if !waiter.expiresAt.After(now) {
			delete(s.waiters, key)
		}
	}
	s.pruneAuthorizationsLocked(now)
	for id, rate := range s.rates {
		if now.Sub(rate.started) > 2*time.Minute {
			delete(s.rates, id)
		}
	}
}

func (s *V2Service) pruneAuthorizationsLocked(now time.Time) {
	for key, pending := range s.auths {
		if !pending.expiresAt.After(now) {
			delete(s.auths, key)
		}
	}
}

func (s *V2Service) waiterCountLocked(id peer.ID) int {
	count := 0
	for _, waiter := range s.waiters {
		if waiter.peer == id {
			count++
		}
	}
	return count
}

func (s *V2Service) authorizationCountLocked(id peer.ID) int {
	count := 0
	for _, pending := range s.auths {
		if pending.remote == id {
			count++
		}
	}
	return count
}

func (s *V2Service) startTask() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return false
	}
	s.wg.Add(1)
	return true
}

func (s *V2Service) rpc(ctx context.Context, id peer.ID, m v2WireMessage) (v2WireMessage, error) {
	if ctx == nil {
		ctx = s.ctx
	}
	callCtx, cancel := context.WithTimeout(ctx, v2MessageTimeout)
	defer cancel()
	stream, err := s.host.NewStream(callCtx, id, ProtocolV2ID)
	if err != nil {
		return v2WireMessage{}, fmt.Errorf("open coordination v2 stream: %w", err)
	}
	defer stream.Close()
	_ = stream.SetDeadline(time.Now().Add(v2MessageTimeout))
	if err := writeV2Message(stream, m); err != nil {
		return v2WireMessage{}, err
	}
	if err := stream.CloseWrite(); err != nil {
		return v2WireMessage{}, err
	}
	response, err := readV2Message(stream)
	if err != nil {
		return v2WireMessage{}, err
	}
	if response.SessionID != "" && m.SessionID != "" && response.SessionID != m.SessionID {
		return v2WireMessage{}, errors.New("coordination v2 response session ID mismatch")
	}
	if response.Type == "error" {
		return response, errors.New(nonempty(response.Reason, "coordination v2 request rejected"))
	}
	return response, nil
}

func (s *V2Service) Close() error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	s.cancel()
	s.waiters = make(map[string]v2Waiter)
	s.auths = make(map[string]v2PendingAuth)
	s.rates = make(map[peer.ID]v2RateWindow)
	s.mu.Unlock()
	s.host.RemoveStreamHandler(ProtocolV2ID)
	s.grants.Close()
	s.wg.Wait()
	return nil
}

func readV2Message(r io.Reader) (v2WireMessage, error) {
	data, err := io.ReadAll(io.LimitReader(r, V2MaxMessageSize+1))
	if err != nil {
		return v2WireMessage{}, err
	}
	if len(data) == 0 || len(data) > V2MaxMessageSize {
		return v2WireMessage{}, errors.New("coordination v2 message is empty or too large")
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	var value v2WireMessage
	if err := decoder.Decode(&value); err != nil {
		return v2WireMessage{}, errors.New("coordination v2 message is malformed")
	}
	if decoder.Decode(new(any)) != io.EOF {
		return v2WireMessage{}, errors.New("coordination v2 message has trailing data")
	}
	return value, nil
}

func writeV2Message(w io.Writer, value v2WireMessage) error {
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}
	if len(data) > V2MaxMessageSize {
		return errors.New("coordination v2 message exceeds size limit")
	}
	_, err = w.Write(data)
	return err
}

func v2InviteEntry(value invite.InteractiveInviteV4, coordinator peer.ID) (invite.InteractiveCoordinatorEntryV4, bool) {
	for _, entry := range value.Coordinators {
		if entry.Coordinator == coordinator.String() {
			return entry, true
		}
	}
	return invite.InteractiveCoordinatorEntryV4{}, false
}

func v2WaiterKey(sessionID, permitID string) string { return sessionID + "/" + permitID }

func v2ErrorV2(session string, err error) v2WireMessage {
	if err == nil {
		err = errors.New("coordination v2 request rejected")
	}
	return v2WireMessage{Type: "error", SessionID: session, Reason: err.Error()}
}

func ctxOrV2(ctx, fallback context.Context) context.Context {
	if ctx != nil {
		return ctx
	}
	return fallback
}

func mustDecodePeerV2(value string) peer.ID {
	id, err := peer.Decode(value)
	if err != nil {
		return ""
	}
	return id
}

func minTimeV2(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}
