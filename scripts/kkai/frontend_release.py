"""Format 2 frontend delivery. Only explicit live commands load the SSH transport."""

import argparse
import datetime as dt
import fcntl
import hashlib
from html.parser import HTMLParser
import json
import os
from pathlib import Path
import re
import sys
import tarfile
import tempfile
import time

HERE = Path(__file__).resolve().parent
ROOT = HERE.parents[1]
INFRA = ROOT.parent / "kkai-infra"
LIB = INFRA / "scripts/production"
if not (LIB / "kkai_frontend_artifact.py").is_file():
    sys.exit("frontend-release requires the sibling ../kkai-infra checkout")
sys.path[:0] = [str(HERE), str(LIB)]
from release_review import contract, document, protocol_fields, release_report
from kkai_console_contract import require_compatible
from kkai_frontend_archive import extract
from kkai_frontend_artifact import ArtifactError, RELEASE_ID_RE, read_metadata, validate_metadata
from kkai_frontend_tree import verify, _manifest_entries


def require(condition, message):
    if not condition:
        raise ValueError(message)


def checksum(data):
    return hashlib.sha256(data).hexdigest()


class Entry(HTMLParser):
    def __init__(self):
        super().__init__()
        self.assets = set()

    def handle_starttag(self, tag, attrs):
        fields = dict(attrs)
        if tag == "script" and "src" in fields:
            self.assets.add(fields["src"])
        if tag == "link" and fields.get("rel") in ("stylesheet", "modulepreload"):
            self.assets.add(fields["href"])


def inspect_archive(metadata, live=False, *, historical=False):
    a = validate_metadata(metadata)
    require(a.format_version == 2 and metadata.name == a.release_id + ".json",
            "only exact format 2 frontend metadata is supported")
    with tempfile.TemporaryDirectory() as tmp:
        tree = Path(tmp) / a.release_id
        extract(a, tree)
        verify(a, tree)
        manifest = _manifest_entries(tree / "manifest.sha256")
        if live:
            def source(path):
                if historical:
                    from frontend_transport import command
                    return command(["git", "show", a.source_sha + ":" + path], cwd=ROOT)[0]
                return (ROOT / path).read_bytes()

            build = document(tree / "frontend.json")["build"]
            baseline = source("docs/kkai/upstream-baseline.env").decode()
            bun, = re.findall(r"^KKAI_BUN_VERSION=(\S+)$", baseline, re.M)
            api = json.loads(source("web/default/console-contract.json"))
            require(build["install"] == "frozen" and build["package_manager"] == "bun"
                    and build["bun_version"] == bun and build["lockfile"] == "web/bun.lock"
                    and build["lockfile_sha256"] == checksum(source("web/bun.lock")),
                    "unexpected frontend build provenance")
            require(a.api_contract == api["api_contract"] and
                    sorted(a.required_capabilities) == sorted(api["required_capabilities"]),
                    "frontend contract differs from source")
        entry = Entry()
        entry.feed((tree / "default/index.html").read_text(encoding="utf-8"))
        prefix = f"/frontend-releases/{a.release_id}/"
        expected = {"/": manifest["default/index.html"]}
        for url in sorted(entry.assets):
            require(url.startswith(prefix) and re.fullmatch(r"default/(static|assets)/[a-zA-Z0-9_./@+-]+\.(js|css)",
                                                            url[len(prefix):]), "unversioned frontend resource")
            expected[url] = manifest[url[len(prefix):]]
        require(any(url.endswith(".js") for url in expected), "missing versioned JavaScript")
        if "default/assets/kikai-home.html" in manifest:
            expected["/assets/kikai-home.html"] = manifest["default/assets/kikai-home.html"]
    return a, expected


def identity(a):
    return dict(release_id=a.release_id, source_sha=a.source_sha, archive_sha256=a.archive_sha256,
                manifest_sha256=a.manifest_sha256, metadata_sha256=checksum(a.metadata_path.read_bytes()))


def save(path, value):
    with tempfile.NamedTemporaryFile(mode="w", dir=path.parent, delete=False) as stream:
        json.dump(value, stream, ensure_ascii=False, indent=2)
        stream.flush()
        os.fsync(stream.fileno())
    os.replace(stream.name, path)


def accept(remote, a, expected, backend):
    # Only compare hashes and selected API fields. Never persist HTTP bodies.
    checked = {}
    for url, digest in expected.items():
        body, cache = remote.get(url)
        require(checksum(body) == digest, f"public resource mismatch: {url}")
        if url in ("/", "/assets/kikai-home.html"):
            require("no-store" in cache, f"missing no-store: {url}")
        else:
            require("immutable" in cache and "no-store" not in cache, f"unexpected asset caching: {url}")
        checked[url] = digest
    runtime, cache = remote.get("/console-runtime.json")
    require("no-store" in cache, "console runtime is cacheable")
    require_compatible(a.api_contract, a.required_capabilities, json.loads(runtime))
    status = json.loads(remote.get("/api/status")[0])
    require(status["success"] is True and status["data"]["version"] == backend["version"],
            "public backend version mismatch")
    require_compatible(a.api_contract, a.required_capabilities, status["data"]["console_contract"])
    return checked


