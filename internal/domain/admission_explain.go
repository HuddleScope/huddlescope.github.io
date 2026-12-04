package domain

import (
	"sort"
	"strings"
)

// Issue #339 (GATE-06): explainable admission diagnostics.
//
// Everything here is pure and deterministic: it reads feed metadata, the
// source configuration and the versioned ruleset, never the network, the
// clock or storage. The same input and configuration always yield the same
// explanation.

// Admission basis codes: why the gate admitted or withheld an entry under
// its source's policy. They are part of the diagnostics contract: never
// rename one, add a new code instead.
const (
	// BasisClassifierAccept: the classifier accepted the entry as NFL news;
	// every policy admits it.
	BasisClassifierAccept = "classifier_accept"
	// BasisDedicatedTrust: a dedicated feed's entry the classifier could
	// not confirm, admitted because the publisher scopes the feed to the
	// NFL and no negative evidence was found.
	BasisDedicatedTrust = "dedicated_policy_trust"
	// BasisStrictRequiresAccept: withheld because the strict policy admits
	// classifier accepts only.
	BasisStrictRequiresAccept = "strict_requires_accept"
	// BasisNegativeContent: withheld from a dedicated feed because the
	// classifier found explicit evidence of another sport or competition.
	BasisNegativeContent = "dedicated_negative_content"
	// BasisEmptyInput: withheld because the entry has no metadata.
	BasisEmptyInput = "empty_input"
	// BasisGateUnavailable: withheld because no ruleset is loaded.
	BasisGateUnavailable = "gate_unavailable"
)

// Policy override codes: why a source's effective policy differs from its
// declared one (AdmissionExplanation.PolicyOverride).
const (
	PolicyOverrideAllSports     = "category_all_sports"
	PolicyOverrideRequiresNFL   = "requires_nfl_filter"
	PolicyOverrideInvalid       = "missing_or_invalid_policy"
	PolicyOverrideUnknownSource = "unknown_source"
)

// negativeContentReasons are the evidence codes that make a dedicated feed
// withhold an entry (see AdmissionPolicy.Admit). An admitted entry carrying
// one of them is reported as an anomaly for review.
var negativeContentReasons = map[string]bool{
	ReasonURLNonNFLSection:   true,
	ReasonTagNonNFL:          true,
	ReasonTextNonNFLTerm:     true,
	ReasonTextOtherSportTeam: true,
	ReasonCollegeContext:     true,
	ReasonURLSlugNonNFL:      true,
}

// AdmissionBasis returns the basis code of an admission decision taken under
// policy for the classifier result res.
func AdmissionBasis(policy AdmissionPolicy, res RelevanceResult, admission RelevanceDecision) string {
	if res.Decision == RelevanceAcceptNFL {
		return BasisClassifierAccept
	}
	if hasReason(res.Reasons, ReasonEmptyInput) {
		return BasisEmptyInput
	}
	if admission == RelevanceAcceptNFL {
		return BasisDedicatedTrust
	}
	if policy.Dedicated() {
		return BasisNegativeContent
	}
	return BasisStrictRequiresAccept
}

// AdmissionAnomaly returns the anomaly code of an admitted entry, or "" when
// the admission is unremarkable. An anomaly is not a decision change: it
// marks accepted content an operator should review.
//
//   - admitted_on_policy_trust: admitted although the classifier did not
//     accept it (dedicated-feed trust);
//   - admitted_with_non_nfl_evidence: admitted although the classifier found
//     evidence of another sport or competition (for instance corroborated
//     or incidental mentions).
func AdmissionAnomaly(res RelevanceResult, admission RelevanceDecision) string {
	if admission != RelevanceAcceptNFL {
		return ""
	}
	if res.Decision != RelevanceAcceptNFL {
		return AnomalyPolicyTrust
	}
	for _, r := range res.Reasons {
		if negativeContentReasons[r] {
			return AnomalyNonNFLEvidence
		}
	}
	return ""
}

// Anomaly codes of AdmissionAnomaly.
const (
	AnomalyPolicyTrust    = "admitted_on_policy_trust"
	AnomalyNonNFLEvidence = "admitted_with_non_nfl_evidence"
)

func hasReason(reasons []string, code string) bool {
	for _, r := range reasons {
		if r == code {
			return true
		}
	}
	return false
}

