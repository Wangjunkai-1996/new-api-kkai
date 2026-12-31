"""Summarize a chronological window of NewAPI logs from stdin. No remote I/O."""

from bisect import bisect_right
from collections import Counter, defaultdict
import json
import re
import sys


VERSION = re.compile(r"[0-9]{1,3}\.[0-9]{1,3}\.[0-9]{1,3}(-(alpha|beta|rc)\.[0-9]{1,3}(\.[0-9]{1,3})?)?")
TAG = re.compile(r"[0-9a-f]{16}")
EVENT = re.compile(r"(?:^|\| )(responses_ws_handshake|responses_step|responses_retry) (.+)")
SHAPES = {"user", "batch", "delta", "oversize", "unknown_parent", "incomplete_batch", "tool_followup", "other", "tail"}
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


COMPLETED = {"completed", "completed_unsupported"}
WAITS = {"awaiting_http_recovery", "awaiting_http_regeneration"}
STEP_OUTCOMES = COMPLETED | {"not_dispatched", "returned_undispatched", "unsafe_to_repeat",
                            "unconfirmed", "interrupted_no_output", "stop_requested", "recovery_unconfirmed"}
RETRIES = WAITS | {"regenerating", "regenerating_with_channel_options", "regenerating_with_original_tools",
                   "terminal_ready", "terminal_written", "terminal_write_failed", "output_written",
                   "output_write_failed", "resuming_interrupted", "store_unavailable",
                   "http_hint_ready", "http_hint_consumed", "responses_in_progress", "response_cancelled"}
DETAIL = re.compile(
    r"decode|event|status|response_id|response_error|output_(?:empty|absent_or_null|limit)|input_empty|"
    r"missing_input|invalid_tool_batch|oversize|count|item_type|interleaved_tool|prefix_phase|schema|other_(?:tail|prefix)|"
    r"tool_(?:call_id|call_id_type|duplicate_id|name|name_type|argument_missing|argument_type|argument_empty|status|field_type)|"
    r"message_phase|reasoning_(?:tail|disabled|status_null|status)|(?:message|commentary)_(?:role|status|content_type|"
    r"part_limit|part_type|text|annotations|logprobs|empty|schema)|"
    r"(?:tool|reasoning|(?:message|commentary)(?:_part)?)_(?:duplicate_field|"
    r"(?:turn_marker|caller_extension|channel_extension|image_extension|unknown)_(?:null|value))")
ROUTE = re.compile(r"(?:^|\s)(ingress_ws_observe|ingress_ws_reconnect|ingress_ws_commit) (.+)")


def label(row, key, choices):
    return row[key] if row.get(key) in choices else "unknown"


def compare_tag(previous, row, key):
    old, new = previous.get(key, ""), row.get(key, "")
    if not TAG.fullmatch(old) or not TAG.fullmatch(new):
        return "unknown"
    return "same" if old == new else "different"


