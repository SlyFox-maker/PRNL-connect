package invite

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"time"
	"unicode"

	libcrypto "github.com/libp2p/go-libp2p/core/crypto"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/multiformats/go-multiaddr"
	"github.com/pornaul/pornaul/internal/netpolicy"
)

const (
	InteractiveSessionSchema   = 1
	InteractiveSessionMaxBytes = 32 << 10
	InteractiveSessionMaxPeers = 16
	InteractiveSessionLifetime = 10 * time.Minute
	InteractiveNetworkID       = "pornaul-main"
	interactiveClockSkew       = 2 * time.Minute
	interactiveURIPath         = "prnlconnect://session/v1/"
)

const (
	interactiveInviteDomain  = "PRNL CONNECT Interactive Invite v1\x00"
	interactiveAcceptDomain  = "PRNL CONNECT Interactive Accept v1\x00"
	interactiveConfirmDomain = "PRNL CONNECT Interactive Confirm v1\x00"
)

// InteractiveCandidateState is a signed, short-lived snapshot of one peer's
// dial candidates. Candidate claims are hints; only a successful libp2p dial
// authenticates the destination and establishes a live connection.
type InteractiveCandidateState struct {
	PeerID         string            `json:"peer_id"`
	NetworkID      string            `json:"network_id"`
	AppVersion     string            `json:"app_version"`
	Protocols      []string          `json:"protocols"`
	Transports     []string          `json:"transports"`
	Capabilities   []string          `json:"capabilities"`
	ProxyProtocols []string          `json:"proxy_protocols"`
	Revision       uint64            `json:"revision"`
	NetworkEpoch   uint64            `json:"network_epoch"`
	Candidates     []InviteCandidate `json:"candidates"`
	Diagnostic     bool              `json:"diagnostic_local,omitempty"`
}

// InteractiveInvite starts an out-of-band, bilateral candidate exchange.
// Its signature is domain-separated from both Advanced Invite v2 and the
// other interactive message types.
type InteractiveInvite struct {
	SchemaVersion int                       `json:"schema"`
	SessionID     string                    `json:"session_id"`
	IssuedAt      int64                     `json:"issued_at_unix_ms"`
	ExpiresAt     int64                     `json:"expires_at_unix_ms"`
	State         InteractiveCandidateState `json:"state"`
	PublicKey     []byte                    `json:"public_key"`
	Signature     []byte                    `json:"signature"`
}

type interactiveInvitePayload struct {
	SchemaVersion int                       `json:"schema"`
	SessionID     string                    `json:"session_id"`
	IssuedAt      int64                     `json:"issued_at_unix_ms"`
	ExpiresAt     int64                     `json:"expires_at_unix_ms"`
	State         InteractiveCandidateState `json:"state"`
	PublicKey     []byte                    `json:"public_key"`
}

func (v InteractiveInvite) payload() interactiveInvitePayload {
	return interactiveInvitePayload{v.SchemaVersion, v.SessionID, v.IssuedAt, v.ExpiresAt, v.State, v.PublicKey}
}

// InteractiveAccept binds the responder's independently signed candidates to
// the exact Invite envelope and both participant identities.
type InteractiveAccept struct {
	SchemaVersion int                       `json:"schema"`
	SessionID     string                    `json:"session_id"`
	InviteDigest  string                    `json:"invite_sha256"`
	Initiator     string                    `json:"initiator_peer_id"`
	Responder     string                    `json:"responder_peer_id"`
	IssuedAt      int64                     `json:"issued_at_unix_ms"`
	ExpiresAt     int64                     `json:"expires_at_unix_ms"`
	State         InteractiveCandidateState `json:"state"`
	PublicKey     []byte                    `json:"public_key"`
	Signature     []byte                    `json:"signature"`
}

type interactiveAcceptPayload struct {
	SchemaVersion int                       `json:"schema"`
	SessionID     string                    `json:"session_id"`
	InviteDigest  string                    `json:"invite_sha256"`
	Initiator     string                    `json:"initiator_peer_id"`
	Responder     string                    `json:"responder_peer_id"`
	IssuedAt      int64                     `json:"issued_at_unix_ms"`
	ExpiresAt     int64                     `json:"expires_at_unix_ms"`
	State         InteractiveCandidateState `json:"state"`
	PublicKey     []byte                    `json:"public_key"`
}

func (v InteractiveAccept) payload() interactiveAcceptPayload {
	return interactiveAcceptPayload{v.SchemaVersion, v.SessionID, v.InviteDigest, v.Initiator, v.Responder, v.IssuedAt, v.ExpiresAt, v.State, v.PublicKey}
}

