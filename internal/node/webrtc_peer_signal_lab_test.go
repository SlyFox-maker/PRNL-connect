//go:build pornaul_lab && linux

package node

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	libp2p "github.com/libp2p/go-libp2p"
	libcrypto "github.com/libp2p/go-libp2p/core/crypto"
	"github.com/libp2p/go-libp2p/core/host"
	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/libp2p/go-libp2p/core/peerstore"
	"github.com/libp2p/go-libp2p/core/protocol"
	"github.com/pion/webrtc/v4"
	"github.com/pornaul/pornaul/internal/invite"
)

const (
	labSignalProtocol       protocol.ID = "/prnl/lab-webrtc-signal/1.0.0"
	labSignalMessageMax                 = 64 << 10
	labSignalDescriptionMax             = 48 << 10
)

func TestLabWebRTCSignalThroughTemporaryPeerAndSurvivesPeerLoss(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 18*time.Second)
	defer cancel()

	newHost := func() (host.Host, libcrypto.PrivKey) {
		t.Helper()
		key, _, err := libcrypto.GenerateEd25519Key(nil)
		if err != nil {
			t.Fatal("generate test identity")
		}
		h, err := libp2p.New(libp2p.Identity(key), libp2p.ListenAddrStrings("/ip4/127.0.0.1/tcp/0"), libp2p.DisableRelay())
		if err != nil {
			t.Fatal("start task-owned signaling host")
		}
		return h, key
	}
	a, keyA := newHost()
	b, keyB := newHost()
	coordinator, _ := newHost()
	t.Cleanup(func() { _ = a.Close() })
	t.Cleanup(func() { _ = b.Close() })
	t.Cleanup(func() { _ = coordinator.Close() })
	idA, idB, idCoordinator := a.ID(), b.ID(), coordinator.ID()
	if idA == idB || idA == idCoordinator || idB == idCoordinator {
		t.Fatal("test peers must have distinct identities")
	}
	inviteURI, err := labWebRTCInviteV6(keyA)
	if err != nil {
		t.Fatalf("create production-format signed Invite v6: %v", err)
	}
	inviteMessage, err := invite.ParseInteractiveInviteV6URI(inviteURI)
	if err != nil || inviteMessage.Initiator != idA.String() {
		t.Fatal("parse task-owned production Invite v6")
	}
	if _, err := labWebRTCAcceptV6(keyB, inviteURI, idCoordinator, idB); err == nil {
		t.Fatal("v6 Accept was created without confirming the full Invite signer identity")
	}
	acceptURI, err := labWebRTCAcceptV6(keyB, inviteURI, idA, idB)
	if err != nil {
		t.Fatal("create consented production-format signed Accept v6")
	}
	acceptMessage, err := invite.ParseInteractiveAcceptV6URI(acceptURI)
	if err != nil || invite.VerifyInteractiveAcceptV6(acceptMessage, inviteURI) != nil || acceptMessage.Responder != idB.String() {
		t.Fatal("verify task-owned signed Accept v6 against the exact Invite")
	}
	coreV5Accept, err := invite.ParseInteractiveAcceptV5URI(acceptMessage.CoreAcceptURI)
	if err != nil {
		t.Fatal("parse signed v5 transcript carried by Accept v6")
	}
	coreV4Accept, err := invite.ParseInteractiveAcceptV4URI(coreV5Accept.CoreAcceptURI)
	if err != nil || !coreV4Accept.Consent || coreV4Accept.Responder != idB.String() {
		t.Fatal("v6 signaling session did not retain the signed v4 consent and responder identity")
	}
	sessionID := inviteMessage.SessionID
	inviteDigest, acceptDigest := invite.InteractiveV5Digest(inviteURI), invite.InteractiveV5Digest(acceptURI)
	for _, h := range []host.Host{a, b, coordinator} {
		for _, target := range []host.Host{a, b, coordinator} {
			if h.ID() != target.ID() {
				h.Peerstore().AddAddrs(target.ID(), target.Addrs(), peerstore.PermanentAddrTTL)
			}
		}
	}
	for _, endpoint := range []host.Host{a, b} {
		if err := endpoint.Connect(ctx, peer.AddrInfo{ID: idCoordinator, Addrs: coordinator.Addrs()}); err != nil {
			t.Fatal("connect to task-owned temporary coordinator")
		}
	}
	if err := coordinator.Connect(ctx, peer.AddrInfo{ID: idA, Addrs: a.Addrs()}); err != nil {
		t.Fatal("coordinator connect to inviter")
	}
	if err := coordinator.Connect(ctx, peer.AddrInfo{ID: idB, Addrs: b.Addrs()}); err != nil {
		t.Fatal("coordinator connect to invitee")
	}
	if len(a.Network().ConnsToPeer(idB)) != 0 || len(b.Network().ConnsToPeer(idA)) != 0 {
		t.Fatal("target peers unexpectedly have a direct libp2p connection")
	}

	answerAtA := make(chan labWebRTCSignal, 1)
	offerAtB := make(chan labWebRTCSignal, 1)
	channelAtB := make(chan *webrtc.DataChannel, 1)
	handlerErr := make(chan error, 4)
	installReceiver := func(h host.Host, wantSender peer.ID, wantType string, destination chan<- labWebRTCSignal) {
		h.SetStreamHandler(labSignalProtocol, func(stream network.Stream) {
			defer stream.Close()
			if stream.Conn().RemotePeer() != idCoordinator {
				handlerErr <- errors.New("signal was not received from the authorized temporary peer")
				return
			}
			message, err := readLabSignalFrame(stream)
			if err != nil {
				handlerErr <- err
				return
			}
			var signal labWebRTCSignal
			if err := json.Unmarshal(message, &signal); err != nil {
				handlerErr <- errors.New("malformed bounded signal")
				return
			}
			if err := verifyLabWebRTCSignalIdentity(signal, wantSender, wantType, sessionID,
				idA.String(), idB.String(), inviteDigest, acceptDigest); err != nil {
				handlerErr <- errors.New("forwarded signal identity or session binding failed")
				return
			}
			if err := validateLabLoopbackWebRTCSDP(signal.Description); err != nil {
				handlerErr <- errors.New("forwarded signal candidate policy failed")
				return
			}
			select {
			case destination <- signal:
			default:
				handlerErr <- errors.New("duplicate signal exceeded the one-message receiver bound")
			}
		})
	}
	installReceiver(a, idB, "answer", answerAtA)
	installReceiver(b, idA, "offer", offerAtB)

	grantDeadline := time.Now().Add(12 * time.Second)
	var grantMu sync.Mutex
	seen := map[string]bool{}
	coordinator.SetStreamHandler(labSignalProtocol, func(in network.Stream) {
		defer in.Close()
		if time.Now().After(grantDeadline) {
			handlerErr <- errors.New("volatile session grant expired")
			return
		}
		if err := in.SetDeadline(grantDeadline); err != nil {
			handlerErr <- err
			return
		}
		body, err := readLabSignalFrame(in)
		if err != nil {
			handlerErr <- err
			return
		}
		var signal labWebRTCSignal
		if err := json.Unmarshal(body, &signal); err != nil {
			handlerErr <- errors.New("malformed bounded signal")
			return
		}
		sender := in.Conn().RemotePeer()
		var expectedSender, recipient peer.ID
		switch signal.Type {
		case "offer":
			expectedSender, recipient = idA, idB
		case "answer":
			expectedSender, recipient = idB, idA
		default:
			handlerErr <- errors.New("unrecognized signal type")
			return
		}
		if sender != expectedSender || signal.Sender != sender.String() ||
			verifyLabWebRTCSignalIdentity(signal, expectedSender, signal.Type, sessionID,
				idA.String(), idB.String(), inviteDigest, acceptDigest) != nil ||
			validateLabLoopbackWebRTCSDP(signal.Description) != nil {
			handlerErr <- errors.New("session grant rejected sender, signature, or candidate set")
			return
		}
		grantMu.Lock()
		if seen[signal.Type] {
			grantMu.Unlock()
			handlerErr <- errors.New("session grant rejected replayed signal")
			return
		}
		seen[signal.Type] = true
		grantMu.Unlock()
		out, err := coordinator.NewStream(ctx, recipient, labSignalProtocol)
		if err == nil {
			err = writeLabSignalFrame(out, body)
			_ = out.Close()
		}
		if err != nil {
			handlerErr <- errors.New("authorized coordinator could not forward bounded signal")
		}
	})

	api := loopbackOnlyWebRTCAPI()
	pcA, err := api.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		t.Fatal("create local WebRTC offer peer")
	}
	defer pcA.Close()
	pcB, err := api.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		t.Fatal("create local WebRTC answer peer")
	}
	defer pcB.Close()

	openedA, openedB := make(chan struct{}, 1), make(chan struct{}, 1)
	messageAtA, messageAtB := make(chan string, 4), make(chan string, 4)
	channelA, err := pcA.CreateDataChannel("lab-signal", nil)
	if err != nil {
		t.Fatal("create bounded test DataChannel")
	}
	channelA.OnOpen(func() { openedA <- struct{}{} })
	channelA.OnMessage(func(message webrtc.DataChannelMessage) {
		if len(message.Data) <= 64 {
			messageAtA <- string(message.Data)
		}
	})
	pcB.OnDataChannel(func(channel *webrtc.DataChannel) {
		select {
		case channelAtB <- channel:
		default:
		}
		channel.OnOpen(func() { openedB <- struct{}{} })
		channel.OnMessage(func(message webrtc.DataChannelMessage) {
			if len(message.Data) <= 64 {
				messageAtB <- string(message.Data)
			}
		})
	})

	offer, err := pcA.CreateOffer(nil)
	if err != nil {
		t.Fatal("create WebRTC offer")
	}
	localOffer, err := gatherLoopbackDescription(ctx, pcA, offer)
	if err != nil {
		t.Fatal("gather loopback-only offer")
	}
	offerSignal, err := makeLabWebRTCSignal(keyA, "offer", sessionID, idA.String(), idB.String(),
		inviteDigest, acceptDigest, localOffer)
	if err != nil {
		t.Fatal("sign session-bound offer")
	}
	if err := sendLabSignal(ctx, a, idCoordinator, offerSignal); err != nil {
		t.Fatal("send bounded offer via authenticated temporary peer")
	}
	forwardedOffer := receiveLabSignal(t, ctx, offerAtB, handlerErr)
	if err := pcB.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeOffer, SDP: forwardedOffer.Description}); err != nil {
		t.Fatal("apply forwarded offer")
	}
	answer, err := pcB.CreateAnswer(nil)
	if err != nil {
		t.Fatal("create WebRTC answer")
	}
	localAnswer, err := gatherLoopbackDescription(ctx, pcB, answer)
	if err != nil {
		t.Fatal("gather loopback-only answer")
	}
	answerSignal, err := makeLabWebRTCSignal(keyB, "answer", sessionID, idA.String(), idB.String(),
		inviteDigest, acceptDigest, localAnswer)
	if err != nil {
		t.Fatal("sign session-bound answer")
	}
	if err := sendLabSignal(ctx, b, idCoordinator, answerSignal); err != nil {
		t.Fatal("send bounded answer via authenticated temporary peer")
	}
	forwardedAnswer := receiveLabSignal(t, ctx, answerAtA, handlerErr)
	if err := pcA.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeAnswer, SDP: forwardedAnswer.Description}); err != nil {
		t.Fatal("apply forwarded answer")
	}
	if err := waitWebRTCICEConnected(ctx, pcA); err != nil {
		t.Fatal("loopback DataChannel did not connect")
	}
	remoteChannel := waitLabRemoteDataChannel(t, ctx, channelAtB, handlerErr)
	waitLabSignal(t, ctx, openedA, handlerErr)
	waitLabSignal(t, ctx, openedB, handlerErr)
	if len(a.Network().ConnsToPeer(idB)) != 0 || len(b.Network().ConnsToPeer(idA)) != 0 {
		t.Fatal("DataChannel test unexpectedly established a target libp2p host connection")
	}
	assertLabDataChannelMessage(t, ctx, channelA, "before-coordinator-close", messageAtB)
	if err := sendLabSignal(ctx, a, idCoordinator, offerSignal); err != nil {
		t.Fatal("send bounded replay control")
	}
	select {
	case err := <-handlerErr:
		if err.Error() != "session grant rejected replayed signal" {
			t.Fatal("coordinator did not reject replay as expected")
		}
	case <-ctx.Done():
		t.Fatal("coordinator did not reject replayed session signal")
	}

	_ = coordinator.Close()
	waitForLabHostPeerDisconnect(t, ctx, a, idCoordinator)
	waitForLabHostPeerDisconnect(t, ctx, b, idCoordinator)
	assertLabDataChannelMessage(t, ctx, channelA, "after-coordinator-close-a", messageAtB)
	assertLabDataChannelMessage(t, ctx, remoteChannel, "after-coordinator-close-b", messageAtA)
}

