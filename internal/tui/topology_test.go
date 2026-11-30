package tui

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/pornaul/pornaul/internal/node"
)

func TestTopologyDrawsOnlyLocallyConfirmedEdges(t *testing.T) {
	localID, peerB, peerC := testPeerID(t), testPeerID(t), testPeerID(t)
	core := testCore(localID,
		node.PeerSummary{PeerID: peerB, Connected: true, ConnectionType: "Direct", DirectConnections: 1, ActivePaths: []string{"Direct QUIC IPv4"}},
		node.PeerSummary{PeerID: peerC, Connected: true, ConnectionType: "Relayed", RelayedConnections: 1, ActivePaths: []string{"Relayed QUIC IPv4"}},
	)
	m := newModel(context.Background(), core, "0.5.11.10")
	nodes := topologyTestNodes(&m, peerB, peerC)
	edges := m.topologyEdges(nodes)
	if len(edges) != 2 {
		t.Fatalf("edges = %+v, want only the two locally connected peer edges", edges)
	}
	for _, edge := range edges {
		if edge.from != localID || edge.kind == "candidate" {
			t.Fatalf("unconfirmed remote edge was inferred: %+v", edge)
		}
	}
	if edges[0].kind == edges[1].kind {
		t.Fatalf("direct and relay links were not distinguished: %+v", edges)
	}
}

func TestTopologyEmptyAndSinglePeerStates(t *testing.T) {
	localID := testPeerID(t)
	core := testCore(localID)
	m := newModel(context.Background(), core, "0.5.11.10")
	m.setTab(tabTopology)
	view := strings.Join(m.renderTopology(100), "\n")
	if !strings.Contains(view, "No other participants are known") || !strings.Contains(view, "YOU") {
		t.Fatalf("empty topology is not clear:\n%s", view)
	}
	remoteID := testPeerID(t)
	core.snapshot.KnownPeers = []node.PeerSummary{{PeerID: remoteID, Connected: true, DirectConnections: 1}}
	m.refresh()
	if edges := m.topologyEdges(topologyTestNodes(&m, remoteID)); len(edges) != 1 || edges[0].kind != "direct" {
		t.Fatalf("single direct peer topology = %+v", edges)
	}
}

func TestTopologyRouteCandidateIsExplicitAndNeverAnActiveLink(t *testing.T) {
	localID, peerB, peerC := testPeerID(t), testPeerID(t), testPeerID(t)
	core := testCore(localID,
		node.PeerSummary{PeerID: peerB, Connected: true, DirectConnections: 1, ConnectionType: "Direct"},
		node.PeerSummary{PeerID: peerC},
	)
	core.snapshot.PeerRecords = []node.PeerRecord{{PeerID: peerC.String(), Confidence: "indirect"}}
	core.snapshot.Routes = []node.RouteSummary{{Status: "candidate", Route: node.RouteCandidate{Destination: peerC.String(), NextHop: peerB.String(), Hops: 2, Cost: 12, Path: []string{peerB.String(), peerC.String()}}}}
	m := newModel(context.Background(), core, "0.5.11.10")
	edges := m.topologyEdges(topologyTestNodes(&m, peerB, peerC))
	if len(edges) != 2 {
		t.Fatalf("edges = %+v, want one local connection and one route candidate", edges)
	}
	if edges[0].kind != "candidate" && edges[1].kind != "candidate" {
		t.Fatalf("candidate route was not visually distinguished: %+v", edges)
	}
	for _, edge := range edges {
		if edge.from == localID && edge.to == peerC {
			t.Fatal("route candidate was incorrectly rendered as a local active connection")
		}
	}
}

