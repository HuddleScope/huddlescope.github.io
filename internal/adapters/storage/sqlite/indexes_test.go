package sqlite

import (
	"database/sql"
	"strings"
	"testing"
)

// Migration 023 (issue #426 / DB-PERF-02) persists the two indexes an
// operator created by hand on production and verifies their exact shape. The
// tests below cover fresh, upgraded and pre-indexed databases, conflicting
// same-name definitions, re-running, and the query plans of every dedupe_key
// statement plus the bounded list.

const (
	storyID1 = "11111111-1111-1111-1111-111111111111"
	storyID2 = "22222222-2222-2222-2222-222222222222"
	storyID3 = "33333333-3333-3333-3333-333333333333"
	storyID4 = "44444444-4444-4444-4444-444444444444"
	storyID5 = "55555555-5555-5555-5555-555555555555"
	storyID6 = "66666666-6666-6666-6666-666666666666"
)

func seedIndexFixture(t *testing.T, db *sql.DB, id, key, published, canonicalURL, dedupeKey string) {
	t.Helper()
	_, err := db.Exec(`INSERT INTO stories
		(story_id, story_key, title, summary, published_at, canonical_url, dedupe_key,
		 status, story_data, headline, display_title, url_key, membership_status)
		VALUES (?, ?, ?, 'summary', ?, ?, ?, 'active', '{}', 'headline', ?, '', '')`,
		id, key, "title-"+key, published, canonicalURL, dedupeKey, "title-"+key)
	if err != nil {
		t.Fatalf("seed story %s: %v", key, err)
	}
}

func insertQuarantine(t *testing.T, db *sql.DB, storyKey, url string) {
	t.Helper()
	_, err := db.Exec(`INSERT INTO admission_quarantine
		(story_key, url, decision, policy, ruleset_version, run_id)
		VALUES (?, ?, 'reject', 'nfl', 'v1', 'run-1')`, storyKey, url)
	if err != nil {
		t.Fatalf("quarantine %s: %v", storyKey, err)
	}
}

func indexSQL(t *testing.T, db *sql.DB, name string) string {
	t.Helper()
	var sqlText string
	if err := db.QueryRow(`SELECT sql FROM sqlite_master WHERE type = 'index' AND name = ?`, name).Scan(&sqlText); err != nil {
		t.Fatalf("read index %s: %v", name, err)
	}
	return sqlText
}

func TestMigration023_FreshDatabase(t *testing.T) {
	db := openTestDB(t)

	versions, err := MigrateDB(db)
	if err != nil {
		t.Fatalf("MigrateDB: %v", err)
	}
	if len(versions) != 24 || versions[len(versions)-1] != 24 {
		t.Fatalf("applied %v; want 24 migrations ending in 24", versions)
	}
	if err := verifyStoryPerformanceIndexes(db); err != nil {
		t.Fatalf("verify on fresh database: %v", err)
	}

	wantSQL := map[string]string{
		"idx_stories_dedupe_key":         "CREATE INDEX idx_stories_dedupe_key ON stories(dedupe_key)",
		"idx_stories_published_story_id": "CREATE INDEX idx_stories_published_story_id ON stories(published_at DESC, story_id ASC)",
	}
	for name, want := range wantSQL {
		got := indexSQL(t, db, name)
		if strings.Join(strings.Fields(got), " ") != want {
			t.Errorf("index %s sql = %q; want %q", name, got, want)
		}
	}

	// Migration 023 must not introduce a UNIQUE constraint on dedupe_key.
	seedIndexFixture(t, db, storyID1, "k1", "2026-12-08T10:00:00Z", "https://a/1", "shared")
	seedIndexFixture(t, db, storyID2, "k2", "2026-12-08T11:00:00Z", "https://a/2", "shared")
}

