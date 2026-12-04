package invite

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"strings"
	"time"

	libcrypto "github.com/libp2p/go-libp2p/core/crypto"
	"github.com/libp2p/go-libp2p/core/peer"
)

const (
	InteractiveSessionV2Schema         = 2
	InteractiveSessionV2MaxLifetime    = 90 * time.Minute
	InteractiveInteractionTimeout      = 20 * time.Minute
	InteractiveConnectivityWindow      = 60 * time.Second
	InteractiveCandidateUpdateMaxAge   = 20 * time.Minute
	interactiveV2URIPath               = "prnlconnect://session/v2/"
	interactiveV2InviteDomain          = "PRNL CONNECT Interactive Invite v2\x00"
	interactiveV2AcceptDomain          = "PRNL CONNECT Interactive Accept v2\x00"
	interactiveV2CandidateUpdateDomain = "PRNL CONNECT Interactive Candidate Update v2\x00"
)

// InteractiveInviteV2 opts in to one-time connectivity checks for this signed
// session. Its candidate set remains subject to its original signed expiry.
type InteractiveInviteV2 struct {
	SchemaVersion int                       `json:"schema"`
	SessionID     string                    `json:"session_id"`
	IssuedAt      int64                     `json:"issued_at_unix_ms"`
	ExpiresAt     int64                     `json:"expires_at_unix_ms"`
	State         InteractiveCandidateState `json:"state"`
	Preauthorized bool                      `json:"preauthorized"`
	PublicKey     []byte                    `json:"public_key"`
	Signature     []byte                    `json:"signature"`
}

type interactiveInviteV2Payload struct {
	SchemaVersion int                       `json:"schema"`
	SessionID     string                    `json:"session_id"`
	IssuedAt      int64                     `json:"issued_at_unix_ms"`
	ExpiresAt     int64                     `json:"expires_at_unix_ms"`
	State         InteractiveCandidateState `json:"state"`
	Preauthorized bool                      `json:"preauthorized"`
	PublicKey     []byte                    `json:"public_key"`
}

func (v InteractiveInviteV2) payload() interactiveInviteV2Payload {
	return interactiveInviteV2Payload{v.SchemaVersion, v.SessionID, v.IssuedAt, v.ExpiresAt, v.State, v.Preauthorized, v.PublicKey}
}

// InteractiveAcceptV2 is the responder's explicit approval for the exact
// Invite and candidate checks. It removes the separate Confirm handoff only
// for v2 sessions; v1 remains unchanged.
type InteractiveAcceptV2 struct {
	SchemaVersion int                       `json:"schema"`
	SessionID     string                    `json:"session_id"`
	InviteDigest  string                    `json:"invite_sha256"`
	Initiator     string                    `json:"initiator_peer_id"`
	Responder     string                    `json:"responder_peer_id"`
	IssuedAt      int64                     `json:"issued_at_unix_ms"`
	ExpiresAt     int64                     `json:"expires_at_unix_ms"`
	State         InteractiveCandidateState `json:"state"`
	Consent       bool                      `json:"consent"`
	PublicKey     []byte                    `json:"public_key"`
	Signature     []byte                    `json:"signature"`
}

type interactiveAcceptV2Payload struct {
	SchemaVersion int                       `json:"schema"`
	SessionID     string                    `json:"session_id"`
	InviteDigest  string                    `json:"invite_sha256"`
	Initiator     string                    `json:"initiator_peer_id"`
	Responder     string                    `json:"responder_peer_id"`
	IssuedAt      int64                     `json:"issued_at_unix_ms"`
	ExpiresAt     int64                     `json:"expires_at_unix_ms"`
	State         InteractiveCandidateState `json:"state"`
	Consent       bool                      `json:"consent"`
	PublicKey     []byte                    `json:"public_key"`
}

func (v InteractiveAcceptV2) payload() interactiveAcceptV2Payload {
	return interactiveAcceptV2Payload{v.SchemaVersion, v.SessionID, v.InviteDigest, v.Initiator, v.Responder, v.IssuedAt, v.ExpiresAt, v.State, v.Consent, v.PublicKey}
}