func TestTopologyRecoveryAttemptAndBackoffAreDifferent(t *testing.T) {
	localID, connectingID, waitingID := testPeerID(t), testPeerID(t), testPeerID(t)
	core := testCore(localID,
		node.PeerSummary{PeerID: connectingID, Recovery: node.PeerRecoveryStatus{CurrentStrategy: "direct"}},
		node.PeerSummary{PeerID: waitingID, Recovery: node.PeerRecoveryStatus{NextAttempt: time.Now().Add(time.Minute)}},
	)
	m := newModel(context.Background(), core, "0.5.11.10")
	if state := topologyPeerState(m.peers[connectingID], m.peerRecords[connectingID]); state != "connecting" {
		t.Fatalf("active recovery state = %q, want connecting", state)
	}
	if state := topologyPeerState(m.peers[waitingID], m.peerRecords[waitingID]); state == "connecting" {
		t.Fatalf("backoff state %q was incorrectly marked as active recovery", state)
	}
	edges := m.topologyEdges(topologyTestNodes(&m, connectingID, waitingID))
	if len(edges) != 1 || edges[0].kind != "recovery" || edges[0].to != connectingID {
		t.Fatalf("recovery edges = %+v, want only the active attempt", edges)
	}
	if !m.topologyNeedsAnimation(time.Now()) {
		t.Fatal("active Recovery attempt did not schedule animated dashes")
	}
	if got := topologyRecoveryText(m.peers[waitingID].Recovery); !strings.Contains(got, "waiting · retry in") {
		t.Fatalf("backoff detail = %q", got)
	}
	firstFrame, secondFrame := newTopologyCanvas(80, 12, false), newTopologyCanvas(80, 12, false)
	from, to := topologyPoint{x: 5, y: 5}, topologyPoint{x: 74, y: 6}
	firstFrame.drawEdge(from, to, "recovery", 0)
	secondFrame.drawEdge(from, to, "recovery", 1)
	if strings.Join(firstFrame.render(), "\n") == strings.Join(secondFrame.render(), "\n") {
		t.Fatal("Recovery dashes did not advance between frames")
	}
	m.peers[connectingID] = node.PeerSummary{PeerID: connectingID, Recovery: node.PeerRecoveryStatus{NextAttempt: time.Now().Add(time.Minute)}}
	if m.topologyNeedsAnimation(time.Now()) {
		t.Fatal("backoff-only peer kept the animation timer active")
	}
}

func TestTopologySelectionSurvivesSnapshotsAndShowsConnectionFacts(t *testing.T) {
	localID, first, second := testPeerID(t), testPeerID(t), testPeerID(t)
	core := testCore(localID, node.PeerSummary{PeerID: first, Connected: true, DirectConnections: 1, ActiveConnections: []node.PeerConnectionSummary{{ConnectionType: "Direct", Transport: "QUIC", Direction: "inbound", Opened: time.Now().Add(-2 * time.Minute), LocalAddress: "/ip4/192.0.2.1/udp/1/quic-v1", RemoteAddress: "/ip4/198.51.100.2/udp/2/quic-v1"}}})
	m := newModel(context.Background(), core, "0.5.11.10")
	m.setTab(tabTopology)
	m.moveTopologySelection(1)
	if m.selectedTopology != first {
		t.Fatalf("selected topology node = %s, want %s", m.selectedTopology, first)
	}
	core.snapshot.KnownPeers = append(core.snapshot.KnownPeers, node.PeerSummary{PeerID: second})
	m.refresh()
	if m.selectedTopology != first {
		t.Fatalf("snapshot refresh changed selected node to %s", m.selectedTopology)
	}
	m.topologyDetails = true
	details := strings.Join(m.renderTopologyDetails(120), "\n")
	for _, expected := range []string{first.String(), "inbound", "QUIC", "open 2m", "Last success     unknown", "RTT              not measured"} {
		if !strings.Contains(details, expected) {
			t.Errorf("peer details missing %q:\n%s", expected, details)
		}
	}
}

