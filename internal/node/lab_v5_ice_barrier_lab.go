//go:build pornaul_lab && linux

package node

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

// waitInteractiveV5LabCheckBarrier is a temporary, lab-build-only diagnostic
// hook. It reproduces NAT.6.2's release-after-gather barrier without exposing
// a production setting or changing the default Invite lifecycle.
func waitInteractiveV5LabCheckBarrier(ctx context.Context) error {
	directory := os.Getenv("PRNL_LAB_V5_CHECK_BARRIER_DIR")
	if directory == "" {
		return nil
	}
	if !filepath.IsAbs(directory) || filepath.Clean(directory) != directory {
		return errors.New("lab ICE barrier path is invalid")
	}
	role := os.Getenv("PRNL_LAB_TRACE_ROLE")
	if role != "invite-initiator" && role != "invite-responder" {
		return errors.New("lab ICE barrier role is invalid")
	}
	info, err := os.Lstat(directory)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 || info.Mode().Perm()&0o077 != 0 {
		return errors.New("lab ICE barrier directory is not private")
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || int(stat.Uid) != os.Geteuid() {
		return errors.New("lab ICE barrier directory is not task-owned")
	}
	ready := filepath.Join(directory, role+".ready")
	file, err := os.OpenFile(ready, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return errors.New("lab ICE barrier readiness could not be recorded")
	}
	if err := file.Close(); err != nil {
		return errors.New("lab ICE barrier readiness could not be closed")
	}
	release := filepath.Join(directory, "release")
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		if releaseInfo, err := os.Lstat(release); err == nil {
			if !releaseInfo.Mode().IsRegular() || releaseInfo.Mode()&os.ModeSymlink != 0 ||
				releaseInfo.Mode().Perm() != 0o600 || releaseInfo.Size() != 0 {
				return errors.New("lab ICE barrier release marker is invalid")
			}
			return nil
		} else if !os.IsNotExist(err) {
			return errors.New("lab ICE barrier release marker could not be checked")
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}
