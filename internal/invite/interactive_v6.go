package invite

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"net/url"
	"strings"
	"time"

	libcrypto "github.com/libp2p/go-libp2p/core/crypto"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/multiformats/go-multiaddr"
	ice "github.com/pion/ice/v4"
	"github.com/pornaul/pornaul/internal/netpolicy"
)

const (
	InteractiveSessionV6Schema           = 6
	InteractiveSessionV6ProtocolID       = "/pornaul/interactive-invite/6.0.0"
	InteractiveSessionV61ProtocolID      = "/pornaul/interactive-invite/6.1.0"
	InteractiveV6URIPath                 = "prnlconnect://session/v6/"
	InteractiveV61SessionLifetime        = 30 * time.Minute
	InteractiveV61ConnectWindow          = 120 * time.Second
	InteractiveV6MaxBytes                = 64 << 10
	InteractiveV6MaxPayload              = 48 << 10
	InteractiveV6MaxTTL                  = 15 * time.Second
	InteractiveV6MaxPredictions          = 4
	InteractiveV6MaxWebRTCCandidates     = 4
	InteractiveV6WebRTCCandidateMaxBytes = 2048
	ConnectivityProfileV61SchemaBase     = 1
	ConnectivityProfileV61SchemaWebRTC   = 2
	InteractiveV6MaxCapabilities         = 12
	InteractiveV7MaxCapabilities         = 32
	interactiveV6InviteDomain            = "PRNL CONNECT Interactive Invite v6 prediction\x00"
	interactiveV6AcceptDomain            = "PRNL CONNECT Interactive Accept v6 prediction\x00"
	interactiveV61InviteDomain           = "PRNL CONNECT Interactive Invite v6.1 connectivity profile\x00"
	interactiveV61AcceptDomain           = "PRNL CONNECT Interactive Accept v6.1 connectivity profile\x00"
)

// NormalizeInteractiveV6Text applies the bounded session-URI formatting rules
// to a production Interactive Invite v6 envelope.
func NormalizeInteractiveV6Text(raw string) (string, error) {
	if len(raw) == 0 || len(raw) > InteractiveV6MaxBytes || strings.Trim(raw, " \t") != raw {
		return "", errors.New("Interactive Invite v6 text is empty, oversized, or padded")
	}
	if strings.HasSuffix(raw, "\r\n") {
		raw = strings.TrimSuffix(raw, "\r\n")
	} else if strings.HasSuffix(raw, "\n") {
		raw = strings.TrimSuffix(raw, "\n")
	}
	if strings.HasSuffix(raw, "\r") || strings.HasSuffix(raw, "\n") || strings.Count(strings.ToLower(raw), "prnlconnect://") != 1 {
		return "", errors.New("Interactive Invite v6 text must contain one complete URI")
	}
	if !strings.HasPrefix(raw, InteractiveV6URIPath) {
		return "", errors.New("Interactive Invite v6 URI path is invalid")
	}
	normalized := normalizeSessionURI(raw, InteractiveV6URIPath, "invite", "accept")
	if strings.ContainsAny(normalized, " \t\r\n") || len(normalized) == 0 || len(normalized) > InteractiveV6MaxBytes {
		return "", errors.New("Interactive Invite v6 URI exceeds the normalization bounds")
	}
	return normalized, nil
}

type PredictedCandidateV6 struct {
	Provenance             string `json:"provenance"`
	Model                  string `json:"model"`
	Candidate              string `json:"candidate"`
	BasisSHA256            string `json:"basis_sha256"`
	IssuedAtUnixMillis     int64  `json:"issued_at_unix_ms"`
	OwnerNetworkGeneration uint64 `json:"owner_network_generation"`
	OwnerSocketGeneration  uint64 `json:"owner_socket_generation"`
	TTLMillis              uint32 `json:"ttl_ms"`
}

// ConnectivityProfileV61 is a bounded signed claim about locally supported
// connectivity strategies. It contains no endpoints or NAT history and does
// not establish that any advertised path is reachable. The containing v6.1
// message binds it to one session and one exact v5 transcript.
type ConnectivityProfileV61 struct {
	SchemaVersion          int                        `json:"schema"`
	SessionID              string                     `json:"session_id"`
	TranscriptSHA256       string                     `json:"transcript_sha256"`
	IssuedAtUnixMillis     int64                      `json:"issued_at_unix_ms"`
	TTLMillis              uint32                     `json:"ttl_ms"`
	OwnerNetworkGeneration uint64                     `json:"owner_network_generation,omitempty"`
	OwnerSocketGeneration  uint64                     `json:"owner_socket_generation,omitempty"`
	Capabilities           []string                   `json:"capabilities"`
	EnabledCapabilities    []string                   `json:"enabled_capabilities,omitempty"`
	AvailableCapabilities  []string                   `json:"available_capabilities,omitempty"`
	WebRTCDirectCandidates []WebRTCDirectCandidateV61 `json:"webrtc_direct_candidates,omitempty"`
}

// WebRTCDirectCandidateV61 is a signed, short-lived endpoint hint for the
// already registered libp2p WebRTC Direct transport. It is not reachability
// proof; the Host still authenticates the expected Peer ID with Noise.
type WebRTCDirectCandidateV61 struct {
	Address                string `json:"address"`
	Provenance             string `json:"provenance"`
	IssuedAtUnixMillis     int64  `json:"issued_at_unix_ms"`
	TTLMillis              uint32 `json:"ttl_ms"`
	OwnerNetworkGeneration uint64 `json:"owner_network_generation"`
	DiagnosticLoopback     bool   `json:"diagnostic_loopback,omitempty"`
}

const (
	connectivityProfileV61SchemaBase   = ConnectivityProfileV61SchemaBase
	connectivityProfileV61SchemaWebRTC = ConnectivityProfileV61SchemaWebRTC
)

type InteractiveInviteV6 struct {
	SchemaVersion int                     `json:"schema"`
	MessageType   string                  `json:"type"`
	Protocol      string                  `json:"protocol"`
	SessionID     string                  `json:"session_id"`
	Initiator     string                  `json:"initiator_peer_id"`
	CoreInviteURI string                  `json:"core_invite_v5_uri"`
	CoreDigest    string                  `json:"core_v5_sha256"`
	Prediction    *PredictedCandidateV6   `json:"prediction,omitempty"`
	PublicKey     []byte                  `json:"public_key"`
	Signature     []byte                  `json:"signature"`
	Predictions   []PredictedCandidateV6  `json:"predictions,omitempty"`
	Profile       *ConnectivityProfileV61 `json:"connectivity_profile,omitempty"`
}

type interactiveInviteV6Payload struct {
	SchemaVersion int                     `json:"schema"`
	MessageType   string                  `json:"type"`
	Protocol      string                  `json:"protocol"`
	SessionID     string                  `json:"session_id"`
	Initiator     string                  `json:"initiator_peer_id"`
	CoreInviteURI string                  `json:"core_invite_v5_uri"`
	CoreDigest    string                  `json:"core_v5_sha256"`
	Prediction    *PredictedCandidateV6   `json:"prediction,omitempty"`
	PublicKey     []byte                  `json:"public_key"`
	Predictions   []PredictedCandidateV6  `json:"predictions,omitempty"`
	Profile       *ConnectivityProfileV61 `json:"connectivity_profile,omitempty"`
}

