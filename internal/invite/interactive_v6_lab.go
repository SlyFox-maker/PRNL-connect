//go:build pornaul_lab && linux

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
	ice "github.com/pion/ice/v4"
)

// Experimental Invite v6 exists only in the Linux laboratory binary. It wraps
// the unchanged signed v5 transcript and carries at most one explicitly
// unverified prediction per participant. It is not a production protocol.
const (
	InteractiveSessionV6LabSchema = 6
	InteractiveV6LabURIPath       = "prnlconnect://session/v6-lab/"
	InteractiveV6LabMaxBytes      = 64 << 10
	InteractiveV6LabMaxPayload    = 48 << 10
	InteractiveV6LabMaxTTL        = 15 * time.Second
	interactiveV6LabInviteDomain  = "PRNL CONNECT laboratory Interactive Invite v6 prediction\x00"
	interactiveV6LabAcceptDomain  = "PRNL CONNECT laboratory Interactive Accept v6 prediction\x00"
)

// NormalizeInteractiveV6LabText applies the existing bounded session-URI
// formatting rules to the isolated test-only v6 envelope. The standard build
// does not contain this function or recognize the v6 URI.
func NormalizeInteractiveV6LabText(raw string) (string, error) {
	if len(raw) == 0 || len(raw) > InteractiveV6LabMaxBytes || strings.Trim(raw, " \t") != raw {
		return "", errors.New("laboratory Invite v6 text is empty, oversized, or padded")
	}
	if strings.HasSuffix(raw, "\r\n") {
		raw = strings.TrimSuffix(raw, "\r\n")
	} else if strings.HasSuffix(raw, "\n") {
		raw = strings.TrimSuffix(raw, "\n")
	}
	if strings.HasSuffix(raw, "\r") || strings.HasSuffix(raw, "\n") || strings.Count(strings.ToLower(raw), "prnlconnect://") != 1 {
		return "", errors.New("laboratory Invite v6 text must contain one complete URI")
	}
	if !strings.HasPrefix(raw, InteractiveV6LabURIPath) {
		return "", errors.New("laboratory Invite v6 URI path is invalid")
	}
	normalized := normalizeSessionURI(raw, InteractiveV6LabURIPath, "invite", "accept")
	if strings.ContainsAny(normalized, " \t\r\n") || len(normalized) == 0 || len(normalized) > InteractiveV6LabMaxBytes {
		return "", errors.New("laboratory Invite v6 URI exceeds the normalization bounds")
	}
	return normalized, nil
}

type PredictedCandidateV6Lab struct {
	Provenance             string `json:"provenance"`
	Model                  string `json:"model"`
	Candidate              string `json:"candidate"`
	BasisSHA256            string `json:"basis_sha256"`
	OwnerNetworkGeneration uint64 `json:"owner_network_generation"`
	OwnerSocketGeneration  uint64 `json:"owner_socket_generation"`
	TTLMillis              uint32 `json:"ttl_ms"`
}

type InteractiveInviteV6Lab struct {
	SchemaVersion int                      `json:"schema"`
	MessageType   string                   `json:"type"`
	Protocol      string                   `json:"protocol"`
	SessionID     string                   `json:"session_id"`
	Initiator     string                   `json:"initiator_peer_id"`
	CoreInviteURI string                   `json:"core_invite_v5_uri"`
	CoreDigest    string                   `json:"core_v5_sha256"`
	Prediction    *PredictedCandidateV6Lab `json:"prediction,omitempty"`
	PublicKey     []byte                   `json:"public_key"`
	Signature     []byte                   `json:"signature"`
}

type interactiveInviteV6LabPayload struct {
	SchemaVersion int                      `json:"schema"`
	MessageType   string                   `json:"type"`
	Protocol      string                   `json:"protocol"`
	SessionID     string                   `json:"session_id"`
	Initiator     string                   `json:"initiator_peer_id"`
	CoreInviteURI string                   `json:"core_invite_v5_uri"`
	CoreDigest    string                   `json:"core_v5_sha256"`
	Prediction    *PredictedCandidateV6Lab `json:"prediction,omitempty"`
	PublicKey     []byte                   `json:"public_key"`
}

func (v InteractiveInviteV6Lab) payload() interactiveInviteV6LabPayload {
	return interactiveInviteV6LabPayload{v.SchemaVersion, v.MessageType, v.Protocol, v.SessionID,
		v.Initiator, v.CoreInviteURI, v.CoreDigest, clonePredictionV6Lab(v.Prediction), v.PublicKey}
}

