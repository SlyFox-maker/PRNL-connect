package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

type recentConfig struct {
	ListenAddresses             []string `json:"listen_addresses"`
	PreferredUDPListenAddresses []string `json:"preferred_udp_listen_addresses,omitempty"`
	PortMappingMode             string   `json:"port_mapping_mode,omitempty"`
	IdentityPath                string   `json:"identity_path"`
	Bootstrap                   bool     `json:"bootstrap"`
	BootstrapPeer               string   `json:"bootstrap_peer,omitempty"`
	EntryPoints                 []string `json:"entry_points,omitempty"`
	NetworkID                   string   `json:"network_id,omitempty"`
	Profile                     string   `json:"profile,omitempty"`
	Relay                       bool     `json:"relay,omitempty"`
	RelayMode                   string   `json:"relay_mode,omitempty"`
	RelayMaxReservations        int      `json:"relay_max_reservations,omitempty"`
	RelayMaxCircuits            int      `json:"relay_max_circuits,omitempty"`
	RelayCircuitsPerPeer        int      `json:"relay_circuits_per_peer,omitempty"`
	RelayReservationTTL         string   `json:"relay_reservation_ttl,omitempty"`
	RelayCircuitDuration        string   `json:"relay_circuit_duration,omitempty"`
	RelayCircuitBytes           int64    `json:"relay_circuit_bytes,omitempty"`
	WSSTLSCertFile              string   `json:"wss_tls_cert_file,omitempty"`
	WSSTLSKeyFile               string   `json:"wss_tls_key_file,omitempty"`
	STUNMode                    string   `json:"stun_mode,omitempty"`
	ExternalSTUNMode            string   `json:"external_stun_mode,omitempty"`
	ExternalSTUNAllowRussian    bool     `json:"external_stun_allow_russian,omitempty"`
	ExternalSTUNDenyRussian     bool     `json:"external_stun_deny_russian,omitempty"`
	ExternalSTUNProviders       []string `json:"external_stun_providers,omitempty"`
	EnableLANDiscovery          bool     `json:"enable_lan_discovery,omitempty"`
	CoordinationService         *bool    `json:"coordination_service,omitempty"`
}

type activeProfileConfig struct {
	Profile string `json:"profile"`
}

// ErrIncompleteProfileSettings reports a saved profile settings file that
// cannot start a node because it lacks a listener address or identity path.
var ErrIncompleteProfileSettings = errors.New("recent settings are incomplete")

// LocalProfile describes a locally persisted profile without exposing any
// identity key material. Config contains only settings and paths.
type LocalProfile struct {
	Name   string
	Config Config
}

// ListProfiles returns saved profiles in stable name order. It only reads the
// local profile directory and does not create, migrate, or modify user data.
func ListProfiles() ([]LocalProfile, error) {
	base, err := os.UserConfigDir()
	if err != nil {
		return nil, fmt.Errorf("locate user configuration directory: %w", err)
	}
	root := filepath.Join(base, "pornaul", "profiles")
	entries, err := os.ReadDir(root)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("list local profiles: %w", err)
	}
	byName := make(map[string]LocalProfile)
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		name := entry.Name()
		if _, err := ProfileDir(name); err != nil {
			continue
		}
		cfg, found, err := LoadProfileForStartup(name)
		if err != nil {
			return nil, fmt.Errorf("load profile %q: %w", name, err)
		}
		if !found {
			continue
		}
		byName[name] = LocalProfile{Name: name, Config: cfg}
	}
	// Older releases could save a named profile in the legacy top-level
	// last-run file. Make it selectable without moving or rewriting that file.
	legacy, found, err := LoadLastRun()
	if err != nil {
		return nil, err
	}
	if found && legacy.Profile != "" {
		if _, exists := byName[legacy.Profile]; !exists {
			if _, err := ProfileDir(legacy.Profile); err == nil {
				legacy.Profile = strings.TrimSpace(legacy.Profile)
				if legacy.IdentityPath == "" {
					legacy.IdentityPath = filepath.Join(root, legacy.Profile, "identity.key")
				}
				if legacy.NetworkID == "" {
					legacy.NetworkID = NetworkID
				}
				byName[legacy.Profile] = LocalProfile{Name: legacy.Profile, Config: legacy}
			}
		}
	}
	profiles := make([]LocalProfile, 0, len(byName))
	for _, profile := range byName {
		profiles = append(profiles, profile)
	}
	slices.SortFunc(profiles, func(a, b LocalProfile) int {
		if order := strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)); order != 0 {
			return order
		}
		return strings.Compare(a.Name, b.Name)
	})
	return profiles, nil
}

