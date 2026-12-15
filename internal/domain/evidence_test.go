package domain

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// loadEvidenceTestClassifier builds the classifier from the committed
// conf/evidence.yaml and conf/teams.yaml, so the tests measure what runs in
// production.
func loadEvidenceTestClassifier(t *testing.T) *EvidenceClassifier {
	t.Helper()
	rules := loadEvidenceTestRules(t)
	c, err := NewEvidenceClassifier(rules, loadRelevanceTestTeams(t))
	if err != nil {
		t.Fatalf("build evidence classifier from conf: %v", err)
	}
	return c
}

func loadEvidenceTestRules(t *testing.T) EvidenceRules {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "..", "conf", "evidence.yaml"))
	if err != nil {
		t.Fatalf("read evidence.yaml: %v", err)
	}
	rules, err := ParseEvidenceRules(data)
	if err != nil {
		t.Fatalf("parse evidence.yaml: %v", err)
	}
	return rules
}

// loadRelevanceTestTeams reads the team names from the committed teams
// registry (issue #515: conf/teams/, one file per league).
func loadRelevanceTestTeams(t *testing.T) []Team {
	t.Helper()
	files, err := filepath.Glob(filepath.Join("..", "..", "conf", "teams", "*.yaml"))
	if err != nil || len(files) == 0 {
		t.Fatalf("read teams dir: %v (%d files)", err, len(files))
	}
	var teams []Team
	for _, f := range files {
		var tf struct {
			Teams []struct {
				Name      string `yaml:"name"`
				ShortName string `yaml:"short_name"`
			} `yaml:"teams"`
		}
		data, err := os.ReadFile(f) //nolint:gosec // committed config
		if err != nil {
			t.Fatalf("read %s: %v", f, err)
		}
		if err := yaml.Unmarshal(data, &tf); err != nil {
			t.Fatalf("parse %s: %v", f, err)
		}
		for _, tt := range tf.Teams {
			teams = append(teams, Team{Name: tt.Name, ShortName: tt.ShortName})
		}
	}
	return teams
}

type evidenceCase struct {
	name    string
	title   string
	summary string
	author  string
	want    EvidenceLevel
	reasons []string // must all be present
	absent  []string // must all be absent
}

func runEvidenceCases(t *testing.T, cases []evidenceCase) {
	t.Helper()
	c := loadEvidenceTestClassifier(t)
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := c.Classify(EvidenceInput{Title: tc.title, Summary: tc.summary, Author: tc.author})
			if got.State != tc.want {
				t.Errorf("state = %s, want %s (reasons %v)", got.State, tc.want, got.Reasons)
			}
			have := map[string]bool{}
			for _, r := range got.Reasons {
				have[r] = true
			}
			for _, r := range tc.reasons {
				if !have[r] {
					t.Errorf("missing reason %q in %v", r, got.Reasons)
				}
			}
			for _, r := range tc.absent {
				if have[r] {
					t.Errorf("unexpected reason %q in %v", r, got.Reasons)
				}
			}
			if got.Scope != EvidenceScopeArticle {
				t.Errorf("scope = %q, want article", got.Scope)
			}
			if got.RulesetVersion == "" {
				t.Error("ruleset version missing")
			}
		})
	}
}

