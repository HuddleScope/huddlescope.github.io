package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	_ "modernc.org/sqlite"

	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
)

// Issue #427: bounded time-range reads for clustering and publication.

func windowFixture(t *testing.T) (*Repository, domain.ContentWindow, time.Time) {
	t.Helper()
	repo := newMembershipRepo(t)
	asOf := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	return repo, domain.NewContentWindow(asOf, domain.DefaultContentRetentionDays), asOf
}

func storyIDs(stories []domain.Story) []string {
	ids := make([]string, 0, len(stories))
	for _, s := range stories {
		ids = append(ids, s.ID)
	}
	return ids
}

func assertIDs(t *testing.T, got []domain.Story, want ...string) {
	t.Helper()
	sort.Strings(want)
	ids := storyIDs(got)
	sort.Strings(ids)
	if strings.Join(ids, ",") != strings.Join(want, ",") {
		t.Fatalf("ids = %v; want %v", ids, want)
	}
}

// TestListScoped_BoundedWindowInclusiveBoundsAndFuture: both bounds are
// inclusive, a date beyond the clock skew and a missing date are withheld, and
// the explicit full-history read still returns every row.
func TestListScoped_BoundedWindowInclusiveBoundsAndFuture(t *testing.T) {
	repo, window, asOf := windowFixture(t)
	from, until := window.From(), window.Until()

	seeds := []domain.Story{
		feedEntry("at-from", "s", "https://example.com/at-from", from),
		feedEntry("before-from", "s", "https://example.com/before-from", from.Add(-time.Second)),
		feedEntry("at-until", "s", "https://example.com/at-until", until),
		feedEntry("after-until", "s", "https://example.com/after-until", until.Add(time.Second)),
		feedEntry("old", "s", "https://example.com/old", from.Add(-24*time.Hour)),
		feedEntry("far-future", "s", "https://example.com/far-future", asOf.Add(48*time.Hour)),
		feedEntry("undated", "s", "https://example.com/undated", time.Time{}),
	}
	for _, s := range seeds {
		if _, err := repo.Upsert(s); err != nil {
			t.Fatalf("upsert %s: %v", s.ID, err)
		}
	}

	got, err := repo.ListScoped(context.Background(), window.Scope(nil))
	if err != nil {
		t.Fatalf("ListScoped: %v", err)
	}
	assertIDs(t, got, "at-from", "at-until")
	if len(got) == 2 && (got[0].ID != "at-until" || got[1].ID != "at-from") {
		t.Errorf("order = %v; want newest first", storyIDs(got))
	}

	all, err := repo.List()
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(all) != len(seeds) {
		t.Errorf("full-history List = %d stories; want %d", len(all), len(seeds))
	}
}

// TestListScoped_WindowAndLeagueScope: the window composes with the league
// filter, so a selective export reads only that league's recent stories.
func TestListScoped_WindowAndLeagueScope(t *testing.T) {
	repo, window, asOf := windowFixture(t)
	seeds := []domain.Story{
		feedEntry("nfl-recent", "s1", "https://example.com/nfl-recent", asOf.Add(-time.Hour), "nfl"),
		feedEntry("cfl-recent", "s2", "https://example.com/cfl-recent", asOf.Add(-2*time.Hour), "cfl"),
		feedEntry("nfl-old", "s3", "https://example.com/nfl-old", asOf.Add(-40*24*time.Hour), "nfl"),
	}
	for _, s := range seeds {
		if _, err := repo.Upsert(s); err != nil {
			t.Fatalf("upsert %s: %v", s.ID, err)
		}
	}

	global, err := repo.ListScoped(context.Background(), window.Scope(nil))
	if err != nil {
		t.Fatalf("global scope: %v", err)
	}
	assertIDs(t, global, "nfl-recent", "cfl-recent")

	nfl, err := repo.ListScoped(context.Background(), window.Scope([]string{"nfl"}))
	if err != nil {
		t.Fatalf("nfl scope: %v", err)
	}
	assertIDs(t, nfl, "nfl-recent")
}

