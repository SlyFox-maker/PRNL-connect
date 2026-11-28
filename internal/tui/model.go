// Package tui provides the interactive terminal dashboard for Pornaul.
package tui

import (
	"context"
	"errors"
	"fmt"
	"net"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/multiformats/go-multiaddr"
	"github.com/pornaul/pornaul/internal/config"
	"github.com/pornaul/pornaul/internal/node"
)

const (
	maxEventHistory  = 50
	maxOutputHistory = 24
	refreshInterval  = time.Second
	pingTimeout      = 10 * time.Second
)

var (
	ansiEscapePattern = regexp.MustCompile(`\x1b\[[0-?]*[ -/]*[@-~]`)
	colorAccent       = lipgloss.Color("#54D6C5")
	colorBlue         = lipgloss.Color("#82B7FF")
	colorText         = lipgloss.Color("#E6EDF5")
	colorMuted        = lipgloss.Color("#8796A8")
	colorGreen        = lipgloss.Color("#72D6A0")
	colorAmber        = lipgloss.Color("#F0BD73")
	colorRed          = lipgloss.Color("#F0808A")
	colorLine         = lipgloss.Color("#354253")

	brandStyle        = lipgloss.NewStyle().Bold(true).Foreground(colorAccent)
	mutedStyle        = lipgloss.NewStyle().Foreground(colorMuted)
	headingStyle      = lipgloss.NewStyle().Bold(true).Foreground(colorBlue)
	connectedStyle    = lipgloss.NewStyle().Bold(true).Foreground(colorGreen)
	disconnectedStyle = lipgloss.NewStyle().Foreground(colorMuted)
	warningStyle      = lipgloss.NewStyle().Foreground(colorAmber)
	errorStyle        = lipgloss.NewStyle().Foreground(colorRed)
	borderStyle       = lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).BorderForeground(colorLine).Padding(0, 1)
	inputStyle        = lipgloss.NewStyle().Border(lipgloss.NormalBorder(), true, false, false, false).BorderForeground(colorLine).PaddingTop(1)
	activeFieldStyle  = lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).BorderForeground(colorAccent).Padding(0, 1)
)

type core interface {
	Snapshot() node.Snapshot
	Events() <-chan node.Event
	Ping(context.Context, peer.ID) (time.Duration, error)
	Connect(context.Context, peer.ID) error
	AddEntryPoint(context.Context, string) error
	EnableRole(context.Context, string) error
	DisableRole(context.Context, string) error
}

type networkEventMsg struct{ event node.Event }
type tickMsg struct{}
type pingResultMsg struct {
	peerID peer.ID
	rtt    time.Duration
	err    error
}
type connectResultMsg struct {
	peerID peer.ID
	err    error
}
type entryResultMsg struct {
	address string
	err     error
}
type roleResultMsg struct {
	enabled bool
	err     error
}
type tab int

const (
	tabOverview tab = iota
	tabPeers
	tabRoutes
	tabDHT
	tabEvents
	tabSettings
	tabCount
)

var tabNames = [...]string{"Overview", "Peers", "Routes", "DHT", "Events", "Settings"}

type peerRow struct {
	info  node.PeerSummary
	index int
}

type model struct {
	ctx                    context.Context
	core                   core
	clipboard              clipboardService
	version                string
	settings               config.Config
	width                  int
	height                 int
	input                  textField
	commandMode            bool
	pasteRequestID         uint64
	showHelp               bool
	returnToMenu           bool
	activeTab              tab
	focusTabs              bool
	selectedPeer           peer.ID
	selectedDHT            peer.ID
	selectedRoute          string
	detailRoute            string
	detailScroll           int
	selectedSetting        int
	rolePending            bool
	selectedEvent          int
	selectedAddress        int
	selectedAddressValue   string
	detailPeer             peer.ID
	output                 []string
	events                 []string
	peerIDs                []peer.ID
	peerNums               map[peer.ID]int
	peers                  map[peer.ID]node.PeerSummary
	peerRecords            map[peer.ID]node.PeerRecord
	status                 node.Snapshot
	bootstrapEverConnected bool
	bootstrapFailed        bool
}

// ErrReturnToWizard signals that a running node was stopped and the startup wizard should reopen.
var ErrReturnToWizard = errors.New("return to startup wizard")

// Run starts the Bubble Tea dashboard and returns when the user exits or ctx is cancelled.
func Run(ctx context.Context, networkCore core, version string, settings ...config.Config) error {
	if ctx == nil {
		ctx = context.Background()
	}
	modelCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	m := newModel(modelCtx, networkCore, version, settings...)
	p := tea.NewProgram(m, tea.WithContext(modelCtx))
	final, err := p.Run()
	if err == nil {
		switch value := final.(type) {
		case model:
			if value.returnToMenu {
				return ErrReturnToWizard
			}
		case *model:
			if value.returnToMenu {
				return ErrReturnToWizard
			}
		}
	}
	if errors.Is(err, tea.ErrProgramKilled) && ctx.Err() != nil {
		return nil
	}
	return err
}

func newModel(ctx context.Context, networkCore core, version string, settings ...config.Config) model {
	m := model{
		ctx:         ctx,
		core:        networkCore,
		clipboard:   systemClipboard{},
		version:     version,
		peerNums:    make(map[peer.ID]int),
		peers:       make(map[peer.ID]node.PeerSummary),
		peerRecords: make(map[peer.ID]node.PeerRecord),
	}
	if len(settings) > 0 {
		m.settings = settings[0]
	}
	m.refresh()
	return m
}

func (m model) Init() tea.Cmd {
	return tea.Batch(waitNetworkEvent(m.ctx, m.core.Events()), refreshAfter(refreshInterval))
}

func (m model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		return m, nil
	case tea.KeyPressMsg:
		return m.handleKey(msg)
	case tea.PasteMsg:
		if m.commandMode {
			m.input.Insert(msg.Content)
		}
		return m, nil
	case clipboardPasteResultMsg:
		if m.commandMode && msg.requestID == m.pasteRequestID {
			if msg.err != nil {
				m.addOutput(errorStyle.Render("Paste failed: " + msg.err.Error()))
			} else {
				m.input.Insert(msg.text)
			}
		}
		return m, nil
	case clipboardCopyResultMsg:
		if msg.err != nil {
			m.addOutput(errorStyle.Render("Copy failed: " + msg.err.Error()))
		} else {
			m.addOutput(connectedStyle.Render("Copied to system clipboard via " + msg.method + ": " + msg.address))
		}
		return m, nil
	case networkEventMsg:
		m.handleNetworkEvent(msg.event)
		return m, waitNetworkEvent(m.ctx, m.core.Events())
	case tickMsg:
		m.refresh()
		return m, refreshAfter(refreshInterval)
	case pingResultMsg:
		m.applyPingResult(msg)
		return m, nil
	case connectResultMsg:
		m.applyConnectResult(msg)
		return m, nil
	case entryResultMsg:
		m.applyEntryResult(msg)
		return m, nil
	case roleResultMsg:
		m.rolePending = false
		if msg.err != nil {
			m.addOutput(errorStyle.Render("Bootstrap role change failed: " + msg.err.Error()))
		} else {
			m.addOutput(connectedStyle.Render("Bootstrap role updated."))
			m.refresh()
		}
		return m, nil
	}
	return m, nil
}

