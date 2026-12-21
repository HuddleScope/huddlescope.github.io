package application

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
)

// IngestionResult represents the result of an ingestion run.
type IngestionResult struct {
	EntriesFetched int
	StoriesCreated int
	StoriesUpdated int
	StoriesSkipped int
	Errors         []error
}

// ExportResult represents the result of an export run.
type ExportResult struct {
	StoriesExported int
	Errors          []error
}

// ScoringResult represents the result of a scoring run (HS-012).
type ScoringResult struct {
	TotalGroups int
	Breakdowns  []domain.ScoreBreakdown
	Errors      []error
}

// GroupingResult represents the result of a grouping operation.
type GroupingResult struct {
	GroupsCreated   int
	GroupsMerged    int
	ArticlesGrouped int
	ArticlesSolo    int
	Errors          []error
}

// NewGroupingResult creates a new GroupingResult.
func NewGroupingResult() GroupingResult {
	return GroupingResult{
		GroupsCreated:   0,
		GroupsMerged:    0,
		ArticlesGrouped: 0,
		ArticlesSolo:    0,
		Errors:          nil,
	}
}

// Publisher defines the interface for committing the homepage.
type Publisher interface {
	Publish(ctx context.Context, homepage domain.Homepage) error
}

// DefaultPublisher is a no-op publisher for offline/dev environments.
type DefaultPublisher struct{}

func (p *DefaultPublisher) Publish(ctx context.Context, homepage domain.Homepage) error {
	// No-op: in production, this would commit to Hugo or CMS
	return nil
}

// Homepage represents the curated list of stories for the homepage.
type Homepage struct {
	RankedStories []domain.Story
	Notes         []string
}

// Application holds the core business logic components.
type Application struct {
	repo     domain.Repository
	fetchers []domain.FeedFetcher
	// New for HS-006: registry-driven fetcher resolution
	registry   *domain.FeedRegistry
	fetcherMap map[string]domain.FeedFetcher // ID -> fetcher
	// New for HS-010: clustering engine
	clusteringEngine *domain.Clusterer
	// New for HS-011: team registry for entity extraction
	teamRegistry *domain.TeamRegistry
	// New for HS-012: scoring engine
	scorer *domain.Scorer
	// New for HS-013: pipeline orchestration
	publisher Publisher
	// New for HS-017: snapshot publisher
	snapshotPublisher domain.SnapshotPublisher
	// New for issue #25: correction-rule repository (optional; when nil, rules
	// are not loaded/applied and the engine stays independent of storage).
	ruleRepository  domain.CorrectionRuleRepository
	lookback        time.Duration
	publicationSkew time.Duration
	// Issue #427: routine clustering, ranking and publication only read the
	// stories published in this many days before the run's as-of. Zero means
	// the default (domain.DefaultContentRetentionDays). Full-history
	// maintenance operations do not use it.
	contentRetentionDays int
	// New for issue #262: maximum fraction of stories that may be quarantined
	// before the snapshot or the story pages are treated as failed (0: none).
	maxStoryFailureRatio float64
	// New for issue #264: dynamic people extraction applied at export time.
	personExtractor *domain.PersonExtractor
	// New for issue #265: dynamic topic tags and the tag cloud.
	topicExtractor *domain.TopicExtractor
	// headlineCaser cleans exported headlines (issue #148); nil still
	// decodes HTML entities and collapses whitespace.
	headlineCaser *domain.HeadlineCaser
	// Issue #581: how many enabled feeds an ingest cycle fetches at the same
	// time. New seeds it with the documented default; WithFetchConcurrency
	// replaces it and never stores a value below 1.
	fetchConcurrency int
	// lastFetchPhase holds the stats of the most recent network stage, so the
	// runner can report the achieved concurrency and its duration. Two
	// pipelines may share an Application (see the e2e concurrency test), so
	// fetchPhaseMu guards it.
	lastFetchPhase FetchPhaseStats
	fetchPhaseMu   sync.Mutex
	// Issue #27: cross-run per-source quality state and the policy resolver.
	// When sourceHealth is nil, no backoff is applied and no state is kept.
	sourceHealth    map[string]domain.SourceHealthState
	healthPolicyFor func(sourceID string) domain.SourceHealthPolicy
	// Issue #177: NFL relevance gate for mixed-sport sources (see
	// admitEntries). Nil fails closed for gated sources.
	relevance *domain.RelevanceClassifier
	// Issue #309: competition classifier; nil keeps the NFL relevance gate
	// as the only admission decision.
	competitions *domain.CompetitionClassifier
	// competitionRegistry builds the site sections of the snapshot (#313).
	competitionRegistry *domain.CompetitionRegistry
	// Issue #29: ranking history and its trend policy. When rankHistory is
	// nil, the snapshot carries no trends and nothing is recorded.
	rankHistory domain.RankHistoryStore
	trendPolicy domain.TrendPolicy
	// Issue #322: prepares local copies of images whose source permits
	// copying. Nil: such images are omitted (only remote embedding works).
	imagePreparer domain.ImagePreparer
	// builtGroups are the groups of the last buildSnapshot call: the JSON
	// artifact projects from them (issue #454) and the story page projection
	// result counts the pages they own (issue #456).
	builtGroups []domain.StoryGroup
	// lastBuiltStories are the stored stories the last buildSnapshot call
	// projected (issue #454 / SNAP-05): the JSON artifact is projected from
	// this exact in-memory state — never a second database read.
	lastBuiltStories []domain.Story
	// jsonSnapshotOut is the path the committed snapshot's JSON-only v1
	// artifact is written to (issue #454 / SNAP-05); empty disables it.
	jsonSnapshotOut string
	// storyReads counts the routine content-window story loads this
	// application performed (issue #428). It is the instrumentation behind
	// the "zero loads per ingest, one per export" contract.
	storyReads atomic.Int64
	// consumptionMu guards consumption: the aggregate application-side
	// statement instrumentation (parent issue #431) that backs the usage
	// ProxySource and the per-run latency exposure. Contention is
	// negligible: a handful of statements per run.
	consumptionMu sync.Mutex
	consumption   StatementStats
	// lastWorkingSet holds the stats of the last bounded working-set load
	// (issue #451): rows, queries, estimated bytes and wall time. These are
	// engine-side counters, never Turso billed reads.
	lastWorkingSet atomic.Pointer[domain.WorkingSetStats]
	// ingestMemory is the generation's in-memory ingest state (issue #452
	// SNAP-03): identity decisions run against it, never per-entry SQL.
	ingestMemory *domain.IngestMemory
	// ingestHolderID and ingestFencingToken are the lease identity the
	// generation commits under (issue #453 / SNAP-04): zero means no lease
	// enforcement (single-host dev).
	ingestHolderID     string
	ingestFencingToken int64
	// lastDataAsOfSource names where the anchor the published identity is
	// built on came from (issue #580 / SNAP-11): "committed state" when the
	// store anchors it, or the reason the anchor degraded to the export
	// clock. It is reported next to the anchor so the fallback is never
	// silent.
	lastDataAsOfSource string
}

