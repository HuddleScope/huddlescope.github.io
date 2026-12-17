package cli

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// repoRoot returns the path to the repository root relative to this test file
// (internal/cli -> ../../). The Dockerfile and workflows live at the root.
func repoRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	require.NoError(t, err)
	return filepath.Join(dir, "..", "..")
}

// TestDockerfileSafeguards (issue #161 AC-5) parses the Dockerfile text and
// asserts the structural invariants that make the runtime image minimal and
// safe: multi-stage, CGO_ENABLED=0 in the build stage, -trimpath, CA certs in
// the runtime stage, a non-root USER, the binary at /usr/local/bin/huddlescope,
// an ENTRYPOINT pointing at it, and no COPY of .env or credentials into any
// layer. The text-parse gate stands in for a Docker build in CI (no Docker on
// check runs).
func TestDockerfileSafeguards(t *testing.T) {
	root := repoRoot(t)
	data, err := os.ReadFile(filepath.Join(root, "Dockerfile"))
	require.NoError(t, err, "Dockerfile must exist at repo root")
	content := string(data)

	// Multi-stage: at least two FROM lines.
	fromCount := len(regexp.MustCompile(`(?im)^\s*FROM\s+`).FindAllString(content, -1))
	assert.GreaterOrEqual(t, fromCount, 2, "Dockerfile must be multi-stage (>=2 FROM)")

	// Build stage uses CGO_ENABLED=0 + -trimpath (static, reproducible).
	assert.Contains(t, content, "CGO_ENABLED=0", "build stage must set CGO_ENABLED=0")
	assert.Contains(t, content, "-trimpath", "build stage must use -trimpath")

	// Issue #590: cross-compile without emulation. The build stage must run on
	// the *build* platform and take its target from BuildKit, so an amd64
	// runner produces the arm64 variant Go-native instead of through QEMU.
	assert.Contains(t, content, "FROM --platform=$BUILDPLATFORM",
		"build stage must be pinned to the build platform so arm64 needs no QEMU (issue #590)")
	assert.Contains(t, content, "ARG TARGETARCH", "build stage must accept BuildKit's TARGETARCH (issue #590)")
	assert.Contains(t, content, "GOARCH=", "build must select GOARCH from the target platform (issue #590)")

	// Build stage uses the stamped ldflags (version/commit/built).
	assert.Contains(t, content, "cli.cliVersion=", "build stage must stamp cliVersion")
	assert.Contains(t, content, "cli.cliCommit=", "build stage must stamp cliCommit")
	assert.Contains(t, content, "cli.cliBuiltAt=", "build stage must stamp cliBuiltAt")

	// Runtime stage installs CA certs (Turso HTTPS).
	assert.Contains(t, content, "ca-certificates", "runtime stage must install ca-certificates")

	// Binary lands at /usr/local/bin/huddlescope.
	assert.Contains(t, content, "/usr/local/bin/huddlescope",
		"binary must be installed at /usr/local/bin/huddlescope")

	// Non-root USER. The line must set a numeric uid/gid or a non-root name;
	// root is uid 0, so the USER value must not be "0" or "root".
	var userLine string
	for _, line := range strings.Split(content, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "USER") {
			userLine = trimmed
			break
		}
	}
	require.NotEmpty(t, userLine, "Dockerfile must set a USER")
	userValue := strings.TrimPrefix(userLine, "USER")
	userValue = strings.TrimSpace(userValue)
	assert.NotEqual(t, "0", userValue, "USER must not be root (uid 0)")
	assert.NotEqual(t, "root", userValue, "USER must not be root")

	// ENTRYPOINT points at the installed binary.
	assert.Contains(t, content, `ENTRYPOINT ["/usr/local/bin/huddlescope"]`,
		"ENTRYPOINT must be the installed binary")

	// No COPY of .env or credential files into any layer. Only match actual
	// COPY *instruction* lines (after whitespace), not comments or prose: a
	// COPY whose arguments reference a .env or a credentials file.
	for _, re := range []*regexp.Regexp{
		regexp.MustCompile(`(?im)^\s*COPY\s+[^\n]*\.env`),
		regexp.MustCompile(`(?im)^\s*COPY\s+[^\n]*credentials`),
		regexp.MustCompile(`(?im)^\s*COPY\s+[^\n]*\.env\.`),
	} {
		assert.False(t, re.MatchString(content),
			"must not COPY any .env/credentials file into a layer (matched %s)", re)
	}
	assert.False(t,
		regexp.MustCompile(`(?im)^\s*COPY\s+--from=build\s+/src\b`).MatchString(content),
		"must not copy the whole source tree into the runtime image")
}

