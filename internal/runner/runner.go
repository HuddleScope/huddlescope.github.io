package runner

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	ossignal "os/signal"
	"path/filepath"
	"sort"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/HuddleScope/huddlescope.github.io/internal/adapters/heartbeat"
	"github.com/HuddleScope/huddlescope.github.io/internal/adapters/hugo"
	"github.com/HuddleScope/huddlescope.github.io/internal/adapters/media"
	"github.com/HuddleScope/huddlescope.github.io/internal/adapters/rss"
	"github.com/HuddleScope/huddlescope.github.io/internal/adapters/storage"
	"github.com/HuddleScope/huddlescope.github.io/internal/application"
	"github.com/HuddleScope/huddlescope.github.io/internal/budgetalert"
	"github.com/HuddleScope/huddlescope.github.io/internal/config"
	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
	"github.com/HuddleScope/huddlescope.github.io/internal/readbudget"
	"github.com/HuddleScope/huddlescope.github.io/internal/types"
	"github.com/HuddleScope/huddlescope.github.io/internal/usage"
)

// Runner orchestrates the execution of commands.
type Runner struct {
	out           io.Writer
	err           io.Writer
	loadConfig    types.LoadConfigFunc
	newRepository types.NewRepoFunc
	newRuleRepo   types.NewRuleRepoFunc
	newIngestRuns types.NewIngestRunRepoFunc
	newLeaseRepo  types.NewLeaseRepoFunc
	newApp        types.NewAppFunc
	newPublisher  types.NewPublisherFunc
	newFetcher    types.NewFetcherFunc
	now           types.NowFunc
	loadHeartbeat types.LoadHeartbeatFunc
	// appUsageCounters provides the live application-side consumption
	// counters for the opt-in application-proxy usage source (parent issue
	// #431). Set by the run paths once the application is built; nil when
	// no application exists in this process (Step 0 pre-check, the usage
	// CLI, site-data re-projection), which keeps the proxy out of those
	// evaluations — an estimate is never substituted silently.
	appUsageCounters func() usage.Counters
}

// RunResult represents the result of running a command.
type RunResult struct {
	ExitCode int
	Error    error
}

// IsSuccess returns true if the command succeeded.
func (r *RunResult) IsSuccess() bool {
	return r.ExitCode == 0
}

// IsFailure returns true if the command failed.
func (r *RunResult) IsFailure() bool {
	return r.ExitCode != 0
}

// NewRunner creates a new runner instance.
func NewRunner(opts ...Option) *Runner {
	r := &Runner{
		out:           os.Stdout,
		err:           os.Stderr,
		loadConfig:    types.DefaultLoadConfig,
		newRepository: types.DefaultNewRepository,
		newRuleRepo:   types.DefaultNewRuleRepository,
		newIngestRuns: types.DefaultNewIngestRunRepository,
		newLeaseRepo:  types.DefaultNewLeaseRepository,
		newApp:        types.DefaultNewApp,
		newPublisher:  types.DefaultNewPublisher,
		newFetcher:    types.DefaultNewFetcher,
		now:           types.DefaultNow,
		loadHeartbeat: types.DefaultLoadHeartbeat,
	}
	for _, opt := range opts {
		opt(r)
	}
	return r
}

type Option func(*Runner)

// WithOutput sets the output writer.
func WithOutput(w io.Writer) Option {
	return func(r *Runner) {
		r.out = w
	}
}

// WithErrorOutput sets the error writer.
func WithErrorOutput(w io.Writer) Option {
	return func(r *Runner) {
		r.err = w
	}
}

func WithLoadConfig(fn types.LoadConfigFunc) Option {
	return func(r *Runner) {
		r.loadConfig = fn
	}
}

// WithNewRepository sets the repository constructor.
func WithNewRepository(fn types.NewRepoFunc) Option {
	return func(r *Runner) {
		r.newRepository = fn
	}
}

// WithNewRuleRepo sets the correction-rule repository constructor (issue #25).
func WithNewRuleRepo(fn types.NewRuleRepoFunc) Option {
	return func(r *Runner) {
		r.newRuleRepo = fn
	}
}

// WithNewIngestRunRepo sets the ingest-run repository constructor (issue #159).
// A nil function disables run tracking.
func WithNewIngestRunRepo(fn types.NewIngestRunRepoFunc) Option {
	return func(r *Runner) {
		r.newIngestRuns = fn
	}
}

// WithNewLeaseRepo sets the ingest lease repository constructor (issue #160 /
// HS-PORT-04). A nil function disables distributed mutual exclusion (the runner
// proceeds without a lease and warns).
func WithNewLeaseRepo(fn types.NewLeaseRepoFunc) Option {
	return func(r *Runner) {
		r.newLeaseRepo = fn
	}
}

// WithNewApp sets the application constructor.
func WithNewApp(fn types.NewAppFunc) Option {
	return func(r *Runner) {
		r.newApp = fn
	}
}

// WithNewPublisher sets the publisher constructor.
func WithNewPublisher(fn types.NewPublisherFunc) Option {
	return func(r *Runner) {
		r.newPublisher = fn
	}
}

// WithNewFetcher sets the fetcher constructor.
func WithNewFetcher(fn types.NewFetcherFunc) Option {
	return func(r *Runner) {
		r.newFetcher = fn
	}
}

// WithNow sets the time function.
func WithNow(fn types.NowFunc) Option {
	return func(r *Runner) {
		r.now = fn
	}
}

// WithLoadHeartbeat sets the heartbeat loader.
func WithLoadHeartbeat(fn types.LoadHeartbeatFunc) Option {
	return func(r *Runner) {
		r.loadHeartbeat = fn
	}
}

// RunIngestResult represents the result of running an ingest command.
type RunIngestResult struct {
	RunResult
	Result  *domain.RunRecord
	Summary string
	// StoryReads is the number of content-window story loads of the run
	// (issue #428): zero for the ingestion-only pipeline.
	StoryReads int
}

// LeaseTTL is the default distributed lease lifetime (issue #160 / plan §6).
const LeaseTTL = 20 * time.Minute

// LeaseRenewInterval is the interval between lease renewals (issue #160 / plan
// §6). It must be comfortably less than LeaseTTL so a single network blip
// does not cause a spurious hand-off. Declared as a var (not const) so the
// runner tests can shorten it deterministically; production uses the default.
var LeaseRenewInterval = 5 * time.Minute

// RunIngest runs the ingestion pipeline with distributed mutual exclusion
// (issue #160 / HS-PORT-04). mode is "primary" or "backup"; staleAfter is the
// freshness threshold for the backup pre-check; force skips the staleness
// pre-check but NEVER the lease.
func (r *Runner) RunIngest(ctx context.Context, mode string, staleAfter time.Duration, force bool) *RunIngestResult {
	return r.RunIngestLeagues(ctx, mode, staleAfter, force, nil)
}