// ExplainSource is the source configuration an explanation was taken under.
type ExplainSource struct {
	ID                string          `json:"id"`
	Known             bool            `json:"known"`
	Enabled           bool            `json:"enabled"`
	Category          string          `json:"category,omitempty"`
	RequiresNFLFilter bool            `json:"requires_nfl_filter"`
	DeclaredPolicy    AdmissionPolicy `json:"declared_policy,omitempty"`
	EffectivePolicy   AdmissionPolicy `json:"effective_policy"`
	// PolicyOverride says why the effective policy differs from the
	// declared one (empty when it does not).
	PolicyOverride string `json:"policy_override,omitempty"`
}

// AdmissionExplanation is the metadata-only explanation of one entry's
// admission (`relevance explain`). Mode is always "explain": it is the
// verdict the current configuration would give, not a record of what
// production stored.
type AdmissionExplanation struct {
	Mode            string            `json:"mode"`
	ProductionWrite bool              `json:"production_write"`
	RulesetVersion  string            `json:"ruleset_version"`
	Source          ExplainSource     `json:"source"`
	Input           ExplainInput      `json:"input"`
	Classifier      RelevanceResult   `json:"classifier"`
	OutcomeReason   string            `json:"outcome_reason,omitempty"`
	Admission       RelevanceDecision `json:"admission"`
	Admitted        bool              `json:"admitted"`
	Basis           string            `json:"basis"`
	Anomaly         string            `json:"anomaly,omitempty"`
}

// ExplainInput echoes the metadata explained (the summary is reported by
// length only, never verbatim).
type ExplainInput struct {
	Title        string   `json:"title,omitempty"`
	URL          string   `json:"url,omitempty"`
	SummaryRunes int      `json:"summary_runes"`
	Tags         []string `json:"tags,omitempty"`
}

// ExplainMode is the Mode of every AdmissionExplanation.
const ExplainMode = "explain"

// DescribeSource returns the admission configuration of a source. src is nil
// when the source is not in the registry: it is then classified strictly.
func DescribeSource(id string, src *FeedSource) ExplainSource {
	if src == nil {
		return ExplainSource{ID: id, EffectivePolicy: AdmissionStrict, PolicyOverride: PolicyOverrideUnknownSource}
	}
	out := ExplainSource{
		ID:                src.ID,
		Known:             true,
		Enabled:           src.Enabled,
		Category:          src.Category,
		RequiresNFLFilter: src.RequiresNFLFilter,
		DeclaredPolicy:    src.Admission,
		EffectivePolicy:   src.EffectiveAdmission(),
	}
	switch {
	case out.EffectivePolicy == out.DeclaredPolicy:
	case src.Category == CategoryAllSports:
		out.PolicyOverride = PolicyOverrideAllSports
	case src.RequiresNFLFilter:
		out.PolicyOverride = PolicyOverrideRequiresNFL
	default:
		out.PolicyOverride = PolicyOverrideInvalid
	}
	return out
}

// ExplainAdmission explains how the gate decides one entry of a source. c
// may be nil (no ruleset loaded): the entry is then withheld, fail closed.
func ExplainAdmission(c *RelevanceClassifier, source ExplainSource, in RelevanceInput) AdmissionExplanation {
	ex := AdmissionExplanation{
		Mode:   ExplainMode,
		Source: source,
		Input: ExplainInput{
			Title:        SanitizeHTML(in.Title, 300),
			URL:          SanitizeURL(in.URL),
			SummaryRunes: len([]rune(in.Summary)),
			Tags:         BoundedCategories(in.Tags),
		},
	}
	if c == nil {
		ex.Classifier = RelevanceResult{Decision: RelevanceAmbiguous}
		ex.Admission = RelevanceAmbiguous
		ex.Basis = BasisGateUnavailable
		return ex
	}
	res := c.Classify(in)
	policy := source.EffectivePolicy
	ex.RulesetVersion = res.RulesetVersion
	ex.Classifier = res
	ex.OutcomeReason = res.OutcomeReason()
	ex.Admission = policy.Admit(res)
	ex.Admitted = ex.Admission == RelevanceAcceptNFL
	ex.Basis = AdmissionBasis(policy, res, ex.Admission)
	ex.Anomaly = AdmissionAnomaly(res, ex.Admission)
	return ex
}