// TestListScoped_QuarantineAppliesToWindow: a quarantined story (by key or by
// canonical URL) stays hidden from the bounded read.
func TestListScoped_QuarantineAppliesToWindow(t *testing.T) {
	repo, window, asOf := windowFixture(t)
	hidden := feedEntry("hidden-key", "s", "https://example.com/hidden", asOf.Add(-time.Hour))
	hiddenURL := feedEntry("hidden-url", "s", "https://example.com/hidden-url", asOf.Add(-time.Hour))
	visible := feedEntry("visible", "s", "https://example.com/visible", asOf.Add(-time.Hour))
	for _, s := range []domain.Story{hidden, hiddenURL, visible} {
		if _, err := repo.Upsert(s); err != nil {
			t.Fatalf("upsert %s: %v", s.ID, err)
		}
	}
	for _, row := range []struct{ key, url string }{
		{"hidden-key", ""},
		{"other", "https://example.com/hidden-url"},
	} {
		if _, err := repo.DB().Exec(`INSERT INTO admission_quarantine
			(story_key, url, source_id, decision, policy, ruleset_version, run_id)
			VALUES (?, ?, 's', 'reject', 'strict', 'r1', 'test')`, row.key, row.url); err != nil {
			t.Fatalf("quarantine: %v", err)
		}
	}

	got, err := repo.ListScoped(context.Background(), window.Scope(nil))
	if err != nil {
		t.Fatalf("ListScoped: %v", err)
	}
	assertIDs(t, got, "visible")
}

// TestListScoped_MixedAgeGroup: a persisted group whose first publication is
// older than the window is still selected when a linked article is inside it;
// a group with only expired articles is not.
//
// The rows are written directly: Upsert keys its dedupe lookup on dedupe_key,
// and every group carries the same empty key, so it can only round-trip one
// persisted group per database. The storage shape the bounded read must
// support is the one written here.
func TestListScoped_MixedAgeGroup(t *testing.T) {
	repo, window, asOf := windowFixture(t)
	from := window.From()

	seedGroup := func(id string, published time.Time, members ...struct {
		id string
		at time.Time
	}) {
		t.Helper()
		payload, err := json.Marshal(domain.Story{
			ID: id, Title: "game recap", PublishedAt: published,
			FirstSeenAt: published, UpdatedAt: published,
		})
		if err != nil {
			t.Fatalf("marshal group: %v", err)
		}
		storyID := uuid.NewString()
		if _, err := repo.DB().Exec(`INSERT INTO stories (story_id, story_key, title, summary, published_at, status, story_data, dedupe_key)
			VALUES (?, ?, 'game recap', 's', ?, 'active', ?, '')`,
			storyID, id, domain.FormatStoredTimestamp(published), string(payload)); err != nil {
			t.Fatalf("insert group %s: %v", id, err)
		}
		for _, m := range members {
			if _, err := repo.DB().Exec(`INSERT INTO articles (article_id, source_id, url, title, published_at, first_seen_at)
				VALUES (?, 'espn', ?, 'game recap', ?, ?)`,
				m.id, "https://example.com/"+m.id, domain.FormatStoredTimestamp(m.at), domain.FormatStoredTimestamp(m.at)); err != nil {
				t.Fatalf("insert member %s: %v", m.id, err)
			}
			if _, err := repo.DB().Exec(`INSERT INTO story_articles (story_id, article_id) VALUES (?, ?)`, storyID, m.id); err != nil {
				t.Fatalf("link member %s: %v", m.id, err)
			}
		}
	}
	type member struct {
		id string
		at time.Time
	}
	seedGroup("mixed-group", from.Add(-48*time.Hour),
		member{"member-old", from.Add(-48 * time.Hour)},
		member{"member-new", asOf.Add(-time.Hour)},
	)
	seedGroup("expired-group", from.Add(-72*time.Hour),
		member{"member-expired", from.Add(-72 * time.Hour)},
	)

	got, err := repo.ListScoped(context.Background(), window.Scope(nil))
	if err != nil {
		t.Fatalf("ListScoped: %v", err)
	}
	assertIDs(t, got, "mixed-group")

	report, err := repo.ReportStoryWindow(context.Background(), window.Scope(nil))
	if err != nil {
		t.Fatalf("ReportStoryWindow: %v", err)
	}
	if report.Groups != 1 {
		t.Errorf("report.Groups = %d; want 1", report.Groups)
	}
}

