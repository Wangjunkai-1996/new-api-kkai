"""Explicit live transport for the existing format 2 controller."""

import hashlib
import http.client
import json
import os
from pathlib import Path
import re
import shlex
import subprocess

from release_review import document, read_file, SHA
from kkai_frontend_artifact import VERSION_RE

CONTROL = "/usr/local/sbin/kkai-frontend-manual-deploy"
OPTIONS = ["-o", "BatchMode=yes", "-o", "ConnectTimeout=12", "-o", "IdentitiesOnly=yes",
           "-o", "ProxyCommand=none", "-o", "ProxyJump=none", "-o", "KexAlgorithms=curve25519-sha256",
           "-i", str(Path.home() / ".ssh/ovh_sys1")]
UPLOAD = re.compile(r"/tmp/kkai-frontend\.[A-Za-z0-9]{12}")
BACKEND = re.compile(r"/srv/kkai/newapi-releases/[a-zA-Z0-9][a-zA-Z0-9._-]*/release-manifest\.yml")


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


def checkout(root, infra, pin, *, reuse, original=None):
    def git(repo, *args):
        return command(["git", *args], cwd=repo)[0].strip()

    if (git(root, "branch", "--show-current") != b"production/kkrich" or
            git(root, "status", "--porcelain=v1", "--untracked-files=all") or
            git(infra, "rev-parse", "--show-toplevel").decode() != str(infra.resolve())):
        raise ValueError("invalid release checkout or dirty production/kkrich")
    for name in ("build-manual-release.sh", "deploy-manual-release.sh", "frontend-build-release.sh"):
        if not os.access(root / "scripts/kkai" / name, os.X_OK):
            raise ValueError("required manual release script missing")
    paths = ["Makefile", "scripts/production/newapi_status.py", "scripts/production/kkai-frontend-manual-deploy",
             "scripts/production/kkai_frontend_*.py", "scripts/production/kkai_console_*.py",
             "scripts/production/kkai-newapi-manual-deploy"]
    if git(infra, "status", "--porcelain", "--", *paths):
        raise ValueError("infra release helpers have local changes")
    git(infra, "diff", "--quiet", pin["KKAI_INFRA_SHA"], "--", *paths)
    head = original if original is not None else git(root, "rev-parse", "HEAD").decode()
    if not SHA.fullmatch(head):
        raise ValueError("invalid target commit")
    git(root, "cat-file", "-e", head + "^{commit}")
    # A fresh build already archives the exact commit.
    if reuse:
        command(["git", "archive", "--format=tar", "--output=" + os.devnull, head], cwd=root)
    return head


def build_once(root, output, head):
    for path in output.glob("*.json"):
        row = json.loads(read_file(path))
        if isinstance(row, dict) and row.get("artifact") == "new-api-frontend" and row.get("source_sha") == head:
            raise ValueError("existing release for this commit, specify its exact METADATA")
    if any(key.startswith("KKAI_FRONTEND_") for key in os.environ):
        raise ValueError("live build requires default frontend settings")
    # Bind to the known output path instead of parsing untrusted build logs.
    import time
    release = f"kkai-frontend-{time.strftime('%Y%m%d', time.gmtime())}.{int(time.time())}-{head[:9]}"
    command([str(root / "scripts/kkai/frontend-build-release.sh"), "--theme", "default",
             "--source-sha", head, "--release-id", release], cwd=root, timeout=1800, capture=False)
    return output / (release + ".json")


