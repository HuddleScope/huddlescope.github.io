package catalog

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeGitHub serves a release list and asset downloads, standing in for the
// GitHub Releases API and its download URLs.
type fakeGitHub struct {
	releases []ghRelease
	files    map[string][]byte // download path -> bytes
	corrupt  string            // download path served with junk bytes
	hits     int
	lastUA   string
	lastTok  string
}

func (g *fakeGitHub) handler(t *testing.T) http.Handler {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/repos/owner/repo/releases", func(w http.ResponseWriter, r *http.Request) {
		g.hits++
		g.lastUA = r.Header.Get("User-Agent")
		g.lastTok = r.Header.Get("Authorization")
		_ = json.NewEncoder(w).Encode(g.releases)
	})
	mux.HandleFunc("/download/", func(w http.ResponseWriter, r *http.Request) {
		if g.corrupt != "" && r.URL.Path == g.corrupt {
			_, _ = w.Write([]byte("corrupted"))
			return
		}
		b, ok := g.files[r.URL.Path]
		if !ok {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write(b)
	})
	return mux
}

// releasesFor turns a built catalog directory into release entries with
// download URLs pointing at the fake server.
func releasesFor(t *testing.T, g *fakeGitHub, srv *httptest.Server, dir, league string) []ghRelease {
	t.Helper()
	m, err := os.ReadFile(filepath.Join(dir, ManifestFile))
	require.NoError(t, err)
	var man Manifest
	require.NoError(t, json.Unmarshal(m, &man))
	if g.files == nil {
		g.files = map[string][]byte{}
	}
	names := []string{TeamsFile, ManifestFile, ChecksumsFile}
	rel := ghRelease{TagName: man.Tag}
	for _, name := range names {
		b, err := os.ReadFile(filepath.Join(dir, name))
		require.NoError(t, err)
		path := fmt.Sprintf("/download/%s/%s", league, name)
		g.files[path] = b
		rel.Assets = append(rel.Assets, ghAsset{Name: name, BrowserDownloadURL: srv.URL + path})
	}
	return append([]ghRelease{rel}, g.releases...)
}

// newGitHub returns a server and the fetcher pointed at it.
func newGitHub(t *testing.T, g *fakeGitHub) (*httptest.Server, *Fetcher) {
	t.Helper()
	srv := httptest.NewServer(g.handler(t))
	t.Cleanup(srv.Close)
	return srv, &Fetcher{Repo: "owner/repo", APIBase: srv.URL, HTTP: srv.Client()}
}

func readIndex(t *testing.T, cache string) fetchIndex {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(cache, fetchIndexFile))
	require.NoError(t, err)
	var idx fetchIndex
	require.NoError(t, json.Unmarshal(b, &idx))
	return idx
}

func TestParseCatalogTag(t *testing.T) {
	l, s, d, ok := ParseCatalogTag("catalog-nfl-2026-0123456789ab")
	assert.True(t, ok)
	assert.Equal(t, "nfl", l)
	assert.Equal(t, "2026", s)
	assert.Equal(t, "0123456789ab", d)

	for _, bad := range []string{"v1.2.3", "catalog-", "catalog-nfl", "catalog-nfl-2026", "catalog-nfl-2026-zzzzzzzzzzzz", "catalog-nfl-2026-0123456789abx", "catalog-nfl-2026-0123456789ab "} {
		_, _, _, ok := ParseCatalogTag(bad)
		assert.False(t, ok, bad)
	}
}

func TestFetch_UpdatedUnchangedKeepsLastGood(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()

	// Build a real catalog; serve it as a release.
	built := build(t, newFake(), filepath.Join(dir, "src"), "aa")
	require.Equal(t, StatusBuilt, built["aa"].Status)

	g := &fakeGitHub{}
	srv, fetcher := newGitHub(t, g)
	g.releases = releasesFor(t, g, srv, filepath.Join(dir, "src", "aa"), "aa")
	cache := filepath.Join(dir, "cache")
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)

	// First pull: updated, verified in the cache, indexed.
	res := Fetch(ctx, fetcher, FetchOptions{Leagues: []string{"aa"}, CacheDir: cache, Now: func() time.Time { return now }})
	require.Len(t, res, 1)
	assert.Equal(t, string(PullStatusUpdated), res[0].Status, res[0].Error)
	assert.True(t, res[0].Kept)
	rep, err := Verify(filepath.Join(cache, "aa"))
	require.NoError(t, err)
	assert.Equal(t, built["aa"].ContentDigest, rep.ContentDigest)
	idx := readIndex(t, cache)
	require.Contains(t, idx.Leagues, "aa")
	assert.Equal(t, "2026-01-02T03:04:05Z", idx.Leagues["aa"].FetchedAt)

	// Second pull: unchanged, the cached catalog is not rewritten.
	res = Fetch(ctx, fetcher, FetchOptions{Leagues: []string{"aa"}, CacheDir: cache, Now: func() time.Time { return now }})
	assert.Equal(t, string(PullStatusUnchanged), res[0].Status)
	assert.True(t, res[0].Kept)

	// A corrupted download fails and keeps the last known good catalog.
	g.corrupt = "/download/aa/" + TeamsFile
	res = Fetch(ctx, fetcher, FetchOptions{Leagues: []string{"aa"}, CacheDir: cache})
	require.Equal(t, string(PullStatusFailed), res[0].Status)
	assert.Contains(t, res[0].Error, TeamsFile)
	assert.True(t, res[0].Kept, "the previous catalog must survive a corrupt pull")
	rep, err = Verify(filepath.Join(cache, "aa"))
	require.NoError(t, err)
	assert.Equal(t, built["aa"].ContentDigest, rep.ContentDigest)

	// The request carried the documented headers.
	assert.Equal(t, "huddlescope-catalog", g.lastUA)
}

