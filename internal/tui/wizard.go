package tui

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/multiformats/go-multiaddr"
	"github.com/pornaul/pornaul/internal/config"
)

type wizardScreen int

const (
	wizardMenu wizardScreen = iota
	wizardProfile
	wizardPrevious
	wizardMode
	wizardBootstrapAddress
	wizardNetworkPath
	wizardPort
	wizardConfirm
)

type wizardModel struct {
	ctx            context.Context
	clipboard      clipboardService
	version        string
	screen         wizardScreen
	blockedProfile string
	last           config.Config
	hasLast        bool
	identityPath   string
	profile        textField
	profileName    string
	choices        int
	bootstrap      bool
	port           textField
	portEdited     bool
	address        textField
	networkPath    textField
	network        config.NetworkConfig
	advancedInvite *config.AdvancedInvite
	message        string
	pasteRequestID uint64
	result         config.Config
	selected       bool
	quit           bool
	width          int
	height         int
}

type profileLoadResultMsg struct {
	name         string
	identityPath string
	config       config.Config
	found        bool
	err          error
}

type wizardNetworkResultMsg struct {
	path    string
	network config.NetworkConfig
	err     error
}

func loadWizardNetworkCmd(path string) tea.Cmd {
	return func() tea.Msg {
		network, err := config.ReadNetworkConfig(path)
		return wizardNetworkResultMsg{path: path, network: network, err: err}
	}
}

func loadProfileCmd(name, identityPath string) tea.Cmd {
	return func() tea.Msg {
		cfg, found, err := config.LoadProfile(name)
		if err == nil && found {
			cfg.Profile = name
			cfg.IdentityPath = identityPath
		}
		return profileLoadResultMsg{name: name, identityPath: identityPath, config: cfg, found: found, err: err}
	}
}

// RunWizard displays the first-run/recent-settings menu and returns a confirmed configuration.
func RunWizard(ctx context.Context, version string) (config.Config, bool, error) {
	return runWizard(ctx, version, "", false)
}

// RunWizardAfterProfileConflict asks the user to select a different profile
// after another process already acquired the requested identity.
func RunWizardAfterProfileConflict(ctx context.Context, version, blockedProfile string) (config.Config, bool, error) {
	return runWizard(ctx, version, blockedProfile, true)
}

func runWizard(ctx context.Context, version, blockedProfile string, identityConflict bool) (config.Config, bool, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	m := newWizardModel(ctx, version, config.Config{}, false)
	m.blockedProfile = blockedProfile
	if identityConflict {
		if blockedProfile != "" {
			m.message = fmt.Sprintf("Profile %q is already running. Choose another profile or create a new one.", blockedProfile)
		} else {
			m.message = "The requested identity is already in use. Choose another profile or create a new one."
		}
	}
	program := tea.NewProgram(m, tea.WithContext(ctx))
	final, err := program.Run()
	if err != nil {
		if errors.Is(err, tea.ErrProgramKilled) && ctx.Err() != nil {
			return config.Config{}, false, nil
		}
		return config.Config{}, false, err
	}
	result, ok := final.(*wizardModel)
	if !ok || !result.selected {
		return config.Config{}, false, nil
	}
	return result.result, true, nil
}

func newWizardModel(ctx context.Context, version string, last config.Config, hasLast bool) *wizardModel {
	port := "4001"
	identityPath := defaultWizardIdentityPath(last)
	if hasLast {
		if savedPort := listenPort(last.ListenAddresses); savedPort != "" {
			port = savedPort
		}
	}
	return &wizardModel{ctx: ctx, clipboard: systemClipboard{}, version: version, last: last, hasLast: hasLast, identityPath: identityPath, profile: newTextField(last.Profile), port: newTextField(port), width: 80, height: 24}
}

func defaultWizardIdentityPath(last config.Config) string {
	if last.IdentityPath != "" {
		return last.IdentityPath
	}
	settingsPath, err := config.RecentConfigPath()
	if err != nil {
		return "data/identity.key"
	}
	return filepath.Join(filepath.Dir(settingsPath), "identity.key")
}

