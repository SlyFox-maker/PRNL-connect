package main

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"strings"
	"testing"
	"time"

	libcrypto "github.com/libp2p/go-libp2p/core/crypto"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/pornaul/pornaul/internal/node"
)

type interactiveCLI struct {
	input  *io.PipeWriter
	lines  chan string
	done   chan struct{}
	cancel context.CancelFunc
}

func TestHeadlessInteractiveCommandsUseSignedWorkflow(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 35*time.Second)
	defer cancel()
	keyA, idA := cliNodeKey(t)
	keyB, idB := cliNodeKey(t)
	startNode := func(key libcrypto.PrivKey, blocked peer.ID) *node.Node {
		t.Helper()
		n, err := node.StartWithOptions(ctx, key, node.Options{ListenAddresses: []string{"/ip4/127.0.0.1/udp/0/quic-v1"},
			RelayDiagnostic: true, BlockDirectPeer: blocked.String(), STUNMode: "disabled", RelayMode: "disabled", DisableHolePunching: true,
			Version: version})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = n.Close() })
		return n
	}
	a := startNode(keyA, idB)
	b := startNode(keyB, idA)
	cliA := startInteractiveCLI(t, ctx, a)
	cliB := startInteractiveCLI(t, ctx, b)

	cliA.send(t, "invite interactive")
	inviteStatus := cliA.readPrefix(t, "Interactive Invite ready")
	sessionID := parseSessionID(t, inviteStatus)
	inviteLine := cliA.readPrefix(t, "INTERACTIVE_INVITE_URI=")
	inviteURI := strings.TrimPrefix(inviteLine, "INTERACTIVE_INVITE_URI=")
	if !strings.HasPrefix(inviteURI, "prnlconnect://session/v1/invite/") {
		t.Fatalf("headless command returned a non-Interactive Invite: %q", inviteURI)
	}
	if a.Connected(idB) || b.Connected(idA) {
		t.Fatal("creating an Invite initiated a connection")
	}

	cliB.send(t, "accept "+inviteURI)
	acceptLine := cliB.readPrefix(t, "INTERACTIVE_ACCEPT_URI=")
	acceptURI := strings.TrimPrefix(acceptLine, "INTERACTIVE_ACCEPT_URI=")
	if !strings.HasPrefix(acceptURI, "prnlconnect://session/v1/accept/") {
		t.Fatalf("headless command returned a non-Interactive Accept: %q", acceptURI)
	}
	if a.Connected(idB) || b.Connected(idA) {
		t.Fatal("accepting an Invite initiated a connection before explicit approval")
	}

	cliA.send(t, "confirm "+acceptURI)
	confirmLine := cliA.readPrefix(t, "INTERACTIVE_CONFIRM_URI=")
	confirmURI := strings.TrimPrefix(confirmLine, "INTERACTIVE_CONFIRM_URI=")
	if !strings.HasPrefix(confirmURI, "prnlconnect://session/v1/confirm/") {
		t.Fatalf("headless command returned a non-Interactive Confirm: %q", confirmURI)
	}
	cliB.send(t, "connect-session "+confirmURI)
	cliA.send(t, "session start "+sessionID)

	resultA := cliA.readPrefix(t, "Interactive start: connected direct")
	resultB := cliB.readPrefix(t, "Interactive connect: connected direct")
	if !strings.Contains(resultA, idB.String()) || !strings.Contains(resultB, idA.String()) {
		t.Fatalf("headless result did not identify the authenticated participants: A=%q B=%q", resultA, resultB)
	}
	cliA.send(t, "ping "+idB.String())
	if line := cliA.readPrefix(t, "Ping succeeded"); !strings.Contains(line, idB.String()) || !strings.Contains(line, "RTT=") {
		t.Fatalf("headless command did not report libp2p Ping result: %q", line)
	}
}

func startInteractiveCLI(t *testing.T, parent context.Context, core *node.Node) *interactiveCLI {
	t.Helper()
	ctx, cancel := context.WithCancel(parent)
	inputReader, inputWriter := io.Pipe()
	outputReader, outputWriter := io.Pipe()
	cli := &interactiveCLI{input: inputWriter, lines: make(chan string, 64), done: make(chan struct{}), cancel: cancel}
	go func() {
		scanner := bufio.NewScanner(outputReader)
		for scanner.Scan() {
			cli.lines <- scanner.Text()
		}
		_ = outputReader.Close()
	}()
	go func() {
		defer close(cli.done)
		runHeadlessCommands(ctx, core, inputReader, outputWriter, cancel)
		_ = outputWriter.Close()
	}()
	t.Cleanup(func() {
		cancel()
		_ = inputWriter.Close()
		select {
		case <-cli.done:
		case <-time.After(3 * time.Second):
			t.Error("headless command loop did not stop after cancellation")
		}
	})
	return cli
}

func (cli *interactiveCLI) send(t *testing.T, command string) {
	t.Helper()
	if _, err := fmt.Fprintln(cli.input, command); err != nil {
		t.Fatalf("write headless command %q: %v", command, err)
	}
}

func (cli *interactiveCLI) readPrefix(t *testing.T, prefix string) string {
	t.Helper()
	timer := time.NewTimer(10 * time.Second)
	defer timer.Stop()
	for {
		select {
		case line := <-cli.lines:
			if strings.HasPrefix(line, prefix) {
				return line
			}
		case <-timer.C:
			t.Fatalf("timed out waiting for headless output prefix %q", prefix)
		case <-cli.done:
			t.Fatalf("headless command loop stopped before output prefix %q", prefix)
		}
	}
}

func parseSessionID(t *testing.T, statusLine string) string {
	t.Helper()
	for _, field := range strings.Fields(statusLine) {
		if strings.HasPrefix(field, "session=") {
			return strings.TrimPrefix(field, "session=")
		}
	}
	t.Fatalf("headless Invite status has no session ID: %q", statusLine)
	return ""
}

func cliNodeKey(t *testing.T) (libcrypto.PrivKey, peer.ID) {
	t.Helper()
	key, _, err := libcrypto.GenerateEd25519Key(nil)
	if err != nil {
		t.Fatal(err)
	}
	id, err := peer.IDFromPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	return key, id
}
