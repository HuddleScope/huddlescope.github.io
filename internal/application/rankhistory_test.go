package application

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/HuddleScope/huddlescope.github.io/internal/adapters/storage"
	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
)

var trendExportAt = time.Date(2024, 1, 15, 12, 10, 0, 0, time.UTC)

// trendApp builds an application over three unrelated stories with the
// given ranking history store and publisher.
func trendApp(t *testing.T, store domain.RankHistoryStore, pub domain.SnapshotPublisher) *Application {
	t.Helper()
	repo := storage.NewMemoryRepository()
	for i, title := range []string{
		"Eagles clinch the division with a late field goal",
		"Giants trade their backup quarterback to Denver",
		"Chiefs place their kicker on injured reserve",
	} {
		s := domain.Story{
			ID: string(rune('a' + i)), Title: title, Source: "feed-" + string(rune('a'+i)),
			PublishedAt: time.Date(2024, 1, 15, 8+i, 0, 0, 0, time.UTC),
			Summary:     "Summary " + title, URL: "https://example.com/" + string(rune('a'+i)),
		}
		if _, err := repo.Upsert(s); err != nil {
			t.Fatal(err)
		}
	}
	policy := domain.DefaultTrendPolicy()
	policy.RankThreshold = 1
	return New(
		withRecordedRepo(repo),
		WithTeamRegistry(domain.NewTeamRegistry()),
		WithClusterer(domain.NewClusterer()),
		WithScorer(domain.NewScorer()),
		WithSnapshotPublisher(pub),
		WithRankHistory(store, policy),
	)
}

// seedReversed records the reverse of ranking in the three buckets before
// at, so the current leader was last and the current last was the leader.
func seedReversed(t *testing.T, store domain.RankHistoryStore, ranking []domain.RankEntry, at time.Time) {
	t.Helper()
	p := domain.DefaultTrendPolicy()
	for h := 1; h <= 3; h++ {
		obs := domain.RankObservation{ObservedAt: p.Bucket(at).Add(-time.Duration(h) * time.Hour)}
		for i := range ranking {
			e := ranking[len(ranking)-1-i]
			obs.Entries = append(obs.Entries, domain.RankEntry{StoryID: e.StoryID, Rank: i + 1})
		}
		if err := store.SaveRankObservation(context.Background(), obs, time.Time{}); err != nil {
			t.Fatal(err)
		}
	}
}

// TestRunSnapshot_RankHistoryTrends (#29): with enough recent history the
// snapshot carries rising/falling/stable trends, and the published ranking
// is recorded once per bucket (an export rerun is idempotent).
func TestRunSnapshot_RankHistoryTrends(t *testing.T) {
	store := storage.NewMemoryRankHistory()
	app := trendApp(t, store, &countingSnapshotPublisher{})

	first := app.RunSnapshot(context.Background(), trendExportAt)
	if len(first.Errors) > 0 || !first.Trends.Enabled || first.Trends.Trended != 0 || !first.Trends.Recorded {
		t.Fatalf("first export: errors %v, trends %+v; want recorded, no trends", first.Errors, first.Trends)
	}
	for _, st := range first.Snapshot.Stories {
		if st.Trend != "" {
			t.Errorf("story %s has trend %q without history", st.ID, st.Trend)
		}
	}

	ranking := domain.RankStories(first.Snapshot.Stories)
	if len(ranking) != 3 {
		t.Fatalf("ranking = %+v; want 3 stories", ranking)
	}
	seedReversed(t, store, ranking, trendExportAt)

	again := app.RunSnapshot(context.Background(), trendExportAt.Add(5*time.Minute))
	if again.Trends.History != 3 || again.Trends.Trended != 3 || len(again.Trends.Warnings) > 0 {
		t.Fatalf("second export trends = %+v", again.Trends)
	}
	got := map[string]domain.Trend{}
	for _, st := range again.Snapshot.Stories {
		got[st.ID] = st.Trend
	}
	want := map[string]domain.Trend{
		ranking[0].StoryID: domain.TrendRising,
		ranking[1].StoryID: domain.TrendStable,
		ranking[2].StoryID: domain.TrendFalling,
	}
	for id, tr := range want {
		if got[id] != tr {
			t.Errorf("story %s trend = %q; want %q", id, got[id], tr)
		}
	}
	if err := again.Snapshot.Validate(); err != nil {
		t.Errorf("snapshot with trends invalid: %v", err)
	}
	// Three seeded buckets plus the current one, written twice.
	if n := store.Len(); n != 4 {
		t.Errorf("stored observations = %d; want 4 (same bucket replaced)", n)
	}
}

