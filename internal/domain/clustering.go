package domain

import (
	"crypto/sha256"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"
	"unicode"
)

// TokenizeTitle splits the normalized title into word tokens.
// Removes punctuation, converts to lowercase, and filters out common stopwords.
func TokenizeTitle(title string) []string {
	if title == "" {
		return []string{}
	}

	stopwords := map[string]bool{
		"a": true, "an": true, "the": true, "and": true, "or": true, "but": true,
		"in": true, "on": true, "at": true, "to": true, "for": true,
		"of": true, "with": true, "by": true, "from": true,
		"is": true, "are": true, "was": true, "were": true, "be": true, "been": true,
		"have": true, "has": true, "had": true, "do": true, "does": true, "did": true,
		"will": true, "would": true, "could": true, "should": true, "may": true, "might": true,
		"must": true, "shall": true, "can": true, "need": true, "dare": true, "ought": true,
		"used": true,
	}

	var tokens []string
	var currentToken []rune

	for _, r := range strings.ToLower(title) {
		if unicode.IsLetter(r) || unicode.IsNumber(r) {
			currentToken = append(currentToken, r)
		} else {
			if len(currentToken) > 0 {
				token := string(currentToken)
				if !stopwords[token] {
					tokens = append(tokens, token)
				}
				currentToken = nil
			}
		}
	}

	if len(currentToken) > 0 {
		token := string(currentToken)
		if !stopwords[token] {
			tokens = append(tokens, token)
		}
	}

	return tokens
}

// JaccardSimilarity computes the Jaccard similarity between two token sets.
func JaccardSimilarity(tokens1, tokens2 []string) float64 {
	if len(tokens1) == 0 && len(tokens2) == 0 {
		return 1.0
	}
	if len(tokens1) == 0 || len(tokens2) == 0 {
		return 0.0
	}

	set1 := make(map[string]bool)
	for _, t := range tokens1 {
		set1[t] = true
	}

	set2 := make(map[string]bool)
	for _, t := range tokens2 {
		set2[t] = true
	}

	intersection := 0
	for t := range set1 {
		if set2[t] {
			intersection++
		}
	}

	union := len(set1) + len(set2) - intersection

	if union == 0 {
		return 0.0
	}

	return float64(intersection) / float64(union)
}

// TimeDiffHours returns the absolute difference in hours between two times.
func TimeDiffHours(t1, t2 time.Time) float64 {
	diff := t1.Sub(t2)
	if diff < 0 {
		diff = -diff
	}
	return diff.Hours()
}

// TimeWithinWindow checks if two times are within the given duration window.
func TimeWithinWindow(t1, t2 time.Time, window time.Duration) bool {
	return TimeDiffHours(t1, t2) <= window.Hours()
}

// Article represents a single article that can be grouped into stories.
type Article struct {
	ID           string
	SourceID     string
	Title        string
	DisplayTitle string // original feed casing for display; empty falls back to Title (#201)
	Summary      string
	URL          string
	GUID         string // optional feed GUID
	PublishedAt  string
	FirstSeenAt  string
	Author       string // optional author name
	// Structured entities (issue #263). Clustering uses ClusterKeys(),
	// importance scoring EntityKeys().
	Teams []string
	// BackgroundTeams are teams the article mentions only as a past or
	// background affiliation ("former 49ers WR", issue #336). They are a
	// clustering similarity hint only: never attributed, never on a team
	// page, never in team-based scoring.
	BackgroundTeams []string
	// ContextTeams are teams the article names only as a contextual
	// opponent or a comparison ("in Sunday's loss to the Bengals", issue
	// #342). Like BackgroundTeams they are a clustering hint only.
	ContextTeams []string
	People       []EntityRef
	Tags         []EntityRef
	// Images are the article's eligible images (issue #321), used only to
	// select a story's representative image after clustering and scoring;
	// nothing that groups or ranks articles reads them.
	Images []ImageCandidate
	// Competitions is the article's competition membership (issue #306);
	// a story's membership is MergeMemberships of its articles'.
	Competitions CompetitionMembership
}