// TestEvidence_ShoughIncident pins the production report of issue #340: the
// CBS Sports Tyler Shough injury update was labelled Unverified because it
// said "reportedly". Attributed reporting is at least "reported".
func TestEvidence_ShoughIncident(t *testing.T) {
	runEvidenceCases(t, []evidenceCase{
		{
			name:    "attributed to a named journalist",
			title:   "Tyler Shough injury update: Saints QB expected to miss time, Spencer Rattler to start",
			summary: "Shough reportedly suffered a high ankle sprain, according to NFL Network's Ian Rapoport.",
			author:  "Jonathan Jones",
			want:    EvidenceReported,
			reasons: []string{EvidenceReasonNamedAttribution, EvidenceReasonHedgedAttribution, EvidenceReasonByline},
			absent:  []string{EvidenceReasonSpeculation},
		},
		{
			name:    "reportedly alone is attribution, not a rumor",
			title:   "Tyler Shough injury update: Saints QB expected to miss time",
			summary: "Saints rookie Tyler Shough reportedly suffered a high ankle sprain on Sunday.",
			want:    EvidenceReported,
			reasons: []string{EvidenceReasonHedgedAttribution},
			absent:  []string{EvidenceReasonSpeculation},
		},
		{
			name:    "byline of a named journalist",
			title:   "Tyler Shough injury update: Saints QB out vs. Falcons, Spencer Rattler to start",
			author:  "Jonathan Jones",
			want:    EvidenceReported,
			reasons: []string{EvidenceReasonByline},
		},
		{
			name:    "per a named journalist",
			title:   "Saints QB Tyler Shough out for Week 14, per Ian Rapoport",
			want:    EvidenceReported,
			reasons: []string{EvidenceReasonNamedAttribution},
		},
		{
			name:    "journalist confirming is attribution, not official",
			title:   "Tyler Shough injury update",
			summary: "NFL Network's Ian Rapoport confirmed Shough will miss Sunday's game.",
			want:    EvidenceReported,
			reasons: []string{EvidenceReasonNamedAttribution},
			absent:  []string{EvidenceReasonOfficialConfirmation},
		},
	})
}

func TestEvidence_SubstringCollisions(t *testing.T) {
	runEvidenceCases(t, []evidenceCase{
		{name: "say inside Ramsay, sources inside resources", title: "Jalen Ramsay essay: Dolphins pour resources into secondary",
			want: EvidenceUnknown, reasons: []string{EvidenceReasonNoSignal}},
		{name: "claim is a waiver transaction", title: "Saints claim linebacker off waivers",
			summary: "New Orleans claims the former Bears linebacker.", want: EvidenceUnknown},
		{name: "signed inside designed and assigned", title: "Bills designed new plays as Allen assigned bigger role",
			want: EvidenceUnknown},
		{name: "injury report is not attribution", title: "Saints injury report: Shough listed as questionable",
			summary: "The Saints released their Wednesday injury report.", want: EvidenceUnknown},
		{name: "statement alone is not confirmation", title: "Chiefs' statement win over Bills", want: EvidenceUnknown,
			absent: []string{EvidenceReasonOfficialConfirmation}},
		{name: "rumormonger is not rumor", title: "Rumormongers and the NFL trade deadline", want: EvidenceUnknown,
			absent: []string{EvidenceReasonSpeculation}},
		{name: "yards per game", title: "Allen averaged 250 yards per game in November", want: EvidenceUnknown},
		{name: "title case per unit", title: "Bijan Robinson Averages 5.6 Yards Per Carry", want: EvidenceUnknown},
		{name: "officially without official actor", title: "Shough officially ruled out for Sunday", want: EvidenceUnknown,
			absent: []string{EvidenceReasonOfficialConfirmation}},
		{name: "revenue sources", title: "NFL owners look at new revenue sources", want: EvidenceUnknown},
	})
}

func TestEvidence_GenuineRumors(t *testing.T) {
	runEvidenceCases(t, []evidenceCase{
		{name: "trade rumors", title: "Trade rumors: Bills linked to Jaguars receiver", want: EvidenceUnverified,
			reasons: []string{EvidenceReasonSpeculation}},
		{name: "rumored", title: "Saints rumored to be interested in Kirk Cousins", want: EvidenceUnverified},
		{name: "speculation", title: "Speculation grows over Aaron Rodgers' future", want: EvidenceUnverified},
		{name: "rumor beats attribution", title: "Sources: Jets rumored to pursue veteran quarterback",
			want: EvidenceUnverified, reasons: []string{EvidenceReasonSpeculation, EvidenceReasonReportPrefix}},
		{name: "unconfirmed reports", title: "Unconfirmed reports link Cowboys to star pass rusher", want: EvidenceUnverified},
		{name: "rumor beats byline", title: "Rumor mill: Raiders could chase a quarterback", author: "Jane Doe",
			want: EvidenceUnverified},
	})
}

