// Package domain defines the exported snapshot contract for Hugo.
package domain

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"sort"
	"strings"
	"time"
)

// SnapshotVersion is the current version of the export format. Version 2
// (issue #263) adds per-story teams, people and tags.
const SnapshotVersion = "2"

// LegacySnapshotVersion is the previous format, still accepted so that
// artifacts produced before the upgrade can be validated and restored.
const LegacySnapshotVersion = "1"

// Snapshot represents a deterministic, versioned export of stories and metadata.
type Snapshot struct {
	Version     string            `json:"version"`
	GeneratedAt string            `json:"generatedAt"`
	Stories     []SnapshotStory   `json:"stories"`
	Latest      []SnapshotArticle `json:"latest"`
	Teams       []SnapshotTeam    `json:"teams"`
	// People and Tags index every person and topic used by the stories
	// (issue #265), so the site can create their pages; TagCloud ranks what
	// is being talked about now. All omitempty: a snapshot without them
	// marshals exactly as before (content hash stability).
	People   []EntityRef `json:"people,omitempty"`
	Tags     []EntityRef `json:"tags,omitempty"`
	TagCloud []CloudTag  `json:"tagCloud,omitempty"`
	// Leagues are the league-specific rankings and latest-news lists
	// (issue #311, see Scorer.LeagueSections). omitempty: a snapshot whose
	// stories carry no competition membership marshals as before.
	Leagues []SnapshotLeague `json:"leagues,omitempty"`
	// Competitions is the competitions index of the site sections (issue
	// #313): labels, routes, states and counts of every competition of
	// conf/leagues.yaml. omitempty: a snapshot built without a competition
	// registry marshals as before.
	Competitions []SnapshotCompetition `json:"competitions,omitempty"`
	// StoryPages projects every eligible story's detail page (issue #456 /
	// SNAP-07), in story-ID order. The Hugo stories content adapter renders
	// the site's story pages from this projection. omitempty: a snapshot
	// produced before the upgrade marshals byte-identically.
	StoryPages []SnapshotStoryPage `json:"storyPages,omitempty"`
}

// SnapshotStory is a canonical representation of a story for the homepage.
type SnapshotStory struct {
	ID               string  `json:"id"`
	Title            string  `json:"title"`
	Summary          string  `json:"summary"`
	FirstPublishedAt string  `json:"firstPublishedAt"`
	LastPublishedAt  string  `json:"lastPublishedAt"`
	Score            float64 `json:"score"`
	// ScoreBase and RankingReasons explain a homepage diversity adjustment
	// (issue #28, Scorer.Diversify): the story's own score before it was
	// lowered for repeating a topic or outlet already ranked higher, and the
	// reason codes. omitempty: an unadjusted story marshals as before.
	ScoreBase      float64  `json:"scoreBase,omitempty"`
	RankingReasons []string `json:"rankingReasons,omitempty"`
	// ContentType is the editorial content type whose multiplier shaped
	// Score (issue #131, e.g. "betting_promo" or "roster_move"). omitempty:
	// ordinary content marshals as before.
	ContentType string `json:"contentType,omitempty"`
	// Trend is the story's movement in the homepage ranking since earlier
	// exports (issue #29): rising, falling or stable, set only when enough
	// recent earlier rankings exist. TrendDelta is the positions gained
	// (negative: lost) and TrendObservations the earlier rankings compared.
	// omitempty: a story without a trend marshals as before.
	Trend             Trend         `json:"trend,omitempty"`
	TrendDelta        int           `json:"trendDelta,omitempty"`
	TrendObservations int           `json:"trendObservations,omitempty"`
	EvidenceLevel     EvidenceLevel `json:"evidenceLevel"`
	// EvidenceLevelCSS is the string representation for Hugo template use
	// (CSS classes, data attributes). Hugo unmarshals EvidenceLevel back to
	// an int, so we provide a dedicated string field for template comparisons.
	EvidenceLevelCSS string `json:"evidenceLevelCSS,omitempty"`
	// Evidence detail (issue #340): the stable reason codes, the ruleset
	// version and the attribution provenance behind EvidenceLevel. All
	// omitempty: older exports without them still load and validate.
	EvidenceReasons     []string              `json:"evidenceReasons,omitempty"`
	EvidenceRuleset     string                `json:"evidenceRuleset,omitempty"`
	EvidenceAttribution []EvidenceAttribution `json:"evidenceAttribution,omitempty"`
	// Story-level evidence diagnostics (issue #341): per-claim states and
	// the distinct report and origin counts. Codes and counts only, never
	// article text. omitempty: older exports still load and validate.
	EvidenceClaims  []ClaimEvidence `json:"evidenceClaims,omitempty"`
	EvidenceReports int             `json:"evidenceReports,omitempty"`
	EvidenceOrigins int             `json:"evidenceOrigins,omitempty"`
	Publishers      []PublisherRef  `json:"publishers"`
	// Structured entities (issue #263): team slugs from conf/teams.yaml and
	// dynamically extracted people and tags, unioned across the story's
	// articles. omitempty keeps a story without entities byte-identical to
	// the v1 format, so the content hash (archive snapshotId) of artifacts
	// produced before the upgrade still validates.
	Teams  []string    `json:"teams,omitempty"`
	People []EntityRef `json:"people,omitempty"`
	Tags   []EntityRef `json:"tags,omitempty"`
	// Image is the story's representative image (issue #321), selected
	// from its own articles under the publishers' image policies, with its
	// credit and the article it belongs to. omitempty: a story without an
	// eligible image, and every snapshot produced before it, marshals as
	// before (content hash stability).
	Image *StoryImage `json:"image,omitempty"`
	// StoryPath is the site-relative path of the story's detail page
	// (issue #345), "/stories/<slug>/" without the Hugo base path, resolved
	// from the same groups the story pages are published from
	// (StoryPageRefs). Empty when the export publishes no page for the
	// story (or lost a slug collision) and in snapshots produced before
	// it: the homepage then links to an original article. omitempty keeps
	// older snapshots byte-identical (content hash stability).
	StoryPath string `json:"storyPath,omitempty"`
	// Leagues are the competitions the story concerns (issue #311): its
	// primary league first, then the related ones. A cross-league story
	// (a CFL-to-NFL transaction) is one story listed in every league
	// section it concerns. omitempty: a story without competition
	// membership marshals as before.
	Leagues []string `json:"leagues,omitempty"`
}