// EntityKeys returns the article's subject team slugs. Importance scoring
// reads them through GroupTeams (issue #342); clustering compares
// ClusterKeys. People influence clustering through
// Clusterer.PersonBoost instead (a shared person raises the title score);
// measured in NEWS-07 (#268), see docs/clustering.md. Tags do not.
func (a Article) EntityKeys() []string {
	return a.Teams
}

// ClusterKeys returns the entity keys clustering compares: the attributed
// teams plus the background (issue #336) and contextual (issue #342) team
// mentions. Two reports of the same story share the background ("former
// 49ers WR Brandon Aiyuk") or the opponent ("hurt against the Bengals")
// even though that team is not their subject.
func (a Article) ClusterKeys() []string {
	if len(a.BackgroundTeams) == 0 && len(a.ContextTeams) == 0 {
		return a.Teams
	}
	return MergeTeamSlugs(MergeTeamSlugs(a.Teams, a.BackgroundTeams), a.ContextTeams)
}

// Display returns the display title for the article: the original feed
// casing (DisplayTitle) when set, otherwise the normalized Title (#201).
func (a Article) Display() string {
	if d := strings.TrimSpace(a.DisplayTitle); d != "" {
		return a.DisplayTitle
	}
	return a.Title
}

// NewArticle creates an Article from a FeedEntry.
func NewArticle(feedEntry FeedEntry, id string, firstSeenAt string) Article {
	return Article{
		ID:           id,
		SourceID:     NormalizeSourceID(feedEntry.Source),
		Title:        NormalizeTitle(feedEntry.Title),
		DisplayTitle: DisplayNormalizeTitle(feedEntry.Title),
		Summary:      SanitizeHTML(feedEntry.Summary, 1024),
		URL:          CanonicalURLEntry(feedEntry.URL),
		GUID:         feedEntry.GUID,
		PublishedAt:  feedEntry.PublishedAt.UTC().Format(time.RFC3339),
		FirstSeenAt:  firstSeenAt,
		Author:       SanitizeByline(feedEntry.Author),
		Teams:        feedEntry.Teams,
		Images:       SanitizeStoredImages(feedEntry.Images),
	}
}

// ParsePublishedAt parses the PublishedAt string back to time.Time.
func (a Article) ParsePublishedAt() (time.Time, error) {
	return time.Parse(time.RFC3339, a.PublishedAt)
}

// ParsePublishedAtOrZero parses the PublishedAt string or returns zero time.
func (a Article) ParsePublishedAtOrZero() time.Time {
	t, err := time.Parse(time.RFC3339, a.PublishedAt)
	if err != nil {
		return time.Time{}
	}
	return t
}

// HasEntities returns true if the article has at least one entity.
func (a Article) HasEntities() bool {
	return len(a.ClusterKeys()) > 0
}

// HasOverlappingEntity checks if the article shares any entity with another.
func (a Article) HasOverlappingEntity(other *Article) bool {
	if !a.HasEntities() || !other.HasEntities() {
		return false
	}
	for _, e1 := range a.ClusterKeys() {
		for _, e2 := range other.ClusterKeys() {
			if NormalizeSourceID(e1) == NormalizeSourceID(e2) {
				return true
			}
		}
	}
	return false
}

// NormalizedEntitySet returns the set of NFC-normalized, non-empty entity
// slugs for an article. Whitespace-only entities are ignored.
func (a Article) NormalizedEntitySet() map[string]bool {
	keys := a.ClusterKeys()
	set := make(map[string]bool, len(keys))
	for _, e := range keys {
		key := NormalizeSourceID(e)
		if key == "" {
			continue
		}
		set[key] = true
	}
	return set
}

// EntityAffinity computes the Jaccard affinity between two articles' entity
// sets. The semantics encode the issue #25 constraint that entity overlap is a
// *constraint*, never a merge signal on its own:
//   - both entity-less            -> 1.0 (neutral; feeds without entities stay lenient)
//   - one side entity-less        -> 1.0 (neutral; no evidence against merging)
//   - both have entities          -> Jaccard over normalized sets (0.0 disjoint .. 1.0 identical)
func EntityAffinity(a, b Article) float64 {
	aHas, bHas := a.HasEntities(), b.HasEntities()
	if !aHas || !bHas {
		return 1.0
	}
	aSet := a.NormalizedEntitySet()
	bSet := b.NormalizedEntitySet()
	if len(aSet) == 0 || len(bSet) == 0 {
		return 1.0
	}
	intersection := 0
	for k := range aSet {
		if bSet[k] {
			intersection++
		}
	}
	union := len(aSet) + len(bSet) - intersection
	if union == 0 {
		return 0.0
	}
	return float64(intersection) / float64(union)
}