// TestListScoped_WindowPlanUsesPublishedIndex: the range query is served by
// the (published_at DESC, story_id ASC) index in the required order, without a
// temporary sort, and never wraps the indexed column in a date function.
func TestListScoped_WindowPlanUsesPublishedIndex(t *testing.T) {
	repo := newMembershipRepo(t)
	plan := queryPlan(t, repo.DB(), `SELECT story_id, story_data, display_title, url_key, first_seen_at, published_at
		FROM stories WHERE `+visibleStoriesWhere+`
		AND stories.published_at >= ? AND stories.published_at <= ?
		ORDER BY published_at DESC, story_id ASC`, "2026-11-24T12:00:00Z", "2026-12-08T12:05:00Z")
	if !strings.Contains(plan, "idx_stories_published_story_id") {
		t.Errorf("plan does not use the published index:\n%s", plan)
	}
	if strings.Contains(plan, "TEMP B-TREE") {
		t.Errorf("plan needs a temporary sort:\n%s", plan)
	}
	if !strings.Contains(plan, "published_at>? AND published_at<?") {
		t.Errorf("plan is not a bounded index range:\n%s", plan)
	}

	// A league-scoped window read (selective export) keeps the same index and
	// order.
	plan = queryPlan(t, repo.DB(), `SELECT story_id, story_data, display_title, url_key, first_seen_at, published_at
		FROM stories WHERE `+visibleStoriesWhere+` AND `+scopedCompetitionPredicate(1)+`
		AND stories.published_at >= ? AND stories.published_at <= ?
		ORDER BY published_at DESC, story_id ASC`, "nfl", "nfl", "2026-11-24T12:00:00Z", "2026-12-08T12:05:00Z")
	if !strings.Contains(plan, "idx_stories_published_story_id") || strings.Contains(plan, "TEMP B-TREE") {
		t.Errorf("league-scoped plan is not the ordered index range:\n%s", plan)
	}
}

