package coordination

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"time"

	libcrypto "github.com/libp2p/go-libp2p/core/crypto"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/libp2p/go-libp2p/core/protocol"

	"github.com/pornaul/pornaul/internal/invite"
)

const (
	ProtocolV2ID        protocol.ID = "/pornaul/connection-coordination/2.0.0"
	V2MaxMessageSize                = 96 * 1024
	V2PermitMaxLifetime             = 90 * time.Minute
	V2GrantLifetime                 = 60 * time.Second
	V2MaxPermits                    = 128
	V2MaxPermitsPerPeer             = 4
	V2MaxGrants                     = 128
)

const (
	coordinationV2AuthorizationDomain = "PRNL CONNECT Coordination v2 participant authorization\x00"
	coordinationV2GrantDomain         = "PRNL CONNECT Coordination v2 recipient grant\x00"
)

var ErrCoordinatorOptInRequired = errors.New("connection coordination v2 requires explicit local opt-in")

// ParticipantAuthorizationV2 is signed by the Invite owner only after the
// signed Accept has been verified and that exact responder identity confirmed.
// It does not carry candidate addresses; the signed Invite and Accept digests
// bind the authorization to the already exchanged session material.
type ParticipantAuthorizationV2 struct {
	Protocol     string `json:"protocol"`
	SessionID    string `json:"session_id"`
	Coordinator  string `json:"coordinator_peer_id"`
	PermitID     string `json:"permit_id"`
	Inviter      string `json:"inviter_peer_id"`
	Responder    string `json:"responder_peer_id"`
	InviteDigest string `json:"invite_sha256"`
	AcceptDigest string `json:"accept_sha256"`
	PublicKey    []byte `json:"public_key"`
	Signature    []byte `json:"signature"`
}

type participantAuthorizationV2Payload struct {
	Protocol     string `json:"protocol"`
	SessionID    string `json:"session_id"`
	Coordinator  string `json:"coordinator_peer_id"`
	PermitID     string `json:"permit_id"`
	Inviter      string `json:"inviter_peer_id"`
	Responder    string `json:"responder_peer_id"`
	InviteDigest string `json:"invite_sha256"`
	AcceptDigest string `json:"accept_sha256"`
	PublicKey    []byte `json:"public_key"`
}

func (a ParticipantAuthorizationV2) payload() participantAuthorizationV2Payload {
	return participantAuthorizationV2Payload{a.Protocol, a.SessionID, a.Coordinator, a.PermitID, a.Inviter, a.Responder, a.InviteDigest, a.AcceptDigest, a.PublicKey}
}

// GrantV2 is a coordinator-signed authorization for one recipient and one
// Invite/Accept transcript. The coordinator retains a matching volatile
// record and permits one authenticated redemption only.
type GrantV2 struct {
	Protocol          string `json:"protocol"`
	GrantID           string `json:"grant_id"`
	SessionID         string `json:"session_id"`
	Coordinator       string `json:"coordinator_peer_id"`
	PermitID          string `json:"permit_id"`
	Inviter           string `json:"inviter_peer_id"`
	Responder         string `json:"responder_peer_id"`
	InviteDigest      string `json:"invite_sha256"`
	AcceptDigest      string `json:"accept_sha256"`
	NetworkGeneration uint64 `json:"network_generation"`
	TTLMillis         uint32 `json:"ttl_ms"`
	PublicKey         []byte `json:"public_key"`
	Signature         []byte `json:"signature"`
}

type grantV2Payload struct {
	Protocol          string `json:"protocol"`
	GrantID           string `json:"grant_id"`
	SessionID         string `json:"session_id"`
	Coordinator       string `json:"coordinator_peer_id"`
	PermitID          string `json:"permit_id"`
	Inviter           string `json:"inviter_peer_id"`
	Responder         string `json:"responder_peer_id"`
	InviteDigest      string `json:"invite_sha256"`
	AcceptDigest      string `json:"accept_sha256"`
	NetworkGeneration uint64 `json:"network_generation"`
	TTLMillis         uint32 `json:"ttl_ms"`
	PublicKey         []byte `json:"public_key"`
}

