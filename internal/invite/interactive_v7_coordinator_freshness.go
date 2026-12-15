package invite

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"time"

	libcrypto "github.com/libp2p/go-libp2p/core/crypto"
	"github.com/libp2p/go-libp2p/core/peer"
)

const interactiveV7CoordinatorFreshnessDomain = "PRNL CONNECT v7 coordinator candidate freshness\x00"

type InteractiveCoordinatorCandidateFreshnessV7 struct {
	ObservationID string `json:"observation_id"`
	TTLMillis     uint32 `json:"ttl_ms"`
}

// InteractiveCoordinatorFreshnessV7 is a coordinator-signed supplement for
// v7. The v4 coordinator entry remains byte-for-byte unchanged; this signed
// statement binds its exact payload to per-candidate remaining freshness.
type InteractiveCoordinatorFreshnessV7 struct {
	SessionID          string                                       `json:"session_id"`
	Inviter            string                                       `json:"inviter_peer_id"`
	Coordinator        string                                       `json:"coordinator_peer_id"`
	EntryDigest        string                                       `json:"entry_sha256"`
	IssuedAtUnixMillis int64                                        `json:"issued_at_unix_ms"`
	NetworkGeneration  uint64                                       `json:"network_generation"`
	Candidates         []InteractiveCoordinatorCandidateFreshnessV7 `json:"candidates"`
	PublicKey          []byte                                       `json:"public_key"`
	Signature          []byte                                       `json:"signature"`
}

type interactiveCoordinatorFreshnessV7Payload struct {
	SessionID          string                                       `json:"session_id"`
	Inviter            string                                       `json:"inviter_peer_id"`
	Coordinator        string                                       `json:"coordinator_peer_id"`
	EntryDigest        string                                       `json:"entry_sha256"`
	IssuedAtUnixMillis int64                                        `json:"issued_at_unix_ms"`
	NetworkGeneration  uint64                                       `json:"network_generation"`
	Candidates         []InteractiveCoordinatorCandidateFreshnessV7 `json:"candidates"`
	PublicKey          []byte                                       `json:"public_key"`
}

func (v InteractiveCoordinatorFreshnessV7) payload() interactiveCoordinatorFreshnessV7Payload {
	return interactiveCoordinatorFreshnessV7Payload{v.SessionID, v.Inviter, v.Coordinator, v.EntryDigest,
		v.IssuedAtUnixMillis, v.NetworkGeneration, v.Candidates, v.PublicKey}
}

// NewInteractiveCoordinatorFreshnessV7 signs the remaining freshness values
// produced by the coordinator's current candidate provider. The caller must
// subtract any elapsed collection work before passing the entry.
func NewInteractiveCoordinatorFreshnessV7(key libcrypto.PrivKey, entry InteractiveCoordinatorEntryV4, issued time.Time) (InteractiveCoordinatorFreshnessV7, error) {
	if key == nil || issued.IsZero() {
		return InteractiveCoordinatorFreshnessV7{}, errors.New("v7 coordinator freshness identity and issue time are required")
	}
	coordinator, err := peer.IDFromPrivateKey(key)
	if err != nil || coordinator.String() != entry.Coordinator {
		return InteractiveCoordinatorFreshnessV7{}, errors.New("v7 coordinator freshness signer does not match the coordinator entry")
	}
	inviter, err := peer.Decode(entry.Inviter)
	if err != nil {
		return InteractiveCoordinatorFreshnessV7{}, errors.New("v7 coordinator freshness inviter is invalid")
	}
	if err := VerifyInteractiveCoordinatorEntryV4(entry, coordinator, inviter, entry.SessionID); err != nil {
		return InteractiveCoordinatorFreshnessV7{}, err
	}
	digest, err := interactiveCoordinatorEntryDigestV7(entry)
	if err != nil {
		return InteractiveCoordinatorFreshnessV7{}, err
	}
	candidates := make([]InteractiveCoordinatorCandidateFreshnessV7, 0, len(entry.Candidates))
	for _, candidate := range entry.Candidates {
		if candidate.FreshnessTTLMillis == 0 {
			continue
		}
		if candidate.FreshnessTTLMillis > uint32(InteractiveV6MaxTTL/time.Millisecond) {
			return InteractiveCoordinatorFreshnessV7{}, errors.New("v7 coordinator candidate freshness exceeds its signed bound")
		}
		candidates = append(candidates, InteractiveCoordinatorCandidateFreshnessV7{ObservationID: candidate.ObservationID, TTLMillis: candidate.FreshnessTTLMillis})
	}
	sort.Slice(candidates, func(i, j int) bool { return candidates[i].ObservationID < candidates[j].ObservationID })
	publicKey, err := libcrypto.MarshalPublicKey(key.GetPublic())
	if err != nil {
		return InteractiveCoordinatorFreshnessV7{}, err
	}
	value := InteractiveCoordinatorFreshnessV7{SessionID: entry.SessionID, Inviter: entry.Inviter, Coordinator: entry.Coordinator,
		EntryDigest: digest, IssuedAtUnixMillis: issued.UnixMilli(), NetworkGeneration: entry.NetworkGeneration,
		Candidates: candidates, PublicKey: publicKey}
	body, err := json.Marshal(value.payload())
	if err != nil {
		return InteractiveCoordinatorFreshnessV7{}, err
	}
	value.Signature, err = key.Sign(append([]byte(interactiveV7CoordinatorFreshnessDomain), body...))
	if err != nil {
		return InteractiveCoordinatorFreshnessV7{}, err
	}
	return value, VerifyInteractiveCoordinatorFreshnessV7(value, entry, coordinator, inviter, entry.SessionID)
}

