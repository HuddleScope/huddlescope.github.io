package cli

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/HuddleScope/huddlescope.github.io/internal/adapters/storage/sqlite"
	"github.com/HuddleScope/huddlescope.github.io/internal/application"
	"github.com/HuddleScope/huddlescope.github.io/internal/config"
	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
	"github.com/HuddleScope/huddlescope.github.io/internal/fixturegen"
	"github.com/HuddleScope/huddlescope.github.io/internal/snapshotv1"
)

const (
	cliLeakURL  = "https://www.profootballnetwork.com/nba/luka-doncic-lakers-future-fans-react/"
	cliValidURL = "https://www.profootballnetwork.com/nfl/falcons-fire-raheem-morris/"
)

// reclassifyEnv points the CLI at the committed production configuration and
// a throwaway sqlite file seeded with one leak and one valid NFL story.
func reclassifyEnv(t *testing.T) (dbPath string, d *Deps) {
	t.Helper()
	conf := func(name string) string {
		p, err := filepath.Abs(filepath.Join("..", "..", "conf", name))
		require.NoError(t, err)
		return p
	}
	dbPath = filepath.Join(t.TempDir(), "hs.db")
	t.Setenv("HSC_STORAGE_BACKEND", "sqlite-file")
	t.Setenv("HSC_STORAGE_PATH", dbPath)
	t.Setenv("HSC_SOURCES_FILE", conf("sources.yaml"))
	t.Setenv("HSC_LEAGUES_FILE", conf("leagues.yaml"))
	t.Setenv("HSC_TEAMS_FILE", conf("teams.yaml"))
	t.Setenv("HSC_RELEVANCE_FILE", conf("nfl_relevance.yaml"))
	t.Setenv("HSC_CLUSTERING_FILE", conf("clustering.yaml"))

	repo, err := sqlite.NewRepository(dbPath)
	require.NoError(t, err)
	at := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
	for _, e := range []domain.FeedEntry{
		{Source: "pfn", GUID: "doncic", PublishedAt: at, Title: "Luka Doncic's Lakers future: fans react", URL: cliLeakURL},
		{Source: "pfn", GUID: "morris", PublishedAt: at, Title: "Falcons fire head coach Raheem Morris after NFL season", URL: cliValidURL},
	} {
		_, err := repo.Upsert(domain.Story{}.Canonicalize(e))
		require.NoError(t, err)
	}
	require.NoError(t, repo.Close())

	now := time.Date(2026, 12, 2, 15, 0, 0, 0, time.UTC)
	d = NewDeps(WithNow(func() time.Time { return now }))
	return dbPath, d
}

func runReclassifyCLI(t *testing.T, d *Deps, args ...string) (string, error) {
	t.Helper()
	var out strings.Builder
	cmd := NewRelevanceCommand(d)
	cmd.SetOut(&out)
	cmd.SetErr(&strings.Builder{})
	cmd.SetArgs(append([]string{"reclassify"}, args...))
	err := cmd.Execute()
	return out.String(), err
}

func visibleURLs(t *testing.T, dbPath string) []string {
	t.Helper()
	repo, err := sqlite.NewRepository(dbPath)
	require.NoError(t, err)
	defer func() { _ = repo.Close() }()
	stories, err := repo.List()
	require.NoError(t, err)
	var out []string
	for _, s := range stories {
		out = append(out, s.URL)
	}
	return out
}

func exitCode(err error) int {
	var ee *ExitError
	if errors.As(err, &ee) {
		return ee.Code
	}
	return -1
}

func loadedRuleset(t *testing.T) string {
	t.Helper()
	cfg, err := config.LoadWith("", config.Overrides{})
	require.NoError(t, err)
	clf, err := cfg.RelevanceClassifier()
	require.NoError(t, err)
	return clf.Version()
}