// SnapshotStoryPage is the story-page projection of a snapshot story
// (issue #456 / SNAP-07): the detail-page identity and presentation the Hugo
// stories content adapter renders from, so the site builds its story pages
// from the snapshot alone, with no Markdown workspace.
//
// It is deliberately kept separate from the story card (SnapshotStory): the
// card export must never carry other articles' headlines (the page-level
// article listing belongs to the page, not to the homepage), so the two
// projections have different visibility rules.
//
// The projection is derived from the same committed state the story page
// builder publishes from — StoryPageRefs for the page identity and
// PublisherArticleList for the article listing — never from a second
// derivation.
type SnapshotStoryPage struct {
	// StoryID is the story this page projects (SnapshotStory.ID).
	StoryID string `json:"storyId"`
	// Slug is the page slug: the file name and URL segment the page is
	// published under.
	Slug string `json:"slug"`
	// PageKey is the stable identity of the page: the representative article
	// identity (title, source, published time) the feed uses as GUID.
	PageKey string `json:"pageKey"`
	// Status is the story lifecycle state ("archived", "closed"); empty means
	// active, the state the page renders without a banner.
	Status string `json:"status,omitempty"`
	// Aliases are the slugs of the story identities merged into this one
	// (the redirect set of the page), in merge order.
	Aliases []string `json:"aliases,omitempty"`
	// FirstSeenAt is the generation time the page projection was built at
	// (the export's as-of), RFC3339 UTC.
	FirstSeenAt string `json:"firstSeenAt,omitempty"`
	// Title is the page headline: the display headline the page renders
	// (issue #201), the same title the story card carries.
	Title string `json:"title"`
	// Description is the page description the page publisher writes: the
	// story headline, the meta description and the intro shown when the
	// page has no article listing.
	Description string `json:"description,omitempty"`
	// Canonical is the page's canonical path ("/stories/<slug>/"), the URL
	// the page declares as itself and the link the homepage cards follow.
	Canonical string `json:"canonical"`
	// Teams, Leagues, People and Tags are the coverage terms of the page:
	// registry-confirmed team slugs, competition slugs, and person and tag
	// slugs (issue #32), in the union order the page publisher writes.
	Teams   []string `json:"teams,omitempty"`
	Leagues []string `json:"leagues,omitempty"`
	People  []string `json:"people,omitempty"`
	Tags    []string `json:"tags,omitempty"`
	// Evidence is the evidence state of the story ("confirmed",
	// "corroborated", "reported", "unverified", "unknown"), the state the
	// page badge renders; EvidenceReasons are the rules that produced it.
	Evidence        string   `json:"evidence,omitempty"`
	EvidenceReasons []string `json:"evidenceReasons,omitempty"`
	// FirstPublishedAt and LastPublishedAt are the first and last
	// publication times of the story, capped at the generation time
	// (issue #446), RFC3339 UTC.
	FirstPublishedAt string `json:"firstPublishedAt,omitempty"`
	LastPublishedAt  string `json:"lastPublishedAt,omitempty"`
	// Image is the page's representative image (issue #321): the same image
	// the story card shows, selected from the story's own articles.
	Image *StoryImage `json:"image,omitempty"`
	// Articles is the story's chronological, metadata-only article listing
	// (the coverage list of the page), the shared PublisherArticleList.
	Articles []SnapshotPublisherArticle `json:"articles,omitempty"`
}

// SnapshotPublisherArticle is the metadata-only representation of one source
// article of a story page (issue #456). It intentionally omits article body
// text: the site links to and credits the original publishers, it never
// reproduces their reporting. The one sanctioned exception is Excerpt (issue
// #512): the short, sanitized, word-boundary-truncated description the
// publisher's own feed carried — never the article body.
type SnapshotPublisherArticle struct {
	SourceID    string `json:"sourceId"`
	SourceName  string `json:"sourceName"`
	URL         string `json:"url"`
	Title       string `json:"title"`
	PublishedAt string `json:"publishedAt"`
	// Excerpt is the article's short attributed excerpt (issue #512), empty
	// when the feed carried no usable description (missing-field
	// compatibility: pages without excerpts render without the section).
	Excerpt string `json:"excerpt,omitempty"`
}

// PrimaryLeague returns the league the story is mainly about, or "".
func (story SnapshotStory) PrimaryLeague() string {
	if len(story.Leagues) == 0 {
		return ""
	}
	return story.Leagues[0]
}

// SnapshotArticle represents a single article (no body, no full content).
type SnapshotArticle struct {
	SourceID    string `json:"source_id"`
	SourceName  string `json:"source_name"`
	Title       string `json:"title"`
	URL         string `json:"url"`
	PublishedAt string `json:"published_at"`
}