// RunIngestLeagues is RunIngest limited to the sources of the selected
// leagues (issue #310, `ingest run --league`); nil or empty selects every
// active league. A selective run polls each selected source once through
// the same fetch loop, records its league scope, and never counts as a
// refresh of every league: it is not the last successful ingest for the
// freshness checks (backup mode, should-run, status) and it does not
// publish the site-wide heartbeat or feed status files. The backup
// pre-check and --force keep their meaning: they compare against the last
// FULL successful run.
func (r *Runner) RunIngestLeagues(ctx context.Context, mode string, staleAfter time.Duration, force bool, leagues []string) *RunIngestResult {
	result := &RunIngestResult{}

	cfg, err := r.loadConfig("", config.Overrides{})
	if err != nil {
		result.ExitCode = 1
		result.Error = fmt.Errorf("failed to load config: %w", err)
		return result
	}

	if err := cfg.Validate(); err != nil {
		result.ExitCode = 1
		result.Error = fmt.Errorf("config validation failed: %w", err)
		return result
	}

	// issue #165 / AC-1: resolve the effective clock once. A doctored clock in
	// production (HSC_FAKE_NOW set) fails closed here — never silently used.
	// When HSC_FAKE_NOW is unset this is just r.now() (behavior unchanged).
	effNow, eerr := cfg.EffectiveNow(r.now())
	if eerr != nil {
		result.ExitCode = 1
		result.Error = fmt.Errorf("resolve effective clock: %w", eerr)
		return result
	}
	nowFn := func() time.Time { return effNow }

	// Issue #158 / AC-4: warn (one line, stderr) when the backend is memory or
	// sqlite-file so an operator does not silently assume shared/persistent
	// storage on a production host. Non-fatal: dev/test use of memory is legal.
	if cfg.StorageBackend == "memory" || cfg.StorageBackend == "sqlite-file" {
		_, _ = fmt.Fprintf(r.err, "Warning: storage backend %q is not shared/persistent; data is per-host only\n", cfg.StorageBackend)
	}

	// Build repository based on storage backend
	repo, err := r.newRepository(cfg.Storage())
	if err != nil {
		result.ExitCode = 1
		result.Error = fmt.Errorf("failed to create repository: %w", err)
		return result
	}

	if registry := cfg.SourceRegistry(); registry.Count() == 0 {
		result.ExitCode = 1
		result.Error = fmt.Errorf("no feed sources are configured")
		return result
	}

	// Issue #310: resolve the league selection. Every selected league must
	// be active; an empty selection is every active league.
	selection, err := cfg.SelectActiveLeagues(leagues)
	if err != nil {
		result.ExitCode = 1
		result.Error = err
		return result
	}
	var leagueScope []string
	if !cfg.IsFullSelection(selection) {
		leagueScope = selection
		_, _ = fmt.Fprintf(r.err, "Selective ingest: leagues %s only; other leagues are not refreshed and this run does not count as a full ingest\n", strings.Join(selection, ","))
	}
	registry := cfg.SourceRegistryFor(selection)
	if leagueScope != nil && len(registry.Enabled()) == 0 {
		result.ExitCode = 1
		result.Error = fmt.Errorf("no enabled source covers leagues %s", strings.Join(selection, ","))
		return result
	}

	teamRegistry, err := cfg.TeamRegistry()
	if err != nil {
		result.ExitCode = 1
		result.Error = fmt.Errorf("failed to load teams: %w", err)
		return result
	}

	// Build application
	var appOpts []application.Option
	appOpts = append(appOpts, application.WithRepository(repo))
	appOpts = append(appOpts, application.WithLookback(cfg.LookbackWindow))
	appOpts = append(appOpts, application.WithPublicationSkew(cfg.PublicationSkew))
	// Issue #581: bound the ingest fan-out; FetchLimit resolves the
	// default when the operator has not set HSC_FETCH_CONCURRENCY.
	appOpts = append(appOpts, application.WithFetchConcurrency(cfg.FetchLimit()))

	// Registry-driven ingestion with real HTTP fetchers
	rateLimiter := rss.NewHostRateLimiter(1 * time.Second)
	etagCache := rss.NewETagCache()

	sourceFetchers := make(map[string]domain.FeedFetcher)
	for _, src := range registry.Enabled() {
		fetcher := r.newFetcher(src,
			rss.WithHTTPDefaults(cfg.HTTPDefaults()),
			rss.WithDefaultTimeout(cfg.RequestTimeout),
			rss.WithRateLimiter(rateLimiter),
			rss.WithETagCache(etagCache),
		)
		sourceFetchers[src.ID] = fetcher
	}
	appOpts = append(appOpts, application.WithRegistry(registry))
	appOpts = append(appOpts, application.WithFetcherMap(sourceFetchers))

	// Issues #177/#334: every source's entries pass the NFL admission gate
	// under its admission policy. A missing ruleset fails closed: no entry
	// of any source is stored until conf/nfl_relevance.yaml is restored.
	relevance, err := cfg.RelevanceClassifier()
	if err != nil {
		result.ExitCode = 1
		result.Error = fmt.Errorf("failed to build NFL relevance gate: %w", err)
		return result
	}
	if relevance != nil {
		appOpts = append(appOpts, application.WithRelevanceClassifier(relevance))
	} else if len(registry.Enabled()) > 0 {
		_, _ = fmt.Fprintf(r.err, "Warning: no NFL relevance ruleset is loaded (%s); every source's entries are withheld\n", cfg.RelevanceFile)
	}
	// Issue #309: with a competition registry and ruleset, the competition
	// classifier is the gate; the NFL relevance decision stays the decision
	// of the relevance league.
	competitions, err := cfg.CompetitionClassifier()
	if err != nil {
		result.ExitCode = 1
		result.Error = fmt.Errorf("failed to build competition classifier: %w", err)
		return result
	}
	// Issue #317: the run records which ruleset and catalog admitted its
	// entries (ingest status, JSON run log).
	var catalogRuleset, catalogDigest string
	if competitions != nil {
		appOpts = append(appOpts, application.WithCompetitionClassifier(competitions))
		catalogRuleset, catalogDigest = competitions.Version(), competitions.CatalogDigest()
	}

	// Issue #428: ingest is ingestion-only. It persists new and changed
	// entries, the source health and the run outcome, and never reads the
	// story catalogue, clusters, ranks or applies correction rules: the
	// export builds every projection from one read of the content window.

	// Issue #159 (HS-PORT-03): register the run in the shared database.
	// Tracking is best-effort: a storage failure must never fail the ingest
	// pipeline (same pattern as heartbeat/feed-health publishing).
	var runsRepo domain.IngestRunRepository
	if r.newIngestRuns != nil {
		if rr, rerr := r.newIngestRuns(cfg.Storage()); rerr == nil && rr != nil {
			runsRepo = rr
		} else if rerr != nil {
			_, _ = fmt.Fprintf(r.err, "Warning: ingest-run tracking unavailable: %v\n", rerr)
		}
	}

	// ---------------------------------------------------------------------
	// Issue #160 (HS-PORT-04): distributed mutual exclusion via a shared
	// database lease. The lease is the SINGLE mechanism that keeps exactly one
	// host doing RSS work at a time.
	// ---------------------------------------------------------------------

	// Build the lease repository (best-effort construction; a failure degrades
	// to "no lease" with a warning — local/dev use, never a remote race).
	var leaseRepo domain.LeaseRepository
	if r.newLeaseRepo != nil {
		if lr, lerr := r.newLeaseRepo(cfg.Storage()); lerr == nil && lr != nil {
			leaseRepo = lr
		} else if errors.Is(lerr, storage.ErrLeaseUnavailable) {
			// memory backend: no cross-host coordination possible.
			_, _ = fmt.Fprintf(r.err, "Warning: distributed lease unavailable (memory backend); proceeding without mutual exclusion\n")
		} else if lerr != nil {
			// A real DB error constructing the lease repo: fail closed so we never
			// run two ingesters unknowingly. The issue mandates that a lease-DB
			// failure is non-zero (never alter last_successful_ingest_at).
			result.ExitCode = 1
			result.Error = fmt.Errorf("failed to create lease repository: %w", lerr)
			return result
		}
	}

	// The holder identity: <origin>:<hostname>:<8-hex-random>. Sanitized to
	// [a-z0-9-] so it never carries secrets or shell metacharacters (plan §7).
	holderID := buildLeaseHolderID(cfg.RunnerOrigin)

	// Run registration state shared with the deferred finalizer below.
	var startedRun domain.IngestRun
	var startedRunRegistered bool
	var lease *domain.Lease
	// leaseLost is written by the renewal goroutine and read by the main
	// goroutine after RunPipeline returns; it must be atomic to be race-free.
	var leaseLost int32
	var skippedIngest bool // true when we register a skipped_* row and bail early

	// registerSkip registers a terminal skipped_* run row (best-effort) and
	// marks the result so the deferred finalizer does not re-finalize it.
	registerSkip := func(status domain.IngestRunStatus) {
		skippedIngest = true
		if runsRepo == nil {
			return
		}
		runID := domain.NewRunID()
		fin := nowFn().UTC()
		skip := domain.IngestRun{
			RunID:      runID.String(),
			Origin:     cfg.RunnerOrigin,
			StartedAt:  nowFn().UTC(),
			FinishedAt: &fin,
			Status:     status,
		}
		fctx, fcancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer fcancel()
		if cerr := runsRepo.Create(fctx, skip); cerr != nil {
			_, _ = fmt.Fprintf(r.err, "Warning: failed to register skipped run: %v\n", cerr)
		}
		if ferr := runsRepo.Finish(fctx, skip); ferr != nil {
			_, _ = fmt.Fprintf(r.err, "Warning: failed to finalize skipped run: %v\n", ferr)
		}
	}

	// releaseLease relinquishes the held lease (guarded; idempotent).
	releaseLease := func() {
		if leaseRepo == nil || lease == nil {
			return
		}
		lctx, lcancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer lcancel()
		if rerr := leaseRepo.Release(lctx, lease); rerr != nil {
			_, _ = fmt.Fprintf(r.err, "Warning: failed to release lease: %v\n", rerr)
		}
	}

	// Defer cleanup: release the lease and (if we actually started a normal run)
	// finalize it with a FRESH context so an interrupt cannot abort the
	// bookkeeping write (AC-6). Skipped runs finalize themselves in registerSkip.
	defer func() {
		releaseLease()
		if !startedRunRegistered || runsRepo == nil || skippedIngest {
			return
		}
		if result.Result == nil {
			return
		}
		finished := domain.NewIngestRunFromRecord(*result.Result, cfg.RunnerOrigin)
		finished.RunID = startedRun.RunID // preserve the registered run id
		finished.Leagues = runLeagueOutcomes(cfg, *result.Result)
		finished.LeagueScope = leagueScope
		finished.CompetitionRuleset, finished.CatalogDigest = catalogRuleset, catalogDigest
		fctx, fcancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer fcancel()
		if ferr := runsRepo.Finish(fctx, finished); ferr != nil {
			_, _ = fmt.Fprintf(r.err, "Warning: failed to finalize ingest run: %v\n", ferr)
		}
		_ = runsRepo.Close()
	}()

	// -----------------------------------------------------------------
	// Step 0: Budget degradation pre-check (issue #534 / DB-PERF-07d).
	// Opt-in: only when the read-consumption budget AND its degradation
	// block are enabled. Once the allowance is exhausted the cycle is
	// deferred entirely — no freshness DB read, no lease, no RSS fetch,
	// no commit, no publish — so the pipeline spends no story reads, the
	// last-known-good site is preserved and no paid overage is enabled
	// (the decision is a pure function of policy and status: it can never
	// enable overages or upgrade a plan). The run is recorded as
	// skipped_budget so a budget-constrained cycle is distinguishable
	// from a successful ingest in status and health output, and it never
	// updates last_successful_ingest_at. Best-effort: a budget evaluation
	// failure warns and the run proceeds normally — degradation must
	// never brick ingestion. --force is the explicit recovery: it bypasses
	// the skip with a visible warning. Normal cadence resumes
	// automatically when the budget allows: the decision is recomputed
	// from live telemetry every cycle and nothing is sticky.
	//
	// Issue #535 (DB-PERF-07e) extends the same pre-check to the telemetry
	// fallback: with on_unavailable: skip the cycle is skipped while the
	// usage metric is missing (recorded as skipped_budget, reason
	// telemetry_unavailable) — unknown usage is never treated as zero. That
	// fallback is an explicit opt-in independent of the degradation block.
	// -----------------------------------------------------------------
	// Issue #535: the evaluation is computed exactly once per cycle here;
	// the reporting phase after the pipeline reuses it (step0Eval) instead
	// of re-running the alert state machine and the burn observation.
	var step0Eval *budgetEvaluation
	if cfg.ReadBudget.Enabled && (cfg.ReadBudget.Degradation.Enabled || cfg.ReadBudget.Telemetry.OnUnavailable == readbudget.TelemetryFallbackSkip) {
		eval, berr := r.evaluateBudget(ctx, cfg, 0, nowFn())
		step0Eval = &eval
		if berr != nil {
			_, _ = fmt.Fprintf(r.err, "Warning: read-consumption budget: %v\n", berr)
		} else if eval.Decision.Skip && !force {
			// The deduplicated alerts (exhaustion) already fired inside
			// evaluateBudget, and the observation is persisted so the
			// next cycle's burn rate derives from this reading. The
			// telemetry-unavailable path has no alerts and no status.
			for _, alert := range eval.Alerts {
				_, _ = fmt.Fprintf(r.err, "%s\n", alert)
			}
			registerSkip(domain.IngestRunSkippedBudget)
			if eval.Unavailable {
				_, _ = fmt.Fprintf(r.out, "Ingest skipped (budget): usage telemetry unavailable after bounded retries; last-known-good site preserved, no overage enabled\n")
			} else {
				_, _ = fmt.Fprintf(r.out, "Ingest skipped (budget): allowance exhausted (consumed %d of %d reads, reset %s); last-known-good site preserved, no overage enabled\n",
					eval.Status.Consumed, eval.Status.Quota, eval.Status.Window.End.UTC().Format(time.RFC3339))
			}
			result.ExitCode = 0
			result.Summary = "skipped: budget"
			return result
		} else if eval.Decision.Skip {
			if eval.Unavailable {
				_, _ = fmt.Fprintf(r.err, "Warning: --force overrides budget degradation: usage telemetry unavailable\n")
			} else {
				_, _ = fmt.Fprintf(r.err, "Warning: --force overrides budget degradation: allowance exhausted (consumed %d of %d reads)\n",
					eval.Status.Consumed, eval.Status.Quota)
			}
		}
	}

	// -----------------------------------------------------------------
	// Step 1: Backup pre-check (mode=backup, unless --force).
	// If the data is already fresh, print a skip and exit 0 WITHOUT touching the
	// lease (cheaper than acquiring just to immediately give up).
	// -----------------------------------------------------------------
	if mode == "backup" && !force && runsRepo != nil {
		lastSuccess, _, serr := runsRepo.LastSuccess(context.Background())
		if serr != nil {
			// DB error on the freshness read: fail closed (existing contract).
			result.ExitCode = 1
			result.Error = fmt.Errorf("failed to read last successful ingest: %w", serr)
			return result
		}
		decision := domain.DecideShouldRun(lastSuccess, nowFn(), staleAfter)
		if !decision.ShouldRun {
			_, _ = fmt.Fprintf(r.out, "Ingest skipped (backup): last successful ingest is fresh (age %s <= threshold %s)\n", decision.Age, staleAfter)
			result.ExitCode = 0
			result.Summary = "skipped: fresh"
			return result
		}
	}

	// -----------------------------------------------------------------
	// Step 2: Acquire the lease (both modes; --force NEVER omits the lease).
	// -----------------------------------------------------------------
	if leaseRepo != nil {
		aCtx, aCancel := context.WithTimeout(ctx, 30*time.Second)
		acquired, ok, aerr := leaseRepo.Acquire(aCtx, holderID, LeaseTTL)
		aCancel()
		if aerr != nil {
			// Lease DB failure: fail closed. Never proceed without knowing who
			// holds the lease; never alter last_successful_ingest_at.
			result.ExitCode = 1
			result.Error = fmt.Errorf("failed to acquire ingest lease: %w", aerr)
			return result
		}
		if !ok {
			// Another host holds a valid lease: register skipped_locked, print a
			// visible skip, exit 0 (AC-1 — not a false error).
			registerSkip(domain.IngestRunSkippedLocked)
			until := "unknown"
			if acquired != nil {
				until = acquired.LeaseUntil.UTC().Format(time.RFC3339)
			}
			_, _ = fmt.Fprintf(r.out, "Ingest skipped (locked): held by %s until %s\n", holderIDOf(acquired), until)
			result.ExitCode = 0
			result.Summary = "skipped: locked"
			return result
		}
		lease = acquired

		// ---------------------------------------------------------------
		// Step 3: Backup in-lock re-check (AC-3 TOCTOU). After acquiring, re-run
		// the freshness check IMMEDIATELY before fetching. If the primary
		// recovered while we were waiting, the data is fresh: release the lease,
		// register skipped_fresh, exit 0 — NO RSS fetch.
		// ---------------------------------------------------------------
		if mode == "backup" && runsRepo != nil {
			lastSuccess, _, serr := runsRepo.LastSuccess(context.Background())
			if serr != nil {
				// Fail closed: we hold the lease, so release it on the way out.
				result.ExitCode = 1
				result.Error = fmt.Errorf("failed to re-check freshness in lock: %w", serr)
				return result // deferred releaseLease runs
			}
			decision := domain.DecideShouldRun(lastSuccess, nowFn(), staleAfter)
			if !decision.ShouldRun {
				registerSkip(domain.IngestRunSkippedFresh)
				_, _ = fmt.Fprintf(r.out, "Ingest skipped (fresh in lock): another host already refreshed (age %s <= threshold %s); releasing lease\n", decision.Age, staleAfter)
				result.ExitCode = 0
				result.Summary = "skipped: fresh in lock"
				return result // deferred releaseLease runs
			}
		}
	}

	// -----------------------------------------------------------------
	// Register the run (status running) and start the pipeline under a
	// cancellable context. The renewal goroutine cancels that context if the
	// lease is lost (AC-4: a lagged holder stops making changes).
	// -----------------------------------------------------------------
	if runsRepo != nil {
		runID := domain.NewRunID()
		startedRun = domain.IngestRun{
			RunID:     runID.String(),
			Origin:    cfg.RunnerOrigin,
			StartedAt: nowFn().UTC(),
			Status:    domain.IngestRunRunning,

			LeagueScope:        leagueScope,
			CompetitionRuleset: catalogRuleset,
			CatalogDigest:      catalogDigest,
		}
		if cerr := runsRepo.Create(context.Background(), startedRun); cerr != nil {
			_, _ = fmt.Fprintf(r.err, "Warning: failed to register ingest run: %v\n", cerr)
			runsRepo = nil // degrade: no tracking for this run
		} else {
			startedRunRegistered = true
		}
	}

	// Add team registry for entity extraction
	appOpts = append(appOpts, application.WithTeamRegistry(teamRegistry))

	// Issue #27: feed quality state, persisted next to the ingest runs. A
	// load failure degrades to run-local diagnostics and disables the save,
	// so a transient read error never resets the accumulated history.
	var healthStore domain.SourceHealthStore
	if hs, ok := runsRepo.(domain.SourceHealthStore); ok {
		states, herr := hs.LoadSourceHealth(context.Background())
		if herr != nil {
			_, _ = fmt.Fprintf(r.err, "Warning: feed quality state unavailable (no backoff, not persisted): %v\n", herr)
		} else {
			healthStore = hs
			appOpts = append(appOpts, application.WithSourceHealth(states, cfg.HealthPolicyFor))
		}
	}

	// Issue #453 / SNAP-04: the generation commits under the held lease's
	// identity; the commit transaction verifies holder + fencing token
	// against the lease row, so a deposed or expired holder can never
	// advance the committed generation.
	if lease != nil {
		appOpts = append(appOpts, application.WithIngestIdentity(holderID, lease.FencingToken))
	}

	app := application.New(appOpts...)
	// Parent issue #431: the application-proxy usage source (opt-in via
	// usage.app_proxy.enabled) reads the live statement instrumentation of
	// this application when no operator-provided usage file is configured.
	r.appUsageCounters = appCountersFrom(app)

	// Build timestamp for pipeline
	now := nowFn()

	// Run pipeline under a cancellable context.
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	// Catch SIGINT/SIGTERM to cancel the pipeline (issue #160: add SIGTERM so a
	// systemd/container stop drives the same abort + release path). Use a single
	// goroutine watching the signal channel.
	signalChan := make(chan os.Signal, 1)
	ossignal.Notify(signalChan, os.Interrupt, syscall.SIGTERM)
	defer ossignal.Stop(signalChan)
	go func() {
		<-signalChan
		cancel()
	}()

	// -----------------------------------------------------------------
	// Renewal goroutine (issue #160 / AC-4). Every LeaseRenewInterval we renew;
	// a lost lease (false) or an unrecoverable error cancels the pipeline and
	// flags leaseLost so the run finalizes as failed (non-zero exit).
	// -----------------------------------------------------------------
	if leaseRepo != nil && lease != nil {
		go func() {
			ticker := time.NewTicker(LeaseRenewInterval)
			defer ticker.Stop()
			for {
				select {
				case <-runCtx.Done():
					return
				case <-ticker.C:
					ok, rerr := leaseRepo.Renew(runCtx, lease, LeaseTTL)
					if rerr != nil && runCtx.Err() == nil {
						// Transient renewal error (flaky network): retry within the
						// TTL rather than aborting immediately (plan §8/R5). If the
						// context was cancelled in the meantime, treat as lost.
						continue
					}
					if !ok {
						// Lease lost: stop all work. A Renew returning false is the
						// authoritative loss-of-ownership signal (fenced by token).
						atomic.StoreInt32(&leaseLost, 1)
						cancel()
						return
					}
				}
			}
		}()
	}

	runRecord := app.RunIngestOnly(runCtx, now)
	result.Result = &runRecord
	result.StoryReads = app.StoryReads()

	// Issue #581: report how the network stage actually ran, so the fan-out
	// is measurable from the run output rather than assumed from the config.
	if phase := app.FetchPhase(); phase.Sources > 0 {
		_, _ = fmt.Fprintf(r.out, "Fetch phase: %s\n", phase)
	}

	// If the lease was lost during the pipeline, force a failed outcome: the
	// homepage must NOT be committed by a holder that no longer owns the lease
	// (AC-4). The bookkeeping write to our own run_id row remains safe.
	if atomic.LoadInt32(&leaseLost) == 1 {
		result.Result.Committed = false
		if result.Result.Status == domain.RunStatusOK || result.Result.Status == domain.RunStatusPartial {
			result.Result.Status = domain.RunStatusFailed
		}
		result.ExitCode = 1
		result.Error = fmt.Errorf("ingest lease lost during pipeline; aborting (no commit)")
		// Still release (guarded, no-op if already gone) and finalize as failed
		// via the deferred path. Return early to skip the normal publish steps.
		return result
	}

	// Issue #27: persist the updated per-source quality state (best-effort).
	// Issue #407: logo metadata of retired sources and of sources whose logo
	// policy was revoked is dropped first, against every configured source
	// (not only this run's league selection); disabled sources keep theirs.
	if healthStore != nil {
		r.saveSourceHealth(healthStore, domain.ReconcileSourceLogos(app.SourceHealth(), cfg.ToDomain()))
	}

	// Issue #533 (DB-PERF-07c): evaluate the read-consumption budget from
	// the configured usage source, emit deduplicated alerts to the run log
	// and attach the status to the heartbeat. Best-effort: budget reporting
	// never changes the run's exit code.
	//
	// Issue #535: when the Step 0 pre-check already ran for this cycle, its
	// evaluation is reused here (the alert state machine and the burn
	// observation ran exactly once); the reporting phase only adds this run's
	// pipeline attribution and renders the surfaces.
	//
	// Parent issue #431: expose the run's aggregate application-side
	// statement instrumentation (statements, returned/written rows,
	// wall-clock latency). These are application-side estimates, never
	// provider-billed counts; the line is skipped when no instrumented
	// statement ran rather than reporting a meaningless zero.
	appTele := app.Consumption()
	if appTele.Statements > 0 {
		_, _ = fmt.Fprintf(r.err, "app telemetry (estimated): statements=%d rows_read=%d rows_written=%d latency_total=%s latency_max=%s\n",
			appTele.Statements, appTele.RowsRead, appTele.RowsWritten, appTele.LatencyTotal, appTele.LatencyMax)
	}
	budgetSection := r.reportBudget(context.Background(), cfg, int64(result.StoryReads), *result.Result.EndedAt, step0Eval)

	// Issue #158 / AC-3, AC-5: gate the site-data writes (heartbeat.json +
	// feeds.json) on ShouldPublishSiteData(). In production the default ("auto")
	// is false so a repo-less VPS/Raspberry host never creates web/data; the run
	// indicators are persisted to the shared storage instead. GitHub Actions sets
	// HSC_PUBLISH_SITE_DATA=true so the committed files keep updating.
	if leagueScope != nil {
		// Issue #310: the heartbeat and feeds.json describe every league; a
		// selective run must not make them look refreshed.
		_, _ = fmt.Fprintf(r.err, "site-data writes skipped: selective ingest (leagues %s)\n", strings.Join(leagueScope, ","))
		_ = app.BuildFeedHealth(*result.Result, *result.Result.EndedAt)
	} else if !cfg.ShouldPublishSiteData() {
		_, _ = fmt.Fprintf(r.err, "site-data writes disabled (HSC_PUBLISH_SITE_DATA=%q); run indicators persisted to storage\n", orAuto(cfg.PublishSiteData))
		// Site-data writes are skipped. The feed-health counters are still
		// computed (and persisted to storage via the ingest-run repository)
		// so the dashboard can read them from Turso later (HS-PORT-07).
		_ = app.BuildFeedHealth(*result.Result, *result.Result.EndedAt)
	} else {
		// Publish heartbeat (best-effort: failures don't affect run exit)
		r.publishSiteData(context.Background(), cfg, *result.Result, *result.Result.EndedAt, budgetSection, func(rec domain.RunRecord, now time.Time) domain.FeedHealth {
			return app.BuildFeedHealth(rec, now)
		})
	}

	// Issue #158 / AC-8: optional single-line JSON run log (HSC_JSON_LOG=true).
	// Field whitelist only: time, run_id, origin, command, status, exit_code,
	// and a few counters. Never includes tokens, DSNs, or other secrets.
	if cfg.ShouldJSONLog() {
		if line, jerr := buildJSONRunLog(result.Result, cfg.RunnerOrigin, result.ExitCode, runLogExtras{
			Leagues: runLeagueOutcomes(cfg, *result.Result), Ruleset: catalogRuleset, Catalog: catalogDigest,
			StoryReads: app.StoryReads(), Budget: budgetSection, AppTelemetry: newAppTelemetryOut(appTele),
		}); jerr == nil {
			_, _ = fmt.Fprintln(r.err, string(line))
		}
	}

	// Build summary
	result.Summary = buildIngestSummary(result.Result) +
		leagueSummary(runLeagueOutcomes(cfg, *result.Result), catalogRuleset, catalogDigest)

	// Set exit code based on status
	if result.Result.Status.IsCritical() {
		result.ExitCode = result.Result.Status.ExitCode()
	} else if !result.Result.Committed {
		result.ExitCode = 1
	} else {
		result.ExitCode = 0
	}

	return result
}

