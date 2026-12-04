package tui

import (
	"fmt"
	"math"
	"os"
	"runtime"
	"slices"
	"sort"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/multiformats/go-multiaddr"
	"github.com/pornaul/pornaul/internal/node"
)

const (
	topologyTickInterval = 85 * time.Millisecond
	topologyMaxVisible   = 8
	topologyMoveDuration = 350 * time.Millisecond
	topologyAccentHex    = "#54D6C5"
	topologyBlueHex      = "#82B7FF"
	topologyMutedHex     = "#8796A8"
	topologyGreenHex     = "#72D6A0"
	topologyAmberHex     = "#F0BD73"
)

type topologyTickMsg struct{}

type topologyTransition struct {
	from    string
	to      string
	started time.Time
}

type topologyNode struct {
	id          peer.ID
	relayPeer   peer.ID
	local       bool
	localIP     string
	number      int
	relayNumber int
	info        node.PeerSummary
	record      node.PeerRecord
	state       string
	selected    bool
	relayPath   bool
	pulse       float64
}

type topologyEdge struct {
	from            peer.ID
	to              peer.ID
	kind            string
	transitionFrom  string
	transitionStart time.Time
	fading          bool
	selectedPath    bool
}

type topologyPoint struct {
	x int
	y int
}

type topologyLabelBox struct {
	x, y, width int
	lines       []string
	selected    bool
}

type topologyCell struct {
	glyph rune
	tone  string
	dots  uint8
	bold  bool
}

type topologyCanvas struct {
	width              int
	height             int
	cells              [][]topologyCell
	blocked            [][]bool
	indicators         []topologyIndicator
	ascii              bool
	compactASCII       bool
	smallNodes         bool
	animate            bool
	nodeRadius         float64
	selectedNodeRadius float64
}

type topologyIndicator struct {
	point topologyPoint
	glyph rune
	tone  string
}

type topologyPositionTransition struct {
	from    topologyPoint
	to      topologyPoint
	started time.Time
}

func (m *model) topologyTickCmd() tea.Cmd {
	if m.topologyTickPending || !m.topologyAnimations || m.topologyPaused || m.activeTab != tabTopology || !m.topologyNeedsAnimation(time.Now()) {
		return nil
	}
	m.topologyTickPending = true
	return tea.Tick(topologyTickInterval, func(time.Time) tea.Msg { return topologyTickMsg{} })
}

func (m *model) topologyNeedsAnimation(now time.Time) bool {
	peerIDs := m.topologyPeerIDs()
	_, visible := m.topologyVisiblePeerPage(peerIDs)
	if m.selectedTopology == m.status.PeerID {
		visible = peerIDs[:min(len(peerIDs), topologyPageCapacity(m.width, m.height))]
	}
	visibleSet := make(map[peer.ID]struct{}, len(visible))
	for _, id := range visible {
		visibleSet[id] = struct{}{}
		info := m.peers[id]
		if topologyPeerHasActiveConnection(info) || (m.topologyShowHistory && info.Recovery.CurrentStrategy != "") {
			return true
		}
	}
	for id, transition := range m.topologyTransitions {
		if _, ok := visibleSet[id]; ok && now.Sub(transition.started) < 900*time.Millisecond {
			return true
		}
	}
	for id, transition := range m.topologyPositionTransitions {
		if (id == m.status.PeerID || slices.Contains(visible, id)) && now.Sub(transition.started) < topologyMoveDuration {
			return true
		}
	}
	return false
}

func (m model) topologyVisualTime(now time.Time) time.Time {
	if m.topologyPaused && !m.topologyPauseStarted.IsZero() && now.After(m.topologyPauseStarted) {
		return m.topologyPauseStarted
	}
	return now
}

func (m *model) observeTopologyChanges() {
	current := make(map[peer.ID]string, len(m.peers))
	for id, info := range m.peers {
		current[id] = topologyPeerState(info, m.peerRecords[id])
	}
	if !m.topologyInitialized {
		m.topologyStates = current
		m.topologyInitialized = true
		return
	}
	now := m.topologyVisualTime(time.Now())
	for id, state := range current {
		previous, exists := m.topologyStates[id]
		if !exists {
			if state == "direct" || state == "relay" || state == "mixed" {
				previous = "known"
			} else {
				continue
			}
		}
		if previous != state {
			m.topologyTransitions[id] = topologyTransition{from: previous, to: state, started: now}
		}
	}
	m.topologyStates = current
	for len(m.topologyTransitions) > 64 {
		oldestID := peer.ID("")
		var oldest time.Time
		for id, transition := range m.topologyTransitions {
			if oldestID == "" || transition.started.Before(oldest) {
				oldestID, oldest = id, transition.started
			}
		}
		delete(m.topologyTransitions, oldestID)
	}
}

func (m *model) pruneTopologyTransitions(now time.Time) {
	for id, transition := range m.topologyTransitions {
		if now.Sub(transition.started) >= 900*time.Millisecond {
			delete(m.topologyTransitions, id)
		}
	}
}

func topologyPeerState(info node.PeerSummary, record node.PeerRecord) string {
	if topologyPeerHasActiveConnection(info) {
		if info.DirectConnections > 0 && info.RelayedConnections > 0 {
			return "mixed"
		}
		if info.RelayedConnections > 0 || strings.EqualFold(info.ConnectionType, "relayed") {
			return "relay"
		}
		return "direct"
	}
	if info.Recovery.CurrentStrategy != "" {
		return "connecting"
	}
	if record.Confidence == "historical" {
		return "historical"
	}
	if record.Confidence == "indirect" {
		return "indirect"
	}
	return "known"
}

func topologyPeerHasActiveConnection(info node.PeerSummary) bool {
	if !info.Connected {
		return false
	}
	if info.DirectConnections > 0 || info.RelayedConnections > 0 || strings.EqualFold(info.ConnectionType, "direct") || strings.EqualFold(info.ConnectionType, "relayed") {
		return true
	}
	for _, connection := range info.ActiveConnections {
		if strings.EqualFold(connection.ConnectionType, "direct") || strings.EqualFold(connection.ConnectionType, "relayed") {
			return true
		}
	}
	return false
}

func topologyWasActive(state string) bool {
	return state == "direct" || state == "relay" || state == "mixed"
}

func (m *model) topologyDisconnectFading(id peer.ID, now time.Time) bool {
	transition, ok := m.topologyTransitions[id]
	return ok && topologyWasActive(transition.from) && !topologyWasActive(transition.to) && now.Sub(transition.started) < 900*time.Millisecond
}

func (m *model) topologyPeerIDs() []peer.ID {
	active := make([]peer.ID, 0, len(m.peerIDs))
	fading := make([]peer.ID, 0, len(m.peerIDs))
	history := make([]peer.ID, 0, len(m.peerIDs))
	now := m.topologyVisualTime(time.Now())
	for _, id := range m.peerIDs {
		info := m.peers[id]
		switch {
		case topologyPeerHasActiveConnection(info):
			active = append(active, id)
		case m.topologyDisconnectFading(id, now):
			fading = append(fading, id)
		case m.topologyShowHistory:
			history = append(history, id)
		default:
			continue
		}
	}
	ids := make([]peer.ID, 0, len(active)+len(fading)+len(history))
	ids = append(ids, active...)
	ids = append(ids, fading...)
	ids = append(ids, history...)
	return ids
}

func (m *model) topologyHiddenInactiveCount() int {
	if m.topologyShowHistory {
		return 0
	}
	hidden := 0
	now := m.topologyVisualTime(time.Now())
	for _, id := range m.peerIDs {
		info := m.peers[id]
		if topologyPeerHasActiveConnection(info) || m.topologyDisconnectFading(id, now) {
			continue
		}
		hidden++
	}
	return hidden
}

func (m *model) ensureTopologySelection() {
	if m.status.PeerID == "" {
		return
	}
	if m.selectedTopology == "" {
		m.selectedTopology = m.status.PeerID
	}
	if m.selectedTopology == m.status.PeerID {
		return
	}
	if !slices.Contains(m.topologyPeerIDs(), m.selectedTopology) {
		m.selectedTopology = m.status.PeerID
		m.topologyDetails = false
	}
}

func (m *model) topologyActionPeer() peer.ID {
	if m.selectedTopology == "" || m.selectedTopology == m.status.PeerID {
		return ""
	}
	return m.selectedTopology
}