// SnapshotTeam represents a team with minimal metadata.
type SnapshotTeam struct {
	Slug         string `json:"slug"`
	Name         string `json:"name"`
	ShortName    string `json:"short_name"`
	Abbreviation string `json:"abbreviation"`
	// Aliases carries the alternative names of conf/teams/ (issue #564),
	// sorted and deduplicated, so the rendered team directory can search
	// "stampeders" or "b c lions". omitempty: a team without aliases
	// marshals byte-identically to the v1 format (content hash).
	Aliases []string `json:"aliases,omitempty"`
	// Division (issue #266) groups the /teams/ index. omitempty keeps a team
	// without division byte-identical to the v1 format (content hash).
	Division string `json:"division,omitempty"`
	// League, Conference and DivisionID place the team in its league
	// section (issue #313): the league it plays in and the conference and
	// division IDs of conf/leagues.yaml. omitempty: a team without them
	// (single-league legacy mode) marshals as before.
	League     string `json:"league,omitempty"`
	Conference string `json:"conference,omitempty"`
	DivisionID string `json:"divisionId,omitempty"`
	// Website is the team's official website (https URL) from conf/teams/.,
	// linked from the team's page. omitempty: a team without one marshals
	// as before.
	Website string `json:"website,omitempty"`
}

// Validate checks a single snapshot story (issue #262). It is used both by
// Snapshot.Validate and to quarantine individual invalid stories so that one
// bad row cannot invalidate the whole snapshot.
func (story SnapshotStory) Validate() error {
	if story.ID == "" {
		return fmt.Errorf("story has empty ID")
	}
	if story.Title == "" {
		return fmt.Errorf("story %s has empty title", story.ID)
	}
	if story.Summary == "" {
		return fmt.Errorf("story %s has empty summary", story.ID)
	}
	// Check for potential secret leaks in summary (defense in depth)
	if isSecretPattern(story.Summary) {
		return fmt.Errorf("story %s summary appears to contain secrets", story.ID)
	}
	// Check for body content (should only have summary)
	if len(story.Summary) > 1024 {
		return fmt.Errorf("story %s summary too long (%d chars); likely contains body content", story.ID, len(story.Summary))
	}
	if err := story.validateEvidence(); err != nil {
		return err
	}
	if story.ContentType != "" && !contentTypeName.MatchString(story.ContentType) {
		return fmt.Errorf("story %s has an invalid content type %q", story.ID, story.ContentType)
	}
	if story.Trend != "" && !story.Trend.Valid() {
		return fmt.Errorf("story %s has an invalid trend %q", story.ID, story.Trend)
	}
	if story.TrendObservations < 0 || (story.Trend == "" && (story.TrendDelta != 0 || story.TrendObservations != 0)) {
		return fmt.Errorf("story %s has trend detail without a trend", story.ID)
	}
	if len(story.RankingReasons) > maxSnapshotRankingReasons {
		return fmt.Errorf("story %s has too many ranking reasons (%d)", story.ID, len(story.RankingReasons))
	}
	for _, r := range story.RankingReasons {
		if r == "" || len(r) > maxSnapshotReasonLen*2 || strings.TrimSpace(r) != r {
			return fmt.Errorf("story %s has an invalid ranking reason %q", story.ID, r)
		}
	}
	if story.ScoreBase < 0 || (story.ScoreBase > 0 && story.Score > story.ScoreBase) {
		return fmt.Errorf("story %s score %.4f exceeds its base score %.4f", story.ID, story.Score, story.ScoreBase)
	}
	for j, pub := range story.Publishers {
		if pub.ID == "" {
			return fmt.Errorf("story %s publisher %d has empty ID", story.ID, j)
		}
		if pub.URL == "" {
			return fmt.Errorf("story %s publisher %d has empty URL", story.ID, j)
		}
	}
	if story.StoryPath != "" && !ValidStoryPath(story.StoryPath) {
		return fmt.Errorf("story %s has an invalid story path %q", story.ID, story.StoryPath)
	}
	if story.Image != nil {
		if err := story.Image.Validate(); err != nil {
			return fmt.Errorf("story %s: %w", story.ID, err)
		}
	}
	for kind, refs := range map[string][]EntityRef{"person": story.People, "tag": story.Tags} {
		for j, r := range refs {
			if strings.TrimSpace(r.Slug) == "" || strings.TrimSpace(r.Name) == "" {
				return fmt.Errorf("story %s %s %d has empty slug or name", story.ID, kind, j)
			}
		}
	}
	return nil
}

// Bounds on exported evidence detail.
const (
	// 32 leaves room for the article reason codes of all of a story's
	// articles plus the story-level codes (issue #341).
	maxSnapshotEvidenceReasons = 32
	maxSnapshotReasonLen       = 64
)