func TestMigration023_UpgradedPopulatedDatabasePreservesRowsAndConstraints(t *testing.T) {
	db := openTestDB(t)
	migrateUpTo(t, db, 22)
	seedIndexFixture(t, db, storyID1, "k1", "2026-12-08T10:00:00Z", "https://a/1", "d1")
	seedIndexFixture(t, db, storyID2, "k2", "2026-12-07T10:00:00Z", "https://a/2", "d1") // duplicate dedupe_key
	insertQuarantine(t, db, "k2", "")

	versions, err := MigrateDB(db)
	if err != nil {
		t.Fatalf("MigrateDB: %v", err)
	}
	if len(versions) != 2 || versions[0] != 23 || versions[1] != 24 {
		t.Fatalf("applied %v; want [23 24]", versions)
	}

	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM stories`).Scan(&n); err != nil || n != 2 {
		t.Fatalf("stories = %d, %v; want 2", n, err)
	}
	if err := db.QueryRow(`SELECT COUNT(*) FROM admission_quarantine`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("quarantine = %d, %v; want 1", n, err)
	}

	// The existing constraints survive the index-only migration.
	if _, err := db.Exec(`INSERT INTO stories (story_id, story_key, title, published_at, dedupe_key)
		VALUES ('99999999-9999-9999-9999-999999999999', 'k1', 'dup', '2026-12-08T10:00:00Z', 'd3')`); err == nil {
		t.Error("duplicate story_key accepted after migration; UNIQUE constraint lost")
	}
	if _, err := db.Exec(`INSERT INTO stories (story_id, story_key, title, published_at, dedupe_key)
		VALUES ('99999999-9999-9999-9999-999999999999', 'k3', 'bad time', '2026-12-08T10:00:00', 'd3')`); err == nil {
		t.Error("invalid published_at accepted after migration; CHECK constraint lost")
	}

	// Re-running is a no-op and re-verifies the definitions.
	again, err := MigrateDB(db)
	if err != nil {
		t.Fatalf("second MigrateDB: %v", err)
	}
	if len(again) != 0 {
		t.Fatalf("second MigrateDB applied %v; want none", again)
	}
}

func TestMigration023_PreIndexedProductionDatabaseIsNotRebuilt(t *testing.T) {
	db := openTestDB(t)
	migrateUpTo(t, db, 22)

	// Simulate the operator's production hotfix, applied before this
	// migration exists, using the exact definitions from the ticket.
	for _, stmt := range []string{
		`CREATE INDEX IF NOT EXISTS idx_stories_dedupe_key ON stories(dedupe_key)`,
		`CREATE INDEX IF NOT EXISTS idx_stories_published_story_id ON stories(published_at DESC, story_id ASC)`,
	} {
		if _, err := db.Exec(stmt); err != nil {
			t.Fatalf("pre-index: %v", err)
		}
	}
	before := map[string]string{
		"idx_stories_dedupe_key":         indexSQL(t, db, "idx_stories_dedupe_key"),
		"idx_stories_published_story_id": indexSQL(t, db, "idx_stories_published_story_id"),
	}
	seedIndexFixture(t, db, storyID1, "k1", "2026-12-08T10:00:00Z", "https://a/1", "d1")

	versions, err := MigrateDB(db)
	if err != nil {
		t.Fatalf("MigrateDB on pre-indexed database: %v", err)
	}
	if len(versions) != 2 || versions[0] != 23 || versions[1] != 24 {
		t.Fatalf("applied %v; want [23 24]", versions)
	}
	for name, want := range before {
		if got := indexSQL(t, db, name); got != want {
			t.Errorf("pre-existing index %s was rebuilt: %q -> %q", name, want, got)
		}
	}
	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM stories`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("stories = %d, %v; want 1", n, err)
	}
	if again, err := MigrateDB(db); err != nil || len(again) != 0 {
		t.Fatalf("second MigrateDB = %v, %v; want no migration", again, err)
	}
}

