//go:build linux

package node

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/libp2p/go-libp2p/core/crypto"
	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/libp2p/go-libp2p/core/protocol"
)

// This opt-in, Linux-only test harness registers an ephemeral test protocol.
// It is not present in production binaries.
const throughputTestProtocol protocol.ID = "/pornaul/research-throughput/1.0.0"

const (
	throughputTestChunk = 64 << 10
	throughputTestMax   = int64(1 << 30)
)

type throughputMetrics struct {
	At                  time.Time `json:"at"`
	RSSBytes            uint64    `json:"rss_bytes"`
	HeapAllocBytes      uint64    `json:"heap_alloc_bytes"`
	HeapSysBytes        uint64    `json:"heap_sys_bytes"`
	Goroutines          int       `json:"goroutines"`
	FileDescriptors     int       `json:"file_descriptors"`
	EndpointConnections int       `json:"endpoint_connections"`
	Streams             int       `json:"streams"`
	MemAvailableBytes   uint64    `json:"mem_available_bytes"`
	ProcessCPUSeconds   float64   `json:"process_cpu_seconds"`
}

type throughputRecord struct {
	Scenario         string            `json:"scenario"`
	Transport        string            `json:"transport,omitempty"`
	Streams          int               `json:"streams,omitempty"`
	StreamRatesMiB   []float64         `json:"stream_rates_mib_per_second,omitempty"`
	JainFairness     float64           `json:"jain_fairness,omitempty"`
	BytesSent        int64             `json:"bytes_sent"`
	BytesReceived    int64             `json:"bytes_received"`
	DurationMillis   int64             `json:"duration_ms"`
	MiBPerSecond     float64           `json:"mib_per_second"`
	SHA256           string            `json:"sha256,omitempty"`
	Verified         bool              `json:"verified"`
	ConnectionType   string            `json:"connection_type,omitempty"`
	Outcome          string            `json:"outcome,omitempty"`
	PingBeforeMillis float64           `json:"ping_before_ms,omitempty"`
	PingDuringMillis float64           `json:"ping_during_ms,omitempty"`
	ControlDuring    bool              `json:"control_during,omitempty"`
	ChatDuring       bool              `json:"chat_during,omitempty"`
	RelayByteLimit   int64             `json:"relay_byte_limit,omitempty"`
	RelayTimeLimitMs int64             `json:"relay_time_limit_ms,omitempty"`
	Baseline         throughputMetrics `json:"baseline"`
	Peak             throughputMetrics `json:"peak"`
	After            throughputMetrics `json:"after"`
	Error            string            `json:"error,omitempty"`
}