// TestNoImagePushWorkflow (issue #161 AC-6, updated for issues #204 and #590)
// is a codebase invariant: no GitHub workflow may push or log in to a
// container registry except the approved image-publication workflows. It uses
// docker actions (login-action / build-push-action) rather than a literal
// `docker push`/`docker login` shell command, but is allowlisted explicitly so
// the intent is unambiguous and future-proof: any *other* workflow that ever
// gains a registry login/push (or a new workflow that isn't on the allowlist)
// fails the PR.
func TestNoImagePushWorkflow(t *testing.T) {
	root := repoRoot(t)
	wfDir := filepath.Join(root, ".github", "workflows")
	entries, err := os.ReadDir(wfDir)
	require.NoError(t, err, "workflows dir must exist")

	// The approved image-publication workflows (issues #204, #590):
	//   docker-build.yaml      — :latest + sha-{short} on every push to main
	//   build-and-release.yaml — the immutable v{semver} tag, on a tag push only
	// Every other workflow is scanned for registry login/push patterns.
	allowedImagePushWorkflows := []string{"docker-build.yaml", "build-and-release.yaml"}
	for _, name := range allowedImagePushWorkflows {
		assert.FileExists(t, filepath.Join(wfDir, name),
			"allowlisted image-publication workflow %s must exist", name)
	}

	files := make([]string, 0, len(entries))
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".yaml") {
			files = append(files, e.Name())
		} else if !e.IsDir() && strings.HasSuffix(e.Name(), ".yml") {
			files = append(files, e.Name())
		}
	}
	require.NotEmpty(t, files, "expected at least one workflow file")

	// Patterns that would publish or authenticate to a registry.
	pushPattern := regexp.MustCompile(`(?i)docker\s+push|kubectl\s+.*image|registry\.|gh\s+cr|docker\s+login`)
	for _, name := range files {
		approved := false
		for _, a := range allowedImagePushWorkflows {
			if name == a {
				approved = true
				break
			}
		}
		if approved {
			// Approved image-publication workflow; exempt from the ban.
			continue
		}
		data, err := os.ReadFile(filepath.Join(wfDir, name))
		require.NoError(t, err, "failed to read workflow %s", name)
		content := string(data)
		// Strip full-line comments before matching so a comment mentioning
		// `docker push` does not trip the invariant.
		stripped := stripFullLineComments(content)
		assert.NotRegexp(t, pushPattern, stripped,
			"workflow %s must not push or log in to a container registry (only %s may publish images, issues #204/#590)",
			name, strings.Join(allowedImagePushWorkflows, ", "))
	}
}

// TestDockerBuildWorkflow (issue #204, boundary updated by issue #590) is a
// regression gate on the approved image-publication workflow: it must exist,
// trigger only on push to main, request packages:write (minimal token scope),
// build a multi-arch manifest list, publish :latest and sha-{short}, delegate
// version resolution to scripts/resolve-version.sh (the same source of truth
// as #203), enable the GHA build cache, and enforce the size / non-root /
// entrypoint gates. The text-parse gate stands in for a real workflow run.
//
// Issue #590 moved the immutable v{semver} tag to build-and-release.yaml, so
// this workflow must NOT push it: re-pushing a release tag on every merge to
// main would let untagged commits overwrite the image a release shipped.
func TestDockerBuildWorkflow(t *testing.T) {
	root := repoRoot(t)
	path := filepath.Join(root, ".github", "workflows", "docker-build.yaml")
	data, err := os.ReadFile(path)
	require.NoError(t, err, "docker-build.yaml must exist at .github/workflows")
	content := string(data)
	stripped := stripFullLineComments(content)

	// AC-1: trigger on push to main.
	assert.Regexp(t, regexp.MustCompile(`(?s)on:\s*\n\s*push:\s*\n\s*branches:\s*\[\s*main\s*\]`), content,
		"must trigger on push to main")

	// AC-11: minimal token scope — packages: write (not repo-wide).
	assert.Contains(t, stripped, "packages: write", "must request packages: write")
	assert.Contains(t, stripped, "contents: read", "must keep contents: read")
	assert.NotContains(t, stripped, "packages: read", "need not re-request packages: read")

	// AC-4/AC-12/AC-13: :latest and the commit tag; version via the shared
	// resolver. The v{semver} tag belongs to the release workflow (#590).
	assert.Contains(t, stripped, "ghcr.io/huddlescope/huddlescope.github.io:latest", "must tag :latest")
	assert.Contains(t, stripped, `steps.version.outputs.version`, "must stamp the resolved version into the binary")
	assert.Contains(t, stripped, `sha-${{ steps.stamp.outputs.short }}`, "must tag the exact commit sha")
	assert.Contains(t, stripped, "scripts/resolve-version.sh",
		"must resolve the version via scripts/resolve-version.sh (same source of truth as #203)")

	// Issue #590: the per-merge image is multi-arch, so a Raspberry Pi needs no
	// --platform flag, and it must not fight the release for v{semver}.
	assert.Contains(t, stripped, "platforms: linux/amd64,linux/arm64",
		"must build a multi-arch manifest list (issue #590)")
	assert.NotRegexp(t, regexp.MustCompile(`(?m)^\s*ghcr\.io/\S+:v\$\{\{`), stripped,
		"must not push the v{semver} release tag (issue #590 assigns it to build-and-release.yaml)")

	// Issue #590 AC-5: each variant's binary is verified by its ELF e_machine
	// field, because a manifest list does not prove the arm64 variant holds an
	// arm64 binary. Match the shared script, not `readelf -h` prose: binutils
	// renames its machine descriptions between releases, which is what broke
	// this gate on the runner.
	assert.Contains(t, stripped, "scripts/verify-elf-arch.sh",
		"must verify each variant's binary by ELF header (issue #590)")
	assert.NotContains(t, stripped, "readelf -h",
		"must not match binutils' human-readable Machine string (it was renamed between releases)")
	assert.Contains(t, stripped, "docker create --platform", "must extract each variant per platform (issue #590)")

	// AC-6: GHA build cache.
	assert.Contains(t, stripped, "cache-from: type=gha", "must set cache-from: type=gha")
	assert.Contains(t, stripped, "cache-to: type=gha,mode=max", "must set cache-to: type=gha,mode=max")

	// AC-3: image size gate (< 15 MiB).
	assert.Contains(t, stripped, "15728640", "must enforce the 15 MiB size gate (15728640 bytes)")

	// AC-11: the smoke test must assert the output shape internal/cli/version.go
	// actually produces. It once grepped for a "| version" table that this CLI
	// has never printed, which failed every run that reached it.
	assert.Contains(t, stripped, "huddlescope version ${VERSION}",
		"the smoke test must compare line 1 against the stamped version")
	assert.NotContains(t, stripped, "| version",
		"`huddlescope version` prints key/value lines, not a table (issue #595)")

	// AC-5: non-root + entrypoint gates.
	assert.Contains(t, stripped, "65534:65534", "must gate on the non-root user 65534:65534")
	assert.Contains(t, stripped, "/usr/local/bin/huddlescope", "must gate on the installed-binary entrypoint")

	// AC-5: container smoke runs version + config check against the binary.
	assert.Contains(t, stripped, "version)", "must smoke-test `huddlescope version`")
	assert.Contains(t, stripped, "config check", "must smoke-test `huddlescope config check`")
}