func (m model) View() tea.View {
	if m.width <= 0 {
		m.width = 100
	}
	if m.height <= 0 {
		m.height = 30
	}
	width := max(16, m.width-2)
	lines := make([]string, 0, m.height)
	lines = append(lines, m.renderHeader(width)...)
	lines = append(lines, m.renderTabs(width)...)
	switch {
	case m.showHelp:
		lines = append(lines, m.renderHelp(width)...)
	case m.detailPeer != "":
		lines = append(lines, visibleDetail(m.renderPeerDetails(width, m.detailPeer), m.detailScroll, max(1, m.height-10))...)
	case m.detailRoute != "":
		lines = append(lines, visibleDetail(m.renderRouteDetails(width, m.detailRoute), m.detailScroll, max(1, m.height-10))...)
	default:
		switch m.activeTab {
		case tabOverview:
			lines = append(lines, m.renderOverview(width)...)
		case tabPeers:
			lines = append(lines, m.renderPeerTable(width)...)
		case tabRoutes:
			lines = append(lines, m.renderRoutes(width)...)
		case tabDHT:
			lines = append(lines, m.renderDHT(width)...)
		case tabEvents:
			lines = append(lines, m.renderEventList(width)...)
		case tabSettings:
			lines = append(lines, m.renderSettings(width)...)
		}
	}
	lines = append(lines, m.renderOutput(width)...)
	if m.commandMode {
		lines = append(lines, inputStyle.Width(width).Render(m.renderInput(width)))
	}
	lines = append(lines, m.renderFooter(width))
	content := trimView(strings.Join(lines, "\n"), m.height)
	viewLines := strings.Split(content, "\n")
	for i := range viewLines {
		if lipgloss.Width(viewLines[i]) > width {
			viewLines[i] = truncateStyled(viewLines[i], width)
		}
	}
	content = strings.Join(viewLines, "\n")
	v := tea.NewView(content)
	v.AltScreen = true
	return v
}

func (m *model) handleKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	key := msg.Key()
	if m.showHelp {
		if key.Code == tea.KeyEscape || key.Code == tea.KeyEnter || key.Text == "?" {
			m.showHelp = false
		}
		return *m, nil
	}
	if m.detailPeer != "" || m.detailRoute != "" {
		if key.Code == tea.KeyEscape {
			m.detailPeer = ""
			m.detailRoute = ""
			m.detailScroll = 0
			return *m, nil
		}
		switch key.Code {
		case tea.KeyUp:
			m.detailScroll = max(0, m.detailScroll-1)
		case tea.KeyDown:
			m.detailScroll++
		case tea.KeyPgUp:
			m.detailScroll = max(0, m.detailScroll-m.pageSize())
		case tea.KeyPgDown:
			m.detailScroll += m.pageSize()
		}
		if m.detailPeer != "" {
			return m.handlePeerAction(key, m.detailPeer)
		}
		return *m, nil
	}
	if m.commandMode {
		if clipboardPasteKey(key) {
			m.pasteRequestID++
			return *m, pasteClipboardCmd(m.ctx, m.clipboard, m.pasteRequestID)
		}
		switch {
		case key.Code == tea.KeyEscape:
			m.commandMode = false
			m.pasteRequestID++
			m.input.Set("")
		case key.Code == tea.KeyEnter || key.Code == tea.KeyReturn:
			cmd := m.submit()
			m.commandMode = false
			m.pasteRequestID++
			return *m, cmd
		default:
			m.input.Key(key)
		}
		return *m, nil
	}
	switch {
	case key.Mod.Contains(tea.ModCtrl) && (key.Code == 'c' || key.Code == 'd'):
		return *m, tea.Quit
	case key.Code == tea.KeyEscape:
		m.focusTabs = false
	case key.Code == tea.KeyTab:
		m.focusTabs = !m.focusTabs
	case key.Code == tea.KeyLeft:
		m.setTab(m.activeTab - 1)
	case key.Code == tea.KeyRight:
		m.setTab(m.activeTab + 1)
	case key.Code == tea.KeyUp:
		if key.Mod.Contains(tea.ModShift) {
			m.focusTabs = true
		} else {
			m.moveSelection(-1)
		}
	case key.Code == tea.KeyDown:
		if key.Mod.Contains(tea.ModShift) {
			m.focusTabs = false
		} else {
			m.moveSelection(1)
		}
	case key.Code == tea.KeyPgUp:
		m.moveSelection(-m.pageSize())
	case key.Code == tea.KeyPgDown:
		m.moveSelection(m.pageSize())
	case key.Code == tea.KeyEnter || key.Code == tea.KeyReturn:
		if m.activeTab == tabPeers && m.selectedPeer != "" {
			m.detailPeer = m.selectedPeer
			m.detailScroll = 0
		} else if m.activeTab == tabRoutes && m.selectedRoute != "" {
			m.detailRoute = m.selectedRoute
			m.detailScroll = 0
		} else if m.activeTab == tabDHT && m.selectedDHT != "" {
			m.detailPeer = m.selectedDHT
			m.detailScroll = 0
		} else if m.activeTab == tabSettings {
			return *m, m.toggleSelectedRole()
		}
	case key.Text == "?":
		m.showHelp = true
	case key.Text == ":":
		m.commandMode = true
		m.pasteRequestID++
		m.input.Set("")
	case strings.EqualFold(key.Text, "p"):
		if m.activeTab == tabPeers && m.selectedPeer != "" {
			m.addOutput("Pinging " + m.selectedPeer.String() + "…")
			return *m, m.pingCommand(m.selectedPeer)
		}
	case strings.EqualFold(key.Text, "a"):
		return *m, m.pingAllCommand()
	case strings.EqualFold(key.Text, "c"):
		if m.activeTab == tabPeers && m.selectedPeer != "" {
			return *m, m.connectCommand(m.selectedPeer)
		}
	case strings.EqualFold(key.Text, "y"):
		if m.activeTab == tabOverview && m.status.Mode == "bootstrap" && len(m.status.ListenAddresses) > 0 {
			address := m.status.ListenAddresses[clamp(m.selectedAddress, 0, len(m.status.ListenAddresses)-1)]
			m.addOutput("Copying selected address…")
			return *m, copyClipboardCmd(m.ctx, m.clipboard, address)
		}
	case strings.EqualFold(key.Text, "m"):
		m.returnToMenu = true
		return *m, tea.Quit
	case strings.EqualFold(key.Text, "q"):
		return *m, tea.Quit
	}
	return *m, nil
}

func (m *model) handlePeerAction(key tea.Key, id peer.ID) (tea.Model, tea.Cmd) {
	switch {
	case strings.EqualFold(key.Text, "p"):
		return *m, m.pingCommand(id)
	case strings.EqualFold(key.Text, "c"):
		return *m, m.connectCommand(id)
	case strings.EqualFold(key.Text, "y"):
		if info, ok := m.peers[id]; ok && len(info.Addresses) > 0 {
			return *m, copyClipboardCmd(m.ctx, m.clipboard, info.Addresses[0])
		}
	}
	return *m, nil
}

func (m model) pageSize() int { return max(1, m.height-12) }

func (m *model) setTab(next tab) {
	if next < 0 {
		next = tabCount - 1
	}
	if next >= tabCount {
		next = 0
	}
	m.activeTab = next
	m.focusTabs = false
}

func (m *model) moveSelection(delta int) {
	switch m.activeTab {
	case tabOverview:
		if m.status.Mode == "bootstrap" && len(m.status.ListenAddresses) > 0 {
			m.selectedAddress = clamp(m.selectedAddress+delta, 0, len(m.status.ListenAddresses)-1)
			m.selectedAddressValue = m.status.ListenAddresses[m.selectedAddress]
		}
	case tabPeers:
		if len(m.peerIDs) == 0 {
			return
		}
		index := clamp(m.peerIndex(m.selectedPeer)+delta, 0, len(m.peerIDs)-1)
		m.selectedPeer = m.peerIDs[index]
	case tabRoutes:
		if len(m.status.Routes) == 0 {
			return
		}
		index := clamp(m.routeIndex(m.selectedRoute)+delta, 0, len(m.status.Routes)-1)
		m.selectedRoute = routeKey(m.status.Routes[index].Route)
	case tabDHT:
		if len(m.status.RoutingPeers) == 0 {
			return
		}
		index := clamp(peerIndexIn(m.status.RoutingPeers, m.selectedDHT)+delta, 0, len(m.status.RoutingPeers)-1)
		m.selectedDHT = m.status.RoutingPeers[index]
	case tabEvents:
		if len(m.events) > 0 {
			m.selectedEvent = clamp(m.selectedEvent+delta, 0, len(m.events)-1)
		}
	case tabSettings:
		m.selectedSetting = clamp(m.selectedSetting+delta, 0, 1)
	}
}

