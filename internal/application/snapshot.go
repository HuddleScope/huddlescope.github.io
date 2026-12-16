package application

import (
	"context"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
)

// SnapshotResult captures the outcome of a snapshot run.
type SnapshotResult struct {
	Snapshot     domain.Snapshot
	PubResult    domain.PublicationResult
	StoriesBuilt int
	Errors       []error
	// Quarantined lists the stories excluded from the snapshot because they
	// failed per-story validation (issue #262).
	Quarantined []QuarantinedStory
	// Eligibility is the export eligibility pass (issue #339): stories
	// without a valid admission decision the current gate does not admit
	// are withheld before clustering and ranking.
	Eligibility domain.EligibilityReport
	// Trends reports the ranking history step (issue #29).
	Trends TrendReport
	// Images is the per-source image coverage of the published stories
	// (issue #324): evidence only, never a reason to fail.
	Images domain.ImageCoverageReport
	// MissingStoryRoutes lists stories with two or more distinct
	// publishers that have no story page reference (issue #345): the
	// homepage links them to an original article instead of their page.
	MissingStoryRoutes []QuarantinedStory
	// JSONArtifact describes the JSON-only v1 artifact built from the
	// committed state (issue #454 / SNAP-05); nil when the artifact is
	// disabled or the commit did not succeed.
	JSONArtifact *JSONArtifactInfo
	// Window is the routine content window this build read (issue #427).
	Window domain.ContentWindow
	// StoryPages is the story page run of a published snapshot (issue
	// #428), from the snapshot's own groups; nil when no story page
	// publisher is configured or the snapshot was not published. Callers
	// reuse it instead of publishing the pages a second time.
	StoryPages *StoryPageResult
}

// TrendReport describes the ranking history step of a snapshot run (issue
// #29). History problems never fail the export: the snapshot is published
// without trends (or without being recorded) and Warnings says why.
type TrendReport struct {
	// Enabled is false when no ranking history store is configured.
	Enabled bool
	// History is the number of earlier observations compared.
	History int
	// Trended is the number of stories that got a trend.
	Trended int
	// Recorded is true when this run's ranking was stored.
	Recorded bool
	Warnings []error
}

// QuarantinedStory identifies a story excluded from publication and why.
type QuarantinedStory struct {
	ID     string `json:"id"`
	Reason string `json:"reason"`
}

