package portmapping

import (
	"context"
	"net/netip"
	"sync"
	"testing"
	"time"

	"github.com/libp2p/go-libp2p/core/network"
	ma "github.com/multiformats/go-multiaddr"
)

type testListenNetwork struct {
	mu        sync.RWMutex
	addresses []ma.Multiaddr
	notifiees []network.Notifiee
}

func (n *testListenNetwork) ListenAddresses() []ma.Multiaddr {
	n.mu.RLock()
	defer n.mu.RUnlock()
	return append([]ma.Multiaddr(nil), n.addresses...)
}

func (n *testListenNetwork) Notify(notifiee network.Notifiee) {
	n.mu.Lock()
	n.notifiees = append(n.notifiees, notifiee)
	n.mu.Unlock()
}

func (n *testListenNetwork) StopNotify(notifiee network.Notifiee) {
	n.mu.Lock()
	defer n.mu.Unlock()
	for i, current := range n.notifiees {
		if current == notifiee {
			n.notifiees = append(n.notifiees[:i], n.notifiees[i+1:]...)
			return
		}
	}
}

type testGateway struct {
	mu         sync.Mutex
	address    netip.Addr
	protocol   Protocol
	lifetime   time.Duration
	mapErr     error
	mapCalls   []Listener
	removeCall int
	blockOnMap int
	mapStarted chan struct{}
	mapRelease chan struct{}
}

func (g *testGateway) Protocol() Protocol          { return g.protocol }
func (g *testGateway) InternalAddress() netip.Addr { return g.address }

func (g *testGateway) Map(ctx context.Context, listener Listener, _ time.Duration) (Lease, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.mapCalls = append(g.mapCalls, listener)
	if g.mapErr != nil {
		return Lease{}, g.mapErr
	}
	if g.blockOnMap == len(g.mapCalls) {
		close(g.mapStarted)
		g.mu.Unlock()
		select {
		case <-ctx.Done():
			g.mu.Lock()
			return Lease{}, ctx.Err()
		case <-g.mapRelease:
			g.mu.Lock()
		}
	}
	return Lease{Protocol: g.protocol, ExternalIP: netip.MustParseAddr("8.8.8.8"), ExternalPort: listener.InternalPort + 10, Lifetime: g.lifetime}, nil
}

func (g *testGateway) Remove(context.Context, Lease) error {
	g.mu.Lock()
	g.removeCall++
	g.mu.Unlock()
	return nil
}

func (g *testGateway) counts() (maps, removes int) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return len(g.mapCalls), g.removeCall
}

func TestManagerMapsOnlyActiveIPv4TCPAndUDPListeners(t *testing.T) {
	network := &testListenNetwork{addresses: mustAddresses(t,
		"/ip4/0.0.0.0/tcp/4001",
		"/ip4/0.0.0.0/udp/4001/quic-v1",
		"/ip4/127.0.0.1/tcp/4002",
		"/ip6/::/tcp/4003",
		"/ip4/192.0.2.1/tcp/4004",
	)}
	gateway := &testGateway{address: netip.MustParseAddr("192.168.1.4"), protocol: ProtocolNATPMP, lifetime: time.Hour}
	manager := New(context.Background(), network, func(context.Context) (Gateway, error) { return gateway, nil })
	t.Cleanup(func() { _ = manager.Close() })

	if !waitFor(func() bool { return manager.Snapshot().ActiveMappings == 2 }) {
		t.Fatalf("timed out waiting for active mappings: %+v", manager.Snapshot())
	}
	if got, _ := gateway.counts(); got != 2 {
		t.Fatalf("gateway Map called %d times, want 2", got)
	}
	for _, address := range []string{
		"/ip4/0.0.0.0/tcp/4001",
		"/ip4/0.0.0.0/udp/4001/quic-v1",
	} {
		listen := ma.StringCast(address)
		got := manager.GetMapping(listen)
		if got == nil {
			t.Fatalf("GetMapping(%s) returned nil", listen)
		}
		if address == "/ip4/0.0.0.0/udp/4001/quic-v1" && got.String() != "/ip4/8.8.8.8/udp/4011/quic-v1" {
			t.Fatalf("QUIC mapped address = %s", got)
		}
	}
	if got := manager.GetMapping(ma.StringCast("/ip4/127.0.0.1/tcp/4002")); got != nil {
		t.Fatalf("loopback listener unexpectedly mapped: %s", got)
	}
	if got := manager.GetMapping(ma.StringCast("/ip6/::/tcp/4003")); got != nil {
		t.Fatalf("IPv6 listener unexpectedly mapped: %s", got)
	}
	for _, mapping := range manager.Snapshot().Mappings {
		if mapping.Status != "mapped · unverified" {
			t.Errorf("mapping status = %q", mapping.Status)
		}
	}
}