// LoadLastRun reads the most recently confirmed interactive startup settings.
func LoadLastRun() (Config, bool, error) {
	path, err := RecentConfigPath()
	if err != nil {
		return Config{}, false, err
	}
	return loadLastRun(path)
}

// LoadStartupConfig returns the explicitly most recently used local profile.
func LoadStartupConfig() (Config, bool, error) {
	base, err := os.UserConfigDir()
	if err != nil {
		return Config{}, false, fmt.Errorf("locate user configuration directory: %w", err)
	}
	activePath := filepath.Join(base, "pornaul", "active-profile.json")
	data, err := os.ReadFile(activePath)
	if err == nil {
		var active activeProfileConfig
		if err := json.Unmarshal(data, &active); err != nil {
			return Config{}, false, fmt.Errorf("decode active profile selection: %w", err)
		}
		if active.Profile != "" {
			cfg, found, err := LoadProfileForStartup(active.Profile)
			if err != nil || !found {
				if err == nil {
					err = fmt.Errorf("selected profile %q has no saved settings", active.Profile)
				}
				return Config{}, false, err
			}
			return cfg, true, nil
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return Config{}, false, fmt.Errorf("read active profile selection: %w", err)
	}
	// Unnamed settings may have been written by a one-off CLI invocation in an
	// older release. They are not a selectable profile and must not override a
	// persistent profile on ordinary no-argument startup.
	cfg, found, err := LoadLastRun()
	if err != nil {
		return Config{}, false, err
	}
	if found && cfg.Profile != "" {
		cfg.NetworkID = networkIDOrDefault(cfg.NetworkID)
		return cfg, true, nil
	}
	// Earlier releases stored named profiles without a global active-profile
	// marker. Reuse the most recently modified valid profile settings once.
	profileRoot := filepath.Join(base, "pornaul", "profiles")
	profiles, err := os.ReadDir(profileRoot)
	if errors.Is(err, os.ErrNotExist) {
		return Config{}, false, nil
	}
	if err != nil {
		return Config{}, false, fmt.Errorf("list local profiles: %w", err)
	}
	var selected Config
	var selectedAt time.Time
	for _, profile := range profiles {
		if !profile.IsDir() {
			continue
		}
		path := filepath.Join(profileRoot, profile.Name(), "last-run.json")
		info, err := os.Stat(path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return Config{}, false, fmt.Errorf("inspect local profile %q: %w", profile.Name(), err)
		}
		if !info.ModTime().After(selectedAt) {
			continue
		}
		candidate, found, err := LoadProfileForStartup(profile.Name())
		if err != nil {
			return Config{}, false, err
		}
		if found {
			selected, selectedAt = candidate, info.ModTime()
			selected.Profile = profile.Name()
		}
	}
	if selectedAt.IsZero() {
		return Config{}, false, nil
	}
	selected.NetworkID = networkIDOrDefault(selected.NetworkID)
	return selected, true, nil
}

func networkIDOrDefault(id string) string {
	if id == "" {
		return NetworkID
	}
	return id
}

// LoadProfile reads the most recently confirmed settings for one named profile.
func LoadProfile(profile string) (Config, bool, error) {
	path, err := RecentConfigPathFor(profile)
	if err != nil {
		return Config{}, false, err
	}
	return loadLastRun(path)
}

// LoadProfileForStartup loads saved settings for the Startup Wizard, named
// profile startup, and other profile restoration paths. An incomplete settings
// file is recoverable only when an existing identity file can be preserved.
// In that case, defaults fill only the missing required startup fields.
func LoadProfileForStartup(profile string) (Config, bool, error) {
	path, err := RecentConfigPathFor(profile)
	if err != nil {
		return Config{}, false, err
	}
	cfg, err := loadRecentRun(path)
	incomplete := errors.Is(err, ErrIncompleteProfileSettings)
	if err != nil && !incomplete {
		return Config{}, false, err
	}
	found := cfg != nil && !incomplete
	if !found {
		profileDir, err := ProfileDir(profile)
		if err != nil {
			return Config{}, false, err
		}
		identityCandidates := make([]string, 0, 2)
		if cfg != nil && cfg.IdentityPath != "" {
			identityCandidates = append(identityCandidates, cfg.IdentityPath)
		}
		identityCandidates = append(identityCandidates, filepath.Join(profileDir, "identity.key"))
		identityPath := ""
		for _, candidate := range identityCandidates {
			info, statErr := os.Stat(candidate)
			if errors.Is(statErr, os.ErrNotExist) {
				continue
			}
			if statErr != nil {
				return Config{}, false, fmt.Errorf("inspect profile identity: %w", statErr)
			}
			if !info.Mode().IsRegular() {
				return Config{}, false, errors.New("profile identity path is not a regular file")
			}
			identityPath = candidate
			break
		}
		if identityPath == "" {
			return Config{}, false, nil
		}
		defaults, err := NewPeerProfileConfig(profile)
		if err != nil {
			return Config{}, false, err
		}
		if cfg == nil {
			cfg = &defaults
		}
		if cfg.IdentityPath == "" || cfg.IdentityPath != identityPath {
			cfg.IdentityPath = identityPath
		}
		if len(cfg.ListenAddresses) == 0 {
			cfg.ListenAddresses = defaults.ListenAddresses
		}
		if cfg.NetworkID == "" {
			cfg.NetworkID = NetworkID
		}
		found = true
	}
	cfg.Profile = profile
	if cfg.NetworkID == "" {
		cfg.NetworkID = NetworkID
	}
	return *cfg, true, nil
}

func loadLastRun(path string) (Config, bool, error) {
	cfg, err := loadRecentRun(path)
	if errors.Is(err, os.ErrNotExist) {
		return Config{}, false, nil
	}
	if err != nil {
		return Config{}, false, err
	}
	if cfg == nil {
		return Config{}, false, nil
	}
	return *cfg, true, nil
}

func loadRecentRun(path string) (*Config, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read recent settings: %w", err)
	}
	var saved recentConfig
	if err := json.Unmarshal(data, &saved); err != nil {
		return nil, fmt.Errorf("decode recent settings: %w", err)
	}
	cfg := Config{
		ListenAddresses:             saved.ListenAddresses,
		PreferredUDPListenAddresses: append([]string(nil), saved.PreferredUDPListenAddresses...),
		PortMappingMode:             saved.PortMappingMode,
		IdentityPath:                saved.IdentityPath,
		Bootstrap:                   saved.Bootstrap,
		BootstrapPeer:               saved.BootstrapPeer,
		EntryPoints:                 append([]string(nil), saved.EntryPoints...),
		NetworkID:                   networkIDOrDefault(saved.NetworkID),
		Profile:                     saved.Profile,
		Relay:                       saved.Relay,
		RelayMode:                   saved.RelayMode,
		RelayMaxReservations:        saved.RelayMaxReservations,
		RelayMaxCircuits:            saved.RelayMaxCircuits,
		RelayCircuitsPerPeer:        saved.RelayCircuitsPerPeer,
		RelayCircuitBytes:           saved.RelayCircuitBytes,
		WSSTLSCertFile:              saved.WSSTLSCertFile,
		WSSTLSKeyFile:               saved.WSSTLSKeyFile,
		STUNMode:                    saved.STUNMode,
		ExternalSTUNMode:            saved.ExternalSTUNMode,
		ExternalSTUNAllowRussian:    saved.ExternalSTUNAllowRussian,
		ExternalSTUNDenyRussian:     saved.ExternalSTUNDenyRussian,
		ExternalSTUNProviders:       append([]string(nil), saved.ExternalSTUNProviders...),
		EnableLANDiscovery:          saved.EnableLANDiscovery,
	}
	if saved.CoordinationService != nil {
		cfg.CoordinationService = *saved.CoordinationService
	}
	if saved.RelayCircuitDuration != "" {
		cfg.RelayCircuitDuration, err = time.ParseDuration(saved.RelayCircuitDuration)
		if err != nil {
			return nil, fmt.Errorf("invalid saved relay circuit duration: %w", err)
		}
	}
	if saved.RelayReservationTTL != "" {
		cfg.RelayReservationTTL, err = time.ParseDuration(saved.RelayReservationTTL)
		if err != nil {
			return nil, fmt.Errorf("invalid saved relay reservation TTL: %w", err)
		}
	}
	if len(saved.ListenAddresses) == 0 || saved.IdentityPath == "" {
		return &cfg, ErrIncompleteProfileSettings
	}
	return &cfg, nil
}

