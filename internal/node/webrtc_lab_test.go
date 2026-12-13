//go:build pornaul_lab && linux

package node

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	libcrypto "github.com/libp2p/go-libp2p/core/crypto"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/pion/webrtc/v4"
	"github.com/pornaul/pornaul/internal/invite"
)

const labWebRTCSignalDomain = "PRNL LAB WebRTC session description v1\x00"

var (
	errLabNoSRFLXCandidate  = errors.New("no server-reflexive candidate")
	errLabSRFLXOutsideScope = errors.New("server-reflexive candidate is outside the isolated fixture")
)

type labWebRTCIdentity struct {
	PeerID    string `json:"peer_id"`
	PublicKey []byte `json:"public_key"`
}

type labWebRTCSignalPayload struct {
	Schema       int    `json:"schema"`
	Type         string `json:"type"`
	SessionID    string `json:"session_id"`
	Initiator    string `json:"initiator_peer_id"`
	Responder    string `json:"responder_peer_id"`
	InviteDigest string `json:"invite_sha256"`
	AcceptDigest string `json:"accept_sha256"`
	Sender       string `json:"sender_peer_id"`
	Description  string `json:"description"`
	PublicKey    []byte `json:"public_key"`
}

type labWebRTCSignal struct {
	labWebRTCSignalPayload
	Signature []byte `json:"signature"`
}

type labWebRTCResult struct {
	Status                     string                 `json:"status"`
	Failure                    string                 `json:"failure"`
	Experiment                 string                 `json:"experiment"`
	PeerIdentityVerified       bool                   `json:"peer_identity_verified"`
	SignedInviteAcceptVerified bool                   `json:"signed_invite_accept_verified"`
	SessionProofVerified       bool                   `json:"session_proof_verified"`
	DataChannelConnected       bool                   `json:"data_channel_connected"`
	DirectCandidatePair        bool                   `json:"direct_candidate_pair"`
	NominationConfirmed        bool                   `json:"nomination_confirmed"`
	LocalPairAddressAllowed    bool                   `json:"local_pair_address_matches_fixture"`
	RemotePairAddressAllowed   bool                   `json:"remote_pair_address_matches_fixture"`
	LocalCandidates            labICECandidateSummary `json:"local_candidates"`
	CandidatePairTypes         []string               `json:"candidate_pair_types,omitempty"`
	ElapsedMS                  int64                  `json:"elapsed_ms"`
}