// InteractiveCandidateUpdateV2 replaces only the sender's candidate state in
// a live logical session. It binds the update to the immutable Invite/Accept
// transcript, participant identities, sequence number, and its own expiry.
type InteractiveCandidateUpdateV2 struct {
	SchemaVersion  int                       `json:"schema"`
	SessionID      string                    `json:"session_id"`
	TranscriptHash string                    `json:"transcript_sha256"`
	Sender         string                    `json:"sender_peer_id"`
	Recipient      string                    `json:"recipient_peer_id"`
	Sequence       uint64                    `json:"sequence"`
	IssuedAt       int64                     `json:"issued_at_unix_ms"`
	ExpiresAt      int64                     `json:"expires_at_unix_ms"`
	State          InteractiveCandidateState `json:"state"`
	PublicKey      []byte                    `json:"public_key"`
	Signature      []byte                    `json:"signature"`
}

type interactiveCandidateUpdateV2Payload struct {
	SchemaVersion  int                       `json:"schema"`
	SessionID      string                    `json:"session_id"`
	TranscriptHash string                    `json:"transcript_sha256"`
	Sender         string                    `json:"sender_peer_id"`
	Recipient      string                    `json:"recipient_peer_id"`
	Sequence       uint64                    `json:"sequence"`
	IssuedAt       int64                     `json:"issued_at_unix_ms"`
	ExpiresAt      int64                     `json:"expires_at_unix_ms"`
	State          InteractiveCandidateState `json:"state"`
	PublicKey      []byte                    `json:"public_key"`
}

func (v InteractiveCandidateUpdateV2) payload() interactiveCandidateUpdateV2Payload {
	return interactiveCandidateUpdateV2Payload{v.SchemaVersion, v.SessionID, v.TranscriptHash, v.Sender, v.Recipient, v.Sequence, v.IssuedAt, v.ExpiresAt, v.State, v.PublicKey}
}

func NewInteractiveInviteV2(key libcrypto.PrivKey, advanced AdvancedInvite, revision uint64, now time.Time) (InteractiveInviteV2, error) {
	if now.IsZero() {
		now = time.Now()
	}
	if err := VerifyAdvancedInvite(advanced, now); err != nil {
		return InteractiveInviteV2{}, fmt.Errorf("verify Advanced Invite candidates: %w", err)
	}
	if key == nil {
		return InteractiveInviteV2{}, errors.New("identity key is required")
	}
	id, err := peer.IDFromPrivateKey(key)
	if err != nil || id.String() != advanced.PeerID {
		return InteractiveInviteV2{}, errors.New("interactive Invite identity does not match its candidate owner")
	}
	sessionID, err := NewInteractiveSessionID()
	if err != nil {
		return InteractiveInviteV2{}, err
	}
	state := InteractiveCandidateState{PeerID: advanced.PeerID, NetworkID: advanced.NetworkID, AppVersion: advanced.AppVersion,
		Protocols: cloneStrings(advanced.Protocols), Transports: cloneStrings(advanced.Transports),
		Capabilities: cloneStrings(advanced.Capabilities), ProxyProtocols: cloneStrings(advanced.ProxyProtocols),
		Revision: revision, NetworkEpoch: advanced.NetworkEpoch, Candidates: cloneInviteCandidates(advanced.Candidates)}
	expires := now.Add(InteractiveSessionV2MaxLifetime)
	for i := range state.Candidates {
		if state.Candidates[i].ExpiresAt > expires.UnixMilli() {
			state.Candidates[i].ExpiresAt = expires.UnixMilli()
		}
	}
	return SignInteractiveInviteV2(key, sessionID, state, now, expires, true)
}

// SignInteractiveInviteV2 is exposed for deterministic tests and local callers
// that already own a validated candidate state.
func SignInteractiveInviteV2(key libcrypto.PrivKey, sessionID string, state InteractiveCandidateState, now, expires time.Time, preauthorized bool) (InteractiveInviteV2, error) {
	if key == nil {
		return InteractiveInviteV2{}, errors.New("identity key is required")
	}
	if now.IsZero() {
		now = time.Now()
	}
	if expires.IsZero() {
		expires = now.Add(InteractiveSessionV2MaxLifetime)
	}
	if err := validateInteractiveV2Envelope(sessionID, now, expires, now); err != nil {
		return InteractiveInviteV2{}, err
	}
	if err := validateInteractiveState(state, now, expires, now, true); err != nil {
		return InteractiveInviteV2{}, err
	}
	id, err := peer.IDFromPrivateKey(key)
	if err != nil || state.PeerID != id.String() {
		return InteractiveInviteV2{}, errors.New("interactive Invite candidate state does not match its signer")
	}
	publicKey, err := libcrypto.MarshalPublicKey(key.GetPublic())
	if err != nil {
		return InteractiveInviteV2{}, err
	}
	value := InteractiveInviteV2{SchemaVersion: InteractiveSessionV2Schema, SessionID: sessionID,
		IssuedAt: now.UnixMilli(), ExpiresAt: expires.UnixMilli(), State: state, Preauthorized: preauthorized, PublicKey: publicKey}
	body, err := json.Marshal(value.payload())
	if err != nil {
		return InteractiveInviteV2{}, err
	}
	value.Signature, err = key.Sign(append([]byte(interactiveV2InviteDomain), body...))
	if err != nil {
		return InteractiveInviteV2{}, fmt.Errorf("sign interactive Invite v2: %w", err)
	}
	return value, nil
}