// recordWorkingSet stores the instrumentation of one bounded load.
func (a *Application) recordWorkingSet(ws *domain.WorkingSet) {
	if ws == nil {
		return
	}
	stats := ws.Stats
	a.lastWorkingSet.Store(&stats)
}

// LastWorkingSetStats returns the instrumentation of the last bounded
// working-set load (issue #451), or nil when none ran yet.
func (a *Application) LastWorkingSetStats() *domain.WorkingSetStats {
	return a.lastWorkingSet.Load()
}

// StoryReads returns how many routine content-window story loads this
// application performed (issue #428). An ingestion-only run performs none
// and a normal export performs exactly one.
func (a *Application) StoryReads() int {
	return int(a.storyReads.Load())
}

// WithImagePreparer sets the preparer of copied images (issue #322).
func WithImagePreparer(p domain.ImagePreparer) Option {
	return func(a *Application) {
		a.imagePreparer = p
	}
}

// MediaReport returns the media work of this application's exports. Enabled
// is false when no preparer is configured.
func (a *Application) MediaReport() domain.MediaReport {
	if a.imagePreparer == nil {
		return domain.MediaReport{}
	}
	return a.imagePreparer.Report()
}

// Option configures the Application.
type Option func(*Application)

// WithRepository sets the storage repository.
func WithRepository(repo domain.Repository) Option {
	return func(a *Application) {
		a.repo = repo
	}
}

// WithFeedFetchers sets the feed fetchers (legacy; prefer WithRegistry).
func WithFeedFetchers(fetchers ...domain.FeedFetcher) Option {
	return func(a *Application) {
		a.fetchers = fetchers
	}
}

// WithJSONSnapshotOut enables the JSON-only v1 snapshot artifact (issue
// #454 / SNAP-05): after a successful snapshot commit, the committed state
// is projected into the presentation-independent contract and written as a
// deterministic .tar.gz at path. No artifact is produced for a failed
// commit, and the projection performs no second database read.
func WithJSONSnapshotOut(path string) Option {
	return func(a *Application) { a.jsonSnapshotOut = path }
}

// WithRegistry sets the feed registry (HS-006).
func WithRegistry(registry *domain.FeedRegistry) Option {
	return func(a *Application) {
		a.registry = registry
	}
}

// WithFetcherMap sets a map of sourceID -> FeedFetcher (HS-006).
func WithFetcherMap(fetcherMap map[string]domain.FeedFetcher) Option {
	return func(a *Application) {
		a.fetcherMap = fetcherMap
	}
}

// WithClusterer sets the clustering engine (HS-010).
func WithClusterer(engine *domain.Clusterer) Option {
	return func(a *Application) {
		a.clusteringEngine = engine
	}
}

// WithRuleRepository sets the correction-rule repository (issue #25). When not
// set, the application skips rule loading/application entirely, preserving
// engine independence (AC-4).
func WithRuleRepository(repo domain.CorrectionRuleRepository) Option {
	return func(a *Application) {
		a.ruleRepository = repo
	}
}

// WithScorer sets the scoring engine (HS-012).
func WithScorer(scorer *domain.Scorer) Option {
	return func(a *Application) {
		a.scorer = scorer
	}
}

// WithPublisher sets the homepage publisher (HS-013).
func WithPublisher(publisher Publisher) Option {
	return func(a *Application) {
		a.publisher = publisher
	}
}

// WithSnapshotPublisher sets the snapshot publisher (HS-017).
func WithSnapshotPublisher(publisher domain.SnapshotPublisher) Option {
	return func(a *Application) {
		a.snapshotPublisher = publisher
	}
}

// WithPersonExtractor enables dynamic people extraction (issue #264): at
// export time, published people are attached to each story before the
// snapshot is built. Nil disables it.
func WithPersonExtractor(e *domain.PersonExtractor) Option {
	return func(a *Application) {
		a.personExtractor = e
	}
}

// WithTopicExtractor enables dynamic topic tags and the tag cloud (issue
// #265) at export time. Nil disables them.
func WithTopicExtractor(e *domain.TopicExtractor) Option {
	return func(a *Application) {
		a.topicExtractor = e
	}
}

// WithHeadlineCaser sets the export-time headline cleaner (issue #148):
// entity decoding and title case for all-lowercase/all-uppercase headlines.
func WithHeadlineCaser(c *domain.HeadlineCaser) Option {
	return func(a *Application) {
		a.headlineCaser = c
	}
}

// WithMaxStoryFailureRatio sets the maximum fraction of stories that may be
// quarantined (issue #262). 0 means any per-story failure is fatal.
func WithMaxStoryFailureRatio(ratio float64) Option {
	return func(a *Application) {
		a.maxStoryFailureRatio = ratio
	}
}

// FetchPhase reports what the network stage of the most recent ingest cycle
// did: the bound it ran under, how many feeds it fetched, the largest number
// of fetches it held at once and how long the stage took (issue #581). It is
// the zero value before the first cycle.
func (a *Application) FetchPhase() FetchPhaseStats {
	a.fetchPhaseMu.Lock()
	defer a.fetchPhaseMu.Unlock()
	return a.lastFetchPhase
}

// recordFetchPhase stores the network stage's stats for FetchPhase.
func (a *Application) recordFetchPhase(phase FetchPhaseStats) {
	a.fetchPhaseMu.Lock()
	a.lastFetchPhase = phase
	a.fetchPhaseMu.Unlock()
}

// WithFetchConcurrency sets how many enabled feeds an ingest cycle fetches at
// the same time (issue #581). Values below 1 are clamped to 1, which
// reproduces the historical strictly sequential behaviour.
func WithFetchConcurrency(n int) Option {
	return func(a *Application) {
		if n < 1 {
			n = 1
		}
		a.fetchConcurrency = n
	}
}

