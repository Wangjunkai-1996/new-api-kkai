#!/usr/bin/env python3
"""Offline contract checks for release plans and evidence inventories."""

import copy
import json
from pathlib import Path
import shutil
import subprocess
import sys
import tempfile
import unittest


ROOT = Path(__file__).parent
SOURCE = "1" * 40
DIGEST = "a" * 64
VERSION = "kkai-prod-20260805.1-111111111"


class ReleaseReviewTest(unittest.TestCase):
    def setUp(self):
        temporary = tempfile.TemporaryDirectory()
        self.addCleanup(temporary.cleanup)
        self.root = Path(temporary.name)
        self.metadata = self.root / "metadata.json"
        self.identity = {"release_id": VERSION, "source_sha": SOURCE, "archive_sha256": DIGEST}
        self.write(self.metadata, {"version": VERSION, "source_sha": SOURCE, "archive_sha256": DIGEST})
        self.index = self.root / "review.json"

    def write(self, path, value):
        path.write_text(json.dumps(value) if isinstance(value, dict) else value)
        return path

    def cli(self, *args, tool=None):
        return subprocess.run([sys.executable, str(tool or ROOT / "release-record.py"), *map(str, args)],
                              capture_output=True, text=True, timeout=10)

    def evidence(self, review, role, value, at):
        name = role + ".txt"
        self.write(self.root / name, value)
        review["evidence"][role] = {"path": name, "observed_at": "2026-08-05T" + at + "Z"}

    def backend_review(self):
        review = {"format_version": 1, **self.identity, "target_slot": "green", "rollout_id": "rollout-current",
                  "attribution": "unrelated", "attribution_evidence": "error-window", "business_testing": "user-owned",
                  "cleanup": "protected", "workflows": ["keep Academy publishing"], "evidence": {},
                  "windows": {"baseline_start": "2026-08-05T09:55:00Z", "baseline_end": "2026-08-05T10:00:00Z",
                              "candidate_start": "2026-08-05T10:07:02Z", "candidate_end": "2026-08-05T10:12:02Z"}}
        for role, at in (("schema", "09:59:00"), ("preflight", "10:00:00"), ("handoff-ready", "10:07:01"),
                         ("error-window", "10:13:02"), ("rollback", "10:13:03"), ("cleanup", "10:13:04")):
            self.evidence(review, role, "reviewed fixture evidence", at)
        for role, key, result, at in (("stage", "STAGE_RESULT", "staged", "10:00:00"),
                                      ("candidate", "STATUS", "ready", "10:00:01"),
                                      ("promote", "PROMOTE_RESULT", "promoted", "10:07:02")):
            value = f"KKAI_CANDIDATE_{key}={result}\nKKAI_CANDIDATE_VERSION={VERSION}\n"
            if role != "promote":
                value += "KKAI_CANDIDATE_SLOT=green\n"
            self.evidence(review, role, value, at)
        review["evidence"]["stage"]["started_at"] = "2026-08-05T10:00:00Z"
        self.evidence(review, "candidate-api", {"success": True, "data": {"version": VERSION}}, "10:00:02")
        for percent, start, end in ((10, "10:01:00", "10:03:00"), (50, "10:03:00", "10:05:00"), (100, "10:05:00", "10:07:00")):
            value = {"result": "status", "status": "active", "healthy": True, "drift": [],
                     "state": {"rollout_id": "rollout-current", "target_slot": "green", "target_version": VERSION,
                               "percent": percent, "observation_started_at": f"2026-08-05T{start}Z",
                               "observation_ends_at": f"2026-08-05T{end}Z"}}
            self.evidence(review, f"canary-{percent}", value, end)
        status = {"overall": True, "version": VERSION, "active_slot": "green", "health": "ok", "snapshot": "stable", "rollback": "ready"}
        self.evidence(review, "status-immediate", status, "10:07:03")
        self.evidence(review, "status-delayed", status, "10:12:03")
        return review

    def report(self, review, *args):
        self.write(self.index, review)
        result = self.cli("report", "--metadata", self.metadata, "--review", self.index, *args)
        self.assertEqual(result.returncode, 0, result.stderr)
        return json.loads(result.stdout)

    def test_complete_inventory_still_requires_operator_review_and_never_approves(self):
        result = self.report(self.backend_review())
        self.assertEqual(result["evidence_completeness"], "ready_for_operator_review")
        self.assertEqual(result["assessment"], "review_required")
        self.assertEqual(result["deployment"], "receipt_present")
        self.assertEqual(result["business_testing"], "user-owned")
        self.assertEqual(result["cleanup"], "protected")
        self.assertEqual(result["issues"], [])
        self.assertNotIn("reviewed fixture evidence", json.dumps(result))

    def test_successful_timing_alone_cannot_complete_release(self):
        record = self.write(self.root / "record.json", {"format_version": 1, "release_id": VERSION, "source_sha": SOURCE,
                            "kind": "stage", "result": "passed", "exit_code": 0, "identity": {"archive_sha256": DIGEST}})
        result = self.cli("report", "--metadata", self.metadata, "--record", record)
        self.assertEqual(result.returncode, 0, result.stderr)
        report = json.loads(result.stdout)
        self.assertEqual(report["deployment"], "unknown")
        self.assertEqual(report["evidence_completeness"], "incomplete")
        self.assertIn("promote", report["missing"])

    def test_old_rollout_and_wrong_status_are_reported_as_mismatches(self):
        review = self.backend_review()
        for role, field, replacement in (("canary-50", "rollout_id", "rollout-old"), ("status-delayed", "version", "old-version")):
            with self.subTest(role=role):
                path = self.root / review["evidence"][role]["path"]
                original = path.read_text()
                value = json.loads(original)
                (value["state"] if role.startswith("canary") else value)[field] = replacement
                self.write(path, value)
                result = self.report(review)
                self.assertEqual(result["evidence_completeness"], "incomplete")
                self.assertTrue(any(role in issue for issue in result["issues"]))
                path.write_text(original)

    def test_overlapping_canaries_cannot_share_observation_time(self):
        review = self.backend_review()
        path = self.root / "canary-50.txt"
        value = json.loads(path.read_text())
        value["state"]["observation_started_at"] = "2026-08-05T10:02:59Z"
        self.write(path, value)
        result = self.report(review)
        self.assertEqual(result["evidence_completeness"], "incomplete")
        self.assertTrue(any("overlap" in issue for issue in result["issues"]))

    def test_missing_early_and_overlapping_evidence_never_passes(self):
        original = self.backend_review()
        cases = (("missing-status", "status-delayed", None), ("short-canary", "canary-100", "10:06:00"),
                 ("write-lag", "error-window", "10:12:59"), ("late-stage-start", "stage", "09:59:59"))
        for label, role, at in cases:
            with self.subTest(label=label):
                review = copy.deepcopy(original)
                if at is None:
                    del review["evidence"][role]
                elif label == "late-stage-start":
                    review["evidence"][role]["started_at"] = "2026-08-05T" + at + "Z"
                else:
                    review["evidence"][role]["observed_at"] = "2026-08-05T" + at + "Z"
                self.assertEqual(self.report(review)["evidence_completeness"], "incomplete")

    def test_cleanup_and_attribution_remain_separate_from_successful_deployment(self):
        review = self.backend_review()
        review.update(cleanup="deferred", attribution="inconclusive", business_testing="agent-assigned")
        result = self.report(review)
        self.assertEqual(result["deployment"], "receipt_present")
        self.assertEqual(result["cleanup"], "deferred")
        self.assertEqual(result["evidence_completeness"], "incomplete")
        self.assertIn("business acceptance ownership/result", result["missing"])

    def test_mismatched_artifact_or_timing_rollout_is_rejected(self):
        review = self.backend_review()
        for field, value in (("source_sha", "2" * 40), ("archive_sha256", "b" * 64)):
            with self.subTest(field=field):
                self.write(self.index, {**review, field: value})
                result = self.cli("report", "--metadata", self.metadata, "--review", self.index)
                self.assertNotEqual(result.returncode, 0)
        self.write(self.index, review)
        record = self.write(self.root / "record.json", {"format_version": 1, "release_id": VERSION, "source_sha": SOURCE,
                            "kind": "manual-check", "result": "passed", "identity": {"archive_sha256": DIGEST, "rollout_id": "old-rollout"}})
        self.assertNotEqual(self.cli("report", "--metadata", self.metadata, "--review", self.index, "--record", record).returncode, 0)

    def test_frontend_already_active_is_supported_without_inventing_backend_pair(self):
        release = "frontend-independent"
        self.write(self.metadata, {"artifact": "new-api-frontend", "format_version": 2, **self.identity, "release_id": release})
        review = {"format_version": 1, **self.identity, "release_id": release, "evidence": {},
                  "attribution": "unrelated", "attribution_evidence": "public-acceptance", "business_testing": "user-owned", "cleanup": "completed", "workflows": ["Academy reader"]}
        for role in ("compatibility", "public-acceptance", "rollback", "cleanup"):
            self.evidence(review, role, "reviewed fixture", "10:15:00")
        self.evidence(review, "frontend-prepare", f"FRONTEND_PREPARE_RESULT=prepared\nFRONTEND_RELEASE_ID={release}\n", "10:00:00")
        self.evidence(review, "frontend-activate", f"FRONTEND_ACTIVATE_RESULT=already-active\nFRONTEND_RELEASE_ID={release}\n", "10:01:00")
        result = self.report(review)
        self.assertEqual(result["evidence_completeness"], "ready_for_operator_review")
        self.assertNotIn("backend_source_sha", result)
        early = copy.deepcopy(review)
        early["evidence"]["public-acceptance"]["observed_at"] = "2026-08-05T10:00:01Z"
        self.assertEqual(self.report(early)["evidence_completeness"], "incomplete")
        self.write(self.root / "frontend-prepare.txt", "FRONTEND_PREPARE_RESULT=already-prepared\n")
        self.assertEqual(self.report(review)["evidence_completeness"], "incomplete")

    def test_invalid_inputs_fail_without_echoing_raw_evidence(self):
        review = self.backend_review()
        self.write(self.root / "status-delayed.txt", "private-fixture-not-json")
        self.write(self.index, review)
        result = self.cli("report", "--metadata", self.metadata, "--review", self.index)
        self.assertNotEqual(result.returncode, 0)
        self.assertNotIn("private-fixture", result.stderr + result.stdout)
        for path in ("../escape", "/etc/passwd"):
            review["evidence"]["status-delayed"]["path"] = path
            self.write(self.index, review)
            self.assertNotEqual(self.cli("report", "--metadata", self.metadata, "--review", self.index).returncode, 0)

    def test_legacy_frontend_requires_legacy_review(self):
        self.write(self.metadata, {"artifact": "new-api-frontend", "format_version": 1, **self.identity})
        result = self.cli("report", "--metadata", self.metadata)
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual(json.loads(result.stdout)["evidence_completeness"], "unsupported_frontend_format")

    def test_business_ownership_without_workflow_scope_is_incomplete(self):
        review = self.backend_review()
        del review["workflows"]
        result = self.report(review)
        self.assertEqual(result["evidence_completeness"], "incomplete")
        self.assertIn("affected workflows and retained features", result["missing"])

    def test_offline_plan_preserves_independent_baselines_and_creates_no_files(self):
        tool_dir = self.root / "tools"
        tool_dir.mkdir()
        for name in ("release-record.py", "release_review.py", "manual-deployment-contract.env"):
            shutil.copyfile(ROOT / name, tool_dir / name)
        before = sorted(p.relative_to(self.root) for p in self.root.rglob("*"))
        result = self.cli("plan", "--source-sha", SOURCE, "--scope", "combined",
                          "--frontend-source-sha", "2" * 40, "--backend-source-sha", "3" * 40,
                          "--frontend-format", "2", "--workflow", "keep Academy",
                          "--check", "scoped fixture test", tool=tool_dir / "release-record.py")
        self.assertEqual(result.returncode, 0, result.stderr)
        plan = json.loads(result.stdout)
        self.assertEqual(plan["baselines"]["frontend_source_sha"], "2" * 40)
        self.assertEqual(plan["baselines"]["backend_source_sha"], "3" * 40)
        self.assertIsNone(plan["schema_contract"])
        self.assertTrue(any("schema profile" in item for item in plan["missing"]))
        self.assertEqual(plan["assessment"], "planning_only")
        self.assertEqual(before, sorted(p.relative_to(self.root) for p in self.root.rglob("*")))

    def test_documentation_plan_does_not_request_production_gates(self):
        result = self.cli("plan", "--source-sha", SOURCE, "--scope", "documentation", "--check", "git diff --check", "--format", "markdown")
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertNotIn("Read official status", result.stdout)
        self.assertIn("planning_only", result.stdout)


if __name__ == "__main__":
    unittest.main()