func TestFetch_MissingLeagueDoesNotBlockOthers(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	build(t, newFake(), filepath.Join(dir, "src"), "aa")

	g := &fakeGitHub{}
	srv, fetcher := newGitHub(t, g)
	g.releases = releasesFor(t, g, srv, filepath.Join(dir, "src", "aa"), "aa")
	cache := filepath.Join(dir, "cache")

	res := Fetch(ctx, fetcher, FetchOptions{Leagues: []string{"aa", "bb"}, CacheDir: cache})
	require.Len(t, res, 2)
	assert.Equal(t, string(PullStatusUpdated), res[0].Status, res[0].Error)
	assert.True(t, res[0].Kept)
	assert.Equal(t, string(PullStatusMissing), res[1].Status)
	assert.False(t, res[1].Kept)
}

func TestFetch_SeasonPinSelectsThePinnedRelease(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	p := newFake()
	// Two seasons published as releases; the pin must select 2025 even
	// though the 2026 tag sorts newer.
	buildSeason(t, p, filepath.Join(dir, "src-2025"), "aa", "2025")
	buildSeason(t, p, filepath.Join(dir, "src-2026"), "aa", "2026")

	g := &fakeGitHub{}
	srv, fetcher := newGitHub(t, g)
	g.releases = append(releasesFor(t, g, srv, filepath.Join(dir, "src-2026", "aa"), "aa"),
		releasesFor(t, g, srv, filepath.Join(dir, "src-2025", "aa"), "aa")...)
	cache := filepath.Join(dir, "cache")

	res := Fetch(ctx, fetcher, FetchOptions{Leagues: []string{"aa"}, Season: "2025", CacheDir: cache})
	require.Equal(t, string(PullStatusUpdated), res[0].Status, res[0].Error)
	assert.Equal(t, "2025", res[0].Season)
	assert.Equal(t, "catalog-aa-2025-"+res[0].ContentDigest[:12], res[0].Tag)
}

func TestInspectCache(t *testing.T) {
	dir := t.TempDir()
	build(t, newFake(), filepath.Join(dir, "src"), "aa")
	g := &fakeGitHub{}
	srv, fetcher := newGitHub(t, g)
	g.releases = releasesFor(t, g, srv, filepath.Join(dir, "src", "aa"), "aa")
	cache := filepath.Join(dir, "cache")
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)

	statuses, err := InspectCache(cache)
	require.ErrorIs(t, err, ErrNoCachedCatalogs)
	require.Nil(t, statuses)

	res := Fetch(context.Background(), fetcher, FetchOptions{Leagues: []string{"aa"}, CacheDir: cache, Now: func() time.Time { return now }})
	require.Equal(t, string(PullStatusUpdated), res[0].Status, res[0].Error)

	// An invalid directory shows up with its verification error.
	require.NoError(t, os.MkdirAll(filepath.Join(cache, "broken"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(cache, "broken", ManifestFile), []byte("{}"), 0o644))

	statuses, err = InspectCache(cache)
	require.NoError(t, err)
	byLeague := map[string]CacheStatus{}
	for _, st := range statuses {
		byLeague[st.League] = st
	}
	assert.True(t, byLeague["aa"].Valid)
	assert.Equal(t, g.releases[0].TagName, byLeague["aa"].Tag)
	assert.Equal(t, "2026-01-02T03:04:05Z", byLeague["aa"].FetchedAt)
	assert.False(t, byLeague["broken"].Valid)
	assert.NotEmpty(t, byLeague["broken"].Error)
}

func TestFetch_TokenSentWhenSet(t *testing.T) {
	dir := t.TempDir()
	build(t, newFake(), filepath.Join(dir, "src"), "aa")
	g := &fakeGitHub{}
	srv, fetcher := newGitHub(t, g)
	g.releases = releasesFor(t, g, srv, filepath.Join(dir, "src", "aa"), "aa")

	t.Setenv(TokenEnv, "test-token")
	res := Fetch(context.Background(), fetcher, FetchOptions{Leagues: []string{"aa"}, CacheDir: filepath.Join(dir, "cache")})
	require.Equal(t, string(PullStatusUpdated), res[0].Status, res[0].Error)
	assert.Equal(t, "Bearer test-token", g.lastTok)
}

// buildSeason builds one league for an explicit season.
func buildSeason(t *testing.T, p Provider, out, league, season string) map[string]LeagueResult {
	t.Helper()
	res := map[string]LeagueResult{}
	for _, r := range Build(context.Background(), BuildOptions{OutDir: out, Leagues: []string{league}, Season: season, Provider: p, Generator: "test"}) {
		res[r.League] = r
	}
	return res
}