func TestMigration023_ConflictingSameNameIndexIsReported(t *testing.T) {
	tests := []struct {
		name       string
		index      string
		wantActual string
		wantSQL    string
	}{
		{
			name:       "wrong direction",
			index:      `CREATE INDEX idx_stories_published_story_id ON stories(published_at ASC, story_id ASC)`,
			wantActual: "published_at ASC, story_id ASC",
			wantSQL:    "published_at DESC, story_id ASC",
		},
		{
			name:       "wrong column order",
			index:      `CREATE INDEX idx_stories_published_story_id ON stories(story_id ASC, published_at DESC)`,
			wantActual: "story_id ASC, published_at DESC",
			wantSQL:    "published_at DESC, story_id ASC",
		},
		{
			name:       "unique instead of plain",
			index:      `CREATE UNIQUE INDEX idx_stories_dedupe_key ON stories(dedupe_key)`,
			wantActual: "UNIQUE (dedupe_key ASC)",
			wantSQL:    "CREATE INDEX IF NOT EXISTS idx_stories_dedupe_key ON stories(dedupe_key)",
		},
		{
			name:       "wrong collation",
			index:      `CREATE INDEX idx_stories_dedupe_key ON stories(dedupe_key COLLATE NOCASE)`,
			wantActual: "COLLATE NOCASE",
			wantSQL:    "CREATE INDEX IF NOT EXISTS idx_stories_dedupe_key ON stories(dedupe_key)",
		},
		{
			name:       "partial instead of full",
			index:      `CREATE INDEX idx_stories_dedupe_key ON stories(dedupe_key) WHERE dedupe_key <> ''`,
			wantActual: "(dedupe_key ASC) PARTIAL",
			wantSQL:    "CREATE INDEX IF NOT EXISTS idx_stories_dedupe_key ON stories(dedupe_key)",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			db := openTestDB(t)
			migrateUpTo(t, db, 22)
			if _, err := db.Exec(tc.index); err != nil {
				t.Fatalf("create conflicting index: %v", err)
			}
			conflict := "idx_stories_published_story_id"
			if strings.Contains(tc.index, "idx_stories_dedupe_key") {
				conflict = "idx_stories_dedupe_key"
			}
			before := indexSQL(t, db, conflict)
			seedIndexFixture(t, db, storyID1, "k1", "2026-12-08T10:00:00Z", "https://a/1", "d1")

			_, err := MigrateDB(db)
			if err == nil {
				t.Fatal("MigrateDB succeeded with a conflicting index; want a mismatch error")
			}
			msg := err.Error()
			for _, want := range []string{"verify story indexes", "migration 023 requires", tc.wantActual, "DROP INDEX", tc.wantSQL} {
				if !strings.Contains(msg, want) {
					t.Errorf("error %q does not contain %q", msg, want)
				}
			}

			// Never rewritten, and no data lost.
			if after := indexSQL(t, db, conflict); after != before {
				t.Errorf("conflicting index was replaced: %q -> %q", before, after)
			}
			var n int
			if err := db.QueryRow(`SELECT COUNT(*) FROM stories`).Scan(&n); err != nil || n != 1 {
				t.Fatalf("stories = %d, %v; want 1", n, err)
			}
		})
	}
}

func TestVerifyStoryPerformanceIndexes_MissingIndex(t *testing.T) {
	db := openTestDB(t)
	if _, err := MigrateDB(db); err != nil {
		t.Fatalf("MigrateDB: %v", err)
	}
	if _, err := db.Exec(`DROP INDEX idx_stories_dedupe_key`); err != nil {
		t.Fatalf("drop index: %v", err)
	}

	// Verification also runs on an already-migrated database (every open), so
	// a dropped index cannot go unnoticed.
	_, err := MigrateDB(db)
	if err == nil {
		t.Fatal("MigrateDB succeeded with a dropped index; want a missing-index error")
	}
	for _, want := range []string{"idx_stories_dedupe_key is missing", "CREATE INDEX IF NOT EXISTS idx_stories_dedupe_key ON stories(dedupe_key)"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not contain %q", err, want)
		}
	}
}

func TestMigration023_PartiallyPreIndexedDatabase(t *testing.T) {
	db := openTestDB(t)
	migrateUpTo(t, db, 22)

	// Only the dedupe index was hotfixed; 023 must create the missing one.
	if _, err := db.Exec(`CREATE INDEX IF NOT EXISTS idx_stories_dedupe_key ON stories(dedupe_key)`); err != nil {
		t.Fatalf("pre-index: %v", err)
	}
	before := indexSQL(t, db, "idx_stories_dedupe_key")
	seedIndexFixture(t, db, storyID1, "k1", "2026-12-08T10:00:00Z", "https://a/1", "d1")

	versions, err := MigrateDB(db)
	if err != nil {
		t.Fatalf("MigrateDB: %v", err)
	}
	if len(versions) != 2 || versions[0] != 23 || versions[1] != 24 {
		t.Fatalf("applied %v; want [23 24]", versions)
	}
	if after := indexSQL(t, db, "idx_stories_dedupe_key"); after != before {
		t.Errorf("pre-existing dedupe index was rebuilt: %q -> %q", before, after)
	}
	if err := verifyStoryPerformanceIndexes(db); err != nil {
		t.Fatalf("verify after partially pre-indexed migration: %v", err)
	}
}

