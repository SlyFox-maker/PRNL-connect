//go:build !windows

package config

import (
	"fmt"
	"os"
	"path/filepath"
)

func deleteProfileDataLocked(profileDir, root string, _ string, release func()) error {
	holding, err := os.MkdirTemp(root, ".profile-delete-")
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
		return fmt.Errorf("profile was removed from the list, but some local files could not be deleted: %w", err)
	}
	return nil
}
