package invite

import (
	"bytes"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/fxamacker/cbor/v2"
	libcrypto "github.com/libp2p/go-libp2p/core/crypto"
	"github.com/libp2p/go-libp2p/core/peer"
	ma "github.com/multiformats/go-multiaddr"
)

const (
	InteractiveSessionV7Schema       = 7
	InteractiveSessionV7ProtocolID   = "/pornaul/interactive-invite/7.0.0"
	InteractiveV7URIPath             = "prnlconnect://session/v7/"
	InteractiveV7MaxBytes            = 64 << 10
	InteractiveV7MaxPayload          = 48 << 10
	InteractiveV7ParentLifetime      = 90 * time.Minute // User-facing session validity; independent of evidence freshness.
	InteractiveV7ConnectWindow       = 120 * time.Second
	InteractiveV7MaxSnapshotTTL      = 30 * time.Minute // Per-snapshot ceiling; never extends the parent session.
	interactiveV7InviteDomain        = "PRNL CONNECT Unified Invite v7\x00"
	interactiveV7AcceptDomain        = "PRNL CONNECT Unified Accept v7\x00"
	interactiveV7UpdateDomain        = "PRNL CONNECT Candidate Revision v7\x00"
	interactiveV7ReadyDomain         = "PRNL CONNECT Readiness v7\x00"
	interactiveV7WireVersion         = 7
	interactiveV7WireInvite          = 1
	interactiveV7WireAccept          = 2
	interactiveV7WireCandidateUpdate = 3
	interactiveV7WireReadiness       = 4
)

var (
	interactiveV7EncMode cbor.EncMode
	interactiveV7DecMode cbor.DecMode
)

func init() {
	var err error
	interactiveV7EncMode, err = cbor.CanonicalEncOptions().EncMode()
	if err != nil {
		panic("configure canonical Invite v7 CBOR encoder: " + err.Error())
	}
	interactiveV7DecMode, err = (cbor.DecOptions{
		DupMapKey:        cbor.DupMapKeyEnforcedAPF,
		MaxNestedLevels:  8,
		MaxArrayElements: 1024,
		MaxMapPairs:      32,
		IndefLength:      cbor.IndefLengthForbidden,
		TagsMd:           cbor.TagsForbidden,
	}).DecMode()
	if err != nil {
		panic("configure bounded Invite v7 CBOR decoder: " + err.Error())
	}
}

// InteractiveInviteV7 keeps the existing signed unpinned v4 identity/consent
// core and carries ICE and the v6.1 profile directly in one versioned message.
// The old v5 and v6 JSON/URI envelopes are not nested in this representation.
type InteractiveInviteV7 struct {
	Core               InteractiveInviteV4
	IssuedAtUnixMillis int64
	ParentTTLMillis    uint32
	ICE                InteractiveICEParametersV5
	Predictions        []PredictedCandidateV6
	Profile            ConnectivityProfileV61
	Signature          []byte
}

// InteractiveAcceptV7 binds the existing signed v4 consent to the exact v7
// Invite and carries the responder's current connectivity profile directly.
type InteractiveAcceptV7 struct {
	Core               InteractiveAcceptV4
	InviteDigest       string
	IssuedAtUnixMillis int64
	ICE                InteractiveICEParametersV5
	Predictions        []PredictedCandidateV6
	Profile            ConnectivityProfileV61
	Signature          []byte
}

type interactiveV7InvitePayload struct {
	Version            uint8          `cbor:"0,keyasint"`
	Kind               uint8          `cbor:"1,keyasint"`
	Core               v7InviteCore   `cbor:"2,keyasint"`
	IssuedAtUnixMillis int64          `cbor:"3,keyasint"`
	ParentTTLMillis    uint32         `cbor:"4,keyasint"`
	ICE                v7ICE          `cbor:"5,keyasint"`
	Predictions        []v7Prediction `cbor:"6,keyasint"`
	Profile            v7Profile      `cbor:"7,keyasint"`
}

type interactiveV7AcceptPayload struct {
	Version            uint8          `cbor:"0,keyasint"`
	Kind               uint8          `cbor:"1,keyasint"`
	Core               v7AcceptCore   `cbor:"2,keyasint"`
	InviteDigest       []byte         `cbor:"3,keyasint"`
	IssuedAtUnixMillis int64          `cbor:"4,keyasint"`
	ICE                v7ICE          `cbor:"5,keyasint"`
	Predictions        []v7Prediction `cbor:"6,keyasint"`
	Profile            v7Profile      `cbor:"7,keyasint"`
}

type v7InviteEnvelope struct {
	Payload   interactiveV7InvitePayload `cbor:"0,keyasint"`
	Signature []byte                     `cbor:"1,keyasint"`
}

type v7AcceptEnvelope struct {
	Payload   interactiveV7AcceptPayload `cbor:"0,keyasint"`
	Signature []byte                     `cbor:"1,keyasint"`
}

// The fixed arrays below make the on-wire field order explicit and avoid
// repeated JSON keys. Multiaddresses and IDs use their binary forms. The
// decoded v4 object is reconstructed and passed through its existing verifier.
type v7Candidate struct {
	ObservationID      []byte `cbor:"0,keyasint"`
	Multiaddr          []byte `cbor:"1,keyasint"`
	Transport          uint8  `cbor:"2,keyasint"`
	Family             uint8  `cbor:"3,keyasint"`
	Source             uint8  `cbor:"4,keyasint"`
	Claim              uint8  `cbor:"5,keyasint"`
	NetworkGeneration  uint64 `cbor:"6,keyasint"`
	SocketGeneration   uint64 `cbor:"7,keyasint"`
	FreshnessTTLMillis uint32 `cbor:"8,keyasint"`
}

type v7CandidateState struct {
	AppVersion        string        `cbor:"0,keyasint"`
	Roles             []string      `cbor:"1,keyasint"`
	Protocols         []string      `cbor:"2,keyasint"`
	Transports        []string      `cbor:"3,keyasint"`
	Capabilities      []string      `cbor:"4,keyasint"`
	ProxyProtocols    []string      `cbor:"5,keyasint"`
	Revision          uint64        `cbor:"6,keyasint"`
	NetworkGeneration uint64        `cbor:"7,keyasint"`
	Candidates        []v7Candidate `cbor:"8,keyasint"`
	Diagnostic        bool          `cbor:"9,keyasint"`
}

type v7Coordinator struct {
	Protocol          string                  `cbor:"0,keyasint"`
	SessionID         []byte                  `cbor:"1,keyasint"`
	Inviter           []byte                  `cbor:"2,keyasint"`
	Coordinator       []byte                  `cbor:"3,keyasint"`
	PermitID          []byte                  `cbor:"4,keyasint"`
	Challenge         []byte                  `cbor:"5,keyasint"`
	TTLMillis         uint32                  `cbor:"6,keyasint"`
	NetworkGeneration uint64                  `cbor:"7,keyasint"`
	Capabilities      []string                `cbor:"8,keyasint"`
	Candidates        []v7Candidate           `cbor:"9,keyasint"`
	PublicKey         []byte                  `cbor:"10,keyasint"`
	Signature         []byte                  `cbor:"11,keyasint"`
	Freshness         *v7CoordinatorFreshness `cbor:"12,keyasint,omitempty"`
}

type v7CoordinatorFreshness struct {
	IssuedAtUnixMillis int64                             `cbor:"0,keyasint"`
	Candidates         []v7CoordinatorCandidateFreshness `cbor:"1,keyasint"`
	PublicKey          []byte                            `cbor:"2,keyasint"`
	Signature          []byte                            `cbor:"3,keyasint"`
}

type v7CoordinatorCandidateFreshness struct {
	ObservationID []byte `cbor:"0,keyasint"`
	TTLMillis     uint32 `cbor:"1,keyasint"`
}

type v7InviteCore struct {
	SessionID          []byte           `cbor:"0,keyasint"`
	InitiatorChallenge []byte           `cbor:"1,keyasint"`
	State              v7CandidateState `cbor:"2,keyasint"`
	Coordinators       []v7Coordinator  `cbor:"3,keyasint"`
	PublicKey          []byte           `cbor:"4,keyasint"`
	Signature          []byte           `cbor:"5,keyasint"`
}