// validateEvidence checks the evidence fields (issue #340). Older exports
// carry only evidenceLevel and evidenceLevelCSS, which stay valid.
func (story SnapshotStory) validateEvidence() error {
	if story.EvidenceLevelCSS != "" {
		level, ok := ParseEvidenceLevel(story.EvidenceLevelCSS)
		if !ok {
			return fmt.Errorf("story %s has unknown evidence state %q", story.ID, story.EvidenceLevelCSS)
		}
		if level != story.EvidenceLevel {
			return fmt.Errorf("story %s evidence state %q disagrees with evidence level %q",
				story.ID, story.EvidenceLevelCSS, story.EvidenceLevel)
		}
	}
	if len(story.EvidenceReasons) > maxSnapshotEvidenceReasons {
		return fmt.Errorf("story %s has too many evidence reasons (%d)", story.ID, len(story.EvidenceReasons))
	}
	for _, r := range story.EvidenceReasons {
		if r == "" || len(r) > maxSnapshotReasonLen || strings.TrimSpace(r) != r {
			return fmt.Errorf("story %s has an invalid evidence reason %q", story.ID, r)
		}
	}
	if len(story.EvidenceAttribution) > maxAttributions {
		return fmt.Errorf("story %s has too many evidence attributions (%d)", story.ID, len(story.EvidenceAttribution))
	}
	for _, a := range story.EvidenceAttribution {
		if (a.Kind != AttributionByline && a.Kind != AttributionNamed) ||
			strings.TrimSpace(a.Name) == "" || len([]rune(a.Name)) > maxBylineRunes {
			return fmt.Errorf("story %s has an invalid evidence attribution %+v", story.ID, a)
		}
	}
	if story.EvidenceReports < 0 || story.EvidenceOrigins < 0 || story.EvidenceOrigins > story.EvidenceReports {
		return fmt.Errorf("story %s has invalid evidence counts (reports %d, origins %d)",
			story.ID, story.EvidenceReports, story.EvidenceOrigins)
	}
	if len(story.EvidenceClaims) > maxEvidenceClaims {
		return fmt.Errorf("story %s has too many evidence claims (%d)", story.ID, len(story.EvidenceClaims))
	}
	for i, c := range story.EvidenceClaims {
		if !claimKindPattern.MatchString(c.Claim) || len(c.Claim) > maxClaimKindRunes {
			return fmt.Errorf("story %s has an invalid evidence claim %q", story.ID, c.Claim)
		}
		if i > 0 && story.EvidenceClaims[i-1].Claim >= c.Claim {
			return fmt.Errorf("story %s evidence claims are not sorted and unique", story.ID)
		}
		if c.Reports < 0 || c.Origins < 0 || len(c.Reasons) > maxSnapshotEvidenceReasons {
			return fmt.Errorf("story %s has an invalid evidence claim %q", story.ID, c.Claim)
		}
		for _, r := range c.Reasons {
			if r == "" || len(r) > maxSnapshotReasonLen || strings.TrimSpace(r) != r {
				return fmt.Errorf("story %s claim %q has an invalid reason %q", story.ID, c.Claim, r)
			}
		}
	}
	return nil
}

// PublisherRef is a minimal reference to a publisher/source.
type PublisherRef struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	URL  string `json:"url"`
}

// BuildSnapshot constructs a deterministic snapshot from stories and registry.
// It clusters stories, scores them, collects latest articles, and hydrates team metadata.
func BuildSnapshot(
	stories []Story,
	clusters []StoryGroup,
	scorer *Scorer,
	now time.Time,
	sourceNameResolver SourceNameResolver,
	teamRegistry *TeamRegistry,
	latestLimit int,
) (Snapshot, error) {
	if len(stories) == 0 {
		return Snapshot{
			Version:     SnapshotVersion,
			GeneratedAt: now.UTC().Format(time.RFC3339),
			Stories:     []SnapshotStory{},
			Latest:      []SnapshotArticle{},
			Teams:       []SnapshotTeam{},
		}, nil
	}

	// Build stories
	snapshotStories, storyPages, err := buildStories(stories, clusters, scorer, now, sourceNameResolver, teamRegistry)
	if err != nil {
		return Snapshot{}, fmt.Errorf("build stories: %w", err)
	}

	// Collect latest articles (from stories' ArticleIDs)
	latestArticles, err := buildLatestArticles(stories, latestLimit, sourceNameResolver, now)
	if err != nil {
		return Snapshot{}, fmt.Errorf("build latest: %w", err)
	}

	// Collect unique teams referenced
	teams := buildTeams(teamRegistry)

	return Snapshot{
		Version:     SnapshotVersion,
		GeneratedAt: now.UTC().Format(time.RFC3339),
		Stories:     snapshotStories,
		Latest:      latestArticles,
		Teams:       teams,
		StoryPages:  storyPages,
	}, nil
}