func VerifyInteractiveCoordinatorFreshnessV7(value InteractiveCoordinatorFreshnessV7, entry InteractiveCoordinatorEntryV4,
	coordinator, inviter peer.ID, sessionID string) error {
	if coordinator == "" || inviter == "" || sessionID == "" || value.SessionID != sessionID ||
		value.Inviter != inviter.String() || value.Coordinator != coordinator.String() ||
		value.NetworkGeneration == 0 || value.NetworkGeneration != entry.NetworkGeneration || value.IssuedAtUnixMillis <= 0 {
		return errors.New("v7 coordinator freshness session, identity, or generation binding is invalid")
	}
	if err := VerifyInteractiveCoordinatorEntryV4(entry, coordinator, inviter, sessionID); err != nil {
		return err
	}
	digest, err := interactiveCoordinatorEntryDigestV7(entry)
	if err != nil || value.EntryDigest != digest {
		return errors.New("v7 coordinator freshness does not bind the signed coordinator entry")
	}
	if len(value.Candidates) > len(entry.Candidates) || len(value.Candidates) > InteractiveSessionV4MaxCoordCandidates {
		return errors.New("v7 coordinator freshness candidate count is invalid")
	}
	entryCandidates := make(map[string]InteractiveCandidateV3, len(entry.Candidates))
	for _, candidate := range entry.Candidates {
		entryCandidates[candidate.ObservationID] = candidate
	}
	previous := ""
	for _, candidate := range value.Candidates {
		if candidate.ObservationID == "" || candidate.ObservationID <= previous || candidate.TTLMillis == 0 ||
			candidate.TTLMillis > uint32(InteractiveV6MaxTTL/time.Millisecond) {
			return errors.New("v7 coordinator freshness entries are noncanonical or outside their lifetime bound")
		}
		previous = candidate.ObservationID
		original, ok := entryCandidates[candidate.ObservationID]
		if !ok || original.NetworkGeneration != value.NetworkGeneration {
			return errors.New("v7 coordinator freshness references an unknown or stale candidate")
		}
	}
	if err := verifyInteractiveV4(value.PublicKey, value.Signature, coordinator.String(), interactiveV7CoordinatorFreshnessDomain, value.payload()); err != nil {
		return fmt.Errorf("v7 coordinator freshness signature: %w", err)
	}
	return nil
}