type InteractiveAcceptV6Lab struct {
	SchemaVersion int                      `json:"schema"`
	MessageType   string                   `json:"type"`
	Protocol      string                   `json:"protocol"`
	SessionID     string                   `json:"session_id"`
	Initiator     string                   `json:"initiator_peer_id"`
	Responder     string                   `json:"responder_peer_id"`
	InviteDigest  string                   `json:"invite_v6_sha256"`
	CoreAcceptURI string                   `json:"core_accept_v5_uri"`
	CoreDigest    string                   `json:"core_v5_sha256"`
	Prediction    *PredictedCandidateV6Lab `json:"prediction,omitempty"`
	PublicKey     []byte                   `json:"public_key"`
	Signature     []byte                   `json:"signature"`
}

type interactiveAcceptV6LabPayload struct {
	SchemaVersion int                      `json:"schema"`
	MessageType   string                   `json:"type"`
	Protocol      string                   `json:"protocol"`
	SessionID     string                   `json:"session_id"`
	Initiator     string                   `json:"initiator_peer_id"`
	Responder     string                   `json:"responder_peer_id"`
	InviteDigest  string                   `json:"invite_v6_sha256"`
	CoreAcceptURI string                   `json:"core_accept_v5_uri"`
	CoreDigest    string                   `json:"core_v5_sha256"`
	Prediction    *PredictedCandidateV6Lab `json:"prediction,omitempty"`
	PublicKey     []byte                   `json:"public_key"`
}

func (v InteractiveAcceptV6Lab) payload() interactiveAcceptV6LabPayload {
	return interactiveAcceptV6LabPayload{v.SchemaVersion, v.MessageType, v.Protocol, v.SessionID,
		v.Initiator, v.Responder, v.InviteDigest, v.CoreAcceptURI, v.CoreDigest,
		clonePredictionV6Lab(v.Prediction), v.PublicKey}
}

func NewInteractiveInviteV6Lab(key libcrypto.PrivKey, coreURI string, prediction *PredictedCandidateV6Lab) (InteractiveInviteV6Lab, error) {
	if key == nil {
		return InteractiveInviteV6Lab{}, errors.New("laboratory v6 identity key is required")
	}
	core, err := ParseInteractiveInviteV5URI(coreURI)
	if err != nil {
		return InteractiveInviteV6Lab{}, fmt.Errorf("wrapped v5 Invite is invalid: %w", err)
	}
	id, err := peer.IDFromPrivateKey(key)
	if err != nil || id.String() != core.Initiator {
		return InteractiveInviteV6Lab{}, errors.New("laboratory v6 signer does not match wrapped v5 Invite")
	}
	if err := validatePredictionV6Lab(prediction); err != nil {
		return InteractiveInviteV6Lab{}, err
	}
	if err := validatePredictionBindingV6Lab(prediction, core.ICE); err != nil {
		return InteractiveInviteV6Lab{}, err
	}
	publicKey, err := libcrypto.MarshalPublicKey(key.GetPublic())
	if err != nil {
		return InteractiveInviteV6Lab{}, err
	}
	v := InteractiveInviteV6Lab{SchemaVersion: InteractiveSessionV6LabSchema, MessageType: "invite-v6-lab",
		Protocol: "/pornaul/lab/interactive-invite/6.0.0", SessionID: core.SessionID, Initiator: core.Initiator,
		CoreInviteURI: coreURI, CoreDigest: digestString([]byte(coreURI)), Prediction: clonePredictionV6Lab(prediction), PublicKey: publicKey}
	if err := signInteractiveV5(key, interactiveV6LabInviteDomain, v.payload(), &v.Signature); err != nil {
		return InteractiveInviteV6Lab{}, err
	}
	return v, VerifyInteractiveInviteV6Lab(v)
}

func VerifyInteractiveInviteV6Lab(v InteractiveInviteV6Lab) error {
	if v.SchemaVersion != InteractiveSessionV6LabSchema || v.MessageType != "invite-v6-lab" ||
		v.Protocol != "/pornaul/lab/interactive-invite/6.0.0" || !validHexSize(v.SessionID, 16) ||
		v.CoreDigest != digestString([]byte(v.CoreInviteURI)) {
		return errors.New("laboratory Invite v6 envelope is invalid")
	}
	core, err := ParseInteractiveInviteV5URI(v.CoreInviteURI)
	if err != nil || core.SessionID != v.SessionID || core.Initiator != v.Initiator {
		return errors.New("laboratory v6 Invite is not bound to its signed v5 transcript")
	}
	if err := validatePredictionV6Lab(v.Prediction); err != nil {
		return err
	}
	if err := validatePredictionBindingV6Lab(v.Prediction, core.ICE); err != nil {
		return err
	}
	return verifyInteractiveV5(v.PublicKey, v.Signature, v.Initiator, interactiveV6LabInviteDomain, v.payload())
}

