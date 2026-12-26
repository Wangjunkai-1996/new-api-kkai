"""Shared manual delivery primitives. Importing this module performs no I/O."""

from contextlib import contextmanager
import hashlib
import json
import os
from pathlib import Path
import stat
import subprocess
import sys
import tempfile
import time

from release_review import SHA, read_file

HERE = Path(__file__).resolve().parent
ROOT = HERE.parents[1]
INFRA = ROOT.parent / "kkai-infra"
PRE_7C = "61dd699b9dd86eed62929ccf17e9b80770772a40"
ROLLOUT_7C = "31783e0c9ea250c177ad9ede181024f0758dd6ce"
OPTIONS = ["-o", "BatchMode=yes", "-o", "ConnectTimeout=12", "-o", "IdentitiesOnly=yes",
           "-o", "ProxyCommand=none", "-o", "ProxyJump=none", "-o", "KexAlgorithms=curve25519-sha256",
           "-i", str(Path.home() / ".ssh/ovh_sys1")]


# Only the first-live timer passes a private, anonymous file through Make.
_TIMING_FD = os.environ.pop("KKAI_RELEASE_TIMING_FD", None)
_intervals = []


def finish_timing(directory):
    if _TIMING_FD is None:
        return
    try:
        fd = int(_TIMING_FD)
        info = os.fstat(fd)
        if fd > 2 and stat.S_ISREG(info.st_mode) and info.st_nlink == 0:
            os.write(fd, json.dumps([directory.name, _intervals]).encode())
    except (ValueError, OverflowError, OSError):
        print("Timing unavailable; preserve the release outcome.", file=sys.stderr)


@contextmanager
def operation(name):
    """Emit monotonic bounds only. Never capture command arguments, evidence or bodies."""
    start = time.monotonic_ns()
    try:
        yield
    finally:
        end = time.monotonic_ns()
        if _TIMING_FD is not None:
            _intervals.append((name, start, end))
        print(f"RELEASE_INTERVAL={name} {start} {end}", file=sys.stderr, flush=True)


def require(condition, message):
    if not condition:
        raise ValueError(message)


def checksum(data):
    return hashlib.sha256(data).hexdigest()


def save(path, value):
    with tempfile.NamedTemporaryFile(mode="w", dir=path.parent, delete=False) as stream:
        json.dump(value, stream, ensure_ascii=False, indent=2)
        stream.flush()
        os.fsync(stream.fileno())
    os.replace(stream.name, path)


def offline_guard(event, args):
    if event.startswith(("socket.", "subprocess.", "os.exec", "os.spawn", "os.posix_spawn")) or event == "os.system":
        raise RuntimeError("offline mode forbids process and network access")


def command(argv, *, timeout=60, data=None, cwd=None, capture=True):
    # Never feed raw controller/SSH diagnostics or HTTP bodies to the report.
    try:
        result = subprocess.run(argv, cwd=cwd, input=data, capture_output=capture, timeout=timeout,
                                env=dict(os.environ, GIT_NO_LAZY_FETCH="1", GIT_ALLOW_PROTOCOL="",
                                         GIT_OPTIONAL_LOCKS="0", GIT_NO_REPLACE_OBJECTS="1"))
    except (subprocess.TimeoutExpired, OSError) as exc:
        raise RuntimeError(f"{argv[0]} unavailable or interrupted, check original state") from exc
    if result.returncode:
        raise RuntimeError(f"{argv[0]} failed ({result.returncode}), inspect the original attempt before retry")
    return result.stdout, bool(result.stderr)


