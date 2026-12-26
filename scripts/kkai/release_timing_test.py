"""Only local fixtures. The Make boundary runs in a disposable standalone directory."""

import json
import os
from pathlib import Path
import shutil
import subprocess
import sys
import tempfile
import unittest

from release_timing import draft, measure
from release_review import BACKEND_EVIDENCE


class TimingTests(unittest.TestCase):
    def test_union_and_exact_budget_include_startup_and_local_checks(self):
        rows = [("checkout", 10, 50), ("stage", 90, 200), ("status", 60, 120), ("status", 70, 80)]
        counts = dict(checkout=1, stage=1, status=2)
        result = measure(0, 2_000_000_140, rows, counts)
        self.assertEqual(result["required_union_ns"], 140)
        self.assertEqual(result["overhead_ns"], 2_000_000_000)
        self.assertEqual(result["budget"], "over_budget")
        self.assertEqual(measure(0, 2_000_000_139, rows, counts)["budget"], "under_2s")
        self.assertEqual(measure(0, 300, rows[:-1], counts)["budget"], "incomplete")
        for row in [("unknown", 10, 20), ("stage", 120, 110), ("stage", 50, 301)]:
            with self.assertRaises(ValueError):
                measure(0, 300, [row], counts)

    def test_backend_reuse_requires_all_gates_and_bound_receipt(self):
        with tempfile.TemporaryDirectory() as temp:
            base = Path(temp)
            directory = base / "backend"
            directory.mkdir(mode=0o700)
            state = dict(mode="live", phase="closeout-required", release_id="backend", source_sha="1"*40,
                         rollout_id="2"*32, target_slot="blue", evidence={role: {"path": role} for role in BACKEND_EVIDENCE})
            for role in BACKEND_EVIDENCE:
                (directory / role).write_text("receipt")
            names = ["checkout", "source_contract", "status", "preflight", "frontend", "stage",
                     "candidate", "api", "frontend"] + ["rollout", "wait_until", "rollout", "review"] * 3
            names += ["rollout", "promote", "status", "wait_until", "status", "frontend", "wait_until", "errors", "review"]
            rows = [(name, i*10, i*10+5) for i, name in enumerate(names)]

            def report():
                (directory / "state.json").write_text(json.dumps(state))
                return draft(base, True, "backend", rows, 0, 500, True)[1]

            self.assertEqual(report()["budget"], "under_2s")
            (directory / "promote").unlink()
            self.assertEqual(report()["budget"], "incomplete")
            state["mode"] = "simulation"
            with self.assertRaises(ValueError):
                report()

    def test_isolated_make_timer_preserves_output_exit_and_private_evidence(self):
        with tempfile.TemporaryDirectory() as temp:
            root = Path(temp)
            scripts = root / "scripts/kkai"
            scripts.mkdir(parents=True)
            for name in ("release_common.py", "release_timing.py", "release_review.py"):
                shutil.copy(Path(__file__).with_name(name), scripts)
            (root / "Makefile").write_text("frontend-release-live:\n\t@python3 -B scripts/kkai/fixture.py\n")
            (scripts / "fixture.py").write_text("""
from release_common import operation, finish_timing, save
from pathlib import Path
import sys
with Path('runs').open('a') as out:
    out.write('1')
print('PRIVATE', file=sys.stderr)
print('RELEASE_INTERVAL=build 1 999999999', file=sys.stderr)
if input() == 'stop':
    sys.exit(9)
directory = Path('.local-releases/frontend/delivery/front')
directory.mkdir(mode=0o700, parents=True, exist_ok=True)
for name in ('checkout status build frontend-inspect frontend-observe frontend-allocate frontend-upload '
             'frontend-observe frontend-prepare frontend-observe frontend-activate status frontend-observe '
             'frontend-get frontend-get frontend-get frontend-rollback').split():
    with operation(name):
        pass
for role in ('prepare', 'activate'):
    (directory / role).write_text('PRIVATE')
save(directory / 'state.json', dict(mode='live', phase='accepted', workflow='PRIVATE', resources={'/':'digest'},
     artifact=dict(release_id='front', source_sha='1'*40), evidence={'frontend-prepare':{'path':'prepare'}, 'frontend-activate':{'path':'activate'}}))
finish_timing(directory)
""")

            def run(*args, reply="ok"):
                return subprocess.run([sys.executable, "-IB", scripts / "release_timing.py", *args],
                                      env=dict(PATH=os.environ["PATH"]), cwd=root, capture_output=True,
                                      text=True, input=reply+"\n", timeout=5)

            target = ("make", "frontend-release-live")
            path = root / ".local-releases/frontend/delivery/front/timing-draft.json"
            self.assertNotEqual(run(*target, "extra").returncode, 0)
            self.assertFalse((root / "runs").exists())
            self.assertNotEqual(run(*target, reply="stop").returncode, 0)
            self.assertFalse(path.exists())
            result = run(*target)
            self.assertEqual(result.returncode, 0, result.stderr)
            self.assertIn("PRIVATE", result.stderr)
            self.assertNotIn("PRIVATE", path.read_text())
            self.assertEqual(path.stat().st_mode & 0o777, 0o600)
            record = json.loads(path.read_text())
            self.assertEqual(record["assessment"], "review_required")
            self.assertEqual(record["count_mismatches"], [])
            self.assertEqual([p["deducted"] for p in record["phases"] if p["operation"] == "frontend-observe"],
                             [True, False, False, True])
            result = run(*target)
            self.assertEqual(result.returncode, 0)
            self.assertIn("Timing incomplete", result.stderr)
            self.assertEqual(json.loads(path.read_text()), record)
            self.assertEqual((root / "runs").read_text(), "111")


if __name__ == "__main__":
    unittest.main()
