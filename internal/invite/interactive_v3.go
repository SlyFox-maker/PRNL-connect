package invite

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"net/url"
	"strings"
	"time"

	libcrypto "github.com/libp2p/go-libp2p/core/crypto"
	"github.com/libp2p/go-libp2p/core/peer"
	ma "github.com/multiformats/go-multiaddr"
	"github.com/pornaul/pornaul/internal/netpolicy"
)

const (
	InteractiveSessionV3Schema      = 3
	InteractiveSessionV3ProtocolID  = "/pornaul/interactive-invite/3.0.0"
	InteractiveSessionV3URIPath     = "prnlconnect://session/v3/"
	InteractiveSessionV3MaxLifetime = 90 * time.Minute
	InteractiveSessionV3ActionLimit = 20 * time.Minute
	InteractiveSessionV3CheckWindow = 60 * time.Second
	InteractiveSessionV3ProofLimit  = 10 * time.Second
	InteractiveSessionV3MaxBytes    = 32 << 10
	InteractiveSessionV3MaxPayload  = 24 << 10
	InteractiveSessionV3ProofFrame  = 4 << 10
	InteractiveSessionV3MaxPeers    = 16
)

const (
	interactiveV3InviteDomain     = "PRNL CONNECT Interactive Invite v3\x00"
	interactiveV3AcceptDomain     = "PRNL CONNECT Interactive Accept v3\x00"
	interactiveV3UpdateDomain     = "PRNL CONNECT Interactive Candidate Update v3\x00"
	interactiveV3ProofReqDomain   = "PRNL CONNECT Interactive Session Proof Request v3\x00"
	interactiveV3ProofResDomain   = "PRNL CONNECT Interactive Session Proof Response v3\x00"
	interactiveV3TranscriptDomain = "PRNL CONNECT Interactive Invite v3 transcript\x00"
)

// InteractiveCandidateV3 carries address claims without calendar timestamps.
// ObservationID is a stable pseudorandom identifier for one source observation;
// it is not proof that the address is fresh or reachable.
type InteractiveCandidateV3 struct {
	ObservationID     string `json:"observation_id"`
	Multiaddr         string `json:"multiaddr"`
	Transport         string `json:"transport"`
	Family            string `json:"family"`
	Source            string `json:"source"`
	Claim             string `json:"claim"`
	NetworkGeneration uint64 `json:"network_generation"`
	SocketGeneration  uint64 `json:"socket_generation"`
	// FreshnessTTLMillis is carried only by the separately versioned v7
	// envelope. The json exclusion preserves every legacy signed transcript.
	FreshnessTTLMillis uint32 `json:"-"`
}

// InteractiveCandidateStateV3 is a signed, timestamp-free peer declaration.
// Receivers know only local receipt time, never the remote observation age.
type InteractiveCandidateStateV3 struct {
	PeerID            string                   `json:"peer_id"`
	NetworkID         string                   `json:"network_id"`
	AppVersion        string                   `json:"app_version"`
	Roles             []string                 `json:"roles"`
	Protocols         []string                 `json:"protocols"`
	Transports        []string                 `json:"transports"`
	Capabilities      []string                 `json:"capabilities"`
	ProxyProtocols    []string                 `json:"proxy_protocols"`
	Revision          uint64                   `json:"revision"`
	NetworkGeneration uint64                   `json:"network_generation"`
	Candidates        []InteractiveCandidateV3 `json:"candidates"`
	Diagnostic        bool                     `json:"diagnostic_local,omitempty"`
}

// InteractiveInviteV3 is an offline signed offer. It contains no expiry or
// issue time; receiving it alone never authorizes a dial.
type InteractiveInviteV3 struct {
	SchemaVersion      int                         `json:"schema"`
	MessageType        string                      `json:"type"`
	Protocol           string                      `json:"protocol"`
	SessionID          string                      `json:"session_id"`
	Initiator          string                      `json:"initiator_peer_id"`
	ExpectedResponder  string                      `json:"expected_responder_peer_id,omitempty"`
	InitiatorChallenge string                      `json:"initiator_challenge"`
	State              InteractiveCandidateStateV3 `json:"state"`
	PublicKey          []byte                      `json:"public_key"`
	Signature          []byte                      `json:"signature"`
}

type interactiveInviteV3Payload struct {
	SchemaVersion      int                         `json:"schema"`
	MessageType        string                      `json:"type"`
	Protocol           string                      `json:"protocol"`
	SessionID          string                      `json:"session_id"`
	Initiator          string                      `json:"initiator_peer_id"`
	ExpectedResponder  string                      `json:"expected_responder_peer_id,omitempty"`
	InitiatorChallenge string                      `json:"initiator_challenge"`
	State              InteractiveCandidateStateV3 `json:"state"`
	PublicKey          []byte                      `json:"public_key"`
}

func (v InteractiveInviteV3) payload() interactiveInviteV3Payload {
	return interactiveInviteV3Payload{v.SchemaVersion, v.MessageType, v.Protocol, v.SessionID, v.Initiator, v.ExpectedResponder, v.InitiatorChallenge, v.State, v.PublicKey}
}

// InteractiveAcceptV3 is the responder's explicit consent for the exact
// Invite transcript and its exact candidate set.
type InteractiveAcceptV3 struct {
	SchemaVersion       int                         `json:"schema"`
	MessageType         string                      `json:"type"`
	Protocol            string                      `json:"protocol"`
	SessionID           string                      `json:"session_id"`
	InviteDigest        string                      `json:"invite_sha256"`
	Initiator           string                      `json:"initiator_peer_id"`
	Responder           string                      `json:"responder_peer_id"`
	InitiatorChallenge  string                      `json:"initiator_challenge"`
	ResponderChallenge  string                      `json:"responder_challenge"`
	ConsentedCandidates string                      `json:"consented_candidate_set_sha256"`
	State               InteractiveCandidateStateV3 `json:"state"`
	Consent             bool                        `json:"consent"`
	PublicKey           []byte                      `json:"public_key"`
	Signature           []byte                      `json:"signature"`
}

