package node

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"runtime"
	"runtime/pprof"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/libp2p/go-libp2p/p2p/protocol/circuitv2/client"
	"github.com/multiformats/go-multiaddr"
)

func TestRecoveryDialsCircuitWithoutOwnReservation(t *testing.T) {
	processGoroutinesBefore := runtime.NumGoroutine()
	r := relayTestNode(t, Options{Relay: true, RelayLimits: RelayLimits{MaxReservations: 1, MaxCircuits: 3, CircuitDuration: 3 * time.Second, CircuitBytes: 64 * 1024}})
	address := r.ListenAddresses()[0]
	a := relayTestNode(t, Options{BootstrapPeer: address, RelayDiagnostic: true, ForceRelay: address, RelayOnlyPeer: r.PeerID(), DisableHolePunching: true})
	if err := waitFor(8*time.Second, func() bool { return a.Snapshot().Relay.ForcedAddress != "" }); err != nil {
		t.Fatal("A did not obtain the sole reservation")
	}
	for _, advertised := range a.LocalControlState().ListenAddresses {
		if advertised == a.Snapshot().Relay.ForcedAddress {
			t.Fatal("local diagnostic circuit leaked into public ControlState addresses")
		}
	}
	b := relayTestNode(t, Options{BootstrapPeer: address, RelayDiagnostic: true, ForceRelay: address, RelayOnlyPeer: r.PeerID(), DisableHolePunching: true})
	if err := waitFor(8*time.Second, func() bool { return b.Snapshot().Relay.ForcedError != "" }); err != nil {
		t.Fatal("B did not receive a reservation refusal")
	}
	if b.Snapshot().Relay.ForcedAddress != "" {
		t.Fatal("B unexpectedly owns a reservation")
	}
	if err := waitFor(18*time.Second, func() bool { return b.Connected(a.host.ID()) && b.connectionCounts(a.host.ID()).relayed > 0 }); err != nil {
		t.Fatalf("Recovery did not dial A through Relay without a local reservation: B peers=%+v B recovery=%+v R=%+v", b.RegistryPeers(), b.Snapshot().Recovery, r.Snapshot().Relay)
	}
	if b.Snapshot().Relay.ForcedAddress != "" {
		t.Fatal("B obtained a reservation before circuit dial")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if _, err := b.Ping(ctx, a.host.ID()); err != nil {
		t.Fatalf("Ping over automatic circuit: %v", err)
	}
	state, err := b.ControlState(ctx, a.host.ID())
	if err != nil || state.PeerID != a.PeerID() {
		t.Fatalf("Control over automatic circuit: %+v, %v", state, err)
	}
	if err := waitFor(5*time.Second, func() bool {
		for _, route := range b.Snapshot().Routes {
			if route.Route.Destination == a.PeerID() && route.Status == "relayed" {
				return true
			}
		}
		return false
	}); err != nil {
		t.Fatal("Next-Hop Routing did not mark the recovered circuit as relayed")
	}
	const warmupCycles = 10
	const measuredCycles = 50
	baseGoroutines := 0
	baseProfile := ""
	stressStarted := time.Now()
	for cycle := 1; cycle <= warmupCycles+measuredCycles; cycle++ {
		if err := waitFor(7*time.Second, func() bool { return b.connectionCounts(a.host.ID()).relayed > 0 }); err != nil {
			t.Fatalf("cycle %d: Recovery failed to restore relay circuit: status=%+v events=%v", cycle, b.Snapshot().Recovery, drainNodeEvents(b))
		}
		conns := b.host.Network().ConnsToPeer(a.host.ID())
		if len(conns) == 0 {
			t.Fatalf("cycle %d: missing connection", cycle)
		}
		old := conns[0]
		if err := waitFor(6*time.Second, func() bool { return old.IsClosed() }); err != nil {
			t.Fatalf("cycle %d: circuit duration did not expire", cycle)
		}
		if err := waitFor(7*time.Second, func() bool {
			for _, conn := range b.host.Network().ConnsToPeer(a.host.ID()) {
				if conn != old && transportFor(conn.RemoteMultiaddr()) == "libp2p-relay-v2" {
					return true
				}
			}
			return false
		}); err != nil {
			admission := r.relayStats.admission
			admission.mu.Lock()
			active, pending := admission.active, len(admission.pending)
			admission.mu.Unlock()
			t.Fatalf("cycle %d: circuit not re-established; gate active=%d pending=%d relayCircuits=%d recovery=%+v", cycle, active, pending, r.Snapshot().Relay.Circuits, b.Snapshot().Recovery)
		}
		pingCtx, pingCancel := context.WithTimeout(context.Background(), 2*time.Second)
		_, pingErr := b.Ping(pingCtx, a.host.ID())
		pingCancel()
		if pingErr != nil {
			t.Fatalf("cycle %d: Ping on recovered circuit: %v", cycle, displayError(pingErr))
		}
		if snapshot := r.Snapshot().Relay; snapshot.Reservations != 1 || snapshot.Circuits > 1 {
			t.Fatalf("cycle %d: relay resource leak or reservation loss: %+v", cycle, snapshot)
		}
		if cycle == warmupCycles {
			baseGoroutines = runtime.NumGoroutine()
			baseProfile = captureGoroutineProfile()
			t.Logf("warm-up complete after %d cycles: %s", warmupCycles, relayRecoveryResourceSample(0, time.Since(stressStarted), r, a, b))
		} else if cycle > warmupCycles && (cycle-warmupCycles)%10 == 0 {
			t.Logf("completed %d/%d measured cycles: %s", cycle-warmupCycles, measuredCycles, relayRecoveryResourceSample(cycle-warmupCycles, time.Since(stressStarted), r, a, b))
		}
	}
	if delta := runtime.NumGoroutine() - baseGoroutines; delta > 20 {
		currentProfile := captureGoroutineProfile()
		t.Fatalf("goroutine count grew by %d across 50 cycles; added stack groups: %s", delta, goroutineProfileDelta(baseProfile, currentProfile))
	}
	if slices.Contains(b.ActiveRoles(), "relay") {
		t.Fatal("outgoing circuit activated Relay Service")
	}
	for _, node := range []*Node{b, a, r} {
		if err := node.Close(); err != nil {
			t.Errorf("close stress node: %v", err)
		}
	}
	runtime.GC()
	runtime.Gosched()
	time.Sleep(100 * time.Millisecond)
	afterClose := relayRecoveryResourceSample(warmupCycles+measuredCycles, time.Since(stressStarted), nil)
	t.Logf("after explicit shutdown: %s; goroutine_delta_from_before_nodes=%d", afterClose, afterClose.goroutines-processGoroutinesBefore)
}

type relayRecoveryResources struct {
	cycle              int
	elapsed            time.Duration
	goroutines         int
	heapAlloc          uint64
	heapInUse          uint64
	heapSys            uint64
	fileDescriptors    int
	socketDescriptors  int
	connections        int
	streams            int
	registryPeers      int
	neighbors          int
	routes             int
	recoveryCandidates int
	relayReservations  int
	relayCircuits      int
}

func relayRecoveryResourceSample(cycle int, elapsed time.Duration, nodes ...*Node) relayRecoveryResources {
	var memory runtime.MemStats
	runtime.ReadMemStats(&memory)
	fileDescriptors, socketDescriptors := processDescriptorCounts()
	sample := relayRecoveryResources{
		cycle:             cycle,
		elapsed:           elapsed.Round(time.Second),
		goroutines:        runtime.NumGoroutine(),
		heapAlloc:         memory.HeapAlloc,
		heapInUse:         memory.HeapInuse,
		heapSys:           memory.HeapSys,
		fileDescriptors:   fileDescriptors,
		socketDescriptors: socketDescriptors,
	}
	for _, node := range nodes {
		if node == nil {
			continue
		}
		for _, connection := range node.host.Network().Conns() {
			sample.connections++
			sample.streams += len(connection.GetStreams())
		}
		sample.registryPeers += len(node.registry.peerSnapshot())
		sample.neighbors += len(node.registry.neighborSnapshot())
		sample.routes += len(node.registry.routeSnapshot(time.Now()))
		sample.recoveryCandidates += node.Snapshot().Recovery.Candidates
	}
	if len(nodes) > 0 && nodes[0] != nil {
		relay := nodes[0].Snapshot().Relay
		sample.relayReservations = relay.Reservations
		sample.relayCircuits = relay.Circuits
	}
	return sample
}

func (s relayRecoveryResources) String() string {
	return fmt.Sprintf("cycle=%d elapsed=%s goroutines=%d heap_alloc=%d heap_inuse=%d heap_sys=%d fd=%d socket_fd=%d conns=%d streams=%d registry_peers=%d neighbors=%d routes=%d recovery_candidates=%d relay_reservations=%d relay_circuits=%d",
		s.cycle, s.elapsed, s.goroutines, s.heapAlloc, s.heapInUse, s.heapSys, s.fileDescriptors, s.socketDescriptors,
		s.connections, s.streams, s.registryPeers, s.neighbors, s.routes, s.recoveryCandidates, s.relayReservations, s.relayCircuits)
}

func processDescriptorCounts() (fileDescriptors, socketDescriptors int) {
	entries, err := os.ReadDir("/proc/self/fd")
	if err != nil {
		return -1, -1
	}
	fileDescriptors = len(entries)
	for _, entry := range entries {
		target, err := os.Readlink("/proc/self/fd/" + entry.Name())
		if err == nil && strings.HasPrefix(target, "socket:[") {
			socketDescriptors++
		}
	}
	return fileDescriptors, socketDescriptors
}

func captureGoroutineProfile() string {
	var profile bytes.Buffer
	if err := pprof.Lookup("goroutine").WriteTo(&profile, 2); err != nil {
		return "capture failed: " + err.Error()
	}
	return profile.String()
}

func goroutineProfileDelta(before, after string) string {
	counts := func(profile string) map[string]int {
		result := make(map[string]int)
		for _, block := range strings.Split(profile, "\n\n") {
			lines := strings.Split(block, "\n")
			if len(lines) < 2 || !strings.HasPrefix(lines[0], "goroutine ") {
				continue
			}
			for _, line := range lines[1:] {
				frame := strings.TrimSpace(line)
				if frame == "" || strings.HasPrefix(frame, "/") || strings.HasPrefix(frame, "created by ") || strings.HasPrefix(frame, "runtime.") || strings.HasPrefix(frame, "testing.") || strings.Contains(frame, "captureGoroutineProfile") {
					continue
				}
				if index := strings.IndexByte(frame, '('); index >= 0 {
					frame = frame[:index]
				}
				result[frame]++
				break
			}
		}
		return result
	}
	oldCounts, newCounts := counts(before), counts(after)
	var added []string
	for stack, count := range newCounts {
		if extra := count - oldCounts[stack]; extra > 0 {
			added = append(added, fmt.Sprintf("+%d %s", extra, stack))
		}
	}
	sort.Strings(added)
	return strings.Join(added, "; ")
}

func drainNodeEvents(n *Node) []Event {
	var events []Event
	for len(n.events) > 0 {
		events = append(events, <-n.events)
	}
	return events
}

func TestRecoveryUsesAlternativeCircuitPath(t *testing.T) {
	first := relayTestNode(t, Options{Relay: true})
	firstAddress := first.ListenAddresses()[0]
	second := relayTestNode(t, Options{Relay: true})
	b := relayTestNode(t, Options{DisableHolePunching: true})
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	secondInfo := peer.AddrInfo{ID: second.host.ID(), Addrs: second.host.Addrs()}
	if err := b.host.Connect(ctx, secondInfo); err != nil {
		t.Fatal(err)
	}
	if _, err := client.Reserve(ctx, b.host, secondInfo); err != nil {
		t.Fatal(err)
	}
	a := relayTestNode(t, Options{DisableHolePunching: true})
	secondBase := second.host.Addrs()[0]
	firstMA, err := multiaddr.NewMultiaddr(firstAddress)
	if err != nil {
		t.Fatal(err)
	}
	paths := []string{
		firstMA.Encapsulate(multiaddr.StringCast("/p2p-circuit/p2p/" + b.PeerID())).String(),
		secondBase.Encapsulate(multiaddr.StringCast("/p2p/" + second.PeerID() + "/p2p-circuit/p2p/" + b.PeerID())).String(),
	}
	if !a.registry.setEntryPoint(b.PeerID(), paths, "manual", time.Now()) {
		t.Fatal("could not register alternative circuit paths")
	}
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	a.wakeRecovery()
	if err := waitFor(12*time.Second, func() bool { return a.Connected(b.host.ID()) && a.connectionCounts(b.host.ID()).relayed > 0 }); err != nil {
		t.Fatalf("Recovery did not use the second Relay: %+v", a.Snapshot().Recovery)
	}
	if _, err := a.Ping(ctx, b.host.ID()); err != nil {
		t.Fatalf("Ping via alternative Relay: %v", err)
	}
}
