package tui

import (
	"context"
	"fmt"
	"math"
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/pornaul/pornaul/internal/config"
	"github.com/pornaul/pornaul/internal/node"
)

func resizeTopologyModel(m *model, width, height int) {
	updated, _ := m.Update(tea.WindowSizeMsg{Width: width, Height: height})
	*m = updated.(model)
}

func TestTopologyDrawsOnlyLocallyConfirmedEdges(t *testing.T) {
	localID, peerB, peerC := testPeerID(t), testPeerID(t), testPeerID(t)
	core := testCore(localID,
		node.PeerSummary{PeerID: peerB, Connected: true, ConnectionType: "Direct", DirectConnections: 1, ActivePaths: []string{"Direct QUIC IPv4"}},
		node.PeerSummary{PeerID: peerC, Connected: true, ConnectionType: "Relayed", RelayedConnections: 1, ActivePaths: []string{"Relayed QUIC IPv4"}},
	)
	m := newModel(context.Background(), core, "0.5.11.10.1")
	m.setTab(tabTopology)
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
	m := newModel(context.Background(), core, "0.5.11.10.1")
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
	m := newModel(context.Background(), core, "0.5.11.10.1")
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
	m := newModel(context.Background(), core, "0.5.11.10.1")
	m.setTab(tabTopology)
	m.topologyShowHistory = true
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
	firstFrame, secondFrame := newTopologyCanvas(80, 12, true), newTopologyCanvas(80, 12, true)
	from, to := topologyPoint{x: 5, y: 5}, topologyPoint{x: 74, y: 6}
	epoch := time.Now()
	firstFrame.drawEdge(from, to, "recovery", epoch, epoch)
	secondFrame.drawEdge(from, to, "recovery", epoch.Add(80*time.Millisecond), epoch)
	if strings.Join(firstFrame.render(), "\n") == strings.Join(secondFrame.render(), "\n") {
		t.Fatal("Recovery dashes did not advance between frames")
	}
	m.peers[connectingID] = node.PeerSummary{PeerID: connectingID, Recovery: node.PeerRecoveryStatus{NextAttempt: time.Now().Add(time.Minute)}}
	if m.topologyNeedsAnimation(time.Now()) {
		t.Fatal("backoff-only peer kept the animation timer active")
	}
}

func TestTopologyRecoveryAnimationRequiresHistoryVisibility(t *testing.T) {
	localID, remoteID := testPeerID(t), testPeerID(t)
	m := newModel(context.Background(), testCore(localID, node.PeerSummary{PeerID: remoteID, Recovery: node.PeerRecoveryStatus{CurrentStrategy: "direct"}}), "0.5.11.10.2")
	m.setTab(tabTopology)
	if slices.Contains(m.topologyPeerIDs(), remoteID) || m.topologyNeedsAnimation(time.Now()) || m.topologyTickCmd() != nil {
		t.Fatal("hidden inactive Recovery peer scheduled animation with History off")
	}
	_, cmd := m.handleKey(press('h', "h"))
	if !slices.Contains(m.topologyPeerIDs(), remoteID) || cmd == nil {
		t.Fatal("History did not reveal the active Recovery attempt and schedule its animation")
	}
}

func TestTopologySelectionSurvivesSnapshotsAndShowsConnectionFacts(t *testing.T) {
	localID, first, second := testPeerID(t), testPeerID(t), testPeerID(t)
	core := testCore(localID, node.PeerSummary{PeerID: first, Connected: true, DirectConnections: 1, ActiveConnections: []node.PeerConnectionSummary{{ConnectionType: "Direct", Transport: "QUIC", SecurityProtocol: "TLS 1.3 (QUIC; implicit)", Direction: "inbound", Opened: time.Now().Add(-2 * time.Minute), LocalAddress: "/ip4/192.0.2.1/udp/1/quic-v1", RemoteAddress: "/ip4/198.51.100.2/udp/2/quic-v1"}}})
	m := newModel(context.Background(), core, "0.5.11.10.1")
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
	for _, expected := range []string{first.String(), "inbound", "QUIC", "TLS 1.3 (QUIC; implicit)", "open 2m", "Last success     unknown", "RTT              not measured"} {
		if !strings.Contains(details, expected) {
			t.Errorf("peer details missing %q:\n%s", expected, details)
		}
	}
}

func TestTopologySelectionSurvivesTerminalResize(t *testing.T) {
	localID := testPeerID(t)
	core := testCore(localID)
	for i := 0; i < 12; i++ {
		id := testPeerID(t)
		core.snapshot.KnownPeers = append(core.snapshot.KnownPeers, node.PeerSummary{
			PeerID: id, Connected: true, DirectConnections: 1, ConnectionType: "Direct",
			ActiveConnections: []node.PeerConnectionSummary{{ConnectionType: "Direct", Transport: "QUIC", RemoteAddress: fmt.Sprintf("/ip4/203.0.113.%d/udp/%d/quic-v1/p2p/%s", i+1, 4001+i, id)}},
		})
	}
	m := newModel(context.Background(), core, "0.5.14.2.2")
	m.setTab(tabTopology)
	m.moveTopologySelection(5)
	selected := m.selectedTopology
	m.topologyDetails = true
	for _, size := range [][2]int{{40, 15}, {60, 20}, {80, 24}, {100, 30}, {120, 40}, {160, 50}} {
		resizeTopologyModel(&m, size[0], size[1])
		if m.selectedTopology != selected || !m.topologyDetails {
			t.Fatalf("selection/details changed at %dx%d: selected=%s details=%t", size[0], size[1], m.selectedTopology, m.topologyDetails)
		}
		view := ansiEscapePattern.ReplaceAllString(m.View().Content, "")
		if !strings.Contains(view, fmt.Sprintf("#%02d", m.peerNums[selected])) && !strings.Contains(view, selected.String()) {
			t.Fatalf("selected peer disappeared from the resized view at %dx%d:\n%s", size[0], size[1], view)
		}
	}
}