def controller_command(argv, receipt, timeout):
    # Stream directly into exclusive files. Timeouts and non-zero returns keep partial output.
    out, err = receipt.with_suffix(".stdout"), receipt.with_suffix(".stderr")
    with out.open("xb") as stdout, err.open("xb") as stderr:
        os.fchmod(stdout.fileno(), 0o600)
        os.fchmod(stderr.fileno(), 0o600)
        try:
            subprocess.run(argv, stdout=stdout, stderr=stderr, timeout=timeout, check=True)
        except (subprocess.SubprocessError, OSError):
            raise RuntimeError(f"uncertain outcome, inspect private receipts at {receipt}.* before recovery") from None
    return read_file(out), read_file(err)


def git(repo, *args):
    return command(["git", *args], cwd=repo)[0].strip()


def controller_prerequisite(infra, sha, backend):
    """Return the one authorized upgrade or reject unexpected local drift."""
    pending = backend and sha == PRE_7C
    paths = ["Makefile", "scripts/production/newapi_status.py", "scripts/production/kkai-frontend-manual-deploy",
             "scripts/production/kkai_frontend_*.py", "scripts/production/kkai_console_*.py",
             "scripts/production/kkai-newapi-manual-deploy"]
    if backend:
        try:
            if pending:
                git(infra, "merge-base", "--is-ancestor", sha, ROLLOUT_7C)
            else:
                git(infra, "merge-base", "--is-ancestor", ROLLOUT_7C, sha)
        except RuntimeError as exc:
            raise ValueError("无法核实 7C 控制器版本，请检查绑定提交和本地历史") from exc
        paths.extend(["scripts/production/kkai-newapi-rollout", "scripts/production/kkai-newapi-staged-candidate"])
    # The read-only error-window tool can advance separately from the installed controller.
    readers = ["scripts/production/newapi_error_window*.py"] if backend else []
    scope = [] if pending else [*paths, *readers]
    if git(infra, "status", "--porcelain", "--untracked-files=all", "--", *scope):
        raise ValueError("基础设施仓库有影响发布的未提交改动")
    try:
        git(infra, "diff", "--quiet", ROLLOUT_7C if pending else sha, "--", *paths)
    except RuntimeError as exc:
        raise ValueError("本地控制器文件与所需提交不一致或无法核对") from exc
    if pending:
        return "后端首次发布前需按 AGENTS.md 核实并完成 7C 安装、自检和 SHA 绑定"


@operation("checkout")
def checkout(root, infra, pin, *, reuse, original=None, backend=False):
    if (git(root, "branch", "--show-current") != b"production/kkrich" or
            git(root, "status", "--porcelain=v1", "--untracked-files=all") or
            git(infra, "rev-parse", "--show-toplevel").decode() != str(infra.resolve())):
        raise ValueError("invalid release checkout or dirty production/kkrich")
    for name in ("build-manual-release.sh", "deploy-manual-release.sh", "frontend-build-release.sh"):
        if not os.access(root / "scripts/kkai" / name, os.X_OK):
            raise ValueError("required manual release script missing")
    if backend:
        require(sys.platform == "darwin", "backend delivery requires the operator Mac")
    pending = controller_prerequisite(infra, pin["KKAI_INFRA_SHA"], backend)
    require(not pending, pending)
    head = original if original is not None else git(root, "rev-parse", "HEAD").decode()
    if not SHA.fullmatch(head):
        raise ValueError("invalid target commit")
    git(root, "cat-file", "-e", head + "^{commit}")
    # A fresh build already archives the exact commit.
    if reuse:
        command(["git", "archive", "--format=tar", "--output=" + os.devnull, head], cwd=root)
    return head


@operation("status")
def backend_status(infra):
    raw, _ = command(["make", "-s", "newapi-status"], cwd=infra)
    fields = {}
    for line in raw.decode().splitlines():
        key, sep, value = line.partition(": ")
        if sep:
            require(key not in fields, "ambiguous newapi-status")
            fields[key] = value
    return dict(overall=fields["KKAI New API status"] == "HEALTHY", active_slot=fields["Active slot"],
                version=fields["Version"], health=fields["Health"], snapshot=fields["Snapshot"],
                rollback=fields["Rollback"], release=fields["Release"])