// WithSourceHealth enables feed quality tracking (issue #27): states is the
// persisted per-source state loaded before the run (nil map = none yet) and
// policyFor resolves each source's thresholds (nil = built-in defaults).
// Sources whose state is backing off, or whose poll_interval has not elapsed
// since their last attempt, are skipped, and the states are updated
// with the run's outcomes (read them back with SourceHealth).
func WithSourceHealth(states map[string]domain.SourceHealthState, policyFor func(string) domain.SourceHealthPolicy) Option {
	return func(a *Application) {
		a.sourceHealth = make(map[string]domain.SourceHealthState, len(states))
		for k, v := range states {
			a.sourceHealth[k] = v
		}
		a.healthPolicyFor = policyFor
	}
}

// SourceHealth returns the current per-source quality states (a copy), or
// nil when feed quality tracking is not enabled.
func (a *Application) SourceHealth() map[string]domain.SourceHealthState {
	if a.sourceHealth == nil {
		return nil
	}
	out := make(map[string]domain.SourceHealthState, len(a.sourceHealth))
	for k, v := range a.sourceHealth {
		out[k] = v
	}
	return out
}

// HealthPolicy returns the quality thresholds that apply to a source.
func (a *Application) HealthPolicy(sourceID string) domain.SourceHealthPolicy {
	if a.healthPolicyFor == nil {
		return domain.DefaultSourceHealthPolicy()
	}
	return a.healthPolicyFor(sourceID)
}

// ExceedsStoryFailureRatio reports whether failed out of total exceeds the
// configured per-story failure tolerance (issue #262).
func (a *Application) ExceedsStoryFailureRatio(failed, total int) bool {
	if failed == 0 {
		return false
	}
	if total <= 0 {
		return true
	}
	return float64(failed)/float64(total) > a.maxStoryFailureRatio
}

// WithRankHistory enables the ranking history and trend indicators (issue
// #29): each published snapshot is recorded in store, and the stories get a
// trend against the earlier recorded rankings. An invalid policy falls back
// to domain.DefaultTrendPolicy. A nil store disables both.
func WithRankHistory(store domain.RankHistoryStore, policy domain.TrendPolicy) Option {
	return func(a *Application) {
		if policy.Validate() != nil {
			policy = domain.DefaultTrendPolicy()
		}
		a.rankHistory, a.trendPolicy = store, policy
	}
}

// WithLookback sets the lookback window for incremental processing (HS-013).
func WithLookback(window time.Duration) Option {
	return func(a *Application) {
		a.lookback = window
	}
}

// WithPublicationSkew sets the clock skew tolerance of the publication
// timestamp policy (issue #446): an entry more than the skew ahead of the
// run clock is withheld, never stored. A non-positive value keeps the
// default domain.PublicationSkew.
func WithPublicationSkew(skew time.Duration) Option {
	return func(a *Application) {
		a.publicationSkew = skew
	}
}

// WithIngestIdentity records the distributed-lease identity the generation
// commits under (issue #453 / SNAP-04). The commit transaction verifies it
// against the lease row: a deposed or expired holder can never advance the
// committed generation. A zero token disables enforcement (no lease).
func WithIngestIdentity(holderID string, fencingToken int64) Option {
	return func(a *Application) {
		a.ingestHolderID = holderID
		a.ingestFencingToken = fencingToken
	}
}

// WithContentRetention sets the routine content window in days (issue #427).
// Clustering, ranking and publication only read the stories published in the
// window ending at each run's as-of; a non-positive value keeps
// domain.DefaultContentRetentionDays.
func WithContentRetention(days int) Option {
	return func(a *Application) {
		a.contentRetentionDays = days
	}
}

// contentWindow returns the routine editorial window ending at asOf.
func (a *Application) contentWindow(asOf time.Time) domain.ContentWindow {
	return domain.NewContentWindow(asOf, a.contentRetentionDays)
}

// extractTeams attributes teams to an admitted story (issue #336). It runs
// only after the NFL admission gate, so the story has NFL context: nicknames
// and supported abbreviations count, background mentions ("a former Falcons
// coach") never do, and a team never overrides a rejected or ambiguous
// admission decision because withheld entries never reach this point. Feed
// team hints are kept only when they name a configured team.
//
// gateLeague is the league of the admission gate that admitted the story
// ("nfl", or "" when unknown). It is the story's league when the story has
// no competition membership (no competition classifier, no source hints), so
// a nickname another competition shares ("Bengals": Cincinnati and Idaho
// State, issue #316) still resolves to the gate's team, as `relevance trace`
// and `relevance reclassify` do (issue #315).
func extractTeams(story domain.Story, registry *domain.TeamRegistry, gateLeague string) domain.Story {
	if registry == nil {
		return story
	}

	leagues := storyLeagues(story)
	if leagues == nil && gateLeague != "" {
		leagues = []string{gateLeague}
	}
	// Teams come only from the registry loaded from conf/teams.yaml (#263).
	attributed := registry.Attribute(domain.TeamAttributionInput{
		Title:      story.Display(),
		Summary:    story.Summary,
		NFLContext: true,
		Leagues:    leagues,
	})
	story.Teams = domain.MergeTeamSlugs(registry.Known(story.Teams), attributed.Teams)
	// The attribution is complete for this text: storage replaces the
	// stored teams with it instead of unioning stale ones (issue #343).
	story.TeamsAttributed = true
	return story
}

// storyLeagues returns the competitions a story belongs to (its membership
// hints and classification, issue #307), which resolve team aliases shared
// across leagues (issue #308). It is nil when the story has no membership.
func storyLeagues(story domain.Story) []string {
	if story.Competitions == nil {
		return nil
	}
	m := story.Competitions
	var leagues []string
	seen := map[string]bool{}
	for _, list := range [][]string{m.Competitions(), m.Hints, m.Classified} {
		for _, l := range list {
			if l != "" && !seen[l] {
				seen[l] = true
				leagues = append(leagues, l)
			}
		}
	}
	return leagues
}

// WithCompetitionRegistry sets the competition registry (conf/leagues.yaml)
// the snapshot builds its site sections from (issue #313). Without it the
// snapshot has no competitions index (single-league legacy mode).
func WithCompetitionRegistry(registry *domain.CompetitionRegistry) Option {
	return func(a *Application) {
		a.competitionRegistry = registry
	}
}

