package dataplane

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/libp2p/go-libp2p/core/crypto"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/pornaul/pornaul/internal/node"
)

func TestLocalPairBuildsLoopbackProfilesWithoutExposingCredential(t *testing.T) {
	pair, err := NewLocalPair(LocalPairOptions{ExecutablePath: "unused-for-generation", LocalDestinationPort: 8080})
	if err != nil {
		t.Fatal("generate local profiles")
	}
	if pair.client == nil || pair.server == nil {
		t.Fatal("local pair is missing an adapter")
	}
	clientInbound := pair.client.config.Inbounds[0]
	serverInbound := pair.server.config.Inbounds[0]
	if clientInbound.Protocol != "http" || serverInbound.Protocol != "vless" {
		t.Fatalf("inbound protocols = %q and %q", clientInbound.Protocol, serverInbound.Protocol)
	}
	if clientInbound.Listen != "127.0.0.1" || serverInbound.Listen != "127.0.0.1" {
		t.Fatalf("local inbound addresses = %q and %q", clientInbound.Listen, serverInbound.Listen)
	}
	if clientInbound.Port == 0 || serverInbound.Port == 0 || clientInbound.Port == serverInbound.Port {
		t.Fatalf("automatic ports = %d and %d", clientInbound.Port, serverInbound.Port)
	}
	if len(pair.client.config.Outbounds) != 1 || pair.client.config.Outbounds[0].Protocol != "vless" {
		t.Fatalf("client outbounds = %+v", pair.client.config.Outbounds)
	}
	if len(pair.server.config.Outbounds) != 1 || pair.server.config.Outbounds[0].Protocol != "freedom" {
		t.Fatalf("server outbounds = %+v", pair.server.config.Outbounds)
	}
	serverStream := serverInbound.StreamSettings
	if serverStream == nil || serverStream.Method != "raw" || serverStream.Security != "none" {
		t.Fatalf("server VLESS stream settings = %+v", serverStream)
	}
	freedom := pair.server.config.Outbounds[0].Settings.(xrayFreedomSettings)
	if len(freedom.FinalRules) != 1 || freedom.FinalRules[0].Action != "allow" || freedom.FinalRules[0].Network != "tcp" || freedom.FinalRules[0].Port != 8080 || len(freedom.FinalRules[0].IP) != 1 || freedom.FinalRules[0].IP[0] != "127.0.0.1/32" {
		t.Fatalf("loopback destination rule = %+v", freedom.FinalRules)
	}
	clientSettings := pair.client.config.Outbounds[0].Settings.(xrayVLESSOutboundSettings)
	serverSettings := serverInbound.Settings.(xrayVLESSInboundSettings)
	clientCredential := clientSettings.VNext[0].Users[0].ID
	serverCredential := serverSettings.Users[0].ID
	if clientCredential == "" || clientCredential != serverCredential {
		t.Fatal("temporary VLESS credential was not shared by the synthetic pair")
	}
	clientCapabilities := pair.client.Capabilities()
	serverCapabilities := pair.server.Capabilities()
	if len(clientCapabilities.InboundProtocols) != 1 || clientCapabilities.InboundProtocols[0] != "http" || len(clientCapabilities.OutboundProtocols) != 1 || clientCapabilities.OutboundProtocols[0] != "vless" {
		t.Fatalf("client capabilities = %+v", clientCapabilities)
	}
	if len(serverCapabilities.InboundProtocols) != 1 || serverCapabilities.InboundProtocols[0] != "vless" || len(serverCapabilities.OutboundProtocols) != 1 || serverCapabilities.OutboundProtocols[0] != "freedom" {
		t.Fatalf("server capabilities = %+v", serverCapabilities)
	}
	if strings.Contains(pair.String(), clientCredential) || strings.Contains(fmt.Sprintf("%v", pair.client.Snapshot()), clientCredential) {
		t.Fatal("credential appeared in a diagnostic string")
	}
	if !strings.HasPrefix(pair.ProxyAddress(), "127.0.0.1:") || !strings.HasPrefix(pair.ServerAddress(), "127.0.0.1:") {
		t.Fatalf("local addresses = %q and %q", pair.ProxyAddress(), pair.ServerAddress())
	}
}