func TestEvidence_OfficialAnnouncements(t *testing.T) {
	runEvidenceCases(t, []evidenceCase{
		{name: "team announces", title: "Saints announce Tyler Shough will start Sunday", want: EvidenceConfirmed,
			reasons: []string{EvidenceReasonOfficialConfirmation}},
		{name: "the team confirmed", title: "Shough injury update", summary: "The team confirmed Shough suffered a high ankle sprain.",
			want: EvidenceConfirmed},
		{name: "passive by a team", title: "Shough injury update", summary: "Shough's injury was confirmed by the Saints on Monday.",
			want: EvidenceConfirmed},
		{name: "head coach confirmed", title: "Saints head coach Kellen Moore confirmed Shough will miss time",
			want: EvidenceConfirmed},
		{name: "full team name", title: "New Orleans Saints officially place Tyler Shough on injured reserve",
			want: EvidenceConfirmed},
		{name: "html markup", title: "<p>The <b>Saints</b> announced Shough&#39;s return</p>", want: EvidenceConfirmed},
		{name: "publisher brand is not official", title: "Saints sign veteran quarterback", author: "Saints.com",
			want: EvidenceUnknown, absent: []string{EvidenceReasonOfficialConfirmation, EvidenceReasonByline}},
		{name: "a team source is not the team", title: "Shough injury update",
			summary: "A team source confirmed Shough's injury to ESPN.", want: EvidenceReported,
			reasons: []string{EvidenceReasonSourceAttribution}, absent: []string{EvidenceReasonOfficialConfirmation}},
		{name: "NFL Network is not the league", title: "NFL Network announced its broadcast crew for Sunday",
			want: EvidenceUnknown, absent: []string{EvidenceReasonOfficialConfirmation}},
		{name: "confirmation inside a quote", title: `Allen: "The team confirmed it to me"`, want: EvidenceUnknown,
			absent: []string{EvidenceReasonOfficialConfirmation}},
	})
}

func TestEvidence_NegatedConfirmation(t *testing.T) {
	runEvidenceCases(t, []evidenceCase{
		{name: "has not confirmed", title: "Shough injury update", summary: "The Saints have not confirmed the injury.",
			want: EvidenceUnverified, reasons: []string{EvidenceReasonNegatedConfirmation},
			absent: []string{EvidenceReasonOfficialConfirmation}},
		{name: "declined to confirm, but attributed", title: "Shough injury update",
			summary: "The Saints declined to confirm the report, per ESPN's Adam Schefter.",
			want:    EvidenceReported, reasons: []string{EvidenceReasonNegatedConfirmation, EvidenceReasonNamedAttribution}},
		{name: "has yet to announce", title: "Saints have yet to announce a starter", want: EvidenceUnverified,
			reasons: []string{EvidenceReasonNegatedConfirmation}},
		{name: "contraction", title: "Saints haven't confirmed Shough's status", want: EvidenceUnverified},
		{name: "corroboration negated", title: "Shough update", summary: "No outlet has independently confirmed the report.",
			want: EvidenceUnverified, absent: []string{EvidenceReasonCorroboration}},
	})
}

