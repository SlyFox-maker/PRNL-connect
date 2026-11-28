package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

type recentConfig struct {
	ListenAddresses []string `json:"listen_addresses"`
	IdentityPath    string   `json:"identity_path"`
	Bootstrap       bool     `json:"bootstrap"`
	BootstrapPeer   string   `json:"bootstrap_peer,omitempty"`
	Profile         string   `json:"profile,omitempty"`
}

// LoadLastRun reads the most recently confirmed interactive startup settings.
func LoadLastRun() (Config, bool, error) {
	path, err := RecentConfigPath()
	if err != nil {
		return Config{}, false, err
	}
	return loadLastRun(path)
}

// LoadProfile reads the most recently confirmed settings for one named profile.
func LoadProfile(profile string) (Config, bool, error) {
	path, err := RecentConfigPathFor(profile)
	if err != nil {
		return Config{}, false, err
	}
	return loadLastRun(path)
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
	if len(saved.ListenAddresses) == 0 || saved.IdentityPath == "" {
		return nil, fmt.Errorf("recent settings are incomplete")
	}
	cfg := Config{
		ListenAddresses: saved.ListenAddresses,
		IdentityPath:    saved.IdentityPath,
		Bootstrap:       saved.Bootstrap,
		BootstrapPeer:   saved.BootstrapPeer,
		Profile:         saved.Profile,
	}
	return &cfg, nil
}

// SaveLastRun stores confirmed startup settings without writing identity material.
func SaveLastRun(cfg Config) error {
	path, err := RecentConfigPathFor(cfg.Profile)
	if err != nil {
		return err
	}
	return saveRecentRun(path, cfg)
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

func saveRecentRun(path string, cfg Config) error {
	data, err := json.MarshalIndent(recentConfig{
		ListenAddresses: cfg.ListenAddresses,
		IdentityPath:    cfg.IdentityPath,
		Bootstrap:       cfg.Bootstrap,
		BootstrapPeer:   cfg.BootstrapPeer,
		Profile:         cfg.Profile,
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
