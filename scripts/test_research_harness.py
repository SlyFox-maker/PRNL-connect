#!/usr/bin/env python3
"""Dependency-free tests for the sanitized research harness helpers."""

import importlib.util
import tempfile
import unittest
from pathlib import Path

MODULE_PATH = Path(__file__).with_name("research_harness.py")
SPEC = importlib.util.spec_from_file_location("prnl_research_harness", MODULE_PATH)
assert SPEC and SPEC.loader
harness = importlib.util.module_from_spec(SPEC)
SPEC.loader.exec_module(harness)


class HarnessHelpersTest(unittest.TestCase):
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
        snapshot["ExternalSTUN"]["Policy"]["DenyRussian"] = False
        with self.assertRaises(harness.HarnessError):
            harness.verify_startup_config(snapshot, "auto")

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
        self.assertEqual(result["observed_provider_names"], ["Cloudflare"])
        self.assertNotIn(private_endpoint, str(result))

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