func TestReclassifyCLI_DryRunApplyRollback(t *testing.T) {
	dbPath, d := reclassifyEnv(t)
	backupDir := filepath.Join(t.TempDir(), "backups")

	// Dry run (default): JSON report, no writes.
	out, err := runReclassifyCLI(t, d, "--dry-run", "-o", "json", "--check-url", cliLeakURL)
	require.NoError(t, err)
	var rep application.ReclassifyReport
	require.NoError(t, json.Unmarshal([]byte(out), &rep))
	assert.Equal(t, "dry-run", rep.Mode)
	assert.Equal(t, 1, rep.Counts[domain.ReclassifyQuarantine])
	require.Len(t, rep.URLChecks, 1)
	assert.Equal(t, application.URLWillBeQuarantined, rep.URLChecks[0].Status)
	assert.ElementsMatch(t, []string{cliLeakURL, cliValidURL}, visibleURLs(t, dbPath))

	// Usage errors: apply needs the reviewed ruleset and a backup dir.
	_, err = runReclassifyCLI(t, d, "--apply", "--backup-dir", backupDir)
	assert.Equal(t, 2, exitCode(err))
	_, err = runReclassifyCLI(t, d, "--apply", "--ruleset", "0-not-loaded", "--backup-dir", backupDir)
	assert.Equal(t, 2, exitCode(err))
	_, err = runReclassifyCLI(t, d, "--apply", "--dry-run")
	assert.Equal(t, 2, exitCode(err))
	assert.ElementsMatch(t, []string{cliLeakURL, cliValidURL}, visibleURLs(t, dbPath))

	ruleset := loadedRuleset(t)
	out, err = runReclassifyCLI(t, d, "--apply", "--ruleset", ruleset, "--backup-dir", backupDir,
		"--check-url", cliLeakURL, "--require-clean-urls", "-o", "json")
	require.NoError(t, err, out)
	require.NoError(t, json.Unmarshal([]byte(out), &rep))
	require.NotNil(t, rep.Applied)
	assert.Equal(t, 1, rep.Applied.Quarantined)
	assert.Equal(t, application.URLQuarantined, rep.URLChecks[0].Status)
	assert.Equal(t, []string{cliValidURL}, visibleURLs(t, dbPath))

	// The backup was persisted before the mutation and is owner-readable.
	info, err := os.Stat(rep.Backup)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())
	assert.Equal(t, filepath.Dir(rep.Backup), backupDir)

	// Idempotent repeat.
	out, err = runReclassifyCLI(t, d, "--apply", "--ruleset", ruleset, "--backup-dir", backupDir, "-o", "json")
	require.NoError(t, err, out)
	require.NoError(t, json.Unmarshal([]byte(out), &rep))
	assert.Equal(t, 0, rep.Applied.Quarantined)
	assert.Equal(t, 1, rep.Counts[domain.ReclassifyAlreadyQuarantined])

	// Rollback dry run writes nothing; rollback restores visibility.
	backupFile := filepath.Join(backupDir, "reclassify-20261202T150000Z.json")
	out, err = runReclassifyCLI(t, d, "rollback", "--backup", backupFile, "--dry-run")
	require.NoError(t, err, out)
	assert.Equal(t, []string{cliValidURL}, visibleURLs(t, dbPath))
	out, err = runReclassifyCLI(t, d, "rollback", "--backup", backupFile)
	require.NoError(t, err, out)
	assert.Contains(t, out, "quarantines 1/1 released")
	assert.ElementsMatch(t, []string{cliLeakURL, cliValidURL}, visibleURLs(t, dbPath))
}

func TestReclassifyCLI_MaxChangesWritesNothing(t *testing.T) {
	dbPath, d := reclassifyEnv(t)
	backupDir := filepath.Join(t.TempDir(), "b")
	// Seed a second leak so the plan has two changes.
	repo, err := sqlite.NewRepository(dbPath)
	require.NoError(t, err)
	_, err = repo.Upsert(domain.Story{}.Canonicalize(domain.FeedEntry{Source: "pfn", GUID: "lebron",
		PublishedAt: time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC), Title: "LeBron James and the 2011 Finals",
		URL: "https://www.profootballnetwork.com/nba/lebron-james-2011-finals-fans-react/"}))
	require.NoError(t, err)
	require.NoError(t, repo.Close())

	_, err = runReclassifyCLI(t, d, "--apply", "--ruleset", loadedRuleset(t), "--backup-dir", backupDir, "--max-changes", "1")
	assert.Equal(t, 3, exitCode(err))
	assert.Len(t, visibleURLs(t, dbPath), 3)
	_, statErr := os.Stat(backupDir)
	assert.True(t, os.IsNotExist(statErr), "no backup is written when the apply is refused")
}

func TestReclassifyCLI_RequireCleanURLsFailsDryRunWhileVisible(t *testing.T) {
	_, d := reclassifyEnv(t)
	// A visible, admitted URL checked as known-bad fails the run.
	_, err := runReclassifyCLI(t, d, "--check-url", cliValidURL, "--require-clean-urls")
	assert.Equal(t, 1, exitCode(err))
}

func TestReclassifyCLI_MemoryBackendRefused(t *testing.T) {
	_, d := reclassifyEnv(t)
	t.Setenv("HSC_STORAGE_BACKEND", "memory")
	_, err := runReclassifyCLI(t, d)
	assert.Equal(t, 1, exitCode(err))
}