func TestManagerRejectsPermanentLeaseAndDoesNotAdvertiseIt(t *testing.T) {
	network := &testListenNetwork{addresses: mustAddresses(t, "/ip4/0.0.0.0/tcp/4001")}
	gateway := &testGateway{address: netip.MustParseAddr("192.168.1.4"), protocol: ProtocolUPnP}
	manager := New(context.Background(), network, func(context.Context) (Gateway, error) { return gateway, nil })
	t.Cleanup(func() { _ = manager.Close() })
	if !waitFor(func() bool { return manager.Snapshot().GatewayStatus == "partial" }) {
		t.Fatalf("timed out waiting for rejected lease: %+v", manager.Snapshot())
	}
	if got := manager.Snapshot().ActiveMappings; got != 0 {
		t.Fatalf("permanent/invalid lease was retained: %d mappings", got)
	}
	if got := manager.GetMapping(ma.StringCast("/ip4/0.0.0.0/tcp/4001")); got != nil {
		t.Fatalf("invalid lease was advertised: %s", got)
	}
	if manager.Snapshot().LastError != ErrInvalidLease.Error() {
		t.Fatalf("LastError = %q", manager.Snapshot().LastError)
	}
	if _, got := gateway.counts(); got != 1 {
		t.Fatalf("invalid mapping cleanup calls = %d, want 1", got)
	}
}

func TestRefreshInvalidatesOldGenerationMappings(t *testing.T) {
	network := &testListenNetwork{addresses: mustAddresses(t, "/ip4/0.0.0.0/udp/5000/quic-v1")}
	mapStarted, mapRelease := make(chan struct{}), make(chan struct{})
	gateway := &testGateway{address: netip.MustParseAddr("192.168.1.4"), protocol: ProtocolNATPMP, lifetime: time.Hour,
		blockOnMap: 2, mapStarted: mapStarted, mapRelease: mapRelease}
	manager := New(context.Background(), network, func(context.Context) (Gateway, error) { return gateway, nil })
	t.Cleanup(func() { _ = manager.Close() })
	t.Cleanup(func() {
		select {
		case <-mapRelease:
		default:
			close(mapRelease)
		}
	})
	if !waitFor(func() bool { return manager.Snapshot().ActiveMappings == 1 }) {
		t.Fatalf("timed out waiting for initial mapping: %+v", manager.Snapshot())
	}
	manager.Refresh(4)
	select {
	case <-mapStarted:
	case <-time.After(time.Second):
		t.Fatal("refresh did not begin the replacement mapping request")
	}
	if got := manager.GetMapping(ma.StringCast("/ip4/0.0.0.0/udp/5000/quic-v1")); got != nil {
		t.Fatalf("old-generation mapping remains advertised: %s", got)
	}
	close(mapRelease)
	if !waitFor(func() bool {
		state := manager.Snapshot()
		return state.ActiveMappings == 1 && state.Mappings[0].ExpiresAt.After(time.Now())
	}) {
		t.Fatalf("timed out waiting for refreshed mapping: %+v", manager.Snapshot())
	}
	if got, _ := gateway.counts(); got < 2 {
		t.Fatalf("mapping was not recreated after network refresh: calls=%d", got)
	}
}

func TestManagerCloseRemovesOwnedLiveMappings(t *testing.T) {
	network := &testListenNetwork{addresses: mustAddresses(t, "/ip4/0.0.0.0/tcp/4001")}
	gateway := &testGateway{address: netip.MustParseAddr("192.168.1.4"), protocol: ProtocolUPnP, lifetime: time.Hour}
	manager := New(context.Background(), network, func(context.Context) (Gateway, error) { return gateway, nil })
	if !waitFor(func() bool { return manager.Snapshot().ActiveMappings == 1 }) {
		t.Fatalf("timed out waiting for mapping before close: %+v", manager.Snapshot())
	}
	if err := manager.Close(); err != nil {
		t.Fatal(err)
	}
	if _, got := gateway.counts(); got != 1 {
		t.Fatalf("removed mappings = %d, want 1", got)
	}
}

func TestManagerParentCancellationRemovesOwnedLiveMappings(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	network := &testListenNetwork{addresses: mustAddresses(t, "/ip4/0.0.0.0/udp/4001/quic-v1")}
	gateway := &testGateway{address: netip.MustParseAddr("192.168.1.4"), protocol: ProtocolNATPMP, lifetime: time.Hour}
	manager := New(ctx, network, func(context.Context) (Gateway, error) { return gateway, nil })
	if !waitFor(func() bool { return manager.Snapshot().ActiveMappings == 1 }) {
		cancel()
		t.Fatalf("timed out waiting for mapping before parent cancellation: %+v", manager.Snapshot())
	}
	cancel()
	if !waitFor(func() bool {
		_, removes := gateway.counts()
		return removes == 1
	}) {
		_ = manager.Close()
		t.Fatalf("parent cancellation did not clean up the owned mapping: snapshot=%+v", manager.Snapshot())
	}
	if err := manager.Close(); err != nil {
		t.Fatal(err)
	}
}

func mustAddresses(t *testing.T, raw ...string) []ma.Multiaddr {
	t.Helper()
	addresses := make([]ma.Multiaddr, 0, len(raw))
	for _, address := range raw {
		parsed, err := ma.NewMultiaddr(address)
		if err != nil {
			t.Fatal(err)
		}
		addresses = append(addresses, parsed)
	}
	return addresses
}

func waitFor(ready func() bool) bool {
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		if ready() {
			return true
		}
		time.Sleep(5 * time.Millisecond)
	}
	return false
}
