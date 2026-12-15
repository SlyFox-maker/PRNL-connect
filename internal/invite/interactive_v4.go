package invite

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	libcrypto "github.com/libp2p/go-libp2p/core/crypto"
	"github.com/libp2p/go-libp2p/core/peer"
	ma "github.com/multiformats/go-multiaddr"
	"github.com/pornaul/pornaul/internal/netpolicy"
)

const (
	InteractiveSessionV4Schema             = 4
	InteractiveSessionV4ProtocolID         = "/pornaul/interactive-invite/4.0.0"
	InteractiveSessionV4URIPath            = "prnlconnect://session/v4/"
	InteractiveSessionV4MaxBytes           = InteractiveSessionV3MaxBytes
	InteractiveSessionV4MaxPayload         = InteractiveSessionV3MaxPayload
	InteractiveSessionV4MaxLifetime        = 90 * time.Minute
	InteractiveSessionV4ActionLimit        = 20 * time.Minute
	InteractiveSessionV4CheckWindow        = 60 * time.Second
	InteractiveSessionV4ProofLimit         = 10 * time.Second
	InteractiveSessionV4ProofFrame         = 4 << 10
	InteractiveSessionV4MaxCoordinators    = 3
	InteractiveSessionV4MaxCoordCandidates = 12
)

const (
	interactiveV4InviteDomain      = "PRNL CONNECT Interactive Invite v4\x00"
	interactiveV4AcceptDomain      = "PRNL CONNECT Interactive Accept v4\x00"
	interactiveV4CoordinatorDomain = "PRNL CONNECT Interactive Coordinator Entry v4\x00"
	interactiveV4ProofReqDomain    = "PRNL CONNECT Interactive Session Proof Request v4\x00"
	interactiveV4ProofResDomain    = "PRNL CONNECT Interactive Session Proof Response v4\x00"
	interactiveV4TranscriptDomain  = "PRNL CONNECT Interactive Invite v4 transcript\x00"
)

// InteractiveCoordinatorEntryV4 is an opt-in coordinator's signed, session-
// scoped endpoint permit. It identifies no Invite recipient and is not itself
// authorization to disclose target candidates or coordinate a dial.
type InteractiveCoordinatorEntryV4 struct {
	Protocol          string                   `json:"protocol"`
	SessionID         string                   `json:"session_id"`
	Inviter           string                   `json:"inviter_peer_id"`
	Coordinator       string                   `json:"coordinator_peer_id"`
	PermitID          string                   `json:"permit_id"`
	Challenge         string                   `json:"challenge"`
	TTLMillis         uint32                   `json:"ttl_ms"`
	NetworkGeneration uint64                   `json:"network_generation"`
	Capabilities      []string                 `json:"capabilities"`
	Candidates        []InteractiveCandidateV3 `json:"candidates"`
	PublicKey         []byte                   `json:"public_key"`
	Signature         []byte                   `json:"signature"`
	// FreshnessV7 is a separately signed, additive v7 extension. It is excluded
	// from the v4 JSON transcript and has no effect on legacy v4 semantics.
	FreshnessV7 *InteractiveCoordinatorFreshnessV7 `json:"-"`
}

type interactiveCoordinatorEntryV4Payload struct {
	Protocol          string                   `json:"protocol"`
	SessionID         string                   `json:"session_id"`
	Inviter           string                   `json:"inviter_peer_id"`
	Coordinator       string                   `json:"coordinator_peer_id"`
	PermitID          string                   `json:"permit_id"`
	Challenge         string                   `json:"challenge"`
	TTLMillis         uint32                   `json:"ttl_ms"`
	NetworkGeneration uint64                   `json:"network_generation"`
	Capabilities      []string                 `json:"capabilities"`
	Candidates        []InteractiveCandidateV3 `json:"candidates"`
	PublicKey         []byte                   `json:"public_key"`
}

func (v InteractiveCoordinatorEntryV4) payload() interactiveCoordinatorEntryV4Payload {
	return interactiveCoordinatorEntryV4Payload{v.Protocol, v.SessionID, v.Inviter, v.Coordinator, v.PermitID, v.Challenge, v.TTLMillis, v.NetworkGeneration, v.Capabilities, v.Candidates, v.PublicKey}
}

// InteractiveInviteV4 is an unpinned signed invitation. Its recipient is
// identified only by the later signed Accept and inviter confirmation.
type InteractiveInviteV4 struct {
	SchemaVersion      int                             `json:"schema"`
	MessageType        string                          `json:"type"`
	Protocol           string                          `json:"protocol"`
	SessionID          string                          `json:"session_id"`
	Initiator          string                          `json:"initiator_peer_id"`
	InitiatorChallenge string                          `json:"initiator_challenge"`
	State              InteractiveCandidateStateV3     `json:"state"`
	Coordinators       []InteractiveCoordinatorEntryV4 `json:"coordinators"`
	PublicKey          []byte                          `json:"public_key"`
	Signature          []byte                          `json:"signature"`
}

type interactiveInviteV4Payload struct {
	SchemaVersion      int                             `json:"schema"`
	MessageType        string                          `json:"type"`
	Protocol           string                          `json:"protocol"`
	SessionID          string                          `json:"session_id"`
	Initiator          string                          `json:"initiator_peer_id"`
	InitiatorChallenge string                          `json:"initiator_challenge"`
	State              InteractiveCandidateStateV3     `json:"state"`
	Coordinators       []InteractiveCoordinatorEntryV4 `json:"coordinators"`
	PublicKey          []byte                          `json:"public_key"`
}