// TestListScoped_ProductionSizedFixture: a production-sized table still
// returns exactly the in-window stories through the bounded read.
func TestListScoped_ProductionSizedFixture(t *testing.T) {
	if testing.Short() {
		t.Skip("production-sized fixture")
	}
	repo := newMembershipRepo(t)
	asOf := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	window := domain.NewContentWindow(asOf, domain.DefaultContentRetentionDays)
	// The 2026-12-08 production distribution: 14,124 stored stories, 10,349
	// inside the 14-day window (73.2%) and 3,775 older.
	const total, recent = 14124, 10349

	tx, err := repo.DB().Begin()
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	for i := 0; i < total; i++ {
		var published time.Time
		if i < recent {
			// Spread the in-window rows evenly over the window: the oldest is
			// still published after From.
			published = asOf.Add(-time.Duration(int64(window.Retention)/int64(recent)) * time.Duration(i))
		} else {
			published = window.From().Add(-time.Duration(i-recent+1) * time.Minute)
		}
		key := "story-" + itoa(i)
		payload, err := json.Marshal(domain.Story{
			ID: key, Title: "headline " + key, PublishedAt: published,
			FirstSeenAt: published, UpdatedAt: published,
		})
		if err != nil {
			_ = tx.Rollback()
			t.Fatalf("marshal %d: %v", i, err)
		}
		if _, err := tx.Exec(`INSERT INTO stories (story_id, story_key, title, summary, published_at, status, story_data)
			VALUES (?, ?, ?, 's', ?, 'active', ?)`,
			uuidLike(i), key, "headline "+key, domain.FormatStoredTimestamp(published), string(payload)); err != nil {
			_ = tx.Rollback()
			t.Fatalf("seed %d: %v", i, err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("commit: %v", err)
	}

	got, err := repo.ListScoped(context.Background(), window.Scope(nil))
	if err != nil {
		t.Fatalf("ListScoped: %v", err)
	}
	report, err := repo.ReportStoryWindow(context.Background(), window.Scope(nil))
	if err != nil {
		t.Fatalf("ReportStoryWindow: %v", err)
	}
	if len(got) != recent {
		t.Fatalf("in-window stories = %d; want %d (report %+v)", len(got), recent, report)
	}
	if report.Stored != total || report.InWindow != recent || report.Expired != total-recent {
		t.Errorf("report = %+v; want stored=%d inWindow=%d expired=%d", report, total, recent, total-recent)
	}
}

func itoa(i int) string {
	if i == 0 {
		return "0"
	}
	var b []byte
	for i > 0 {
		b = append([]byte{byte('0' + i%10)}, b...)
		i /= 10
	}
	return string(b)
}

func uuidLike(i int) string {
	s := "00000000-0000-0000-0000-" + strings.Repeat("0", 12)
	digits := itoa(i)
	return s[:len(s)-len(digits)] + digits
}

// TestAuditAndRepairStoryTimestamps: legacy formats are audited and safely
// canonicalized; unparseable and missing values are reported, never guessed;
// a future date keeps its instant (the window withholds it, it is not clamped).
func TestAuditAndRepairStoryTimestamps(t *testing.T) {
	db, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "timestamps.db"))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	// A permissive table models a database written by an older schema; the
	// audit/repair functions only read story_id/story_key/published_at.
	if _, err := db.Exec(`CREATE TABLE stories (
		story_id TEXT PRIMARY KEY, story_key TEXT NOT NULL, published_at TEXT NOT NULL)`); err != nil {
		t.Fatalf("create: %v", err)
	}
	rows := []struct{ id, key, stored string }{
		{"id-canonical", "k1", "2026-12-01T00:00:00Z"},
		{"id-offset", "k2", "2026-12-01T02:00:00+02:00"},
		{"id-legacy", "k3", "2026-12-01 00:00:00"},
		{"id-bad", "k4", "not-a-date"},
		{"id-missing", "k5", "0001-01-01T00:00:00Z"},
		{"id-future", "k6", "2027-06-01T00:00:00Z"},
	}
	for _, r := range rows {
		if _, err := db.Exec(`INSERT INTO stories (story_id, story_key, published_at) VALUES (?, ?, ?)`, r.id, r.key, r.stored); err != nil {
			t.Fatalf("seed %s: %v", r.id, err)
		}
	}
	asOf := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)

	audit, err := AuditStoryTimestampsDB(context.Background(), db, asOf)
	if err != nil {
		t.Fatalf("Audit: %v", err)
	}
	if audit.Scanned != len(rows) || audit.Canonical != 1 {
		t.Fatalf("audit = %d scanned, %d canonical; want %d, 1", audit.Scanned, audit.Canonical, len(rows))
	}
	issues := map[string]string{}
	for _, a := range audit.Anomalies {
		issues[a.StoryID] = a.Issue
	}
	want := map[string]string{
		"id-offset":  TimestampNonCanonical,
		"id-legacy":  TimestampNonCanonical,
		"id-bad":     TimestampUnparseable,
		"id-missing": TimestampMissing,
		"id-future":  TimestampFuture,
	}
	for id, issue := range want {
		if issues[id] != issue {
			t.Errorf("%s issue = %q; want %q", id, issues[id], issue)
		}
	}
	for _, a := range audit.Anomalies {
		if a.StoryID == "id-offset" && a.Canonical != "2026-12-01T00:00:00Z" {
			t.Errorf("offset canonical = %q; want the same instant in UTC", a.Canonical)
		}
		if a.StoryID == "id-offset" && a.StoryKey != "k2" {
			t.Errorf("offset story key = %q; want k2", a.StoryKey)
		}
	}

	dry, err := RepairStoryTimestampsDB(context.Background(), db, asOf, true)
	if err != nil {
		t.Fatalf("dry repair: %v", err)
	}
	if dry.Repaired != 2 || !dry.DryRun {
		t.Errorf("dry repair = %d repaired, dryRun=%v; want 2, true", dry.Repaired, dry.DryRun)
	}
	if got := storedTimestamp(t, db, "id-offset"); got != "2026-12-01T02:00:00+02:00" {
		t.Errorf("dry run wrote %q", got)
	}

	applied, err := RepairStoryTimestampsDB(context.Background(), db, asOf, false)
	if err != nil {
		t.Fatalf("repair: %v", err)
	}
	if applied.Repaired != 2 {
		t.Errorf("repaired = %d; want 2", applied.Repaired)
	}
	for id, wantStored := range map[string]string{
		"id-offset":  "2026-12-01T00:00:00Z",
		"id-legacy":  "2026-12-01T00:00:00Z",
		"id-bad":     "not-a-date",
		"id-missing": "0001-01-01T00:00:00Z",
		"id-future":  "2027-06-01T00:00:00Z",
	} {
		if got := storedTimestamp(t, db, id); got != wantStored {
			t.Errorf("%s stored = %q; want %q", id, got, wantStored)
		}
	}

	after, err := AuditStoryTimestampsDB(context.Background(), db, asOf)
	if err != nil {
		t.Fatalf("audit after repair: %v", err)
	}
	if len(after.Anomalies) != 3 {
		t.Errorf("anomalies after repair = %d; want 3 (unparseable, missing, future): %+v", len(after.Anomalies), after.Anomalies)
	}
}

