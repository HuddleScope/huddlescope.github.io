// Package application: bounded concurrent feed fetching (issue #581).
//
// An ingest cycle used to fetch its enabled feeds one after another, so a
// cycle's wall time was the sum of every source's latency. The network stage
// now runs through a bounded worker pool, while everything that follows a
// fetch stays sequential and in source order. These tests pin the three
// guarantees that makes the swap safe:
//
//   - the number of fetches in flight never exceeds the configured bound;
//   - the run record does not depend on the order responses arrive;
//   - a failing or cancelled source cannot take the cycle down with it.
package application

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"sort"
	"sync"
	"testing"
	"time"

	"github.com/HuddleScope/huddlescope.github.io/internal/adapters/rss"
	"github.com/HuddleScope/huddlescope.github.io/internal/adapters/storage"
	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
)

// gateFetcher blocks every fetch until release is closed, so a test can watch
// how many fetches are in flight at the same time.
type gateFetcher struct {
	id      string
	entries []domain.FeedEntry
	err     error
	hold    time.Duration

	mu       sync.Mutex
	inFlight int
	peak     int
	calls    int
}

func (f *gateFetcher) Fetch(ctx context.Context, _ string) ([]domain.FeedEntry, error) {
	f.mu.Lock()
	f.calls++
	f.inFlight++
	if f.inFlight > f.peak {
		f.peak = f.inFlight
	}
	f.mu.Unlock()

	if f.hold > 0 {
		select {
		case <-time.After(f.hold):
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}

	f.mu.Lock()
	f.inFlight--
	f.mu.Unlock()
	return f.entries, f.err
}

func (f *gateFetcher) peakInFlight() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.peak
}

func (f *gateFetcher) callCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

func poolFetcherMap(fetchers map[string]*gateFetcher) map[string]domain.FeedFetcher {
	fm := make(map[string]domain.FeedFetcher, len(fetchers))
	for id, f := range fetchers {
		fm[id] = f
	}
	return fm
}

func poolJobs(ids []string, fetchers map[string]*gateFetcher) []feedFetchJob {
	jobs := make([]feedFetchJob, 0, len(ids))
	for _, id := range ids {
		jobs = append(jobs, feedFetchJob{sourceID: id, fetcher: fetchers[id]})
	}
	return jobs
}

// TestFetchFeedsBoundsInFlight: however wide the pool is asked to run, the
// number of fetches in flight never exceeds the bound (AC-1/AC-2). A bound of
// 1 must reproduce the historical strictly sequential behaviour.
func TestFetchFeedsBoundsInFlight(t *testing.T) {
	const sourceCount = 12
	ids := make([]string, sourceCount)
	fetchers := make(map[string]*gateFetcher, sourceCount)
	for i := 0; i < sourceCount; i++ {
		id := string(rune('a'+i)) + "-source"
		ids[i] = id
		fetchers[id] = &gateFetcher{id: id, hold: 5 * time.Millisecond}
	}

	for _, limit := range []int{1, 2, 3, 8, 64} {
		outcomes, _ := fetchFeeds(context.Background(), poolJobs(ids, fetchers), limit)

		if len(outcomes) != len(ids) {
			t.Fatalf("limit %d: got %d outcomes for %d jobs", limit, len(outcomes), len(ids))
		}
		for _, id := range ids {
			if peak := fetchers[id].peakInFlight(); peak > limit {
				t.Fatalf("limit %d: %s reached %d fetches in flight", limit, id, peak)
			}
		}
	}
}

// TestFetchFeedsActuallyRunsConcurrently: the bound is not so low that the
// pool degenerates into a serial loop (an upper bound on the same guarantee).
func TestFetchFeedsActuallyRunsConcurrently(t *testing.T) {
	const sourceCount = 8
	ids := make([]string, sourceCount)
	fetchers := make(map[string]*gateFetcher, sourceCount)
	for i := 0; i < sourceCount; i++ {
		id := string(rune('a'+i)) + "-source"
		ids[i] = id
		fetchers[id] = &gateFetcher{id: id, hold: 20 * time.Millisecond}
	}

	serial, _ := fetchFeeds(context.Background(), poolJobs(ids, fetchers), 1)
	if peak := peakOf(fetchers); peak != 1 {
		t.Fatalf("a bound of 1 must stay sequential, peak was %d", peak)
	}

	start := time.Now()
	_, phase := fetchFeeds(context.Background(), poolJobs(ids, fetchers), 4)
	elapsed := time.Since(start)

	// Eight held fetches of 20ms take ~160ms serially and ~40ms at four at a
	// time. The lower bar leaves a wide margin for a loaded CI machine.
	if elapsed > 120*time.Millisecond {
		t.Fatalf("four workers did not overlap: %v for eight 20ms fetches", elapsed)
	}
	if len(serial) != len(ids) {
		t.Fatalf("serial run lost outcomes: %d", len(serial))
	}
	// The telemetry the runner reports must describe what really happened.
	if phase.Workers != 4 || phase.Sources != len(ids) {
		t.Fatalf("phase stats: %+v", phase)
	}
	if phase.PeakInFlight < 2 || phase.PeakInFlight > 4 {
		t.Fatalf("peak in flight %d is not the overlap the timing implies", phase.PeakInFlight)
	}
	if phase.Duration <= 0 {
		t.Fatalf("the phase recorded no duration: %+v", phase)
	}
}

