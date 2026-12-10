package config

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/libp2p/go-libp2p/core/crypto"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/pornaul/pornaul/internal/control"
	"github.com/pornaul/pornaul/internal/node"
)

const networkTestPeerID = "12D3KooWJ5Hh5N5hYkmjSb2yQx4NK5XGt4sZ1Y5y1Y9Jx6t6g4xV"

func TestPortableProtocolMetadataMatchesCore(t *testing.T) {
	if DHTProtocolPrefix != node.DHTProtocolPrefix || DiscoveryNamespace != node.DiscoveryNamespace || ControlProtocol != string(control.ProtocolID) {
		t.Fatalf("portable network parameters diverged from the core: dht=%q discovery=%q control=%q", DHTProtocolPrefix, DiscoveryNamespace, ControlProtocol)
	}
}

func TestPortableNetworkConfigRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "network.json")
	want := DefaultNetworkConfig([]string{"/ip4/203.0.113.7/tcp/4001/p2p/" + networkTestPeerID})
	if err := WriteNetworkConfig(path, want); err != nil {
		t.Fatal(err)
	}
	got, err := ReadNetworkConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("round trip = %#v, want %#v", got, want)
	}
	if err := WriteNetworkConfig(path, want); err == nil {
		t.Fatal("export replaced an existing invitation")
	}
}

func TestPortableNetworkConfigRejectsSecretsAndIncompatibleProtocols(t *testing.T) {
	path := filepath.Join(t.TempDir(), "network.json")
	data := `{"schema_version":1,"network_id":"pornaul-main","dht_protocol_prefix":"/pornaul","discovery_namespace":"pornaul-v0.2","control_protocols":["/pornaul/control/1.0.0"],"entry_points":["/ip4/203.0.113.7/tcp/4001/p2p/` + networkTestPeerID + `"],"private_key":"do-not-accept"}`
	if err := os.WriteFile(path, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadNetworkConfig(path); err == nil || !strings.Contains(err.Error(), "unknown field") {
		t.Fatalf("unknown secret field accepted: %v", err)
	}
	config := DefaultNetworkConfig([]string{"/ip4/203.0.113.7/tcp/4001/p2p/" + networkTestPeerID})
	config.DiscoveryNamespace = "another-network"
	if err := config.Validate(); err == nil {
		t.Fatal("incompatible discovery namespace accepted")
	}
}

func TestPortableEntryPointFiltersLocalAddresses(t *testing.T) {
	points := []string{
		"/ip4/127.0.0.1/tcp/4001/p2p/" + networkTestPeerID,
		"/ip4/0.0.0.0/tcp/4001/p2p/" + networkTestPeerID,
		"/ip4/192.168.1.8/tcp/4001/p2p/" + networkTestPeerID,
	}
	want := []string{points[2]}
	if got := FilterPortableEntryPoints(points); !reflect.DeepEqual(got, want) {
		t.Fatalf("portable entries = %v, want %v", got, want)
	}
}

func TestPortableEntryPointsRequireImplementedTransports(t *testing.T) {
	for _, test := range []struct {
		name    string
		address string
		valid   bool
	}{
		{name: "tcp", address: "/ip4/203.0.113.7/tcp/4101/p2p/" + networkTestPeerID, valid: true},
		{name: "wss relay bootstrap", address: "/ip4/203.0.113.7/tcp/443/tls/sni/relay.example.test/ws/p2p/" + networkTestPeerID, valid: true},
		{name: "quic", address: "/ip4/203.0.113.7/udp/4102/quic-v1/p2p/" + networkTestPeerID, valid: true},
		{name: "udp without transport", address: "/ip4/203.0.113.7/udp/4103/p2p/" + networkTestPeerID},
	} {
		t.Run(test.name, func(t *testing.T) {
			config := DefaultNetworkConfig([]string{test.address})
			err := config.Validate()
			if test.valid && err != nil {
				t.Fatalf("supported entry point rejected: %v", err)
			}
			if !test.valid && err == nil {
				t.Fatal("UDP address without an implemented libp2p transport was accepted")
			}
		})
	}

	key, _, err := crypto.GenerateEd25519Key(nil)
	if err != nil {
		t.Fatal(err)
	}
	relayID, err := peer.IDFromPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	circuit := "/ip4/203.0.113.8/tcp/4101/p2p/" + relayID.String() + "/p2p-circuit/p2p/" + networkTestPeerID
	if err := DefaultNetworkConfig([]string{circuit}).Validate(); err != nil {
		t.Fatalf("supported TCP relay circuit invitation rejected: %v", err)
	}
}

func TestFilterPortableEntryPointsDropsUDPWithoutTransport(t *testing.T) {
	points := []string{
		"/ip4/203.0.113.7/udp/4103/p2p/" + networkTestPeerID,
		"/ip4/203.0.113.7/udp/4102/quic-v1/p2p/" + networkTestPeerID,
	}
	want := []string{points[1]}
	if got := FilterPortableEntryPoints(points); !reflect.DeepEqual(got, want) {
		t.Fatalf("portable filter = %v, want %v", got, want)
	}
}

func TestDiscoverNetworkConfigFromExecutableDirectory(t *testing.T) {
	dir := t.TempDir()
	executable := filepath.Join(dir, "pornaul")
	path := filepath.Join(dir, "network.json")
	if err := WriteNetworkConfig(path, DefaultNetworkConfig([]string{"/ip4/203.0.113.7/tcp/4001/p2p/" + networkTestPeerID})); err != nil {
		t.Fatal(err)
	}
	got, found, err := DiscoverNetworkConfig(executable, t.TempDir(), "")
	if err != nil || !found || got != path {
		t.Fatalf("discovered %q, found=%t, err=%v", got, found, err)
	}
}

func TestCLIImportsPortableNetworkConfiguration(t *testing.T) {
	path := filepath.Join(t.TempDir(), "network.json")
	entry := "/ip4/203.0.113.10/tcp/4001/p2p/" + networkTestPeerID
	if err := WriteNetworkConfig(path, DefaultNetworkConfig([]string{entry})); err != nil {
		t.Fatal(err)
	}
	cfg, err := Parse([]string{"-network-config", path, "-listen", "/ip4/0.0.0.0/tcp/0"})
	if err != nil {
		t.Fatal(err)
	}
	if cfg.NetworkID != NetworkID || cfg.NetworkFile != path || !reflect.DeepEqual(cfg.EntryPoints, []string{entry}) {
		t.Fatalf("CLI invitation import produced unexpected config: %+v", cfg)
	}
}
