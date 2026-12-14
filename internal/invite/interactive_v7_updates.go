package invite

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"time"

	libcrypto "github.com/libp2p/go-libp2p/core/crypto"
	"github.com/libp2p/go-libp2p/core/peer"
)

const InteractiveV7MaxCandidateRevisions = 4

// InteractiveCandidateRevisionV7 replaces one participant's candidate
// snapshot. It is bound to the exact v7 Invite and Accept and echoes the
// recipient's signed session challenge. Its fields are hypotheses, not proof
// of reachability.
type InteractiveCandidateRevisionV7 struct {
	SessionID    string
	InviteDigest string
	AcceptDigest string
	Sender       string
	Recipient    string
	Revision     uint64
	Challenge    string
	State        InteractiveCandidateStateV3
	ICE          InteractiveICEParametersV5
	Predictions  []PredictedCandidateV6
	Profile      ConnectivityProfileV61
	PublicKey    []byte
	Signature    []byte
}

// InteractiveReadinessV7 confirms receipt of one exact candidate revision
// and carries the responder's own current snapshot. It does not assert that
// either side is reachable or that connectivity checks have succeeded.
type InteractiveReadinessV7 struct {
	Stage        string
	SessionID    string
	InviteDigest string
	AcceptDigest string
	UpdateDigest string
	ReadyDigest  string
	Sender       string
	Recipient    string
	Revision     uint64
	Challenge    string
	State        InteractiveCandidateStateV3
	ICE          InteractiveICEParametersV5
	Predictions  []PredictedCandidateV6
	Profile      ConnectivityProfileV61
	PublicKey    []byte
	Signature    []byte
}

// InteractiveV7SnapshotFreshness contains only the portion of signed snapshot
// lifetimes that remains at local receipt. The issue timestamps are not a
// trusted time service; comparing their absolute difference is deliberately
// conservative when clocks differ. Each duration must be transferred to a
// local monotonic deadline and must never be restarted at receipt.
type InteractiveV7SnapshotFreshness struct {
	ProfileRemaining    time.Duration
	ICERemaining        time.Duration
	CandidateRemaining  map[string]time.Duration
	WebRTCRemaining     map[string]time.Duration
	PredictionRemaining map[string]time.Duration
}

// InteractiveV7SnapshotFreshnessAt validates snapshot structure and returns
// per-item remaining lifetimes at receipt. An expired item has no remaining
// deadline and is omitted; this lets the ordinary planner continue with other
// fresh Direct/Relay paths without reviving stale signed hints.
func InteractiveV7SnapshotFreshnessAt(owner, sessionID string, state InteractiveCandidateStateV3,
	iceParameters InteractiveICEParametersV5, predictions []PredictedCandidateV6,
	profile ConnectivityProfileV61, now time.Time) (InteractiveV7SnapshotFreshness, error) {
	var result InteractiveV7SnapshotFreshness
	if now.IsZero() {
		return result, errors.New("v7 snapshot receipt time is unavailable")
	}
	if err := validateV7Snapshot(owner, sessionID, state, iceParameters, predictions, profile, time.Time{}); err != nil {
		return result, err
	}
	result.ProfileRemaining = v7RemainingLifetime(profile.IssuedAtUnixMillis, profile.TTLMillis, now)
	result.CandidateRemaining = make(map[string]time.Duration, len(state.Candidates))
	for _, candidate := range state.Candidates {
		if remaining := v7RemainingLifetime(profile.IssuedAtUnixMillis, candidate.FreshnessTTLMillis, now); remaining > 0 {
			result.CandidateRemaining[candidate.ObservationID] = remaining
		}
	}
	if iceParameters.Available {
		result.ICERemaining = v7RemainingLifetime(profile.IssuedAtUnixMillis, iceParameters.TTLMillis, now)
		if result.ICERemaining > result.ProfileRemaining {
			result.ICERemaining = result.ProfileRemaining
		}
	}
	result.WebRTCRemaining = make(map[string]time.Duration, len(profile.WebRTCDirectCandidates))
	for _, candidate := range profile.WebRTCDirectCandidates {
		remaining := v7RemainingLifetime(candidate.IssuedAtUnixMillis, candidate.TTLMillis, now)
		if remaining > result.ProfileRemaining {
			remaining = result.ProfileRemaining
		}
		if remaining > 0 {
			result.WebRTCRemaining[candidate.Address+"|"+fmt.Sprint(candidate.OwnerNetworkGeneration)] = remaining
		}
	}
	result.PredictionRemaining = make(map[string]time.Duration, len(predictions))
	for _, prediction := range predictions {
		remaining := v7RemainingLifetime(prediction.IssuedAtUnixMillis, prediction.TTLMillis, now)
		if remaining > result.ProfileRemaining {
			remaining = result.ProfileRemaining
		}
		if remaining > 0 {
			result.PredictionRemaining[prediction.Candidate] = remaining
		}
	}
	return result, nil
}

func v7RemainingLifetime(issuedAtUnixMillis int64, ttlMillis uint32, now time.Time) time.Duration {
	if issuedAtUnixMillis <= 0 || ttlMillis == 0 || now.IsZero() {
		return 0
	}
	issued := time.UnixMilli(issuedAtUnixMillis)
	var age time.Duration
	if now.Before(issued) {
		age = issued.Sub(now)
	} else {
		age = now.Sub(issued)
	}
	ttl := time.Duration(ttlMillis) * time.Millisecond
	if age >= ttl {
		return 0
	}
	return ttl - age
}

