"""Read local backend timing and evidence only. No deployment commands."""

import argparse
from collections import Counter, defaultdict
import hashlib
from importlib import import_module
import json
import math
import os
from pathlib import Path
import re
import shutil
import stat
from statistics import median
import subprocess
import sys

sys.path.insert(0, str(Path(__file__).resolve().parent))
from release_review import (BACKEND_EVIDENCE, DIGEST, LABEL, SHA, contract, document,
                            protocol_fields, read_file, release_report, timestamp)

VERSION = r"kkai-prod-[0-9]{8}\.[1-9][0-9]*-[0-9a-f]{9}"
RECORD = re.compile(rf"({VERSION})\.(backend-build|stage|manual-check)-[A-Za-z0-9_-]+\.json")
PHASES = {
    "backend-build": ("source-export", "builder-preflight", "buildkit", "archive-metadata", "maintenance"),
    "stage": ("artifact-validation", "preflight", "upload", "load-stage"),
    "manual-check": (*BACKEND_EVIDENCE, "candidate-acceptance"),
}
INVALID = (ValueError, KeyError, TypeError, AttributeError, OSError, OverflowError, RecursionError)


def require(test):
    if not test:
        raise ValueError("invalid backend record")


def validate(row, filename):
    kind, identity = row["kind"], row["identity"]
    require(row["format_version"] == 1 and (row["release_id"], kind) == filename.groups())
    require(isinstance(identity, dict) and isinstance(row["phases"], list))
    require(SHA.fullmatch(row["source_sha"]) and row["release_id"].endswith("-" + row["source_sha"][:9]))
    digest = identity.get("archive_sha256")
    require(DIGEST.fullmatch(digest) if digest is not None else row["result"] != "passed")
    if "archive_bytes" in identity:
        require(re.fullmatch(r"[1-9][0-9]{0,18}", str(identity["archive_bytes"])))
    if "target_slot" in identity:
        require(identity["target_slot"] in ("blue", "green"))
    if "rollout_id" in identity:
        require(LABEL.fullmatch(identity["rollout_id"]) and "target_slot" in identity)
    phases = row["phases"]
    names = [p["name"] for p in phases]
    if kind == "manual-check":
        require(len(names) == 1 and names[0] in PHASES[kind])
    else:
        require(tuple(names) == PHASES[kind][:len(names)])
        if row["result"] == "passed":
            require(len(names) >= 4)
    start = timestamp(row["started_at"])
    previous = start
    for item in [row, *phases]:
        result = item["result"]
        require(result in ("passed", "failed", "running"))
        when = timestamp(item["started_at"])
        require(when >= previous)
        if result == "running":
            require(row["result"] == "running" and item["finished_at"] is None)
            require(item is row or item["duration_seconds"] is None)
        else:
            end = timestamp(item["finished_at"])
            require(end >= when)
            if item is not row:
                previous = end
                require(row["result"] == "running" or item["finished_at"] <= row["finished_at"])
            require(type(item["exit_code"]) is int and 0 <= item["exit_code"] <= 255
                    and (item["exit_code"] == 0) == (result == "passed"))
        if item is not row and result != "running":
            seconds = item["duration_seconds"]
            require(type(seconds) in (int, float) and math.isfinite(seconds) and seconds >= 0)
            if row["result"] == "passed":
                require(result == "passed")


def records(root, version, limit):
    groups = defaultdict(list)
    skipped = 0
    if root.is_symlink():
        raise ValueError("unsafe directory")
    if not root.exists():
        return [], 0
    for path in root.iterdir():
        match = RECORD.fullmatch(path.name)
        if not match or (version and match[1] != version):
            continue
        try:
            row = document(path)
            validate(row, match)
        except INVALID:
            skipped += 1
            continue
        row["path"] = path
        groups[row["release_id"]].append(row)
    selected = []
    for rows in groups.values():
        rows.sort(key=lambda r: (r["started_at"], r["finished_at"] or "", r["path"].name))
        if not version and any(r["identity"].get("frontend_mode", "external") != "external"
                               or any(p["name"] == "maintenance" for p in r["phases"]) for r in rows):
            continue
        selected.append(rows)
    selected.sort(key=lambda rows: (rows[-1]["started_at"], rows[-1]["release_id"]), reverse=True)
    return selected[:limit], skipped


