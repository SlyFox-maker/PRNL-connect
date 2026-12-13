"""Bounded offline predictive NAT method comparison; this module sends no packets.

All results describe explicit synthetic allocator models. They are not NAT
traversal, ICE, authenticated PRNL, or field success rates.
"""

from __future__ import annotations

import argparse
import json
import math
import random
import statistics


PORT_MIN = 1025
PORT_MAX = 65535
PORT_DOMAIN = PORT_MAX - PORT_MIN + 1
MAX_MODEL_SET_SIZE = 200_000
MAX_SIMULATION_TRIALS = 100_000
MAX_POISSON_MEAN = 250.0
MAX_PATTERN_LENGTH = 32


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
    """Finite-domain set-intersection model, not permission to scan ports."""
    domain = PORT_DOMAIN * PORT_DOMAIN if two_dependent_nats else PORT_DOMAIN
    return collision_probability(domain, left_count, right_count)


def poisson_count(mean: float, rng: random.Random) -> int:
    """Draw a Poisson count with bounded Knuth product sampling."""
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


def estimate_poisson_rate(port_deltas: list[int], interval_seconds: float) -> float:
    """MLE for the paper's unit-step plus Poisson-interleaving assumption."""
    if not math.isfinite(interval_seconds) or interval_seconds <= 0:
        raise ValueError("sample interval must be positive and finite")
    if not port_deltas or any(delta < 1 for delta in port_deltas):
        raise ValueError("at least one valid unit-step port delta is required")
    return sum(delta - 1 for delta in port_deltas) / (len(port_deltas) * interval_seconds)


def round_nonnegative(value: float) -> int:
    """Round to nearest integer with half values rounded upward."""
    if value < 0 or not math.isfinite(value):
        raise ValueError("value must be finite and non-negative")
    return math.floor(value + 0.5)


def evm_prediction_offset(lambda_hat: float, interval_seconds: float,
                          exchange_delay_seconds: float, *, step: int = 1) -> int:
    """Huang et al. EVM formula (Eq. 3), integer-quantized for UDP ports.

    Eq. 3 is ``natPORT + s + s*lambda*(T+t_s)``. The source does not state
    port rounding; this model uses nearest-integer, ties-up quantization.
    """
    values = (lambda_hat, interval_seconds, exchange_delay_seconds)
    if (not all(math.isfinite(value) for value in values) or min(values) < 0
            or interval_seconds == 0 or step < 1):
        raise ValueError("invalid EVM parameters")
    delta = step + step * lambda_hat * (interval_seconds + exchange_delay_seconds)
    if delta > MAX_POISSON_MEAN * max(1, step):
        raise ValueError("EVM prediction exceeds the offline model bound")
    return round_nonnegative(delta)


def psm_prediction_offset(lambda_hat: float, interval_seconds: float,
                          exchange_delay_seconds: float, rng: random.Random,
                          *, step: int = 1) -> int:
    """Literal Eq. 4 PSM interpretation using Poisson interval counts.

    The paper defines each ``n_i`` as a Poisson traffic count in an interval,
    and prints ``s + sum(i=0..s, n_i) + s*lambda*t_s``. Its pseudocode resets the
    inter-arrival timer and omits the negative sign on log(U); here each n_i
    is sampled from the mathematically equivalent homogeneous-Poisson count.
    The source does not specify integer rounding or fully disambiguate its
    indices, so this implementation exposes that limitation in the report.
    """
    values = (lambda_hat, interval_seconds, exchange_delay_seconds)
    if (not all(math.isfinite(value) for value in values) or min(values) < 0
            or interval_seconds == 0 or step < 1):
        raise ValueError("invalid PSM parameters")
    if lambda_hat * interval_seconds > MAX_POISSON_MEAN:
        raise ValueError("PSM interval mean exceeds the offline model bound")
    sampled_counts = sum(poisson_count(lambda_hat * interval_seconds, rng)
                         for _ in range(step + 1))
    delay_adjustment = round_nonnegative(step * lambda_hat * exchange_delay_seconds)
    return step + sampled_counts + delay_adjustment


