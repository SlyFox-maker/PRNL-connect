package networkclock

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

var estimateBase = time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)

func makeExchange(peerID string, request uint64, offset, outbound, processing, inbound time.Duration, generation uint64) Exchange {
	t1 := estimateBase.Add(2 * time.Hour)
	t2 := t1.Add(outbound).Add(offset)
	t3 := t2.Add(processing)
	t4 := t1.Add(outbound + processing + inbound)
	localElapsed := 3 * time.Hour
	return Exchange{
		RequestID: fmt.Sprintf("%032x", request), RequesterPeerID: "requester", ResponderPeerID: peerID,
		WallSentAt: t1, ResponderReceivedAt: t2, ResponderSentAt: t3, LocalWallReceivedAt: t4,
		LocalElapsedSent: localElapsed, LocalElapsedReceived: localElapsed + outbound + processing + inbound,
		ResponderProcessing: processing, RequestNetworkGeneration: generation,
		LocalNetworkGenerationReceived: generation, ResponderGenerationStart: 4, ResponderGenerationEnd: 4,
	}
}

func TestEstimatePeerOffsetAcrossClockDifferences(t *testing.T) {
	for _, difference := range []time.Duration{
		5 * time.Minute, time.Hour, 6 * time.Hour, 24 * time.Hour, 30 * 24 * time.Hour,
		-5 * time.Minute, -time.Hour, -6 * time.Hour, -24 * time.Hour, -30 * 24 * time.Hour,
	} {
		t.Run(difference.String(), func(t *testing.T) {
			exchange := makeExchange("peer-1", 1, difference, 150*time.Millisecond, 20*time.Millisecond, 150*time.Millisecond, 3)
			measurement, err := Estimate(exchange, 3)
			if err != nil {
				t.Fatal(err)
			}
			if measurement.Offset != difference || measurement.RTT != 320*time.Millisecond || measurement.Uncertainty != 152*time.Millisecond {
				t.Fatalf("measurement = %+v, want offset %s, RTT 320ms, uncertainty 152ms", measurement, difference)
			}
		})
	}
}

func TestEstimateAccountsForAsymmetricPathDelay(t *testing.T) {
	exchange := makeExchange("peer-1", 1, 5*time.Minute, 100*time.Millisecond, 50*time.Millisecond, 200*time.Millisecond, 0)
	measurement, err := Estimate(exchange, 0)
	if err != nil {
		t.Fatal(err)
	}
	if measurement.Offset != 5*time.Minute-50*time.Millisecond {
		t.Fatalf("offset = %s, want four-timestamp result with 50ms asymmetry bias", measurement.Offset)
	}
	actualError := absDuration(measurement.Offset - 5*time.Minute)
	if actualError > measurement.Uncertainty {
		t.Fatalf("asymmetry error %s exceeds uncertainty %s", actualError, measurement.Uncertainty)
	}
}

func TestEstimateRejectsInvalidAndUncertainMeasurements(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*Exchange)
		want   error
	}{
		{name: "reversed remote timestamps", mutate: func(value *Exchange) { value.ResponderSentAt = value.ResponderReceivedAt.Add(-time.Second) }, want: ErrRemoteClockJump},
		{name: "responder clock jumped", mutate: func(value *Exchange) { value.ResponderSentAt = value.ResponderSentAt.Add(5 * time.Minute) }, want: ErrRemoteClockJump},
		{name: "local clock jumped", mutate: func(value *Exchange) { value.LocalWallReceivedAt = value.LocalWallReceivedAt.Add(5 * time.Minute) }, want: ErrLocalClockJump},
		{name: "local clock epoch changed", mutate: func(value *Exchange) { value.LocalClockEpochReceived++ }, want: ErrLocalClockJump},
		{name: "network generation changed", mutate: func(value *Exchange) { value.LocalNetworkGenerationReceived++ }, want: ErrStaleNetworkGeneration},
		{name: "remote generation changed", mutate: func(value *Exchange) { value.ResponderGenerationEnd++ }, want: ErrStaleNetworkGeneration},
		{name: "high RTT", mutate: func(value *Exchange) { value.LocalElapsedReceived = value.LocalElapsedSent + 5*time.Second }, want: ErrInvalidPeerObservation},
		{name: "excessive uncertainty", mutate: func(value *Exchange) {
			value.LocalElapsedReceived = value.LocalElapsedSent + 4*time.Second
			value.LocalWallReceivedAt = value.WallSentAt.Add(4 * time.Second)
			value.ResponderProcessing = 0
			value.ResponderSentAt = value.ResponderReceivedAt
		}, want: ErrExcessiveUncertainty},
		{name: "invalid request id", mutate: func(value *Exchange) { value.RequestID = "not-a-request" }, want: ErrInvalidPeerObservation},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			exchange := makeExchange("peer-1", 1, time.Hour, 100*time.Millisecond, 10*time.Millisecond, 100*time.Millisecond, 1)
			test.mutate(&exchange)
			if _, err := Estimate(exchange, 1); !errors.Is(err, test.want) {
				t.Fatalf("Estimate error = %v, want %v", err, test.want)
			}
		})
	}
}