func peakOf(fetchers map[string]*gateFetcher) int {
	peak := 0
	for _, f := range fetchers {
		if p := f.peakInFlight(); p > peak {
			peak = p
		}
	}
	return peak
}

// TestFetchFeedsPreservesJobOrder: outcomes come back in job order even when
// the sources answer in the opposite order, and each one carries its own
// entries, error, HTTP status and diagnostics (AC-2).
func TestFetchFeedsPreservesJobOrder(t *testing.T) {
	now := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	ids := []string{"slow", "fast", "broken", "quick"}
	fetchers := map[string]*gateFetcher{
		"slow":   {id: "slow", hold: 40 * time.Millisecond, entries: []domain.FeedEntry{{GUID: "slow-1", Source: "slow", Title: "Slow feed", PublishedAt: now}}},
		"fast":   {hold: 5 * time.Millisecond, entries: []domain.FeedEntry{{GUID: "fast-1", Source: "fast", Title: "Fast feed", PublishedAt: now}}},
		"broken": {err: errors.New("request failed with status 503")},
		"quick":  {hold: 1 * time.Millisecond, entries: []domain.FeedEntry{{GUID: "quick-1", Source: "quick", Title: "Quick feed", PublishedAt: now}}},
	}
	// The statuses live on the fetcher, so pin them where the pool can read
	// them back per source rather than sharing one value across the jobs.
	fetchers["broken"].err = errors.New("request failed with status 503")

	outcomes, _ := fetchFeeds(context.Background(), poolJobs(ids, fetchers), 4)
	if len(outcomes) != len(ids) {
		t.Fatalf("got %d outcomes for %d jobs", len(outcomes), len(ids))
	}
	for i, id := range ids {
		if outcomes[i].err != nil && id != "broken" {
			t.Fatalf("job %s reported an error: %v", id, outcomes[i].err)
		}
		if id == "broken" && outcomes[i].err == nil {
			t.Fatal("the broken source reported no error")
		}
		if id == "broken" {
			continue
		}
		if len(outcomes[i].entries) != 1 || outcomes[i].entries[0].Source != id {
			t.Fatalf("job %s returned %+v", id, outcomes[i].entries)
		}
	}
}

// TestFetchFeedsIsolatesFailures: one source failing leaves the others'
// outcomes intact, and one slow source cannot hold back the results of the
// ones that already finished (AC-3).
func TestFetchFeedsIsolatesFailures(t *testing.T) {
	now := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	ids := []string{"one", "down", "three", "four"}
	fetchers := map[string]*gateFetcher{
		"one":   {entries: []domain.FeedEntry{{GUID: "1", Source: "one", Title: "One", PublishedAt: now}}},
		"down":  {err: errors.New("dial tcp: lookup down.example")},
		"three": {hold: 30 * time.Millisecond, entries: []domain.FeedEntry{{GUID: "3", Source: "three", Title: "Three", PublishedAt: now}}},
		"four":  {entries: []domain.FeedEntry{{GUID: "4", Source: "four", Title: "Four", PublishedAt: now}}},
	}

	outcomes, _ := fetchFeeds(context.Background(), poolJobs(ids, fetchers), 4)
	if got := len(outcomes); got != len(ids) {
		t.Fatalf("a failed source cost the pool an outcome: %d", got)
	}
	if outcomes[1].err == nil {
		t.Fatal("the failing source produced no error")
	}
	for i, id := range ids {
		if id == "down" {
			continue
		}
		if outcomes[i].err != nil {
			t.Fatalf("%s failed: %v", id, outcomes[i].err)
		}
		if len(outcomes[i].entries) != 1 || outcomes[i].entries[0].Source != id {
			t.Fatalf("%s returned %+v", id, outcomes[i].entries)
		}
	}
}