// runSnapshot builds a versioned snapshot and optionally publishes it.
// If dryRun is true, the snapshot is built but not written.
func (a *Application) runSnapshot(ctx context.Context, now time.Time, dryRun bool) SnapshotResult {
	result := SnapshotResult{}

	if a.repo == nil {
		result.Errors = append(result.Errors, fmt.Errorf("repository not configured"))
		return result
	}

	if a.clusteringEngine == nil {
		result.Errors = append(result.Errors, fmt.Errorf("clustering engine not configured"))
		return result
	}

	if a.scorer == nil {
		result.Errors = append(result.Errors, fmt.Errorf("scorer not configured"))
		return result
	}

	// Issue #580 / SNAP-11: the projection is a function of the COMMITTED
	// state, so every value inside it derived from time — freshness and
	// momentum scores, the diversity window, the ranking trends, the tag
	// cloud — is evaluated at the committed state's as-of, never at the
	// packaging clock. The packaging clock keeps only what carries no
	// content: the read window that decides what is publishable now, the
	// #446 future-dated guards and the generatedAt/expiry stamps. A cycle
	// that discovers no new news therefore projects byte-identical documents
	// and the publication gate can quiesce instead of redeploying.
	scoreAt, _ := a.committedDataAsOf(ctx, now)

	// Build the snapshot
	snapshot, quarantined, eligibility, images, err := a.buildSnapshot(ctx, now, scoreAt)
	result.Quarantined = quarantined
	result.Eligibility = eligibility
	result.Images = images
	result.Window = a.contentWindow(now)
	if err == nil && a.ExceedsStoryFailureRatio(len(quarantined), len(quarantined)+len(snapshot.Stories)) {
		err = fmt.Errorf("%d of %d stories quarantined, above the allowed ratio %.2f",
			len(quarantined), len(quarantined)+len(snapshot.Stories), a.maxStoryFailureRatio)
	}
	if err != nil {
		result.Errors = append(result.Errors, fmt.Errorf("build snapshot failed: %w", err))
		result.PubResult = domain.PublicationResult{
			Committed:   false,
			Changed:     false,
			Path:        "",
			Version:     domain.SnapshotVersion,
			PublishedAt: now.UTC().Format(time.RFC3339),
			Errors:      []error{err},
		}
		return result
	}
	snapshot, result.Trends = a.applyTrends(ctx, snapshot, scoreAt)
	result.Snapshot = snapshot
	result.MissingStoryRoutes = missingStoryRoutes(snapshot.Stories)
	result.StoriesBuilt = len(snapshot.Stories)

	if dryRun {
		// Dry run: build snapshot but skip write
		result.PubResult = domain.PublicationResult{
			Committed:   false,
			Changed:     false,
			Path:        "",
			Version:     domain.SnapshotVersion,
			PublishedAt: now.UTC().Format(time.RFC3339),
			Errors:      nil,
		}
		return result
	}

	// Publish (non-dry-run)
	publisher := a.snapshotPublisher
	if publisher == nil {
		publisher = &domain.DefaultSnapshotPublisher{}
	}

	pubResult, err := publisher.Publish(ctx, snapshot)
	if err != nil {
		result.Errors = append(result.Errors, fmt.Errorf("publish failed: %w", err))
		pubResult = domain.PublicationResult{
			Committed:   false,
			Changed:     false,
			Path:        "",
			Version:     domain.SnapshotVersion,
			PublishedAt: now.UTC().Format(time.RFC3339),
			Errors:      []error{err},
		}
	}
	result.PubResult = pubResult

	// Record the published ranking (issue #29) only once the snapshot is
	// committed, so a failed publish never becomes trend history.
	if err == nil && pubResult.Committed && len(pubResult.Errors) == 0 {
		a.recordRanking(ctx, snapshot, scoreAt, &result.Trends)
	}

	// Issue #454 / SNAP-05: the JSON-only v1 artifact is built from the
	// committed state only — a failed commit never produces an artifact.
	// A projection/build failure is reported in the errors and leaves the
	// committed snapshot untouched; delivery of the artifact is retried
	// from the pending spool, never by rerunning the export.
	if a.jsonSnapshotOut != "" && err == nil && pubResult.Committed && len(pubResult.Errors) == 0 {
		info, jerr := a.buildJSONArtifact(ctx, snapshot, now, a.jsonSnapshotOut)
		if jerr != nil {
			result.Errors = append(result.Errors, fmt.Errorf("json snapshot artifact: %w", jerr))
		} else {
			result.JSONArtifact = info
		}
	}

	// The story page projection (issue #456 / SNAP-07): the pages travel
	// with the snapshot itself (Snapshot.StoryPages) and are rendered by the
	// Hugo stories content adapter — no Markdown is written. A group owns a
	// page when it has a page reference (issue #345); the projection carries
	// every owned page from the same committed state, so the counts agree.
	result.StoryPages = &StoryPageResult{
		PagesBuilt:     len(domain.StoryPageRefs(a.builtGroups)),
		PagesPublished: len(snapshot.StoryPages),
	}
	result.StoriesBuilt = len(snapshot.StoryPages)

	return result
}

// missingStoryRoutes returns the stories with two or more distinct
// publishers but no story page reference (issue #345): a slug collision
// lost to another story, or a group that publishes no page.
func missingStoryRoutes(stories []domain.SnapshotStory) []QuarantinedStory {
	var out []QuarantinedStory
	for _, st := range stories {
		if st.StoryPath == "" && st.DistinctPublishers() >= 2 {
			out = append(out, QuarantinedStory{ID: st.ID, Reason: "multi-publisher story without a story page reference"})
		}
	}
	return out
}

