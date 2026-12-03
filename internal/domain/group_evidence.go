package domain

// Story-level evidence (issue #341, EVID-02).
//
// The article classifier (evidence.go) describes one article's own metadata.
// A story is a group of articles, and its evidence is resolved here from all
// of them, deterministically:
//
//  1. Every article is classified and its claims are detected from the
//     configured claim kinds (injury, absence_weeks, absence_season, …). An
//     article without a recognized claim carries the generic "event" claim.
//  2. Copies are collapsed into reports: articles sharing a canonical URL or
//     an identical headline are one report (syndication, reprints, tracking
//     parameters).
//  3. Reports are joined into origins: reports from the same outlet (feed or
//     owning publication) or naming the same journalist or outlet (byline,
//     "per Ian Rapoport") come from one origin. An origin is identified only
//     when someone is named; unknown origins are never assumed independent.
//  4. Each claim is resolved on its own: disputed (a later retraction or
//     denial), confirmed (an official), corroborated (two identified
//     independent origins, or an article citing corroboration), reported,
//     unverified or unknown. Confirming one claim never confirms another.
//  5. The story state is the most cautious state of its lead claims: the
//     claims of its earliest article.
//
// The result depends only on the set of articles, the ruleset and the outlet
// map: articles are sorted before anything is computed, and every output is
// sorted, so insertion order and execution host never change it.

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"
)

// EvidenceScopeStory is the scope of a story-level (group) result.
const EvidenceScopeStory = "story"

// ClaimEvent is the claim of an article without a recognized claim kind:
// the story's event itself.
const ClaimEvent = "event"

// Story-level reason codes (issue #341). Stable: only ever added.
const (
	// EvidenceReasonIndependentCorroboration: two or more identified,
	// independent origins report the claim.
	EvidenceReasonIndependentCorroboration = "independent_corroboration"
	// EvidenceReasonSingleOrigin: several reports of the claim trace back
	// to one origin (one outlet, one journalist): not corroboration.
	EvidenceReasonSingleOrigin = "single_origin"
	// EvidenceReasonCopiesCollapsed: syndicated copies or reprints (same
	// canonical URL or headline) were counted once.
	EvidenceReasonCopiesCollapsed = "copies_collapsed"
	// EvidenceReasonUnknownOrigin: a report names nobody, so it is not
	// counted as independent.
	EvidenceReasonUnknownOrigin = "unknown_origin"
	// EvidenceReasonClaimDisputed: the latest word on the claim is a
	// retraction, correction or denial.
	EvidenceReasonClaimDisputed = "claim_disputed"
	// EvidenceReasonDisputeSuperseded: an official confirmed the claim after
	// an earlier denial or retraction.
	EvidenceReasonDisputeSuperseded = "dispute_superseded"
	// EvidenceReasonClaimsDiffer: the story's lead claims have different
	// states; the most cautious one decides.
	EvidenceReasonClaimsDiffer = "claims_differ"
)

// Bounds on the story-level result.
const (
	maxClaimKindRunes = 40
	maxEvidenceClaims = 16
	// minCopyTitleTokens is the shortest headline that identifies a copy:
	// two different reports rarely share a headline of four or more words.
	minCopyTitleTokens = 4
)

var claimKindPattern = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)

// ClaimEvidence is the resolved evidence of one claim of a story.
type ClaimEvidence struct {
	Claim string        `json:"claim"`
	State EvidenceLevel `json:"state"`
	// Reports are the distinct reports (copies collapsed) carrying the claim.
	Reports int `json:"reports"`
	// Origins are the identified independent origins supporting it.
	Origins int      `json:"origins"`
	Reasons []string `json:"reasons"`
}

// GroupEvidence is the story-level evidence of a group. Snapshot, cards and
// story pages all show this one result.
type GroupEvidence struct {
	State          EvidenceLevel         `json:"state"`
	Scope          string                `json:"scope"`
	Reasons        []string              `json:"reasons"`
	Attribution    []EvidenceAttribution `json:"attribution,omitempty"`
	RulesetVersion string                `json:"ruleset_version,omitempty"`
	// Claims are all claims of the story, sorted by claim kind.
	Claims []ClaimEvidence `json:"claims,omitempty"`
	// LeadClaims are the claims of the earliest article; they decide State.
	LeadClaims []string `json:"lead_claims,omitempty"`
	// Articles, Reports and Origins count the group's articles, its
	// distinct reports (copies collapsed) and its origins (reports joined
	// by outlet or named journalist). Ranking uses the same counts.
	Articles int `json:"articles"`
	Reports  int `json:"reports"`
	Origins  int `json:"origins"`
}