type v7Snapshot struct {
	State       v7CandidateState `cbor:"0,keyasint"`
	ICE         v7ICE            `cbor:"1,keyasint"`
	Predictions []v7Prediction   `cbor:"2,keyasint"`
	Profile     v7Profile        `cbor:"3,keyasint"`
}

type v7RevisionPayload struct {
	Version      uint8      `cbor:"0,keyasint"`
	Kind         uint8      `cbor:"1,keyasint"`
	SessionID    []byte     `cbor:"2,keyasint"`
	InviteDigest []byte     `cbor:"3,keyasint"`
	AcceptDigest []byte     `cbor:"4,keyasint"`
	Sender       []byte     `cbor:"5,keyasint"`
	Recipient    []byte     `cbor:"6,keyasint"`
	Revision     uint64     `cbor:"7,keyasint"`
	Challenge    []byte     `cbor:"8,keyasint"`
	Snapshot     v7Snapshot `cbor:"9,keyasint"`
	PublicKey    []byte     `cbor:"10,keyasint"`
}

type v7ReadinessPayload struct {
	Version      uint8       `cbor:"0,keyasint"`
	Kind         uint8       `cbor:"1,keyasint"`
	SessionID    []byte      `cbor:"2,keyasint"`
	InviteDigest []byte      `cbor:"3,keyasint"`
	AcceptDigest []byte      `cbor:"4,keyasint"`
	UpdateDigest []byte      `cbor:"5,keyasint"`
	Sender       []byte      `cbor:"6,keyasint"`
	Recipient    []byte      `cbor:"7,keyasint"`
	Revision     uint64      `cbor:"8,keyasint"`
	Challenge    []byte      `cbor:"9,keyasint"`
	Snapshot     *v7Snapshot `cbor:"10,keyasint"`
	PublicKey    []byte      `cbor:"11,keyasint"`
	Stage        uint8       `cbor:"12,keyasint"`
	ReadyDigest  []byte      `cbor:"13,keyasint,omitempty"`
}

type v7RevisionEnvelope struct {
	Payload   v7RevisionPayload `cbor:"0,keyasint"`
	Signature []byte            `cbor:"1,keyasint"`
}

type v7ReadinessEnvelope struct {
	Payload   v7ReadinessPayload `cbor:"0,keyasint"`
	Signature []byte             `cbor:"1,keyasint"`
}

func NewInteractiveCandidateRevisionV7(key libcrypto.PrivKey, inviteURI, acceptURI string,
	revision uint64, state InteractiveCandidateStateV3, iceParameters InteractiveICEParametersV5,
	predictions []PredictedCandidateV6, profile ConnectivityProfileV61, issued time.Time) (InteractiveCandidateRevisionV7, error) {
	if key == nil || issued.IsZero() || revision == 0 || revision > InteractiveV7MaxCandidateRevisions {
		return InteractiveCandidateRevisionV7{}, errors.New("v7 candidate revision identity, time, or sequence is invalid")
	}
	inv, answer, err := v7ParseTranscript(inviteURI, acceptURI)
	if err != nil {
		return InteractiveCandidateRevisionV7{}, err
	}
	id, err := peer.IDFromPrivateKey(key)
	if err != nil || (id.String() != inv.Core.Initiator && id.String() != answer.Core.Responder) || state.PeerID != id.String() {
		return InteractiveCandidateRevisionV7{}, errors.New("v7 candidate revision signer is not the state owner and a session participant")
	}
	if !answer.Core.Consent {
		return InteractiveCandidateRevisionV7{}, errors.New("v7 candidate revision requires the signed consented Accept")
	}
	challenge, recipient, err := v7RecipientChallenge(inv, answer, id.String())
	if err != nil {
		return InteractiveCandidateRevisionV7{}, err
	}
	transcript := interactiveV7TranscriptDigest(inviteURI, acceptURI)
	profile = v7PrepareSnapshotProfile(profile, inv.Core.SessionID, state, iceParameters, transcript, issued)
	if err := validateV7Snapshot(id.String(), inv.Core.SessionID, state, iceParameters, predictions, profile, issued); err != nil {
		return InteractiveCandidateRevisionV7{}, err
	}
	pub, err := libcrypto.MarshalPublicKey(key.GetPublic())
	if err != nil {
		return InteractiveCandidateRevisionV7{}, err
	}
	value := InteractiveCandidateRevisionV7{SessionID: inv.Core.SessionID, InviteDigest: digestString([]byte(inviteURI)), AcceptDigest: digestString([]byte(acceptURI)),
		Sender: id.String(), Recipient: recipient, Revision: revision, Challenge: challenge, State: state,
		ICE: cloneICEParametersV5(iceParameters), Predictions: clonePredictionsV61(predictions), Profile: profile, PublicKey: pub}
	payload, err := value.payload()
	if err != nil {
		return InteractiveCandidateRevisionV7{}, err
	}
	value.Signature, err = key.Sign(append([]byte(interactiveV7UpdateDomain), payload...))
	if err != nil {
		return InteractiveCandidateRevisionV7{}, err
	}
	recipientID, err := peer.Decode(recipient)
	if err != nil {
		return InteractiveCandidateRevisionV7{}, errors.New("v7 candidate revision recipient Peer ID is invalid")
	}
	return value, VerifyInteractiveCandidateRevisionV7(value, inviteURI, acceptURI, recipientID, revision-1)
}