func (v InteractiveInviteV4) payload() interactiveInviteV4Payload {
	return interactiveInviteV4Payload{v.SchemaVersion, v.MessageType, v.Protocol, v.SessionID, v.Initiator, v.InitiatorChallenge, v.State, v.Coordinators, v.PublicKey}
}

// InteractiveAcceptV4 is the recipient's explicit signed consent. It binds
// the full unpinned Invite, recipient identity, and exact coordinator list.
type InteractiveAcceptV4 struct {
	SchemaVersion         int                         `json:"schema"`
	MessageType           string                      `json:"type"`
	Protocol              string                      `json:"protocol"`
	SessionID             string                      `json:"session_id"`
	InviteDigest          string                      `json:"invite_sha256"`
	Initiator             string                      `json:"initiator_peer_id"`
	Responder             string                      `json:"responder_peer_id"`
	InitiatorChallenge    string                      `json:"initiator_challenge"`
	ResponderChallenge    string                      `json:"responder_challenge"`
	ConsentedCandidates   string                      `json:"consented_candidate_set_sha256"`
	ConsentedCoordinators string                      `json:"consented_coordinator_set_sha256"`
	State                 InteractiveCandidateStateV3 `json:"state"`
	Consent               bool                        `json:"consent"`
	PublicKey             []byte                      `json:"public_key"`
	Signature             []byte                      `json:"signature"`
}

type interactiveAcceptV4Payload struct {
	SchemaVersion         int                         `json:"schema"`
	MessageType           string                      `json:"type"`
	Protocol              string                      `json:"protocol"`
	SessionID             string                      `json:"session_id"`
	InviteDigest          string                      `json:"invite_sha256"`
	Initiator             string                      `json:"initiator_peer_id"`
	Responder             string                      `json:"responder_peer_id"`
	InitiatorChallenge    string                      `json:"initiator_challenge"`
	ResponderChallenge    string                      `json:"responder_challenge"`
	ConsentedCandidates   string                      `json:"consented_candidate_set_sha256"`
	ConsentedCoordinators string                      `json:"consented_coordinator_set_sha256"`
	State                 InteractiveCandidateStateV3 `json:"state"`
	Consent               bool                        `json:"consent"`
	PublicKey             []byte                      `json:"public_key"`
}

func (v InteractiveAcceptV4) payload() interactiveAcceptV4Payload {
	return interactiveAcceptV4Payload{v.SchemaVersion, v.MessageType, v.Protocol, v.SessionID, v.InviteDigest, v.Initiator, v.Responder, v.InitiatorChallenge, v.ResponderChallenge, v.ConsentedCandidates, v.ConsentedCoordinators, v.State, v.Consent, v.PublicKey}
}

