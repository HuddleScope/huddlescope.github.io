package application

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	storage "github.com/HuddleScope/huddlescope.github.io/internal/adapters/storage"
	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
	"github.com/HuddleScope/huddlescope.github.io/internal/snapshotv1"
)

// Issue #454 / SNAP-05: the JSON artifact is projected from the exact state
// the export committed — these tests enforce the projection's fail-closed
// behaviour, its determinism and its integration with RunSnapshot.

var jsonTestNow = time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)

func jsonTestRegistry(t *testing.T) *domain.FeedRegistry {
	t.Helper()
	r, err := domain.NewFeedRegistry(domain.FeedSource{
		ID: "espn-nfl", Name: "ESPN NFL", Publication: "ESPN",
		URL: "https://www.espn.com/nfl/rss", Enabled: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func jsonTestSnapshot() domain.Snapshot {
	return domain.Snapshot{
		Version:     domain.SnapshotVersion,
		GeneratedAt: "2026-06-01T12:00:00Z",
		Stories: []domain.SnapshotStory{{
			ID: "story-1", Title: "Giants sign a kicker", Summary: "New York agree terms.",
			FirstPublishedAt: "2026-06-01T09:00:00Z", LastPublishedAt: "2026-06-01T11:00:00Z",
			Score: 0.72, Trend: domain.TrendRising, EvidenceLevelCSS: "confirmed",
			Leagues:    []string{"nfl"},
			Publishers: []domain.PublisherRef{{ID: "art-1", Name: "ESPN NFL", URL: "https://www.espn.com/nfl/story/_/id/1"}},
			Teams:      []string{"nyg"},
			People:     []domain.EntityRef{{Slug: "brian-daboll", Name: "Brian Daboll"}},
		}},
		Teams: []domain.SnapshotTeam{{
			Slug: "nyg", Name: "New York Giants", ShortName: "Giants",
			Abbreviation: "NYG", League: "nfl",
		}},
		Competitions: []domain.SnapshotCompetition{{ID: "nfl", Name: "National Football League"}},
		People:       []domain.EntityRef{{Slug: "brian-daboll", Name: "Brian Daboll"}},
	}
}

func jsonTestStories() []domain.Story {
	return []domain.Story{{
		ID: "story-1", Title: "Giants sign a kicker", Source: "espn-nfl",
		URL: "https://www.espn.com/nfl/story/_/id/1", PublishedAt: time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC),
	}}
}

func TestBuildJSONStateProjection(t *testing.T) {
	app := &Application{
		registry:         jsonTestRegistry(t),
		lastBuiltStories: jsonTestStories(),
		sourceHealth:     map[string]domain.SourceHealthState{"espn-nfl": {SourceID: "espn-nfl"}},
		builtGroups: []domain.StoryGroup{{
			ID: "story-1",
			Articles: []domain.Article{{
				ID: "story-1", SourceID: "espn-nfl", Title: "Giants sign a kicker",
				URL: "https://www.espn.com/nfl/story/_/id/1", PublishedAt: "2026-06-01T10:00:00Z",
			}},
		}},
	}
	st, err := app.buildJSONState(context.Background(), jsonTestSnapshot(), jsonTestNow)
	if err != nil {
		t.Fatalf("buildJSONState: %v", err)
	}
	if len(st.Sources.Sources) != 1 || st.Sources.Sources[0].ID != "espn-nfl" {
		t.Fatalf("sources = %+v", st.Sources.Sources)
	}
	if len(st.Articles.Articles) != 1 || st.Articles.Articles[0].ID != "story-1" {
		t.Fatalf("articles = %+v", st.Articles.Articles)
	}
	if len(st.Stories.Stories) != 1 {
		t.Fatalf("stories = %+v", st.Stories.Stories)
	}
	s := st.Stories.Stories[0]
	if s.CompetitionID != "nfl" || len(s.ArticleIDs) != 1 || s.ArticleIDs[0] != "story-1" {
		t.Fatalf("story projection = %+v", s)
	}
	if len(st.Rankings.Rankings) != 1 || st.Rankings.Rankings[0].Rank != 1 || st.Rankings.Rankings[0].Trend != "up" {
		t.Fatalf("rankings = %+v", st.Rankings.Rankings)
	}
	if st.Rankings.DataAsOf != jsonTestNow.UTC().Format(time.RFC3339) {
		t.Fatalf("rankings dataAsOf = %q", st.Rankings.DataAsOf)
	}
	if st.Generation.StateRevision != "unknown" {
		t.Fatalf("revision without a committer = %q", st.Generation.StateRevision)
	}
	if len(st.FeedHealth.Sources) != 1 || st.FeedHealth.Sources[0].SourceID != "espn-nfl" {
		t.Fatalf("feed health = %+v", st.FeedHealth.Sources)
	}

	// The projection must produce a valid, deterministic artifact.
	path := filepath.Join(t.TempDir(), "snapshot.tar.gz")
	man, err := snapshotv1.Build(st, path)
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	st.Generation.GeneratedAt = "2026-06-01T18:00:00Z" // repackage: manifest-only change
	path2 := filepath.Join(t.TempDir(), "snapshot.tar.gz")
	man2, err := snapshotv1.Build(st, path2)
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	if man.GenerationID != man2.GenerationID {
		t.Fatalf("repackaging advanced the identity: %s vs %s", man.GenerationID, man2.GenerationID)
	}
	if man.StateRevision != "unknown" || man.SchemaVersion != "1" {
		t.Fatalf("manifest = %+v", man)
	}
}

// A source rolled back (enabled: false) still has stored stories inside the
// export window; the projection must keep publishing them under their
// configured source instead of failing the whole export (RSS-ACCESS-05
// rollback of espn-nfl broke every Publish site run). Disabled sources no
// story references stay out of the contract.
func TestBuildJSONStateKeepsArticlesFromDisabledSources(t *testing.T) {
	registry, err := domain.NewFeedRegistry(
		domain.FeedSource{
			ID: "espn-nfl", Name: "ESPN NFL", Publication: "ESPN",
			URL: "https://www.espn.com/nfl/rss", Enabled: false,
		},
		domain.FeedSource{
			ID: "nfl-com", Name: "NFL.com", Publication: "NFL",
			URL: "https://www.nfl.com/rss", Enabled: true,
		},
		domain.FeedSource{
			ID: "old-feed", Name: "Old feed", Publication: "Old",
			URL: "https://old.example/rss", Enabled: false,
		},
	)
	if err != nil {
		t.Fatal(err)
	}
	app := &Application{registry: registry, lastBuiltStories: jsonTestStories()}
	st, err := app.buildJSONState(context.Background(), jsonTestSnapshot(), jsonTestNow)
	if err != nil {
		t.Fatalf("buildJSONState: %v", err)
	}
	var ids []string
	for _, s := range st.Sources.Sources {
		ids = append(ids, s.ID)
	}
	if len(ids) != 2 || ids[0] != "espn-nfl" || ids[1] != "nfl-com" {
		t.Fatalf("sources = %v, want [espn-nfl nfl-com]", ids)
	}
	if len(st.Articles.Articles) != 1 || st.Articles.Articles[0].SourceID != "espn-nfl" {
		t.Fatalf("articles = %+v", st.Articles.Articles)
	}
}

func TestBuildJSONStateFailsClosed(t *testing.T) {
	cases := map[string]func(a *Application, snap *domain.Snapshot){
		"missing registry": func(a *Application, _ *domain.Snapshot) {
			a.registry = nil
		},
		"article from unconfigured source": func(a *Application, _ *domain.Snapshot) {
			a.lastBuiltStories[0].Source = "unknown-feed"
		},
		"story without a competition": func(_ *Application, snap *domain.Snapshot) {
			snap.Stories[0].Leagues = nil
		},
		"team without a league": func(_ *Application, snap *domain.Snapshot) {
			snap.Teams[0].League = ""
		},
		"story referencing a missing team": func(_ *Application, snap *domain.Snapshot) {
			snap.Stories[0].Teams = []string{"was"}
		},
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			app := &Application{
				registry:         jsonTestRegistry(t),
				lastBuiltStories: jsonTestStories(),
			}
			snap := jsonTestSnapshot()
			mutate(app, &snap)
			if _, err := app.buildJSONState(context.Background(), snap, jsonTestNow); err == nil {
				t.Fatal("expected the projection to fail closed")
			}
		})
	}
}

