package domain

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"sort"
	"strings"
)

// Issue #309 (ML-04): deterministic competition classifier.
//
// The NFL relevance gate (issue #177, conf/nfl_relevance.yaml) answers one
// question: is this entry NFL news? With several football competitions
// (conf/leagues.yaml) the gate must answer which supported competitions an
// entry is about, without letting unrelated sports in. The competition
// classifier does that from the same bounded feed metadata (title, the first
// summary_max_runes of the summary, feed categories and the URL path) and a
// versioned ruleset (conf/competition_rules.yaml). It uses no model, network
// call, clock or randomness: identical input, ruleset and catalog always give
// byte-identical results.
//
// One league, the relevance league (`relevance_league:`, the NFL), keeps the
// NFL relevance classifier and the source admission policies (issue #334) as
// its decision, so NFL-only mode behaves exactly as before. Every other
// competition is matched on its own vocabulary and team names:
//
//	primary    a term or explicit team name in the headline or a feed
//	           category: it names the subject
//	secondary  a term in the summary or URL slug, or a URL section: context
//	weak       a weak term or team nickname: never accepts on its own
//
// A competition is active when the registry enables it (a grouping when one
// of its leagues is active). The vocabulary of an inactive competition, the
// `unsupported:` list and the other-sport vocabulary of the NFL ruleset are
// unsupported evidence. The terms of an active competition are released from
// the NFL ruleset's other-sport term lists, so "Buffalo Bills sign CFL star"
// is no longer evidence against the NFL once the CFL is covered. URL sections
// are never released: a /cfl/ URL still rejects the NFL.

// CompetitionOutcome is the outcome of the competition classifier.
type CompetitionOutcome string

const (
	// CompetitionAccepted admits the entry for one or more leagues.
	CompetitionAccepted CompetitionOutcome = "accepted"
	// CompetitionAmbiguous withholds the entry: the evidence is weak or
	// conflicting, or names a grouping without a league (college-only).
	CompetitionAmbiguous CompetitionOutcome = "ambiguous"
	// CompetitionUnsupported drops the entry: it is about no supported
	// competition.
	CompetitionUnsupported CompetitionOutcome = "unsupported"
)

// Stable competition reason codes. Like the relevance reason codes they are
// part of the diagnostics contract: never rename one, add a new code.
const (
	// Evidence codes.
	ReasonLeaguePrimary        = "league_primary_evidence"
	ReasonLeagueSecondary      = "league_secondary_evidence"
	ReasonLeagueURLSection     = "league_url_section"
	ReasonLeagueWeak           = "league_weak_evidence"
	ReasonGroupingEvidence     = "grouping_evidence"
	ReasonUnsupportedPrimary   = "unsupported_primary_evidence"
	ReasonUnsupportedSecondary = "unsupported_secondary_evidence"
	ReasonRelevanceAdmitted    = "relevance_league_admitted"
	ReasonRelevanceAmbiguous   = "relevance_league_ambiguous"
	ReasonRelevanceUnsupported = "relevance_league_inactive"
	ReasonIncidentalLeague     = "incidental_league_mention"
	ReasonGroupingCorroborated = "grouping_corroborated"
	ReasonGroupingOnly         = "grouping_only"
	ReasonMultiLeague          = "multi_league"
	ReasonLeagueEvidence       = "league_evidence"
	ReasonCorroboratedLeague   = "corroborated_league_evidence"
	ReasonExplicitUnsupported  = "explicit_unsupported_evidence"
	ReasonNoSupportedEvidence  = "no_supported_evidence"
	ReasonCompetitionWithheld  = "competition_withheld"
	// ReasonRelevancePolicyOverridden: a dedicated feed's trust admitted the
	// relevance league without evidence of its own, but another active
	// competition names the subject (issue #315), or the source's configured
	// leagues exclude the relevance league (issue #665).
	ReasonRelevancePolicyOverridden = "relevance_league_policy_overridden"
	// ReasonFeedScopeTrusted: a dedicated feed configured for leagues that
	// exclude the relevance league is trusted toward the single active
	// league its hints resolve to (issue #665): an evidence-free entry of
	// an FBS team feed is FBS news, never NFL news on absence of evidence.
	ReasonFeedScopeTrusted = "feed_scope_trusted"
)

// CompetitionTermSet is the vocabulary of one competition of the registry
// (a league or a grouping) in conf/competition_rules.yaml.
type CompetitionTermSet struct {
	// ID is a competition ID of conf/leagues.yaml.
	ID string
	// Terms are explicit phrases: primary evidence in a headline or feed
	// category, secondary in a summary or URL slug.
	Terms []string
	// PathSegments are URL path segments that mark the competition's
	// section (secondary evidence).
	PathSegments []string
	// WeakTerms never accept on their own (multi-sport programs,
	// conferences, nicknames).
	WeakTerms []string
	// WeakTeamNames makes the full names of the competition's teams in
	// conf/teams.yaml weak evidence (a college program's full name also
	// names its basketball team). Short names and aliases are always weak.
	WeakTeamNames bool
	// TeamSportQualifiers are sport words ("football") that, written right
	// after a team's full name or one of its aliases, name that team's
	// program in this competition (issue #315): "Nebraska football" is
	// explicit evidence where "Nebraska" alone also names a basketball team.
	// The short name is never qualified: a nickname shared with another
	// league ("Eagles football") would turn that league's story into this
	// competition's. Leagues only.
	TeamSportQualifiers []string
}

// CompetitionRules is the versioned competition ruleset.
type CompetitionRules struct {
	// Version identifies the ruleset; it is reported with every decision.
	Version string
	// RelevanceLeague is the league decided by the NFL relevance ruleset.
	RelevanceLeague string
	// IncidentalPrefixes make an immediately following competition mention
	// background ("former CFL star").
	IncidentalPrefixes []string
	// UnsupportedTerms and UnsupportedPathSegments are competitions and
	// sports that are never covered (other sports, NCAA basketball, U Sports).
	UnsupportedTerms        []string
	UnsupportedPathSegments []string
	// Competitions are the per-competition vocabularies.
	Competitions []CompetitionTermSet
}