type interactiveAcceptV3Payload struct {
	SchemaVersion       int                         `json:"schema"`
	MessageType         string                      `json:"type"`
	Protocol            string                      `json:"protocol"`
	SessionID           string                      `json:"session_id"`
	InviteDigest        string                      `json:"invite_sha256"`
	Initiator           string                      `json:"initiator_peer_id"`
	Responder           string                      `json:"responder_peer_id"`
	InitiatorChallenge  string                      `json:"initiator_challenge"`
	ResponderChallenge  string                      `json:"responder_challenge"`
	ConsentedCandidates string                      `json:"consented_candidate_set_sha256"`
	State               InteractiveCandidateStateV3 `json:"state"`
	Consent             bool                        `json:"consent"`
	PublicKey           []byte                      `json:"public_key"`
}

func (v InteractiveAcceptV3) payload() interactiveAcceptV3Payload {
	return interactiveAcceptV3Payload{v.SchemaVersion, v.MessageType, v.Protocol, v.SessionID, v.InviteDigest, v.Initiator, v.Responder, v.InitiatorChallenge, v.ResponderChallenge, v.ConsentedCandidates, v.State, v.Consent, v.PublicKey}
}

// InteractiveCandidateUpdateV3 replaces a participant's candidate claim in
// the active transcript. New addresses require explicit local dialing consent.
type InteractiveCandidateUpdateV3 struct {
	SchemaVersion  int                         `json:"schema"`
	MessageType    string                      `json:"type"`
	Protocol       string                      `json:"protocol"`
	SessionID      string                      `json:"session_id"`
	TranscriptHash string                      `json:"transcript_sha256"`
	Sender         string                      `json:"sender_peer_id"`
	Recipient      string                      `json:"recipient_peer_id"`
	Sequence       uint64                      `json:"sequence"`
	State          InteractiveCandidateStateV3 `json:"state"`
	PublicKey      []byte                      `json:"public_key"`
	Signature      []byte                      `json:"signature"`
}

type interactiveCandidateUpdateV3Payload struct {
	SchemaVersion  int                         `json:"schema"`
	MessageType    string                      `json:"type"`
	Protocol       string                      `json:"protocol"`
	SessionID      string                      `json:"session_id"`
	TranscriptHash string                      `json:"transcript_sha256"`
	Sender         string                      `json:"sender_peer_id"`
	Recipient      string                      `json:"recipient_peer_id"`
	Sequence       uint64                      `json:"sequence"`
	State          InteractiveCandidateStateV3 `json:"state"`
	PublicKey      []byte                      `json:"public_key"`
}

func (v InteractiveCandidateUpdateV3) payload() interactiveCandidateUpdateV3Payload {
	return interactiveCandidateUpdateV3Payload{v.SchemaVersion, v.MessageType, v.Protocol, v.SessionID, v.TranscriptHash, v.Sender, v.Recipient, v.Sequence, v.State, v.PublicKey}
}

// InteractiveSessionProofRequestV3 proves control of the requester identity
// on the already-authenticated stream bound to the active session transcript.
type InteractiveSessionProofRequestV3 struct {
	SchemaVersion      int    `json:"schema"`
	MessageType        string `json:"type"`
	Protocol           string `json:"protocol"`
	SessionID          string `json:"session_id"`
	TranscriptHash     string `json:"transcript_sha256"`
	Initiator          string `json:"initiator_peer_id"`
	Responder          string `json:"responder_peer_id"`
	InitiatorChallenge string `json:"initiator_challenge"`
	ResponderChallenge string `json:"responder_challenge"`
	Requester          string `json:"requester_peer_id"`
	Recipient          string `json:"recipient_peer_id"`
	Nonce              string `json:"proof_nonce"`
	PublicKey          []byte `json:"public_key"`
	Signature          []byte `json:"signature"`
}

type interactiveProofRequestV3Payload struct {
	SchemaVersion      int    `json:"schema"`
	MessageType        string `json:"type"`
	Protocol           string `json:"protocol"`
	SessionID          string `json:"session_id"`
	TranscriptHash     string `json:"transcript_sha256"`
	Initiator          string `json:"initiator_peer_id"`
	Responder          string `json:"responder_peer_id"`
	InitiatorChallenge string `json:"initiator_challenge"`
	ResponderChallenge string `json:"responder_challenge"`
	Requester          string `json:"requester_peer_id"`
	Recipient          string `json:"recipient_peer_id"`
	Nonce              string `json:"proof_nonce"`
	PublicKey          []byte `json:"public_key"`
}

func (v InteractiveSessionProofRequestV3) payload() interactiveProofRequestV3Payload {
	return interactiveProofRequestV3Payload{v.SchemaVersion, v.MessageType, v.Protocol, v.SessionID, v.TranscriptHash, v.Initiator, v.Responder, v.InitiatorChallenge, v.ResponderChallenge, v.Requester, v.Recipient, v.Nonce, v.PublicKey}
}

// InteractiveSessionProofResponseV3 echoes the exact one-use request nonce.
type InteractiveSessionProofResponseV3 struct {
	SchemaVersion      int    `json:"schema"`
	MessageType        string `json:"type"`
	Protocol           string `json:"protocol"`
	SessionID          string `json:"session_id"`
	TranscriptHash     string `json:"transcript_sha256"`
	Initiator          string `json:"initiator_peer_id"`
	Responder          string `json:"responder_peer_id"`
	InitiatorChallenge string `json:"initiator_challenge"`
	ResponderChallenge string `json:"responder_challenge"`
	Requester          string `json:"requester_peer_id"`
	ResponderPeer      string `json:"proof_responder_peer_id"`
	Nonce              string `json:"proof_nonce"`
	PublicKey          []byte `json:"public_key"`
	Signature          []byte `json:"signature"`
}

