import hashlib
import copy
import importlib.util
import io
import json
from pathlib import Path
import tarfile
import tempfile
import unittest
from unittest.mock import patch


spec = importlib.util.spec_from_file_location(
    "maintenance", Path(__file__).with_name("prepare-maintenance-release.py")
)
maintenance = importlib.util.module_from_spec(spec)
spec.loader.exec_module(maintenance)


class MaintenanceReleaseTests(unittest.TestCase):
    def setUp(self):
        temporary = tempfile.TemporaryDirectory()
        self.addCleanup(temporary.cleanup)
        self.root = Path(temporary.name)
        self.version = "kkai-prod-20261005.1-111111111"
        self.metadata = self.root / f"{self.version}.json"
        self.console = {
            "format_version": 1, "api_contracts": [2],
            "capabilities": sorted(maintenance.REQUIRED_CAPABILITIES),
        }
        config = {
            "architecture": "amd64", "os": "linux",
            "rootfs": {"type": "layers", "diff_ids": ["sha256:" + "5" * 64]},
            "config": {
                "User": "10007:10007", "Entrypoint": ["/new-api-entrypoint"],
                "Env": ["FRONTEND_MODE=external"],
                "Labels": {
                    "org.opencontainers.image.revision": "1" * 40,
                    "org.opencontainers.image.version": self.version,
                    "io.kkrich.schema-contract": "feature",
                    "io.kkrich.frontend-mode": "external",
                    "io.kkrich.console-contract": json.dumps(self.console),
                },
            },
        }
        tag = f"kkai-newapi-manual:{self.version}"
        archive_path = self.root / f"{self.version}.tar"
        with tarfile.open(archive_path, "w") as archive:
            for name, document in {
                "manifest.json": [{"Config": "config.json", "RepoTags": [tag]}],
                "config.json": config,
            }.items():
                data = json.dumps(document).encode()
                member = tarfile.TarInfo(name)
                member.size = len(data)
                archive.addfile(member, io.BytesIO(data))
        self.image_id = "sha256:" + hashlib.sha256(json.dumps(config).encode()).hexdigest()
        self.local_image = {
            "Id": "sha256:" + "4" * 64, "Architecture": "amd64", "Os": "linux",
            "Config": copy.deepcopy(config["config"]),
            "RootFS": {"Type": "layers", "Layers": config["rootfs"]["diff_ids"][:]},
        }
        self.metadata.write_text(json.dumps({
            "source_sha": "1" * 40, "version": self.version, "image_tag": tag,
            "release_purpose": "maintenance-preparation", "schema_contract": "feature",
            "frontend_mode": "external", "platform": "linux/amd64",
            "archive": archive_path.name,
            "archive_sha256": maintenance.digest_file(archive_path),
            "console_contract": self.console,
        }))
        self.calls = []
        self.schema = maintenance.SCHEMA_CONTRACT
        self.endpoint = "unix:///tmp/docker.sock"
        self.addCleanup(patch.stopall)
        patch.dict(maintenance.os.environ, {"DOCKER_HOST": "", "DOCKER_CONTEXT": ""}).start()
        patch.object(maintenance, "run", side_effect=self.run_command).start()

    def run_command(self, *arguments):
        self.calls.append(arguments)
        if arguments[0] == "git":
            return "2" * 40
        if arguments[1] == "context":
            return self.endpoint
        if arguments[1] == "image":
            if arguments[2] == "load":
                return "loaded"
            self.assertEqual(arguments, ("docker", "image", "inspect", f"kkai-newapi-manual:{self.version}"))
            return json.dumps([self.local_image])
        self.assertEqual(arguments[:8], (
            "docker", "run", "--rm", "--pull", "never", "--network", "none", "--entrypoint",
        ))
        self.assertEqual(arguments[9], self.local_image["Id"])
        if arguments[8] == "/kkai-migrate":
            self.assertEqual(arguments[10:], ("--describe-contract", "--dialect", "postgres", "--json"))
            return json.dumps(self.schema)
        self.assertEqual(arguments[8], "/new-api")
        self.assertEqual(arguments[10:], ("--describe-console-contract",))
        return json.dumps(self.console)

    def plan(self):
        return maintenance.release_plan(self.metadata, "3" * 40, "rc41-maintenance-v1")

    def test_binds_one_image_to_archive_source_and_both_binary_contracts(self):
        plan = self.plan()
        self.assertEqual(plan["image_id"], self.image_id)
        self.assertEqual(plan["source_tree"], "2" * 40)
        self.assertEqual(plan["schema_contract"], maintenance.SCHEMA_CONTRACT)
        self.assertEqual(plan["console_contract"], self.console)
        self.assertEqual(plan["planned_infra_sha"], "3" * 40)
        self.assertEqual(plan["metadata_sha256"], maintenance.digest_file(self.metadata))

    def test_classic_docker_config_id_is_also_supported(self):
        self.local_image["Id"] = self.image_id
        self.assertEqual(self.plan()["image_id"], self.image_id)

    def test_tenant_maintenance_binds_exact_v12_and_its_own_protocol(self):
        self.schema = maintenance.TENANT_SCHEMA_CONTRACT
        plan = maintenance.release_plan(self.metadata, "3" * 40, "tenant-maintenance-v1")
        self.assertEqual(plan["schema_contract"], maintenance.TENANT_SCHEMA_CONTRACT)
        self.assertEqual(plan["purpose"], "tenant-maintenance-preparation")
        self.assertEqual(plan["planned_deployment_protocol"], "tenant-maintenance-v1")
        with self.assertRaisesRegex(ValueError, "PostgreSQL v9"):
            self.plan()
        self.schema = maintenance.SCHEMA_CONTRACT
        with self.assertRaisesRegex(ValueError, "PostgreSQL v12"):
            maintenance.release_plan(self.metadata, "3" * 40, "tenant-maintenance-v1")

    def test_unreviewed_protocol_is_rejected_before_loading_image(self):
        with self.assertRaisesRegex(ValueError, "unsupported planned maintenance protocol"):
            maintenance.release_plan(self.metadata, "3" * 40, "unreviewed-maintenance-v1")
        self.assertEqual(self.calls, [])

    def test_rc49_preparation_binds_expansion_and_preserves_same_application_archive(self):
        self.assert_expansion_preparation("rc49-expansion-v1", "rc49-online-preparation", [2, 3])

    def test_media_preparation_binds_both_expansions_and_transition_console_contract(self):
        self.assert_expansion_preparation(
            "video-media-metadata-v1", "video-media-metadata-preparation", [3, 4],
        )

    def test_quality_binds_the_application_archive_to_its_own_plan(self):
        self.assert_expansion_preparation("gpt-quality-v1", "application", [3, 4])

    def test_quality_v2_uses_a_distinct_application_plan(self):
        self.assertIn("gpt-quality-v2", maintenance.ONLINE_PROTOCOLS)
        self.assert_expansion_preparation("gpt-quality-v2", "application", [3, 4])

    def test_cashout_binds_the_application_archive_to_its_own_plan(self):
        self.assert_expansion_preparation("invitation-cashout-v1", "application", [3, 4])

    def test_skydive_binds_the_application_archive_to_its_own_plan(self):
        self.assert_expansion_preparation("skydive-v1", "application", [3, 4])

    def test_academy_binds_the_application_archive_to_its_own_plan(self):
        self.assert_expansion_preparation("academy-v1", "application", [3, 4])

    def test_wallet_refund_uses_the_unchanged_application_artifact(self):
        self.assert_expansion_preparation("wallet-refund-v1", "application", [3, 4])

    def assert_expansion_preparation(self, protocol, purpose, api_contracts):
        metadata = json.loads(self.metadata.read_text())
        if purpose == "application":
            del metadata["release_purpose"]
        else:
            metadata["release_purpose"] = purpose
        self.console["api_contracts"] = api_contracts
        metadata["console_contract"] = self.console
        archive_path = self.root / metadata["archive"]
        with tarfile.open(archive_path) as archive:
            config = json.load(archive.extractfile("config.json"))
        config["config"]["Labels"]["io.kkrich.console-contract"] = json.dumps(self.console)
        with tarfile.open(archive_path, "w") as archive:
            for name, value in {
                "manifest.json": [{"Config": "config.json", "RepoTags": [metadata["image_tag"]]}],
                "config.json": config,
            }.items():
                data = json.dumps(value).encode()
                member = tarfile.TarInfo(name)
                member.size = len(data)
                archive.addfile(member, io.BytesIO(data))
        self.local_image["Config"] = config["config"]
        metadata["archive_sha256"] = maintenance.digest_file(archive_path)
        self.metadata.write_text(json.dumps(metadata))
        self.schema = copy.deepcopy(maintenance.MAINTENANCE_PROFILES[protocol][1])
        plan = maintenance.release_plan(self.metadata, "3" * 40, protocol)
        self.assertEqual(plan["purpose"], purpose)
        self.assertEqual(plan["planned_deployment_protocol"], protocol)
        self.assertEqual(plan["schema_contract"]["runtime_max_version"], 21)
        self.assertEqual(plan["archive_sha256"], metadata["archive_sha256"])
        self.assertEqual(plan["schema_contract"]["required_expansions"], self.schema["required_expansions"])
        self.schema["required_expansions"].pop(next(reversed(self.schema["required_expansions"])))
        with self.assertRaisesRegex(ValueError, "binary schema contract"):
            maintenance.release_plan(self.metadata, "3" * 40, protocol)

    def test_online_preparation_binds_bridge_and_both_supported_prefixes(self):
        metadata = json.loads(self.metadata.read_text())
        metadata.update(release_purpose="tenant-online-preparation", schema_contract="bridge")
        archive_path = self.root / metadata["archive"]
        with tarfile.open(archive_path) as archive:
            config = json.load(archive.extractfile("config.json"))
        config["config"]["Labels"]["io.kkrich.schema-contract"] = "bridge"
        with tarfile.open(archive_path, "w") as archive:
            for name, value in {
                "manifest.json": [{"Config": "config.json", "RepoTags": [metadata["image_tag"]]}],
                "config.json": config,
            }.items():
                data = json.dumps(value).encode()
                member = tarfile.TarInfo(name)
                member.size = len(data)
                archive.addfile(member, io.BytesIO(data))
        metadata["archive_sha256"] = maintenance.digest_file(archive_path)
        self.metadata.write_text(json.dumps(metadata))
        self.local_image["Config"] = copy.deepcopy(config["config"])
        self.schema = maintenance.TENANT_ONLINE_SCHEMA_CONTRACT
        plan = maintenance.release_plan(self.metadata, "3" * 40, "tenant-online-v1")
        self.assertEqual(plan["purpose"], "tenant-online-preparation")
        self.assertEqual(plan["planned_deployment_protocol"], "tenant-online-v1")
        self.assertEqual(plan["schema_contract"]["compatible_prefixes"], {
            "11": maintenance.PG_V11_DIGEST, "14": maintenance.PG_V14_DIGEST,
        })
        with self.assertRaisesRegex(ValueError, "correct external build profile"):
            maintenance.release_plan(self.metadata, "3" * 40, "tenant-maintenance-v2")
        self.schema = {**self.schema, "compatible_prefixes": {"11": maintenance.PG_V11_DIGEST}}
        with self.assertRaisesRegex(ValueError, "PostgreSQL v11"):
            maintenance.release_plan(self.metadata, "3" * 40, "tenant-online-v1")

    def test_online_preparation_refuses_maintenance_feature_artifact_before_import(self):
        with self.assertRaisesRegex(ValueError, "correct external build profile"):
            maintenance.release_plan(self.metadata, "3" * 40, "tenant-online-v1")
        self.assertEqual(self.calls, [])

    def test_tenant_compatibility_requires_its_exact_v13_contract(self):
        self.schema = maintenance.TENANT_COMPATIBILITY_SCHEMA_CONTRACT
        plan = maintenance.release_plan(self.metadata, "3" * 40, "tenant-maintenance-v2")
        self.assertEqual(plan["schema_contract"], self.schema)
        self.assertEqual(plan["purpose"], "tenant-compatibility-maintenance-preparation")
        self.assertEqual(plan["planned_deployment_protocol"], "tenant-maintenance-v2")
        with self.assertRaisesRegex(ValueError, "PostgreSQL v12"):
            maintenance.release_plan(self.metadata, "3" * 40, "tenant-maintenance-v1")
        self.schema = maintenance.TENANT_SCHEMA_CONTRACT
        with self.assertRaisesRegex(ValueError, "PostgreSQL v13"):
            maintenance.release_plan(self.metadata, "3" * 40, "tenant-maintenance-v2")

    def test_loaded_image_drift_is_rejected_before_binary_execution(self):
        original = copy.deepcopy(self.local_image)
        for field, value in (
            ("Id", "mutable-tag"), ("Architecture", "arm64"), ("Os", "windows"),
            ("Config", {**original["Config"], "Env": ["FRONTEND_MODE=embedded"]}),
            ("RootFS", {"Type": "layers", "Layers": ["sha256:" + "6" * 64]}),
        ):
            with self.subTest(field=field):
                self.local_image = {**original, field: value}
                self.calls.clear()
                with self.assertRaisesRegex(ValueError, "loaded image identity"):
                    self.plan()
                self.assertFalse(any(call[:2] == ("docker", "run") for call in self.calls))

    def test_tampered_archive_is_rejected_before_any_command(self):
        with (self.root / f"{self.version}.tar").open("ab") as archive:
            archive.write(b"changed")
        with self.assertRaisesRegex(ValueError, "checksum"):
            self.plan()
        self.assertEqual(self.calls, [])

    def test_rejects_schema_drift_and_remote_docker(self):
        self.schema = {**maintenance.SCHEMA_CONTRACT, "runtime_min_version": 8}
        with self.assertRaisesRegex(ValueError, "PostgreSQL v9"):
            self.plan()
        self.calls.clear()
        self.endpoint = "tcp://production:2376"
        with self.assertRaisesRegex(ValueError, "local Docker"):
            self.plan()
        self.assertFalse(any(call[:3] == ("docker", "image", "load") for call in self.calls))

    def test_plan_is_not_overwritten_and_verification_rejects_planned_infra_drift(self):
        arguments = ["prepare-maintenance-release.py", "create", "--metadata", str(self.metadata),
                      "--planned-infra-sha", "3" * 40,
                      "--planned-deployment-protocol", "rc41-maintenance-v1"]
        with patch.object(maintenance.sys, "argv", arguments), patch("builtins.print"):
            maintenance.main()
            with self.assertRaisesRegex(ValueError, "already exists"):
                maintenance.main()
        arguments[1] = "verify"
        with patch.object(maintenance.sys, "argv", arguments), patch("builtins.print"):
            maintenance.main()
            arguments[5] = "4" * 40
            with self.assertRaisesRegex(ValueError, "planned infrastructure"):
                maintenance.main()


if __name__ == "__main__":
    unittest.main()
