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
	ma "github.com/multiformats/go-multiaddr"
	ice "github.com/pion/ice/v4"
)

const (
	InteractiveSessionV5Schema             = 5
	InteractiveSessionV5ProtocolID         = "/pornaul/interactive-invite/5.0.0"
	InteractiveSessionV5URIPath            = "prnlconnect://session/v5/"
	InteractiveSessionV5MaxBytes           = 64 << 10
	InteractiveSessionV5MaxPayload         = 48 << 10
	InteractiveSessionV5ICEMaxTTL          = 60 * time.Second
	InteractiveSessionV5MaxICECandidates   = 16
	InteractiveSessionV5MaxCandidateBytes  = 512
	InteractiveSessionV5MaxCredentialBytes = 256
)

const (
	interactiveV5InviteDomain = "PRNL CONNECT Interactive Invite v5 ICE extension\x00"
	interactiveV5AcceptDomain = "PRNL CONNECT Interactive Accept v5 ICE extension\x00"
)

// InteractiveICEParametersV5 is an ephemeral, identity-signed ICE offer. ICE
// credentials authenticate connectivity checks only; they do not authenticate
// a PRNL peer or replace the wrapped v4 Invite proof.
type InteractiveICEParametersV5 struct {
	Available         bool     `json:"available"`
	UsernameFragment  string   `json:"username_fragment,omitempty"`
	Password          string   `json:"password,omitempty"`
	Candidates        []string `json:"candidates,omitempty"`
	Role              string   `json:"role,omitempty"`
	NetworkGeneration uint64   `json:"network_generation,omitempty"`
	SocketGeneration  uint64   `json:"socket_generation,omitempty"`
	TTLMillis         uint32   `json:"ttl_ms,omitempty"`
}

type InteractiveInviteV5 struct {
	SchemaVersion int                        `json:"schema"`
	MessageType   string                     `json:"type"`
	Protocol      string                     `json:"protocol"`
	SessionID     string                     `json:"session_id"`
	Initiator     string                     `json:"initiator_peer_id"`
	CoreInviteURI string                     `json:"core_invite_uri"`
	CoreDigest    string                     `json:"core_invite_sha256"`
	ICE           InteractiveICEParametersV5 `json:"ice"`
	PublicKey     []byte                     `json:"public_key"`
	Signature     []byte                     `json:"signature"`
}

type interactiveInviteV5Payload struct {
	SchemaVersion int                        `json:"schema"`
	MessageType   string                     `json:"type"`
	Protocol      string                     `json:"protocol"`
	SessionID     string                     `json:"session_id"`
	Initiator     string                     `json:"initiator_peer_id"`
	CoreInviteURI string                     `json:"core_invite_uri"`
	CoreDigest    string                     `json:"core_invite_sha256"`
	ICE           InteractiveICEParametersV5 `json:"ice"`
	PublicKey     []byte                     `json:"public_key"`
}

func (v InteractiveInviteV5) payload() interactiveInviteV5Payload {
	return interactiveInviteV5Payload{v.SchemaVersion, v.MessageType, v.Protocol, v.SessionID, v.Initiator, v.CoreInviteURI, v.CoreDigest, v.ICE, v.PublicKey}
}

type InteractiveAcceptV5 struct {
	SchemaVersion int                        `json:"schema"`
	MessageType   string                     `json:"type"`
	Protocol      string                     `json:"protocol"`
	SessionID     string                     `json:"session_id"`
	Initiator     string                     `json:"initiator_peer_id"`
	Responder     string                     `json:"responder_peer_id"`
	InviteDigest  string                     `json:"invite_sha256"`
	CoreAcceptURI string                     `json:"core_accept_uri"`
	CoreDigest    string                     `json:"core_accept_sha256"`
	ICE           InteractiveICEParametersV5 `json:"ice"`
	PublicKey     []byte                     `json:"public_key"`
	Signature     []byte                     `json:"signature"`
}