// InteractiveCoordinatorFreshnessRemainingV7 returns candidate TTLs that are
// still valid at the v7 profile issue time. The coordinator's wall-clock
// timestamp is only used within the short candidate window; impossible clock
// ordering yields no usable observations rather than extending them.
func InteractiveCoordinatorFreshnessRemainingV7(value InteractiveCoordinatorFreshnessV7,
	entry InteractiveCoordinatorEntryV4, profileIssued time.Time) (map[string]uint32, error) {
	coordinator, err := peer.Decode(entry.Coordinator)
	if err != nil {
		return nil, errors.New("v7 coordinator Peer ID is invalid")
	}
	inviter, err := peer.Decode(entry.Inviter)
	if err != nil {
		return nil, errors.New("v7 coordinator inviter Peer ID is invalid")
	}
	if err := VerifyInteractiveCoordinatorFreshnessV7(value, entry, coordinator, inviter, entry.SessionID); err != nil {
		return nil, err
	}
	remaining := make(map[string]uint32, len(value.Candidates))
	if profileIssued.IsZero() {
		return remaining, nil
	}
	for _, candidate := range value.Candidates {
		issued := time.UnixMilli(value.IssuedAtUnixMillis)
		expires := issued.Add(time.Duration(candidate.TTLMillis) * time.Millisecond)
		if profileIssued.Before(issued) || !profileIssued.Before(expires) {
			continue
		}
		millis := uint64(expires.Sub(profileIssued) / time.Millisecond)
		if millis > uint64(candidate.TTLMillis) {
			millis = uint64(candidate.TTLMillis)
		}
		if millis > 0 {
			remaining[candidate.ObservationID] = uint32(millis)
		}
	}
	return remaining, nil
}

// InteractiveCoordinatorFreshnessAtV7 returns freshness remaining at now,
// bounded by both the coordinator attestation and the enclosing v7 snapshot.
// Wall-clock skew fails closed; callers should anchor the returned duration to
// their local monotonic clock immediately.
func InteractiveCoordinatorFreshnessAtV7(value InteractiveCoordinatorFreshnessV7,
	entry InteractiveCoordinatorEntryV4, profileIssued, now time.Time) (map[string]uint32, error) {
	remaining := make(map[string]uint32)
	if profileIssued.IsZero() || now.Before(profileIssued) {
		return remaining, nil
	}
	coordinator, err := peer.Decode(entry.Coordinator)
	if err != nil {
		return nil, errors.New("v7 coordinator Peer ID is invalid")
	}
	inviter, err := peer.Decode(entry.Inviter)
	if err != nil {
		return nil, errors.New("v7 coordinator inviter Peer ID is invalid")
	}
	if err := VerifyInteractiveCoordinatorFreshnessV7(value, entry, coordinator, inviter, entry.SessionID); err != nil {
		return nil, err
	}
	age := now.Sub(profileIssued)
	coordinatorIssued := time.UnixMilli(value.IssuedAtUnixMillis)
	if profileIssued.Before(coordinatorIssued) || now.Before(coordinatorIssued) {
		return remaining, nil
	}
	coordinatorAge := now.Sub(coordinatorIssued)
	profileTTLs := make(map[string]uint32, len(entry.Candidates))
	for _, candidate := range entry.Candidates {
		profileTTLs[candidate.ObservationID] = candidate.FreshnessTTLMillis
	}
	for _, candidate := range value.Candidates {
		profileTTL := profileTTLs[candidate.ObservationID]
		profileRemaining := time.Duration(profileTTL)*time.Millisecond - age
		coordinatorRemaining := time.Duration(candidate.TTLMillis)*time.Millisecond - coordinatorAge
		bound := profileRemaining
		if coordinatorRemaining < bound {
			bound = coordinatorRemaining
		}
		if bound <= 0 {
			continue
		}
		millis := uint64(bound / time.Millisecond)
		if millis > uint64(^uint32(0)) {
			millis = uint64(^uint32(0))
		}
		remaining[candidate.ObservationID] = uint32(millis)
	}
	return remaining, nil
}

func interactiveCoordinatorEntryDigestV7(entry InteractiveCoordinatorEntryV4) (string, error) {
	encoded, err := json.Marshal(entry.payload())
	if err != nil {
		return "", err
	}
	digest := sha256.Sum256(encoded)
	return hex.EncodeToString(digest[:]), nil
}