func TestDataThroughputResearch(t *testing.T) {
	if os.Getenv("PRNL_THROUGHPUT_RESEARCH") != "1" {
		t.Skip("set PRNL_THROUGHPUT_RESEARCH=1 to run the bounded throughput research harness")
	}
	if err := throughputResourceGuard(); err != nil {
		t.Skipf("resource guard: %v", err)
	}
	maxMiB := throughputEnvInt("PRNL_THROUGHPUT_MAX_MIB", 500)
	if maxMiB < 1 || maxMiB > 1024 {
		t.Fatalf("PRNL_THROUGHPUT_MAX_MIB must be between 1 and 1024")
	}
	results := openThroughputResults(t)
	for _, target := range []struct{ name, address string }{
		{"tcp", "/ip4/127.0.0.1/tcp/0"},
		{"quic-v1", "/ip4/127.0.0.1/udp/0/quic-v1"},
	} {
		t.Run(target.name, func(t *testing.T) {
			pair := startThroughputPair(t, target.address)
			token := randomThroughputToken(t)
			installThroughputHandler(t, pair.a, token, 0)
			installThroughputHandler(t, pair.b, token, 0)
			if err := connectThroughputPair(pair); err != nil {
				t.Fatalf("connect %s pair: %v", target.name, err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			ping, err := pair.a.Ping(ctx, pair.b.host.ID())
			if err != nil {
				cancel()
				t.Fatalf("baseline Ping: %v", err)
			}
			state, err := pair.a.ControlState(ctx, pair.b.host.ID())
			cancel()
			if err != nil || state.PeerID != pair.b.PeerID() {
				t.Fatalf("baseline Control: %v", err)
			}
			baseline := readThroughputMetrics(pair.nodes()...)
			if err := results.write(map[string]any{"scenario": "baseline", "transport": target.name, "resources": baseline, "ping_ms": float64(ping.Microseconds()) / 1000, "control": true, "connection_type": pair.a.connectionType(pair.b.host.ID())}); err != nil {
				t.Fatal(err)
			}

			onlyMiB := throughputEnvInt("PRNL_THROUGHPUT_ONLY_SIZE_MIB", 0)
			sizes := []int64{1 << 20, 10 << 20, 50 << 20, 100 << 20, 500 << 20}
			if onlyMiB > 0 {
				sizes = []int64{int64(onlyMiB) << 20}
			} else if maxMiB < 500 {
				sizes = sizes[:0]
				for _, mib := range []int64{1, 10, 50, 100, 500} {
					if mib <= int64(maxMiB) {
						sizes = append(sizes, mib<<20)
					}
				}
			}
			if onlyMiB == 0 && maxMiB >= 1024 && os.Getenv("PRNL_THROUGHPUT_ALLOW_1G") == "1" {
				sizes = append(sizes, throughputTestMax)
			}
			if onlyMiB > 0 && (onlyMiB > maxMiB || onlyMiB > 1024 || (onlyMiB == 1024 && os.Getenv("PRNL_THROUGHPUT_ALLOW_1G") != "1")) {
				t.Fatalf("the requested isolated transfer size is not permitted by configured limits")
			}
			for _, size := range sizes {
				if err := throughputResourceGuard(); err != nil {
					t.Logf("stopped before %s transfer: %v", formatThroughputSize(size), err)
					break
				}
				record := runThroughputTransfer(t, pair, token, target.name, "direct", size, 1, baseline, ping)
				if err := results.write(record); err != nil {
					t.Fatal(err)
				}
				if !record.Verified {
					t.Fatalf("%s %s transfer failed: %s", target.name, formatThroughputSize(size), record.Error)
				}
			}

			// Every concurrency point transfers the same total 10 MiB.
			if onlyMiB > 0 {
				return
			}
			for _, count := range []int{1, 5, 10, 25, 50, 100} {
				if err := throughputResourceGuard(); err != nil {
					t.Logf("stopped at %d streams: %v", count, err)
					break
				}
				record := runConcurrentThroughput(t, pair, token, target.name, count, 10<<20, baseline)
				if err := results.write(record); err != nil {
					t.Fatal(err)
				}
				if !record.Verified && !isLibp2pStreamResourceLimit(record.Error) {
					t.Fatalf("%s %d-stream transfer failed: %s", target.name, count, record.Error)
				}
				if isLibp2pStreamResourceLimit(record.Error) {
					t.Logf("%s: default libp2p stream resource limit observed at %d concurrent streams", target.name, count)
					break
				}
			}

			record := runBidirectionalThroughput(t, pair, token, target.name, 10<<20, baseline)
			if err := results.write(record); err != nil {
				t.Fatal(err)
			}
			if !record.Verified {
				t.Fatalf("%s bidirectional test failed: %s", target.name, record.Error)
			}

			record = runControlUnderLoad(t, pair, token, target.name, 100<<20, baseline)
			if err := results.write(record); err != nil {
				t.Fatal(err)
			}
			if !record.Verified || !record.ControlDuring || !record.ChatDuring || record.PingDuringMillis <= 0 {
				t.Fatalf("protocol responsiveness under load failed: %+v", record)
			}
		})
	}
}

func TestDataThroughputRelayResearch(t *testing.T) {
	if os.Getenv("PRNL_THROUGHPUT_RESEARCH") != "1" {
		t.Skip("set PRNL_THROUGHPUT_RESEARCH=1 to run Relay throughput research")
	}
	if err := throughputResourceGuard(); err != nil {
		t.Skipf("resource guard: %v", err)
	}
	results := openThroughputResults(t)
	relay := relayTestNode(t, Options{Relay: true, DisableHolePunching: true})
	relayAddr := relay.ListenAddresses()[0]
	clientOptions := Options{RelayDiagnostic: true, ForceRelay: relayAddr, RelayOnlyPeer: relay.PeerID(), DisableHolePunching: true, STUNMode: "disabled"}
	a := relayTestNode(t, clientOptions)
	c := relayTestNode(t, clientOptions)
	if err := waitFor(20*time.Second, func() bool {
		return a.Snapshot().Relay.ForcedAddress != "" && c.Snapshot().Relay.ForcedAddress != ""
	}); err != nil {
		t.Fatalf("test Relay reservations unavailable: %v (A=%+v C=%+v)", err, a.Snapshot().Relay, c.Snapshot().Relay)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	if err := a.AddEntryPoint(ctx, c.Snapshot().Relay.ForcedAddress); err != nil {
		cancel()
		t.Fatalf("dial C through B's Relay circuit: %v", err)
	}
	if a.connectionType(c.host.ID()) != "Relayed" {
		cancel()
		t.Fatalf("expected A→B→C relay connection, got %s", a.connectionType(c.host.ID()))
	}
	for _, conn := range a.host.Network().ConnsToPeer(c.host.ID()) {
		if transportFor(conn.RemoteMultiaddr()) != "libp2p-relay-v2" {
			cancel()
			t.Fatal("A and C have a direct connection; relay-only test is invalid")
		}
	}
	if _, err := a.Ping(ctx, c.host.ID()); err != nil {
		cancel()
		t.Fatalf("Ping over Relay circuit: %v", err)
	}
	state, err := a.ControlState(ctx, c.host.ID())
	cancel()
	if err != nil || state.PeerID != c.PeerID() {
		t.Fatalf("Control Protocol over Relay circuit: %v", err)
	}
	token := randomThroughputToken(t)
	installThroughputHandler(t, c, token, 0)
	limits := DefaultRelayLimits()
	baseline := readThroughputMetrics(a, relay, c)
	if err := results.write(map[string]any{"scenario": "relay-baseline", "transport": "libp2p-relay-v2", "path": "A->B(Relay)->C", "connection_type": a.connectionType(c.host.ID()), "relay_byte_limit": limits.CircuitBytes, "relay_time_limit_ms": limits.CircuitDuration.Milliseconds(), "resources": baseline, "control": true, "ping": true}); err != nil {
		t.Fatal(err)
	}
	for _, size := range []int64{32 << 10, 64 << 10, 128 << 10} {
		if err := throughputResourceGuard(); err != nil {
			t.Logf("stopped Relay measurements: %v", err)
			break
		}
		ctx, cancel := context.WithTimeout(context.Background(), min(10*time.Minute, limits.CircuitDuration))
		sampler := startThroughputSampler(a, relay, c)
		start := time.Now()
		sent, digest, transferErr := sendThroughputStream(ctx, a, c.host.ID(), token, size)
		duration := time.Since(start)
		cancel()
		peak := sampler.finish()
		after := readThroughputMetrics(a, relay, c)
		record := throughputRecord{Scenario: "relay", Transport: "libp2p-relay-v2", Streams: 1, BytesSent: sent, BytesReceived: sent, DurationMillis: duration.Milliseconds(), Baseline: baseline, Peak: peak, After: after, ConnectionType: a.connectionType(c.host.ID()), RelayByteLimit: limits.CircuitBytes, RelayTimeLimitMs: limits.CircuitDuration.Milliseconds(), Outcome: "completed"}
		if transferErr != nil {
			record.Error = transferErr.Error()
			record.Outcome = "failed"
			if size >= limits.CircuitBytes && (strings.Contains(record.Error, "reset") || strings.Contains(record.Error, "closed") || strings.Contains(record.Error, "EOF")) {
				record.Outcome = "relay_byte_limit_observed"
			}
		} else {
			record.SHA256 = hex.EncodeToString(digest[:])
			record.Verified = sent == size
			record.MiBPerSecond = float64(sent) / (1 << 20) / duration.Seconds()
		}
		if err := results.write(record); err != nil {
			t.Fatal(err)
		}
		if transferErr != nil {
			if size < limits.CircuitBytes {
				t.Fatalf("Relay transfer of %s failed below the configured byte limit: %v", formatThroughputSize(size), transferErr)
			}
			// Reaching the configured limit closes this circuit; do not reuse it.
			break
		}
		if size > limits.CircuitBytes {
			t.Fatalf("Relay transferred %d bytes beyond configured circuit limit %d", size, limits.CircuitBytes)
		}
	}
}

func TestDataThroughputMultiPeerResearch(t *testing.T) {
	if os.Getenv("PRNL_THROUGHPUT_RESEARCH") != "1" {
		t.Skip("set PRNL_THROUGHPUT_RESEARCH=1 to run multi-peer throughput research")
	}
	if err := throughputResourceGuard(); err != nil {
		t.Skipf("resource guard: %v", err)
	}
	results := openThroughputResults(t)
	start := func() *Node {
		key, _, err := crypto.GenerateEd25519Key(nil)
		if err != nil {
			t.Fatal(err)
		}
		n, err := StartWithOptions(context.Background(), key, Options{ListenAddresses: []string{"/ip4/127.0.0.1/tcp/0"}, RegistryPath: filepath.Join(t.TempDir(), "network-state.json"), RelayMode: "disabled", STUNMode: "disabled", DisableHolePunching: true})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = n.Close() })
		return n
	}
	receiver, first, second := start(), start(), start()
	token := randomThroughputToken(t)
	installThroughputHandler(t, receiver, token, 0)
	for _, source := range []*Node{first, second} {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		err := source.host.Connect(ctx, peer.AddrInfo{ID: receiver.host.ID(), Addrs: receiver.host.Addrs()})
		cancel()
		if err != nil {
			t.Fatalf("connect sender to receiver: %v", err)
		}
	}
	baseline := readThroughputMetrics(receiver, first, second)
	type outcome struct {
		n   int64
		err error
	}
	ch := make(chan outcome, 2)
	sampler := startThroughputSampler(receiver, first, second)
	startAt := time.Now()
	for _, source := range []*Node{first, second} {
		source := source
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
			defer cancel()
			n, _, err := sendThroughputStream(ctx, source, receiver.host.ID(), token, 10<<20)
			ch <- outcome{n, err}
		}()
	}
	a, b := <-ch, <-ch
	duration := time.Since(startAt)
	peak := sampler.finish()
	if a.err != nil || b.err != nil {
		t.Fatalf("multi-peer transfer failed: A=%v B=%v", a.err, b.err)
	}
	record := throughputRecord{Scenario: "multi-peer", Transport: "tcp", Streams: 2, BytesSent: a.n + b.n, BytesReceived: a.n + b.n, DurationMillis: duration.Milliseconds(), MiBPerSecond: float64(a.n+b.n) / (1 << 20) / duration.Seconds(), Verified: a.n == 10<<20 && b.n == 10<<20, Outcome: "completed", Baseline: baseline, Peak: peak, After: readThroughputMetrics(receiver, first, second)}
	if err := results.write(record); err != nil {
		t.Fatal(err)
	}
	if !record.Verified {
		t.Fatalf("multi-peer byte count mismatch: %d", record.BytesReceived)
	}
}

