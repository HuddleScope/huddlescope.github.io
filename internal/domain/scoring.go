// Package domain contains core domain models and interfaces.
package domain

import (
	"bytes"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"
)

// EvidenceLevel is the evidence state of an article (issue #340, EVID-01).
// The string forms are stable and documented in docs/evidence.md:
//
//   - unknown:      the metadata says nothing about where the news comes
//     from, or there is no metadata or ruleset (uncertainty preserved).
//   - unverified:   the article presents its news as rumor or speculation,
//     or an official has not confirmed it and nobody is named as a source.
//   - reported:     the news is attributed (a byline, a named journalist or
//     outlet, unnamed sources, "reportedly", an on-record statement).
//   - corroborated: the article cites independent corroboration.
//   - confirmed:    an official actor confirms or announces it.
//
// The integer values are internal; only the strings are exported. New
// states are appended so existing values never change meaning.
type EvidenceLevel int

const (
	EvidenceUnknown EvidenceLevel = iota
	EvidenceUnverified
	EvidenceConfirmed
	EvidenceReported
	EvidenceCorroborated
)

func (e EvidenceLevel) String() string {
	switch e {
	case EvidenceConfirmed:
		return "confirmed"
	case EvidenceUnverified:
		return "unverified"
	case EvidenceReported:
		return "reported"
	case EvidenceCorroborated:
		return "corroborated"
	default:
		return "unknown"
	}
}

// ParseEvidenceLevel parses an exported state string. ok is false for an
// unrecognized value, which maps to EvidenceUnknown.
func ParseEvidenceLevel(s string) (EvidenceLevel, bool) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "confirmed":
		return EvidenceConfirmed, true
	case "unverified":
		return EvidenceUnverified, true
	case "reported":
		return EvidenceReported, true
	case "corroborated":
		return EvidenceCorroborated, true
	case "unknown":
		return EvidenceUnknown, true
	default:
		return EvidenceUnknown, false
	}
}

// MarshalJSON implements json.Marshaler for EvidenceLevel, outputting
// a human-readable string instead of an integer. This ensures Hugo
// templates receive the state string for CSS classes and data attributes.
func (e EvidenceLevel) MarshalJSON() ([]byte, error) {
	return json.Marshal(e.String())
}

// UnmarshalJSON implements json.Unmarshaler for EvidenceLevel. It is
// lenient so older exports keep loading: an unrecognized string, null or
// a legacy integer (0 unknown, 1 unverified, 2 confirmed) never fails;
// anything unrecognized is unknown (uncertainty preserved).
func (e *EvidenceLevel) UnmarshalJSON(data []byte) error {
	var s string
	if err := json.Unmarshal(data, &s); err != nil {
		var n int
		if nerr := json.Unmarshal(data, &n); nerr == nil {
			switch EvidenceLevel(n) {
			case EvidenceUnverified, EvidenceConfirmed, EvidenceReported, EvidenceCorroborated:
				*e = EvidenceLevel(n)
			default:
				*e = EvidenceUnknown
			}
			return nil
		}
		if string(bytes.TrimSpace(data)) == "null" {
			*e = EvidenceUnknown
			return nil
		}
		return err
	}
	*e, _ = ParseEvidenceLevel(s)
	return nil
}