func (m *model) moveTopologySelection(delta int) {
	ids := append([]peer.ID{m.status.PeerID}, m.topologyPeerIDs()...)
	if len(ids) == 0 {
		return
	}
	index := slices.Index(ids, m.selectedTopology)
	if index < 0 {
		index = 0
	}
	m.selectedTopology = ids[clamp(index+delta, 0, len(ids)-1)]
	if m.topologyDetails {
		m.topologyDetails = false
	}
	m.updateTopologyLayout(time.Now())
}

func topologyGraphNodes(m *model, visibleIDs []peer.ID, now time.Time) []topologyNode {
	nodes := make([]topologyNode, 0, len(visibleIDs)+1)
	nodes = append(nodes, topologyNode{id: m.status.PeerID, local: true, localIP: topologyListenerIP(m.status.ListeningAddresses), selected: m.selectedTopology == m.status.PeerID, state: "local"})
	for _, id := range visibleIDs {
		info, record := m.peers[id], m.peerRecords[id]
		relayPeer := m.topologyRelayForPeer(id)
		nodes = append(nodes, topologyNode{id: id, relayPeer: relayPeer, number: m.peerNums[id], relayNumber: m.peerNums[relayPeer], info: info, record: record, state: topologyPeerState(info, record), selected: m.selectedTopology == id, pulse: m.topologyPulse(id, now)})
	}
	return nodes
}

func (m *model) topologyPulse(id peer.ID, now time.Time) float64 {
	transition, ok := m.topologyTransitions[id]
	if !ok || topologyWasActive(transition.from) || !topologyWasActive(transition.to) {
		return 0
	}
	progress := float64(now.Sub(transition.started)) / float64(900*time.Millisecond)
	if progress < 0 || progress >= 1 {
		return 0
	}
	return 1 - progress
}

func (m *model) topologyVisiblePeerPage(peerIDs []peer.ID) (int, []peer.ID) {
	pageSize := topologyPageCapacity(m.width, m.height)
	index := slices.Index(peerIDs, m.selectedTopology)
	if index < 0 {
		index = 0
	}
	start := (index / pageSize) * pageSize
	end := min(len(peerIDs), start+pageSize)
	return start, peerIDs[start:end]
}

func topologyPageCapacity(width, height int) int {
	if width <= 0 {
		width = 100
	}
	if height <= 0 {
		height = 30
	}
	switch {
	case width < 68 || height < 20:
		return 1
	case width < 94 || height < 25:
		return 2
	case width < 120 || height < 30:
		return 4
	case width < 150 || height < 38:
		return 6
	default:
		return topologyMaxVisible
	}
}

func (m *model) topologyPageNodes(peerIDs []peer.ID, now time.Time, width int) ([]peer.ID, []topologyNode, int, int) {
	capacity := topologyPageCapacity(width, m.height)
	if width <= 0 {
		width = 100
	}
	selectedIndex := slices.Index(peerIDs, m.selectedTopology)
	if selectedIndex < 0 {
		selectedIndex = 0
	}
	for size := capacity; size >= 1; size-- {
		start := (selectedIndex / size) * size
		if m.selectedTopology == m.status.PeerID {
			start = 0
		}
		end := min(len(peerIDs), start+size)
		visible := peerIDs[start:end]
		pageIDs := slices.Clone(visible)
		selected := m.topologyActionPeer()
		if selected != "" {
			if relay := m.topologyRelayForPeer(selected); relay != "" && relay != selected && relay != m.status.PeerID && topologyPeerHasDirectConnection(m.peers[relay]) && !slices.Contains(pageIDs, relay) {
				pageIDs = append(pageIDs, relay)
			}
		}
		nodes := topologyGraphNodes(m, pageIDs, now)
		if relay := m.topologyRelayForPeer(selected); relay != "" {
			for index := range nodes {
				if nodes[index].id == relay {
					nodes[index].relayPath = true
				}
			}
		}
		positions := topologyLayout(max(1, width), topologyGraphHeight(m.height), nodes, m.topologyZoom)
		if topologyLayoutFits(max(1, width), topologyGraphHeight(m.height), nodes, positions, topologyASCII(), topologySuffixes(m.peerIDs)) {
			return pageIDs, nodes, start, end
		}
	}
	start, visible := m.topologyVisiblePeerPage(peerIDs)
	pageIDs := slices.Clone(visible)
	nodes := topologyGraphNodes(m, pageIDs, now)
	return pageIDs, nodes, start, start + len(visible)
}

func (m *model) updateTopologyLayout(now time.Time) {
	now = m.topologyVisualTime(now)
	if m.status.PeerID == "" {
		return
	}
	peerIDs := m.topologyPeerIDs()
	graphWidth := max(1, m.width-2)
	_, nodes, _, _ := m.topologyPageNodes(peerIDs, now, graphWidth)
	graphHeight := topologyGraphHeight(m.height)
	targets := topologyLayout(graphWidth, graphHeight, nodes, m.topologyZoom)
	// Snapshot, selection, and resize changes use deterministic collision-checked
	// coordinates. Only connection indicators animate, so circles never sweep
	// through labels or other nodes while a new layout settles.
	m.topologyPositions = targets
	m.topologyPositionTransitions = make(map[peer.ID]topologyPositionTransition)
}

func (m model) topologyDisplayedPositions(now time.Time) map[peer.ID]topologyPoint {
	positions := make(map[peer.ID]topologyPoint, len(m.topologyPositions))
	for id, target := range m.topologyPositions {
		position := target
		if transition, ok := m.topologyPositionTransitions[id]; ok {
			progress := float64(now.Sub(transition.started)) / float64(topologyMoveDuration)
			if progress < 1 {
				position = topologyPoint{
					x: int(math.Round(float64(transition.from.x) + float64(transition.to.x-transition.from.x)*progress)),
					y: int(math.Round(float64(transition.from.y) + float64(transition.to.y-transition.from.y)*progress)),
				}
			}
		}
		positions[id] = position
	}
	return positions
}

func (m *model) pruneTopologyPositionTransitions(now time.Time) {
	for id, transition := range m.topologyPositionTransitions {
		if now.Sub(transition.started) >= topologyMoveDuration {
			delete(m.topologyPositionTransitions, id)
		}
	}
}

func topologyKeyText(key tea.Key) string {
	if key.Text != "" {
		return key.Text
	}
	if key.Code > 0 && key.Code < 128 {
		return string(rune(key.Code))
	}
	return ""
}

func (m model) renderTopology(width int) []string {
	return m.renderTopologyAt(width, time.Now())
}

