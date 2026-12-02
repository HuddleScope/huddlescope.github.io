package domain

import (
	"encoding/json"
	"strings"
	"testing"
)

// Issue #339 (GATE-06): explainable admission diagnostics.

func TestAdmissionBasisAndAnomaly(t *testing.T) {
	c := loadRelevanceTestClassifier(t)
	cases := []struct {
		name    string
		policy  AdmissionPolicy
		in      RelevanceInput
		basis   string
		anomaly string
	}{
		{"classifier accept", AdmissionStrict, RelevanceInput{Title: "NFL owners approve new rule"}, BasisClassifierAccept, ""},
		{"strict withholds weak", AdmissionStrict, RelevanceInput{Title: "Giants rally late"}, BasisStrictRequiresAccept, ""},
		{"dedicated trusts weak", AdmissionNFLDedicated, RelevanceInput{Title: "Giants rally late"}, BasisDedicatedTrust, AnomalyPolicyTrust},
		{"dedicated negative content", AdmissionTeamDedicated, RelevanceInput{Title: "Lakers win in NBA overtime"}, BasisNegativeContent, ""},
		{"empty input", AdmissionNFLDedicated, RelevanceInput{}, BasisEmptyInput, ""},
	}
	for _, tc := range cases {
		res := c.Classify(tc.in)
		adm := tc.policy.Admit(res)
		if got := AdmissionBasis(tc.policy, res, adm); got != tc.basis {
			t.Errorf("%s: basis = %s, want %s (%v)", tc.name, got, tc.basis, res.Reasons)
		}
		if got := AdmissionAnomaly(res, adm); got != tc.anomaly {
			t.Errorf("%s: anomaly = %q, want %q", tc.name, got, tc.anomaly)
		}
	}
	// An accept that still carries non-NFL evidence is flagged for review.
	res := RelevanceResult{Decision: RelevanceAcceptNFL, Reasons: []string{ReasonTextNFLTerm, ReasonTextOtherSportTeam, ReasonCorroboratedNFL}}
	if got := AdmissionAnomaly(res, RelevanceAcceptNFL); got != AnomalyNonNFLEvidence {
		t.Errorf("anomaly = %q, want %q", got, AnomalyNonNFLEvidence)
	}
	if got := AdmissionAnomaly(res, RelevanceRejectNonNFL); got != "" {
		t.Errorf("withheld entries are never anomalies, got %q", got)
	}
}

func TestDescribeSource(t *testing.T) {
	cases := []struct {
		name     string
		src      *FeedSource
		policy   AdmissionPolicy
		override string
	}{
		{"unknown", nil, AdmissionStrict, PolicyOverrideUnknownSource},
		{"declared", &FeedSource{ID: "a", Category: "team-official", Admission: AdmissionTeamDedicated}, AdmissionTeamDedicated, ""},
		{"all sports", &FeedSource{ID: "b", Category: CategoryAllSports, Admission: AdmissionNFLDedicated}, AdmissionStrict, PolicyOverrideAllSports},
		{"requires filter", &FeedSource{ID: "c", Category: "national", RequiresNFLFilter: true, Admission: AdmissionNFLDedicated}, AdmissionStrict, PolicyOverrideRequiresNFL},
		{"missing", &FeedSource{ID: "d", Category: "national"}, AdmissionStrict, PolicyOverrideInvalid},
	}
	for _, tc := range cases {
		got := DescribeSource("x", tc.src)
		if got.EffectivePolicy != tc.policy || got.PolicyOverride != tc.override {
			t.Errorf("%s: got %s/%q, want %s/%q", tc.name, got.EffectivePolicy, got.PolicyOverride, tc.policy, tc.override)
		}
		if got.Known != (tc.src != nil) {
			t.Errorf("%s: known = %t", tc.name, got.Known)
		}
	}
}