func (m *model) submit() tea.Cmd {
	line := strings.TrimSpace(m.input.String())
	m.input.Set("")
	if line == "" {
		return nil
	}
	parts := strings.Fields(line)
	command := strings.ToLower(parts[0])
	args := parts[1:]
	if command != "clear" {
		m.addOutput(mutedStyle.Render("› ") + line)
	}
	switch command {
	case "help":
		if len(args) != 0 {
			m.addOutput(errorStyle.Render("Usage: help"))
			return nil
		}
		m.addOutput("help · status · peers · connections · peer <number|id> · ping <number|id|all>")
		m.addOutput("connect <full-multiaddress> · dht · clear · exit. Peer numbers stay stable for this session.")
	case "status":
		if len(args) != 0 {
			m.addOutput(errorStyle.Render("Usage: status"))
			return nil
		}
		m.refresh()
		m.addOutput("Peer ID: " + m.status.PeerID.String())
		m.addOutput("Mode: " + m.status.Mode + " · Bootstrap: " + m.bootstrapStatus())
		m.addOutput(fmt.Sprintf("Participants: %d known · %d connected · %d DHT routes", m.participantCount(), m.connectedParticipantCount(), len(m.status.RoutingPeers)))
		m.addOutput(fmt.Sprintf("Recovery: %s · %d candidates", m.status.Recovery.State, m.status.Recovery.Candidates))
		if m.status.Recovery.LastError != "" {
			m.addOutput("Last recovery error: " + m.status.Recovery.LastError)
		}
		for _, address := range m.status.ListenAddresses {
			m.addOutput("Listen: " + address)
		}
	case "peers":
		if len(args) != 0 {
			m.addOutput(errorStyle.Render("Usage: peers"))
			return nil
		}
		m.refresh()
		if m.participantCount() == 0 {
			m.addOutput("No participants discovered yet.")
			return nil
		}
		for _, row := range m.peerRows() {
			state := "disconnected"
			if row.info.Connected {
				state = "connected"
			}
			m.addOutput(fmt.Sprintf("%d  %s  %s  %s", row.index, shortID(row.info.PeerID), state, preferredAddress(row.info.Addresses)))
		}
	case "connections":
		if len(args) != 0 {
			m.addOutput(errorStyle.Render("Usage: connections"))
			return nil
		}
		m.refresh()
		connected := 0
		for _, row := range m.peerRows() {
			if !row.info.Connected {
				continue
			}
			connected++
			m.addOutput(fmt.Sprintf("%d  %s  %s", row.index, row.info.PeerID, preferredAddress(row.info.Addresses)))
		}
		if connected == 0 {
			m.addOutput("No active participant connections.")
		}
	case "peer":
		if len(args) != 1 {
			m.addOutput(errorStyle.Render("Usage: peer <number|peer-id>"))
			return nil
		}
		id, err := m.resolvePeer(args[0])
		if err != nil {
			m.addOutput(errorStyle.Render(err.Error()))
			return nil
		}
		info, ok := m.peers[id]
		if !ok {
			m.addOutput(errorStyle.Render("Peer is not currently known."))
			return nil
		}
		m.addOutput(fmt.Sprintf("Peer ID: %s", id))
		m.addOutput("Status: " + connectionStatus(info.Connected))
		m.addOutput("RTT: " + durationString(info.RTT))
		m.addOutput("Last activity: " + activityString(info.LastActivity))
		if len(info.Addresses) == 0 {
			m.addOutput("Known addresses: none")
		}
		for _, address := range info.Addresses {
			m.addOutput("Address: " + address)
		}
	case "ping":
		if len(args) != 1 {
			m.addOutput(errorStyle.Render("Usage: ping <number|peer-id|all>"))
			return nil
		}
		m.refresh()
		if strings.EqualFold(args[0], "all") {
			var commands []tea.Cmd
			for _, row := range m.peerRows() {
				if row.info.Connected {
					m.addOutput("Pinging " + row.info.PeerID.String() + "…")
					commands = append(commands, m.pingCommand(row.info.PeerID))
				}
			}
			if len(commands) == 0 {
				m.addOutput("No connected participants to ping.")
			}
			return tea.Batch(commands...)
		}
		id, err := m.resolvePeer(args[0])
		if err != nil {
			m.addOutput(errorStyle.Render(err.Error()))
			return nil
		}
		m.addOutput("Pinging " + id.String() + "…")
		return m.pingCommand(id)
	case "connect":
		if len(args) != 1 {
			m.addOutput(errorStyle.Render("Usage: connect <full-multiaddress-with-peer-id>"))
			return nil
		}
		address := args[0]
		m.addOutput("Adding entry point and connecting…")
		return func() tea.Msg {
			ctx, cancel := context.WithTimeout(m.ctx, pingTimeout)
			defer cancel()
			return entryResultMsg{address: address, err: m.core.AddEntryPoint(ctx, address)}
		}
	case "dht":
		if len(args) != 0 {
			m.addOutput(errorStyle.Render("Usage: dht"))
			return nil
		}
		m.refresh()
		m.addOutput(fmt.Sprintf("Routing table: %d peer(s)", len(m.status.RoutingPeers)))
		for _, id := range m.status.RoutingPeers {
			m.addOutput(id.String())
		}
	case "clear":
		if len(args) != 0 {
			m.addOutput(errorStyle.Render("Usage: clear"))
			return nil
		}
		m.output = nil
		m.events = nil
	case "exit", "quit":
		if len(args) != 0 {
			m.addOutput(errorStyle.Render("Usage: exit"))
			return nil
		}
		return tea.Quit
	default:
		m.addOutput(errorStyle.Render("Unknown command. Type help to see available commands."))
	}
	return nil
}

func (m *model) pingCommand(id peer.ID) tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(m.ctx, pingTimeout)
		defer cancel()
		rtt, err := m.core.Ping(ctx, id)
		return pingResultMsg{peerID: id, rtt: rtt, err: err}
	}
}

func (m *model) pingAllCommand() tea.Cmd {
	commands := make([]tea.Cmd, 0)
	for _, id := range m.peerIDs {
		if info := m.peers[id]; info.Connected {
			m.addOutput("Pinging " + id.String() + "…")
			commands = append(commands, m.pingCommand(id))
		}
	}
	if len(commands) == 0 {
		m.addOutput("No connected participants to ping.")
	}
	return tea.Batch(commands...)
}

func (m *model) connectCommand(id peer.ID) tea.Cmd {
	if id == m.status.PeerID {
		m.addOutput(errorStyle.Render("Cannot connect to this node's own Peer ID. Choose another participant."))
		return nil
	}
	info, ok := m.peers[id]
	if !ok || len(info.Addresses) == 0 {
		m.addOutput(warningStyle.Render("Cannot connect: no known address for this participant."))
		return nil
	}
	if info.Connected {
		m.addOutput("Already connected to " + shortID(id) + ".")
		return nil
	}
	m.addOutput("Connecting to " + shortID(id) + "…")
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(m.ctx, pingTimeout)
		defer cancel()
		return connectResultMsg{peerID: id, err: m.core.Connect(ctx, id)}
	}
}

func (m *model) toggleSelectedRole() tea.Cmd {
	if m.selectedSetting == 0 {
		m.addOutput("Peer is the required base role.")
		return nil
	}
	if m.rolePending {
		return nil
	}
	enable := !slices.Contains(m.status.Roles, "bootstrap")
	m.rolePending = true
	if enable {
		m.addOutput("Enabling Bootstrap role…")
	} else {
		m.addOutput("Disabling Bootstrap role…")
	}
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(m.ctx, pingTimeout)
		defer cancel()
		var err error
		if enable {
			err = m.core.EnableRole(ctx, "bootstrap")
		} else {
			err = m.core.DisableRole(ctx, "bootstrap")
		}
		return roleResultMsg{enabled: enable, err: err}
	}
}

func (m *model) applyConnectResult(result connectResultMsg) {
	if result.err != nil {
		m.addOutput(errorStyle.Render(fmt.Sprintf("Connection failed: %s — %v", result.peerID, result.err)))
		return
	}
	m.addOutput(connectedStyle.Render("Connected to " + shortID(result.peerID) + "."))
	m.refresh()
}

