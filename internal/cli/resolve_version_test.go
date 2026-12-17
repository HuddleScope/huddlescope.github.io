package cli

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// The resolver (scripts/resolve-version.sh) decides which version a release
// stamps and which image tag is published, so these tests exercise the real
// script in throwaway git repositories rather than parsing its text.

// newGitRepo creates an empty repository with the developer's git configuration
// neutralised, so the fixture is identical on every machine and in CI.
func newGitRepo(t *testing.T) string {
	t.Helper()

	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not available")
	}
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("bash is not available")
	}

	dir := t.TempDir()
	gitIn(t, dir, "-c", "init.defaultBranch=main", "init", "--template=", ".")
	return dir
}

// gitIn runs git inside dir and fails the test on error.
func gitIn(t *testing.T, dir string, args ...string) string {
	t.Helper()

	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_CONFIG_GLOBAL=/dev/null",
		"HOME="+dir,
	)
	out, err := cmd.CombinedOutput()
	require.NoErrorf(t, err, "git %v failed: %s", args, out)
	return strings.TrimSpace(string(out))
}

// commitFile adds a file and commits, so each call advances history.
func commitFile(t *testing.T, dir, name, body string) {
	t.Helper()
	require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600))
	gitIn(t, dir, "add", ".")
	gitIn(t, dir, "-c", "user.name=fixture", "-c", "user.email=fixture@example.invalid",
		"-c", "commit.gpgsign=false", "commit", "-m", "commit "+name)
}

// tagAt creates an annotated tag. An annotated tag is its own object and so
// needs a committer identity, which the neutralised environment does not
// supply — pass it explicitly, as commitFile does.
func tagAt(t *testing.T, dir, tag string) {
	t.Helper()
	gitIn(t, dir, "-c", "user.name=fixture", "-c", "user.email=fixture@example.invalid",
		"tag", "-a", tag, "-m", tag, "HEAD")
}

// resolveVersionFixture builds a repository with a single commit carrying the
// given tags.
func resolveVersionFixture(t *testing.T, tags ...string) string {
	t.Helper()

	dir := newGitRepo(t)
	commitFile(t, dir, "README.md", "fixture\n")
	for _, tag := range tags {
		tagAt(t, dir, tag)
	}
	return dir
}

// runResolveVersion executes scripts/resolve-version.sh in dir and returns its
// stdout, stderr and exit error.
func runResolveVersion(t *testing.T, dir string, env map[string]string) (string, string, error) {
	t.Helper()

	script := filepath.Join(repoRoot(t), "scripts", "resolve-version.sh")
	cmd := exec.Command("bash", script)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_CONFIG_GLOBAL=/dev/null",
		"HOME="+dir,
	)
	for k, v := range env {
		cmd.Env = append(cmd.Env, k+"="+v)
	}
	var stdout, stderr strings.Builder
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	return strings.TrimSpace(stdout.String()), strings.TrimSpace(stderr.String()), err
}

// TestResolveVersionScript covers issue #590 AC-4 at the behaviour level: the
// version an operator can install is the version the workflow stamps, and a tag
// that is not a strict semver is rejected rather than published.
func TestResolveVersionScript(t *testing.T) {
	tagPush := func(ref string) map[string]string {
		return map[string]string{"GITHUB_EVENT_NAME": "push", "GITHUB_REF": ref}
	}

	t.Run("a v* tag push resolves to its semver", func(t *testing.T) {
		dir := resolveVersionFixture(t, "catalog-cfl-2026-0c88dfa", "v1.4.2")
		out, _, err := runResolveVersion(t, dir, tagPush("refs/tags/v1.4.2"))
		require.NoError(t, err)
		require.Equal(t, "1.4.2", out)
	})

	t.Run("a catalog tag on a newer commit does not hide the release version", func(t *testing.T) {
		// The shape the repository actually grows: a release is tagged, more
		// work lands on main, then a catalog data release is tagged on a later
		// commit. `git describe` without a prefix filter returns the catalog
		// tag, which is why the resolver matches `v*` explicitly.
		dir := newGitRepo(t)
		commitFile(t, dir, "first.txt", "release\n")
		tagAt(t, dir, "v1.4.2")
		commitFile(t, dir, "second.txt", "later work\n")
		tagAt(t, dir, "catalog-cfl-2026-0c88dfa")

		out, _, err := runResolveVersion(t, dir, tagPush("refs/heads/main"))
		require.NoError(t, err)
		require.Equal(t, "1.4.2", out,
			"a catalog tag on a newer commit must not shadow the software version")
	})

	t.Run("a catalog tag alone never resolves to a software version", func(t *testing.T) {
		// Regression for the `vcatalog-cfl-2026-...` asset and image names the
		// resolver produced before issue #590.
		dir := resolveVersionFixture(t, "catalog-cfl-2026-0c88dfa", "catalog-nfl-2026-da52aa1")
		out, _, err := runResolveVersion(t, dir, tagPush("refs/heads/main"))
		require.NoError(t, err)
		require.True(t, strings.HasPrefix(out, "sha-"),
			"expected the sha- fallback, got %q", out)
		require.NotContains(t, out, "catalog", "a catalog tag must not leak into the version")
	})

	t.Run("a malformed tag fails loudly", func(t *testing.T) {
		// Pre-release and build metadata are rejected on purpose:
		// scripts/deploy.sh only installs a plain X.Y.Z, so publishing them
		// would create a release nobody can install.
		for _, tag := range []string{"v1.4", "v1", "vcatalog-cfl-2026", "v1.4.2-rc1", "v1.4.2+build"} {
			t.Run(tag, func(t *testing.T) {
				dir := resolveVersionFixture(t, tag)
				out, errMsg, err := runResolveVersion(t, dir, tagPush("refs/tags/"+tag))
				require.Errorf(t, err, "tag %s must not resolve", tag)
				require.Empty(t, out, "a rejected tag must print nothing on stdout")
				require.Contains(t, errMsg, "semver", "the failure must explain the grammar")
			})
		}
	})

	t.Run("strict mode rejects the sha fallback", func(t *testing.T) {
		// This is what the release workflow sets.
		dir := resolveVersionFixture(t, "catalog-cfl-2026-0c88dfa")
		out, errMsg, err := runResolveVersion(t, dir, map[string]string{"HSC_REQUIRE_SEMVER": "1"})
		require.Error(t, err)
		require.Empty(t, out)
		require.Contains(t, errMsg, "semver")

		// ...and accepts a real tag.
		dir = resolveVersionFixture(t, "v2.0.0")
		out, _, err = runResolveVersion(t, dir, map[string]string{"HSC_REQUIRE_SEMVER": "1"})
		require.NoError(t, err)
		require.Equal(t, "2.0.0", out)
	})

	t.Run("lenient mode is what the per-merge image uses", func(t *testing.T) {
		dir := resolveVersionFixture(t, "catalog-cfl-2026-0c88dfa")
		out, _, err := runResolveVersion(t, dir, map[string]string{"HSC_REQUIRE_SEMVER": "0"})
		require.NoError(t, err)
		require.NotEmpty(t, out)
	})

	t.Run("GITHUB_SHA wins over a local HEAD outside a repository", func(t *testing.T) {
		dir := t.TempDir()
		out, _, err := runResolveVersion(t, dir, map[string]string{
			"GITHUB_SHA": "0123456789abcdef0123456789abcdef01234567",
		})
		require.NoError(t, err)
		require.Equal(t, "sha-0123456", out)
	})
}
