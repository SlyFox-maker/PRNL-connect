package tui

import (
	"fmt"
	"math"
	"os"
	"slices"
	"sort"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/pornaul/pornaul/internal/node"
)

const (
	topologyTickInterval = 85 * time.Millisecond
	topologyMaxVisible   = 4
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
	id       peer.ID
	local    bool
	number   int
	info     node.PeerSummary
	record   node.PeerRecord
	state    string
	selected bool
	pulse    float64
}

type topologyEdge struct {
	from            peer.ID
	to              peer.ID
	kind            string
	transitionFrom  string
	transitionStart time.Time
	fading          bool
}

type topologyPoint struct {
	x int
	y int
}

type topologyCell struct {
	glyph rune
	tone  string
	dots  uint8
	bold  bool
}

type topologyCanvas struct {
	width      int
	height     int
	cells      [][]topologyCell
	blocked    [][]bool
	indicators []topologyIndicator
	ascii      bool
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
		visible = peerIDs[:min(len(peerIDs), topologyMaxVisible)]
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
	nodes = append(nodes, topologyNode{id: m.status.PeerID, local: true, selected: m.selectedTopology == m.status.PeerID, state: "local"})
	for _, id := range visibleIDs {
		info, record := m.peers[id], m.peerRecords[id]
		nodes = append(nodes, topologyNode{id: id, number: m.peerNums[id], info: info, record: record, state: topologyPeerState(info, record), selected: m.selectedTopology == id, pulse: m.topologyPulse(id, now)})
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
	index := slices.Index(peerIDs, m.selectedTopology)
	if index < 0 {
		index = 0
	}
	start := (index / topologyMaxVisible) * topologyMaxVisible
	end := min(len(peerIDs), start+topologyMaxVisible)
	return start, peerIDs[start:end]
}

func (m *model) updateTopologyLayout(now time.Time) {
	now = m.topologyVisualTime(now)
	if m.width < 68 || m.height < 24 || m.status.PeerID == "" {
		return
	}
	peerIDs := m.topologyPeerIDs()
	_, visible := m.topologyVisiblePeerPage(peerIDs)
	if m.selectedTopology == m.status.PeerID {
		visible = peerIDs[:min(len(peerIDs), topologyMaxVisible)]
	}
	nodes := topologyGraphNodes(m, visible, now)
	graphHeight := clamp(m.height-15, 9, 15)
	targets := topologyLayout(m.width, graphHeight, nodes, m.topologyZoom)
	current := m.topologyDisplayedPositions(now)
	if len(m.topologyPositions) == 0 {
		m.topologyPositions = targets
		m.topologyPositionTransitions = make(map[peer.ID]topologyPositionTransition)
		return
	}
	transitions := make(map[peer.ID]topologyPositionTransition, len(targets))
	for id, target := range targets {
		previous, exists := m.topologyPositions[id]
		if !exists {
			continue
		}
		if previous == target {
			if transition, active := m.topologyPositionTransitions[id]; active && now.Sub(transition.started) < topologyMoveDuration {
				transitions[id] = transition
			}
			continue
		}
		from := previous
		if position, ok := current[id]; ok {
			from = position
		}
		transitions[id] = topologyPositionTransition{from: from, to: target, started: now}
	}
	m.topologyPositions = targets
	m.topologyPositionTransitions = transitions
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
	graphColumns := min(len(peerIDs), topologyMaxVisible) + 1
	if width < 68 || m.height < 24 || width < max(68, graphColumns*20) {
		return m.renderTopologyCompact(width, peerIDs)
	}

	start, visibleIDs := m.topologyVisiblePeerPage(peerIDs)
	end := start + len(visibleIDs)
	graphHeight := clamp(m.height-15, 9, 15)
	canvas := newTopologyCanvas(width, graphHeight, topologyASCII())
	nodes := topologyGraphNodes(&m, visibleIDs, now)
	positions := m.topologyDisplayedPositions(now)
	if len(positions) == 0 {
		positions = topologyLayout(canvas.width, canvas.height, nodes, m.topologyZoom)
	}
	edges := m.topologyEdgesAt(nodes, now)
	for _, edge := range edges {
		from, fromOK := positions[edge.from]
		to, toOK := positions[edge.to]
		if fromOK && toOK {
			tone, fade := m.topologyEdgeAppearance(edge, now)
			canvas.drawEdgeWithStyle(from, to, edge.kind, tone, fade, now, m.topologyEpoch)
		}
	}
	suffixes := topologySuffixes(m.peerIDs)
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
		labelWidth := topologyLabelWidth(position, positions, item.id, canvas.width)
		label := m.topologyNodeLabel(item, suffixes[item.id], labelWidth)
		canvas.drawLabel(position, label, labelWidth, tone)
	}
	canvas.drawIndicators()

	lines := []string{
		headingStyle.Render("NETWORK TOPOLOGY") + mutedStyle.Render(m.topologyCountsText(len(peerIDs))),
	}
	if len(peerIDs) == 0 {
		lines = append(lines, mutedStyle.Render("No other participants are known. Local identity is centered in the graph."))
	}
	lines = append(lines, canvas.render()...)
	lines = append(lines, mutedStyle.Render("Legend  ")+connectedStyle.Render("── Direct")+mutedStyle.Render("  ")+lipgloss.NewStyle().Foreground(colorBlue).Render("── Relay")+mutedStyle.Render("  ")+warningStyle.Render("┄┄ Recovery attempt")+mutedStyle.Render("  ··· route candidate only; no traffic forwarding"))
	if m.topologyAnimations && !m.topologyPaused && m.topologyHasActiveEdges(nodes) {
		lines = append(lines, mutedStyle.Render("Moving dots are decorative connection indicators; they do not represent packet traffic."))
	} else if m.topologyPaused {
		lines = append(lines, mutedStyle.Render("Animation paused · network snapshots and events continue updating."))
	}
	if len(peerIDs) > topologyMaxVisible {
		lines = append(lines, mutedStyle.Render(fmt.Sprintf("Showing participants %d–%d of %d · select peers with ↑/↓", start+1, end, len(peerIDs))))
	}
	lines = append(lines, m.renderTopologyDetails(width)...)
	return lines
}

