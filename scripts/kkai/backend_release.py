"""Single-pass, external format 2 backend delivery. Default transport is offline."""

import argparse
import datetime as dt
import fcntl
import json
import os
from pathlib import Path
import re
import subprocess
import sys
import tempfile
import time
import uuid

HERE = Path(__file__).resolve().parent
sys.path.insert(0, str(HERE))
from backend_review import RECORD, VERSION, validate
from release_common import ROOT, INFRA, checkout, checksum, finish_timing, offline_guard, require, save
sys.path.insert(1, str(INFRA / "scripts/production"))
from release_review import (BACKEND_EVIDENCE, DIGEST, LABEL, SHA, contract, document,
                            protocol_fields, read_file, timestamp)
from kkai_console_contract import parse, require_compatible

OUTPUT = ROOT / ".local-releases"
CONTRACT = HERE / "manual-deployment-contract.env"


def utc(seconds):
    return dt.datetime.fromtimestamp(int(seconds), dt.timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ")


def fresh(proof, now):
    require(0 <= now - timestamp(proof["observed_at"]).timestamp() <= 300, "stale or future schema evidence")


def schema_gate(proof, head, pin, ops):
    """Compare the exact build profile with independent read-only observations."""
    require(set(proof) - {"source_contract"} == {"source_sha", "infra_sha", "schema_contract",
            "stage_verifies_image", "observed_at", "live_version", "canonical_digest",
            "expansion_receipts", "frontend_format", "frontend_id", "active_slot", "backend_version"},
            "unexpected or missing schema evidence fields")
    require(SHA.fullmatch(head) and proof["source_sha"] == head and proof["infra_sha"] == pin["KKAI_INFRA_SHA"]
            and proof["schema_contract"] in ("bridge", "feature")
            and proof["stage_verifies_image"] is True, "unverified source, profile or installed controller")
    fresh(proof, ops.now())
    source = ops.source_contract(head, proof["schema_contract"])
    require(proof.setdefault("source_contract", source) == source, "declaration differs from source contract")
    version = proof["live_version"]
    require(set(source) == {"runtime_min_version", "runtime_max_version", "migration_target_version",
            "migration_kind", "migration_set_digest", "compatible_prefixes", "required_expansions",
            "schema_management"} and isinstance(source["compatible_prefixes"], dict)
            and all(k.isdecimal() and re.fullmatch(r"sha256:[a-f0-9]{64}", v)
                    for k, v in source["compatible_prefixes"].items()), "invalid source declaration")
    require(type(version) is int and version > 0 and source["schema_management"] == "external"
            and all(type(source[k]) is int and source[k] > 0 for k in
                    ("runtime_min_version", "runtime_max_version", "migration_target_version"))
            and source["migration_kind"] == "none"
            and source["runtime_min_version"] <= version <= source["runtime_max_version"]
            and source["migration_target_version"] == source["runtime_min_version"]
            and re.fullmatch(r"sha256:[a-f0-9]{64}", source["migration_set_digest"])
            and source["migration_set_digest"] == source["compatible_prefixes"][str(source["migration_target_version"])]
            and re.fullmatch(r"sha256:[a-f0-9]{64}", proof["canonical_digest"])
            and source["compatible_prefixes"].get(str(version)) == proof["canonical_digest"],
            "live version or canonical prefix differs from source contract")
    expansions = source["required_expansions"]
    require(isinstance(expansions, dict) and expansions and expansions == proof["expansion_receipts"]
            and all(LABEL.fullmatch(k) and re.fullmatch(r"sha256:[a-f0-9]{64}", v)
                    for k, v in expansions.items()), "missing or mismatched expansion receipts")
    require(proof["frontend_format"] == 2 and LABEL.fullmatch(proof["frontend_id"])
            and proof["active_slot"] in ("blue", "green") and re.fullmatch(VERSION, proof["backend_version"]),
            "requires verified external format 2 and baseline")
    return proof["schema_contract"]


def metadata_gate(path, head, version, profile):
    m = document(path)
    require(m["version"] == version and m["source_sha"] == head and version.endswith("-" + head[:9])
            and re.fullmatch(VERSION, version) and path.name == version + ".json"
            and m["archive"] == version + ".tar" and DIGEST.fullmatch(m["archive_sha256"])
            and m["image_tag"] == "kkai-newapi-manual:" + version and m["platform"] == "linux/amd64"
            and m["frontend_mode"] == "external" and m["schema_contract"] == profile
            and m.get("release_purpose", "application") == "application",
            "metadata is not the exact ordinary backend artifact")
    expected = document(ROOT / "common/console_contract.json")[profile]
    require(parse(m["console_contract"]) == parse(expected), "console contract differs from source")
    return m


def rollout_gate(snapshot, state, level):
    require(snapshot["status"] == "active" and snapshot["percent"] == level
            and snapshot["rollout_id"] == state["rollout_id"]
            and snapshot["target_version"] == state["release_id"]
            and snapshot["active_slot"] == state["active_slot"]
            and snapshot["target_slot"] == state["target_slot"]
            and snapshot["router_identity_kind"] == snapshot["target_identity_kind"] == "docker"
            and DIGEST.fullmatch(snapshot["router_identity"]) and DIGEST.fullmatch(snapshot["target_identity"])
            and snapshot["target_image_digest"] == state["image_id"], "rollout identity or level drift")
    for key in ("target_identity", "router_identity"):
        require(state.setdefault(key, snapshot[key]) == snapshot[key], "container identity changed")
    start = timestamp(snapshot["observation_started_at"]).timestamp()
    end = timestamp(snapshot["observation_ends_at"]).timestamp()
    require(end - start >= 120 and start >= state.get("last_end", 0), "invalid or overlapping observation")
    return start, end


def stage_records(metadata):
    return {p.name for p in metadata.parent.glob(metadata.stem + ".stage-*.json")}


def check_unstaged(metadata, directory, m, pin):
    # Only terminal failures before SCP are reusable. Missing or running records
    # after entering stage do not prove a transaction had no effect.
    attempts = stage_records(metadata)
    for name in attempts:
        row = document(metadata.parent / name)
        match = RECORD.fullmatch(name)
        require(match, "unknown stage record")
        validate(row, match)
        phases = row["phases"]
        require(row["source_sha"] == m["source_sha"] and row["result"] == "failed"
                and 1 <= len(phases) <= 2 and phases[-1]["result"] == "failed"
                and row["identity"]["archive_sha256"] == m["archive_sha256"]
                and row["identity"]["schema_contract"] == m["schema_contract"]
                and row["identity"]["frontend_mode"] == "external"
                and row["identity"]["infra_sha"] == pin["KKAI_INFRA_SHA"]
                and row["identity"]["deployment_protocol"] == pin["KKAI_DEPLOYMENT_PROTOCOL"],
                "upload possible or attempt mismatch, use backend-resume")
    if directory.exists():
        require(not directory.is_symlink(), "unsafe previous attempt")
        old = document(directory / "state.json")
        require(old["mode"] == "live" and old["source_sha"] == m["source_sha"]
                and old["release_id"] == m["version"] and old["pin"] == pin
                and old["schema_contract"] == m["schema_contract"]
                and old["phase"] in ("checking", "building", "staging")
                and not old.get("rollout_id"), "inspect original attempt with backend-resume")
        if "metadata_sha256" in old or old["phase"] == "staging":
            require(old["metadata_sha256"] == checksum(read_file(metadata))
                    and old["archive_sha256"] == m["archive_sha256"], "original artifact changed")
        if old["phase"] == "staging":
            require(set(old["prior_stage_records"]) < attempts
                    and len(attempts) == len(old["prior_stage_records"]) + 1,
                    "unknown stage outcome, use backend-resume")
        directory.rename(directory.with_name(directory.name + ".prior-" + uuid.uuid4().hex))
    return attempts


def deliver(ops, directory, metadata, head, proof, pin, workflow, reuse=False):
    """Only this function advances a new release. Recovery never calls it."""
    version = metadata.stem
    if not reuse and directory.exists():
        raise FileExistsError("existing delivery, use backend-resume")
    profile = schema_gate(proof, head, pin, ops)
    require(version != proof["backend_version"], "target already active")
    prior = set()
    if reuse:
        m = metadata_gate(metadata, head, version, profile)
        prior = check_unstaged(metadata, directory, m, pin)
    directory.mkdir(mode=0o700, exist_ok=False)
    state = dict(mode=ops.mode, source_sha=head, release_id=version, workflow=workflow,
                 business_testing="user-owned", cleanup="pending", assessment="review_required",
                 history=[], evidence={}, windows={}, reviews={})
    started = time.monotonic()

    def checkpoint(phase):
        state["phase"] = phase
        state["history"].append(dict(phase=phase, utc=utc(ops.now()),
                                     elapsed_seconds=round(time.monotonic() - started, 4)))
        save(directory / "state.json", state)
        print(f"BACKEND_PHASE={phase}", flush=True)

    def evidence(role, value, **extra):
        if isinstance(value, Path):
            path = value
        elif isinstance(value, bytes):
            path = directory / role
            with path.open("xb") as stream:
                os.fchmod(stream.fileno(), 0o600)
                stream.write(value)
        else:
            path = directory / role
            save(path, value)
        state["evidence"][role] = dict(path=path.name, observed_at=utc(ops.now()), **extra)

    def health(role, expected, slot):
        report = ops.status()
        require(report["overall"] is True and report["health"] == "ok" and report["snapshot"] == "stable"
                and report["rollback"] == "ready" and report["active_slot"] == slot
                and report["version"] == expected, "status, version, slot or rollback gate failed")
        evidence(role, report)

    active = proof["active_slot"]
    slot = "green" if active == "blue" else "blue"
    state.update(active_slot=active, target_slot=slot, schema_contract=profile, pin=pin)
    if reuse:
        state.update(archive_sha256=m["archive_sha256"], metadata_sha256=checksum(read_file(metadata)))
    checkpoint("checking")
    evidence("schema", proof)
    health("baseline", proof["backend_version"], active)
    expected = dict(KKAI_PREFLIGHT_RESULT="ready", KKAI_INFRA_SHA=pin["KKAI_INFRA_SHA"],
                    KKAI_DEPLOYMENT_PROTOCOL=pin["KKAI_DEPLOYMENT_PROTOCOL"], KKAI_SCHEMA_CONTRACT=profile,
                    KKAI_FRONTEND_MODE="external", KKAI_CURRENT_FRONTEND_MODE="external",
                    KKAI_ACTIVE_VERSION=proof["backend_version"], KKAI_ACTIVE_SLOT=active)
    pre = ops.preflight(profile)
    require(protocol_fields(pre).items() >= expected.items(), "preflight mismatch")
    evidence("before-build", pre)
    front = ops.frontend(proof["backend_version"])
    require(front["format_version"] == 2 and front["release_id"] == proof["frontend_id"],
            "selected frontend differs from evidence")
    require_compatible(front["api_contract"], front["required_capabilities"],
                       document(ROOT / "common/console_contract.json")[profile])
    state["frontend"] = front
    fresh(proof, ops.now())
    if not reuse:
        checkpoint("building")
        ops.build(metadata, profile)
    m = metadata_gate(metadata, head, version, profile)
    archive = metadata.with_suffix(".tar")
    require(archive.is_file() and not archive.is_symlink(), "expected the original local archive")
    digest = checksum(read_file(metadata))
    require(state.setdefault("metadata_sha256", digest) == digest and
            state.setdefault("archive_sha256", m["archive_sha256"]) == m["archive_sha256"],
            "original metadata changed during preparation")
    end = int(ops.now())
    state["windows"].update(baseline_start=utc(end - 300), baseline_end=utc(end))
    state["prior_stage_records"] = sorted(prior)
    require(stage_records(metadata) == prior, "stage history changed")
    checkpoint("staging")
    require(checksum(read_file(metadata)) == state["metadata_sha256"], "metadata changed before stage")
    raw, stage_started = ops.stage(metadata, prior)
    fields = protocol_fields(raw)
    require(fields.items() >= expected.items() and fields["KKAI_CANDIDATE_STAGE_RESULT"] == "staged",
            "stage preflight drift or invalid receipt")
    require(end <= stage_started <= ops.now(), "baseline overlaps stage")
    evidence("stage", raw, started_at=utc(stage_started))
    evidence("preflight", directory / "stage")
    checkpoint("candidate")
    candidate = ops.candidate()
    current = protocol_fields(candidate)
    require(current["KKAI_CANDIDATE_STATUS"] == "ready", "candidate is not ready")
    for key, value in (("VERSION", version), ("SLOT", slot), ("FRONTEND_MODE", "external"),
                       ("EXPIRES_AT", fields["KKAI_CANDIDATE_EXPIRES_AT"]),
                       ("TUNNEL_TARGET", fields["KKAI_CANDIDATE_TUNNEL_TARGET"])):
        require(fields["KKAI_CANDIDATE_" + key] == current["KKAI_CANDIDATE_" + key] == value,
                "candidate identity changed")
    expires = int(current["KKAI_CANDIDATE_EXPIRES_AT"])
    require(ops.now() < expires, "candidate expired")
    evidence("candidate", candidate)
    response = ops.api(current["KKAI_CANDIDATE_TUNNEL_TARGET"])
    data = response["data"]
    require(response["success"] is True and data["version"] == version and
            parse(data["console_contract"]) == parse(m["console_contract"]), "candidate API mismatch")
    evidence("candidate-api", dict(success=True, data=dict(version=version, console_contract=data["console_contract"])))
    require(ops.frontend(version) == front, "frontend pointers or compatibility changed")
    image = ops.image(version, slot, head, profile)
    require(re.fullmatch(r"sha256:[a-f0-9]{64}", image), "invalid candidate image")
    state.update(image_id=image, rollout_id=uuid.uuid4().hex, expires_at=expires)
    for level in (10, 50, 100):
        role = f"canary-{level}"
        require(ops.now() + 120 < expires, "insufficient candidate lifetime")
        ops.check_clock()
        checkpoint("starting-" + role)
        minimum = ops.monotonic() + 120
        sent = int(ops.now())
        reply = ops.rollout("start" if level == 10 else "apply", state, level)
        require(reply["result"] == ("started" if level == 10 else "applied"), "wrong rollout receipt")
        window = rollout_gate(reply, state, level)
        require(sent - 2 <= window[0] <= ops.now() + 2 and window[1] < expires, "stale or future rollout clock")
        evidence(role + "-start", reply)
        checkpoint("observing-" + role)
        print("OBSERVE_UNTIL=" + utc(window[1]), flush=True)
        ops.wait_until(max(window[1], sent + 120), minimum)
        snapshot = ops.rollout("status", state, level)
        require(snapshot["result"] == "status" and snapshot["status"] == "active"
                and snapshot["healthy"] is True and snapshot["drift"] == []
                and rollout_gate(snapshot["state"], state, level) == window
                and max(window[1], sent + 120) <= ops.now() < expires, "canary unhealthy, drifted, early or expired")
        evidence(role, snapshot)
        state["last_end"] = window[1]
        checkpoint("review-" + role)
        state["reviews"][role] = ops.review(role)
        require(state["reviews"][role]["decision"] == "unrelated", "unresolved canary review")
    require(ops.now() < expires, "candidate expired")
    checkpoint("handoff")
    handoff = ops.rollout("handoff-ready", state, 100)
    handoff.pop("handoff_token", None)
    require(handoff["result"] == "handoff_ready" and handoff.items() >= snapshot["state"].items()
            and ops.now() < expires, "handoff mismatch")
    evidence("handoff-ready", handoff)
    checkpoint("promoting")
    stdout, stderr = ops.promote(directory, state)
    verify_promotion(stdout, state)
    evidence("promote", directory / "promote.stdout")
    if any(warning in stdout + stderr for warning in
           (b"release retention cleanup was incomplete", b"New API image cleanup was incomplete")):
        state["cleanup"] = "warning"
    promoted_at = ops.monotonic()
    start = int(ops.now())
    state["windows"].update(candidate_start=utc(start), candidate_end=utc(start + 300))
    checkpoint("promoted")
    health("status-immediate", version, slot)
    checkpoint("post-observation")
    ops.wait_until(start + 300, promoted_at + 300)
    require(ops.now() >= start + 300, "short post-promotion observation")
    health("status-delayed", version, slot)
    require(ops.frontend(version) == front, "post-promotion frontend drift")
    checkpoint("log-delay")
    ops.wait_until(start + 360, promoted_at + 360)
    require(ops.now() >= start + 360, "log write protection")
    errors = ops.errors(state["windows"])
    require(b"Assessment: review_required" in errors, "error-window not collected")
    evidence("error-window", errors)
    checkpoint("review-errors")
    state["reviews"]["error-window"] = ops.review("error-window")
    require(state["reviews"]["error-window"]["decision"] == "unrelated", "unresolved error attribution")
    index = {key: state[key] for key in ("release_id", "source_sha", "archive_sha256", "target_slot",
                                       "rollout_id", "business_testing", "windows")}
    save(directory / "review.json", dict(index, format_version=1, attribution="unrelated",
        attribution_evidence="error-window", cleanup="warning" if state["cleanup"] == "warning" else "unknown",
        workflows=[workflow], evidence={k: v for k, v in state["evidence"].items() if k in BACKEND_EVIDENCE}))
    checkpoint("closeout-required")
    return state


def verify_promotion(stdout, state):
    fields = protocol_fields(stdout)
    require(fields["KKAI_CANDIDATE_PROMOTE_RESULT"] in ("promoted", "recovered")
            and fields["KKAI_CANDIDATE_VERSION"] == state["release_id"]
            and fields["KKAI_ROLLOUT_RESULT"] in ("finalized", "already_finalized")
            and fields["KKAI_ROLLOUT_ROLLOUT_ID"] == state["rollout_id"]
            and fields["KKAI_ROLLOUT_TARGET_SLOT"] == state["target_slot"], "promotion or internal finalize not confirmed")


def resume(metadata, remote=None):
    m = document(metadata)
    version = m["version"]
    require(re.fullmatch(VERSION, version) and metadata.name == version + ".json"
            and SHA.fullmatch(m["source_sha"]) and version.endswith("-" + m["source_sha"][:9]),
            "invalid original metadata")
    directory = metadata.parent / "backend-delivery" / version
    require(not directory.is_symlink() and not directory.parent.is_symlink(), "unsafe evidence directory")
    state = document(directory / "state.json")
    require(state["mode"] == "live" and state["release_id"] == version and state["source_sha"] == m["source_sha"]
            and state["pin"] == contract(CONTRACT), "original identity or pin differs")
    if state["phase"] in ("checking", "building") and "metadata_sha256" not in state:
        require(not stage_records(metadata), "unreconciled stage records")
        print("Pre-stage interruption. Verify the original metadata and archive before explicit reuse.")
        return
    require(state["archive_sha256"] == m["archive_sha256"]
            and state["metadata_sha256"] == checksum(read_file(metadata)), "original artifact differs")
    coordinates = []
    if state.get("rollout_id"):
        require(re.fullmatch("[a-f0-9]{32}", state["rollout_id"]) and state["target_slot"] in ("blue", "green"),
                "missing rollout coordinates")
        coordinates = ["--slot", state["target_slot"], "--rollout-id", state["rollout_id"]]
    if state["phase"] in ("promoted", "post-observation", "log-delay", "review-errors", "closeout-required"):
        require(coordinates, "missing finalized rollout identity")
        verify_promotion(read_file(directory / "promote.stdout"), state)
        coordinates.append("--finalized")
    elif state["phase"] == "promoting" and (directory / "promote.stdout").exists():
        # A lost SSH exit status is ambiguous even if the stream appears complete.
        print("Promotion interrupted: inspect private stdout/stderr and official state. Never retry blindly.")
    print(json.dumps(dict(phase=state["phase"], version=version, coordinates=coordinates,
                          assessment="review_required")))
    if remote:
        remote(metadata, coordinates)
    print("Read only. Reconcile official state under runbook 15. No write was replayed.")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("action", choices=("release", "resume"))
    parser.add_argument("--live", action="store_true")
    args = parser.parse_args()
    path = os.getenv("METADATA")
    metadata = Path(path).absolute() if path else None
    if not args.live:
        sys.addaudithook(offline_guard)
    if args.action == "resume":
        require(metadata is not None, "resume requires original METADATA")
        remote = None
        if args.live:
            from backend_live import resume_status
            remote = resume_status
        resume(metadata, remote)
        return
    pin = contract(CONTRACT)
    if not args.live:
        require(not metadata and not os.getenv("SCHEMA_EVIDENCE"), "rehearsal uses synthetic inputs only")
        from backend_preview import Simulation
        with tempfile.TemporaryDirectory() as tmp:
            ops = Simulation(Path(tmp), pin)
            state = deliver(ops, ops.directory, ops.metadata, ops.head, ops.proof, pin, "offline rehearsal")
            print("SIMULATION=passed VIRTUAL_WAIT_SECONDS=" + str(ops.waited))
        return
    from backend_live import Production
    workflow = os.getenv("WORKFLOW", "").strip()
    require(workflow and len(workflow) <= 500 and workflow.isprintable() and os.getenv("SCHEMA_EVIDENCE"),
            "live release requires WORKFLOW and fresh SCHEMA_EVIDENCE")
    require(sys.stdin.isatty(), "live release requires an attending operator for error attribution")
    proof = document(Path(os.environ["SCHEMA_EVIDENCE"]))
    head = checkout(ROOT, INFRA, pin, reuse=bool(metadata), backend=True)
    base = OUTPUT / "backend-delivery"
    base.mkdir(mode=0o700, parents=True, exist_ok=True)
    require(not base.is_symlink() and not base.stat().st_mode & 0o077, "unsafe local delivery directory")
    with (base / "lock").open("a") as lock:
        fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
        reuse = metadata is not None
        if reuse:
            require(metadata.parent == OUTPUT and re.fullmatch(VERSION, metadata.stem), "expected original METADATA")
        else:
            for path in OUTPUT.glob("kkai-prod-*-" + head[:9] + ".json"):
                require(document(path)["source_sha"] != head, "existing artifact, supply exact METADATA")
            stamp = time.strftime("%Y%m%d", time.gmtime())
            metadata = OUTPUT / f"kkai-prod-{stamp}.{int(time.time())}-{head[:9]}.json"
        directory = base / metadata.stem
        print(f"METADATA={metadata}\nBACKEND_DELIVERY={directory}", flush=True)
        state = deliver(Production(pin), directory, metadata, head, proof, pin, workflow, reuse)
        finish_timing(directory)
        print(f"Cleanup {state['cleanup']}. Verify rollback pair, retention, inventory and cleanup under the runbook.")
        print(f"Business testing is user-owned: {workflow}")


if __name__ == "__main__":
    try:
        main()
    except (ValueError, RuntimeError, OSError, KeyError, TypeError, EOFError, KeyboardInterrupt,
            subprocess.SubprocessError) as exc:
        sys.exit(f"backend delivery stopped ({type(exc).__name__}): {exc}. Inspect original evidence. "
                 "For an active canary failure use official rollback, never blindly replay writes.")
