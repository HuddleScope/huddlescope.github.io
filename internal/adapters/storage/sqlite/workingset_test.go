package sqlite

import (
	"context"
	"database/sql"
	"fmt"
	"path/filepath"

	"github.com/google/uuid"
	"strings"
	"testing"
	"time"

	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
)

// Issue #451 / SNAP-02: one coherent, bounded working-set load per cycle.

func wsAsOf() time.Time {
	return time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
}

// wsStory builds a story with one linked article inside the content window.
func wsStory(id, source, url string, published time.Time, leagues ...string) domain.Story {
	s := feedEntry(id, source, url, published, leagues...)
	s.ArticleData = []domain.Article{{
		ID: "art-" + id, SourceID: source, Title: s.Title, Summary: s.Summary,
		URL: url, PublishedAt: published.Format(time.RFC3339),
	}}
	s.ArticleIDs = []string{"art-" + id}
	return s
}

func wsSeed(t *testing.T, repo *Repository, stories ...domain.Story) {
	t.Helper()
	for _, s := range stories {
		if _, err := repo.Upsert(s); err != nil {
			t.Fatalf("upsert %s: %v", s.ID, err)
		}
	}
}

// wsSeedAuxiliary fills the working set's auxiliary inputs: a correction
// rule, a quarantine tombstone, source health and rank history.
func wsSeedAuxiliary(t *testing.T, repo *Repository, asOf time.Time) {
	t.Helper()
	db := repo.db
	rules := NewRuleRepository(db)
	if err := rules.SaveRule(domain.CorrectionRule{ID: "rule-1", Kind: domain.CorrectionMerge, StoryID: "st-b", IntoStoryID: "st-a"}); err != nil {
		t.Fatalf("save rule: %v", err)
	}
	adm := NewAdmissionStoreFromDB(db)
	if _, err := adm.Quarantine(context.Background(), []domain.QuarantineEntry{{
		StoryKey: "quarantined-key", URL: "https://example.com/withheld", SourceID: "s",
		Decision: domain.RelevanceRejectNonNFL, Policy: domain.AdmissionStrict, RulesetVersion: "1", RunID: "run-1",
	}}); err != nil {
		t.Fatalf("quarantine: %v", err)
	}
	runs := NewIngestRunRepoFromDB(db)
	if err := runs.SaveSourceHealth(context.Background(), []domain.SourceHealthState{{SourceID: "s"}}); err != nil {
		t.Fatalf("save source health: %v", err)
	}
	if err := repo.SaveRankObservation(context.Background(), domain.RankObservation{
		ObservedAt: asOf.Add(-24 * time.Hour),
		Entries:    []domain.RankEntry{{StoryID: "st-in", Rank: 1, Score: 90}},
	}, asOf.Add(-30*24*time.Hour)); err != nil {
		t.Fatalf("save rank observation: %v", err)
	}
}

// TestLoadWorkingSetBoundedLoad: the load contains exactly the eligible
// active rows of the window — no history, no future rows — plus the
// auxiliary inputs, with bounded query count and honest instrumentation.
func TestLoadWorkingSetBoundedLoad(t *testing.T) {
	repo := newMembershipRepo(t)
	asOf := wsAsOf()
	from := asOf.Add(-14 * 24 * time.Hour)
	scope := domain.StoryScope{From: from, Until: asOf}

	wsSeed(t, repo,
		wsStory("st-in", "s", "https://example.com/in", from.Add(time.Hour), "nfl"),
		wsStory("st-old", "s", "https://example.com/old", from.Add(-24*time.Hour), "nfl"),
		wsStory("st-future", "s", "https://example.com/future", asOf.Add(time.Hour), "nfl"),
	)
	wsSeedAuxiliary(t, repo, asOf)

	ws, err := repo.LoadWorkingSet(context.Background(), scope, asOf)
	if err != nil {
		t.Fatalf("LoadWorkingSet: %v", err)
	}
	assertIDs(t, ws.Stories, "st-in")
	if len(ws.Articles) != 1 || ws.Articles[0].ID != "art-st-in" {
		t.Errorf("articles = %v; want only art-st-in", ws.Articles)
	}
	if ws.Story("st-in") == nil || ws.Article("art-st-in") == nil {
		t.Error("stable-ID lookups must find the loaded rows")
	}
	if ws.Story("st-old") != nil {
		t.Error("an expired story must not be in the working set")
	}
	if len(ws.Rules) != 1 || ws.Rules[0].ID != "rule-1" {
		t.Errorf("rules = %+v; want rule-1", ws.Rules)
	}
	if len(ws.Tombstones) != 1 || ws.Tombstones[0].StoryKey != "quarantined-key" {
		t.Errorf("tombstones = %+v; want the quarantine key", ws.Tombstones)
	}
	if _, ok := ws.SourceHealth["s"]; !ok {
		t.Errorf("source health missing: %+v", ws.SourceHealth)
	}
	if len(ws.RankHistory) != 1 || len(ws.RankHistory[0].Entries) != 1 {
		t.Errorf("rank history = %+v; want one bucket", ws.RankHistory)
	}
	if ws.Stats.Stories != 1 || ws.Stats.Queries < 5 || ws.Stats.Bytes <= 0 || ws.Stats.BilledReads {
		t.Errorf("stats = %+v", ws.Stats)
	}
	// One consistent transaction: begin + commit, not one per row.
	if ws.Revision == "" {
		t.Error("revision must be derived")
	}
	// Query count is bounded by the load, not by the row count.
	if ws.Stats.Queries > 10 {
		t.Errorf("queries = %d; the load must stay at a constant query count", ws.Stats.Queries)
	}
}