func runLabWebRTCPeer(t *testing.T, directory, side string, localIP, publicIP, remoteIP, observerIP net.IP) {
	t.Helper()
	result := labWebRTCResult{Status: "FAIL", Failure: "setup", Experiment: "signed-v5-pion-datachannel"}
	started := time.Now()
	defer func() {
		result.ElapsedMS = time.Since(started).Milliseconds()
		path := filepath.Join(directory, "result-"+side+".json")
		if _, err := os.Lstat(path); err == nil {
			return
		}
		_ = writeLabICEJSON(path, result)
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 32*time.Second)
	defer cancel()
	key, _, err := libcrypto.GenerateEd25519Key(nil)
	if err != nil {
		return
	}
	localID, err := peer.IDFromPrivateKey(key)
	if err != nil {
		return
	}
	publicKey, err := libcrypto.MarshalPublicKey(key.GetPublic())
	if err != nil {
		return
	}
	if err := writeLabICEJSON(filepath.Join(directory, "webrtc-identity-"+side+".json"),
		labWebRTCIdentity{PeerID: localID.String(), PublicKey: publicKey}); err != nil {
		return
	}
	otherSide := "a"
	if side == "a" {
		otherSide = "b"
	}
	offerSide := os.Getenv("PRNL_LAB_ICE_OFFER_SIDE")
	if offerSide != "a" && offerSide != "b" {
		result.Failure = "offer_side_invalid"
		return
	}
	isInitiator := side == offerSide
	var remoteIdentity labWebRTCIdentity
	if waitLabICEJSON(ctx, filepath.Join(directory, "webrtc-identity-"+otherSide+".json"), &remoteIdentity) != nil {
		result.Failure = "identity_exchange_timeout"
		return
	}
	remoteID, err := peer.Decode(remoteIdentity.PeerID)
	remoteKey, keyErr := libcrypto.UnmarshalPublicKey(remoteIdentity.PublicKey)
	if err != nil || keyErr != nil || remoteKey == nil {
		result.Failure = "identity_binding_invalid"
		return
	}
	derivedRemoteID, idErr := peer.IDFromPublicKey(remoteKey)
	if idErr != nil || derivedRemoteID != remoteID || remoteID == localID {
		result.Failure = "identity_binding_invalid"
		return
	}

	// Exercise the production v5 Invite/Accept signatures with empty connectivity
	// candidates. The only direct path under test is the separate signed Pion ICE
	// DataChannel; no unsupported candidate is injected into the Core dial policy.
	var inviteURI, acceptURI string
	if isInitiator {
		inviteURI, err = labWebRTCInviteV5(key)
		if err != nil || writeLabICEJSON(filepath.Join(directory, "webrtc-invite.json"), struct {
			URI string `json:"uri"`
		}{inviteURI}) != nil {
			result.Failure = "invite_create_failed"
			return
		}
		var wire struct {
			URI string `json:"uri"`
		}
		if waitLabICEJSON(ctx, filepath.Join(directory, "webrtc-accept.json"), &wire) != nil {
			result.Failure = "accept_timeout"
			return
		}
		acceptURI = wire.URI
	} else {
		var wire struct {
			URI string `json:"uri"`
		}
		if waitLabICEJSON(ctx, filepath.Join(directory, "webrtc-invite.json"), &wire) != nil {
			result.Failure = "invite_timeout"
			return
		}
		inviteURI = wire.URI
		acceptURI, err = labWebRTCAcceptV5(key, inviteURI, localID)
		if err != nil || writeLabICEJSON(filepath.Join(directory, "webrtc-accept.json"), struct {
			URI string `json:"uri"`
		}{acceptURI}) != nil {
			result.Failure = "accept_create_failed"
			return
		}
	}
	inviteV5, inviteErr := invite.ParseInteractiveInviteV5URI(inviteURI)
	acceptV5, acceptErr := invite.ParseInteractiveAcceptV5URI(acceptURI)
	if inviteErr != nil || acceptErr != nil || invite.VerifyInteractiveAcceptV5(acceptV5, inviteURI) != nil ||
		inviteV5.Initiator != localID.String() && isInitiator ||
		inviteV5.Initiator != remoteID.String() && !isInitiator || acceptV5.Responder != localID.String() && !isInitiator ||
		acceptV5.Responder != remoteID.String() && isInitiator {
		result.Failure = "invite_accept_validation_failed"
		return
	}
	coreInvite, err := invite.ParseInteractiveInviteV4URI(inviteV5.CoreInviteURI)
	if err != nil {
		result.Failure = "core_invite_parse_failed"
		return
	}
	coreAccept, err := invite.ParseInteractiveAcceptV4URI(acceptV5.CoreAcceptURI)
	if err != nil || invite.VerifyInteractiveAcceptV4(coreAccept, coreInvite) != nil {
		result.Failure = "core_accept_validation_failed"
		return
	}
	result.SignedInviteAcceptVerified = true

	inviteDigest, acceptDigest := labDigest(inviteURI), labDigest(acceptURI)
	configuration := webrtc.Configuration{ICEServers: []webrtc.ICEServer{{URLs: []string{"stun:" + observerIP.String() + ":3478"}}}}
	api := webrtc.NewAPI()
	pc, err := api.NewPeerConnection(configuration)
	if err != nil {
		result.Failure = "peer_connection_create_failed"
		return
	}
	defer func() { _ = pc.Close() }()
	messages := make(chan []byte, 4)
	dataChannels := make(chan *webrtc.DataChannel, 1)
	opened := make(chan struct{}, 1)
	pc.OnDataChannel(func(channel *webrtc.DataChannel) {
		select {
		case dataChannels <- channel:
		default:
		}
		channel.OnOpen(func() {
			select {
			case opened <- struct{}{}:
			default:
			}
		})
		channel.OnMessage(func(message webrtc.DataChannelMessage) {
			if len(message.Data) <= 64<<10 {
				select {
				case messages <- append([]byte(nil), message.Data...):
				default:
				}
			}
		})
	})
	var localChannel *webrtc.DataChannel
	if isInitiator {
		localChannel, err = pc.CreateDataChannel("prnl-lab", nil)
		if err != nil {
			result.Failure = "data_channel_create_failed"
			return
		}
		localChannel.OnOpen(func() {
			select {
			case opened <- struct{}{}:
			default:
			}
		})
		localChannel.OnMessage(func(message webrtc.DataChannelMessage) {
			if len(message.Data) <= 64<<10 {
				select {
				case messages <- append([]byte(nil), message.Data...):
				default:
				}
			}
		})
	}

	var localSignal labWebRTCSignal
	if isInitiator {
		offer, offerErr := pc.CreateOffer(nil)
		if offerErr != nil {
			result.Failure = "offer_create_failed"
			return
		}
		gathered := webrtc.GatheringCompletePromise(pc)
		if err = pc.SetLocalDescription(offer); err != nil {
			result.Failure = "offer_set_local_failed"
			return
		}
		select {
		case <-gathered:
		case <-ctx.Done():
			result.Failure = "offer_gather_timeout"
			return
		}
		filteredSDP, filterErr := stripAndValidateSRFLXCandidates(pc.LocalDescription().SDP, publicIP)
		if filterErr != nil {
			result.Failure = labWebRTCCandidateFailureCode(filterErr)
			return
		}
		result.LocalCandidates = summarizeLabWebRTCCandidates(filteredSDP)
		localSignal, err = makeLabWebRTCSignal(key, "offer", inviteV5.SessionID, inviteV5.Initiator, acceptV5.Responder,
			inviteDigest, acceptDigest, filteredSDP)
		if err != nil || writeLabICEJSON(filepath.Join(directory, "webrtc-offer.json"), localSignal) != nil {
			result.Failure = "offer_candidate_policy_or_signing_failed"
			return
		}
		var answer labWebRTCSignal
		if waitLabICEJSON(ctx, filepath.Join(directory, "webrtc-answer.json"), &answer) != nil {
			result.Failure = "answer_signature_or_candidate_policy_failed"
			return
		}
		if verifyErr := verifyLabWebRTCSignal(answer, remoteID, "answer", inviteV5.SessionID,
			inviteV5.Initiator, acceptV5.Responder, inviteDigest, acceptDigest, remoteIP); verifyErr != nil {
			result.Failure = labWebRTCCandidateFailureCode(verifyErr)
			return
		}
		if err = pc.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeAnswer, SDP: answer.Description}); err != nil {
			result.Failure = "answer_sdp_rejected"
			return
		}
	} else {
		var offer labWebRTCSignal
		if waitLabICEJSON(ctx, filepath.Join(directory, "webrtc-offer.json"), &offer) != nil {
			result.Failure = "offer_signature_or_candidate_policy_failed"
			return
		}
		if verifyErr := verifyLabWebRTCSignal(offer, remoteID, "offer", inviteV5.SessionID,
			inviteV5.Initiator, acceptV5.Responder, inviteDigest, acceptDigest, remoteIP); verifyErr != nil {
			result.Failure = labWebRTCCandidateFailureCode(verifyErr)
			return
		}
		if err = pc.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeOffer, SDP: offer.Description}); err != nil {
			result.Failure = "offer_sdp_rejected"
			return
		}
		answer, answerErr := pc.CreateAnswer(nil)
		if answerErr != nil {
			result.Failure = "answer_create_failed"
			return
		}
		gathered := webrtc.GatheringCompletePromise(pc)
		if err = pc.SetLocalDescription(answer); err != nil {
			result.Failure = "answer_set_local_failed"
			return
		}
		select {
		case <-gathered:
		case <-ctx.Done():
			result.Failure = "answer_gather_timeout"
			return
		}
		filteredSDP, filterErr := stripAndValidateSRFLXCandidates(pc.LocalDescription().SDP, publicIP)
		if filterErr != nil {
			result.Failure = labWebRTCCandidateFailureCode(filterErr)
			return
		}
		result.LocalCandidates = summarizeLabWebRTCCandidates(filteredSDP)
		localSignal, err = makeLabWebRTCSignal(key, "answer", inviteV5.SessionID, inviteV5.Initiator, acceptV5.Responder,
			inviteDigest, acceptDigest, filteredSDP)
		if err != nil || writeLabICEJSON(filepath.Join(directory, "webrtc-answer.json"), localSignal) != nil {
			result.Failure = "answer_candidate_policy_or_signing_failed"
			return
		}
	}
	if isInitiator {
		select {
		case <-opened:
		case <-ctx.Done():
			result.Failure = "data_channel_open_timeout"
			return
		}
	} else {
		var channel *webrtc.DataChannel
		select {
		case channel = <-dataChannels:
		case <-ctx.Done():
			result.Failure = "data_channel_missing"
			return
		}
		select {
		case <-opened:
		case <-ctx.Done():
			result.Failure = "data_channel_open_timeout"
			return
		}
		localChannel = channel
		localChannel.OnMessage(func(message webrtc.DataChannelMessage) {
			if len(message.Data) <= 64<<10 {
				select {
				case messages <- append([]byte(nil), message.Data...):
				default:
				}
			}
		})
	}
	result.DataChannelConnected = true
	if err := waitWebRTCICEConnected(ctx, pc); err != nil {
		result.Failure = "ice_or_dtls_not_connected"
		return
	}
	pair, pairErr := pc.SCTP().Transport().ICETransport().GetSelectedCandidatePair()
	if pairErr == nil && pair != nil && pair.Local != nil && pair.Remote != nil {
		result.CandidatePairTypes = []string{pair.Local.Typ.String(), pair.Remote.Typ.String()}
		result.NominationConfirmed = true
		localPairIP := net.ParseIP(pair.Local.Address)
		result.LocalPairAddressAllowed = localPairIP.Equal(publicIP) || localPairIP.Equal(localIP)
		result.RemotePairAddressAllowed = net.ParseIP(pair.Remote.Address).Equal(remoteIP)
		// ICE may select a peer-reflexive pair even when only the signed
		// server-reflexive candidate was exchanged. Any non-Relay nominated pair
		// is Direct here; fixture IP validation remains mandatory.
		result.DirectCandidatePair = pair.Local.Typ != webrtc.ICECandidateTypeRelay && pair.Remote.Typ != webrtc.ICECandidateTypeRelay &&
			result.LocalPairAddressAllowed && result.RemotePairAddressAllowed
	}
	if !result.DirectCandidatePair {
		result.Failure = "selected_pair_not_fixture_server_reflexive"
		return
	}

	if isInitiator {
		request, proofErr := invite.NewInteractiveSessionProofRequestV4(key, coreInvite, coreAccept)
		if proofErr != nil {
			result.Failure = "proof_request_create_failed"
			return
		}
		frame, proofErr := invite.MarshalInteractiveSessionProofRequestV4(request)
		if proofErr != nil || localChannel.Send(frame) != nil {
			result.Failure = "proof_request_send_failed"
			return
		}
		var responseBytes []byte
		select {
		case responseBytes = <-messages:
		case <-ctx.Done():
			result.Failure = "proof_response_timeout"
			return
		}
		response, proofErr := invite.ParseInteractiveSessionProofResponseV4(responseBytes)
		if proofErr != nil || invite.VerifyInteractiveSessionProofResponseV4(response, request, remoteID) != nil {
			result.Failure = "proof_response_invalid"
			return
		}
	} else {
		var requestBytes []byte
		select {
		case requestBytes = <-messages:
		case <-ctx.Done():
			result.Failure = "proof_request_timeout"
			return
		}
		request, proofErr := invite.ParseInteractiveSessionProofRequestV4(requestBytes)
		if proofErr != nil || invite.VerifyInteractiveSessionProofRequestV4(request, coreInvite, coreAccept, remoteID) != nil {
			result.Failure = "proof_request_invalid"
			return
		}
		response, proofErr := invite.NewInteractiveSessionProofResponseV4(key, request, coreInvite, coreAccept)
		frame, marshalErr := invite.MarshalInteractiveSessionProofResponseV4(response)
		if proofErr != nil || marshalErr != nil || localChannel.Send(frame) != nil {
			result.Failure = "proof_response_send_failed"
			return
		}
	}
	if isInitiator {
		if err := localChannel.SendText("prnl-lab-control-ping-chat-probe"); err != nil {
			result.Failure = "data_probe_send_failed"
			return
		}
		select {
		case message := <-messages:
			if string(message) != "prnl-lab-control-ping-chat-ack" {
				result.Failure = "data_probe_ack_invalid"
				return
			}
			if err := writeLabICEJSON(filepath.Join(directory, "webrtc-probe-delivered.json"), struct {
				Delivered bool `json:"delivered"`
			}{true}); err != nil {
				result.Failure = "data_probe_barrier_failed"
				return
			}
			if waitLabICEJSON(ctx, filepath.Join(directory, "result-"+otherSide+".json"), &struct {
				Status string `json:"status"`
			}{}) != nil {
				result.Failure = "peer_cleanup_barrier_timeout"
				return
			}
		case <-ctx.Done():
			result.Failure = "data_probe_ack_timeout"
			return
		}
	} else {
		select {
		case message := <-messages:
			if string(message) != "prnl-lab-control-ping-chat-probe" {
				result.Failure = "data_probe_invalid"
				return
			}
			if err := localChannel.SendText("prnl-lab-control-ping-chat-ack"); err != nil {
				result.Failure = "data_probe_ack_send_failed"
				return
			}
			var delivered struct {
				Delivered bool `json:"delivered"`
			}
			if waitLabICEJSON(ctx, filepath.Join(directory, "webrtc-probe-delivered.json"), &delivered) != nil || !delivered.Delivered {
				result.Failure = "data_probe_delivery_barrier_timeout"
				return
			}
		case <-ctx.Done():
			result.Failure = "data_probe_timeout"
			return
		}
	}
	result.PeerIdentityVerified = true
	result.SessionProofVerified = true
	result.Status, result.Failure = "PASS", "none"
}

