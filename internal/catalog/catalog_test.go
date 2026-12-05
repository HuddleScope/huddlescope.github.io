package catalog

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeProvider serves fixed teams per league, or an error.
type fakeProvider struct {
	teams map[string][]Team
	errs  map[string]error
	src   Source
}

func (p *fakeProvider) Name() string   { return "fake" }
func (p *fakeProvider) Source() Source { return p.src }
func (p *fakeProvider) Competition(league string) (Competition, error) {
	return Competition{ID: league, Name: strings.ToUpper(league)}, nil
}
func (p *fakeProvider) Seasons(string) []string { return []string{"2025", "2026"} }
func (p *fakeProvider) Teams(_ context.Context, league, _ string) ([]Team, error) {
	if err := p.errs[league]; err != nil {
		return nil, err
	}
	return p.teams[league], nil
}

func newFake() *fakeProvider {
	return &fakeProvider{
		src: Source{Name: "fixture", License: "CC0-1.0"},
		teams: map[string][]Team{
			"aa": {
				{ID: "aa:lions", Slug: "aa-lions", Name: "A Lions", League: "aa", Aliases: []string{"lions", "a lions", "lions"}},
				{ID: "aa:bears", Slug: "aa-bears", Name: "A Bears", League: "aa"},
			},
			"bb": {{ID: "bb:lions", Slug: "bb-lions", Name: "B Lions", League: "bb"}},
		},
		errs: map[string]error{},
	}
}

func build(t *testing.T, p Provider, out string, leagues ...string) map[string]LeagueResult {
	t.Helper()
	res := map[string]LeagueResult{}
	for _, r := range Build(context.Background(), BuildOptions{OutDir: out, Leagues: leagues, Provider: p, Generator: "test"}) {
		res[r.League] = r
	}
	return res
}

func TestBuild_WritesVerifiableDeterministicCatalogs(t *testing.T) {
	out := t.TempDir()
	res := build(t, newFake(), out, "aa", "bb")
	require.Equal(t, StatusBuilt, res["aa"].Status, res["aa"].Error)
	require.Equal(t, StatusBuilt, res["bb"].Status, res["bb"].Error)
	assert.Equal(t, "2026", res["aa"].Season, "default season is the latest")
	assert.True(t, strings.HasPrefix(res["aa"].Tag, "catalog-aa-2026-"))
	assert.Equal(t, 2, res["aa"].Teams)

	rep, err := Verify(filepath.Join(out, "aa"))
	require.NoError(t, err)
	assert.Equal(t, res["aa"].Tag, rep.Tag)
	assert.Equal(t, 2, rep.Teams)
	assert.Equal(t, res["aa"].Bytes, rep.Bytes)

	// Teams are sorted by ID and aliases de-duplicated and sorted.
	var data TeamsData
	require.NoError(t, json.Unmarshal(mustRead(t, filepath.Join(out, "aa"), TeamsFile), &data))
	require.Len(t, data.Teams, 2)
	assert.Equal(t, "aa:bears", data.Teams[0].ID)
	assert.Equal(t, []string{"a lions", "lions"}, data.Teams[1].Aliases, "aliases de-duplicated and sorted")

	// Same content: unchanged, same tag, nothing rewritten.
	again := build(t, newFake(), out, "aa")
	assert.Equal(t, StatusUnchanged, again["aa"].Status)
	assert.Equal(t, res["aa"].Tag, again["aa"].Tag)

	// Changed content: new tag.
	p := newFake()
	p.teams["aa"][0].Name = "A Lions FC"
	changed := build(t, p, out, "aa")
	assert.Equal(t, StatusBuilt, changed["aa"].Status)
	assert.NotEqual(t, res["aa"].Tag, changed["aa"].Tag)
	_, err = Verify(filepath.Join(out, "aa"))
	require.NoError(t, err)

	// No staging or previous directories are left behind.
	entries, err := os.ReadDir(out)
	require.NoError(t, err)
	for _, e := range entries {
		assert.False(t, strings.HasPrefix(e.Name(), "."), "leftover %s", e.Name())
	}
}

