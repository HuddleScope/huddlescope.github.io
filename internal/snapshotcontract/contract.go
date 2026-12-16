// Package snapshotcontract defines the presentation-independent JSON
// snapshot contract (issue #450 / SNAP-01): the normalized datasets that
// separate the Go news engine from the website. Turso remains the durable
// source of truth; an immutable, versioned, JSON-only projection is the
// interchange format. The contract is JSON exclusively — no Markdown, front
// matter, HTML, RSS, Hugo page definitions, binary database dumps, images or
// executable files ever appear inside a snapshot archive.
//
// The types below mirror schema/snapshot/v1 exactly and exist so the
// fixtures, the generator (SNAP-05) and the consumers (SNAP-07) agree on
// one field-level definition. See docs/adr/0001-json-snapshot-contract.md.
package snapshotcontract

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"sort"
	"strings"
)

// SchemaVersion is the pinned contract version. A consumer rejects any
// other value instead of silently producing a partial site.
const SchemaVersion = "1"

// ManifestFile is one archived member: relative path, size in bytes and the
// lowercase hex SHA-256 of its exact bytes.
type ManifestFile struct {
	Path   string `json:"path"`
	Size   int    `json:"size"`
	SHA256 string `json:"sha256"`
}

// Manifest is manifest.json: the self-describing header of a snapshot.
type Manifest struct {
	SchemaVersion          string            `json:"schemaVersion"`
	GenerationID           string            `json:"generationId"`
	GeneratedAt            string            `json:"generatedAt"`
	DataAsOf               string            `json:"dataAsOf"`
	LastSuccessfulIngestAt string            `json:"lastSuccessfulIngestAt"`
	ExpiresAt              string            `json:"expiresAt"`
	StateRevision          string            `json:"stateRevision"`
	Rules                  map[string]string `json:"rules,omitempty"`
	Counts                 map[string]int    `json:"counts"`
	EmptyReason            string            `json:"emptyReason,omitempty"`
	Files                  []ManifestFile    `json:"files"`
}

// Article is one stored publisher article (articles.json). Articles are
// stored once and never duplicated; stories reference them by ID.
type Article struct {
	ID          string `json:"id"`
	SourceID    string `json:"sourceId"`
	URL         string `json:"url"`
	Title       string `json:"title"`
	Summary     string `json:"summary"`
	PublishedAt string `json:"publishedAt"`
	UpdatedAt   string `json:"updatedAt,omitempty"`
}

// Articles is articles.json.
type Articles struct {
	Articles []Article `json:"articles"`
}

// Story is one deduplicated, admitted story (stories.json). IDs are stable
// across regenerations for the same underlying reporting.
type Story struct {
	ID               string   `json:"id"`
	Headline         string   `json:"headline"`
	Summary          string   `json:"summary,omitempty"`
	FirstPublishedAt string   `json:"firstPublishedAt"`
	LastPublishedAt  string   `json:"lastPublishedAt"`
	ArticleIDs       []string `json:"articleIds"`
	CompetitionID    string   `json:"competitionId"`
	TeamIDs          []string `json:"teamIds,omitempty"`
	EntityIDs        []string `json:"entityIds,omitempty"`
	Evidence         string   `json:"evidence"`
	// CorrectedAt is set when the story was corrected; the correction
	// never creates a second identity.
	CorrectedAt string `json:"correctedAt,omitempty"`
	// Image is the story's representative image (issue #321/#322), carried
	// so a read-only publication consumer can render the page exactly as the
	// producer did (issue #457 / SNAP-08). It is optional: a story without an
	// eligible image has no image field.
	Image *StoryImage `json:"image,omitempty"`
	// Status is the story page's publication status (issue #456): archived
	// and closed pages reference stories outside the current window, so the
	// status must travel with the state or the consumer would render them as
	// active. Optional: absent means active.
	Status string `json:"status,omitempty"`
	// Aliases are the story page's alternative slugs (issue #345): the slugs
	// that lost a collision and resolve to this page. Optional: no aliases.
	Aliases []string `json:"aliases,omitempty"`
}

// StoryImage is the committed representative image of a story (issue #457 /
// SNAP-08). The shape mirrors domain.StoryImage: the presentation contract
// travels with the state document so publication never re-derives, fetches
// or re-decides anything.
type StoryImage struct {
	URL             string   `json:"url"`
	Width           int      `json:"width,omitempty"`
	Height          int      `json:"height,omitempty"`
	Credit          string   `json:"credit,omitempty"`
	License         string   `json:"license,omitempty"`
	Attribution     string   `json:"attribution"`
	Transformations []string `json:"transformations,omitempty"`
	SourceID        string   `json:"sourceId"`
	SourceName      string   `json:"sourceName"`
	ArticleURL      string   `json:"articleUrl"`
	Provenance      string   `json:"provenance"`
	// Delivery is "local" (prepared variants, which the archive carries as
	// media members) or "remote" (the publisher URL, embedded with the
	// publisher's permission). Empty only for legacy artifacts; never shown.
	Delivery string         `json:"delivery,omitempty"`
	Variants []ImageVariant `json:"variants,omitempty"`
}

// ImageVariant is one prepared responsive copy of a story image. Path is
// content-addressed (media/<sha256 prefix>.<ext>) and matches the archive
// member that carries the bytes.
type ImageVariant struct {
	Path     string `json:"path"`
	Width    int    `json:"width"`
	Height   int    `json:"height"`
	Bytes    int64  `json:"bytes"`
	MIMEType string `json:"mimeType"`
}

// Stories is stories.json.
type Stories struct {
	Stories []Story `json:"stories"`
}