// applyTrends sets each story's ranking trend from the recorded history
// (issue #29). It only reads the history, so previews stay read-only. A
// history read failure publishes the snapshot without trends. The read is
// scoped to the observation window and to the stories that can carry a badge
// (issue #427).
func (a *Application) applyTrends(ctx context.Context, snapshot domain.Snapshot, now time.Time) (domain.Snapshot, TrendReport) {
	report := TrendReport{Enabled: a.rankHistory != nil}
	if a.rankHistory == nil {
		return snapshot, report
	}
	from, to := a.trendPolicy.HistoryWindow(now)
	ranked := domain.RankStories(snapshot.Stories)
	history, err := a.loadRankHistory(ctx, ranked, from, to)
	if err != nil {
		report.Warnings = append(report.Warnings, fmt.Errorf("load ranking history: %w", err))
		history = nil
	}
	report.History = len(history)
	trends := a.trendPolicy.Trends(ranked, history, now)
	report.Trended = len(trends)
	snapshot.Stories = domain.ApplyTrends(snapshot.Stories, trends)
	return snapshot, report
}

// loadRankHistory reads the observations of the history window. When the
// store supports it, only the entries of the stories that can carry a trend
// (the top tracked ranks) are read; the bucket set still comes from every
// observation, so staleness is unchanged. A store without the scoped read
// falls back to the window-bounded read, never to the unbounded history.
func (a *Application) loadRankHistory(ctx context.Context, ranked []domain.RankEntry, from, to time.Time) ([]domain.RankObservation, error) {
	if scoped, ok := a.rankHistory.(domain.ScopedRankHistoryStore); ok {
		return scoped.LoadRankObservationsFor(ctx, from, to, a.trendPolicy.TrackedStoryIDs(ranked))
	}
	return a.rankHistory.LoadRankObservations(ctx, from, to)
}

// recordRanking stores the compact ranking of a published snapshot and
// prunes history older than the retention window (issue #29). A rerun in
// the same bucket replaces that bucket's observation.
func (a *Application) recordRanking(ctx context.Context, snapshot domain.Snapshot, now time.Time, report *TrendReport) {
	if a.rankHistory == nil {
		return
	}
	obs := a.trendPolicy.Observation(snapshot.Stories, now)
	pruneBefore := obs.ObservedAt.Add(-a.trendPolicy.Retention)
	if err := a.rankHistory.SaveRankObservation(ctx, obs, pruneBefore); err != nil {
		report.Warnings = append(report.Warnings, fmt.Errorf("record ranking history: %w", err))
		return
	}
	report.Recorded = true
}

// RunSnapshot builds a versioned snapshot and publishes it.
func (a *Application) RunSnapshot(ctx context.Context, now time.Time) SnapshotResult {
	return a.runSnapshot(ctx, now, false)
}

// RunSnapshotPreview builds a versioned snapshot without writing it (preview mode).
func (a *Application) RunSnapshotPreview(ctx context.Context, now time.Time) SnapshotResult {
	return a.runSnapshot(ctx, now, true)
}

// latestLimit is the number of latest-news articles of the snapshot and of
// each league section.
const latestLimit = 10