func TestTopologyDisconnectAndReconnectTransitionsAreLocal(t *testing.T) {
	localID, remoteID := testPeerID(t), testPeerID(t)
	core := testCore(localID, node.PeerSummary{PeerID: remoteID})
	m := newModel(context.Background(), core, "0.5.11.10")
	core.snapshot.KnownPeers[0] = node.PeerSummary{PeerID: remoteID, Connected: true, DirectConnections: 1}
	m.refresh()
	if transition, ok := m.topologyTransitions[remoteID]; !ok || transition.from != "known" || transition.to != "direct" {
		t.Fatalf("join transition = %+v, present=%t", transition, ok)
	}
	core.snapshot.KnownPeers[0] = node.PeerSummary{PeerID: remoteID}
	m.refresh()
	if transition, ok := m.topologyTransitions[remoteID]; !ok || transition.from != "direct" || transition.to != "known" {
		t.Fatalf("disconnect transition = %+v, present=%t", transition, ok)
	}
	if state := topologyPeerState(m.peers[remoteID], m.peerRecords[remoteID]); state == "offline" {
		t.Fatal("losing this node's connection was reported as global offline")
	}
}

func TestTopologySnapshotRemovalCannotLeaveStaleActiveEdge(t *testing.T) {
	localID, remoteID := testPeerID(t), testPeerID(t)
	core := testCore(localID, node.PeerSummary{PeerID: remoteID, Connected: true, DirectConnections: 1})
	m := newModel(context.Background(), core, "0.5.11.10")
	core.snapshot.KnownPeers = nil
	m.refresh()
	if m.peers[remoteID].Connected || len(m.peers[remoteID].ActiveConnections) != 0 {
		t.Fatalf("removed Snapshot peer retained active state: %+v", m.peers[remoteID])
	}
	if edges := m.topologyEdges(topologyTestNodes(&m, remoteID)); len(edges) != 0 {
		t.Fatalf("removed Snapshot peer still has a graph edge: %+v", edges)
	}
}

func TestTopologyRelayToDirectTransitionTracksSnapshotState(t *testing.T) {
	localID, remoteID := testPeerID(t), testPeerID(t)
	core := testCore(localID, node.PeerSummary{PeerID: remoteID, Connected: true, ConnectionType: "Relayed", RelayedConnections: 1})
	m := newModel(context.Background(), core, "0.5.11.10")
	core.snapshot.KnownPeers[0] = node.PeerSummary{PeerID: remoteID, Connected: true, ConnectionType: "Direct", DirectConnections: 1}
	m.refresh()
	transition, ok := m.topologyTransitions[remoteID]
	if !ok || transition.from != "relay" || transition.to != "direct" {
		t.Fatalf("relay-to-direct transition = %+v, present=%t", transition, ok)
	}
	info := m.peers[remoteID]
	item := topologyNode{id: remoteID, info: info, state: topologyPeerState(info, m.peerRecords[remoteID])}
	if got := m.topologyNodeTone(item, transition.started); got != topologyTone("relay") {
		t.Fatalf("transition began with color %s, want relay blue %s", got, topologyTone("relay"))
	}
	if got := m.topologyNodeTone(item, transition.started.Add(time.Second)); got != topologyTone("direct") {
		t.Fatalf("transition ended with color %s, want direct green %s", got, topologyTone("direct"))
	}
}

