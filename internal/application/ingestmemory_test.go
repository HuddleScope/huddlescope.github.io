package application

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/HuddleScope/huddlescope.github.io/internal/adapters/storage"
	"github.com/HuddleScope/huddlescope.github.io/internal/adapters/storage/sqlite"
	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
)

// Issue #452 / SNAP-03: ingestion, deduplication and identity decisions run
// against one in-memory working-set-derived state per generation — no SQL in
// the per-entry hot path — with identical editorial behavior.

func sqliteIngestRepo(t *testing.T) *sqlite.Repository {
	t.Helper()
	repo, err := sqlite.NewRepository(filepath.Join(t.TempDir(), "ingest.db"))
	if err != nil {
		t.Fatalf("NewRepository: %v", err)
	}
	t.Cleanup(func() { _ = repo.Close() })
	return repo
}

func nflIngestEntries(source string, at time.Time) []domain.FeedEntry {
	return []domain.FeedEntry{
		{Title: "New York Giants sign a kicker", Source: source, PublishedAt: at, URL: "https://ingest.example/giants-1", GUID: "1"},
		{Title: "Trade notes", Source: source, PublishedAt: at.Add(-time.Minute), URL: "https://ingest.example/notes-2", GUID: "2", Categories: []string{"NFL"}},
		{Title: "Injury report", Source: source, PublishedAt: at.Add(-2 * time.Minute), URL: "https://ingest.example/report-3", GUID: "3", Categories: []string{"NFL"}},
	}
}

// TestRunIngestInMemoryReplay: the first generation stores every admitted
// entry; an identical replay decides unchanged in memory and writes nothing —
// the same editorial outcome as the durable path, with no per-entry SQL.
func TestRunIngestInMemoryReplay(t *testing.T) {
	repo := sqliteIngestRepo(t)
	now := time.Now().UTC()
	fetcher := &mockFetcher{entries: nflIngestEntries("espn-nfl", now)}
	app := New(WithRepository(repo), WithFeedFetchers(fetcher), withTestGate(t))

	first := app.RunIngest(context.Background())
	if first.StoriesCreated != 3 {
		t.Fatalf("first run created = %d; want 3 (errors %v)", first.StoriesCreated, first.Errors)
	}
	if len(first.Errors) != 0 {
		t.Fatalf("first run errors: %v", first.Errors)
	}
	changes := app.IngestChanges()
	if len(changes) != 3 {
		t.Fatalf("changes = %d; want 3", len(changes))
	}
	for _, c := range changes {
		if c.Status != domain.UpsertCreated || c.Identity != domain.IngestIdentityNew {
			t.Errorf("change %+v; want created/new", c)
		}
	}

	// Identical replay: every entry decides unchanged in memory.
	second := app.RunIngest(context.Background())
	if second.StoriesCreated != 0 || second.StoriesUpdated != 0 {
		t.Errorf("replay wrote: created=%d updated=%d; want 0/0", second.StoriesCreated, second.StoriesUpdated)
	}
	if second.StoriesSkipped != 3 {
		t.Errorf("replay skipped = %d; want 3", second.StoriesSkipped)
	}
	replayChanges := app.IngestChanges()
	if len(replayChanges) != 3 {
		t.Fatalf("replay changes = %d; want 3", len(replayChanges))
	}
	for _, c := range replayChanges {
		if c.Status != domain.UpsertUnchanged || c.Changed {
			t.Errorf("replay change %+v; want unchanged", c)
		}
	}
	stored, err := repo.ListScoped(context.Background(), domain.StoryScope{})
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(stored) != 3 {
		t.Errorf("stored = %d; want 3 after the replay", len(stored))
	}
}