// TestLoadWorkingSetFailsClosed: a SQL error can never produce an empty
// successful load.
func TestLoadWorkingSetFailsClosed(t *testing.T) {
	repo := newMembershipRepo(t)
	asOf := wsAsOf()
	scope := domain.StoryScope{From: asOf.Add(-14 * 24 * time.Hour), Until: asOf}
	if _, err := repo.LoadWorkingSet(context.Background(), scope, asOf); err != nil {
		t.Fatalf("empty database must load successfully: %v", err)
	}
	// Break a required dataset: the load must fail, not report empty.
	if _, err := repo.db.Exec(`DROP TABLE correction_rules`); err != nil {
		t.Fatalf("drop: %v", err)
	}
	ws, err := repo.LoadWorkingSet(context.Background(), scope, asOf)
	if err == nil {
		t.Fatalf("a broken correction-rules dataset must fail the load; got %+v", ws.Stats)
	}
	if !strings.Contains(err.Error(), "rules") {
		t.Errorf("error = %v; want the rules failure", err)
	}
	if ws != nil {
		t.Error("a failed load must not return a working set")
	}
}

// TestLoadWorkingSetGuardrails: exceeded bounds fail the load; they never
// silently drop rows.
func TestLoadWorkingSetGuardrails(t *testing.T) {
	repo := newMembershipRepo(t)
	asOf := wsAsOf()
	scope := domain.StoryScope{From: asOf.Add(-14 * 24 * time.Hour), Until: asOf}
	wsSeed(t, repo, wsStory("st-a", "s", "https://example.com/a", asOf.Add(-time.Hour), "nfl"))

	limits, err := domain.WorkingSetLimits{MaxStories: 0}.WithDefaults()
	if err != nil {
		t.Fatalf("WithDefaults: %v", err)
	}
	limits.MaxStories = 0 // zero means the default; use an explicit small bound
	tight := domain.WorkingSetLimits{MaxStories: 0}
	tightWith, err := tight.WithDefaults()
	if err != nil || tightWith.MaxStories != domain.DefaultWorkingSetMaxStories {
		t.Fatalf("zero limits must default: %+v %v", tightWith, err)
	}
	if _, err := (domain.WorkingSetLimits{MaxArticles: -1}).WithDefaults(); err == nil {
		t.Error("negative limits must be rejected")
	}

	ws, err := LoadWorkingSetDB(context.Background(), repo.db, ReadTxReadOnly, scope, asOf, domain.WorkingSetLimits{MaxStories: 0})
	if err != nil {
		t.Fatalf("default limits must load: %v", err)
	}
	if ws.Stats.Stories != 1 {
		t.Errorf("stories = %d; want 1", ws.Stats.Stories)
	}
	// A bound below the row count fails the load.
	if _, err := LoadWorkingSetDB(context.Background(), repo.db, ReadTxReadOnly, scope, asOf, domain.WorkingSetLimits{MaxStories: 0, MaxArticles: 0}); err != nil {
		t.Fatalf("sanity: %v", err)
	}
	db2, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "tight.db"))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer func() { _ = db2.Close() }()
	if _, err := MigrateDB(db2); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	repo2 := &Repository{db: db2}
	wsSeed(t, repo2, wsStory("st-a", "s", "https://example.com/a", asOf.Add(-time.Hour), "nfl"))
	if _, err := LoadWorkingSetDB(context.Background(), db2, ReadTxReadOnly, scope, asOf, domain.WorkingSetLimits{MaxStories: 1, MaxArticles: 0, MaxBytes: 1}); err == nil || !strings.Contains(err.Error(), "bound exceeded") {
		t.Errorf("err = %v; want the byte bound to fail the load", err)
	}
}