type interactiveProofResponseV3Payload struct {
	SchemaVersion      int    `json:"schema"`
	MessageType        string `json:"type"`
	Protocol           string `json:"protocol"`
	SessionID          string `json:"session_id"`
	TranscriptHash     string `json:"transcript_sha256"`
	Initiator          string `json:"initiator_peer_id"`
	Responder          string `json:"responder_peer_id"`
	InitiatorChallenge string `json:"initiator_challenge"`
	ResponderChallenge string `json:"responder_challenge"`
	Requester          string `json:"requester_peer_id"`
	ResponderPeer      string `json:"proof_responder_peer_id"`
	Nonce              string `json:"proof_nonce"`
	PublicKey          []byte `json:"public_key"`
}

func (v InteractiveSessionProofResponseV3) payload() interactiveProofResponseV3Payload {
	return interactiveProofResponseV3Payload{v.SchemaVersion, v.MessageType, v.Protocol, v.SessionID, v.TranscriptHash, v.Initiator, v.Responder, v.InitiatorChallenge, v.ResponderChallenge, v.Requester, v.ResponderPeer, v.Nonce, v.PublicKey}
}

func NewInteractiveInviteV3(key libcrypto.PrivKey, expectedResponder string, state InteractiveCandidateStateV3) (InteractiveInviteV3, error) {
	if key == nil {
		return InteractiveInviteV3{}, errors.New("identity key is required")
	}
	id, err := peer.IDFromPrivateKey(key)
	if err != nil {
		return InteractiveInviteV3{}, err
	}
	state.PeerID = id.String()
	if err := validateInteractiveCandidateStateV3(state, id, state.Diagnostic); err != nil {
		return InteractiveInviteV3{}, err
	}
	if expectedResponder != "" {
		if _, err := peer.Decode(expectedResponder); err != nil {
			return InteractiveInviteV3{}, errors.New("expected responder Peer ID is invalid")
		}
	}
	session, err := randomHex(16)
	if err != nil {
		return InteractiveInviteV3{}, err
	}
	challenge, err := randomHex(32)
	if err != nil {
		return InteractiveInviteV3{}, err
	}
	pub, err := libcrypto.MarshalPublicKey(key.GetPublic())
	if err != nil {
		return InteractiveInviteV3{}, err
	}
	v := InteractiveInviteV3{SchemaVersion: InteractiveSessionV3Schema, MessageType: "invite-v3", Protocol: InteractiveSessionV3ProtocolID, SessionID: session,
		Initiator: id.String(), ExpectedResponder: expectedResponder, InitiatorChallenge: challenge, State: state, PublicKey: pub}
	if err := signV3(key, interactiveV3InviteDomain, v.payload(), &v.Signature); err != nil {
		return InteractiveInviteV3{}, err
	}
	return v, VerifyInteractiveInviteV3(v)
}

func VerifyInteractiveInviteV3(v InteractiveInviteV3) error {
	if v.SchemaVersion != InteractiveSessionV3Schema || v.MessageType != "invite-v3" || v.Protocol != InteractiveSessionV3ProtocolID || !validHexSize(v.SessionID, 16) || !validHexSize(v.InitiatorChallenge, 32) {
		return errors.New("interactive Invite v3 envelope is invalid")
	}
	if v.ExpectedResponder != "" {
		if _, err := peer.Decode(v.ExpectedResponder); err != nil {
			return errors.New("expected responder Peer ID is invalid")
		}
	}
	if err := verifyV3(v.PublicKey, v.Signature, v.Initiator, interactiveV3InviteDomain, v.payload()); err != nil {
		return err
	}
	id, _ := peer.Decode(v.Initiator)
	return validateInteractiveCandidateStateV3(v.State, id, v.State.Diagnostic)
}

func NewInteractiveAcceptV3(key libcrypto.PrivKey, inviteValue InteractiveInviteV3, state InteractiveCandidateStateV3) (InteractiveAcceptV3, error) {
	if err := VerifyInteractiveInviteV3(inviteValue); err != nil {
		return InteractiveAcceptV3{}, err
	}
	if key == nil {
		return InteractiveAcceptV3{}, errors.New("identity key is required")
	}
	id, err := peer.IDFromPrivateKey(key)
	if err != nil {
		return InteractiveAcceptV3{}, err
	}
	if id.String() == inviteValue.Initiator {
		return InteractiveAcceptV3{}, errors.New("cannot accept an Invite created by this identity")
	}
	if inviteValue.ExpectedResponder != "" && inviteValue.ExpectedResponder != id.String() {
		return InteractiveAcceptV3{}, errors.New("Invite is pinned to a different responder Peer ID")
	}
	state.PeerID = id.String()
	if state.NetworkID != inviteValue.State.NetworkID {
		return InteractiveAcceptV3{}, errors.New("Invite and Accept network IDs differ")
	}
	if err := validateInteractiveCandidateStateV3(state, id, state.Diagnostic); err != nil {
		return InteractiveAcceptV3{}, err
	}
	inviteDigest, err := digestV3(inviteValue)
	if err != nil {
		return InteractiveAcceptV3{}, err
	}
	consentDigest, err := candidateSetDigestV3(inviteValue.State)
	if err != nil {
		return InteractiveAcceptV3{}, err
	}
	challenge, err := randomHex(32)
	if err != nil {
		return InteractiveAcceptV3{}, err
	}
	pub, err := libcrypto.MarshalPublicKey(key.GetPublic())
	if err != nil {
		return InteractiveAcceptV3{}, err
	}
	v := InteractiveAcceptV3{SchemaVersion: InteractiveSessionV3Schema, MessageType: "accept-v3", Protocol: InteractiveSessionV3ProtocolID, SessionID: inviteValue.SessionID,
		InviteDigest: inviteDigest, Initiator: inviteValue.Initiator, Responder: id.String(), InitiatorChallenge: inviteValue.InitiatorChallenge,
		ResponderChallenge: challenge, ConsentedCandidates: consentDigest, State: state, Consent: true, PublicKey: pub}
	if err := signV3(key, interactiveV3AcceptDomain, v.payload(), &v.Signature); err != nil {
		return InteractiveAcceptV3{}, err
	}
	return v, VerifyInteractiveAcceptV3(v, inviteValue)
}