// InteractiveConfirm carries the exact signed Invite and Accept. It lets the
// responder verify the initiator's explicit request to begin bounded checks
// without a connected coordinator or a synchronized wall-clock schedule.
type InteractiveConfirm struct {
	SchemaVersion int               `json:"schema"`
	SessionID     string            `json:"session_id"`
	InviteDigest  string            `json:"invite_sha256"`
	AcceptDigest  string            `json:"accept_sha256"`
	Initiator     string            `json:"initiator_peer_id"`
	Responder     string            `json:"responder_peer_id"`
	IssuedAt      int64             `json:"issued_at_unix_ms"`
	ExpiresAt     int64             `json:"expires_at_unix_ms"`
	Invite        InteractiveInvite `json:"invite"`
	Accept        InteractiveAccept `json:"accept"`
	PublicKey     []byte            `json:"public_key"`
	Signature     []byte            `json:"signature"`
}

type interactiveConfirmPayload struct {
	SchemaVersion int               `json:"schema"`
	SessionID     string            `json:"session_id"`
	InviteDigest  string            `json:"invite_sha256"`
	AcceptDigest  string            `json:"accept_sha256"`
	Initiator     string            `json:"initiator_peer_id"`
	Responder     string            `json:"responder_peer_id"`
	IssuedAt      int64             `json:"issued_at_unix_ms"`
	ExpiresAt     int64             `json:"expires_at_unix_ms"`
	Invite        InteractiveInvite `json:"invite"`
	Accept        InteractiveAccept `json:"accept"`
	PublicKey     []byte            `json:"public_key"`
}

func (v InteractiveConfirm) payload() interactiveConfirmPayload {
	return interactiveConfirmPayload{v.SchemaVersion, v.SessionID, v.InviteDigest, v.AcceptDigest, v.Initiator, v.Responder, v.IssuedAt, v.ExpiresAt, v.Invite, v.Accept, v.PublicKey}
}

// InteractiveSession is a bounded local-only state summary. It is never
// written to the peer registry or gossiped.
type InteractiveSession struct {
	ID                         string    `json:"id"`
	ProtocolVersion            int       `json:"protocol_version,omitempty"`
	PeerID                     string    `json:"peer_id"`
	Direction                  string    `json:"direction"`
	State                      string    `json:"state"`
	AuthorizationState         string    `json:"local_authorization_state,omitempty"`
	ProofState                 string    `json:"proof_state,omitempty"`
	CandidateCount             int       `json:"candidate_count"`
	Attempts                   int       `json:"attempts"`
	IssuedAt                   time.Time `json:"issued_at"`
	InteractionDeadline        time.Time `json:"interaction_deadline,omitempty"`
	ExpiresAt                  time.Time `json:"expires_at"`
	CandidateFreshUntil        time.Time `json:"candidate_fresh_until"`
	CandidateSequence          uint64    `json:"candidate_sequence,omitempty"`
	UpdatedAt                  time.Time `json:"updated_at"`
	Transport                  string    `json:"transport,omitempty"`
	ICEStatus                  string    `json:"ice_status,omitempty"`
	ICEPlanDecision            string    `json:"ice_plan_decision,omitempty"`
	ICEPlanSkipReason          string    `json:"ice_plan_skip_reason,omitempty"`
	ICECandidateCount          int       `json:"ice_candidate_count,omitempty"`
	ICENominated               bool      `json:"ice_nominated,omitempty"`
	ICEPairLocalType           string    `json:"ice_pair_local_type,omitempty"`
	ICEPairRemoteType          string    `json:"ice_pair_remote_type,omitempty"`
	ICEPairState               string    `json:"ice_pair_state,omitempty"`
	ICEPairStatsAvailable      bool      `json:"ice_pair_stats_available,omitempty"`
	ICEPairCountersAvailable   bool      `json:"ice_pair_counters_available,omitempty"`
	ICEPairRequestsSent        uint64    `json:"ice_pair_requests_sent,omitempty"`
	ICEPairRequestsReceived    uint64    `json:"ice_pair_requests_received,omitempty"`
	ICEPairResponsesSent       uint64    `json:"ice_pair_responses_sent,omitempty"`
	ICEPairResponsesReceived   uint64    `json:"ice_pair_responses_received,omitempty"`
	ICEElapsedMillis           int64     `json:"ice_elapsed_ms,omitempty"`
	ICESelectedCandidateOrigin string    `json:"ice_selected_candidate_origin,omitempty"`
	ICESelectedPredictionModel string    `json:"ice_selected_prediction_model,omitempty"`
	ICEQUICPathMatched         bool      `json:"ice_quic_path_matched,omitempty"`
	ConnectivityStrategyTrace  string    `json:"connectivity_strategy_trace,omitempty"`
	FailureStage               string    `json:"failure_stage,omitempty"`
	NativeDialBackoff          bool      `json:"native_dial_backoff,omitempty"`
	ChecksRunning              bool      `json:"checks_running"`
	ControlValidated           bool      `json:"control_validated,omitempty"`
	PingRTTMillis              int64     `json:"ping_rtt_ms,omitempty"`
	LastError                  string    `json:"last_error,omitempty"`

	// SignedInviteRelayCandidateCount is the number of fresh Relay reservation
	// candidates in this node's exact signed v7 Invite snapshot. It is local
	// session diagnostics only and is not part of any signed wire message.
	SignedInviteRelayCandidateCount int `json:"signed_invite_relay_candidate_count"`
	// RelayCandidateRefreshStatus is local session presentation only. It never
	// appears inside the signed v7 envelope.
	RelayCandidateRefreshStatus string `json:"relay_candidate_refresh_status,omitempty"`
}

