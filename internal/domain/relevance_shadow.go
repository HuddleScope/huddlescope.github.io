package domain

import "sort"

// Issue #178 (FEEDS-11): shadow-mode evaluation of the NFL relevance gate.
// A shadow run classifies the entries a mixed-sport feed currently serves and
// reports the decisions, without storing or publishing anything. It is how a
// gated publisher is reviewed (false positives, withheld NFL stories) before
// it is enabled in conf/sources.yaml.

// DefaultShadowMaxEntries bounds how many entries of one feed a shadow run
// classifies when no limit is given.
const DefaultShadowMaxEntries = 200

// ShadowItem is one classified entry of a shadow run. It carries only feed
// metadata the operator needs to review a decision (never a summary or body).
type ShadowItem struct {
	Title    string            `json:"title"`
	URL      string            `json:"url"`
	Decision RelevanceDecision `json:"decision"`
	// Admission is the outcome under the source's admission policy
	// (issue #334): accept_nfl when production would admit the entry.
	Admission RelevanceDecision `json:"admission"`
	Reasons   []string          `json:"reasons"`
	Evidence  []string          `json:"evidence,omitempty"`
	// Basis says why the policy admitted or withheld the entry and Anomaly
	// flags admitted content to review (issue #339).
	Basis   string `json:"basis"`
	Anomaly string `json:"anomaly,omitempty"`
}

// ShadowSourceReport is the shadow evaluation of one feed. Fetch failures
// (HTTP, parse) are reported in Error and HTTPStatus, apart from the gate
// counters: a feed that could not be read has Classified == 0 and an error,
// while a feed whose entries were all filtered out has no error.
type ShadowSourceReport struct {
	SourceID    string `json:"source_id"`
	Publication string `json:"publication,omitempty"`
	URL         string `json:"url"`
	Enabled     bool   `json:"enabled"`
	// Category and DeclaredPolicy are the source configuration; the
	// effective policy applied is RelevanceCounts.Policy (issue #339).
	Category       string          `json:"category,omitempty"`
	DeclaredPolicy AdmissionPolicy `json:"declared_policy,omitempty"`
	HTTPStatus     int             `json:"http_status,omitempty"`
	Error          string          `json:"error,omitempty"`
	// Fetched is the number of entries the feed served; Classified is the
	// number read (bounded by the run's max entries).
	Fetched int `json:"fetched"`
	RelevanceCounts
	// Outcomes counts decisions by outcome reason code
	// (explicit_nfl_evidence, weak_evidence_only, ...).
	Outcomes map[string]int `json:"outcomes,omitempty"`
	// Withheld is Rejected + Ambiguous.
	Withheld int `json:"withheld"`
	// Bases counts admissions by basis code and Anomalies counts admitted
	// entries flagged for review, by anomaly code (issue #339).
	Bases     map[string]int `json:"bases,omitempty"`
	Anomalies map[string]int `json:"anomalies,omitempty"`
	Items     []ShadowItem   `json:"items,omitempty"`
	// Samples is a bounded diagnostic sample (without --items): the first
	// MaxShadowSamples entries per admission decision and per anomaly.
	Samples []ShadowItem `json:"samples,omitempty"`
	// Competitions are the competition classifier's per-source counters
	// (issue #309): accepted entries per league, the college-only state and
	// outcome codes. Absent without a competition ruleset.
	Competitions *CompetitionCounts `json:"competitions,omitempty"`
}

// MaxShadowSamples bounds the samples kept per admission decision and per
// anomaly when items are not listed.
const MaxShadowSamples = 3

// outcomeReasons are the reason codes that explain a decision (as opposed to
// evidence codes). Exactly one of them is present in every result.
var outcomeReasons = map[string]bool{
	ReasonURLSectionDecides:  true,
	ReasonConflicting:        true,
	ReasonExplicitNFL:        true,
	ReasonExplicitNonNFL:     true,
	ReasonWeakOnly:           true,
	ReasonNoNFLEvidence:      true,
	ReasonEmptyInput:         true,
	ReasonPrimaryNonNFL:      true,
	ReasonConflictingPrimary: true,
	ReasonIncidentalNFL:      true,
	ReasonCorroboratedNFL:    true,
}

// OutcomeReason returns the outcome code of a result (empty when absent).
func (r RelevanceResult) OutcomeReason() string {
	for _, code := range r.Reasons {
		if outcomeReasons[code] {
			return code
		}
	}
	return ""
}

