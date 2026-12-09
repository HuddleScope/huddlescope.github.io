package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
)

// migrateUpTo applies the embedded migrations up to and including maxVer,
// recording them like MigrateDB does, to build a pre-#307 database.
func migrateUpTo(t *testing.T, db *sql.DB, maxVer int) {
	t.Helper()
	if _, err := db.Exec(`CREATE TABLE IF NOT EXISTS schema_migrations (version INTEGER PRIMARY KEY, applied_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ','now')))`); err != nil {
		t.Fatalf("create schema_migrations: %v", err)
	}
	names, err := ListMigrations()
	if err != nil {
		t.Fatalf("ListMigrations: %v", err)
	}
	for _, name := range names {
		ver, _ := parseMigrationVersion(name)
		if ver > maxVer {
			continue
		}
		raw, err := ReadMigration(name)
		if err != nil {
			t.Fatalf("ReadMigration %s: %v", name, err)
		}
		if _, err := db.Exec(string(raw)); err != nil {
			t.Fatalf("apply %s: %v", name, err)
		}
		if _, err := db.Exec(`INSERT INTO schema_migrations (version) VALUES (?)`, ver); err != nil {
			t.Fatalf("mark %d: %v", ver, err)
		}
	}
}

func openTestDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "ml02.db"))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = db.Close() })
	if _, err := db.Exec("PRAGMA foreign_keys = ON"); err != nil {
		t.Fatalf("pragma: %v", err)
	}
	return db
}

// legacyFixture is a populated schema-17 database: feed entries with and
// without trusted provenance (two feeds share one URL), grouped stories,
// articles, links, a correction rule and an ingest run.
type legacyFixture struct {
	storyData map[string]string // story_key -> story_data as stored
}

const (
	keyNFLA   = "a|espn-nfl|2026-11-01T10:00:00Z"
	keyNFLB   = "a|nfl-com|2026-11-01T10:05:00Z" // same URL as keyNFLA, other feed
	keyNoGate = "c|walterfootball|2026-11-01T11:00:00Z"
	keyReject = "d|bbc-american-football|2026-11-01T12:00:00Z"
	keyQuar   = "e|pfn|2026-11-01T13:00:00Z"
	keyGroupG = "1111111111111111"
	keyGroupH = "2222222222222222"
	keyOrphan = "x|gone|2026-10-01T00:00:00Z"
)

