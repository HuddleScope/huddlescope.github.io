package sqlite

// Issue #432 / DB-PERF-08: deterministic synthetic multi-league fixtures for
// offline query-performance regression assertions.
//
// The standard fixture mirrors production shape: ~14K stories of which ~10.4K
// sit inside the 14-day content window, spread over single- and dual-league
// sources, with realistic dedupe hits (republished variants sharing a
// dedupe_key), duplicate canonical URLs, quarantine rows (by story_key and by
// canonical URL), operational ingest history and bounded rank history. All
// data is synthetic: no real article payloads, credentials or production
// content.
//
// Bulk seeding reproduces the exact row shape of insertStoryTx (canonicalized
// stories, url_key, membership_status, merged entities) so plan assertions
// run against production-shaped rows at scale without the per-statement
// overhead of the Upsert path. Write-path statement profiles are covered by
// the real-Upsert workload tests (upsert_workload_test.go and
// perf_regression_test.go). Provider-side billed row reads (the Turso billing
// metric) are not locally observable — plan shape and local counters are the
// proxies (see upsert_workload_test.go).

import (
	"context"
	"database/sql"
	"fmt"
	"testing"
	"time"

	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
)

const (
	perfWindow = 14 * 24 * time.Hour

	perfStdStories = 14_000
	perfStdRecent  = 10_400 // inside [perfCutoff, perfBase)
	perfStdFuture  = 50     // published after perfBase
	perfStdOld     = perfStdStories - perfStdRecent - perfStdFuture

	perfStdKeyQ     = 100 // stories hidden by story_key quarantine
	perfStdURLQ     = 50  // stories hidden by canonical-URL quarantine
	perfStdDupPairs = 100 // duplicate-URL pairs (original + re-ingested copy)
	perfStdDedupe   = 200 // republished variants sharing their original's dedupe_key
	perfStdRuns     = 96  // operational ingest_runs history rows
	perfStdBuckets  = 7   // rank-history buckets (trends retention window)
	perfStdRankTop  = 50  // stories per rank-history bucket

	// Named block offsets within [0, perfStdStories) (see the layout below).
	perfDupOrigins  = perfStdKeyQ + perfStdURLQ        // 150
	perfDupCopies   = perfDupOrigins + perfStdDupPairs // 250
	perfDedupeStart = perfDupCopies + perfStdDupPairs  // 350
	perfDedupeEnd   = perfDedupeStart + perfStdDedupe  // 550

	// Block layout within [0, perfStdStories):
	//
	//	[0, 100)               quarantined by story_key
	//	[100, 150)             quarantined by canonical URL
	//	[150, 250)             duplicate-URL originals
	//	[250, 350)             duplicate-URL re-ingested copies
	//	[350, 550)             dedupe-hit originals (stories that get a
	//	                       republished variant)
	//	[0, 10400)             recent (inside the content window)
	//	[10400, 13950)         old (before the content window)
	//	[13950, 14000)         future (after perfBase)
	//
	// The dedupe-hit variants are 200 additional rows (14,200 story rows
	// total), one per original in [350, 550).
)

var (
	// perfBase is the fixed clock the fixture is generated against.
	perfBase = time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC)
	// perfCutoff opens the 14-day content window.
	perfCutoff = perfBase.Add(-perfWindow)
)

// perfSources cycles single-league and dual-league sources, mirroring the
// multi-league ingestion shape (dual sources produce two membership rows).
var perfSources = []struct {
	id      string
	leagues []string
}{
	{"espn-nfl", []string{"nfl"}},
	{"nfl-com", []string{"nfl"}},
	{"cfl-ca", []string{"cfl"}},
	{"ncaa-fbs-wire", []string{"ncaa-fbs"}},
	{"ncaa-fcs-wire", []string{"ncaa-fcs"}},
	{"pfn", []string{"nfl", "cfl"}}, // dual-league
}

// perfAdmission mirrors the admission record ingestion attaches to entries.
func perfAdmission() *domain.AdmissionRecord {
	return &domain.AdmissionRecord{
		RulesetVersion: "perf-1",
		Policy:         domain.AdmissionNFLDedicated,
		Decision:       domain.RelevanceDecision("admit"),
		Reasons:        []string{"dedicated_feed"},
	}
}

