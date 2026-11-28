package node

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/libp2p/go-libp2p/core/crypto"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/pornaul/pornaul/internal/control"
)

func registryTestID(t *testing.T) string {
	t.Helper()
	key, _, err := crypto.GenerateEd25519Key(nil)
	if err != nil {
		t.Fatal(err)
	}
	id, err := peer.IDFromPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	return id.String()
}

type fakeTransport struct {
	supported map[string]bool
	reachable map[string]bool
}

func (f fakeTransport) Supports(name string) bool          { return f.supported[name] }
func (f fakeTransport) CanReach(nextHop, name string) bool { return f.reachable[nextHop+"|"+name] }

func TestRegistryRoutesAlternativesAndSafety(t *testing.T) {
	local, a, b, destination := registryTestID(t), registryTestID(t), registryTestID(t), registryTestID(t)
	r := newRegistry(local)
	now := time.Now()
	r.setNeighbor(NeighborRecord{PeerID: a, Connections: map[string]int{tcpTransport: 1}, VerifiedTransports: []string{tcpTransport}})
	r.setNeighbor(NeighborRecord{PeerID: b, Connections: map[string]int{tcpTransport: 1}, VerifiedTransports: []string{tcpTransport}})
	makeAd := func(sender string, cost uint32, revision uint64) control.RouteAdvertisement {
		return control.RouteAdvertisement{Destination: destination, Advertiser: sender, Path: []string{sender, destination}, Hops: 1, Cost: cost, Plane: "control", Revision: revision, Expires: now.Add(time.Minute), State: "reachable"}
	}
	if err := r.acceptRoute(makeAd(a, 5, 1), a, tcpTransport, now); err != nil {
		t.Fatal(err)
	}
	if err := r.acceptRoute(makeAd(b, 2, 1), b, tcpTransport, now); err != nil {
		t.Fatal(err)
	}
	if len(r.routeSnapshot(now)) != 2 {
		t.Fatal("alternative routes were lost")
	}
	adapter := fakeTransport{supported: map[string]bool{tcpTransport: true}, reachable: map[string]bool{a + "|" + tcpTransport: true, b + "|" + tcpTransport: true}}
	if _, ok := r.selectRoute(destination, "control", adapter, now); ok {
		t.Fatal("selected transit without forwarding permission/service")
	}
	// Mock future forwarding services; the runtime does not enable these grants.
	r.setNeighbor(NeighborRecord{PeerID: a, Connections: map[string]int{tcpTransport: 1}, TransitControl: true})
	r.setNeighbor(NeighborRecord{PeerID: b, Connections: map[string]int{tcpTransport: 1}, TransitControl: true})
	viaA, viaB := makeAd(a, 5, 2), makeAd(b, 2, 2)
	viaA.TransitAllowed, viaB.TransitAllowed = true, true
	if err := r.acceptRoute(viaA, a, tcpTransport, now); err != nil {
		t.Fatal(err)
	}
	if err := r.acceptRoute(viaB, b, tcpTransport, now); err != nil {
		t.Fatal(err)
	}
	if route, ok := r.selectRoute(destination, "control", adapter, now); !ok || route.NextHop != b || route.Cost != 3 {
		t.Fatalf("wrong next hop: %#v, %t", route, ok)
	}
	r.removeNeighbor(b)
	if route, ok := r.selectRoute(destination, "control", adapter, now); !ok || route.NextHop != a {
		t.Fatalf("alternative next hop was not selected: %#v, %t", route, ok)
	}
	r.setNeighbor(NeighborRecord{PeerID: b, Connections: map[string]int{tcpTransport: 1}, TransitControl: true})
	// A direct destination is eligible; subsequent hops are never inferred from a transport match.
	direct := control.RouteAdvertisement{Destination: a, Advertiser: a, Path: []string{a}, Hops: 0, Cost: 1, Plane: "control", Revision: 1, Expires: now.Add(time.Minute), State: "reachable"}
	if err := r.acceptRoute(direct, a, tcpTransport, now); err != nil {
		t.Fatal(err)
	}
	if route, ok := r.selectRoute(a, "control", adapter, now); !ok || route.NextHop != a || route.LocalTransport != tcpTransport {
		t.Fatalf("direct route not selected: %#v, %t", route, ok)
	}
	r.setNeighbor(NeighborRecord{PeerID: a, Connections: map[string]int{tcpTransport: 1, "test-transport": 1}, TransitControl: true})
	if err := r.acceptRoute(direct, a, "test-transport", now); err != nil {
		t.Fatal(err)
	}
	testAdapter := fakeTransport{supported: map[string]bool{"test-transport": true}, reachable: map[string]bool{a + "|test-transport": true}}
	if route, ok := r.selectRoute(a, "control", testAdapter, now); !ok || route.LocalTransport != "test-transport" {
		t.Fatalf("compatible local transport not chosen: %#v, %t", route, ok)
	}
	if _, ok := r.selectRoute(a, "control", fakeTransport{}, now); ok {
		t.Fatal("selected unsupported transport")
	}
	if _, ok := r.selectRoute(a, "control", adapter, now.Add(2*time.Minute)); ok {
		t.Fatal("selected expired route")
	}
	loop := makeAd(a, 1, 2)
	loop.Path = []string{a, local, destination}
	loop.Hops = 2
	if err := r.acceptRoute(loop, a, tcpTransport, now); err == nil {
		t.Fatal("accepted cyclic route")
	}
	stale := makeAd(a, 3, 2)
	if err := r.acceptRoute(stale, a, tcpTransport, now); err == nil {
		t.Fatal("accepted replayed route")
	}
	r.removeNeighbor(a)
	if _, ok := r.selectRoute(a, "control", adapter, now); ok {
		t.Fatal("selected disconnected next hop")
	}
	withdraw := makeAd(b, 2, 3)
	withdraw.State = "withdrawn"
	if err := r.acceptRoute(withdraw, b, tcpTransport, now); err != nil {
		t.Fatal(err)
	}
	if len(r.routeSnapshot(now)) != 3 {
		t.Fatal("withdrawal did not remove route")
	}
}