// RankComponent is one scoring component of a ranked story.
type RankComponent struct {
	Freshness float64 `json:"freshness"`
	Momentum  float64 `json:"momentum"`
	Diversity float64 `json:"diversity"`
}

// RankedStory is one ranking row (rankings.json). Ranking stays in Go; the
// snapshot only carries the scores, never card layout or paging.
type RankedStory struct {
	StoryID    string        `json:"storyId"`
	Rank       int           `json:"rank"`
	Score      float64       `json:"score"`
	Components RankComponent `json:"components"`
	Trend      string        `json:"trend,omitempty"`
}

// Rankings is rankings.json.
type Rankings struct {
	DataAsOf string        `json:"dataAsOf"`
	Rankings []RankedStory `json:"rankings"`
}

// Competition is one league section (competitions.json).
type Competition struct {
	ID              string `json:"id"`
	Name            string `json:"name"`
	LastPublishedAt string `json:"lastPublishedAt,omitempty"`
}

// Competitions is competitions.json.
type Competitions struct {
	Competitions []Competition `json:"competitions"`
}

// Team is one team of the registry (teams.json).
type Team struct {
	Slug          string `json:"slug"`
	Name          string `json:"name"`
	ShortName     string `json:"shortName"`
	Abbreviation  string `json:"abbreviation"`
	CompetitionID string `json:"competitionId"`
	Conference    string `json:"conference,omitempty"`
	Division      string `json:"division,omitempty"`
	// Aliases carries the alternative names of conf/teams/ (issue #564);
	// the team directory search reads them from the rendered pages.
	Aliases []string `json:"aliases,omitempty"`
	Website string   `json:"website,omitempty"`
}

// Teams is teams.json.
type Teams struct {
	Teams []Team `json:"teams"`
}

// Person is one published person (entities.json).
type Person struct {
	Slug     string `json:"slug"`
	Name     string `json:"name"`
	Kind     string `json:"kind"`
	Registry bool   `json:"registry"`
}

// Tag is one published topic tag (entities.json).
type Tag struct {
	Slug string `json:"slug"`
	Name string `json:"name"`
}

// Entities is entities.json.
type Entities struct {
	People []Person `json:"people"`
	Tags   []Tag    `json:"tags"`
}

// Source is one configured feed source (sources.json).
type Source struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Publication string `json:"publication,omitempty"`
	URL         string `json:"url"`
	// Logo is the bounded logo metadata the feed last declared (issue #407),
	// carried only when the feed reported one and the publisher policy lets
	// the published site show it. Optional and additive: artifacts without
	// it stay valid, and consumers render the source without a logo.
	Logo *SourceLogo `json:"logo,omitempty"`
}

// SourceLogo is one publisher logo reference (issue #407): a bounded,
// content-free pointer, never image bytes.
type SourceLogo struct {
	URL    string `json:"url"`
	Width  int    `json:"width,omitempty"`
	Height int    `json:"height,omitempty"`
}

// Sources is sources.json.
type Sources struct {
	Sources []Source `json:"sources"`
}

// FeedStatuses are the feed-health.json status values of the v1 schema
// (schema/snapshot/v1/feed-health.schema.json).
var FeedStatuses = []string{"ok", "stale", "error", "disabled"}

// LegacyFeedStatusFailing is the out-of-schema status producers wrote for a
// failed source before the fix of publish-site run 48582682047. Readers
// accept it as "error" so the artifacts already published stay readable
// during their 14-day GHCR retention; producers never write it. It can be
// removed once no artifact older than 2026-12-10 remains.
const LegacyFeedStatusFailing = "failing"

// ValidFeedStatus reports whether a committed feed-health status is
// readable: a schema value or the legacy "failing".
func ValidFeedStatus(status string) bool {
	if status == LegacyFeedStatusFailing {
		return true
	}
	for _, s := range FeedStatuses {
		if status == s {
			return true
		}
	}
	return false
}

// FeedHealth is one source's health row (feed-health.json).
type FeedHealth struct {
	SourceID    string `json:"sourceId"`
	LastFetchAt string `json:"lastFetchAt,omitempty"`
	Status      string `json:"status"`
	Items       int    `json:"items"`
	LastError   string `json:"lastError,omitempty"`
}

// FeedHealthFile is feed-health.json.
type FeedHealthFile struct {
	GeneratedAt string       `json:"generatedAt"`
	Sources     []FeedHealth `json:"sources"`
}

// Heartbeat is heartbeat.json.
type Heartbeat struct {
	GeneratedAt            string `json:"generatedAt"`
	LastSuccessfulIngestAt string `json:"lastSuccessfulIngestAt"`
	DataAsOf               string `json:"dataAsOf"`
	Stories                int    `json:"stories"`
	Articles               int    `json:"articles"`
}

// Checksum returns the size and the lowercase hex SHA-256 of data.
func Checksum(data []byte) (int, string) {
	sum := sha256.Sum256(data)
	return len(data), hex.EncodeToString(sum[:])
}

// GenerationID derives the deterministic logical content identity of a
// snapshot: the first 32 hex characters of the SHA-256 over the file list,
// each member as one "path size sha256\n" line, sorted by path. The
// manifest is never part of its own derivation, so the identity is
// non-circular: the same dataset always yields the same generation ID,
// independently of when or where it was generated.
func GenerationID(files []ManifestFile) string {
	sorted := make([]ManifestFile, len(files))
	copy(sorted, files)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].Path < sorted[j].Path })
	var b strings.Builder
	for _, f := range sorted {
		fmt.Fprintf(&b, "%s %d %s\n", f.Path, f.Size, f.SHA256)
	}
	sum := sha256.Sum256([]byte(b.String()))
	return hex.EncodeToString(sum[:])[:32]
}