func (m *model) applyEntryResult(result entryResultMsg) {
	if result.err != nil {
		m.addOutput(errorStyle.Render("Entry point connection failed: " + result.err.Error()))
	} else {
		m.addOutput(connectedStyle.Render("Connected through new entry point."))
	}
	m.refresh()
}

func (m *model) applyPingResult(result pingResultMsg) {
	info := m.peers[result.peerID]
	if result.err != nil {
		if errors.Is(result.err, context.DeadlineExceeded) {
			m.addOutput(warningStyle.Render(fmt.Sprintf("Ping timed out: %s", result.peerID)))
		} else {
			m.addOutput(errorStyle.Render(fmt.Sprintf("Ping failed: %s — %v", result.peerID, result.err)))
		}
		return
	}
	info.RTT = result.rtt
	info.LastActivity = time.Now()
	m.peers[result.peerID] = info
	m.addOutput(connectedStyle.Render(fmt.Sprintf("Ping succeeded: %s · %s", result.peerID, result.rtt)))
}

func (m *model) handleNetworkEvent(event node.Event) {
	now := time.Now()
	followLatest := len(m.events) == 0 || m.selectedEvent == len(m.events)-1
	m.events = append(m.events, formatEvent(now, event))
	switch event.Kind {
	case "bootstrap-connected":
		m.bootstrapEverConnected = true
		m.bootstrapFailed = false
	case "bootstrap-disconnected", "bootstrap-connect-failed":
		m.bootstrapFailed = true
	}
	if len(m.events) > maxEventHistory {
		removed := len(m.events) - maxEventHistory
		m.events = append([]string(nil), m.events[removed:]...)
		m.selectedEvent = max(0, m.selectedEvent-removed)
	}
	if followLatest {
		m.selectedEvent = len(m.events) - 1
	}
	if event.PeerID != "" && event.PeerID != m.status.PeerID {
		m.assignPeer(event.PeerID)
		info := m.peers[event.PeerID]
		info.PeerID = event.PeerID
		if event.Kind == "connected" || event.Kind == "bootstrap-connected" {
			info.Connected = true
		}
		if event.Kind == "disconnected" || event.Kind == "bootstrap-disconnected" {
			info.Connected = false
		}
		if event.Kind == "ping-succeeded" {
			info.RTT = event.RTT
		}
		info.LastActivity = now
		m.peers[event.PeerID] = info
	}
	m.refresh()
}

func (m *model) refresh() {
	m.status = m.core.Snapshot()
	m.peerRecords = make(map[peer.ID]node.PeerRecord, len(m.status.PeerRecords))
	for _, record := range m.status.PeerRecords {
		id, err := peer.Decode(record.PeerID)
		if err == nil {
			m.peerRecords[id] = record
			m.assignPeer(id)
		}
	}
	if len(m.status.ListenAddresses) == 0 {
		m.selectedAddress = 0
		m.selectedAddressValue = ""
	} else {
		if m.selectedAddressValue == "" {
			m.selectedAddress = defaultAddressIndex(m.status.ListenAddresses)
		} else {
			for i, address := range m.status.ListenAddresses {
				if address == m.selectedAddressValue {
					m.selectedAddress = i
					break
				}
			}
		}
		m.selectedAddress = clamp(m.selectedAddress, 0, len(m.status.ListenAddresses)-1)
		m.selectedAddressValue = m.status.ListenAddresses[m.selectedAddress]
	}
	if m.status.BootstrapConnected {
		m.bootstrapEverConnected = true
		m.bootstrapFailed = false
	}
	for _, info := range m.status.KnownPeers {
		m.assignPeer(info.PeerID)
		if previous, ok := m.peers[info.PeerID]; ok {
			if info.RTT == 0 {
				info.RTT = previous.RTT
			}
			if info.LastActivity.IsZero() {
				info.LastActivity = previous.LastActivity
			}
		}
		m.peers[info.PeerID] = info
	}
	if m.selectedPeer == "" && len(m.peerIDs) > 0 {
		m.selectedPeer = m.peerIDs[0]
	}
	if len(m.status.RoutingPeers) > 0 && peerIndexIn(m.status.RoutingPeers, m.selectedDHT) < 0 {
		m.selectedDHT = m.status.RoutingPeers[0]
	}
	if len(m.status.Routes) == 0 {
		m.selectedRoute = ""
	} else if m.routeIndex(m.selectedRoute) < 0 {
		m.selectedRoute = routeKey(m.status.Routes[0].Route)
	}
	if m.selectedEvent >= len(m.events) {
		m.selectedEvent = max(0, len(m.events)-1)
	}
}

func (m *model) assignPeer(id peer.ID) {
	if id == "" || id == m.status.PeerID {
		return
	}
	if _, ok := m.peerNums[id]; ok {
		return
	}
	m.peerNums[id] = len(m.peerIDs) + 1
	m.peerIDs = append(m.peerIDs, id)
}

func (m model) resolvePeer(ref string) (peer.ID, error) {
	if number, err := strconv.Atoi(ref); err == nil {
		if number < 1 || number > len(m.peerIDs) {
			return "", fmt.Errorf("Unknown participant number %d.", number)
		}
		return m.peerIDs[number-1], nil
	}
	id, err := peer.Decode(ref)
	if err != nil {
		return "", fmt.Errorf("Invalid participant number or Peer ID.")
	}
	return id, nil
}

func (m model) peerRows() []peerRow {
	rows := make([]peerRow, 0, len(m.peerIDs))
	for _, id := range m.peerIDs {
		info, ok := m.peers[id]
		if !ok {
			info.PeerID = id
		}
		rows = append(rows, peerRow{info: info, index: m.peerNums[id]})
	}
	return rows
}

func (m model) peerIndex(id peer.ID) int { return peerIndexIn(m.peerIDs, id) }

func peerIndexIn(ids []peer.ID, id peer.ID) int {
	for i, candidate := range ids {
		if candidate == id {
			return i
		}
	}
	return -1
}

func routeKey(route node.RouteCandidate) string {
	return route.Destination + "|" + route.NextHop + "|" + route.Plane + "|" + route.LocalTransport
}

func (m model) routeIndex(key string) int {
	for i, entry := range m.status.Routes {
		if routeKey(entry.Route) == key {
			return i
		}
	}
	return -1
}

func visibleDetail(lines []string, scroll, pageSize int) []string {
	if len(lines) <= pageSize {
		return lines
	}
	start := clamp(scroll, 0, max(0, len(lines)-pageSize))
	end := min(len(lines), start+pageSize)
	visible := append([]string(nil), lines[start:end]...)
	if start > 0 {
		visible = append([]string{mutedStyle.Render(fmt.Sprintf("↑ %d earlier lines", start))}, visible...)
	}
	if end < len(lines) {
		visible = append(visible, mutedStyle.Render(fmt.Sprintf("↓ %d more lines", len(lines)-end)))
	}
	return visible
}

func peerClass(info node.PeerSummary, record node.PeerRecord) string {
	if info.Connected {
		return "connected"
	}
	switch record.Confidence {
	case "indirect":
		return "indirect"
	case "historical":
		return "historical"
	case "direct":
		return "known"
	default:
		return "known"
	}
}

func updatedString(at time.Time) string {
	if at.IsZero() {
		return "unknown"
	}
	return at.Local().Format("2006-01-02 15:04:05")
}

func nonempty(value string) string {
	if value == "" {
		return "unknown"
	}
	return value
}
func joined(values []string) string {
	if len(values) == 0 {
		return "none known"
	}
	return strings.Join(values, ", ")
}

func clamp(value, low, high int) int {
	return min(high, max(low, value))
}

func (m model) participantCount() int { return len(m.peerIDs) }

func (m model) connectedParticipantCount() int {
	count := 0
	for _, row := range m.peerRows() {
		if row.info.Connected {
			count++
		}
	}
	return count
}

func (m *model) addOutput(line string) {
	m.output = append(m.output, line)
	if len(m.output) > maxOutputHistory {
		m.output = append([]string(nil), m.output[len(m.output)-maxOutputHistory:]...)
	}
}