type throughputPair struct{ a, b *Node }

func (p throughputPair) nodes() []*Node { return []*Node{p.a, p.b} }

func startThroughputPair(t *testing.T, address string) throughputPair {
	t.Helper()
	start := func() *Node {
		key, _, err := crypto.GenerateEd25519Key(nil)
		if err != nil {
			t.Fatal(err)
		}
		n, err := StartWithOptions(context.Background(), key, Options{ListenAddresses: []string{address}, RegistryPath: filepath.Join(t.TempDir(), "network-state.json"), PortMappingMode: "disabled", RelayMode: "disabled", STUNMode: "disabled", DisableHolePunching: true})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if err := n.Close(); err != nil {
				t.Errorf("close research Node: %v", err)
			}
		})
		return n
	}
	return throughputPair{a: start(), b: start()}
}

func connectThroughputPair(p throughputPair) error {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	return p.a.host.Connect(ctx, peer.AddrInfo{ID: p.b.host.ID(), Addrs: p.b.host.Addrs()})
}

func installThroughputHandler(t *testing.T, target *Node, token []byte, delay time.Duration) {
	t.Helper()
	target.host.SetStreamHandler(throughputTestProtocol, func(s network.Stream) {
		defer s.Close()
		_ = s.SetDeadline(time.Now().Add(5 * time.Minute))
		var header [40]byte
		if _, err := io.ReadFull(s, header[:]); err != nil {
			_ = s.Reset()
			return
		}
		if subtle.ConstantTimeCompare(header[:32], token) != 1 {
			_ = s.Reset()
			return
		}
		size := binary.BigEndian.Uint64(header[32:40])
		if size == 0 || size > uint64(throughputTestMax) {
			_ = s.Reset()
			return
		}
		h := sha256.New()
		buf := make([]byte, throughputTestChunk)
		remaining := int64(size)
		for remaining > 0 {
			count := min(int64(len(buf)), remaining)
			if _, err := io.ReadFull(s, buf[:count]); err != nil {
				_ = s.Reset()
				return
			}
			_, _ = h.Write(buf[:count])
			remaining -= count
			if delay > 0 {
				time.Sleep(delay)
			}
		}
		var ack [40]byte
		binary.BigEndian.PutUint64(ack[:8], size)
		copy(ack[8:], h.Sum(nil))
		if err := writeThroughputAll(s, ack[:]); err != nil {
			_ = s.Reset()
		}
	})
}

