"""Regression checks for offline NAT prediction probability models."""

from __future__ import annotations

import unittest

from lab.predictive_nat_models import (
    PORT_DOMAIN,
    birthday_probability,
    collision_probability,
    simulate_progressive_allocator,
)


class PredictiveNATModelTests(unittest.TestCase):
    def test_set_intersection_probability_matches_small_exact_cases(self) -> None:
        self.assertAlmostEqual(collision_probability(10, 2, 2), 1.0 - (8 / 10) * (7 / 9))
        self.assertEqual(collision_probability(10, 0, 5), 0.0)
        self.assertEqual(collision_probability(10, 6, 5), 1.0)

    def test_two_hard_nat_search_space_is_squared(self) -> None:
        easy = birthday_probability(256, 256, two_dependent_nats=False)
        hard = birthday_probability(256, 256, two_dependent_nats=True)
        self.assertGreater(easy, 0.60)
        self.assertLess(easy, 0.66)
        self.assertLess(hard, 0.00002)
        self.assertGreater(PORT_DOMAIN * PORT_DOMAIN, PORT_DOMAIN)

    def test_probability_increases_with_bounded_search_set(self) -> None:
        values = [birthday_probability(256, n, two_dependent_nats=False)
                  for n in (174, 256, 1024, 2048)]
        self.assertEqual(values, sorted(values))
        self.assertTrue(all(0.0 <= value <= 1.0 for value in values))

    def test_set_intersection_rejects_unbounded_work(self) -> None:
        with self.assertRaises(ValueError):
            collision_probability(4_000_000_000, 200_001, 200_001)

    def test_poisson_simulation_is_reproducible_and_bounded(self) -> None:
        options = dict(training_seconds=5.0, exchange_delay_seconds=0.080,
                       trials=2000, seed=641401)
        first = simulate_progressive_allocator(10.0, **options)
        second = simulate_progressive_allocator(10.0, **options)
        self.assertEqual(first, second)
        self.assertEqual(set(first["hits"]), {
            "next_port", "rounded_mean_heuristic", "poisson_draw_heuristic",
        })
        self.assertTrue(all(0 <= count <= 2000 for count in first["hits"].values()))

    def test_poisson_simulation_rejects_unbounded_work(self) -> None:
        with self.assertRaises(ValueError):
            simulate_progressive_allocator(
                1000.0, training_seconds=10.0, exchange_delay_seconds=1.0,
                trials=100, seed=641401,
            )
        with self.assertRaises(ValueError):
            simulate_progressive_allocator(
                0.0, training_seconds=1.0, exchange_delay_seconds=0.0,
                trials=100_001, seed=641401,
            )


if __name__ == "__main__":
    unittest.main()