// saveSourceHealth persists the per-source quality states (issue #27). It is
// best-effort: a failure is logged and never affects the run's exit code.
func (r *Runner) saveSourceHealth(store domain.SourceHealthStore, states map[string]domain.SourceHealthState) {
	if len(states) == 0 {
		return
	}
	ids := make([]string, 0, len(states))
	for id := range states {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	list := make([]domain.SourceHealthState, 0, len(ids))
	for _, id := range ids {
		list = append(list, states[id])
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := store.SaveSourceHealth(ctx, list); err != nil {
		_, _ = fmt.Fprintf(r.err, "Warning: failed to persist feed quality state: %v\n", err)
	}
}

// orAuto renders the effective HSC_PUBLISH_SITE_DATA value for log messages,
// normalizing an empty value to "auto" (the default).
func orAuto(v string) string {
	if v == "" {
		return "auto"
	}
	return v
}

// publishSiteData writes the site-data files (heartbeat.json + feeds.json)
// from a completed ingest run record. It is best-effort: failures are logged
// to stderr but never affect the run's exit code (issue #158 / AC-3, AC-5).
// The buildFeedHealth callback is injected so the caller controls how feed
// health is derived (the ingest path uses the live run record's sources;
// the export path re-projects from the DB run record).
// runLeagueOutcomes derives the per-league outcomes of a run (issue #307)
// from the leagues each source is configured for. Nil in the legacy
// single-league mode (no competition registry).
func runLeagueOutcomes(cfg config.Config, rec domain.RunRecord) []domain.LeagueRunOutcome {
	if cfg.Competitions == nil {
		return nil
	}
	reg := cfg.SourceRegistry()
	leaguesOf := func(sourceID string) []string {
		if src, ok := reg.Get(sourceID); ok {
			return src.Leagues
		}
		return nil
	}
	return domain.LeagueRunOutcomes(rec, leaguesOf, cfg.Competitions.Leagues())
}

func (r *Runner) publishSiteData(ctx context.Context, cfg config.Config, rec domain.RunRecord, endedAt time.Time, budget *domain.HeartbeatBudget, buildFeedHealth func(domain.RunRecord, time.Time) domain.FeedHealth) {
	// Publish heartbeat (best-effort: failures don't affect run exit)
	heartbeatPath := cfg.HeartbeatFile
	if hbPub := heartbeat.NewFilePublisher(heartbeatPath); hbPub != nil {
		if hb := domain.NewHeartbeat(rec.RunID.String()); hb != nil {
			hb.FromRunRecord(rec, endedAt)
			// Set PublishedAt when ingest succeeds so heartbeat check sees fresh state
			if rec.Status == domain.RunStatusOK {
				pubTime := endedAt.UTC().Format(time.RFC3339)
				hb.PublishedAt = &pubTime
			}
			// Issue #533: attach the read-consumption budget status so the
			// heartbeat/health surface carries remaining budget, reset time
			// and metric provenance (numbers only — never credentials).
			hb.Budget = budget
			if err := hbPub.Publish(ctx, hb); err != nil {
				_, _ = fmt.Fprintf(r.err, "Warning: failed to publish heartbeat: %v\n", err)
			}
		}
	}

	// Publish feed health (best-effort: failures don't affect run exit)
	if buildFeedHealth == nil {
		return
	}
	feedHealth := buildFeedHealth(rec, endedAt)
	if feedHealth.Version == "" {
		return
	}
	feedsPath := cfg.FeedsFile
	feedsDir := filepath.Dir(feedsPath)
	feedsFile := filepath.Base(feedsPath)
	if fhPub := hugo.NewFeedsDataPublisher(feedsDir, feedsFile); fhPub != nil {
		_, err := fhPub.Publish(ctx, feedHealth)
		if err != nil {
			_, _ = fmt.Fprintf(r.err, "Warning: failed to publish feed health: %v\n", err)
		}
	}
}

// publishSiteDataFromRepo re-publishes the site-data files during export by
// re-projecting the last ingest run from the shared database (issue #163 /
// HS-PORT-07 / AC-8). This keeps web/data/heartbeat.json and web/data/feeds.json
// coherent with Turso even when ingest was skipped (the healthy case). Export
// remains read-only with respect to ingest-run and lease tables: it only
// reads the last run record to derive the site-data content.
func (r *Runner) publishSiteDataFromRepo(ctx context.Context, cfg config.Config) {
	// Build the ingest-run repository (best-effort; a failure means we cannot
	// re-project, so we skip with a log line rather than failing export).
	var runsRepo domain.IngestRunRepository
	if r.newIngestRuns != nil {
		var rerr error
		runsRepo, rerr = r.newIngestRuns(cfg.Storage())
		if rerr != nil {
			_, _ = fmt.Fprintf(r.err, "Warning: cannot re-project site-data from DB (ingest-run repo unavailable): %v\n", rerr)
			return
		}
		defer func() { _ = runsRepo.Close() }() //nolint:errcheck
	} else {
		_, _ = fmt.Fprintf(r.err, "site-data re-projection skipped (no ingest-run repository configured)\n")
		return
	}

	// Read the last attempt (any status) — this is the run whose indicators
	// the site-data should reflect. LastSuccess is used for the freshness
	// semantics of the heartbeat's PublishedAt.
	lastAttempt, hasAttempt, aerr := runsRepo.LastAttempt(ctx)
	if aerr != nil {
		_, _ = fmt.Fprintf(r.err, "Warning: cannot read last ingest run for site-data re-projection: %v\n", aerr)
		return
	}
	if !hasAttempt || lastAttempt == nil {
		_, _ = fmt.Fprintf(r.err, "site-data re-projection skipped (no ingest runs recorded yet)\n")
		return
	}

	// Derive a RunRecord-like view from the IngestRun. The IngestRun carries
	// counters but not per-source detail; we build a minimal RunRecord so
	// BuildFeedHealth can derive per-feed status from the recorded sources.
	rec := domain.RunRecord{
		RunID:          domain.RunID(lastAttempt.RunID),
		StartedAt:      lastAttempt.StartedAt,
		Status:         ingestRunStatusToRunStatus(lastAttempt.Status),
		EntriesFetched: lastAttempt.EntriesFetched,
		StoriesCreated: lastAttempt.StoriesCreated,
		StoriesUpdated: lastAttempt.StoriesUpdated,
	}
	if lastAttempt.FinishedAt != nil {
		fin := lastAttempt.FinishedAt.UTC()
		rec.EndedAt = &fin
	} else {
		now := r.now().UTC()
		rec.EndedAt = &now
	}
	// Committed is true for successful runs (they produced a stored result).
	rec.Committed = lastAttempt.IsSuccess()

	// Build feed health from the re-projected run record. We use a no-op
	// registry-based builder: without the live fetcher map and per-source
	// status from the pipeline, we derive feed health from the run's counters.
	// The FeedHealth will carry the run's status and counters.
	feedHealth := domain.FeedHealth{
		Version:     domain.FeedHealthVersion,
		GeneratedAt: r.now().UTC().Format(time.RFC3339),
		RunID:       lastAttempt.RunID,
		RunStatus:   ingestRunStatusToRunStatus(lastAttempt.Status),
		Duration:    0,
		Sources:     []domain.FeedHealthFeed{},
		Summary: domain.FeedHealthSummary{
			Configured: lastAttempt.SourcesChecked,
			Enabled:    lastAttempt.SourcesChecked,
			Processed:  lastAttempt.SourcesSucceeded,
			Entries:    lastAttempt.EntriesFetched,
			New:        lastAttempt.StoriesCreated,
		},
	}
	if lastAttempt.SourcesSucceeded < lastAttempt.SourcesChecked {
		feedHealth.Summary.Failed = lastAttempt.SourcesChecked - lastAttempt.SourcesSucceeded
	}

	// Issue #27: with the persisted per-source quality state, list every
	// configured feed with its status, last success and diagnosis instead of
	// run-level counters only (the live dashboard otherwise shows no feeds).
	if hs, ok := runsRepo.(domain.SourceHealthStore); ok {
		states, herr := hs.LoadSourceHealth(ctx)
		if herr != nil {
			_, _ = fmt.Fprintf(r.err, "Warning: feed quality state unavailable for site-data: %v\n", herr)
		} else if len(states) > 0 && len(cfg.Sources) > 0 {
			feedHealth = domain.EnrichFeedHealth(feedHealth, cfg.ToDomain(), states, cfg.HealthPolicyFor, r.now().UTC())
		}
	}

	// Issue #533: re-project the budget status alongside the run indicators
	// so the heartbeat keeps carrying it between ingest runs. Best-effort.
	// No pre-check ran on this path, so the reporting phase evaluates
	// (and persists the observation) exactly once, as before.
	budget := r.reportBudget(ctx, cfg, 0, r.now(), nil)

	r.publishSiteData(ctx, cfg, rec, *rec.EndedAt, budget, func(_ domain.RunRecord, _ time.Time) domain.FeedHealth {
		return feedHealth
	})
}

// publishSourceDirectory writes dataDir/sources.json (issue #408 / UX-07):
// every configured source, grouped by publisher, joined with the persisted
// per-source health when the ingest-run store has it. A missing or failing
// health store only marks the feeds not checked; a write or validation
// failure is returned.
func (r *Runner) publishSourceDirectory(ctx context.Context, cfg config.Config, dataDir string) error {
	var states map[string]domain.SourceHealthState
	if r.newIngestRuns != nil {
		if runsRepo, err := r.newIngestRuns(cfg.Storage()); err != nil {
			_, _ = fmt.Fprintf(r.err, "Warning: source directory without health state (ingest-run repo unavailable): %v\n", err)
		} else if runsRepo != nil {
			if hs, ok := runsRepo.(domain.SourceHealthStore); ok {
				loaded, herr := hs.LoadSourceHealth(ctx)
				if herr != nil {
					_, _ = fmt.Fprintf(r.err, "Warning: source directory without health state: %v\n", herr)
				} else {
					states = loaded
					if states == nil {
						states = map[string]domain.SourceHealthState{}
					}
				}
			}
			_ = runsRepo.Close() //nolint:errcheck
		}
	}
	dir := domain.BuildSourceDirectory(cfg.ToDomain(), states, cfg.HealthPolicyFor, r.now().UTC())
	path, changed, err := hugo.WriteSourceDirectory(dataDir, dir)
	if err != nil {
		return fmt.Errorf("source directory: %w", err)
	}
	_, _ = fmt.Fprintf(r.err, "Source directory: %d publishers, %d feeds (%d enabled) -> %s (changed=%v)\n",
		dir.Summary.Publishers, dir.Summary.Feeds, dir.Summary.Enabled, path, changed)
	return nil
}

// ingestRunStatusToRunStatus maps an ingest-run status to a pipeline run
// status for the site-data re-projection. ok/partial map to their pipeline
// equivalents; everything else maps to failed (the site-data reflects a
// non-successful run as a visible failure signal).
func ingestRunStatusToRunStatus(s domain.IngestRunStatus) domain.RunStatus {
	switch s {
	case domain.IngestRunOK:
		return domain.RunStatusOK
	case domain.IngestRunPartial:
		return domain.RunStatusPartial
	default:
		return domain.RunStatusFailed
	}
}

// buildJSONRunLog renders a single-line JSON run-log entry (issue #158 / AC-8).
// The field set is a strict whitelist (time, run_id, origin, command, status,
// exit_code, and a few integer counters) so no secret (Turso token, DSN, etc.)
// can ever appear in the output. The counters are integers; strings come only
// from sanitized, non-secret config fields (origin) or run metadata.
// runLogExtras are the multi-league fields of the JSON run log (issue #317):
// the competition catalog and the per-league outcomes, counts only.
type runLogExtras struct {
	Leagues []domain.LeagueRunOutcome
	Ruleset string
	Catalog string
	// StoryReads is the number of content-window story loads (issue #428).
	StoryReads int
	// Budget is the read-consumption budget status of the run (issue
	// #533); nil when the budget is disabled or no usage source is
	// configured. Numbers and provenance only — never credentials.
	Budget *domain.HeartbeatBudget
	// AppTelemetry is the aggregate application-side statement
	// instrumentation of the run (parent issue #431): statements,
	// returned/written rows and wall-clock latency. Estimates, never
	// provider-billed counts; nil when no instrumented statement ran.
	AppTelemetry *appTelemetryOut
}

// appTelemetryOut is the JSON-run-log projection of one run's application-
// side statement instrumentation (parent issue #431). Latency is reported
// in nanoseconds to avoid truncating sub-millisecond statements.
type appTelemetryOut struct {
	Statements     int64 `json:"statements"`
	RowsRead       int64 `json:"rows_read"`
	RowsWritten    int64 `json:"rows_written"`
	LatencyTotalNs int64 `json:"latency_total_ns"`
	LatencyMaxNs   int64 `json:"latency_max_ns"`
}

// newAppTelemetryOut projects the application's StatementStats into the
// JSON-run-log shape, or nil when no instrumented statement ran (the field
// is then omitted rather than reporting a meaningless zero).
func newAppTelemetryOut(stats application.StatementStats) *appTelemetryOut {
	if stats.Statements == 0 {
		return nil
	}
	return &appTelemetryOut{
		Statements:     stats.Statements,
		RowsRead:       stats.RowsRead,
		RowsWritten:    stats.RowsWritten,
		LatencyTotalNs: int64(stats.LatencyTotal),
		LatencyMaxNs:   int64(stats.LatencyMax),
	}
}

func buildJSONRunLog(rec *domain.RunRecord, origin string, exitCode int, extras runLogExtras) ([]byte, error) {
	if rec == nil {
		return nil, errors.New("nil run record")
	}
	payload := struct {
		Time      string `json:"time"`
		RunID     string `json:"run_id"`
		Origin    string `json:"origin"`
		Command   string `json:"command"`
		Status    string `json:"status"`
		ExitCode  int    `json:"exit_code"`
		Committed bool   `json:"committed"`
		Fetched   int    `json:"entries_fetched"`
		Created   int    `json:"stories_created"`
		Updated   int    `json:"stories_updated"`
		Skipped   int    `json:"stories_skipped"`
		Errors    int    `json:"errors"`
		// Issue #428: content-window story loads of the run (0 for ingest).
		StoryReads int `json:"story_reads"`
		// Issue #533: read-consumption budget status; omitted when the
		// budget is disabled or no usage source is configured.
		Budget *domain.HeartbeatBudget `json:"budget,omitempty"`
		// Issue #317: omitted in the legacy single-league mode.
		Ruleset string                    `json:"competition_ruleset,omitempty"`
		Catalog string                    `json:"catalog_digest,omitempty"`
		Leagues []domain.LeagueRunOutcome `json:"leagues,omitempty"`
		// Parent issue #431: aggregate application-side statement
		// instrumentation; omitted when no instrumented statement ran.
		AppTelemetry *appTelemetryOut `json:"app_telemetry,omitempty"`
	}{
		Time:         rec.StartedAt.UTC().Format(time.RFC3339),
		RunID:        rec.RunID.String(),
		Origin:       origin,
		Command:      "ingest run",
		Status:       rec.Status.String(),
		ExitCode:     exitCode,
		Committed:    rec.Committed,
		Fetched:      rec.EntriesFetched,
		Created:      rec.StoriesCreated,
		Updated:      rec.StoriesUpdated,
		Skipped:      rec.StoriesSkipped,
		Errors:       len(rec.Errors),
		StoryReads:   extras.StoryReads,
		Budget:       extras.Budget,
		Ruleset:      extras.Ruleset,
		Catalog:      extras.Catalog,
		Leagues:      extras.Leagues,
		AppTelemetry: extras.AppTelemetry,
	}
	return json.Marshal(payload)
}

// buildLeaseHolderID composes a sanitized holder identity:
// <origin>:<hostname>:<8-hex-random>. The colon-separated form is human-readable
// in logs and the DB; the random suffix disambiguates processes on the same host
// (e.g., two ingesters on one box during an upgrade). The whole value is
// lowercased and restricted to [a-z0-9:-] (plan §7: no secrets, no shell
// metacharacters). The random suffix is crypto-random so two holders can never
// collide by chance.
func buildLeaseHolderID(origin string) string {
	hostname, herr := os.Hostname()
	if herr != nil || hostname == "" {
		hostname = "unknown"
	}
	randBytes := make([]byte, 4)
	_, _ = rand.Read(randBytes)
	randHex := hex.EncodeToString(randBytes)
	id := fmt.Sprintf("%s:%s:%s", origin, hostname, randHex)
	return sanitizeHolderID(id)
}

// sanitizeHolderID restricts a holder ID to [a-z0-9:-] (lowercased). Any other
// rune is dropped. This guarantees the value stored in the DB and printed in
// logs carries no secrets or shell metacharacters (plan §7).
func sanitizeHolderID(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == ':' || r == '-' {
			b.WriteRune(r)
		}
	}
	if b.Len() == 0 {
		return "unknown"
	}
	return b.String()
}

// holderIDOf returns the holder_id of a lease, or "unknown" when the lease is
// nil (used only in the skip message).
func holderIDOf(l *domain.Lease) string {
	if l == nil {
		return "unknown"
	}
	return l.HolderID
}

// buildIngestSummary builds a summary string for the ingest result.
// leagueSummary renders the per-league part of the ingest summary (issue
// #317): the competition catalog, then each league's sources and admission
// counters. Empty in the legacy single-league mode.
func leagueSummary(outcomes []domain.LeagueRunOutcome, ruleset, digest string) string {
	if len(outcomes) == 0 && ruleset == "" {
		return ""
	}
	buf := &strings.Builder{}
	fmt.Fprintf(buf, "\nLeagues (competition ruleset=%s catalog=%s):\n", orNone(ruleset), orNone(digest))
	for _, o := range outcomes {
		fmt.Fprintf(buf, "  %s: status=%s sources=%d/%d fetched=%d created=%d updated=%d classified=%d accepted=%d rejected=%d ambiguous=%d\n",
			o.League, o.Status, o.SourcesSucceeded, o.SourcesChecked, o.EntriesFetched, o.StoriesCreated, o.StoriesUpdated,
			o.Classified, o.Accepted, o.Rejected, o.Ambiguous)
	}
	return buf.String()
}

func buildIngestSummary(result *domain.RunRecord) string {
	buf := &strings.Builder{}

	fmt.Fprintf(buf, "Run ID: %s\n", result.RunID)
	fmt.Fprintf(buf, "Started at: %s\n", result.StartedAt.Format(time.RFC3339))

	if result.EndedAt != nil {
		fmt.Fprintf(buf, "Ended at: %s\n", result.EndedAt.Format(time.RFC3339))
	}

	fmt.Fprintf(buf, "Status: %s\n", result.Status)

	if result.LastPublishedAt != nil {
		fmt.Fprintf(buf, "Last published at: %s\n", result.LastPublishedAt.Format(time.RFC3339))
	}

	// Issue #428: ingest stores entries only; the homepage is built and
	// published by the export.
	if result.Committed {
		fmt.Fprintf(buf, "Ingest committed successfully\n")
	} else {
		fmt.Fprintf(buf, "Ingest was not committed\n")
	}

	fmt.Fprintf(buf, "\nEntries:\n")
	fmt.Fprintf(buf, "  Fetched: %d\n", result.EntriesFetched)
	fmt.Fprintf(buf, "  Created: %d\n", result.StoriesCreated)
	fmt.Fprintf(buf, "  Updated: %d\n", result.StoriesUpdated)
	fmt.Fprintf(buf, "  Skipped: %d\n", result.StoriesSkipped)

	// Issue #177: per-source NFL relevance gate counters (counts only, no
	// article data).
	gateHeader := false
	for _, src := range result.Sources {
		g := src.Relevance
		if g == nil {
			continue
		}
		if !gateHeader {
			fmt.Fprintf(buf, "\nNFL relevance gate:\n")
			gateHeader = true
		}
		fmt.Fprintf(buf, "  %s: ruleset=%s classified=%d accepted=%d rejected=%d ambiguous=%d\n",
			src.SourceID, orNone(g.RulesetVersion), g.Classified, g.Accepted, g.Rejected, g.Ambiguous)
	}

	// Issue #175: sources skipped because their poll_interval has not
	// elapsed since their last attempt.
	deferredHeader := false
	for _, src := range result.Sources {
		if src.NextPollAt == nil {
			continue
		}
		if !deferredHeader {
			fmt.Fprintf(buf, "\nNot due (poll_interval):\n")
			deferredHeader = true
		}
		fmt.Fprintf(buf, "  %s: next poll at %s\n", src.SourceID, src.NextPollAt.UTC().Format(time.RFC3339))
	}

	if result.Homepage != nil {
		fmt.Fprintf(buf, "\nHomepage:\n")
		fmt.Fprintf(buf, "  Stories built: %d\n", len(result.Homepage.RankedStories))
		fmt.Fprintf(buf, "  Notes added: %d\n", len(result.Homepage.Notes))
	}

	// Issue #428: the ingestion-only pipeline never clusters; groups are
	// only reported for a record of the legacy combined pipeline.
	if result.GroupsCreated > 0 {
		fmt.Fprintf(buf, "\nGroups:\n")
		fmt.Fprintf(buf, "  Created: %d\n", result.GroupsCreated)
		fmt.Fprintf(buf, "  Articles grouped: %d\n", result.ArticlesGrouped)
		fmt.Fprintf(buf, "  Articles solo: %d\n", result.ArticlesSolo)
	}

	if len(result.Errors) > 0 {
		fmt.Fprintf(buf, "\nErrors:\n")
		for _, err := range result.Errors {
			fmt.Fprintf(buf, "  - %v\n", err)
		}
	}

	return buf.String()
}

// RunExportResult represents the result of running an export command.
type RunExportResult struct {
	RunResult
	SnapshotResult   application.SnapshotResult
	StoryPagesResult application.StoryPageResult
	// StoryReads is the number of content-window story loads of the export
	// (issue #428): one for a normal export. The zero-over-N diagnostic
	// (StoryWindowReport) is a separate cold-path count query.
	StoryReads int
	// Consumption is the aggregate application-side statement
	// instrumentation of the export (parent issue #431): statements,
	// returned/written rows and wall-clock latency. Estimates, never
	// provider-billed counts.
	Consumption application.StatementStats
	// Media reports the image preparation of this export (issue #322);
	// Enabled is false when no media directory was given.
	Media domain.MediaReport
	// BudgetDegraded is the reason non-essential work was deferred by the
	// opt-in budget degradation (issue #534 / DB-PERF-07d): "exhausted"
	// or "tight_budget"; empty when the export ran at normal cadence.
	BudgetDegraded string
}

// MediaOptions enables image preparation in an export (issue #322).
type MediaOptions struct {
	// Dir receives the prepared variant files; empty disables preparation,
	// and images that may only be copied are then omitted.
	Dir string
	// CacheDir, when set, keeps prepared copies between runs for sources
	// that permit caching.
	CacheDir string
}

// RunExport runs the export pipeline without image preparation.
func (r *Runner) RunExport(ctx context.Context, dryRun bool, dataDir, dataFile string) *RunExportResult {
	return r.RunExportWithMedia(ctx, dryRun, dataDir, dataFile, MediaOptions{}, "")
}

// RunExportWithMedia runs the export pipeline. With media.Dir set, images
// whose source permits copying are prepared into it (never in a dry run).
// Media problems never fail the export: they omit images.
func (r *Runner) RunExportWithMedia(ctx context.Context, dryRun bool, dataDir, dataFile string, mediaOpts MediaOptions, jsonArtifactPath string) *RunExportResult {
	result := &RunExportResult{}

	cfg, err := r.loadConfig("", config.Overrides{})
	if err != nil {
		result.ExitCode = 1
		result.Error = fmt.Errorf("failed to load config: %w", err)
		return result
	}

	if err := cfg.Validate(); err != nil {
		result.ExitCode = 1
		result.Error = fmt.Errorf("config validation failed: %w", err)
		return result
	}

	// Issue #427: one UTC as-of for the snapshot, the story pages and the
	// content window. It honors the effective clock (HSC_FAKE_NOW in dev),
	// like ingest, so a pinned clock projects the same window end to end; in
	// production a test-only clock still fails closed.
	effNow, eerr := cfg.EffectiveNow(r.now())
	if eerr != nil {
		result.ExitCode = 1
		result.Error = fmt.Errorf("resolve effective clock: %w", eerr)
		return result
	}
	asOf := effNow.UTC()

	resolvedDataDir := dataDir
	if resolvedDataDir == "" {
		resolvedDataDir = cfg.DataDir
	}
	resolvedDataFile := dataFile
	if resolvedDataFile == "" {
		resolvedDataFile = cfg.DataFile
	}

	// Build repository
	repo, err := r.newRepository(cfg.Storage())
	if err != nil {
		result.ExitCode = 1
		result.Error = fmt.Errorf("failed to create repository: %w", err)
		return result
	}

	teamRegistry, err := cfg.TeamRegistry()
	if err != nil {
		result.ExitCode = 1
		result.Error = fmt.Errorf("failed to load teams: %w", err)
		return result
	}

	// Build clusterer and scorer (fixed time for determinism in tests)
	clustering := cfg.ClustererSettings()
	scorer, err := r.evidenceScorer(cfg, domain.NewScorer().WithTime(time.Date(2024, 1, 15, 12, 0, 0, 0, time.UTC)))
	if err != nil {
		result.ExitCode = 1
		result.Error = err
		return result
	}

	// Build snapshot publisher (writes to Hugo data directory)
	snapshotPublisher := hugo.NewDataPublisher(resolvedDataDir, resolvedDataFile)

	// Issue #534 (DB-PERF-07d): opt-in budget degradation. When the budget
	// is tight, defer the export's non-essential work: image preparation.
	// The snapshot artifact itself is essential — it is what Pages deploys
	// — so it is always built; omitted images never fail an export (the
	// pre-existing media contract). The evaluation is stateless and
	// best-effort: it never fires alerts, never writes budget state, and a
	// failure warns and keeps normal preparation. Degradation resumes
	// automatically when the budget allows. Issue #535 extends the same
	// gate to the telemetry fallback: with on_unavailable: defer or skip,
	// image preparation is deferred while the metric is missing (reason
	// telemetry_unavailable) — the essential snapshot artifact is still
	// always built.
	deferMedia := false
	if cfg.ReadBudget.Enabled && (cfg.ReadBudget.Degradation.Enabled ||
		cfg.ReadBudget.Telemetry.OnUnavailable == readbudget.TelemetryFallbackDefer ||
		cfg.ReadBudget.Telemetry.OnUnavailable == readbudget.TelemetryFallbackSkip) {
		eval, berr := r.computeBudget(ctx, cfg, 0, asOf, budgetalert.State{})
		if berr != nil {
			_, _ = fmt.Fprintf(r.err, "Warning: read-consumption budget: %v\n", berr)
		} else if decision := eval.Decision; decision.Defer || decision.Skip {
			deferMedia = true
			result.BudgetDegraded = decision.Reason
			_, _ = fmt.Fprintf(r.err, "Budget degradation: media preparation deferred (%s); images omitted per the media contract\n", decision.Reason)
		}
	}

	// Issue #322: optional image preparation. A preparer that cannot be
	// created leaves the export without copied images, never failed.
	var preparer *media.Preparer
	if mediaOpts.Dir != "" && !dryRun && !deferMedia {
		p, perr := media.NewPreparer(media.Options{
			OutDir:    mediaOpts.Dir,
			CacheDir:  mediaOpts.CacheDir,
			UserAgent: cfg.UserAgent,
			Policy:    cfg.Media,
		})
		if perr != nil {
			_, _ = fmt.Fprintf(r.err, "Warning: image preparation disabled: %v\n", perr)
		} else {
			preparer = p
		}
	}
	var imagePreparer domain.ImagePreparer
	if preparer != nil {
		imagePreparer = preparer
	}

	// Issue #369: export reevaluates legacy stories (stored without a valid
	// admission decision) with the same NFL relevance gate ingest uses, from
	// the stored metadata and the source's admission policy. An invalid
	// ruleset already failed loadConfig above (the export writes nothing and
	// the last known good site stays); a missing ruleset leaves the gate nil
	// so legacy stories stay withheld (fail closed).
	relevance, err := cfg.RelevanceClassifier()
	if err != nil {
		result.ExitCode = 1
		result.Error = fmt.Errorf("failed to build NFL relevance gate: %w", err)
		return result
	}
	if relevance == nil {
		_, _ = fmt.Fprintf(r.err, "Warning: no NFL relevance ruleset is loaded (%s); stories without a valid admission decision are withheld\n", cfg.RelevanceFile)
	}

	// The controlled roster/coaching entity registry (issue #32 / HS-032)
	// is attached to the people extractor by cfg.PersonExtractor; a
	// malformed registry fails the export instead of silently degrading
	// disambiguation.
	if _, err := cfg.EntityRegistry(teamRegistry); err != nil {
		result.ExitCode = 1
		result.Error = fmt.Errorf("failed to build entity registry: %w", err)
		return result
	}

	// Issue #458 / SNAP-09: the v1 artifact's feed health must carry the
	// COMMITTED source-health observations. Export never fetches, so an
	// in-memory-only state would publish an empty feed-health member and the
	// read-only consumer would re-project every source as "not_checked" while
	// the direct data files report the committed health. Load the committed
	// state exactly like the ingest path does; a load failure degrades to the
	// previous behavior (empty member) with a warning, never a failed export.
	var exportHealthOpts []application.Option
	if r.newIngestRuns != nil {
		if rr, rerr := r.newIngestRuns(cfg.Storage()); rerr == nil && rr != nil {
			if hs, ok := rr.(domain.SourceHealthStore); ok {
				states, herr := hs.LoadSourceHealth(ctx)
				if herr != nil {
					_, _ = fmt.Fprintf(r.err, "Warning: feed quality state unavailable for export (artifact feed health empty): %v\n", herr)
				} else {
					exportHealthOpts = append(exportHealthOpts, application.WithSourceHealth(states, cfg.HealthPolicyFor))
				}
			}
		}
	}

	// Build application
	appOpts := []application.Option{
		application.WithRelevanceClassifier(relevance),
		application.WithRepository(repo),
		application.WithTeamRegistry(teamRegistry),
		// League sections of the site (issue #313), from conf/leagues.yaml.
		application.WithCompetitionRegistry(cfg.Competitions),
		// Source registry (issue #281): only used by export to resolve
		// publication names from conf/sources.yaml for the snapshot and
		// story pages; export never fetches feeds.
		application.WithRegistry(cfg.SourceRegistry()),
		// Dynamic people extraction (issue #264), tuned by conf/entities.yaml.
		application.WithPersonExtractor(cfg.PersonExtractor(teamRegistry)),
		// Dynamic topic tags and the tag cloud (issue #265).
		application.WithTopicExtractor(cfg.TopicExtractor(teamRegistry)),
		// Readable headlines (issue #148), tuned by conf/entities.yaml.
		application.WithHeadlineCaser(cfg.HeadlineCaser()),
		application.WithClusterer(clustering),
		application.WithScorer(scorer),
		application.WithSnapshotPublisher(snapshotPublisher),
		application.WithMaxStoryFailureRatio(cfg.MaxStoryFailureRatio),
		// Issue #427: the routine content window of the snapshot and the
		// story pages, so both project the same recent stories.
		application.WithContentRetention(cfg.ContentRetentionDays),
		// Ranking history and trends (issue #29): the SQLite, Turso and
		// memory repositories keep the history in the story database;
		// any other repository exports without trends.
		application.WithRankHistory(rankHistoryOf(repo), cfg.Trends),
		application.WithImagePreparer(imagePreparer),
		// Issue #454 / SNAP-05: the JSON-only v1 artifact is projected
		// from the committed state; empty path keeps it disabled.
		application.WithJSONSnapshotOut(jsonArtifactPath),
	}
	appOpts = append(appOpts, exportHealthOpts...)

	app := application.New(appOpts...)
	// Parent issue #431: expose the application's statement instrumentation
	// to the opt-in application-proxy usage source for the site-data
	// re-projection's budget reporting below.
	r.appUsageCounters = appCountersFrom(app)

	if preparer != nil {
		defer func() {
			// After a successful export, remove the variants and cache
			// entries it did not use (a failed export leaves the previous
			// files for the previous homepage.json). Then report the media
			// work (secret-free).
			if result.Error == nil && result.ExitCode == 0 {
				preparer.Finish()
			}
			result.Media = preparer.Report()
			if line, jerr := json.Marshal(result.Media); jerr == nil {
				_, _ = fmt.Fprintf(r.err, "Media: %s\n", line)
			}
		}()
	}

	// Issue #163 (HS-PORT-07 / AC-8): re-publish site-data files (heartbeat.json
	// + feeds.json) as a re-projection of the shared DB. When ingest is skipped
	// (the healthy case), the committed files would otherwise go stale; export
	// keeps them coherent with Turso without modifying ingest-run or lease rows.
	if cfg.ShouldPublishSiteData() {
		r.publishSiteDataFromRepo(ctx, cfg)
	}

	// Issue #428: the export reads the content window once. A dry run
	// builds the preview; a live run builds and publishes in one pass (a
	// preview before it would read and cluster the same working set again).
	defer func() { result.StoryReads = app.StoryReads(); result.Consumption = app.Consumption() }()
	if dryRun {
		snapshotResult := app.RunSnapshotPreview(context.Background(), asOf)
		result.SnapshotResult = snapshotResult

		// Dry run: output result but skip write and heartbeat update
		_, _ = fmt.Fprintf(r.out, "Snapshot preview complete\n")
		_, _ = fmt.Fprintf(r.out, "  Committed: %v\n", snapshotResult.PubResult.Committed)
		_, _ = fmt.Fprintf(r.out, "  Changed: %v\n", snapshotResult.PubResult.Changed)
		_, _ = fmt.Fprintf(r.out, "  Path: %v\n", snapshotResult.PubResult.Path)
		_, _ = fmt.Fprintf(r.out, "  Version: %v\n", snapshotResult.PubResult.Version)
		_, _ = fmt.Fprintf(r.out, "  Stories built: %d\n", snapshotResult.StoriesBuilt)

		if len(snapshotResult.PubResult.Errors) > 0 {
			_, _ = fmt.Fprintf(r.out, "  Errors: %v\n", snapshotResult.PubResult.Errors)
		}

		if len(snapshotResult.Errors) > 0 {
			_, _ = fmt.Fprintf(r.out, "Application errors: %v\n", snapshotResult.Errors)
			result.ExitCode = 2
		}
	} else {
		// Issue #229 / AC-5: capture the previous on-disk story count BEFORE the
		// export overwrites the data file. This lets us detect zero-over-N
		// (exported 0 stories but the on-disk file had > 0) after RunSnapshot
		// writes the new snapshot. The read is best-effort: a missing/unreadable
		// prior file means "never deployed" (no zero-over-N).
		prevStories := 0
		if prevData, perr := os.ReadFile(filepath.Join(resolvedDataDir, resolvedDataFile)); perr == nil { // #nosec G304: resolvedDataDir + resolvedDataFile are operator-controlled config paths
			var prev domain.Snapshot
			if json.Unmarshal(prevData, &prev) == nil {
				prevStories = len(prev.Stories)
			}
		}

		// Live run: execute and write to storage
		snapshotResult := app.RunSnapshot(ctx, asOf)
		result.SnapshotResult = snapshotResult

		// Issue #29: ranking history problems never fail the export; the
		// snapshot is published without trends or without being recorded.
		for _, w := range snapshotResult.Trends.Warnings {
			_, _ = fmt.Fprintf(r.err, "Warning: %v\n", w)
		}
		if q := snapshotResult.Quarantined; len(q) > 0 {
			_, _ = fmt.Fprintf(r.err, "Warning: %d snapshot stories quarantined: %v\n", len(q), q)
		}
		// Issue #345: a multi-publisher story without a story page
		// reference links to an original article on the homepage.
		if m := snapshotResult.MissingStoryRoutes; len(m) > 0 {
			_, _ = fmt.Fprintf(r.err, "Warning: %d multi-publisher stories have no story page reference: %v\n", len(m), m)
		}
		// Issue #339: stories without a valid admission decision that the
		// current gate does not admit never reach the snapshot.
		if el := snapshotResult.Eligibility; el.Withheld > 0 {
			_, _ = fmt.Fprintf(r.err, "Warning: %d of %d stored stories withheld from export without a valid admission decision (history %v)\n",
				el.Withheld, el.Considered, el.ByHistory)
		}

		// #270: a snapshot build/publish error means homepage.json was not
		// written; fail loudly instead of reporting a successful export.
		if len(snapshotResult.Errors) > 0 {
			err := fmt.Errorf("snapshot failed: %w", errors.Join(snapshotResult.Errors...))
			_, _ = fmt.Fprintf(r.err, "Error: %v\n", err)
			result.Error = err
			result.ExitCode = 1
			return result
		}

		// Issue #454 / SNAP-05: report the JSON artifact built from the
		// committed state (secret-free, one line). Issue #580 / SNAP-11: the
		// data-as-of anchor and where it came from travel with it — an artifact
		// that is NOT anchored to committed state re-enables per-cycle identity
		// churn, so that fact is reported, never silent.
		if info := snapshotResult.JSONArtifact; info != nil {
			_, _ = fmt.Fprintf(r.out, "JSON artifact: %s (generation %s, revision %s, data as of %s [%s])\n",
				info.Path, info.GenerationID, info.StateRevision, info.DataAsOf, info.DataAsOfSource)
			if info.DataAsOfSource != "" && info.DataAsOfSource != "committed state" {
				_, _ = fmt.Fprintf(r.err, "Warning: snapshot identity is not anchored to the committed state: %s\n", info.DataAsOfSource)
			}
		}

		// Issue #408 (UX-07): the source directory (sources.json) lists
		// every configured feed, from the registry, beside homepage.json.
		// It is written on every live export, independent of the last
		// ingest run and of HSC_PUBLISH_SITE_DATA; only the joined health
		// state is best-effort.
		if err := r.publishSourceDirectory(ctx, cfg, resolvedDataDir); err != nil {
			_, _ = fmt.Fprintf(r.err, "Error: %v\n", err)
			result.Error = err
			result.ExitCode = 1
			return result
		}

		// Issue #456 / SNAP-07: the story pages travel with the snapshot
		// (homepage.json storyPages), rendered by the Hugo stories content
		// adapter; no Markdown is written. Report the projection for the
		// export summary.
		if snapshotResult.StoryPages != nil {
			result.StoryPagesResult = *snapshotResult.StoryPages
		}

		// Issue #229 / AC-5: zero-over-N guard. If the exported snapshot has 0
		// stories but the on-disk file (pre-export) had > 0 stories, this is a
		// regression: exit 3 (distinct from generic failure exit 1) so the
		// workflow can distinguish "deliberate empty" from "data loss".
		exportedStories := len(snapshotResult.Snapshot.Stories)
		if exportedStories == 0 && prevStories > 0 {
			reason := fmt.Sprintf("zero-over-N: exported 0 stories, on-disk file had %d", prevStories)
			// Issue #427: an empty routine working set is legitimate when every
			// stored story is outside the content window (expired, undated or
			// future-dated), not a data-loss incident. The report is a cold-path
			// diagnostic: it runs only here.
			if report, rerr := app.StoryWindowReport(ctx, asOf); rerr == nil && report.Stored > 0 && report.InWindow+report.Groups == 0 {
				reason += fmt.Sprintf("; all %d stored stories are outside the %s..%s content window (%d expired, %d future, %d undated, %d grouped by an older representative) — legitimate expiry, not data loss",
					report.Stored,
					report.From.UTC().Format(time.RFC3339), report.Until.UTC().Format(time.RFC3339),
					report.Expired, report.Future, report.Undated, report.Groups)
			}
			_, _ = fmt.Fprintf(r.err, "Warning: %s\n", reason)
			result.ExitCode = 3
			result.Error = errors.New(reason)
		}

		// Issue #229 / AC-7: emit the export diagnostics JSON line (secret-free).
		if cfg.ShouldJSONLog() {
			exported := len(snapshotResult.Snapshot.Stories)
			latest := len(snapshotResult.Snapshot.Latest)
			payload := struct {
				Time            string `json:"time"`
				Origin          string `json:"origin"`
				Command         string `json:"command"`
				ExportedStories int    `json:"exported_stories"`
				StoryReads      int    `json:"story_reads"`
				Latest          int    `json:"latest"`
				GeneratedAt     string `json:"generated_at"`
				ExitCode        int    `json:"exit_code"`
			}{
				Time:            time.Now().UTC().Format(time.RFC3339),
				Origin:          cfg.RunnerOrigin,
				Command:         "export run",
				ExportedStories: exported,
				StoryReads:      app.StoryReads(),
				Latest:          latest,
				GeneratedAt:     snapshotResult.Snapshot.GeneratedAt,
				ExitCode:        result.ExitCode,
			}
			if line, jerr := json.Marshal(payload); jerr == nil {
				_, _ = fmt.Fprintln(r.err, string(line))
			}
		}
	}

	return result
}

// rankHistoryOf returns the ranking history store of repo (issue #29), or
// nil when the repository does not keep one.
func rankHistoryOf(repo domain.Repository) domain.RankHistoryStore {
	if rh, ok := repo.(domain.RankHistoryStore); ok {
		return rh
	}
	return nil
}

// CheckHeartbeatResult represents the result of checking heartbeat status.
type CheckHeartbeatResult struct {
	RunResult
	Stale bool
}

// CheckHeartbeat checks if the last heartbeat is stale.
func (r *Runner) CheckHeartbeat(ctx context.Context, heartbeatFile string, staleAfter time.Duration) *CheckHeartbeatResult {
	result := &CheckHeartbeatResult{}

	// issue #165 / AC-1: resolve the effective clock so HSC_FAKE_NOW pins the
	// staleness decision in dev and fails closed in production. The config load
	// is best-effort: if it fails we fall back to the injected r.now() (the
	// operator's own config check will surface the real error). A doctored clock
	// with a loadable config still fails closed via EffectiveNow.
	nowFn := func() time.Time { return r.now() }
	if cfg, cerr := r.loadConfig("", config.Overrides{}); cerr == nil {
		if eff, eerr := cfg.EffectiveNow(r.now()); eerr == nil {
			nowFn = func() time.Time { return eff }
		} else {
			result.ExitCode = 1
			result.Error = fmt.Errorf("resolve effective clock: %w", eerr)
			return result
		}
	}

	hb, ok, err := r.loadHeartbeat(heartbeatFile)
	if err != nil {
		result.ExitCode = 1
		result.Error = fmt.Errorf("failed to load heartbeat: %w", err)
		_, _ = fmt.Fprintf(r.err, "Error loading heartbeat: %v\n", err)
		return result
	}

	if !ok {
		// File doesn't exist - print warning and exit cleanly
		_, _ = fmt.Fprintf(r.err, "Warning: Heartbeat file not found: %s (first run or deleted)\n", heartbeatFile)
		result.ExitCode = 0
		return result
	}

	// Print summary (matches legacy output format)
	_, _ = fmt.Fprintln(r.out, "Heartbeat status:")
	_, _ = fmt.Fprintf(r.out, "  Version: %s\n", hb.Version)
	_, _ = fmt.Fprintf(r.out, "  Run ID: %s\n", hb.RunID)
	_, _ = fmt.Fprintf(r.out, "  Status: %s\n", hb.Status)
	_, _ = fmt.Fprintf(r.out, "  Attempted at: %s\n", hb.AttemptedAt)
	if hb.IngestedAt != nil {
		_, _ = fmt.Fprintf(r.out, "  Ingested at: %s\n", *hb.IngestedAt)
	} else {
		_, _ = fmt.Fprintf(r.out, "  Ingested at: (none)\n")
	}
	if hb.PublishedAt != nil {
		_, _ = fmt.Fprintf(r.out, "  Published at: %s\n", *hb.PublishedAt)
	} else {
		_, _ = fmt.Fprintf(r.out, "  Published at: (none)\n")
	}
	_, _ = fmt.Fprintf(r.out, "  Sources checked: %d\n", hb.SourcesChecked)
	_, _ = fmt.Fprintf(r.out, "  Sources failed: %d\n", hb.SourcesFailed)
	_, _ = fmt.Fprintf(r.out, "  Errors: %d\n", len(hb.Errors))
	if len(hb.Errors) > 0 {
		_, _ = fmt.Fprintln(r.out, "  Errors (first 5):")
		for i, e := range hb.Errors {
			if i >= 5 {
				break
			}
			_, _ = fmt.Fprintf(r.out, "    %s\n", e)
		}
	}
	if hb.Budget != nil {
		printHeartbeatBudget(r.out, hb.Budget)
	}

	// Check staleness
	now := nowFn()
	isStale := hb.IsStale(now, staleAfter)

	_, _ = fmt.Fprintf(r.out, "  Stale threshold: %v\n", staleAfter)
	if isStale {
		_, _ = fmt.Fprintln(r.out, "  Stale: YES (publication not fresh)")
		result.Stale = true
		result.ExitCode = 1
		result.Error = fmt.Errorf("heartbeat is stale")
		return result
	}

	_, _ = fmt.Fprintln(r.out, "  Stale: no")
	result.ExitCode = 0
	return result
}

type CheckConfigResult struct {
	RunResult
}

func (r *Runner) CheckConfig(ctx context.Context, format string) *CheckConfigResult {
	return r.CheckConfigLeagues(ctx, format, nil)
}

// CheckConfigLeagues is CheckConfig with a league selection (issue #310,
// `config check --league`): the selected leagues must exist, and the league
// coverage (sources polled and not polled per league) is limited to them.
func (r *Runner) CheckConfigLeagues(ctx context.Context, format string, leagues []string) *CheckConfigResult {
	result := &CheckConfigResult{}

	cfg, err := r.loadConfig("", config.Overrides{})
	if err != nil {
		result.ExitCode = 1
		result.Error = fmt.Errorf("failed to load config: %w", err)
		return result
	}

	if err := cfg.Validate(); err != nil {
		result.ExitCode = 1
		result.Error = fmt.Errorf("config validation failed: %w", err)
		return result
	}

	selection, err := cfg.SelectLeagues(leagues)
	if err != nil {
		result.ExitCode = 1
		result.Error = err
		return result
	}
	if len(leagues) == 0 {
		selection = nil // every registry league, disabled ones included
	}
	coverage := cfg.LeagueCoverage(selection)

	switch format {
	case "json":
		output, err := cfg.MarshalJSON()
		if err == nil && coverage != nil {
			output, err = withLeagueCoverage(output, coverage)
		}
		if err != nil {
			result.ExitCode = 1
			result.Error = fmt.Errorf("failed to marshal config: %w", err)
			return result
		}
		_, _ = fmt.Fprintln(r.out, string(output))
	default:
		_, _ = fmt.Fprintln(r.out, cfg)
		for _, c := range coverage {
			state := "active"
			if !c.Active {
				state = "disabled"
			}
			_, _ = fmt.Fprintf(r.out, "League %s (%s): polled=[%s] not_polled=[%s]\n", c.League, state, strings.Join(c.Polled, ","), strings.Join(c.NotPolled, ","))
			if c.Active && len(c.Polled) == 0 {
				_, _ = fmt.Fprintf(r.err, "Warning: active league %s has no enabled source\n", c.League)
			}
		}
	}

	result.ExitCode = 0
	return result
}

// withLeagueCoverage adds the league coverage (issue #310) to the JSON
// rendering of the configuration.
func withLeagueCoverage(cfgJSON []byte, coverage []config.LeagueCoverage) ([]byte, error) {
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(cfgJSON, &doc); err != nil {
		return nil, err
	}
	raw, err := json.Marshal(coverage)
	if err != nil {
		return nil, err
	}
	doc["LeagueCoverage"] = raw
	return json.Marshal(doc)
}

// VersionResult represents the result of showing version information.
type VersionResult struct {
	RunResult
	Version string
	Commit  string
}

// ShowVersion shows version information.
func (r *Runner) ShowVersion(ctx context.Context) *VersionResult {
	result := &VersionResult{
		Version: "0.3.0",
		Commit:  "unknown",
	}

	_, _ = fmt.Fprintf(r.out, "huddlescope version %s\n", result.Version)
	_, _ = fmt.Fprintf(r.out, "Commit: %s\n", result.Commit)

	result.ExitCode = 0
	return result
}

// orNone renders an empty value as "none".
func orNone(v string) string {
	if v == "" {
		return "none"
	}
	return v
}

// evidenceScorer attaches the article evidence classifier (issue #340,
// conf/evidence.yaml) to the scorer. Without a ruleset every story's
// evidence is unknown: nothing is labelled a rumor without rules.
func (r *Runner) evidenceScorer(cfg config.Config, scorer *domain.Scorer) (*domain.Scorer, error) {
	return ExportScorer(cfg, scorer, func(format string, args ...any) {
		_, _ = fmt.Fprintf(r.err, format, args...)
	})
}

// ExportScorer builds the scoring engine of the export path: the evidence and
// content classifiers plus the ranking policy of conf/scoring.yaml (issues
// #340, #131, #28, #341). Publication re-projects a snapshot artifact with
// the producer's own engine (issue #457 / SNAP-08); warn receives the
// non-fatal warnings (a missing ruleset) so callers decide how to report.
func ExportScorer(cfg config.Config, scorer *domain.Scorer, warn func(string, ...any)) (*domain.Scorer, error) {
	evidence, err := cfg.EvidenceClassifier()
	if err != nil {
		return nil, fmt.Errorf("failed to build evidence classifier: %w", err)
	}
	if evidence == nil && warn != nil {
		warn("Warning: no evidence ruleset is loaded (%s); every story's evidence is unknown\n", cfg.EvidenceFile)
	}
	// Editorial content types (issue #131) come from the content_types
	// section of conf/scoring.yaml; without it every story is ordinary.
	content, err := cfg.ContentClassifier()
	if err != nil {
		return nil, fmt.Errorf("failed to build content type classifier: %w", err)
	}
	// One outlet's feeds are one origin (issue #341): story evidence and
	// ranking never count an outlet's own feeds as independent reports.
	// The ranking knobs come from conf/scoring.yaml (issue #28). A Config
	// built without Load has a zero policy; it keeps the scorer's defaults.
	if cfg.Scoring.Validate() == nil {
		scorer = scorer.WithPolicy(cfg.Scoring)
	}
	return scorer.WithEvidence(evidence).WithContent(content).WithOutlets(domain.NewOutletResolver(cfg.ToDomain())), nil
}