func VerifyInteractiveCandidateRevisionV7(v InteractiveCandidateRevisionV7, inviteURI, acceptURI string, recipient peer.ID, lastRevision uint64) error {
	inv, answer, err := v7ParseTranscript(inviteURI, acceptURI)
	if err != nil {
		return err
	}
	if !answer.Core.Consent || v.SessionID != inv.Core.SessionID || v.InviteDigest != digestString([]byte(inviteURI)) || v.AcceptDigest != digestString([]byte(acceptURI)) ||
		v.Revision <= lastRevision || v.Revision > InteractiveV7MaxCandidateRevisions {
		return errors.New("v7 candidate revision is stale or bound to another session transcript")
	}
	challenge, expectedRecipient, err := v7RecipientChallenge(inv, answer, v.Sender)
	if err != nil {
		return errors.New("v7 candidate revision signer is not a session participant")
	}
	if v.Recipient != expectedRecipient || recipient.String() != v.Recipient {
		return errors.New("v7 candidate revision recipient does not match its signed role")
	}
	if v.Challenge != challenge {
		return errors.New("v7 candidate revision peer or challenge binding is invalid")
	}
	owner, err := peer.Decode(v.Sender)
	if err != nil || v.State.PeerID != v.Sender {
		return errors.New("v7 candidate revision signer identity is invalid")
	}
	if err := validateV7Snapshot(v.Sender, inv.Core.SessionID, v.State, v.ICE, v.Predictions, v.Profile, time.Time{}); err != nil {
		return err
	}
	payload, err := v.payload()
	if err != nil {
		return err
	}
	return verifyInteractiveV7Signature(v.PublicKey, v.Signature, owner.String(), interactiveV7UpdateDomain, payload)
}

func FormatInteractiveCandidateRevisionV7URI(v InteractiveCandidateRevisionV7, inviteURI, acceptURI string) (string, error) {
	recipient, err := peer.Decode(v.Recipient)
	if err != nil {
		return "", errors.New("v7 candidate revision recipient Peer ID is invalid")
	}
	if err := VerifyInteractiveCandidateRevisionV7(v, inviteURI, acceptURI, recipient, v.Revision-1); err != nil {
		return "", err
	}
	payload, err := v7RevisionToPayload(v)
	if err != nil {
		return "", err
	}
	body, err := interactiveV7EncMode.Marshal(v7RevisionEnvelope{Payload: payload, Signature: bytes.Clone(v.Signature)})
	if err != nil {
		return "", err
	}
	return formatInteractiveV7URI("update", body)
}

func ParseInteractiveCandidateRevisionV7URI(raw, inviteURI, acceptURI string, recipient peer.ID, lastRevision uint64) (InteractiveCandidateRevisionV7, error) {
	body, err := parseInteractiveV7URI(raw, "update")
	if err != nil {
		return InteractiveCandidateRevisionV7{}, err
	}
	var env v7RevisionEnvelope
	if err := interactiveV7DecMode.Unmarshal(body, &env); err != nil {
		return InteractiveCandidateRevisionV7{}, errors.New("v7 candidate revision CBOR is malformed")
	}
	canonical, err := interactiveV7EncMode.Marshal(env)
	if err != nil || !bytes.Equal(canonical, body) {
		return InteractiveCandidateRevisionV7{}, errors.New("v7 candidate revision CBOR is not canonical")
	}
	v, err := v7DecodeRevision(env.Payload, env.Signature)
	if err != nil {
		return InteractiveCandidateRevisionV7{}, err
	}
	if err := VerifyInteractiveCandidateRevisionV7(v, inviteURI, acceptURI, recipient, lastRevision); err != nil {
		return InteractiveCandidateRevisionV7{}, err
	}
	return v, nil
}

func NewInteractiveReadinessV7(key libcrypto.PrivKey, inviteURI, acceptURI, updateURI string,
	state InteractiveCandidateStateV3, iceParameters InteractiveICEParametersV5,
	predictions []PredictedCandidateV6, profile ConnectivityProfileV61, issued time.Time) (InteractiveReadinessV7, error) {
	if key == nil || issued.IsZero() {
		return InteractiveReadinessV7{}, errors.New("v7 readiness identity and issue time are required")
	}
	inv, answer, err := v7ParseTranscript(inviteURI, acceptURI)
	if err != nil {
		return InteractiveReadinessV7{}, err
	}
	id, err := peer.IDFromPrivateKey(key)
	if err != nil || id.String() != answer.Core.Responder || state.PeerID != id.String() {
		return InteractiveReadinessV7{}, errors.New("v7 readiness signer must be the consented responder and state owner")
	}
	update, err := ParseInteractiveCandidateRevisionV7URI(updateURI, inviteURI, acceptURI, id, 0)
	if err != nil || update.Recipient != id.String() || update.Sender != inv.Core.Initiator {
		return InteractiveReadinessV7{}, errors.New("v7 readiness does not answer the current initiator revision")
	}
	transcript := interactiveV7TranscriptDigest(inviteURI, acceptURI)
	profile = v7PrepareSnapshotProfile(profile, inv.Core.SessionID, state, iceParameters, transcript, issued)
	if err := validateV7Snapshot(id.String(), inv.Core.SessionID, state, iceParameters, predictions, profile, issued); err != nil {
		return InteractiveReadinessV7{}, err
	}
	pub, err := libcrypto.MarshalPublicKey(key.GetPublic())
	if err != nil {
		return InteractiveReadinessV7{}, err
	}
	value := InteractiveReadinessV7{Stage: "responder-ready", SessionID: inv.Core.SessionID, InviteDigest: digestString([]byte(inviteURI)), AcceptDigest: digestString([]byte(acceptURI)),
		UpdateDigest: digestString([]byte(updateURI)), Sender: id.String(), Recipient: update.Sender, Revision: update.Revision,
		Challenge: update.Challenge, State: state, ICE: cloneICEParametersV5(iceParameters), Predictions: clonePredictionsV61(predictions), Profile: profile, PublicKey: pub}
	payload, err := value.payload()
	if err != nil {
		return InteractiveReadinessV7{}, err
	}
	value.Signature, err = key.Sign(append([]byte(interactiveV7ReadyDomain), payload...))
	if err != nil {
		return InteractiveReadinessV7{}, err
	}
	recipient, err := peer.Decode(value.Recipient)
	if err != nil {
		return InteractiveReadinessV7{}, errors.New("v7 readiness recipient Peer ID is invalid")
	}
	return value, VerifyInteractiveReadinessV7(value, inviteURI, acceptURI, updateURI, recipient)
}