// WithTeamRegistry sets the team registry for entity extraction (HS-011).
func WithTeamRegistry(registry *domain.TeamRegistry) Option {
	return func(a *Application) {
		a.teamRegistry = registry
	}
}

// New creates a new Application instance.
func New(opts ...Option) *Application {
	app := &Application{
		fetcherMap: make(map[string]domain.FeedFetcher),
		// Issue #581: an Application built without WithFetchConcurrency still
		// fetches a few feeds at a time. This mirrors
		// config.defaultFetchConcurrency; the application package does not
		// import config, so the number is repeated here on purpose.
		fetchConcurrency: defaultFetchConcurrency,
	}
	for _, opt := range opts {
		opt(app)
	}
	return app
}

// RunIngest fetches feeds and stores stories.
// For HS-006: registry-driven ingestion with per-source failure isolation.
func (a *Application) RunIngest(ctx context.Context) domain.IngestionResult {
	result := domain.IngestionResult{}

	if a.repo == nil {
		return domain.IngestionResult{
			StoriesSkipped: 0,
			Errors:         nil,
		}
	}

	if a.registry != nil {
		return a.runIngestWithRegistry(ctx, result)
	}

	if len(a.fetchers) == 0 {
		return domain.IngestionResult{
			StoriesSkipped: 0,
			Errors:         nil,
		}
	}

	// Issue #452: one working-set-derived in-memory state per generation;
	// the per-entry identity decisions run against it, not per-entry SQL.
	now := func() time.Time { return time.Now().UTC() }
	if _, err := a.beginIngestMemory(ctx, now); err != nil {
		// A failed load is reported and the legacy path runs: it never
		// becomes an empty state that erases prior coverage.
		result.Errors = append(result.Errors, err)
	}

	// Issue #453: with a batch committer and the in-memory state, the
	// generation's changed stories persist in ONE atomic commit.
	batch, useBatch := a.ingestBatch()

	for _, fetcher := range a.fetchers {
		entries, err := fetcher.Fetch(ctx, "default")
		if err != nil {
			result.Errors = append(result.Errors, err)
			continue
		}
		result.EntriesFetched += len(entries)

		for _, entry := range entries {
			// Issue #177: the NFL relevance gate runs before storage.
			admitted, _, gerr := a.admitEntries(entry.Source, []domain.FeedEntry{entry})
			if gerr != nil {
				result.Errors = append(result.Errors, fmt.Errorf("source %s: %w", entry.Source, gerr))
			}
			if len(admitted) == 0 {
				continue
			}
			story := domain.Story{}.Canonicalize(admitted[0])

			// If a custom team registry is configured, re-extract teams
			// Extract teams if custom registry is configured
			story = extractTeams(story, a.teamRegistry, a.gateLeague())

			// Issue #452: the in-memory identity decision. Quarantined and
			// unchanged stories never reach storage this generation.
			if _, write, derr := a.ingestDecision(story); derr != nil {
				result.Errors = append(result.Errors, derr)
				continue
			} else if !write {
				result.StoriesSkipped += 1
				continue
			}

			// Issue #453: with a batch committer the generation's changed
			// stories persist in ONE atomic commit (fenced, revision-checked,
			// generation record + outbox marker in the same transaction);
			// without one, the per-entry durable path runs.
			if batch != nil {
				*batch = append(*batch, story)
				continue
			}

			status, err := a.repo.Upsert(story)
			if err != nil {
				result.Errors = append(result.Errors, err)
				continue
			}

			switch status {
			case domain.UpsertCreated:
				result.StoriesCreated += 1
			case domain.UpsertUpdated:
				result.StoriesUpdated += 1
			case domain.UpsertUnchanged:
				result.StoriesSkipped += 1
			}
		}
	}

	if useBatch {
		a.commitIngestBatch(ctx, *batch, &result)
	}

	return result
}

// runIngestWithRegistry implements HS-006 registry-driven ingestion.
func (a *Application) runIngestWithRegistry(ctx context.Context, result domain.IngestionResult) domain.IngestionResult {
	enabledSources := a.registry.Enabled()

	// Issue #452: one working-set-derived in-memory state per generation.
	now := func() time.Time { return time.Now().UTC() }
	if _, err := a.beginIngestMemory(ctx, now); err != nil {
		result.Errors = append(result.Errors, err)
	}

	// Issue #453: with a batch committer and the in-memory state, the
	// generation's changed stories persist in ONE atomic commit.
	batch, useBatch := a.ingestBatch()

	if len(enabledSources) == 0 {
		return domain.IngestionResult{
			EntriesFetched: 0,
			StoriesCreated: 0,
			StoriesUpdated: 0,
			StoriesSkipped: 0,
			Errors:         nil,
		}
	}

	// Issue #581: fetch every enabled source's feed through the bounded pool
	// first, then replay the outcomes in source order. Only the network stage
	// is parallel: the per-source work below is unchanged and stays sequential,
	// and even the resolve failures are reported during the replay so the error
	// list keeps the order the sequential path produced.
	type ingestPlan struct {
		src        domain.FeedSource
		jobIdx     int
		resolveErr error
	}
	plan := make([]ingestPlan, 0, len(enabledSources))
	jobs := make([]feedFetchJob, 0, len(enabledSources))
	for _, src := range enabledSources {
		fetcher, err := a.resolveFetcher(src.ID)
		if err != nil {
			plan = append(plan, ingestPlan{src: src, jobIdx: -1, resolveErr: err})
			continue
		}
		plan = append(plan, ingestPlan{src: src, jobIdx: len(jobs)})
		jobs = append(jobs, feedFetchJob{sourceID: src.ID, fetcher: fetcher})
	}
	outcomes, phase := fetchFeeds(ctx, jobs, a.fetchConcurrency)
	a.recordFetchPhase(phase)

	for _, item := range plan {
		src := item.src
		if item.resolveErr != nil {
			a.registry.RecordStatus(src.ID, false, item.resolveErr)
			result.Errors = append(result.Errors, fmt.Errorf("failed to resolve fetcher for %s: %w", src.ID, item.resolveErr))
			continue
		}
		outcome := outcomes[item.jobIdx]
		entries, err := outcome.entries, outcome.err
		a.registry.RecordStatus(src.ID, err == nil, err)

		if err != nil {
			result.Errors = append(result.Errors, fmt.Errorf("source %s: %w", src.ID, err))
			continue
		}

		result.EntriesFetched += len(entries)

		// Issue #177: the NFL relevance gate runs before storage.
		entries, _, err = a.admitEntries(src.ID, entries)
		if err != nil {
			result.Errors = append(result.Errors, fmt.Errorf("source %s: %w", src.ID, err))
		}

		for _, entry := range entries {
			story := withSourceImagePolicy(domain.Story{}.Canonicalize(entry), src)
			// Issue #307: the source's configured leagues are persisted as
			// the entry's membership hints (one league -> its primary).
			// Issue #309: the competition classifier's membership wins.
			if story.Competitions == nil {
				story.Competitions = domain.SourceHintMembership(src.Leagues)
			}

			// If a custom team registry is configured, re-extract teams
			story = extractTeams(story, a.teamRegistry, a.gateLeague())

			// Issue #452: the in-memory identity decision. Quarantined and
			// unchanged stories never reach storage this generation.
			if _, write, derr := a.ingestDecision(story); derr != nil {
				result.Errors = append(result.Errors, derr)
				continue
			} else if !write {
				result.StoriesSkipped += 1
				continue
			}

			// Issue #453: with a batch committer the generation's changed
			// stories persist in ONE atomic commit (fenced, revision-checked,
			// generation record + outbox marker in the same transaction);
			// without one, the per-entry durable path runs.
			if batch != nil {
				*batch = append(*batch, story)
				continue
			}

			status, err := a.repo.Upsert(story)
			if err != nil {
				result.Errors = append(result.Errors, err)
				continue
			}

			switch status {
			case domain.UpsertCreated:
				result.StoriesCreated += 1
			case domain.UpsertUpdated:
				result.StoriesUpdated += 1
			case domain.UpsertUnchanged:
				result.StoriesSkipped += 1
			}
		}
	}

	if useBatch {
		a.commitIngestBatch(ctx, *batch, &result)
	}

	return result
}