func buildStories(stories []Story, clusters []StoryGroup, scorer *Scorer, now time.Time, resolver SourceNameResolver, registry *TeamRegistry) ([]SnapshotStory, []SnapshotStoryPage, error) {
	if len(clusters) == 0 {
		return []SnapshotStory{}, nil, nil
	}

	if len(stories) == 0 {
		return nil, nil, fmt.Errorf("cannot build stories: no stories provided")
	}

	// Story page identities from the same groups (issue #345).
	pageRefs := StoryPageRefs(clusters)

	// The story-page projection (issue #456): nil when no story has an
	// eligible page, so the field marshals as before.
	var storyPages []SnapshotStoryPage

	// Build snapshot stories from clusters
	ss := make([]SnapshotStory, 0)
	for _, g := range clusters {
		// Skip empty clusters (should be filtered earlier, but defend here)
		if len(g.Articles) == 0 {
			continue
		}

		// Collect publishers from articles
		publishers := buildPublishers(g.Articles, resolver)

		// Get score
		var score float64
		var evidence EvidenceLevel
		var assessment GroupEvidence
		var content ContentMatch
		if len(g.Articles) > 0 {
			sb := scorer.WithTime(now).Score(g)
			score = sb.TotalScore
			evidence = sb.EvidenceLevel
			assessment = sb.Evidence
			content = sb.Content
		}

		// Get the display headline (original casing where available,
		// normalized fallback) for the snapshot story title (#201).
		displayHeadline := g.DisplayHeadline
		if strings.TrimSpace(displayHeadline) == "" {
			displayHeadline = g.Headline
		}

		// The coverage terms and competitions the story card and the story
		// page projection (issue #456) share, computed once.
		teams, people, tags := groupEntities(g, registry)
		var leagues []string
		if m := GroupCompetitions(g); m != nil {
			leagues = m.Competitions()
		}

		ss = append(ss, SnapshotStory{
			ID:      g.ID,
			Title:   displayHeadline,
			Summary: snapshotStorySummary(g),
			// Issue #446: a story timestamp is capped at the snapshot
			// generation time, so first and last publication are valid and
			// chronologically consistent and no public article timestamp
			// exceeds generatedAt. (Future-dated input beyond the skew is
			// already withheld at ingestion and by the content window; this
			// caps the residual within-skew residue.)
			FirstPublishedAt:    capPublicationTime(g.FirstPublishedAt, now).UTC().Format(time.RFC3339),
			LastPublishedAt:     capPublicationTime(g.LastPublishedAt, now).UTC().Format(time.RFC3339),
			Score:               score,
			EvidenceLevel:       evidence,
			EvidenceLevelCSS:    evidence.String(),
			EvidenceReasons:     assessment.Reasons,
			EvidenceRuleset:     assessment.RulesetVersion,
			EvidenceAttribution: assessment.Attribution,
			EvidenceClaims:      assessment.Claims,
			EvidenceReports:     assessment.Reports,
			EvidenceOrigins:     assessment.Origins,
			ContentType:         content.Type,
			Publishers:          publishers,
			StoryPath:           string(pageRefs[g.ID].Path),
			Teams:               teams,
			People:              people,
			Tags:                tags,
			Leagues:             leagues,
		})
		// The story-page projection (issue #456 / SNAP-07): the same page
		// identity (StoryPageRefs) and article listing (PublisherArticleList)
		// the story page builder publishes from, so the Hugo stories content
		// adapter can render the page from the snapshot alone. A group without
		// a valid page reference (no article with a URL, or a slug collision)
		// gets no page, exactly like the empty StoryPath above.
		ref := pageRefs[g.ID]
		if ref.Slug == "" {
			continue
		}
		page := SnapshotStoryPage{
			StoryID:         g.ID,
			Slug:            string(ref.Slug),
			PageKey:         string(ref.PageKey),
			Title:           displayHeadline,
			Description:     g.Headline,
			Canonical:       string(pageRefs[g.ID].Path),
			Status:          string(g.Status),
			Teams:           teams,
			Leagues:         leagues,
			People:          entitySlugs(people),
			Tags:            entitySlugs(tags),
			Evidence:        assessment.State.String(),
			EvidenceReasons: assessment.Reasons,
			// The publication times are capped like the story card's, so no
			// public timestamp exceeds generatedAt (issue #446).
			FirstPublishedAt: capPublicationTime(g.FirstPublishedAt, now).UTC().Format(time.RFC3339),
			LastPublishedAt:  capPublicationTime(g.LastPublishedAt, now).UTC().Format(time.RFC3339),
			FirstSeenAt:      now.UTC().Format(time.RFC3339),
		}
		for _, alias := range g.Aliases {
			page.Aliases = append(page.Aliases, string(alias.Slug))
		}
		for _, art := range PublisherArticleList(g, resolver) {
			page.Articles = append(page.Articles, SnapshotPublisherArticle{
				SourceID:    art.SourceID,
				SourceName:  art.SourceName,
				URL:         art.URL,
				Title:       art.Title,
				PublishedAt: art.PublishedAt.UTC().Format(time.RFC3339),
				Excerpt:     art.Excerpt,
			})
		}
		storyPages = append(storyPages, page)
	}

	// Sort by ID for determinism
	sort.Slice(ss, func(i, j int) bool {
		return ss[i].ID < ss[j].ID
	})

	return ss, storyPages, nil
}

// snapshotStorySummary returns a summary for a clustered story that always
// survives Snapshot.Validate. Rows persisted before #122 (and rows whose feed
// item carried no description) may store an empty summary; the first
// non-empty article summary is used, falling back to the display headline (with
// the normalized headline fallback) so one poisoned row cannot fail the whole
// export.
func snapshotStorySummary(g StoryGroup) string {
	for _, a := range g.Articles {
		if sum := strings.TrimSpace(a.Summary); sum != "" {
			return sum
		}
	}
	if d := strings.TrimSpace(g.DisplayHeadline); d != "" {
		return g.DisplayHeadline
	}
	return g.Headline
}

// groupEntities returns the group's subject teams (GroupTeams, issue #342)
// and the union of its article people and tags (issue #263). Teams not
// present in the registry (conf/teams.yaml) are dropped, so only configured
// teams reach the site. Empty lists are nil and omitted from the JSON.
func groupEntities(g StoryGroup, registry *TeamRegistry) ([]string, []EntityRef, []EntityRef) {
	var people, tags []EntityRef
	for _, a := range g.Articles {
		people = MergeEntityRefs(people, a.People)
		tags = MergeEntityRefs(tags, a.Tags)
	}
	return registry.Known(GroupTeams(g)), people, tags
}

// entitySlugs projects entity references to their slugs, the form the story
// page coverage parameters carry (issue #456).
func entitySlugs(refs []EntityRef) []string {
	if len(refs) == 0 {
		return nil
	}
	out := make([]string, 0, len(refs))
	for _, r := range refs {
		out = append(out, r.Slug)
	}
	return out
}

