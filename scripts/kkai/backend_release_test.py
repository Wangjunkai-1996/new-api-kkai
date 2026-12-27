"""Offline backend controller fixtures, fake clock and command boundary tests."""

import argparse
import contextlib
import io
import json
import os
import subprocess
import sys
import tempfile
import time
import unittest
from pathlib import Path
from unittest.mock import patch

from backend_release import CONTRACT, ROOT, INFRA, contract, deliver, document, resume, save, utc
from backend_preview import Simulation
from backend_live import PAIR, Production, resume_status
from release_review import release_report

sys.path.insert(0, str(INFRA / "scripts/tests"))
from frontend_independent_fixture import IndependentReleaseFixture


class FrontendPairTest(IndependentReleaseFixture):
    def test_pair_probe_uses_installed_validators_without_moving_pointers(self):
        self.command("install", "-m", str(self.artifact("original")))
        self.command("install", "-m", str(self.artifact("current-ui")))
        current = self.root / "newapi-current"
        current.mkdir()
        (current / "release-manifest.yml").symlink_to(self.backend)
        version = "kkai-prod-20260916.1-111111111"
        release = self.root / "newapi-releases" / version
        release.mkdir(parents=True)
        (release / "release-manifest.yml").write_bytes(self.backend.read_bytes())
        before = (self.frontend / "selection.json").read_bytes()
        probe = PAIR.decode().replace("/srv/kkai/frontend", str(self.frontend))
        with patch.object(sys, "argv", ["-", version]), patch.object(sys, "path", sys.path.copy()), \
                contextlib.redirect_stdout(io.StringIO()) as output:
            exec(compile(probe, "<offline-pair-probe>", "exec"), {})
        data = json.loads(output.getvalue())
        self.assertEqual(data["frontend"]["release_id"], "current-ui")
        self.assertEqual(data["frontend"]["previous"], "original")
        self.assertEqual(data["version"], version)
        self.assertEqual((self.frontend / "selection.json").read_bytes(), before)


