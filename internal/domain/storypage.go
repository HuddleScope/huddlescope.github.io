// Package domain defines the view model and rendering port for static story detail pages.
package domain

import (
	"fmt"
	"sort"
	"strings"
	"time"
)

// StorySlug is a URL-safe slug derived from the headline.
// It uses the representative (earliest) article's normalized headline.
// The slug remains stable if later sources are added to the same story group.
type StorySlug string

// StoryPath is the full URL path for a story detail page.
type StoryPath string

// StoryPageKey is a stable identifier for a story page derived from the representative article.
type StoryPageKey string

// StoryDetailPage represents a single, canonical story page with metadata from all sources.
type StoryDetailPage struct {
	Slug    StorySlug
	Path    StoryPath
	StoryID string
	// PageKey is the stable, representative-derived public identity of the
	// story page (issue #26, D1). Unlike StoryID (an internal group hash that
	// changes when members change), PageKey is invariant while later articles
	// arrive and changes only when the representative changes (merge or
	// backfill), which aliasing absorbs.
	PageKey StoryPageKey
	// Status is the story lifecycle state (issue #26, AC-2). Zero value = active.
	Status StoryStatus
	// Aliases are identities of stories merged into this one (issue #26, AC-2).
	Aliases  []StoryAlias
	Headline string
	// Teams are the team slugs of the story's articles (issue #266); they
	// become the Hugo `teams` taxonomy so each team page lists the story.
	Teams []string
	// People and Tags (issues #264/#265) become the Hugo `people` and `tags`
	// taxonomies.
	People []EntityRef
	Tags   []EntityRef
	// Leagues are the competitions the story concerns, primary first
	// (issue #313), the same list as its snapshot story. Empty without
	// competition membership.
	Leagues          []string
	FirstPublishedAt time.Time
	LastPublishedAt  time.Time
	FirstSeenAt      time.Time
	Articles         []PublisherArticle
	// Evidence is the story-level evidence (issue #341), the same result
	// the homepage card shows. Nil when no scorer is configured; the page
	// then renders without evidence.
	Evidence *GroupEvidence
	// Image is the story's representative image (issue #321), the same one
	// the homepage card carries. Nil when no article has an eligible image.
	Image *StoryImage
}

// PublisherArticle is a metadata-only representation of a source article.
// It intentionally omits full article body/content to avoid publishing
// copyrighted material.
type PublisherArticle struct {
	SourceID    string
	SourceName  string // resolved via SourceNameResolver
	Title       string
	URL         string
	PublishedAt time.Time
	// Excerpt is a short plain-text excerpt of the article's publisher-
	// provided feed description (issue #512): sanitized, whitespace-
	// normalized and truncated at a word boundary. Empty when the feed
	// carried no usable description (missing, empty or headline-only).
	// Never article body text.
	Excerpt string
}

// SourceNameResolver resolves a source ID to its display name.
type SourceNameResolver interface {
	Resolve(sourceID string) string
}

// StaticSourceResolver is a simple in-memory resolver.
type StaticSourceResolver struct {
	mapping map[string]string
}

// Resolve returns the display name for a source ID.
func (r *StaticSourceResolver) Resolve(sourceID string) string {
	if r.mapping == nil {
		return sourceID
	}
	if name, ok := r.mapping[sourceID]; ok {
		return name
	}
	return sourceID
}

// NewStaticSourceResolver creates a resolver from a map.
func NewStaticSourceResolver(mapping map[string]string) *StaticSourceResolver {
	return &StaticSourceResolver{mapping: mapping}
}

// AddMapping adds or updates a source name mapping.
func (r *StaticSourceResolver) AddMapping(sourceID, name string) {
	if r.mapping == nil {
		r.mapping = make(map[string]string)
	}
	r.mapping[sourceID] = name
}

// BuildStoryDetailPage creates a story detail page from a story group and resolver.
// It picks the representative article (earliest PublishedAt, ties on smallest canonical URL).
// Articles without a URL are omitted from the listing (AC4: graceful handling).
func BuildStoryDetailPage(group StoryGroup, resolver SourceNameResolver, now time.Time) (StoryDetailPage, error) {
	if len(group.Articles) == 0 {
		return StoryDetailPage{}, fmt.Errorf("cannot build page: empty story group")
	}

	// Pick representative: earliest PublishedAt, ties on smallest canonical URL
	rep := pickRepresentative(group.Articles)
	ref := storyPageRefFor(rep)

	// Display headline (original casing where available, normalized fallback)
	// (#201). The slug/page key below remain computed from the normalized
	// representative title so identity stays stable (AC-2).
	displayHeadline := group.DisplayHeadline
	if strings.TrimSpace(displayHeadline) == "" {
		displayHeadline = group.Headline
	}

	// The article listing is the shared PublisherArticleList (issue #456):
	// the same chronological, metadata-only listing the snapshot projects.
	articles := PublisherArticleList(group, resolver)
	if len(articles) == 0 {
		return StoryDetailPage{}, fmt.Errorf("cannot build page: no articles have a valid URL")
	}

	page := StoryDetailPage{
		Slug:             ref.Slug,
		Path:             ref.Path,
		StoryID:          group.ID,
		PageKey:          ref.PageKey,
		Status:           group.Status,
		Aliases:          group.Aliases,
		Headline:         displayHeadline,
		Teams:            GroupTeams(group),
		People:           groupRefs(group, func(a Article) []EntityRef { return a.People }),
		Tags:             groupRefs(group, func(a Article) []EntityRef { return a.Tags }),
		FirstPublishedAt: group.FirstPublishedAt,
		LastPublishedAt:  group.LastPublishedAt,
		FirstSeenAt:      now.UTC(),
		Articles:         articles,
	}

	return page, nil
}