func seedLegacy(t *testing.T, db *sql.DB) legacyFixture {
	t.Helper()
	f := legacyFixture{storyData: map[string]string{}}
	admitted := `"admission":{"rulesetVersion":"r1","policy":"strict","decision":"accept_nfl"}`
	rows := []struct {
		id, key, url, dedupe, data string
	}{
		{"00000000-0000-0000-0000-00000000000a", keyNFLA, "https://www.example.com/a?utm_source=x", "espn-nfl|ga",
			`{"id":"` + keyNFLA + `","publishedAt":"2026-11-01T10:00:00Z","firstSeenAt":"2026-11-01T10:00:00Z","updatedAt":"2026-11-01T10:00:00Z","source":"espn-nfl","url":"https://www.example.com/a?utm_source=x","canonicalURL":"https://www.example.com/a?utm_source=x","teams":["kc"],` + admitted + `}`},
		{"00000000-0000-0000-0000-00000000000b", keyNFLB, "https://example.com/a/", "nfl-com|gb",
			`{"id":"` + keyNFLB + `","publishedAt":"2026-11-01T10:00:00Z","firstSeenAt":"2026-11-01T10:00:00Z","updatedAt":"2026-11-01T10:00:00Z","source":"nfl-com","url":"https://example.com/a/","canonicalURL":"https://example.com/a/",` + admitted + `}`},
		{"00000000-0000-0000-0000-00000000000c", keyNoGate, "https://example.com/c", "walterfootball|gc",
			`{"id":"` + keyNoGate + `","publishedAt":"2026-11-01T10:00:00Z","firstSeenAt":"2026-11-01T10:00:00Z","updatedAt":"2026-11-01T10:00:00Z","source":"walterfootball","url":"https://example.com/c","canonicalURL":"https://example.com/c"}`},
		{"00000000-0000-0000-0000-00000000000d", keyReject, "https://example.com/d", "bbc|gd",
			`{"id":"` + keyReject + `","publishedAt":"2026-11-01T10:00:00Z","firstSeenAt":"2026-11-01T10:00:00Z","updatedAt":"2026-11-01T10:00:00Z","source":"bbc-american-football","url":"https://example.com/d","canonicalURL":"https://example.com/d","admission":{"rulesetVersion":"r1","policy":"strict","decision":"reject_non_nfl"}}`},
		{"00000000-0000-0000-0000-00000000000e", keyQuar, "https://example.com/e", "pfn|ge",
			`{"id":"` + keyQuar + `","publishedAt":"2026-11-01T10:00:00Z","firstSeenAt":"2026-11-01T10:00:00Z","updatedAt":"2026-11-01T10:00:00Z","source":"pfn","url":"https://example.com/e","canonicalURL":"https://example.com/e",` + admitted + `}`},
		{"00000000-0000-0000-0000-0000000000a1", keyGroupG, "https://www.example.com/a?utm_source=x", "",
			`{"id":"` + keyGroupG + `","publishedAt":"2026-11-01T10:00:00Z","firstSeenAt":"2026-11-01T10:00:00Z","updatedAt":"2026-11-01T10:00:00Z","articleIDs":["` + keyNFLA + `","` + keyNFLB + `"],"url":"https://www.example.com/a?utm_source=x"}`},
		{"00000000-0000-0000-0000-0000000000a2", keyGroupH, "https://example.com/c", "",
			`{"id":"` + keyGroupH + `","publishedAt":"2026-11-01T10:00:00Z","firstSeenAt":"2026-11-01T10:00:00Z","updatedAt":"2026-11-01T10:00:00Z","articleIDs":["` + keyNFLA + `","` + keyNoGate + `"],"url":"https://example.com/c"}`},
	}
	for _, r := range rows {
		var dedupe any = r.dedupe
		if r.dedupe == "" {
			dedupe = nil
		}
		if _, err := db.Exec(`INSERT INTO stories (story_id, story_key, title, headline, guid, summary, canonical_url, published_at, first_seen_at, updated_at, dedupe_key, story_data, display_title)
			VALUES (?, ?, 't', '', '', 's', ?, '2026-11-01T10:00:00Z', '2026-11-01T10:00:00Z', '2026-11-01T10:00:00Z', ?, ?, 'T')`,
			r.id, r.key, r.url, dedupe, r.data); err != nil {
			t.Fatalf("seed story %s: %v", r.key, err)
		}
		f.storyData[r.key] = r.data
	}
	for _, a := range []struct{ id, url string }{
		{keyNFLA, "https://www.example.com/a?utm_source=x"}, {keyNFLB, "https://example.com/a/"},
		{keyNoGate, "https://example.com/c"}, {keyOrphan, "https://example.com/x"},
	} {
		if _, err := db.Exec(`INSERT INTO articles (article_id, source_id, url, title, published_at, first_seen_at, entities)
			VALUES (?, 'src', ?, 't', '2026-11-01T10:00:00Z', '2026-11-01T10:00:00Z', '[]')`, a.id, a.url); err != nil {
			t.Fatalf("seed article: %v", err)
		}
	}
	for _, l := range [][2]string{
		{"00000000-0000-0000-0000-0000000000a1", keyNFLA}, {"00000000-0000-0000-0000-0000000000a1", keyNFLB},
		{"00000000-0000-0000-0000-0000000000a2", keyNFLA}, {"00000000-0000-0000-0000-0000000000a2", keyNoGate},
	} {
		if _, err := db.Exec(`INSERT INTO story_articles (story_id, article_id) VALUES (?, ?)`, l[0], l[1]); err != nil {
			t.Fatalf("seed link: %v", err)
		}
	}
	if _, err := db.Exec(`INSERT INTO admission_quarantine (story_key, url, decision, policy, ruleset_version, run_id)
		VALUES (?, 'https://example.com/e', 'reject_non_nfl', 'strict', 'r1', 'run-1')`, keyQuar); err != nil {
		t.Fatalf("seed quarantine: %v", err)
	}
	if _, err := db.Exec(`INSERT INTO correction_rules (id, kind, story_id, article_ids) VALUES ('r1', 'archive', 'slug', '[]')`); err != nil {
		t.Fatalf("seed rule: %v", err)
	}
	if _, err := db.Exec(`INSERT INTO ingest_runs (run_id, started_at, finished_at, status) VALUES ('run-old', '2026-11-01T10:00:00Z', '2026-11-01T10:01:00Z', 'ok')`); err != nil {
		t.Fatalf("seed run: %v", err)
	}
	return f
}