// CompetitionsCompatible reports whether article may join a story made of
// group by its league evidence (issue #311). An article's leagues are the
// competitions its membership concerns (primary and related; a source hint
// counts only once it resolved a primary). It is compatible when it or the
// story carries no league evidence (legacy rows, an unclassified article of
// a multi-league source: no evidence against merging), or when its leagues
// intersect the union of the story's. A cross-league event (a CFL-to-NFL
// transaction) is compatible because a report of it concerns both leagues;
// two single-league stories that only share a nickname, a person or topic
// words are not.
func CompetitionsCompatible(article Article, group []Article) bool {
	own := article.Competitions.Competitions()
	if len(own) == 0 {
		return true
	}
	evidence := false
	for _, ga := range group {
		for _, l := range ga.Competitions.Competitions() {
			evidence = true
			for _, o := range own {
				if l == o {
					return true
				}
			}
		}
	}
	return !evidence
}

// JoinDecision records why an article joined a story group (AC-3a).
// Reason is one of: "url" (canonical-URL fast path), "syndicated" (same title
// and publication instant as a group article), "title" (title Jaccard alone
// met the threshold), "summary" (summary fast path with identical/compatible entities),
// or "title+summary" (weighted combination met the threshold).
type JoinDecision struct {
	GroupID        string  `json:"groupId"`
	ArticleID      string  `json:"articleId"`
	SourceID       string  `json:"sourceId"`
	Reason         string  `json:"reason"`
	TitleScore     float64 `json:"titleScore"`
	SummaryScore   float64 `json:"summaryScore"`
	EntityAffinity float64 `json:"entityAffinity"`
	Threshold      float64 `json:"threshold"`
	At             string  `json:"at"`
}

// StoryStatus is the lifecycle state of a story group (issue #26, AC-2).
// The zero value ("") means active, so groups produced by clustering are
// active by default.
type StoryStatus string

const (
	// StatusActive is the default lifecycle state.
	StatusActive StoryStatus = "active"
	// StatusArchived marks a story as archived (no longer tracked, page
	// renders an archive banner).
	StatusArchived StoryStatus = "archived"
	// StatusClosed marks a story as closed (same rendering as archived;
	// "closed" is the editorial term for a story that has ended).
	StatusClosed StoryStatus = "closed"
)

// StoryAlias records the identity of a story that was merged into this one
// (issue #26, AC-2). Slug is the stable URL slug of the merged-away story;
// Headline is its representative headline (display text only); MergedAt is
// the RFC3339 time the merge rule was applied in this run.
type StoryAlias struct {
	Slug     StorySlug
	Headline string
	MergedAt string
}

// StoryGroup represents a group of articles that belong to the same story.
type StoryGroup struct {
	ID               string
	Headline         string // normalized headline (feeds slugs, group ID, tokenization)
	DisplayHeadline  string // original-casing headline for display; empty falls back to Headline (#201)
	Articles         []Article
	CreatedAt        time.Time
	FirstPublishedAt time.Time
	LastPublishedAt  time.Time
	JoinReasons      []JoinDecision
	// Status is the story lifecycle state set by ApplyLifecycle (issue #26).
	// Zero value = active.
	Status StoryStatus
	// Aliases are identities of stories merged into this group (issue #26).
	// Deterministic: recomputed from the partition + rules on every run.
	Aliases []StoryAlias
}

// NewStoryGroup creates a new story group from a single article.
func NewStoryGroup(article Article) StoryGroup {
	return StoryGroup{
		ID:               computeGroupID([]Article{article}),
		Headline:         article.Title,
		DisplayHeadline:  article.Display(),
		Articles:         []Article{article},
		CreatedAt:        time.Now().UTC(),
		FirstPublishedAt: article.ParsePublishedAtOrZero(),
		LastPublishedAt:  article.ParsePublishedAtOrZero(),
	}
}