func (m *wizardModel) Init() tea.Cmd { return nil }

func (m *wizardModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
	case tea.KeyPressMsg:
		previousScreen := m.screen
		updated, cmd := m.handleKey(msg)
		if m.screen != previousScreen {
			m.pasteRequestID++
		}
		if m.quit || m.selected {
			return updated, tea.Quit
		}
		return updated, cmd
	case tea.PasteMsg:
		m.insertText(msg.Content)
	case profileLoadResultMsg:
		if msg.err != nil {
			m.message = msg.err.Error()
		} else {
			m.last, m.hasLast = msg.config, msg.found
			m.profileName = msg.name
			m.identityPath = msg.identityPath
			if msg.found {
				m.screen, m.choices = wizardPrevious, 0
			} else {
				m.screen, m.choices = wizardMode, 0
			}
			m.message = ""
		}
	case clipboardPasteResultMsg:
		if msg.requestID != m.pasteRequestID || m.screen != wizardBootstrapAddress && m.screen != wizardPort && m.screen != wizardNetworkPath {
			break
		}
		if msg.err != nil {
			m.message = "Clipboard read failed: " + msg.err.Error() + ". Use the terminal's paste shortcut or enter a path to network.json."
		} else {
			m.insertText(msg.text)
		}
	case wizardNetworkResultMsg:
		if msg.err != nil {
			m.message = "Network invitation is invalid: " + msg.err.Error()
		} else {
			m.network = msg.network
			m.bootstrap = false
			m.port.Set("0")
			m.address.Set("")
			m.screen = wizardConfirm
			m.message = ""
		}
	}
	return m, nil
}

func (m *wizardModel) handleKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	key := msg.Key()
	if m.screen == wizardBootstrapAddress || m.screen == wizardPort || m.screen == wizardNetworkPath {
		if m.screen == wizardNetworkPath && (key.Code == tea.KeyEnter || key.Code == tea.KeyReturn) {
			path := strings.TrimSpace(m.networkPath.String())
			if path == "" {
				m.message = "Enter the path to a network.json invitation."
				return m, nil
			}
			m.message = "Validating network invitation…"
			return m, loadWizardNetworkCmd(path)
		}
		if clipboardPasteKey(key) {
			m.pasteRequestID++
			return m, pasteClipboardCmd(m.ctx, m.clipboard, m.pasteRequestID)
		}
		if key.Code != tea.KeyEscape && key.Code != tea.KeyEnter && key.Code != tea.KeyReturn {
			if m.screen == wizardBootstrapAddress {
				m.address.Key(key)
			} else if m.screen == wizardNetworkPath {
				m.networkPath.Key(key)
			} else if key.Text != "" && allDigits(key.Text) {
				if !m.portEdited {
					m.port.Set("")
				}
				m.port.Key(key)
				m.portEdited = true
			} else if key.Text == "" && m.port.Key(key) {
				m.portEdited = true
			}
			m.message = ""
			return m, nil
		}
	}
	if m.screen == wizardProfile {
		if key.Code == tea.KeyEnter || key.Code == tea.KeyReturn {
			name := strings.TrimSpace(m.profile.String())
			dir, err := config.ProfileDir(name)
			if err != nil {
				m.message = err.Error()
				return m, nil
			}
			if name == m.blockedProfile {
				m.message = "This profile is already running. Enter a different name or choose another profile."
				return m, nil
			}
			m.message = "Loading profile…"
			return m, loadProfileCmd(name, filepath.Join(dir, "identity.key"))
		}
		if key.Code == tea.KeyEscape {
			m.screen = wizardMenu
			return m, nil
		}
		m.profile.Key(key)
		m.message = ""
		return m, nil
	}
	if key.Code == tea.KeyEscape {
		m.message = ""
		switch m.screen {
		case wizardMenu:
			return m, nil
		case wizardMode:
			m.screen = wizardProfile
		case wizardPrevious:
			m.screen = wizardProfile
		case wizardBootstrapAddress:
			m.screen = wizardMode
		case wizardNetworkPath:
			m.screen = wizardMode
		case wizardPort:
			if m.bootstrap {
				m.screen = wizardMode
			} else {
				m.screen = wizardBootstrapAddress
			}
		case wizardConfirm:
			if m.bootstrap {
				m.screen = wizardPort
			} else if m.network.NetworkID != "" {
				m.screen = wizardNetworkPath
			} else {
				m.screen = wizardBootstrapAddress
			}
		}
		return m, nil
	}
	if strings.EqualFold(key.Text, "q") {
		m.quit = true
		return m, nil
	}
	if key.Code == tea.KeyUp {
		if m.choices > 0 {
			m.choices--
		}
		return m, nil
	}
	if key.Code == tea.KeyDown {
		if m.choices < m.choiceCount()-1 {
			m.choices++
		}
		return m, nil
	}
	if key.Code == tea.KeyEnter || key.Code == tea.KeyReturn {
		m.accept()
		return m, nil
	}
	return m, nil
}