// Record history codes: how a stored story's recorded admission compares
// with the current gate (ReclassifyItem.History). They answer whether a
// visible record bypassed the policy that applies today.
const (
	// HistoryUnrecorded: stored before admission decisions were recorded
	// (legacy row); the current gate is the only evidence.
	HistoryUnrecorded = "unrecorded"
	// HistoryInvalidRecord: a record exists but is not a valid admission
	// (decision, policy or ruleset missing or not an accept).
	HistoryInvalidRecord = "invalid_record"
	// HistoryBypassed: recorded as admitted, but the current gate withholds
	// it: the row reached the catalogue under rules that no longer hold.
	HistoryBypassed = "recorded_admitted_now_withheld"
	// HistoryPolicyChanged: still admitted, under a different source policy
	// than the one recorded.
	HistoryPolicyChanged = "policy_changed"
	// HistoryRulesetChanged: still admitted, recorded under another ruleset.
	HistoryRulesetChanged = "ruleset_changed"
	// HistoryConsistent: the record matches the current gate.
	HistoryConsistent = "consistent"
)

// ValidAdmissionRecord reports whether rec is a valid admission: an accept
// under a known policy and a named ruleset. An entry admitted by the
// competition classifier (issue #309) for another league than the relevance
// league is valid when its competition decision is an accept with leagues
// under a named competition ruleset.
func ValidAdmissionRecord(rec *AdmissionRecord) bool {
	if rec == nil || strings.TrimSpace(rec.RulesetVersion) == "" {
		return false
	}
	if rec.Decision != RelevanceAcceptNFL && !rec.Competition.valid() {
		return false
	}
	_, err := ParseAdmissionPolicy(string(rec.Policy))
	return err == nil
}

// valid reports whether a competition record is an accept with leagues
// under a named ruleset.
func (r *CompetitionRecord) valid() bool {
	return r != nil && r.Outcome == CompetitionAccepted && len(r.Leagues) > 0 &&
		strings.TrimSpace(r.RulesetVersion) != ""
}

// CompareAdmissionRecord returns the history code of a stored record against
// the current gate: policy is the source's current effective policy, current
// the current admission decision and ruleset the current ruleset version.
func CompareAdmissionRecord(rec *AdmissionRecord, policy AdmissionPolicy, current RelevanceDecision, ruleset string) string {
	switch {
	case rec == nil:
		return HistoryUnrecorded
	case !ValidAdmissionRecord(rec):
		return HistoryInvalidRecord
	case current != RelevanceAcceptNFL:
		return HistoryBypassed
	case rec.Policy != policy:
		return HistoryPolicyChanged
	case rec.RulesetVersion != ruleset:
		return HistoryRulesetChanged
	default:
		return HistoryConsistent
	}
}

// Export eligibility (issue #339): the fail-closed publication invariant.
// A stored story reaches clustering, ranking and every exported file only
// when it has a valid admission decision that still applies, or, for legacy
// rows stored before decisions were recorded (and records whose source
// policy changed since), when the current gate admits it from the stored
// metadata. Without a ruleset nothing without a valid current record is
// eligible. Ranking runs on eligible stories only, so no score can promote
// an ineligible one.

// Eligibility basis codes.
const (
	EligibleRecorded    = "recorded_admission"
	EligibleReevaluated = "current_gate_admits"
	WithheldNoDecision  = "no_valid_admission"
)

// ExportEligibility is the verdict for one stored story.
type ExportEligibility struct {
	Eligible bool              `json:"eligible"`
	Basis    string            `json:"basis"`
	History  string            `json:"history"`
	Decision RelevanceDecision `json:"decision,omitempty"`
	Policy   AdmissionPolicy   `json:"policy"`
	Reasons  []string          `json:"reasons,omitempty"`
}

// EligibilityGate decides export eligibility. Classifier may be nil (fail
// closed for stories without a valid current record).
type EligibilityGate struct {
	Classifier *RelevanceClassifier
	// PolicyFor returns a source's effective admission policy and whether
	// the source is configured; unknown sources are strict.
	PolicyFor func(sourceID string) (AdmissionPolicy, bool)
}