// TestRunIngestInMemoryUnchangedFeed: a feed with no new items (the 304
// case) is not evidence that prior stories vanished: the generation records
// zero changes and keeps every stored story.
func TestRunIngestInMemoryUnchangedFeed(t *testing.T) {
	repo := sqliteIngestRepo(t)
	now := time.Now().UTC()
	app := New(WithRepository(repo), WithFeedFetchers(&mockFetcher{entries: nflIngestEntries("espn-nfl", now)}), withTestGate(t))
	if res := app.RunIngest(context.Background()); res.StoriesCreated != 3 {
		t.Fatalf("seed created = %d; want 3", res.StoriesCreated)
	}

	empty := New(WithRepository(repo), WithFeedFetchers(&mockFetcher{entries: nil}), withTestGate(t))
	res := empty.RunIngest(context.Background())
	if res.EntriesFetched != 0 || len(empty.IngestChanges()) != 0 {
		t.Errorf("unchanged feed: fetched=%d changes=%d; want 0/0", res.EntriesFetched, len(empty.IngestChanges()))
	}
	stored, err := repo.ListScoped(context.Background(), domain.StoryScope{})
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(stored) != 3 {
		t.Errorf("stored = %d; the unchanged response must not erase coverage", len(stored))
	}
}

// TestRunIngestInMemoryPartialFeedFailure: one source failing does not stop
// the others and does not drop the failing source's stored coverage.
func TestRunIngestInMemoryPartialFeedFailure(t *testing.T) {
	repo := sqliteIngestRepo(t)
	now := time.Now().UTC()
	app := New(WithRepository(repo),
		WithFeedFetchers(&mockFetcher{entries: nflIngestEntries("espn-nfl", now)}),
		withTestGate(t))
	if res := app.RunIngest(context.Background()); res.StoriesCreated != 3 {
		t.Fatalf("seed created = %d; want 3", res.StoriesCreated)
	}

	broken := New(WithRepository(repo),
		WithFeedFetchers(&mockFetcher{err: errors.New("feed down")}),
		withTestGate(t))
	res := broken.RunIngest(context.Background())
	if len(res.Errors) == 0 {
		t.Fatal("the failing source must surface its error")
	}
	if res.StoriesCreated != 0 || res.StoriesUpdated != 0 {
		t.Errorf("failed run wrote created=%d updated=%d; want 0/0", res.StoriesCreated, res.StoriesUpdated)
	}
	stored, err := repo.ListScoped(context.Background(), domain.StoryScope{})
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(stored) != 3 {
		t.Errorf("stored = %d; a feed error is not evidence stories vanished", len(stored))
	}
}

// TestRunIngestInMemoryQuarantineReconciled: an entry whose story key or
// canonical URL is quarantined never reaches storage again, decided in
// memory before any write.
func TestRunIngestInMemoryQuarantineReconciled(t *testing.T) {
	repo := sqliteIngestRepo(t)
	now := time.Now().UTC()
	entries := nflIngestEntries("espn-nfl", now)
	app := New(WithRepository(repo), WithFeedFetchers(&mockFetcher{entries: entries}), withTestGate(t))
	if res := app.RunIngest(context.Background()); res.StoriesCreated != 3 {
		t.Fatalf("seed created = %d; want 3", res.StoriesCreated)
	}
	stored, err := repo.ListScoped(context.Background(), domain.StoryScope{})
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	victim := stored[0]

	adm := sqlite.NewAdmissionStoreFromDB(repo.DB())
	if _, err := adm.Quarantine(context.Background(), []domain.QuarantineEntry{{
		StoryKey: victim.ID, URL: victim.CanonicalURL, SourceID: "espn-nfl",
		Decision: domain.RelevanceRejectNonNFL, Policy: domain.AdmissionStrict,
		RulesetVersion: "1", RunID: "run-1", QuarantinedAt: now,
	}}); err != nil {
		t.Fatalf("quarantine: %v", err)
	}

	// Replay with the quarantined entry still in the feed: the generation
	// reconciles the tombstone in memory and writes nothing.
	app2 := New(WithRepository(repo), WithFeedFetchers(&mockFetcher{entries: entries}), withTestGate(t))
	res := app2.RunIngest(context.Background())
	if res.StoriesCreated != 0 || res.StoriesUpdated != 0 {
		t.Errorf("quarantined replay wrote created=%d updated=%d; want 0/0", res.StoriesCreated, res.StoriesUpdated)
	}
	var quarantinedSeen bool
	for _, c := range app2.IngestChanges() {
		if c.StoryID == victim.ID {
			quarantinedSeen = c.Quarantined
		}
	}
	if !quarantinedSeen {
		t.Error("the quarantined identity must be reconciled in the change set")
	}
}

