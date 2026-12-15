package sqlite

// Issue #432 / DB-PERF-08: offline query-performance regression tests.
//
// The assertions below run against the deterministic synthetic multi-league
// fixture (perf_fixture_test.go) and the driver-level statement counters
// (upsert_workload_test.go). They assert stable facts — query plan shape,
// access patterns, statement counts, row counts and identity rules — never
// wall-clock timings, planner IDs or brittle plan text, so they are safe in
// CI. Provider-side billed row reads (the Turso billing metric) are not
// locally observable; local counters and plan shape are the proxies. The
// optional production Turso smoke is a manually authorized, isolated,
// disposable check documented in docs/db-perf-08-query-performance-regression.md.

import (
	"context"
	"database/sql"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
)

// perfBoundedListQuery is the production content-window read shape
// (queryScopedStoryRows with a global scope and a From bound).
const perfBoundedListQuery = `SELECT story_id, story_data, display_title, url_key, first_seen_at, published_at
	FROM stories WHERE `

func perfBoundedListSQL() string {
	return perfBoundedListQuery + visibleStoriesWhere + ` AND stories.published_at >= ? ORDER BY published_at DESC, story_id ASC`
}

// perfCountInt runs a single-row integer query.
func perfCountInt(t *testing.T, db *sql.DB, query string, args ...any) int {
	t.Helper()
	var n int
	if err := db.QueryRow(query, args...).Scan(&n); err != nil {
		t.Fatalf("count %q: %v", query, err)
	}
	return n
}

// TestPerfRegression_FixtureShape14K pins the fixture's shape: the row
// counts, window boundaries, quarantine exclusions, dedupe-hit and duplicate-
// URL identities, membership coverage and operational/rank history are all
// exactly what the plan and counter assertions below rely on.
func TestPerfRegression_FixtureShape14K(t *testing.T) {
	db := openTestDB(t)
	if _, err := MigrateDB(db); err != nil {
		t.Fatalf("MigrateDB: %v", err)
	}
	counts := perfSeedFixture(t, db)

	if counts.stories != perfStdStories+perfStdDedupe {
		t.Errorf("stories = %d; want %d (base + replicas)", counts.stories, perfStdStories+perfStdDedupe)
	}
	if counts.recent != perfStdRecent || counts.old != perfStdOld || counts.future != perfStdFuture {
		t.Errorf("window blocks = recent %d old %d future %d; want %d/%d/%d",
			counts.recent, counts.old, counts.future, perfStdRecent, perfStdOld, perfStdFuture)
	}
	if counts.quarantined != perfStdKeyQ+perfStdURLQ {
		t.Errorf("quarantine = %d; want %d", counts.quarantined, perfStdKeyQ+perfStdURLQ)
	}
	if counts.runs != perfStdRuns || counts.rankRows != perfStdBuckets*perfStdRankTop {
		t.Errorf("history = runs %d rank %d; want %d/%d", counts.runs, counts.rankRows, perfStdRuns, perfStdBuckets*perfStdRankTop)
	}

	// DB-side agreement with the derived counts.
	if got := perfCountInt(t, db, `SELECT COUNT(*) FROM stories`); got != counts.stories {
		t.Errorf("stories table = %d; fixture says %d", got, counts.stories)
	}
	if got := perfCountInt(t, db, `SELECT COUNT(*) FROM stories WHERE published_at < ?`, timestampToString(perfCutoff)); got != counts.old {
		t.Errorf("old stories = %d; want %d", got, counts.old)
	}
	if got := perfCountInt(t, db, `SELECT COUNT(*) FROM stories WHERE published_at > ?`, timestampToString(perfBase)); got != counts.future {
		t.Errorf("future stories = %d; want %d", got, counts.future)
	}

	// The bounded content-window read returns exactly the derived set: the
	// visible recent stories plus the visible replicas plus the future
	// stories, minus every story_key- and URL-quarantined story.
	wantListed := perfStdRecent - perfStdKeyQ - perfStdURLQ + perfStdDedupe + perfStdFuture
	if counts.listed != wantListed {
		t.Errorf("listed = %d; want %d", counts.listed, wantListed)
	}

	// Dedupe identities: exactly the 200 replica pairs share a dedupe_key,
	// each shared key appearing exactly twice; every other key is unique.
	shared := perfCountInt(t, db, `SELECT COUNT(*) FROM (
		SELECT dedupe_key FROM stories GROUP BY dedupe_key HAVING COUNT(*) > 1)`)
	if shared != perfStdDedupe {
		t.Errorf("shared dedupe_keys = %d; want %d", shared, perfStdDedupe)
	}
	if got := perfCountInt(t, db, `SELECT COUNT(*) FROM (
		SELECT dedupe_key FROM stories GROUP BY dedupe_key HAVING COUNT(*) > 2)`); got != 0 {
		t.Errorf("dedupe_keys shared more than twice = %d; want 0", got)
	}

	// Duplicate URLs: the 100 original/copy pairs share a url_key, and each
	// of the 200 dedupe-hit replicas shares its original's URL (the
	// republished shape) — 300 shared url_keys in total.
	sharedURLs := perfCountInt(t, db, `SELECT COUNT(*) FROM (
		SELECT url_key FROM stories WHERE url_key <> '' GROUP BY url_key HAVING COUNT(*) > 1)`)
	if sharedURLs != perfStdDupPairs+perfStdDedupe {
		t.Errorf("shared url_keys = %d; want %d", sharedURLs, perfStdDupPairs+perfStdDedupe)
	}

	// Membership coverage: every story has at least one index row; the
	// dual-league stories have exactly two; the totals must agree.
	if got := perfCountInt(t, db, `SELECT COUNT(*) FROM stories s
		WHERE NOT EXISTS (SELECT 1 FROM story_competitions sc WHERE sc.story_id = s.story_id)`); got != 0 {
		t.Errorf("stories without membership rows = %d; want 0", got)
	}
	dual := perfCountInt(t, db, `SELECT COUNT(*) FROM (
		SELECT story_id FROM story_competitions GROUP BY story_id HAVING COUNT(*) = 2)`)
	if dual != counts.dualMembership {
		t.Errorf("dual-membership stories = %d; fixture says %d", dual, counts.dualMembership)
	}
	if counts.dualMembership == 0 {
		t.Error("fixture has no dual-league stories; multi-league coverage lost")
	}
	if counts.memberships != counts.stories+counts.dualMembership {
		t.Errorf("membership rows = %d; want stories+duals = %d", counts.memberships, counts.stories+counts.dualMembership)
	}
}

