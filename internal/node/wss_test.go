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
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	libp2p "github.com/libp2p/go-libp2p"
	libcrypto "github.com/libp2p/go-libp2p/core/crypto"
	"github.com/libp2p/go-libp2p/core/host"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/libp2p/go-libp2p/p2p/protocol/ping"
	libp2ptls "github.com/libp2p/go-libp2p/p2p/security/tls"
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
	cert, key, roots := createWSSCertificateFiles(t, "relay.example.test", time.Hour)
	address := mustNodeMultiaddr(t, "/ip4/127.0.0.1/tcp/443/tls/sni/relay.example.test/ws")
	options, err := wssTransportOptions([]ma.Multiaddr{address}, wssTestKey(t), cert, key)
	if err != nil || len(options) != 7 {
		t.Fatalf("valid secure WebSocket configuration: options=%d err=%v", len(options), err)
	}
	wrongName := mustNodeMultiaddr(t, "/ip4/127.0.0.1/tcp/443/tls/sni/wrong.example.test/ws")
	if _, err := wssTransportOptions([]ma.Multiaddr{wrongName}, wssTestKey(t), cert, key); err == nil || !strings.Contains(err.Error(), "does not cover") {
		t.Fatalf("certificate with wrong SNI was accepted: %v", err)
	}
	if _, err := wssTransportOptions([]ma.Multiaddr{address}, wssTestKey(t), cert, ""); err == nil {
		t.Fatal("secure WebSocket listener accepted only one TLS path")
	}
	expiredCert, expiredKey, _ := createWSSCertificateFiles(t, "relay.example.test", -time.Hour)
	if _, err := wssTransportOptions([]ma.Multiaddr{address}, wssTestKey(t), expiredCert, expiredKey); err == nil || !strings.Contains(err.Error(), "not currently valid") {
		t.Fatalf("expired WSS certificate was accepted: %v", err)
	}
	leaf, err := x509.ParseCertificate(mustReadPEM(t, cert))
	if err != nil {
		t.Fatal(err)
	}
	if err := verifyWSSWebPKI([]*x509.Certificate{leaf}, "relay.example.test", roots, time.Now()); err != nil {
		t.Fatalf("optional WebPKI trust mode rejected a trusted leaf: %v", err)
	}
	if err := verifyWSSWebPKI([]*x509.Certificate{leaf}, "wrong.example.test", roots, time.Now()); err == nil {
		t.Fatal("optional WebPKI trust mode accepted a hostname mismatch")
	}
}