// OutletResolver maps a feed source ID to the outlet that owns it (the
// configured publication). Feeds of one outlet are one origin. Nil, or an
// empty result, uses the normalized source ID.
type OutletResolver func(sourceID string) string

// buildClaimKinds validates and compiles the claim kinds.
func (c *EvidenceClassifier) buildClaimKinds(kinds map[string][]string) error {
	c.claimKind = map[string]string{}
	names := make([]string, 0, len(kinds))
	for k := range kinds {
		names = append(names, k)
	}
	sort.Strings(names)
	for _, k := range names {
		if !claimKindPattern.MatchString(k) || len(k) > maxClaimKindRunes || k == ClaimEvent {
			return fmt.Errorf("evidence ruleset: invalid claim kind %q", k)
		}
		if len(kinds[k]) == 0 {
			return fmt.Errorf("evidence ruleset: claim kind %q has no phrases", k)
		}
		for _, raw := range kinds[k] {
			p := NormalizeRelevanceText(raw)
			if p == "" {
				return fmt.Errorf("evidence ruleset: empty phrase in claim kind %q", k)
			}
			if prev, ok := c.claimKind[p]; ok {
				return fmt.Errorf("evidence ruleset: claim phrase %q is in both %s and %s", p, prev, k)
			}
			c.claimKind[p] = k
			c.claims = append(c.claims, strings.Fields(p))
		}
	}
	c.claims = sortPhrases(c.claims)
	return nil
}

// Claims returns the sorted claim kinds an article's metadata carries, or
// [event] when none is recognized. Quoted words are ignored, as for the
// classifier.
func (c *EvidenceClassifier) Claims(in EvidenceInput) []string {
	found := map[string]bool{}
	if c != nil && len(c.claims) > 0 {
		text := cleanEvidenceText(in.Title) + "\n" + cleanEvidenceText(in.Summary)
		for _, s := range splitEvidenceSentences(text) {
			for i := 0; i < len(s.lower); i++ {
				if p := phraseAt(s.lower, i, c.claims); p != nil {
					found[c.claimKind[strings.Join(p, " ")]] = true
					i += len(p) - 1
				}
			}
		}
	}
	if len(found) == 0 {
		return []string{ClaimEvent}
	}
	return sortedKeys(found)
}

// groupArticle is one article with everything the resolver derived.
type groupArticle struct {
	a          Article
	at         time.Time
	assessment EvidenceAssessment
	claims     map[string]bool
	report     int
	origin     int
	people     []string // normalized byline and named attribution names
	dispute    bool
}

// unionFind is a minimal disjoint-set over article indexes.
type unionFind []int

func newUnionFind(n int) unionFind {
	u := make(unionFind, n)
	for i := range u {
		u[i] = i
	}
	return u
}

func (u unionFind) find(i int) int {
	for u[i] != i {
		u[i] = u[u[i]]
		i = u[i]
	}
	return i
}

// union joins two sets; the smaller index stays the root, so roots are
// independent of the order unions happen in.
func (u unionFind) union(a, b int) {
	ra, rb := u.find(a), u.find(b)
	if ra == rb {
		return
	}
	if rb < ra {
		ra, rb = rb, ra
	}
	u[rb] = ra
}

// joinByKey unions every pair of articles sharing a key.
func (u unionFind) joinByKey(keys [][]string) {
	first := map[string]int{}
	for i, ks := range keys {
		for _, k := range ks {
			if k == "" {
				continue
			}
			if j, ok := first[k]; ok {
				u.union(j, i)
			} else {
				first[k] = i
			}
		}
	}
}