// ValidStoryPath reports whether p is a story page path as the story page
// publisher writes it: "/stories/<slug>/" with a non-empty slug of
// lowercase ASCII letters, digits and single inner hyphens, at most
// MaxStorySlugLength long.
func ValidStoryPath(p string) bool {
	slug, ok := strings.CutPrefix(p, "/stories/")
	if !ok {
		return false
	}
	slug, ok = strings.CutSuffix(slug, "/")
	if !ok || slug == "" || len(slug) > MaxStorySlugLength || slug[0] == '-' || slug[len(slug)-1] == '-' || strings.Contains(slug, "--") {
		return false
	}
	for _, r := range slug {
		if (r < 'a' || r > 'z') && (r < '0' || r > '9') && r != '-' {
			return false
		}
	}
	return true
}

// DistinctPublishers counts the story's distinct publishers with an http(s)
// article URL (issue #345), by publisher identity (normalized source ID),
// so duplicate entries of one publisher count once.
func (story SnapshotStory) DistinctPublishers() int {
	seen := map[string]bool{}
	for _, p := range story.Publishers {
		u := strings.ToLower(strings.TrimSpace(p.URL))
		if !strings.HasPrefix(u, "https://") && !strings.HasPrefix(u, "http://") {
			continue
		}
		key := NormalizeSourceID(p.ID)
		if key == "" {
			key = strings.ToLower(strings.TrimSpace(p.Name))
		}
		seen[key] = true
	}
	return len(seen)
}

func buildPublishers(articles []Article, resolver SourceNameResolver) []PublisherRef {
	seen := make(map[string]bool)
	var refs []PublisherRef

	for _, art := range articles {
		id := NormalizeSourceID(art.SourceID)
		if seen[id] {
			continue
		}
		seen[id] = true
		refs = append(refs, PublisherRef{
			ID:   id,
			Name: PublisherDisplayName(resolver, art.SourceID, art.URL),
			URL:  art.URL,
		})
	}

	// Sort by ID for determinism
	sort.Slice(refs, func(i, j int) bool {
		return refs[i].ID < refs[j].ID
	})

	return refs
}

// capPublicationTime caps t at now (issue #446): a future-dated instant
// never exceeds the snapshot generation time. A missing (zero) date stays
// missing; it is never assumed recent.
func capPublicationTime(t, now time.Time) time.Time {
	if t.IsZero() || !t.After(now) {
		return t
	}
	return now.UTC()
}

func buildLatestArticles(stories []Story, limit int, resolver SourceNameResolver, now time.Time) ([]SnapshotArticle, error) {
	if len(stories) == 0 {
		return nil, nil
	}

	// Collect articles with valid URLs. Issue #446: an article dated after
	// the snapshot's generation time never appears in a public "latest"
	// list — no public article timestamp exceeds generatedAt. Undated
	// articles are kept (they sort last, deterministically).
	var articles []SnapshotArticle
	for _, s := range stories {
		if strings.TrimSpace(s.URL) == "" {
			continue
		}
		if !s.PublishedAt.IsZero() && s.PublishedAt.After(now) {
			continue
		}
		articles = append(articles, SnapshotArticle{
			SourceID:    NormalizeSourceID(s.Source),
			SourceName:  PublisherDisplayName(resolver, s.Source, s.URL),
			Title:       s.Display(),
			URL:         s.URL,
			PublishedAt: s.PublishedAt.UTC().Format(time.RFC3339),
		})
	}

	// Sort by publishedAt desc, then ID desc for determinism
	sort.Slice(articles, func(i, j int) bool {
		pi, err := articles[i].ParsePublishedAt()
		if err != nil {
			return false
		}
		pj, err := articles[j].ParsePublishedAt()
		if err != nil {
			return true
		}
		if pi.Equal(pj) {
			return articles[i].SourceID > articles[j].SourceID
		}
		return pi.After(pj)
	})

	// Limit
	if limit > 0 && len(articles) > limit {
		articles = articles[:limit]
	}

	return articles, nil
}

func (a SnapshotArticle) ParsePublishedAt() (time.Time, error) {
	return time.Parse(time.RFC3339, a.PublishedAt)
}

func buildTeams(registry *TeamRegistry) []SnapshotTeam {
	if registry == nil {
		return nil
	}

	teams := registry.All()
	result := make([]SnapshotTeam, 0)
	for _, t := range teams {
		result = append(result, SnapshotTeam{
			Slug:         t.Slug,
			Name:         t.Name,
			ShortName:    t.ShortName,
			Abbreviation: t.Abbreviation,
			Aliases:      sortedAliases(t.Aliases),
			Division:     t.Division,
			League:       t.League,
			Website:      t.Website,
		})
	}

	// Sort by slug for determinism
	sort.Slice(result, func(i, j int) bool {
		return result[i].Slug < result[j].Slug
	})

	return result
}

// sortedAliases returns the non-empty aliases of a team in a deterministic
// order (trimmed, deduplicated, sorted), so two builds of the same registry
// agree byte-for-byte (issue #564).
func sortedAliases(aliases []string) []string {
	seen := make(map[string]bool, len(aliases))
	out := make([]string, 0, len(aliases))
	for _, a := range aliases {
		a = strings.TrimSpace(a)
		if a == "" || seen[a] {
			continue
		}
		seen[a] = true
		out = append(out, a)
	}
	if len(out) == 0 {
		return nil
	}
	sort.Strings(out)
	return out
}