func NewInteractiveAcceptV6Lab(key libcrypto.PrivKey, inviteURI, coreAcceptURI string, prediction *PredictedCandidateV6Lab) (InteractiveAcceptV6Lab, error) {
	if key == nil {
		return InteractiveAcceptV6Lab{}, errors.New("laboratory v6 identity key is required")
	}
	inv, err := ParseInteractiveInviteV6LabURI(inviteURI)
	if err != nil {
		return InteractiveAcceptV6Lab{}, err
	}
	coreAccept, err := ParseInteractiveAcceptV5URI(coreAcceptURI)
	if err != nil {
		return InteractiveAcceptV6Lab{}, err
	}
	if err := VerifyInteractiveAcceptV5(coreAccept, inv.CoreInviteURI); err != nil {
		return InteractiveAcceptV6Lab{}, err
	}
	id, err := peer.IDFromPrivateKey(key)
	if err != nil || id.String() != coreAccept.Responder {
		return InteractiveAcceptV6Lab{}, errors.New("laboratory v6 signer does not match wrapped v5 Accept")
	}
	if err := validatePredictionV6Lab(prediction); err != nil {
		return InteractiveAcceptV6Lab{}, err
	}
	if err := validatePredictionBindingV6Lab(prediction, coreAccept.ICE); err != nil {
		return InteractiveAcceptV6Lab{}, err
	}
	publicKey, err := libcrypto.MarshalPublicKey(key.GetPublic())
	if err != nil {
		return InteractiveAcceptV6Lab{}, err
	}
	v := InteractiveAcceptV6Lab{SchemaVersion: InteractiveSessionV6LabSchema, MessageType: "accept-v6-lab",
		Protocol: "/pornaul/lab/interactive-invite/6.0.0", SessionID: inv.SessionID, Initiator: inv.Initiator,
		Responder: coreAccept.Responder, InviteDigest: digestString([]byte(inviteURI)), CoreAcceptURI: coreAcceptURI,
		CoreDigest: digestString([]byte(coreAcceptURI)), Prediction: clonePredictionV6Lab(prediction), PublicKey: publicKey}
	if err := signInteractiveV5(key, interactiveV6LabAcceptDomain, v.payload(), &v.Signature); err != nil {
		return InteractiveAcceptV6Lab{}, err
	}
	if err := VerifyInteractiveAcceptV6Lab(v, inviteURI); err != nil {
		return InteractiveAcceptV6Lab{}, err
	}
	return v, nil
}

func VerifyInteractiveAcceptV6Lab(v InteractiveAcceptV6Lab, inviteURI string) error {
	if v.SchemaVersion != InteractiveSessionV6LabSchema || v.MessageType != "accept-v6-lab" ||
		v.Protocol != "/pornaul/lab/interactive-invite/6.0.0" || v.InviteDigest != digestString([]byte(inviteURI)) ||
		v.CoreDigest != digestString([]byte(v.CoreAcceptURI)) {
		return errors.New("laboratory Accept v6 envelope is invalid or not bound to the exact Invite")
	}
	inv, err := ParseInteractiveInviteV6LabURI(inviteURI)
	if err != nil || v.SessionID != inv.SessionID || v.Initiator != inv.Initiator {
		return errors.New("laboratory v6 Accept names another session")
	}
	coreAccept, err := ParseInteractiveAcceptV5URI(v.CoreAcceptURI)
	if err != nil || coreAccept.SessionID != v.SessionID || coreAccept.Initiator != v.Initiator || coreAccept.Responder != v.Responder {
		return errors.New("laboratory v6 Accept identity does not match wrapped v5 Accept")
	}
	if err := VerifyInteractiveAcceptV5(coreAccept, inv.CoreInviteURI); err != nil {
		return err
	}
	if err := validatePredictionV6Lab(v.Prediction); err != nil {
		return err
	}
	if err := validatePredictionBindingV6Lab(v.Prediction, coreAccept.ICE); err != nil {
		return err
	}
	return verifyInteractiveV5(v.PublicKey, v.Signature, v.Responder, interactiveV6LabAcceptDomain, v.payload())
}