// buildSnapshot constructs the domain.Snapshot from stories and scoring.
// Stories that fail per-story validation are removed and returned as
// quarantined (issue #262) instead of invalidating the whole snapshot. The
// catalogue is read once, through the routine content window ending at now
// (issue #427).
//
// now is the generation instant: what is publishable, the #446 guards and the
// snapshot's own stamp. scoreAt is the committed state's as-of (issue #580):
// the instant every time-derived score and index is evaluated at, so the
// projection is reproducible from the committed state alone. The zero time
// leaves the scoring on the generation instant.
func (a *Application) buildSnapshot(ctx context.Context, now, scoreAt time.Time) (domain.Snapshot, []QuarantinedStory, domain.EligibilityReport, domain.ImageCoverageReport, error) {
	// List the publishable stories: the admission eligibility invariant
	// (issue #339) runs before clustering and scoring.
	stories, eligibility, err := a.publishableStories(ctx, now)
	if err != nil {
		return domain.Snapshot{}, nil, eligibility, domain.ImageCoverageReport{}, fmt.Errorf("list stories: %w", err)
	}

	// Exclude stored rows without a usable title (#270): ingest now rejects
	// them, but rows written before that fix must not invalidate the whole
	// snapshot.
	stories = withTitle(stories)
	stories = a.withEntities(stories)
	stories = a.withDisplayTitles(stories)
	// Issue #454 / SNAP-05: the JSON artifact projects from this exact
	// in-memory state after the commit — never a second database read.
	a.lastBuiltStories = stories

	if len(stories) == 0 {
		// Empty snapshot. The competitions index is still built, so every
		// section explains why it is empty (issue #313).
		empty := domain.Snapshot{
			Version:     domain.SnapshotVersion,
			GeneratedAt: now.UTC().Format(time.RFC3339),
			Stories:     []domain.SnapshotStory{},
			Latest:      []domain.SnapshotArticle{},
			Teams:       []domain.SnapshotTeam{},
		}
		empty.Competitions = domain.BuildCompetitions(a.competitionRegistry, empty, now)
		return empty, nil, eligibility, domain.ImageCoverageReport{}, nil
	}

	// Convert to Articles for clustering
	articles := a.storiesToArticles(stories)

	// Cluster
	groups := a.clusteringEngine.Cluster(articles)

	if len(groups) == 0 {
		return domain.Snapshot{}, nil, eligibility, domain.ImageCoverageReport{}, fmt.Errorf("clustering produced no groups from %d stories", len(stories))
	}

	// Stored correction rules (split/merge, lifecycle) apply to the homepage
	// as they do to story pages, so a card and its page show the same group
	// and the same evidence after an editorial merge or split (issue #341).
	groups, err = a.applyCorrections(groups)
	if err != nil {
		return domain.Snapshot{}, nil, eligibility, domain.ImageCoverageReport{}, fmt.Errorf("apply correction rules: %w", err)
	}
	a.builtGroups = groups

	// Build the snapshot
	snapshot, err := domain.BuildSnapshot(
		stories,
		groups,
		a.scorer.WithScoreAt(scoreAt),
		now,
		a.sourceNameResolver(),
		a.teamRegistry,
		latestLimit,
	)
	if err != nil {
		return domain.Snapshot{}, nil, eligibility, domain.ImageCoverageReport{}, fmt.Errorf("build snapshot domain: %w", err)
	}
	selectedImages := a.withStoryImages(&snapshot, groups)

	// Quarantine individually invalid stories (issue #262).
	var quarantined []QuarantinedStory
	valid := make([]domain.SnapshotStory, 0, len(snapshot.Stories))
	for _, st := range snapshot.Stories {
		if verr := st.Validate(); verr != nil {
			quarantined = append(quarantined, QuarantinedStory{ID: st.ID, Reason: verr.Error()})
			continue
		}
		valid = append(valid, st)
	}
	// Story pages travel with the snapshot (issue #456): a quarantined
	// story takes its page with it, so the projection never references a
	// story that is not published.
	if len(quarantined) > 0 && len(snapshot.StoryPages) > 0 {
		validIDs := make(map[string]bool, len(valid))
		for _, st := range valid {
			validIDs[st.ID] = true
		}
		pages := make([]domain.SnapshotStoryPage, 0, len(snapshot.StoryPages))
		for _, p := range snapshot.StoryPages {
			if validIDs[p.StoryID] {
				pages = append(pages, p)
			}
		}
		snapshot.StoryPages = pages
	}
	// Diversify the homepage scores over the stories actually published
	// (issue #28): a quarantined story never pushes another one down.
	snapshot.Stories = a.scorer.WithScoreAt(scoreAt).WithTime(now).Diversify(valid)
	// League sections (issue #311): each league's ranking and latest news,
	// over the same published stories.
	snapshot.Leagues, err = a.scorer.WithScoreAt(scoreAt).WithTime(now).LeagueSections(snapshot.Stories, stories, latestLimit, a.sourceNameResolver())
	if err != nil {
		return domain.Snapshot{}, quarantined, eligibility, domain.ImageCoverageReport{}, fmt.Errorf("build league sections: %w", err)
	}
	// Site sections (issue #313): grouping sections (NCAA over FBS and
	// FCS), the league and conference of every team, and the competitions
	// index the templates build the sections from.
	snapshot.Leagues = a.scorer.WithScoreAt(scoreAt).WithTime(now).GroupingSections(a.competitionRegistry, snapshot.Stories, snapshot.Leagues, latestLimit)
	domain.PlaceTeams(a.competitionRegistry, snapshot.Teams, a.teamRegistry)
	snapshot.Competitions = domain.BuildCompetitions(a.competitionRegistry, snapshot, now)

	// Validate the remaining snapshot as a whole
	if err := snapshot.Validate(); err != nil {
		return domain.Snapshot{}, quarantined, eligibility, domain.ImageCoverageReport{}, fmt.Errorf("snapshot validation failed (stories=%d latest=%d teams=%d): %w",
			len(snapshot.Stories), len(snapshot.Latest), len(snapshot.Teams), err)
	}

	a.indexEntities(&snapshot, indexInstant(now, scoreAt))
	return snapshot, quarantined, eligibility, imageCoverage(snapshot.Stories, stories, groups, selectedImages), nil
}

