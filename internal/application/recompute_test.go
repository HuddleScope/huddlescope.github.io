package application_test

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/HuddleScope/huddlescope.github.io/internal/adapters/storage/sqlite"
	"github.com/HuddleScope/huddlescope.github.io/internal/application"
	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
)

// shoughURL is the reported CBS Sports story (issues #340, #342, #343).
const shoughURL = "https://www.cbssports.com/nfl/news/breaking-saints-qb-tyler-shough-out-indefinitely-due-to-ac-joint-injury/"

// recomputeFixture is stored as the pre-EVID pipeline stored it: the Shough
// injury with the Bengals (the opponent he was hurt against) and the Packers
// (the next one) as teams, next to unrelated NFL stories that must stay
// intact. Bounded synthetic metadata; no article text.
var recomputeFixture = []struct {
	entry domain.FeedEntry
	teams []string
}{
	{domain.FeedEntry{Source: "cbs-nfl", GUID: "shough", URL: shoughURL,
		Title:   "BREAKING: Saints QB Tyler Shough out indefinitely due to AC joint injury",
		Summary: "Shough reportedly suffered the AC joint injury in Sunday's loss to the Cincinnati Bengals. Spencer Rattler will start against the Green Bay Packers next week."},
		[]string{"cincinnati-bengals", "green-bay-packers", "new-orleans-saints"}},
	{domain.FeedEntry{Source: "cbs-nfl", GUID: "recap", URL: "https://www.cbssports.com/nfl/news/saints-beat-bengals-rattler/",
		Title:   "Saints beat Bengals 24-17 behind Spencer Rattler",
		Summary: "Rattler threw two touchdowns as New Orleans held off Cincinnati."},
		[]string{"cincinnati-bengals", "new-orleans-saints"}},
	{domain.FeedEntry{Source: "pfn", GUID: "falcons-morris", URL: "https://www.profootballnetwork.com/nfl/falcons-fire-raheem-morris/",
		Title:   "Falcons fire head coach Raheem Morris after 4-13 NFL season",
		Summary: "Atlanta moves on from its head coach."},
		[]string{"atlanta-falcons"}},
}