// These helpers build the production v6 envelope around the existing signed
// v5 transcript. The explicit full-Peer-ID check models the consent gate before
// a responder creates its signed Accept; no v5-only session is used by this
// signaling experiment.
func labWebRTCInviteV6(key libcrypto.PrivKey) (string, error) {
	coreV5URI, err := labWebRTCInviteV5(key)
	if err != nil {
		return "", err
	}
	value, err := invite.NewInteractiveInviteV6(key, coreV5URI, nil)
	if err != nil {
		return "", err
	}
	return invite.FormatInteractiveInviteV6URI(value)
}

func labWebRTCAcceptV6(key libcrypto.PrivKey, inviteURI string, confirmedInitiator, localID peer.ID) (string, error) {
	outer, err := invite.ParseInteractiveInviteV6URI(inviteURI)
	if err != nil {
		return "", err
	}
	if confirmedInitiator == "" || confirmedInitiator.String() != outer.Initiator {
		return "", errors.New("full v6 Invite signer Peer ID was not confirmed")
	}
	coreAcceptURI, err := labWebRTCAcceptV5(key, outer.CoreInviteURI, localID)
	if err != nil {
		return "", err
	}
	value, err := invite.NewInteractiveAcceptV6(key, inviteURI, coreAcceptURI, nil)
	if err != nil {
		return "", err
	}
	return invite.FormatInteractiveAcceptV6URI(value, inviteURI)
}