// perfMembership resolves a source's league hints into the stored shape:
// single-league sources are primary in that league; dual-league sources are
// primary in the first and related in the second (the resolved membership
// ingestion persists for multi-league items).
func perfMembership(leagues []string) *domain.CompetitionMembership {
	if len(leagues) == 1 {
		return domain.SourceHintMembership(leagues)
	}
	return &domain.CompetitionMembership{Hints: leagues, Primary: leagues[0], Related: leagues[1:]}
}

// perfEntry builds the canonical story of synthetic entry i. Entry i's title,
// GUID, URL and published_at are all unique per i, so story keys are unique;
// duplicate-URL copies and republished variants reuse another entry's URL or
// dedupe key on purpose.
func perfEntry(i int) domain.Story {
	src := perfSources[i%len(perfSources)]

	var published time.Time
	switch {
	case i < perfStdRecent:
		// Recent block: evenly spread over the 14-day content window.
		published = perfCutoff.Add(time.Duration(i) * (perfWindow / perfStdRecent))
	case i < perfStdStories-perfStdFuture:
		// Old block: 30-minute spacing before the window opens.
		published = perfCutoff.Add(-time.Duration(i-perfStdRecent+1) * 30 * time.Minute)
	default:
		// Future block: hourly spacing after perfBase.
		published = perfBase.Add(time.Duration(i-(perfStdStories-perfStdFuture)+1) * time.Hour)
	}

	url := fmt.Sprintf("https://news.example/perf/story-%06d", i)
	if i >= perfDupCopies && i < perfDupCopies+perfStdDupPairs {
		// Re-ingested copy: same canonical URL as its original (the utm
		// tracking parameter is stripped by canonicalization), distinct GUID
		// so the dedupe keys differ and both rows persist.
		orig := i - perfStdDupPairs
		url = fmt.Sprintf("https://news.example/perf/story-%06d?utm_source=republished", orig)
		published = published.Add(90 * time.Minute)
	}

	entry := domain.FeedEntry{
		Source:      src.id,
		Title:       fmt.Sprintf("Perf league story %06d", i),
		Summary:     fmt.Sprintf("<p>Synthetic performance fixture summary %06d for offline regression assertions.</p>", i),
		URL:         url,
		GUID:        fmt.Sprintf("perf-guid-%06d", i),
		PublishedAt: published,
		Author:      "Perf Fixture",
		Admission:   perfAdmission(),
	}

	story := domain.Story{}.Canonicalize(entry)
	story.Competitions = perfMembership(src.leagues)
	story.Teams = []string{fmt.Sprintf("team-%03d", i%314)}
	story.People = []domain.EntityRef{{Slug: fmt.Sprintf("person-%03d", i%200), Name: fmt.Sprintf("Person %d", i%200)}}
	story.Tags = []domain.EntityRef{{Slug: fmt.Sprintf("tag-%d", i%12), Name: fmt.Sprintf("Tag %d", i%12)}}
	if i%4 == 0 {
		story.Images = []domain.ImageCandidate{{URL: fmt.Sprintf("https://media.example/perf/%06d.jpg", i), Width: 1200, Height: 675}}
	}
	return story
}

// perfReplica builds the republished variant of entry i: same source, GUID,
// URL and dedupe key, one hour later — the canonical dedupe-hit shape (new
// story key, identical dedupe key).
func perfReplica(i int) domain.Story {
	story := perfEntry(i)
	published := story.PublishedAt.Add(time.Hour)
	replica := domain.Story{}.Canonicalize(domain.FeedEntry{
		Source:      story.Source,
		Title:       story.Title,
		Summary:     story.Summary,
		URL:         story.URL,
		GUID:        story.GUID,
		PublishedAt: published,
		Author:      story.Author,
		Admission:   perfAdmission(),
	})
	replica.Competitions = story.Competitions
	return replica
}

