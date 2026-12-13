package tui

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
)

func TestOSC52PayloadLimitIsExplicitAndDoesNotTruncate(t *testing.T) {
	withinLimit := strings.Repeat("x", osc52ClipboardMaxBytes)
	if err := validateOSC52Payload(withinLimit); err != nil {
		t.Fatalf("payload at limit rejected: %v", err)
	}
	tooLarge := withinLimit + "y"
	if err := validateOSC52Payload(tooLarge); err == nil || !strings.Contains(err.Error(), "file export") {
		t.Fatalf("oversized payload was not routed to file export: %v", err)
	}
	if len(tooLarge) != osc52ClipboardMaxBytes+1 || !strings.HasSuffix(tooLarge, "y") {
		t.Fatal("test payload changed unexpectedly")
	}
	if err := validateOSC52Payload("invite-雪"); err != nil {
		t.Fatalf("valid UTF-8 payload rejected: %v", err)
	}
	if err := validateOSC52Payload(string([]byte{0xff})); err == nil {
		t.Fatal("invalid UTF-8 payload accepted")
	}
}

func TestClipboardFallbackActionsDoNotPrintInvitationAndOSC52IsUnconfirmed(t *testing.T) {
	token := "prnlconnect://session/v2/invite/secret-example"
	m := newModel(context.Background(), testCore(testPeerID(t)), "test")
	m.lastInvitationToken = token
	updated, _ := m.Update(clipboardCopyResultMsg{address: token, invitation: true, err: errors.New("no native clipboard")})
	m = updated.(model)
	if !m.showClipboardActions || strings.Contains(strings.Join(m.output, "\n"), token) || strings.Contains(m.View().Content, token) {
		t.Fatal("clipboard failure exposed token or omitted fallback menu")
	}
	cmd := sendKey(&m, press('o', "o"))
	if cmd == nil || m.showClipboardActions {
		t.Fatal("OSC 52 option did not enqueue a terminal clipboard request")
	}
	if output := strings.Join(m.output, "\n"); strings.Contains(output, token) || !strings.Contains(output, "cannot confirm clipboard contents") || strings.Contains(output, "copied and verified") {
		t.Fatalf("OSC 52 result was falsely confirmed or token leaked: %s", output)
	}
	if cmd() == nil {
		t.Fatal("OSC 52 command did not produce Bubble Tea's clipboard request")
	}
}

func TestClipboardFallbackCanExportOrViewLatestInvitation(t *testing.T) {
	token := "prnlconnect://session/v1/accept/example"
	m := newModel(context.Background(), testCore(testPeerID(t)), "test")
	m.lastInvitationToken = token
	m.openClipboardActions(token, true)
	sendKey(&m, press('f', "f"))
	if !m.commandMode || m.input.String() != "invite export latest " || m.showClipboardActions {
		t.Fatalf("file export option did not open safe path input: command=%t input=%q", m.commandMode, m.input.String())
	}

	m.commandMode = false
	m.openClipboardActions(token, true)
	sendKey(&m, press('v', "v"))
	if !m.showInvitationToken || strings.Join(m.invitationTokenChunks(7), "") != token {
		t.Fatal("view option did not expose the complete invitation on explicit request")
	}
}

func TestYOpensLatestInvitationActionsOutsideCopyContexts(t *testing.T) {
	m := newModel(context.Background(), testCore(testPeerID(t)), "test")
	m.activeTab = tabPeers
	m.lastInvitationToken = "prnlconnect://session/v2/candidate-update/value"
	cmd := sendKey(&m, press('y', "y"))
	if cmd != nil || !m.showClipboardActions || !strings.Contains(m.View().Content, "Export latest invitation") {
		t.Fatal("Y did not open actions for the latest invitation")
	}
}