def summarize(groups):
    metrics = defaultdict(list)
    failures, running = Counter(), Counter()
    failed_versions = Counter()
    slow = []
    repeated = conflicts = 0
    for rows in groups:
        failed = [r["phases"][-1]["name"] if r["phases"] else r["kind"]
                  for r in rows if r["result"] == "failed"]
        failures.update(failed)
        failed_versions.update(set(failed))
        running.update(r["kind"] for r in rows if r["result"] == "running")
        if len({(r["source_sha"], r["identity"]["archive_sha256"]) for r in rows
                if "archive_sha256" in r["identity"]}) > 1:
            conflicts += 1
            continue
        first = {}
        for row in rows:
            kind = row["kind"]
            if row["result"] != "passed" or kind == "manual-check":
                continue
            if kind in first:
                repeated += 1
                continue
            first[kind] = row
            metrics[kind].append((timestamp(row["finished_at"]) - timestamp(row["started_at"])).total_seconds())
            for phase in row["phases"]:
                seconds = phase["duration_seconds"]
                metrics[phase["name"]].append(seconds)
                if phase["name"] == "upload":
                    if seconds > 300:
                        slow.append(row["release_id"])
                    if seconds and "archive_bytes" in row["identity"]:
                        metrics["upload_MiB/s"].append(int(row["identity"]["archive_bytes"]) / 2**20 / seconds)
        if "backend-build" in first and "stage" in first:
            build, stage = first["backend-build"], first["stage"]
            if build["finished_at"] <= stage["started_at"]:
                metrics["build-to-stage"].append((timestamp(stage["finished_at"]) -
                                                  timestamp(build["started_at"])).total_seconds())
    return dict(metrics={key: dict(n=len(values), median=round(median(values), 3),
                                  p90=round(sorted(values)[math.ceil(.9 * len(values)) - 1], 3))
                         for key, values in metrics.items()},
                failures=failures, failed_versions=failed_versions, running=running, repeated_successes=repeated,
                conflicting_releases=conflicts, uploads_over_300s=slow)


def receipts(row):
    """Inspect only the fixed files linked by this invocation. Never print logs."""
    identity = row["identity"]
    directory = identity.get("evidence_directory")
    if directory is None:
        return {}, "no-evidence"
    require(re.fullmatch(re.escape(row["release_id"]) + r"\.evidence\.[A-Za-z0-9_-]+", directory))
    folder = row["path"].parent / directory
    require(not folder.is_symlink() and folder.is_dir())
    files = {}
    diagnosis = "unknown"
    for role in ("preflight", "stage", "candidate-status"):
        for suffix in ("stdout", "stderr"):
            name = role + "." + suffix
            path = folder / name
            if not os.path.lexists(path):
                continue
            raw = read_file(path)
            if not raw.strip():
                continue
            files[name] = hashlib.sha256(raw).hexdigest()
            if name == "preflight.stderr":
                if re.search(rb"(?im)^(?:ssh: |kex_exchange_identification: |.*Permission denied \(publickey)", raw):
                    diagnosis = "ssh"
                elif b"does not match approved SHA" in raw:
                    diagnosis = "pin"
            if suffix == "stderr":
                continue
            fields = protocol_fields(raw)
            if role == "preflight":
                require(SHA.fullmatch(identity["infra_sha"]) and identity["deployment_protocol"] == "router-v3-staged"
                        and identity["schema_contract"] in ("bridge", "feature"))
                expected = {"KKAI_PREFLIGHT_RESULT": "ready", "KKAI_INFRA_SHA": identity["infra_sha"],
                            "KKAI_DEPLOYMENT_PROTOCOL": identity["deployment_protocol"],
                            "KKAI_SCHEMA_CONTRACT": identity["schema_contract"],
                            "KKAI_FRONTEND_MODE": identity["frontend_mode"]}
                if not all(fields.get(key) == value for key, value in expected.items()):
                    diagnosis = "contract"
            else:
                if role == "candidate-status" and fields.get("KKAI_CANDIDATE_STATUS") == "none":
                    continue
                require(fields.get("KKAI_CANDIDATE_VERSION") == row["release_id"])
                slot = fields.get("KKAI_CANDIDATE_SLOT")
                require(slot in ("blue", "green") and slot == identity.get("target_slot", slot))
                if role == "stage":
                    require(fields.get("KKAI_CANDIDATE_STAGE_RESULT") == "staged"
                            and fields.get("KKAI_CANDIDATE_FRONTEND_MODE") == identity["frontend_mode"])
    if row["result"] == "passed":
        require("preflight.stdout" in files and "stage.stdout" in files and diagnosis == "unknown"
                and "target_slot" in identity)
        diagnosis = "matched"
    return files, diagnosis