// TestRecompute_ShoughEndToEnd is the EVID-04 acceptance check (issue
// #343): a dry run writes nothing, the apply replaces the stale team links,
// a repeated apply is idempotent, unrelated NFL stories stay intact, and the
// republished homepage, story pages and team listings agree on a
// claim-supported evidence label and the Saints as the only team.
func TestRecompute_ShoughEndToEnd(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "hs.db")
	t.Setenv("HSC_EVIDENCE_FILE", repoConf(t, "evidence.yaml"))
	cfg := productionConfig(t, dbPath)
	repo, err := sqlite.NewRepository(dbPath)
	require.NoError(t, err)
	defer func() { _ = repo.Close() }()

	now := time.Date(2026, 12, 3, 15, 0, 0, 0, time.UTC)
	for i, f := range recomputeFixture {
		e := f.entry
		e.PublishedAt = now.Add(-time.Duration(i+1) * time.Hour)
		st := domain.Story{}.Canonicalize(e)
		st.Teams = f.teams
		_, err := repo.Upsert(st)
		require.NoError(t, err)
	}
	before := storedURLs(t, repo)

	evidence, err := cfg.EvidenceClassifier()
	require.NoError(t, err)
	require.NotNil(t, evidence, "the committed evidence ruleset must load")
	teams, err := cfg.TeamRegistry()
	require.NoError(t, err)
	clf, err := cfg.RelevanceClassifier()
	require.NoError(t, err)
	app := application.New(
		application.WithRepository(repo),
		application.WithRegistry(cfg.SourceRegistry()),
		application.WithTeamRegistry(teams),
		application.WithRelevanceClassifier(clf),
		application.WithClusterer(cfg.ClustererSettings()),
		application.WithScorer(domain.NewScorer().WithEvidence(evidence).WithOutlets(domain.NewOutletResolver(cfg.ToDomain()))),
		application.WithHeadlineCaser(cfg.HeadlineCaser()),
	)
	store := sqlite.NewAdmissionStoreFromDB(repo.DB())

	// 1. Dry run: the plan names the stale links and their roles, and
	// nothing is written.
	dry, err := app.Reclassify(ctx, store, application.ReclassifyOptions{RunID: "dry", Now: now, Since: 24 * time.Hour})
	require.NoError(t, err)
	assert.Equal(t, 3, dry.Audited)
	assert.Equal(t, 1, dry.Counts[domain.ReclassifyRetag], "only the Shough story is retagged: %+v", dry.Items)
	assert.Equal(t, 2, dry.Counts[domain.ReclassifyKeep])
	require.Len(t, dry.Items, 1)
	it := dry.Items[0]
	assert.Equal(t, shoughURL, it.URL)
	assert.Equal(t, []string{"new-orleans-saints"}, it.TeamsAfter)
	roles := map[string]domain.TeamRoleChange{}
	for _, r := range it.TeamRoles {
		roles[r.Slug] = r
	}
	require.Len(t, roles, 2)
	for _, slug := range []string{"cincinnati-bengals", "green-bay-packers"} {
		assert.Equal(t, domain.TeamChangeRemoved, roles[slug].Change)
		assert.Equal(t, "contextual_opponent", roles[slug].Reason, slug)
		assert.Equal(t, domain.TeamRoleOpponent, roles[slug].Role, slug)
	}
	assert.Equal(t, before, storedURLs(t, repo), "a dry run must not write")

	// A lookback that excludes every story audits nothing.
	none, err := app.Reclassify(ctx, store, application.ReclassifyOptions{RunID: "old", Now: now.Add(72 * time.Hour), Since: time.Hour})
	require.NoError(t, err)
	assert.Zero(t, none.Audited)

	// 2. Apply, then 3. apply again: the second run has nothing to do.
	var backups []application.ReclassifyBackup
	applyOpts := application.ReclassifyOptions{Apply: true, RunID: "apply", Now: now,
		Backup: func(b application.ReclassifyBackup) (string, error) { backups = append(backups, b); return "mem", nil }}
	applied, err := app.Reclassify(ctx, store, applyOpts)
	require.NoError(t, err)
	require.NotNil(t, applied.Applied)
	assert.Equal(t, 1, applied.Applied.Retagged)
	require.Len(t, backups, 1, "the backup is written before any mutation")
	after := storedURLs(t, repo)
	assert.Equal(t, []string{"new-orleans-saints"}, after[shoughURL].Teams)
	for url, s := range before {
		if url == shoughURL {
			continue
		}
		assert.Equal(t, s.Teams, after[url].Teams, "unrelated story %s changed", url)
		assert.Equal(t, s.Title, after[url].Title)
	}
	applyOpts.RunID = "apply-again"
	again, err := app.Reclassify(ctx, store, applyOpts)
	require.NoError(t, err)
	assert.Zero(t, again.Counts[domain.ReclassifyRetag])
	assert.Zero(t, again.Applied.Retagged)
	assert.Len(t, backups, 1, "an idempotent re-run writes no new backup")
	assert.Equal(t, after, storedURLs(t, repo))

	// 4. Republish: homepage, story pages and team listings agree.
	snap := app.RunSnapshotPreview(ctx, now)
	require.Empty(t, snap.Errors)
	var shough *domain.SnapshotStory
	for i := range snap.Snapshot.Stories {
		for _, p := range snap.Snapshot.Stories[i].Publishers {
			if p.URL == shoughURL {
				shough = &snap.Snapshot.Stories[i]
			}
		}
	}
	require.NotNil(t, shough, "the Shough story must stay published")
	assert.Equal(t, []string{"new-orleans-saints"}, shough.Teams)
	assert.Equal(t, domain.EvidenceReported, shough.EvidenceLevel, "attributed reporting is not a rumor: %v", shough.EvidenceReasons)
	assert.Equal(t, "reported", shough.EvidenceLevelCSS)
	assert.Len(t, snap.Snapshot.Stories, 3, "unrelated NFL stories stay published")

	pub := &pagesRecorder{}
	res := app.RunStoryPages(ctx, now, pub)
	require.Empty(t, res.Errors)
	found := false
	for _, p := range pub.pages {
		for _, a := range p.Articles {
			if a.URL != shoughURL {
				continue
			}
			found = true
			assert.Equal(t, shough.Teams, p.Teams, "story page teams (team listings) agree with the homepage")
			require.NotNil(t, p.Evidence)
			assert.Equal(t, shough.EvidenceLevel, p.Evidence.State, "story page evidence agrees with the homepage")
		}
	}
	assert.True(t, found, "the Shough story page must be published")
}

type pagesRecorder struct{ pages []domain.StoryDetailPage }

func (p *pagesRecorder) Publish(_ context.Context, page domain.StoryDetailPage) error {
	p.pages = append(p.pages, page)
	return nil
}