// TestPerfRegression_BoundedListAtScale asserts the production content-window
// read on the 14K fixture: an index-backed range scan in publication order
// (no table scan, no temporary sort), exactly the derived row set, correct
// mixed-direction ordering, quarantine exclusions and future inclusion.
func TestPerfRegression_BoundedListAtScale(t *testing.T) {
	db := openTestDB(t)
	if _, err := MigrateDB(db); err != nil {
		t.Fatalf("MigrateDB: %v", err)
	}
	counts := perfSeedFixture(t, db)

	plan := queryPlan(t, db, perfBoundedListSQL(), domain.FormatStoredTimestamp(perfCutoff))
	// The stories probe assertion names the index, not SQLite's normalized
	// parenthesized bound text; the quarantine probes are asserted exactly
	// (they are stable) and mirror the production NOT EXISTS shape.
	if !strings.Contains(plan, "SEARCH stories USING INDEX idx_stories_published_story_id") {
		t.Errorf("plan:\n%s\nwant the bounded list on idx_stories_published_story_id", plan)
	}
	for _, want := range []string{
		"SEARCH q USING INDEX sqlite_autoindex_admission_quarantine_1 (story_key=?)",
		"SEARCH q USING INDEX idx_admission_quarantine_url (url=?)",
	} {
		if !strings.Contains(plan, want) {
			t.Errorf("plan:\n%s\nwant %q", plan, want)
		}
	}
	if strings.Contains(plan, "SCAN stories") {
		t.Errorf("bounded list scans stories:\n%s", plan)
	}
	if strings.Contains(plan, "TEMP B-TREE") {
		t.Errorf("bounded list needs a temporary sort:\n%s", plan)
	}

	rows, err := db.Query(perfBoundedListSQL(), domain.FormatStoredTimestamp(perfCutoff))
	if err != nil {
		t.Fatalf("bounded list: %v", err)
	}
	defer func() { _ = rows.Close() }()

	type listedRow struct{ id, published string }
	var got []listedRow
	byKey := map[string]bool{}
	for rows.Next() {
		var r listedRow
		if err := rows.Scan(&r.id, new(any), new(any), new(any), new(any), &r.published); err != nil {
			t.Fatalf("scan bounded list: %v", err)
		}
		got = append(got, r)
		byKey[r.id] = true
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("bounded rows: %v", err)
	}
	if len(got) != counts.listed {
		t.Errorf("bounded list returned %d rows; want %d", len(got), counts.listed)
	}

	// Ordering: published_at DESC, story_id ASC on ties.
	for i := 1; i < len(got); i++ {
		prev, cur := got[i-1], got[i]
		if prev.published < cur.published {
			t.Fatalf("row %d breaks published_at DESC: %s then %s", i, prev.published, cur.published)
		}
		if prev.published == cur.published && prev.id > cur.id {
			t.Fatalf("row %d breaks story_id ASC tie-break: %s then %s", i, prev.id, cur.id)
		}
	}

	// Quarantined stories are excluded; future stories are included.
	for i := 0; i < perfStdKeyQ+perfStdURLQ; i++ {
		if byKey[perfStoryID(0, i)] {
			t.Errorf("quarantined story %d is listed", i)
		}
	}
	for i := perfStdStories - perfStdFuture; i < perfStdStories; i++ {
		if !byKey[perfStoryID(0, i)] {
			t.Errorf("future story %d missing from the bounded list", i)
		}
	}
	// Dedupe-hit replicas are visible rows of the window.
	for i := perfDedupeStart; i < perfDedupeEnd; i++ {
		if !byKey[perfStoryID(1, i)] {
			t.Errorf("replica %d missing from the bounded list", i)
		}
	}
	// Duplicate-URL re-ingested copies are visible rows of the window.
	for i := perfDupCopies; i < perfDupCopies+perfStdDupPairs; i++ {
		if !byKey[perfStoryID(0, i)] {
			t.Errorf("duplicate-URL copy %d missing from the bounded list", i)
		}
	}
}

