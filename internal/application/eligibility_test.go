package application

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/HuddleScope/huddlescope.github.io/internal/adapters/storage"
	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
)

// Issue #339 (GATE-06): a stored story without a valid admission decision
// that the current gate does not admit is never clustered, ranked or
// exported, however high its editorial score would be.
func TestExportEligibility_RankingCannotPromoteIneligible(t *testing.T) {
	repo := storage.NewMemoryRepository()
	pub := time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC)
	// Six fresh copies of an unrecorded non-NFL story from six sources: on
	// score alone (source diversity, momentum, freshness) it would lead.
	for i := 0; i < 6; i++ {
		mustUpsert(t, repo, domain.Story{ID: fmt.Sprintf("leak-%d", i), Source: fmt.Sprintf("src-%d", i),
			Title:       "NBA star traded in blockbuster NBA deal",
			Summary:     "The NBA trade deadline deal shakes up the league.",
			URL:         fmt.Sprintf("https://example.com/nba/trade-%d", i),
			PublishedAt: pub})
	}
	// A recorded admission whose record is not valid (no ruleset).
	mustUpsert(t, repo, domain.Story{ID: "invalid", Source: "src-0", Title: "NBA finals preview",
		URL: "https://example.com/nba/finals", PublishedAt: pub,
		Admission: &domain.AdmissionRecord{Policy: domain.AdmissionStrict, Decision: domain.RelevanceAcceptNFL}})
	// One older, single-source NFL story with a valid record.
	mustUpsert(t, repo, domain.Story{ID: "nfl", Source: "src-9", Title: "Giants sign veteran kicker",
		URL: "https://example.com/giants-kicker", PublishedAt: pub.Add(-20 * time.Hour),
		Admission: &domain.AdmissionRecord{RulesetVersion: "test-1", Policy: domain.AdmissionStrict,
			Decision: domain.RelevanceAcceptNFL, Reasons: []string{domain.ReasonExplicitNFL}}})

	app := New(withTestGate(t), WithRepository(repo), WithTeamRegistry(domain.NewTeamRegistry()),
		WithClusterer(domain.NewClusterer()), WithScorer(domain.NewScorer()))
	now := pub.Add(time.Hour)

	res := app.RunSnapshotPreview(context.Background(), now)
	if len(res.Errors) > 0 {
		t.Fatalf("errors: %v", res.Errors)
	}
	if len(res.Snapshot.Stories) != 1 || len(res.Snapshot.Latest) != 1 || res.Snapshot.Latest[0].URL != "https://example.com/giants-kicker" {
		t.Fatalf("snapshot stories %+v latest %+v", res.Snapshot.Stories, res.Snapshot.Latest)
	}
	el := res.Eligibility
	if el.Considered != 8 || el.Recorded != 1 || el.Withheld != 7 ||
		el.ByHistory[domain.HistoryUnrecorded] != 6 || el.ByHistory[domain.HistoryInvalidRecord] != 1 {
		t.Errorf("eligibility = %+v", el)
	}

	rank := app.RebuildRanking(context.Background(), now)
	if rank.Homepage == nil {
		t.Fatalf("no homepage: %v", rank.Errors)
	}
	if len(rank.Homepage.RankedStories) == 0 {
		t.Fatal("the eligible story must still be ranked")
	}
	for _, s := range rank.Homepage.RankedStories {
		if s.ID != "nfl" {
			for _, id := range s.ArticleIDs {
				if id != "nfl" {
					t.Errorf("ranking promoted ineligible story %s (%s)", s.ID, id)
				}
			}
		}
	}
}

func mustUpsert(t *testing.T, repo domain.Repository, s domain.Story) {
	t.Helper()
	if _, err := repo.Upsert(s); err != nil {
		t.Fatal(err)
	}
}