func TestExplainAdmission_ReportedLeakAndDeterminism(t *testing.T) {
	c := loadRelevanceTestClassifier(t)
	src := DescribeSource("pfn", &FeedSource{ID: "pfn", Category: "national", Enabled: true, Admission: AdmissionStrict})
	in := RelevanceInput{
		Title:   "Breaking: Luka Doncic sparks fan debate with stance on Lakers future",
		Summary: "Fans react to the blockbuster comments.",
		URL:     "https://www.profootballnetwork.com/nba/luka-doncic-lakers-future-fans-react/",
		Tags:    []string{"NFL", "News"},
	}
	ex := ExplainAdmission(c, src, in)
	if ex.Mode != ExplainMode || ex.ProductionWrite {
		t.Fatalf("mode = %q production_write = %t", ex.Mode, ex.ProductionWrite)
	}
	if ex.Admitted || ex.Admission == RelevanceAcceptNFL {
		t.Fatalf("reported leak admitted: %+v", ex)
	}
	if ex.RulesetVersion == "" || ex.Basis != BasisStrictRequiresAccept || ex.OutcomeReason == "" {
		t.Errorf("incomplete explanation: %+v", ex)
	}
	if ex.Input.SummaryRunes != len([]rune(in.Summary)) {
		t.Errorf("summary runes = %d", ex.Input.SummaryRunes)
	}
	a, _ := json.Marshal(ex)
	b, _ := json.Marshal(ExplainAdmission(c, src, in))
	if string(a) != string(b) {
		t.Errorf("explanation not deterministic:\n%s\n%s", a, b)
	}
	if strings.Contains(string(a), "blockbuster") {
		t.Errorf("summary text leaked into the explanation: %s", a)
	}

	// Without a ruleset the gate fails closed.
	none := ExplainAdmission(nil, src, in)
	if none.Admitted || none.Basis != BasisGateUnavailable {
		t.Errorf("no ruleset: %+v", none)
	}
}

func TestCompareAdmissionRecord(t *testing.T) {
	valid := &AdmissionRecord{RulesetVersion: "4", Policy: AdmissionStrict, Decision: RelevanceAcceptNFL}
	cases := []struct {
		name    string
		rec     *AdmissionRecord
		policy  AdmissionPolicy
		current RelevanceDecision
		want    string
	}{
		{"legacy", nil, AdmissionStrict, RelevanceAcceptNFL, HistoryUnrecorded},
		{"invalid decision", &AdmissionRecord{RulesetVersion: "4", Policy: AdmissionStrict, Decision: RelevanceAmbiguous}, AdmissionStrict, RelevanceAcceptNFL, HistoryInvalidRecord},
		{"invalid policy", &AdmissionRecord{RulesetVersion: "4", Policy: "national", Decision: RelevanceAcceptNFL}, AdmissionStrict, RelevanceAcceptNFL, HistoryInvalidRecord},
		{"missing ruleset", &AdmissionRecord{Policy: AdmissionStrict, Decision: RelevanceAcceptNFL}, AdmissionStrict, RelevanceAcceptNFL, HistoryInvalidRecord},
		{"bypassed", valid, AdmissionStrict, RelevanceRejectNonNFL, HistoryBypassed},
		{"policy changed", valid, AdmissionNFLDedicated, RelevanceAcceptNFL, HistoryPolicyChanged},
		{"consistent", valid, AdmissionStrict, RelevanceAcceptNFL, HistoryConsistent},
	}
	for _, tc := range cases {
		if got := CompareAdmissionRecord(tc.rec, tc.policy, tc.current, "4"); got != tc.want {
			t.Errorf("%s: %s, want %s", tc.name, got, tc.want)
		}
	}
	if got := CompareAdmissionRecord(valid, AdmissionStrict, RelevanceAcceptNFL, "5"); got != HistoryRulesetChanged {
		t.Errorf("ruleset change: %s", got)
	}
}

func TestEligibilityGate(t *testing.T) {
	c := loadRelevanceTestClassifier(t)
	policies := map[string]AdmissionPolicy{"pfn": AdmissionStrict, "team": AdmissionTeamDedicated}
	policyFor := func(id string) (AdmissionPolicy, bool) { p, ok := policies[id]; return p, ok }
	rec := func(p AdmissionPolicy) *AdmissionRecord {
		return &AdmissionRecord{RulesetVersion: c.Version(), Policy: p, Decision: RelevanceAcceptNFL, Reasons: []string{ReasonExplicitNFL}}
	}
	leak := Story{ID: "leak", Source: "pfn", Title: "Luka Doncic sparks fan debate",
		URL: "https://www.profootballnetwork.com/nba/luka-doncic-lakers-future-fans-react/"}
	legacyNFL := Story{ID: "legacy", Source: "pfn", Title: "NFL owners approve new rule", URL: "https://www.profootballnetwork.com/nfl/owners/"}
	recorded := Story{ID: "recorded", Source: "team", Title: "Week 13 injury report", Admission: rec(AdmissionTeamDedicated)}
	// Recorded under a policy that no longer applies: re-evaluated strictly.
	policyChanged := Story{ID: "changed", Source: "pfn", Title: "Week 13 injury report", Admission: rec(AdmissionNFLDedicated)}
	invalid := Story{ID: "invalid", Source: "pfn", Title: "Luka Doncic sparks fan debate", URL: leak.URL,
		Admission: &AdmissionRecord{Policy: AdmissionStrict, Decision: RelevanceAcceptNFL}}

	g := EligibilityGate{Classifier: c, PolicyFor: policyFor}
	got, rep := g.Filter([]Story{leak, legacyNFL, recorded, policyChanged, invalid})
	ids := map[string]bool{}
	for _, s := range got {
		ids[s.ID] = true
	}
	if !ids["legacy"] || !ids["recorded"] || ids["leak"] || ids["changed"] || ids["invalid"] || len(got) != 2 {
		t.Fatalf("eligible = %v", ids)
	}
	if rep.Considered != 5 || rep.Recorded != 1 || rep.Reevaluated != 1 || rep.Withheld != 3 || len(rep.Samples) != 3 {
		t.Errorf("report = %+v", rep)
	}
	if rep.ByHistory[HistoryUnrecorded] != 2 || rep.ByHistory[HistoryInvalidRecord] != 1 || rep.ByHistory[HistoryPolicyChanged] != 0 {
		t.Errorf("history = %v", rep.ByHistory)
	}
	if v := g.Check(policyChanged); v.Eligible || v.Basis != WithheldNoDecision {
		t.Errorf("policy changed: %+v", v)
	}

	// Without a ruleset only valid current records are eligible.
	closed := EligibilityGate{PolicyFor: policyFor}
	got, rep = closed.Filter([]Story{leak, legacyNFL, recorded})
	if len(got) != 1 || got[0].ID != "recorded" || rep.Withheld != 2 {
		t.Errorf("fail closed: %v %+v", got, rep)
	}
}

