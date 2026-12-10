package node

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	libp2p "github.com/libp2p/go-libp2p"
	libcrypto "github.com/libp2p/go-libp2p/core/crypto"
	"github.com/libp2p/go-libp2p/core/host"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/libp2p/go-libp2p/p2p/protocol/ping"
	libp2pwebsocket "github.com/libp2p/go-libp2p/p2p/transport/websocket"
	ma "github.com/multiformats/go-multiaddr"
)

func wssTestKey(t *testing.T) libcrypto.PrivKey {
	t.Helper()
	key, _, err := libcrypto.GenerateEd25519Key(nil)
	if err != nil {
		t.Fatal(err)
	}
	return key
}

func mustNodeMultiaddr(t *testing.T, raw string) ma.Multiaddr {
	t.Helper()
	address, err := ma.NewMultiaddr(raw)
	if err != nil {
		t.Fatal(err)
	}
	return address
}

func createWSSCertificateFiles(t *testing.T, dnsName string, validFor time.Duration) (string, string, *x509.CertPool) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 120))
	if err != nil {
		t.Fatal(err)
	}
	certificate := &x509.Certificate{
		SerialNumber: serial,
		Subject:      pkix.Name{CommonName: dnsName},
		DNSNames:     []string{dnsName},
		NotBefore:    now.Add(-time.Minute), NotAfter: now.Add(validFor),
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true, IsCA: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, certificate, certificate, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	privateKey, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	directory := t.TempDir()
	certificatePath := filepath.Join(directory, "relay.crt")
	keyPath := filepath.Join(directory, "relay.key")
	if err := os.WriteFile(certificatePath, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(keyPath, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: privateKey}), 0600); err != nil {
		t.Fatal(err)
	}
	roots := x509.NewCertPool()
	parsedCertificate, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	roots.AddCert(parsedCertificate)
	return certificatePath, keyPath, roots
}

func TestWSSListenerCertificateValidation(t *testing.T) {
	cert, key, _ := createWSSCertificateFiles(t, "relay.example.test", time.Hour)
	address := mustNodeMultiaddr(t, "/ip4/127.0.0.1/tcp/443/tls/sni/relay.example.test/ws")
	options, err := wssTransportOptions([]ma.Multiaddr{address}, cert, key)
	if err != nil || len(options) != 6 {
		t.Fatalf("valid secure WebSocket configuration: options=%d err=%v", len(options), err)
	}
	wrongName := mustNodeMultiaddr(t, "/ip4/127.0.0.1/tcp/443/tls/sni/wrong.example.test/ws")
	if _, err := wssTransportOptions([]ma.Multiaddr{wrongName}, cert, key); err == nil || !strings.Contains(err.Error(), "does not cover") {
		t.Fatalf("certificate with wrong SNI was accepted: %v", err)
	}
	if _, err := wssTransportOptions([]ma.Multiaddr{address}, cert, ""); err == nil {
		t.Fatal("secure WebSocket listener accepted only one TLS path")
	}
	expiredCert, expiredKey, _ := createWSSCertificateFiles(t, "relay.example.test", -time.Hour)
	if _, err := wssTransportOptions([]ma.Multiaddr{address}, expiredCert, expiredKey); err == nil || !strings.Contains(err.Error(), "not currently valid") {
		t.Fatalf("expired WSS certificate was accepted: %v", err)
	}
}

func TestWSSRejectsGroupReadablePrivateKey(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX key-file permission semantics do not apply on Windows")
	}
	cert, key, _ := createWSSCertificateFiles(t, "relay.example.test", time.Hour)
	if err := os.Chmod(key, 0o640); err != nil {
		t.Fatal(err)
	}
	address := mustNodeMultiaddr(t, "/ip4/127.0.0.1/tcp/443/tls/sni/relay.example.test/ws")
	if _, err := wssTransportOptions([]ma.Multiaddr{address}, cert, key); err == nil || !strings.Contains(err.Error(), "group- or world-accessible") {
		t.Fatalf("group-readable WSS private key was accepted: %v", err)
	}
}