// PublisherArticleList builds the metadata-only article listing of a story
// group: every article with a URL, carrying its resolved publisher display
// name, in chronological order (PublishedAt, ties on URL) so the rendered
// listing is chronological across multi-day updates (issue #26, D6). Articles
// without a URL are skipped gracefully (AC4).
//
// It is the single implementation of the listing, shared by the story page
// build and the snapshot's story-page projection (issue #456 / SNAP-07), so
// the site's JSON projection and the page builder can never diverge.
func PublisherArticleList(group StoryGroup, resolver SourceNameResolver) []PublisherArticle {
	var articles []PublisherArticle
	for _, art := range group.Articles {
		if strings.TrimSpace(art.URL) == "" {
			continue // AC4: skip gracefully
		}
		articles = append(articles, PublisherArticle{
			SourceID:    art.SourceID,
			SourceName:  PublisherDisplayName(resolver, art.SourceID, art.URL),
			Title:       art.Display(),
			URL:         art.URL,
			PublishedAt: art.ParsePublishedAtOrZero(),
			Excerpt:     articleExcerpt(art),
		})
	}
	sort.Slice(articles, func(i, j int) bool {
		if !articles[i].PublishedAt.Equal(articles[j].PublishedAt) {
			return articles[i].PublishedAt.Before(articles[j].PublishedAt)
		}
		return articles[i].URL < articles[j].URL
	})
	return articles
}

// maxExcerptRunes is the suggested maximum excerpt length (issue #512): the
// excerpt, ellipsis included, never exceeds this many runes.
const maxExcerptRunes = 280

// ArticleExcerpt returns the short plain-text excerpt of an article's feed
// description (issue #512). The ingestion already sanitizes the summary
// (SanitizeHTML at the feed entry); this re-sanitizes defensively for rows
// written before that rule, normalizes whitespace, skips empty or
// headline-only text, and truncates at a word boundary to maxExcerptRunes
// runes (ellipsis included). It never returns article body text: the
// summary field is the publisher's own feed description, the text the
// publisher chose to distribute for aggregation. The headline argument is
// the article's display headline: text that only repeats it carries no
// context and yields no excerpt.
func ArticleExcerpt(summary, headline string) string {
	text := collapseWhitespace(SanitizeHTML(summary, 4096))
	if text == "" {
		return ""
	}
	if normalizeExcerptCompare(text) == normalizeExcerptCompare(headline) {
		return "" // headline-only text carries no context (AC3)
	}
	runes := []rune(text)
	if len(runes) <= maxExcerptRunes {
		return text
	}
	// Truncate at a word boundary: back up from the budget to the last
	// whitespace so the last shown word is complete, then append the
	// ellipsis. A single word longer than the budget is cut hard.
	// collapseWhitespace already normalized every whitespace to ' '.
	budget := maxExcerptRunes - 1 // room for the ellipsis
	cut := -1
	for i := budget; i > 0; i-- {
		if runes[i] == ' ' {
			cut = i
			break
		}
	}
	if cut < 0 {
		return string(runes[:budget]) + "\u2026"
	}
	end := cut
	for end > 0 && runes[end-1] == ' ' {
		end--
	}
	return string(runes[:end]) + "\u2026"
}

// articleExcerpt derives the excerpt from an article's own summary and
// display headline.
func articleExcerpt(art Article) string {
	return ArticleExcerpt(art.Summary, art.Display())
}

// normalizeExcerptCompare normalizes text for the headline-only comparison:
// lower case and without surrounding punctuation or whitespace.
func normalizeExcerptCompare(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	return strings.Trim(s, " .-\u2014\u2013:;!?,\"")
}

// StoryPageRef is the public identity of a story's detail page (issue
// #345): the slug the page file is written under, its site-relative path
// (without the Hugo base path) and its stable page key.
type StoryPageRef struct {
	Slug    StorySlug
	Path    StoryPath
	PageKey StoryPageKey
}