func (g GrantV2) payload() grantV2Payload {
	return grantV2Payload{g.Protocol, g.GrantID, g.SessionID, g.Coordinator, g.PermitID, g.Inviter, g.Responder, g.InviteDigest, g.AcceptDigest, g.NetworkGeneration, g.TTLMillis, g.PublicKey}
}

type v2Permit struct {
	entry     invite.InteractiveCoordinatorEntryV4
	inviter   peer.ID
	expiresAt time.Time
	grantID   string
}

type v2Grant struct {
	value     GrantV2
	responder peer.ID
	expiresAt time.Time
	consumed  bool
}

// GrantService is the bounded, restart-volatile policy and grant state for
// Coordination v2. It deliberately does not create a Host or worker.
type GrantService struct {
	key     libcrypto.PrivKey
	id      peer.ID
	enabled bool
	closed  bool
	mu      sync.Mutex
	permits map[string]v2Permit
	grants  map[string]v2Grant
}

func NewGrantService(key libcrypto.PrivKey, enabled bool) (*GrantService, error) {
	if key == nil {
		return nil, errors.New("coordination v2 identity key is required")
	}
	id, err := peer.IDFromPrivateKey(key)
	if err != nil {
		return nil, err
	}
	return &GrantService{key: key, id: id, enabled: enabled, permits: make(map[string]v2Permit), grants: make(map[string]v2Grant)}, nil
}

func (s *GrantService) Enabled() bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.enabled && !s.closed
}

// Close invalidates all coordinator permits and grants during orderly shutdown.
func (s *GrantService) Close() {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.closed = true
	s.permits = make(map[string]v2Permit)
	s.grants = make(map[string]v2Grant)
	s.mu.Unlock()
}