func mustReadPEM(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	block, _ := pem.Decode(data)
	if block == nil {
		t.Fatal("WSS test certificate PEM is invalid")
	}
	return block.Bytes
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
	if _, err := wssTransportOptions([]ma.Multiaddr{address}, wssTestKey(t), cert, key); err == nil || !strings.Contains(err.Error(), "group- or world-accessible") {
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

func startAutomaticWSSNode(t *testing.T, key libcrypto.PrivKey) *Node {
	t.Helper()
	node, err := StartWithOptions(context.Background(), key, Options{
		ListenAddresses: []string{"/ip4/127.0.0.1/tcp/0/wss"},
		RelayMode:       "disabled",
		STUNMode:        "disabled",
		PortMappingMode: "disabled",
	})
	if err != nil {
		t.Fatalf("start automatic WSS node: %v", err)
	}
	t.Cleanup(func() { _ = node.Close() })
	return node
}

func TestAutomaticWSSPeerIdentityTLSWithoutDNSOrCA(t *testing.T) {
	serverA := startAutomaticWSSNode(t, wssTestKey(t))
	serverB := startAutomaticWSSNode(t, wssTestKey(t))
	client := startAutomaticWSSNode(t, wssTestKey(t))

	wssAddress := func(h host.Host) ma.Multiaddr {
		t.Helper()
		for _, address := range h.Addrs() {
			if isSecureWebsocketAddress(address) {
				return address.Encapsulate(ma.StringCast("/p2p/" + h.ID().String()))
			}
		}
		t.Fatal("automatic WSS listener was not advertised")
		return nil
	}
	addressA, addressB := wssAddress(serverA.host), wssAddress(serverB.host)
	for _, test := range []struct {
		name    string
		address ma.Multiaddr
		id      peer.ID
	}{
		{name: "peer-a", address: addressA, id: serverA.host.ID()},
		{name: "peer-b", address: addressB, id: serverB.host.ID()},
	} {
		if !wssAddressMatchesExpectedPeer(test.address, test.id) {
			t.Fatalf("listener SNI is not bound to %s", test.name)
		}
	}

	wrongSNI := addressA.Decapsulate(ma.StringCast("/p2p/" + serverA.host.ID().String()))
	wrongSNI = ma.StringCast(strings.Replace(wrongSNI.String(), wssPeerSNI(serverA.host.ID()), wssPeerSNI(serverB.host.ID()), 1))
	wrongSNI = wrongSNI.Encapsulate(ma.StringCast("/p2p/" + serverA.host.ID().String()))
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := client.host.Connect(ctx, peer.AddrInfo{ID: serverA.host.ID(), Addrs: []ma.Multiaddr{wrongSNI}}); err == nil {
		t.Fatal("WSS address whose identity SNI names a different Peer ID was dialed")
	}

	var failures atomic.Int32
	var dialErrors sync.Map
	var wg sync.WaitGroup
	for _, target := range []peer.AddrInfo{
		{ID: serverA.host.ID(), Addrs: []ma.Multiaddr{addressA}},
		{ID: serverB.host.ID(), Addrs: []ma.Multiaddr{addressB}},
	} {
		wg.Add(1)
		go func(target peer.AddrInfo) {
			defer wg.Done()
			if err := client.host.Connect(ctx, target); err != nil {
				failures.Add(1)
				dialErrors.Store(target.ID, err)
			}
		}(target)
	}
	wg.Wait()
	if failures.Load() != 0 {
		dialErrors.Range(func(id, err any) bool {
			t.Errorf("concurrent WSS dial to test Peer ID %v failed: %v", id, err)
			return true
		})
		t.Fatalf("concurrent peer-specific WSS TLS dials failed: %d", failures.Load())
	}
	for _, target := range []peer.ID{serverA.host.ID(), serverB.host.ID()} {
		connections := client.host.Network().ConnsToPeer(target)
		if len(connections) == 0 || connections[0].RemotePeer() != target || transportFor(connections[0].RemoteMultiaddr()) != "libp2p-wss" {
			t.Fatalf("expected authenticated WSS connection to %s, got %+v", target, connections)
		}
		select {
		case result := <-ping.Ping(ctx, client.host, target):
			if result.Error != nil {
				t.Fatalf("Ping over autonomous WSS to %s: %v", target, result.Error)
			}
		case <-ctx.Done():
			t.Fatalf("Ping over autonomous WSS timed out: %v", ctx.Err())
		}
	}
}

func TestAutomaticWSSSharesTCPListenerPort(t *testing.T) {
	reservation, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := reservation.Addr().(*net.TCPAddr).Port
	if err := reservation.Close(); err != nil {
		t.Fatal(err)
	}

	address := strconv.Itoa(port)
	node, err := StartWithOptions(context.Background(), wssTestKey(t), Options{
		ListenAddresses: []string{
			"/ip4/127.0.0.1/tcp/" + address,
			"/ip4/127.0.0.1/tcp/" + address + "/wss",
		},
		RelayMode: "disabled", STUNMode: "disabled", PortMappingMode: "disabled",
	})
	if err != nil {
		t.Fatalf("start plaintext TCP and autonomous WSS on a shared TCP port: %v", err)
	}
	defer node.Close()

	plainPort, wssPort := "", ""
	for _, listenAddress := range node.host.Network().ListenAddresses() {
		currentPort, err := listenAddress.ValueForProtocol(ma.P_TCP)
		if err != nil {
			continue
		}
		if isSecureWebsocketAddress(listenAddress) {
			wssPort = currentPort
		} else if transportFor(listenAddress) == tcpTransport {
			plainPort = currentPort
		}
	}
	if plainPort == "" || plainPort != wssPort || plainPort != address {
		t.Fatalf("TCP and WSS listeners did not share the requested port: tcp=%q wss=%q want=%q", plainPort, wssPort, address)
	}
}

func TestAutomaticWSSRelayAddressBindsTLSToRelayPeer(t *testing.T) {
	key := wssTestKey(t)
	relayID, err := peer.IDFromPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	targetKey := wssTestKey(t)
	targetID, err := peer.IDFromPrivateKey(targetKey)
	if err != nil {
		t.Fatal(err)
	}
	address := mustNodeMultiaddr(t, "/ip4/127.0.0.1/tcp/443/tls/sni/"+wssPeerSNI(relayID)+"/ws/p2p/"+relayID.String()+"/p2p-circuit/p2p/"+targetID.String())
	if !wssAddressMatchesExpectedPeer(address, targetID) {
		t.Fatal("valid WSS circuit address did not bind the outer TLS endpoint to its Relay Peer ID")
	}
	wrongRelayName := strings.Replace(address.String(), wssPeerSNI(relayID), wssPeerSNI(targetID), 1)
	if wssAddressMatchesExpectedPeer(ma.StringCast(wrongRelayName), targetID) {
		t.Fatal("WSS circuit address accepted a TLS identity naming the target instead of the first-hop Relay")
	}
}

func TestAutomaticWSSRejectsWrongIdentityAndTamperedCertificate(t *testing.T) {
	expectedKey := wssTestKey(t)
	expectedID, err := peer.IDFromPrivateKey(expectedKey)
	if err != nil {
		t.Fatal(err)
	}
	serverName := wssPeerSNI(expectedID)
	wrongKey := wssTestKey(t)
	wrongCert, _, err := generateAutomaticWSSCertificate(wrongKey, serverName, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := x509.ParseCertificate(wrongCert.Certificate[0])
	if err != nil {
		t.Fatal(err)
	}
	if err := verifyPeerIDBoundWSS([]*x509.Certificate{parsed}, serverName, time.Now()); err == nil {
		t.Fatal("certificate signed by a different PRNL identity was accepted")
	}

	validCert, _, err := generateAutomaticWSSCertificate(expectedKey, serverName, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	identityExtension, err := libp2ptls.GenerateSignedExtension(expectedKey, validCert.Leaf.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	tampered := *validCert.Leaf
	tampered.Extensions = append([]pkix.Extension(nil), validCert.Leaf.Extensions...)
	for i := range tampered.Extensions {
		if tampered.Extensions[i].Id.Equal(identityExtension.Id) {
			tampered.Extensions[i].Value = append([]byte(nil), tampered.Extensions[i].Value...)
			tampered.Extensions[i].Value[len(tampered.Extensions[i].Value)-1] ^= 0x01
		}
	}
	if err := verifyPeerIDBoundWSS([]*x509.Certificate{&tampered}, serverName, time.Now()); err == nil {
		t.Fatal("tampered self-signed certificate was accepted")
	}
}

func TestAutomaticWSSCertificateRotationAndClockWindow(t *testing.T) {
	key := wssTestKey(t)
	id, err := peer.IDFromPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	base := time.Now().Truncate(time.Second)
	clock := base
	manager, err := newWSSCertificateManager(key, id, wssPeerSNI(id), func() time.Time { return clock })
	if err != nil {
		t.Fatal(err)
	}
	first := manager.certificate
	firstKey := manager.ticketKey
	if err := validateWSSCertificateTime(first.Leaf, base.Add(-24*time.Hour)); err != nil {
		t.Fatalf("certificate rejected within the supported backward clock window: %v", err)
	}
	if err := validateWSSCertificateTime(first.Leaf, base.Add(-50*time.Hour)); err == nil {
		t.Fatal("certificate accepted outside its backward clock window")
	}
	clock = base.Add(-24 * time.Hour)
	if _, err := manager.getCertificate(&tls.ClientHelloInfo{ServerName: wssPeerSNI(id)}); err != nil {
		t.Fatalf("clock rollback inside the validity window failed: %v", err)
	}
	if manager.certificate.Leaf.SerialNumber.Cmp(first.Leaf.SerialNumber) != 0 {
		t.Fatal("small backward clock adjustment caused unnecessary certificate rotation")
	}
	clock = base.Add(wssCertificateRenew)
	if _, err := manager.getCertificate(&tls.ClientHelloInfo{ServerName: wssPeerSNI(id)}); err != nil {
		t.Fatalf("automatic certificate rotation failed: %v", err)
	}
	if manager.certificate.Leaf.SerialNumber.Cmp(first.Leaf.SerialNumber) == 0 || manager.ticketKey == firstKey {
		t.Fatal("certificate rotation did not replace the certificate and TLS session-ticket key")
	}
}

func TestAutomaticWSSSessionResumptionIsPeerBoundAndRotationSafe(t *testing.T) {
	key := wssTestKey(t)
	id, err := peer.IDFromPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	manager, err := newWSSCertificateManager(key, id, wssPeerSNI(id), time.Now)
	if err != nil {
		t.Fatal(err)
	}
	serverConfig := manager.serverTLSConfig()
	clientConfig, err := newWSSClientTLSConfig(nil)
	if err != nil {
		t.Fatal(err)
	}
	var verified atomic.Int32
	verify := clientConfig.VerifyConnection
	clientConfig.VerifyConnection = func(state tls.ConnectionState) error {
		verified.Add(1)
		return verify(state)
	}
	clientConfig.ServerName = wssPeerSNI(id)
	otherKey := wssTestKey(t)
	otherID, err := peer.IDFromPrivateKey(otherKey)
	if err != nil {
		t.Fatal(err)
	}
	otherManager, err := newWSSCertificateManager(otherKey, otherID, wssPeerSNI(otherID), time.Now)
	if err != nil {
		t.Fatal(err)
	}
	otherClientConfig := clientConfig.Clone()
	otherClientConfig.ServerName = wssPeerSNI(otherID)

	connect := func(serverConfig, clientConfig *tls.Config) tls.ConnectionState {
		t.Helper()
		listener, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		defer listener.Close()
		serverState := make(chan error, 1)
		go func() {
			connection, err := listener.Accept()
			if err != nil {
				serverState <- err
				return
			}
			defer connection.Close()
			secured := tls.Server(connection, serverConfig)
			if err := secured.Handshake(); err != nil {
				serverState <- err
				return
			}
			_, err = secured.Write([]byte{1})
			serverState <- err
		}()
		connection, err := tls.Dial("tcp", listener.Addr().String(), clientConfig)
		if err != nil {
			t.Fatalf("TLS handshake: %v", err)
		}
		var payload [1]byte
		if _, err := connection.Read(payload[:]); err != nil {
			t.Fatalf("read post-handshake data: %v", err)
		}
		state := connection.ConnectionState()
		_ = connection.Close()
		if err := <-serverState; err != nil {
			t.Fatalf("TLS server handshake: %v", err)
		}
		return state
	}

	first := connect(serverConfig, clientConfig)
	other := connect(otherManager.serverTLSConfig(), otherClientConfig)
	second := connect(serverConfig, clientConfig)
	if first.DidResume || other.DidResume || !second.DidResume {
		t.Fatalf("unexpected TLS session resumption: first=%t other-peer=%t same-peer=%t", first.DidResume, other.DidResume, second.DidResume)
	}
	manager.mu.Lock()
	if err := manager.rotateLocked(time.Now()); err != nil {
		manager.mu.Unlock()
		t.Fatal(err)
	}
	manager.mu.Unlock()
	third := connect(serverConfig, clientConfig)
	if third.DidResume {
		t.Fatal("session ticket issued under the previous TLS key survived certificate rotation")
	}
	if verified.Load() != 4 {
		t.Fatalf("peer-bound TLS verification ran %d times, want every full and resumed handshake", verified.Load())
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