type v7AcceptCore struct {
	SessionID             []byte           `cbor:"0,keyasint"`
	InviteDigest          []byte           `cbor:"1,keyasint"`
	Initiator             []byte           `cbor:"2,keyasint"`
	Responder             []byte           `cbor:"3,keyasint"`
	InitiatorChallenge    []byte           `cbor:"4,keyasint"`
	ResponderChallenge    []byte           `cbor:"5,keyasint"`
	ConsentedCandidates   []byte           `cbor:"6,keyasint"`
	ConsentedCoordinators []byte           `cbor:"7,keyasint"`
	State                 v7CandidateState `cbor:"8,keyasint"`
	Consent               bool             `cbor:"9,keyasint"`
	PublicKey             []byte           `cbor:"10,keyasint"`
	Signature             []byte           `cbor:"11,keyasint"`
}

type v7ICE struct {
	Available         bool     `cbor:"0,keyasint"`
	UsernameFragment  string   `cbor:"1,keyasint"`
	Password          string   `cbor:"2,keyasint"`
	Candidates        []string `cbor:"3,keyasint"`
	Role              uint8    `cbor:"4,keyasint"`
	NetworkGeneration uint64   `cbor:"5,keyasint"`
	SocketGeneration  uint64   `cbor:"6,keyasint"`
	TTLMillis         uint32   `cbor:"7,keyasint"`
}

type v7Prediction struct {
	Model                  uint8  `cbor:"0,keyasint"`
	Candidate              string `cbor:"1,keyasint"`
	BasisSHA256            []byte `cbor:"2,keyasint"`
	IssuedAtUnixMillis     int64  `cbor:"3,keyasint"`
	OwnerNetworkGeneration uint64 `cbor:"4,keyasint"`
	OwnerSocketGeneration  uint64 `cbor:"5,keyasint"`
	TTLMillis              uint32 `cbor:"6,keyasint"`
}

type v7WebRTCCandidate struct {
	Address                []byte `cbor:"0,keyasint"`
	Provenance             string `cbor:"1,keyasint"`
	IssuedAtUnixMillis     int64  `cbor:"2,keyasint"`
	TTLMillis              uint32 `cbor:"3,keyasint"`
	OwnerNetworkGeneration uint64 `cbor:"4,keyasint"`
	DiagnosticLoopback     bool   `cbor:"5,keyasint"`
}

type v7Profile struct {
	SchemaVersion          uint8               `cbor:"0,keyasint"`
	TranscriptSHA256       []byte              `cbor:"1,keyasint"`
	IssuedAtUnixMillis     int64               `cbor:"2,keyasint"`
	TTLMillis              uint32              `cbor:"3,keyasint"`
	OwnerNetworkGeneration uint64              `cbor:"4,keyasint"`
	OwnerSocketGeneration  uint64              `cbor:"5,keyasint"`
	Capabilities           []uint8             `cbor:"6,keyasint"`
	WebRTCDirectCandidates []v7WebRTCCandidate `cbor:"7,keyasint"`
	EnabledCapabilities    []uint8             `cbor:"8,keyasint,omitempty"`
	AvailableCapabilities  []uint8             `cbor:"9,keyasint,omitempty"`
}

func NewInteractiveInviteV7(key libcrypto.PrivKey, core InteractiveInviteV4, issued time.Time,
	iceParameters InteractiveICEParametersV5, predictions []PredictedCandidateV6, profile ConnectivityProfileV61) (InteractiveInviteV7, error) {
	if key == nil || issued.IsZero() {
		return InteractiveInviteV7{}, errors.New("Invite v7 identity and issue time are required")
	}
	if err := VerifyInteractiveInviteV4(core); err != nil {
		return InteractiveInviteV7{}, err
	}
	id, err := peer.IDFromPrivateKey(key)
	if err != nil || id.String() != core.Initiator {
		return InteractiveInviteV7{}, errors.New("Invite v7 signer does not match its v4 identity core")
	}
	if err := validateInteractiveICEParametersV5(iceParameters); err != nil {
		return InteractiveInviteV7{}, err
	}
	if err := validateInteractiveICEBindingV5(iceParameters, core.State); err != nil {
		return InteractiveInviteV7{}, err
	}
	coreURI, err := FormatInteractiveInviteV4URI(core)
	if err != nil {
		return InteractiveInviteV7{}, err
	}
	profile.SessionID = core.SessionID
	profile.TranscriptSHA256 = digestString([]byte(coreURI))
	profile.IssuedAtUnixMillis = issued.UnixMilli()
	profile.TTLMillis = uint32(InteractiveV7MaxSnapshotTTL / time.Millisecond)
	if iceParameters.Available {
		profile.OwnerNetworkGeneration = iceParameters.NetworkGeneration
		profile.OwnerSocketGeneration = iceParameters.SocketGeneration
	}
	if err := validateV7ProfileExtension("invite-v6.1", core.Initiator, core.SessionID, profile.TranscriptSHA256, iceParameters, predictions, &profile); err != nil {
		return InteractiveInviteV7{}, err
	}
	if !ConnectivityProfileFreshV7(&profile, issued) {
		return InteractiveInviteV7{}, errors.New("Invite v7 connectivity profile is stale")
	}
	for index := range predictions {
		if !PredictionFreshV6(&predictions[index], issued) {
			return InteractiveInviteV7{}, errors.New("Invite v7 prediction is stale")
		}
	}
	value := InteractiveInviteV7{Core: core, IssuedAtUnixMillis: issued.UnixMilli(), ParentTTLMillis: uint32(InteractiveV7ParentLifetime / time.Millisecond), ICE: cloneICEParametersV5(iceParameters), Predictions: clonePredictionsV61(predictions), Profile: profile}
	payload, err := value.payload()
	if err != nil {
		return InteractiveInviteV7{}, err
	}
	value.Signature, err = key.Sign(append([]byte(interactiveV7InviteDomain), payload...))
	if err != nil {
		return InteractiveInviteV7{}, err
	}
	return value, VerifyInteractiveInviteV7(value)
}

func (v InteractiveInviteV7) payload() ([]byte, error) {
	core, err := v7EncodeInviteCore(v.Core)
	if err != nil {
		return nil, err
	}
	p := interactiveV7InvitePayload{Version: interactiveV7WireVersion, Kind: interactiveV7WireInvite, Core: core,
		IssuedAtUnixMillis: v.IssuedAtUnixMillis, ParentTTLMillis: v.ParentTTLMillis}
	p.ICE, err = v7EncodeICE(v.ICE)
	if err != nil {
		return nil, err
	}
	p.Predictions, err = v7EncodePredictions(v.Predictions)
	if err != nil {
		return nil, err
	}
	p.Profile, err = v7EncodeProfile(v.Profile)
	if err != nil {
		return nil, err
	}
	return interactiveV7EncMode.Marshal(p)
}

func VerifyInteractiveInviteV7(v InteractiveInviteV7) error {
	if err := VerifyInteractiveInviteV4(v.Core); err != nil {
		return fmt.Errorf("v7 Invite core: %w", err)
	}
	if v.IssuedAtUnixMillis <= 0 || v.ParentTTLMillis == 0 || time.Duration(v.ParentTTLMillis)*time.Millisecond > InteractiveV7ParentLifetime {
		return errors.New("v7 parent Invite lifetime is invalid")
	}
	if err := validateInteractiveICEParametersV5(v.ICE); err != nil {
		return err
	}
	if err := validateInteractiveICEBindingV5(v.ICE, v.Core.State); err != nil {
		return err
	}
	coreURI, err := FormatInteractiveInviteV4URI(v.Core)
	if err != nil {
		return err
	}
	profile := cloneConnectivityProfileV61(&v.Profile)
	if profile == nil || profile.SessionID != v.Core.SessionID || profile.TranscriptSHA256 != digestString([]byte(coreURI)) {
		return errors.New("v7 Invite profile is not bound to its compact core")
	}
	if err := validateV7ProfileExtension("invite-v6.1", v.Core.Initiator, v.Core.SessionID, profile.TranscriptSHA256, v.ICE, v.Predictions, profile); err != nil {
		return err
	}
	if err := validateV7CoordinatorCapabilities(profile, v.Core.Coordinators, time.UnixMilli(profile.IssuedAtUnixMillis)); err != nil {
		return err
	}
	if err := validateV7CandidateFreshness(v.Core.State, profile.TTLMillis); err != nil {
		return err
	}
	if len(v.Signature) == 0 || len(v.Signature) > 512 {
		return errors.New("v7 Invite signature size is invalid")
	}
	payload, err := v.payload()
	if err != nil {
		return err
	}
	return verifyInteractiveV7Signature(v.Core.PublicKey, v.Signature, v.Core.Initiator, interactiveV7InviteDomain, payload)
}