func TestTopologyKeyboardControlsAndTickLifecycle(t *testing.T) {
	localID, remoteID := testPeerID(t), testPeerID(t)
	core := testCore(localID, node.PeerSummary{PeerID: remoteID, Connected: true, DirectConnections: 1})
	m := newModel(context.Background(), core, "0.5.11.10")
	m.setTab(tabEvents)
	_, cmd := m.handleKey(press(tea.KeyRight, ""))
	if m.activeTab != tabTopology || cmd == nil || !m.topologyTickPending {
		t.Fatal("entering active Topology did not start one animation tick")
	}
	if duplicate := m.topologyTickCmd(); duplicate != nil {
		t.Fatal("Topology scheduled duplicate animation timers")
	}
	zoom := m.topologyZoom
	sendKey(&m, press('+', "+"))
	if m.topologyZoom != zoom+1 {
		t.Fatal("+ did not zoom in")
	}
	sendKey(&m, press('-', "-"))
	if m.topologyZoom != zoom {
		t.Fatal("- did not zoom out")
	}
	sendKey(&m, press('0', "0"))
	if m.topologyZoom != 0 {
		t.Fatal("0 did not fit/center the graph")
	}
	sendKey(&m, press(' ', " "))
	if !m.topologyPaused {
		t.Fatal("Space did not pause animation")
	}
	stateBefore := core.snapshot.KnownPeers[0].Connected
	updated, _ := m.Update(topologyTickMsg{})
	m = updated.(model)
	if !m.topologyPaused || core.snapshot.KnownPeers[0].Connected != stateBefore {
		t.Fatal("paused animation changed network state")
	}
	sendKey(&m, press(' ', " "))
	sendKey(&m, press('v', "v"))
	if m.topologyPaused || m.topologyAnimations {
		t.Fatal("animation controls did not resume then disable animation")
	}
	sendKey(&m, press(tea.KeyEnter, ""))
	if !m.topologyDetails {
		t.Fatal("Enter did not open details")
	}
	sendKey(&m, press(tea.KeyEscape, ""))
	if m.topologyDetails {
		t.Fatal("Esc did not close topology details")
	}
	_, cmd = m.handleKey(press(tea.KeyRight, ""))
	if m.activeTab != tabSettings || cmd != nil {
		t.Fatal("leaving Topology did not stop animation ticks")
	}
	updated, _ = m.Update(topologyTickMsg{})
	m = updated.(model)
	if m.topologyTickPending {
		t.Fatal("stale topology tick remained pending after tab change")
	}
}

func TestTopologyDoesNotScheduleAnimationOnOtherTabsOrHeadlessCore(t *testing.T) {
	localID, remoteID := testPeerID(t), testPeerID(t)
	m := newModel(context.Background(), testCore(localID, node.PeerSummary{PeerID: remoteID, Connected: true}), "0.5.11.10")
	if cmd := m.topologyTickCmd(); cmd != nil || m.topologyTickPending {
		t.Fatal("animation scheduled while Overview is active")
	}
	m.setTab(tabTopology)
	if cmd := m.topologyTickCmd(); cmd == nil || !m.topologyTickPending {
		t.Fatal("active topology did not schedule its decorative tick")
	}
	m.setTab(tabPeers)
	if cmd := m.topologyTickCmd(); cmd != nil {
		t.Fatal("animation scheduled after leaving Topology")
	}
}

func TestTopologyASCIIAndStaticMode(t *testing.T) {
	t.Setenv("PRNL_TUI_ASCII", "1")
	canvas := newTopologyCanvas(40, 7, topologyASCII())
	canvas.drawNode(topologyPoint{x: 20, y: 3}, topologyNode{id: testPeerID(t), local: true}, topologyAccentHex)
	view := strings.Join(canvas.render(), "\n")
	if !strings.Contains(view, "+------------+") || strings.Contains(view, "╭") {
		t.Fatalf("ASCII fallback not selected:\n%s", view)
	}
	localID, remoteID := testPeerID(t), testPeerID(t)
	m := newModel(context.Background(), testCore(localID, node.PeerSummary{PeerID: remoteID, Connected: true}), "0.5.11.10")
	m.setTab(tabTopology)
	m.topologyAnimations = false
	if cmd := m.topologyTickCmd(); cmd != nil || m.topologyTickPending {
		t.Fatal("static topology scheduled animation")
	}
}