func VerifyInteractiveInviteV2(value InteractiveInviteV2, now time.Time) error {
	if now.IsZero() {
		now = time.Now()
	}
	issued, expires := time.UnixMilli(value.IssuedAt), time.UnixMilli(value.ExpiresAt)
	if value.SchemaVersion != InteractiveSessionV2Schema {
		return fmt.Errorf("unsupported interactive session schema %d", value.SchemaVersion)
	}
	if err := validateInteractiveV2Envelope(value.SessionID, issued, expires, now); err != nil {
		return err
	}
	// Signature and structural validation remain valid after the embedded
	// candidates age out. Dial eligibility is checked separately at use time.
	if err := validateInteractiveState(value.State, issued, expires, now, false); err != nil {
		return err
	}
	return verifyInteractiveSignature(value.PublicKey, value.Signature, value.State.PeerID, interactiveV2InviteDomain, value.payload())
}

func NewInteractiveAcceptV2(key libcrypto.PrivKey, original InteractiveInviteV2, state InteractiveCandidateState, now time.Time) (InteractiveAcceptV2, error) {
	if key == nil {
		return InteractiveAcceptV2{}, errors.New("identity key is required")
	}
	if now.IsZero() {
		now = time.Now()
	}
	if err := VerifyInteractiveInviteV2(original, now); err != nil {
		return InteractiveAcceptV2{}, err
	}
	if now.After(time.UnixMilli(original.IssuedAt).Add(InteractiveInteractionTimeout)) {
		return InteractiveAcceptV2{}, fmt.Errorf("%w: Invite accept deadline expired; create a fresh session", ErrSessionExpired)
	}
	id, err := peer.IDFromPrivateKey(key)
	if err != nil || id.String() == original.State.PeerID {
		return InteractiveAcceptV2{}, errors.New("Accept identity must be a different valid participant")
	}
	if err := validateInteractiveState(state, now, time.UnixMilli(original.ExpiresAt), now, true); err != nil {
		return InteractiveAcceptV2{}, err
	}
	if state.PeerID != id.String() {
		return InteractiveAcceptV2{}, errors.New("Accept candidate state does not match the responder identity")
	}
	if !interactiveStateHasWindow(state, now, InteractiveConnectivityWindow) {
		return InteractiveAcceptV2{}, errors.New("responder candidates do not remain fresh for the connectivity window")
	}
	publicKey, err := libcrypto.MarshalPublicKey(key.GetPublic())
	if err != nil {
		return InteractiveAcceptV2{}, err
	}
	digest, err := digestInteractive(original)
	if err != nil {
		return InteractiveAcceptV2{}, err
	}
	value := InteractiveAcceptV2{SchemaVersion: InteractiveSessionV2Schema, SessionID: original.SessionID,
		InviteDigest: digest, Initiator: original.State.PeerID, Responder: state.PeerID,
		IssuedAt: now.UnixMilli(), ExpiresAt: original.ExpiresAt, State: state, Consent: true, PublicKey: publicKey}
	body, err := json.Marshal(value.payload())
	if err != nil {
		return InteractiveAcceptV2{}, err
	}
	value.Signature, err = key.Sign(append([]byte(interactiveV2AcceptDomain), body...))
	if err != nil {
		return InteractiveAcceptV2{}, fmt.Errorf("sign interactive Accept v2: %w", err)
	}
	return value, nil
}

func VerifyInteractiveAcceptV2(value InteractiveAcceptV2, original InteractiveInviteV2, now time.Time) error {
	return verifyInteractiveAcceptV2(value, original, now, true)
}

