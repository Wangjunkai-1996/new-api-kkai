"""Read-only progress for a legacy slot during a live backend handoff."""

import hashlib
import json
from pathlib import Path
import re
import sys

ROOT = Path("/srv/kkai")
ROUTER = ROOT / "newapi-router"


def handoff(rollout_id, version, slot):
    """Bind the retiring slot to the exact, still-prepared switch."""
    transaction = json.loads((ROOT / "newapi-switch-transaction.json").read_bytes())
    switch = transaction["handoff"]
    state = (ROUTER / "rollout-state.json").read_bytes()
    rollout = json.loads(state)
    candidate = (ROOT / "newapi-candidate.json").read_bytes()
    stage = json.loads(candidate)
    previous = stage["previous"]
    retiring = {"blue": "green", "green": "blue"}[slot]
    if not (
        transaction["schema"] == 2 and switch["phase"] == "prepared"
        and re.fullmatch("[a-f0-9]{32}", rollout_id)
        and rollout_id == switch["rollout_id"] == rollout["rollout_id"]
        and hashlib.sha256(state).hexdigest() == switch["token"]
        and hashlib.sha256(candidate).hexdigest() == switch["candidate_sha256"]
        and rollout["status"] == "active" and rollout["percent"] == 100
        and version == rollout["target_version"] == stage["version"]
        and slot == rollout["target_slot"] == stage["slot"]
        and retiring == rollout["active_slot"] == previous["slot"]
        and rollout["target_identity"] == switch["candidate_id"] == stage["candidate_container_id"]
        and switch["previous_id"] == previous["active_container_id"]
        and rollout["router_identity"] == previous["router_id"]
    ):
        raise ValueError("no matching legacy drain in progress")
    return previous, rollout


def observe(rollout_id, version, slot):
    sys.path.insert(0, "/opt/kkai-newapi-manual/bin")
    from newapi_websocket_drain import identity, require_switched, tcp_count

    previous, rollout = handoff(rollout_id, version, slot)
    retiring = previous["slot"]
    old, new = identity(retiring), identity(slot)
    if not (
        old.container == previous["active_container_id"] and old.version == previous["version"]
        and old.protocol is None and new.protocol == "1"
        and new.container == rollout["target_identity"] and new.version == version
        and new.image == rollout["target_image_digest"]
        and old.health == new.health == "healthy" and old.runtime == new.runtime == "active"
    ):
        raise ValueError("unexpected slot identity or drain protocol")
    route = ROUTER / "active-upstream.conf"
    require_switched(route, retiring)
    count = tcp_count(Path("/proc") / str(old.pid))
    if (old, new) != (identity(retiring), identity(slot)) or (previous, rollout) != handoff(rollout_id, version, slot):
        raise ValueError("handoff changed during observation")
    require_switched(route, retiring)
    return {"rollout_id": rollout_id, "retiring_slot": retiring, "version": old.version,
            "established": count, "protocol": "legacy-tcp"}


if __name__ == "__main__":
    try:
        print(json.dumps(observe(*sys.argv[1:])))
    except Exception:
        sys.exit("legacy drain unavailable; check controller state")