// TestRunSnapshotPreview_DoesNotRecord (#29): a preview reads the history
// but never writes it.
func TestRunSnapshotPreview_DoesNotRecord(t *testing.T) {
	store := storage.NewMemoryRankHistory()
	res := trendAppPreview(t, store)
	if res.Trends.Recorded || store.Len() != 0 {
		t.Errorf("preview recorded history: %+v, stored %d", res.Trends, store.Len())
	}
}

func trendAppPreview(t *testing.T, store domain.RankHistoryStore) SnapshotResult {
	t.Helper()
	return trendApp(t, store, &countingSnapshotPublisher{}).RunSnapshotPreview(context.Background(), trendExportAt)
}

// failingRankHistory fails its reads, its writes or both.
type failingRankHistory struct{ load, save bool }

func (f failingRankHistory) SaveRankObservation(context.Context, domain.RankObservation, time.Time) error {
	if f.save {
		return errors.New("turso unavailable")
	}
	return nil
}

func (f failingRankHistory) LoadRankObservations(context.Context, time.Time, time.Time) ([]domain.RankObservation, error) {
	if f.load {
		return nil, errors.New("turso unavailable")
	}
	return nil, nil
}

// TestRunSnapshot_RankHistoryFailuresDoNotFailExport (#29): history
// problems publish the snapshot without trends and report a warning.
func TestRunSnapshot_RankHistoryFailuresDoNotFailExport(t *testing.T) {
	pub := &countingSnapshotPublisher{}
	res := trendApp(t, failingRankHistory{load: true, save: true}, pub).RunSnapshot(context.Background(), trendExportAt)
	if len(res.Errors) > 0 || pub.calls != 1 || !res.PubResult.Committed {
		t.Fatalf("export failed: %v (publishes %d)", res.Errors, pub.calls)
	}
	if res.Trends.Recorded || res.Trends.Trended != 0 || len(res.Trends.Warnings) != 2 {
		t.Fatalf("trends = %+v; want two warnings, nothing recorded", res.Trends)
	}
	for _, w := range res.Trends.Warnings {
		if !strings.Contains(w.Error(), "ranking history") {
			t.Errorf("warning %q does not name the ranking history", w)
		}
	}
}

type failingSnapshotPublisher struct{}

func (failingSnapshotPublisher) Publish(context.Context, domain.Snapshot) (domain.PublicationResult, error) {
	return domain.PublicationResult{}, errors.New("disk full")
}

// TestRunSnapshot_FailedPublishIsNotRecorded (#29): a ranking that never
// reached the site never becomes trend history.
func TestRunSnapshot_FailedPublishIsNotRecorded(t *testing.T) {
	store := storage.NewMemoryRankHistory()
	res := trendApp(t, store, failingSnapshotPublisher{}).RunSnapshot(context.Background(), trendExportAt)
	if len(res.Errors) == 0 {
		t.Fatal("want publish error")
	}
	if res.Trends.Recorded || store.Len() != 0 {
		t.Errorf("failed publish recorded history: %+v, stored %d", res.Trends, store.Len())
	}
}

// TestRunSnapshot_NoRankHistory (#29): without a store the snapshot has no
// trends and the step reports disabled.
func TestRunSnapshot_NoRankHistory(t *testing.T) {
	res := trendApp(t, nil, &countingSnapshotPublisher{}).RunSnapshot(context.Background(), trendExportAt)
	if len(res.Errors) > 0 || res.Trends.Enabled || res.Trends.Recorded {
		t.Fatalf("errors %v, trends %+v", res.Errors, res.Trends)
	}
}
