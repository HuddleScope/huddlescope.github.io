package application

import (
	"context"
	"path/filepath"
	"reflect"
	"sort"
	"testing"
	"time"

	"github.com/HuddleScope/huddlescope.github.io/internal/adapters/storage"
	"github.com/HuddleScope/huddlescope.github.io/internal/config"
	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
)

// committedGate loads the relevance classifier and team registry from the
// committed conf/ files, as production wires them.
func committedGate(t *testing.T) (*domain.RelevanceClassifier, *domain.TeamRegistry) {
	t.Helper()
	conf, err := filepath.Abs(filepath.Join("..", "..", "conf"))
	if err != nil {
		t.Fatal(err)
	}
	for k, v := range map[string]string{
		"HSC_SOURCES_FILE":    filepath.Join(conf, "sources.yaml"),
		"HSC_LEAGUES_FILE":    filepath.Join(conf, "leagues.yaml"),
		"HSC_TEAMS_FILE":      filepath.Join(conf, "teams.yaml"),
		"HSC_ENTITIES_FILE":   filepath.Join(conf, "entities.yaml"),
		"HSC_CLUSTERING_FILE": filepath.Join(conf, "clustering.yaml"),
		"HSC_RELEVANCE_FILE":  filepath.Join(conf, "nfl_relevance.yaml"),
	} {
		t.Setenv(k, v)
	}
	cfg, err := config.Load("")
	if err != nil {
		t.Fatal(err)
	}
	c, err := cfg.RelevanceClassifier()
	if err != nil || c == nil {
		t.Fatalf("classifier: %v", err)
	}
	teams, err := cfg.TeamRegistry()
	if err != nil {
		t.Fatal(err)
	}
	return c, teams
}

// TestPipeline_TeamAttribution is the GATE-03 end-to-end check (issue #336):
// the reported Colorado State/Jim Mora entry is withheld and never reaches
// the Falcons, genuine Falcons news is stored with the Falcons, and an old
// affiliation in an NFL story is not attributed. It covers persistence,
// clustering, ranking and the team-page projection of the snapshot.
func TestPipeline_TeamAttribution(t *testing.T) {
	now := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
	at := now.Add(-2 * time.Hour)
	classifier, teams := committedGate(t)
	repo := storage.NewMemoryRepository()

	pft := &qualityFetcher{status: 200, entries: []domain.FeedEntry{
		{Title: "Colorado State fires Jim Mora for cause", Source: "pft", PublishedAt: at, GUID: "mora",
			Summary: "Mora, a former Atlanta Falcons and Seattle Seahawks head coach, was in his second season.",
			URL:     "https://www.nbcsports.com/nfl/profootballtalk/rumor-mill/news/colorado-state-fires-jim-mora-for-cause"},
		{Title: "Commanders hire former Falcons coordinator as NFL defensive coach", Source: "pft", PublishedAt: at, GUID: "hire",
			URL: "https://www.nbcsports.com/nfl/profootballtalk/rumor-mill/news/commanders-hire-coordinator"},
	}}
	team := &qualityFetcher{status: 200, entries: []domain.FeedEntry{
		{Title: "Falcons fire Raheem Morris after 4-13 season", Source: "official-atl", PublishedAt: at, GUID: "morris",
			Summary: "Atlanta moves on from its head coach.", URL: "https://www.atlantafalcons.com/news/morris"},
		{Title: "ATL signs K to the active roster", Source: "official-atl", PublishedAt: at.Add(time.Minute), GUID: "kicker",
			URL: "https://www.atlantafalcons.com/news/kicker"},
	}}
	sources := []domain.FeedSource{
		{ID: "pft", URL: "https://pft.example/rss", Enabled: true, Category: "national"},
		{ID: "official-atl", URL: "https://team.example/rss", Enabled: true, Category: "team-official", Admission: domain.AdmissionTeamDedicated},
	}
	app := qualityApp(t, map[string]*qualityFetcher{"pft": pft, "official-atl": team}, sources,
		WithRepository(repo), WithRelevanceClassifier(classifier), WithTeamRegistry(teams))

	rec := app.RunPipeline(context.Background(), now)
	if rec.Status == domain.RunStatusFailed {
		t.Fatalf("run failed: %v", rec.Errors)
	}

	// Persistence: what is stored, with which teams.
	stored, err := repo.List()
	if err != nil {
		t.Fatal(err)
	}
	got := map[string][]string{}
	for _, s := range stored {
		got[s.GUID] = s.Teams
	}
	want := map[string][]string{
		"hire":   {"washington-commanders"},
		"morris": {"atlanta-falcons"},
		"kicker": {"atlanta-falcons"},
	}
	if len(got) != len(want) {
		t.Fatalf("stored %v, want %v (mora must be withheld)", got, want)
	}
	for guid, teams := range want {
		if !reflect.DeepEqual(got[guid], teams) {
			t.Errorf("%s teams = %v, want %v", guid, got[guid], teams)
		}
	}

	// Ranking: the withheld entry never reaches the homepage.
	if rec.Homepage == nil {
		t.Fatal("no homepage built")
	}
	for _, s := range rec.Homepage.RankedStories {
		if s.GUID == "mora" {
			t.Errorf("withheld entry ranked: %q", s.Title)
		}
	}

	// Snapshot: clustering and the team-page projection.
	snap := app.RunSnapshot(context.Background(), now)
	if len(snap.Errors) > 0 {
		t.Fatalf("RunSnapshot: %v", snap.Errors)
	}
	falcons := teamPageTitles(snap.Snapshot, "atlanta-falcons")
	wantFalcons := []string{"ATL signs K to the active roster", "Falcons fire Raheem Morris after 4-13 season"}
	if !reflect.DeepEqual(falcons, wantFalcons) {
		t.Errorf("Falcons page = %v, want %v", falcons, wantFalcons)
	}
	if got := teamPageTitles(snap.Snapshot, "seattle-seahawks"); len(got) != 0 {
		t.Errorf("Seahawks page = %v, want empty", got)
	}
	if got := teamPageTitles(snap.Snapshot, "washington-commanders"); len(got) != 1 {
		t.Errorf("Commanders page = %v, want the hire", got)
	}

	// Deterministic: a second snapshot projects the same pages.
	again := app.RunSnapshot(context.Background(), now)
	if !reflect.DeepEqual(teamPageTitles(again.Snapshot, "atlanta-falcons"), falcons) {
		t.Error("team page projection is not deterministic")
	}
}

// teamPageTitles returns the sorted display titles of the snapshot stories
// (and their clustered articles) tagged with slug: what the team page lists.
func teamPageTitles(s domain.Snapshot, slug string) []string {
	var out []string
	for _, st := range s.Stories {
		for _, tm := range st.Teams {
			if tm == slug {
				out = append(out, st.Title)
			}
		}
	}
	sort.Strings(out)
	return out
}
