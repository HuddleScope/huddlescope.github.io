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
