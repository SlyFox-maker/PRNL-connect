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
	InteractiveSessionV6Schema     = 6
	InteractiveSessionV6ProtocolID = "/pornaul/interactive-invite/6.0.0"
	InteractiveV6URIPath           = "prnlconnect://session/v6/"
	InteractiveV6MaxBytes          = 64 << 10
	InteractiveV6MaxPayload        = 48 << 10
	InteractiveV6MaxTTL            = 15 * time.Second
	interactiveV6InviteDomain      = "PRNL CONNECT Interactive Invite v6 prediction\x00"
	interactiveV6AcceptDomain      = "PRNL CONNECT Interactive Accept v6 prediction\x00"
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

type InteractiveInviteV6 struct {
	SchemaVersion int                   `json:"schema"`
	MessageType   string                `json:"type"`
	Protocol      string                `json:"protocol"`
	SessionID     string                `json:"session_id"`
	Initiator     string                `json:"initiator_peer_id"`
	CoreInviteURI string                `json:"core_invite_v5_uri"`
	CoreDigest    string                `json:"core_v5_sha256"`
	Prediction    *PredictedCandidateV6 `json:"prediction,omitempty"`
	PublicKey     []byte                `json:"public_key"`
	Signature     []byte                `json:"signature"`
}

type interactiveInviteV6Payload struct {
	SchemaVersion int                   `json:"schema"`
	MessageType   string                `json:"type"`
	Protocol      string                `json:"protocol"`
	SessionID     string                `json:"session_id"`
	Initiator     string                `json:"initiator_peer_id"`
	CoreInviteURI string                `json:"core_invite_v5_uri"`
	CoreDigest    string                `json:"core_v5_sha256"`
	Prediction    *PredictedCandidateV6 `json:"prediction,omitempty"`
	PublicKey     []byte                `json:"public_key"`
}

func (v InteractiveInviteV6) payload() interactiveInviteV6Payload {
	return interactiveInviteV6Payload{v.SchemaVersion, v.MessageType, v.Protocol, v.SessionID,
		v.Initiator, v.CoreInviteURI, v.CoreDigest, clonePredictionV6(v.Prediction), v.PublicKey}
}

type InteractiveAcceptV6 struct {
	SchemaVersion int                   `json:"schema"`
	MessageType   string                `json:"type"`
	Protocol      string                `json:"protocol"`
	SessionID     string                `json:"session_id"`
	Initiator     string                `json:"initiator_peer_id"`
	Responder     string                `json:"responder_peer_id"`
	InviteDigest  string                `json:"invite_v6_sha256"`
	CoreAcceptURI string                `json:"core_accept_v5_uri"`
	CoreDigest    string                `json:"core_v5_sha256"`
	Prediction    *PredictedCandidateV6 `json:"prediction,omitempty"`
	PublicKey     []byte                `json:"public_key"`
	Signature     []byte                `json:"signature"`
}

type interactiveAcceptV6Payload struct {
	SchemaVersion int                   `json:"schema"`
	MessageType   string                `json:"type"`
	Protocol      string                `json:"protocol"`
	SessionID     string                `json:"session_id"`
	Initiator     string                `json:"initiator_peer_id"`
	Responder     string                `json:"responder_peer_id"`
	InviteDigest  string                `json:"invite_v6_sha256"`
	CoreAcceptURI string                `json:"core_accept_v5_uri"`
	CoreDigest    string                `json:"core_v5_sha256"`
	Prediction    *PredictedCandidateV6 `json:"prediction,omitempty"`
	PublicKey     []byte                `json:"public_key"`
}