func VerifyInteractiveReadinessV7(v InteractiveReadinessV7, inviteURI, acceptURI, updateURI string, recipient peer.ID) error {
	if v.Stage != "responder-ready" || v.ReadyDigest != "" {
		return errors.New("v7 readiness message has the wrong stage")
	}
	inv, answer, err := v7ParseTranscript(inviteURI, acceptURI)
	if err != nil {
		return err
	}
	sender, err := peer.Decode(v.Sender)
	if err != nil {
		return errors.New("v7 readiness references an invalid candidate revision sender")
	}
	update, err := ParseInteractiveCandidateRevisionV7URI(updateURI, inviteURI, acceptURI, sender, 0)
	if err != nil {
		return err
	}
	if v.SessionID != inv.Core.SessionID || v.InviteDigest != digestString([]byte(inviteURI)) || v.AcceptDigest != digestString([]byte(acceptURI)) ||
		v.UpdateDigest != digestString([]byte(updateURI)) || v.Sender != answer.Core.Responder || v.Recipient != update.Sender || recipient.String() != v.Recipient ||
		v.Revision != update.Revision || v.Challenge != update.Challenge || v.State.PeerID != v.Sender {
		return errors.New("v7 readiness is stale or not bound to the exact update and session")
	}
	owner, err := peer.Decode(v.Sender)
	if err != nil {
		return errors.New("v7 readiness signer identity is invalid")
	}
	if err := validateV7Snapshot(v.Sender, inv.Core.SessionID, v.State, v.ICE, v.Predictions, v.Profile, time.Time{}); err != nil {
		return err
	}
	payload, err := v.payload()
	if err != nil {
		return err
	}
	return verifyInteractiveV7Signature(v.PublicKey, v.Signature, owner.String(), interactiveV7ReadyDomain, payload)
}

// NewInteractiveReadinessAckV7 completes the bounded, signed readiness
// handshake. The inviter acknowledges the responder's exact readiness offer
// only after checking its local candidate and ICE generations again.
func NewInteractiveReadinessAckV7(key libcrypto.PrivKey, inviteURI, acceptURI, updateURI, readyURI string) (InteractiveReadinessV7, error) {
	if key == nil {
		return InteractiveReadinessV7{}, errors.New("v7 readiness acknowledgement identity is required")
	}
	inv, answer, err := v7ParseTranscript(inviteURI, acceptURI)
	if err != nil {
		return InteractiveReadinessV7{}, err
	}
	responder, err := peer.Decode(answer.Core.Responder)
	if err != nil {
		return InteractiveReadinessV7{}, errors.New("v7 Accept responder identity is invalid")
	}
	update, err := ParseInteractiveCandidateRevisionV7URI(updateURI, inviteURI, acceptURI, responder, 0)
	if err != nil {
		return InteractiveReadinessV7{}, err
	}
	initiator, err := peer.Decode(inv.Core.Initiator)
	if err != nil {
		return InteractiveReadinessV7{}, errors.New("v7 Invite initiator identity is invalid")
	}
	ready, err := ParseInteractiveReadinessV7URI(readyURI, inviteURI, acceptURI, updateURI, initiator)
	if err != nil || ready.Stage != "responder-ready" {
		return InteractiveReadinessV7{}, errors.New("v7 readiness acknowledgement requires the current responder readiness offer")
	}
	id, err := peer.IDFromPrivateKey(key)
	if err != nil || id.String() != inv.Core.Initiator {
		return InteractiveReadinessV7{}, errors.New("v7 readiness acknowledgement signer is not the Invite initiator")
	}
	pub, err := libcrypto.MarshalPublicKey(key.GetPublic())
	if err != nil {
		return InteractiveReadinessV7{}, err
	}
	value := InteractiveReadinessV7{Stage: "initiator-ready-ack", SessionID: inv.Core.SessionID,
		InviteDigest: digestString([]byte(inviteURI)), AcceptDigest: digestString([]byte(acceptURI)),
		UpdateDigest: digestString([]byte(updateURI)), ReadyDigest: digestString([]byte(readyURI)),
		Sender: id.String(), Recipient: answer.Core.Responder, Revision: update.Revision,
		Challenge: update.Challenge, PublicKey: pub}
	payload, err := value.payload()
	if err != nil {
		return InteractiveReadinessV7{}, err
	}
	value.Signature, err = key.Sign(append([]byte(interactiveV7ReadyDomain), payload...))
	if err != nil {
		return InteractiveReadinessV7{}, err
	}
	recipient, err := peer.Decode(value.Recipient)
	if err != nil {
		return InteractiveReadinessV7{}, errors.New("v7 readiness recipient identity is invalid")
	}
	if err := VerifyInteractiveReadinessAckV7(value, inviteURI, acceptURI, updateURI, readyURI, recipient); err != nil {
		return InteractiveReadinessV7{}, err
	}
	return value, nil
}