func loopbackOnlyWebRTCAPI() *webrtc.API {
	settings := webrtc.SettingEngine{}
	settings.SetIncludeLoopbackCandidate(true)
	settings.SetNetworkTypes([]webrtc.NetworkType{webrtc.NetworkTypeUDP4})
	settings.SetIPFilter(func(ip net.IP) bool { return ip.IsLoopback() })
	return webrtc.NewAPI(webrtc.WithSettingEngine(settings))
}

func validateLabLoopbackWebRTCSDP(sdp string) error {
	if len(sdp) == 0 || len(sdp) > labSignalDescriptionMax {
		return errors.New("description exceeds bound")
	}
	count := 0
	for _, line := range strings.Split(sdp, "\r\n") {
		if !strings.HasPrefix(line, "a=candidate:") {
			continue
		}
		fields := strings.Fields(strings.TrimPrefix(line, "a="))
		if len(fields) < 8 || fields[7] != "host" || !net.ParseIP(fields[4]).IsLoopback() {
			return errors.New("non-loopback or non-host candidate")
		}
		count++
	}
	if count == 0 {
		return errors.New("description has no loopback host candidate")
	}
	return nil
}

func gatherLoopbackDescription(ctx context.Context, pc *webrtc.PeerConnection, description webrtc.SessionDescription) (string, error) {
	gathered := webrtc.GatheringCompletePromise(pc)
	if err := pc.SetLocalDescription(description); err != nil {
		return "", err
	}
	select {
	case <-gathered:
	case <-ctx.Done():
		return "", ctx.Err()
	}
	local := pc.LocalDescription()
	if local == nil || local.Type == webrtc.SDPTypeRollback {
		return "", errors.New("local description missing")
	}
	if err := validateLabLoopbackWebRTCSDP(local.SDP); err != nil {
		return "", err
	}
	return local.SDP, nil
}

