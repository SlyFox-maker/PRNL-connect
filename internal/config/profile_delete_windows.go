//go:build windows

package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Windows cannot rename a directory while a file in that directory is open.
// Keep the exclusive identity lock in place while removing profile data, then
// leave only the lock file and its parent directories to avoid a lock gap.
func deleteProfileDataLocked(profileDir, _ string, identityPath string, release func()) error {
	err := removeProfileContentsExceptLock(profileDir, identityPath+".lock")
	release()
	return err
}

func removeProfileContentsExceptLock(profileDir, lockPath string) error {
	profileDir, err := filepath.Abs(profileDir)
	if err != nil {
		return fmt.Errorf("resolve profile directory: %w", err)
	}
	lockPath, err = filepath.Abs(lockPath)
	if err != nil {
		return fmt.Errorf("resolve identity lock path: %w", err)
	}
	rel, err := filepath.Rel(profileDir, lockPath)
	if err != nil || rel == "." || rel == ".." || filepath.IsAbs(rel) || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return errors.New("identity lock is outside the profile directory")
	}
	keep := strings.Split(rel, string(filepath.Separator))
	found, err := removeProfileContentsExcept(profileDir, keep)
	if err != nil {
		return err
	}
	if !found {
		return errors.New("identity lock disappeared during profile deletion")
	}
	return nil
}

func removeProfileContentsExcept(directory string, keep []string) (bool, error) {
	entries, err := os.ReadDir(directory)
	if err != nil {
		return false, fmt.Errorf("read profile directory: %w", err)
	}
	lockFound := false
	var removeErr error
	for _, entry := range entries {
		path := filepath.Join(directory, entry.Name())
		if len(keep) > 0 && strings.EqualFold(entry.Name(), keep[0]) {
			if len(keep) == 1 {
				info, err := os.Lstat(path)
				if err != nil {
					removeErr = errors.Join(removeErr, fmt.Errorf("inspect identity lock: %w", err))
					continue
				}
				if info.Mode()&os.ModeSymlink != 0 || info.IsDir() {
					removeErr = errors.Join(removeErr, errors.New("identity lock path is not a regular file"))
					continue
				}
				lockFound = true
				continue
			}
			info, err := os.Lstat(path)
			if err != nil {
				removeErr = errors.Join(removeErr, fmt.Errorf("inspect identity lock directory: %w", err))
				continue
			}
			if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
				removeErr = errors.Join(removeErr, errors.New("identity lock parent is not a directory"))
				continue
			}
			found, err := removeProfileContentsExcept(path, keep[1:])
			lockFound = lockFound || found
			removeErr = errors.Join(removeErr, err)
			continue
		}
		if err := os.RemoveAll(path); err != nil {
			removeErr = errors.Join(removeErr, fmt.Errorf("remove profile entry %q: %w", entry.Name(), err))
		}
	}
	return lockFound, removeErr
}