func runThroughputTransfer(t *testing.T, p throughputPair, token []byte, transport, scenario string, size int64, streams int, baseline throughputMetrics, ping time.Duration) throughputRecord {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	sampler := startThroughputSampler(p.nodes()...)
	start := time.Now()
	sent, digest, err := sendThroughputStream(ctx, p.a, p.b.host.ID(), token, size)
	duration := time.Since(start)
	peak := sampler.finish()
	after := readThroughputMetrics(p.nodes()...)
	r := throughputRecord{Scenario: scenario, Transport: transport, Streams: streams, BytesSent: sent, BytesReceived: sent, DurationMillis: duration.Milliseconds(), PingBeforeMillis: float64(ping.Microseconds()) / 1000, Baseline: baseline, Peak: peak, After: after, ConnectionType: p.a.connectionType(p.b.host.ID()), Outcome: "completed"}
	if err != nil {
		r.Error = err.Error()
		if isLibp2pStreamResourceLimit(r.Error) {
			r.Outcome = "libp2p_resource_limit"
		}
		return r
	}
	r.SHA256 = hex.EncodeToString(digest[:])
	r.Verified = sent == size
	if duration > 0 {
		r.MiBPerSecond = float64(sent) / (1 << 20) / duration.Seconds()
	}
	return r
}

