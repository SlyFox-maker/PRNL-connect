"""Regression checks for bounded, socket-free NAT prediction models."""

from __future__ import annotations

import random
import unittest

from lab.predictive_nat_models import (
    PORT_DOMAIN,
    birthday_probability,
    bounded_uniform_guess_probability,
    classify_port_sequence,
    collision_probability,
    estimate_count_dispersion,
    estimate_poisson_rate,
    evm_prediction_offset,
    mapping_freshness_model,
    psm_prediction_offset,
    port_preservation_observation,
    repeated_cycle_next_increment,
    simulate_published_poisson_methods,
    simulate_uniform_random_candidates,
    simulate_variable_increment_pattern,
)


class PredictiveNATModelTests(unittest.TestCase):
    def test_birthday_set_intersection_probability_matches_small_exact_cases(self) -> None:
        self.assertAlmostEqual(collision_probability(10, 2, 2), 1.0 - (8 / 10) * (7 / 9))
        self.assertEqual(collision_probability(10, 0, 5), 0.0)
        self.assertEqual(collision_probability(10, 6, 5), 1.0)
        self.assertGreater(birthday_probability(256, 256, two_dependent_nats=False), 0.60)
        self.assertLess(birthday_probability(256, 256, two_dependent_nats=True), 0.00002)
        self.assertGreater(PORT_DOMAIN * PORT_DOMAIN, PORT_DOMAIN)

    def test_published_evm_quantization_and_parameter_bounds(self) -> None:
        # Eq. 3 for s=1: 1 + lambda * (T + t_s), rounded to the port grid.
        self.assertEqual(evm_prediction_offset(0.0, 0.01, 0.08), 1)
        self.assertEqual(evm_prediction_offset(10.0, 0.01, 0.08), 2)
        self.assertEqual(evm_prediction_offset(50.0, 0.01, 0.08), 6)
        with self.assertRaises(ValueError):
            evm_prediction_offset(1.0, 0.0, 0.01)

    def test_published_psm_poisson_sample_is_deterministic_and_bounded(self) -> None:
        first = psm_prediction_offset(12.0, 0.01, 0.08, random.Random(641401))
        second = psm_prediction_offset(12.0, 0.01, 0.08, random.Random(641401))
        self.assertEqual(first, second)
        # Eq. 4 includes the base +s progression even when no hidden allocations
        # are sampled; with s=1 the next sequential mapping is one port ahead.
        self.assertEqual(psm_prediction_offset(0.0, 0.01, 0.08, random.Random(1)), 1)
        with self.assertRaises(ValueError):
            psm_prediction_offset(1.0, 0.0, 0.08, random.Random(1))

    def test_poisson_rate_mle_and_dispersion_are_descriptive_only(self) -> None:
        self.assertAlmostEqual(estimate_poisson_rate([2, 1, 3], 0.5), 2.0)
        with self.assertRaises(ValueError):
            estimate_poisson_rate([0, 1], 0.01)
        self.assertEqual(estimate_count_dispersion([0, 1, 0, 1])["model"],
                         "poisson-not-rejected-by-moments")
        overdispersed = estimate_count_dispersion([0, 0, 0, 8])
        self.assertEqual(overdispersed["model"], "overdispersed-counts-observed")
        self.assertGreater(overdispersed["negative_binomial_shape"], 0)

    def test_observed_sequence_and_port_preservation_remain_narrow(self) -> None:
        self.assertEqual(classify_port_sequence([43000, 43001])["pattern"], "unknown")
        self.assertEqual(classify_port_sequence([43000, 43001, 43002, 43003])["pattern"],
                         "constant-increment-observed")
        self.assertEqual(classify_port_sequence([43000, 43002, 43005, 43009])["pattern"],
                         "variable-increment-observed")
        self.assertEqual(classify_port_sequence([43000, 43002, 43001, 43004])["pattern"],
                         "non-monotonic-observed")
        self.assertEqual(port_preservation_observation(41000, [41000])["result"],
                         "matched-in-observed-samples")
        self.assertEqual(port_preservation_observation(41000, [41000, 42001])["result"],
                         "mixed-observations")

    def test_periodic_increment_needs_two_cycles_and_loses_phase_under_concurrency(self) -> None:
        self.assertIsNone(repeated_cycle_next_increment([1, 3, 2, 1, 3]))
        self.assertEqual(repeated_cycle_next_increment([1, 3, 2, 1, 3, 2]), 1)
        self.assertIsNone(repeated_cycle_next_increment([1, 3, 2, 1, 4, 2]))
        clean = simulate_variable_increment_pattern(hidden_allocations_per_delay=0)
        busy = simulate_variable_increment_pattern(hidden_allocations_per_delay=1)
        self.assertTrue(clean["exact_match"]["repeated_cycle"])
        self.assertFalse(busy["exact_match"]["repeated_cycle"])

    def test_adaptive_poisson_models_are_repeatable_and_budget_bounded(self) -> None:
        args = dict(true_rate=10.0, dependent_nat_count=2, trials=2000, seed=641401)
        first = simulate_published_poisson_methods(**args)
        second = simulate_published_poisson_methods(**args)
        self.assertEqual(first, second)
        self.assertEqual(first["candidate_budget"], 4)
        self.assertLessEqual(first["distinct_candidates_mean"], 4)
        per_nat = first["one_dependent_nat_exact_offset_match_fraction"]
        joint = first["two_independent_dependent_nats_joint_match_fraction"]
        for name, fraction in per_nat.items():
            self.assertGreaterEqual(fraction, 0.0)
            self.assertLessEqual(fraction, 1.0)
            self.assertAlmostEqual(joint[name], fraction ** 2)
        with self.assertRaises(ValueError):
            simulate_published_poisson_methods(true_rate=1, candidate_budget=9)

    def test_nonstationary_window_is_explicit_and_mapping_freshness_is_not_prediction(self) -> None:
        shifted = simulate_published_poisson_methods(
            true_rate=1.0, recent_rate_multiplier=10.0, future_rate_multiplier=10.0,
            trials=1000, seed=641401)
        self.assertEqual(shifted["recent_rate_multiplier"], 10.0)
        self.assertEqual(shifted["future_rate_multiplier"], 10.0)
        stale = mapping_freshness_model(lifetime_seconds=0.05, prediction_age_seconds=0.09)
        keepalive = mapping_freshness_model(lifetime_seconds=0.05, prediction_age_seconds=0.09,
                                            keepalive_interval_seconds=0.02)
        self.assertFalse(stale["anchor_mapping_fresh_without_keepalive"])
        self.assertTrue(keepalive["anchor_mapping_fresh_with_keepalive"])
        self.assertIn("does not prove", keepalive["warning"])

    def test_uniform_guess_monte_carlo_matches_analytical_small_domain(self) -> None:
        one = simulate_uniform_random_candidates(candidate_count=10, dependent_nat_count=1,
                                                 trials=20_000, seed=64141, port_count=100)
        two = simulate_uniform_random_candidates(candidate_count=10, dependent_nat_count=2,
                                                 trials=20_000, seed=64142, port_count=100)
        self.assertLess(abs(one["simulated_exact_match_fraction"] - 0.1), 0.02)
        self.assertLess(abs(two["simulated_exact_match_fraction"] - 0.01), 0.01)
        self.assertAlmostEqual(one["analytic_exact_match_fraction"], 0.1)
        self.assertAlmostEqual(two["analytic_exact_match_fraction"], 0.01)


if __name__ == "__main__":
    unittest.main()
