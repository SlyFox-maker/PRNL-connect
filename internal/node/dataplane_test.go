package node

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/libp2p/go-libp2p/core/crypto"
	"github.com/pornaul/pornaul/internal/dataplane"
)

func TestUnavailableXrayDoesNotAffectConnectivityCore(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	newKey := func() crypto.PrivKey {
		t.Helper()
		key, _, err := crypto.GenerateEd25519Key(nil)
		if err != nil {
			t.Fatal("generate in-memory test identity")
		}
		return key
	}
	options := func(name string) Options {
		return Options{
			ListenAddresses: []string{"/ip4/127.0.0.1/tcp/0"},
			RegistryPath:    filepath.Join(t.TempDir(), name+"-registry.json"),
			RelayMode:       "disabled", STUNMode: "disabled", DisableHolePunching: true,
		}
	}
	entryOptions := options("entry")
	entryOptions.Bootstrap = true
	entry, err := StartWithOptions(ctx, newKey(), entryOptions)
	if err != nil {
		t.Fatalf("start loopback entry Node: %v", err)
	}
	defer entry.Close()
	peerOptions := options("peer")
	peerOptions.BootstrapPeer = entry.ListenAddresses()[0]
	peerOptions.XrayExecutablePath = filepath.Join(t.TempDir(), "missing-xray")
	local, err := StartWithOptions(ctx, newKey(), peerOptions)
	if err != nil {
		t.Fatalf("start Node without Xray: %v", err)
	}
	defer local.Close()
	if initial := local.Snapshot().DataPlane; initial.State != "disabled" || initial.RuntimeInstances != 0 {
		t.Fatalf("Data Plane did not start disabled: %+v", initial)
	}
	remoteID := entry.host.ID()
	if err := local.Connect(ctx, remoteID); err != nil {
		t.Fatalf("connect before Xray attempt: %v", err)
	}
	if _, err := local.ControlState(ctx, remoteID); err != nil {
		t.Fatalf("Control Protocol before Xray attempt: %v", err)
	}
	if _, err := local.Ping(ctx, remoteID); err != nil {
		t.Fatalf("Ping before Xray attempt: %v", err)
	}
	if _, err := local.SendChat(ctx, remoteID, "before-xray-failure"); err != nil {
		t.Fatalf("Chat before Xray attempt: %v", err)
	}

	const concurrentStarts = 6
	startGate := make(chan struct{})
	var group sync.WaitGroup
	errResults := make(chan error, concurrentStarts)
	for i := 0; i < concurrentStarts; i++ {
		group.Add(1)
		go func() {
			defer group.Done()
			<-startGate
			startCtx, startCancel := context.WithTimeout(ctx, 5*time.Second)
			defer startCancel()
			errResults <- local.StartDataPlane(startCtx)
		}()
	}
	close(startGate)
	group.Wait()
	close(errResults)
	for err := range errResults {
		if err == nil {
			t.Fatal("missing Xray executable unexpectedly started")
		}
	}
	failed := local.DataPlaneSnapshot()
	if failed.State != "unavailable" || failed.LastError != dataplane.ErrorExecutable || failed.RuntimeInstances != 0 {
		t.Fatalf("missing-Xray Data Plane status = %+v", failed)
	}
	if !local.Connected(remoteID) {
		t.Fatal("missing Xray changed the authenticated libp2p connection")
	}
	if _, err := local.ControlState(ctx, remoteID); err != nil {
		t.Fatalf("Control Protocol after Xray failure: %v", err)
	}
	if _, err := local.Ping(ctx, remoteID); err != nil {
		t.Fatalf("Ping after Xray failure: %v", err)
	}
	if _, err := local.SendChat(ctx, remoteID, "after-xray-failure"); err != nil {
		t.Fatalf("Chat after Xray failure: %v", err)
	}
	coreSnapshot := local.Snapshot()
	if !coreSnapshot.ControlReady || !coreSnapshot.DHTServing || coreSnapshot.DataPlane.State != "unavailable" {
		t.Fatalf("Core service state changed after Xray failure: control=%t dht=%t data=%+v", coreSnapshot.ControlReady, coreSnapshot.DHTServing, coreSnapshot.DataPlane)
	}
}