func sendThroughputStream(ctx context.Context, source *Node, destination peer.ID, token []byte, size int64) (int64, [32]byte, error) {
	var zero [32]byte
	if size < 1 || size > throughputTestMax || len(token) != 32 {
		return 0, zero, fmt.Errorf("invalid bounded transfer parameters")
	}
	// Relay circuits are limited connections; test data streams must opt in in
	// the same explicit way as the existing Control and Chat services.
	streamCtx := network.WithAllowLimitedConn(ctx, "throughput research")
	s, err := source.host.NewStream(streamCtx, destination, throughputTestProtocol)
	if err != nil {
		return 0, zero, fmt.Errorf("open research stream: %w", err)
	}
	defer s.Close()
	if deadline, ok := ctx.Deadline(); ok {
		_ = s.SetDeadline(deadline)
	}
	var header [40]byte
	copy(header[:32], token)
	binary.BigEndian.PutUint64(header[32:], uint64(size))
	if err := writeThroughputAll(s, header[:]); err != nil {
		_ = s.Reset()
		return 0, zero, err
	}
	buf := make([]byte, throughputTestChunk)
	h := sha256.New()
	var sent int64
	for sent < size {
		count := min(int64(len(buf)), size-sent)
		fillThroughputPattern(buf[:count], uint64(sent), token[0])
		if err := writeThroughputAll(s, buf[:count]); err != nil {
			_ = s.Reset()
			return sent, zero, fmt.Errorf("write payload at %d bytes: %w", sent, err)
		}
		_, _ = h.Write(buf[:count])
		sent += count
	}
	if err := s.CloseWrite(); err != nil {
		_ = s.Reset()
		return sent, zero, err
	}
	var ack [40]byte
	if _, err := io.ReadFull(s, ack[:]); err != nil {
		_ = s.Reset()
		return sent, zero, fmt.Errorf("read receiver acknowledgement: %w", err)
	}
	var got [32]byte
	copy(got[:], h.Sum(nil))
	if binary.BigEndian.Uint64(ack[:8]) != uint64(size) || subtle.ConstantTimeCompare(ack[8:], got[:]) != 1 {
		return sent, got, fmt.Errorf("receiver byte count or digest mismatch")
	}
	return sent, got, nil
}

