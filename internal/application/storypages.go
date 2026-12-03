package application

import (
	"context"
	"fmt"
	"time"

	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
)

// StoryPagePublisher defines the interface for publishing story detail pages.
type StoryPagePublisher interface {
	Publish(ctx context.Context, page domain.StoryDetailPage) error
}

// StoryPageStaleCleaner is an optional extension of StoryPagePublisher
// implemented by publishers that manage files on disk. RunStoryPages calls it
// after the publish loop with the pages just published so the publisher can
// prune files that are no longer referenced. NoopPublisher and in-memory test
// fakes do not implement it.
type StoryPageStaleCleaner interface {
	CleanupStale(ctx context.Context, pages []domain.StoryDetailPage) error
}

// DefaultStoryPagePublisher is a no-op publisher for offline/dev environments.
type DefaultStoryPagePublisher struct{}

func (p *DefaultStoryPagePublisher) Publish(ctx context.Context, page domain.StoryDetailPage) error {
	// No-op: in production, this would commit to Hugo or CMS
	return nil
}

// StoryPageResult represents the result of a story page build/run.
type StoryPageResult struct {
	PagesBuilt     int
	PagesPublished int
	FailedStories  int
	Errors         []error
	// Failures lists the story pages that could not be built or published,
	// with the reason (issue #262).
	Failures []QuarantinedStory
}

// RunStoryPages builds and publishes story detail pages for all clustered stories.
// It uses the clustering engine (from HS-010) to group articles and the StoryPagePublisher
// to write pages. Articles without valid URLs are skipped gracefully (AC4).
func (a *Application) RunStoryPages(ctx context.Context, now time.Time, publisher StoryPagePublisher) StoryPageResult {
	result := StoryPageResult{}

	if a.repo == nil {
		return StoryPageResult{
			FailedStories: 0,
			Errors:        []error{fmt.Errorf("repository not configured")},
		}
	}

	if a.clusteringEngine == nil {
		return StoryPageResult{
			FailedStories: 0,
			Errors:        []error{fmt.Errorf("clustering engine not configured; RunGrouping must be called first")},
		}
	}

	// If no publisher provided, use no-op
	if publisher == nil {
		publisher = &DefaultStoryPagePublisher{}
	}

	// List stories
	stories, _, err := a.publishableStories()
	if err != nil {
		result.Errors = append(result.Errors, fmt.Errorf("failed to list stories: %w", err))
		result.FailedStories = 1
		return result
	}
	// Same people/topic assignment as the snapshot (#264, #265), so story
	// pages carry the people and tags taxonomies.
	// Same preparation and conversion as the snapshot (issue #341), so a
	// story page and its homepage card resolve the same group and the same
	// evidence.
	stories = withTitle(stories)
	stories = a.withEntities(stories)
	stories = a.withDisplayTitles(stories)
	articles := a.storiesToArticles(stories)

	// Cluster to form story groups
	groups := a.clusteringEngine.Cluster(articles)

	// Apply stored correction rules (issue #25/#26) when a rule repository is
	// injected: re-partitioning (split/merge) then lifecycle (archive/close/
	// reactivate/alias). When no rule repository is configured the partition is
	// unchanged (engine independence). On error the run reports the failure but
	// the original partition is used (fail-soft, matching RunGrouping).
	if corrected, err := a.applyCorrections(groups); err != nil {
		result.Errors = append(result.Errors, fmt.Errorf("failed to apply correction rules: %w", err))
		result.FailedStories = 1
		return result
	} else {
		groups = corrected
	}

	result.PagesBuilt = len(groups)

	// Build and publish each story page. Use the application-level resolver so
	// every source in a multi-publisher story resolves to its display name
	// (issue #26, D5), not just the first article's source.
	resolver := a.sourceNameResolver()
	priority := a.sourcePriority()
	published := make([]domain.StoryDetailPage, 0, len(groups))
	for _, group := range groups {
		// Build the story detail page
		page, err := domain.BuildStoryDetailPage(group, resolver, now)
		if err == nil {
			// Only teams configured in conf/teams.yaml get a team page (#266).
			page.Teams = a.teamRegistry.Known(page.Teams)
			// Same representative image as the homepage card (issue #321).
			// Copies are memoized by the preparer, so the page gets the
			// same variants (issue #322).
			page.Image = a.deliverImages([]*domain.StoryImage{domain.RepresentativeImage(group, resolver, priority)})[0]
			// Same story-level evidence as the homepage card (issue #341).
			if a.scorer != nil {
				ev := a.scorer.WithTime(now).Score(group).Evidence
				page.Evidence = &ev
			}
		}
		if err != nil {
			result.Errors = append(result.Errors, fmt.Errorf("build failed for story group %s: %w", group.ID, err))
			result.Failures = append(result.Failures, QuarantinedStory{ID: group.ID, Reason: "build failed: " + err.Error()})
			result.FailedStories++
			continue
		}

		// Publish the page
		if err := publisher.Publish(ctx, page); err != nil {
			result.Errors = append(result.Errors, fmt.Errorf("publish failed for story %s: %w", page.StoryID, err))
			result.Failures = append(result.Failures, QuarantinedStory{ID: page.StoryID, Reason: "publish failed: " + err.Error()})
			result.FailedStories++
			continue
		}

		result.PagesPublished++
		published = append(published, page)
	}

	// Prune stale pages if the publisher supports it (HS-061/#113).
	// Cleanup is non-fatal hygiene: failures are reported but never fail the export.
	if cleaner, ok := publisher.(StoryPageStaleCleaner); ok {
		if err := cleaner.CleanupStale(ctx, published); err != nil {
			result.Errors = append(result.Errors, fmt.Errorf("stale story page cleanup failed: %w", err))
		}
	}

	return result
}