// perfCounts describes a seeded fixture. Values are derived by the seed
// function from the same deterministic rules the assertions use.
type perfCounts struct {
	stories        int // total story rows (including replicas)
	recent         int // published inside [perfCutoff, perfBase)
	old            int // published before perfCutoff
	future         int // published after perfBase
	listed         int // rows the bounded content-window read returns (visible, inside window)
	quarantined    int // quarantine rows
	memberships    int // story_competitions rows
	dualMembership int // stories with two membership rows
	dedupeHits     int // stories whose dedupe_key is shared (replicas)
	runs           int // ingest_runs rows
	rankRows       int // story_rank_history rows
}

// perfStoryID builds a deterministic 36-character story ID (the stories table
// enforces length(story_id) = 36).
func perfStoryID(block, i int) string {
	return fmt.Sprintf("%08d-0000-4%03d-8000-%012d", i, block, i)
}

// perfInsertStory mirrors insertStoryTx's row shape against an open
// transaction: merged entities, sanitized images, canonicalized URL key and
// membership status. The whole fixture seeds in one transaction so 14K rows
// insert in well under a second per test.
func perfInsertStory(t *testing.T, tx *sql.Tx, story domain.Story, storyID string, counts *perfCounts) {
	t.Helper()
	story = storedEntities{}.merge(story).applyTo(story)
	story.Images = domain.SanitizeStoredImages(story.Images)
	data, err := story.MarshalJSON()
	if err != nil {
		t.Fatalf("encode story %s: %v", story.ID, err)
	}
	nowStr := timestampToString(perfBase)
	if _, err := tx.Exec(`INSERT INTO stories
		(story_id, story_key, title, summary, published_at,
		 canonical_url, guid, story_data, dedupe_key, status, created_at, first_seen_at, updated_at, headline, display_title,
		 url_key, membership_status)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, 'active', ?, ?, ?, ?, ?, ?, ?)`,
		storyID, story.ID, story.Title, story.Summary,
		timestampToString(story.PublishedAt), story.CanonicalURL, story.GUID,
		string(data), story.DedupeKey, nowStr, nowStr, nowStr, story.Headline, storyDisplayTitle(story),
		storyURLKey(story), nextMembershipStatus(story.Competitions != nil, string(domain.MembershipPending))); err != nil {
		t.Fatalf("seed story %s: %v", story.ID, err)
	}
	if story.Competitions != nil {
		entries := story.Competitions.IndexEntries()
		if len(entries) == 2 {
			counts.dualMembership++
		}
		counts.memberships += len(entries)
		for _, e := range entries {
			if _, err := tx.Exec(`INSERT OR REPLACE INTO story_competitions (story_id, competition_id, role) VALUES (?, ?, ?)`,
				storyID, e.Competition, string(e.Role)); err != nil {
				t.Fatalf("seed membership %s: %v", story.ID, err)
			}
		}
	}
}

