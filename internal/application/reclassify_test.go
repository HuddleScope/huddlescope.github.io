package application_test

import (
	"context"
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
)

// The six production leaks reported on December 2, 2026 (issues #337, #338).
// Titles and summaries are bounded synthetic reproductions of the stored
// metadata; no article text.
var reportedLeaks = []domain.FeedEntry{
	{Source: "pfn", GUID: "doncic", Title: "Luka Doncic's Lakers future: fans react",
		Summary: "Fans weigh in on the Lakers star.", URL: "https://www.profootballnetwork.com/nba/luka-doncic-lakers-future-fans-react/"},
	{Source: "pfn", GUID: "lebron-2011", Title: "LeBron James and the 2011 Finals: fans react",
		Summary: "NBA fans revisit the Heat's loss.", URL: "https://www.profootballnetwork.com/nba/lebron-james-2011-finals-fans-react/"},
	{Source: "pfn", GUID: "whitlock", Title: "Whitlock on Stephanie White, Kelsey Mitchell and the Liberty",
		Summary: "The WNBA debate continues.", URL: "https://www.profootballnetwork.com/wnba/whitlock-stephanie-white-kelsey-mitchell-liberty/"},
	{Source: "pfn", GUID: "chalamet", Title: "Chalamet starstruck by LeBron James on podcast",
		Summary: "The actor talks NBA.", URL: "https://www.profootballnetwork.com/nba/chalamet-starstruck-lebron-james-podcast/"},
	{Source: "pft-nbc", GUID: "lockout", Title: "Long-expected MLB lockout is coming tonight",
		Summary: "The NFL has not had a work stoppage since 2011.",
		URL:     "https://www.nbcsports.com/nfl/profootballtalk/rumor-mill/news/long-expected-mlb-lockout-is-coming-tonight"},
	{Source: "pft-nbc", GUID: "mora", Title: "Colorado State fires Jim Mora for cause",
		Summary: "Mora, a former Atlanta Falcons and Seattle Seahawks head coach, was in his second season.",
		URL:     "https://www.nbcsports.com/nfl/profootballtalk/rumor-mill/news/colorado-state-fires-jim-mora-for-cause"},
}

// Valid NFL stories that must survive, including one stored with a stale
// background team (Falcons) by the pre-#336 attribution.
var validStories = []domain.FeedEntry{
	{Source: "pfn", GUID: "falcons-morris", Title: "Falcons fire head coach Raheem Morris after 4-13 NFL season",
		Summary: "Atlanta moves on from its head coach.", URL: "https://www.profootballnetwork.com/nfl/falcons-fire-raheem-morris/"},
	{Source: "pft-nbc", GUID: "falcons-morris-pft", Title: "Falcons fire Raheem Morris after 4-13 NFL season",
		Summary: "Atlanta Falcons move on from head coach Raheem Morris.",
		URL:     "https://www.nbcsports.com/nfl/profootballtalk/rumor-mill/news/falcons-fire-raheem-morris"},
	{Source: "pft-nbc", GUID: "commanders-hire", Title: "Commanders hire former Falcons coordinator as NFL defensive coach",
		Summary: "Washington adds a defensive coach.",
		URL:     "https://www.nbcsports.com/nfl/profootballtalk/rumor-mill/news/commanders-hire-coordinator"},
}

// mixedLeak is filed under PFN's /nba/ section but shares the Falcons
// headline, so the clusterer groups it with the two valid Falcons reports: a
// mixed cluster whose legitimate members must survive.
var mixedLeak = domain.FeedEntry{Source: "pfn", GUID: "falcons-nba", Title: "Falcons fire Raheem Morris after 4-13 NFL season",
	Summary: "Atlanta Falcons move on from head coach Raheem Morris.",
	URL:     "https://www.profootballnetwork.com/nba/falcons-fire-raheem-morris/"}

func repoConf(t *testing.T, name string) string {
	t.Helper()
	p, err := filepath.Abs(filepath.Join("..", "..", "conf", name))
	require.NoError(t, err)
	return p
}

// productionConfig loads the committed sources, teams, relevance ruleset and
// clustering tuning, so the test exercises the gate production runs.
func productionConfig(t *testing.T, dbPath string) config.Config {
	t.Helper()
	t.Setenv("HSC_STORAGE_BACKEND", "sqlite-file")
	t.Setenv("HSC_STORAGE_PATH", dbPath)
	t.Setenv("HSC_RELEVANCE_FILE", repoConf(t, "nfl_relevance.yaml"))
	t.Setenv("HSC_CLUSTERING_FILE", repoConf(t, "clustering.yaml"))
	t.Setenv("HSC_ENTITIES_FILE", repoConf(t, "entities.yaml"))
	t.Setenv("HSC_LEAGUES_FILE", repoConf(t, "leagues.yaml"))
	cfg, err := config.LoadWith("", config.Overrides{
		SourcesFile: repoConf(t, "sources.yaml"),
		TeamsFile:   repoConf(t, "teams.yaml"),
	})
	require.NoError(t, err)
	return cfg
}