func (m model) bootstrapStatus() string {
	if m.status.BootstrapPeer == "" {
		if m.status.Mode == "bootstrap" {
			return "entry point"
		}
		return "not configured"
	}
	if m.status.BootstrapConnected {
		return "connected"
	}
	if m.bootstrapEverConnected || m.bootstrapFailed {
		if m.status.BootstrapError != "" {
			return "retrying: " + m.status.BootstrapError
		}
		return "retrying"
	}
	if m.status.BootstrapError != "" {
		return "retrying: " + m.status.BootstrapError
	}
	return "connecting"
}

func (m model) renderTabs(width int) []string {
	if width < 58 {
		label := fmt.Sprintf("←  %s  →   %d/%d", tabNames[m.activeTab], m.activeTab+1, tabCount)
		return []string{lipgloss.NewStyle().Bold(true).Foreground(colorAccent).Render(truncateText(label, width)), mutedStyle.Render(strings.Repeat("─", max(1, width-1)))}
	}
	items := make([]string, 0, len(tabNames))
	for i, name := range tabNames {
		style := mutedStyle
		if tab(i) == m.activeTab {
			style = lipgloss.NewStyle().Bold(true).Foreground(colorAccent).Underline(true)
		}
		if m.focusTabs && tab(i) == m.activeTab {
			style = style.Reverse(true)
		}
		items = append(items, style.Render(" "+name+" "))
	}
	return []string{truncateStyled(strings.Join(items, "  "), width), mutedStyle.Render(strings.Repeat("─", max(1, width-1)))}
}

func (m model) renderOverview(width int) []string {
	bootstrap := m.bootstrapStatus()
	statusStyle := connectedStyle
	if strings.HasPrefix(bootstrap, "retrying") || bootstrap == "connecting" {
		statusStyle = warningStyle
	}
	if bootstrap == "not configured" || bootstrap == "entry point" {
		statusStyle = mutedStyle
	}
	controlStatus := warningStyle.Render("unavailable")
	if m.status.ControlReady {
		controlStatus = connectedStyle.Render("active")
	}
	roles := strings.Join(m.status.Roles, ", ")
	if roles == "" {
		roles = "unknown"
	}
	lines := []string{
		headingStyle.Render("LOCAL NODE"),
		"Mode           " + colorTextStyle.Render(m.status.Mode),
		"Roles          " + colorTextStyle.Render(roles),
		"Bootstrap      " + statusStyle.Render(bootstrap),
		fmt.Sprintf("Participants   %d known · %d directly connected", len(m.status.KnownPeers), m.status.ConnectedPeers),
		fmt.Sprintf("Route entries  %d candidates · %d DHT peers", len(m.status.Routes), len(m.status.RoutingPeers)),
		fmt.Sprintf("Control        %s · rev %d", controlStatus, m.status.ControlRevision),
		fmt.Sprintf("Recovery       %s · %d candidates", nonempty(m.status.Recovery.State), m.status.Recovery.Candidates),
	}
	if !m.status.Recovery.NextAttempt.IsZero() {
		lines = append(lines, "Next attempt   "+m.status.Recovery.NextAttempt.Format("15:04:05"))
	}
	if m.status.Recovery.LastError != "" {
		lines = append(lines, wrapText("Last error     "+m.status.Recovery.LastError, width-2)...)
	}
	lines = append(lines, headingStyle.Render("LISTENING ADDRESSES"))
	lines = append(lines, wrapText("Peer ID        "+m.status.PeerID.String(), width-2)...)
	if len(m.status.ListenAddresses) == 0 {
		lines = append(lines, mutedStyle.Render("No listening addresses."))
	}
	if m.status.Mode == "bootstrap" && len(m.status.ListenAddresses) > 0 {
		maxRows := max(1, m.height-17)
		start := visibleStart(m.selectedAddress, len(m.status.ListenAddresses), maxRows)
		end := min(len(m.status.ListenAddresses), start+maxRows)
		for i := start; i < end; i++ {
			address := m.status.ListenAddresses[i]
			label := fmt.Sprintf("%d  %-17s  %s", i+1, addressKind(address), compactAddress(address))
			if i == m.selectedAddress {
				lines = append(lines, lipgloss.NewStyle().Foreground(colorAccent).Bold(true).Render("› "+truncateText(label, width-2)))
			} else {
				lines = append(lines, "  "+truncateText(label, width-2))
			}
		}
		if end < len(m.status.ListenAddresses) {
			lines = append(lines, mutedStyle.Render(fmt.Sprintf("↓ %d more addresses", len(m.status.ListenAddresses)-end)))
		}
		lines = append(lines, headingStyle.Render("SELECTED FULL ADDRESS"))
		lines = append(lines, wrapAddress(m.status.ListenAddresses[clamp(m.selectedAddress, 0, len(m.status.ListenAddresses)-1)], width-2)...)
		lines = append(lines, warningStyle.Render("↑/↓ select address · Y copy full address with Peer ID"))
	} else {
		for _, address := range m.status.ListenAddresses {
			lines = append(lines, wrapAddress(address, width-2)...)
		}
	}
	return lines
}

func (m model) renderPeerTable(width int) []string {
	rows := m.peerRows()
	lines := []string{headingStyle.Render("PARTICIPANTS") + mutedStyle.Render(fmt.Sprintf("  %d known · %d connected", len(rows), m.connectedParticipantCount()))}
	if len(rows) == 0 {
		return append(lines, mutedStyle.Render("No participants discovered yet."))
	}
	if width < 78 {
		lines = append(lines, mutedStyle.Render("#   PEER ID        IP:PORT       STATE    RTT"))
	} else {
		idxW, idW, addressW, statusW, rttW, activeW := 3, 13, 24, 10, 7, 8
		lines = append(lines, mutedStyle.Render(tableLine("#", "PEER ID", "IP:PORT", "STATE", "RTT", "ACTIVE", idxW, idW, addressW, statusW, rttW, activeW)))
	}
	maxRows := max(1, m.height-12)
	start := visibleStart(m.peerIndex(m.selectedPeer), len(rows), maxRows)
	end := min(len(rows), start+maxRows)
	for i := start; i < end; i++ {
		row := rows[i]
		class := peerClass(row.info, m.peerRecords[row.info.PeerID])
		stateStyle := disconnectedStyle
		if class == "connected" {
			stateStyle = connectedStyle
		} else if class == "indirect" {
			stateStyle = warningStyle
		}
		address := compactAddress(preferredAddress(row.info.Addresses))
		line := fmt.Sprintf("%02d  %-13s  %-24s  %-10s  %-7s  %s", row.index, shortID(row.info.PeerID), truncateText(address, 24), class, durationString(row.info.RTT), activityString(row.info.LastActivity))
		if width < 78 {
			shortClass := class
			if class == "connected" {
				shortClass = "direct"
			} else if class == "historical" {
				shortClass = "history"
			}
			line = fmt.Sprintf("%02d  %-13s  %-14s  %-8s  %s", row.index, shortID(row.info.PeerID), truncateText(address, 14), shortClass, durationString(row.info.RTT))
			class = shortClass
		}
		line = truncateStyled(line, width)
		line = strings.Replace(line, class, stateStyle.Render(class), 1)
		if row.info.PeerID == m.selectedPeer {
			line = lipgloss.NewStyle().Foreground(colorAccent).Bold(true).Render("› " + strings.TrimSpace(line))
		} else {
			line = "  " + line
		}
		lines = append(lines, line)
	}
	if start > 0 {
		lines = append([]string{mutedStyle.Render(fmt.Sprintf("↑ %d earlier", start))}, lines...)
	}
	if end < len(rows) {
		lines = append(lines, mutedStyle.Render(fmt.Sprintf("↓ %d more", len(rows)-end)))
	}
	if m.selectedPeer != "" {
		lines = append(lines, mutedStyle.Render("Selected "+shortID(m.selectedPeer)+" · Enter details · P ping · C connect · Y copy address · A ping all"))
	}
	return lines
}