func observeAtManualTime(t *testing.T, monitor *Monitor, source *ManualSource, peerID string, request uint64, offset time.Duration, generation uint64) ObservationUpdate {
	t.Helper()
	source.Advance(time.Second)
	point := source.Point()
	localElapsedSent := point.Elapsed - 100*time.Millisecond
	localElapsedReceived := point.Elapsed
	t1 := point.Wall.Add(-100 * time.Millisecond)
	t2 := t1.Add(offset + 45*time.Millisecond)
	t3 := t2.Add(10 * time.Millisecond)
	exchange := Exchange{
		RequestID: fmt.Sprintf("%032x", request), RequesterPeerID: "local", ResponderPeerID: peerID,
		WallSentAt: t1, ResponderReceivedAt: t2, ResponderSentAt: t3, LocalWallReceivedAt: point.Wall,
		LocalElapsedSent: localElapsedSent, LocalElapsedReceived: localElapsedReceived,
		ResponderProcessing: 10 * time.Millisecond, RequestNetworkGeneration: generation,
		LocalNetworkGenerationReceived: generation, ResponderGenerationStart: 10, ResponderGenerationEnd: 10,
		LocalClockEpochSent: point.Epoch, LocalClockEpochReceived: point.Epoch,
	}
	update, err := monitor.Observe(exchange, generation)
	if err != nil {
		t.Fatalf("observe %s: %v", peerID, err)
	}
	return update
}

func TestPeerAggregationRejectsOutlierAndNeverAnchorsUTC(t *testing.T) {
	source := NewManualSource(estimateBase)
	monitor := NewMonitor(source)
	observeAtManualTime(t, monitor, source, "peer-a", 1, 5*time.Minute, 1)
	observeAtManualTime(t, monitor, source, "peer-b", 2, 5*time.Minute+10*time.Millisecond, 1)
	observeAtManualTime(t, monitor, source, "peer-c", 3, 5*time.Minute-10*time.Millisecond, 1)
	observeAtManualTime(t, monitor, source, "peer-outlier", 4, 24*time.Hour, 1)
	snapshot := monitor.SnapshotForGeneration(1)
	if snapshot.PeerState != PeerStateConflicting || snapshot.PeerSources != 4 || snapshot.ConflictingSources != 1 {
		t.Fatalf("outlier was not classified as conflicting: %+v", snapshot)
	}
	if snapshot.EstimatedOffset == nil || absDuration(*snapshot.EstimatedOffset-5*time.Minute) > 20*time.Millisecond {
		t.Fatalf("robust estimate was pulled by one outlier: %+v", snapshot.EstimatedOffset)
	}
	if snapshot.UTCAnchored || snapshot.PeerState == PeerStateAnchored || !stringsContains(snapshot.Confidence, "untrusted as UTC") {
		t.Fatalf("peer observations established trusted UTC: %+v", snapshot)
	}
}

func TestPeerConsensusDoesNotTrustCoordinatedFalseSources(t *testing.T) {
	source := NewManualSource(estimateBase)
	monitor := NewMonitor(source)
	for index, id := range []string{"sybil-one", "sybil-two", "sybil-three"} {
		observeAtManualTime(t, monitor, source, id, uint64(index+1), 30*24*time.Hour, 2)
	}
	snapshot := monitor.SnapshotForGeneration(2)
	if snapshot.PeerState != PeerStateConsensus || snapshot.PeerSources != 3 || snapshot.EstimatedOffset == nil || *snapshot.EstimatedOffset != 30*24*time.Hour {
		t.Fatalf("relative peer agreement was not reported: %+v", snapshot)
	}
	if snapshot.UTCAnchored || snapshot.Confidence != "peer agreement only · untrusted as UTC" {
		t.Fatalf("coordinated sources were incorrectly trusted: %+v", snapshot)
	}
}