// Render produces canonical JSON with stable field order.
func (s Snapshot) Render() ([]byte, error) {
	// Struct field order ensures stable output; MarshalIndent adds indentation
	b, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("marshal: %w", err)
	}
	return b, nil
}

// Validate checks the snapshot for required fields and security constraints.
func (s Snapshot) Validate() error {
	// Check version
	if s.Version != SnapshotVersion && s.Version != LegacySnapshotVersion {
		return fmt.Errorf("invalid version %q; must be %q or %q", s.Version, SnapshotVersion, LegacySnapshotVersion)
	}

	// Check required fields
	if s.Stories == nil {
		return fmt.Errorf("stories must not be nil")
	}
	if s.Latest == nil {
		return fmt.Errorf("latest must not be nil")
	}
	if s.Teams == nil {
		return fmt.Errorf("teams must not be nil")
	}

	// Validate each story
	for i, story := range s.Stories {
		if err := story.Validate(); err != nil {
			return fmt.Errorf("story %d: %w", i, err)
		}
	}

	// Validate each latest article
	for j, art := range s.Latest {
		if art.URL == "" {
			return fmt.Errorf("latest article %d has empty URL", j)
		}
	}

	// Validate each team
	for k, team := range s.Teams {
		if team.Slug == "" {
			return fmt.Errorf("team %d has empty slug", k)
		}
		if team.Name == "" {
			return fmt.Errorf("team %d has empty name", k)
		}
		if team.ShortName == "" {
			return fmt.Errorf("team %d (%s) has empty short_name", k, team.Slug)
		}
		if team.Abbreviation == "" {
			return fmt.Errorf("team %d (%s) has empty abbreviation", k, team.Slug)
		}
	}

	if err := s.validateStoryPages(); err != nil {
		return err
	}
	if err := s.validateLeagues(); err != nil {
		return err
	}
	return s.validateCompetitions()
}

// validateStoryPages checks the story-page projection (issue #456): every
// projected page belongs to an exported story, carries the identity the
// adapter renders from (slug, page key), a lifecycle state the page knows,
// and a metadata-only article listing.
func (s Snapshot) validateStoryPages() error {
	if len(s.StoryPages) == 0 {
		return nil
	}
	stories := make(map[string]bool, len(s.Stories))
	for _, story := range s.Stories {
		stories[story.ID] = true
	}
	seen := make(map[string]bool, len(s.StoryPages))
	for i, page := range s.StoryPages {
		if !stories[page.StoryID] && page.Status != string(StatusArchived) && page.Status != string(StatusClosed) {
			// A page whose story left the snapshot must be an archived or
			// closed page: the projection keeps the history of stories the
			// current window no longer lists (issue #456 / SNAP-07). An
			// active page always references a story of this snapshot.
			return fmt.Errorf("story page %d references unknown story %q", i, page.StoryID)
		}
		if page.Slug == "" {
			return fmt.Errorf("story page %d (%s) has empty slug", i, page.StoryID)
		}
		if seen[page.Slug] {
			return fmt.Errorf("story page %d: duplicate slug %q", i, page.Slug)
		}
		seen[page.Slug] = true
		if page.PageKey == "" {
			return fmt.Errorf("story page %d (%s) has empty page key", i, page.StoryID)
		}
		switch page.Status {
		case "", string(StatusActive), string(StatusArchived), string(StatusClosed):
		default:
			return fmt.Errorf("story page %d (%s) has unknown status %q", i, page.StoryID, page.Status)
		}
		if page.Title == "" {
			return fmt.Errorf("story page %d (%s) has empty title", i, page.StoryID)
		}
		if !ValidStoryPath(page.Canonical) {
			return fmt.Errorf("story page %d (%s) has invalid canonical path %q", i, page.StoryID, page.Canonical)
		}
		switch page.Evidence {
		case "", "confirmed", "unverified", "reported", "corroborated", "unknown":
		default:
			return fmt.Errorf("story page %d (%s) has unknown evidence state %q", i, page.StoryID, page.Evidence)
		}
		for _, terms := range [][]string{page.Teams, page.Leagues, page.People, page.Tags} {
			for _, term := range terms {
				if term == "" {
					return fmt.Errorf("story page %d (%s) has an empty coverage term", i, page.StoryID)
				}
			}
		}
		if page.Image != nil {
			if err := page.Image.Validate(); err != nil {
				return fmt.Errorf("story page %d (%s) image: %w", i, page.StoryID, err)
			}
		}
		for j, art := range page.Articles {
			if art.URL == "" {
				return fmt.Errorf("story page %d (%s) article %d has empty URL", i, page.StoryID, j)
			}
			// The excerpt is the publisher's feed description, truncated at
			// build time (issue #512); an over-long one means body content
			// leaked through, the same failure mode the story summary guard
			// catches.
			if n := len([]rune(art.Excerpt)); n > maxExcerptRunes+20 {
				return fmt.Errorf("story page %d (%s) article %d excerpt too long (%d runes); likely contains body content", i, page.StoryID, j, n)
			}
		}
	}
	return nil
}