def deliver(action, remote, a, expected, directory, workflow):
    path = directory / "state.json"
    if path.exists():
        state = document(path)
        require(state["artifact"] == identity(a) and state["mode"] == remote.mode,
                "release identity or mode differs from original attempt")
        require(action != "release", "existing attempt: use resume and its original metadata")
    else:
        require(action in ("release", "prepare"), "no original attempt for this artifact")
        state = dict(artifact=identity(a), mode=remote.mode, phase="new", history=[],
                     workflow=workflow, business_testing="user-owned", cleanup="pending",
                     error_aggregates="unavailable", assessment="review_required")

    started = time.monotonic()

    def record(phase):
        state["phase"] = phase
        state["history"].append({"phase": phase, "utc": dt.datetime.now(dt.timezone.utc).isoformat(),
                                 "action": action, "elapsed_seconds": round(time.monotonic() - started, 4)})
        save(path, state)
        print("FRONTEND_PHASE=" + phase, flush=True)

    def observe():
        snapshot = remote.observe(a)
        require_compatible(a.api_contract, a.required_capabilities, snapshot["backend"]["contract"])
        current = snapshot["current"]
        require(RELEASE_ID_RE.fullmatch(current), "invalid current pointer")
        if "backend" not in state:
            require(current != a.release_id, "target already selected without original attempt")
            state.update(backend=snapshot["backend"], expected_current=current)
            record("checked")
        require(state["backend"] == snapshot["backend"], "backend identity changed")
        require(current == state["expected_current"] or (
            current == a.release_id and snapshot["previous"] == state["expected_current"]
            and snapshot["selected"] and snapshot["prepared"]), "frontend selection drift")
        return snapshot

    def control(phase, operation, accepted):
        # Checkpoint the attempt before SSH so even a lost reply has a private location.
        name = f"{phase}-{len(state['history'])}"
        state.setdefault("receipts", {})[phase] = name + ".stdout"
        record("preparing" if phase == "prepare" else "activating")
        output, warning = operation(a, state, directory / name)
        fields = protocol_fields(output)
        value = fields.get("FRONTEND_" + phase.upper() + "_RESULT")
        require(value in accepted, f"invalid {phase} result")
        if value != "already-prepared":
            require(fields.get("FRONTEND_RELEASE_ID") == a.release_id, f"wrong {phase} identity")
        else:
            require(fields.get("FRONTEND_RELEASE_ID", a.release_id) == a.release_id, "wrong prepared identity")
        state[phase] = value
        if warning:
            state["cleanup"] = "warning"

    if not getattr(remote, "health", None):
        remote.status()
    snapshot = observe()
    active = snapshot["current"] == a.release_id
    if action == "resume":
        # Inspect once, never replay a write after a lost reply.
        if active:
            require(state["phase"] in ("activating", "activated", "accepting", "accepted"), "unexpected activation")
            if state["phase"] == "activating":
                state["activate"] = "confirmed-by-selection"
                record("activated")
        elif snapshot["prepared"] and state["phase"] in ("checked", "uploading", "uploaded", "preparing", "prepared"):
            state.setdefault("prepare", "confirmed-by-receipt")
            record("prepared")
        else:
            require(not snapshot["prepared"] and state["phase"] in ("checked", "uploading", "uploaded", "preparing"),
                    "inconsistent remote outcome, inspect original transaction")
            record("uploaded" if state.get("upload") and remote.uploaded(a, state["upload"]) else "checked")
        return state

    if action in ("prepare", "release"):
        require(not active and state["phase"] in ("checked", "uploaded"), "inspect original attempt before retry")
        if not snapshot["prepared"]:
            if state["phase"] == "checked":
                state["upload"] = remote.allocate()
                state.setdefault("upload_attempts", []).append(state["upload"])
                record("uploading")
                remote.upload(a, state["upload"])
                record("uploaded")
            snapshot = observe()
            require(snapshot["current"] == state["expected_current"], "current changed during upload")
            if not snapshot["prepared"]:
                control("prepare", remote.prepare, ("prepared", "already-prepared"))
                snapshot = observe()
        require(snapshot["prepared"] and snapshot["current"] == state["expected_current"],
                "exact prepared receipt missing or current changed")
        state.setdefault("prepare", "confirmed-by-receipt")
        record("prepared")
        if action == "prepare":
            return state

    if action in ("activate", "release"):
        require(state["phase"] == "prepared" and snapshot["prepared"]
                and snapshot["current"] == state["expected_current"], "activation requires the original prepared pair")
        control("activate", remote.activate, ("activated", "already-active"))
        remote.status()
        snapshot = observe()
        require(snapshot["current"] == a.release_id, "activation was not confirmed")
        record("activated")
        if action == "activate":
            return state

    require(state["phase"] in ("activated", "accepting", "accepted") and snapshot["current"] == a.release_id,
            "acceptance requires verified activation")
    for key in ("rollback", "resources", "previous"):
        state.pop(key, None)
    record("accepting")
    state["resources"] = accept(remote, a, expected, state["backend"])
    plan = remote.rollback()
    require((plan["order"] == "backend-only" and plan["frontend_release"] == a.release_id)
            or (plan["order"] == "frontend-then-backend" and plan["expected_current_release"] == a.release_id
                and RELEASE_ID_RE.fullmatch(plan["frontend_release"])), "invalid rollback plan")
    state["rollback"] = {key: plan[key] for key in ("order", "frontend_release")}
    state["previous"] = snapshot["previous"]
    record("accepted")
    return state


