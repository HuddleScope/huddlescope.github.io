package application

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	storage "github.com/HuddleScope/huddlescope.github.io/internal/adapters/storage"
	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
	"github.com/HuddleScope/huddlescope.github.io/internal/snapshotcontract"
	"github.com/HuddleScope/huddlescope.github.io/internal/snapshotv1"
)

// Issue #580 / SNAP-11: the published identity is anchored to the committed
// state, never to the packaging clock. These tests pin the two properties the
// publication gate depends on:
//
//   - repackaging the SAME committed state one cycle later reproduces the same
//     generation, so a quiet news cycle quiesces instead of redeploying;
//   - a commit that changes content advances the anchor, so real news is
//     never held back by the anchor.

// committedRepo overlays the committed-generation contract
// (domain.IngestCommitter + domain.CommittedStateAsOf) over a memory
// repository, so the projection can be driven against a chosen committed
// state without a database.
type committedRepo struct {
	domain.Repository
	revision string
	asOf     time.Time
	err      error
}

func (r *committedRepo) LatestCommittedRevision(context.Context) (string, error) {
	return r.revision, r.err
}

func (r *committedRepo) LatestCommittedAsOf(context.Context) (time.Time, error) { return r.asOf, r.err }

func identityApp(t *testing.T, repo domain.Repository) *Application {
	t.Helper()
	return &Application{
		repo:             repo,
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
}

// project builds the artifact of one export cycle at the given packaging time
// and returns both the documents and the manifest identity.
func project(t *testing.T, app *Application, packedAt time.Time) (snapshotv1.State, snapshotcontract.Manifest) {
	t.Helper()
	st, err := app.buildJSONState(context.Background(), jsonTestSnapshot(), packedAt)
	if err != nil {
		t.Fatalf("buildJSONState: %v", err)
	}
	// The manifest records when this artifact was PACKAGED (the export clock),
	// while every identity member is anchored to the committed state.
	st.Generation.GeneratedAt = packedAt.UTC().Format(time.RFC3339)
	man, err := snapshotv1.Build(st, filepath.Join(t.TempDir(), "snapshot.tar.gz"))
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	return st, man
}

func TestBuildJSONStateIdentityIsAnchoredToTheCommittedState(t *testing.T) {
	// The last commit that changed content happened at 09:00Z; the cycle at
	// 12:07Z and the one at 12:37Z discovered nothing new, so no generation
	// committed in between.
	anchor := time.Date(2026, 6, 1, 9, 0, 0, 0, time.UTC)
	repo := &committedRepo{Repository: storage.NewMemoryRepository(), revision: "rev-7", asOf: anchor}
	app := identityApp(t, repo)

	st1, man1 := project(t, app, time.Date(2026, 6, 1, 12, 7, 0, 0, time.UTC))
	st2, man2 := project(t, app, time.Date(2026, 6, 1, 12, 37, 0, 0, time.UTC))

	want := anchor.UTC().Format(time.RFC3339)
	for name, got := range map[string]string{
		"rankings.dataAsOf":        st1.Rankings.DataAsOf,
		"feedHealth.generatedAt":   st1.FeedHealth.GeneratedAt,
		"heartbeat.generatedAt":    st1.Heartbeat.GeneratedAt,
		"heartbeat.dataAsOf":       st1.Heartbeat.DataAsOf,
		"heartbeat.ingestedAt":     st1.Heartbeat.LastSuccessfulIngestAt,
		"generation.dataAsOf":      st1.Generation.DataAsOf,
		"generation.ingestedAt":    st1.Generation.LastSuccessfulIngestAt,
		"cycle2.rankings.dataAsOf": st2.Rankings.DataAsOf,
	} {
		if got != want {
			t.Errorf("%s = %q, want the committed anchor %q", name, got, want)
		}
	}
	if man1.GenerationID != man2.GenerationID {
		t.Fatalf("a quiet cycle advanced the identity: %s vs %s", man1.GenerationID, man2.GenerationID)
	}
	// The packaging clock still moves: expiry is a real, non-identity fact.
	if st1.Generation.ExpiresAt == st2.Generation.ExpiresAt {
		t.Error("the artifact expiry must follow the packaging clock")
	}
	if app.lastDataAsOfSource != "committed state" {
		t.Errorf("dataAsOf source = %q", app.lastDataAsOfSource)
	}

	// A commit that changes content advances the anchor: real news ships.
	repo.asOf = anchor.Add(40 * time.Minute)
	st3, man3 := project(t, app, time.Date(2026, 6, 1, 13, 7, 0, 0, time.UTC))
	if st3.Rankings.DataAsOf != repo.asOf.UTC().Format(time.RFC3339) {
		t.Errorf("dataAsOf = %q, want %q", st3.Rankings.DataAsOf, repo.asOf.UTC().Format(time.RFC3339))
	}
	if man3.GenerationID == man2.GenerationID {
		t.Error("a content-changing commit must advance the identity")
	}
}

// The export clock may only stand in when there is no committed state to
// anchor to, and the report must say so: a silent fallback would restore the
// per-cycle identity churn this issue removes.
func TestBuildJSONStateFallsBackToTheExportClockAndSaysSo(t *testing.T) {
	cases := map[string]struct {
		repo  domain.Repository
		wants string
	}{
		"repository with no committed-state contract": {
			repo:  storage.NewMemoryRepository(),
			wants: "tracks no committed state",
		},
		"no content-changing ingest run recorded yet": {
			repo:  &committedRepo{Repository: storage.NewMemoryRepository()},
			wants: "no content-changing ingest run recorded yet",
		},
		"unreadable committed state": {
			repo:  &committedRepo{Repository: storage.NewMemoryRepository(), err: errors.New("turso unavailable")},
			wants: "unreadable",
		},
		"committed as-of after this export": {
			repo: &committedRepo{
				Repository: storage.NewMemoryRepository(),
				asOf:       jsonTestNow.Add(time.Hour),
			},
			wants: "postdates",
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			app := identityApp(t, tc.repo)
			st, err := app.buildJSONState(context.Background(), jsonTestSnapshot(), jsonTestNow)
			if err != nil {
				t.Fatalf("buildJSONState: %v", err)
			}
			if want := jsonTestNow.UTC().Format(time.RFC3339); st.Rankings.DataAsOf != want {
				t.Errorf("dataAsOf = %q, want the export clock %q", st.Rankings.DataAsOf, want)
			}
			if !strings.Contains(app.lastDataAsOfSource, tc.wants) {
				t.Errorf("dataAsOf source = %q, want it to report %q", app.lastDataAsOfSource, tc.wants)
			}
		})
	}
}

// The export report must carry the anchor's origin, so an operator can see a
// snapshot that is not anchored to committed state (issue #580 AC).
func TestBuildJSONArtifactReportsDataAsOfSource(t *testing.T) {
	anchor := time.Date(2026, 6, 1, 9, 0, 0, 0, time.UTC)
	repo := &committedRepo{Repository: storage.NewMemoryRepository(), revision: "rev-7", asOf: anchor}
	app := identityApp(t, repo)
	outPath := filepath.Join(t.TempDir(), "snapshot.tar.gz")

	info, err := app.buildJSONArtifact(context.Background(), jsonTestSnapshot(), jsonTestNow, outPath)
	if err != nil {
		t.Fatalf("buildJSONArtifact: %v", err)
	}
	if info.DataAsOf != anchor.UTC().Format(time.RFC3339) {
		t.Errorf("dataAsOf = %q, want %q", info.DataAsOf, anchor.UTC().Format(time.RFC3339))
	}
	if info.DataAsOfSource != "committed state" {
		t.Errorf("dataAsOfSource = %q", info.DataAsOfSource)
	}
}