func TestTopologySyntheticPeerCountsRemainCircularAndPaged(t *testing.T) {
	for _, count := range []int{1, 3, 5, 10, 25, 50, 100} {
		t.Run(fmt.Sprintf("peers_%d", count), func(t *testing.T) {
			localID := testPeerID(t)
			core := testCore(localID)
			for i := 0; i < count; i++ {
				id := testPeerID(t)
				core.snapshot.KnownPeers = append(core.snapshot.KnownPeers, node.PeerSummary{
					PeerID: id, Connected: true, DirectConnections: 1, ConnectionType: "Direct",
					ActiveConnections: []node.PeerConnectionSummary{{ConnectionType: "Direct", Transport: "QUIC", RemoteAddress: fmt.Sprintf("/ip4/203.0.113.%d/udp/%d/quic-v1/p2p/%s", i%250+1, 4001+i, id)}},
				})
			}
			m := newModel(context.Background(), core, "0.5.14.2.2")
			m.setTab(tabTopology)
			m.topologyAnimations = false
			resizeTopologyModel(&m, 160, 50)
			m.ensureTopologySelection()
			peerIDs := m.topologyPeerIDs()
			_, nodes, _, _ := m.topologyPageNodes(peerIDs, time.Now(), m.width-2)
			positions := topologyLayout(m.width-2, topologyGraphHeight(m.height), nodes, 0)
			placements, fits := topologyLabelPlacements(m.width-2, topologyGraphHeight(m.height), nodes, positions, topologyASCII(), topologySuffixes(m.peerIDs))
			if !fits || len(nodes) > topologyMaxVisible+1 || len(placements) != len(nodes) {
				t.Fatalf("page does not fit at peer count %d: nodes=%d placements=%d fits=%t", count, len(nodes), len(placements), fits)
			}
			for i, left := range nodes {
				for _, right := range nodes[i+1:] {
					if topologyRectsOverlap(topologyNodeRectSized(positions[left.id], left, topologyASCII(), m.width < 94 || topologyGraphHeight(m.height) < 16), topologyNodeRectSized(positions[right.id], right, topologyASCII(), m.width < 94 || topologyGraphHeight(m.height) < 16)) {
						t.Fatalf("node circles overlap for %d peers: %s and %s", count, left.id, right.id)
					}
				}
			}
			view := ansiEscapePattern.ReplaceAllString(m.View().Content, "")
			if len(strings.Split(view, "\n")) > m.height || !strings.Contains(view, "YOU") || !strings.Contains(view, "#01") {
				t.Fatalf("bounded circular graph missing local/peer labels for %d peers:\n%s", count, view)
			}
			for _, item := range nodes {
				if item.local {
					continue
				}
				label := fmt.Sprintf("#%02d", item.number)
				endpoint := topologyPeerEndpoint(item.info).ip
				if !strings.Contains(view, label) || !strings.Contains(view, endpoint) {
					t.Fatalf("visible peer label/IP missing for %d-peer fixture (%s, %s):\n%s", count, label, endpoint, view)
				}
			}
		})
	}
}

func TestTopologyLayoutSupportsMultipleConcentricPeerRings(t *testing.T) {
	localID := testPeerID(t)
	nodes := []topologyNode{{id: localID, local: true, number: 0}}
	for index := 0; index < 16; index++ {
		id := testPeerID(t)
		nodes = append(nodes, topologyNode{id: id, number: index + 1, state: "direct"})
	}
	const width, height = 320, 80
	positions := topologyLayout(width, height, nodes, 0)
	center := positions[localID]
	outer := positions[nodes[1].id]
	inner := positions[nodes[9].id]
	outerRadius := math.Hypot(float64(outer.x-center.x), float64(outer.y-center.y))
	innerRadius := math.Hypot(float64(inner.x-center.x), float64(inner.y-center.y))
	if innerRadius >= outerRadius {
		t.Fatalf("second peer ring did not move inward: outer=%0.1f inner=%0.1f", outerRadius, innerRadius)
	}
	for i, left := range nodes {
		for _, right := range nodes[i+1:] {
			if topologyRectsOverlap(topologyNodeRectSized(positions[left.id], left, topologyASCII(), false), topologyNodeRectSized(positions[right.id], right, topologyASCII(), false)) {
				t.Fatalf("multi-ring node circles overlap: %s and %s", left.id, right.id)
			}
		}
	}
}

func TestTopologyRelayPathUsesAuthenticatedCircuitAndHighlightsSelectedRoute(t *testing.T) {
	localID, relayID, targetID := testPeerID(t), testPeerID(t), testPeerID(t)
	core := testCore(localID,
		node.PeerSummary{PeerID: relayID, Connected: true, ConnectionType: "Direct", DirectConnections: 1, ActiveConnections: []node.PeerConnectionSummary{{ConnectionType: "Direct", Transport: "QUIC", RemoteAddress: "/ip4/198.51.100.10/udp/4001/quic-v1/p2p/" + relayID.String()}}},
		node.PeerSummary{PeerID: targetID, Connected: true, ConnectionType: "Relayed", RelayedConnections: 1, RTT: 120 * time.Millisecond, ActiveConnections: []node.PeerConnectionSummary{{ConnectionType: "Relayed", Transport: "QUIC", RemoteAddress: "/ip4/198.51.100.10/udp/4001/quic-v1/p2p/" + relayID.String() + "/p2p-circuit/p2p/" + targetID.String()}}},
	)
	m := newModel(context.Background(), core, "0.5.14.2.2")
	m.setTab(tabTopology)
	m.selectedTopology = targetID
	ids := []peer.ID{relayID, targetID}
	nodes := topologyGraphNodes(&m, ids, time.Now())
	edges := m.topologyEdgesAt(nodes, time.Now())
	if len(edges) != 2 {
		t.Fatalf("actual topology edges = %+v, want local→relay and relay→target", edges)
	}
	if edges[0].from != localID || edges[0].to != relayID || edges[0].kind != "direct" || !edges[0].selectedPath || edges[1].from != relayID || edges[1].to != targetID || edges[1].kind != "relay" || !edges[1].selectedPath {
		t.Fatalf("selected circuit path is incomplete or inferred incorrectly: %+v", edges)
	}
	resizeTopologyModel(&m, 160, 50)
	m.topologyAnimations = false
	view := ansiEscapePattern.ReplaceAllString(strings.Join(m.renderTopology(158), "\n"), "")
	for _, want := range []string{"198.51.100.10", "Relay · QUIC", "#02"} {
		if !strings.Contains(view, want) {
			t.Errorf("relay topology omitted %q:\n%s", want, view)
		}
	}
	if strings.Contains(view, "Relay IP") || strings.Contains(view, "RELAY") {
		t.Fatalf("peer label repeats connection metadata instead of keeping only number and IP:\n%s", view)
	}

	// When a real direct connection coexists, it is selected for new paths;
	// the circuit remains visible as a separate, unselected actual connection.
	target := core.snapshot.KnownPeers[1]
	target.ConnectionType = "Direct + Relayed"
	target.DirectConnections = 1
	target.ActiveConnections = append(target.ActiveConnections, node.PeerConnectionSummary{ConnectionType: "Direct", Transport: "QUIC", RemoteAddress: "/ip4/203.0.113.20/udp/4200/quic-v1/p2p/" + targetID.String()})
	core.snapshot.KnownPeers[1] = target
	m.refresh()
	nodes = topologyGraphNodes(&m, []peer.ID{relayID, targetID}, time.Now())
	edges = m.topologyEdgesAt(nodes, time.Now())
	var directSelected, relayUnselected bool
	for _, edge := range edges {
		if edge.to == targetID && edge.kind == "direct" && edge.selectedPath {
			directSelected = true
		}
		if edge.to == targetID && edge.kind == "relay" && !edge.selectedPath {
			relayUnselected = true
		}
	}
	if !directSelected || !relayUnselected {
		t.Fatalf("direct preference did not preserve distinct circuit path state: %+v", edges)
	}
}