func TestRunSnapshotWritesJSONArtifactAfterCommit(t *testing.T) {
	repo := storage.NewMemoryRepository()
	if _, err := repo.Upsert(domain.Story{
		ID: "story-1", Title: "Giants sign a kicker", Source: "espn-nfl",
		URL: "https://www.espn.com/nfl/story/_/id/1", PublishedAt: jsonTestNow.Add(-time.Hour),
		Competitions: &domain.CompetitionMembership{Primary: "nfl"},
		ArticleData: []domain.Article{{
			ID: "art-1", SourceID: "espn-nfl", Title: "Giants sign a kicker",
			URL:         "https://www.espn.com/nfl/story/_/id/1",
			PublishedAt: jsonTestNow.Add(-90 * time.Minute).UTC().Format(time.RFC3339),
		}},
	}); err != nil {
		t.Fatal(err)
	}

	compReg, err := domain.NewCompetitionRegistry([]string{"nfl"},
		domain.Competition{ID: "nfl", Name: "National Football League", ShortName: "NFL", Kind: domain.CompetitionLeague, Enabled: true})
	if err != nil {
		t.Fatal(err)
	}

	outPath := filepath.Join(t.TempDir(), "snapshot.tar.gz")
	app := New(
		withRecordedRepo(repo),
		WithRegistry(jsonTestRegistry(t)),
		WithTeamRegistry(domain.NewTeamRegistry()),
		WithCompetitionRegistry(compReg),
		WithClusterer(domain.NewClusterer()),
		WithScorer(domain.NewScorer()),
		WithJSONSnapshotOut(outPath),
	)

	// A dry run never produces an artifact.
	preview := app.RunSnapshotPreview(context.Background(), jsonTestNow)
	if len(preview.Errors) > 0 {
		t.Fatalf("preview: %v", preview.Errors)
	}
	if preview.JSONArtifact != nil {
		t.Fatal("a dry run must not produce an artifact")
	}
	if _, err := os.Stat(outPath); !os.IsNotExist(err) {
		t.Fatal("a dry run must not write the artifact")
	}

	result := app.RunSnapshot(context.Background(), jsonTestNow)
	if len(result.Errors) > 0 {
		t.Fatalf("RunSnapshot: %v", result.Errors)
	}
	if !result.PubResult.Committed {
		t.Fatal("the snapshot did not commit")
	}
	info := result.JSONArtifact
	if info == nil {
		t.Fatal("the committed snapshot produced no JSON artifact")
	}
	if info.Path != outPath || info.GenerationID == "" || info.StateRevision == "" {
		t.Fatalf("artifact info = %+v", info)
	}

	// The artifact validates and restores offline.
	man, err := snapshotv1.Validate(outPath)
	if err != nil {
		t.Fatalf("Validate: %v", err)
	}
	if man.GenerationID != info.GenerationID {
		t.Fatalf("manifest generation %s disagrees with the reported %s", man.GenerationID, info.GenerationID)
	}
	dir := filepath.Join(t.TempDir(), "restored")
	if _, err := snapshotv1.Restore(outPath, dir); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	data, err := os.ReadFile(filepath.Join(dir, "stories.json")) // #nosec G304: test-supplied path
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(data, []byte("story-1")) {
		t.Fatalf("stories.json lacks the committed story: %s", data)
	}
}

