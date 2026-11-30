package node

import (
	"context"
	"net/netip"
	"sync"
	"testing"
	"time"

	"github.com/libp2p/go-libp2p/core/network"
	ma "github.com/multiformats/go-multiaddr"
	"github.com/pornaul/pornaul/internal/portmapping"
)

type lifecycleListenNetwork struct{ addresses []ma.Multiaddr }

func (n *lifecycleListenNetwork) ListenAddresses() []ma.Multiaddr {
	return append([]ma.Multiaddr(nil), n.addresses...)
}
func (*lifecycleListenNetwork) Notify(network.Notifiee)     {}
func (*lifecycleListenNetwork) StopNotify(network.Notifiee) {}

type lifecycleGateway struct {
	mu       sync.Mutex
	maps     int
	removals int
}

func (*lifecycleGateway) Protocol() portmapping.Protocol { return portmapping.ProtocolNATPMP }
func (*lifecycleGateway) InternalAddress() netip.Addr    { return netip.MustParseAddr("192.168.1.4") }
func (g *lifecycleGateway) Map(_ context.Context, listener portmapping.Listener, _ time.Duration) (portmapping.Lease, error) {
	g.mu.Lock()
	g.maps++
	g.mu.Unlock()
	return portmapping.Lease{Protocol: portmapping.ProtocolNATPMP, Listener: listener, ExternalIP: netip.MustParseAddr("8.8.8.8"), ExternalPort: listener.InternalPort + 10, Lifetime: time.Hour}, nil
}
func (g *lifecycleGateway) Remove(context.Context, portmapping.Lease) error {
	g.mu.Lock()
	g.removals++
	g.mu.Unlock()
	return nil
}
func (g *lifecycleGateway) counts() (maps, removals int) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.maps, g.removals
}

func TestInitialNetworkBaselineDoesNotRecreatePortMappings(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	listenAddress, err := ma.NewMultiaddr("/ip4/0.0.0.0/udp/4001/quic-v1")
	if err != nil {
		t.Fatal(err)
	}
	listenNetwork := &lifecycleListenNetwork{addresses: []ma.Multiaddr{listenAddress}}
	gateway := &lifecycleGateway{}
	manager := portmapping.New(ctx, listenNetwork, func(context.Context) (portmapping.Gateway, error) { return gateway, nil })
	t.Cleanup(func() { _ = manager.Close() })
	if err := waitFor(time.Second, func() bool {
		maps, _ := gateway.counts()
		return maps == 1 && manager.Snapshot().ActiveMappings == 1
	}); err != nil {
		t.Fatalf("initial mapping was not established: snapshot=%+v", manager.Snapshot())
	}
	before, _ := gateway.counts()

	monitor := newNetworkChangeMonitor(func(context.Context) (localNetworkSnapshot, error) {
		return localNetworkSnapshot{state: "route-selected"}, nil
	})
	participant := &Node{ctx: ctx, networkMonitor: monitor, reachability: newReachabilityManager(), portMapping: manager}
	participant.pollNetworkChange()

	if err := waitFor(250*time.Millisecond, func() bool {
		maps, _ := gateway.counts()
		return maps > before
	}); err == nil {
		t.Fatalf("initial network baseline caused a second mapping request: maps=%d snapshot=%+v", func() int { maps, _ := gateway.counts(); return maps }(), manager.Snapshot())
	}
	if got := manager.GetMapping(ma.StringCast("/ip4/0.0.0.0/udp/4001/quic-v1")); got == nil {
		t.Fatal("initial network baseline invalidated the active mapping")
	}
}