// withEntities attaches dynamically extracted people (#264) and topic tags
// (#265) to the stories. Topics are extracted after people so that person
// names are not also counted as topics.
func (a *Application) withEntities(stories []domain.Story) []domain.Story {
	stories = a.withPeople(stories)
	if a.topicExtractor == nil {
		return stories
	}
	assigned, _ := a.topicExtractor.AssignTopics(stories)
	out := make([]domain.Story, len(stories)) // never mutate the repository's slice
	for i, st := range stories {
		if refs := assigned[st.ID]; len(refs) > 0 {
			st.Tags = domain.MergeEntityRefs(st.Tags, refs)
		}
		out[i] = st
	}
	return out
}

// indexInstant is the instant the derived indexes are evaluated at: the
// committed state's as-of when the projection is anchored to it, the
// generation instant otherwise (issue #580 / SNAP-11). The tag cloud counts
// what was published inside a window, so an unanchored window would move the
// published identity every cycle.
func indexInstant(now, scoreAt time.Time) time.Time {
	if scoreAt.IsZero() {
		return now
	}
	return scoreAt
}

// indexEntities fills the snapshot people/tag indexes (every person and
// topic used by a story) and the tag cloud (issue #265).
func (a *Application) indexEntities(s *domain.Snapshot, now time.Time) {
	var people, tags []domain.EntityRef
	for _, st := range s.Stories {
		people = domain.MergeEntityRefs(people, st.People)
		tags = domain.MergeEntityRefs(tags, st.Tags)
	}
	s.People, s.Tags = people, tags
	if a.topicExtractor != nil {
		s.TagCloud = a.topicExtractor.BuildTagCloud(*s, now)
	}
}

// withPeople attaches the dynamically extracted people (issue #264) to each
// story when a person extractor is configured. Stored people are kept and
// merged; nothing is written back to the repository.
func (a *Application) withPeople(stories []domain.Story) []domain.Story {
	if a.personExtractor == nil {
		return stories
	}
	assigned, _ := a.personExtractor.AssignPeople(stories)
	out := make([]domain.Story, len(stories))
	for i, s := range stories {
		if refs := assigned[s.ID]; len(refs) > 0 {
			s.People = domain.MergeEntityRefs(s.People, refs)
		}
		out[i] = s
	}
	return out
}

// withDisplayTitles cleans each story's display headline for readers (issue
// #148): HTML entities decoded and all-lowercase/all-uppercase titles put in
// title case. It runs after entity extraction so extraction sees the stored
// text, and it never mutates the repository's slice or the stored rows.
func (a *Application) withDisplayTitles(stories []domain.Story) []domain.Story {
	out := make([]domain.Story, len(stories))
	for i, s := range stories {
		s.DisplayTitle = a.headlineCaser.Clean(s.Display())
		out[i] = s
	}
	return out
}

// withTitle returns the stories that have a non-blank title.
func withTitle(stories []domain.Story) []domain.Story {
	kept := make([]domain.Story, 0, len(stories))
	for _, s := range stories {
		if strings.TrimSpace(s.Title) != "" {
			kept = append(kept, s)
		}
	}
	return kept
}