func VerifyInteractiveAcceptV3(v InteractiveAcceptV3, inviteValue InteractiveInviteV3) error {
	if err := VerifyInteractiveInviteV3(inviteValue); err != nil {
		return err
	}
	if v.SchemaVersion != InteractiveSessionV3Schema || v.MessageType != "accept-v3" || v.Protocol != InteractiveSessionV3ProtocolID || v.SessionID != inviteValue.SessionID || !v.Consent ||
		v.Initiator != inviteValue.Initiator || v.InitiatorChallenge != inviteValue.InitiatorChallenge || !validHexSize(v.ResponderChallenge, 32) {
		return errors.New("interactive Accept v3 session binding or consent is invalid")
	}
	digest, err := digestV3(inviteValue)
	if err != nil || digest != v.InviteDigest {
		return errors.New("interactive Accept v3 does not bind the exact Invite")
	}
	consent, err := candidateSetDigestV3(inviteValue.State)
	if err != nil || consent != v.ConsentedCandidates {
		return errors.New("interactive Accept v3 consent does not bind the exact Invite candidate set")
	}
	if inviteValue.ExpectedResponder != "" && inviteValue.ExpectedResponder != v.Responder {
		return errors.New("Accept responder does not match the expected Peer ID")
	}
	id, err := peer.Decode(v.Responder)
	if err != nil {
		return errors.New("Accept responder Peer ID is invalid")
	}
	if err := validateInteractiveCandidateStateV3(v.State, id, v.State.Diagnostic); err != nil {
		return err
	}
	return verifyV3(v.PublicKey, v.Signature, v.Responder, interactiveV3AcceptDomain, v.payload())
}

func InteractiveTranscriptDigestV3(inviteValue InteractiveInviteV3, acceptValue InteractiveAcceptV3) (string, error) {
	if err := VerifyInteractiveAcceptV3(acceptValue, inviteValue); err != nil {
		return "", err
	}
	ib, err := CanonicalInteractiveInviteV3(inviteValue)
	if err != nil {
		return "", err
	}
	ab, err := CanonicalInteractiveAcceptV3(acceptValue)
	if err != nil {
		return "", err
	}
	h := sha256.New()
	_, _ = h.Write([]byte(interactiveV3TranscriptDomain))
	var size [4]byte
	binary.BigEndian.PutUint32(size[:], uint32(len(ib)))
	_, _ = h.Write(size[:])
	_, _ = h.Write(ib)
	binary.BigEndian.PutUint32(size[:], uint32(len(ab)))
	_, _ = h.Write(size[:])
	_, _ = h.Write(ab)
	return hex.EncodeToString(h.Sum(nil)), nil
}

func NewInteractiveCandidateUpdateV3(key libcrypto.PrivKey, inviteValue InteractiveInviteV3, acceptValue InteractiveAcceptV3, sequence uint64, state InteractiveCandidateStateV3) (InteractiveCandidateUpdateV3, error) {
	if sequence == 0 {
		return InteractiveCandidateUpdateV3{}, errors.New("candidate update sequence must be positive")
	}
	transcript, err := InteractiveTranscriptDigestV3(inviteValue, acceptValue)
	if err != nil {
		return InteractiveCandidateUpdateV3{}, err
	}
	if key == nil {
		return InteractiveCandidateUpdateV3{}, errors.New("identity key is required")
	}
	id, err := peer.IDFromPrivateKey(key)
	if err != nil {
		return InteractiveCandidateUpdateV3{}, err
	}
	if id.String() != state.PeerID {
		return InteractiveCandidateUpdateV3{}, errors.New("candidate update state does not belong to its signer")
	}
	if id.String() != inviteValue.Initiator && id.String() != acceptValue.Responder {
		return InteractiveCandidateUpdateV3{}, errors.New("candidate update signer is not a session participant")
	}
	if state.NetworkID != inviteValue.State.NetworkID {
		return InteractiveCandidateUpdateV3{}, errors.New("candidate update network ID differs from transcript")
	}
	if err := validateInteractiveCandidateStateV3(state, id, state.Diagnostic); err != nil {
		return InteractiveCandidateUpdateV3{}, err
	}
	recipient := inviteValue.Initiator
	if recipient == id.String() {
		recipient = acceptValue.Responder
	}
	pub, err := libcrypto.MarshalPublicKey(key.GetPublic())
	if err != nil {
		return InteractiveCandidateUpdateV3{}, err
	}
	v := InteractiveCandidateUpdateV3{SchemaVersion: InteractiveSessionV3Schema, MessageType: "candidate-update-v3", Protocol: InteractiveSessionV3ProtocolID, SessionID: inviteValue.SessionID,
		TranscriptHash: transcript, Sender: id.String(), Recipient: recipient, Sequence: sequence, State: state, PublicKey: pub}
	if err := signV3(key, interactiveV3UpdateDomain, v.payload(), &v.Signature); err != nil {
		return InteractiveCandidateUpdateV3{}, err
	}
	return v, nil
}

