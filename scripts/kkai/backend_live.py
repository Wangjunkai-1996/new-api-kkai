"""Explicit live backend adapter. Does not install controllers or run migrations."""

import ipaddress
import json
import os
from pathlib import Path
import re
import secrets
import shlex
import subprocess
import sys
import tempfile
import time

from frontend_release import HERE, ROOT, INFRA, checksum, require
from frontend_transport import OPTIONS, checkout as verify_checkout, command, controller_command
from release_review import contract, document, timestamp

CONTROL = "/usr/local/sbin/kkai-newapi-manual-deploy"
ROLLOUT = "/usr/local/sbin/kkai-newapi-rollout"


def checkout(pin, reuse):
    require(sys.platform == "darwin", "backend delivery requires the operator Mac")
    head = verify_checkout(ROOT, INFRA, pin, reuse=reuse)
    paths = ["Makefile", "scripts/production/newapi_error_window*.py", "scripts/production/newapi_status.py",
             "scripts/production/kkai-newapi-rollout", "scripts/production/kkai-newapi-staged-candidate"]
    require(not command(["git", "status", "--porcelain", "--", *paths], cwd=INFRA)[0],
            "infra release inputs have local changes")
    command(["git", "diff", "--quiet", pin["KKAI_INFRA_SHA"], "--", *paths[-2:]], cwd=INFRA)
    return head


def resume_status(metadata, coordinates):
    command([str(HERE / "release-resume-status.sh"), "--metadata", str(metadata), *coordinates],
            timeout=180, capture=False)
    if "--finalized" in coordinates:
        status = Production(contract(HERE / "manual-deployment-contract.env")).status()
        require(status["overall"] and status["health"] == "ok" and status["snapshot"] == "stable"
                and status["rollback"] == "ready" and status["version"] == metadata.stem
                and status["active_slot"] == coordinates[1], "finalized backend status differs")


# Use the installed format 2 validators. Output only release coordinates, never the manifest.
PAIR = b"""
import json, sys, time
from pathlib import Path
sys.path.insert(0, '/usr/local/libexec')
from kkai_frontend_pointers import target, TRANSACTION_FILE
from kkai_frontend_runtime import secure_existing
from kkai_frontend_tree import installed_artifact, verify
from kkai_frontend_backend import load, validate
from kkai_console_runtime import verify_delivery, verify_runtime
from kkai_frontend_retention_snapshot import require_no_prune
import os
root = Path('/srv/kkai/frontend')
trees = root / 'releases'
require_no_prune(root)
if os.path.lexists(root / TRANSACTION_FILE):
    raise ValueError('pending transaction')
current = target(root / 'current', trees, 'current', secure_existing)
previous = target(root / 'previous', trees, 'previous', secure_existing)
a = installed_artifact(trees / current)
if a.format_version != 2 or previous == current:
    raise ValueError('independent delivery required')
verify(a, trees / current)
verify_delivery()
serving = (root.parent / 'newapi-current/release-manifest.yml').resolve(strict=True)
manifest = root.parent / 'newapi-releases' / sys.argv[1] / 'release-manifest.yml'
for path in {serving, manifest}:
    validate(a, path, require_complete_pair=True)
    verify_runtime(path)
    if load(path)['frontend_mode'] != 'external':
        raise ValueError('external backend required')
data = load(manifest)
slot = data['active_slot']
image = data['images'][slot]
print(json.dumps(dict(server_time=time.time(), serving=str(serving), slot=slot, version=image['version'], source=image['source_revision'],
      profile=image['schema_contract'], image=image['image'], frontend=dict(release_id=current, previous=previous,
      format_version=a.format_version, manifest_sha256=a.manifest_sha256, api_contract=a.api_contract,
      required_capabilities=a.required_capabilities))))
"""


