package turso

import (
	"context"
	"testing"
	"time"

	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
)

// Issue #427: the bounded content window and the window report run unchanged
// through the Turso adapter, since both share the sqlite implementation.
func TestTurso_ContentWindow(t *testing.T) {
	ctx := context.Background()
	repo, err := NewRepository("file:"+t.TempDir()+"/window.db", "")
	if err != nil {
		t.Fatalf("NewRepository: %v", err)
	}
	r := repo.(*Repository)
	defer func() { _ = r.Close() }()

	asOf := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	window := domain.NewContentWindow(asOf, domain.DefaultContentRetentionDays)
	entry := func(id, url string, at time.Time) domain.Story {
		return domain.Story{ID: id, Source: "s", DedupeKey: "s|" + url, Title: id, Summary: "s",
			URL: url, CanonicalURL: url, PublishedAt: at}
	}
	for _, s := range []domain.Story{
		entry("recent", "https://example.com/recent", asOf.Add(-time.Hour)),
		entry("expired", "https://example.com/expired", asOf.Add(-40*24*time.Hour)),
		entry("future", "https://example.com/future", asOf.Add(48*time.Hour)),
	} {
		if _, err := r.Upsert(s); err != nil {
			t.Fatalf("Upsert %s: %v", s.ID, err)
		}
	}

	got, err := r.ListScoped(ctx, window.Scope(nil))
	if err != nil {
		t.Fatalf("ListScoped: %v", err)
	}
	if len(got) != 1 || got[0].ID != "recent" {
		t.Fatalf("window = %+v; want only recent", got)
	}
	report, err := r.ReportStoryWindow(ctx, window.Scope(nil))
	if err != nil {
		t.Fatalf("ReportStoryWindow: %v", err)
	}
	if report.Stored != 3 || report.InWindow != 1 || report.Expired != 1 || report.Future != 1 {
		t.Errorf("report = %+v; want stored=3 inWindow=1 expired=1 future=1", report)
	}
}