// sortGroupArticles orders articles by publication time, then by stable
// identifiers, so every later step is independent of insertion order.
func sortGroupArticles(arts []groupArticle) {
	sort.SliceStable(arts, func(i, j int) bool {
		a, b := arts[i], arts[j]
		if !a.at.Equal(b.at) {
			return a.at.Before(b.at)
		}
		if a.a.ID != b.a.ID {
			return a.a.ID < b.a.ID
		}
		if a.a.SourceID != b.a.SourceID {
			return a.a.SourceID < b.a.SourceID
		}
		return a.a.URL < b.a.URL
	})
}

// analyzeGroup classifies, sorts and links the articles of a group.
func analyzeGroup(c *EvidenceClassifier, articles []Article, outlet OutletResolver) []groupArticle {
	arts := make([]groupArticle, len(articles))
	for i, a := range articles {
		in := ArticleEvidenceInput(a)
		ga := groupArticle{a: a, at: a.ParsePublishedAtOrZero(), assessment: c.Classify(in), claims: map[string]bool{}}
		for _, k := range c.Claims(in) {
			ga.claims[k] = true
		}
		for _, r := range ga.assessment.Reasons {
			if r == EvidenceReasonRetraction || r == EvidenceReasonRefutedSpeculation {
				ga.dispute = true
			}
		}
		if c == nil {
			// Without a ruleset there is no byline filter; a raw byline still
			// links an author's copies for ranking.
			if n := NormalizeRelevanceText(SanitizeByline(a.Author)); n != "" {
				ga.people = []string{n}
			}
		}
		for _, at := range ga.assessment.Attribution {
			ga.people = append(ga.people, originNames(at.Name)...)
		}
		arts[i] = ga
	}
	sortGroupArticles(arts)

	// Reports: copies share a canonical URL or a full headline.
	copyKeys := make([][]string, len(arts))
	for i, ga := range arts {
		var ks []string
		if u := CanonicalURL(ga.a.URL); u != "" {
			ks = append(ks, "url:"+u)
		}
		if t := NormalizeRelevanceText(ga.a.Display()); len(strings.Fields(t)) >= minCopyTitleTokens {
			ks = append(ks, "title:"+t)
		}
		copyKeys[i] = ks
	}
	reports := newUnionFind(len(arts))
	reports.joinByKey(copyKeys)

	// Origins: reports joined by outlet and by named journalist or outlet.
	// Outlet names and attributed names share one namespace, so "per ESPN"
	// joins ESPN's own report.
	origins := newUnionFind(len(arts))
	originKeys := make([][]string, len(arts))
	for i, ga := range arts {
		origins.union(i, reports.find(i))
		ks := []string{"origin:" + outletName(ga.a.SourceID, outlet)}
		for _, p := range ga.people {
			ks = append(ks, "origin:"+p)
		}
		originKeys[i] = ks
	}
	origins.joinByKey(originKeys)
	for i := range arts {
		arts[i].report = reports.find(i)
		arts[i].origin = origins.find(i)
	}
	return arts
}

// originNames returns the origin keys of an attributed name: the name and,
// for a name of three or more words, its last two words, so "ESPN's Adam
// Schefter" and "Adam Schefter" are one journalist. Over-joining only ever
// lowers confidence; it never invents corroboration.
func originNames(name string) []string {
	n := NormalizeRelevanceText(name)
	if n == "" {
		return nil
	}
	out := []string{n}
	if f := strings.Fields(n); len(f) >= 3 {
		out = append(out, strings.Join(f[len(f)-2:], " "))
	}
	return out
}

// outletName is the normalized outlet of a feed source.
func outletName(sourceID string, outlet OutletResolver) string {
	if outlet != nil {
		if o := NormalizeRelevanceText(outlet(sourceID)); o != "" {
			return o
		}
	}
	if s := NormalizeRelevanceText(NormalizeSourceID(sourceID)); s != "" {
		return s
	}
	return NormalizeSourceID(sourceID)
}

// identified reports whether an article names its origin: a person byline,
// a named attribution or an official confirmation.
func (ga groupArticle) identified() bool {
	return len(ga.assessment.Attribution) > 0 || ga.assessment.State == EvidenceConfirmed
}

