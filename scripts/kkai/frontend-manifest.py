"""Write the frontend release's SHA-256 manifest to stdout."""

import hashlib
import os
import re
import subprocess
import sys


def release_files(root, prefix=b""):
    # scandir propagates traversal errors instead of silently omitting a subtree.
    with os.scandir(os.path.join(root, prefix)) as entries:
        for entry in entries:
            relative = os.path.join(prefix, entry.name)
            name = entry.name.decode("utf-8")
            if "\\" in name or name.splitlines() != [name]:
                raise ValueError(f"unsafe frontend manifest path: {relative!r}")
            if entry.is_dir(follow_symlinks=False):
                yield from release_files(root, relative)
            elif not entry.is_file(follow_symlinks=False):
                raise ValueError(f"link or special file in frontend release: {relative!r}")
            elif relative != b"manifest.sha256":
                yield relative


def sha256_file(path):
    # Keep the existing explicit executable override for local fixtures.
    override = os.environ.get("KKAI_FRONTEND_SHA256_BIN")
    if override:
        fields = subprocess.check_output([override, path]).split()
        if not fields or not re.fullmatch(b"[0-9a-fA-F]{64}", fields[0]):
            raise ValueError(f"invalid SHA-256 output for {path!r}")
        return fields[0].lower()

    digest = hashlib.sha256()
    with open(path, "rb") as source:
        while block := source.read(1024 * 1024):
            digest.update(block)
    return digest.hexdigest().encode("ascii")


if __name__ == "__main__":
    root = os.fsencode(sys.argv[1])
    try:
        # Sort complete relative paths as bytes, matching LC_ALL=C sort.
        for relative in sorted(release_files(root)):
            digest = sha256_file(os.path.join(root, relative))
            sys.stdout.buffer.write(digest + b"  " + relative + b"\n")
    except (OSError, ValueError, subprocess.CalledProcessError) as exc:
        sys.exit(f"frontend-manifest: {exc}")
