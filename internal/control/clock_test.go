package control

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	libp2p "github.com/libp2p/go-libp2p"
	"github.com/libp2p/go-libp2p/core/crypto"
	"github.com/libp2p/go-libp2p/core/host"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/pornaul/pornaul/internal/networkclock"
)

func TestObserveTimeUsesAuthenticatedExistingConnection(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	newHost := func() host.Host {
		t.Helper()
		host, err := libp2p.New(libp2p.ListenAddrStrings("/ip4/127.0.0.1/tcp/0"), libp2p.Ping(false))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = host.Close() })
		return host
	}
	requester, responder, disconnected := newHost(), newHost(), newHost()
	requesterService := New(requester, "test", []string{"peer"})
	responderService := New(responder, "test", []string{"peer"})
	requestClock := networkclock.NewSystemSource()
	responseClock := networkclock.NewSystemSource()
	requesterService.ConfigureClock(func() (networkclock.Point, uint64) { return requestClock.Point(), 7 })
	responderService.ConfigureClock(func() (networkclock.Point, uint64) {
		point := responseClock.Point()
		point.Wall = point.Wall.Add(5 * time.Minute)
		return point, 12
	})
	if err := requester.Connect(ctx, peer.AddrInfo{ID: responder.ID(), Addrs: responder.Addrs()}); err != nil {
		t.Fatalf("establish authenticated control connection: %v", err)
	}
	exchange, err := requesterService.ObserveTime(ctx, responder.ID())
	if err != nil {
		t.Fatalf("request bounded time observation: %v", err)
	}
	if exchange.RequestID == "" || exchange.Observation.RequesterPeerID != requester.ID().String() || exchange.Observation.ResponderPeerID != responder.ID().String() {
		t.Fatalf("observation identities or request ID are missing: %+v", exchange)
	}
	if exchange.Observation.RequestNetworkGeneration != 7 || exchange.LocalNetworkGenerationReceived != 7 || exchange.Observation.ResponderGenerationStart != 12 || exchange.Observation.ResponderGenerationEnd != 12 {
		t.Fatalf("network generations were not correlated: %+v", exchange)
	}
	measurement, err := networkclock.Estimate(networkclock.Exchange{
		RequestID: exchange.RequestID, RequesterPeerID: exchange.Observation.RequesterPeerID,
		ResponderPeerID:     exchange.Observation.ResponderPeerID,
		WallSentAt:          exchange.Observation.WallSentAt,
		ResponderReceivedAt: exchange.Observation.ResponderReceivedAt,
		ResponderSentAt:     exchange.Observation.ResponderSentAt,
		LocalWallReceivedAt: exchange.LocalWallReceivedAt,
		LocalElapsedSent:    exchange.LocalElapsedSent, LocalElapsedReceived: exchange.LocalElapsedReceived,
		ResponderProcessing:            time.Duration(exchange.Observation.ResponderProcessingNS),
		RequestNetworkGeneration:       exchange.Observation.RequestNetworkGeneration,
		LocalNetworkGenerationReceived: exchange.LocalNetworkGenerationReceived,
		ResponderGenerationStart:       exchange.Observation.ResponderGenerationStart,
		ResponderGenerationEnd:         exchange.Observation.ResponderGenerationEnd,
		LocalClockEpochSent:            exchange.LocalClockEpochSent, LocalClockEpochReceived: exchange.LocalClockEpochReceived,
	}, 7)
	if err != nil {
		t.Fatalf("validate four timestamps from authenticated peers: %v", err)
	}
	if delta := measurement.Offset - 5*time.Minute; delta < -time.Second || delta > time.Second {
		t.Fatalf("measured peer-relative offset = %s, want about +5m", measurement.Offset)
	}
	before := len(requester.Network().Peers())
	if _, err := requesterService.ObserveTime(ctx, disconnected.ID()); err == nil || !strings.Contains(err.Error(), "existing authenticated connection") {
		t.Fatalf("unconnected peer should not be dialed for time: %v", err)
	}
	if after := len(requester.Network().Peers()); after != before {
		t.Fatalf("time observation unexpectedly created a connection: before=%d after=%d", before, after)
	}
}

func TestClockObservationRateAndReplayLimits(t *testing.T) {
	service := &Service{clockClientLast: make(map[peer.ID]time.Duration), clockServerLimits: make(map[peer.ID]clockRequestWindow)}
	key, _, err := crypto.GenerateEd25519Key(nil)
	if err != nil {
		t.Fatal(err)
	}
	id, err := peer.IDFromPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	if err := service.allowClockClientRequest(id, 0); err != nil {
		t.Fatal(err)
	}
	if err := service.allowClockClientRequest(id, 30*time.Second); err == nil {
		t.Fatal("per-peer outgoing cooldown was not enforced")
	}
	if err := service.allowClockClientRequest(id, timeObservationCooldown); err != nil {
		t.Fatalf("outgoing request after cooldown was rejected: %v", err)
	}

	firstID := fmt.Sprintf("%032x", 1)
	if err := service.allowClockServerRequest(id, firstID, 0); err != nil {
		t.Fatal(err)
	}
	if err := service.allowClockServerRequest(id, firstID, timeObservationCooldown/2); err == nil {
		t.Fatal("replayed request ID was accepted")
	}
	if err := service.allowClockServerRequest(id, fmt.Sprintf("%032x", 2), timeObservationCooldown/2); err == nil {
		t.Fatal("per-peer incoming cooldown was not enforced")
	}
	if err := service.allowClockServerRequest(id, fmt.Sprintf("%032x", 2), timeObservationCooldown); err != nil {
		t.Fatalf("fresh request after cooldown was rejected: %v", err)
	}

	global := &Service{clockClientLast: make(map[peer.ID]time.Duration)}
	for index := 0; index < maxTimeObservationsWindow; index++ {
		key, _, err := crypto.GenerateEd25519Key(nil)
		if err != nil {
			t.Fatal(err)
		}
		peerID, err := peer.IDFromPrivateKey(key)
		if err != nil {
			t.Fatal(err)
		}
		if err := global.allowClockClientRequest(peerID, time.Duration(index)*time.Second); err != nil {
			t.Fatalf("global request %d rejected: %v", index+1, err)
		}
	}
	key, _, err = crypto.GenerateEd25519Key(nil)
	if err != nil {
		t.Fatal(err)
	}
	ninth, err := peer.IDFromPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	if err := global.allowClockClientRequest(ninth, 8*time.Second); err == nil || !strings.Contains(err.Error(), "global") {
		t.Fatalf("global eight-per-minute limit was not enforced: %v", err)
	}
}
