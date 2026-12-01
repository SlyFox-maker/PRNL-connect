package node

import (
	"errors"
	"strings"
	"sync"
	"time"

	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/libp2p/go-libp2p/p2p/protocol/holepunch"
)

// HolePunchSnapshot counts DCUtR attempts observed by libp2p's tracer.
// An ordinary direct dial never increments the success counter.
type HolePunchSnapshot struct {
	Enabled              bool
	LocalTest            bool
	NegotiationsStarted  uint64
	Attempts             uint64
	Successes            uint64
	Failures             uint64
	ProtocolErrors       uint64
	SetupFailures        uint64
	CandidateUnavailable uint64
	DirectDialSuccesses  uint64
	DirectDialFailures   uint64
}

type upgradeResult struct {
	Status string
	At     time.Time
}

type holePunchMonitor struct {
	mu      sync.RWMutex
	status  HolePunchSnapshot
	last    map[peer.ID]upgradeResult
	onEvent func(string, peer.ID, error)
	gate    *relayTestGater
}

var _ holepunch.EventTracer = (*holePunchMonitor)(nil)

func newHolePunchMonitor(enabled, localTest bool, gate *relayTestGater) *holePunchMonitor {
	return &holePunchMonitor{status: HolePunchSnapshot{Enabled: enabled, LocalTest: localTest}, last: make(map[peer.ID]upgradeResult), gate: gate}
}

func (m *holePunchMonitor) setReporter(report func(string, peer.ID, error)) {
	m.mu.Lock()
	m.onEvent = report
	m.mu.Unlock()
}

func (m *holePunchMonitor) snapshot() HolePunchSnapshot {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.status
}

func (m *holePunchMonitor) lastResult(id peer.ID) string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.last[id].Status
}

func (m *holePunchMonitor) noteDirectConnection(id peer.ID) {
	if id == "" {
		return
	}
	m.mu.Lock()
	if _, exists := m.last[id]; !exists {
		m.last[id] = upgradeResult{Status: "Direct connection observed; DCUtR not confirmed", At: time.Now()}
	}
	if len(m.last) > 256 {
		m.pruneOldestLocked()
	}
	m.mu.Unlock()
}

func (m *holePunchMonitor) Trace(event *holepunch.Event) {
	if event == nil || event.Remote == "" {
		return
	}
	kind := ""
	var reportErr error
	now := time.Now()
	m.mu.Lock()
	switch event.Type {
	case holepunch.DirectDialEvtT:
		result, ok := event.Evt.(*holepunch.DirectDialEvt)
		if !ok {
			break
		}
		if result.Success {
			m.status.DirectDialSuccesses++
			m.last[event.Remote] = upgradeResult{Status: "Direct dial succeeded; DCUtR not required", At: now}
			kind = "direct-dial-succeeded"
		} else {
			m.status.DirectDialFailures++
			m.last[event.Remote] = upgradeResult{Status: "Direct dial failed; DCUtR fallback pending", At: now}
			kind = "direct-dial-failed"
			if result.Error != "" {
				reportErr = errors.New(result.Error)
			}
		}
	case holepunch.StartHolePunchEvtT:
		m.status.NegotiationsStarted++
		m.last[event.Remote] = upgradeResult{Status: "DCUtR coordination completed; synchronized dial pending", At: now}
		kind = "hole-punch-coordinated"
		if m.gate != nil {
			m.gate.setPunch(event.Remote, true)
		}
	case holepunch.HolePunchAttemptEvtT:
		m.status.Attempts++
		m.last[event.Remote] = upgradeResult{Status: "DCUtR direct attempt started", At: now}
		kind = "hole-punch-attempt-started"
	case holepunch.EndHolePunchEvtT:
		result, ok := event.Evt.(*holepunch.EndHolePunchEvt)
		if !ok {
			break
		}
		if result.Success {
			m.status.Successes++
			m.last[event.Remote] = upgradeResult{Status: "DCUtR succeeded", At: now}
			kind = "hole-punch-succeeded"
		} else {
			m.status.Failures++
			m.last[event.Remote] = upgradeResult{Status: "DCUtR failed: " + result.Error, At: now}
			kind = "hole-punch-failed"
			if result.Error != "" {
				reportErr = errors.New(result.Error)
			}
		}
		if m.gate != nil {
			m.gate.setPunch(event.Remote, false)
		}
	case holepunch.ProtocolErrorEvtT:
		result, ok := event.Evt.(*holepunch.ProtocolErrorEvt)
		if ok {
			m.status.ProtocolErrors++
			m.status.SetupFailures++
			var classification string
			kind, classification = classifyHolePunchProtocolError(result.Error)
			if kind == "hole-punch-candidate-unavailable" {
				m.status.CandidateUnavailable++
			}
			m.last[event.Remote] = upgradeResult{Status: classification + ": " + result.Error, At: now}
			reportErr = errors.New(result.Error)
			if m.gate != nil {
				m.gate.setPunch(event.Remote, false)
			}
		}
	}
	if len(m.last) > 256 {
		m.pruneOldestLocked()
	}
	callback := m.onEvent
	m.mu.Unlock()
	if kind != "" && callback != nil {
		callback(kind, event.Remote, reportErr)
	}
}

func (m *holePunchMonitor) pruneOldestLocked() {
	var oldest peer.ID
	var at time.Time
	for id, result := range m.last {
		if oldest == "" || result.At.Before(at) {
			oldest, at = id, result.At
		}
	}
	delete(m.last, oldest)
}

func classifyHolePunchProtocolError(message string) (kind, classification string) {
	lower := strings.ToLower(message)
	if strings.Contains(lower, "no public address") || strings.Contains(lower, "public addresses") || strings.Contains(lower, "at least one address") {
		return "hole-punch-candidate-unavailable", "DCUtR candidate unavailable"
	}
	return "hole-punch-setup-failed", "DCUtR setup failed before a synchronized dial attempt"
}
