package application

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
)

// Issue #581: an ingest cycle used to fetch its enabled feeds strictly one
// after another, so the cycle's wall clock was the SUM of every feed's
// latency plus retries — a single slow or timing-out publisher held up
// everything queued behind it. The fetches are independent network calls, so
// they run through a bounded pool instead.
//
// Only the network stage is parallelised. Everything a cycle produces is
// still decided sequentially and in source order (issue #581, AC-2): the
// outcomes are returned indexed by their job, and the caller replays them in
// that order, so EntriesFetched, the story counters, the source statuses and
// the error list do not depend on the order responses happen to arrive.
//
// Politeness is not this pool's job. The rate limiter is shared by every
// fetcher and keyed by host (internal/adapters/rss HostRateLimiter), so two
// feeds on one publisher stay spaced however large the pool is, and the ETag
// cache is already guarded by a sync.RWMutex.

// defaultFetchConcurrency mirrors config.defaultFetchConcurrency: an
// Application built without WithFetchConcurrency fetches this many feeds at a
// time rather than falling back to strictly sequential.
const defaultFetchConcurrency = 4

// feedFetchJob is one source's network fetch: the only part of an ingest
// cycle that blocks on the network.
type feedFetchJob struct {
	sourceID string
	fetcher  domain.FeedFetcher
}

// feedFetchOutcome is the result of one job. The HTTP status and diagnostics
// are captured inside the worker, immediately after that source's fetch,
// because they live on the per-source fetcher and a later fetch of the same
// fetcher would overwrite them.
type feedFetchOutcome struct {
	entries    []domain.FeedEntry
	err        error
	httpStatus int
	diag       domain.FetchDiagnostics
}

// ingestTask pairs an enabled source with the decision phase 1 made for it:
// either a skip that phase 3 replays verbatim, a resolution failure, or a
// fetch job for phase 2.
type ingestTask struct {
	src        domain.FeedSource
	job        feedFetchJob
	skipStatus *domain.SourceRunStatus
	resolveErr error
}

// FetchPhaseStats describes what the network stage of an ingest cycle
// actually did, so the win is measured rather than assumed (issue #581).
type FetchPhaseStats struct {
	// Sources is the number of feeds the phase was asked to fetch.
	Sources int
	// Limit is the configured bound after clamping.
	Limit int
	// Workers is the number of goroutines the pool started.
	Workers int
	// PeakInFlight is the largest number of fetches observed at the same time.
	PeakInFlight int
	// Duration is the wall time of the whole phase.
	Duration time.Duration
}

// String renders the stats for the run's telemetry line.
func (s FetchPhaseStats) String() string {
	return fmt.Sprintf("%d feeds, bound %d, %d workers, peak %d in flight, %s",
		s.Sources, s.Limit, s.Workers, s.PeakInFlight, s.Duration.Round(time.Millisecond))
}

// fetchFeeds runs every job through a pool of at most limit workers and
// returns one outcome per job, in job order. limit is clamped to at least one
// and to the number of jobs, so a limit of 1 reproduces the historical
// sequential behaviour exactly. Cancelling ctx makes the remaining fetches
// fail fast; it never drops a job, so the caller still sees one outcome per
// source.
func fetchFeeds(ctx context.Context, jobs []feedFetchJob, limit int) ([]feedFetchOutcome, FetchPhaseStats) {
	started := time.Now()
	outcomes := make([]feedFetchOutcome, len(jobs))
	stats := FetchPhaseStats{Sources: len(jobs), Limit: limit}
	if len(jobs) == 0 {
		stats.Duration = time.Since(started)
		return outcomes, stats
	}

	workers := limit
	if workers < 1 {
		workers = 1
	}
	if workers > len(jobs) {
		workers = len(jobs)
	}
	stats.Workers = workers

	var (
		mu   sync.Mutex
		peak int
		live int
	)

	queue := make(chan int)
	var wg sync.WaitGroup
	wg.Add(workers)
	for w := 0; w < workers; w++ {
		go func() {
			defer wg.Done()
			// Workers never exit early: on a cancelled context each fetch
			// fails fast, so the producer below always drains and the
			// outcome slice stays one-per-job.
			for i := range queue {
				mu.Lock()
				live++
				if live > peak {
					peak = live
				}
				mu.Unlock()
				outcomes[i] = runFeedFetch(ctx, jobs[i])
				mu.Lock()
				live--
				mu.Unlock()
			}
		}()
	}
	for i := range jobs {
		queue <- i
	}
	close(queue)
	wg.Wait()

	stats.PeakInFlight = peak
	stats.Duration = time.Since(started)
	return outcomes, stats
}

// runFeedFetch performs one source's fetch and snapshots the optional
// per-fetcher capabilities while this source's attempt is the latest one.
func runFeedFetch(ctx context.Context, job feedFetchJob) feedFetchOutcome {
	entries, err := job.fetcher.Fetch(ctx, job.sourceID)
	out := feedFetchOutcome{entries: entries, err: err}
	if hs, ok := job.fetcher.(domain.HTTPStatuser); ok {
		out.httpStatus = hs.LastHTTPStatus()
	}
	if fd, ok := job.fetcher.(domain.FetchDiagnoser); ok {
		out.diag = fd.LastFetchDiagnostics()
	}
	return out
}
