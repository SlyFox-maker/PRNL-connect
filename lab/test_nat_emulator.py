"""Independent real-UDP packet vectors for the isolated lab NAT emulator."""

from __future__ import annotations

import concurrent.futures
import hashlib
import json
import os
import random
import socket
import threading
import time
import unittest

from lab.nat_emulator import (MAX_ALLOWED_ENDPOINTS, MAX_MAPPINGS, NATConfig,
                              UDPNATEmulator, _assert_isolated,
                              stable_eim_apdf_reference_config)
from lab.tun_nat_reference import (StableEIMAPDFReference, TransparentUDPReference,
                                   parse_ipv4_udp)
from lab.predictive_nat_models import (estimate_poisson_rate, evm_prediction_offset,
                                      poisson_count, psm_prediction_offset,
                                      repeated_cycle_next_increment)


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

    def test_transparent_reference_mapping_dimensions_use_observed_remote_tuples(self) -> None:
        """Calibrate transparent mapping reuse with real UDP datagrams."""
        observed: dict[str, list[tuple[str, int]]] = {}
        for mapping in ("endpoint-independent", "address-dependent", "address-port-dependent"):
            socket_start = len(self.sockets)
            engine = TransparentUDPReference(
                internal_ip="127.0.0.2", external_ip="127.0.0.4",
                remote_ips={"127.0.0.10", "127.0.0.11"}, mapping=mapping,
                filtering="endpoint-independent", seed=1901, deliver_packet=lambda _packet: None)
            try:
                internal = self.bind("127.0.0.2", 0)
                same_ip_one = self.bind("127.0.0.10", 0)
                same_ip_two = self.bind("127.0.0.10", 0)
                other_ip = self.bind("127.0.0.11", 0)
                remote_sockets = (same_ip_one, same_ip_two, other_ip)
                mappings = []
                for index, remote in enumerate(remote_sockets):
                    self.assertTrue(engine.outbound("127.0.0.2", internal.getsockname()[1],
                                                    remote.getsockname()[0], remote.getsockname()[1],
                                                    f"mapping-{index}".encode()))
                    payload, source = remote.recvfrom(1201)
                    self.assertEqual(payload, f"mapping-{index}".encode())
                    mappings.append((str(source[0]), int(source[1])))
                observed[mapping] = mappings
                snapshot = engine.snapshot()
                self.assertEqual(snapshot["mapping"], mapping)
                remote_hashes = {value for row in snapshot["mappings"]
                                 for value in row["contacted_remote_ip_hashes"]}
                self.assertEqual(remote_hashes, {
                    hashlib.sha256(address.encode("ascii")).hexdigest()[:16]
                    for address in ("127.0.0.10", "127.0.0.11")})
                self.assertNotIn("127.0.0.10", json.dumps(snapshot))
                self.assertNotIn("127.0.0.11", json.dumps(snapshot))
            finally:
                engine.close()
                self.release_since(socket_start)

        self.assertEqual(observed["endpoint-independent"][0],
                         observed["endpoint-independent"][1])
        self.assertEqual(observed["endpoint-independent"][0],
                         observed["endpoint-independent"][2])
        self.assertEqual(observed["address-dependent"][0],
                         observed["address-dependent"][1])
        self.assertNotEqual(observed["address-dependent"][0],
                            observed["address-dependent"][2])
        self.assertNotEqual(observed["address-port-dependent"][0],
                            observed["address-port-dependent"][1])
        self.assertNotEqual(observed["address-port-dependent"][0],
                            observed["address-port-dependent"][2])

    def test_transparent_reference_filtering_dimensions_are_independent(self) -> None:
        """Verify same-IP/different-port and different-IP inbound filtering vectors."""
        results: dict[str, tuple[bool, bool]] = {}
        for filtering in ("endpoint-independent", "address-dependent", "address-port-dependent"):
            socket_start = len(self.sockets)
            delivered: list[bytes] = []
            delivered_event = threading.Event()

            def inject(packet: bytes) -> None:
                delivered.append(packet)
                delivered_event.set()

            engine = TransparentUDPReference(
                internal_ip="127.0.0.2", external_ip="127.0.0.4",
                remote_ips={"127.0.0.10", "127.0.0.11"},
                mapping="endpoint-independent", filtering=filtering, seed=1902,
                deliver_packet=inject)
            try:
                internal = self.bind("127.0.0.2", 0)
                contacted = self.bind("127.0.0.10", 0)
                same_ip_other_port = self.bind("127.0.0.10", 0)
                other_ip = self.bind("127.0.0.11", 0)
                self.assertTrue(engine.outbound(
                    "127.0.0.2", internal.getsockname()[1], contacted.getsockname()[0],
                    contacted.getsockname()[1], b"open-state"))
                self.assertEqual(contacted.recvfrom(1201)[0], b"open-state")
                mapped = next(iter(engine._entries.values())).external

                same_ip_other_port.sendto(b"same-ip", mapped)
                same_ip_allowed = delivered_event.wait(0.4)
                if same_ip_allowed:
                    delivered_event.clear()
                other_ip.sendto(b"other-ip", mapped)
                other_ip_allowed = delivered_event.wait(0.4)
                results[filtering] = (same_ip_allowed, other_ip_allowed)

                expected = {
                    "endpoint-independent": (True, True),
                    "address-dependent": (True, False),
                    "address-port-dependent": (False, False),
                }[filtering]
                self.assertEqual(results[filtering], expected,
                                 f"transparent {filtering} behavior did not match packet vectors")
                self.assertEqual(engine.snapshot()["filtering"], filtering)
                if same_ip_allowed:
                    self.assertEqual(parse_ipv4_udp(delivered[0]),
                                     (str(same_ip_other_port.getsockname()[0]),
                                      same_ip_other_port.getsockname()[1],
                                      "127.0.0.2", internal.getsockname()[1], b"same-ip"))
            finally:
                engine.close()
                self.release_since(socket_start)

    def test_transparent_reference_peer_quic_filter_preserves_stun_and_dtls(self) -> None:
        """The opt-in transport policy blocks QUIC only on peer tuples."""
        socket_start = len(self.sockets)
        delivered: list[bytes] = []
        engine = TransparentUDPReference(
            internal_ip="127.0.0.2", external_ip="127.0.0.4",
            remote_ips={"127.0.0.10", "127.0.0.11"}, peer_ips={"127.0.0.10"},
            block_peer_quic=True, mapping="endpoint-independent",
            filtering="endpoint-independent", seed=1904, deliver_packet=delivered.append)
        try:
            internal = self.bind("127.0.0.2", 41132)
            peer = self.bind("127.0.0.10", 46132)
            observer = self.bind("127.0.0.11", 3478)
            local_port, peer_port = internal.getsockname()[1], peer.getsockname()[1]
            observer_port = observer.getsockname()[1]

            self.assertFalse(engine.outbound("127.0.0.2", local_port, "127.0.0.10", peer_port,
                                              b"\xc0quic"))
            self.assertTrue(engine.outbound("127.0.0.2", local_port, "127.0.0.10", peer_port,
                                            b"\x16dtls"))
            self.assertEqual(peer.recvfrom(1201)[0], b"\x16dtls")
            self.assertTrue(engine.outbound("127.0.0.2", local_port, "127.0.0.11", observer_port,
                                            b"\x00\x01stun"))
            self.assertEqual(observer.recvfrom(1201)[0], b"\x00\x01stun")

            mapped = next(iter(engine._entries.values())).external
            peer.sendto(b"\x40quic-reply", mapped)
            deadline = time.monotonic() + 1
            while time.monotonic() < deadline and engine.snapshot()["peer_quic_inbound_drops"] == 0:
                time.sleep(0.01)
            self.assertEqual(engine.snapshot()["peer_quic_inbound_drops"], 1)
            peer.sendto(b"\x17dtls-reply", mapped)
            deadline = time.monotonic() + 1
            while time.monotonic() < deadline and not delivered:
                time.sleep(0.01)
            self.assertTrue(delivered, "DTLS-like peer datagram was incorrectly filtered")
            snapshot = engine.snapshot()
            self.assertEqual(snapshot["peer_quic_outbound_drops"], 1)
            self.assertEqual(snapshot["peer_quic_inbound_drops"], 1)
            self.assertTrue(snapshot["peer_quic_blocked"])
        finally:
            engine.close()
            self.release_since(socket_start)

    def test_transparent_reference_mapping_lifetime_expires(self) -> None:
        """The TUN reference expires an idle endpoint mapping and allocates anew."""
        socket_start = len(self.sockets)
        engine = TransparentUDPReference(
            internal_ip="127.0.0.2", external_ip="127.0.0.4",
            remote_ips={"127.0.0.10"}, mapping="endpoint-independent",
            filtering="address-port-dependent", lifetime_seconds=0.12, seed=1903,
            deliver_packet=lambda _packet: None)
        try:
            internal = self.bind("127.0.0.2", 41131)
            peer = self.bind("127.0.0.10", 46131)
            local_port = internal.getsockname()[1]
            remote_port = peer.getsockname()[1]
            self.assertTrue(engine.outbound("127.0.0.2", local_port, "127.0.0.10",
                                            remote_port, b"before-expiry"))
            peer.recvfrom(1201)
            first_mapping = next(iter(engine._entries.values())).external
            deadline = time.monotonic() + 1
            while time.monotonic() < deadline and engine.snapshot()["active_mappings"]:
                time.sleep(0.02)
            snapshot = engine.snapshot()
            self.assertEqual(snapshot["active_mappings"], 0)
            self.assertGreaterEqual(snapshot["mapping_expired"], 1)
            self.assertTrue(engine.outbound("127.0.0.2", local_port, "127.0.0.10",
                                            remote_port, b"after-expiry"))
            peer.recvfrom(1201)
            second_mapping = next(iter(engine._entries.values())).external
            self.assertNotEqual(first_mapping, second_mapping)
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

    def test_variable_increment_prediction_packet_delivery_and_phase_loss(self) -> None:
        def run_pair(hidden_allocations: int, seed_offset: int) -> tuple[int, int, bool]:
            socket_start = len(self.sockets)
            try:
                with (UDPNATEmulator(NATConfig(
                          mapping="address-port-dependent", filtering="address-port-dependent",
                          allocation="variable-increment", allocation_pattern=(1, 3, 2),
                          port_first=43200, port_last=43327, seed=seed_offset,
                          external_ip="127.0.0.4", ingress_port=39411 + seed_offset)) as nat_a,
                      UDPNATEmulator(NATConfig(
                          mapping="endpoint-independent", filtering="endpoint-independent",
                          allocation="seeded-sequential", port_first=43400, port_last=43527,
                          seed=80 + seed_offset, external_ip="127.0.0.5",
                          ingress_port=39421 + seed_offset)) as nat_b):
                    client_a = self.bind("127.0.0.2", 42200 + seed_offset)
                    client_b = self.bind("127.0.0.3", 42300 + seed_offset)
                    mapped_samples: list[int] = []
                    for index in range(7):
                        observer = self.bind("127.0.0.10", 47200 + index)
                        mapped_samples.append(self.outbound(
                            nat_a, client_a, observer, f"cycle-sample-{index}".encode())[1])
                    deltas = [right - left for left, right in zip(mapped_samples, mapped_samples[1:])]
                    predicted_increment = repeated_cycle_next_increment(deltas)
                    self.assertEqual(deltas, [1, 3, 2, 1, 3, 2])
                    self.assertEqual(predicted_increment, 1)
                    self.assertEqual(deltas[-1], 2, "last-delta baseline must differ from the cycle prediction")

                    observer_b = self.bind("127.0.0.11", 48201 + seed_offset)
                    mapped_b = self.outbound(nat_b, client_b, observer_b, b"peer-b-observer")
                    for index in range(hidden_allocations):
                        hidden_actor = self.bind("127.0.0.12", 48300 + index)
                        self.outbound(nat_a, client_a, hidden_actor, b"interleaved-allocation")

                    # The first check creates the target-specific APDM mapping and
                    # opens exactly the stateful return filter used by this pair.
                    nat_a.send(client_a, mapped_b, b"open-peer-flow")
                    self.assertEqual(self.receive(client_b)[0], b"open-peer-flow")
                    key = (str(client_a.getsockname()[0]), int(client_a.getsockname()[1]),
                           mapped_b[0], mapped_b[1])
                    with nat_a._lock:
                        target = nat_a._entries.get(key)
                        self.assertIsNotNone(target, "peer-specific mapping was not created")
                        actual_port = target.external[1]
                    candidate = ("127.0.0.4", mapped_samples[-1] + int(predicted_increment))
                    actual_increment = actual_port - mapped_samples[-1]
                    nat_b.send(client_b, candidate, b"predicted-cycle-candidate")
                    try:
                        delivered = self.receive(client_a)[0] == b"predicted-cycle-candidate"
                    except socket.timeout:
                        delivered = False
                    self.assertEqual(delivered, actual_increment == predicted_increment,
                                     "candidate delivery disagreed with observed peer mapping")
                    return int(predicted_increment), actual_increment, delivered
            finally:
                self.release_since(socket_start)

        stable = run_pair(hidden_allocations=0, seed_offset=1)
        shifted = run_pair(hidden_allocations=1, seed_offset=2)
        self.assertEqual(stable, (1, 1, True))
        self.assertEqual(shifted, (1, 4, False))

    def test_single_next_port_prediction_for_seeded_sequential_apdm_pair(self) -> None:
        """A one-port N+1 prediction is packet-tested, not treated as Core proof."""

        def run_pair(
            *, predict_next: bool, seed_offset: int,
        ) -> tuple[int, int, dict[str, set[bytes]]]:
            socket_start = len(self.sockets)
            try:
                with (UDPNATEmulator(NATConfig(
                          mapping="address-port-dependent", filtering="address-port-dependent",
                          allocation="seeded-sequential", port_first=43000, port_last=43127,
                          seed=20 + seed_offset, external_ip="127.0.0.4", ingress_port=39201)) as nat_a,
                      UDPNATEmulator(NATConfig(
                          mapping="address-port-dependent", filtering="address-port-dependent",
                          allocation="seeded-sequential", port_first=43000, port_last=43127,
                          seed=30 + seed_offset, external_ip="127.0.0.5", ingress_port=39202)) as nat_b):
                    client_a = self.bind("127.0.0.2", 41131 + seed_offset)
                    client_b = self.bind("127.0.0.3", 41141 + seed_offset)
                    observer_a = self.bind("127.0.0.10", 46201 + seed_offset)
                    observer_b = self.bind("127.0.0.11", 46202 + seed_offset)
                    mapped_a = self.outbound(nat_a, client_a, observer_a, b"observer-a")
                    mapped_b = self.outbound(nat_b, client_b, observer_b, b"observer-b")
                    offset = 1 if predict_next else 0
                    target_a = (mapped_a[0], mapped_a[1] + offset)
                    target_b = (mapped_b[0], mapped_b[1] + offset)

                    # The first datagrams create each peer-specific APDM mapping.
                    # The second pair is a bounded retransmission after both maps
                    # exist, just as a connectivity check may be retransmitted.
                    nat_a.send(client_a, target_b, b"open-a")
                    nat_b.send(client_b, target_a, b"open-b")
                    deadline = time.monotonic() + 1.0
                    while (nat_a.snapshot()["outbound"] < 2 or nat_b.snapshot()["outbound"] < 2):
                        if time.monotonic() >= deadline:
                            self.fail("peer-specific mappings were not created")
                        time.sleep(0.002)

                    if predict_next:
                        with nat_a._lock, nat_b._lock:
                            self.assertIn(target_a[1], nat_a._ports)
                            self.assertIn(target_b[1], nat_b._ports)
                    nat_a.send(client_a, target_b, b"retry-a")
                    nat_b.send(client_b, target_a, b"retry-b")

                    received: dict[str, set[bytes]] = {"a": set(), "b": set()}
                    for side, sock in (("a", client_a), ("b", client_b)):
                        sock.settimeout(0.5)
                        try:
                            while True:
                                payload, _ = sock.recvfrom(1201)
                                received[side].add(payload)
                        except TimeoutError:
                            pass
                    return (nat_a.snapshot()["inbound_allowed"] + nat_b.snapshot()["inbound_allowed"],
                            nat_a.snapshot()["inbound_filtered"] + nat_b.snapshot()["inbound_filtered"],
                            received)
            finally:
                self.release_since(socket_start)

        baseline_allowed, baseline_filtered, baseline_received = run_pair(
            predict_next=False, seed_offset=0)
        predicted_allowed, predicted_filtered, predicted_received = run_pair(
            predict_next=True, seed_offset=1)
        self.assertEqual(baseline_allowed, 0, "observer-facing ports unexpectedly passed APDM/APDF")
        self.assertGreater(baseline_filtered, 0, "baseline did not record strict filtering")
        self.assertEqual(baseline_received, {"a": set(), "b": set()})
        self.assertGreater(predicted_allowed, 0, "the single predicted mapping pair was not delivered")
        self.assertEqual(predicted_filtered, 0, "predicted mapping packets were unexpectedly filtered")
        self.assertIn(b"retry-b", predicted_received["a"])
        self.assertIn(b"retry-a", predicted_received["b"])

    def test_bounded_predictor_packet_pairs_on_asymmetric_apdm_eim(self) -> None:
        """Compare one N+1/EVM/PSM candidate on real UDP test NAT endpoints.

        APDM/APDF is used only on A; B is EIM/EIF. Each method gets the same
        deterministic per-seed allocation history in a fresh NAT state. The
        traffic generator and rate values are synthetic controls, not device
        observations or a traversal-rate estimate.
        """
        trials = 20
        interval_seconds = 0.020
        delay_seconds = 0.080
        true_rate = 30.0
        methods = ("n_plus_1", "evm", "psm")
        successful = {method: 0 for method in methods}
        count_observations = {method: 0 for method in methods}

        def run_pair(method: str, trial_seed: int) -> tuple[bool, bool]:
            socket_start = len(self.sockets)
            seed_offset = trial_seed - 641401
            try:
                with (UDPNATEmulator(NATConfig(
                          mapping="address-port-dependent", filtering="address-port-dependent",
                          allocation="seeded-sequential", port_first=43000, port_last=43127,
                          seed=31 + seed_offset, external_ip="127.0.0.4", ingress_port=39301)) as nat_a,
                      UDPNATEmulator(NATConfig(
                          mapping="endpoint-independent", filtering="endpoint-independent",
                          allocation="seeded-sequential", port_first=43000, port_last=43127,
                          seed=71 + seed_offset, external_ip="127.0.0.5", ingress_port=39302)) as nat_b):
                    client_a = self.bind("127.0.0.2", 41300 + seed_offset)
                    client_b = self.bind("127.0.0.3", 41400 + seed_offset)
                    observer_b = self.bind("127.0.0.11", 46000 + seed_offset)
                    mapped_b = self.outbound(nat_b, client_b, observer_b, b"b-observer")

                    traffic_rng = random.Random(trial_seed)
                    sample_ports: list[int] = []
                    observer_index = 0

                    def allocate_hidden(count: int, label: bytes) -> None:
                        nonlocal observer_index
                        for hidden_index in range(count):
                            observer = self.bind("127.0.0.10", 47000 + observer_index)
                            observer_index += 1
                            self.outbound(nat_a, client_a, observer,
                                          label + str(hidden_index).encode())

                    initial_observer = self.bind("127.0.0.10", 47000 + observer_index)
                    observer_index += 1
                    first_sample = self.outbound(nat_a, client_a, initial_observer, b"training-anchor")
                    sample_ports.append(first_sample[1])
                    for sample_index in range(1, 21):
                        hidden = poisson_count(true_rate * interval_seconds, traffic_rng)
                        allocate_hidden(hidden, b"training-hidden-")
                        observer = self.bind("127.0.0.10", 47000 + observer_index)
                        observer_index += 1
                        sample = self.outbound(nat_a, client_a, observer,
                                               f"training-sample-{sample_index}".encode())
                        sample_ports.append(sample[1])

                    deltas = [right - left for left, right in zip(sample_ports, sample_ports[1:])]
                    lambda_hat = estimate_poisson_rate(deltas, interval_seconds)
                    delay_hidden = poisson_count(true_rate * delay_seconds, traffic_rng)
                    allocate_hidden(delay_hidden, b"delay-hidden-")
                    actual_offset = 1 + delay_hidden
                    if method == "n_plus_1":
                        predicted_offset = 1
                    elif method == "evm":
                        predicted_offset = evm_prediction_offset(lambda_hat, interval_seconds, delay_seconds)
                    else:
                        predicted_offset = psm_prediction_offset(
                            lambda_hat, interval_seconds, delay_seconds,
                            random.Random(trial_seed + 10000))

                    candidate = ("127.0.0.4", sample_ports[-1] + predicted_offset)
                    if not 1024 <= candidate[1] <= 65535:
                        self.fail("bounded predictor produced an out-of-range test candidate")

                    # A creates its peer-specific APDM mapping; B's EIM/EIF
                    # mapped endpoint already exists and receives the packet.
                    nat_a.send(client_a, mapped_b, b"peer-a")
                    self.assertEqual(self.receive(client_b)[0], b"peer-a")
                    key = (str(client_a.getsockname()[0]), int(client_a.getsockname()[1]),
                           mapped_b[0], mapped_b[1])
                    with nat_a._lock:
                        peer_mapping = nat_a._entries.get(key)
                        self.assertIsNotNone(peer_mapping, "peer-specific APDM mapping was not created")
                        actual_mapping_port = peer_mapping.external[1]
                    self.assertEqual(actual_mapping_port - sample_ports[-1], actual_offset)

                    nat_b.send(client_b, candidate, b"peer-b")
                    try:
                        self.assertEqual(self.receive(client_a)[0], b"peer-b")
                        delivered = True
                    except (TimeoutError, socket.timeout):
                        delivered = False
                    self.assertEqual(delivered, predicted_offset == actual_offset,
                                     "packet outcome disagreed with calibrated mapping tuple")
                    return delivered, predicted_offset == actual_offset
            finally:
                self.release_since(socket_start)

        for seed in range(641401, 641401 + trials):
            for method in methods:
                delivered, exact_match = run_pair(method, seed)
                successful[method] += int(delivered)
                count_observations[method] += int(exact_match)

        self.assertEqual(successful, count_observations,
                         "packet delivery must match the independent mapping tuple check")
        # These fixed-seed results are a deterministic calibration record only.
        # They intentionally make no population or real-NAT success claim.
        self.assertEqual(count_observations, {"n_plus_1": 2, "evm": 1, "psm": 1})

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

    def self_hairpin_vector(self, enabled: bool) -> tuple[bool, dict[str, int]]:
        socket_start = len(self.sockets)
        config = NATConfig(mapping="endpoint-independent", filtering="address-port-dependent",
                           allocation="sequential", port_first=43600, port_last=43727,
                           hairpin=enabled, external_ip="127.0.0.6", ingress_port=39531)
        try:
            with UDPNATEmulator(config) as nat:
                endpoint = self.bind("127.0.0.2", 42601)
                observer = self.bind("127.0.0.10", 47601)
                mapped = self.outbound(nat, endpoint, observer, b"observe-own-mapping")[1]
                nat.send(endpoint, (config.external_ip, mapped), b"self-hairpin-probe")
                try:
                    delivered = self.receive(endpoint)[0] == b"self-hairpin-probe"
                except socket.timeout:
                    delivered = False
                return delivered, nat.snapshot()
        finally:
            self.release_since(socket_start)

    def test_self_hairpin_observation_reports_only_packet_path(self) -> None:
        enabled, enabled_counters = self.self_hairpin_vector(True)
        disabled, disabled_counters = self.self_hairpin_vector(False)
        self.assertTrue(enabled)
        self.assertFalse(disabled)
        self.assertEqual(enabled_counters["hairpin_forwarded"], 1)
        self.assertEqual(disabled_counters["hairpin_dropped"], 1)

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