def estimate_count_dispersion(counts: list[int]) -> dict[str, object]:
    """Expose a moment-based Poisson sensitivity check; not a model test."""
    if not counts or any(count < 0 for count in counts):
        raise ValueError("non-negative allocation counts are required")
    mean = statistics.fmean(counts)
    variance = statistics.variance(counts) if len(counts) > 1 else 0.0
    if variance <= mean or mean == 0:
        return {"mean": mean, "variance": variance, "model": "poisson-not-rejected-by-moments",
                "negative_binomial_shape": None}
    return {"mean": mean, "variance": variance, "model": "overdispersed-counts-observed",
            "negative_binomial_shape": mean * mean / (variance - mean)}


def classify_port_sequence(ports: list[int], *, minimum_samples: int = 4) -> dict[str, object]:
    """Describe a fully supplied sample sequence without classifying a real NAT."""
    if minimum_samples < 3 or len(ports) < minimum_samples:
        return {"pattern": "unknown", "confidence": "insufficient", "deltas": [],
                "evidence_sufficient": False}
    if any(port < 1 or port > 65535 for port in ports):
        raise ValueError("ports must be in 1..65535")
    deltas = [right - left for left, right in zip(ports, ports[1:])]
    if any(delta <= 0 for delta in deltas):
        pattern = "non-monotonic-observed"
    elif len(set(deltas)) == 1:
        pattern = "constant-increment-observed"
    else:
        pattern = "variable-increment-observed"
    return {"pattern": pattern, "confidence": "low", "deltas": deltas,
            "evidence_sufficient": True}


def port_preservation_observation(local_port: int, mapped_ports: list[int]) -> dict[str, object]:
    """Compare observed ports; equality is not endpoint-independent mapping."""
    if not 1 <= local_port <= 65535 or not mapped_ports:
        return {"result": "unknown", "confidence": "unknown", "matches": 0, "samples": 0}
    if any(not 1 <= port <= 65535 for port in mapped_ports):
        raise ValueError("mapped ports must be in 1..65535")
    matches = sum(port == local_port for port in mapped_ports)
    if matches == len(mapped_ports):
        result = "matched-in-observed-samples"
    elif matches == 0:
        result = "no-match-in-observed-samples"
    else:
        result = "mixed-observations"
    return {"result": result, "confidence": "low", "matches": matches, "samples": len(mapped_ports)}


