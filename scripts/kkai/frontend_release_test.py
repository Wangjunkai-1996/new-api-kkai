"""Offline delivery tests. No actual remote executables or HTTP endpoints."""

import contextlib
import io
import json
import os
from pathlib import Path
import subprocess
import sys
import tempfile
import time
import unittest
from unittest.mock import patch

sys.dont_write_bytecode = True
from frontend_release import ArtifactError, INFRA, ROOT, checksum, deliver, document, inspect_archive
from frontend_preview import Simulation, fixture
from frontend_transport import Production, CONTROL, build_once
from release_common import controller_command, checkout
from frontend_observe import observe

sys.path.insert(0, str(INFRA / "scripts/tests"))
from frontend_independent_fixture import IndependentReleaseFixture, CONTROLLER


class ControllerTests(IndependentReleaseFixture):
    def test_real_controller_and_observer_use_the_same_selection(self):
        # The infra fixture redirects all controller paths and mocks Docker.
        self.command("install", "-m", str(self.artifact("first")))
        current = self.root / "newapi-current"
        current.mkdir()
        (current / "release-manifest.yml").symlink_to(self.backend)
        config = self.root / "config"
        config.write_text("KKAI_INFRA_SHA=" + "1" * 40 + "\n")
        paths = {"/srv/kkai/frontend": self.frontend, "/etc/kkai-newapi-manual/config": config,
                 CONTROL: INFRA / "scripts/production" / Path(CONTROL).name}
        metadata = self.artifact("second")
        a, expected = inspect_archive(metadata)
        remote = Simulation(a, expected)
        remote.backend["version"] = "kkai-prod-20260916.1-111111111"

        def run(*args):
            with contextlib.redirect_stdout(io.StringIO()) as output:
                self.assertEqual(CONTROLLER(list(args)), 0)
            return output.getvalue().encode(), False

        def snapshot(artifact):
            result = observe(artifact.release_id)
            proof = result.pop("receipt")
            result["prepared"] = proof is not None
            if proof:
                self.assertEqual(proof, checksum(json.dumps(document(metadata), sort_keys=True).encode()))
            return result

        def prepare(artifact, state, receipt):
            args = ("prepare", "--metadata", str(metadata), "--backend-manifest", str(self.backend))
            run(*args)
            self.assertEqual(observe("second")["current"], "first")
            return run(*args)

        remote.observe = snapshot
        remote.prepare = prepare
        remote.activate = lambda artifact, state, receipt: run("activate", "--release-id", artifact.release_id,
            "--expected-current-release", state["expected_current"], "--backend-manifest", str(self.backend))
        remote.rollback = lambda: json.loads(run("rollback-plan", "--backend-manifest", str(self.rollback_manifest))[0])
        with patch("frontend_observe.Path", side_effect=paths.__getitem__), contextlib.redirect_stdout(io.StringIO()):
            state = deliver("release", remote, a, expected, self.root, "offline")
        self.assertEqual(state["prepare"], "already-prepared")
        self.assertEqual((state["phase"], state["previous"]), ("accepted", "first"))