func VerifyInteractiveReadinessAckV7(v InteractiveReadinessV7, inviteURI, acceptURI, updateURI, readyURI string, recipient peer.ID) error {
	if v.Stage != "initiator-ready-ack" || v.ReadyDigest != digestString([]byte(readyURI)) {
		return errors.New("v7 readiness acknowledgement does not bind the exact readiness offer")
	}
	inv, answer, err := v7ParseTranscript(inviteURI, acceptURI)
	if err != nil {
		return err
	}
	responder, err := peer.Decode(answer.Core.Responder)
	if err != nil {
		return errors.New("v7 Accept responder identity is invalid")
	}
	update, err := ParseInteractiveCandidateRevisionV7URI(updateURI, inviteURI, acceptURI, responder, 0)
	if err != nil {
		return err
	}
	initiator, err := peer.Decode(inv.Core.Initiator)
	if err != nil {
		return errors.New("v7 Invite initiator identity is invalid")
	}
	ready, err := ParseInteractiveReadinessV7URI(readyURI, inviteURI, acceptURI, updateURI, initiator)
	if err != nil || ready.Stage != "responder-ready" {
		return errors.New("v7 readiness acknowledgement references an invalid responder offer")
	}
	if v.SessionID != inv.Core.SessionID || v.InviteDigest != digestString([]byte(inviteURI)) || v.AcceptDigest != digestString([]byte(acceptURI)) ||
		v.UpdateDigest != digestString([]byte(updateURI)) || v.Sender != inv.Core.Initiator || v.Recipient != answer.Core.Responder || recipient.String() != v.Recipient ||
		v.Revision != update.Revision || v.Challenge != update.Challenge {
		return errors.New("v7 readiness acknowledgement is stale or not bound to the active session")
	}
	if v.ReadyDigest != digestString([]byte(readyURI)) {
		return errors.New("v7 readiness acknowledgement digest is invalid")
	}
	id, err := peer.Decode(v.Sender)
	if err != nil {
		return errors.New("v7 readiness acknowledgement signer identity is invalid")
	}
	payload, err := v.payload()
	if err != nil {
		return err
	}
	return verifyInteractiveV7Signature(v.PublicKey, v.Signature, id.String(), interactiveV7ReadyDomain, payload)
}

func FormatInteractiveReadinessV7URI(v InteractiveReadinessV7, inviteURI, acceptURI, updateURI string) (string, error) {
	recipient, err := peer.Decode(v.Recipient)
	if err != nil {
		return "", errors.New("v7 readiness recipient Peer ID is invalid")
	}
	if err := VerifyInteractiveReadinessV7(v, inviteURI, acceptURI, updateURI, recipient); err != nil {
		return "", err
	}
	payload, err := v7ReadinessToPayload(v)
	if err != nil {
		return "", err
	}
	body, err := interactiveV7EncMode.Marshal(v7ReadinessEnvelope{Payload: payload, Signature: bytes.Clone(v.Signature)})
	if err != nil {
		return "", err
	}
	return formatInteractiveV7URI("ready", body)
}

func FormatInteractiveReadinessAckV7URI(v InteractiveReadinessV7, inviteURI, acceptURI, updateURI, readyURI string) (string, error) {
	recipient, err := peer.Decode(v.Recipient)
	if err != nil {
		return "", errors.New("v7 readiness acknowledgement recipient Peer ID is invalid")
	}
	if err := VerifyInteractiveReadinessAckV7(v, inviteURI, acceptURI, updateURI, readyURI, recipient); err != nil {
		return "", err
	}
	payload, err := v7ReadinessToPayload(v)
	if err != nil {
		return "", err
	}
	body, err := interactiveV7EncMode.Marshal(v7ReadinessEnvelope{Payload: payload, Signature: bytes.Clone(v.Signature)})
	if err != nil {
		return "", err
	}
	return formatInteractiveV7URI("ready", body)
}

func ParseInteractiveReadinessV7URI(raw, inviteURI, acceptURI, updateURI string, recipient peer.ID) (InteractiveReadinessV7, error) {
	body, err := parseInteractiveV7URI(raw, "ready")
	if err != nil {
		return InteractiveReadinessV7{}, err
	}
	var env v7ReadinessEnvelope
	if err := interactiveV7DecMode.Unmarshal(body, &env); err != nil {
		return InteractiveReadinessV7{}, errors.New("v7 readiness CBOR is malformed")
	}
	canonical, err := interactiveV7EncMode.Marshal(env)
	if err != nil || !bytes.Equal(canonical, body) {
		return InteractiveReadinessV7{}, errors.New("v7 readiness CBOR is not canonical")
	}
	v, err := v7DecodeReadiness(env.Payload, env.Signature)
	if err != nil {
		return InteractiveReadinessV7{}, err
	}
	if err := VerifyInteractiveReadinessV7(v, inviteURI, acceptURI, updateURI, recipient); err != nil {
		return InteractiveReadinessV7{}, err
	}
	return v, nil
}