func fillThroughputPattern(buf []byte, offset uint64, salt byte) {
	for i := range buf {
		v := offset + uint64(i)
		buf[i] = byte(v*31 + (v >> 8) + uint64(salt))
	}
}
func writeThroughputAll(w io.Writer, b []byte) error {
	for len(b) > 0 {
		n, err := w.Write(b)
		if n > 0 {
			b = b[n:]
		}
		if err != nil {
			return err
		}
		if n == 0 {
			return io.ErrShortWrite
		}
	}
	return nil
}

func runConcurrentThroughput(t *testing.T, p throughputPair, token []byte, transport string, count int, total int64, baseline throughputMetrics) throughputRecord {
	t.Helper()
	type outcome struct {
		n        int64
		duration time.Duration
		err      error
	}
	out := make([]outcome, count)
	sampler := startThroughputSampler(p.nodes()...)
	start := time.Now()
	var wg sync.WaitGroup
	for i := 0; i < count; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			size := total / int64(count)
			if int64(i) < total%int64(count) {
				size++
			}
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
			defer cancel()
			began := time.Now()
			n, _, err := sendThroughputStream(ctx, p.a, p.b.host.ID(), token, size)
			out[i] = outcome{n: n, duration: time.Since(began), err: err}
		}(i)
	}
	wg.Wait()
	duration := time.Since(start)
	peak := sampler.finish()
	after := readThroughputMetrics(p.nodes()...)
	r := throughputRecord{Scenario: "concurrent", Transport: transport, Streams: count, DurationMillis: duration.Milliseconds(), Baseline: baseline, Peak: peak, After: after, ConnectionType: p.a.connectionType(p.b.host.ID()), StreamRatesMiB: make([]float64, count)}
	var sum, sumSquares float64
	for _, v := range out {
		r.BytesSent += v.n
		r.BytesReceived += v.n
	}
	for i, v := range out {
		rate := 0.0
		if v.duration > 0 {
			rate = float64(v.n) / (1 << 20) / v.duration.Seconds()
		}
		r.StreamRatesMiB[i] = rate
		sum += rate
		sumSquares += rate * rate
		if v.err != nil {
			r.Error = v.err.Error()
		}
	}
	if sumSquares > 0 {
		r.JainFairness = sum * sum / (float64(count) * sumSquares)
	}
	r.Verified = r.Error == "" && r.BytesReceived == total
	r.Outcome = "completed"
	if r.Error != "" {
		r.Outcome = "failed"
		if isLibp2pStreamResourceLimit(r.Error) {
			r.Outcome = "libp2p_resource_limit"
		}
	}
	if duration > 0 {
		r.MiBPerSecond = float64(r.BytesReceived) / (1 << 20) / duration.Seconds()
	}
	return r
}