func labWebRTCInviteV5(key libcrypto.PrivKey) (string, error) {
	sessionID, challenge, err := invite.NewInteractiveInviteV4Session()
	if err != nil {
		return "", err
	}
	state := labWebRTCCandidateState()
	coreInvite, err := invite.NewInteractiveInviteV4(key, sessionID, challenge, state, []invite.InteractiveCoordinatorEntryV4{})
	if err != nil {
		return "", err
	}
	coreURI, err := invite.FormatInteractiveInviteV4URI(coreInvite)
	if err != nil {
		return "", err
	}
	value, err := invite.NewInteractiveInviteV5(key, coreURI, invite.InteractiveICEParametersV5{Available: false})
	if err != nil {
		return "", err
	}
	return invite.FormatInteractiveInviteV5URI(value)
}

func labWebRTCAcceptV5(key libcrypto.PrivKey, inviteURI string, localID peer.ID) (string, error) {
	value, err := invite.ParseInteractiveInviteV5URI(inviteURI)
	if err != nil {
		return "", err
	}
	coreInvite, err := invite.ParseInteractiveInviteV4URI(value.CoreInviteURI)
	if err != nil {
		return "", err
	}
	if _, err := peer.Decode(value.Initiator); err != nil {
		return "", err
	}
	state := labWebRTCCandidateState()
	coreAccept, err := invite.NewInteractiveAcceptV4(key, coreInvite, state)
	if err != nil {
		return "", err
	}
	coreURI, err := invite.FormatInteractiveAcceptV4URI(coreAccept, coreInvite)
	if err != nil {
		return "", err
	}
	if localID.String() != coreAccept.Responder {
		return "", errors.New("test responder identity mismatch")
	}
	wrapped, err := invite.NewInteractiveAcceptV5(key, inviteURI, coreURI, invite.InteractiveICEParametersV5{Available: false})
	if err != nil {
		return "", err
	}
	return invite.FormatInteractiveAcceptV5URI(wrapped, inviteURI)
}

