#!/usr/bin/env python3
"""Bind one local schema-transition artifact; never stage or migrate it."""

import argparse
import hashlib
import json
import os
from pathlib import Path
import re
import subprocess
import sys
import tarfile

ROOT = Path(__file__).resolve().parents[2]
PG_V9_DIGEST = "sha256:4e65c4c6c49ad3ce1d87e3a144df3b0a57a3f408f3323226dd81b6b7a16972c1"
SCHEMA_CONTRACT = {
    "runtime_min_version": 9,
    "runtime_max_version": 9,
    "migration_target_version": 9,
    "migration_kind": "none",
    "migration_set_digest": PG_V9_DIGEST,
    "compatible_prefixes": {"9": PG_V9_DIGEST},
    "schema_management": "external",
}
PG_V12_DIGEST = "sha256:ab50914ae132abdb57d3604e7aa0936f83b96299f2b70501a8615242ddeec1dd"
TENANT_SCHEMA_CONTRACT = {
    **SCHEMA_CONTRACT,
    "runtime_min_version": 12,
    "runtime_max_version": 12,
    "migration_target_version": 12,
    "migration_set_digest": PG_V12_DIGEST,
    "compatible_prefixes": {"12": PG_V12_DIGEST},
}
PG_V13_DIGEST = "sha256:52720d6f93a65ca4f9e33d504359e789e0267fa310fc389b432414a580543835"
TENANT_COMPATIBILITY_SCHEMA_CONTRACT = {
    **SCHEMA_CONTRACT,
    "runtime_min_version": 13,
    "runtime_max_version": 13,
    "migration_target_version": 13,
    "migration_set_digest": PG_V13_DIGEST,
    "compatible_prefixes": {"13": PG_V13_DIGEST},
}
PG_V11_DIGEST = "sha256:17961fa198d4280f89459808712cfceda4c313187580032e228c8af25934b71c"
PG_V14_DIGEST = "sha256:b831116798762d19219db564cac02fd293352f911d8b6b9d25e8c8db0001eccb"
TENANT_ONLINE_SCHEMA_CONTRACT = {
    **SCHEMA_CONTRACT,
    "runtime_min_version": 11,
    "runtime_max_version": 14,
    "migration_target_version": 11,
    "migration_set_digest": PG_V11_DIGEST,
    "compatible_prefixes": {"11": PG_V11_DIGEST, "14": PG_V14_DIGEST},
}
MAINTENANCE_PROFILES = {
    "rc41-maintenance-v1": ("rc41-maintenance-preparation", SCHEMA_CONTRACT),
    "tenant-maintenance-v1": ("tenant-maintenance-preparation", TENANT_SCHEMA_CONTRACT),
    "tenant-maintenance-v2": (
        "tenant-compatibility-maintenance-preparation", TENANT_COMPATIBILITY_SCHEMA_CONTRACT,
    ),
    "tenant-online-v1": ("tenant-online-preparation", TENANT_ONLINE_SCHEMA_CONTRACT),
    "rc49-expansion-v1": ("rc49-online-preparation", json.loads(
        Path(__file__).with_name("rc49-expansion-contract.json").read_text())),
    "video-media-metadata-v1": ("video-media-metadata-preparation", json.loads(
        Path(__file__).with_name("video-media-metadata-contract.json").read_text())),
    "gpt-quality-v2": ("application", json.loads(
        Path(__file__).with_name("video-media-metadata-contract.json").read_text())),
    "gpt-quality-v1": ("application", json.loads(
        Path(__file__).with_name("video-media-metadata-contract.json").read_text())),
    "invitation-cashout-v1": ("application", json.loads(
        Path(__file__).with_name("video-media-metadata-contract.json").read_text())),
    "skydive-v1": ("application", json.loads(
        Path(__file__).with_name("video-media-metadata-contract.json").read_text())),
    "academy-v1": ("application", json.loads(
        Path(__file__).with_name("video-media-metadata-contract.json").read_text())),
    "wallet-refund-v1": ("application", json.loads(
        Path(__file__).with_name("video-media-metadata-contract.json").read_text())),
}
ONLINE_PROTOCOLS = {"tenant-online-v1", "rc49-expansion-v1", "video-media-metadata-v1", "wallet-refund-v1", "academy-v1", "skydive-v1", "invitation-cashout-v1", "gpt-quality-v1", "gpt-quality-v2"}
REQUIRED_CAPABILITIES = {
    "dashboard_jwt", "scoped_access_tokens", "task_plugins", "studio_media_urls",
}


def digest_file(path):
    with path.open("rb") as stream:
        digest = hashlib.sha256()
        for chunk in iter(lambda: stream.read(1024 * 1024), b""):
            digest.update(chunk)
    return digest.hexdigest()


