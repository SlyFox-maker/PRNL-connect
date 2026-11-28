package config

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestRecentSettingsRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "pornaul", "last-run.json")
	want := Config{
		ListenAddresses: []string{"/ip4/0.0.0.0/tcp/4101"},
		IdentityPath:    "data/identity.key",
		Bootstrap:       true,
	}
	if err := saveRecentRun(path, want); err != nil {
		t.Fatal(err)
	}
	got, err := loadRecentRun(path)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(*got, want) {
		t.Fatalf("loaded settings = %#v, want %#v", got, want)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0600 {
		t.Fatalf("settings permissions = %o, want 600", info.Mode().Perm())
	}
}

func TestLoadRecentSettingsMissingAndMalformed(t *testing.T) {
	missingPath := filepath.Join(t.TempDir(), "missing.json")
	missing, found, err := loadLastRun(missingPath)
	if err != nil || found || missing.IdentityPath != "" {
		t.Fatalf("missing settings = %#v, found=%t, err=%v; want empty, false, nil", missing, found, err)
	}
	path := filepath.Join(t.TempDir(), "broken.json")
	if err := os.WriteFile(path, []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := loadRecentRun(path); err == nil {
		t.Fatal("malformed settings should return an error")
	}
}