// cautionRank orders states from most to least cautious: the story shows
// the most cautious state among its lead claims.
func cautionRank(e EvidenceLevel) int {
	switch e {
	case EvidenceUnverified:
		return 0
	case EvidenceUnknown:
		return 1
	case EvidenceReported:
		return 2
	case EvidenceCorroborated:
		return 3
	case EvidenceConfirmed:
		return 4
	default:
		return 1
	}
}

// ResolveGroup resolves the story-level evidence of a group's articles. It
// is pure and deterministic; a nil classifier yields unknown (no_ruleset)
// with the report and origin counts still computed.
func (c *EvidenceClassifier) ResolveGroup(articles []Article, outlet OutletResolver) GroupEvidence {
	out := GroupEvidence{Scope: EvidenceScopeStory, RulesetVersion: c.Version(), Articles: len(articles)}
	if len(articles) == 0 {
		out.State = EvidenceUnknown
		out.Reasons = []string{EvidenceReasonNoMetadata}
		return out
	}
	arts := analyzeGroup(c, articles, outlet)
	out.Reports, out.Origins = countDistinct(arts)

	reasons := map[string]bool{}
	attribution := map[EvidenceAttribution]bool{}
	claimSet := map[string]bool{}
	for _, ga := range arts {
		for k := range ga.claims {
			claimSet[k] = true
		}
	}
	if out.Reports < len(arts) {
		reasons[EvidenceReasonCopiesCollapsed] = true
	}
	if c == nil {
		out.State = EvidenceUnknown
		reasons[EvidenceReasonNoRuleset] = true
		out.Reasons = sortedKeys(reasons)
		return out
	}

	resolved := map[string]ClaimEvidence{}
	for _, k := range sortedKeys(claimSet) {
		ce := resolveClaim(k, arts)
		resolved[k] = ce
		out.Claims = append(out.Claims, ce)
	}
	if len(out.Claims) > maxEvidenceClaims {
		out.Claims = out.Claims[:maxEvidenceClaims]
	}

	// The lead claims are those of the earliest article (sorted first).
	out.LeadClaims = sortedKeys(arts[0].claims)
	out.State = resolved[out.LeadClaims[0]].State
	for _, k := range out.LeadClaims {
		ce := resolved[k]
		if ce.State != out.State {
			reasons[EvidenceReasonClaimsDiffer] = true
		}
		if cautionRank(ce.State) < cautionRank(out.State) {
			out.State = ce.State
		}
	}
	lead := map[string]bool{}
	for _, k := range out.LeadClaims {
		lead[k] = true
		for _, r := range resolved[k].Reasons {
			reasons[r] = true
		}
	}
	// Article reasons and attribution come from the articles bearing on
	// the lead claims; "no signal" codes only when the story is unknown.
	for _, ga := range arts {
		if !bearsOn(ga, lead) {
			continue
		}
		for _, r := range ga.assessment.Reasons {
			if r == EvidenceReasonNoSignal || r == EvidenceReasonNoMetadata {
				continue
			}
			reasons[r] = true
		}
		for _, at := range ga.assessment.Attribution {
			attribution[at] = true
		}
	}
	if out.State == EvidenceUnknown {
		reasons[EvidenceReasonNoSignal] = true
	}
	out.Reasons = sortedKeys(reasons)
	out.Attribution = sortedAttributions(attribution)
	return out
}

// bearsOn reports whether an article carries one of the claims, or is a
// claim-less dispute (which bears on every claim).
func bearsOn(ga groupArticle, claims map[string]bool) bool {
	if ga.dispute && ga.claims[ClaimEvent] {
		return true
	}
	for k := range ga.claims {
		if claims[k] {
			return true
		}
	}
	return false
}

// countDistinct counts the distinct reports and origins of sorted articles.
func countDistinct(arts []groupArticle) (reports, origins int) {
	rs, os := map[int]bool{}, map[int]bool{}
	for _, ga := range arts {
		rs[ga.report] = true
		os[ga.origin] = true
	}
	return len(rs), len(os)
}

