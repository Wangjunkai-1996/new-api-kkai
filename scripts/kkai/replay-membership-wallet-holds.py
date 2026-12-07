#!/usr/bin/env python3
"""Replay admitted full-quote wallet holds using an anonymized CSV, offline."""

import argparse
import csv
import heapq
import json
import math
from collections import defaultdict
from dataclasses import dataclass
from fractions import Fraction


DAY = 24 * 60 * 60
MICROS = 1_000_000
COLUMNS = (
    "request", "member", "opened_at", "closed_at", "quota_per_unit",
    "quote", "actual", "eligibility", "outcome",
)


@dataclass(frozen=True)
class Reservation:
    member: str
    opened_at: int
    closed_at: int | None
    unit: Fraction
    quote: int
    actual: int | None
    eligibility: str
    outcome: str

    def micros(self, quota: int) -> int:
        return math.ceil(quota * MICROS / self.unit)


def read_reservations(source, as_of):
    reader = csv.DictReader(source)
    if tuple(reader.fieldnames or ()) != COLUMNS:
        raise ValueError("expected CSV columns: " + ",".join(COLUMNS))
    reservations = []
    seen = set()
    for line, row in enumerate(reader, 2):
        try:
            if None in row or None in row.values():
                raise ValueError
            request, member = row["request"], row["member"]
            opened = int(row["opened_at"])
            closed = int(row["closed_at"]) if row["closed_at"] else None
            unit = Fraction(row["quota_per_unit"])
            quote = int(row["quote"])
            actual = int(row["actual"]) if row["actual"] else None
            eligibility, outcome = row["eligibility"], row["outcome"]
            if (
                not request or request in seen or not member
                or not 0 < quote <= 2**31 - 1 or unit <= 0
                or not 0 <= opened <= as_of
                or (closed is not None and not opened <= closed <= as_of)
                or eligibility not in {"eligible", "ineligible", "unknown"}
                or outcome not in {"settled", "zero", "compensated", "open", "conflict"}
                or (closed is None) != (outcome in {"open", "conflict"})
                or (actual is not None) != (outcome == "settled")
                or (actual is not None and not 0 <= actual <= 2**31 - 1)
            ):
                raise ValueError
        except (TypeError, ValueError, ZeroDivisionError) as err:
            raise ValueError(f"invalid reservation on CSV line {line}") from err
        seen.add(request)
        reservations.append(Reservation(member, opened, closed, unit, quote, actual, eligibility, outcome))
    return reservations


def dollars(micros):
    return round(micros / MICROS, 6)


def replay(reservations, start, as_of):
    events = [(start, 0, -1)]
    for index, record in enumerate(reservations):
        events.append((record.opened_at, 1, index))
        if record.closed_at is not None:
            events.append((record.closed_at, 2, index))
    events.sort()  # With second-level timestamps, count same-second openings before closures.

    active = {}
    realized = []
    member_risk = defaultdict(int)
    global_risk = peak_risk = 0
    baseline_by_member = defaultdict(int)
    candidate_by_member = defaultdict(int)
    baseline_peak = candidate_peak = baseline_integral = candidate_integral = 0
    known = eligible = reduced = budget_fallback = extra_cost = 0
    durations = defaultdict(list)
    for at, event, index in events:
        while realized and realized[0][0] <= at:
            _, member, cost = heapq.heappop(realized)
            member_risk[member] -= cost
            global_risk -= cost

        if event == 0:
            baseline_peak = max(baseline_by_member.values(), default=0)
            candidate_peak = max(candidate_by_member.values(), default=0)
            peak_risk = global_risk
            continue

        record = reservations[index]
        member = record.member
        opened_in_window = record.opened_at >= start
        if event == 1:
            hold = record.quote
            risk = 0
            if opened_in_window:
                known += record.eligibility != "unknown"
                eligible += record.eligibility == "eligible"
            if record.eligibility == "eligible" and record.quote <= 2 * record.unit:
                reduced_hold = max(record.quote - math.floor(2 * record.unit),
                                   min((record.quote + 1) // 2, math.ceil(record.unit / 4)))
                difference = record.micros(record.quote - reduced_hold)
                if difference > 0:
                    if member_risk[member] + difference <= 10 * MICROS and global_risk + difference <= 50 * MICROS:
                        hold, risk = reduced_hold, difference
                        reduced += opened_in_window
                    else:
                        budget_fallback += opened_in_window
            active[index] = (hold, risk)
            member_risk[member] += risk
            global_risk += risk
            baseline_by_member[member] += record.micros(record.quote)
            candidate_by_member[member] += record.micros(hold)
            duration = max(0, (record.closed_at if record.closed_at is not None else as_of)
                           - max(start, record.opened_at))
            baseline_integral += record.micros(record.quote) * duration
            candidate_integral += record.micros(hold) * duration
            if opened_in_window:
                durations[record.outcome].append(duration)
        else:
            hold, risk = active.pop(index)
            member_risk[member] -= risk
            global_risk -= risk
            loss = record.micros(max(0, min(record.actual or 0, record.quote) - hold))
            if loss:
                member_risk[member] += loss
                global_risk += loss
                heapq.heappush(realized, (at + DAY, member, loss))
            if at >= start:
                extra_cost += loss
            baseline_by_member[member] -= record.micros(record.quote)
            candidate_by_member[member] -= record.micros(hold)

        if at >= start:
            baseline_peak = max(baseline_peak, baseline_by_member[member])
            candidate_peak = max(candidate_peak, candidate_by_member[member])
            peak_risk = max(peak_risk, global_risk)

    unresolved = len(active)
    pending_usd = sum(reservations[index].micros(hold) for index, (hold, _) in active.items())

    for times in durations.values():
        times.sort()

    return {
        "window": [start, as_of],
        "admitted_requests": sum(record.opened_at >= start for record in reservations),
        "known_eligibility": known,
        "eligible_requests": eligible,
        "reduced_requests": reduced,
        "full_hold_budget_fallbacks": budget_fallback,
        "baseline_peak_member_held_usd": dollars(baseline_peak),
        "pilot_peak_member_held_usd": dollars(candidate_peak),
        "baseline_held_usd_minutes": dollars(baseline_integral / 60),
        "pilot_held_usd_minutes": dollars(candidate_integral / 60),
        "realized_additional_shortfall_usd": dollars(extra_cost),
        "peak_global_incremental_risk_usd": dollars(peak_risk),
        "pending_count": unresolved,
        "pilot_pending_usd": dollars(pending_usd),
        "duration_seconds": {
            outcome: {
                "count": len(times),
                "p50": times[math.ceil(len(times) * 0.50) - 1],
                "p95": times[math.ceil(len(times) * 0.95) - 1],
            }
            for outcome, times in sorted(durations.items())
        },
        "scope": "admitted full-quote reservations only; open ages are censored; rejection rates require separate evidence",
    }


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("csv", help="anonymized observations with actual full-quote holds and verified eligibility")
    parser.add_argument("--start", type=int, required=True, help="first reported Unix second")
    parser.add_argument("--as-of", type=int, required=True, help="Unix second of the source snapshot")
    args = parser.parse_args()
    if not 0 <= args.start < args.as_of:
        parser.error("require 0 <= start < as-of")
    try:
        with open(args.csv, encoding="utf-8", newline="") as source:
            records = read_reservations(source, args.as_of)
    except (OSError, ValueError, csv.Error) as err:
        parser.error(str(err))
    print(json.dumps(replay(records, args.start, args.as_of), indent=2))


if __name__ == "__main__":
    main()