func writeLabSignalFrame(writer io.Writer, payload []byte) error {
	if len(payload) == 0 || len(payload) > labSignalMessageMax {
		return errors.New("signal frame outside bound")
	}
	var header [4]byte
	binary.BigEndian.PutUint32(header[:], uint32(len(payload)))
	if _, err := io.Copy(writer, bytes.NewReader(header[:])); err != nil {
		return err
	}
	_, err := io.Copy(writer, bytes.NewReader(payload))
	return err
}

func readLabSignalFrame(reader io.Reader) ([]byte, error) {
	var header [4]byte
	if _, err := io.ReadFull(reader, header[:]); err != nil {
		return nil, err
	}
	size := binary.BigEndian.Uint32(header[:])
	if size == 0 || size > labSignalMessageMax {
		return nil, errors.New("signal frame outside bound")
	}
	body := make([]byte, int(size))
	_, err := io.ReadFull(reader, body)
	return body, err
}

func sendLabSignal(ctx context.Context, sender host.Host, coordinator peer.ID, signal labWebRTCSignal) error {
	body, err := json.Marshal(signal)
	if err != nil || len(body) > labSignalMessageMax {
		return errors.New("signed signal exceeds bound")
	}
	stream, err := sender.NewStream(ctx, coordinator, labSignalProtocol)
	if err != nil {
		return err
	}
	defer stream.Close()
	if err := stream.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		return err
	}
	return writeLabSignalFrame(stream, body)
}

