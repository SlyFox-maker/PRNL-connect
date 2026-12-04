package tui

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/pornaul/pornaul/internal/config"
)

type wizardScreen int

const (
	wizardMenu wizardScreen = iota
	wizardProfile
)

type wizardModel struct {
	ctx            context.Context
	version        string
	screen         wizardScreen
	blockedProfile string
	profiles       []config.LocalProfile
	activeProfile  string
	profile        textField
	choices        int
	message        string
	result         config.Config
	selected       bool
	quit           bool
	width          int
	height         int
	deletePending  bool
}

type profileLoadResultMsg struct {
	name string
	config.Config
	err error
}

type profileDeleteResultMsg struct {
	name     string
	profiles []config.LocalProfile
	active   string
	err      error
}

func deleteProfileCmd(name string) tea.Cmd {
	return func() tea.Msg {
		if err := config.DeleteProfile(name); err != nil {
			return profileDeleteResultMsg{name: name, err: err}
		}
		profiles, err := config.ListProfiles()
		if err != nil {
			return profileDeleteResultMsg{name: name, err: err}
		}
		active := ""
		if cfg, found, err := config.LoadStartupConfig(); err == nil && found {
			active = cfg.Profile
		}
		return profileDeleteResultMsg{name: name, profiles: profiles, active: active}
	}
}

func loadProfileCmd(name string) tea.Cmd {
	return func() tea.Msg {
		cfg, found, err := config.LoadProfile(name)
		if err == nil && !found {
			cfg, err = config.NewPeerProfileConfig(name)
		}
		if err == nil {
			cfg.Profile = name
			if cfg.IdentityPath == "" {
				dir, pathErr := config.ProfileDir(name)
				if pathErr != nil {
					err = pathErr
				} else {
					cfg.IdentityPath = filepath.Join(dir, "identity.key")
				}
			}
			if cfg.NetworkID == "" {
				cfg.NetworkID = config.NetworkID
			}
		}
		return profileLoadResultMsg{name: name, Config: cfg, err: err}
	}
}

// RunWizard displays the local profile chooser used by ordinary TTY startup.
func RunWizard(ctx context.Context, version string) (config.Config, bool, error) {
	return runWizard(ctx, version, "")
}

// RunWizardAfterProfileConflict lets a user choose another profile after an
// identity lock conflict, without changing or removing the locked profile.
func RunWizardAfterProfileConflict(ctx context.Context, version, blockedProfile string) (config.Config, bool, error) {
	return runWizard(ctx, version, blockedProfile)
}

func runWizard(ctx context.Context, version, blockedProfile string) (config.Config, bool, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	m := newWizardModel(ctx, version, config.Config{}, false)
	m.blockedProfile = blockedProfile
	if blockedProfile != "" {
		m.message = fmt.Sprintf("Profile %q is already running. Choose another profile or create one.", blockedProfile)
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
	profiles, err := config.ListProfiles()
	if !hasLast {
		if active, found, loadErr := config.LoadStartupConfig(); loadErr == nil && found {
			last, hasLast = active, true
		}
	}
	m := &wizardModel{ctx: ctx, version: version, profiles: profiles, profile: newTextField(""), width: 80, height: 24}
	if err != nil {
		m.message = "Could not read local profiles: " + err.Error()
	}
	if hasLast {
		for index, profile := range m.visibleProfiles() {
			if profile.Name == last.Profile {
				m.choices = index
				break
			}
		}
	}
	if active, found, err := config.LoadStartupConfig(); err == nil && found {
		m.activeProfile = active.Profile
	}
	return m
}

func (m *wizardModel) Init() tea.Cmd { return nil }

func (m *wizardModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
	case tea.KeyPressMsg:
		updated, cmd := m.handleKey(msg)
		if m.quit || m.selected {
			return updated, tea.Quit
		}
		return updated, cmd
	case profileLoadResultMsg:
		if msg.err != nil {
			m.message = "Could not start profile: " + msg.err.Error()
			return m, nil
		}
		m.result, m.selected = msg.Config, true
		return m, tea.Quit
	case profileDeleteResultMsg:
		m.deletePending = false
		if msg.err != nil {
			m.message = "Could not delete profile: " + msg.err.Error()
			return m, nil
		}
		oldIndex := m.choices
		m.profiles = msg.profiles
		m.activeProfile = msg.active
		if count := len(m.visibleProfiles()); count == 0 {
			oldIndex = 0
		} else if oldIndex >= count {
			oldIndex = count - 1
		}
		m.choices = oldIndex
		m.message = fmt.Sprintf("Profile %q deleted.", msg.name)
	}
	return m, nil
}