func (m model) renderPeerDetails(width int, id peer.ID) []string {
	info := m.peers[id]
	record := m.peerRecords[id]
	if len(info.Addresses) == 0 {
		info.Addresses = record.Addresses
	}
	lines := []string{headingStyle.Render("PARTICIPANT DETAILS")}
	lines = append(lines, wrapText("Peer ID        "+id.String(), width-2)...)
	lines = append(lines, "Status         "+connectionStatusStyle(info.Connected), "Knowledge      "+peerClass(info, record), "RTT            "+durationString(info.RTT), "Last activity  "+activityString(info.LastActivity))
	for _, line := range []string{
		"Version        " + nonempty(record.Version),
		"Roles          " + joined(record.Roles),
		"Capabilities   " + joined(record.Capabilities),
		"Transports     " + joined(record.Transports),
		"Control prot.  " + joined(record.ControlProtocols),
		"Proxy prot.    " + joined(record.ProxyProtocols),
		"Source         " + nonempty(record.Source),
		fmt.Sprintf("Revision       %d", record.Revision),
		"Last update    " + updatedString(record.LastSeen),
	} {
		lines = append(lines, wrapText(line, width-2)...)
	}
	lines = append(lines, headingStyle.Render("KNOWN ADDRESSES"))
	if len(info.Addresses) == 0 {
		lines = append(lines, mutedStyle.Render("No known addresses."))
	}
	for _, address := range info.Addresses {
		lines = append(lines, wrapAddress(address, width-4)...)
	}
	lines = append(lines, mutedStyle.Render("P ping · C connect · Y copy first address · Esc back"))
	return lines
}

func (m model) renderRoutes(width int) []string {
	routes := m.status.Routes
	lines := []string{headingStyle.Render("ROUTE CANDIDATES") + mutedStyle.Render(fmt.Sprintf("  %d entries · no traffic forwarding", len(routes)))}
	if len(routes) == 0 {
		return append(lines, mutedStyle.Render("No route candidates available yet."))
	}
	tiny := width < 58
	compact := width < 92
	if tiny {
		lines = append(lines, mutedStyle.Render("STATUS     DEST → NEXT"))
	} else if compact {
		lines = append(lines, mutedStyle.Render("DESTINATION  NEXT HOP     TRANSPORT     PLANE HOPS COST STATUS"))
	} else {
		lines = append(lines, mutedStyle.Render("DESTINATION    NEXT HOP       TRANSPORT          PLANE    HOPS  COST   STATUS"))
	}
	maxRows := max(1, m.height-11)
	if tiny {
		maxRows = max(1, maxRows/2)
	}
	start := visibleStart(m.routeIndex(m.selectedRoute), len(routes), maxRows)
	end := min(len(routes), start+maxRows)
	for i := start; i < end; i++ {
		entry := routes[i]
		route := entry.Route
		status := entry.Status
		if compact && status == "unavailable" {
			status = "unavail"
		}
		line := fmt.Sprintf("%-13s  %-13s  %-18s  %-7s  %4d  %5d  %-11s", shortTextID(route.Destination, 13), shortTextID(route.NextHop, 13), truncateText(nonempty(route.LocalTransport), 18), route.Plane, route.Hops, route.Cost, status)
		if compact {
			line = fmt.Sprintf("%-11s  %-11s  %-12s  %-5s %4d %4d %-9s", shortTextID(route.Destination, 11), shortTextID(route.NextHop, 11), truncateText(nonempty(route.LocalTransport), 12), route.Plane, route.Hops, route.Cost, status)
		}
		line = truncateText(line, width-2)
		style := mutedStyle
		if entry.Status == "direct" {
			style = connectedStyle
		} else if entry.Status == "candidate" {
			style = warningStyle
		} else if entry.Status == "unavailable" {
			style = errorStyle
		}
		if tiny {
			first := fmt.Sprintf("%-9s %s→%s", status, shortTextID(route.Destination, 5), shortTextID(route.NextHop, 5))
			first = strings.Replace(first, status, style.Render(status), 1)
			if routeKey(route) == m.selectedRoute {
				first = lipgloss.NewStyle().Foreground(colorAccent).Bold(true).Render("› " + first)
			} else {
				first = "  " + first
			}
			second := fmt.Sprintf("    %s · %s · %dh · %d", strings.TrimPrefix(nonempty(route.LocalTransport), "libp2p-"), route.Plane, route.Hops, route.Cost)
			lines = append(lines, first, mutedStyle.Render(truncateText(second, width-2)))
			continue
		}
		line = strings.Replace(line, status, style.Render(status), 1)
		if routeKey(route) == m.selectedRoute {
			line = lipgloss.NewStyle().Foreground(colorAccent).Bold(true).Render("› " + strings.TrimSpace(line))
		} else {
			line = "  " + line
		}
		lines = append(lines, line)
	}
	if start > 0 {
		lines = append([]string{mutedStyle.Render(fmt.Sprintf("↑ %d earlier", start))}, lines...)
	}
	if end < len(routes) {
		lines = append(lines, mutedStyle.Render(fmt.Sprintf("↓ %d more", len(routes)-end)))
	}
	lines = append(lines, mutedStyle.Render("↑/↓ select · Enter details · candidates do not forward traffic"))
	return lines
}

func (m model) renderRouteDetails(width int, key string) []string {
	index := m.routeIndex(key)
	if index < 0 {
		return []string{headingStyle.Render("ROUTE DETAILS"), mutedStyle.Render("Route no longer available. Esc to return.")}
	}
	entry := m.status.Routes[index]
	route := entry.Route
	statusLine := warningStyle.Render("Candidate only · no multi-hop traffic forwarding")
	if entry.Status == "direct" {
		statusLine = connectedStyle.Render("Verified direct Control Plane connection")
	} else if entry.Status == "stale" || entry.Status == "unavailable" {
		statusLine = errorStyle.Render("No usable route · no multi-hop traffic forwarding")
	}
	lines := []string{headingStyle.Render("ROUTE DETAILS"), statusLine}
	for _, line := range []string{
		"Destination    " + route.Destination,
		"Next hop       " + route.NextHop,
		"Local transport  " + nonempty(route.LocalTransport),
		"Plane          " + route.Plane,
		fmt.Sprintf("Hops           %d", route.Hops),
		fmt.Sprintf("Cost           %d", route.Cost),
		"Status         " + entry.Status,
		"Source         " + nonempty(route.Source),
		fmt.Sprintf("Revision       %d", route.Revision),
		"Expires        " + updatedString(route.Expires),
		"Path vector    " + joined(route.Path),
	} {
		lines = append(lines, wrapText(line, width-2)...)
	}
	lines = append(lines, mutedStyle.Render("↑/↓ scroll · Esc back"))
	return lines
}

func shortTextID(value string, width int) string { return truncateText(value, width) }

func (m model) renderDHT(width int) []string {
	peers := m.status.RoutingPeers
	lines := []string{headingStyle.Render("DHT ROUTING TABLE") + mutedStyle.Render(fmt.Sprintf("  %d peers", len(peers)))}
	if len(peers) == 0 {
		return append(lines, mutedStyle.Render("No routing peers available yet."))
	}
	maxRows := max(1, m.height-10)
	selected := peerIndexIn(peers, m.selectedDHT)
	start := visibleStart(selected, len(peers), maxRows)
	end := min(len(peers), start+maxRows)
	for i := start; i < end; i++ {
		id := peers[i]
		info := m.peers[id]
		state := "known"
		if info.Connected {
			state = "connected"
		}
		line := fmt.Sprintf("%02d  %-20s  %-24s  %s", i+1, shortID(id), compactAddress(preferredAddress(info.Addresses)), state)
		if id == m.selectedDHT {
			line = lipgloss.NewStyle().Foreground(colorAccent).Bold(true).Render("› " + strings.TrimSpace(truncateText(line, width-2)))
		} else {
			line = "  " + truncateText(line, width-2)
		}
		lines = append(lines, line)
	}
	if end < len(peers) {
		lines = append(lines, mutedStyle.Render(fmt.Sprintf("↓ %d more", len(peers)-end)))
	}
	lines = append(lines, mutedStyle.Render("↑↓ navigate · Enter peer details"))
	return lines
}