// AddArticle adds an article to the group, updating metadata if needed.
func (g *StoryGroup) AddArticle(article Article) {
	g.Articles = append(g.Articles, article)

	publishedAt := article.ParsePublishedAtOrZero()
	if publishedAt.Before(g.FirstPublishedAt) {
		g.FirstPublishedAt = publishedAt
		g.Headline = article.Title
		g.DisplayHeadline = article.Display()
	}

	if publishedAt.After(g.LastPublishedAt) {
		g.LastPublishedAt = publishedAt
	}

	g.ID = computeGroupID(g.Articles)
}

// Size returns the number of articles in the group.
func (g StoryGroup) Size() int {
	return len(g.Articles)
}

// sortArticles orders articles by publication time, breaking ties by ID, so
// clustering and group IDs do not depend on the order the repository returns
// rows in (issue #268: syndicated copies often share a timestamp).
func sortArticles(articles []Article) {
	sort.SliceStable(articles, func(i, j int) bool {
		ti := articles[i].ParsePublishedAtOrZero()
		tj := articles[j].ParsePublishedAtOrZero()
		if !ti.Equal(tj) {
			return ti.Before(tj)
		}
		return articles[i].ID < articles[j].ID
	})
}

// computeGroupID computes a deterministic ID for a group.
func computeGroupID(articles []Article) string {
	sorted := make([]Article, len(articles))
	copy(sorted, articles)
	sortArticles(sorted)

	var parts []string
	for _, a := range sorted {
		parts = append(parts, a.Title)
	}
	parts = append(parts, sorted[0].PublishedAt)

	input := strings.Join(parts, "||")
	return fmt.Sprintf("%x", sha256.Sum256([]byte(input)))[:16]
}

// Clusterer groups articles into story groups.
type Clusterer struct {
	SimilarityThreshold float64
	TemporalWindow      time.Duration
	// EntityAffinityMin is the minimum entity-set Jaccard affinity required
	// before a scored merge is allowed when BOTH articles carry entities
	// (AC-1). Defaults to 0.5. Setting it to 1.0 restores the pre-#25 lenient
	// behavior (any shared entity suffices).
	EntityAffinityMin float64

	// The fields below are the tuning measured against the labelled corpus
	// (issue #268, docs/clustering.md). Their zero values keep the pre-#268
	// behaviour, so a Clusterer built without them clusters exactly as before.

	// Tokenizer tokenizes titles and summaries. nil uses TokenizeTitle.
	Tokenizer *TitleTokenizer
	// BigramWeight blends the Jaccard similarity of adjacent-token bigrams
	// into the title score: title = (1-w)*unigram + w*bigram. 0 disables it.
	BigramWeight float64
	// PersonBoost is added to the title score when both articles name the
	// same person (dynamic people, NEWS-03) and their teams are compatible.
	// 0 disables it.
	PersonBoost float64
	// TimeDecayHalfLife decays the merge score with the gap between the
	// article and the group's first article: score *= 0.5^(gap/halfLife).
	// 0 disables it.
	TimeDecayHalfLife time.Duration
}

// TitleWeight and SummaryWeight are the weights for combining title and summary
// similarity scores in the clustering algorithm. Title weight should be higher
// as titles are typically more discriminative than summaries.
const (
	TitleWeight   = 0.70
	SummaryWeight = 0.30
)

// DefaultEntityAffinityMin is the default minimum entity-set affinity (AC-1).
const DefaultEntityAffinityMin = 0.5

// NewClusterer creates a new Clusterer with default settings.
func NewClusterer() *Clusterer {
	return &Clusterer{
		SimilarityThreshold: 0.50,
		TemporalWindow:      48 * time.Hour,
		EntityAffinityMin:   DefaultEntityAffinityMin,
	}
}

// FingerprintSummary tokenizes a summary/lead text for matching.
// Uses the same normalization as Title (stopwords removal, lowercase, etc.).
func FingerprintSummary(text string) []string {
	return TokenizeTitle(text)
}

// tokens tokenizes text with the configured tokenizer (TokenizeTitle when
// none is set).
func (c *Clusterer) tokens(text string) []string {
	if c.Tokenizer != nil {
		return c.Tokenizer.Tokenize(text)
	}
	return TokenizeTitle(text)
}