ADVICE = {
    "no-evidence": "缺少关联回执，无法归因。核对本次预检原始记录",
    "ssh": "发现 SSH 错误线索，核对本机网络、私有路由与认证",
    "pin": "核对本地 pin 与已安装控制器身份，禁止绕过版本校验",
    "contract": "核对预检结果、控制器版本、协议、schema 与前端模式",
    "unknown": "预检原因未明，核对本次预检输出，勿推断为网络故障",
    "invalid": "回执缺失、格式异常或身份冲突，隔离本次记录并人工核对",
    "artifact-validation": "核对原始 metadata、归档摘要和来源，勿上传不匹配的产物",
    "upload": "核对传输结果和原归档摘要，勿盲目重传",
    "backend-build": "核对构建环境、锁和失败阶段，确认是否已有同提交产物",
    "uncertain": "远端结果待确认。获授权后用原始坐标只读核对官方状态，禁止自动重放",
}


def inspect_attempts(rows):
    attempts = []
    for row in rows:
        phase = row["phases"][-1]["name"] if row["phases"] else row["kind"]
        item = dict(record=row["path"].name, phase=phase, result=row["result"], started_at=row["started_at"],
                    finished_at=row["finished_at"], durations={p["name"]: p["duration_seconds"] for p in row["phases"]})
        reason = None
        if row["kind"] == "stage":
            try:
                item["files"], reason = receipts(row)
                if item["files"]:
                    item["directory"] = row["identity"]["evidence_directory"]
            except INVALID:
                reason = "invalid"
            item["receipt_check"] = reason
        if row["result"] != "passed":
            if row["kind"] == "backend-build":
                reason = "backend-build"
            elif phase != "preflight":
                reason = phase if phase in ("upload", "artifact-validation") else "uncertain"
            item["advice"] = ADVICE.get(reason, ADVICE["uncertain"])
        elif reason == "invalid":
            item["advice"] = ADVICE[reason]
        attempts.append(item)
    return attempts


def doctor(metadata, groups, root):
    plan = import_module("release-plan")
    head = plan.git("rev-parse", "HEAD").decode().strip()
    try:
        pin = contract(plan.CONTRACT)
    except INVALID:
        pin = None
    local = plan.preflight(head, {"backend"}, pin)
    problems = local["problems"]
    for tool in ("ssh", "scp"):
        if not shutil.which(tool):
            problems.append("缺少命令 " + tool)
    if metadata:
        if metadata["source_sha"] != head:
            problems.append("指定产物的源码提交与当前 HEAD 不同")
        if metadata.get("release_purpose", "application") != "application":
            problems.append("专用准备产物不能用于普通 stage")
        if metadata.get("frontend_mode") != "external" or metadata.get("platform") != "linux/amd64":
            problems.append("普通发布需要 external 和 linux/amd64")
        if metadata.get("schema_contract") not in ("bridge", "feature"):
            problems.append("缺少有效的 schema 契约声明")
        version = metadata["version"]
        if metadata.get("image_tag") != "kkai-newapi-manual:" + version or metadata.get("archive") != version + ".tar":
            problems.append("镜像标签或归档名称与版本不匹配")
        else:
            try:
                fd = os.open(root / metadata["archive"], os.O_RDONLY | os.O_NOFOLLOW | os.O_NONBLOCK)
                with os.fdopen(fd, "rb") as archive:
                    require(stat.S_ISREG(os.fstat(fd).st_mode))
                    digest = hashlib.sha256()
                    for block in iter(lambda: archive.read(1024 * 1024), b""):
                        digest.update(block)
                    require(digest.hexdigest() == metadata["archive_sha256"])
                local["notes"].append("归档摘要与 metadata 一致")
            except (ValueError, OSError):
                problems.append("归档缺失、不可读或摘要不匹配。核对历史清理记录，勿自动重建")
    local["notes"].append("现场还需核实实时数据库契约、候选和回滚状态")
    attempts = inspect_attempts([r for group in groups for r in group])
    return dict(local=local, findings=[a for a in attempts if "advice" in a])


def report(args, metadata, rows, skipped):
    args.record = [row["path"] for row in rows]
    result = release_report(args)
    attempts = inspect_attempts(rows)
    result["attempts"] = attempts
    if not any(row["kind"] == "backend-build" for row in rows):
        result["missing"].append("构建计时记录")
    if not any(row["kind"] == "stage" for row in rows):
        result["missing"].append("stage 计时记录")
    if len({r["target_slot"] for r in result["records"] if r["target_slot"]}) > 1 or len(
            {r["rollout_id"] for r in result["records"] if r["rollout_id"]}) > 1:
        result["issues"].append("存在不同槽位或 rollout，须按原始坐标分别复核")
    for row in rows:
        if row["kind"] != "manual-check" and any(
                key in metadata and row["identity"].get(key) != metadata[key]
                for key in ("schema_contract", "frontend_mode")):
            result["issues"].append("计时记录与 metadata 的契约或模式不匹配")
            break
    if skipped:
        result["issues"].append("存在损坏或不完整的关联记录")
    for item in attempts:
        if item.get("receipt_check") == "invalid":
            result["issues"].append(item["record"] + " 回执异常")
    if result["issues"] or result["missing"]:
        result["evidence_completeness"] = "incomplete"
    return result