func ParseInteractiveReadinessAckV7URI(raw, inviteURI, acceptURI, updateURI, readyURI string, recipient peer.ID) (InteractiveReadinessV7, error) {
	value, err := parseV7ReadinessEnvelope(raw)
	if err != nil {
		return InteractiveReadinessV7{}, err
	}
	if err := VerifyInteractiveReadinessAckV7(value, inviteURI, acceptURI, updateURI, readyURI, recipient); err != nil {
		return InteractiveReadinessV7{}, err
	}
	return value, nil
}

func parseV7ReadinessEnvelope(raw string) (InteractiveReadinessV7, error) {
	body, err := parseInteractiveV7URI(raw, "ready")
	if err != nil {
		return InteractiveReadinessV7{}, err
	}
	var env v7ReadinessEnvelope
	if err := interactiveV7DecMode.Unmarshal(body, &env); err != nil {
		return InteractiveReadinessV7{}, errors.New("v7 readiness CBOR is malformed")
	}
	canonical, err := interactiveV7EncMode.Marshal(env)
	if err != nil || !bytes.Equal(canonical, body) {
		return InteractiveReadinessV7{}, errors.New("v7 readiness CBOR is not canonical")
	}
	return v7DecodeReadiness(env.Payload, env.Signature)
}

func (v InteractiveCandidateRevisionV7) payload() ([]byte, error) {
	p, err := v7RevisionToPayload(v)
	if err != nil {
		return nil, err
	}
	return interactiveV7EncMode.Marshal(p)
}

func (v InteractiveReadinessV7) payload() ([]byte, error) {
	p, err := v7ReadinessToPayload(v)
	if err != nil {
		return nil, err
	}
	return interactiveV7EncMode.Marshal(p)
}

func v7RevisionToPayload(v InteractiveCandidateRevisionV7) (v7RevisionPayload, error) {
	sid, err := hex.DecodeString(v.SessionID)
	if err != nil || len(sid) != 16 {
		return v7RevisionPayload{}, errors.New("v7 revision session ID is invalid")
	}
	inv, err := v7DigestBytes(v.InviteDigest)
	if err != nil {
		return v7RevisionPayload{}, err
	}
	accept, err := v7DigestBytes(v.AcceptDigest)
	if err != nil {
		return v7RevisionPayload{}, err
	}
	sender, err := v7PeerBytes(v.Sender)
	if err != nil {
		return v7RevisionPayload{}, err
	}
	recipient, err := v7PeerBytes(v.Recipient)
	if err != nil {
		return v7RevisionPayload{}, err
	}
	challenge, err := v7DigestBytes(v.Challenge)
	if err != nil {
		return v7RevisionPayload{}, err
	}
	snapshot, err := v7EncodeSnapshot(v.State, v.ICE, v.Predictions, v.Profile)
	if err != nil {
		return v7RevisionPayload{}, err
	}
	return v7RevisionPayload{Version: interactiveV7WireVersion, Kind: interactiveV7WireCandidateUpdate, SessionID: sid, InviteDigest: inv,
		AcceptDigest: accept, Sender: sender, Recipient: recipient, Revision: v.Revision, Challenge: challenge, Snapshot: snapshot, PublicKey: bytes.Clone(v.PublicKey)}, nil
}

func v7ReadinessToPayload(v InteractiveReadinessV7) (v7ReadinessPayload, error) {
	sid, err := hex.DecodeString(v.SessionID)
	if err != nil || len(sid) != 16 {
		return v7ReadinessPayload{}, errors.New("v7 readiness session ID is invalid")
	}
	inv, err := v7DigestBytes(v.InviteDigest)
	if err != nil {
		return v7ReadinessPayload{}, err
	}
	accept, err := v7DigestBytes(v.AcceptDigest)
	if err != nil {
		return v7ReadinessPayload{}, err
	}
	update, err := v7DigestBytes(v.UpdateDigest)
	if err != nil {
		return v7ReadinessPayload{}, err
	}
	sender, err := v7PeerBytes(v.Sender)
	if err != nil {
		return v7ReadinessPayload{}, err
	}
	recipient, err := v7PeerBytes(v.Recipient)
	if err != nil {
		return v7ReadinessPayload{}, err
	}
	challenge, err := v7DigestBytes(v.Challenge)
	if err != nil {
		return v7ReadinessPayload{}, err
	}
	var snapshot *v7Snapshot
	stageCode := uint8(0)
	readyDigest := []byte(nil)
	switch v.Stage {
	case "responder-ready":
		stageCode = 1
		encoded, err := v7EncodeSnapshot(v.State, v.ICE, v.Predictions, v.Profile)
		if err != nil {
			return v7ReadinessPayload{}, err
		}
		snapshot = &encoded
		if v.ReadyDigest != "" {
			return v7ReadinessPayload{}, errors.New("v7 responder readiness cannot carry an acknowledgement digest")
		}
	case "initiator-ready-ack":
		stageCode = 2
		if v.State.PeerID != "" || v.ICE.Available || len(v.Predictions) != 0 || v.Profile.SessionID != "" {
			return v7ReadinessPayload{}, errors.New("v7 readiness acknowledgement must not carry a candidate snapshot")
		}
		readyDigest, err = v7DigestBytes(v.ReadyDigest)
		if err != nil {
			return v7ReadinessPayload{}, err
		}
	default:
		return v7ReadinessPayload{}, errors.New("v7 readiness stage is unknown")
	}
	return v7ReadinessPayload{Version: interactiveV7WireVersion, Kind: interactiveV7WireReadiness, SessionID: sid, InviteDigest: inv,
		AcceptDigest: accept, UpdateDigest: update, Sender: sender, Recipient: recipient, Revision: v.Revision, Challenge: challenge,
		Snapshot: snapshot, PublicKey: bytes.Clone(v.PublicKey), Stage: stageCode, ReadyDigest: readyDigest}, nil
}

