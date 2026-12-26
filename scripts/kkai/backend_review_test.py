"""Offline tests for the backend Make targets with synthetic local evidence."""

import hashlib
import json
import os
from pathlib import Path
import subprocess
import tempfile
import unittest


ROOT = Path(__file__).resolve().parents[2]
SHA = "1" * 40
VERSION = "kkai-prod-20260805.1-111111111"
DIGEST = hashlib.sha256(b"example").hexdigest()
START = "2026-08-05T10:00:00Z"


class BackendReviewTests(unittest.TestCase):
    def setUp(self):
        temp = tempfile.TemporaryDirectory()
        self.addCleanup(temp.cleanup)
        self.root = Path(temp.name)
        self.meta = self.root / (VERSION + ".json")
        self.meta.write_text(json.dumps(dict(version=VERSION, source_sha=SHA, archive_sha256=DIGEST,
            schema_contract="bridge", frontend_mode="external", platform="linux/amd64",
            archive=VERSION + ".tar", image_tag="kkai-newapi-manual:" + VERSION)))
        for tool in ("docker", "bun", "curl", "scp", "ssh"):
            script = self.root / tool
            script.write_text('#!/bin/sh\ntouch "$TMPDIR/connected"\nexit 1\n')
            script.chmod(0o755)
        self.files = 0

    def run_tool(self, action, fail=False, **opts):
        env = dict(os.environ, TMPDIR=str(self.root), PATH=str(self.root) + ":" + os.environ["PATH"],
                   RELEASE_DIR=str(self.root), FORMAT="json", LIVE="1", METADATA="", REVIEW="", LIMIT="20")
        env.pop("MAKEFLAGS", None)
        before = {p: p.lstat().st_mtime_ns for p in self.root.rglob("*")}
        run = subprocess.run(["make", "backend-" + action], env={**env, **opts}, cwd=ROOT,
                             capture_output=True, text=True, timeout=15)
        self.assertEqual(before, {p: p.lstat().st_mtime_ns for p in self.root.rglob("*")})
        self.assertNotIn("PRIVATE", run.stdout + run.stderr)
        self.assertEqual(run.returncode == 0, not fail, run.stderr)
        if not fail:
            data = json.loads(run.stdout)
            self.assertEqual(data["assessment"], "review_required")
            return data

    def record(self, phase="load-stage", result="passed", version=VERSION, upload=10, start=START, **coords):
        self.files += 1
        names = ["artifact-validation", "preflight", "upload", "load-stage"]
        kind = "stage"
        if phase == "archive-metadata":
            names = ["source-export", "builder-preflight", "buildkit", "archive-metadata"]
            kind = "backend-build"
        elif phase not in names:
            kind, names = "manual-check", [phase]
        identity = dict(archive_sha256=DIGEST, archive_bytes=str(100 * 2**20), frontend_mode="external",
                        schema_contract="bridge", infra_sha=SHA, deployment_protocol="router-v3-staged")
        identity.update(coords)
        phases = []
        for name in names[:names.index(phase) + 1]:
            state = result if name == phase else "passed"
            phases.append(dict(name=name, started_at=start, finished_at=None if state == "running" else start,
                               duration_seconds=None if state == "running" else upload if name == "upload" else 1,
                               result=state, exit_code={"passed": 0, "failed": 1, "running": None}[state]))
        row = dict(format_version=1, kind=kind, release_id=version, source_sha=SHA, identity=identity,
                   phases=phases, started_at=start, finished_at=phases[-1]["finished_at"],
                   exit_code=phases[-1]["exit_code"], result=result)
        path = self.root / f"{version}.{kind}-{self.files}.json"
        path.write_text(json.dumps(row))
        return path

    def test_empty_history_index_and_invalid_options(self):
        self.assertEqual(self.run_tool("report")["index"], [])
        self.assertEqual(self.run_tool("stats")["metrics"], {})
        self.run_tool("stats", fail=True, LIMIT="0")
        self.run_tool("report", fail=True, REVIEW=str(self.meta))

    def test_retries_failures_and_partial_transfers_do_not_bias_percentiles(self):
        self.record("archive-metadata")
        self.record("preflight", "failed")
        self.record("preflight", "failed")
        self.record(upload=10)
        self.record(upload=999)
        self.record("upload", "running")
        other = VERSION.replace(".1-", ".2-")
        self.record(version=other, upload=400, start="2026-08-05T10:10:00Z")
        data = self.run_tool("stats")
        self.assertEqual(data["metrics"]["upload"], dict(n=2, median=205, p90=400))
        self.assertEqual(data["metrics"]["upload_MiB/s"]["median"], 5.125)
        self.assertEqual(data["metrics"]["build-to-stage"]["n"], 1)
        self.assertEqual(data["failures"], {"preflight": 2})
        self.assertEqual(data["failed_versions"], {"preflight": 1})
        self.assertEqual(data["running"], {"stage": 1})
        self.assertEqual(data["repeated_successes"], 1)
        self.assertEqual(data["uploads_over_300s"], [other])
        self.assertEqual(self.run_tool("stats", LIMIT="1")["metrics"]["upload"]["median"], 400)

    def test_record_integrity_and_identity_conflict(self):
        self.record("archive-metadata")
        self.record(archive_sha256="2" * 64)
        self.record().write_text("not JSON")
        self.record(upload=-1)
        (self.root / (VERSION + ".stage-link.json")).symlink_to(self.meta)
        data = self.run_tool("stats")
        self.assertEqual(data["skipped"], 3)
        self.assertEqual(data["conflicting_releases"], 1)
        self.assertEqual(data["metrics"], {})
        self.run_tool("report", fail=True, METADATA=str(self.meta))

    def test_local_doctor_checks_lock_archive_and_failed_preflight_without_log_output(self):
        (self.root / "kkai-newapi-manual-build.lock").mkdir()
        folder = self.root / (VERSION + ".evidence.ABC123")
        folder.mkdir()
        self.record("preflight", "failed", evidence_directory=folder.name)
        self.record("preflight", "failed")
        (folder / "preflight.stderr").write_text("ssh: connect to host PRIVATE timed out")
        self.meta.with_suffix(".tar").write_bytes(b"example")
        data = self.run_tool("doctor", METADATA=str(self.meta))
        self.assertEqual([f["receipt_check"] for f in data["findings"]], ["ssh", "no-evidence"])
        self.assertIn("后端构建锁已存在", data["local"]["problems"])
        self.assertIn("归档摘要与 metadata 一致", data["local"]["notes"])
        self.meta.with_suffix(".tar").write_bytes(b"wrong")
        data = self.run_tool("doctor", METADATA=str(self.meta))
        self.assertIn("归档缺失", str(data["local"]["problems"]))

    def test_linked_receipts_and_manual_evidence_remain_distinct(self):
        folder = self.root / (VERSION + ".evidence.ABC123")
        folder.mkdir()
        self.record("archive-metadata")
        self.record(target_slot="blue", evidence_directory=folder.name)
        self.record("canary-10", target_slot="blue", rollout_id="original")
        self.record("promote", target_slot="blue", rollout_id="original")
        (folder / "preflight.stdout").write_text("KKAI_PREFLIGHT_RESULT=ready\nKKAI_INFRA_SHA=" + SHA +
            "\nKKAI_DEPLOYMENT_PROTOCOL=router-v3-staged\nKKAI_SCHEMA_CONTRACT=bridge\nKKAI_FRONTEND_MODE=external\n")
        stage = folder / "stage.stdout"
        stage.write_text("KKAI_CANDIDATE_VERSION=" + VERSION + "\nKKAI_CANDIDATE_SLOT=blue\n"
                         "KKAI_CANDIDATE_STAGE_RESULT=staged\nKKAI_CANDIDATE_FRONTEND_MODE=external\nPRIVATE\n")
        review = self.root / "review.json"
        (self.root / "schema.txt").write_text("PRIVATE")
        index = dict(format_version=1, release_id=VERSION, source_sha=SHA, archive_sha256=DIGEST,
                     rollout_id="original", target_slot="blue",
                     evidence={"schema": dict(path="schema.txt", observed_at=START)})
        review.write_text(json.dumps(index))
        args = dict(METADATA=str(self.meta), REVIEW=str(review))
        data = self.run_tool("report", **args)
        self.assertEqual(len(data["records"]), 4)
        attempt, = [item for item in data["attempts"] if item["phase"] == "load-stage"]
        self.assertEqual(attempt["receipt_check"], "matched")
        self.assertEqual(attempt["files"]["stage.stdout"], hashlib.sha256(stage.read_bytes()).hexdigest())
        self.assertEqual(data["deployment"], "unknown")
        self.assertIn("canary-10", data["missing"])
        self.assertIn("schema", data["evidence"])
        stage.write_text(stage.read_text().replace("blue", "green"))
        changed = self.run_tool("report", **args)
        self.assertEqual([i["receipt_check"] for i in changed["attempts"] if "receipt_check" in i], ["invalid"])
        review.write_text(json.dumps({**index, "rollout_id": "other"}))
        self.run_tool("report", fail=True, **args)

    def test_no_escape_or_replay_after_lost_stage(self):
        self.record(result="running", evidence_directory="../PRIVATE")
        item = self.run_tool("report", METADATA=str(self.meta))["attempts"][0]
        self.assertEqual(item["receipt_check"], "invalid")
        self.assertIn("禁止自动重放", item["advice"])

    def test_preflight_hints_do_not_infer_success_or_print_raw_fields(self):
        folder = self.root / (VERSION + ".evidence.ABC123")
        folder.mkdir()
        self.record("preflight", "failed", evidence_directory=folder.name)
        output = folder / "preflight.stdout"
        output.write_text("KKAI_PREFLIGHT_RESULT=ready\nKKAI_INFRA_SHA=PRIVATE\n")
        for reason in ("contract", "invalid", "pin"):
            if reason == "invalid":
                output.write_text("KKAI_INFRA_SHA=PRIVATE\n" * 2)
            if reason == "pin":
                output.unlink()
                (folder / "preflight.stderr").write_text("installed infrastructure SHA PRIVATE does not match approved SHA")
            with self.subTest(reason=reason):
                result = self.run_tool("report", METADATA=str(self.meta))
                self.assertEqual(result["attempts"][0]["receipt_check"], reason)
                self.assertEqual(result["evidence_completeness"], "incomplete")


if __name__ == "__main__":
    unittest.main()