// Check returns the eligibility of one stored story.
func (g EligibilityGate) Check(s Story) ExportEligibility {
	policy := AdmissionStrict
	if g.PolicyFor != nil {
		if p, ok := g.PolicyFor(s.Source); ok {
			policy = p
		}
	}
	out := ExportEligibility{Policy: policy}
	rec := s.Admission
	// A valid record taken under the policy that applies today is the
	// decision of record. Its ruleset may be older: the reclassification
	// run (issue #337) is how a ruleset change is applied to stored rows.
	if ValidAdmissionRecord(rec) && rec.Policy == policy {
		out.Eligible = true
		out.Basis = EligibleRecorded
		out.Decision = rec.Decision
		out.Reasons = rec.Reasons
		out.History = HistoryConsistent
		if g.Classifier != nil && rec.RulesetVersion != g.Classifier.Version() {
			out.History = HistoryRulesetChanged
		}
		return out
	}
	if g.Classifier == nil {
		out.Basis = WithheldNoDecision
		out.Decision = RelevanceAmbiguous
		out.Reasons = []string{BasisGateUnavailable}
		out.History = CompareAdmissionRecord(rec, policy, RelevanceAmbiguous, "")
		return out
	}
	var categories []string
	if rec != nil {
		categories = rec.Categories
	}
	title := s.DisplayTitle
	if strings.TrimSpace(title) == "" {
		title = s.Title
	}
	res := g.Classifier.Classify(RelevanceInput{Title: title, Summary: s.Summary, URL: s.URL, Tags: categories})
	out.Decision = policy.Admit(res)
	out.Reasons = res.Reasons
	out.History = CompareAdmissionRecord(rec, policy, out.Decision, res.RulesetVersion)
	if out.Decision == RelevanceAcceptNFL {
		out.Eligible = true
		out.Basis = EligibleReevaluated
		return out
	}
	out.Basis = WithheldNoDecision
	return out
}

// EligibilityReport summarises an export's eligibility pass. Samples are
// bounded (MaxEligibilitySamples) and sorted, so the report stays small and
// deterministic.
type EligibilityReport struct {
	Considered  int                 `json:"considered"`
	Recorded    int                 `json:"eligible_recorded"`
	Reevaluated int                 `json:"eligible_reevaluated"`
	Withheld    int                 `json:"withheld"`
	ByHistory   map[string]int      `json:"by_history,omitempty"`
	Samples     []EligibilitySample `json:"samples,omitempty"`
}

// EligibilitySample is one withheld story kept as a diagnostic sample.
type EligibilitySample struct {
	StoryID  string            `json:"story_id"`
	SourceID string            `json:"source_id"`
	URL      string            `json:"url"`
	Decision RelevanceDecision `json:"decision"`
	History  string            `json:"history"`
	Reasons  []string          `json:"reasons,omitempty"`
}

// MaxEligibilitySamples bounds the withheld samples of an EligibilityReport.
const MaxEligibilitySamples = 20

// Filter returns the eligible stories, in input order, and the report.
func (g EligibilityGate) Filter(stories []Story) ([]Story, EligibilityReport) {
	rep := EligibilityReport{Considered: len(stories)}
	out := make([]Story, 0, len(stories))
	for _, s := range stories {
		v := g.Check(s)
		if rep.ByHistory == nil {
			rep.ByHistory = map[string]int{}
		}
		rep.ByHistory[v.History]++
		if v.Eligible {
			if v.Basis == EligibleRecorded {
				rep.Recorded++
			} else {
				rep.Reevaluated++
			}
			out = append(out, s)
			continue
		}
		rep.Withheld++
		rep.Samples = append(rep.Samples, EligibilitySample{
			StoryID: s.ID, SourceID: s.Source, URL: SanitizeURL(s.URL),
			Decision: v.Decision, History: v.History, Reasons: v.Reasons,
		})
	}
	sort.Slice(rep.Samples, func(i, j int) bool {
		if rep.Samples[i].SourceID != rep.Samples[j].SourceID {
			return rep.Samples[i].SourceID < rep.Samples[j].SourceID
		}
		if rep.Samples[i].URL != rep.Samples[j].URL {
			return rep.Samples[i].URL < rep.Samples[j].URL
		}
		return rep.Samples[i].StoryID < rep.Samples[j].StoryID
	})
	if len(rep.Samples) > MaxEligibilitySamples {
		rep.Samples = rep.Samples[:MaxEligibilitySamples]
	}
	return out, rep
}