func TestBuild_FailureKeepsPreviousCatalogAndOtherLeagues(t *testing.T) {
	out := t.TempDir()
	require.Equal(t, StatusBuilt, build(t, newFake(), out, "aa", "bb")["aa"].Status)
	before, err := os.ReadFile(filepath.Join(out, "aa", TeamsFile))
	require.NoError(t, err)

	cases := map[string]func(p *fakeProvider){
		"provider error":  func(p *fakeProvider) { p.errs["aa"] = errors.New("HTTP 503") },
		"empty result":    func(p *fakeProvider) { p.teams["aa"] = nil },
		"invalid id":      func(p *fakeProvider) { p.teams["aa"][0].ID = "Lions" },
		"duplicate id":    func(p *fakeProvider) { p.teams["aa"][1].ID = "aa:lions" },
		"duplicate slug":  func(p *fakeProvider) { p.teams["aa"][1].Slug = "aa-lions" },
		"empty name":      func(p *fakeProvider) { p.teams["aa"][0].Name = " " },
		"wrong league":    func(p *fakeProvider) { p.teams["aa"][0].League = "bb" },
		"missing license": func(p *fakeProvider) { p.src.License = "" },
		"secret in data":  func(p *fakeProvider) { p.teams["aa"][0].Aliases = []string{"ghp_abcdefghijklmnopqrstuvwxyz0123"} },
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			p := newFake()
			p.teams["bb"][0].Name = "B Lions " + name // force a rebuild of bb
			mutate(p)
			res := build(t, p, out, "aa", "bb")
			assert.Equal(t, StatusFailed, res["aa"].Status)
			assert.NotEmpty(t, res["aa"].Error)
			if name != "missing license" { // the source is provider-wide
				assert.Equal(t, StatusBuilt, res["bb"].Status, "other leagues are independent")
			}

			after, err := os.ReadFile(filepath.Join(out, "aa", TeamsFile))
			require.NoError(t, err)
			assert.Equal(t, before, after, "last good catalog kept")
			_, err = Verify(filepath.Join(out, "aa"))
			assert.NoError(t, err)
		})
	}
}

func TestBuild_SeasonAndLimits(t *testing.T) {
	out := t.TempDir()
	res := Build(context.Background(), BuildOptions{OutDir: out, Leagues: []string{"aa"}, Season: "2025", Provider: newFake()})
	require.Equal(t, StatusBuilt, res[0].Status)
	assert.Equal(t, "2025", res[0].Season)

	res = Build(context.Background(), BuildOptions{OutDir: out, Leagues: []string{"bb"}, Provider: newFake(), MaxFileBytes: 100})
	assert.Equal(t, StatusFailed, res[0].Status)
	assert.Contains(t, res[0].Error, "limit")

	res = Build(context.Background(), BuildOptions{OutDir: out, Leagues: []string{"aa"}})
	assert.Equal(t, StatusFailed, res[0].Status)
}

