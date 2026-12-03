package tui

import (
	"fmt"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/pornaul/pornaul/internal/node"
)

func TestTopologyRoutedEdgeAvoidsLabelBoxesAndClipsToNodeCircles(t *testing.T) {
	leftID, rightID := testPeerID(t), testPeerID(t)
	nodes := []topologyNode{{id: leftID}, {id: rightID}}
	positions := map[peer.ID]topologyPoint{
		leftID:  {x: 5, y: 9},
		rightID: {x: 74, y: 9},
	}
	label := topologyLabelBox{x: 29, y: 5, width: 22, lines: []string{"#01", "IP 203.0.113.1", "DIRECT", "RTT"}}
	labels := map[peer.ID]topologyLabelBox{testPeerID(t): label}
	const width, height = 80, 18
	const radius = 6.0
	path := topologyRoutedEdgePoints(width, height, topologyEdge{from: leftID, to: rightID}, nodes, positions, labels, false, radius, radius+2)
	if len(path) < 2 {
		t.Fatal("route planner did not return a path")
	}
	for _, point := range path {
		cellX, cellY := point.x/2, point.y/4
		if cellX >= label.x && cellX < label.x+label.width && cellY >= label.y && cellY < label.y+len(label.lines) {
			t.Fatalf("route crosses label at canvas cell (%d,%d)", cellX, cellY)
		}
	}
	for _, endpoint := range []struct {
		point  topologyPoint
		center topologyPoint
	}{
		{point: path[0], center: positions[leftID]},
		{point: path[len(path)-1], center: positions[rightID]},
	} {
		centerX, centerY := endpoint.center.x*2+1, endpoint.center.y*4+2
		distance := math.Hypot(float64(endpoint.point.x-centerX), float64(endpoint.point.y-centerY))
		if distance < radius-1.5 || distance > radius+1.5 {
			t.Fatalf("edge endpoint is %0.2f canvas pixels from the circle boundary, want about %0.2f", distance, radius)
		}
	}
}

func TestTopologyNodeRadiiGrowWithAvailableSpace(t *testing.T) {
	ids := []peer.ID{testPeerID(t), testPeerID(t)}
	nodes := []topologyNode{{id: ids[0], local: true}, {id: ids[1]}}
	compact, compactSelected := topologyNodeRadii(80, 20, nodes, map[peer.ID]topologyPoint{
		ids[0]: {x: 10, y: 10}, ids[1]: {x: 70, y: 10},
	}, false)
	large, largeSelected := topologyNodeRadii(160, 28, nodes, map[peer.ID]topologyPoint{
		ids[0]: {x: 20, y: 14}, ids[1]: {x: 140, y: 14},
	}, false)
	if large <= compact {
		t.Fatalf("large terminal node radius = %0.1f, compact radius = %0.1f", large, compact)
	}
	if large > 8.5 || compactSelected != compact || largeSelected != large {
		t.Fatalf("node radii = compact %0.1f/%0.1f, large %0.1f/%0.1f; selected nodes should match and cap at 8.5", compact, compactSelected, large, largeSelected)
	}
}

func TestTopologyRoutedEdgesAvoidEveryVisibleLabel(t *testing.T) {
	for _, count := range []int{1, 4, 10} {
		t.Run(fmt.Sprintf("peers_%d", count), func(t *testing.T) {
			localID := testPeerID(t)
			core := testCore(localID)
			for index := 0; index < count; index++ {
				id := testPeerID(t)
				core.snapshot.KnownPeers = append(core.snapshot.KnownPeers, node.PeerSummary{
					PeerID: id, Connected: true, DirectConnections: 1, ConnectionType: "Direct",
					ActiveConnections: []node.PeerConnectionSummary{{ConnectionType: "Direct", Transport: "QUIC", RemoteAddress: fmt.Sprintf("/ip4/203.0.113.%d/udp/%d/quic-v1/p2p/%s", index+1, 4001+index, id)}},
				})
			}
			m := newModel(t.Context(), core, "0.5.14.2.3")
			m.setTab(tabTopology)
			m.topologyShowHistory = true
			m.width, m.height = 160, 50
			peerIDs := m.topologyPeerIDs()
			_, nodes, _, _ := m.topologyPageNodes(peerIDs, time.Now(), m.width-2)
			positions := topologyLayout(m.width-2, topologyGraphHeight(m.height), nodes, 0)
			for _, ascii := range []bool{false, true} {
				labels, fits := topologyLabelPlacements(m.width-2, topologyGraphHeight(m.height), nodes, positions, ascii, topologySuffixes(m.peerIDs))
				if !fits {
					t.Fatalf("labels do not fit the %v graph", ascii)
				}
				if ascii {
					for _, item := range nodes {
						marker := topologyNodeRectWithRadii(positions[item.id], item, true, 0, 0)
						marker[0]--
						marker[1]--
						marker[2]++
						marker[3]++
						label := labels[item.id]
						labelRect := [4]int{label.x, label.y, label.x + label.width, label.y + len(label.lines)}
						if topologyRectsOverlap(marker, labelRect) {
							t.Fatalf("ASCII label for %s touches its node marker: marker=%v label=%v", item.id, marker, labelRect)
						}
					}
				}
				nodeRadius, selectedRadius := topologyNodeRadii(m.width-2, topologyGraphHeight(m.height), nodes, positions, ascii)
				for _, edge := range m.topologyEdgesAt(nodes, time.Now()) {
					path := topologyRoutedEdgePoints(m.width-2, topologyGraphHeight(m.height), edge, nodes, positions, labels, ascii, nodeRadius, selectedRadius)
					if len(path) < 2 {
						t.Fatalf("route %s→%s missing in %v graph", edge.from, edge.to, ascii)
					}
					for _, point := range path {
						cellX, cellY := point.x, point.y
						if !ascii {
							cellX, cellY = point.x/2, point.y/4
						}
						for id, label := range labels {
							if cellX >= label.x && cellX < label.x+label.width && cellY >= label.y && cellY < label.y+len(label.lines) {
								t.Fatalf("route %s→%s crosses label for %s at (%d,%d), ascii=%t", edge.from, edge.to, id, cellX, cellY, ascii)
							}
						}
					}
				}
			}
		})
	}
}

