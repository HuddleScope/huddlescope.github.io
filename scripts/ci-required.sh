#!/usr/bin/env bash
# ci-required.sh: decide the required "Build" check from the results of the
# CI jobs it aggregates (issue #438 / CI-PERF-05).
#
#   NEEDS_JSON='${{ toJSON(needs) }}' \
#   REQUIRED_JOBS='changes test lint security cli e2e' \
#   SKIP_WHEN_NO_GO='test security' \
#   SKIP_WHEN_DOCS_ONLY='e2e' \
#   scripts/ci-required.sh
#
# NEEDS_JSON is the `needs` context of the aggregate job: one entry per job
# with its `result` (success, failure, cancelled, skipped) and `outputs`.
# The check passes only when:
#   - the jobs in NEEDS_JSON are exactly REQUIRED_JOBS (a job added to
#     `needs` but not here, or listed here but missing from `needs`, is a
#     wiring error, never a silent pass);
#   - every required job succeeded, except that a job listed in
#     SKIP_WHEN_NO_GO may be skipped when, and only when, the `changes` job
#     succeeded and reported has_go == "false", and a job listed in the
#     optional SKIP_WHEN_DOCS_ONLY (issue #439) may additionally be skipped
#     when `changes` also reported docs_only == "true" (docs_only implies
#     has_go == "false", so the SKIP_WHEN_NO_GO jobs stay validly skipped on
#     a docs-only change). A skip whose classification was not reported, or
#     a failed/cancelled `changes` job fails the check, and no other job may
#     be skipped at all.
# Failed and cancelled jobs always fail the check.
#
# The decision is printed one job per line and, in Actions, added to the job
# summary. Exit 0 = pass, 1 = fail, 2 = bad input.
#
# Requirements: bash, jq.

set -euo pipefail

: "${NEEDS_JSON:?NEEDS_JSON (the needs context as JSON) is required}"
: "${REQUIRED_JOBS:?REQUIRED_JOBS is required}"
SKIP_WHEN_NO_GO="${SKIP_WHEN_NO_GO:-}"
SKIP_WHEN_DOCS_ONLY="${SKIP_WHEN_DOCS_ONLY:-}"

if ! jq -e 'type == "object"' >/dev/null 2>&1 <<<"$NEEDS_JSON"; then
	echo "::error::NEEDS_JSON is not a JSON object" >&2
	exit 2
fi

# Space-padded word lists, not arrays: works with the bash 3.2 that macOS
# ships. Job ids never contain spaces or glob characters.
required=" $(tr -s '[:space:]' ' ' <<<"$REQUIRED_JOBS")"
skippable=" $(tr -s '[:space:]' ' ' <<<"$SKIP_WHEN_NO_GO")"
skippable_docs=" $(tr -s '[:space:]' ' ' <<<"$SKIP_WHEN_DOCS_ONLY")"
set -f # the lists below are split into words on purpose, never globbed

# member LIST WORD: LIST is a space-padded word list.
member() { case "$1" in *" $2 "*) return 0 ;; esac; return 1; }

# shellcheck disable=SC2086
for job in $skippable; do
	if ! member "$required" "$job"; then
		echo "::error::SKIP_WHEN_NO_GO lists $job, which is not a required job" >&2
		exit 2
	fi
done
# shellcheck disable=SC2086
for job in $skippable_docs; do
	if ! member "$required" "$job"; then
		echo "::error::SKIP_WHEN_DOCS_ONLY lists $job, which is not a required job" >&2
		exit 2
	fi
done
if { [ -n "${skippable// /}" ] || [ -n "${skippable_docs// /}" ]; } && ! member "$required" changes; then
	echo "::error::skip rules need the changes job among the required jobs" >&2
	exit 2
fi

fail=0
report=""
add() { report+="$1"$'\n'; }

for job in $(jq -r 'keys[]' <<<"$NEEDS_JSON"); do
	if ! member "$required" "$job"; then
		add "$job: not a required job (add it to REQUIRED_JOBS or remove it from needs)"
		fail=1
	fi
done

changes_result=$(jq -r '.changes.result // ""' <<<"$NEEDS_JSON")
has_go=$(jq -r '.changes.outputs.has_go // ""' <<<"$NEEDS_JSON")
docs_only=$(jq -r '.changes.outputs.docs_only // ""' <<<"$NEEDS_JSON")
no_go=false
if [ "$changes_result" = "success" ] && [ "$has_go" = "false" ]; then
	no_go=true
fi
docs=false
if [ "$no_go" = true ] && [ "$docs_only" = "true" ]; then
	docs=true
fi

# shellcheck disable=SC2086
for job in $required; do
	result=$(jq -r --arg j "$job" 'if has($j) then .[$j].result // "unknown" else "missing" end' <<<"$NEEDS_JSON")
	case "$result" in
	success)
		add "$job: success"
		;;
	skipped)
		if member "$skippable" "$job" && [ "$no_go" = true ]; then
			add "$job: skipped (allowed: no Go changes)"
		elif member "$skippable_docs" "$job" && [ "$docs" = true ]; then
			add "$job: skipped (allowed: docs-only change)"
		else
			add "$job: skipped (NOT allowed: changes=$changes_result, has_go=${has_go:-unset}, docs_only=${docs_only:-unset})"
			fail=1
		fi
		;;
	missing)
		add "$job: missing from needs"
		fail=1
		;;
	*)
		add "$job: $result"
		fail=1
		;;
	esac
done

verdict="pass"
[ "$fail" -eq 0 ] || verdict="FAIL"

printf '%s' "$report"
if [ -n "${GITHUB_STEP_SUMMARY:-}" ]; then
	{
		echo "### Build (required check): $verdict"
		echo
		printf '%s' "$report" | sed 's/^/- /'
	} >>"$GITHUB_STEP_SUMMARY"
fi

if [ "$fail" -ne 0 ]; then
	echo "::error::Build requires every mandatory CI job to succeed (or be validly skipped)"
	exit 1
fi
echo "Build: all mandatory CI jobs passed"