// seedPreFixStore stores the leaks and the valid stories as the old gate
// did: admitted, without admission evidence, with the old attribution's
// teams (a background Falcons mention counted as a team).
func seedPreFixStore(t *testing.T, repo *sqlite.Repository, at time.Time) map[string]string {
	t.Helper()
	keys := map[string]string{}
	stale := map[string][]string{
		"mora":               {"atlanta-falcons", "seattle-seahawks"},
		"commanders-hire":    {"atlanta-falcons", "washington-commanders"},
		"falcons-morris":     {"atlanta-falcons"},
		"falcons-morris-pft": {"atlanta-falcons"},
		"falcons-nba":        {"atlanta-falcons"},
	}
	all := append(append([]domain.FeedEntry{}, reportedLeaks...), validStories...)
	all = append(all, mixedLeak)
	for i, e := range all {
		e.PublishedAt = at.Add(time.Duration(i) * time.Minute)
		st := domain.Story{}.Canonicalize(e)
		st.Teams = stale[e.GUID]
		_, err := repo.Upsert(st)
		require.NoError(t, err)
		keys[e.URL] = st.ID
	}
	return keys
}

func newReclassifyApp(t *testing.T, cfg config.Config, repo domain.Repository) *application.Application {
	t.Helper()
	clf, err := cfg.RelevanceClassifier()
	require.NoError(t, err)
	require.NotNil(t, clf)
	teams, err := cfg.TeamRegistry()
	require.NoError(t, err)
	return application.New(
		application.WithRepository(repo),
		application.WithRegistry(cfg.SourceRegistry()),
		application.WithTeamRegistry(teams),
		application.WithRelevanceClassifier(clf),
		application.WithClusterer(cfg.ClustererSettings()),
		application.WithScorer(domain.NewScorer()),
		application.WithPersonExtractor(cfg.PersonExtractor(teams)),
		application.WithTopicExtractor(cfg.TopicExtractor(teams)),
		application.WithHeadlineCaser(cfg.HeadlineCaser()),
	)
}

func leakURLs() []string {
	out := make([]string, 0, len(reportedLeaks)+1)
	for _, e := range reportedLeaks {
		out = append(out, e.URL)
	}
	return append(out, mixedLeak.URL)
}

const stored = 10 // six reported leaks, three valid stories, one mixed leak
const leaks = 7

func storedURLs(t *testing.T, repo domain.Repository) map[string]domain.Story {
	t.Helper()
	stories, err := repo.List()
	require.NoError(t, err)
	out := map[string]domain.Story{}
	for _, s := range stories {
		out[s.URL] = s
	}
	return out
}