// titleSimilarity is the title score before entity adjustments: unigram
// Jaccard, optionally blended with bigram Jaccard (BigramWeight).
func (c *Clusterer) titleSimilarity(a, b []string) float64 {
	uni := JaccardSimilarity(a, b)
	if c.BigramWeight <= 0 {
		return uni
	}
	return (1-c.BigramWeight)*uni + c.BigramWeight*bigramJaccard(a, b)
}

// bigramJaccard is the Jaccard similarity of the adjacent-token bigrams of
// two token sequences. Sequences shorter than two tokens have no bigrams and
// score 0.
func bigramJaccard(a, b []string) float64 {
	if len(a) < 2 || len(b) < 2 {
		return 0
	}
	return JaccardSimilarity(bigrams(a), bigrams(b))
}

func bigrams(tokens []string) []string {
	out := make([]string, 0, len(tokens)-1)
	for i := 0; i+1 < len(tokens); i++ {
		out = append(out, tokens[i]+" "+tokens[i+1])
	}
	return out
}

// sharesPerson reports whether two articles name at least one common person.
func sharesPerson(a, b Article) bool {
	if len(a.People) == 0 || len(b.People) == 0 {
		return false
	}
	for _, p := range a.People {
		for _, q := range b.People {
			if p.Slug != "" && p.Slug == q.Slug {
				return true
			}
		}
	}
	return false
}

// timeDecay is the multiplier applied to a merge score for a time gap.
func (c *Clusterer) timeDecay(gap time.Duration) float64 {
	if c.TimeDecayHalfLife <= 0 || gap <= 0 {
		return 1
	}
	return math.Pow(0.5, gap.Hours()/c.TimeDecayHalfLife.Hours())
}

// isSyndicatedCopy reports whether article repeats the normalized title and
// the publication instant of an article of group.
func isSyndicatedCopy(article Article, articleTime time.Time, group []Article) bool {
	if article.Title == "" || articleTime.IsZero() {
		return false
	}
	for _, ga := range group {
		if ga.Title == article.Title && ga.ParsePublishedAtOrZero().Equal(articleTime) {
			return true
		}
	}
	return false
}

// Join outcomes reported by ExplainJoin when an article cannot join a group.
const (
	BlockedWindow         = "outside-window"
	BlockedEntityGate     = "disjoint-entities"
	BlockedCompetition    = "incompatible-competitions"
	BlockedAffinity       = "low-entity-affinity"
	BlockedPartialTitle   = "title-below-threshold-partial-entities"
	BlockedBelowThreshold = "below-threshold"
)

// JoinExplanation is the full scoring of one article against one group: the
// same computation ClusterWithDecisions runs, with every intermediate value
// exposed for diagnostics (issue #268). Joined is true when the article
// clears every gate and the threshold; Blocked names the first failing gate
// otherwise.
type JoinExplanation struct {
	Joined         bool    `json:"joined"`
	Blocked        string  `json:"blocked,omitempty"`
	Reason         string  `json:"reason,omitempty"`
	Score          float64 `json:"score"`
	TitleScore     float64 `json:"titleScore"`
	SummaryScore   float64 `json:"summaryScore"`
	EntityAffinity float64 `json:"entityAffinity"`
	SharedPerson   bool    `json:"sharedPerson"`
	TimeDecay      float64 `json:"timeDecay"`
	GapHours       float64 `json:"gapHours"`
	Threshold      float64 `json:"threshold"`
}

// ExplainJoin scores article against a group made of head alone, using the
// same rules as ClusterWithDecisions (issue #268). The evaluation command uses
// it to show why a labelled pair was merged or split.
func (c *Clusterer) ExplainJoin(article, head Article) JoinExplanation {
	return c.evaluateJoin(article, NewStoryGroup(head), c.affinityMin())
}

func (c *Clusterer) affinityMin() float64 {
	// If a caller constructed the Clusterer directly without a default affinity
	// floor (e.g. a zero struct literal), fall back to the documented default so
	// the AC-1 constraint is always in effect.
	if c.EntityAffinityMin <= 0 {
		return DefaultEntityAffinityMin
	}
	return c.EntityAffinityMin
}