func (v InteractiveInviteV6) payload() interactiveInviteV6Payload {
	return interactiveInviteV6Payload{v.SchemaVersion, v.MessageType, v.Protocol, v.SessionID,
		v.Initiator, v.CoreInviteURI, v.CoreDigest, clonePredictionV6(v.Prediction), v.PublicKey,
		clonePredictionsV61(v.Predictions), cloneConnectivityProfileV61(v.Profile)}
}

type InteractiveAcceptV6 struct {
	SchemaVersion int                     `json:"schema"`
	MessageType   string                  `json:"type"`
	Protocol      string                  `json:"protocol"`
	SessionID     string                  `json:"session_id"`
	Initiator     string                  `json:"initiator_peer_id"`
	Responder     string                  `json:"responder_peer_id"`
	InviteDigest  string                  `json:"invite_v6_sha256"`
	CoreAcceptURI string                  `json:"core_accept_v5_uri"`
	CoreDigest    string                  `json:"core_v5_sha256"`
	Prediction    *PredictedCandidateV6   `json:"prediction,omitempty"`
	PublicKey     []byte                  `json:"public_key"`
	Signature     []byte                  `json:"signature"`
	Predictions   []PredictedCandidateV6  `json:"predictions,omitempty"`
	Profile       *ConnectivityProfileV61 `json:"connectivity_profile,omitempty"`
}

type interactiveAcceptV6Payload struct {
	SchemaVersion int                     `json:"schema"`
	MessageType   string                  `json:"type"`
	Protocol      string                  `json:"protocol"`
	SessionID     string                  `json:"session_id"`
	Initiator     string                  `json:"initiator_peer_id"`
	Responder     string                  `json:"responder_peer_id"`
	InviteDigest  string                  `json:"invite_v6_sha256"`
	CoreAcceptURI string                  `json:"core_accept_v5_uri"`
	CoreDigest    string                  `json:"core_v5_sha256"`
	Prediction    *PredictedCandidateV6   `json:"prediction,omitempty"`
	PublicKey     []byte                  `json:"public_key"`
	Predictions   []PredictedCandidateV6  `json:"predictions,omitempty"`
	Profile       *ConnectivityProfileV61 `json:"connectivity_profile,omitempty"`
}

func (v InteractiveAcceptV6) payload() interactiveAcceptV6Payload {
	return interactiveAcceptV6Payload{v.SchemaVersion, v.MessageType, v.Protocol, v.SessionID,
		v.Initiator, v.Responder, v.InviteDigest, v.CoreAcceptURI, v.CoreDigest,
		clonePredictionV6(v.Prediction), v.PublicKey, clonePredictionsV61(v.Predictions), cloneConnectivityProfileV61(v.Profile)}
}

func NewInteractiveInviteV6(key libcrypto.PrivKey, coreURI string, prediction *PredictedCandidateV6) (InteractiveInviteV6, error) {
	if key == nil {
		return InteractiveInviteV6{}, errors.New("v6 identity key is required")
	}
	core, err := ParseInteractiveInviteV5URI(coreURI)
	if err != nil {
		return InteractiveInviteV6{}, fmt.Errorf("wrapped v5 Invite is invalid: %w", err)
	}
	id, err := peer.IDFromPrivateKey(key)
	if err != nil || id.String() != core.Initiator {
		return InteractiveInviteV6{}, errors.New("v6 signer does not match wrapped v5 Invite")
	}
	if err := validatePredictionV6(prediction); err != nil {
		return InteractiveInviteV6{}, err
	}
	if prediction != nil && !PredictionFreshV6(prediction, time.Now()) {
		return InteractiveInviteV6{}, errors.New("predicted candidate evidence is stale")
	}
	if err := validatePredictionBindingV6(prediction, core.ICE); err != nil {
		return InteractiveInviteV6{}, err
	}
	publicKey, err := libcrypto.MarshalPublicKey(key.GetPublic())
	if err != nil {
		return InteractiveInviteV6{}, err
	}
	v := InteractiveInviteV6{SchemaVersion: InteractiveSessionV6Schema, MessageType: "invite-v6",
		Protocol: InteractiveSessionV6ProtocolID, SessionID: core.SessionID, Initiator: core.Initiator,
		CoreInviteURI: coreURI, CoreDigest: digestString([]byte(coreURI)), Prediction: clonePredictionV6(prediction), PublicKey: publicKey}
	if err := signInteractiveV5(key, interactiveV6InviteDomain, v.payload(), &v.Signature); err != nil {
		return InteractiveInviteV6{}, err
	}
	return v, VerifyInteractiveInviteV6(v)
}

// NewInteractiveInviteV61 creates the current signed connectivity-profile
// envelope. The legacy v6.0 constructor remains available for compatibility;
// ordinary production invite creation uses this explicitly versioned form.
func NewInteractiveInviteV61(key libcrypto.PrivKey, coreURI string, predictions []PredictedCandidateV6, profile ConnectivityProfileV61) (InteractiveInviteV6, error) {
	return NewInteractiveInviteV61At(key, coreURI, predictions, profile, time.Now())
}

// NewInteractiveInviteV61At validates short-lived signed evidence against the
// caller's current wall-clock sample. Core uses this to keep injected clock
// semantics consistent across profile creation, session expiry and tests.
func NewInteractiveInviteV61At(key libcrypto.PrivKey, coreURI string, predictions []PredictedCandidateV6,
	profile ConnectivityProfileV61, now time.Time) (InteractiveInviteV6, error) {
	if key == nil {
		return InteractiveInviteV6{}, errors.New("v6.1 identity key is required")
	}
	core, err := ParseInteractiveInviteV5URI(coreURI)
	if err != nil {
		return InteractiveInviteV6{}, fmt.Errorf("wrapped v5 Invite is invalid: %w", err)
	}
	id, err := peer.IDFromPrivateKey(key)
	if err != nil || id.String() != core.Initiator {
		return InteractiveInviteV6{}, errors.New("v6.1 signer does not match wrapped v5 Invite")
	}
	profileCopy := cloneConnectivityProfileV61(&profile)
	if err := validateV61Extension("invite-v6.1", id.String(), core.SessionID, digestString([]byte(coreURI)), core.ICE, predictions, profileCopy); err != nil {
		return InteractiveInviteV6{}, err
	}
	if !ConnectivityProfileFreshV61(&profile, now) {
		return InteractiveInviteV6{}, errors.New("v6.1 connectivity profile is stale")
	}
	for index := range predictions {
		if !PredictionFreshV6(&predictions[index], now) {
			return InteractiveInviteV6{}, errors.New("v6.1 predicted candidate is stale")
		}
	}
	publicKey, err := libcrypto.MarshalPublicKey(key.GetPublic())
	if err != nil {
		return InteractiveInviteV6{}, err
	}
	v := InteractiveInviteV6{SchemaVersion: InteractiveSessionV6Schema, MessageType: "invite-v6.1",
		Protocol: InteractiveSessionV61ProtocolID, SessionID: core.SessionID, Initiator: core.Initiator,
		CoreInviteURI: coreURI, CoreDigest: digestString([]byte(coreURI)), Predictions: clonePredictionsV61(predictions),
		Profile: profileCopy, PublicKey: publicKey}
	if err := signInteractiveV5(key, interactiveV61InviteDomain, v.payload(), &v.Signature); err != nil {
		return InteractiveInviteV6{}, err
	}
	return v, VerifyInteractiveInviteV6(v)
}