func VerifyInteractiveCandidateUpdateV3(v InteractiveCandidateUpdateV3, inviteValue InteractiveInviteV3, acceptValue InteractiveAcceptV3, local peer.ID, lastSequence uint64) error {
	transcript, err := InteractiveTranscriptDigestV3(inviteValue, acceptValue)
	if err != nil {
		return err
	}
	if v.SchemaVersion != InteractiveSessionV3Schema || v.MessageType != "candidate-update-v3" || v.Protocol != InteractiveSessionV3ProtocolID || v.SessionID != inviteValue.SessionID || v.TranscriptHash != transcript || v.Sequence <= lastSequence {
		return errors.New("candidate update v3 is stale or not bound to the active transcript")
	}
	if v.Recipient != local.String() || v.Sender == local.String() || v.State.PeerID != v.Sender {
		return errors.New("candidate update v3 sender or recipient binding is invalid")
	}
	id, err := peer.Decode(v.Sender)
	if err != nil {
		return errors.New("candidate update signer Peer ID is invalid")
	}
	if v.Sender != inviteValue.Initiator && v.Sender != acceptValue.Responder {
		return errors.New("candidate update signer is not a session participant")
	}
	if v.State.NetworkID != inviteValue.State.NetworkID {
		return errors.New("candidate update network ID differs from transcript")
	}
	if err := validateInteractiveCandidateStateV3(v.State, id, v.State.Diagnostic); err != nil {
		return err
	}
	return verifyV3(v.PublicKey, v.Signature, v.Sender, interactiveV3UpdateDomain, v.payload())
}

func NewInteractiveSessionProofRequestV3(key libcrypto.PrivKey, inviteValue InteractiveInviteV3, acceptValue InteractiveAcceptV3) (InteractiveSessionProofRequestV3, error) {
	transcript, err := InteractiveTranscriptDigestV3(inviteValue, acceptValue)
	if err != nil {
		return InteractiveSessionProofRequestV3{}, err
	}
	if key == nil {
		return InteractiveSessionProofRequestV3{}, errors.New("identity key is required")
	}
	id, err := peer.IDFromPrivateKey(key)
	if err != nil {
		return InteractiveSessionProofRequestV3{}, err
	}
	if id.String() != inviteValue.Initiator {
		return InteractiveSessionProofRequestV3{}, errors.New("only the Invite initiator may start the v3 proof exchange")
	}
	recipient := acceptValue.Responder
	nonce, err := randomHex(32)
	if err != nil {
		return InteractiveSessionProofRequestV3{}, err
	}
	pub, err := libcrypto.MarshalPublicKey(key.GetPublic())
	if err != nil {
		return InteractiveSessionProofRequestV3{}, err
	}
	v := InteractiveSessionProofRequestV3{SchemaVersion: InteractiveSessionV3Schema, MessageType: "session-proof-request-v3", Protocol: InteractiveSessionV3ProtocolID, SessionID: inviteValue.SessionID,
		TranscriptHash: transcript, Initiator: inviteValue.Initiator, Responder: acceptValue.Responder, InitiatorChallenge: inviteValue.InitiatorChallenge,
		ResponderChallenge: acceptValue.ResponderChallenge, Requester: id.String(), Recipient: recipient, Nonce: nonce, PublicKey: pub}
	if err := signV3(key, interactiveV3ProofReqDomain, v.payload(), &v.Signature); err != nil {
		return InteractiveSessionProofRequestV3{}, err
	}
	return v, nil
}

func VerifyInteractiveSessionProofRequestV3(v InteractiveSessionProofRequestV3, inviteValue InteractiveInviteV3, acceptValue InteractiveAcceptV3, remote peer.ID) error {
	transcript, err := InteractiveTranscriptDigestV3(inviteValue, acceptValue)
	if err != nil {
		return err
	}
	if v.SchemaVersion != InteractiveSessionV3Schema || v.MessageType != "session-proof-request-v3" || v.Protocol != InteractiveSessionV3ProtocolID || v.SessionID != inviteValue.SessionID || v.TranscriptHash != transcript ||
		v.Initiator != inviteValue.Initiator || v.Responder != acceptValue.Responder || v.InitiatorChallenge != inviteValue.InitiatorChallenge || v.ResponderChallenge != acceptValue.ResponderChallenge ||
		v.Requester != remote.String() || v.Requester != inviteValue.Initiator || v.Recipient != acceptValue.Responder || !validHexSize(v.Nonce, 32) {
		return errors.New("proof request is not bound to the authenticated active session")
	}
	id, err := peer.Decode(v.Requester)
	if err != nil {
		return errors.New("proof requester Peer ID is invalid")
	}
	if id != remote {
		return errors.New("proof requester does not match authenticated libp2p peer")
	}
	return verifyV3(v.PublicKey, v.Signature, v.Requester, interactiveV3ProofReqDomain, v.payload())
}