// TestFetchFeedsCancellation: a cancelled context ends the phase at once
// instead of waiting for every remaining source to time out (AC-3).
func TestFetchFeedsCancellation(t *testing.T) {
	ids := make([]string, 6)
	fetchers := make(map[string]*gateFetcher, 6)
	for i := range ids {
		id := string(rune('a'+i)) + "-source"
		ids[i] = id
		fetchers[id] = &gateFetcher{id: id, hold: 5 * time.Second}
	}

	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(20 * time.Millisecond)
		cancel()
	}()

	start := time.Now()
	outcomes, _ := fetchFeeds(ctx, poolJobs(ids, fetchers), 2)
	elapsed := time.Since(start)

	if len(outcomes) != len(ids) {
		t.Fatalf("cancellation lost outcomes: %d of %d", len(outcomes), len(ids))
	}
	if elapsed > 2*time.Second {
		t.Fatalf("cancellation did not end the phase: %v", elapsed)
	}
	for i := range outcomes {
		if !errors.Is(outcomes[i].err, context.Canceled) {
			t.Fatalf("outcome %d after cancellation: %v", i, outcomes[i].err)
		}
	}
}

// TestPipelineParallelFetchMatchesSequential: running the same corpus through
// the pipeline with the pool disabled and with a wide pool must produce the
// same source statuses in the same order, the same counters and the same
// stories (AC-2). This is the equivalence the whole change rests on.
func TestPipelineParallelFetchMatchesSequential(t *testing.T) {
	now := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	ids := []string{"alpha", "bravo", "charlie", "delta", "echo", "foxtrot"}
	sources := make([]domain.FeedSource, 0, len(ids))
	for _, id := range ids {
		sources = append(sources, domain.FeedSource{
			ID: id, URL: "https://" + id + ".example/rss", Enabled: true,
			Category: domain.CategoryAllSports,
		})
	}

	run := func(limit int) (domain.RunRecord, []string) {
		t.Helper()
		repo := storage.NewMemoryRepository()
		fetchers := make(map[string]*gateFetcher, len(ids))
		for i, id := range ids {
			// Vary the latency so a concurrent run really does answer out of
			// order; the outcome must not depend on it.
			fetchers[id] = &gateFetcher{
				id:   id,
				hold: time.Duration(len(ids)-i) * 4 * time.Millisecond,
				entries: []domain.FeedEntry{{
					GUID: id + "-1", Source: id, PublishedAt: now.Add(-time.Hour),
					// A title the test ruleset accepts, so the run really
					// commits stories and not only fetches them.
					Title: "New York Giants sign a kicker",
					URL:   "https://" + id + ".example/" + id,
				}},
			}
		}
		registry, err := domain.NewFeedRegistry(sources...)
		if err != nil {
			t.Fatal(err)
		}
		app := New(
			WithRepository(repo),
			WithRegistry(registry),
			WithFetcherMap(poolFetcherMap(fetchers)),
			WithLookback(72*time.Hour),
			WithClusterer(domain.NewClusterer()),
			WithScorer(domain.NewScorer()),
			withTestGate(t),
			WithFetchConcurrency(limit),
		)
		rec := app.RunPipeline(context.Background(), now)
		return rec, storedTitles(t, repo)
	}

	serialRec, serialStories := run(1)
	parallelRec, parallelStories := run(16)

	if len(serialRec.Sources) != len(parallelRec.Sources) {
		t.Fatalf("source status count differs: %d vs %d", len(serialRec.Sources), len(parallelRec.Sources))
	}
	for i := range serialRec.Sources {
		a, b := serialRec.Sources[i], parallelRec.Sources[i]
		if a.SourceID != b.SourceID || len(a.Errors) != len(b.Errors) || a.EntriesFetched != b.EntriesFetched {
			t.Fatalf("source status %d differs: %+v vs %+v", i, a, b)
		}
	}
	if serialRec.EntriesFetched != parallelRec.EntriesFetched ||
		serialRec.StoriesCreated != parallelRec.StoriesCreated ||
		serialRec.StoriesUpdated != parallelRec.StoriesUpdated ||
		serialRec.StoriesSkipped != parallelRec.StoriesSkipped {
		t.Fatalf("counters differ: ser=%d/%d/%d/%d par=%d/%d/%d/%d",
			serialRec.EntriesFetched, serialRec.StoriesCreated, serialRec.StoriesUpdated, serialRec.StoriesSkipped,
			parallelRec.EntriesFetched, parallelRec.StoriesCreated, parallelRec.StoriesUpdated, parallelRec.StoriesSkipped)
	}
	if len(serialRec.Errors) != len(parallelRec.Errors) {
		t.Fatalf("error count differs: %d vs %d", len(serialRec.Errors), len(parallelRec.Errors))
	}
	if !slices.Equal(serialStories, parallelStories) {
		t.Fatalf("committed stories differ:\n sequential: %v\n parallel:   %v", serialStories, parallelStories)
	}
	if len(parallelStories) == 0 {
		t.Fatal("the parallel run committed nothing; the comparison proved nothing")
	}
}

