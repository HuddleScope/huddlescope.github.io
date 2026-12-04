package domain

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// UpsertStatus represents the result of an upsert operation.
type UpsertStatus int

const (
	UpsertCreated UpsertStatus = iota
	UpsertUpdated
	UpsertUnchanged
)

func (s UpsertStatus) String() string {
	switch s {
	case UpsertCreated:
		return "created"
	case UpsertUpdated:
		return "updated"
	case UpsertUnchanged:
		return "unchanged"
	default:
		return fmt.Sprintf("unknown(%d)", s)
	}
}

// Story represents a single story in the system.
type Story struct {
	ID           string
	Title        string
	DisplayTitle string // original feed casing for display; empty falls back to Title (#201)
	Source       string
	PublishedAt  time.Time
	Summary      string
	URL          string
	ArticleData  []Article // full article data for articles in this story (HS-064)
	ArticleIDs   []string  // IDs of articles in this story group (HS-010)
	Headline     string    // normalized headline for the story (HS-010)
	GUID         string
	CanonicalURL string
	DedupeKey    string
	// Structured entities (issue #263 / NEWS-02). Teams are slugs from the
	// external conf/teams.yaml registry; People and Tags are produced
	// dynamically by extraction (NEWS-03 / NEWS-04).
	Teams []string
	// TeamsAttributed marks Teams as the complete current attribution of
	// this story's stored text (issue #343). Storage then replaces the
	// stored teams instead of unioning them, so a team an earlier ruleset
	// attached and the current rules drop (a contextual opponent) does not
	// survive every later upsert. Not persisted.
	TeamsAttributed bool
	People          []EntityRef
	Tags            []EntityRef
	FirstSeenAt     time.Time
	UpdatedAt       time.Time
	// JoinReasons records per-article join decisions (AC-3a). Persisted as
	// "joinReasons" in the story JSON; old payloads without the key unmarshal
	// to an empty slice (backward compatible).
	JoinReasons []JoinDecision
	// Author is the feed byline (issue #340), evidence input only.
	// Persisted as "author" (omitted when empty); older rows have none.
	Author string
	// Admission is the versioned admission outcome recorded at ingest
	// (issue #337): ruleset, policy, decision, reason codes and bounded feed
	// categories, so a later reclassification sees the gate's evidence.
	// Persisted as "admission"; nil for rows stored before it existed.
	Admission *AdmissionRecord
	// Images are the images the source's policy admitted for this entry at
	// ingest (issue #321): bounded metadata only, never image bytes.
	// Persisted as "images" (omitted when empty); older rows have none.
	// Export re-checks them against the current policy.
	Images []ImageCandidate
	// ImagesAuthoritative marks Images as the complete current image set of
	// this entry, so storage replaces the stored images even when Images is
	// empty (the source's policy no longer allows images). Otherwise an
	// empty Images keeps the stored ones (a transient miss). Not persisted.
	ImagesAuthoritative bool
	// Competitions is the story's competition membership (issue #306):
	// source hints, classified competitions, the primary competition and
	// the related ones. One story can concern several competitions; it is
	// never duplicated per competition. Persisted as "competitions"
	// (omitted when nil); older rows have none.
	Competitions *CompetitionMembership
}

// Display returns the display headline for the story: the original feed
// casing (DisplayTitle) when set, otherwise the normalized Title (#201). This
// is the single fallback point every display surface uses.
func (s Story) Display() string {
	if d := strings.TrimSpace(s.DisplayTitle); d != "" {
		return s.DisplayTitle
	}
	return s.Title
}

