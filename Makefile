# Makefile for HuddleScope monorepo
# HS-001 baseline.

SHELL := /bin/bash
.ONESHELL:
.SHELLFLAGS := -e -o pipefail -c
.DELETE_ON_ERROR:
.SUFFIXES: .go .mod

GO ?= go
GOFMT ?= gofmt
# Tool executables (issue #435). Each honours an environment override: CI
# points them at the cached, verified binaries built from tools/ci-tools.txt
# (.github/actions/setup-ci-tool). Local defaults are unchanged; `make tools`
# installs the pinned versions into TOOLS_BIN.
GOLANGCI_LINT ?= golangci-lint
GOLINT ?= $(GOLANGCI_LINT) run ./...
GOCOVER ?= $(GO) tool cover
GOSEC ?= ~/go/bin/gosec
GOVULNCHECK ?= ~/go/bin/govulncheck
TOOLS_BIN ?= $(HOME)/go/bin

PREFIX ?= dist

# Default target: help
help: ## Show this help message
	@awk 'BEGIN {FS = ":.*?## "} /^[a-zA-Z_-]+:.*?## / {printf "  %-20s %s\n", $$1, $$2}' $(MAKEFILE_LIST)

# Format
fmt: ## Format Go files with gofmt (and goimports if available)
	@$(GOFMT) -l -w $$(find . -type f -name '*.go' -not -path './vendor/*' -not -path './dist/*')

# Lint
lint: ## Run golangci-lint on all packages
	$(GOLINT)

# Test (issue #436 / CI-PERF-03)
# The ordinary suite runs exactly once, with the race detector and atomic
# coverage together (scripts/test-suite.sh), and writes two reports:
# COVER_PROFILE (merged coverage profile) and TEST_EVENTS (`go test -json`
# events). The coverage gate reads them without running any test. The full
# `go vet ./...` stays a separate, blocking step that runs first.
COVER_PROFILE ?= coverage.out
TEST_EVENTS ?= test-events.jsonl

test: ## Run full go vet, then the race + coverage suite once (writes COVER_PROFILE, TEST_EVENTS)
	$(GO) vet ./...
	GO="$(GO)" bash scripts/test-suite.sh "$(COVER_PROFILE)" "$(TEST_EVENTS)"

# Coverage
coverage: ## Run the race + coverage suite once and print per-function coverage
	GO="$(GO)" bash scripts/test-suite.sh "$(COVER_PROFILE)" "$(TEST_EVENTS)"
	$(GOCOVER) -func="$(COVER_PROFILE)"

# Pinned linters and scanners (issue #435): build golangci-lint, gosec and
# govulncheck at the versions in tools/ci-tools.txt (the versions CI uses)
# into TOOLS_BIN, skipping any that already match. golangci-lint is taken
# from PATH unless GOLANGCI_LINT points at $(TOOLS_BIN)/golangci-lint.
tools: ## Install the pinned linters/scanners from tools/ci-tools.txt into TOOLS_BIN (default ~/go/bin)
	@bash scripts/ci-tools.sh install lint "$(TOOLS_BIN)"

# Security
# Note: gosec and govulncheck binaries live in ~/go/bin (`make tools` installs
# the pinned versions there; CI uses its cached copies via GOSEC/GOVULNCHECK).
# Override with GOSEC / GOVULNCHECK env vars if installed elsewhere.
# The shared Go build cache is left alone (issue #434): clearing it before
# each scanner (an HS-002 workaround for scanners built with an older Go
# toolchain) did not change their findings or their own run time, but forced
# every later step (coverage, build, E2E) to recompile from scratch. If a
# scanner reports a toolchain mismatch, rebuild it with the active Go
# (`go install <tool>@<version>`) instead.
security: ## Run gosec security scanner and govulncheck (fails CI on findings)
	$(GOSEC) -exclude-rules="internal/adapters/storage/sqlite/backup.go:G304,G703;internal/adapters/storage/sqlite/retentionpkg.go:G304;internal/cli/retention.go:G104" ./...
	$(GOVULNCHECK) ./...

# Coverage gate: >= 80% for internal/application, config and domain, >= 70%
# for every other internal package with production code (runner exempt).
# check-coverage runs the suite once itself; check-coverage-report reads the
# reports `make test` wrote, runs zero tests and fails if they are missing.
check-coverage: ## Enforce per-package coverage (runs the suite once into a temp dir)
	@GO="$(GO)" bash ./scripts/coverage-check.sh

check-coverage-report: ## Enforce per-package coverage from the reports of `make test` (runs no tests)
	@GO="$(GO)" bash ./scripts/coverage-check.sh --profile "$(COVER_PROFILE)" --events "$(TEST_EVENTS)"

