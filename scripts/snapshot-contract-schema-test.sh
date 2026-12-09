#!/usr/bin/env bash
# Validate the snapshot-contract fixtures against the JSON Schemas in
# schema/snapshot/v1 (issue #450 / SNAP-01). The hard gate is
# `go test ./internal/snapshotcontract/`; this script adds full JSON Schema
# validation when the optional python jsonschema package is installed.
set -euo pipefail
cd "$(dirname "$0")/.."

if ! python3 -c "import jsonschema" 2>/dev/null; then
	echo "SKIP: python jsonschema is not installed; the Go contract test is the hard gate"
	exit 0
fi

python3 - <<'PYEOF'
import glob, json, sys
try:
	import jsonschema
except ImportError:
	sys.exit(0)

failed = False
files = sorted(glob.glob("internal/snapshotcontract/testdata/v1/*/*.json"))
for fx in files:
	name = fx.rsplit("/", 1)[1]
	schema_path = f"schema/snapshot/v1/{name[:-5]}.schema.json"
	try:
		with open(fx) as f, open(schema_path) as s:
			jsonschema.validate(json.load(f), json.load(s))
	except FileNotFoundError:
		print(f"SKIP {fx}: no schema for {name}")
	except Exception as e:  # noqa: BLE001
		failed = True
		print(f"FAIL {fx}: {e}")
if failed:
	sys.exit(1)
print(f"OK: {len(files)} fixtures validate against schema/snapshot/v1")
PYEOF