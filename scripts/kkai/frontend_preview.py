"""In-memory format 2 rehearsal. No network transport is imported here."""

import hashlib
import io
import json
import tarfile


def fixture(root, assets=()):
    """Build synthetic bytes only, never a deployable application release."""
    release = "offline-example"
    prefix = f"/frontend-releases/{release}/default/"
    inner = dict(artifact="new-api-frontend", format_version=2, release_id=release, source_sha="a" * 40,
                 api_contract=1, required_capabilities=["example"], asset_base_url=prefix,
                 themes=["default"], default_theme="default", theme_selection="default", api_base_url="relative",
                 legal_files=["LICENSE", "NOTICE", "THIRD-PARTY-LICENSES.md"], generated_at="2026-01-01T00:00:00Z")
    contents = {name: b"example" for name in inner["legal_files"]}
    contents.update({
        "frontend.json": json.dumps(inner).encode(),
        "default/index.html": (f'<script src="{prefix}static/app.js"></script>'
                               f'<link rel="stylesheet" href="{prefix}static/app.css">').encode(),
        "default/static/app.js": b"/* rehearsal */",
        "default/static/app.css": b"body{}",
        "default/assets/kikai-home.html": b"offline",
    })
    for i, payload in enumerate(assets):
        contents[f"default/static/{i}.bin"] = payload
    contents["manifest.sha256"] = "".join(f"{hashlib.sha256(data).hexdigest()}  {name}\n"
                                          for name, data in sorted(contents.items())).encode()
    archive = root / (release + ".tar.gz")
    parent = "frontend-releases/" + release
    with tarfile.open(archive, "w:gz") as stream:
        folder = tarfile.TarInfo(parent)
        folder.type = tarfile.DIRTYPE
        stream.addfile(folder)
        for name, data in contents.items():
            member = tarfile.TarInfo(parent + "/" + name)
            member.size = len(data)
            stream.addfile(member, io.BytesIO(data))
    metadata = root / (release + ".json")
    metadata.write_text(json.dumps(dict(inner, archive=archive.name, archive_sha256=hashlib.sha256(archive.read_bytes()).hexdigest(),
                                        release_path=parent, platform="web", manifest=parent + "/manifest.sha256",
                                        manifest_sha256=hashlib.sha256(contents["manifest.sha256"]).hexdigest())))
    return metadata


class Simulation:
    mode = "simulation"

    def __init__(self, artifact, expected):
        self.release = artifact.release_id
        self.current = "offline-previous"
        self.previous = None
        self.prepared = self.transferred = False
        self.backend = dict(version="offline-backend", contract=dict(format_version=1,
                            api_contracts=[artifact.api_contract], capabilities=list(artifact.required_capabilities)))
        self.assets = {}
        with tarfile.open(artifact.archive_path, "r:gz") as stream:
            for url in expected:
                path = url if url.startswith("/frontend-releases/") else (
                    f"/frontend-releases/{self.release}/default" + ("/index.html" if url == "/" else url))
                self.assets[url] = stream.extractfile(path[1:]).read()

    def status(self):
        pass

    def observe(self, a):
        return dict(backend=self.backend.copy(), current=self.current, previous=self.previous,
                    selected=self.current == a.release_id, prepared=self.prepared)

    def allocate(self):
        return "simulated"

    def upload(self, a, directory):
        self.transferred = True

    def uploaded(self, a, directory):
        return self.transferred

    def prepare(self, a, state, receipt):
        if not self.transferred:
            raise ValueError("missing simulated upload")
        self.prepared = True
        return f"FRONTEND_PREPARE_RESULT=prepared\nFRONTEND_RELEASE_ID={a.release_id}\n".encode(), False

    def activate(self, a, state, receipt):
        if not self.prepared or self.current != state["expected_current"]:
            raise ValueError("simulated activation drift")
        self.previous, self.current = self.current, self.release
        return f"FRONTEND_ACTIVATE_RESULT=activated\nFRONTEND_RELEASE_ID={a.release_id}\n".encode(), False

    def get(self, url):
        if url == "/api/status":
            data = {"success": True, "data": {"version": self.backend["version"], "console_contract": self.backend["contract"]}}
            return json.dumps(data).encode(), {"no-store"}
        if url == "/console-runtime.json":
            return json.dumps(self.backend["contract"]).encode(), {"no-store"}
        return self.assets[url], {"immutable" if url.startswith("/frontend-releases/") else "no-store"}

    def rollback(self):
        return {"order": "backend-only", "frontend_release": self.current}
