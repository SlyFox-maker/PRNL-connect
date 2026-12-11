"""Independent real-UDP packet vectors for the isolated lab NAT emulator."""

from __future__ import annotations

import concurrent.futures
import os
import socket
import threading
import time
import unittest

from lab.nat_emulator import (MAX_ALLOWED_ENDPOINTS, MAX_MAPPINGS, NATConfig,
                              UDPNATEmulator, _assert_isolated,
                              stable_eim_apdf_reference_config)
from lab.tun_nat_reference import (StableEIMAPDFReference, parse_ipv4_udp)


class PacketVectorTests(unittest.TestCase):
    @classmethod
    def setUpClass(cls) -> None:
        _assert_isolated()

    def setUp(self) -> None:
        self.sockets: list[socket.socket] = []

    def tearDown(self) -> None:
        for sock in self.sockets:
            try:
                sock.close()
            except OSError:
                pass

    def bind(self, address: str, port: int) -> socket.socket:
        sock = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
        sock.bind((address, port))
        sock.settimeout(0.35)
        self.sockets.append(sock)
        return sock

    def release_since(self, start: int) -> None:
        for sock in self.sockets[start:]:
            try:
                sock.close()
            except OSError:
                pass
        del self.sockets[start:]

    def receive(self, sock: socket.socket) -> tuple[bytes, tuple[str, int]]:
        return sock.recvfrom(1201)

    def outbound(self, nat: UDPNATEmulator, client: socket.socket,
                 actor: socket.socket, payload: bytes = b"out") -> tuple[str, int]:
        nat.send(client, actor.getsockname(), payload)
        received, source = self.receive(actor)
        self.assertEqual(received, payload)
        return str(source[0]), int(source[1])

    def mapping_vector(self, model: str) -> list[int]:
        socket_start = len(self.sockets)
        config = NATConfig(mapping=model, allocation="sequential", port_first=40000,
                           port_last=40999, seed=50)
        try:
            with UDPNATEmulator(config) as nat:
                client = self.bind("127.0.0.2", 40501)
                actors = [self.bind("127.0.0.10", 45001),
                          self.bind("127.0.0.10", 45002),
                          self.bind("127.0.0.11", 45001)]
                return [self.outbound(nat, client, actor, f"map-{index}".encode())[1]
                        for index, actor in enumerate(actors)]
        finally:
            self.release_since(socket_start)

    def test_mapping_tuple_vectors_are_independently_observed(self) -> None:
        eim = self.mapping_vector("endpoint-independent")
        adm = self.mapping_vector("address-dependent")
        apdm = self.mapping_vector("address-port-dependent")
        self.assertEqual(len(set(eim)), 1, "EIM did not reuse one public UDP endpoint")
        self.assertEqual(adm[0], adm[1], "ADM changed mapping for a port change at the same IP")
        self.assertNotEqual(adm[0], adm[2], "ADM reused mapping across different remote IPs")
        self.assertEqual(len(set(apdm)), 3, "APDM did not allocate per full remote tuple")

    def test_stable_eim_apdf_reference_allows_only_after_both_peers_open_state(self) -> None:
        """Use real UDP sockets and fresh EIM/APDF mappings for each send order."""

        for order in ("a-first", "b-first", "simultaneous"):
            socket_start = len(self.sockets)
            try:
                with (UDPNATEmulator(stable_eim_apdf_reference_config(
                          external_ip="127.0.0.4", ingress_port=39101, seed=700)) as nat_a,
                      UDPNATEmulator(stable_eim_apdf_reference_config(
                          external_ip="127.0.0.5", ingress_port=39102, seed=701)) as nat_b):
                    client_a = self.bind("127.0.0.2", 41101)
                    client_b = self.bind("127.0.0.3", 41102)
                    observer_a = self.bind("127.0.0.10", 46101)
                    observer_a_other = self.bind("127.0.0.11", 46102)
                    observer_b = self.bind("127.0.0.10", 46103)
                    observer_b_other = self.bind("127.0.0.11", 46104)
                    attacker = self.bind("127.0.0.12", 46105)

                    mapped_a = self.outbound(nat_a, client_a, observer_a, b"A-observer-one")
                    mapped_a_other = self.outbound(
                        nat_a, client_a, observer_a_other, b"A-observer-two")
                    mapped_b = self.outbound(nat_b, client_b, observer_b, b"B-observer-one")
                    mapped_b_other = self.outbound(
                        nat_b, client_b, observer_b_other, b"B-observer-two")
                    self.assertEqual(mapped_a, mapped_a_other, "A mapping changed with destination")
                    self.assertEqual(mapped_b, mapped_b_other, "B mapping changed with destination")
                    self.assertNotEqual(mapped_a[1], client_a.getsockname()[1],
                                        "EIM reference accidentally relies on port preservation")
                    self.assertNotEqual(mapped_b[1], client_b.getsockname()[1],
                                        "EIM reference accidentally relies on port preservation")
                    self.assertNotEqual(mapped_a[1], mapped_b[1],
                                        "independent seeded allocators created reciprocal peer tuples")

                    attacker.sendto(b"unsolicited", mapped_a)
                    with self.assertRaises(socket.timeout):
                        client_a.recvfrom(1201)
                    attacker.sendto(b"unsolicited", mapped_b)
                    with self.assertRaises(socket.timeout):
                        client_b.recvfrom(1201)

                    if order == "a-first":
                        nat_a.send(client_a, mapped_b, b"A-first")
                        with self.assertRaises(socket.timeout):
                            client_b.recvfrom(1201)
                        nat_b.send(client_b, mapped_a, b"B-second")
                        self.assertEqual(client_a.recvfrom(1201)[0], b"B-second")
                    elif order == "b-first":
                        nat_b.send(client_b, mapped_a, b"B-first")
                        with self.assertRaises(socket.timeout):
                            client_a.recvfrom(1201)
                        nat_a.send(client_a, mapped_b, b"A-second")
                        self.assertEqual(client_b.recvfrom(1201)[0], b"A-second")
                    else:
                        barrier = threading.Barrier(3)

                        def simultaneous_send(nat: UDPNATEmulator, client: socket.socket,
                                              remote: tuple[str, int], payload: bytes) -> None:
                            barrier.wait(timeout=1)
                            nat.send(client, remote, payload)

                        with concurrent.futures.ThreadPoolExecutor(max_workers=2) as pool:
                            first = pool.submit(simultaneous_send, nat_a, client_a, mapped_b, b"A-check")
                            second = pool.submit(simultaneous_send, nat_b, client_b, mapped_a, b"B-check")
                            barrier.wait(timeout=1)
                            first.result(timeout=2)
                            second.result(timeout=2)
                        for client in (client_a, client_b):
                            try:
                                while True:
                                    client.recvfrom(1201)
                            except socket.timeout:
                                pass

                    # Once both exact peer endpoints have been contacted, both
                    # APDF filters permit real payload delivery in both ways.
                    nat_a.send(client_a, mapped_b, b"A-authorized")
                    self.assertEqual(client_b.recvfrom(1201)[0], b"A-authorized")
                    nat_b.send(client_b, mapped_a, b"B-authorized")
                    self.assertEqual(client_a.recvfrom(1201)[0], b"B-authorized")

                    self.assertGreaterEqual(nat_a.snapshot()["inbound_filtered"], 1)
                    self.assertGreaterEqual(nat_b.snapshot()["inbound_filtered"], 1)
                    self.assertEqual(nat_a.snapshot()["active_mappings"], 1)
                    self.assertEqual(nat_b.snapshot()["active_mappings"], 1)
            finally:
                self.release_since(socket_start)

    def test_tun_reference_preserves_reverse_peer_tuple_and_apdf_filter(self) -> None:
        """A filtered external tuple is dropped; an allowed reply keeps its source tuple."""
        socket_start = len(self.sockets)
        delivered: list[bytes] = []
        delivered_event = threading.Event()

        def inject(packet: bytes) -> None:
            delivered.append(packet)
            delivered_event.set()

        engine = StableEIMAPDFReference(
            internal_ip="127.0.0.2", external_ip="127.0.0.4",
            remote_ips={"127.0.0.10", "127.0.0.11"}, seed=901,
            deliver_packet=inject)
        try:
            internal = self.bind("127.0.0.2", 41121)
            peer_one = self.bind("127.0.0.10", 46121)
            peer_two = self.bind("127.0.0.11", 46122)
            wrong_port = self.bind("127.0.0.10", 46123)

            self.assertTrue(engine.outbound("127.0.0.2", 41121, "127.0.0.10", 46121, b"first"))
            first_payload, mapped_one = peer_one.recvfrom(1201)
            self.assertEqual(first_payload, b"first")
            self.assertTrue(engine.outbound("127.0.0.2", 41121, "127.0.0.11", 46122, b"second"))
            second_payload, mapped_two = peer_two.recvfrom(1201)
            self.assertEqual(second_payload, b"second")
            self.assertEqual(mapped_one, mapped_two, "EIM mapping changed with destination IP")
            self.assertNotEqual(mapped_one[1], internal.getsockname()[1],
                                "reference model accidentally relied on port preservation")

            wrong_port.sendto(b"wrong-port", mapped_one)
            deadline = time.monotonic() + 1
            while time.monotonic() < deadline and engine.snapshot()["inbound_filtered"] == 0:
                time.sleep(0.01)
            self.assertEqual(engine.snapshot()["inbound_filtered"], 1)
            self.assertEqual(delivered, [], "APDF-filtered packet was injected toward the LAN")

            peer_one.sendto(b"allowed-reply", mapped_one)
            self.assertTrue(delivered_event.wait(1), "allowed peer response was not injected")
            parsed = parse_ipv4_udp(delivered[0])
            self.assertIsNotNone(parsed)
            self.assertEqual(parsed, ("127.0.0.10", 46121, "127.0.0.2", 41121,
                                      b"allowed-reply"))
            self.assertEqual(engine.snapshot()["inbound_injected"], 1)
        finally:
            engine.close()
            self.release_since(socket_start)

    def filtering_vector(self, model: str) -> tuple[bool, bool, bool]:
        socket_start = len(self.sockets)
        config = NATConfig(mapping="endpoint-independent", filtering=model,
                           allocation="sequential", port_first=40000, port_last=40999)
        try:
            with UDPNATEmulator(config) as nat:
                client = self.bind("127.0.0.2", 40510)
                exact = self.bind("127.0.0.10", 45101)
                same_address_new_port = self.bind("127.0.0.10", 45102)
                other_address = self.bind("127.0.0.11", 45101)
                mapped = self.outbound(nat, client, exact)
                actors = (exact, same_address_new_port, other_address)
                accepted = []
                for index, actor in enumerate(actors):
                    actor.sendto(f"filter-{index}".encode(), mapped)
                    try:
                        payload, _ = client.recvfrom(1201)
                        accepted.append(payload == f"filter-{index}".encode())
                    except socket.timeout:
                        accepted.append(False)
                return tuple(accepted)  # type: ignore[return-value]
        finally:
            self.release_since(socket_start)

    def test_filtering_source_tuple_vectors_are_independently_observed(self) -> None:
        self.assertEqual(self.filtering_vector("endpoint-independent"), (True, True, True))
        self.assertEqual(self.filtering_vector("address-dependent"), (True, True, False))
        self.assertEqual(self.filtering_vector("address-port-dependent"), (True, False, False))

    def test_mapping_lifetime_expires_and_new_packet_gets_a_new_mapping(self) -> None:
        config = NATConfig(mapping="endpoint-independent", allocation="sequential",
                           lifetime_seconds=0.12, port_first=40000, port_last=40999)
        with UDPNATEmulator(config) as nat:
            client = self.bind("127.0.0.2", 40520)
            actor = self.bind("127.0.0.10", 45201)
            first = self.outbound(nat, client, actor, b"before-expiry")
            time.sleep(0.2)
            second = self.outbound(nat, client, actor, b"after-expiry")
            self.assertNotEqual(first[1], second[1])
            self.assertGreaterEqual(nat.snapshot()["expired"], 1)

    def allocation_vector(self, mode: str, seed: int = 77) -> list[int]:
        socket_start = len(self.sockets)
        config = NATConfig(mapping="endpoint-independent", allocation=mode, seed=seed,
                           port_first=40000, port_last=40999)
        try:
            with UDPNATEmulator(config) as nat:
                actor = self.bind("127.0.0.10", 45301)
                results = []
                for port in (40531, 40532, 40533):
                    client = self.bind("127.0.0.2", port)
                    results.append(self.outbound(nat, client, actor, b"allocation")[1])
                return results
        finally:
            self.release_since(socket_start)

    def test_port_preservation_sequential_and_seeded_random_allocation(self) -> None:
        preserved = self.allocation_vector("preserve")
        sequential = self.allocation_vector("sequential")
        random_a = self.allocation_vector("random", 901)
        random_b = self.allocation_vector("random", 901)
        self.assertEqual(preserved, [40531, 40532, 40533])
        self.assertEqual(sequential, [40000, 40001, 40002])
        self.assertEqual(random_a, random_b)
        self.assertEqual(len(set(random_a)), 3)

    def hairpin_vector(self, enabled: bool) -> bool:
        socket_start = len(self.sockets)
        config = NATConfig(mapping="endpoint-independent", filtering="endpoint-independent",
                           allocation="sequential", port_first=40000, port_last=40999,
                           hairpin=enabled)
        try:
            with UDPNATEmulator(config) as nat:
                client_b = self.bind("127.0.0.3", 40540)
                client_a = self.bind("127.0.0.2", 40541)
                observer = self.bind("127.0.0.10", 45401)
                mapped_b = self.outbound(nat, client_b, observer, b"register-b")
                nat.send(client_a, mapped_b, b"hairpin")
                try:
                    payload, _ = client_b.recvfrom(1201)
                    return payload == b"hairpin"
                except socket.timeout:
                    return False
        finally:
            self.release_since(socket_start)

    def test_hairpin_enabled_and_disabled_are_packet_verified(self) -> None:
        self.assertTrue(self.hairpin_vector(True))
        self.assertFalse(self.hairpin_vector(False))

    def test_mapping_updates_are_safe_under_concurrent_endpoint_changes(self) -> None:
        config = NATConfig(mapping="endpoint-independent", allocation="sequential",
                           port_first=40000, port_last=40999)
        with UDPNATEmulator(config) as nat:
            client = self.bind("127.0.0.2", 40560)
            actors = [self.bind("127.0.0.10", 45501), self.bind("127.0.0.11", 45502)]

            def send(index: int) -> tuple[str, int]:
                nat.send(client, actors[index].getsockname(), f"parallel-{index}".encode())
                payload, source = self.receive(actors[index])
                self.assertEqual(payload, f"parallel-{index}".encode())
                return str(source[0]), int(source[1])

            with concurrent.futures.ThreadPoolExecutor(max_workers=2) as pool:
                observed = list(pool.map(send, (0, 1)))
            self.assertEqual(observed[0], observed[1])
            self.assertEqual(nat.snapshot()["active_mappings"], 1)

    def test_filter_remote_endpoint_set_is_bounded(self) -> None:
        config = NATConfig(mapping="address-dependent", filtering="address-dependent",
                           port_first=40000, port_last=40999)
        with UDPNATEmulator(config) as nat:
            client = self.bind("127.0.0.2", 40570)
            for port in range(46000, 46000 + MAX_ALLOWED_ENDPOINTS + 1):
                nat.send(client, ("127.0.0.10", port), b"bounded")
            deadline = time.monotonic() + 2
            while time.monotonic() < deadline:
                snapshot = nat.snapshot()
                if snapshot["outbound"] + snapshot["resource_drops"] >= MAX_ALLOWED_ENDPOINTS + 1:
                    break
                time.sleep(0.01)
            snapshot = nat.snapshot()
            self.assertEqual(snapshot["active_mappings"], 1)
            self.assertEqual(snapshot["resource_drops"], 1)

    def test_resource_bounds_and_invalid_external_addresses_are_enforced(self) -> None:
        with self.assertRaises(ValueError):
            NATConfig(port_first=40000, port_last=42000).validate()
        with self.assertRaises(ValueError):
            NATConfig(external_ip="192.0.2.1").validate()
        with self.assertRaises(ValueError):
            NATConfig(seed=2**63).validate()
        self.assertEqual(MAX_MAPPINGS, 256)

    def test_shutdown_cancels_all_mapping_workers(self) -> None:
        nat = UDPNATEmulator(NATConfig(port_first=40000, port_last=40999))
        client = self.bind("127.0.0.2", 40580)
        actor = self.bind("127.0.0.10", 45601)
        self.outbound(nat, client, actor)
        readers = [entry.reader for entry in nat._entries.values()]
        nat.close()
        self.assertFalse(nat._worker.is_alive())
        self.assertTrue(all(reader is not None and not reader.is_alive() for reader in readers))
        self.assertEqual(nat.snapshot()["active_mappings"], 0)


if __name__ == "__main__":
    unittest.main()