// InteractiveV7ParentRemaining validates the signed user-facing Invite
// lifetime and returns a bounded local duration. Candidate, ICE, prediction,
// and WebRTC freshness are independent and must never be renewed by this
// parent-session calculation.
func InteractiveV7ParentRemaining(issuedAtUnixMillis int64, parentTTLMillis uint32, now time.Time) (time.Duration, error) {
	if now.IsZero() || issuedAtUnixMillis <= 0 || parentTTLMillis == 0 ||
		time.Duration(parentTTLMillis)*time.Millisecond > InteractiveV7ParentLifetime {
		return 0, errors.New("v7 parent Invite lifetime is invalid")
	}
	issued := time.UnixMilli(issuedAtUnixMillis)
	if issued.After(now.Add(interactiveClockSkew)) {
		return 0, fmt.Errorf("%w: v7 Invite issue time is too far in the future", ErrIssuedInFuture)
	}
	if now.Before(issued.Add(-interactiveClockSkew)) {
		return 0, fmt.Errorf("%w: local clock is too far behind the v7 Invite", ErrClockUncertain)
	}
	expires := issued.Add(time.Duration(parentTTLMillis) * time.Millisecond)
	if !now.Before(expires) {
		return 0, fmt.Errorf("%w: v7 parent Invite has expired", ErrSessionExpired)
	}
	remaining := expires.Sub(now)
	// Clock skew tolerance is for accepting an otherwise valid transcript; it
	// must not extend the signed parent duration beyond its declared maximum.
	maxTTL := time.Duration(parentTTLMillis) * time.Millisecond
	if remaining > maxTTL {
		remaining = maxTTL
	}
	return remaining, nil
}

func NewInteractiveAcceptV7(key libcrypto.PrivKey, inviteURI string, core InteractiveAcceptV4,
	issued time.Time, iceParameters InteractiveICEParametersV5, predictions []PredictedCandidateV6,
	profile ConnectivityProfileV61) (InteractiveAcceptV7, error) {
	if key == nil || issued.IsZero() {
		return InteractiveAcceptV7{}, errors.New("Accept v7 identity and issue time are required")
	}
	inv, err := ParseInteractiveInviteV7URI(inviteURI)
	if err != nil {
		return InteractiveAcceptV7{}, err
	}
	if err := VerifyInteractiveAcceptV4(core, inv.Core); err != nil {
		return InteractiveAcceptV7{}, err
	}
	id, err := peer.IDFromPrivateKey(key)
	if err != nil || id.String() != core.Responder {
		return InteractiveAcceptV7{}, errors.New("Accept v7 signer does not match its v4 consent core")
	}
	if err := validateInteractiveICEParametersV5(iceParameters); err != nil {
		return InteractiveAcceptV7{}, err
	}
	if err := validateInteractiveICEBindingV5(iceParameters, core.State); err != nil {
		return InteractiveAcceptV7{}, err
	}
	coreURI, err := FormatInteractiveAcceptV4URI(core, inv.Core)
	if err != nil {
		return InteractiveAcceptV7{}, err
	}
	profile.SessionID = core.SessionID
	profile.TranscriptSHA256 = digestString([]byte(coreURI))
	profile.IssuedAtUnixMillis = issued.UnixMilli()
	profile.TTLMillis = uint32(InteractiveV7MaxSnapshotTTL / time.Millisecond)
	if iceParameters.Available {
		profile.OwnerNetworkGeneration, profile.OwnerSocketGeneration = iceParameters.NetworkGeneration, iceParameters.SocketGeneration
	}
	if err := validateV7ProfileExtension("accept-v6.1", core.Responder, core.SessionID, profile.TranscriptSHA256, iceParameters, predictions, &profile); err != nil {
		return InteractiveAcceptV7{}, err
	}
	if !ConnectivityProfileFreshV7(&profile, issued) {
		return InteractiveAcceptV7{}, errors.New("Accept v7 connectivity profile is stale")
	}
	for index := range predictions {
		if !PredictionFreshV6(&predictions[index], issued) {
			return InteractiveAcceptV7{}, errors.New("Accept v7 prediction is stale")
		}
	}
	value := InteractiveAcceptV7{Core: core, InviteDigest: digestString([]byte(inviteURI)), IssuedAtUnixMillis: issued.UnixMilli(), ICE: cloneICEParametersV5(iceParameters), Predictions: clonePredictionsV61(predictions), Profile: profile}
	payload, err := value.payload()
	if err != nil {
		return InteractiveAcceptV7{}, err
	}
	value.Signature, err = key.Sign(append([]byte(interactiveV7AcceptDomain), payload...))
	if err != nil {
		return InteractiveAcceptV7{}, err
	}
	return value, VerifyInteractiveAcceptV7(value, inviteURI)
}

func (v InteractiveAcceptV7) payload() ([]byte, error) {
	core, err := v7EncodeAcceptCore(v.Core)
	if err != nil {
		return nil, err
	}
	digest, err := hex.DecodeString(v.InviteDigest)
	if err != nil || len(digest) != 32 {
		return nil, errors.New("v7 Accept Invite digest is invalid")
	}
	p := interactiveV7AcceptPayload{Version: interactiveV7WireVersion, Kind: interactiveV7WireAccept, Core: core, InviteDigest: digest, IssuedAtUnixMillis: v.IssuedAtUnixMillis}
	p.ICE, err = v7EncodeICE(v.ICE)
	if err != nil {
		return nil, err
	}
	p.Predictions, err = v7EncodePredictions(v.Predictions)
	if err != nil {
		return nil, err
	}
	p.Profile, err = v7EncodeProfile(v.Profile)
	if err != nil {
		return nil, err
	}
	return interactiveV7EncMode.Marshal(p)
}

func VerifyInteractiveAcceptV7(v InteractiveAcceptV7, inviteURI string) error {
	inv, err := ParseInteractiveInviteV7URI(inviteURI)
	if err != nil {
		return err
	}
	if v.InviteDigest != digestString([]byte(inviteURI)) || v.IssuedAtUnixMillis <= 0 {
		return errors.New("v7 Accept is not bound to the exact Invite or has no issue time")
	}
	if err := VerifyInteractiveAcceptV4(v.Core, inv.Core); err != nil {
		return fmt.Errorf("v7 consent core: %w", err)
	}
	if err := validateInteractiveICEParametersV5(v.ICE); err != nil {
		return err
	}
	if err := validateInteractiveICEBindingV5(v.ICE, v.Core.State); err != nil {
		return err
	}
	coreURI, err := FormatInteractiveAcceptV4URI(v.Core, inv.Core)
	if err != nil {
		return err
	}
	profile := cloneConnectivityProfileV61(&v.Profile)
	if profile == nil || profile.SessionID != v.Core.SessionID || profile.TranscriptSHA256 != digestString([]byte(coreURI)) {
		return errors.New("v7 Accept profile is not bound to its compact core")
	}
	if err := validateV7ProfileExtension("accept-v6.1", v.Core.Responder, v.Core.SessionID, profile.TranscriptSHA256, v.ICE, v.Predictions, profile); err != nil {
		return err
	}
	if err := validateV7CoordinatorCapabilities(profile, inv.Core.Coordinators, time.UnixMilli(inv.Profile.IssuedAtUnixMillis)); err != nil {
		return err
	}
	if err := validateV7CandidateFreshness(v.Core.State, profile.TTLMillis); err != nil {
		return err
	}
	if len(v.Signature) == 0 || len(v.Signature) > 512 {
		return errors.New("v7 Accept signature size is invalid")
	}
	payload, err := v.payload()
	if err != nil {
		return err
	}
	return verifyInteractiveV7Signature(v.Core.PublicKey, v.Signature, v.Core.Responder, interactiveV7AcceptDomain, payload)
}

func verifyInteractiveV7Signature(publicBytes, signature []byte, expected, domain string, payload []byte) error {
	if len(publicBytes) == 0 || len(publicBytes) > 512 || len(signature) == 0 || len(signature) > 512 {
		return errors.New("v7 key or signature size is invalid")
	}
	publicKey, err := libcrypto.UnmarshalPublicKey(publicBytes)
	if err != nil {
		return errors.New("v7 public key encoding is invalid")
	}
	id, err := peer.IDFromPublicKey(publicKey)
	if err != nil || id.String() != expected {
		return errors.New("v7 public key does not match declared Peer ID")
	}
	valid, err := publicKey.Verify(append([]byte(domain), payload...), signature)
	if err != nil || !valid {
		return errors.New("v7 signature is invalid")
	}
	return nil
}