func TestNodeOwnsOneSymmetricXrayPerProfile(t *testing.T) {
	executable := os.Getenv("PORNAUL_XRAY_EXECUTABLE")
	if executable == "" {
		t.Skip("set PORNAUL_XRAY_EXECUTABLE to the verified Xray v26.11.9 executable")
	}
	startNode := func(name string, bootstrap bool, bootstrapPeer string) *Node {
		t.Helper()
		key, _, err := crypto.GenerateEd25519Key(nil)
		if err != nil {
			t.Fatal("generate profile test identity")
		}
		n, err := StartWithOptions(context.Background(), key, Options{
			ListenAddresses: []string{"/ip4/127.0.0.1/tcp/0"},
			RegistryPath:    filepath.Join(t.TempDir(), name+"-registry.json"),
			RelayMode:       "disabled", STUNMode: "disabled", DisableHolePunching: true,
			Bootstrap: bootstrap, BootstrapPeer: bootstrapPeer,
			XrayExecutablePath: executable,
		})
		if err != nil {
			t.Fatalf("start isolated profile %s: %v", name, err)
		}
		t.Cleanup(func() { _ = n.Close() })
		return n
	}
	first := startNode("first", true, "")
	second := startNode("second", false, first.ListenAddresses()[0])
	if got := first.DataPlaneSnapshot(); got.State != "disabled" || got.RuntimeInstances != 0 {
		t.Fatalf("profile started Xray without an explicit action: %+v", got)
	}
	startCtx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	if err := first.StartDataPlane(startCtx); err != nil {
		t.Fatalf("start first profile Data Plane: %v", err)
	}
	if err := second.StartDataPlane(startCtx); err != nil {
		t.Fatalf("start second profile Data Plane: %v", err)
	}
	firstStatus, secondStatus := first.DataPlaneSnapshot(), second.DataPlaneSnapshot()
	for label, status := range map[string]DataPlaneSnapshot{"first": firstStatus, "second": secondStatus} {
		if status.State != "ready" || !status.Ready || status.Version != dataplane.RequiredXrayVersion || status.RuntimeInstances != 1 || status.ClientState != "ready" || status.ServerState != "ready" {
			t.Fatalf("%s profile Data Plane status = %+v", label, status)
		}
	}
	if first.dataPlaneAdapter.ProxyAddress() == second.dataPlaneAdapter.ProxyAddress() || first.dataPlaneAdapter.ServerAddress() == second.dataPlaneAdapter.ServerAddress() {
		t.Fatal("isolated profile Xray endpoints conflict")
	}
	if err := first.StopDataPlane(startCtx); err != nil {
		t.Fatalf("stop first profile Data Plane: %v", err)
	}
	if got := first.DataPlaneSnapshot(); got.State != "disabled" || got.RuntimeInstances != 0 {
		t.Fatalf("stopped profile Data Plane status = %+v", got)
	}
	if got := second.DataPlaneSnapshot(); got.State != "ready" || got.RuntimeInstances != 1 {
		t.Fatalf("stopping the first profile affected the second: %+v", got)
	}
	if err := first.StartDataPlane(startCtx); err != nil {
		t.Fatalf("restart first profile Data Plane: %v", err)
	}
	if err := first.Close(); err != nil {
		t.Fatalf("close first profile Node: %v", err)
	}
	if got := first.DataPlaneSnapshot(); got.RuntimeInstances != 0 || got.State != "disabled" {
		t.Fatalf("Node close leaked its Xray child: %+v", got)
	}
	if got := second.DataPlaneSnapshot(); got.State != "ready" || got.RuntimeInstances != 1 {
		t.Fatalf("closing the first profile affected the second: %+v", got)
	}
}

