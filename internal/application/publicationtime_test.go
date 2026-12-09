package application

import (
	"context"
	"testing"
	"time"

	"github.com/HuddleScope/huddlescope.github.io/internal/adapters/storage"
	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
)

// Issue #446: the shared publication timestamp policy. The regression
// fixture reproduces the reported December 8/9, 2026 incident: the NFL
// section showed a last article 7h50m ahead of the snapshot generation.
const (
	// incidentNow is the reported snapshot generation time.
	incidentNow = "2026-12-08T17:40:00Z"
	// incidentArticle is the reported future-dated last article.
	incidentArticle = "2026-12-09T01:30:00Z"
)

func mustTime(t *testing.T, s string) time.Time {
	t.Helper()
	ts, err := time.Parse(time.RFC3339, s)
	if err != nil {
		t.Fatalf("parse %q: %v", s, err)
	}
	return ts
}

func testPublicationRegistry(t *testing.T) *domain.FeedRegistry {
	t.Helper()
	registry, err := domain.NewFeedRegistry(domain.FeedSource{
		Admission:       domain.AdmissionNFLDedicated,
		AdmissionReason: "test feed",
		ID:              "pub-time-feed",
		URL:             "https://example.com/feed",
		Publication:     "Publication Time Feed",
		Priority:        1,
		Enabled:         true,
		Language:        "en",
		License:         "Test license",
		AcceptableUse:   domain.AcceptanceAllowed,
	})
	if err != nil {
		t.Fatalf("registry: %v", err)
	}
	return registry
}

func ingestPublicationEntries(t *testing.T, now time.Time, entries []domain.FeedEntry, opts ...Option) domain.RunRecord {
	t.Helper()
	repo := storage.NewMemoryRepository()
	fetcher := &mockFetcher{entries: entries}
	options := append([]Option{
		withTestGate(t),
		withRecordedRepo(repo),
		WithRegistry(testPublicationRegistry(t)),
		WithFetcherMap(map[string]domain.FeedFetcher{"pub-time-feed": fetcher}),
	}, opts...)
	return New(options...).RunIngestOnly(context.Background(), now)
}

func sourceStatus(t *testing.T, record domain.RunRecord) domain.SourceRunStatus {
	t.Helper()
	for _, st := range record.Sources {
		if st.SourceID == "pub-time-feed" {
			return st
		}
	}
	t.Fatalf("no source status for pub-time-feed in %+v", record.Sources)
	return domain.SourceRunStatus{}
}

// The reported incident: the December 9, 01:30 UTC article must never be
// stored when the snapshot clock is December 8, 17:40 UTC, while the valid
// articles of the same feed are stored. One future-dated entry never
// blocks the others.
func TestIngestWithholdsReportedIncident(t *testing.T) {
	now := mustTime(t, incidentNow)
	record := ingestPublicationEntries(t, now, []domain.FeedEntry{
		{Title: "Valid past article", Source: "pub-time-feed", PublishedAt: mustTime(t, "2026-12-08T16:00:00Z"), URL: "https://example.com/valid", GUID: "g-valid"},
		{Title: "Future-dated article", Source: "pub-time-feed", PublishedAt: mustTime(t, incidentArticle), URL: "https://example.com/future", GUID: "g-future"},
		{Title: "Within skew", Source: "pub-time-feed", PublishedAt: now.Add(3 * time.Minute), URL: "https://example.com/skew", GUID: "g-skew"},
	})
	if record.StoriesCreated != 2 {
		t.Errorf("StoriesCreated = %d, want 2 (valid + within-skew; the incident article withheld)", record.StoriesCreated)
	}
	st := sourceStatus(t, record)
	if st.FutureDated != 1 {
		t.Errorf("FutureDated = %d, want 1", st.FutureDated)
	}
	if st.EntriesFetched != 2 {
		t.Errorf("EntriesFetched = %d, want 2 (considered after the gate)", st.EntriesFetched)
	}
}

