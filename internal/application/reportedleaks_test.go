package application_test

import (
	"context"
	"path/filepath"
	"sort"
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

// Issue #338 (GATE-05): the six December 2, 2026 leaks through the whole
// application path fetch -> classify -> persist -> cluster -> score ->
// snapshot, with the committed production configuration (sources, teams,
// ruleset) and the real source IDs pfn and pft-nbc. Metadata is synthetic and
// bounded; the leaks carry high editorial-score wording ("Breaking",
// "blockbuster", "fired"), NFL feed categories and NFL-looking URLs to give
// them every chance to rank.

// staticFetcher serves a fixed feed.
type staticFetcher struct{ entries []domain.FeedEntry }

func (f *staticFetcher) Fetch(context.Context, string) ([]domain.FeedEntry, error) {
	return f.entries, nil
}
func (f *staticFetcher) LastHTTPStatus() int { return 200 }
func (f *staticFetcher) LastFetchDiagnostics() domain.FetchDiagnostics {
	return domain.FetchDiagnostics{}
}

func gate05Leaks(at time.Time) []domain.FeedEntry {
	return []domain.FeedEntry{
		{Source: "pfn", GUID: "leak-doncic", PublishedAt: at,
			Title:      "Breaking: Luka Doncic sparks fan debate with stance on Lakers future",
			Summary:    "Fans react to the blockbuster comments.",
			URL:        "https://www.profootballnetwork.com/nba/luka-doncic-lakers-future-fans-react/",
			Categories: []string{"NFL", "News"}},
		{Source: "pfn", GUID: "leak-lebron", PublishedAt: at,
			Title: "Fans react to LeBron James revisiting the 2011 Finals",
			URL:   "https://www.profootballnetwork.com/nba/lebron-james-2011-finals-fans-react/"},
		{Source: "pfn", GUID: "leak-whitlock", PublishedAt: at,
			Title: "Jason Whitlock takes aim at Stephanie White over Kelsey Mitchell and the Liberty",
			URL:   "https://www.profootballnetwork.com/wnba/whitlock-stephanie-white-kelsey-mitchell-liberty/"},
		{Source: "pfn", GUID: "leak-chalamet", PublishedAt: at,
			Title: "Timothee Chalamet starstruck meeting LeBron James on a podcast",
			URL:   "https://www.profootballnetwork.com/nba/chalamet-starstruck-lebron-james-podcast/"},
		{Source: "pft-nbc", GUID: "leak-lockout", PublishedAt: at,
			Title:   "Breaking: Long-expected MLB lockout is coming tonight",
			Summary: "The NFL has not had a work stoppage since 2011.",
			URL:     "https://www.nbcsports.com/nfl/profootballtalk/rumor-mill/news/long-expected-mlb-lockout-is-coming-tonight"},
		{Source: "pft-nbc", GUID: "leak-mora", PublishedAt: at,
			Title:      "Colorado State fires Jim Mora for cause",
			Summary:    "Mora, a former Atlanta Falcons and Seattle Seahawks head coach, was in his second season.",
			URL:        "https://www.nbcsports.com/nfl/profootballtalk/rumor-mill/news/colorado-state-fires-jim-mora-for-cause",
			Categories: []string{"NFL"}},
	}
}

// gate05Controls are genuine NFL stories from both publishers: Falcons
// coverage (the team the Mora leak was attributed to), an NFL draft story
// with NCAA background, and transactions.
func gate05Controls(at time.Time) []domain.FeedEntry {
	return []domain.FeedEntry{
		{Source: "pfn", GUID: "ok-falcons", PublishedAt: at,
			Title: "Atlanta Falcons fire head coach Raheem Morris after a 4-13 season",
			URL:   "https://www.profootballnetwork.com/falcons-fire-raheem-morris/"},
		{Source: "pft-nbc", GUID: "ok-falcons-pft", PublishedAt: at.Add(time.Minute),
			Title:   "Falcons fire Raheem Morris after 4-13 NFL season",
			Summary: "Atlanta moves on from its head coach.",
			URL:     "https://www.nbcsports.com/nfl/profootballtalk/rumor-mill/news/falcons-fire-raheem-morris"},
		{Source: "pfn", GUID: "ok-draft", PublishedAt: at,
			Title: "Ohio State edge rusher tops the 2027 NFL Draft big board",
			URL:   "https://www.profootballnetwork.com/nfl-draft-big-board-ohio-state-edge/"},
		{Source: "pft-nbc", GUID: "ok-chiefs", PublishedAt: at,
			Title: "Chiefs sign OT Fred Johnson to 53-man roster",
			URL:   "https://www.nbcsports.com/nfl/profootballtalk/rumor-mill/news/chiefs-sign-ot-fred-johnson-to-53-man-roster"},
	}
}

// gate05Sources returns pfn and pft-nbc exactly as conf/sources.yaml
// declares them, enabled (pft-nbc is disabled in production until its shadow
// review).
func gate05Sources(t *testing.T, cfg config.Config) []domain.FeedSource {
	t.Helper()
	reg := cfg.SourceRegistry()
	var out []domain.FeedSource
	for _, id := range []string{"pfn", "pft-nbc"} {
		src, ok := reg.Get(id)
		require.True(t, ok, "%s missing from conf/sources.yaml", id)
		s := *src
		require.Equal(t, "national", s.Category, "%s: production category", id)
		require.False(t, s.RequiresNFLFilter, "%s: production verification is confirmed_xml", id)
		require.Equal(t, domain.AdmissionStrict, s.EffectiveAdmission(), "%s: corrected policy", id)
		s.Enabled = true
		out = append(out, s)
	}
	return out
}

type gate05Run struct {
	repo  *sqlite.Repository
	app   *application.Application
	cfg   config.Config
	feeds map[string]*staticFetcher
}

func newGate05Run(t *testing.T, entries []domain.FeedEntry) gate05Run {
	t.Helper()
	dbPath := filepath.Join(t.TempDir(), "hs.db")
	cfg := productionConfig(t, dbPath)
	repo, err := sqlite.NewRepository(dbPath)
	require.NoError(t, err)
	t.Cleanup(func() { _ = repo.Close() })

	feeds := map[string]*staticFetcher{"pfn": {}, "pft-nbc": {}}
	for _, e := range entries {
		feeds[e.Source].entries = append(feeds[e.Source].entries, e)
	}
	fm := map[string]domain.FeedFetcher{}
	for id, f := range feeds {
		fm[id] = f
	}
	registry, err := domain.NewFeedRegistry(gate05Sources(t, cfg)...)
	require.NoError(t, err)
	clf, err := cfg.RelevanceClassifier()
	require.NoError(t, err)
	teams, err := cfg.TeamRegistry()
	require.NoError(t, err)
	app := application.New(
		application.WithRepository(repo),
		application.WithRegistry(registry),
		application.WithFetcherMap(fm),
		application.WithLookback(72*time.Hour),
		application.WithTeamRegistry(teams),
		application.WithRelevanceClassifier(clf),
		application.WithClusterer(cfg.ClustererSettings()),
		application.WithScorer(domain.NewScorer()),
		application.WithPersonExtractor(cfg.PersonExtractor(teams)),
		application.WithTopicExtractor(cfg.TopicExtractor(teams)),
		application.WithHeadlineCaser(cfg.HeadlineCaser()),
	)
	return gate05Run{repo: repo, app: app, cfg: cfg, feeds: feeds}
}

// projectedURLs returns every article URL a public view exposes: stored
// stories, ranked homepage stories, the latest list and story publishers.
func projectedURLs(t *testing.T, repo domain.Repository, rec domain.RunRecord, snap domain.Snapshot) map[string][]string {
	t.Helper()
	views := map[string][]string{}
	stories, err := repo.List()
	require.NoError(t, err)
	for _, s := range stories {
		views["stored"] = append(views["stored"], s.URL, s.CanonicalURL)
	}
	if rec.Homepage != nil {
		for _, s := range rec.Homepage.RankedStories {
			views["ranked"] = append(views["ranked"], s.URL, s.CanonicalURL)
		}
	}
	for _, a := range snap.Latest {
		views["latest"] = append(views["latest"], a.URL)
	}
	for _, st := range snap.Stories {
		for _, p := range st.Publishers {
			views["story:"+strings.Join(st.Teams, ",")] = append(views["story:"+strings.Join(st.Teams, ",")], p.URL)
		}
	}
	return views
}

func TestPipeline_ReportedLeaksNeverProjected(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 2, 15, 0, 0, 0, time.UTC)
	at := now.Add(-2 * time.Hour)
	leaks, controls := gate05Leaks(at), gate05Controls(at)
	run := newGate05Run(t, append(append([]domain.FeedEntry{}, leaks...), controls...))
	controlURLs := make([]string, 0, len(controls))
	for _, c := range controls {
		controlURLs = append(controlURLs, c.URL)
	}

	var firstSnap domain.Snapshot
	for i := 0; i < 2; i++ { // the repeat run must not change anything
		rec := run.app.RunPipeline(ctx, now)
		require.NotEqual(t, domain.RunStatusFailed, rec.Status, "run %d: %v", i, rec.Errors)
		snap := run.app.RunSnapshotPreview(ctx, now)
		require.Empty(t, snap.Errors)

		counts := map[string]*domain.RelevanceCounts{}
		for _, s := range rec.Sources {
			counts[s.SourceID] = s.Relevance
		}
		require.NotNil(t, counts["pfn"])
		require.NotNil(t, counts["pft-nbc"])
		assert.Equal(t, domain.RelevanceCounts{RulesetVersion: run.cfg.Relevance.Version, Policy: "strict", Classified: 6, Accepted: 2, Rejected: 4},
			*counts["pfn"], "run %d pfn gate counts", i)
		assert.Equal(t, "strict", counts["pft-nbc"].Policy)
		assert.Equal(t, 4, counts["pft-nbc"].Classified)
		assert.Equal(t, 2, counts["pft-nbc"].Accepted, "run %d: the MLB lockout and the Mora firing are withheld", i)

		views := projectedURLs(t, run.repo, rec, snap.Snapshot)
		for view, urls := range views {
			for _, l := range leaks {
				assert.NotContains(t, urls, l.URL, "run %d: %s leaked into %s", i, l.GUID, view)
			}
		}
		for _, c := range controls {
			assert.Contains(t, views["latest"], c.URL, "run %d: positive control %s missing from latest", i, c.GUID)
		}

		// Clusters and scores come from stored, admitted stories only; no
		// projected story mentions a leak's subject.
		for _, st := range snap.Snapshot.Stories {
			lower := strings.ToLower(st.Title + " " + st.Summary)
			for _, w := range []string{"doncic", "lebron", "whitlock", "chalamet", "lockout", "jim mora"} {
				assert.NotContains(t, lower, w, "run %d: story %q carries leak subject %q", i, st.Title, w)
			}
			// Every scored, clustered story is made of admitted controls only.
			for _, p := range st.Publishers {
				assert.Contains(t, controlURLs, p.URL, "run %d: story %q (score %.2f) has a non-admitted member", i, st.Title, st.Score)
			}
		}

		// Team views: the Falcons page lists the Morris firing from both
		// publishers, never the Colorado State story.
		var falcons []string
		for _, st := range snap.Snapshot.Stories {
			for _, team := range st.Teams {
				if team == "atlanta-falcons" {
					for _, p := range st.Publishers {
						falcons = append(falcons, p.URL)
					}
				}
			}
		}
		assert.Contains(t, falcons, controls[0].URL)
		assert.Contains(t, falcons, controls[1].URL)
		assert.NotContains(t, falcons, leaks[5].URL)

		if i == 0 {
			firstSnap = snap.Snapshot
			continue
		}
		assert.Equal(t, 0, sumCreated(rec), "a repeat run creates nothing")
		assert.Equal(t, storyIDs(firstSnap), storyIDs(snap.Snapshot), "a repeat run projects the same stories")
	}

	// Input order: the same entries fed in reverse produce the same stored
	// set and the same projected stories.
	reversed := append(append([]domain.FeedEntry{}, leaks...), controls...)
	for l, r := 0, len(reversed)-1; l < r; l, r = l+1, r-1 {
		reversed[l], reversed[r] = reversed[r], reversed[l]
	}
	other := newGate05Run(t, reversed)
	rec := other.app.RunPipeline(ctx, now)
	require.NotEqual(t, domain.RunStatusFailed, rec.Status)
	snap := other.app.RunSnapshotPreview(ctx, now)
	require.Empty(t, snap.Errors)
	assert.Equal(t, storyIDs(firstSnap), storyIDs(snap.Snapshot), "input order changed the projected stories")
	assert.ElementsMatch(t, storedKeys(t, run.repo), storedKeys(t, other.repo), "input order changed the stored set")
}

