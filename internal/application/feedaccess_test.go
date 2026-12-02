package application

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
)

// Issue #329 (RSS-ACCESS-04): a rate-limited or denied source never stops
// the other feeds, its Retry-After becomes a persisted cooldown, and a host
// cooldown hit in the same run is a skip, not a failure.
func TestPipeline_RateLimitedSourceCoolsDownWithoutInterruptingOthers(t *testing.T) {
	now := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
	retry := now.Add(30 * time.Minute)
	limited := &qualityFetcher{status: 429, err: &domain.FeedAccessError{
		Reason: domain.ReasonRateLimited, HTTPStatus: 429, RetryAt: retry, Err: errors.New("HTTP 429: rate limited"),
	}}
	sibling := &qualityFetcher{err: &domain.FeedAccessError{
		Reason: domain.ReasonCooldown, RetryAt: retry, Err: errors.New("host cooling down"),
	}}
	denied := &qualityFetcher{status: 403, err: &domain.FeedAccessError{
		Reason: domain.ReasonChallenge, HTTPStatus: 403, Err: errors.New("HTTP 403: anti-bot challenge page"),
	}}
	ok := &qualityFetcher{status: 200, entries: []domain.FeedEntry{{
		Title: "Dolphins activate their starting quarterback", Source: "ok", PublishedAt: now.Add(-time.Hour),
		URL: "https://ok.example/1", GUID: "1",
	}}}
	sources := []domain.FeedSource{
		{ID: "limited", URL: "https://same.example/a", Enabled: true},
		{ID: "sibling", URL: "https://same.example/b", Enabled: true},
		{ID: "denied", URL: "https://denied.example/rss", Enabled: true},
		{ID: "ok", URL: "https://ok.example/rss", Enabled: true, Admission: domain.AdmissionNFLDedicated},
	}
	app := qualityApp(t, map[string]*qualityFetcher{"limited": limited, "sibling": sibling, "denied": denied, "ok": ok},
		sources, WithSourceHealth(nil, nil))

	rec := app.RunPipeline(context.Background(), now)

	byID := map[string]domain.SourceRunStatus{}
	for _, s := range rec.Sources {
		byID[s.SourceID] = s
	}
	if s := byID["ok"]; s.SucceededAt == nil || s.StoriesCreated != 1 {
		t.Fatalf("a failing source must not interrupt the others: %+v", s)
	}
	if s := byID["sibling"]; !s.Skipped() || len(s.Errors) != 0 || !s.BackoffUntil.Equal(retry) {
		t.Fatalf("host cooldown must be a skip: %+v", s)
	}

	states := app.SourceHealth()
	if st := states["limited"]; st.LastReason != domain.ReasonRateLimited || st.BackoffUntil == nil || !st.BackoffUntil.Equal(retry) {
		t.Fatalf("Retry-After must become a persisted cooldown: %+v", st)
	}
	if st, ok := states["sibling"]; ok && st.ConsecutiveFailures != 0 {
		t.Fatalf("a skipped source must not count a failure: %+v", st)
	}
	if st := states["denied"]; st.LastReason != domain.ReasonChallenge {
		t.Fatalf("denial reason not recorded: %+v", st)
	}

	reasons := map[string]domain.FeedReason{}
	for _, f := range app.BuildFeedHealth(rec, now).Sources {
		reasons[f.SourceID] = f.Reason
	}
	if reasons["limited"] != domain.ReasonRateLimited || reasons["denied"] != domain.ReasonChallenge || reasons["ok"] != "" {
		t.Fatalf("feed health reasons = %v", reasons)
	}

	// Next run inside the cooldown: no request reaches the limited source.
	limited.calls = 0
	app.RunPipeline(context.Background(), now.Add(10*time.Minute))
	if limited.calls != 0 {
		t.Fatalf("no request may be sent during the cooldown (%d calls)", limited.calls)
	}
}