// ShadowClassify classifies up to maxEntries entries (DefaultShadowMaxEntries
// when maxEntries <= 0) in feed order and returns the report counters and,
// when withItems is set, one ShadowItem per classified entry. It is pure:
// nothing is stored and the same entries yield the same report.
//
// The counters are strict admission outcomes; ShadowClassifyPolicy applies
// another policy.
func ShadowClassify(c *RelevanceClassifier, entries []FeedEntry, maxEntries int, withItems bool) ShadowSourceReport {
	return ShadowClassifyPolicy(c, AdmissionStrict, entries, maxEntries, withItems)
}

// ShadowClassifyPolicy is ShadowClassify under an admission policy (issue
// #334): the counters are what production would admit or withhold for a
// source with that policy, so the report matches the ingest gate. Outcomes
// and items keep the classifier's own decision and reason codes.
func ShadowClassifyPolicy(c *RelevanceClassifier, policy AdmissionPolicy, entries []FeedEntry, maxEntries int, withItems bool) ShadowSourceReport {
	if maxEntries <= 0 {
		maxEntries = DefaultShadowMaxEntries
	}
	rep := ShadowSourceReport{Fetched: len(entries)}
	rep.Policy = string(policy)
	if c == nil {
		return rep
	}
	rep.RulesetVersion = c.Version()
	if len(entries) > maxEntries {
		entries = entries[:maxEntries]
	}
	sampled := map[string]int{}
	for _, e := range entries {
		res := c.Classify(RelevanceInput{Title: e.Title, Summary: e.Summary, URL: e.URL, Tags: e.Categories})
		admission := policy.Admit(res)
		rep.Add(admission)
		if code := res.OutcomeReason(); code != "" {
			rep.Outcomes = incr(rep.Outcomes, code)
		}
		item := ShadowItem{
			Title:     SanitizeHTML(e.Title, 300),
			URL:       SanitizeURL(e.URL),
			Decision:  res.Decision,
			Admission: admission,
			Reasons:   res.Reasons,
			Evidence:  res.Evidence,
			Basis:     AdmissionBasis(policy, res, admission),
			Anomaly:   AdmissionAnomaly(res, admission),
		}
		rep.Bases = incr(rep.Bases, item.Basis)
		if item.Anomaly != "" {
			rep.Anomalies = incr(rep.Anomalies, item.Anomaly)
		}
		if withItems {
			rep.Items = append(rep.Items, item)
			continue
		}
		keys := []string{"decision:" + string(admission)}
		if item.Anomaly != "" {
			keys = append(keys, "anomaly:"+item.Anomaly)
		}
		for _, k := range keys {
			if sampled[k] < MaxShadowSamples {
				sampled[k]++
				rep.Samples = append(rep.Samples, item)
				break
			}
		}
	}
	rep.Withheld = rep.RelevanceCounts.Withheld()
	return rep
}

func incr(m map[string]int, k string) map[string]int {
	if m == nil {
		m = map[string]int{}
	}
	m[k]++
	return m
}

// SortedOutcomes returns the outcome codes of a report in a stable order.
func (r ShadowSourceReport) SortedOutcomes() []string {
	out := make([]string, 0, len(r.Outcomes))
	for k := range r.Outcomes {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// ShadowCompetitions classifies up to maxEntries entries
// (DefaultShadowMaxEntries when maxEntries <= 0) with the competition
// classifier under the source's policy and league hints (issue #309). It is
// pure and returns nil without a classifier.
func ShadowCompetitions(c *CompetitionClassifier, policy AdmissionPolicy, hints []string, entries []FeedEntry, maxEntries int) *CompetitionCounts {
	if c == nil {
		return nil
	}
	if maxEntries <= 0 {
		maxEntries = DefaultShadowMaxEntries
	}
	if len(entries) > maxEntries {
		entries = entries[:maxEntries]
	}
	counts := &CompetitionCounts{RulesetVersion: c.Version(), CatalogDigest: c.CatalogDigest()}
	for _, e := range entries {
		counts.Add(c.Classify(CompetitionInput{
			RelevanceInput: RelevanceInput{Title: e.Title, Summary: e.Summary, URL: e.URL, Tags: e.Categories},
			Hints:          hints,
			Policy:         policy,
		}))
	}
	return counts
}