func TestReclassifyCLI_ApplyRefusedWhileIngestHoldsLease(t *testing.T) {
	dbPath, d := reclassifyEnv(t)
	repo, err := sqlite.NewRepository(dbPath)
	require.NoError(t, err)
	defer func() { _ = repo.Close() }()
	_, ok, err := sqlite.NewIngestLeaseRepoFromDB(repo.DB()).Acquire(context.Background(), "ingest-host", time.Hour)
	require.NoError(t, err)
	require.True(t, ok)

	backupDir := filepath.Join(t.TempDir(), "b")
	_, err = runReclassifyCLI(t, d, "--apply", "--ruleset", loadedRuleset(t), "--backup-dir", backupDir)
	assert.Equal(t, 1, exitCode(err))
	assert.Contains(t, err.Error(), "ingest-host")
	assert.Len(t, visibleURLs(t, dbPath), 2, "nothing is written without the lease")
}

// writeAdmissionWorkspace is an exported workspace whose only story is the
// given publisher link (issue #337).
func writeAdmissionWorkspace(t *testing.T, sourceID, title, url string) string {
	t.Helper()
	root := t.TempDir()
	dataDir := filepath.Join(root, "data")
	require.NoError(t, os.MkdirAll(dataDir, 0o750))
	snap := domain.Snapshot{
		Version: "1", GeneratedAt: "2026-12-02T12:00:00Z",
		Stories: []domain.SnapshotStory{{ID: "s1", Title: title, Summary: title,
			FirstPublishedAt: "2026-12-02T10:00:00Z", LastPublishedAt: "2026-12-02T10:00:00Z", Score: 1,
			Publishers: []domain.PublisherRef{{ID: sourceID, Name: "PFN", URL: url}}}},
		Latest: []domain.SnapshotArticle{{SourceID: sourceID, SourceName: "PFN", Title: title, URL: url, PublishedAt: "2026-12-02T10:00:00Z"}},
		Teams:  []domain.SnapshotTeam{{Slug: "atlanta-falcons", Name: "Atlanta Falcons", ShortName: "Falcons", Abbreviation: "ATL"}},
		// The v1 synthesis reads the article listing from the story page
		// projection (issue #456), so the workspace carries it like a real
		// homepage.json does.
		StoryPages: []domain.SnapshotStoryPage{{
			StoryID: "s1", Slug: "s1", Title: title, Canonical: "/stories/s1/",
			Articles: []domain.SnapshotPublisherArticle{{
				SourceID: sourceID, SourceName: "PFN", Title: title, URL: url, PublishedAt: "2026-12-02T10:00:00Z",
			}},
		}},
	}
	data, err := json.Marshal(snap)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(dataDir, "homepage.json"), data, 0o644))
	return dataDir
}

func TestSnapshotValidate_AdmissionRejectsContaminatedArtifact(t *testing.T) {
	_, _ = reclassifyEnv(t)
	for _, tc := range []struct {
		name, title, url string
		wantErr          bool
	}{
		{"contaminated", "Luka Doncic's Lakers future: fans react", cliLeakURL, true},
		{"clean", "Falcons fire head coach Raheem Morris after NFL season", cliValidURL, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dataDir := writeAdmissionWorkspace(t, "pfn", tc.title, tc.url)
			artifact := filepath.Join(t.TempDir(), "snap.tar.gz")
			state, err := fixturegen.FromProjection(dataDir, "", fixturegen.Options{})
			require.NoError(t, err)
			_, err = snapshotv1.Build(state, artifact)
			require.NoError(t, err)

			// Without --admission the artifact is structurally valid.
			plain := newSnapshotValidateCmd()
			plain.SetOut(&strings.Builder{})
			plain.SetErr(&strings.Builder{})
			plain.SetArgs([]string{artifact})
			require.NoError(t, plain.Execute())

			var stderr strings.Builder
			cmd := newSnapshotValidateCmd()
			cmd.SetOut(&strings.Builder{})
			cmd.SetErr(&stderr)
			cmd.SetArgs([]string{artifact, "--admission"})
			err = cmd.Execute()
			if !tc.wantErr {
				require.NoError(t, err, stderr.String())
				return
			}
			assert.Equal(t, 1, exitCode(err))
			assert.Contains(t, stderr.String(), cliLeakURL)
		})
	}
}

// Issue #343: --only retag writes no quarantine; the leak stays planned and
// is reported as deferred. An unknown --only value is a usage error.
func TestReclassifyCLI_OnlyRetagDefersQuarantine(t *testing.T) {
	dbPath, d := reclassifyEnv(t)
	before := visibleURLs(t, dbPath)
	backupDir := filepath.Join(t.TempDir(), "b")
	out, err := runReclassifyCLI(t, d, "--apply", "--only", "retag", "--ruleset", loadedRuleset(t), "--backup-dir", backupDir)
	require.NoError(t, err, out)
	assert.Contains(t, out, "only: retag is written; deferred (reported, not written): retag 0, quarantine 1")
	assert.ElementsMatch(t, before, visibleURLs(t, dbPath), "--only retag must quarantine nothing")

	_, err = runReclassifyCLI(t, d, "--only", "keep")
	assert.Equal(t, 2, exitCode(err))
}