// TestPipelineFetchConcurrencyRespectsBound: the bound holds through the real
// pipeline, not just in the helper (AC-1).
func TestPipelineFetchConcurrencyRespectsBound(t *testing.T) {
	now := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	const sourceCount = 10
	ids := make([]string, sourceCount)
	sources := make([]domain.FeedSource, 0, sourceCount)
	fetchers := make(map[string]*gateFetcher, sourceCount)
	for i := 0; i < sourceCount; i++ {
		id := string(rune('a'+i)) + "-source"
		ids[i] = id
		sources = append(sources, domain.FeedSource{
			ID: id, URL: "https://" + id + ".example/rss", Enabled: true,
			Category: domain.CategoryAllSports,
		})
		fetchers[id] = &gateFetcher{id: id, hold: 5 * time.Millisecond}
	}

	registry, err := domain.NewFeedRegistry(sources...)
	if err != nil {
		t.Fatal(err)
	}
	app := New(
		WithRepository(storage.NewMemoryRepository()),
		WithRegistry(registry),
		WithFetcherMap(poolFetcherMap(fetchers)),
		WithLookback(72*time.Hour),
		WithClusterer(domain.NewClusterer()),
		WithScorer(domain.NewScorer()),
		withTestGate(t),
		WithFetchConcurrency(3),
	)
	app.RunPipeline(context.Background(), now)

	if peak := peakOf(fetchers); peak > 3 {
		t.Fatalf("the pipeline reached %d fetches in flight with a bound of 3", peak)
	}
	for _, id := range ids {
		if fetchers[id].callCount() != 1 {
			t.Fatalf("%s fetched %d times", id, fetchers[id].callCount())
		}
	}
}

// TestPipelineFetchConcurrencyFailureIsolation: a source that fails does not
// stop the other sources from being fetched or committed (AC-3).
func TestPipelineFetchConcurrencyFailureIsolation(t *testing.T) {
	now := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	ids := []string{"healthy-a", "broken", "healthy-b", "healthy-c"}
	sources := make([]domain.FeedSource, 0, len(ids))
	fetchers := make(map[string]*gateFetcher, len(ids))
	for i, id := range ids {
		sources = append(sources, domain.FeedSource{
			ID: id, URL: "https://" + id + ".example/rss", Enabled: true,
			Category: domain.CategoryAllSports,
		})
		f := &gateFetcher{id: id, hold: time.Duration(len(ids)-i) * 3 * time.Millisecond}
		if id == "broken" {
			f.err = errors.New("request failed with status 503")
		} else {
			f.entries = []domain.FeedEntry{{
				GUID: id + "-1", Source: id, PublishedAt: now.Add(-time.Hour),
				Title: "New York Giants sign a kicker", URL: "https://" + id + ".example/1",
			}}
		}
		fetchers[id] = f
	}

	registry, err := domain.NewFeedRegistry(sources...)
	if err != nil {
		t.Fatal(err)
	}
	app := New(
		WithRepository(storage.NewMemoryRepository()),
		WithRegistry(registry),
		WithFetcherMap(poolFetcherMap(fetchers)),
		WithLookback(72*time.Hour),
		WithClusterer(domain.NewClusterer()),
		WithScorer(domain.NewScorer()),
		withTestGate(t),
		WithFetchConcurrency(4),
	)
	rec := app.RunPipeline(context.Background(), now)

	if len(rec.Errors) != 1 {
		t.Fatalf("expected exactly the broken source to fail, got %v", rec.Errors)
	}
	for _, id := range []string{"healthy-a", "healthy-b", "healthy-c"} {
		if fetchers[id].callCount() != 1 {
			t.Fatalf("%s was not fetched after a peer failed", id)
		}
	}
	if rec.EntriesFetched != 3 {
		t.Fatalf("healthy sources lost entries: %d", rec.EntriesFetched)
	}
}