func labWebRTCCandidateState() invite.InteractiveCandidateStateV3 {
	return invite.InteractiveCandidateStateV3{NetworkID: invite.InteractiveNetworkID, AppVersion: "lab-webrtc",
		Roles: []string{}, Protocols: []string{}, Transports: []string{}, Capabilities: []string{}, ProxyProtocols: []string{},
		Revision: 1, NetworkGeneration: 1, Candidates: []invite.InteractiveCandidateV3{}}
}

func makeLabWebRTCSignal(key libcrypto.PrivKey, kind, sessionID, initiator, responder, inviteDigest, acceptDigest, description string) (labWebRTCSignal, error) {
	if len(description) == 0 || len(description) > 48<<10 {
		return labWebRTCSignal{}, errors.New("SDP is outside the lab message bound")
	}
	publicKey, err := libcrypto.MarshalPublicKey(key.GetPublic())
	if err != nil {
		return labWebRTCSignal{}, err
	}
	id, err := peer.IDFromPrivateKey(key)
	if err != nil {
		return labWebRTCSignal{}, err
	}
	payload := labWebRTCSignalPayload{Schema: 1, Type: kind, SessionID: sessionID, Initiator: initiator, Responder: responder,
		InviteDigest: inviteDigest, AcceptDigest: acceptDigest, Sender: id.String(), Description: description, PublicKey: publicKey}
	encoded, err := json.Marshal(payload)
	if err != nil {
		return labWebRTCSignal{}, err
	}
	signature, err := key.Sign([]byte(labWebRTCSignalDomain + string(encoded)))
	return labWebRTCSignal{labWebRTCSignalPayload: payload, Signature: signature}, err
}