// TestReleaseWorkflowCarriesMultiArchImage (issue #590) gates the release
// side of the contract: a `v*` tag must produce one release carrying both the
// Linux binaries and a multi-arch image tagged v{semver}, with the version
// resolved strictly and each image variant verified by its own ELF header.
func TestReleaseWorkflowCarriesMultiArchImage(t *testing.T) {
	root := repoRoot(t)
	data, err := os.ReadFile(filepath.Join(root, ".github", "workflows", "build-and-release.yaml"))
	require.NoError(t, err, "build-and-release.yaml must exist at .github/workflows")
	content := string(data)
	stripped := stripFullLineComments(content)

	// The image job publishes both architectures under the release tag.
	assert.Contains(t, stripped, "platforms: linux/amd64,linux/arm64",
		"the release image must be a multi-arch manifest list")
	assert.Contains(t, stripped, ":v${{ needs.version.outputs.version }}",
		"the release image must be tagged v{semver}")
	assert.Contains(t, stripped, "packages: write", "the image job must be able to push to GHCR")

	// A tag that is not strict semver must fail loudly rather than publish a
	// version scripts/deploy.sh would reject.
	assert.Contains(t, stripped, "HSC_REQUIRE_SEMVER",
		"the release must require a strict semver version (issue #590 AC-4)")

	// Each variant is checked, not assumed.
	assert.Contains(t, stripped, "scripts/verify-elf-arch.sh",
		"each image variant must be verified by its ELF e_machine field")
	assert.NotContains(t, stripped, "readelf -h",
		"must not match binutils' human-readable Machine string (it was renamed between releases)")
	assert.Contains(t, stripped, "docker create --platform", "each image variant must be extracted per platform")

	// The digest is recorded so an operator can pin exactly what shipped.
	assert.Contains(t, stripped, "buildx imagetools inspect", "the release must record the pushed digest")
	assert.Contains(t, stripped, "RELEASE_NOTES.md", "the digest must reach the release notes")

	// Only a tag push releases; a dispatch has no installable version.
	assert.Contains(t, stripped, "if: github.event_name == 'push'",
		"only a tag push may create a release or publish an image")

	// Binaries stay Linux-only release assets (#161 AC-4).
	assert.Contains(t, stripped, "tags: ['v*']", "must still trigger on v* tags")
	assert.Contains(t, stripped, "huddlescope_*_linux_*", "release assets stay Linux-only")
}

// stripFullLineComments removes lines whose first non-whitespace char is '#',
// so a comment that merely mentions a pattern does not trigger the invariant.
// Inline code is still inspected (a commented-out `run:` is still dead text,
// but we want to be conservative: only strip full-line comments).
func stripFullLineComments(s string) string {
	lines := strings.Split(s, "\n")
	for i, line := range lines {
		if strings.HasPrefix(strings.TrimSpace(line), "#") {
			lines[i] = ""
		}
	}
	return strings.Join(lines, "\n")
}