func NewInteractiveSessionProofResponseV3(key libcrypto.PrivKey, request InteractiveSessionProofRequestV3) (InteractiveSessionProofResponseV3, error) {
	if key == nil {
		return InteractiveSessionProofResponseV3{}, errors.New("identity key is required")
	}
	id, err := peer.IDFromPrivateKey(key)
	if err != nil {
		return InteractiveSessionProofResponseV3{}, err
	}
	if id.String() != request.Recipient {
		return InteractiveSessionProofResponseV3{}, errors.New("proof response identity does not match request recipient")
	}
	pub, err := libcrypto.MarshalPublicKey(key.GetPublic())
	if err != nil {
		return InteractiveSessionProofResponseV3{}, err
	}
	v := InteractiveSessionProofResponseV3{SchemaVersion: InteractiveSessionV3Schema, MessageType: "session-proof-response-v3", Protocol: InteractiveSessionV3ProtocolID, SessionID: request.SessionID,
		TranscriptHash: request.TranscriptHash, Initiator: request.Initiator, Responder: request.Responder, InitiatorChallenge: request.InitiatorChallenge,
		ResponderChallenge: request.ResponderChallenge, Requester: request.Requester, ResponderPeer: id.String(), Nonce: request.Nonce, PublicKey: pub}
	if err := signV3(key, interactiveV3ProofResDomain, v.payload(), &v.Signature); err != nil {
		return InteractiveSessionProofResponseV3{}, err
	}
	return v, nil
}

func VerifyInteractiveSessionProofResponseV3(v InteractiveSessionProofResponseV3, request InteractiveSessionProofRequestV3, remote peer.ID) error {
	if v.SchemaVersion != InteractiveSessionV3Schema || v.MessageType != "session-proof-response-v3" || v.Protocol != InteractiveSessionV3ProtocolID || v.SessionID != request.SessionID || v.TranscriptHash != request.TranscriptHash ||
		v.Initiator != request.Initiator || v.Responder != request.Responder || v.InitiatorChallenge != request.InitiatorChallenge || v.ResponderChallenge != request.ResponderChallenge ||
		v.Requester != request.Requester || v.Nonce != request.Nonce || v.ResponderPeer != request.Recipient || v.ResponderPeer != remote.String() {
		return errors.New("proof response does not match the outstanding one-use request")
	}
	return verifyV3(v.PublicKey, v.Signature, v.ResponderPeer, interactiveV3ProofResDomain, v.payload())
}

func FormatInteractiveInviteV3URI(v InteractiveInviteV3) (string, error) {
	if err := VerifyInteractiveInviteV3(v); err != nil {
		return "", err
	}
	return formatV3URI("invite", v)
}

// InteractiveInviteV3URIType identifies the existing v3 token kind without
// accepting its contents. Call the corresponding strict parser before use.
func InteractiveInviteV3URIType(raw string) string {
	if !strings.HasPrefix(raw, InteractiveSessionV3URIPath) {
		return ""
	}
	path := strings.TrimPrefix(raw, InteractiveSessionV3URIPath)
	kind, _, ok := strings.Cut(path, "/")
	if !ok {
		return ""
	}
	switch kind {
	case "invite", "accept", "candidate-update":
		return kind
	default:
		return ""
	}
}
func FormatInteractiveAcceptV3URI(v InteractiveAcceptV3, original InteractiveInviteV3) (string, error) {
	if err := VerifyInteractiveAcceptV3(v, original); err != nil {
		return "", err
	}
	return formatV3URI("accept", v)
}
func FormatInteractiveCandidateUpdateV3URI(v InteractiveCandidateUpdateV3) (string, error) {
	return formatV3URI("candidate-update", v)
}
func ParseInteractiveInviteV3URI(raw string) (InteractiveInviteV3, error) {
	var v InteractiveInviteV3
	if err := parseV3URI(raw, "invite", &v); err != nil {
		return v, err
	}
	return v, VerifyInteractiveInviteV3(v)
}
func ParseInteractiveAcceptV3URI(raw string) (InteractiveAcceptV3, error) {
	var v InteractiveAcceptV3
	if err := parseV3URI(raw, "accept", &v); err != nil {
		return v, err
	}
	return v, nil
}
func ParseInteractiveCandidateUpdateV3URI(raw string) (InteractiveCandidateUpdateV3, error) {
	var v InteractiveCandidateUpdateV3
	if err := parseV3URI(raw, "candidate-update", &v); err != nil {
		return v, err
	}
	return v, nil
}
func CanonicalInteractiveInviteV3(v InteractiveInviteV3) ([]byte, error) { return json.Marshal(v) }
func CanonicalInteractiveAcceptV3(v InteractiveAcceptV3) ([]byte, error) { return json.Marshal(v) }

func MarshalInteractiveProofRequestV3(v InteractiveSessionProofRequestV3) ([]byte, error) {
	return canonicalBounded(v, InteractiveSessionV3ProofFrame)
}
func MarshalInteractiveProofResponseV3(v InteractiveSessionProofResponseV3) ([]byte, error) {
	return canonicalBounded(v, InteractiveSessionV3ProofFrame)
}
func ParseInteractiveProofRequestV3(raw []byte) (InteractiveSessionProofRequestV3, error) {
	var v InteractiveSessionProofRequestV3
	err := parseCanonical(raw, InteractiveSessionV3ProofFrame, &v)
	return v, err
}
func ParseInteractiveProofResponseV3(raw []byte) (InteractiveSessionProofResponseV3, error) {
	var v InteractiveSessionProofResponseV3
	err := parseCanonical(raw, InteractiveSessionV3ProofFrame, &v)
	return v, err
}
func MarshalInteractiveCandidateUpdateV3(v InteractiveCandidateUpdateV3) ([]byte, error) {
	return canonicalBounded(v, InteractiveSessionV3MaxPayload)
}
func ParseInteractiveCandidateUpdateV3(raw []byte) (InteractiveCandidateUpdateV3, error) {
	var v InteractiveCandidateUpdateV3
	err := parseCanonical(raw, InteractiveSessionV3MaxPayload, &v)
	return v, err
}

