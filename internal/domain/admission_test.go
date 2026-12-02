package domain

import "testing"

func TestParseAdmissionPolicy(t *testing.T) {
	for _, ok := range []string{"strict", "nfl_dedicated", " team_dedicated "} {
		if _, err := ParseAdmissionPolicy(ok); err != nil {
			t.Errorf("%q: %v", ok, err)
		}
	}
	for _, bad := range []string{"", "  ", "trusted", "STRICT", "national", "confirmed_xml"} {
		if p, err := ParseAdmissionPolicy(bad); err == nil {
			t.Errorf("%q parsed as %q; want an error", bad, p)
		}
	}
}

// Issue #334: how a classification maps to admission under each policy.
func TestAdmissionPolicy_Admit(t *testing.T) {
	c := loadRelevanceTestClassifier(t)
	cases := []struct {
		name      string
		in        RelevanceInput
		strict    RelevanceDecision
		dedicated RelevanceDecision
	}{
		{"explicit NFL", RelevanceInput{Title: "NFL owners approve new rule"}, RelevanceAcceptNFL, RelevanceAcceptNFL},
		{"no NFL wording", RelevanceInput{Title: "Week 13 injury report"}, RelevanceRejectNonNFL, RelevanceAcceptNFL},
		{"weak hint only", RelevanceInput{Title: "Giants rally late"}, RelevanceAmbiguous, RelevanceAcceptNFL},
		{"other sport section", RelevanceInput{Title: "Luka Doncic sparks fan debate", URL: "https://www.profootballnetwork.com/nba/luka-doncic-lakers-future-fans-react/"},
			RelevanceRejectNonNFL, RelevanceRejectNonNFL},
		{"other sport term", RelevanceInput{Title: "Lakers win in NBA overtime"}, RelevanceRejectNonNFL, RelevanceRejectNonNFL},
		{"conflicting", RelevanceInput{Title: "NFL and NBA media rights talks"}, RelevanceAmbiguous, RelevanceAmbiguous},
		{"empty", RelevanceInput{}, RelevanceAmbiguous, RelevanceAmbiguous},
	}
	for _, tc := range cases {
		res := c.Classify(tc.in)
		if got := AdmissionStrict.Admit(res); got != tc.strict {
			t.Errorf("%s: strict = %s, want %s (%v)", tc.name, got, tc.strict, res.Reasons)
		}
		for _, p := range []AdmissionPolicy{AdmissionNFLDedicated, AdmissionTeamDedicated} {
			if got := p.Admit(res); got != tc.dedicated {
				t.Errorf("%s: %s = %s, want %s (%v)", tc.name, p, got, tc.dedicated, res.Reasons)
			}
		}
		// An unknown or empty policy is strict.
		for _, p := range []AdmissionPolicy{"", "trusted"} {
			if got := p.Admit(res); got != tc.strict {
				t.Errorf("%s: policy %q = %s, want strict %s", tc.name, p, got, tc.strict)
			}
		}
	}
}

// The reported PFN NBA/WNBA leaks (GATE-01/GATE-05) are withheld under every
// policy, so neither a "national" category nor "confirmed_xml" verification
// nor a dedicated declaration can admit them.
func TestAdmissionPolicy_ReportedPFNLeaksWithheld(t *testing.T) {
	c := loadRelevanceTestClassifier(t)
	for _, url := range []string{
		"https://www.profootballnetwork.com/nba/luka-doncic-lakers-future-fans-react/",
		"https://www.profootballnetwork.com/nba/lebron-james-2011-finals-fans-react/",
		"https://www.profootballnetwork.com/wnba/whitlock-stephanie-white-kelsey-mitchell-liberty/",
		"https://www.profootballnetwork.com/nba/chalamet-starstruck-lebron-james-podcast/",
	} {
		res := c.Classify(RelevanceInput{Title: "Fans react", URL: url})
		for _, p := range AdmissionPolicies {
			if p.Admit(res) == RelevanceAcceptNFL {
				t.Errorf("%s admitted under %s", url, p)
			}
		}
		fs := FeedSource{ID: "pfn", Category: "national", Admission: AdmissionStrict}
		if fs.EffectiveAdmission().Admit(res) == RelevanceAcceptNFL {
			t.Errorf("%s admitted for the pfn source", url)
		}
	}
}

