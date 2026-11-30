package config_test

import (
	"context"
	"testing"

	"github.com/libp2p/go-libp2p/core/crypto"
	"github.com/multiformats/go-multiaddr"
	"github.com/pornaul/pornaul/internal/config"
	"github.com/pornaul/pornaul/internal/node"
)

func TestAssignedPeerQUICPortCanBeReusedAfterRestart(t *testing.T) {
	key, _, err := crypto.GenerateEd25519Key(nil)
	if err != nil {
		t.Fatal(err)
	}
	configured := []string{"/ip4/127.0.0.1/udp/0/quic-v1"}
	first, err := node.StartWithOptions(context.Background(), key, node.Options{ListenAddresses: configured})
	if err != nil {
		t.Fatal(err)
	}
	active := first.Snapshot().ListeningAddresses
	preferred := config.AssignedUDPListenAddresses(configured, active, first.PeerID())
	if len(preferred) != 1 {
		_ = first.Close()
		t.Fatalf("assigned UDP address was not captured: active=%v preferred=%v", active, preferred)
	}
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	listen, used := config.ApplyPreferredUDPListenAddresses(configured, preferred)
	if !used || len(listen) != 1 {
		t.Fatalf("saved UDP port was not applied: listen=%v used=%t", listen, used)
	}
	second, err := node.StartWithOptions(context.Background(), key, node.Options{ListenAddresses: listen})
	if err != nil {
		t.Fatalf("restart with saved UDP port: %v", err)
	}
	defer second.Close()
	want, _ := multiaddr.NewMultiaddr(preferred[0])
	wantPort, _ := want.ValueForProtocol(multiaddr.P_UDP)
	found := false
	for _, raw := range second.Snapshot().ListeningAddresses {
		address, err := multiaddr.NewMultiaddr(raw)
		if err != nil {
			continue
		}
		port, _ := address.ValueForProtocol(multiaddr.P_UDP)
		if port == wantPort {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("peer did not restore its prior UDP port %s: %v", wantPort, second.Snapshot().ListeningAddresses)
	}
}
