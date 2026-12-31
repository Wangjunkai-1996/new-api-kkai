"""Offline fixtures for the Responses WS observation report."""

import json
import unittest

from scripts.kkai.responses_ws_shadow import first503_check, summarize


def attempt(opened, finished, *, step="a"*16, **changes):
    headers = dict(shadow="v1", opened_ms=opened, version="0.177.3", allowed="true",
                   origin_ok="true", request_ok="true", turn_ok="true", redis="true", turn_tag="b"*16)
    fields = dict(transport="ws", outcome="not_dispatched", step=step, tools="true", frame_ok="true",
                  bound="false", signed="true", stopped="false", disconnected="false",
                  client_tag="c"*16, shape="batch", input_tag="d"*16, finished_ms=finished)
    for key, val in changes.items():
        (headers if key in headers else fields)[key] = val

    def log(event, labels):
        return "[SYS] 2026/01/01 - 00:00:00 | " + event + " " + " ".join(f"{k}={v}" for k, v in labels.items())

    return [log("responses_ws_handshake", headers), log("responses_step", {**headers, **fields})]


class TestResponsesWSShadow(unittest.TestCase):
    def test_late_switch_does_not_pass_first_error_acceptance(self):
        tag = " step=" + "c"*16
        refused = "responses_retry transport=ws outcome=awaiting_http_regeneration" + tag
        event = "responses_first503" + tag + " event="
        done = "responses_step transport=http_stream outcome=completed settled_completion=true" + tag
        rows = [refused, event + "regeneration_busy"] * 3 + [refused, event + "regeneration_offered",
                event + "regeneration_switch", event + "post_arrived", done]
        first = [line.replace("c"*16, "b"*16) for line in rows[6:]]
        report = summarize(first + rows)["first503"]
        self.assertEqual({"1": 1, "4": 1}, report["switched_after"])
        self.assertEqual(2, report["totals"]["http_completed"])
        self.assertEqual(1, report["totals"]["one_then_completed"])
        self.assertEqual(1, report["totals"]["late_switch"])
        self.assertEqual(3, report["events"]["regeneration_busy"])
        self.assertEqual("repeat_or_incomplete", first503_check(report, "live", "regeneration"))

    def test_only_bound_retry_time_counts(self):
        tag = " step=" + "d"*16
        failure = "responses_retry transport=ws outcome=awaiting_http_regeneration" + tag
        # An unrelated opening cannot qualify a missing turn or change its timestamp.
        first = [failure, "responses_first503 event=regeneration_offered at_ms=20000" + tag,
                 "responses_ws_handshake shadow=v1 upgrade_ms=21000 turn_class=valid turn_ok=true"]
        for suffix in ("switch", "would_switch"):
            orphan = first[1].replace("_offered", "_" + suffix)
            self.assertFalse(summarize([failure, orphan, failure])["first503"]["retry_handshakes"])
        for at, turn, same, expected in [
                (22000, "missing", "false", "under15.missing"),
                (34999, "valid", "true", "under15.valid"),
                (35000, "valid", "false", "under30.different_or_unverified"),
                (52000, "valid", "true", "under45.valid"),
                (19000, "valid", "true", "preexisting.valid")]:
            retry = f"{failure} upgrade_ms={at} turn_class={turn} frame_ok={same}"
            report = summarize(first + [retry, retry])["first503"]
            self.assertEqual({expected: 1}, report["retry_handshakes"])
            self.assertFalse(report["totals"]["switch"])

    def test_recovery_uses_the_common_transport_report(self):
        tag = " step=" + "d"*16
        event = "responses_first503" + tag + " event="
        rows = ["responses_retry transport=ws outcome=awaiting_http_recovery" + tag,
                event + "recovery_offered", event + "recovery_switch", event + "post_arrived",
                "responses_retry transport=http_stream outcome=terminal_written" + tag]
        report = summarize(rows)["first503"]
        self.assertEqual("evidence_present", first503_check(report, "live", "recovery"))
        self.assertEqual("no_affected_steps", first503_check(report, "live", "regeneration"))

    def test_first503_shadow_requires_same_socket_confirmation(self):
        first = attempt(100, 200)
        first[0] += " first503_client=eligible first503_mode=observe ua_class=product_format origin_class=mismatch"
        tag = " step=" + "a"*16
        def log(event):
            return "responses_first503 event=" + event + tag
        lines = first + [log("tools_offered"), log("tools_would_switch")]
        self.assertIn("unconfirmed_shadow", summarize(lines)["first503"]["warnings"])
        other = summarize(lines + [log("different_step")])["first503"]
        self.assertIn("different_step", other["warnings"])
        self.assertFalse(other["totals"]["shadow_confirmed"])
        data = summarize(lines + [log("ws_again")] + [first[1]]*4)
        result = data["first503"]
        self.assertEqual("evidence_present", first503_check(result, "observe", "tools"))
        self.assertEqual("no_affected_steps", first503_check(result, "observe", "signed"))
        self.assertEqual("no_switch", first503_check(result, "live", "tools"))
        self.assertEqual({"product_format.mismatch.eligible": 1}, result["recognition"])
        self.assertEqual({"eligible.turn": 1}, result["upgraded_clients"])
        self.assertEqual({"observe": 1}, result["upgraded_modes"])
        mixed = summarize([first[0].replace("mode=observe", "mode=signed+tools")])
        self.assertEqual({"signed+tools": 1}, mixed["first503"]["upgraded_modes"])
        self.assertEqual(1, result["totals"]["confirmed_in_3"])
        self.assertEqual(1, result["by_kind"]["tools"]["consecutive_5"])
        self.assertFalse(result["totals"]["switch"])
        self.assertEqual(5, data["recovery"]["finish"]["ws.not_dispatched"])

    def test_first503_requires_linked_settled_post(self):
        tag = " step=" + "a"*16
        lines = ["responses_retry transport=ws outcome=awaiting_http_regeneration receipt=blocked" + tag,
                 "responses_first503 event=regeneration_offered" + tag,
                 "responses_first503 event=regeneration_switch" + tag]
        done = "responses_step transport=http_stream outcome=completed settled_completion=true" + tag
        result = summarize(lines + [done])["first503"]
        self.assertIn("switch_without_post", result["warnings"])
        self.assertEqual("switch_without_post", first503_check(result, "live", "regeneration"))
        self.assertFalse(result["totals"]["one_then_completed"])
        lines += ["responses_first503 event=post_arrived" + tag]
        self.assertIn("post_without_completion", summarize(lines)["first503"]["warnings"])
        self.assertIn("post_without_completion", summarize(lines + [done.replace("true", "false")])["first503"]["warnings"])
        result = summarize(lines + [done, done])["first503"]
        self.assertEqual(1, result["by_kind"]["regeneration"]["one_then_completed"])
        self.assertEqual([], result["warnings"])
        self.assertEqual("evidence_present", first503_check(result, "live", "regeneration"))
        repeated = summarize(lines + [lines[0], done])["first503"]
        self.assertEqual("repeat_or_incomplete", first503_check(repeated, "live", "regeneration"))

    def test_first503_old_window_or_missed_first(self):
        first = attempt(100, 200, tools="false")
        self.assertIn("no_v3_evidence", summarize(first)["first503"]["warnings"])
        first[0] += " first503_mode=observe first503_client=private"
        self.assertIn("no_affected_steps", summarize(first[:1])["first503"]["warnings"])
        tag = " step=" + "a"*16
        offer = "responses_first503 event=signed_offered" + tag
        missed = first + [first[1], offer, "responses_first503 event=private" + tag]
        result = summarize(missed)["first503"]
        self.assertIn("no_first_offer", result["warnings"])
        self.assertNotIn("private", json.dumps(result))
        self.assertNotIn("a"*16, json.dumps(result))
        self.assertIn("no_matching_reconnect", summarize(first + [offer])["first503"]["warnings"])
        self.assertIn("no_first_offer", summarize(first + [offer, "responses_first503 event=withdrawn" + tag])["first503"]["warnings"])

    def test_regeneration_and_exact_record(self):
        step = " step=" + "b"*16
        rec = "a"*16
        tags = " obs_input=" + "c"*16 + " obs_options=" + "d"*16
        write = "responses_step transport=ws outcome=completed_unsupported publish=stored" + step + tags
        read = "responses_retry transport=http outcome=regenerating" + step
        waiting = "responses_retry transport=ws outcome=awaiting_http_regeneration" + step
        lines = [write + " obs_write=" + rec + " receipt_detail=tool_caller_extension_null",
                 write + " obs_write=" + "e"*16 + " receipt_detail=private"]
        lines += [waiting] * 5
        lines += [read + tags + " obs_read=" + rec, read + " obs_input=oversize obs_read=" + rec,
                  read + tags + " obs_read=" + "f"*16, "responses_step transport=http_stream outcome=completed" + step]
        result = summarize(lines)
        self.assertEqual(0, result["not_dispatched"]["all"]["steps"])
        recovery = result["recovery"]
        self.assertEqual({"ws.tool_caller_extension_null": 1, "ws.unknown": 1}, recovery["rejected"])
        self.assertEqual({"http.completed_unsupported.input_same.options_same": 1,
                          "http.completed_unsupported.input_unknown.options_unknown": 1,
                          "http.unknown.input_unknown.options_unknown": 1}, recovery["regenerating"])
        self.assertEqual({"5+": 1}, recovery["waits"]["awaiting_http_regeneration"]["http_completed"])
        self.assertNotIn("private", json.dumps(result))
        self.assertNotIn(rec, json.dumps(result))

    def test_retry_streams_are_separate(self):
        step = " step=" + "b"*16
        tag = " attempt=" + "5"*16
        lines = ["responses_ws_handshake shadow=v1 version=private ua_class=product_format origin_class=mismatch",
                 "responses_retry transport=ws outcome=awaiting_http_recovery" + step,
                 "responses_retry transport=ws outcome=private receipt_match=private" + step,
                 "responses_step transport=ws outcome=unsafe_to_repeat dispatch=ws_written" + step + tag,
                 "responses_step transport=ws outcome=unconfirmed" + step,
                 "ingress_ws_reconnect outcome=owner_conflict prior_turn=same" + tag,
                 "ingress_ws_observe stage=private" + tag]
        data = summarize(lines)
        self.assertEqual(data["handshake_classes"], {"product_format.mismatch": 1})
        recovery = data["recovery"]
        self.assertEqual({"unsafe_to_repeat.matched": 1, "unconfirmed.unmatched": 1}, recovery["ws_join"])
        self.assertEqual(1, recovery["ws_evidence"]["unsafe_to_repeat.owner_conflict.same"])
        self.assertEqual({"1": 1}, recovery["waits"]["awaiting_http_recovery"]["no_http_completion_seen"])
        self.assertNotIn("private", json.dumps(data))
        self.assertNotIn("5"*16, json.dumps(data))

    def test_steps_not_retries(self):
        lines = (attempt(100, 200, bound="true", shape="delta", frame_ok="false") +
                 attempt(300, 400) + attempt(500, 600) + attempt(700, 800))
        lines += ["responses_step transport=http_stream outcome=completed_unsupported step=" + "a"*16]
        lines += attempt(900, 1000, step="e"*16, tools="false", signed="false", version="private", origin_ok="false")
        data = summarize(lines)
        self.assertNotIn("private", json.dumps(data))
        self.assertNotIn("a"*16, json.dumps(data))
        self.assertEqual(data["handshakes"]["0.177.3"]["compatible"], 4)
        self.assertEqual(data["handshake_gaps"]["origin_ok"], 1)
        counts = data["not_dispatched"]
        self.assertEqual(counts["all"]["steps"], 2)
        self.assertEqual(counts["all"]["candidate_pct"], 50)
        self.assertEqual(counts["tools"]["steps"], 1)
        self.assertEqual(counts["tools"]["signed_attempts"], 4)
        self.assertEqual(counts["tools"]["candidates"], 1)
        self.assertEqual(counts["tools"]["candidate_http_completed"], 1)
        self.assertEqual(counts["tools"]["retry_versions"]["0.177.3"]["compatible"], 1)

    def test_vetoes_and_unknowns(self):
        cases = [
            ("unsigned", {"signed": "false"}), ("input_changed", {"input_tag": "f"*16}),
            ("client_changed", {"client_tag": "f"*16}), ("handshake", {"frame_ok": "false"}),
            ("handshake", {"request_ok": "false"}), ("bound", {"bound": "true"}),
            ("unsafe", {"stopped": "true"}), ("unsafe", {"disconnected": "true"}),
            ("unsafe", {"billing_uncertain": "true"}), ("incomplete_batch", {"shape": "incomplete_batch"}),
            ("tool_followup", {"shape": "tool_followup"}),
            ("no_shared_store", {"redis": "false"}), ("unobserved", {"shadow": "absent"}),
        ]
        for reason, change in cases:
            with self.subTest(change=change):
                lines = attempt(100, 200) + attempt(300, 400) + attempt(500, 600, **change) + attempt(700, 800)
                result = summarize(lines)["not_dispatched"]["tools"]
                self.assertEqual(result["candidates"], 0)
                self.assertEqual(result["verdicts"], {reason: 1})

    def test_old_logs_do_not_imply_zero_coverage(self):
        old = "responses_step transport=ws outcome=not_dispatched step=" + "a"*16 + " tools=true"
        result = summarize([old])["not_dispatched"]["tools"]
        self.assertEqual(result["verdicts"], {"unobserved": 1})
        self.assertIsNone(result["candidate_pct"])

    def test_clock_ambiguity_and_versions(self):
        unlisted = dict(version="0.199.1", allowed="false")
        redacted = dict(version="other", turn_class="valid")
        for reason, rest in [
            ("no_full_retry", []),
            ("no_third_refusal", attempt(300, 400)),
            ("expired", attempt(300, 400) + attempt(15400, 15500)),
            ("overlap", attempt(300, 400) + attempt(390, 800)),
            ("ambiguous_handshake", attempt(300, 400) + attempt(410, 430)[:1] + attempt(500, 600)),
            ("ambiguous_handshake", attempt(300, 400) + attempt(350, 375)[:1] + attempt(500, 600)),
            ("ambiguous_handshake", attempt(300, 400) + attempt(500, 600)[1:]),
            ("candidate", attempt(300, 400, **redacted) + attempt(500, 600, **redacted)),
            ("unlisted_version", attempt(300, 400, **unlisted) + attempt(500, 600, **unlisted)),
            ("candidate", attempt(300, 400) + attempt(15399, 17000)),
        ]:
            with self.subTest(reason=reason):
                result = summarize(attempt(100, 200) + rest)["not_dispatched"]["tools"]
                self.assertEqual(result["verdicts"], {reason: 1})


if __name__ == "__main__":
    unittest.main()
