// Package domain contains core domain models and interfaces.
package domain

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"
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

// Repository interface for story storage.
//
// List is the explicit full-history read: maintenance, import, audit and
// reprocessing use it. Routine clustering, ranking and publication read the
// bounded content window through ScopedStoryLister instead (issue #427).
type Repository interface {
	Upsert(story Story) (UpsertStatus, error)
	UpsertArticle(article Article) error
	List() ([]Story, error)
	Count() (int, error)
}

// CorrectionRuleRepository is the storage contract for persisted correction
// rules (AC-3b). It is implemented by the storage adapters and injected into
// the application layer; when not injected the application simply skips rule
// application (engine independence, AC-4).
type CorrectionRuleRepository interface {
	SaveRule(rule CorrectionRule) error
	ListRules() ([]CorrectionRule, error)
}

// FeedFetcher interface for fetching entries from feeds.
type FeedFetcher interface {
	Fetch(ctx context.Context, sourceID string) ([]FeedEntry, error)
}

// HTTPStatuser is an optional interface for FeedFetcher to expose HTTP status.
type HTTPStatuser interface {
	Fetch(ctx context.Context, sourceID string) ([]FeedEntry, error)
	LastHTTPStatus() int
}

// FeedEntry represents a raw item fetched from a feed source.
type FeedEntry struct {
	Title       string
	Source      string
	PublishedAt time.Time
	Summary     string
	URL         string
	GUID        string
	Teams       []string // team slugs from conf/teams.yaml (issue #263)
	// Categories are the feed item's own category/tag labels (issue #177).
	// They are classification input only and are never stored.
	Categories []string
	// Author is the feed item's byline (RSS author / dc:creator name, never
	// an email address), sanitized by SanitizeByline. Evidence input only
	// (issue #340): a named journalist is attribution.
	Author string
	// Admission is the gate's decision for this entry, set by the admission
	// gate and stored with the story (issue #337).
	Admission *AdmissionRecord
	// Competitions is the competition membership the gate resolved for this
	// entry (issue #309): source hints, accepted leagues and primary league.
	// Nil when no competition classifier is configured.
	Competitions *CompetitionMembership
	// Images are the images explicitly attached to this article that the
	// source's image policy admits (issue #320). Empty when the item has
	// none or none is eligible: the entry is ingested exactly the same.
	Images []ImageCandidate
}

// AcceptableUse captures publisher acceptable-use posture.
type AcceptableUse int

const (
	AcceptanceUnknown AcceptableUse = iota
	AcceptanceAllowed
	AcceptanceRestricted
)

func (au AcceptableUse) String() string {
	switch au {
	case AcceptanceAllowed:
		return "allowed"
	case AcceptanceRestricted:
		return "restricted"
	default:
		return "unknown"
	}
}

// FeedSource represents a configurable RSS/Atom feed source with full metadata.
type FeedSource struct {
	ID            string
	URL           string
	Publication   string
	Priority      int
	Enabled       bool
	Language      string
	Timeout       time.Duration
	License       string
	AcceptableUse AcceptableUse
	Name          string // Human-readable feed name
	Category      string // Content category (e.g., "national", "all-sports", "team-official")
	// RequiresNFLFilter is set by `verification: requires_nfl_filter`
	// (issue #177); it forces the strict admission policy.
	RequiresNFLFilter bool
	// Admission is the explicit content admission policy (issue #334,
	// `admission:`); see EffectiveAdmission. The zero value is strict.
	Admission AdmissionPolicy
	// AdmissionReason records why a dedicated policy is trusted.
	AdmissionReason string
	// PollInterval is the minimum time between two fetches (issue #175);
	// 0 fetches the source on every ingest run. See DueForPoll.
	PollInterval time.Duration
	// MaxEntries caps the items kept from one fetch, newest first (issue
	// #175); 0 keeps every item.
	MaxEntries int
	// HTTP holds the source's request header overrides (issue #328); empty
	// fields inherit the global defaults. See ResolveHTTPProfile.
	HTTP HTTPProfile
	// Images is the source's image policy (issue #320, `images:`). The zero
	// value (status unknown) makes no image eligible and no extra request.
	Images ImagePolicy
	// Logo is the source's publisher-logo policy (issue #407, `logo:`),
	// separate from Images. The zero value records no logo metadata.
	Logo LogoPolicy
	// Leagues are the competitions the source is allowed to cover (issue
	// #306, `leagues:`), resolved to league IDs of the competition registry
	// (conf/leagues.yaml). They are hints for classification, never a
	// classification. Empty when no competition registry is configured
	// (legacy single-league mode).
	Leagues []string
	// Scope says whether the publisher dedicates the endpoint to one
	// competition or mixes several (issue #310, `scope:`). Empty in legacy
	// single-league mode.
	Scope SourceScope
	// Team is the team a team feed is about (`team:`), as configured.
	Team string
	// LeaguePriority is the polling priority per league (issue #310,
	// `league_priority:`); see PriorityFor. Leagues not listed use Priority.
	LeaguePriority map[string]int
}