func receiveLabSignal(t *testing.T, ctx context.Context, messages <-chan labWebRTCSignal, failures <-chan error) labWebRTCSignal {
	t.Helper()
	select {
	case message := <-messages:
		return message
	case err := <-failures:
		t.Fatalf("temporary signal path rejected the message: %v", err)
	case <-ctx.Done():
		t.Fatal("timed out waiting for forwarded WebRTC signal")
	}
	return labWebRTCSignal{}
}

func waitLabSignal(t *testing.T, ctx context.Context, ready <-chan struct{}, failures <-chan error) {
	t.Helper()
	select {
	case <-ready:
	case err := <-failures:
		t.Fatalf("temporary signal path failed: %v", err)
	case <-ctx.Done():
		t.Fatal("timed out waiting for DataChannel open")
	}
}

func assertLabDataChannelMessage(t *testing.T, ctx context.Context, channel *webrtc.DataChannel, message string, received <-chan string) {
	t.Helper()
	if err := channel.SendText(message); err != nil {
		t.Fatal("send bounded DataChannel marker")
	}
	select {
	case got := <-received:
		if got != message {
			t.Fatal("DataChannel marker changed")
		}
	case <-ctx.Done():
		t.Fatal("DataChannel did not carry marker")
	}
}

func waitLabRemoteDataChannel(t *testing.T, ctx context.Context, channels <-chan *webrtc.DataChannel, failures <-chan error) *webrtc.DataChannel {
	t.Helper()
	select {
	case channel := <-channels:
		return channel
	case err := <-failures:
		t.Fatalf("temporary signal path failed: %v", err)
	case <-ctx.Done():
		t.Fatal("remote DataChannel was not created")
	}
	return nil
}

func waitForLabHostPeerDisconnect(t *testing.T, ctx context.Context, h host.Host, peerID peer.ID) {
	t.Helper()
	for len(h.Network().ConnsToPeer(peerID)) != 0 {
		select {
		case <-ctx.Done():
			t.Fatal("temporary coordinator connection remained active")
		case <-time.After(20 * time.Millisecond):
		}
	}
}