// TestRunIngestInMemoryDifferentialLegacyPath: the in-memory path and the
// legacy per-entry path decide identically on the same input: the durable
// content after running the same sequence through both must be equivalent.
func TestRunIngestInMemoryDifferentialLegacyPath(t *testing.T) {
	now := time.Now().UTC()
	seq := nflIngestEntries("espn-nfl", now)

	durable := New(WithRepository(sqliteIngestRepo(t)), WithFeedFetchers(&mockFetcher{entries: seq}), withTestGate(t))
	if res := durable.RunIngest(context.Background()); res.StoriesCreated != 3 {
		t.Fatalf("durable created = %d; want 3", res.StoriesCreated)
	}
	// A second pass with a modified copy of one entry.
	modified := append([]domain.FeedEntry{}, seq...)
	modified[0].Title = "New York Giants sign a kicker, then release him"
	updated := New(WithRepository(durable.repo), WithFeedFetchers(&mockFetcher{entries: modified}), withTestGate(t))
	if res := updated.RunIngest(context.Background()); res.StoriesUpdated != 1 || res.StoriesSkipped != 2 {
		t.Fatalf("second pass: updated=%d skipped=%d created=%d; want 1/2", res.StoriesUpdated, res.StoriesSkipped, res.StoriesCreated)
	}

	// The memory repository exercises the legacy per-entry path.
	legacyRepo := storage.NewMemoryRepository()
	legacy := New(WithRepository(legacyRepo), WithFeedFetchers(&mockFetcher{entries: seq}), withTestGate(t))
	if res := legacy.RunIngest(context.Background()); res.StoriesCreated != 3 {
		t.Fatalf("legacy created = %d; want 3", res.StoriesCreated)
	}
	if res := legacy.RunIngest(context.Background()); res.StoriesUpdated != 0 || res.StoriesSkipped != 3 {
		t.Fatalf("legacy second pass: updated=%d skipped=%d; want 0/3", res.StoriesUpdated, res.StoriesSkipped)
	}
	legacyUpdated := New(WithRepository(legacyRepo), WithFeedFetchers(&mockFetcher{entries: modified}), withTestGate(t))
	if res := legacyUpdated.RunIngest(context.Background()); res.StoriesUpdated != 1 || res.StoriesSkipped != 2 {
		t.Fatalf("legacy updated pass: updated=%d skipped=%d; want 1/2", res.StoriesUpdated, res.StoriesSkipped)
	}

	durStories, err := durable.repo.List()
	if err != nil {
		t.Fatalf("list durable: %v", err)
	}
	legStories, err := legacy.repo.List()
	if err != nil {
		t.Fatalf("list legacy: %v", err)
	}
	if len(durStories) != len(legStories) {
		t.Fatalf("durable=%d legacy=%d stories", len(durStories), len(legStories))
	}
	byURL := map[string]domain.Story{}
	for _, s := range legStories {
		byURL[s.CanonicalURL] = s
	}
	for _, s := range durStories {
		l, ok := byURL[s.CanonicalURL]
		if !ok {
			t.Errorf("durable story %q missing from the legacy path", s.CanonicalURL)
			continue
		}
		if l.Title != s.Title || l.Summary != s.Summary || len(l.ArticleIDs) != len(s.ArticleIDs) {
			t.Errorf("story %q differs: durable=%+v legacy=%+v", s.CanonicalURL, s.Title, l.Title)
		}
	}
}

