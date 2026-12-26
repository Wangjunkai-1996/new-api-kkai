"""Optional first-live timer around one explicit Make invocation. Never retries."""

from collections import Counter
from datetime import datetime, timezone
import json
import os
from pathlib import Path
import re
import subprocess
import sys
import tempfile
import time

sys.path.insert(0, str(Path(__file__).resolve().parent))
from release_common import ROOT, require
from release_review import BACKEND_EVIDENCE, LABEL, SHA, document, read_file

# Counts for one uninterrupted delivery. Optional artifact reuse omits only build.
BACKEND = dict(status=3, source_contract=1, preflight=1, frontend=3, stage=1, candidate=1,
               api=1, rollout=7, wait_until=5, review=4, promote=1, errors=1)
FRONTEND = {"status": 2, "frontend-inspect": 1, "frontend-observe": 4, "frontend-allocate": 1,
            "frontend-upload": 1, "frontend-prepare": 1, "frontend-activate": 1, "frontend-rollback": 1}


def measure(start, end, intervals, expected):
    require(type(start) is type(end) is int and 0 <= start < end, "invalid Make bounds")
    counts = Counter()
    required = []
    phases = []
    for name, left, right in intervals:
        require(name in expected and type(left) is int and type(right) is int
                and start <= left < right <= end, "unknown operation or invalid interval")
        counts[name] += 1
        # Keep local wrapper checks and intermediate pointer rechecks in overhead.
        deduct = name not in ("checkout", "frontend-inspect") and not (
            name == "frontend-observe" and counts[name] in (2, 3))
        if deduct:
            required.append((left, right))
        phases.append(dict(operation=name, start_ns=left - start, end_ns=right - start, deducted=deduct))
    total = end - start
    covered, cursor = 0, start
    for left, right in sorted(required):
        covered += max(0, right - max(cursor, left))
        cursor = max(cursor, right)
    overhead = total - covered
    gaps = sorted(key for key in expected if counts[key] != expected[key])
    return dict(total_ns=total, required_union_ns=covered, overhead_ns=overhead,
                budget="incomplete" if gaps else "under_2s" if overhead < 2_000_000_000 else "over_budget",
                count_mismatches=gaps, phases=phases)


def draft(base, backend, release, intervals, start, end, reuse):
    require(LABEL.fullmatch(release), "invalid release ID")
    directory = base / release
    require(not directory.is_symlink() and not directory.stat().st_mode & 0o077, "unsafe evidence directory")
    state = document(directory / "state.json")
    identity = state if backend else state["artifact"]
    require(state["mode"] == "live" and identity["release_id"] == release
            and SHA.fullmatch(identity["source_sha"]), "unbound receipt")
    expected = dict(BACKEND if backend else FRONTEND, checkout=1, build=int(not reuse))
    record = dict(assessment="review_required", release_id=release, source_sha=identity["source_sha"],
                  evidence="state.json", phase=state["phase"])
    if backend:
        require(state["phase"] == "closeout-required" and state["target_slot"] in ("blue", "green")
                and re.fullmatch("[0-9a-f]{32}", state["rollout_id"]), "incomplete backend identity")
        record.update(target_slot=state["target_slot"], rollout_id=state["rollout_id"])
    else:
        require(state["phase"] == "accepted" and state["resources"], "incomplete frontend acceptance")
        expected["frontend-get"] = len(state["resources"]) + 2
    record.update(measure(start, end, intervals, expected))
    needed = set(BACKEND_EVIDENCE) - {"rollback", "cleanup"} if backend else {"frontend-prepare", "frontend-activate"}
    record["missing_receipts"] = []
    for role in sorted(needed):
        try:
            name = state["evidence"][role]["path"]
            require(LABEL.fullmatch(name) and read_file(directory / name).strip(), "empty receipt")
        except (KeyError, TypeError, ValueError, OSError):
            record["missing_receipts"].append(role)
    if record["missing_receipts"]:
        record["budget"] = "incomplete"
    return directory / "timing-draft.json", record


def main():
    if sys.argv[1:] not in (["make", "frontend-release-live"], ["make", "backend-release-live"]):
        sys.exit("Expected exactly make frontend-release-live or make backend-release-live. Pass inputs via environment.")
    if Path.cwd() != ROOT:
        sys.exit("Run from the application root")
    backend = sys.argv[2] == "backend-release-live"
    base = ROOT / ".local-releases" / ("backend-delivery" if backend else "frontend/delivery")
    with tempfile.TemporaryFile() as stream:
        fd = stream.fileno()
        env = dict(os.environ, KKAI_RELEASE_TIMING_FD=str(fd))
        before = datetime.now(timezone.utc)
        start = time.monotonic_ns()
        result = subprocess.run(sys.argv[1:], cwd=ROOT, env=env, pass_fds=(fd,))
        end = time.monotonic_ns()
        after = datetime.now(timezone.utc)
        if result.returncode:
            return result.returncode
        try:
            stream.seek(0)
            release, intervals = json.load(stream)
            path, record = draft(base, backend, release, intervals, start, end, bool(env.get("METADATA")))
            record.update(started_at=before.isoformat(), finished_at=after.isoformat())
            with os.fdopen(os.open(path, os.O_WRONLY | os.O_CREAT | os.O_EXCL, 0o600), "w") as out:
                json.dump(record, out, indent=2)
            print(f"Timing draft {path}  {record['budget']}  overhead={record['overhead_ns']/1e9:.6f}s  review_required")
        except (OSError, ValueError, TypeError, KeyError, RecursionError):
            print("Timing incomplete. Preserve original evidence and never repeat delivery for timing.", file=sys.stderr)
    return 0


if __name__ == "__main__":
    sys.exit(main())