// verifyInteractiveAcceptV2 validates the signed transcript. The interactive
// deadline applies when the recipient imports the Accept; later candidate
// refreshes may still refer to this immutable Accept until the session expires.
func verifyInteractiveAcceptV2(value InteractiveAcceptV2, original InteractiveInviteV2, now time.Time, checkInteractionDeadline bool) error {
	if now.IsZero() {
		now = time.Now()
	}
	if err := VerifyInteractiveInviteV2(original, now); err != nil {
		return err
	}
	issued, expires := time.UnixMilli(value.IssuedAt), time.UnixMilli(value.ExpiresAt)
	if value.SchemaVersion != InteractiveSessionV2Schema || value.SessionID != original.SessionID || value.Initiator != original.State.PeerID || value.Responder == value.Initiator {
		return errors.New("Accept participant or session binding does not match the Invite")
	}
	if value.IssuedAt < original.IssuedAt || value.IssuedAt > time.UnixMilli(original.IssuedAt).Add(InteractiveInteractionTimeout).UnixMilli() || value.ExpiresAt != original.ExpiresAt {
		return errors.New("Accept is outside the signed Invite interaction deadline")
	}
	if err := validateInteractiveV2Envelope(value.SessionID, issued, expires, now); err != nil {
		return err
	}
	if checkInteractionDeadline && !now.Before(issued.Add(InteractiveInteractionTimeout)) {
		return fmt.Errorf("%w: Accept import deadline expired; request a fresh signed candidate update", ErrSessionExpired)
	}
	digest, err := digestInteractive(original)
	if err != nil || digest != value.InviteDigest {
		return errors.New("Accept is not bound to this exact Invite")
	}
	if !value.Consent || value.State.PeerID != value.Responder {
		return errors.New("Accept lacks explicit responder consent or candidate identity binding")
	}
	if err := validateInteractiveState(value.State, issued, expires, now, false); err != nil {
		return err
	}
	return verifyInteractiveSignature(value.PublicKey, value.Signature, value.Responder, interactiveV2AcceptDomain, value.payload())
}

func NewInteractiveCandidateUpdateV2(key libcrypto.PrivKey, original InteractiveInviteV2, answer InteractiveAcceptV2, sequence uint64, state InteractiveCandidateState, now time.Time) (InteractiveCandidateUpdateV2, error) {
	if key == nil {
		return InteractiveCandidateUpdateV2{}, errors.New("identity key is required")
	}
	if now.IsZero() {
		now = time.Now()
	}
	if err := verifyInteractiveAcceptV2(answer, original, now, false); err != nil {
		return InteractiveCandidateUpdateV2{}, err
	}
	id, err := peer.IDFromPrivateKey(key)
	if err != nil || (id.String() != original.State.PeerID && id.String() != answer.Responder) {
		return InteractiveCandidateUpdateV2{}, errors.New("candidate update signer is not a participant in this session")
	}
	if sequence == 0 {
		return InteractiveCandidateUpdateV2{}, errors.New("candidate update sequence must be positive")
	}
	updateExpires := earlierTime(time.UnixMilli(original.ExpiresAt), now.Add(InteractiveCandidateUpdateMaxAge))
	state = cloneInteractiveStateValue(state)
	for i := range state.Candidates {
		if state.Candidates[i].ExpiresAt > updateExpires.UnixMilli() {
			state.Candidates[i].ExpiresAt = updateExpires.UnixMilli()
		}
	}
	if err := validateInteractiveState(state, now, updateExpires, now, true); err != nil {
		return InteractiveCandidateUpdateV2{}, err
	}
	if state.PeerID != id.String() || !interactiveStateHasWindow(state, now, InteractiveConnectivityWindow) {
		return InteractiveCandidateUpdateV2{}, errors.New("candidate update state must belong to the signer and contain a fresh endpoint")
	}
	recipient := answer.Responder
	if id.String() == answer.Responder {
		recipient = original.State.PeerID
	}
	transcript, err := interactiveV2TranscriptHash(original, answer)
	if err != nil {
		return InteractiveCandidateUpdateV2{}, err
	}
	publicKey, err := libcrypto.MarshalPublicKey(key.GetPublic())
	if err != nil {
		return InteractiveCandidateUpdateV2{}, err
	}
	expires := updateExpires
	value := InteractiveCandidateUpdateV2{SchemaVersion: InteractiveSessionV2Schema, SessionID: original.SessionID,
		TranscriptHash: transcript, Sender: id.String(), Recipient: recipient, Sequence: sequence,
		IssuedAt: now.UnixMilli(), ExpiresAt: expires.UnixMilli(), State: state, PublicKey: publicKey}
	body, err := json.Marshal(value.payload())
	if err != nil {
		return InteractiveCandidateUpdateV2{}, err
	}
	value.Signature, err = key.Sign(append([]byte(interactiveV2CandidateUpdateDomain), body...))
	if err != nil {
		return InteractiveCandidateUpdateV2{}, fmt.Errorf("sign interactive candidate update: %w", err)
	}
	return value, nil
}