type interactiveAcceptV5Payload struct {
	SchemaVersion int                        `json:"schema"`
	MessageType   string                     `json:"type"`
	Protocol      string                     `json:"protocol"`
	SessionID     string                     `json:"session_id"`
	Initiator     string                     `json:"initiator_peer_id"`
	Responder     string                     `json:"responder_peer_id"`
	InviteDigest  string                     `json:"invite_sha256"`
	CoreAcceptURI string                     `json:"core_accept_uri"`
	CoreDigest    string                     `json:"core_accept_sha256"`
	ICE           InteractiveICEParametersV5 `json:"ice"`
	PublicKey     []byte                     `json:"public_key"`
}

func (v InteractiveAcceptV5) payload() interactiveAcceptV5Payload {
	return interactiveAcceptV5Payload{v.SchemaVersion, v.MessageType, v.Protocol, v.SessionID, v.Initiator, v.Responder, v.InviteDigest, v.CoreAcceptURI, v.CoreDigest, v.ICE, v.PublicKey}
}

func NewInteractiveInviteV5(key libcrypto.PrivKey, coreURI string, ice InteractiveICEParametersV5) (InteractiveInviteV5, error) {
	if key == nil {
		return InteractiveInviteV5{}, errors.New("interactive v5 identity key is required")
	}
	core, err := ParseInteractiveInviteV4URI(coreURI)
	if err != nil {
		return InteractiveInviteV5{}, fmt.Errorf("wrapped v4 Invite is invalid: %w", err)
	}
	id, err := peer.IDFromPrivateKey(key)
	if err != nil || id.String() != core.Initiator {
		return InteractiveInviteV5{}, errors.New("interactive v5 signer does not match the wrapped Invite identity")
	}
	if err := validateInteractiveICEParametersV5(ice); err != nil {
		return InteractiveInviteV5{}, err
	}
	publicKey, err := libcrypto.MarshalPublicKey(key.GetPublic())
	if err != nil {
		return InteractiveInviteV5{}, err
	}
	value := InteractiveInviteV5{SchemaVersion: InteractiveSessionV5Schema, MessageType: "invite-v5", Protocol: InteractiveSessionV5ProtocolID,
		SessionID: core.SessionID, Initiator: core.Initiator, CoreInviteURI: coreURI, CoreDigest: digestString([]byte(coreURI)), ICE: cloneICEParametersV5(ice), PublicKey: publicKey}
	if err := signInteractiveV5(key, interactiveV5InviteDomain, value.payload(), &value.Signature); err != nil {
		return InteractiveInviteV5{}, err
	}
	return value, VerifyInteractiveInviteV5(value)
}

func VerifyInteractiveInviteV5(value InteractiveInviteV5) error {
	if value.SchemaVersion != InteractiveSessionV5Schema || value.MessageType != "invite-v5" || value.Protocol != InteractiveSessionV5ProtocolID ||
		!validHexSize(value.SessionID, 16) || value.CoreDigest != digestString([]byte(value.CoreInviteURI)) {
		return errors.New("interactive Invite v5 envelope is invalid")
	}
	core, err := ParseInteractiveInviteV4URI(value.CoreInviteURI)
	if err != nil || core.SessionID != value.SessionID || core.Initiator != value.Initiator {
		return errors.New("interactive v5 Invite is not bound to its signed v4 Invite")
	}
	if err := validateInteractiveICEBindingV5(value.ICE, core.State); err != nil {
		return err
	}
	if err := validateInteractiveICEParametersV5(value.ICE); err != nil {
		return err
	}
	return verifyInteractiveV5(value.PublicKey, value.Signature, value.Initiator, interactiveV5InviteDomain, value.payload())
}

