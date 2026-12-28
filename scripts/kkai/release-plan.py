#!/usr/bin/env python3
"""Read local Git and build inputs for a release preview. No release actions."""

import argparse
import json
import os
from pathlib import Path
import re
import shutil
import subprocess
import sys

sys.dont_write_bytecode = True
from release_common import controller_prerequisite
from release_review import SCOPES, SHA, contract, document, release_plan


SCRIPTS = Path("scripts/kkai")
CONTRACT = SCRIPTS / "manual-deployment-contract.env"
LABELS = {"frontend": "纯前端", "backend": "后端", "combined": "前后端联合",
          "documentation": "仅文档", "infrastructure": "专用流程复核", "none": "没有差异",
          "tooling": "工具或测试", "unknown": "待核实"}
FEATURES = {"academy": "AI 学院（阅读与发布后台）", "image-studio": "图片工作室",
            "video-studio": "视频工作室", "wallet": "钱包", "keys": "令牌管理"}
LEGAL = {"LICENSE", "NOTICE", "THIRD-PARTY-LICENSES.md"}


def git(*args, cwd="."):
    return subprocess.check_output(
        ["git", "--no-optional-locks", "-c", "core.fsmonitor=false", *args], cwd=cwd,
        env=dict(os.environ, GIT_NO_LAZY_FETCH="1", GIT_ALLOW_PROTOCOL="",
                 GIT_NO_REPLACE_OBJECTS="1", GIT_TERMINAL_PROMPT="0"),
        stderr=subprocess.DEVNULL, timeout=20,
    )


def changes(base, target):
    # Show both sides of moves across component boundaries, including deletions.
    revisions = [base, target] if base else ["--root", target]
    raw = git("diff-tree", "-r", "--no-commit-id", "--name-status", "-z",
              "--no-renames", "--no-ext-diff", "--no-textconv", *revisions, "--")
    fields = raw.decode("utf-8").split("\0")[:-1]
    return dict(zip(fields[1::2], fields[::2]))


def component(path):
    if path in LEGAL:
        return "both"
    if path in ("docs/kkai/upstream-baseline.env", "web/classic/package.json"):
        return "frontend"
    if path.startswith(("docs/", "docs-site/")) or path.endswith(".md"):
        return "documentation"
    if path.endswith(("_test.go", ".test.ts", ".test.tsx", ".spec.ts", ".spec.tsx")):
        return "tooling"
    if path.startswith("web/classic/"):
        return "tooling"
    if path.startswith("web/"):
        return "frontend"
    if path.startswith(("pkg/kkaimigrate/", "cmd/kkai-migrate/", "cmd/kkai-credit-migrate/")) or path.endswith(".sql"):
        return "schema"
    if path.startswith("build/kkai-image/") or path == ".dockerignore":
        return "backend"
    if path == str(CONTRACT) or path.startswith((".github/workflows/", "docker-compose", "Dockerfile")):
        return "infrastructure"
    if path.startswith(("scripts/", ".agents/")) or path in ("makefile", ".gitignore"):
        return "tooling"
    if path.endswith((".go", "go.mod", "go.sum")) or path.startswith((
            "common/", "controller/", "i18n/", "model/", "plugins/", "pluginkit/", "third_party/")):
        return "backend"
    return "unknown"


def feature(path):
    normalized = path.lower().replace("_", "-")
    for key, title in FEATURES.items():
        if re.search(r"(?:^|[/.-])" + key + r"(?:[/.-]|$)", normalized):
            return title
    match = re.match(r"web/default/src/features/([a-z0-9-]+)/", normalized)
    return match[1] if match else None


def impact(files):
    modules = set()
    shared = []
    for path in files:
        if component(path) in ("documentation", "tooling", "infrastructure"):
            continue
        name = feature(path)
        if name:
            modules.add(name)
        if path.startswith("web/default/src/") and not path.startswith("web/default/src/features/") and not name:
            shared.append(path)
    return {"workflows": sorted(modules), "shared_ui": sorted(shared),
            "deleted": sorted(path for path, status in files.items() if status == "D")}