def repeated_cycle_next_increment(deltas: list[int], *, max_cycle: int = MAX_PATTERN_LENGTH) -> int | None:
    """Predict a periodic increment only after two exact full cycles."""
    if (len(deltas) < 6 or len(deltas) > 2 * max_cycle
            or any(delta < 1 for delta in deltas)):
        return None
    for cycle_length in range(1, min(max_cycle, len(deltas) // 2) + 1):
        if deltas[-cycle_length:] == deltas[-2 * cycle_length:-cycle_length]:
            return deltas[-cycle_length]
    return None


def bounded_uniform_guess_probability(candidate_count: int, *, dependent_nat_count: int,
                                      port_count: int = PORT_DOMAIN) -> float:
    """Exact-guess upper bound for one/two independent uniformly random maps."""
    if not 1 <= dependent_nat_count <= 2 or candidate_count < 0 or port_count < 1:
        raise ValueError("invalid bounded guess parameters")
    return min(candidate_count / port_count, 1.0) ** dependent_nat_count


def simulate_uniform_random_candidates(*, candidate_count: int, dependent_nat_count: int,
                                       trials: int = 20_000, seed: int = 641_402,
                                       port_count: int = PORT_DOMAIN) -> dict[str, object]:
    """Finite-domain Monte Carlo control; no sockets or active probes."""
    if (not 0 <= candidate_count <= min(16, port_count)
            or dependent_nat_count not in (1, 2)):
        raise ValueError("candidate count or dependent NAT count outside bounds")
    if not 1 <= trials <= MAX_SIMULATION_TRIALS or port_count < 1:
        raise ValueError("trial count or port domain outside bounds")
    rng = random.Random(seed)
    hits = 0
    for _ in range(trials):
        success = True
        for _side in range(dependent_nat_count):
            actual = rng.randrange(port_count)
            guesses = set(rng.sample(range(port_count), candidate_count))
            success = success and actual in guesses
        hits += int(success)
    return {"model": "uniform independent random mapping; offline only",
            "candidate_count_per_hard_nat": candidate_count,
            "dependent_nat_count": dependent_nat_count, "trials": trials, "seed": seed,
            "simulated_exact_match_fraction": hits / trials,
            "analytic_exact_match_fraction": bounded_uniform_guess_probability(
                candidate_count, dependent_nat_count=dependent_nat_count, port_count=port_count),
            "interpretation": "Exact tuple match only; excludes filtering, delivery, ICE, and authentication."}


def simulate_variable_increment_pattern(*, pattern: tuple[int, ...] = (1, 3, 2),
                                         hidden_allocations_per_delay: int = 0) -> dict[str, object]:
    """Synthetic periodic increments and phase loss from hidden allocations."""
    if not pattern or len(pattern) > MAX_PATTERN_LENGTH or any(step < 1 or step > 4096 for step in pattern):
        raise ValueError("variable increment pattern outside bounds")
    if not 0 <= hidden_allocations_per_delay <= 64:
        raise ValueError("hidden allocation count outside bounds")
    history = list(pattern) * 2
    cycle_next = repeated_cycle_next_increment(history)
    actual_offset = sum(pattern[(len(history) + index) % len(pattern)]
                        for index in range(hidden_allocations_per_delay + 1))
    predictions = {"n_plus_1": 1, "last_delta": history[-1], "repeated_cycle": cycle_next}
    return {"model": "periodic variable-increment allocator with synthetic hidden allocations",
            "pattern": list(pattern), "observed_deltas": history,
            "hidden_allocations_per_delay": hidden_allocations_per_delay,
            "actual_target_mapping_offset": actual_offset,
            "predicted_offsets": predictions,
            "exact_match": {name: value == actual_offset for name, value in predictions.items()},
            "interpretation": "Cycle fit does not survive unobserved allocations unless allocator phase is known."}


def simulate_published_poisson_methods(*, true_rate: float, interval_seconds: float = 0.01,
                                       exchange_delay_seconds: float = 0.08,
                                       training_intervals: int = 20, recent_window: int = 5,
                                       future_rate_multiplier: float = 1.0,
                                       recent_rate_multiplier: float = 1.0,
                                       dependent_nat_count: int = 1,
                                       candidate_budget: int = 4,
                                       trials: int = 20_000, seed: int = 641_401) -> dict[str, object]:
    """Compare N+1 and published EVM/PSM under unit-step Poisson interleaving.

    The per-NAT match is simulated. The two-NAT result is its square only under
    an explicit independent/equally distributed mapping assumption.
    """
    floats = (true_rate, interval_seconds, exchange_delay_seconds,
              future_rate_multiplier, recent_rate_multiplier)
    if not all(math.isfinite(value) for value in floats) or min(floats) < 0 or interval_seconds <= 0:
        raise ValueError("invalid Poisson model parameters")
    if not 2 <= training_intervals <= 256 or not 1 <= recent_window <= training_intervals:
        raise ValueError("training or recent window outside bounds")
    if dependent_nat_count not in (1, 2) or not 1 <= trials <= MAX_SIMULATION_TRIALS:
        raise ValueError("dependent NAT count or trials outside bounds")
    if not 1 <= candidate_budget <= 8:
        raise ValueError("candidate budget must be 1..8")
    maximum_mean = true_rate * max(recent_rate_multiplier, future_rate_multiplier) * (
        interval_seconds + exchange_delay_seconds)
    if maximum_mean > MAX_POISSON_MEAN:
        raise ValueError("Poisson model mean exceeds offline work bound")

    rng = random.Random(seed)
    names = ("n_plus_1", "evm_all_history", "psm_all_history", "evm_recent", "psm_recent",
             "bounded_union")
    hits = dict.fromkeys(names, 0)
    rate_estimates: list[float] = []
    union_size = 0
    stale = 0
    # Mapping observations can expire before their prediction is used. This
    # model has no keepalive traffic; lifetime is not inferred from NAT class.
    mapping_lifetime_seconds = math.inf
    prediction_age = interval_seconds + exchange_delay_seconds
    for _ in range(trials):
        training_deltas = []
        for index in range(training_intervals):
            multiplier = recent_rate_multiplier if index >= training_intervals - recent_window else 1.0
            training_deltas.append(1 + poisson_count(true_rate * multiplier * interval_seconds, rng))
        lambda_all = estimate_poisson_rate(training_deltas, interval_seconds)
        lambda_recent = estimate_poisson_rate(training_deltas[-recent_window:], interval_seconds)
        rate_estimates.append(lambda_all)
        actual = 1 + poisson_count(
            true_rate * future_rate_multiplier * prediction_age, rng)

        if prediction_age >= mapping_lifetime_seconds:
            stale += 1
            continue
        guesses = {
            "n_plus_1": 1,
            "evm_all_history": evm_prediction_offset(lambda_all, interval_seconds, exchange_delay_seconds),
            "psm_all_history": psm_prediction_offset(lambda_all, interval_seconds,
                                                       exchange_delay_seconds, rng),
            "evm_recent": evm_prediction_offset(lambda_recent, interval_seconds, exchange_delay_seconds),
            "psm_recent": psm_prediction_offset(lambda_recent, interval_seconds,
                                                  exchange_delay_seconds, rng),
        }
        portfolio_order = ("n_plus_1", "evm_all_history", "psm_all_history", "evm_recent", "psm_recent")
        portfolio = list(dict.fromkeys(guesses[name] for name in portfolio_order))[:candidate_budget]
        union_size += len(portfolio)
        for name, guess in guesses.items():
            hits[name] += int(guess == actual)
        hits["bounded_union"] += int(actual in portfolio)

    denominator = trials - stale
    per_nat = {name: (count / denominator if denominator else 0.0) for name, count in hits.items()}
    return {
        "model": "unit-step allocation plus independently interleaved homogeneous Poisson allocations",
        "true_rate_per_second": true_rate,
        "training_intervals": training_intervals,
        "recent_window_intervals": recent_window,
        "recent_rate_multiplier": recent_rate_multiplier,
        "future_rate_multiplier": future_rate_multiplier,
        "interval_seconds": interval_seconds,
        "exchange_delay_seconds": exchange_delay_seconds,
        "prediction_age_seconds": prediction_age,
        "dependent_nat_count": dependent_nat_count,
        "candidate_budget": candidate_budget,
        "candidate_portfolio_order": ["N+1", "EVM all-history", "PSM all-history", "EVM recent", "PSM recent"],
        "trials": trials,
        "seed": seed,
        "stale_trials": stale,
        "estimated_lambda_mean": statistics.fmean(rate_estimates),
        "one_dependent_nat_exact_offset_match_fraction": per_nat,
        "two_independent_dependent_nats_joint_match_fraction": {
            name: fraction ** 2 for name, fraction in per_nat.items()
        },
        "distinct_candidates_mean": union_size / trials,
        "interpretation": "Synthetic exact offset match only; no filtering, packet delivery, ICE, authentication, or claims about real NATs.",
    }


def mapping_freshness_model(*, lifetime_seconds: float, prediction_age_seconds: float,
                            keepalive_interval_seconds: float | None = None) -> dict[str, object]:
    if not all(math.isfinite(value) for value in (lifetime_seconds, prediction_age_seconds)):
        raise ValueError("lifetime and age must be finite")
    if lifetime_seconds <= 0 or prediction_age_seconds < 0:
        raise ValueError("invalid mapping freshness parameters")
    if keepalive_interval_seconds is not None and (
            not math.isfinite(keepalive_interval_seconds) or keepalive_interval_seconds <= 0):
        raise ValueError("keepalive interval must be positive and finite")
    stale_without = prediction_age_seconds >= lifetime_seconds
    kept = keepalive_interval_seconds is not None and keepalive_interval_seconds < lifetime_seconds
    return {"mapping_lifetime_seconds": lifetime_seconds,
            "prediction_age_seconds": prediction_age_seconds,
            "keepalive_interval_seconds": keepalive_interval_seconds,
            "anchor_mapping_fresh_without_keepalive": not stale_without,
            "anchor_mapping_fresh_with_keepalive": not stale_without or kept,
            "warning": "Keeping an observer-facing mapping alive does not prove a destination-dependent peer mapping is unchanged."}


def build_report(*, trials: int = 20_000, seed: int = 641_401) -> dict[str, object]:
    if not 1 <= trials <= MAX_SIMULATION_TRIALS:
        raise ValueError("trials outside offline work bound")
    poisson = [
        simulate_published_poisson_methods(true_rate=rate, dependent_nat_count=nat_count,
                                           trials=trials, seed=seed + index * 10 + nat_count)
        for index, rate in enumerate((0.0, 1.0, 10.0, 50.0))
        for nat_count in (1, 2)
    ]
    coverage = [
        {"method": "Sequential N+1", "statuses": ["RESEARCHED", "SIMULATED", "LAB VALIDATED"],
         "reason": "RFC 5128 conditional model; one existing seeded sequential APDM/APDF real-UDP packet vector; no Core result."},
        {"method": "Variable increment / repeated-cycle prediction", "statuses": ["RESEARCHED", "SIMULATED", "NOT RUN"],
         "reason": "Synthetic periodic cycle is exact only while hidden-allocation phase is known; no packet-level allocator profile or production provenance source."},
        {"method": "Port preservation", "statuses": ["RESEARCHED", "LAB VALIDATED", "INTEGRATED"],
         "reason": "Existing packet calibration exercises preserve allocation; Core now retains low-confidence local-vs-mapped equality observations only. It is not a mapping-behavior class or predictor."},
        {"method": "Original EVM formula", "statuses": ["RESEARCHED", "SIMULATED", "NOT RUN"],
         "reason": "Equation 3 implemented literally with explicit integer quantization; no standalone packet/Core test beyond the synthetic Poisson allocator."},
        {"method": "Original PSM formula", "statuses": ["RESEARCHED", "SIMULATED", "NOT RUN"],
         "reason": "Equation 4 sampled via its Poisson count definition; paper pseudocode/index/rounding are ambiguous. No packet/Core test."},
        {"method": "Birthday/set-intersection probability", "statuses": ["RESEARCHED", "SIMULATED", "REJECTED"],
         "reason": "Exact finite-domain bound; two independent endpoint-dependent mappings square the search burden. Practical active candidate volume conflicts with bounded checks and anti-scan policy."},
        {"method": "Adaptive Poisson statistics", "statuses": ["RESEARCHED", "SIMULATED", "NOT RUN"],
         "reason": "Recent-window sensitivity modeled; no target-specific NAT allocation event stream exists to estimate rate, and a distribution shift can mislead."},
        {"method": "Asymmetric mapping traversal", "statuses": ["RESEARCHED", "SIMULATED", "NOT RUN"],
         "reason": "One endpoint-dependent side reduces prediction to one mapping; two independent endpoint-dependent sides require joint compatibility. Existing matrices test NAT behavior, not predictive strategy."},
        {"method": "Peer-reflexive discovery / triggered checks", "statuses": ["RESEARCHED", "LAB VALIDATED", "NOT RUN"],
         "reason": "Pinned Pion ICE exposes the standards mechanism; prior isolated ICE/Core reports did not observe a peer-reflexive candidate in successful cells. It reacts to an arriving authenticated check and cannot predict an unseen mapping."},
        {"method": "Adaptive candidate refresh", "statuses": ["RESEARCHED", "SIMULATED", "NOT RUN"],
         "reason": "Freshness/generation rules and mapping-age sensitivity are modeled; v5 is a signed snapshot with no incremental predicted-candidate update exchange."},
        {"method": "Bounded combination of prediction models", "statuses": ["RESEARCHED", "SIMULATED", "NOT RUN"],
         "reason": "Offline union measured under a fixed candidate budget; candidate attempts can themselves allocate mappings and no Core candidate semantics exists in v5."},
        {"method": "Double-delay EVM/PSM and random-NAT heuristic", "statuses": ["RESEARCHED", "NOT RUN"],
         "reason": "2022 mobile-network paper is endpoint/provider-specific and uses many active attempts; no safe bounded packet hypothesis established for PRNL."},
        {"method": "PCP / automatic port mapping", "statuses": ["RESEARCHED", "CORE VALIDATED"],
         "reason": "Existing NAT.6.4 fixture has a Core Direct result through lease-bound port-mapping candidate and ordinary Genesis fallback; this is a distinct gateway-assisted mechanism, not predictive traversal."},
    ]
    return {
        "schema": "prnl-nat-6-4-1-method-coverage-v2",
        "offline_only": True,
        "seed": seed,
        "trials_per_poisson_scenario": trials,
        "port_domain": {"first": PORT_MIN, "last": PORT_MAX, "size": PORT_DOMAIN},
        "method_status_matrix": coverage,
        "poisson_scenarios": poisson,
        "asymmetric_upper_bounds": [
            {"dependent_nat_count": count, "candidate_budget": budget,
             "exact_match_probability": bounded_uniform_guess_probability(
                 budget, dependent_nat_count=count)}
            for count in (1, 2) for budget in (1, 4, 16)
        ],
        "birthday_set_intersection": [
            {"nat_count": nat_count, "candidate_set_sizes": [left, right],
             "probability": birthday_probability(left, right, two_dependent_nats=nat_count == 2)}
            for nat_count, pairs in ((1, ((256, 256), (256, 1024), (256, 2048))),
                                     (2, ((256, 256), (2048, 2048), (65536, 65536), (170000, 170000))))
            for left, right in pairs
        ],
        "variable_increment_scenarios": [
            simulate_variable_increment_pattern(hidden_allocations_per_delay=hidden)
            for hidden in (0, 1, 3)
        ],
        "port_preservation_observation_example": port_preservation_observation(41000, [41000, 41000, 42001]),
        "adaptive_rate_shift": simulate_published_poisson_methods(
            true_rate=1.0, recent_rate_multiplier=10.0, future_rate_multiplier=10.0,
            dependent_nat_count=1, trials=trials, seed=seed + 301),
        "mapping_lifetime": [
            mapping_freshness_model(lifetime_seconds=0.05, prediction_age_seconds=0.09),
            mapping_freshness_model(lifetime_seconds=0.05, prediction_age_seconds=0.09,
                                    keepalive_interval_seconds=0.02),
        ],
        "random_allocation_monte_carlo": [
            simulate_uniform_random_candidates(candidate_count=count, dependent_nat_count=nat_count,
                                               trials=trials, seed=seed + count * 10 + nat_count,
                                               port_count=128)
            for count in (1, 4, 16) for nat_count in (1, 2)
        ],
        "limits": [
            "The EVM/PSM source formulas are implemented as printed; the paper leaves port quantization and some PSM indices ambiguous, and its exponential inter-arrival pseudocode is not executable as written.",
            "Poisson simulations assume unit-step allocation and independent homogeneous interleaving; no real NAT allocation stream is observed.",
            "Two-NAT simulated exact-match results square a single-side rate only under independence and identical conditions.",
            "Birthday and random-allocation numbers are mathematical bounds, never an active scan or a safe PRNL attempt budget.",
            "Filtering, packet delivery, ICE, authentication, consent, candidate lifecycle, concurrent Core behavior and mapping rebinding are not represented by these offline models.",
        ],
    }


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--trials", type=int, default=20_000)
    parser.add_argument("--seed", type=int, default=641_401)
    args = parser.parse_args()
    if not 1 <= args.trials <= MAX_SIMULATION_TRIALS:
        parser.error(f"--trials must be between 1 and {MAX_SIMULATION_TRIALS}")
    print(json.dumps(build_report(trials=args.trials, seed=args.seed), sort_keys=True, indent=2))
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
