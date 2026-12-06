package config

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/pornaul/pornaul/internal/identity"
)

func makeProfileForDeletion(t *testing.T, name string) (string, string) {
	t.Helper()
	dir, err := ProfileDir(name)
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := NewPeerProfileConfig(name)
	if err != nil {
		t.Fatal(err)
	}
	if err := SaveLastRun(cfg); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfg.IdentityPath, []byte("test-only identity material"), 0600); err != nil {
		t.Fatal(err)
	}
	return dir, cfg.IdentityPath
}

func TestDeleteProfileRemovesOnlySelectedAndUpdatesLastUsed(t *testing.T) {
	setTestUserConfigDir(t)
	alphaDir, alphaIdentity := makeProfileForDeletion(t, "alpha")
	betaDir, betaIdentity := makeProfileForDeletion(t, "beta")
	if err := os.WriteFile(filepath.Join(alphaDir, "network-state.json"), []byte("alpha-state"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(betaDir, "network-state.json"), []byte("beta-state"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := DeleteProfile("beta"); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS == "windows" {
		entries, err := os.ReadDir(betaDir)
		if err != nil {
			t.Fatalf("Windows deletion should leave the lock container: %v", err)
		}
		if len(entries) != 1 || entries[0].Name() != filepath.Base(betaIdentity)+".lock" {
			t.Fatalf("deleted profile retained unexpected data: %v", entries)
		}
		profiles, err := ListProfiles()
		if err != nil {
			t.Fatal(err)
		}
		for _, profile := range profiles {
			if profile.Name == "beta" {
				t.Fatal("deleted profile remains selectable")
			}
		}
	} else if _, err := os.Stat(betaDir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("deleted profile directory remains: %v", err)
	}
	for _, path := range []string{alphaIdentity, filepath.Join(alphaDir, "last-run.json"), filepath.Join(alphaDir, "network-state.json")} {
		if _, err := os.Stat(path); err != nil {
			t.Fatalf("neighbor profile data %q was changed: %v", path, err)
		}
	}
	if _, err := os.Stat(betaIdentity); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("selected identity remains: %v", err)
	}
	active, found, err := LoadStartupConfig()
	if err != nil || !found || active.Profile != "alpha" {
		t.Fatalf("last-used profile was not updated: profile=%q found=%t err=%v", active.Profile, found, err)
	}
	release, err := identity.AcquireProfileLock(betaIdentity)
	if err != nil {
		t.Fatalf("deleted profile lock was not released: %v", err)
	}
	release()
}

func TestDeleteProfileRefusesAnActiveIdentityLock(t *testing.T) {
	setTestUserConfigDir(t)
	dir, identityPath := makeProfileForDeletion(t, "locked")
	release, err := identity.AcquireProfileLock(identityPath)
	if err != nil {
		t.Fatal(err)
	}
	err = DeleteProfile("locked")
	release()
	if err == nil || !strings.Contains(err.Error(), "in use") {
		t.Fatalf("active profile deletion error = %v", err)
	}
	for _, path := range []string{dir, identityPath, filepath.Join(dir, "last-run.json")} {
		if _, err := os.Stat(path); err != nil {
			t.Fatalf("locked profile data %q was removed: %v", path, err)
		}
	}
}

func TestDeleteProfileRejectsIdentityOutsideSelectedDirectory(t *testing.T) {
	setTestUserConfigDir(t)
	dir, _ := makeProfileForDeletion(t, "custom")
	externalIdentity := filepath.Join(t.TempDir(), "identity.key")
	if err := os.WriteFile(externalIdentity, []byte("preserve me"), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := NewPeerProfileConfig("custom")
	if err != nil {
		t.Fatal(err)
	}
	cfg.IdentityPath = externalIdentity
	if err := SaveLastRun(cfg); err != nil {
		t.Fatal(err)
	}
	err = DeleteProfile("custom")
	if err == nil || !strings.Contains(err.Error(), "outside the selected profile") {
		t.Fatalf("external identity was not rejected safely: %v", err)
	}
	for _, path := range []string{dir, externalIdentity} {
		if _, err := os.Stat(path); err != nil {
			t.Fatalf("refused deletion changed %q: %v", path, err)
		}
	}
}

func TestDeleteProfileDoesNotFollowProfileSymlink(t *testing.T) {
	if os.PathSeparator == '\\' {
		t.Skip("creating symlinks requires elevated privileges on some Windows systems")
	}
	setTestUserConfigDir(t)
	outside := t.TempDir()
	marker := filepath.Join(outside, "keep.txt")
	if err := os.WriteFile(marker, []byte("preserve"), 0600); err != nil {
		t.Fatal(err)
	}
	link, err := ProfileDir("linked")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(link), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, link); err != nil {
		t.Fatal(err)
	}
	if err := DeleteProfile("linked"); err == nil {
		t.Fatal("profile symlink was accepted for deletion")
	}
	if _, err := os.Stat(marker); err != nil {
		t.Fatalf("outside target was affected: %v", err)
	}
}

func TestDeleteProfileRejectsIdentitySymlinkToOutside(t *testing.T) {
	if os.PathSeparator == '\\' {
		t.Skip("creating symlinks requires elevated privileges on some Windows systems")
	}
	setTestUserConfigDir(t)
	dir, identityPath := makeProfileForDeletion(t, "linked-identity")
	outside := filepath.Join(t.TempDir(), "identity.key")
	if err := os.WriteFile(outside, []byte("preserve"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(identityPath); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, identityPath); err != nil {
		t.Fatal(err)
	}
	if err := DeleteProfile("linked-identity"); err == nil || !strings.Contains(err.Error(), "symbolic link") {
		t.Fatalf("identity symlink was not rejected safely: %v", err)
	}
	for _, path := range []string{dir, outside} {
		if _, err := os.Stat(path); err != nil {
			t.Fatalf("refused deletion changed %q: %v", path, err)
		}
	}
}

func TestDeleteProfileRejectsPathTraversal(t *testing.T) {
	setTestUserConfigDir(t)
	if err := DeleteProfile("../outside"); err == nil {
		t.Fatal("path traversal profile name was accepted")
	}
}
