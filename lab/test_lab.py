"""Dependency-free tests for portable lab models and safety limits."""

import unittest
import os
import signal
from pathlib import Path
from unittest import mock

from lab import cli as lab_cli
from lab.cli import _summarize
from lab.core_launcher import namespace_command
from lab.linux_backend import NamespaceLab
from lab.models import (
    APPROXIMATED,
    NAT_BEHAVIORS,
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
        process.wait.side_effect = [KeyboardInterrupt(), 0]
        with mock.patch.object(lab_cli.subprocess, "Popen", return_value=process):
            with self.assertRaises(KeyboardInterrupt):
                lab_cli._harness_run(Path("/unused/binary"), Path("/unused/result.jsonl"),
                                     "c05db9e", "1234567890abcdef1234", Path("/unused/map.json"), 20)
        process.send_signal.assert_called_once_with(signal.SIGINT)
        process.terminate.assert_not_called()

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
        self.assertTrue(lab.cleanup())
        self.assertEqual(holder.signal_sent, signal.SIGTERM)
        self.assertEqual(lab.holders, {})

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

    def test_only_verified_public_pair_is_enabled_for_prnl_core_measurement(self):
        self.assertEqual(TOPOLOGIES["public-public"].core_experiment, SUPPORTED)
        for name in ("nat-public", "nat-nat", "double-nat", "cgnat", "hairpin-enabled"):
            with self.subTest(name=name):
                self.assertEqual(TOPOLOGIES[name].core_experiment, UNSUPPORTED)
        scenarios = {item["name"]: item["status"] for item in capability_matrix()["prnl_experiments"]}
        self.assertEqual(scenarios["cold-genesis-no-coordinator-no-relay"], SUPPORTED)
        self.assertEqual(scenarios["cold-genesis-with-coordinator"], UNSUPPORTED)
        self.assertEqual(scenarios["cold-genesis-with-relay"], UNSUPPORTED)

    def test_ordinary_kernel_nat_is_never_reported_as_exact(self):
        matrix = capability_matrix()
        self.assertEqual(NAT_BEHAVIORS["kernel-stateful-napt"]["status"], APPROXIMATED)
        self.assertEqual(matrix["exact_mapping_filtering_verification"], UNSUPPORTED)
        self.assertEqual(NAT_BEHAVIORS["endpoint-independent-mapping"]["status"], UNSUPPORTED)
        self.assertEqual(NAT_BEHAVIORS["endpoint-independent-filtering"]["status"], UNSUPPORTED)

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


if __name__ == "__main__":
    unittest.main()
