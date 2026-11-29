package node

import (
	"errors"
	"sync"
	"time"

	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/libp2p/go-libp2p/p2p/protocol/holepunch"
)

// HolePunchSnapshot counts DCUtR attempts observed by libp2p's tracer.
// An ordinary direct dial never increments the success counter.
type HolePunchSnapshot struct {
	Enabled   bool
	LocalTest bool
	Attempts  uint64
	Successes uint64
	Failures  uint64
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

func (m *holePunchMonitor) Trace(event *holepunch.Event) {
	if event == nil || event.Remote == "" {
		return
	}
	kind := ""
	var reportErr error
	now := time.Now()
	m.mu.Lock()
	switch event.Type {
	case holepunch.StartHolePunchEvtT:
		m.last[event.Remote] = upgradeResult{Status: "DCUtR started", At: now}
		kind = "hole-punch-started"
		if m.gate != nil {
			m.gate.setPunch(event.Remote, true)
		}
	case holepunch.HolePunchAttemptEvtT:
		m.status.Attempts++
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
			m.last[event.Remote] = upgradeResult{Status: "DCUtR protocol error: " + result.Error, At: now}
			kind = "hole-punch-failed"
			reportErr = errors.New(result.Error)
			if m.gate != nil {
				m.gate.setPunch(event.Remote, false)
			}
		}
	}
	if len(m.last) > 256 {
		var oldest peer.ID
		var at time.Time
		for id, result := range m.last {
			if oldest == "" || result.At.Before(at) {
				oldest, at = id, result.At
			}
		}
		delete(m.last, oldest)
	}
	callback := m.onEvent
	m.mu.Unlock()
	if kind != "" && callback != nil {
		callback(kind, event.Remote, reportErr)
	}
}