func TestRegistryPersistenceAndRestartRevision(t *testing.T) {
	local, remote := registryTestID(t), registryTestID(t)
	r := newRegistry(local)
	now := time.Now()
	address := "/ip4/127.0.0.1/tcp/4001/p2p/" + remote
	state := control.State{PeerID: remote, Version: "0.3.3", Roles: []string{"peer"}, ListenAddresses: []string{address}, Revision: 9, Incarnation: "old"}
	if !r.observeState(state, remote, now) {
		t.Fatal("state not observed")
	}
	state.Revision = 1
	if r.observeState(state, remote, now) {
		t.Fatal("stale revision accepted")
	}
	state.Incarnation = "new"
	if !r.observeState(state, remote, now) {
		t.Fatal("new incarnation rejected")
	}
	ad := control.RouteAdvertisement{Destination: remote, Advertiser: remote, Path: []string{remote}, Hops: 0, Cost: 1, Plane: "control", Revision: 1, Expires: now.Add(time.Minute), State: "reachable"}
	if err := r.acceptRoute(ad, remote, tcpTransport, now); err != nil {
		t.Fatal(err)
	}
	withdraw := ad
	withdraw.Revision, withdraw.State = 2, "withdrawn"
	if err := r.acceptRoute(withdraw, remote, tcpTransport, now); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "profile", "network.json")
	if err := r.save(path, now); err != nil {
		t.Fatal(err)
	}
	loaded := newRegistry(local)
	if err := loaded.load(path, now); err != nil {
		t.Fatal(err)
	}
	peers := loaded.peerSnapshot()
	if len(peers) != 1 || peers[0].Confidence != "historical" || peers[0].Incarnation != "new" || !reflect.DeepEqual(peers[0].Addresses, []string{address}) {
		t.Fatalf("incorrect restored registry: %#v", peers)
	}
	if len(loaded.neighborSnapshot()) != 0 {
		t.Fatal("restored active neighbor")
	}
	if err := loaded.acceptRoute(ad, remote, tcpTransport, now); err == nil {
		t.Fatal("replayed withdrawn route after restart")
	}
	if err := os.WriteFile(path, []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := loaded.load(path, now); err == nil {
		t.Fatal("accepted corrupt registry")
	}
}