// sourceNameResolver maps source IDs to the publication name from
// conf/sources.yaml (issue #281). All configured sources are mapped, including
// disabled ones, because stored stories may come from a source that has since
// been disabled. Unknown sources fall back to their ID.
func (a *Application) sourceNameResolver() domain.SourceNameResolver {
	resolver := domain.NewStaticSourceResolver(map[string]string{})
	if a.registry != nil {
		for _, src := range a.registry.All() {
			// Use Publication as name if available, otherwise use ID
			name := src.ID
			if src.Publication != "" {
				name = src.Publication
			}
			resolver.AddMapping(src.ID, name)
		}
	}
	return resolver
}

// storiesToArticles converts stored stories to articles for clustering,
// scoring and publishing. Every path builds its articles here, so all of
// them resolve teams with the same rules (issue #342): stored stories were
// admitted as NFL, and ResolveArticleTeams drops a stored team the current
// attribution names only as context (an opponent, a comparison, a past
// affiliation), keeping it as a clustering hint only.
//
// Stored images are re-admitted under the current source image policies
// (issue #321), so a revoked permission takes effect on the next export.
func (a *Application) storiesToArticles(stories []domain.Story) []domain.Article {
	articles := make([]domain.Article, 0, len(stories))
	policies := a.imagePolicyLookup()
	for _, s := range stories {
		teams := a.teamRegistry.ResolveArticleTeamsIn(storyLeagues(s), s.Teams, s.Display(), s.Summary)
		articles = append(articles, domain.Article{
			ID:              s.ID,
			SourceID:        s.Source,
			Title:           s.Title,
			DisplayTitle:    s.DisplayTitle,
			Summary:         s.Summary,
			URL:             s.URL,
			PublishedAt:     s.PublishedAt.UTC().Format(time.RFC3339),
			FirstSeenAt:     s.FirstSeenAt.UTC().Format(time.RFC3339),
			Teams:           teams.Teams,
			BackgroundTeams: teams.Background,
			ContextTeams:    teams.Context,
			People:          s.People,
			Tags:            s.Tags,
			Author:          s.Author,
			Images:          a.deliverableImages(domain.EligibleArticleImages(s.Images, s.Source, s.URL, policies), policies),
			Competitions:    storyCompetitions(s),
		})
	}
	return articles
}

// storyCompetitions returns a stored story's membership (zero when it has
// none) for the article built from it (issue #307).
func storyCompetitions(s domain.Story) domain.CompetitionMembership {
	if s.Competitions == nil {
		return domain.CompetitionMembership{}
	}
	return *s.Competitions
}

// imagePolicyLookup returns the current image policy of every configured
// source, including disabled ones (stored stories may come from a source
// disabled since). Without a registry no source is configured, so no image
// is eligible.
func (a *Application) imagePolicyLookup() domain.ImagePolicyLookup {
	policies := map[string]domain.ImagePolicy{}
	if a.registry != nil {
		for _, src := range a.registry.All() {
			policies[domain.NormalizeSourceID(src.ID)] = src.Images
		}
	}
	return func(sourceID string) (domain.ImagePolicy, bool) {
		p, ok := policies[domain.NormalizeSourceID(sourceID)]
		return p, ok
	}
}

// sourcePriority returns the configured priority of a source (lower first),
// the image selection tie-break (issue #321). Unknown sources rank last.
func (a *Application) sourcePriority() func(sourceID string) int {
	priorities := map[string]int{}
	if a.registry != nil {
		for _, src := range a.registry.All() {
			priorities[domain.NormalizeSourceID(src.ID)] = src.Priority
		}
	}
	return func(sourceID string) int {
		if p, ok := priorities[domain.NormalizeSourceID(sourceID)]; ok {
			return p
		}
		return math.MaxInt32
	}
}

