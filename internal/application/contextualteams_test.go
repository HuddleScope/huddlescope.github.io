package application

import (
	"context"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/HuddleScope/huddlescope.github.io/internal/adapters/storage"
	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
)

// recordingPublisher keeps the story pages RunStoryPages publishes.
type recordingPublisher struct{ pages []domain.StoryDetailPage }

func (p *recordingPublisher) Publish(_ context.Context, page domain.StoryDetailPage) error {
	p.pages = append(p.pages, page)
	return nil
}

// TestPipeline_ContextualOpponents is the EVID-03 end-to-end check (issue
// #342): the CBS Sports Tyler Shough injury story names the Bengals as the
// opponent it happened against and the Packers as the next one. It is
// stored, ranked and published with the Saints only, never on the Bengals or
// Packers pages, even when an earlier run stored the Bengals with it. A
// Saints–Bengals game recap keeps both teams, and the homepage snapshot and
// the story pages agree.
func TestPipeline_ContextualOpponents(t *testing.T) {
	now := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
	at := now.Add(-3 * time.Hour)
	classifier, teams := committedGate(t)
	repo := storage.NewMemoryRepository()

	const incident = "https://www.cbssports.com/nfl/news/breaking-saints-qb-tyler-shough-out-indefinitely-due-to-ac-joint-injury/"
	cbs := &qualityFetcher{status: 200, entries: []domain.FeedEntry{
		{Title: "BREAKING: Saints QB Tyler Shough out indefinitely due to AC joint injury", Source: "cbs", PublishedAt: at, GUID: "shough",
			Summary: "Shough suffered the AC joint injury in Sunday's loss to the Cincinnati Bengals. Spencer Rattler will start against the Green Bay Packers next week.",
			URL:     incident},
		{Title: "Wednesday's Saints vs. Packers Injury Report: Tyler Shough, Quincy Riley Did Not Practice", Source: "cbs",
			PublishedAt: at.Add(time.Hour), GUID: "report",
			Summary: "Tyler Shough did not practice Wednesday as the Saints prepare to face the Packers.",
			URL:     "https://www.cbssports.com/nfl/news/saints-packers-injury-report-shough-riley/"},
		{Title: "Saints beat Bengals 24-17 behind Spencer Rattler", Source: "cbs", PublishedAt: at.Add(-48 * time.Hour), GUID: "recap",
			Summary: "Rattler threw two touchdowns as New Orleans held off Cincinnati.",
			URL:     "https://www.cbssports.com/nfl/news/saints-beat-bengals-rattler/"},
		{Title: "Bengals sign kicker to the active roster", Source: "cbs", PublishedAt: at, GUID: "kicker",
			URL: "https://www.cbssports.com/nfl/news/bengals-sign-kicker/"},
	}}
	sources := []domain.FeedSource{{ID: "cbs", URL: "https://cbs.example/rss", Enabled: true, Category: "national"}}
	app := qualityApp(t, map[string]*qualityFetcher{"cbs": cbs}, sources,
		WithRepository(repo), WithRelevanceClassifier(classifier), WithTeamRegistry(teams))

	rec := app.RunPipeline(context.Background(), now)
	if rec.Status == domain.RunStatusFailed {
		t.Fatalf("run failed: %v", rec.Errors)
	}

	// Persistence: contextual opponents are never stored as teams.
	stored, err := repo.List()
	if err != nil {
		t.Fatal(err)
	}
	got := map[string][]string{}
	for _, s := range stored {
		got[s.GUID] = s.Teams
	}
	want := map[string][]string{
		"shough": {"new-orleans-saints"},
		"report": {"new-orleans-saints"},
		"recap":  {"cincinnati-bengals", "new-orleans-saints"},
		"kicker": {"cincinnati-bengals"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("stored teams = %v, want %v", got, want)
	}

	// A story stored before #342 still carries the Bengals: the snapshot
	// resolves it with the current rules anyway.
	for _, s := range stored {
		if s.GUID == "shough" {
			s.Teams = []string{"cincinnati-bengals", "green-bay-packers", "new-orleans-saints"}
			if _, err := repo.Upsert(s); err != nil {
				t.Fatal(err)
			}
		}
	}
	if stale, _ := repo.List(); !containsTeam(stale, "shough", "cincinnati-bengals") {
		t.Fatal("stale Bengals association was not stored")
	}

	snap := app.RunSnapshot(context.Background(), now)
	if len(snap.Errors) > 0 {
		t.Fatalf("RunSnapshot: %v", snap.Errors)
	}
	for _, slug := range []string{"cincinnati-bengals", "green-bay-packers"} {
		for _, title := range teamPageTitles(snap.Snapshot, slug) {
			if strings.Contains(title, "Shough") {
				t.Errorf("%s page lists %q", slug, title)
			}
		}
	}
	bengals := teamPageTitles(snap.Snapshot, "cincinnati-bengals")
	wantBengals := []string{"Bengals sign kicker to the active roster", "Saints beat Bengals 24-17 behind Spencer Rattler"}
	if !reflect.DeepEqual(bengals, wantBengals) {
		t.Errorf("Bengals page = %v, want %v", bengals, wantBengals)
	}
	saints := teamPageTitles(snap.Snapshot, "new-orleans-saints")
	shoughOnSaints := false
	for _, title := range saints {
		if strings.Contains(title, "Tyler Shough out indefinitely") {
			shoughOnSaints = true
		}
	}
	if !shoughOnSaints {
		t.Errorf("Saints page = %v, want the Shough injury", saints)
	}

	// Story pages resolve the same teams as the homepage snapshot.
	byTitle := map[string][]string{}
	for _, st := range snap.Snapshot.Stories {
		byTitle[st.Title] = st.Teams
	}
	pub := &recordingPublisher{}
	if res := app.RunStoryPages(context.Background(), now, pub); len(res.Errors) > 0 {
		t.Fatalf("RunStoryPages: %v", res.Errors)
	}
	if len(pub.pages) != len(snap.Snapshot.Stories) {
		t.Fatalf("story pages = %d, snapshot stories = %d", len(pub.pages), len(snap.Snapshot.Stories))
	}
	compared := 0
	for _, p := range pub.pages {
		snapTeams, ok := byTitle[p.Headline]
		if !ok {
			continue
		}
		compared++
		if !reflect.DeepEqual(p.Teams, snapTeams) {
			t.Errorf("story page %q teams = %v, snapshot = %v", p.Headline, p.Teams, snapTeams)
		}
	}
	if compared != len(pub.pages) {
		t.Errorf("compared %d of %d story pages with the snapshot", compared, len(pub.pages))
	}

	// Deterministic: a second snapshot resolves the same roles.
	again := app.RunSnapshot(context.Background(), now)
	if !reflect.DeepEqual(teamPageTitles(again.Snapshot, "cincinnati-bengals"), bengals) {
		t.Error("team page projection is not deterministic")
	}
}

func containsTeam(stories []domain.Story, guid, slug string) bool {
	for _, s := range stories {
		if s.GUID != guid {
			continue
		}
		for _, tm := range s.Teams {
			if tm == slug {
				return true
			}
		}
	}
	return false
}