func (m model) renderEventList(width int) []string {
	lines := []string{headingStyle.Render("NETWORK EVENTS") + mutedStyle.Render(fmt.Sprintf("  %d / %d", len(m.events), maxEventHistory))}
	if len(m.events) == 0 {
		return append(lines, mutedStyle.Render("No network events yet."))
	}
	maxRows := max(1, m.height-10)
	start := visibleStart(m.selectedEvent, len(m.events), maxRows)
	end := min(len(m.events), start+maxRows)
	for i := start; i < end; i++ {
		line := truncateStyled(m.events[i], width)
		if i == m.selectedEvent {
			line = lipgloss.NewStyle().Foreground(colorAccent).Render("› " + line)
		} else {
			line = "  " + line
		}
		lines = append(lines, line)
	}
	if end < len(m.events) {
		lines = append(lines, mutedStyle.Render(fmt.Sprintf("↓ %d newer", len(m.events)-end)))
	}
	return lines
}

func (m model) renderSettings(width int) []string {
	bootstrap := "inactive"
	if slices.Contains(m.status.Roles, "bootstrap") {
		bootstrap = "active"
	}
	if m.rolePending {
		bootstrap = "updating…"
	}
	peerLine := "  Peer        active · required"
	bootstrapLine := "  Bootstrap   " + bootstrap + " · Enter to toggle"
	if m.selectedSetting == 0 {
		peerLine = lipgloss.NewStyle().Foreground(colorAccent).Bold(true).Render("› Peer        active · required")
	} else {
		bootstrapLine = lipgloss.NewStyle().Foreground(colorAccent).Bold(true).Render("› Bootstrap   " + bootstrap + " · Enter to toggle")
	}
	controlStatus := "unavailable"
	if m.status.ControlReady {
		controlStatus = "active"
	}
	lines := []string{headingStyle.Render("ROLES"), peerLine, bootstrapLine, mutedStyle.Render("Role and DHT service readiness are independent."), headingStyle.Render("CONFIGURATION · READ ONLY"), "Node mode      " + m.status.Mode, "Bootstrap      " + m.bootstrapStatus(), "Control        " + controlStatus, fmt.Sprintf("Control rev    %d", m.status.ControlRevision), fmt.Sprintf("DHT service    %t", m.status.DHTServing), "DHT protocol   " + node.DHTProtocolPrefix, "Discovery      " + node.DiscoveryNamespace, headingStyle.Render("Identity file")}
	lines = append(lines, wrapText(m.settings.IdentityPath, width-2)...)
	lines = append(lines, headingStyle.Render("Bootstrap peer ID"))
	lines = append(lines, wrapText(peerIDOrNone(m.status.BootstrapPeer), width-2)...)
	lines = append(lines, headingStyle.Render("Listen addresses"))
	for _, address := range m.settings.ListenAddresses {
		lines = append(lines, wrapAddress(address, width-2)...)
	}
	if m.settings.BootstrapPeer != "" {
		lines = append(lines, headingStyle.Render("Bootstrap multiaddress"))
		lines = append(lines, wrapAddress(m.settings.BootstrapPeer, width-2)...)
	}
	return lines
}

func (m model) renderHelp(width int) []string {
	lines := []string{headingStyle.Render("KEYBOARD HELP"), "← / →       Switch tabs", "↑ / ↓       Move through the current list", "Tab         Move focus to or from the tab strip", "Shift+Tab   Move focus backwards", "Enter       Open peer or route details; toggle Bootstrap in Settings", "P           Ping selected participant", "A           Ping all connected participants", "C           Connect to selected participant", "Y           Copy selected/bootstrap address", ":           Open manual command mode (connect <multiaddress> adds an entry point)", "Esc         Close details/help or leave tab focus", "M           Stop node and return to startup menu", "Q           Stop node and quit", "?           Close this help"}
	for i := range lines {
		lines[i] = truncateStyled(lines[i], width)
	}
	return lines
}

func (m model) renderFooter(width int) string {
	hints := "←/→ tabs · ↑/↓ select · Tab focus · Enter details · : commands · ? help · M menu · Q quit"
	if m.commandMode {
		hints = "Enter run · Esc cancel · ←/→ cursor · Backspace/Delete edit · Ctrl+Shift+V or Ctrl+V paste"
	} else if m.activeTab == tabPeers {
		hints = "↑/↓ select · Enter details · P ping · C connect · A ping all · : commands · ? help · M menu · Q quit"
	} else if m.activeTab == tabRoutes {
		hints = "↑/↓ route · Enter details · candidates only · ←/→ tabs · ? help · M menu · Q quit"
	} else if m.activeTab == tabSettings {
		hints = "↑/↓ role · Enter toggle Bootstrap · ←/→ tabs · ? help · M menu · Q quit"
	} else if m.activeTab == tabOverview && m.status.Mode == "bootstrap" {
		hints = "↑/↓ address · Y copy selected · ←/→ tabs · : commands · ? help · M menu · Q quit"
	}
	style := lipgloss.NewStyle().Foreground(colorMuted).Border(lipgloss.NormalBorder(), true, false, false, false).BorderForeground(colorLine)
	return style.Width(width).Render(truncateText(hints, width))
}

func (m model) renderHeader(width int) []string {
	title := brandStyle.Render("PRNL CONNECT") + mutedStyle.Render("  v"+m.version)
	peerLabel := mutedStyle.Render("PEER  ") + lipgloss.NewStyle().Foreground(colorText).Render(m.status.PeerID.String())
	return []string{title, truncateStyled(peerLabel, width)}
}

func visibleStart(selected, total, pageSize int) int {
	if total <= pageSize {
		return 0
	}
	return clamp(selected-pageSize/2, 0, total-pageSize)
}

func compactAddress(address string) string {
	if address == "address unavailable" {
		return address
	}
	ma, err := multiaddr.NewMultiaddr(address)
	if err != nil {
		return address
	}
	host, err := ma.ValueForProtocol(multiaddr.P_IP4)
	if err != nil {
		host, err = ma.ValueForProtocol(multiaddr.P_IP6)
	}
	if err != nil {
		return address
	}
	port, err := ma.ValueForProtocol(multiaddr.P_TCP)
	if err != nil {
		port, err = ma.ValueForProtocol(multiaddr.P_UDP)
	}
	if err != nil {
		return host
	}
	return net.JoinHostPort(host, port)
}

func preferredListenAddress(addresses []string) string {
	for _, address := range addresses {
		ma, err := multiaddr.NewMultiaddr(address)
		if err != nil {
			continue
		}
		ipText, err := ma.ValueForProtocol(multiaddr.P_IP4)
		if err != nil {
			ipText, err = ma.ValueForProtocol(multiaddr.P_IP6)
		}
		if err != nil {
			continue
		}
		ip := net.ParseIP(ipText)
		if ip != nil && !ip.IsLoopback() && !ip.IsUnspecified() {
			return address
		}
	}
	return addresses[0]
}

func addressKind(address string) string {
	ma, err := multiaddr.NewMultiaddr(address)
	if err != nil {
		return "Unknown"
	}
	ipText, err := ma.ValueForProtocol(multiaddr.P_IP4)
	if err != nil {
		ipText, err = ma.ValueForProtocol(multiaddr.P_IP6)
	}
	if err != nil {
		return "Unknown"
	}
	ip := net.ParseIP(ipText)
	if ip == nil {
		return "Unknown"
	}
	if ip.IsLoopback() {
		return "Loopback"
	}
	interfaces, err := net.Interfaces()
	if err != nil {
		return "Unknown"
	}
	for _, iface := range interfaces {
		addresses, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, assigned := range addresses {
			var assignedIP net.IP
			switch value := assigned.(type) {
			case *net.IPNet:
				assignedIP = value.IP
			case *net.IPAddr:
				assignedIP = value.IP
			}
			if !ip.Equal(assignedIP) {
				continue
			}
			name := strings.ToLower(iface.Name)
			for _, prefix := range []string{"docker", "veth", "br-", "virbr", "podman", "vmnet", "vboxnet", "tun", "tap", "wg", "tailscale"} {
				if strings.HasPrefix(name, prefix) {
					return "Virtual Interface"
				}
			}
			if ip.IsPrivate() {
				return "LAN"
			}
			if ip.IsGlobalUnicast() && !ip.IsLinkLocalUnicast() {
				return "Public"
			}
			return "Unknown"
		}
	}
	return "Unknown"
}