func TestTopologyActiveRoutesRemainVisibleAcrossResizeSizes(t *testing.T) {
	localID := testPeerID(t)
	core := testCore(localID)
	for index := 0; index < 6; index++ {
		id := testPeerID(t)
		core.snapshot.KnownPeers = append(core.snapshot.KnownPeers, node.PeerSummary{
			PeerID: id, Connected: true, DirectConnections: 1, ConnectionType: "Direct",
			ActiveConnections: []node.PeerConnectionSummary{{ConnectionType: "Direct", Transport: "QUIC", RemoteAddress: fmt.Sprintf("/ip4/203.0.113.%d/udp/%d/quic-v1/p2p/%s", index+1, 4200+index, id)}},
		})
	}
	m := newModel(t.Context(), core, "0.5.14.2.3")
	m.setTab(tabTopology)
	m.topologyShowHistory = true
	m.topologyAnimations = false

	for _, size := range [][2]int{{70, 22}, {96, 30}, {160, 50}} {
		m.width, m.height = size[0], size[1]
		t.Run(fmt.Sprintf("%dx%d", size[0], size[1]), func(t *testing.T) {
			width := m.width - 2
			height := topologyGraphHeight(m.height)
			peerIDs := m.topologyPeerIDs()
			_, nodes, _, _ := m.topologyPageNodes(peerIDs, time.Now(), width)
			positions := topologyLayout(width, height, nodes, 0)
			for _, ascii := range []bool{false, true} {
				labels, fits := topologyLabelPlacements(width, height, nodes, positions, ascii, topologySuffixes(m.peerIDs))
				if !fits {
					continue // The renderer uses its compact path view at this size.
				}
				nodeRadius, selectedRadius := topologyNodeRadii(width, height, nodes, positions, ascii)
				for _, edge := range m.topologyEdgesAt(nodes, time.Now()) {
					if edge.kind != "direct" && edge.kind != "relay" && edge.kind != "mixed" {
						continue
					}
					path := topologyRoutedEdgePoints(width, height, edge, nodes, positions, labels, ascii, nodeRadius, selectedRadius)
					if len(path) < 3 {
						t.Fatalf("active %s path collapsed at %dx%d (ascii=%t)", edge.kind, m.width, m.height, ascii)
					}
				}
			}
		})
	}
}

func TestTopologyAsciiPaginationKeepsCompleteEndpointLabels(t *testing.T) {
	t.Setenv("PRNL_TUI_ASCII", "1")
	localID := testPeerID(t)
	peers := make([]node.PeerSummary, 100)
	for index := range peers {
		id := testPeerID(t)
		peers[index] = node.PeerSummary{
			PeerID: id, Connected: true, DirectConnections: 1, ConnectionType: "Direct",
			ActiveConnections: []node.PeerConnectionSummary{{
				ConnectionType: "Direct", Transport: "QUIC",
				RemoteAddress: fmt.Sprintf("/ip4/203.0.113.%d/udp/%d/quic-v1", index+1, 42000+index),
			}},
		}
	}
	m := newModel(t.Context(), testCore(localID, peers...), "0.5.14.2.3")
	m.width, m.height = 160, 50
	m.topologyAnimations = false

	for _, pageStart := range []int{0, 8} {
		if pageStart == 0 {
			m.selectedTopology = localID
		} else {
			m.selectedTopology = peers[pageStart].PeerID
		}
		lines := m.renderTopologyAt(m.width-2, time.Now())
		plain := ansiEscapePattern.ReplaceAllString(strings.Join(lines, "\n"), "")
		compact := strings.NewReplacer("\n", "", " ", "").Replace(plain)
		for index := pageStart + 1; index <= pageStart+8; index++ {
			want := fmt.Sprintf("203.0.113.%d", index)
			if !strings.Contains(compact, want) {
				t.Errorf("page starting at peer %d lost endpoint label %q:\n%s", pageStart+1, want, plain)
			}
		}
	}
}