func TestPeerStateStalesOnNetworkChangeExpiryAndClockJump(t *testing.T) {
	source := NewManualSource(estimateBase)
	monitor := NewMonitor(source)
	observeAtManualTime(t, monitor, source, "peer-a", 1, time.Hour, 3)
	if got := monitor.SnapshotForGeneration(3).PeerState; got != PeerStateCollecting {
		t.Fatalf("one source state = %q, want collecting", got)
	}
	if got := monitor.SnapshotForGeneration(4).PeerState; got != PeerStateStale {
		t.Fatalf("network change state = %q, want stale", got)
	}
	source.Advance(PeerObservationTTL + time.Second)
	if got := monitor.SnapshotForGeneration(3).PeerState; got != PeerStateStale {
		t.Fatalf("expired observation state = %q, want stale", got)
	}
	observeAtManualTime(t, monitor, source, "peer-b", 2, time.Hour, 3)
	start := source.Point()
	source.JumpWall(10 * time.Minute)
	source.Advance(100 * time.Millisecond)
	point := source.Point()
	exchange := Exchange{
		RequestID: fmt.Sprintf("%032x", 3), RequesterPeerID: "local", ResponderPeerID: "peer-c",
		WallSentAt: start.Wall, ResponderReceivedAt: start.Wall.Add(time.Hour + 50*time.Millisecond),
		ResponderSentAt: start.Wall.Add(time.Hour + 60*time.Millisecond), LocalWallReceivedAt: point.Wall,
		LocalElapsedSent: start.Elapsed, LocalElapsedReceived: point.Elapsed,
		ResponderProcessing: 10 * time.Millisecond, RequestNetworkGeneration: 3,
		LocalNetworkGenerationReceived: 3, ResponderGenerationStart: 5, ResponderGenerationEnd: 5,
		LocalClockEpochSent: point.Epoch, LocalClockEpochReceived: point.Epoch,
	}
	update, err := monitor.Observe(exchange, 3)
	if !errors.Is(err, ErrLocalClockJump) || update.Discontinuity == nil {
		t.Fatalf("clock jump during exchange was not detected: update=%+v err=%v", update, err)
	}
	if got := monitor.SnapshotForGeneration(3); got.Status != "uncertain" || got.PeerState != PeerStateStale || got.DetectedJumps != 1 {
		t.Fatalf("clock jump did not stale old samples: %+v", got)
	}
}

func TestClockJumpObservedBySamplerIsNotCountedTwiceByExchange(t *testing.T) {
	source := NewManualSource(estimateBase)
	monitor := NewMonitor(source)
	started := monitor.Point()
	source.JumpWall(5 * time.Minute)
	source.Advance(100 * time.Millisecond)
	if _, detected := monitor.Sample(); !detected {
		t.Fatal("monitor did not detect wall-clock jump")
	}
	received := monitor.Point()
	requesterWall := received.Wall.Add(-100 * time.Millisecond)
	responderReceived := requesterWall.Add(50 * time.Millisecond)
	responderSent := responderReceived.Add(10 * time.Millisecond)
	exchange := Exchange{
		RequestID: fmt.Sprintf("%032x", 7), RequesterPeerID: "local", ResponderPeerID: "peer",
		WallSentAt: started.Wall, ResponderReceivedAt: responderReceived, ResponderSentAt: responderSent,
		LocalWallReceivedAt: received.Wall, LocalElapsedSent: started.Elapsed, LocalElapsedReceived: received.Elapsed,
		ResponderProcessing: 10 * time.Millisecond, LocalClockEpochSent: started.Epoch,
		LocalClockEpochReceived: received.Epoch,
	}
	if _, err := monitor.Observe(exchange, 0); !errors.Is(err, ErrLocalClockJump) {
		t.Fatalf("stale-epoch exchange error = %v, want local clock jump", err)
	}
	if got := monitor.Snapshot().DetectedJumps; got != 1 {
		t.Fatalf("one clock jump was counted %d times, want exactly once", got)
	}
}

func TestPeerObservationStorageAndReplayAreBounded(t *testing.T) {
	source := NewManualSource(estimateBase)
	monitor := NewMonitor(source)
	for index := 0; index < MaxPeerObservations+8; index++ {
		observeAtManualTime(t, monitor, source, fmt.Sprintf("peer-%d", index), uint64(index+1), 5*time.Minute, 0)
	}
	monitor.mu.RLock()
	stored := len(monitor.peerSamples)
	monitor.mu.RUnlock()
	if stored != MaxPeerObservations {
		t.Fatalf("stored peer observations = %d, want cap %d", stored, MaxPeerObservations)
	}
	point := source.Point()
	exchange := Exchange{
		RequestID: fmt.Sprintf("%032x", MaxPeerObservations+8), RequesterPeerID: "local", ResponderPeerID: fmt.Sprintf("peer-%d", MaxPeerObservations+7),
		WallSentAt: point.Wall.Add(-100 * time.Millisecond), ResponderReceivedAt: point.Wall.Add(5*time.Minute - 55*time.Millisecond),
		ResponderSentAt: point.Wall.Add(5*time.Minute - 45*time.Millisecond), LocalWallReceivedAt: point.Wall,
		LocalElapsedSent: point.Elapsed - 100*time.Millisecond, LocalElapsedReceived: point.Elapsed,
		ResponderProcessing: 10 * time.Millisecond, RequestNetworkGeneration: 0, LocalNetworkGenerationReceived: 0,
		ResponderGenerationStart: 1, ResponderGenerationEnd: 1,
	}
	if _, err := monitor.Observe(exchange, 0); !errors.Is(err, ErrDuplicateObservation) {
		t.Fatalf("duplicate request was accepted: %v", err)
	}
	if got := monitor.Snapshot().RejectedObservations; got != 1 {
		t.Fatalf("rejected observations = %d, want 1", got)
	}
}

func stringsContains(value, fragment string) bool {
	return strings.Contains(value, fragment)
}
