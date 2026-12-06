package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/HuddleScope/huddlescope.github.io/internal/adapters/storage/sqlite"
	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
)

// membershipsEnv is a sqlite-file database (production conf/*) holding one
// story the NFL gate admitted and one stored before the gate record existed.
func membershipsEnv(t *testing.T) (string, *Deps) {
	t.Helper()
	dbPath, d := reclassifyEnv(t) // two gate-less pfn stories
	leagues, err := filepath.Abs(filepath.Join("..", "..", "conf", "leagues.yaml"))
	require.NoError(t, err)
	t.Setenv("HSC_LEAGUES_FILE", leagues)
	repo, err := sqlite.NewRepository(dbPath)
	require.NoError(t, err)
	st := domain.Story{}.Canonicalize(domain.FeedEntry{
		Source: "espn-nfl", GUID: "admitted", Title: "Chiefs sign a receiver",
		PublishedAt: time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC), URL: "https://www.espn.com/nfl/story/_/id/1",
		Admission: &domain.AdmissionRecord{RulesetVersion: "r1", Decision: domain.RelevanceAcceptNFL},
	})
	_, err = repo.Upsert(st)
	require.NoError(t, err)
	require.NoError(t, repo.Close())
	return dbPath, d
}

func runStorageCLI(t *testing.T, d *Deps, args ...string) (string, error) {
	t.Helper()
	var out strings.Builder
	cmd := NewStorageCommand(d)
	cmd.SetOut(&out)
	cmd.SetErr(&strings.Builder{})
	cmd.SetArgs(append([]string{"memberships"}, args...))
	err := cmd.Execute()
	return out.String(), err
}

func TestStorageMemberships_PlanApplyValidateRollback(t *testing.T) {
	_, d := membershipsEnv(t)

	out, err := runStorageCLI(t, d, "plan")
	require.NoError(t, err)
	assert.Contains(t, out, "legacy league nfl")
	assert.Contains(t, out, "stories/legacy")
	assert.Contains(t, out, "stories/no_gate_record")
	assert.Contains(t, out, "dry run: nothing was written")

	_, err = runStorageCLI(t, d, "validate")
	assert.Equal(t, 1, exitCode(err), "pending rows block the cutover")

	_, err = runStorageCLI(t, d, "apply")
	assert.Equal(t, 2, exitCode(err), "apply needs --backup-dir")
	_, err = runStorageCLI(t, d, "plan", "--league", "ncaa")
	assert.Equal(t, 2, exitCode(err), "a grouping is not a league")

	backupDir := t.TempDir()
	out, err = runStorageCLI(t, d, "apply", "--backup-dir", backupDir, "--batch-size", "1")
	require.NoError(t, err)
	backup := filepath.Join(backupDir, "memberships-20261202T150000Z.json")
	assert.Contains(t, out, "backup: "+backup)
	info, err := os.Stat(backup)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())

	out, err = runStorageCLI(t, d, "validate", "-o", "json")
	require.NoError(t, err)
	assert.Contains(t, out, `"ok": true`)

	out, err = runStorageCLI(t, d, "apply", "--backup-dir", t.TempDir())
	require.NoError(t, err)
	assert.Contains(t, out, "0 row changes", "rerun is a no-op")

	// A tampered backup is refused.
	tampered := filepath.Join(t.TempDir(), "tampered.json")
	data, err := os.ReadFile(backup)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(tampered, []byte(strings.Replace(string(data), `"review"`, `"legacy"`, 1)), 0o600))
	_, err = runStorageCLI(t, d, "rollback", "--backup", tampered)
	assert.Equal(t, 1, exitCode(err))

	out, err = runStorageCLI(t, d, "rollback", "--backup", backup)
	require.NoError(t, err)
	assert.Contains(t, out, "restored 3 of 3 rows")
	_, err = runStorageCLI(t, d, "validate")
	assert.Equal(t, 1, exitCode(err), "rolled-back rows are pending again")

	out, err = runStorageCLI(t, d, "reindex")
	require.NoError(t, err)
	assert.Contains(t, out, "league index rebuilt")
}

func TestStorageMemberships_FlagErrors(t *testing.T) {
	_, d := membershipsEnv(t)
	_, err := runStorageCLI(t, d, "plan", "-o", "yaml")
	assert.Equal(t, 2, exitCode(err))
	_, err = runStorageCLI(t, d, "rollback")
	assert.Equal(t, 2, exitCode(err))
	_, err = runStorageCLI(t, d, "apply", "--backup-dir", t.TempDir(), "--batch-size", "0")
	assert.Equal(t, 2, exitCode(err))
	_, err = runStorageCLI(t, d, "rollback", "--backup", filepath.Join(t.TempDir(), "missing.json"))
	assert.Equal(t, 1, exitCode(err))
}

func TestStorageMemberships_NeedsRegistry(t *testing.T) {
	_, d := membershipsEnv(t)
	t.Setenv("HSC_LEAGUES_FILE", filepath.Join(t.TempDir(), "none.yaml"))
	// Legacy mode rejects sources that list leagues (the committed CFL
	// sources do, issue #314), so this run uses one plain NFL source.
	legacySources := filepath.Join(t.TempDir(), "sources.yaml")
	require.NoError(t, os.WriteFile(legacySources, []byte(`sources:
  - id: espn-nfl
    name: ESPN NFL
    url: https://www.espn.com/espn/rss/nfl/news
    category: national
    enabled: true
    admission: strict
`), 0o600))
	t.Setenv("HSC_SOURCES_FILE", legacySources)
	_, err := runStorageCLI(t, d, "plan")
	assert.Equal(t, 2, exitCode(err), "legacy single-league mode has no registry to backfill from")
}