func FormatInteractiveInviteV7URI(v InteractiveInviteV7) (string, error) {
	if err := VerifyInteractiveInviteV7(v); err != nil {
		return "", err
	}
	payload, err := v.payload()
	if err != nil {
		return "", err
	}
	var wirePayload interactiveV7InvitePayload
	if err := interactiveV7DecMode.Unmarshal(payload, &wirePayload); err != nil {
		return "", errors.New("locally encoded v7 Invite payload could not be reconstructed")
	}
	body, err := interactiveV7EncMode.Marshal(v7InviteEnvelope{Payload: wirePayload, Signature: bytes.Clone(v.Signature)})
	if err != nil {
		return "", err
	}
	return formatInteractiveV7URI("invite", body)
}

func FormatInteractiveAcceptV7URI(v InteractiveAcceptV7, inviteURI string) (string, error) {
	if err := VerifyInteractiveAcceptV7(v, inviteURI); err != nil {
		return "", err
	}
	payload, err := v.payload()
	if err != nil {
		return "", err
	}
	var wirePayload interactiveV7AcceptPayload
	if err := interactiveV7DecMode.Unmarshal(payload, &wirePayload); err != nil {
		return "", errors.New("locally encoded v7 Accept payload could not be reconstructed")
	}
	body, err := interactiveV7EncMode.Marshal(v7AcceptEnvelope{Payload: wirePayload, Signature: bytes.Clone(v.Signature)})
	if err != nil {
		return "", err
	}
	return formatInteractiveV7URI("accept", body)
}

func ParseInteractiveInviteV7URI(raw string) (InteractiveInviteV7, error) {
	body, err := parseInteractiveV7URI(raw, "invite")
	if err != nil {
		return InteractiveInviteV7{}, err
	}
	var env v7InviteEnvelope
	if err := interactiveV7DecMode.Unmarshal(body, &env); err != nil {
		return InteractiveInviteV7{}, errors.New("v7 Invite CBOR is malformed")
	}
	canonical, err := interactiveV7EncMode.Marshal(env)
	if err != nil || !bytes.Equal(canonical, body) {
		return InteractiveInviteV7{}, errors.New("v7 Invite CBOR is not canonical")
	}
	if env.Payload.Version != interactiveV7WireVersion || env.Payload.Kind != interactiveV7WireInvite {
		return InteractiveInviteV7{}, errors.New("v7 Invite version or message type is invalid")
	}
	core, err := v7DecodeInviteCore(env.Payload.Core)
	if err != nil {
		return InteractiveInviteV7{}, err
	}
	iceParameters, err := v7DecodeICE(env.Payload.ICE)
	if err != nil {
		return InteractiveInviteV7{}, err
	}
	predictions, err := v7DecodePredictions(env.Payload.Predictions)
	if err != nil {
		return InteractiveInviteV7{}, err
	}
	profile, err := v7DecodeProfile(env.Payload.Profile)
	if err != nil {
		return InteractiveInviteV7{}, err
	}
	profile.SessionID = core.SessionID
	v := InteractiveInviteV7{Core: core, IssuedAtUnixMillis: env.Payload.IssuedAtUnixMillis, ParentTTLMillis: env.Payload.ParentTTLMillis, ICE: iceParameters, Predictions: predictions, Profile: profile, Signature: bytes.Clone(env.Signature)}
	if err := VerifyInteractiveInviteV7(v); err != nil {
		return InteractiveInviteV7{}, err
	}
	return v, nil
}

func ParseInteractiveAcceptV7URI(raw, inviteURI string) (InteractiveAcceptV7, error) {
	body, err := parseInteractiveV7URI(raw, "accept")
	if err != nil {
		return InteractiveAcceptV7{}, err
	}
	var env v7AcceptEnvelope
	if err := interactiveV7DecMode.Unmarshal(body, &env); err != nil {
		return InteractiveAcceptV7{}, errors.New("v7 Accept CBOR is malformed")
	}
	canonical, err := interactiveV7EncMode.Marshal(env)
	if err != nil || !bytes.Equal(canonical, body) {
		return InteractiveAcceptV7{}, errors.New("v7 Accept CBOR is not canonical")
	}
	if env.Payload.Version != interactiveV7WireVersion || env.Payload.Kind != interactiveV7WireAccept {
		return InteractiveAcceptV7{}, errors.New("v7 Accept version or message type is invalid")
	}
	core, err := v7DecodeAcceptCore(env.Payload.Core)
	if err != nil {
		return InteractiveAcceptV7{}, err
	}
	iceParameters, err := v7DecodeICE(env.Payload.ICE)
	if err != nil {
		return InteractiveAcceptV7{}, err
	}
	predictions, err := v7DecodePredictions(env.Payload.Predictions)
	if err != nil {
		return InteractiveAcceptV7{}, err
	}
	profile, err := v7DecodeProfile(env.Payload.Profile)
	if err != nil {
		return InteractiveAcceptV7{}, err
	}
	profile.SessionID = core.SessionID
	v := InteractiveAcceptV7{Core: core, InviteDigest: hex.EncodeToString(env.Payload.InviteDigest), IssuedAtUnixMillis: env.Payload.IssuedAtUnixMillis, ICE: iceParameters, Predictions: predictions, Profile: profile, Signature: bytes.Clone(env.Signature)}
	if err := VerifyInteractiveAcceptV7(v, inviteURI); err != nil {
		return InteractiveAcceptV7{}, err
	}
	return v, nil
}

func InteractiveV7URIType(raw string) string {
	if !strings.HasPrefix(raw, InteractiveV7URIPath) {
		return ""
	}
	path := strings.TrimPrefix(raw, InteractiveV7URIPath)
	kind, _, ok := strings.Cut(path, "/")
	if ok && (kind == "invite" || kind == "accept" || kind == "update" || kind == "ready") {
		return kind
	}
	return ""
}

// InteractiveV7MessageSessionID extracts only the bounded signed-envelope
// session identifier needed to select an already active local session. The
// caller must still invoke the message-specific parser and signature checks.
func InteractiveV7MessageSessionID(raw string) (string, error) {
	kind := InteractiveV7URIType(raw)
	body, err := parseInteractiveV7URI(raw, kind)
	if err != nil || kind == "" {
		return "", errors.New("v7 message type or bounded payload is invalid")
	}
	switch kind {
	case "invite":
		var env v7InviteEnvelope
		if err := interactiveV7DecMode.Unmarshal(body, &env); err != nil || len(env.Payload.Core.SessionID) != 16 {
			return "", errors.New("v7 Invite session identifier is malformed")
		}
		return hex.EncodeToString(env.Payload.Core.SessionID), nil
	case "accept":
		var env v7AcceptEnvelope
		if err := interactiveV7DecMode.Unmarshal(body, &env); err != nil || len(env.Payload.Core.SessionID) != 16 {
			return "", errors.New("v7 Accept session identifier is malformed")
		}
		return hex.EncodeToString(env.Payload.Core.SessionID), nil
	case "update":
		var env v7RevisionEnvelope
		if err := interactiveV7DecMode.Unmarshal(body, &env); err != nil || len(env.Payload.SessionID) != 16 {
			return "", errors.New("v7 update session identifier is malformed")
		}
		return hex.EncodeToString(env.Payload.SessionID), nil
	case "ready":
		var env v7ReadinessEnvelope
		if err := interactiveV7DecMode.Unmarshal(body, &env); err != nil || len(env.Payload.SessionID) != 16 {
			return "", errors.New("v7 readiness session identifier is malformed")
		}
		return hex.EncodeToString(env.Payload.SessionID), nil
	default:
		return "", errors.New("v7 message type is unsupported")
	}
}

