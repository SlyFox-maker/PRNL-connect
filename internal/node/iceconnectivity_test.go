package node

import (
	"context"
	"net"
	"testing"
	"time"

	"github.com/libp2p/go-libp2p/core/crypto"
	ma "github.com/multiformats/go-multiaddr"
	ice "github.com/pion/ice/v4"
	"github.com/pornaul/pornaul/internal/iceconnectivity"
)

func TestICEChecksShareLibp2pQUICSocketWhileQUICAndPRNLSTUNContinue(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	newNode := func() *Node {
		t.Helper()
		key, _, err := crypto.GenerateEd25519Key(nil)
		if err != nil {
			t.Fatal(err)
		}
		n, err := StartWithOptions(context.Background(), key, Options{
			ListenAddresses: []string{"/ip4/127.0.0.1/udp/0/quic-v1"},
			PortMappingMode: "disabled", RelayMode: "disabled", STUNMode: "enabled",
			ExternalSTUN: ExternalSTUNPolicy{Mode: "disabled"}, DisableHolePunching: true,
		})
		if err != nil {
			t.Fatalf("start task-owned QUIC node: %v", err)
		}
		t.Cleanup(func() {
			if err := n.Close(); err != nil {
				t.Errorf("close task-owned QUIC node: %v", err)
			}
		})
		if n.stun == nil {
			t.Fatal("shared QUIC socket dispatcher is unavailable")
		}
		return n
	}
	first, second := newNode(), newNode()
	addQUICPeerAddresses(t, first, second)
	addQUICPeerAddresses(t, second, first)
	if err := first.Connect(ctx, second.host.ID()); err != nil {
		t.Fatalf("establish ordinary authenticated QUIC path: %v", err)
	}
	if err := second.Connect(ctx, first.host.ID()); err != nil {
		t.Fatalf("establish reverse ordinary authenticated QUIC path: %v", err)
	}
	if _, err := first.Ping(ctx, second.host.ID()); err != nil {
		t.Fatalf("baseline QUIC Ping failed: %v", err)
	}
	firstSocket, err := first.stun.LocalAddr(0)
	if err != nil {
		t.Fatal(err)
	}
	secondSocket, err := second.stun.LocalAddr(0)
	if err != nil {
		t.Fatal(err)
	}
	firstUDP, firstOK := firstSocket.(*net.UDPAddr)
	secondUDP, secondOK := secondSocket.(*net.UDPAddr)
	if !firstOK || !secondOK {
		t.Fatalf("unexpected shared UDP endpoints: first=%T second=%T", firstSocket, secondSocket)
	}
	firstICE, err := iceconnectivity.New(ctx, iceconnectivity.Config{
		Service: first.stun, Socket: 0, NetworkGeneration: first.stun.NetworkGeneration(), Role: iceconnectivity.RoleControlling,
		ValidateRemoteCandidate: func(ice.Candidate) error { return nil },
	})
	if err != nil {
		t.Fatalf("create first shared-socket ICE agent: %v", err)
	}
	t.Cleanup(func() { _ = firstICE.Close() })
	secondICE, err := iceconnectivity.New(ctx, iceconnectivity.Config{
		Service: second.stun, Socket: 0, NetworkGeneration: second.stun.NetworkGeneration(), Role: iceconnectivity.RoleControlling,
		ValidateRemoteCandidate: func(ice.Candidate) error { return nil },
	})
	if err != nil {
		t.Fatalf("create second shared-socket ICE agent: %v", err)
	}
	t.Cleanup(func() { _ = secondICE.Close() })
	firstParams, err := firstICE.Gather(ctx)
	if err != nil {
		t.Fatal(err)
	}
	secondParams, err := secondICE.Gather(ctx)
	if err != nil {
		t.Fatal(err)
	}

	pingCtx, stopPings := context.WithCancel(ctx)
	pingResults := make(chan error, 1)
	pings := make(chan int, 1)
	pingAttemptStarted := make(chan struct{})
	go func() {
		count := 0
		for pingCtx.Err() == nil {
			if count == 0 {
				close(pingAttemptStarted)
			}
			if _, err := first.Ping(pingCtx, second.host.ID()); err != nil {
				if pingCtx.Err() == nil {
					pingResults <- err
				}
				pings <- count
				return
			}
			count++
			time.Sleep(5 * time.Millisecond)
		}
		pings <- count
	}()
	select {
	case <-pingAttemptStarted:
	case <-ctx.Done():
		t.Fatal("libp2p Ping did not start before ICE checks")
	}
	probeResults := make(chan error, 2)
	go func() {
		_, _, err := first.stun.Probe(ctx, 0, secondUDP)
		probeResults <- err
	}()
	go func() {
		_, _, err := second.stun.Probe(ctx, 0, firstUDP)
		probeResults <- err
	}()
	firstResult := make(chan error, 1)
	secondResult := make(chan error, 1)
	go func() {
		_, err := firstICE.Connect(ctx, secondParams)
		firstResult <- err
	}()
	go func() {
		_, err := secondICE.Connect(ctx, firstParams)
		secondResult <- err
	}()
	if err := <-firstResult; err != nil {
		stopPings()
		t.Fatalf("first ICE candidate-pair nomination failed: %v", err)
	}
	if err := <-secondResult; err != nil {
		stopPings()
		t.Fatalf("second ICE candidate-pair nomination failed: %v", err)
	}
	stopPings()
	if count := <-pings; count == 0 {
		t.Fatal("no libp2p Ping completed while ICE checks shared the QUIC socket")
	}
	select {
	case err := <-pingResults:
		t.Fatalf("libp2p QUIC Ping failed during ICE checks: %v", err)
	default:
	}
	for range 2 {
		if err := <-probeResults; err != nil {
			t.Fatalf("PRNL STUN probe failed during ICE and QUIC traffic: %v", err)
		}
	}
	if _, err := first.Ping(ctx, second.host.ID()); err != nil {
		t.Fatalf("QUIC Ping failed after ICE nomination: %v", err)
	}
	if _, err := second.Ping(ctx, first.host.ID()); err != nil {
		t.Fatalf("reverse QUIC Ping failed after ICE nomination: %v", err)
	}
}

func addQUICPeerAddresses(t *testing.T, destination, remote *Node) {
	t.Helper()
	var addresses []ma.Multiaddr
	for _, address := range remote.host.Network().ListenAddresses() {
		if _, err := address.ValueForProtocol(ma.P_QUIC_V1); err != nil {
			continue
		}
		addresses = append(addresses, address)
	}
	if len(addresses) == 0 {
		t.Fatal("remote QUIC node has no listen address")
	}
	destination.host.Peerstore().AddAddrs(remote.host.ID(), addresses, time.Minute)
}