func (m model) renderTopologyAt(width int, now time.Time) []string {
	now = m.topologyVisualTime(now)
	m.ensureTopologySelection()
	peerIDs := m.topologyPeerIDs()
	if width < 68 || m.height < 20 {
		return m.renderTopologyMicro(width, peerIDs, now)
	}

	_, nodes, start, end := m.topologyPageNodes(peerIDs, now, width)
	graphHeight := topologyGraphHeight(m.height)
	canvas := newTopologyCanvas(width, graphHeight, topologyASCII())
	canvas.smallNodes = width < 94 || graphHeight < 16
	canvas.animate = m.topologyAnimations && !m.topologyPaused
	positions := m.topologyDisplayedPositions(now)
	complete := len(positions) >= len(nodes)
	for _, item := range nodes {
		position, ok := positions[item.id]
		if !ok || position.x < 0 || position.x >= canvas.width || position.y < 0 || position.y >= canvas.height {
			complete = false
			break
		}
	}
	if !complete {
		positions = topologyLayout(canvas.width, canvas.height, nodes, m.topologyZoom)
	}
	canvas.nodeRadius, canvas.selectedNodeRadius = topologyNodeRadii(canvas.width, canvas.height, nodes, positions, canvas.ascii)
	suffixes := topologySuffixes(m.peerIDs)
	labelBoxes, labelsFit := topologyLabelPlacements(canvas.width, canvas.height, nodes, positions, canvas.ascii, suffixes)
	if !labelsFit {
		// A page that cannot fit full labels is reduced to a one-peer circular
		// path view. The selected endpoint remains complete and can be inspected.
		return m.renderTopologyMicro(width, peerIDs, now)
	}
	edges := m.topologyEdgesAt(nodes, now)
	for _, edge := range edges {
		path := topologyRoutedEdgePoints(canvas.width, canvas.height, edge, nodes, positions, labelBoxes, canvas.ascii, canvas.nodeRadius, canvas.selectedNodeRadius)
		if len(path) < 3 && (edge.kind == "direct" || edge.kind == "relay" || edge.kind == "mixed") {
			// A route that collapses into the endpoint circles is not a visible
			// connection. The compact selected-path view removes peer-label
			// obstacles and gives the active route more room.
			return m.renderTopologyMicro(width, peerIDs, now)
		}
		if len(path) > 1 {
			tone, fade := m.topologyEdgeAppearance(edge, now)
			canvas.drawEdgePath(path, edge.kind, tone, fade, now, m.topologyEpoch, edge.selectedPath)
		}
	}
	for _, item := range nodes {
		position, ok := positions[item.id]
		if !ok {
			continue
		}
		tone := m.topologyNodeTone(item, now)
		canvas.drawNode(position, item, tone)
	}
	for _, item := range nodes {
		position, ok := positions[item.id]
		if !ok {
			continue
		}
		tone := m.topologyNodeTone(item, now)
		if box, ok := labelBoxes[item.id]; ok {
			canvas.drawLabelAt(box, tone)
		} else {
			labelWidth := topologyLabelWidth(position, positions, item.id, canvas.width)
			label := m.topologyNodeLabel(item, suffixes[item.id], labelWidth)
			canvas.drawLabel(position, label, labelWidth, tone)
		}
	}
	canvas.drawIndicators()

	lines := []string{
		headingStyle.Render("NETWORK TOPOLOGY") + mutedStyle.Render(" · YOU centered · "+m.topologyCountsText(len(peerIDs), width)),
	}
	if len(peerIDs) == 0 {
		message := "No other participants are known. Local identity is centered in the graph."
		if width < 94 {
			message = "No peers known; local node centered."
		}
		lines = append(lines, mutedStyle.Render(message))
	}
	lines = append(lines, canvas.render()...)
	directMark, relayMark, candidateMark := "──", "┄┄", "··"
	if canvas.ascii {
		directMark, relayMark, candidateMark = "--", "..", ".."
	}
	legend := mutedStyle.Render("Legend  ") + connectedStyle.Render(directMark+" Direct") + mutedStyle.Render("  ") + lipgloss.NewStyle().Foreground(colorBlue).Render(relayMark+" Relay circuit") + mutedStyle.Render("  ") + warningStyle.Render(candidateMark+" Recovery / route candidate")
	if width < 94 {
		legend = mutedStyle.Render("Legend  ") + connectedStyle.Render(directMark+" Direct") + mutedStyle.Render("  ") + lipgloss.NewStyle().Foreground(colorBlue).Render(relayMark+" Relay") + mutedStyle.Render("  ") + warningStyle.Render(candidateMark+" Candidate")
	}
	lines = append(lines, legend)
	if m.topologyPaused {
		lines = append(lines, mutedStyle.Render("Animation paused · network snapshots and events continue updating."))
	}
	if end-start < len(peerIDs) {
		lines = append(lines, mutedStyle.Render(fmt.Sprintf("Showing participants %d–%d of %d · select peers with ↑/↓", start+1, end, len(peerIDs))))
	}
	lines = append(lines, m.renderTopologyDetails(width)...)
	return lines
}

func topologyGraphHeight(terminalHeight int) int {
	if terminalHeight <= 0 {
		terminalHeight = 30
	}
	return clamp(terminalHeight-12, 12, 24)
}

func (m model) topologyCountsText(visible, width int) string {
	text := fmt.Sprintf("  %d known · %d connected · local view", m.participantCount(), m.connectedParticipantCount())
	if width < 94 {
		text = fmt.Sprintf("  %d known · %d connected", m.participantCount(), m.connectedParticipantCount())
	}
	if hidden := m.topologyHiddenInactiveCount(); hidden > 0 {
		text += fmt.Sprintf(" · %d inactive hidden", hidden)
	}
	if visible > topologyPageCapacity(m.width, m.height) {
		text += " · ↑/↓ to page"
	}
	return text
}

// renderTopologyMicro preserves the graph in terminals too small for labels
// around every node. It shows the selected local path as circles and prints
// each displayed peer's complete endpoint below it.
func (m model) renderTopologyMicro(width int, peerIDs []peer.ID, now time.Time) []string {
	width = max(16, width)
	selected := m.topologyActionPeer()
	displayPeer := selected
	if displayPeer == "" && len(peerIDs) > 0 {
		displayPeer = peerIDs[0]
	}
	ids := []peer.ID{}
	if displayPeer != "" {
		ids = append(ids, displayPeer)
	}
	relayID := peer.ID("")
	if displayPeer != "" {
		relayID = m.topologyRelayForPeer(displayPeer)
		if relayID != "" && relayID != displayPeer && relayID != m.status.PeerID && topologyPeerHasDirectConnection(m.peers[relayID]) {
			ids = append([]peer.ID{relayID}, ids...)
		}
	}
	nodes := topologyGraphNodes(&m, ids, now)
	canvasHeight := 3
	canvas := newTopologyCanvas(width, canvasHeight, topologyASCII())
	canvas.compactASCII = canvas.ascii && width < 28
	canvas.smallNodes = canvas.compactASCII
	canvas.animate = m.topologyAnimations && !m.topologyPaused
	centers := make([]topologyPoint, len(nodes))
	if len(nodes) == 1 {
		centers[0] = topologyPoint{x: width / 2, y: canvasHeight / 2}
	} else {
		margin := 2
		if !canvas.compactASCII {
			margin = 4
		}
		usable := max(1, width-2*margin)
		for index := range nodes {
			centers[index] = topologyPoint{x: margin + index*usable/max(1, len(nodes)-1), y: canvasHeight / 2}
		}
	}
	positions := make(map[peer.ID]topologyPoint, len(nodes))
	for i := range nodes {
		positions[nodes[i].id] = centers[i]
		if nodes[i].id == relayID && displayPeer != "" {
			nodes[i].relayPath = true
		}
	}
	canvas.nodeRadius, canvas.selectedNodeRadius = 2.5, 2.5
	for _, edge := range m.topologyEdgesAt(nodes, now) {
		tone, fade := m.topologyEdgeAppearance(edge, now)
		path := topologyRoutedEdgePoints(width, canvasHeight, edge, nodes, positions, nil, canvas.ascii, canvas.nodeRadius, canvas.selectedNodeRadius)
		canvas.drawEdgePath(path, edge.kind, tone, fade, now, m.topologyEpoch, edge.selectedPath)
	}
	for i := range nodes {
		canvas.drawNode(centers[i], nodes[i], m.topologyNodeTone(nodes[i], now))
	}
	lines := []string{headingStyle.Render("NETWORK TOPOLOGY") + mutedStyle.Render(" · YOU at center")}
	lines = append(lines, canvas.render()...)
	if localIP := topologyListenerIP(m.status.ListeningAddresses); localIP != "" {
		lines = append(lines, "YOU · "+localIP)
	}
	labelPeer := func(item topologyNode) {
		if item.local {
			return
		}
		endpoint := topologyPeerEndpoint(item.info)
		label := fmt.Sprintf("#%02d", item.number)
		if endpoint.ip != "" {
			label += " · " + endpoint.ip
		}
		for _, line := range topologyWrapCells(label, width) {
			if item.id == m.selectedTopology {
				lines = append(lines, lipgloss.NewStyle().Bold(true).Foreground(colorAccent).Render(line))
			} else {
				lines = append(lines, truncateStyled("  "+line, width))
			}
		}
	}
	for _, item := range nodes {
		if item.id == m.selectedTopology {
			labelPeer(item)
		}
	}
	for _, item := range nodes {
		if item.id != m.selectedTopology {
			labelPeer(item)
		}
	}
	if displayPeer == "" && len(peerIDs) == 0 {
		lines = append(lines, mutedStyle.Render("No other participants are known."))
	}
	if m.topologyDetails {
		lines = append(lines, m.renderTopologyDetails(width)...)
	}
	return lines
}

func (m model) topologyEdges(nodes []topologyNode) []topologyEdge {
	return m.topologyEdgesAt(nodes, time.Now())
}