func TestReclassify_EndToEnd(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "hs.db")
	cfg := productionConfig(t, dbPath)
	repo, err := sqlite.NewRepository(dbPath)
	require.NoError(t, err)
	defer func() { _ = repo.Close() }()
	store := sqlite.NewAdmissionStoreFromDB(repo.DB())

	now := time.Date(2026, 12, 2, 15, 0, 0, 0, time.UTC)
	seedPreFixStore(t, repo, now.Add(-3*time.Hour))
	app := newReclassifyApp(t, cfg, repo)

	// Pre-fix store: every leak is stored and visible to the repository,
	// but none was recorded as admitted, so the export eligibility
	// invariant (issue #339) already withholds each one from projection,
	// before any reclassification, while the valid legacy stories stay.
	before := app.RunSnapshotPreview(ctx, now)
	require.Empty(t, before.Errors)
	projected := snapshotURLs(before.Snapshot)
	for _, u := range leakURLs() {
		assert.NotContains(t, projected, u)
	}
	assert.NotEmpty(t, projected, "legitimate legacy stories are not suppressed")
	assert.Equal(t, stored, before.Eligibility.Considered)
	assert.Equal(t, leaks, before.Eligibility.Withheld)
	assert.Equal(t, stored-leaks, before.Eligibility.Reevaluated)
	assert.Equal(t, stored, before.Eligibility.ByHistory[domain.HistoryUnrecorded])

	// Dry run: plans, performs no writes.
	opts := application.ReclassifyOptions{RunID: "run-1", Now: now, CheckURLs: leakURLs()}
	dry, err := app.Reclassify(ctx, store, opts)
	require.NoError(t, err)
	assert.Equal(t, "dry-run", dry.Mode)
	assert.Equal(t, stored, dry.Audited)
	assert.Equal(t, leaks, dry.Counts[domain.ReclassifyQuarantine])
	assert.Equal(t, 1, dry.Counts[domain.ReclassifyRetag], "the stale Falcons background team is rewritten")
	for _, c := range dry.URLChecks {
		assert.Equal(t, application.URLWillBeQuarantined, c.Status, c.URL)
	}
	for _, it := range dry.Items {
		if it.Action == domain.ReclassifyQuarantine {
			assert.NotEqual(t, domain.RelevanceAcceptNFL, it.Decision)
			assert.NotEmpty(t, it.Reasons)
			assert.Contains(t, it.Notes, domain.NoteNoStoredCategories)
		}
	}
	assert.Equal(t, stored, len(storedURLs(t, repo)), "dry run must not hide anything")
	var shrunk []application.ImpactedGroup
	for _, g := range dry.ImpactedGroups {
		if g.Outcome == "shrunk" {
			shrunk = append(shrunk, g)
		}
	}
	require.Len(t, shrunk, 1, "the mixed Falcons cluster loses only its contaminated member")
	assert.Equal(t, 3, shrunk[0].Members)
	assert.Equal(t, 1, shrunk[0].Removed)

	// Apply is bounded: too many changes writes nothing.
	tight := opts
	tight.Apply, tight.MaxChanges = true, 2
	tight.Backup = func(application.ReclassifyBackup) (string, error) { t.Fatal("no backup expected"); return "", nil }
	_, err = app.Reclassify(ctx, store, tight)
	require.ErrorIs(t, err, application.ErrReclassifyTooManyChanges)
	assert.Equal(t, stored, len(storedURLs(t, repo)))

	// Apply: backup first, then bounded batches.
	var backup application.ReclassifyBackup
	applyOpts := opts
	applyOpts.Apply, applyOpts.BatchSize = true, 2
	applyOpts.Backup = func(b application.ReclassifyBackup) (string, error) { backup = b; return "mem://backup", nil }
	batches := 0
	applyOpts.Checkpoint = func(context.Context) error { batches++; return nil }
	rep, err := app.Reclassify(ctx, store, applyOpts)
	require.NoError(t, err)
	require.NotNil(t, rep.Applied)
	assert.Equal(t, leaks, rep.Applied.Quarantined)
	assert.Equal(t, 1, rep.Applied.Retagged)
	assert.Equal(t, rep.Applied.Batches, batches)
	assert.Equal(t, 5, rep.Applied.Batches, "4 quarantine batches of 2 + 1 retag batch")
	assert.Len(t, backup.Rows, leaks+1, "every affected row is backed up before mutation")
	for _, c := range rep.URLChecks {
		assert.Equal(t, application.URLQuarantined, c.Status, c.URL)
	}

	visible := storedURLs(t, repo)
	for _, u := range leakURLs() {
		assert.NotContains(t, visible, u)
	}
	for _, e := range validStories {
		assert.Contains(t, visible, e.URL, "valid NFL stories stay visible")
	}
	assert.Equal(t, []string{"washington-commanders"}, visible[validStories[2].URL].Teams)

	// Public projections: none of the leaks, valid stories kept, the
	// Falcons cluster keeps both legitimate members.
	after := app.RunSnapshotPreview(ctx, now)
	require.Empty(t, after.Errors)
	got := snapshotURLs(after.Snapshot)
	for _, u := range leakURLs() {
		assert.NotContains(t, got, u)
	}
	for _, e := range validStories {
		assert.Contains(t, got, e.URL)
	}
	for _, st := range after.Snapshot.Stories {
		if strings.Contains(strings.ToLower(st.Title), "raheem morris") {
			assert.Len(t, st.Publishers, 2, "both legitimate members of the mixed cluster remain")
		}
		assert.NotContains(t, strings.ToLower(st.Title), "jim mora")
		if strings.Contains(strings.ToLower(st.Title), "commanders hire") {
			assert.NotContains(t, st.Teams, "atlanta-falcons", "a background team never reaches a team page")
		}
	}

	// Idempotent: a repeat apply changes nothing and needs no backup.
	again := opts
	again.Apply = true
	again.Backup = func(application.ReclassifyBackup) (string, error) { t.Fatal("no backup expected"); return "", nil }
	rep2, err := app.Reclassify(ctx, store, again)
	require.NoError(t, err)
	assert.Equal(t, 0, rep2.Applied.Quarantined+rep2.Applied.Retagged)
	assert.Equal(t, leaks, rep2.Counts[domain.ReclassifyAlreadyQuarantined])

	// No resurrection: a replay of the same entries (re-ingest, legacy
	// import) and a re-ingested copy under a new story key stay hidden.
	for i, e := range reportedLeaks {
		e.PublishedAt = now.Add(-3*time.Hour + time.Duration(i)*time.Minute)
		_, err := repo.Upsert(domain.Story{}.Canonicalize(e))
		require.NoError(t, err)
		e.Title += " (updated)"
		e.GUID += "-v2"
		_, err = repo.Upsert(domain.Story{}.Canonicalize(e))
		require.NoError(t, err)
	}
	visible = storedURLs(t, repo)
	for _, u := range leakURLs() {
		assert.NotContains(t, visible, u)
	}

	// Rollback restores the pre-apply visibility and teams.
	rb, err := application.RollbackReclassification(ctx, store, backup, false, 2)
	require.NoError(t, err)
	assert.Equal(t, leaks, rb.Released)
	assert.Equal(t, 1, rb.Restored)
	visible = storedURLs(t, repo)
	assert.Contains(t, visible, reportedLeaks[0].URL)
	assert.ElementsMatch(t, []string{"atlanta-falcons", "washington-commanders"}, visible[validStories[2].URL].Teams)
}

