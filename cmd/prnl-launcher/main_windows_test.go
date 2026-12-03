//go:build windows

package main

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestWindowsTerminalArgsStartNewWindowInLauncherDirectory(t *testing.T) {
	cwd := filepath.Join(t.TempDir(), "workspace with spaces")
	core := filepath.Join(t.TempDir(), "pornaul.exe")
	want := []string{"-w", "new", "nt", "-d", cwd, core}
	if got := windowsTerminalArgs(cwd, core); !reflect.DeepEqual(got, want) {
		t.Fatalf("Windows Terminal arguments = %#v, want %#v", got, want)
	}
}

func TestTerminalCandidatesPreferInstalledWindowsTerminal(t *testing.T) {
	applicationDir := t.TempDir()
	installed := filepath.Join(t.TempDir(), "installed wt.exe")
	localAppData := t.TempDir()
	alias := filepath.Join(localAppData, "Microsoft", "WindowsApps", "wt.exe")
	bundled := filepath.Join(applicationDir, "terminal", "wt.exe")
	for _, path := range []string{installed, alias, bundled} {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("test executable"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("LOCALAPPDATA", localAppData)
	lookPath := func(name string) (string, error) {
		if name != "wt.exe" {
			t.Fatalf("unexpected executable lookup: %s", name)
		}
		return installed, nil
	}
	isFile := func(path string) bool { _, err := os.Stat(path); return err == nil }
	if got := terminalCandidates(applicationDir, lookPath, isFile); !reflect.DeepEqual(got, []string{installed, alias, bundled}) {
		t.Fatalf("terminal candidates = %#v, want installed then bundled", got)
	}
	if got := terminalCandidates(applicationDir, func(string) (string, error) { return "", errors.New("not installed") }, isFile); !reflect.DeepEqual(got, []string{alias, bundled}) {
		t.Fatalf("WindowsApps alias fallback candidates = %#v, want alias then bundled", got)
	}
	t.Setenv("LOCALAPPDATA", t.TempDir())
	if got := terminalCandidates(applicationDir, func(string) (string, error) { return "", errors.New("not installed") }, isFile); !reflect.DeepEqual(got, []string{bundled}) {
		t.Fatalf("bundled fallback candidates = %#v, want only %q", got, bundled)
	}
}

func TestNonInteractiveAndExplicitInvocationsBypassTerminal(t *testing.T) {
	for _, test := range []struct {
		name        string
		args        []string
		interactive bool
		want        bool
	}{
		{name: "double click", interactive: true, want: true},
		{name: "redirected stdin", interactive: false},
		{name: "automation", args: []string{"invite", "show"}, interactive: true},
		{name: "headless", args: []string{"-headless"}, interactive: true},
		{name: "daemon", args: []string{"daemon", "status"}, interactive: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			if got := shouldLaunchTerminal(test.args, test.interactive); got != test.want {
				t.Fatalf("shouldLaunchTerminal(%v, %t) = %t, want %t", test.args, test.interactive, got, test.want)
			}
		})
	}
}