def analyze(head, frontend, backend):
    parent = git("rev-list", "--parents", "-n", "1", head).decode().split()[1:2]
    fallback = parent[0] if parent else None
    bases = {"frontend": frontend or fallback, "backend": backend or fallback}
    diffs = {base: changes(base, head) for base in set(bases.values())}
    files, kinds, flags = {}, set(), set()
    for side, base in bases.items():
        for path, status in diffs[base].items():
            kind = component(path)
            if side == "frontend" and kind in ("backend", "schema"):
                continue
            if side == "backend" and kind == "frontend":
                continue
            files[path] = status
            kinds.add(side if kind == "both" else kind)
            if kind == "schema" or (kind == "backend" and (path.startswith("model/") or "migration" in path)):
                flags.add("数据库模型或迁移有变更，核对 schema、摘要及扩展回执，迁移须单独授权")
            if kind == "infrastructure":
                flags.add("控制器 pin 或基础设施配置有差异，单独复核适用性和已安装版本")
            if kind in ("frontend", "backend") and (path.startswith(("router/", "controller/", "dto/", "middleware/"))
                    or "console-contract" in path or "console_contract" in path or path.endswith("/api.ts")):
                flags.add("核对前后端 API、能力声明和回退版本兼容性")
            if path.startswith(("build/", "scripts/kkai/", ".github/", "web/classic/")) or path.endswith(
                    ("package.json", "bun.lock", "go.mod", "go.sum", "upstream-baseline.env", "rsbuild.config.ts")) or path in ("makefile", ".dockerignore"):
                flags.add("核对构建、依赖或发布工具变更")
            if path.startswith("web/classic/"):
                flags.add("Classic 仅用于本地兼容性检查")
            if kind == "unknown":
                flags.add("存在未分类路径，人工确认发布范围")
    if kinds & {"schema", "unknown"}:
        scope = "infrastructure"
    elif {"frontend", "backend"} <= kinds:
        scope = "combined"
    else:
        scope = next((k for k in ("frontend", "backend", "infrastructure", "tooling", "documentation") if k in kinds), "none")
    return scope, bases, files, sorted(flags), kinds


def builder_check(problems, notes):
    # Read descriptors only. Even buildx inspect can contact a remote builder.
    docker = Path(os.getenv("DOCKER_CONFIG") or Path.home() / ".docker")
    buildx = Path(os.getenv("BUILDX_CONFIG") or docker / "buildx")
    name = os.getenv("BUILDX_BUILDER") or "kkai-mirror-builder"
    if name != "kkai-mirror-builder":
        problems.append("BUILDX_BUILDER 未选用 kkai-mirror-builder")
        return
    if not any(os.access(path / "docker-buildx", os.X_OK) for path in (
            docker / "cli-plugins", Path("/usr/local/lib/docker/cli-plugins"), Path("/usr/libexec/docker/cli-plugins"))):
        notes.append("常用目录未找到 Buildx 插件，需核实实际安装路径")
    try:
        config = document(buildx / "instances" / name)
        if config["Name"] != name or config["Driver"] != "docker-container" or len(config["Nodes"]) != 1:
            problems.append("Buildx 应为单节点 docker-container")
            return
        endpoint = config["Nodes"][0]["Endpoint"]
        if endpoint == "default":
            endpoint = os.getenv("DOCKER_HOST") or "unix:///var/run/docker.sock"
        elif "://" not in endpoint:
            contexts = (document(path) for path in (docker / "contexts/meta").glob("*/meta.json"))
            endpoint = next(c["Endpoints"]["docker"]["Host"] for c in contexts if c["Name"] == endpoint)
        if not endpoint.startswith("unix:///"):
            problems.append("Buildx 端点不是本机 Unix 套接字，未连接")
        elif not Path(endpoint[7:]).is_socket():
            problems.append("本机 Docker 套接字不可用")
        else:
            notes.append("kkai-mirror-builder 单节点配置和本地套接字存在")
    except (OSError, ValueError, KeyError, TypeError, AttributeError, StopIteration):
        problems.append("无法从本机配置确认 Buildx 构建器或上下文")
    notes.append("未连接 Docker，BuildKit 运行状态和 linux/amd64 支持仍需正式构建时复核")