func TestPasteMessagePreservesLongUnicodeInviteInput(t *testing.T) {
	m := newModel(context.Background(), testCore(testPeerID(t)), "test")
	m.commandMode = true
	value := "connect prnlconnect://invite/" + strings.Repeat("雪", 6000)
	updated, _ := m.Update(tea.PasteMsg{Content: value})
	m = updated.(model)
	if got := m.input.String(); got != value {
		t.Fatalf("terminal paste changed content: got %d bytes, want %d", len(got), len(value))
	}
}

func TestPasteMessageNormalizesWrappedInvitationAndRejectsCommandInjection(t *testing.T) {
	core := &interactiveInviteV3FakeCore{fakeCore: testCore(testPeerID(t)), responder: testPeerID(t)}
	m := newModel(context.Background(), core, "test")
	m.commandMode = true
	token := "prnlconnect://session/v3/accept/Ab9_-Ab9_-Ab9_-"
	cut := strings.LastIndex(token, "-") + 1
	wrapped := "connect " + token[:cut] + "\r\n\t" + token[cut:] + "\r\n"
	updated, _ := m.Update(tea.PasteMsg{Content: wrapped})
	m = updated.(model)
	if got := m.input.String(); got != "connect "+token {
		t.Fatalf("wrapped invitation paste changed URI bytes: got %q, want %q", got, "connect "+token)
	}

	m.input.Set("")
	updated, _ = m.Update(tea.PasteMsg{Content: "status\nhelp"})
	m = updated.(model)
	if m.input.String() != "" || !strings.Contains(strings.Join(m.output, "\n"), "multiline commands are not executed") {
		t.Fatal("ordinary multiline command was not rejected")
	}

	m.input.Set("")
	updated, _ = m.Update(tea.PasteMsg{Content: "connect " + token + "\nhelp"})
	m = updated.(model)
	if got := m.input.String(); got != "connect "+token+"help" {
		t.Fatalf("wrapped trailing text was split into a second command instead of remaining in one token: %q", got)
	}
	updated, cmd := m.Update(press(tea.KeyEnter, ""))
	m = updated.(model)
	if cmd == nil {
		t.Fatal("wrapped token was split or rejected before the existing Core parser")
	}
	result, ok := cmd().(interactiveSessionResultMsg)
	if !ok || result.operation != "interactive-v3-connect-accept" || len(core.importedAccept) != 1 || core.importedAccept[0] != token+"help" || strings.Contains(strings.Join(m.output, "\n"), "› help") {
		t.Fatal("paste suffix was not kept inside a single token/dispatch: result=" + fmt.Sprintf("%#v", result))
	}
}