// CompetitionInput is the metadata the competition classifier reads.
type CompetitionInput struct {
	RelevanceInput
	// Hints are the source's configured leagues (feed scope): a prior for
	// the primary league, never proof of a competition.
	Hints []string
	// Policy is the source's admission policy for the relevance league.
	Policy AdmissionPolicy
}

// CompetitionResult is the explainable decision for one entry.
type CompetitionResult struct {
	Outcome CompetitionOutcome `json:"outcome"`
	// Leagues are the accepted leagues, strongest first then in registry
	// order. Empty unless the outcome is accepted.
	Leagues []string `json:"leagues,omitempty"`
	// Primary is the league the entry is mainly about: the strongest league
	// the source is configured for, else the strongest league.
	Primary string `json:"primary,omitempty"`
	// Groupings are groupings with evidence that no league of theirs could
	// be resolved from (the college-only state: NCAA without a division).
	Groupings []string `json:"groupings,omitempty"`
	// Reasons are the sorted evidence and outcome codes.
	Reasons []string `json:"reasons"`
	// Evidence is the sorted "competition/field:term" evidence.
	Evidence []string `json:"evidence,omitempty"`
	// RulesetVersion is the competition ruleset version.
	RulesetVersion string `json:"ruleset_version"`
	// CatalogDigest fingerprints the compiled classification catalog (the
	// active competitions, their vocabularies and team names).
	CatalogDigest string `json:"catalog_digest"`
	// Relevance is the relevance league's own classification, and
	// RelevanceAdmission what the source's admission policy made of it.
	Relevance          RelevanceResult   `json:"relevance"`
	RelevanceAdmission RelevanceDecision `json:"relevance_admission"`
}

// Admitted reports whether the entry is admitted.
func (r CompetitionResult) Admitted() bool { return r.Outcome == CompetitionAccepted }

// RelevanceDecision maps the outcome to the gate's three-way decision
// (admitted, rejected, withheld) used by the per-source counters.
func (r CompetitionResult) RelevanceDecision() RelevanceDecision {
	switch r.Outcome {
	case CompetitionAccepted:
		return RelevanceAcceptNFL
	case CompetitionUnsupported:
		return RelevanceRejectNonNFL
	default:
		return RelevanceAmbiguous
	}
}

// competitionVocab is one compiled competition.
type competitionVocab struct {
	id       string
	grouping bool
	active   bool
	leaves   []string // leagues of a grouping
	terms    []string // normalized explicit phrases
	segments []string
	weak     []string
}

// CompetitionClassifier applies a CompetitionRules ruleset. It is immutable
// after construction and safe for concurrent use.
type CompetitionClassifier struct {
	version         string
	digest          string
	registry        *CompetitionRegistry
	relevanceLeague string
	relevanceActive bool
	relevance       *RelevanceClassifier
	vocabs          []competitionVocab // registry definition order
	unsupported     []string           // normalized phrases
	unsupportedSegs map[string]bool
	knownSegs       map[string]bool // every section segment (slug excludes them)
	prefixes        [][]string
	maskPhrases     [][]string // phrases a prefix can make incidental, longest first
}

