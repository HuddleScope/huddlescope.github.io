package application_test

import (
	"context"
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"

	"github.com/HuddleScope/huddlescope.github.io/internal/adapters/storage"
	"github.com/HuddleScope/huddlescope.github.io/internal/application"
	"github.com/HuddleScope/huddlescope.github.io/internal/config"
	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
)

// Issue #344 (EVID-05): evidence and team-role golden regressions from the
// Tyler Shough incident. Each case of
// internal/domain/testdata/evidence_golden/*.yaml runs offline through
// fetch fixture -> admission -> persistence -> grouping -> evidence and team
// resolution -> scoring -> snapshot -> story pages with the committed
// production configuration, and must produce exactly the reviewed stories:
// members, evidence state, reason codes, claims, report and origin counts,
// teams on the homepage, story page and team listings, and the score effect
// of the evidence state.

type goldenCorpus struct {
	Now     time.Time      `yaml:"now"`
	Sources []goldenSource `yaml:"sources"`
	Cases   []goldenCase   `yaml:"cases"`
}

type goldenSource struct {
	ID          string `yaml:"id"`
	Name        string `yaml:"name"`
	Publication string `yaml:"publication"`
}

type goldenCase struct {
	Name     string          `yaml:"name"`
	Covers   []string        `yaml:"covers"`
	Articles []goldenArticle `yaml:"articles"`
	Stories  []goldenStory   `yaml:"stories"`
	Withheld []string        `yaml:"withheld"`
}

type goldenArticle struct {
	ID          string    `yaml:"id"`
	Provenance  string    `yaml:"provenance"`
	Source      string    `yaml:"source"`
	PublishedAt time.Time `yaml:"published_at"`
	URL         string    `yaml:"url"`
	Title       string    `yaml:"title"`
	Summary     string    `yaml:"summary"`
	Author      string    `yaml:"author"`
	Categories  []string  `yaml:"categories"`
}

type goldenStory struct {
	Members  []string          `yaml:"members"`
	Evidence string            `yaml:"evidence"`
	Reasons  []string          `yaml:"reasons"`
	Claims   map[string]string `yaml:"claims"`
	Reports  int               `yaml:"reports"`
	Origins  int               `yaml:"origins"`
	Teams    []string          `yaml:"teams"`
	Demoted  bool              `yaml:"demoted"`
	// Limitation documents a reviewed outcome that is not the ideal one
	// (docs/evidence-golden.md). The test pins it so a fix is noticed.
	Limitation string `yaml:"limitation"`
}

// goldenCoverage is every scenario the issue requires a golden case for.
var goldenCoverage = []string{
	"one_reporter_many_outlets", "independent_reporters", "official_statement",
	"mixed_duration", "genuine_rumor", "negation", "substring_collision",
	"contextual_opponent", "historical_team", "multi_team_game", "trade",
	"unrelated_not_grouped", "syndication",
}

func loadGoldenCorpus(t *testing.T) goldenCorpus {
	t.Helper()
	dir := filepath.Join("..", "domain", "testdata", "evidence_golden")
	files, err := filepath.Glob(filepath.Join(dir, "*.yaml"))
	require.NoError(t, err)
	require.NotEmpty(t, files)
	var out goldenCorpus
	for _, f := range files {
		b, err := os.ReadFile(f) //nolint:gosec // committed test data
		require.NoError(t, err)
		var c goldenCorpus
		dec := yaml.NewDecoder(strings.NewReader(string(b)))
		dec.KnownFields(true)
		require.NoError(t, dec.Decode(&c), f)
		if !c.Now.IsZero() {
			require.True(t, out.Now.IsZero() || out.Now.Equal(c.Now), "%s: one corpus clock", f)
			out.Now = c.Now
		}
		out.Sources = append(out.Sources, c.Sources...)
		out.Cases = append(out.Cases, c.Cases...)
	}
	require.False(t, out.Now.IsZero(), "corpus clock")
	return out
}

