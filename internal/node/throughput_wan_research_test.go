//go:build linux

package node

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/libp2p/go-libp2p/core/crypto"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/pornaul/pornaul/internal/invite"
)

// TestThroughputWANAgent runs a temporary test-only worker over the existing Core.
func TestThroughputWANAgent(t *testing.T) {
	if os.Getenv("PRNL_THROUGHPUT_WAN_AGENT") != "1" {
		return
	}
	dir := os.Getenv("PRNL_THROUGHPUT_WAN_DIR")
	if dir == "" {
		t.Fatal("WAN research directory is required")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	key, err := loadOrCreateResearchIdentity(filepath.Join(dir, "identity.key"))
	if err != nil {
		writeWANStatus(dir, map[string]any{"stage": "identity-error", "error": err.Error()})
		return
	}
	token, err := os.ReadFile(filepath.Join(dir, "stream-token.bin"))
	if err != nil || len(token) != 32 {
		writeWANStatus(dir, map[string]any{"stage": "token-error"})
		return
	}
	n, err := StartWithOptions(context.Background(), key, Options{
		ListenAddresses: []string{"/ip4/0.0.0.0/tcp/0", "/ip4/0.0.0.0/udp/0/quic-v1"},
		RegistryPath:    filepath.Join(dir, "network-state.json"), PortMappingMode: "disabled",
		RelayMode: "disabled", STUNMode: "disabled", DisableHolePunching: true,
		ExternalSTUN: ExternalSTUNPolicy{Mode: "auto", DenyRussian: true, CustomServers: []string{"stun.cloudflare.com:3478"}},
	})
	if err != nil {
		writeWANStatus(dir, map[string]any{"stage": "node-start-error", "error": err.Error()})
		return
	}
	defer n.Close()
	installThroughputHandler(t, n, token, 0)
	ctx, cancel := context.WithTimeout(n.ctx, 20*time.Second)
	advanced, err := n.CreateAdvancedInviteContext(ctx)
	cancel()
	if err != nil {
		writeWANStatus(dir, map[string]any{"stage": "invite-error", "error": err.Error(), "external_stun_requests": n.Snapshot().ExternalSTUN.Requests})
		return
	}
	uri, err := invite.FormatAdvancedInviteURI(advanced)
	if err != nil {
		writeWANStatus(dir, map[string]any{"stage": "invite-format-error", "error": err.Error()})
		return
	}
	if err := writeWANFile(dir, "invite.uri", []byte(uri)); err != nil {
		t.Fatal(err)
	}
	sources, transports := map[string]int{}, map[string]int{}
	for _, candidate := range advanced.Candidates {
		sources[candidate.Source]++
		transports[candidate.Transport]++
	}
	writeWANStatus(dir, map[string]any{"stage": "invite-ready", "peer_id_redacted": true, "candidate_sources": sources, "candidate_transports": transports, "external_stun_requests": n.Snapshot().ExternalSTUN.Requests, "external_stun_last_result": n.Snapshot().ExternalSTUN.LastResult, "external_stun_error": n.Snapshot().ExternalSTUN.LastError})
	remoteBytes, err := waitWANFile(n.ctx, filepath.Join(dir, "remote-invite.uri"), 3*time.Minute)
	if err != nil {
		writeWANStatus(dir, map[string]any{"stage": "invite-exchange-timeout", "error": err.Error()})
		return
	}
	remote, err := invite.ParseAdvancedInviteURI(string(remoteBytes), time.Now())
	if err != nil {
		writeWANStatus(dir, map[string]any{"stage": "remote-invite-invalid", "error": err.Error()})
		return
	}
	if err := n.AddAdvancedInvite(remote); err != nil {
		writeWANStatus(dir, map[string]any{"stage": "candidate-import-error", "error": err.Error()})
		return
	}
	remoteID, err := peer.Decode(remote.PeerID)
	if err != nil {
		writeWANStatus(dir, map[string]any{"stage": "peer-id-error", "error": err.Error()})
		return
	}
	dialCtx, dialCancel := context.WithTimeout(n.ctx, 20*time.Second)
	dialErr := n.Connect(dialCtx, remoteID)
	dialCancel()
	waitErr := waitFor(90*time.Second, func() bool { return n.Connected(remoteID) })
	if waitErr != nil {
		writeWANStatus(dir, map[string]any{"stage": "connect-failed", "dial_error": errorString(dialErr), "wait_error": waitErr.Error(), "candidate_sources": sources, "external_stun_requests": n.Snapshot().ExternalSTUN.Requests})
		return
	}
	ctx, cancel = context.WithTimeout(n.ctx, 15*time.Second)
	state, controlErr := n.ControlState(ctx, remoteID)
	pingRTT, pingErr := n.Ping(ctx, remoteID)
	cancel()
	if controlErr != nil || state.PeerID != remote.PeerID || pingErr != nil {
		writeWANStatus(dir, map[string]any{"stage": "post-connect-validation-failed", "control_error": errorString(controlErr), "ping_error": errorString(pingErr)})
		return
	}
	connection := wanConnectionSummary(n, remoteID)
	if connection["type"] != "Direct" {
		writeWANStatus(dir, map[string]any{"stage": "not-direct", "connection": connection})
		return
	}
	writeWANStatus(dir, map[string]any{"stage": "connected", "connection": connection, "control_ok": true, "ping_ms": float64(pingRTT.Microseconds()) / 1000, "external_stun_requests": n.Snapshot().ExternalSTUN.Requests, "candidate_sources": sources, "candidate_transports": transports, "external_stun_last_result": n.Snapshot().ExternalSTUN.LastResult})
	for {
		if _, err := os.Stat(filepath.Join(dir, "stop")); err == nil {
			return
		}
		commandPath := filepath.Join(dir, "transfer.txt")
		if data, err := os.ReadFile(commandPath); err == nil {
			_ = os.Remove(commandPath)
			lines := strings.Split(strings.TrimSpace(string(data)), "\n")
			if len(lines) != 2 {
				writeWANStatus(dir, map[string]any{"stage": "invalid-transfer-command"})
				continue
			}
			sizes := strings.Split(lines[1], ",")
			if len(sizes) == 0 || len(sizes) > 2 {
				writeWANStatus(dir, map[string]any{"stage": "invalid-transfer-command"})
				continue
			}
			outcomes := make([]map[string]any, 0, len(sizes))
			for _, raw := range sizes {
				mib := 0
				if _, err := fmt.Sscanf(raw, "%d", &mib); err != nil || (mib != 1 && mib != 10) {
					outcomes = append(outcomes, map[string]any{"error": "only 1 MiB and 10 MiB are permitted"})
					break
				}
				before := n.Snapshot().ExternalSTUN.Requests
				start := time.Now()
				transferCtx, transferCancel := context.WithTimeout(n.ctx, 2*time.Minute)
				sent, digest, transferErr := sendThroughputStream(transferCtx, n, remoteID, token, int64(mib)<<20)
				transferCancel()
				elapsed := time.Since(start)
				outcome := map[string]any{"size_mib": mib, "bytes_sent": sent, "duration_ms": elapsed.Milliseconds(), "verified": transferErr == nil && sent == int64(mib)<<20, "external_stun_requests_before": before, "external_stun_requests_after": n.Snapshot().ExternalSTUN.Requests, "connection": wanConnectionSummary(n, remoteID)}
				if transferErr != nil {
					outcome["error"] = transferErr.Error()
				} else {
					outcome["sha256"] = fmt.Sprintf("%x", digest)
					outcome["mib_per_second"] = float64(sent) / (1 << 20) / elapsed.Seconds()
				}
				outcomes = append(outcomes, outcome)
				if transferErr != nil {
					break
				}
			}
			result, err := json.Marshal(map[string]any{"id": lines[0], "role": os.Getenv("PRNL_THROUGHPUT_WAN_ROLE"), "transfers": outcomes, "control_ok": true, "ping_ms": float64(pingRTT.Microseconds()) / 1000, "external_stun_requests": n.Snapshot().ExternalSTUN.Requests})
			if err != nil || writeWANFile(dir, "transfer-result.json", result) != nil {
				writeWANStatus(dir, map[string]any{"stage": "transfer-result-write-error"})
			}
		}
		time.Sleep(250 * time.Millisecond)
	}
}

func loadOrCreateResearchIdentity(path string) (crypto.PrivKey, error) {
	if data, err := os.ReadFile(path); err == nil {
		return crypto.UnmarshalPrivateKey(data)
	} else if !os.IsNotExist(err) {
		return nil, err
	}
	key, _, err := crypto.GenerateEd25519Key(nil)
	if err != nil {
		return nil, err
	}
	data, err := crypto.MarshalPrivateKey(key)
	if err != nil {
		return nil, err
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		return nil, err
	}
	return key, nil
}

func writeWANFile(dir, name string, data []byte) error {
	path := filepath.Join(dir, name)
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
func writeWANStatus(dir string, value any) {
	data, err := json.Marshal(value)
	if err == nil {
		_ = writeWANFile(dir, "status.json", data)
	}
}
func waitWANFile(ctx context.Context, path string, timeout time.Duration) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()
	for {
		if data, err := os.ReadFile(path); err == nil {
			return data, nil
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-ticker.C:
		}
	}
}
func errorString(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}
func wanConnectionSummary(n *Node, id peer.ID) map[string]any {
	transports, families := map[string]int{}, map[string]int{}
	for _, conn := range n.host.Network().ConnsToPeer(id) {
		transports[transportFor(conn.RemoteMultiaddr())]++
		if strings.Contains(conn.RemoteMultiaddr().String(), "/ip6/") {
			families["ipv6"]++
		} else {
			families["ipv4"]++
		}
	}
	return map[string]any{"type": n.connectionType(id), "transports": transports, "ip_families": families}
}