def preflight(head, sides, pin):
    branch = git("branch", "--show-current").decode().strip()
    dirty = bool(git("status", "--porcelain=v1", "-z", "--untracked-files=all"))
    problems, notes, pending = [], [], []
    if branch != "production/kkrich":
        problems.append("当前分支不是 production/kkrich")
    if dirty:
        problems.append("工作区有未提交改动，分析只包含 HEAD")
    git("cat-file", "-e", head + "^{tree}")
    if not pin:
        problems.append("本地控制器合约缺失或无效")
    elif sides:
        infra = Path("../kkai-infra")
        try:
            if Path(git("rev-parse", "--show-toplevel", cwd=infra).decode().strip()) != infra.resolve():
                raise ValueError
            git("cat-file", "-e", pin["KKAI_INFRA_SHA"] + "^{commit}", cwd=infra)
            upgrade = controller_prerequisite(infra, pin["KKAI_INFRA_SHA"], "backend" in sides)
            if upgrade:
                pending.append(upgrade)
        except (OSError, subprocess.SubprocessError):
            problems.append("同级 infra 仓库或指定控制器提交不可读")
        except (RuntimeError, ValueError) as exc:
            problems.append(str(exc) or "同级 infra 仓库无效")
        notes.append("现场待核实已安装控制器和实际运行状态，本地检查无法确认")
    space = shutil.disk_usage(".local-releases" if Path(".local-releases").is_dir() else ".").free
    notes.append(f"默认产物盘可用 {space / 2**30:.1f} GiB，需预留临时目录和归档空间")
    if not space:
        problems.append("产物盘没有可用空间")
    tools = set()
    inputs = set()
    scripts = {"build-manual-release.sh", "deploy-manual-release.sh"}
    tmp = Path(os.getenv("TMPDIR") or "/tmp")
    if sides:
        tools.update(("jq", "tar", "mktemp"))
        inputs.update(LEGAL | {"scripts/kkai/release-record.py", "scripts/kkai/release-record.sh",
                               "scripts/kkai/release_review.py"})
        if not (shutil.which("sha256sum") or shutil.which("shasum")):
            problems.append("未找到 SHA-256 命令")
    if "frontend" in sides:
        scripts.add("frontend-build-release.sh")
        inputs.update(("web/bun.lock", "web/package.json", "web/default/package.json",
                       "web/default/console-contract.json", "scripts/kkai/frontend-manifest.py",
                       "scripts/kkai/frontend-build-release-package.sh"))
        lock = Path(os.getenv("KKAI_FRONTEND_LOCK_DIR") or tmp / "kkai-newapi-frontend-build.lock")
        if os.path.lexists(lock):
            problems.append("前端构建锁已存在")
        try:
            baseline = git("show", head + ":docs/kkai/upstream-baseline.env").decode()
            expected = re.findall(r"^KKAI_BUN_VERSION=([0-9]+\.[0-9]+\.[0-9]+)$", baseline, re.M)
            version = subprocess.check_output([os.getenv("KKAI_FRONTEND_BUN_BIN") or "bun", "--version"],
                                              stderr=subprocess.DEVNULL, timeout=5).decode().strip()
            if expected != [version]:
                problems.append("Bun 与目标提交固定版本不符或版本声明无效")
            else:
                notes.append(f"Bun {version} 与目标提交一致")
        except (OSError, ValueError, subprocess.SubprocessError):
            problems.append("无法核对 Bun 版本和源码版本声明")
    if "backend" in sides:
        media_inputs = os.getenv("KKAI_SKYDIVE_BUILD_INPUTS")
        if not media_inputs:
            notes.append("本次构建不含 Skydive 媒体组件。先核对现役槽继承策略，需保留媒体能力时设置 KKAI_SKYDIVE_BUILD_INPUTS")
        elif not Path(media_inputs).is_absolute() or not Path(media_inputs).is_dir():
            problems.append("KKAI_SKYDIVE_BUILD_INPUTS 必须指向本机私有输入目录的绝对路径")
        else:
            notes.append("已选择 Skydive 媒体构建，构建时校验固定输入，发布前核对 lease-v1 和现役槽策略")
        tools.update(("docker", "go"))
        inputs.update(("go.mod", "go.sum", "common/console_contract.json", "build/kkai-image/Dockerfile"))
        if os.path.lexists(tmp / "kkai-newapi-manual-build.lock"):
            problems.append("后端构建锁已存在")
        builder_check(problems, notes)
    for name in sorted(tools):
        if not shutil.which(name):
            problems.append(f"缺少命令 {name}")
    for name in sorted(scripts):
        path = SCRIPTS / name
        if not path.is_file() or not os.access(path, os.X_OK):
            problems.append(f"缺少可执行脚本 {path}")
    for name in sorted(inputs):
        if not Path(name).is_file():
            problems.append(f"缺少输入文件 {name}")
    return {"branch": branch, "clean": not dirty, "problems": problems, "pending": pending, "notes": notes}