def display(data):
    print(f"后端发布 · 本地只读 | {data['releases']} 个版本 | 扫描时跳过异常记录 {data['skipped']} 条")
    if "metrics" in data:
        print(f"{'phase':22} {'n':>4} {'median':>10} {'P90':>10}  (秒，上传速率除外)")
        for key, metric in data["metrics"].items():
            print(f"{key:22} {metric['n']:4} {metric['median']:10.3f} {metric['p90']:10.3f}")
        print("失败尝试", dict(data["failures"]), "影响版本数", dict(data["failed_versions"]))
        print("未结束", dict(data["running"]))
        print("重复成功", data["repeated_successes"], "身份冲突", data["conflicting_releases"])
        print("上传超过 300 秒", len(data["uploads_over_300s"]))
        for version in data["uploads_over_300s"]:
            print("-", version)
    elif "local" in data:
        local = data["local"]
        print(local["branch"], "本地异常", len(local["problems"]), "待升级", len(local["pending"]))
        for step in local["pending"]:
            print("- 待升级", step)
        for message in local["problems"] + local["notes"]:
            print("-", message)
        for advice, count in Counter(a["advice"] for a in data["findings"]).items():
            print(f"- 历史记录 {count} 次 · {advice}")
    elif "index" in data:
        print("用 make backend-report METADATA=精确文件路径 查看单次报告")
        for item in data["index"]:
            print(item["version"], dict(item["results"]))
    else:
        print(data["release_id"], data["evidence_completeness"], "仍需人工复核")
        for item in data["attempts"]:
            print("-", item["record"], item["phase"], item["result"], item.get("receipt_check", ""))
            if item.get("files"):
                print("  回执", ", ".join(item["files"]))
            if item.get("advice"):
                print(" ", item["advice"])
        print("已索引", ", ".join(data["evidence"]) or "无")
        print("待补索引或证据", ", ".join(data["missing"]) or "无")
        for issue in data["issues"]:
            print("-", issue)
        print("错误归因", data["attribution"], "回退", data["rollback"], "清理", data["cleanup"])
    print("仅供复核，不代表上线通过。")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("action", choices=("stats", "doctor", "report"))
    parser.add_argument("--metadata", type=Path, default=os.getenv("METADATA") or None)
    parser.add_argument("--review", type=Path, default=os.getenv("REVIEW") or None)
    parser.add_argument("--limit", type=int, default=os.getenv("LIMIT", "20"))
    parser.add_argument("--format", default=os.getenv("FORMAT", "text"))
    args = parser.parse_args()
    if args.limit < 1 or args.format not in ("text", "json"):
        parser.error("LIMIT 应为正整数，FORMAT 支持 text 或 json")
    if args.review and (not args.metadata or args.action != "report"):
        parser.error("REVIEW 仅用于带 METADATA 的 backend-report")
    metadata = document(args.metadata) if args.metadata else None
    version = None
    if metadata is not None:
        version = metadata["version"]
        require(metadata.get("artifact") != "new-api-frontend" and re.fullmatch(VERSION, version)
                and SHA.fullmatch(metadata["source_sha"]) and version.endswith("-" + metadata["source_sha"][:9])
                and DIGEST.fullmatch(metadata["archive_sha256"]))
    root = args.metadata.parent if args.metadata else Path(os.getenv("RELEASE_DIR") or ".local-releases")
    if not root.is_dir() and (root.exists() or os.getenv("RELEASE_DIR")):
        parser.error("请指定可读的本地记录目录")
    groups, skipped = records(root, version, args.limit)
    rows = groups[0] if groups else []
    if metadata:
        for row in rows:
            if (row["source_sha"] != metadata["source_sha"] or
                    row["identity"].get("archive_sha256") != metadata["archive_sha256"]):
                parser.error("同版本记录与指定产物身份不符或缺少摘要，请独立核对")
    if args.action == "stats":
        result = summarize(groups)
    elif args.action == "doctor":
        result = doctor(metadata, groups, root)
    elif metadata:
        result = report(args, metadata, rows, skipped)
    else:
        result = dict(index=[dict(version=g[0]["release_id"], results=Counter(r["result"] for r in g))
                             for g in groups])
    result.update(releases=len(groups), skipped=skipped, assessment="review_required")
    if args.format == "json":
        print(json.dumps(result, ensure_ascii=False, indent=2, allow_nan=False))
    else:
        display(result)


if __name__ == "__main__":
    try:
        main()
    except subprocess.SubprocessError:
        sys.exit("无法核对本地 Git 提交或工作区")
    except INVALID:
        sys.exit("后端记录、证据或身份校验失败，请检查精确输入文件")