func (m *wizardModel) insertText(value string) {
	switch m.screen {
	case wizardBootstrapAddress:
		m.address.Insert(value)
		m.message = ""
	case wizardPort:
		if allDigits(strings.TrimSpace(value)) {
			if !m.portEdited {
				m.port.Set("")
			}
			m.port.Insert(strings.TrimSpace(value))
			m.portEdited = true
			m.message = ""
		}
	case wizardNetworkPath:
		m.networkPath.Insert(value)
		m.message = ""
	}
}

func (m *wizardModel) choiceCount() int {
	switch m.screen {
	case wizardMenu:
		return 2
	case wizardMode:
		return 4
	case wizardPrevious:
		return 3
	case wizardProfile:
		return 1
	default:
		return 1
	}
}

func (m *wizardModel) accept() {
	m.message = ""
	switch m.screen {
	case wizardMenu:
		if m.choices == 0 {
			m.screen = wizardProfile
		} else {
			m.quit = true
		}
	case wizardPrevious:
		switch m.choices {
		case 0:
			if err := validateWizardConfig(m.last); err != nil {
				m.message = "Saved settings are invalid: " + err.Error()
				return
			}
			m.result, m.selected = m.last, true
		case 1:
			m.screen, m.choices = wizardMode, 0
		case 2:
			m.screen, m.choices = wizardProfile, 0
		}
	case wizardMode:
		switch m.choices {
		case 0:
			m.network = config.NetworkConfig{}
			m.advancedInvite = nil
			m.bootstrap, m.screen, m.choices, m.portEdited = true, wizardPort, 0, false
			m.port.Set("4001")
		case 1:
			m.network = config.NetworkConfig{}
			m.advancedInvite = nil
			m.bootstrap, m.choices = false, 0
			m.address.Set(m.last.BootstrapPeer)
			m.screen = wizardBootstrapAddress
		case 2:
			m.advancedInvite = nil
			path, err := config.NetworkConfigPathFor(m.profileName)
			if err != nil {
				m.message = err.Error()
				return
			}
			m.networkPath.Set(path)
			m.screen = wizardNetworkPath
		case 3:
			m.screen, m.choices = wizardPrevious, 0
		}
	case wizardBootstrapAddress:
		target, err := config.ParseConnectTarget(strings.TrimSpace(m.address.String()))
		if err != nil {
			m.message = "Invalid invitation or multiaddress: " + err.Error()
			return
		}
		m.advancedInvite = target.AdvancedInvite
		m.port.Set("0")
		m.screen = wizardConfirm
	case wizardPort:
		port, err := strconv.Atoi(m.port.String())
		if err != nil || port < 1 || port > 65535 {
			m.message = "Port must be a number between 1 and 65535."
			return
		}
		m.screen = wizardConfirm
	case wizardConfirm:
		if m.advancedInvite != nil {
			if err := config.VerifyAdvancedInvite(*m.advancedInvite, time.Now()); err != nil {
				m.message = "Advanced Invite is no longer valid: " + err.Error()
				m.screen = wizardBootstrapAddress
				return
			}
			if len(m.advancedInvite.UsableCandidates(time.Now())) == 0 {
				m.message = "Advanced Invite has no fresh candidates; paste a newly generated invitation."
				m.screen = wizardBootstrapAddress
				return
			}
		}
		cfg := config.Config{
			ListenAddresses: []string{"/ip4/0.0.0.0/tcp/" + m.port.String(), "/ip4/0.0.0.0/udp/" + m.port.String() + "/quic-v1"},
			IdentityPath:    m.identityPath,
			Bootstrap:       m.bootstrap,
			Profile:         m.profileName,
			NetworkID:       config.NetworkID,
			EntryPoints:     append([]string(nil), m.network.EntryPoints...),
			Headless:        false,
			STUNMode:        "auto",
		}
		if !m.bootstrap {
			if m.network.NetworkID != "" {
				cfg.NetworkID = m.network.NetworkID
				cfg.NetworkFile = m.networkPath.String()
			} else {
				target, err := config.ParseConnectTarget(strings.TrimSpace(m.address.String()))
				if err != nil {
					m.message = "Connection link is invalid: " + err.Error()
					return
				}
				if target.AdvancedInvite != nil {
					cfg.AdvancedInvite = target.AdvancedInvite
				} else if len(target.Addresses) > 0 {
					cfg.BootstrapPeer = target.Addresses[0]
				}
				if target.URI && target.AdvancedInvite == nil {
					cfg.EntryPoints = append(cfg.EntryPoints, target.Addresses...)
				}
			}
		}
		m.result, m.selected = cfg, true
	}
}