// VerifyInteractiveAcceptV6LabBound verifies a response against the exact
// locally issued outer Invite digest and exact inner v5 Invite digest. The
// normal v5 connection path subsequently verifies the complete v5 transcript
// and responder signature before it installs any candidate or starts checks.
func VerifyInteractiveAcceptV6LabBound(v InteractiveAcceptV6Lab, expectedInviteDigest, expectedV5InviteDigest, expectedInitiator string) error {
	if v.SchemaVersion != InteractiveSessionV6LabSchema || v.MessageType != "accept-v6-lab" ||
		v.Protocol != "/pornaul/lab/interactive-invite/6.0.0" || v.InviteDigest != expectedInviteDigest ||
		v.CoreDigest != digestString([]byte(v.CoreAcceptURI)) || v.Initiator != expectedInitiator {
		return errors.New("laboratory v6 Accept is not bound to the active exact Invite")
	}
	core, err := ParseInteractiveAcceptV5URI(v.CoreAcceptURI)
	if err != nil || core.SessionID != v.SessionID || core.Initiator != v.Initiator || core.Responder != v.Responder || core.InviteDigest != expectedV5InviteDigest {
		return errors.New("laboratory v6 Accept does not match the active signed v5 transcript")
	}
	if err := validatePredictionV6Lab(v.Prediction); err != nil {
		return err
	}
	if err := validatePredictionBindingV6Lab(v.Prediction, core.ICE); err != nil {
		return err
	}
	return verifyInteractiveV5(v.PublicKey, v.Signature, v.Responder, interactiveV6LabAcceptDomain, v.payload())
}

func FormatInteractiveInviteV6LabURI(v InteractiveInviteV6Lab) (string, error) {
	if err := VerifyInteractiveInviteV6Lab(v); err != nil {
		return "", err
	}
	return formatInteractiveV6LabURI("invite", v)
}

func FormatInteractiveAcceptV6LabURI(v InteractiveAcceptV6Lab, inviteURI string) (string, error) {
	if err := VerifyInteractiveAcceptV6Lab(v, inviteURI); err != nil {
		return "", err
	}
	return formatInteractiveV6LabURI("accept", v)
}

func ParseInteractiveInviteV6LabURI(raw string) (InteractiveInviteV6Lab, error) {
	var v InteractiveInviteV6Lab
	if err := parseInteractiveV6LabURI(raw, "invite", &v); err != nil {
		return v, err
	}
	return v, VerifyInteractiveInviteV6Lab(v)
}

func ParseInteractiveAcceptV6LabURI(raw string) (InteractiveAcceptV6Lab, error) {
	var v InteractiveAcceptV6Lab
	if err := parseInteractiveV6LabURI(raw, "accept", &v); err != nil {
		return v, err
	}
	if v.SchemaVersion != InteractiveSessionV6LabSchema || v.MessageType != "accept-v6-lab" || v.Protocol != "/pornaul/lab/interactive-invite/6.0.0" || !validHexSize(v.SessionID, 16) || v.CoreDigest != digestString([]byte(v.CoreAcceptURI)) {
		return v, errors.New("laboratory Accept v6 envelope is invalid")
	}
	core, err := ParseInteractiveAcceptV5URI(v.CoreAcceptURI)
	if err != nil || core.SessionID != v.SessionID || core.Initiator != v.Initiator || core.Responder != v.Responder {
		return v, errors.New("laboratory v6 Accept is not bound to its signed v5 transcript")
	}
	if err := validatePredictionV6Lab(v.Prediction); err != nil {
		return v, err
	}
	if err := validatePredictionBindingV6Lab(v.Prediction, core.ICE); err != nil {
		return v, err
	}
	if err := verifyInteractiveV5(v.PublicKey, v.Signature, v.Responder, interactiveV6LabAcceptDomain, v.payload()); err != nil {
		return v, err
	}
	return v, nil
}

func InteractiveV6LabURIType(raw string) string {
	if !strings.HasPrefix(raw, InteractiveV6LabURIPath) {
		return ""
	}
	path := strings.TrimPrefix(raw, InteractiveV6LabURIPath)
	kind, _, ok := strings.Cut(path, "/")
	if ok && (kind == "invite" || kind == "accept") {
		return kind
	}
	return ""
}

