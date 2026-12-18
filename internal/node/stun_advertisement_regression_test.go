package node

import (
	"context"
	"testing"
	"time"

	libp2p "github.com/libp2p/go-libp2p"
	"github.com/libp2p/go-libp2p/core/host"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/multiformats/go-multiaddr"
	"github.com/pornaul/pornaul/internal/control"
)

type stunAdvertisementHost struct {
	host.Host
	addresses []multiaddr.Multiaddr
}

func (h stunAdvertisementHost) Addrs() []multiaddr.Multiaddr { return h.addresses }

func TestSTUNAdvertisementExcludesWebRTCListenerAndPreservesControl(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	ha, err := libp2p.New(libp2p.ListenAddrStrings("/ip4/127.0.0.1/udp/0/quic-v1"))
	if err != nil {
		t.Fatal(err)
	}
	defer ha.Close()
	hb, err := libp2p.New(libp2p.ListenAddrStrings("/ip4/127.0.0.1/udp/0/quic-v1"))
	if err != nil {
		t.Fatal(err)
	}
	defer hb.Close()
	serviceA := control.New(ha, "regression", []string{"peer"})
	defer serviceA.Close()
	serviceB := control.New(hb, "regression", []string{"peer"})
	defer serviceB.Close()
	// Model the public QUIC + WebRTC address set seen on the operator's helper.
	// These fixture addresses are never dialed; Control uses real local hosts.
	collector := &Node{host: stunAdvertisementHost{Host: ha, addresses: []multiaddr.Multiaddr{
		multiaddr.StringCast("/ip4/8.8.8.8/udp/4001/webrtc-direct"),
		multiaddr.StringCast("/ip4/8.8.8.8/udp/4002/quic-v1"),
	}}}
	candidates := collector.localSTUNCandidates(false)
	serviceA.SetSTUNState(control.STUNState{Supported: true, ServiceReady: true, Candidates: candidates})
	if err := hb.Connect(ctx, peer.AddrInfo{ID: ha.ID(), Addrs: ha.Addrs()}); err != nil {
		t.Fatal(err)
	}
	state, err := serviceB.Fetch(ctx, ha.ID())
	if err != nil {
		t.Fatalf("public WebRTC listener poisoned entire Control advertisement: %v", err)
	}
	if len(candidates) != 1 || candidates[0] != "/ip4/8.8.8.8/udp/4002" {
		t.Fatalf("non-STUN listener advertised as STUN: %v", candidates)
	}
	if state.Revision == 0 || len(state.Roles) == 0 || state.STUN == nil || len(state.STUN.Candidates) != 1 {
		t.Fatal("validated Control state/STUN missing")
	}
}