func countRows(t *testing.T, db *sql.DB, table string) int {
	t.Helper()
	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM ` + table).Scan(&n); err != nil {
		t.Fatalf("count %s: %v", table, err)
	}
	return n
}

func storyState(t *testing.T, db *sql.DB, key string) (data, urlKey, status string) {
	t.Helper()
	if err := db.QueryRow(`SELECT story_data, url_key, membership_status FROM stories WHERE story_key = ?`, key).Scan(&data, &urlKey, &status); err != nil {
		t.Fatalf("read story %s: %v", key, err)
	}
	return
}

func storyMembership(t *testing.T, db *sql.DB, key string) *domain.CompetitionMembership {
	t.Helper()
	data, _, _ := storyState(t, db, key)
	return storedCompetitions([]byte(data))
}

// TestMigration018_PopulatedDatabase: the expand migration keeps every row
// and relationship of a populated database, and rerunning it is a no-op.
func TestMigration018_PopulatedDatabase(t *testing.T) {
	db := openTestDB(t)
	migrateUpTo(t, db, 17)
	f := seedLegacy(t, db)
	before := map[string]int{}
	for _, tb := range []string{"stories", "articles", "story_articles", "correction_rules", "ingest_runs", "admission_quarantine"} {
		before[tb] = countRows(t, db, tb)
	}

	versions, err := MigrateDB(db)
	if err != nil {
		t.Fatalf("MigrateDB: %v", err)
	}
	if len(versions) != 7 || versions[0] != 18 || versions[1] != 19 || versions[2] != 20 || versions[3] != 21 || versions[4] != 22 || versions[5] != 23 || versions[6] != 24 {
		t.Fatalf("applied %v; want [18..24]", versions)
	}
	for tb, n := range before {
		if got := countRows(t, db, tb); got != n {
			t.Errorf("%s: %d rows after migration; want %d", tb, got, n)
		}
	}
	for key, want := range f.storyData {
		data, urlKey, status := storyState(t, db, key)
		if data != want || urlKey != "" || status != "" {
			t.Errorf("story %s changed by the expand step: data=%q url_key=%q status=%q", key, data, urlKey, status)
		}
	}
	if again, err := MigrateDB(db); err != nil || len(again) != 0 {
		t.Fatalf("rerun MigrateDB = %v, %v; want no migration", again, err)
	}
	// Existing readers keep working on the migrated rows.
	if n, err := Count(db); err != nil || n != before["stories"]-1 { // one quarantined
		t.Fatalf("Count = %d, %v", n, err)
	}
	if _, err := NewRuleRepository(db).ListRules(); err != nil {
		t.Fatalf("ListRules: %v", err)
	}
	if _, ok, err := NewIngestRunRepoFromDB(db).LastSuccess(context.Background()); err != nil || !ok {
		t.Fatalf("LastSuccess = %v, %v", ok, err)
	}
}

// TestMigration018_FailureRollsBack: a failing expand step leaves the
// database exactly as it was (single transaction) and can be retried.
func TestMigration018_FailureRollsBack(t *testing.T) {
	db := openTestDB(t)
	migrateUpTo(t, db, 17)
	seedLegacy(t, db)
	// A conflicting column makes 018's first ALTER fail.
	if _, err := db.Exec(`ALTER TABLE articles ADD COLUMN url_key TEXT`); err != nil {
		t.Fatal(err)
	}
	if _, err := MigrateDB(db); err == nil {
		t.Fatal("MigrateDB succeeded; want the conflicting column to fail 018")
	}
	if v, _ := SchemaVersionDB(db); v != 17 {
		t.Fatalf("schema version %d after a failed migration; want 17", v)
	}
	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('stories') WHERE name = 'url_key'`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("stories.url_key exists after rollback (n=%d, err=%v)", n, err)
	}
	if got := countRows(t, db, "stories"); got != 7 {
		t.Fatalf("stories = %d after failed migration; want 7", got)
	}
	if _, err := db.Exec(`ALTER TABLE articles DROP COLUMN url_key`); err != nil {
		t.Fatal(err)
	}
	if v, err := MigrateDB(db); err != nil || len(v) != 7 {
		t.Fatalf("retry MigrateDB = %v, %v", v, err)
	}
}

func backfilled(t *testing.T) (*sql.DB, *MembershipStore, domain.MembershipPlan, legacyFixture) {
	t.Helper()
	db := openTestDB(t)
	migrateUpTo(t, db, 17)
	f := seedLegacy(t, db)
	if _, err := MigrateDB(db); err != nil {
		t.Fatal(err)
	}
	store := NewMembershipStoreFromDB(db)
	plan, err := store.PlanBackfill(context.Background(), "nfl")
	if err != nil {
		t.Fatalf("PlanBackfill: %v", err)
	}
	return db, store, plan, f
}