class BackendTests(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.root = Path(tmp.name)
        self.pin = contract(CONTRACT)
        self.enterContext(contextlib.redirect_stdout(io.StringIO()))
        self.reset()

    def reset(self):
        path = self.root / str(len(list(self.root.iterdir())))
        path.mkdir()
        self.ops = Simulation(path, self.pin)

    def run_release(self, reuse=False):
        op = self.ops
        return deliver(op, op.directory, op.metadata, op.head, op.proof, self.pin, "API", reuse)

    def state(self):
        return document(self.ops.directory / "state.json")

    def test_one_pass_full_timing_and_existing_report(self):
        state = self.run_release()
        self.assertEqual(self.ops.waited, 720)
        self.assertEqual(self.ops.calls, [
            "status", "build", "stage", "start-10", "status-10", "review-canary-10",
            "apply-50", "status-50", "review-canary-50", "apply-100", "status-100", "review-canary-100",
            "handoff-ready-100", "promote", "status", "status", "errors", "review-error-window"])
        self.assertEqual(state["phase"], "closeout-required")
        self.assertEqual(state["cleanup"], "pending")
        report = release_report(argparse.Namespace(metadata=self.ops.metadata, record=[],
                                                   review=self.ops.directory / "review.json"))
        self.assertEqual(report["missing"], ["rollback", "cleanup"])
        self.assertEqual(report["evidence"]["preflight"]["path"], report["evidence"]["stage"]["path"])
        self.assertEqual(report["evidence"]["promote"]["path"], "promote.stdout")
        self.assertEqual(report["issues"], ["cleanup disposition: unknown"])
        self.assertEqual(report["assessment"], "review_required")
        self.assertEqual((self.ops.directory / "state.json").stat().st_mode & 0o777, 0o600)
        with self.assertRaises(FileExistsError):
            self.run_release()
        self.assertEqual(self.ops.calls.count("promote"), 1)

    def test_unknown_schema_pin_digest_receipts_or_format_stop_before_build(self):
        for key, value in (("source_sha", "9"*40), ("infra_sha", "6"*40), ("live_version", 2),
                           ("expansion_receipts", {}), ("canonical_digest", "sha256:" + "1"*64),
                           ("schema_contract", ""), ("stage_verifies_image", False), ("frontend_format", 1),
                           ("observed_at", utc(self.ops.now()-301)), ("observed_at", utc(self.ops.now()+1))):
            with self.subTest(key=key):
                self.reset()
                self.ops.proof[key] = value
                with self.assertRaises(ValueError):
                    self.run_release()
                self.assertEqual(self.ops.calls, [])

    def test_schema_bound_to_profile_not_self_consistent_operator_input(self):
        self.ops.source["runtime_min_version"] = 21
        with self.assertRaisesRegex(ValueError, "differs from source"):
            self.run_release()
        self.assertFalse(self.ops.calls)
        self.reset()
        del self.ops.proof["source_contract"]
        self.run_release()
        self.assertEqual(document(self.ops.directory / "schema")["source_contract"], self.ops.source)

    def test_skew_stops_before_first_write_to_router(self):
        live = Production(self.pin)
        now = live.now()
        live.clock_sample = (now, now - 4, now, live.monotonic())
        with patch.object(self.ops, "check_clock", live.check_clock), self.assertRaisesRegex(ValueError, "skew"):
            self.run_release()
        self.assertNotIn("start-10", self.ops.calls)

    def test_preflight_and_incompatible_frontend_stop_before_build(self):
        for method, value in (("preflight", b"KKAI_PREFLIGHT_RESULT=ready\n"),
                              ("frontend", dict(self.ops.frontend(""), required_capabilities=["unsupported"]))):
            self.reset()
            with patch.object(self.ops, method, return_value=value), self.assertRaises((ValueError, RuntimeError)):
                self.run_release()
            self.assertNotIn("build", self.ops.calls)

    def test_reuse_exact_artifact_and_detect_tampering(self):
        self.ops.build(self.ops.metadata, "feature")
        with patch.object(self.ops, "build", side_effect=AssertionError("duplicate build")):
            self.run_release(reuse=True)
        self.reset()
        self.ops.build(self.ops.metadata, "feature")
        self.ops.metadata.with_suffix(".tar").write_bytes(b"changed")
        with self.assertRaisesRegex(ValueError, "digest"):
            self.run_release(reuse=True)
        self.assertNotIn("start-10", self.ops.calls)

    def test_only_proven_pre_upload_failure_allows_explicit_reuse(self):
        self.ops.mode = "live"
        with patch.object(self.ops, "stage", side_effect=TimeoutError), self.assertRaises(TimeoutError):
            self.run_release()
        with self.assertRaisesRegex(ValueError, "unknown stage"):
            self.run_release(reuse=True)
        m = document(self.ops.metadata)
        path = self.ops.metadata.with_suffix(".stage-attempt.json")
        when = utc(self.ops.now())
        failed = dict(started_at=when, finished_at=when, result="failed", exit_code=1)
        ok = dict(failed, result="passed", exit_code=0, duration_seconds=1)
        identity = dict(archive_sha256=m["archive_sha256"], schema_contract="feature", frontend_mode="external",
                        infra_sha=self.pin["KKAI_INFRA_SHA"], deployment_protocol=self.pin["KKAI_DEPLOYMENT_PROTOCOL"])
        row = dict(failed, format_version=1, kind="stage", identity=identity, release_id=m["version"],
                   source_sha=m["source_sha"], phases=[dict(ok, name="artifact-validation")])
        for name in ("upload", "preflight"):
            phases = row["phases"] + ([dict(ok, name="preflight")] if name == "upload" else [])
            save(path, dict(row, phases=phases + [dict(failed, name=name, duration_seconds=1)]))
            if name == "upload":
                with self.assertRaisesRegex(ValueError, "upload possible"):
                    self.run_release(reuse=True)
        self.assertEqual(self.run_release(reuse=True)["phase"], "closeout-required")
        self.assertEqual(self.ops.calls.count("build"), 1)
        self.assertTrue(list(path.parent.glob("delivery.prior-*/state.json")))

    def test_candidate_status_api_and_pointer_drift(self):
        for method, value in (("candidate", b"KKAI_CANDIDATE_STATUS=expired\n"),
                              ("api", {"success": True, "data": {"version": "wrong"}}),
                              ("image", "unknown")):
            self.reset()
            with patch.object(self.ops, method, return_value=value), self.assertRaises(ValueError):
                self.run_release()
            self.assertNotIn("start-10", self.ops.calls)
        self.reset()
        front = self.ops.frontend("")
        with patch.object(self.ops, "frontend", side_effect=[front, dict(front, previous="other")]), self.assertRaises(ValueError):
            self.run_release()
        self.assertNotIn("start-10", self.ops.calls)

    def test_canary_early_completion_drift_or_stale_rollout_cannot_advance(self):
        for key, value in (("target_version", "other"), ("rollout_id", "stale"), ("target_slot", "blue"),
                           ("router_identity", "a"*64), ("percent", 100), ("target_image_digest", "sha256:"+"b"*64),
                           ("observation_ends_at", utc(self.ops.now()+119)), ("healthy", False), ("drift", ["router"])):
            self.reset()
            original = self.ops.rollout

            def changed(action, state, level):
                response = original(action, state, level)
                if action == "status":
                    target = response if key in ("healthy", "drift") else response["state"]
                    target[key] = value
                return response

            with self.subTest(key=key), patch.object(self.ops, "rollout", changed), self.assertRaises(ValueError):
                self.run_release()
            self.assertNotIn("apply-50", self.ops.calls)
        self.reset()
        with patch.object(self.ops, "wait_until"), self.assertRaises(ValueError):
            self.run_release()

    def test_replacement_after_handoff_cannot_be_promoted(self):
        for key, value in (("target_version", "other"), ("rollout_id", "other"), ("target_slot", "blue")):
            self.reset()
            original = self.ops.rollout

            def replaced(action, state, level):
                reply = original(action, state, level)
                if action == "handoff-ready":
                    self.ops.snapshot[key] = value
                return reply

            with self.subTest(key=key), patch.object(self.ops, "rollout", replaced), \
                    self.assertRaisesRegex(ValueError, "promotion target changed"):
                self.run_release()
            self.assertFalse(self.ops.promoted)

    def test_unresolved_attribution_blocks_each_level(self):
        for stop in ("canary-10", "canary-50", "canary-100", "error-window"):
            self.reset()
            with patch.object(self.ops, "review", side_effect=lambda role: {
                    "decision": "inconclusive" if role == stop else "unrelated"}), self.assertRaises(ValueError):
                self.run_release()
            self.assertEqual(self.ops.promoted, stop == "error-window")
            self.assertFalse((self.ops.directory / "review.json").exists())

    def test_lost_reply_never_replays_writes(self):
        for name, phase in (("stage", "staging"), ("promote", "promoting")):
            self.reset()
            with patch.object(self.ops, name, side_effect=TimeoutError) as failed:
                with self.assertRaises(TimeoutError):
                    self.run_release()
                self.assertEqual(self.state()["phase"], phase)
                with self.assertRaises(FileExistsError):
                    self.run_release()
                failed.assert_called_once()

    def test_missing_finalize_warning_and_post_checks(self):
        with patch.object(self.ops, "promote", return_value=(b"KKAI_CANDIDATE_PROMOTE_RESULT=promoted\n", b"")), \
                self.assertRaises((ValueError, KeyError)):
            self.run_release()
        self.reset()
        original = self.ops.promote
        with patch.object(self.ops, "promote", side_effect=lambda path, state: (
                original(path, state)[0], b"New API image cleanup was incomplete")):
            self.assertEqual(self.run_release()["cleanup"], "warning")
        self.reset()
        original = self.ops.status

        def health():
            data = original()
            if self.ops.promoted:
                data["rollback"] = "runtime-unready"
            return data

        with patch.object(self.ops, "status", health), self.assertRaises(ValueError):
            self.run_release()
        self.assertEqual(self.state()["phase"], "promoted")
        self.assertNotIn("errors", self.ops.calls)

    def test_live_resume_binds_coordinates_and_metadata(self):
        state = self.run_release()
        with self.assertRaises((ValueError, FileNotFoundError)):
            resume(self.ops.metadata)
        directory = self.ops.metadata.parent / "backend-delivery" / self.ops.version
        directory.mkdir(parents=True)
        save(directory / "state.json", dict(state, mode="live", phase="observing-canary-50"))
        with patch("backend_live.resume_status") as reader:
            resume(self.ops.metadata, reader)
            reader.assert_called_once_with(self.ops.metadata, ["--slot", "green", "--rollout-id", state["rollout_id"]])
            self.ops.metadata.write_bytes(self.ops.metadata.read_bytes() + b" ")
            with self.assertRaises(ValueError):
                resume(self.ops.metadata, reader)
            self.assertEqual(reader.call_count, 1)

    def test_finalized_resume_requires_matching_receipt_before_remote_read(self):
        state = self.run_release()
        directory = self.ops.metadata.parent / "backend-delivery" / self.ops.version
        directory.mkdir(parents=True)
        save(directory / "state.json", dict(state, mode="live"))
        receipt = (self.ops.directory / "promote.stdout").read_bytes()
        with patch("backend_live.resume_status") as reader:
            (directory / "promote.stdout").write_bytes(receipt.replace(state["rollout_id"].encode(), b"wrong"))
            with self.assertRaises(ValueError):
                resume(self.ops.metadata, reader)
            reader.assert_not_called()
            (directory / "promote.stdout").write_bytes(receipt)
            resume(self.ops.metadata, reader)
            reader.assert_called_once_with(self.ops.metadata,
                ["--slot", "green", "--rollout-id", state["rollout_id"], "--finalized"])

    def test_finalized_status_requires_healthy_original_target(self):
        status = dict(overall=True, health="ok", snapshot="stable", rollback="ready",
                      version=self.ops.version, active_slot="green")
        coords = ["--slot", "green", "--rollout-id", "a" * 32, "--finalized"]
        with patch("backend_live.command") as read, patch("backend_live.backend_status", return_value=status):
            resume_status(self.ops.metadata, coords)
            read.assert_called_once()
            for key in ("version", "active_slot", "rollback"):
                with patch.dict(status, {key: "different"}), self.assertRaises(ValueError):
                    resume_status(self.ops.metadata, coords)

    def test_timing_records_intervals_without_arguments_on_failure(self):
        live = Production(self.pin)
        with patch("release_common.time.monotonic_ns", side_effect=[100, 500]), \
                contextlib.redirect_stderr(io.StringIO()) as err, self.assertRaises(ValueError):
            live.api("127.0.0.1:22")
        self.assertEqual(err.getvalue(), "RELEASE_INTERVAL=api 100 500\n")

    def test_delayed_status_and_log_protection_cannot_be_skipped(self):
        for deadline in (660, 720):
            self.reset()
            wait = self.ops.wait_until
            with self.subTest(seconds=deadline), patch.object(self.ops, "wait_until",
                    side_effect=lambda end, minimum: wait(end - 1 if end == 1785542400 + deadline else end, 0)), \
                    self.assertRaises(ValueError):
                self.run_release()
            self.assertNotIn("errors", self.ops.calls)

    def test_operator_review_has_no_default_or_reusable_approval(self):
        ops = Production(self.pin)
        with patch("backend_live.secrets.token_hex", return_value="1234"), \
                patch("builtins.input", side_effect=["old unrelated note", "1234 unrelated confirmed"]):
            with self.assertRaises(ValueError):
                ops.review("canary-10")
            self.assertEqual(ops.review("canary-50")["reason"], "confirmed")

    def test_candidate_probe_uses_managed_host_over_loopback(self):
        ops = Production(self.pin)
        with patch.object(ops, "ssh", return_value=b"api-origin.example.org\n") as read, \
                patch("backend_live.command", return_value=(b'{"success":true}', False)) as run:
            self.assertEqual(ops.api("172.18.0.2:3000"), {"success": True})
        read.assert_called_once_with("/usr/bin/python3", "-IB", "/opt/kkai-newapi-manual/bin/newapi_health.py",
                                     "kkai-newapi-candidate-router")
        start, probe, close = (call.args[0] for call in run.call_args_list)
        self.assertIn("127.0.0.1:4322:172.18.0.2:3000", start)
        self.assertEqual(probe[probe.index("--noproxy") + 1], "*")
        self.assertEqual(probe[probe.index("--header") + 1], "Host: api-origin.example.org")
        self.assertEqual(probe[-1], "http://127.0.0.1:4322/api/status")
        self.assertEqual(close[-3:], ["-O", "exit", "sys1"])

    def test_invalid_candidate_host_stops_before_tunnel(self):
        ops = Production(self.pin)
        for host in (b"", b"127.0.0.1", b"api..example.org", b"api.example.org:80", b"api.example.org\r\nX: bad\n"):
            with self.subTest(host=host), patch.object(ops, "ssh", return_value=host), \
                    patch("backend_live.command") as run:
                with self.assertRaisesRegex(ValueError, "Host"):
                    ops.api("172.18.0.2:3000")
                run.assert_not_called()

    def test_real_adapter_only_uses_official_commands_with_exact_id(self):
        ops = Production(self.pin)
        state = self.run_release()
        with patch("backend_live.command", return_value=(b"{}", False)) as run:
            ops.rollout("apply", state, 50)
            argv = run.call_args.args[0]
            self.assertEqual(argv[-2], "sys1")
            self.assertIn("ProxyCommand=none", argv)
            self.assertIn("kkai-newapi-rollout apply --rollout-id " + state["rollout_id"], argv[-1])
            self.assertIn("--target-version " + self.ops.version + " --percent 50 --observation-seconds 120", argv[-1])
            ops.build(self.ops.metadata, "feature")
            self.assertEqual(run.call_args.args[0][-4:], ["--schema-contract", "feature", "--frontend-mode", "external"])
            with self.assertRaises(ValueError):
                ops.api("127.0.0.1:22")
        with patch("backend_live.controller_command") as promote:
            ops.promote(self.ops.directory, state)
            promote.assert_called_once()
            self.assertEqual(promote.call_args.args[0][-1],
                "sudo -n /usr/local/sbin/kkai-newapi-manual-deploy promote --expected-infra-sha "
                + self.pin["KKAI_INFRA_SHA"] + " --deployment-protocol router-v3-staged --rollout-id "
                + state["rollout_id"] + " --target-slot green --target-version " + self.ops.version)

    def test_default_make_has_no_external_effects(self):
        for name in ("ssh", "scp", "curl", "docker", "git", "bun", "go"):
            tool = self.root / name
            tool.write_text('#!/bin/sh\ntouch "$TRIPPED"\nexit 90\n')
            tool.chmod(0o755)
        env = dict(os.environ, LIVE="1", PATH=str(self.root)+":"+os.environ["PATH"],
                   METADATA="", SCHEMA_EVIDENCE="", TRIPPED=str(self.root / "connected"))
        env.update(MAKEFLAGS="-- LIVE=1", GNUMAKEFLAGS="LIVE=1")
        for args, ok in ((["backend-release"], True), (["backend-resume"], False),
                         (["backend-release", "LIVE=1"], True), (["backend-release-live"], False)):
            result = subprocess.run(["make", *args], env=env, capture_output=True, cwd=ROOT, timeout=5)
            self.assertEqual(result.returncode == 0, ok, result.stderr)
            if ok:
                self.assertIn(b"SIMULATION=passed", result.stdout)
        self.assertFalse((self.root / "connected").exists())


def benchmark():
    started = time.perf_counter()
    result = subprocess.run(["make", "backend-release"], cwd=ROOT, timeout=10, check=True,
                            env=dict(os.environ, METADATA="", SCHEMA_EVIDENCE=""), capture_output=True)
    elapsed = time.perf_counter() - started
    if b"SIMULATION=passed VIRTUAL_WAIT_SECONDS=720" not in result.stdout:
        raise SystemExit("incomplete simulation")
    print(f"Offline Make wall time {elapsed:.3f}s (720s virtual wait)")
    if elapsed >= 2:
        raise SystemExit("offline budget exceeded")


if __name__ == "__main__" and sys.argv[1:] == ["--benchmark"]:
    benchmark()
elif __name__ == "__main__":
    unittest.main()
