#!/usr/bin/env python3
"""Dependency-free tests for the sanitized research harness helpers."""

import importlib.util
import base64
import json
import os
import gzip
import subprocess
import tempfile
import unittest
from datetime import timedelta
from unittest import mock
from pathlib import Path
from types import SimpleNamespace

MODULE_PATH = Path(__file__).with_name("research_harness.py")
SPEC = importlib.util.spec_from_file_location("prnl_research_harness", MODULE_PATH)
assert SPEC and SPEC.loader
harness = importlib.util.module_from_spec(SPEC)
SPEC.loader.exec_module(harness)


class HarnessHelpersTest(unittest.TestCase):
    def test_private_autonat_mode_rejects_non_wss_or_non_directional_fixture(self):
        args = SimpleNamespace(invite_protocol="v7", require_private_autonat=True,
                               predictive_method="none", predictive_side="both", predictive_seed=0,
                               core_mode="lab", three_core_relay=True, wss_relay=False,
                               direction="b-to-a", nat_inspector_record=True)
        with self.assertRaisesRegex(harness.HarnessError, "recorded v7 B-to-A WSS"):
            harness.local_v4_suite(args)

    def test_private_autonat_gate_requires_fresh_v1_private_state(self):
        now = harness.datetime.now(harness.timezone.utc)
        valid = {"Reachability": "private", "ReachabilitySource": "autonat-v1",
                 "ReachabilityChecked": now.isoformat()}
        self.assertTrue(harness.private_autonat_observation(valid, now=now)["confirmed_private"])
        for state in (
                {**valid, "ReachabilitySource": "none"},
                {**valid, "ReachabilitySource": "stale"},
                {**valid, "Reachability": "unknown"},
                {**valid, "Reachability": "public"},
                {**valid, "ReachabilityChecked": (now - timedelta(minutes=31)).isoformat()},
                {**valid, "ReachabilityChecked": "not-a-timestamp"},):
            self.assertFalse(harness.private_autonat_observation(state, now=now)["confirmed_private"])

    def test_wait_private_relay_prerequisites_observes_direct_control_state(self):
        now = harness.datetime.now(harness.timezone.utc)

        def status(reachability, reservations=0):
            return {"Reachability": reachability,
                    "ReachabilitySource": "autonat-v1" if reachability == "private" else "none",
                    "ReachabilityChecked": now.isoformat() if reachability == "private" else "",
                    "KnownPeers": [{"PeerID": "peer-secret-example", "Connected": True,
                                    "ActiveConnections": [{"ConnectionType": "Direct",
                                                           "Transport": "wss"}]}],
                    "PeerRecords": [{"peer_id": "peer-secret-example", "roles": ["relay"]}],
                    "Relay": {"UsedRelays": ["reserved"] if reservations else []}}

        class FakeHarness:
            def __init__(self):
                self.snapshots = [status("private")]

            def cli(self, _profile, _args, **_kwargs):
                return {"data": self.snapshots.pop(0)}

        h = FakeHarness()
        with mock.patch.object(harness.time, "sleep", return_value=None):
            snapshot, evidence = harness.wait_private_relay_prerequisites(
                h, "participant-b", "peer-secret-example", status("unknown"), timeout=1)
        self.assertIsNotNone(snapshot)
        self.assertEqual(evidence["status"], "PASS")
        self.assertEqual(evidence["reachability_state"], "private")
        self.assertEqual(evidence["reachability_source"], "autonat-v1")
        self.assertEqual(evidence["helper_path"], "direct")
        self.assertTrue(evidence["authenticated_control_relay_role"])
        self.assertEqual(evidence["reservation_count_at_private_observation"], 0)
        self.assertEqual(evidence["reservation_order"], "no-reservation-observed-yet")
        self.assertNotIn("peer-secret-example", repr(evidence))

    def test_nat_recording_summary_preserves_allowlisted_strategy_skip_reasons(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            config = root / "config"
            config.mkdir()
            helper = harness.ResearchHarness.__new__(harness.ResearchHarness)
            helper.nat_recording_profiles = {"task-profile"}
            helper.config_root = config
            helper.executable = Path("/bin/true")
            helper.env = {}

            def cli(_profile, args, **_kwargs):
                if args[:2] == ["nat", "export"]:
                    Path(args[2]).write_bytes(b"bounded-test-bundle")
                    return {"data": {"event_count": 3}}
                return {"data": {"event_count": 2, "dropped_events": 0}}

            helper.cli = mock.Mock(side_effect=cli)
            analysis = {"schema_version": 1, "event_count": 3, "session_count": 1,
                        "strategies": [{"name": "coordination", "skipped_events": 1,
                                        "skip_reasons": {"missing-candidate": 1,
                                                         "203.0.113.9:40000": 9}}],
                        "capabilities": [{"name": "relay-v2", "local_profile_snapshots": 2,
                                          "local_available_snapshots": 1,
                                          "remote_profile_snapshots": 2,
                                          "remote_available_snapshots": 1,
                                          "attempts": 1, "authenticated_paths": 1,
                                          "local_availability": "secret-address"},
                                         {"name": "quic", "local_profile_snapshots": 99}]}
            completed = subprocess.CompletedProcess([], 0, json.dumps(analysis).encode(), b"")
            with mock.patch.object(harness.subprocess, "run", return_value=completed):
                summary = helper.stop_and_summarize_nat_recording("task-profile", 1.0)

        coordination = next(item for item in summary["strategies"] if item["name"] == "coordination")
        self.assertEqual(coordination["skip_reasons"], {"missing-candidate": 1})
        self.assertNotIn("203.0.113.9", repr(summary))
        relay = summary["relay_capabilities"]
        self.assertEqual(len(relay), 1)
        self.assertEqual((relay[0]["local_profile_snapshots"], relay[0]["local_available_snapshots"],
                          relay[0]["remote_profile_snapshots"], relay[0]["remote_available_snapshots"],
                          relay[0]["attempts"], relay[0]["authenticated_paths"]), (2, 1, 2, 1, 1, 1))
        self.assertNotIn("secret-address", repr(summary))

    def test_external_stun_summary_exports_only_bounded_counts(self):
        helper = harness.ResearchHarness.__new__(harness.ResearchHarness)
        helper.cli = mock.Mock(return_value={"data": {"external": {
            "Requests": 8, "LastResult": "observed-unverified", "InFlight": False,
            "Observations": [{"Provider": "private-provider", "Endpoint": "secret-endpoint"}],
        }}})
        summary = helper.external_stun_summary("task-profile")
        self.assertEqual(summary["request_count"], 8)
        self.assertEqual(summary["fresh_observation_count"], 1)
        self.assertEqual(summary["last_result"], "observed-unverified")
        self.assertNotIn("private-provider", repr(summary))
        self.assertNotIn("secret-endpoint", repr(summary))

    def test_predictor_input_summary_counts_current_samples_without_endpoints(self):
        helper = harness.ResearchHarness.__new__(harness.ResearchHarness)
        helper.cli = mock.Mock(return_value={"data": {"ipv4": {"mapping": [{
            "transport": "udp", "recent_samples": [
                {"source": "external-stun", "current": True, "socket_id": "private-socket",
                 "socket_generation": 4, "local_port": 50000, "destination": "8.8.8.10:3478",
                 "mapped_endpoint": "8.8.8.21:40000"},
                {"source": "external-stun", "current": True, "socket_id": "private-socket",
                 "socket_generation": 4, "local_port": 50000, "destination": "8.8.8.11:3478",
                 "mapped_endpoint": "8.8.8.21:40001"},
                {"source": "external-stun", "current": False, "socket_id": "private-socket",
                 "socket_generation": 4, "local_port": 50000, "destination": "8.8.8.12:3478",
                 "mapped_endpoint": "8.8.8.21:40002"},
            ]}]}}})
        summary = helper.nat_prediction_observation_summary("task-profile")
        self.assertEqual(summary["current_external_stun_samples"], 2)
        self.assertEqual(summary["max_same_socket_sample_count"], 2)
        self.assertEqual(summary["distinct_destination_address_count"], 2)
        self.assertEqual(summary["distinct_mapped_address_count"], 1)
        self.assertEqual(summary["distinct_mapped_endpoint_count"], 2)
        self.assertNotIn("private-socket", repr(summary))
        self.assertNotIn("8.8.8", repr(summary))

    def test_multi_address_stun_observer_needs_no_manual_preinvite_probe(self):
        helper = harness.ResearchHarness.__new__(harness.ResearchHarness)
        helper.core_mode = "lab"
        helper.lab_namespace_map = {
            "v7-multi": {"observer_ip": "8.8.8.10",
                         "observer_ips": [f"8.8.8.{value}" for value in range(10, 18)]},
            "v7-single": {"observer_ip": "8.8.8.10"},
            "none": {"listen_ip": "10.64.11.2"},
        }
        self.assertEqual(helper.expected_external_stun_mode("v7-multi"), "auto")
        self.assertFalse(helper.needs_pre_invite_observer_probe("v7-multi"))
        self.assertTrue(helper.needs_pre_invite_observer_probe("v7-single"))
        self.assertIsNone(helper.lab_observer("none"))

    def test_v7_connectivity_polling_respects_local_ipc_rate_budget(self):
        fake_harness = SimpleNamespace(cli=mock.Mock(return_value={"data": {}}))
        clock = mock.patch.object(harness.time, "monotonic", side_effect=(0.0, 0.0, 0.1))
        session = mock.patch.object(harness, "v4_session", return_value={"state": "connecting"})
        sleeper = mock.patch.object(harness.time, "sleep")
        with clock, session, sleeper as sleep:
            with self.assertRaises(harness.HarnessError):
                harness.wait_v4_connectivity(fake_harness, "a", "b", "aid", "bid", "a", "sid",
                                              "expected", timeout=0.05, protocol_version=7)
        sleep.assert_called_once_with(4.0)

    def test_warm_recovery_polling_respects_local_ipc_rate_budget(self):
        target_a, target_b = "peer-a", "peer-b"

        def peer_evidence(target):
            return {
                "peer_id": target,
                "authenticated_connection": True,
                "connection_type": "direct",
                "outcome": "authenticated-connection-success",
            }

        def cli(profile, args, timeout=30.0, **kwargs):
            if args == ["status"]:
                return {"data": {"network": {"generation": 1}}}
            if args == ["nat-profile"]:
                target = target_b if profile == "a" else target_a
                return {"data": {"peer_connectivity": [peer_evidence(target)]}}
            return {"data": {}}

        fake_harness = SimpleNamespace(
            cli=mock.Mock(side_effect=cli),
            lab_namespace_action=mock.Mock(return_value={"status": "PASS"}),
            emit=mock.Mock(),
            processes={"a": SimpleNamespace(poll=lambda: None),
                       "b": SimpleNamespace(poll=lambda: None)},
        )
        clock_value = [0.0]

        def monotonic():
            value = clock_value[0]
            clock_value[0] += 0.25
            return value

        connected = mock.patch.object(harness, "is_connected", side_effect=[True, True] + [False] * 64)
        clock = mock.patch.object(harness.time, "monotonic", side_effect=monotonic)
        sleeper = mock.patch.object(harness.time, "sleep")
        with connected, clock, sleeper as sleep:
            with self.assertRaises(harness.HarnessError) as raised:
                harness.run_warm_state_recovery(
                    fake_harness, "a", "b", target_a, target_b,
                    {"proof_state": "completed"}, timeout=2.0)
        self.assertEqual(raised.exception.code, "warm_recovery_timeout")
        self.assertGreater(len(sleep.call_args_list), 0)
        self.assertTrue(all(call.args == (harness.V7_IPC_POLL_INTERVAL_SECONDS,)
                            for call in sleep.call_args_list))
        # One status request is made per Core per poll. Keep sustained polling
        # well below the local IPC endpoint's 120 requests/minute cap.
        self.assertLessEqual(60 / harness.V7_IPC_POLL_INTERVAL_SECONDS, 30)

    def test_candidate_deadline_is_reduced_to_bounded_seconds_without_retaining_timestamp(self):
        now = harness.datetime(2026, 12, 15, 12, 0, tzinfo=harness.timezone.utc)
        cases = (
            ("2026-12-15T12:00:30Z", 30),
            ("2026-12-15T11:59:30+00:00", -30),
            ("2026-12-15T14:00:00Z", 5400),
            ("2026-12-15T09:00:00Z", -5400),
            ("2026-12-15T12:00:00", None),
            ("not-a-timestamp", None),
            ("x" * 65, None),
            (None, None),
        )
        for value, expected in cases:
            with self.subTest(value=value):
                self.assertEqual(
                    harness.bounded_deadline_remaining_seconds(value, now=now), expected)
        self.assertNotIn("2026-12-15", repr([
            harness.bounded_deadline_remaining_seconds(value, now=now)
            for value, _ in cases
        ]))

    def test_session_status_raw_local_proof_states_match_cli_completion(self):
        for proof_state in ("completed", "response verified locally",
                            "response sent · peer receipt unknown"):
            with self.subTest(proof_state=proof_state):
                self.assertTrue(harness.interactive_proof_locally_complete(proof_state))
        for proof_state in ("pending", "request sent · awaiting signed response",
                            "response prepared for write", "response write failed", "unknown", None):
            with self.subTest(proof_state=proof_state):
                self.assertFalse(harness.interactive_proof_locally_complete(proof_state))

    def test_invite_creation_without_eligible_public_candidate_is_not_a_network_failure(self):
        self.assertEqual(
            harness.classify_error(
                "invite_v7_create_failed",
                "no eligible public candidate: no fresh public observation is available"),
            "candidate-unavailable")

    def test_local_cli_connect_token_uses_bounded_stdin_not_argv(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            instance = harness.ResearchHarness(root / "pornaul", root / "config", root / "results.jsonl")
            completed = SimpleNamespace(returncode=0, stdout=b'{"ok":true,"data":{}}', stderr=b"")
            token = "prnlconnect://session/v7/candidate-revision/opaque"
            with mock.patch.object(harness.subprocess, "run", return_value=completed) as run:
                instance.cli("profile", ["connect", "--input", "-"], token_input=token)
            command = run.call_args.args[0]
            kwargs = run.call_args.kwargs
            self.assertNotIn(token, command)
            self.assertEqual(kwargs["input"], token.encode("ascii"))
            self.assertNotIn("stdin", kwargs)

    def test_local_cli_rejects_unbounded_or_wrong_command_token_stdin(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            instance = harness.ResearchHarness(root / "pornaul", root / "config", root / "results.jsonl")
            for args, token in ((["status"], "token"),
                                (["connect", "--input", "-"], "bad\ntoken"),
                                (["connect", "--input", "-"], "x" * (harness.MAX_V7_MESSAGE_BYTES + 1))):
                with self.subTest(args=args, token_length=len(token)):
                    with self.assertRaises(harness.HarnessError) as raised:
                        instance.cli("profile", args, token_input=token)
                    self.assertEqual(raised.exception.code, "cli_token_input_invalid")

    def test_delayed_v7_refresh_transfers_signed_revision_through_production_connect(self):
        def response(token=None, *, state="waiting for candidate revision", sequence=1,
                     transport="", proof="pending", checks_running=False, attempts=0):
            data = {"session": {"id": "session-1", "state": state,
                                "candidate_sequence": sequence, "transport": transport,
                                "checks_running": checks_running, "attempts": attempts}}
            if token is not None:
                data["token"] = token
            data["proof_state"] = proof
            return {"ok": True, "data": data}

        class FakeHarness:
            def __init__(self):
                self.responses = [response(state="bounded connectivity checks", checks_running=True)]
                self.calls = []
                self.events = []

            def cli(self, profile, args, timeout=30, allow_error=False, *, token_input=None):
                self.calls.append((profile, args, timeout, token_input))
                return self.responses.pop(0)

            def emit(self, *args, **kwargs):
                self.events.append((args, kwargs))

        fake = FakeHarness()
        result = harness.exchange_delayed_v7_refresh(
            fake, "initiator-profile", "responder-profile", response("signed-revision"),
            "session-1", "L5-DELAYED", 0.0)
        self.assertEqual(result["status"], "PASS")
        self.assertEqual(result["out_of_band_followup_transfers"], 1)
        self.assertEqual([call[0] for call in fake.calls], [
            "responder-profile",
        ])
        self.assertTrue(all(call[1] == ["connect", "--input", "-"] for call in fake.calls))
        self.assertEqual([call[3] for call in fake.calls], ["signed-revision"])
        encoded_events = json.dumps(fake.events)
        self.assertNotIn("signed-revision", encoded_events)
        self.assertTrue(result["production_parser_and_signature_checks"])
        self.assertFalse(result["readiness_message_required_by_current_lifecycle"])

    def test_delayed_v7_revision_must_be_installed_by_production_core(self):
        def response(token=None, *, sequence=0):
            data = {"session": {"id": "session-1", "state": "bounded connectivity checks",
                                "candidate_sequence": sequence}}
            if token is not None:
                data["token"] = token
            return {"ok": True, "data": data}

        class FakeHarness:
            def cli(self, *args, **kwargs):
                return response(sequence=0)

            def emit(self, *args, **kwargs):
                self.fail("uninstalled candidate revision must not be recorded as a pass")

        with self.assertRaises(harness.HarnessError) as raised:
            harness.exchange_delayed_v7_refresh(
                FakeHarness(), "initiator", "responder", response("signed-revision"),
                "session-1", "L5-DELAYED", 0.0)
        self.assertEqual(raised.exception.code, "v7_revision_not_installed")

    def test_one_sided_pcp_gateway_readiness_does_not_require_public_peer_gateway(self):
        self.assertEqual(harness._pcp_gateway_participant_sides("supported", "a"), frozenset({"a"}))
        self.assertEqual(harness._pcp_gateway_participant_sides("unsupported", "b"), frozenset({"b"}))
        self.assertEqual(harness._pcp_gateway_participant_sides("supported", "both"),
                         frozenset({"a", "b"}))
        with self.assertRaises(harness.HarnessError):
            harness._pcp_gateway_participant_sides("disabled", "a")

    def test_v4_coordinator_reservations_are_required_only_for_relay_path(self):
        self.assertTrue(harness._v4_relay_reservations_required(True, False))
        self.assertFalse(harness._v4_relay_reservations_required(True, True))
        self.assertFalse(harness._v4_relay_reservations_required(False, False))

    def test_fixed_quic_control_validation_does_not_require_optional_tcp_only_field(self):
        args = SimpleNamespace(core_mode="lab", three_core_relay=False, wss_relay=False)
        self.assertFalse(harness.fixed_quic_control_requires_lab(args))
        args.wss_relay = True
        self.assertTrue(harness.fixed_quic_control_requires_lab(args))

    def test_lab_namespace_map_allows_six_bounded_profiles_and_rejects_more(self):
        with tempfile.TemporaryDirectory() as directory:
            path = Path(directory) / "namespace-map.json"
            def write_count(count):
                value = {f"profile-{index}": {"pid": os.getpid(), "listen_ip": "10.64.1.2"}
                         for index in range(count)}
                path.write_text(json.dumps(value), encoding="ascii")
                path.chmod(0o600)
            with mock.patch.dict(os.environ, {"PRNL_LAB_NAMESPACE_MAP": str(path)}):
                write_count(6)
                self.assertEqual(len(harness.load_lab_namespace_map(os.environ)), 6)
                write_count(7)
                with self.assertRaises(harness.HarnessError) as caught:
                    harness.load_lab_namespace_map(os.environ)
                self.assertEqual(caught.exception.code, "lab_namespace_map_invalid")

    def test_active_paths_preserves_all_current_transports(self):
        snapshot = {"knownpeers": [{
            "peerid": "expected-peer", "activeconnections": [
                {"connectiontype": "Direct", "transport": "QUIC", "direction": "outbound"},
                {"connectiontype": "Direct", "transport": "TCP", "direction": "inbound"},
            ],
        }]}
        paths = harness.active_paths(snapshot, "expected-peer")
        self.assertEqual([item["transport"] for item in paths], ["QUIC", "TCP"])
        self.assertEqual(harness.active_path(snapshot, "expected-peer"), paths[0])
        self.assertEqual(harness.active_paths(snapshot, "other-peer"), [])

    def test_interactive_session_diagnostics_are_bounded_and_allowlisted(self):
        value = harness.interactive_session_diagnostics({
            "attempts": 3,
            "candidate_count": 5,
            "ice_candidate_count": 8,
            "ice_nominated": True,
            "ice_quic_path_matched": True,
            "ice_elapsed_ms": 910,
            "ice_pair_stats_available": True,
            "ice_pair_counters_available": False,
            "ice_pair_state": "succeeded",
            "ice_selected_candidate_origin": "predicted",
            "ice_selected_prediction_model": "evm",
            "connectivity_strategy_trace": (
                "interactive-ice|connected|800;interactive-relay|failed|10;evil|connected|1"
            ),
            "last_error": "198.51.100.7:43434 private-secret",
        })
        self.assertEqual(value["attempt_count"], 3)
        self.assertEqual(value["ice_selected_prediction_model"], "evm")
        self.assertEqual(value["ice_pair_counters"], "NOT_AVAILABLE")
        self.assertEqual([item["name"] for item in value["strategy_observations"]],
                         ["interactive-ice", "interactive-relay"])
        self.assertNotIn("last_error", value)
        self.assertFalse(value["endpoint_data_retained"])
        combined = harness.interactive_session_diagnostics({"ice_selected_prediction_model": "combined_portfolio"})
        self.assertEqual(combined["ice_selected_prediction_model"], "combined")

    def test_result_summary_retains_per_session_attempts_and_prediction_labels(self):
        records = [
            {"stage": "local-v6", "status": "PASS", "config_root_removed_after_run": True},
            {"stage": "scenario.authentication", "status": "PASS", "proof_complete": True,
             "path_a": {"connection_type": "Direct", "transport": "QUIC"},
             "path_b": {"connection_type": "Direct", "transport": "QUIC"},
             "core_session_diagnostics": {
                 "initiator": {"attempt_count": 2, "strategy_observations": [
                     {"name": "interactive-ice", "outcome": "connected", "elapsed_ms": 810}]},
                 "responder": {"attempt_count": 1, "strategy_observations": []}},
             "prediction_models_emitted": {"invite": ["n_plus_1"], "accept": []}},
            {"stage": "scenario.chat", "status": "PASS", "bidirectional": True, "acknowledged": True},
            {"stage": "cleanup.scenario", "status": "PASS"},
        ]
        summary = __import__("lab.cli", fromlist=["_summarize"])._summarize(records)
        self.assertEqual(summary["status"], "PASS")
        self.assertEqual([item["attempt_count"] for item in summary["attempt_count"]], [2, 1])
        self.assertEqual(summary["predictor_candidate_emission"][0]["models"], ["n_plus_1"])
        self.assertEqual(summary["core_session_diagnostics"][0]["strategy_observations"][0]["name"],
                         "interactive-ice")

    def test_compact_v7_candidate_summary_is_unknown_without_wire_parser(self):
        summary = harness.candidate_summary_for_protocol(Path("/does/not/exist"), "v7")
        self.assertIsNone(summary["candidate_count"])
        self.assertIsNone(summary["candidate_sources"])
        self.assertIsNone(harness.bounded_prediction_models(summary))
        self.assertEqual(harness.bounded_prediction_models({"prediction_models": ["n_plus_1"]}),
                         ["n_plus_1"])

    def test_research_harness_file_entrypoint_imports_lab_models(self):
        completed = subprocess.run(["python3", "-B", str(MODULE_PATH), "local-v3", "--help"],
                                   stdin=subprocess.DEVNULL, stdout=subprocess.PIPE,
                                   stderr=subprocess.PIPE, check=False, timeout=10)
        self.assertEqual(completed.returncode, 0, completed.stderr.decode("utf-8", errors="replace"))
        self.assertIn(b"lab-fixed-quic-listener-side", completed.stdout)

    class FakeClock:
        def __init__(self):
            self.now = 0.0

        def monotonic(self):
            return self.now

        def sleep(self, seconds):
            self.now += seconds

    @staticmethod
    def readiness_output(snapshot, *, cli_ok=True, code=0):
        response = {"ok": cli_ok, "data": snapshot}
        if not cli_ok:
            response["code"] = "ipc_not_ready"
            response["error"] = "profile status is not ready"
        return (b"PRNL_PROCESS_ALIVE\n" + json.dumps(response).encode("utf-8")
                + f"\nPRNL_CLI_EXIT_CODE={code}\n".encode("ascii"))

    def test_remote_binary_defaults_to_local_and_accepts_platform_specific_override(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            local_binary = root / "pornaul.exe"
            remote_binary = root / "pornaul-linux"
            local_binary.write_bytes(b"windows")
            remote_binary.write_bytes(b"linux")

            self.assertEqual(harness.resolve_remote_binary(local_binary, None), local_binary.resolve())
            self.assertEqual(harness.resolve_remote_binary(local_binary, remote_binary), remote_binary.resolve())

    def test_local_platform_label_is_not_misreported(self):
        self.assertEqual(harness.local_platform_label(), "Windows" if os.name == "nt" else "Arch")

    def test_lab_external_stun_guard_allows_standard_binary_only_for_isolated_observer(self):
        observer = {"observer_ip": "8.8.8.9", "expected_mapped_ip": "8.8.8.8"}
        harness.validate_lab_operation("local", "pornaul", ["stun", "external"], None)
        harness.validate_lab_operation("lab", "pornaul-lab", ["stun", "external"], observer)
        harness.validate_lab_operation("lab", "pornaul", ["stun", "external"], observer)
        with self.assertRaises(harness.HarnessError):
            harness.validate_lab_operation("lab", "pornaul-lab", ["stun", "external"], None)
        with self.assertRaises(harness.HarnessError):
            harness.validate_lab_operation("lab", "pornaul-lab", ["stun", "external", "arbitrary"], observer)
        with self.assertRaises(harness.HarnessError):
            harness.validate_lab_operation("lab", "pornaul-lab", ["stun", "arbitrary"], observer)

    def test_safe_cli_operation_omits_invite_and_peer_identifiers(self):
        self.assertEqual(harness.safe_cli_operation(["invite", "accept", "v3", "private-session-id"]),
                         "invite.accept")
        self.assertEqual(harness.safe_cli_operation(["ping", "private-peer-id"]), "ping")

    def test_lab_namespace_map_accepts_ix_and_private_listener_addresses_only(self):
        with tempfile.TemporaryDirectory() as directory:
            path = Path(directory) / "namespaces.json"
            path.write_text(json.dumps({
                "public": {"pid": os.getpid(), "listen_ip": "8.8.8.8",
                           "observer_ip": "8.8.8.9", "expected_mapped_ip": "8.8.8.8"},
                "nat": {"pid": os.getpid(), "listen_ip": "10.64.11.2",
                        "observer_ip": "8.8.8.8", "expected_mapped_ip": "8.8.8.21"},
            }), encoding="ascii")
            path.chmod(0o600)
            mapping = harness.load_lab_namespace_map({"PRNL_LAB_NAMESPACE_MAP": str(path)})
            self.assertEqual(mapping["public"]["observer_ip"], "8.8.8.9")
            self.assertEqual(mapping["nat"]["listen_ip"], "10.64.11.2")
            value = json.loads(path.read_text(encoding="ascii"))
            value["public"]["observer_ip"] = "1.1.1.1"
            path.write_text(json.dumps(value), encoding="ascii")
            with self.assertRaises(harness.HarnessError):
                harness.load_lab_namespace_map({"PRNL_LAB_NAMESPACE_MAP": str(path)})

    def test_stable_mapping_controller_is_scoped_and_uses_task_nat_namespace(self):
        with tempfile.TemporaryDirectory() as directory:
            path = Path(directory) / "namespaces.json"
            path.write_text(json.dumps({
                "nat": {"pid": os.getpid(), "listen_ip": "10.64.11.2",
                        "observer_ip": "8.8.8.22", "expected_mapped_ip": "8.8.8.21",
                        "nat_control_pid": os.getpid(), "nat_inside_ip": "10.64.11.2",
                        "nat_public_ip": "8.8.8.21"},
            }), encoding="ascii")
            path.chmod(0o600)
            item = harness.load_lab_namespace_map({"PRNL_LAB_NAMESPACE_MAP": str(path)})["nat"]
        instance = harness.ResearchHarness.__new__(harness.ResearchHarness)
        instance.core_mode = "lab"
        instance.env = {"PRNL_LAB_REQUIRE_SOURCE_PORT_PRESERVATION": "1"}
        instance.lab_namespace_map = {"nat": item}
        table = ("table ip prnl_lab_ice_stable { chain postrouting { "
                 'oifname "wan0" ip saddr 10.64.11.2 ip protocol udp udp sport 51023 counter packets 0 bytes 0 '
                 'snat to 8.8.8.21:51023 } }')
        filtering = ('chain forward { policy drop; ct state established,related accept; '
                     'iifname "lan0" oifname "wan0" accept; }')
        responses = [
            subprocess.CompletedProcess([], 0, b"", b""),
            subprocess.CompletedProcess([], 0, table.encode("ascii"), b""),
            subprocess.CompletedProcess([], 0, filtering.encode("ascii"), b""),
        ]
        with mock.patch.object(harness.subprocess, "run", side_effect=responses) as run:
            result = instance.lab_namespace_action("nat", "preserve-observed-udp-mapping", 51023)
        self.assertEqual(result["status"], "PASS")
        self.assertTrue(result["egress_only"])
        rule = run.call_args_list[0].kwargs["input"].decode("ascii")
        self.assertIn('oifname "wan0"', rule)
        self.assertIn("ip saddr 10.64.11.2", rule)
        self.assertIn("udp sport 51023", rule)
        self.assertIn("snat to 8.8.8.21:51023", rule)
        self.assertNotIn("dport", rule)
        self.assertNotIn("dnat", rule)

    def test_stable_mapping_controller_rejects_unbounded_port_or_non_lab_mode(self):
        instance = harness.ResearchHarness.__new__(harness.ResearchHarness)
        instance.core_mode = "lab"
        instance.env = {"PRNL_LAB_REQUIRE_SOURCE_PORT_PRESERVATION": "1"}
        instance.lab_namespace_map = {"nat": {"nat_control_pid": os.getpid()}}
        with mock.patch.object(harness.subprocess, "run") as run:
            with self.assertRaises(harness.HarnessError):
                instance.lab_namespace_action("nat", "preserve-observed-udp-mapping", 0)
            instance.core_mode = "local"
            with self.assertRaises(harness.HarnessError):
                instance.lab_namespace_action("nat", "preserve-observed-udp-mapping", 51023)
            run.assert_not_called()

    def test_peer_flow_meter_is_counter_only_and_bound_to_two_lab_candidates(self):
        instance = harness.ResearchHarness.__new__(harness.ResearchHarness)
        instance.core_mode = "lab"
        instance.env = {"PRNL_LAB_REQUIRE_SOURCE_PORT_PRESERVATION": "1"}
        instance.lab_namespace_map = {
            "peer-a": {"nat_control_pid": os.getpid(), "nat_inside_ip": "10.64.11.2",
                        "listen_ip": "10.64.11.2", "nat_public_ip": "8.8.8.21",
                        "expected_mapped_ip": "8.8.8.21"},
            "peer-b": {"nat_control_pid": os.getpid() + 1, "nat_inside_ip": "10.64.12.2",
                        "listen_ip": "10.64.12.2", "nat_public_ip": "8.8.8.22",
                        "expected_mapped_ip": "8.8.8.22"},
        }
        responses = [
            subprocess.CompletedProcess([], 0,
                b'iifname "lan0" oifname "wan0" accept handle 5', b""),
            subprocess.CompletedProcess([], 0,
                b'ip saddr 10.64.11.2 udp sport 41101 snat to 8.8.8.21:41101 persistent handle 7', b""),
            subprocess.CompletedProcess([], 0, b"", b""),
            subprocess.CompletedProcess([], 0, b"", b""),
            subprocess.CompletedProcess([], 0, b'comment "prnl-v5-peer-forward-observer"', b""),
            subprocess.CompletedProcess([], 0, b'comment "prnl-v5-peer-postrouting-observer"', b""),
        ]
        with mock.patch.object(harness.Path, "exists", return_value=True), \
                mock.patch.object(harness.subprocess, "run", side_effect=responses) as run:
            result = instance.lab_namespace_action(
                "peer-a", "meter-observed-peer-flow", 41101,
                peer_profile="peer-b", peer_candidate_port=41102)
        self.assertEqual(result["status"], "PASS")
        self.assertTrue(result["forward_counter_only"])
        self.assertTrue(result["pre_snat_counter_only"])
        inserted = [call.args[0] for call in run.call_args_list if "insert" in call.args[0]]
        self.assertEqual(len(inserted), 2)
        self.assertIn("prnl-v5-peer-forward-observer", inserted[0])
        self.assertIn("prnl-v5-peer-postrouting-observer", inserted[1])
        self.assertNotIn("accept", inserted[0])
        self.assertNotIn("drop", inserted[0])
        self.assertNotIn("snat", inserted[1])
        self.assertNotIn("8.8.8.", repr(result))

    def test_v5_mapping_is_installed_only_after_both_ice_workers_reach_barrier(self):
        class MappingHarness:
            core_mode = "lab"
            _lab_observed_candidate_ports = {"participant-a": 41101, "participant-b": 41102}

            def __init__(self):
                self.applied = []
                self.events = []

            def lab_namespace_action(self, profile, action, port, **kwargs):
                self.applied.append((profile, action, port, kwargs))
                return {"status": "PASS"}

            def emit(self, *args, **kwargs):
                self.events.append((args, kwargs))

        instance = MappingHarness()
        with mock.patch.dict(os.environ, {
            "PRNL_LAB_V5_DEFER_STABLE_MAPPING": "1",
            "PRNL_LAB_REQUIRE_SOURCE_PORT_PRESERVATION": "1",
        }):
            installed = harness.install_v5_stable_mapping_after_gather(
                instance, ("participant-a", "participant-b"), 1.0,
                "local-v5.v5.mapping-after-gather")
        self.assertTrue(installed)
        self.assertEqual(instance.applied, [
            ("participant-a", "preserve-observed-udp-mapping", 41101, {}),
            ("participant-b", "preserve-observed-udp-mapping", 41102, {}),
            ("participant-a", "meter-observed-peer-flow", 41101,
             {"peer_profile": "participant-b", "peer_candidate_port": 41102}),
            ("participant-b", "meter-observed-peer-flow", 41102,
             {"peer_profile": "participant-a", "peer_candidate_port": 41101}),
        ])
        self.assertEqual(instance.events[0][0][1], "PASS")
        self.assertTrue(instance.events[0][1]["rules_installed_before_connectivity_checks"])

    def test_v5_deferred_mapping_rejects_missing_side_observation(self):
        class MappingHarness:
            core_mode = "lab"
            _lab_observed_candidate_ports = {"participant-a": 41101}

            def lab_namespace_action(self, *_args):
                raise AssertionError("mapping must not install when a candidate is absent")

            def emit(self, *_args, **_kwargs):
                raise AssertionError("mapping must not be reported as installed")

        with mock.patch.dict(os.environ, {
            "PRNL_LAB_V5_DEFER_STABLE_MAPPING": "1",
            "PRNL_LAB_REQUIRE_SOURCE_PORT_PRESERVATION": "1",
        }):
            with self.assertRaises(harness.HarnessError) as caught:
                harness.install_v5_stable_mapping_after_gather(
                    MappingHarness(), ("participant-a", "participant-b"), 1.0,
                    "local-v5.v5.mapping-after-gather")
        self.assertEqual(caught.exception.code, "v5_stable_mapping_candidate_missing")

    def test_nft_udp_drop_counter_accepts_rendered_counters_and_rejects_other_rules(self):
        self.assertEqual(
            harness.nft_udp_drop_counter(
                b"meta l4proto udp counter packets 7 bytes 560 drop\n"
            ),
            (7, 560),
        )
        self.assertEqual(
            harness.nft_udp_drop_counter(
                b"meta l4proto udp counter packets 0 bytes 0 drop\n"
            ),
            (0, 0),
        )
        self.assertIsNone(harness.nft_udp_drop_counter(b"meta l4proto tcp counter packets 1 bytes 60 drop"))
        self.assertIsNone(harness.nft_udp_drop_counter(b"meta l4proto udp accept"))

    def test_peer_evidence_summary_is_target_scoped_and_redacts_endpoints(self):
        profile = {"peer_connectivity": [
            {"peer_id": "target", "authenticated_connection": True, "connection_type": "direct",
             "outcome": "authenticated-connection-success", "freshness": "network-generation-stale",
             "remote_endpoint": "/ip4/203.0.113.9/tcp/5432"},
            {"peer_id": "other", "authenticated_connection": True, "connection_type": "direct",
             "outcome": "authenticated-connection-success", "freshness": "fresh"},
        ]}
        summary = harness.peer_evidence_summary(profile, "target")
        self.assertEqual(summary["profile_evidence_count"], 2)
        self.assertEqual(summary["target_evidence_count"], 1)
        self.assertEqual(summary["authenticated_direct_freshness"], {"network-generation-stale": 1})
        self.assertNotIn("203.0.113.9", repr(summary))
        self.assertNotIn("'target'", repr(summary))

    def test_connection_direction_is_cross_checked_without_peer_or_address_output(self):
        snapshot = {"knownpeers": [{"peerid": "private-id", "activeconnections": [{
            "connectiontype": "Direct", "transport": "QUIC", "securityprotocol": "TLS",
            "direction": "outbound", "localaddress": "/ip4/10.0.0.2/udp/5000",
            "remoteaddress": "/ip4/8.8.8.22/udp/5001",
        }]}]}
        path = harness.active_path(snapshot, "private-id")
        self.assertEqual(path["connection_direction"], "outbound")
        self.assertNotIn("private-id", repr(path))
        self.assertNotIn("10.0.0.2", repr(path))
        self.assertEqual(harness.infer_connection_dialer(
            {"connection_direction": "outbound"}, {"connection_direction": "inbound"}), "A")
        self.assertEqual(harness.infer_connection_dialer(
            {"connection_direction": "inbound"}, {"connection_direction": "outbound"}), "B")
        self.assertEqual(harness.infer_connection_dialer(
            {"connection_direction": "unknown"}, {"connection_direction": "unknown"}), "unknown")

    def test_three_core_coordinator_bootstrap_uses_quic_and_redacts_reservations(self):
        peer = "test-peer-id"
        address = harness.bootstrap_quic_address(
            {"ListeningAddresses": ["/ip4/8.8.8.10/tcp/4001", "/ip4/8.8.8.10/udp/4002/quic-v1"]},
            peer,
        )
        self.assertEqual(address, f"/ip4/8.8.8.10/udp/4002/quic-v1/p2p/{peer}")
        self.assertEqual(harness.relay_reservation_count({"Relay": {"UsedRelays": ["private-relay-id"]}}), 1)

    def test_candidate_metadata_summary_returns_sources_without_addresses_or_peer_ids(self):
        private_address = "/ip4/8.8.8.21/udp/51000/quic-v1/p2p/12D3KooWprivate"
        private_coordinator = "12D3KooWcoordinatorprivate"
        payload = json.dumps({"state": {"candidates": [{
            "multiaddr": private_address, "source": "peer-assisted", "transport": "quic-v1", "family": "ipv4"
        }]}, "coordinators": [{"coordinator": private_coordinator,
                               "candidates": [{"multiaddr": private_address}]}]},
            separators=(",", ":")).encode("ascii")
        token = base64.urlsafe_b64encode(payload).decode("ascii").rstrip("=")
        with tempfile.TemporaryDirectory() as directory:
            path = Path(directory) / "invite"
            path.write_text("prnlconnect://session/v3/invite/" + token + "\n", encoding="ascii")
            summary = harness.token_candidate_summary(path)
        self.assertEqual(summary["candidate_sources"], {"peer-assisted": 1})
        self.assertEqual(summary["coordinator_count"], 1)
        self.assertNotIn(private_address, repr(summary))
        self.assertNotIn("12D3KooWprivate", repr(summary))
        self.assertNotIn(private_coordinator, repr(summary))

    def test_control_capability_gate_requires_the_expected_peer_record(self):
        snapshot = {"PeerRecords": [
            {"peer_id": "other-peer", "capabilities": ["connection-coordination-v2"]},
            {"peer_id": "expected-peer", "capabilities": ["connection-coordination-v2"]},
        ]}
        self.assertTrue(harness.has_control_capability(
            snapshot, "expected-peer", "connection-coordination-v2"))
        self.assertFalse(harness.has_control_capability(
            snapshot, "missing-peer", "connection-coordination-v2"))
        self.assertFalse(harness.has_control_capability(
            snapshot, "other-peer", "connection-coordination-v1"))

    def test_control_role_and_relay_service_summaries_are_sanitized(self):
        snapshot = {"PeerRecords": [
            {"peer_id": "other-peer", "roles": ["relay"]},
            {"peer_id": "expected-peer", "roles": ["relay"]},
        ], "Reachability": "private", "IPv4Reachability": "unknown", "IPv6Reachability": "public",
            "relay": {"ServiceStatus": "active · reservation verified", "Reservations": 3,
                      "Circuits": 2, "ForcedAddress": "/ip4/203.0.113.7/tcp/4001"}}
        self.assertTrue(harness.has_control_role(snapshot, "expected-peer", "relay"))
        self.assertFalse(harness.has_control_role(snapshot, "missing-peer", "relay"))
        self.assertEqual(harness.sanitized_reachability(snapshot),
                         {"global": "private", "ipv4": "unknown", "ipv6": "public"})
        relay = harness.sanitized_relay_service(snapshot)
        self.assertEqual(relay, {"service_status": "active · reservation verified",
                                 "served_reservations": 3, "active_circuits": 2})
        self.assertNotIn("203.0.113.7", repr(relay))

    def test_nat_relay_lifecycle_summary_keeps_allowlisted_counts_only(self):
        event = {"type": "relay-candidate-invite-signed", "session": "private-session",
                 "peer": "private-peer", "reason_code": "candidate-present", "outcome": "signed",
                 "attributes": {"actor": "local", "invite_role": "invite-creator",
                                "candidate_origin": "relay-reservation", "candidates": 2,
                                "relay_addresses_advertised": 3, "relay_reservations_confirmed": 1,
                                "relay_endpoints_policy_accepted": 1,
                                "address": "/ip4/203.0.113.99/tcp/4001",
                                "invite": "prnlconnect://private-token"}}
        summary = harness.sanitize_nat_relay_lifecycle_event(event)
        self.assertEqual(summary, {"type": "relay-candidate-invite-signed", "outcome": "signed",
                                   "reason": "candidate-present", "actor": "local",
                                   "invite_role": "invite-creator", "candidate_origin": "relay-reservation",
                                   "candidates": 2, "relay_addresses_advertised": 3,
                                   "relay_reservations_confirmed": 1,
                                   "relay_endpoints_policy_accepted": 1})
        self.assertNotIn("private-session", repr(summary))
        self.assertNotIn("private-peer", repr(summary))
        self.assertNotIn("203.0.113.99", repr(summary))
        self.assertNotIn("private-token", repr(summary))
        self.assertIsNone(harness.sanitize_nat_relay_lifecycle_event(
            {"type": "unreviewed-event", "outcome": "succeeded"}))

    def test_signed_v7_relay_candidate_count_uses_core_session_metadata(self):
        result = {"data": {"session": {"signed_invite_relay_candidate_count": 2}}}
        self.assertEqual(harness.signed_v7_relay_candidate_count(result), 2)
        self.assertIsNone(harness.signed_v7_relay_candidate_count(
            {"data": {"session": {}}}))
        for invalid in (True, -1, 17, "2", None):
            self.assertIsNone(harness.signed_v7_relay_candidate_count(
                {"data": {"session": {"signed_invite_relay_candidate_count": invalid}}}))

    def test_event_kind_summary_redacts_peer_and_invite_fields(self):
        secret_uri = "prnlconnect://session/v4/invite/private-token"
        class Stub:
            def cli(self, profile, args, timeout):
                self.asserted = (profile, args, timeout)
                return {"data": [{"kind": "interactive-v4-coordinator-grant-received",
                                  "peer_id": "private-peer-id", "interactive_session": {"last_error": secret_uri}}]}
        stub = Stub()
        kinds = harness.event_kinds(stub, "temporary-profile")
        self.assertEqual(kinds, {"interactive-v4-coordinator-grant-received"})
        self.assertNotIn("private-peer-id", repr(kinds))
        self.assertNotIn(secret_uri, repr(kinds))

    def test_v4_three_core_suite_explicitly_opts_in_coordinator_and_passes_entry(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            binary = root / "pornaul-lab"
            binary.write_bytes(b"task-owned test marker")
            results = root / "results.jsonl"
            harness_instance = mock.Mock()
            harness_instance.processes = {}
            harness_instance.logs = []
            harness_instance.wait_ready.return_value = {"PeerID": "temporary-coordinator"}
            harness_instance.stop_core.return_value = True
            args = SimpleNamespace(
                work_dir=str(root / "run"), binary=str(binary), results=str(results),
                core_mode="lab", core_launcher=None, run_id="test-run", commit="0" * 40,
                source_state="test", direction="a-to-b", connect_timeout=3.0,
                core_start_order="a-first", keep=True, three_core_relay=True,
                coordinator_direct_control=True,
            )
            with mock.patch.object(harness, "verify_lab_binary"), \
                 mock.patch.object(harness, "ResearchHarness", return_value=harness_instance), \
                 mock.patch.object(harness, "profile_state_summary", return_value={
                     "profile_directory_present": False, "identity_file_present": False,
                     "registry_file_valid": False,
                 }), \
                 mock.patch.object(harness, "verify_startup_config"), \
                 mock.patch.object(harness, "bootstrap_tcp_address", return_value="isolated-entry"), \
                 mock.patch.object(harness, "run_v4_pair", return_value={"status": "PASS"}) as run_pair:
                result = harness.local_v4_suite(args)
            self.assertEqual(result, 0)
            coordinator_call = next(call for call in harness_instance.start_core.call_args_list
                                    if call.args[0] == "v4-relay-coordinator")
            options = coordinator_call.kwargs["extra_options"]
            self.assertIn("-coordination-service", options)
            self.assertEqual(run_pair.call_args.args[1:3], ("v4", "a-to-b"))
            self.assertEqual(run_pair.call_args.kwargs["coordinator_peer"], "temporary-coordinator")
            self.assertEqual(run_pair.call_args.kwargs["bootstrap_address"], "isolated-entry")
            self.assertTrue(run_pair.call_args.kwargs["coordinator_direct_control"])

    def test_dcutr_evidence_summary_uses_only_allowlisted_failure_category(self):
        class Stub:
            def cli(self, profile, args, timeout):
                self.asserted = (profile, args, timeout)
                return {"data": {"peer_connectivity": [{
                    "peer_id": "target-peer", "evidence_type": "dcutr-tracer",
                    "outcome": "dcutr-failed", "dcutr_result": "failed",
                    "failure_reason": "dcutr_failed",
                }, {
                    "peer_id": "target-peer", "evidence_type": "other",
                    "outcome": "unrelated", "failure_reason": "secret payload",
                }]}}

        result = harness.dcutr_evidence_summary(Stub(), "temporary", "target-peer")
        self.assertEqual(result, [{"outcome": "dcutr-failed", "dcutr_result": "failed",
                                   "failure_category": "dcutr_failed"}])

    def test_python_gzip_fallback_streams_and_roundtrips_binary(self):
        with tempfile.TemporaryDirectory() as directory:
            binary = Path(directory) / "pornaul"
            expected = b"PRNL diagnostic binary\0" * 256
            binary.write_bytes(expected)
            command = harness.binary_compressor_command(binary, None)
            self.assertEqual(command[0], harness.sys.executable)
            self.assertEqual(command[1], "-B")
            compressed = subprocess.run(command, check=True, capture_output=True).stdout
            self.assertEqual(gzip.decompress(compressed), expected)

    def test_ssh_control_deadline_is_separate_from_connection_timeout(self):
        remote = harness.SSHProfileAgent(
            "example.invalid", "research", 22, Path("identity"), "/var/tmp/prnl-test", Path("pornaul")
        )
        self.assertEqual(remote.timeout, harness.SSH_CONTROL_DEADLINE_SECONDS)
        self.assertEqual(harness.SSH_CONNECT_TIMEOUT_SECONDS, 20)
        self.assertIn("ConnectTimeout=20", remote._base)
        self.assertIn("ConnectTimeout=20", remote._scp_base)

    def test_restricted_ssh_alias_arguments_are_applied_to_ssh_and_scp(self):
        remote = harness.SSHProfileAgent(
            "pornaulxtreme", "prnl-research", 3648, Path("/task/key"), "/var/tmp/prnl-test",
            Path("/task/pornaul"), use_ssh_config_alias=True,
        )
        self.assertIn("-l", remote._base)
        self.assertIn("prnl-research", remote._base)
        self.assertIn("-i", remote._base)
        self.assertIn("IdentitiesOnly=yes", remote._base)
        self.assertIn("-p", remote._base)
        self.assertIn("3648", remote._base)
        self.assertIn("User=prnl-research", remote._scp_base)
        self.assertIn("-P", remote._scp_base)
        self.assertIn("3648", remote._scp_base)
        self.assertIn("IdentitiesOnly=yes", remote._scp_base)

    def test_ssh_alias_target_is_checked_without_network_or_sensitive_output(self):
        remote = harness.SSHProfileAgent(
            "pornaulxtreme", "prnl-research", 3648, Path("/task/key"), "/var/tmp/prnl-test",
            Path("/task/pornaul"), use_ssh_config_alias=True,
        )
        resolved = b"hostname 203.0.113.44\nuser prnl-research\nport 3648\n"
        with mock.patch.object(harness.subprocess, "run", return_value=subprocess.CompletedProcess(
                ["ssh", "-G"], 0, stdout=resolved, stderr=b"")) as run:
            remote.verify_alias_target("203.0.113.44", "prnl-research", 3648)
        self.assertEqual(run.call_args.args[0][0:2], ["ssh", "-G"])
        self.assertEqual(run.call_args.kwargs["stdin"], subprocess.DEVNULL)
        with mock.patch.object(harness.subprocess, "run", return_value=subprocess.CompletedProcess(
                ["ssh", "-G"], 0, stdout=resolved, stderr=b"")):
            with self.assertRaises(harness.HarnessError) as raised:
                remote.verify_alias_target("203.0.113.45", "prnl-research", 3648)
        self.assertEqual(raised.exception.code, "ssh_alias_target_mismatch")
        self.assertNotIn("203.0.113.44", str(raised.exception))

    def test_remote_listener_check_is_limited_to_one_explicit_udp_port(self):
        remote = harness.SSHProfileAgent(
            "pornaulxtreme", "prnl-research", 3648, Path("/task/key"), "/var/tmp/prnl-test",
            Path("/task/pornaul"), use_ssh_config_alias=True,
        )
        with mock.patch.object(remote, "ssh", return_value=b"PRNL_UDP_PORT_AVAILABLE\n") as ssh:
            remote.ensure_udp_port_available(49172)
        command = ssh.call_args.args[0]
        self.assertIn("ss -H -lun 'sport = :49172'", command)
        self.assertNotIn("nmap", command)
        with mock.patch.object(remote, "ssh", return_value=b"PRNL_SS_UNAVAILABLE\n"):
            with self.assertRaises(harness.HarnessError) as raised:
                remote.ensure_udp_port_available(49172)
        self.assertEqual(raised.exception.code, "wan_listener_check_unavailable")

    def test_remote_git_origin_rejects_embedded_credentials_and_unencrypted_schemes(self):
        self.assertEqual(harness.validate_git_origin_url("https://github.example/team/project.git"),
                         "https://github.example/team/project.git")
        self.assertEqual(harness.validate_git_origin_url("git@github.example:team/project.git"),
                         "git@github.example:team/project.git")
        for origin in (
                "https://" + "user:secret" + "@github.example/team/project.git",
                "https://github.example/team/project.git?token=secret",
                "http://github.example/team/project.git",
                "file:///home/user/project.git",
                "git@github.example:team/$(touch-owned-file).git"):
            with self.assertRaises(harness.HarnessError) as raised:
                harness.validate_git_origin_url(origin)
            self.assertEqual(raised.exception.code, "git_origin_invalid")
            self.assertNotIn("secret", str(raised.exception))

    def test_remote_git_build_script_is_syntax_checked_and_scoped_to_exact_commit(self):
        commit = "a" * 40
        script = harness.remote_git_build_script(
            "https://github.example/team/project.git", "refs/heads/fix/nat-2-wan", commit, "0123456789abcdef0123"
        )
        checked = subprocess.run(["sh", "-n"], input=script.encode("utf-8"),
                                 stdout=subprocess.PIPE, stderr=subprocess.PIPE, check=False, timeout=10)
        self.assertEqual(checked.returncode, 0, checked.stderr.decode("utf-8", errors="replace"))
        self.assertIn("GOFLAGS= GOTOOLCHAIN=local", script)
        self.assertIn("go build -trimpath -p 1", script)
        self.assertIn("cache_filesystem_ephemeral", script)
        self.assertIn("build_cache_reused=false", script)
        self.assertIn("module_cache_reused=false", script)
        self.assertNotIn("GOPROXY=off", script)
        self.assertIn("vcs.modified=", script)
        self.assertIn("go-tmp", script)
        self.assertIn("git -C", script)
        self.assertIn("checkout --detach", script)
        self.assertIn('cd "$repo"', script)
        self.assertNotIn("sudo", script)
        with self.assertRaises(harness.HarnessError):
            harness.remote_git_build_script("https://github.example/team/project.git", "refs/heads/../bad",
                                            commit, "0123456789abcdef0123")

    def test_remote_git_builder_reuses_cached_commit_and_owns_only_run_directory(self):
        commit = "b" * 40
        root = "/home/prnl-research/" + harness.WAN_RESEARCH_ROOT_NAME
        run_root = root + "/runs/0123456789abcdef0123"
        binary = root + f"/builds/{commit}/pornaul"
        output = (f"PRNL_RESEARCH_ROOT={root}\nPRNL_RUN_ROOT={run_root}\nPRNL_BINARY_PATH={binary}\n"
                  f"PRNL_CHECKPOINT={commit}\nPRNL_VCS_MODIFIED=false\nPRNL_BINARY_SHA256={'c' * 64}\n"
                  "PRNL_BUILD_ACTION=REUSED\nPRNL_GO_VERSION=go1.test\nPRNL_MEM_AVAILABLE_KIB=2097152\n"
                  "PRNL_BUILD_CACHE_REUSED=true\nPRNL_MODULE_CACHE_REUSED=true\n").encode("ascii")
        remote = harness.SSHProfileAgent("pornaulxtreme", "prnl-research", 3648, Path("/task/key"), "",
                                         Path("/task/pornaul"), use_ssh_config_alias=True)
        completed = subprocess.CompletedProcess(["ssh"], 0, stdout=output, stderr=b"")
        with mock.patch.object(harness.subprocess, "run", return_value=completed) as run:
            result = remote.build_from_git("https://github.example/team/project.git",
                                           "refs/heads/fix/nat-2-wan", commit, "0123456789abcdef0123")
        self.assertEqual(result["build_action"], "REUSED")
        self.assertEqual(result["checkpoint"], commit)
        self.assertTrue(result["build_cache_reused"])
        self.assertTrue(result["module_cache_reused"])
        self.assertEqual(remote.binary, binary)
        self.assertEqual(remote.root, run_root)
        self.assertTrue(remote.root_created)
        self.assertIn("sh -s", run.call_args.args[0])
        self.assertNotIn("https://github.example", " ".join(run.call_args.args[0]))

    def test_remote_invite_cli_failure_reports_codes_and_sizes_without_stderr(self):
        remote = harness.SSHProfileAgent(
            "pornaulxtreme", "prnl-research", 3648, Path("/task/key"), "/var/tmp/prnl-test",
            Path("/var/tmp/pornaul"), use_ssh_config_alias=True,
        )
        secret_stderr = b"Connection reset by peer for 203.0.113.42"
        failed = subprocess.CompletedProcess(["ssh"], 255, stdout=b"", stderr=secret_stderr)
        with mock.patch.object(harness.subprocess, "run", return_value=failed):
            with self.assertRaises(harness.HarnessError) as raised:
                remote.cli("task-profile", ["invite", "import", "v3", "--input", "private-token-file"], timeout=20)
        self.assertEqual(raised.exception.code, "ssh_or_remote_command_failed")
        self.assertEqual(raised.exception.operation, "invite.import")
        self.assertEqual(raised.exception.diagnostic["ssh_client_exit_code"], 255)
        self.assertEqual(raised.exception.diagnostic["remote_cli_exit_code"], "unknown")
        self.assertEqual(raised.exception.diagnostic["stderr_bytes"], len(secret_stderr))
        self.assertEqual(raised.exception.diagnostic["ssh_stderr_category"], "connection-reset")
        self.assertEqual(raised.exception.diagnostic["cli_timeout_ms"], 20_000)
        self.assertEqual(raised.exception.diagnostic["input_mode"], "file")
        self.assertFalse(raised.exception.diagnostic["ipc_readiness_previously_confirmed"])
        self.assertNotIn(secret_stderr.decode(), str(raised.exception))
        self.assertNotIn("203.0.113.42", str(raised.exception.diagnostic))

    def test_ssh_stderr_is_reduced_to_safe_reason_codes(self):
        cases = {
            b"Permission denied (publickey).": "authentication-rejected",
            b"Connection timed out": "connection-timeout",
            b"Connection refused": "connection-refused",
            b"No route to host": "no-route",
            b"Host key verification failed": "host-key-rejected",
            b"unexpected private diagnostic": "unknown",
        }
        for stderr, expected in cases.items():
            with self.subTest(expected=expected):
                self.assertEqual(harness.classify_ssh_stderr(stderr), expected)

    def test_remote_invite_cli_shell_quotes_input_file_and_keeps_token_out_of_command(self):
        remote = harness.SSHProfileAgent(
            "pornaulxtreme", "prnl-research", 3648, Path("/task/key"), "/var/tmp/prnl-test",
            Path("/var/tmp/pornaul"), use_ssh_config_alias=True,
        )
        remote.ready_profiles.add("task-profile")
        response = subprocess.CompletedProcess(["ssh"], 0, stdout=b'{"ok":true,"data":{}}', stderr=b"")
        with mock.patch.object(harness.subprocess, "run", return_value=response) as run:
            result = remote.cli("task-profile", ["invite", "import", "v3", "--input", "/var/tmp/task root/invite.v3"], timeout=20)
        command = run.call_args.args[0][-1]
        self.assertIn("'/var/tmp/task root/invite.v3'", command)
        self.assertIn("--json", command)
        self.assertIn("--timeout 20s", command)
        self.assertNotIn("prnlconnect://", command)
        self.assertTrue(result["ok"])

    def test_startup_verification_can_require_only_the_transport_used_by_the_scenario(self):
        snapshot = {
            "portmapping": {"mode": "disabled"},
            "relay": {"mode": "disabled"},
            "stun": {"mode": "disabled"},
            "holepunch": {"enabled": False},
            "externalstun": {"policy": {"mode": "disabled", "denyrussian": False}},
            "ListeningAddresses": ["/ip4/0.0.0.0/udp/49172/quic-v1"],
        }
        verified = harness.verify_startup_config(
            snapshot, "disabled", relay_mode="disabled", hole_punch_enabled=False,
            expected_quic_port=49172, required_transports=("quic",),
        )
        self.assertFalse(verified["tcp_listener_active"])
        self.assertTrue(verified["quic_listener_active"])
        self.assertTrue(verified["fixed_quic_listener_verified"])
        with self.assertRaises(harness.HarnessError) as raised:
            harness.verify_startup_config(snapshot, "disabled", relay_mode="disabled",
                                           hole_punch_enabled=False, expected_quic_port=49172)
        self.assertEqual(raised.exception.code, "transport_start_incomplete")

    def test_startup_verification_rejects_unknown_transport_requirements(self):
        snapshot = {
            "portmapping": {"mode": "disabled"}, "relay": {"mode": "disabled"},
            "stun": {"mode": "disabled"}, "holepunch": {"enabled": False},
            "externalstun": {"policy": {"mode": "disabled", "denyrussian": False}},
            "ListeningAddresses": ["/ip4/127.0.0.1/udp/0/quic-v1"],
        }
        with self.assertRaises(harness.HarnessError) as raised:
            harness.verify_startup_config(snapshot, "disabled", relay_mode="disabled",
                                           hole_punch_enabled=False, required_transports=("webrtc",))
        self.assertEqual(raised.exception.code, "transport_requirement_invalid")

    def test_wan_core_start_disables_external_stun_and_relay(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            binary = root / "pornaul"
            binary.write_bytes(b"test")
            instance = harness.ResearchHarness(binary, root / "config", root / "results.jsonl")
            with mock.patch.object(harness.subprocess, "Popen") as popen:
                instance.start_core("wan-profile", mode="wan", relay_diagnostic=False)
            command = popen.call_args.args[0]
            self.assertIn("-external-stun-mode", command)
            external_index = command.index("-external-stun-mode")
            self.assertEqual(command[external_index + 1], "disabled")
            self.assertIn("-relay-mode", command)
            relay_index = command.index("-relay-mode")
            self.assertEqual(command[relay_index + 1], "disabled")
            self.assertNotIn("-external-stun-deny-russian", command)
            for stream in instance.logs:
                stream.close()

    def test_wan_v3_parser_exposes_bounded_pair_mode(self):
        completed = subprocess.run(["python3", "-B", str(MODULE_PATH), "wan-v3", "--help"],
                                   stdin=subprocess.DEVNULL, stdout=subprocess.PIPE,
                                   stderr=subprocess.PIPE, check=False, timeout=10)
        self.assertEqual(completed.returncode, 0, completed.stderr.decode("utf-8", errors="replace"))
        self.assertIn(b"--remote-listener-port", completed.stdout)
        self.assertIn(b"--direction", completed.stdout)
        self.assertIn(b"--ssh-user", completed.stdout)
        self.assertIn(b"--remote-checkpoint", completed.stdout)
        self.assertIn(b"--remote-ref", completed.stdout)
        self.assertIn(b"--diagnostic-stage", completed.stdout)

    def test_ssh_timeout_preserves_partial_stdout_and_uses_exact_budget(self):
        remote = harness.SSHProfileAgent(
            "example.invalid", "research", 22, Path("identity"), "/var/tmp/prnl-test", Path("pornaul")
        )
        partial = b'PRNL_PROCESS_ALIVE\n{"ok":true}'
        timeout_error = subprocess.TimeoutExpired(["ssh"], 0.75, output=partial)
        with mock.patch.object(harness.subprocess, "run", side_effect=timeout_error) as run:
            with self.assertRaises(harness.HarnessError) as raised:
                remote.ssh("status", timeout=0.75)

        self.assertEqual(raised.exception.code, "ssh_timeout")
        self.assertEqual(raised.exception.partial_output, partial)
        self.assertEqual(run.call_args.kwargs["timeout"], 0.75)

    def test_remote_cli_preserves_structured_error_from_nonzero_exit_without_leaking_payload(self):
        remote = harness.SSHProfileAgent(
            "example.invalid", "research", 22, Path("identity"), "/var/tmp/prnl-test", Path("/var/tmp/pornaul")
        )
        secret = "prnlconnect://session/v2/candidate-update/signed-secret-payload"
        response = {"ok": False, "code": "invite_connect_failed",
                    "error": "candidate is stale: candidate collector did not provide a fresh endpoint for the 60-second connectivity window",
                    "data": {"candidate_update": secret}}
        completed = subprocess.CompletedProcess(
            ["ssh"], 1, stdout=json.dumps(response).encode("utf-8"), stderr=b"private remote diagnostic"
        )
        with mock.patch.object(harness.subprocess, "run", return_value=completed) as run:
            with self.assertRaises(harness.HarnessError) as raised:
                remote.cli("vm-profile", ["invite", "connect", "--input", "accept.uri"], timeout=20)

        self.assertEqual(raised.exception.code, "invite_connect_failed")
        self.assertEqual(raised.exception.diagnostic["category"], "candidate-freshness")
        self.assertEqual(raised.exception.diagnostic["message_bytes"], len(response["error"].encode("utf-8")))
        self.assertNotIn(secret, str(raised.exception))
        self.assertNotIn(secret, str(raised.exception.diagnostic))
        self.assertNotIn("private remote diagnostic", str(raised.exception))
        self.assertEqual(run.call_args.kwargs["timeout"], harness.SSH_CONTROL_DEADLINE_SECONDS)

    def test_remote_root_cleanup_uses_the_bounded_control_deadline(self):
        remote = harness.SSHProfileAgent(
            "example.invalid", "research", 22, Path("identity"), "/var/tmp/prnl-test", Path("pornaul")
        )
        calls = []
        remote.root_created = True
        remote.ssh = lambda command, timeout=None: calls.append((command, timeout)) or b""
        self.assertTrue(remote.cleanup_root())
        self.assertEqual(calls[0][1], remote.timeout)

    def test_readiness_summary_reports_state_without_addresses(self):
        summary = harness.readiness_summary({
            "Network": {"Monitoring": "active", "Generation": 3},
            "ListeningAddresses": ["/ip4/192.168.100.60/tcp/19188", "/ip4/192.168.100.60/udp/63848/quic-v1"],
            "ControlReady": True,
        }, True, "Windows", "ipc_timeout", "connection-timeout")
        self.assertEqual(summary["endpoint"], "Windows")
        self.assertTrue(summary["process_alive"])
        self.assertEqual(summary["network_generation"], 3)
        self.assertEqual(summary["listener_transports"], ["quic", "tcp"])
        self.assertNotIn("192.168.100.60", str(summary))

    def test_readiness_summary_reports_early_process_exit_code(self):
        summary = harness.readiness_summary({}, False, "Arch", "daemon_unavailable", "unknown",
                                           process_exit_code=66)
        self.assertFalse(summary["process_alive"])
        self.assertEqual(summary["process_exit_code"], 66)
        self.assertNotIn("peer_id", summary)

    def test_readiness_sample_combines_process_check_and_status_in_one_bounded_ssh(self):
        remote = harness.SSHProfileAgent(
            "example.invalid", "research", 22, Path("identity"), "/var/tmp/prnl-test", Path("/var/tmp/pornaul")
        )
        snapshot = {"Network": {"Monitoring": "active", "Generation": 2},
                    "ListeningAddresses": ["/ip4/0.0.0.0/tcp/19188"], "ControlReady": True}
        calls = []

        def fake_ssh(command, timeout=None):
            calls.append((command, timeout))
            return self.readiness_output(snapshot)

        remote.pids["vm-profile"] = "1234"
        remote.ssh = fake_ssh
        alive, response, error = remote.readiness_sample("vm-profile", 2.5)

        self.assertTrue(alive)
        self.assertEqual(response["data"], snapshot)
        self.assertIsNone(error)
        self.assertEqual(len(calls), 1)
        self.assertEqual(calls[0][1], 2.5)
        self.assertIn("kill -0 1234", calls[0][0])
        self.assertIn("status", calls[0][0])
        self.assertIn("--timeout 2.5s", calls[0][0])

    def test_remote_readiness_uses_one_round_trip_under_high_ssh_latency(self):
        remote = harness.SSHProfileAgent(
            "example.invalid", "research", 22, Path("identity"), "/var/tmp/prnl-test", Path("/var/tmp/pornaul")
        )
        clock = self.FakeClock()
        calls = []
        snapshot = {"Network": {"Monitoring": "active", "Generation": 4},
                    "ListeningAddresses": ["/ip4/0.0.0.0/tcp/19188"], "ControlReady": True}

        def fake_ssh(command, timeout=None):
            calls.append(timeout)
            clock.now += 0.2
            return self.readiness_output(snapshot)

        remote.pids["vm-profile"] = "1234"
        remote.ssh = fake_ssh
        with mock.patch.object(harness.time, "monotonic", clock.monotonic), \
                mock.patch.object(harness.time, "sleep", clock.sleep):
            ready = remote.wait_ready("vm-profile", timeout=1.1)

        self.assertEqual(ready, snapshot)
        self.assertEqual(len(calls), 3)
        self.assertTrue(all(0 < timeout <= 1.1 for timeout in calls))
        self.assertLessEqual(clock.now, 1.1)

    def test_remote_readiness_accepts_complete_partial_status_within_two_rpc_budget(self):
        remote = harness.SSHProfileAgent(
            "example.invalid", "research", 22, Path("identity"), "/var/tmp/prnl-test", Path("/var/tmp/pornaul")
        )
        clock = self.FakeClock()
        calls = []
        snapshot = {"Network": {"Monitoring": "active", "Generation": 9},
                    "ListeningAddresses": ["/ip4/0.0.0.0/tcp/19188",
                                            "/ip4/0.0.0.0/udp/63848/quic-v1"],
                    "ControlReady": True}

        def fake_ssh(_command, timeout=None):
            calls.append(timeout)
            clock.now += 40.0
            error = harness.HarnessError("SSH control request timed out", "ssh_timeout")
            error.partial_output = b"PRNL_PROCESS_ALIVE\n" + json.dumps(
                {"ok": True, "data": snapshot}
            ).encode("utf-8")
            raise error

        remote.pids["vm-profile"] = "1234"
        remote.ssh = fake_ssh
        readiness_budget = 2 * remote.timeout + 1.0
        with mock.patch.object(harness.time, "monotonic", clock.monotonic), \
                mock.patch.object(harness.time, "sleep", clock.sleep):
            ready = remote.wait_ready("vm-profile", timeout=readiness_budget)

        self.assertEqual(ready, snapshot)
        self.assertEqual(len(calls), 2)
        self.assertEqual(calls, [remote.timeout, remote.timeout])
        self.assertLessEqual(clock.now, readiness_budget)

    def test_remote_readiness_restarts_stability_after_a_failed_status_sample(self):
        remote = harness.SSHProfileAgent(
            "example.invalid", "research", 22, Path("identity"), "/var/tmp/prnl-test", Path("/var/tmp/pornaul")
        )
        clock = self.FakeClock()
        calls = []
        snapshot = {"Network": {"Monitoring": "active", "Generation": 11},
                    "ListeningAddresses": ["/ip4/0.0.0.0/tcp/19188"], "ControlReady": True}

        def fake_ssh(_command, timeout=None):
            calls.append(timeout)
            call = len(calls)
            clock.now += 0.1 if call < 4 else 0.2
            if call == 2:
                raise harness.HarnessError("SSH control request timed out", "ssh_timeout")
            return self.readiness_output(snapshot)

        remote.pids["vm-profile"] = "1234"
        remote.ssh = fake_ssh
        with mock.patch.object(harness.time, "monotonic", clock.monotonic), \
                mock.patch.object(harness.time, "sleep", clock.sleep):
            ready = remote.wait_ready("vm-profile", timeout=2.0)

        self.assertEqual(ready, snapshot)
        self.assertEqual(len(calls), 5)
        self.assertLessEqual(clock.now, 2.0)

    def test_readiness_timeout_keeps_partial_status_and_caps_ssh_to_remaining_budget(self):
        remote = harness.SSHProfileAgent(
            "example.invalid", "research", 22, Path("identity"), "/var/tmp/prnl-test", Path("/var/tmp/pornaul")
        )
        clock = self.FakeClock()
        calls = []
        first = {"Network": {"Monitoring": "starting", "Generation": 7},
                 "ListeningAddresses": ["/ip4/0.0.0.0/tcp/19188"], "ControlReady": False}
        partial = {"Network": {"Monitoring": "active", "Generation": 8},
                   "ListeningAddresses": ["/ip4/0.0.0.0/udp/63848/quic-v1"], "ControlReady": False}

        def fake_ssh(_command, timeout=None):
            calls.append(timeout)
            if len(calls) == 1:
                clock.now += 0.1
                return self.readiness_output(first)
            clock.now += timeout
            error = harness.HarnessError("SSH control request timed out", "ssh_timeout")
            error.partial_output = b"PRNL_PROCESS_ALIVE\n" + json.dumps(
                {"ok": True, "data": partial}
            ).encode("utf-8")
            raise error

        remote.pids["vm-profile"] = "1234"
        remote.ssh = fake_ssh
        with mock.patch.object(harness.time, "monotonic", clock.monotonic), \
                mock.patch.object(harness.time, "sleep", clock.sleep):
            with self.assertRaises(harness.HarnessError) as raised:
                remote.wait_ready("vm-profile", timeout=0.8)

        self.assertEqual(raised.exception.code, "readiness_timeout")
        self.assertEqual(raised.exception.diagnostic["network_monitoring"], "active")
        self.assertEqual(raised.exception.diagnostic["network_generation"], 8)
        self.assertEqual(raised.exception.diagnostic["listener_transports"], ["quic"])
        self.assertTrue(raised.exception.diagnostic["process_alive"])
        self.assertEqual(raised.exception.diagnostic["last_error_code"], "ssh_timeout")
        self.assertEqual(len(calls), 2)
        self.assertTrue(all(0 < timeout <= 0.8 for timeout in calls))
        self.assertLessEqual(clock.now, 0.8)

    def test_known_invite_error_categories(self):
        cases = {
            "invalid-encoding": "interactive v2 payload is malformed or oversized",
            "invalid-wire-format": "expected prnlconnect://session/v2/<invite>/<payload>",
            "unsupported-version": "unsupported interactive session schema 99",
            "invalid-signature": "interactive signature verification failed",
            "expired-invitation": "interactive v2 session has expired",
            "candidate-freshness": "candidate set is stale; awaiting signed update",
            "session-mismatch": "no live local v2 Invite matches this Accept",
            "unexpected-message-type": "interactive v2 message type does not match its URI",
            "network-mismatch": "different network ID",
            "identity-mismatch": "cannot accept an Invite created by this node",
            "input-framing": "input must contain one complete token on a single line",
            "context-cancellation": "context canceled",
            "connection-timeout": "context deadline exceeded",
            "resource-limit": "protocol stream resource limit reached",
        }
        for category, message in cases.items():
            with self.subTest(category=category):
                self.assertEqual(harness.classify_error("invite_rejected", message), category)
        self.assertEqual(
            harness.classify_error("invite_v3_update_approval_failed",
                                   "the session-wide connectivity check budget is exhausted"),
            "resource-limit",
        )

    def test_unknown_error_is_not_guessed(self):
        self.assertEqual(harness.classify_error("remote_failure", "opaque upstream rejection 0x73"), "unknown")

    def test_worker_error_categories_preserve_known_values_and_unknown(self):
        self.assertEqual(
            harness.safe_worker_failure({"stage": "invite-parse-error", "error_class": "invalid-signature"})[
                "error_category"
            ],
            "invalid-signature",
        )
        self.assertEqual(
            harness.safe_worker_failure({"stage": "invite-parse-error", "error_class": "unknown"})[
                "error_category"
            ],
            "unknown",
        )

    def test_error_fingerprint_does_not_copy_sensitive_message(self):
        secret = "prnlconnect://session/v2/invite/private-token"
        result = harness.safe_error("invite_rejected", secret)
        self.assertNotIn(secret, str(result))
        self.assertEqual(result["category"], "unknown")
        self.assertEqual(len(result["fingerprint_sha256"]), 16)

    def test_token_file_requires_single_complete_ascii_line(self):
        token = b"prnlconnect://session/v2/invite/QUJD"
        with tempfile.TemporaryDirectory() as directory:
            path = Path(directory) / "token"
            path.write_bytes(token + b"\n")
            summary = harness.validate_token_file(path, "prnlconnect://session/v2/invite/")
            self.assertEqual(summary["bytes"], len(token))
            for damaged in (token, token + b"\n\n", b"\xef\xbb\xbf" + token + b"\n", token + b"\r\n"):
                path.write_bytes(damaged)
                with self.subTest(damaged=damaged[:8]):
                    with self.assertRaises(ValueError):
                        harness.validate_token_file(path, "prnlconnect://session/v2/invite/")

    def test_token_file_limit_matches_production_raw_input_limit_including_lf(self):
        prefix = b"prnlconnect://session/v3/invite/"
        with tempfile.TemporaryDirectory() as directory:
            path = Path(directory) / "token"
            path.write_bytes(prefix + b"A" * (harness.MAX_INVITE_BYTES - len(prefix) - 1) + b"\n")
            self.assertEqual(harness.validate_token_file(path, prefix.decode())["bytes"],
                             harness.MAX_INVITE_BYTES - 1)
            path.write_bytes(prefix + b"A" * (harness.MAX_INVITE_BYTES - len(prefix)) + b"\n")
            with self.assertRaises(ValueError):
                harness.validate_token_file(path, prefix.decode())

    def test_startup_config_requires_actual_safe_configuration_and_both_transports(self):
        snapshot = {
            "PortMapping": {"Mode": "disabled"},
            "Relay": {"Mode": "disabled"},
            "STUN": {"Mode": "disabled"},
            "HolePunch": {"Enabled": False},
            "ExternalSTUN": {"Policy": {"Mode": "auto", "DenyRussian": True}},
            "ListeningAddresses": ["/ip4/0.0.0.0/tcp/4001", "/ip4/0.0.0.0/udp/4002/quic-v1"],
        }
        result = harness.verify_startup_config(snapshot, "auto")
        self.assertTrue(result["tcp_listener_active"])
        self.assertTrue(result["quic_listener_active"])
        self.assertTrue(harness.verify_startup_config(snapshot, "auto", expected_quic_port=4002)[
            "fixed_quic_listener_verified"])
        with self.assertRaises(harness.HarnessError):
            harness.verify_startup_config(snapshot, "auto", expected_quic_port=42000)
        snapshot["PortMapping"]["Mode"] = "enabled"
        result = harness.verify_startup_config(snapshot, "auto", "enabled")
        self.assertEqual(result["port_mapping"], "enabled")
        snapshot["ExternalSTUN"]["Policy"]["DenyRussian"] = False
        with self.assertRaises(harness.HarnessError):
            harness.verify_startup_config(snapshot, "auto", "enabled")

    def test_v7_coordinator_uses_standard_auto_stun_policy(self):
        self.assertEqual(harness.coordinator_external_stun_mode("v7", True), "auto")
        self.assertEqual(harness.coordinator_external_stun_mode("v4", True), "manual")
        self.assertEqual(harness.coordinator_external_stun_mode("v7", False), "disabled")

    def test_directional_v3_run_expects_one_outcome_and_legacy_suite_expects_two(self):
        self.assertEqual(harness.expected_v3_outcome_count(
            three_core_relay=False, requested_direction="a-to-b"), 1)
        self.assertEqual(harness.expected_v3_outcome_count(
            three_core_relay=False, requested_direction=""), 2)
        self.assertEqual(harness.expected_v3_outcome_count(
            three_core_relay=True, requested_direction=""), 1)

    def test_windows_harness_redirects_user_config_to_task_root(self):
        if os.name != "nt":
            self.skipTest("Windows environment isolation applies only on Windows")
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            config_root = root / "isolated-config"
            instance = harness.ResearchHarness(root / "pornaul.exe", config_root, root / "results.jsonl")
            self.assertEqual(Path(instance.env["APPDATA"]), config_root.resolve())
            self.assertTrue(Path(instance.env["LOCALAPPDATA"]).is_relative_to(config_root.resolve()))
            self.assertEqual(instance.env["GOMAXPROCS"], "1")
            self.assertEqual(instance.env["GOMEMLIMIT"], "384MiB")

    def test_lab_core_launcher_wraps_only_core_start_and_uses_wildcard_listeners(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            binary = root / "pornaul-lab"
            launcher = root / "launcher.py"
            binary.write_bytes(b"binary")
            launcher.write_text("pass\n", encoding="ascii")
            namespace_map = root / "namespaces.json"
            namespace_map.write_text(json.dumps({"v3-pinned-a": {
                "pid": os.getpid(), "listen_ip": "10.64.11.2", "observer_ip": "8.8.8.9",
                "expected_mapped_ip": "8.8.8.8",
            }}), encoding="ascii")
            namespace_map.chmod(0o600)
            with mock.patch.dict(os.environ, {"PRNL_LAB_NAMESPACE_MAP": str(namespace_map)}):
                instance = harness.ResearchHarness(
                    binary, root / "config", root / "results.jsonl",
                    core_launcher=launcher, core_mode="lab", run_id="1234567890abcdef1234",
                )
                with mock.patch.object(harness.subprocess, "Popen") as popen:
                    instance.start_core("v3-pinned-a", mode=instance.core_mode)
            command = popen.call_args.args[0]
            process_env = popen.call_args.kwargs["env"]
            self.assertEqual(command[:3], [harness.sys.executable, "-B", str(launcher.resolve())])
            self.assertIn("/ip4/0.0.0.0/udp/0/quic-v1", command)
            self.assertIn("manual", command)
            self.assertEqual(process_env["PRNL_HARNESS_CORE_PROFILE"], "v3-pinned-a")
            self.assertEqual(instance.run_id, "1234567890abcdef1234")
            for stream in instance.logs:
                stream.close()

    def test_gateway_report_omits_mapped_addresses(self):
        class FakeHarness:
            def cli(self, *_args, **_kwargs):
                return {"data": {"PortMapping": {
                    "Mode": "enabled", "GatewayStatus": "active", "Protocol": "UPnP",
                    "ActiveMappings": 2, "LastError": "",
                    "protocol_capabilities": [{"Protocol": "UPnP", "Status": "available", "Reason": "found"}],
                    "Mappings": [{"Internal": "192.168.1.2:4000/TCP", "External": "203.0.113.8:4000"}],
                }}}

        summary = harness.wait_gateway_report(FakeHarness(), "profile", timeout=0.01)
        self.assertEqual(summary["active_mappings"], 2)
        self.assertNotIn("203.0.113.8", str(summary))
        self.assertNotIn("192.168.1.2", str(summary))

    def test_profile_state_summary_reports_presence_without_identity_or_registry_contents(self):
        with tempfile.TemporaryDirectory() as directory:
            config_root = Path(directory)
            profile = "probe"
            profile_dir = config_root / "pornaul" / "profiles" / profile
            profile_dir.mkdir(parents=True)
            identity_path = profile_dir / "identity.key"
            identity_path.write_bytes(b"test-only-private-key-material")
            (profile_dir / "last-run.json").write_text(json.dumps({
                "profile": profile, "identity_path": str(identity_path),
                "port_mapping_mode": "enabled", "listen_addresses": ["tcp", "quic"],
            }), encoding="utf-8")
            (profile_dir / "network-state.json").write_text(json.dumps({
                "schema": 1, "peers": [{"peer_id": "public-test-peer-id"}], "routes": [],
            }), encoding="utf-8")
            (config_root / "pornaul" / "active-profile.json").write_text(
                json.dumps({"profile": profile}), encoding="utf-8")
            summary = harness.profile_state_summary(config_root, profile)
            self.assertTrue(summary["identity_file_present"])
            self.assertTrue(summary["settings_file_valid"])
            self.assertTrue(summary["registry_file_valid"])
            self.assertEqual(summary["registry_peer_count"], 1)
            self.assertNotIn("test-only-private-key-material", str(summary))
            self.assertNotIn("public-test-peer-id", str(summary))
            self.assertNotIn(str(identity_path), str(summary))

    def test_external_stun_summary_omits_endpoints(self):
        private_endpoint = "198.51.100.25:49152"
        result = harness.external_stun_summary({
            "ExternalSTUN": {
                "Requests": 2,
                "LastResult": "observed",
                "InFlight": False,
                "Observations": [{"Provider": "Cloudflare", "Endpoint": private_endpoint}],
            }
        })
        self.assertEqual(result["requests"], 2)
        self.assertEqual(result["result"], "other")
        self.assertEqual(result["skip_reason"], "not_applicable")
        self.assertEqual(result["observed_provider_names"], ["Cloudflare"])
        self.assertNotIn(private_endpoint, str(result))

    def test_external_stun_summary_keeps_only_known_result_codes(self):
        for last_result, expected in (("failed", "failed"), ("cancelled", "cancelled"),
                                      ("observed-unverified", "observed-unverified"),
                                      ("provider failure at 203.0.113.7:3478", "other")):
            with self.subTest(last_result=last_result):
                result = harness.external_stun_summary({
                    "ExternalSTUN": {"Requests": 1, "LastResult": last_result, "Observations": []},
                })
                self.assertEqual(result["result"], expected)
                self.assertNotIn("203.0.113.7", str(result))

    def test_external_stun_cancellation_reason_is_allowlisted(self):
        state = {"Requests": 0, "LastResult": "cancelled",
                 "LastError": "sufficient internal invite candidate became available", "Observations": []}
        result = harness.external_stun_summary({"ExternalSTUN": state})
        self.assertEqual(result["skip_reason"], "internal_candidate_available")
        state["LastError"] = "cancellation detail contains 203.0.113.7:3478"
        result = harness.external_stun_summary({"ExternalSTUN": state})
        self.assertEqual(result["skip_reason"], "unknown")
        self.assertNotIn("203.0.113.7", str(result))

    def test_lab_observer_accepts_internal_candidate_cancellation_without_claiming_observation(self):
        class ObserverHarness:
            def __init__(self):
                self.emitted = []

            def lab_observer(self, _profile):
                return {"observer_ip": "8.8.8.22", "expected_mapped_ip": "8.8.8.21"}

            def cli(self, _profile, args, **_kwargs):
                if args == ["stun", "external"]:
                    return {"ok": True}
                return {"data": {"ExternalSTUN": {
                    "Requests": 0,
                    "LastResult": "cancelled",
                    "LastError": "sufficient internal invite candidate became available",
                    "Observations": [],
                }, "network": {"generation": 1}}}

            def emit(self, *args, **kwargs):
                self.emitted.append((args, kwargs))

        observer = ObserverHarness()
        result = harness.observe_lab_stun(observer, "participant-a", 0.0, "test.local_stun")
        self.assertEqual(result["status"], "NOT_NEEDED")
        self.assertFalse(result["candidate_is_reachability_proof"])
        self.assertEqual(observer.emitted[0][0][1], "NOT_NEEDED")

    def test_lab_observer_defers_mapping_until_both_v5_gathers_reach_check_barrier(self):
        class ObserverHarness:
            core_mode = "lab"

            def __init__(self):
                self.emitted = []
                self._lab_observed_candidate_ports = {}

            def lab_observer(self, _profile):
                return {"observer_ip": "8.8.8.22", "expected_mapped_ip": "8.8.8.21"}

            def cli(self, _profile, args, **_kwargs):
                if args == ["stun", "external"]:
                    return {"ok": True}
                return {"data": {
                    "ExternalSTUN": {"Requests": 1, "LastResult": "observed",
                        "Observations": [{"Status": "observed · unverified",
                            "Endpoint": "/ip4/8.8.8.21/udp/41101/quic-v1",
                            "Provider": "8.8.8.22:3478", "SocketID": "test-socket",
                            "SocketGeneration": 1, "NetworkGeneration": 1}]},
                    "network": {"generation": 1},
                    "listeningaddresses": ["/ip4/10.64.1.2/udp/41101/quic-v1"],
                }}

            def lab_namespace_action(self, *_args):
                raise AssertionError("mapping must remain deferred until both ICE workers are ready")

            def emit(self, *args, **kwargs):
                self.emitted.append((args, kwargs))

        observer = ObserverHarness()
        with mock.patch.dict(os.environ, {
            "PRNL_LAB_REQUIRE_SOURCE_PORT_PRESERVATION": "1",
            "PRNL_LAB_V5_DEFER_STABLE_MAPPING": "1",
        }):
            result = harness.observe_lab_stun(observer, "participant-a", 0.0, "test.local_stun")
        self.assertEqual(result["status"], "PASS")
        self.assertTrue(result["mapped_port_matches_shared_quic_listener"])
        self.assertFalse(result["observed_egress_mapping_installed"])
        self.assertEqual(observer._lab_observed_candidate_ports["participant-a"], 41101)

    def test_version_detection_is_best_effort(self):
        self.assertEqual(harness.application_version(Path("/missing/prnl")), "unknown")

    def test_throughput_summary_redacts_raw_errors_and_address_fields(self):
        secret = "remote endpoint 203.0.113.8:40000 failed: opaque"
        result = harness.summarize_transfer({
            "size_mib": 1, "bytes_sent": 1048576, "verified": False,
            "error": secret, "connection": {"type": "Direct", "remote_address": "203.0.113.8:40000"},
        })
        self.assertNotIn(secret, str(result))
        self.assertNotIn("203.0.113.8", str(result))
        self.assertEqual(result["connection"], {"type": "Direct"})
        self.assertEqual(result["error"]["category"], "unknown")


if __name__ == "__main__":
    unittest.main()
