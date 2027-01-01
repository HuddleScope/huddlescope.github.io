package domain

import "testing"

// Issue #665 (HS-061): feed-scope trust of dedicated college feeds. A
// dedicated feed whose configured leagues exclude the relevance league is
// never trusted toward the relevance league on absence of evidence; its
// trust applies to the single active league its hints resolve to.

func feedScopeClassifier(t *testing.T) *CompetitionClassifier {
	t.Helper()
	c, err := NewCompetitionClassifier(loadCompetitionTestRules(t), loadRelevanceTestRules(t), loadTestCompetitionRegistry(t, true), loadCompetitionTestTeams(t))
	if err != nil {
		t.Fatalf("NewCompetitionClassifier: %v", err)
	}
	return c
}

func classifyFeedScope(t *testing.T, in CompetitionInput) CompetitionResult {
	t.Helper()
	return feedScopeClassifier(t).Classify(in)
}

func TestFeedScope_EvidenceFreeCollegeFeedEntryIsNotNFL(t *testing.T) {
	// The reported leak (issue #665): an evidence-free entry of the
	// official-baylor-bears feed was stored as NFL news.
	res := classifyFeedScope(t, CompetitionInput{
		RelevanceInput: RelevanceInput{
			Title:   "Traylor Adds Zach Brown as Special Teams Coordinator",
			Summary: "The longtime Traylor assistant brings a proven track record of success to Waco",
			URL:     "https://baylorbears.com/news/2027/1/1/football-traylor-adds-zach-brown-as-special-teams-coordinator",
		},
		Hints:  []string{"ncaa-fbs"},
		Policy: AdmissionTeamDedicated,
	})
	if res.Outcome != CompetitionAccepted {
		t.Fatalf("outcome = %s, want accepted (reasons %v)", res.Outcome, res.Reasons)
	}
	if res.Primary != "ncaa-fbs" || len(res.Leagues) != 1 || res.Leagues[0] != "ncaa-fbs" {
		t.Errorf("leagues = %v primary = %q, want [ncaa-fbs] / ncaa-fbs", res.Leagues, res.Primary)
	}
	if !containsReason(res.Reasons, ReasonFeedScopeTrusted) || !containsReason(res.Reasons, ReasonRelevancePolicyOverridden) {
		t.Errorf("reasons %v missing feed-scope trust codes", res.Reasons)
	}
	if res.RelevanceAdmission == RelevanceAcceptNFL {
		t.Errorf("relevance admission = accept_nfl: the NFL trust must be overridden")
	}
}

func TestFeedScope_NFLDedicatedFeedUnchanged(t *testing.T) {
	// An NFL team feed keeps the relevance-league trust (nfl-02 shape).
	res := classifyFeedScope(t, CompetitionInput{
		RelevanceInput: RelevanceInput{
			Title: "Week 13 injury report roundup",
			URL:   "https://www.profootballnetwork.com/week-13-injury-report/",
		},
		Hints:  []string{"nfl"},
		Policy: AdmissionNFLDedicated,
	})
	if res.Outcome != CompetitionAccepted || res.Primary != "nfl" {
		t.Fatalf("got outcome=%s leagues=%v primary=%q, want accepted/nfl", res.Outcome, res.Leagues, res.Primary)
	}
	if containsReason(res.Reasons, ReasonFeedScopeTrusted) || containsReason(res.Reasons, ReasonRelevancePolicyOverridden) {
		t.Errorf("reasons %v: an NFL-scoped feed must keep its trust untouched", res.Reasons)
	}
}

func TestFeedScope_StrictPolicyUnchanged(t *testing.T) {
	// A strict source never receives feed-scope trust: an evidence-free
	// entry stays out.
	res := classifyFeedScope(t, CompetitionInput{
		RelevanceInput: RelevanceInput{
			Title: "Traylor Adds Zach Brown as Special Teams Coordinator",
			URL:   "https://baylorbears.com/news/2027/1/1/football-traylor-adds-zach-brown-as-special-teams-coordinator",
		},
		Hints:  []string{"ncaa-fbs"},
		Policy: AdmissionStrict,
	})
	if res.Outcome == CompetitionAccepted {
		t.Errorf("strict source accepted an evidence-free entry: %v %v", res.Leagues, res.Reasons)
	}
	if containsReason(res.Reasons, ReasonFeedScopeTrusted) {
		t.Errorf("reasons %v: a strict source must not get feed-scope trust", res.Reasons)
	}
}