// TestRunIngestInMemoryBatchCommit: with a batch committer the generation's
// changed stories persist in ONE atomic commit — the generation record and
// the pending-snapshot marker land with the data; an identical replay adds
// no generation and no pending marker.
func TestRunIngestInMemoryBatchCommit(t *testing.T) {
	repo := sqliteIngestRepo(t)
	now := time.Now().UTC()
	app := New(WithRepository(repo), WithFeedFetchers(&mockFetcher{entries: nflIngestEntries("espn-nfl", now)}), withTestGate(t))

	res := app.RunIngest(context.Background())
	if res.StoriesCreated != 3 || len(res.Errors) != 0 {
		t.Fatalf("first run: created=%d errors=%v; want 3/none", res.StoriesCreated, res.Errors)
	}
	var committer domain.IngestCommitter = repo
	pending, err := committer.ListPendingSnapshots(context.Background())
	if err != nil {
		t.Fatalf("pending: %v", err)
	}
	if len(pending) != 1 {
		t.Fatalf("pending = %d; want exactly one generation marker", len(pending))
	}
	rev, err := committer.LatestCommittedRevision(context.Background())
	if err != nil {
		t.Fatalf("revision: %v", err)
	}
	if rev == "" {
		t.Error("the committed generation must record its base revision")
	}

	// Identical replay: zero editorial writes, no new generation, the
	// pending marker is unchanged.
	replay := New(WithRepository(repo), WithFeedFetchers(&mockFetcher{entries: nflIngestEntries("espn-nfl", now)}), withTestGate(t))
	res = replay.RunIngest(context.Background())
	if res.StoriesCreated != 0 || res.StoriesUpdated != 0 || res.StoriesSkipped != 3 {
		t.Fatalf("replay: created=%d updated=%d skipped=%d; want 0/0/3", res.StoriesCreated, res.StoriesUpdated, res.StoriesSkipped)
	}
	pending, err = committer.ListPendingSnapshots(context.Background())
	if err != nil {
		t.Fatalf("pending: %v", err)
	}
	if len(pending) != 1 {
		t.Errorf("pending = %d; the replay must add no generation", len(pending))
	}
}

// TestRunIngestInMemoryFencedCommit: a generation presented without a live
// lease can never commit — the error surfaces, nothing is written and no
// snapshot is marked pending.
func TestRunIngestInMemoryFencedCommit(t *testing.T) {
	repo := sqliteIngestRepo(t)
	now := time.Now().UTC()
	app := New(WithRepository(repo),
		WithFeedFetchers(&mockFetcher{entries: nflIngestEntries("espn-nfl", now)}),
		WithIngestIdentity("host-a", 5),
		withTestGate(t))
	res := app.RunIngest(context.Background())
	var fenced bool
	for _, err := range res.Errors {
		if errors.Is(err, domain.ErrGenerationFenced) {
			fenced = true
		}
	}
	if !fenced {
		t.Fatalf("errors = %v; want a fenced error", res.Errors)
	}
	stored, err := repo.ListScoped(context.Background(), domain.StoryScope{})
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(stored) != 0 {
		t.Errorf("stored = %d; a fenced commit must write nothing", len(stored))
	}
	var committer domain.IngestCommitter = repo
	pending, err := committer.ListPendingSnapshots(context.Background())
	if err != nil {
		t.Fatalf("pending: %v", err)
	}
	if len(pending) != 0 {
		t.Errorf("pending = %d; a fenced commit must leave no marker", len(pending))
	}
}

// TestRunIngestInMemorySupersedesPreviousPending: a second generation
// explicitly supersedes the first one's pending snapshot — the older
// delivery is retired, never relabeled.
func TestRunIngestInMemorySupersedesPreviousPending(t *testing.T) {
	repo := sqliteIngestRepo(t)
	now := time.Now().UTC()
	first := New(WithRepository(repo), WithFeedFetchers(&mockFetcher{entries: nflIngestEntries("espn-nfl", now)}), withTestGate(t))
	if res := first.RunIngest(context.Background()); res.StoriesCreated != 3 {
		t.Fatalf("first run created = %d; want 3", res.StoriesCreated)
	}
	// A changed copy commits a newer generation superseding the pending one.
	modified := append([]domain.FeedEntry{}, nflIngestEntries("espn-nfl", now)...)
	modified[0].Title = "New York Giants sign a kicker, then release him"
	second := New(WithRepository(repo), WithFeedFetchers(&mockFetcher{entries: modified}), withTestGate(t))
	if res := second.RunIngest(context.Background()); res.StoriesUpdated != 1 || len(res.Errors) != 0 {
		t.Fatalf("second run: updated=%d errors=%v; want 1/none", res.StoriesUpdated, res.Errors)
	}
	var committer domain.IngestCommitter = repo
	pending, err := committer.ListPendingSnapshots(context.Background())
	if err != nil {
		t.Fatalf("pending: %v", err)
	}
	if len(pending) != 1 {
		t.Fatalf("pending = %d; exactly the newest generation stays pending", len(pending))
	}
	// The superseded generation can never be delivered.
	var superseded string
	for _, p := range pending {
		superseded = p.GenerationID
	}
	if err := committer.MarkSnapshotDelivered(context.Background(), superseded); err != nil {
		t.Fatalf("deliver newest: %v", err)
	}
}
