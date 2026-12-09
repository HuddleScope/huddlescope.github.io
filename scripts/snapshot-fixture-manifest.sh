#!/usr/bin/env bash
# Fill in the derived manifest fields (files[] with size/SHA-256 and the
# deterministic generationId) of a snapshot-contract fixture scenario
# (issue #450 / SNAP-01). The manifest keeps its hand-written fields; only
# "files" and "generationId" are computed, so the fixtures stay deterministic.
#
# Usage: scripts/snapshot-fixture-manifest.sh <scenario-dir>...
set -euo pipefail

if [ $# -lt 1 ]; then
	echo "usage: $0 <scenario-dir>..." >&2
	exit 2
fi

for dir in "$@"; do
	manifest="$dir/manifest.json"
	if [ ! -f "$manifest" ]; then
		echo "$manifest: not found" >&2
		exit 1
	fi
	MANIFEST="$manifest" python3 - "$dir" <<'PYEOF'
import hashlib, json, os, sys

dir_path = sys.argv[1]
manifest_path = os.environ["MANIFEST"]
with open(manifest_path) as fh:
    manifest = json.load(fh)

files = []
for name in sorted(os.listdir(dir_path)):
    if not name.endswith(".json") or name == "manifest.json":
        continue
    with open(os.path.join(dir_path, name), "rb") as fh:
        data = fh.read()
    files.append({"path": name, "size": len(data), "sha256": hashlib.sha256(data).hexdigest()})
files.sort(key=lambda f: f["path"])

lines = "".join(f"{f['path']} {f['size']} {f['sha256']}\n" for f in files)
manifest["files"] = files
manifest["generationId"] = hashlib.sha256(lines.encode()).hexdigest()[:32]

with open(manifest_path, "w") as fh:
    json.dump(manifest, fh, indent=2)
    fh.write("\n")
print(f"{dir_path}: {len(files)} files, generationId {manifest['generationId']}")
PYEOF
done