func defaultAddressIndex(addresses []string) int {
	for _, kind := range []string{"LAN", "Public", "Loopback", "Unknown"} {
		for i, address := range addresses {
			if addressKind(address) == kind {
				return i
			}
		}
	}
	return 0
}

func wrapAddress(address string, width int) []string {
	width = max(16, width)
	if address == "" {
		return []string{"  (empty)"}
	}
	indent := "  "
	continuation := "    "
	tokens := strings.Split(strings.TrimPrefix(address, "/"), "/")
	var lines []string
	line := indent
	for _, token := range tokens {
		part := "/" + token
		if lipgloss.Width(line+part) > width && line != indent {
			lines = append(lines, line)
			line = continuation
		}
		for lipgloss.Width(part) > width-lipgloss.Width(line) {
			limit := max(1, width-lipgloss.Width(line))
			chunk := truncateText(part, limit+1)
			if chunk == part {
				break
			}
			chunk = strings.TrimSuffix(chunk, "…")
			line += chunk
			lines = append(lines, line)
			part = strings.TrimPrefix(part, chunk)
			line = continuation
		}
		line += part
	}
	if line != indent {
		lines = append(lines, line)
	}
	return lines
}

func wrapText(value string, width int) []string {
	width = max(1, width)
	var lines []string
	for lipgloss.Width(value) > width {
		chunk := truncateText(value, width+1)
		chunk = strings.TrimSuffix(chunk, "…")
		if chunk == "" {
			break
		}
		lines = append(lines, chunk)
		value = strings.TrimPrefix(value, chunk)
	}
	if value != "" {
		lines = append(lines, value)
	}
	return lines
}

func peerIDOrNone(id peer.ID) string {
	if id == "" {
		return "none"
	}
	return id.String()
}

func connectionStatusStyle(connected bool) string {
	if connected {
		return connectedStyle.Render("connected")
	}
	return disconnectedStyle.Render("disconnected")
}

func (m model) renderOutput(width int) []string {
	if len(m.output) == 0 {
		return nil
	}
	lines := []string{headingStyle.Render("COMMAND OUTPUT")}
	for _, line := range m.output[max(0, len(m.output)-8):] {
		lines = append(lines, truncateStyled(line, width))
	}
	return lines
}

func (m model) renderInput(width int) string {
	prompt := lipgloss.NewStyle().Bold(true).Foreground(colorAccent).Render("pornaul › ")
	return prompt + m.input.View(max(1, width-lipgloss.Width(prompt)-4))
}

func tableLine(number, peerID, address, status, rtt, active string, widths ...int) string {
	cells := []string{number, peerID, address, status, rtt, active}
	for i, width := range widths {
		cells[i] = padCell(cells[i], width)
	}
	return strings.Join(cells, "  ")
}

func padCell(value string, width int) string {
	if width <= 0 {
		return ""
	}
	if lipgloss.Width(value) > width {
		value = truncateText(value, width)
	}
	return value + strings.Repeat(" ", max(0, width-lipgloss.Width(value)))
}

func preferredAddress(addresses []string) string {
	if len(addresses) == 0 {
		return "address unavailable"
	}
	return addresses[0]
}

func shortID(id peer.ID) string {
	value := id.String()
	if len(value) <= 20 {
		return value
	}
	return value[:10] + "…" + value[len(value)-6:]
}

func durationString(value time.Duration) string {
	if value <= 0 {
		return "—"
	}
	if value < time.Millisecond {
		return fmt.Sprintf("%.0fµs", float64(value)/float64(time.Microsecond))
	}
	return value.Round(time.Millisecond).String()
}

func activityString(value time.Time) string {
	if value.IsZero() {
		return "—"
	}
	delta := time.Since(value)
	switch {
	case delta < time.Second:
		return "now"
	case delta < time.Minute:
		return fmt.Sprintf("%ds", int(delta.Seconds()))
	case delta < time.Hour:
		return fmt.Sprintf("%dm", int(delta.Minutes()))
	default:
		return value.Format("15:04")
	}
}

func connectionStatus(connected bool) string {
	if connected {
		return "connected"
	}
	return "disconnected"
}

func formatEvent(at time.Time, event node.Event) string {
	label := event.Kind
	switch event.Kind {
	case "peer-discovered":
		label = "Discovered"
	case "peer-indirect":
		label = "Indirect peer learned"
	case "peer-state-received":
		label = "Peer state received"
	case "peer-state-changed":
		label = "Peer state changed"
	case "state-changed":
		label = "Local state changed"
	case "role-changed":
		label = "Local roles changed"
	case "route-added":
		label = "Route candidate added"
	case "route-withdrawn":
		label = "Route withdrawn"
	case "route-unavailable":
		label = "Route unavailable"
	case "connected":
		label = "Connected"
	case "disconnected":
		label = "Disconnected"
	case "bootstrap-connected":
		label = "Bootstrap connected"
	case "bootstrap-disconnected":
		label = "Bootstrap disconnected"
	case "bootstrap-connect-failed":
		label = "Bootstrap retrying"
	case "ping-succeeded":
		label = "Ping succeeded · " + event.RTT.String()
	case "ping-failed":
		label = "Ping failed"
	case "peer-connect-failed":
		label = "Connection failed"
	case "recovery-connect-failed":
		label = "Recovery connection failed"
	case "registry-load-failed":
		label = "Registry load failed"
	case "address-subscription-failed":
		label = "Address updates unavailable"
	}
	if event.PeerID != "" {
		label += " · " + shortID(event.PeerID)
	}
	if event.NextHop != "" {
		label += " via " + shortID(event.NextHop)
	}
	if event.Revision > 0 && event.Kind != "route-added" {
		label += fmt.Sprintf(" · rev %d", event.Revision)
	}
	style := mutedStyle
	if event.Kind == "connected" || event.Kind == "bootstrap-connected" || event.Kind == "ping-succeeded" || event.Kind == "peer-discovered" || event.Kind == "peer-indirect" || event.Kind == "route-added" {
		style = connectedStyle
	} else if strings.Contains(event.Kind, "failed") || strings.Contains(event.Kind, "disconnected") || event.Kind == "route-withdrawn" || event.Kind == "route-unavailable" {
		style = warningStyle
	} else if strings.Contains(event.Kind, "changed") {
		style = headingStyle
	}
	return mutedStyle.Render(at.Format("15:04:05")) + "  " + style.Render(label)
}

func truncateText(value string, width int) string {
	if width <= 0 {
		return ""
	}
	if lipgloss.Width(value) <= width {
		return value
	}
	if width == 1 {
		return "…"
	}
	var b strings.Builder
	used := 0
	for _, r := range value {
		part := string(r)
		runeWidth := lipgloss.Width(part)
		if used+runeWidth > width-1 {
			break
		}
		b.WriteRune(r)
		used += runeWidth
	}
	b.WriteRune('…')
	return b.String()
}

func truncateStyled(value string, width int) string {
	if width <= 0 {
		return ""
	}
	if lipgloss.Width(value) <= width {
		return value
	}
	plain := ansiEscapePattern.ReplaceAllString(value, "")
	return truncateText(plain, width)
}

func trimView(content string, height int) string {
	lines := strings.Split(content, "\n")
	if len(lines) <= height {
		return content
	}
	if height <= 1 {
		return ""
	}
	tailCount := min(3, max(1, height/6))
	if tailCount >= height-1 {
		tailCount = height - 2
	}
	headCount := height - tailCount - 1
	visible := append([]string(nil), lines[:headCount]...)
	visible = append(visible, mutedStyle.Render("Resize terminal for full dashboard"))
	visible = append(visible, lines[len(lines)-tailCount:]...)
	return strings.Join(visible, "\n")
}

func waitNetworkEvent(ctx context.Context, events <-chan node.Event) tea.Cmd {
	return func() tea.Msg {
		select {
		case <-ctx.Done():
			return nil
		case event, ok := <-events:
			if !ok {
				return nil
			}
			return networkEventMsg{event: event}
		}
	}
}

func refreshAfter(delay time.Duration) tea.Cmd {
	return tea.Tick(delay, func(time.Time) tea.Msg { return tickMsg{} })
}

var colorTextStyle = lipgloss.NewStyle().Foreground(colorText)
