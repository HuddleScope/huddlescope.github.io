// Package storage provides storage backends.
package storage

import (
	"context"
	"sort"
	"sync"
	"time"

	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
)

// Repository interface for story storage.
type Repository interface {
	Upsert(story domain.Story) (domain.UpsertStatus, error)
	UpsertArticle(article domain.Article) error
	List() ([]domain.Story, error)
	Count() (int, error)
}

// MemoryRepository is an in-memory implementation of Repository for testing.
type MemoryRepository struct {
	mu      sync.RWMutex
	stories map[string]domain.Story
	dedupe  map[string]string // dedupeKey -> storyID
	// MemoryRankHistory keeps the ranking history (issue #29) for the life
	// of the process, like the stories.
	*MemoryRankHistory
}

func NewMemoryRepository() *MemoryRepository {
	return &MemoryRepository{
		stories:           make(map[string]domain.Story),
		dedupe:            make(map[string]string),
		MemoryRankHistory: NewMemoryRankHistory(),
	}
}

func (r *MemoryRepository) Upsert(story domain.Story) (domain.UpsertStatus, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	existing, exists := r.stories[story.ID]
	if !exists {
		// ID not found; try dedupe key match
		dedupeKey := story.DedupeKey
		if dedupeKey != "" {
			if existingID, ok := r.dedupe[dedupeKey]; ok {
				// Dedupe match: update existing story (merge)
				existing, exists := r.stories[existingID]
				if !exists {
					// Should not happen; log and create new
					story.FirstSeenAt = time.Now().UTC()
					r.stories[story.ID] = story
					return domain.UpsertCreated, nil
				}

				// Merge: preserve ID and FirstSeenAt, take meaningful fields
				story.FirstSeenAt = existing.FirstSeenAt
				story.Images = domain.MergeStoredImages(existing.Images, story)
				if story.Competitions == nil {
					story.Competitions = existing.Competitions // issue #307
				}
				story.UpdatedAt = time.Now().UTC()
				r.stories[existingID] = story
				return domain.UpsertUpdated, nil
			}
		}

		// New story: set FirstSeenAt to now
		story.FirstSeenAt = time.Now().UTC()
		story.Images = domain.SanitizeStoredImages(story.Images)
		r.stories[story.ID] = story

		// Index by dedupe key if available
		if story.DedupeKey != "" {
			r.dedupe[story.DedupeKey] = story.ID
		}

		return domain.UpsertCreated, nil
	}

	// Existing story: check if meaningful fields changed. Image metadata
	// follows the same merge as the SQL backends (issue #321).
	story.Images = domain.MergeStoredImages(existing.Images, story)
	if story.Competitions == nil {
		// A copy without a membership keeps the stored one (issue #307).
		story.Competitions = existing.Competitions
	}
	if existing.MeaningfulFieldsChanged(story) {
		// Update fields but preserve FirstSeenAt
		story.FirstSeenAt = existing.FirstSeenAt
		r.stories[story.ID] = story
		return domain.UpsertUpdated, nil
	}

	// No meaningful change
	return domain.UpsertUnchanged, nil
}

func (r *MemoryRepository) List() ([]domain.Story, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()

	result := make([]domain.Story, 0, len(r.stories))
	for _, s := range r.stories {
		result = append(result, s)
	}
	// Map iteration order is randomized; sort by ID so callers always see a
	// deterministic order (downstream snapshot/cluster tie-breaks depend on it).
	sort.Slice(result, func(i, j int) bool { return result[i].ID < result[j].ID })
	return result, nil
}