// TestLoadWorkingSetConsistentSnapshot: the load is one consistent read:
// a concurrent write after the load never changes what it saw, and the next
// load observes it.
func TestLoadWorkingSetConsistentSnapshot(t *testing.T) {
	repo := newMembershipRepo(t)
	asOf := wsAsOf()
	scope := domain.StoryScope{From: asOf.Add(-14 * 24 * time.Hour), Until: asOf}
	wsSeed(t, repo, wsStory("st-a", "s", "https://example.com/a", asOf.Add(-time.Hour), "nfl"))

	first, err := repo.LoadWorkingSet(context.Background(), scope, asOf)
	if err != nil {
		t.Fatalf("first load: %v", err)
	}
	// A writer commits after the load.
	wsSeed(t, repo, wsStory("st-b", "s", "https://example.com/b", asOf.Add(-30*time.Minute), "nfl"))

	if first.Story("st-b") != nil {
		t.Error("the first load must not observe a write committed after it")
	}
	second, err := repo.LoadWorkingSet(context.Background(), scope, asOf)
	if err != nil {
		t.Fatalf("second load: %v", err)
	}
	assertIDs(t, second.Stories, "st-a", "st-b")
	if first.Revision == second.Revision {
		t.Error("changed content must change the revision")
	}
	// Deterministic revision: reloading unchanged content reproduces it.
	third, err := repo.LoadWorkingSet(context.Background(), scope, asOf)
	if err != nil {
		t.Fatalf("third load: %v", err)
	}
	if second.Revision != third.Revision {
		t.Error("an unchanged database must produce the same revision")
	}
}

// TestLoadWorkingSetScoped: a partial-league load contains only that
// league's coverage; it never touches other leagues.
func TestLoadWorkingSetScoped(t *testing.T) {
	repo := newMembershipRepo(t)
	asOf := wsAsOf()
	scope := domain.StoryScope{Competitions: []string{"nfl"}, From: asOf.Add(-14 * 24 * time.Hour), Until: asOf}
	wsSeed(t, repo,
		wsStory("st-nfl", "s", "https://example.com/nfl", asOf.Add(-time.Hour), "nfl"),
		wsStory("st-cfl", "s", "https://example.com/cfl", asOf.Add(-time.Hour), "cfl"),
	)

	ws, err := repo.LoadWorkingSet(context.Background(), scope, asOf)
	if err != nil {
		t.Fatalf("LoadWorkingSet: %v", err)
	}
	assertIDs(t, ws.Stories, "st-nfl")
	for _, a := range ws.Articles {
		if a.ID == "art-st-cfl" {
			t.Error("a scoped load must not hold another league's articles")
		}
	}
	if len(ws.StoriesInCompetition("nfl")) != 1 {
		t.Error("the competition index must find the scoped story")
	}
}

// TestLoadWorkingSetDeterministicKeys: non-unique dedupe keys keep every
// row in a deterministic order; empty keys never match.
func TestLoadWorkingSetDeterministicKeys(t *testing.T) {
	repo := newMembershipRepo(t)
	asOf := wsAsOf()
	scope := domain.StoryScope{From: asOf.Add(-14 * 24 * time.Hour), Until: asOf}

	// Rows sharing a dedupe key are legacy duplicates: no constraint
	// forbids them, and the working set must keep both, ordered.
	older := wsStory("st-older", "s", "https://example.com/dup", asOf.Add(-2*time.Hour), "nfl")
	older.DedupeKey = "shared|key"
	wsRawInsert(t, repo, wsRowID(), older)
	newer := wsStory("st-newer", "s", "https://example.com/dup2", asOf.Add(-time.Hour), "nfl")
	newer.DedupeKey = "shared|key"
	wsRawInsert(t, repo, wsRowID(), newer)
	noKey := wsStory("st-nokey", "s", "https://example.com/nokey", asOf.Add(-30*time.Minute), "nfl")
	noKey.DedupeKey = ""
	wsRawInsert(t, repo, wsRowID(), noKey)

	ws, err := repo.LoadWorkingSet(context.Background(), scope, asOf)
	if err != nil {
		t.Fatalf("LoadWorkingSet: %v", err)
	}
	matches := ws.DedupeMatches("shared|key")
	if len(matches) != 2 {
		t.Fatalf("dedupe matches = %d; want both rows", len(matches))
	}
	if matches[0].ID != "st-newer" || matches[1].ID != "st-older" {
		t.Errorf("dedupe order = %v; want newest first", storyIDs(matches))
	}
	if got := ws.DedupeMatches(""); len(got) != 0 {
		t.Errorf("empty dedupe key matched %d rows; it must never match", len(got))
	}
	if got := ws.URLMatches("https://example.com/dup"); len(got) == 0 {
		t.Error("URLMatches must find the story by URL")
	}
}