// fakeVariantStore implements domain.ImageVariantStore for the writer tests
// (issue #457 / SNAP-08).
type fakeVariantStore struct{ variants map[string][]byte }

func (f fakeVariantStore) Prepare(context.Context, []domain.ImagePrepareRequest) []*domain.StoryImage {
	return nil
}

func (f fakeVariantStore) Report() domain.MediaReport { return domain.MediaReport{} }

func (f fakeVariantStore) ReadVariants(paths []string) (map[string][]byte, error) {
	out := map[string][]byte{}
	for _, p := range paths {
		data, ok := f.variants[p]
		if !ok {
			return nil, fmt.Errorf("prepared variant %q is not in the media cache", p)
		}
		out[p] = data
	}
	return out, nil
}

// TestBuildJSONStateBundlesImageVariants (issue #457 / SNAP-08): the
// representative image and its prepared variants travel with the state, and
// a local-delivery image whose bytes the preparer cannot expose fails
// closed instead of publishing an unrenderable page.
func TestBuildJSONStateBundlesImageVariants(t *testing.T) {
	data := []byte("prepared variant bytes")
	sum := sha256.Sum256(data)
	vpath := "media/" + hex.EncodeToString(sum[:])[:32] + ".jpg"

	snap := jsonTestSnapshot()
	snap.Stories[0].Image = &domain.StoryImage{
		URL: "https://www.espn.com/img/1.jpg", Attribution: "Photo: ESPN",
		SourceID: "espn-nfl", SourceName: "ESPN NFL",
		ArticleURL: "https://www.espn.com/nfl/story/_/id/1",
		Provenance: domain.ImageFromRSSEnclosure, Delivery: domain.StoryImageLocal,
		Variants: []domain.ImageVariant{{
			Path: vpath, Width: 640, Height: 360, Bytes: int64(len(data)), MIMEType: "image/jpeg",
		}},
	}

	base := func(preparer domain.ImagePreparer) *Application {
		return &Application{
			registry:         jsonTestRegistry(t),
			lastBuiltStories: jsonTestStories(),
			sourceHealth:     map[string]domain.SourceHealthState{"espn-nfl": {SourceID: "espn-nfl"}},
			builtGroups: []domain.StoryGroup{{
				ID: "story-1",
				Articles: []domain.Article{{
					ID: "story-1", SourceID: "espn-nfl", Title: "Giants sign a kicker",
					URL: "https://www.espn.com/nfl/story/_/id/1", PublishedAt: "2026-06-01T10:00:00Z",
				}},
			}},
			imagePreparer: preparer,
		}
	}

	app := base(fakeVariantStore{variants: map[string][]byte{vpath: data}})
	st, err := app.buildJSONState(context.Background(), snap, jsonTestNow)
	if err != nil {
		t.Fatalf("buildJSONState: %v", err)
	}
	img := st.Stories.Stories[0].Image
	if img == nil || img.Delivery != "local" || len(img.Variants) != 1 || img.Variants[0].Path != vpath {
		t.Fatalf("story image projection = %+v", img)
	}
	if string(st.Media[vpath]) != string(data) {
		t.Fatalf("media = %q", st.Media[vpath])
	}
	if _, err := snapshotv1.Build(st, filepath.Join(t.TempDir(), "snapshot.tar.gz")); err != nil {
		t.Fatalf("Build: %v", err)
	}

	// A preparer that cannot expose the prepared bytes fails closed.
	if _, err := base(nil).buildJSONState(context.Background(), snap, jsonTestNow); err == nil {
		t.Fatal("expected failure without a variant store")
	}
	if _, err := base(fakeVariantStore{}).buildJSONState(context.Background(), snap, jsonTestNow); err == nil {
		t.Fatal("expected failure for a missing variant")
	}
}