func formatV3URI(kind string, value any) (string, error) {
	body, err := json.Marshal(value)
	if err != nil {
		return "", err
	}
	if len(body) > InteractiveSessionV3MaxPayload {
		return "", errors.New("interactive v3 envelope exceeds decoded payload limit")
	}
	raw := InteractiveSessionV3URIPath + kind + "/" + base64.RawURLEncoding.EncodeToString(body)
	if len(raw) > InteractiveSessionV3MaxBytes {
		return "", errors.New("interactive v3 URI exceeds portable size limit")
	}
	return raw, nil
}
func parseV3URI(raw, kind string, target any) error {
	if len(raw) == 0 || len(raw) > InteractiveSessionV3MaxBytes || strings.TrimSpace(raw) != raw {
		return errors.New("interactive v3 URI is empty, oversized, or padded with whitespace")
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "prnlconnect" || u.Host != "session" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.RawPath != "" {
		return errors.New("expected a canonical prnlconnect://session/v3 message URI")
	}
	path := strings.TrimPrefix(u.Path, "/v3/")
	prefix := kind + "/"
	if !strings.HasPrefix(path, prefix) || strings.Contains(strings.TrimPrefix(path, prefix), "/") {
		return errors.New("interactive v3 message type does not match its URI")
	}
	encoded := strings.TrimPrefix(path, prefix)
	body, err := base64.RawURLEncoding.Strict().DecodeString(encoded)
	if err != nil || len(body) == 0 || len(body) > InteractiveSessionV3MaxPayload {
		return errors.New("interactive v3 decoded payload is malformed or oversized")
	}
	if base64.RawURLEncoding.EncodeToString(body) != encoded {
		return errors.New("interactive v3 URI payload encoding is not canonical")
	}
	return parseCanonical(body, InteractiveSessionV3MaxPayload, target)
}
func canonicalBounded(v any, limit int) ([]byte, error) {
	body, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	if len(body) > limit {
		return nil, errors.New("interactive v3 message exceeds size limit")
	}
	return body, nil
}
func parseCanonical(raw []byte, limit int, target any) error {
	if len(raw) == 0 || len(raw) > limit {
		return errors.New("interactive v3 message is empty or oversized")
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return fmt.Errorf("decode interactive v3 message: %w", err)
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return errors.New("interactive v3 message contains trailing data")
	}
	canonical, err := json.Marshal(target)
	if err != nil || !bytes.Equal(canonical, raw) {
		return errors.New("interactive v3 JSON is not canonical")
	}
	return nil
}
func signV3(key libcrypto.PrivKey, domain string, payload any, destination *[]byte) error {
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	*destination, err = key.Sign(append([]byte(domain), body...))
	if err != nil {
		return fmt.Errorf("sign interactive v3 message: %w", err)
	}
	return nil
}
func verifyV3(publicBytes, signature []byte, expected, domain string, payload any) error {
	if len(publicBytes) == 0 || len(publicBytes) > 512 || len(signature) == 0 || len(signature) > 512 {
		return errors.New("interactive v3 key or signature size is invalid")
	}
	pub, err := libcrypto.UnmarshalPublicKey(publicBytes)
	if err != nil {
		return errors.New("interactive v3 public key encoding is invalid")
	}
	id, err := peer.IDFromPublicKey(pub)
	if err != nil || id.String() != expected {
		return errors.New("interactive v3 public key does not match declared Peer ID")
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	ok, err := pub.Verify(append([]byte(domain), body...), signature)
	if err != nil || !ok {
		return errors.New("interactive v3 signature is invalid")
	}
	return nil
}
func digestV3(value any) (string, error) {
	body, err := json.Marshal(value)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(body)
	return hex.EncodeToString(sum[:]), nil
}
func candidateSetDigestV3(state InteractiveCandidateStateV3) (string, error) {
	body, err := json.Marshal(state.Candidates)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(body)
	return hex.EncodeToString(sum[:]), nil
}
func randomHex(size int) (string, error) {
	raw := make([]byte, size)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	return hex.EncodeToString(raw), nil
}
func validHexSize(value string, size int) bool {
	if len(value) != size*2 || strings.ToLower(value) != value {
		return false
	}
	raw, err := hex.DecodeString(value)
	return err == nil && len(raw) == size
}

func validateInteractiveCandidateStateV3(state InteractiveCandidateStateV3, owner peer.ID, diagnosticAllowed bool) error {
	if owner == "" || state.PeerID != owner.String() || state.NetworkID != InteractiveNetworkID || len(state.AppVersion) > 64 {
		return errors.New("interactive v3 candidate state identity, network, or version is invalid")
	}
	if state.Roles == nil || state.Protocols == nil || state.Transports == nil || state.Capabilities == nil || state.ProxyProtocols == nil || state.Candidates == nil {
		return errors.New("interactive v3 arrays must use canonical JSON arrays, not null")
	}
	for _, values := range [][]string{state.Roles, state.Protocols, state.Transports, state.Capabilities, state.ProxyProtocols} {
		if len(values) > 32 {
			return errors.New("interactive v3 state list exceeds limit")
		}
		for i, value := range values {
			if value == "" || len(value) > 128 || (i > 0 && values[i-1] >= value) {
				return errors.New("interactive v3 state lists must be bounded, unique, and sorted")
			}
		}
	}
	if len(state.Candidates) > InteractiveSessionV3MaxPeers {
		return errors.New("interactive v3 candidate limit exceeded")
	}
	if len(state.Candidates) > 0 && state.NetworkGeneration == 0 {
		return errors.New("interactive v3 candidate state requires a network generation")
	}
	seen := make(map[string]struct{}, len(state.Candidates))
	for i, candidate := range state.Candidates {
		if !validHexSize(candidate.ObservationID, 16) || len(candidate.Multiaddr) == 0 || len(candidate.Multiaddr) > 1024 || strings.TrimSpace(candidate.Multiaddr) != candidate.Multiaddr ||
			(i > 0 && state.Candidates[i-1].ObservationID >= candidate.ObservationID) {
			return errors.New("interactive v3 candidates must have bounded addresses and sorted unique observation IDs")
		}
		if _, exists := seen[candidate.ObservationID]; exists {
			return errors.New("interactive v3 candidate observation ID is duplicated")
		}
		seen[candidate.ObservationID] = struct{}{}
		if candidate.NetworkGeneration == 0 || candidate.NetworkGeneration != state.NetworkGeneration {
			return errors.New("interactive v3 candidate network generation does not match its state")
		}
		address, err := ma.NewMultiaddr(candidate.Multiaddr)
		if err != nil {
			return errors.New("interactive v3 candidate multiaddress is invalid")
		}
		info, err := peer.AddrInfoFromP2pAddr(address)
		if err != nil || info.ID != owner || len(info.Addrs) != 1 {
			return errors.New("interactive v3 candidate must bind exactly to its owner's Peer ID")
		}
		base := info.Addrs[0]
		if candidate.Source == "diagnostic" {
			if !diagnosticAllowed || !state.Diagnostic || candidate.Claim != "diagnostic-loopback" {
				return errors.New("interactive v3 diagnostic candidate is not permitted")
			}
			ip, ok := v3LiteralIP(base)
			if !ok || !ip.IsLoopback() {
				return errors.New("interactive v3 diagnostic candidates must be loopback")
			}
		} else if candidate.Transport == "relay-v2" {
			if candidate.Source != "relay-reservation" || candidate.Claim != "active-relay-unverified" || !v3PublicRelayAddress(address, owner) {
				return errors.New("interactive v3 relay candidate is not a valid public reservation hint")
			}
		} else {
			ip, ok := v3LiteralIP(base)
			if !ok || candidate.Family != v3Family(ip) || !netpolicy.IsPublicMultiaddr(base) {
				return errors.New("interactive v3 direct candidate is not a public literal endpoint")
			}
			_, tcpErr := base.ValueForProtocol(ma.P_TCP)
			_, udpErr := base.ValueForProtocol(ma.P_UDP)
			_, quicErr := base.ValueForProtocol(ma.P_QUIC_V1)
			switch candidate.Transport {
			case "tcp":
				if tcpErr != nil || udpErr == nil || quicErr == nil {
					return errors.New("interactive v3 TCP candidate transport is inconsistent")
				}
			case "quic-v1":
				if quicErr != nil || udpErr != nil || tcpErr == nil {
					return errors.New("interactive v3 QUIC candidate transport is inconsistent")
				}
			default:
				return errors.New("interactive v3 direct candidate transport is unsupported")
			}
			port, err := base.ValueForProtocol(ma.P_TCP)
			if candidate.Transport == "quic-v1" {
				port, err = base.ValueForProtocol(ma.P_UDP)
			}
			if err != nil || port == "0" {
				return errors.New("interactive v3 candidate port is invalid")
			}
			wantClaim := map[string]string{"listener": "observed-unverified", "autonat": "confirmed-for-address", "identify": "observed-unverified", "peer-assisted": "observed-unverified", "distributed-stun": "observed-unverified", "external-stun": "observed-unverified", "port-mapping": "mapped-unverified", "authenticated-history": "historical-authenticated"}[candidate.Source]
			if wantClaim == "" || candidate.Claim != wantClaim {
				return errors.New("interactive v3 candidate provenance and claim are inconsistent")
			}
		}
		if candidate.Transport == "relay-v2" && candidate.Family != "ipv4" && candidate.Family != "ipv6" {
			return errors.New("interactive v3 relay candidate family is invalid")
		}
	}
	return nil
}
func v3LiteralIP(address ma.Multiaddr) (netip.Addr, bool) {
	if raw, err := address.ValueForProtocol(ma.P_IP4); err == nil {
		ip, e := netip.ParseAddr(raw)
		return ip, e == nil && ip.Is4()
	}
	if raw, err := address.ValueForProtocol(ma.P_IP6); err == nil {
		ip, e := netip.ParseAddr(raw)
		return ip, e == nil && ip.Is6() && !ip.Is4In6()
	}
	return netip.Addr{}, false
}
func v3Family(ip netip.Addr) string {
	if ip.Is4() {
		return "ipv4"
	}
	return "ipv6"
}
func v3PublicRelayAddress(address ma.Multiaddr, owner peer.ID) bool {
	components := ma.Split(address)
	var ids []string
	circuit := -1
	lastID := -1
	for i, component := range components {
		if component.Protocol().Code == ma.P_CIRCUIT {
			if circuit >= 0 {
				return false
			}
			circuit = i
		}
		if component.Protocol().Code == ma.P_P2P {
			ids = append(ids, component.Value())
			lastID = i
		}
	}
	if len(ids) != 2 || ids[1] != owner.String() || circuit <= 0 || lastID != circuit+1 || lastID != len(components)-1 {
		return false
	}
	before := strings.SplitN(address.String(), "/p2p-circuit", 2)[0]
	relayPeer := strings.LastIndex(before, "/p2p/")
	if relayPeer < 0 {
		return false
	}
	relayBase, err := ma.NewMultiaddr(before[:relayPeer])
	if err != nil || !netpolicy.IsPublicMultiaddr(relayBase) {
		return false
	}
	_, tcpErr := relayBase.ValueForProtocol(ma.P_TCP)
	_, udpErr := relayBase.ValueForProtocol(ma.P_UDP)
	_, quicErr := relayBase.ValueForProtocol(ma.P_QUIC_V1)
	return tcpErr == nil && udpErr != nil && quicErr != nil || tcpErr != nil && udpErr == nil && quicErr == nil
}
