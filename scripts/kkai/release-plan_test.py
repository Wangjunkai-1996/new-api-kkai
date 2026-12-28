"""Local Git fixtures for scope, rollback impact and non-deploying preflight."""

import json
import os
from pathlib import Path
import subprocess
import sys
import tempfile
import unittest
from unittest.mock import patch

import release_common


TOOL = Path(__file__).resolve().with_name("release-plan.py")
WALLET = "web/default/src/features/kkai-wallet/index.tsx"
ACADEMY = "web/default/src/routes/academy-admin.tsx"


class ReleasePlanTests(unittest.TestCase):
    def setUp(self):
        temp = tempfile.TemporaryDirectory()
        self.addCleanup(temp.cleanup)
        self.root = Path(temp.name)
        self.app = self.root / "app"
        self.app.mkdir()
        self.bin = self.root / "bin"
        self.bin.mkdir()
        self.env = dict(os.environ, PATH=f"{self.bin}:{os.environ['PATH']}", TMPDIR=str(self.root),
                        HOME=str(self.root), GIT_CONFIG_NOSYSTEM="1", DOCKER_CONFIG=str(self.root / "docker"),
                        BUILDX_CONFIG=str(self.root / "buildx"), BUILDX_BUILDER="kkai-mirror-builder",
                        KKAI_FRONTEND_BUN_BIN="bun", KKAI_FRONTEND_LOCK_DIR=str(self.root / "frontend.lock"))
        for key in ("FRONTEND_BASE", "BACKEND_BASE", "FRONTEND_FORMAT", "ROLLBACK_TO", "PLAN_FORMAT"):
            self.env.pop(key, None)
        for name in ("ssh", "scp", "docker", "bun"):
            script = self.bin / name
            expected = 'if [ "$1" = --version ]; then echo 1.2.3; exit 0; fi\n' if name == "bun" else ""
            script.write_text('#!/bin/sh\n' + expected + 'touch "$HOME/unexpected-command"\nexit 90\n')
            script.chmod(0o755)
        self.git("init", "-q", "-b", "production/kkrich")
        self.write("scripts/kkai/manual-deployment-contract.env", "KKAI_INFRA_SHA=" + "1" * 40 +
                   "\nKKAI_DEPLOYMENT_PROTOCOL=router-v3-staged\n")
        self.write("docs/kkai/upstream-baseline.env", "KKAI_BUN_VERSION=1.2.3\n")
        self.write(WALLET, "original")
        self.write("router/api.go", "before")
        self.base = self.commit()

    def write(self, path, value):
        target = self.app / path
        target.parent.mkdir(parents=True, exist_ok=True)
        target.write_text(value)

    def git(self, *args):
        return subprocess.check_output(["git", *args], cwd=self.app, env=self.env, text=True).strip()

    def commit(self):
        self.git("add", ".")
        self.git("-c", "user.name=Test", "-c", "user.email=test@example.invalid", "commit", "-qm", "fixture")
        return self.git("rev-parse", "HEAD")

    def plan(self, **overrides):
        result = subprocess.run([sys.executable, "-B", TOOL, "--format", "json"], cwd=self.app,
                                env={**self.env, **overrides}, capture_output=True, text=True, timeout=10)
        self.assertFalse((self.root / "unexpected-command").exists())
        self.assertEqual(result.returncode, 0, result.stderr)
        data = json.loads(result.stdout)
        self.assertEqual(data["assessment"], "planning_only")
        return data

    def test_7c_pending_is_distinct_from_controller_drift_and_frontend(self):
        infra = self.root / "kkai-infra"
        infra.mkdir()
        self.git("-C", str(infra), "init", "-q")

        rollout = infra / "scripts/production/kkai-newapi-rollout"
        rollout.parent.mkdir(parents=True)

        def revision(value):
            rollout.write_text(value)
            self.git("-C", str(infra), "add", ".")
            self.git("-C", str(infra), "-c", "user.name=Test", "-c", "user.email=test@example.invalid",
                     "commit", "-qm", "fixture")
            return self.git("-C", str(infra), "rev-parse", "HEAD")

        old = revision("before")
        new = revision("after")
        with patch.object(release_common, "PRE_7C", old), patch.object(release_common, "ROLLOUT_7C", new):
            check = release_common.controller_prerequisite
            self.assertIn("7C", check(infra, old, True))
            self.assertIsNone(check(infra, new, True))
            self.assertIsNone(check(infra, old, False))
            revision("uninstalled")
            with self.assertRaisesRegex(ValueError, "不一致"):
                check(infra, new, True)
            with self.assertRaisesRegex(ValueError, "7C"):
                check(infra, "0" * 40, True)
            (infra / "Makefile").write_text("dirty")
            with self.assertRaisesRegex(ValueError, "未提交"):
                check(infra, old, True)

    def test_inherited_skydive_build_inputs_are_reported_without_private_paths(self):
        self.write("router/api.go", "new API")
        self.commit()
        def check(value):
            return self.plan(FRONTEND_BASE=self.base, BACKEND_BASE=self.base,
                             KKAI_SKYDIVE_BUILD_INPUTS=value)["preflight"]
        self.assertIn("不含 Skydive", str(check("")["notes"]))
        self.assertIn("KKAI_SKYDIVE_BUILD_INPUTS", str(check("relative")["problems"]))
        directory = self.root / "private-inputs"
        directory.mkdir()
        selected = check(str(directory))
        self.assertIn("lease-v1", str(selected["notes"]))
        self.assertNotIn(str(directory), str(selected))

    def test_independent_baselines_do_not_repeat_released_components(self):
        self.write("router/api.go", "new API")
        api = self.commit()
        self.write(WALLET, "redesign")
        head = self.commit()
        frontend = self.plan(FRONTEND_BASE=self.base, BACKEND_BASE=api, FRONTEND_FORMAT="2")
        self.assertEqual(frontend["scope"], "frontend")
        self.assertEqual(frontend["files"], {WALLET: "M"})
        self.assertIn("钱包", frontend["workflows"])
        self.assertFalse(any("Buildx" in p for p in frontend["preflight"]["problems"]))
        self.assertFalse(any("canary" in s for s in frontend["plan"]["steps"]))
        backend = self.plan(FRONTEND_BASE=head, BACKEND_BASE=self.base)
        self.assertEqual(backend["scope"], "backend")
        self.assertEqual(backend["files"], {"router/api.go": "M"})
        self.assertIsNone(backend["plan"]["schema_contract"])
        self.assertTrue(any("API" in f for f in backend["flags"]))
        combined = self.plan(FRONTEND_BASE=self.base, BACKEND_BASE=self.base)
        self.assertEqual(combined["scope"], "combined")
        self.assertIn("10/50/100", str(combined["plan"]["steps"]))
        self.assertEqual(self.plan(FRONTEND_BASE=head, BACKEND_BASE=head)["scope"], "none")

    def test_ui_rollback_calls_out_lost_academy_and_shared_navigation(self):
        self.write(ACADEMY, "editor")
        self.write("web/default/src/hooks/use-sidebar-data.ts", "menu")
        published = self.commit()
        self.write(WALLET, "revert visual style only")
        self.commit()
        data = self.plan(FRONTEND_BASE=published, BACKEND_BASE=self.base, ROLLBACK_TO=self.base)
        self.assertIn("AI 学院", str(data["retention_checklist"]))
        rollback = data["rollback_preview"]
        self.assertEqual(rollback["from"], published)
        self.assertIn(ACADEMY, rollback["deleted"])
        self.assertNotIn(WALLET, rollback["files"])
        self.assertIn("AI 学院", str(rollback["workflows"]))
        self.assertTrue(rollback["shared_ui"])

    def test_old_frontend_pin_and_academy_docs_are_not_runtime_changes(self):
        self.write("docs/kkai/ai-academy-redesign.md", "historical reference")
        self.write("scripts/kkai/manual-deployment-contract.env", "KKAI_INFRA_SHA=" + "2" * 40 +
                   "\nKKAI_DEPLOYMENT_PROTOCOL=router-v3-staged\n")
        self.write(WALLET, "new layout")
        head = self.commit()
        data = self.plan(FRONTEND_BASE=self.base, BACKEND_BASE=head)
        self.assertEqual(data["scope"], "frontend")
        self.assertEqual(data["workflows"], ["钱包"])
        self.assertIn("控制器 pin", str(data["flags"]))
        self.assertIn("AI 学院", str(data["retention_checklist"]))

    def test_initial_and_partial_previews_do_not_claim_production_scope(self):
        self.assertEqual(self.plan()["scope"], "unknown")
        self.write("docs/note.md", "docs")
        self.commit()
        self.write("local draft.tsx", "untracked private content")
        preview = self.plan(FRONTEND_BASE=self.base)
        self.assertEqual(preview["fallback_sides"], ["backend"])
        self.assertEqual(preview["scope"], "unknown")
        self.assertIsNone(preview["plan"])
        self.assertFalse(preview["preflight"]["clean"])
        self.assertNotIn("private content", str(preview))
        docs = self.plan(FRONTEND_BASE=self.base, BACKEND_BASE=self.base)
        self.assertEqual(docs["scope"], "documentation")
        self.assertFalse(any("Bun" in n for n in docs["preflight"]["notes"]))

    def test_schema_unknown_and_moves_are_not_frontend_only(self):
        (self.app / WALLET).rename(self.app / "router/new.go")
        self.commit()
        moved = self.plan(FRONTEND_BASE=self.base, BACKEND_BASE=self.base)
        self.assertEqual(moved["scope"], "combined")
        self.assertIn(WALLET, moved["deleted"])
        self.write("pkg/kkaimigrate/schema_academy.go", "ddl")
        self.write("unknown.input", "unknown")
        self.commit()
        data = self.plan(FRONTEND_BASE=self.base, BACKEND_BASE=self.base)
        self.assertEqual(data["scope"], "infrastructure")
        self.assertIn("schema", str(data["flags"]))
        self.assertIn("未分类", str(data["flags"]))

    def test_reports_locks_version_and_remote_builder_without_connecting(self):
        lock = self.root / "frontend.lock"
        lock.mkdir()
        (self.root / "kkai-newapi-manual-build.lock").mkdir()
        self.write("docs/kkai/upstream-baseline.env", "KKAI_BUN_VERSION=9.9.9\n")
        self.commit()
        builder = self.root / "buildx/instances/kkai-mirror-builder"
        builder.parent.mkdir(parents=True)
        builder.write_text(json.dumps({"Name": builder.name, "Driver": "docker-container",
                                       "Nodes": [{"Endpoint": "ssh://example.invalid"}]}))
        errors = str(self.plan()["preflight"]["problems"])
        for message in ("前端构建锁", "后端构建锁", "Bun", "Buildx 端点"):
            self.assertIn(message, errors)
        self.assertNotIn("example.invalid", errors)
        self.assertTrue(lock.exists())
        self.assertEqual(self.git("status", "--porcelain"), "")

    def test_missing_or_noncommit_baseline_never_falls_back(self):
        for sha in ("HEAD", "0" * 40, self.git("rev-parse", "HEAD^{tree}")):
            result = subprocess.run([sys.executable, "-B", TOOL, "--backend-base", sha],
                                    env=self.env, cwd=self.app, capture_output=True, timeout=10)
            self.assertNotEqual(result.returncode, 0)
            self.assertFalse(result.stdout)


if __name__ == "__main__":
    unittest.main()