// NewInteractiveInvite wraps candidates from the existing Advanced Invite v2
// collector in the type-specific interactive signature.
func NewInteractiveInvite(key libcrypto.PrivKey, advanced AdvancedInvite, revision uint64, now time.Time) (InteractiveInvite, error) {
	if now.IsZero() {
		now = time.Now()
	}
	if err := VerifyAdvancedInvite(advanced, now); err != nil {
		return InteractiveInvite{}, fmt.Errorf("verify Advanced Invite candidates: %w", err)
	}
	if key == nil {
		return InteractiveInvite{}, errors.New("identity key is required")
	}
	id, err := peer.IDFromPrivateKey(key)
	if err != nil || id.String() != advanced.PeerID {
		return InteractiveInvite{}, errors.New("interactive Invite identity does not match its candidate owner")
	}
	state := InteractiveCandidateState{PeerID: advanced.PeerID, NetworkID: advanced.NetworkID, AppVersion: advanced.AppVersion,
		Protocols: slices.Clone(advanced.Protocols), Transports: slices.Clone(advanced.Transports),
		Capabilities: slices.Clone(advanced.Capabilities), ProxyProtocols: slices.Clone(advanced.ProxyProtocols),
		Revision: revision, NetworkEpoch: advanced.NetworkEpoch, Candidates: slices.Clone(advanced.Candidates)}
	return NewInteractiveInviteFromState(key, advanced.SessionID, state, now, time.UnixMilli(advanced.ExpiresAt))
}

// NewInteractiveInviteFromState is used by the node's explicit local
// diagnostic path and protocol tests. Non-public addresses are accepted only
// when every candidate is loopback and Diagnostic is true; the receiving node
// must independently opt into the same diagnostic mode before dialing.
func NewInteractiveInviteFromState(key libcrypto.PrivKey, sessionID string, state InteractiveCandidateState, now, expires time.Time) (InteractiveInvite, error) {
	if key == nil {
		return InteractiveInvite{}, errors.New("identity key is required")
	}
	if now.IsZero() {
		now = time.Now()
	}
	if expires.IsZero() {
		expires = now.Add(InteractiveSessionLifetime)
	}
	if err := validateInteractiveState(state, now, expires, now, false); err != nil {
		return InteractiveInvite{}, err
	}
	publicKey, err := libcrypto.MarshalPublicKey(key.GetPublic())
	if err != nil {
		return InteractiveInvite{}, fmt.Errorf("marshal interactive Invite public key: %w", err)
	}
	value := InteractiveInvite{SchemaVersion: InteractiveSessionSchema, SessionID: sessionID,
		IssuedAt: now.UnixMilli(), ExpiresAt: expires.UnixMilli(), State: state, PublicKey: publicKey}
	if err := validateSessionID(sessionID); err != nil {
		return InteractiveInvite{}, err
	}
	body, err := json.Marshal(value.payload())
	if err != nil {
		return InteractiveInvite{}, err
	}
	value.Signature, err = key.Sign(append([]byte(interactiveInviteDomain), body...))
	if err != nil {
		return InteractiveInvite{}, fmt.Errorf("sign interactive Invite: %w", err)
	}
	return value, nil
}

func VerifyInteractiveInvite(value InteractiveInvite, now time.Time) error {
	if now.IsZero() {
		now = time.Now()
	}
	if err := validateInteractiveEnvelope(value.SchemaVersion, value.SessionID, value.IssuedAt, value.ExpiresAt, now); err != nil {
		return err
	}
	if err := validateInteractiveState(value.State, time.UnixMilli(value.IssuedAt), time.UnixMilli(value.ExpiresAt), now, true); err != nil {
		return err
	}
	return verifyInteractiveSignature(value.PublicKey, value.Signature, value.State.PeerID, interactiveInviteDomain, value.payload())
}