func cloneInteractiveStateValue(state InteractiveCandidateState) InteractiveCandidateState {
	state.Protocols = cloneStrings(state.Protocols)
	state.Transports = cloneStrings(state.Transports)
	state.Capabilities = cloneStrings(state.Capabilities)
	state.ProxyProtocols = cloneStrings(state.ProxyProtocols)
	state.Candidates = cloneInviteCandidates(state.Candidates)
	return state
}

func VerifyInteractiveCandidateUpdateV2(value InteractiveCandidateUpdateV2, original InteractiveInviteV2, answer InteractiveAcceptV2, expectedLocal peer.ID, now time.Time) error {
	if now.IsZero() {
		now = time.Now()
	}
	if err := verifyInteractiveAcceptV2(answer, original, now, false); err != nil {
		return err
	}
	if value.SchemaVersion != InteractiveSessionV2Schema || value.SessionID != original.SessionID || value.Sequence == 0 {
		return errors.New("candidate update schema, session, or sequence is invalid")
	}
	if (value.Sender != original.State.PeerID && value.Sender != answer.Responder) || value.Sender == value.Recipient {
		return errors.New("candidate update participant binding is invalid")
	}
	wantRecipient := answer.Responder
	if value.Sender == answer.Responder {
		wantRecipient = original.State.PeerID
	}
	if value.Recipient != wantRecipient || expectedLocal != "" && expectedLocal.String() != value.Recipient {
		return errors.New("candidate update is addressed to a different participant")
	}
	issued, expires := time.UnixMilli(value.IssuedAt), time.UnixMilli(value.ExpiresAt)
	if value.IssuedAt < answer.IssuedAt {
		return errors.New("candidate update predates the accepted session transcript")
	}
	if err := validateInteractiveV2Envelope(value.SessionID, issued, expires, now); err != nil {
		return err
	}
	if expires.After(time.UnixMilli(original.ExpiresAt)) || expires.Sub(issued) > InteractiveCandidateUpdateMaxAge {
		return errors.New("candidate update expiry exceeds its session bounds")
	}
	transcript, err := interactiveV2TranscriptHash(original, answer)
	if err != nil || transcript != value.TranscriptHash {
		return errors.New("candidate update does not bind the exact Invite/Accept transcript")
	}
	if value.State.PeerID != value.Sender {
		return errors.New("candidate update state does not match its signer")
	}
	if err := validateInteractiveState(value.State, issued, expires, now, false); err != nil {
		return err
	}
	return verifyInteractiveSignature(value.PublicKey, value.Signature, value.Sender, interactiveV2CandidateUpdateDomain, value.payload())
}

func FormatInteractiveInviteV2URI(value InteractiveInviteV2) (string, error) {
	if err := VerifyInteractiveInviteV2(value, time.UnixMilli(value.IssuedAt)); err != nil {
		return "", err
	}
	return formatInteractiveV2URI("invite", value)
}

func ParseInteractiveInviteV2URI(raw string, now time.Time) (InteractiveInviteV2, error) {
	var value InteractiveInviteV2
	if err := parseInteractiveV2URI(raw, "invite", &value); err != nil {
		return value, err
	}
	if err := VerifyInteractiveInviteV2(value, now); err != nil {
		return InteractiveInviteV2{}, err
	}
	return value, nil
}

func FormatInteractiveAcceptV2URI(value InteractiveAcceptV2, original InteractiveInviteV2) (string, error) {
	if err := VerifyInteractiveAcceptV2(value, original, time.UnixMilli(value.IssuedAt)); err != nil {
		return "", err
	}
	return formatInteractiveV2URI("accept", value)
}

func DecodeInteractiveAcceptV2URI(raw string) (InteractiveAcceptV2, error) {
	var value InteractiveAcceptV2
	if err := parseInteractiveV2URI(raw, "accept", &value); err != nil {
		return value, err
	}
	return value, nil
}

func FormatInteractiveCandidateUpdateV2URI(value InteractiveCandidateUpdateV2, original InteractiveInviteV2, answer InteractiveAcceptV2) (string, error) {
	if err := VerifyInteractiveCandidateUpdateV2(value, original, answer, "", time.UnixMilli(value.IssuedAt)); err != nil {
		return "", err
	}
	return formatInteractiveV2URI("candidate-update", value)
}