func (m *wizardModel) handleKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	key := msg.Key()
	if m.deletePending {
		return m, nil
	}
	if m.screen == wizardProfile {
		switch {
		case key.Code == tea.KeyEscape:
			m.screen, m.message = wizardMenu, ""
		case key.Code == tea.KeyEnter || key.Code == tea.KeyReturn:
			name := strings.TrimSpace(m.profile.String())
			if _, err := config.ProfileDir(name); err != nil {
				m.message = err.Error()
				return m, nil
			}
			if name == m.blockedProfile {
				m.message = "This profile is already running. Enter a different name or choose another profile."
				return m, nil
			}
			for _, profile := range m.profiles {
				if profile.Name == name {
					m.message = "That profile already exists. Select it from the profile list."
					return m, nil
				}
			}
			exists, err := config.ProfileDirectoryExists(name)
			if err != nil {
				m.message = err.Error()
				return m, nil
			}
			if exists {
				m.message = "That profile already exists. Select it from the profile list."
				return m, nil
			}
			cfg, err := config.NewPeerProfileConfig(name)
			if err != nil {
				m.message = err.Error()
				return m, nil
			}
			m.result, m.selected, m.message = cfg, true, ""
		default:
			m.profile.Key(key)
			m.message = ""
		}
		return m, nil
	}

	switch {
	case key.Code == tea.KeyEscape:
		m.message = ""
	case key.Code == tea.KeyDelete:
		profiles := m.visibleProfiles()
		if m.choices >= len(profiles) {
			m.message = "Select a profile to delete."
			return m, nil
		}
		name := profiles[m.choices].Name
		m.deletePending = true
		m.message = "Deleting profile…"
		return m, deleteProfileCmd(name)
	case strings.EqualFold(key.Text, "q"):
		m.quit = true
	case key.Code == tea.KeyUp:
		if m.choices > 0 {
			m.choices--
		}
	case key.Code == tea.KeyDown:
		if m.choices < m.choiceCount()-1 {
			m.choices++
		}
	case key.Code == tea.KeyPgUp:
		m.movePage(-1)
	case key.Code == tea.KeyPgDown:
		m.movePage(1)
	case key.Code == tea.KeyHome:
		m.choices = 0
	case key.Code == tea.KeyEnd:
		if count := len(m.visibleProfiles()); count > 0 {
			m.choices = count - 1
		} else {
			m.choices = 0
		}
	case key.Code == tea.KeyEnter || key.Code == tea.KeyReturn:
		return m, m.accept()
	}
	return m, nil
}

func (m *wizardModel) choiceCount() int { return len(m.visibleProfiles()) + 2 }

func (m *wizardModel) profilePageSize() int {
	height := m.height
	if height <= 0 {
		height = 24
	}
	footerLines := len(wizardFooterLines(max(16, m.width-4)))
	reserved := 9 + footerLines
	if height < 14 {
		reserved = 4 + footerLines
	}
	if m.message != "" {
		reserved++
	}
	return max(1, height-reserved)
}

func (m *wizardModel) profilePageCount() int {
	count, pageSize := len(m.visibleProfiles()), m.profilePageSize()
	if count == 0 {
		return 1
	}
	return (count + pageSize - 1) / pageSize
}

func (m *wizardModel) currentProfilePage() int {
	count, pageSize := len(m.visibleProfiles()), m.profilePageSize()
	if count == 0 || m.choices >= count {
		return m.profilePageCount() - 1
	}
	return m.choices / pageSize
}

func (m *wizardModel) movePage(direction int) {
	profiles := m.visibleProfiles()
	if len(profiles) == 0 {
		m.choices = 0
		return
	}
	page := min(max(0, m.currentProfilePage()+direction), m.profilePageCount()-1)
	m.choices = min(page*m.profilePageSize(), len(profiles)-1)
}

