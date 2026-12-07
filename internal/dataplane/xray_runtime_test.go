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

func TestSymmetricRuntimeConfigIsLoopbackAndFailClosedByDefault(t *testing.T) {
	runtime, err := NewLocalSymmetric(LocalPairOptions{ExecutablePath: "unused-for-generation"}, context.Background())
	if err != nil {
		t.Fatal("generate symmetric runtime")
	}
	if len(runtime.runtime.config.Inbounds) != 2 || runtime.runtime.config.Inbounds[0].Protocol != "http" || runtime.runtime.config.Inbounds[1].Protocol != "vless" {
		t.Fatalf("symmetric inbounds = %+v", runtime.runtime.config.Inbounds)
	}
	for _, inbound := range runtime.runtime.config.Inbounds {
		if inbound.Listen != "127.0.0.1" || inbound.Port == 0 {
			t.Fatalf("non-loopback or unassigned inbound: %+v", inbound)
		}
	}
	if len(runtime.runtime.config.Outbounds) != 3 || runtime.runtime.config.Outbounds[0].Protocol != "blackhole" || runtime.runtime.config.Outbounds[1].Protocol != "vless" || runtime.runtime.config.Outbounds[2].Protocol != "freedom" {
		t.Fatalf("symmetric outbounds = %+v", runtime.runtime.config.Outbounds)
	}
	if got := runtime.runtime.config.Outbounds[1].Settings.(xrayVLESSOutboundSettings).VNext[0].Address; got != "127.0.0.1" {
		t.Fatalf("VLESS server address = %q, want loopback", got)
	}
	rules := runtime.runtime.config.Routing.Rules
	if len(rules) != 1 || rules[0].OutboundTag != "synthetic-vless" || len(rules[0].InboundTag) != 1 || rules[0].InboundTag[0] != "local-client" {
		t.Fatalf("default route policy is not fail-closed: %+v", rules)
	}
	for _, rule := range rules {
		if rule.OutboundTag == "loopback-test-destination" {
			t.Fatalf("default runtime unexpectedly permits local destination traffic: %+v", rule)
		}
	}
	withTestEndpoint, err := NewLocalSymmetric(LocalPairOptions{ExecutablePath: "unused-for-generation", LocalDestinationPort: 8080}, context.Background())
	if err != nil {
		t.Fatal("generate runtime with explicit local test endpoint")
	}
	allowedRules := withTestEndpoint.runtime.config.Routing.Rules
	if len(allowedRules) != 2 || allowedRules[1].OutboundTag != "loopback-test-destination" || allowedRules[1].InboundTag[0] != "local-server" {
		t.Fatalf("explicit server route = %+v", allowedRules)
	}
	freedom := withTestEndpoint.runtime.config.Outbounds[2].Settings.(xrayFreedomSettings)
	if len(freedom.FinalRules) != 1 || freedom.FinalRules[0].Action != "allow" || freedom.FinalRules[0].Network != "tcp" || freedom.FinalRules[0].Port != 8080 || len(freedom.FinalRules[0].IP) != 1 || freedom.FinalRules[0].IP[0] != "127.0.0.1/32" {
		t.Fatalf("explicit loopback destination restriction = %+v", freedom.FinalRules)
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

func TestSymmetricXrayInvalidConfigIsClassifiedAndCleaned(t *testing.T) {
	executable := xrayTestExecutable(t)
	runtime, err := NewLocalSymmetric(LocalPairOptions{ExecutablePath: executable}, context.Background())
	if err != nil {
		t.Fatal("create symmetric Xray runtime")
	}
	runtime.runtime.config.Inbounds[1].Protocol = "not-a-real-xray-inbound"
	core, err := NewCore(runtime)
	if err != nil {
		t.Fatal("create symmetric Data Plane core")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	err = core.Start(ctx)
	var runtimeErr *RuntimeError
	if err == nil || !errors.As(err, &runtimeErr) || runtimeErr.Kind != ErrorConfiguration {
		t.Fatalf("invalid symmetric config result = %v", err)
	}
	if got := runtime.Snapshot(); got.State != StateFailed || got.Error != ErrorConfiguration || runtime.RuntimeInstances() != 0 {
		t.Fatalf("invalid symmetric config status = %+v; instances=%d", got, runtime.RuntimeInstances())
	}
	runtime.runtime.mu.RLock()
	tempDir := runtime.runtime.tempDir
	runtime.runtime.mu.RUnlock()
	if tempDir != "" {
		t.Fatalf("invalid symmetric config left a runtime directory: %s", filepath.Base(tempDir))
	}
}

func TestSymmetricXrayLocalE2E(t *testing.T) {
	executable := xrayTestExecutable(t)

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
	runtimeCtx, cancelRuntime := context.WithCancel(context.Background())
	defer cancelRuntime()
	runtime, err := NewLocalSymmetric(LocalPairOptions{ExecutablePath: executable, LocalDestinationPort: destinationPort}, runtimeCtx)
	if err != nil {
		t.Fatal("generate symmetric Xray runtime")
	}
	core, err := NewCore(runtime)
	if err != nil {
		t.Fatal("create symmetric Data Plane core")
	}
	t.Cleanup(func() {
		cancelRuntime()
		stopCoreForTest(core)
	})
	if err := core.Start(context.Background()); err != nil {
		t.Fatalf("start symmetric Xray runtime: %v", err)
	}
	snapshot := core.Snapshot()
	if snapshot.State != StateReady || snapshot.Health != HealthHealthy || snapshot.Version != RequiredXrayVersion || runtime.RuntimeInstances() != 1 {
		t.Fatalf("symmetric Xray readiness snapshot = %+v; instances=%d", snapshot, runtime.RuntimeInstances())
	}
	proxyURL, err := url.Parse("http://" + runtime.ProxyAddress())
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

	configPath := runtime.runtime.configPath
	watchDone := runtime.runtime.watchDone
	serverCredential := runtime.runtime.config.Inbounds[1].Settings.(xrayVLESSInboundSettings).Users[0].ID
	if configPath == "" || filepath.Dir(configPath) == "." {
		t.Fatal("symmetric config was not written under an owned temporary directory")
	}
	if strings.Contains(strings.Join(runtime.runtime.cmd.Args, " "), serverCredential) {
		t.Fatal("credential was passed in subprocess arguments")
	}
	if info, err := os.Stat(configPath); err != nil {
		t.Fatalf("stat private runtime configuration: %v", err)
	} else if info.Mode().Perm() != 0o600 {
		t.Fatalf("runtime config permissions = %o, want 600", info.Mode().Perm())
	}

	if err := killOwnedProcessForTest(runtime.runtime); err != nil {
		t.Fatalf("simulate unexpected Xray exit: %v", err)
	}
	waitForState(t, runtime.runtime, StateFailed)
	waitForDone(t, watchDone)
	serverSnapshot := runtime.runtime.Snapshot()
	if serverSnapshot.Error != ErrorProcessExited || serverSnapshot.Health != HealthUnhealthy {
		t.Fatalf("unexpected Xray exit snapshot = %+v", serverSnapshot)
	}
	if _, err := os.Stat(configPath); !os.IsNotExist(err) {
		t.Fatalf("unexpected process exit left runtime config behind (stat error: %v)", err)
	}
	if runtime.RuntimeInstances() != 0 {
		t.Fatalf("unexpected process exit left %d owned runtimes", runtime.RuntimeInstances())
	}
	cancelRuntime()
	if err := core.Stop(context.Background()); err != nil {
		t.Fatalf("finish failed symmetric runtime cleanup: %v", err)
	}
	if runtime.runtime.Snapshot().ForcedStop {
		t.Fatal("normal cancellation unexpectedly required forced termination")
	}
	if !portIsAvailable(t, runtime.ProxyAddress()) || !portIsAvailable(t, runtime.ServerAddress()) {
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