// DueForPoll reports whether the source should be fetched at now, given the
// time of its last fetch attempt (nil = never attempted), and otherwise
// returns when it becomes due.
func (fs FeedSource) DueForPoll(lastAttempt *time.Time, now time.Time) (bool, time.Time) {
	if fs.PollInterval <= 0 || lastAttempt == nil {
		return true, time.Time{}
	}
	next := lastAttempt.Add(fs.PollInterval)
	if now.Before(next) {
		return false, next
	}
	return true, time.Time{}
}

// Validate validates a FeedSource.
func (fs *FeedSource) Validate() error {
	if fs.ID == "" {
		return fmt.Errorf("feed source ID must not be empty")
	}
	if fs.URL == "" {
		return fmt.Errorf("feed source %s URL must not be empty", fs.ID)
	}
	// URL scheme validation
	if !strings.HasPrefix(strings.ToLower(fs.URL), "http://") &&
		!strings.HasPrefix(strings.ToLower(fs.URL), "https://") {
		return fmt.Errorf("feed source %s URL must use http or https", fs.ID)
	}
	// Timeout validation (non-negative)
	if fs.Timeout < 0 {
		return fmt.Errorf("feed source %s timeout must be >= 0", fs.ID)
	}
	// Priority validation
	if fs.Priority < 0 {
		return fmt.Errorf("feed source %s priority must be >= 0", fs.ID)
	}
	if fs.PollInterval < 0 {
		return fmt.Errorf("feed source %s poll interval must be >= 0", fs.ID)
	}
	if fs.MaxEntries < 0 {
		return fmt.Errorf("feed source %s max entries must be >= 0", fs.ID)
	}
	if err := fs.HTTP.Validate(); err != nil {
		return fmt.Errorf("feed source %s http: %w", fs.ID, err)
	}
	if err := fs.Images.Validate(); err != nil {
		return fmt.Errorf("feed source %s images: %w", fs.ID, err)
	}
	seenLeague := map[string]bool{}
	for _, l := range fs.Leagues {
		if !ValidCompetitionID(l) {
			return fmt.Errorf("feed source %s leagues: invalid competition id %q", fs.ID, l)
		}
		if seenLeague[l] {
			return fmt.Errorf("feed source %s leagues: %q is listed twice", fs.ID, l)
		}
		seenLeague[l] = true
	}
	if _, err := ParseSourceScope(string(fs.Scope)); err != nil {
		return fmt.Errorf("feed source %s: %w", fs.ID, err)
	}
	if fs.Language != "" && !ValidLanguageTag(fs.Language) {
		return fmt.Errorf("feed source %s language %q is not a BCP-47 language tag", fs.ID, fs.Language)
	}
	for l, p := range fs.LeaguePriority {
		if !seenLeague[l] {
			return fmt.Errorf("feed source %s league_priority: %q is not one of its leagues", fs.ID, l)
		}
		if p < 0 {
			return fmt.Errorf("feed source %s league_priority %s must be >= 0", fs.ID, l)
		}
	}
	if fs.Images.Allowed() && fs.AcceptableUse == AcceptanceRestricted {
		return fmt.Errorf("feed source %s images: status allowed contradicts acceptable_use restricted", fs.ID)
	}
	return nil
}

// FeedRegistry manages a collection of feed sources with runtime status tracking.
type FeedRegistry struct {
	mu      sync.RWMutex
	sources []FeedSource
	byID    map[string]*FeedSource
	status  map[string]*PollStatus
}

// PollStatus tracks runtime polling status per feed source.
type PollStatus struct {
	LastAttemptAt *time.Time
	LastError     error
	LastOK        bool
}

// NewFeedRegistry creates a registry from a slice of FeedSource.
func NewFeedRegistry(sources ...FeedSource) (*FeedRegistry, error) {
	registry := &FeedRegistry{
		sources: make([]FeedSource, 0, len(sources)),
		byID:    make(map[string]*FeedSource),
		status:  make(map[string]*PollStatus),
	}

	seenIDs := make(map[string]bool)
	for i, s := range sources {
		if err := s.Validate(); err != nil {
			return nil, fmt.Errorf("source %d (%s) invalid: %w", i+1, s.ID, err)
		}
		if seenIDs[s.ID] {
			return nil, fmt.Errorf("duplicate source ID %q", s.ID)
		}
		seenIDs[s.ID] = true

		fs := s // copy to avoid aliasing
		registry.sources = append(registry.sources, fs)
		registry.byID[s.ID] = &registry.sources[len(registry.sources)-1]
		registry.status[s.ID] = &PollStatus{}
	}

	return registry, nil
}