func TestReclassify_SourceScope(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "hs.db")
	cfg := productionConfig(t, dbPath)
	repo, err := sqlite.NewRepository(dbPath)
	require.NoError(t, err)
	defer func() { _ = repo.Close() }()
	now := time.Date(2026, 12, 2, 15, 0, 0, 0, time.UTC)
	seedPreFixStore(t, repo, now.Add(-time.Hour))
	app := newReclassifyApp(t, cfg, repo)

	rep, err := app.Reclassify(ctx, sqlite.NewAdmissionStoreFromDB(repo.DB()),
		application.ReclassifyOptions{RunID: "r", Now: now, Sources: []string{"pft-nbc"}})
	require.NoError(t, err)
	assert.Equal(t, []string{"pft-nbc"}, rep.Scope)
	for _, it := range rep.Items {
		assert.Equal(t, "pft-nbc", it.SourceID)
	}
	assert.Equal(t, 2, rep.Counts[domain.ReclassifyQuarantine])
}

func snapshotURLs(s domain.Snapshot) []string {
	var out []string
	for _, a := range s.Latest {
		out = append(out, a.URL)
	}
	for _, st := range s.Stories {
		for _, p := range st.Publishers {
			out = append(out, p.URL)
		}
	}
	return out
}

// Issue #343: --only retag rewrites stale team links without quarantining
// anything; the quarantines stay planned and reported as deferred.
func TestReclassify_OnlyRetag(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "hs.db")
	cfg := productionConfig(t, dbPath)
	repo, err := sqlite.NewRepository(dbPath)
	require.NoError(t, err)
	defer func() { _ = repo.Close() }()
	now := time.Date(2026, 12, 2, 15, 0, 0, 0, time.UTC)
	seedPreFixStore(t, repo, now.Add(-time.Hour))
	app := newReclassifyApp(t, cfg, repo)
	store := sqlite.NewAdmissionStoreFromDB(repo.DB())

	var backups []application.ReclassifyBackup
	opts := application.ReclassifyOptions{Apply: true, RunID: "retag-only", Now: now, Only: domain.ReclassifyRetag,
		Backup: func(b application.ReclassifyBackup) (string, error) { backups = append(backups, b); return "mem", nil }}
	rep, err := app.Reclassify(ctx, store, opts)
	require.NoError(t, err)
	require.NotNil(t, rep.Applied)
	assert.Zero(t, rep.Applied.Quarantined, "--only retag must not quarantine")
	assert.Positive(t, rep.Applied.Retagged)
	assert.Equal(t, rep.Counts[domain.ReclassifyQuarantine], rep.Deferred[domain.ReclassifyQuarantine])
	assert.Positive(t, rep.Deferred[domain.ReclassifyQuarantine])
	require.Len(t, backups, 1)
	assert.Empty(t, backups[0].Quarantine)

	// Nothing is quarantined: every stored story is still listed.
	assert.Len(t, storedURLs(t, repo), stored)

	// Idempotent; a later quarantine-only run still finds the quarantines.
	again, err := app.Reclassify(ctx, store, opts)
	require.NoError(t, err)
	assert.Zero(t, again.Counts[domain.ReclassifyRetag])
	assert.Len(t, backups, 1)
	q, err := app.Reclassify(ctx, store, application.ReclassifyOptions{RunID: "q", Now: now, Only: domain.ReclassifyQuarantine})
	require.NoError(t, err)
	assert.Equal(t, rep.Counts[domain.ReclassifyQuarantine], q.Counts[domain.ReclassifyQuarantine])

	_, err = app.Reclassify(ctx, store, application.ReclassifyOptions{RunID: "bad", Now: now, Only: "keep"})
	assert.Error(t, err)
}