class Production:
    mode = "live"

    def __init__(self, infra, pin):
        self.infra = infra
        self.pin = pin
        self.health = None
        self.connection = http.client.HTTPSConnection("api.kkrich.ltd", timeout=15)

    def ssh(self, *args, data=None, receipt=None):
        argv = ["ssh", *OPTIONS, "sys1", shlex.join(args)]
        if receipt:
            raw, err = controller_command(argv, receipt, 180)
            return raw, bool(err)
        return command(argv, timeout=180, data=data)

    def status(self):
        raw, _ = command(["make", "-s", "newapi-status"], cwd=self.infra)
        fields = {}
        for line in raw.decode().splitlines():
            if ": " in line:
                key, value = line.split(": ", 1)
                if key in fields:
                    raise ValueError("ambiguous backend status")
                fields[key] = value
        if fields.get("KKAI New API status") != "HEALTHY" or not VERSION_RE.fullmatch(fields["Version"]):
            raise ValueError("unhealthy backend")
        self.health = (fields["Version"], fields["Active slot"], fields["Release"])

    def observe(self, a):
        observer = Path(__file__).with_name("frontend_observe.py")
        raw, _ = self.ssh("sudo", "-n", "python3", "-IB", "-", a.release_id,
                          data=observer.read_bytes())
        snapshot = json.loads(raw)
        backend = snapshot["backend"]
        if not BACKEND.fullmatch(backend["manifest"]) or self.health != (
                backend["version"], backend["slot"], str(Path(backend["manifest"]).parent)):
            raise ValueError("backend status and selected immutable manifest differ")
        if snapshot["pin"] != self.pin["KKAI_INFRA_SHA"]:
            raise ValueError("installed controller differs from application pin")
        if snapshot["controller"] != hashlib.sha256((self.infra / "scripts/production" /
                                                    Path(CONTROL).name).read_bytes()).hexdigest():
            raise ValueError("frontend controller installation mismatch")
        receipt = snapshot.pop("receipt")
        if receipt is not None:
            canonical = json.dumps(document(a.metadata_path), sort_keys=True).encode()
            if hashlib.sha256(canonical).hexdigest() != receipt:
                raise ValueError("prepared receipt belongs to a different artifact")
        snapshot["prepared"] = receipt is not None
        return snapshot

    def allocate(self):
        raw, _ = self.ssh("mktemp", "-d", "/tmp/kkai-frontend.XXXXXXXXXXXX")
        directory = raw.decode().strip()
        if not UPLOAD.fullmatch(directory):
            raise ValueError("unsafe temporary upload directory")
        return directory

    def upload(self, a, directory):
        if not UPLOAD.fullmatch(directory):
            raise ValueError("invalid upload destination")
        command(["scp", *OPTIONS, "--", str(a.archive_path), str(a.metadata_path),
                 "sys1:" + directory + "/"], timeout=600)

    def uploaded(self, a, directory):
        if not UPLOAD.fullmatch(directory):
            raise ValueError("invalid upload directory")
        paths = [directory + "/" + p.name for p in (a.metadata_path, a.archive_path)]
        # Partial SCP may leave either file absent. A failed SSH session remains unknown.
        raw, _ = self.ssh("sh", "-c",
                          'if test -f "$1" && test -f "$2"; then sha256sum -- "$1" "$2"; fi',
                          "check-upload", *paths)
        return raw.decode().splitlines() == [f"{digest}  {name}" for digest, name in zip(
            (hashlib.sha256(a.metadata_path.read_bytes()).hexdigest(), a.archive_sha256), paths)]

    def prepare(self, a, state, receipt):
        directory = state["upload"]
        if not UPLOAD.fullmatch(directory):
            raise ValueError("invalid upload directory")
        path = directory + "/" + a.metadata_path.name
        # Bind metadata before sudo. The controller checks its archive digest.
        raw, _ = self.ssh("sha256sum", "--", path)
        if raw.decode().strip() != state["artifact"]["metadata_sha256"] + "  " + path:
            raise ValueError("uploaded metadata changed")
        return self.ssh("sudo", "-n", CONTROL, "prepare", "--metadata", path,
                        "--backend-manifest", state["backend"]["manifest"], receipt=receipt)

    def activate(self, a, state, receipt):
        return self.ssh("sudo", "-n", CONTROL, "activate", "--release-id", a.release_id,
                        "--expected-current-release", state["expected_current"],
                        "--backend-manifest", state["backend"]["manifest"], receipt=receipt)

    def rollback(self):
        raw, _ = self.ssh("sudo", "-n", CONTROL, "rollback-plan", "--backend-manifest",
                          "/srv/kkai/newapi-rollback/release-manifest.yml")
        return json.loads(raw)

    def get(self, url):
        try:
            self.connection.request("GET", url, headers={"Accept-Encoding": "identity"})
            response = self.connection.getresponse()
            body = response.read(32 * 1024 * 1024 + 1)
        except http.client.HTTPException as exc:
            raise ValueError(f"invalid HTTP response: {url}") from exc
        if response.status != 200 or len(body) > 32 * 1024 * 1024:
            raise ValueError(f"public check failed ({response.status}): {url}")
        return body, {v.strip().lower() for v in response.getheader("Cache-Control", "").split(",")}