// TestEvidenceGolden_CorpusIsWellFormed: every required scenario has a case,
// ids are unique, every article is expected somewhere, and every article
// says where its metadata comes from.
func TestEvidenceGolden_CorpusIsWellFormed(t *testing.T) {
	corpus := loadGoldenCorpus(t)
	covered := map[string]bool{}
	names := map[string]bool{}
	for _, c := range corpus.Cases {
		require.False(t, names[c.Name], "duplicate case %s", c.Name)
		names[c.Name] = true
		for _, cv := range c.Covers {
			covered[cv] = true
		}
		ids := map[string]bool{}
		urls := map[string]bool{}
		for _, a := range c.Articles {
			require.False(t, ids[a.ID], "%s: duplicate id %s", c.Name, a.ID)
			ids[a.ID] = true
			require.False(t, urls[a.URL], "%s: duplicate url %s", c.Name, a.URL)
			urls[a.URL] = true
			assert.Contains(t, []string{"recovered", "synthetic"}, a.Provenance, "%s/%s", c.Name, a.ID)
			assert.LessOrEqual(t, len(a.Summary), 300, "%s/%s: summaries are bounded paraphrases", c.Name, a.ID)
		}
		expected := map[string]int{}
		for _, s := range c.Stories {
			for _, m := range s.Members {
				expected[m]++
			}
		}
		for _, w := range c.Withheld {
			expected[w]++
		}
		for id := range ids {
			assert.Equal(t, 1, expected[id], "%s: article %s must be expected exactly once", c.Name, id)
		}
		for id := range expected {
			assert.True(t, ids[id], "%s: unknown article %s", c.Name, id)
		}
	}
	for _, cv := range goldenCoverage {
		assert.True(t, covered[cv], "no golden case covers %s", cv)
	}
}

// goldenEnv is one case's application over its own empty store.
type goldenEnv struct {
	app     *application.Application
	neutral *application.Application // same, with every evidence multiplier 1
	repo    domain.Repository
	feeds   map[string]*staticFetcher
}

