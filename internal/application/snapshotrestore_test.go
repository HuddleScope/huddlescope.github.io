package application

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"path/filepath"
	"testing"
	"time"

	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
	"github.com/HuddleScope/huddlescope.github.io/internal/snapshotv1"
)

// TestRestoreSiteSnapshotRoundTrip (issue #457 / SNAP-08): the committed
// state carried by a v1 artifact re-projects into the same presentation
// snapshot the producer built, so publication can render from the artifact
// alone. Rank, score, trend, evidence, coverage terms and the prepared image
// come back exactly as committed.
func TestRestoreSiteSnapshotRoundTrip(t *testing.T) {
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

	registry, err := domain.NewCompetitionRegistry([]string{"nfl"}, domain.Competition{
		ID: "nfl", Name: "National Football League", ShortName: "NFL", Kind: domain.CompetitionLeague, Enabled: true,
	})
	if err != nil {
		t.Fatalf("competition registry: %v", err)
	}
	app := &Application{
		registry:            jsonTestRegistry(t),
		lastBuiltStories:    jsonTestStories(),
		sourceHealth:        map[string]domain.SourceHealthState{"espn-nfl": {SourceID: "espn-nfl"}},
		competitionRegistry: registry,
		builtGroups: []domain.StoryGroup{{
			ID: "story-1",
			Articles: []domain.Article{{
				ID: "story-1", SourceID: "espn-nfl", Title: "Giants sign a kicker",
				URL: "https://www.espn.com/nfl/story/_/id/1", PublishedAt: "2026-06-01T10:00:00Z",
			}},
		}},
		imagePreparer: fakeVariantStore{variants: map[string][]byte{vpath: data}},
		scorer:        domain.NewScorer(),
	}

	st, err := app.buildJSONState(context.Background(), snap, jsonTestNow)
	if err != nil {
		t.Fatalf("buildJSONState: %v", err)
	}
	path := filepath.Join(t.TempDir(), "snapshot.tar.gz")
	if _, err := snapshotv1.Build(st, path); err != nil {
		t.Fatalf("Build: %v", err)
	}
	state, err := snapshotv1.ReadState(path)
	if err != nil {
		t.Fatalf("ReadState: %v", err)
	}

	got, err := app.RestoreSiteSnapshot(state, jsonTestNow)
	if err != nil {
		t.Fatalf("RestoreSiteSnapshot: %v", err)
	}
	if len(got.Stories) != 1 {
		t.Fatalf("stories = %+v", got.Stories)
	}
	card := got.Stories[0]
	if card.ID != "story-1" || card.Title != "Giants sign a kicker" || card.Summary != "New York agree terms." {
		t.Fatalf("card identity = %+v", card)
	}
	if card.Score != 0.72 || card.Trend != domain.TrendRising {
		t.Fatalf("committed ranking not preserved: score=%v trend=%v", card.Score, card.Trend)
	}
	if card.EvidenceLevelCSS != "confirmed" {
		t.Fatalf("committed evidence not preserved: %+v", card)
	}
	if len(card.Teams) != 1 || card.Teams[0] != "nyg" || len(card.Leagues) != 1 || card.Leagues[0] != "nfl" {
		t.Fatalf("committed coverage not preserved: %+v", card)
	}
	if len(card.People) != 1 || card.People[0].Slug != "brian-daboll" || card.People[0].Name != "Brian Daboll" {
		t.Fatalf("committed people not preserved: %+v", card.People)
	}
	// The publisher label is derived from the registry exactly like the
	// direct projection's buildPublishers (Publication when configured), so
	// the re-projection carries the same attribution contract (#458).
	if len(card.Publishers) != 1 || card.Publishers[0].Name != "ESPN" {
		t.Fatalf("publishers = %+v", card.Publishers)
	}
	if card.Image == nil || card.Image.Delivery != "local" || len(card.Image.Variants) != 1 ||
		card.Image.Variants[0].Path != vpath || card.Image.Variants[0].Bytes != int64(len(data)) {
		t.Fatalf("committed image not preserved: %+v", card.Image)
	}
	if len(got.Competitions) != 1 || got.Competitions[0].ID != "nfl" || got.Competitions[0].ShortName != "NFL" {
		t.Fatalf("competitions = %+v", got.Competitions)
	}
	if len(got.People) != 1 || got.People[0].Slug != "brian-daboll" {
		t.Fatalf("people index = %+v", got.People)
	}
	if got.GeneratedAt != jsonTestNow.UTC().Format(time.RFC3339) {
		t.Fatalf("generatedAt = %q", got.GeneratedAt)
	}
}

// TestRestoreSiteSnapshotRejectsBrokenState: a story referencing an article
// the artifact does not carry fails closed instead of rendering a partial
// page.
func TestRestoreSiteSnapshotRejectsBrokenState(t *testing.T) {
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
		scorer: domain.NewScorer(),
	}
	st, err := app.buildJSONState(context.Background(), jsonTestSnapshot(), jsonTestNow)
	if err != nil {
		t.Fatalf("buildJSONState: %v", err)
	}
	st.Stories.Stories[0].ArticleIDs = []string{"missing-article"}
	if _, err := app.RestoreSiteSnapshot(st, jsonTestNow); err == nil {
		t.Fatal("restore accepted a story whose article is not in the artifact")
	}
}

// TestRestoreSiteSnapshotRequiresScorer: without the producer's scoring
// engine the projection cannot run and must fail, never silently degrade.
func TestRestoreSiteSnapshotRequiresScorer(t *testing.T) {
	app := &Application{}
	if _, err := app.RestoreSiteSnapshot(snapshotv1.State{}, jsonTestNow); err == nil {
		t.Fatal("restore accepted an application without a scoring engine")
	}
}