// storyPageRefFor derives the page identity from the representative article,
// exactly as BuildStoryDetailPage names the page.
func storyPageRefFor(rep Article) StoryPageRef {
	slug := StorySlug(ComputeStorySlugFromHeadline(rep.Title))
	return StoryPageRef{Slug: slug, Path: StoryPath("/stories/" + string(slug) + "/"), PageKey: ComputeStoryPageKey(rep)}
}

// StoryPageRefOf returns the identity of the page BuildStoryDetailPage
// publishes for the group, and false when it publishes none (an empty
// group, or no article with a URL).
func StoryPageRefOf(group StoryGroup) (StoryPageRef, bool) {
	hasURL := false
	for _, a := range group.Articles {
		if strings.TrimSpace(a.URL) != "" {
			hasURL = true
			break
		}
	}
	if !hasURL {
		return StoryPageRef{}, false
	}
	return storyPageRefFor(pickRepresentative(group.Articles)), true
}

// StoryPageRefs maps each group ID to the page the story pages publish for
// it (issue #345), following the page publishing contract: pages are
// published in group order at "/stories/<slug>/" (the content adapter
// renders the storyPages projection, issue #456/#459), so when two groups
// resolve to the same slug the later one owns the page and the earlier one
// gets no reference (its homepage card then links to an original article).
// Groups that publish no page are absent.
func StoryPageRefs(groups []StoryGroup) map[string]StoryPageRef {
	owner := map[StorySlug]string{}
	refs := make(map[string]StoryPageRef, len(groups))
	for _, g := range groups {
		ref, ok := StoryPageRefOf(g)
		if !ok {
			continue
		}
		if prev, taken := owner[ref.Slug]; taken {
			delete(refs, prev)
		}
		owner[ref.Slug] = g.ID
		refs[g.ID] = ref
	}
	return refs
}

// groupRefs returns the union (by slug) of an entity list over the group's
// articles.
func groupRefs(group StoryGroup, get func(Article) []EntityRef) []EntityRef {
	var refs []EntityRef
	for _, a := range group.Articles {
		refs = MergeEntityRefs(refs, get(a))
	}
	return refs
}

// pickRepresentative selects the article with the earliest PublishedAt.
// Ties break on smallest canonical URL for determinism.
func pickRepresentative(articles []Article) Article {
	if len(articles) == 0 {
		return Article{}
	}

	// Already sorted by time from StoryGroup, but ensure deterministic sort
	sorted := make([]Article, len(articles))
	copy(sorted, articles)

	sort.Slice(sorted, func(i, j int) bool {
		ti := sorted[i].ParsePublishedAtOrZero()
		tj := sorted[j].ParsePublishedAtOrZero()

		if ti.Equal(tj) {
			// Tie-break on canonical URL
			return strings.Compare(sorted[i].URL, sorted[j].URL) < 0
		}

		return ti.Before(tj)
	})

	return sorted[0]
}

// MaxStorySlugLength bounds story slugs so "<slug>.md.tmp" stays well below the
// 255-byte filename limit of common filesystems. Slugs are ASCII-only, so
// bytes equal characters. Headlines whose slug already fits are unaffected.
const MaxStorySlugLength = 200

// truncateSlug shortens an ASCII slug to at most max bytes, preferring a
// hyphen (word) boundary, and never leaves leading or trailing hyphens.
func truncateSlug(slug string, max int) string {
	if len(slug) > max {
		cut := slug[:max]
		// Drop the partial last word unless that would empty the slug
		// or the cut already falls exactly on a word boundary.
		if slug[max] != '-' {
			if i := strings.LastIndexByte(cut, '-'); i > 0 {
				cut = cut[:i]
			}
		}
		slug = cut
	}
	return strings.Trim(slug, "-")
}

// ComputeStorySlugFromHeadline creates a URL-safe slug from a headline.
// It normalizes title, strips punctuation, collapses whitespace, lowercases.
func ComputeStorySlugFromHeadline(headline string) string {
	if headline == "" {
		return "untitled"
	}

	// Normalize title first
	normalized := NormalizeTitle(headline)

	// Replace spaces with hyphens
	slug := strings.ReplaceAll(normalized, " ", "-")

	// Remove non-alphanumeric characters except hyphens
	var result []rune
	for _, r := range slug {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' {
			result = append(result, r)
		}
	}

	// Remove consecutive hyphens
	slug = strings.Join(strings.FieldsFunc(string(result), func(r rune) bool {
		return r == '-'
	}), "-")

	slug = truncateSlug(slug, MaxStorySlugLength)

	if slug == "" {
		return "untitled"
	}

	return slug
}

// ComputeStoryPageKey computes a stable identifier for a story page.
// Based on ComputeStoryID for consistency with HS-010; a titleless
// representative is keyed by its feed identity (ComputeEntryStoryID, issue
// #484) so two titleless pages of one source and second never share a key.
func ComputeStoryPageKey(rep Article) StoryPageKey {
	return StoryPageKey(ComputeEntryStoryID(rep.Title, rep.SourceID, rep.GUID, rep.URL, rep.ParsePublishedAtOrZero()))
}
