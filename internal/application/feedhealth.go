package application

import (
	"time"

	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
)

// BuildFeedHealth builds a FeedHealth snapshot from a RunRecord.
// It uses the feed registry to get full metadata (Name, Category) and the
// run record for per-source status and metrics, then enriches every feed with
// the cross-run quality signals (issue #27). When feed quality tracking is
// not enabled, the signals are derived from this run alone.
func (a *Application) BuildFeedHealth(record domain.RunRecord, now time.Time) domain.FeedHealth {
	summary := domain.FeedHealthSummary{}
	feeds := make([]domain.FeedHealthFeed, 0, len(record.Sources))

	sourceMeta := make(map[string]domain.FeedSource)
	var configured []domain.FeedSource
	if a.registry != nil {
		configured = a.registry.All()
		for _, src := range configured {
			sourceMeta[src.ID] = src
		}
	}

	for _, srcStatus := range record.Sources {
		meta := sourceMeta[srcStatus.SourceID]
		feed := domain.FeedHealthFeed{
			SourceID: srcStatus.SourceID,
			Category: meta.Category,
		}

		// A source skipped while backing off or not yet due under its poll
		// interval was not checked in this run.
		checkedAt := srcStatus.CheckedAt
		if checkedAt == nil && !srcStatus.Skipped() {
			checkedAt = srcStatus.FetchedAt // pre-#27 records carry no CheckedAt
		}
		feed.Status = domain.DeriveFeedStatus(domain.DeriveFeedStatusInput{
			Enabled:        meta.Enabled || a.registry == nil,
			CheckedAt:      checkedAt,
			SucceededAt:    srcStatus.SucceededAt,
			Errors:         srcStatus.Errors,
			EntriesTotal:   srcStatus.EntriesTotal,
			StoriesCreated: srcStatus.StoriesCreated,
			StoriesSkipped: srcStatus.StoriesSkipped,
		})
		feed.StatusCSS = feed.Status.String()
		feed.LastChecked = checkedAt
		if feed.Status == domain.FeedStatusHealthy || feed.Status == domain.FeedStatusNoUpdates {
			feed.LastSucceeded = checkedAt
		}

		feed.Name = domain.SanitizeName(meta.Name)
		feed.URL, _ = domain.PublicFeedURL(meta.URL) // issue #408: keyed URLs are withheld
		feed.EntriesTotal = srcStatus.EntriesTotal
		feed.New = srcStatus.StoriesCreated
		feed.Duplicates = srcStatus.StoriesUpdated + srcStatus.StoriesSkipped
		feed.HTTPStatus = srcStatus.HTTPStatus
		if srcStatus.Relevance != nil {
			gate := *srcStatus.Relevance
			feed.NFLGate = &gate
		}
		feed.Duration = srcStatus.Duration
		if len(srcStatus.Errors) > 0 {
			last := srcStatus.Errors[len(srcStatus.Errors)-1]
			feed.Error = domain.SanitizeFeedError(last)
			feed.Reason = domain.ReasonOf(last)
		}
		feeds = append(feeds, feed)

		if checkedAt != nil {
			summary.Processed++
		}
		summary.Entries += srcStatus.EntriesFetched
		summary.New += srcStatus.StoriesCreated
		summary.Duplicates += srcStatus.StoriesUpdated + srcStatus.StoriesSkipped
	}
	summary.Groups = record.GroupsCreated

	fh := domain.FeedHealth{
		Version:     domain.FeedHealthVersion,
		GeneratedAt: now.UTC().Format(time.RFC3339),
		RunID:       record.RunID.String(),
		RunStatus:   record.Status,
		Duration:    0, // Will be set by caller
		Sources:     feeds,
		Summary:     summary,
	}

	states := a.sourceHealth
	if states == nil {
		states = domain.ApplyRunToSourceHealth(nil, record, a.HealthPolicy)
	}
	return domain.EnrichFeedHealth(fh, configured, states, a.HealthPolicy, now)
}
