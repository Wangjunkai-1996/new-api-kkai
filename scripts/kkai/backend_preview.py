"""Disposable backend rehearsal with a virtual clock and a synthetic controller."""

from copy import deepcopy
from pathlib import Path
from release_common import ROOT, checksum, save
from release_review import document


def fields(**values):
    return "".join(f"{k}={v}\n" for k, v in values.items()).encode()


class Simulation:
    mode = "simulation"
    head = "1" * 40
    version = "kkai-prod-20260801.1-111111111"
    image_id = "sha256:" + "4" * 64
    clock = 1785542400
    waited = 0
    promoted = False

    def __init__(self, root: Path, pin):
        from backend_release import utc
        self.pin = pin
        self.metadata = root / (self.version + ".json")
        self.directory = root / "delivery"
        digest = "sha256:" + "2" * 64
        expansions = {"example": "sha256:" + "3" * 64}
        self.proof = dict(source_sha=self.head, infra_sha=pin["KKAI_INFRA_SHA"], observed_at=utc(self.now()),
                          schema_contract="feature", stage_verifies_image=True, live_version=1,
                          canonical_digest=digest, expansion_receipts=expansions.copy(), frontend_format=2,
                          frontend_id="example", active_slot="blue", backend_version="kkai-prod-20260731.1-222222222",
                          source_contract=dict(schema_management="external", migration_kind="none",
                              runtime_min_version=1, runtime_max_version=1, migration_target_version=1,
                              migration_set_digest=digest, compatible_prefixes={"1": digest},
                              required_expansions=expansions))
        self.source = deepcopy(self.proof["source_contract"])
        self.api_contract = document(ROOT / "common/console_contract.json")["feature"]
        self.calls = []

    def now(self):
        return self.clock

    monotonic = now

    def source_contract(self, head, profile):
        return self.source

    def check_clock(self):
        pass

    def wait_until(self, deadline, minimum):
        deadline = max(deadline, minimum)
        self.waited += deadline - self.clock
        self.clock = deadline

    def status(self):
        self.calls.append("status")
        return dict(overall=True, health="ok", snapshot="stable", rollback="ready",
                    version=self.version if self.promoted else self.proof["backend_version"],
                    active_slot="green" if self.promoted else "blue")

    def preflight(self, profile):
        self.pre = fields(KKAI_PREFLIGHT_RESULT="ready", KKAI_INFRA_SHA=self.pin["KKAI_INFRA_SHA"],
                          KKAI_DEPLOYMENT_PROTOCOL=self.pin["KKAI_DEPLOYMENT_PROTOCOL"], KKAI_SCHEMA_CONTRACT=profile,
                          KKAI_FRONTEND_MODE="external", KKAI_CURRENT_FRONTEND_MODE="external",
                          KKAI_ACTIVE_VERSION=self.proof["backend_version"], KKAI_ACTIVE_SLOT="blue")
        return self.pre

    def frontend(self, version):
        return dict(format_version=2, release_id="example", previous="previous",
                    api_contract=self.api_contract["api_contracts"][0], required_capabilities=[])

    def image(self, *args):
        return self.image_id

    def build(self, path, profile):
        self.calls.append("build")
        archive = path.with_suffix(".tar")
        archive.write_bytes(b"synthetic artifact")
        save(path, dict(version=self.version, source_sha=self.head, schema_contract=profile, frontend_mode="external",
                        image_tag="kkai-newapi-manual:" + self.version, platform="linux/amd64",
                        archive=archive.name, archive_sha256=checksum(archive.read_bytes()), console_contract=self.api_contract))

    def stage(self, metadata, prior):
        self.calls.append("stage")
        if checksum(metadata.with_suffix(".tar").read_bytes()) != document(metadata)["archive_sha256"]:
            raise ValueError("archive digest mismatch")
        self.coordinates = fields(KKAI_CANDIDATE_VERSION=self.version, KKAI_CANDIDATE_SLOT="green",
                                  KKAI_CANDIDATE_FRONTEND_MODE="external", KKAI_CANDIDATE_EXPIRES_AT=self.clock + 21600,
                                  KKAI_CANDIDATE_TUNNEL_TARGET="172.18.0.2:3000")
        return self.pre + fields(KKAI_CANDIDATE_STAGE_RESULT="staged") + self.coordinates, self.clock

    def candidate(self):
        return fields(KKAI_CANDIDATE_STATUS="ready") + self.coordinates

    def api(self, target):
        return dict(success=True, data=dict(version=self.version, console_contract=self.api_contract))

    def rollout(self, action, state, level):
        from backend_release import utc
        self.calls.append(f"{action}-{level}")
        if action == "status":
            return dict(result="status", status="active", healthy=True, drift=[], state=self.snapshot.copy())
        if action == "handoff-ready":
            return dict(self.snapshot, result="handoff_ready")
        self.snapshot = dict(rollout_id=state["rollout_id"], target_version=self.version, active_slot="blue",
                             target_slot="green", percent=level, status="active", target_image_digest=self.image_id,
                             router_identity_kind="docker", target_identity_kind="docker",
                             router_identity="5" * 64, target_identity="6" * 64,
                             observation_started_at=utc(self.clock), observation_ends_at=utc(self.clock + 120))
        return dict(self.snapshot, result="started" if action == "start" else "applied")

    def review(self, role):
        self.calls.append("review-" + role)
        return dict(decision="unrelated", reason="simulation")

    def promote(self, directory, state):
        if (state["rollout_id"], state["target_slot"], state["release_id"]) != (
                self.snapshot["rollout_id"], self.snapshot["target_slot"], self.snapshot["target_version"]):
            raise ValueError("promotion target changed")
        self.calls.append("promote")
        self.promoted = True
        output = fields(KKAI_CANDIDATE_PROMOTE_RESULT="promoted", KKAI_CANDIDATE_VERSION=self.version,
                      KKAI_ROLLOUT_ROLLOUT_ID=self.snapshot["rollout_id"], KKAI_ROLLOUT_TARGET_SLOT="green",
                      KKAI_ROLLOUT_RESULT="finalized")
        (directory / "promote.stdout").write_bytes(output)
        return output, b""

    def errors(self, windows):
        self.calls.append("errors")
        return b"Assessment: review_required\n"