func (m model) topologyEdgesAt(nodes []topologyNode, now time.Time) []topologyEdge {
	visible := make(map[peer.ID]struct{}, len(nodes))
	for _, item := range nodes {
		visible[item.id] = struct{}{}
	}
	edges := make([]topologyEdge, 0, len(nodes)+len(m.status.Routes))
	activePairs := make(map[string]struct{})
	selectedRelayIDs := make(map[peer.ID]struct{})
	if selected := m.topologyActionPeer(); selected != "" {
		if !topologyPeerHasDirectConnection(m.peers[selected]) {
			if relay := m.topologyRelayForPeer(selected); relay != "" {
				selectedRelayIDs[relay] = struct{}{}
			}
		}
	}
	for _, item := range nodes {
		if item.local || !topologyPeerHasActiveConnection(item.info) {
			continue
		}
		connections := item.info.ActiveConnections
		hasDirect, hasRelay := item.info.DirectConnections > 0, item.info.RelayedConnections > 0
		for _, connection := range connections {
			if strings.EqualFold(connection.ConnectionType, "direct") {
				hasDirect = true
			}
			if strings.EqualFold(connection.ConnectionType, "relayed") || topologyRelayPeer(connection.RemoteAddress) != "" {
				hasRelay = true
			}
		}
		if !hasDirect && !hasRelay {
			hasRelay = strings.EqualFold(item.info.ConnectionType, "relayed")
			hasDirect = !hasRelay
		}
		if hasDirect {
			edge := topologyEdge{from: m.status.PeerID, to: item.id, kind: "direct", selectedPath: item.id == m.selectedTopology}
			if _, selected := selectedRelayIDs[item.id]; selected {
				edge.selectedPath = true
			}
			if transition, ok := m.topologyTransitions[item.id]; ok && transition.to == item.state && transition.from != transition.to && now.Sub(transition.started) < 900*time.Millisecond {
				edge.transitionFrom, edge.transitionStart = transition.from, transition.started
			}
			edges = append(edges, edge)
			activePairs[topologyPairKey(m.status.PeerID, item.id)] = struct{}{}
		}
		if hasRelay {
			added := false
			for _, connection := range connections {
				relayID := topologyRelayPeer(connection.RemoteAddress)
				if relayID == "" {
					continue
				}
				if _, ok := visible[relayID]; !ok || !topologyPeerHasDirectConnection(m.peers[relayID]) {
					continue
				}
				selectedPath := item.id == m.selectedTopology && !hasDirect
				edges = append(edges, topologyEdge{from: relayID, to: item.id, kind: "relay", selectedPath: selectedPath})
				activePairs[topologyPairKey(relayID, item.id)] = struct{}{}
				added = true
			}
			if !added {
				// The authenticated circuit proves a relay path, but the intermediate
				// node is shown only when it is itself present in the local snapshot.
				edges = append(edges, topologyEdge{from: m.status.PeerID, to: item.id, kind: "relay", selectedPath: item.id == m.selectedTopology})
				activePairs[topologyPairKey(m.status.PeerID, item.id)] = struct{}{}
			}
		}
	}
	for _, item := range nodes {
		if item.local || topologyPeerHasActiveConnection(item.info) {
			continue
		}
		if item.info.Recovery.CurrentStrategy != "" {
			edges = append(edges, topologyEdge{from: m.status.PeerID, to: item.id, kind: "recovery"})
			continue
		}
		if transition, ok := m.topologyTransitions[item.id]; ok && topologyWasActive(transition.from) && m.topologyDisconnectFading(item.id, now) {
			edges = append(edges, topologyEdge{from: m.status.PeerID, to: item.id, kind: transition.from, transitionStart: transition.started, fading: true})
		}
	}
	for _, route := range m.status.Routes {
		if route.Status != "candidate" && route.Status != "stale" {
			continue
		}
		from, errFrom := peer.Decode(route.Route.NextHop)
		to, errTo := peer.Decode(route.Route.Destination)
		if errFrom != nil || errTo != nil || from == to {
			continue
		}
		if _, ok := visible[from]; !ok {
			continue
		}
		if _, ok := visible[to]; !ok {
			continue
		}
		if _, active := activePairs[topologyPairKey(from, to)]; active {
			continue
		}
		kind := "candidate"
		if route.Status == "stale" {
			kind = "stale"
		}
		edges = append(edges, topologyEdge{from: from, to: to, kind: kind})
	}
	sort.Slice(edges, func(i, j int) bool {
		if edges[i].kind != edges[j].kind {
			return edges[i].kind < edges[j].kind
		}
		if edges[i].from != edges[j].from {
			return edges[i].from < edges[j].from
		}
		return edges[i].to < edges[j].to
	})
	return edges
}

func (m model) topologyEdgeAppearance(edge topologyEdge, now time.Time) (tone string, fade float64) {
	if edge.selectedPath {
		return "#FFE08A", 0
	}
	tone = topologyTone(edge.kind)
	if edge.fading {
		progress := clampDurationProgress(now.Sub(edge.transitionStart), 900*time.Millisecond)
		return blendHex(tone, topologyTone("known"), progress), progress
	}
	if edge.transitionFrom != "" {
		progress := clampDurationProgress(now.Sub(edge.transitionStart), 900*time.Millisecond)
		return blendHex(topologyTone(edge.transitionFrom), tone, progress), 0
	}
	return tone, 0
}

func clampDurationProgress(elapsed, duration time.Duration) float64 {
	if elapsed <= 0 || duration <= 0 {
		return 0
	}
	return math.Min(1, float64(elapsed)/float64(duration))
}

func topologyPairKey(a, b peer.ID) string {
	if a > b {
		a, b = b, a
	}
	return a.String() + "|" + b.String()
}

func (m model) topologyHasActiveEdges(nodes []topologyNode) bool {
	for _, item := range nodes {
		if !item.local && topologyPeerHasActiveConnection(item.info) {
			return true
		}
	}
	return false
}

func (m model) topologyNodeTone(item topologyNode, now time.Time) string {
	if item.selected {
		return "#FFE08A"
	}
	if item.relayPath {
		return topologyBlueHex
	}
	target := topologyTone(item.state)
	transition, ok := m.topologyTransitions[item.id]
	if !ok {
		return target
	}
	progress := float64(now.Sub(transition.started)) / float64(900*time.Millisecond)
	if progress >= 1 {
		return target
	}
	from := topologyTone(transition.from)
	return blendHex(from, topologyTone(transition.to), progress)
}

func topologyTone(state string) string {
	switch state {
	case "local":
		return topologyAccentHex
	case "direct":
		return topologyGreenHex
	case "relay":
		return topologyBlueHex
	case "mixed":
		return "#78C8C7"
	case "connecting":
		return topologyAmberHex
	case "known":
		return topologyMutedHex
	case "historical":
		return "#667382"
	case "indirect":
		return "#748294"
	default:
		return topologyMutedHex
	}
}

func topologyStyle(state string) lipgloss.Style {
	return lipgloss.NewStyle().Foreground(lipgloss.Color(topologyTone(state)))
}

func topologyTransport(info node.PeerSummary) string {
	transports := make([]string, 0, len(info.ActiveConnections))
	for _, connection := range info.ActiveConnections {
		label := connection.Transport
		if connection.ConnectionType == "Relayed" {
			label = "Relay"
		}
		if label != "" && !slices.Contains(transports, label) {
			transports = append(transports, label)
		}
	}
	if len(transports) > 0 {
		return strings.Join(transports, "+")
	}
	if info.DirectConnections > 0 && info.RelayedConnections > 0 {
		return "Direct+Relay"
	}
	if info.RelayedConnections > 0 || strings.EqualFold(info.ConnectionType, "relayed") {
		return "Relay"
	}
	if info.DirectConnections > 0 || info.Connected {
		for _, path := range info.ActivePaths {
			if strings.Contains(strings.ToLower(path), "quic") {
				return "QUIC"
			}
			if strings.Contains(strings.ToLower(path), "tcp") {
				return "TCP"
			}
		}
		return "Direct"
	}
	return "unknown"
}

func topologyConnectionKind(info node.PeerSummary, state string) string {
	direct := info.DirectConnections > 0
	relayed := info.RelayedConnections > 0
	for _, connection := range info.ActiveConnections {
		if strings.EqualFold(connection.ConnectionType, "Relayed") {
			relayed = true
		} else if strings.EqualFold(connection.ConnectionType, "Direct") {
			direct = true
		}
	}
	if direct && relayed {
		return "Direct + Relay"
	}
	if relayed || strings.EqualFold(info.ConnectionType, "Relayed") {
		return "Relay"
	}
	if direct || strings.EqualFold(info.ConnectionType, "Direct") {
		return "Direct"
	}
	return state
}

func topologyASCII() bool {
	override, hasOverride := os.LookupEnv("PRNL_TUI_ASCII")
	return topologyASCIIForEnvironment(runtime.GOOS, override, hasOverride, os.Getenv("TERM"), os.Getenv("WT_SESSION"), terminalUnicodeGlyphsAvailable())
}

func topologyASCIIForEnvironment(goos, override string, hasOverride bool, term, windowsTerminalSession string, unicodeGlyphsAvailable bool) bool {
	if hasOverride {
		return override == "1"
	}
	if strings.EqualFold(term, "dumb") {
		return true
	}
	return goos == "windows" && strings.TrimSpace(term) == "" && strings.TrimSpace(windowsTerminalSession) == "" && !unicodeGlyphsAvailable
}

