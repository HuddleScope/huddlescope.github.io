package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"

	"github.com/HuddleScope/huddlescope.github.io/internal/catalog"
	"github.com/HuddleScope/huddlescope.github.io/internal/config"
	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
)

func catalogDeps(t *testing.T) *Deps {
	t.Helper()
	reg, err := domain.NewCompetitionRegistry([]string{"nfl"},
		domain.Competition{ID: "nfl", Name: "National Football League", Kind: domain.CompetitionLeague, Enabled: true, Seasons: []string{"2026"}},
		domain.Competition{ID: "cfl", Name: "Canadian Football League", Kind: domain.CompetitionLeague, Enabled: false, Seasons: []string{"2026"}},
	)
	require.NoError(t, err)
	return NewDeps(WithLoadConfig(func(string, config.Overrides) (config.Config, error) {
		return config.Config{
			Competitions: reg,
			Teams: []config.Team{
				{Slug: "detroit-lions", Name: "Detroit Lions", ShortName: "Lions", League: "nfl"},
				{Slug: "chicago-bears", Name: "Chicago Bears", ShortName: "Bears", League: "nfl"},
			},
		}, nil
	}))
}

func runCatalog(t *testing.T, d *Deps, args ...string) (string, error) {
	t.Helper()
	var out strings.Builder
	cmd := NewCatalogCommand(d)
	cmd.SetOut(&out)
	cmd.SetErr(&strings.Builder{})
	cmd.SetArgs(args)
	err := cmd.Execute()
	return out.String(), err
}

func TestCatalogBuildAndVerify(t *testing.T) {
	out := filepath.Join(t.TempDir(), "catalog")
	d := catalogDeps(t)

	// Default: the active leagues only.
	stdout, err := runCatalog(t, d, "build", "--out", out, "--revision", "abc123", "--output", "json")
	require.NoError(t, err)
	var res struct {
		Leagues []catalog.LeagueResult `json:"leagues"`
	}
	require.NoError(t, json.Unmarshal([]byte(stdout), &res))
	require.Len(t, res.Leagues, 1)
	assert.Equal(t, "nfl", res.Leagues[0].League)
	assert.Equal(t, catalog.StatusBuilt, res.Leagues[0].Status)
	assert.Regexp(t, regexp.MustCompile(`^catalog-nfl-2026-[0-9a-f]{12}$`), res.Leagues[0].Tag)

	m, err := os.ReadFile(filepath.Join(out, "nfl", catalog.ManifestFile))
	require.NoError(t, err)
	assert.Contains(t, string(m), `"source_revision": "abc123"`)
	assert.Contains(t, string(m), `"license": "MIT"`)

	stdout, err = runCatalog(t, d, "build", "--out", out)
	require.NoError(t, err)
	assert.Contains(t, stdout, "unchanged")

	// Verify a build output directory and a single catalog.
	stdout, err = runCatalog(t, d, "verify", out)
	require.NoError(t, err)
	assert.Contains(t, stdout, "ok   ")
	assert.Contains(t, stdout, "teams=2")
	stdout, err = runCatalog(t, d, "verify", filepath.Join(out, "nfl"), "-o", "json")
	require.NoError(t, err)
	assert.Contains(t, stdout, `"ok": true`)
}

func TestCatalogBuild_FailedLeagueKeepsOthers(t *testing.T) {
	out := filepath.Join(t.TempDir(), "catalog")
	stdout, err := runCatalog(t, catalogDeps(t), "build", "--out", out, "--league", "nfl", "--league", "cfl")
	require.Error(t, err, "cfl has no teams")
	var exitErr *ExitError
	require.ErrorAs(t, err, &exitErr)
	assert.Equal(t, 1, exitErr.Code)
	assert.Contains(t, stdout, "built     nfl")
	assert.Contains(t, stdout, "failed    cfl")
	_, statErr := os.Stat(filepath.Join(out, "nfl", catalog.TeamsFile))
	assert.NoError(t, statErr)
	_, statErr = os.Stat(filepath.Join(out, "cfl"))
	assert.True(t, os.IsNotExist(statErr))
}