def summary(state):
    print(json.dumps({k: v for k, v in state.items() if k not in ("history", "resources")}, ensure_ascii=False))
    if state["mode"] == "live":
        print("Controller/technical evidence only. Review errors, retention and cleanup separately.")


def offline_guard(event, args):
    if event.startswith(("socket.", "subprocess.", "os.exec", "os.spawn", "os.posix_spawn")) or event == "os.system":
        raise RuntimeError("offline mode forbids process and network access")


def main():
    start = time.perf_counter()
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("action", choices=("release", "preview", "verify", "prepare", "activate", "resume", "accept", "report"))
    parser.add_argument("--live", action="store_true")
    parser.add_argument("--metadata", default=os.environ.get("METADATA"))
    args = parser.parse_args()
    action = args.action
    if not args.live:
        os.umask(0o077)
        sys.addaudithook(offline_guard)
        require(action in ("release", "preview", "verify", "report"), "this phase requires explicit live mode")
    else:
        require(action not in ("preview", "verify", "report"), "local-only command")
    metadata = Path(args.metadata).absolute() if args.metadata else None
    output = ROOT / ".local-releases/frontend"
    if action == "report":
        require(metadata, "METADATA is required")
        if os.getenv("REVIEW"):
            report = release_report(argparse.Namespace(metadata=metadata, review=Path(os.environ["REVIEW"]), record=[]))
            print(json.dumps(report, ensure_ascii=False, indent=2))
            return
        a = read_metadata(metadata)
        state = document(output / "delivery" / a.release_id / "state.json")
        require(state["artifact"] == identity(a), "report identity mismatch")
        print(json.dumps(state, ensure_ascii=False, indent=2))
        return
    if not args.live:
        from frontend_preview import Simulation, fixture
        with tempfile.TemporaryDirectory() as tmp:
            directory = Path(tmp)
            if action == "verify":
                require(metadata, "METADATA is required")
            a, expected = inspect_archive(metadata or fixture(directory))
            if os.getenv("BACKEND_MANIFEST"):
                from kkai_frontend_backend import validate
                validate(a, Path(os.environ["BACKEND_MANIFEST"]))
            print(f"VERIFIED_FORMAT_2={a.release_id}")
            if action != "verify":
                summary(deliver("release", Simulation(a, expected), a, expected, directory, "offline rehearsal"))
        print(f"OFFLINE_SECONDS={time.perf_counter() - start:.4f}")
        return

    from frontend_transport import Production, checkout, build_once
    pin = contract(HERE / "manual-deployment-contract.env")
    historical = action in ("resume", "accept")
    require(not historical or metadata, "original METADATA is required")
    original = read_metadata(metadata).source_sha if historical else None
    head = checkout(ROOT, INFRA, pin, reuse=metadata is not None, original=original)
    remote = Production(INFRA, pin)
    if metadata is None:
        require(action in ("release", "prepare"), "original METADATA is required")
        remote.status()
        metadata = build_once(ROOT, output, head)
    os.umask(0o077)
    a, expected = inspect_archive(metadata, live=True, historical=historical)
    require(a.source_sha == head and metadata == output / (a.release_id + ".json"),
            "expected exact source artifact in the standard frontend output directory")
    directory = output / "delivery" / a.release_id
    directory.mkdir(mode=0o700, parents=True, exist_ok=True)
    require(not directory.is_symlink() and not directory.stat().st_mode & 0o077, "unsafe delivery directory")
    print(f"FRONTEND_DELIVERY={directory}", flush=True)
    with (directory / "lock").open("a") as lock:
        fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
        summary(deliver(action, remote, a, expected, directory, os.getenv("WORKFLOW", "review affected frontend pages")))


if __name__ == "__main__":
    try:
        main()
    except (ArtifactError, OSError, ValueError, KeyError, IndexError, TypeError, RuntimeError, tarfile.TarError) as exc:
        sys.exit(f"frontend-release stopped: {exc}")
