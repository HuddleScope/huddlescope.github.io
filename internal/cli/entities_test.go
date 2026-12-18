package cli

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/HuddleScope/huddlescope.github.io/internal/catalog"
)

// entitiesFixture builds a real catalog for the test configuration and
// serves it as a GitHub release, returning the server and its release tag.
func entitiesFixture(t *testing.T) (*httptest.Server, string) {
	t.Helper()
	d := catalogDeps(t)
	src := filepath.Join(t.TempDir(), "build")
	cmd := NewCatalogCommand(d)
	cmd.SetOut(&strings.Builder{})
	cmd.SetArgs([]string{"build", "--out", src})
	require.NoError(t, cmd.Execute())

	dir := filepath.Join(src, "nfl")
	m, err := os.ReadFile(filepath.Join(dir, catalog.ManifestFile))
	require.NoError(t, err)
	var man catalog.Manifest
	require.NoError(t, json.Unmarshal(m, &man))

	files := map[string][]byte{}
	var assets []struct {
		Name               string `json:"name"`
		BrowserDownloadURL string `json:"browser_download_url"`
	}
	for _, name := range []string{catalog.TeamsFile, catalog.ManifestFile, catalog.ChecksumsFile} {
		b, err := os.ReadFile(filepath.Join(dir, name))
		require.NoError(t, err)
		files["/download/"+name] = b
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/owner/repo/releases":
			_ = json.NewEncoder(w).Encode([]map[string]any{{
				"tag_name": man.Tag,
				"assets":   assets,
			}})
		default:
			if b, ok := files[r.URL.Path]; ok {
				_, _ = w.Write(b)
				return
			}
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	for name := range files {
		assets = append(assets, struct {
			Name               string `json:"name"`
			BrowserDownloadURL string `json:"browser_download_url"`
		}{strings.TrimPrefix(name, "/download/"), srv.URL + name})
	}
	return srv, man.Tag
}

func runEntities(t *testing.T, d *Deps, args ...string) (string, error) {
	t.Helper()
	var out strings.Builder
	cmd := NewEntitiesCommand(d)
	cmd.SetOut(&out)
	cmd.SetErr(&strings.Builder{})
	cmd.SetArgs(args)
	err := cmd.Execute()
	return out.String(), err
}

func TestEntitiesPullValidateStatus(t *testing.T) {
	srv, tag := entitiesFixture(t)
	cache := filepath.Join(t.TempDir(), "cache")
	base := []string{"--cache", cache, "--output", "json"}
	pullArgs := append(append([]string{}, base...), "--repo", "owner/repo", "--api-base", srv.URL)

	// Pull: the league is updated and the cache holds a verified catalog.
	stdout, err := runEntities(t, catalogDeps(t), append([]string{"pull", "--league", "nfl"}, pullArgs...)...)
	require.NoError(t, err)
	var pulled struct {
		Cache   string               `json:"cache"`
		Leagues []catalog.PullResult `json:"leagues"`
	}
	require.NoError(t, json.Unmarshal([]byte(stdout), &pulled))
	require.Len(t, pulled.Leagues, 1)
	assert.Equal(t, "updated", pulled.Leagues[0].Status)
	assert.True(t, pulled.Leagues[0].Kept)
	assert.Equal(t, tag, pulled.Leagues[0].Tag)

	// Pull again: unchanged.
	stdout, err = runEntities(t, catalogDeps(t), append([]string{"pull", "--league", "nfl"}, pullArgs...)...)
	require.NoError(t, err)
	assert.Contains(t, stdout, `"unchanged"`)

	// Validate and status work offline against the cache.
	stdout, err = runEntities(t, catalogDeps(t), append([]string{"validate"}, base...)...)
	require.NoError(t, err)
	assert.Contains(t, stdout, `"nfl"`)
	stdout, err = runEntities(t, catalogDeps(t), append([]string{"status"}, base...)...)
	require.NoError(t, err)
	assert.Contains(t, stdout, tag)

	// The default league list comes from the configuration.
	stdout, err = runEntities(t, catalogDeps(t), append([]string{"pull"}, pullArgs...)...)
	require.NoError(t, err)
	assert.Contains(t, stdout, `"unchanged"`)
}

func TestEntitiesPull_MissingLeagueFailsWithoutKeepingAnything(t *testing.T) {
	srv, _ := entitiesFixture(t)
	cache := filepath.Join(t.TempDir(), "cache")
	_, err := runEntities(t, catalogDeps(t), "pull", "--league", "nobody", "--cache", cache,
		"--repo", "owner/repo", "--api-base", srv.URL, "--output", "json")
	require.Error(t, err)
	var exit *ExitError
	require.ErrorAs(t, err, &exit)
	assert.Equal(t, 1, exit.Code)
	_, err = os.Stat(filepath.Join(cache, "nobody", catalog.ManifestFile))
	assert.True(t, os.IsNotExist(err))
}

func TestEntitiesValidateAndStatus_EmptyCache(t *testing.T) {
	cache := filepath.Join(t.TempDir(), "cache")
	_, err := runEntities(t, catalogDeps(t), "validate", "--cache", cache)
	require.Error(t, err)
	_, err = runEntities(t, catalogDeps(t), "status", "--cache", cache)
	require.Error(t, err)

	_, err = runEntities(t, catalogDeps(t), "pull", "--league", "nfl", "--cache", cache, "--output", "xml")
	require.Error(t, err)
}

func TestEntitiesCommandRegistered(t *testing.T) {
	cmd := NewEntitiesCommand(NewDeps())
	names := map[string]bool{}
	for _, sub := range cmd.Commands() {
		names[sub.Name()] = true
	}
	assert.True(t, names["pull"])
	assert.True(t, names["validate"])
	assert.True(t, names["status"])
	for _, sub := range cmd.Commands() {
		assert.NotEmpty(t, sub.Annotations["commandType"], sub.Name())
	}
}