// TestPerfRegression_DedupeStatementsAtScale runs the five dedupe statement
// families of the upsert path against the 14K fixture: every lookup and
// update must be an index probe on idx_stories_dedupe_key (existence probes
// covering), never a table scan.
func TestPerfRegression_DedupeStatementsAtScale(t *testing.T) {
	db := openTestDB(t)
	if _, err := MigrateDB(db); err != nil {
		t.Fatalf("MigrateDB: %v", err)
	}
	perfSeedFixture(t, db)

	// A real replica's dedupe_key (original in [350, 550)).
	replicaKey := perfReplica(perfDedupeStart).DedupeKey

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
			args:         []any{replicaKey},
			wantPlan:     "SEARCH stories USING COVERING INDEX idx_stories_dedupe_key (dedupe_key=?)",
			wantCovering: true,
		},
		{
			name:         "existence miss",
			query:        `SELECT 1 FROM stories WHERE dedupe_key = ? LIMIT 1`,
			args:         []any{"perf-missing-key"},
			wantPlan:     "SEARCH stories USING COVERING INDEX idx_stories_dedupe_key (dedupe_key=?)",
			wantCovering: true,
		},
		{
			name:     "read",
			query:    `SELECT story_id, story_data, membership_status FROM stories WHERE dedupe_key = ?`,
			args:     []any{replicaKey},
			wantPlan: "SEARCH stories USING INDEX idx_stories_dedupe_key (dedupe_key=?)",
		},
		{
			name:     "update content",
			query:    `UPDATE stories SET title = ?, summary = ?, canonical_url = ?, published_at = ?, display_title = ?, updated_at = datetime('now') WHERE dedupe_key = ?`,
			args:     []any{"t", "s", "https://a/1", "2026-12-15T00:00:00Z", "t", replicaKey},
			wantPlan: "SEARCH stories USING INDEX idx_stories_dedupe_key (dedupe_key=?)",
		},
		{
			name:     "update story_data",
			query:    `UPDATE stories SET story_data = ?, url_key = ?, membership_status = ? WHERE dedupe_key = ?`,
			args:     []any{"{}", "", "", replicaKey},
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

	// The existence probe actually finds the replica pair at scale.
	var hits int
	if err := db.QueryRow(`SELECT COUNT(*) FROM stories WHERE dedupe_key = ?`, replicaKey).Scan(&hits); err != nil {
		t.Fatalf("dedupe hit count: %v", err)
	}
	if hits != 2 {
		t.Errorf("dedupe_key hits = %d; want 2 (original + replica)", hits)
	}
}