func TestWSSHostRetainsTCPQUICAndAuthenticatesPeer(t *testing.T) {
	key := wssTestKey(t)
	certificatePath, privateKeyPath, roots := createWSSCertificateFiles(t, "relay.example.test", time.Hour)
	server, err := StartWithOptions(context.Background(), key, Options{
		ListenAddresses: []string{
			"/ip4/127.0.0.1/tcp/0",
			"/ip4/127.0.0.1/udp/0/quic-v1",
			"/ip4/127.0.0.1/tcp/0/tls/sni/relay.example.test/ws",
		},
		WSSTLSCertFile: certificatePath, WSSTLSKeyFile: privateKeyPath,
		RelayMode: "disabled", STUNMode: "disabled", PortMappingMode: "disabled",
	})
	if err != nil {
		t.Fatalf("start WSS-enabled host: %v", err)
	}
	defer server.Close()

	addresses := server.host.Addrs()
	var tcpAddress, quicAddress, wssAddress ma.Multiaddr
	for _, address := range addresses {
		switch {
		case isSecureWebsocketAddress(address):
			wssAddress = address
		case transportFor(address) == tcpTransport:
			tcpAddress = address
		case transportFor(address) == "libp2p-quic-v1":
			quicAddress = address
		}
	}
	if tcpAddress == nil || quicAddress == nil || wssAddress == nil {
		t.Fatalf("custom WebSocket transport dropped a pinned default listener: tcp=%v quic=%v wss=%v", tcpAddress, quicAddress, wssAddress)
	}

	newClient := func() host.Host {
		t.Helper()
		clientKey := wssTestKey(t)
		client, err := libp2p.New(libp2p.Identity(clientKey), libp2p.NoListenAddrs,
			libp2p.Transport(libp2pwebsocket.New, libp2pwebsocket.WithTLSClientConfig(&tls.Config{RootCAs: roots})))
		if err != nil {
			t.Fatalf("create WSS-only test client: %v", err)
		}
		return client
	}
	client := newClient()
	defer client.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	if err := client.Connect(ctx, peer.AddrInfo{ID: server.host.ID(), Addrs: []ma.Multiaddr{wssAddress}}); err != nil {
		t.Fatalf("authenticated libp2p WSS dial: %v", err)
	}
	connections := client.Network().ConnsToPeer(server.host.ID())
	if len(connections) == 0 || transportFor(connections[0].RemoteMultiaddr()) != "libp2p-wss" || connections[0].RemotePeer() != server.host.ID() {
		t.Fatalf("WSS connection did not authenticate the expected peer: %+v", connections)
	}
	select {
	case result := <-ping.Ping(ctx, client, server.host.ID()):
		if result.Error != nil {
			t.Fatalf("Ping over authenticated WSS: %v", result.Error)
		}
	case <-ctx.Done():
		t.Fatalf("Ping over authenticated WSS timed out: %v", ctx.Err())
	}
	for _, test := range []struct {
		name      string
		address   ma.Multiaddr
		transport string
	}{
		{name: "TCP", address: tcpAddress, transport: tcpTransport},
		{name: "QUIC", address: quicAddress, transport: "libp2p-quic-v1"},
	} {
		t.Run(test.name, func(t *testing.T) {
			preservedClient, err := libp2p.New(libp2p.Identity(wssTestKey(t)), libp2p.NoListenAddrs)
			if err != nil {
				t.Fatalf("create %s client: %v", test.name, err)
			}
			defer preservedClient.Close()
			preserveCtx, preserveCancel := context.WithTimeout(context.Background(), 8*time.Second)
			defer preserveCancel()
			if err := preservedClient.Connect(preserveCtx, peer.AddrInfo{ID: server.host.ID(), Addrs: []ma.Multiaddr{test.address}}); err != nil {
				t.Fatalf("connect over retained %s transport: %v", test.name, err)
			}
			found := false
			for _, conn := range preservedClient.Network().ConnsToPeer(server.host.ID()) {
				if transportFor(conn.RemoteMultiaddr()) == test.transport && conn.RemotePeer() == server.host.ID() {
					found = true
				}
			}
			if !found {
				t.Fatalf("WSS-enabled host did not retain authenticated %s connectivity", test.name)
			}
			select {
			case result := <-ping.Ping(preserveCtx, preservedClient, server.host.ID()):
				if result.Error != nil {
					t.Fatalf("Ping over retained %s transport: %v", test.name, result.Error)
				}
			case <-preserveCtx.Done():
				t.Fatalf("Ping over retained %s transport timed out: %v", test.name, preserveCtx.Err())
			}
		})
	}

	wrongName := ma.StringCast(strings.Replace(wssAddress.String(), "/sni/relay.example.test/", "/sni/wrong.example.test/", 1))
	wrongNameClient := newClient()
	defer wrongNameClient.Close()
	wrongNameCtx, wrongNameCancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer wrongNameCancel()
	if err := wrongNameClient.Connect(wrongNameCtx, peer.AddrInfo{ID: server.host.ID(), Addrs: []ma.Multiaddr{wrongName}}); err == nil {
		t.Fatal("WSS TLS accepted a hostname not present in the certificate SAN")
	}
	w := wssTestKey(t)
	wrongPeer, err := peer.IDFromPrivateKey(w)
	if err != nil {
		t.Fatal(err)
	}
	if wrongPeer == server.host.ID() {
		t.Fatal("test identities unexpectedly match")
	}
	wrongPeerClient := newClient()
	defer wrongPeerClient.Close()
	wrongPeerCtx, wrongPeerCancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer wrongPeerCancel()
	if err := wrongPeerClient.Connect(wrongPeerCtx, peer.AddrInfo{ID: wrongPeer, Addrs: []ma.Multiaddr{wssAddress}}); err == nil {
		t.Fatal("libp2p WSS accepted a connection with a mismatched Peer ID")
	}
}

func TestWSSRelayAddressesRemainRelayAndNotDirectTCP(t *testing.T) {
	address := ma.StringCast("/ip4/8.8.8.10/tcp/443/tls/sni/relay.example.test/ws/p2p/12D3KooWJ5Hh5N5hYkmjSb2yQx4NK5XGt4sZ1Y5y1Y9Jx6t6g4xV/p2p-circuit/p2p/12D3KooWJ5Hh5N5hYkmjSb2yQx4NK5XGt4sZ1Y5y1Y9Jx6t6g4xV")
	base, _ := peer.SplitAddr(address)
	if got := transportFor(base); got != "libp2p-relay-v2" {
		t.Fatalf("WSS circuit transport = %q, want Relay v2", got)
	}
	if got := inviteTransport(base); got != "relay-v2" {
		t.Fatalf("WSS circuit Invite transport = %q, want relay-v2", got)
	}
	direct := ma.StringCast("/ip4/8.8.8.10/tcp/443/tls/sni/relay.example.test/ws")
	if got := transportFor(direct); got != "libp2p-wss" {
		t.Fatalf("direct WSS transport = %q", got)
	}
	if got := inviteTransport(direct); got != "" {
		t.Fatalf("direct WSS was mislabeled as an Invite TCP candidate: %q", got)
	}
	if path := activeConnectionPath(base); !strings.HasPrefix(path, "Relayed · WSS ·") {
		t.Fatalf("WSS Relay path classification = %q", path)
	}
}