func TestTopologyLayoutIsDeterministicBoundedAndResizeSafe(t *testing.T) {
	localID := testPeerID(t)
	core := testCore(localID)
	for i := 0; i < 30; i++ {
		core.snapshot.KnownPeers = append(core.snapshot.KnownPeers, node.PeerSummary{PeerID: testPeerID(t)})
	}
	m := newModel(context.Background(), core, "0.5.11.10")
	m.setTab(tabTopology)
	for _, size := range [][2]int{{40, 12}, {60, 18}, {80, 24}, {120, 30}} {
		m.width, m.height = size[0], size[1]
		view := m.View().Content
		for i, line := range strings.Split(view, "\n") {
			if got := lipgloss.Width(line); got > size[0] {
				t.Errorf("view width %dx%d line %d is %d columns: %q", size[0], size[1], i, got, line)
			}
		}
		if got := len(strings.Split(view, "\n")); got > size[1] {
			t.Errorf("view has %d lines at height %d", got, size[1])
		}
	}
	ids := append([]peer.ID{localID}, m.peerIDs[:topologyMaxVisible]...)
	nodes := make([]topologyNode, len(ids))
	for i, id := range ids {
		nodes[i] = topologyNode{id: id, number: i}
	}
	first := topologyLayout(100, 14, nodes, 0)
	second := topologyLayout(100, 14, nodes, 0)
	for id, point := range first {
		if second[id] != point {
			t.Fatalf("layout changed for %s: %+v vs %+v", id, point, second[id])
		}
		if point.x < topologyBoxWidth/2 || point.x >= 100-topologyBoxWidth/2 || point.y < topologyBoxHeight/2 || point.y >= 14-topologyBoxHeight/2 {
			t.Fatalf("node %s outside canvas: %+v", id, point)
		}
	}
	if strings.Count(m.renderTopology(100)[0], "NETWORK TOPOLOGY") == 0 {
		t.Fatal("Topology view did not render its heading")
	}
	m.width, m.height = 120, 30
	graph := ansiEscapePattern.ReplaceAllString(strings.Join(m.renderTopology(120), "\n"), "")
	box := "╭────────────╮"
	if topologyASCII() {
		box = "+------------+"
	}
	if got := strings.Count(graph, box) / 2; got != topologyMaxVisible+1 {
		t.Fatalf("rendered %d node boxes, want local node plus %d visible peers:\n%s", got, topologyMaxVisible, graph)
	}
	if len(m.peerIDs) > topologyMaxVisible {
		m.selectedTopology = m.peerIDs[topologyMaxVisible]
		graph = ansiEscapePattern.ReplaceAllString(strings.Join(m.renderTopology(120), "\n"), "")
		if !strings.Contains(graph, fmt.Sprintf("%02d", m.peerNums[m.selectedTopology])) || !strings.Contains(graph, "participants 10–18 of 30") {
			t.Fatalf("selected peer on later page was not browsable:\n%s", graph)
		}
	}
}

func TestTopologyHidesHistoryWithoutLosingStableNumbers(t *testing.T) {
	localID, activeID, historicalID := testPeerID(t), testPeerID(t), testPeerID(t)
	core := testCore(localID, node.PeerSummary{PeerID: activeID, Connected: true, DirectConnections: 1}, node.PeerSummary{PeerID: historicalID})
	core.snapshot.PeerRecords = []node.PeerRecord{{PeerID: historicalID.String(), Confidence: "historical"}}
	m := newModel(context.Background(), core, "0.5.11.10")
	m.setTab(tabTopology)
	m.selectedTopology = activeID
	m.topologyShowHistory = false
	m.ensureTopologySelection()
	if got := m.topologyPeerIDs(); len(got) != 1 || got[0] != activeID {
		t.Fatalf("visible peers = %v, want only connected peer", got)
	}
	if m.peerNums[historicalID] == 0 || m.peerNums[activeID] == 0 {
		t.Fatal("session peer numbers were not assigned")
	}
}

func topologyTestNodes(m *model, ids ...peer.ID) []topologyNode {
	nodes := []topologyNode{{id: m.status.PeerID, local: true}}
	for _, id := range ids {
		nodes = append(nodes, topologyNode{id: id, number: m.peerNums[id], info: m.peers[id], record: m.peerRecords[id], state: topologyPeerState(m.peers[id], m.peerRecords[id])})
	}
	return nodes
}