def run(*arguments):
    return subprocess.check_output(
        arguments, text=True, env={**os.environ, "GIT_NO_LAZY_FETCH": "1"}
    ).strip()


def archive_config(path, tag):
    with tarfile.open(path, "r:*") as archive:
        def read(name):
            members = [member for member in archive.getmembers() if member.name == name]
            if len(members) != 1 or not members[0].isfile() or members[0].size > 4 * 1024 * 1024:
                raise ValueError("archive configuration is missing, duplicated or invalid")
            with archive.extractfile(members[0]) as stream:
                return stream.read()

        entries = json.loads(read("manifest.json"))
        if len(entries) != 1 or entries[0].get("RepoTags") != [tag]:
            raise ValueError("archive must contain only the exact release image")
        raw = read(entries[0]["Config"])
        return "sha256:" + hashlib.sha256(raw).hexdigest(), json.loads(raw)


def release_plan(metadata_path, planned_infra_sha, planned_protocol):
    if not re.fullmatch(r"[0-9a-f]{40}", planned_infra_sha):
        raise ValueError("invalid planned infrastructure SHA")
    if planned_protocol not in MAINTENANCE_PROFILES:
        raise ValueError("unsupported planned maintenance protocol")
    purpose, expected_schema = MAINTENANCE_PROFILES[planned_protocol]
    online = planned_protocol in ONLINE_PROTOCOLS
    build_profile = "bridge" if planned_protocol == "tenant-online-v1" else "feature"
    release_purpose = purpose if online else "maintenance-preparation"
    if metadata_path.is_symlink() or not metadata_path.is_file():
        raise ValueError("metadata must be a regular local file")
    metadata = json.loads(metadata_path.read_text())
    source = metadata["source_sha"]
    version = metadata["version"]
    if not re.fullmatch(r"[0-9a-f]{40}", source) or not re.fullmatch(
        rf"kkai-prod-[0-9]{{8}}\.[1-9][0-9]*-{source[:9]}", version
    ):
        raise ValueError("release version and source do not match")
    tag = f"kkai-newapi-manual:{version}"
    if (metadata.get("release_purpose", "application") != release_purpose
            or metadata.get("schema_contract") != build_profile
            or metadata.get("frontend_mode") != "external"
            or metadata.get("platform") != "linux/amd64"
            or metadata.get("image_tag") != tag):
        raise ValueError("schema transition preparation requires the correct external build profile for linux/amd64")
    archive_name = metadata["archive"]
    if archive_name != f"{version}.tar":
        raise ValueError("archive name does not match the release")
    archive_path = metadata_path.parent / archive_name
    if archive_path.is_symlink() or not archive_path.is_file():
        raise ValueError("archive must be a regular local file")
    archive_digest = digest_file(archive_path)
    if archive_digest != metadata["archive_sha256"]:
        raise ValueError("archive checksum mismatch")
    image_id, config = archive_config(archive_path, tag)
    image = config["config"]
    labels = image["Labels"]
    if (config.get("architecture") != "amd64" or config.get("os") != "linux"
            or image.get("User") != "10007:10007"
            or image.get("Entrypoint") != ["/new-api-entrypoint"]
            or [value for value in image.get("Env", []) if value.startswith("FRONTEND_MODE=")] != ["FRONTEND_MODE=external"]
            or labels.get("org.opencontainers.image.revision") != source
            or labels.get("org.opencontainers.image.version") != version
            or labels.get("io.kkrich.schema-contract") != build_profile
            or labels.get("io.kkrich.frontend-mode") != "external"):
        raise ValueError("archive image identity does not match release metadata")
    console = json.loads(labels["io.kkrich.console-contract"])
    expected_api_contracts = {
        "rc49-expansion-v1": [2, 3],
        "video-media-metadata-v1": [3, 4],
        "wallet-refund-v1": [3, 4],
        "invitation-cashout-v1": [3, 4],
        "gpt-quality-v1": [3, 4],
        "gpt-quality-v2": [3, 4],
        "skydive-v1": [3, 4],
        "academy-v1": [3, 4],
    }.get(planned_protocol, [2])
    if (console != metadata.get("console_contract") or console.get("format_version") != 1
            or console.get("api_contracts") != expected_api_contracts
            or not REQUIRED_CAPABILITIES.issubset(console.get("capabilities", []))):
        raise ValueError("maintenance release requires the exact reviewed console API declaration")
    source_tree = run("git", "-C", str(ROOT), "rev-parse", f"{source}^{{tree}}")
    if not re.fullmatch(r"[0-9a-f]{40}", source_tree):
        raise ValueError("source tree is unavailable")
    endpoint = os.environ.get("DOCKER_HOST", "") if not os.environ.get("DOCKER_CONTEXT") else ""
    if not endpoint:
        endpoint = run("docker", "context", "inspect", "--format", "{{.Endpoints.docker.Host}}")
    if not endpoint.startswith(("unix:///", "npipe:///")):
        raise ValueError("maintenance preparation requires a local Docker endpoint")
    # Docker Desktop may expose a manifest digest as its local immutable ID.
    # Bind that ID to the verified archive before probing; retain the archive's
    # config digest in the plan for the remote Linux image identity.
    run("docker", "image", "load", "--input", str(archive_path))
    loaded = json.loads(run("docker", "image", "inspect", tag))
    if not isinstance(loaded, list) or len(loaded) != 1:
        raise ValueError("loaded image identity is ambiguous")
    local = loaded[0]
    local_id = local.get("Id", "")
    local_rootfs = local.get("RootFS", {})
    if (not re.fullmatch(r"sha256:[0-9a-f]{64}", local_id)
            or local.get("Architecture") != config["architecture"]
            or local.get("Os") != config["os"]
            or local.get("Config") != image
            or config.get("rootfs") != {
                "type": local_rootfs.get("Type"), "diff_ids": local_rootfs.get("Layers"),
            }):
        raise ValueError("loaded image identity differs from the verified archive")
    schema = json.loads(run(
        "docker", "run", "--rm", "--pull", "never", "--network", "none",
        "--entrypoint", "/kkai-migrate", local_id,
        "--describe-contract", "--dialect", "postgres", "--json",
    ))
    if schema != expected_schema:
        target = expected_schema["migration_target_version"]
        raise ValueError(f"binary schema contract does not match the reviewed PostgreSQL v{target} contract")
    binary_console = json.loads(run(
        "docker", "run", "--rm", "--pull", "never", "--network", "none",
        "--entrypoint", "/new-api", local_id, "--describe-console-contract",
    ))
    if binary_console != console:
        raise ValueError("binary console contract differs from the archive label")
    return {
        "format_version": 1,
        "purpose": purpose,
        "metadata": metadata_path.name,
        "metadata_sha256": digest_file(metadata_path),
        "archive": archive_name,
        "archive_sha256": archive_digest,
        "version": version,
        "source_sha": source,
        "source_tree": source_tree,
        "image_tag": tag,
        "image_id": image_id,
        "platform": "linux/amd64",
        "frontend_mode": "external",
        "schema_contract": schema,
        "console_contract": console,
        "planned_infra_sha": planned_infra_sha,
        "planned_deployment_protocol": planned_protocol,
    }


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("action", choices=("create", "verify"))
    parser.add_argument("--metadata", type=Path, required=True)
    parser.add_argument("--planned-infra-sha", required=True)
    parser.add_argument("--planned-deployment-protocol", required=True)
    args = parser.parse_args()
    metadata_path = args.metadata.absolute()
    online = args.planned_deployment_protocol in ONLINE_PROTOCOLS
    plan_path = metadata_path.with_suffix(".online.json" if online else ".maintenance.json")
    if args.action == "create" and (plan_path.exists() or plan_path.is_symlink()):
        raise ValueError("maintenance plan already exists; verify or reuse it, never overwrite")
    expected = release_plan(metadata_path, args.planned_infra_sha, args.planned_deployment_protocol)
    if args.action == "create":
        with plan_path.open("x") as output:
            output.write(json.dumps(expected, sort_keys=True, indent=2) + "\n")
        plan_path.chmod(0o444)
    elif plan_path.is_symlink() or json.loads(plan_path.read_text()) != expected:
        raise ValueError("maintenance plan no longer matches the release or planned infrastructure")
    prefix = {
        "rc49-expansion-v1": "RC49_ONLINE",
        "tenant-online-v1": "TENANT_ONLINE",
        "video-media-metadata-v1": "VIDEO_MEDIA_METADATA",
        "wallet-refund-v1": "WALLET_REFUND",
        "invitation-cashout-v1": "INVITATION_CASHOUT",
        "gpt-quality-v1": "GPT_QUALITY",
        "gpt-quality-v2": "GPT_QUALITY_V2",
        "skydive-v1": "SKYDIVE",
        "academy-v1": "ACADEMY",
    }.get(args.planned_deployment_protocol, "MAINTENANCE")
    print(f"{prefix}_RELEASE_PLAN={plan_path}")
    print(f"{prefix}_RELEASE_PLAN_SHA256={digest_file(plan_path)}")
    print(f"{prefix}_RELEASE_RESULT=prepared-only")


if __name__ == "__main__":
    try:
        main()
    except (OSError, ValueError, KeyError, TypeError, tarfile.TarError, subprocess.CalledProcessError) as exc:
        sys.exit(f"prepare-maintenance-release: {exc}")