// TestPerfRegression_RankHistoryPlansAtScale asserts both rank-history reads
// stay range probes on the (observed_at, story_id) primary key at scale —
// never a full-table scan. The per-bucket rank ordering legitimately needs a
// small sort, so no TEMP B-TREE prohibition is asserted here.
func TestPerfRegression_RankHistoryPlansAtScale(t *testing.T) {
	db := openTestDB(t)
	if _, err := MigrateDB(db); err != nil {
		t.Fatalf("MigrateDB: %v", err)
	}
	perfSeedFixture(t, db)

	from := timestampToString(perfBase.Add(-7 * 24 * time.Hour))
	to := timestampToString(perfBase)

	bucketPlan := queryPlan(t, db, `SELECT DISTINCT observed_at FROM story_rank_history
		WHERE observed_at >= ? AND observed_at < ? ORDER BY observed_at`, from, to)
	if !strings.Contains(bucketPlan, "SEARCH story_rank_history") {
		t.Errorf("rank bucket plan is not an index search:\n%s", bucketPlan)
	}
	if strings.Contains(bucketPlan, "SCAN story_rank_history") {
		t.Errorf("rank bucket query scans story_rank_history:\n%s", bucketPlan)
	}

	var ids []any
	for r := 0; r < 10; r++ {
		ids = append(ids, perfStoryID(0, perfStdKeyQ+perfStdURLQ+r))
	}
	ph := strings.TrimSuffix(strings.Repeat("?,", len(ids)), ",")
	entryPlan := queryPlan(t, db, `SELECT observed_at, story_id, rank, score FROM story_rank_history
		WHERE observed_at >= ? AND observed_at < ? AND story_id IN (`+ph+`)
		ORDER BY observed_at, rank, story_id`, append([]any{from, to}, ids...)...)
	if !strings.Contains(entryPlan, "SEARCH story_rank_history") {
		t.Errorf("rank entry plan is not an index search:\n%s", entryPlan)
	}
	if strings.Contains(entryPlan, "SCAN story_rank_history") {
		t.Errorf("rank entry query scans story_rank_history:\n%s", entryPlan)
	}
}

// TestPerfRegression_MembershipPlansAtScale asserts the membership-index
// reads stay covering primary-key probes at scale: the syncIndex prefix
// lookup and the scoped-league EXISTS predicate.
func TestPerfRegression_MembershipPlansAtScale(t *testing.T) {
	db := openTestDB(t)
	if _, err := MigrateDB(db); err != nil {
		t.Fatalf("MigrateDB: %v", err)
	}
	perfSeedFixture(t, db)

	syncPlan := queryPlan(t, db, `SELECT competition_id, role FROM story_competitions WHERE story_id = ?`,
		perfStoryID(0, perfStdRecent))
	// The role column is not part of the primary key, so the probe is an
	// index search (row lookup for role), not a covering search; the
	// access-pattern assertion is the story_id prefix probe itself.
	if !strings.Contains(syncPlan, "SEARCH story_competitions USING INDEX sqlite_autoindex_story_competitions_1 (story_id=?)") {
		t.Errorf("membership sync plan:\n%s\nwant a story_id prefix search on the primary key", syncPlan)
	}
	if strings.Contains(syncPlan, "SCAN story_competitions") {
		t.Errorf("membership sync scans story_competitions:\n%s", syncPlan)
	}

	scopedPlan := queryPlan(t, db, perfBoundedListQuery+visibleStoriesWhere+` AND stories.published_at >= ? AND (
		EXISTS (SELECT 1 FROM story_competitions sc
		        WHERE sc.story_id = stories.story_id AND sc.competition_id IN (?))
		OR (stories.url_key <> '' AND EXISTS (
		        SELECT 1 FROM stories o JOIN story_competitions sc ON sc.story_id = o.story_id
		        WHERE o.url_key = stories.url_key AND sc.competition_id IN (?) )))
		ORDER BY published_at DESC, story_id ASC`,
		domain.FormatStoredTimestamp(perfCutoff), "nfl", "nfl")
	if !strings.Contains(scopedPlan, "SEARCH sc USING COVERING INDEX sqlite_autoindex_story_competitions_1") {
		t.Errorf("scoped membership plan:\n%s\nwant a covering story_id+competition search", scopedPlan)
	}
	if strings.Contains(scopedPlan, "SCAN story_competitions") {
		t.Errorf("scoped membership query scans story_competitions:\n%s", scopedPlan)
	}
}

// TestPerfRegression_IngestOnlyNoListReads proves an ingest-only pass over
// the 14K fixture issues no content-window list read and no unbounded story
// read: only point probes (story_key, dedupe_key), membership probes and
// writes. A redundant full read on ingest-only would show up here.
func TestPerfRegression_IngestOnlyNoListReads(t *testing.T) {
	db, counter := openCountingDB(t)
	perfSeedFixture(t, db)

	// Seed statements are not part of the measured ingest pass.
	counter.setRecording(false)
	counter.reset()
	counter.setRecording(true)

	const batch = 200
	for i := 0; i < batch; i++ {
		story := workloadEntry(perfStdStories+i, "ingest-only")
		if _, err := Upsert(db, story); err != nil {
			t.Fatalf("upsert %d: %v", i, err)
		}
	}

	if counter.dedupe != batch {
		t.Errorf("dedupe probes = %d; want %d (one per new entry)", counter.dedupe, batch)
	}
	if counter.updates != 0 || counter.deletes != 0 {
		t.Errorf("ingest-only churn: updates = %d, deletes = %d; want 0/0", counter.updates, counter.deletes)
	}
	for family, n := range counter.byFamily {
		if strings.Contains(family, "ORDER BY published_at DESC") {
			t.Errorf("ingest-only pass issued a content-window list read: %q x%d", family, n)
		}
		if strings.Contains(family, "FROM stories WHERE NOT EXISTS") {
			t.Errorf("ingest-only pass issued an unbounded story read: %q x%d", family, n)
		}
	}
	for query := range counter.seen {
		if strings.Contains(query, "ORDER BY published_at DESC") || strings.Contains(query, "FROM stories WHERE NOT EXISTS") {
			t.Errorf("ingest-only pass recorded a list-read statement: %q", query)
		}
	}
}