func newTopologyCanvas(width, height int, ascii bool) topologyCanvas {
	canvas := topologyCanvas{width: max(1, width), height: max(1, height), ascii: ascii, nodeRadius: 8.5, selectedNodeRadius: 8.5}
	canvas.cells = make([][]topologyCell, canvas.height)
	canvas.blocked = make([][]bool, canvas.height)
	for y := range canvas.cells {
		canvas.cells[y] = make([]topologyCell, canvas.width)
		canvas.blocked[y] = make([]bool, canvas.width)
		for x := range canvas.cells[y] {
			canvas.cells[y][x] = topologyCell{glyph: ' ', tone: topologyMutedHex}
		}
	}
	return canvas
}

func topologyLayout(width, height int, nodes []topologyNode, zoom int) map[peer.ID]topologyPoint {
	positions := make(map[peer.ID]topologyPoint, len(nodes))
	if len(nodes) == 0 {
		return positions
	}
	zoomFactor := math.Max(0.8, math.Min(1.2, 1+float64(zoom)*0.07))
	centerX := (width - 1) / 2
	centerY := height / 2
	positions[nodes[0].id] = topologyPoint{x: centerX, y: centerY}
	radiusX := math.Max(7, math.Min(float64(width)/2-8, float64(width)*0.36)) * zoomFactor
	radiusY := math.Max(3, math.Min(float64(height)/2-3, float64(height)*0.36)) * zoomFactor
	for index, item := range nodes[1:] {
		ring := index / 8
		slot := index % 8
		ringCount := min(8, len(nodes)-1-ring*8)
		factor := math.Max(0.45, 1-float64(ring)*0.42)
		phase := -math.Pi / 2
		if ringCount <= 2 {
			phase = 0
		}
		angle := phase + 2*math.Pi*float64(slot)/float64(ringCount)
		x := clamp(int(math.Round(float64(centerX)+math.Cos(angle)*radiusX*factor)), 0, max(0, width-1))
		y := clamp(int(math.Round(float64(centerY)+math.Sin(angle)*radiusY*factor)), 0, max(0, height-1))
		positions[item.id] = topologyPoint{x: x, y: y}
	}
	return positions
}

func topologyLayoutFits(width, height int, nodes []topologyNode, positions map[peer.ID]topologyPoint, ascii bool, suffixes map[peer.ID]string) bool {
	if width < 18 || height < 8 {
		return false
	}
	nodeRadius, selectedNodeRadius := topologyNodeRadii(width, height, nodes, positions, ascii)
	for i, left := range nodes {
		leftPoint, ok := positions[left.id]
		if !ok {
			return false
		}
		leftRect := topologyNodeRectWithRadii(leftPoint, left, ascii, nodeRadius, selectedNodeRadius)
		if leftRect[0] < 0 || leftRect[1] < 0 || leftRect[2] > width || leftRect[3] > height {
			return false
		}
		for _, right := range nodes[i+1:] {
			rightRect := topologyNodeRectWithRadii(positions[right.id], right, ascii, nodeRadius, selectedNodeRadius)
			if topologyRectsOverlap(leftRect, rightRect) {
				return false
			}
		}
	}
	_, ok := topologyLabelPlacements(width, height, nodes, positions, ascii, suffixes)
	return ok
}

func topologyNodeRect(center topologyPoint, item topologyNode, ascii bool) [4]int {
	return topologyNodeRectSized(center, item, ascii, false)
}

func topologyNodeRectSized(center topologyPoint, item topologyNode, ascii, small bool) [4]int {
	nodeRadius, selectedNodeRadius := 8.5, 8.5
	if small {
		nodeRadius, selectedNodeRadius = 6, 6
	}
	return topologyNodeRectWithRadii(center, item, ascii, nodeRadius, selectedNodeRadius)
}

func topologyNodeRadii(width, height int, nodes []topologyNode, positions map[peer.ID]topologyPoint, ascii bool) (float64, float64) {
	if ascii {
		return 0, 0
	}
	radius := 8.5
	nearest := math.Inf(1)
	for index, left := range nodes {
		leftPoint, ok := positions[left.id]
		if !ok {
			continue
		}
		xLimit := math.Min(float64(leftPoint.x+1)*2, float64(width-leftPoint.x)*2)
		yLimit := math.Min(float64(leftPoint.y+1)*4, float64(height-leftPoint.y)*4)
		radius = math.Min(radius, math.Min(xLimit, yLimit)-4)
		for _, right := range nodes[index+1:] {
			rightPoint, ok := positions[right.id]
			if !ok {
				continue
			}
			dx := float64(leftPoint.x-rightPoint.x) * 2
			dy := float64(leftPoint.y-rightPoint.y) * 4
			nearest = math.Min(nearest, math.Hypot(dx, dy))
		}
	}
	if !math.IsInf(nearest, 1) {
		radius = math.Min(radius, nearest/2-1.5)
	}
	if width < 94 || height < 16 {
		radius = math.Min(radius, 6)
	}
	radius = math.Max(3, math.Min(8.5, radius))
	return radius, radius
}

func topologyNodeRectWithRadii(center topologyPoint, item topologyNode, ascii bool, nodeRadius, selectedNodeRadius float64) [4]int {
	if ascii {
		return [4]int{center.x, center.y, center.x + 1, center.y + 1}
	}
	radius := nodeRadius
	if item.selected {
		radius = selectedNodeRadius
	}
	rx := int(math.Ceil(radius / 2))
	ry := int(math.Ceil(radius / 4))
	return [4]int{center.x - rx, center.y - ry, center.x + rx + 1, center.y + ry + 1}
}

func topologyRectsOverlap(a, b [4]int) bool {
	return a[0] < b[2] && b[0] < a[2] && a[1] < b[3] && b[1] < a[3]
}

func topologyLabelPlacements(width, height int, nodes []topologyNode, positions map[peer.ID]topologyPoint, ascii bool, suffixes map[peer.ID]string) (map[peer.ID]topologyLabelBox, bool) {
	boxes := make(map[peer.ID]topologyLabelBox, len(nodes))
	occupied := make([][4]int, 0, len(nodes)*2)
	nodeRadius, selectedNodeRadius := topologyNodeRadii(width, height, nodes, positions, ascii)
	for _, item := range nodes {
		occupied = append(occupied, topologyNodeRectWithRadii(positions[item.id], item, ascii, nodeRadius, selectedNodeRadius))
	}
	for _, item := range nodes {
		center := positions[item.id]
		labelWidth := min(24, max(8, topologyLabelWidth(center, positions, item.id, width)))
		labelLines := topologyNodeLabelLinesForMode(item, item.info, suffixes[item.id], labelWidth, ascii)
		labelHeight := len(labelLines)
		if labelHeight == 0 || labelHeight > height {
			return nil, false
		}
		nodeRect := topologyNodeRectWithRadii(center, item, ascii, nodeRadius, selectedNodeRadius)
		rx := center.x - nodeRect[0]
		ry := center.y - nodeRect[1]
		if ascii {
			// ASCII nodes are single-cell markers. Leave a visible cell between
			// the marker and endpoint text so a side label does not read as part
			// of the marker (for example, "oIP").
			rx++
			ry++
		}
		candidates := topologyLabelCandidates(item, center, nodes, positions, labelWidth, labelHeight, rx, ry)
		if item.local {
			candidates = [][2]int{
				{center.x - labelWidth/2, center.y + ry + 1},
				{center.x - labelWidth/2, center.y - ry - labelHeight},
				{center.x + rx + 1, center.y - labelHeight/2},
				{center.x - rx - labelWidth, center.y - labelHeight/2},
			}
		}
		placed := false
		for _, candidate := range candidates {
			x := candidate[0]
			y := candidate[1]
			if x < 0 || y < 0 || x+labelWidth > width || y+labelHeight > height {
				continue
			}
			rect := [4]int{x, y, x + labelWidth, y + labelHeight}
			collision := false
			for _, other := range occupied {
				if topologyRectsOverlap(rect, other) {
					collision = true
					break
				}
			}
			if !collision {
				for _, other := range boxes {
					otherRect := [4]int{other.x, other.y, other.x + other.width, other.y + len(other.lines)}
					if topologyRectsOverlap(rect, otherRect) {
						collision = true
						break
					}
				}
			}
			if collision {
				continue
			}
			boxes[item.id] = topologyLabelBox{x: x, y: y, width: labelWidth, lines: labelLines, selected: item.selected}
			placed = true
			break
		}
		if !placed {
			return nil, false
		}
	}
	return boxes, true
}