// NewInteractiveAccept signs a responder candidate set bound to the exact
// Invite digest. Creating an Accept performs no network operation.
func NewInteractiveAccept(key libcrypto.PrivKey, original InteractiveInvite, state InteractiveCandidateState, now time.Time) (InteractiveAccept, error) {
	if key == nil {
		return InteractiveAccept{}, errors.New("identity key is required")
	}
	if now.IsZero() {
		now = time.Now()
	}
	if err := VerifyInteractiveInvite(original, now); err != nil {
		return InteractiveAccept{}, err
	}
	id, err := peer.IDFromPrivateKey(key)
	if err != nil || id.String() == original.State.PeerID {
		return InteractiveAccept{}, errors.New("Accept identity must be a different valid participant")
	}
	if err := validateInteractiveState(state, now, time.UnixMilli(original.ExpiresAt), now, false); err != nil {
		return InteractiveAccept{}, err
	}
	if state.PeerID != id.String() {
		return InteractiveAccept{}, errors.New("Accept candidate state does not match the responder identity")
	}
	publicKey, err := libcrypto.MarshalPublicKey(key.GetPublic())
	if err != nil {
		return InteractiveAccept{}, err
	}
	digest, err := digestInteractive(original)
	if err != nil {
		return InteractiveAccept{}, err
	}
	expires := earlierTime(time.UnixMilli(original.ExpiresAt), now.Add(InteractiveSessionLifetime))
	value := InteractiveAccept{SchemaVersion: InteractiveSessionSchema, SessionID: original.SessionID,
		InviteDigest: digest, Initiator: original.State.PeerID, Responder: state.PeerID,
		IssuedAt: now.UnixMilli(), ExpiresAt: expires.UnixMilli(), State: state, PublicKey: publicKey}
	body, err := json.Marshal(value.payload())
	if err != nil {
		return InteractiveAccept{}, err
	}
	value.Signature, err = key.Sign(append([]byte(interactiveAcceptDomain), body...))
	if err != nil {
		return InteractiveAccept{}, fmt.Errorf("sign interactive Accept: %w", err)
	}
	return value, nil
}

func VerifyInteractiveAccept(value InteractiveAccept, original InteractiveInvite, now time.Time) error {
	if now.IsZero() {
		now = time.Now()
	}
	if err := VerifyInteractiveInvite(original, now); err != nil {
		return err
	}
	if err := validateInteractiveEnvelope(value.SchemaVersion, value.SessionID, value.IssuedAt, value.ExpiresAt, now); err != nil {
		return err
	}
	if value.SessionID != original.SessionID || value.Initiator != original.State.PeerID || value.Responder == value.Initiator {
		return errors.New("Accept participant or session binding does not match the Invite")
	}
	if value.ExpiresAt > original.ExpiresAt || value.IssuedAt < original.IssuedAt {
		return errors.New("Accept lifetime is outside the originating Invite")
	}
	digest, err := digestInteractive(original)
	if err != nil || digest != value.InviteDigest {
		return errors.New("Accept is not bound to this exact Invite")
	}
	if value.State.PeerID != value.Responder {
		return errors.New("Accept candidate state does not match its responder")
	}
	if err := validateInteractiveState(value.State, time.UnixMilli(value.IssuedAt), time.UnixMilli(value.ExpiresAt), now, true); err != nil {
		return err
	}
	return verifyInteractiveSignature(value.PublicKey, value.Signature, value.Responder, interactiveAcceptDomain, value.payload())
}

// NewInteractiveConfirm creates an offline-verifiable start authorization.
// It does not initiate network traffic by itself.
func NewInteractiveConfirm(key libcrypto.PrivKey, original InteractiveInvite, answer InteractiveAccept, now time.Time) (InteractiveConfirm, error) {
	if key == nil {
		return InteractiveConfirm{}, errors.New("identity key is required")
	}
	if now.IsZero() {
		now = time.Now()
	}
	if err := VerifyInteractiveAccept(answer, original, now); err != nil {
		return InteractiveConfirm{}, err
	}
	id, err := peer.IDFromPrivateKey(key)
	if err != nil || id.String() != original.State.PeerID {
		return InteractiveConfirm{}, errors.New("Confirm must be signed by the Invite initiator")
	}
	inviteDigest, err := digestInteractive(original)
	if err != nil {
		return InteractiveConfirm{}, err
	}
	acceptDigest, err := digestInteractive(answer)
	if err != nil {
		return InteractiveConfirm{}, err
	}
	publicKey, err := libcrypto.MarshalPublicKey(key.GetPublic())
	if err != nil {
		return InteractiveConfirm{}, err
	}
	expires := earlierTime(time.UnixMilli(original.ExpiresAt), time.UnixMilli(answer.ExpiresAt))
	value := InteractiveConfirm{SchemaVersion: InteractiveSessionSchema, SessionID: original.SessionID,
		InviteDigest: inviteDigest, AcceptDigest: acceptDigest, Initiator: original.State.PeerID,
		Responder: answer.Responder, IssuedAt: now.UnixMilli(), ExpiresAt: expires.UnixMilli(),
		Invite: original, Accept: answer, PublicKey: publicKey}
	body, err := json.Marshal(value.payload())
	if err != nil {
		return InteractiveConfirm{}, err
	}
	value.Signature, err = key.Sign(append([]byte(interactiveConfirmDomain), body...))
	if err != nil {
		return InteractiveConfirm{}, fmt.Errorf("sign interactive Confirm: %w", err)
	}
	return value, nil
}

