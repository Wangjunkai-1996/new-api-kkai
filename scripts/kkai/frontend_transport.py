"""Explicit live transport for the existing format 2 controller."""

import hashlib
import http.client
import json
import os
from pathlib import Path
import re
import shlex

from release_review import document, read_file
from release_common import OPTIONS, backend_status, command, controller_command, operation
from kkai_frontend_artifact import VERSION_RE

CONTROL = "/usr/local/sbin/kkai-frontend-manual-deploy"
PUBLIC_HOST = "api.kkai.win"
UPLOAD = re.compile(r"/tmp/kkai-frontend\.[A-Za-z0-9]{12}")
BACKEND = re.compile(r"/srv/kkai/newapi-releases/[a-zA-Z0-9][a-zA-Z0-9._-]*/release-manifest\.yml")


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
    with operation("build"):
        command([str(root / "scripts/kkai/frontend-build-release.sh"), "--theme", "default",
                 "--source-sha", head, "--release-id", release], cwd=root, timeout=1800, capture=False)
    return output / (release + ".json")


class Production:
    mode = "live"

    def __init__(self, infra, pin):
        self.infra = infra
        self.pin = pin
        self.health = None
        self.connection = http.client.HTTPSConnection(PUBLIC_HOST, timeout=15)

    def ssh(self, *args, data=None, receipt=None):
        argv = ["ssh", *OPTIONS, "sys1", shlex.join(args)]
        if receipt:
            raw, err = controller_command(argv, receipt, 180)
            return raw, bool(err)
        return command(argv, timeout=180, data=data)

    def status(self):
        status = backend_status(self.infra)
        if not status["overall"] or not VERSION_RE.fullmatch(status["version"]):
            raise ValueError("unhealthy backend")
        self.health = (status["version"], status["active_slot"], status["release"])

    @operation("frontend-observe")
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

    @operation("frontend-allocate")
    def allocate(self):
        raw, _ = self.ssh("mktemp", "-d", "/tmp/kkai-frontend.XXXXXXXXXXXX")
        directory = raw.decode().strip()
        if not UPLOAD.fullmatch(directory):
            raise ValueError("unsafe temporary upload directory")
        return directory

    @operation("frontend-upload")
    def upload(self, a, directory):
        if not UPLOAD.fullmatch(directory):
            raise ValueError("invalid upload destination")
        command(["scp", *OPTIONS, "--", str(a.archive_path), str(a.metadata_path),
                 "sys1:" + directory + "/"], timeout=600)

    @operation("frontend-uploaded")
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

    @operation("frontend-prepare")
    def prepare(self, a, state, receipt):
        directory = state["upload"]
        if not UPLOAD.fullmatch(directory):
            raise ValueError("invalid upload directory")
        path = directory + "/" + a.metadata_path.name
        # Bind metadata before sudo. The controller checks its archive digest.
        check = 'set -eu; sum=$(sha256sum -- "$1"); [ "$sum" = "$2  $1" ]; shift 2; exec "$@"'
        return self.ssh("sh", "-c", check, "verify-upload", path, state["artifact"]["metadata_sha256"],
                        "sudo", "-n", CONTROL, "prepare", "--metadata", path,
                        "--backend-manifest", state["backend"]["manifest"], receipt=receipt)

    @operation("frontend-activate")
    def activate(self, a, state, receipt):
        return self.ssh("sudo", "-n", CONTROL, "activate", "--release-id", a.release_id,
                        "--expected-current-release", state["expected_current"],
                        "--backend-manifest", state["backend"]["manifest"], receipt=receipt)

    @operation("frontend-rollback")
    def rollback(self):
        raw, _ = self.ssh("sudo", "-n", CONTROL, "rollback-plan", "--backend-manifest",
                          "/srv/kkai/newapi-rollback/release-manifest.yml")
        return json.loads(raw)

    @operation("frontend-get")
    def get(self, url):
        if url in ("/", "/assets/kikai-home.html") or url.startswith("/frontend-releases/"):
            # Cloudflare can inject analytics into HTML for a client without a User-Agent.
            # Fetch the unmodified representation with curl and compare every byte.
            raw, _ = command(["curl", "-q", "--fail", "--silent", "--compressed", "--max-time", "45",
                              "--max-filesize", str(32 * 1024 * 1024), "--write-out",
                              r"\nKKAI_HEADERS=%{http_code} %{header_json}", f"https://{PUBLIC_HOST}{url}"])
            body, marker, headers = raw.rpartition(b"\nKKAI_HEADERS=")
            if not marker or not headers.startswith(b"200 ") or len(body) > 32 * 1024 * 1024:
                raise ValueError(f"public check failed: {url}")
            cache = json.loads(headers[4:]).get("cache-control", [])
            return body, {item.strip().lower() for line in cache for item in line.split(",")}
        try:
            self.connection.request("GET", url, headers={"Accept-Encoding": "identity"})
            response = self.connection.getresponse()
            body = response.read(32 * 1024 * 1024 + 1)
        except http.client.HTTPException as exc:
            raise ValueError(f"invalid HTTP response: {url}") from exc
        if response.status != 200 or len(body) > 32 * 1024 * 1024:
            raise ValueError(f"public check failed ({response.status}): {url}")
        return body, {v.strip().lower() for v in response.getheader("Cache-Control", "").split(",")}