// RunGrouping performs cross-source story grouping (HS-010) over the routine
// content window ending now.
func (a *Application) RunGrouping(ctx context.Context) domain.GroupingResult {
	return a.runGrouping(ctx, time.Now().UTC())
}

// runGrouping performs cross-source story grouping over the routine content
// window ending at asOf (issue #427).
func (a *Application) runGrouping(ctx context.Context, asOf time.Time) domain.GroupingResult {
	result := domain.NewGroupingResult()

	if a.clusteringEngine == nil {
		result.Errors = append(result.Errors, fmt.Errorf("clustering engine not configured"))
		return result
	}

	if a.repo == nil {
		result.Errors = append(result.Errors, fmt.Errorf("repository not configured"))
		return result
	}

	stories, _, err := a.publishableStories(ctx, asOf)
	if err != nil {
		result.Errors = append(result.Errors, fmt.Errorf("failed to list stories: %w", err))
		return result
	}

	articles := a.storiesToArticles(stories)

	groups := a.clusteringEngine.Cluster(articles)

	// Apply stored correction rules (issue #25, AC-3b) when a rule repository
	// is injected. Rules are deterministic and idempotent; re-partitioning
	// recomputes group IDs.
	groups, err = a.applyCorrections(groups)
	if err != nil {
		result.Errors = append(result.Errors, fmt.Errorf("failed to apply correction rules: %w", err))
		return result
	}

	// Persist Article objects to the articles table before clustering
	// This ensures articles are stored before stories reference them
	for _, article := range articles {
		err := a.repo.UpsertArticle(article)
		if err != nil {
			result.Errors = append(result.Errors, fmt.Errorf("failed to upsert article %s: %w", article.ID, err))
		}
	}

	// Persist grouped story results back to database
	newStories := make([]domain.Story, 0, len(groups))
	for _, g := range groups {
		newStory := domain.NewStoryFromGroup(g)
		newStories = append(newStories, newStory)
	}

	// Upsert all grouped stories
	for _, story := range newStories {
		if _, err := a.repo.Upsert(story); err != nil {
			result.Errors = append(result.Errors, fmt.Errorf("failed to upsert story %s: %w", story.ID, err))
		}
	}

	groupCount := 0
	for _, g := range groups {
		if g.Size() == 1 {
			result.ArticlesSolo += 1
		} else {
			result.ArticlesGrouped += g.Size()
		}
		groupCount++
	}
	result.GroupsCreated = groupCount

	return result
}

// applyCorrections loads stored correction rules (when a rule repository is
// injected) and applies them to the clustered partition. It returns the
// corrected groups. When no rule repository is configured it returns the input
// unchanged (engine independence, AC-4). On error the input groups are left
// unmodified and the error is returned.
//
// Issue #26 (D4): the pass now applies both re-partitioning corrections
// (split/merge) and lifecycle transitions (archive/close/reactivate/alias).
// Lifecycle runs after corrections so merge-induced representative changes are
// settled before slug references resolve. Rules of all kinds may coexist in
// the repository; each pass only acts on its own kinds.
func (a *Application) applyCorrections(groups []domain.StoryGroup) ([]domain.StoryGroup, error) {
	if a.ruleRepository == nil {
		return groups, nil
	}
	rules, err := a.ruleRepository.ListRules()
	if err != nil {
		return nil, fmt.Errorf("list correction rules: %w", err)
	}
	if len(rules) == 0 {
		return groups, nil
	}
	// Pass 1: re-partitioning (split/merge). Skips lifecycle kinds.
	corrected, err := domain.ApplyCorrections(groups, rules)
	if err != nil {
		return groups, err
	}
	// Pass 2: lifecycle (archive/close/reactivate/alias). Skips split/merge.
	lifecycle, err := domain.ApplyLifecycle(corrected, rules)
	if err != nil {
		return corrected, err
	}
	return lifecycle, nil
}

// resolveFetcher returns a FeedFetcher for the given source ID.
func (a *Application) resolveFetcher(sourceID string) (domain.FeedFetcher, error) {
	if fetcher, ok := a.fetcherMap[sourceID]; ok {
		return fetcher, nil
	}
	return nil, fmt.Errorf("no fetcher configured for source %s", sourceID)
}

// RunExport exports stories to the configured backend, counted over the
// routine content window ending now.
func (a *Application) RunExport(ctx context.Context) ExportResult {
	return a.RunExportAt(ctx, time.Now().UTC())
}