type InteractiveSessionProofRequestV4 struct {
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

type interactiveProofRequestV4Payload struct {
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

func (v InteractiveSessionProofRequestV4) payload() interactiveProofRequestV4Payload {
	return interactiveProofRequestV4Payload{v.SchemaVersion, v.MessageType, v.Protocol, v.SessionID, v.TranscriptHash, v.Initiator, v.Responder, v.InitiatorChallenge, v.ResponderChallenge, v.Requester, v.Recipient, v.Nonce, v.PublicKey}
}

type InteractiveSessionProofResponseV4 struct {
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

type interactiveProofResponseV4Payload struct {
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

func (v InteractiveSessionProofResponseV4) payload() interactiveProofResponseV4Payload {
	return interactiveProofResponseV4Payload{v.SchemaVersion, v.MessageType, v.Protocol, v.SessionID, v.TranscriptHash, v.Initiator, v.Responder, v.InitiatorChallenge, v.ResponderChallenge, v.Requester, v.ResponderPeer, v.Nonce, v.PublicKey}
}

func NewInteractiveCoordinatorEntryV4(key libcrypto.PrivKey, inviter string, sessionID, permitID, challenge string, ttl time.Duration, generation uint64, capabilities []string, candidates []InteractiveCandidateV3) (InteractiveCoordinatorEntryV4, error) {
	if key == nil {
		return InteractiveCoordinatorEntryV4{}, errors.New("coordinator identity key is required")
	}
	if ttl <= 0 || ttl > InteractiveSessionV4MaxLifetime {
		return InteractiveCoordinatorEntryV4{}, errors.New("interactive v4 coordinator entry TTL is outside supported limits")
	}
	inviterID, err := peer.Decode(inviter)
	if err != nil {
		return InteractiveCoordinatorEntryV4{}, errors.New("inviter Peer ID is invalid")
	}
	coordinator, err := peer.IDFromPrivateKey(key)
	if err != nil {
		return InteractiveCoordinatorEntryV4{}, err
	}
	publicKey, err := libcrypto.MarshalPublicKey(key.GetPublic())
	if err != nil {
		return InteractiveCoordinatorEntryV4{}, err
	}
	entry := InteractiveCoordinatorEntryV4{Protocol: InteractiveSessionV4ProtocolID, SessionID: sessionID, Inviter: inviter, Coordinator: coordinator.String(), PermitID: permitID, Challenge: challenge, TTLMillis: uint32(ttl / time.Millisecond), NetworkGeneration: generation, Capabilities: capabilities, Candidates: candidates, PublicKey: publicKey}
	if err := signInteractiveV4(key, interactiveV4CoordinatorDomain, entry.payload(), &entry.Signature); err != nil {
		return InteractiveCoordinatorEntryV4{}, err
	}
	return entry, VerifyInteractiveCoordinatorEntryV4(entry, coordinator, inviterID, sessionID)
}

func VerifyInteractiveCoordinatorEntryV4(entry InteractiveCoordinatorEntryV4, coordinator, inviter peer.ID, sessionID string) error {
	switch {
	case coordinator == "" || inviter == "" || coordinator == inviter:
		return errors.New("interactive v4 coordinator or inviter identity is invalid")
	case entry.Protocol != InteractiveSessionV4ProtocolID:
		return errors.New("interactive v4 coordinator protocol is invalid")
	case entry.SessionID != sessionID:
		return errors.New("interactive v4 coordinator entry session binding is invalid")
	case entry.Inviter != inviter.String():
		return errors.New("interactive v4 coordinator entry inviter binding is invalid")
	case entry.Coordinator != coordinator.String():
		return errors.New("interactive v4 coordinator entry coordinator binding is invalid")
	case !validHexSize(entry.PermitID, 16) || !validHexSize(entry.Challenge, 32):
		return errors.New("interactive v4 coordinator permit or challenge is invalid")
	case entry.TTLMillis == 0 || time.Duration(entry.TTLMillis)*time.Millisecond > InteractiveSessionV4MaxLifetime:
		return errors.New("interactive v4 coordinator entry TTL is invalid")
	case entry.NetworkGeneration == 0:
		return errors.New("interactive v4 coordinator network generation is invalid")
	case len(entry.Capabilities) == 0 || len(entry.Capabilities) > 8:
		return errors.New("interactive v4 coordinator capability list is invalid")
	case len(entry.Candidates) == 0 || len(entry.Candidates) > InteractiveSessionV4MaxCoordCandidates:
		return errors.New("interactive v4 coordinator candidate count is invalid")
	}
	if !sortedUniqueStrings(entry.Capabilities) || !containsString(entry.Capabilities, "connection-coordination-v2") {
		return errors.New("interactive v4 coordinator capability is missing or noncanonical")
	}
	state := InteractiveCandidateStateV3{PeerID: coordinator.String(), NetworkID: InteractiveNetworkID, AppVersion: "", Roles: []string{}, Protocols: []string{}, Transports: []string{}, Capabilities: []string{}, ProxyProtocols: []string{}, NetworkGeneration: entry.NetworkGeneration, Candidates: entry.Candidates}
	if err := validateInteractiveCoordinatorCandidatesV4(state, coordinator); err != nil {
		return fmt.Errorf("interactive v4 coordinator candidates are invalid: %w", err)
	}
	return verifyInteractiveV4(entry.PublicKey, entry.Signature, coordinator.String(), interactiveV4CoordinatorDomain, entry.payload())
}

// validateInteractiveCoordinatorCandidatesV4 permits a WSS endpoint only as
// a signed v4 coordinator underlay. Target candidate states and Invite v3 keep
// their existing QUIC/TCP/Relay-only policy.
func validateInteractiveCoordinatorCandidatesV4(state InteractiveCandidateStateV3, owner peer.ID) error {
	if len(state.Candidates) == 0 || len(state.Candidates) > InteractiveSessionV4MaxCoordCandidates {
		return errors.New("interactive v4 coordinator candidate count is invalid")
	}
	ordinary := state
	ordinary.Candidates = make([]InteractiveCandidateV3, 0, len(state.Candidates))
	seen := make(map[string]struct{}, len(state.Candidates))
	previous := ""
	for _, candidate := range state.Candidates {
		if !validHexSize(candidate.ObservationID, 16) || candidate.ObservationID <= previous {
			return errors.New("interactive v4 coordinator candidates must have sorted unique observation IDs")
		}
		previous = candidate.ObservationID
		if _, exists := seen[candidate.ObservationID]; exists {
			return errors.New("interactive v4 coordinator candidate observation ID is duplicated")
		}
		seen[candidate.ObservationID] = struct{}{}
		if candidate.Transport != "wss" {
			ordinary.Candidates = append(ordinary.Candidates, candidate)
			continue
		}
		if candidate.NetworkGeneration == 0 || candidate.NetworkGeneration != state.NetworkGeneration ||
			candidate.Source != "listener" || candidate.Claim != "observed-unverified" ||
			len(candidate.Multiaddr) == 0 || len(candidate.Multiaddr) > 1024 || strings.TrimSpace(candidate.Multiaddr) != candidate.Multiaddr {
			return errors.New("interactive v4 WSS coordinator candidate provenance or generation is invalid")
		}
		address, err := ma.NewMultiaddr(candidate.Multiaddr)
		if err != nil {
			return errors.New("interactive v4 WSS coordinator candidate address is invalid")
		}
		info, err := peer.AddrInfoFromP2pAddr(address)
		if err != nil || info.ID != owner || len(info.Addrs) != 1 {
			return errors.New("interactive v4 WSS coordinator candidate must bind to its signing Peer ID")
		}
		base := info.Addrs[0]
		ip, ok := v3LiteralIP(base)
		if !ok || candidate.Family != v3Family(ip) || !netpolicy.IsPublicMultiaddr(base) {
			return errors.New("interactive v4 WSS coordinator candidate must use a public literal endpoint")
		}
		_, tcpErr := base.ValueForProtocol(ma.P_TCP)
		_, tlsErr := base.ValueForProtocol(ma.P_TLS)
		_, wsErr := base.ValueForProtocol(ma.P_WS)
		sni, sniErr := base.ValueForProtocol(ma.P_SNI)
		if tcpErr != nil || tlsErr != nil || wsErr != nil || sniErr != nil || strings.TrimSpace(sni) == "" {
			return errors.New("interactive v4 WSS coordinator candidate requires TCP, TLS, SNI, and WebSocket")
		}
		port, err := base.ValueForProtocol(ma.P_TCP)
		if err != nil || port == "0" {
			return errors.New("interactive v4 WSS coordinator candidate port is invalid")
		}
		if _, err := base.ValueForProtocol(ma.P_CIRCUIT); err == nil {
			return errors.New("interactive v4 WSS coordinator candidate cannot contain a Relay circuit")
		}
	}
	return validateInteractiveCandidateStateV3(ordinary, owner, false)
}

// NewInteractiveInviteV4Session creates the identifiers needed to request
// coordinator entries before the final Invite is signed.
func NewInteractiveInviteV4Session() (sessionID, challenge string, err error) {
	sessionID, err = randomHex(16)
	if err != nil {
		return "", "", err
	}
	challenge, err = randomHex(32)
	if err != nil {
		return "", "", err
	}
	return sessionID, challenge, nil
}

// NewInteractiveInviteV4 creates the unpinned Invite after callers have
// fetched coordinator entries bound to this generated session ID.
func NewInteractiveInviteV4(key libcrypto.PrivKey, sessionID, challenge string, state InteractiveCandidateStateV3, coordinators []InteractiveCoordinatorEntryV4) (InteractiveInviteV4, error) {
	if key == nil {
		return InteractiveInviteV4{}, errors.New("identity key is required")
	}
	id, err := peer.IDFromPrivateKey(key)
	if err != nil {
		return InteractiveInviteV4{}, err
	}
	state.PeerID = id.String()
	if err := validateInteractiveCandidateStateV3(state, id, state.Diagnostic); err != nil {
		return InteractiveInviteV4{}, err
	}
	if coordinators == nil {
		coordinators = []InteractiveCoordinatorEntryV4{}
	}
	publicKey, err := libcrypto.MarshalPublicKey(key.GetPublic())
	if err != nil {
		return InteractiveInviteV4{}, err
	}
	value := InteractiveInviteV4{SchemaVersion: InteractiveSessionV4Schema, MessageType: "invite-v4", Protocol: InteractiveSessionV4ProtocolID, SessionID: sessionID, Initiator: id.String(), InitiatorChallenge: challenge, State: state, Coordinators: coordinators, PublicKey: publicKey}
	if err := signInteractiveV4(key, interactiveV4InviteDomain, value.payload(), &value.Signature); err != nil {
		return InteractiveInviteV4{}, err
	}
	return value, VerifyInteractiveInviteV4(value)
}

func VerifyInteractiveInviteV4(value InteractiveInviteV4) error {
	if value.SchemaVersion != InteractiveSessionV4Schema || value.MessageType != "invite-v4" || value.Protocol != InteractiveSessionV4ProtocolID || !validHexSize(value.SessionID, 16) || !validHexSize(value.InitiatorChallenge, 32) || value.Coordinators == nil || len(value.Coordinators) > InteractiveSessionV4MaxCoordinators {
		return errors.New("interactive Invite v4 envelope is invalid")
	}
	if err := verifyInteractiveV4(value.PublicKey, value.Signature, value.Initiator, interactiveV4InviteDomain, value.payload()); err != nil {
		return err
	}
	id, _ := peer.Decode(value.Initiator)
	if err := validateInteractiveCandidateStateV3(value.State, id, value.State.Diagnostic); err != nil {
		return err
	}
	seen := make(map[string]struct{}, len(value.Coordinators))
	previous := ""
	for _, entry := range value.Coordinators {
		coordinator, err := peer.Decode(entry.Coordinator)
		if err != nil || coordinator == id {
			return errors.New("interactive v4 coordinator identity is invalid")
		}
		if previous != "" && previous >= coordinator.String() {
			return errors.New("interactive v4 coordinator entries must be sorted by Peer ID")
		}
		previous = coordinator.String()
		if _, ok := seen[entry.Coordinator]; ok {
			return errors.New("interactive v4 coordinator is duplicated")
		}
		seen[entry.Coordinator] = struct{}{}
		if err := VerifyInteractiveCoordinatorEntryV4(entry, coordinator, id, value.SessionID); err != nil {
			return err
		}
	}
	return nil
}

func NewInteractiveAcceptV4(key libcrypto.PrivKey, inviteValue InteractiveInviteV4, state InteractiveCandidateStateV3) (InteractiveAcceptV4, error) {
	if err := VerifyInteractiveInviteV4(inviteValue); err != nil {
		return InteractiveAcceptV4{}, err
	}
	if key == nil {
		return InteractiveAcceptV4{}, errors.New("identity key is required")
	}
	id, err := peer.IDFromPrivateKey(key)
	if err != nil {
		return InteractiveAcceptV4{}, err
	}
	if id.String() == inviteValue.Initiator {
		return InteractiveAcceptV4{}, errors.New("cannot accept an Invite created by this identity")
	}
	state.PeerID = id.String()
	if state.NetworkID != inviteValue.State.NetworkID {
		return InteractiveAcceptV4{}, errors.New("Invite and Accept network IDs differ")
	}
	if err := validateInteractiveCandidateStateV3(state, id, state.Diagnostic); err != nil {
		return InteractiveAcceptV4{}, err
	}
	inviteDigest, err := digestV3(inviteValue)
	if err != nil {
		return InteractiveAcceptV4{}, err
	}
	candidateDigest, err := candidateSetDigestV3(inviteValue.State)
	if err != nil {
		return InteractiveAcceptV4{}, err
	}
	coordinatorDigest, err := digestV3(inviteValue.Coordinators)
	if err != nil {
		return InteractiveAcceptV4{}, err
	}
	challenge, err := randomHex(32)
	if err != nil {
		return InteractiveAcceptV4{}, err
	}
	publicKey, err := libcrypto.MarshalPublicKey(key.GetPublic())
	if err != nil {
		return InteractiveAcceptV4{}, err
	}
	value := InteractiveAcceptV4{SchemaVersion: InteractiveSessionV4Schema, MessageType: "accept-v4", Protocol: InteractiveSessionV4ProtocolID, SessionID: inviteValue.SessionID, InviteDigest: inviteDigest, Initiator: inviteValue.Initiator, Responder: id.String(), InitiatorChallenge: inviteValue.InitiatorChallenge, ResponderChallenge: challenge, ConsentedCandidates: candidateDigest, ConsentedCoordinators: coordinatorDigest, State: state, Consent: true, PublicKey: publicKey}
	if err := signInteractiveV4(key, interactiveV4AcceptDomain, value.payload(), &value.Signature); err != nil {
		return InteractiveAcceptV4{}, err
	}
	return value, VerifyInteractiveAcceptV4(value, inviteValue)
}

func VerifyInteractiveAcceptV4(value InteractiveAcceptV4, inviteValue InteractiveInviteV4) error {
	if err := VerifyInteractiveInviteV4(inviteValue); err != nil {
		return err
	}
	if value.SchemaVersion != InteractiveSessionV4Schema || value.MessageType != "accept-v4" || value.Protocol != InteractiveSessionV4ProtocolID || value.SessionID != inviteValue.SessionID || !value.Consent || value.Initiator != inviteValue.Initiator || value.InitiatorChallenge != inviteValue.InitiatorChallenge || !validHexSize(value.ResponderChallenge, 32) {
		return errors.New("interactive Accept v4 session binding or consent is invalid")
	}
	digest, err := digestV3(inviteValue)
	if err != nil || digest != value.InviteDigest {
		return errors.New("interactive Accept v4 does not bind the exact Invite")
	}
	candidateDigest, err := candidateSetDigestV3(inviteValue.State)
	if err != nil || candidateDigest != value.ConsentedCandidates {
		return errors.New("interactive Accept v4 consent does not bind the exact Invite candidates")
	}
	coordinatorDigest, err := digestV3(inviteValue.Coordinators)
	if err != nil || coordinatorDigest != value.ConsentedCoordinators {
		return errors.New("interactive Accept v4 consent does not bind the coordinator list")
	}
	responder, err := peer.Decode(value.Responder)
	if err != nil || responder.String() == inviteValue.Initiator {
		return errors.New("interactive Accept v4 responder identity is invalid")
	}
	if err := validateInteractiveCandidateStateV3(value.State, responder, value.State.Diagnostic); err != nil {
		return err
	}
	return verifyInteractiveV4(value.PublicKey, value.Signature, value.Responder, interactiveV4AcceptDomain, value.payload())
}

func InteractiveTranscriptDigestV4(inviteValue InteractiveInviteV4, acceptValue InteractiveAcceptV4) (string, error) {
	if err := VerifyInteractiveAcceptV4(acceptValue, inviteValue); err != nil {
		return "", err
	}
	inviteBytes, err := json.Marshal(inviteValue)
	if err != nil {
		return "", err
	}
	acceptBytes, err := json.Marshal(acceptValue)
	if err != nil {
		return "", err
	}
	h := sha256.New()
	_, _ = h.Write([]byte(interactiveV4TranscriptDomain))
	var size [4]byte
	for _, part := range [][]byte{inviteBytes, acceptBytes} {
		size[0], size[1], size[2], size[3] = byte(len(part)>>24), byte(len(part)>>16), byte(len(part)>>8), byte(len(part))
		_, _ = h.Write(size[:])
		_, _ = h.Write(part)
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func NewInteractiveSessionProofRequestV4(key libcrypto.PrivKey, inviteValue InteractiveInviteV4, acceptValue InteractiveAcceptV4) (InteractiveSessionProofRequestV4, error) {
	if key == nil {
		return InteractiveSessionProofRequestV4{}, errors.New("identity key is required")
	}
	transcript, err := InteractiveTranscriptDigestV4(inviteValue, acceptValue)
	if err != nil {
		return InteractiveSessionProofRequestV4{}, err
	}
	id, err := peer.IDFromPrivateKey(key)
	if err != nil || id.String() != inviteValue.Initiator {
		return InteractiveSessionProofRequestV4{}, errors.New("only the Invite initiator can create the v4 session proof request")
	}
	publicKey, err := libcrypto.MarshalPublicKey(key.GetPublic())
	if err != nil {
		return InteractiveSessionProofRequestV4{}, err
	}
	nonce, err := randomHex(32)
	if err != nil {
		return InteractiveSessionProofRequestV4{}, err
	}
	value := InteractiveSessionProofRequestV4{SchemaVersion: InteractiveSessionV4Schema, MessageType: "session-proof-request-v4", Protocol: InteractiveSessionV4ProtocolID, SessionID: inviteValue.SessionID, TranscriptHash: transcript, Initiator: inviteValue.Initiator, Responder: acceptValue.Responder, InitiatorChallenge: inviteValue.InitiatorChallenge, ResponderChallenge: acceptValue.ResponderChallenge, Requester: inviteValue.Initiator, Recipient: acceptValue.Responder, Nonce: nonce, PublicKey: publicKey}
	if err := signInteractiveV4(key, interactiveV4ProofReqDomain, value.payload(), &value.Signature); err != nil {
		return InteractiveSessionProofRequestV4{}, err
	}
	return value, VerifyInteractiveSessionProofRequestV4(value, inviteValue, acceptValue, id)
}

func VerifyInteractiveSessionProofRequestV4(value InteractiveSessionProofRequestV4, inviteValue InteractiveInviteV4, acceptValue InteractiveAcceptV4, remote peer.ID) error {
	transcript, err := InteractiveTranscriptDigestV4(inviteValue, acceptValue)
	if err != nil {
		return err
	}
	if value.SchemaVersion != InteractiveSessionV4Schema || value.MessageType != "session-proof-request-v4" || value.Protocol != InteractiveSessionV4ProtocolID {
		return errors.New("session proof request v4 envelope is invalid")
	}
	if value.SessionID != inviteValue.SessionID || value.TranscriptHash != transcript || value.Initiator != inviteValue.Initiator || value.Responder != acceptValue.Responder || value.InitiatorChallenge != inviteValue.InitiatorChallenge || value.ResponderChallenge != acceptValue.ResponderChallenge {
		return errors.New("session proof request v4 is not bound to this transcript")
	}
	if value.Requester != inviteValue.Initiator || value.Recipient != acceptValue.Responder || value.Requester != remote.String() || !validHexSize(value.Nonce, 32) {
		return errors.New("session proof request v4 does not match the authenticated peers")
	}
	return verifyInteractiveV4(value.PublicKey, value.Signature, value.Requester, interactiveV4ProofReqDomain, value.payload())
}

func NewInteractiveSessionProofResponseV4(key libcrypto.PrivKey, request InteractiveSessionProofRequestV4, inviteValue InteractiveInviteV4, acceptValue InteractiveAcceptV4) (InteractiveSessionProofResponseV4, error) {
	if key == nil {
		return InteractiveSessionProofResponseV4{}, errors.New("identity key is required")
	}
	id, err := peer.IDFromPrivateKey(key)
	if err != nil || id.String() != acceptValue.Responder {
		return InteractiveSessionProofResponseV4{}, errors.New("only the accepted responder can create the v4 session proof response")
	}
	requester, err := peer.Decode(request.Requester)
	if err != nil {
		return InteractiveSessionProofResponseV4{}, errors.New("session proof request v4 requester Peer ID is invalid")
	}
	if err := VerifyInteractiveSessionProofRequestV4(request, inviteValue, acceptValue, requester); err != nil {
		return InteractiveSessionProofResponseV4{}, err
	}
	publicKey, err := libcrypto.MarshalPublicKey(key.GetPublic())
	if err != nil {
		return InteractiveSessionProofResponseV4{}, err
	}
	value := InteractiveSessionProofResponseV4{SchemaVersion: InteractiveSessionV4Schema, MessageType: "session-proof-response-v4", Protocol: InteractiveSessionV4ProtocolID, SessionID: request.SessionID, TranscriptHash: request.TranscriptHash, Initiator: request.Initiator, Responder: request.Responder, InitiatorChallenge: request.InitiatorChallenge, ResponderChallenge: request.ResponderChallenge, Requester: request.Requester, ResponderPeer: id.String(), Nonce: request.Nonce, PublicKey: publicKey}
	if err := signInteractiveV4(key, interactiveV4ProofResDomain, value.payload(), &value.Signature); err != nil {
		return InteractiveSessionProofResponseV4{}, err
	}
	responder, err := peer.Decode(value.ResponderPeer)
	if err != nil {
		return InteractiveSessionProofResponseV4{}, errors.New("session proof response v4 responder Peer ID is invalid")
	}
	return value, VerifyInteractiveSessionProofResponseV4(value, request, responder)
}

func VerifyInteractiveSessionProofResponseV4(value InteractiveSessionProofResponseV4, request InteractiveSessionProofRequestV4, remote peer.ID) error {
	if value.SchemaVersion != InteractiveSessionV4Schema || value.MessageType != "session-proof-response-v4" || value.Protocol != InteractiveSessionV4ProtocolID || value.SessionID != request.SessionID || value.TranscriptHash != request.TranscriptHash || value.Initiator != request.Initiator || value.Responder != request.Responder || value.InitiatorChallenge != request.InitiatorChallenge || value.ResponderChallenge != request.ResponderChallenge || value.Requester != request.Requester || value.Nonce != request.Nonce || value.ResponderPeer != request.Recipient || value.ResponderPeer != remote.String() {
		return errors.New("proof response v4 does not match the outstanding one-use request")
	}
	return verifyInteractiveV4(value.PublicKey, value.Signature, value.ResponderPeer, interactiveV4ProofResDomain, value.payload())
}

// MarshalInteractiveSessionProofRequestV4 encodes one bounded authenticated
// stream frame. Transcript and connection identity are verified by the caller.
func MarshalInteractiveSessionProofRequestV4(value InteractiveSessionProofRequestV4) ([]byte, error) {
	if value.SchemaVersion != InteractiveSessionV4Schema || value.MessageType != "session-proof-request-v4" || value.Protocol != InteractiveSessionV4ProtocolID || !validHexSize(value.SessionID, 16) || !validHexSize(value.TranscriptHash, 32) || !validHexSize(value.InitiatorChallenge, 32) || !validHexSize(value.ResponderChallenge, 32) || !validHexSize(value.Nonce, 32) || value.Requester != value.Initiator || value.Recipient != value.Responder {
		return nil, errors.New("session proof request v4 envelope is invalid")
	}
	if err := verifyInteractiveV4(value.PublicKey, value.Signature, value.Requester, interactiveV4ProofReqDomain, value.payload()); err != nil {
		return nil, err
	}
	return marshalV4ProofFrame(value)
}

// ParseInteractiveSessionProofRequestV4 parses a strict bounded proof frame.
func ParseInteractiveSessionProofRequestV4(data []byte) (InteractiveSessionProofRequestV4, error) {
	var value InteractiveSessionProofRequestV4
	if err := parseV4ProofFrame(data, &value); err != nil {
		return value, err
	}
	if _, err := MarshalInteractiveSessionProofRequestV4(value); err != nil {
		return value, err
	}
	return value, nil
}

// MarshalInteractiveSessionProofResponseV4 encodes one bounded authenticated
// stream frame. The outstanding request is checked by the caller.
func MarshalInteractiveSessionProofResponseV4(value InteractiveSessionProofResponseV4) ([]byte, error) {
	if value.SchemaVersion != InteractiveSessionV4Schema || value.MessageType != "session-proof-response-v4" || value.Protocol != InteractiveSessionV4ProtocolID || !validHexSize(value.SessionID, 16) || !validHexSize(value.TranscriptHash, 32) || !validHexSize(value.InitiatorChallenge, 32) || !validHexSize(value.ResponderChallenge, 32) || !validHexSize(value.Nonce, 32) || value.Requester != value.Initiator || value.ResponderPeer != value.Responder {
		return nil, errors.New("session proof response v4 envelope is invalid")
	}
	if err := verifyInteractiveV4(value.PublicKey, value.Signature, value.ResponderPeer, interactiveV4ProofResDomain, value.payload()); err != nil {
		return nil, err
	}
	return marshalV4ProofFrame(value)
}

// ParseInteractiveSessionProofResponseV4 parses a strict bounded proof frame.
func ParseInteractiveSessionProofResponseV4(data []byte) (InteractiveSessionProofResponseV4, error) {
	var value InteractiveSessionProofResponseV4
	if err := parseV4ProofFrame(data, &value); err != nil {
		return value, err
	}
	if _, err := MarshalInteractiveSessionProofResponseV4(value); err != nil {
		return value, err
	}
	return value, nil
}

func marshalV4ProofFrame(value any) ([]byte, error) {
	body, err := json.Marshal(value)
	if err != nil {
		return nil, err
	}
	if len(body) == 0 || len(body) > InteractiveSessionV4ProofFrame {
		return nil, errors.New("interactive v4 proof frame is empty or oversized")
	}
	return body, nil
}

func parseV4ProofFrame(data []byte, target any) error {
	if len(data) == 0 || len(data) > InteractiveSessionV4ProofFrame {
		return errors.New("interactive v4 proof frame is empty or oversized")
	}
	return parseCanonical(data, InteractiveSessionV4ProofFrame, target)
}

func FormatInteractiveInviteV4URI(value InteractiveInviteV4) (string, error) {
	if err := VerifyInteractiveInviteV4(value); err != nil {
		return "", err
	}
	return formatInteractiveV4URI("invite", value)
}

func FormatInteractiveAcceptV4URI(value InteractiveAcceptV4, inviteValue InteractiveInviteV4) (string, error) {
	if err := VerifyInteractiveAcceptV4(value, inviteValue); err != nil {
		return "", err
	}
	return formatInteractiveV4URI("accept", value)
}

func ParseInteractiveInviteV4URI(raw string) (InteractiveInviteV4, error) {
	var value InteractiveInviteV4
	if err := parseInteractiveV4URI(raw, "invite", &value); err != nil {
		return value, err
	}
	return value, VerifyInteractiveInviteV4(value)
}

func ParseInteractiveAcceptV4URI(raw string) (InteractiveAcceptV4, error) {
	var value InteractiveAcceptV4
	if err := parseInteractiveV4URI(raw, "accept", &value); err != nil {
		return value, err
	}
	if err := VerifyInteractiveAcceptV4Signature(value); err != nil {
		return value, err
	}
	return value, nil
}

func VerifyInteractiveAcceptV4Signature(value InteractiveAcceptV4) error {
	if value.SchemaVersion != InteractiveSessionV4Schema || value.MessageType != "accept-v4" || value.Protocol != InteractiveSessionV4ProtocolID || !validHexSize(value.SessionID, 16) || !validHexSize(value.InitiatorChallenge, 32) || !validHexSize(value.ResponderChallenge, 32) || !validHexSize(value.InviteDigest, 32) || !validHexSize(value.ConsentedCandidates, 32) || !validHexSize(value.ConsentedCoordinators, 32) || !value.Consent {
		return errors.New("interactive Accept v4 envelope is invalid")
	}
	initiator, err := peer.Decode(value.Initiator)
	if err != nil {
		return errors.New("interactive Accept v4 inviter Peer ID is invalid")
	}
	responder, err := peer.Decode(value.Responder)
	if err != nil || responder == initiator {
		return errors.New("interactive Accept v4 responder Peer ID is invalid")
	}
	if err := validateInteractiveCandidateStateV3(value.State, responder, value.State.Diagnostic); err != nil {
		return err
	}
	return verifyInteractiveV4(value.PublicKey, value.Signature, value.Responder, interactiveV4AcceptDomain, value.payload())
}

func InteractiveInviteV4URIType(raw string) string {
	if !strings.HasPrefix(raw, InteractiveSessionV4URIPath) {
		return ""
	}
	path := strings.TrimPrefix(raw, InteractiveSessionV4URIPath)
	kind, _, ok := strings.Cut(path, "/")
	if !ok {
		return ""
	}
	switch kind {
	case "invite", "accept":
		return kind
	default:
		return ""
	}
}

func formatInteractiveV4URI(kind string, value any) (string, error) {
	body, err := json.Marshal(value)
	if err != nil {
		return "", err
	}
	if len(body) > InteractiveSessionV4MaxPayload {
		return "", errors.New("interactive v4 envelope exceeds decoded payload limit")
	}
	raw := InteractiveSessionV4URIPath + kind + "/" + base64.RawURLEncoding.EncodeToString(body)
	if len(raw) > InteractiveSessionV4MaxBytes {
		return "", errors.New("interactive v4 URI exceeds portable size limit")
	}
	return raw, nil
}

func parseInteractiveV4URI(raw, kind string, target any) error {
	if len(raw) == 0 || len(raw) > InteractiveSessionV4MaxBytes || strings.TrimSpace(raw) != raw {
		return errors.New("interactive v4 URI is empty, oversized, or padded with whitespace")
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "prnlconnect" || u.Host != "session" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.RawPath != "" {
		return errors.New("expected a canonical prnlconnect://session/v4 message URI")
	}
	path := strings.TrimPrefix(u.Path, "/v4/")
	prefix := kind + "/"
	if !strings.HasPrefix(path, prefix) || strings.Contains(strings.TrimPrefix(path, prefix), "/") {
		return errors.New("interactive v4 message type does not match its URI")
	}
	encoded := strings.TrimPrefix(path, prefix)
	body, err := base64.RawURLEncoding.Strict().DecodeString(encoded)
	if err != nil || len(body) == 0 || len(body) > InteractiveSessionV4MaxPayload || base64.RawURLEncoding.EncodeToString(body) != encoded {
		return errors.New("interactive v4 URI payload is malformed, oversized, or noncanonical")
	}
	return parseCanonical(body, InteractiveSessionV4MaxPayload, target)
}

func signInteractiveV4(key libcrypto.PrivKey, domain string, payload any, destination *[]byte) error {
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	*destination, err = key.Sign(append([]byte(domain), body...))
	if err != nil {
		return fmt.Errorf("sign interactive v4 message: %w", err)
	}
	return nil
}

func verifyInteractiveV4(publicBytes, signature []byte, expected, domain string, payload any) error {
	if len(publicBytes) == 0 || len(publicBytes) > 512 || len(signature) == 0 || len(signature) > 512 {
		return errors.New("interactive v4 key or signature size is invalid")
	}
	publicKey, err := libcrypto.UnmarshalPublicKey(publicBytes)
	if err != nil {
		return errors.New("interactive v4 public key encoding is invalid")
	}
	id, err := peer.IDFromPublicKey(publicKey)
	if err != nil || id.String() != expected {
		return errors.New("interactive v4 public key does not match declared Peer ID")
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	valid, err := publicKey.Verify(append([]byte(domain), body...), signature)
	if err != nil || !valid {
		return errors.New("interactive v4 signature is invalid")
	}
	return nil
}

func sortedUniqueStrings(values []string) bool {
	for i := 1; i < len(values); i++ {
		if values[i-1] >= values[i] {
			return false
		}
	}
	return true
}

func containsString(values []string, value string) bool {
	for _, candidate := range values {
		if candidate == value {
			return true
		}
	}
	return false
}

// These helpers are exported for the Coordination v2 wire package, which
// validates exact v4 session bindings without importing node state.
func CanonicalInteractiveInviteV4(value InteractiveInviteV4) ([]byte, error) {
	if err := VerifyInteractiveInviteV4(value); err != nil {
		return nil, err
	}
	return json.Marshal(value)
}

func CanonicalInteractiveAcceptV4(value InteractiveAcceptV4) ([]byte, error) {
	if err := VerifyInteractiveAcceptV4Signature(value); err != nil {
		return nil, err
	}
	body, err := json.Marshal(value)
	if err != nil {
		return nil, err
	}
	return body, nil
}

func CoordinatorEntryDigestV4(entry InteractiveCoordinatorEntryV4) (string, error) {
	body, err := json.Marshal(entry)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(body)
	return hex.EncodeToString(sum[:]), nil
}

func CandidateStateDigestV4(state InteractiveCandidateStateV3) (string, error) {
	body, err := json.Marshal(state.Candidates)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(body)
	return hex.EncodeToString(sum[:]), nil
}
