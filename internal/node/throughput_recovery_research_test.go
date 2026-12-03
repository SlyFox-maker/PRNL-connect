//go:build linux

package node

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/libp2p/go-libp2p/core/crypto"
	"github.com/libp2p/go-libp2p/core/peer"
)

func TestDataThroughputRecoveryResearch(t *testing.T) {
	if os.Getenv("PRNL_THROUGHPUT_RESEARCH") != "1" {
		t.Skip("set PRNL_THROUGHPUT_RESEARCH=1 to run recovery-under-load research")
	}
	if err := throughputResourceGuard(); err != nil {
		t.Skipf("resource guard: %v", err)
	}
	results := openThroughputResults(t)
	root := t.TempDir()
	keyA, _, err := crypto.GenerateEd25519Key(nil)
	if err != nil {
		t.Fatal(err)
	}
	keyB, _, err := crypto.GenerateEd25519Key(nil)
	if err != nil {
		t.Fatal(err)
	}
	serializedKey, err := crypto.MarshalPrivateKey(keyB)
	if err != nil {
		t.Fatal(err)
	}
	keyPath := filepath.Join(root, "worker-identity.key")
	if err := os.WriteFile(keyPath, serializedKey, 0o600); err != nil {
		t.Fatal(err)
	}
	token := make([]byte, 32)
	if _, err := rand.Read(token); err != nil {
		t.Fatal(err)
	}
	tokenPath := filepath.Join(root, "test-token.bin")
	if err := os.WriteFile(tokenPath, token, 0o600); err != nil {
		t.Fatal(err)
	}
	listen := fmt.Sprintf("/ip4/127.0.0.1/tcp/%d", reserveTestTCPPort(t))
	registryA := filepath.Join(root, "a-network-state.json")
	registryB := filepath.Join(root, "b-network-state.json")
	a, err := StartWithOptions(context.Background(), keyA, Options{
		ListenAddresses: []string{"/ip4/127.0.0.1/tcp/0"}, RegistryPath: registryA,
		RelayMode: "disabled", STUNMode: "disabled", DisableHolePunching: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = a.Close() })
	ready := filepath.Join(root, "worker-ready.json")
	worker := startThroughputWorker(t, keyPath, tokenPath, registryB, listen, ready)
	first, err := waitThroughputWorkerReady(worker, ready, 15*time.Second)
	if err != nil {
		worker.stop()
		t.Fatal(err)
	}
	expectedID, err := peer.IDFromPrivateKey(keyB)
	if err != nil {
		worker.stop()
		t.Fatal(err)
	}
	if first.PeerID != expectedID.String() {
		worker.stop()
		t.Fatal("worker started with an unexpected identity")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	err = a.AddEntryPoint(ctx, first.Address)
	cancel()
	if err != nil {
		worker.stop()
		t.Fatalf("initial connection: %v", err)
	}
	baseline := readThroughputMetrics(a)
	type outcome struct {
		sent int64
		err  error
	}
	transfer := make(chan outcome, 1)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
		defer cancel()
		sent, _, err := sendThroughputStream(ctx, a, expectedID, token, 50<<20)
		transfer <- outcome{sent, err}
	}()
	time.Sleep(200 * time.Millisecond)
	killedAt := time.Now()
	worker.stop()
	interrupted := <-transfer
	if interrupted.err == nil {
		t.Fatal("stream reported success after remote process termination")
	}
	if err := os.Remove(ready); err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	worker = startThroughputWorker(t, keyPath, tokenPath, registryB, listen, ready)
	defer worker.stop()
	restarted, err := waitThroughputWorkerReady(worker, ready, 15*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if restarted.PeerID != first.PeerID {
		t.Fatalf("Peer ID changed after restart: %s != %s", restarted.PeerID, first.PeerID)
	}
	recoveryStart := time.Now()
	if err := waitFor(30*time.Second, func() bool { return a.Connected(expectedID) }); err != nil {
		t.Fatalf("Recovery did not reconnect after restart: %v", err)
	}
	recoveryTime := time.Since(recoveryStart)
	ctx, cancel = context.WithTimeout(context.Background(), 10*time.Second)
	pingRTT, pingErr := a.Ping(ctx, expectedID)
	state, controlErr := a.ControlState(ctx, expectedID)
	cancel()
	if pingErr != nil || controlErr != nil || state.PeerID != restarted.PeerID {
		t.Fatalf("post-recovery Ping/Control failed: ping=%v control=%v", pingErr, controlErr)
	}
	ctx, cancel = context.WithTimeout(context.Background(), 20*time.Second)
	sent, digest, err := sendThroughputStream(ctx, a, expectedID, token, 1<<20)
	cancel()
	if err != nil || sent != 1<<20 {
		t.Fatalf("new transfer after recovery: sent=%d err=%v", sent, err)
	}
	record := map[string]any{
		"scenario": "recovery-process-kill", "interrupted_bytes_sent": interrupted.sent,
		"interrupted_stream_error": interrupted.err.Error(), "false_success": false,
		"same_peer_id": true, "recovery_ms": recoveryTime.Milliseconds(),
		"post_recovery_ping_ms": float64(pingRTT.Microseconds()) / 1000,
		"post_recovery_control": true, "post_recovery_transfer_bytes": sent,
		"post_recovery_sha256":  fmt.Sprintf("%x", digest),
		"elapsed_since_kill_ms": time.Since(killedAt).Milliseconds(),
		"resources":             readThroughputMetrics(a), "baseline": baseline,
	}
	if err := results.write(record); err != nil {
		t.Fatal(err)
	}
}

func TestDataThroughputGracefulRecoveryResearch(t *testing.T) {
	if os.Getenv("PRNL_THROUGHPUT_RESEARCH") != "1" {
		t.Skip("set PRNL_THROUGHPUT_RESEARCH=1 to run graceful recovery-under-load research")
	}
	if err := throughputResourceGuard(); err != nil {
		t.Skipf("resource guard: %v", err)
	}
	results := openThroughputResults(t)
	root := t.TempDir()
	keyA, _, err := crypto.GenerateEd25519Key(nil)
	if err != nil {
		t.Fatal(err)
	}
	keyB, _, err := crypto.GenerateEd25519Key(nil)
	if err != nil {
		t.Fatal(err)
	}
	port := reserveTestTCPPort(t)
	listen := fmt.Sprintf("/ip4/127.0.0.1/tcp/%d", port)
	registryA, registryB := filepath.Join(root, "a-network-state.json"), filepath.Join(root, "b-network-state.json")
	startA := func() *Node {
		n, err := StartWithOptions(context.Background(), keyA, Options{ListenAddresses: []string{"/ip4/127.0.0.1/tcp/0"}, RegistryPath: registryA, RelayMode: "disabled", STUNMode: "disabled", DisableHolePunching: true})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = n.Close() })
		return n
	}
	startB := func() *Node {
		n, err := StartWithOptions(context.Background(), keyB, Options{ListenAddresses: []string{listen}, RegistryPath: registryB, RelayMode: "disabled", STUNMode: "disabled", DisableHolePunching: true})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = n.Close() })
		return n
	}
	a, b := startA(), startB()
	token := randomThroughputToken(t)
	installThroughputHandler(t, b, token, 10*time.Millisecond)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	err = a.AddEntryPoint(ctx, b.ListenAddresses()[0])
	cancel()
	if err != nil {
		t.Fatalf("initial connection: %v", err)
	}
	remoteID := b.host.ID()
	baseline := readThroughputMetrics(a, b)
	type result struct {
		n   int64
		err error
	}
	done := make(chan result, 1)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
		defer cancel()
		n, _, err := sendThroughputStream(ctx, a, remoteID, token, 50<<20)
		done <- result{n, err}
	}()
	time.Sleep(200 * time.Millisecond)
	closedAt := time.Now()
	if err := b.Close(); err != nil {
		t.Fatalf("graceful close during transfer: %v", err)
	}
	interrupted := <-done
	if interrupted.err == nil {
		t.Fatal("stream reported success after graceful Core shutdown")
	}
	b = startB()
	installThroughputHandler(t, b, token, 0)
	recoveryStart := time.Now()
	if err := waitFor(30*time.Second, func() bool { return a.Connected(remoteID) }); err != nil {
		t.Fatalf("Recovery did not reconnect after graceful restart: %v", err)
	}
	recovery := time.Since(recoveryStart)
	ctx, cancel = context.WithTimeout(context.Background(), 10*time.Second)
	ping, pingErr := a.Ping(ctx, remoteID)
	state, controlErr := a.ControlState(ctx, remoteID)
	cancel()
	if pingErr != nil || controlErr != nil || state.PeerID != b.PeerID() {
		t.Fatalf("Ping/Control after graceful recovery: %v / %v", pingErr, controlErr)
	}
	ctx, cancel = context.WithTimeout(context.Background(), 15*time.Second)
	sent, digest, transferErr := sendThroughputStream(ctx, a, remoteID, token, 1<<20)
	cancel()
	if transferErr != nil || sent != 1<<20 {
		t.Fatalf("post-recovery stream: bytes=%d err=%v", sent, transferErr)
	}
	if err := results.write(map[string]any{"scenario": "recovery-graceful-shutdown", "interrupted_bytes_sent": interrupted.n, "interrupted_stream_error": interrupted.err.Error(), "false_success": false, "same_peer_id": true, "recovery_ms": recovery.Milliseconds(), "post_recovery_ping_ms": float64(ping.Microseconds()) / 1000, "post_recovery_control": true, "post_recovery_transfer_bytes": sent, "post_recovery_sha256": hex.EncodeToString(digest[:]), "elapsed_since_shutdown_ms": time.Since(closedAt).Milliseconds(), "resources": readThroughputMetrics(a, b), "baseline": baseline}); err != nil {
		t.Fatal(err)
	}
}