def build(args):
    if Path(git("rev-parse", "--show-toplevel").decode().strip()) != Path.cwd():
        raise ValueError("请在应用仓库根目录运行")
    head = git("rev-parse", "HEAD").decode().strip()
    for sha in (args.frontend_base, args.backend_base, args.rollback_to):
        if sha is not None and (not SHA.fullmatch(sha) or git("cat-file", "-t", sha) != b"commit\n"):
            raise ValueError("基线和回退目标必须为本地可读的完整 40 位提交 SHA")
    scope, bases, files, flags, kinds = analyze(head, args.frontend_base, args.backend_base)
    preview = not (args.frontend_base and args.backend_base)
    sides = kinds & {"frontend", "backend"}
    if "schema" in kinds:
        sides.add("backend")
    if preview and scope != "documentation":
        sides.update(("frontend", "backend"))
    try:
        pin = contract(CONTRACT)
    except (OSError, ValueError):
        pin = None
    local = preflight(head, sides, pin)
    affected = impact(files)
    keep = sorted(set(FEATURES.values()) - set(affected["workflows"]))
    rollback = None
    if args.rollback_to:
        origin = args.frontend_base or head
        reverted = {p: s for p, s in changes(origin, args.rollback_to).items()
                    if component(p) in ("frontend", "both")}
        rollback = {"from": origin, "to": args.rollback_to, "files": reverted, **impact(reverted)}
    checks = ["git diff --check " + base + " " + head for base in sorted(set(bases.values()) - {None, head})]
    if any(p.startswith(("scripts/kkai/frontend-", "web/bun.lock")) for p in files):
        checks.append("bash scripts/kkai/frontend-build-release_test.sh")
    if any(p.startswith("scripts/kkai/frontend_") for p in files):
        checks.append("python3 -B scripts/kkai/frontend_release_test.py -v")
    if any(p.startswith(("scripts/kkai/release-plan", "scripts/kkai/release_review")) for p in files):
        checks.append("python3 scripts/kkai/release-plan_test.py -v")
    if any(p.startswith(("scripts/kkai/release-review", "scripts/kkai/release_review")) for p in files):
        checks.append("python3 scripts/kkai/release-review_test.py -v")
    if any(p.startswith(("scripts/kkai/backend_review", "scripts/kkai/release_review", "scripts/kkai/release-plan")) for p in files):
        checks.append("python3 -B scripts/kkai/backend_review_test.py -v")
    if any(p.startswith(("scripts/kkai/backend_release", "scripts/kkai/backend_live", "scripts/kkai/backend_preview")) for p in files):
        checks.append("python3 -B scripts/kkai/backend_release_test.py -v")
    if any(p.startswith(("scripts/kkai/release_timing", "scripts/kkai/release_common")) for p in files):
        checks.append("python3 -B scripts/kkai/release_timing_test.py -v")
    if "frontend" in kinds:
        checks.append("定向验证受影响页面、导航、桌面与手机布局、浅色与深色主题")
    if kinds & {"backend", "schema"}:
        checks.append("验证受影响 Go 包与直接依赖方，核对 API 和数据兼容性")
    plan = None
    if not preview and pin and scope in SCOPES:
        plan = release_plan(argparse.Namespace(
            source_sha=head, scope=scope, backend_source_sha=args.backend_base,
            frontend_source_sha=args.frontend_base, frontend_format=args.frontend_format,
            schema_contract=None, workflow=affected["workflows"],
            check=checks, contract=CONTRACT))
    if git("rev-parse", "HEAD").decode().strip() != head:
        raise ValueError("分析期间 HEAD 已变化，请重新生成")
    return {"assessment": "planning_only", "source_sha": head, "scope": "unknown" if preview else scope,
            "comparison_scope": scope, "comparison_bases": bases,
            "fallback_sides": [s for s in bases if getattr(args, s + "_base") is None],
            "files": files, "flags": flags, **affected, "retention_checklist": keep,
            "rollback_preview": rollback, "preflight": local, "local_contract": pin,
            "checks": checks, "plan": plan}