func topologyLabelCandidates(item topologyNode, center topologyPoint, nodes []topologyNode, positions map[peer.ID]topologyPoint, width, height, rx, ry int) [][2]int {
	below := [2]int{center.x - width/2, center.y + ry + 1}
	above := [2]int{center.x - width/2, center.y - ry - height}
	right := [2]int{center.x + rx + 1, center.y - height/2}
	left := [2]int{center.x - rx - width, center.y - height/2}
	if item.local || len(nodes) == 0 {
		return [][2]int{above, below, right, left}
	}
	local, ok := positions[nodes[0].id]
	if !ok {
		return [][2]int{below, above, right, left}
	}
	dx, dy := center.x-local.x, center.y-local.y
	if absInt(dx) >= absInt(dy) {
		if dx >= 0 {
			return [][2]int{right, above, below, left}
		}
		return [][2]int{left, above, below, right}
	}
	if dy >= 0 {
		return [][2]int{below, right, left, above}
	}
	return [][2]int{above, right, left, below}
}

func topologyNodeLabelLines(item topologyNode, info node.PeerSummary, suffix string, width int) []string {
	return topologyNodeLabelLinesForMode(item, info, suffix, width, topologyASCII())
}

func topologySelectionMark(ascii bool) string {
	if ascii {
		return ">"
	}
	return "›"
}

func topologyNodeLabelLinesForMode(item topologyNode, info node.PeerSummary, suffix string, width int, ascii bool) []string {
	_ = suffix
	_ = ascii
	width = max(1, width)
	if item.local {
		lines := []string{"YOU"}
		if item.localIP != "" && item.localIP != "unavailable" {
			lines = append(lines, truncateText(item.localIP, width))
		}
		return lines
	}
	endpoint := topologyPeerEndpoint(info)
	lines := []string{fmt.Sprintf("#%02d", item.number)}
	if endpoint.ip != "" && endpoint.ip != "unavailable" {
		lines = append(lines, truncateText(endpoint.ip, width))
	}
	for index := range lines {
		lines[index] = truncateText(lines[index], width)
	}
	return lines
}

func topologyNodeMeta(info node.PeerSummary, endpoint topologyEndpoint, state string, width int) string {
	_ = width
	if endpoint.historical {
		return "HISTORY"
	}
	if endpoint.relayed {
		return "RELAY"
	}
	if topologyPeerHasActiveConnection(info) {
		if info.DirectConnections > 0 && info.RelayedConnections > 0 {
			return "DIRECT + RELAY"
		}
		return "DIRECT"
	}
	return strings.ToUpper(topologyCompactState(state))
}

func firstTopologyLabelThatFits(candidates []string, width int) string {
	for _, candidate := range candidates {
		if lipgloss.Width(candidate) <= width {
			return candidate
		}
	}
	return truncateText(candidates[len(candidates)-1], width)
}

func topologyWrapCells(value string, width int) []string {
	width = max(1, width)
	var lines []string
	var line strings.Builder
	lineWidth := 0
	for _, r := range value {
		part := string(r)
		cellWidth := lipgloss.Width(part)
		if lineWidth > 0 && lineWidth+cellWidth > width {
			lines = append(lines, line.String())
			line.Reset()
			lineWidth = 0
		}
		line.WriteRune(r)
		lineWidth += cellWidth
	}
	if line.Len() > 0 {
		lines = append(lines, line.String())
	}
	return lines
}

func topologyRelayPeer(raw string) peer.ID {
	address, err := multiaddr.NewMultiaddr(raw)
	if err != nil {
		return ""
	}
	var previous peer.ID
	var relay peer.ID
	multiaddr.ForEach(address, func(component multiaddr.Component) bool {
		if component.Code() == multiaddr.P_CIRCUIT {
			relay = previous
			return false
		}
		if component.Code() == multiaddr.P_P2P {
			if decoded, err := peer.Decode(component.Value()); err == nil {
				previous = decoded
			}
		}
		return true
	})
	return relay
}

func (m model) topologyRelayForPeer(id peer.ID) peer.ID {
	info := m.peers[id]
	for _, connection := range info.ActiveConnections {
		if relay := topologyRelayPeer(connection.RemoteAddress); relay != "" && relay != id {
			return relay
		}
	}
	return ""
}

func topologyPeerHasDirectConnection(info node.PeerSummary) bool {
	if info.DirectConnections > 0 || strings.EqualFold(info.ConnectionType, "direct") {
		return true
	}
	for _, connection := range info.ActiveConnections {
		if strings.EqualFold(connection.ConnectionType, "direct") {
			return true
		}
	}
	return false
}

func (c *topologyCanvas) drawEdge(from, to topologyPoint, kind string, now, epoch time.Time) {
	c.drawEdgeWithStyle(from, to, kind, c.edgeTone(kind), 0, now, epoch)
}

func (c *topologyCanvas) drawEdgeWithStyle(from, to topologyPoint, kind, tone string, fade float64, now, epoch time.Time) {
	c.drawEdgeWithSelection(from, to, kind, tone, fade, now, epoch, false)
}

func (c *topologyCanvas) drawEdgeWithSelection(from, to topologyPoint, kind, tone string, fade float64, now, epoch time.Time, selected bool) {
	var points []topologyPoint
	if c.ascii {
		points = topologyLine(from, to)
	} else {
		points = topologyPixelLine(from, to, c.nodeRadius, c.nodeRadius)
	}
	c.drawEdgePath(points, kind, tone, fade, now, epoch, selected)
}

func (c *topologyCanvas) drawEdgePath(points []topologyPoint, kind, tone string, fade float64, now, epoch time.Time, selected bool) {
	if len(points) < 2 {
		return
	}
	if c.ascii {
		for i, point := range points {
			if i == 0 || i == len(points)-1 || fade > 0 && float64((i*37)%17)/17 < fade {
				continue
			}
			glyph, color := '.', tone
			switch kind {
			case "candidate", "stale":
				if i%2 == 0 {
					continue
				}
				color = topologyMutedHex
			case "recovery":
				if (i+int(now.Sub(epoch)/(80*time.Millisecond)))%3 != 0 {
					continue
				}
				glyph, color = '+', topologyAmberHex
			case "relay":
				if i%2 == 0 {
					continue
				}
				glyph = ':'
			}
			c.put(point.x, point.y, glyph, color)
		}
		if c.animate && fade == 0 {
			c.drawMovingIndicators(points, kind, tone, now, epoch, true)
		}
		if selected && len(points) > 4 {
			c.indicators = append(c.indicators, topologyIndicator{point: points[len(points)/2], glyph: '*', tone: "#FFE08A"})
		}
		return
	}
	for i, point := range points {
		if i == 0 || i == len(points)-1 {
			continue
		}
		if fade > 0 && float64((i*37)%17)/17 < fade {
			continue
		}
		if kind == "candidate" || kind == "stale" {
			if i%3 != 0 {
				continue
			}
		} else if kind == "recovery" {
			if (i+int(now.Sub(epoch)/(90*time.Millisecond)))%4 > 1 {
				continue
			}
		}
		c.putPixel(point.x, point.y, tone)
	}
	if c.animate && fade == 0 {
		c.drawMovingIndicators(points, kind, tone, now, epoch, false)
	}
	if selected && len(points) > 4 {
		point := points[len(points)/2]
		c.indicators = append(c.indicators, topologyIndicator{point: topologyPoint{x: point.x / 2, y: point.y / 4}, glyph: '•', tone: "#FFE08A"})
	}
}

func (c *topologyCanvas) edgeTone(kind string) string {
	tone := topologyGreenHex
	switch kind {
	case "relay":
		tone = topologyBlueHex
	case "mixed":
		tone = "#78C8C7"
	case "recovery":
		tone = topologyAmberHex
	case "candidate":
		tone = "#718092"
	case "stale":
		tone = "#586471"
	}
	return tone
}

