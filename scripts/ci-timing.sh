#!/usr/bin/env bash
# ci-timing.sh: CI timing measurements (issue #434 / CI-PERF-01).
#
#   ci-timing.sh summary JOB_NAME
#       In a GitHub Actions job: append this job's step durations, Go and
#       tool-binary cache state and runner image to $GITHUB_STEP_SUMMARY.
#       Reads only the Actions jobs API for the current run (GITHUB_TOKEN, actions: read)
#       and a fixed allow-list of non-secret values; it never dumps the
#       environment. Informational: it always exits 0, so it can never fail
#       or slow down a check beyond one API call.
#
#   ci-timing.sh runs [LIMIT] [WORKFLOW]
#       Locally (gh CLI): completed runs of WORKFLOW (default ci.yml), one
#       TSV row each: run id, commit, event, conclusion, input class (go when
#       the build job ran its Go test step, non-go when it skipped it), queue
#       seconds, wall minutes, build job minutes, total runner-minutes. Then
#       median / p90 per input class for successful runs. The build job is
#       the job with the Go test step: "Build" before issue #437, "Test and
#       verify" until #438, "Test (race + coverage)" since (the required
#       "Build" check is now an aggregate). Since #438 that job is skipped
#       as a whole on a non-Go change, which classifies the run as non-go.
#
#   ci-timing.sh go-tests [go test args...]
#       Locally: run `go test -json` (default: ./... -race) and list the
#       slowest packages and tests from the JSON events.
#
# Requirements: bash, jq; gh for `summary` and `runs`.

set -euo pipefail

mode="${1:-}"
shift || true

case "$mode" in
summary)
	job="${1:?usage: ci-timing.sh summary JOB_NAME}"
	out="${GITHUB_STEP_SUMMARY:-/dev/stdout}"
	{
		echo "### CI timing: ${job}"
		echo
		echo "- Runner image: ${ImageOS:-unknown} ${ImageVersion:-unknown} (${RUNNER_OS:-?}/${RUNNER_ARCH:-?})"
		echo "- Go module/build cache restored (setup-go cache-hit): ${GO_CACHE_HIT:-unknown}"
		echo "- Tool binary cache exact hit (issue #435): hugo=${HUGO_CACHE_HIT:-n/a}, lint=${LINT_CACHE_HIT:-n/a}"
		echo "- Go source changes in this run: ${HAS_GO:-unknown}"
		if command -v go >/dev/null 2>&1; then
			echo "- Go: $(go env GOVERSION 2>/dev/null || echo unknown); build cache size at end: $(du -sh "$(go env GOCACHE 2>/dev/null)" 2>/dev/null | cut -f1 || echo unknown)"
		fi
		echo
	} >>"$out"
	if ! steps=$(gh api "repos/${GITHUB_REPOSITORY}/actions/runs/${GITHUB_RUN_ID}/attempts/${GITHUB_RUN_ATTEMPT:-1}/jobs?per_page=100" \
		--jq ".jobs[] | select(.name == \"${job}\") | .steps" 2>/dev/null) || [ -z "$steps" ]; then
		echo "Step timings unavailable (jobs API not reachable)." >>"$out"
		exit 0
	fi
	jq -r '
		def secs: if .started_at and .completed_at
			then ((.completed_at | fromdateiso8601) - (.started_at | fromdateiso8601)) else null end;
		"| Step | Result | Seconds |", "|---|---|---:|",
		(.[] | select(.status == "completed")
			| "| \(.name) | \(.conclusion) | \(secs // "n/a") |"),
		"",
		"Completed steps total: \([.[] | select(.status == "completed") | secs // 0] | add // 0) s (this summary step and post-job cache save not included)."
	' <<<"$steps" >>"$out" || echo "Step timings unavailable (unexpected API response)." >>"$out"
	exit 0
	;;

runs)
	limit="${1:-50}"
	workflow="${2:-ci.yml}"
	repo="${GH_REPO:-$(gh repo view --json nameWithOwner -q .nameWithOwner)}"
	printf 'run\tcommit\tevent\tconclusion\tclass\tqueue_s\twall_min\tbuild_min\trunner_min\n'
	rows=""
	for id in $(gh run list --repo "$repo" --workflow "$workflow" --limit "$limit" \
		--json databaseId,status --jq '.[] | select(.status == "completed") | .databaseId'); do
		run=$(gh api "repos/$repo/actions/runs/$id")
		jobs=$(gh api "repos/$repo/actions/runs/$id/jobs?per_page=100")
		row=$(jq -rn --argjson r "$run" --argjson j "$jobs" '
			def t: fromdateiso8601;
			def mins(a; b): ((b | t) - (a | t)) / 60;
			($j.jobs | map(select(.completed_at != null))) as $jobs
			| def gostep: .name == "Test (race, vet)" or .name == "Test (vet, race + coverage)";
			  ($jobs | map(select(.steps // [] | any(gostep))) | first) as $b
			| ($b.steps // [] | map(select(gostep)) | first | .conclusion // "") as $go
			| [ $r.id, $r.head_sha[0:7], $r.event, $r.conclusion,
				(if $go == "success" then "go"
				 elif $go == "skipped" or ($j.jobs | any(.name == "Test (race + coverage)" and .conclusion == "skipped")) then "non-go"
				 else "unknown" end),
				([$jobs[] | (.started_at | t) - (.created_at | t)] | max // 0),
				(mins($r.run_started_at; $r.updated_at) * 10 | round / 10),
				(if $b then (mins($b.started_at; $b.completed_at) * 10 | round / 10) else "n/a" end),
				([$jobs[] | mins(.started_at; .completed_at)] | add // 0 | . * 10 | round / 10)
			] | @tsv')
		printf '%s\n' "$row"
		rows+="$row"$'\n'
	done
	printf '\n'
	printf '%s' "$rows" | jq -R -s -r '
		def pct(q): sort | .[((length - 1) * q | round)];
		split("\n") | map(select(length > 0) | split("\t"))
		| map(select(.[3] == "success"))
		| group_by(.[4])[]
		| . as $g
		| "\($g[0][4]) n=\(length): " + ([
			[["wall", 6], ["build", 7], ["runner-minutes", 8]][] as [$k, $i]
			| [$g[] | .[$i] | tonumber? // empty] as $v
			| "\($k) median=\($v | pct(0.5)) p90=\($v | pct(0.9))"
		  ] | join("; "))
	'
	;;

go-tests)
	[ "$#" -gt 0 ] || set -- ./... -race
	tmp=$(mktemp)
	trap 'rm -f "$tmp"' EXIT
	status=0
	go test -json "$@" >"$tmp" || status=$?
	echo "Slowest packages (seconds):"
	jq -r 'select(.Action == "pass" or .Action == "fail") | select(.Test == null)
		| "\(.Elapsed)\t\(.Action)\t\(.Package)"' "$tmp" | sort -rn | head -15
	echo
	echo "Slowest tests (seconds):"
	jq -r 'select(.Action == "pass" or .Action == "fail") | select(.Test != null)
		| "\(.Elapsed)\t\(.Action)\t\(.Package) \(.Test)"' "$tmp" | sort -rn | head -20
	exit "$status"
	;;

*)
	sed -n '2,25p' "$0" | sed 's/^# \{0,1\}//'
	exit 2
	;;
esac