func TestXrayInvalidConfigIsClassifiedAndCleaned(t *testing.T) {
	executable := xrayTestExecutable(t)
	pair, err := NewLocalPair(LocalPairOptions{ExecutablePath: executable, LocalDestinationPort: 8080})
	if err != nil {
		t.Fatal("create Xray pair")
	}
	pair.server.config.Inbounds[0].Protocol = "not-a-real-xray-inbound"
	core, err := NewCore(pair.server)
	if err != nil {
		t.Fatal("create server Data Plane core")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	err = core.Start(ctx)
	var runtimeErr *RuntimeError
	if err == nil || !errors.As(err, &runtimeErr) || runtimeErr.Kind != ErrorConfiguration {
		t.Fatalf("invalid config result = %v", err)
	}
	if pair.server.Snapshot().State != StateFailed || pair.server.Snapshot().Error != ErrorConfiguration {
		t.Fatalf("invalid config snapshot = %+v", pair.server.Snapshot())
	}
	pair.server.mu.RLock()
	tempDir := pair.server.tempDir
	pair.server.mu.RUnlock()
	if tempDir != "" {
		t.Fatalf("invalid config left a runtime directory: %s", filepath.Base(tempDir))
	}
}

func TestXrayLocalE2EAndConnectivityIsolation(t *testing.T) {
	executable := xrayTestExecutable(t)
	participant, _, participantID := startLoopbackCorePair(t)
	before := participant.Snapshot()
	if !before.ControlReady {
		t.Fatal("Control Protocol was not ready before the Xray PoC")
	}

	var destinationRequests atomic.Int32
	destination := http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		destinationRequests.Add(1)
		remoteHost, _, err := net.SplitHostPort(r.RemoteAddr)
		if err != nil || net.ParseIP(remoteHost) == nil || !net.ParseIP(remoteHost).IsLoopback() {
			http.Error(w, "destination was not loopback", http.StatusBadRequest)
			return
		}
		body, err := io.ReadAll(r.Body)
		if err != nil {
			http.Error(w, "read request", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "text/plain")
		_, _ = fmt.Fprintf(w, "poc-response:%s:%s", r.URL.Path, body)
	})}
	destinationListener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal("listen for local test destination")
	}
	destinationURL := "http://" + destinationListener.Addr().String() + "/local-e2e"
	destinationDone := make(chan error, 1)
	go func() { destinationDone <- destination.Serve(destinationListener) }()
	t.Cleanup(func() {
		shutdownCtx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		_ = destination.Shutdown(shutdownCtx)
		select {
		case <-destinationDone:
		case <-time.After(time.Second):
		}
	})

	destinationPort := destinationListener.Addr().(*net.TCPAddr).Port
	pair, err := NewLocalPair(LocalPairOptions{ExecutablePath: executable, LocalDestinationPort: destinationPort})
	if err != nil {
		t.Fatal("generate Xray profiles")
	}
	clientCore, err := NewCore(pair.ClientAdapter())
	if err != nil {
		t.Fatal("create client Data Plane core")
	}
	serverCore, err := NewCore(pair.ServerAdapter())
	if err != nil {
		t.Fatal("create server Data Plane core")
	}
	clientCtx, cancelClient := context.WithCancel(context.Background())
	t.Cleanup(func() {
		cancelClient()
		stopCoreForTest(clientCore)
		stopCoreForTest(serverCore)
	})
	if err := serverCore.Start(context.Background()); err != nil {
		t.Fatalf("start Xray server runtime: %v", err)
	}
	if err := clientCore.Start(clientCtx); err != nil {
		t.Fatalf("start Xray client runtime: %v", err)
	}
	for _, core := range []*Core{clientCore, serverCore} {
		snapshot := core.Snapshot()
		if snapshot.State != StateReady || snapshot.Health != HealthHealthy || snapshot.Version != RequiredXrayVersion {
			t.Fatalf("Xray readiness snapshot = %+v", snapshot)
		}
	}
	proxyURL, err := url.Parse("http://" + pair.ProxyAddress())
	if err != nil {
		t.Fatal("parse generated local HTTP proxy address")
	}
	client := &http.Client{
		Timeout: 8 * time.Second,
		Transport: &http.Transport{
			Proxy:             http.ProxyURL(proxyURL),
			DisableKeepAlives: true,
		},
	}
	request, err := http.NewRequest(http.MethodPost, destinationURL, strings.NewReader("synthetic-payload"))
	if err != nil {
		t.Fatal("create local test request")
	}
	response, err := client.Do(request)
	if err != nil {
		t.Fatalf("local HTTP request through both Xray runtimes: %v", err)
	}
	responseBody, readErr := io.ReadAll(response.Body)
	closeErr := response.Body.Close()
	if readErr != nil || closeErr != nil {
		t.Fatalf("read local test response: read=%v close=%v", readErr, closeErr)
	}
	if response.StatusCode != http.StatusOK || string(responseBody) != "poc-response:/local-e2e:synthetic-payload" || destinationRequests.Load() != 1 {
		t.Fatalf("local HTTP result: status=%d body=%q requests=%d", response.StatusCode, responseBody, destinationRequests.Load())
	}

	serverConfigPath := pair.server.configPath
	serverWatchDone := pair.server.watchDone
	serverCredential := pair.server.config.Inbounds[0].Settings.(xrayVLESSInboundSettings).Users[0].ID
	if serverConfigPath == "" || filepath.Dir(serverConfigPath) == "." {
		t.Fatal("server config was not written under an owned temporary directory")
	}
	if strings.Contains(strings.Join(pair.server.cmd.Args, " "), serverCredential) {
		t.Fatal("credential was passed in subprocess arguments")
	}
	if info, err := os.Stat(serverConfigPath); err != nil {
		t.Fatalf("stat private runtime configuration: %v", err)
	} else if info.Mode().Perm() != 0o600 {
		t.Fatalf("runtime config permissions = %o, want 600", info.Mode().Perm())
	}

	if err := killOwnedProcessForTest(pair.server); err != nil {
		t.Fatalf("simulate unexpected Xray exit: %v", err)
	}
	waitForState(t, pair.server, StateFailed)
	waitForDone(t, serverWatchDone)
	serverSnapshot := pair.server.Snapshot()
	if serverSnapshot.Error != ErrorProcessExited || serverSnapshot.Health != HealthUnhealthy {
		t.Fatalf("unexpected Xray exit snapshot = %+v", serverSnapshot)
	}
	if _, err := os.Stat(serverConfigPath); !os.IsNotExist(err) {
		t.Fatalf("unexpected process exit left runtime config behind (stat error: %v)", err)
	}
	if !participant.Connected(participantID) {
		t.Fatal("Xray failure changed the authenticated libp2p connection")
	}
	if _, err := participant.Ping(testOperationContext(t), participantID); err != nil {
		t.Fatalf("libp2p Ping after Xray exit: %v", err)
	}
	if _, err := participant.ControlState(testOperationContext(t), participantID); err != nil {
		t.Fatalf("Control Protocol after Xray exit: %v", err)
	}
	if _, err := participant.SendChat(testOperationContext(t), participantID, "after-xray-exit"); err != nil {
		t.Fatalf("P2P Chat after Xray exit: %v", err)
	}
	after := participant.Snapshot()
	if !after.ControlReady || after.DHTMode != before.DHTMode || !after.DHTServing {
		t.Fatalf("Connectivity Core service state changed after Xray exit: before=%+v after=%+v", before, after)
	}

	clientConfigPath := pair.client.configPath
	clientWatchDone := pair.client.watchDone
	cancelClient()
	waitForState(t, pair.client, StateStopped)
	waitForDone(t, clientWatchDone)
	if clientConfigPath == "" {
		t.Fatal("client runtime did not own a generated config")
	}
	if _, err := os.Stat(clientConfigPath); !os.IsNotExist(err) {
		t.Fatalf("context cancellation left client config behind (stat error: %v)", err)
	}
	if err := serverCore.Stop(context.Background()); err != nil {
		t.Fatalf("finish failed server runtime cleanup: %v", err)
	}
	if pair.client.Snapshot().ForcedStop {
		t.Fatal("normal cancellation unexpectedly required forced termination")
	}
	if !portIsAvailable(t, pair.ProxyAddress()) || !portIsAvailable(t, pair.ServerAddress()) {
		t.Fatal("runtime shutdown did not release loopback ports")
	}
}