func NewInteractiveAcceptV5(key libcrypto.PrivKey, inviteURI, coreAcceptURI string, ice InteractiveICEParametersV5) (InteractiveAcceptV5, error) {
	if key == nil {
		return InteractiveAcceptV5{}, errors.New("interactive v5 identity key is required")
	}
	inviteValue, err := ParseInteractiveInviteV5URI(inviteURI)
	if err != nil {
		return InteractiveAcceptV5{}, err
	}
	coreInvite, err := ParseInteractiveInviteV4URI(inviteValue.CoreInviteURI)
	if err != nil {
		return InteractiveAcceptV5{}, errors.New("wrapped v4 Invite is invalid")
	}
	coreAccept, err := ParseInteractiveAcceptV4URI(coreAcceptURI)
	if err != nil || coreAccept.SessionID != inviteValue.SessionID || coreAccept.Initiator != inviteValue.Initiator {
		return InteractiveAcceptV5{}, errors.New("wrapped v4 Accept is not bound to the Invite")
	}
	if err := VerifyInteractiveAcceptV4(coreAccept, coreInvite); err != nil {
		return InteractiveAcceptV5{}, err
	}
	id, err := peer.IDFromPrivateKey(key)
	if err != nil || id.String() != coreAccept.Responder {
		return InteractiveAcceptV5{}, errors.New("interactive v5 signer does not match the accepted responder identity")
	}
	if err := validateInteractiveICEParametersV5(ice); err != nil {
		return InteractiveAcceptV5{}, err
	}
	if err := validateInteractiveICEBindingV5(ice, coreAccept.State); err != nil {
		return InteractiveAcceptV5{}, err
	}
	publicKey, err := libcrypto.MarshalPublicKey(key.GetPublic())
	if err != nil {
		return InteractiveAcceptV5{}, err
	}
	value := InteractiveAcceptV5{SchemaVersion: InteractiveSessionV5Schema, MessageType: "accept-v5", Protocol: InteractiveSessionV5ProtocolID,
		SessionID: inviteValue.SessionID, Initiator: inviteValue.Initiator, Responder: coreAccept.Responder, InviteDigest: digestString([]byte(inviteURI)),
		CoreAcceptURI: coreAcceptURI, CoreDigest: digestString([]byte(coreAcceptURI)), ICE: cloneICEParametersV5(ice), PublicKey: publicKey}
	if err := signInteractiveV5(key, interactiveV5AcceptDomain, value.payload(), &value.Signature); err != nil {
		return InteractiveAcceptV5{}, err
	}
	return value, VerifyInteractiveAcceptV5(value, inviteURI)
}

func VerifyInteractiveAcceptV5(value InteractiveAcceptV5, inviteURI string) error {
	if value.SchemaVersion != InteractiveSessionV5Schema || value.MessageType != "accept-v5" || value.Protocol != InteractiveSessionV5ProtocolID ||
		!validHexSize(value.SessionID, 16) || value.InviteDigest != digestString([]byte(inviteURI)) || value.CoreDigest != digestString([]byte(value.CoreAcceptURI)) {
		return errors.New("interactive Accept v5 envelope is invalid")
	}
	inviteValue, err := ParseInteractiveInviteV5URI(inviteURI)
	if err != nil || value.SessionID != inviteValue.SessionID || value.Initiator != inviteValue.Initiator {
		return errors.New("interactive v5 Accept is not bound to the exact Invite")
	}
	coreInvite, err := ParseInteractiveInviteV4URI(inviteValue.CoreInviteURI)
	if err != nil {
		return errors.New("wrapped v4 Invite is invalid")
	}
	coreAccept, err := ParseInteractiveAcceptV4URI(value.CoreAcceptURI)
	if err != nil || coreAccept.Responder != value.Responder || coreAccept.Initiator != value.Initiator || coreAccept.SessionID != value.SessionID {
		return errors.New("interactive v5 Accept identity does not match its wrapped Accept")
	}
	if err := VerifyInteractiveAcceptV4(coreAccept, coreInvite); err != nil {
		return err
	}
	if err := validateInteractiveICEParametersV5(value.ICE); err != nil {
		return err
	}
	if err := validateInteractiveICEBindingV5(value.ICE, coreAccept.State); err != nil {
		return err
	}
	return verifyInteractiveV5(value.PublicKey, value.Signature, value.Responder, interactiveV5AcceptDomain, value.payload())
}