// ScorePolicy holds scoring configuration with documented defaults.
// All weights sum to 1.0 for a normalized 0-100 score.
type ScorePolicy struct {
	// Freshness: decay half-life in hours (0 = no decay)
	FreshnessHalfLife time.Duration
	// Component weights (must sum to 1.0)
	FreshnessWeight       float64
	SourceDiversityWeight float64
	ImportanceWeight      float64
	MomentumWeight        float64
	// Syndication caps
	MaxSources     int
	MomentumCap    int
	MomentumWindow time.Duration
	// Evidence multipliers (unverified content receives less weight)
	EvidenceMultiplierConfirmed    float64
	EvidenceMultiplierUnverified   float64
	EvidenceMultiplierUnknown      float64
	EvidenceMultiplierReported     float64
	EvidenceMultiplierCorroborated float64
	// MaxReportsPerOrigin caps how many distinct reports of one origin
	// (outlet or journalist) count toward momentum (issue #28), so one
	// outlet's stream of updates on an event cannot flood its momentum.
	// 0 disables the cap.
	MaxReportsPerOrigin int
	// TopicRepeatPenalty and OutletRepeatPenalty diversify the homepage
	// (issue #28, see Diversify): a story's score is multiplied by
	// (1 - penalty) once for every higher-ranked story about the same
	// subject team, or published only by the same outlet. Values in [0, 1);
	// 0 disables the adjustment.
	TopicRepeatPenalty  float64
	OutletRepeatPenalty float64
	// LeagueRepeatPenalty, LeagueRepeatCap and LeagueFreshWindow keep one
	// high-volume competition from crowding the others off the global
	// homepage (issue #311, see Diversify): a story's score is multiplied
	// by (1 - LeagueRepeatPenalty) once for every higher-ranked story of its
	// primary league, counting at most LeagueRepeatCap of them. The
	// adjustment only applies while at least two leagues have a story last
	// published within LeagueFreshWindow, so a single-league homepage, an
	// off-season league or a quiet day changes nothing: no quota is forced
	// and no story is invented. Penalty in [0, 1); 0 disables it.
	LeagueRepeatPenalty float64
	LeagueRepeatCap     int
	LeagueFreshWindow   time.Duration
}

// DefaultScorePolicy returns default scoring configuration.
func DefaultScorePolicy() ScorePolicy {
	return ScorePolicy{
		FreshnessHalfLife:              12 * time.Hour,
		FreshnessWeight:                0.40,
		SourceDiversityWeight:          0.30,
		ImportanceWeight:               0.20,
		MomentumWeight:                 0.10,
		MaxSources:                     10,
		MomentumCap:                    10,
		MomentumWindow:                 24 * time.Hour,
		EvidenceMultiplierConfirmed:    1.00,
		EvidenceMultiplierUnverified:   0.80,
		EvidenceMultiplierUnknown:      1.00,
		EvidenceMultiplierReported:     1.00,
		EvidenceMultiplierCorroborated: 1.00,
		MaxReportsPerOrigin:            2,
		TopicRepeatPenalty:             0.15,
		OutletRepeatPenalty:            0.10,
		LeagueRepeatPenalty:            0.10,
		LeagueRepeatCap:                5,
		LeagueFreshWindow:              72 * time.Hour,
	}
}

// Validate checks the policy configuration.
func (p *ScorePolicy) Validate() error {
	if p.FreshnessWeight < 0 || p.FreshnessWeight > 1 {
		return fmt.Errorf("freshness weight must be in [0,1]")
	}
	if p.SourceDiversityWeight < 0 || p.SourceDiversityWeight > 1 {
		return fmt.Errorf("source diversity weight must be in [0,1]")
	}
	if p.ImportanceWeight < 0 || p.ImportanceWeight > 1 {
		return fmt.Errorf("importance weight must be in [0,1]")
	}
	if p.MomentumWeight < 0 || p.MomentumWeight > 1 {
		return fmt.Errorf("momentum weight must be in [0,1]")
	}
	sum := p.FreshnessWeight + p.SourceDiversityWeight +
		p.ImportanceWeight + p.MomentumWeight
	if sum < 0.99 || sum > 1.01 {
		return fmt.Errorf("weights must sum to 1.0 (got %.4f)", sum)
	}
	if p.MaxSources <= 0 {
		return fmt.Errorf("max sources must be positive")
	}
	if p.MomentumCap <= 0 {
		return fmt.Errorf("momentum cap must be positive")
	}
	if p.MomentumWindow <= 0 {
		return fmt.Errorf("momentum window must be positive")
	}
	for name, m := range map[string]float64{
		"confirmed":    p.EvidenceMultiplierConfirmed,
		"unverified":   p.EvidenceMultiplierUnverified,
		"unknown":      p.EvidenceMultiplierUnknown,
		"reported":     p.EvidenceMultiplierReported,
		"corroborated": p.EvidenceMultiplierCorroborated,
	} {
		if m < 0 || m > 1 {
			return fmt.Errorf("evidence multiplier %s must be in [0,1]", name)
		}
	}
	if p.MaxReportsPerOrigin < 0 {
		return fmt.Errorf("max reports per origin must not be negative")
	}
	if p.TopicRepeatPenalty < 0 || p.TopicRepeatPenalty >= 1 {
		return fmt.Errorf("topic repeat penalty must be in [0,1)")
	}
	if p.OutletRepeatPenalty < 0 || p.OutletRepeatPenalty >= 1 {
		return fmt.Errorf("outlet repeat penalty must be in [0,1)")
	}
	if p.LeagueRepeatPenalty < 0 || p.LeagueRepeatPenalty >= 1 {
		return fmt.Errorf("league repeat penalty must be in [0,1)")
	}
	if p.LeagueRepeatCap < 0 {
		return fmt.Errorf("league repeat cap must not be negative")
	}
	if p.LeagueRepeatPenalty > 0 && (p.LeagueRepeatCap == 0 || p.LeagueFreshWindow <= 0) {
		return fmt.Errorf("league repeat penalty needs a positive league repeat cap and league fresh window")
	}
	return nil
}

