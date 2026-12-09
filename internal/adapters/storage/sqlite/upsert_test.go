package sqlite

// Behaviour of the consolidated upserts (issue #429 / DB-PERF-05): identity
// resolution (missing, blank and duplicate dedupe keys, cross-league URL
// identity), no-op suppression, precise metadata/membership/link changes,
// repair of missing derived rows, atomicity and concurrent retries.

import (
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"sort"
	"sync"
	"testing"
	"time"

	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
)

// counted runs fn while recording statements and returns the counter's
// state (a copy) afterwards.
func counted(t *testing.T, c *stmtCounter, fn func()) workloadRow {
	t.Helper()
	return measure(t, c, "", 1, func() error { fn(); return nil })
}

func mustUpsert(t *testing.T, db *sql.DB, s domain.Story) domain.UpsertStatus {
	t.Helper()
	st, err := Upsert(db, s)
	if err != nil {
		t.Fatalf("Upsert(%s): %v", s.ID, err)
	}
	return st
}

func storyRowCount(t *testing.T, db *sql.DB) int {
	t.Helper()
	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM stories`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func indexRows(t *testing.T, db *sql.DB, storyKey string) []string {
	t.Helper()
	rows, err := db.Query(`SELECT sc.competition_id || ':' || sc.role FROM story_competitions sc
		JOIN stories s ON s.story_id = sc.story_id WHERE s.story_key = ? ORDER BY 1`, storyKey)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var v string
		if err := rows.Scan(&v); err != nil {
			t.Fatal(err)
		}
		out = append(out, v)
	}
	return out
}

func linkedArticles(t *testing.T, db *sql.DB, storyKey string) []string {
	t.Helper()
	rows, err := db.Query(`SELECT sa.article_id FROM story_articles sa
		JOIN stories s ON s.story_id = sa.story_id WHERE s.story_key = ? ORDER BY 1`, storyKey)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var v string
		if err := rows.Scan(&v); err != nil {
			t.Fatal(err)
		}
		out = append(out, v)
	}
	return out
}

func storedPayload(t *testing.T, db *sql.DB, storyKey string) domain.Story {
	t.Helper()
	var data string
	if err := db.QueryRow(`SELECT story_data FROM stories WHERE story_key = ?`, storyKey).Scan(&data); err != nil {
		t.Fatalf("story %s: %v", storyKey, err)
	}
	var s domain.Story
	if err := s.UnmarshalJSON([]byte(data)); err != nil {
		t.Fatal(err)
	}
	return s
}

// TestUpsert_IdenticalReplayWritesNothing: a replayed feed entry and a
// replayed group (fresh run stamps) leave every table untouched.
func TestUpsert_IdenticalReplayWritesNothing(t *testing.T) {
	db, c := openCountingDB(t)
	entry := workloadEntry(1, "")
	group := workloadGroup(0, workloadBase)
	for i := 0; i < 3; i++ {
		mustUpsert(t, db, workloadEntry(i, ""))
	}
	mustUpsert(t, db, group)

	var statuses []domain.UpsertStatus
	r := counted(t, c, func() {
		statuses = append(statuses, mustUpsert(t, db, entry))
		statuses = append(statuses, mustUpsert(t, db, workloadGroup(0, workloadBase.Add(time.Hour))))
	})
	if r.writes() != 0 || r.affected != 0 {
		t.Errorf("replay wrote %d statements (%d rows); want none", r.writes(), r.affected)
	}
	for _, st := range statuses {
		if st != domain.UpsertUnchanged {
			t.Errorf("replay status = %v; want unchanged", st)
		}
	}
	// First-seen of the group is the first run's, not the replay's.
	if got := storedPayload(t, db, group.ID).FirstSeenAt; !got.Equal(workloadBase) {
		t.Errorf("group first-seen = %v; want %v", got, workloadBase)
	}
}

// TestUpsert_BlankDedupeKeyIsNotAnIdentity: grouped stories carry an empty
// dedupe key. A new group must be inserted, never merged into (and
// overwriting) every stored group, as the former dedupe probe did.
func TestUpsert_BlankDedupeKeyIsNotAnIdentity(t *testing.T) {
	db, _ := openCountingDB(t)
	for i := 0; i < 9; i++ {
		mustUpsert(t, db, workloadEntry(i, ""))
	}
	g0, g1, g2 := workloadGroup(0, workloadBase), workloadGroup(1, workloadBase), workloadGroup(2, workloadBase)
	for _, g := range []domain.Story{g0, g1, g2} {
		if st := mustUpsert(t, db, g); st != domain.UpsertCreated {
			t.Fatalf("group %s status = %v; want created", g.ID, st)
		}
	}
	if n := storyRowCount(t, db); n != 12 {
		t.Fatalf("stories = %d; want 9 entries + 3 groups", n)
	}
	for _, g := range []domain.Story{g0, g1, g2} {
		if got := storedPayload(t, db, g.ID).Title; got != g.Title {
			t.Errorf("group %s title = %q; want its own %q", g.ID, got, g.Title)
		}
		if got := linkedArticles(t, db, g.ID); !reflect.DeepEqual(got, g.ArticleIDs) {
			t.Errorf("group %s links = %v; want %v", g.ID, got, g.ArticleIDs)
		}
	}
	// A whitespace-only key is blank too.
	odd := workloadEntry(50, "")
	odd.DedupeKey = "  "
	if st := mustUpsert(t, db, odd); st != domain.UpsertCreated {
		t.Errorf("blank-key entry status = %v; want created", st)
	}
}

// TestUpsert_MissingKeysInsert: neither key matching inserts one row.
func TestUpsert_MissingKeysInsert(t *testing.T) {
	db, c := openCountingDB(t)
	s := workloadEntry(5, "") // espn-nfl
	var st domain.UpsertStatus
	r := counted(t, c, func() { st = mustUpsert(t, db, s) })
	if st != domain.UpsertCreated || storyRowCount(t, db) != 1 {
		t.Fatalf("status %v, %d rows; want created, 1 row", st, storyRowCount(t, db))
	}
	if r.dedupe != 1 || r.updates != 0 || r.deletes != 0 {
		t.Errorf("insert: %d dedupe lookups, %d updates, %d deletes; want 1, 0, 0", r.dedupe, r.updates, r.deletes)
	}
	if got := indexRows(t, db, s.ID); !reflect.DeepEqual(got, []string{"nfl:primary"}) {
		t.Errorf("index = %v", got)
	}
}

// insertDuplicate stores a second row carrying dup's dedupe key under its
// own story_key, as rows written before any de-duplication may.
func insertDuplicate(t *testing.T, db *sql.DB, dup domain.Story, firstSeen string) {
	t.Helper()
	data, _ := dup.MarshalJSON()
	if _, err := db.Exec(`INSERT INTO stories (story_id, story_key, title, summary, published_at, canonical_url, guid,
		story_data, dedupe_key, first_seen_at, display_title, url_key, membership_status)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 'assigned')`,
		fmt.Sprintf("00000000-0000-0000-0000-%012d", len(dup.ID)), dup.ID, dup.Title, dup.Summary,
		timestampToString(dup.PublishedAt), dup.CanonicalURL, dup.GUID, string(data), dup.DedupeKey,
		firstSeen, dup.Title, storyURLKey(dup)); err != nil {
		t.Fatal(err)
	}
}

// TestUpsert_DuplicateDedupeCandidates: legacy rows sharing a dedupe key are
// each updated by primary key on their own stored state (no row is picked
// arbitrarily, none loses its entities, byline or first-seen); links go to
// the earliest-seen row; nothing is inserted.
func TestUpsert_DuplicateDedupeCandidates(t *testing.T) {
	db, c := openCountingDB(t)
	a := workloadEntry(3, "")
	a.People = []domain.EntityRef{{Slug: "only-in-a", Name: "Only A"}}
	mustUpsert(t, db, a)
	b := a
	b.ID = "dup|b"
	b.People = []domain.EntityRef{{Slug: "only-in-b", Name: "Only B"}}
	b.Author = "Second Byline"
	insertDuplicate(t, db, b, "2020-01-01T00:00:00Z") // seen before a

	in := workloadEntry(3, " (edited)")
	in.ID = "dup|incoming"
	in.Author = ""
	in.People = nil
	in.ArticleIDs = []string{"art-1"}
	in.ArticleData = []domain.Article{{ID: "art-1", SourceID: in.Source, Title: "t", URL: "https://news.example/art-1",
		PublishedAt: "2026-12-08T00:00:00Z", FirstSeenAt: "2026-12-08T00:00:00Z"}}

	var st domain.UpsertStatus
	r := counted(t, c, func() { st = mustUpsert(t, db, in) })
	if st != domain.UpsertUpdated {
		t.Fatalf("status = %v; want updated", st)
	}
	if n := storyRowCount(t, db); n != 2 {
		t.Fatalf("stories = %d; want the 2 duplicates, nothing inserted", n)
	}
	if r.dedupe != 1 {
		t.Errorf("%d dedupe_key statements; want one lookup", r.dedupe)
	}
	for key, wantPerson := range map[string]string{a.ID: "only-in-a", b.ID: "only-in-b"} {
		got := storedPayload(t, db, key)
		if got.Summary != in.Summary {
			t.Errorf("%s summary = %q; want the incoming one", key, got.Summary)
		}
		if len(got.People) != 1 || got.People[0].Slug != wantPerson {
			t.Errorf("%s people = %+v; want its own %s kept", key, got.People, wantPerson)
		}
		if got := indexRows(t, db, key); len(got) != 1 {
			t.Errorf("%s index = %v; want synchronised", key, got)
		}
	}
	if got := storedPayload(t, db, b.ID).Author; got != "Second Byline" {
		t.Errorf("duplicate byline = %q; want kept", got)
	}
	var firstSeen string
	if err := db.QueryRow(`SELECT first_seen_at FROM stories WHERE story_key = ?`, b.ID).Scan(&firstSeen); err != nil || firstSeen != "2020-01-01T00:00:00Z" {
		t.Errorf("duplicate first_seen_at = %q, %v; want kept", firstSeen, err)
	}
	if got := linkedArticles(t, db, b.ID); !reflect.DeepEqual(got, []string{"art-1"}) {
		t.Errorf("earliest-seen duplicate links = %v; want [art-1]", got)
	}
	if got := linkedArticles(t, db, a.ID); got != nil {
		t.Errorf("later duplicate links = %v; want none", got)
	}
	// Deterministic and idempotent: the same copy again writes nothing.
	r = counted(t, c, func() { st = mustUpsert(t, db, in) })
	if st != domain.UpsertUnchanged || r.writes() != 0 {
		t.Errorf("replay: status %v, %d writes; want unchanged, none", st, r.writes())
	}
}

// TestUpsert_CrossLeagueCanonicalIdentity: two feeds of different leagues
// carrying one URL keep their own rows (distinct dedupe keys) sharing a URL
// identity; replays change neither row nor its league index.
func TestUpsert_CrossLeagueCanonicalIdentity(t *testing.T) {
	db, c := openCountingDB(t)
	at := time.Date(2026, 11, 2, 9, 0, 0, 0, time.UTC)
	nfl := feedEntry("x|nfl-feed", "nfl-feed", "https://www.news.example/story?utm_campaign=a", at, "nfl")
	cfl := feedEntry("x|cfl-feed", "cfl-feed", "https://news.example/story/", at.Add(time.Minute), "cfl")
	mustUpsert(t, db, nfl)
	mustUpsert(t, db, cfl)
	r := counted(t, c, func() {
		for i := 0; i < 2; i++ {
			if st := mustUpsert(t, db, nfl); st != domain.UpsertUnchanged {
				t.Errorf("nfl replay = %v", st)
			}
			if st := mustUpsert(t, db, cfl); st != domain.UpsertUnchanged {
				t.Errorf("cfl replay = %v", st)
			}
		}
	})
	if r.writes() != 0 {
		t.Errorf("cross-league replay wrote %d statements; want none", r.writes())
	}
	var keys []string
	rows, err := db.Query(`SELECT DISTINCT url_key FROM stories`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var k string
		_ = rows.Scan(&k)
		keys = append(keys, k)
	}
	_ = rows.Close()
	if len(keys) != 1 || storyRowCount(t, db) != 2 {
		t.Errorf("url keys %v over %d rows; want one identity over two rows", keys, storyRowCount(t, db))
	}
	if got := indexRows(t, db, nfl.ID); !reflect.DeepEqual(got, []string{"nfl:primary"}) {
		t.Errorf("nfl index = %v", got)
	}
	if got := indexRows(t, db, cfl.ID); !reflect.DeepEqual(got, []string{"cfl:primary"}) {
		t.Errorf("cfl index = %v", got)
	}
}

// TestUpsert_MetadataOnlyChange: a byline or admission-record change is one
// row update by primary key, and stored columns agree with story_data.
func TestUpsert_MetadataOnlyChange(t *testing.T) {
	db, c := openCountingDB(t)
	s := workloadEntry(2, "")
	s.Author = ""
	mustUpsert(t, db, s)

	withByline := s
	withByline.Author = "New Byline"
	var st domain.UpsertStatus
	r := counted(t, c, func() { st = mustUpsert(t, db, withByline) })
	if st != domain.UpsertUpdated || r.updates != 1 || r.inserts+r.deletes != 0 {
		t.Errorf("byline change: status %v, %d updates, %d inserts, %d deletes; want one update",
			st, r.updates, r.inserts, r.deletes)
	}
	if got := storedPayload(t, db, s.ID).Author; got != "New Byline" {
		t.Errorf("author = %q", got)
	}
	// A later copy without a byline keeps it (issue #340) and writes nothing.
	r = counted(t, c, func() { st = mustUpsert(t, db, s) })
	if st != domain.UpsertUnchanged || r.writes() != 0 {
		t.Errorf("byline-less replay: status %v, %d writes; want unchanged", st, r.writes())
	}

	retitled := withByline
	retitled.Title, retitled.DisplayTitle = "retitled story", "Retitled Story"
	mustUpsert(t, db, retitled)
	var title, display string
	if err := db.QueryRow(`SELECT title, display_title FROM stories WHERE story_key = ?`, s.ID).Scan(&title, &display); err != nil {
		t.Fatal(err)
	}
	if title != "retitled story" || display != "Retitled Story" {
		t.Errorf("columns title=%q display=%q; want them to agree with story_data", title, display)
	}
}

// TestUpsert_MembershipAdditionsAndRemovals: the league index changes by set
// difference: an added league is one insert, a removed one is one delete,
// and an untouched league row is never rewritten.
func TestUpsert_MembershipAdditionsAndRemovals(t *testing.T) {
	db, c := openCountingDB(t)
	s := workloadEntry(0, "") // nfl primary
	mustUpsert(t, db, s)

	added := s
	added.Competitions = &domain.CompetitionMembership{Hints: []string{"nfl"}, Primary: "nfl", Related: []string{"cfl"}}
	r := counted(t, c, func() { mustUpsert(t, db, added) })
	if got := indexRows(t, db, s.ID); !reflect.DeepEqual(got, []string{"cfl:related", "nfl:primary"}) {
		t.Errorf("index after addition = %v", got)
	}
	if r.deletes != 0 || r.inserts != 1 {
		t.Errorf("addition: %d deletes, %d index inserts; want 0, 1", r.deletes, r.inserts)
	}

	r = counted(t, c, func() { mustUpsert(t, db, s) })
	if got := indexRows(t, db, s.ID); !reflect.DeepEqual(got, []string{"nfl:primary"}) {
		t.Errorf("index after removal = %v", got)
	}
	if r.deletes != 1 || r.inserts != 0 {
		t.Errorf("removal: %d deletes, %d inserts; want 1, 0", r.deletes, r.inserts)
	}

	// Explicit versus absent: a copy without a membership keeps the stored one.
	bare := s
	bare.Competitions = nil
	r = counted(t, c, func() {
		if st := mustUpsert(t, db, bare); st != domain.UpsertUnchanged {
			t.Errorf("bare copy = %v; want unchanged", st)
		}
	})
	if r.writes() != 0 {
		t.Errorf("bare copy wrote %d statements", r.writes())
	}
}

// TestUpsert_RepairsStaleAndMissingRelationships: an identical copy still
// restores a missing league index row and link, and drops a stale link.
func TestUpsert_RepairsStaleAndMissingRelationships(t *testing.T) {
	db, c := openCountingDB(t)
	for i := 0; i < 6; i++ {
		mustUpsert(t, db, workloadEntry(i, ""))
	}
	g := workloadGroup(0, workloadBase)
	mustUpsert(t, db, g)
	other := workloadGroup(1, workloadBase)
	mustUpsert(t, db, other)

	var gid string
	if err := db.QueryRow(`SELECT story_id FROM stories WHERE story_key = ?`, g.ID).Scan(&gid); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`DELETE FROM story_competitions WHERE story_id = ?`, gid); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`DELETE FROM story_articles WHERE story_id = ? AND article_id = ?`, gid, g.ArticleIDs[0]); err != nil {
		t.Fatal(err)
	}
	stale := other.ArticleIDs[0]
	if _, err := db.Exec(`INSERT INTO story_articles (story_id, article_id) VALUES (?, ?)`, gid, stale); err != nil {
		t.Fatal(err)
	}

	var st domain.UpsertStatus
	r := counted(t, c, func() { st = mustUpsert(t, db, workloadGroup(0, workloadBase.Add(time.Hour))) })
	if st != domain.UpsertUpdated {
		t.Errorf("repair status = %v; want updated", st)
	}
	if r.updates != 0 {
		t.Errorf("repair rewrote the unchanged story row (%d updates)", r.updates)
	}
	if got := linkedArticles(t, db, g.ID); !reflect.DeepEqual(got, g.ArticleIDs) {
		t.Errorf("links = %v; want %v", got, g.ArticleIDs)
	}
	if len(indexRows(t, db, g.ID)) == 0 {
		t.Error("missing league index rows were not repaired")
	}
	// Then it is healthy again: no writes.
	r = counted(t, c, func() { st = mustUpsert(t, db, g) })
	if st != domain.UpsertUnchanged || r.writes() != 0 {
		t.Errorf("after repair: status %v, %d writes", st, r.writes())
	}
}

// TestUpsert_LookupErrorNeverFallsThroughToInsert: a failing identity query
// is reported, not read as "not found".
func TestUpsert_LookupErrorNeverFallsThroughToInsert(t *testing.T) {
	db, _ := openCountingDB(t)
	mustUpsert(t, db, workloadEntry(1, ""))
	if _, err := db.Exec(`ALTER TABLE stories RENAME COLUMN membership_status TO membership_status_broken`); err != nil {
		t.Fatal(err)
	}
	_, err := Upsert(db, workloadEntry(2, ""))
	if err == nil {
		t.Fatal("Upsert succeeded on a failing lookup")
	}
	if errors.Is(err, sql.ErrNoRows) {
		t.Errorf("error = %v; want the query failure, not no-rows", err)
	}
	if n := storyRowCount(t, db); n != 1 {
		t.Errorf("stories = %d; want no insert after a query error", n)
	}
}

// TestUpsert_FailureRollsBackTheUnit: a failure after the story row is
// written (here: a link insert) leaves no partial row, article or index.
func TestUpsert_FailureRollsBackTheUnit(t *testing.T) {
	db, _ := openCountingDB(t)
	for i := 0; i < 3; i++ {
		mustUpsert(t, db, workloadEntry(i, ""))
	}
	if _, err := db.Exec(`CREATE TRIGGER fail_links BEFORE INSERT ON story_articles
		BEGIN SELECT RAISE(ABORT, 'injected link failure'); END`); err != nil {
		t.Fatal(err)
	}
	g := workloadGroup(0, workloadBase)
	before := storyRowCount(t, db)
	if _, err := Upsert(db, g); err == nil {
		t.Fatal("Upsert succeeded despite the injected failure")
	}
	if n := storyRowCount(t, db); n != before {
		t.Errorf("stories = %d; want %d (rolled back)", n, before)
	}
	var articles, index int
	_ = db.QueryRow(`SELECT COUNT(*) FROM articles`).Scan(&articles)
	_ = db.QueryRow(`SELECT COUNT(*) FROM story_competitions sc WHERE NOT EXISTS
		(SELECT 1 FROM stories s WHERE s.story_id = sc.story_id)`).Scan(&index)
	if articles != 0 || index != 0 {
		t.Errorf("partial writes survived: %d articles, %d orphan index rows", articles, index)
	}
	// Retry after the fault clears is idempotent.
	if _, err := db.Exec(`DROP TRIGGER fail_links`); err != nil {
		t.Fatal(err)
	}
	if st := mustUpsert(t, db, g); st != domain.UpsertCreated {
		t.Errorf("retry = %v; want created", st)
	}
	if st := mustUpsert(t, db, g); st != domain.UpsertUnchanged {
		t.Errorf("second retry = %v; want unchanged", st)
	}
}

// TestUpsert_ConcurrentRetriesConverge: concurrent writers of one new entry
// (retrying on a busy/conflict error) create exactly one row, once.
func TestUpsert_ConcurrentRetriesConverge(t *testing.T) {
	db, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "concurrent.db")+"?_pragma=busy_timeout(5000)&_pragma=foreign_keys(1)")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	db.SetMaxOpenConns(8)
	if _, err := MigrateDB(db); err != nil {
		t.Fatal(err)
	}
	s := workloadEntry(9, "")
	var wg sync.WaitGroup
	var mu sync.Mutex
	var statuses []string
	for w := 0; w < 8; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for attempt := 0; attempt < 50; attempt++ {
				st, err := Upsert(db, s)
				if err == nil {
					mu.Lock()
					statuses = append(statuses, st.String())
					mu.Unlock()
					return
				}
				time.Sleep(time.Duration(attempt+1) * time.Millisecond)
			}
			t.Error("upsert never succeeded")
		}()
	}
	wg.Wait()
	sort.Strings(statuses)
	created := 0
	for _, st := range statuses {
		if st == "created" {
			created++
		} else if st != "unchanged" {
			t.Errorf("status %s; want created or unchanged", st)
		}
	}
	if created != 1 {
		t.Errorf("statuses %v; want exactly one created", statuses)
	}
	if n := storyRowCount(t, db); n != 1 {
		t.Errorf("stories = %d; want 1", n)
	}
}

// TestUpsertArticle_ReplayAndChange: grouping's article persistence writes
// only a changed article and keeps its links (no delete/reinsert).
func TestUpsertArticle_ReplayAndChange(t *testing.T) {
	db, c := openCountingDB(t)
	for i := 0; i < 3; i++ {
		mustUpsert(t, db, workloadEntry(i, ""))
	}
	g := workloadGroup(0, workloadBase)
	mustUpsert(t, db, g)
	art := g.ArticleData[0]

	r := counted(t, c, func() {
		if err := UpsertArticle(db, art); err != nil {
			t.Fatal(err)
		}
	})
	if r.writes() != 0 {
		t.Errorf("article replay wrote %d statements", r.writes())
	}
	art.Summary = "rewritten summary"
	r = counted(t, c, func() {
		if err := UpsertArticle(db, art); err != nil {
			t.Fatal(err)
		}
	})
	if r.updates != 1 || r.deletes != 0 || r.inserts != 0 {
		t.Errorf("article change: %d updates, %d deletes, %d inserts; want one update", r.updates, r.deletes, r.inserts)
	}
	if got := linkedArticles(t, db, g.ID); !reflect.DeepEqual(got, g.ArticleIDs) {
		t.Errorf("links after article change = %v; want %v", got, g.ArticleIDs)
	}
}
