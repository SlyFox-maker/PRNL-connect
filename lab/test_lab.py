"""Dependency-free tests for portable lab models and safety limits."""

import argparse
import unittest
import os
import signal
import base64
import hashlib
import json
import subprocess
import struct
import sys
import tempfile
from types import SimpleNamespace
from pathlib import Path
from unittest import mock

from lab import cli as lab_cli
from lab.cli import (_first_peer_binding_request_order, _fixed_mapping_egress_summary,
                     _candidate_ports_from_records, _consume_candidate_correlation_sidecar,
                     _parse_predictive_observer_drop_ports,
                     _install_prebound_ice_listener_mappings,
                     _stable_mapping_run_evidence, _summarize, _summarize_dial_traces,
                     _topology_probe_target, _prepare_dynamic_ice_listener_mappings,
                     _read_dynamic_ice_gather, _sanitized_ice_worker_diagnostics)
from lab.core_launcher import namespace_command
from lab.linux_backend import (LabError, NamespaceLab, _summarize_conntrack, _summarize_pcap,
                               stable_udp_egress_rule)
from lab.local_stun_observer import MAGIC_COOKIE, drop_observer_response, response_for
from lab.local_stun_probe import decode_binding_response
from lab.tun_nat_reference import TransparentUDPReference
from lab.udp_nat_reproducer import (PORTS, SEQUENCES, _delete_outer_lab_links, summarize_nft_trace,
                                    summarize_udp_conntrack)
from lab.models import (
    APPROXIMATED,
    LAB_ICE_FIXED_QUIC_PORTS,
    NAT_BEHAVIORS,
    NOT_RUN,
    SUPPORTED,
    TOPOLOGIES,
    UNSUPPORTED,
    capability_matrix,
    experiment_id,
)
from scripts.research_harness import (
    HarnessError,
    ResearchHarness,
    bootstrap_coordinator_address,
    bootstrap_tcp_address,
    bootstrap_wss_address,
    v6_prediction_failure_diagnostic,
    validate_lab_operation,
    v4_coordinator_grant_observation,
    v7_coordinator_grant_observation,
    token_candidate_summary,
    candidate_summary_for_protocol,
    token_candidate_port_evidence,
    write_candidate_correlation_sidecar,
    verify_startup_config,
    verify_core_experiment_binary,
    verify_standard_binary,
    _active_connect_cli_timeout,
)
from scripts import research_harness