func verifyLabWebRTCSignal(value labWebRTCSignal, expected peer.ID, kind, sessionID, initiator, responder, inviteDigest, acceptDigest string, allowedIP net.IP) error {
	if err := verifyLabWebRTCSignalIdentity(value, expected, kind, sessionID, initiator, responder, inviteDigest, acceptDigest); err != nil {
		return err
	}
	_, err := stripAndValidateSRFLXCandidates(value.Description, allowedIP)
	if err != nil {
		return fmt.Errorf("candidate policy: %w", err)
	}
	return nil
}

func verifyLabWebRTCSignalIdentity(value labWebRTCSignal, expected peer.ID, kind, sessionID, initiator, responder, inviteDigest, acceptDigest string) error {
	p := value.labWebRTCSignalPayload
	if p.Schema != 1 || p.Type != kind || p.SessionID != sessionID || p.Initiator != initiator || p.Responder != responder ||
		p.Sender != expected.String() || p.InviteDigest != inviteDigest || p.AcceptDigest != acceptDigest || len(p.Description) == 0 || len(p.Description) > 48<<10 {
		return errors.New("signed WebRTC description is not bound to this Invite/Accept session")
	}
	publicKey, err := libcrypto.UnmarshalPublicKey(p.PublicKey)
	if err != nil {
		return errors.New("WebRTC description public key is invalid")
	}
	keyID, err := peer.IDFromPublicKey(publicKey)
	if err != nil || keyID != expected {
		return errors.New("WebRTC description key does not bind to the expected Peer ID")
	}
	encoded, err := json.Marshal(p)
	if err != nil {
		return err
	}
	valid, err := publicKey.Verify([]byte(labWebRTCSignalDomain+string(encoded)), value.Signature)
	if err != nil || !valid {
		return errors.New("WebRTC description signature is invalid")
	}
	return nil
}