# Build
# Build stamping (issue #161 AC-1/AC-3): overridable GOOS/GOARCH/GOARM/VERSION/
# COMMIT/BUILT_AT. Defaults keep `make build` producing exactly one binary at
# dist/huddlescope with a sane stamped version resolved from the repo.
# BUILT_AT defaults to SOURCE_DATE_EPOCH (if set) for reproducible builds,
# else the HEAD commit timestamp, else "dev" — a deterministic stamp is what
# makes same-commit + same-version builds byte-identical (AC-3).
GOOS ?= $(shell go env GOOS)
GOARCH ?= $(shell go env GOARCH)
GOARM ?=
CGO_ENABLED ?= 0
VERSION ?= $(shell bash scripts/resolve-version.sh 2>/dev/null || echo dev)
COMMIT ?= $(shell git rev-parse --short HEAD 2>/dev/null || echo unknown)
BUILT_AT ?= $(shell if [ -n "${SOURCE_DATE_EPOCH:-}" ]; then date -u -r "${SOURCE_DATE_EPOCH}" +%Y-%m-%dT%H:%M:%SZ 2>/dev/null || date -u -d "@${SOURCE_DATE_EPOCH}" +%Y-%m-%dT%H:%M:%SZ; elif git log -1 --format=%ct >/dev/null 2>&1; then git log -1 --format=%ct | { read -r ts; date -u -r "$$ts" +%Y-%m-%dT%H:%M:%SZ 2>/dev/null || date -u -d "@$$ts" +%Y-%m-%dT%H:%M:%SZ; } || echo dev; else echo dev; fi)

build: ## Build unified huddlescope binary to dist/ (stamped, static, -trimpath)
	@mkdir -p $(PREFIX)
	CGO_ENABLED=$(CGO_ENABLED) GOOS=$(GOOS) GOARCH=$(GOARCH) GOARM=$(GOARM) \
	$(GO) build -trimpath \
		-ldflags="-s -w \
			-X github.com/HuddleScope/huddlescope.github.io/internal/cli.cliVersion=$(VERSION) \
			-X github.com/HuddleScope/huddlescope.github.io/internal/cli.cliCommit=$(COMMIT) \
			-X github.com/HuddleScope/huddlescope.github.io/internal/cli.cliBuiltAt=$(BUILT_AT)" \
		-o $(PREFIX)/huddlescope ./cmd/huddlescope

# cross-build builds the release matrix (linux amd64/arm64/armv7l + darwin/arm64
# dev artifact) with the same stamping/flags as the release workflow. Convenience
# for local reproducible-build verification (AC-3/AC-7).
# Targets are enumerated as "os:arch[:goarm]" to avoid shell-splitting on "/".
RELEASE_TARGETS ?= linux:amd64 linux:arm64 linux:arm:7 darwin:arm64
cross-build: ## Build the release matrix (static, stamped) into dist/
	@mkdir -p $(PREFIX)
	@for target in $(RELEASE_TARGETS); do \
		os=""; arch=""; goarm=""; \
		IFS=':' read -r os arch goarm <<< "$$target"; \
		name="huddlescope_$(VERSION)_$${os}_$${arch}"; \
		if [ -n "$$goarm" ]; then name="$${name}v$${goarm}"; fi; \
		echo "Building $${os}/$${arch} -> $(PREFIX)/$${name}"; \
		CGO_ENABLED=$(CGO_ENABLED) GOOS=$${os} GOARCH=$${arch} GOARM=$${goarm} \
		$(GO) build -trimpath \
			-ldflags="-s -w \
				-X github.com/HuddleScope/huddlescope.github.io/internal/cli.cliVersion=$(VERSION) \
				-X github.com/HuddleScope/huddlescope.github.io/internal/cli.cliCommit=$(COMMIT) \
				-X github.com/HuddleScope/huddlescope.github.io/internal/cli.cliBuiltAt=$(BUILT_AT)" \
			-o $(PREFIX)/$${name} ./cmd/huddlescope; \
	done

# docker-build builds the multi-stage runtime image locally (AC-5). Not run in
# CI (no Docker on check runs); the Dockerfile text-invariant unit test is the gate.
docker-build: ## Build the huddlescope runtime image locally
	docker build --build-arg VERSION=$(VERSION) --build-arg COMMIT=$(COMMIT) --build-arg BUILT_AT=$(BUILT_AT) -t huddlescope:$(VERSION) .

build-huddlescope: build ## Build unified huddlescope binary to dist/ (alias)

retention: build ## Run retention locally: export expiring rows to archive/retention, then apply
	./$(PREFIX)/huddlescope retention run

.PHONY: build build-huddlescope cross-build docker-build retention

# Check (CI pipeline)
# The test suite runs once: `make test` writes the reports and the coverage
# gate only reads them (issue #436).
check: ## Run format, lint, vet + tests (once), coverage gate and security checks
	@set -e; \
	$(MAKE) fmt; \
	$(MAKE) lint; \
	$(MAKE) test; \
	$(MAKE) check-coverage-report; \
	$(MAKE) security; \
	echo "All checks passed."