func TestThroughputWorkerProcess(t *testing.T) {
	if os.Getenv("PRNL_THROUGHPUT_WORKER") != "1" {
		return
	}
	keyBytes, err := os.ReadFile(os.Getenv("PRNL_THROUGHPUT_WORKER_KEY"))
	if err != nil {
		t.Fatal(err)
	}
	key, err := crypto.UnmarshalPrivateKey(keyBytes)
	if err != nil {
		t.Fatal(err)
	}
	token, err := os.ReadFile(os.Getenv("PRNL_THROUGHPUT_WORKER_TOKEN"))
	if err != nil || len(token) != 32 {
		t.Fatal("invalid test-only stream token")
	}
	n, err := StartWithOptions(context.Background(), key, Options{
		ListenAddresses: []string{os.Getenv("PRNL_THROUGHPUT_WORKER_LISTEN")},
		RegistryPath:    os.Getenv("PRNL_THROUGHPUT_WORKER_REGISTRY"),
		RelayMode:       "disabled", STUNMode: "disabled", DisableHolePunching: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	installThroughputHandler(t, n, token, 10*time.Millisecond)
	ready := map[string]string{"peer_id": n.PeerID(), "address": n.ListenAddresses()[0]}
	data, err := json.Marshal(ready)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(os.Getenv("PRNL_THROUGHPUT_WORKER_READY"), data, 0o600); err != nil {
		t.Fatal(err)
	}
	select {}
}

type throughputWorkerInfo struct {
	PeerID  string `json:"peer_id"`
	Address string `json:"address"`
}
type throughputWorker struct{ command *exec.Cmd }

func startThroughputWorker(t *testing.T, key, token, registry, listen, ready string) *throughputWorker {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^TestThroughputWorkerProcess$")
	cmd.Env = append(os.Environ(), "PRNL_THROUGHPUT_WORKER=1", "PRNL_THROUGHPUT_WORKER_KEY="+key,
		"PRNL_THROUGHPUT_WORKER_TOKEN="+token, "PRNL_THROUGHPUT_WORKER_REGISTRY="+registry,
		"PRNL_THROUGHPUT_WORKER_LISTEN="+listen, "PRNL_THROUGHPUT_WORKER_READY="+ready)
	cmd.Stdout, cmd.Stderr = io.Discard, io.Discard
	if err := cmd.Start(); err != nil {
		t.Fatalf("start test-only worker: %v", err)
	}
	w := &throughputWorker{command: cmd}
	t.Cleanup(func() { w.stop() })
	return w
}

func (w *throughputWorker) stop() {
	if w == nil || w.command == nil || w.command.Process == nil || w.command.ProcessState != nil {
		return
	}
	_ = w.command.Process.Kill()
	_ = w.command.Wait()
}

func waitThroughputWorkerReady(w *throughputWorker, path string, timeout time.Duration) (throughputWorkerInfo, error) {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if data, err := os.ReadFile(path); err == nil {
			var info throughputWorkerInfo
			if err := json.Unmarshal(data, &info); err != nil {
				return info, err
			}
			if info.PeerID != "" && info.Address != "" {
				return info, nil
			}
		}
		if w.command.ProcessState != nil {
			return throughputWorkerInfo{}, fmt.Errorf("worker exited before readiness")
		}
		time.Sleep(25 * time.Millisecond)
	}
	return throughputWorkerInfo{}, fmt.Errorf("worker readiness timeout")
}