func (v InteractiveAcceptV6) payload() interactiveAcceptV6Payload {
	return interactiveAcceptV6Payload{v.SchemaVersion, v.MessageType, v.Protocol, v.SessionID,
		v.Initiator, v.Responder, v.InviteDigest, v.CoreAcceptURI, v.CoreDigest,
		clonePredictionV6(v.Prediction), v.PublicKey}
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

func VerifyInteractiveInviteV6(v InteractiveInviteV6) error {
	if v.SchemaVersion != InteractiveSessionV6Schema || v.MessageType != "invite-v6" ||
		v.Protocol != InteractiveSessionV6ProtocolID || !validHexSize(v.SessionID, 16) ||
		v.CoreDigest != digestString([]byte(v.CoreInviteURI)) {
		return errors.New("Interactive Invite v6 envelope is invalid")
	}
	core, err := ParseInteractiveInviteV5URI(v.CoreInviteURI)
	if err != nil || core.SessionID != v.SessionID || core.Initiator != v.Initiator {
		return errors.New("v6 Invite is not bound to its signed v5 transcript")
	}
	if err := validatePredictionV6(v.Prediction); err != nil {
		return err
	}
	if err := validatePredictionBindingV6(v.Prediction, core.ICE); err != nil {
		return err
	}
	return verifyInteractiveV5(v.PublicKey, v.Signature, v.Initiator, interactiveV6InviteDomain, v.payload())
}

func NewInteractiveAcceptV6(key libcrypto.PrivKey, inviteURI, coreAcceptURI string, prediction *PredictedCandidateV6) (InteractiveAcceptV6, error) {
	if key == nil {
		return InteractiveAcceptV6{}, errors.New("v6 identity key is required")
	}
	inv, err := ParseInteractiveInviteV6URI(inviteURI)
	if err != nil {
		return InteractiveAcceptV6{}, err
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

func VerifyInteractiveAcceptV6(v InteractiveAcceptV6, inviteURI string) error {
	if v.SchemaVersion != InteractiveSessionV6Schema || v.MessageType != "accept-v6" ||
		v.Protocol != InteractiveSessionV6ProtocolID || v.InviteDigest != digestString([]byte(inviteURI)) ||
		v.CoreDigest != digestString([]byte(v.CoreAcceptURI)) {
		return errors.New("Interactive Accept v6 envelope is invalid or not bound to the exact Invite")
	}
	inv, err := ParseInteractiveInviteV6URI(inviteURI)
	if err != nil || v.SessionID != inv.SessionID || v.Initiator != inv.Initiator {
		return errors.New("v6 Accept names another session")
	}
	coreAccept, err := ParseInteractiveAcceptV5URI(v.CoreAcceptURI)
	if err != nil || coreAccept.SessionID != v.SessionID || coreAccept.Initiator != v.Initiator || coreAccept.Responder != v.Responder {
		return errors.New("v6 Accept identity does not match wrapped v5 Accept")
	}
	if err := VerifyInteractiveAcceptV5(coreAccept, inv.CoreInviteURI); err != nil {
		return err
	}
	if err := validatePredictionV6(v.Prediction); err != nil {
		return err
	}
	if err := validatePredictionBindingV6(v.Prediction, coreAccept.ICE); err != nil {
		return err
	}
	return verifyInteractiveV5(v.PublicKey, v.Signature, v.Responder, interactiveV6AcceptDomain, v.payload())
}

// VerifyInteractiveAcceptV6Bound verifies a response against the exact
// locally issued outer Invite digest and exact inner v5 Invite digest. The
// normal v5 connection path subsequently verifies the complete v5 transcript
// and responder signature before it installs any candidate or starts checks.
func VerifyInteractiveAcceptV6Bound(v InteractiveAcceptV6, expectedInviteDigest, expectedV5InviteDigest, expectedInitiator string) error {
	if v.SchemaVersion != InteractiveSessionV6Schema || v.MessageType != "accept-v6" ||
		v.Protocol != InteractiveSessionV6ProtocolID || v.InviteDigest != expectedInviteDigest ||
		v.CoreDigest != digestString([]byte(v.CoreAcceptURI)) || v.Initiator != expectedInitiator {
		return errors.New("v6 Accept is not bound to the active exact Invite")
	}
	core, err := ParseInteractiveAcceptV5URI(v.CoreAcceptURI)
	if err != nil || core.SessionID != v.SessionID || core.Initiator != v.Initiator || core.Responder != v.Responder || core.InviteDigest != expectedV5InviteDigest {
		return errors.New("v6 Accept does not match the active signed v5 transcript")
	}
	if err := validatePredictionV6(v.Prediction); err != nil {
		return err
	}
	if err := validatePredictionBindingV6(v.Prediction, core.ICE); err != nil {
		return err
	}
	return verifyInteractiveV5(v.PublicKey, v.Signature, v.Responder, interactiveV6AcceptDomain, v.payload())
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
	if v.SchemaVersion != InteractiveSessionV6Schema || v.MessageType != "accept-v6" || v.Protocol != InteractiveSessionV6ProtocolID || !validHexSize(v.SessionID, 16) || v.CoreDigest != digestString([]byte(v.CoreAcceptURI)) {
		return v, errors.New("Interactive Accept v6 envelope is invalid")
	}
	core, err := ParseInteractiveAcceptV5URI(v.CoreAcceptURI)
	if err != nil || core.SessionID != v.SessionID || core.Initiator != v.Initiator || core.Responder != v.Responder {
		return v, errors.New("v6 Accept is not bound to its signed v5 transcript")
	}
	if err := validatePredictionV6(v.Prediction); err != nil {
		return v, err
	}
	if err := validatePredictionBindingV6(v.Prediction, core.ICE); err != nil {
		return v, err
	}
	if err := verifyInteractiveV5(v.PublicKey, v.Signature, v.Responder, interactiveV6AcceptDomain, v.payload()); err != nil {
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
	if p == nil {
		return nil
	}
	if p.Provenance != "predicted-unverified" || (p.Model != "n_plus_1" && p.Model != "evm") ||
		!validHexSize(p.BasisSHA256, 32) || p.OwnerNetworkGeneration == 0 || p.OwnerSocketGeneration == 0 ||
		p.IssuedAtUnixMillis <= 0 || p.TTLMillis == 0 || time.Duration(p.TTLMillis)*time.Millisecond > InteractiveV6MaxTTL || len(p.Candidate) == 0 || len(p.Candidate) > InteractiveSessionV5MaxCandidateBytes {
		return errors.New("predicted candidate metadata is outside its limits")
	}
	candidate, err := ice.UnmarshalCandidate(p.Candidate)
	if err != nil || candidate == nil || !candidate.NetworkType().IsUDP() || candidate.Component() != 1 || candidate.Type() != ice.CandidateTypeServerReflexive || candidate.Priority() > 1 {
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