func TestCorruptRegistryIsPreserved(t *testing.T) {
	path := filepath.Join(t.TempDir(), "profile", "network.json")
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	key, _, err := crypto.GenerateEd25519Key(nil)
	if err != nil {
		t.Fatal(err)
	}
	n, err := StartWithOptions(context.Background(), key, Options{ListenAddresses: []string{"/ip4/127.0.0.1/tcp/0"}, RegistryPath: path})
	if err != nil {
		t.Fatal(err)
	}
	if n.registryLoadErr == nil {
		t.Fatal("corrupt registry was not reported")
	}
	if err := n.Close(); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil || string(data) != "{" {
		t.Fatalf("corrupt file was overwritten: %q, %v", data, err)
	}
}

func TestStatePropagationAndIndirectPeer(t *testing.T) {
	start := func() *Node {
		t.Helper()
		key, _, err := crypto.GenerateEd25519Key(nil)
		if err != nil {
			t.Fatal(err)
		}
		n, err := StartWithOptions(context.Background(), key, Options{ListenAddresses: []string{"/ip4/127.0.0.1/tcp/0"}, Version: "0.3.3"})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = n.Close() })
		return n
	}
	a, c := start(), start()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := c.host.Connect(ctx, peer.AddrInfo{ID: a.host.ID(), Addrs: a.host.Addrs()}); err != nil {
		t.Fatal(err)
	}
	if _, err := a.ControlState(ctx, c.host.ID()); err != nil {
		t.Fatal(err)
	}
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	b := start()
	if err := b.host.Connect(ctx, peer.AddrInfo{ID: a.host.ID(), Addrs: a.host.Addrs()}); err != nil {
		t.Fatal(err)
	}
	if err := a.control.Sync(ctx, b.host.ID()); err != nil {
		t.Fatal(err)
	}
	if err := waitFor(5*time.Second, func() bool {
		for _, record := range b.RegistryPeers() {
			if record.PeerID == c.PeerID() && record.Confidence == "indirect" {
				return true
			}
		}
		return false
	}); err != nil {
		t.Fatal("indirect peer was not propagated")
	}
	if err := a.EnableRole(ctx, "bootstrap"); err != nil {
		t.Fatal(err)
	}
	if err := waitFor(5*time.Second, func() bool {
		state, ok := b.CachedControlState(a.host.ID())
		return ok && state.Revision == 2 && reflect.DeepEqual(state.Roles, []string{"peer", "bootstrap"})
	}); err != nil {
		t.Fatal("role change was not propagated")
	}
	if len(b.Neighbors()) == 0 {
		t.Fatal("direct neighbor not recorded")
	}
}

func TestRouteSnapshotDistinguishesDirectUnavailableAndStale(t *testing.T) {
	start := func() *Node {
		t.Helper()
		key, _, err := crypto.GenerateEd25519Key(nil)
		if err != nil {
			t.Fatal(err)
		}
		n, err := Start(key, []string{"/ip4/127.0.0.1/tcp/0"})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = n.Close() })
		return n
	}
	a, b := start(), start()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := b.host.Connect(ctx, peer.AddrInfo{ID: a.host.ID(), Addrs: a.host.Addrs()}); err != nil {
		t.Fatal(err)
	}
	if err := b.control.Sync(ctx, a.host.ID()); err != nil {
		t.Fatal(err)
	}
	statusFor := func() string {
		for _, entry := range a.Snapshot().Routes {
			if entry.Route.Destination == b.PeerID() {
				return entry.Status
			}
		}
		return ""
	}
	if err := waitFor(5*time.Second, func() bool { return statusFor() == "direct" }); err != nil {
		t.Fatalf("direct route missing: %s", statusFor())
	}
	if !a.Snapshot().ControlReady {
		t.Fatal("Control Protocol handler not reported as active")
	}
	if err := b.Close(); err != nil {
		t.Fatal(err)
	}
	if err := waitFor(5*time.Second, func() bool { return statusFor() == "unavailable" }); err != nil {
		t.Fatalf("disconnected route not marked unavailable: %s", statusFor())
	}
	a.registry.mu.Lock()
	for key, route := range a.registry.routes {
		if route.Destination == b.PeerID() {
			route.Expires = time.Now().Add(-time.Second)
			a.registry.routes[key] = route
		}
	}
	a.registry.mu.Unlock()
	if got := statusFor(); got != "stale" {
		t.Fatalf("expired route status = %q", got)
	}
}