func TestBackfill_PlanClassifiesByProvenance(t *testing.T) {
	db, _, plan, f := backfilled(t)
	want := map[string]struct {
		status domain.MembershipStatus
		reason string
	}{
		"stories/" + keyNFLA:    {domain.MembershipLegacy, domain.ReasonAdmittedByGate},
		"stories/" + keyNFLB:    {domain.MembershipLegacy, domain.ReasonAdmittedByGate},
		"stories/" + keyNoGate:  {domain.MembershipReview, domain.ReasonNoGateRecord},
		"stories/" + keyReject:  {domain.MembershipReview, domain.ReasonGateNotAdmitted},
		"stories/" + keyQuar:    {domain.MembershipReview, domain.ReasonQuarantined},
		"stories/" + keyGroupG:  {domain.MembershipLegacy, domain.ReasonDerivedMembers},
		"stories/" + keyGroupH:  {domain.MembershipReview, domain.ReasonUnresolvedMember},
		"articles/" + keyNFLA:   {domain.MembershipLegacy, domain.ReasonFromSourceStory},
		"articles/" + keyNFLB:   {domain.MembershipLegacy, domain.ReasonFromSourceStory},
		"articles/" + keyNoGate: {domain.MembershipReview, domain.ReasonFromSourceStory},
		"articles/" + keyOrphan: {domain.MembershipReview, domain.ReasonNoSourceStory},
	}
	got := map[string]domain.MembershipChange{}
	for _, c := range plan.Changes {
		got[c.Table+"/"+c.Key] = c
	}
	if len(got) != len(want) {
		t.Errorf("planned %d changes; want %d: %+v", len(got), len(want), plan.Changes)
	}
	for k, w := range want {
		c, ok := got[k]
		if !ok {
			t.Errorf("%s: not planned", k)
			continue
		}
		if c.Next.Status != w.status || c.Reason != w.reason {
			t.Errorf("%s: planned %s/%s; want %s/%s", k, c.Next.Status, c.Reason, w.status, w.reason)
		}
	}
	// Two feeds, one URL identity.
	a, b := got["stories/"+keyNFLA].Next.URLKey, got["stories/"+keyNFLB].Next.URLKey
	if a == "" || a != b {
		t.Errorf("url keys %q / %q; want one shared non-empty key", a, b)
	}
	if k := got["stories/"+keyGroupG].Next.URLKey; k != "" {
		t.Errorf("grouped story got url_key %q; want none", k)
	}
	// The plan writes nothing.
	for key, want := range f.storyData {
		if data, _, status := storyState(t, db, key); data != want || status != "" {
			t.Errorf("plan wrote story %s", key)
		}
	}
}

func TestBackfill_ApplyValidateIdempotentAndRollback(t *testing.T) {
	ctx := context.Background()
	db, store, plan, f := backfilled(t)
	before := map[string]int{}
	for _, tb := range []string{"stories", "articles", "story_articles"} {
		before[tb] = countRows(t, db, tb)
	}

	if v, err := store.Validate(ctx, []string{"nfl", "cfl"}); err != nil || len(v.Problems()) == 0 {
		t.Fatalf("Validate before backfill = %+v, %v; want pending problems", v, err)
	}
	n, batches, err := store.ApplyBackfill(ctx, plan.Changes, 4, nil)
	if err != nil {
		t.Fatalf("ApplyBackfill: %v", err)
	}
	if n != len(plan.Changes) || batches != (len(plan.Changes)+3)/4 {
		t.Fatalf("applied %d rows in %d batches; want %d rows", n, batches, len(plan.Changes))
	}
	for tb, want := range before {
		if got := countRows(t, db, tb); got != want {
			t.Errorf("%s: %d rows after backfill; want %d (nothing deleted)", tb, got, want)
		}
	}
	v, err := store.Validate(ctx, []string{"nfl", "cfl"})
	if err != nil {
		t.Fatal(err)
	}
	if p := v.Problems(); len(p) != 0 {
		t.Fatalf("Validate after backfill: %v", p)
	}
	if v.Stories["legacy"] != 3 || v.Stories["review"] != 4 || v.Articles["legacy"] != 2 || v.Articles["review"] != 2 {
		t.Errorf("status counts = %+v / %+v", v.Stories, v.Articles)
	}
	if m := storyMembership(t, db, keyNFLA); m == nil || m.Primary != "nfl" {
		t.Errorf("legacy entry membership = %+v; want primary nfl", m)
	}
	if m := storyMembership(t, db, keyNoGate); m != nil {
		t.Errorf("ambiguous entry got membership %+v; want none (flagged for review)", m)
	}
	// Every other story_data key survives byte for byte.
	data, _, _ := storyState(t, db, keyNFLA)
	if !strings.Contains(data, `"teams":["kc"]`) || !strings.Contains(data, `"decision":"accept_nfl"`) {
		t.Errorf("backfill lost story_data keys: %s", data)
	}

	// Rerun: nothing left to plan.
	again, err := store.PlanBackfill(ctx, "nfl")
	if err != nil || len(again.Changes) != 0 {
		t.Fatalf("second plan = %d changes, %v; want 0", len(again.Changes), err)
	}

	// Rollback restores the pre-backfill rows exactly.
	restored, err := store.Restore(ctx, plan.Changes, 3)
	if err != nil || restored != len(plan.Changes) {
		t.Fatalf("Restore = %d, %v; want %d", restored, err, len(plan.Changes))
	}
	for key, want := range f.storyData {
		data, urlKey, status := storyState(t, db, key)
		if data != want || urlKey != "" || status != "" {
			t.Errorf("story %s not restored: data=%q url_key=%q status=%q", key, data, urlKey, status)
		}
	}
	if n := countRows(t, db, "story_competitions") + countRows(t, db, "article_competitions"); n != 0 {
		t.Errorf("%d league index rows after rollback; want 0", n)
	}
}