// NewCompetitionClassifier validates the ruleset against the registry and
// builds the classifier. relevance is the NFL relevance ruleset; teams are
// the teams of conf/teams.yaml (a team without a league belongs to the
// relevance league).
func NewCompetitionClassifier(rules CompetitionRules, relevance RelevanceRules, reg *CompetitionRegistry, teams []Team) (*CompetitionClassifier, error) {
	errf := func(format string, a ...any) error {
		return fmt.Errorf("competition ruleset: "+format, a...)
	}
	if strings.TrimSpace(rules.Version) == "" {
		return nil, errf("version is required")
	}
	if reg == nil {
		return nil, errf("a competition registry (conf/leagues.yaml) is required")
	}
	rl := strings.TrimSpace(rules.RelevanceLeague)
	if c, ok := reg.Get(rl); !ok || c.Kind != CompetitionLeague {
		return nil, errf("relevance_league %q must be a league of the competition registry", rules.RelevanceLeague)
	}
	cc := &CompetitionClassifier{
		version:         strings.TrimSpace(rules.Version),
		registry:        reg,
		relevanceLeague: rl,
		relevanceActive: reg.IsActive(rl),
		unsupportedSegs: map[string]bool{},
		knownSegs:       map[string]bool{},
	}

	// Phrases claimed by the relevance ruleset itself can never belong to
	// another competition.
	nflOwned := map[string]bool{}
	for _, t := range relevance.NFLTerms {
		nflOwned[NormalizeRelevanceText(t)] = true
	}
	nflSegs := map[string]bool{}
	for _, s := range relevance.NFLPathSegments {
		nflSegs[strings.ToLower(strings.TrimSpace(s))] = true
	}

	owner := map[string]string{} // explicit phrase or segment -> owner
	claim := func(key, who string) error {
		if prev, ok := owner[key]; ok && prev != who {
			return errf("%s is claimed by both %s and %s", key, prev, who)
		}
		owner[key] = who
		return nil
	}

	byID := map[string]*CompetitionTermSet{}
	for i := range rules.Competitions {
		set := &rules.Competitions[i]
		id := strings.TrimSpace(set.ID)
		c, ok := reg.Get(id)
		if !ok {
			return nil, errf("unknown competition %q", set.ID)
		}
		if id == rl {
			return nil, errf("competition %q is the relevance league: its vocabulary lives in the relevance ruleset", id)
		}
		if _, dup := byID[id]; dup {
			return nil, errf("competition %q is listed twice", id)
		}
		if c.Kind == CompetitionGrouping && set.WeakTeamNames {
			return nil, errf("competition %q: weak_team_names applies to leagues only", id)
		}
		if c.Kind == CompetitionGrouping && len(set.TeamSportQualifiers) > 0 {
			return nil, errf("competition %q: team_sport_qualifiers applies to leagues only", id)
		}
		byID[id] = set
	}

	// Team names of every league but the relevance league, by league.
	teamTerms := map[string][]string{}
	teamWeak := map[string][]string{}
	var relevanceTeams []Team
	for _, tm := range teams {
		if tm.League == "" || tm.League == rl {
			relevanceTeams = append(relevanceTeams, tm)
			continue
		}
		if c, ok := reg.Get(tm.League); !ok || c.Kind != CompetitionLeague {
			continue
		}
		if name := strings.TrimSpace(tm.Name); name != "" {
			if set := byID[tm.League]; set != nil && set.WeakTeamNames {
				teamWeak[tm.League] = append(teamWeak[tm.League], name)
			} else {
				teamTerms[tm.League] = append(teamTerms[tm.League], name)
			}
		}
		for _, alias := range append([]string{tm.ShortName}, tm.Aliases...) {
			if strings.TrimSpace(alias) != "" {
				teamWeak[tm.League] = append(teamWeak[tm.League], alias)
			}
		}
		if set := byID[tm.League]; set != nil {
			teamTerms[tm.League] = append(teamTerms[tm.League], qualifiedTeamNames(tm, set.TeamSportQualifiers)...)
		}
	}

	norm := func(list []string, field, id string) ([]string, error) {
		seen := map[string]bool{}
		var out []string
		for _, raw := range list {
			p := NormalizeRelevanceText(raw)
			if p == "" {
				return nil, errf("%s: empty %s entry %q", id, field, raw)
			}
			if !seen[p] {
				seen[p] = true
				out = append(out, p)
			}
		}
		sort.Strings(out)
		return out, nil
	}

	for _, comp := range reg.All() {
		set := byID[comp.ID]
		if set == nil && len(teamTerms[comp.ID]) == 0 && len(teamWeak[comp.ID]) == 0 {
			continue
		}
		if comp.ID == rl {
			continue
		}
		if set == nil {
			set = &CompetitionTermSet{ID: comp.ID}
		}
		v := competitionVocab{id: comp.ID, grouping: comp.Kind == CompetitionGrouping}
		if v.grouping {
			v.leaves, _ = reg.Expand([]string{comp.ID})
			v.active = reg.AnyActive(v.leaves)
		} else {
			v.leaves = []string{comp.ID}
			v.active = reg.IsActive(comp.ID)
		}
		var err error
		if v.terms, err = norm(append(append([]string(nil), set.Terms...), teamTerms[comp.ID]...), "terms", comp.ID); err != nil {
			return nil, err
		}
		if v.weak, err = norm(append(append([]string(nil), set.WeakTerms...), teamWeak[comp.ID]...), "weak_terms", comp.ID); err != nil {
			return nil, err
		}
		for _, p := range v.terms {
			if nflOwned[p] {
				return nil, errf("%s: term %q is an NFL term of the relevance ruleset", comp.ID, p)
			}
			if err := claim("term "+p, comp.ID); err != nil {
				return nil, err
			}
		}
		for _, raw := range set.PathSegments {
			s := strings.ToLower(strings.TrimSpace(raw))
			if s == "" {
				return nil, errf("%s: empty path_segments entry", comp.ID)
			}
			if nflSegs[s] {
				return nil, errf("%s: path segment %q is an NFL path segment of the relevance ruleset", comp.ID, s)
			}
			if err := claim("path segment "+s, comp.ID); err != nil {
				return nil, err
			}
			v.segments = append(v.segments, s)
		}
		sort.Strings(v.segments)
		cc.vocabs = append(cc.vocabs, v)
	}
	// A weak phrase that is explicit for another competition would be read
	// twice with two strengths: a ruleset error.
	for _, v := range cc.vocabs {
		for _, p := range v.weak {
			if who, ok := owner["term "+p]; ok {
				return nil, errf("%s: weak term %q is an explicit term of %s", v.id, p, who)
			}
		}
	}

	// Terms of active competitions are released from the NFL ruleset's
	// other-sport term lists; what stays there is unsupported evidence.
	released := map[string]bool{}
	releasedSegs := map[string]bool{}
	for _, v := range cc.vocabs {
		if !v.active {
			continue
		}
		for _, p := range v.terms {
			released[p] = true
		}
		for _, s := range v.segments {
			releasedSegs[s] = true
		}
	}
	keep := func(list []string) []string {
		var out []string
		for _, t := range list {
			if !released[NormalizeRelevanceText(t)] {
				out = append(out, t)
			}
		}
		return out
	}
	adjusted := relevance
	adjusted.NonNFLTerms = keep(relevance.NonNFLTerms)
	adjusted.OtherSportTeams = keep(relevance.OtherSportTeams)
	rc, err := NewRelevanceClassifier(adjusted, relevanceTeams)
	if err != nil {
		return nil, fmt.Errorf("competition ruleset: relevance league %s: %w", rl, err)
	}
	cc.relevance = rc

	// Unsupported vocabulary: the explicit list, the NFL ruleset's remaining
	// other-sport lists, and every inactive competition.
	// A weak hint of an active competition ("big ten") stays other-sport
	// evidence for the relevance league but is not unsupported evidence for
	// the other competitions.
	activeWeak := map[string]bool{}
	anyWeak := map[string]string{}
	for _, v := range cc.vocabs {
		for _, p := range v.weak {
			anyWeak[p] = v.id
			if v.active {
				activeWeak[p] = true
			}
		}
	}
	var unsupported []string
	unsupported = append(unsupported, rules.UnsupportedTerms...)
	for _, t := range append(append([]string(nil), adjusted.NonNFLTerms...), adjusted.OtherSportTeams...) {
		if !activeWeak[NormalizeRelevanceText(t)] {
			unsupported = append(unsupported, t)
		}
	}
	for _, raw := range rules.UnsupportedTerms {
		p := NormalizeRelevanceText(raw)
		if who, ok := owner["term "+p]; ok {
			return nil, errf("unsupported term %q is a term of %s", p, who)
		}
		if who, ok := anyWeak[p]; ok {
			return nil, errf("unsupported term %q is a weak term of %s", p, who)
		}
	}
	// URL sections are never released from the relevance ruleset (a /cfl/
	// URL is still no NFL news); they are only not unsupported evidence for
	// the active competitions that claim them.
	segs := append([]string(nil), rules.UnsupportedPathSegments...)
	for _, s := range relevance.NonNFLPathSegments {
		if !releasedSegs[strings.ToLower(strings.TrimSpace(s))] {
			segs = append(segs, s)
		}
	}
	for _, raw := range rules.UnsupportedPathSegments {
		s := strings.ToLower(strings.TrimSpace(raw))
		if who, ok := owner["path segment "+s]; ok {
			return nil, errf("unsupported path segment %q is a segment of %s", s, who)
		}
	}
	for _, v := range cc.vocabs {
		if v.active {
			continue
		}
		unsupported = append(unsupported, v.terms...)
		segs = append(segs, v.segments...)
	}
	if cc.unsupported, err = norm(unsupported, "unsupported terms", "unsupported"); err != nil {
		return nil, err
	}
	for _, raw := range segs {
		s := strings.ToLower(strings.TrimSpace(raw))
		if s == "" {
			return nil, errf("unsupported: empty path segment")
		}
		cc.unsupportedSegs[s] = true
	}
	for s := range cc.unsupportedSegs {
		cc.knownSegs[s] = true
	}
	for _, v := range cc.vocabs {
		for _, s := range v.segments {
			cc.knownSegs[s] = true
		}
	}
	for _, s := range relevance.NFLPathSegments {
		cc.knownSegs[strings.ToLower(strings.TrimSpace(s))] = true
	}

	prefixes, err := norm(rules.IncidentalPrefixes, "incidental_prefixes", "ruleset")
	if err != nil {
		return nil, err
	}
	for _, p := range prefixes {
		if _, ok := owner["term "+p]; ok {
			return nil, errf("incidental prefix %q is also a competition term", p)
		}
		cc.prefixes = append(cc.prefixes, strings.Fields(p))
	}
	seenMask := map[string]bool{}
	addMask := func(list []string) {
		for _, p := range list {
			if !seenMask[p] {
				seenMask[p] = true
				cc.maskPhrases = append(cc.maskPhrases, strings.Fields(p))
			}
		}
	}
	for _, v := range cc.vocabs {
		addMask(v.terms)
		addMask(v.weak)
	}
	addMask(cc.unsupported)
	sort.Slice(cc.maskPhrases, func(i, j int) bool {
		a, b := cc.maskPhrases[i], cc.maskPhrases[j]
		if len(a) != len(b) {
			return len(a) > len(b)
		}
		return strings.Join(a, " ") < strings.Join(b, " ")
	})
	cc.digest = cc.computeDigest()
	return cc, nil
}