def summarize_recovery(records, routes):
    """Join exact stored-record reads. An absent writer is never proof of no settlement."""
    counts = defaultdict(Counter)
    waits = {k: defaultdict(Counter) for k in WAITS}
    for rows in records.values():
        stored = {}
        pending = Counter()
        for event, row in rows:
            transport = label(row, "transport", {"http", "http_stream", "ws"})
            if event == "responses_retry":
                retry = label(row, "outcome", RETRIES)
                counts["retry"][transport + "." + retry] += 1
                receipt = label(row, "receipt", {"stopped", "pending", "interrupted", "tool_batch",
                                                  "sequence", "reasoning", "text"})
                counts["read"][retry + "." + receipt] += 1
                match = label(row, "receipt_match", {"options_mismatch", "input_mismatch", "prefix_mismatch",
                                                     "output_mismatch", "matched"})
                counts["receipt_match"][retry + "." + match] += 1
                if retry in WAITS and transport == "ws":
                    pending[retry] += 1
                if retry == "terminal_written" and transport == "http_stream":
                    for kind, n in pending.items():
                        waits[kind]["http_restored"]["5+" if n >= 5 else str(n)] += 1
                    pending.clear()
                if retry == "regenerating":
                    prior = stored.get(row.get("obs_read"), {})
                    state = label(prior, "outcome", STEP_OUTCOMES)
                    same_input = compare_tag(prior, row, "obs_input")
                    same_options = compare_tag(prior, row, "obs_options")
                    counts["regenerating"][f"{transport}.{state}.input_{same_input}.options_{same_options}"] += 1
                continue

            state = label(row, "outcome", STEP_OUTCOMES)
            counts["finish"][transport + "." + state] += 1
            dispatch = label(row, "dispatch", {"ws_written", "http_response", "not_sent", "possibly_sent"})
            settled = label(row, "settled_completion", {"true", "false"})
            counts["dispatch"][dispatch + ".settled_" + settled] += 1
            if TAG.fullmatch(row.get("obs_read", "")):
                counts["after_claim"][transport + "." + dispatch + "." + state] += 1
            publish = label(row, "publish", {"stored", "lost", "released"})
            counts["publish"][state + "." + publish] += 1
            if publish == "stored" and TAG.fullmatch(row.get("obs_write", "")) and state != "returned_undispatched":
                stored[row["obs_write"]] = row
            size = label(row, "obs_size", {"lt64k", "64k_1m", "1m_4m", "ge4m"})
            counts["input_size"][transport + "." + size] += 1
            if state in COMPLETED:
                changed = label(row, "output_changed", {"true", "false"})
                counts["output_changed"][transport + "." + changed] += 1
                items = timestamp(row, "output_count")
                bucket = "unknown" if not re.fullmatch(r"[0-9]{1,2}", row.get("output_count", "")) else (
                    str(items) if items <= 1 else "2_4" if items <= 4 else "5_16" if items <= 16 else "over_limit")
                kind = label(row, "output_kind", {"none", "oversize", "message", "function_call", "custom_tool_call",
                                                "reasoning", "web_search_call", "mcp_call", "tool_search_call", "other"})
                counts["output"][transport + "." + state + "." + bucket + "." + kind] += 1
                if state == "completed_unsupported":
                    detail = row.get("receipt_detail", "")
                    counts["rejected"][transport + "." + (detail if DETAIL.fullmatch(detail) else "unknown")] += 1
                if transport in ("http", "http_stream"):
                    for kind, n in pending.items():
                        waits[kind]["http_completed"]["5+" if n >= 5 else str(n)] += 1
                    pending.clear()
            if transport == "ws":
                observed = routes.get(row.get("attempt"), set())
                counts["ws_join"][state + (".matched" if observed else ".unmatched")] += 1
                for kind in observed:
                    counts["ws_evidence"][state + "." + kind] += 1
        for kind, n in pending.items():
            waits[kind]["no_http_completion_seen"]["5+" if n >= 5 else str(n)] += 1
    return dict(counts, waits=waits)


def summarize(lines):
    versions = defaultdict(Counter)
    openings = defaultdict(list)
    steps = defaultdict(list)
    gaps, clients = Counter(), Counter()
    records = defaultdict(list)
    routes = defaultdict(set)
    for line in lines:
        match = EVENT.search(line)
        if not match:
            # Optional sanitized Sub2 event lines, joined only by a WS attempt.
            route = ROUTE.search(line)
            if route:
                fields = dict(p.split("=", 1) for p in route[2].split() if "=" in p)
                tag = fields.get("attempt", "")
                if TAG.fullmatch(tag):
                    evidence = routes[tag]
                    if route[1] == "ingress_ws_observe":
                        stage = label(fields, "stage", {"before_write", "write_unknown", "awaiting_first_event",
                                                        "event", "terminal_seen", "unsuccessful",
                                                        "client_write_failed", "terminal_written"})
                        evidence.add("stage_" + stage)
                    elif route[1] == "ingress_ws_commit":
                        evidence.add("commit_" + label(fields, "result", {"confirmed", "skipped"}))
                    else:
                        reason = label(fields, "outcome", {"owner_conflict", "unconfirmed", "fresh_turn_not_sent",
                                                           "owner_unavailable", "handoff_conflict", "capacity_full",
                                                           "original_unavailable", "binding_unavailable"})
                        turn = label(fields, "prior_turn", {"same", "different"})
                        evidence.add(reason + "." + turn)
            continue
        event, fields = match.groups()
        row = dict(part.split("=", 1) for part in fields.split() if "=" in part)
        if event == "responses_ws_handshake":
            if row.get("shadow") != "v1":
                continue
            count_handshake(versions[version(row)], row)
            ua = label(row, "ua_class", {"missing", "parsed", "multiple", "product_format", "version_format"})
            origin = label(row, "origin_class", {"missing", "multiple", "matched", "mismatch"})
            clients[ua + "." + origin] += 1
            for key in ("origin_ok", "request_ok", "turn_ok", "allowed", "redis"):
                if row.get(key) != "true":
                    gaps[key] += 1
            if TAG.fullmatch(row.get("turn_tag", "")):
                openings[row["turn_tag"]].append(timestamp(row, "opened_ms"))
            continue
        step = row.get("step", "")
        if not TAG.fullmatch(step):
            continue
        records[step].append((event, row))
        if event == "responses_retry":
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
    return dict(handshakes=versions, handshake_gaps=gaps, handshake_classes=clients,
                not_dispatched=groups, recovery=summarize_recovery(records, routes))


if __name__ == "__main__":
    print(json.dumps(summarize(sys.stdin), indent=2, sort_keys=True))