// ListScoped implements domain.ScopedStoryLister (issue #307) with the same
// semantics as the SQL backends: one story per URL identity (feed entries
// sharing a canonical URL; the earliest seen, carrying their merged
// membership), in scope when any of them concerns a listed competition.
func (r *MemoryRepository) ListScoped(_ context.Context, scope domain.StoryScope) ([]domain.Story, error) {
	all, err := r.List()
	if err != nil {
		return nil, err
	}
	urlKey := func(s domain.Story) string {
		if s.DedupeKey == "" {
			return ""
		}
		u := s.CanonicalURL
		if u == "" {
			u = s.URL
		}
		return domain.URLKey(u)
	}
	groups := map[string][]int{}
	for i, s := range all {
		if k := urlKey(s); k != "" {
			groups[k] = append(groups[k], i)
		}
	}
	inScope := func(m *domain.CompetitionMembership) bool {
		if scope.IsGlobal() {
			return true
		}
		if m == nil {
			return false
		}
		for _, c := range scope.Competitions {
			if m.Concerns(c) {
				return true
			}
		}
		return false
	}
	var out []domain.Story
	for i, s := range all {
		k := urlKey(s)
		if k == "" {
			if inScope(s.Competitions) {
				out = append(out, s)
			}
			continue
		}
		idx := groups[k]
		best := idx[0]
		for _, j := range idx[1:] {
			if all[j].FirstSeenAt.Before(all[best].FirstSeenAt) ||
				(all[j].FirstSeenAt.Equal(all[best].FirstSeenAt) && all[j].ID < all[best].ID) {
				best = j
			}
		}
		if best != i {
			continue
		}
		var ms []domain.CompetitionMembership
		for _, j := range idx {
			if c := all[j].Competitions; c != nil {
				ms = append(ms, *c)
			}
		}
		if len(ms) > 0 {
			merged := domain.MergeMemberships(ms)
			s.Competitions = &merged
		}
		if inScope(s.Competitions) {
			out = append(out, s)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if !out[i].PublishedAt.Equal(out[j].PublishedAt) {
			return out[i].PublishedAt.After(out[j].PublishedAt)
		}
		return out[i].ID < out[j].ID
	})
	return out, nil
}

func (r *MemoryRepository) Count() (int, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return len(r.stories), nil
}

// UpsertArticle adds or updates an Article in the memory repository.
// This is a no-op for pure memory storage - articles are not persisted.
func (r *MemoryRepository) UpsertArticle(article domain.Article) error {
	// No-op: Memory repository doesn't persist articles
	// This exists to satisfy the domain.Repository interface
	return nil
}

// MemoryRuleRepository is an in-memory implementation of
// domain.CorrectionRuleRepository for testing and the memory backend.
type MemoryRuleRepository struct {
	mu    sync.RWMutex
	rules map[string]domain.CorrectionRule
}

// NewMemoryRuleRepository returns an empty in-memory rule repository.
func NewMemoryRuleRepository() *MemoryRuleRepository {
	return &MemoryRuleRepository{
		rules: make(map[string]domain.CorrectionRule),
	}
}

// SaveRule implements domain.CorrectionRuleRepository.SaveRule.
func (r *MemoryRuleRepository) SaveRule(rule domain.CorrectionRule) error {
	if err := rule.Validate(); err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.rules[rule.ID] = rule
	return nil
}

// ListRulesFor implements domain.ScopedRuleLister (issue #307): the global
// rules and those scoped to competition, in ID order.
func (r *MemoryRuleRepository) ListRulesFor(competition string) ([]domain.CorrectionRule, error) {
	all, err := r.ListRules()
	if err != nil {
		return nil, err
	}
	var out []domain.CorrectionRule
	for _, rule := range all {
		if rule.Competition == "" || rule.Competition == competition {
			out = append(out, rule)
		}
	}
	return out, nil
}

// ListRules implements domain.CorrectionRuleRepository.ListRules. It returns
// rules in deterministic (ID-sorted) order.
func (r *MemoryRuleRepository) ListRules() ([]domain.CorrectionRule, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()

	result := make([]domain.CorrectionRule, 0, len(r.rules))
	for _, rule := range r.rules {
		result = append(result, rule)
	}
	sort.Slice(result, func(i, j int) bool { return result[i].ID < result[j].ID })
	return result, nil
}