func TestEvidence_AttributedStatements(t *testing.T) {
	runEvidenceCases(t, []evidenceCase{
		{name: "sources said", title: "Shough injury update", summary: "Shough will miss two weeks, sources said.",
			want: EvidenceReported, reasons: []string{EvidenceReasonSourceAttribution}},
		{name: "per a league source", title: "Shough out two weeks, per a league source", want: EvidenceReported,
			reasons: []string{EvidenceReasonSourceAttribution}},
		{name: "report prefix", title: "Report: Shough expected to miss two weeks", want: EvidenceReported,
			reasons: []string{EvidenceReasonReportPrefix}},
		{name: "named reporter reports", title: "Shough injury update", summary: "ESPN's Adam Schefter reported Shough will sit.",
			want: EvidenceReported, reasons: []string{EvidenceReasonNamedAttribution}},
		{name: "allegedly is attribution", title: "The player allegedly violated team rules", want: EvidenceReported,
			reasons: []string{EvidenceReasonHedgedAttribution}, absent: []string{EvidenceReasonSpeculation}},
		{name: "quoted statement", title: "Moore on Shough", summary: `"He's day to day," Moore said.`,
			want: EvidenceReported, reasons: []string{EvidenceReasonQuotedStatement}},
		{name: "rumor in a quote is not a rumor", title: "Allen on his future", summary: `"That's just a rumor," Allen said.`,
			want: EvidenceReported, absent: []string{EvidenceReasonSpeculation}},
		{name: "rebutted rumor", title: "Saints shot down rumors that Shough would be traded", want: EvidenceReported,
			reasons: []string{EvidenceReasonRefutedSpeculation}, absent: []string{EvidenceReasonSpeculation}},
		{name: "addresses speculation", title: "Allen addresses trade speculation", want: EvidenceReported},
		// Production 2026-12-03 (issue #344): rebuttals labelled Unverified.
		{name: "shuts down rumors", title: "'There Is No Plan' — Dianna Russini Shuts Down Rumors Linking Aaron Rodgers to the Broncos",
			author: "Jane Doe", want: EvidenceReported, reasons: []string{EvidenceReasonRefutedSpeculation}, absent: []string{EvidenceReasonSpeculation}},
		{name: "shut down speculation", title: "Erin Andrews, Charissa Thompson shut down Tom Brady speculation", want: EvidenceReported,
			reasons: []string{EvidenceReasonRefutedSpeculation}, absent: []string{EvidenceReasonSpeculation}},
		{name: "multiple reports", title: "Shough injury update", summary: "Multiple reports say Shough will miss two weeks.",
			want: EvidenceCorroborated, reasons: []string{EvidenceReasonCorroboration}},
		{name: "independently confirmed", title: "Shough injury update",
			summary: "Shough will miss two weeks, per Rapoport. ESPN independently confirmed the report.",
			want:    EvidenceCorroborated},
	})
}

func TestEvidence_UnrelatedClaimsAndEmptyMetadata(t *testing.T) {
	runEvidenceCases(t, []evidenceCase{
		{name: "plain game recap", title: "Saints beat Falcons 24-17", summary: "Shough threw two touchdowns.",
			want: EvidenceUnknown, reasons: []string{EvidenceReasonNoSignal}},
		{name: "empty", want: EvidenceUnknown, reasons: []string{EvidenceReasonNoMetadata}},
		{name: "whitespace only", title: "   ", summary: "\n\t", want: EvidenceUnknown, reasons: []string{EvidenceReasonNoMetadata}},
		{name: "punctuation only", title: "!!! ... ???", want: EvidenceUnknown, reasons: []string{EvidenceReasonNoMetadata}},
		{name: "invalid utf8", title: "\xff\xfe\xfd", want: EvidenceUnknown, reasons: []string{EvidenceReasonNoMetadata}},
		{name: "control characters", title: "Saints\x00 announce\x07 Shough starts", want: EvidenceConfirmed},
		{name: "unbalanced quote", title: `Allen said "it is`, want: EvidenceReported},
		{name: "staff byline is not a person", title: "Saints beat Falcons", author: "CBS Sports Staff",
			want: EvidenceUnknown, absent: []string{EvidenceReasonByline}},
		{name: "byline with email only", title: "Saints beat Falcons", author: "jdoe@example.com", want: EvidenceUnknown},
		{name: "byline only", author: "Jane Doe", want: EvidenceReported, reasons: []string{EvidenceReasonByline}},
	})
}

func TestEvidence_NilClassifier(t *testing.T) {
	var c *EvidenceClassifier
	got := c.Classify(EvidenceInput{Title: "Trade rumors: Bills linked to receiver"})
	if got.State != EvidenceUnknown || !reflect.DeepEqual(got.Reasons, []string{EvidenceReasonNoRuleset}) {
		t.Fatalf("nil classifier = %+v, want unknown/no_ruleset", got)
	}
	if c.Version() != "" {
		t.Fatalf("nil version = %q", c.Version())
	}
}