// MarshalJSON implements json.Marshaler for Story.
// Note: articleData is deprecated for persistence; populated by storage layer
func (s Story) MarshalJSON() ([]byte, error) {
	return json.Marshal(struct {
		ID           string                 `json:"id"`
		Title        string                 `json:"title"`
		DisplayTitle string                 `json:"displayTitle"`
		Source       string                 `json:"source"`
		PublishedAt  string                 `json:"publishedAt"`
		Summary      string                 `json:"summary"`
		URL          string                 `json:"url"`
		ArticleIDs   []string               `json:"articleIDs"`
		Headline     string                 `json:"headline"`
		GUID         string                 `json:"guid"`
		CanonicalURL string                 `json:"canonicalURL"`
		DedupeKey    string                 `json:"dedupeKey"`
		Teams        []string               `json:"teams"`
		People       []EntityRef            `json:"people"`
		Tags         []EntityRef            `json:"tags"`
		FirstSeenAt  string                 `json:"firstSeenAt"`
		UpdatedAt    string                 `json:"updatedAt"`
		JoinReasons  []JoinDecision         `json:"joinReasons"`
		Admission    *AdmissionRecord       `json:"admission,omitempty"`
		Author       string                 `json:"author,omitempty"`
		Images       []ImageCandidate       `json:"images,omitempty"`
		Competitions *CompetitionMembership `json:"competitions,omitempty"`
	}{
		ID:           s.ID,
		Title:        s.Title,
		DisplayTitle: s.DisplayTitle,
		Source:       s.Source,
		PublishedAt:  s.PublishedAt.Format(time.RFC3339),
		Summary:      s.Summary,
		URL:          s.URL,
		ArticleIDs:   s.ArticleIDs,
		Headline:     s.Headline,
		GUID:         s.GUID,
		CanonicalURL: s.CanonicalURL,
		DedupeKey:    s.DedupeKey,
		Teams:        s.Teams,
		People:       s.People,
		Tags:         s.Tags,
		FirstSeenAt:  s.FirstSeenAt.Format(time.RFC3339),
		UpdatedAt:    s.UpdatedAt.Format(time.RFC3339),
		JoinReasons:  s.JoinReasons,
		Admission:    s.Admission,
		Author:       s.Author,
		Images:       s.Images,
		Competitions: s.Competitions,
	})
}

// UnmarshalJSON implements json.Unmarshaler for Story.
// Supports both old format (articleIDs) and new format (articleData) for backward compatibility.
func (s *Story) UnmarshalJSON(data []byte) error {
	var tmp struct {
		ID           string      `json:"id"`
		Title        string      `json:"title"`
		DisplayTitle string      `json:"displayTitle"`
		Source       string      `json:"source"`
		PublishedAt  string      `json:"publishedAt"`
		Summary      string      `json:"summary"`
		URL          string      `json:"url"`
		ArticleData  []Article   `json:"articleData"`
		ArticleIDs   []string    `json:"articleIDs"`
		Headline     string      `json:"headline"`
		GUID         string      `json:"guid"`
		CanonicalURL string      `json:"canonicalURL"`
		DedupeKey    string      `json:"dedupeKey"`
		Teams        []string    `json:"teams"`
		People       []EntityRef `json:"people"`
		Tags         []EntityRef `json:"tags"`
		// Entities is the legacy (pre-#263) key. In production it only ever
		// held team slugs, so it is read into Teams.
		Entities     []string               `json:"entities"`
		FirstSeenAt  string                 `json:"firstSeenAt"`
		UpdatedAt    string                 `json:"updatedAt"`
		JoinReasons  []JoinDecision         `json:"joinReasons"`
		Admission    *AdmissionRecord       `json:"admission"`
		Author       string                 `json:"author"`
		Images       []ImageCandidate       `json:"images"`
		Competitions *CompetitionMembership `json:"competitions"`
	}
	if err := json.Unmarshal(data, &tmp); err != nil {
		return err
	}
	s.ID = tmp.ID
	s.Title = tmp.Title
	s.DisplayTitle = tmp.DisplayTitle
	s.Source = tmp.Source
	t, err := time.Parse(time.RFC3339, tmp.PublishedAt)
	if err != nil {
		return err
	}
	s.PublishedAt = t
	s.Summary = tmp.Summary
	s.URL = tmp.URL
	s.ArticleData = tmp.ArticleData
	s.ArticleIDs = tmp.ArticleIDs
	s.Headline = tmp.Headline
	s.GUID = tmp.GUID
	s.CanonicalURL = tmp.CanonicalURL
	s.DedupeKey = tmp.DedupeKey
	s.Teams = tmp.Teams
	if len(tmp.Entities) > 0 {
		s.Teams = MergeTeamSlugs(tmp.Teams, tmp.Entities)
	}
	s.People = tmp.People
	s.Tags = tmp.Tags
	t2, err := time.Parse(time.RFC3339, tmp.FirstSeenAt)
	if err != nil {
		return err
	}
	s.FirstSeenAt = t2
	t3, err := time.Parse(time.RFC3339, tmp.UpdatedAt)
	if err != nil {
		return err
	}
	s.UpdatedAt = t3
	// JoinReasons is optional; old payloads omit the key and unmarshal to nil.
	s.JoinReasons = tmp.JoinReasons
	s.Admission = tmp.Admission
	s.Author = SanitizeByline(tmp.Author)
	// Images are optional; rows stored before issue #321 have none. Stored
	// metadata is bounded again on read.
	s.Images = SanitizeStoredImages(tmp.Images)
	// Competitions are optional; rows stored before issue #306 have none.
	s.Competitions = nil
	if tmp.Competitions != nil && !tmp.Competitions.IsZero() {
		s.Competitions = tmp.Competitions
	}
	return nil
}
