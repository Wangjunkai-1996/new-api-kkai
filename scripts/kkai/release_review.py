"""Offline release plans and evidence inventories; never execute a release."""

import datetime as dt
import hashlib
import json
import os
from pathlib import Path
import re
import stat


SHA = re.compile(r"[0-9a-f]{40}\Z")
DIGEST = re.compile(r"[0-9a-f]{64}\Z")
LABEL = re.compile(r"[A-Za-z0-9][A-Za-z0-9._-]{0,127}\Z")
SCOPES = ("documentation", "frontend", "backend", "combined", "infrastructure")
BACKEND_EVIDENCE = (
    "schema", "preflight", "stage", "candidate", "candidate-api",
    "canary-10", "canary-50", "canary-100", "handoff-ready", "promote",
    "status-immediate", "status-delayed", "error-window", "rollback", "cleanup",
)
FRONTEND_EVIDENCE = ("compatibility", "frontend-prepare", "frontend-activate", "public-acceptance", "rollback", "cleanup")


def read_file(path):
    fd = os.open(path, os.O_RDONLY | os.O_NOFOLLOW | os.O_NONBLOCK)
    with os.fdopen(fd, "rb") as stream:
        info = os.fstat(stream.fileno())
        if not stat.S_ISREG(info.st_mode) or info.st_size > 2 * 1024 * 1024:
            raise ValueError("evidence must be a bounded regular file")
        data = stream.read(2 * 1024 * 1024 + 1)
        if len(data) > 2 * 1024 * 1024:
            raise ValueError("evidence grew beyond limit")
        return data


def document(path):
    value = json.loads(read_file(path))
    if not isinstance(value, dict):
        raise ValueError("expected an object")
    return value


def timestamp(value):
    if not isinstance(value, str) or not re.fullmatch(r"\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}Z", value):
        raise ValueError("expected UTC seconds")
    return dt.datetime.strptime(value, "%Y-%m-%dT%H:%M:%SZ").replace(tzinfo=dt.timezone.utc)


def contract(path):
    values = {}
    for line in read_file(path).decode().splitlines():
        if not line or line.startswith("#"):
            continue
        key, value = line.split("=", 1)
        if key in values:
            raise ValueError("duplicate contract field")
        values[key] = value
    if (set(values) != {"KKAI_INFRA_SHA", "KKAI_DEPLOYMENT_PROTOCOL"}
            or not SHA.fullmatch(values["KKAI_INFRA_SHA"])
            or values["KKAI_DEPLOYMENT_PROTOCOL"] != "router-v3-staged"):
        raise ValueError("invalid local controller pin")
    return values


def add_commands(commands):
    plan = commands.add_parser("plan", help="print an offline plan; no Git, SSH, build or writes")
    plan.add_argument("--source-sha", required=True)
    plan.add_argument("--scope", required=True, choices=SCOPES)
    plan.add_argument("--backend-source-sha")
    plan.add_argument("--frontend-source-sha")
    plan.add_argument("--frontend-format", type=int, choices=(1, 2))
    plan.add_argument("--schema-contract", choices=("bridge", "feature"))
    plan.add_argument("--workflow", action="append", default=[])
    plan.add_argument("--check", action="append", default=[])
    plan.add_argument("--contract", type=Path, default=Path(__file__).with_name("manual-deployment-contract.env"))
    report = commands.add_parser("report", help="inventory exact local evidence; exit 0 is not release approval")
    report.add_argument("--metadata", type=Path, required=True)
    report.add_argument("--record", type=Path, action="append", default=[])
    report.add_argument("--review", type=Path, help="operator evidence index; see release-record.md")
    for command in (plan, report):
        command.add_argument("--format", choices=("json", "markdown"), default="json")