func NormalizeInteractiveV7Text(raw string) (string, error) {
	if raw == "" || len(raw) > InteractiveV7MaxBytes || strings.Trim(raw, " \t") != raw {
		return "", errors.New("Invite v7 text is empty, oversized, or padded")
	}
	if strings.HasSuffix(raw, "\r\n") {
		raw = strings.TrimSuffix(raw, "\r\n")
	} else if strings.HasSuffix(raw, "\n") {
		raw = strings.TrimSuffix(raw, "\n")
	}
	if strings.HasSuffix(raw, "\r") || strings.Count(strings.ToLower(raw), "prnlconnect://") != 1 {
		return "", errors.New("Invite v7 text must contain one complete URI")
	}
	if !strings.HasPrefix(raw, InteractiveV7URIPath) {
		return "", errors.New("Invite v7 URI path is invalid")
	}
	normalized := normalizeSessionURI(raw, InteractiveV7URIPath, "invite", "accept", "update", "ready")
	if normalized == "" || len(normalized) > InteractiveV7MaxBytes || strings.ContainsAny(normalized, " \t\r\n") || InteractiveV7URIType(normalized) == "" {
		return "", errors.New("Invite v7 URI is malformed or exceeds the normalization bounds")
	}
	return normalized, nil
}

func formatInteractiveV7URI(kind string, body []byte) (string, error) {
	if len(body) == 0 || len(body) > InteractiveV7MaxPayload {
		return "", errors.New("Invite v7 CBOR payload exceeds its bound")
	}
	uri := InteractiveV7URIPath + kind + "/" + base64.RawURLEncoding.EncodeToString(body)
	if len(uri) > InteractiveV7MaxBytes {
		return "", errors.New("Invite v7 URI exceeds its bound")
	}
	return uri, nil
}