// SourceBreakdown captures the counts ranking uses (issue #341: copies and
// one outlet's or one journalist's reports are never counted twice).
type SourceBreakdown struct {
	// TotalArticles is the number of distinct recent reports: syndicated
	// copies and reprints (same canonical URL or headline) count once.
	TotalArticles int
	// UniqueSources is the number of distinct recent origins: reports from
	// one outlet, or naming the same journalist or outlet, count once.
	// Different feed IDs alone are not independent sources.
	UniqueSources int
	// RawArticles is the number of recent articles before de-duplication
	// (explanation only; never scored).
	RawArticles int
	// MomentumReports is TotalArticles with at most MaxReportsPerOrigin
	// reports counted per origin (issue #28): what momentum scores.
	MomentumReports int
}

// ExtractSourceBreakdown counts a group's recent reports and origins
// without an evidence ruleset or outlet map. Only articles within the
// momentum window are counted.
func ExtractSourceBreakdown(group StoryGroup, now time.Time, window time.Duration) SourceBreakdown {
	return extractSourceBreakdown(nil, nil, group, now, window, 0)
}

func extractSourceBreakdown(c *EvidenceClassifier, outlet OutletResolver, group StoryGroup, now time.Time, window time.Duration, maxPerOrigin int) SourceBreakdown {
	nowMinusWindow := now.Add(-window)
	nowPlusSkew := now.Add(PublicationSkew)
	recent := make([]Article, 0, len(group.Articles))
	for _, a := range group.Articles {
		if published := a.ParsePublishedAtOrZero(); published.After(nowMinusWindow) && !published.After(nowPlusSkew) {
			// Issue #446: substantially future-dated reports never count
			// toward source diversity or momentum.
			recent = append(recent, a)
		}
	}
	if len(recent) == 0 {
		return SourceBreakdown{}
	}
	arts := analyzeGroup(c, recent, outlet)
	reports, origins := countDistinct(arts)
	return SourceBreakdown{
		TotalArticles:   reports,
		UniqueSources:   origins,
		RawArticles:     len(recent),
		MomentumReports: cappedReports(arts, maxPerOrigin),
	}
}

// cappedReports counts distinct reports with at most maxPerOrigin per
// origin; maxPerOrigin <= 0 counts every report.
func cappedReports(arts []groupArticle, maxPerOrigin int) int {
	perOrigin := map[int]map[int]bool{}
	for _, ga := range arts {
		if perOrigin[ga.origin] == nil {
			perOrigin[ga.origin] = map[int]bool{}
		}
		perOrigin[ga.origin][ga.report] = true
	}
	n := 0
	for _, rs := range perOrigin {
		if maxPerOrigin > 0 && len(rs) > maxPerOrigin {
			n += maxPerOrigin
		} else {
			n += len(rs)
		}
	}
	return n
}

// ScoreBreakdown captures per-component values and total score (0-100).
type ScoreBreakdown struct {
	TotalScore           float64 // 0-100
	FreshnessScore       float64 // 0-100
	SourceDiversityScore float64 // 0-100
	ImportanceScore      float64 // 0-100
	MomentumScore        float64 // 0-100
	EvidenceLevel        EvidenceLevel
	// Evidence is the story-level result behind EvidenceLevel (issue #341):
	// per-claim states, reasons, attribution, report and origin counts.
	Evidence GroupEvidence
	// Content is the story's editorial content type (issue #131): its
	// multiplier has been applied to TotalScore. Zero for ordinary content.
	Content ContentMatch
	Notes   []string // human-readable explanation
}

