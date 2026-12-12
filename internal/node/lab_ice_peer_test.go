package node

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/libp2p/go-libp2p/core/crypto"
	ice "github.com/pion/ice/v4"
	"github.com/pornaul/pornaul/internal/iceconnectivity"
)

// TestLabICEPeer is an opt-in, test-binary-only peer used by lab.cli to
// exchange ephemeral ICE parameters through a private task directory. It
// deliberately avoids production Invite/Accept signaling. The Node's normal
// quicreuse socket and PRNL STUN dispatcher are used unchanged.
func TestLabICEPeer(t *testing.T) {
	directory := os.Getenv("PRNL_LAB_ICE_DIR")
	if directory == "" {
		t.Skip("test-only ICE lab controller is not enabled")
	}
	side := os.Getenv("PRNL_LAB_ICE_SIDE")
	localIP := net.ParseIP(os.Getenv("PRNL_LAB_ICE_LOCAL_IP"))
	publicIP := net.ParseIP(os.Getenv("PRNL_LAB_ICE_PUBLIC_IP"))
	remoteIP := net.ParseIP(os.Getenv("PRNL_LAB_ICE_REMOTE_IP"))
	remoteObserver := net.ParseIP(os.Getenv("PRNL_LAB_ICE_OBSERVER_IP"))
	port, err := strconv.Atoi(os.Getenv("PRNL_LAB_ICE_PORT"))
	if err != nil || port < 0 || port > 65535 || (side != "a" && side != "b") ||
		localIP == nil || publicIP == nil || remoteIP == nil || remoteObserver == nil {
		t.Fatal("test-only ICE controller configuration is invalid")
	}
	if os.Getenv("PRNL_LAB_ICE_ENGINE") == "webrtc-datachannel" {
		runLabWebRTCPeer(t, directory, side, localIP, publicIP, remoteIP, remoteObserver)
		return
	}
	if engine := os.Getenv("PRNL_LAB_ICE_ENGINE"); engine != "" && engine != "shared-socket-ice" {
		t.Fatal("test-only ICE engine selection is invalid")
	}
	if err := os.MkdirAll(directory, 0o700); err != nil {
		t.Fatal("create task-owned ICE exchange directory")
	}
	if err := os.Chmod(directory, 0o700); err != nil {
		t.Fatal("secure task-owned ICE exchange directory")
	}
	workerStage := "identity_generation"
	defer func() {
		if !t.Failed() {
			return
		}
		resultPath := filepath.Join(directory, "result-"+side+".json")
		if _, err := os.Lstat(resultPath); err == nil || !errors.Is(err, os.ErrNotExist) {
			return
		}
		result := labICEResult{Status: "FAIL", Failure: "worker_" + workerStage}
		data, err := json.Marshal(result)
		if err != nil {
			return
		}
		file, err := os.OpenFile(resultPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err != nil {
			return
		}
		_, _ = file.Write(data)
		_ = file.Close()
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	key, _, err := crypto.GenerateEd25519Key(nil)
	if err != nil {
		t.Fatal("generate ephemeral lab identity")
	}
	listen := fmt.Sprintf("/ip4/%s/udp/%d/quic-v1", localIP, port)
	workerStage = "core_host_start"
	node, err := StartWithOptions(ctx, key, Options{
		ListenAddresses: []string{listen}, STUNMode: "disabled",
		ExternalSTUN: ExternalSTUNPolicy{Mode: "disabled"},
		RelayMode:    "disabled", DisableHolePunching: true,
	})
	if err != nil {
		t.Fatal("start task-owned Core Host")
	}
	defer func() { _ = node.Close() }()
	workerStage = "network_readiness"
	if err := node.waitForInitialNetworkBaseline(ctx); err != nil {
		t.Fatal("wait for Core network readiness")
	}
	workerStage = "shared_socket_validation"
	shared, err := node.stun.LocalAddr(0)
	if err != nil {
		t.Fatal("read shared QUIC socket")
	}
	sharedUDP, ok := shared.(*net.UDPAddr)
	if !ok || !sharedUDP.IP.Equal(localIP) || sharedUDP.Port < 1 ||
		(port != 0 && sharedUDP.Port != port) {
		t.Fatalf("Core STUN dispatcher is not attached to the requested shared QUIC socket")
	}
	if os.Getenv("PRNL_LAB_ICE_PRECHECK_STUN") == "1" {
		workerStage = "precheck_stun"
		mapped, _, probeErr := node.stun.Probe(ctx, 0, &net.UDPAddr{IP: remoteObserver, Port: 3478})
		precheck := struct {
			ProbeSucceeded                    bool
			MappedPortMatchesSharedQUICSocket bool
		}{ProbeSucceeded: probeErr == nil && mapped != nil}
		if precheck.ProbeSucceeded {
			precheck.MappedPortMatchesSharedQUICSocket = mapped.IP.Equal(publicIP) && mapped.Port == sharedUDP.Port
		}
		if err := writeLabICEJSON(filepath.Join(directory, "precheck-stun-"+side+".json"), precheck); err != nil {
			t.Fatal("write sanitized pre-ICE STUN status")
		}
		if !precheck.ProbeSucceeded {
			writeLabICEResult(t, directory, side, labICEResult{Status: "INCONCLUSIVE",
				Failure: "pre_ice_stun_probe_failed", SocketShared: true})
			return
		}
	}

	role := iceconnectivity.RoleControlled
	if os.Getenv("PRNL_LAB_ICE_ROLE") == "controlling" {
		role = iceconnectivity.RoleControlling
	} else if os.Getenv("PRNL_LAB_ICE_ROLE") != "controlled" {
		t.Fatal("test-only ICE role is invalid")
	}
	workerStage = "ice_engine_create"
	engine, err := iceconnectivity.New(ctx, iceconnectivity.Config{
		Service: node.stun, Socket: 0, NetworkGeneration: node.stun.NetworkGeneration(),
		STUNServers: []string{"stun:" + remoteObserver.String() + ":3478"},
		Role:        role,
		ValidateRemoteCandidate: func(candidate ice.Candidate) error {
			if !net.ParseIP(candidate.Address()).Equal(remoteIP) {
				return errors.New("candidate is outside the isolated peer allowlist")
			}
			return nil
		},
	})
	if err != nil {
		t.Fatal("create shared-socket ICE session")
	}
	defer func() { _ = engine.Close() }()

	workerStage = "ice_gather"
	started := time.Now()
	local, err := engine.Gather(ctx)
	if err != nil {
		writeLabICEResult(t, directory, side, labICEResult{Status: "FAIL", Failure: labICEFailure(err),
			SocketShared: true, GatherElapsedMS: time.Since(started).Milliseconds()})
		return
	}
	local.Candidates = filterLabICECandidates(local.Candidates, publicIP)
	if len(local.Candidates) == 0 {
		writeLabICEResult(t, directory, side, labICEResult{Status: "FAIL", Failure: "no_public_candidate",
			SocketShared: true, GatherElapsedMS: time.Since(started).Milliseconds()})
		return
	}
	workerStage = "parameter_exchange"
	gatheredAt := time.Now()
	candidateSummary := summarizeLabICECandidates(local.Candidates)
	gatherStatus := struct {
		SharedSocket                 bool
		SrflxCandidateCount          int
		SrflxPortMatchesSharedSocket bool
	}{
		SharedSocket:        sharedUDP.Port > 0,
		SrflxCandidateCount: candidateSummary.Srflx,
		SrflxPortMatchesSharedSocket: candidateSummary.Srflx == 1 &&
			candidateSummary.SrflxPort == sharedUDP.Port,
	}
	if err := writeLabICEJSON(filepath.Join(directory, "gather-"+side+".json"), gatherStatus); err != nil {
		t.Fatal("write sanitized test-only ICE gathering status")
	}
	paramsPath := filepath.Join(directory, "params-"+side+".json")
	if err := writeLabICEJSON(paramsPath, local); err != nil {
		t.Fatal("write private test-only ICE exchange")
	}
	var remote iceconnectivity.Parameters
	remoteSide := "a"
	if side == "a" {
		remoteSide = "b"
	}
	if err := waitLabICEJSON(ctx, filepath.Join(directory, "params-"+remoteSide+".json"), &remote); err != nil {
		writeLabICEResult(t, directory, side, labICEResult{Status: "INCONCLUSIVE", Failure: "peer_parameter_exchange_timeout",
			SocketShared: true, LocalCandidates: summarizeLabICECandidates(local.Candidates),
			GatherElapsedMS: time.Since(started).Milliseconds()})
		return
	}
	if os.Getenv("PRNL_LAB_ICE_RELEASE_BARRIER") == "1" {
		var release struct {
			Ready bool
		}
		if err := waitLabICEJSON(ctx, filepath.Join(directory, "mapping-ready.json"), &release); err != nil || !release.Ready {
			writeLabICEResult(t, directory, side, labICEResult{Status: "INCONCLUSIVE",
				Failure: "mapping_release_barrier_not_ready", SocketShared: true,
				LocalCandidates: summarizeLabICECandidates(local.Candidates),
				GatherElapsedMS: time.Since(started).Milliseconds()})
			return
		}
	}
	if os.Getenv("PRNL_LAB_ICE_CHECK_BARRIER") == "1" {
		workerStage = "check_rendezvous"
		if err := writeLabICEJSON(filepath.Join(directory, "checks-ready-"+side+".json"), struct {
			Ready bool
		}{Ready: true}); err != nil {
			t.Fatal("write pre-check readiness event")
		}
		var release struct {
			Ready       bool   `json:"ready"`
			FirstSide   string `json:"first_side"`
			OffsetDelay int    `json:"offset_delay_ms"`
		}
		if err := waitLabICEJSON(ctx, filepath.Join(directory, "checks-release.json"), &release); err != nil ||
			!release.Ready || (release.FirstSide != "" && release.FirstSide != "a" && release.FirstSide != "b") ||
			release.OffsetDelay < 0 || release.OffsetDelay > 200 {
			writeLabICEResult(t, directory, side, labICEResult{Status: "INCONCLUSIVE",
				Failure: "check_release_barrier_invalid", SocketShared: true,
				LocalCandidates: summarizeLabICECandidates(local.Candidates)})
			return
		}
		if release.FirstSide != "" && side != release.FirstSide && release.OffsetDelay > 0 {
			time.Sleep(time.Duration(release.OffsetDelay) * time.Millisecond)
		}
	}
	responderFirst := os.Getenv("PRNL_LAB_ICE_RESPONDER_FIRST") == "1"
	if responderFirst && os.Getenv("PRNL_LAB_ICE_RELEASE_BARRIER") != "1" {
		t.Fatal("responder-first ICE ordering requires the pre-check laboratory barrier")
	}
	checkingAt := time.Now()
	workerStage = "connectivity_check"
	var result *iceconnectivity.Result
	var connectErr error
	type connectOutcome struct {
		result *iceconnectivity.Result
		err    error
	}
	if responderFirst && role == iceconnectivity.RoleControlled {
		outcome := make(chan connectOutcome, 1)
		connectInvoked := make(chan struct{})
		go func() {
			close(connectInvoked)
			value, connectErr := engine.Connect(ctx, remote)
			outcome <- connectOutcome{result: value, err: connectErr}
		}()
		<-connectInvoked
		// The lab runners set GOMAXPROCS=1. Yield once so the controlled
		// worker enters Session.Connect before its local parameters are
		// released to the controlling peer, matching v5 responder ordering.
		runtime.Gosched()
		if err := writeLabICEJSON(filepath.Join(directory, "responder-check-started.json"), struct {
			Started bool
		}{Started: true}); err != nil {
			t.Fatal("write responder-first ICE start event")
		}
		completed := <-outcome
		result, connectErr = completed.result, completed.err
	} else {
		if responderFirst {
			var start struct{ Started bool }
			if err := waitLabICEJSON(ctx, filepath.Join(directory, "responder-check-started.json"), &start); err != nil || !start.Started {
				writeLabICEResult(t, directory, side, labICEResult{Status: "INCONCLUSIVE",
					Failure: "responder_first_start_event_missing", SocketShared: true,
					LocalCandidates: summarizeLabICECandidates(local.Candidates),
					GatherElapsedMS: checkingAt.Sub(started).Milliseconds()})
				return
			}
		}
		checkingAt = time.Now()
		result, connectErr = engine.Connect(ctx, remote)
	}
	err = connectErr
	if err != nil {
		writeLabICEResult(t, directory, side, labICEResult{Status: "FAIL", Failure: labICEFailure(err),
			SocketShared: true, LocalCandidates: summarizeLabICECandidates(local.Candidates),
			GatherElapsedMS:         checkingAt.Sub(started).Milliseconds(),
			CheckStartAfterGatherMS: checkingAt.Sub(gatheredAt).Milliseconds(),
			CheckElapsedMS:          time.Since(checkingAt).Milliseconds(), Dispatcher: node.stun.DispatcherStats()})
		return
	}
	localAddressOK := candidateAddressAllowed(result.Pair.Local, []net.IP{localIP, publicIP})
	remoteAddressOK := candidateAddressAllowed(result.Pair.Remote, []net.IP{remoteIP})
	writeLabICEResult(t, directory, side, labICEResult{Status: "PASS", Failure: "none",
		SocketShared: true, LocalCandidates: summarizeLabICECandidates(local.Candidates),
		LocalCandidateAddressOK: localAddressOK, RemoteCandidateAddressOK: remoteAddressOK,
		NominatedLocalType: result.Pair.LocalType.String(), NominatedRemoteType: result.Pair.RemoteType.String(),
		Role: roleName(result.Role), GatherElapsedMS: checkingAt.Sub(started).Milliseconds(),
		CheckStartAfterGatherMS: checkingAt.Sub(gatheredAt).Milliseconds(),
		CheckElapsedMS:          time.Since(checkingAt).Milliseconds(), Dispatcher: node.stun.DispatcherStats()})
}

type labICEResult struct {
	Status                   string                 `json:"status"`
	Failure                  string                 `json:"failure"`
	SocketShared             bool                   `json:"shared_quic_socket"`
	LocalCandidates          labICECandidateSummary `json:"local_candidates"`
	LocalCandidateAddressOK  bool                   `json:"local_candidate_address_matches_expected"`
	RemoteCandidateAddressOK bool                   `json:"remote_candidate_address_matches_allowlist"`
	NominatedLocalType       string                 `json:"nominated_local_type,omitempty"`
	NominatedRemoteType      string                 `json:"nominated_remote_type,omitempty"`
	Role                     string                 `json:"role,omitempty"`
	GatherElapsedMS          int64                  `json:"gather_elapsed_ms"`
	CheckStartAfterGatherMS  int64                  `json:"check_start_after_gather_ms"`
	CheckElapsedMS           int64                  `json:"check_elapsed_ms"`
	Dispatcher               interface{}            `json:"dispatcher,omitempty"`
}

type labICECandidateSummary struct {
	Total     int `json:"total"`
	Host      int `json:"host"`
	Srflx     int `json:"srflx"`
	Prflx     int `json:"prflx"`
	Relay     int `json:"relay"`
	SrflxPort int `json:"srflx_port,omitempty"`
}

func filterLabICECandidates(candidates []string, publicIP net.IP) []string {
	result := make([]string, 0, len(candidates))
	for _, value := range candidates {
		fields := strings.Fields(value)
		if len(fields) < 8 || !net.ParseIP(fields[4]).Equal(publicIP) {
			continue
		}
		result = append(result, value)
	}
	return result
}

func summarizeLabICECandidates(candidates []string) labICECandidateSummary {
	result := labICECandidateSummary{Total: len(candidates)}
	for _, value := range candidates {
		fields := strings.Fields(value)
		if len(fields) < 8 {
			continue
		}
		switch fields[7] {
		case "host":
			result.Host++
		case "srflx":
			result.Srflx++
			if len(fields) > 5 {
				fmt.Sscanf(fields[5], "%d", &result.SrflxPort)
			}
		case "prflx":
			result.Prflx++
		case "relay":
			result.Relay++
		}
	}
	return result
}

func candidateAddressAllowed(encoded string, expected []net.IP) bool {
	candidate, err := ice.UnmarshalCandidate(encoded)
	if err != nil {
		return false
	}
	address := net.ParseIP(candidate.Address())
	for _, allowed := range expected {
		if allowed != nil && address.Equal(allowed) {
			return true
		}
	}
	return false
}

func roleName(role iceconnectivity.Role) string {
	if role == iceconnectivity.RoleControlling {
		return "controlling"
	}
	return "controlled"
}

func labICEFailure(err error) string {
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return "deadline"
	case errors.Is(err, iceconnectivity.ErrCandidatesLimit):
		return "candidate_limit"
	case strings.Contains(strings.ToLower(err.Error()), "candidate"):
		return "candidate"
	default:
		return "ice_check"
	}
}

func writeLabICEJSON(path string, value any) error {
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	_, writeErr := file.Write(data)
	closeErr := file.Close()
	if writeErr != nil {
		return writeErr
	}
	return closeErr
}

func writeLabICEResult(t *testing.T, directory, side string, result labICEResult) {
	t.Helper()
	if err := writeLabICEJSON(filepath.Join(directory, "result-"+side+".json"), result); err != nil {
		t.Fatal("write sanitized test-only ICE result")
	}
}

func waitLabICEJSON(ctx context.Context, path string, target any) error {
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		data, err := os.ReadFile(path)
		if err == nil {
			return json.Unmarshal(data, target)
		}
		if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}