func formatInteractiveV6LabURI(kind string, value any) (string, error) {
	body, err := json.Marshal(value)
	if err != nil {
		return "", err
	}
	if len(body) > InteractiveV6LabMaxPayload {
		return "", errors.New("laboratory v6 payload exceeds bound")
	}
	uri := InteractiveV6LabURIPath + kind + "/" + base64.RawURLEncoding.EncodeToString(body)
	if len(uri) > InteractiveV6LabMaxBytes {
		return "", errors.New("laboratory v6 URI exceeds bound")
	}
	return uri, nil
}

func parseInteractiveV6LabURI(raw, kind string, target any) error {
	if len(raw) == 0 || len(raw) > InteractiveV6LabMaxBytes || strings.TrimSpace(raw) != raw {
		return errors.New("laboratory v6 URI is empty, oversized, or padded")
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "prnlconnect" || u.Host != "session" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.RawPath != "" {
		return errors.New("expected a canonical laboratory v6 URI")
	}
	path := strings.TrimPrefix(u.Path, "/v6-lab/")
	prefix := kind + "/"
	if !strings.HasPrefix(path, prefix) || strings.Contains(strings.TrimPrefix(path, prefix), "/") {
		return errors.New("laboratory v6 message type does not match URI")
	}
	encoded := strings.TrimPrefix(path, prefix)
	body, err := base64.RawURLEncoding.Strict().DecodeString(encoded)
	if err != nil || len(body) == 0 || len(body) > InteractiveV6LabMaxPayload || base64.RawURLEncoding.EncodeToString(body) != encoded {
		return errors.New("laboratory v6 URI payload is malformed or oversized")
	}
	return parseCanonical(body, InteractiveV6LabMaxPayload, target)
}

func validatePredictionV6Lab(p *PredictedCandidateV6Lab) error {
	if p == nil {
		return nil
	}
	if p.Provenance != "predicted-unverified" || (p.Model != "n_plus_1" && p.Model != "evm" && p.Model != "psm") ||
		!validHexSize(p.BasisSHA256, 32) || p.OwnerNetworkGeneration == 0 || p.OwnerSocketGeneration == 0 ||
		p.TTLMillis == 0 || time.Duration(p.TTLMillis)*time.Millisecond > InteractiveV6LabMaxTTL || len(p.Candidate) == 0 || len(p.Candidate) > InteractiveSessionV5MaxCandidateBytes {
		return errors.New("laboratory predicted candidate metadata is outside its limits")
	}
	candidate, err := ice.UnmarshalCandidate(p.Candidate)
	if err != nil || candidate == nil || !candidate.NetworkType().IsUDP() || candidate.Component() != 1 || candidate.Type() != ice.CandidateTypeServerReflexive {
		return errors.New("laboratory prediction must be one UDP server-reflexive candidate")
	}
	address, err := netip.ParseAddr(candidate.Address())
	if err != nil || !address.Is4() || !netip.MustParsePrefix("8.8.8.0/24").Contains(address) || candidate.Port() < 1 || candidate.Port() > 65535 {
		return errors.New("laboratory prediction endpoint is outside the isolated IX")
	}
	return nil
}

func validatePredictionBindingV6Lab(p *PredictedCandidateV6Lab, iceParameters InteractiveICEParametersV5) error {
	if p == nil {
		return nil
	}
	if !iceParameters.Available || p.OwnerNetworkGeneration != iceParameters.NetworkGeneration ||
		p.OwnerSocketGeneration != iceParameters.SocketGeneration {
		return errors.New("laboratory prediction is not bound to the signed ICE socket generation")
	}
	predicted, err := ice.UnmarshalCandidate(p.Candidate)
	if err != nil || predicted == nil || predicted.RelatedAddress() == nil {
		return errors.New("laboratory prediction is not related to a signed shared-socket candidate")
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
	return errors.New("laboratory prediction related endpoint is absent from signed shared-socket candidate tuples")
}

func clonePredictionV6Lab(p *PredictedCandidateV6Lab) *PredictedCandidateV6Lab {
	if p == nil {
		return nil
	}
	copy := *p
	return &copy
}

func PredictionBasisDigestV6Lab(ports []int) string {
	hash := sha256.New()
	for _, port := range ports {
		_, _ = fmt.Fprintf(hash, "%d\n", port)
	}
	return hex.EncodeToString(hash.Sum(nil))
}