func TestEvidence_Attribution(t *testing.T) {
	c := loadEvidenceTestClassifier(t)
	got := c.Classify(EvidenceInput{
		Title:   "Tyler Shough injury update",
		Summary: "Shough will miss two weeks, according to NFL Network's Ian Rapoport.",
		Author:  "Jonathan Jones and Pete Prisco",
	})
	want := []EvidenceAttribution{
		{Kind: AttributionByline, Name: "Jonathan Jones"},
		{Kind: AttributionByline, Name: "Pete Prisco"},
		{Kind: AttributionNamed, Name: "NFL Network Ian Rapoport"},
	}
	if !reflect.DeepEqual(got.Attribution, want) {
		t.Fatalf("attribution = %+v, want %+v", got.Attribution, want)
	}
	long := strings.Repeat("Name ", 40)
	got = c.Classify(EvidenceInput{Title: "Update, per " + long})
	for _, a := range got.Attribution {
		if len([]rune(a.Name)) > maxAttributionRunes || len(strings.Fields(a.Name)) > maxAttributionWords {
			t.Fatalf("attribution not bounded: %q", a.Name)
		}
	}
}

// TestEvidence_AttributionStopsAtClauseBoundary (issue #344): a named
// attribution never runs across a comma, colon or dash into the previous
// clause. The tokens are unchanged, so every other rule is unaffected.
func TestEvidence_AttributionStopsAtClauseBoundary(t *testing.T) {
	c := loadEvidenceTestClassifier(t)
	cases := []struct {
		summary string
		want    string
	}{
		{"Shough hurt his right shoulder in Sunday's loss to the Bengals, NFL Network's Tom Pelissero reported.", "NFL Network Tom Pelissero"},
		{"Out indefinitely: Tom Pelissero reported the AC joint injury.", "Tom Pelissero"},
		{"Shough is out — per Tom Pelissero, Saints Coach Kellen Moore agreed.", "Tom Pelissero"},
		{"Saints QB Shough is out (Ian Rapoport reported)", "Ian Rapoport"},
	}
	for _, tc := range cases {
		got := c.Classify(EvidenceInput{Title: "Tyler Shough update", Summary: tc.summary})
		var names []string
		for _, a := range got.Attribution {
			names = append(names, a.Name)
		}
		if len(names) != 1 || names[0] != tc.want {
			t.Errorf("%q: attribution = %v, want [%s]", tc.summary, names, tc.want)
		}
	}
	// Without punctuation the run is unchanged.
	got := c.Classify(EvidenceInput{Title: "Shough out per NFL Network Tom Pelissero"})
	if len(got.Attribution) != 1 || got.Attribution[0].Name != "NFL Network Tom Pelissero" {
		t.Errorf("attribution = %+v", got.Attribution)
	}
}

// TestEvidence_Deterministic: the same metadata and ruleset version always
// produce identical evidence and reasons, whatever the YAML list order.
func TestEvidence_Deterministic(t *testing.T) {
	rules := loadEvidenceTestRules(t)
	teams := loadRelevanceTestTeams(t)
	a, err := NewEvidenceClassifier(rules, teams)
	if err != nil {
		t.Fatal(err)
	}
	reversed := rules
	rev := func(in []string) []string {
		out := make([]string, len(in))
		for i, v := range in {
			out[len(in)-1-i] = v
		}
		return out
	}
	reversed.SpeculationTerms = rev(rules.SpeculationTerms)
	reversed.ConfirmationVerbs = rev(rules.ConfirmationVerbs)
	reversed.OfficialActors = rev(rules.OfficialActors)
	reversed.SourceTerms = rev(rules.SourceTerms)
	reversed.NegationTerms = rev(rules.NegationTerms)
	reversed.CorroborationTerms = rev(rules.CorroborationTerms)
	b, err := NewEvidenceClassifier(reversed, teams)
	if err != nil {
		t.Fatal(err)
	}
	in := EvidenceInput{
		Title:   "Report: Saints have not confirmed Shough injury amid trade rumors",
		Summary: "Shough reportedly hurt his ankle, per ESPN's Adam Schefter. \"It's fine,\" Moore said.",
		Author:  "Jane Doe",
	}
	first, _ := json.Marshal(a.Classify(in))
	for i := 0; i < 5; i++ {
		again, _ := json.Marshal(a.Classify(in))
		other, _ := json.Marshal(b.Classify(in))
		if string(again) != string(first) || string(other) != string(first) {
			t.Fatalf("non-deterministic:\n%s\n%s\n%s", first, again, other)
		}
	}
}