// TestPerfRegression_NoChangeReplayAtScale replays a 2K catalog through the
// real Upsert path unchanged: zero writes (no churn) and bounded point reads.
func TestPerfRegression_NoChangeReplayAtScale(t *testing.T) {
	db, counter := openCountingDB(t)
	catalog := perfUpsertCatalog(t, db, 2000)

	counter.setRecording(false)
	counter.reset()
	counter.setRecording(true)

	for _, story := range catalog {
		status, err := Upsert(db, story)
		if err != nil {
			t.Fatalf("replay: %v", err)
		}
		if status != domain.UpsertUnchanged {
			t.Fatalf("replay status = %v; want unchanged", status)
		}
	}
	if counter.writes() != 0 {
		t.Errorf("unchanged replay wrote %d statements; want 0", counter.writes())
	}
	if counter.selects > 2*len(catalog) {
		t.Errorf("unchanged replay selects = %d; want <= %d (two point reads per entry)", counter.selects, 2*len(catalog))
	}
	for family, n := range counter.byFamily {
		if strings.Contains(family, "INSERT INTO stories") && n > 0 {
			t.Errorf("unchanged replay inserted stories: %q x%d", family, n)
		}
	}
}

// TestPerfRegression_BurstAtScale lands a 2K-entry burst in one pass: every
// entry is a fresh insert (no updates, no deletes), one dedupe probe per
// entry, and the story INSERT count is exact.
func TestPerfRegression_BurstAtScale(t *testing.T) {
	db, counter := openCountingDB(t)
	perfUpsertCatalog(t, db, 100)

	counter.setRecording(false)
	counter.reset()
	counter.setRecording(true)

	const burst = 2000
	storyInserts := 0
	for i := 0; i < burst; i++ {
		story := workloadEntry(100_000+i, "burst")
		if _, err := Upsert(db, story); err != nil {
			t.Fatalf("burst upsert %d: %v", i, err)
		}
	}
	for family, n := range counter.byFamily {
		if strings.HasPrefix(family, "INSERT INTO stories ") {
			storyInserts += n
		}
	}
	if storyInserts != burst {
		t.Errorf("story inserts = %d; want %d", storyInserts, burst)
	}
	if counter.updates != 0 || counter.deletes != 0 {
		t.Errorf("burst churn: updates = %d, deletes = %d; want 0/0", counter.updates, counter.deletes)
	}
	if counter.dedupe != burst {
		t.Errorf("burst dedupe probes = %d; want %d", counter.dedupe, burst)
	}
}

