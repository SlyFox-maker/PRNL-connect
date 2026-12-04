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
}

type profileLoadResultMsg struct {
	name string
	config.Config
	err error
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
	}
	return m, nil
}

func (m *wizardModel) handleKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	key := msg.Key()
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
	case key.Code == tea.KeyEnter || key.Code == tea.KeyReturn:
		return m, m.accept()
	}
	return m, nil
}

func (m *wizardModel) choiceCount() int { return len(m.visibleProfiles()) + 2 }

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
	body = append(body, brandStyle.Render("PRNL CONNECT")+mutedStyle.Render("  v"+m.version), headingStyle.Render("STARTUP"), "")
	if m.screen == wizardProfile {
		body = append(body, "Enter a name for the new profile:", activeFieldStyle.Render(m.profile.View(width-4)), mutedStyle.Render("A persistent Peer identity and automatic TCP/UDP ports will be created."))
	} else {
		body = append(body, "Select profile:", "")
		profiles := m.visibleProfiles()
		for index, profile := range profiles {
			label := profile.Name
			if profile.Name == m.activeProfile {
				label += " · last used"
			}
			body = append(body, wizardChoice(index, m.choices, label))
		}
		createIndex := len(profiles)
		if len(profiles) == 0 {
			body = append(body, wizardChoice(createIndex, m.choices, "Create first profile"))
		} else {
			body = append(body, wizardChoice(createIndex, m.choices, "Create new profile"))
		}
		body = append(body, wizardChoice(createIndex+1, m.choices, "Quit"))
	}
	if m.message != "" {
		body = append(body, "", errorStyle.Render(m.message))
	}
	body = append(body, "", mutedStyle.Render("↑/↓ select · Enter start · Q quit"))
	for index := range body {
		body[index] = truncateStyled(body[index], width)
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