// SaveLastRun stores confirmed startup settings without writing identity material.
func SaveLastRun(cfg Config) error {
	if cfg.Profile == "" {
		return errors.New("a named profile is required to save startup settings")
	}
	if len(cfg.ListenAddresses) == 0 || cfg.IdentityPath == "" {
		return ErrIncompleteProfileSettings
	}
	path, err := RecentConfigPathFor(cfg.Profile)
	if err != nil {
		return err
	}
	if cfg.NetworkID == "" {
		cfg.NetworkID = NetworkID
	}
	if err := saveRecentRun(path, cfg); err != nil {
		return err
	}
	base, err := os.UserConfigDir()
	if err != nil {
		return fmt.Errorf("locate user configuration directory: %w", err)
	}
	marker := filepath.Join(base, "pornaul", "active-profile.json")
	if err := os.MkdirAll(filepath.Dir(marker), 0700); err != nil {
		return fmt.Errorf("create active profile directory: %w", err)
	}
	data, err := json.Marshal(activeProfileConfig{Profile: cfg.Profile})
	if err != nil {
		return fmt.Errorf("encode active profile selection: %w", err)
	}
	if err := os.WriteFile(marker, append(data, '\n'), 0600); err != nil {
		return fmt.Errorf("save active profile selection: %w", err)
	}
	return nil
}