func VerifyInteractiveConfirm(value InteractiveConfirm, expectedLocal peer.ID, now time.Time) error {
	if now.IsZero() {
		now = time.Now()
	}
	if err := validateInteractiveEnvelope(value.SchemaVersion, value.SessionID, value.IssuedAt, value.ExpiresAt, now); err != nil {
		return err
	}
	if err := VerifyInteractiveAccept(value.Accept, value.Invite, now); err != nil {
		return fmt.Errorf("verify Confirm transcript: %w", err)
	}
	inviteDigest, err := digestInteractive(value.Invite)
	if err != nil {
		return err
	}
	acceptDigest, err := digestInteractive(value.Accept)
	if err != nil {
		return err
	}
	if value.SessionID != value.Invite.SessionID || value.SessionID != value.Accept.SessionID || value.InviteDigest != inviteDigest || value.AcceptDigest != acceptDigest || value.Initiator != value.Invite.State.PeerID || value.Initiator != value.Accept.Initiator || value.Responder != value.Accept.Responder {
		return errors.New("Confirm transcript does not bind the same session and participants")
	}
	if value.ExpiresAt > value.Invite.ExpiresAt || value.ExpiresAt > value.Accept.ExpiresAt || value.IssuedAt < value.Accept.IssuedAt {
		return errors.New("Confirm lifetime is outside the signed Invite and Accept")
	}
	if expectedLocal != "" && expectedLocal.String() != value.Initiator && expectedLocal.String() != value.Responder {
		return errors.New("Confirm is addressed to different participants")
	}
	return verifyInteractiveSignature(value.PublicKey, value.Signature, value.Initiator, interactiveConfirmDomain, value.payload())
}

func FormatInteractiveInviteURI(value InteractiveInvite) (string, error) {
	if err := VerifyInteractiveInvite(value, time.UnixMilli(value.IssuedAt)); err != nil {
		return "", err
	}
	return formatInteractiveURI("invite", value)
}
func FormatInteractiveAcceptURI(value InteractiveAccept, original InteractiveInvite) (string, error) {
	if err := VerifyInteractiveAccept(value, original, time.UnixMilli(value.IssuedAt)); err != nil {
		return "", err
	}
	return formatInteractiveURI("accept", value)
}
func FormatInteractiveConfirmURI(value InteractiveConfirm) (string, error) {
	if err := VerifyInteractiveConfirm(value, "", time.UnixMilli(value.IssuedAt)); err != nil {
		return "", err
	}
	return formatInteractiveURI("confirm", value)
}

func formatInteractiveURI(kind string, value any) (string, error) {
	body, err := json.Marshal(value)
	if err != nil {
		return "", fmt.Errorf("encode interactive %s: %w", kind, err)
	}
	raw := interactiveURIPath + kind + "/" + base64.RawURLEncoding.EncodeToString(body)
	if len(raw) > InteractiveSessionMaxBytes {
		return "", fmt.Errorf("interactive %s exceeds %d bytes", kind, InteractiveSessionMaxBytes)
	}
	return raw, nil
}

func ParseInteractiveInviteURI(raw string, now time.Time) (InteractiveInvite, error) {
	var value InteractiveInvite
	if err := parseInteractiveURI(raw, "invite", &value); err != nil {
		return value, err
	}
	if err := VerifyInteractiveInvite(value, now); err != nil {
		return InteractiveInvite{}, err
	}
	return value, nil
}
func ParseInteractiveAcceptURI(raw string, original InteractiveInvite, now time.Time) (InteractiveAccept, error) {
	value, err := DecodeInteractiveAcceptURI(raw)
	if err != nil {
		return value, err
	}
	if err := VerifyInteractiveAccept(value, original, now); err != nil {
		return InteractiveAccept{}, err
	}
	return value, nil
}

// DecodeInteractiveAcceptURI performs only bounded canonical decoding. The
// caller must call VerifyInteractiveAccept with the exact original Invite.
func DecodeInteractiveAcceptURI(raw string) (InteractiveAccept, error) {
	var value InteractiveAccept
	if err := parseInteractiveURI(raw, "accept", &value); err != nil {
		return InteractiveAccept{}, err
	}
	return value, nil
}
func ParseInteractiveConfirmURI(raw string, expectedLocal peer.ID, now time.Time) (InteractiveConfirm, error) {
	var value InteractiveConfirm
	if err := parseInteractiveURI(raw, "confirm", &value); err != nil {
		return value, err
	}
	if err := VerifyInteractiveConfirm(value, expectedLocal, now); err != nil {
		return InteractiveConfirm{}, err
	}
	return value, nil
}

func parseInteractiveURI(raw, kind string, target any) error {
	if len(raw) == 0 || len(raw) > InteractiveSessionMaxBytes || strings.TrimSpace(raw) != raw {
		return fmt.Errorf("interactive URI must be between 1 and %d bytes", InteractiveSessionMaxBytes)
	}
	u, err := url.Parse(raw)
	if err != nil || !strings.EqualFold(u.Scheme, "prnlconnect") || u.Host != "session" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.RawPath != "" {
		return errors.New("expected prnlconnect://session/v1/<invite|accept|confirm>/<payload>")
	}
	path := strings.TrimPrefix(u.Path, "/v1/")
	prefix := kind + "/"
	if !strings.HasPrefix(path, prefix) || strings.Contains(strings.TrimPrefix(path, prefix), "/") {
		return errors.New("interactive message type does not match its URI")
	}
	body, err := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(path, prefix))
	if err != nil || len(body) == 0 || len(body) > InteractiveSessionMaxBytes {
		return errors.New("interactive message payload is malformed or oversized")
	}
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return fmt.Errorf("decode interactive %s: %w", kind, err)
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return errors.New("interactive message contains trailing JSON data")
	}
	canonical, err := json.Marshal(target)
	if err != nil || !bytes.Equal(canonical, body) {
		return errors.New("interactive message JSON is not canonical")
	}
	return nil
}