class Production:
    mode = "live"
    now = staticmethod(time.time)
    monotonic = staticmethod(time.monotonic)

    def __init__(self, pin):
        self.flags = ["--expected-infra-sha", pin["KKAI_INFRA_SHA"],
                      "--deployment-protocol", pin["KKAI_DEPLOYMENT_PROTOCOL"]]

    def ssh(self, *args, data=None):
        return command(["ssh", *OPTIONS, "sys1", shlex.join(["sudo", "-n", *args])],
                       timeout=180, data=data)[0]

    def status(self):
        raw, _ = command(["make", "-s", "newapi-status"], cwd=INFRA)
        fields = {}
        for line in raw.decode().splitlines():
            key, sep, value = line.partition(": ")
            if sep:
                require(key not in fields, "ambiguous newapi-status")
                fields[key] = value
        self.serving = fields["Release"] + "/release-manifest.yml"
        return dict(overall=fields["KKAI New API status"] == "HEALTHY", active_slot=fields["Active slot"],
                    version=fields["Version"], health=fields["Health"], snapshot=fields["Snapshot"],
                    rollback=fields["Rollback"], release=fields["Release"])

    def source_contract(self, head, profile):
        # Match the external Dockerfile tags and linker mode. Never resolve modules online.
        tags = {"bridge": "kkai_bridge,external_frontend", "feature": "external_frontend"}[profile]
        result = subprocess.run([
            "go", "run", "-mod=readonly", "-buildvcs=false", "-tags=" + tags,
            "-ldflags=-s -w -X github.com/QuantumNous/new-api/common.SchemaManagementMode=external",
            "./cmd/kkai-migrate", "--describe-contract", "--dialect", "postgres", "--json"],
            cwd=ROOT, env=dict(os.environ, GOENV="off", GOFLAGS="", GOTOOLCHAIN="local", GOWORK="off",
                               CGO_ENABLED="0", GOPROXY="off", GONOPROXY="none", GOVCS="*:off"),
            stdout=subprocess.PIPE, check=True, timeout=120)
        require(command(["git", "rev-parse", "HEAD"], cwd=ROOT)[0].strip().decode() == head
                and not command(["git", "status", "--porcelain", "--untracked-files=all"], cwd=ROOT)[0],
                "checkout changed during schema verification")
        return json.loads(result.stdout)

    def preflight(self, profile):
        raw = self.ssh(CONTROL, "preflight", *self.flags, "--schema-contract", profile,
                       "--frontend-mode", "external")
        self.expected_preflight = checksum(raw)
        return raw

    def frontend(self, version):
        sent = self.now()
        self.pair = json.loads(self.ssh("/usr/bin/python3", "-IB", "-", version, data=PAIR))
        self.clock_sample = (sent, self.pair["server_time"], self.now(), self.monotonic())
        require(self.pair["version"] == version and self.pair["serving"] == self.serving,
                "serving or candidate manifest changed")
        return self.pair["frontend"]

    def check_clock(self):
        sent, server, received, sampled = self.clock_sample
        require(sent - 2 <= server <= received + 2 and
                abs(self.now() - received - (self.monotonic() - sampled)) <= 2,
                "clock skew before rollout, inspect current state")

    def image(self, version, slot, head, profile):
        require((self.pair["version"], self.pair["slot"], self.pair["source"], self.pair["profile"])
                == (version, slot, head, profile), "candidate manifest differs from metadata")
        return self.pair["image"]

    def build(self, metadata, profile):
        command([str(HERE / "build-manual-release.sh"), "--version", metadata.stem,
                 "--builder", "kkai-mirror-builder", "--schema-contract", profile, "--frontend-mode", "external"],
                timeout=3600, capture=False)

    def stage(self, metadata, prior):
        # The deployer validates the archive, preserves private receipts and handles an uncertain stage once.
        result = subprocess.run([str(HERE / "deploy-manual-release.sh"), "--stage", str(metadata)],
                                env=dict(os.environ, KKAI_EXPECTED_PREFLIGHT_SHA256=self.expected_preflight),
                                stdout=subprocess.PIPE, timeout=3600)
        require(result.returncode == 0, "stage failed or uncertain, inspect the deployer's original evidence")
        record, = (p for p in metadata.parent.glob(metadata.stem + ".stage-*.json") if p.name not in prior)
        row = document(record)
        require(row["result"] == "passed" and row["release_id"] == metadata.stem and
                row["identity"]["archive_sha256"] == document(metadata)["archive_sha256"], "wrong stage record")
        phase, = [p for p in row["phases"] if p["name"] == "load-stage"]
        return result.stdout, timestamp(phase["started_at"]).timestamp()

    def candidate(self):
        return self.ssh(CONTROL, "candidate-status")

    def api(self, target):
        address, port = target.split(":")
        ip = ipaddress.IPv4Address(address)
        require(any(ip in ipaddress.ip_network(net) for net in ("172.16.0.0/12", "10.0.0.0/8", "192.168.0.0/16"))
                and port.isdecimal() and 0 < int(port) <= 65535,
                "invalid private candidate tunnel target")
        with tempfile.TemporaryDirectory(dir="/tmp", prefix="kkai-") as tmp:
            tunnel = ["ssh", *OPTIONS, "-S", tmp + "/socket"]
            command([*tunnel, "-o", "ExitOnForwardFailure=yes", "-M", "-fN", "-L",
                     "127.0.0.1:4322:" + target, "sys1"], capture=False)
            try:
                raw, _ = command(["curl", "-q", "--noproxy", "*", "--fail", "--silent", "--max-time", "15",
                                  "http://127.0.0.1:4322/api/status"])
                return json.loads(raw)
            finally:
                command([*tunnel, "-O", "exit", "sys1"])

    def rollout(self, action, state, level):
        args = []
        if action != "status":
            args = ["--rollout-id", state["rollout_id"], "--target-slot", state["target_slot"],
                    "--target-version", state["release_id"]]
            if action in ("start", "apply"):
                args.extend(["--percent", str(level), "--observation-seconds", "120"])
        return json.loads(self.ssh(ROLLOUT, action, *args, "--json"))

    def wait_until(self, deadline, minimum):
        time.sleep(max(0, deadline - self.now(), minimum - self.monotonic()))
        require(self.monotonic() >= minimum, "monotonic observation incomplete")

    def review(self, role):
        # An operator records attribution using approved evidence, never a blind yes/no.
        nonce = secrets.token_hex(4)
        print(f"执行代理复核 {role}。仅在证据排除本次回归后输入 {nonce} unrelated 脱敏依据，其他输入停止。", flush=True)
        prefix, decision, reason = input().strip().split(" ", 2)
        require(prefix == nonce and decision == "unrelated" and reason.strip() and len(reason) <= 500
                and reason.isprintable(), "unresolved attribution, follow the official failure procedure")
        return dict(decision=decision, reason=reason)

    def promote(self, directory):
        args = ["ssh", *OPTIONS, "sys1", shlex.join(["sudo", "-n", CONTROL, "promote", *self.flags])]
        try:
            return controller_command(args, directory / "promote", 3600)
        except RuntimeError:
            (directory / "candidate-after-error").write_bytes(self.candidate())
            raise

    def errors(self, windows):
        result = subprocess.run(["make", "-s", "newapi-error-window"], cwd=INFRA,
                                env=dict(os.environ, **{k.upper(): v for k, v in windows.items()}),
                                capture_output=True, timeout=180)
        require(result.returncode == 0, "approved error-window collection failed")
        print(result.stdout.decode(), flush=True)
        return result.stdout
