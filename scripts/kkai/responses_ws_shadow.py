"""Summarize a chronological window of NewAPI logs from stdin. No remote I/O."""

from bisect import bisect_right
from collections import Counter, defaultdict
import json
import re
import sys


VERSION = re.compile(r"[0-9]{1,3}\.[0-9]{1,3}\.[0-9]{1,3}(-(alpha|beta|rc)\.[0-9]{1,3}(\.[0-9]{1,3})?)?")
TAG = re.compile(r"[0-9a-f]{16}")
EVENT = re.compile(r"(?:^|\| )(responses_ws_handshake|responses_step) (.+)")
SHAPES = {"user", "batch", "delta", "oversize", "unknown_parent", "incomplete_batch", "other", "tail"}
# Mirror responsesHintTTL and wsTakeoverTTL for shadow=v1.
HINT_MS, TAKEOVER_MS = 15_000, 120_000


def version(row):
    value = row.get("version", "")
    return value if VERSION.fullmatch(value) or value == "missing" else "other"


def timestamp(row, field):
    value = row.get(field, "")
    return int(value) if re.fullmatch(r"[0-9]{1,15}", value) else 0


def compatible(row):
    return all(row.get(k) == "true" for k in ("origin_ok", "request_ok", "turn_ok"))


def count_handshake(counts, row):
    counts["upgrades"] += 1
    counts["headers_ok"] += int(compatible(row))
    counts["compatible"] += int(compatible(row) and row.get("allowed") == "true")


def classify(rows, openings):
    # The first connection may carry a verified delta from an older handshake.
    # Only the next two fresh sockets could offer and consume a hint. Never
    # skip an intervening failure to find a more favorable pair of attempts.
    first = rows[0]
    tools = first.get("tools") == "true"
    for i in range(3):
        if i >= len(rows):
            return "no_full_retry" if i == 1 else "no_third_refusal"
        row = rows[i]
        if row.get("transport") != "ws" or row.get("outcome") != "not_dispatched":
            return "other_outcome"
        if row.get("shadow") != "v1":
            return "unobserved"
        if row.get("signed") != "true":
            return "unsigned"
        if row.get("stopped") != "false" or row.get("disconnected") != "false" or row.get("billing_uncertain") == "true":
            return "unsafe"
        if row.get("redis") != "true":
            return "no_shared_store"
        shape = row.get("shape")
        if shape != ("batch" if tools else "user") and not (i == 0 and shape == "delta"):
            return shape if shape in SHAPES else "missing_shape"
        if not TAG.fullmatch(row.get("input_tag", "")) or row["input_tag"] != first.get("input_tag"):
            return "input_changed"
        opened = timestamp(row, "opened_ms")
        finished = timestamp(row, "finished_ms")
        if not opened or finished < opened:
            return "clock"
        if i == 0:
            continue
        if not compatible(row) or row.get("frame_ok") != "true" or not TAG.fullmatch(row.get("turn_tag", "")):
            return "handshake"
        if row.get("bound") != "false":
            return "bound"
        if not TAG.fullmatch(row.get("client_tag", "")) or row["client_tag"] != rows[1].get("client_tag"):
            return "client_changed"
        if row["turn_tag"] != rows[1].get("turn_tag") or version(row) != version(rows[1]):
            return "handshake_changed"
        previous = timestamp(rows[i - 1], "finished_ms")
        if opened <= previous:
            return "overlap"
        if i == 1 and finished - previous > TAKEOVER_MS - HINT_MS:
            return "insufficient_window"
        if i == 2 and opened - previous >= HINT_MS:
            return "expired"
        # Include other sockets that opened while the second attempt was
        # running, even if they did not send a create.
        times = openings[row["turn_tag"]]
        start = bisect_right(times, timestamp(first, "finished_ms"))
        end = bisect_right(times, opened)
        if end - start != i or times[end - 1] != opened:
            return "ambiguous_handshake"
    if version(rows[1]) in ("other", "missing"):
        return "unknown_version"
    if any(r.get("allowed") != "true" for r in rows[1:3]):
        return "unlisted_version"
    return "candidate"


def summarize(lines):
    versions = defaultdict(Counter)
    openings = defaultdict(list)
    steps = defaultdict(list)
    gaps = Counter()
    for line in lines:
        match = EVENT.search(line)
        if not match:
            continue
        event, fields = match.groups()
        row = dict(part.split("=", 1) for part in fields.split() if "=" in part)
        if event == "responses_ws_handshake":
            if row.get("shadow") != "v1":
                continue
            count_handshake(versions[version(row)], row)
            for key in ("origin_ok", "request_ok", "turn_ok", "allowed", "redis"):
                if row.get(key) != "true":
                    gaps[key] += 1
            if TAG.fullmatch(row.get("turn_tag", "")):
                openings[row["turn_tag"]].append(timestamp(row, "opened_ms"))
            continue
        step = row.get("step", "")
        if not TAG.fullmatch(step):
            continue
        if step in steps or (row.get("transport") == "ws" and row.get("outcome") == "not_dispatched"):
            steps[step].append(row)

    for times in openings.values():
        times.sort()
    groups = {}
    for group in ("all", "tools"):
        counts, verdicts, retries = Counter(), Counter(), defaultdict(Counter)
        for rows in steps.values():
            if group == "tools" and rows[0].get("tools") != "true":
                continue
            attempts = [r for r in rows if r.get("transport") == "ws" and r.get("outcome") == "not_dispatched"]
            counts["attempts"] += len(attempts)
            observed = sum(r.get("shadow") == "v1" for r in attempts)
            counts["observed_attempts"] += observed
            counts["fully_observed_steps"] += int(observed == len(attempts))
            counts["signed_attempts"] += sum(r.get("signed") == "true" for r in attempts)
            counts["first_signed"] += int(rows[0].get("signed") == "true")
            http = any(r.get("transport") in ("http", "http_stream") and
                       r.get("outcome") in ("completed", "completed_unsupported") for r in rows)
            counts["http_completed"] += int(http)
            verdict = classify(rows, openings)
            verdicts[verdict] += 1
            if len(attempts) >= 2 and attempts[1].get("shadow") == "v1":
                retry = attempts[1]
                by_version = retries[version(retry)]
                count_handshake(by_version, retry)
                by_version["frame_ok"] += int(retry.get("frame_ok") == "true")
                by_version["candidates"] += int(verdict == "candidate")
                by_version["unlisted_only"] += int(verdict == "unlisted_version")
            counts["candidate_http_completed"] += int(http and verdict == "candidate")
        total, candidates = sum(verdicts.values()), verdicts["candidate"]
        complete = total > 0 and counts["fully_observed_steps"] == total
        groups[group] = dict(counts, steps=total, candidates=candidates,
                            candidate_pct=round(100 * candidates / total, 2) if complete else None,
                            verdicts=verdicts, retry_versions=retries)
    return dict(handshakes=versions, handshake_gaps=gaps, not_dispatched=groups)


if __name__ == "__main__":
    print(json.dumps(summarize(sys.stdin), indent=2, sort_keys=True))