func stripAndValidateSRFLXCandidates(sdp string, allowedIP net.IP) (string, error) {
	lines := strings.Split(sdp, "\r\n")
	kept := make([]string, 0, len(lines))
	srflx := 0
	srflxOutOfScope := 0
	for _, line := range lines {
		if !strings.HasPrefix(line, "a=candidate:") {
			kept = append(kept, line)
			continue
		}
		fields := strings.Fields(strings.TrimPrefix(line, "a="))
		if len(fields) < 8 || fields[7] != "srflx" {
			continue // Host and non-fixture candidates are not disclosed or dialed.
		}
		if !net.ParseIP(fields[4]).Equal(allowedIP) {
			srflxOutOfScope++
			continue
		}
		port := 0
		if _, err := fmt.Sscanf(fields[5], "%d", &port); err != nil || port < 1 || port > 65535 {
			return "", errors.New("server-reflexive candidate port is invalid")
		}
		srflx++
		kept = append(kept, line)
	}
	if srflx == 0 {
		if srflxOutOfScope > 0 {
			return "", errLabSRFLXOutsideScope
		}
		return "", errLabNoSRFLXCandidate
	}
	return strings.Join(kept, "\r\n"), nil
}

func labWebRTCCandidateFailureCode(err error) string {
	switch {
	case errors.Is(err, errLabNoSRFLXCandidate):
		return "candidate_srflx_missing"
	case errors.Is(err, errLabSRFLXOutsideScope):
		return "candidate_srflx_outside_fixture"
	default:
		return "candidate_policy_or_signature_invalid"
	}
}