func TestEvidenceRules_Validation(t *testing.T) {
	base := loadEvidenceTestRules(t)
	tests := []struct {
		name   string
		mutate func(r *EvidenceRules)
	}{
		{"missing version", func(r *EvidenceRules) { r.Version = " " }},
		{"overlap", func(r *EvidenceRules) { r.HedgeTerms = append(r.HedgeTerms, "rumor") }},
		{"empty entry", func(r *EvidenceRules) { r.SourceTerms = append(r.SourceTerms, "  ") }},
		{"multi-word set entry", func(r *EvidenceRules) { r.SpeechVerbs = append(r.SpeechVerbs, "told reporters") }},
		{"confirmation without actors", func(r *EvidenceRules) { r.OfficialActors = nil }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := base
			r.HedgeTerms = append([]string(nil), base.HedgeTerms...)
			r.SourceTerms = append([]string(nil), base.SourceTerms...)
			r.SpeechVerbs = append([]string(nil), base.SpeechVerbs...)
			tt.mutate(&r)
			if _, err := NewEvidenceClassifier(r, nil); err == nil {
				t.Fatal("want error")
			}
		})
	}
	if _, err := ParseEvidenceRules([]byte("version: \"1\"\nspeculation_term: [rumor]\n")); err == nil {
		t.Fatal("unknown key must fail")
	}
	if _, err := ParseEvidenceRules([]byte("version: [")); err == nil {
		t.Fatal("malformed yaml must fail")
	}
}

func TestArticleEvidenceInput_IgnoresURLAndSource(t *testing.T) {
	c := loadEvidenceTestClassifier(t)
	a := Article{
		SourceID: "cbssports-nfl",
		URL:      "https://example.com/nfl/rumor-mill/saints-qb-update/",
		Title:    "saints qb update",
		Summary:  "Shough threw two touchdowns.",
	}
	if got := c.Classify(ArticleEvidenceInput(a)); got.State != EvidenceUnknown {
		t.Fatalf("URL or source influenced evidence: %+v", got)
	}
}

func TestSanitizeByline(t *testing.T) {
	cases := map[string]string{
		"":                            "",
		"  Jonathan   Jones ":         "Jonathan Jones",
		"By Jonathan Jones":           "Jonathan Jones",
		"jdoe@example.com (Jane Doe)": "Jane Doe",
		"jdoe@example.com":            "",
		"<b>Jane</b> Doe":             "Jane Doe",
		"Jane\x00Doe\xff":             "Jane Doe",
		strings.Repeat("Name ", 50):   strings.TrimSpace(strings.Repeat("Name ", 50)[:maxBylineRunes]),
		"Jonathan Jones, Pete Prisco": "Jonathan Jones, Pete Prisco",
		"  , Jonathan Jones ,  ":      "Jonathan Jones",
	}
	for in, want := range cases {
		if got := SanitizeByline(in); got != want {
			t.Errorf("SanitizeByline(%q) = %q, want %q", in, got, want)
		}
	}
}

// TestStory_AuthorJSON: the byline round-trips through story_data and is
// omitted when empty, so stories without one marshal exactly as before.
func TestStory_AuthorJSON(t *testing.T) {
	s := Story{ID: "a", Title: "t", Author: "Jane Doe"}
	data, err := s.MarshalJSON()
	if err != nil {
		t.Fatal(err)
	}
	var back Story
	if err := back.UnmarshalJSON(data); err != nil {
		t.Fatal(err)
	}
	if back.Author != "Jane Doe" {
		t.Fatalf("author = %q", back.Author)
	}
	s.Author = ""
	data, _ = s.MarshalJSON()
	if strings.Contains(string(data), `"author"`) {
		t.Fatalf("empty author must be omitted: %s", data)
	}
	entry := FeedEntry{Title: "t", Source: "s", Author: "By Jane Doe"}
	if got := (Story{}).Canonicalize(entry).Author; got != "Jane Doe" {
		t.Fatalf("Canonicalize author = %q", got)
	}
	if got := NewArticle(entry, "id", "").Author; got != "Jane Doe" {
		t.Fatalf("NewArticle author = %q", got)
	}
}
