package application

import (
	"context"
	"fmt"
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

	// Build the snapshot
	snapshot, err := a.buildSnapshot(now)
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
	result.Snapshot = snapshot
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

	// Run story pages (HS-061)
	if a.storyPagePublisher != nil {
		result.StoriesBuilt = a.RunStoryPages(ctx, now, a.storyPagePublisher).PagesPublished
	}

	return result
}

// RunSnapshot builds a versioned snapshot and publishes it.
func (a *Application) RunSnapshot(ctx context.Context, now time.Time) SnapshotResult {
	return a.runSnapshot(ctx, now, false)
}

// RunSnapshotPreview builds a versioned snapshot without writing it (preview mode).
func (a *Application) RunSnapshotPreview(ctx context.Context, now time.Time) SnapshotResult {
	return a.runSnapshot(ctx, now, true)
}

// buildSnapshot constructs the domain.Snapshot from stories and scoring.
func (a *Application) buildSnapshot(now time.Time) (domain.Snapshot, error) {
	// List stories
	stories, err := a.repo.List()
	if err != nil {
		return domain.Snapshot{}, fmt.Errorf("list stories: %w", err)
	}

	// Exclude stored rows without a usable title (#270): ingest now rejects
	// them, but rows written before that fix must not invalidate the whole
	// snapshot.
	stories = withTitle(stories)

	if len(stories) == 0 {
		// Empty snapshot
		return domain.Snapshot{
			Version:     domain.SnapshotVersion,
			GeneratedAt: now.UTC().Format(time.RFC3339),
			Stories:     []domain.SnapshotStory{},
			Latest:      []domain.SnapshotArticle{},
			Teams:       []domain.SnapshotTeam{},
		}, nil
	}

	// Convert to Articles for clustering
	articles := a.storiesToArticles(stories)

	// Cluster
	groups := a.clusteringEngine.Cluster(articles)

	if len(groups) == 0 {
		return domain.Snapshot{}, fmt.Errorf("clustering produced no groups from %d stories", len(stories))
	}

	// Build the snapshot
	snapshot, err := domain.BuildSnapshot(
		stories,
		groups,
		a.scorer,
		now,
		a.sourceNameResolver(),
		a.teamRegistry,
		10, // latest limit
	)
	if err != nil {
		return domain.Snapshot{}, fmt.Errorf("build snapshot domain: %w", err)
	}

	// Validate
	if err := snapshot.Validate(); err != nil {
		return domain.Snapshot{}, fmt.Errorf("snapshot validation failed (stories=%d latest=%d teams=%d): %w",
			len(snapshot.Stories), len(snapshot.Latest), len(snapshot.Teams), err)
	}

	return snapshot, nil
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

// sourceNameResolver returns a SourceNameResolver for this application.
func (a *Application) sourceNameResolver() domain.SourceNameResolver {
	// For now, return a static resolver with the source IDs as names.
	// In production, this would map source IDs to display names from config.
	resolver := domain.NewStaticSourceResolver(map[string]string{})
	if a.registry != nil {
		for _, src := range a.registry.Enabled() {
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

// storiesToArticles converts domain.Story to domain.Article.
func (a *Application) storiesToArticles(stories []domain.Story) []domain.Article {
	var articles []domain.Article
	for _, s := range stories {
		articles = append(articles, domain.Article{
			ID:           s.ID,
			SourceID:     s.Source,
			Title:        s.Title,
			DisplayTitle: s.DisplayTitle,
			Summary:      s.Summary,
			URL:          s.URL,
			PublishedAt:  s.PublishedAt.UTC().Format(time.RFC3339),
			FirstSeenAt:  s.FirstSeenAt.UTC().Format(time.RFC3339),
			Entities:     s.Entities,
		})
	}
	return articles
}