func (m *wizardModel) View() tea.View {
	width := max(16, m.width-4)
	var body []string
	body = append(body, brandStyle.Render("PRNL CONNECT")+mutedStyle.Render("  v"+m.version), headingStyle.Render("STARTUP WIZARD"), "")
	switch m.screen {
	case wizardMenu:
		body = append(body, "Select or create a local node profile:", wizardChoice(0, m.choices, "Profile: "+m.profile.String()), wizardChoice(1, m.choices, "Quit"))
	case wizardMode:
		body = append(body, "Select node mode:", wizardChoice(0, m.choices, "Bootstrap Node"), wizardChoice(1, m.choices, "Peer Node"), wizardChoice(2, m.choices, "Import network.json invitation"), wizardChoice(3, m.choices, "Back"))
	case wizardPrevious:
		body = append(body, "Profile: "+m.profileName, wizardChoice(0, m.choices, "Use previous configuration"), wizardChoice(1, m.choices, "Configure this profile"), wizardChoice(2, m.choices, "Back"))
	case wizardProfile:
		body = append(body, "Enter a profile name for this node:", activeFieldStyle.Render(m.profile.View(width-4)), mutedStyle.Render("Each profile stores its own persistent identity and settings."))
	case wizardBootstrapAddress:
		body = append(body, wrapText("Enter a peer multiaddress or a prnlconnect:// invitation:", width)...)
		body = append(body, activeFieldStyle.Render(m.address.View(width-4)))
		body = append(body, mutedStyle.Render("Paste: Ctrl+Shift+V, Ctrl+V, or Shift+Insert · ←/→ move · Backspace/Delete edit"))
		body = append(body, "")
	case wizardNetworkPath:
		body = append(body, "Path to a portable network.json invitation:", activeFieldStyle.Render(m.networkPath.View(width-4)), mutedStyle.Render("The invitation contains entry points and compatible protocol versions only."))
	case wizardPort:
		body = append(body, "Choose a local TCP listening port (1–65535):", "Port  "+activeFieldStyle.Render(m.port.View(min(12, width-8))), "")
	case wizardConfirm:
		mode := "Peer Node"
		if m.bootstrap {
			mode = "Bootstrap Node"
		}
		body = append(body, "Confirm startup configuration:", "Mode       "+mode, "Listen     /ip4/0.0.0.0/tcp/"+m.port.String(), "Identity   "+m.identityPath+" (persistent)")
		if !m.bootstrap {
			if m.network.NetworkID != "" {
				body = append(body, "Network    "+m.network.NetworkID, fmt.Sprintf("Entry points  %d", len(m.network.EntryPoints)))
			} else {
				if m.advancedInvite != nil {
					value := m.advancedInvite
					usable := value.UsableCandidates(time.Now())
					body = append(body, "Invite     Advanced v2 · signature valid")
					body = append(body, advancedInviteSummary(*value)...)
					body = append(body, mutedStyle.Render("Claims are unverified here; a signature does not prove reachability. Dial still authenticates the Peer ID."))
					if len(usable) == 0 {
						body = append(body, errorStyle.Render("No fresh address candidates; import will fail with a clear reason."))
					}
				} else {
					body = append(body, "Bootstrap  ")
					body = append(body, wrapAddress(m.address.String(), width)...)
				}
			}
		}
		body = append(body, "", connectedStyle.Render("Press Enter to start"))
	}
	if m.message != "" {
		body = append(body, "", errorStyle.Render(m.message))
	}
	body = append(body, "", mutedStyle.Render("↑/↓ choose · Enter select · Esc back · Q quit"))
	for i := range body {
		body[i] = truncateStyled(body[i], width)
	}
	content := strings.Join(body, "\n")
	if m.height > 0 {
		content = trimView(content, m.height-2)
	}
	view := tea.NewView(lipgloss.NewStyle().Padding(1, 2).Render(content))
	view.AltScreen = true
	return view
}

