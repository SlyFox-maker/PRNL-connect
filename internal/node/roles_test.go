package node

import (
	"context"
	"reflect"
	"sync"
	"testing"
	"time"

	dht "github.com/libp2p/go-libp2p-kad-dht"
	"github.com/libp2p/go-libp2p/core/crypto"
	"github.com/libp2p/go-libp2p/core/peer"
)

func TestDynamicBootstrapKeepsIdentityAndConnection(t *testing.T) {
	keyA, _, _ := crypto.GenerateEd25519Key(nil)
	keyB, _, _ := crypto.GenerateEd25519Key(nil)
	a, err := Start(keyA, []string{"/ip4/127.0.0.1/tcp/0"})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	b, err := Start(keyB, []string{"/ip4/127.0.0.1/tcp/0"})
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := b.host.Connect(ctx, peer.AddrInfo{ID: a.host.ID(), Addrs: a.host.Addrs()}); err != nil {
		t.Fatal(err)
	}
	id, addresses := a.PeerID(), a.ListenAddresses()
	originalDHT := a.dht
	initial := a.LocalControlState()
	if err := a.EnableRole(ctx, "bootstrap"); err != nil {
		t.Fatal(err)
	}
	if a.dht != originalDHT || a.dht.Mode() != dht.ModeAutoServer || !reflect.DeepEqual(a.ActiveRoles(), []string{"peer", "bootstrap"}) {
		t.Fatal("bootstrap role changed the DHT or was not declared")
	}
	if a.LocalControlState().Revision != initial.Revision+1 {
		t.Fatal("revision did not increment")
	}
	if err := a.EnableRole(ctx, "bootstrap"); err != nil {
		t.Fatal(err)
	}
	if a.LocalControlState().Revision != initial.Revision+1 {
		t.Fatal("idempotent enable changed revision")
	}
	remote, err := b.ControlState(ctx, a.host.ID())
	if err != nil || !reflect.DeepEqual(remote.Roles, []string{"peer", "bootstrap"}) {
		t.Fatalf("remote state: %#v, %v", remote, err)
	}
	if err := a.DisableRole(ctx, "bootstrap"); err != nil {
		t.Fatal(err)
	}
	if a.dht != originalDHT || a.dht.Mode() != dht.ModeAutoServer || !reflect.DeepEqual(a.ActiveRoles(), []string{"peer"}) {
		t.Fatal("bootstrap role was not disabled independently of the DHT")
	}
	if a.LocalControlState().Revision != initial.Revision+2 {
		t.Fatal("disable did not increment revision")
	}
	remote, err = b.ControlState(ctx, a.host.ID())
	if err != nil || remote.Revision != initial.Revision+2 || len(remote.Roles) != 1 {
		t.Fatalf("remote state after disable: %#v, %v", remote, err)
	}
	if a.PeerID() != id || !reflect.DeepEqual(a.ListenAddresses(), addresses) || !b.Connected(a.host.ID()) {
		t.Fatal("host identity, addresses or connection changed")
	}
	if !a.Snapshot().DHTServing || a.Snapshot().BootstrapReady {
		t.Fatal("DHT serving should remain independent of the disabled Bootstrap role")
	}
}

func TestInvalidRoleAndConcurrentIdempotence(t *testing.T) {
	key, _, _ := crypto.GenerateEd25519Key(nil)
	n, err := Start(key, []string{"/ip4/127.0.0.1/tcp/0"})
	if err != nil {
		t.Fatal(err)
	}
	defer n.Close()
	before := n.LocalControlState()
	for _, role := range []string{"relay", "exit", "unknown"} {
		if err := n.EnableRole(context.Background(), role); err == nil {
			t.Fatalf("accepted %s", role)
		}
	}
	if err := n.DisableRole(context.Background(), "peer"); err == nil {
		t.Fatal("disabled base role")
	}
	if n.LocalControlState().Revision != before.Revision {
		t.Fatal("failed change altered revision")
	}
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := n.EnableRole(context.Background(), "peer"); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if n.LocalControlState().Revision != before.Revision {
		t.Fatal("concurrent no-op altered revision")
	}
	if err := n.Close(); err != nil {
		t.Fatal(err)
	}
	if err := n.EnableRole(context.Background(), "bootstrap"); err == nil {
		t.Fatal("closed node accepted role change")
	}
	if n.LocalControlState().Revision != before.Revision {
		t.Fatal("failed transition altered revision")
	}
}