// IssueEntry creates a session-scoped signed entry for an authenticated
// inviter. State is volatile and the supplied local time should be time.Now()
// so expiresAt carries the process-local monotonic component.
func (s *GrantService) IssueEntry(inviter peer.ID, sessionID, challenge string, ttl time.Duration, generation uint64, candidates []invite.InteractiveCandidateV3, now time.Time) (invite.InteractiveCoordinatorEntryV4, error) {
	if !s.Enabled() {
		return invite.InteractiveCoordinatorEntryV4{}, ErrCoordinatorOptInRequired
	}
	if now.IsZero() {
		now = time.Now()
	}
	if inviter == "" || inviter == s.id || !validHexTokenV2(sessionID, 16) || !validHexTokenV2(challenge, 32) || ttl <= 0 || ttl > V2PermitMaxLifetime || generation == 0 || len(candidates) == 0 || len(candidates) > invite.InteractiveSessionV4MaxCoordCandidates {
		return invite.InteractiveCoordinatorEntryV4{}, errors.New("coordination v2 entry request is invalid")
	}
	permitID, err := randomTokenV2(16)
	if err != nil {
		return invite.InteractiveCoordinatorEntryV4{}, err
	}
	entry, err := invite.NewInteractiveCoordinatorEntryV4(s.key, inviter.String(), sessionID, permitID, challenge, ttl, generation, []string{"connection-coordination-v2"}, candidates)
	if err != nil {
		return invite.InteractiveCoordinatorEntryV4{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return invite.InteractiveCoordinatorEntryV4{}, ErrCoordinatorOptInRequired
	}
	s.pruneLocked(now)
	if len(s.permits) >= V2MaxPermits || s.permitCountLocked(inviter) >= V2MaxPermitsPerPeer {
		return invite.InteractiveCoordinatorEntryV4{}, errors.New("coordination v2 permit capacity is full")
	}
	if _, exists := s.permits[permitID]; exists {
		return invite.InteractiveCoordinatorEntryV4{}, errors.New("coordination v2 permit identifier collision")
	}
	s.permits[permitID] = v2Permit{entry: entry, inviter: inviter, expiresAt: now.Add(ttl)}
	return entry, nil
}

// NewParticipantAuthorizationV2 signs the exact unpinned Invite and signed
// Accept digests after the caller confirms the responder Peer ID.
func NewParticipantAuthorizationV2(key libcrypto.PrivKey, confirmed peer.ID, coordinator peer.ID, permitID string, inviteValue invite.InteractiveInviteV4, acceptValue invite.InteractiveAcceptV4) (ParticipantAuthorizationV2, error) {
	if key == nil {
		return ParticipantAuthorizationV2{}, errors.New("coordination v2 inviter key is required")
	}
	if err := invite.VerifyInteractiveAcceptV4(acceptValue, inviteValue); err != nil {
		return ParticipantAuthorizationV2{}, err
	}
	inviter, err := peer.IDFromPrivateKey(key)
	inviteOwner, ownerErr := peer.Decode(inviteValue.Initiator)
	if err != nil || ownerErr != nil || inviter != inviteOwner {
		return ParticipantAuthorizationV2{}, errors.New("coordination v2 authorization key is not the Invite owner")
	}
	if confirmed == "" || acceptValue.Responder != confirmed.String() || coordinator == "" || coordinator == inviter || !validHexTokenV2(permitID, 16) {
		return ParticipantAuthorizationV2{}, errors.New("coordination v2 authorization requires the confirmed responder and coordinator permit")
	}
	inviteDigest, err := digestInviteV4(inviteValue)
	if err != nil {
		return ParticipantAuthorizationV2{}, err
	}
	acceptDigest, err := digestAcceptV4(acceptValue)
	if err != nil {
		return ParticipantAuthorizationV2{}, err
	}
	publicKey, err := libcrypto.MarshalPublicKey(key.GetPublic())
	if err != nil {
		return ParticipantAuthorizationV2{}, err
	}
	a := ParticipantAuthorizationV2{Protocol: string(ProtocolV2ID), SessionID: inviteValue.SessionID, Coordinator: coordinator.String(), PermitID: permitID, Inviter: inviter.String(), Responder: confirmed.String(), InviteDigest: inviteDigest, AcceptDigest: acceptDigest, PublicKey: publicKey}
	body, err := json.Marshal(a.payload())
	if err != nil {
		return ParticipantAuthorizationV2{}, err
	}
	a.Signature, err = key.Sign(append([]byte(coordinationV2AuthorizationDomain), body...))
	return a, err
}

// Authorize validates both signed v4 artifacts and the authenticated stream
// identity, then stores a recipient-bound grant under local monotonic expiry.
// The Invite and Accept are supplied only after inviter confirmation.
func (s *GrantService) Authorize(remote peer.ID, authorization ParticipantAuthorizationV2, inviteValue invite.InteractiveInviteV4, acceptValue invite.InteractiveAcceptV4, currentGeneration uint64, now time.Time) (GrantV2, error) {
	if !s.Enabled() {
		return GrantV2{}, ErrCoordinatorOptInRequired
	}
	if now.IsZero() {
		now = time.Now()
	}
	if err := invite.VerifyInteractiveInviteV4(inviteValue); err != nil {
		return GrantV2{}, err
	}
	if err := invite.VerifyInteractiveAcceptV4(acceptValue, inviteValue); err != nil {
		return GrantV2{}, err
	}
	if remote == "" || remote.String() != inviteValue.Initiator || acceptValue.Responder != authorization.Responder {
		return GrantV2{}, errors.New("coordination v2 authenticated inviter or responder binding is invalid")
	}
	entry, ok := coordinatorEntryV4(inviteValue, s.id)
	if !ok || entry.PermitID != authorization.PermitID || entry.SessionID != authorization.SessionID || entry.Challenge == "" {
		return GrantV2{}, errors.New("coordination v2 Invite does not contain this coordinator permit")
	}
	if err := verifyParticipantAuthorizationV2(authorization, remote, s.id, inviteValue, acceptValue); err != nil {
		return GrantV2{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return GrantV2{}, ErrCoordinatorOptInRequired
	}
	s.pruneLocked(now)
	permit, ok := s.permits[authorization.PermitID]
	if !ok || permit.inviter != remote || permit.entry.SessionID != authorization.SessionID || permit.entry.Challenge != entry.Challenge || !permit.expiresAt.After(now) || permit.grantID != "" {
		return GrantV2{}, errors.New("coordination v2 permit is absent, expired, or already used")
	}
	if currentGeneration == 0 || permit.entry.NetworkGeneration != currentGeneration {
		return GrantV2{}, errors.New("coordination v2 permit belongs to a stale coordinator network generation")
	}
	if len(s.grants) >= V2MaxGrants {
		return GrantV2{}, errors.New("coordination v2 grant capacity is full")
	}
	grantID, err := randomTokenV2(16)
	if err != nil {
		return GrantV2{}, err
	}
	if _, exists := s.grants[grantID]; exists {
		return GrantV2{}, errors.New("coordination v2 grant identifier collision")
	}
	grant, err := newGrantV2(s.key, grantID, authorization, permit.entry.NetworkGeneration)
	if err != nil {
		return GrantV2{}, err
	}
	responder, err := peer.Decode(authorization.Responder)
	if err != nil {
		return GrantV2{}, errors.New("coordination v2 responder identity is invalid")
	}
	permit.grantID = grantID
	s.permits[authorization.PermitID] = permit
	s.grants[grantID] = v2Grant{value: grant, responder: responder, expiresAt: now.Add(V2GrantLifetime)}
	return grant, nil
}

// ValidateAuthorizationEnvelope verifies the inviter's signed confirmation
// and live permit before the caller accepts the larger Invite/Accept proof
// message that may contain candidate addresses.
func (s *GrantService) ValidateAuthorizationEnvelope(remote peer.ID, authorization ParticipantAuthorizationV2, now time.Time) error {
	if !s.Enabled() {
		return ErrCoordinatorOptInRequired
	}
	if now.IsZero() {
		now = time.Now()
	}
	if remote == "" || authorization.Protocol != string(ProtocolV2ID) || authorization.Coordinator != s.id.String() || authorization.Inviter != remote.String() || authorization.Inviter == authorization.Responder || !validHexTokenV2(authorization.SessionID, 16) || !validHexTokenV2(authorization.PermitID, 16) || !validHexTokenV2(authorization.InviteDigest, 32) || !validHexTokenV2(authorization.AcceptDigest, 32) {
		return errors.New("coordination v2 participant authorization envelope is invalid")
	}
	if _, err := peer.Decode(authorization.Responder); err != nil {
		return errors.New("coordination v2 authorized responder identity is invalid")
	}
	if err := verifySignedV2(authorization.PublicKey, authorization.Signature, remote, coordinationV2AuthorizationDomain, authorization.payload()); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pruneLocked(now)
	permit, ok := s.permits[authorization.PermitID]
	if !ok || permit.inviter != remote || permit.entry.SessionID != authorization.SessionID || !permit.expiresAt.After(now) || permit.grantID != "" {
		return errors.New("coordination v2 authorization does not match an active permit")
	}
	return nil
}

// ConsumeGrant redeems a signed grant once, only on the authenticated
// responder stream and while its permit's network generation is still current.
func (s *GrantService) ConsumeGrant(remote peer.ID, grant GrantV2, currentGeneration uint64, now time.Time) error {
	if !s.Enabled() {
		return ErrCoordinatorOptInRequired
	}
	if now.IsZero() {
		now = time.Now()
	}
	if err := VerifyGrantV2(grant, remote, s.id); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return ErrCoordinatorOptInRequired
	}
	s.pruneLocked(now)
	stored, ok := s.grants[grant.GrantID]
	if !ok || stored.consumed || stored.responder != remote || !stored.expiresAt.After(now) || stored.value.NetworkGeneration != currentGeneration || !sameGrantV2(stored.value, grant) {
		return errors.New("coordination v2 grant is absent, expired, mismatched, or already redeemed")
	}
	stored.consumed = true
	s.grants[grant.GrantID] = stored
	return nil
}

func (s *GrantService) pendingGrant(permitID string, responder peer.ID, now time.Time) (GrantV2, bool) {
	if s == nil || !s.Enabled() {
		return GrantV2{}, false
	}
	if now.IsZero() {
		now = time.Now()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return GrantV2{}, false
	}
	s.pruneLocked(now)
	for _, grant := range s.grants {
		if grant.value.PermitID == permitID && grant.responder == responder && !grant.consumed && grant.expiresAt.After(now) {
			return grant.value, true
		}
	}
	return GrantV2{}, false
}

func VerifyGrantV2(grant GrantV2, recipient, coordinator peer.ID) error {
	if grant.Protocol != string(ProtocolV2ID) || !validHexTokenV2(grant.GrantID, 16) || !validHexTokenV2(grant.SessionID, 16) || !validHexTokenV2(grant.PermitID, 16) || !validHexTokenV2(grant.InviteDigest, 32) || !validHexTokenV2(grant.AcceptDigest, 32) || grant.TTLMillis == 0 || time.Duration(grant.TTLMillis)*time.Millisecond > V2GrantLifetime || grant.NetworkGeneration == 0 || grant.Coordinator != coordinator.String() || grant.Responder != recipient.String() {
		return errors.New("coordination v2 grant scope or freshness is invalid")
	}
	if _, err := peer.Decode(grant.Inviter); err != nil {
		return errors.New("coordination v2 grant inviter identity is invalid")
	}
	return verifySignedV2(grant.PublicKey, grant.Signature, coordinator, coordinationV2GrantDomain, grant.payload())
}

// VerifyGrantForSessionV2 checks the coordinator allow-list and exact v4
// transcript before a recipient uses the signed grant.
func VerifyGrantForSessionV2(grant GrantV2, inviteValue invite.InteractiveInviteV4, acceptValue invite.InteractiveAcceptV4) error {
	if err := invite.VerifyInteractiveAcceptV4(acceptValue, inviteValue); err != nil {
		return err
	}
	coordinator, err := peer.Decode(grant.Coordinator)
	if err != nil {
		return errors.New("coordination v2 grant coordinator identity is invalid")
	}
	responder, err := peer.Decode(acceptValue.Responder)
	if err != nil {
		return errors.New("coordination v2 Accept responder identity is invalid")
	}
	entry, ok := coordinatorEntryV4(inviteValue, coordinator)
	if !ok || entry.PermitID != grant.PermitID || entry.SessionID != grant.SessionID {
		return errors.New("coordination v2 grant is not authorized by this Invite")
	}
	inviteDigest, err := digestInviteV4(inviteValue)
	if err != nil {
		return err
	}
	acceptDigest, err := digestAcceptV4(acceptValue)
	if err != nil {
		return err
	}
	if grant.SessionID != inviteValue.SessionID || grant.Inviter != inviteValue.Initiator || grant.Responder != acceptValue.Responder || grant.InviteDigest != inviteDigest || grant.AcceptDigest != acceptDigest {
		return errors.New("coordination v2 grant does not bind this Invite and Accept")
	}
	return VerifyGrantV2(grant, responder, coordinator)
}

func verifyParticipantAuthorizationV2(a ParticipantAuthorizationV2, remote, coordinator peer.ID, inviteValue invite.InteractiveInviteV4, acceptValue invite.InteractiveAcceptV4) error {
	inviteDigest, err := digestInviteV4(inviteValue)
	if err != nil {
		return err
	}
	acceptDigest, err := digestAcceptV4(acceptValue)
	if err != nil {
		return err
	}
	if a.Protocol != string(ProtocolV2ID) || a.SessionID != inviteValue.SessionID || a.Coordinator != coordinator.String() || a.PermitID == "" || a.Inviter != remote.String() || a.Inviter != inviteValue.Initiator || a.Responder != acceptValue.Responder || a.InviteDigest != inviteDigest || a.AcceptDigest != acceptDigest {
		return errors.New("coordination v2 authorization transcript binding is invalid")
	}
	return verifySignedV2(a.PublicKey, a.Signature, remote, coordinationV2AuthorizationDomain, a.payload())
}

func newGrantV2(key libcrypto.PrivKey, grantID string, a ParticipantAuthorizationV2, generation uint64) (GrantV2, error) {
	id, err := peer.IDFromPrivateKey(key)
	if err != nil {
		return GrantV2{}, err
	}
	publicKey, err := libcrypto.MarshalPublicKey(key.GetPublic())
	if err != nil {
		return GrantV2{}, err
	}
	g := GrantV2{Protocol: string(ProtocolV2ID), GrantID: grantID, SessionID: a.SessionID, Coordinator: id.String(), PermitID: a.PermitID, Inviter: a.Inviter, Responder: a.Responder, InviteDigest: a.InviteDigest, AcceptDigest: a.AcceptDigest, NetworkGeneration: generation, TTLMillis: uint32(V2GrantLifetime / time.Millisecond), PublicKey: publicKey}
	body, err := json.Marshal(g.payload())
	if err != nil {
		return GrantV2{}, err
	}
	g.Signature, err = key.Sign(append([]byte(coordinationV2GrantDomain), body...))
	return g, err
}

func verifySignedV2(publicKey, signature []byte, expected peer.ID, domain string, payload any) error {
	if len(publicKey) == 0 || len(publicKey) > 512 || len(signature) == 0 || len(signature) > 512 {
		return errors.New("coordination v2 key or signature size is invalid")
	}
	key, err := libcrypto.UnmarshalPublicKey(publicKey)
	if err != nil {
		return errors.New("coordination v2 public key is invalid")
	}
	id, err := peer.IDFromPublicKey(key)
	if err != nil || id != expected {
		return errors.New("coordination v2 key does not match authenticated identity")
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	valid, err := key.Verify(append([]byte(domain), body...), signature)
	if err != nil || !valid {
		return errors.New("coordination v2 signature is invalid")
	}
	return nil
}

func digestInviteV4(value invite.InteractiveInviteV4) (string, error) {
	body, err := invite.CanonicalInteractiveInviteV4(value)
	if err != nil {
		return "", err
	}
	return digestBytesV2(body), nil
}

func digestAcceptV4(value invite.InteractiveAcceptV4) (string, error) {
	body, err := invite.CanonicalInteractiveAcceptV4(value)
	if err != nil {
		return "", err
	}
	return digestBytesV2(body), nil
}

func digestBytesV2(body []byte) string {
	sum := sha256.Sum256(body)
	return hex.EncodeToString(sum[:])
}

func coordinatorEntryV4(value invite.InteractiveInviteV4, id peer.ID) (invite.InteractiveCoordinatorEntryV4, bool) {
	for _, entry := range value.Coordinators {
		if entry.Coordinator == id.String() {
			return entry, true
		}
	}
	return invite.InteractiveCoordinatorEntryV4{}, false
}

func (s *GrantService) permitCountLocked(id peer.ID) int {
	count := 0
	for _, permit := range s.permits {
		if permit.inviter == id {
			count++
		}
	}
	return count
}

func (s *GrantService) pruneLocked(now time.Time) {
	for id, permit := range s.permits {
		if !permit.expiresAt.After(now) {
			delete(s.permits, id)
		}
	}
	for id, grant := range s.grants {
		if !grant.expiresAt.After(now) || grant.consumed {
			delete(s.grants, id)
		}
	}
}

func randomTokenV2(bytes int) (string, error) {
	value := make([]byte, bytes)
	if _, err := rand.Read(value); err != nil {
		return "", err
	}
	return hex.EncodeToString(value), nil
}

func validHexTokenV2(value string, bytes int) bool {
	if len(value) != bytes*2 || value != strings.ToLower(value) {
		return false
	}
	_, err := hex.DecodeString(value)
	return err == nil
}

func sameGrantV2(left, right GrantV2) bool {
	a, errA := json.Marshal(left)
	b, errB := json.Marshal(right)
	return errA == nil && errB == nil && string(a) == string(b)
}

func sameAuthorizationV2(left, right ParticipantAuthorizationV2) bool {
	a, errA := json.Marshal(left)
	b, errB := json.Marshal(right)
	return errA == nil && errB == nil && string(a) == string(b)
}
