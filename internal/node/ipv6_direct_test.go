package node

import (
	"context"
	"fmt"
	"net"
	"slices"
	"testing"
	"time"

	"github.com/libp2p/go-libp2p/core/crypto"
	"github.com/libp2p/go-libp2p/core/peer"
	ma "github.com/multiformats/go-multiaddr"
)

func TestIPv6DirectEntryPointOverTCPAndQUIC(t *testing.T) {
	for _, test := range []struct {
		name      string
		listen    string
		transport string
		wantPath  string
	}{
		{name: "tcp", listen: "/ip6/::1/tcp/0", transport: "tcp", wantPath: "Direct · TCP · IPv6"},
		{name: "quic", listen: "/ip6/::1/udp/0/quic-v1", transport: "udp", wantPath: "Direct · QUIC · IPv6"},
	} {
		t.Run(test.name, func(t *testing.T) {
			if err := probeIPv6Loopback(test.transport); err != nil {
				t.Skipf("IPv6 %s loopback is unavailable: %v", test.transport, err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
			defer cancel()
			entryKey, _, err := crypto.GenerateEd25519Key(nil)
			if err != nil {
				t.Fatal(err)
			}
			entry, err := StartWithOptions(context.Background(), entryKey, Options{ListenAddresses: []string{test.listen}, Version: "test-ipv6"})
			if err != nil {
				t.Fatalf("start ordinary IPv6 entry peer: %v", err)
			}
			t.Cleanup(func() {
				if err := entry.Close(); err != nil {
					t.Errorf("close IPv6 entry peer: %v", err)
				}
			})
			entryAddress := nodeAddressForTransport(t, entry, test.transport)

			peerKey, _, err := crypto.GenerateEd25519Key(nil)
			if err != nil {
				t.Fatal(err)
			}
			joining, err := StartWithOptions(context.Background(), peerKey, Options{ListenAddresses: []string{test.listen}, BootstrapPeer: entryAddress, Version: "test-ipv6"})
			if err != nil {
				t.Fatalf("start IPv6-only joining peer: %v", err)
			}
			t.Cleanup(func() {
				if err := joining.Close(); err != nil {
					t.Errorf("close IPv6 joining peer: %v", err)
				}
			})
			if err := waitFor(8*time.Second, func() bool { return joining.Connected(entry.host.ID()) }); err != nil {
				t.Fatalf("automatic IPv6 entry connection failed: %v; bootstrap status=%+v", err, joining.Snapshot())
			}
			if slices.Contains(entry.ActiveRoles(), "bootstrap") {
				t.Fatal("ordinary IPv6 entry point unexpectedly required the Bootstrap role")
			}
			if _, err := joining.ControlState(ctx, entry.host.ID()); err != nil {
				t.Fatalf("Control Protocol over IPv6 %s: %v", test.name, err)
			}
			if _, err := joining.Ping(ctx, entry.host.ID()); err != nil {
				t.Fatalf("Ping over IPv6 %s: %v", test.name, err)
			}
			var paths []string
			for _, summary := range joining.Snapshot().KnownPeers {
				if summary.PeerID == entry.host.ID() {
					paths = summary.ActivePaths
					break
				}
			}
			if !slices.Contains(paths, test.wantPath) {
				t.Fatalf("active path = %v, want %q", paths, test.wantPath)
			}
		})
	}
}

func TestIPv4OnlyAndDualStackListeners(t *testing.T) {
	key, _, err := crypto.GenerateEd25519Key(nil)
	if err != nil {
		t.Fatal(err)
	}
	ipv4Only, err := StartWithOptions(context.Background(), key, Options{ListenAddresses: []string{"/ip4/127.0.0.1/tcp/0", "/ip4/127.0.0.1/udp/0/quic-v1"}})
	if err != nil {
		t.Fatalf("IPv4-only startup failed: %v", err)
	}
	t.Cleanup(func() {
		if err := ipv4Only.Close(); err != nil {
			t.Errorf("close IPv4-only node: %v", err)
		}
	})
	for _, address := range ipv4Only.host.Network().ListenAddresses() {
		if _, err := address.ValueForProtocol(ma.P_CIRCUIT); err == nil {
			continue
		}
		if _, err := address.ValueForProtocol(ma.P_IP4); err != nil {
			t.Fatalf("IPv4-only node exposed a non-IPv4 listener: %s", address)
		}
	}

	if err := probeIPv6Loopback("tcp"); err != nil {
		t.Skipf("IPv4-only startup passed; dual-stack check skipped because IPv6 TCP is unavailable: %v", err)
	}
	if err := probeIPv6Loopback("udp"); err != nil {
		t.Skipf("IPv4-only startup passed; dual-stack check skipped because IPv6 UDP is unavailable: %v", err)
	}
	dualKey, _, err := crypto.GenerateEd25519Key(nil)
	if err != nil {
		t.Fatal(err)
	}
	dual, err := StartWithOptions(context.Background(), dualKey, Options{ListenAddresses: []string{
		"/ip4/0.0.0.0/tcp/0", "/ip6/::/tcp/0",
		"/ip4/0.0.0.0/udp/0/quic-v1", "/ip6/::/udp/0/quic-v1",
	}})
	if err != nil {
		t.Fatalf("dual-stack wildcard startup failed: %v", err)
	}
	t.Cleanup(func() {
		if err := dual.Close(); err != nil {
			t.Errorf("close dual-stack node: %v", err)
		}
	})
	seen := map[string]bool{}
	for _, address := range dual.host.Network().ListenAddresses() {
		family := ""
		if _, err := address.ValueForProtocol(ma.P_IP4); err == nil {
			family = "ipv4"
		} else if _, err := address.ValueForProtocol(ma.P_IP6); err == nil {
			family = "ipv6"
		}
		transport := ""
		if _, err := address.ValueForProtocol(ma.P_TCP); err == nil {
			transport = "tcp"
		} else if _, err := address.ValueForProtocol(ma.P_QUIC_V1); err == nil {
			transport = "quic"
		}
		if family != "" && transport != "" {
			seen[family+"/"+transport] = true
		}
	}
	for _, expected := range []string{"ipv4/tcp", "ipv6/tcp", "ipv4/quic", "ipv6/quic"} {
		if !seen[expected] {
			t.Errorf("active dual-stack listeners missing %s: %v", expected, dual.host.Network().ListenAddresses())
		}
	}
}

func TestIPv4FallbackAfterUnavailableIPv6Candidate(t *testing.T) {
	if err := probeIPv6Loopback("tcp"); err != nil {
		t.Skipf("IPv6 TCP loopback is unavailable for the failed-first-address probe: %v", err)
	}
	closed, err := net.Listen("tcp6", "[::1]:0")
	if err != nil {
		t.Skipf("cannot reserve a closed IPv6 fallback-test port: %v", err)
	}
	closedPort := closed.Addr().(*net.TCPAddr).Port
	if err := closed.Close(); err != nil {
		t.Fatal(err)
	}
	ipv6Address := ma.StringCast(fmt.Sprintf("/ip6/::1/tcp/%d", closedPort))

	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	newIPv4Node := func() *Node {
		t.Helper()
		key, _, err := crypto.GenerateEd25519Key(nil)
		if err != nil {
			t.Fatal(err)
		}
		n, err := StartWithOptions(context.Background(), key, Options{ListenAddresses: []string{"/ip4/127.0.0.1/tcp/0"}})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if err := n.Close(); err != nil {
				t.Errorf("close IPv4 fallback node: %v", err)
			}
		})
		return n
	}
	local, remote := newIPv4Node(), newIPv4Node()
	var remoteIPv4 ma.Multiaddr
	for _, address := range remote.host.Network().ListenAddresses() {
		if _, err := address.ValueForProtocol(ma.P_IP4); err == nil {
			remoteIPv4 = address
			break
		}
	}
	if remoteIPv4 == nil {
		t.Fatal("IPv4-only target has no active IPv4 listener")
	}
	if err := local.host.Connect(ctx, peer.AddrInfo{ID: remote.host.ID(), Addrs: []ma.Multiaddr{ipv6Address, remoteIPv4}}); err != nil {
		t.Fatalf("libp2p did not fall back from unavailable IPv6 to IPv4: %v", err)
	}
	paths := activeConnectionPaths(local.host.Network().ConnsToPeer(remote.host.ID()))
	if !slices.Contains(paths, "Direct · TCP · IPv4") {
		t.Fatalf("fallback connection path = %v, want direct IPv4 TCP", paths)
	}
	if _, err := local.Ping(ctx, remote.host.ID()); err != nil {
		t.Fatalf("Ping over IPv4 fallback path: %v", err)
	}
}

