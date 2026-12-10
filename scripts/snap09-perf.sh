#!/usr/bin/env bash
# SNAP-09 resource-consumption measurement (issue #458).
#
# Runs the snapshot pipeline benchmarks at the configured synthetic scales and
# reports per-stage wall time, committed heap and v1 artifact byte accounting
# (expanded and gzip-compressed). The numbers feed the canary report in
# docs/snap-09-resource-report.md; the report records what this produced on
# the measurement host.
#
# Usage:
#   bash scripts/snap09-perf.sh [scales...]   # default: "400 4000"
#   HSC_PERF_BENCHTIME=3x bash scripts/snap09-perf.sh
#
# No private production payload is read or written: every input is synthetic.

set -euo pipefail
cd "$(dirname "${BASH_SOURCE[0]}")/.."

SCALES=("$@")
if [ "${#SCALES[@]}" -eq 0 ]; then
  SCALES=(400 4000)
fi
# Fixed iteration counts: the benchmark's setup phase (priming the repository)
# dwarfs the timed phase at large scales, so time-based auto-scaling would run
# for hours. "1x"/"3x" bounds the wall time; repeat runs for variance.
BENCHTIME="${HSC_PERF_BENCHTIME:-1x}"
OUT_DIR="$(mktemp -d)"
trap 'rm -rf "$OUT_DIR"' EXIT

echo "==> SNAP-09 resource measurement (benchtime=$BENCHTIME, scales=${SCALES[*]})"
for scale in "${SCALES[@]}"; do
  echo
  echo "--- scale: $scale entries ---"
  artifact="$OUT_DIR/artifact-$scale.json"
  HSC_BENCH_ENTRIES="$scale" HSC_BENCH_ARTIFACT="$artifact" \
    go test ./internal/application -run XXX \
    -bench 'BenchmarkSnap09' -benchtime="$BENCHTIME" -benchmem -count=1
  if [ -f "$artifact" ]; then
    expanded=$(wc -c < "$artifact" | tr -d ' ')
    compressed=$(gzip -9 -c "$artifact" | wc -c | tr -d ' ')
    echo "artifact bytes: expanded=$expanded compressed=$compressed"
  fi
done
echo
echo "==> done; record the table above in docs/snap-09-resource-report.md"