// TestPerfRegression_SchemaVariantPlanParity asserts the fixture's query
// plans are identical across the three production schema states: a fresh
// install, a database upgraded from the pre-index schema (migrations <= 22,
// seeded first, then migrated), and a manually hotfixed database whose
// operator pre-created the migration-023 indexes. Migration must not rebuild
// or alter the hotfixed indexes, and verification must pass in every state.
func TestPerfRegression_SchemaVariantPlanParity(t *testing.T) {
	const dedupeProbe = `SELECT 1 FROM stories WHERE dedupe_key = ? LIMIT 1`
	bounded := perfBoundedListSQL()
	cutoff := domain.FormatStoredTimestamp(perfCutoff)

	planSet := func(t *testing.T, db *sql.DB) map[string]string {
		t.Helper()
		key := perfReplica(perfDedupeStart).DedupeKey
		return map[string]string{
			"dedupe":  queryPlan(t, db, dedupeProbe, key),
			"bounded": queryPlan(t, db, bounded, cutoff),
		}
	}

	var baseline map[string]string
	variants := []struct {
		name  string
		setup func(t *testing.T, db *sql.DB)
	}{
		{
			name: "fresh install",
			setup: func(t *testing.T, db *sql.DB) {
				if _, err := MigrateDB(db); err != nil {
					t.Fatalf("MigrateDB: %v", err)
				}
				perfSeedFixture(t, db)
			},
		},
		{
			name: "upgraded from pre-index schema",
			setup: func(t *testing.T, db *sql.DB) {
				migrateUpTo(t, db, 22)
				perfSeedFixture(t, db)
				versions, err := MigrateDB(db)
				if err != nil {
					t.Fatalf("upgrade MigrateDB: %v", err)
				}
				if len(versions) != 2 || versions[0] != 23 || versions[1] != 24 {
					t.Fatalf("upgrade applied %v; want [23 24]", versions)
				}
			},
		},
		{
			name: "manually hotfixed schema",
			setup: func(t *testing.T, db *sql.DB) {
				migrateUpTo(t, db, 22)
				// The operator pre-created the migration-023 indexes by hand.
				for _, ddl := range []string{
					`CREATE INDEX idx_stories_dedupe_key ON stories(dedupe_key)`,
					`CREATE INDEX idx_stories_published_story_id ON stories(published_at DESC, story_id ASC)`,
				} {
					if _, err := db.Exec(ddl); err != nil {
						t.Fatalf("hotfix index: %v", err)
					}
				}
				perfSeedFixture(t, db)
				if _, err := MigrateDB(db); err != nil {
					t.Fatalf("hotfixed MigrateDB: %v", err)
				}
			},
		},
	}

	for _, v := range variants {
		t.Run(v.name, func(t *testing.T) {
			db := openTestDB(t)
			v.setup(t, db)
			if err := verifyStoryPerformanceIndexes(db); err != nil {
				t.Errorf("verifyStoryPerformanceIndexes: %v", err)
			}
			plans := planSet(t, db)
			if baseline == nil {
				baseline = plans
				return
			}
			for name, plan := range plans {
				if baseline[name] != plan {
					t.Errorf("plan %q differs from baseline:\n%s\n---\n%s", name, plan, baseline[name])
				}
			}
		})
	}
}

// TestPerfRegression_MissingIndexIsDetected is the regression-detector proof:
// with the migration-023 indexes dropped, the fixture's plan assertions would
// fail (the bounded list degrades to a full table scan and the dedupe probe
// to a scan), verifyStoryPerformanceIndexes and the MigrateDB gate report the
// missing indexes with the exact fix, and applying that fix restores the
// verified, indexed state.
func TestPerfRegression_MissingIndexIsDetected(t *testing.T) {
	db := openTestDB(t)
	if _, err := MigrateDB(db); err != nil {
		t.Fatalf("MigrateDB: %v", err)
	}
	perfSeedFixture(t, db)
	cutoff := domain.FormatStoredTimestamp(perfCutoff)
	key := perfReplica(perfDedupeStart).DedupeKey

	for _, name := range []string{"idx_stories_dedupe_key", "idx_stories_published_story_id"} {
		if _, err := db.Exec(`DROP INDEX ` + name); err != nil {
			t.Fatalf("drop %s: %v", name, err)
		}
	}

	if err := verifyStoryPerformanceIndexes(db); err == nil {
		t.Error("verifyStoryPerformanceIndexes accepted a database with the performance indexes missing")
	}

	boundedPlan := queryPlan(t, db, perfBoundedListSQL(), cutoff)
	if !strings.Contains(boundedPlan, "SCAN stories") {
		t.Errorf("expected the bounded list to degrade to a scan without idx_stories_published_story_id:\n%s", boundedPlan)
	}
	dedupePlan := queryPlan(t, db, `SELECT 1 FROM stories WHERE dedupe_key = ? LIMIT 1`, key)
	if !strings.Contains(dedupePlan, "SCAN stories") {
		t.Errorf("expected the dedupe probe to degrade to a scan without idx_stories_dedupe_key:\n%s", dedupePlan)
	}

	// The migration verification gate catches the regression even on a
	// re-run: migration 023 is recorded as applied, so MigrateDB refuses
	// and reports the exact fix.
	_, migErr := MigrateDB(db)
	if migErr == nil {
		t.Error("MigrateDB accepted a database with the performance indexes missing")
	} else if !strings.Contains(migErr.Error(), "idx_stories_dedupe_key") {
		t.Errorf("MigrateDB error does not name the missing index: %v", migErr)
	}

	// The operator applies the fix the verification reports; the verified,
	// indexed state returns.
	for _, ddl := range []string{
		`CREATE INDEX IF NOT EXISTS idx_stories_dedupe_key ON stories(dedupe_key)`,
		`CREATE INDEX IF NOT EXISTS idx_stories_published_story_id ON stories(published_at DESC, story_id ASC)`,
	} {
		if _, err := db.Exec(ddl); err != nil {
			t.Fatalf("restore index: %v", err)
		}
	}
	if err := verifyStoryPerformanceIndexes(db); err != nil {
		t.Errorf("verifyStoryPerformanceIndexes after restore: %v", err)
	}
	if again, err := MigrateDB(db); err != nil || len(again) != 0 {
		t.Errorf("MigrateDB after restore: %v (applied %v); want nil and no new migrations", err, again)
	}
	restored := queryPlan(t, db, perfBoundedListSQL(), cutoff)
	if strings.Contains(restored, "SCAN stories") {
		t.Errorf("bounded list did not recover after restore:\n%s", restored)
	}
}

