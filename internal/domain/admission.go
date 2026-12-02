package domain

import (
	"fmt"
	"strings"
)

// Issue #334 (GATE-01): explicit content admission policy per source.
//
// A source's admission policy decides which of its entries enter the NFL
// catalogue. It is declared explicitly in conf/sources.yaml (`admission:`)
// and is independent of the feed category and of how the feed was verified:
// a feed that parses as valid RSS is not proof that it carries NFL-only
// content. Every entry of every source is classified by the deterministic NFL
// relevance classifier (issue #177); the policy only decides what the
// classification means for that source.

// AdmissionPolicy is the content admission policy of a source.
type AdmissionPolicy string

const (
	// AdmissionStrict admits only entries the classifier accepts as NFL
	// news (accept_nfl). It is the policy of mixed-content, general and
	// all-sports publishers, and the default for any source whose policy is
	// missing, unknown or invalid.
	AdmissionStrict AdmissionPolicy = "strict"
	// AdmissionNFLDedicated is for a feed whose publisher scopes it to the
	// NFL (an NFL section feed or an NFL-only site). Its entries are
	// trusted unless the classifier finds explicit evidence of another
	// sport or competition (negative-content check).
	AdmissionNFLDedicated AdmissionPolicy = "nfl_dedicated"
	// AdmissionTeamDedicated is AdmissionNFLDedicated for one NFL team's
	// own or team-focused feed; the same negative-content check applies.
	AdmissionTeamDedicated AdmissionPolicy = "team_dedicated"
)

// AdmissionPolicies lists the valid policies in documentation order.
var AdmissionPolicies = []AdmissionPolicy{AdmissionStrict, AdmissionNFLDedicated, AdmissionTeamDedicated}

// ParseAdmissionPolicy validates a sources.yaml `admission:` value. An empty
// or unknown value is an error: a source never silently becomes trusted.
func ParseAdmissionPolicy(s string) (AdmissionPolicy, error) {
	p := AdmissionPolicy(strings.TrimSpace(s))
	for _, v := range AdmissionPolicies {
		if p == v {
			return p, nil
		}
	}
	if p == "" {
		return "", fmt.Errorf("admission policy is required (one of %s)", admissionPolicyList())
	}
	return "", fmt.Errorf("invalid admission policy %q (want one of %s)", s, admissionPolicyList())
}

func admissionPolicyList() string {
	names := make([]string, len(AdmissionPolicies))
	for i, p := range AdmissionPolicies {
		names[i] = string(p)
	}
	return strings.Join(names, ", ")
}

// Dedicated reports whether the policy trusts the feed's NFL scope.
func (p AdmissionPolicy) Dedicated() bool {
	return p == AdmissionNFLDedicated || p == AdmissionTeamDedicated
}

// Admit maps a classification to the admission decision under the policy.
// The returned decision is RelevanceAcceptNFL when the entry is admitted;
// otherwise it is the reason it is withheld (reject_non_nfl or ambiguous).
//
// Strict (and any unknown policy) admits accept_nfl only. A dedicated feed
// also admits entries the classifier could not confirm (weak hints only, or
// no NFL wording at all, such as "Week 13 injury report"), because the
// publisher scopes the feed to the NFL. The negative-content check still
// applies: an entry with explicit evidence of another sport or competition
// (URL section or slug, tag, term, other-sport team or college headline
// subject) is withheld unless the classifier accepts it,
// and an entry without any metadata is withheld as ambiguous.
func (p AdmissionPolicy) Admit(res RelevanceResult) RelevanceDecision {
	switch res.Decision {
	case RelevanceAcceptNFL:
		return RelevanceAcceptNFL
	case RelevanceRejectNonNFL:
	default:
		res.Decision = RelevanceAmbiguous
	}
	if !p.Dedicated() {
		return res.Decision
	}
	for _, r := range res.Reasons {
		switch r {
		case ReasonEmptyInput:
			return RelevanceAmbiguous
		case ReasonURLNonNFLSection, ReasonTagNonNFL, ReasonTextNonNFLTerm,
			ReasonTextOtherSportTeam, ReasonCollegeContext, ReasonURLSlugNonNFL:
			return res.Decision
		}
	}
	return RelevanceAcceptNFL
}

// EffectiveAdmission returns the policy the gate applies to the source.
// Mixed-sport sources (category all-sports, or verification
// requires_nfl_filter) are always strict, whatever their declared policy;
// a missing or invalid policy is strict too (fail closed).
func (fs FeedSource) EffectiveAdmission() AdmissionPolicy {
	if fs.Category == CategoryAllSports || fs.RequiresNFLFilter {
		return AdmissionStrict
	}
	if _, err := ParseAdmissionPolicy(string(fs.Admission)); err != nil {
		return AdmissionStrict
	}
	return fs.Admission
}