func parseInteractiveV7URI(raw, kind string) ([]byte, error) {
	if raw == "" || len(raw) > InteractiveV7MaxBytes || strings.TrimSpace(raw) != raw {
		return nil, errors.New("Invite v7 URI is empty, oversized, or padded")
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "prnlconnect" || u.Host != "session" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.RawPath != "" {
		return nil, errors.New("expected a canonical Invite v7 URI")
	}
	path := strings.TrimPrefix(u.Path, "/v7/")
	prefix := kind + "/"
	if !strings.HasPrefix(path, prefix) || strings.Contains(strings.TrimPrefix(path, prefix), "/") {
		return nil, errors.New("Invite v7 URI type does not match its message")
	}
	encoded := strings.TrimPrefix(path, prefix)
	if u.EscapedPath() != "/v7/"+prefix+encoded {
		return nil, errors.New("Invite v7 URI path is not canonical")
	}
	body, err := base64.RawURLEncoding.Strict().DecodeString(encoded)
	if err != nil || len(body) == 0 || len(body) > InteractiveV7MaxPayload || base64.RawURLEncoding.EncodeToString(body) != encoded {
		return nil, errors.New("Invite v7 payload is malformed or oversized")
	}
	return body, nil
}

func v7EncodeInviteCore(v InteractiveInviteV4) (v7InviteCore, error) {
	session, err := hex.DecodeString(v.SessionID)
	if err != nil || len(session) != 16 {
		return v7InviteCore{}, errors.New("v4 Invite session ID is invalid")
	}
	challenge, err := hex.DecodeString(v.InitiatorChallenge)
	if err != nil || len(challenge) != 32 {
		return v7InviteCore{}, errors.New("v4 Invite challenge is invalid")
	}
	state, err := v7EncodeState(v.State)
	if err != nil {
		return v7InviteCore{}, err
	}
	coordinators := make([]v7Coordinator, len(v.Coordinators))
	for i, c := range v.Coordinators {
		coordinators[i], err = v7EncodeCoordinator(c)
		if err != nil {
			return v7InviteCore{}, err
		}
	}
	return v7InviteCore{SessionID: session, InitiatorChallenge: challenge, State: state, Coordinators: coordinators, PublicKey: bytes.Clone(v.PublicKey), Signature: bytes.Clone(v.Signature)}, nil
}

func v7DecodeInviteCore(w v7InviteCore) (InteractiveInviteV4, error) {
	if len(w.SessionID) != 16 || len(w.InitiatorChallenge) != 32 {
		return InteractiveInviteV4{}, errors.New("v7 Invite core session or challenge is invalid")
	}
	key, err := libcrypto.UnmarshalPublicKey(w.PublicKey)
	if err != nil {
		return InteractiveInviteV4{}, errors.New("v7 Invite public key is invalid")
	}
	id, err := peer.IDFromPublicKey(key)
	if err != nil {
		return InteractiveInviteV4{}, errors.New("v7 Invite signer identity is invalid")
	}
	state, err := v7DecodeState(w.State, id)
	if err != nil {
		return InteractiveInviteV4{}, err
	}
	coordinators := make([]InteractiveCoordinatorEntryV4, len(w.Coordinators))
	for i, c := range w.Coordinators {
		coordinators[i], err = v7DecodeCoordinator(c)
		if err != nil {
			return InteractiveInviteV4{}, err
		}
	}
	return InteractiveInviteV4{SchemaVersion: InteractiveSessionV4Schema, MessageType: "invite-v4", Protocol: InteractiveSessionV4ProtocolID, SessionID: hex.EncodeToString(w.SessionID), Initiator: id.String(), InitiatorChallenge: hex.EncodeToString(w.InitiatorChallenge), State: state, Coordinators: coordinators, PublicKey: bytes.Clone(w.PublicKey), Signature: bytes.Clone(w.Signature)}, nil
}

func v7EncodeAcceptCore(v InteractiveAcceptV4) (v7AcceptCore, error) {
	state, err := v7EncodeState(v.State)
	if err != nil {
		return v7AcceptCore{}, err
	}
	decode := func(text string, n int) ([]byte, error) {
		b, e := hex.DecodeString(text)
		if e != nil || len(b) != n {
			return nil, errors.New("v4 Accept digest or identifier is invalid")
		}
		return b, nil
	}
	sid, err := decode(v.SessionID, 16)
	if err != nil {
		return v7AcceptCore{}, err
	}
	idA, err := peer.Decode(v.Initiator)
	if err != nil {
		return v7AcceptCore{}, errors.New("v4 Accept inviter Peer ID is invalid")
	}
	idB, err := peer.Decode(v.Responder)
	if err != nil {
		return v7AcceptCore{}, errors.New("v4 Accept responder Peer ID is invalid")
	}
	inviteDigest, err := decode(v.InviteDigest, 32)
	if err != nil {
		return v7AcceptCore{}, err
	}
	challengeA, err := decode(v.InitiatorChallenge, 32)
	if err != nil {
		return v7AcceptCore{}, err
	}
	challengeB, err := decode(v.ResponderChallenge, 32)
	if err != nil {
		return v7AcceptCore{}, err
	}
	candidates, err := decode(v.ConsentedCandidates, 32)
	if err != nil {
		return v7AcceptCore{}, err
	}
	coordinators, err := decode(v.ConsentedCoordinators, 32)
	if err != nil {
		return v7AcceptCore{}, err
	}
	return v7AcceptCore{SessionID: sid, InviteDigest: inviteDigest, Initiator: []byte(idA), Responder: []byte(idB), InitiatorChallenge: challengeA, ResponderChallenge: challengeB, ConsentedCandidates: candidates, ConsentedCoordinators: coordinators, State: state, Consent: v.Consent, PublicKey: bytes.Clone(v.PublicKey), Signature: bytes.Clone(v.Signature)}, nil
}

func v7DecodeAcceptCore(w v7AcceptCore) (InteractiveAcceptV4, error) {
	if len(w.SessionID) != 16 || len(w.InviteDigest) != 32 || len(w.InitiatorChallenge) != 32 || len(w.ResponderChallenge) != 32 || len(w.ConsentedCandidates) != 32 || len(w.ConsentedCoordinators) != 32 {
		return InteractiveAcceptV4{}, errors.New("v7 Accept core has an invalid fixed-size field")
	}
	initiator, responder := peer.ID(w.Initiator), peer.ID(w.Responder)
	if _, err := peer.Decode(initiator.String()); err != nil {
		return InteractiveAcceptV4{}, errors.New("v7 Accept inviter Peer ID is invalid")
	}
	if _, err := peer.Decode(responder.String()); err != nil {
		return InteractiveAcceptV4{}, errors.New("v7 Accept responder Peer ID is invalid")
	}
	state, err := v7DecodeState(w.State, responder)
	if err != nil {
		return InteractiveAcceptV4{}, err
	}
	return InteractiveAcceptV4{SchemaVersion: InteractiveSessionV4Schema, MessageType: "accept-v4", Protocol: InteractiveSessionV4ProtocolID, SessionID: hex.EncodeToString(w.SessionID), InviteDigest: hex.EncodeToString(w.InviteDigest), Initiator: initiator.String(), Responder: responder.String(), InitiatorChallenge: hex.EncodeToString(w.InitiatorChallenge), ResponderChallenge: hex.EncodeToString(w.ResponderChallenge), ConsentedCandidates: hex.EncodeToString(w.ConsentedCandidates), ConsentedCoordinators: hex.EncodeToString(w.ConsentedCoordinators), State: state, Consent: w.Consent, PublicKey: bytes.Clone(w.PublicKey), Signature: bytes.Clone(w.Signature)}, nil
}

func v7EncodeState(s InteractiveCandidateStateV3) (v7CandidateState, error) {
	candidates := make([]v7Candidate, len(s.Candidates))
	for i, c := range s.Candidates {
		obs, err := hex.DecodeString(c.ObservationID)
		if err != nil || len(obs) != 16 {
			return v7CandidateState{}, errors.New("candidate observation ID is invalid")
		}
		address, err := ma.NewMultiaddr(c.Multiaddr)
		if err != nil {
			return v7CandidateState{}, errors.New("candidate multiaddress is invalid")
		}
		transport, err := v7TransportCode(c.Transport)
		if err != nil {
			return v7CandidateState{}, err
		}
		family, err := v7FamilyCode(c.Family)
		if err != nil {
			return v7CandidateState{}, err
		}
		source, claim, err := v7SourceClaimCode(c.Source, c.Claim)
		if err != nil {
			return v7CandidateState{}, err
		}
		candidates[i] = v7Candidate{ObservationID: obs, Multiaddr: bytes.Clone(address.Bytes()), Transport: transport, Family: family, Source: source, Claim: claim, NetworkGeneration: c.NetworkGeneration, SocketGeneration: c.SocketGeneration, FreshnessTTLMillis: c.FreshnessTTLMillis}
	}
	return v7CandidateState{AppVersion: s.AppVersion, Roles: append([]string{}, s.Roles...), Protocols: append([]string{}, s.Protocols...), Transports: append([]string{}, s.Transports...), Capabilities: append([]string{}, s.Capabilities...), ProxyProtocols: append([]string{}, s.ProxyProtocols...), Revision: s.Revision, NetworkGeneration: s.NetworkGeneration, Candidates: candidates, Diagnostic: s.Diagnostic}, nil
}

func v7DecodeState(w v7CandidateState, owner peer.ID) (InteractiveCandidateStateV3, error) {
	candidates := make([]InteractiveCandidateV3, len(w.Candidates))
	for i, c := range w.Candidates {
		if len(c.ObservationID) != 16 {
			return InteractiveCandidateStateV3{}, errors.New("v7 candidate observation ID size is invalid")
		}
		address, err := ma.NewMultiaddrBytes(c.Multiaddr)
		if err != nil {
			return InteractiveCandidateStateV3{}, errors.New("v7 candidate binary multiaddress is invalid")
		}
		transport, err := v7TransportName(c.Transport)
		if err != nil {
			return InteractiveCandidateStateV3{}, err
		}
		family, err := v7FamilyName(c.Family)
		if err != nil {
			return InteractiveCandidateStateV3{}, err
		}
		source, claim, err := v7SourceClaimName(c.Source, c.Claim)
		if err != nil {
			return InteractiveCandidateStateV3{}, err
		}
		candidates[i] = InteractiveCandidateV3{ObservationID: hex.EncodeToString(c.ObservationID), Multiaddr: address.String(), Transport: transport, Family: family, Source: source, Claim: claim, NetworkGeneration: c.NetworkGeneration, SocketGeneration: c.SocketGeneration, FreshnessTTLMillis: c.FreshnessTTLMillis}
	}
	return InteractiveCandidateStateV3{PeerID: owner.String(), NetworkID: InteractiveNetworkID, AppVersion: w.AppVersion, Roles: append([]string{}, w.Roles...), Protocols: append([]string{}, w.Protocols...), Transports: append([]string{}, w.Transports...), Capabilities: append([]string{}, w.Capabilities...), ProxyProtocols: append([]string{}, w.ProxyProtocols...), Revision: w.Revision, NetworkGeneration: w.NetworkGeneration, Candidates: candidates, Diagnostic: w.Diagnostic}, nil
}

func validateV7CandidateFreshness(state InteractiveCandidateStateV3, snapshotTTL uint32) error {
	if snapshotTTL == 0 || time.Duration(snapshotTTL)*time.Millisecond > InteractiveV7MaxSnapshotTTL {
		return errors.New("v7 candidate snapshot freshness window is invalid")
	}
	for _, candidate := range state.Candidates {
		if candidate.FreshnessTTLMillis == 0 || candidate.FreshnessTTLMillis > snapshotTTL ||
			time.Duration(candidate.FreshnessTTLMillis)*time.Millisecond > InteractiveV7MaxSnapshotTTL {
			return errors.New("v7 candidate freshness is missing or exceeds its signed snapshot window")
		}
	}
	return nil
}

func v7EncodeCoordinator(c InteractiveCoordinatorEntryV4) (v7Coordinator, error) {
	sid, e := hex.DecodeString(c.SessionID)
	if e != nil || len(sid) != 16 {
		return v7Coordinator{}, errors.New("coordinator session ID is invalid")
	}
	inv, e := peer.Decode(c.Inviter)
	if e != nil {
		return v7Coordinator{}, errors.New("coordinator inviter ID is invalid")
	}
	coord, e := peer.Decode(c.Coordinator)
	if e != nil {
		return v7Coordinator{}, errors.New("coordinator ID is invalid")
	}
	permit, e := hex.DecodeString(c.PermitID)
	if e != nil || len(permit) != 16 {
		return v7Coordinator{}, errors.New("coordinator permit ID is invalid")
	}
	challenge, e := hex.DecodeString(c.Challenge)
	if e != nil || len(challenge) != 32 {
		return v7Coordinator{}, errors.New("coordinator challenge is invalid")
	}
	state := InteractiveCandidateStateV3{PeerID: c.Coordinator, NetworkID: InteractiveNetworkID, Roles: []string{}, Protocols: []string{}, Transports: []string{}, Capabilities: []string{}, ProxyProtocols: []string{}, NetworkGeneration: c.NetworkGeneration, Candidates: c.Candidates}
	encoded, e := v7EncodeState(state)
	if e != nil {
		return v7Coordinator{}, e
	}
	freshness, e := v7EncodeCoordinatorFreshness(c.FreshnessV7)
	if e != nil {
		return v7Coordinator{}, e
	}
	return v7Coordinator{Protocol: c.Protocol, SessionID: sid, Inviter: []byte(inv), Coordinator: []byte(coord), PermitID: permit, Challenge: challenge, TTLMillis: c.TTLMillis, NetworkGeneration: c.NetworkGeneration, Capabilities: append([]string{}, c.Capabilities...), Candidates: encoded.Candidates, PublicKey: bytes.Clone(c.PublicKey), Signature: bytes.Clone(c.Signature), Freshness: freshness}, nil
}

func v7DecodeCoordinator(w v7Coordinator) (InteractiveCoordinatorEntryV4, error) {
	if len(w.SessionID) != 16 || len(w.PermitID) != 16 || len(w.Challenge) != 32 {
		return InteractiveCoordinatorEntryV4{}, errors.New("v7 coordinator fixed-size field is invalid")
	}
	inv, coord := peer.ID(w.Inviter), peer.ID(w.Coordinator)
	if _, e := peer.Decode(inv.String()); e != nil {
		return InteractiveCoordinatorEntryV4{}, errors.New("v7 coordinator inviter ID is invalid")
	}
	if _, e := peer.Decode(coord.String()); e != nil {
		return InteractiveCoordinatorEntryV4{}, errors.New("v7 coordinator ID is invalid")
	}
	wState := v7CandidateState{Roles: []string{}, Protocols: []string{}, Transports: []string{}, Capabilities: []string{}, ProxyProtocols: []string{}, NetworkGeneration: w.NetworkGeneration, Candidates: w.Candidates}
	state, e := v7DecodeState(wState, coord)
	if e != nil {
		return InteractiveCoordinatorEntryV4{}, e
	}
	entry := InteractiveCoordinatorEntryV4{Protocol: w.Protocol, SessionID: hex.EncodeToString(w.SessionID), Inviter: inv.String(), Coordinator: coord.String(), PermitID: hex.EncodeToString(w.PermitID), Challenge: hex.EncodeToString(w.Challenge), TTLMillis: w.TTLMillis, NetworkGeneration: w.NetworkGeneration, Capabilities: append([]string{}, w.Capabilities...), Candidates: state.Candidates, PublicKey: bytes.Clone(w.PublicKey), Signature: bytes.Clone(w.Signature)}
	entry.FreshnessV7, e = v7DecodeCoordinatorFreshness(w.Freshness, entry)
	if e != nil {
		return InteractiveCoordinatorEntryV4{}, e
	}
	return entry, nil
}

func v7EncodeCoordinatorFreshness(value *InteractiveCoordinatorFreshnessV7) (*v7CoordinatorFreshness, error) {
	if value == nil {
		return nil, nil
	}
	if len(value.Candidates) > InteractiveSessionV4MaxCoordCandidates {
		return nil, errors.New("v7 coordinator freshness candidate count exceeds its bound")
	}
	candidates := make([]v7CoordinatorCandidateFreshness, len(value.Candidates))
	for index, candidate := range value.Candidates {
		observation, err := hex.DecodeString(candidate.ObservationID)
		if err != nil || len(observation) != 16 {
			return nil, errors.New("v7 coordinator freshness observation ID is invalid")
		}
		candidates[index] = v7CoordinatorCandidateFreshness{ObservationID: observation, TTLMillis: candidate.TTLMillis}
	}
	return &v7CoordinatorFreshness{IssuedAtUnixMillis: value.IssuedAtUnixMillis, Candidates: candidates,
		PublicKey: bytes.Clone(value.PublicKey), Signature: bytes.Clone(value.Signature)}, nil
}

func v7DecodeCoordinatorFreshness(value *v7CoordinatorFreshness, entry InteractiveCoordinatorEntryV4) (*InteractiveCoordinatorFreshnessV7, error) {
	if value == nil {
		return nil, nil
	}
	if len(value.Candidates) > InteractiveSessionV4MaxCoordCandidates {
		return nil, errors.New("v7 coordinator freshness candidate count exceeds its bound")
	}
	digest, err := interactiveCoordinatorEntryDigestV7(entry)
	if err != nil {
		return nil, err
	}
	candidates := make([]InteractiveCoordinatorCandidateFreshnessV7, len(value.Candidates))
	for index, candidate := range value.Candidates {
		if len(candidate.ObservationID) != 16 {
			return nil, errors.New("v7 coordinator freshness observation ID has invalid size")
		}
		candidates[index] = InteractiveCoordinatorCandidateFreshnessV7{ObservationID: hex.EncodeToString(candidate.ObservationID), TTLMillis: candidate.TTLMillis}
	}
	return &InteractiveCoordinatorFreshnessV7{SessionID: entry.SessionID, Inviter: entry.Inviter, Coordinator: entry.Coordinator,
		EntryDigest: digest, IssuedAtUnixMillis: value.IssuedAtUnixMillis, NetworkGeneration: entry.NetworkGeneration,
		Candidates: candidates, PublicKey: bytes.Clone(value.PublicKey), Signature: bytes.Clone(value.Signature)}, nil
}

func v7TransportCode(v string) (uint8, error) {
	switch v {
	case "tcp":
		return 1, nil
	case "quic-v1":
		return 2, nil
	case "relay-v2":
		return 3, nil
	case "wss":
		return 4, nil
	default:
		return 0, errors.New("unsupported candidate transport")
	}
}
func v7TransportName(v uint8) (string, error) {
	switch v {
	case 1:
		return "tcp", nil
	case 2:
		return "quic-v1", nil
	case 3:
		return "relay-v2", nil
	case 4:
		return "wss", nil
	default:
		return "", errors.New("unknown compact candidate transport")
	}
}
func v7FamilyCode(v string) (uint8, error) {
	switch v {
	case "ipv4":
		return 4, nil
	case "ipv6":
		return 6, nil
	default:
		return 0, errors.New("unsupported candidate address family")
	}
}
func v7FamilyName(v uint8) (string, error) {
	switch v {
	case 4:
		return "ipv4", nil
	case 6:
		return "ipv6", nil
	default:
		return "", errors.New("unknown compact candidate family")
	}
}
func v7SourceClaimCode(source, claim string) (uint8, uint8, error) {
	values := map[string]struct{ source, claim uint8 }{"listener": {1, 1}, "autonat": {2, 2}, "identify": {3, 1}, "peer-assisted": {4, 1}, "distributed-stun": {5, 1}, "external-stun": {6, 1}, "port-mapping": {7, 3}, "relay-reservation": {8, 4}, "authenticated-history": {9, 5}, "diagnostic": {10, 6}}
	v, ok := values[source]
	if !ok {
		return 0, 0, errors.New("unsupported candidate provenance")
	}
	if claimCode, ok := map[string]uint8{"observed-unverified": 1, "confirmed-for-address": 2, "mapped-unverified": 3, "active-relay-unverified": 4, "historical-authenticated": 5, "diagnostic-loopback": 6}[claim]; !ok || claimCode != v.claim {
		return 0, 0, errors.New("candidate provenance and claim are inconsistent")
	}
	return v.source, v.claim, nil
}
func v7SourceClaimName(source, claim uint8) (string, string, error) {
	values := map[uint8]struct{ source, claim string }{1: {"listener", "observed-unverified"}, 2: {"autonat", "confirmed-for-address"}, 3: {"identify", "observed-unverified"}, 4: {"peer-assisted", "observed-unverified"}, 5: {"distributed-stun", "observed-unverified"}, 6: {"external-stun", "observed-unverified"}, 7: {"port-mapping", "mapped-unverified"}, 8: {"relay-reservation", "active-relay-unverified"}, 9: {"authenticated-history", "historical-authenticated"}, 10: {"diagnostic", "diagnostic-loopback"}}
	v, ok := values[source]
	if !ok || map[string]uint8{"observed-unverified": 1, "confirmed-for-address": 2, "mapped-unverified": 3, "active-relay-unverified": 4, "historical-authenticated": 5, "diagnostic-loopback": 6}[v.claim] != claim {
		return "", "", errors.New("unknown compact candidate provenance or claim")
	}
	return v.source, v.claim, nil
}

func v7EncodeICE(v InteractiveICEParametersV5) (v7ICE, error) {
	r := uint8(0)
	if v.Role == "controlling" {
		r = 1
	} else if v.Role == "controlled" {
		r = 2
	} else if v.Role != "" {
		return v7ICE{}, errors.New("unknown ICE role")
	}
	return v7ICE{Available: v.Available, UsernameFragment: v.UsernameFragment, Password: v.Password, Candidates: append([]string{}, v.Candidates...), Role: r, NetworkGeneration: v.NetworkGeneration, SocketGeneration: v.SocketGeneration, TTLMillis: v.TTLMillis}, nil
}
func v7DecodeICE(v v7ICE) (InteractiveICEParametersV5, error) {
	role := ""
	switch v.Role {
	case 0:
	case 1:
		role = "controlling"
	case 2:
		role = "controlled"
	default:
		return InteractiveICEParametersV5{}, errors.New("unknown compact ICE role")
	}
	return InteractiveICEParametersV5{Available: v.Available, UsernameFragment: v.UsernameFragment, Password: v.Password, Candidates: append([]string{}, v.Candidates...), Role: role, NetworkGeneration: v.NetworkGeneration, SocketGeneration: v.SocketGeneration, TTLMillis: v.TTLMillis}, nil
}

func v7PredictionCode(v string) (uint8, error) {
	switch v {
	case "n_plus_1":
		return 1, nil
	case "evm":
		return 2, nil
	case "psm":
		return 3, nil
	case "variable_increment":
		return 4, nil
	case "adaptive_statistical":
		return 5, nil
	case "combined":
		return 6, nil
	default:
		return 0, errors.New("unknown v7 predictor")
	}
}
func v7PredictionName(v uint8) (string, error) {
	switch v {
	case 1:
		return "n_plus_1", nil
	case 2:
		return "evm", nil
	case 3:
		return "psm", nil
	case 4:
		return "variable_increment", nil
	case 5:
		return "adaptive_statistical", nil
	case 6:
		return "combined", nil
	default:
		return "", errors.New("unknown compact predictor")
	}
}
func v7EncodePredictions(values []PredictedCandidateV6) ([]v7Prediction, error) {
	out := make([]v7Prediction, len(values))
	for i, p := range values {
		model, e := v7PredictionCode(p.Model)
		if e != nil {
			return nil, e
		}
		basis, e := hex.DecodeString(p.BasisSHA256)
		if e != nil || len(basis) != 32 {
			return nil, errors.New("prediction basis digest is invalid")
		}
		out[i] = v7Prediction{Model: model, Candidate: p.Candidate, BasisSHA256: basis, IssuedAtUnixMillis: p.IssuedAtUnixMillis, OwnerNetworkGeneration: p.OwnerNetworkGeneration, OwnerSocketGeneration: p.OwnerSocketGeneration, TTLMillis: p.TTLMillis}
	}
	return out, nil
}
func v7DecodePredictions(values []v7Prediction) ([]PredictedCandidateV6, error) {
	out := make([]PredictedCandidateV6, len(values))
	for i, p := range values {
		model, e := v7PredictionName(p.Model)
		if e != nil {
			return nil, e
		}
		if len(p.BasisSHA256) != 32 {
			return nil, errors.New("compact prediction basis digest has invalid size")
		}
		out[i] = PredictedCandidateV6{Provenance: "predicted-unverified", Model: model, Candidate: p.Candidate, BasisSHA256: hex.EncodeToString(p.BasisSHA256), IssuedAtUnixMillis: p.IssuedAtUnixMillis, OwnerNetworkGeneration: p.OwnerNetworkGeneration, OwnerSocketGeneration: p.OwnerSocketGeneration, TTLMillis: p.TTLMillis}
	}
	return out, nil
}

func v7CapabilityCode(v string) (uint8, error) {
	switch v {
	case "automatic-port-mapping":
		return 8, nil
	case "direct-genesis":
		return 1, nil
	case "distributed-stun":
		return 9, nil
	case "external-stun":
		return 10, nil
	case "ice-assisted-quic":
		return 2, nil
	case "ipv4":
		return 11, nil
	case "ipv6":
		return 12, nil
	case "nat-self-discovery":
		return 13, nil
	case "peer-assisted-coordination":
		return 14, nil
	case "predictive-traversal":
		return 3, nil
	case "predictor-adaptive-statistical":
		return 19, nil
	case "predictor-combined-portfolio":
		return 20, nil
	case "predictor-evm":
		return 21, nil
	case "predictor-n-plus-one":
		return 22, nil
	case "predictor-psm":
		return 23, nil
	case "predictor-variable-increment":
		return 24, nil
	case "wss-coordinator-underlay":
		return 25, nil
	case "quic":
		return 15, nil
	case "recovery":
		return 16, nil
	case "coordination-v2":
		return 4, nil
	case "relay-v2":
		return 5, nil
	case "tcp":
		return 17, nil
	case "wss":
		return 18, nil
	case "dcutr":
		return 6, nil
	case "webrtc-direct":
		return 7, nil
	default:
		return 0, errors.New("unknown v7 connectivity capability")
	}
}
func v7CapabilityName(v uint8) (string, error) {
	switch v {
	case 8:
		return "automatic-port-mapping", nil
	case 1:
		return "direct-genesis", nil
	case 9:
		return "distributed-stun", nil
	case 10:
		return "external-stun", nil
	case 2:
		return "ice-assisted-quic", nil
	case 11:
		return "ipv4", nil
	case 12:
		return "ipv6", nil
	case 13:
		return "nat-self-discovery", nil
	case 14:
		return "peer-assisted-coordination", nil
	case 3:
		return "predictive-traversal", nil
	case 19:
		return "predictor-adaptive-statistical", nil
	case 20:
		return "predictor-combined-portfolio", nil
	case 21:
		return "predictor-evm", nil
	case 22:
		return "predictor-n-plus-one", nil
	case 23:
		return "predictor-psm", nil
	case 24:
		return "predictor-variable-increment", nil
	case 25:
		return "wss-coordinator-underlay", nil
	case 15:
		return "quic", nil
	case 16:
		return "recovery", nil
	case 4:
		return "coordination-v2", nil
	case 5:
		return "relay-v2", nil
	case 17:
		return "tcp", nil
	case 18:
		return "wss", nil
	case 6:
		return "dcutr", nil
	case 7:
		return "webrtc-direct", nil
	default:
		return "", errors.New("unknown compact connectivity capability")
	}
}
func v7EncodeProfile(v ConnectivityProfileV61) (v7Profile, error) {
	encodeCaps := func(values []string) ([]uint8, error) {
		caps := make([]uint8, len(values))
		for i, s := range values {
			code, e := v7CapabilityCode(s)
			if e != nil {
				return nil, e
			}
			caps[i] = code
		}
		return caps, nil
	}
	caps, err := encodeCaps(v.Capabilities)
	if err != nil {
		return v7Profile{}, err
	}
	enabled, err := encodeCaps(v.EnabledCapabilities)
	if err != nil {
		return v7Profile{}, err
	}
	available, err := encodeCaps(v.AvailableCapabilities)
	if err != nil {
		return v7Profile{}, err
	}
	digest, e := hex.DecodeString(v.TranscriptSHA256)
	if e != nil || len(digest) != 32 {
		return v7Profile{}, errors.New("profile transcript digest is invalid")
	}
	out := v7Profile{SchemaVersion: uint8(v.SchemaVersion), TranscriptSHA256: digest, IssuedAtUnixMillis: v.IssuedAtUnixMillis, TTLMillis: v.TTLMillis, OwnerNetworkGeneration: v.OwnerNetworkGeneration, OwnerSocketGeneration: v.OwnerSocketGeneration, Capabilities: caps, EnabledCapabilities: enabled, AvailableCapabilities: available, WebRTCDirectCandidates: make([]v7WebRTCCandidate, len(v.WebRTCDirectCandidates))}
	for i, c := range v.WebRTCDirectCandidates {
		a, e := ma.NewMultiaddr(c.Address)
		if e != nil {
			return v7Profile{}, errors.New("WebRTC candidate multiaddress is invalid")
		}
		out.WebRTCDirectCandidates[i] = v7WebRTCCandidate{Address: bytes.Clone(a.Bytes()), Provenance: c.Provenance, IssuedAtUnixMillis: c.IssuedAtUnixMillis, TTLMillis: c.TTLMillis, OwnerNetworkGeneration: c.OwnerNetworkGeneration, DiagnosticLoopback: c.DiagnosticLoopback}
	}
	return out, nil
}
func v7DecodeProfile(v v7Profile) (ConnectivityProfileV61, error) {
	decodeCaps := func(values []uint8) ([]string, error) {
		caps := make([]string, len(values))
		for i, c := range values {
			s, e := v7CapabilityName(c)
			if e != nil {
				return nil, e
			}
			caps[i] = s
		}
		return caps, nil
	}
	caps, err := decodeCaps(v.Capabilities)
	if err != nil {
		return ConnectivityProfileV61{}, err
	}
	enabled, err := decodeCaps(v.EnabledCapabilities)
	if err != nil {
		return ConnectivityProfileV61{}, err
	}
	available, err := decodeCaps(v.AvailableCapabilities)
	if err != nil {
		return ConnectivityProfileV61{}, err
	}
	if len(v.TranscriptSHA256) != 32 {
		return ConnectivityProfileV61{}, errors.New("compact profile transcript digest has invalid size")
	}
	out := ConnectivityProfileV61{SchemaVersion: int(v.SchemaVersion), TranscriptSHA256: hex.EncodeToString(v.TranscriptSHA256), IssuedAtUnixMillis: v.IssuedAtUnixMillis, TTLMillis: v.TTLMillis, OwnerNetworkGeneration: v.OwnerNetworkGeneration, OwnerSocketGeneration: v.OwnerSocketGeneration, Capabilities: caps, EnabledCapabilities: enabled, AvailableCapabilities: available, WebRTCDirectCandidates: make([]WebRTCDirectCandidateV61, len(v.WebRTCDirectCandidates))}
	for i, c := range v.WebRTCDirectCandidates {
		a, e := ma.NewMultiaddrBytes(c.Address)
		if e != nil {
			return ConnectivityProfileV61{}, errors.New("compact WebRTC multiaddress is invalid")
		}
		out.WebRTCDirectCandidates[i] = WebRTCDirectCandidateV61{Address: a.String(), Provenance: c.Provenance, IssuedAtUnixMillis: c.IssuedAtUnixMillis, TTLMillis: c.TTLMillis, OwnerNetworkGeneration: c.OwnerNetworkGeneration, DiagnosticLoopback: c.DiagnosticLoopback}
	}
	return out, nil
}

func v7PeerBytes(value string) ([]byte, error) {
	id, err := peer.Decode(value)
	if err != nil {
		return nil, errors.New("v7 Peer ID is invalid")
	}
	return bytes.Clone([]byte(id)), nil
}
