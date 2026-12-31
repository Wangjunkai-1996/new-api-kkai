"""Summarize a chronological window of NewAPI logs from stdin. No remote I/O."""

from bisect import bisect_right
from collections import Counter, defaultdict
import argparse
import json
import re
import sys


VERSION = re.compile(r"[0-9]{1,3}\.[0-9]{1,3}\.[0-9]{1,3}(-(alpha|beta|rc)\.[0-9]{1,3}(\.[0-9]{1,3})?)?")
TAG = re.compile(r"[0-9a-f]{16}")
EVENT = re.compile(r"(?:^|\| )(responses_ws_handshake|responses_step|responses_retry|responses_first503) (.+)")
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
    # New logs bind the full release in client_tag. Redacting a release for
    # reporting must not change eligibility. Retain older log semantics.
    if all("turn_class" in r for r in rows[1:3]):
        return "candidate" if all(r.get("allowed") == "true" for r in rows[1:3]) else "client_ineligible"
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
                receipt = label(row, "receipt", {"blocked", "stopped", "pending", "interrupted", "tool_batch",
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


FIRST_KINDS = {"signed", "tools", "regeneration", "recovery"}
FIRST_CLIENTS = {"eligible", "product", "origin", "version", "request_id", "ua_missing", "ua_multiple", "product_format"}
FIRST_EVENTS = {
    "post_arrived", "ws_again", "ws_after_switch", "other_post", "different_step",
    "different_after_switch", "stale", "other_turn", "other_client", "skip_untracked",
    "skip_shape_or_stop", "skip_age", "skip_receipt", "skip_release", "skip_scope",
    "withdrawn", "withdraw_error", "guard_unavailable", "consume_error", "lookup_error",
} | {prefix + reason for prefix in ("skip_", "retry_") for reason in FIRST_CLIENTS - {"eligible"}} | {
    kind + "_" + action for kind in FIRST_KINDS
    for action in ("offered", "already_offered", "overtaken", "busy", "untracked_busy", "ineligible", "too_late", "changed", "store_error", "would_switch", "switch")
}


def summarize_first503(traces, clients, modes, events, recognition):
    """Count distinct affected steps. A subsequent HTTP completion alone never proves a switch."""
    groups = defaultdict(Counter)
    totals = Counter()
    switched_after, retry_handshakes = Counter(), Counter()
    for rows in traces.values():
        kind = None
        first_signal_ms = 0
        offered_at = 0
        failures = streak = longest = 0
        evidence = set()
        for event, row in rows:
            transport, outcome = row.get("transport"), row.get("outcome")
            if event == "responses_first503":
                action = row.get("event")
                if not kind:
                    continue
                if failures == 1 and not first_signal_ms and action in FIRST_EVENTS and (
                        action.startswith("skip_") or action.startswith(kind + "_") and not action.endswith("_switch")):
                    first_signal_ms = timestamp(row, "at_ms")
                if action == kind + "_offered":
                    offered_at = failures
                    if failures == 1:
                        evidence.add("first_offered")
                elif action == "withdrawn":
                    offered_at = first_signal_ms = 0
                    evidence.discard("first_offered")
                elif action == kind + "_switch" and "switch" not in evidence:
                    # Count late switches, but never use them to prove first-error success.
                    evidence.add("switch")
                    if not offered_at or offered_at != failures:
                        evidence.add("unlinked_switch")
                    elif failures == 1:
                        evidence.add("first_switch")
                    else:
                        evidence.add("late_switch")
                    switched_after[str(failures) if failures <= 5 else "6+"] += 1
                elif "first_offered" in evidence and failures == 1:
                    if action == kind + "_would_switch":
                        evidence.add("would_switch")
                    elif action == "ws_again" and "would_switch" in evidence:
                        evidence.add("shadow_confirmed")
                if action == "post_arrived" and "switch" in evidence:
                    evidence.add("post_arrived")
                continue
            failure = None
            if transport == "ws":
                if event == "responses_step" and outcome == "not_dispatched" and row.get("signed") == "true":
                    failure = "tools" if row.get("tools") == "true" else "signed"
                elif event == "responses_retry" and outcome in WAITS:
                    failure = "recovery" if outcome == "awaiting_http_recovery" else "regeneration"
            if failure:
                kind = kind or failure
                failures += 1
                if failures == 2 and first_signal_ms:
                    # Only the actual second refusal on this step. A nearby
                    # unrelated upgrade is never evidence of a retry.
                    delta = timestamp(row, "upgrade_ms") - first_signal_ms
                    window = ("unknown" if not timestamp(row, "upgrade_ms") else
                              "preexisting" if delta <= 0 else "under15" if delta < HINT_MS else
                              "under30" if delta < 30000 else "under45" if delta < 45000 else "later")
                    turn = label(row, "turn_class", {"valid", "missing", "multiple", "scope", "invalid"})
                    if turn == "valid" and row.get("frame_ok") != "true":
                        turn = "different_or_unverified"
                    retry_handshakes[window + "." + turn] += 1
                streak += 1
                longest = max(streak, longest)
            elif event == "responses_step":
                streak = 0
            if transport == "http_stream" and "post_arrived" in evidence:
                if (event == "responses_step" and outcome in COMPLETED and row.get("settled_completion") == "true"
                        or event == "responses_retry" and outcome == "terminal_written"):
                    evidence.add("http_completed")
        if not kind:
            continue
        counts = Counter(affected=1, refusals=failures, consecutive_3=int(longest >= 3), consecutive_5=int(longest >= 5))
        counts.update(evidence)
        if longest >= 3 and "shadow_confirmed" in evidence:
            counts["confirmed_in_3"] += 1
        if {"http_completed", "first_switch"} <= evidence and failures == 1:
            counts["one_then_completed"] += 1
        groups[kind].update(counts)
        totals.update(counts)
    warnings = []
    if not events and not modes:
        warnings.append("no_v3_evidence")
    elif not totals["affected"]:
        warnings.append("no_affected_steps")
    elif not totals["first_offered"]:
        warnings.append("no_first_offer")
    elif not totals["would_switch"] and not totals["switch"]:
        warnings.append("no_matching_reconnect")
    if totals["would_switch"] > totals["shadow_confirmed"]:
        warnings.append("unconfirmed_shadow")
    if totals["late_switch"]:
        warnings.append("late_switch")
    if totals["unlinked_switch"]:
        warnings.append("unlinked_switch")
    if totals["switch"] > totals["post_arrived"]:
        warnings.append("switch_without_post")
    if totals["post_arrived"] > totals["http_completed"]:
        warnings.append("post_without_completion")
    if events["different_step"] or events["different_after_switch"]:
        warnings.append("different_step")
    return dict(upgraded_clients=clients, upgraded_modes=modes, recognition=recognition, events=events, by_kind=groups,
                totals=totals, warnings=warnings, switched_after=switched_after, retry_handshakes=retry_handshakes)


def summarize(lines):
    versions = defaultdict(Counter)
    openings = defaultdict(list)
    steps = defaultdict(list)
    gaps, clients = Counter(), Counter()
    records = defaultdict(list)
    traces = defaultdict(list)
    new_clients, modes, events, recognition = Counter(), Counter(), Counter(), Counter()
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
            if "first503_client" in row:
                client = label(row, "first503_client", FIRST_CLIENTS)
                new_clients[client + (".turn" if row.get("turn_ok") == "true" else ".no_turn")] += 1
            if "first503_mode" in row:
                modes[label(row, "first503_mode", FIRST_KINDS | {"all", "observe", "off",
                                                             "signed+tools", "signed+regeneration", "tools+regeneration"})] += 1
            ua = label(row, "ua_class", {"missing", "parsed", "multiple", "product_format", "version_format"})
            origin = label(row, "origin_class", {"missing", "multiple", "matched", "mismatch", "normalized", "invalid"})
            clients[ua + "." + origin] += 1
            if "first503_client" in row:
                shape = ua + "." + origin
                if "turn_class" not in row and ua == "parsed" and origin == "matched":
                    shape += ".listed" if row.get("allowed") == "true" else ".unlisted"
                recognition[shape + "." + client] += 1
            for key in ("origin_ok", "request_ok", "turn_ok", "allowed", "redis"):
                if row.get(key) != "true":
                    gaps[key] += 1
            if TAG.fullmatch(row.get("turn_tag", "")):
                openings[row["turn_tag"]].append(timestamp(row, "opened_ms"))
            continue
        if event == "responses_first503":
            events[label(row, "event", FIRST_EVENTS)] += 1
        step = row.get("step", "")
        if not TAG.fullmatch(step):
            continue
        traces[step].append((event, row))
        if event == "responses_first503":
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
                first503=summarize_first503(traces, new_clients, modes, events, recognition),
                not_dispatched=groups, recovery=summarize_recovery(records, routes))


def first503_check(report, phase, kind):
    """A positive sample is necessary, never sufficient for a release decision."""
    group = report["by_kind"].get(kind, {})
    if not group.get("affected"):
        return "no_affected_steps"
    if not group.get("first_offered"):
        return "no_first_offer"
    if "different_step" in report["warnings"]:
        return "different_step"
    if phase == "observe":
        if not group.get("confirmed_in_3"):
            return "no_confirmed_repeat"
        if group.get("would_switch") != group.get("shadow_confirmed"):
            return "unconfirmed_shadow"
    else:
        if not group.get("switch"):
            return "no_switch"
        if group.get("switch") != group.get("post_arrived"):
            return "switch_without_post"
        if group.get("switch") != group.get("one_then_completed"):
            return "repeat_or_incomplete"
    return "evidence_present"


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--require-first503", choices=["observe", "live"])
    parser.add_argument("--kind", choices=sorted(FIRST_KINDS))
    args = parser.parse_args()
    if bool(args.require_first503) != bool(args.kind):
        parser.error("--require-first503 and --kind must be supplied together")
    report = summarize(sys.stdin)
    failed = False
    if args.kind:
        check = first503_check(report["first503"], args.require_first503, args.kind)
        report["first503"]["check"] = dict(phase=args.require_first503, kind=args.kind, result=check)
        failed = check != "evidence_present"
    print(json.dumps(report, indent=2, sort_keys=True))
    sys.exit(int(failed))