// withStoryImages sets each snapshot story's representative image (issue
// #321), selected from its own group's articles. It runs after clustering
// and scoring, so image availability cannot change grouping or ranking; a
// story without an eligible image keeps no image field. It returns the
// source ID of each story's selected image (before delivery), by story ID.
func (a *Application) withStoryImages(snapshot *domain.Snapshot, groups []domain.StoryGroup) map[string]string {
	resolver := a.sourceNameResolver()
	priority := a.sourcePriority()
	byID := make(map[string]domain.StoryGroup, len(groups))
	for _, g := range groups {
		byID[g.ID] = g
	}
	selected := make([]*domain.StoryImage, len(snapshot.Stories))
	sources := map[string]string{}
	for i := range snapshot.Stories {
		if g, ok := byID[snapshot.Stories[i].ID]; ok {
			selected[i] = domain.RepresentativeImage(g, resolver, priority)
			if selected[i] != nil {
				sources[snapshot.Stories[i].ID] = selected[i].SourceID
			}
		}
	}
	// Prepared in homepage order, so the media budget goes to the
	// highest-ranked stories first (issue #322).
	delivered := a.deliverImages(selected)
	for i := range snapshot.Stories {
		snapshot.Stories[i].Image = delivered[i]
	}
	// The story page projection (issue #456) shows the same representative
	// image as its story card: map each page to its story's delivered image
	// by story ID, so the page and the card never disagree.
	if len(snapshot.StoryPages) > 0 {
		byStory := make(map[string]*domain.StoryImage, len(snapshot.Stories))
		for i := range snapshot.Stories {
			byStory[snapshot.Stories[i].ID] = snapshot.Stories[i].Image
		}
		for j := range snapshot.StoryPages {
			snapshot.StoryPages[j].Image = byStory[snapshot.StoryPages[j].StoryID]
		}
	}
	return sources
}

// imageCoverage reports, per source, the image discovery, eligibility,
// selection and delivery of the published stories (issue #324).
func imageCoverage(published []domain.SnapshotStory, stored []domain.Story, groups []domain.StoryGroup, selected map[string]string) domain.ImageCoverageReport {
	withImages := make(map[string]bool, len(stored))
	for _, s := range stored {
		if len(s.Images) > 0 {
			withImages[s.ID] = true
		}
	}
	byID := make(map[string]domain.StoryGroup, len(groups))
	for _, g := range groups {
		byID[g.ID] = g
	}
	return domain.NewImageCoverage(published, byID, func(id string) bool { return withImages[id] }, selected)
}

// deliverableImages keeps the images that can reach the published site
// under their source's current delivery mode (issue #322): embedding, or
// copying when this export prepares copies. Others are not candidates, so
// a story picks an image it can actually show.
func (a *Application) deliverableImages(images []domain.ImageCandidate, policies domain.ImagePolicyLookup) []domain.ImageCandidate {
	var out []domain.ImageCandidate
	for _, c := range images {
		if p, ok := policies(c.SourceID); ok && p.Deliverable(a.imagePreparer != nil) {
			out = append(out, c)
		}
	}
	return out
}

// deliverImages decides how each selected image reaches the site (issue
// #322): embedded with delivery remote, or prepared as local responsive
// copies. An image that cannot be delivered is nil, and its story is
// published without one. The result has one entry per input.
func (a *Application) deliverImages(images []*domain.StoryImage) []*domain.StoryImage {
	policies := a.imagePolicyLookup()
	out := make([]*domain.StoryImage, len(images))
	var reqs []domain.ImagePrepareRequest
	var at []int
	for i, img := range images {
		if img == nil {
			continue
		}
		p, ok := policies(img.SourceID)
		if !ok {
			continue
		}
		switch p.EffectiveDelivery() {
		case domain.ImageDeliveryRemote:
			c := *img
			c.Delivery = domain.StoryImageRemote
			c.Variants = nil
			out[i] = &c
		case domain.ImageDeliveryCopy:
			if a.imagePreparer != nil {
				reqs = append(reqs, domain.ImagePrepareRequest{Image: *img, Policy: p})
				at = append(at, i)
			}
		}
	}
	if len(reqs) == 0 {
		return out
	}
	for k, img := range a.imagePreparer.Prepare(context.Background(), reqs) {
		if k < len(at) && img != nil && img.Validate() == nil {
			out[at[k]] = img
		}
	}
	return out
}