func TestReadInvitationFileNormalizesOnlyRecognizedWrappedURI(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "invitation-测试.txt")
	token := "prnlconnect://session/v2/candidate-update/" + strings.Repeat("A", 2048)
	wrapped := strings.ReplaceAll(token, "A", "A\r\n \t")
	if err := os.WriteFile(path, []byte(wrapped+"\r\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := readInvitationTokenFile(path)
	if err != nil || got != token {
		t.Fatalf("imported token changed: equal=%t err=%v", got == token, err)
	}
	if err := os.WriteFile(path, []byte("prefix\nwrapped"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := readInvitationTokenFile(path); err == nil {
		t.Fatal("non-URI wrapped text was accepted")
	}
	if err := os.WriteFile(path, []byte(token+"\n\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := readInvitationTokenFile(path); err == nil {
		t.Fatal("multiple trailing line endings were silently normalized")
	}
	if err := os.WriteFile(path, []byte{0xff}, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := readInvitationTokenFile(path); err == nil {
		t.Fatal("invalid UTF-8 invitation file was accepted")
	}
	if err := os.WriteFile(path, []byte(strings.Repeat("x", invitationFileMaxBytes+1)), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := readInvitationTokenFile(path); err == nil {
		t.Fatal("oversized invitation file was accepted")
	}
}

func TestInvitationFileImportUsesExistingReviewFlowWithoutLoggingToken(t *testing.T) {
	localID, _, token := makeAdvancedInviteForTUI(t)
	path := filepath.Join(t.TempDir(), "advanced invite 测试.txt")
	if err := os.WriteFile(path, []byte(token+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	m := newModel(context.Background(), testCore(localID), "test")
	m.input.Set("invite import \"" + path + "\"")
	loadCmd := m.submit()
	if loadCmd == nil {
		t.Fatal("file import did not start")
	}
	loaded, ok := loadCmd().(inviteImportResultMsg)
	if !ok || loaded.err != nil || loaded.token != token {
		t.Fatalf("file import result = %#v", loaded)
	}
	updated, followup := m.Update(loaded)
	m = updated.(model)
	if followup != nil || m.pendingInvite == nil || m.commandMode {
		t.Fatal("file import did not enter existing Advanced Invite review flow")
	}
	output := strings.Join(m.output, "\n")
	if strings.Contains(output, token) || strings.Contains(m.View().Content, token) || !strings.Contains(output, "invitation token redacted") {
		t.Fatalf("file import exposed token in output or view: %s", output)
	}
}

func TestInvitationMessageMapsToExistingWorkflowCommands(t *testing.T) {
	tests := []struct {
		uri, want string
	}{
		{"prnlconnect://session/v1/invite/value", "accept"},
		{"prnlconnect://session/v1/accept/value", "confirm"},
		{"prnlconnect://session/v1/confirm/value", "connect-session"},
		{"prnlconnect://session/v2/invite/value", "accept"},
		{"prnlconnect://session/v2/accept/value", "session connect"},
		{"prnlconnect://session/v2/candidate-update/value", "session update"},
		{"prnlconnect://session/v6/invite/opaque", "invite connect"},
		{"prnlconnect://session/v6/accept/opaque", "invite connect"},
	}
	for _, test := range tests {
		got, err := invitationCommandForToken(test.uri)
		if err != nil || got != test.want {
			t.Errorf("invitationCommandForToken(%q) = %q, %v; want %q", test.uri, got, err, test.want)
		}
	}
}

func TestInteractiveV2InviteFileRoutesAcceptToSessionConnect(t *testing.T) {
	command, err := invitationCommandForToken("prnlconnect://session/v2/accept/opaque-value")
	if err != nil || command != "session connect" {
		t.Fatalf("v2 Accept import route = %q, %v; want session connect", command, err)
	}
}

func TestTUIRefreshesAndCopiesV2CandidateUpdate(t *testing.T) {
	localID := testPeerID(t)
	token := "prnlconnect://session/v2/candidate-update/signed-update"
	core := &candidateUpdateFakeCore{fakeCore: testCore(localID), token: token}
	clipboard := &fakeClipboard{}
	m := newModel(context.Background(), core, "test")
	m.clipboard = clipboard
	m.input.Set("session refresh session-01")
	command := m.submit()
	if command == nil {
		t.Fatal("session refresh did not start")
	}
	result, ok := command().(inviteCreateResultMsg)
	if !ok || result.err != nil || result.operation != "candidate-update" || result.token != token {
		t.Fatalf("candidate refresh result = %#v", result)
	}
	updated, copyCommand := m.Update(result)
	m = updated.(model)
	if copyCommand == nil || m.lastInvitationToken != token || strings.Contains(strings.Join(m.output, "\n"), token) {
		t.Fatal("candidate update was not retained for explicit fallback or leaked to TUI output")
	}
	if len(core.refreshedIDs) != 1 || core.refreshedIDs[0] != "session-01" {
		t.Fatalf("refreshed session IDs = %v", core.refreshedIDs)
	}
	copyResult, ok := copyCommand().(clipboardCopyResultMsg)
	if !ok || copyResult.err != nil || copyResult.address != token || !copyResult.invitation {
		t.Fatalf("candidate-update clipboard result = %#v", copyResult)
	}
	updated, _ = m.Update(copyResult)
	m = updated.(model)
	if clipboard.value != token || !strings.Contains(strings.Join(m.output, "\n"), "Invitation copied and verified") || strings.Contains(strings.Join(m.output, "\n"), token) {
		t.Fatal("candidate update was not copied exactly or ordinary status exposed the token")
	}
}