func validateInteractiveEnvelope(schema int, session string, issuedMS, expiresMS int64, now time.Time) error {
	if schema != InteractiveSessionSchema {
		return fmt.Errorf("unsupported interactive session schema %d", schema)
	}
	if err := validateSessionID(session); err != nil {
		return err
	}
	if issuedMS <= 0 || expiresMS <= issuedMS || expiresMS-issuedMS > InteractiveSessionLifetime.Milliseconds() {
		return errors.New("interactive session has an invalid lifetime")
	}
	if now.IsZero() {
		now = time.Now()
	}
	issued, expires := time.UnixMilli(issuedMS), time.UnixMilli(expiresMS)
	if issued.After(now.Add(interactiveClockSkew)) {
		return fmt.Errorf("%w: interactive message issue time is too far in the future", ErrIssuedInFuture)
	}
	if now.Before(issued.Add(-interactiveClockSkew)) {
		return fmt.Errorf("%w: local clock is too far behind the interactive message", ErrClockUncertain)
	}
	if !now.Before(expires) {
		return fmt.Errorf("%w: interactive session has expired", ErrSessionExpired)
	}
	return nil
}

func validateInteractiveState(state InteractiveCandidateState, issued, expires, now time.Time, checkExpiry bool) error {
	id, err := peer.Decode(state.PeerID)
	if err != nil || id.String() != state.PeerID {
		return errors.New("interactive candidate Peer ID is invalid")
	}
	if state.NetworkID != advancedInviteNetworkID {
		return errors.New("interactive message belongs to an incompatible Pornaul network")
	}
	if state.AppVersion == "" || len(state.AppVersion) > 64 || strings.ContainsFunc(state.AppVersion, unicode.IsControl) {
		return errors.New("interactive app version is missing or invalid")
	}
	for _, list := range [][]string{state.Protocols, state.Transports, state.Capabilities, state.ProxyProtocols} {
		if list == nil || len(list) > 32 {
			return errors.New("interactive metadata lists must be bounded JSON arrays")
		}
		for i, entry := range list {
			if entry == "" || len(entry) > 128 || strings.TrimSpace(entry) != entry || strings.ContainsFunc(entry, unicode.IsControl) || (i > 0 && list[i-1] >= entry) {
				return errors.New("interactive metadata lists must be sorted, unique and bounded")
			}
		}
	}
	if len(state.Candidates) == 0 || len(state.Candidates) > InteractiveSessionMaxPeers {
		return fmt.Errorf("interactive candidate set must contain 1 to %d candidates", InteractiveSessionMaxPeers)
	}
	seen := make(map[string]struct{}, len(state.Candidates))
	for i, candidate := range state.Candidates {
		if err := validateInteractiveCandidate(candidate, id, issued, expires, now, checkExpiry, state.Diagnostic); err != nil {
			return err
		}
		if i > 0 && compareCandidate(state.Candidates[i-1], candidate) > 0 {
			return errors.New("interactive candidates are not in canonical order")
		}
		if _, ok := seen[candidate.Multiaddr]; ok {
			return errors.New("interactive candidate set contains duplicates")
		}
		seen[candidate.Multiaddr] = struct{}{}
	}
	return nil
}