func runBidirectionalThroughput(t *testing.T, p throughputPair, token []byte, transport string, size int64, baseline throughputMetrics) throughputRecord {
	t.Helper()
	type outcome struct {
		n   int64
		err error
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	ch := make(chan outcome, 2)
	sampler := startThroughputSampler(p.nodes()...)
	start := time.Now()
	go func() { n, _, e := sendThroughputStream(ctx, p.a, p.b.host.ID(), token, size); ch <- outcome{n, e} }()
	go func() { n, _, e := sendThroughputStream(ctx, p.b, p.a.host.ID(), token, size); ch <- outcome{n, e} }()
	a, b := <-ch, <-ch
	duration := time.Since(start)
	peak := sampler.finish()
	after := readThroughputMetrics(p.nodes()...)
	r := throughputRecord{Scenario: "bidirectional", Transport: transport, Streams: 2, BytesSent: a.n + b.n, BytesReceived: a.n + b.n, DurationMillis: duration.Milliseconds(), Baseline: baseline, Peak: peak, After: after, ConnectionType: p.a.connectionType(p.b.host.ID())}
	r.Verified = a.err == nil && b.err == nil && r.BytesReceived == 2*size
	if a.err != nil {
		r.Error = a.err.Error()
	} else if b.err != nil {
		r.Error = b.err.Error()
	}
	if duration > 0 {
		r.MiBPerSecond = float64(r.BytesReceived) / (1 << 20) / duration.Seconds()
	}
	if isLibp2pStreamResourceLimit(r.Error) {
		r.Outcome = "libp2p_resource_limit"
	} else if r.Verified {
		r.Outcome = "completed"
	} else {
		r.Outcome = "failed"
	}
	return r
}

func isLibp2pStreamResourceLimit(message string) bool {
	return strings.Contains(message, "0x1002") || strings.Contains(message, "resource limit exceeded")
}

func runControlUnderLoad(t *testing.T, p throughputPair, token []byte, transport string, size int64, baseline throughputMetrics) throughputRecord {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	ch := make(chan error, 1)
	sampler := startThroughputSampler(p.nodes()...)
	start := time.Now()
	go func() { _, _, err := sendThroughputStream(ctx, p.a, p.b.host.ID(), token, size); ch <- err }()
	time.Sleep(20 * time.Millisecond)
	pingStart := time.Now()
	_, pingErr := p.a.Ping(ctx, p.b.host.ID())
	pingRTT := time.Since(pingStart)
	state, controlErr := p.a.ControlState(ctx, p.b.host.ID())
	message, chatErr := p.a.SendChat(ctx, p.b.host.ID(), "throughput liveness check")
	transferErr := <-ch
	duration := time.Since(start)
	peak := sampler.finish()
	after := readThroughputMetrics(p.nodes()...)
	r := throughputRecord{Scenario: "control-under-load", Transport: transport, Streams: 1, BytesSent: size, BytesReceived: size, DurationMillis: duration.Milliseconds(), MiBPerSecond: float64(size) / (1 << 20) / duration.Seconds(), Verified: transferErr == nil, PingDuringMillis: float64(pingRTT.Microseconds()) / 1000, ControlDuring: controlErr == nil && state.PeerID == p.b.PeerID(), ChatDuring: chatErr == nil && message.Status == "delivered", Baseline: baseline, Peak: peak, After: after, ConnectionType: p.a.connectionType(p.b.host.ID())}
	switch {
	case transferErr != nil:
		r.Error = transferErr.Error()
	case pingErr != nil:
		r.Error = pingErr.Error()
	case controlErr != nil:
		r.Error = controlErr.Error()
	case chatErr != nil:
		r.Error = chatErr.Error()
	}
	return r
}

func randomThroughputToken(t *testing.T) []byte {
	t.Helper()
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		t.Fatal(err)
	}
	return b
}

type throughputResultFile struct{ file *os.File }

func openThroughputResults(t *testing.T) throughputResultFile {
	t.Helper()
	path := os.Getenv("PRNL_THROUGHPUT_RESULTS")
	if path == "" {
		return throughputResultFile{}
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := f.Close(); err != nil {
			t.Errorf("close result file: %v", err)
		}
	})
	return throughputResultFile{f}
}
func (r throughputResultFile) write(v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	fmt.Printf("THROUGHPUT_RESEARCH %s\n", b)
	if r.file != nil {
		_, err = r.file.Write(append(b, '\n'))
	}
	return err
}

type throughputSampler struct {
	stop chan struct{}
	done chan struct{}
	mu   sync.Mutex
	peak throughputMetrics
	read func() throughputMetrics
}