func VerifyInteractiveInviteV6(v InteractiveInviteV6) error {
	if v.SchemaVersion != InteractiveSessionV6Schema || !validV6InviteVersion(v.Protocol, v.MessageType) ||
		!validHexSize(v.SessionID, 16) || v.CoreDigest != digestString([]byte(v.CoreInviteURI)) {
		return errors.New("Interactive Invite v6 envelope is invalid")
	}
	core, err := ParseInteractiveInviteV5URI(v.CoreInviteURI)
	if err != nil || core.SessionID != v.SessionID || core.Initiator != v.Initiator {
		return errors.New("v6 Invite is not bound to its signed v5 transcript")
	}
	if err := validateV6EnvelopeExtension(v.Protocol, v.MessageType, v.Initiator, v.Prediction, v.Predictions, v.Profile, v.SessionID, v.CoreDigest, core.ICE); err != nil {
		return err
	}
	return verifyInteractiveV5(v.PublicKey, v.Signature, v.Initiator, v6InviteDomain(v.Protocol), v.payload())
}

func NewInteractiveAcceptV6(key libcrypto.PrivKey, inviteURI, coreAcceptURI string, prediction *PredictedCandidateV6) (InteractiveAcceptV6, error) {
	if key == nil {
		return InteractiveAcceptV6{}, errors.New("v6 identity key is required")
	}
	inv, err := ParseInteractiveInviteV6URI(inviteURI)
	if err != nil {
		return InteractiveAcceptV6{}, err
	}
	if inv.Protocol != InteractiveSessionV6ProtocolID {
		return InteractiveAcceptV6{}, errors.New("v6.0 Accept constructor cannot answer a different Invite protocol version")
	}
	coreAccept, err := ParseInteractiveAcceptV5URI(coreAcceptURI)
	if err != nil {
		return InteractiveAcceptV6{}, err
	}
	if err := VerifyInteractiveAcceptV5(coreAccept, inv.CoreInviteURI); err != nil {
		return InteractiveAcceptV6{}, err
	}
	id, err := peer.IDFromPrivateKey(key)
	if err != nil || id.String() != coreAccept.Responder {
		return InteractiveAcceptV6{}, errors.New("v6 signer does not match wrapped v5 Accept")
	}
	if err := validatePredictionV6(prediction); err != nil {
		return InteractiveAcceptV6{}, err
	}
	if prediction != nil && !PredictionFreshV6(prediction, time.Now()) {
		return InteractiveAcceptV6{}, errors.New("predicted candidate evidence is stale")
	}
	if err := validatePredictionBindingV6(prediction, coreAccept.ICE); err != nil {
		return InteractiveAcceptV6{}, err
	}
	publicKey, err := libcrypto.MarshalPublicKey(key.GetPublic())
	if err != nil {
		return InteractiveAcceptV6{}, err
	}
	v := InteractiveAcceptV6{SchemaVersion: InteractiveSessionV6Schema, MessageType: "accept-v6",
		Protocol: InteractiveSessionV6ProtocolID, SessionID: inv.SessionID, Initiator: inv.Initiator,
		Responder: coreAccept.Responder, InviteDigest: digestString([]byte(inviteURI)), CoreAcceptURI: coreAcceptURI,
		CoreDigest: digestString([]byte(coreAcceptURI)), Prediction: clonePredictionV6(prediction), PublicKey: publicKey}
	if err := signInteractiveV5(key, interactiveV6AcceptDomain, v.payload(), &v.Signature); err != nil {
		return InteractiveAcceptV6{}, err
	}
	if err := VerifyInteractiveAcceptV6(v, inviteURI); err != nil {
		return InteractiveAcceptV6{}, err
	}
	return v, nil
}

// NewInteractiveAcceptV61 answers only an exact v6.1 Invite and binds its
// profile and candidate portfolio to the signed v5 Accept transcript.
func NewInteractiveAcceptV61(key libcrypto.PrivKey, inviteURI, coreAcceptURI string, predictions []PredictedCandidateV6, profile ConnectivityProfileV61) (InteractiveAcceptV6, error) {
	return NewInteractiveAcceptV61At(key, inviteURI, coreAcceptURI, predictions, profile, time.Now())
}

// NewInteractiveAcceptV61At is the clock-consistent form used by the running
// Core. The nested remote Invite may be older but must still be within its
// signed parent-session lifetime; only this local response profile and its
// optional candidates must be fresh at the supplied time.
func NewInteractiveAcceptV61At(key libcrypto.PrivKey, inviteURI, coreAcceptURI string,
	predictions []PredictedCandidateV6, profile ConnectivityProfileV61, now time.Time) (InteractiveAcceptV6, error) {
	if key == nil {
		return InteractiveAcceptV6{}, errors.New("v6.1 identity key is required")
	}
	inv, err := ParseInteractiveInviteV6URI(inviteURI)
	if err != nil {
		return InteractiveAcceptV6{}, err
	}
	if inv.Protocol != InteractiveSessionV61ProtocolID || inv.MessageType != "invite-v6.1" {
		return InteractiveAcceptV6{}, errors.New("v6.1 Accept requires an exact v6.1 Invite")
	}
	coreAccept, err := ParseInteractiveAcceptV5URI(coreAcceptURI)
	if err != nil {
		return InteractiveAcceptV6{}, err
	}
	if err := VerifyInteractiveAcceptV5(coreAccept, inv.CoreInviteURI); err != nil {
		return InteractiveAcceptV6{}, err
	}
	id, err := peer.IDFromPrivateKey(key)
	if err != nil || id.String() != coreAccept.Responder {
		return InteractiveAcceptV6{}, errors.New("v6.1 signer does not match wrapped v5 Accept")
	}
	if err := validateV61Extension("accept-v6.1", coreAccept.Responder, inv.SessionID, digestString([]byte(coreAcceptURI)), coreAccept.ICE, predictions, &profile); err != nil {
		return InteractiveAcceptV6{}, err
	}
	if !ConnectivityProfileFreshV61(&profile, now) {
		return InteractiveAcceptV6{}, errors.New("v6.1 connectivity profile is stale")
	}
	for index := range predictions {
		if !PredictionFreshV6(&predictions[index], now) {
			return InteractiveAcceptV6{}, errors.New("v6.1 predicted candidate is stale")
		}
	}
	publicKey, err := libcrypto.MarshalPublicKey(key.GetPublic())
	if err != nil {
		return InteractiveAcceptV6{}, err
	}
	v := InteractiveAcceptV6{SchemaVersion: InteractiveSessionV6Schema, MessageType: "accept-v6.1",
		Protocol: InteractiveSessionV61ProtocolID, SessionID: inv.SessionID, Initiator: inv.Initiator,
		Responder: coreAccept.Responder, InviteDigest: digestString([]byte(inviteURI)), CoreAcceptURI: coreAcceptURI,
		CoreDigest: digestString([]byte(coreAcceptURI)), Predictions: clonePredictionsV61(predictions),
		Profile: cloneConnectivityProfileV61(&profile), PublicKey: publicKey}
	if err := signInteractiveV5(key, interactiveV61AcceptDomain, v.payload(), &v.Signature); err != nil {
		return InteractiveAcceptV6{}, err
	}
	if err := VerifyInteractiveAcceptV6(v, inviteURI); err != nil {
		return InteractiveAcceptV6{}, err
	}
	return v, nil
}