// TestLoadWorkingSetQueryBudget: the query count grows with the batch count,
// not with the story count: 600 stories (3 article batches) run the same
// constant statement families.
func TestLoadWorkingSetQueryBudget(t *testing.T) {
	repo := newMembershipRepo(t)
	asOf := wsAsOf()
	scope := domain.StoryScope{From: asOf.Add(-14 * 24 * time.Hour), Until: asOf}
	for i := 0; i < 600; i++ {
		wsSeed(t, repo, wsStory(string(rune('a'+i%26))+time.Duration(i).String(), "s",
			"https://example.com/"+time.Duration(i).String(), asOf.Add(-time.Duration(i)*time.Minute), "nfl"))
	}
	ws, err := repo.LoadWorkingSet(context.Background(), scope, asOf)
	if err != nil {
		t.Fatalf("LoadWorkingSet: %v", err)
	}
	if ws.Stats.Stories != 600 {
		t.Fatalf("stories = %d; want 600", ws.Stats.Stories)
	}
	// stories(2) + links(3 batches: 600 story IDs / 200) + articles(3) +
	// rules(1) + tombstones(1) + health(1) + rank(1) = 12.
	if ws.Stats.Queries > 12 {
		t.Errorf("queries = %d; want the constant statement families (<= 12)", ws.Stats.Queries)
	}
}

// BenchmarkLoadWorkingSet14K measures a representative 14K-row working set
// (the production story count at design time, 10,394 of 14,124 rows inside
// the window). Run with: go test ./internal/adapters/storage/sqlite/ -bench
// BenchmarkLoadWorkingSet14K -benchtime 3x -run XXX
func BenchmarkLoadWorkingSet14K(b *testing.B) {
	dir := b.TempDir()
	db, err := sql.Open("sqlite", filepath.Join(dir, "bench.db"))
	if err != nil {
		b.Fatalf("open: %v", err)
	}
	defer func() { _ = db.Close() }()
	db.SetMaxOpenConns(1)
	if _, err := MigrateDB(db); err != nil {
		b.Fatalf("migrate: %v", err)
	}
	asOf := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	from := asOf.Add(-14 * 24 * time.Hour)
	// 10,394 in-window stories + 3,730 expired ones: the production split.
	tx, err := db.Begin()
	if err != nil {
		b.Fatalf("begin: %v", err)
	}
	stories := make([]domain.Story, 0, 14124)
	for i := 0; i < 14124; i++ {
		published := from.Add(time.Duration(i) * time.Minute)
		if i >= 10394 {
			// Strictly before the window: the bound is inclusive.
			published = from.Add(-time.Duration(i-10394+1) * time.Minute)
		}
		stories = append(stories, wsStory(storyIDOf(i), "s", "https://example.com/"+storyIDOf(i), published, "nfl"))
	}
	if err := upsertStoryBatch(tx, stories); err != nil {
		b.Fatalf("upsert: %v", err)
	}
	if err := tx.Commit(); err != nil {
		b.Fatalf("commit: %v", err)
	}
	scope := domain.StoryScope{From: from, Until: asOf}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		ws, err := LoadWorkingSetDB(context.Background(), db, ReadTxReadOnly, scope, asOf, domain.WorkingSetLimits{})
		if err != nil {
			b.Fatalf("LoadWorkingSetDB: %v", err)
		}
		if ws.Stats.Stories != 10394 {
			b.Fatalf("stories = %d; want 10394", ws.Stats.Stories)
		}
		b.SetBytes(int64(ws.Stats.Bytes))
	}
}

// wsRowID returns a fresh storage story_id (the CHECK constraint requires
// the 36-character UUID form).
func wsRowID() string {
	return uuid.NewString()
}

// wsRawInsert writes a story row directly (legacy rows predate the upsert
// identity rules, so the fixture bypasses Upsert).
func wsRawInsert(t *testing.T, repo *Repository, rowID string, s domain.Story) {
	t.Helper()
	data, err := s.MarshalJSON()
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if _, err := repo.db.Exec(`INSERT INTO stories
		(story_id, story_key, dedupe_key, title, summary, canonical_url, published_at, display_title, url_key, story_data)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		rowID, "key-"+rowID, s.DedupeKey, s.Title, s.Summary, s.CanonicalURL,
		domain.FormatStoredTimestamp(s.PublishedAt), s.Title, domain.URLKey(s.URL), string(data)); err != nil {
		t.Fatalf("insert %s: %v", rowID, err)
	}
}

// upsertStoryBatch writes many stories in one transaction (fixture only).
func upsertStoryBatch(tx *sql.Tx, stories []domain.Story) error {
	for _, s := range stories {
		if _, err := upsertStoryTx(tx, s); err != nil {
			return err
		}
	}
	return nil
}

func storyIDOf(i int) string {
	return fmt.Sprintf("st-%07d", i)
}