func TestVerifyStoryPerformanceIndexes_IndexNameTakenOnAnotherTable(t *testing.T) {
	db := openTestDB(t)
	migrateUpTo(t, db, 22)
	if _, err := db.Exec(`CREATE TABLE other (x TEXT)`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE INDEX idx_stories_dedupe_key ON other(x)`); err != nil {
		t.Fatal(err)
	}

	err := verifyStoryPerformanceIndexes(db)
	if err == nil {
		t.Fatal("verify succeeded with the index name taken on another table")
	}
	for _, want := range []string{"idx_stories_dedupe_key is taken", "table other", "CREATE INDEX IF NOT EXISTS idx_stories_dedupe_key ON stories(dedupe_key)"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not contain %q", err, want)
		}
	}
}

func TestVerifyStoryPerformanceIndexes_ExpressionIndexReported(t *testing.T) {
	db := openTestDB(t)
	migrateUpTo(t, db, 22)
	if _, err := db.Exec(`CREATE INDEX idx_stories_dedupe_key ON stories(lower(dedupe_key))`); err != nil {
		t.Fatalf("create expression index: %v", err)
	}

	err := verifyStoryPerformanceIndexes(db)
	if err == nil {
		t.Fatal("verify succeeded with an expression index; want a mismatch error")
	}
	if !strings.Contains(err.Error(), "expression column") {
		t.Errorf("error %q does not explain the expression index", err)
	}
}

// queryPlan returns the EXPLAIN QUERY PLAN details joined by newlines.
func queryPlan(t *testing.T, db *sql.DB, query string, args ...any) string {
	t.Helper()
	rows, err := db.Query("EXPLAIN QUERY PLAN "+query, args...)
	if err != nil {
		t.Fatalf("explain %q: %v", query, err)
	}
	defer func() { _ = rows.Close() }()

	var lines []string
	for rows.Next() {
		var id, parent, notUsed int
		var detail string
		if err := rows.Scan(&id, &parent, &notUsed, &detail); err != nil {
			t.Fatalf("scan plan: %v", err)
		}
		lines = append(lines, detail)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("plan rows: %v", err)
	}
	return strings.Join(lines, "\n")
}

func seedPlanFixtures(t *testing.T, db *sql.DB) {
	t.Helper()
	// Ordering ties: k5 and k6 share published_at; k6 is inserted first so a
	// stable result proves the story_id ASC tiebreak, not insertion order.
	seedIndexFixture(t, db, storyID1, "k1", "2026-12-08T10:00:00Z", "https://a/1", "d1")
	seedIndexFixture(t, db, storyID2, "k2", "2026-12-07T10:00:00Z", "https://a/2", "d2")
	seedIndexFixture(t, db, storyID3, "k3", "2026-12-06T10:00:00Z", "https://a/3", "d3")
	seedIndexFixture(t, db, storyID4, "k4", "2026-11-01T10:00:00Z", "https://a/4", "d4")
	seedIndexFixture(t, db, storyID6, "k6", "2026-12-05T10:00:00Z", "https://a/6", "d6")
	seedIndexFixture(t, db, storyID5, "k5", "2026-12-05T10:00:00Z", "https://a/5", "d5")
	insertQuarantine(t, db, "k2", "")
	insertQuarantine(t, db, "k9", "https://a/3")
}

func TestStoryIndexes_DedupeQueryPlans(t *testing.T) {
	db := openTestDB(t)
	if _, err := MigrateDB(db); err != nil {
		t.Fatalf("MigrateDB: %v", err)
	}
	seedPlanFixtures(t, db)

	tests := []struct {
		name         string
		query        string
		args         []any
		wantPlan     string
		wantCovering bool
	}{
		{
			name:         "existence hit",
			query:        `SELECT 1 FROM stories WHERE dedupe_key = ? LIMIT 1`,
			args:         []any{"d1"},
			wantPlan:     "SEARCH stories USING COVERING INDEX idx_stories_dedupe_key (dedupe_key=?)",
			wantCovering: true,
		},
		{
			name:         "existence miss",
			query:        `SELECT 1 FROM stories WHERE dedupe_key = ? LIMIT 1`,
			args:         []any{"missing"},
			wantPlan:     "SEARCH stories USING COVERING INDEX idx_stories_dedupe_key (dedupe_key=?)",
			wantCovering: true,
		},
		{
			name:     "read",
			query:    `SELECT story_id, story_data, membership_status FROM stories WHERE dedupe_key = ?`,
			args:     []any{"d1"},
			wantPlan: "SEARCH stories USING INDEX idx_stories_dedupe_key (dedupe_key=?)",
		},
		{
			name:     "update content",
			query:    `UPDATE stories SET title = ?, summary = ?, canonical_url = ?, published_at = ?, display_title = ?, updated_at = datetime('now') WHERE dedupe_key = ?`,
			args:     []any{"t", "s", "https://a/1", "2026-12-08T10:00:00Z", "t", "d1"},
			wantPlan: "SEARCH stories USING INDEX idx_stories_dedupe_key (dedupe_key=?)",
		},
		{
			name:     "update story_data",
			query:    `UPDATE stories SET story_data = ?, url_key = ?, membership_status = ? WHERE dedupe_key = ?`,
			args:     []any{"{}", "", "", "d1"},
			wantPlan: "SEARCH stories USING INDEX idx_stories_dedupe_key (dedupe_key=?)",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			plan := queryPlan(t, db, tc.query, tc.args...)
			if !strings.Contains(plan, tc.wantPlan) {
				t.Errorf("plan:\n%s\nwant %q", plan, tc.wantPlan)
			}
			if strings.Contains(plan, "SCAN stories") {
				t.Errorf("plan scans stories:\n%s", plan)
			}
			if tc.wantCovering != strings.Contains(plan, "COVERING INDEX") {
				t.Errorf("plan covering=%t, want %t:\n%s", strings.Contains(plan, "COVERING INDEX"), tc.wantCovering, plan)
			}
		})
	}
}

func TestStoryIndexes_BoundedListPlanOrderingAndQuarantine(t *testing.T) {
	db := openTestDB(t)
	if _, err := MigrateDB(db); err != nil {
		t.Fatalf("MigrateDB: %v", err)
	}
	seedPlanFixtures(t, db)

	const boundedList = `SELECT story_key FROM stories WHERE published_at > ? AND ` + visibleStoriesWhere +
		` ORDER BY published_at DESC, story_id ASC`
	const cutoff = "2026-11-24T00:00:00Z"

	plan := queryPlan(t, db, boundedList, cutoff)
	for _, want := range []string{
		"SEARCH stories USING INDEX idx_stories_published_story_id (published_at>?)",
		"SEARCH q USING INDEX sqlite_autoindex_admission_quarantine_1 (story_key=?)",
		"SEARCH q USING INDEX idx_admission_quarantine_url (url=?)",
	} {
		if !strings.Contains(plan, want) {
			t.Errorf("plan:\n%s\nwant %q", plan, want)
		}
	}
	if strings.Contains(plan, "TEMP B-TREE") {
		t.Errorf("bounded list needs a temporary sort:\n%s", plan)
	}
	if strings.Contains(plan, "SCAN stories") {
		t.Errorf("bounded list scans stories:\n%s", plan)
	}

	rows, err := db.Query(boundedList, cutoff)
	if err != nil {
		t.Fatalf("bounded list: %v", err)
	}
	defer func() { _ = rows.Close() }()
	var got []string
	for rows.Next() {
		var key string
		if err := rows.Scan(&key); err != nil {
			t.Fatalf("scan bounded list: %v", err)
		}
		got = append(got, key)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("bounded rows: %v", err)
	}
	// k2 is quarantined by story_key, k3 by canonical URL, k4 is outside the
	// window, and k5 sorts before k6 on the shared timestamp.
	want := []string{"k1", "k5", "k6"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("bounded list = %v; want %v", got, want)
	}
}

func TestStoryIndexes_UnboundedListUsesOrderedIndex(t *testing.T) {
	db := openTestDB(t)
	if _, err := MigrateDB(db); err != nil {
		t.Fatalf("MigrateDB: %v", err)
	}
	seedPlanFixtures(t, db)

	// List keeps its existing full scan semantics (it reads every visible
	// story); the composite index only removes the temporary sort. This does
	// not claim a read-volume reduction for the unbounded query.
	plan := queryPlan(t, db, `SELECT story_data, display_title FROM stories WHERE `+visibleStoriesWhere+
		` ORDER BY published_at DESC, story_id ASC`)
	if !strings.Contains(plan, "SCAN stories USING INDEX idx_stories_published_story_id") {
		t.Errorf("plan:\n%s\nwant an ordered scan using idx_stories_published_story_id", plan)
	}
	if strings.Contains(plan, "TEMP B-TREE") {
		t.Errorf("unbounded list still needs a temporary sort:\n%s", plan)
	}

	// The pre-existing List semantics are unchanged: every visible story,
	// newest first, with the same story_id tiebreak and quarantine exclusions.
	rows, err := db.Query(`SELECT story_key FROM stories WHERE ` + visibleStoriesWhere +
		` ORDER BY published_at DESC, story_id ASC`)
	if err != nil {
		t.Fatalf("unbounded list: %v", err)
	}
	defer func() { _ = rows.Close() }()
	var got []string
	for rows.Next() {
		var key string
		if err := rows.Scan(&key); err != nil {
			t.Fatalf("scan unbounded list: %v", err)
		}
		got = append(got, key)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("unbounded rows: %v", err)
	}
	want := []string{"k1", "k5", "k6", "k4"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("unbounded list = %v; want %v", got, want)
	}
}