func TestBackfill_InterruptedResumesWithoutOverwriting(t *testing.T) {
	ctx := context.Background()
	db, store, plan, _ := backfilled(t)
	calls := 0
	stop := errors.New("lease lost")
	n, _, err := store.ApplyBackfill(ctx, plan.Changes, 2, func(context.Context) error {
		calls++
		if calls == 3 {
			return stop
		}
		return nil
	})
	if !errors.Is(err, stop) || n != 4 {
		t.Fatalf("interrupted apply = %d rows, %v; want 4 rows and the checkpoint error", n, err)
	}
	// A concurrent writer assigns a membership to a still-pending row: the
	// resumed backfill must not overwrite it.
	if _, err := Upsert(db, domain.Story{
		ID: keyNoGate, DedupeKey: "walterfootball|gc", Title: "t", Summary: "s",
		CanonicalURL: "https://example.com/c", URL: "https://example.com/c",
		PublishedAt:  time.Date(2026, 11, 1, 11, 0, 0, 0, time.UTC),
		Competitions: &domain.CompetitionMembership{Hints: []string{"cfl"}, Primary: "cfl"},
	}); err != nil {
		t.Fatal(err)
	}
	// Resuming with the stale plan skips the changed row...
	if _, _, err := store.ApplyBackfill(ctx, plan.Changes, 50, nil); err != nil {
		t.Fatal(err)
	}
	if m := storyMembership(t, db, keyNoGate); m == nil || m.Primary != "cfl" {
		t.Fatalf("concurrent membership overwritten: %+v", m)
	}
	// ...and a fresh plan has nothing left.
	if p, err := store.PlanBackfill(ctx, "nfl"); err != nil || len(p.Changes) != 0 {
		t.Fatalf("fresh plan = %+v, %v; want empty", p.Changes, err)
	}
	if v, err := store.Validate(ctx, nil); err != nil || len(v.Problems()) != 0 {
		t.Fatalf("Validate = %v, %v", v.Problems(), err)
	}
}

func TestBackfill_RejectsInvalidLeague(t *testing.T) {
	_, store, _, _ := backfilled(t)
	if _, err := store.PlanBackfill(context.Background(), "NFL!"); err == nil {
		t.Fatal("PlanBackfill accepted an invalid league id")
	}
}

func newMembershipRepo(t *testing.T) *Repository {
	t.Helper()
	repo, err := NewRepository(filepath.Join(t.TempDir(), "repo.db"))
	if err != nil {
		t.Fatalf("NewRepository: %v", err)
	}
	t.Cleanup(func() { _ = repo.Close() })
	return repo
}

func feedEntry(id, source, url string, published time.Time, leagues ...string) domain.Story {
	return domain.Story{
		ID: id, Source: source, DedupeKey: source + "|" + url, Title: "same headline", Summary: "s",
		URL: url, CanonicalURL: url, PublishedAt: published,
		Competitions: domain.SourceHintMembership(leagues),
	}
}

func scopedIDs(t *testing.T, repo *Repository, leagues ...string) []string {
	t.Helper()
	stories, err := repo.ListScoped(context.Background(), domain.StoryScope{Competitions: leagues})
	if err != nil {
		t.Fatalf("ListScoped(%v): %v", leagues, err)
	}
	ids := make([]string, 0, len(stories))
	for _, s := range stories {
		ids = append(ids, s.ID)
	}
	sort.Strings(ids)
	return ids
}