// A source whose last fetch failed is committed with the schema status
// "error" (schema/snapshot/v1 feed-health enum), never an out-of-contract
// value the publication consumer cannot read (publish-site run 48582682047).
func TestBuildJSONStateFailingSourceUsesSchemaStatus(t *testing.T) {
	app := &Application{
		registry:         jsonTestRegistry(t),
		lastBuiltStories: jsonTestStories(),
		sourceHealth: map[string]domain.SourceHealthState{
			"espn-nfl": {SourceID: "espn-nfl", LastError: "http 503", ConsecutiveFailures: 2},
		},
		builtGroups: []domain.StoryGroup{{
			ID: "story-1",
			Articles: []domain.Article{{
				ID: "story-1", SourceID: "espn-nfl", Title: "Giants sign a kicker",
				URL: "https://www.espn.com/nfl/story/_/id/1", PublishedAt: "2026-06-01T10:00:00Z",
			}},
		}},
	}
	st, err := app.buildJSONState(context.Background(), jsonTestSnapshot(), jsonTestNow)
	if err != nil {
		t.Fatalf("buildJSONState: %v", err)
	}
	if got := st.FeedHealth.Sources[0].Status; got != "error" {
		t.Fatalf("failing source status = %q, want the schema value \"error\"", got)
	}
}
