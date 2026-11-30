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
	topologyMaxVisible   = 9
	topologyBoxWidth     = 14
	topologyBoxHeight    = 4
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
}

type topologyEdge struct {
	from peer.ID
	to   peer.ID
	kind string
}

type topologyPoint struct {
	x int
	y int
}

type topologyCell struct {
	glyph rune
	tone  string
}

type topologyCanvas struct {
	width  int
	height int
	cells  [][]topologyCell
	ascii  bool
}

var topologySlots = [...]struct{ x, y float64 }{
	{-0.75, -1}, {-0.25, -1}, {0.25, -1}, {0.75, -1},
	{-0.96, 0}, {0.96, 0}, {-0.75, 1}, {-0.25, 1}, {0.25, 1},
}

func (m *model) topologyTickCmd() tea.Cmd {
	if m.topologyTickPending || !m.topologyAnimations || m.topologyPaused || m.activeTab != tabTopology || !m.topologyNeedsAnimation(time.Now()) {
		return nil
	}
	m.topologyTickPending = true
	return tea.Tick(topologyTickInterval, func(time.Time) tea.Msg { return topologyTickMsg{} })
}

func (m *model) topologyNeedsAnimation(now time.Time) bool {
	for _, info := range m.peers {
		if info.Connected || info.Recovery.CurrentStrategy != "" {
			return true
		}
	}
	for _, transition := range m.topologyTransitions {
		if now.Sub(transition.started) < 900*time.Millisecond {
			return true
		}
	}
	return false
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
	now := time.Now()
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
	if info.Connected {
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

func (m *model) topologyPeerIDs() []peer.ID {
	ids := make([]peer.ID, 0, len(m.peerIDs))
	for _, id := range m.peerIDs {
		info := m.peers[id]
		if !m.topologyShowHistory && !info.Connected && info.Recovery.CurrentStrategy == "" && info.Recovery.NextAttempt.IsZero() {
			continue
		}
		ids = append(ids, id)
	}
	return ids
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
	m.ensureTopologySelection()
	peerIDs := m.topologyPeerIDs()
	if width < 68 || m.height < 24 {
		return m.renderTopologyCompact(width, peerIDs)
	}

	selectionIndex := slices.Index(peerIDs, m.selectedTopology)
	if selectionIndex < 0 {
		selectionIndex = 0
	}
	page := 0
	if selectionIndex > 0 {
		page = selectionIndex / topologyMaxVisible
	}
	start := page * topologyMaxVisible
	end := min(len(peerIDs), start+topologyMaxVisible)
	visibleIDs := peerIDs[start:end]
	graphHeight := clamp(m.height-12, 12, 16)
	canvas := newTopologyCanvas(width, graphHeight, topologyASCII())

	nodes := make([]topologyNode, 0, len(visibleIDs)+1)
	nodes = append(nodes, topologyNode{id: m.status.PeerID, local: true, selected: m.selectedTopology == m.status.PeerID, state: "local"})
	for _, id := range visibleIDs {
		info := m.peers[id]
		record := m.peerRecords[id]
		nodes = append(nodes, topologyNode{id: id, number: m.peerNums[id], info: info, record: record, state: topologyPeerState(info, record), selected: m.selectedTopology == id})
	}

	positions := topologyLayout(canvas.width, canvas.height, nodes, m.topologyZoom)
	edges := m.topologyEdges(nodes)
	for _, edge := range edges {
		from, fromOK := positions[edge.from]
		to, toOK := positions[edge.to]
		if fromOK && toOK {
			canvas.drawEdge(from, to, edge.kind, m.topologyFrame)
		}
	}
	for _, item := range nodes {
		position, ok := positions[item.id]
		if !ok {
			continue
		}
		canvas.drawNode(position, item, m.topologyNodeTone(item, time.Now()))
	}

	lines := []string{
		headingStyle.Render("NETWORK TOPOLOGY") + mutedStyle.Render(fmt.Sprintf("  %d known · %d connected · local view", len(peerIDs), m.connectedParticipantCount())),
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

func (m model) renderTopologyCompact(width int, peerIDs []peer.ID) []string {
	lines := []string{headingStyle.Render("NETWORK TOPOLOGY") + mutedStyle.Render(fmt.Sprintf("  %d known · %d connected", len(peerIDs), m.connectedParticipantCount())), mutedStyle.Render("Compact terminal view · widen to 68 columns and 24 rows for the graph.")}
	lines = append(lines, mutedStyle.Render("YOU  ")+brandStyle.Render(shortID(m.status.PeerID))+mutedStyle.Render("  local node"))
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
			lines = append(lines, style.Render(fmt.Sprintf("%s %02d  %-8s  %s  %s", marker, m.peerNums[id], shortID(id), state, topologyTransport(info))))
		}
		if end < len(peerIDs) {
			lines = append(lines, mutedStyle.Render(fmt.Sprintf("↓ %d more known peers", len(peerIDs)-end)))
		}
	}
	lines = append(lines, m.renderTopologyDetails(width)...)
	return lines
}

func (m model) topologyEdges(nodes []topologyNode) []topologyEdge {
	visible := make(map[peer.ID]struct{}, len(nodes))
	for _, item := range nodes {
		visible[item.id] = struct{}{}
	}
	edges := make([]topologyEdge, 0, len(nodes)+len(m.status.Routes))
	activePairs := make(map[string]struct{})
	for _, item := range nodes {
		if item.local || !item.info.Connected {
			continue
		}
		kind := "direct"
		if item.info.DirectConnections > 0 && item.info.RelayedConnections > 0 {
			kind = "mixed"
		} else if item.info.RelayedConnections > 0 || strings.EqualFold(item.info.ConnectionType, "relayed") {
			kind = "relay"
		}
		edges = append(edges, topologyEdge{from: m.status.PeerID, to: item.id, kind: kind})
		activePairs[topologyPairKey(m.status.PeerID, item.id)] = struct{}{}
	}
	for _, item := range nodes {
		if item.local || item.info.Connected || item.info.Recovery.CurrentStrategy == "" {
			continue
		}
		edges = append(edges, topologyEdge{from: m.status.PeerID, to: item.id, kind: "recovery"})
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

func topologyPairKey(a, b peer.ID) string {
	if a > b {
		a, b = b, a
	}
	return a.String() + "|" + b.String()
}

func (m model) topologyHasActiveEdges(nodes []topologyNode) bool {
	for _, item := range nodes {
		if !item.local && item.info.Connected {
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
	for y := range canvas.cells {
		canvas.cells[y] = make([]topologyCell, canvas.width)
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
	center := topologyPoint{x: width / 2, y: height / 2}
	positions[nodes[0].id] = center
	scale := math.Max(0.55, math.Min(1.2, 1+float64(zoom)*0.09))
	radiusX := math.Max(1, float64(width-topologyBoxWidth)/2-1) * scale
	radiusY := math.Max(1, float64(height-topologyBoxHeight)/2) * scale
	for i, item := range nodes[1:] {
		slot := topologySlots[i%len(topologySlots)]
		point := topologyPoint{x: center.x + int(math.Round(slot.x*radiusX)), y: center.y + int(math.Round(slot.y*radiusY))}
		point.x = clamp(point.x, topologyBoxWidth/2, width-topologyBoxWidth/2-1)
		point.y = clamp(point.y, topologyBoxHeight/2, height-topologyBoxHeight/2-1)
		positions[item.id] = point
	}
	return positions
}

func (c *topologyCanvas) drawEdge(from, to topologyPoint, kind string, frame int) {
	points := topologyLine(from, to)
	if len(points) == 0 {
		return
	}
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
	for i, point := range points {
		if i == 0 || i == len(points)-1 {
			continue
		}
		glyph := c.lineGlyph(from, to)
		if kind == "recovery" {
			if (i+frame)%2 == 0 {
				continue
			}
			glyph = '┄'
			if c.ascii {
				glyph = '-'
			}
		} else if kind == "candidate" || kind == "stale" {
			if i%2 == 0 {
				continue
			}
			glyph = '·'
			if c.ascii {
				glyph = '.'
			}
		}
		c.put(point.x, point.y, glyph, tone)
	}
	if (kind == "direct" || kind == "relay" || kind == "mixed") && len(points) > 4 {
		point := points[1+(frame%max(1, len(points)-2))]
		glyph := '•'
		if c.ascii {
			glyph = '*'
		}
		c.put(point.x, point.y, glyph, tone)
	}
}

func (c *topologyCanvas) lineGlyph(from, to topologyPoint) rune {
	dx, dy := to.x-from.x, to.y-from.y
	if dy == 0 {
		if c.ascii {
			return '-'
		}
		return '─'
	}
	if dx == 0 {
		if c.ascii {
			return '|'
		}
		return '│'
	}
	if c.ascii {
		return '/'
	}
	if (dx < 0) == (dy < 0) {
		return '╲'
	}
	return '╱'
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

func (c *topologyCanvas) drawNode(center topologyPoint, item topologyNode, tone string) {
	x0 := center.x - topologyBoxWidth/2
	y0 := center.y - topologyBoxHeight/2
	borderTone := tone
	if item.selected {
		borderTone = topologyAccentHex
	}
	if c.ascii {
		c.putText(x0, y0, "+------------+", borderTone)
		c.putText(x0, y0+1, "|            |", borderTone)
		c.putText(x0, y0+2, "|            |", borderTone)
		c.putText(x0, y0+3, "+------------+", borderTone)
	} else {
		c.putText(x0, y0, "╭────────────╮", borderTone)
		c.putText(x0, y0+1, "│            │", borderTone)
		c.putText(x0, y0+2, "│            │", borderTone)
		c.putText(x0, y0+3, "╰────────────╯", borderTone)
	}
	identity, status := "", ""
	if item.local {
		identity, status = "YOU · local", "active"
	} else {
		identity = fmt.Sprintf("%02d", item.number)
		if slices.Contains(item.record.Roles, "bootstrap") {
			identity += " B"
		} else if item.info.Bootstrap {
			identity += " E"
		}
		short := item.id.String()
		if len(short) > 7 {
			short = short[:7]
		}
		identity += " " + short
		status = topologyCompactState(item.state)
		transport := topologyTransport(item.info)
		if transport != "unknown" {
			status += " " + transport
		}
		if item.info.RTT > 0 {
			status += " " + compactDuration(item.info.RTT)
		}
	}
	c.putText(x0+1, y0+1, padTopology(identity, 12), borderTone)
	c.putText(x0+1, y0+2, padTopology(status, 12), borderTone)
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

func padTopology(value string, width int) string {
	value = truncateText(value, width)
	return value + strings.Repeat(" ", max(0, width-lipgloss.Width(value)))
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
		for x := 0; x < len(row); {
			tone := row[x].tone
			var run strings.Builder
			for x < len(row) && row[x].tone == tone {
				run.WriteRune(row[x].glyph)
				x++
			}
			line.WriteString(lipgloss.NewStyle().Foreground(lipgloss.Color(tone)).Render(run.String()))
		}
		lines[y] = strings.TrimRight(line.String(), " ")
	}
	return lines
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