// The gate applies to every ingestion path, including the lookback disabled
// (window <= 0) mode, and a configurable skew widens the tolerance.
func TestIngestFutureGateIndependentOfLookback(t *testing.T) {
	now := mustTime(t, incidentNow)
	entries := []domain.FeedEntry{
		{Title: "Future", Source: "pub-time-feed", PublishedAt: mustTime(t, incidentArticle), URL: "https://example.com/future", GUID: "g1"},
	}
	record := ingestPublicationEntries(t, now, entries, WithLookback(0))
	if record.StoriesCreated != 0 {
		t.Errorf("lookback disabled: StoriesCreated = %d, want 0", record.StoriesCreated)
	}
	if got := sourceStatus(t, record).FutureDated; got != 1 {
		t.Errorf("lookback disabled: FutureDated = %d, want 1", got)
	}

	// A ten-minute tolerance keeps an entry 8 minutes ahead.
	record = ingestPublicationEntries(t, now, []domain.FeedEntry{
		{Title: "Near future", Source: "pub-time-feed", PublishedAt: now.Add(8 * time.Minute), URL: "https://example.com/near", GUID: "g1"},
	}, WithPublicationSkew(10*time.Minute))
	if record.StoriesCreated != 1 {
		t.Errorf("skew 10m: StoriesCreated = %d, want 1", record.StoriesCreated)
	}
}

// Valid timezone offsets are normalized before the comparison: the same
// instant written with a +09:00 offset is a past article, and a DST
// boundary offset resolves to its true UTC instant. A missing date is kept
// by the undated path, never treated as future or recent.
func TestIngestTimestampNormalization(t *testing.T) {
	now := mustTime(t, incidentNow)
	record := ingestPublicationEntries(t, now, []domain.FeedEntry{
		// 2026-12-09T01:30:00+09:00 is 2026-12-08T16:30:00Z: past.
		{Title: "Offset past", Source: "pub-time-feed", PublishedAt: mustTime(t, "2026-12-09T01:30:00+09:00"), URL: "https://example.com/offset", GUID: "g-offset"},
		// US DST boundary: 2026-03-08T02:30-05:00 is a valid past instant.
		{Title: "DST offset", Source: "pub-time-feed", PublishedAt: mustTime(t, "2026-03-08T02:30:00-05:00"), URL: "https://example.com/dst", GUID: "g-dst"},
		// Missing date: kept (undated path), never gated.
		{Title: "Undated", Source: "pub-time-feed", URL: "https://example.com/undated", GUID: "g-undated"},
	})
	if record.StoriesCreated != 3 {
		t.Errorf("StoriesCreated = %d, want 3 (offsets and undated all stored)", record.StoriesCreated)
	}
	if got := sourceStatus(t, record).FutureDated; got != 0 {
		t.Errorf("FutureDated = %d, want 0", got)
	}
}

// A retry after a withheld future-dated fetch stores nothing new (the
// fetcher is stateless), and once the publisher corrects the timestamp the
// corrected entry is stored on the next poll — with the same stable
// identity, never a duplicate.
func TestIngestRetryAfterCorrection(t *testing.T) {
	now := mustTime(t, incidentNow)
	repo := storage.NewMemoryRepository()
	fetcher := &mockFetcher{entries: []domain.FeedEntry{
		{Title: "Wrong date", Source: "pub-time-feed", PublishedAt: mustTime(t, incidentArticle), URL: "https://example.com/story", GUID: "g-stable"},
	}}
	app := New(withTestGate(t), withRecordedRepo(repo), WithRegistry(testPublicationRegistry(t)),
		WithFetcherMap(map[string]domain.FeedFetcher{"pub-time-feed": fetcher}))

	record := app.RunIngestOnly(context.Background(), now)
	if record.StoriesCreated != 0 {
		t.Fatalf("StoriesCreated = %d, want 0 while the timestamp is future-dated", record.StoriesCreated)
	}

	// Retry (same feed, nothing corrected): still nothing stored.
	record = app.RunIngestOnly(context.Background(), now.Add(10*time.Minute))
	if record.StoriesCreated != 0 {
		t.Errorf("retry: StoriesCreated = %d, want 0", record.StoriesCreated)
	}

	// Publisher corrects the timestamp: stored exactly once.
	fetcher.entries = []domain.FeedEntry{
		{Title: "Wrong date", Source: "pub-time-feed", PublishedAt: mustTime(t, "2026-12-08T17:30:00Z"), URL: "https://example.com/story", GUID: "g-stable"},
	}
	record = app.RunIngestOnly(context.Background(), now.Add(20*time.Minute))
	if record.StoriesCreated != 1 {
		t.Fatalf("corrected: StoriesCreated = %d, want 1", record.StoriesCreated)
	}
	record = app.RunIngestOnly(context.Background(), now.Add(30*time.Minute))
	if record.StoriesCreated != 0 || record.StoriesUpdated+record.StoriesSkipped == 0 {
		t.Errorf("re-poll after correction: created = %d, updated+skipped = %d; want 0 and > 0",
			record.StoriesCreated, record.StoriesUpdated+record.StoriesSkipped)
	}
}
