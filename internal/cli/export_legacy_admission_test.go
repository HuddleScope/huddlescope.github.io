package cli

import (
	"context"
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

// Issue #369 (GATE-07): publish #183 withheld 84% of the stored stories with
// gate_unavailable because export never received the relevance classifier.
// A legacy story (stored before admission decisions were recorded) must be
// reevaluated from its stored metadata and source policy, while non-NFL
// leaks and quarantined rows stay out.

const (
	// The concrete NFL example withheld by publish #183.
	packersLegacyURL = "https://www.acmepackingcompany.com/general/90106/green-bay-packers-news-what-does-the-defense-look-like-with-micah-parsons"
	// An NFL story quarantined by an operator (issue #337).
	packersQuarantinedURL = "https://www.acmepackingcompany.com/general/90107/packers-sign-veteran-kicker-quarantined"
)

// incidentLeaks are the six URLs of the December 2, 2026 incident (issue
// #338), stored here as legacy rows without a recorded decision.
var incidentLeaks = []domain.FeedEntry{
	{Source: "pfn", GUID: "leak-a", Title: "Luka Doncic sparks fan debate with stance on Lakers future",
		URL: "https://www.profootballnetwork.com/nba/luka-doncic-lakers-future-fans-react/"},
	{Source: "pfn", GUID: "leak-b", Title: "Hoops fans unforgiving as LeBron James revisits 2011 Finals",
		URL: "https://www.profootballnetwork.com/nba/lebron-james-2011-finals-fans-react/"},
	{Source: "pfn", GUID: "leak-c", Title: "Jason Whitlock claims the Liberty want Caitlin Clark as the bad guy",
		URL: "https://www.profootballnetwork.com/wnba/whitlock-stephanie-white-kelsey-mitchell-liberty/"},
	{Source: "pfn", GUID: "leak-d", Title: "Knicks superfan starstruck meeting LeBron James",
		URL: "https://www.profootballnetwork.com/nba/chalamet-starstruck-lebron-james-podcast/"},
	{Source: "pft-nbc", GUID: "leak-e", Title: "Long-expected MLB lockout is coming tonight",
		Summary: "The NFL has not had a work stoppage since 2011.",
		URL:     "https://www.nbcsports.com/nfl/profootballtalk/rumor-mill/news/long-expected-mlb-lockout-is-coming-tonight"},
	{Source: "pft-nbc", GUID: "leak-f", Title: "Colorado State fires Jim Mora for cause",
		Summary: "Mora, a former Atlanta Falcons and Seattle Seahawks head coach, was in his second season.",
		URL:     "https://www.nbcsports.com/nfl/profootballtalk/rumor-mill/news/colorado-state-fires-jim-mora-for-cause"},
}

var incidentSlugs = []string{
	"luka-doncic-lakers-future-fans-react",
	"lebron-james-2011-finals-fans-react",
	"whitlock-stephanie-white-kelsey-mitchell-liberty",
	"chalamet-starstruck-lebron-james-podcast",
	"long-expected-mlb-lockout-is-coming-tonight",
	"colorado-state-fires-jim-mora-for-cause",
}

type legacyExportEnv struct {
	dbPath, dataDir, contentDir string
	deps                        *Deps
}

// legacyExportEnv seeds a sqlite store with legacy rows (no admission
// record) under the committed production configuration. Stories are
// published two hours ago so they fall inside the export window.
func newLegacyExportEnv(t *testing.T) legacyExportEnv {
	t.Helper()
	_, d := reclassifyEnv(t) // production conf/*, empty-ish sqlite file
	env := legacyExportEnv{
		dbPath:     filepath.Join(t.TempDir(), "legacy.db"),
		dataDir:    filepath.Join(t.TempDir(), "data"),
		contentDir: filepath.Join(t.TempDir(), "stories"),
		deps:       d,
	}
	t.Setenv("HSC_STORAGE_PATH", env.dbPath)
	t.Setenv("HSC_PUBLISH_SITE_DATA", "false")
	t.Setenv("HSC_MEDIA_FILE", filepath.Join(t.TempDir(), "absent-media.yaml"))

	repo, err := sqlite.NewRepository(env.dbPath)
	require.NoError(t, err)
	defer func() { _ = repo.Close() }()

	// Pinned to the CLI's effective clock (issue #427): the export only reads
	// stories published inside the routine content window ending at that
	// as-of, and this environment pins it to 2026-12-02T15:00Z.
	pub := d.Now().UTC().Add(-2 * time.Hour).Truncate(time.Second)
	entries := append([]domain.FeedEntry{
		{Source: "acmepackingcompany", GUID: "apc-parsons", PublishedAt: pub,
			Title:   "Green Bay Packers news: What does the defense look like with Micah Parsons?",
			Summary: "How Jeff Hafley's defense changes with Micah Parsons on the edge.",
			URL:     packersLegacyURL},
		{Source: "acmepackingcompany", GUID: "apc-kicker", PublishedAt: pub,
			Title: "Packers sign veteran kicker before Week 14", URL: packersQuarantinedURL},
	}, incidentLeaks...)
	for _, e := range entries {
		if e.PublishedAt.IsZero() {
			e.PublishedAt = pub
		}
		s := domain.Story{}.Canonicalize(e)
		require.Nil(t, s.Admission, "fixture must be a legacy row without a recorded decision")
		_, err := repo.Upsert(s)
		require.NoError(t, err)
	}

	// Quarantine the kicker story as an operator reclassification would.
	store := sqlite.NewAdmissionStoreFromDB(repo.DB())
	records, err := store.ListStoredRecords(context.Background())
	require.NoError(t, err)
	var key string
	for _, r := range records {
		if r.URL == packersQuarantinedURL {
			key = r.StoryKey
		}
	}
	require.NotEmpty(t, key)
	n, err := store.Quarantine(context.Background(), []domain.QuarantineEntry{{
		StoryKey: key, URL: packersQuarantinedURL, SourceID: "acmepackingcompany",
		Decision: domain.RelevanceRejectNonNFL, Policy: domain.AdmissionTeamDedicated,
		Reasons: []string{"operator_review"}, RunID: "test", QuarantinedAt: pub,
	}})
	require.NoError(t, err)
	require.Equal(t, 1, n)
	return env
}

func (e legacyExportEnv) run(t *testing.T) (stderr string, err error) {
	t.Helper()
	var out, errOut strings.Builder
	cmd := NewExportCommand(e.deps)
	cmd.SetOut(&out)
	cmd.SetErr(&errOut)
	cmd.SetArgs([]string{"run", "--data-dir", e.dataDir, "--content-dir", e.contentDir})
	err = cmd.Execute()
	return errOut.String(), err
}

func (e legacyExportEnv) homepage(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(e.dataDir, "homepage.json"))
	require.NoError(t, err)
	return string(b)
}