func TestCatalogVerify_Failures(t *testing.T) {
	d := catalogDeps(t)
	out := filepath.Join(t.TempDir(), "catalog")
	_, err := runCatalog(t, d, "build", "--out", out)
	require.NoError(t, err)
	teams := filepath.Join(out, "nfl", catalog.TeamsFile)
	require.NoError(t, os.WriteFile(teams, []byte("{}\n"), 0o600))

	stdout, err := runCatalog(t, d, "verify", out)
	require.Error(t, err)
	assert.Contains(t, stdout, "FAIL")
	assert.Contains(t, stdout, "manifest records")

	_, err = runCatalog(t, d, "verify", t.TempDir())
	assert.ErrorContains(t, err, "no catalog found")
	_, err = runCatalog(t, d, "verify", filepath.Join(t.TempDir(), "missing"))
	assert.Error(t, err)
	_, err = runCatalog(t, d, "verify")
	assert.Error(t, err, "a directory is required")
}

func TestCatalogBuild_Errors(t *testing.T) {
	_, err := runCatalog(t, catalogDeps(t), "build", "-o", "yaml")
	assert.ErrorContains(t, err, "--output")
	_, err = runCatalog(t, catalogDeps(t), "verify", "-o", "yaml", ".")
	assert.ErrorContains(t, err, "--output")

	legacy := NewDeps(WithLoadConfig(func(string, config.Overrides) (config.Config, error) {
		return config.Config{LeaguesFile: "conf/leagues.yaml"}, nil
	}))
	_, err = runCatalog(t, legacy, "build", "--out", t.TempDir())
	assert.ErrorContains(t, err, "competition registry")
}

// TestCatalogCommandRegistered: the group is reachable from the root.
func TestCatalogCommandRegistered(t *testing.T) {
	root := NewRootCommand()
	cmd, _, err := root.Find([]string{"catalog", "verify"})
	require.NoError(t, err)
	assert.Equal(t, "verify DIR...", cmd.Use)
}

// TestCatalogReleaseWorkflow (issue #312) asserts the invariants of the
// catalog workflow: catalog tags never trigger the software release, catalog
// releases are never "latest", the build job runs without secrets or write
// access, unchanged catalogs are skipped and nothing is committed to Git.
func TestCatalogReleaseWorkflow(t *testing.T) {
	root := repoRoot(t)
	data, err := os.ReadFile(filepath.Join(root, ".github", "workflows", "catalog-release.yml"))
	require.NoError(t, err)
	c := string(data)

	assert.Contains(t, c, "--prerelease --latest=false", "catalog releases must never become the latest software release")
	assert.Contains(t, c, "case \"$tag\" in catalog-*)", "only catalog-* tags may be created")
	assert.Contains(t, c, "gh release view \"$tag\"", "unchanged catalogs (existing tag) are skipped")
	assert.Contains(t, c, "catalog verify", "catalogs are verified before publication")
	assert.NotContains(t, c, "git push", "no generated data is committed")
	assert.NotContains(t, c, "git commit", "no generated data is committed")
	assert.NotContains(t, c, "pull-requests: write", "no generated-data PRs")
	assert.NotContains(t, c, "TURSO", "catalogs never touch Turso")

	build := c[strings.Index(c, "\n  build:\n"):strings.Index(c, "\n  publish:\n")]
	assert.NotContains(t, build, "secrets.", "the build job has no secrets")
	assert.NotContains(t, build, "contents: write", "the build job is read-only")

	// The software release workflow only fires on v* tags, which catalog-*
	// tags never match.
	rel, err := os.ReadFile(filepath.Join(root, ".github", "workflows", "build-and-release.yaml"))
	require.NoError(t, err)
	assert.Contains(t, string(rel), "tags: ['v*']")
	assert.False(t, strings.HasPrefix(catalog.TagPrefix, "v"))
	entries, err := os.ReadDir(filepath.Join(root, ".github", "workflows"))
	require.NoError(t, err)
	for _, e := range entries {
		b, err := os.ReadFile(filepath.Join(root, ".github", "workflows", e.Name()))
		require.NoError(t, err)
		var wf struct {
			On map[string]any `yaml:"on"`
		}
		require.NoError(t, yaml.Unmarshal(b, &wf), e.Name())
		_, onRelease := wf.On["release"]
		assert.False(t, onRelease, "%s: no workflow may run on release events", e.Name())
	}
}