class ExperimentModelTests(unittest.TestCase):
    def test_predictive_observer_fixture_isolated_for_standard_v7(self):
        expected = list(range(3478, 3486))
        self.assertEqual(lab_cli._predictive_observer_ports("v6", "none", "independent-ip"), expected)
        self.assertIsNone(lab_cli._predictive_observer_ports("v6", "psm", "independent-ip"))
        self.assertIsNone(lab_cli._predictive_observer_ports("v7", "none", "independent-ip"))
        self.assertEqual(lab_cli._predictive_observer_ips("v7", "independent-ip"),
                         [f"8.8.8.{value}" for value in range(10, 18)])
        self.assertIsNone(lab_cli._predictive_observer_ips("v6", "independent-ip"))
        self.assertIsNone(lab_cli._predictive_observer_ips("v7", "none"))

    def test_transparent_nat_routes_all_predictive_observer_aliases(self):
        network = NamespaceLab.__new__(NamespaceLab)
        network.endpoint_public_ips = {
            "peer-a": "8.8.8.21", "peer-b": "8.8.8.22", "stun-observer": "8.8.8.10",
        }
        calls = []

        def start(endpoint, remote_ips, _directory, **kwargs):
            calls.append((endpoint, set(remote_ips), kwargs))
            return Path(f"/tmp/{endpoint}.json")

        network.start_transparent_udp_reference = start
        observer_ips = [f"8.8.8.{value}" for value in range(10, 18)]
        with tempfile.TemporaryDirectory() as directory:
            lab_cli._start_transparent_udp_reference_workers(
                network, Path(directory), 823100, observer_ips=observer_ips)
        self.assertEqual(len(calls), 2)
        for endpoint, remote_ips, kwargs in calls:
            peer_address = network.endpoint_public_ips["peer-b" if endpoint == "peer-a" else "peer-a"]
            self.assertEqual(remote_ips, {*observer_ips, peer_address})
            self.assertEqual(kwargs["mapping"], "endpoint-independent")

    def test_transparent_nat_accepts_eight_observers_plus_peer_but_stays_bounded(self):
        observer_ips = {f"198.18.0.{value}" for value in range(1, 9)}
        allowed = TransparentUDPReference(
            internal_ip="10.0.0.2", external_ip="198.18.1.1",
            remote_ips=observer_ips | {"198.18.0.9"}, deliver_packet=lambda _packet: None)
        allowed.close()
        with self.assertRaises(ValueError):
            TransparentUDPReference(
                internal_ip="10.0.0.2", external_ip="198.18.1.1",
                remote_ips=observer_ips | {"198.18.0.9", "198.18.0.10"},
                deliver_packet=lambda _packet: None)

    def test_v7_coordinator_grant_observation_correlates_session_without_exporting_id(self):
        session_id = "session-secret-test-value"
        responses = [
            {"data": [
                {"kind": "interactive-v4-coordinator-grant-authorized",
                 "interactive_session": {"id": "unrelated-session"}},
                {"kind": "interactive-v4-coordinator-grant-authorized",
                 "interactive_session": {"id": session_id}},
            ]},
            {"data": [{"kind": "interactive-v4-coordinator-grant-received",
                        "interactive_session": {"id": session_id}}]},
        ]
        fake = SimpleNamespace(cli=mock.Mock(side_effect=responses))
        result = v7_coordinator_grant_observation(fake, "initiator", "responder", session_id)
        self.assertEqual(result["result"], "AUTHORIZED_AND_RECEIVED")
        self.assertTrue(result["session_correlated"])
        self.assertFalse(result["event_payloads_retained"])
        self.assertNotIn(session_id, json.dumps(result))

    def test_v7_coordinator_grant_observation_preserves_unavailable_and_no_event(self):
        unavailable = SimpleNamespace(cli=mock.Mock(side_effect=HarnessError("unavailable", "daemon_unavailable")))
        result = v7_coordinator_grant_observation(unavailable, "initiator", "responder", "session-id")
        self.assertEqual(result["result"], "UNAVAILABLE")
        self.assertTrue(result["session_correlated"])

        empty = SimpleNamespace(cli=mock.Mock(return_value={"data": []}))
        result = v7_coordinator_grant_observation(empty, "initiator", "responder", "session-id")
        self.assertEqual(result["result"], "NO_GRANT_EVENT_OBSERVED")

        correlated = SimpleNamespace(cli=mock.Mock(side_effect=[
            {"data": [{"kind": "interactive-v4-coordinator-grant-authorized",
                        "interactive_session": {"id": "other-session"}}]},
            {"data": [{"kind": "interactive-v4-coordinator-grant-received",
                        "interactive_session": {"id": "session-id"}}]},
        ]))
        result = v7_coordinator_grant_observation(correlated, "initiator", "responder", "session-id")
        self.assertEqual(result["result"], "GRANT_RECEIVED_AUTHORIZATION_NOT_OBSERVED")

    def test_independent_observer_fixture_supports_native_v3_baseline_only_when_captured(self):
        common = {
            "topology": "nat-nat", "mapping_profile": "transparent-udp-reference",
            "capture_packets": True, "coordinator_relay": False, "wss_relay": False,
        }
        self.assertTrue(lab_cli._valid_independent_stun_observer_fixture(
            **common, invite_protocol="v3"))
        self.assertTrue(lab_cli._valid_independent_stun_observer_fixture(
            **common, invite_protocol="v7"))
        self.assertFalse(lab_cli._valid_independent_stun_observer_fixture(
            **{**common, "capture_packets": False}, invite_protocol="v3"))
        self.assertFalse(lab_cli._valid_independent_stun_observer_fixture(
            **common, invite_protocol="v4"))
        self.assertFalse(lab_cli._valid_independent_stun_observer_fixture(
            **{**common, "wss_relay": True}, invite_protocol="v3"))

    def test_production_active_window_timeout_is_preserved_end_to_end(self):
        self.assertEqual(_active_connect_cli_timeout(120), 135)
        self.assertEqual(lab_cli._harness_supervisor_timeout(120), 300)
        self.assertEqual(lab_cli._harness_supervisor_timeout(120, "a-to-b"), 180)
        self.assertEqual(lab_cli._harness_supervisor_timeout(20), 100)

        process = mock.Mock()
        process.communicate.return_value = (b"", b"")
        process.returncode = 0
        with mock.patch.object(lab_cli.subprocess, "Popen", return_value=process), \
             mock.patch.object(lab_cli, "_read_harness_result", return_value=[]):
            records, code = lab_cli._harness_run(
                Path("/task/bin/pornaul"), Path("/task/results.jsonl"), "a" * 40,
                "0123456789abcdef0123", Path("/task/map.json"), 120, invite_protocol="v6")
        self.assertEqual((records, code), ([], 0))
        self.assertEqual(process.communicate.call_args.kwargs["timeout"], 300)

    def test_full_window_subprocess_timeout_allows_owned_cleanup_before_reading_result(self):
        process = mock.Mock()
        process.poll.return_value = None
        process.communicate.side_effect = [
            subprocess.TimeoutExpired("research-harness", 300),
            (b"", b""),
        ]
        with mock.patch.object(lab_cli.subprocess, "Popen", return_value=process), \
             mock.patch.object(lab_cli, "_read_harness_result", return_value=[{"stage": "local-v6"}]):
            records, code = lab_cli._harness_run(
                Path("/task/bin/pornaul"), Path("/task/results.jsonl"), "a" * 40,
                "0123456789abcdef0123", Path("/task/map.json"), 120, direction="a-to-b",
                invite_protocol="v6")
        self.assertEqual(code, 124)
        self.assertEqual(records, [{"stage": "local-v6"}])
        process.send_signal.assert_called_once_with(signal.SIGINT)
        self.assertEqual([call.kwargs["timeout"] for call in process.communicate.call_args_list], [180, 45])
        process.kill.assert_not_called()

    def test_local_v4_runner_accepts_production_120_second_window(self):
        argv = ["research_harness", "local-v4", "--binary", "/task/pornaul",
                "--results", "/task/result.jsonl", "--connect-timeout", "120"]
        with mock.patch.object(sys, "argv", argv), \
             mock.patch.object(research_harness, "local_v4_suite", return_value=0) as runner:
            self.assertEqual(research_harness.main(), 0)
        self.assertEqual(runner.call_args.args[0].connect_timeout, 120.0)

    def test_local_v7_runner_accepts_bounded_delayed_exchange_and_recorder(self):
        argv = ["research_harness", "local-v4", "--invite-protocol", "v7",
                "--binary", "/task/pornaul", "--results", "/task/result.jsonl",
                "--core-mode", "lab", "--core-launcher", "/task/launcher",
                "--invite-accept-delay-seconds", "300", "--nat-inspector-record"]
        with mock.patch.object(sys, "argv", argv), \
             mock.patch.object(research_harness, "local_v4_suite", return_value=0) as runner:
            self.assertEqual(research_harness.main(), 0)
        args = runner.call_args.args[0]
        self.assertEqual(args.invite_protocol, "v7")
        self.assertEqual(args.invite_accept_delay_seconds, 300)
        self.assertTrue(args.nat_inspector_record)

    def test_local_v7_runner_accepts_bounded_warm_recovery_controls(self):
        argv = ["research_harness", "local-v4", "--invite-protocol", "v7",
                "--binary", "/task/pornaul", "--results", "/task/result.jsonl",
                "--core-mode", "lab", "--core-launcher", "/task/launcher",
                "--warm-recovery", "--warm-generation-change"]
        with mock.patch.object(sys, "argv", argv), \
             mock.patch.object(research_harness, "local_v4_suite", return_value=0) as runner:
            self.assertEqual(research_harness.main(), 0)
        args = runner.call_args.args[0]
        self.assertTrue(args.warm_recovery)
        self.assertTrue(args.warm_generation_change)

    def test_local_v7_runner_accepts_repeated_recovery_and_long_session_controls(self):
        argv = ["research_harness", "local-v4", "--invite-protocol", "v7",
                "--binary", "/task/pornaul", "--results", "/task/result.jsonl",
                "--core-mode", "lab", "--core-launcher", "/task/launcher",
                "--direction", "a-to-b", "--warm-recovery", "--warm-recovery-cycles", "3",
                "--session-hold-seconds", "1500"]
        with mock.patch.object(sys, "argv", argv), \
             mock.patch.object(research_harness, "local_v4_suite", return_value=0) as runner:
            self.assertEqual(research_harness.main(), 0)
        args = runner.call_args.args[0]
        self.assertEqual(args.warm_recovery_cycles, 3)
        self.assertEqual(args.session_hold_seconds, 1500)

    def test_local_v7_runner_accepts_warm_fast_path_control(self):
        argv = ["research_harness", "local-v4", "--invite-protocol", "v7",
                "--binary", "/task/pornaul", "--results", "/task/result.jsonl",
                "--core-mode", "lab", "--core-launcher", "/task/launcher",
                "--warm-fast-path", "--warm-fast-path-delay-ms", "1100", "--direction", "a-to-b"]
        with mock.patch.object(sys, "argv", argv), \
             mock.patch.object(research_harness, "local_v4_suite", return_value=0) as runner:
            self.assertEqual(research_harness.main(), 0)
        args = runner.call_args.args[0]
        self.assertTrue(args.warm_fast_path)
        self.assertEqual(args.warm_fast_path_delay_ms, 1100)
        self.assertEqual(args.direction, "a-to-b")

    def test_warm_fast_path_result_classifies_core_setup_and_proof_failures(self):
        proof_failure = research_harness.HarnessError(
            "proof failed", "v7_session_failed", {"session_state": "proof failed"})
        self.assertEqual(research_harness.warm_fast_path_failure_status(proof_failure), "FAIL")
        self.assertEqual(research_harness.warm_fast_path_failure_status(
            research_harness.HarnessError("IPC unavailable", "daemon_unavailable")), "SETUP_FAILURE")
        self.assertEqual(research_harness.warm_fast_path_failure_status(
            research_harness.HarnessError("stage timeout", "warm_fast_path_stage_timeout")), "TIMEOUT")
        self.assertEqual(research_harness.warm_fast_path_failure_status(
            research_harness.HarnessError("unknown boundary", "unknown")), "INCONCLUSIVE")

    def test_delayed_accept_health_gate_checks_processes_and_ipc(self):
        processes = {name: mock.Mock() for name in ("a", "b")}
        for process in processes.values():
            process.poll.return_value = None
        harness = mock.Mock(processes=processes)
        research_harness.verify_delayed_accept_core_health(harness, ("a", "b"))
        self.assertEqual(harness.cli.call_count, 2)
        harness.cli.assert_any_call("a", ["status"], timeout=5)
        harness.cli.assert_any_call("b", ["status"], timeout=5)
        processes["b"].poll.return_value = 2
        with self.assertRaises(research_harness.HarnessError) as raised:
            research_harness.verify_delayed_accept_core_health(harness, ("a", "b"))
        self.assertEqual(raised.exception.code, "delayed_accept_core_process_exited")

    def test_predictive_observer_drop_control_is_bounded_and_deterministic(self):
        self.assertEqual(_parse_predictive_observer_drop_ports("3479,3482"), (3479, 3482))
        for invalid in ("", "3479,3479", "3477", "3478,3480,3482", "abc,3482"):
            with self.subTest(invalid=invalid), self.assertRaises(argparse.ArgumentTypeError):
                _parse_predictive_observer_drop_ports(invalid)

    def test_standard_core_binary_verification_requires_exact_clean_non_lab_build(self):
        with tempfile.TemporaryDirectory(prefix="prnl-standard-bin-") as directory:
            binary = Path(directory) / "pornaul"
            binary.write_bytes(b"owned test executable")
            binary.chmod(0o700)
            help_output = b"pornaul flags: -external-stun-provider <host:port>\n"
            metadata_output = (b"/tmp/pornaul: go1.25\n\tbuild\tvcs.revision=" + b"a" * 40
                              + b"\n\tbuild\tvcs.modified=false\n")
            with mock.patch("scripts.research_harness.subprocess.run", side_effect=[
                    subprocess.CompletedProcess([], 0, help_output),
                    subprocess.CompletedProcess([], 0, metadata_output)]):
                verify_standard_binary(binary, "a" * 40)

            with mock.patch("scripts.research_harness.subprocess.run", side_effect=[
                    subprocess.CompletedProcess([], 0, help_output),
                    subprocess.CompletedProcess([], 0, metadata_output.replace(b"modified=false", b"modified=true"))]):
                with self.assertRaises(HarnessError):
                    verify_standard_binary(binary, "a" * 40)

            with mock.patch("scripts.research_harness.subprocess.run", return_value=
                            subprocess.CompletedProcess([], 0, b"Pornaul laboratory build only")):
                with self.assertRaises(HarnessError):
                    verify_standard_binary(binary, "a" * 40)

            with self.assertRaises(HarnessError) as raised:
                verify_core_experiment_binary(binary, "a" * 40, lab_only_required=True)
            self.assertEqual(raised.exception.code, "lab_binary_required")

    def test_plain_udp_conntrack_summary_preserves_symbolic_original_and_reply_tuples(self):
        aliases = {"A_LAN": "10.64.11.2", "A_WAN": "8.8.8.21",
                   "B_LAN": "10.64.12.2", "B_WAN": "8.8.8.22"}
        snapshot = (
            "ipv4 2 udp 17 29 src=10.64.12.2 dst=8.8.8.21 sport=41102 dport=41101 "
            "[UNREPLIED] src=8.8.8.21 dst=8.8.8.22 sport=41101 dport=41102 "
            "[ASSURED] mark=0 zone=0 use=2\n"
        )
        result = summarize_udp_conntrack(snapshot, aliases, PORTS, "b")
        self.assertEqual(result["entry_count"], 1)
        entry = result["entries"][0]
        self.assertEqual(entry["original_tuple"], "B_LAN:41102->A_WAN:41101")
        self.assertEqual(entry["reply_tuple"], "A_WAN:41101->B_WAN:41102")
        self.assertTrue(entry["source_mapping_present"])
        self.assertNotIn("10.64.", repr(result))
        self.assertNotIn("8.8.8.", repr(result))

    def test_plain_udp_conntrack_unreplied_inbound_is_not_a_source_mapping(self):
        aliases = {"A_LAN": "10.64.11.2", "A_WAN": "8.8.8.21",
                   "B_LAN": "10.64.12.2", "B_WAN": "8.8.8.22"}
        snapshot = (
            "ipv4 2 udp 17 29 src=8.8.8.21 dst=8.8.8.22 sport=41101 dport=41102 "
            "[UNREPLIED] src=8.8.8.22 dst=8.8.8.21 sport=41102 dport=41101 "
            "[ASSURED] mark=0 zone=0 use=2\n"
        )
        result = summarize_udp_conntrack(snapshot, aliases, PORTS, "b")
        self.assertEqual(result["entry_count"], 1)
        self.assertFalse(result["entries"][0]["source_mapping_present"])

    def test_plain_udp_nft_trace_summary_keeps_hook_path_and_strips_addresses(self):
        trace = (
            'trace id 7 inet prnl_lab_udp_repro_trace prerouting packet: iif "lan0" '
            'ip saddr 10.64.12.2 ip daddr 8.8.8.21 udp sport 41102 dport 41101\n'
            'trace id 7 inet prnl_lab_filter forward rule iifname "lan0" oifname "wan0" accept '
            '(verdict accept)\n'
            'trace id 7 ip prnl_lab_ice_stable postrouting rule snat to 8.8.8.22:41102 '
            '(verdict continue)\n'
        )
        result = summarize_nft_trace(trace, "b")
        self.assertEqual(result["test_flow_count"], 1)
        self.assertTrue(result["forward_chain_seen"])
        self.assertTrue(result["snat_chain_seen"])
        self.assertEqual(result["flows"][0]["ingress"], "lan0")
        self.assertNotIn("10.64.", repr(result))
        self.assertNotIn("8.8.8.", repr(result))

    def test_plain_udp_sequence_is_bounded_and_uses_only_the_four_requested_orders(self):
        self.assertEqual([item["name"] for item in SEQUENCES],
                         ["simultaneous", "a-first-200ms", "b-first-200ms", "no-previous-inbound"])
        self.assertEqual(SEQUENCES[-1]["send"], {"a": False, "b": True})
        self.assertEqual(SEQUENCES[1]["offset_ms"], {"a": 0, "b": 200})

    def test_plain_udp_cleanup_deletes_only_present_task_lab_links(self):
        class FakeNetwork:
            host_ifaces = {"lo", "lab-ix", "e1h", "e2h", "w1x", "w2x"}
            links = {"lo", "lab-ix", "w1x", "w2x"}

            def assert_isolated_fabric(self):
                self.assert_link_scope()

            def assert_link_scope(self):
                if not self.links.issubset(self.host_ifaces):
                    raise LabError("unexpected link")

            def _run(self, argv):
                if argv == ["ip", "-j", "link", "show"]:
                    return json.dumps([{"ifname": name} for name in sorted(self.links)])
                if len(argv) == 4 and argv[:3] == ["ip", "link", "delete"]:
                    name = argv[3]
                    if name not in self.links:
                        raise LabError("link absent")
                    self.links.remove(name)
                    return ""
                raise AssertionError(argv)

        network = FakeNetwork()
        self.assertTrue(_delete_outer_lab_links(network))
        self.assertEqual(network.links, {"lo"})

    def test_ice_fixed_listener_mapping_reuses_exact_egress_only_profile(self):
        class FakeNetwork:
            calls = []

            def install_ice_stable_socket_mapping(self, endpoint, source_port):
                self.calls.append((endpoint, source_port))

        network = FakeNetwork()
        result = _install_prebound_ice_listener_mappings(network)
        self.assertEqual(network.calls, [("peer-a", PORTS["a"]), ("peer-b", PORTS["b"])])
        self.assertEqual(result["status"], "VERIFIED")
        self.assertTrue(result["egress_only"])
        self.assertFalse(result["inbound_exception"])

    def test_v4_tcp_relay_fixture_selects_only_task_local_tcp_entry(self):
        address = bootstrap_tcp_address({
            "listeningaddresses": [
                "/ip4/8.8.8.10/udp/49000/quic-v1",
                "/ip4/8.8.8.10/tcp/41000",
            ]
        }, "expected-peer")
        self.assertEqual(address, "/ip4/8.8.8.10/tcp/41000/p2p/expected-peer")

    def test_v4_wss_relay_selects_only_secure_sni_entry_and_requires_wss_listener(self):
        peer = "expected-peer"
        sni = "p" + base64.b32encode(hashlib.sha256(peer.encode("ascii")).digest()).decode("ascii").lower().rstrip("=") + ".p2p.invalid"
        snapshot = {"listeningaddresses": [
            "/ip4/8.8.8.10/tcp/41000",
            f"/ip4/8.8.8.10/tcp/443/tls/sni/{sni}/ws",
        ]}
        self.assertEqual(bootstrap_wss_address(snapshot, peer),
                         f"/ip4/8.8.8.10/tcp/443/tls/sni/{sni}/ws/p2p/{peer}")
        configured = verify_startup_config({
            "portmapping": {"mode": "disabled"}, "relay": {"mode": "enabled"},
            "stun": {"mode": "disabled"}, "holepunch": {"enabled": False},
            "externalstun": {"policy": {"mode": "disabled", "denyrussian": True}},
            "ListeningAddresses": [snapshot["listeningaddresses"][1]],
        }, "disabled", relay_mode="enabled", required_transports=("wss",))
        self.assertTrue(configured["wss_listener_active"])

    def test_wss_packet_evidence_requires_handshake_from_both_nat_sides(self):
        evidence = {"packet_evidence": {"captures": [
            {"side": side, "interface": "wan0", "tcp_service_syn_outbound_packets": 1,
             "tcp_service_syn_ack_inbound_packets": 1, "tcp_service_outbound_packets": 8,
             "tcp_service_inbound_packets": 8}
            for side in ("A", "B")
        ]}}
        self.assertEqual(lab_cli._wss_relay_packet_evidence(evidence)["status"], "PASS")
        evidence["packet_evidence"]["captures"].pop()
        self.assertEqual(lab_cli._wss_relay_packet_evidence(evidence)["status"], "INCONCLUSIVE")

    def test_udp_unavailable_core_run_requires_packet_capture(self):
        argv = ["lab.cli", "run", "--topology", "udp-unavailable", "--binary", "/tmp/lab",
                "--commit", "deceaa46045a0f56fbdb75b655870daf2cd36220", "--results", "/tmp/results",
                "--coordinator-relay"]
        with mock.patch.object(sys, "argv", argv), self.assertRaises(SystemExit) as result:
            lab_cli.main()
        self.assertEqual(result.exception.code, 2)

    def test_nat_nat_direct_coordinator_control_requires_explicit_coordinator_fixture(self):
        argv = ["lab.cli", "run", "--topology", "nat-nat", "--binary", "/tmp/lab",
                "--commit", "a" * 40, "--results", "/tmp/results", "--coordinator-direct-control"]
        with mock.patch.object(sys, "argv", argv), self.assertRaises(SystemExit) as result:
            lab_cli.main()
        self.assertEqual(result.exception.code, 2)

    def test_responder_first_ice_controller_requires_deferred_stable_mapping(self):
        argv = ["lab.cli", "ice-engine-run", "--test-binary", "/tmp/lab-test",
                "--topology", "nat-nat", "--responder-first"]
        with mock.patch.object(sys, "argv", argv), self.assertRaises(SystemExit) as result:
            lab_cli.main()
        self.assertEqual(result.exception.code, 2)

    def test_ice_check_start_order_requires_deferred_stable_mapping(self):
        argv = ["lab.cli", "ice-engine-run", "--test-binary", "/tmp/lab-test",
                "--topology", "nat-nat", "--check-start-order", "a-first"]
        with mock.patch.object(sys, "argv", argv), self.assertRaises(SystemExit) as result:
            lab_cli.main()
        self.assertEqual(result.exception.code, 2)

    def test_resource_budget_allows_sub_gib_memory_with_swap_and_low_pressure(self):
        allowed, reason = lab_cli.resource_budget_allowed({
            "task_temp_free_bytes": 8 * 1024**3,
            "memory_available_bytes": 768 * 1024**2,
            "swap_free_bytes": 4 * 1024**3,
            "memory_pressure": {"some_avg10": 0.2, "full_avg10": 0.1},
        })
        self.assertTrue(allowed)
        self.assertIsNone(reason)

    def test_resource_budget_stops_critical_memory_and_swap_pressure(self):
        allowed, reason = lab_cli.resource_budget_allowed({
            "task_temp_free_bytes": 8 * 1024**3,
            "memory_available_bytes": 240 * 1024**2,
            "swap_free_bytes": 256 * 1024**2,
            "memory_pressure": {"some_avg10": 4.0, "full_avg10": 4.0},
        })
        self.assertFalse(allowed)
        self.assertEqual(reason, "critically low available memory")

    def test_resource_budget_uses_swap_when_available_memory_is_low(self):
        allowed, reason = lab_cli.resource_budget_allowed({
            "task_temp_free_bytes": 8 * 1024**3,
            "memory_available_bytes": 400 * 1024**2,
            "swap_free_bytes": 768 * 1024**2,
            "memory_pressure": {"some_avg10": 0.2, "full_avg10": 0.1},
        })
        self.assertFalse(allowed)
        self.assertEqual(reason, "low available memory with less than 1 GiB swap free")

    def test_resource_budget_stops_sustained_full_memory_pressure(self):
        allowed, reason = lab_cli.resource_budget_allowed({
            "task_temp_free_bytes": 8 * 1024**3,
            "memory_available_bytes": 2 * 1024**3,
            "swap_free_bytes": 4 * 1024**3,
            "memory_pressure": {"some_avg10": 6.0, "full_avg10": 5.0},
        })
        self.assertFalse(allowed)
        self.assertEqual(reason, "sustained full memory pressure")

    def test_run_resource_policy_restores_standard_five_gib_floor(self):
        policy = lab_cli._run_resource_policy()
        self.assertEqual(policy["name"], "standard")
        self.assertEqual(policy["minimum_free_bytes"], 5 * 1024**3)
        self.assertEqual(policy["minimum_free_bytes"], lab_cli.MIN_FREE_BYTES)
        self.assertEqual(policy["warning_below_bytes"], None)
        self.assertEqual(policy["expected_artifact_reserve_bytes"], 0)

    def test_disk_warning_is_bounded_by_optional_policy_threshold(self):
        resources = {"task_temp_free_bytes": 4 * 1024**3}
        self.assertFalse(lab_cli._disk_warning(lab_cli._run_resource_policy(), resources))
        policy = {**lab_cli._run_resource_policy(), "warning_below_bytes": 5 * 1024**3}
        self.assertTrue(lab_cli._disk_warning(policy, resources))
        self.assertFalse(lab_cli._disk_warning(policy, {"task_temp_free_bytes": 5 * 1024**3}))
        self.assertFalse(lab_cli._disk_warning(policy, {}))

    def test_public_topology_skips_local_stun_observer(self):
        self.assertFalse(lab_cli._needs_local_stun_observer("public-public"))
        self.assertFalse(lab_cli._needs_local_stun_observer("no-route"))
        self.assertTrue(lab_cli._needs_local_stun_observer("nat-nat"))
        self.assertTrue(lab_cli._needs_local_stun_observer("nat-public"))

        class MapRecorder:
            def namespace_map(self, _path, _profiles, *, enable_stun=True, **_kwargs):
                self.enable_stun = enable_stun

        with tempfile.TemporaryDirectory() as directory:
            recorder = MapRecorder()
            lab_cli._write_profile_seed_map(
                recorder, Path(directory),
                enable_stun=lab_cli._needs_local_stun_observer("public-public"),
                invite_protocol="v4",
            )
        self.assertFalse(recorder.enable_stun)

    def test_one_sided_nat_profile_maps_stun_only_for_nat_participant(self):
        class MapRecorder:
            def namespace_map(self, _path, _profiles, *, enable_stun=True, stun_endpoints=None, **_kwargs):
                self.enable_stun = enable_stun
                self.stun_endpoints = stun_endpoints

        lab = MapRecorder()
        lab.nat_routers = {"peer-a": [object()]}
        with tempfile.TemporaryDirectory() as directory:
            lab_cli._write_profile_seed_map(
                lab, Path(directory), invite_protocol="v5", enable_stun=True,
            )
        self.assertTrue(lab.enable_stun)
        self.assertEqual(lab.stun_endpoints, {"peer-a"})

    def test_coordinator_relay_fixture_includes_direct_path_control(self):
        self.assertTrue(lab_cli._supports_coordinator_relay_fixture("public-public"))
        self.assertTrue(lab_cli._supports_coordinator_relay_fixture("nat-nat"))
        self.assertFalse(lab_cli._supports_coordinator_relay_fixture("nat-public"))
        self.assertTrue(lab_cli._coordinator_direct_control("public-public"))
        self.assertFalse(lab_cli._coordinator_direct_control("nat-nat"))
        self.assertTrue(lab_cli._coordinator_direct_control("nat-nat", requested=True))
        self.assertFalse(lab_cli._coordinator_direct_control("nat-public"))
        self.assertFalse(lab_cli._coordinator_direct_control("nat-nat-single-double", requested=True))

    def test_coordinator_direct_control_is_forwarded_to_lab_runner(self):
        process = mock.Mock()
        process.communicate.return_value = (b"", b"")
        process.returncode = 0
        with mock.patch.object(lab_cli.subprocess, "Popen", return_value=process) as popen, \
             mock.patch.object(lab_cli, "_read_harness_result", return_value=[]):
            lab_cli._harness_run(Path("pornaul-lab"), Path("results.jsonl"), "a" * 40,
                                 "run-id", Path("namespace-map.json"), 30,
                                 coordinator_relay=True, coordinator_direct_control=True,
                                 invite_protocol="v4")
        command = popen.call_args.args[0]
        self.assertIn("--three-core-relay", command)
        self.assertIn("--coordinator-direct-control", command)

    def test_one_sided_pcp_gateway_side_is_forwarded_to_v7_runner(self):
        process = mock.Mock()
        process.communicate.return_value = (b"", b"")
        process.returncode = 0
        with mock.patch.object(lab_cli.subprocess, "Popen", return_value=process) as popen, \
             mock.patch.object(lab_cli, "_read_harness_result", return_value=[]):
            lab_cli._harness_run(Path("pornaul"), Path("results.jsonl"), "a" * 40,
                                 "run-id", Path("namespace-map.json"), 30,
                                 invite_protocol="v7", pcp_gateway_mode="supported",
                                 pcp_gateway_side="b", pcp_gateway_layer="inner")
        command = popen.call_args.args[0]
        self.assertIn("--pcp-gateway-side", command)
        self.assertEqual(command[command.index("--pcp-gateway-side") + 1], "b")
        self.assertIn("--pcp-gateway-layer", command)
        self.assertEqual(command[command.index("--pcp-gateway-layer") + 1], "inner")

    def test_pcp_gateway_endpoint_selection_is_task_nat_scoped(self):
        network = NamespaceLab.__new__(NamespaceLab)
        network.nat_routers = {"peer-b": ["r20", "r21"]}
        self.assertEqual(lab_cli._pcp_gateway_endpoints(network, "b"), ["peer-b"])
        self.assertEqual(lab_cli._pcp_gateway_endpoints(network, "a"), [])
        self.assertEqual(lab_cli._pcp_gateway_endpoints(network, "both"), ["peer-b"])

    def test_public_coordinator_uses_distinct_isolated_ix_interface(self):
        lab = NamespaceLab.__new__(NamespaceLab)
        lab.endpoint_ips = {}
        lab.endpoint_public_ips = {}
        with mock.patch.object(lab, "add_namespace", return_value=1234), \
             mock.patch.object(lab, "_veth") as veth:
            self.assertEqual(lab.add_public_device("coordinator", "8.8.8.10/24"), 1234)
        veth.assert_called_once_with("ix-c", "tmp-c", "coordinator", "eth0", "8.8.8.10/24", bridge=True)
        self.assertEqual(lab.endpoint_ips["coordinator"], "8.8.8.10")
        self.assertEqual(lab.endpoint_public_ips["coordinator"], "8.8.8.10")

    def test_dial_trace_summary_keeps_plan_and_observation_distinct_and_omits_raw_values(self):
        with tempfile.TemporaryDirectory() as directory:
            work = Path(directory)
            config = work / "config"
            config.mkdir(mode=0o700)
            path = config / "participant.dial-trace.jsonl"
            records = [
                {"schema": "prnl-connectivity-trace-v1", "sequence": 1, "elapsed_ms": 0,
                 "profile_ref": "participant-a", "role": "invite-initiator", "event": "trace_started"},
                {"schema": "prnl-connectivity-trace-v1", "sequence": 2, "elapsed_ms": 4,
                 "profile_ref": "participant-a", "role": "invite-initiator",
                 "event": "host_connect_requested", "request_ref": "request-1", "source": "recovery",
                 "peer_ref": "peer-1", "candidate_count": 1,
                 "candidate_order_kind": "PRNL_input_order_only",
                 "candidates": [{"candidate_index": 0, "endpoint_ref": "endpoint-1",
                                 "transport": "quic", "address_family": "ipv4"}],
                 "raw_peer_id": "12D3KooW-example", "raw_address": "/ip4/203.0.113.9/udp/40000/quic-v1"},
                {"schema": "prnl-connectivity-trace-v1", "sequence": 3, "elapsed_ms": 10,
                 "profile_ref": "participant-a", "role": "invite-initiator",
                 "event": "address_dial_failure_completed", "endpoint_ref": "endpoint-1",
                 "transport": "quic", "address_family": "ipv4", "error_category": "deadline",
                 "event_semantics": "completed callback"},
                {"schema": "prnl-connectivity-trace-v1", "sequence": 4, "elapsed_ms": 11,
                 "profile_ref": "participant-a", "role": "invite-initiator",
                 "event": "host_connect_completed", "request_ref": "request-1", "source": "recovery",
                 "peer_ref": "peer-1", "outcome": "deadline", "error_category": "deadline",
                 "duration_ms": 7, "raw_error": "private error"},
            ]
            path.write_text("".join(json.dumps(item) + "\n" for item in records), encoding="utf-8")
            path.chmod(0o600)
            summary = _summarize_dial_traces(work)
        self.assertEqual(summary["status"], "PASS")
        self.assertEqual(summary["cores"][0]["host_connect_requests"][0]["candidate_order_kind"],
                         "PRNL_input_order_only")
        self.assertEqual(summary["cores"][0]["address_dial_failures_completion_order"][0]["endpoint_ref"],
                         "endpoint-1")
        self.assertEqual(summary["cores"][0]["host_connect_completions"][0]["source"], "recovery")
        self.assertEqual(summary["cores"][0]["host_connect_completions"][0]["outcome"], "deadline")
        self.assertNotIn("private error", repr(summary))
        self.assertNotIn("12D3KooW-example", repr(summary))
        self.assertNotIn("203.0.113.9", repr(summary))
        self.assertIn("callback completion", summary["native_hook_limit"])
        self.assertEqual(summary["warm_state_recovery_evidence"]["status"], "NOT_CONFIRMED")

    def test_warm_recovery_trace_requires_controlled_disconnect_and_post_close_direct_paths(self):
        with tempfile.TemporaryDirectory() as directory:
            work = Path(directory)
            config = work / "config"
            config.mkdir(mode=0o700)
            traces = {
                "a": [
                    ("trace_started", {}),
                    ("peer_disconnect_requested", {"sequence": 2, "peer_ref": "peer-1"}),
                    ("peer_disconnected", {"sequence": 3, "peer_ref": "peer-1"}),
                    ("host_connect_requested", {"sequence": 4, "source": "recovery", "peer_ref": "peer-1"}),
                    ("authenticated_connection", {
                        "sequence": 5, "peer_ref": "peer-1", "authenticated": True,
                        "connection_type": "direct", "transport": "tcp", "remote_endpoint_ref": "endpoint-2",
                    }),
                ],
                "b": [
                    ("trace_started", {}),
                    ("peer_disconnected", {"sequence": 2, "peer_ref": "peer-1"}),
                    ("authenticated_connection", {
                        "sequence": 3, "peer_ref": "peer-1", "authenticated": True,
                        "connection_type": "direct", "transport": "tcp", "remote_endpoint_ref": "endpoint-1",
                    }),
                ],
            }
            for side, events in traces.items():
                path = config / f"{side}.dial-trace.jsonl"
                records = []
                for sequence, (event, fields) in enumerate(events, start=1):
                    records.append({
                        "schema": "prnl-connectivity-trace-v1", "sequence": fields.pop("sequence", sequence),
                        "elapsed_ms": sequence * 10, "profile_ref": f"participant-{side}",
                        "role": "invite-initiator" if side == "a" else "invite-responder",
                        "event": event, **fields,
                    })
                path.write_text("".join(json.dumps(item) + "\n" for item in records), encoding="utf-8")
                path.chmod(0o600)
            summary = _summarize_dial_traces(work)
        evidence = summary["warm_state_recovery_evidence"]
        self.assertEqual(evidence["status"], "PASS")
        self.assertTrue(evidence["controlled_disconnect_requested_and_observed"])
        self.assertEqual(len(evidence["cores"]), 2)
        self.assertTrue(all(item["authenticated_direct_reconnections_after_disconnect"]
                            for item in evidence["cores"]))
        self.assertEqual(evidence["cores"][0]["recovery_connect_requests_after_disconnect"], 1)

    def test_standard_core_warm_recovery_accepts_complete_bounded_ipc_cycle_events(self):
        records = [{"stage": "warm-recovery.cycle", "status": "PASS", "cycle": cycle}
                   for cycle in (1, 2, 3)]
        records.append({"stage": "warm-recovery.result", "status": "PASS", "cycle_count": 3})
        self.assertTrue(lab_cli._warm_recovery_event_status(records, 3))
        self.assertFalse(lab_cli._warm_recovery_event_status(records[:-1], 3))
        self.assertFalse(lab_cli._warm_recovery_event_status(records, 2))

    def test_packet_capture_summary_is_bounded_and_redacts_addresses(self):
        ethernet = (b"\x00" * 12) + b"\x08\x00"
        ip_header = bytearray(20)
        ip_header[0] = 0x45
        ip_header[2:4] = (28).to_bytes(2, "big")
        ip_header[8] = 64
        ip_header[9] = 17
        ip_header[12:16] = bytes((8, 8, 8, 21))
        ip_header[16:20] = bytes((8, 8, 8, 22))
        udp = struct.pack("!HHHH", 51000, 3478, 8, 0)
        packet = ethernet + bytes(ip_header) + udp
        udp_application = struct.pack("!HHHH", 51000, 51001, 8, 0)
        application_packet = ethernet + bytes(ip_header) + udp_application
        header = b"\xd4\xc3\xb2\xa1" + struct.pack("<HHIIII", 2, 4, 0, 0, 65535, 1)
        record = (struct.pack("<IIII", 0, 0, len(packet), len(packet)) + packet
                  + struct.pack("<IIII", 0, 1, len(application_packet), len(application_packet))
                  + application_packet)
        with tempfile.TemporaryDirectory() as directory:
            path = Path(directory) / "private.pcap"
            path.write_bytes(header + record)
            result = _summarize_pcap(path, {"8.8.8.21"}, "wan0")
        self.assertEqual(result["status"], "PASS")
        self.assertEqual(result["udp_stun_packets"], 1)
        self.assertEqual(result["udp_outbound_packets"], 2)
        self.assertEqual(result["distinct_wan_udp_source_ports"], 1)
        self.assertNotIn("8.8.8.21", repr(result))

    def test_empty_packet_capture_is_inconclusive_not_pass(self):
        header = b"\xd4\xc3\xb2\xa1" + struct.pack("<HHIIII", 2, 4, 0, 0, 65535, 1)
        with tempfile.TemporaryDirectory() as directory:
            path = Path(directory) / "empty.pcap"
            path.write_bytes(header)
            result = _summarize_pcap(path, {"8.8.8.21"}, "wan0")
        self.assertEqual(result["status"], "INCONCLUSIVE")
        self.assertEqual(result["reason"], "capture_empty")

    def test_incomplete_packet_capture_does_not_fail_process_cleanup(self):
        network = NamespaceLab.__new__(NamespaceLab)
        network.packet_captures = {"owned-capture": object()}
        network.workers = {}
        network.holders = {}
        with mock.patch.object(network, "stop_packet_captures", return_value={"status": "INCONCLUSIVE"}):
            self.assertTrue(network.cleanup())

    def test_packet_capture_distinguishes_peer_tcp_simultaneous_open_from_syn_ack(self):
        ethernet = (b"\x00" * 12) + b"\x08\x00"

        def tcp_packet(source, destination, flags):
            ip_header = bytearray(20)
            ip_header[0] = 0x45
            ip_header[2:4] = (40).to_bytes(2, "big")
            ip_header[8] = 64
            ip_header[9] = 6
            ip_header[12:16] = bytes(source)
            ip_header[16:20] = bytes(destination)
            tcp = struct.pack("!HHIIHHHH", 51000, 52000, 0, 0, (5 << 12) | flags, 8192, 0, 0)
            return ethernet + bytes(ip_header) + tcp

        packets = (tcp_packet((8, 8, 8, 21), (8, 8, 8, 22), 0x02)
                   + tcp_packet((8, 8, 8, 22), (8, 8, 8, 21), 0x12))
        header = b"\xd4\xc3\xb2\xa1" + struct.pack("<HHIIII", 2, 4, 0, 0, 65535, 1)
        records = b"".join(struct.pack("<IIII", 0, index, 54, 54) + packets[index * 54:(index + 1) * 54]
                            for index in range(2))
        with tempfile.TemporaryDirectory() as directory:
            path = Path(directory) / "tcp.pcap"
            path.write_bytes(header + records)
            result = _summarize_pcap(path, {"8.8.8.21"}, "wan0", {"8.8.8.21"}, {"8.8.8.22"})
        self.assertEqual(result["tcp_peer_syn_outbound_packets"], 1)
        self.assertEqual(result["tcp_peer_syn_ack_inbound_packets"], 1)
        self.assertNotIn("8.8.8.22", repr(result))

    def test_packet_capture_identifies_ice_checks_without_exposing_addresses(self):
        ethernet = (b"\x00" * 12) + b"\x08\x00"
        stun_message = struct.pack("!HHI", 0x0001, 0, 0x2112A442) + (b"\x01" * 12)

        def udp_packet(source_port, payload=stun_message):
            udp = struct.pack("!HHHH", source_port, 51001, 8 + len(payload), 0) + payload
            ip_header = bytearray(20)
            ip_header[0] = 0x45
            ip_header[2:4] = (20 + len(udp)).to_bytes(2, "big")
            ip_header[8] = 64
            ip_header[9] = 17
            ip_header[12:16] = bytes((8, 8, 8, 21))
            ip_header[16:20] = bytes((8, 8, 8, 22))
            return ethernet + bytes(ip_header) + udp

        header = b"\xd4\xc3\xb2\xa1" + struct.pack("<HHIIII", 2, 4, 0, 0, 65535, 1)
        records = b"".join(
            struct.pack("<IIII", 0, index, len(packet), len(packet)) + packet
            for index, packet in enumerate((udp_packet(41001), udp_packet(50001),
                                            udp_packet(41001, b"not-stun")))
        )
        with tempfile.TemporaryDirectory() as directory:
            path = Path(directory) / "ice.pcap"
            path.write_bytes(header + records)
            result = _summarize_pcap(path, {"8.8.8.21"}, "wan0", peer_addresses={"8.8.8.22"},
                                     peer_candidate_port=51001, observed_candidate_port=50001)
        self.assertEqual(result["udp_ice_check_packets"], 2)
        self.assertEqual(result["udp_peer_candidate_outbound_packets"], 3)
        self.assertEqual(result["udp_peer_candidate_inbound_packets"], 0)
        self.assertEqual(result["udp_peer_candidate_source_port_matches"], 1)
        self.assertEqual(result["udp_peer_candidate_source_port_mismatches"], 2)
        self.assertEqual(result["udp_peer_candidate_stun_outbound_packets"], 2)
        self.assertEqual(result["udp_peer_candidate_stun_source_port_mismatches"], 1)
        self.assertEqual(result["udp_peer_candidate_application_outbound_packets"], 1)
        self.assertEqual(result["udp_peer_candidate_application_source_port_matches"], 0)
        self.assertEqual(result["udp_peer_candidate_application_source_port_mismatches"], 1)
        self.assertNotIn("8.8.8.22", repr(result))

    def test_packet_capture_correlates_exact_peer_candidate_wan_tuples(self):
        ethernet = (b"\x00" * 12) + b"\x08\x00"

        def udp_packet(source, destination, source_port, destination_port):
            udp = struct.pack("!HHHH", source_port, destination_port, 8, 0)
            ip_header = bytearray(20)
            ip_header[0] = 0x45
            ip_header[2:4] = (20 + len(udp)).to_bytes(2, "big")
            ip_header[8] = 64
            ip_header[9] = 17
            ip_header[12:16] = bytes(source)
            ip_header[16:20] = bytes(destination)
            return ethernet + bytes(ip_header) + udp

        local_public = (8, 8, 8, 21)
        remote_public = (8, 8, 8, 22)
        packets = (
            udp_packet(local_public, remote_public, 50001, 51002),
            udp_packet(remote_public, local_public, 51002, 50001),
            udp_packet(local_public, remote_public, 50002, 51002),
            udp_packet(remote_public, local_public, 51002, 50002),
            udp_packet(local_public, remote_public, 3478, 51002),
            udp_packet(remote_public, local_public, 51002, 3478),
        )
        header = b"\xd4\xc3\xb2\xa1" + struct.pack("<HHIIII", 2, 4, 0, 0, 65535, 1)
        records = b"".join(
            struct.pack("<IIII", 0, index, len(packet), len(packet)) + packet
            for index, packet in enumerate(packets)
        )
        with tempfile.TemporaryDirectory() as directory:
            path = Path(directory) / "peer-tuples.pcap"
            path.write_bytes(header + records)
            result = _summarize_pcap(
                path, {"8.8.8.21"}, "wan0", {"8.8.8.21"}, {"8.8.8.22"},
                peer_candidate_port=51002, observed_candidate_port=50001,
            )
        self.assertEqual(result["udp_peer_candidate_tuple_outbound_packets"], 2)
        self.assertEqual(result["udp_peer_candidate_tuple_outbound_source_address_matches"], 2)
        self.assertEqual(result["udp_peer_candidate_tuple_outbound_source_port_matches"], 1)
        self.assertEqual(result["udp_peer_candidate_tuple_outbound_exact"], 1)
        self.assertEqual(result["udp_peer_candidate_tuple_inbound_packets"], 2)
        self.assertEqual(result["udp_peer_candidate_tuple_inbound_destination_address_matches"], 2)
        self.assertEqual(result["udp_peer_candidate_tuple_inbound_destination_port_matches"], 1)
        self.assertEqual(result["udp_peer_candidate_tuple_inbound_exact"], 1)
        self.assertNotIn("8.8.8.21", repr(result))
        self.assertNotIn("8.8.8.22", repr(result))

    def test_packet_capture_records_only_first_candidate_binding_request_time(self):
        ethernet = (b"\x00" * 12) + b"\x08\x00"
        request = struct.pack("!HHI", 0x0001, 0, 0x2112A442) + (b"\x01" * 12)
        success = struct.pack("!HHI", 0x0101, 0, 0x2112A442) + (b"\x02" * 12)

        def packet(payload):
            udp = struct.pack("!HHHH", 50001, 51002, 8 + len(payload), 0) + payload
            ip_header = bytearray(20)
            ip_header[0] = 0x45
            ip_header[2:4] = (20 + len(udp)).to_bytes(2, "big")
            ip_header[8] = 64
            ip_header[9] = 17
            ip_header[12:16] = bytes((8, 8, 8, 21))
            ip_header[16:20] = bytes((8, 8, 8, 22))
            return ethernet + bytes(ip_header) + udp

        records = b"".join(
            struct.pack("<IIII", 100, fraction, len(value), len(value)) + value
            for fraction, value in ((50, packet(success)), (100, packet(request)))
        )
        header = b"\xd4\xc3\xb2\xa1" + struct.pack("<HHIIII", 2, 4, 0, 0, 65535, 1)
        with tempfile.TemporaryDirectory() as directory:
            path = Path(directory) / "first-check.pcap"
            path.write_bytes(header + records)
            result = _summarize_pcap(path, {"8.8.8.21"}, "wan0", peer_addresses={"8.8.8.22"},
                                     peer_candidate_port=51002, observed_candidate_port=50001)
        self.assertEqual(result["_first_peer_binding_request_epoch_us"], 100000100)
        self.assertNotIn("8.8.8.22", repr(result))

    def test_first_binding_order_is_relative_and_strips_raw_timestamps(self):
        captures = [
            {"side": "A", "interface": "wan0", "_first_peer_binding_request_epoch_us": 20_250_000},
            {"side": "B", "interface": "wan0", "_first_peer_binding_request_epoch_us": 20_100_000},
            {"side": "A", "interface": "lan0", "_first_peer_binding_request_epoch_us": None},
        ]
        result = _first_peer_binding_request_order(captures)
        self.assertEqual(result, {
            "status": "PASS", "first_side": "B", "second_side": "A",
            "first_to_second_delta_us": 150_000, "observed_sides": ["B", "A"],
        })
        self.assertNotIn("_first_peer_binding_request_epoch_us", repr(captures))

    def test_packet_capture_counts_only_wss_service_handshake_without_addresses(self):
        ethernet = (b"\x00" * 12) + b"\x08\x00"

        def tcp_packet(source, destination, source_port, destination_port, flags):
            ip_header = bytearray(20)
            ip_header[0] = 0x45
            ip_header[2:4] = (40).to_bytes(2, "big")
            ip_header[8] = 64
            ip_header[9] = 6
            ip_header[12:16] = bytes(source)
            ip_header[16:20] = bytes(destination)
            tcp = struct.pack("!HHIIHHHH", source_port, destination_port, 0, 0,
                              (5 << 12) | flags, 8192, 0, 0)
            return ethernet + bytes(ip_header) + tcp

        packets = (tcp_packet((8, 8, 8, 21), (8, 8, 8, 10), 51000, 443, 0x02)
                   + tcp_packet((8, 8, 8, 10), (8, 8, 8, 21), 443, 51000, 0x12))
        header = b"\xd4\xc3\xb2\xa1" + struct.pack("<HHIIII", 2, 4, 0, 0, 65535, 1)
        records = b"".join(struct.pack("<IIII", 0, index, 54, 54) + packets[index * 54:(index + 1) * 54]
                            for index in range(2))
        with tempfile.TemporaryDirectory() as directory:
            path = Path(directory) / "wss.pcap"
            path.write_bytes(header + records)
            result = _summarize_pcap(path, {"8.8.8.21"}, "wan0", {"8.8.8.21"},
                                     service_addresses={"8.8.8.10"}, service_ports={443})
        self.assertEqual(result["tcp_service_syn_outbound_packets"], 1)
        self.assertEqual(result["tcp_service_syn_ack_inbound_packets"], 1)
        self.assertNotIn("8.8.8.10", repr(result))

    def test_conntrack_summary_reports_mapping_and_reply_state_without_tuples(self):
        snapshot = "\n".join((
            "ipv4 2 udp 17 29 src=10.64.1.2 dst=8.8.8.22 sport=51000 dport=3478 "
            "src=8.8.8.22 dst=8.8.8.21 sport=3478 dport=40000 [UNREPLIED]",
            "ipv4 2 udp 17 29 src=10.64.1.2 dst=8.8.8.22 sport=51000 dport=51001 "
            "src=8.8.8.22 dst=8.8.8.21 sport=51001 dport=40001 [ASSURED]",
        ))
        result = _summarize_conntrack(snapshot)
        self.assertEqual(result["status"], "PASS")
        self.assertEqual(result["udp_entries"], 2)
        self.assertEqual(result["udp_unreplied_entries"], 1)
        self.assertEqual(result["udp_assured_entries"], 1)
        self.assertEqual(result["distinct_udp_external_mapping_ports"], 2)
        self.assertEqual(result["local_sockets_with_multiple_external_ports"], 1)
        self.assertEqual(result["udp_entries_with_source_port_preserved"], 0)
        self.assertEqual(result["udp_entries_with_source_port_remapped"], 2)
        self.assertNotIn("10.64.1.2", repr(result))

    def test_conntrack_summary_counts_source_port_preservation_without_retaining_tuples(self):
        snapshot = "\n".join((
            "ipv4 2 udp 17 29 src=10.64.1.2 dst=8.8.8.22 sport=51000 dport=3478 "
            "src=8.8.8.22 dst=8.8.8.21 sport=3478 dport=51000 [ASSURED]",
            "ipv4 2 udp 17 29 src=10.64.1.2 dst=8.8.8.22 sport=51000 dport=51001 "
            "src=8.8.8.22 dst=8.8.8.21 sport=51001 dport=51000 [ASSURED]",
        ))
        result = _summarize_conntrack(snapshot, observed_candidate_port=51000,
                                      peer_public_ip="8.8.8.22", peer_candidate_port=51001)
        self.assertEqual(result["udp_entries_with_source_port_preserved"], 2)
        self.assertEqual(result["udp_entries_with_source_port_remapped"], 0)
        self.assertEqual(result["peer_candidate_mapping_tuples"], 1)
        self.assertEqual(result["peer_ip_udp_tuples"], 2)
        self.assertEqual(result["peer_ip_stun_port_tuples"], 1)
        self.assertEqual(result["peer_ip_candidate_port_tuples"], 1)
        self.assertEqual(result["peer_ip_other_candidate_port_tuples"], 0)
        self.assertNotIn("8.8.8.22", repr(result))

    def test_core_stable_mapping_profile_preserves_dynamic_source_port_without_inbound_rule(self):
        lab = NamespaceLab.__new__(NamespaceLab)
        lab.nat_routers = {"peer-a": ["r10"], "peer-b": ["r20"]}
        lab.endpoint_ips = {"peer-a": "10.64.11.2", "peer-b": "10.64.12.2"}
        lab.endpoint_public_ips = {"peer-a": "8.8.8.21", "peer-b": "8.8.8.22"}
        scripts = {}

        def fake_ns(router, args, *, input_text=None, timeout=5.0):
            if args[:3] == ["nft", "-f", "-"]:
                scripts[router] = input_text
                return ""
            if args[1:4] == ["list", "table", "ip"] and args[-1] == "prnl_lab_ice_stable":
                return "table ip prnl_lab_ice_stable { chain postrouting { type nat hook postrouting; } }"
            if args[1:4] == ["list", "table", "ip"] and args[-1] == "prnl_lab_nat":
                return "table ip prnl_lab_nat { chain postrouting { masquerade } }"
            if args[-2:] == ["prnl_lab_filter", "forward"]:
                return ('chain forward { policy drop; ct state established,related accept; '
                        'iifname "lan0" oifname "wan0" accept; }')
            raise AssertionError(args)

        lab._ns = fake_ns
        result = lab.install_ice_stable_mapping()
        self.assertEqual(result["status"], "CONFIGURED")
        self.assertTrue(result["inbound_static_mapping"] is False)
        self.assertTrue(all("chain postrouting" in script and "snat to" not in script
                            for script in scripts.values()))
        self.assertTrue(all("prerouting" not in script and "dnat" not in script
                            for script in scripts.values()))
        self.assertEqual(lab.snapshot_ice_stable_mapping()["status"], "INCONCLUSIVE")

    def test_nat62_fixed_mapping_is_preinstalled_egress_only_and_port_bound(self):
        lab = NamespaceLab.__new__(NamespaceLab)
        lab.nat_routers = {"peer-a": ["r10"], "peer-b": ["r20"]}
        lab.endpoint_ips = {"peer-a": "10.64.11.2", "peer-b": "10.64.12.2"}
        lab.endpoint_public_ips = {"peer-a": "8.8.8.21", "peer-b": "8.8.8.22"}
        rules = {}
        meter_rules = {}
        postrouting_meter_rules = {}

        def fake_ns(router, args, *, input_text=None, timeout=5.0):
            if args[:3] == ["nft", "-f", "-"]:
                rules[router] = input_text
                return ""
            if args[:3] == ["nft", "insert", "rule"]:
                if args[3:6] == ["ip", "prnl_lab_ice_stable", "postrouting"]:
                    postrouting_meter_rules[router] = args
                else:
                    meter_rules[router] = args
                return ""
            if args[:4] == ["nft", "-a", "list", "chain"]:
                if args[-2:] == ["prnl_lab_ice_stable", "postrouting"]:
                    side = "a" if router == "r10" else "b"
                    endpoint = "peer-" + side
                    remote = "peer-b" if side == "a" else "peer-a"
                    port = LAB_ICE_FIXED_QUIC_PORTS[side]
                    remote_port = LAB_ICE_FIXED_QUIC_PORTS[remote[-1]]
                    source = lab.endpoint_ips[endpoint]
                    public = lab.endpoint_public_ips[endpoint]
                    meter = (f' oifname "wan0" ip saddr {source} ip daddr '
                             f'{lab.endpoint_public_ips[remote]} udp sport {port} '
                             f'udp dport {remote_port} counter packets 0 bytes 0 handle 6;')
                    snat = (f' oifname "wan0" ip saddr {source} ip protocol udp '
                            f'udp sport {port} counter packets 0 bytes 0 snat to '
                            f'{public}:{port} persistent handle 7;')
                    return "chain postrouting {\n" + (meter + "\n" if router in postrouting_meter_rules else "") + snat + "\n}"
                return ('chain forward { policy drop; ct state established,related accept handle 4; '
                        'iifname "lan0" oifname "wan0" accept handle 5; '
                        + (" ".join(meter_rules[router]) + " counter packets 0 bytes 0 accept;"
                           if router in meter_rules else "") + " }")
            if args[1:4] == ["list", "table", "ip"] and args[-1] == "prnl_lab_ice_stable":
                return rules[router]
            if args[1:4] == ["list", "table", "ip"] and args[-1] == "prnl_lab_nat":
                return "table ip prnl_lab_nat { chain postrouting { masquerade } }"
            if args[-2:] == ["prnl_lab_filter", "forward"]:
                return ('chain forward { policy drop; ct state established,related accept; '
                        'iifname "lan0" oifname "wan0" accept; }')
            raise AssertionError(args)

        lab._ns = fake_ns
        result = lab.install_ice_nat62_fixed_mapping()
        self.assertEqual(result["status"], "VERIFIED")
        for side, router in (("a", "r10"), ("b", "r20")):
            port = LAB_ICE_FIXED_QUIC_PORTS[side]
            self.assertIn(f"udp sport {port}", rules[router])
            self.assertIn(f"snat to {lab.endpoint_public_ips['peer-' + side]}:{port} persistent", rules[router])
            self.assertNotIn("prerouting", rules[router])
            self.assertNotIn("dnat", rules[router])
            self.assertIn("insert", meter_rules[router])
            self.assertIn(lab.endpoint_public_ips["peer-b" if side == "a" else "peer-a"], meter_rules[router])
            self.assertIn("counter", meter_rules[router])
            self.assertIn("accept", meter_rules[router])
            self.assertIn("insert", postrouting_meter_rules[router])
            self.assertIn("counter", postrouting_meter_rules[router])
            self.assertNotIn("accept", postrouting_meter_rules[router])
            self.assertIn("udp", postrouting_meter_rules[router])

    def test_nat62_peer_forward_counter_returns_only_sanitized_counts(self):
        lab = NamespaceLab.__new__(NamespaceLab)
        lab.nat_routers = {"peer-a": ["r10"], "peer-b": ["r20"]}
        lab.endpoint_public_ips = {"peer-a": "8.8.8.21", "peer-b": "8.8.8.22"}

        def fake_ns(router, args, **_kwargs):
            if args[:4] == ["nft", "-a", "list", "chain"]:
                remote = "8.8.8.22" if router == "r10" else "8.8.8.21"
                remote_port = LAB_ICE_FIXED_QUIC_PORTS["b" if router == "r10" else "a"]
                return (f'ip daddr {remote} udp dport {remote_port} counter packets '
                        f'{7 if router == "r10" else 3} bytes 100 accept handle 42')
            raise AssertionError(args)

        lab._ns = fake_ns
        result = lab.snapshot_ice_nat62_peer_forward_counters()
        self.assertEqual(result["status"], "PASS")
        self.assertEqual(result["packets_by_side"], {"a": 7, "b": 3})
        self.assertNotIn("8.8.8.", repr(result))

    def test_nat62_peer_postrouting_counter_returns_only_sanitized_counts(self):
        lab = NamespaceLab.__new__(NamespaceLab)
        lab.nat_routers = {"peer-a": ["r10"], "peer-b": ["r20"]}
        lab.endpoint_public_ips = {"peer-a": "8.8.8.21", "peer-b": "8.8.8.22"}

        def fake_ns(router, args, **_kwargs):
            if args[:4] == ["nft", "-a", "list", "chain"]:
                if router == "r10":
                    return ("ip saddr 10.64.11.2 ip daddr 8.8.8.22 udp sport 41101 "
                            "udp dport 41102 counter packets 5 bytes 100 handle 6")
                return ("ip saddr 10.64.12.2 ip daddr 8.8.8.21 udp sport 41102 "
                        "udp dport 41101 counter packets 2 bytes 40 handle 6")
            raise AssertionError(args)

        lab._ns = fake_ns
        result = lab.snapshot_ice_nat62_peer_postrouting_counters()
        self.assertEqual(result["status"], "PASS")
        self.assertEqual(result["packets_by_side"], {"a": 5, "b": 2})
        self.assertNotIn("8.8.8.", repr(result))

    def test_v5_peer_flow_counter_snapshot_is_sanitized(self):
        lab = NamespaceLab.__new__(NamespaceLab)
        lab.nat_routers = {"peer-a": ["r10"], "peer-b": ["r20"]}

        def fake_ns(router, args, **_kwargs):
            marker = ("prnl-v5-peer-forward-observer" if "forward" in args else
                      "prnl-v5-peer-postrouting-observer")
            packets = 20 if router == "r10" else 0
            return f'counter packets {packets} bytes 320 comment "{marker}"'

        lab._ns = fake_ns
        result = lab.snapshot_v5_peer_flow_counters()
        self.assertEqual(result["status"], "PASS")
        self.assertEqual(result["forward_packets_by_side"], {"a": 20, "b": 0})
        self.assertEqual(result["pre_snat_packets_by_side"], {"a": 20, "b": 0})
        self.assertNotIn("8.8.8.", repr(result))

    def test_fixed_mapping_egress_summary_reports_sanitized_deltas(self):
        before = {"status": "PASS", "by_side": {
            "a": {"wan_tx_packets": 10, "wan_tx_dropped": 1},
            "b": {"wan_tx_packets": 20, "wan_tx_dropped": 0}}}
        after = {"status": "PASS", "by_side": {
            "a": {"wan_tx_packets": 16, "wan_tx_dropped": 3, "peer_neighbor_state": "REACHABLE"},
            "b": {"wan_tx_packets": 28, "wan_tx_dropped": 0, "peer_neighbor_state": "STALE"}}}
        result = _fixed_mapping_egress_summary(before, after)
        self.assertEqual(result["status"], "PASS")
        self.assertEqual(result["by_side"]["a"], {
            "peer_neighbor_state_after_run": "REACHABLE", "wan_tx_packets_delta": 6,
            "wan_tx_dropped_delta": 2})
        self.assertNotIn("8.8.8.", repr(result))

    def test_nat62_egress_state_exposes_only_neighbor_state_and_counters(self):
        lab = NamespaceLab.__new__(NamespaceLab)
        lab.nat_routers = {"peer-a": ["r10"], "peer-b": ["r20"]}
        lab.endpoint_public_ips = {"peer-a": "8.8.8.21", "peer-b": "8.8.8.22"}

        def fake_ns(router, args, **_kwargs):
            if args[1:4] == ["-j", "neigh", "show"]:
                peer = "8.8.8.22" if router == "r10" else "8.8.8.21"
                return json.dumps([{"dst": peer, "lladdr": "aa:bb:cc:dd:ee:ff", "state": ["REACHABLE"]}])
            if args[1:5] == ["-j", "-s", "link", "show"]:
                return json.dumps([{"stats64": {"tx": {"packets": 42, "dropped": 3}}}])
            raise AssertionError(args)

        lab._ns = fake_ns
        result = lab.snapshot_ice_nat62_egress_state()
        self.assertEqual(result["status"], "PASS")
        self.assertEqual(result["by_side"]["a"], {
            "peer_neighbor_state": "REACHABLE", "wan_tx_packets": 42, "wan_tx_dropped": 3})
        self.assertNotIn("8.8.8.", repr(result))
        self.assertNotIn("aa:bb", repr(result))

    def test_nat62_fixed_mapping_snapshot_checks_ports_and_persistent_rule(self):
        lab = NamespaceLab.__new__(NamespaceLab)
        lab.nat_routers = {"peer-a": ["r10"], "peer-b": ["r20"]}
        lab.endpoint_ips = {"peer-a": "10.64.11.2", "peer-b": "10.64.12.2"}
        lab.endpoint_public_ips = {"peer-a": "8.8.8.21", "peer-b": "8.8.8.22"}

        def fake_ns(router, args, **_kwargs):
            if args[-1] == "prnl_lab_ice_stable":
                side = "a" if router == "r10" else "b"
                endpoint = "peer-" + side
                port = LAB_ICE_FIXED_QUIC_PORTS[side]
                return ("table ip prnl_lab_ice_stable { chain postrouting { "
                        f'oifname "wan0" ip saddr {lab.endpoint_ips[endpoint]} ip protocol udp '
                        f'udp sport {port} counter packets 2 bytes 100 '
                        f'snat to {lab.endpoint_public_ips[endpoint]}:{port} persistent }} }}')
            if args[-2:] == ["prnl_lab_filter", "forward"]:
                return ('chain forward { policy drop; ct state established,related accept; '
                        'iifname "lan0" oifname "wan0" accept; }')
            return "table ip prnl_lab_nat { chain postrouting { masquerade } }"

        lab._ns = fake_ns
        self.assertEqual(lab.snapshot_ice_stable_mapping(
            fixed_listener_ports=LAB_ICE_FIXED_QUIC_PORTS)["status"], "PASS")

    def test_stable_dynamic_socket_rule_is_exact_egress_only(self):
        rule = stable_udp_egress_rule("10.64.11.2", "8.8.8.21", 51023)
        self.assertIn('oifname "wan0" ip saddr 10.64.11.2 ip protocol udp udp sport 51023', rule)
        self.assertIn("snat to 8.8.8.21:51023", rule)
        self.assertNotIn("dport", rule)
        self.assertNotIn("dnat", rule)
        self.assertNotIn("prerouting", rule)
        with self.assertRaises(LabError):
            stable_udp_egress_rule("10.64.11.2", "8.8.8.21", 0)

    def test_ice_peer_flow_observers_are_exact_and_counter_only(self):
        lab = NamespaceLab.__new__(NamespaceLab)
        lab.nat_routers = {"peer-a": ["r1"], "peer-b": ["r2"]}
        lab.endpoint_ips = {"peer-a": "10.64.34.2", "peer-b": "10.64.35.2"}
        lab.endpoint_public_ips = {"peer-a": "8.8.8.21", "peer-b": "8.8.8.22"}
        responses = iter((
            'iifname "lan0" oifname "wan0" accept # handle 10',
            "",
            'iifname "lan0" oifname "wan0" ip saddr 10.64.34.2 ip daddr 8.8.8.22 '
            'ip protocol udp udp sport 41101 udp dport 41102 counter packets 0 bytes 0 '
            'comment "prnl-ice-peer-forward-observer" # handle 11',
            'oifname "wan0" ip saddr 10.64.34.2 ip protocol udp udp sport 41101 '
            'counter packets 0 bytes 0 snat to 8.8.8.21:41101 # handle 20',
            "",
            'oifname "wan0" ip saddr 10.64.34.2 ip daddr 8.8.8.22 ip protocol udp '
            'udp sport 41101 udp dport 41102 counter packets 0 bytes 0 '
            'comment "prnl-ice-peer-presnat-observer" # handle 21',
        ))
        calls = []

        def fake_ns(router, argv, **_kwargs):
            calls.append((router, argv))
            return next(responses)

        with mock.patch.object(lab, "_ns", side_effect=fake_ns):
            lab.install_ice_peer_flow_observers("peer-a", 41101, 41102)

        inserted = [argv for _router, argv in calls if argv[1:3] == ["insert", "rule"]]
        self.assertEqual(len(inserted), 2)
        for argv in inserted:
            self.assertIn("counter", argv)
            self.assertIn("comment", argv)
            self.assertNotIn("accept", argv)
            self.assertNotIn("drop", argv)
        self.assertIn("10.64.34.2", inserted[0])
        self.assertIn("8.8.8.22", inserted[0])
        self.assertIn("41101", inserted[0])
        self.assertIn("41102", inserted[0])
        self.assertIn("prnl-ice-peer-forward-observer", inserted[0])
        self.assertIn("prnl-ice-peer-presnat-observer", inserted[1])

    def test_ice_peer_flow_observer_snapshot_returns_only_counts(self):
        lab = NamespaceLab.__new__(NamespaceLab)
        lab.nat_routers = {"peer-a": ["r1"], "peer-b": ["r2"]}
        outputs = iter((
            'counter packets 16 bytes 1024 comment "prnl-ice-peer-forward-observer"',
            'counter packets 16 bytes 1024 comment "prnl-ice-peer-presnat-observer"',
            'counter packets 0 bytes 0 comment "prnl-ice-peer-forward-observer"',
            'counter packets 0 bytes 0 comment "prnl-ice-peer-presnat-observer"',
        ))
        with mock.patch.object(lab, "_ns", side_effect=lambda *_a, **_kw: next(outputs)):
            result = lab.snapshot_ice_peer_flow_observers()
        self.assertEqual(result["status"], "PASS")
        self.assertEqual(result["forward_packets_by_side"], {"a": 16, "b": 0})
        self.assertEqual(result["presnat_packets_by_side"], {"a": 16, "b": 0})
        self.assertNotIn("8.8.8.", repr(result))

    def test_dynamic_ice_gather_requires_socket_matched_srflx_candidate(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            gather = root / "gather-a.json"
            params = root / "params-a.json"
            gather.write_text(json.dumps({
                "SharedSocket": True,
                "SrflxCandidateCount": 1,
                "SrflxPortMatchesSharedSocket": True,
            }), encoding="ascii")
            params.write_text(json.dumps({
                "Candidates": [
                    "candidate:1 1 udp 1677734911 8.8.8.21 51023 typ srflx raddr 10.64.11.2 rport 51023"
                ],
            }), encoding="ascii")
            self.assertEqual(_read_dynamic_ice_gather(gather, params, "8.8.8.21"), 51023)
            gather.write_text(json.dumps({
                "SharedSocket": True,
                "SrflxCandidateCount": 1,
                "SrflxPortMatchesSharedSocket": False,
            }), encoding="ascii")
            with self.assertRaises(LabError):
                _read_dynamic_ice_gather(gather, params, "8.8.8.21")

    def test_ice_worker_diagnostics_allowlist_status_and_failure_code(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            (root / "result-a.json").write_text(json.dumps({
                "status": "FAIL",
                "failure": "worker_core_host_start",
                "candidate": "192.0.2.1:41000",
            }), encoding="ascii")
            result = _sanitized_ice_worker_diagnostics(
                root, {"a": SimpleNamespace(poll=lambda: 1), "b": SimpleNamespace(poll=lambda: None)})
            self.assertEqual(result["a"], {
                "process_state": "exited", "exit_code": 1,
                "reported_status": "FAIL", "failure_code": "worker_core_host_start",
            })
            self.assertEqual(result["b"], {"process_state": "running"})
            self.assertNotIn("192.0.2.1", repr(result))

    def test_ice_controller_snapshots_conntrack_before_mapping_release(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            for side, address, port in (("a", "8.8.8.21", 41101), ("b", "8.8.8.22", 41102)):
                (root / f"gather-{side}.json").write_text(json.dumps({
                    "SharedSocket": True,
                    "SrflxCandidateCount": 1,
                    "SrflxPortMatchesSharedSocket": True,
                }), encoding="ascii")
                (root / f"params-{side}.json").write_text(json.dumps({
                    "Candidates": [
                        f"candidate:1 1 udp 1677734911 {address} {port} typ srflx raddr 10.64.11.2 rport {port}"
                    ],
                }), encoding="ascii")
            calls = []
            network = SimpleNamespace(
                endpoint_public_ips={"peer-a": "8.8.8.21", "peer-b": "8.8.8.22"},
                capture_conntrack_summaries=lambda **_kwargs: (
                    calls.append("snapshot") or {"status": "PASS", "routers": []}),
                install_ice_stable_socket_mapping=lambda endpoint, port: calls.append(
                    f"mapping:{endpoint}:{port}"),
            )
            result = _prepare_dynamic_ice_listener_mappings(
                network, root, {"a": SimpleNamespace(poll=lambda: None),
                                "b": SimpleNamespace(poll=lambda: None)},
                10, dynamic_listeners=False)
            self.assertEqual(calls, ["snapshot", "mapping:peer-a:41101", "mapping:peer-b:41102"])
            self.assertEqual(result["pre_first_check_conntrack"], {"status": "PASS", "routers": []})
            self.assertTrue((root / "mapping-ready.json").is_file())

    def test_stable_mapping_snapshot_requires_exact_source_and_translated_port(self):
        lab = NamespaceLab.__new__(NamespaceLab)
        lab.nat_routers = {"peer-a": ["r10"], "peer-b": ["r20"]}
        lab.endpoint_ips = {"peer-a": "10.64.11.2", "peer-b": "10.64.12.2"}
        lab.endpoint_public_ips = {"peer-a": "8.8.8.21", "peer-b": "8.8.8.22"}

        def fake_ns(router, args, **_kwargs):
            if args[-1] == "prnl_lab_ice_stable":
                public_ip = "8.8.8.21" if router == "r10" else "8.8.8.22"
                return ("table ip prnl_lab_ice_stable { chain postrouting { "
                        f'oifname "wan0" ip saddr {"10.64.11.2" if router == "r10" else "10.64.12.2"} '
                        f'ip protocol udp udp sport 51023 counter packets 2 bytes 100 '
                        f'snat to {public_ip}:51023 }} }}')
            if args[-2:] == ["prnl_lab_filter", "forward"]:
                return ('chain forward { policy drop; ct state established,related accept; '
                        'iifname "lan0" oifname "wan0" accept; }')
            return "table ip prnl_lab_nat { chain postrouting { masquerade } }"

        lab._ns = fake_ns
        self.assertEqual(lab.snapshot_ice_stable_mapping()["status"], "PASS")

    def test_stable_mapping_run_evidence_requires_both_peers_and_sanitizes_details(self):
        records = [
            {"stage": "v5.v5.local_stun.a", "status": "PASS",
             "mapped_port_matches_shared_quic_listener": True,
             "observed_egress_mapping_installed": True, "mapped_udp_port": 41001},
            {"stage": "v5.v5.local_stun.b", "status": "PASS",
             "mapped_port_matches_shared_quic_listener": True,
             "observed_egress_mapping_installed": True, "mapped_udp_port": 41002},
            {"stage": "v5.v5.invite", "status": "PASS",
             "candidate_sources": {"external-stun": 1}, "candidate_transports": {"quic-v1": 1}},
            {"stage": "v5.v5.accept", "status": "PASS",
             "candidate_sources": {"external-stun": 1}, "candidate_transports": {"quic-v1": 1}},
        ]
        routers = [
            {"side": "A", "status": "PASS", "udp_entries": 2,
             "udp_entries_with_source_port_preserved": 1,
             "udp_entries_with_source_port_remapped": 1,
             "peer_candidate_mapping_tuples": 1,
             "peer_candidate_mapping_port_matches": 1,
             "peer_candidate_mapping_port_mismatches": 0},
            {"side": "B", "status": "PASS", "udp_entries": 2,
             "udp_entries_with_source_port_preserved": 2,
             "udp_entries_with_source_port_remapped": 0,
             "peer_candidate_mapping_tuples": 1,
             "peer_candidate_mapping_port_matches": 1,
             "peer_candidate_mapping_port_mismatches": 0},
        ]
        captures = [{"side": side, "interface": interface, "status": "PASS", "udp_packets": 4,
                     "udp_peer_candidate_outbound_packets": 1,
                     "udp_peer_candidate_stun_outbound_packets": 1 if interface == "wan0" else 0,
                     "udp_peer_candidate_stun_source_port_matches": 1 if interface == "wan0" else 0,
                     "udp_peer_candidate_source_port_matches": 1 if interface == "wan0" else 0,
                     "udp_peer_candidate_inbound_packets": 1 if interface == "wan0" else 0,
                     "udp_peer_candidate_tuple_outbound_packets": 1 if interface == "wan0" else 0,
                     "udp_peer_candidate_tuple_outbound_exact": 1 if interface == "wan0" else 0,
                     "udp_peer_candidate_tuple_inbound_packets": 1 if interface == "wan0" else 0,
                     "udp_peer_candidate_tuple_inbound_exact": 1 if interface == "wan0" else 0}
                    for side in ("A", "B") for interface in ("lan0", "wan0")]
        result = _stable_mapping_run_evidence(records, {"routers": routers}, {"captures": captures})
        self.assertEqual(result["status"], "PASS")
        self.assertTrue(all(result["peer_candidate_source_port_verified_on_wan_by_side"].values()))
        self.assertTrue(all(result["observed_listener_egress_rule_installed"].values()))
        self.assertIn("STUN-candidate-port-to-peer-flow-conntrack",
                      result["candidate_mapping_correlation"])
        self.assertNotIn("8.8.8.", repr(result))
        self.assertNotIn("mapped_udp_port", repr(result))

        fixed_records = [dict(record, observed_egress_mapping_installed=False) for record in records]
        preinstalled = _stable_mapping_run_evidence(
            fixed_records, {"routers": routers}, {"captures": captures}, mapping_preinstalled=True,
            profile="nat62-fixed-listener-preinstalled-snat")
        self.assertEqual(preinstalled["status"], "PASS")
        self.assertEqual(preinstalled["profile"], "nat62-fixed-listener-preinstalled-snat")
        self.assertTrue(preinstalled["fixed_mapping_preinstalled_before_listener_start"])

        post_observation = _stable_mapping_run_evidence(
            records, {"routers": routers}, {"captures": captures},
            profile="nat62-fixed-listener-post-observation-snat")
        self.assertEqual(post_observation["status"], "PASS")
        self.assertEqual(post_observation["profile"], "nat62-fixed-listener-post-observation-snat")
        self.assertFalse(post_observation["fixed_mapping_preinstalled_before_listener_start"])

        deferred = _stable_mapping_run_evidence(
            fixed_records + [{
                "stage": "local-v5.v5.mapping-after-gather", "status": "PASS",
                "both_v5_ice_gathers_complete": True,
                "egress_only_rules_verified_on_both_nats": True,
                "rules_installed_before_connectivity_checks": True,
            }],
            {"routers": routers}, {"captures": captures},
            profile="nat62-fixed-listener-post-gather-snat")
        self.assertEqual(deferred["status"], "PASS")
        self.assertTrue(deferred["egress_mapping_installed_after_both_v5_ice_gathers"])

    def test_conntrack_summary_reports_tcp_mapping_and_listener_port_reuse_without_tuples(self):
        snapshot = "\n".join((
            "ipv4 2 tcp 6 29 SYN_SENT src=10.64.1.2 dst=8.8.8.22 sport=51000 dport=52000 "
            "src=8.8.8.22 dst=8.8.8.21 sport=52000 dport=51000 [UNREPLIED]",
            "ipv4 2 tcp 6 29 ESTABLISHED src=10.64.1.2 dst=8.8.8.22 sport=51000 dport=52000 "
            "src=8.8.8.22 dst=8.8.8.21 sport=52000 dport=51000 [ASSURED]",
        ))
        result = _summarize_conntrack(snapshot)
        self.assertEqual(result["tcp_entries"], 2)
        self.assertEqual(result["tcp_unreplied_entries"], 1)
        self.assertEqual(result["tcp_assured_entries"], 1)
        self.assertEqual(result["distinct_tcp_local_sockets"], 1)
        self.assertEqual(result["distinct_tcp_remote_tuples"], 1)
        self.assertEqual(result["tcp_entries_with_source_port_preserved"], 2)
        self.assertNotIn("10.64.1.2", repr(result))

    def test_selective_udp_guard_only_targets_peer_pair_and_exempts_stun(self):
        lab = NamespaceLab.__new__(NamespaceLab)
        lab.nat_routers = {"peer-a": ["r10"], "peer-b": ["r20"]}
        lab.endpoint_public_ips = {"peer-a": "8.8.8.21", "peer-b": "8.8.8.22"}

        def fake_ns(router, args, *, input_text=None, timeout=5.0):
            if args[:3] == ["nft", "-f", "-"]:
                return ""
            peer = "8.8.8.22" if router == "r10" else "8.8.8.21"
            return (f' iifname "lan0" oifname "wan0" ip daddr {peer} udp dport != 3478 counter packets 0 bytes 0 drop\n'
                    f' iifname "wan0" oifname "lan0" ip saddr {peer} udp sport != 3478 counter packets 0 bytes 0 drop\n')

        with mock.patch.object(lab, "_ns", side_effect=fake_ns) as command:
            result = lab.install_peer_udp_guard()
        self.assertEqual(result["status"], "PASS")
        self.assertTrue(result["stun_udp_3478_exempt"])
        self.assertTrue(result["coordinator_relay_exempt_by_peer_address"])
        installed = [call.kwargs["input_text"] for call in command.call_args_list
                     if call.kwargs.get("input_text")]
        self.assertEqual(len(installed), 2)
        self.assertIn("ip daddr 8.8.8.22 udp dport != 3478", installed[0])
        self.assertIn("ip saddr 8.8.8.22 udp sport != 3478", installed[0])
        self.assertIn("ip daddr 8.8.8.21 udp dport != 3478", installed[1])

    def test_selective_udp_guard_requires_both_nat_sides_and_canary_counters(self):
        lab = NamespaceLab.__new__(NamespaceLab)
        lab.nat_routers = {"peer-a": ["r10"], "peer-b": ["r20"]}
        lab.endpoint_public_ips = {"peer-a": "8.8.8.21", "peer-b": "8.8.8.22"}
        values = iter((
            {"outbound_drops": 0, "inbound_drops": 0}, {"outbound_drops": 1, "inbound_drops": 0},
            {"outbound_drops": 0, "inbound_drops": 0}, {"outbound_drops": 1, "inbound_drops": 0},
        ))
        with mock.patch.object(lab, "_peer_udp_guard_rules", side_effect=lambda *_: next(values)), \
             mock.patch.object(lab, "_ns", return_value="") as namespace_call:
            result = lab.probe_peer_udp_guard({"rule_pairs": 2})
        self.assertEqual(result["status"], "PASS")
        self.assertTrue(result["outbound_peer_udp_canary_dropped_each_direction"])
        self.assertEqual(namespace_call.call_count, 2)

    def test_selective_direct_guard_blocks_only_peer_tcp_udp_and_leaves_relay_address_outside_rules(self):
        lab = NamespaceLab.__new__(NamespaceLab)
        lab.nat_routers = {"peer-a": ["r10"], "peer-b": ["r20"]}
        lab.endpoint_public_ips = {"peer-a": "8.8.8.21", "peer-b": "8.8.8.22"}

        def fake_ns(router, args, *, input_text=None, timeout=5.0):
            if args[:3] == ["nft", "-f", "-"]:
                return ""
            peer = "8.8.8.22" if router == "r10" else "8.8.8.21"
            return "\n".join(
                f'iifname "{iif}" oifname "{oif}" ip {"daddr" if iif == "lan0" else "saddr"} {peer} {transport} counter packets 0 bytes 0 drop'
                for transport in ("tcp", "udp") for iif, oif in (("lan0", "wan0"), ("wan0", "lan0")))

        with mock.patch.object(lab, "_ns", side_effect=fake_ns) as command:
            result = lab.install_peer_direct_guard()
        self.assertEqual(result["status"], "PASS")
        self.assertEqual(result["blocked_transports"], ["TCP", "UDP"])
        rules = [call.kwargs["input_text"] for call in command.call_args_list
                 if call.kwargs.get("input_text")]
        self.assertEqual(len(rules), 2)
        self.assertIn("ip daddr 8.8.8.22 meta l4proto tcp counter drop", rules[0])
        self.assertIn("ip daddr 8.8.8.22 meta l4proto udp counter drop", rules[0])
        self.assertNotIn("8.8.8.10", rules[0])
        self.assertIn("ip saddr 8.8.8.22 meta l4proto tcp counter drop", rules[0])

    def test_selective_direct_guard_canaries_hit_tcp_udp_drops_each_direction(self):
        lab = NamespaceLab.__new__(NamespaceLab)
        lab.nat_routers = {"peer-a": ["r10"], "peer-b": ["r20"]}
        lab.endpoint_public_ips = {"peer-a": "8.8.8.21", "peer-b": "8.8.8.22"}
        counters = [
            {"tcp_outbound_drops": 0, "tcp_inbound_drops": 0, "udp_outbound_drops": 0, "udp_inbound_drops": 0},
            {"tcp_outbound_drops": 1, "tcp_inbound_drops": 0, "udp_outbound_drops": 1, "udp_inbound_drops": 0},
            {"tcp_outbound_drops": 0, "tcp_inbound_drops": 0, "udp_outbound_drops": 0, "udp_inbound_drops": 0},
            {"tcp_outbound_drops": 1, "tcp_inbound_drops": 0, "udp_outbound_drops": 1, "udp_inbound_drops": 0},
        ]
        with mock.patch.object(lab, "_peer_direct_guard_rules", side_effect=counters), \
             mock.patch.object(lab, "_ns", return_value="") as namespace_call:
            result = lab.probe_peer_direct_guard({"rule_pairs": 2})
        self.assertEqual(result["status"], "PASS")
        self.assertTrue(result["outbound_tcp_and_udp_canary_dropped_each_direction"])
        self.assertEqual(namespace_call.call_count, 2)

    def test_udp_unavailable_topology_builds_guard_before_reporting_core_ready(self):
        lab = NamespaceLab.__new__(NamespaceLab)
        lab.delay_ms = 0
        lab.loss_percent = 0.0
        lab.seed = 7
        lab.endpoint_public_ips = {}
        lab.nat_routers = {}

        def add_nat(endpoint, *, side_index, layers=1, static_port_forward=False,
                    start_stun_observer=True):
            lab.endpoint_public_ips[endpoint] = f"8.8.8.{20 + side_index}"
            lab.nat_routers[endpoint] = [f"r{side_index}0"]
            return 1

        with mock.patch.object(lab, "add_nat_side", side_effect=add_nat), \
             mock.patch.object(lab, "add_public_device"), \
             mock.patch.object(lab, "ensure_peer_observers"), \
             mock.patch.object(lab, "install_peer_udp_guard", return_value={"status": "PASS"}) as install, \
             mock.patch.object(lab, "probe_peer_udp_guard", return_value={"status": "PASS"}) as probe, \
             mock.patch.object(lab, "apply_link_conditions"), \
             mock.patch.object(lab, "assert_isolated_fabric"):
            result = lab.build_topology("udp-unavailable")
        install.assert_called_once_with()
        probe.assert_called_once_with({"status": "PASS"})
        self.assertEqual(result["peer_udp_guard"]["status"], "PASS")
        self.assertEqual(result["nat_layers"], [1, 1])

    def test_harness_cancellation_signals_owned_process_and_reraises(self):
        process = mock.Mock()
        process.poll.return_value = None
        process.communicate.side_effect = [KeyboardInterrupt(), (b"", b"")]
        with mock.patch.object(lab_cli.subprocess, "Popen", return_value=process):
            with self.assertRaises(KeyboardInterrupt):
                lab_cli._harness_run(Path("/unused/binary"), Path("/unused/result.jsonl"),
                                     "c05db9e", "1234567890abcdef1234", Path("/unused/map.json"), 20)
        process.send_signal.assert_called_once_with(signal.SIGINT)
        process.terminate.assert_not_called()

    def test_directional_harness_run_forwards_only_allowlisted_control_parameters(self):
        process = mock.Mock()
        process.communicate.return_value = (b"", b"")
        process.returncode = 0
        with mock.patch.object(lab_cli.subprocess, "Popen", return_value=process) as popen, \
             mock.patch.object(lab_cli, "_read_harness_result", return_value=[]):
            lab_cli._harness_run(Path("/unused/pornaul-lab"), Path("/unused/result.jsonl"),
                                 "64a758a", "0123456789abcdef0123", Path("/unused/map.json"), 8,
                                 direction="b-to-a", invite_pinning="pinned", core_start_order="b-first",
                                 fixed_quic_listener_side="b")
        command = popen.call_args.args[0]
        self.assertIn("--direction", command)
        self.assertEqual(command[command.index("--direction") + 1], "b-to-a")
        self.assertEqual(command[command.index("--invite-pinning") + 1], "pinned")
        self.assertEqual(command[command.index("--core-start-order") + 1], "b-first")
        self.assertEqual(command[command.index("--lab-fixed-quic-listener-side") + 1], "b")

    def test_v4_harness_run_selects_unpinned_entry_without_v3_only_flags(self):
        process = mock.Mock()
        process.communicate.return_value = (b"", b"")
        process.returncode = 0
        with mock.patch.object(lab_cli.subprocess, "Popen", return_value=process) as popen, \
             mock.patch.object(lab_cli, "_read_harness_result", return_value=[]):
            lab_cli._harness_run(Path("/unused/pornaul-lab"), Path("/unused/result.jsonl"),
                                 "64a758a", "0123456789abcdef0123", Path("/unused/map.json"), 20,
                                 direction="b-to-a", core_start_order="b-first", invite_protocol="v4")
        command = popen.call_args.args[0]
        self.assertIn("local-v4", command)
        self.assertIn("--direction", command)
        self.assertEqual(command[command.index("--direction") + 1], "b-to-a")
        self.assertEqual(command[command.index("--core-start-order") + 1], "b-first")
        self.assertNotIn("--invite-pinning", command)
        self.assertNotIn("--three-core-relay", command)

    def test_v5_harness_run_uses_existing_unpinned_runner(self):
        process = mock.Mock()
        process.communicate.return_value = (b"", b"")
        process.returncode = 0
        with mock.patch.object(lab_cli.subprocess, "Popen", return_value=process) as popen, \
             mock.patch.object(lab_cli, "_read_harness_result", return_value=[]):
            lab_cli._harness_run(Path("/unused/pornaul-lab"), Path("/unused/result.jsonl"),
                                 "64a758a", "0123456789abcdef0123", Path("/unused/map.json"), 20,
                                 direction="a-to-b", invite_protocol="v5")
        command = popen.call_args.args[0]
        self.assertIn("local-v4", command)
        self.assertEqual(command[command.index("--invite-protocol") + 1], "v5")
        self.assertNotIn("--invite-pinning", command)

    def test_v7_harness_uses_default_invite_without_legacy_candidate_sidecar(self):
        process = mock.Mock()
        process.communicate.return_value = (b"", b"")
        process.returncode = 0
        with tempfile.TemporaryDirectory() as directory:
            work_dir = Path(directory) / "harness"
            work_dir.mkdir(mode=0o700)
            with mock.patch.object(lab_cli.subprocess, "Popen", return_value=process) as popen, \
                 mock.patch.object(lab_cli, "_read_harness_result", return_value=[]):
                lab_cli._harness_run(
                    Path("/task/bin/pornaul"), Path("/task/result.jsonl"), "a" * 40,
                    "0123456789abcdef0123", Path("/task/map.json"), 30, work_dir,
                    direction="a-to-b", invite_protocol="v7")
        command = popen.call_args.args[0]
        environment = popen.call_args.kwargs["env"]
        self.assertIn("local-v4", command)
        self.assertEqual(command[command.index("--invite-protocol") + 1], "v7")
        self.assertNotIn("--invite-pinning", command)
        self.assertNotIn("--three-core-relay", command)
        self.assertNotIn("PRNL_LAB_CANDIDATE_EVIDENCE_PATH", environment)

    def test_v7_three_core_harness_forwards_current_coordinator_and_recording_controls(self):
        process = mock.Mock()
        process.communicate.return_value = (b"", b"")
        process.returncode = 0
        with mock.patch.object(lab_cli.subprocess, "Popen", return_value=process) as popen, \
             mock.patch.object(lab_cli, "_read_harness_result", return_value=[]):
            lab_cli._harness_run(
                Path("/task/bin/pornaul"), Path("/task/result.jsonl"), "a" * 40,
                "0123456789abcdef0123", Path("/task/map.json"), 120,
                direction="a-to-b", invite_protocol="v7", coordinator_relay=True,
                coordinator_direct_control=True, coordinator_entry_transport="quic",
                nat_inspector_record=True)
        command = popen.call_args.args[0]
        self.assertEqual(command[command.index("--invite-protocol") + 1], "v7")
        self.assertIn("--three-core-relay", command)
        self.assertIn("--coordinator-direct-control", command)
        self.assertEqual(command[command.index("--coordinator-entry-transport") + 1], "quic")
        self.assertIn("--nat-inspector-record", command)
        self.assertEqual(process.communicate.call_args.kwargs["timeout"], 180)

    def test_v7_warm_recovery_harness_forwards_bounded_generation_control(self):
        process = mock.Mock()
        process.communicate.return_value = (b"", b"")
        process.returncode = 0
        with mock.patch.object(lab_cli.subprocess, "Popen", return_value=process) as popen, \
             mock.patch.object(lab_cli, "_read_harness_result", return_value=[]):
            lab_cli._harness_run(
                Path("/task/bin/pornaul"), Path("/task/result.jsonl"), "a" * 40,
                "0123456789abcdef0123", Path("/task/map.json"), 120,
                direction="a-to-b", invite_protocol="v7", warm_recovery=True,
                warm_generation_change=True)
        command = popen.call_args.args[0]
        self.assertIn("--warm-recovery", command)
        self.assertIn("--warm-generation-change", command)
        self.assertEqual(process.communicate.call_args.kwargs["timeout"], 300)

    def test_v7_three_cycle_recovery_is_bounded_and_forwarded(self):
        process = mock.Mock()
        process.communicate.return_value = (b"", b"")
        process.returncode = 0
        with mock.patch.object(lab_cli.subprocess, "Popen", return_value=process) as popen, \
             mock.patch.object(lab_cli, "_read_harness_result", return_value=[]):
            lab_cli._harness_run(
                Path("/task/bin/pornaul"), Path("/task/result.jsonl"), "a" * 40,
                "0123456789abcdef0123", Path("/task/map.json"), 120,
                direction="a-to-b", invite_protocol="v7", warm_recovery=True,
                warm_recovery_cycles=3)
        command = popen.call_args.args[0]
        self.assertIn("--warm-recovery", command)
        self.assertEqual(command[command.index("--warm-recovery-cycles") + 1], "3")
        self.assertEqual(process.communicate.call_args.kwargs["timeout"], 540)

    def test_v7_long_session_hold_is_bounded_and_includes_recording(self):
        process = mock.Mock()
        process.communicate.return_value = (b"", b"")
        process.returncode = 0
        with mock.patch.object(lab_cli.subprocess, "Popen", return_value=process) as popen, \
             mock.patch.object(lab_cli, "_read_harness_result", return_value=[]):
            lab_cli._harness_run(
                Path("/task/bin/pornaul"), Path("/task/result.jsonl"), "a" * 40,
                "0123456789abcdef0123", Path("/task/map.json"), 120,
                direction="a-to-b", invite_protocol="v7", session_hold_seconds=1500,
                nat_inspector_record=True)
        command = popen.call_args.args[0]
        self.assertEqual(command[command.index("--session-hold-seconds") + 1], "1500")
        self.assertIn("--nat-inspector-record", command)
        self.assertEqual(process.communicate.call_args.kwargs["timeout"], 1680)

    def test_v7_warm_fast_path_harness_has_two_active_windows(self):
        self.assertEqual(lab_cli._harness_supervisor_timeout(120, "a-to-b", warm_fast_path=True), 300)
        self.assertEqual(lab_cli._harness_supervisor_timeout(120, "a-to-b", warm_fast_path=True,
                                                             warm_fast_path_delay_ms=1100), 302)
        process = mock.Mock()
        process.communicate.return_value = (b"", b"")
        process.returncode = 0
        with mock.patch.object(lab_cli.subprocess, "Popen", return_value=process) as popen, \
             mock.patch.object(lab_cli, "_read_harness_result", return_value=[]):
            lab_cli._harness_run(
                Path("/task/bin/pornaul"), Path("/task/result.jsonl"), "a" * 40,
                "0123456789abcdef0123", Path("/task/map.json"), 120,
                direction="a-to-b", invite_protocol="v7", warm_fast_path=True,
                warm_fast_path_delay_ms=1100)
        command = popen.call_args.args[0]
        self.assertIn("--warm-fast-path", command)
        self.assertEqual(command[command.index("--warm-fast-path-delay-ms") + 1], "1100")
        self.assertEqual(process.communicate.call_args.kwargs["timeout"], 302)

    def test_v7_delayed_harness_timeout_includes_manual_transfer_wait(self):
        self.assertEqual(lab_cli._harness_supervisor_timeout(120, "a-to-b", 300), 480)
        self.assertEqual(lab_cli._harness_supervisor_timeout(120, "", 300), 900)
        self.assertEqual(lab_cli._harness_supervisor_timeout(120, "a-to-b", 0, warm_recovery=True), 300)
        process = mock.Mock()
        process.communicate.return_value = (b"", b"")
        process.returncode = 0
        with mock.patch.object(lab_cli.subprocess, "Popen", return_value=process) as popen, \
             mock.patch.object(lab_cli, "_read_harness_result", return_value=[]):
            lab_cli._harness_run(
                Path("/task/bin/pornaul"), Path("/task/result.jsonl"), "a" * 40,
                "0123456789abcdef0123", Path("/task/map.json"), 120,
                direction="a-to-b", invite_protocol="v7", invite_accept_delay_seconds=300)
        command = popen.call_args.args[0]
        self.assertEqual(command[command.index("--invite-accept-delay-seconds") + 1], "300")
        self.assertEqual(process.communicate.call_args.kwargs["timeout"], 480)

    def test_lab_cli_allows_packet_validated_transparent_v7_and_nat_recording(self):
        argv = ["lab.cli", "run", "--topology", "nat-nat", "--binary", "/task/pornaul",
                "--commit", "a" * 40, "--results", "/task/results.jsonl",
                "--invite-protocol", "v7", "--mapping-profile", "transparent-udp-reference",
                "--stun-observer-placement", "independent-ip", "--capture-packets",
                "--nat-inspector-record"]
        with mock.patch.object(sys, "argv", argv), \
             mock.patch.object(lab_cli, "_reexec_isolated"), \
             mock.patch.object(lab_cli, "_isolated_run", return_value=0) as runner:
            self.assertEqual(lab_cli.main(), 0)
        self.assertTrue(runner.called)

    def test_lab_cli_allows_current_v7_three_core_wss_relay_fixture(self):
        argv = ["lab.cli", "run", "--topology", "nat-nat", "--binary", "/task/pornaul",
                "--commit", "a" * 40, "--results", "/task/results.jsonl",
                "--invite-protocol", "v7", "--mapping-profile", "kernel-napt-approx",
                "--stun-observer-placement", "none", "--coordinator-relay", "--wss-relay",
                "--capture-packets", "--nat-inspector-record"]
        with mock.patch.object(sys, "argv", argv), \
             mock.patch.object(lab_cli, "_reexec_isolated"), \
             mock.patch.object(lab_cli, "_isolated_run", return_value=0) as runner:
            self.assertEqual(lab_cli.main(), 0)
        self.assertTrue(runner.called)

    def test_lab_cli_allows_current_v7_two_core_warm_recovery(self):
        argv = ["lab.cli", "run", "--topology", "public-public", "--binary", "/task/pornaul",
                "--commit", "a" * 40, "--results", "/task/results.jsonl",
                "--invite-protocol", "v7", "--warm-recovery", "--direction", "a-to-b"]
        with mock.patch.object(sys, "argv", argv), \
             mock.patch.object(lab_cli, "_reexec_isolated"), \
             mock.patch.object(lab_cli, "_isolated_run", return_value=0) as runner:
            self.assertEqual(lab_cli.main(), 0)
        self.assertTrue(runner.called)

    def test_lab_cli_allows_bounded_current_v7_three_cycle_recovery(self):
        argv = ["lab.cli", "run", "--topology", "public-public", "--binary", "/task/pornaul",
                "--commit", "a" * 40, "--results", "/task/results.jsonl",
                "--invite-protocol", "v7", "--warm-recovery", "--warm-recovery-cycles", "3",
                "--direction", "a-to-b"]
        with mock.patch.object(sys, "argv", argv), \
             mock.patch.object(lab_cli, "_reexec_isolated"), \
             mock.patch.object(lab_cli, "_isolated_run", return_value=0) as runner:
            self.assertEqual(lab_cli.main(), 0)
        self.assertTrue(runner.called)

    def test_lab_cli_allows_bounded_recorded_v7_long_session(self):
        argv = ["lab.cli", "run", "--topology", "public-public", "--binary", "/task/pornaul",
                "--commit", "a" * 40, "--results", "/task/results.jsonl",
                "--invite-protocol", "v7", "--direction", "a-to-b",
                "--session-hold-seconds", "1500", "--nat-inspector-record"]
        with mock.patch.object(sys, "argv", argv), \
             mock.patch.object(lab_cli, "_reexec_isolated"), \
             mock.patch.object(lab_cli, "_isolated_run", return_value=0) as runner:
            self.assertEqual(lab_cli.main(), 0)
        self.assertTrue(runner.called)

    def test_lab_cli_rejects_over_limit_v7_long_session(self):
        argv = ["lab.cli", "run", "--topology", "public-public", "--binary", "/task/pornaul",
                "--commit", "a" * 40, "--results", "/task/results.jsonl",
                "--invite-protocol", "v7", "--direction", "a-to-b",
                "--session-hold-seconds", "1501", "--nat-inspector-record"]
        with mock.patch.object(sys, "argv", argv), \
             mock.patch.object(lab_cli, "_reexec_isolated"):
            with self.assertRaises(SystemExit):
                lab_cli.main()

    def test_lab_cli_allows_current_v7_two_core_warm_fast_path(self):
        argv = ["lab.cli", "run", "--topology", "public-public", "--binary", "/task/pornaul",
                "--commit", "a" * 40, "--results", "/task/results.jsonl",
                "--invite-protocol", "v7", "--warm-fast-path", "--warm-fast-path-delay-ms", "1100",
                "--direction", "a-to-b"]
        with mock.patch.object(sys, "argv", argv), \
             mock.patch.object(lab_cli, "_reexec_isolated"), \
             mock.patch.object(lab_cli, "_isolated_run", return_value=0) as runner:
            self.assertEqual(lab_cli.main(), 0)
        self.assertTrue(runner.called)

    def test_lab_cli_allows_nat_public_v7_no_observer_control(self):
        argv = ["lab.cli", "run", "--topology", "nat-public", "--binary", "/task/pornaul",
                "--commit", "a" * 40, "--results", "/task/results.jsonl",
                "--invite-protocol", "v7", "--mapping-profile", "kernel-napt-approx",
                "--stun-observer-placement", "none", "--capture-packets", "--direction", "a-to-b"]
        with mock.patch.object(sys, "argv", argv), \
             mock.patch.object(lab_cli, "_reexec_isolated"), \
             mock.patch.object(lab_cli, "_isolated_run", return_value=0) as runner:
            self.assertEqual(lab_cli.main(), 0)
        self.assertTrue(runner.called)

    def test_lab_cli_allows_one_sided_nat_v7_pcp_fixtures(self):
        for topology in ("nat-public", "public-nat"):
            argv = ["lab.cli", "run", "--topology", topology, "--binary", "/task/pornaul",
                    "--commit", "a" * 40, "--results", "/task/results.jsonl",
                    "--invite-protocol", "v7", "--mapping-profile", "kernel-napt-approx",
                    "--stun-observer-placement", "none", "--pcp-gateway-mode", "supported",
                    "--capture-packets"]
            with self.subTest(topology=topology), \
                 mock.patch.object(sys, "argv", argv), \
                 mock.patch.object(lab_cli, "_reexec_isolated"), \
                 mock.patch.object(lab_cli, "_isolated_run", return_value=0) as runner:
                self.assertEqual(lab_cli.main(), 0)
                self.assertTrue(runner.called)

    def test_pcp_gateway_fixture_uses_only_actual_nat_endpoints(self):
        network = SimpleNamespace(nat_routers={"peer-b": [object()]})
        self.assertEqual(lab_cli._pcp_gateway_endpoints(network), ["peer-b"])

    def test_nat_inspector_bundle_evidence_is_bounded_and_drops_session_identifiers(self):
        analysis = {
            "schema_version": 1, "event_count": 3, "session_count": 1, "dropped_events": 0,
            "components": {"planner": 2, "session": 1, "unexpected-private-value": 9},
            "outcomes": {"started": 2, "completed": 1},
            "strategies": [{"name": "interactive-direct", "scheduled_events": 1,
                            "started_events": 1, "finished_events": 1, "skipped_events": 0},
                           {"name": "direct", "scheduled_events": 2,
                            "started_events": 1, "finished_events": 0, "skipped_events": 1},
                           {"name": "unrecognized-private-value", "scheduled_events": 8,
                            "started_events": 8, "finished_events": 8, "skipped_events": 0}],
            "predictors": [
                {"model": "n_plus_1", "evaluated_events": 1, "generated_candidates": 1},
                {"model": "combined_portfolio", "evaluated_events": 1, "generated_candidates": 0,
                 "reason_counts": {"allocation-sequence-not-monotonic": 1}},
            ],
            "sessions": [{"session": "session-secret", "event_count": 3,
                          "first_observed_boundary": "invite:created:succeeded",
                          "last_observed_boundary": "invite:proof-verified:succeeded",
                          "last_confirmed_boundary": "invite:proof-verified:succeeded",
                          "last_proof_state": "completed", "last_authorization_state": "authorized",
                          "connection_directions": ["outbound"], "dial_initiators": ["local"],
                          "paths": ["direct"], "transports": ["quic-v1"]}],
            "diagnostic_gaps": [],
        }
        with tempfile.TemporaryDirectory(prefix="prnl-nat82-recorder-") as directory:
            root = Path(directory)
            harness = ResearchHarness(Path("/task/bin/pornaul"), root / "config", root / "result.jsonl")
            harness.nat_recording_profiles.add("peer-a")

            def fake_cli(_profile, args, **_kwargs):
                if args == ["nat", "record", "stop"]:
                    return {"data": {"enabled": False, "event_count": 3, "dropped_events": 0}}
                if args[:2] == ["nat", "export"]:
                    Path(args[2]).write_bytes(b"task-owned bounded test bundle")
                    return {"data": {"event_count": 3}}
                raise AssertionError(args)

            with mock.patch.object(harness, "cli", side_effect=fake_cli), \
                 mock.patch("scripts.research_harness.subprocess.run", return_value=
                            subprocess.CompletedProcess([], 0, json.dumps(analysis).encode(), b"")):
                result = harness.stop_and_summarize_nat_recording("peer-a", 0.0)
        self.assertEqual(result["status"], "PASS")
        self.assertEqual(result["components"], {"planner": 2, "session": 1})
        self.assertEqual(result["strategies"], [
            {"scheduled": 1, "started": 1, "finished": 1, "skipped": 0, "name": "interactive-direct"},
            {"scheduled": 2, "started": 1, "finished": 0, "skipped": 1, "name": "direct"},
        ])
        self.assertEqual(result["sessions"][0]["paths"], ["direct"])
        self.assertIn({"model": "combined", "evaluated": 1, "generated": 0,
                       "reasons": {"allocation-sequence-not-monotonic": 1}}, result["predictors"])
        self.assertNotIn("session-secret", repr(result))
        self.assertNotIn("unexpected-private-value", repr(result))

    def test_core_shutdown_reports_task_owned_process_health_without_log_contents(self):
        class Process:
            pid = 12345
            returncode = None

            def poll(self):
                return self.returncode

            def wait(self, timeout=None):
                self.returncode = 0
                return self.returncode

        with tempfile.TemporaryDirectory(prefix="prnl-nat82-health-") as directory:
            root = Path(directory)
            config = root / "config"
            config.mkdir()
            (config / "peer-a.core.log").write_bytes(b"Core stopped cleanly\n")
            results = root / "result.jsonl"
            harness = ResearchHarness(Path("/task/bin/pornaul"), config, results)
            harness.processes["peer-a"] = Process()
            with mock.patch.object(harness, "cli", return_value={"ok": True}):
                self.assertTrue(harness.stop_core("peer-a"))
            text = results.read_text()
            records = [json.loads(line) for line in text.splitlines()]
            health = next(item for item in records if item["stage"] == "core-process-health.participant-a")
            self.assertEqual(health["status"], "PASS")
            self.assertEqual(health["pid"], 12345)
            self.assertEqual(health["exit_status"], 0)
            self.assertFalse(health["process_alive"])
            self.assertEqual(health["log_scan"], "PASS")
            self.assertFalse(health["panic_detected"])
            self.assertFalse(health["fatal_error_detected"])
            self.assertNotIn("Core stopped cleanly", text)

    def test_core_shutdown_marks_panic_in_task_owned_log(self):
        class Process:
            pid = 23456
            returncode = None

            def poll(self):
                return self.returncode

            def wait(self, timeout=None):
                self.returncode = 0
                return self.returncode

        with tempfile.TemporaryDirectory(prefix="prnl-nat82-health-") as directory:
            root = Path(directory)
            config = root / "config"
            config.mkdir()
            (config / "peer-b.core.log").write_bytes(b"panic: sanitized test marker\n")
            results = root / "result.jsonl"
            harness = ResearchHarness(Path("/task/bin/pornaul"), config, results)
            harness.processes["peer-b"] = Process()
            with mock.patch.object(harness, "cli", return_value={"ok": True}):
                self.assertFalse(harness.stop_core("peer-b"))
            text = results.read_text()
            records = [json.loads(line) for line in text.splitlines()]
            health = next(item for item in records if item["stage"] == "core-process-health.participant-b")
            self.assertEqual(health["status"], "FAIL")
            self.assertTrue(health["panic_detected"])
            self.assertNotIn("sanitized test marker", text)

    def test_core_shutdown_records_process_that_exceeds_stop_deadline(self):
        class Process:
            pid = 34567
            returncode = None

            def poll(self):
                return None

            def send_signal(self, _signum):
                pass

            def wait(self, timeout=None):
                raise subprocess.TimeoutExpired("task-owned-core", timeout)

        with tempfile.TemporaryDirectory(prefix="prnl-nat82-health-") as directory:
            root = Path(directory)
            config = root / "config"
            config.mkdir()
            results = root / "result.jsonl"
            harness = ResearchHarness(Path("/task/bin/pornaul"), config, results)
            harness.processes["peer-a"] = Process()
            with mock.patch.object(harness, "cli", side_effect=HarnessError("IPC unavailable", "daemon_unavailable")):
                self.assertFalse(harness.stop_core("peer-a"))
            records = [json.loads(line) for line in results.read_text().splitlines()]
            health = next(item for item in records if item["stage"] == "core-process-health.participant-a")
            self.assertEqual(health["status"], "FAIL")
            self.assertEqual(health["pid"], 34567)
            self.assertTrue(health["process_alive"])
            self.assertEqual(health["termination"], "stop-timeout")

    def test_v7_candidate_summary_does_not_parse_compact_signed_invite(self):
        # The v7 production Core remains the sole semantic and signature parser.
        summary = candidate_summary_for_protocol(Path("/does/not/exist"), "v7")
        self.assertIsNone(summary["candidate_count"])
        self.assertIsNone(summary["candidate_sources"])

    def test_v7_summary_is_reported_as_current_protocol_without_coordination_claim(self):
        records = [
            {"stage": "a-to-b.v7.authentication", "status": "PASS", "proof_complete": True,
             "connectivity_duration_ms": 17, "control_synced_both_directions": True,
             "ping_both_directions": True, "path_a": {"connection_type": "Direct", "transport": "QUIC"}},
            {"stage": "a-to-b.v7.chat", "status": "PASS", "bidirectional": True, "acknowledged": True},
            {"stage": "cleanup.v7-a-to-b", "status": "PASS"},
            {"stage": "local-v7", "status": "PASS", "config_root_removed_after_run": True},
        ]
        result = lab_cli._summarize(records)
        self.assertEqual(result["interactive_v7_scenarios"], 1)
        self.assertEqual(result["coordinator_grant_flow"], "NOT_APPLICABLE")

    def test_v7_summary_preserves_configured_coordinator_and_unknown_or_observed_grant(self):
        records = [
            {"stage": "coordinator.v7.readiness", "status": "PASS"},
            {"stage": "scenario.v7.coordinator-links", "status": "PASS"},
            {"stage": "scenario.v7.authentication", "status": "PASS", "proof_complete": True,
             "coordinator": "opted-in-entry-present", "coordinator_grant_flow": "NO_GRANT_EVENT_OBSERVED",
             "path_a": {"connection_type": "direct", "transport": "quic"},
             "path_b": {"connection_type": "direct", "transport": "quic"},
             "control_synced_both_directions": True, "ping_both_directions": True},
            {"stage": "scenario.v7.chat", "status": "PASS", "bidirectional": True, "acknowledged": True},
            {"stage": "cleanup.v7", "status": "PASS"},
            {"stage": "local-v7", "status": "PASS", "config_root_removed_after_run": True},
        ]
        result = _summarize(records)
        self.assertEqual(result["coordinator_enabled_scenario"], "PASS")
        self.assertEqual(result["coordinator_grant_flow"], "NO_GRANT_EVENT_OBSERVED")

        records[2]["coordinator_grant_flow"] = "UNKNOWN"
        records[2]["coordinator"] = "opted-in-entry-present"
        result = _summarize(records)
        self.assertEqual(result["coordinator_grant_flow"], "UNKNOWN")

    def test_lab_v6_harness_uses_bounded_predictive_arguments_and_barrier(self):
        process = mock.Mock()
        process.communicate.return_value = (b"", b"")
        process.returncode = 0
        with tempfile.TemporaryDirectory() as directory:
            work_dir = Path(directory) / "harness"
            work_dir.mkdir(mode=0o700)
            with mock.patch.object(lab_cli.subprocess, "Popen", return_value=process) as popen, \
                 mock.patch.object(lab_cli, "_read_harness_result", return_value=[]):
                lab_cli._harness_run(
                    Path("/unused/pornaul-lab"), Path("/unused/result.jsonl"), "64a758a",
                    "0123456789abcdef0123", Path("/unused/map.json"), 20, work_dir,
                    direction="a-to-b", invite_protocol="v6", predictive_method="psm",
                    predictive_side="a", predictive_seed=641401, v5_check_start_barrier=True)
        command = popen.call_args.args[0]
        environment = popen.call_args.kwargs["env"]
        self.assertIn("local-v4", command)
        self.assertEqual(command[command.index("--invite-protocol") + 1], "v6")
        self.assertEqual(command[command.index("--predictive-method") + 1], "psm")
        self.assertEqual(command[command.index("--predictive-side") + 1], "a")
        self.assertEqual(command[command.index("--predictive-seed") + 1], "641401")
        self.assertTrue(environment["PRNL_LAB_V5_CHECK_BARRIER_DIR"].endswith("/v5-check-barrier"))
        self.assertTrue(environment["PRNL_LAB_CANDIDATE_EVIDENCE_PATH"].endswith("/candidate-evidence.json"))

    def test_v6_observation_driven_harness_uses_standard_core_without_synthetic_controls(self):
        process = mock.Mock()
        process.communicate.return_value = (b"", b"")
        process.returncode = 0
        with tempfile.TemporaryDirectory() as directory:
            work_dir = Path(directory) / "harness"
            work_dir.mkdir(mode=0o700)
            with mock.patch.object(lab_cli.subprocess, "Popen", return_value=process) as popen, \
                 mock.patch.object(lab_cli, "_read_harness_result", return_value=[]):
                lab_cli._harness_run(
                    Path("/task/bin/pornaul"), Path("/unused/result.jsonl"), "a" * 40,
                    "0123456789abcdef0123", Path("/unused/map.json"), 30, work_dir,
                    direction="a-to-b", invite_protocol="v6", predictive_method="none",
                    predictive_side="both", predictive_seed=0, v5_check_start_barrier=False)
        command = popen.call_args.args[0]
        environment = popen.call_args.kwargs["env"]
        self.assertEqual(command[command.index("--invite-protocol") + 1], "v6")
        self.assertNotIn("--predictive-method", command)
        self.assertNotIn("--predictive-side", command)
        self.assertNotIn("PRNL_LAB_V5_CHECK_BARRIER_DIR", environment)
        self.assertTrue(environment["PRNL_LAB_CANDIDATE_EVIDENCE_PATH"].endswith("/candidate-evidence.json"))

    def test_standard_v6_namespace_fixture_expects_auto_stun_and_other_observers_manual(self):
        harness = ResearchHarness.__new__(ResearchHarness)
        harness.core_mode = "lab"
        harness.lab_namespace_map = {
            "one-port": {"observer_ip": "8.8.8.9"},
            "v7-one-port": {"observer_ip": "8.8.8.9"},
            "predictive": {"observer_ip": "8.8.8.9", "observer_ports": list(range(3478, 3486))},
            "none": {"listen_ip": "10.64.11.2"},
        }
        self.assertEqual(harness.expected_external_stun_mode("one-port"), "manual")
        self.assertEqual(harness.expected_external_stun_mode("v7-one-port"), "auto")
        self.assertEqual(harness.expected_external_stun_mode("predictive"), "auto")
        self.assertEqual(harness.expected_external_stun_mode("none"), "disabled")
        self.assertTrue(harness.needs_pre_invite_observer_probe("one-port"))
        self.assertFalse(harness.needs_pre_invite_observer_probe("predictive"))

    def test_v6_predictor_arguments_are_rejected_outside_isolated_mapping_fixture(self):
        argv = ["lab.cli", "run", "--topology", "nat-nat", "--binary", "/tmp/lab",
                "--commit", "a" * 40, "--results", "/tmp/results", "--invite-protocol", "v6",
                "--predictive-method", "psm"]
        with mock.patch.object(sys, "argv", argv), self.assertRaises(SystemExit) as result:
            lab_cli.main()
        self.assertEqual(result.exception.code, 2)

    def test_v6_prediction_failure_diagnostic_keeps_only_bounded_counts(self):
        response = {
            "code": "invite_v6_create_failed",
            "error": "private address 10.64.1.2 and invite token must not escape",
            "data": {"prediction": {
                "model": "psm", "status": "generated-low-confidence", "sample_count": 21,
                "signed_host_candidate_count": 0, "signed_srflx_candidate_count": 1,
                "shared_socket_port_match_count": 1, "ipv4_shared_socket_match_count": 1,
                "endpoint": "8.8.8.8", "candidate": "secret candidate",
            }},
            "_safe_error": {"category": "invalid_input"},
        }
        result = v6_prediction_failure_diagnostic(response)
        self.assertEqual(result["prediction"]["signed_host_candidate_count"], 0)
        self.assertEqual(result["prediction"]["signed_srflx_candidate_count"], 1)
        self.assertNotIn("endpoint", result["prediction"])
        self.assertNotIn("candidate", result["prediction"])
        self.assertNotIn("10.64.1.2", json.dumps(result))
        self.assertNotIn("invite token", json.dumps(result))

    def test_v4_harness_candidate_evidence_sidecar_is_task_workdir_scoped(self):
        process = mock.Mock()
        process.communicate.return_value = (b"", b"")
        process.returncode = 0
        with tempfile.TemporaryDirectory() as directory:
            work_dir = Path(directory) / "harness"
            work_dir.mkdir(mode=0o700)
            with mock.patch.object(lab_cli.subprocess, "Popen", return_value=process) as popen, \
                 mock.patch.object(lab_cli, "_read_harness_result", return_value=[]):
                lab_cli._harness_run(Path("/unused/pornaul-lab"), Path("/unused/result.jsonl"),
                                     "64a758a", "0123456789abcdef0123", Path("/unused/map.json"), 20,
                                     work_dir, direction="a-to-b", invite_protocol="v4")
        environment = popen.call_args.kwargs["env"]
        self.assertTrue(environment["PRNL_LAB_CANDIDATE_EVIDENCE_PATH"].endswith(
            "/harness/candidate-evidence.json"))

    def test_v5_candidate_summary_is_redacted_and_unwraps_signed_v4_core(self):
        core = {"state": {"candidates": [{"source": "stun", "transport": "quic-v1", "family": "ipv4"}]},
                "coordinators": [{"peer_id": "private-peer-id"}]}
        core_payload = base64.urlsafe_b64encode(json.dumps(core, separators=(",", ":")).encode()).decode().rstrip("=")
        outer = {"type": "invite-v5", "core_invite_uri": f"prnlconnect://session/v4/invite/{core_payload}",
                 "ice": {"candidates": ["candidate:1 1 udp 1 203.0.113.8 50000 typ srflx"]}}
        payload = base64.urlsafe_b64encode(json.dumps(outer, separators=(",", ":")).encode()).decode().rstrip("=")
        token = f"prnlconnect://session/v5/invite/{payload}"
        with tempfile.TemporaryDirectory() as directory:
            path = Path(directory) / "invite.txt"
            path.write_text(token + "\n", encoding="ascii")
            summary = token_candidate_summary(path)
        self.assertEqual(summary["candidate_count"], 1)
        self.assertEqual(summary["coordinator_count"], 1)
        self.assertEqual(summary["ice_candidate_count"], 1)
        encoded = json.dumps(summary)
        self.assertNotIn("203.0.113.8", encoded)
        self.assertNotIn("private-peer-id", encoded)

    def test_candidate_port_sidecar_is_bounded_redacted_and_consumed(self):
        def uri(kind, payload):
            encoded = base64.urlsafe_b64encode(json.dumps(payload, separators=(",", ":")).encode()).decode().rstrip("=")
            return f"prnlconnect://session/{kind}/{encoded}"

        core = {"type": "invite-v4", "state": {"candidates": [{
            "source": "identify", "transport": "quic-v1",
            "multiaddr": "/ip4/203.0.113.9/udp/42001/quic-v1/p2p/private-peer-id"}]}}
        core_uri = uri("v4/invite", core)
        outer_v5 = {"type": "invite-v5", "core_invite_uri": core_uri,
                    "ice": {"candidates": ["candidate:1 1 udp 100 203.0.113.9 42002 typ srflx"]}}
        v5_path_payload = uri("v5/invite", outer_v5).rsplit("/", 1)[-1]
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            invite = root / "invite.txt"
            accept = root / "accept.txt"
            invite.write_text(core_uri + "\n", encoding="ascii")
            accept.write_text(uri("v5/invite", outer_v5) + "\n", encoding="ascii")
            evidence = token_candidate_port_evidence(accept)
            self.assertIn({"kind": "core", "source": "identify", "port": 42001}, evidence)
            self.assertIn({"kind": "ice", "source": "ice-srflx", "port": 42002}, evidence)
            sidecar = root / "candidate-evidence.json"
            with mock.patch.dict(os.environ, {"PRNL_LAB_CANDIDATE_EVIDENCE_PATH": str(sidecar)}):
                write_candidate_correlation_sidecar(root, "a-to-b", invite, accept)
                write_candidate_correlation_sidecar(root, "b-to-a", invite, accept)
            self.assertEqual(sidecar.stat().st_mode & 0o777, 0o600)
            raw = sidecar.read_text(encoding="ascii")
            self.assertNotIn("203.0.113.9", raw)
            self.assertNotIn("private-peer-id", raw)
            self.assertNotIn(v5_path_payload, raw)
            consumed = _consume_candidate_correlation_sidecar(root)
            self.assertFalse(sidecar.exists())
            expected = [
                {"kind": "core", "source": "identify", "port": 42001},
                {"kind": "ice", "source": "ice-srflx", "port": 42002},
            ]
            self.assertEqual(consumed["a"], expected)
            self.assertEqual(consumed["b"], expected)

    def test_lab_v6_candidate_sidecar_keeps_predictions_distinct_and_prefers_them_for_correlation(self):
        def uri(kind, payload):
            encoded = base64.urlsafe_b64encode(json.dumps(payload, separators=(",", ":")).encode()).decode().rstrip("=")
            return f"prnlconnect://session/{kind}/{encoded}"

        core = {"type": "invite-v4", "state": {"candidates": [{
            "source": "stun", "transport": "quic-v1",
            "multiaddr": "/ip4/8.8.8.21/udp/42001/quic-v1/p2p/private-peer-id"}]}}
        core_v4_uri = uri("v4/invite", core)
        core_v5 = {"type": "invite-v5", "core_invite_uri": core_v4_uri,
                   # Pion Candidate.Marshal omits the SDP attribute prefix.
                   "ice": {"candidates": ["1 1 udp 100 8.8.8.21 42002 typ srflx"]}}
        core_v5_uri = uri("v5/invite", core_v5)
        outer_v6 = {"type": "invite-v6-lab", "core_invite_v5_uri": core_v5_uri,
                    "prediction": {"model": "psm", "candidate":
                                   "candidate:p 1 UDP 100 8.8.8.21 42003 typ srflx"}}
        invite_uri = uri("v6/invite", outer_v6)
        core_accept = {"type": "accept-v4", "state": {"candidates": [{
            "source": "stun", "transport": "quic-v1",
            "multiaddr": "/ip4/8.8.8.22/udp/42011/quic-v1/p2p/private-peer-id"}]}}
        core_accept_v4_uri = uri("v4/accept", core_accept)
        core_accept_v5 = {"type": "accept-v5", "core_accept_uri": core_accept_v4_uri,
                          "ice": {"candidates": ["1 1 udp 100 8.8.8.22 42012 typ srflx"]}}
        core_accept_v5_uri = uri("v5/accept", core_accept_v5)
        outer_accept_v6 = {"type": "accept-v6-lab", "core_accept_v5_uri": core_accept_v5_uri,
                           "prediction": {"model": "n_plus_1", "candidate":
                                          "candidate:q 1 UDP 100 8.8.8.22 42013 typ srflx"}}
        accept_uri = uri("v6/accept", outer_accept_v6)
        with tempfile.TemporaryDirectory() as directory:
            path = Path(directory) / "invite.txt"
            path.write_text(invite_uri + "\n", encoding="ascii")
            evidence = token_candidate_port_evidence(path)
            summary = token_candidate_summary(path)
            accept_path = Path(directory) / "accept.txt"
            accept_path.write_text(accept_uri + "\n", encoding="ascii")
            accept_evidence = token_candidate_port_evidence(accept_path)
            accept_summary = token_candidate_summary(accept_path)
            sidecar = Path(directory) / "candidate-evidence.json"
            with mock.patch.dict(os.environ, {"PRNL_LAB_CANDIDATE_EVIDENCE_PATH": str(sidecar)}):
                write_candidate_correlation_sidecar(Path(directory), "a-to-b", path, accept_path)
            consumed = _consume_candidate_correlation_sidecar(Path(directory))
        self.assertEqual(summary["candidate_count"], 1)
        self.assertEqual(summary["candidate_sources"], {"stun": 1})
        self.assertEqual(summary["ice_candidate_count"], 1)
        self.assertEqual(summary["prediction_candidate_count"], 1)
        self.assertEqual(summary["prediction_models"], ["psm"])
        self.assertIn({"kind": "core", "source": "stun", "port": 42001}, evidence)
        self.assertIn({"kind": "ice", "source": "ice-srflx", "port": 42002}, evidence)
        self.assertIn({"kind": "predicted", "source": "predicted-psm", "port": 42003}, evidence)
        ports, sources = _candidate_ports_from_records(
            [{"stage": "scenario.local_stun.a", "mapped_udp_port": 42002}], {"a": evidence})
        self.assertEqual(ports["a"], 42003)
        self.assertEqual(sources["a"], "predicted-psm")
        self.assertEqual(accept_summary["prediction_candidate_count"], 1)
        self.assertEqual(accept_summary["prediction_models"], ["n_plus_1"])
        self.assertIn({"kind": "predicted", "source": "predicted-n_plus_1", "port": 42013}, accept_evidence)
        accept_ports, accept_sources = _candidate_ports_from_records(
            [{"stage": "scenario.local_stun.b", "mapped_udp_port": 42012}], {"b": accept_evidence})
        self.assertEqual(accept_ports["b"], 42013)
        self.assertEqual(accept_sources["b"], "predicted-n_plus_1")
        self.assertEqual(consumed["a"], evidence)
        self.assertEqual(consumed["b"], accept_evidence)
        consumed_ports, consumed_sources = _candidate_ports_from_records([], consumed)
        self.assertEqual(consumed_sources, {"a": "predicted-psm", "b": "predicted-n_plus_1"})
        self.assertEqual(set(consumed_ports), {"a", "b"})

    def test_production_v61_candidate_summary_and_sidecar_are_bounded_and_redacted(self):
        def uri(kind, payload):
            encoded = base64.urlsafe_b64encode(json.dumps(payload, separators=(",", ":")).encode()).decode().rstrip("=")
            return f"prnlconnect://session/{kind}/{encoded}"

        peer_address = "/ip4/203.0.113.40/udp/42001/quic-v1/p2p/private-peer-id"
        core_invite = uri("v4/invite", {"type": "invite-v4", "state": {"candidates": [{
            "source": "stun", "transport": "quic-v1", "family": "ipv4", "multiaddr": peer_address,
        }]}})
        core_v5_invite = uri("v5/invite", {"type": "invite-v5", "core_invite_uri": core_invite,
                                               "ice": {"candidates": [
                                                   "1 1 udp 100 203.0.113.40 42002 typ srflx"]}})
        invite_token = uri("v6/invite", {"type": "invite-v6.1", "core_invite_v5_uri": core_v5_invite,
                                           "predictions": [
                                               {"model": "n_plus_1", "candidate":
                                                "candidate:n1 1 UDP 100 203.0.113.40 42003 typ srflx"},
                                               {"model": "variable_increment", "candidate":
                                                "candidate:vi 1 UDP 100 203.0.113.40 42004 typ srflx"}],
                                           "connectivity_profile": {"webrtc_direct_candidates": [
                                               {"address": "/ip4/203.0.113.40/udp/42005/webrtc-direct/certhash/uEi..."}]}})

        core_accept = uri("v4/accept", {"type": "accept-v4", "state": {"candidates": [{
            "source": "identify", "transport": "quic-v1", "family": "ipv4", "multiaddr": peer_address,
        }]}})
        core_v5_accept = uri("v5/accept", {"type": "accept-v5", "core_accept_uri": core_accept,
                                             "ice": {"candidates": [
                                                 "1 1 udp 100 203.0.113.40 42012 typ srflx"]}})
        accept_token = uri("v6/accept", {"type": "accept-v6.1", "core_accept_v5_uri": core_v5_accept,
                                           "predictions": [{"model": "evm", "candidate":
                                                            "candidate:evm 1 UDP 100 203.0.113.40 42013 typ srflx"}]})

        with tempfile.TemporaryDirectory() as directory:
            invite_path = Path(directory) / "invite.txt"
            accept_path = Path(directory) / "accept.txt"
            invite_path.write_text(invite_token + "\n", encoding="ascii")
            accept_path.write_text(accept_token + "\n", encoding="ascii")
            invite_summary = token_candidate_summary(invite_path)
            accept_summary = token_candidate_summary(accept_path)
            invite_evidence = token_candidate_port_evidence(invite_path)
            accept_evidence = token_candidate_port_evidence(accept_path)

        self.assertEqual(invite_summary["candidate_count"], 1)
        self.assertEqual(invite_summary["candidate_sources"], {"stun": 1})
        self.assertEqual(invite_summary["ice_candidate_count"], 1)
        self.assertEqual(invite_summary["prediction_candidate_count"], 2)
        self.assertEqual(invite_summary["prediction_models"], ["n_plus_1", "variable_increment"])
        self.assertEqual(invite_summary["webrtc_direct_candidate_count"], 1)
        self.assertEqual(accept_summary["candidate_count"], 1)
        self.assertEqual(accept_summary["ice_candidate_count"], 1)
        self.assertEqual(accept_summary["prediction_candidate_count"], 1)
        self.assertEqual(accept_summary["prediction_models"], ["evm"])
        self.assertIn({"kind": "core", "source": "stun", "port": 42001}, invite_evidence)
        self.assertIn({"kind": "ice", "source": "ice-srflx", "port": 42002}, invite_evidence)
        self.assertIn({"kind": "predicted", "source": "predicted-n_plus_1", "port": 42003}, invite_evidence)
        self.assertIn({"kind": "predicted", "source": "predicted-variable_increment", "port": 42004}, invite_evidence)
        self.assertIn({"kind": "core", "source": "identify", "port": 42001}, accept_evidence)
        self.assertIn({"kind": "predicted", "source": "predicted-evm", "port": 42013}, accept_evidence)
        safe = json.dumps([invite_summary, accept_summary, invite_evidence, accept_evidence])
        for secret in ("203.0.113.40", "private-peer-id", "certhash", invite_token, accept_token):
            self.assertNotIn(secret, safe)

    def test_v6_summary_is_not_reported_as_v3_or_coordinator_scenario(self):
        records = [
            {"stage": "scenario.v6.authentication", "status": "PASS", "proof_complete": True,
             "path_a": {"connection_type": "direct", "transport": "quic"},
             "path_b": {"connection_type": "direct", "transport": "quic"},
             "control_synced_both_directions": True, "ping_both_directions": True,
             "chat_both_directions": True},
            {"stage": "scenario.v6.chat", "status": "PASS", "bidirectional": True, "acknowledged": True},
            {"stage": "cleanup.v6", "status": "PASS"},
            {"stage": "local-v6", "status": "PASS", "config_root_removed_after_run": True},
        ]
        result = _summarize(records)
        self.assertEqual(result["status"], "PASS")
        self.assertEqual(result["interactive_v6_scenarios"], 1)
        self.assertNotIn("interactive_v3_scenarios", result)
        self.assertEqual(result["coordinator_enabled_scenario"], "NOT_APPLICABLE")
        self.assertEqual(result["coordinator_grant_flow"], "NOT_APPLICABLE")

    def test_candidate_correlation_prefers_observed_stun_port_then_identify(self):
        ports, sources = _candidate_ports_from_records(
            [{"stage": "run.local_stun.a", "mapped_udp_port": 31001}],
            {"a": [{"kind": "core", "source": "identify", "port": 32001}],
             "b": [{"kind": "core", "source": "identify", "port": 32002}]})
        self.assertEqual(ports, {"a": 31001, "b": 32002})
        self.assertEqual(sources, {"a": "stun-observer", "b": "identify"})

    def test_identify_candidate_correlation_uses_coordinator_mapping_separately(self):
        class FakeNetwork:
            endpoint_public_ips = {"peer-a": "8.8.8.1", "peer-b": "8.8.8.2", "coordinator": "8.8.8.10"}

            def transparent_udp_reference_status(self, endpoint, _path, *, mapping, filtering):
                coordinator_hash = hashlib.sha256(self.endpoint_public_ips["coordinator"].encode()).hexdigest()[:16]
                peer_ip = self.endpoint_public_ips["peer-b" if endpoint == "peer-a" else "peer-a"]
                peer_hash = hashlib.sha256(peer_ip.encode()).hexdigest()[:16]
                if endpoint == "peer-a":
                    rows = [{"mapped_port": 50001, "contacted_remote_ip_hashes": [coordinator_hash, peer_hash],
                             "contacted_remote_ports": [42000, 50002]}]
                else:
                    rows = [
                        {"mapped_port": 50002, "contacted_remote_ip_hashes": [coordinator_hash],
                         "contacted_remote_ports": [42000]},
                        {"mapped_port": 50004, "contacted_remote_ip_hashes": [peer_hash],
                         "contacted_remote_ports": [50001]},
                    ]
                return {"status": "RUNNING", "mappings": rows, "active_mappings": len(rows),
                        "outbound_packets": 2, "inbound_allowed": 1, "inbound_injected": 1,
                        "inbound_filtered": 0}

        result = lab_cli._transparent_udp_reference_evidence(
            FakeNetwork(), {"a": Path("a"), "b": Path("b")}, {"a": 50001, "b": 50002},
            {"captures": []}, mapping_by_side={"a": "endpoint-independent", "b": "address-port-dependent"},
            filtering_by_side={"a": "endpoint-independent", "b": "address-port-dependent"},
            candidate_source_by_side={"a": "identify", "b": "identify"})
        self.assertEqual(result["status"], "PASS")
        self.assertTrue(result["reference_runtime_by_side"]["a"]["mapping_profile_consistent"])
        self.assertTrue(result["reference_runtime_by_side"]["b"]["mapping_profile_consistent"])
        self.assertNotIn("50001", json.dumps(result))
        self.assertEqual(result["candidate_source_by_side"], {"a": "identify", "b": "identify"})

    def test_independent_stun_observer_respects_destination_dependent_mapping(self):
        class FakeNetwork:
            endpoint_public_ips = {
                "peer-a": "8.8.8.1", "peer-b": "8.8.8.2", "stun-observer": "8.8.8.10",
            }

            def transparent_udp_reference_status(self, endpoint, _path, *, mapping, filtering):
                peer_ip = self.endpoint_public_ips["peer-b" if endpoint == "peer-a" else "peer-a"]
                observer_hash = hashlib.sha256(b"8.8.8.10").hexdigest()[:16]
                peer_hash = hashlib.sha256(peer_ip.encode()).hexdigest()[:16]
                if endpoint == "peer-a":
                    rows = [{"mapped_port": 50001,
                             "contacted_remote_ip_hashes": [observer_hash, peer_hash],
                             "contacted_remote_ports": [3478, 50002]}]
                else:
                    rows = [
                        {"mapped_port": 50002, "contacted_remote_ip_hashes": [observer_hash],
                         "contacted_remote_ports": [3478]},
                        {"mapped_port": 50004, "contacted_remote_ip_hashes": [peer_hash],
                         "contacted_remote_ports": [50001]},
                    ]
                return {"status": "RUNNING", "mappings": rows, "active_mappings": len(rows)}

        result = lab_cli._transparent_udp_reference_evidence(
            FakeNetwork(), {"a": Path("a"), "b": Path("b")}, {"a": 50001, "b": 50002},
            {"captures": []}, mapping_by_side={"a": "endpoint-independent", "b": "address-dependent"},
            filtering_by_side={"a": "endpoint-independent", "b": "endpoint-independent"},
            candidate_source_by_side={"a": "stun-observer", "b": "stun-observer"},
            observer_ip_by_side={"a": "8.8.8.10", "b": "8.8.8.10"})
        self.assertEqual(result["status"], "PASS")
        self.assertTrue(result["observer_candidate_matches_live_mapping_by_side"]["a"])
        self.assertTrue(result["observer_candidate_matches_live_mapping_by_side"]["b"])
        self.assertTrue(result["peer_mapping_behavior_matches_profile_by_side"]["a"])
        self.assertTrue(result["peer_mapping_behavior_matches_profile_by_side"]["b"])
        self.assertFalse(result["reference_runtime_by_side"]["b"]["peer_destination_reuses_observer_mapping"])

    def test_transparent_reference_attributes_each_signed_prediction_without_retaining_ports(self):
        class FakeNetwork:
            endpoint_public_ips = {
                "peer-a": "8.8.8.1", "peer-b": "8.8.8.2", "stun-observer": "8.8.8.10",
            }

            def transparent_udp_reference_status(self, endpoint, _path, *, mapping, filtering):
                peer_ip = self.endpoint_public_ips["peer-b" if endpoint == "peer-a" else "peer-a"]
                observer_hash = hashlib.sha256(b"8.8.8.10").hexdigest()[:16]
                peer_hash = hashlib.sha256(peer_ip.encode()).hexdigest()[:16]
                if endpoint == "peer-a":
                    rows = [
                        {"mapped_port": 50001, "contacted_remote_ip_hashes": [observer_hash],
                         "contacted_remote_ports": [3478]},
                        {"mapped_port": 50003, "contacted_remote_ip_hashes": [peer_hash],
                         "contacted_remote_ports": [52002]},
                    ]
                    return {"status": "RUNNING", "mappings": rows, "active_mappings": 2}
                rows = [{"mapped_port": 52002,
                         "contacted_remote_ip_hashes": [observer_hash, peer_hash],
                         "contacted_remote_ports": [3478, 50002, 50003]}]
                return {"status": "RUNNING", "mappings": rows, "active_mappings": 1}

        evidence = {
            "a": [
                {"kind": "predicted", "source": "predicted-combined", "port": 50002},
                {"kind": "predicted", "source": "predicted-psm", "port": 50003},
            ],
            "b": [{"kind": "ice", "source": "ice-srflx", "port": 52002}],
        }
        result = lab_cli._transparent_udp_reference_evidence(
            FakeNetwork(), {"a": Path("a"), "b": Path("b")}, {"a": 50002, "b": 52002},
            {"captures": []}, mapping_by_side={"a": "address-port-dependent", "b": "endpoint-independent"},
            filtering_by_side={"a": "address-port-dependent", "b": "address-port-dependent"},
            candidate_source_by_side={"a": "predicted-combined", "b": "ice-srflx"},
            candidate_evidence=evidence, observer_ip_by_side={"a": "8.8.8.10", "b": "8.8.8.10"})

        self.assertEqual(result["prediction_matches_by_candidate_pair_by_side"]["a"], {
            "predicted-combined->ice-srflx": False,
            "predicted-psm->ice-srflx": True,
        })
        self.assertTrue(result["prediction_matches_peer_mapping_by_side"]["a"])
        self.assertEqual(result["status"], "PASS")
        serialized = json.dumps(result)
        for value in ("50001", "50002", "50003", "52002", "8.8.8."):
            self.assertNotIn(value, serialized)

    def test_v4_harness_run_can_enable_three_core_coordinator_fixture(self):
        process = mock.Mock()
        process.communicate.return_value = (b"", b"")
        process.returncode = 0
        with mock.patch.object(lab_cli.subprocess, "Popen", return_value=process) as popen, \
             mock.patch.object(lab_cli, "_read_harness_result", return_value=[]):
            lab_cli._harness_run(Path("/unused/pornaul-lab"), Path("/unused/result.jsonl"),
                                 "64a758a", "0123456789abcdef0123", Path("/unused/map.json"), 20,
                                 direction="a-to-b", coordinator_relay=True, invite_protocol="v4")
        command = popen.call_args.args[0]
        self.assertIn("local-v4", command)
        self.assertIn("--three-core-relay", command)
        self.assertEqual(command.count("--three-core-relay"), 1)

    def test_measured_private_autonat_mode_is_forwarded_only_for_b_to_a_v7_relay(self):
        process = mock.Mock()
        process.communicate.return_value = (b"", b"")
        process.returncode = 0
        with mock.patch.object(lab_cli.subprocess, "Popen", return_value=process) as popen, \
             mock.patch.object(lab_cli, "_read_harness_result", return_value=[]):
            lab_cli._harness_run(Path("/unused/pornaul"), Path("/unused/result.jsonl"),
                                 "0bf96e269fafa9560a0e40fac59677adff763bc6",
                                 "0123456789abcdef0123", Path("/unused/map.json"), 120,
                                 direction="b-to-a", coordinator_relay=True,
                                 invite_protocol="v7", wss_relay=True,
                                 nat_inspector_record=True, require_private_autonat=True)
        command = popen.call_args.args[0]
        self.assertIn("--require-private-autonat", command)
        self.assertIn("--nat-inspector-record", command)
        self.assertIn("--three-core-relay", command)
        self.assertIn("--wss-relay", command)
        self.assertEqual(command[command.index("--direction") + 1], "b-to-a")

        with self.assertRaisesRegex(LabError, "measured-private AutoNAT"):
            lab_cli._harness_run(Path("/unused/pornaul"), Path("/unused/result.jsonl"),
                                 "0bf96e269fafa9560a0e40fac59677adff763bc6",
                                 "0123456789abcdef0123", Path("/unused/map.json"), 120,
                                 direction="a-to-b", coordinator_relay=True,
                                 invite_protocol="v7", wss_relay=True,
                                 nat_inspector_record=True, require_private_autonat=True)

    def test_relay_reservation_timing_control_is_forwarded_only_for_recorded_v7_wss_fixture(self):
        process = mock.Mock()
        process.communicate.return_value = (b"", b"")
        process.returncode = 0
        with mock.patch.object(lab_cli.subprocess, "Popen", return_value=process) as popen, \
             mock.patch.object(lab_cli, "_read_harness_result", return_value=[]):
            lab_cli._harness_run(Path("/unused/pornaul"), Path("/unused/result.jsonl"),
                                 "76fd5c1c72df41b8d5fff7510a50d40ab09c918d",
                                 "0123456789abcdef0123", Path("/unused/map.json"), 45,
                                 direction="b-to-a", coordinator_relay=True,
                                 invite_protocol="v7", wss_relay=True,
                                 nat_inspector_record=True,
                                 relay_invite_without_reservation_wait=True)
        command = popen.call_args.args[0]
        self.assertIn("--relay-invite-without-reservation-wait", command)
        self.assertIn("--nat-inspector-record", command)

        with self.assertRaisesRegex(LabError, "reservation-timing control"):
            lab_cli._harness_run(Path("/unused/pornaul"), Path("/unused/result.jsonl"),
                                 "76fd5c1c72df41b8d5fff7510a50d40ab09c918d",
                                 "0123456789abcdef0123", Path("/unused/map.json"), 45,
                                 direction="b-to-a", coordinator_relay=True,
                                 invite_protocol="v7", wss_relay=True,
                                 relay_invite_without_reservation_wait=True)

    def test_v4_harness_can_request_coordinator_removal_and_warm_recovery(self):
        process = mock.Mock()
        process.communicate.return_value = (b"", b"")
        process.returncode = 0
        with mock.patch.object(lab_cli.subprocess, "Popen", return_value=process) as popen, \
             mock.patch.object(lab_cli, "_read_harness_result", return_value=[]):
            lab_cli._harness_run(Path("/unused/pornaul-lab"), Path("/unused/result.jsonl"),
                                 "64a758a", "0123456789abcdef0123", Path("/unused/map.json"), 20,
                                 direction="a-to-b", coordinator_relay=True,
                                 coordinator_direct_control=True,
                                 coordinator_remove_before_recovery=True, invite_protocol="v4")
        command = popen.call_args.args[0]
        self.assertIn("--coordinator-remove-before-recovery", command)

    def test_v4_harness_rejects_coordinator_recovery_without_direct_control(self):
        with self.assertRaisesRegex(LabError, "coordinator-free warm Recovery"):
            lab_cli._harness_run(Path("/unused/pornaul-lab"), Path("/unused/result.jsonl"),
                                 "64a758a", "0123456789abcdef0123", Path("/unused/map.json"), 20,
                                 direction="a-to-b", coordinator_relay=True,
                                 coordinator_remove_before_recovery=True, invite_protocol="v4")

    def test_transparent_udp_coordinator_uses_existing_quic_entry(self):
        process = mock.Mock()
        process.communicate.return_value = (b"", b"")
        process.returncode = 0
        with mock.patch.object(lab_cli.subprocess, "Popen", return_value=process) as popen, \
             mock.patch.object(lab_cli, "_read_harness_result", return_value=[]):
            lab_cli._harness_run(Path("/unused/pornaul-lab"), Path("/unused/result.jsonl"),
                                 "64a758a", "0123456789abcdef0123", Path("/unused/map.json"), 20,
                                 direction="a-to-b", coordinator_relay=True,
                                 coordinator_entry_transport="quic", invite_protocol="v4")
        command = popen.call_args.args[0]
        self.assertIn("--coordinator-entry-transport", command)
        self.assertEqual(command[command.index("--coordinator-entry-transport") + 1], "quic")
        snapshot = {"listeningaddresses": [
            "/ip4/8.8.8.10/tcp/4001", "/ip4/8.8.8.10/udp/4002/quic-v1"]}
        selected = bootstrap_coordinator_address(snapshot, "12D3KooWExample", "quic")
        self.assertIn("/udp/4002/quic-v1/", selected)

    def test_coordinator_entry_transport_rejects_unapproved_value(self):
        with self.assertRaises(HarnessError):
            bootstrap_coordinator_address({"listeningaddresses": []}, "peer", "udp")

    def test_v4_harness_run_wss_coordinator_uses_automatic_identity_tls(self):
        process = mock.Mock()
        process.communicate.return_value = (b"", b"")
        process.returncode = 0
        with tempfile.TemporaryDirectory(dir="/var/tmp") as directory:
            root = Path(directory)
            with mock.patch.object(lab_cli.subprocess, "Popen", return_value=process) as popen, \
                 mock.patch.object(lab_cli, "_read_harness_result", return_value=[]), \
                 mock.patch.dict(os.environ, {"SSL_CERT_FILE": str(root / "foreign-ca.pem"),
                                               "SSL_CERT_DIR": str(root / "foreign-ca-dir")}):
                lab_cli._harness_run(Path("/unused/pornaul-lab"), Path("/unused/result.jsonl"),
                                     "64a758a", "0123456789abcdef0123", Path("/unused/map.json"), 20,
                                     direction="a-to-b", coordinator_relay=True, invite_protocol="v4",
                                     wss_relay=True)
        command = popen.call_args.args[0]
        environment = popen.call_args.kwargs["env"]
        self.assertIn("--wss-relay", command)
        self.assertNotIn("-wss-tls-cert", command)
        self.assertNotIn("-wss-tls-key", command)
        self.assertNotIn("PRNL_LAB_WSS_CERT_FILE", environment)
        self.assertNotIn("PRNL_LAB_WSS_KEY_FILE", environment)
        self.assertNotIn("SSL_CERT_FILE", environment)
        self.assertNotIn("SSL_CERT_DIR", environment)

    def test_wss_relay_requires_verified_nat_v4_coordinator_capture_fixture(self):
        argv = ["lab.cli", "run", "--topology", "nat-nat", "--binary", "/tmp/lab",
                "--commit", "deceaa46045a0f56fbdb75b655870daf2cd36220", "--results", "/tmp/results",
                "--coordinator-relay", "--wss-relay", "--invite-protocol", "v4"]
        with mock.patch.object(sys, "argv", argv), self.assertRaises(SystemExit) as result:
            lab_cli.main()
        self.assertEqual(result.exception.code, 2)

    def test_harness_failure_parser_exposes_only_bounded_code(self):
        stderr = (b"research harness: {\"category\":\"unknown\",\"code\":\"lab_binary_invalid\","
                  b"\"fingerprint_sha256\":\"1234\"}\n")
        self.assertEqual(lab_cli._harness_failure_code(stderr), "lab_binary_invalid")
        self.assertIsNone(lab_cli._harness_failure_code(b"private token or opaque error"))

    def test_namespace_cleanup_stops_only_registered_owned_holders(self):
        class Holder:
            stopped = False
            signal_sent = None

            def poll(self):
                return 0 if self.stopped else None

            def send_signal(self, value):
                self.signal_sent = value
                self.stopped = True

            def wait(self, timeout):
                self.asserted_timeout = timeout
                return 0

        holder = Holder()
        lab = NamespaceLab.__new__(NamespaceLab)
        lab.holders = {"owned": holder}
        lab.workers = {}
        self.assertTrue(lab.cleanup())
        self.assertEqual(holder.signal_sent, signal.SIGTERM)
        self.assertEqual(lab.holders, {})

    def test_three_core_namespace_map_limits_stun_to_nat_participants(self):
        lab = NamespaceLab.__new__(NamespaceLab)
        lab.holders = {name: SimpleNamespace(pid=index + 10)
                       for index, name in enumerate(("peer-a", "peer-b", "coordinator"))}
        lab.endpoint_ips = {"peer-a": "10.64.11.2", "peer-b": "10.64.12.2",
                            "coordinator": "8.8.8.10"}
        lab.endpoint_public_ips = {"peer-a": "8.8.8.21", "peer-b": "8.8.8.22",
                                   "coordinator": "8.8.8.10"}
        with tempfile.TemporaryDirectory() as directory:
            path = Path(directory) / "namespace-map.json"
            lab.namespace_map(path, [("a", "peer-a"), ("b", "peer-b"), ("coord", "coordinator")],
                              stun_endpoints={"peer-a", "peer-b"})
            value = json.loads(path.read_text(encoding="ascii"))
        self.assertEqual(value["a"]["observer_ip"], "8.8.8.22")
        self.assertEqual(value["b"]["observer_ip"], "8.8.8.21")
        self.assertNotIn("observer_ip", value["coord"])

    def test_predictive_namespace_map_binds_isolated_observers_to_each_target(self):
        lab = NamespaceLab.__new__(NamespaceLab)
        lab.holders = {name: SimpleNamespace(pid=index + 10)
                       for index, name in enumerate(("peer-a", "peer-b", "coordinator"))}
        lab.endpoint_ips = {"peer-a": "10.64.11.2", "peer-b": "10.64.12.2",
                            "coordinator": "8.8.8.10"}
        lab.endpoint_public_ips = {"peer-a": "8.8.8.21", "peer-b": "8.8.8.22",
                                   "coordinator": "8.8.8.10"}
        ports = list(range(3478, 3486))
        with tempfile.TemporaryDirectory() as directory:
            path = Path(directory) / "namespace-map.json"
            lab.namespace_map(path, [("a", "peer-a"), ("b", "peer-b")],
                              stun_endpoints={"peer-a", "peer-b"}, observer_ip="8.8.8.10",
                              observer_ports=ports)
            value = json.loads(path.read_text(encoding="ascii"))
        self.assertEqual(value["a"]["observer_ip"], "8.8.8.10")
        self.assertEqual(value["b"]["observer_ip"], "8.8.8.10")
        self.assertEqual(value["a"]["observer_ports"], ports)
        self.assertEqual(value["b"]["observer_ports"], ports)
        self.assertNotIn("observer_ports", value)
        with tempfile.TemporaryDirectory() as directory:
            with self.assertRaises(LabError):
                lab.namespace_map(Path(directory) / "bad-map.json", [("a", "peer-a")],
                                  observer_ports=[3478, 3479, 3480, 3481, 3482, 3483, 3484, 3484])

        ips = [f"8.8.8.{address}" for address in range(10, 18)]
        with tempfile.TemporaryDirectory() as directory:
            path = Path(directory) / "namespace-map.json"
            lab.namespace_map(path, [("a", "peer-a"), ("b", "peer-b")],
                              stun_endpoints={"peer-a", "peer-b"}, observer_ip=ips[0], observer_ips=ips)
            value = json.loads(path.read_text(encoding="ascii"))
        self.assertEqual(value["a"]["observer_ips"], ips)
        self.assertEqual(value["b"]["observer_ips"], ips)
        self.assertNotIn("observer_ips", value["coord"] if "coord" in value else {})
        with tempfile.TemporaryDirectory() as directory:
            with self.assertRaises(LabError):
                lab.namespace_map(Path(directory) / "bad-map.json", [("a", "peer-a")],
                                  observer_ip=ips[0], observer_ips=[*ips[:-1], ips[-2]])

    def test_two_core_namespace_map_covers_both_v4_directions(self):
        lab = NamespaceLab.__new__(NamespaceLab)
        lab.holders = {name: SimpleNamespace(pid=index + 20)
                       for index, name in enumerate(("peer-a", "peer-b", "coordinator"))}
        lab.endpoint_ips = {"peer-a": "10.64.1.2", "peer-b": "10.64.2.2", "coordinator": "8.8.8.10"}
        lab.endpoint_public_ips = {"peer-a": "8.8.8.21", "peer-b": "8.8.8.22", "coordinator": "8.8.8.10"}
        with tempfile.TemporaryDirectory() as directory:
            path = Path(directory) / "core-namespaces.json"
            lab_cli._write_profile_seed_map(lab, Path(directory), invite_protocol="v4")
            value = json.loads(path.read_text(encoding="ascii"))
        for profile, expected_endpoint in (("v4-a-to-b-a", "10.64.1.2"),
                                           ("v4-a-to-b-b", "10.64.2.2"),
                                           ("v4-b-to-a-a", "10.64.1.2"),
                                           ("v4-b-to-a-b", "10.64.2.2")):
            self.assertEqual(value[profile]["listen_ip"], expected_endpoint)

    def test_two_core_namespace_map_covers_both_v5_directions(self):
        lab = NamespaceLab.__new__(NamespaceLab)
        lab.holders = {name: SimpleNamespace(pid=index + 20)
                       for index, name in enumerate(("peer-a", "peer-b", "coordinator"))}
        lab.endpoint_ips = {"peer-a": "10.64.1.2", "peer-b": "10.64.2.2", "coordinator": "8.8.8.10"}
        lab.endpoint_public_ips = {"peer-a": "8.8.8.21", "peer-b": "8.8.8.22", "coordinator": "8.8.8.10"}
        with tempfile.TemporaryDirectory() as directory:
            path = Path(directory) / "core-namespaces.json"
            lab_cli._write_profile_seed_map(lab, Path(directory), invite_protocol="v5")
            value = json.loads(path.read_text(encoding="ascii"))
        for profile, expected_endpoint in (("v5-a-to-b-a", "10.64.1.2"),
                                           ("v5-a-to-b-b", "10.64.2.2"),
                                           ("v5-b-to-a-a", "10.64.1.2"),
                                           ("v5-b-to-a-b", "10.64.2.2")):
            self.assertEqual(value[profile]["listen_ip"], expected_endpoint)

    def test_predictive_v6_namespace_map_matches_lab_core_profile_names(self):
        lab = NamespaceLab.__new__(NamespaceLab)
        lab.holders = {name: SimpleNamespace(pid=index + 20)
                       for index, name in enumerate(("peer-a", "peer-b"))}
        lab.endpoint_ips = {"peer-a": "10.64.1.2", "peer-b": "10.64.2.2"}
        lab.endpoint_public_ips = {"peer-a": "8.8.8.21", "peer-b": "8.8.8.22"}
        lab.nat_routers = {"peer-a": [object()], "peer-b": [object()]}
        with tempfile.TemporaryDirectory() as directory:
            path = Path(directory) / "core-namespaces.json"
            lab_cli._write_profile_seed_map(
                lab, Path(directory), invite_protocol="v6", predictive_lab=True,
                observer_ip="8.8.8.10",
            )
            value = json.loads(path.read_text(encoding="ascii"))
        self.assertEqual(set(value), {
            "v6-lab-a-to-b-a", "v6-lab-a-to-b-b",
            "v6-lab-b-to-a-a", "v6-lab-b-to-a-b",
        })
        self.assertEqual(value["v6-lab-a-to-b-a"]["listen_ip"], "10.64.1.2")
        self.assertEqual(value["v6-lab-a-to-b-b"]["listen_ip"], "10.64.2.2")

    def test_three_core_v4_namespace_map_covers_both_directions_and_public_coordinator(self):
        lab = NamespaceLab.__new__(NamespaceLab)
        lab.holders = {name: SimpleNamespace(pid=index + 30)
                       for index, name in enumerate(("peer-a", "peer-b", "coordinator"))}
        lab.endpoint_ips = {"peer-a": "10.64.1.2", "peer-b": "10.64.2.2", "coordinator": "8.8.8.10"}
        lab.endpoint_public_ips = {"peer-a": "8.8.8.21", "peer-b": "8.8.8.22", "coordinator": "8.8.8.10"}
        with tempfile.TemporaryDirectory() as directory:
            path = Path(directory) / "core-namespaces.json"
            lab_cli._write_profile_seed_map(lab, Path(directory), coordinator_relay=True, invite_protocol="v4")
            value = json.loads(path.read_text(encoding="ascii"))
        self.assertEqual(len(value), 5)
        for direction in ("a-to-b", "b-to-a"):
            self.assertEqual(value[f"v4-relay-{direction}-a"]["listen_ip"], "10.64.1.2")
            self.assertEqual(value[f"v4-relay-{direction}-b"]["listen_ip"], "10.64.2.2")
        coordinator = value["v4-relay-coordinator"]
        self.assertEqual(coordinator["listen_ip"], "8.8.8.10")
        self.assertNotIn("observer_ip", coordinator)

    def test_three_core_v7_namespace_map_gives_coordinator_freshness_observer(self):
        lab = NamespaceLab.__new__(NamespaceLab)
        lab.holders = {name: SimpleNamespace(pid=index + 30)
                       for index, name in enumerate(("peer-a", "peer-b", "coordinator"))}
        lab.endpoint_ips = {"peer-a": "10.64.1.2", "peer-b": "10.64.2.2",
                            "coordinator": "8.8.8.10"}
        lab.endpoint_public_ips = {"peer-a": "8.8.8.21", "peer-b": "8.8.8.22",
                                   "coordinator": "8.8.8.10"}
        with tempfile.TemporaryDirectory() as directory:
            path = Path(directory) / "core-namespaces.json"
            lab_cli._write_profile_seed_map(
                lab, Path(directory), coordinator_relay=True, invite_protocol="v7")
            value = json.loads(path.read_text(encoding="ascii"))
        coordinator = value["v7-relay-coordinator"]
        self.assertEqual(coordinator["listen_ip"], "8.8.8.10")
        self.assertEqual(coordinator["observer_ip"], "8.8.8.21")
        self.assertEqual(coordinator["expected_mapped_ip"], "8.8.8.10")
        self.assertEqual(value["v7-relay-a-to-b-a"]["observer_ip"], "8.8.8.22")

    def test_summary_reports_control_ping_and_chat_proof_separately(self):
        records = [
            {"stage": "pinned.authentication", "status": "PASS", "proof_complete": True,
             "connectivity_duration_ms": 15, "control_synced_both_directions": True,
             "ping_both_directions": True, "path_a": {"connection_type": "Direct", "transport": "QUIC"}},
            {"stage": "unpinned.authentication", "status": "PASS", "proof_complete": True,
             "connectivity_duration_ms": 20, "control_synced_both_directions": True,
             "ping_both_directions": True, "path_a": {"connection_type": "Direct", "transport": "QUIC"}},
            {"stage": "pinned.chat", "status": "PASS", "bidirectional": True, "acknowledged": True},
            {"stage": "unpinned.chat", "status": "PASS", "bidirectional": True, "acknowledged": True},
            {"stage": "cleanup.pinned", "status": "PASS"},
            {"stage": "cleanup.unpinned", "status": "PASS"},
            {"stage": "local-v3", "status": "PASS", "config_root_removed_after_run": True},
        ]
        result = _summarize(records)
        self.assertEqual(result["status"], "PASS")
        self.assertTrue(result["control_ping"])
        self.assertTrue(result["chat_bidirectional_acknowledged"])
        records[2]["acknowledged"] = False
        self.assertFalse(_summarize(records)["chat_bidirectional_acknowledged"])

    def test_summary_counts_warm_v7_fast_path_proof_and_application_checks(self):
        path = {"connection_type": "Direct", "transport": "QUIC", "security_protocol": "TLS 1.3"}
        records = [
            {"stage": "v7.authentication", "status": "PASS", "proof_complete": True,
             "connectivity_duration_ms": 120, "control_synced_both_directions": True,
             "ping_both_directions": True, "path_a": path, "path_b": path},
            {"stage": "v7.warm-fast-path.authentication", "status": "PASS",
             "invite_session_proof": "PASS", "connectivity_duration_ms": 1300,
             "control_synced_both_directions": True, "ping_both_directions": True,
             "path_a": path, "path_b": path},
            {"stage": "v7.chat", "status": "PASS", "bidirectional": True, "acknowledged": True},
            {"stage": "v7.warm-fast-path.chat", "status": "PASS", "bidirectional": True, "acknowledged": True},
            {"stage": "cleanup.v7-a-to-b", "status": "PASS"},
            {"stage": "local-v7", "status": "PASS", "config_root_removed_after_run": True},
        ]
        result = _summarize(records)
        self.assertEqual(result["status"], "PASS")
        self.assertTrue(result["authenticated_peer_and_session_proof"])
        self.assertEqual(result["session_proof"], "PASS")
        self.assertTrue(result["control_ping"])
        self.assertTrue(result["chat_bidirectional_acknowledged"])
        self.assertEqual(result["interactive_v7_scenarios"], 2)

    def test_summary_labels_unpinned_v4_runs_separately_from_v3(self):
        records = [
            {"stage": "a-to-b.v4.authentication", "status": "PASS", "proof_complete": True,
             "connectivity_duration_ms": 17, "control_synced_both_directions": True,
             "ping_both_directions": True, "path_a": {"connection_type": "Direct", "transport": "QUIC"}},
            {"stage": "a-to-b.v4.chat", "status": "PASS", "bidirectional": True, "acknowledged": True},
            {"stage": "cleanup.v4-a-to-b", "status": "PASS"},
            {"stage": "local-v4", "status": "PASS", "config_root_removed_after_run": True},
        ]
        result = _summarize(records)
        self.assertEqual(result["status"], "PASS")
        self.assertEqual(result["interactive_v4_scenarios"], 1)
        self.assertNotIn("interactive_v3_scenarios", result)

    def test_summary_labels_unpinned_v5_and_ice_evidence(self):
        records = [
            {"stage": "a-to-b.v5.authentication", "status": "PASS", "proof_complete": True,
             "connectivity_duration_ms": 27, "control_synced_both_directions": True,
             "ping_both_directions": True, "ice_nominated": True, "ice_quic_path_matched": True,
             "ice_candidate_count": 2, "path_a": {"connection_type": "Direct", "transport": "QUIC"}},
            {"stage": "a-to-b.v5.chat", "status": "PASS", "bidirectional": True, "acknowledged": True},
            {"stage": "cleanup.v5-a-to-b", "status": "PASS"},
            {"stage": "local-v5", "status": "PASS", "config_root_removed_after_run": True},
        ]
        result = _summarize(records)
        self.assertEqual(result["status"], "PASS")
        self.assertEqual(result["interactive_v5_scenarios"], 1)
        self.assertNotIn("interactive_v3_scenarios", result)

    def test_v4_summary_separates_coordinator_entry_from_grant_execution(self):
        records = [
            {"stage": "coordinator.v4.readiness", "status": "PASS"},
            {"stage": "a-to-b.v4.coordinator-links", "status": "PASS"},
            {"stage": "a-to-b.v4.invite", "status": "PASS", "coordinator_count": 1},
            {"stage": "a-to-b.v4.coordinator-grant", "status": "NOT_RUN",
             "inviter_authorization_accepted": False, "responder_grant_received": False},
            {"stage": "a-to-b.v4.authentication", "status": "PASS", "proof_complete": True,
             "control_synced_both_directions": True, "ping_both_directions": True,
             "relay_preserved_after_connect": True,
             "path_a": {"connection_type": "Direct", "transport": "QUIC"}},
            {"stage": "a-to-b.v4.chat", "status": "PASS", "bidirectional": True, "acknowledged": True},
            {"stage": "cleanup.v4-a-to-b", "status": "PASS"},
            {"stage": "coordinator.v4.cleanup", "status": "PASS"},
            {"stage": "local-v4", "status": "PASS", "config_root_owned_by_caller": True},
        ]
        result = _summarize(records)
        self.assertEqual(result["coordinator_enabled_scenario"], "PASS")
        self.assertEqual(result["coordinator_grant_flow"], "NOT_RUN")
        self.assertEqual(result["relay_enabled_scenario"], "PASS")
        records[3]["status"] = "PASS"
        result = _summarize(records)
        self.assertEqual(result["coordinator_grant_flow"], "PASS")

    def test_v4_timeout_summary_keeps_coordinator_and_grant_evidence_separate(self):
        observation = {
            "observation": "CAPTURED",
            "result": "AUTHORIZED_AND_RECEIVED",
            "initiator_authorized": True,
            "initiator_authorization_failed": False,
            "responder_grant_received": True,
            "responder_wait_failed": False,
            "event_kinds_only": True,
            "peer_ids_and_event_payloads_redacted": True,
        }
        records = [
            {"stage": "a-to-b.v4.coordinator-links", "status": "PASS"},
            {"stage": "a-to-b.v4.invite", "status": "PASS", "coordinator_count": 1},
            {"stage": "a-to-b.v4.accept", "status": "PASS"},
            {"stage": "a-to-b.connectivity", "status": "TIMEOUT", "reason_code": "v4_connectivity_timeout",
             "failure_facts": {"candidate_count": 2, "attempts": 5,
                               "ice_status": "checking", "ice_candidate_count": 2,
                               "ice_nominated": False, "ice_quic_path_matched": False,
                               "coordinator_grant_events": observation}},
            {"stage": "local-v4", "status": "TIMEOUT"},
        ]
        result = _summarize(records)
        self.assertEqual(result["status"], "TIMEOUT")
        self.assertEqual(result["coordinator_enabled_scenario"], "PASS")
        self.assertEqual(result["coordinator_grant_flow"], "AUTHORIZED_AND_RECEIVED")
        self.assertEqual(result["failure_facts"][0]["ice_status"], "checking")
        self.assertEqual(result["failure_facts"][0]["ice_candidate_count"], 2)
        self.assertFalse(result["failure_facts"][0]["ice_nominated"])
        self.assertFalse(result["failure_facts"][0]["ice_quic_path_matched"])

        records[3]["failure_facts"]["coordinator_grant_events"] = {
            **observation,
            "result": "NO_GRANT_EVENT_OBSERVED",
            "initiator_authorized": False,
            "responder_grant_received": False,
        }
        result = _summarize(records)
        self.assertEqual(result["coordinator_grant_flow"], "NO_GRANT_EVENT_OBSERVED")
        self.assertNotEqual(result["coordinator_grant_flow"], "NOT_RUN")

    def test_v4_failed_session_diagnostics_do_not_infer_unobserved_grant_was_not_run(self):
        with mock.patch("scripts.research_harness.event_kinds", side_effect=[set(), set()]):
            result = v4_coordinator_grant_observation(object(), "inviter", "responder")
        self.assertEqual(result["result"], "NO_GRANT_EVENT_OBSERVED")
        self.assertFalse(result["initiator_authorized"])
        self.assertFalse(result["responder_grant_received"])
        self.assertTrue(result["event_kinds_only"])
        self.assertTrue(result["peer_ids_and_event_payloads_redacted"])

        with mock.patch("scripts.research_harness.event_kinds", side_effect=[
            {"interactive-v4-coordinator-grant-authorized"},
            {"interactive-v4-coordinator-grant-received"},
        ]):
            result = v4_coordinator_grant_observation(object(), "inviter", "responder")
        self.assertEqual(result["result"], "AUTHORIZED_AND_RECEIVED")

    def test_v4_static_forward_fixture_remains_unsupported_before_setup(self):
        args = SimpleNamespace(invite_pinning=None, invite_protocol="v4", coordinator_relay=False,
                               topology="nat-nat-single-double-portmap-a")
        with mock.patch.object(lab_cli, "_print") as output:
            self.assertEqual(lab_cli._isolated_run(args), 0)
        result = output.call_args.args[0]
        self.assertEqual(result["status"], UNSUPPORTED)
        self.assertFalse(result["external_network_access"])
        self.assertFalse(result["host_network_namespace_modified"])

    def test_summary_preserves_directional_timeout_reason_without_overclassifying(self):
        records = [
            {"stage": "pinned.readiness", "status": "PASS", "peer_id_order": "A_LT_B",
             "requested_initiator_side": "A", "core_start_order": "a-first"},
            {"stage": "pinned.connectivity", "status": "TIMEOUT", "reason_code": "v3_connectivity_timeout",
             "failure_facts": {"category": "unknown", "code": "v3_connectivity_timeout"}},
            {"stage": "cleanup.pinned", "status": "PASS"},
            {"stage": "local-v3", "status": "TIMEOUT", "config_root_removed_after_run": True},
        ]
        result = _summarize(records)
        self.assertEqual(result["status"], "TIMEOUT")
        self.assertIn("v3_connectivity_timeout", result["failure_codes"])
        self.assertIn("unknown", result["failure_categories"])
        self.assertEqual(result["peer_id_order"], "A_LT_B")
        self.assertEqual(result["requested_initiator_side"], "A")

    def test_experiment_id_is_stable_for_equivalent_conditions(self):
        first = experiment_id("public-public", 20261208, {"delay_ms": 0, "loss_percent": 0})
        second = experiment_id("public-public", 20261208, {"loss_percent": 0, "delay_ms": 0})
        self.assertEqual(first, second)
        self.assertNotEqual(first, experiment_id("public-public", 20261209, {"delay_ms": 0, "loss_percent": 0}))
        self.assertNotEqual(first, experiment_id("public-public", 20261208, {"delay_ms": 10, "loss_percent": 0}))

    def test_prnl_core_measurements_are_separated_from_topology_support(self):
        self.assertEqual(TOPOLOGIES["public-public"].topology_setup, SUPPORTED)
        for name in ("nat-public", "public-nat", "double-nat", "cascaded-nat"):
            with self.subTest(name=name):
                self.assertEqual(TOPOLOGIES[name].topology_setup, SUPPORTED)
                self.assertEqual(TOPOLOGIES[name].core_experiment, "PASS")
        self.assertEqual(TOPOLOGIES["nat-nat"].core_attempt, "TIMEOUT")
        self.assertEqual(TOPOLOGIES["nat-nat-double-double"].topology_setup, SUPPORTED)
        self.assertEqual(TOPOLOGIES["nat-nat-double-double"].core_experiment, "NOT_RUN")
        self.assertEqual(TOPOLOGIES["cgnat"].topology_setup, UNSUPPORTED)
        self.assertEqual(TOPOLOGIES["hairpin-enabled"].topology_setup, APPROXIMATED)
        scenarios = {item["name"]: item["status"] for item in capability_matrix()["prnl_experiments"]}
        self.assertEqual(scenarios["cold-genesis-public-public-no-coordinator-relay-disabled"], "PASS")
        self.assertEqual(scenarios["nat-public"], "PASS")
        self.assertEqual(scenarios["three-core-nat-nat-coordinator-relay"], "PASS")
        self.assertEqual(scenarios["relay-preserved-after-dcutr-failure"], "PASS")
        self.assertEqual(scenarios["peer-assisted-candidate-exchange"], NOT_RUN)
        self.assertEqual(scenarios["dcutr-direct-upgrade"], "FAIL")

    def test_heterogeneous_nat_topologies_keep_both_peers_behind_distinct_nat_depths(self):
        lab = NamespaceLab.__new__(NamespaceLab)
        lab.delay_ms = 0
        lab.loss_percent = 0.0
        lab.seed = 7
        with mock.patch.object(NamespaceLab, "add_nat_side", return_value=1) as add_nat, \
             mock.patch.object(NamespaceLab, "ensure_peer_observers"), \
             mock.patch.object(NamespaceLab, "apply_link_conditions"), \
             mock.patch.object(NamespaceLab, "assert_isolated_fabric"):
            single_double = lab.build_topology("nat-nat-single-double")
            self.assertEqual(single_double["nat_layers"], [1, 2])
            self.assertEqual(single_double["router_count"], 3)
            self.assertEqual(add_nat.call_args_list, [
                mock.call("peer-a", side_index=1, layers=1, static_port_forward=False,
                          start_stun_observer=True),
                mock.call("peer-b", side_index=2, layers=2, static_port_forward=False,
                          start_stun_observer=True),
            ])
            add_nat.reset_mock()
            double_single = lab.build_topology("nat-nat-double-single")
            self.assertEqual(double_single["nat_layers"], [2, 1])
            self.assertEqual(double_single["router_count"], 3)
            self.assertEqual(add_nat.call_args_list, [
                mock.call("peer-a", side_index=1, layers=2, static_port_forward=False,
                          start_stun_observer=True),
                mock.call("peer-b", side_index=2, layers=1, static_port_forward=False,
                          start_stun_observer=True),
            ])
            add_nat.reset_mock()
            double_double = lab.build_topology("nat-nat-double-double")
            self.assertEqual(double_double["nat_layers"], [2, 2])
            self.assertEqual(double_double["router_count"], 4)
            self.assertEqual(add_nat.call_args_list, [
                mock.call("peer-a", side_index=1, layers=2, static_port_forward=False,
                          start_stun_observer=True),
                mock.call("peer-b", side_index=2, layers=2, static_port_forward=False,
                          start_stun_observer=True),
            ])
        self.assertEqual(single_double["mapping_model"], APPROXIMATED)
        self.assertEqual(double_single["filtering_model"], APPROXIMATED)
        self.assertEqual(double_double["mapping_model"], APPROXIMATED)
        self.assertEqual(TOPOLOGIES["nat-nat-double-double"].cgnat, False)
        self.assertEqual(TOPOLOGIES["cgnat"].topology_setup, UNSUPPORTED)

    def test_static_port_mapping_is_single_sided_and_explicitly_lab_only(self):
        self.assertEqual(TOPOLOGIES["nat-nat-single-double-portmap-a"].static_port_forward_side, "A")
        self.assertEqual(TOPOLOGIES["nat-nat-single-double-portmap-b"].static_port_forward_side, "B")
        self.assertIn("not UPnP/PCP", TOPOLOGIES["nat-nat-single-double-portmap-a"].reason)
        lab = NamespaceLab.__new__(NamespaceLab)
        lab.delay_ms = 0
        lab.loss_percent = 0.0
        lab.seed = 7
        with mock.patch.object(NamespaceLab, "add_nat_side", return_value=1) as add_nat, \
             mock.patch.object(NamespaceLab, "ensure_peer_observers"), \
             mock.patch.object(NamespaceLab, "apply_link_conditions"), \
             mock.patch.object(NamespaceLab, "assert_isolated_fabric"), \
             mock.patch.object(NamespaceLab, "verify_static_port_forwards",
                               return_value={"status": "PASS", "side": "A", "router_layers_verified": 1}):
            result = lab.build_topology("nat-nat-single-double-portmap-a")
        self.assertEqual(result["static_udp_port_forward_sides"], ["A"])
        self.assertEqual(result["static_udp_port_forward_evidence"]["status"], "PASS")
        self.assertEqual(add_nat.call_args_list, [
            mock.call("peer-a", side_index=1, layers=1, static_port_forward=True,
                      start_stun_observer=True),
            mock.call("peer-b", side_index=2, layers=2, static_port_forward=False,
                      start_stun_observer=True),
        ])

    def test_heterogeneous_nat_topology_check_probes_isolated_gateway_not_unmapped_peer(self):
        for name in ("nat-nat-single-double", "nat-nat-double-single", "udp-unavailable"):
            with self.subTest(name=name):
                self.assertEqual(_topology_probe_target(name), ("peer-a", "8.8.8.1"))

    def test_ordinary_kernel_nat_is_never_reported_as_exact(self):
        matrix = capability_matrix()
        self.assertEqual(NAT_BEHAVIORS["kernel-stateful-napt"]["status"], APPROXIMATED)
        self.assertEqual(matrix["exact_mapping_filtering_verification"], "VERIFIED")
        self.assertEqual(matrix["exact_mapping_filtering_scope"],
                         "standalone-emulator; kernel nftables NAT remains approximated")
        self.assertEqual(NAT_BEHAVIORS["endpoint-independent-mapping"]["status"], "VERIFIED")
        self.assertEqual(NAT_BEHAVIORS["address-dependent-mapping"]["status"], "VERIFIED")
        self.assertEqual(NAT_BEHAVIORS["address-port-dependent-mapping"]["status"], "VERIFIED")
        self.assertEqual(NAT_BEHAVIORS["endpoint-independent-filtering"]["status"], "VERIFIED")
        self.assertEqual(NAT_BEHAVIORS["address-dependent-filtering"]["status"], "VERIFIED")
        self.assertEqual(NAT_BEHAVIORS["address-port-dependent-filtering"]["status"], "VERIFIED")
        self.assertFalse(matrix["emulator_transparent_to_core"])

    def test_strategy_explorer_has_deterministic_seeded_levels_and_negative_control(self):
        levels = capability_matrix()["complexity_levels"]
        self.assertEqual(list(levels), ["Easy", "Medium", "Hard", "Extreme", "Nightmare"])
        for level in levels.values():
            self.assertIsInstance(level["seed"], int)
            self.assertTrue(level["scenarios"])
        nightmare = levels["Nightmare"]["scenarios"]
        negative = next(item for item in nightmare if item["topology"] == "no-route")
        self.assertEqual(negative["expected"], "NO_ROUTE")
        self.assertEqual(negative["status"], "VERIFIED")
        self.assertEqual(negative["core_observed"], "TIMEOUT")
        self.assertEqual(TOPOLOGIES["no-route"].core_attempt, "TIMEOUT")
        self.assertIn("isolated observer", capability_matrix()["core_nat_scope"])

    def test_udp_unavailable_v4_relay_is_verified_but_tcp_hole_punch_remains_failed(self):
        topology = TOPOLOGIES["udp-unavailable"]
        self.assertEqual(topology.topology_setup, SUPPORTED)
        self.assertEqual(topology.packet_model, APPROXIMATED)
        self.assertEqual(topology.core_experiment, "PASS")
        self.assertEqual(topology.core_attempt, "FAIL")
        self.assertEqual(topology.nat_layers_a, 1)
        self.assertEqual(topology.nat_layers_b, 1)
        extreme = capability_matrix()["complexity_levels"]["Extreme"]["scenarios"]
        result = next(item for item in extreme if item["topology"] == "udp-unavailable")
        self.assertEqual(result["status"], "INCONCLUSIVE")
        self.assertEqual(result["relay_application_path"], "PASS")
        self.assertEqual(result["dcutr_tcp_upgrade"], "FAIL")

    def test_experiment_id_rejects_unknown_topology_and_out_of_range_seed(self):
        with self.assertRaises(ValueError):
            experiment_id("not-a-topology", 1)
        with self.assertRaises(ValueError):
            experiment_id("public-public", -1)

    def test_namespace_launcher_replaces_only_lab_wildcard_listener_addresses(self):
        arguments = ["/tmp/pornaul", "daemon", "start", "-profile", "pair-a",
                     "-listen", "/ip4/0.0.0.0/tcp/0", "-listen", "/ip4/0.0.0.0/udp/0/quic-v1"]
        mapping = {"pair-a": {"pid": os.getpid(), "listen_ip": "198.18.0.10"}}
        result = namespace_command(arguments, "pair-a", mapping)
        self.assertIsNotNone(result)
        self.assertIn("/ip4/198.18.0.10/tcp/0", result)
        self.assertIn("/ip4/198.18.0.10/udp/0/quic-v1", result)
        self.assertIsNone(namespace_command(arguments, "pair-a", {"pair-a": os.getpid()}))

    def test_namespace_launcher_accepts_one_tcp_listener_for_isolated_tcp_only_core(self):
        arguments = ["/tmp/pornaul", "daemon", "start", "-profile", "pair-a",
                     "-listen", "/ip4/0.0.0.0/tcp/0"]
        mapping = {"pair-a": {"pid": os.getpid(), "listen_ip": "198.18.0.10"}}
        result = namespace_command(arguments, "pair-a", mapping)
        self.assertIsNotNone(result)
        self.assertIn("/ip4/198.18.0.10/tcp/0", result)
        self.assertIsNone(namespace_command(
            ["/tmp/pornaul", "daemon", "start", "-profile", "pair-a",
             "-listen", "/ip4/0.0.0.0/tcp/0", "-listen", "/ip4/127.0.0.1/tcp/0"],
            "pair-a", mapping))

    def test_namespace_launcher_allows_only_manual_local_stun_for_lab_binary(self):
        arguments = ["/lab/artifacts/pornaul-lab", "daemon", "start", "-profile", "pair-a",
                     "-external-stun-mode", "manual", "-listen", "/ip4/0.0.0.0/tcp/0",
                     "-listen", "/ip4/0.0.0.0/udp/0/quic-v1"]
        mapping = {"pair-a": {"pid": os.getpid(), "listen_ip": "10.64.11.2",
                               "observer_ip": "8.8.8.9", "expected_mapped_ip": "8.8.8.8"}}
        result = namespace_command(arguments, "pair-a", mapping)
        self.assertIsNotNone(result)
        self.assertIn("-lab-local-stun-provider", result)
        self.assertIn("8.8.8.9:3478", result)
        versioned_lab_binary = ["/lab/artifacts/pornaul-lab-nat63-eim", *arguments[1:]]
        self.assertIsNotNone(namespace_command(versioned_lab_binary, "pair-a", mapping))
        self.assertIsNone(namespace_command(
            [*arguments, "-external-stun-provider", "stun.example.net:3478"], "pair-a", mapping))
        self.assertIsNone(namespace_command(
            ["/lab/artifacts/pornaul-lab", *arguments[1:4], "-profile", "pair-a",
             "-external-stun-mode", "auto", "-listen", "/ip4/0.0.0.0/tcp/0",
             "-listen", "/ip4/0.0.0.0/udp/0/quic-v1"], "pair-a", mapping))

    def test_namespace_launcher_injects_only_isolated_observer_for_standard_core(self):
        arguments = ["/task/bin/pornaul", "daemon", "start", "-profile", "pair-a",
                     "-external-stun-mode", "manual", "-listen", "/ip4/0.0.0.0/tcp/0",
                     "-listen", "/ip4/0.0.0.0/udp/0/quic-v1"]
        mapping = {"pair-a": {"pid": os.getpid(), "listen_ip": "10.64.11.2",
                               "observer_ip": "8.8.8.9", "expected_mapped_ip": "8.8.8.8"}}
        result = namespace_command(arguments, "pair-a", mapping)
        self.assertIsNotNone(result)
        assert result is not None
        self.assertIn("-external-stun-provider", result)
        self.assertIn("-external-stun-only-provider", result)
        self.assertIn("8.8.8.9:3478", result)
        self.assertEqual(result.count("-external-stun-provider"), 1)
        self.assertEqual(result.count("-external-stun-only-provider"), 1)
        self.assertNotIn("-lab-local-stun-provider", result)

        auto_single_provider = ["/task/bin/pornaul", "daemon", "start", "-profile", "pair-a",
                                "-external-stun-mode", "auto", "-listen", "/ip4/0.0.0.0/tcp/0",
                                "-listen", "/ip4/0.0.0.0/udp/0/quic-v1"]
        automatic = namespace_command(auto_single_provider, "pair-a", mapping)
        self.assertIsNotNone(automatic)
        assert automatic is not None
        self.assertIn("-external-stun-deny-russian", automatic)
        self.assertIn("-external-stun-only-provider", automatic)
        self.assertIn("8.8.8.9:3478", automatic)
        self.assertEqual(automatic.count("-external-stun-provider"), 1)

        # This remains an ordinary standard Core start. Observer ports come
        # only from the protected namespace map; no lab-only predictor flag or
        # altered production policy enters the argument vector.
        mapped = {"pair-a": {**mapping["pair-a"], "observer_ports": list(range(3478, 3486))}}
        predictive = namespace_command(arguments, "pair-a", mapped)
        self.assertIsNotNone(predictive)
        assert predictive is not None
        self.assertIn("-external-stun-mode", predictive)
        self.assertEqual(predictive[predictive.index("-external-stun-mode") + 1], "auto")
        self.assertIn("-external-stun-deny-russian", predictive)
        self.assertEqual(predictive.count("-external-stun-provider"), 8)
        for port in range(3478, 3486):
            self.assertIn(f"8.8.8.9:{port}", predictive)
        self.assertNotIn("-external-stun-only-provider", predictive)
        self.assertNotIn("-lab-local-stun-provider", predictive)

        observer_ips = [f"8.8.8.{port}" for port in range(10, 18)]
        multi_address = {"pair-a": {**mapping["pair-a"], "observer_ip": observer_ips[0],
                                    "observer_ips": observer_ips}}
        multi_provider = namespace_command(auto_single_provider, "pair-a", multi_address)
        self.assertIsNotNone(multi_provider)
        assert multi_provider is not None
        self.assertEqual(multi_provider.count("-external-stun-provider"), 8)
        for address in observer_ips:
            self.assertIn(f"{address}:3478", multi_provider)
        self.assertNotIn("-external-stun-only-provider", multi_provider)
        for invalid in ([*observer_ips[:-1], "1.1.1.1"], [*observer_ips[:-1], observer_ips[-2]],
                        [*observer_ips[:-1], "8.8.8.9"]):
            self.assertIsNone(namespace_command(
                auto_single_provider, "pair-a", {"pair-a": {**mapping["pair-a"],
                                                              "observer_ip": observer_ips[0],
                                                              "observer_ips": invalid}}))

        auto = ["/task/bin/pornaul", "daemon", "start", "-profile", "pair-a",
                "-external-stun-mode=auto", "-listen", "/ip4/0.0.0.0/tcp/0"]
        caller_provider = [*arguments, "-external-stun-provider", "1.1.1.1:3478"]
        caller_inline_provider = [*arguments, "-external-stun-provider=8.8.8.9:3478"]
        caller_provider_only = [*arguments, "-external-stun-only-provider", "1.1.1.1:3478"]
        caller_russian_opt_in = [*arguments, "-external-stun-allow-russian"]
        outside = {"pair-a": {**mapping["pair-a"], "observer_ip": "1.1.1.1"}}
        no_observer = {"pair-a": {"pid": os.getpid(), "listen_ip": "10.64.11.2"}}
        for rejected, supplied_map in ((auto, no_observer), (caller_provider, mapping),
                                       (caller_inline_provider, mapping), (caller_provider_only, mapping),
                                       (caller_russian_opt_in, mapped),
                                       (arguments, outside)):
            self.assertIsNone(namespace_command(rejected, "pair-a", supplied_map))
        for invalid_ports in ([3478] * 8, [3478, 3479, 3480, 3481, 3482, 3483, 3484, 3500],
                              [3478, 3479, 3480, 3481, 3482, 3483, 3484, True], "3478-3485"):
            invalid_map = {"pair-a": {**mapping["pair-a"], "observer_ports": invalid_ports}}
            self.assertIsNone(namespace_command(arguments, "pair-a", invalid_map))

    def test_lab_operation_guard_accepts_only_isolated_observer_for_standard_or_lab_core(self):
        validate_lab_operation("lab", "pornaul-lab-nat63-eim", ["stun", "external"],
                               {"observer_ip": "8.8.8.9", "expected_mapped_ip": "8.8.8.8"})
        validate_lab_operation("lab", "pornaul", ["stun", "external"],
                               {"observer_ip": "8.8.8.9", "expected_mapped_ip": "8.8.8.8"})
        with self.assertRaises(HarnessError):
            validate_lab_operation("lab", "pornaul-lab-nat63-eim", ["stun", "external"], None)
        with self.assertRaises(HarnessError):
            validate_lab_operation("lab", "pornaul", ["stun", "external"],
                                   {"observer_ip": "1.1.1.1", "expected_mapped_ip": "8.8.8.8"})

    def test_local_stun_observer_reports_the_actual_packet_source(self):
        transaction = bytes(range(12))
        request = bytes.fromhex("000100002112a442") + transaction
        response = response_for(request, ("198.18.0.20", 42000))
        self.assertIsNotNone(response)
        assert response is not None
        self.assertEqual(response[:2], bytes.fromhex("0101"))
        self.assertEqual(response[8:20], transaction)
        self.assertEqual(response[25], 0x01)
        self.assertTrue(drop_observer_response(3479, {3479, 3482}))
        self.assertFalse(drop_observer_response(3480, {3479, 3482}))
        self.assertEqual(response[26:28], (42000 ^ (MAGIC_COOKIE >> 16)).to_bytes(2, "big"))
        encoded_address = int.from_bytes(response[28:32], "big")
        self.assertEqual(encoded_address ^ MAGIC_COOKIE, int.from_bytes(bytes((198, 18, 0, 20)), "big"))

    def test_local_stun_probe_requires_matching_transaction_and_xor_mapping(self):
        transaction = bytes(range(12))
        request = bytes.fromhex("000100002112a442") + transaction
        response = response_for(request, ("198.18.0.20", 42000))
        assert response is not None
        self.assertEqual(decode_binding_response(response, transaction), ("198.18.0.20", 42000))
        self.assertIsNone(decode_binding_response(response, bytes(reversed(transaction))))
        self.assertIsNone(decode_binding_response(response[:-1], transaction))


if __name__ == "__main__":
    unittest.main()
