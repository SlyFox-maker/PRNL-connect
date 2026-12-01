package node

import (
	"context"
	"errors"
	"net"
	"strings"
	"testing"
	"time"

	libp2pcrypto "github.com/libp2p/go-libp2p/core/crypto"
	"github.com/pion/stun/v3"
)

func TestExternalSTUNProviderOrderAndRussianHardDeny(t *testing.T) {
	base := externalSTUNProviders(ExternalSTUNPolicy{CustomServers: []string{"custom.example:3478", "ru@custom.ru:3478"}})
	if len(base) != 2 || base[0].address != "stun.cloudflare.com:3478" || base[1].address != "custom.example:3478" {
		t.Fatalf("unexpected default/custom provider order: %+v", base)
	}
	allowed := externalSTUNProviders(ExternalSTUNPolicy{AllowRussian: true, CustomServers: []string{"ru@custom.ru:3478"}})
	if len(allowed) != 2 || !allowed[1].russian || allowed[1].address != "custom.ru:3478" {
		t.Fatalf("Russian providers were not placed last: %+v", allowed)
	}
	denied := externalSTUNProviders(ExternalSTUNPolicy{AllowRussian: true, DenyRussian: true, CustomServers: []string{"ru@custom.ru:3478"}})
	if len(denied) != 1 {
		t.Fatalf("deny-Russian did not override allow: %+v", denied)
	}
}

func TestExternalSTUNUsesSharedQUICSocketAndKeepsObservationUnverified(t *testing.T) {
	server, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = server.Close() })
	serverDone := make(chan error, 1)
	go func() {
		_ = server.SetReadDeadline(time.Now().Add(4 * time.Second))
		buffer := make([]byte, 2048)
		n, source, err := server.ReadFromUDP(buffer)
		if err != nil {
			serverDone <- err
			return
		}
		request := stun.New()
		if err := stun.Decode(buffer[:n], request); err != nil {
			serverDone <- err
			return
		}
		if len(request.Attributes) != 0 {
			serverDone <- errors.New("minimal Binding request included unexpected attributes")
			return
		}
		response := stun.New()
		if err := response.Build(request, stun.BindingSuccess, &stun.XORMappedAddress{IP: net.IPv4(8, 8, 8, 8), Port: source.Port}); err != nil {
			serverDone <- err
			return
		}
		_, err = server.WriteToUDP(response.Raw, source)
		serverDone <- err
	}()

	key, _, err := libp2pcrypto.GenerateEd25519Key(nil)
	if err != nil {
		t.Fatal(err)
	}
	n, err := StartWithOptions(context.Background(), key, Options{ListenAddresses: []string{"/ip4/127.0.0.1/udp/0/quic-v1"}, STUNMode: "disabled", RelayMode: "disabled", DisableHolePunching: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = n.Close() })
	endpoint := server.LocalAddr().(*net.UDPAddr).String()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	err = n.performExternalSTUNWithProviders(ctx, ExternalSTUNPolicy{Mode: "manual"}, []externalSTUNProvider{{address: endpoint}, {address: endpoint}})
	if err != nil {
		t.Fatalf("one-shot external STUN probe: %v", err)
	}
	if err := <-serverDone; err != nil {
		t.Fatalf("fake local provider: %v", err)
	}
	n.externalSTUN.mu.Lock()
	var stored ExternalSTUNObservation
	for _, value := range n.externalSTUN.observations {
		stored = value
	}
	n.externalSTUN.mu.Unlock()
	if stored.Provider == "" {
		t.Fatal("external observation was not retained")
	}
	snapshot := n.externalSTUN.snapshot(time.Now(), stored.NetworkGeneration)
	if len(snapshot.Observations) != 1 {
		t.Fatalf("observations = %+v", snapshot.Observations)
	}
	observation := snapshot.Observations[0]
	if observation.Status != "observed · unverified" || !strings.Contains(observation.Endpoint, "/ip4/8.8.8.8/udp/") || observation.SocketID == "" || observation.SocketGeneration != 1 {
		t.Fatalf("unexpected shared-socket observation: %+v", observation)
	}
	if observation.ExpiresAt.Sub(observation.Checked) > externalSTUNCandidateTTL {
		t.Fatalf("external observation TTL exceeded bound: %+v", observation)
	}
	if snapshot.Requests != 1 {
		t.Fatalf("queried another provider after obtaining a fresh endpoint: %d requests", snapshot.Requests)
	}
}

func TestExternalSTUNDisabledDoesNotSendRequests(t *testing.T) {
	key, _, err := libp2pcrypto.GenerateEd25519Key(nil)
	if err != nil {
		t.Fatal(err)
	}
	n, err := StartWithOptions(context.Background(), key, Options{
		ListenAddresses: []string{"/ip4/127.0.0.1/udp/0/quic-v1"},
		STUNMode:        "disabled", RelayMode: "disabled", DisableHolePunching: true,
		ExternalSTUN: ExternalSTUNPolicy{Mode: "disabled"},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = n.Close() })
	if err := n.RequestExternalSTUN(context.Background()); err == nil || !strings.Contains(err.Error(), "disabled") {
		t.Fatalf("disabled external STUN request returned %v", err)
	}
	if got := n.Snapshot().ExternalSTUN.Requests; got != 0 {
		t.Fatalf("disabled policy sent %d external requests", got)
	}
}

func TestExternalSTUNRejectsPrivateMappedEndpoint(t *testing.T) {
	n := &Node{stunLocalSockets: []string{"/ip4/0.0.0.0/udp/1234/quic-v1"}}
	result := n.makeExternalObservation("fake", &net.UDPAddr{IP: net.IPv4(192, 168, 1, 2), Port: 1234}, time.Millisecond, 0, 0)
	if result.Status == "observed · unverified" || result.Error == "" {
		t.Fatalf("private mapped endpoint was accepted: %+v", result)
	}
}
