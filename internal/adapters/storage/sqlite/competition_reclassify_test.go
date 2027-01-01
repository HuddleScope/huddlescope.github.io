package sqlite

import (
	"context"
	"database/sql"
	"testing"

	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
)

// Issue #667 (HS-062): ListClassifiableStories feeds the competition
// reclassification planner; the rewrite it plans goes through the same
// conditional write path as the backfill.

func TestListClassifiableStories_FieldsAndFilters(t *testing.T) {
	db := openTestDB(t)
	if _, err := MigrateDB(db); err != nil {
		t.Fatal(err)
	}
	store := NewMembershipStoreFromDB(db)
	ctx := context.Background()

	const baylorData = `{"title":"Traylor Adds Zach Brown as Special Teams Coordinator","summary":"Waco","url":"https://baylorbears.com/news/2027/1/1/football-x","source":"official-baylor-bears","publishedAt":"2027-01-01T10:00:00Z","firstSeenAt":"2027-01-01T10:00:00Z","updatedAt":"2027-01-01T10:00:00Z","admission":{"rulesetVersion":"4","policy":"team_dedicated","decision":"accept_nfl","categories":["Staff Hires"]},"competitions":{"hints":["ncaa-fbs"],"classified":["nfl"],"primary":"nfl"}}`
	seedClassifiableStory(t, db, "00000000-0000-0000-0000-0000000000b1", "k1", "https://baylorbears.com/news/2027/1/1/football-x", "Traylor adds coordinator", baylorData, "assigned")
	// A quarantined story is never listed.
	seedClassifiableStory(t, db, "00000000-0000-0000-0000-0000000000b2", "k2", "https://baylorbears.com/news/2027/1/1/football-y", "Another story", baylorData, "assigned")
	if _, err := db.Exec(`INSERT INTO admission_quarantine (story_key, url, decision, policy, ruleset_version, run_id) VALUES ('k2', '', 'reject_non_nfl', 'strict', '4', 'run-x')`); err != nil {
		t.Fatalf("seed quarantine: %v", err)
	}
	// A pending row is listed but with its status.
	seedClassifiableStory(t, db, "00000000-0000-0000-0000-0000000000b3", "k3", "https://baylorbears.com/news/2027/1/1/football-z", "Pending story", `{"source":"official-baylor-bears","publishedAt":"2027-01-01T10:00:00Z","firstSeenAt":"2027-01-01T10:00:00Z","updatedAt":"2027-01-01T10:00:00Z"}`, "pending")

	recs, err := store.ListClassifiableStories(ctx)
	if err != nil {
		t.Fatalf("ListClassifiableStories: %v", err)
	}
	if len(recs) != 2 {
		t.Fatalf("records = %d, want 2 (quarantined excluded): %+v", len(recs), recs)
	}
	r := recs[0]
	if r.StoryKey != "k1" || r.SourceID != "official-baylor-bears" || r.Status != domain.MembershipAssigned {
		t.Errorf("record = %+v", r)
	}
	if r.Membership == nil || r.Membership.Primary != "nfl" || len(r.Membership.Hints) != 1 {
		t.Errorf("membership = %+v", r.Membership)
	}
	if len(r.Categories) != 1 || r.Categories[0] != "Staff Hires" {
		t.Errorf("categories = %v", r.Categories)
	}
	if r.StoryData == "" || r.Title == "" {
		t.Errorf("record payload/title empty: %+v", r)
	}
}

func TestCompetitionReclassify_ApplyAndRollback(t *testing.T) {
	db := openTestDB(t)
	if _, err := MigrateDB(db); err != nil {
		t.Fatal(err)
	}
	store := NewMembershipStoreFromDB(db)
	ctx := context.Background()

	const badData = `{"title":"Traylor Adds Zach Brown as Special Teams Coordinator","url":"https://baylorbears.com/news/2027/1/1/football-x","source":"official-baylor-bears","competitions":{"hints":["ncaa-fbs"],"classified":["nfl"],"primary":"nfl"}}`
	seedClassifiableStory(t, db, "00000000-0000-0000-0000-0000000000b1", "k1", "https://baylorbears.com/news/2027/1/1/football-x", "Traylor adds coordinator", badData, "assigned")

	data, urlKey, status := storyState(t, db, "k1")
	next, err := domain.SetCompetitionsInStoryData([]byte(badData), &domain.CompetitionMembership{Hints: []string{"ncaa-fbs"}, Classified: []string{"ncaa-fbs"}, Primary: "ncaa-fbs"})
	if err != nil {
		t.Fatalf("SetCompetitionsInStoryData: %v", err)
	}
	change := domain.MembershipChange{
		Table: "stories", Key: "k1", Primary: "ncaa-fbs", Reason: domain.ReasonReclassified,
		Prev: domain.MembershipRowState{URLKey: urlKey, Status: domain.MembershipStatus(status), StoryData: data},
		Next: domain.MembershipRowState{URLKey: urlKey, Status: domain.MembershipAssigned, StoryData: string(next)},
	}
	n, _, err := store.ApplyBackfill(ctx, []domain.MembershipChange{change}, 10, nil)
	if err != nil || n != 1 {
		t.Fatalf("ApplyBackfill: n=%d err=%v", n, err)
	}
	m := storyMembership(t, db, "k1")
	if m == nil || m.Primary != "ncaa-fbs" {
		t.Fatalf("stored membership after apply = %+v", m)
	}
	var indexed int
	if err := db.QueryRow(`SELECT COUNT(*) FROM story_competitions WHERE story_id = (SELECT story_id FROM stories WHERE story_key = 'k1') AND competition_id = 'ncaa-fbs' AND role = 'primary'`).Scan(&indexed); err != nil {
		t.Fatal(err)
	}
	if indexed != 1 {
		t.Errorf("league index not synced: %d rows", indexed)
	}

	// Rollback restores the stored NFL membership.
	if _, err := store.Restore(ctx, []domain.MembershipChange{change}, 10); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	m = storyMembership(t, db, "k1")
	if m == nil || m.Primary != "nfl" {
		t.Errorf("membership after rollback = %+v", m)
	}
}
func seedClassifiableStory(t *testing.T, db *sql.DB, id, key, url, displayTitle, data, status string) {
	t.Helper()
	if _, err := db.Exec(`INSERT INTO stories (story_id, story_key, title, headline, guid, summary, canonical_url, published_at, first_seen_at, updated_at, dedupe_key, story_data, display_title, membership_status)
		VALUES (?, ?, 't', '', '', 's', ?, '2027-01-01T10:00:00Z', '2027-01-01T10:00:00Z', '2027-01-01T10:00:00Z', ?, ?, ?, ?)`,
		id, key, url, "dl-"+id, data, displayTitle, status); err != nil {
		t.Fatalf("seed story %s: %v", key, err)
	}
}
