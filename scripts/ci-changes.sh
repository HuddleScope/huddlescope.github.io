#!/usr/bin/env bash
# scripts/ci-changes.sh — conservative change classification for CI
# (issue #439 / CI-PERF-06). Replaces the old "Detect Go changes" grep with
# a tested matrix so unrelated CI work is skipped only when it provably
# cannot matter, and every uncertain input fails safe to "run everything".
#
# Usage (the workflow sets the mode; tests and local use can too):
#   CI_CHANGES_MODE=files <ci-changes.sh        # git --name-status lines on stdin
#   CI_CHANGES_MODE=pr                          # pull_request: CI_CHANGES_BASE...CI_CHANGES_HEAD
#   CI_CHANGES_MODE=push                        # push: CI_CHANGES_BEFORE..CI_CHANGES_HEAD
#
# The diff is computed locally with git (fetch-depth: 0 checkout), never with
# the compare API, so there is no pagination to truncate and no 300-file cap:
# renames are seen as renames (both paths are classified), deletions as
# deletions, and an initial push, a force push or a missing revision is a
# fail-safe "everything changed" instead of a silent undercount.
#
# Categories (see docs/ci-performance.md for the matrix):
#   go        anything whose change must run the Go checks: Go sources and
#             modules, Makefile, Dockerfile, .golangci.yml, conf/, tools/
#             (except tools/hugo/, whose only consumer, Hugo, runs in every
#             job anyway), scripts/, .github/ (workflows and actions), any
#             */testdata/ (Go tests read committed fixtures), *.sql (the
#             embedded SQLite migrations), web/fixtures/ (Go tests assert
#             against them) and — fail-safe — every path not listed below.
#   site      rendered-site inputs covered by the always-on site checks
#             (scripts/site-test.sh in cli, the visual suite in site-qa):
#             web/ (outside fixtures) and tests/.
#   scheduler scheduler/ worker code: the scheduler job runs on every run
#             anyway (it is required by the ruleset on its own name).
#   docs      docs/ and Markdown: cannot affect any check.
#
# Outputs (GITHUB_OUTPUT when set, KEY=VALUE on stdout otherwise):
#   has_go     true when any changed file (or, for a rename, either side)
#              is in the go category, or the diff could not be determined.
#   docs_only  true only when the change was determined and consists solely
#              of docs-category files. Implies has_go=false.
#
# Exit 0 on success, 2 on bad usage. An uncertain diff exits 0 with
# has_go=true: skipping is an optimization, never a correctness decision.

set -euo pipefail

MODE="${CI_CHANGES_MODE:-files}"

emit() {
	echo "$1=$2"
	if [ -n "${GITHUB_OUTPUT:-}" ]; then
		echo "$1=$2" >>"$GITHUB_OUTPUT"
	fi
}