// RunExportAt exports stories counted over the routine content window ending
// at asOf (issue #427). It is the explicit-clock form used by callers that
// already resolved the run's as-of (e.g. the export command's effective clock).
func (a *Application) RunExportAt(ctx context.Context, asOf time.Time) ExportResult {
	result := ExportResult{}

	if a.repo == nil {
		return ExportResult{
			StoriesExported: 0,
			Errors:          nil,
		}
	}

	stories, _, err := a.publishableStories(ctx, asOf)
	if err != nil {
		result.Errors = append(result.Errors, err)
		return result
	}

	result.StoriesExported = len(stories)

	return result
}

// RunScoring performs scoring and ranking of stories (HS-012).
func (a *Application) RunScoring(ctx context.Context, now time.Time) ScoringResult {
	result := ScoringResult{}

	if a.scorer == nil {
		result.Errors = append(result.Errors, fmt.Errorf("scorer not configured"))
		return result
	}

	if a.repo == nil {
		result.Errors = append(result.Errors, fmt.Errorf("repository not configured"))
		return result
	}

	if a.clusteringEngine == nil {
		result.Errors = append(result.Errors, fmt.Errorf("clustering engine not configured; RunGrouping must be called first"))
		return result
	}

	// Re-run grouping to ensure we have fresh story groups
	groupingResult := a.runGrouping(ctx, now)
	if len(groupingResult.Errors) > 0 {
		result.Errors = append(result.Errors, groupingResult.Errors...)
	}

	stories, _, err := a.publishableStories(ctx, now)
	if err != nil {
		result.Errors = append(result.Errors, fmt.Errorf("failed to list stories: %w", err))
		return result
	}

	// Rebuild story groups and score them
	articles := a.storiesToArticles(stories)

	groups := a.clusteringEngine.Cluster(articles)

	// Score and rank groups
	for _, g := range groups {
		breakdown := a.scorer.WithTime(now).Score(g)
		result.Breakdowns = append(result.Breakdowns, breakdown)
	}

	result.TotalGroups = len(result.Breakdowns)

	return result
}

// RunIngestOnly executes the ingestion-only pipeline (issue #428): fetch
// feeds (with the lookback filter and the admission gate), persist the new
// and changed entries, and update the per-source health. It never reads the
// stored story catalogue, clusters or ranks: the homepage, the story pages
// and every projection are built by the export, from one coherent read of
// the content window. Committed reports that the ingest outcome was stored,
// i.e. that the run did not fail.
func (a *Application) RunIngestOnly(ctx context.Context, now time.Time) domain.RunRecord {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()

	// The run record lives on the injected clock (issue #584): stamp the end
	// instant as the injected start plus the real elapsed wall time, so a faked
	// clock produces a coherent finished_at while the recorded duration stays
	// honest.
	started := time.Now()
	result := a.ingestPhase(ctx, now)
	result.Committed = result.Status != domain.RunStatusFailed

	endedAt := now.UTC().Add(time.Since(started))
	result.EndedAt = &endedAt

	return result
}

// ingestPhase runs the fetch/admit/upsert phase shared by RunIngestOnly and
// the legacy combined RunPipeline, and applies the run to the source health.
func (a *Application) ingestPhase(ctx context.Context, now time.Time) domain.RunRecord {
	result := domain.RunRecord{
		RunID:     domain.NewRunID(),
		StartedAt: now.UTC(),
	}
	result = a.runIngestPipeline(ctx, result)
	result.IngestedAt = result.EndedAt // Ingestion phase completed when first endedAt is set
	if a.sourceHealth != nil {
		a.sourceHealth = domain.ApplyRunToSourceHealth(a.sourceHealth, result, a.HealthPolicy)
	}
	return result
}

// RunPipeline executes the legacy combined pipeline:
// 1. Fetch feeds (with lookback filter)
// 2. Upsert articles
// 3. Group stories
// 4. Score and rank
// 5. Commit homepage (if not Failed)
//
// The `ingest run` command uses RunIngestOnly instead (issue #428): this
// combined form reads the whole content window and is kept for library
// callers that rank in the same process.
func (a *Application) RunPipeline(ctx context.Context, now time.Time) domain.RunRecord {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()

	started := time.Now() // real elapsed wall time for the end stamp (issue #584)

	// Phase 1: Ingest
	result := a.ingestPhase(ctx, now)

	// Phase 2: Group and Score
	if result.Status != domain.RunStatusFailed {
		result = a.runGroupAndScorePipeline(ctx, result, now)
	}

	// Phase 3: Commit homepage
	if result.Homepage != nil && result.Status != domain.RunStatusFailed {
		if a.publisher != nil {
			if err := a.publisher.Publish(ctx, *result.Homepage); err != nil {
				result.AddError(fmt.Errorf("homepage publish failed: %w", err))
				result.Committed = false
				result.Status = domain.RunStatusFailed
			} else {
				result.Committed = true
			}
		} else {
			// No publisher: treat as committed (offline/dev)
			result.Committed = true
		}
	}

	endedAt := now.UTC().Add(time.Since(started)) // injected clock + real elapsed (issue #584)
	result.EndedAt = &endedAt

	return result
}