func (m *wizardModel) visibleProfiles() []config.LocalProfile {
	profiles := make([]config.LocalProfile, 0, len(m.profiles))
	for _, profile := range m.profiles {
		if profile.Name != m.blockedProfile {
			profiles = append(profiles, profile)
		}
	}
	return profiles
}

func (m *wizardModel) accept() tea.Cmd {
	profiles := m.visibleProfiles()
	if m.choices < len(profiles) {
		m.message = "Loading profile…"
		profile := profiles[m.choices]
		return loadProfileCmd(profile.Name)
	}
	if m.choices == len(profiles) {
		m.screen = wizardProfile
		m.profile.Set("")
		m.message = ""
		return nil
	}
	m.quit = true
	return nil
}

func (m *wizardModel) View() tea.View {
	width := max(16, m.width-4)
	var body []string
	if m.screen == wizardProfile {
		body = append(body, brandStyle.Render("PRNL CONNECT")+mutedStyle.Render("  v"+m.version), headingStyle.Render("STARTUP"), "")
		body = append(body, "Enter a name for the new profile:", activeFieldStyle.Render(m.profile.View(width-4)), mutedStyle.Render("A persistent Peer identity and automatic TCP/UDP ports will be created."))
	} else {
		compact := m.height > 0 && m.height < 14
		if compact {
			body = append(body, brandStyle.Render("PRNL CONNECT")+mutedStyle.Render("  v"+m.version)+"  "+headingStyle.Render("STARTUP"))
		} else {
			body = append(body, brandStyle.Render("PRNL CONNECT")+mutedStyle.Render("  v"+m.version), headingStyle.Render("STARTUP"), "", "Select profile:")
		}
		profiles := m.visibleProfiles()
		pageSize := m.profilePageSize()
		page := m.currentProfilePage()
		start := min(page*pageSize, len(profiles))
		end := min(start+pageSize, len(profiles))
		for index := start; index < end; index++ {
			profile := profiles[index]
			label := profile.Name
			if profile.Name == m.activeProfile {
				label += " · last used"
			}
			body = append(body, wizardChoice(index, m.choices, label))
		}
		createIndex := len(profiles)
		if !compact {
			body = append(body, "")
		}
		if len(profiles) == 0 {
			body = append(body, wizardChoice(createIndex, m.choices, "Create first profile"))
		} else {
			body = append(body, wizardChoice(createIndex, m.choices, "Create new profile"))
		}
		body = append(body, wizardChoice(createIndex+1, m.choices, "Quit"))
		if m.message != "" {
			body = append(body, errorStyle.Render(m.message))
		}
		if !compact {
			body = append(body, "")
		}
		body = append(body,
			mutedStyle.Render(fmt.Sprintf("Page %d/%d · %d profiles", page+1, m.profilePageCount(), len(profiles))),
		)
		for _, line := range wizardFooterLines(width) {
			body = append(body, mutedStyle.Render(line))
		}
	}
	if m.screen == wizardProfile && m.message != "" {
		body = append(body, "", errorStyle.Render(m.message))
	}
	for index := range body {
		body[index] = truncateStyled(body[index], width)
	}
	content := strings.Join(body, "\n")
	view := tea.NewView(lipgloss.NewStyle().Padding(0, 2).Render(content))
	view.AltScreen = true
	return view
}

func wizardChoice(index, selected int, label string) string {
	if index == selected {
		return lipgloss.NewStyle().Bold(true).Foreground(colorAccent).Render("› " + label)
	}
	return "  " + label
}

func wizardFooterLines(width int) []string {
	lines := wrapWizardWords("↑/↓ select · PgUp/PgDn page · Enter start · Del delete profile · Q quit", width)
	return append(lines, wrapWizardWords("Del immediately removes identity, settings and local state.", width)...)
}

func wrapWizardWords(value string, width int) []string {
	width = max(1, width)
	words := strings.Fields(value)
	lines := make([]string, 0, 2)
	line := ""
	for _, word := range words {
		candidate := word
		if line != "" {
			candidate = line + " " + word
		}
		if line != "" && lipgloss.Width(candidate) > width {
			lines = append(lines, line)
			line = word
			continue
		}
		line = candidate
	}
	if line != "" {
		lines = append(lines, line)
	}
	return lines
}
