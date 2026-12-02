package sqlite

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
)

func admissionTestRepo(t *testing.T) (*Repository, *AdmissionStore) {
	t.Helper()
	repo, err := NewRepository(filepath.Join(t.TempDir(), "hs.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = repo.Close() })
	return repo, NewAdmissionStoreFromDB(repo.DB())
}

func upsertEntry(t *testing.T, repo *Repository, e domain.FeedEntry) domain.Story {
	t.Helper()
	st := domain.Story{}.Canonicalize(e)
	if _, err := repo.Upsert(st); err != nil {
		t.Fatal(err)
	}
	return st
}

func listedKeys(t *testing.T, repo *Repository) map[string]bool {
	t.Helper()
	stories, err := repo.List()
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]bool{}
	for _, s := range stories {
		out[s.ID] = true
	}
	return out
}

const nbaURL = "https://www.profootballnetwork.com/nba/luka-doncic-lakers-future-fans-react/"

func TestAdmissionStore_QuarantineHidesAndIsIdempotent(t *testing.T) {
	ctx := context.Background()
	repo, store := admissionTestRepo(t)
	at := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
	bad := upsertEntry(t, repo, domain.FeedEntry{Source: "pfn", GUID: "a", PublishedAt: at, Title: "Lakers fans react", URL: nbaURL})
	good := upsertEntry(t, repo, domain.FeedEntry{Source: "pfn", GUID: "b", PublishedAt: at, Title: "Falcons sign kicker",
		URL: "https://www.profootballnetwork.com/nfl/falcons-kicker/"})

	entry := domain.QuarantineEntry{StoryKey: bad.ID, URL: bad.URL, SourceID: "pfn", Decision: domain.RelevanceRejectNonNFL,
		Policy: domain.AdmissionStrict, RulesetVersion: "3", Reasons: []string{"url_non_nfl_section"}, RunID: "r1", QuarantinedAt: at}
	n, err := store.Quarantine(ctx, []domain.QuarantineEntry{entry})
	if err != nil || n != 1 {
		t.Fatalf("quarantine: %d %v", n, err)
	}
	if n, _ := store.Quarantine(ctx, []domain.QuarantineEntry{entry}); n != 0 {
		t.Fatalf("repeat quarantine inserted %d", n)
	}
	keys := listedKeys(t, repo)
	if keys[bad.ID] || !keys[good.ID] {
		t.Fatalf("listed %v", keys)
	}
	if c, _ := repo.Count(); c != 1 {
		t.Fatalf("count %d, want 1 (quarantined rows are not counted)", c)
	}
	ctxList, err := ListWithCtx(ctx, repo.DB())
	if err != nil || len(ctxList) != 1 {
		t.Fatalf("ListWithCtx: %d %v", len(ctxList), err)
	}

	recs, err := store.ListStoredRecords(ctx)
	if err != nil || len(recs) != 2 {
		t.Fatalf("records: %d %v", len(recs), err)
	}
	for _, r := range recs {
		if r.Quarantined != (r.StoryKey == bad.ID) {
			t.Errorf("record %s quarantined=%t", r.StoryKey, r.Quarantined)
		}
	}

	// A rollback of another run never lifts it; its own run does.
	if n, _ := store.ReleaseQuarantine(ctx, "other", []string{bad.ID}); n != 0 {
		t.Fatalf("released by another run: %d", n)
	}
	if n, _ := store.ReleaseQuarantine(ctx, "r1", []string{bad.ID}); n != 1 {
		t.Fatalf("release: %d", n)
	}
	if !listedKeys(t, repo)[bad.ID] {
		t.Fatal("released story not listed")
	}
}

func TestAdmissionStore_NoResurrection(t *testing.T) {
	ctx := context.Background()
	repo, store := admissionTestRepo(t)
	at := time.Now().UTC().AddDate(0, 0, -120)
	bad := upsertEntry(t, repo, domain.FeedEntry{Source: "pfn", GUID: "a", PublishedAt: at, Title: "Lakers fans react", URL: nbaURL})
	old := timestampToString(at)
	if _, err := repo.DB().Exec(`UPDATE stories SET first_seen_at = ?, created_at = ?`, old, old); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Quarantine(ctx, []domain.QuarantineEntry{{StoryKey: bad.ID, URL: bad.URL, Decision: domain.RelevanceRejectNonNFL,
		Policy: domain.AdmissionStrict, RulesetVersion: "3", RunID: "r1", QuarantinedAt: at}}); err != nil {
		t.Fatal(err)
	}

	// Retention: package the expiring rows, archive them, import the
	// package back (INSERT OR REPLACE into the hot tables).
	pkg := filepath.Join(t.TempDir(), "pkg.tar.gz")
	rep, err := exportForTest(repo.DB(), pkg, domain.NewRetentionPolicy())
	if err != nil || rep.Rows["stories"] != 1 {
		t.Fatalf("export: %+v %v", rep, err)
	}
	if _, err := ArchiveOldDB(repo.DB(), domain.NewRetentionPolicy().RetentionDays, 1000); err != nil {
		t.Fatal(err)
	}
	if _, err := importForTest(repo.DB(), pkg); err != nil {
		t.Fatal(err)
	}
	if listedKeys(t, repo)[bad.ID] {
		t.Fatal("retention import resurrected a quarantined story")
	}

	// Re-ingest of the same entry, and a copy under a new story key with
	// the same URL, stay hidden.
	upsertEntry(t, repo, domain.FeedEntry{Source: "pfn", GUID: "a", PublishedAt: at, Title: "Lakers fans react", URL: nbaURL})
	copyStory := upsertEntry(t, repo, domain.FeedEntry{Source: "pfn", GUID: "a2", PublishedAt: at.Add(time.Hour), Title: "Lakers fans react again", URL: nbaURL})
	keys := listedKeys(t, repo)
	if keys[bad.ID] || keys[copyStory.ID] {
		t.Fatalf("re-ingest resurrected a quarantined URL: %v", keys)
	}
}

func TestAdmissionStore_RewriteTeamsIsConditional(t *testing.T) {
	ctx := context.Background()
	repo, store := admissionTestRepo(t)
	at := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
	st := domain.Story{}.Canonicalize(domain.FeedEntry{Source: "pft-nbc", GUID: "h", PublishedAt: at,
		Title: "Commanders hire former Falcons coordinator", URL: "https://x.test/nfl/h"})
	st.Teams = []string{"atlanta-falcons", "washington-commanders"}
	if _, err := repo.Upsert(st); err != nil {
		t.Fatal(err)
	}
	// Legacy "entities" key, merged into Teams on read, must not survive.
	if _, err := repo.DB().Exec(`UPDATE stories SET story_data = json_set(story_data, '$.entities', json('["atlanta-falcons"]'))`); err != nil {
		t.Fatal(err)
	}
	rw := domain.TeamRewrite{StoryKey: st.ID, Before: []string{"washington-commanders", "atlanta-falcons"}, After: []string{"washington-commanders"}}
	if n, err := store.RewriteTeams(ctx, []domain.TeamRewrite{rw}); err != nil || n != 1 {
		t.Fatalf("rewrite: %d %v", n, err)
	}
	if n, _ := store.RewriteTeams(ctx, []domain.TeamRewrite{rw}); n != 0 {
		t.Fatalf("repeat rewrite changed %d rows", n)
	}
	stories, _ := repo.List()
	if len(stories) != 1 || len(stories[0].Teams) != 1 || stories[0].Teams[0] != "washington-commanders" {
		t.Fatalf("teams after rewrite: %+v", stories)
	}
	rows, err := store.StoredRows(ctx, []string{st.ID, "missing"})
	if err != nil || len(rows) != 1 {
		t.Fatalf("stored rows: %d %v", len(rows), err)
	}
}