func storedTimestamp(t *testing.T, db *sql.DB, storyID string) string {
	t.Helper()
	var stored string
	if err := db.QueryRow(`SELECT published_at FROM stories WHERE story_id = ?`, storyID).Scan(&stored); err != nil {
		t.Fatalf("read %s: %v", storyID, err)
	}
	return stored
}

// Issue #446: an audited anomaly carries the per-source diagnostic — the
// source of the story's earliest stored article. A database without the
// article link schema keeps an empty Source and never fails the audit.
func TestAuditTimestampsReportsSource(t *testing.T) {
	db, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "source.db"))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	for _, stmt := range []string{
		`CREATE TABLE stories (story_id TEXT PRIMARY KEY, story_key TEXT NOT NULL, published_at TEXT NOT NULL)`,
		`CREATE TABLE articles (article_id TEXT PRIMARY KEY, source_id TEXT NOT NULL, published_at TEXT NOT NULL)`,
		`CREATE TABLE story_articles (story_id TEXT NOT NULL, article_id TEXT NOT NULL)`,
	} {
		if _, err := db.Exec(stmt); err != nil {
			t.Fatalf("create: %v", err)
		}
	}
	if _, err := db.Exec(`INSERT INTO stories (story_id, story_key, published_at) VALUES ('s1', 'k1', '2027-06-01T00:00:00Z')`); err != nil {
		t.Fatalf("seed story: %v", err)
	}
	for _, a := range []struct{ id, source, at string }{
		{"a2", "espn", "2026-12-08T10:00:00Z"},
		{"a1", "pr-report", "2026-12-07T10:00:00Z"},
	} {
		if _, err := db.Exec(`INSERT INTO articles (article_id, source_id, published_at) VALUES (?, ?, ?)`, a.id, a.source, a.at); err != nil {
			t.Fatalf("seed article: %v", err)
		}
		if _, err := db.Exec(`INSERT INTO story_articles (story_id, article_id) VALUES ('s1', ?)`, a.id); err != nil {
			t.Fatalf("seed link: %v", err)
		}
	}

	audit, err := AuditStoryTimestampsDB(context.Background(), db, time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatalf("audit: %v", err)
	}
	if len(audit.Anomalies) != 1 || audit.Anomalies[0].StoryID != "s1" {
		t.Fatalf("anomalies = %+v; want exactly s1", audit.Anomalies)
	}
	if audit.Anomalies[0].Issue != TimestampFuture {
		t.Errorf("issue = %q; want %q", audit.Anomalies[0].Issue, TimestampFuture)
	}
	if audit.Anomalies[0].Source != "pr-report" {
		t.Errorf("source = %q; want pr-report (the earliest article)", audit.Anomalies[0].Source)
	}
}
