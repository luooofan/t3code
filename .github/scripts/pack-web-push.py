"""Package only tracked service sources and the clean, locked JS production install."""
import json
import subprocess
import sys
import zipfile
from pathlib import Path

root = Path("tools/web-push")
deps = root / "node_modules"
lock = json.loads((root / "package-lock.json").read_text())["packages"]
files = [Path(p) for p in subprocess.check_output(
    ["git", "ls-files", "-z", str(root)]).decode().split("\0") if p]
if any(p.suffix not in {".mjs", ".md"} and p.name not in {"package.json", "package-lock.json"} for p in files):
    raise ValueError("Review unexpected service file")
for module, spec in lock.items():
    if not module:
        continue
    folder = root / module
    if json.loads((folder / "package.json").read_text())["version"] != spec["version"]:
        raise ValueError("Dependency differs from lock")
for path in deps.rglob("*"):
    if path.is_symlink() or path.suffix == ".node":
        raise ValueError("Expected portable JS dependencies and --no-bin-links")
    if path.is_file() and path != deps / ".package-lock.json":
        if path.relative_to(root).parts[1] not in {k.split("/")[1] for k in lock if k}:
            raise ValueError("Unexpected dependency")
        files.append(path)
assert root / "t3-events.mjs" in files
# Fixed timestamps and order keep the service digest stable on a web-only rebuild.
with zipfile.ZipFile(sys.argv[1], "w") as archive:
    for path in sorted(files):
        if path.is_symlink():
            raise ValueError("Unexpected source link")
        archive.writestr(zipfile.ZipInfo(path.as_posix()), path.read_bytes(), zipfile.ZIP_DEFLATED)
