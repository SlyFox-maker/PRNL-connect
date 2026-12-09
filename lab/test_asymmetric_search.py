"""Bounded search planning and evidence classification tests."""

import subprocess
import unittest
from pathlib import Path

from lab.asymmetric_search import DEFAULT_TOPOLOGIES, _read_attempt, classify_pair, plan_runs


class AsymmetricSearchTests(unittest.TestCase):
    def test_plan_pairs_cold_directions_and_balances_run_order(self):
        runs = plan_runs((7, 9))
        self.assertEqual(len(runs), 16)
        self.assertEqual({item["topology"] for item in runs}, set(DEFAULT_TOPOLOGIES))
        for offset in range(0, len(runs), 2):
            pair = runs[offset:offset + 2]
            self.assertEqual({item["direction"] for item in pair}, {"a-to-b", "b-to-a"})
            self.assertEqual({item["seed"] for item in pair}, {pair[0]["seed"]})
            self.assertEqual({item["topology"] for item in pair}, {pair[0]["topology"]})
            self.assertEqual({item["cold_state"] for item in pair}, {True})
            self.assertEqual({item["invite_pinning"] for item in pair}, {"pinned"})
        self.assertEqual(runs[0]["direction"], "a-to-b")
        self.assertEqual(runs[2]["direction"], "b-to-a")
        self.assertEqual(runs[0]["core_start_order"], "a-first")
        self.assertEqual(runs[2]["core_start_order"], "b-first")

    def test_plan_rejects_run_budget_overflow_and_unknown_topologies(self):
        with self.assertRaises(ValueError):
            plan_runs((1, 2, 3), DEFAULT_TOPOLOGIES)
        with self.assertRaises(ValueError):
            plan_runs((1,), ("nat-nat",))

    def test_resource_gate_before_namespace_start_is_not_misclassified_as_core_failure(self):
        completed = subprocess.CompletedProcess(
            [], 0,
            '{"status":"UNSUPPORTED","reason":"critically low available memory",'
            '"external_network_access":false,"host_network_namespace_modified":false}', "",
        )
        result = _read_attempt(Path("/unused"), completed)
        self.assertEqual(result["status"], "UNSUPPORTED")
        self.assertEqual(result["failure_category"], "preflight_resource_gate")
        self.assertEqual(result["namespace_cleanup"], "NOT_STARTED")

    @staticmethod
    def row(status, *, dialer=None):
        return {
            "status": status,
            "packet_evidence": {"status": "PASS"},
            "namespace_cleanup": "PASS",
            "harness_cleanup": "PASS",
            "authenticated_peer_and_session_proof": status == "PASS",
            "session_proof": "PASS" if status == "PASS" else "NOT_RUN",
            "path_classification": "Direct" if status == "PASS" else "unknown",
            "transport": "QUIC" if status == "PASS" else "unknown",
            "actual_connection_dialers": [dialer] if dialer else [],
        }

    def test_asymmetry_requires_packet_evidence_cleanup_auth_and_actual_dialer(self):
        self.assertEqual(classify_pair(self.row("TIMEOUT"), self.row("PASS", dialer="B")),
                         "ASYMMETRY_CANDIDATE")
        reverse = self.row("TIMEOUT")
        reverse["packet_evidence"]["status"] = "INCONCLUSIVE"
        self.assertEqual(classify_pair(self.row("TIMEOUT"), reverse), "INCONCLUSIVE")
        self.assertEqual(classify_pair(self.row("TIMEOUT"), self.row("PASS", dialer="A")),
                         "ASYMMETRY_CANDIDATE")
        self.assertEqual(classify_pair(self.row("TIMEOUT"), self.row("TIMEOUT")), "SYMMETRIC_TIMEOUT")
        self.assertEqual(classify_pair(self.row("PASS", dialer="B"), self.row("PASS", dialer="A")),
                         "SYMMETRIC_DIRECT_SUCCESS")
        self.assertEqual(classify_pair(self.row("TIMEOUT"), self.row("PASS")),
                         "MIXED_OR_UNCONFIRMED")


if __name__ == "__main__":
    unittest.main()