func summarizeLabWebRTCCandidates(sdp string) labICECandidateSummary {
	values := make([]string, 0, 4)
	for _, line := range strings.Split(sdp, "\r\n") {
		if strings.HasPrefix(line, "a=candidate:") {
			values = append(values, strings.TrimPrefix(line, "a="))
		}
	}
	return summarizeLabICECandidates(values)
}

func waitWebRTCICEConnected(ctx context.Context, pc *webrtc.PeerConnection) error {
	for {
		if pc.ICEConnectionState() == webrtc.ICEConnectionStateConnected || pc.ICEConnectionState() == webrtc.ICEConnectionStateCompleted {
			return nil
		}
		if pc.ICEConnectionState() == webrtc.ICEConnectionStateFailed || pc.ICEConnectionState() == webrtc.ICEConnectionStateClosed {
			return errors.New("ICE connection failed")
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(20 * time.Millisecond):
		}
	}
}

func labDigest(value string) string {
	digest := sha256.Sum256([]byte(value))
	return hex.EncodeToString(digest[:])
}

func TestLabWebRTCSignalBindsExpectedIdentityAndCandidatePolicy(t *testing.T) {
	keyA, _, err := libcrypto.GenerateEd25519Key(nil)
	if err != nil {
		t.Fatal("generate task-local signaling identity")
	}
	idA, err := peer.IDFromPrivateKey(keyA)
	if err != nil {
		t.Fatal("derive task-local signaling Peer ID")
	}
	keyB, _, err := libcrypto.GenerateEd25519Key(nil)
	if err != nil {
		t.Fatal("generate distinct task-local signaling identity")
	}
	idB, err := peer.IDFromPrivateKey(keyB)
	if err != nil {
		t.Fatal("derive distinct task-local Peer ID")
	}
	allowed := net.ParseIP("198.18.10.2")
	description := "v=0\r\na=candidate:1 1 udp 123456 198.18.10.2 40000 typ srflx\r\n"
	signal, err := makeLabWebRTCSignal(keyA, "offer", "0123456789abcdef", idA.String(), "", "invite-digest", "", description)
	if err != nil {
		t.Fatal("sign bounded task-local description")
	}
	if err := verifyLabWebRTCSignal(signal, idA, "offer", "0123456789abcdef", idA.String(), "", "invite-digest", "", allowed); err != nil {
		t.Fatalf("valid signed candidate rejected: %v", err)
	}
	if err := verifyLabWebRTCSignal(signal, idB, "offer", "0123456789abcdef", idA.String(), "", "invite-digest", "", allowed); err == nil {
		t.Fatal("description signed by another identity was accepted")
	}
	tampered := signal
	tampered.Description += "a=sendrecv\r\n"
	if err := verifyLabWebRTCSignal(tampered, idA, "offer", "0123456789abcdef", idA.String(), "", "invite-digest", "", allowed); err == nil {
		t.Fatal("modified signed description was accepted")
	}
	if err := verifyLabWebRTCSignal(signal, idA, "offer", "0123456789abcdef", idA.String(), "", "invite-digest", "", net.ParseIP("198.18.10.3")); err == nil {
		t.Fatal("candidate outside the isolated fixture allowlist was accepted")
	} else if code := labWebRTCCandidateFailureCode(err); code != "candidate_srflx_outside_fixture" {
		t.Fatalf("unexpected sanitized outside-fixture reason: %s", code)
	}
	outOfScope := strings.Replace(description, "198.18.10.2", "198.18.10.3", 1)
	if _, err := stripAndValidateSRFLXCandidates(outOfScope, allowed); labWebRTCCandidateFailureCode(err) != "candidate_srflx_outside_fixture" {
		t.Fatal("an otherwise valid srflx candidate outside the NAT fixture was misclassified")
	}
	if _, err := stripAndValidateSRFLXCandidates("v=0\r\na=candidate:1 1 udp 123456 192.0.2.10 40000 typ host\r\n", allowed); labWebRTCCandidateFailureCode(err) != "candidate_srflx_missing" {
		t.Fatal("candidate absence was not classified separately from an outside-fixture candidate")
	}
}