// runIngestPipeline executes the ingestion phase with per-source isolation.
func (a *Application) runIngestPipeline(ctx context.Context, record domain.RunRecord) domain.RunRecord {
	if a.repo == nil {
		record.AddError(fmt.Errorf("repository not configured"))
		record.Status = domain.RunStatusFailed
		return record
	}

	if a.registry == nil {
		// Fallback: try legacy fetchers
		if len(a.fetchers) == 0 {
			record.AddError(fmt.Errorf("no registry or fetchers configured"))
			record.Status = domain.RunStatusFailed
			return record
		}
		// Legacy single fetcher path (not recommended for production)
		entries, err := a.fetchers[0].Fetch(ctx, "default")
		if err != nil {
			record.AddError(fmt.Errorf("fetcher failed: %w", err))
			record.Status = domain.RunStatusFailed
			return record
		}
		record.EntriesFetched = len(entries)
		record.StoriesCreated = len(entries)
		return record
	}

	enabledSources := a.registry.Enabled()
	if len(enabledSources) == 0 {
		record.AddError(fmt.Errorf("no enabled sources"))
		record.Status = domain.RunStatusFailed
		return record
	}

	// Issue #581: the cycle runs in three phases. Phase 1 makes the cheap
	// per-source decisions in source order but records nothing; phase 2 runs
	// the network fetches through the bounded pool; phase 3 replays the
	// outcomes in source order, so the source statuses, the counters and the
	// error list come out in exactly the order the sequential path produced.
	tasks := make([]ingestTask, 0, len(enabledSources))
	for _, src := range enabledSources {
		task := ingestTask{src: src}
		// Issue #27: a source that keeps failing is skipped until its backoff
		// expires. No alternative route is tried: blockers are respected.
		if st, ok := a.sourceHealth[src.ID]; ok && st.InBackoff(record.StartedAt) {
			until := *st.BackoffUntil
			task.skipStatus = &domain.SourceRunStatus{SourceID: src.ID, BackoffUntil: &until}
			tasks = append(tasks, task)
			continue
		}
		// Issue #175: a source with a poll_interval is fetched at most once
		// per interval. Not being due is neither a failure nor an attempt.
		if st, ok := a.sourceHealth[src.ID]; ok {
			if due, next := src.DueForPoll(st.LastAttemptAt, record.StartedAt); !due {
				task.skipStatus = &domain.SourceRunStatus{SourceID: src.ID, NextPollAt: &next}
				tasks = append(tasks, task)
				continue
			}
		}
		fetcher, err := a.resolveFetcher(src.ID)
		if err != nil {
			task.resolveErr = err
			tasks = append(tasks, task)
			continue
		}
		task.job = feedFetchJob{sourceID: src.ID, fetcher: fetcher}
		tasks = append(tasks, task)
	}

	jobs := make([]feedFetchJob, 0, len(tasks))
	jobOf := make([]int, len(tasks))
	for i := range tasks {
		jobOf[i] = -1
		if tasks[i].skipStatus != nil || tasks[i].resolveErr != nil {
			continue
		}
		jobOf[i] = len(jobs)
		jobs = append(jobs, tasks[i].job)
	}
	outcomes, phase := fetchFeeds(ctx, jobs, a.fetchConcurrency)
	a.recordFetchPhase(phase)

	for i := range tasks {
		task := tasks[i]
		src := task.src
		if task.skipStatus != nil {
			record.AddSourceStatus(*task.skipStatus)
			continue
		}
		checkedAt := record.StartedAt
		if task.resolveErr != nil {
			status := domain.SourceRunStatus{
				SourceID:   src.ID,
				Errors:     []error{fmt.Errorf("failed to resolve fetcher: %w", task.resolveErr)},
				HTTPStatus: 0,
				CheckedAt:  &checkedAt,
			}
			record.AddSourceStatus(status)
			continue
		}

		outcome := outcomes[jobOf[i]]
		entries, err := outcome.entries, outcome.err
		// Issue #329: another source on the same host answered with a
		// Retry-After in this run; no request was sent, so this is a skip
		// (like a backoff), never a failure of this source.
		if ae, ok := domain.AsFeedAccessError(err); ok && ae.Reason == domain.ReasonCooldown && !ae.RetryAt.IsZero() {
			until := ae.RetryAt.UTC()
			record.AddSourceStatus(domain.SourceRunStatus{SourceID: src.ID, BackoffUntil: &until})
			continue
		}
		if err != nil {
			// The HTTP status was snapshotted with this source's own fetch.
			status := domain.SourceRunStatus{
				SourceID:   src.ID,
				Errors:     []error{fmt.Errorf("source %s: %w", src.ID, err)},
				HTTPStatus: outcome.httpStatus,
				CheckedAt:  &checkedAt,
			}
			record.AddSourceStatus(status)
			record.AddError(fmt.Errorf("source %s: %w", src.ID, err))
			record.Status = domain.RunStatusPartial
			continue
		}

		// Entries count before the lookback filter, and the diagnostics this
		// source's own fetch reported (issue #581: read in the worker).
		entriesTotal := len(entries)
		httpStatus := outcome.httpStatus
		diag := outcome.diag

		// Apply the shared publication timestamp policy (issue #446):
		// first the future-date gate — an entry substantially ahead of the
		// run clock is withheld, never stored and never ranked, and is
		// counted per source for diagnostics (one malformed or future
		// timestamp never blocks the other entries of the source, and the
		// gate applies with the lookback disabled too); then the lookback.
		var filtered []domain.FeedEntry
		var futureDated int
		for _, entry := range entries {
			if domain.IsFutureDated(entry.PublishedAt, record.StartedAt, a.publicationSkew) {
				futureDated++
				continue
			}
			if domain.EntryWithinLookback(entry.PublishedAt, record.StartedAt, a.lookback) {
				filtered = append(filtered, entry)
			}
		}
		entries = filtered

		// Issues #177/#334: every entry passes the admission gate before
		// canonicalization, team assignment and storage, under the source's
		// admission policy; withheld entries are only counted.
		considered := len(entries)
		admitted, relevance, gateErr := a.admitEntries(src.ID, entries)
		if gateErr != nil {
			gateErr = fmt.Errorf("source %s: %w", src.ID, gateErr)
			record.AddError(gateErr)
			record.Status = domain.RunStatusPartial
		}

		// Upsert entries
		storiesCreated, storiesUpdated, storiesSkipped := 0, 0, 0
		for _, entry := range admitted {
			story := withSourceImagePolicy(domain.Story{}.Canonicalize(entry), src)

			// Re-extract teams if custom registry configured
			story = extractTeams(story, a.teamRegistry, a.gateLeague())

			status, err := a.repo.Upsert(story)
			if err != nil {
				record.AddError(fmt.Errorf("upsert failed for %s: %w", story.ID, err))
				continue
			}

			switch status {
			case domain.UpsertCreated:
				storiesCreated++
			case domain.UpsertUpdated:
				storiesUpdated++
			case domain.UpsertUnchanged:
				storiesSkipped++
			}
		}

		lastPublishedAt := record.StartedAt
		if len(admitted) > 0 {
			for _, e := range admitted {
				if !e.PublishedAt.IsZero() && e.PublishedAt.After(lastPublishedAt) {
					lastPublishedAt = e.PublishedAt
				}
			}
		}

		status := domain.SourceRunStatus{
			SourceID:       src.ID,
			EntriesFetched: considered,
			StoriesCreated: storiesCreated,
			StoriesUpdated: storiesUpdated,
			StoriesSkipped: storiesSkipped,
			FetchedAt:      &lastPublishedAt,
			EntriesTotal:   entriesTotal,
			HTTPStatus:     httpStatus,
			CheckedAt:      &checkedAt,
			SucceededAt:    &checkedAt,
			NotModified:    diag.NotModified,
			Malformed:      diag.Malformed,
			FutureDated:    futureDated,
			Relevance:      relevance,
			LogoChecked:    diag.LogoChecked,
			Logo:           diag.Logo,
		}
		// Issue #334: a withheld entry (including every entry when the
		// ruleset is missing) is not a transport failure. The fetch
		// succeeded, so the source's health is kept; the gate counters
		// explain the withholding and the run-level error above makes the
		// missing ruleset visible without backing the source off.
		record.AddSourceStatus(status)
		record.LastPublishedAt = &lastPublishedAt
	}

	return record
}