func goldenSources(t *testing.T, cfg config.Config, corpus goldenCorpus, c goldenCase) []domain.FeedSource {
	t.Helper()
	extra := map[string]goldenSource{}
	for _, s := range corpus.Sources {
		extra[s.ID] = s
	}
	reg := cfg.SourceRegistry()
	seen := map[string]bool{}
	var out []domain.FeedSource
	for _, a := range c.Articles {
		if seen[a.Source] {
			continue
		}
		seen[a.Source] = true
		if src, ok := reg.Get(a.Source); ok {
			s := *src
			s.Enabled = true // nfl-com and pft-nbc are disabled in production
			out = append(out, s)
			continue
		}
		e, ok := extra[a.Source]
		require.True(t, ok, "%s: source %s is neither configured nor declared", c.Name, a.Source)
		out = append(out, domain.FeedSource{ID: e.ID, Name: e.Name, Publication: e.Publication,
			URL: "https://fixture.invalid/" + e.ID, Enabled: true, Category: "national", Admission: domain.AdmissionStrict})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

func goldenEntries(c goldenCase, order []int) []domain.FeedEntry {
	out := make([]domain.FeedEntry, 0, len(c.Articles))
	for _, i := range order {
		a := c.Articles[i]
		out = append(out, domain.FeedEntry{Source: a.Source, GUID: a.ID, PublishedAt: a.PublishedAt, URL: a.URL,
			Title: a.Title, Summary: a.Summary, Author: a.Author, Categories: a.Categories})
	}
	return out
}

func identity(n int) []int {
	out := make([]int, n)
	for i := range out {
		out[i] = i
	}
	return out
}

func newGoldenEnv(t *testing.T, corpus goldenCorpus, c goldenCase, entries []domain.FeedEntry, repo domain.Repository) goldenEnv {
	t.Helper()
	t.Setenv("HSC_EVIDENCE_FILE", repoConf(t, "evidence.yaml"))
	cfg := productionConfig(t, filepath.Join(t.TempDir(), "unused.db"))
	if repo == nil {
		repo = storage.NewMemoryRepository()
	}
	require.Equal(t, 24*time.Hour, cfg.LookbackWindow, "production ingest lookback (HSC_LOOKBACK)")
	sources := goldenSources(t, cfg, corpus, c)
	feeds := map[string]*staticFetcher{}
	fm := map[string]domain.FeedFetcher{}
	for _, s := range sources {
		feeds[s.ID] = &staticFetcher{}
		fm[s.ID] = feeds[s.ID]
	}
	for _, e := range entries {
		feeds[e.Source].entries = append(feeds[e.Source].entries, e)
	}
	registry, err := domain.NewFeedRegistry(sources...)
	require.NoError(t, err)
	clf, err := cfg.RelevanceClassifier()
	require.NoError(t, err)
	teams, err := cfg.TeamRegistry()
	require.NoError(t, err)
	evidence, err := cfg.EvidenceClassifier()
	require.NoError(t, err)
	require.NotNil(t, evidence)
	// Outlets come from the configured sources plus the declared ones, as
	// production resolves them from conf/sources/ (issue #400).
	outlets := domain.NewOutletResolver(append(cfg.ToDomain(), sources...))
	build := func(policy domain.ScorePolicy) *application.Application {
		return application.New(
			application.WithRepository(repo),
			application.WithRegistry(registry),
			application.WithFetcherMap(fm),
			application.WithLookback(cfg.LookbackWindow),
			application.WithTeamRegistry(teams),
			application.WithRelevanceClassifier(clf),
			application.WithClusterer(cfg.ClustererSettings()),
			application.WithScorer(domain.NewScorer().WithPolicy(policy).WithEvidence(evidence).WithOutlets(outlets)),
			application.WithPersonExtractor(cfg.PersonExtractor(teams)),
			application.WithTopicExtractor(cfg.TopicExtractor(teams)),
			application.WithHeadlineCaser(cfg.HeadlineCaser()),
		)
	}
	neutral := domain.DefaultScorePolicy()
	neutral.EvidenceMultiplierConfirmed = 1
	neutral.EvidenceMultiplierUnverified = 1
	neutral.EvidenceMultiplierUnknown = 1
	neutral.EvidenceMultiplierReported = 1
	neutral.EvidenceMultiplierCorroborated = 1
	return goldenEnv{app: build(domain.DefaultScorePolicy()), neutral: build(neutral), repo: repo, feeds: feeds}
}

// goldenOutcome is what one export publishes for a case, keyed by the
// sorted member ids of each story.
type goldenOutcome struct {
	stories map[string]goldenObserved
	stored  []string // article ids admitted and stored
}

type goldenObserved struct {
	goldenStory
	pageTeams    []string
	pageEvidence string
	score        float64
	neutral      float64
}

func (o goldenObserved) String() string {
	claims := make([]string, 0, len(o.Claims))
	for k, v := range o.Claims {
		claims = append(claims, k+"="+v)
	}
	sort.Strings(claims)
	return fmt.Sprintf("evidence=%s reasons=%v claims=%v reports=%d origins=%d teams=%v score=%.4f neutral=%.4f",
		o.Evidence, o.Reasons, claims, o.Reports, o.Origins, o.Teams, o.score, o.neutral)
}

func memberKey(ids []string) string {
	s := append([]string{}, ids...)
	sort.Strings(s)
	return strings.Join(s, ",")
}

func exportGolden(t *testing.T, env goldenEnv, c goldenCase, now time.Time) goldenOutcome {
	t.Helper()
	ctx := context.Background()
	byURL := map[string]string{}
	for _, a := range c.Articles {
		byURL[a.URL] = a.ID
	}
	snap := env.app.RunSnapshotPreview(ctx, now)
	require.Empty(t, snap.Errors, "%s: snapshot", c.Name)
	require.NoError(t, snap.Snapshot.Validate())
	neutral := env.neutral.RunSnapshotPreview(ctx, now)
	require.Empty(t, neutral.Errors)
	neutralScore := map[string]float64{}
	for _, st := range neutral.Snapshot.Stories {
		neutralScore[st.ID] = st.Score
	}
	pub := &pagesRecorder{}
	res := env.app.RunStoryPages(ctx, now, pub)
	require.Empty(t, res.Errors, "%s: story pages", c.Name)
	pages := map[string]domain.StoryDetailPage{}
	for _, p := range pub.pages {
		pages[p.StoryID] = p
	}
	require.Len(t, pages, len(snap.Snapshot.Stories), "%s: one story page per homepage story", c.Name)

	out := goldenOutcome{stories: map[string]goldenObserved{}}
	for _, st := range snap.Snapshot.Stories {
		// Members come from the story page, which lists every article; the
		// homepage card lists one article per publisher, all of them
		// members.
		page, ok := pages[st.ID]
		require.True(t, ok, "%s: story %s has no story page", c.Name, st.ID)
		var ids []string
		for _, a := range page.Articles {
			id, ok := byURL[a.URL]
			require.True(t, ok, "%s: published URL %s is not a fixture", c.Name, a.URL)
			ids = append(ids, id)
		}
		key := memberKey(ids)
		for _, p := range st.Publishers {
			assert.Contains(t, ids, byURL[p.URL], "%s: homepage publisher %s is not a story page article", c.Name, p.URL)
		}
		claims := map[string]string{}
		for _, cl := range st.EvidenceClaims {
			claims[cl.Claim] = cl.State.String()
		}
		obs := goldenObserved{
			goldenStory: goldenStory{Members: strings.Split(key, ","), Evidence: domain.StoryEvidenceState(st),
				Reasons: st.EvidenceReasons, Claims: claims, Reports: st.EvidenceReports, Origins: st.EvidenceOrigins,
				Teams: st.Teams},
			score: st.Score, neutral: neutralScore[st.ID],
		}
		obs.pageTeams = page.Teams
		if page.Evidence != nil {
			obs.pageEvidence = page.Evidence.State.String()
		}
		out.stories[key] = obs
	}
	stored, err := env.repo.List()
	require.NoError(t, err)
	for _, s := range stored {
		if id, ok := byURL[s.URL]; ok {
			out.stored = append(out.stored, id)
		}
	}
	sort.Strings(out.stored)
	return out
}

func assertGoldenOutcome(t *testing.T, c goldenCase, got goldenOutcome, label string) {
	t.Helper()
	var wantStored []string
	for _, s := range c.Stories {
		key := memberKey(s.Members)
		wantStored = append(wantStored, s.Members...)
		obs, ok := got.stories[key]
		if !assert.True(t, ok, "%s %s: story [%s] not published; got stories %v", c.Name, label, key, goldenKeys(got)) {
			continue
		}
		assert.Equal(t, s.Evidence, obs.Evidence, "%s %s [%s] evidence: %s", c.Name, label, key, obs)
		assert.Equal(t, sortedOrEmpty(s.Reasons), sortedOrEmpty(obs.Reasons), "%s %s [%s] reasons: %s", c.Name, label, key, obs)
		assert.Equal(t, mapOrEmpty(s.Claims), mapOrEmpty(obs.Claims), "%s %s [%s] claims: %s", c.Name, label, key, obs)
		assert.Equal(t, s.Reports, obs.Reports, "%s %s [%s] reports: %s", c.Name, label, key, obs)
		assert.Equal(t, s.Origins, obs.Origins, "%s %s [%s] origins: %s", c.Name, label, key, obs)
		assert.Equal(t, sortedOrEmpty(s.Teams), sortedOrEmpty(obs.Teams), "%s %s [%s] homepage teams: %s", c.Name, label, key, obs)
		// The story page feeds the team listings: same teams, same badge.
		assert.Equal(t, sortedOrEmpty(s.Teams), sortedOrEmpty(obs.pageTeams), "%s %s [%s] story page / team listing teams", c.Name, label, key)
		assert.Equal(t, s.Evidence, obs.pageEvidence, "%s %s [%s] story page evidence", c.Name, label, key)
		// Score: only unverified is demoted, by exactly the policy
		// multiplier; nothing else changes the score.
		want := 1.0
		if s.Demoted {
			want = domain.DefaultScorePolicy().EvidenceMultiplierUnverified
		}
		require.Positive(t, obs.neutral, "%s [%s] neutral score", c.Name, key)
		assert.InDelta(t, want, obs.score/obs.neutral, 1e-9, "%s %s [%s] evidence score multiplier: %s", c.Name, label, key, obs)
	}
	assert.Len(t, got.stories, len(c.Stories), "%s %s: published stories %v", c.Name, label, goldenKeys(got))
	sort.Strings(wantStored)
	assert.Equal(t, wantStored, got.stored, "%s %s: admitted and stored articles (withheld %v)", c.Name, label, c.Withheld)
}

func goldenKeys(o goldenOutcome) []string {
	out := make([]string, 0, len(o.stories))
	for k, v := range o.stories {
		out = append(out, "["+k+"] "+v.String())
	}
	sort.Strings(out)
	return out
}

func sortedOrEmpty(s []string) []string {
	out := append([]string{}, s...)
	sort.Strings(out)
	return out
}

func mapOrEmpty(m map[string]string) map[string]string {
	if m == nil {
		return map[string]string{}
	}
	return m
}

// goldenTimeline returns the ingest clock: 30 minutes after each
// publication (the production schedule), then the corpus clock. With the
// production 24h lookback an article is ingested by the first run after it
// is published, as in production.
func goldenTimeline(c goldenCase, now time.Time) []time.Time {
	seen := map[time.Time]bool{}
	var out []time.Time
	for _, a := range c.Articles {
		at := a.PublishedAt.Add(30 * time.Minute)
		if at.Before(now) && !seen[at] {
			seen[at] = true
			out = append(out, at)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Before(out[j]) })
	return append(out, now)
}

func ingestGolden(t *testing.T, env goldenEnv, c goldenCase, now time.Time) {
	t.Helper()
	for _, at := range goldenTimeline(c, now) {
		rec := env.app.RunPipeline(context.Background(), at)
		require.NotEqual(t, domain.RunStatusFailed, rec.Status, "%s at %s: %v", c.Name, at, rec.Errors)
	}
}

// TestEvidenceGolden_Pipeline is the golden regression: every case produces
// its reviewed stories, and re-running the pipeline (replay) changes nothing.
func TestEvidenceGolden_Pipeline(t *testing.T) {
	corpus := loadGoldenCorpus(t)
	for _, c := range corpus.Cases {
		t.Run(c.Name, func(t *testing.T) {
			env := newGoldenEnv(t, corpus, c, goldenEntries(c, identity(len(c.Articles))), nil)
			ingestGolden(t, env, c, corpus.Now)
			assertGoldenOutcome(t, c, exportGolden(t, env, c, corpus.Now), "timeline")
			// Replay: fetching the same feeds again changes nothing.
			rec := env.app.RunPipeline(context.Background(), corpus.Now)
			require.NotEqual(t, domain.RunStatusFailed, rec.Status, "%v", rec.Errors)
			assert.Zero(t, sumCreated(rec), "a replayed fetch creates nothing")
			assertGoldenOutcome(t, c, exportGolden(t, env, c, corpus.Now), "replay")
		})
	}
}

// TestEvidenceGolden_ShuffledAndReprinted: the outcome does not depend on
// feed order, and a reprint of an existing report under another feed
// changes neither the state nor the counts.
func TestEvidenceGolden_ShuffledAndReprinted(t *testing.T) {
	corpus := loadGoldenCorpus(t)
	rng := rand.New(rand.NewSource(344)) //nolint:gosec // deterministic test shuffle
	for _, c := range corpus.Cases {
		for i := 0; i < 3; i++ {
			order := rng.Perm(len(c.Articles))
			t.Run(fmt.Sprintf("%s/perm%d", c.Name, i), func(t *testing.T) {
				env := newGoldenEnv(t, corpus, c, goldenEntries(c, order), nil)
				ingestGolden(t, env, c, corpus.Now)
				assertGoldenOutcome(t, c, exportGolden(t, env, c, corpus.Now), fmt.Sprintf("order %v", order))
			})
		}
	}
}

// TestEvidenceGolden_LegacyRowsUpgrade: the incident stored the way the
// pre-EVID pipeline stored it (no byline, no admission record, the
// opponent and the next opponent as teams) exports exactly the same stories
// as a fresh ingest: nothing about evidence or team roles is read from the
// stale stored values.
func TestEvidenceGolden_LegacyRowsUpgrade(t *testing.T) {
	corpus := loadGoldenCorpus(t)
	c := goldenCaseNamed(t, corpus, "shough-incident")

	fresh := newGoldenEnv(t, corpus, c, goldenEntries(c, identity(len(c.Articles))), nil)
	ingestGolden(t, fresh, c, corpus.Now)
	stored, err := fresh.repo.List()
	require.NoError(t, err)

	// The pre-EVID attribution stored every team the text named, the
	// opponent included (production stored the Bengals on the NFLTR, PFT
	// and Yahoo reports, the Packers on the injury report). It never stored
	// a team the text does not name.
	legacy := storage.NewMemoryRepository()
	staleTeams := 0
	for _, s := range stored {
		s.Author = ""
		s.Admission = nil
		text := s.Display() + " " + s.Summary
		for alias, slug := range map[string]string{"Bengals": "cincinnati-bengals", "Cincinnati": "cincinnati-bengals", "Packers": "green-bay-packers"} {
			if strings.Contains(text, alias) && !containsString(s.Teams, slug) {
				s.Teams = append(s.Teams, slug)
				staleTeams++
			}
		}
		sort.Strings(s.Teams)
		_, err := legacy.Upsert(s)
		require.NoError(t, err)
	}
	require.Positive(t, staleTeams, "the legacy rows carry stale opponent teams")
	env := newGoldenEnv(t, corpus, c, nil, legacy)
	assertGoldenOutcome(t, c, exportGolden(t, env, c, corpus.Now), "legacy rows")
}

func goldenCaseNamed(t *testing.T, corpus goldenCorpus, name string) goldenCase {
	t.Helper()
	for _, c := range corpus.Cases {
		if c.Name == name {
			return c
		}
	}
	t.Fatalf("golden case %s missing", name)
	return goldenCase{}
}

func containsString(s []string, v string) bool {
	for _, x := range s {
		if x == v {
			return true
		}
	}
	return false
}