func assertNoExcludedContent(t *testing.T, homepage string) {
	t.Helper()
	for _, slug := range incidentSlugs {
		assert.NotContains(t, homepage, slug, "incident URL must stay excluded")
	}
	assert.NotContains(t, homepage, "packers-sign-veteran-kicker-quarantined", "quarantined content must stay excluded")
}

func TestExportCLI_ReevaluatesLegacyStories(t *testing.T) {
	env := newLegacyExportEnv(t)

	stderr, err := env.run(t)
	require.NoError(t, err, stderr)

	home := env.homepage(t)
	assert.Contains(t, home, "green-bay-packers-news-what-does-the-defense-look-like-with-micah-parsons",
		"an eligible legacy NFL story is recovered by reevaluation")
	assertNoExcludedContent(t, home)
	assert.NotContains(t, stderr, "no NFL relevance ruleset is loaded")
}

func TestExportCLI_MissingRulesetCannotAdmitLegacyStories(t *testing.T) {
	env := newLegacyExportEnv(t)
	t.Setenv("HSC_RELEVANCE_FILE", filepath.Join(t.TempDir(), "absent.yaml"))

	stderr, err := env.run(t)
	require.NoError(t, err, stderr)
	assert.Contains(t, stderr, "no NFL relevance ruleset is loaded")

	home := env.homepage(t)
	assert.NotContains(t, home, "micah-parsons", "a legacy story is withheld without a ruleset")
	assertNoExcludedContent(t, home)
}

func TestExportCLI_InvalidRulesetFailsAndKeepsLastGoodSite(t *testing.T) {
	env := newLegacyExportEnv(t)
	_, err := env.run(t)
	require.NoError(t, err)
	good := env.homepage(t)
	require.Contains(t, good, "micah-parsons")

	bad := filepath.Join(t.TempDir(), "nfl_relevance.yaml")
	require.NoError(t, os.WriteFile(bad, []byte("version: broken\nunknown_key: [\n"), 0o600))
	t.Setenv("HSC_RELEVANCE_FILE", bad)

	_, err = env.run(t)
	require.Error(t, err)
	assert.Equal(t, good, env.homepage(t), "a failed export leaves the last known good site")
}

func TestExportCLI_QueryFailureSurfacesErrorAndKeepsLastGoodSite(t *testing.T) {
	env := newLegacyExportEnv(t)
	_, err := env.run(t)
	require.NoError(t, err)
	good := env.homepage(t)

	// Force every story query to fail (stands in for a Turso query error).
	repo, err := sqlite.NewRepository(env.dbPath)
	require.NoError(t, err)
	_, err = repo.DB().Exec(`DROP TABLE story_articles`)
	require.NoError(t, err)
	require.NoError(t, repo.Close())

	stderr, err := env.run(t)
	require.Error(t, err, stderr)
	assert.Contains(t, err.Error(), "no such table", "the underlying query error is preserved")
	assert.Equal(t, good, env.homepage(t), "a failed export leaves the last known good site")
}