// runGroupAndScorePipeline executes the grouping and scoring phase.
func (a *Application) runGroupAndScorePipeline(ctx context.Context, record domain.RunRecord, now time.Time) domain.RunRecord {
	if a.clusteringEngine == nil {
		record.AddError(fmt.Errorf("clustering engine not configured"))
		record.Status = domain.RunStatusFailed
		return record
	}

	if a.scorer == nil {
		record.AddError(fmt.Errorf("scorer not configured"))
		record.Status = domain.RunStatusFailed
		return record
	}

	// List stories from DB
	stories, _, err := a.publishableStories(ctx, now)
	if err != nil {
		record.AddError(fmt.Errorf("failed to list stories: %w", err))
		record.Status = domain.RunStatusFailed
		return record
	}

	// Convert to Articles
	articles := a.storiesToArticles(stories)

	// Cluster
	groups := a.clusteringEngine.Cluster(articles)
	// Apply stored correction rules (issue #25, AC-3b) when a rule repository
	// is injected; failures are recorded but do not halt the pipeline.
	if corrected, err := a.applyCorrections(groups); err != nil {
		record.AddError(fmt.Errorf("failed to apply correction rules: %w", err))
	} else {
		groups = corrected
	}
	record.GroupsCreated = len(groups)

	// Count grouped vs solo
	articlesGrouped := 0
	articlesSolo := 0
	for _, g := range groups {
		if g.Size() == 1 {
			articlesSolo++
		} else {
			articlesGrouped += g.Size()
		}
	}
	record.ArticlesGrouped = articlesGrouped
	record.ArticlesSolo = articlesSolo

	// Score and rank
	for _, g := range groups {
		breakdown := a.scorer.WithTime(now).Score(g)
		if record.Homepage == nil {
			record.Homepage = &domain.Homepage{}
		}
		record.Homepage.RankedStories = append(record.Homepage.RankedStories, domain.NewStoryFromGroup(g))
		record.Homepage.Notes = append(record.Homepage.Notes, breakdown.Notes...)
	}

	return record
}

// RebuildRanking recomputes groups and scores without refetching.
func (a *Application) RebuildRanking(ctx context.Context, now time.Time) domain.RunRecord {
	result := domain.RunRecord{
		RunID:     domain.NewRunID(),
		StartedAt: now.UTC(),
	}

	started := time.Now() // real elapsed wall time for the end stamp (issue #584)

	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()

	if a.repo == nil {
		result.AddError(fmt.Errorf("repository not configured"))
		result.Status = domain.RunStatusFailed
		return result
	}

	if a.clusteringEngine == nil {
		result.AddError(fmt.Errorf("clustering engine not configured"))
		result.Status = domain.RunStatusFailed
		return result
	}

	if a.scorer == nil {
		result.AddError(fmt.Errorf("scorer not configured"))
		result.Status = domain.RunStatusFailed
		return result
	}

	// List stories
	stories, _, err := a.publishableStories(ctx, now)
	if err != nil {
		result.AddError(fmt.Errorf("failed to list stories: %w", err))
		result.Status = domain.RunStatusFailed
		return result
	}

	// Convert to Articles
	articles := a.storiesToArticles(stories)

	// Re-cluster and score
	groups := a.clusteringEngine.Cluster(articles)
	// Apply stored correction rules (issue #25, AC-3b) when a rule repository
	// is injected. A failure here is non-fatal for ranking: we log the error
	// but continue scoring the uncorrected partition.
	if corrected, err := a.applyCorrections(groups); err != nil {
		result.AddError(fmt.Errorf("failed to apply correction rules: %w", err))
	} else {
		groups = corrected
	}
	result.GroupsCreated = len(groups)

	articlesGrouped := 0
	articlesSolo := 0
	for _, g := range groups {
		if g.Size() == 1 {
			articlesSolo++
		} else {
			articlesGrouped += g.Size()
		}
	}
	result.ArticlesGrouped = articlesGrouped
	result.ArticlesSolo = articlesSolo

	for _, g := range groups {
		breakdown := a.scorer.WithTime(now).Score(g)
		if result.Homepage == nil {
			result.Homepage = &domain.Homepage{}
		}
		result.Homepage.RankedStories = append(result.Homepage.RankedStories, domain.NewStoryFromGroup(g))
		result.Homepage.Notes = append(result.Homepage.Notes, breakdown.Notes...)
	}

	// Commit homepage (no publish error path handled in final commit phase)
	if result.Homepage != nil && result.Status != domain.RunStatusFailed {
		if a.publisher != nil {
			if err := a.publisher.Publish(ctx, *result.Homepage); err != nil {
				result.AddError(fmt.Errorf("homepage publish failed: %w", err))
				result.Committed = false
				result.Status = domain.RunStatusFailed
			} else {
				result.Committed = true
			}
		} else {
			result.Committed = true
		}
	}

	endedAt := now.UTC().Add(time.Since(started)) // injected clock + real elapsed (issue #584)
	result.EndedAt = &endedAt

	return result
}

// withSourceImagePolicy marks a freshly fetched story's images as
// authoritative when its source's image policy no longer allows images
// (issue #321): the story is stored without images and any stored image
// metadata of the entry is removed. Under an allowing policy an entry
// without an image keeps what is stored (a transient miss); export checks
// it against the current policy again.
func withSourceImagePolicy(story domain.Story, src domain.FeedSource) domain.Story {
	if !src.Images.Allowed() {
		story.Images = nil
		story.ImagesAuthoritative = true
	}
	return story
}

// gateLeague returns the league the NFL admission gate decides for ("nfl"),
// or "" without a gate or in legacy single-league mode.
func (a *Application) gateLeague() string {
	if a.relevance == nil {
		return ""
	}
	return a.relevance.League()
}