// Issue #335 (GATE-02): all six reported production leaks are withheld under
// every policy and for their real sources, including the PFT stories whose
// URLs sit under /nfl/. Titles follow the reports; summaries are synthetic.
func TestAdmissionPolicy_ReportedGate02LeaksWithheld(t *testing.T) {
	c := loadRelevanceTestClassifier(t)
	cases := []struct {
		source string
		in     RelevanceInput
	}{
		{"pfn", RelevanceInput{Title: "Luka Doncic sparks fan debate with stance on Lakers future",
			URL: "https://www.profootballnetwork.com/nba/luka-doncic-lakers-future-fans-react/"}},
		{"pfn", RelevanceInput{Title: "Fans react to LeBron James revisiting the 2011 Finals",
			URL: "https://www.profootballnetwork.com/nba/lebron-james-2011-finals-fans-react/"}},
		{"pfn", RelevanceInput{Title: "Whitlock weighs in on Stephanie White, Kelsey Mitchell and the Liberty",
			URL: "https://www.profootballnetwork.com/wnba/whitlock-stephanie-white-kelsey-mitchell-liberty/", Tags: []string{"NFL"}}},
		{"pfn", RelevanceInput{Title: "Chalamet starstruck by LeBron James on podcast",
			URL: "https://www.profootballnetwork.com/nba/chalamet-starstruck-lebron-james-podcast/"}},
		{"pft-nbc", RelevanceInput{Title: "Long-expected MLB lockout is coming tonight",
			Summary: "The NFL has not had a work stoppage since 2011.",
			URL:     "https://www.nbcsports.com/nfl/profootballtalk/rumor-mill/news/long-expected-mlb-lockout-is-coming-tonight"}},
		{"pft-nbc", RelevanceInput{Title: "Colorado State fires Jim Mora for cause",
			Summary: "Mora coached the Atlanta Falcons and the Seattle Seahawks.",
			URL:     "https://www.nbcsports.com/nfl/profootballtalk/rumor-mill/news/colorado-state-fires-jim-mora-for-cause"}},
		{"pft-nbc", RelevanceInput{Title: "Colorado State fires Jim Mora for cause",
			URL: "https://www.nbcsports.com/nfl/profootballtalk/rumor-mill/news/colorado-state-fires-jim-mora-for-cause"}},
	}
	for _, tc := range cases {
		res := c.Classify(tc.in)
		if res.Decision == RelevanceAcceptNFL {
			t.Errorf("%s: classified accept_nfl (%v)", tc.in.URL, res.Reasons)
		}
		for _, p := range AdmissionPolicies {
			if p.Admit(res) == RelevanceAcceptNFL {
				t.Errorf("%s admitted under %s (%v)", tc.in.URL, p, res.Reasons)
			}
		}
		fs := FeedSource{ID: tc.source, Category: "national", Admission: AdmissionStrict}
		if fs.EffectiveAdmission().Admit(res) == RelevanceAcceptNFL {
			t.Errorf("%s admitted for the %s source", tc.in.URL, tc.source)
		}
	}
}

// Ruleset 3 evidence of another sport (other-sport team, college headline
// subject, URL slug) withholds an unconfirmed entry from a dedicated feed,
// while incidental context alone does not.
func TestAdmissionPolicy_DedicatedNegativeEvidenceV3(t *testing.T) {
	c := loadRelevanceTestClassifier(t)
	cases := []struct {
		name string
		in   RelevanceInput
		want RelevanceDecision
	}{
		{"other-sport team", RelevanceInput{Title: "Dodgers re-sign their ace"}, RelevanceRejectNonNFL},
		{"college subject", RelevanceInput{Title: "Colorado State fires its coach"}, RelevanceRejectNonNFL},
		{"college subject with nfl nickname", RelevanceInput{Title: "Ohio State star declares, Giants interested"}, RelevanceAmbiguous},
		{"other-sport slug", RelevanceInput{Title: "Lockout looms tonight", URL: "https://example.com/news/mlb-lockout-looms"}, RelevanceRejectNonNFL},
		{"former college star is background", RelevanceInput{Title: "Bears sign former Buckeyes captain"}, RelevanceAcceptNFL},
		{"incidental nfl only", RelevanceInput{Title: "Former NFL players open a youth camp"}, RelevanceAcceptNFL},
	}
	for _, tc := range cases {
		res := c.Classify(tc.in)
		for _, p := range []AdmissionPolicy{AdmissionNFLDedicated, AdmissionTeamDedicated} {
			if got := p.Admit(res); got != tc.want {
				t.Errorf("%s: %s = %s, want %s (%v)", tc.name, p, got, tc.want, res.Reasons)
			}
		}
		if AdmissionStrict.Admit(res) == RelevanceAcceptNFL {
			t.Errorf("%s: strict admitted (%v)", tc.name, res.Reasons)
		}
	}
}