func wizardChoice(index, selected int, label string) string {
	if index == selected {
		return lipgloss.NewStyle().Bold(true).Foreground(colorAccent).Render("› " + label)
	}
	return "  " + label
}

func listenPort(addresses []string) string {
	for _, address := range addresses {
		ma, err := multiaddr.NewMultiaddr(address)
		if err != nil {
			continue
		}
		if port, err := ma.ValueForProtocol(multiaddr.P_TCP); err == nil {
			return port
		}
	}
	return ""
}

func parseBootstrapAddress(value string) (peer.AddrInfo, error) {
	target, err := config.ParseConnectTarget(strings.TrimSpace(value))
	if err != nil {
		return peer.AddrInfo{}, err
	}
	addresses := make([]multiaddr.Multiaddr, 0, len(target.Addresses))
	for _, raw := range target.Addresses {
		address, err := multiaddr.NewMultiaddr(raw)
		if err != nil {
			return peer.AddrInfo{}, err
		}
		info, err := peer.AddrInfoFromP2pAddr(address)
		if err != nil {
			return peer.AddrInfo{}, err
		}
		addresses = append(addresses, info.Addrs...)
	}
	return peer.AddrInfo{ID: target.PeerID, Addrs: addresses}, nil
}

func validateWizardConfig(cfg config.Config) error {
	for _, address := range cfg.ListenAddresses {
		if _, err := multiaddr.NewMultiaddr(address); err != nil {
			return fmt.Errorf("invalid listening multiaddress")
		}
	}
	if cfg.AdvancedInvite != nil {
		if err := config.VerifyAdvancedInvite(*cfg.AdvancedInvite, time.Now()); err != nil {
			return fmt.Errorf("invalid advanced invite: %w", err)
		}
	} else if cfg.BootstrapPeer != "" || !cfg.Bootstrap && len(cfg.EntryPoints) == 0 {
		if _, err := parseBootstrapAddress(cfg.BootstrapPeer); err != nil {
			return fmt.Errorf("invalid bootstrap multiaddress")
		}
	}
	return nil
}

func allDigits(text string) bool {
	if text == "" {
		return false
	}
	for _, char := range text {
		if char < '0' || char > '9' {
			return false
		}
	}
	return true
}