// Scorer computes scores using a policy and deterministic time anchor.
type Scorer struct {
	Policy ScorePolicy
	Now    time.Time
	// ScoreAt pins the instant every time-derived score is evaluated at: the
	// committed state's as-of (issue #580 / SNAP-11). It is deliberately
	// distinct from Now (the generation instant):
	//
	//   - Scoring (freshness decay, momentum window, the diversity league
	//     freshness window) is a property of the COMMITTED STATE, so two
	//     projections of one state must reproduce byte-identical documents
	//     however far apart their packaging instants are. Without the pin,
	//     every export re-decays every score and the published identity churns
	//     every cycle even when no news arrived.
	//   - The guards that must see the present (#446: no public article
	//     timestamp may postdate the generation) keep using Now.
	//
	// The zero time means "evaluate at Now", the behaviour before the pin.
	ScoreAt time.Time
	// Evidence classifies article evidence (conf/evidence.yaml). Nil
	// classifies every story as unknown: without rules nothing is inferred.
	Evidence *EvidenceClassifier
	// Outlets maps a feed source to its owning outlet (configured
	// publication), so one outlet's feeds are one origin (issue #341).
	Outlets OutletResolver
	// Content recognises editorial content types (issue #131, the
	// content_types section of conf/scoring.yaml). Nil treats every story
	// as ordinary content.
	Content *ContentClassifier
}

// NewScorer creates a new Scorer with default policy and current time.
func NewScorer() *Scorer {
	return &Scorer{
		Policy: DefaultScorePolicy(),
		Now:    time.Now().UTC(),
	}
}

// WithPolicy returns a copy of the scorer with the given policy.
// The receiver is not mutated, so a Scorer shared between concurrent
// runs stays safe.
func (s *Scorer) WithPolicy(p ScorePolicy) *Scorer {
	cp := *s
	cp.Policy = p
	return &cp
}

// WithEvidence returns a copy of the scorer with the given evidence
// classifier. The receiver is not mutated.
func (s *Scorer) WithEvidence(c *EvidenceClassifier) *Scorer {
	cp := *s
	cp.Evidence = c
	return &cp
}

// WithOutlets returns a copy of the scorer with the given outlet resolver.
// The receiver is not mutated.
func (s *Scorer) WithOutlets(o OutletResolver) *Scorer {
	cp := *s
	cp.Outlets = o
	return &cp
}

// WithContent returns a copy of the scorer with the given content type
// classifier. The receiver is not mutated.
func (s *Scorer) WithContent(c *ContentClassifier) *Scorer {
	cp := *s
	cp.Content = c
	return &cp
}

// WithTime returns a copy of the scorer with a deterministic time anchor.
// The receiver is not mutated, so a Scorer shared between concurrent
// runs stays safe.
func (s *Scorer) WithTime(t time.Time) *Scorer {
	cp := *s
	cp.Now = t.UTC()
	return &cp
}

// WithScoreAt returns a copy of the scorer that evaluates every time-derived
// score at the committed state's as-of (issue #580 / SNAP-11). The generation
// instant (Now, set by WithTime) is untouched: the guards that compare an
// article against the present keep seeing it.
func (s *Scorer) WithScoreAt(t time.Time) *Scorer {
	cp := *s
	cp.ScoreAt = t.UTC()
	return &cp
}

// instant is the evaluation instant of a time-derived score: the pinned
// committed-state anchor when there is one, the generation instant otherwise.
func (s *Scorer) instant() time.Time {
	if s.ScoreAt.IsZero() {
		return s.Now
	}
	return s.ScoreAt
}

