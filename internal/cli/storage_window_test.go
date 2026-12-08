package cli

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/HuddleScope/huddlescope.github.io/internal/adapters/storage/sqlite"
	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
)

// Issue #427: storage window + storage timestamps CLI.

func windowEnv(t *testing.T) (dbPath string, d *Deps) {
	t.Helper()
	conf := func(name string) string {
		p, err := filepath.Abs(filepath.Join("..", "..", "conf", name))
		require.NoError(t, err)
		return p
	}
	dbPath = filepath.Join(t.TempDir(), "window.db")
	t.Setenv("HSC_STORAGE_BACKEND", "sqlite-file")
	t.Setenv("HSC_STORAGE_PATH", dbPath)
	t.Setenv("HSC_SOURCES_FILE", conf("sources.yaml"))
	t.Setenv("HSC_LEAGUES_FILE", conf("leagues.yaml"))
	t.Setenv("HSC_TEAMS_FILE", conf("teams.yaml"))
	t.Setenv("HSC_RELEVANCE_FILE", conf("nfl_relevance.yaml"))
	t.Setenv("HSC_CLUSTERING_FILE", conf("clustering.yaml"))

	now := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	repo, err := sqlite.NewRepository(dbPath)
	require.NoError(t, err)
	for _, e := range []domain.FeedEntry{
		{Source: "espn", GUID: "recent", Title: "Chiefs sign a veteran safety", PublishedAt: now.Add(-time.Hour), URL: "https://example.com/recent"},
		{Source: "nfl", GUID: "old", Title: "Packers release a guard", PublishedAt: now.Add(-40 * 24 * time.Hour), URL: "https://example.com/old"},
		{Source: "cbs", GUID: "future", Title: "Bills hire a coordinator", PublishedAt: now.Add(48 * time.Hour), URL: "https://example.com/future"},
	} {
		_, err := repo.Upsert(domain.Story{}.Canonicalize(e))
		require.NoError(t, err)
	}
	require.NoError(t, repo.Close())
	return dbPath, NewDeps(WithNow(func() time.Time { return now }))
}

func runStorageWindowCLI(t *testing.T, d *Deps, args ...string) (string, error) {
	t.Helper()
	var out strings.Builder
	cmd := NewStorageCommand(d)
	cmd.SetOut(&out)
	cmd.SetErr(&strings.Builder{})
	cmd.SetArgs(args)
	err := cmd.Execute()
	return out.String(), err
}

func TestStorageWindow_Report(t *testing.T) {
	_, d := windowEnv(t)

	out, err := runStorageWindowCLI(t, d, "window")
	require.NoError(t, err)
	assert.Contains(t, out, "routine content window: 2026-11-24T12:00:00Z .. 2026-12-08T12:05:00Z")
	assert.Contains(t, out, "stored     3")
	assert.Contains(t, out, "inWindow   1")
	assert.Contains(t, out, "expired    1")
	assert.Contains(t, out, "future     1")
	assert.Contains(t, out, "candidate reduction: 2 of 3 stored stories outside the window (66.7%)")

	out, err = runStorageWindowCLI(t, d, "window", "-o", "json")
	require.NoError(t, err)
	assert.Contains(t, out, `"inWindow": 1`)
	assert.Contains(t, out, `"expired": 1`)
	assert.Contains(t, out, `"future": 1`)

	// A wider window pulls the expired story in, without re-reading history:
	// the window is still a bounded range.
	out, err = runStorageWindowCLI(t, d, "window", "--days", "60")
	require.NoError(t, err)
	assert.Contains(t, out, "inWindow   2")
}

func TestStorageTimestamps_AuditAndRepair(t *testing.T) {
	dbPath, d := windowEnv(t)

	// A shaped-but-invalid date passes the schema check and is exactly what
	// the audit must report; the future story is canonical but beyond the
	// publication skew.
	db, err := sqlite.NewRepository(dbPath)
	require.NoError(t, err)
	if _, err := db.DB().Exec(`UPDATE stories SET published_at = '2026-13-45T99:99:99Z' WHERE canonical_url = 'https://example.com/old'`); err != nil {
		t.Fatalf("seed invalid timestamp: %v", err)
	}
	require.NoError(t, db.Close())

	out, err := runStorageWindowCLI(t, d, "timestamps", "audit")
	require.NoError(t, err)
	assert.Contains(t, out, "3 scanned")
	assert.Contains(t, out, "1 canonical")
	assert.Contains(t, out, "unparseable")
	assert.Contains(t, out, "future")
	assert.NotContains(t, out, "every stored timestamp is canonical UTC")

	out, err = runStorageWindowCLI(t, d, "timestamps", "audit", "-o", "json")
	require.NoError(t, err)
	assert.Contains(t, out, `"scanned": 3`)
	assert.Contains(t, out, `"issue": "unparseable"`)

	// Nothing here is safely repairable: invalid and missing values are never
	// guessed, and a future date is not clamped.
	out, err = runStorageWindowCLI(t, d, "timestamps", "repair")
	require.NoError(t, err)
	assert.Contains(t, out, "dry-run")
	assert.Contains(t, out, "0 repairable")
	assert.Contains(t, out, "dry run: nothing was written")
	assert.Contains(t, out, "skipped")

	out, err = runStorageWindowCLI(t, d, "timestamps", "repair", "--apply")
	require.NoError(t, err)
	assert.Contains(t, out, "repair (apply): 0 repairable")
}

func TestStorageWindow_RequiresSQLBackend(t *testing.T) {
	t.Setenv("HSC_STORAGE_BACKEND", "memory")
	d := NewDeps()
	_, err := runStorageWindowCLI(t, d, "window")
	require.Error(t, err)
	assert.Equal(t, 2, exitCode(err))
	assert.Contains(t, err.Error(), "does not expose a SQL handle")
}