// TestTwoFeedsSameURL_SingleArticleWithBothMemberships is the ML-02
// acceptance case: identical URLs from two feeds stay one article (one URL
// identity) carrying both feeds' memberships; filtered and global reads
// return it once.
func TestTwoFeedsSameURL_SingleArticleWithBothMemberships(t *testing.T) {
	repo := newMembershipRepo(t)
	at := time.Date(2026, 11, 2, 9, 0, 0, 0, time.UTC)
	if _, err := repo.Upsert(feedEntry("x|nfl-feed", "nfl-feed", "https://www.news.example/story?utm_campaign=a", at, "nfl")); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.Upsert(feedEntry("x|cfl-feed", "cfl-feed", "https://news.example/story/", at.Add(time.Minute), "cfl")); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.Upsert(feedEntry("y|nfl-feed", "nfl-feed", "https://news.example/other", at, "nfl")); err != nil {
		t.Fatal(err)
	}

	for _, scope := range [][]string{{"cfl"}, {"nfl"}, {"nfl", "cfl"}, nil} {
		stories, err := repo.ListScoped(context.Background(), domain.StoryScope{Competitions: scope})
		if err != nil {
			t.Fatal(err)
		}
		shared := 0
		for _, s := range stories {
			if domain.URLKey(s.URL) == domain.URLKey("https://news.example/story") {
				shared++
				if s.Competitions == nil || !s.Competitions.Concerns("nfl") || !s.Competitions.Concerns("cfl") {
					t.Errorf("scope %v: shared URL membership = %+v; want nfl and cfl", scope, s.Competitions)
				}
			}
		}
		if shared != 1 {
			t.Errorf("scope %v: shared URL returned %d times; want once", scope, shared)
		}
	}
	if got := scopedIDs(t, repo, "cfl"); len(got) != 1 {
		t.Errorf("cfl scope = %v; want only the shared URL", got)
	}
	if got := scopedIDs(t, repo, "nfl"); len(got) != 2 {
		t.Errorf("nfl scope = %v; want the shared URL and the nfl-only story", got)
	}
	if got := scopedIDs(t, repo, "ncaa-fbs"); len(got) != 0 {
		t.Errorf("ncaa-fbs scope = %v; want none", got)
	}
	// The unscoped pipeline read is unchanged: both feed rows are still there.
	all, err := repo.List()
	if err != nil || len(all) != 3 {
		t.Fatalf("List = %d stories, %v; want 3 (rows are never collapsed)", len(all), err)
	}
}

// TestUpsert_MembershipPreservedAndReplaced: a copy without a membership
// (e.g. a re-ingest before classification) keeps the stored one; a copy
// with one replaces it and updates the index.
func TestUpsert_MembershipPreservedAndReplaced(t *testing.T) {
	repo := newMembershipRepo(t)
	at := time.Date(2026, 11, 2, 9, 0, 0, 0, time.UTC)
	s := feedEntry("k|src", "src", "https://example.com/k", at, "nfl")
	if st, err := repo.Upsert(s); err != nil || st != domain.UpsertCreated {
		t.Fatalf("create = %v, %v", st, err)
	}
	bare := s
	bare.Competitions = nil
	if st, err := repo.Upsert(bare); err != nil || st != domain.UpsertUnchanged {
		t.Fatalf("re-upsert without membership = %v, %v; want unchanged", st, err)
	}
	if got := scopedIDs(t, repo, "nfl"); len(got) != 1 {
		t.Fatalf("nfl scope after bare re-upsert = %v", got)
	}
	moved := s
	moved.Competitions = &domain.CompetitionMembership{Hints: []string{"nfl"}, Primary: "cfl", Related: []string{"nfl"}}
	if st, err := repo.Upsert(moved); err != nil || st != domain.UpsertUpdated {
		t.Fatalf("re-upsert with new membership = %v, %v; want updated", st, err)
	}
	if got := scopedIDs(t, repo, "cfl"); len(got) != 1 {
		t.Fatalf("cfl scope = %v", got)
	}
	var status string
	if err := repo.DB().QueryRow(`SELECT membership_status FROM stories WHERE story_key = ?`, s.ID).Scan(&status); err != nil || status != "assigned" {
		t.Fatalf("membership_status = %q, %v", status, err)
	}
}

// TestArticles_MembershipRoundTrip: articles persist their membership and a
// later write without one keeps it.
func TestArticles_MembershipRoundTrip(t *testing.T) {
	repo := newMembershipRepo(t)
	art := domain.Article{
		ID: "art-1", SourceID: "src", Title: "t", URL: "https://www.example.com/p/",
		PublishedAt: "2026-11-02T09:00:00Z", FirstSeenAt: "2026-11-02T09:00:00Z",
		Competitions: domain.CompetitionMembership{Hints: []string{"cfl"}, Primary: "cfl"},
	}
	if err := repo.UpsertArticle(art); err != nil {
		t.Fatal(err)
	}
	art.Competitions = domain.CompetitionMembership{}
	if err := repo.UpsertArticle(art); err != nil {
		t.Fatal(err)
	}
	var comps, urlKey, status, idx string
	if err := repo.DB().QueryRow(`SELECT competitions, url_key, membership_status FROM articles WHERE article_id = 'art-1'`).Scan(&comps, &urlKey, &status); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(comps, `"primary":"cfl"`) || status != "assigned" || urlKey != domain.URLKey("https://example.com/p") {
		t.Fatalf("article row = %q %q %q", comps, urlKey, status)
	}
	if err := repo.DB().QueryRow(`SELECT competition_id FROM article_competitions WHERE article_id = 'art-1'`).Scan(&idx); err != nil || idx != "cfl" {
		t.Fatalf("article index = %q, %v", idx, err)
	}
}