func validateInteractiveCandidate(candidate InviteCandidate, expected peer.ID, issued, expires, now time.Time, checkExpiry, diagnostic bool) error {
	if len(candidate.Multiaddr) == 0 || len(candidate.Multiaddr) > advancedAddressMaxBytes || strings.TrimSpace(candidate.Multiaddr) != candidate.Multiaddr {
		return errors.New("interactive candidate address is empty or oversized")
	}
	address, err := multiaddr.NewMultiaddr(candidate.Multiaddr)
	if err != nil {
		return fmt.Errorf("invalid interactive candidate: %w", err)
	}
	info, err := peer.AddrInfoFromP2pAddr(address)
	if err != nil || info.ID != expected || len(info.Addrs) != 1 {
		return errors.New("interactive candidate Peer ID does not match its signer")
	}
	base := info.Addrs[0]
	if candidate.Transport == "relay-v2" {
		if err := validateInteractiveRelayCandidate(candidate, address, info.ID); err != nil {
			return err
		}
		if candidate.Source != "relay-reservation" || candidate.Claim != "active-relay-unverified" {
			return errors.New("interactive relay candidate must come from a fresh relay reservation")
		}
		if candidate.ObservedAt <= 0 || candidate.ExpiresAt <= candidate.ObservedAt || candidate.ExpiresAt > expires.UnixMilli() || candidate.ExpiresAt-candidate.ObservedAt > AdvancedCandidateMaxAge.Milliseconds() {
			return errors.New("interactive relay candidate freshness bounds are invalid")
		}
		if time.UnixMilli(candidate.ObservedAt).After(issued.Add(interactiveClockSkew)) {
			return errors.New("interactive relay observation is newer than its signed state")
		}
		if checkExpiry && (!now.Before(time.UnixMilli(candidate.ExpiresAt)) || time.UnixMilli(candidate.ObservedAt).After(now.Add(interactiveClockSkew))) {
			return fmt.Errorf("%w: interactive relay candidate is stale or expired", ErrCandidateStale)
		}
		return nil
	}
	if _, err := base.ValueForProtocol(multiaddr.P_CIRCUIT); err == nil {
		return errors.New("direct interactive candidate cannot contain a relay circuit")
	}
	var family string
	var ip netip.Addr
	if raw, err := base.ValueForProtocol(multiaddr.P_IP4); err == nil {
		ip, err = netip.ParseAddr(raw)
		if err != nil || !ip.Is4() {
			return errors.New("interactive IPv4 candidate is invalid")
		}
		family = "ipv4"
	} else if raw, err := base.ValueForProtocol(multiaddr.P_IP6); err == nil {
		ip, err = netip.ParseAddr(raw)
		if err != nil || !ip.Is6() || ip.Is4In6() {
			return errors.New("interactive IPv6 candidate is invalid")
		}
		family = "ipv6"
	} else {
		return errors.New("interactive candidates must use literal IP addresses")
	}
	if candidate.Family != family {
		return errors.New("interactive candidate family does not match its address")
	}
	tcpErr := func() error { _, e := base.ValueForProtocol(multiaddr.P_TCP); return e }()
	udpErr := func() error { _, e := base.ValueForProtocol(multiaddr.P_UDP); return e }()
	quicErr := func() error { _, e := base.ValueForProtocol(multiaddr.P_QUIC_V1); return e }()
	switch candidate.Transport {
	case "tcp":
		if tcpErr != nil || udpErr == nil || quicErr == nil {
			return errors.New("interactive TCP candidate does not match its multiaddress")
		}
	case "quic-v1":
		if quicErr != nil || udpErr != nil || tcpErr == nil {
			return errors.New("interactive QUIC candidate does not match its multiaddress")
		}
	default:
		return errors.New("interactive candidate transport must be TCP or QUIC v1")
	}
	if !validPublicTransportPort(base) {
		return errors.New("interactive candidate has an invalid transport port")
	}
	if diagnostic {
		if !ip.IsLoopback() {
			return errors.New("diagnostic interactive candidates must be loopback endpoints")
		}
	} else if !netpolicy.IsPublicMultiaddr(base) {
		return errors.New("interactive candidate is outside the public address policy")
	}
	if candidate.Source == "diagnostic" {
		if !diagnostic || candidate.Claim != "diagnostic-loopback" {
			return errors.New("diagnostic candidate claim is not permitted")
		}
	} else {
		wantClaim := map[string]string{
			"listener": "observed-unverified", "autonat": "confirmed-for-address",
			"identify": "observed-unverified", "peer-assisted": "observed-unverified", "distributed-stun": "observed-unverified",
			"external-stun": "observed-unverified",
			"port-mapping":  "mapped-unverified", "relay-reservation": "active-relay-unverified",
			"authenticated-history": "historical-authenticated",
		}[candidate.Source]
		if wantClaim == "" || candidate.Claim != wantClaim {
			return errors.New("interactive candidate provenance and claim are inconsistent")
		}
	}
	if candidate.ObservedAt <= 0 || candidate.ExpiresAt <= candidate.ObservedAt || candidate.ExpiresAt > expires.UnixMilli() || candidate.ExpiresAt-candidate.ObservedAt > AdvancedCandidateMaxAge.Milliseconds() {
		return errors.New("interactive candidate freshness bounds are invalid")
	}
	if time.UnixMilli(candidate.ObservedAt).After(issued.Add(interactiveClockSkew)) {
		return errors.New("interactive candidate observation is newer than its signed state")
	}
	if checkExpiry && (!now.Before(time.UnixMilli(candidate.ExpiresAt)) || time.UnixMilli(candidate.ObservedAt).After(now.Add(interactiveClockSkew))) {
		return fmt.Errorf("%w: interactive candidate is stale or expired", ErrCandidateStale)
	}
	return nil
}