// computeDigest fingerprints the compiled catalog: a canonical, sorted
// serialization hashed with SHA-256, so it is identical on every host.
func (c *CompetitionClassifier) computeDigest() string {
	var b strings.Builder
	fmt.Fprintf(&b, "ruleset=%s\nrelevance=%s:%s:%t\n", c.version, c.relevanceLeague, c.relevance.Version(), c.relevanceActive)
	for _, v := range c.vocabs {
		fmt.Fprintf(&b, "competition=%s grouping=%t active=%t leaves=%s\n", v.id, v.grouping, v.active, strings.Join(v.leaves, ","))
		fmt.Fprintf(&b, " terms=%s\n segments=%s\n weak=%s\n", strings.Join(v.terms, "|"), strings.Join(v.segments, "|"), strings.Join(v.weak, "|"))
	}
	fmt.Fprintf(&b, "unsupported=%s\n", strings.Join(c.unsupported, "|"))
	segs := make([]string, 0, len(c.unsupportedSegs))
	for s := range c.unsupportedSegs {
		segs = append(segs, s)
	}
	sort.Strings(segs)
	fmt.Fprintf(&b, "unsupported_segments=%s\n", strings.Join(segs, "|"))
	for _, p := range c.prefixes {
		fmt.Fprintf(&b, "prefix=%s\n", strings.Join(p, " "))
	}
	sum := sha256.Sum256([]byte(b.String()))
	return hex.EncodeToString(sum[:8])
}

// Version returns the competition ruleset version.
func (c *CompetitionClassifier) Version() string { return c.version }

// CatalogDigest returns the fingerprint of the compiled catalog.
func (c *CompetitionClassifier) CatalogDigest() string { return c.digest }

// RelevanceVersion returns the version of the relevance league's ruleset.
func (c *CompetitionClassifier) RelevanceVersion() string { return c.relevance.Version() }

// Relevance returns the relevance league's classifier as the competition
// classifier builds it (other-sport lists without the active competitions'
// vocabulary).
func (c *CompetitionClassifier) Relevance() *RelevanceClassifier { return c.relevance }

