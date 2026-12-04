package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/pornaul/pornaul/internal/identity"
)

// DeleteProfile removes one named profile and its local state. The profile is
// first detached from the selectable profile directory while its identity
// lock is held, then the lock is released before deleting files (required on
// Windows). Identity paths outside the selected profile are rejected.
func DeleteProfile(name string) error {
	profileDir, err := ProfileDir(name)
	if err != nil {
		return err
	}
	profileDir, err = filepath.Abs(profileDir)
	if err != nil {
		return fmt.Errorf("resolve profile path: %w", err)
	}
	root := filepath.Dir(profileDir)
	rootAbs, err := filepath.Abs(root)
	if err != nil {
		return fmt.Errorf("resolve profile root: %w", err)
	}
	rel, err := filepath.Rel(rootAbs, profileDir)
	if err != nil || rel != name {
		return errors.New("unsafe profile path")
	}

	info, err := os.Lstat(profileDir)
	directoryExists := err == nil
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("inspect profile: %w", err)
	}
	if directoryExists && (!info.IsDir() || info.Mode()&os.ModeSymlink != 0) {
		return errors.New("profile path is not a safe directory")
	}

	legacyPath, activePath, err := profileSelectionPaths()
	if err != nil {
		return err
	}
	legacy, legacyFound, err := loadLastRun(legacyPath)
	if err != nil {
		return fmt.Errorf("inspect legacy profile settings: %w", err)
	}
	legacyMatches := legacyFound && legacy.Profile == name
	active, activeFound, err := readActiveProfile(activePath)
	if err != nil {
		return err
	}

	var deletionErr error
	if directoryExists {
		cfg, found, err := LoadProfile(name)
		if err != nil {
			return fmt.Errorf("inspect profile settings: %w", err)
		}
		identityPath := filepath.Join(profileDir, "identity.key")
		if found && cfg.IdentityPath != "" {
			identityPath = cfg.IdentityPath
		}
		if err := ensureWithinProfile(profileDir, identityPath); err != nil {
			return fmt.Errorf("cannot delete profile: %w", err)
		}
		if err := rejectSymlinkComponents(profileDir, identityPath); err != nil {
			return fmt.Errorf("cannot delete profile: %w", err)
		}

		release, err := identity.AcquireProfileLock(identityPath)
		if err != nil {
			if errors.Is(err, identity.ErrProfileInUse) {
				return fmt.Errorf("profile is in use by a running Core or another process")
			}
			return fmt.Errorf("lock profile before deletion: %w", err)
		}

		// Create a unique holding directory in the trusted profile root, then
		// atomically move only this profile beneath it. Do not follow symlinks.
		holding, err := os.MkdirTemp(rootAbs, ".profile-delete-")
		if err != nil {
			release()
			return fmt.Errorf("prepare profile deletion: %w", err)
		}
		detached := filepath.Join(holding, "profile")
		if err := os.Rename(profileDir, detached); err != nil {
			release()
			_ = os.Remove(holding)
			return fmt.Errorf("detach profile: %w", err)
		}
		release()
		if err := os.RemoveAll(holding); err != nil {
			// The profile is no longer selectable, but report incomplete cleanup.
			deletionErr = fmt.Errorf("profile was removed from the list, but some local files could not be deleted: %w", err)
		}
	}

	if legacyMatches {
		if err := os.Remove(legacyPath); err != nil && !errors.Is(err, os.ErrNotExist) {
			deletionErr = errors.Join(deletionErr, fmt.Errorf("remove legacy profile settings: %w", err))
		}
	}
	if activeFound && active == name {
		profiles, err := ListProfiles()
		if err != nil {
			deletionErr = errors.Join(deletionErr, fmt.Errorf("update last-used profile: %w", err))
		} else {
			next := mostRecentlyUsedProfile(profiles)
			if next == "" {
				if err := os.Remove(activePath); err != nil && !errors.Is(err, os.ErrNotExist) {
					deletionErr = errors.Join(deletionErr, fmt.Errorf("clear last-used profile: %w", err))
				}
			} else if err := writeActiveProfile(activePath, next); err != nil {
				deletionErr = errors.Join(deletionErr, fmt.Errorf("update last-used profile: %w", err))
			}
		}
	}
	return deletionErr
}

func ensureWithinProfile(profileDir, candidate string) error {
	absolute, err := filepath.Abs(candidate)
	if err != nil {
		return fmt.Errorf("resolve identity path: %w", err)
	}
	rel, err := filepath.Rel(profileDir, absolute)
	if err != nil || rel == "." || rel == ".." || filepath.IsAbs(rel) || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return errors.New("identity is stored outside the selected profile folder; refusing to delete data outside that folder")
	}
	return nil
}

func rejectSymlinkComponents(profileDir, candidate string) error {
	rel, err := filepath.Rel(profileDir, candidate)
	if err != nil || rel == "." || rel == ".." || filepath.IsAbs(rel) || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return errors.New("identity is stored outside the selected profile folder; refusing to delete data outside that folder")
	}
	current := profileDir
	parts := strings.Split(rel, string(filepath.Separator))
	for index, part := range parts {
		current = filepath.Join(current, part)
		info, err := os.Lstat(current)
		if errors.Is(err, os.ErrNotExist) {
			break
		}
		if err != nil {
			return fmt.Errorf("inspect identity path: %w", err)
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return errors.New("identity path contains a symbolic link; refusing to delete outside data")
		}
		if index < len(parts)-1 && !info.IsDir() {
			return errors.New("identity path parent is not a directory")
		}
	}
	return nil
}

func profileSelectionPaths() (legacyPath, activePath string, err error) {
	base, err := os.UserConfigDir()
	if err != nil {
		return "", "", fmt.Errorf("locate user configuration directory: %w", err)
	}
	root := filepath.Join(base, "pornaul")
	return filepath.Join(root, "last-run.json"), filepath.Join(root, "active-profile.json"), nil
}

func readActiveProfile(path string) (string, bool, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("read active profile selection: %w", err)
	}
	var active activeProfileConfig
	if err := json.Unmarshal(data, &active); err != nil {
		return "", false, fmt.Errorf("decode active profile selection: %w", err)
	}
	return active.Profile, active.Profile != "", nil
}

func writeActiveProfile(path, profile string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	data, err := json.Marshal(activeProfileConfig{Profile: profile})
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(data, '\n'), 0600)
}

func mostRecentlyUsedProfile(profiles []LocalProfile) string {
	selected := ""
	var selectedAtTime int64
	for _, profile := range profiles {
		path, err := RecentConfigPathFor(profile.Name)
		if err != nil {
			continue
		}
		info, err := os.Stat(path)
		if err != nil {
			continue
		}
		modified := info.ModTime().UnixNano()
		if selected == "" || modified > selectedAtTime {
			selected, selectedAtTime = profile.Name, modified
		}
	}
	if selected == "" && len(profiles) > 0 {
		selected = profiles[0].Name
	}
	return selected
}