class DeliveryTests(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.root = Path(tmp.name)
        self.path = fixture(self.root)
        self.a, self.expected = inspect_archive(self.path)
        self.remote = Simulation(self.a, self.expected)
        self.enterContext(contextlib.redirect_stdout(io.StringIO()))

    def invoke(self, action="release"):
        return deliver(action, self.remote, self.a, self.expected, self.root, "Academy")

    def state(self):
        return document(self.root / "state.json")

    def test_complete_once_and_never_replay(self):
        result = self.invoke()
        self.assertEqual(result["phase"], "accepted")
        self.assertEqual(result["assessment"], "review_required")
        self.assertEqual(result["cleanup"], "pending")
        self.assertEqual(result["resources"], self.expected)
        self.assertEqual(result["previous"], "offline-previous")
        self.assertEqual(result["rollback"]["frontend_release"], self.a.release_id)
        self.assertEqual((self.root / "state.json").stat().st_mode & 0o777, 0o600)
        with self.assertRaisesRegex(ValueError, "existing attempt"):
            self.invoke()

    def test_invalid_archive_metadata_and_format(self):
        self.a.archive_path.write_bytes(b"corrupt")
        with self.assertRaises(ArtifactError):
            inspect_archive(self.path)
        self.path = fixture(self.root)
        for field, value in (("format_version", 1), ("manifest_sha256", "0" * 64),
                             ("archive", "../other.tar.gz"), ("api_contract", 22)):
            self.path.write_text(json.dumps({**document(self.path), field: value}))
            with self.subTest(field=field), self.assertRaises((ArtifactError, ValueError)):
                inspect_archive(self.path)
            fixture(self.root)

    def test_build_once_ignores_other_evidence_and_refuses_duplicate_commit(self):
        (self.root / "history.json").write_text("[]")
        with patch("frontend_transport.command") as run, patch.dict(os.environ, {}, clear=True):
            with self.assertRaisesRegex(ValueError, "exact METADATA"):
                build_once(ROOT, self.root, self.a.source_sha)
            run.assert_not_called()
            output = build_once(ROOT, self.root, "b" * 40)
            self.assertEqual(output.stem, run.call_args.args[0][-1])
            run.assert_called_once()

    def test_incompatible_before_upload(self):
        self.remote.backend["contract"]["capabilities"] = []
        with self.assertRaises(ArtifactError):
            self.invoke()
        self.assertFalse(self.remote.transferred)

    def test_partial_upload_and_lost_upload_reply(self):
        with patch.object(self.remote, "upload", side_effect=TimeoutError):
            with self.assertRaises(TimeoutError):
                self.invoke()
        self.assertEqual(self.state()["phase"], "uploading")
        self.assertEqual(self.invoke("resume")["phase"], "checked")
        self.remote.transferred = True
        self.assertEqual(self.invoke("resume")["phase"], "uploaded")
        with patch.object(self.remote, "upload", side_effect=AssertionError("duplicate transfer")):
            self.assertEqual(self.invoke("prepare")["phase"], "prepared")

    def test_prepare_disconnect_requires_exact_receipt(self):
        prepare = self.remote.prepare

        def disconnect(*args):
            prepare(*args)
            raise TimeoutError

        with patch.object(self.remote, "prepare", side_effect=disconnect) as calls:
            with self.assertRaises(TimeoutError):
                self.invoke()
            self.assertEqual(self.remote.current, "offline-previous")
            self.assertEqual(self.invoke("resume")["phase"], "prepared")
            self.assertEqual(calls.call_count, 1)
        self.assertEqual(self.invoke("activate")["phase"], "activated")

    def test_unbound_already_prepared_is_insufficient(self):
        with patch.object(self.remote, "prepare", return_value=(b"FRONTEND_PREPARE_RESULT=already-prepared\n", False)):
            with self.assertRaisesRegex(ValueError, "receipt"):
                self.invoke()
        self.assertEqual(self.remote.current, "offline-previous")

    def test_lost_activation_reply_recovers_without_second_switch(self):
        activate = self.remote.activate

        def disconnect(*args):
            activate(*args)
            raise TimeoutError

        with patch.object(self.remote, "activate", side_effect=disconnect) as calls:
            with self.assertRaises(TimeoutError):
                self.invoke()
            self.assertEqual(self.state()["phase"], "activating")
            self.remote.previous = "other"
            with self.assertRaisesRegex(ValueError, "drift"):
                self.invoke("resume")
            self.remote.previous = "offline-previous"
            self.assertEqual(self.invoke("resume")["activate"], "confirmed-by-selection")
            self.assertEqual(self.invoke("accept")["phase"], "accepted")
            self.assertEqual(calls.call_count, 1)

    def test_changes_between_prepare_and_activate_block_selection(self):
        self.invoke("prepare")
        self.remote.current = "another"
        with self.assertRaisesRegex(ValueError, "drift"):
            self.invoke("activate")
        self.remote.current = "offline-previous"
        self.remote.backend["version"] = "different"
        with self.assertRaisesRegex(ValueError, "backend identity"):
            self.invoke("activate")
        self.assertEqual(self.state()["expected_current"], "offline-previous")

    def test_malformed_or_false_success_never_completes(self):
        self.invoke("prepare")
        with patch.object(self.remote, "activate", return_value=(
                b"FRONTEND_ACTIVATE_RESULT=activated\nFRONTEND_RELEASE_ID=wrong\n", False)):
            with self.assertRaisesRegex(ValueError, "identity"):
                self.invoke("activate")
        self.assertEqual(self.state()["phase"], "activating")

    def test_cache_resource_api_and_rollback_failures_preserve_activation(self):
        self.invoke("prepare")
        self.invoke("activate")
        get = self.remote.get
        for url, body, cache in (("/", b"wrong index", {"no-store"}),
                                 ("/assets/kikai-home.html", b"offline", {"public"}),
                                 ("/api/status", b'{"success":false}', set()),
                                 ("/console-runtime.json", b"{}", {"no-store"}),
                                 (next(u for u in self.expected if u.endswith(".js")), b"stale", {"immutable"})):
            with self.subTest(url=url), patch.object(self.remote, "get",
                    side_effect=lambda path: (body, cache) if path == url else get(path)):
                with self.assertRaises((ArtifactError, ValueError)):
                    self.invoke("accept")
                self.assertEqual(self.state()["phase"], "accepting")
                self.assertEqual(self.remote.current, self.a.release_id)
        with patch.object(self.remote, "rollback", return_value={"order": "backend-only", "frontend_release": "old"}):
            with self.assertRaisesRegex(ValueError, "rollback"):
                self.invoke("accept")

    def test_cleanup_warning_is_not_an_activation_failure(self):
        activate = self.remote.activate
        with patch.object(self.remote, "activate", side_effect=lambda *args: (activate(*args)[0], True)):
            state = self.invoke()
        self.assertEqual((state["phase"], state["cleanup"]), ("accepted", "warning"))

    def test_default_make_never_uses_live_environment_or_network(self):
        env = dict(os.environ, LIVE="1", METADATA=str(self.path))
        env.pop("BACKEND_MANIFEST", None)
        env.update(MAKEFLAGS="-- LIVE=1", GNUMAKEFLAGS="LIVE=1")
        for name in ("ssh", "scp", "curl", "bun", "docker"):
            path = self.root / name
            path.write_text('#!/bin/sh\ntouch "$TRIPPED"\nexit 1\n')
            path.chmod(0o755)
        env.update(PATH=str(self.root) + ":" + os.environ["PATH"], TRIPPED=str(self.root / "called"))
        for action in ("frontend-release", "frontend-preview", "frontend-verify", "frontend-activate"):
            result = subprocess.run(["make", action], cwd=ROOT, env=env, capture_output=True, timeout=10)
            self.assertEqual(result.returncode == 0, action != "frontend-activate", result.stderr)
            if action in ("frontend-release", "frontend-preview"):
                self.assertIn(b'"mode": "simulation"', result.stdout)
        self.assertFalse((self.root / "called").exists())

    def test_failed_controller_preserves_private_output_without_replay(self):
        base = self.root / "activate-1"
        argv = [sys.executable, "-IBc", "import sys;print('partial');sys.exit('private error')"]
        with self.assertRaisesRegex(RuntimeError, "uncertain") as failed:
            controller_command(argv, base, 5)
        self.assertNotIn("private error", str(failed.exception))
        for ext, value in ((".stdout", b"partial"), (".stderr", b"private error")):
            receipt = base.with_suffix(ext)
            self.assertEqual(receipt.stat().st_mode & 0o777, 0o600)
            self.assertEqual(receipt.read_bytes().strip(), value)
        with self.assertRaises(FileExistsError):
            controller_command(argv, base, 5)

    def test_read_only_checkout_uses_original_commit_while_writes_use_head(self):
        def git(argv, **kwargs):
            replies = {"branch": b"production/kkrich", "--show-toplevel": str(INFRA).encode(),
                       "HEAD": b"b" * 40}
            return replies.get(argv[-1], replies.get(argv[1], b"")), False

        with patch("release_common.command", side_effect=git) as run:
            pin = {"KKAI_INFRA_SHA": "1" * 40}
            self.assertEqual(checkout(ROOT, INFRA, pin, reuse=True, original=self.a.source_sha), self.a.source_sha)
            self.assertEqual(run.call_args.args[0][-1], self.a.source_sha)
            self.assertEqual(checkout(ROOT, INFRA, pin, reuse=True), "b" * 40)

    def test_public_assets_preserve_bytes_and_all_cache_headers(self):
        live = Production(INFRA, {})
        body = b"<html>original</html>\n"
        headers = b'{"cache-control":["no-cache","No-Store, must-revalidate"]}'
        with patch("frontend_transport.command", return_value=(body + b"\nKKAI_HEADERS=200 " + headers, False)) as run:
            for url in ("/", "/assets/kikai-home.html", "/frontend-releases/example/default/static/app.js",
                        "/frontend-releases/example/default/static/app.css"):
                self.assertEqual(live.get(url), (body, {"no-cache", "no-store", "must-revalidate"}))
                self.assertEqual(run.call_args.args[0][-1], "https://api.kkai.win" + url)
        with patch("frontend_transport.command", return_value=(body + b"\nKKAI_HEADERS=302 " + headers, False)):
            with self.assertRaisesRegex(ValueError, "public check failed"):
                live.get("/")

    def test_runtime_and_status_use_public_host(self):
        with patch("frontend_transport.http.client.HTTPSConnection") as connect:
            live = Production(INFRA, {})
            connect.assert_called_once_with("api.kkai.win", timeout=15)
            connection = connect.return_value
            response = connection.getresponse.return_value
            response.status = 200
            response.read.return_value = b"{}"
            response.getheader.return_value = "no-store"
            for url in ("/console-runtime.json", "/api/status"):
                self.assertEqual(live.get(url), (b"{}", {"no-store"}))
                connection.request.assert_called_with("GET", url, headers={"Accept-Encoding": "identity"})

    def test_prepare_checks_metadata_before_controller_in_one_session(self):
        live = Production(INFRA, {})
        state = dict(upload="/tmp/kkai-frontend.123456789012", backend={"manifest": "example"},
                     artifact={"metadata_sha256": checksum(self.path.read_bytes())})
        with patch.object(live, "ssh") as ssh:
            live.prepare(self.a, state, self.root / "prepare-1")
            ssh.assert_called_once()
        # Exercise the actual remote shell guard with local data and a harmless command.
        argv = list(ssh.call_args.args)
        self.assertEqual(argv[6:10], ["sudo", "-n", CONTROL, "prepare"])
        argv[4] = str(self.path)
        argv[6:] = ["printf", "invoked"]
        for valid in (True, False):
            result = subprocess.run(argv, capture_output=True, timeout=5)
            self.assertEqual(result.returncode == 0, valid)
            self.assertEqual(result.stdout, b"invoked" if valid else b"")
            self.path.write_bytes(b"changed")

    def test_ssh_adapter_uses_original_coordinates_and_controller(self):
        live = Production(INFRA, {"KKAI_INFRA_SHA": "1" * 40})
        manifest = "/srv/kkai/newapi-releases/example/release-manifest.yml"
        with patch("frontend_transport.controller_command", return_value=(b"ok", b"")) as run:
            live.activate(self.a, {"backend": {"manifest": manifest}, "expected_current": "previous-exact"}, self.root / "activate")
            command = run.call_args.args[0]
            self.assertEqual(command[-2], "sys1")
            self.assertIn("ProxyCommand=none", command)
            self.assertEqual(command[-1], f"sudo -n {CONTROL} activate --release-id {self.a.release_id} "
                             f"--expected-current-release previous-exact --backend-manifest {manifest}")

    def test_remote_receipt_and_controller_are_bound_to_exact_inputs(self):
        live = Production(INFRA, {"KKAI_INFRA_SHA": "1" * 40})
        version = "kkai-prod-20261001.1-123456789"
        release = "/srv/kkai/newapi-releases/" + version
        status = f"KKAI New API status: HEALTHY\nVersion: {version}\nActive slot: green\nRelease: {release}\nHealth: ok\nSnapshot: stable\nRollback: ready\n"
        with patch("release_common.command", return_value=(status.encode(), False)):
            live.status()
        snapshot = dict(backend=dict(version=version, slot="green", manifest=release + "/release-manifest.yml"),
                        controller=checksum((INFRA / "scripts/production/kkai-frontend-manual-deploy").read_bytes()),
                        receipt=checksum(json.dumps(document(self.path), sort_keys=True).encode()), pin="1" * 40)
        with patch.object(live, "ssh", return_value=(json.dumps(snapshot).encode(), False)):
            self.assertTrue(live.observe(self.a)["prepared"])
        for key in ("receipt", "pin", "controller"):
            with self.subTest(key=key), patch.object(live, "ssh", return_value=(
                    json.dumps({**snapshot, key: "0" * 64}).encode(), False)):
                with self.assertRaises(ValueError):
                    live.observe(self.a)


def benchmark():
    """Time the complete Make process, excluding synthetic input creation."""
    with tempfile.TemporaryDirectory() as tmp:
        path = fixture(Path(tmp), (os.urandom(37000) for _ in range(2018)))
        print("2026 manifest entries, archive bytes:", path.with_suffix(".tar.gz").stat().st_size)
        started = time.perf_counter()
        result = subprocess.run(["make", "frontend-preview", "METADATA=" + str(path)], cwd=ROOT,
                                capture_output=True, check=True, timeout=30)
        elapsed = time.perf_counter() - started
        if b'"mode": "simulation"' not in result.stdout or b"FRONTEND_PHASE=accepted" not in result.stdout:
            raise SystemExit("incomplete simulation")
        print(f"Offline preview wall time: {elapsed:.3f}s")
        if elapsed >= 2:
            raise SystemExit("offline target missed")


if __name__ == "__main__" and sys.argv[1:] == ["--benchmark"]:
    benchmark()
elif __name__ == "__main__":
    unittest.main()