// VerifyInteractiveAcceptV5ForInvite verifies an Accept against a previously
// validated local Invite without retaining its ephemeral ICE credentials.
// The digest is the SHA-256 of the exact canonical v5 URI returned to the
// caller; coreInvite is the already-verified wrapped v4 identity transcript.
func VerifyInteractiveAcceptV5ForInvite(value InteractiveAcceptV5, inviteDigest string, coreInvite InteractiveInviteV4) error {
	if value.SchemaVersion != InteractiveSessionV5Schema || value.MessageType != "accept-v5" || value.Protocol != InteractiveSessionV5ProtocolID ||
		!validHexSize(value.SessionID, 16) || value.SessionID != coreInvite.SessionID || value.Initiator != coreInvite.Initiator ||
		value.InviteDigest != inviteDigest || value.CoreDigest != digestString([]byte(value.CoreAcceptURI)) {
		return errors.New("interactive Accept v5 is not bound to the active local Invite")
	}
	coreAccept, err := ParseInteractiveAcceptV4URI(value.CoreAcceptURI)
	if err != nil || coreAccept.SessionID != value.SessionID || coreAccept.Initiator != value.Initiator || coreAccept.Responder != value.Responder {
		return errors.New("interactive v5 Accept identity does not match its wrapped Accept")
	}
	if err := VerifyInteractiveAcceptV4(coreAccept, coreInvite); err != nil {
		return err
	}
	if err := validateInteractiveICEParametersV5(value.ICE); err != nil {
		return err
	}
	if err := validateInteractiveICEBindingV5(value.ICE, coreAccept.State); err != nil {
		return err
	}
	return verifyInteractiveV5(value.PublicKey, value.Signature, value.Responder, interactiveV5AcceptDomain, value.payload())
}

func FormatInteractiveInviteV5URI(value InteractiveInviteV5) (string, error) {
	if err := VerifyInteractiveInviteV5(value); err != nil {
		return "", err
	}
	return formatInteractiveV5URI("invite", value)
}

func FormatInteractiveAcceptV5URI(value InteractiveAcceptV5, inviteURI string) (string, error) {
	if err := VerifyInteractiveAcceptV5(value, inviteURI); err != nil {
		return "", err
	}
	return formatInteractiveV5URI("accept", value)
}

func ParseInteractiveInviteV5URI(raw string) (InteractiveInviteV5, error) {
	var value InteractiveInviteV5
	if err := parseInteractiveV5URI(raw, "invite", &value); err != nil {
		return value, err
	}
	return value, VerifyInteractiveInviteV5(value)
}

func ParseInteractiveAcceptV5URI(raw string) (InteractiveAcceptV5, error) {
	var value InteractiveAcceptV5
	if err := parseInteractiveV5URI(raw, "accept", &value); err != nil {
		return value, err
	}
	if err := validateInteractiveICEParametersV5(value.ICE); err != nil {
		return value, err
	}
	core, err := ParseInteractiveAcceptV4URI(value.CoreAcceptURI)
	if err != nil || core.SessionID != value.SessionID || core.Initiator != value.Initiator || core.Responder != value.Responder || value.CoreDigest != digestString([]byte(value.CoreAcceptURI)) {
		return value, errors.New("interactive v5 Accept does not match its wrapped v4 Accept")
	}
	if err := VerifyInteractiveAcceptV4Signature(core); err != nil {
		return value, err
	}
	if err := validateInteractiveICEBindingV5(value.ICE, core.State); err != nil {
		return value, err
	}
	return value, verifyInteractiveV5(value.PublicKey, value.Signature, value.Responder, interactiveV5AcceptDomain, value.payload())
}

func InteractiveInviteV5URIType(raw string) string {
	if !strings.HasPrefix(raw, InteractiveSessionV5URIPath) {
		return ""
	}
	path := strings.TrimPrefix(raw, InteractiveSessionV5URIPath)
	kind, _, ok := strings.Cut(path, "/")
	if !ok {
		return ""
	}
	if kind == "invite" || kind == "accept" {
		return kind
	}
	return ""
}