// All returns all sources (copy), sorted by priority (ascending), then by ID.
func (r *FeedRegistry) All() []FeedSource {
	r.mu.RLock()
	defer r.mu.RUnlock()

	result := make([]FeedSource, len(r.sources))
	copy(result, r.sources)

	// Sort by priority (ascending), then by ID for deterministic order
	for i := 0; i < len(result)-1; i++ {
		for j := i + 1; j < len(result); j++ {
			if result[i].Priority > result[j].Priority ||
				(result[i].Priority == result[j].Priority && result[i].ID > result[j].ID) {
				result[i], result[j] = result[j], result[i]
			}
		}
	}

	return result
}

// Enabled returns only enabled sources (copy), sorted by priority then ID.
func (r *FeedRegistry) Enabled() []FeedSource {
	r.mu.RLock()
	defer r.mu.RUnlock()

	var enabled []FeedSource
	for _, s := range r.sources {
		if s.Enabled {
			enabled = append(enabled, s)
		}
	}

	// Sort by priority (ascending), then by ID
	for i := 0; i < len(enabled)-1; i++ {
		for j := i + 1; j < len(enabled); j++ {
			if enabled[i].Priority > enabled[j].Priority ||
				(enabled[i].Priority == enabled[j].Priority && enabled[i].ID > enabled[j].ID) {
				enabled[i], enabled[j] = enabled[j], enabled[i]
			}
		}
	}

	return enabled
}

// Get returns a source by ID, and a boolean indicating if found.
func (r *FeedRegistry) Get(id string) (*FeedSource, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	src, ok := r.byID[id]
	return src, ok
}

// RecordStatus records the result of a poll attempt.
func (r *FeedRegistry) RecordStatus(id string, ok bool, err error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	now := time.Now().UTC()
	if ps, exists := r.status[id]; exists {
		ps.LastAttemptAt = &now
		ps.LastError = err
		ps.LastOK = ok
	}
}

// Status returns the current poll status for a source.
func (r *FeedRegistry) Status(id string) PollStatus {
	r.mu.RLock()
	defer r.mu.RUnlock()
	if ps, exists := r.status[id]; exists {
		return *ps
	}
	return PollStatus{}
}

// Validate validates all sources in the registry.
func (r *FeedRegistry) Validate() error {
	r.mu.RLock()
	defer r.mu.RUnlock()

	var err error
	for i, s := range r.sources {
		if e := s.Validate(); e != nil {
			err = fmt.Errorf("%w; source %d (%s) invalid: %v", err, i+1, s.ID, e)
		}
	}
	return err
}

// Count returns the number of sources in the registry.
func (r *FeedRegistry) Count() int {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return len(r.sources)
}

// CountEnabled returns the number of enabled sources.
func (r *FeedRegistry) CountEnabled() int {
	r.mu.RLock()
	defer r.mu.RUnlock()

	count := 0
	for _, s := range r.sources {
		if s.Enabled {
			count++
		}
	}
	return count
}

// ComputeStoryID computes a stable ID for a story based on normalized metadata.
func ComputeStoryID(title, source string, publishedAt time.Time) string {
	normalizedTitle := NormalizeTitle(title)
	sourceLower := strings.ToLower(source)
	publishedStr := publishedAt.Format(time.RFC3339)
	return fmt.Sprintf("%s|%s|%s", normalizedTitle, sourceLower, publishedStr)
}

// untitledStoryIDPrefix marks the title part of a story ID derived from the
// feed identity instead of a (missing) title (issue #484).
const untitledStoryIDPrefix = "untitled:"

// ComputeEntryStoryID is ComputeStoryID for a feed item: a titled item gets
// exactly ComputeStoryID's ID. An item whose title normalizes to empty
// (feeds publish titleless video items) would get the bare
// "|source|published" ID, which any other titleless item of the source
// published at the same second shares (issue #484), so its title part is the
// item's feed identity instead — the GUID, else the canonical URL, the same
// discriminator as DedupeKey — and distinct items never share an ID. With
// neither a title, a GUID nor a URL it falls back to ComputeStoryID.
func ComputeEntryStoryID(title, source, guid, url string, publishedAt time.Time) string {
	if NormalizeTitle(title) != "" {
		return ComputeStoryID(title, source, publishedAt)
	}
	identity := strings.TrimSpace(guid)
	if identity == "" {
		identity = CanonicalURLEntry(url)
	}
	if identity == "" {
		return ComputeStoryID(title, source, publishedAt)
	}
	return ComputeStoryID(untitledStoryIDPrefix+identity, source, publishedAt)
}

