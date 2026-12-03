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

	p2pchat "github.com/pornaul/pornaul/internal/chat"
	"github.com/pornaul/pornaul/internal/config"
	"github.com/pornaul/pornaul/internal/identity"
	"github.com/pornaul/pornaul/internal/localapi"
	"github.com/pornaul/pornaul/internal/node"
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
	if command, args, err := mapAutomationCommand("nat-profile", nil); err != nil || command != "nat-profile" || len(args) != 0 {
		t.Fatalf("NAT profile command mapping: command=%q args=%v err=%v", command, args, err)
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

func TestChatAutomationCommandMappingAndInputLimits(t *testing.T) {
	options, args, err := parseAutomationOptions([]string{"--profile", "lab", "chat", "send", "peer-id", "--message", "Привет · Hola · hello", "--json"})
	if err != nil {
		t.Fatal(err)
	}
	if !options.messageSet || options.message != "Привет · Hola · hello" || options.profile != "lab" || !options.json || strings.Join(args, " ") != "chat send peer-id" {
		t.Fatalf("chat send options changed: options=%+v args=%v", options, args)
	}
	command, positional, err := mapAutomationCommand("chat", []string{"send", "peer-id"})
	if err != nil || command != "chat.send" || len(positional) != 1 || positional[0] != "peer-id" {
		t.Fatalf("chat send mapping: %q %v %v", command, positional, err)
	}
	for _, value := range [][]string{{"list"}, {"history", "peer-id"}} {
		if _, _, err := mapAutomationCommand("chat", value); err != nil {
			t.Errorf("chat command %v rejected: %v", value, err)
		}
	}
	message, err := readChatInput("", options.message, options.messageSet)
	if err != nil || message != options.message {
		t.Fatalf("direct message changed: %q %v", message, err)
	}
	if _, err := readChatInput("some-file", "message", true); err == nil {
		t.Fatal("two message sources were accepted")
	}
	if _, err := readChatInput("", strings.Repeat("é", p2pchat.MaxPayloadBytes/2+1), true); err == nil {
		t.Fatal("oversized UTF-8 chat message was accepted")
	}
	path := filepath.Join(t.TempDir(), "message.txt")
	if err := os.WriteFile(path, []byte("Exact file text\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	fileText, err := readChatInput(path, "", false)
	if err != nil || fileText != "Exact file text\n" {
		t.Fatalf("chat file input was normalized: %q %v", fileText, err)
	}
}

func TestReadAutomationInputFromStdinPreservesLongUTF8AndFramingNewline(t *testing.T) {
	value := "invitation-雪-" + strings.Repeat("x", 24<<10)
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	oldStdin := os.Stdin
	os.Stdin = reader
	t.Cleanup(func() {
		os.Stdin = oldStdin
		_ = reader.Close()
	})
	writeDone := make(chan error, 1)
	go func() {
		_, writeErr := writer.WriteString(value + "\r\n")
		closeErr := writer.Close()
		if writeErr == nil {
			writeErr = closeErr
		}
		writeDone <- writeErr
	}()
	got, err := readAutomationInput("-", nil)
	if err != nil {
		_ = reader.Close()
	}
	writeErr := <-writeDone
	if err != nil || got != value {
		t.Fatalf("stdin token changed: equal=%t bytes=%d/%d readErr=%v writeErr=%v", got == value, len(got), len(value), err, writeErr)
	}
	if writeErr != nil {
		t.Fatalf("write stdin test input: %v", writeErr)
	}
}

func TestReadAutomationInputRejectsMultipleLineEndingsWithoutNormalizing(t *testing.T) {
	path := filepath.Join(t.TempDir(), "invite.txt")
	if err := os.WriteFile(path, []byte("signed-token\n\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := readAutomationInput(path, nil); err == nil {
		t.Fatal("multiple line endings were silently normalized")
	}
}

func TestAutomationRawOutputWritesCompleteTokenToStdout(t *testing.T) {
	token := "prnlconnect://session/v2/candidate-update/" + strings.Repeat("A", 4096)
	path := filepath.Join(t.TempDir(), "captured-stdout.txt")
	stdout, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	oldStdout := os.Stdout
	os.Stdout = stdout
	response := localapi.Response{OK: true, Data: map[string]any{"token": token}}
	prepareErr := prepareAutomationToken(&response, automationOptions{output: "-"})
	printAutomationResponse(response, automationOptions{output: "-", json: true}, "invite")
	os.Stdout = oldStdout
	if err := stdout.Close(); err != nil {
		t.Fatal(err)
	}
	if prepareErr != nil {
		t.Fatal(prepareErr)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != token+"\n" {
		t.Fatalf("raw output was truncated or transformed: got %d bytes, want %d", len(got), len(token)+1)
	}
	if strings.Contains(strings.TrimSpace(string(got)), "\n") {
		t.Fatal("raw URI output contains an unexpected line break")
	}
}

func TestNATProfileIsAvailableThroughLocalControlAndDiagnostics(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	key, _ := cliNodeKey(t)
	core, err := node.StartWithOptions(ctx, key, node.Options{ListenAddresses: []string{"/ip4/127.0.0.1/udp/0/quic-v1"},
		RelayMode: "disabled", STUNMode: "disabled", PortMappingMode: "disabled", DisableHolePunching: true, Version: version})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = core.Close() })
	response := automationHandler(core, nil)(ctx, localapi.Request{Command: "nat-profile"})
	if !response.OK {
		t.Fatalf("local NAT profile API failed: %+v", response)
	}
	if _, ok := response.Data.(node.NATBehaviorProfile); !ok {
		t.Fatalf("local API returned unexpected NAT profile type %T", response.Data)
	}
	encoded, err := json.Marshal(buildDiagnosticExport(core))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(encoded), `"nat_profile"`) || !strings.Contains(string(encoded), `"filtering_behavior":"unknown"`) {
		t.Fatalf("structured diagnostics omitted conservative NAT profiling: %s", encoded)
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

func TestFailedInviteConnectCanExportCandidateUpdateWithoutLeakingIt(t *testing.T) {
	const update = "prnlconnect://session/v2/candidate-update/signed-secret-payload"
	path := filepath.Join(t.TempDir(), "candidate-update.txt")
	response := localapi.Response{Version: localapi.ProtocolVersion, OK: false, Code: "invite_connect_failed",
		Error: "candidate freshness expired", Data: map[string]any{"candidate_update": update,
			"session": map[string]any{"id": "session-123", "state": "checking"}}}
	if err := prepareAutomationToken(&response, automationOptions{output: path}); err != nil {
		t.Fatal(err)
	}
	contents, err := os.ReadFile(path)
	if err != nil || string(contents) != update+"\n" {
		t.Fatalf("candidate update was not exported completely: %q %v", contents, err)
	}
	if response.OK || response.Error != "candidate freshness expired" {
		t.Fatalf("export changed failure status or diagnostic: %+v", response)
	}
	data, ok := response.Data.(map[string]any)
	if !ok || data["written_to"] != path || data["session"].(map[string]any)["id"] != "session-123" {
		t.Fatalf("response did not preserve safe session/export metadata: %#v", response.Data)
	}
	encoded, err := json.Marshal(response)
	if err != nil || strings.Contains(string(encoded), update) {
		t.Fatalf("exported update leaked into structured diagnostics: %s %v", encoded, err)
	}
}

func TestFailedInviteConnectRedactsCandidateUpdateFromJSON(t *testing.T) {
	const update = "prnlconnect://session/v2/candidate-update/signed-secret-payload"
	response := localapi.Response{Version: localapi.ProtocolVersion, OK: false, Code: "invite_connect_failed",
		Error: "candidate freshness expired", Data: map[string]any{"candidate_update": update,
			"session": map[string]any{"id": "session-123", "state": "checking"}}}
	if err := prepareAutomationToken(&response, automationOptions{json: true}); err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(response)
	if err != nil || strings.Contains(string(encoded), update) {
		t.Fatalf("candidate update leaked when no explicit export was requested: %s %v", encoded, err)
	}
	data, ok := response.Data.(map[string]any)
	if !ok || data["candidate_update_available"] != true || data["session"].(map[string]any)["id"] != "session-123" {
		t.Fatalf("redacted response lost update/session diagnostics: %#v", response.Data)
	}
	if !strings.Contains(response.Error, "session refresh session-123 --output FILE") {
		t.Fatalf("response does not explain how to export a fresh update: %q", response.Error)
	}
}

func TestAutomationCLIExportsCandidateUpdateReturnedWithDialFailure(t *testing.T) {
	userConfig, err := os.MkdirTemp(os.TempDir(), "p-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(userConfig) })
	if runtime.GOOS == "windows" {
		t.Setenv("APPDATA", userConfig)
	} else {
		t.Setenv("XDG_CONFIG_HOME", userConfig)
	}
	profileDir, err := config.ProfileDir("candidate-export")
	if err != nil {
		t.Fatal(err)
	}
	const update = "prnlconnect://session/v2/candidate-update/signed-secret-payload"
	server, err := localapi.Listen(profileDir, func(context.Context, localapi.Request) localapi.Response {
		return localapi.Response{OK: false, Code: "invite_connect_failed", Error: "candidate freshness expired",
			Data: map[string]any{"candidate_update": update, "session": map[string]any{"id": "session-123"}}}
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- server.Serve(ctx) }()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Errorf("local API server shutdown: %v", err)
		}
	})

	inputPath := filepath.Join(t.TempDir(), "accept.txt")
	if err := os.WriteFile(inputPath, []byte("complete-accept-token\n"), 0600); err != nil {
		t.Fatal(err)
	}
	outputPath := filepath.Join(t.TempDir(), "candidate-update.txt")
	stdoutPath := filepath.Join(t.TempDir(), "stdout.json")
	stdout, err := os.Create(stdoutPath)
	if err != nil {
		t.Fatal(err)
	}
	originalStdout := os.Stdout
	os.Stdout = stdout
	runErr := runAutomationCLI(context.Background(), []string{"invite", "connect", "--profile", "candidate-export",
		"--input", inputPath, "--output", outputPath, "--json"})
	os.Stdout = originalStdout
	if closeErr := stdout.Close(); closeErr != nil {
		t.Fatal(closeErr)
	}
	var exitErr *automationExitError
	if !errors.As(runErr, &exitErr) || exitErr.code != 4 {
		t.Fatalf("failed connection did not preserve operation failure status: %v", runErr)
	}
	contents, err := os.ReadFile(outputPath)
	if err != nil || string(contents) != update+"\n" {
		t.Fatalf("CLI did not write the signed update: %q %v", contents, err)
	}
	encoded, err := os.ReadFile(stdoutPath)
	if err != nil {
		t.Fatal(err)
	}
	var cliResponse struct {
		Error string `json:"error"`
		Data  struct {
			WrittenTo string `json:"written_to"`
		} `json:"data"`
	}
	if err := json.Unmarshal(encoded, &cliResponse); err != nil {
		t.Fatalf("CLI did not return valid JSON: %v", err)
	}
	if strings.Contains(string(encoded), update) || cliResponse.Error != "candidate freshness expired" || cliResponse.Data.WrittenTo != outputPath {
		t.Fatalf("CLI JSON lost the error/export metadata or leaked the token: %s", encoded)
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
	chatList, err := localapi.Call(ctx, profileDir, localapi.Request{Command: "chat.list"})
	if err != nil || !chatList.OK {
		t.Fatalf("chat.list IPC failed: response=%+v err=%v", chatList, err)
	}
	if values, ok := chatList.Data.([]any); !ok || len(values) != 0 {
		t.Fatalf("new daemon should expose an empty in-memory chat list, got %#v", chatList.Data)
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
