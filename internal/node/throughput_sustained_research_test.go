//go:build linux

package node

import (
	"context"
	"io"
	"os"
	"runtime"
	"testing"
	"time"

	"github.com/libp2p/go-libp2p/core/crypto"
)

func TestDataThroughputSustainedResearch(t *testing.T) {
	if os.Getenv("PRNL_THROUGHPUT_RESEARCH") != "1" || os.Getenv("PRNL_THROUGHPUT_SUSTAINED") != "1" {
		t.Skip("set PRNL_THROUGHPUT_RESEARCH=1 and PRNL_THROUGHPUT_SUSTAINED=1 to run the 10-minute sustained test")
	}
	if err := throughputResourceGuard(); err != nil {
		t.Skipf("resource guard: %v", err)
	}
	results := openThroughputResults(t)
	keyA, _, err := crypto.GenerateEd25519Key(nil)
	if err != nil {
		t.Fatal(err)
	}
	keyB, _, err := crypto.GenerateEd25519Key(nil)
	if err != nil {
		t.Fatal(err)
	}
	start := func(key crypto.PrivKey) *Node {
		n, err := StartWithOptions(context.Background(), key, Options{ListenAddresses: []string{"/ip4/127.0.0.1/tcp/0"}, RegistryPath: t.TempDir() + "/network-state.json", RelayMode: "disabled", STUNMode: "disabled", DisableHolePunching: true})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = n.Close() })
		return n
	}
	a, b := start(keyA), start(keyB)
	token := randomThroughputToken(t)
	installThroughputHandler(t, b, token, 10*time.Millisecond)
	if err := connectThroughputPair(throughputPair{a, b}); err != nil {
		t.Fatalf("connect sustained-test pair: %v", err)
	}
	baseline := readThroughputMetrics(a, b)
	sampler := startThroughputSampler(a, b)
	startAt := time.Now()
	deadline := startAt.Add(10 * time.Minute)
	nextReport := startAt.Add(time.Minute)
	var total int64
	var interval int64
	livenessChecked := false
	stopReason := "duration_reached"
	for time.Now().Before(deadline) {
		if err := throughputResourceGuard(); err != nil {
			stopReason = "resource_guard: " + err.Error()
			break
		}
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		ch := make(chan error, 1)
		go func() {
			n, _, err := sendThroughputStream(ctx, a, b.host.ID(), token, 10<<20)
			if err == nil && n != 10<<20 {
				err = io.ErrUnexpectedEOF
			}
			ch <- err
		}()
		if !livenessChecked && time.Now().After(nextReport.Add(-time.Second)) {
			time.Sleep(20 * time.Millisecond)
			pingCtx, pingCancel := context.WithTimeout(ctx, 5*time.Second)
			_, pingErr := a.Ping(pingCtx, b.host.ID())
			state, controlErr := a.ControlState(pingCtx, b.host.ID())
			message, chatErr := a.SendChat(pingCtx, b.host.ID(), "sustained load liveness check")
			pingCancel()
			if pingErr != nil || controlErr != nil || state.PeerID != b.PeerID() || chatErr != nil || message.Status != "delivered" {
				cancel()
				t.Fatalf("protocol liveness under sustained load: Ping=%v Control=%v Chat=%v", pingErr, controlErr, chatErr)
			}
			livenessChecked = true
		}
		err := <-ch
		cancel()
		if err != nil {
			stopReason = "transfer_error: " + err.Error()
			break
		}
		total += 10 << 20
		interval += 10 << 20
		if !time.Now().Before(nextReport) {
			elapsed := time.Since(nextReport.Add(-time.Minute))
			record := throughputRecord{Scenario: "sustained-minute", Transport: "tcp", Streams: 1, BytesSent: interval, BytesReceived: interval, DurationMillis: elapsed.Milliseconds(), Verified: true, Outcome: "completed", Baseline: baseline, Peak: readThroughputMetrics(a, b), After: readThroughputMetrics(a, b)}
			if elapsed > 0 {
				record.MiBPerSecond = float64(interval) / (1 << 20) / elapsed.Seconds()
			}
			if err := results.write(record); err != nil {
				t.Fatal(err)
			}
			interval = 0
			nextReport = nextReport.Add(time.Minute)
			livenessChecked = false
		}
	}
	elapsed := time.Since(startAt)
	peak := sampler.finish()
	closeA := a.Close()
	closeB := b.Close()
	runtime.GC()
	time.Sleep(250 * time.Millisecond)
	after := readThroughputMetrics(a, b)
	final := map[string]any{"scenario": "sustained-summary", "transport": "tcp", "duration_ms": elapsed.Milliseconds(), "bytes_verified": total, "stop_reason": stopReason, "baseline": baseline, "peak": peak, "after_close": after, "close_errors": []any{closeA, closeB}}
	if err := results.write(final); err != nil {
		t.Fatal(err)
	}
	if elapsed < time.Minute {
		t.Fatalf("sustained test stopped before one minute: %s", stopReason)
	}
}