func TestUnexpectedXrayExitLeavesConnectivityCoreOperational(t *testing.T) {
	realXray := os.Getenv("PORNAUL_XRAY_EXECUTABLE")
	if realXray == "" {
		t.Skip("set PORNAUL_XRAY_EXECUTABLE to the verified Xray v26.11.9 executable")
	}
	shim, err := os.Executable()
	if err != nil {
		t.Fatalf("locate test-owned runtime shim: %v", err)
	}
	t.Setenv(testXrayShimEnabled, "1")
	t.Setenv(testXrayRealPath, realXray)
	t.Setenv(testXrayExitAfter, "750ms")
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	newKey := func() crypto.PrivKey {
		t.Helper()
		key, _, err := crypto.GenerateEd25519Key(nil)
		if err != nil {
			t.Fatal("generate in-memory test identity")
		}
		return key
	}
	baseOptions := func(name string) Options {
		return Options{
			ListenAddresses: []string{"/ip4/127.0.0.1/tcp/0"},
			RegistryPath:    filepath.Join(t.TempDir(), name+"-registry.json"),
			RelayMode:       "disabled", STUNMode: "disabled", DisableHolePunching: true,
		}
	}
	entryOptions := baseOptions("entry")
	entryOptions.Bootstrap = true
	entry, err := StartWithOptions(ctx, newKey(), entryOptions)
	if err != nil {
		t.Fatalf("start loopback entry Node: %v", err)
	}
	defer entry.Close()
	localOptions := baseOptions("local")
	localOptions.BootstrapPeer = entry.ListenAddresses()[0]
	localOptions.XrayExecutablePath = shim
	local, err := StartWithOptions(ctx, newKey(), localOptions)
	if err != nil {
		t.Fatalf("start Node with test runtime shim: %v", err)
	}
	defer local.Close()
	remoteID := entry.host.ID()
	if err := local.Connect(ctx, remoteID); err != nil {
		t.Fatalf("connect before unexpected Xray exit: %v", err)
	}
	if _, err := local.ControlState(ctx, remoteID); err != nil {
		t.Fatalf("Control before unexpected Xray exit: %v", err)
	}
	if _, err := local.Ping(ctx, remoteID); err != nil {
		t.Fatalf("Ping before unexpected Xray exit: %v", err)
	}
	if _, err := local.SendChat(ctx, remoteID, "before-unexpected-xray-exit"); err != nil {
		t.Fatalf("Chat before unexpected Xray exit: %v", err)
	}
	if err := local.StartDataPlane(ctx); err != nil {
		t.Fatalf("start Xray runtime before simulated exit: %v", err)
	}
	if err := waitFor(5*time.Second, func() bool { return local.DataPlaneSnapshot().State == "failed" }); err != nil {
		t.Fatalf("unexpected Xray exit was not reported: %v; status=%+v", err, local.DataPlaneSnapshot())
	}
	dataPlane := local.DataPlaneSnapshot()
	if dataPlane.LastError != dataplane.ErrorProcessExited || dataPlane.RuntimeInstances != 0 {
		t.Fatalf("unexpected Xray exit status = %+v", dataPlane)
	}
	coreSnapshot := local.Snapshot()
	if !coreSnapshot.ControlReady || !coreSnapshot.DHTServing || coreSnapshot.DataPlane.State != "failed" || !local.Connected(remoteID) {
		t.Fatalf("unexpected Xray exit changed Core state: snapshot=%+v connected=%t", coreSnapshot, local.Connected(remoteID))
	}
	if _, err := local.ControlState(ctx, remoteID); err != nil {
		t.Fatalf("Control after unexpected Xray exit: %v", err)
	}
	if _, err := local.Ping(ctx, remoteID); err != nil {
		t.Fatalf("Ping after unexpected Xray exit: %v", err)
	}
	if _, err := local.SendChat(ctx, remoteID, "after-unexpected-xray-exit"); err != nil {
		t.Fatalf("Chat after unexpected Xray exit: %v", err)
	}
}