// maskIncidental masks every competition mention introduced by an incidental
// prefix and returns the masked text and the masked phrases.
func (c *CompetitionClassifier) maskIncidental(text string) (string, []string) {
	if len(c.prefixes) == 0 || text == "" {
		return text, nil
	}
	toks := strings.Fields(text)
	var masked []string
	for i := 1; i < len(toks); i++ {
		prefixed := false
		for _, p := range c.prefixes {
			if len(p) <= i && tokensEqual(toks[i-len(p):i], p) {
				prefixed = true
				break
			}
		}
		if !prefixed {
			continue
		}
		for _, p := range c.maskPhrases {
			n := len(p)
			if i+n > len(toks) || !tokensEqual(toks[i:i+n], p) {
				continue
			}
			masked = append(masked, strings.Join(p, " "))
			for j := i; j < i+n; j++ {
				toks[j] = incidentalToken
			}
			i += n - 1
			break
		}
	}
	if len(masked) == 0 {
		return text, nil
	}
	return strings.Join(toks, " "), masked
}

// leagueEvidence is what was found for one competition.
type leagueEvidence struct {
	primary, summary, section, slug, weak bool
	titleWeak                             bool     // a weak hint in the headline
	weakHits                              []string // the weak phrases matched, in vocabulary order
}

func (e leagueEvidence) any() bool { return e.primary || e.summary || e.section || e.slug || e.weak }