// computeFreshnessScore returns a score [0,100] based on article age.
// Uses exponential decay with the configured half-life.
func (s *Scorer) computeFreshnessScore(firstPublishedAt time.Time) float64 {
	if firstPublishedAt.IsZero() {
		return 50.0 // neutral when unknown
	}
	age := s.instant().Sub(firstPublishedAt)
	if age < 0 {
		// Issue #446: a future-dated article is only "just published"
		// within the clock skew tolerance. Substantially future-dated
		// input never earns the maximum freshness: it is neutral, so an
		// invalid timestamp can never be a ranking benefit even if it
		// reaches the scorer through a path the window missed.
		if -age > PublicationSkew {
			return 50.0
		}
		age = 0
	}
	halfLife := s.Policy.FreshnessHalfLife
	if halfLife <= 0 {
		halfLife = 12 * time.Hour // fallback
	}
	// Decay factor: 1 / (1 + age/halfLife)
	// score = 100 * decay_factor
	// age=0 → 100, age=halfLife → 50, age=∞ → 0
	decay := 1.0 / (1.0 + age.Hours()/halfLife.Hours())
	score := 100.0 * decay
	if score < 0 {
		score = 0
	}
	if score > 100 {
		score = 100
	}
	return score
}

// computeSourceDiversityScore returns a score based on unique source count.
// Caps per-source contribution to prevent syndication dominance.
func (s *Scorer) computeSourceDiversityScore(breakdown SourceBreakdown) float64 {
	if breakdown.UniqueSources <= 0 {
		return 0
	}
	if breakdown.TotalArticles <= 0 {
		return 0
	}
	// Deduplicate: count unique sources, capped
	unique := breakdown.UniqueSources
	if unique > s.Policy.MaxSources {
		unique = s.Policy.MaxSources
	}
	// Normalize: log scale from 1 to MaxSources maps to [0,100]
	score := 100.0 * float64(unique) / float64(s.Policy.MaxSources)
	return score
}

// computeImportanceScore returns a score based on the group's subject teams
// (GroupTeams): more teams indicate a higher-importance story. A contextual
// opponent, a comparison or a past affiliation never counts (issue #342).
func (s *Scorer) computeImportanceScore(group StoryGroup) float64 {
	if len(group.Articles) == 0 {
		return 0
	}
	// More entities → higher importance, capped
	count := len(GroupTeams(group))
	if count <= 0 {
		return 50.0 // neutral
	}
	// Map count to [0,100] with diminishing returns
	// Example: 1 entity = 30, 5+ entities = 100
	switch count {
	case 1:
		return 30
	case 2:
		return 50
	case 3:
		return 70
	case 4:
		return 85
	default: // count >= 5
		return 100
	}
}

// computeMomentumScore returns a score based on recent article activity.
// Counts articles within momentum window, capped.
func (s *Scorer) computeMomentumScore(breakdown SourceBreakdown) float64 {
	articles := breakdown.MomentumReports
	if articles <= 0 {
		return 0
	}
	if articles > s.Policy.MomentumCap {
		articles = s.Policy.MomentumCap
	}
	// Normalize: [0,MomentumCap] → [0,100]
	score := 100.0 * float64(articles) / float64(s.Policy.MomentumCap)
	return score
}