func TestFeedScope_GroupingHintsGrantNoTrust(t *testing.T) {
	// Hints resolving to more than one active league (the ncaa grouping
	// spans FBS and FCS) name no single competition: the NFL trust is
	// dropped and no feed-scope trust is granted.
	res := classifyFeedScope(t, CompetitionInput{
		RelevanceInput: RelevanceInput{
			Title: "Traylor Adds Zach Brown as Special Teams Coordinator",
			URL:   "https://baylorbears.com/news/2027/1/1/football-traylor-adds-zach-brown-as-special-teams-coordinator",
		},
		Hints:  []string{"ncaa"},
		Policy: AdmissionTeamDedicated,
	})
	if res.Outcome == CompetitionAccepted && res.Primary == "nfl" {
		t.Errorf("grouping-hinted dedicated feed accepted as nfl: %v", res.Reasons)
	}
	if containsReason(res.Reasons, ReasonFeedScopeTrusted) {
		t.Errorf("reasons %v: a grouping hint must not grant feed-scope trust", res.Reasons)
	}
	if !containsReason(res.Reasons, ReasonRelevancePolicyOverridden) {
		t.Errorf("reasons %v: the NFL trust must be overridden", res.Reasons)
	}
}

func TestFeedScope_MultipleLeagueHintsGrantNoTrust(t *testing.T) {
	res := classifyFeedScope(t, CompetitionInput{
		RelevanceInput: RelevanceInput{
			Title: "Traylor Adds Zach Brown as Special Teams Coordinator",
			URL:   "https://baylorbears.com/news/2027/1/1/football-traylor-adds-zach-brown-as-special-teams-coordinator",
		},
		Hints:  []string{"ncaa-fbs", "ncaa-fcs"},
		Policy: AdmissionTeamDedicated,
	})
	if res.Outcome == CompetitionAccepted {
		t.Errorf("multi-league hints accepted an entry: leagues=%v reasons=%v", res.Leagues, res.Reasons)
	}
	if containsReason(res.Reasons, ReasonFeedScopeTrusted) {
		t.Errorf("reasons %v: several hinted leagues must not grant feed-scope trust", res.Reasons)
	}
}

func TestFeedScope_EmptyHintsKeepLegacyTrust(t *testing.T) {
	// Legacy entries ingested without a registry carry no hints: the
	// behaviour before issue #665 is kept (never fail open or closed on a
	// missing hint).
	res := classifyFeedScope(t, CompetitionInput{
		RelevanceInput: RelevanceInput{
			Title: "Week 13 injury report roundup",
			URL:   "https://www.profootballnetwork.com/week-13-injury-report/",
		},
		Hints:  nil,
		Policy: AdmissionNFLDedicated,
	})
	if res.Outcome != CompetitionAccepted || res.Primary != "nfl" {
		t.Fatalf("got outcome=%s leagues=%v primary=%q, want accepted/nfl", res.Outcome, res.Leagues, res.Primary)
	}
}

func TestFeedScope_OtherLeagueEvidenceWins(t *testing.T) {
	// The negative-content check still applies: explicit evidence of
	// another competition classifies on its own, and unsupported evidence
	// drops the entry even on a dedicated college feed.
	res := classifyFeedScope(t, CompetitionInput{
		RelevanceInput: RelevanceInput{
			Title: "Baylor basketball lands five-star commitment",
		},
		Hints:  []string{"ncaa-fbs"},
		Policy: AdmissionTeamDedicated,
	})
	if res.Outcome != CompetitionUnsupported {
		t.Errorf("outcome = %s (reasons %v), want unsupported", res.Outcome, res.Reasons)
	}
	for _, l := range res.Leagues {
		if l == "nfl" {
			t.Errorf("unsupported entry carries nfl: %v", res.Reasons)
		}
	}
}

func containsReason(reasons []string, want string) bool {
	for _, r := range reasons {
		if r == want {
			return true
		}
	}
	return false
}