def display(result):
    local = result["preflight"]
    state = "干净" if local["clean"] else "有未提交改动"
    print(f"本地发布计划 · 仅供复核    {local['branch'] or '分离 HEAD'} · {state}")
    print("目标提交", result["source_sha"])
    for side, title in (("frontend", "前端"), ("backend", "后端")):
        source = "本地预览" if side in result["fallback_sides"] else "手工指定"
        print(f"{title}基线", result["comparison_bases"][side] or "初始提交前", source)
    if result["fallback_sides"]:
        print("发布范围待核实。用 FRONTEND_BASE 和 BACKEND_BASE 分别传入完整 SHA。")
    if result["local_contract"]:
        pin = result["local_contract"]
        print("本地控制器合约", pin["KKAI_INFRA_SHA"], pin["KKAI_DEPLOYMENT_PROTOCOL"])
    scope = result["comparison_scope"]
    print("差异分类", LABELS[scope], f"（{len(result['files'])} 个文件）")
    paths = sorted(result["files"], key=lambda path: component(path) in ("tooling", "documentation"))
    for path in paths[:12]:
        status = result["files"][path]
        print(" ", status, ascii(path) if not path.isprintable() else path)
    if len(result["files"]) > 12:
        print("  其余路径见 PLAN_FORMAT=json")
    if result["workflows"]:
        print("影响线索", "、".join(result["workflows"]))
    if result["shared_ui"]:
        print("含共享前端文件，复核路由、导航及跨页面影响")
    if result["retention_checklist"] and (result["rollback_preview"] or scope in ("frontend", "combined")):
        print("建议保留并核对", "、".join(result["retention_checklist"]))
    rollback = result["rollback_preview"]
    if rollback:
        print("整包前端回退预览", rollback["from"], "→", rollback["to"])
        print("可能受影响", "、".join(rollback["workflows"]) or "需人工核对", f"（{len(rollback['files'])} 个文件）")
        for path in rollback["deleted"]:
            print("  将移除", repr(path))
        if rollback["shared_ui"]:
            print("  共享前端文件也会改变")
        print("仅恢复指定页面时，选择性恢复源码再发布，逐项核对保留功能。")
    for line in result["flags"] + local["notes"]:
        print("·", line)
    for step in local["pending"]:
        print("待升级", step)
    for problem in local["problems"]:
        print("! 本地预检", problem)
    if not local["problems"] and not local["pending"]:
        print("本地静态预检未发现阻断项。")
    for check in result["checks"]:
        print("建议检查", check)
    if result["scope"] in ("backend", "combined"):
        print("后端先核实实时 schema 和契约，显式选择 external，校验镜像后分阶段上线。")
        print("候选验收 → 10% / 50% / 100% 各至少 120 秒 → 晋级 → 即时与延迟复核、错误归因。")
    if result["scope"] in ("frontend", "combined"):
        fmt = result["plan"]["baselines"]["frontend_format"] if result["plan"] else None
        print({1: "前端格式 1 按手册 20 核对精确配对，保留独立安装证据。",
               2: "前端格式 2 按手册 21 核对 API 和能力，独立构建 → prepare → activate → 公网资源验收。"
               }.get(fmt, "前端格式待确认，按手册 20 或 21 核对配对或 API 兼容性。"))
    if result["scope"] == "combined":
        print("按 API 兼容性确定前后端顺序，分别验收。")
    if scope not in ("documentation", "none", "tooling"):
        print("发布前仍需核对现场基线、控制器、API 兼容性及回滚条件。")
    if result["scope"] in ("frontend", "backend", "combined"):
        print("技术验收后核对回滚资产和清理记录，业务流程默认由用户自验。")
    print("仅分析已提交源码，未执行构建或生产操作。")


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--frontend-base", default=os.getenv("FRONTEND_BASE"))
    parser.add_argument("--backend-base", default=os.getenv("BACKEND_BASE"))
    parser.add_argument("--rollback-to", default=os.getenv("ROLLBACK_TO"))
    parser.add_argument("--frontend-format", type=int, default=os.getenv("FRONTEND_FORMAT"))
    parser.add_argument("--format", default=os.getenv("PLAN_FORMAT", "text"))
    args = parser.parse_args()
    if args.frontend_format not in (None, 1, 2) or args.format not in ("text", "json"):
        parser.error("FRONTEND_FORMAT 仅支持 1 或 2，PLAN_FORMAT 仅支持 text 或 json")
    try:
        result = build(args)
        if args.format == "json":
            print(json.dumps(result, ensure_ascii=False, indent=2))
        else:
            display(result)
    except (OSError, subprocess.SubprocessError):
        sys.exit("无法读取本地仓库或指定提交，请核对 Git、完整 SHA 和本地对象。")
    except ValueError as exc:
        sys.exit(str(exc))