// Classify decides which supported competitions an entry is about. Rules,
// first match wins:
//
//  1. No metadata at all: ambiguous (empty_input).
//  2. The relevance league is admitted under the source's policy, and/or
//     other active leagues have primary evidence: accepted for all of them.
//     Unsupported primary evidence withholds the other leagues
//     (conflicting_primary_topic); with no league left the entry is
//     ambiguous. A dedicated feed's policy trust is overridden when the
//     relevance league has no evidence of its own and another active
//     competition or grouping has primary evidence, or when the source's
//     configured leagues exclude the relevance league (issue #665): a
//     college team feed is never trusted toward the NFL on absence of
//     evidence. When such a feed's hints resolve to exactly one active
//     league, that league joins as feed-scope evidence
//     (feed_scope_trusted).
//  3. The relevance league is ambiguous: ambiguous.
//  4. Unsupported primary evidence: unsupported.
//  5. Secondary evidence of one active league, from the summary or from a
//     URL section or slug corroborated by a weak hint of the same league:
//     accepted, unless there is unsupported secondary evidence or a second
//     league (ambiguous, conflicting_evidence).
//  6. Evidence of an active grouping: accepted for its league when weak
//     hints point to exactly one of its active leagues
//     (grouping_corroborated); otherwise ambiguous (grouping_only, the
//     college-only state: a division is never assigned arbitrarily).
//  7. Weak or uncorroborated URL evidence of an active league: ambiguous.
//  8. Otherwise unsupported (explicit_unsupported_evidence or
//     no_supported_evidence).
func (c *CompetitionClassifier) Classify(in CompetitionInput) CompetitionResult {
	policy := in.Policy
	if _, err := ParseAdmissionPolicy(string(policy)); err != nil {
		policy = AdmissionStrict
	}
	rel := c.relevance.Classify(in.RelevanceInput)
	relAdmit := policy.Admit(rel)

	title := NormalizeRelevanceText(in.Title)
	summary := NormalizeRelevanceText(truncateRunes(in.Summary, c.relevance.summaryRunes))
	var tags []string
	for _, t := range in.Tags {
		if n := NormalizeRelevanceText(t); n != "" {
			tags = append(tags, n)
		}
	}
	sort.Strings(tags)
	if len(tags) > maxRelevanceTags {
		tags = tags[:maxRelevanceTags]
	}
	segs := urlPathSegments(in.URL)
	var slugParts []string
	segSet := map[string]bool{}
	for _, s := range segs {
		segSet[s] = true
		if !c.knownSegs[s] {
			slugParts = append(slugParts, s)
		}
	}
	slug := truncateTokens(NormalizeRelevanceText(strings.Join(slugParts, " ")), maxRelevanceSlugTokens)

	reasons := map[string]bool{}
	evidence := map[string]bool{}
	note := func(reason, who, field, term string) {
		reasons[reason] = true
		evidence[who+"/"+field+":"+term] = true
	}

	title, titleMasked := c.maskIncidental(title)
	summary, summaryMasked := c.maskIncidental(summary)
	for _, p := range titleMasked {
		note(ReasonIncidentalLeague, "context", "title-incidental", p)
	}
	for _, p := range summaryMasked {
		note(ReasonIncidentalLeague, "context", "summary-incidental", p)
	}

	inPrimary := func(p string) (string, bool) {
		if hasRelevancePhrase(title, p) {
			return "title", true
		}
		for _, tag := range tags {
			if hasRelevancePhrase(tag, p) {
				return "tag", true
			}
		}
		return "", false
	}

	found := make([]leagueEvidence, len(c.vocabs))
	for i, v := range c.vocabs {
		if !v.active {
			continue
		}
		e := &found[i]
		for _, p := range v.terms {
			if field, ok := inPrimary(p); ok {
				e.primary = true
				note(ReasonLeaguePrimary, v.id, field, p)
			}
			if hasRelevancePhrase(summary, p) {
				e.summary = true
				note(ReasonLeagueSecondary, v.id, "summary", p)
			}
			if hasRelevancePhrase(slug, p) {
				e.slug = true
				note(ReasonLeagueSecondary, v.id, "slug", p)
			}
		}
		for _, s := range v.segments {
			if segSet[s] {
				e.section = true
				note(ReasonLeagueURLSection, v.id, "url", s)
			}
		}
		for _, p := range v.weak {
			hit := false
			for _, f := range []struct{ name, text string }{{"title", title}, {"summary", summary}, {"slug", slug}} {
				if hasRelevancePhrase(f.text, p) {
					hit = true
					e.titleWeak = e.titleWeak || f.name == "title"
					note(ReasonLeagueWeak, v.id, f.name, p)
				}
			}
			for _, tag := range tags {
				if hasRelevancePhrase(tag, p) {
					hit = true
					note(ReasonLeagueWeak, v.id, "tag", p)
				}
			}
			if hit {
				e.weak = true
				e.weakHits = append(e.weakHits, p)
			}
		}
	}

	var unsupportedPrimary, unsupportedSecondary bool
	for _, p := range c.unsupported {
		if field, ok := inPrimary(p); ok {
			unsupportedPrimary = true
			note(ReasonUnsupportedPrimary, "unsupported", field, p)
		}
		for _, f := range []struct{ name, text string }{{"summary", summary}, {"slug", slug}} {
			if hasRelevancePhrase(f.text, p) {
				unsupportedSecondary = true
				note(ReasonUnsupportedSecondary, "unsupported", f.name, p)
			}
		}
	}
	for _, s := range segs {
		if c.unsupportedSegs[s] {
			unsupportedSecondary = true
			note(ReasonUnsupportedSecondary, "unsupported", "url", s)
		}
	}

	// The relevance league.
	relAccepted := false
	switch {
	case relAdmit == RelevanceAcceptNFL && c.relevanceActive:
		relAccepted = true
		reasons[ReasonRelevanceAdmitted] = true
	case relAdmit == RelevanceAcceptNFL:
		// An inactive relevance league is an unsupported competition.
		unsupportedPrimary = true
		reasons[ReasonRelevanceUnsupported] = true
	case relAdmit == RelevanceAmbiguous && c.relevanceActive:
		reasons[ReasonRelevanceAmbiguous] = true
	}

	// A relevance league that is ambiguous only because of generic
	// football words ("football", "quarterback") names no competition: it
	// does not withhold corroborated evidence of another league.
	relGeneric := relAdmit == RelevanceAmbiguous && genericRelevanceAmbiguity(rel)

	// Feed-scope trust (issue #665): a dedicated feed whose configured
	// leagues exclude the relevance league is never trusted toward the
	// relevance league on absence of evidence. When its hints resolve to
	// exactly one active league, that league is the feed's scope and the
	// entry carries it as evidence of its own; when they resolve to none
	// (an inactive league, or a grouping spanning several), the trust is
	// simply dropped and the normal evidence rules decide.
	scopeTrust := false
	feedScope := ""
	if policy.Dedicated() && rel.Decision != RelevanceAcceptNFL && len(in.Hints) > 0 && !hintsInclude(in.Hints, c.relevanceLeague) {
		scopeTrust = true
		feedScope = c.feedScopeLeague(in.Hints)
		if feedScope != "" {
			found[c.vocabIndex(feedScope)].summary = true
			note(ReasonFeedScopeTrusted, feedScope, "feed-scope", feedScope)
		}
	}

	var primaryLeagues, secondaryLeagues, weakLeagues, headlineLeagues []string
	var groupings []string
	groupingWeak := map[string][]string{} // grouping -> active leagues with weak hints
	for i, v := range c.vocabs {
		e := found[i]
		if !v.active || !e.any() {
			continue
		}
		if v.grouping {
			if e.primary || e.summary || e.section || e.slug {
				groupings = append(groupings, v.id)
				reasons[ReasonGroupingEvidence] = true
			}
			continue
		}
		switch {
		case e.primary:
			primaryLeagues = append(primaryLeagues, v.id)
		case e.summary || ((e.section || e.slug) && e.weak):
			secondaryLeagues = append(secondaryLeagues, v.id)
			if e.titleWeak {
				// The headline names a team of the league and the
				// summary or URL confirms the league (draft, signing
				// and transfer stories).
				headlineLeagues = append(headlineLeagues, v.id)
			}
		default:
			weakLeagues = append(weakLeagues, v.id)
		}
	}
	for _, g := range groupings {
		groupingWeak[g] = c.discriminatingLeaves(g, found)
	}

	// A dedicated feed is trusted to be about the relevance league only
	// while nothing names another subject (issue #315). Enabling a
	// competition releases its terms from the NFL ruleset's other-sport
	// lists, so "Heisman Trophy finalists announced" in an NFL section feed
	// no longer trips the policy's negative check. When the relevance league
	// has no evidence of its own (only the policy admitted it) and another
	// active competition or grouping has primary evidence, the entry is that
	// competition's: the relevance league falls back to its strict decision.
	// The trust is also overridden when the source's configured leagues
	// exclude the relevance league (issue #665): a college team feed is
	// never trusted toward the NFL on absence of evidence.
	if relAccepted && rel.Decision != RelevanceAcceptNFL && (len(primaryLeagues) > 0 || c.groupingPrimary(found) || scopeTrust) {
		relAccepted = false
		delete(reasons, ReasonRelevanceAdmitted)
		reasons[ReasonRelevancePolicyOverridden] = true
		relAdmit = AdmissionStrict.Admit(rel)
		relGeneric = relAdmit == RelevanceAmbiguous && genericRelevanceAmbiguity(rel)
	}

	// Corroborated evidence of another league that generic-only relevance
	// ambiguity must not withhold.
	otherCorroborated := relGeneric && (len(secondaryLeagues) > 0 || c.corroboratedGrouping(groupings, groupingWeak) != "")

	res := CompetitionResult{
		RulesetVersion:     c.version,
		CatalogDigest:      c.digest,
		Relevance:          rel,
		RelevanceAdmission: relAdmit,
	}
	var leagues []string
	var outcome string
	empty := title == "" && summary == "" && len(tags) == 0 && len(segs) == 0 &&
		len(titleMasked) == 0 && len(summaryMasked) == 0
	switch {
	case empty:
		res.Outcome, outcome = CompetitionAmbiguous, ReasonEmptyInput
	case relAccepted || len(primaryLeagues) > 0:
		others := primaryLeagues
		if !unsupportedPrimary && !unsupportedSecondary {
			others = append(append([]string(nil), others...), headlineLeagues...)
		}
		if len(others) > 0 && unsupportedPrimary {
			reasons[ReasonConflictingPrimary] = true
			others = nil
		}
		if relAccepted {
			leagues = append(leagues, c.relevanceLeague)
		}
		leagues = append(leagues, others...)
		if len(leagues) == 0 {
			res.Outcome, outcome = CompetitionAmbiguous, ReasonConflictingPrimary
			break
		}
		res.Outcome, outcome = CompetitionAccepted, ReasonLeagueEvidence
		if len(leagues) > 1 {
			outcome = ReasonMultiLeague
		}
	case relAdmit == RelevanceAmbiguous && c.relevanceActive && !otherCorroborated:
		res.Outcome, outcome = CompetitionAmbiguous, ReasonCompetitionWithheld
		res.Groupings = groupings
	case unsupportedPrimary:
		res.Outcome, outcome = CompetitionUnsupported, ReasonExplicitUnsupported
	case len(secondaryLeagues) > 0:
		if unsupportedSecondary || len(secondaryLeagues) > 1 {
			res.Outcome, outcome = CompetitionAmbiguous, ReasonConflicting
			break
		}
		leagues = secondaryLeagues
		res.Outcome, outcome = CompetitionAccepted, ReasonCorroboratedLeague
	case len(groupings) > 0:
		if l := c.corroboratedGrouping(groupings, groupingWeak); l != "" && !unsupportedSecondary {
			leagues = []string{l}
			res.Outcome, outcome = CompetitionAccepted, ReasonGroupingCorroborated
			break
		}
		res.Groupings = groupings
		res.Outcome, outcome = CompetitionAmbiguous, ReasonGroupingOnly
	case len(weakLeagues) > 0:
		res.Outcome, outcome = CompetitionAmbiguous, ReasonWeakOnly
	case relAdmit == RelevanceAmbiguous && c.relevanceActive:
		res.Outcome, outcome = CompetitionAmbiguous, ReasonCompetitionWithheld
	case unsupportedSecondary:
		res.Outcome, outcome = CompetitionUnsupported, ReasonExplicitUnsupported
	default:
		res.Outcome, outcome = CompetitionUnsupported, ReasonNoSupportedEvidence
	}
	reasons[outcome] = true

	if res.Outcome == CompetitionAccepted {
		res.Leagues = c.orderLeagues(leagues, primaryLeagues)
		hinted := map[string]bool{}
		for _, h := range in.Hints {
			hinted[h] = true
		}
		for _, l := range res.Leagues {
			if hinted[l] {
				res.Primary = l
				break
			}
		}
		if res.Primary == "" {
			res.Primary = res.Leagues[0]
		}
	}
	res.Reasons = sortedKeys(reasons)
	res.Evidence = sortedKeys(evidence)
	return res
}

