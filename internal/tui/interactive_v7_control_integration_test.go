package tui

import (
	"context"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/libp2p/go-libp2p/core/peer"
)

// This exercises the actual TUI parser/review/dispatcher and automatic Control
// exchange; an explicit ControlState call would hide the missing-state symptom.
func TestInteractiveV7TUIControlStateAfterDeclineAndReverseInvite(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	a, idA := startTUIV3Core(t, ctx)
	b, idB := startTUIV3Core(t, ctx)
	ma, mb := newModel(ctx, a, "test"), newModel(ctx, b, "test")
	clipboard := &tuiClipboard{}
	ma.clipboard, mb.clipboard = clipboard, clipboard
	ma.width, mb.width, ma.height, mb.height = 140, 140, 45, 45
	for _, core := range []interface{ StartNATDiagnosticRecording() error }{a, b} {
		if err := core.StartNATDiagnosticRecording(); err != nil {
			t.Fatal(err)
		}
	}
	if err := waitTUIUntil(ctx, func() bool { return a.Snapshot().Network.Generation > 0 && b.Snapshot().Network.Generation > 0 }); err != nil {
		t.Fatal(err)
	}
	for index := 0; index < 2; index++ {
		creator, recipient, creatorCore, recipientCore, creatorID, recipientID := &ma, &mb, a, b, idA, idB
		if index == 1 {
			creator, recipient, creatorCore, recipientCore, creatorID, recipientID = &mb, &ma, b, a, idB, idA
		}
		issued, ok := runTUICommand(t, creator, "invite").(inviteCreateResultMsg)
		if !ok || issued.err != nil || issued.token == "" {
			t.Fatalf("create: %#v", issued)
		}
		runTUICommand(t, recipient, "connect "+issued.token)
		if recipient.pendingInvitationReview == nil {
			t.Fatal("missing recipient identity review")
		}
		if index == 0 {
			updated, _ := recipient.Update(press(tea.KeyEscape, ""))
			*recipient = updated.(model)
			if recipientCore.Connected(creatorID) {
				t.Fatal("declined Invite established a connection")
			}
			runTUICommand(t, recipient, "connect "+issued.token)
		}
		accepted, ok := runTUIReview(t, recipient).(inviteCreateResultMsg)
		if !ok || accepted.err != nil {
			t.Fatalf("accept: %#v", accepted)
		}
		if err := waitTUIUntil(ctx, func() bool {
			id, err := creatorCore.InteractiveV7ExpectedPeer(issued.token)
			return err == nil && id == recipientID
		}); err != nil {
			t.Fatal(err)
		}
		// Re-entering one's stored Invite is the ordinary TUI fallback when an
		// asynchronous identity-review event has not yet been consumed by the UI.
		runTUICommand(t, creator, "connect "+issued.token)
		if creator.pendingInvitationReview == nil {
			t.Fatal("missing creator identity review")
		}
		confirmed, ok := runTUIReview(t, creator).(inviteCreateResultMsg)
		if !ok || confirmed.err != nil {
			t.Fatalf("confirm: %#v", confirmed)
		}
		if err := waitTUIUntil(ctx, func() bool { return tuiSessionState(creatorCore, issued.session.ID) == "session authenticated" }); err != nil {
			t.Fatal(err)
		}
		for _, side := range []struct {
			model  *model
			remote peer.ID
		}{{creator, recipientID}, {recipient, creatorID}} {
			if err := waitTUIUntil(ctx, func() bool {
				side.model.refresh()
				r := side.model.peerRecords[side.remote]
				return r.Revision > 0 && r.Confidence == "direct" && len(r.Capabilities) > 0 && len(r.ControlProtocols) > 0
			}); err != nil {
				t.Fatalf("missing validated Registry/UI state: %v", err)
			}
			rendered := strings.Join(side.model.renderPeerDetails(140, side.remote), "\n")
			if !strings.Contains(rendered, "tui-integration-test") || !strings.Contains(rendered, "/pornaul/control/1.0.0") {
				t.Fatalf("Participant Details omitted validated Control state: %s", rendered)
			}
		}
	}
}