func (c *topologyCanvas) drawMovingIndicators(points []topologyPoint, kind, tone string, now, epoch time.Time, ascii bool) {
	if kind != "direct" && kind != "relay" && kind != "mixed" || len(points) < 5 {
		return
	}
	length := len(points) - 2
	count := clamp(length/24, 1, 3)
	if ascii {
		count = clamp(length/8, 1, 3)
	}
	speed := 24.0 // Canvas pixels per second, independent of edge length and frame rate.
	if ascii {
		speed = 12
	}
	phase := math.Mod(math.Max(0, now.Sub(epoch).Seconds()*speed), float64(length))
	for index := 0; index < count; index++ {
		at := int(math.Mod(phase+float64(index)*float64(length)/float64(count), float64(length))) + 1
		at = clamp(at, 1, len(points)-2)
		if ascii {
			c.indicators = append(c.indicators, topologyIndicator{point: points[at], glyph: '*', tone: topologyIndicatorTone(kind)})
		} else {
			// A Braille bit on the same path is visually indistinguishable from
			// the static line, so use a bright terminal-cell overlay instead.
			c.indicators = append(c.indicators, topologyIndicator{point: topologyPoint{x: points[at].x / 2, y: points[at].y / 4}, glyph: '•', tone: topologyIndicatorTone(kind)})
		}
	}
}

func (c *topologyCanvas) drawIndicators() {
	for _, indicator := range c.indicators {
		point := indicator.point
		if point.x < 0 || point.y < 0 || point.x >= c.width || point.y >= c.height || c.blocked[point.y][point.x] {
			continue
		}
		c.putIndicator(point.x, point.y, indicator.glyph, indicator.tone)
	}
}

func topologyIndicatorTone(kind string) string {
	switch kind {
	case "relay":
		return "#E8F3FF"
	case "mixed":
		return "#E7FFFC"
	default:
		return "#E8FFF1"
	}
}

func topologyPixelLine(from, to topologyPoint, fromRadius, toRadius float64) []topologyPoint {
	fromX, fromY := from.x*2+1, from.y*4+2
	toX, toY := to.x*2+1, to.y*4+2
	dx, dy := float64(toX-fromX), float64(toY-fromY)
	distance := math.Hypot(dx, dy)
	if distance == 0 {
		return nil
	}
	fromPoint := topologyPoint{x: int(math.Round(float64(fromX) + dx*fromRadius/distance)), y: int(math.Round(float64(fromY) + dy*fromRadius/distance))}
	toPoint := topologyPoint{x: int(math.Round(float64(toX) - dx*toRadius/distance)), y: int(math.Round(float64(toY) - dy*toRadius/distance))}
	return topologyLine(fromPoint, toPoint)
}

func (c *topologyCanvas) lineGlyph(from, to topologyPoint) rune {
	dx, dy := to.x-from.x, to.y-from.y
	if dy == 0 {
		return '-'
	}
	if dx == 0 {
		return '|'
	}
	return '/'
}

func topologyLine(from, to topologyPoint) []topologyPoint {
	x0, y0, x1, y1 := from.x, from.y, to.x, to.y
	dx, dy := absInt(x1-x0), -absInt(y1-y0)
	sx, sy := -1, -1
	if x0 < x1 {
		sx = 1
	}
	if y0 < y1 {
		sy = 1
	}
	err := dx + dy
	points := make([]topologyPoint, 0, max(dx, -dy)+1)
	for {
		points = append(points, topologyPoint{x: x0, y: y0})
		if x0 == x1 && y0 == y1 {
			break
		}
		e2 := 2 * err
		if e2 >= dy {
			err += dy
			x0 += sx
		}
		if e2 <= dx {
			err += dx
			y0 += sy
		}
	}
	return points
}

func absInt(value int) int {
	if value < 0 {
		return -value
	}
	return value
}

func topologyLabelWidth(position topologyPoint, positions map[peer.ID]topologyPoint, id peer.ID, width int) int {
	gap := width - 2
	for otherID, other := range positions {
		if otherID == id {
			continue
		}
		if distance := absInt(other.x - position.x); distance > 0 && distance < gap {
			gap = distance - 1
		}
	}
	return clamp(gap, 8, min(52, width-2))
}

func (c *topologyCanvas) drawNode(center topologyPoint, item topologyNode, tone string) {
	if c.ascii {
		marker := 'o'
		if item.local {
			marker = '@'
		}
		if item.selected && !item.local {
			marker = 'O'
		}
		c.put(center.x, center.y, marker, tone)
		return
	}
	baseRadius := c.nodeRadius
	if baseRadius <= 0 {
		baseRadius = 8.5
	}
	outer := int(math.Ceil(baseRadius / 2))
	vertical := int(math.Ceil(baseRadius / 4))
	c.clearRect(center.x-outer, center.y-vertical, outer*2+1, vertical*2+1)
	c.blockRect(center.x-outer, center.y-vertical, outer*2+1, vertical*2+1)
	centerX, centerY := center.x*2+1, center.y*4+2
	if item.pulse > 0 {
		pulseRadius := baseRadius + 1.5*item.pulse
		pulseTone := blendHex(tone, "#FFFFFF", item.pulse*0.65)
		for step := 0; step < 48; step++ {
			angle := float64(step) * math.Pi / 24
			x := centerX + int(math.Round(pulseRadius*math.Cos(angle)))
			y := centerY + int(math.Round(pulseRadius*math.Sin(angle)))
			c.putPixel(x, y, pulseTone)
		}
	}
	for step := 0; step < 48; step++ {
		angle := float64(step) * math.Pi / 24
		x := centerX + int(math.Round(baseRadius*math.Cos(angle)))
		y := centerY + int(math.Round(baseRadius*math.Sin(angle)))
		c.putPixel(x, y, tone)
	}
	marker := '●'
	if item.state == "historical" || item.state == "known" || item.state == "indirect" {
		marker = '○'
	}
	if item.local {
		marker = '◆'
	}
	markerTone := blendHex(tone, "#FFFFFF", 0.38)
	c.put(center.x, center.y, marker, markerTone)
}

func (c *topologyCanvas) drawLabel(center topologyPoint, lines []string, width int, tone string) {
	startX := center.x - width/2
	vertical := int(math.Ceil(c.nodeRadius/4)) + 1
	startY := center.y + vertical
	if startY+len(lines) > c.height {
		startY = center.y - vertical - len(lines)
	}
	// Clear the whole label area so connection lines cannot show through spaces.
	c.clearRect(startX, startY, width, len(lines))
	c.blockRect(startX, startY, width, len(lines))
	for row, line := range lines {
		c.putText(startX, startY+row, padTopology(line, width), tone)
	}
}

func (c *topologyCanvas) drawLabelAt(box topologyLabelBox, tone string) {
	c.clearRect(box.x, box.y, box.width, len(box.lines))
	c.blockRect(box.x, box.y, box.width, len(box.lines))
	for row, line := range box.lines {
		text := padTopology(line, box.width)
		column := 0
		for _, glyph := range text {
			glyphWidth := lipgloss.Width(string(glyph))
			for cell := 0; cell < glyphWidth; cell++ {
				if x := box.x + column + cell; x >= 0 && x < c.width {
					c.cells[box.y+row][x] = topologyCell{glyph: glyph, tone: tone, bold: box.selected}
				}
			}
			column += glyphWidth
		}
	}
}

func (c *topologyCanvas) clearRect(x, y, width, height int) {
	for row := max(0, y); row < min(c.height, y+height); row++ {
		for column := max(0, x); column < min(c.width, x+width); column++ {
			c.cells[row][column] = topologyCell{glyph: ' ', tone: topologyMutedHex}
		}
	}
}

func (c *topologyCanvas) blockRect(x, y, width, height int) {
	for row := max(0, y); row < min(c.height, y+height); row++ {
		for column := max(0, x); column < min(c.width, x+width); column++ {
			c.blocked[row][column] = true
		}
	}
}

func (c *topologyCanvas) putPixel(x, y int, tone string) {
	if x < 0 || y < 0 || x >= c.width*2 || y >= c.height*4 {
		return
	}
	cellX, cellY := x/2, y/4
	cell := &c.cells[cellY][cellX]
	if cell.glyph != 0 && cell.glyph != ' ' {
		return
	}
	dotMap := [2][4]uint8{{0, 1, 2, 6}, {3, 4, 5, 7}}
	cell.dots |= 1 << dotMap[x%2][y%4]
	cell.tone = tone
}

func (c *topologyCanvas) putIndicator(x, y int, glyph rune, tone string) {
	if x < 0 || y < 0 || x >= c.width || y >= c.height {
		return
	}
	c.cells[y][x] = topologyCell{glyph: glyph, tone: tone, bold: true}
}

func (c *topologyCanvas) putText(x, y int, value, tone string) {
	for _, r := range value {
		c.put(x, y, r, tone)
		x++
	}
}

func (c *topologyCanvas) put(x, y int, glyph rune, tone string) {
	if x < 0 || y < 0 || x >= c.width || y >= c.height || glyph == ' ' {
		return
	}
	c.cells[y][x] = topologyCell{glyph: glyph, tone: tone}
}