// resolveClaim resolves one claim from the sorted articles. An article bears
// on the claim when it carries it; a dispute without any recognized claim
// (a bare retraction of "the report") bears on every claim. A retraction or
// denial disputes only what an earlier article said: a story that starts
// with a denial is reporting the denial.
func resolveClaim(claim string, arts []groupArticle) ClaimEvidence {
	ce := ClaimEvidence{Claim: claim}
	reasons := map[string]bool{}
	lastConfirm, lastDispute := -1, -1
	reports := map[int]bool{}
	positiveReports := map[int]bool{}
	identifiedReports := map[int]bool{}
	identifiedOrigins := map[int]bool{}
	positiveArticles := 0
	unknownOrigin, citesCorroboration, rumor, unconfirmed := false, false, false, false
	said := false

	for i, ga := range arts {
		carries := ga.claims[claim]
		if ga.dispute && said && (carries || ga.claims[ClaimEvent]) {
			lastDispute = i
			continue
		}
		if !carries {
			continue
		}
		said = true
		reports[ga.report] = true
		switch ga.assessment.State {
		case EvidenceConfirmed:
			lastConfirm = i
			identifiedOrigins[ga.origin] = true
		case EvidenceReported, EvidenceCorroborated:
			positiveArticles++
			positiveReports[ga.report] = true
			if ga.assessment.State == EvidenceCorroborated {
				citesCorroboration = true
			}
			if ga.identified() {
				identifiedOrigins[ga.origin] = true
				identifiedReports[ga.report] = true
			} else {
				unknownOrigin = true
			}
		case EvidenceUnverified:
			// Only rumor wording is speculation. An article that is
			// unverified because nobody confirmed it ("the team has not
			// confirmed") keeps its own reason (negated_confirmation) and
			// is never explained as speculation (issue #344).
			if hasReason(ga.assessment.Reasons, EvidenceReasonSpeculation) {
				rumor = true
			} else {
				unconfirmed = true
			}
		}
	}
	ce.Reports = len(reports)
	ce.Origins = len(identifiedOrigins)

	switch {
	case lastDispute > lastConfirm:
		ce.State = EvidenceUnverified
		reasons[EvidenceReasonClaimDisputed] = true
	case lastConfirm >= 0:
		ce.State = EvidenceConfirmed
		reasons[EvidenceReasonOfficialConfirmation] = true
		if lastDispute >= 0 {
			reasons[EvidenceReasonDisputeSuperseded] = true
		}
	case ce.Origins >= 2:
		ce.State = EvidenceCorroborated
		reasons[EvidenceReasonIndependentCorroboration] = true
	case citesCorroboration:
		ce.State = EvidenceCorroborated
		reasons[EvidenceReasonCorroboration] = true
	case positiveArticles > 0:
		ce.State = EvidenceReported
	case rumor:
		ce.State = EvidenceUnverified
		reasons[EvidenceReasonSpeculation] = true
	case unconfirmed:
		ce.State = EvidenceUnverified
	default:
		ce.State = EvidenceUnknown
		reasons[EvidenceReasonNoSignal] = true
	}
	if ce.State == EvidenceReported || ce.State == EvidenceCorroborated {
		// Several reports name one origin (issue #344: one reporter
		// repeated by many outlets), whether or not unnamed copies are
		// also present; those add unknown_origin.
		switch {
		case len(identifiedReports) > 1 && ce.Origins == 1:
			reasons[EvidenceReasonSingleOrigin] = true
		case len(positiveReports) > 1 && ce.Origins <= 1 && !unknownOrigin:
			reasons[EvidenceReasonSingleOrigin] = true
		}
		if unknownOrigin {
			reasons[EvidenceReasonUnknownOrigin] = true
		}
	}
	ce.Reasons = sortedKeys(reasons)
	if ce.Reasons == nil {
		ce.Reasons = []string{}
	}
	return ce
}

// NewOutletResolver maps each configured source to its publication, so the
// feeds of one outlet are one origin. Sources without a publication, and
// unknown sources, resolve to their own ID.
func NewOutletResolver(sources []FeedSource) OutletResolver {
	m := make(map[string]string, len(sources))
	for _, s := range sources {
		if p := strings.TrimSpace(s.Publication); p != "" {
			m[NormalizeSourceID(s.ID)] = p
		}
	}
	return func(sourceID string) string {
		return m[NormalizeSourceID(sourceID)]
	}
}