func DecodeInteractiveCandidateUpdateV2URI(raw string) (InteractiveCandidateUpdateV2, error) {
	var value InteractiveCandidateUpdateV2
	if err := parseInteractiveV2URI(raw, "candidate-update", &value); err != nil {
		return value, err
	}
	return value, nil
}

func InteractiveV2MessageType(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "prnlconnect" || u.Host != "session" || !strings.HasPrefix(u.Path, "/v2/") {
		return ""
	}
	parts := strings.Split(strings.TrimPrefix(u.Path, "/v2/"), "/")
	if len(parts) != 2 {
		return ""
	}
	switch parts[0] {
	case "invite", "accept", "candidate-update":
		return parts[0]
	default:
		return ""
	}
}

func formatInteractiveV2URI(kind string, value any) (string, error) {
	body, err := json.Marshal(value)
	if err != nil {
		return "", err
	}
	raw := interactiveV2URIPath + kind + "/" + base64.RawURLEncoding.EncodeToString(body)
	if len(raw) > InteractiveSessionMaxBytes {
		return "", fmt.Errorf("interactive %s v2 exceeds %d bytes", kind, InteractiveSessionMaxBytes)
	}
	return raw, nil
}

func parseInteractiveV2URI(raw, kind string, target any) error {
	if len(raw) == 0 || len(raw) > InteractiveSessionMaxBytes || strings.TrimSpace(raw) != raw {
		return fmt.Errorf("interactive URI must be between 1 and %d bytes", InteractiveSessionMaxBytes)
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "prnlconnect" || u.Host != "session" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.RawPath != "" {
		return errors.New("expected prnlconnect://session/v2/<invite|accept|candidate-update>/<payload>")
	}
	path := strings.TrimPrefix(u.Path, "/v2/")
	prefix := kind + "/"
	if !strings.HasPrefix(path, prefix) || strings.Contains(strings.TrimPrefix(path, prefix), "/") {
		return errors.New("interactive v2 message type does not match its URI")
	}
	body, err := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(path, prefix))
	if err != nil || len(body) == 0 || len(body) > InteractiveSessionMaxBytes {
		return errors.New("interactive v2 payload is malformed or oversized")
	}
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return fmt.Errorf("decode interactive %s v2: %w", kind, err)
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return errors.New("interactive v2 message contains trailing JSON data")
	}
	canonical, err := json.Marshal(target)
	if err != nil || !bytes.Equal(canonical, body) {
		return errors.New("interactive v2 message JSON is not canonical")
	}
	return nil
}

func validateInteractiveV2Envelope(session string, issued, expires, now time.Time) error {
	if err := validateSessionID(session); err != nil {
		return err
	}
	if issued.IsZero() || expires.IsZero() || !expires.After(issued) || expires.Sub(issued) > InteractiveSessionV2MaxLifetime {
		return errors.New("interactive v2 session has an invalid lifetime")
	}
	if now.IsZero() {
		now = time.Now()
	}
	if issued.After(now.Add(interactiveClockSkew)) || now.Before(issued.Add(-interactiveClockSkew)) {
		if issued.After(now.Add(interactiveClockSkew)) {
			return fmt.Errorf("%w: interactive v2 message clock is outside the allowed skew", ErrIssuedInFuture)
		}
		return fmt.Errorf("%w: local clock is too far behind the interactive v2 message", ErrClockUncertain)
	}
	if !now.Before(expires) {
		return fmt.Errorf("%w: interactive v2 session has expired", ErrSessionExpired)
	}
	return nil
}

func interactiveStateHasWindow(state InteractiveCandidateState, now time.Time, window time.Duration) bool {
	for _, candidate := range state.Candidates {
		if time.UnixMilli(candidate.ExpiresAt).Sub(now) >= window {
			return true
		}
	}
	return false
}

func interactiveV2TranscriptHash(inviteValue InteractiveInviteV2, acceptValue InteractiveAcceptV2) (string, error) {
	body, err := json.Marshal(struct {
		Invite InteractiveInviteV2 `json:"invite"`
		Accept InteractiveAcceptV2 `json:"accept"`
	}{inviteValue, acceptValue})
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(body)
	return hex.EncodeToString(sum[:]), nil
}

func cloneStrings(values []string) []string {
	if values == nil {
		return []string{}
	}
	return append([]string{}, values...)
}

func cloneInviteCandidates(values []InviteCandidate) []InviteCandidate {
	if values == nil {
		return []InviteCandidate{}
	}
	return append([]InviteCandidate{}, values...)
}