// hintsInclude reports whether the source's hints name the competition.
func hintsInclude(hints []string, id string) bool {
	for _, h := range hints {
		if h == id {
			return true
		}
	}
	return false
}

// feedScopeLeague returns the single active league the hints resolve to
// (issue #665): an active league hint resolves to itself, a grouping hint
// to its active leagues. More than one league, or none, resolves to "":
// the feed's scope names no single competition and no trust is granted.
func (c *CompetitionClassifier) feedScopeLeague(hints []string) string {
	leagues := map[string]bool{}
	for _, h := range hints {
		i := c.vocabIndex(h)
		if i < 0 {
			continue
		}
		v := &c.vocabs[i]
		if v.grouping {
			if !v.active {
				continue
			}
			for _, l := range v.leaves {
				if j := c.vocabIndex(l); j >= 0 && c.vocabs[j].active {
					leagues[l] = true
				}
			}
			continue
		}
		if v.active {
			leagues[v.id] = true
		}
	}
	if len(leagues) != 1 {
		return ""
	}
	for l := range leagues {
		return l
	}
	return ""
}

// corroboratedGrouping returns the single league that grouping evidence
// resolves to: weak hints of exactly one active league of exactly one
// grouping with evidence. Otherwise "" (the division is not guessed).
func (c *CompetitionClassifier) corroboratedGrouping(groupings []string, weak map[string][]string) string {
	var out []string
	for _, g := range groupings {
		if len(weak[g]) == 1 {
			out = append(out, weak[g][0])
		}
	}
	if len(out) != 1 {
		return ""
	}
	return out[0]
}

// genericRelevanceAmbiguity reports whether the relevance league's result
// is ambiguous only because of generic football words.
func genericRelevanceAmbiguity(r RelevanceResult) bool {
	if r.Decision != RelevanceAmbiguous {
		return false
	}
	for _, code := range r.Reasons {
		if code != ReasonWeakOnly && code != ReasonWeakFootballTerm {
			return false
		}
	}
	return true
}

// vocabIndex returns the index of a competition's vocabulary.
func (c *CompetitionClassifier) vocabIndex(id string) int {
	for i, v := range c.vocabs {
		if v.id == id {
			return i
		}
	}
	return -1
}

// orderLeagues returns the accepted leagues strongest first: the relevance
// league (admitted by its own classifier) and leagues with primary evidence,
// then the others, each tier in registry definition order.
func (c *CompetitionClassifier) orderLeagues(leagues, primary []string) []string {
	want := map[string]bool{}
	for _, l := range leagues {
		want[l] = true
	}
	strong := map[string]bool{c.relevanceLeague: true}
	for _, l := range primary {
		strong[l] = true
	}
	var first, rest []string
	for _, id := range c.registry.Leagues() {
		if !want[id] {
			continue
		}
		if strong[id] {
			first = append(first, id)
		} else {
			rest = append(rest, id)
		}
	}
	return append(first, rest...)
}