def release_plan(args):
    for value in (args.source_sha, args.backend_source_sha, args.frontend_source_sha):
        if value is not None and not SHA.fullmatch(value):
            raise ValueError("invalid source identity")
    for value in (*args.workflow, *args.check):
        if not value.strip() or len(value) > 500 or any(ord(char) < 32 for char in value):
            raise ValueError("invalid plan description")
    pin = contract(args.contract)
    steps = ["Verify clean production/kkrich checkout and the exact target commit.",
             "Run the listed scoped checks; this tool does not execute them."]
    missing = []
    if not args.check:
        missing.append("scoped verification commands")
    if args.scope != "documentation":
        steps.append("Read official status, installed controller and independent frontend/backend baselines before execution.")
        missing.extend(["fresh installed-controller evidence", "fresh backend/frontend compatibility evidence"])
        if not args.workflow:
            missing.append("affected workflows and explicitly retained features")
        if not args.backend_source_sha:
            missing.append("backend baseline source SHA")
        if not args.frontend_source_sha:
            missing.append("frontend baseline source SHA")
        if not args.frontend_format:
            missing.append("installed frontend format")
    if args.scope in ("backend", "combined"):
        if not args.schema_contract:
            missing.append("explicit schema profile after live schema/digest/receipt review")
        missing.append("fresh schema evidence and exact image contract verification")
        steps.extend([
            "Run the official read-only preflight before building; repeat it at stage. It is not schema evidence.",
            "Build once with explicit --schema-contract and --frontend-mode external; use its exact metadata.",
            "Stage, validate candidate, observe 10/50/100 for at least 120 seconds each, then official promote.",
            "Keep immediate and delayed status, 300-second observation, 60-second log guard and operator error attribution.",
        ])
    if args.scope in ("frontend", "combined"):
        steps.append("Use runbook 21 for format 2; runbook 20 for format 1. Frontend prepare/activate stays outside backend transactions.")
    if args.scope == "combined":
        steps.append("Review compatible ordering; frontend and backend have separate artifacts, baselines and reports.")
    if args.scope == "infrastructure":
        missing.append("applicable dedicated runbook and its validation/authorization gates")
    if args.scope != "documentation":
        steps.append("Verify public resources, rollback readiness and cleanup disposition; record user-owned business acceptance.")
    return {
        "format_version": 1, "kind": "release-plan", "assessment": "planning_only",
        "source_sha": args.source_sha, "scope": args.scope,
        "baselines": {"backend_source_sha": args.backend_source_sha, "frontend_source_sha": args.frontend_source_sha,
                      "frontend_format": args.frontend_format, "authority": "operator_supplied; recheck official state"},
        "local_contract": pin, "schema_contract": args.schema_contract,
        "workflows": args.workflow, "checks": args.check, "steps": steps, "missing": missing,
    }


def protocol_fields(raw):
    fields = {}
    for line in raw.decode().splitlines():
        if not line.startswith(("KKAI_", "FRONTEND_")) or "=" not in line:
            continue
        key, value = line.split("=", 1)
        if key in fields:
            raise ValueError("duplicate controller field")
        fields[key] = value
    return fields


