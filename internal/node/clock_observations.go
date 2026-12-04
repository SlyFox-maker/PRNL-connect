package node

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/pornaul/pornaul/internal/control"
	"github.com/pornaul/pornaul/internal/networkclock"
)

const (
	clockObservationQueueLimit = 32
	clockPeerAttemptCooldown   = 5 * time.Minute
)

type clockObservationAttempt struct {
	lastElapsed time.Duration
	generation  uint64
	hasAttempt  bool
	pending     bool
}

func (n *Node) currentNetworkGeneration(at time.Time) uint64 {
	if n == nil || n.reachability == nil {
		return 0
	}
	return n.reachability.snapshot(at).NetworkGeneration
}

// queueClockObservation schedules work only for a peer whose authenticated
// Control state opted into the optional clock-observation capability.
func (n *Node) queueClockObservation(id peer.ID) {
	if n == nil || n.host == nil || n.control == nil || n.clockObservationQueue == nil || id == "" || id == n.host.ID() {
		return
	}
	state, ok := n.control.RemoteState(id)
	if !ok || !slices.Contains(state.Capabilities, "peer-time-observation-v1") {
		return
	}
	point := n.clock.Point()
	generation := n.currentNetworkGeneration(point.Wall)
	n.clockObservationMu.Lock()
	defer n.clockObservationMu.Unlock()
	attempt, exists := n.clockObservationState[id]
	if attempt.pending || attempt.hasAttempt && attempt.generation == generation && (point.Elapsed < attempt.lastElapsed || point.Elapsed-attempt.lastElapsed < clockPeerAttemptCooldown) {
		return
	}
	if !exists && len(n.clockObservationState) >= clockObservationQueueLimit*8 {
		oldestID := peer.ID("")
		oldestElapsed := time.Duration(1<<63 - 1)
		for candidate, value := range n.clockObservationState {
			if !value.pending && (!value.hasAttempt || value.lastElapsed < oldestElapsed) {
				oldestID = candidate
				if value.hasAttempt {
					oldestElapsed = value.lastElapsed
				} else {
					oldestElapsed = -1
				}
			}
		}
		if oldestID == "" {
			return
		}
		delete(n.clockObservationState, oldestID)
	}
	attempt.pending = true
	n.clockObservationState[id] = attempt
	select {
	case n.clockObservationQueue <- id:
	default:
		attempt.pending = false
		n.clockObservationState[id] = attempt
	}
}

func (n *Node) runPeerTimeObservations() {
	defer n.workers.Done()
	for {
		select {
		case <-n.ctx.Done():
			return
		case id := <-n.clockObservationQueue:
			n.observePeerTime(id)
		}
	}
}

func (n *Node) observePeerTime(id peer.ID) {
	defer func() {
		n.clockObservationMu.Lock()
		attempt := n.clockObservationState[id]
		attempt.pending = false
		n.clockObservationState[id] = attempt
		n.clockObservationMu.Unlock()
	}()
	// Relay circuits are reported as Connectedness=Limited. They are still
	// authenticated existing connections, and Control.ObserveTime uses
	// WithAllowLimitedConn plus WithNoDial to keep the exchange on that path.
	if n.ctx == nil || n.ctx.Err() != nil || n.host == nil || n.clock == nil || n.control == nil || !n.Connected(id) {
		return
	}
	point := n.clock.Point()
	generation := n.currentNetworkGeneration(point.Wall)
	n.clockObservationMu.Lock()
	attempt := n.clockObservationState[id]
	attempt.lastElapsed = point.Elapsed
	attempt.generation = generation
	attempt.hasAttempt = true
	n.clockObservationState[id] = attempt
	n.clockObservationMu.Unlock()

	ctx, cancel := context.WithTimeout(n.ctx, 5*time.Second)
	exchange, err := n.control.ObserveTime(ctx, id)
	cancel()
	if err != nil {
		if errors.Is(err, control.ErrInvalidClockObservation) || errors.Is(err, networkclock.ErrStaleNetworkGeneration) {
			before := n.clock.SnapshotForGeneration(generation)
			n.clock.RejectObservation()
			n.emitClockPeerStateChange(before, n.clock.SnapshotForGeneration(generation))
		}
		return
	}
	observation := exchange.Observation
	currentPoint := n.clock.Point()
	currentGeneration := n.currentNetworkGeneration(currentPoint.Wall)
	measurement := networkclock.Exchange{
		RequestID:                      exchange.RequestID,
		RequesterPeerID:                observation.RequesterPeerID,
		ResponderPeerID:                observation.ResponderPeerID,
		WallSentAt:                     observation.WallSentAt,
		ResponderReceivedAt:            observation.ResponderReceivedAt,
		ResponderSentAt:                observation.ResponderSentAt,
		LocalWallReceivedAt:            exchange.LocalWallReceivedAt,
		LocalElapsedSent:               exchange.LocalElapsedSent,
		LocalElapsedReceived:           exchange.LocalElapsedReceived,
		ResponderProcessing:            time.Duration(observation.ResponderProcessingNS),
		RequestNetworkGeneration:       observation.RequestNetworkGeneration,
		LocalNetworkGenerationReceived: exchange.LocalNetworkGenerationReceived,
		ResponderGenerationStart:       observation.ResponderGenerationStart,
		ResponderGenerationEnd:         observation.ResponderGenerationEnd,
		LocalClockEpochSent:            exchange.LocalClockEpochSent,
		LocalClockEpochReceived:        exchange.LocalClockEpochReceived,
	}
	before := n.clock.SnapshotForGeneration(currentGeneration)
	update, err := n.clock.Observe(measurement, currentGeneration)
	if update.Discontinuity != nil {
		n.emit(Event{At: update.Discontinuity.At, Kind: "clock-discontinuity-detected", ConnectionDetail: fmt.Sprintf("wall clock differed from monotonic elapsed time by %s during peer measurement; cause unknown", update.Discontinuity.Delta)})
	}
	if err != nil {
		if update.StateChanged {
			n.emitClockPeerStateChange(before, n.clock.SnapshotForGeneration(currentGeneration))
		}
		return
	}
	if update.Accepted && update.StateChanged {
		n.emitClockPeerStateChange(before, n.clock.SnapshotForGeneration(currentGeneration))
	}
}

func (n *Node) emitClockPeerStateChange(before, after networkclock.Snapshot) {
	if before.PeerState == after.PeerState && before.PeerSources == after.PeerSources && before.ConflictingSources == after.ConflictingSources {
		return
	}
	offset := "unknown"
	if after.EstimatedOffset != nil {
		offset = after.EstimatedOffset.String()
	}
	uncertainty := "unknown"
	if after.Uncertainty != nil {
		uncertainty = after.Uncertainty.String()
	}
	n.emit(Event{
		Kind:             "clock-peer-state-changed",
		ConnectionDetail: fmt.Sprintf("peer-relative state %s · sources %d · conflicts %d · offset %s · uncertainty %s · trusted UTC anchor unavailable", after.PeerState, after.PeerSources, after.ConflictingSources, offset, uncertainty),
	})
}