func nodeAddressForTransport(t *testing.T, n *Node, transport string) string {
	t.Helper()
	for _, raw := range n.ListenAddresses() {
		address, err := ma.NewMultiaddr(raw)
		if err != nil {
			continue
		}
		if _, err := address.ValueForProtocol(ma.P_IP6); err != nil {
			continue
		}
		if transport == "tcp" {
			if _, err := address.ValueForProtocol(ma.P_TCP); err == nil {
				return raw
			}
		} else if transport == "udp" {
			if _, err := address.ValueForProtocol(ma.P_QUIC_V1); err == nil {
				return raw
			}
		}
	}
	t.Fatalf("node has no active IPv6 %s listening address: %v", transport, n.ListenAddresses())
	return ""
}

func probeIPv6Loopback(transport string) error {
	switch transport {
	case "tcp":
		listener, err := net.Listen("tcp6", "[::1]:0")
		if err != nil {
			return err
		}
		return listener.Close()
	case "udp":
		conn, err := net.ListenPacket("udp6", "[::1]:0")
		if err != nil {
			return err
		}
		return conn.Close()
	default:
		return fmt.Errorf("unknown transport %q", transport)
	}
}

func TestIPv6AddressDisplayClassifiesLivePathFamily(t *testing.T) {
	for _, test := range []struct {
		address string
		want    string
	}{
		{"/ip6/::1/udp/42001/quic-v1", "Direct · QUIC · IPv6"},
		{"/ip6/::1/tcp/42001", "Direct · TCP · IPv6"},
	} {
		address := ma.StringCast(test.address)
		if path := activeConnectionPath(address); path != test.want {
			t.Errorf("active path for %s = %q, want %q", test.address, path, test.want)
		}
	}
}