func startThroughputSampler(nodes ...*Node) *throughputSampler {
	read := func() throughputMetrics { return readThroughputMetrics(nodes...) }
	s := &throughputSampler{stop: make(chan struct{}), done: make(chan struct{}), peak: read(), read: read}
	go func() {
		defer close(s.done)
		tick := time.NewTicker(100 * time.Millisecond)
		defer tick.Stop()
		for {
			select {
			case <-tick.C:
				v := s.read()
				s.mu.Lock()
				s.peak = maxThroughputMetrics(s.peak, v)
				s.mu.Unlock()
			case <-s.stop:
				return
			}
		}
	}()
	return s
}
func (s *throughputSampler) finish() throughputMetrics {
	close(s.stop)
	<-s.done
	v := s.read()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.peak = maxThroughputMetrics(s.peak, v)
	return s.peak
}
func maxThroughputMetrics(a, b throughputMetrics) throughputMetrics {
	if b.RSSBytes > a.RSSBytes {
		a.RSSBytes = b.RSSBytes
	}
	if b.HeapAllocBytes > a.HeapAllocBytes {
		a.HeapAllocBytes = b.HeapAllocBytes
	}
	if b.HeapSysBytes > a.HeapSysBytes {
		a.HeapSysBytes = b.HeapSysBytes
	}
	if b.Goroutines > a.Goroutines {
		a.Goroutines = b.Goroutines
	}
	if b.FileDescriptors > a.FileDescriptors {
		a.FileDescriptors = b.FileDescriptors
	}
	if b.EndpointConnections > a.EndpointConnections {
		a.EndpointConnections = b.EndpointConnections
	}
	if b.Streams > a.Streams {
		a.Streams = b.Streams
	}
	if b.ProcessCPUSeconds > a.ProcessCPUSeconds {
		a.ProcessCPUSeconds = b.ProcessCPUSeconds
	}
	if a.MemAvailableBytes == 0 || b.MemAvailableBytes < a.MemAvailableBytes {
		a.MemAvailableBytes = b.MemAvailableBytes
	}
	return a
}
func readThroughputMetrics(nodes ...*Node) throughputMetrics {
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	r := throughputMetrics{At: time.Now().UTC(), HeapAllocBytes: m.HeapAlloc, HeapSysBytes: m.HeapSys, Goroutines: runtime.NumGoroutine(), FileDescriptors: throughputFDs(), RSSBytes: throughputRSS(), MemAvailableBytes: throughputMemAvailable(), ProcessCPUSeconds: throughputCPU()}
	for _, n := range nodes {
		if n == nil || n.host == nil {
			continue
		}
		conns := n.host.Network().Conns()
		r.EndpointConnections += len(conns)
		for _, c := range conns {
			r.Streams += len(c.GetStreams())
		}
	}
	return r
}
func throughputFDs() int {
	e, err := os.ReadDir("/proc/self/fd")
	if err != nil {
		return 0
	}
	return len(e)
}
func throughputRSS() uint64 {
	b, err := os.ReadFile("/proc/self/statm")
	if err != nil {
		return 0
	}
	f := strings.Fields(string(b))
	if len(f) < 2 {
		return 0
	}
	n, _ := strconv.ParseUint(f[1], 10, 64)
	return n * uint64(os.Getpagesize())
}
func throughputMemAvailable() uint64 {
	b, err := os.ReadFile("/proc/meminfo")
	if err != nil {
		return 0
	}
	for _, line := range strings.Split(string(b), "\n") {
		if strings.HasPrefix(line, "MemAvailable:") {
			f := strings.Fields(line)
			if len(f) > 1 {
				n, _ := strconv.ParseUint(f[1], 10, 64)
				return n * 1024
			}
		}
	}
	return 0
}
func throughputCPU() float64 {
	var r syscall.Rusage
	if syscall.Getrusage(syscall.RUSAGE_SELF, &r) != nil {
		return 0
	}
	return float64(r.Utime.Sec) + float64(r.Utime.Usec+r.Stime.Usec)/1e6 + float64(r.Stime.Sec)
}
func throughputResourceGuard() error {
	var st syscall.Statfs_t
	if err := syscall.Statfs("/", &st); err == nil && st.Bavail*uint64(st.Bsize) < 5<<30 {
		return fmt.Errorf("root filesystem has less than 5 GiB free")
	}
	if m := throughputMemAvailable(); m > 0 && m < 512<<20 {
		return fmt.Errorf("MemAvailable is %d MiB", m>>20)
	}
	if g := runtime.NumGoroutine(); g > 1200 {
		return fmt.Errorf("goroutine count is %d", g)
	}
	if f := throughputFDs(); f > 4096 {
		return fmt.Errorf("file descriptors are %d", f)
	}
	return nil
}
func throughputEnvInt(k string, def int) int {
	v := os.Getenv(k)
	if v == "" {
		return def
	}
	n, e := strconv.Atoi(v)
	if e != nil {
		return def
	}
	return n
}
func formatThroughputSize(n int64) string {
	if n%(1<<20) != 0 {
		return fmt.Sprintf("%d KiB", n>>10)
	}
	return fmt.Sprintf("%d MiB", n>>20)
}