func xrayTestExecutable(t *testing.T) string {
	t.Helper()
	executable := os.Getenv("PORNAUL_XRAY_EXECUTABLE")
	if executable == "" {
		t.Skip("set PORNAUL_XRAY_EXECUTABLE to the verified Xray v26.11.9 executable")
	}
	return executable
}

func startLoopbackCorePair(t *testing.T) (*node.Node, *node.Node, peer.ID) {
	t.Helper()
	ctx := context.Background()
	newKey := func() crypto.PrivKey {
		t.Helper()
		key, _, err := crypto.GenerateEd25519Key(nil)
		if err != nil {
			t.Fatal("generate in-memory Core test identity")
		}
		return key
	}
	options := func(root string) node.Options {
		return node.Options{
			ListenAddresses:     []string{"/ip4/127.0.0.1/tcp/0"},
			RegistryPath:        filepath.Join(root, "registry.json"),
			RelayMode:           "disabled",
			STUNMode:            "disabled",
			ExternalSTUN:        node.ExternalSTUNPolicy{Mode: "disabled"},
			DisableHolePunching: true,
			Version:             "v0.6.2-dataplane-test",
		}
	}
	entryOptions := options(t.TempDir())
	entryOptions.Bootstrap = true
	entry, err := node.StartWithOptions(ctx, newKey(), entryOptions)
	if err != nil {
		t.Fatalf("start loopback entry Core: %v", err)
	}
	t.Cleanup(func() { _ = entry.Close() })
	participantOptions := options(t.TempDir())
	participantOptions.BootstrapPeer = entry.ListenAddresses()[0]
	participant, err := node.StartWithOptions(ctx, newKey(), participantOptions)
	if err != nil {
		t.Fatalf("start loopback participant Core: %v", err)
	}
	t.Cleanup(func() { _ = participant.Close() })
	participantID, err := peer.Decode(entry.PeerID())
	if err != nil {
		t.Fatalf("decode loopback Peer ID: %v", err)
	}
	connectCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := participant.Connect(connectCtx, participantID); err != nil {
		t.Fatalf("connect the loopback Core pair: %v", err)
	}
	if _, err := participant.ControlState(connectCtx, participantID); err != nil {
		t.Fatalf("initial Control Protocol check: %v", err)
	}
	if _, err := participant.Ping(connectCtx, participantID); err != nil {
		t.Fatalf("initial libp2p Ping check: %v", err)
	}
	if _, err := participant.SendChat(connectCtx, participantID, "before-xray-start"); err != nil {
		t.Fatalf("initial P2P Chat check: %v", err)
	}
	if !participant.Snapshot().DHTServing {
		t.Fatal("loopback Core DHT handler is not active")
	}
	return participant, entry, participantID
}

func testOperationContext(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	t.Cleanup(cancel)
	return ctx
}

func waitForState(t *testing.T, adapter *XrayAdapter, wanted RuntimeState) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if adapter.Snapshot().State == wanted {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("Xray state did not reach %q: %+v", wanted, adapter.Snapshot())
}

func waitForDone(t *testing.T, done <-chan struct{}) {
	t.Helper()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Xray lifecycle goroutine did not exit")
	}
}

func portIsAvailable(t *testing.T, address string) bool {
	t.Helper()
	connection, err := net.DialTimeout("tcp", address, 100*time.Millisecond)
	if err == nil {
		_ = connection.Close()
		return false
	}
	return true
}

func stopCoreForTest(core *Core) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = core.Stop(ctx)
}

func killOwnedProcessForTest(adapter *XrayAdapter) error {
	adapter.mu.RLock()
	command := adapter.cmd
	adapter.mu.RUnlock()
	if command == nil || command.Process == nil {
		return fmt.Errorf("adapter has no owned Xray process")
	}
	return command.Process.Kill()
}
