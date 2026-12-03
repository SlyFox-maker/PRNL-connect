//go:build windows

package tui

import (
	"context"
	"fmt"
	"os"
	"strconv"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/pornaul/pornaul/internal/config"
	"github.com/pornaul/pornaul/internal/node"
)

func TestManualWindowsVisualFixture(t *testing.T) {
	if os.Getenv("PRNL_TUI_VISUAL_FIXTURE") != "1" {
		t.Skip("manual Windows visual fixture")
	}
	count, err := strconv.Atoi(os.Getenv("PRNL_TUI_VISUAL_FIXTURE_PEERS"))
	if err != nil || count < 0 || count > 100 {
		t.Fatalf("invalid synthetic peer count %q", os.Getenv("PRNL_TUI_VISUAL_FIXTURE_PEERS"))
	}
	localID := testPeerID(t)
	peers := make([]node.PeerSummary, 0, count)
	// Documentation-only endpoints exercise Invite Actions without representing
	// a real peer or advertising loopback addresses that cannot be shared.
	for index := 0; index < count; index++ {
		id := testPeerID(t)
		port := 42000 + index
		peers = append(peers, node.PeerSummary{
			PeerID: id, Connected: true, ConnectionType: "Direct", DirectConnections: 1,
			ActiveConnections: []node.PeerConnectionSummary{{
				ConnectionType: "Direct", Transport: "QUIC", Direction: "outbound",
				LocalAddress:  "/ip4/127.0.0.1/udp/41000/quic-v1",
				RemoteAddress: fmt.Sprintf("/ip4/203.0.113.%d/udp/%d/quic-v1", index+1, port),
				Opened:        time.Now().Add(-time.Minute),
			}},
		})
	}
	core := testCore(localID, peers...)
	core.snapshot.Mode = "auto-server"
	core.snapshot.ListeningAddresses = []string{"/ip4/127.0.0.1/udp/41000/quic-v1"}
	settings := config.Config{
		IdentityPath:     "synthetic-fixture/identity.key",
		ListenAddresses:  []string{"/ip4/127.0.0.1/udp/41000/quic-v1"},
		PortMappingMode:  "disabled",
		RelayMode:        "disabled",
		STUNMode:         "disabled",
		ExternalSTUNMode: "disabled",
	}
	// Keep the manual window alive long enough to inspect multiple views and
	// capture screenshots without racing a short automation timeout.
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancel()
	if os.Getenv("PRNL_TUI_VISUAL_FIXTURE_VIEW") == "invite-actions" {
		if len(peers) == 0 {
			t.Fatal("Invite Actions fixture requires at least one synthetic peer")
		}
		m := newModel(ctx, core, "0.5.14.2.3", settings)
		m.setTab(tabTopology)
		m.selectedTopology = peers[0].PeerID
		link, err := m.topologyConnectLink(m.selectedTopology)
		if err != nil {
			t.Fatalf("prepare synthetic Invite Actions view: %v", err)
		}
		m.lastInvitationToken = link
		m.openClipboardActions(link, true)
		if _, err := tea.NewProgram(m, tea.WithContext(ctx)).Run(); err != nil {
			t.Fatal(err)
		}
		return
	}
	if err := Run(ctx, core, "0.5.14.2.3", settings); err != nil {
		t.Fatal(err)
	}
}