// RecentConfigPath returns the platform-specific user configuration path.
func RecentConfigPath() (string, error) {
	return RecentConfigPathFor("")
}

func RecentConfigPathFor(profile string) (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", fmt.Errorf("locate user configuration directory: %w", err)
	}
	base := filepath.Join(dir, "pornaul")
	if profile != "" {
		profileDir, err := ProfileDir(profile)
		if err != nil {
			return "", err
		}
		base = profileDir
	}
	return filepath.Join(base, "last-run.json"), nil
}

// ProfileDir returns the isolated settings and identity directory for a named profile.
func ProfileDir(profile string) (string, error) {
	profile = strings.TrimSpace(profile)
	if profile == "" || len(profile) > 64 {
		return "", fmt.Errorf("profile name must contain 1–64 characters")
	}
	for _, char := range profile {
		if !(char >= 'a' && char <= 'z' || char >= 'A' && char <= 'Z' || char >= '0' && char <= '9' || char == '-' || char == '_') {
			return "", fmt.Errorf("profile name may contain only letters, numbers, '-' and '_'")
		}
	}
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", fmt.Errorf("locate user configuration directory: %w", err)
	}
	return filepath.Join(dir, "pornaul", "profiles", profile), nil
}

// ProfileDirectoryExists reports whether a profile name already has a local
// directory, including an incomplete profile, without creating or modifying it.
func ProfileDirectoryExists(profile string) (bool, error) {
	dir, err := ProfileDir(profile)
	if err != nil {
		return false, err
	}
	_, err = os.Stat(dir)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("inspect profile directory: %w", err)
	}
	return true, nil
}

func saveRecentRun(path string, cfg Config) error {
	coordinationService := cfg.CoordinationService
	data, err := json.MarshalIndent(recentConfig{
		ListenAddresses:             cfg.ListenAddresses,
		PreferredUDPListenAddresses: append([]string(nil), cfg.PreferredUDPListenAddresses...),
		PortMappingMode:             cfg.PortMappingMode,
		IdentityPath:                cfg.IdentityPath,
		Bootstrap:                   cfg.Bootstrap,
		BootstrapPeer:               cfg.BootstrapPeer,
		EntryPoints:                 append([]string(nil), cfg.EntryPoints...),
		NetworkID:                   networkIDOrDefault(cfg.NetworkID),
		Profile:                     cfg.Profile,
		Relay:                       cfg.Relay,
		RelayMode:                   cfg.RelayMode,
		RelayMaxReservations:        cfg.RelayMaxReservations,
		RelayMaxCircuits:            cfg.RelayMaxCircuits,
		RelayCircuitsPerPeer:        cfg.RelayCircuitsPerPeer,
		RelayReservationTTL:         cfg.RelayReservationTTL.String(),
		RelayCircuitDuration:        cfg.RelayCircuitDuration.String(),
		RelayCircuitBytes:           cfg.RelayCircuitBytes,
		WSSTLSCertFile:              cfg.WSSTLSCertFile,
		WSSTLSKeyFile:               cfg.WSSTLSKeyFile,
		STUNMode:                    cfg.STUNMode,
		ExternalSTUNMode:            cfg.ExternalSTUNMode,
		ExternalSTUNAllowRussian:    cfg.ExternalSTUNAllowRussian,
		ExternalSTUNDenyRussian:     cfg.ExternalSTUNDenyRussian,
		ExternalSTUNProviders:       append([]string(nil), cfg.ExternalSTUNProviders...),
		EnableLANDiscovery:          cfg.EnableLANDiscovery,
		CoordinationService:         &coordinationService,
	}, "", "  ")
	if err != nil {
		return fmt.Errorf("encode recent settings: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return fmt.Errorf("create settings directory: %w", err)
	}
	if err := os.WriteFile(path, append(data, '\n'), 0600); err != nil {
		return fmt.Errorf("write recent settings: %w", err)
	}
	return nil
}
