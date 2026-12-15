package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/libp2p/go-libp2p/core/peer"
	p2pchat "github.com/pornaul/pornaul/internal/chat"
	"github.com/pornaul/pornaul/internal/config"
	"github.com/pornaul/pornaul/internal/identity"
	"github.com/pornaul/pornaul/internal/invite"
	"github.com/pornaul/pornaul/internal/localapi"
	"github.com/pornaul/pornaul/internal/natinspector"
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
	for _, args := range [][]string{nil, {"create"}} {
		command, mapped, err := mapAutomationCommand("invite", args)
		if err != nil || command != "invite.v7.create" || len(mapped) != 0 {
			t.Fatalf("ordinary invite command must select current v7 by default: args=%v command=%q mapped=%v err=%v", args, command, mapped, err)
		}
	}
	for _, version := range []string{"v1", "v2"} {
		command, mapped, err := mapAutomationCommand("invite", []string{"create", version})
		if err != nil || command != "invite.create" || len(mapped) != 1 || mapped[0] != version {
			t.Fatalf("explicit legacy Invite v%s mapping changed: command=%q mapped=%v err=%v", version, command, mapped, err)
		}
	}
	if command, args, err := mapAutomationCommand("nat-profile", nil); err != nil || command != "nat-profile" || len(args) != 0 {
		t.Fatalf("NAT profile command mapping: command=%q args=%v err=%v", command, args, err)
	}
	if command, args, err := mapAutomationCommand("status", []string{"summary"}); err != nil || command != "status.summary" || len(args) != 0 {
		t.Fatalf("status summary command mapping: command=%q args=%v err=%v", command, args, err)
	}
	if _, _, err := mapAutomationCommand("status", []string{"unbounded"}); err == nil {
		t.Fatal("unknown status projection was accepted")
	}
	for _, tc := range []struct {
		command  string
		response localapi.Response
		want     bool
	}{
		{command: "status", response: localapi.Response{OK: false, Code: "response_too_large"}, want: true},
		{command: "daemon.status", response: localapi.Response{OK: false, Code: "response_too_large"}, want: true},
		{command: "status", response: localapi.Response{OK: false, Code: "daemon_unavailable"}, want: false},
		{command: "peers", response: localapi.Response{OK: false, Code: "response_too_large"}, want: false},
	} {
		if got := statusSummaryFallbackRequired(tc.command, tc.response); got != tc.want {
			t.Errorf("status fallback for %q / %q = %v, want %v", tc.command, tc.response.Code, got, tc.want)
		}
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

func TestStatusCLIUsesBoundedSummaryWhenFullSnapshotExceedsIPCSize(t *testing.T) {
	userConfig, err := os.MkdirTemp(os.TempDir(), "ps-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(userConfig) })
	if runtime.GOOS == "windows" {
		t.Setenv("APPDATA", userConfig)
	} else {
		t.Setenv("XDG_CONFIG_HOME", userConfig)
	}
	profileDir, err := config.ProfileDir("status-limit")
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	seen := map[string]int{}
	server, err := localapi.Listen(profileDir, func(_ context.Context, request localapi.Request) localapi.Response {
		mu.Lock()
		seen[request.Command]++
		mu.Unlock()
		if request.Command == "status" {
			return localapi.Response{OK: false, Code: "response_too_large", Error: "response exceeds the local API size limit"}
		}
		if request.Command == "status.summary" {
			return localapi.Response{OK: true, Data: map[string]any{"connected_peers": 1, "control_ready": true}}
		}
		return localapi.Response{OK: false, Code: "unexpected_command", Error: "unexpected request"}
	})
	if err != nil {
		t.Fatal(err)
	}
	serveCtx, stop := context.WithCancel(context.Background())
	serveDone := make(chan struct{})
	go func() { defer close(serveDone); _ = server.Serve(serveCtx) }()
	t.Cleanup(func() {
		stop()
		_ = server.Close()
		<-serveDone
	})

	sink, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	previousStdout := os.Stdout
	os.Stdout = sink
	defer func() { os.Stdout = previousStdout; _ = sink.Close() }()
	if err := runAutomationCLI(context.Background(), []string{"--profile", "status-limit", "--json", "status"}); err != nil {
		t.Fatalf("status did not recover through its bounded projection: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if seen["status"] != 1 || seen["status.summary"] != 1 || len(seen) != 2 {
		t.Fatalf("unexpected status fallback requests: %#v", seen)
	}
}

func TestInteractiveInviteV3AutomationCommandContract(t *testing.T) {
	confirmedPeer := "confirmed-peer-id"
	cases := []struct {
		args    []string
		command string
		want    []string
	}{
		{[]string{"invite", "create", "v3", "peer"}, "invite.v3.create", []string{"peer"}},
		{[]string{"invite", "import", "v3"}, "invite.v3.import-invite", nil},
		{[]string{"invite", "accept", "v3", "session"}, "invite.v3.accept", []string{"session"}},
		{[]string{"invite", "import-accept", "v3"}, "invite.v3.import-accept", nil},
		{[]string{"invite", "confirm-responder", "v3", "session", "peer"}, "invite.v3.confirm-responder", []string{"session", "peer"}},
		{[]string{"invite", "decline", "v3", "session"}, "invite.v3.decline", []string{"session"}},
		{[]string{"invite", "update", "v3", "create", "session"}, "invite.v3.update-create", []string{"session"}},
		{[]string{"invite", "update", "v3", "import"}, "invite.v3.update-import", nil},
		{[]string{"invite", "update", "v3", "send", "session"}, "invite.v3.update-send", []string{"session"}},
		{[]string{"invite", "update", "v3", "approve", "session"}, "invite.v3.update-approve", []string{"session"}},
		{[]string{"session", "status", "v3"}, "session.v3.status", nil},
		{[]string{"session", "cancel", "v3", "session"}, "session.v3.cancel", []string{"session"}},
		{[]string{"nat", "test"}, "nat.test", nil},
		{[]string{"nat", "test", "full"}, "nat.test", []string{"full"}},
		{[]string{"nat", "status"}, "nat.status", nil},
		{[]string{"nat", "cancel"}, "nat.cancel", nil},
		{[]string{"nat", "record", "start"}, "nat.record", []string{"start"}},
		{[]string{"nat", "record", "stop"}, "nat.record", []string{"stop"}},
		{[]string{"nat", "export", "bundle.zip"}, "nat.export", []string{"bundle.zip"}},
		{[]string{"nat", "analyze", "bundle.zip"}, "nat.analyze", []string{"bundle.zip"}},
		{[]string{"invite", "v4"}, "invite.v4.create", nil},
		{[]string{"invite", "create", "v4"}, "invite.v4.create", nil},
		{[]string{"invite", "v5"}, "invite.v5.create", nil},
		{[]string{"invite", "create", "v5"}, "invite.v5.create", nil},
		{[]string{"invite", "v6"}, "invite.v6.create", nil},
		{[]string{"invite", "create", "v6"}, "invite.v6.create", nil},
		{[]string{"invite"}, "invite.v7.create", nil},
		{[]string{"invite", "create"}, "invite.v7.create", nil},
		{[]string{"invite", "v7"}, "invite.v7.create", nil},
		{[]string{"invite", "create", "v7"}, "invite.v7.create", nil},
		{[]string{"connect", "prnlconnect://session/v6/invite/payload"}, "invite.connect", []string{"prnlconnect://session/v6/invite/payload"}},
		{[]string{"connect", "prnlconnect://session/v5/invite/payload"}, "invite.connect", []string{"prnlconnect://session/v5/invite/payload"}},
		{[]string{"connect", "prnlconnect://session/v4/invite/payload"}, "invite.connect", []string{"prnlconnect://session/v4/invite/payload"}},
	}
	for _, tc := range cases {
		command, args, err := mapAutomationCommand(tc.args[0], tc.args[1:])
		if err != nil || command != tc.command || strings.Join(args, "\x00") != strings.Join(tc.want, "\x00") {
			t.Errorf("mapAutomationCommand(%v) = %q %v %v; want %q %v", tc.args, command, args, err, tc.command, tc.want)
		}
	}
	if !automationCommandConsumesToken("invite.v3.import-invite") || !automationCommandConsumesToken("invite.v3.update-import") || automationCommandConsumesToken("invite.v3.create") {
		t.Fatal("v3 CLI token input classification is incorrect")
	}
	if !automationCommandReturnsToken("invite.v3.create") || !automationCommandReturnsToken("invite.v3.update-create") || automationCommandReturnsToken("invite.v3.update-send") {
		t.Fatal("v3 CLI token output classification is incorrect")
	}
	if !automationCommandReturnsToken("invite.v4.create") || !automationCommandConsumesToken("invite.connect") || !automationCommandReturnsToken("invite.connect") {
		t.Fatal("v4 Invite/connect CLI token input or output classification is incorrect")
	}
	if !automationCommandReturnsToken("invite.v5.create") {
		t.Fatal("v5 Invite creation must return its token through the protected output flow")
	}
	if !automationCommandReturnsToken("invite.v6.create") {
		t.Fatal("v6 Invite creation must return its token through the protected output flow")
	}
	if !automationCommandReturnsToken("invite.v7.create") {
		t.Fatal("v7 Invite creation must return its token through the protected output flow")
	}
	options, args, err := parseAutomationOptions([]string{"connect", "prnlconnect://session/v4/accept/payload", "--confirm-peer", confirmedPeer})
	if err != nil || options.confirmPeer != confirmedPeer || strings.Join(args, " ") != "connect prnlconnect://session/v4/accept/payload" {
		t.Fatalf("same-command v4 identity confirmation was not parsed: options=%+v args=%v err=%v", options, args, err)
	}
	for _, tc := range []struct {
		state, outcome, acceptance string
	}{
		{"awaiting v3 accept", "awaiting_accept", "not_received"},
		{"pending explicit accept", "awaiting_local_accept", "awaiting_local_accept"},
		{"awaiting responder identity confirmation", "awaiting_identity_confirmation", "received_identity_unconfirmed"},
		{"session authenticated", "authenticated", "accepted"},
		{"connectivity budget exhausted", "connectivity_budget_exhausted", "accepted"},
		{"unreachable", "failed", "accepted"},
		{"proof failed", "failed", "accepted"},
		{"cancelled", "cancelled", "unknown"},
		{"expired", "expired", "unknown"},
	} {
		result := interactiveV3Result(invite.InteractiveSession{ProtocolVersion: invite.InteractiveSessionV3Schema, Direction: "initiator", State: tc.state}, nil)
		if result["session_outcome"] != tc.outcome || result["acceptance_state"] != tc.acceptance {
			t.Errorf("interactiveV3Result(%q) outcome/acceptance = %v/%v; want %s/%s", tc.state, result["session_outcome"], result["acceptance_state"], tc.outcome, tc.acceptance)
		}
	}
	waiting := interactiveV3Result(invite.InteractiveSession{
		ProtocolVersion: invite.InteractiveSessionV3Schema,
		Direction:       "responder",
		State:           "waiting for initiator connection",
	}, nil)
	if waiting["session_outcome"] != "pending" || waiting["acceptance_state"] != "accepted" {
		t.Fatalf("accepted responder waiting for the initiator was misreported: outcome=%v acceptance=%v", waiting["session_outcome"], waiting["acceptance_state"])
	}
	proofPendingReceipt := interactiveV4Result(invite.InteractiveSession{
		ProtocolVersion:    invite.InteractiveSessionV4Schema,
		Direction:          "responder",
		State:              "proof response sent · peer receipt unknown",
		AuthorizationState: "invite consent confirmed locally",
		ProofState:         "response sent · peer receipt unknown",
	}, nil)
	if proofPendingReceipt["proof_state"] != "response_sent_peer_receipt_unknown" ||
		proofPendingReceipt["local_authorization_state"] != "invite consent confirmed locally" {
		t.Fatalf("CLI did not distinguish local Invite consent, completed write, and unknown remote receipt: %#v", proofPendingReceipt)
	}

	secret := "prnlconnect://session/v3/invite/signed-secret"
	response := localapi.Response{OK: true, Data: map[string]any{"protocol_version": invite.InteractiveSessionV3Schema, "token": secret, "action_required": "deliver_invite"}}
	if err := prepareAutomationToken(&response, automationOptions{json: true}); err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(response)
	if err != nil || strings.Contains(string(encoded), secret) || !strings.Contains(string(encoded), `"token_available":true`) {
		t.Fatalf("v3 JSON result leaked or lost token availability: %s %v", encoded, err)
	}
}

func TestInteractiveInviteV6AutomationTokenIsRedactedByDefault(t *testing.T) {
	const secret = "prnlconnect://session/v6/invite/signed-private-token"
	response := localapi.Response{OK: true, Data: map[string]any{
		"protocol_version": invite.InteractiveSessionV6Schema,
		"token":            secret,
		"session":          map[string]any{"id": "session-v6"},
	}}
	if err := prepareAutomationToken(&response, automationOptions{json: true}); err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(response)
	if err != nil || strings.Contains(string(encoded), secret) || !strings.Contains(string(encoded), `"token_available":true`) {
		t.Fatalf("v6 JSON response leaked or lost token availability: %s %v", encoded, err)
	}
}

func TestInteractiveInviteV7AutomationTokenIsRedactedByDefault(t *testing.T) {
	const secret = "prnlconnect://session/v7/invite/signed-private-token"
	response := localapi.Response{OK: true, Data: map[string]any{
		"protocol_version": invite.InteractiveSessionV7Schema,
		"token":            secret,
		"session":          map[string]any{"id": "session-v7"},
	}}
	if err := prepareAutomationToken(&response, automationOptions{json: true}); err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(response)
	if err != nil || strings.Contains(string(encoded), secret) || !strings.Contains(string(encoded), `"token_available":true`) {
		t.Fatalf("v7 JSON response leaked or lost token availability: %s %v", encoded, err)
	}
}

func TestInteractiveInviteV3AutomationCLIAndIPCWorkflow(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	// Keep the profile-local socket path short on Unix, where sun_path has a
	// small fixed limit independent of the available temporary filesystem.
	userConfig, err := os.MkdirTemp("", "p-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(userConfig) })
	t.Setenv("XDG_CONFIG_HOME", userConfig)
	t.Setenv("APPDATA", userConfig)

	keyA, idA := cliNodeKey(t)
	keyB, idB := cliNodeKey(t)
	startCore := func(keyIndex int) *node.Node {
		t.Helper()
		key := keyA
		if keyIndex == 1 {
			key = keyB
		}
		core, err := node.StartWithOptions(ctx, key, node.Options{
			ListenAddresses: []string{"/ip4/127.0.0.1/udp/0/quic-v1"},
			RelayDiagnostic: true, RelayMode: "disabled", STUNMode: "disabled", PortMappingMode: "disabled",
			DisableHolePunching: true, Version: version,
		})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = core.Close() })
		return core
	}
	a, b := startCore(0), startCore(1)
	profiles := map[string]string{}
	var servers []*localapi.Server
	var serveWG sync.WaitGroup
	serverCtx, stopServers := context.WithCancel(ctx)
	t.Cleanup(func() {
		stopServers()
		for _, server := range servers {
			_ = server.Close()
		}
		serveWG.Wait()
	})
	for name, core := range map[string]*node.Node{"v3-cli-a": a, "v3-cli-b": b} {
		profileDir, err := config.ProfileDir(name)
		if err != nil {
			t.Fatal(err)
		}
		profiles[name] = profileDir
		server, err := localapi.Listen(profileDir, automationHandler(core, nil))
		if err != nil {
			t.Fatal(err)
		}
		servers = append(servers, server)
		serveWG.Add(1)
		go func(server *localapi.Server) {
			defer serveWG.Done()
			_ = server.Serve(serverCtx)
		}(server)
	}

	// runAutomationCLI writes user-facing output to stdout. Sink it for the test;
	// all signed tokens are passed through exclusive temporary files.
	sink, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	oldStdout := os.Stdout
	os.Stdout = sink
	t.Cleanup(func() { os.Stdout = oldStdout; _ = sink.Close() })
	outputDir := t.TempDir()
	runCLI := func(profile string, args ...string) {
		t.Helper()
		argv := append([]string{"--profile", profile, "--json"}, args...)
		if err := runAutomationCLI(ctx, argv); err != nil {
			t.Fatalf("Automation CLI %s %v: %v", profile, args, err)
		}
	}

	invitePath := filepath.Join(outputDir, "invite-v3.txt")
	acceptPath := filepath.Join(outputDir, "accept-v3.txt")
	runCLI("v3-cli-a", "invite", "create", "v3", idB.String(), "--output", invitePath)
	inviteURI, err := readAutomationInput(invitePath, nil)
	if err != nil || !strings.HasPrefix(inviteURI, invite.InteractiveSessionV3URIPath+"invite/") {
		t.Fatalf("CLI did not export a complete v3 Invite: prefix=%q err=%v", inviteURI[:min(len(inviteURI), 40)], err)
	}
	runCLI("v3-cli-b", "invite", "import", "v3", "--input", invitePath)
	if a.Connected(idB) || b.Connected(idA) {
		t.Fatal("importing a v3 Invite created a network connection before explicit acceptance")
	}
	sessionA, err := v3SessionFromIPC(ctx, profiles["v3-cli-a"], "")
	if err != nil || sessionA == nil {
		t.Fatalf("initiator session missing after creation: session=%v err=%v", sessionA, err)
	}
	sessionB, err := v3SessionFromIPC(ctx, profiles["v3-cli-b"], "")
	if err != nil || sessionB == nil {
		t.Fatalf("responder session missing after import: session=%v err=%v", sessionB, err)
	}
	idBSession, _ := nestedV3Session(sessionB)
	sessionID, _ := idBSession["id"].(string)
	if sessionID == "" || sessionB["action_required"] != "explicitly_accept_or_cancel" {
		t.Fatalf("import did not leave an explicit accept action: %#v", sessionB)
	}
	runCLI("v3-cli-b", "invite", "accept", "v3", sessionID, "--output", acceptPath)
	runCLI("v3-cli-a", "invite", "import-accept", "v3", "--input", acceptPath)
	if err := waitV3CLIState(ctx, profiles["v3-cli-a"], sessionID, "session authenticated"); err != nil {
		t.Fatalf("v3 transport/proof did not finish through profile IPC: %v", err)
	}
	status, err := v3SessionFromIPC(ctx, profiles["v3-cli-a"], sessionID)
	if err != nil || status == nil || status["transport_authenticated"] != true || status["proof_state"] != "completed" || status["session_outcome"] != "authenticated" || status["acceptance_state"] != "accepted" || status["remote_candidate_age"] != "unknown" {
		t.Fatalf("structured v3 status did not expose separate transport/proof facts: %#v err=%v", status, err)
	}
	runCLI("v3-cli-a", "ping", idB.String())

	// Candidate Updates use the already-authenticated stream. Receiving the
	// update is observable but must remain pending local approval.
	runCLI("v3-cli-b", "invite", "update", "v3", "send", sessionID)
	if err := waitV3CLIState(ctx, profiles["v3-cli-a"], sessionID, "candidate update awaiting local consent"); err != nil {
		t.Fatalf("Candidate Update did not arrive over the existing connection: %v", err)
	}
	pending, err := v3SessionFromIPC(ctx, profiles["v3-cli-a"], sessionID)
	if err != nil || pending["action_required"] != "approve_candidate_update_or_cancel" {
		t.Fatalf("Candidate Update did not require explicit local consent: %#v err=%v", pending, err)
	}
	runCLI("v3-cli-a", "invite", "update", "v3", "approve", sessionID)

	// Exercise an unpinned identity path. Importing the unknown responder's
	// Accept must wait for the exact Peer ID to be confirmed before checks start.
	secondInvite := filepath.Join(outputDir, "second-invite-v3.txt")
	secondAccept := filepath.Join(outputDir, "second-accept-v3.txt")
	runCLI("v3-cli-b", "invite", "create", "v3", "--output", secondInvite)
	runCLI("v3-cli-a", "invite", "import", "v3", "--input", secondInvite)
	second, err := v3SessionFromIPC(ctx, profiles["v3-cli-a"], "")
	if err != nil || second == nil {
		t.Fatalf("second pending v3 session missing: %#v %v", second, err)
	}
	secondCoreSession, _ := nestedV3Session(second)
	secondID, _ := secondCoreSession["id"].(string)
	runCLI("v3-cli-a", "invite", "accept", "v3", secondID, "--output", secondAccept)
	runCLI("v3-cli-b", "invite", "import-accept", "v3", "--input", secondAccept)
	pendingIdentity, err := v3SessionFromIPC(ctx, profiles["v3-cli-b"], secondID)
	if err != nil || pendingIdentity == nil || pendingIdentity["session_state"] != "awaiting responder identity confirmation" || pendingIdentity["action_required"] != "confirm_exact_responder_peer_id_or_cancel" || pendingIdentity["acceptance_state"] != "received_identity_unconfirmed" {
		t.Fatalf("unknown responder identity was not held for explicit confirmation: %#v err=%v", pendingIdentity, err)
	}
	identitySession, _ := nestedV3Session(pendingIdentity)
	if attempts, _ := identitySession["attempts"].(float64); attempts != 0 {
		t.Fatalf("unknown responder initiated checks before confirmation: attempts=%v", attempts)
	}
	_, wrongID := cliNodeKey(t)
	wrong := automationHandler(b, nil)(ctx, localapi.Request{Command: "invite.v3.confirm-responder", Args: []string{secondID, wrongID.String()}})
	if wrong.OK || wrong.Code != "invite_v3_identity_confirmation_failed" {
		t.Fatalf("wrong responder identity was not rejected by Core: %+v", wrong)
	}
	runCLI("v3-cli-b", "invite", "confirm-responder", "v3", secondID, idA.String())
	if err := waitV3CLIState(ctx, profiles["v3-cli-b"], secondID, "session authenticated"); err != nil {
		t.Fatalf("confirmed unknown responder did not complete v3 proof: %v", err)
	}

	// Cancel a separate pending session and verify it does not close an already
	// established connection or globally disable ordinary Recovery/connectivity.
	thirdInvite := filepath.Join(outputDir, "third-invite-v3.txt")
	runCLI("v3-cli-b", "invite", "create", "v3", idA.String(), "--output", thirdInvite)
	runCLI("v3-cli-a", "invite", "import", "v3", "--input", thirdInvite)
	third, err := v3SessionFromIPC(ctx, profiles["v3-cli-a"], "")
	if err != nil || third == nil {
		t.Fatalf("third pending v3 session missing: %#v %v", third, err)
	}
	thirdCoreSession, _ := nestedV3Session(third)
	thirdID, _ := thirdCoreSession["id"].(string)
	runCLI("v3-cli-a", "session", "cancel", "v3", thirdID)
	if !a.Connected(idB) {
		t.Fatal("cancelling a pending v3 session closed an independent authenticated connection")
	}
	// The proof responder has an existing one-request-per-peer-per-second
	// throttle. Let that security interval elapse before this separate flow.
	time.Sleep(1100 * time.Millisecond)

	// The unified connect command must keep its v3 identity-confirmation path
	// when the signed token is supplied through the supported file interface.
	fourthInvite := filepath.Join(outputDir, "fourth-invite-v3.txt")
	fourthInviteInput := filepath.Join(outputDir, "fourth-invite-v3-input.txt")
	fourthAccept := filepath.Join(outputDir, "fourth-accept-v3.txt")
	fourthAcceptInput := filepath.Join(outputDir, "fourth-accept-v3-input.txt")
	runCLI("v3-cli-a", "invite", "create", "v3", "--output", fourthInvite)
	fourthInviteURI, err := readAutomationInput(fourthInvite, nil)
	if err != nil {
		t.Fatal(err)
	}

	expectInputIdentityPrompt := func(profile, token, inputPath, expectedPeer string) {
		t.Helper()
		if err := os.WriteFile(inputPath, []byte(token+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		stdoutFile, err := os.CreateTemp(outputDir, "v3-identity-prompt-*.json")
		if err != nil {
			t.Fatal(err)
		}
		path := stdoutFile.Name()
		old := os.Stdout
		os.Stdout = stdoutFile
		runErr := runAutomationCLI(ctx, []string{"--profile", profile, "connect", "--input", inputPath, "--json"})
		os.Stdout = old
		if closeErr := stdoutFile.Close(); closeErr != nil {
			t.Fatal(closeErr)
		}
		var exitErr *automationExitError
		if !errors.As(runErr, &exitErr) || exitErr.code != 4 {
			t.Fatalf("file-based connect without --confirm-peer did not stop for identity consent: %v", runErr)
		}
		encoded, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		var response struct {
			Code string         `json:"code"`
			Data map[string]any `json:"data"`
		}
		if err := json.Unmarshal(encoded, &response); err != nil {
			t.Fatalf("file-based identity prompt is not structured JSON: %v", err)
		}
		if response.Code != "identity_confirmation_required" || response.Data["peer_id"] != expectedPeer || strings.Contains(string(encoded), token) {
			t.Fatalf("file-based v3 connect identity prompt mismatch: code=%q peer_match=%t token_leaked=%t", response.Code, response.Data["peer_id"] == expectedPeer, strings.Contains(string(encoded), token))
		}
	}

	expectInputIdentityPrompt("v3-cli-b", fourthInviteURI, fourthInviteInput, idA.String())
	if err := runAutomationCLI(ctx, []string{"--profile", "v3-cli-b", "connect", "--input", fourthInviteInput, "--confirm-peer", idA.String(), "--output", fourthAccept, "--json"}); err != nil {
		t.Fatalf("file-based v3 Invite connect with explicit identity confirmation: %v", err)
	}
	fourthAcceptURI, err := readAutomationInput(fourthAccept, nil)
	if err != nil {
		t.Fatal(err)
	}
	expectInputIdentityPrompt("v3-cli-a", fourthAcceptURI, fourthAcceptInput, idB.String())
	if err := runAutomationCLI(ctx, []string{"--profile", "v3-cli-a", "connect", "--input", fourthAcceptInput, "--confirm-peer", idB.String(), "--json"}); err != nil {
		t.Fatalf("file-based v3 Accept connect with explicit identity confirmation: %v", err)
	}
	fourth, err := invite.ParseInteractiveAcceptV3URI(fourthAcceptURI)
	if err != nil {
		t.Fatal(err)
	}
	proofCtx, stopProofWait := context.WithTimeout(ctx, 15*time.Second)
	defer stopProofWait()
	if err := waitForCLISession(proofCtx, a, fourth.SessionID, "session authenticated"); err != nil {
		for _, session := range a.Snapshot().InteractiveSessions {
			if session.ID == fourth.SessionID {
				t.Fatalf("file-based v3 connect lifecycle did not complete proof: %v; state=%q attempts=%d transport=%q connected=%t", err, session.State, session.Attempts, session.Transport, a.Connected(idB))
			}
		}
		t.Fatalf("file-based v3 connect lifecycle did not retain its session: %v", err)
	}
}

func TestInteractiveInviteV4AutomationCLIAndIPCUsesConnectURL(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	userConfig, err := os.MkdirTemp("", "p-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(userConfig) })
	t.Setenv("XDG_CONFIG_HOME", userConfig)
	t.Setenv("APPDATA", userConfig)

	keyA, idA := cliNodeKey(t)
	keyB, idB := cliNodeKey(t)
	startCore := func(keyIndex int) *node.Node {
		t.Helper()
		key := keyA
		if keyIndex == 1 {
			key = keyB
		}
		core, err := node.StartWithOptions(ctx, key, node.Options{
			ListenAddresses: []string{"/ip4/127.0.0.1/udp/0/quic-v1"},
			RelayDiagnostic: true, RelayMode: "disabled", STUNMode: "disabled", PortMappingMode: "disabled",
			DisableHolePunching: true, Version: version,
		})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = core.Close() })
		return core
	}
	a, b := startCore(0), startCore(1)
	profiles := make(map[string]string)
	var servers []*localapi.Server
	var serveWG sync.WaitGroup
	serverCtx, stopServers := context.WithCancel(ctx)
	t.Cleanup(func() {
		stopServers()
		for _, server := range servers {
			_ = server.Close()
		}
		serveWG.Wait()
	})
	for name, core := range map[string]*node.Node{"v4-cli-a": a, "v4-cli-b": b} {
		profileDir, err := config.ProfileDir(name)
		if err != nil {
			t.Fatal(err)
		}
		profiles[name] = profileDir
		server, err := localapi.Listen(profileDir, automationHandler(core, nil))
		if err != nil {
			t.Fatal(err)
		}
		servers = append(servers, server)
		serveWG.Add(1)
		go func(server *localapi.Server) {
			defer serveWG.Done()
			_ = server.Serve(serverCtx)
		}(server)
	}

	sink, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	oldStdout := os.Stdout
	defer func() { os.Stdout = oldStdout; _ = sink.Close() }()
	os.Stdout = sink
	outputDir := t.TempDir()
	invitePath := filepath.Join(outputDir, "invite-v4.txt")
	inviteInputPath := filepath.Join(outputDir, "connect-invite-v4.txt")
	acceptPath := filepath.Join(outputDir, "accept-v4.txt")
	acceptInputPath := filepath.Join(outputDir, "connect-accept-v4.txt")
	if err := runAutomationCLI(ctx, []string{"--profile", "v4-cli-a", "invite", "v4", "--output", invitePath, "--json"}); err != nil {
		t.Fatalf("invite v4: %v", err)
	}
	inviteURI, err := readAutomationInput(invitePath, nil)
	if err != nil {
		t.Fatal(err)
	}
	value, err := invite.ParseInteractiveInviteV4URI(inviteURI)
	if err != nil || value.Initiator != idA.String() || value.State.Diagnostic != true {
		t.Fatalf("invite v4 did not export a real local diagnostic v4 Invite: diagnostic=%t err=%v", value.State.Diagnostic, err)
	}
	if a.Snapshot().InteractiveSessions[len(a.Snapshot().InteractiveSessions)-1].PeerID != "" {
		t.Fatal("v4 Invite creation unexpectedly required or pinned a recipient Peer ID")
	}

	expectIdentityPrompt := func(profile, token, expectedPeer string) {
		t.Helper()
		inputPath := filepath.Join(outputDir, strings.ReplaceAll(profile, "-", "_")+"-identity-prompt.txt")
		if err := os.WriteFile(inputPath, []byte(token+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		stdoutFile, err := os.CreateTemp(outputDir, "identity-prompt-*.json")
		if err != nil {
			t.Fatal(err)
		}
		path := stdoutFile.Name()
		old := os.Stdout
		os.Stdout = stdoutFile
		runErr := runAutomationCLI(ctx, []string{"--profile", profile, "connect", "--input", inputPath, "--json"})
		os.Stdout = old
		if closeErr := stdoutFile.Close(); closeErr != nil {
			t.Fatal(closeErr)
		}
		var exitErr *automationExitError
		if !errors.As(runErr, &exitErr) || exitErr.code != 4 {
			t.Fatalf("connect without --confirm-peer did not stop for identity consent: %v", runErr)
		}
		encoded, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		var response struct {
			Code  string         `json:"code"`
			Error string         `json:"error"`
			Data  map[string]any `json:"data"`
		}
		if err := json.Unmarshal(encoded, &response); err != nil {
			t.Fatalf("identity prompt is not structured JSON: %v", err)
		}
		if response.Code != "identity_confirmation_required" || response.Data["peer_id"] != expectedPeer || strings.Contains(string(encoded), token) {
			t.Fatalf("connect identity prompt mismatch: code=%q peer_match=%t token_leaked=%t", response.Code, response.Data["peer_id"] == expectedPeer, strings.Contains(string(encoded), token))
		}
	}

	expectIdentityPrompt("v4-cli-b", inviteURI, idA.String())
	if err := os.WriteFile(inviteInputPath, []byte(inviteURI+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := runAutomationCLI(ctx, []string{"--profile", "v4-cli-b", "connect", "--input", inviteInputPath, "--confirm-peer", idA.String(), "--output", acceptPath, "--json"}); err != nil {
		t.Fatalf("connect Invite with explicit same-command identity confirmation: %v", err)
	}
	acceptURI, err := readAutomationInput(acceptPath, nil)
	if err != nil {
		t.Fatal(err)
	}
	accept, err := invite.ParseInteractiveAcceptV4URI(acceptURI)
	if err != nil || accept.Initiator != idA.String() || accept.Responder != idB.String() {
		t.Fatalf("same connect command did not return the signed v4 Accept: err=%v", err)
	}
	expectIdentityPrompt("v4-cli-a", acceptURI, idB.String())
	if a.Connected(idB) {
		if sessions := a.Snapshot().InteractiveSessions; len(sessions) > 0 && sessions[len(sessions)-1].Attempts != 0 {
			t.Fatalf("identity prompt consumed dial budget before explicit confirmation: %+v", sessions[len(sessions)-1])
		}
	}
	if err := os.WriteFile(acceptInputPath, []byte(acceptURI+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := runAutomationCLI(ctx, []string{"--profile", "v4-cli-a", "connect", "--input", acceptInputPath, "--confirm-peer", idB.String(), "--json"}); err != nil {
		t.Fatalf("connect Accept with explicit same-command identity confirmation: %v", err)
	}
	if err := waitForCLISession(ctx, a, accept.SessionID, "session authenticated"); err != nil {
		t.Fatalf("Automation CLI/IPC v4 proof did not finish: %v", err)
	}
	if !a.Connected(idB) || !b.Connected(idA) {
		t.Fatal("v4 CLI workflow did not establish an authenticated connection at both nodes")
	}
}

func TestInteractiveInviteV5AutomationCLIAndIPCUsesConnectURL(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	userConfig, err := os.MkdirTemp("", "p-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(userConfig) })
	t.Setenv("XDG_CONFIG_HOME", userConfig)
	t.Setenv("APPDATA", userConfig)
	keyA, idA := cliNodeKey(t)
	keyB, idB := cliNodeKey(t)
	startCore := func(keyIndex int) *node.Node {
		t.Helper()
		key := keyA
		if keyIndex == 1 {
			key = keyB
		}
		core, err := node.StartWithOptions(ctx, key, node.Options{
			ListenAddresses: []string{"/ip4/127.0.0.1/udp/0/quic-v1"},
			RelayDiagnostic: true, RelayMode: "disabled", STUNMode: "disabled", PortMappingMode: "disabled",
			DisableHolePunching: true, Version: version,
		})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = core.Close() })
		return core
	}
	a, b := startCore(0), startCore(1)
	var servers []*localapi.Server
	var serveWG sync.WaitGroup
	serverCtx, stopServers := context.WithCancel(ctx)
	t.Cleanup(func() {
		stopServers()
		for _, server := range servers {
			_ = server.Close()
		}
		serveWG.Wait()
	})
	for name, core := range map[string]*node.Node{"v5-cli-a": a, "v5-cli-b": b} {
		profileDir, err := config.ProfileDir(name)
		if err != nil {
			t.Fatal(err)
		}
		server, err := localapi.Listen(profileDir, automationHandler(core, nil))
		if err != nil {
			t.Fatal(err)
		}
		servers = append(servers, server)
		serveWG.Add(1)
		go func(server *localapi.Server) { defer serveWG.Done(); _ = server.Serve(serverCtx) }(server)
	}
	sink, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	oldStdout := os.Stdout
	defer func() { os.Stdout = oldStdout; _ = sink.Close() }()
	os.Stdout = sink
	out := t.TempDir()
	inviteFile, acceptFile := filepath.Join(out, "invite-v5.txt"), filepath.Join(out, "accept-v5.txt")
	if err := runAutomationCLI(ctx, []string{"--profile", "v5-cli-a", "invite", "v5", "--output", inviteFile, "--json"}); err != nil {
		t.Fatalf("invite v5 CLI: %v", err)
	}
	inviteURI, err := readAutomationInput(inviteFile, nil)
	if err != nil {
		t.Fatal(err)
	}
	value, err := invite.ParseInteractiveInviteV5URI(inviteURI)
	if err != nil || value.Initiator != idA.String() {
		t.Fatalf("invite v5 did not produce a signed envelope for the Core identity: %v", err)
	}
	if !value.ICE.Available || len(value.ICE.Candidates) == 0 {
		t.Fatal("loopback integration fixture did not expose the shared-socket ICE candidate")
	}
	if len(a.Snapshot().InteractiveSessions) == 0 || a.Snapshot().InteractiveSessions[0].PeerID != "" {
		t.Fatal("v5 Invite unexpectedly pins or preselects its recipient")
	}
	// The CLI's first pass is a consent review only; it must not accept, dial,
	// or emit the full Invite (which contains ephemeral ICE credentials).
	input := filepath.Join(out, "invite-input.txt")
	if err := os.WriteFile(input, []byte(inviteURI+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	responseFile, err := os.CreateTemp(out, "identity-review-*.json")
	if err != nil {
		t.Fatal(err)
	}
	responsePath := responseFile.Name()
	old := os.Stdout
	os.Stdout = responseFile
	runErr := runAutomationCLI(ctx, []string{"--profile", "v5-cli-b", "connect", "--input", input, "--json"})
	os.Stdout = old
	if closeErr := responseFile.Close(); closeErr != nil {
		t.Fatal(closeErr)
	}
	var exitErr *automationExitError
	if !errors.As(runErr, &exitErr) || exitErr.code != 4 {
		t.Fatalf("v5 Invite did not require identity consent: %v", runErr)
	}
	encoded, err := os.ReadFile(responsePath)
	if err != nil {
		t.Fatal(err)
	}
	var prompt struct {
		Code string         `json:"code"`
		Data map[string]any `json:"data"`
	}
	if err := json.Unmarshal(encoded, &prompt); err != nil {
		t.Fatal(err)
	}
	if prompt.Code != "identity_confirmation_required" || prompt.Data["peer_id"] != idA.String() || strings.Contains(string(encoded), inviteURI) || strings.Contains(string(encoded), value.ICE.Password) {
		t.Fatal("v5 CLI consent response leaked its token or omitted the signed identity")
	}
	if b.Connected(idA) {
		t.Fatal("v5 identity prompt dialed before explicit confirmation")
	}
	if err := runAutomationCLI(ctx, []string{"--profile", "v5-cli-b", "connect", "--input", input,
		"--confirm-peer", idA.String(), "--output", acceptFile, "--json"}); err != nil {
		t.Fatalf("connect v5 Invite with explicit identity confirmation: %v", err)
	}
	acceptURI, err := readAutomationInput(acceptFile, nil)
	if err != nil {
		t.Fatal(err)
	}
	accept, err := invite.ParseInteractiveAcceptV5URI(acceptURI)
	if err != nil || accept.Initiator != idA.String() || accept.Responder != idB.String() || accept.InviteDigest != invite.InteractiveV5Digest(inviteURI) {
		t.Fatalf("v5 Accept was not signed and bound to exact Invite identities: %v", err)
	}
	acceptInput := filepath.Join(out, "accept-input.txt")
	if err := os.WriteFile(acceptInput, []byte(acceptURI+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := runAutomationCLI(ctx, []string{"--profile", "v5-cli-a", "connect", "--input", acceptInput,
		"--confirm-peer", idB.String(), "--json"}); err != nil {
		t.Fatalf("connect v5 Accept with explicit responder confirmation: %v", err)
	}
	if err := waitForCLISession(ctx, a, accept.SessionID, "session authenticated"); err != nil {
		t.Fatalf("Automation CLI/IPC v5 proof did not complete: %v", err)
	}
	if !a.Connected(idB) || !b.Connected(idA) {
		t.Fatal("v5 CLI did not establish both authenticated connection views")
	}
	var completed invite.InteractiveSession
	for _, session := range a.Snapshot().InteractiveSessions {
		if session.ID == accept.SessionID {
			completed = session
			break
		}
	}
	if !completed.ICENominated || !completed.ICEQUICPathMatched || completed.Transport == "" {
		t.Fatalf("v5 session did not report nominated ICE-to-QUIC endpoint evidence: %+v", completed)
	}
}

func TestInteractiveInviteV6AutomationCLIAndIPCUsesConnectURL(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	userConfig, err := os.MkdirTemp(os.TempDir(), "p-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(userConfig) })
	t.Setenv("XDG_CONFIG_HOME", userConfig)
	t.Setenv("APPDATA", userConfig)
	keyA, idA := cliNodeKey(t)
	keyB, idB := cliNodeKey(t)
	startCore := func(keyIndex int) *node.Node {
		t.Helper()
		key := keyA
		if keyIndex == 1 {
			key = keyB
		}
		core, err := node.StartWithOptions(ctx, key, node.Options{
			ListenAddresses: []string{"/ip4/127.0.0.1/udp/0/quic-v1"},
			RelayDiagnostic: true, RelayMode: "disabled", STUNMode: "disabled", PortMappingMode: "disabled",
			DisableHolePunching: true, Version: version,
		})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = core.Close() })
		return core
	}
	a, b := startCore(0), startCore(1)
	var servers []*localapi.Server
	var serveWG sync.WaitGroup
	serverCtx, stopServers := context.WithCancel(ctx)
	t.Cleanup(func() {
		stopServers()
		for _, server := range servers {
			_ = server.Close()
		}
		serveWG.Wait()
	})
	for name, core := range map[string]*node.Node{"v6-cli-a": a, "v6-cli-b": b} {
		profileDir, err := config.ProfileDir(name)
		if err != nil {
			t.Fatal(err)
		}
		server, err := localapi.Listen(profileDir, automationHandler(core, nil))
		if err != nil {
			t.Fatal(err)
		}
		servers = append(servers, server)
		serveWG.Add(1)
		go func(server *localapi.Server) { defer serveWG.Done(); _ = server.Serve(serverCtx) }(server)
	}
	sink, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	oldStdout := os.Stdout
	os.Stdout = sink
	t.Cleanup(func() { os.Stdout = oldStdout; _ = sink.Close() })
	out := t.TempDir()
	inviteFile, acceptFile := filepath.Join(out, "invite-v6.txt"), filepath.Join(out, "accept-v6.txt")
	if err := runAutomationCLI(ctx, []string{"--profile", "v6-cli-a", "invite", "v6", "--output", inviteFile, "--json"}); err != nil {
		t.Fatalf("default invite CLI: %v", err)
	}
	inviteURI, err := readAutomationInput(inviteFile, nil)
	if err != nil {
		t.Fatal(err)
	}
	value, err := invite.ParseInteractiveInviteV6URI(inviteURI)
	if err != nil || value.Initiator != idA.String() {
		t.Fatalf("standard CLI did not create a signed v6 envelope for the local identity: %v", err)
	}
	input := filepath.Join(out, "invite-input.txt")
	if err := os.WriteFile(input, []byte(inviteURI+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	firstPass := runAutomationCLI(ctx, []string{"--profile", "v6-cli-b", "connect", "--input", input, "--json"})
	var exitErr *automationExitError
	if !errors.As(firstPass, &exitErr) || exitErr.code != 4 || b.Connected(idA) {
		t.Fatalf("v6 Invite did not stop for explicit identity confirmation before dialing: %v", firstPass)
	}
	if err := runAutomationCLI(ctx, []string{"--profile", "v6-cli-b", "connect", "--input", input,
		"--confirm-peer", idA.String(), "--output", acceptFile, "--json"}); err != nil {
		t.Fatalf("connect v6 Invite with explicit identity confirmation: %v", err)
	}
	acceptURI, err := readAutomationInput(acceptFile, nil)
	if err != nil {
		t.Fatal(err)
	}
	answer, err := invite.ParseInteractiveAcceptV6URI(acceptURI)
	if err != nil || answer.Initiator != idA.String() || answer.Responder != idB.String() || answer.InviteDigest != invite.InteractiveV5Digest(inviteURI) {
		t.Fatalf("standard CLI Accept was not bound to the exact signed v6 Invite: %v", err)
	}
	acceptInput := filepath.Join(out, "accept-input.txt")
	if err := os.WriteFile(acceptInput, []byte(acceptURI+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := runAutomationCLI(ctx, []string{"--profile", "v6-cli-a", "connect", "--input", acceptInput,
		"--confirm-peer", idB.String(), "--json"}); err != nil {
		t.Fatalf("connect v6 Accept with explicit responder confirmation: %v", err)
	}
	if err := waitForCLISession(ctx, a, answer.SessionID, "session authenticated"); err != nil {
		t.Fatalf("standard CLI/IPC v6 proof did not complete: %v", err)
	}
	if !a.Connected(idB) || !b.Connected(idA) {
		t.Fatal("v6 CLI did not establish both authenticated connection views")
	}
	if _, err := a.Ping(ctx, idB); err != nil {
		t.Fatalf("v6 authenticated connection did not support Ping: %v", err)
	}
}

func TestInteractiveInviteV7AutomationCLIAndIPCUsesDefaultInviteAndSingleConnectLifecycle(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	userConfig, err := os.MkdirTemp(os.TempDir(), "p-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(userConfig) })
	t.Setenv("XDG_CONFIG_HOME", userConfig)
	t.Setenv("APPDATA", userConfig)
	keyA, idA := cliNodeKey(t)
	keyB, idB := cliNodeKey(t)
	startCore := func(keyIndex int) *node.Node {
		t.Helper()
		key := keyA
		if keyIndex == 1 {
			key = keyB
		}
		core, err := node.StartWithOptions(ctx, key, node.Options{
			ListenAddresses: []string{"/ip4/127.0.0.1/udp/0/quic-v1"},
			RelayDiagnostic: true, RelayMode: "disabled", STUNMode: "disabled", PortMappingMode: "disabled",
			DisableHolePunching: true, Version: version,
		})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = core.Close() })
		return core
	}
	a, b := startCore(0), startCore(1)
	profiles := make(map[string]string)
	var servers []*localapi.Server
	var serveWG sync.WaitGroup
	serverCtx, stopServers := context.WithCancel(ctx)
	t.Cleanup(func() {
		stopServers()
		for _, server := range servers {
			_ = server.Close()
		}
		serveWG.Wait()
	})
	for name, core := range map[string]*node.Node{"v7-cli-a": a, "v7-cli-b": b} {
		profileDir, err := config.ProfileDir(name)
		if err != nil {
			t.Fatal(err)
		}
		profiles[name] = profileDir
		server, err := localapi.Listen(profileDir, automationHandler(core, nil))
		if err != nil {
			t.Fatal(err)
		}
		servers = append(servers, server)
		serveWG.Add(1)
		go func(server *localapi.Server) { defer serveWG.Done(); _ = server.Serve(serverCtx) }(server)
	}
	sink, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	oldStdout := os.Stdout
	os.Stdout = sink
	t.Cleanup(func() { os.Stdout = oldStdout; _ = sink.Close() })
	out := t.TempDir()
	inviteFile := filepath.Join(out, "invite-v7.txt")
	if err := runAutomationCLI(ctx, []string{"--profile", "v7-cli-a", "invite", "--output", inviteFile, "--json"}); err != nil {
		t.Fatalf("bare production invite command: %v", err)
	}
	inviteURI, err := readAutomationInput(inviteFile, nil)
	if err != nil {
		t.Fatal(err)
	}
	parsedInvite, err := invite.ParseInteractiveInviteV7URI(inviteURI)
	if err != nil || parsedInvite.Core.Initiator != idA.String() {
		t.Fatalf("bare invite did not create a signed v7 envelope: %v", err)
	}
	if parsedInvite.ParentTTLMillis != uint32(invite.InteractiveV7ParentLifetime/time.Millisecond) {
		t.Fatalf("Automation CLI created a v7 Invite with parent TTL %s, want %s", time.Duration(parsedInvite.ParentTTLMillis)*time.Millisecond, invite.InteractiveV7ParentLifetime)
	}
	var createdSession *invite.InteractiveSession
	for _, session := range a.Snapshot().InteractiveSessions {
		if session.ID == parsedInvite.Core.SessionID {
			createdSession = &session
			break
		}
	}
	wantParentExpiry := time.UnixMilli(parsedInvite.IssuedAtUnixMillis).Add(invite.InteractiveV7ParentLifetime)
	if createdSession == nil || !createdSession.ExpiresAt.Equal(wantParentExpiry) {
		t.Fatalf("Automation CLI/IPC session expiry does not match the signed v7 parent lifetime: session=%+v want=%s", createdSession, wantParentExpiry)
	}

	connect := func(profile, input, confirm, output string) error {
		t.Helper()
		args := []string{"--profile", profile, "connect", "--input", input, "--json"}
		if confirm != "" {
			args = append(args, "--confirm-peer", confirm)
		}
		if output != "" {
			args = append(args, "--output", output)
		}
		return runAutomationCLI(ctx, args)
	}
	putToken := func(name, token string) string {
		t.Helper()
		path := filepath.Join(out, name)
		if err := os.WriteFile(path, []byte(token+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	inviteInput := putToken("invite-input.txt", inviteURI)
	if err := connect("v7-cli-b", inviteInput, "", ""); !isAutomationExitCode(err, 4) || b.Connected(idA) {
		t.Fatalf("v7 Invite was not stopped for explicit identity review before dialing: %v", err)
	}
	acceptFile := filepath.Join(out, "accept-v7-fallback.txt")
	if err := connect("v7-cli-b", inviteInput, idA.String(), acceptFile); err != nil {
		t.Fatalf("connect v7 Invite after explicit identity confirmation: %v", err)
	}
	if err := waitForCLISession(ctx, a, parsedInvite.Core.SessionID, "awaiting responder identity confirmation"); err != nil {
		t.Fatalf("authenticated fast path did not deliver the signed Accept to the Invite creator: err=%v inviter=%+v responder=%+v inviter-events=%+v responder-events=%+v",
			err, a.Snapshot().InteractiveSessions, b.Snapshot().InteractiveSessions, a.RecentEvents(12), b.RecentEvents(12))
	}
	if err := connect("v7-cli-a", inviteInput, "", ""); !isAutomationExitCode(err, 4) {
		t.Fatalf("creator did not require explicit responder identity review: %v", err)
	}
	if err := connect("v7-cli-a", inviteInput, idB.String(), ""); err != nil {
		t.Fatalf("same connect command could not confirm the authenticated responder: %v", err)
	}
	if err := waitForCLISession(ctx, a, parsedInvite.Core.SessionID, "session authenticated"); err != nil {
		t.Fatalf("v7 IPC lifecycle did not complete authenticated Genesis and proof: %v", err)
	}
	if !a.Connected(idB) || !b.Connected(idA) {
		t.Fatal("v7 CLI lifecycle did not establish authenticated connections on both peers")
	}
	for _, item := range []struct {
		from *node.Node
		to   string
		text string
	}{{a, idB.String(), "v7 CLI ping/chat A to B"}, {b, idA.String(), "v7 CLI ping/chat B to A"}} {
		peerID, err := peer.Decode(item.to)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := item.from.Ping(ctx, peerID); err != nil {
			t.Fatalf("v7 CLI authenticated connection did not support Ping: %v", err)
		}
		message, err := item.from.SendChat(ctx, peerID, item.text)
		if err != nil || message.Status != "delivered" {
			t.Fatalf("v7 CLI authenticated connection did not support Chat: message=%+v err=%v", message, err)
		}
	}
}

func isAutomationExitCode(err error, code int) bool {
	var exitErr *automationExitError
	return errors.As(err, &exitErr) && exitErr.code == code
}

func waitForCLISession(ctx context.Context, core *node.Node, sessionID, state string) error {
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for {
		for _, session := range core.Snapshot().InteractiveSessions {
			if session.ID == sessionID && session.State == state {
				return nil
			}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}

func v3SessionFromIPC(ctx context.Context, profileDir, id string) (map[string]any, error) {
	response, err := localapi.Call(ctx, profileDir, localapi.Request{Command: "session.v3.status"})
	if err != nil {
		return nil, err
	}
	if !response.OK {
		return nil, fmt.Errorf("session v3 status: %s", response.Error)
	}
	items, ok := response.Data.([]any)
	if !ok {
		return nil, fmt.Errorf("session v3 status returned %T", response.Data)
	}
	var latest map[string]any
	for _, item := range items {
		result, ok := item.(map[string]any)
		if !ok {
			continue
		}
		coreSession, _ := nestedV3Session(result)
		if id != "" && coreSession["id"] == id {
			return result, nil
		}
		latest = result
	}
	return latest, nil
}

func nestedV3Session(result map[string]any) (map[string]any, bool) {
	session, ok := result["session"].(map[string]any)
	return session, ok
}

func waitV3CLIState(ctx context.Context, profileDir, id, state string) error {
	ticker := time.NewTicker(200 * time.Millisecond)
	defer ticker.Stop()
	for {
		result, err := v3SessionFromIPC(ctx, profileDir, id)
		if err != nil {
			return err
		}
		if result != nil && result["session_state"] == state {
			return nil
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("wait for %q: %w", state, ctx.Err())
		case <-ticker.C:
		}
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

func TestReadAutomationInputNormalizesOneWrappedInvitationURI(t *testing.T) {
	token := "prnlconnect://session/v3/accept/Ab9_-Ab9_-Ab9_-"
	path := filepath.Join(t.TempDir(), "wrapped-invite.txt")
	wrapped := strings.ReplaceAll(token, "Ab9", "Ab\r\n 9")
	if err := os.WriteFile(path, []byte(wrapped+"\r\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := readAutomationInput(path, nil)
	if err != nil || got != token {
		t.Fatalf("wrapped input changed or was rejected: equal=%t err=%v", got == token, err)
	}

	if _, err := readAutomationInput("", []string{token, token}); err == nil {
		t.Fatal("multiple invitation tokens were accepted as one token")
	}
	oversized := filepath.Join(t.TempDir(), "oversized.txt")
	if err := os.WriteFile(oversized, []byte(token+strings.Repeat(" ", invite.InvitationTextMaxBytes)), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := readAutomationInput(oversized, nil); err == nil {
		t.Fatal("oversized raw input was normalized before its bound was enforced")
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

func TestNATInspectorAutomationIPCCommandsAndExplicitExport(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	key, _ := cliNodeKey(t)
	core, err := node.StartWithOptions(ctx, key, node.Options{ListenAddresses: []string{"/ip4/127.0.0.1/udp/0/quic-v1"},
		RelayMode: "disabled", STUNMode: "disabled", ExternalSTUN: node.ExternalSTUNPolicy{Mode: "disabled"},
		PortMappingMode: "disabled", DisableHolePunching: true, Version: version})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = core.Close() })
	handler := automationHandler(core, nil)
	quick := handler(ctx, localapi.Request{Command: "nat.test"})
	if !quick.OK {
		t.Fatalf("quick NAT diagnostic IPC request failed: %+v", quick)
	}
	quickStatus, ok := quick.Data.(node.NATInspectorStatus)
	if !ok || quickStatus.Report.Mode != "quick" || quickStatus.State != "complete" {
		t.Fatalf("quick NAT IPC returned unexpected state: %#v", quick.Data)
	}
	started := handler(ctx, localapi.Request{Command: "nat.record", Args: []string{"start"}})
	if !started.OK {
		t.Fatalf("NAT recording did not start over IPC: %+v", started)
	}
	stopped := handler(ctx, localapi.Request{Command: "nat.record", Args: []string{"stop"}})
	if !stopped.OK {
		t.Fatalf("NAT recording did not stop over IPC: %+v", stopped)
	}
	stopStatus, ok := stopped.Data.(natinspector.RecorderStatus)
	if !ok || stopStatus.Enabled || stopStatus.EventCount != 0 {
		t.Fatalf("NAT recording IPC returned unexpected counters: %#v", stopped.Data)
	}
	path := filepath.Join(t.TempDir(), "nat-inspector.zip")
	exported := handler(ctx, localapi.Request{Command: "nat.export", Args: []string{path}})
	if !exported.OK {
		t.Fatalf("NAT export did not use the existing profile IPC: %+v", exported)
	}
	metadata, ok := exported.Data.(map[string]any)
	if !ok || metadata["privacy_notice"] == "" {
		t.Fatalf("NAT export omitted its privacy notice: %#v", exported.Data)
	}
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm()&0077 != 0 {
		t.Fatalf("IPC export is not owner-only: info=%v err=%v", info, err)
	}
	contents, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, forbidden := range []string{core.PeerID(), "127.0.0.1"} {
		if strings.Contains(string(contents), forbidden) {
			t.Fatalf("IPC export leaked %q", forbidden)
		}
	}
	status := handler(ctx, localapi.Request{Command: "nat.status"})
	if !status.OK {
		t.Fatalf("NAT status IPC request failed: %+v", status)
	}
}

func TestConnectionsAutomationCommandShowsNegotiatedSecurityProtocol(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	start := func() *node.Node {
		t.Helper()
		key, _ := cliNodeKey(t)
		core, err := node.StartWithOptions(ctx, key, node.Options{
			ListenAddresses: []string{"/ip4/127.0.0.1/tcp/0"}, RegistryPath: filepath.Join(t.TempDir(), "network-state.json"),
			RelayMode: "disabled", STUNMode: "disabled", PortMappingMode: "disabled", DisableHolePunching: true,
		})
		if err != nil {
			t.Fatalf("start test Core: %v", err)
		}
		t.Cleanup(func() { _ = core.Close() })
		return core
	}
	a, b := start(), start()
	if err := a.AddEntryPoint(ctx, b.ListenAddresses()[0]); err != nil {
		t.Fatalf("connect test profiles: %v", err)
	}
	remoteID, err := peer.Decode(b.PeerID())
	if err != nil {
		t.Fatal(err)
	}
	for {
		if _, cached := a.CachedControlState(remoteID); cached {
			break
		}
		select {
		case <-ctx.Done():
			t.Fatal("authenticated remote Control state was not cached")
		case <-time.After(10 * time.Millisecond):
		}
	}
	response := automationHandler(a, nil)(ctx, localapi.Request{Command: "connections"})
	if !response.OK {
		t.Fatalf("connections command failed: %+v", response)
	}
	peers, ok := response.Data.([]automationConnectionSummary)
	if !ok {
		t.Fatalf("connections command returned %T, want []automationConnectionSummary", response.Data)
	}
	for _, peerInfo := range peers {
		if peerInfo.PeerID.String() != b.PeerID() {
			continue
		}
		if len(peerInfo.ActiveConnections) == 0 || peerInfo.ActiveConnections[0].SecurityProtocol != "/noise" {
			t.Fatalf("Automation CLI omitted negotiated Noise: %+v", peerInfo.ActiveConnections)
		}
		if !peerInfo.AuthenticatedControlStateCached {
			t.Fatal("Automation CLI omitted the authenticated remote Control state for the connected peer")
		}
		encoded, err := json.Marshal(response.Data)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(encoded), `"SecurityProtocol":"/noise"`) {
			t.Fatalf("JSON connections output omitted the selected protocol: %s", encoded)
		}
		if !strings.Contains(string(encoded), `"authenticated_control_state_cached":true`) {
			t.Fatalf("JSON connections output omitted the remote Control state: %s", encoded)
		}
		summary := automationHandler(a, nil)(ctx, localapi.Request{Command: "status.summary"})
		if !summary.OK {
			t.Fatalf("bounded status summary failed: %+v", summary)
		}
		encodedSummary, err := json.Marshal(summary)
		if err != nil {
			t.Fatal(err)
		}
		if len(encodedSummary) > 4096 {
			t.Fatalf("status summary exceeded its intended compact bound: %d bytes", len(encodedSummary))
		}
		for _, forbidden := range []string{`"PeerID"`, `"Addresses"`, `"ListeningAddresses"`, `"InteractiveSessions"`} {
			if strings.Contains(string(encodedSummary), forbidden) {
				t.Fatalf("status summary includes a bulk or identity field %s", forbidden)
			}
		}
		return
	}
	t.Fatalf("Automation CLI connections omitted peer %s: %+v", b.PeerID(), peers)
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
	statusBytes, err := json.Marshal(status.Data)
	if err != nil {
		t.Fatal(err)
	}
	var statusSnapshot map[string]any
	if err := json.Unmarshal(statusBytes, &statusSnapshot); err != nil {
		t.Fatal(err)
	}
	if _, ok := statusSnapshot["NATDiscovery"]; !ok {
		t.Fatalf("standard status snapshot does not expose the bounded NAT Self-Discovery summary: %s", statusBytes)
	}
	chatList, err := localapi.Call(ctx, profileDir, localapi.Request{Command: "chat.list"})
	if err != nil || !chatList.OK {
		t.Fatalf("chat.list IPC failed: response=%+v err=%v", chatList, err)
	}
	if values, ok := chatList.Data.([]any); !ok || len(values) != 0 {
		t.Fatalf("new daemon should expose an empty in-memory chat list, got %#v", chatList.Data)
	}
	natQuick, err := localapi.Call(ctx, profileDir, localapi.Request{Command: "nat.test"})
	if err != nil || !natQuick.OK {
		t.Fatalf("nat.test did not traverse the running daemon's real local IPC endpoint: response=%+v err=%v", natQuick, err)
	}
	natRecordStart, err := localapi.Call(ctx, profileDir, localapi.Request{Command: "nat.record", Args: []string{"start"}})
	if err != nil || !natRecordStart.OK {
		t.Fatalf("nat.record start failed over the running daemon's local IPC endpoint: response=%+v err=%v", natRecordStart, err)
	}
	natRecordStop, err := localapi.Call(ctx, profileDir, localapi.Request{Command: "nat.record", Args: []string{"stop"}})
	if err != nil || !natRecordStop.OK {
		t.Fatalf("nat.record stop failed over the running daemon's local IPC endpoint: response=%+v err=%v", natRecordStop, err)
	}
	natStatus, err := localapi.Call(ctx, profileDir, localapi.Request{Command: "nat.status"})
	if err != nil || !natStatus.OK {
		t.Fatalf("nat.status failed over the running daemon's local IPC endpoint: response=%+v err=%v", natStatus, err)
	}
	if err := run([]string{"status", "--profile", "ipc-lifecycle", "--json"}); err != nil {
		t.Fatalf("status automation command failed: %v", err)
	}
	if err := run([]string{"--profile", "ipc-lifecycle", "--json", "status"}); err != nil {
		t.Fatalf("documented options-before-command automation invocation failed: %v", err)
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