// perfSeedFixture seeds the standard 14K multi-league fixture: stories,
// dedupe-hit replicas, quarantine rows, operational run history and bounded
// rank history. It returns the fixture's derived counts.
func perfSeedFixture(t *testing.T, db *sql.DB) perfCounts {
	t.Helper()
	var counts perfCounts

	ctx := context.Background()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin seed: %v", err)
	}

	for i := 0; i < perfStdStories; i++ {
		story := perfEntry(i)
		perfInsertStory(t, tx, story, perfStoryID(0, i), &counts)
		switch {
		case i < perfStdRecent:
			counts.recent++
		case i < perfStdStories-perfStdFuture:
			counts.old++
		default:
			counts.future++
		}
	}
	counts.stories = perfStdStories

	// Dedupe-hit replicas: republished variants of [350, 550).
	for i := perfDedupeStart; i < perfDedupeEnd; i++ {
		replica := perfReplica(i)
		perfInsertStory(t, tx, replica, perfStoryID(1, i), &counts)
		counts.stories++
		counts.dedupeHits++
	}

	// Quarantine rows: [0, 100) by story_key, [100, 150) by canonical URL.
	for i := 0; i < perfStdKeyQ; i++ {
		story := perfEntry(i)
		if _, err := tx.Exec(`INSERT INTO admission_quarantine
			(story_key, url, source_id, decision, policy, ruleset_version, reasons, evidence, run_id, quarantined_at)
			VALUES (?, '', ?, 'quarantine', 'perf-fixture', 'perf-1', '["fixture"]', '[]', 'perf-run-q', ?)`,
			story.ID, story.Source, timestampToString(perfBase)); err != nil {
			t.Fatalf("seed quarantine key: %v", err)
		}
	}
	for i := perfStdKeyQ; i < perfStdKeyQ+perfStdURLQ; i++ {
		story := perfEntry(i)
		if _, err := tx.Exec(`INSERT INTO admission_quarantine
			(story_key, url, source_id, decision, policy, ruleset_version, reasons, evidence, run_id, quarantined_at)
			VALUES (?, ?, ?, 'quarantine', 'perf-fixture', 'perf-1', '["fixture"]', '[]', 'perf-run-q', ?)`,
			"quarantine-url-"+fmt.Sprintf("%06d", i), story.CanonicalURL, story.Source, timestampToString(perfBase)); err != nil {
			t.Fatalf("seed quarantine url: %v", err)
		}
	}
	counts.quarantined = perfStdKeyQ + perfStdURLQ

	// Operational history: two days of runs at the 30-minute cadence, mostly
	// ok with a few partial/failed rows and mixed league scopes.
	for r := 0; r < perfStdRuns; r++ {
		started := perfBase.Add(-time.Duration(perfStdRuns-r) * 30 * time.Minute)
		status := "ok"
		switch r % 24 {
		case 23:
			status = "failed"
		case 11:
			status = "partial"
		}
		scope := ""
		if r%8 == 7 {
			scope = "nfl"
		}
		if _, err := tx.Exec(`INSERT INTO ingest_runs
			(run_id, origin, started_at, finished_at, status, sources_checked, sources_succeeded,
			 entries_fetched, stories_created, stories_updated, error_summary, league_scope)
			VALUES (?, 'scheduler', ?, ?, ?, 6, 6, 850, 12, 40, '', ?)`,
			fmt.Sprintf("perf-run-%04d", r), timestampToString(started),
			timestampToString(started.Add(4*time.Minute)), status, scope); err != nil {
			t.Fatalf("seed run: %v", err)
		}
	}
	counts.runs = perfStdRuns

	// Rank history: seven daily buckets over the first 50 non-quarantined
	// recent stories (the trends retention window shape).
	for b := 0; b < perfStdBuckets; b++ {
		observed := perfBase.Add(-time.Duration(perfStdBuckets-b) * 24 * time.Hour)
		for r := 0; r < perfStdRankTop; r++ {
			id := perfStoryID(0, perfStdKeyQ+perfStdURLQ+r)
			if _, err := tx.Exec(`INSERT INTO story_rank_history (observed_at, story_id, rank, score) VALUES (?, ?, ?, ?)`,
				timestampToString(observed), id, r+1, 100.0-float64(r)); err != nil {
				t.Fatalf("seed rank history: %v", err)
			}
		}
	}
	counts.rankRows = perfStdBuckets * perfStdRankTop

	if err := tx.Commit(); err != nil {
		t.Fatalf("commit seed: %v", err)
	}

	// Derived counts that depend on the visible-stories predicate and the
	// production bounded-read bound (published_at >= cutoff, inclusive).
	var listed int64
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM stories WHERE published_at >= ? AND `+visibleStoriesWhere,
		timestampToString(perfCutoff)).Scan(&listed); err != nil {
		t.Fatalf("count listed: %v", err)
	}
	counts.listed = int(listed)
	return counts
}

// perfUpsertCatalog seeds n realistic stories through the real Upsert path
// (canonicalization, dedupe probes, membership sync) for statement-level
// regression assertions. It returns the stored stories in seed order.
func perfUpsertCatalog(t *testing.T, db *sql.DB, n int) []domain.Story {
	t.Helper()
	stories := make([]domain.Story, 0, n)
	for i := 0; i < n; i++ {
		story := workloadEntry(i, "perf")
		if _, err := Upsert(db, story); err != nil {
			t.Fatalf("upsert catalog %d: %v", i, err)
		}
		stories = append(stories, story)
	}
	return stories
}
