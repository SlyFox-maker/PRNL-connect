package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/pornaul/pornaul/internal/config"
	"github.com/pornaul/pornaul/internal/identity"
	"github.com/pornaul/pornaul/internal/localapi"
)

func TestAutomationCommandParsingAndTimeoutBounds(t *testing.T) {
	options, args, err := parseAutomationOptions([]string{"invite", "accept", "--profile", "lab", "--input", "invite.txt", "--json", "--timeout", "45s"})
	if err != nil {
		t.Fatal(err)
	}
	if options.profile != "lab" || options.input != "invite.txt" || !options.json || options.timeout != 45*time.Second || strings.Join(args, " ") != "invite accept" {
		t.Fatalf("unexpected parsed automation options: %+v %v", options, args)
	}
	if _, _, err := parseAutomationOptions([]string{"status", "--timeout", "6m"}); err == nil {
		t.Fatal("timeout beyond the IPC maximum was accepted")
	}
	if _, _, err := parseAutomationOptions([]string{"status", "--timeout", "1ns"}); err == nil {
		t.Fatal("timeout below the millisecond IPC resolution was accepted")
	}
	command, mapped, err := mapAutomationCommand("daemon.stop", nil)
	if err != nil || command != "daemon.stop" || len(mapped) != 0 {
		t.Fatalf("daemon stop mapping: command=%q args=%v err=%v", command, mapped, err)
	}
	if _, _, err := mapAutomationCommand("invite", []string{"surprise"}); err == nil {
		t.Fatal("unknown invite command was accepted")
	}
	if _, err := parseEventLimit([]string{"12oops"}); err == nil {
		t.Fatal("event limit with trailing non-numeric data was accepted")
	}
	response := localapi.Response{Version: localapi.ProtocolVersion, OK: false, Code: "dial_failed", Error: "complete underlying transport error"}
	var responseBytes []byte
	responseBytes, err = json.Marshal(response)
	if err != nil || !strings.Contains(string(responseBytes), "complete underlying transport error") {
		t.Fatalf("local API error response was truncated or lost: %s %v", responseBytes, err)
	}
	if localapi.MaxRequestTimeout != 5*time.Minute {
		t.Fatalf("unexpected bounded IPC maximum: %s", localapi.MaxRequestTimeout)
	}
}

func TestDaemonStartupRestoresNamedProfileWithoutChangingItsListenPorts(t *testing.T) {
	userConfig := t.TempDir()
	if runtime.GOOS == "windows" {
		t.Setenv("APPDATA", userConfig)
	} else {
		t.Setenv("XDG_CONFIG_HOME", userConfig)
	}
	profileDir, err := config.ProfileDir("daemon-test")
	if err != nil {
		t.Fatal(err)
	}
	want := config.Config{Profile: "daemon-test", IdentityPath: filepath.Join(profileDir, "identity.key"),
		ListenAddresses: []string{"/ip4/0.0.0.0/tcp/41001", "/ip4/0.0.0.0/udp/41002/quic-v1"},
		NetworkID:       config.NetworkID, RelayMode: "disabled", STUNMode: "disabled"}
	if err := config.SaveLastRun(want); err != nil {
		t.Fatal(err)
	}
	got, err := daemonStartupConfig([]string{"--profile", "daemon-test"})
	if err != nil {
		t.Fatal(err)
	}
	if got.Profile != want.Profile || got.IdentityPath != want.IdentityPath || strings.Join(got.ListenAddresses, ",") != strings.Join(want.ListenAddresses, ",") || !got.Daemon {
		t.Fatalf("daemon start did not restore the confirmed profile: got=%+v want=%+v", got, want)
	}
	if _, err := daemonStartupConfig([]string{"--profile", "missing-profile"}); err == nil {
		t.Fatal("daemon start accepted a profile without saved configuration")
	}
	if _, err := os.Stat(filepath.Join(profileDir, "identity.key")); !os.IsNotExist(err) {
		t.Fatalf("configuration test unexpectedly created identity material: %v", err)
	}
}

func TestInviteFileExportIsCompleteAndDoesNotOverwrite(t *testing.T) {
	path := filepath.Join(t.TempDir(), "invite.txt")
	token := "prnlconnect://session/v2/invite/complete-payload"
	if err := writeTokenExclusive(path, token); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil || string(data) != token+"\n" {
		t.Fatalf("exported token was incomplete: %q %v", data, err)
	}
	if err := writeTokenExclusive(path, "replacement"); err == nil {
		t.Fatal("token export overwrote an existing file")
	}
	data, err = os.ReadFile(path)
	if err != nil || string(data) != token+"\n" {
		t.Fatalf("existing token file changed after refused overwrite: %q %v", data, err)
	}
}

func TestDaemonIPCStartsOneProfileAndStopsCleanlyWithoutPTY(t *testing.T) {
	userConfig := t.TempDir()
	if runtime.GOOS == "windows" {
		t.Setenv("APPDATA", userConfig)
	} else {
		var err error
		userConfig, err = os.MkdirTemp(os.TempDir(), "p-")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.RemoveAll(userConfig) })
		t.Setenv("XDG_CONFIG_HOME", userConfig)
	}
	profileDir, err := config.ProfileDir("ipc-lifecycle")
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Config{Profile: "ipc-lifecycle", IdentityPath: filepath.Join(profileDir, "identity.key"),
		ListenAddresses: []string{"/ip4/127.0.0.1/tcp/0", "/ip4/127.0.0.1/udp/0/quic-v1"},
		NetworkID:       config.NetworkID, Headless: true, Daemon: true, PortMappingMode: "disabled",
		RelayMode: "disabled", STUNMode: "disabled", ExternalSTUNMode: "disabled"}
	if err := config.SaveLastRun(cfg); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- run([]string{"daemon", "start", "--profile", "ipc-lifecycle"}) }()
	endpointReady := false
	deadline := time.NewTimer(20 * time.Second)
	ticker := time.NewTicker(100 * time.Millisecond)
	defer deadline.Stop()
	defer ticker.Stop()
	var status localapi.Response
	for !endpointReady {
		status, err = localapi.Call(ctx, profileDir, localapi.Request{Command: "status"})
		if err == nil {
			endpointReady = true
			break
		}
		select {
		case err := <-done:
			t.Fatalf("daemon exited before IPC became available: %v", err)
		case <-deadline.C:
			t.Fatalf("local API did not start: %v", err)
		case <-ticker.C:
		}
	}
	if !status.OK {
		t.Fatalf("status failed: %+v", status)
	}
	if err := run([]string{"status", "--profile", "ipc-lifecycle", "--json"}); err != nil {
		t.Fatalf("status automation command failed: %v", err)
	}
	if err := identity.ErrProfileInUse; err == nil {
		t.Fatal("identity lock sentinel should be non-nil")
	}
	if _, err := identity.AcquireProfileLock(cfg.IdentityPath); !errors.Is(err, identity.ErrProfileInUse) {
		t.Fatalf("a second Core was not excluded for this profile: %v", err)
	}
	if err := run([]string{"daemon", "stop", "--profile", "ipc-lifecycle"}); err != nil {
		t.Fatalf("daemon stop command failed: %v", err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("daemon shutdown: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("daemon did not stop after the local control request")
	}
	release, err := identity.AcquireProfileLock(cfg.IdentityPath)
	if err != nil {
		t.Fatalf("profile lock was not released after shutdown: %v", err)
	}
	release()
}