// TestPipeline_ReportedLeaksWithoutClassifierFailClosed: with the gate
// unavailable (no ruleset) nothing of the two sources is stored, not even
// their genuine NFL news.
func TestPipeline_ReportedLeaksWithoutClassifierFailClosed(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 2, 15, 0, 0, 0, time.UTC)
	at := now.Add(-2 * time.Hour)

	run := newGate05Run(t, append(gate05Leaks(at), gate05Controls(at)...))
	registry, err := domain.NewFeedRegistry(gate05Sources(t, run.cfg)...)
	require.NoError(t, err)
	noGate := application.New(
		application.WithRepository(run.repo),
		application.WithRegistry(registry),
		application.WithFetcherMap(map[string]domain.FeedFetcher{"pfn": run.feeds["pfn"], "pft-nbc": run.feeds["pft-nbc"]}),
		application.WithLookback(72*time.Hour),
		application.WithClusterer(run.cfg.ClustererSettings()),
		application.WithScorer(domain.NewScorer()),
		application.WithRelevanceClassifier(nil),
	)
	rec := noGate.RunPipeline(ctx, now)
	n, err := run.repo.Count()
	require.NoError(t, err)
	assert.Zero(t, n, "a missing classifier must store nothing")
	assert.Equal(t, domain.RunStatusPartial, rec.Status)
	assert.NotEmpty(t, rec.Errors)
}

func sumCreated(rec domain.RunRecord) int {
	n := 0
	for _, s := range rec.Sources {
		n += s.StoriesCreated
	}
	return n
}

func storyIDs(s domain.Snapshot) []string {
	out := make([]string, 0, len(s.Stories))
	for _, st := range s.Stories {
		out = append(out, st.ID)
	}
	sort.Strings(out)
	return out
}

func storedKeys(t *testing.T, repo domain.Repository) []string {
	t.Helper()
	stories, err := repo.List()
	require.NoError(t, err)
	out := make([]string, 0, len(stories))
	for _, s := range stories {
		out = append(out, s.ID+"|"+s.URL)
	}
	return out
}
