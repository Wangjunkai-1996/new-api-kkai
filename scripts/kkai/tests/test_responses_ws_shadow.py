"""Offline fixtures for the Responses WS observation report."""

import json
import unittest

from scripts.kkai.responses_ws_shadow import summarize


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
        for reason, rest in [
            ("no_full_retry", []),
            ("no_third_refusal", attempt(300, 400)),
            ("expired", attempt(300, 400) + attempt(15400, 15500)),
            ("overlap", attempt(300, 400) + attempt(390, 800)),
            ("ambiguous_handshake", attempt(300, 400) + attempt(410, 430)[:1] + attempt(500, 600)),
            ("ambiguous_handshake", attempt(300, 400) + attempt(350, 375)[:1] + attempt(500, 600)),
            ("ambiguous_handshake", attempt(300, 400) + attempt(500, 600)[1:]),
            ("unlisted_version", attempt(300, 400, **unlisted) + attempt(500, 600, **unlisted)),
            ("candidate", attempt(300, 400) + attempt(15399, 17000)),
        ]:
            with self.subTest(reason=reason):
                result = summarize(attempt(100, 200) + rest)["not_dispatched"]["tools"]
                self.assertEqual(result["verdicts"], {reason: 1})


if __name__ == "__main__":
    unittest.main()