// evaluateJoin scores one article against one group.
func (c *Clusterer) evaluateJoin(article Article, group StoryGroup, affinityMin float64) JoinExplanation {
	ex := JoinExplanation{Threshold: c.SimilarityThreshold, TimeDecay: 1}
	if len(group.Articles) == 0 {
		ex.Blocked = BlockedBelowThreshold
		return ex
	}
	head := group.Articles[0]
	articleTime := article.ParsePublishedAtOrZero()
	ex.GapHours = TimeDiffHours(articleTime, group.FirstPublishedAt)

	if !TimeWithinWindow(articleTime, group.FirstPublishedAt, c.TemporalWindow) {
		ex.Blocked = BlockedWindow
		return ex
	}

	// Syndicated-copy fast path: an article with the same normalized title
	// and the same publication instant as an article of the group is a
	// republished copy (an aggregator syndicating a team blog), whatever its
	// own summary says. The entity gates below compare entities extracted
	// from each copy's summary, which differ between the original and the
	// syndicated dek, so they must not split one article into two stories
	// (two groups that would also share one group ID). League evidence still
	// has to be compatible.
	if isSyndicatedCopy(article, articleTime, group.Articles) && CompetitionsCompatible(article, group.Articles) {
		ex.Joined, ex.Reason, ex.Score, ex.TitleScore = true, "syndicated", 1.0, 1.0
		return ex
	}

	// Entity gate (unchanged): an article with entities never joins a group
	// whose head has entities and shares none of them. This is a hard
	// disjointness constraint.
	if article.HasEntities() && head.HasEntities() && !article.HasOverlappingEntity(&head) {
		ex.Blocked = BlockedEntityGate
		return ex
	}

	affinity := EntityAffinity(article, head)
	bothHaveEntities := article.HasEntities() && head.HasEntities()
	ex.EntityAffinity = affinity

	// Check for exact URL match (fast path for canonicalized URLs).
	// AC-1: a cross-source URL match only merges when the entity sets are
	// compatible (identical) or neutral (one/both sides entity-less), or when
	// the sources match. Partial-overlap-only URL matches fall through to the
	// scored path, where the affinity floor applies.
	if article.URL != "" {
		urlSameSource := article.SourceID == head.SourceID
		for _, ga := range group.Articles {
			if CanonicalURL(article.URL) == CanonicalURL(ga.URL) {
				if urlSameSource || affinity >= 1.0 || (!article.HasEntities() && !ga.HasEntities()) {
					ex.Joined, ex.Reason, ex.Score, ex.Threshold = true, "url", 1.0, 1.0
					return ex
				}
				break
			}
		}
	}

	// Competition gate (issue #311): every join past the canonical-URL fast
	// path (URL deduplication stays global) needs compatible league
	// evidence. A shared nickname ("Lions"), a person or topic words never
	// join a CFL story to an NFL one; a genuine cross-league event joins
	// because one of its reports concerns both leagues.
	if !CompetitionsCompatible(article, group.Articles) {
		ex.Blocked = BlockedCompetition
		return ex
	}

	// Scored path.
	titleScore := c.titleSimilarity(c.tokens(article.Title), c.tokens(group.Headline))
	if c.PersonBoost > 0 && sharesPerson(article, head) {
		ex.SharedPerson = true
		titleScore = math.Min(1, titleScore+c.PersonBoost)
	}

	summaryScore := 0.0
	if article.Summary != "" && head.Summary != "" {
		summaryScore = JaccardSimilarity(c.tokens(article.Summary), c.tokens(head.Summary))
	}
	ex.TitleScore, ex.SummaryScore = titleScore, summaryScore

	combinedScore := TitleWeight*titleScore + SummaryWeight*summaryScore

	// AC-1 constraint: when both articles carry entities, the entity sets
	// must be at least minimally compatible. Disjoint / low-affinity entity
	// sets (e.g. the same team name on two unrelated events) block merging.
	if bothHaveEntities && affinity < affinityMin {
		ex.Blocked = BlockedAffinity
		return ex
	}

	// Determine merge score + reason. The raw summary fast path
	// (math.Max(combined, summary)) is only allowed when entity sets are
	// identical (affinity == 1.0) or neutral; otherwise the boilerplate-lead
	// bypass is closed and we require titleScore alone to clear the
	// threshold.
	var score float64
	switch {
	case affinity >= 1.0, !bothHaveEntities:
		// Identical/compatible or neutral entity sets: keep the historical
		// lenient behavior (summary may rescue a changed title).
		score = math.Max(combinedScore, summaryScore)
		ex.Reason = reasonForScore(combinedScore, titleScore, summaryScore)
	default:
		// Shared-but-not-identical entity sets: require the title alone to
		// clear the threshold. Kills the boilerplate-summary bypass.
		if titleScore < c.SimilarityThreshold {
			ex.Blocked = BlockedPartialTitle
			ex.Score = math.Max(titleScore, combinedScore)
			return ex
		}
		score = math.Max(titleScore, combinedScore)
		ex.Reason = "title"
	}

	ex.TimeDecay = c.timeDecay(articleTime.Sub(group.FirstPublishedAt))
	ex.Score = score * ex.TimeDecay
	if ex.Score < c.SimilarityThreshold {
		ex.Blocked = BlockedBelowThreshold
		ex.Reason = ""
		return ex
	}
	ex.Joined = true
	return ex
}