// TestRetentionRoundTrip_PreservesMembership: export -> archive -> import
// into a fresh database keeps the league membership and filtered reads.
func TestRetentionRoundTrip_PreservesMembership(t *testing.T) {
	ctx := context.Background()
	repo := newMembershipRepo(t)
	old := time.Now().UTC().AddDate(0, 0, -200)
	if _, err := repo.Upsert(feedEntry("old|cfl-feed", "cfl-feed", "https://example.com/old", old, "cfl")); err != nil {
		t.Fatal(err)
	}
	art := domain.Article{ID: "old|cfl-feed", SourceID: "cfl-feed", Title: "t", URL: "https://example.com/old",
		PublishedAt: old.Format("2006-01-02T15:04:05Z"), FirstSeenAt: old.Format("2006-01-02T15:04:05Z"),
		Competitions: domain.CompetitionMembership{Hints: []string{"cfl"}, Primary: "cfl"}}
	if err := repo.UpsertArticle(art); err != nil {
		t.Fatal(err)
	}

	pkg := filepath.Join(t.TempDir(), "pkg.tar.gz")
	if _, _, err := ExportPackageDB(repo.DB(), pkg, 90, 500, "sqlite-file"); err != nil {
		t.Fatalf("export: %v", err)
	}
	if _, err := ArchiveOldDB(repo.DB(), 90, 500); err != nil {
		t.Fatalf("archive: %v", err)
	}
	var archived string
	if err := repo.DB().QueryRow(`SELECT membership_status FROM stories_archive`).Scan(&archived); err != nil || archived != "assigned" {
		t.Fatalf("archived membership_status = %q, %v", archived, err)
	}
	if got := scopedIDs(t, repo, "cfl"); len(got) != 0 {
		t.Fatalf("hot cfl scope after archiving = %v; want none", got)
	}

	fresh := newMembershipRepo(t)
	if _, _, err := ImportPackageDB(fresh.DB(), pkg); err != nil {
		t.Fatalf("import: %v", err)
	}
	if got := scopedIDs(t, fresh, "cfl"); len(got) != 1 || got[0] != "old|cfl-feed" {
		t.Fatalf("cfl scope after restore = %v", got)
	}
	v, err := NewMembershipStoreFromDB(fresh.DB()).Validate(ctx, []string{"cfl"})
	if err != nil {
		t.Fatal(err)
	}
	if p := v.Problems(); len(p) != 0 {
		t.Fatalf("restored DB invalid: %v", p)
	}
	if v.Articles["assigned"] != 1 {
		t.Fatalf("restored article statuses = %+v", v.Articles)
	}
	// Importing the same package again is idempotent.
	if _, _, err := ImportPackageDB(fresh.DB(), pkg); err != nil {
		t.Fatalf("re-import: %v", err)
	}
	if got := scopedIDs(t, fresh, "cfl"); len(got) != 1 {
		t.Fatalf("cfl scope after re-import = %v", got)
	}
}

func TestRebuildIndexAndValidateDetectsDrift(t *testing.T) {
	ctx := context.Background()
	repo := newMembershipRepo(t)
	if _, err := repo.Upsert(feedEntry("k|src", "src", "https://example.com/k", time.Now().UTC(), "nfl")); err != nil {
		t.Fatal(err)
	}
	store := NewMembershipStoreFromDB(repo.DB())
	if _, err := repo.DB().Exec(`DELETE FROM story_competitions`); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.DB().Exec(`INSERT INTO story_competitions (story_id, competition_id, role) VALUES ('missing', 'xfl', 'primary')`); err == nil {
		t.Log("orphan row inserted (foreign keys off on this connection)")
	}
	v, err := store.Validate(ctx, []string{"nfl"})
	if err != nil {
		t.Fatal(err)
	}
	if v.IndexMismatches == 0 {
		t.Fatalf("Validate missed a dropped index row: %+v", v)
	}
	if err := store.RebuildIndex(ctx); err != nil {
		t.Fatal(err)
	}
	v, err = store.Validate(ctx, []string{"nfl"})
	if err != nil || len(v.Problems()) != 0 {
		t.Fatalf("after rebuild: %v, %v", v.Problems(), err)
	}
}