func TestVerify_DetectsCorruption(t *testing.T) {
	cases := map[string]func(t *testing.T, dir string){
		"tampered data": func(t *testing.T, dir string) {
			rewrite(t, dir, TeamsFile, func(s string) string { return strings.Replace(s, "A Bears", "A Beers", 1) })
		},
		"tampered sums": func(t *testing.T, dir string) {
			rewrite(t, dir, ChecksumsFile, func(s string) string { return strings.Replace(s, "teams.json", "teams.jsn", 1) })
		},
		"missing data": func(t *testing.T, dir string) { require.NoError(t, os.Remove(filepath.Join(dir, TeamsFile))) },
		"missing sums": func(t *testing.T, dir string) { require.NoError(t, os.Remove(filepath.Join(dir, ChecksumsFile))) },
		"wrong tag": func(t *testing.T, dir string) {
			rewrite(t, dir, ManifestFile, func(s string) string { return strings.Replace(s, "catalog-aa-2026-", "catalog-aa-2027-", 1) })
		},
		"wrong digest": func(t *testing.T, dir string) {
			rewrite(t, dir, ManifestFile, func(s string) string { return strings.Replace(s, `"content_digest": "`, `"content_digest": "0`, 1) })
		},
		"unknown schema": func(t *testing.T, dir string) {
			rewrite(t, dir, ManifestFile, func(s string) string { return strings.Replace(s, `"schema_version": 1`, `"schema_version": 99`, 1) })
		},
		"wrong kind": func(t *testing.T, dir string) {
			rewrite(t, dir, ManifestFile, func(s string) string { return strings.Replace(s, Kind, "other", 1) })
		},
		"no license": func(t *testing.T, dir string) {
			rewrite(t, dir, ManifestFile, func(s string) string { return strings.Replace(s, `"license": "CC0-1.0"`, `"license": ""`, 1) })
		},
		"unknown field": func(t *testing.T, dir string) {
			rewrite(t, dir, ManifestFile, func(s string) string { return strings.Replace(s, "{", `{"extra": 1,`, 1) })
		},
		"secret in manifest": func(t *testing.T, dir string) {
			rewrite(t, dir, ManifestFile, func(s string) string {
				return strings.Replace(s, `"generator": "test"`, `"generator": "libsql://db.example"`, 1)
			})
		},
		"path traversal": func(t *testing.T, dir string) {
			rewrite(t, dir, ManifestFile, func(s string) string { return strings.Replace(s, `"name": "teams.json"`, `"name": "../teams.json"`, 1) })
		},
		"no manifest": func(t *testing.T, dir string) { require.NoError(t, os.Remove(filepath.Join(dir, ManifestFile))) },
	}
	for name, corrupt := range cases {
		t.Run(name, func(t *testing.T) {
			out := t.TempDir()
			require.Equal(t, StatusBuilt, build(t, newFake(), out, "aa")["aa"].Status)
			dir := filepath.Join(out, "aa")
			corrupt(t, dir)
			_, err := Verify(dir)
			assert.Error(t, err)

			// A corrupt directory is rebuilt, not reported unchanged.
			res := build(t, newFake(), out, "aa")
			assert.Equal(t, StatusBuilt, res["aa"].Status, res["aa"].Error)
			_, err = Verify(dir)
			assert.NoError(t, err)
		})
	}
}

func TestVerify_RecordCountMismatch(t *testing.T) {
	out := t.TempDir()
	require.Equal(t, StatusBuilt, build(t, newFake(), out, "aa")["aa"].Status)
	dir := filepath.Join(out, "aa")
	m, err := os.ReadFile(filepath.Join(dir, ManifestFile))
	require.NoError(t, err)
	bad := strings.Replace(string(m), `"teams": 2`, `"teams": 3`, 1)
	require.NoError(t, os.WriteFile(filepath.Join(dir, ManifestFile), []byte(bad), 0o600))
	// Keep SHA256SUMS consistent so only the record count is wrong.
	sums := checksumLines([]FileEntry{{Name: TeamsFile, SHA256: sha256Hex(mustRead(t, dir, TeamsFile))}, {Name: ManifestFile, SHA256: sha256Hex([]byte(bad))}})
	require.NoError(t, os.WriteFile(filepath.Join(dir, ChecksumsFile), []byte(sums), 0o600))
	_, err = Verify(dir)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "manifest records 3")
}

func TestReadLimited(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "f")
	require.NoError(t, os.WriteFile(p, []byte("12345"), 0o600))
	_, err := readLimited(p, 4)
	assert.Error(t, err)
	b, err := readLimited(p, 5)
	require.NoError(t, err)
	assert.Equal(t, "12345", string(b))
	_, err = readLimited(dir, 5)
	assert.Error(t, err, "directories are rejected")
}

func TestReleaseTag(t *testing.T) {
	assert.Equal(t, "catalog-ncaa-fbs-2026-27-0123456789ab", ReleaseTag("ncaa-fbs", "2026-27", "0123456789abcdef"))
	assert.Equal(t, "catalog-nfl-2026-abc", ReleaseTag("nfl", "2026", "abc"))
}

func TestDecodeStrict_TrailingData(t *testing.T) {
	var v map[string]any
	assert.Error(t, decodeStrict([]byte(`{} {}`), &v))
	assert.NoError(t, decodeStrict([]byte("{}\n"), &v))
}

func rewrite(t *testing.T, dir, name string, f func(string) string) {
	t.Helper()
	b := mustRead(t, dir, name)
	require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte(f(string(b))), 0o600))
}

func mustRead(t *testing.T, dir, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, name))
	require.NoError(t, err)
	return b
}