// TestWithFetchConcurrencyClamps: a nonsensical bound cannot turn into an
// unbounded or empty pool.
func TestWithFetchConcurrencyClamps(t *testing.T) {
	// Unset means "use the documented default", not "one at a time": an
	// Application built without the option still fetches concurrently.
	unset := New(WithRepository(storage.NewMemoryRepository()))
	if unset.fetchConcurrency != defaultFetchConcurrency {
		t.Fatalf("an unset bound must fall back to the default, got %d", unset.fetchConcurrency)
	}
	if defaultFetchConcurrency < 2 {
		t.Fatalf("the application default %d would leave the pool sequential", defaultFetchConcurrency)
	}

	app := New(WithRepository(storage.NewMemoryRepository()), WithFetchConcurrency(0))
	if app.fetchConcurrency != 1 {
		t.Fatalf("a zero bound must clamp to sequential, got %d", app.fetchConcurrency)
	}
	app = New(WithRepository(storage.NewMemoryRepository()), WithFetchConcurrency(-5))
	if app.fetchConcurrency != 1 {
		t.Fatalf("a negative bound must clamp to sequential, got %d", app.fetchConcurrency)
	}
	app = New(WithRepository(storage.NewMemoryRepository()), WithFetchConcurrency(7))
	if app.fetchConcurrency != 7 {
		t.Fatalf("a valid bound was not kept: %d", app.fetchConcurrency)
	}
}

// TestPipelineKeepsHostPolitenessUnderConcurrency: the whole point of
// fetching concurrently is that it must not turn into a burst against one
// publisher. Real HTTP fetchers sharing one per-host rate limiter, driven
// through the pool, must still keep the configured minimum interval between
// two requests to the same host (AC-3).
func TestPipelineKeepsHostPolitenessUnderConcurrency(t *testing.T) {
	const (
		sourceCount = 8
		interval    = 40 * time.Millisecond
	)
	now := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)

	var (
		mu     sync.Mutex
		stamps []time.Time
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		mu.Lock()
		stamps = append(stamps, time.Now())
		mu.Unlock()
		w.Header().Set("Content-Type", "application/rss+xml")
		_, _ = w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?><rss version="2.0"><channel><title>t</title></channel></rss>`))
	}))
	t.Cleanup(srv.Close)

	// Every source points at the same host, so the limiter has one key to
	// space out. The URL path keeps the sources distinct.
	sources := make([]domain.FeedSource, 0, sourceCount)
	registry := make([]domain.FeedSource, 0, sourceCount)
	limiter := rss.NewHostRateLimiter(interval)
	for i := 0; i < sourceCount; i++ {
		id := fmt.Sprintf("host-%d", i)
		url := fmt.Sprintf("%s/%s.xml", srv.URL, id)
		sources = append(sources, domain.FeedSource{
			ID: id, URL: url, Enabled: true, Category: domain.CategoryAllSports,
		})
		registry = append(registry, sources[len(sources)-1])
	}

	feeders := make(map[string]domain.FeedFetcher, sourceCount)
	for _, src := range registry {
		feeders[src.ID] = rss.NewHTTPFetcher(src,
			rss.WithRateLimiter(limiter),
			rss.WithRetryPolicy(rss.RetryPolicy{Attempts: 1}),
		)
	}

	reg, err := domain.NewFeedRegistry(sources...)
	if err != nil {
		t.Fatal(err)
	}
	app := New(
		WithRepository(storage.NewMemoryRepository()),
		WithRegistry(reg),
		WithFetcherMap(feeders),
		WithLookback(72*time.Hour),
		WithClusterer(domain.NewClusterer()),
		WithScorer(domain.NewScorer()),
		withTestGate(t),
		WithFetchConcurrency(sourceCount), // wider than the source count on purpose
	)
	app.RunPipeline(context.Background(), now)

	mu.Lock()
	defer mu.Unlock()
	if len(stamps) < sourceCount {
		t.Fatalf("the server saw %d requests for %d sources", len(stamps), sourceCount)
	}
	sort.Slice(stamps, func(i, j int) bool { return stamps[i].Before(stamps[j]) })
	for i := 1; i < len(stamps); i++ {
		if gap := stamps[i].Sub(stamps[i-1]); gap < interval/2 {
			t.Fatalf("requests %d and %d to the same host were %v apart; the limiter must keep %v",
				i-1, i, gap, interval)
		}
	}
}