// competitionOutcomeReasons are the outcome codes of a CompetitionResult;
// exactly one is present in every result.
var competitionOutcomeReasons = map[string]bool{
	ReasonEmptyInput:           true,
	ReasonConflictingPrimary:   true,
	ReasonLeagueEvidence:       true,
	ReasonMultiLeague:          true,
	ReasonCompetitionWithheld:  true,
	ReasonExplicitUnsupported:  true,
	ReasonConflicting:          true,
	ReasonCorroboratedLeague:   true,
	ReasonGroupingCorroborated: true,
	ReasonGroupingOnly:         true,
	ReasonWeakOnly:             true,
	ReasonNoSupportedEvidence:  true,
}

// OutcomeReason returns the outcome code of a result. A conflict that
// withheld other leagues while the relevance league was accepted leaves
// conflicting_primary_topic as an extra (evidence) code next to the outcome.
func (r CompetitionResult) OutcomeReason() string {
	for _, code := range r.Reasons {
		if competitionOutcomeReasons[code] && (code != ReasonConflictingPrimary || r.Outcome != CompetitionAccepted) {
			return code
		}
	}
	return ""
}

// CompetitionMembership returns the membership an admitted entry is stored
// with: the source's hints, the accepted leagues (strongest first) and the
// primary league. It is nil unless the entry was accepted.
func (r CompetitionResult) CompetitionMembership(hints []string) *CompetitionMembership {
	if r.Outcome != CompetitionAccepted || len(r.Leagues) == 0 {
		return nil
	}
	m := &CompetitionMembership{
		Hints:      append([]string(nil), hints...),
		Classified: append([]string(nil), r.Leagues...),
		Primary:    r.Primary,
	}
	for _, l := range r.Leagues {
		if l != r.Primary {
			m.Related = append(m.Related, l)
		}
	}
	sort.Strings(m.Related)
	return m
}

// CompetitionCounts aggregates competition decisions of one source (per-
// source diagnostics, issue #309). Maps are keyed by stable IDs and codes, so
// their JSON form is deterministic.
type CompetitionCounts struct {
	RulesetVersion string `json:"ruleset_version"`
	CatalogDigest  string `json:"catalog_digest"`
	Classified     int    `json:"classified"`
	Accepted       int    `json:"accepted"`
	Ambiguous      int    `json:"ambiguous"`
	Unsupported    int    `json:"unsupported"`
	// Leagues counts accepted entries per league (an entry about two
	// leagues counts for both); Primary per primary league.
	Leagues map[string]int `json:"leagues,omitempty"`
	Primary map[string]int `json:"primary,omitempty"`
	// Groupings counts withheld entries in the grouping-only (college-only)
	// state, per grouping.
	Groupings map[string]int `json:"groupings,omitempty"`
	// Outcomes counts results by outcome reason code.
	Outcomes map[string]int `json:"outcomes,omitempty"`
}

// Add records one result.
func (c *CompetitionCounts) Add(r CompetitionResult) {
	if c.RulesetVersion == "" {
		c.RulesetVersion, c.CatalogDigest = r.RulesetVersion, r.CatalogDigest
	}
	c.Classified++
	switch r.Outcome {
	case CompetitionAccepted:
		c.Accepted++
		for _, l := range r.Leagues {
			c.Leagues = incr(c.Leagues, l)
		}
		c.Primary = incr(c.Primary, r.Primary)
	case CompetitionUnsupported:
		c.Unsupported++
	default:
		c.Ambiguous++
		for _, g := range r.Groupings {
			c.Groupings = incr(c.Groupings, g)
		}
	}
	if code := r.OutcomeReason(); code != "" {
		c.Outcomes = incr(c.Outcomes, code)
	}
}

// qualifiedTeamNames returns the team's full name and aliases, but not its
// short name, each followed by every sport qualifier ("nebraska cornhuskers
// football", "nebraska football"). An alias equal to the short name is
// skipped as well.
func qualifiedTeamNames(tm Team, qualifiers []string) []string {
	if len(qualifiers) == 0 {
		return nil
	}
	short := NormalizeRelevanceText(tm.ShortName)
	var out []string
	for _, name := range append([]string{tm.Name}, tm.Aliases...) {
		n := NormalizeRelevanceText(name)
		if n == "" || n == short {
			continue
		}
		for _, q := range qualifiers {
			if q = NormalizeRelevanceText(q); q != "" {
				out = append(out, n+" "+q)
			}
		}
	}
	return out
}

// groupingPrimary reports whether an active grouping (NCAA) has primary
// evidence: "Heisman", "college football" in a headline or category.
func (c *CompetitionClassifier) groupingPrimary(found []leagueEvidence) bool {
	for i, v := range c.vocabs {
		if v.grouping && v.active && found[i].primary {
			return true
		}
	}
	return false
}

// discriminatingLeaves returns the active leagues of grouping g that have a
// weak hint no other active league of g shares (issue #316). A nickname two
// divisions share ("Bulldogs": Georgia in FBS, Yale and Samford in FCS)
// cannot choose a division, while "Georgia" or "Georgia Bulldogs" in the same
// entry still can. With only shared hints no division is chosen.
func (c *CompetitionClassifier) discriminatingLeaves(g string, found []leagueEvidence) []string {
	leaves := map[string]bool{}
	for _, leaf := range c.vocabs[c.vocabIndex(g)].leaves {
		leaves[leaf] = true
	}
	matched := map[string]int{} // weak phrase -> leaves of g that matched it
	for i, v := range c.vocabs {
		if v.grouping || !v.active || !leaves[v.id] {
			continue
		}
		seen := map[string]bool{} // a phrase several teams of one league share counts once
		for _, p := range found[i].weakHits {
			if !seen[p] {
				seen[p] = true
				matched[p]++
			}
		}
	}
	var out []string
	for i, v := range c.vocabs {
		if v.grouping || !v.active || !leaves[v.id] {
			continue
		}
		for _, p := range found[i].weakHits {
			if matched[p] == 1 {
				out = append(out, v.id)
				break
			}
		}
	}
	return out
}
