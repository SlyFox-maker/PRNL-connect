import ipaddress
import unittest

from lab.pcp_gateway_fixture import (IX, LAN, MAX_LEASE_SECONDS, bounded_lifetime,
                                    external_mapping_scope, response_header, v4mapped)
from lab.linux_backend import LabError, pcp_gateway_router_index


class PCPGatewayFixtureTests(unittest.TestCase):
    def test_fixture_address_ranges_are_isolated(self):
        self.assertIn(ipaddress.IPv4Address("8.8.8.21"), IX)
        self.assertIn(ipaddress.IPv4Address("10.64.12.1"), LAN)
        self.assertNotIn(ipaddress.IPv4Address("192.0.2.1"), IX)

    def test_response_header_uses_pcp_epoch_and_reserved_bytes(self):
        response = response_header(1, 0, 60, ipaddress.IPv4Address("8.8.8.21"))
        self.assertEqual(len(response), 24)
        self.assertEqual(response[:4], bytes((2, 0x81, 0, 0)))
        self.assertEqual(int.from_bytes(response[4:8], "big"), 60)
        self.assertGreater(int.from_bytes(response[8:12], "big"), 0)
        self.assertEqual(response[12:24], bytes(12))

    def test_ipv4_mapped_address_encoding(self):
        self.assertEqual(v4mapped(ipaddress.IPv4Address("8.8.8.21")),
                         bytes(10) + b"\xff\xff" + bytes((8, 8, 8, 21)))

    def test_granted_lifetime_is_bounded(self):
        self.assertEqual(bounded_lifetime(MAX_LEASE_SECONDS * 3), MAX_LEASE_SECONDS)
        self.assertEqual(bounded_lifetime(30), 30)

    def test_inner_pcp_mapping_is_classified_as_private_upstream(self):
        self.assertEqual(external_mapping_scope("10.64.14.2"), "PRIVATE_UPSTREAM")
        self.assertEqual(external_mapping_scope("8.8.8.22"), "PUBLIC_EDGE")
        with self.assertRaises(ValueError):
            external_mapping_scope("192.0.2.1")

    def test_pcp_gateway_selects_only_supported_depth(self):
        self.assertEqual(pcp_gateway_router_index("inner", 2), 0)
        self.assertEqual(pcp_gateway_router_index("edge", 1), 0)
        for layer, count in (("inner", 1), ("edge", 2), ("other", 2)):
            with self.assertRaises(LabError):
                pcp_gateway_router_index(layer, count)


if __name__ == "__main__":
    unittest.main()