func v7EncodeSnapshot(state InteractiveCandidateStateV3, iceParameters InteractiveICEParametersV5, predictions []PredictedCandidateV6, profile ConnectivityProfileV61) (v7Snapshot, error) {
	wState, err := v7EncodeState(state)
	if err != nil {
		return v7Snapshot{}, err
	}
	wICE, err := v7EncodeICE(iceParameters)
	if err != nil {
		return v7Snapshot{}, err
	}
	wPredictions, err := v7EncodePredictions(predictions)
	if err != nil {
		return v7Snapshot{}, err
	}
	wProfile, err := v7EncodeProfile(profile)
	if err != nil {
		return v7Snapshot{}, err
	}
	return v7Snapshot{State: wState, ICE: wICE, Predictions: wPredictions, Profile: wProfile}, nil
}

func v7DecodeSnapshot(v v7Snapshot, owner peer.ID, sessionID string) (InteractiveCandidateStateV3, InteractiveICEParametersV5, []PredictedCandidateV6, ConnectivityProfileV61, error) {
	state, err := v7DecodeState(v.State, owner)
	if err != nil {
		return InteractiveCandidateStateV3{}, InteractiveICEParametersV5{}, nil, ConnectivityProfileV61{}, err
	}
	iceParameters, err := v7DecodeICE(v.ICE)
	if err != nil {
		return InteractiveCandidateStateV3{}, InteractiveICEParametersV5{}, nil, ConnectivityProfileV61{}, err
	}
	predictions, err := v7DecodePredictions(v.Predictions)
	if err != nil {
		return InteractiveCandidateStateV3{}, InteractiveICEParametersV5{}, nil, ConnectivityProfileV61{}, err
	}
	profile, err := v7DecodeProfile(v.Profile)
	if err != nil {
		return InteractiveCandidateStateV3{}, InteractiveICEParametersV5{}, nil, ConnectivityProfileV61{}, err
	}
	profile.SessionID = sessionID
	return state, iceParameters, predictions, profile, nil
}

func v7DecodeRevision(p v7RevisionPayload, signature []byte) (InteractiveCandidateRevisionV7, error) {
	if p.Version != interactiveV7WireVersion || p.Kind != interactiveV7WireCandidateUpdate || len(p.SessionID) != 16 || len(p.InviteDigest) != 32 || len(p.AcceptDigest) != 32 || len(p.Challenge) != 32 || p.Revision == 0 || p.Revision > InteractiveV7MaxCandidateRevisions {
		return InteractiveCandidateRevisionV7{}, errors.New("v7 candidate revision header is invalid")
	}
	sender, recipient := peer.ID(p.Sender), peer.ID(p.Recipient)
	if _, err := peer.Decode(sender.String()); err != nil {
		return InteractiveCandidateRevisionV7{}, errors.New("v7 candidate revision sender is invalid")
	}
	if _, err := peer.Decode(recipient.String()); err != nil {
		return InteractiveCandidateRevisionV7{}, errors.New("v7 candidate revision recipient is invalid")
	}
	state, iceParameters, predictions, profile, err := v7DecodeSnapshot(p.Snapshot, sender, hex.EncodeToString(p.SessionID))
	if err != nil {
		return InteractiveCandidateRevisionV7{}, err
	}
	return InteractiveCandidateRevisionV7{SessionID: hex.EncodeToString(p.SessionID), InviteDigest: hex.EncodeToString(p.InviteDigest), AcceptDigest: hex.EncodeToString(p.AcceptDigest), Sender: sender.String(), Recipient: recipient.String(), Revision: p.Revision, Challenge: hex.EncodeToString(p.Challenge), State: state, ICE: iceParameters, Predictions: predictions, Profile: profile, PublicKey: bytes.Clone(p.PublicKey), Signature: bytes.Clone(signature)}, nil
}

func v7DecodeReadiness(p v7ReadinessPayload, signature []byte) (InteractiveReadinessV7, error) {
	if p.Version != interactiveV7WireVersion || p.Kind != interactiveV7WireReadiness || len(p.SessionID) != 16 || len(p.InviteDigest) != 32 || len(p.AcceptDigest) != 32 || len(p.UpdateDigest) != 32 || len(p.Challenge) != 32 || p.Revision == 0 || p.Revision > InteractiveV7MaxCandidateRevisions {
		return InteractiveReadinessV7{}, errors.New("v7 readiness header is invalid")
	}
	stage := ""
	switch p.Stage {
	case 1:
		stage = "responder-ready"
		if p.Snapshot == nil || len(p.ReadyDigest) != 0 {
			return InteractiveReadinessV7{}, errors.New("v7 responder readiness snapshot is missing or malformed")
		}
	case 2:
		stage = "initiator-ready-ack"
		if p.Snapshot != nil || len(p.ReadyDigest) != 32 {
			return InteractiveReadinessV7{}, errors.New("v7 readiness acknowledgement contains an invalid snapshot or digest")
		}
	default:
		return InteractiveReadinessV7{}, errors.New("v7 readiness stage is invalid")
	}
	sender, recipient := peer.ID(p.Sender), peer.ID(p.Recipient)
	if _, err := peer.Decode(sender.String()); err != nil {
		return InteractiveReadinessV7{}, errors.New("v7 readiness sender is invalid")
	}
	if _, err := peer.Decode(recipient.String()); err != nil {
		return InteractiveReadinessV7{}, errors.New("v7 readiness recipient is invalid")
	}
	value := InteractiveReadinessV7{Stage: stage, SessionID: hex.EncodeToString(p.SessionID), InviteDigest: hex.EncodeToString(p.InviteDigest), AcceptDigest: hex.EncodeToString(p.AcceptDigest), UpdateDigest: hex.EncodeToString(p.UpdateDigest), ReadyDigest: hex.EncodeToString(p.ReadyDigest), Sender: sender.String(), Recipient: recipient.String(), Revision: p.Revision, Challenge: hex.EncodeToString(p.Challenge), PublicKey: bytes.Clone(p.PublicKey), Signature: bytes.Clone(signature)}
	if p.Snapshot != nil {
		state, iceParameters, predictions, profile, err := v7DecodeSnapshot(*p.Snapshot, sender, hex.EncodeToString(p.SessionID))
		if err != nil {
			return InteractiveReadinessV7{}, err
		}
		value.State, value.ICE, value.Predictions, value.Profile = state, iceParameters, predictions, profile
	}
	return value, nil
}