// Cluster groups the input articles into story groups. It is a thin wrapper
// over ClusterWithDecisions that discards the per-article join decisions, so
// existing call sites keep working unchanged.
func (c *Clusterer) Cluster(articles []Article) []StoryGroup {
	groups, _ := c.ClusterWithDecisions(articles)
	return groups
}

// ClusterWithDecisions groups the input articles into story groups and returns
// the per-article join decisions (AC-3a). It is deterministic: the same input
// always yields the same group IDs and the same decisions (except the decision
// timestamps, which reflect the run).
func (c *Clusterer) ClusterWithDecisions(articles []Article) ([]StoryGroup, []JoinDecision) {
	if len(articles) == 0 {
		return nil, nil
	}

	affinityMin := c.affinityMin()

	sorted := make([]Article, len(articles))
	copy(sorted, articles)
	sortArticles(sorted)

	var groups []StoryGroup
	var decisions []JoinDecision
	now := time.Now().UTC().Format(time.RFC3339)

	for _, article := range sorted {
		bestGroup := -1
		bestScore := -1.0
		var bestDecision JoinDecision

		for i, group := range groups {
			ex := c.evaluateJoin(article, group, affinityMin)
			if !ex.Joined {
				continue
			}
			if ex.Reason == "url" {
				// The URL fast path wins over any scored group; among URL
				// matches the latest group wins (historical behaviour).
				if i > bestGroup {
					bestGroup = i
					bestScore = 1.0
					bestDecision = JoinDecision{
						Reason:         "url",
						EntityAffinity: ex.EntityAffinity,
						Threshold:      1.0,
						At:             now,
					}
				}
				continue
			}
			if ex.Score > bestScore {
				bestScore = ex.Score
				bestGroup = i
				bestDecision = JoinDecision{
					Reason:         ex.Reason,
					TitleScore:     ex.TitleScore,
					SummaryScore:   ex.SummaryScore,
					EntityAffinity: ex.EntityAffinity,
					Threshold:      c.SimilarityThreshold,
					At:             now,
				}
			}
		}

		if bestGroup >= 0 {
			groups[bestGroup].AddArticle(article)
			bestDecision.GroupID = groups[bestGroup].ID
			bestDecision.ArticleID = article.ID
			bestDecision.SourceID = article.SourceID
			// Persist the join decision on the group so it survives into the
			// Story (AC-3a) and into ApplyCorrections re-partitioning.
			groups[bestGroup].JoinReasons = append(groups[bestGroup].JoinReasons, bestDecision)
			decisions = append(decisions, bestDecision)
		} else {
			groups = append(groups, NewStoryGroup(article))
		}
	}

	EnsureUniqueGroupIDs(groups)
	return groups, decisions
}

// EnsureUniqueGroupIDs gives every group of a partition a distinct ID, in
// place. computeGroupID hashes titles and the first publication time, not
// sources, so two groups made of same-titled, same-instant articles that did
// not cluster together would share an ID and break every per-story lookup.
// The first such group (in partition order, which is deterministic) keeps
// its ID; each later one gets an ID that also hashes its article IDs, which
// carry the source. Partitions without collisions are unchanged.
func EnsureUniqueGroupIDs(groups []StoryGroup) {
	seen := make(map[string]bool, len(groups))
	for i := range groups {
		id := groups[i].ID
		if seen[id] {
			id = disambiguatedGroupID(groups[i].Articles, id, seen)
			groups[i].ID = id
		}
		seen[id] = true
	}
}