func formatInteractiveV5URI(kind string, value any) (string, error) {
	body, err := json.Marshal(value)
	if err != nil {
		return "", err
	}
	if len(body) > InteractiveSessionV5MaxPayload {
		return "", errors.New("interactive v5 envelope exceeds decoded payload limit")
	}
	raw := InteractiveSessionV5URIPath + kind + "/" + base64.RawURLEncoding.EncodeToString(body)
	if len(raw) > InteractiveSessionV5MaxBytes {
		return "", errors.New("interactive v5 URI exceeds portable size limit")
	}
	return raw, nil
}

func parseInteractiveV5URI(raw, kind string, target any) error {
	if len(raw) == 0 || len(raw) > InteractiveSessionV5MaxBytes || strings.TrimSpace(raw) != raw {
		return errors.New("interactive v5 URI is empty, oversized, or padded with whitespace")
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "prnlconnect" || u.Host != "session" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.RawPath != "" {
		return errors.New("expected a canonical prnlconnect://session/v5 message URI")
	}
	path := strings.TrimPrefix(u.Path, "/v5/")
	prefix := kind + "/"
	if !strings.HasPrefix(path, prefix) || strings.Contains(strings.TrimPrefix(path, prefix), "/") {
		return errors.New("interactive v5 message type does not match its URI")
	}
	encoded := strings.TrimPrefix(path, prefix)
	body, err := base64.RawURLEncoding.Strict().DecodeString(encoded)
	if err != nil || len(body) == 0 || len(body) > InteractiveSessionV5MaxPayload || base64.RawURLEncoding.EncodeToString(body) != encoded {
		return errors.New("interactive v5 URI payload is malformed, oversized, or noncanonical")
	}
	return parseCanonical(body, InteractiveSessionV5MaxPayload, target)
}

func validateInteractiveICEParametersV5(value InteractiveICEParametersV5) error {
	if !value.Available {
		if value.UsernameFragment != "" || value.Password != "" || len(value.Candidates) != 0 || value.Role != "" || value.NetworkGeneration != 0 || value.SocketGeneration != 0 || value.TTLMillis != 0 {
			return errors.New("unavailable interactive ICE parameters must not contain credentials or candidates")
		}
		return nil
	}
	if !validICECredentialV5(value.UsernameFragment, 3) || !validICECredentialV5(value.Password, 16) ||
		(value.Role != "controlling" && value.Role != "controlled") || value.NetworkGeneration == 0 || value.SocketGeneration == 0 ||
		value.TTLMillis == 0 || time.Duration(value.TTLMillis)*time.Millisecond > InteractiveSessionV5ICEMaxTTL ||
		len(value.Candidates) == 0 || len(value.Candidates) > InteractiveSessionV5MaxICECandidates {
		return errors.New("interactive ICE offer parameters are outside supported limits")
	}
	seen := make(map[string]struct{}, len(value.Candidates))
	for _, candidate := range value.Candidates {
		if len(candidate) == 0 || len(candidate) > InteractiveSessionV5MaxCandidateBytes || strings.TrimSpace(candidate) != candidate {
			return errors.New("interactive ICE candidate is empty, oversized, or noncanonical")
		}
		if _, exists := seen[candidate]; exists {
			return errors.New("interactive ICE candidate is duplicated")
		}
		seen[candidate] = struct{}{}
		parsed, err := ice.UnmarshalCandidate(candidate)
		if err != nil || parsed == nil || !parsed.NetworkType().IsUDP() || parsed.Component() != 1 ||
			(parsed.Type() != ice.CandidateTypeHost && parsed.Type() != ice.CandidateTypeServerReflexive) {
			return errors.New("interactive ICE candidate is not a supported host or server-reflexive UDP candidate")
		}
		if address, err := netip.ParseAddr(parsed.Address()); err != nil || address.IsUnspecified() || address.IsMulticast() || address.Is4In6() {
			return errors.New("interactive ICE candidate must use a concrete canonical IP address")
		}
	}
	return nil
}

func validateInteractiveICEBindingV5(value InteractiveICEParametersV5, core InteractiveCandidateStateV3) error {
	if !value.Available {
		return nil
	}
	if value.NetworkGeneration != core.NetworkGeneration {
		return errors.New("interactive ICE generation does not match the signed v4 candidate state")
	}
	allowed := make(map[string]struct{}, len(core.Candidates))
	for _, candidate := range core.Candidates {
		address, err := ma.NewMultiaddr(candidate.Multiaddr)
		if err != nil || candidate.Transport != "quic-v1" {
			continue
		}
		if _, err := address.ValueForProtocol(ma.P_P2P); err == nil {
			id, _ := address.ValueForProtocol(ma.P_P2P)
			address = address.Decapsulate(ma.StringCast("/p2p/" + id))
		}
		if _, err := address.ValueForProtocol(ma.P_QUIC_V1); err == nil {
			address = address.Decapsulate(ma.StringCast("/quic-v1"))
		}
		allowed[address.String()] = struct{}{}
	}
	for _, candidate := range value.Candidates {
		parsed, err := ice.UnmarshalCandidate(candidate)
		if err != nil || parsed == nil {
			return errors.New("interactive ICE candidate is malformed")
		}
		ip := netip.MustParseAddr(parsed.Address())
		protocol := "ip6"
		if ip.Is4() {
			protocol = "ip4"
		}
		address, err := ma.NewMultiaddr(fmt.Sprintf("/%s/%s/udp/%d/quic-v1", protocol, ip, parsed.Port()))
		if err != nil {
			return errors.New("interactive ICE candidate address is invalid")
		}
		address = address.Decapsulate(ma.StringCast("/quic-v1"))
		if _, ok := allowed[address.String()]; !ok {
			return errors.New("interactive ICE candidate is not present in the signed v4 candidate set")
		}
	}
	return nil
}

// InteractiveV5Digest returns the SHA-256 digest used to bind signed v5
// envelopes to the exact canonical URI exchanged by the user.
func InteractiveV5Digest(uri string) string { return digestString([]byte(uri)) }

func validICECredentialV5(value string, minimum int) bool {
	if len(value) < minimum || len(value) > InteractiveSessionV5MaxCredentialBytes {
		return false
	}
	for i := 0; i < len(value); i++ {
		if value[i] < 0x21 || value[i] > 0x7e {
			return false
		}
	}
	return true
}

func cloneICEParametersV5(value InteractiveICEParametersV5) InteractiveICEParametersV5 {
	value.Candidates = append([]string(nil), value.Candidates...)
	return value
}

func digestString(value []byte) string {
	sum := sha256.Sum256(value)
	return hex.EncodeToString(sum[:])
}

func signInteractiveV5(key libcrypto.PrivKey, domain string, payload any, destination *[]byte) error {
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	*destination, err = key.Sign(append([]byte(domain), body...))
	if err != nil {
		return fmt.Errorf("sign interactive v5 message: %w", err)
	}
	return nil
}

func verifyInteractiveV5(publicBytes, signature []byte, expected, domain string, payload any) error {
	if len(publicBytes) == 0 || len(publicBytes) > 512 || len(signature) == 0 || len(signature) > 512 {
		return errors.New("interactive v5 public key or signature size is invalid")
	}
	publicKey, err := libcrypto.UnmarshalPublicKey(publicBytes)
	if err != nil {
		return errors.New("interactive v5 public key encoding is invalid")
	}
	id, err := peer.IDFromPublicKey(publicKey)
	if err != nil || id.String() != expected {
		return errors.New("interactive v5 public key does not match declared Peer ID")
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	valid, err := publicKey.Verify(append([]byte(domain), body...), signature)
	if err != nil || !valid {
		return errors.New("interactive v5 signature is invalid")
	}
	return nil
}