func VerifyInteractiveAcceptV6(v InteractiveAcceptV6, inviteURI string) error {
	if v.SchemaVersion != InteractiveSessionV6Schema || !validV6AcceptVersion(v.Protocol, v.MessageType) ||
		v.InviteDigest != digestString([]byte(inviteURI)) ||
		v.CoreDigest != digestString([]byte(v.CoreAcceptURI)) {
		return errors.New("Interactive Accept v6 envelope is invalid or not bound to the exact Invite")
	}
	inv, err := ParseInteractiveInviteV6URI(inviteURI)
	if err != nil || v.SessionID != inv.SessionID || v.Initiator != inv.Initiator {
		return errors.New("v6 Accept names another session")
	}
	if v.Protocol != inv.Protocol || (v.Protocol == InteractiveSessionV61ProtocolID && v.MessageType != "accept-v6.1") ||
		(v.Protocol == InteractiveSessionV6ProtocolID && v.MessageType != "accept-v6") {
		return errors.New("v6 Accept protocol version does not match the exact Invite")
	}
	coreAccept, err := ParseInteractiveAcceptV5URI(v.CoreAcceptURI)
	if err != nil || coreAccept.SessionID != v.SessionID || coreAccept.Initiator != v.Initiator || coreAccept.Responder != v.Responder {
		return errors.New("v6 Accept identity does not match wrapped v5 Accept")
	}
	if err := VerifyInteractiveAcceptV5(coreAccept, inv.CoreInviteURI); err != nil {
		return err
	}
	if err := validateV6EnvelopeExtension(v.Protocol, v.MessageType, v.Responder, v.Prediction, v.Predictions, v.Profile, v.SessionID, v.CoreDigest, coreAccept.ICE); err != nil {
		return err
	}
	return verifyInteractiveV5(v.PublicKey, v.Signature, v.Responder, v6AcceptDomain(v.Protocol), v.payload())
}

// VerifyInteractiveAcceptV6Bound verifies a response against the exact
// locally issued outer Invite digest and exact inner v5 Invite digest. The
// normal v5 connection path subsequently verifies the complete v5 transcript
// and responder signature before it installs any candidate or starts checks.
func VerifyInteractiveAcceptV6Bound(v InteractiveAcceptV6, expectedInviteDigest, expectedV5InviteDigest, expectedInitiator string) error {
	if v.SchemaVersion != InteractiveSessionV6Schema || !validV6AcceptVersion(v.Protocol, v.MessageType) || v.InviteDigest != expectedInviteDigest ||
		v.CoreDigest != digestString([]byte(v.CoreAcceptURI)) || v.Initiator != expectedInitiator {
		return errors.New("v6 Accept is not bound to the active exact Invite")
	}
	core, err := ParseInteractiveAcceptV5URI(v.CoreAcceptURI)
	if err != nil || core.SessionID != v.SessionID || core.Initiator != v.Initiator || core.Responder != v.Responder || core.InviteDigest != expectedV5InviteDigest {
		return errors.New("v6 Accept does not match the active signed v5 transcript")
	}
	if err := validateV6EnvelopeExtension(v.Protocol, v.MessageType, v.Responder, v.Prediction, v.Predictions, v.Profile, v.SessionID, v.CoreDigest, core.ICE); err != nil {
		return err
	}
	return verifyInteractiveV5(v.PublicKey, v.Signature, v.Responder, v6AcceptDomain(v.Protocol), v.payload())
}

func FormatInteractiveInviteV6URI(v InteractiveInviteV6) (string, error) {
	if err := VerifyInteractiveInviteV6(v); err != nil {
		return "", err
	}
	return formatInteractiveV6URI("invite", v)
}

func FormatInteractiveAcceptV6URI(v InteractiveAcceptV6, inviteURI string) (string, error) {
	if err := VerifyInteractiveAcceptV6(v, inviteURI); err != nil {
		return "", err
	}
	return formatInteractiveV6URI("accept", v)
}

func ParseInteractiveInviteV6URI(raw string) (InteractiveInviteV6, error) {
	var v InteractiveInviteV6
	if err := parseInteractiveV6URI(raw, "invite", &v); err != nil {
		return v, err
	}
	return v, VerifyInteractiveInviteV6(v)
}

func ParseInteractiveAcceptV6URI(raw string) (InteractiveAcceptV6, error) {
	var v InteractiveAcceptV6
	if err := parseInteractiveV6URI(raw, "accept", &v); err != nil {
		return v, err
	}
	if v.SchemaVersion != InteractiveSessionV6Schema || !validV6AcceptVersion(v.Protocol, v.MessageType) || !validHexSize(v.SessionID, 16) || v.CoreDigest != digestString([]byte(v.CoreAcceptURI)) {
		return v, errors.New("Interactive Accept v6 envelope is invalid")
	}
	core, err := ParseInteractiveAcceptV5URI(v.CoreAcceptURI)
	if err != nil || core.SessionID != v.SessionID || core.Initiator != v.Initiator || core.Responder != v.Responder {
		return v, errors.New("v6 Accept is not bound to its signed v5 transcript")
	}
	if err := validateV6EnvelopeExtension(v.Protocol, v.MessageType, v.Responder, v.Prediction, v.Predictions, v.Profile, v.SessionID, v.CoreDigest, core.ICE); err != nil {
		return v, err
	}
	if err := verifyInteractiveV5(v.PublicKey, v.Signature, v.Responder, v6AcceptDomain(v.Protocol), v.payload()); err != nil {
		return v, err
	}
	return v, nil
}

func InteractiveV6URIType(raw string) string {
	if !strings.HasPrefix(raw, InteractiveV6URIPath) {
		return ""
	}
	path := strings.TrimPrefix(raw, InteractiveV6URIPath)
	kind, _, ok := strings.Cut(path, "/")
	if ok && (kind == "invite" || kind == "accept") {
		return kind
	}
	return ""
}

func formatInteractiveV6URI(kind string, value any) (string, error) {
	body, err := json.Marshal(value)
	if err != nil {
		return "", err
	}
	if len(body) > InteractiveV6MaxPayload {
		return "", errors.New("v6 payload exceeds bound")
	}
	uri := InteractiveV6URIPath + kind + "/" + base64.RawURLEncoding.EncodeToString(body)
	if len(uri) > InteractiveV6MaxBytes {
		return "", errors.New("v6 URI exceeds bound")
	}
	return uri, nil
}