# classify PATH: prints one category. The catch-all is "go": a path this
# script does not know is treated as if it could affect the Go checks.
classify() {
	case "$1" in
	.github/* | conf/* | scripts/* | Dockerfile | Dockerfile.* | Makefile | .golangci.yml | go.mod | go.sum | *.go)
		echo go
		;;
	tools/hugo/*)
		# The pinned Hugo build (issue #289): consumed by scripts/hugo.sh,
		# which the always-on cli and site-qa jobs run on every change.
		echo site
		;;
	tools/*)
		echo go
		;;
	*/testdata/*)
		echo go
		;;
	*.sql)
		# Embedded migrations (internal/adapters/storage/sqlite/migrations)
		# and any other SQL: Go behavior depends on it.
		echo go
		;;
	scheduler/*)
		echo scheduler
		;;
	tests/*)
		echo site
		;;
	web/fixtures/*)
		# Go tests (internal/adapters/hugo production fixture checks) assert
		# against the committed fixtures, so they behave like Go changes.
		echo go
		;;
	web/*)
		echo site
		;;
	docs/* | *.md | LICENSE | LICENSE.*)
		echo docs
		;;
	*)
		echo go
		;;
	esac
}

HAS_GO=false
DOCS_ONLY=false
N_GO=0
N_SITE=0
N_SCHED=0
N_DOCS=0
N_FILES=0
UNCERTAIN=""

# classify_line NAME-STATUS-LINE: classifies every path a line names
# (a rename or copy names two: the old path and the new one).
classify_line() {
	line="$1"
	# Split on tabs; a rename line is "R<score>\told\tnew".
	status=${line%%$'\t'*}
	rest=${line#*$'\t'}
	case "$status" in
	R* | C*)
		old=${rest%%$'\t'*}
		new=${rest#*$'\t'}
		classify_path "$old"
		[ "$old" = "$new" ] || classify_path "$new"
		;;
	*)
		classify_path "$rest"
		;;
	esac
}

classify_path() {
	cat=$(classify "$1")
	N_FILES=$((N_FILES + 1))
	case "$cat" in
	go)
		N_GO=$((N_GO + 1))
		HAS_GO=true
		;;
	site) N_SITE=$((N_SITE + 1)) ;;
	scheduler) N_SCHED=$((N_SCHED + 1)) ;;
	docs) N_DOCS=$((N_DOCS + 1)) ;;
	esac
}

# fail_safe reason: the diff could not be determined with certainty, so
# every check runs (issue #439: unknown/truncated/unavailable diffs fail
# safe to all affected checks).
fail_safe() {
	echo "::notice::change classification is not certain ($1): every check runs"
	HAS_GO=true
	DOCS_ONLY=false
	N_GO=0
	N_SITE=0
	N_SCHED=0
	N_DOCS=0
	N_FILES=0
	UNCERTAIN="$1"
}

REPO_ROOT="$(cd "$(dirname "$0")/.." && pwd)"

case "$MODE" in
files)
	while IFS= read -r line; do
		[ -n "$line" ] && classify_line "$line"
	done
	;;
pr)
	BASE="${CI_CHANGES_BASE:-}"
	HEAD="${CI_CHANGES_HEAD:-}"
	if [ -z "$BASE" ] || [ -z "$HEAD" ]; then
		fail_safe "pull request is missing its base or head revision"
	elif ! git -C "$REPO_ROOT" cat-file -e "${BASE}^{commit}" 2>/dev/null; then
		fail_safe "base revision $BASE is not in the local history"
	elif ! git -C "$REPO_ROOT" cat-file -e "${HEAD}^{commit}" 2>/dev/null; then
		fail_safe "head revision $HEAD is not in the local history"
	else
		# Three dots: the merge-base diff, i.e. exactly what the PR brings.
		if ! DIFF=$(git -C "$REPO_ROOT" diff --name-status "${BASE}...${HEAD}" 2>/dev/null); then
			fail_safe "git diff $BASE...$HEAD failed"
		else
			while IFS= read -r line; do
				[ -n "$line" ] && classify_line "$line"
			done <<<"$DIFF"
		fi
	fi
	;;
push)
	BEFORE="${CI_CHANGES_BEFORE:-}"
	HEAD="${CI_CHANGES_HEAD:-}"
	if [ -z "$BEFORE" ] || [ "$BEFORE" = "0000000000000000000000000000000000000000" ]; then
		fail_safe "initial push (no previous revision)"
	elif [ -z "$HEAD" ]; then
		fail_safe "push is missing its head revision"
	elif ! git -C "$REPO_ROOT" cat-file -e "${BEFORE}^{commit}" 2>/dev/null; then
		fail_safe "previous revision $BEFORE is gone (force push or pruned history)"
	elif ! git -C "$REPO_ROOT" cat-file -e "${HEAD}^{commit}" 2>/dev/null; then
		fail_safe "head revision $HEAD is not in the local history"
	else
		if ! DIFF=$(git -C "$REPO_ROOT" diff --name-status "${BEFORE}" "${HEAD}" 2>/dev/null); then
			fail_safe "git diff $BEFORE..$HEAD failed"
		else
			while IFS= read -r line; do
				[ -n "$line" ] && classify_line "$line"
			done <<<"$DIFF"
		fi
	fi
	;;
*)
	echo "::error::CI_CHANGES_MODE must be files, pr or push (got: $MODE)" >&2
	exit 2
	;;
esac

if [ "$N_FILES" -gt 0 ] && [ "$N_DOCS" -eq "$N_FILES" ] && [ -z "$UNCERTAIN" ]; then
	DOCS_ONLY=true
fi

if [ -n "${GITHUB_OUTPUT:-}" ]; then
	emit has_go "$HAS_GO"
	emit docs_only "$DOCS_ONLY"
else
	echo "has_go=$HAS_GO"
	echo "docs_only=$DOCS_ONLY"
fi

summary="go=$N_GO site=$N_SITE scheduler=$N_SCHED docs=$N_DOCS files=$N_FILES"
[ -n "$UNCERTAIN" ] && summary="UNCERTAIN ($UNCERTAIN) -> has_go=true"
echo "classification: $summary"
if [ -n "${GITHUB_STEP_SUMMARY:-}" ]; then
	{
		echo "### Change classification"
		echo
		echo "- $summary"
		echo "- has_go=$HAS_GO, docs_only=$DOCS_ONLY"
	} >>"$GITHUB_STEP_SUMMARY"
fi