func TestRuleRepository_CompetitionScope(t *testing.T) {
	repo := newMembershipRepo(t)
	rules := NewRuleRepository(repo.DB())
	for _, r := range []domain.CorrectionRule{
		{ID: "g", Kind: domain.CorrectionArchive, StoryID: "s1"},
		{ID: "n", Kind: domain.CorrectionArchive, StoryID: "s2", Competition: "nfl"},
		{ID: "c", Kind: domain.CorrectionArchive, StoryID: "s3", Competition: "cfl"},
	} {
		if err := rules.SaveRule(r); err != nil {
			t.Fatalf("SaveRule %s: %v", r.ID, err)
		}
	}
	got, err := rules.ListRulesFor("cfl")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].ID != "c" || got[1].ID != "g" || got[0].Competition != "cfl" {
		t.Fatalf("ListRulesFor(cfl) = %+v; want c, g", got)
	}
	all, err := rules.ListRules()
	if err != nil || len(all) != 3 {
		t.Fatalf("ListRules = %d, %v", len(all), err)
	}
	if err := rules.SaveRule(domain.CorrectionRule{ID: "bad", Kind: domain.CorrectionArchive, StoryID: "s", Competition: "Not Valid"}); err == nil {
		t.Fatal("SaveRule accepted an invalid competition id")
	}
}

func TestIngestRuns_LeagueOutcomesRoundTrip(t *testing.T) {
	ctx := context.Background()
	repo := newMembershipRepo(t)
	runs := NewIngestRunRepoFromDB(repo.DB())
	start := time.Date(2026, 11, 2, 9, 0, 0, 0, time.UTC)
	end := start.Add(time.Minute)
	run := domain.IngestRun{RunID: "run-1", Origin: "local", StartedAt: start}
	if err := runs.Create(ctx, run); err != nil {
		t.Fatal(err)
	}
	run.FinishedAt = &end
	run.Status = domain.IngestRunPartial
	run.Leagues = []domain.LeagueRunOutcome{
		{League: "nfl", Status: domain.IngestRunOK, SourcesChecked: 2, SourcesSucceeded: 2, EntriesFetched: 5},
		{League: "cfl", Status: domain.IngestRunFailed, SourcesChecked: 1},
	}
	if err := runs.Finish(ctx, run); err != nil {
		t.Fatal(err)
	}
	got, ok, err := runs.LastSuccess(ctx)
	if err != nil || !ok {
		t.Fatalf("LastSuccess = %v, %v", ok, err)
	}
	if len(got.Leagues) != 2 || got.Leagues[1].League != "cfl" || got.Leagues[1].Status != domain.IngestRunFailed {
		t.Fatalf("league outcomes = %+v", got.Leagues)
	}
}

// TestListScoped_HiddenSiblingDoesNotPullURLIntoLeague: a quarantined row
// sharing a URL with a visible one never puts that URL in its league.
func TestListScoped_HiddenSiblingDoesNotPullURLIntoLeague(t *testing.T) {
	repo := newMembershipRepo(t)
	at := time.Date(2026, 11, 2, 9, 0, 0, 0, time.UTC)
	if _, err := repo.Upsert(feedEntry("v|nfl", "nfl-feed", "https://example.com/shared", at, "nfl")); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.Upsert(feedEntry("h|cfl", "cfl-feed", "https://example.com/shared", at, "cfl")); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.DB().Exec(`INSERT INTO admission_quarantine (story_key, decision, policy, ruleset_version, run_id)
		VALUES ('h|cfl', 'reject_non_nfl', 'strict', 'r1', 'run')`); err != nil {
		t.Fatal(err)
	}
	if got := scopedIDs(t, repo, "cfl"); len(got) != 0 {
		t.Fatalf("cfl scope = %v; want none (the cfl row is quarantined)", got)
	}
	if got := scopedIDs(t, repo, "nfl"); len(got) != 1 || got[0] != "v|nfl" {
		t.Fatalf("nfl scope = %v", got)
	}
}

// TestArchive_PrunesIndexWithoutForeignKeys: archiving removes the league
// index rows of archived records even when foreign keys are not enforced.
func TestArchive_PrunesIndexWithoutForeignKeys(t *testing.T) {
	repo := newMembershipRepo(t)
	old := time.Now().UTC().AddDate(0, 0, -200)
	if _, err := repo.Upsert(feedEntry("old|nfl", "nfl-feed", "https://example.com/old", old, "nfl")); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.DB().Exec(`PRAGMA foreign_keys = OFF`); err != nil {
		t.Fatal(err)
	}
	if _, err := ArchiveOldDB(repo.DB(), 90, 500); err != nil {
		t.Fatal(err)
	}
	if n := countRows(t, repo.DB(), "story_competitions"); n != 0 {
		t.Fatalf("%d orphan index rows after archiving", n)
	}
}