func v7PrepareSnapshotProfile(profile ConnectivityProfileV61, sessionID string, state InteractiveCandidateStateV3, iceParameters InteractiveICEParametersV5, transcript string, issued time.Time) ConnectivityProfileV61 {
	profile.SessionID = sessionID
	profile.TranscriptSHA256 = transcript
	profile.IssuedAtUnixMillis = issued.UnixMilli()
	profile.TTLMillis = uint32(InteractiveV7MaxSnapshotTTL / time.Millisecond)
	if iceParameters.Available {
		profile.OwnerNetworkGeneration = iceParameters.NetworkGeneration
		profile.OwnerSocketGeneration = iceParameters.SocketGeneration
	}
	return profile
}

func validateV7Snapshot(owner, sessionID string, state InteractiveCandidateStateV3, iceParameters InteractiveICEParametersV5,
	predictions []PredictedCandidateV6, profile ConnectivityProfileV61, issued time.Time) error {
	id, err := peer.Decode(owner)
	if err != nil || state.PeerID != owner || state.NetworkID != InteractiveNetworkID {
		return errors.New("v7 snapshot owner or session binding is invalid")
	}
	if err := validateInteractiveCandidateStateV3(state, id, state.Diagnostic); err != nil {
		return err
	}
	if err := validateV7CandidateFreshness(state, profile.TTLMillis); err != nil {
		return err
	}
	if err := validateInteractiveICEParametersV5(iceParameters); err != nil {
		return err
	}
	if err := validateInteractiveICEBindingV5(iceParameters, state); err != nil {
		return err
	}
	transcript := profile.TranscriptSHA256
	if err := validateV7ProfileExtension("invite-v6.1", owner, sessionID, transcript, iceParameters, predictions, &profile); err != nil {
		return err
	}
	if !issued.IsZero() {
		if !ConnectivityProfileFreshV7(&profile, issued) {
			return errors.New("v7 snapshot profile is stale at signing")
		}
		for index := range predictions {
			if !PredictionFreshV6(&predictions[index], issued) {
				return errors.New("v7 snapshot contains a stale predicted candidate")
			}
		}
	}
	return nil
}

func v7ParseTranscript(inviteURI, acceptURI string) (InteractiveInviteV7, InteractiveAcceptV7, error) {
	inv, err := ParseInteractiveInviteV7URI(inviteURI)
	if err != nil {
		return InteractiveInviteV7{}, InteractiveAcceptV7{}, err
	}
	accept, err := ParseInteractiveAcceptV7URI(acceptURI, inviteURI)
	if err != nil {
		return InteractiveInviteV7{}, InteractiveAcceptV7{}, err
	}
	return inv, accept, nil
}

func v7RecipientChallenge(inv InteractiveInviteV7, accept InteractiveAcceptV7, sender string) (challenge, recipient string, err error) {
	switch sender {
	case inv.Core.Initiator:
		return accept.Core.ResponderChallenge, accept.Core.Responder, nil
	case accept.Core.Responder:
		return inv.Core.InitiatorChallenge, inv.Core.Initiator, nil
	default:
		return "", "", errors.New("v7 revision signer is not a session participant")
	}
}

func interactiveV7TranscriptDigest(inviteURI, acceptURI string) string {
	// Length-prefix both exact URI digests so the profile binding is unambiguous.
	h := sha256.New()
	_, _ = h.Write([]byte("PRNL CONNECT Invite v7.0 transcript\x00"))
	inviteDigest := sha256.Sum256([]byte(inviteURI))
	acceptDigest := sha256.Sum256([]byte(acceptURI))
	_, _ = h.Write(inviteDigest[:])
	_, _ = h.Write(acceptDigest[:])
	return hex.EncodeToString(h.Sum(nil))
}

// InteractiveV7TranscriptDigest returns the domain-separated digest binding
// the exact signed Invite and Accept URIs. Callers still must verify both
// messages before relying on this value.
func InteractiveV7TranscriptDigest(inviteURI, acceptURI string) string {
	return interactiveV7TranscriptDigest(inviteURI, acceptURI)
}

func v7DigestBytes(value string) ([]byte, error) {
	decoded, err := hex.DecodeString(value)
	if err != nil || len(decoded) != 32 {
		return nil, errors.New("v7 message digest or challenge is invalid")
	}
	return decoded, nil
}