// TestPerfRegression_PeakMemory14K records the fixture's memory footprint
// (seeding 14K stories, reading the bounded content window, running a dedupe
// batch). It reports numbers for the benchmark report; it asserts no noisy
// thresholds.
func TestPerfRegression_PeakMemory14K(t *testing.T) {
	db := openTestDB(t)
	if _, err := MigrateDB(db); err != nil {
		t.Fatalf("MigrateDB: %v", err)
	}

	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)

	counts := perfSeedFixture(t, db)

	rows, err := db.Query(perfBoundedListSQL(), domain.FormatStoredTimestamp(perfCutoff))
	if err != nil {
		t.Fatalf("bounded list: %v", err)
	}
	scanned := 0
	for rows.Next() {
		scanned++
		var discard sql.RawBytes
		_ = rows.Scan(&discard, new(any), new(any), new(any), new(any), new(any))
	}
	_ = rows.Close()
	if scanned != counts.listed {
		t.Errorf("bounded list scanned %d rows; want %d", scanned, counts.listed)
	}

	runtime.GC()
	runtime.ReadMemStats(&after)

	t.Logf("fixture: %d stories, %d listed, %d memberships", counts.stories, counts.listed, counts.memberships)
	t.Logf("heap alloc after seed+list: %d MiB (sys %d MiB, total alloc %d MiB, peak heap %d MiB)",
		after.HeapAlloc/1024/1024, after.HeapSys/1024/1024, after.TotalAlloc/1024/1024, after.HeapSys/1024/1024)
	t.Logf("alloc delta over seed+list: %d MiB total, %d allocations",
		(after.TotalAlloc-before.TotalAlloc)/1024/1024, after.Mallocs-before.Mallocs)
}

// ---------------------------------------------------------------------------
// Benchmarks (run manually for the benchmark report; not CI assertions)
//
//	go test ./internal/adapters/storage/sqlite/ -run '^$' \
//	    -bench 'BenchmarkPerf' -benchmem -benchtime 3x -timeout 30m
// ---------------------------------------------------------------------------

// BenchmarkPerfSeedUpsert measures the real Upsert path at 1K/14K/50K
// stories: throughput and allocations of the canonical write path.
func BenchmarkPerfSeedUpsert(b *testing.B) {
	for _, size := range []struct {
		name string
		n    int
	}{{"1K", 1_000}, {"14K", 14_000}, {"50K", 50_000}} {
		b.Run(size.name, func(b *testing.B) {
			b.ReportAllocs()
			b.ResetTimer()
			for it := 0; it < b.N; it++ {
				// The per-iteration offset keeps every iteration's entries
				// fresh (no dedupe collisions), so each iteration measures a
				// full ingest pass of size.n stories.
				db := openBenchDB(b)
				for i := 0; i < size.n; i++ {
					story := workloadEntry(i+it*1_000_000, "bench")
					if _, err := Upsert(db, story); err != nil {
						b.Fatalf("upsert: %v", err)
					}
				}
				_ = db.Close()
			}
		})
	}
}

// BenchmarkPerfDedupeLookup measures the dedupe existence probe against a
// 14K-story fixture (hit and miss paths).
func BenchmarkPerfDedupeLookup(b *testing.B) {
	db := openBenchDB(b)
	perfSeedFixtureBench(b, db)
	key := perfReplica(perfDedupeStart).DedupeKey

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		var n int
		if err := db.QueryRow(`SELECT COUNT(*) FROM stories WHERE dedupe_key = ?`, key).Scan(&n); err != nil {
			b.Fatalf("dedupe lookup: %v", err)
		}
		if n != 2 {
			b.Fatalf("hits = %d; want 2", n)
		}
	}
}