func TestEligibilityReport_BoundedSamples(t *testing.T) {
	var stories []Story
	for i := 0; i < MaxEligibilitySamples+10; i++ {
		stories = append(stories, Story{ID: string(rune('a' + i)), Source: "x"})
	}
	_, rep := EligibilityGate{}.Filter(stories)
	if rep.Withheld != len(stories) || len(rep.Samples) != MaxEligibilitySamples {
		t.Errorf("withheld %d samples %d", rep.Withheld, len(rep.Samples))
	}
}

func TestShadowClassify_BasisAnomaliesAndSamples(t *testing.T) {
	c := loadRelevanceTestClassifier(t)
	var entries []FeedEntry
	for i := 0; i < 10; i++ {
		entries = append(entries,
			FeedEntry{Title: "NFL owners approve new rule"},
			FeedEntry{Title: "Giants rally late"},
			FeedEntry{Title: "Lakers win in NBA overtime"})
	}
	rep := ShadowClassifyPolicy(c, AdmissionNFLDedicated, entries, 0, false)
	if rep.Withheld != rep.Rejected+rep.Ambiguous || rep.Withheld != 10 {
		t.Errorf("withheld = %d (%+v)", rep.Withheld, rep.RelevanceCounts)
	}
	if rep.Anomalies[AnomalyPolicyTrust] != 10 || rep.Bases[BasisDedicatedTrust] != 10 || rep.Bases[BasisClassifierAccept] != 10 {
		t.Errorf("bases %v anomalies %v", rep.Bases, rep.Anomalies)
	}
	if len(rep.Items) != 0 || len(rep.Samples) == 0 || len(rep.Samples) > 3*MaxShadowSamples+2*MaxShadowSamples {
		t.Errorf("samples = %d items = %d", len(rep.Samples), len(rep.Items))
	}
	full := ShadowClassifyPolicy(c, AdmissionNFLDedicated, entries, 0, true)
	if len(full.Items) != len(entries) || len(full.Samples) != 0 {
		t.Errorf("items = %d samples = %d", len(full.Items), len(full.Samples))
	}
}

// Issue #339: the reclassification plan says whether a stored record
// bypassed the policy that applies today.
func TestReclassifyPlan_History(t *testing.T) {
	c := loadRelevanceTestClassifier(t)
	valid := &AdmissionRecord{RulesetVersion: c.Version(), Policy: AdmissionStrict, Decision: RelevanceAcceptNFL}
	p := ReclassifyPlanner{Classifier: c, PolicyFor: func(string) (AdmissionPolicy, bool) { return AdmissionStrict, true }}
	items := p.Plan([]StoredRecord{
		{StoryKey: "a", SourceID: "pfn", Title: "NFL owners approve new rule", Admission: valid},
		{StoryKey: "b", SourceID: "pfn", Title: "Lakers win in NBA overtime", Admission: valid},
		{StoryKey: "c", SourceID: "pfn", Title: "Lakers win in NBA overtime"},
	})
	got := map[string]string{}
	for _, it := range items {
		got[it.StoryKey] = it.History
	}
	want := map[string]string{"a": HistoryConsistent, "b": HistoryBypassed, "c": HistoryUnrecorded}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s: history = %s, want %s", k, got[k], v)
		}
	}
}