// DedupeKey computes a stable deduplication key for a story.
// Priority: normalized GUID (when non-empty and valid); otherwise normalized canonical URL.
func DedupeKey(sourceID, guid, url string) string {
	if guid != "" && strings.TrimSpace(guid) != "" {
		// Use GUID when present
		return NormalizeSourceID(sourceID) + "|" + strings.TrimSpace(guid)
	}
	// Fall back to canonical URL
	return NormalizeSourceID(sourceID) + "|" + CanonicalURLEntry(url)
}

// Canonicalize creates a canonical Story from a FeedEntry.
// FirstSeenAt is set by the Repository on first insertion; callers should leave it zero.
// Teams are copied from entry.Teams; the app layer re-extracts them with the
// registry loaded from conf/teams.yaml.
// A description-less entry (empty summary) falls back to the sanitized title so a single
// malformed feed item cannot poison later snapshot exports (#122).
func (s Story) Canonicalize(entry FeedEntry) Story {
	// Start with a base canonical story
	summary := SanitizeHTML(entry.Summary, 1024)
	if strings.TrimSpace(summary) == "" {
		// Fallback: derive a deterministic summary from the title when the feed
		// item carries neither description nor content.
		summary = SanitizeHTML(entry.Title, 1024)
	}

	story := Story{
		ID:           ComputeEntryStoryID(entry.Title, entry.Source, entry.GUID, entry.URL, entry.PublishedAt),
		Title:        NormalizeTitle(entry.Title),
		DisplayTitle: DisplayNormalizeTitle(entry.Title),
		Source:       NormalizeSourceID(entry.Source),
		PublishedAt:  NormalizeTimestamp(entry.PublishedAt),
		Summary:      summary,
		URL:          CanonicalURLEntry(entry.URL),
		GUID:         strings.TrimSpace(entry.GUID),
		CanonicalURL: CanonicalURLEntry(entry.URL),
		DedupeKey:    DedupeKey(entry.Source, entry.GUID, entry.URL),
		Author:       SanitizeByline(entry.Author),
		Images:       SanitizeStoredImages(entry.Images),
	}

	if entry.Admission != nil {
		rec := *entry.Admission
		story.Admission = &rec
	}
	if entry.Competitions != nil {
		m := *entry.Competitions
		story.Competitions = &m
	}

	// Defensive copy: ensure we don't alias the entry's backing array
	if len(entry.Teams) > 0 {
		story.Teams = append([]string(nil), entry.Teams...)
	}

	return story
}

// MeaningfulFieldsChanged returns true if some meaningful fields changed.
// Compares title, display title, summary, canonical URL, publishedAt, GUID, and
// teams/people/tags (order-insensitive) and image metadata (issue #321).
// Ignores FirstSeenAt, UpdatedAt, and ID (identity fields).
func (s Story) MeaningfulFieldsChanged(other Story) bool {
	if s.Title != other.Title {
		return true
	}
	// Display casing is a meaningful (display) field: re-ingestion that only
	// restores original casing counts as an update (issue #201, AC-3). We compare
	// the fallback-aware Display() values so that an empty DisplayTitle (which
	// falls back to Title) is treated equal to a DisplayTitle set to the same
	// normalized Title — this keeps unchanged-detection stable across the
	// storage layer's column-vs-JSON hydration.
	if s.Display() != other.Display() {
		return true
	}
	if s.Summary != other.Summary {
		return true
	}
	if s.CanonicalURL != other.CanonicalURL {
		return true
	}
	if !s.PublishedAt.Equal(other.PublishedAt) {
		return true
	}
	if s.GUID != other.GUID {
		return true
	}
	if !sliceEqual(s.Teams, other.Teams) {
		return true
	}
	if !entityRefsEqual(s.People, other.People) || !entityRefsEqual(s.Tags, other.Tags) {
		return true
	}
	// Image metadata (issue #321): an image-only change is an update.
	if !ImagesEqual(s.Images, other.Images) {
		return true
	}
	// Competition membership (issue #306).
	if !membershipEqual(s.Competitions, other.Competitions) {
		return true
	}
	return false
}

// membershipEqual compares optional memberships; nil equals a zero one.
func membershipEqual(a, b *CompetitionMembership) bool {
	var za, zb CompetitionMembership
	if a != nil {
		za = *a
	}
	if b != nil {
		zb = *b
	}
	return za.Equal(zb)
}

func sliceEqual(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	if len(a) == 0 {
		return true
	}
	set := make(map[string]bool, len(a))
	for _, v := range a {
		set[v] = true
	}
	for _, v := range b {
		if !set[v] {
			return false
		}
	}
	return true
}

// IsEqual checks if two stories are the same by ID.
func (s Story) IsEqual(other Story) bool {
	return s.ID == other.ID
}

// RepositoryError represents an error from the repository.
type RepositoryError struct {
	Message string
}

func (e RepositoryError) Error() string {
	return "repository: " + e.Message
}

func (e RepositoryError) Unwrap() error {
	return nil
}