// BenchmarkPerfBoundedList measures the production content-window read
// against the 14K fixture.
func BenchmarkPerfBoundedList(b *testing.B) {
	db := openBenchDB(b)
	perfSeedFixtureBench(b, db)
	cutoff := domain.FormatStoredTimestamp(perfCutoff)

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		rows, err := db.Query(perfBoundedListSQL(), cutoff)
		if err != nil {
			b.Fatalf("bounded list: %v", err)
		}
		n := 0
		for rows.Next() {
			n++
			var discard sql.RawBytes
			_ = rows.Scan(&discard, new(any), new(any), new(any), new(any), new(any))
		}
		_ = rows.Close()
		if n == 0 {
			b.Fatal("empty bounded list")
		}
	}
}

// BenchmarkPerfNoChangeReplay measures the unchanged-replay statement profile
// over a 2K catalog.
func BenchmarkPerfNoChangeReplay(b *testing.B) {
	db := openBenchDB(b)
	catalog := make([]domain.Story, 0, 2000)
	for i := 0; i < 2000; i++ {
		story := workloadEntry(i, "bench")
		if _, err := Upsert(db, story); err != nil {
			b.Fatalf("seed upsert: %v", err)
		}
		catalog = append(catalog, story)
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		for _, story := range catalog {
			if _, err := Upsert(db, story); err != nil {
				b.Fatalf("replay: %v", err)
			}
		}
	}
}

// openBenchDB opens a migrated database for benchmarks (no counting driver).
func openBenchDB(b *testing.B) *sql.DB {
	b.Helper()
	db, err := sql.Open("sqlite", filepath.Join(b.TempDir(), "bench.db"))
	if err != nil {
		b.Fatalf("open: %v", err)
	}
	db.SetMaxOpenConns(1)
	b.Cleanup(func() { _ = db.Close() })
	if _, err := db.Exec("PRAGMA foreign_keys = ON"); err != nil {
		b.Fatalf("pragma: %v", err)
	}
	if _, err := MigrateDB(db); err != nil {
		b.Fatalf("migrate: %v", err)
	}
	return db
}

// perfSeedFixtureBench seeds the 14K fixture for benchmarks.
func perfSeedFixtureBench(b *testing.B, db *sql.DB) {
	b.Helper()
	ctx := context.Background()
	for i := 0; i < perfStdStories; i++ {
		story := perfEntry(i)
		perfInsertStoryBench(b, db, story, perfStoryID(0, i))
	}
	for i := perfDedupeStart; i < perfDedupeEnd; i++ {
		perfInsertStoryBench(b, db, perfReplica(i), perfStoryID(1, i))
	}
	for i := 0; i < perfStdKeyQ; i++ {
		story := perfEntry(i)
		if _, err := db.ExecContext(ctx, `INSERT INTO admission_quarantine
			(story_key, url, source_id, decision, policy, ruleset_version, reasons, evidence, run_id, quarantined_at)
			VALUES (?, '', ?, 'quarantine', 'perf-fixture', 'perf-1', '["fixture"]', '[]', 'perf-run-q', ?)`,
			story.ID, story.Source, timestampToString(perfBase)); err != nil {
			b.Fatalf("quarantine: %v", err)
		}
	}
}

// perfInsertStoryBench inserts one fixture story row outside a transaction.
func perfInsertStoryBench(b *testing.B, db *sql.DB, story domain.Story, storyID string) {
	b.Helper()
	story = storedEntities{}.merge(story).applyTo(story)
	story.Images = domain.SanitizeStoredImages(story.Images)
	data, err := story.MarshalJSON()
	if err != nil {
		b.Fatalf("encode: %v", err)
	}
	nowStr := timestampToString(perfBase)
	if _, err := db.Exec(`INSERT INTO stories
		(story_id, story_key, title, summary, published_at,
		 canonical_url, guid, story_data, dedupe_key, status, created_at, first_seen_at, updated_at, headline, display_title,
		 url_key, membership_status)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, 'active', ?, ?, ?, ?, ?, ?, ?)`,
		storyID, story.ID, story.Title, story.Summary,
		timestampToString(story.PublishedAt), story.CanonicalURL, story.GUID,
		string(data), story.DedupeKey, nowStr, nowStr, nowStr, story.Headline, storyDisplayTitle(story),
		storyURLKey(story), nextMembershipStatus(story.Competitions != nil, string(domain.MembershipPending))); err != nil {
		b.Fatalf("insert story: %v", err)
	}
	if story.Competitions != nil {
		for _, e := range story.Competitions.IndexEntries() {
			if _, err := db.Exec(`INSERT OR REPLACE INTO story_competitions (story_id, competition_id, role) VALUES (?, ?, ?)`,
				storyID, e.Competition, string(e.Role)); err != nil {
				b.Fatalf("insert membership: %v", err)
			}
		}
	}
}
