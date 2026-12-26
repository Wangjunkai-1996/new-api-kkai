"""Read only the allowlisted frontend coordinates through the installed libraries."""

import hashlib
import json
import os
from pathlib import Path
import re
import sys


def observe(release):
    sys.path.insert(0, "/usr/local/libexec")
    from kkai_console_contract import parse
    from kkai_console_runtime import verify_delivery, verify_runtime
    from kkai_frontend_artifact import RELEASE_ID_RE, read_metadata, read_json, sha256_file
    from kkai_frontend_backend import load, validate
    from kkai_frontend_pointers import target, TRANSACTION_FILE
    from kkai_frontend_retention_snapshot import require_no_prune
    from kkai_frontend_runtime import secure_existing
    from kkai_frontend_selection import require_no_backend_transaction
    from kkai_frontend_tree import installed_artifact, verify

    if not RELEASE_ID_RE.fullmatch(release):
        raise ValueError("invalid release")
    root = Path("/srv/kkai/frontend")
    trees = root / "releases"
    require_no_backend_transaction()
    require_no_prune(root)
    router = root.parent / "newapi-router"
    if any(os.path.lexists(p) for p in (root / TRANSACTION_FILE, router / "rollout-transition.json")):
        raise ValueError("transaction in progress")
    state = router / "rollout-state.json"
    digest = router / "rollout-state.json.sha256"
    if os.path.lexists(state) or os.path.lexists(digest):
        if (sha256_file(state) != digest.read_text().strip() or
                read_json(state, "rollout")["status"] != "rolled_back"):
            raise ValueError("backend rollout in progress")
    secure_existing(root, "frontend root", directory=True)
    secure_existing(trees, "frontend releases", directory=True)
    current = target(root / "current", trees, "current", secure_existing)
    previous = target(root / "previous", trees, "previous", secure_existing)
    if not current or current == previous or installed_artifact(trees / current).format_version != 2:
        raise ValueError("independent delivery not installed")
    manifest = (root.parent / "newapi-current/release-manifest.yml").resolve(strict=True)
    data = load(manifest)
    slot = data["active_slot"]
    image = data["images"][slot]
    if data["frontend_mode"] != "external" or image.get("frontend_mode", "external") != "external":
        raise ValueError("backend must be external")
    verify_delivery()
    verify_runtime(manifest)
    contract = parse(image["console_contract"])
    other = data["images"]["green" if slot == "blue" else "blue"].get("console_contract")
    standby = parse(other)["capabilities"] if other else []
    contract["capabilities"] = sorted(set(contract["capabilities"]).intersection(standby))
    backend = dict(manifest=str(manifest), digest=sha256_file(manifest), slot=slot,
                   version=image["version"], contract=contract)
    receipt = root / "receipts" / (release + ".json")
    proof = None
    if os.path.lexists(receipt):
        artifact = read_metadata(receipt)
        if (artifact.release_id != release or artifact.format_version != 2 or
                artifact.manifest_sha256 != sha256_file(trees / release / "manifest.sha256")):
            raise ValueError("prepared tree differs from receipt")
        proof = hashlib.sha256(json.dumps(read_json(receipt, "receipt"), sort_keys=True).encode()).hexdigest()
    selected = False
    if current == release and proof and previous:
        record = read_json(root / "selection.json", "selection")
        selected = (record["state"] == "selected" and record["frontend_release"] == release and
                    record["frontend_manifest_sha256"] == artifact.manifest_sha256 and
                    record["backend_manifest_sha256"] == backend["digest"])
        old = read_metadata(root / "receipts" / (previous + ".json"))
        validate(old, manifest, require_complete_pair=True)
        if old.release_id != previous:
            raise ValueError("previous frontend identity mismatch")
        verify(old, trees / previous)
    config = Path("/etc/kkai-newapi-manual/config").read_text()
    pin, = re.findall(r"^KKAI_INFRA_SHA=([a-f0-9]{40})$", config, re.M)
    controller = sha256_file(Path("/usr/local/sbin/kkai-frontend-manual-deploy"))
    return dict(backend=backend, current=current, previous=previous, selected=selected,
                receipt=proof, pin=pin, controller=controller)


if __name__ == "__main__":
    print(json.dumps(observe(sys.argv[1])))