func TestTopologyDisconnectAndReconnectTransitionsAreLocal(t *testing.T) {
	localID, remoteID := testPeerID(t), testPeerID(t)
	core := testCore(localID, node.PeerSummary{PeerID: remoteID})
	m := newModel(context.Background(), core, "0.5.11.10.1")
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
	m := newModel(context.Background(), core, "0.5.11.10.1")
	core.snapshot.KnownPeers = nil
	m.refresh()
	if m.peers[remoteID].Connected || len(m.peers[remoteID].ActiveConnections) != 0 {
		t.Fatalf("removed Snapshot peer retained active state: %+v", m.peers[remoteID])
	}
	if edges := m.topologyEdges(topologyTestNodes(&m, remoteID)); len(edges) != 1 || !edges[0].fading || edges[0].kind != "direct" {
		t.Fatalf("removed Snapshot peer did not transition to a fading edge: %+v", edges)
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
	if !m.topologyAnimations {
		t.Fatal("topology animation should be enabled by default")
	}
	m.setTab(tabEvents)
	_, cmd := m.handleKey(press(tea.KeyRight, ""))
	if m.activeTab != tabTopology || cmd == nil || !m.topologyTickPending {
		t.Fatal("entering active Topology did not start one animation tick")
	}
	if duplicate := m.topologyTickCmd(); duplicate != nil {
		t.Fatal("Topology scheduled duplicate animation timers")
	}
	firstTick := cmd()
	updated, nextTick := m.Update(firstTick)
	m = updated.(model)
	if m.topologyFrame != 1 || nextTick == nil || !m.topologyTickPending {
		t.Fatal("Bubble Tea tick did not advance and schedule exactly one following frame")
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
	updated, _ = m.Update(topologyTickMsg{})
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

func TestTopologyPauseFreezesFramesAndResumeShiftsTransitions(t *testing.T) {
	localID, remoteID := testPeerID(t), testPeerID(t)
	m := newModel(context.Background(), testCore(localID, node.PeerSummary{PeerID: remoteID, Connected: true, ConnectionType: "Direct", DirectConnections: 1}), "0.5.11.10.2")
	m.setTab(tabTopology)
	resizeTopologyModel(&m, 120, 30)
	start := time.Now()
	m.topologyEpoch = start
	m.updateTopologyLayout(start)
	pauseStart := start.Add(100 * time.Millisecond)
	m.topologyPaused = true
	m.topologyPauseStarted = pauseStart
	first := m.renderTopologyAt(120, pauseStart)
	later := m.renderTopologyAt(120, pauseStart.Add(5*time.Second))
	if !slices.Equal(first, later) {
		t.Fatal("rendering during a pause advanced topology animation time")
	}

	oldEpoch := m.topologyEpoch
	oldEdgeTransition := pauseStart.Add(-200 * time.Millisecond)
	oldPositionTransition := pauseStart.Add(-150 * time.Millisecond)
	m.topologyTransitions[remoteID] = topologyTransition{from: "relay", to: "direct", started: oldEdgeTransition}
	m.topologyPositionTransitions[remoteID] = topologyPositionTransition{from: topologyPoint{x: 30, y: 5}, to: topologyPoint{x: 40, y: 5}, started: oldPositionTransition}
	m.topologyPauseStarted = time.Now().Add(-2 * time.Second)
	_, cmd := m.handleKey(press(' ', " "))
	if m.topologyPaused || cmd != nil {
		t.Fatal("Space did not resume the paused topology without restarting disabled animation")
	}
	shift := m.topologyEpoch.Sub(oldEpoch)
	if shift < time.Second {
		t.Fatalf("resuming did not preserve elapsed animation time: shifted by %s", shift)
	}
	if got := m.topologyTransitions[remoteID].started.Sub(oldEdgeTransition); got != shift {
		t.Fatalf("edge transition shifted by %s, want the pause duration %s", got, shift)
	}
	if got := m.topologyPositionTransitions[remoteID].started.Sub(oldPositionTransition); got != shift {
		t.Fatalf("layout transition shifted by %s, want the pause duration %s", got, shift)
	}
}

func TestTopologyDoesNotScheduleAnimationOnOtherTabsOrHeadlessCore(t *testing.T) {
	localID, remoteID := testPeerID(t), testPeerID(t)
	m := newModel(context.Background(), testCore(localID, node.PeerSummary{PeerID: remoteID, Connected: true, ConnectionType: "Direct", DirectConnections: 1}), "0.5.11.10")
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
	if !strings.Contains(view, "@") || strings.Contains(view, "(") || strings.Contains(view, ")") || strings.Contains(view, "╭") || strings.Contains(view, "●") {
		t.Fatalf("ASCII fallback not selected:\n%s", view)
	}
	asciiEdge := newTopologyCanvas(40, 7, true)
	now := time.Now()
	asciiEdge.drawEdge(topologyPoint{x: 2, y: 3}, topologyPoint{x: 37, y: 4}, "direct", now, now)
	if diagonal := strings.Join(asciiEdge.render(), "\n"); strings.Contains(diagonal, "////") || strings.Contains(diagonal, "\\\\\\\\") {
		t.Fatalf("ASCII diagonal rendered as a long slash stripe:\n%s", diagonal)
	}
	localID, remoteID := testPeerID(t), testPeerID(t)
	core := testCore(localID, node.PeerSummary{PeerID: remoteID, Connected: true, DirectConnections: 1, ConnectionType: "Direct"})
	m := newModel(context.Background(), core, "0.5.11.10")
	m.topologyAnimations = false
	m.setTab(tabTopology)
	resizeTopologyModel(&m, 120, 40)
	legend := ansiEscapePattern.ReplaceAllString(strings.Join(m.renderTopologyAt(120, time.Now()), "\n"), "")
	if !strings.Contains(legend, "-- Direct") || !strings.Contains(legend, ".. Relay circuit") || !strings.Contains(legend, ".. Recovery / route candidate") {
		t.Fatalf("ASCII topology legend contains unsupported glyphs or omits path types:\n%s", legend)
	}
	if strings.Contains(legend, "┄┄ Relay circuit") {
		t.Fatalf("ASCII topology legend still contains the Unicode relay glyph:\n%s", legend)
	}
	selected := newTopologyCanvas(40, 7, true)
	selected.drawEdgeWithSelection(topologyPoint{x: 2, y: 3}, topologyPoint{x: 37, y: 3}, "direct", "#FFE08A", 0, now, now, true)
	if view := strings.Join(selected.render(), "\n"); strings.Contains(view, "=") {
		t.Fatalf("selected route replaced dotted path markers with equals signs:\n%s", view)
	}
	if cmd := m.topologyTickCmd(); cmd != nil || m.topologyTickPending {
		t.Fatal("static topology scheduled animation")
	}
}

func TestTopologyASCIIDetectionForWindowsTerminals(t *testing.T) {
	tests := []struct {
		name          string
		goos          string
		override      string
		hasOverride   bool
		term          string
		wtSession     string
		unicodeGlyphs bool
		want          bool
	}{
		{name: "forced ASCII on Windows Console Host", goos: "windows", override: "1", hasOverride: true, want: true},
		{name: "explicit Unicode override on Windows Console Host", goos: "windows", override: "0", hasOverride: true, want: false},
		{name: "classic non-UTF8 Windows console uses ASCII", goos: "windows", want: true},
		{name: "UTF8 Windows console without topology glyphs uses ASCII", goos: "windows", unicodeGlyphs: false, want: true},
		{name: "UTF8 Windows console with topology glyphs keeps Unicode", goos: "windows", unicodeGlyphs: true, want: false},
		{name: "Windows Terminal keeps Unicode", goos: "windows", wtSession: "session-id", want: false},
		{name: "configured Windows terminal keeps Unicode", goos: "windows", term: "xterm-256color", want: false},
		{name: "dumb terminal uses ASCII", goos: "linux", term: "dumb", want: true},
		{name: "explicit Unicode override takes precedence", goos: "linux", override: "0", hasOverride: true, term: "dumb", want: false},
		{name: "Unix terminal keeps Unicode by default", goos: "linux", want: false},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := topologyASCIIForEnvironment(test.goos, test.override, test.hasOverride, test.term, test.wtSession, test.unicodeGlyphs); got != test.want {
				t.Fatalf("topologyASCIIForEnvironment() = %t, want %t", got, test.want)
			}
		})
	}
}

func TestTopologyUsesCompactTextAtNarrowStandardWidth(t *testing.T) {
	t.Setenv("PRNL_TUI_ASCII", "1")
	m := newModel(context.Background(), testCore(testPeerID(t)), "0.5.14.2.2")
	m.width, m.height = 80, 24
	m.topologyAnimations = false
	m.setTab(tabTopology)

	lines := m.renderTopologyAt(78, time.Now())
	view := ansiEscapePattern.ReplaceAllString(strings.Join(lines, "\n"), "")
	for _, want := range []string{
		"0 known · 0 connected",
		"No peers known; local node centered.",
		"Legend  -- Direct  .. Relay  .. Candidate",
	} {
		if !strings.Contains(view, want) {
			t.Fatalf("narrow topology view omits %q:\n%s", want, view)
		}
	}
	for i, line := range lines {
		if width := lipgloss.Width(line); width > 78 {
			t.Errorf("topology line %d is %d cells at width 78:\n%s", i+1, width, line)
		}
	}
}

func TestTopologyLayoutIsDeterministicBoundedAndResizeSafe(t *testing.T) {
	localID := testPeerID(t)
	core := testCore(localID)
	for i := 0; i < 30; i++ {
		core.snapshot.KnownPeers = append(core.snapshot.KnownPeers, node.PeerSummary{PeerID: testPeerID(t)})
	}
	m := newModel(context.Background(), core, "0.5.11.10.1")
	m.setTab(tabTopology)
	m.topologyShowHistory = true
	for _, size := range [][2]int{{40, 15}, {60, 20}, {80, 24}, {100, 30}, {120, 40}, {160, 50}} {
		resizeTopologyModel(&m, size[0], size[1])
		view := m.View().Content
		for i, line := range strings.Split(view, "\n") {
			if got := lipgloss.Width(line); got > size[0] {
				t.Errorf("view width %dx%d line %d is %d columns: %q", size[0], size[1], i, got, line)
			}
		}
		if got := len(strings.Split(view, "\n")); got > size[1] {
			t.Errorf("view has %d lines at height %d", got, size[1])
		}
		graph := ansiEscapePattern.ReplaceAllString(strings.Join(m.renderTopology(max(16, size[0]-2)), "\n"), "")
		if !strings.Contains(graph, "NETWORK TOPOLOGY") || !strings.Contains(graph, "YOU") || (!strings.Contains(graph, "◆") && !strings.Contains(graph, "@")) {
			t.Errorf("topology lost its circular local node at %dx%d:\n%s", size[0], size[1], graph)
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
		if point.x < 0 || point.x >= 100 || point.y < 0 || point.y >= 14 {
			t.Fatalf("node %s outside canvas: %+v", id, point)
		}
	}
	if strings.Count(m.renderTopology(100)[0], "NETWORK TOPOLOGY") == 0 {
		t.Fatal("Topology view did not render its heading")
	}
	resizeTopologyModel(&m, 160, 50)
	graph := ansiEscapePattern.ReplaceAllString(strings.Join(m.renderTopology(120), "\n"), "")
	if !strings.Contains(graph, "YOU") || strings.Count(graph, "#") == 0 {
		t.Fatalf("rendered graph is missing local or remote node labels:\n%s", graph)
	}
	if len(m.peerIDs) > topologyMaxVisible {
		pageSize := topologyPageCapacity(m.width, m.height)
		m.selectedTopology = m.peerIDs[pageSize]
		m.updateTopologyLayout(time.Now())
		graph = ansiEscapePattern.ReplaceAllString(strings.Join(m.renderTopology(120), "\n"), "")
		_, _, start, end := m.topologyPageNodes(m.topologyPeerIDs(), time.Now(), 120)
		selectedLabel := fmt.Sprintf("#%02d", m.peerNums[m.selectedTopology])
		if !strings.Contains(graph, selectedLabel) || !strings.Contains(graph, fmt.Sprintf("participants %d–%d of 30", start+1, end)) {
			t.Fatalf("selected peer on later page was not browsable:\n%s", graph)
		}
	}
}

func TestTopologyMicroViewKeepsUnicodeRendererWhenAvailable(t *testing.T) {
	t.Setenv("PRNL_TUI_ASCII", "0")
	localID, remoteID := testPeerID(t), testPeerID(t)
	core := testCore(localID, node.PeerSummary{
		PeerID: remoteID, Connected: true, DirectConnections: 1, ConnectionType: "Direct",
		ActiveConnections: []node.PeerConnectionSummary{{ConnectionType: "Direct", Transport: "QUIC", RemoteAddress: "/ip4/203.0.113.8/udp/4001/quic-v1/p2p/" + remoteID.String()}},
	})
	m := newModel(context.Background(), core, "0.5.14.2.3")
	m.setTab(tabTopology)
	m.selectedTopology = remoteID
	m.topologyAnimations = false
	resizeTopologyModel(&m, 60, 20)
	graph := ansiEscapePattern.ReplaceAllString(strings.Join(m.renderTopologyAt(58, time.Now()), "\n"), "")
	for _, want := range []string{"NETWORK TOPOLOGY", "YOU", "#01", "203.0.113.8", "◆"} {
		if !strings.Contains(graph, want) {
			t.Errorf("Unicode micro topology omitted %q:\n%s", want, graph)
		}
	}
	for _, glyph := range graph {
		if glyph >= 0x2800 && glyph <= 0x28FF {
			return
		}
	}
	t.Fatalf("Unicode micro topology did not render Braille circle dots:\n%s", graph)
}

func TestTopologyYExplainsMissingEndpointAndOpensInviteActionsForPeer(t *testing.T) {
	localID := testPeerID(t)
	localModel := newModel(context.Background(), testCore(localID), "0.5.14.2.3")
	localModel.setTab(tabTopology)
	sendKey(&localModel, press('y', "y"))
	if !localModel.commandMode || localModel.showClipboardActions || !strings.HasPrefix(localModel.input.String(), "invite ") {
		t.Fatalf("Y without a confirmed local endpoint should open manual Invite input: command=%t actions=%t input=%q", localModel.commandMode, localModel.showClipboardActions, localModel.input.String())
	}
	if !strings.Contains(strings.Join(localModel.output, "\n"), "Invite Actions need a confirmed local endpoint") {
		t.Fatal("manual Invite input did not explain why Invite Actions were unavailable")
	}
	codeOnlyLocal := newModel(context.Background(), testCore(localID), "0.5.14.2.3")
	codeOnlyLocal.setTab(tabTopology)
	sendKey(&codeOnlyLocal, press('y', ""))
	if !codeOnlyLocal.commandMode || !strings.HasPrefix(codeOnlyLocal.input.String(), "invite ") {
		t.Fatal("Y with a printable key code and empty Text did not open manual Invite input")
	}

	remoteID := testPeerID(t)
	remote := node.PeerSummary{
		PeerID: remoteID, Connected: true, DirectConnections: 1, ConnectionType: "Direct",
		ActiveConnections: []node.PeerConnectionSummary{{ConnectionType: "Direct", Transport: "QUIC", RemoteAddress: "/ip4/203.0.113.9/udp/4002/quic-v1/p2p/" + remoteID.String()}},
	}
	peerModel := newModel(context.Background(), testCore(localID, remote), "0.5.14.2.3")
	peerModel.setTab(tabTopology)
	peerModel.selectedTopology = remoteID
	sendKey(&peerModel, press('Y', ""))
	if !peerModel.showClipboardActions || !peerModel.clipboardActionInvitation || peerModel.clipboardActionValue == "" {
		t.Fatal("Y on a peer with an authenticated address did not open Invite Actions")
	}
	if strings.Contains(strings.Join(peerModel.output, "\n"), peerModel.clipboardActionValue) {
		t.Fatal("prepared invitation token leaked into ordinary TUI output")
	}
}

func TestTopologyPeerSuffixesGrowOnCollisionAndNumbersStayStable(t *testing.T) {
	suffixes := uniquePeerIDSuffixes([]string{"peer-prefix-AAA1234567", "different-BBB1234567", "unique-9876543"})
	if suffixes[0] == suffixes[1] || len(suffixes[0]) <= 7 || len(suffixes[1]) <= 7 {
		t.Fatalf("colliding suffixes were not extended: %q / %q", suffixes[0], suffixes[1])
	}
	if suffixes[2] != "9876543" {
		t.Fatalf("unique suffix = %q, want the last seven characters", suffixes[2])
	}

	localID, firstID, secondID := testPeerID(t), testPeerID(t), testPeerID(t)
	core := testCore(localID, node.PeerSummary{PeerID: firstID}, node.PeerSummary{PeerID: secondID})
	m := newModel(context.Background(), core, "0.5.11.10.1")
	firstNumber := m.peerNums[firstID]
	core.snapshot.KnownPeers = append(core.snapshot.KnownPeers, node.PeerSummary{PeerID: testPeerID(t)})
	m.refresh()
	if m.peerNums[firstID] != firstNumber {
		t.Fatalf("session peer number changed from %d to %d", firstNumber, m.peerNums[firstID])
	}
}

func TestTopologyEndpointLabelsUseAuthenticatedConnectionFacts(t *testing.T) {
	remoteID, relayID := testPeerID(t), testPeerID(t)
	direct := node.PeerSummary{PeerID: remoteID, Connected: true, RTT: 163 * time.Millisecond, ActiveConnections: []node.PeerConnectionSummary{{
		ConnectionType: "Direct", Transport: "QUIC", RemoteAddress: "/ip6/2001:db8::7/udp/4102/quic-v1/p2p/" + remoteID.String(),
	}}}
	endpoint := topologyPeerEndpoint(direct)
	if endpoint.address != "[2001:db8::7]:4102" || topologyConnectionMeta(direct, endpoint) != "QUIC · 163ms" {
		t.Fatalf("IPv6 active endpoint label = %+v / %q", endpoint, topologyConnectionMeta(direct, endpoint))
	}

	relayed := node.PeerSummary{PeerID: remoteID, Connected: true, ConnectionType: "Relayed", RelayedConnections: 1, ActiveConnections: []node.PeerConnectionSummary{{
		ConnectionType: "Relayed", Transport: "QUIC", RemoteAddress: "/ip4/198.51.100.8/udp/5102/quic-v1/p2p/" + relayID.String() + "/p2p-circuit/p2p/" + remoteID.String(),
	}}}
	endpoint = topologyPeerEndpoint(relayed)
	if endpoint.address != "198.51.100.8:5102" || topologyConnectionMeta(relayed, endpoint) != "Relay server · QUIC" {
		t.Fatalf("relay endpoint label = %+v / %q", endpoint, topologyConnectionMeta(relayed, endpoint))
	}

	disconnected := node.PeerSummary{PeerID: remoteID, AddressDetails: []node.PeerAddressSummary{
		{Address: "/ip4/127.0.0.1/tcp/1", Source: "peerstore", Status: "local hint · unverified"},
		{Address: "/ip4/192.0.2.4/tcp/4001", Source: "previous authenticated connection", Status: "stale · last successful 2026-01-01"},
	}}
	endpoint = topologyPeerEndpoint(disconnected)
	if endpoint.address != "192.0.2.4:4001" || topologyConnectionMeta(disconnected, endpoint) != "Historical · Last TCP" {
		t.Fatalf("historical endpoint label = %+v / %q", endpoint, topologyConnectionMeta(disconnected, endpoint))
	}
	disconnected.AddressDetails = disconnected.AddressDetails[:1]
	if endpoint := topologyPeerEndpoint(disconnected); endpoint.address != "Unknown" {
		t.Fatalf("unverified loopback became primary endpoint: %+v", endpoint)
	}
}

func TestTopologyLabelContainsOnlyNumberAndIP(t *testing.T) {
	id := testPeerID(t)
	info := node.PeerSummary{PeerID: id, Connected: true, ConnectionType: "Direct", DirectConnections: 1, RTT: 127 * time.Millisecond, ActiveConnections: []node.PeerConnectionSummary{{ConnectionType: "Direct", Transport: "QUIC", RemoteAddress: "/ip4/203.0.113.7/udp/4001/quic-v1/p2p/" + id.String()}}}
	lines := topologyNodeLabelLines(topologyNode{id: id, number: 1, state: "direct"}, info, "abcdef7", 20)
	if len(lines) != 2 || lines[0] != "#01" || lines[1] != "203.0.113.7" {
		t.Fatalf("peer label = %#v, want only participant number and IP", lines)
	}
	for _, line := range topologyNodeLabelLines(topologyNode{id: id, number: 1}, info, "abcdef7", 20) {
		if lipgloss.Width(line) > 20 {
			t.Fatalf("label exceeds its terminal-cell width: %q", line)
		}
	}
}

func TestTopologyConnectionKindUsesConnectionFacts(t *testing.T) {
	if got := topologyConnectionKind(node.PeerSummary{Connected: true}, "known"); got != "known" {
		t.Fatalf("connection kind inferred from Connected alone = %q, want known", got)
	}
	if got := topologyConnectionKind(node.PeerSummary{Connected: true, DirectConnections: 1}, "direct"); got != "Direct" {
		t.Fatalf("direct connection kind = %q, want Direct", got)
	}
	if got := topologyConnectionKind(node.PeerSummary{Connected: true, DirectConnections: 1, RelayedConnections: 1}, "mixed"); got != "Direct + Relay" {
		t.Fatalf("mixed connection kind = %q, want Direct + Relay", got)
	}
}

func TestTopologyThreeParticipantGraphShowsCompactConnectionLabels(t *testing.T) {
	localID, firstID, secondID := testPeerID(t), testPeerID(t), testPeerID(t)
	core := testCore(localID,
		node.PeerSummary{PeerID: firstID, Connected: true, ConnectionType: "Direct", DirectConnections: 1, RTT: 163 * time.Millisecond, ActiveConnections: []node.PeerConnectionSummary{{ConnectionType: "Direct", Transport: "QUIC", RemoteAddress: "/ip4/72.56.124.34/udp/4001/quic-v1/p2p/" + firstID.String()}}},
		node.PeerSummary{PeerID: secondID, Connected: true, ConnectionType: "Direct", DirectConnections: 1, RTT: 91 * time.Millisecond, ActiveConnections: []node.PeerConnectionSummary{{ConnectionType: "Direct", Transport: "TCP", RemoteAddress: "/ip6/2001:db8::34/tcp/4002/p2p/" + secondID.String()}}},
	)
	m := newModel(context.Background(), core, "0.5.11.10.1")
	m.setTab(tabTopology)
	m.selectedTopology = firstID
	resizeTopologyModel(&m, 120, 30)
	m.topologyAnimations = false
	graph := ansiEscapePattern.ReplaceAllString(strings.Join(m.renderTopology(120), "\n"), "")
	for _, want := range []string{"YOU", fmt.Sprintf("#%02d", m.peerNums[firstID]), "72.56.124.34", fmt.Sprintf("#%02d", m.peerNums[secondID]), "2001:db8::34", "Direct · QUIC"} {
		if !strings.Contains(graph, want) {
			t.Errorf("three-participant graph is missing %q:\n%s", want, graph)
		}
	}
	if strings.Contains(graph, "IP unavailable") || strings.Contains(graph, "External") || strings.Contains(graph, "DIRECT") {
		t.Fatalf("topology included unavailable or mislabeled IP/connection text:\n%s", graph)
	}
}

func TestTopologyIPv4LabelUsesWidthAvailableBetweenNodes(t *testing.T) {
	localID, remoteID := testPeerID(t), testPeerID(t)
	m := newModel(context.Background(), testCore(localID), "0.5.11.10.2")
	positions := map[peer.ID]topologyPoint{
		localID:  {x: 40, y: 5},
		remoteID: {x: 80, y: 5},
	}
	width := topologyLabelWidth(positions[remoteID], positions, remoteID, 120)
	info := node.PeerSummary{PeerID: remoteID, Connected: true, DirectConnections: 1, ActiveConnections: []node.PeerConnectionSummary{{
		ConnectionType: "Direct", Transport: "TCP", RemoteAddress: "/ip4/255.255.255.255/tcp/65535/p2p/" + remoteID.String(),
	}}}
	label := m.topologyNodeLabel(topologyNode{id: remoteID, number: 1, info: info, state: "direct"}, "1234567", width)
	if width < len("255.255.255.255") || len(label) < 2 || label[1] != "255.255.255.255" {
		t.Fatalf("available label width %d truncated IPv4 address: %q", width, label[1])
	}

	positions[remoteID] = topologyPoint{x: 58, y: 5}
	narrow := topologyLabelWidth(positions[remoteID], positions, remoteID, 120)
	if narrow >= width {
		t.Fatalf("label width did not adapt to node spacing: wide=%d narrow=%d", width, narrow)
	}
}

func TestTopologyHistoryStartsOffAndActivePeersArePrioritized(t *testing.T) {
	localID := testPeerID(t)
	core := testCore(localID)
	active := make([]peer.ID, 0, topologyMaxVisible+2)
	for i := 0; i < topologyMaxVisible+2; i++ {
		id := testPeerID(t)
		active = append(active, id)
		kind := "Direct"
		if i%2 == 1 {
			kind = "Relayed"
		}
		peerSummary := node.PeerSummary{PeerID: id, Connected: true, ConnectionType: kind}
		if kind == "Direct" {
			peerSummary.DirectConnections = 1
		} else {
			peerSummary.RelayedConnections = 1
		}
		core.snapshot.KnownPeers = append(core.snapshot.KnownPeers, peerSummary)
	}
	historyIDs := []peer.ID{testPeerID(t), testPeerID(t), testPeerID(t)}
	for index, id := range historyIDs {
		core.snapshot.KnownPeers = append(core.snapshot.KnownPeers, node.PeerSummary{PeerID: id})
		core.snapshot.PeerRecords = append(core.snapshot.PeerRecords, node.PeerRecord{PeerID: id.String(), Confidence: "historical"})
		if index == len(historyIDs)-1 {
			core.snapshot.KnownPeers[len(core.snapshot.KnownPeers)-1].Recovery.CurrentStrategy = "relay"
		}
	}

	m := newModel(context.Background(), core, "0.5.11.10.2")
	m.setTab(tabTopology)
	if m.topologyShowHistory {
		t.Fatal("History should start off")
	}
	ids := m.topologyPeerIDs()
	if len(ids) != len(active) || !slices.Equal(ids, active) {
		t.Fatalf("default graph peers = %v, want active peers only %v", ids, active)
	}
	if got := m.topologyHiddenInactiveCount(); got != len(historyIDs) {
		t.Fatalf("hidden inactive count = %d, want %d", got, len(historyIDs))
	}
	_, visible := m.topologyVisiblePeerPage(ids)
	wantVisible := topologyPageCapacity(m.width, m.height)
	if len(visible) != wantVisible || !slices.Equal(visible, active[:wantVisible]) {
		t.Fatalf("visible first page = %v, active priority lost: %v", visible, active)
	}
	stableNumber := m.peerNums[historyIDs[0]]
	if stableNumber == 0 || len(m.peerIDs) != len(active)+len(historyIDs) {
		t.Fatal("hiding History altered the known participant registry")
	}

	sendKey(&m, press('h', "h"))
	if !m.topologyShowHistory || m.topologyHiddenInactiveCount() != 0 {
		t.Fatal("H did not enable history")
	}
	allIDs := m.topologyPeerIDs()
	if len(allIDs) != len(active)+len(historyIDs) || !slices.Equal(allIDs[:len(active)], active) || m.peerNums[historyIDs[0]] != stableNumber {
		t.Fatalf("History toggle changed registry or active priority: %v", allIDs)
	}
	sendKey(&m, press('h', "h"))
	if m.topologyShowHistory || slices.Contains(m.topologyPeerIDs(), historyIDs[0]) {
		t.Fatal("H did not hide inactive participants again")
	}
}

func TestTopologyDisconnectFadesThenHidesWithoutRemovingPeer(t *testing.T) {
	localID, remoteID := testPeerID(t), testPeerID(t)
	core := testCore(localID, node.PeerSummary{PeerID: remoteID, Connected: true, DirectConnections: 1})
	m := newModel(context.Background(), core, "0.5.11.10.2")
	resizeTopologyModel(&m, 120, 30)
	m.updateTopologyLayout(time.Now())
	core.snapshot.KnownPeers[0] = node.PeerSummary{PeerID: remoteID}
	m.refresh()
	if !slices.Contains(m.topologyPeerIDs(), remoteID) || m.topologyHiddenInactiveCount() != 0 {
		t.Fatal("disconnected participant did not remain visible during the fade-out")
	}
	nodes := topologyGraphNodes(&m, []peer.ID{remoteID}, time.Now())
	edges := m.topologyEdges(nodes)
	if len(edges) != 1 || !edges[0].fading || edges[0].kind != "direct" {
		t.Fatalf("disconnect transition edge = %+v, want fading Direct line", edges)
	}
	started := m.topologyTransitions[remoteID].started
	_, initialFade := m.topologyEdgeAppearance(edges[0], started.Add(450*time.Millisecond))
	if initialFade < 0.4 || initialFade > 0.6 {
		t.Fatalf("mid-transition line fade progress = %f, want about 0.5", initialFade)
	}
	if !m.topologyNeedsAnimation(started.Add(100 * time.Millisecond)) {
		t.Fatal("visible disconnect fade did not keep the topology animation active")
	}
	m.topologyTransitions[remoteID] = topologyTransition{from: "direct", to: "known", started: started.Add(-time.Second)}
	if slices.Contains(m.topologyPeerIDs(), remoteID) || m.topologyHiddenInactiveCount() != 1 {
		t.Fatal("completed disconnect animation left the participant visible on the default graph")
	}
	m.topologyShowHistory = true
	if !slices.Contains(m.topologyPeerIDs(), remoteID) {
		t.Fatal("History did not preserve the disconnected participant")
	}
	m.topologyShowHistory = false
	if !slices.Contains(m.peerIDs, remoteID) || m.peers[remoteID].PeerID != remoteID {
		t.Fatal("hiding the peer altered the local peer registry or session identity")
	}
}

func TestTopologyBrailleIndicatorsMoveAcrossFramesWithStaticSnapshot(t *testing.T) {
	t.Setenv("PRNL_TUI_ASCII", "0")
	t.Setenv("TERM", "xterm-256color")
	localID, remoteID := testPeerID(t), testPeerID(t)
	core := testCore(localID, node.PeerSummary{PeerID: remoteID, Connected: true, DirectConnections: 1, ConnectionType: "Direct"})
	m := newModel(context.Background(), core, "0.5.11.10.2")
	m.setTab(tabTopology)
	resizeTopologyModel(&m, 120, 30)
	m.topologyEpoch = time.Now()
	m.updateTopologyLayout(m.topologyEpoch)
	firstAt := m.topologyEpoch
	secondAt := firstAt.Add(250 * time.Millisecond)
	first := ansiEscapePattern.ReplaceAllString(strings.Join(m.renderTopologyAt(120, firstAt), "\n"), "")
	second := ansiEscapePattern.ReplaceAllString(strings.Join(m.renderTopologyAt(120, secondAt), "\n"), "")
	firstMarkers := topologyIndicatorPositions(first)
	secondMarkers := topologyIndicatorPositions(second)
	if len(firstMarkers) < 1 || len(secondMarkers) < 1 {
		t.Fatalf("moving indicator counts = %v and %v", firstMarkers, secondMarkers)
	}
	if slices.Equal(firstMarkers, secondMarkers) || first == second {
		t.Fatalf("Braille indicator did not change rendered positions over time: %v -> %v", firstMarkers, secondMarkers)
	}
	if !core.snapshot.KnownPeers[0].Connected || !m.peers[remoteID].Connected {
		t.Fatal("frame rendering changed the static network Snapshot")
	}
}

func TestTopologyLongEdgesHaveMultipleEvenlySpacedMarkers(t *testing.T) {
	epoch := time.Unix(1_800_000_000, 0)
	from, to := topologyPoint{x: 5, y: 10}, topologyPoint{x: 95, y: 10}
	canvas := newTopologyCanvas(100, 20, false)
	canvas.animate = true
	canvas.drawEdgeWithStyle(from, to, "direct", topologyGreenHex, 0, epoch, epoch)
	if len(canvas.indicators) != 3 {
		t.Fatalf("long edge produced %d markers, want 3", len(canvas.indicators))
	}
	positions := make([]int, len(canvas.indicators))
	for i, indicator := range canvas.indicators {
		positions[i] = indicator.point.x
	}
	slices.Sort(positions)
	firstGap := positions[1] - positions[0]
	secondGap := positions[2] - positions[1]
	if firstGap <= 0 || secondGap <= 0 || absInt(firstGap-secondGap) > 1 {
		t.Fatalf("long-edge markers are not evenly spaced: %v", positions)
	}

	later := newTopologyCanvas(100, 20, false)
	later.animate = true
	later.drawEdgeWithStyle(from, to, "direct", topologyGreenHex, 0, epoch.Add(250*time.Millisecond), epoch)
	laterPositions := make([]int, len(later.indicators))
	for i, indicator := range later.indicators {
		laterPositions[i] = indicator.point.x
	}
	slices.Sort(laterPositions)
	if slices.Equal(positions, laterPositions) {
		t.Fatalf("time-based long-edge markers did not move: %v", positions)
	}
}

func topologyIndicatorPositions(view string) []topologyPoint {
	var positions []topologyPoint
	for y, line := range strings.Split(view, "\n") {
		for x, glyph := range []rune(line) {
			if glyph == '•' {
				positions = append(positions, topologyPoint{x: x, y: y})
			}
		}
	}
	return positions
}

func TestTopologyLocalLabelRequiresConfirmedPublicAddress(t *testing.T) {
	snapshot := node.Snapshot{AdvertisedAddresses: []node.AddressReachability{
		{Address: "/ip4/192.168.1.7/tcp/4001", Status: "unknown"},
		{Address: "/ip4/8.8.8.8/udp/4002/quic-v1", Status: "public"},
	}}
	if got := topologyLocalAddress(snapshot); got != "External 8.8.8.8" {
		t.Fatalf("confirmed local address label = %q", got)
	}
	snapshot.AdvertisedAddresses[1].Status = "observed · unconfirmed"
	if got := topologyLocalAddress(snapshot); got != "External IP unknown" {
		t.Fatalf("unconfirmed observation was promoted: %q", got)
	}
}

func TestTopologyLocalNodeShowsOnlyKnownLocalIP(t *testing.T) {
	addresses := []string{"/ip4/0.0.0.0/tcp/4001", "/ip4/192.168.50.7/tcp/4002"}
	localIP := topologyListenerIP(addresses)
	if localIP != "192.168.50.7" {
		t.Fatalf("local listener IP = %q, want 192.168.50.7", localIP)
	}
	lines := topologyNodeLabelLinesForMode(topologyNode{local: true, localIP: localIP}, node.PeerSummary{}, "", 20, false)
	if len(lines) != 2 || lines[0] != "YOU" || lines[1] != "192.168.50.7" {
		t.Fatalf("local topology label = %#v, want YOU and an unlabeled local IP", lines)
	}
	unknown := topologyNodeLabelLinesForMode(topologyNode{local: true}, node.PeerSummary{}, "", 20, false)
	if len(unknown) != 1 || unknown[0] != "YOU" {
		t.Fatalf("unknown local IP should be omitted, got %#v", unknown)
	}
}

func TestTopologyCopiesConnectLinkAndCOpensManualLinkInputOnYOU(t *testing.T) {
	localID := testPeerID(t)
	address := "/ip4/8.8.4.4/udp/4102/quic-v1/p2p/" + localID.String()
	core := testCore(localID)
	core.snapshot.AdvertisedAddresses = []node.AddressReachability{{Address: address, Status: "public"}}
	m := newModel(context.Background(), core, "0.5.11.10.1")
	m.setTab(tabTopology)
	clipboard := &fakeClipboard{}
	m.clipboard = clipboard
	cmd := sendKey(&m, press('y', "y"))
	if cmd != nil || !m.showClipboardActions {
		t.Fatal("Y did not open local Connect Link actions")
	}
	cmd = sendKey(&m, press('c', "c"))
	if cmd == nil {
		t.Fatal("Copy action did not start copying a local Connect Link")
	}
	result, ok := cmd().(clipboardCopyResultMsg)
	if !ok || result.err != nil {
		t.Fatalf("copy result = %#v", result)
	}
	target, err := config.ParseConnectURI(clipboard.value)
	if err != nil || target.PeerID != localID || !slices.Contains(target.Addresses, address) {
		t.Fatalf("copied local link = %#v, %v", target, err)
	}

	sendKey(&m, press('c', "c"))
	if !m.commandMode || m.input.String() != "connect " {
		t.Fatalf("C on YOU did not open invitation input: commandMode=%t input=%q", m.commandMode, m.input.String())
	}
}

func TestTopologyYOffersManualPublicInvitationAndKeepsItUnverified(t *testing.T) {
	localID := testPeerID(t)
	core := testCore(localID)
	m := newModel(context.Background(), core, "0.5.11.10.2")
	m.setTab(tabTopology)
	clipboard := &fakeClipboard{}
	m.clipboard = clipboard
	sendKey(&m, press('y', "y"))
	if !m.commandMode || m.input.String() != "invite " {
		t.Fatalf("Y without a confirmed endpoint did not offer manual invitation input: mode=%t input=%q", m.commandMode, m.input.String())
	}
	m.input.Set("invite 8.8.8.8 4001 4002")
	_, cmd := m.handleKey(press(tea.KeyEnter, ""))
	if m.commandMode || cmd == nil {
		t.Fatal("manual invitation command did not finish or start clipboard copy")
	}
	result, ok := cmd().(clipboardCopyResultMsg)
	if !ok || result.err != nil {
		t.Fatalf("manual invitation clipboard result = %#v", result)
	}
	updated, _ := m.Update(result)
	m = updated.(model)
	parsed, err := config.ParseConnectURI(clipboard.value)
	if err != nil || parsed.PeerID != localID || len(parsed.Addresses) != 2 {
		t.Fatalf("copied manual invitation = %#v, %v", parsed, err)
	}
	if len(core.snapshot.AdvertisedAddresses) != 0 {
		t.Fatal("manual endpoint hints were incorrectly promoted into local reachability Snapshot")
	}
	output := strings.Join(m.output, "\n")
	if !strings.Contains(output, "Unverified") || !strings.Contains(output, "Connect Link copied") || m.lastInvitationToken != clipboard.value || strings.Contains(output, clipboard.value) {
		t.Fatal("manual invitation was not marked Unverified, retained for explicit review, or kept out of automatic output")
	}
	m.input.Set("invite show latest")
	if cmd := m.submit(); cmd != nil {
		t.Fatal("explicit invitation display unexpectedly started an async operation")
	}
	if !m.showInvitationToken || strings.Join(m.invitationTokenChunks(60), "") != clipboard.value {
		t.Fatal("explicit invitation view did not expose the complete wrapped Connect Link")
	}
}

func TestTopologyLabelsMaskEdgesAndCanvasBounds(t *testing.T) {
	canvas := newTopologyCanvas(20, 9, false)
	canvas.drawEdge(topologyPoint{x: 1, y: 5}, topologyPoint{x: 18, y: 5}, "direct", time.Now(), time.Now())
	canvas.drawLabel(topologyPoint{x: 10, y: 2}, []string{"PEER", "8.8.8.8"}, 12, topologyAccentHex)
	for y := 6; y < 9; y++ {
		for x := 4; x < 16; x++ {
			if canvas.cells[y][x].dots != 0 {
				t.Fatalf("edge dots remained visible under label at %d,%d", x, y)
			}
		}
	}
	for _, line := range canvas.render() {
		if lipgloss.Width(line) > canvas.width {
			t.Fatalf("canvas row exceeds width: %q", line)
		}
	}
}

func TestTopologyBrailleCanvasDrawsDirectEdges(t *testing.T) {
	canvas := newTopologyCanvas(20, 8, false)
	now := time.Now()
	canvas.drawEdge(topologyPoint{x: 2, y: 3}, topologyPoint{x: 17, y: 4}, "direct", now, now)
	view := strings.Join(canvas.render(), "\n")
	var hasBraille bool
	for _, glyph := range view {
		if glyph > 0x2800 && glyph <= 0x28FF {
			hasBraille = true
			break
		}
	}
	if !hasBraille {
		t.Fatalf("Braille canvas did not draw any direct edge pixels:\n%s", view)
	}
}

func TestTopologyUnicodeNodesAndRelayEdgesKeepDottedStyle(t *testing.T) {
	nodeCanvas := newTopologyCanvas(40, 15, false)
	nodeCanvas.nodeRadius = 6.5
	nodeCanvas.selectedNodeRadius = 8.5
	nodeCanvas.drawNode(topologyPoint{x: 20, y: 7}, topologyNode{id: testPeerID(t), state: "direct"}, topologyGreenHex)
	nodeView := strings.Join(nodeCanvas.render(), "\n")
	var braille int
	for _, glyph := range nodeView {
		if glyph >= 0x2800 && glyph <= 0x28FF {
			braille++
		}
	}
	if !strings.Contains(nodeView, "●") || braille < 6 {
		t.Fatalf("Unicode node did not render a dotted circle around its center marker (%d Braille cells):\n%s", braille, nodeView)
	}

	now := time.Now()
	var brailleCounts []int
	for _, kind := range []string{"direct", "relay"} {
		canvas := newTopologyCanvas(60, 10, false)
		canvas.animate = false
		canvas.drawEdge(topologyPoint{x: 5, y: 5}, topologyPoint{x: 54, y: 5}, kind, now, now)
		view := strings.Join(canvas.render(), "\n")
		count := 0
		for _, glyph := range view {
			if glyph >= 0x2800 && glyph <= 0x28FF {
				count++
			}
		}
		brailleCounts = append(brailleCounts, count)
	}
	if brailleCounts[0] == 0 || brailleCounts[0] != brailleCounts[1] {
		t.Fatalf("direct and Relay dotted paths should be equally dense, got Braille cell counts %v", brailleCounts)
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