# Clean
clean: ## Remove build artifacts
	$(RM) -r $(PREFIX)
	$(RM) $(COVER_PROFILE) $(TEST_EVENTS)

# Site (Hugo)
# Hugo is pinned in tools/hugo/go.mod (issue #289) and run through
# scripts/hugo.sh, so local builds and CI use the same version and Dependabot
# keeps it current. Override with HUGO=hugo to use a system install.
HUGO ?= scripts/hugo.sh

site: ## Local development build of web/ in place (not for publication; see site-build)
	$(MAKE) site-check-hugo
	$(HUGO) -s web

# Production build (issue #251 / PUB-05): renders ONLY the validated
# site-snapshot archive SNAPSHOT, in a fresh copy of the Hugo source, into a
# clean SITE_OUT. Fails (and removes SITE_OUT) without a valid snapshot; it
# never falls back to web/fixtures or to data already in web/.
SNAPSHOT ?=
SITE_OUT ?= web/public
site-build: ## Production Hugo build from a validated snapshot (SNAPSHOT=dist/site-snapshot.tar.gz [SITE_OUT=web/public] [GAMES=none|live|<path>])
	@HUGO="$(HUGO)" HUDDLESCOPE="$(PREFIX)/huddlescope" bash scripts/site-build.sh --snapshot "$(SNAPSHOT)" --out "$(SITE_OUT)" --games "$(GAMES)"

GAMES ?= none

site-build-test: ## Test the production build entry point with synthetic snapshots (offline)
	@HUGO="$(HUGO)" HUDDLESCOPE="$(PREFIX)/huddlescope" bash scripts/site-build-test.sh

site-check-hugo:
	@echo "Hugo version: $$($(HUGO) version | head -1)"

site-test: ## Fixture site verification in a temp workspace (never touches web/)
	@HUGO="$(HUGO)" bash scripts/site-test.sh

site-archive-perf: ## Paired Hugo render benchmark for the date archive (issue #573)
	@HUGO="$(HUGO)" bash scripts/archive-perf.sh

css-check: ## Check web/assets/css/main.css follows the design system rules (tokens, no duplicate selectors)
	@bash scripts/css-check.sh

site-seed: ## Copy committed sample fixtures into web/data for local development
	@mkdir -p web/data
	cp web/fixtures/homepage.json web/fixtures/feeds.json web/fixtures/sources.json web/data/
	@echo "Seeded web/data with fixtures (untracked; rm to remove)"

site-watch: ## Run Hugo in watch mode for local development
	$(MAKE) site-check-hugo
	$(HUGO) server -s web

# Visual regression, WCAG 2.2 AA and release-integrity tests (issue #150):
# the fixture site built through the production path, tested with
# Playwright in the pinned Docker image. See docs/visual-testing.md.
visual-build: ## Build the deterministic visual-test site into dist/visual-site (production build path)
	@HUGO="$(HUGO)" HUDDLESCOPE="$(PREFIX)/huddlescope" bash scripts/visual-build.sh

visual-test: ## Visual regression + accessibility suite in Docker (UPDATE=1 refreshes the baselines)
	@HUGO="$(HUGO)" HUDDLESCOPE="$(PREFIX)/huddlescope" bash scripts/visual-test.sh $(if $(UPDATE),--update-snapshots)

live-smoke-test: ## Offline tests of the post-deploy smoke check (scripts/live-smoke.sh)
	@HUGO="$(HUGO)" HUDDLESCOPE="$(PREFIX)/huddlescope" bash scripts/live-smoke-test.sh

release-gate: ## Run the end-to-end release gate script
	@bash scripts/release-gate.sh

# e2e runs the offline end-to-end matrix (issue #165 / HS-PORT-09 / AC-1, AC-2):
# every internal/e2e test with the `e2e` build tag: the binary suites, the 8
# failover scenarios against the real sqlite-file backend and the guard
# self-tests. `make test` / `go test ./...` compiles none of them (issue #437).
# Purely offline: the fixture server binds 127.0.0.1, DBs live in temp dirs,
# no TURSO_* / GITHUB_* env. The CLI is built once: pass E2E_BINARY (absolute
# path, e.g. $(CURDIR)/dist/huddlescope after `make build`; optionally
# E2E_BINARY_SHA256) to reuse a binary of this checkout, or leave it empty
# and the suite runs `make build` once into a temp dir.
E2E_BINARY ?=
E2E_BINARY_SHA256 ?=
e2e: ## Run the offline e2e matrix (binary + failover suites; make test does not run this)
	@E2E_BINARY="$(E2E_BINARY)" E2E_BINARY_SHA256="$(E2E_BINARY_SHA256)" bash scripts/e2e-matrix.sh

# Phony targets
.PHONY: help tools fmt lint test coverage check-coverage check-coverage-report security build check clean css-check site site-build site-build-test site-check-hugo site-test site-archive-perf site-seed site-watch visual-build visual-test live-smoke-test release-gate e2e retention cross-build docker-build