// disambiguatedGroupID hashes the colliding ID with the group's sorted
// article IDs (and a counter in the unlikely case that is taken too).
func disambiguatedGroupID(articles []Article, base string, taken map[string]bool) string {
	ids := make([]string, len(articles))
	for i, a := range articles {
		ids[i] = a.ID
	}
	sort.Strings(ids)
	input := base + "||" + strings.Join(ids, "||")
	for n := 0; ; n++ {
		salted := input
		if n > 0 {
			salted = fmt.Sprintf("%s||%d", input, n)
		}
		id := fmt.Sprintf("%x", sha256.Sum256([]byte(salted)))[:16]
		if !taken[id] {
			return id
		}
	}
}

// reasonForScore picks a reason code from the score components. "summary" is
// returned when the summary fast path alone clears the threshold while the title
// does not; "title" when the title alone does; otherwise "title+summary".
func reasonForScore(combined, titleScore, summaryScore float64) string {
	switch {
	case titleScore >= 0.50 && summaryScore < 0.50:
		return "title"
	case summaryScore >= 0.50 && titleScore < 0.50:
		return "summary"
	default:
		return "title+summary"
	}
}

// GroupingResult represents the result of a grouping operation.
type GroupingResult struct {
	GroupsCreated   int
	GroupsMerged    int
	ArticlesGrouped int
	ArticlesSolo    int
	Errors          []error
}

// NewGroupingResult creates a new GroupingResult.
func NewGroupingResult() GroupingResult {
	return GroupingResult{
		GroupsCreated:   0,
		GroupsMerged:    0,
		ArticlesGrouped: 0,
		ArticlesSolo:    0,
		Errors:          nil,
	}
}

// GroupCompetitions returns a group's competition membership: the merge of
// its articles' (issue #306/#307), one story and never one copy per
// competition. It is nil when no article carries a membership.
func GroupCompetitions(group StoryGroup) *CompetitionMembership {
	ms := make([]CompetitionMembership, 0, len(group.Articles))
	for _, a := range group.Articles {
		if !a.Competitions.IsZero() {
			ms = append(ms, a.Competitions)
		}
	}
	if len(ms) == 0 {
		return nil
	}
	merged := MergeMemberships(ms)
	return &merged
}

// NewStoryFromGroup creates a Story from a StoryGroup.
func NewStoryFromGroup(group StoryGroup) Story {
	// Track earliest and latest for metadata
	var earliest, latest Article
	var earliestIsSet, latestIsSet bool

	for _, a := range group.Articles {
		publishedAt := a.ParsePublishedAtOrZero()
		if !earliestIsSet || publishedAt.Before(earliest.ParsePublishedAtOrZero()) {
			earliest = a
			earliestIsSet = true
		}
		if !latestIsSet || publishedAt.After(latest.ParsePublishedAtOrZero()) {
			latest = a
			latestIsSet = true
		}
	}

	articleData := make([]Article, len(group.Articles))
	articleIDs := make([]string, len(group.Articles))
	for i, a := range group.Articles {
		articleData[i] = a
		articleIDs[i] = a.ID
	}
	sort.Strings(articleIDs)

	competitions := GroupCompetitions(group)

	return Story{
		Competitions: competitions,
		ID:           group.ID,
		Title:        group.Headline,
		DisplayTitle: group.DisplayHeadline,
		Source:       earliest.SourceID,
		PublishedAt:  earliest.ParsePublishedAtOrZero(),
		Summary:      earliest.Summary,
		URL:          earliest.URL,
		ArticleData:  articleData,
		ArticleIDs:   articleIDs,
		Headline:     group.Headline,
		GUID:         earliest.URL,
		CanonicalURL: earliest.URL,
		DedupeKey:    "",
		Teams:        earliest.Teams,
		People:       earliest.People,
		Tags:         earliest.Tags,
		FirstSeenAt:  time.Now().UTC(),
		UpdatedAt:    time.Now().UTC(),
		JoinReasons:  group.JoinReasons,
	}
}