// Score computes a full breakdown for a story group.
func (s *Scorer) Score(group StoryGroup) ScoreBreakdown {
	breakdown := extractSourceBreakdown(s.Evidence, s.Outlets, group, s.instant(), s.Policy.MomentumWindow, s.Policy.MaxReportsPerOrigin)

	// Compute component scores
	freshness := s.computeFreshnessScore(group.FirstPublishedAt)
	sourceDiv := s.computeSourceDiversityScore(breakdown)
	importance := s.computeImportanceScore(group)
	momentum := s.computeMomentumScore(breakdown)

	// Evidence (issue #341): resolved from all of the story's articles,
	// claim by claim, counting independent origins rather than copies.
	// Confidence only scales the score down for unverified stories; it is
	// never a bonus for volume.
	assessment := s.Evidence.ResolveGroup(group.Articles, s.Outlets)
	evidence := assessment.State

	// Apply evidence multiplier
	var mult float64
	switch evidence {
	case EvidenceConfirmed:
		mult = s.Policy.EvidenceMultiplierConfirmed
	case EvidenceUnverified:
		mult = s.Policy.EvidenceMultiplierUnverified
	case EvidenceReported:
		mult = s.Policy.EvidenceMultiplierReported
	case EvidenceCorroborated:
		mult = s.Policy.EvidenceMultiplierCorroborated
	default:
		mult = s.Policy.EvidenceMultiplierUnknown
	}

	// Compute total score (0-100)
	total := (freshness*s.Policy.FreshnessWeight +
		sourceDiv*s.Policy.SourceDiversityWeight +
		importance*s.Policy.ImportanceWeight +
		momentum*s.Policy.MomentumWeight) * mult

	// Editorial content type (issue #131): routine formats are demoted and
	// breaking football news is preferred. The score stays within [0,100].
	content := s.Content.ResolveGroup(group.Articles)
	total *= content.multiplier()
	if total > 100 {
		total = 100
	}

	// Build notes for explainability
	notes := make([]string, 0, 6)
	notes = append(notes, fmt.Sprintf("freshness %.2f after %.1fh age", freshness, s.instant().Sub(group.FirstPublishedAt).Hours()))

	if breakdown.UniqueSources == s.Policy.MaxSources {
		notes = append(notes, fmt.Sprintf("source diversity capped at %d sources", breakdown.UniqueSources))
	} else {
		notes = append(notes, fmt.Sprintf("%d unique sources", breakdown.UniqueSources))
	}

	if breakdown.TotalArticles > s.Policy.MomentumCap {
		notes = append(notes, fmt.Sprintf("momentum saturated: %d reports (cap %d)", breakdown.TotalArticles, s.Policy.MomentumCap))
	} else {
		notes = append(notes, fmt.Sprintf("momentum: %d recent reports", breakdown.TotalArticles))
	}
	if breakdown.MomentumReports < breakdown.TotalArticles {
		notes = append(notes, fmt.Sprintf("outlet flooding capped: %d reports count as %d (max %d per origin)", breakdown.TotalArticles, breakdown.MomentumReports, s.Policy.MaxReportsPerOrigin))
	}
	if breakdown.RawArticles > breakdown.TotalArticles {
		notes = append(notes, fmt.Sprintf("copies collapsed: %d recent articles are %d distinct reports", breakdown.RawArticles, breakdown.TotalArticles))
	}

	notes = append(notes, fmt.Sprintf("evidence level: %s", evidence))
	if len(assessment.Reasons) > 0 {
		notes = append(notes, fmt.Sprintf("evidence reasons: %s", strings.Join(assessment.Reasons, ", ")))
	}

	// If evidence is unverified, add a caution note
	if evidence == EvidenceUnverified {
		notes = append(notes, "unverified claims: information should be treated with caution")
	}
	if content.Type != "" {
		notes = append(notes, fmt.Sprintf("content type %s: score x%.2f (matched %q)", content.Type, content.Multiplier, content.Cue))
	}

	return ScoreBreakdown{
		TotalScore:           total,
		FreshnessScore:       freshness,
		SourceDiversityScore: sourceDiv,
		ImportanceScore:      importance,
		MomentumScore:        momentum,
		EvidenceLevel:        evidence,
		Evidence:             assessment,
		Content:              content,
		Notes:                notes,
	}
}

// Rank sorts story groups by score (desc), then by first published (desc), then by ID (asc).
func (s *Scorer) Rank(groups []StoryGroup) []StoryGroup {
	sorted := make([]StoryGroup, len(groups))
	copy(sorted, groups)

	sort.Slice(sorted, func(i, j int) bool {
		// Primary: score desc
		si := s.Score(sorted[i]).TotalScore
		sj := s.Score(sorted[j]).TotalScore
		if si != sj {
			return si > sj
		}
		// Tie-break 1: newer firstPublishedAt
		if !sorted[i].FirstPublishedAt.Equal(sorted[j].FirstPublishedAt) {
			return sorted[i].FirstPublishedAt.After(sorted[j].FirstPublishedAt)
		}
		// Tie-break 2: ID asc (deterministic)
		return sorted[i].ID < sorted[j].ID
	})

	return sorted
}

// SelectTop returns the top N groups after ranking.
func (s *Scorer) SelectTop(groups []StoryGroup, n int) []StoryGroup {
	ranked := s.Rank(groups)
	if n >= len(ranked) {
		return ranked
	}
	return ranked[:n]
}