def release_report(args):
    metadata = document(args.metadata)
    release = metadata.get("version") or metadata.get("release_id")
    source, digest = metadata.get("source_sha"), metadata.get("archive_sha256")
    if (not isinstance(release, str) or not LABEL.fullmatch(release)
            or not isinstance(source, str) or not SHA.fullmatch(source)
            or not isinstance(digest, str) or not DIGEST.fullmatch(digest)):
        raise ValueError("invalid artifact identity")
    identity = {"release_id": release, "source_sha": source, "archive_sha256": digest}
    frontend = metadata.get("artifact") == "new-api-frontend"
    if frontend and metadata.get("format_version") != 2:
        return {"format_version": 1, "kind": "release-report", **identity, "assessment": "review_required",
                "evidence_completeness": "unsupported_frontend_format", "missing": ["Use runbook 20 and review legacy pairing/install evidence manually."],
                "issues": [], "authority": "local inventory; no release acceptance"}
    required = FRONTEND_EVIDENCE if frontend else BACKEND_EVIDENCE
    missing, issues, records, evidence = [], [], [], {}
    seen_records = set()
    for path in args.record:
        resolved = path.resolve()
        if resolved in seen_records:
            raise ValueError("duplicate record")
        seen_records.add(resolved)
        row = document(path)
        if (row.get("format_version") != 1 or row.get("release_id") != release or row.get("source_sha") != source
                or row.get("identity", {}).get("archive_sha256") != digest):
            raise ValueError("record does not match exact artifact")
        if row.get("result") not in ("running", "passed", "failed"):
            raise ValueError("invalid record result")
        records.append({"file": path.name, "kind": row["kind"], "result": row["result"], "exit_code": row.get("exit_code"),
                        "target_slot": row["identity"].get("target_slot"), "rollout_id": row["identity"].get("rollout_id")})
    review = document(args.review) if args.review else {}
    if review and (review.get("format_version") != 1 or any(review.get(k) != v for k, v in identity.items())):
        raise ValueError("review does not match exact artifact")
    slot, rollout = review.get("target_slot"), review.get("rollout_id")
    if not frontend and (slot not in ("blue", "green") or not isinstance(rollout, str) or not LABEL.fullmatch(rollout)):
        missing.append("exact target_slot and rollout_id")
    for row in records:
        if ((slot and row["target_slot"] and row["target_slot"] != slot)
                or (rollout and row["rollout_id"] and row["rollout_id"] != rollout)):
            raise ValueError("record belongs to a different slot or rollout")
        # Command results are inventory only, including failed or interrupted attempts.
        if row["result"] != "passed":
            issues.append(f"record {row['file']}: {row['result']}; reconcile official state")
    observations = review.get("evidence", {})
    if not isinstance(observations, dict) or set(observations) - set((*required, "business-acceptance")):
        raise ValueError("unsupported evidence role")
    now = dt.datetime.now(dt.timezone.utc)
    observed, canary_windows = {}, {}
    for role in required:
        if role not in observations:
            missing.append(role)
    for role, entry in observations.items():
        relative = Path(entry["path"])
        if relative.is_absolute() or ".." in relative.parts:
            raise ValueError("evidence must be relative to review index")
        path = args.review.parent / relative
        if not path.resolve().is_relative_to(args.review.parent.resolve()):
            raise ValueError("evidence escaped review directory")
        raw = read_file(path)
        when = timestamp(entry["observed_at"])
        if when > now or not raw.strip():
            raise ValueError("empty or future evidence")
        observed[role] = when
        evidence[role] = {"path": relative.as_posix(), "observed_at": entry["observed_at"],
                          "sha256": hashlib.sha256(raw).hexdigest(), "validation": "operator_review_required"}
        valid = True
        if role in ("stage", "candidate", "promote", "frontend-prepare", "frontend-activate"):
            fields = protocol_fields(raw)
            if role.startswith("frontend-"):
                key, expected = ("FRONTEND_PREPARE_RESULT", ("prepared",)) if role.endswith("prepare") else ("FRONTEND_ACTIVATE_RESULT", ("activated", "already-active"))
                valid = fields.get(key) in expected and fields.get("FRONTEND_RELEASE_ID") == release
            else:
                key, expected = {"stage": ("KKAI_CANDIDATE_STAGE_RESULT", ("staged",)),
                                 "candidate": ("KKAI_CANDIDATE_STATUS", ("ready",)),
                                 "promote": ("KKAI_CANDIDATE_PROMOTE_RESULT", ("promoted", "recovered"))}[role]
                valid = fields.get(key) in expected and fields.get("KKAI_CANDIDATE_VERSION") == release
                if role != "promote":
                    valid = valid and fields.get("KKAI_CANDIDATE_SLOT") == slot
        elif role == "candidate-api":
            value = json.loads(raw)
            valid = value.get("success") is True and value.get("data", {}).get("version") == release
        elif role.startswith("status-"):
            value = json.loads(raw)
            valid = (value.get("overall") is True and value.get("version") == release and value.get("active_slot") == slot
                     and value.get("health") == "ok" and value.get("snapshot") == "stable" and value.get("rollback") == "ready")
        elif role.startswith("canary-"):
            value = json.loads(raw)
            state = value.get("state") or {}
            valid = (value.get("result") == "status" and value.get("status") == "active" and value.get("healthy") is True
                     and value.get("drift") == [] and state.get("target_version") == release and state.get("target_slot") == slot
                     and state.get("rollout_id") == rollout and state.get("percent") == int(role.split("-")[1]))
            start, end = timestamp(state["observation_started_at"]), timestamp(state["observation_ends_at"])
            valid = valid and (end - start).total_seconds() >= 120 and when >= end
            canary_windows[role] = (start, end)
        if not valid:
            issues.append(f"{role}: identity, result or observation gate mismatch")
    if frontend:
        ordered = [observed[role] for role in ("frontend-prepare", "frontend-activate", "public-acceptance") if role in observed]
        if ordered != sorted(ordered):
            issues.append("frontend evidence was captured out of release order")
    else:
        windows = [canary_windows[role] for role in ("canary-10", "canary-50", "canary-100") if role in canary_windows]
        if any(previous[1] > current[0] for previous, current in zip(windows, windows[1:])):
            issues.append("canary observation windows overlap or run out of order")
        ordered = [observed[role] for role in ("stage", "candidate", "candidate-api", "canary-10", "canary-50", "canary-100", "handoff-ready", "promote", "status-immediate", "status-delayed", "error-window") if role in observed]
        if ordered != sorted(ordered):
            issues.append("backend evidence was captured out of release order")
        windows = review.get("windows", {})
        if set(windows) != {"baseline_start", "baseline_end", "candidate_start", "candidate_end"}:
            missing.append("four exact UTC error-window coordinates")
        else:
            bs, be, cs, ce = (timestamp(windows[k]) for k in ("baseline_start", "baseline_end", "candidate_start", "candidate_end"))
            stage_started = observations.get("stage", {}).get("started_at")
            if not stage_started:
                missing.append("stage.started_at from the exact invocation record")
            if (not 300 <= (be - bs).total_seconds() <= 21600 or ce - cs != be - bs or be > cs
                    or (stage_started and not be <= timestamp(stage_started) <= observed.get("stage", bs))
                    or cs < observed.get("promote", ce)
                    or observed.get("error-window", ce) < ce + dt.timedelta(seconds=60)
                    or not observed.get("promote", ce) <= observed.get("status-immediate", bs) <= ce
                    or observed.get("status-delayed", bs) < ce):
                issues.append("error windows/status snapshots: ordering, duration or write-lag gate mismatch")
    attribution = review.get("attribution", "unknown")
    business = review.get("business_testing", "unknown")
    cleanup = review.get("cleanup", "unknown")
    workflows = review.get("workflows", [])
    if not isinstance(workflows, list) or any(not isinstance(item, str) or not item.strip() or len(item) > 500
                                            or any(ord(char) < 32 for char in item) for item in workflows):
        raise ValueError("invalid workflow descriptions")
    if not workflows:
        missing.append("affected workflows and retained features")
    if attribution not in ("unrelated", "release-related", "inconclusive", "unknown") or business not in ("user-owned", "agent-assigned", "unknown") or cleanup not in ("completed", "protected", "deferred", "warning", "unknown"):
        raise ValueError("invalid operator disposition")
    if attribution != "unrelated":
        issues.append("operator error attribution unresolved or release-related")
    attribution_role = "public-acceptance" if frontend else "error-window"
    if review.get("attribution_evidence") != attribution_role or attribution_role not in evidence:
        missing.append("attribution_evidence role reference")
    if business == "unknown" or (business == "agent-assigned" and "business-acceptance" not in evidence):
        missing.append("business acceptance ownership/result")
    if cleanup not in ("completed", "protected"):
        issues.append(f"cleanup disposition: {cleanup}")
    return {
        "format_version": 1, "kind": "release-report", **identity,
        "assessment": "review_required", "authority": "local evidence inventory; recheck official state before any action",
        "artifact_scope": "frontend" if frontend else "backend", "records": records, "evidence": evidence,
        "evidence_completeness": "incomplete" if missing or issues else "ready_for_operator_review",
        "deployment": "receipt_present" if ("frontend-activate" if frontend else "promote") in evidence else "unknown",
        "attribution": attribution, "business_testing": business, "workflows": workflows, "cleanup": cleanup,
        "rollback": "evidence_present; operator review required" if "rollback" in evidence else "unknown",
        "missing": missing, "issues": issues,
    }


def render(result, output_format):
    if output_format == "json":
        return json.dumps(result, indent=2, ensure_ascii=False)
    # Keep the human-readable view complete; never silently drop gaps or authority.
    lines = [f"# {result['kind']}", ""]
    for key, value in result.items():
        if isinstance(value, (dict, list)):
            lines.extend([f"## {key}", "", "```json", json.dumps(value, indent=2, ensure_ascii=False), "```", ""])
        else:
            lines.extend([f"**{key}**: {value}", ""])
    return "\n".join(lines)