func (c topologyCanvas) render() []string {
	lines := make([]string, c.height)
	for y, row := range c.cells {
		var line strings.Builder
		for _, cell := range row {
			glyph := cell.glyph
			if (glyph == 0 || glyph == ' ') && cell.dots != 0 {
				glyph = rune(0x2800) + rune(cell.dots)
			}
			if glyph == 0 {
				glyph = ' '
			}
			text := string(glyph)
			if glyph == ' ' {
				line.WriteString(text)
			} else {
				line.WriteString(lipgloss.NewStyle().Foreground(lipgloss.Color(cell.tone)).Bold(cell.bold).Render(text))
			}
		}
		lines[y] = strings.TrimRight(line.String(), " ")
	}
	return lines
}

func padTopology(value string, width int) string {
	value = truncateText(value, width)
	return value + strings.Repeat(" ", max(0, width-lipgloss.Width(value)))
}

func topologyCompactState(state string) string {
	switch state {
	case "direct":
		return "D"
	case "relay":
		return "R"
	case "mixed":
		return "D+R"
	case "connecting":
		return "TRY"
	case "historical":
		return "HIST"
	case "indirect":
		return "IND"
	default:
		return "KNOWN"
	}
}

func compactDuration(value time.Duration) string {
	if value < time.Millisecond {
		return fmt.Sprintf("%dµs", value.Microseconds())
	}
	if value < time.Second {
		return fmt.Sprintf("%dms", value.Milliseconds())
	}
	return value.Round(100 * time.Millisecond).String()
}

func (m model) renderTopologyDetails(width int) []string {
	if m.selectedTopology == "" {
		return []string{mutedStyle.Render("Select a node for details.")}
	}
	if m.selectedTopology == m.status.PeerID {
		lines := []string{headingStyle.Render("SELECTED · YOU") + mutedStyle.Render("  local node")}
		if !m.topologyDetails {
			if localIP := topologyListenerIP(m.status.ListeningAddresses); localIP != "" {
				lines = append(lines, "Local IP  "+localIP)
			}
			return lines
		}
		lines = append(lines, "Peer ID")
		lines = append(lines, wrapText(m.status.PeerID.String(), max(16, width-2))...)
		lines = append(lines, "Active roles   "+nonempty(strings.Join(m.status.Roles, ", ")), fmt.Sprintf("Control        %s · revision %d", statusWord(m.status.ControlReady), m.status.ControlRevision), fmt.Sprintf("Reachability   %s · IPv4 %s · IPv6 %s", nonempty(m.status.Reachability), nonempty(m.status.IPv4Reachability), nonempty(m.status.IPv6Reachability)), "Listening addresses")
		for _, address := range m.status.ListeningAddresses {
			lines = append(lines, wrapAddress(address, max(16, width-2))...)
		}
		return lines
	}
	info := m.peers[m.selectedTopology]
	record := m.peerRecords[m.selectedTopology]
	state := topologyPeerState(info, record)
	lines := []string{headingStyle.Render(fmt.Sprintf("SELECTED · %02d", m.peerNums[m.selectedTopology])) + mutedStyle.Render("  "+state+" · Enter for details")}
	if !m.topologyDetails {
		endpoint := topologyPeerEndpoint(info)
		parts := []string{topologyConnectionKind(info, state)}
		if endpoint.transport != "" && endpoint.transport != "unknown" && !strings.EqualFold(endpoint.transport, parts[0]) {
			parts = append(parts, endpoint.transport)
		}
		if info.RTT > 0 {
			parts = append(parts, rttText(info.RTT))
		}
		if endpoint.ip != "" {
			parts = append(parts, endpoint.ip)
		}
		lines = append(lines, truncateStyled(strings.Join(parts, " · "), max(16, width)))
		return lines
	}
	lines = append(lines, "Peer ID")
	lines = append(lines, wrapText(m.selectedTopology.String(), max(16, width-2))...)
	lines = append(lines, "Roles            "+nonempty(strings.Join(record.Roles, ", ")), "Capabilities     "+truncateText(nonempty(strings.Join(record.Capabilities, ", ")), max(8, width-19)), "Control revision "+revisionText(record.Revision), "Entry point      "+boolWord(info.Bootstrap))
	if len(info.ActiveConnections) == 0 {
		lines = append(lines, "Connection       "+state+" · no active connection metadata")
	} else {
		for _, connection := range info.ActiveConnections {
			age := "unknown"
			if !connection.Opened.IsZero() && !connection.Opened.After(time.Now()) {
				age = time.Since(connection.Opened).Round(time.Second).String()
			}
			securityProtocol := connection.SecurityProtocol
			if securityProtocol == "" {
				securityProtocol = "not reported"
				if connection.ConnectionType == "Relayed" {
					securityProtocol = "not reported (circuit)"
				}
			}
			lines = append(lines, fmt.Sprintf("Connection       %s · %s · %s · %s · open %s", connection.ConnectionType, connection.Transport, securityProtocol, connection.Direction, age))
		}
	}
	lines = append(lines, "Last success     "+timeText(record.LastConnected), "RTT              "+rttText(info.RTT)+" · "+m.topologyRTTAge(m.selectedTopology), "Reachability     "+reportedReachability(record), "Recovery         "+topologyRecoveryText(info.Recovery), "Address source   "+nonempty(record.Source)+" · "+nonempty(record.Confidence), "Address age      "+timeAge(record.AddressesObservedAt))
	addresses := info.AddressDetails
	if len(addresses) == 0 {
		lines = append(lines, "Known addresses  none")
	} else {
		for _, address := range addresses[:min(3, len(addresses))] {
			lines = append(lines, "Known address    "+address.Status+" · "+address.Source)
			lines = append(lines, wrapAddress(address.Address, max(16, width-18))...)
		}
		if len(addresses) > 3 {
			lines = append(lines, mutedStyle.Render(fmt.Sprintf("+ %d more known addresses", len(addresses)-3)))
		}
	}
	return lines
}

func (m model) topologyRTTAge(id peer.ID) string {
	for _, neighbor := range m.status.Neighbors {
		if neighbor.PeerID == id.String() {
			if neighbor.RTT == 0 {
				return "measurement time unavailable"
			}
			return timeAge(neighbor.LastChecked)
		}
	}
	return "measurement time unavailable"
}

func reportedReachability(record node.PeerRecord) string {
	if record.ReportedReachability == nil {
		return "unknown · no peer report"
	}
	return nonempty(record.ReportedReachability.Global) + " · peer-reported, unverified"
}

func topologyRecoveryText(state node.PeerRecoveryStatus) string {
	if state.CurrentStrategy != "" {
		return "attempt active · " + state.CurrentStrategy
	}
	if !state.NextAttempt.IsZero() && state.NextAttempt.After(time.Now()) {
		return "waiting · retry in " + time.Until(state.NextAttempt).Round(time.Second).String()
	}
	if state.LastError != "" {
		return "idle · last error: " + state.LastError
	}
	return "unknown"
}

func rttText(rtt time.Duration) string {
	if rtt <= 0 {
		return "not measured"
	}
	return durationString(rtt)
}

func timeText(value time.Time) string {
	if value.IsZero() {
		return "unknown"
	}
	return value.Local().Format("2006-01-02 15:04:05")
}

func timeAge(value time.Time) string {
	if value.IsZero() {
		return "unknown"
	}
	if value.After(time.Now()) {
		return "clock skew"
	}
	return time.Since(value).Round(time.Second).String() + " ago"
}

func revisionText(revision uint64) string {
	if revision == 0 {
		return "unknown"
	}
	return fmt.Sprint(revision)
}

func statusWord(ready bool) string {
	if ready {
		return "active"
	}
	return "unavailable"
}

func boolWord(value bool) string {
	if value {
		return "yes"
	}
	return "no"
}

func blendHex(from, to string, progress float64) string {
	parse := func(value string) (int, int, int, bool) {
		var r, g, b int
		if len(value) != 7 || value[0] != '#' {
			return 0, 0, 0, false
		}
		_, err := fmt.Sscanf(value, "#%02x%02x%02x", &r, &g, &b)
		return r, g, b, err == nil
	}
	r1, g1, b1, ok1 := parse(from)
	r2, g2, b2, ok2 := parse(to)
	if !ok1 || !ok2 {
		return to
	}
	interpolate := func(a, b int) int { return int(math.Round(float64(a) + (float64(b-a) * progress))) }
	return fmt.Sprintf("#%02X%02X%02X", interpolate(r1, r2), interpolate(g1, g2), interpolate(b1, b2))
}