// ContentEqual returns true if content matches excluding the generatedAt timestamp.
func (s Snapshot) ContentEqual(other Snapshot) bool {
	if s.Version != other.Version {
		return false
	}
	if len(s.Stories) != len(other.Stories) {
		return false
	}
	if len(s.Latest) != len(other.Latest) {
		return false
	}
	if len(s.Teams) != len(other.Teams) {
		return false
	}

	// Compare stories (already sorted by ID)
	for i := range s.Stories {
		if !s.Stories[i].equal(other.Stories[i]) {
			return false
		}
	}

	// Compare latest articles
	for i := range s.Latest {
		if !s.Latest[i].equal(other.Latest[i]) {
			return false
		}
	}

	// Compare story pages (issue #456). FirstSeenAt is deliberately not
	// compared: it is the build time of the projection, not story content,
	// so re-exporting unchanged state keeps the file stable (the same
	// philosophy as generatedAt).
	if len(s.StoryPages) != len(other.StoryPages) {
		return false
	}
	for i := range s.StoryPages {
		if !s.StoryPages[i].equal(other.StoryPages[i]) {
			return false
		}
	}

	// Compare teams
	for i := range s.Teams {
		if !s.Teams[i].equal(other.Teams[i]) {
			return false
		}
	}

	// Entity indexes and the tag cloud (issue #265): a change here alone must
	// still be published.
	return refsIdentical(s.People, other.People) &&
		refsIdentical(s.Tags, other.Tags) &&
		cloudIdentical(s.TagCloud, other.TagCloud) &&
		leaguesIdentical(s.Leagues, other.Leagues) &&
		competitionsIdentical(s.Competitions, other.Competitions)
}

func refsIdentical(a, b []EntityRef) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func cloudIdentical(a, b []CloudTag) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func (ss SnapshotStory) equal(other SnapshotStory) bool {
	return ss.ID == other.ID &&
		ss.Title == other.Title &&
		ss.Summary == other.Summary &&
		ss.FirstPublishedAt == other.FirstPublishedAt &&
		ss.LastPublishedAt == other.LastPublishedAt &&
		ss.EvidenceLevel == other.EvidenceLevel &&
		ss.Trend == other.Trend &&
		ss.EvidenceRuleset == other.EvidenceRuleset &&
		sliceEqual(ss.EvidenceReasons, other.EvidenceReasons) &&
		reflect.DeepEqual(ss.EvidenceAttribution, other.EvidenceAttribution) &&
		reflect.DeepEqual(ss.EvidenceClaims, other.EvidenceClaims) &&
		ss.EvidenceReports == other.EvidenceReports &&
		ss.EvidenceOrigins == other.EvidenceOrigins &&
		equalPublishers(ss.Publishers, other.Publishers) &&
		sliceEqual(ss.Teams, other.Teams) &&
		sliceEqual(ss.Leagues, other.Leagues) &&
		entityRefsEqual(ss.People, other.People) &&
		entityRefsEqual(ss.Tags, other.Tags) &&
		reflect.DeepEqual(ss.Image, other.Image)
}

func (sp SnapshotStoryPage) equal(other SnapshotStoryPage) bool {
	return sp.StoryID == other.StoryID &&
		sp.Slug == other.Slug &&
		sp.PageKey == other.PageKey &&
		sp.Title == other.Title &&
		sp.Description == other.Description &&
		sp.Canonical == other.Canonical &&
		sp.Status == other.Status &&
		sp.Evidence == other.Evidence &&
		sp.FirstPublishedAt == other.FirstPublishedAt &&
		sp.LastPublishedAt == other.LastPublishedAt &&
		sliceEqual(sp.Aliases, other.Aliases) &&
		sliceEqual(sp.Teams, other.Teams) &&
		sliceEqual(sp.Leagues, other.Leagues) &&
		sliceEqual(sp.People, other.People) &&
		sliceEqual(sp.Tags, other.Tags) &&
		sliceEqual(sp.EvidenceReasons, other.EvidenceReasons) &&
		reflect.DeepEqual(sp.Image, other.Image) &&
		reflect.DeepEqual(sp.Articles, other.Articles)
}

func equalPublishers(a, b []PublisherRef) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].ID != b[i].ID || a[i].Name != b[i].Name || a[i].URL != b[i].URL {
			return false
		}
	}
	return true
}

func (sa SnapshotArticle) equal(other SnapshotArticle) bool {
	return sa.SourceID == other.SourceID &&
		sa.SourceName == other.SourceName &&
		sa.Title == other.Title &&
		sa.URL == other.URL &&
		sa.PublishedAt == other.PublishedAt
}

func (st SnapshotTeam) equal(other SnapshotTeam) bool {
	return st.Slug == other.Slug &&
		st.Name == other.Name &&
		st.ShortName == other.ShortName &&
		st.Abbreviation == other.Abbreviation &&
		st.Division == other.Division &&
		st.League == other.League &&
		st.Conference == other.Conference &&
		st.DivisionID == other.DivisionID &&
		st.Website == other.Website
}

// PublicationResult captures the outcome of a snapshot publication.
type PublicationResult struct {
	Committed   bool   // Snapshot was written to disk
	Changed     bool   // Content differs from previous version
	Path        string // Path to the published file
	Version     string // Snapshot version
	PublishedAt string // generatedAt timestamp (RFC3339)
	Errors      []error
}

// SnapshotPublisher is the port for writing snapshot data.
type SnapshotPublisher interface {
	Publish(ctx context.Context, snapshot Snapshot) (PublicationResult, error)
}

// DefaultSnapshotPublisher is a no-op publisher for offline/dev.
type DefaultSnapshotPublisher struct{}

func (p *DefaultSnapshotPublisher) Publish(ctx context.Context, snapshot Snapshot) (PublicationResult, error) {
	return PublicationResult{
		Committed:   true, // offline means committed
		Changed:     false,
		Path:        "",
		Version:     SnapshotVersion,
		PublishedAt: time.Now().UTC().Format(time.RFC3339),
		Errors:      nil,
	}, nil
}