func validateInteractiveRelayCandidate(candidate InviteCandidate, address multiaddr.Multiaddr, expected peer.ID) error {
	if candidate.Transport != "relay-v2" {
		return errors.New("unsupported interactive candidate transport")
	}
	if _, err := address.ValueForProtocol(multiaddr.P_CIRCUIT); err != nil {
		return errors.New("interactive relay candidate must contain a circuit")
	}
	components := multiaddr.Split(address)
	peerIDs := make([]string, 0, 2)
	peerIndexes := make([]int, 0, 2)
	circuitIndex := -1
	for index, component := range components {
		if component.Protocol().Code == multiaddr.P_CIRCUIT {
			if circuitIndex >= 0 {
				return errors.New("interactive relay address contains more than one circuit hop")
			}
			circuitIndex = index
		}
		if component.Protocol().Code == multiaddr.P_P2P {
			value := component.Value()
			if value == "" {
				return errors.New("interactive relay candidate has an invalid relay identity")
			}
			peerIDs = append(peerIDs, value)
			peerIndexes = append(peerIndexes, index)
		}
	}
	if len(peerIDs) != 2 || peerIDs[1] != expected.String() || circuitIndex <= 0 || peerIndexes[0] != circuitIndex-1 || peerIndexes[1] != circuitIndex+1 || peerIndexes[1] != len(components)-1 {
		return errors.New("interactive relay address must identify one relay and the signed destination")
	}
	if _, err := peer.Decode(peerIDs[0]); err != nil {
		return errors.New("interactive relay address contains an invalid relay Peer ID")
	}
	addressText := address.String()
	beforeCircuit := strings.SplitN(addressText, "/p2p-circuit", 2)[0]
	lastPeer := strings.LastIndex(beforeCircuit, "/p2p/")
	if lastPeer < 0 {
		return errors.New("interactive relay address has no relay endpoint")
	}
	relayBase, err := multiaddr.NewMultiaddr(beforeCircuit[:lastPeer])
	if err != nil || !netpolicy.IsPublicMultiaddr(relayBase) {
		return errors.New("interactive relay endpoint is outside the public address policy")
	}
	if !validPublicTransportPort(relayBase) {
		return errors.New("interactive relay endpoint has an invalid transport port")
	}
	var relayFamily string
	if _, err := relayBase.ValueForProtocol(multiaddr.P_IP4); err == nil {
		relayFamily = "ipv4"
	} else if _, err := relayBase.ValueForProtocol(multiaddr.P_IP6); err == nil {
		relayFamily = "ipv6"
	}
	if relayFamily == "" || relayFamily != candidate.Family {
		return errors.New("interactive relay candidate family does not match its relay endpoint")
	}
	tcpErr := func() error { _, e := relayBase.ValueForProtocol(multiaddr.P_TCP); return e }()
	udpErr := func() error { _, e := relayBase.ValueForProtocol(multiaddr.P_UDP); return e }()
	quicErr := func() error { _, e := relayBase.ValueForProtocol(multiaddr.P_QUIC_V1); return e }()
	isTCP := tcpErr == nil && udpErr != nil && quicErr != nil
	isQUIC := tcpErr != nil && udpErr == nil && quicErr == nil
	if !isTCP && !isQUIC {
		return errors.New("interactive relay endpoint must use public TCP or QUIC")
	}
	return nil
}

func verifyInteractiveSignature(publicKeyBytes, signature []byte, expectedPeer, domain string, payload any) error {
	if len(publicKeyBytes) == 0 || len(publicKeyBytes) > 512 || len(signature) == 0 || len(signature) > 512 {
		return errors.New("interactive signer key or signature is missing or oversized")
	}
	key, err := libcrypto.UnmarshalPublicKey(publicKeyBytes)
	if err != nil {
		return errors.New("interactive public key is invalid")
	}
	id, err := peer.IDFromPublicKey(key)
	if err != nil || id.String() != expectedPeer {
		return errors.New("interactive public key does not match its Peer ID")
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	valid, err := key.Verify(append([]byte(domain), body...), signature)
	if err != nil || !valid {
		return errors.New("interactive message signature is invalid")
	}
	return nil
}

func digestInteractive(value any) (string, error) {
	body, err := json.Marshal(value)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(body)
	return hex.EncodeToString(sum[:]), nil
}

func validateSessionID(value string) error {
	if len(value) != 32 {
		return errors.New("interactive session ID must contain 128 random bits")
	}
	if _, err := hex.DecodeString(value); err != nil || strings.ToLower(value) != value {
		return errors.New("interactive session ID is invalid")
	}
	return nil
}

// NewInteractiveSessionID generates a random 128-bit in-memory session ID.
func NewInteractiveSessionID() (string, error) {
	value := make([]byte, 16)
	if _, err := rand.Read(value); err != nil {
		return "", fmt.Errorf("generate interactive session ID: %w", err)
	}
	return hex.EncodeToString(value), nil
}

func earlierTime(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}

// InteractiveInviteURIType returns the URI message type after syntax-only
// validation; callers must still parse and verify the corresponding message.
func InteractiveInviteURIType(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || !strings.EqualFold(u.Scheme, "prnlconnect") || u.Host != "session" {
		return ""
	}
	path := strings.TrimPrefix(u.Path, "/v1/")
	if i := strings.IndexByte(path, '/'); i > 0 {
		return path[:i]
	}
	return ""
}