func parseInteractiveV6URI(raw, kind string, target any) error {
	if len(raw) == 0 || len(raw) > InteractiveV6MaxBytes || strings.TrimSpace(raw) != raw {
		return errors.New("v6 URI is empty, oversized, or padded")
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "prnlconnect" || u.Host != "session" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.RawPath != "" {
		return errors.New("expected a canonical v6 URI")
	}
	path := strings.TrimPrefix(u.Path, "/v6/")
	prefix := kind + "/"
	if !strings.HasPrefix(path, prefix) || strings.Contains(strings.TrimPrefix(path, prefix), "/") {
		return errors.New("v6 message type does not match URI")
	}
	encoded := strings.TrimPrefix(path, prefix)
	body, err := base64.RawURLEncoding.Strict().DecodeString(encoded)
	if err != nil || len(body) == 0 || len(body) > InteractiveV6MaxPayload || base64.RawURLEncoding.EncodeToString(body) != encoded {
		return errors.New("v6 URI payload is malformed or oversized")
	}
	return parseCanonical(body, InteractiveV6MaxPayload, target)
}

func validatePredictionV6(p *PredictedCandidateV6) error {
	return validatePredictionModelsV6(p, false)
}

func validatePredictionV61(p *PredictedCandidateV6) error {
	return validatePredictionModelsV6(p, true)
}

func validatePredictionModelsV6(p *PredictedCandidateV6, portfolio bool) error {
	if p == nil {
		return nil
	}
	if p.Provenance != "predicted-unverified" || !validPredictionModelV6(p.Model, portfolio) ||
		!validHexSize(p.BasisSHA256, 32) || p.OwnerNetworkGeneration == 0 || p.OwnerSocketGeneration == 0 ||
		p.IssuedAtUnixMillis <= 0 || p.TTLMillis == 0 || time.Duration(p.TTLMillis)*time.Millisecond > InteractiveV6MaxTTL || len(p.Candidate) == 0 || len(p.Candidate) > InteractiveSessionV5MaxCandidateBytes {
		return errors.New("predicted candidate metadata is outside its limits")
	}
	maxPriority := uint32(1)
	if portfolio {
		// v6.1 gives the bounded signed portfolio a tiny priority range so Pion
		// can try models in their signed order after a failed pair. These values
		// remain far below ordinary host/srflx priorities.
		maxPriority = uint32(InteractiveV6MaxPredictions + 1)
	}
	candidate, err := ice.UnmarshalCandidate(p.Candidate)
	if err != nil || candidate == nil || !candidate.NetworkType().IsUDP() || candidate.Component() != 1 || candidate.Type() != ice.CandidateTypeServerReflexive || candidate.Priority() == 0 || candidate.Priority() > maxPriority {
		return errors.New("prediction must be one lowest-priority UDP server-reflexive candidate")
	}
	address, err := netip.ParseAddr(candidate.Address())
	if err != nil || candidate.Port() < 1 || candidate.Port() > 65535 {
		return errors.New("predicted candidate endpoint is invalid")
	}
	endpoint := candidateMultiaddr(address, candidate.Port())
	if !netpolicy.IsPublicMultiaddr(endpoint) {
		return errors.New("predicted candidate endpoint is outside public address policy")
	}
	return nil
}

func validV6InviteVersion(protocolID, messageType string) bool {
	return protocolID == InteractiveSessionV6ProtocolID && messageType == "invite-v6" ||
		protocolID == InteractiveSessionV61ProtocolID && messageType == "invite-v6.1"
}

func validV6AcceptVersion(protocolID, messageType string) bool {
	return protocolID == InteractiveSessionV6ProtocolID && messageType == "accept-v6" ||
		protocolID == InteractiveSessionV61ProtocolID && messageType == "accept-v6.1"
}

func v6InviteDomain(protocolID string) string {
	if protocolID == InteractiveSessionV61ProtocolID {
		return interactiveV61InviteDomain
	}
	return interactiveV6InviteDomain
}

func v6AcceptDomain(protocolID string) string {
	if protocolID == InteractiveSessionV61ProtocolID {
		return interactiveV61AcceptDomain
	}
	return interactiveV6AcceptDomain
}

func validateV6EnvelopeExtension(protocolID, messageType, owner string, prediction *PredictedCandidateV6,
	predictions []PredictedCandidateV6, profile *ConnectivityProfileV61, sessionID, transcriptDigest string,
	iceParameters InteractiveICEParametersV5) error {
	if protocolID == InteractiveSessionV6ProtocolID {
		if len(predictions) != 0 || profile != nil {
			return errors.New("v6.0 cannot carry v6.1 connectivity fields")
		}
		if err := validatePredictionV6(prediction); err != nil {
			return err
		}
		return validatePredictionBindingV6(prediction, iceParameters)
	}
	if protocolID != InteractiveSessionV61ProtocolID ||
		(messageType != "invite-v6.1" && messageType != "accept-v6.1") || prediction != nil {
		return errors.New("v6 connectivity extension does not match its protocol version")
	}
	return validateV61Extension(messageType, owner, sessionID, transcriptDigest, iceParameters, predictions, profile)
}

func validateV61Extension(messageType, owner, sessionID, transcriptDigest string, iceParameters InteractiveICEParametersV5,
	predictions []PredictedCandidateV6, profile *ConnectivityProfileV61) error {
	return validateConnectivityExtension(messageType, owner, sessionID, transcriptDigest, iceParameters, predictions, profile, InteractiveV6MaxTTL)
}

func validateConnectivityExtension(messageType, owner, sessionID, transcriptDigest string, iceParameters InteractiveICEParametersV5,
	predictions []PredictedCandidateV6, profile *ConnectivityProfileV61, maxProfileTTL time.Duration) error {
	if (messageType != "invite-v6.1" && messageType != "accept-v6.1") || profile == nil {
		return errors.New("v6.1 requires a signed connectivity profile")
	}
	if len(predictions) > InteractiveV6MaxPredictions {
		return errors.New("v6.1 predicted candidates exceed the shared candidate budget")
	}
	maxCapabilities := InteractiveV6MaxCapabilities
	if maxProfileTTL > InteractiveV6MaxTTL {
		maxCapabilities = InteractiveV7MaxCapabilities
	}
	if (profile.SchemaVersion != connectivityProfileV61SchemaBase && profile.SchemaVersion != connectivityProfileV61SchemaWebRTC) || profile.SessionID != sessionID ||
		!validHexSize(profile.SessionID, 16) || profile.TranscriptSHA256 != transcriptDigest ||
		!validHexSize(profile.TranscriptSHA256, 32) || profile.IssuedAtUnixMillis <= 0 || profile.TTLMillis == 0 ||
		time.Duration(profile.TTLMillis)*time.Millisecond > maxProfileTTL ||
		len(profile.Capabilities) > maxCapabilities {
		return errors.New("v6.1 connectivity profile is malformed or outside its bounds")
	}
	if profile.SchemaVersion == connectivityProfileV61SchemaBase && len(profile.WebRTCDirectCandidates) != 0 {
		return errors.New("v6.1 base profile cannot carry WebRTC Direct candidates")
	}
	if profile.SchemaVersion == connectivityProfileV61SchemaWebRTC && (len(profile.WebRTCDirectCandidates) == 0 || len(profile.WebRTCDirectCandidates) > InteractiveV6MaxWebRTCCandidates) {
		return errors.New("v6.1 WebRTC profile must carry a bounded candidate set")
	}
	if iceParameters.Available && (profile.OwnerNetworkGeneration != iceParameters.NetworkGeneration ||
		profile.OwnerSocketGeneration != iceParameters.SocketGeneration || profile.OwnerNetworkGeneration == 0 || profile.OwnerSocketGeneration == 0) {
		return errors.New("v6.1 connectivity profile is not bound to the signed ICE generations")
	}
	previous := ""
	for _, capability := range profile.Capabilities {
		if !validConnectivityCapabilityV7(capability, maxProfileTTL > InteractiveV6MaxTTL) || capability <= previous {
			return errors.New("v6.1 connectivity profile capabilities are unknown, duplicated, or unordered")
		}
		previous = capability
	}
	if err := validateCapabilitySetV7(profile.Capabilities, profile.EnabledCapabilities, profile.AvailableCapabilities,
		maxCapabilities, maxProfileTTL > InteractiveV6MaxTTL); err != nil {
		return err
	}
	if profile.SchemaVersion == connectivityProfileV61SchemaWebRTC && !containsString(profile.Capabilities, "webrtc-direct") {
		return errors.New("v6.1 WebRTC profile is missing its signed transport capability")
	}
	if len(profile.WebRTCDirectCandidates) > 0 {
		if owner == "" || profile.OwnerNetworkGeneration == 0 {
			return errors.New("v6.1 WebRTC candidate owner generation is unavailable")
		}
		previousAddress := ""
		profileExpiry := time.UnixMilli(profile.IssuedAtUnixMillis).Add(time.Duration(profile.TTLMillis) * time.Millisecond)
		for _, candidate := range profile.WebRTCDirectCandidates {
			if candidate.Address <= previousAddress {
				return errors.New("v6.1 WebRTC candidates must be sorted and unique")
			}
			previousAddress = candidate.Address
			if len(candidate.Address) == 0 || len(candidate.Address) > InteractiveV6WebRTCCandidateMaxBytes ||
				strings.TrimSpace(candidate.Address) != candidate.Address || candidate.IssuedAtUnixMillis != profile.IssuedAtUnixMillis ||
				candidate.TTLMillis == 0 || candidate.TTLMillis > profile.TTLMillis ||
				candidate.OwnerNetworkGeneration != profile.OwnerNetworkGeneration {
				return errors.New("v6.1 WebRTC candidate freshness or generation is invalid")
			}
			if !freshUntil(candidate.IssuedAtUnixMillis, candidate.TTLMillis, profileExpiry) {
				return errors.New("v6.1 WebRTC candidate lifetime exceeds its signed profile")
			}
			if err := validateWebRTCDirectCandidateV61(candidate, owner); err != nil {
				return err
			}
		}
	}
	seen := make(map[string]struct{}, len(predictions))
	for index := range predictions {
		candidate := &predictions[index]
		if err := validatePredictionV61(candidate); err != nil {
			return err
		}
		if err := validatePredictionBindingV6(candidate, iceParameters); err != nil {
			return err
		}
		parsed, err := ice.UnmarshalCandidate(candidate.Candidate)
		if err != nil || parsed == nil {
			return errors.New("v6.1 predicted candidate is malformed")
		}
		key := fmt.Sprintf("%s|%s|%d", parsed.NetworkType(), parsed.Address(), parsed.Port())
		if _, duplicate := seen[key]; duplicate {
			return errors.New("v6.1 predicted candidate portfolio contains a duplicate endpoint")
		}
		seen[key] = struct{}{}
	}
	return nil
}

func validateV7ProfileExtension(messageType, owner, sessionID, transcriptDigest string, iceParameters InteractiveICEParametersV5,
	predictions []PredictedCandidateV6, profile *ConnectivityProfileV61) error {
	if err := validateConnectivityExtension(messageType, owner, sessionID, transcriptDigest, iceParameters, predictions, profile, InteractiveV7MaxSnapshotTTL); err != nil {
		return err
	}
	return validateV7PredictorCapabilities(predictions, profile)
}

func validateV7PredictorCapabilities(predictions []PredictedCandidateV6, profile *ConnectivityProfileV61) error {
	if profile == nil {
		return errors.New("v7 predictive capability profile is missing")
	}
	supported := make(map[string]struct{}, len(profile.Capabilities))
	enabled := make(map[string]struct{}, len(profile.EnabledCapabilities))
	available := make(map[string]struct{}, len(profile.AvailableCapabilities))
	for _, capability := range profile.Capabilities {
		supported[capability] = struct{}{}
	}
	for _, capability := range profile.EnabledCapabilities {
		enabled[capability] = struct{}{}
	}
	for _, capability := range profile.AvailableCapabilities {
		available[capability] = struct{}{}
	}
	models := make(map[string]struct{}, len(predictions))
	for _, prediction := range predictions {
		capability, ok := PredictionCapabilityV7(prediction.Model)
		if !ok {
			return errors.New("v7 prediction has no registered capability")
		}
		models[capability] = struct{}{}
		if _, ok := supported[capability]; !ok {
			return errors.New("v7 prediction model is absent from supported capabilities")
		}
		if _, ok := enabled[capability]; !ok {
			return errors.New("v7 prediction model is not marked enabled")
		}
		if _, ok := available[capability]; !ok {
			return errors.New("v7 prediction model is not marked available")
		}
	}
	for capability := range available {
		if strings.HasPrefix(capability, "predictor-") {
			if _, ok := models[capability]; !ok {
				return errors.New("v7 available predictor has no signed candidate")
			}
		}
	}
	_, predictiveAvailable := available["predictive-traversal"]
	if predictiveAvailable != (len(predictions) > 0) {
		return errors.New("v7 aggregate predictive availability differs from signed candidates")
	}
	return nil
}

func validConnectivityCapabilityV61(capability string) bool {
	switch capability {
	case "coordination-v2", "dcutr", "direct-genesis", "ice-assisted-quic", "predictive-traversal", "relay-v2", "webrtc-direct":
		return true
	default:
		return false
	}
}

func validConnectivityCapabilityV7(capability string, allowV7Only bool) bool {
	if validConnectivityCapabilityV61(capability) {
		return true
	}
	switch capability {
	case "automatic-port-mapping", "distributed-stun", "external-stun", "ipv4", "ipv6", "nat-self-discovery",
		"peer-assisted-coordination", "predictor-adaptive-statistical", "predictor-combined-portfolio", "predictor-evm",
		"predictor-n-plus-one", "predictor-psm", "predictor-variable-increment", "quic", "recovery", "tcp", "wss":
		return allowV7Only
	case "wss-coordinator-underlay":
		return allowV7Only
	default:
		return false
	}
}

// PredictionCapabilityV7 maps production model identifiers to their signed
// capability name. Unknown model labels remain invalid; callers must not
// advertise a capability from an unrecognized prediction.
func PredictionCapabilityV7(model string) (string, bool) {
	switch model {
	case "adaptive_statistical":
		return "predictor-adaptive-statistical", true
	case "combined":
		return "predictor-combined-portfolio", true
	case "evm":
		return "predictor-evm", true
	case "n_plus_1":
		return "predictor-n-plus-one", true
	case "psm":
		return "predictor-psm", true
	case "variable_increment":
		return "predictor-variable-increment", true
	default:
		return "", false
	}
}

func validateV7CoordinatorCapabilities(profile *ConnectivityProfileV61, coordinators []InteractiveCoordinatorEntryV4, coordinatorCandidateIssuedAt time.Time) error {
	if profile == nil {
		return errors.New("v7 coordinator capability profile is missing")
	}
	available := make(map[string]struct{}, len(profile.AvailableCapabilities))
	for _, capability := range profile.AvailableCapabilities {
		available[capability] = struct{}{}
	}
	hasCurrentEntry, hasWSSUnderlay := false, false
	profileIssuedAt := time.UnixMilli(profile.IssuedAtUnixMillis)
	for _, entry := range coordinators {
		if entry.FreshnessV7 == nil {
			for _, candidate := range entry.Candidates {
				if candidate.FreshnessTTLMillis > 0 {
					return errors.New("v7 coordinator candidate freshness has no coordinator signature")
				}
			}
			continue
		}
		if entry.TTLMillis == 0 || len(entry.Candidates) == 0 {
			continue
		}
		remainingAtCandidateIssue, err := InteractiveCoordinatorFreshnessRemainingV7(*entry.FreshnessV7, entry, coordinatorCandidateIssuedAt)
		if err != nil {
			return err
		}
		remainingAtProfileIssue, err := InteractiveCoordinatorFreshnessRemainingV7(*entry.FreshnessV7, entry, profileIssuedAt)
		if err != nil {
			return err
		}
		for _, candidate := range entry.Candidates {
			if candidate.FreshnessTTLMillis > 0 {
				remaining := remainingAtCandidateIssue[candidate.ObservationID]
				if remaining == 0 || candidate.FreshnessTTLMillis > remaining {
					return fmt.Errorf("v7 coordinator candidate TTL exceeds its coordinator-signed freshness (%d ms > %d ms)", candidate.FreshnessTTLMillis, remaining)
				}
			}
			if remainingAtProfileIssue[candidate.ObservationID] == 0 {
				continue
			}
			hasCurrentEntry = true
			if candidate.Transport == "wss" {
				hasWSSUnderlay = true
			}
		}
	}
	for _, capability := range []string{"coordination-v2", "peer-assisted-coordination"} {
		if _, claimed := available[capability]; claimed && !hasCurrentEntry {
			return fmt.Errorf("v7 available capability %q has no signed current coordinator candidate", capability)
		}
	}
	if _, claimed := available["wss-coordinator-underlay"]; claimed && !hasWSSUnderlay {
		return errors.New("v7 WSS coordinator-underlay availability has no signed WSS coordinator candidate")
	}
	return nil
}

// validateCapabilitySetV7 preserves the distinction between mechanisms built
// into the implementation, locally enabled policy, and currently usable
// evidence. Availability is never inferred from support alone.
func validateCapabilitySetV7(supported, enabled, available []string, maxCapabilities int, allowV7Only bool) error {
	validate := func(name string, values []string) error {
		if len(values) > maxCapabilities {
			return fmt.Errorf("v7 %s capability list exceeds its bound", name)
		}
		previous := ""
		for _, value := range values {
			if !validConnectivityCapabilityV7(value, allowV7Only) || value <= previous {
				return fmt.Errorf("v7 %s capabilities are unknown, duplicated, or unordered", name)
			}
			previous = value
		}
		return nil
	}
	if err := validate("supported", supported); err != nil {
		return err
	}
	if err := validate("enabled", enabled); err != nil {
		return err
	}
	if err := validate("available", available); err != nil {
		return err
	}
	supportedSet := make(map[string]struct{}, len(supported))
	for _, value := range supported {
		supportedSet[value] = struct{}{}
	}
	enabledSet := make(map[string]struct{}, len(enabled))
	for _, value := range enabled {
		if _, ok := supportedSet[value]; !ok {
			return fmt.Errorf("v7 enabled capability %q is not supported", value)
		}
		enabledSet[value] = struct{}{}
	}
	for _, value := range available {
		if _, ok := enabledSet[value]; !ok {
			return fmt.Errorf("v7 available capability %q is not enabled", value)
		}
	}
	return nil
}

// ConnectivityProfileFreshV61 bounds the signed profile to the sender's
// short-lived invitation evidence window. The profile remains a claim, even
// when its signature and freshness validate.
func ConnectivityProfileFreshV61(profile *ConnectivityProfileV61, now time.Time) bool {
	if profile == nil || now.IsZero() || profile.IssuedAtUnixMillis <= 0 || profile.TTLMillis == 0 ||
		time.Duration(profile.TTLMillis)*time.Millisecond > InteractiveV6MaxTTL {
		return false
	}
	issued := time.UnixMilli(profile.IssuedAtUnixMillis)
	return !issued.After(now) && now.Before(issued.Add(time.Duration(profile.TTLMillis)*time.Millisecond))
}

// ConnectivityProfileFreshV7 validates the longer parent-session capability
// record. Individual candidates, ICE credentials, predictions, and WebRTC
// hints retain their own independently signed freshness windows.
func ConnectivityProfileFreshV7(profile *ConnectivityProfileV61, now time.Time) bool {
	if profile == nil || now.IsZero() || profile.IssuedAtUnixMillis <= 0 || profile.TTLMillis == 0 ||
		time.Duration(profile.TTLMillis)*time.Millisecond > InteractiveV7MaxSnapshotTTL {
		return false
	}
	issued := time.UnixMilli(profile.IssuedAtUnixMillis)
	return !issued.After(now) && now.Before(issued.Add(time.Duration(profile.TTLMillis)*time.Millisecond))
}

// InteractiveV61SessionExpiry derives the parent Invite lifetime from the
// signed v6.1 profile issue time. Profile/candidate TTLs remain independent
// short freshness bounds and are never renewed by importing the message.
func InteractiveV61SessionExpiry(profile *ConnectivityProfileV61) (time.Time, bool) {
	if profile == nil || profile.IssuedAtUnixMillis <= 0 || profile.TTLMillis == 0 ||
		time.Duration(profile.TTLMillis)*time.Millisecond > InteractiveV6MaxTTL {
		return time.Time{}, false
	}
	issued := time.UnixMilli(profile.IssuedAtUnixMillis)
	return issued.Add(InteractiveV61SessionLifetime), true
}

// InteractiveV61SessionFresh reports whether the signed parent Invite is
// within its user-facing lifetime. It deliberately does not imply that any
// short-lived endpoint, ICE credential, STUN observation, or prediction is
// still fresh.
func InteractiveV61SessionFresh(profile *ConnectivityProfileV61, now time.Time) bool {
	if profile == nil || now.IsZero() {
		return false
	}
	expires, ok := InteractiveV61SessionExpiry(profile)
	if !ok {
		return false
	}
	issued := time.UnixMilli(profile.IssuedAtUnixMillis)
	return !issued.After(now) && now.Before(expires)
}

func clonePredictionsV61(predictions []PredictedCandidateV6) []PredictedCandidateV6 {
	if predictions == nil {
		return nil
	}
	return append([]PredictedCandidateV6(nil), predictions...)
}

func cloneConnectivityProfileV61(profile *ConnectivityProfileV61) *ConnectivityProfileV61 {
	if profile == nil {
		return nil
	}
	copy := *profile
	copy.Capabilities = append([]string(nil), profile.Capabilities...)
	copy.EnabledCapabilities = append([]string(nil), profile.EnabledCapabilities...)
	copy.AvailableCapabilities = append([]string(nil), profile.AvailableCapabilities...)
	copy.WebRTCDirectCandidates = append([]WebRTCDirectCandidateV61(nil), profile.WebRTCDirectCandidates...)
	return &copy
}

func validateWebRTCDirectCandidateV61(candidate WebRTCDirectCandidateV61, owner string) error {
	if candidate.Provenance != "owned-public-listener" && candidate.Provenance != "autonat-confirmed" &&
		candidate.Provenance != "active-port-mapping-lease" && candidate.Provenance != "diagnostic-loopback" {
		return errors.New("v6.1 WebRTC candidate provenance is unknown")
	}
	address, err := multiaddr.NewMultiaddr(candidate.Address)
	if err != nil {
		return errors.New("v6.1 WebRTC candidate address is malformed")
	}
	info, err := peer.AddrInfoFromP2pAddr(address)
	if err != nil || info.ID.String() != owner || len(info.Addrs) != 1 {
		return errors.New("v6.1 WebRTC candidate must bind to its signing Peer ID")
	}
	base := info.Addrs[0]
	if _, err := base.ValueForProtocol(multiaddr.P_CIRCUIT); err == nil {
		return errors.New("v6.1 WebRTC candidate cannot be a Relay circuit")
	}
	if _, err := base.ValueForProtocol(multiaddr.P_UDP); err != nil {
		return errors.New("v6.1 WebRTC candidate must use UDP")
	}
	if _, err := base.ValueForProtocol(multiaddr.P_WEBRTC_DIRECT); err != nil {
		return errors.New("v6.1 WebRTC candidate must name the libp2p WebRTC Direct transport")
	}
	port, err := base.ValueForProtocol(multiaddr.P_UDP)
	if err != nil || port == "0" {
		return errors.New("v6.1 WebRTC candidate port is invalid")
	}
	var ip netip.Addr
	if raw, err := base.ValueForProtocol(multiaddr.P_IP4); err == nil {
		ip, err = netip.ParseAddr(raw)
		if err != nil || !ip.Is4() {
			return errors.New("v6.1 WebRTC candidate IP literal is invalid")
		}
	} else if raw, err := base.ValueForProtocol(multiaddr.P_IP6); err == nil {
		ip, err = netip.ParseAddr(raw)
		if err != nil || !ip.Is6() {
			return errors.New("v6.1 WebRTC candidate IP literal is invalid")
		}
	} else {
		return errors.New("v6.1 WebRTC candidate requires a literal IP address")
	}
	certhashes, known := 0, true
	multiaddr.ForEach(base, func(component multiaddr.Component) bool {
		switch component.Protocol().Code {
		case multiaddr.P_IP4, multiaddr.P_IP6, multiaddr.P_UDP, multiaddr.P_WEBRTC_DIRECT:
		case multiaddr.P_CERTHASH:
			certhashes++
		default:
			known = false
		}
		return true
	})
	if !known || certhashes == 0 || certhashes > 2 {
		return errors.New("v6.1 WebRTC candidate protocols or certificate hashes are invalid")
	}
	public := netpolicy.IsPublicMultiaddr(base)
	loopback := ip.IsLoopback()
	if public {
		if candidate.DiagnosticLoopback || candidate.Provenance == "diagnostic-loopback" {
			return errors.New("public v6.1 WebRTC candidates cannot use diagnostic provenance")
		}
		return nil
	}
	if !loopback || !candidate.DiagnosticLoopback || candidate.Provenance != "diagnostic-loopback" {
		return errors.New("v6.1 WebRTC candidate is outside public endpoint policy")
	}
	return nil
}

func freshUntil(issuedMillis int64, ttlMillis uint32, profileExpiry time.Time) bool {
	issued := time.UnixMilli(issuedMillis)
	return issued.Before(profileExpiry) && !issued.Add(time.Duration(ttlMillis)*time.Millisecond).After(profileExpiry)
}

func validPredictionModelV6(model string, portfolio bool) bool {
	switch model {
	case "n_plus_1", "evm":
		return true
	case "psm", "variable_increment", "adaptive_statistical", "combined":
		return portfolio
	default:
		return false
	}
}

func candidateMultiaddr(address netip.Addr, port int) multiaddr.Multiaddr {
	protocol := "ip4"
	if address.Is6() {
		protocol = "ip6"
	}
	result, _ := multiaddr.NewMultiaddr(fmt.Sprintf("/%s/%s/udp/%d/quic-v1", protocol, address, port))
	return result
}

// PredictionFreshV6 uses the signed local issue time and bounded lifetime.
// Expiry means the receiver should omit this hint and continue with the
// wrapped v5 connectivity lifecycle.
func PredictionFreshV6(p *PredictedCandidateV6, now time.Time) bool {
	if p == nil || now.IsZero() || p.IssuedAtUnixMillis <= 0 || p.TTLMillis == 0 || time.Duration(p.TTLMillis)*time.Millisecond > InteractiveV6MaxTTL {
		return false
	}
	issued := time.UnixMilli(p.IssuedAtUnixMillis)
	return !issued.After(now) && now.Before(issued.Add(time.Duration(p.TTLMillis)*time.Millisecond))
}

func validatePredictionBindingV6(p *PredictedCandidateV6, iceParameters InteractiveICEParametersV5) error {
	if p == nil {
		return nil
	}
	if !iceParameters.Available || p.OwnerNetworkGeneration != iceParameters.NetworkGeneration ||
		p.OwnerSocketGeneration != iceParameters.SocketGeneration {
		return errors.New("prediction is not bound to the signed ICE socket generation")
	}
	predicted, err := ice.UnmarshalCandidate(p.Candidate)
	if err != nil || predicted == nil || predicted.RelatedAddress() == nil {
		return errors.New("prediction is not related to a signed shared-socket candidate")
	}
	for _, raw := range iceParameters.Candidates {
		base, parseErr := ice.UnmarshalCandidate(raw)
		if parseErr != nil || base == nil || !base.NetworkType().IsUDP() || base.Component() != 1 {
			continue
		}
		if base.Type() == ice.CandidateTypeHost &&
			base.Address() == predicted.RelatedAddress().Address && base.Port() == predicted.RelatedAddress().Port {
			return nil
		}
		// The normal candidate policy intentionally excludes private host
		// endpoints from the signed Invite. A signed server-reflexive candidate
		// still carries Pion's related local tuple, which binds the prediction
		// to the shared socket without adding that private endpoint as a route.
		if base.Type() == ice.CandidateTypeServerReflexive && base.RelatedAddress() != nil &&
			base.RelatedAddress().Address == predicted.RelatedAddress().Address &&
			base.RelatedAddress().Port == predicted.RelatedAddress().Port {
			return nil
		}
	}
	return errors.New("prediction related endpoint is absent from signed shared-socket candidate tuples")
}

func clonePredictionV6(p *PredictedCandidateV6) *PredictedCandidateV6 {
	if p == nil {
		return nil
	}
	copy := *p
	return &copy
}

func PredictionBasisDigestV6(ports []int) string {
	hash := sha256.New()
	for _, port := range ports {
		_, _ = fmt.Fprintf(hash, "%d\n", port)
	}
	return hex.EncodeToString(hash.Sum(nil))
}
