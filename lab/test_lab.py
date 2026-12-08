"""Dependency-free tests for portable lab models and safety limits."""

import unittest
import os
import signal
import json
import tempfile
from types import SimpleNamespace
from pathlib import Path
from unittest import mock

from lab import cli as lab_cli
from lab.cli import _summarize
from lab.core_launcher import namespace_command
from lab.linux_backend import NamespaceLab
from lab.local_stun_observer import MAGIC_COOKIE, response_for
from lab.local_stun_probe import decode_binding_response
from lab.models import (
    APPROXIMATED,
    NAT_BEHAVIORS,
    NOT_RUN,
    SUPPORTED,
    TOPOLOGIES,
    UNSUPPORTED,
    capability_matrix,
    experiment_id,
)


class ExperimentModelTests(unittest.TestCase):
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
        self.assertEqual(TOPOLOGIES["cgnat"].topology_setup, UNSUPPORTED)
        self.assertEqual(TOPOLOGIES["hairpin-enabled"].topology_setup, APPROXIMATED)
        scenarios = {item["name"]: item["status"] for item in capability_matrix()["prnl_experiments"]}
        self.assertEqual(scenarios["cold-genesis-public-public-no-coordinator-relay-disabled"], "PASS")
        self.assertEqual(scenarios["nat-public"], "PASS")
        self.assertEqual(scenarios["three-core-nat-nat-coordinator-relay"], "PASS")
        self.assertEqual(scenarios["relay-preserved-after-dcutr-failure"], "PASS")
        self.assertEqual(scenarios["peer-assisted-candidate-exchange"], NOT_RUN)
        self.assertEqual(scenarios["dcutr-direct-upgrade"], "FAIL")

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
        self.assertIsNone(namespace_command(
            ["/tmp/pornaul", *arguments[1:]], "pair-a", mapping))
        self.assertIsNone(namespace_command(
            [*arguments, "-external-stun-provider", "stun.example.net:3478"], "pair-a", mapping))
        self.assertIsNone(namespace_command(
            ["/lab/artifacts/pornaul-lab", *arguments[1:4], "-profile", "pair-a",
             "-external-stun-mode", "auto", "-listen", "/ip4/0.0.0.0/tcp/0",
             "-listen", "/ip4/0.0.0.0/udp/0/quic-v1"], "pair-a", mapping))

    def test_local_stun_observer_reports_the_actual_packet_source(self):
        transaction = bytes(range(12))
        request = bytes.fromhex("000100002112a442") + transaction
        response = response_for(request, ("198.18.0.20", 42000))
        self.assertIsNotNone(response)
        assert response is not None
        self.assertEqual(response[:2], bytes.fromhex("0101"))
        self.assertEqual(response[8:20], transaction)
        self.assertEqual(response[25], 0x01)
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
