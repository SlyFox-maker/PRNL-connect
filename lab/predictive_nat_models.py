"""Offline probability models for NAT.6.4.1; this module sends no packets.

The models deliberately separate port-match probability from NAT traversal and
authenticated PRNL connectivity. They are planning bounds, not performance
claims about real NATs.
"""

from __future__ import annotations

import argparse
import json
import math
import random


PORT_MIN = 1025
PORT_MAX = 65535
PORT_DOMAIN = PORT_MAX - PORT_MIN + 1
MAX_MODEL_SET_SIZE = 200_000
MAX_SIMULATION_TRIALS = 100_000
MAX_POISSON_MEAN = 250.0


def collision_probability(domain_size: int, left_count: int, right_count: int) -> float:
    """Probability that two independent distinct-element sets intersect."""
    if domain_size < 1 or left_count < 0 or right_count < 0:
        raise ValueError("domain and set sizes must be non-negative")
    if left_count > domain_size or right_count > domain_size:
        raise ValueError("a distinct-element set cannot exceed its domain")
    if max(left_count, right_count) > MAX_MODEL_SET_SIZE:
        raise ValueError("set sizes exceed the offline model work bound")
    if left_count == 0 or right_count == 0:
        return 0.0
    if left_count + right_count > domain_size:
        return 1.0
    log_no_collision = math.fsum(
        math.log1p(-left_count / (domain_size - index))
        for index in range(right_count)
    )
    return -math.expm1(log_no_collision)


def birthday_probability(left_count: int, right_count: int, *, two_dependent_nats: bool) -> float:
    """Bounded model matching the nat-birthday-paradox set-intersection model."""
    domain = PORT_DOMAIN * PORT_DOMAIN if two_dependent_nats else PORT_DOMAIN
    return collision_probability(domain, left_count, right_count)


def poisson_count(mean: float, rng: random.Random) -> int:
    """Draw a Poisson count using Knuth's exact product method."""
    if mean < 0 or not math.isfinite(mean) or mean > MAX_POISSON_MEAN:
        raise ValueError("Poisson mean is outside the offline simulation bound")
    if mean == 0:
        return 0
    threshold = math.exp(-mean)
    product = 1.0
    count = 0
    while product > threshold:
        product *= rng.random()
        count += 1
    return count - 1


def simulate_progressive_allocator(
    rate_per_second: float,
    *,
    training_seconds: float,
    exchange_delay_seconds: float,
    trials: int,
    seed: int,
) -> dict[str, object]:
    """Compare N+1, a rounded-mean heuristic, and a Poisson-draw heuristic.

    One predicted mapping advances the sequential allocator by one port. Other
    allocations during the measured-to-use delay advance it further. The
    rounded-mean and Poisson-draw variants are deliberately simplified,
    EVM/PSM-inspired heuristics, not faithful implementations of the published
    algorithms. This intentionally omits NAT filtering, candidate signaling,
    expiry, and PRNL/ICE authentication.
    """
    values = (rate_per_second, training_seconds, exchange_delay_seconds)
    if (not all(math.isfinite(value) for value in values) or rate_per_second < 0 or
            training_seconds <= 0 or exchange_delay_seconds < 0 or trials < 1):
        raise ValueError("invalid progressive allocator parameters")
    if trials > MAX_SIMULATION_TRIALS:
        raise ValueError("trial count exceeds the offline simulation bound")
    if max(rate_per_second * training_seconds, rate_per_second * exchange_delay_seconds) > MAX_POISSON_MEAN:
        raise ValueError("Poisson model means exceed the offline simulation bound")
    rng = random.Random(seed)
    hits = {"next_port": 0, "rounded_mean_heuristic": 0, "poisson_draw_heuristic": 0}
    for _ in range(trials):
        trained_allocations = poisson_count(rate_per_second * training_seconds, rng)
        estimated_rate = trained_allocations / training_seconds
        actual_interleaving = poisson_count(rate_per_second * exchange_delay_seconds, rng)
        actual_offset_after_last_sample = 1 + actual_interleaving
        expected_interleaving = estimated_rate * exchange_delay_seconds
        evm_prediction = 1 + math.floor(expected_interleaving + 0.5)
        psm_prediction = 1 + poisson_count(expected_interleaving, rng)
        hits["next_port"] += actual_offset_after_last_sample == 1
        hits["rounded_mean_heuristic"] += actual_offset_after_last_sample == evm_prediction
        hits["poisson_draw_heuristic"] += actual_offset_after_last_sample == psm_prediction
    return {
        "rate_per_second": rate_per_second,
        "training_seconds": training_seconds,
        "exchange_delay_seconds": exchange_delay_seconds,
        "trials": trials,
        "seed": seed,
        "hits": hits,
        "fraction": {name: count / trials for name, count in hits.items()},
    }


def build_report(*, trials: int = 20000, seed: int = 641401) -> dict[str, object]:
    one_hard = [174, 256, 1024, 2048]
    two_hard = [(256, 256), (256, 2048), (2048, 2048), (65536, 65536), (170000, 170000)]
    progression = [
        simulate_progressive_allocator(
            rate,
            training_seconds=5.0,
            exchange_delay_seconds=0.080,
            trials=trials,
            seed=seed + index,
        )
        for index, rate in enumerate((0.0, 1.0, 10.0, 50.0))
    ]
    return {
        "model_only": True,
        "progressive_allocator_note": "The rounded-mean and Poisson-draw variants are sensitivity heuristics inspired by EVM/PSM, not exact reproductions of the published algorithms.",
        "port_domain": {"first": PORT_MIN, "last": PORT_MAX, "size": PORT_DOMAIN},
        "birthday_one_dependent_nat": [
            {"open_or_probe_counts": [256, count],
             "probability": birthday_probability(256, count, two_dependent_nats=False)}
            for count in one_hard
        ],
        "birthday_two_dependent_nats": [
            {"pair_probe_counts": [left, right],
             "probability": birthday_probability(left, right, two_dependent_nats=True)}
            for left, right in two_hard
        ],
        "bounded_16_tuple_set_each_side_control": {
            "one_dependent_nat": birthday_probability(16, 16, two_dependent_nats=False),
            "two_dependent_nats": birthday_probability(16, 16, two_dependent_nats=True),
        },
        "sequential_allocator": progression,
        "interpretation_limits": [
            "Port-pair collision is not a delivered datagram, nominated ICE pair, or authenticated connection.",
            "The Poisson model assumes sequential allocation and independent stationary interleaving; neither is inferred by these simulations.",
            "No candidate filtering, consent, mapping expiry, socket behavior, or PRNL deadlines are modeled.",
        ],
    }


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--trials", type=int, default=20000)
    parser.add_argument("--seed", type=int, default=641401)
    args = parser.parse_args()
    if not 1 <= args.trials <= MAX_SIMULATION_TRIALS:
        parser.error(f"--trials must be between 1 and {MAX_SIMULATION_TRIALS}")
    print(json.dumps(build_report(trials=args.trials, seed=args.seed), sort_keys=True, indent=2))
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