func (m model) topologyCountsText(visible int) string {
	text := fmt.Sprintf("  %d known · %d connected · local view", m.participantCount(), m.connectedParticipantCount())
	if hidden := m.topologyHiddenInactiveCount(); hidden > 0 {
		text += fmt.Sprintf(" · %d inactive hidden", hidden)
	}
	if visible > topologyMaxVisible {
		text += " · ↑/↓ to page"
	}
	return text
}

func (m model) renderTopologyCompact(width int, peerIDs []peer.ID) []string {
	lines := []string{headingStyle.Render("NETWORK TOPOLOGY") + mutedStyle.Render(m.topologyCountsText(len(peerIDs))), mutedStyle.Render("Compact terminal view · widen to 68 columns and 24 rows for the graph.")}
	lines = append(lines, mutedStyle.Render("YOU  ")+brandStyle.Render("local node · "+topologyLocalAddress(m.status)))
	suffixes := topologySuffixes(m.peerIDs)
	if len(peerIDs) == 0 {
		lines = append(lines, mutedStyle.Render("No other participants are known."))
	} else {
		index := slices.Index(peerIDs, m.selectedTopology)
		if index < 0 {
			index = 0
		}
		start := visibleStart(index, len(peerIDs), min(6, max(1, m.height-12)))
		end := min(len(peerIDs), start+min(6, max(1, m.height-12)))
		for _, id := range peerIDs[start:end] {
			info := m.peers[id]
			state := topologyPeerState(info, m.peerRecords[id])
			style := topologyStyle(state)
			marker := " "
			if id == m.selectedTopology {
				marker = "›"
			}
			endpoint := topologyPeerEndpoint(info)
			lines = append(lines, style.Render(fmt.Sprintf("%s #%02d · %s  %s  %s  %s", marker, m.peerNums[id], suffixes[id], state, endpoint.address, topologyConnectionMeta(info, endpoint))))
		}
		if end < len(peerIDs) {
			lines = append(lines, mutedStyle.Render(fmt.Sprintf("↓ %d more known peers", len(peerIDs)-end)))
		}
	}
	lines = append(lines, m.renderTopologyDetails(width)...)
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
	for _, item := range nodes {
		if item.local || !topologyPeerHasActiveConnection(item.info) {
			continue
		}
		kind := "direct"
		if item.info.DirectConnections > 0 && item.info.RelayedConnections > 0 {
			kind = "mixed"
		} else if item.info.RelayedConnections > 0 || strings.EqualFold(item.info.ConnectionType, "relayed") {
			kind = "relay"
		}
		edge := topologyEdge{from: m.status.PeerID, to: item.id, kind: kind}
		if transition, ok := m.topologyTransitions[item.id]; ok && transition.to == item.state && transition.from != transition.to && now.Sub(transition.started) < 900*time.Millisecond {
			edge.transitionFrom = transition.from
			edge.transitionStart = transition.started
		}
		edges = append(edges, edge)
		activePairs[topologyPairKey(m.status.PeerID, item.id)] = struct{}{}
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

func topologyASCII() bool {
	return os.Getenv("PRNL_TUI_ASCII") == "1" || strings.EqualFold(os.Getenv("TERM"), "dumb")
}

func newTopologyCanvas(width, height int, ascii bool) topologyCanvas {
	canvas := topologyCanvas{width: max(1, width), height: max(1, height), ascii: ascii}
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
	count := len(nodes)
	spacing := math.Min(40, float64(width-4)/float64(max(1, count)))
	spacing *= math.Max(0.8, math.Min(1.2, 1+float64(zoom)*0.07))
	centerX := (width - 1) / 2
	centerY := clamp(height/3, 2, max(2, height-6))
	patterns := [][2]int{{1, -2}, {-1, -2}, {-2, 0}, {2, 0}}
	if height >= 12 {
		centerY = clamp(height/2, 2, max(2, height-8))
		patterns = [][2]int{{1, -2}, {-1, -2}, {-2, 2}, {2, 2}}
	}
	positions[nodes[0].id] = topologyPoint{x: centerX, y: centerY}
	for index, item := range nodes[1:] {
		offset := patterns[index%len(patterns)]
		x := clamp(int(math.Round(float64(centerX)+float64(offset[0])*spacing)), 2, max(2, width-3))
		y := clamp(centerY+offset[1], 0, max(0, height-1))
		positions[item.id] = topologyPoint{x: x, y: y}
	}
	return positions
}

func (c *topologyCanvas) drawEdge(from, to topologyPoint, kind string, now, epoch time.Time) {
	c.drawEdgeWithStyle(from, to, kind, c.edgeTone(kind), 0, now, epoch)
}

func (c *topologyCanvas) drawEdgeWithStyle(from, to topologyPoint, kind, tone string, fade float64, now, epoch time.Time) {
	if c.ascii {
		points := topologyLine(from, to)
		for i, point := range points {
			if i == 0 || i == len(points)-1 {
				continue
			}
			if fade > 0 && float64((i*37)%17)/17 < fade {
				continue
			}
			if kind == "candidate" || kind == "stale" {
				if i%2 == 0 {
					continue
				}
				c.put(point.x, point.y, '.', topologyMutedHex)
			} else if kind == "recovery" {
				if (i+int(now.Sub(epoch)/(80*time.Millisecond)))%3 == 0 {
					c.put(point.x, point.y, '-', topologyAmberHex)
				}
			} else {
				glyph := c.lineGlyph(from, to)
				if glyph == '/' {
					if i%2 == 0 {
						continue
					}
					glyph = '.'
				}
				c.put(point.x, point.y, glyph, tone)
			}
		}
		if fade == 0 {
			c.drawMovingIndicators(points, kind, tone, now, epoch, true)
		}
		return
	}
	pixels := topologyPixelLine(from, to)
	if len(pixels) == 0 {
		return
	}
	for i, point := range pixels {
		if i == 0 || i == len(pixels)-1 {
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
	if fade == 0 {
		c.drawMovingIndicators(pixels, kind, tone, now, epoch, false)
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

func topologyPixelLine(from, to topologyPoint) []topologyPoint {
	fromX, fromY := from.x*2+1, from.y*4+2
	toX, toY := to.x*2+1, to.y*4+2
	dx, dy := float64(toX-fromX), float64(toY-fromY)
	norm := math.Sqrt(dx*dx/(6.5*6.5) + dy*dy/(6.5*6.5))
	if norm > 0 {
		t := 1 / norm
		from = topologyPoint{x: int(math.Round(float64(fromX) + dx*t)), y: int(math.Round(float64(fromY) + dy*t))}
		to = topologyPoint{x: int(math.Round(float64(toX) - dx*t)), y: int(math.Round(float64(toY) - dy*t))}
	} else {
		return nil
	}
	return topologyLine(from, to)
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
		c.clearRect(center.x-1, center.y-1, 3, 3)
		c.blockRect(center.x-1, center.y-1, 3, 3)
		marker := 'o'
		if item.local {
			marker = '@'
		}
		c.put(center.x, center.y, marker, tone)
		return
	}
	// Mask line pixels inside the node before drawing its border and marker.
	c.clearRect(center.x-3, center.y-2, 7, 5)
	c.blockRect(center.x-3, center.y-2, 7, 5)
	centerX, centerY := center.x*2+1, center.y*4+2
	if item.pulse > 0 {
		radius := 6.5 + 2*item.pulse
		pulseTone := blendHex(tone, "#FFFFFF", item.pulse*0.65)
		for step := 0; step < 48; step++ {
			angle := float64(step) * math.Pi / 24
			x := centerX + int(math.Round(radius*math.Cos(angle)))
			y := centerY + int(math.Round(radius*math.Sin(angle)))
			c.putPixel(x, y, pulseTone)
		}
	}
	for step := 0; step < 48; step++ {
		angle := float64(step) * math.Pi / 24
		x := centerX + int(math.Round(6.5*math.Cos(angle)))
		y := centerY + int(math.Round(6.5*math.Sin(angle)))
		c.putPixel(x, y, tone)
	}
	marker := '●'
	if item.state == "historical" || item.state == "known" || item.state == "indirect" {
		marker = '○'
	}
	if item.local {
		marker = '◆'
	}
	c.put(center.x, center.y, marker, tone)
}

func (c *topologyCanvas) drawLabel(center topologyPoint, lines [3]string, width int, tone string) {
	startX := center.x - width/2
	startY := center.y + 3
	if startY+len(lines) > c.height {
		startY = center.y - 5
	}
	// Clear the whole label area so connection lines cannot show through spaces.
	c.clearRect(startX, startY, width, len(lines))
	c.blockRect(startX, startY, width, len(lines))
	for row, line := range lines {
		c.putText(startX, startY+row, padTopology(line, width), tone)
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
			lines = append(lines, "Peer ID  "+truncateText(m.status.PeerID.String(), max(8, width-12))+" · Enter for details")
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
		lines = append(lines, "Peer ID  "+truncateText(m.selectedTopology.String(), max(8, width-12)), fmt.Sprintf("Path     %s · %s · RTT %s", state, topologyTransport(info), rttText(info.RTT)))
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
			lines = append(lines, fmt.Sprintf("Connection       %s · %s · %s · open %s", connection.ConnectionType, connection.Transport, connection.Direction, age))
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
