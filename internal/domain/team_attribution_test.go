package domain

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// loadAttributionTestRegistry builds the team registry from the committed
// teams registry (issue #515: conf/teams/, one file per league). Teams come
// from every file; the attribution block lives in exactly one of them.
func loadAttributionTestRegistry(t *testing.T) *TeamRegistry {
	t.Helper()
	files, err := filepath.Glob(filepath.Join("..", "..", "conf", "teams", "*.yaml"))
	if err != nil || len(files) == 0 {
		t.Fatal(err)
	}
	type attributionBlock struct {
		BackgroundPrefixes []string `yaml:"background_prefixes"`
		BackgroundClauses  []string `yaml:"background_clauses"`
		MaxClauseGap       int      `yaml:"max_clause_gap"`
		OpponentCues       []string `yaml:"opponent_cues"`
		ComparisonCues     []string `yaml:"comparison_cues"`
		MaxCueGap          int      `yaml:"max_cue_gap"`
		EventCues          struct {
			Game        []string `yaml:"game"`
			Injury      []string `yaml:"injury"`
			Transaction []string `yaml:"transaction"`
		} `yaml:"event_cues"`
		ProgramNameLeagues []string `yaml:"program_name_leagues"`
	}
	var (
		teams   []Team
		rules   attributionBlock
		ruleSet bool
	)
	for _, f := range files {
		data, err := os.ReadFile(f) //nolint:gosec // committed config
		if err != nil {
			t.Fatal(err)
		}
		var tf struct {
			League string `yaml:"league"`
			Teams  []struct {
				League          string   `yaml:"league"`
				Slug            string   `yaml:"slug"`
				Name            string   `yaml:"name"`
				ShortName       string   `yaml:"short_name"`
				Abbreviation    string   `yaml:"abbreviation"`
				Aliases         []string `yaml:"aliases"`
				OtherSportNames []string `yaml:"other_sport_names"`
			} `yaml:"teams"`
			Attribution *attributionBlock `yaml:"attribution"`
		}
		if err := yaml.Unmarshal(data, &tf); err != nil {
			t.Fatal(err)
		}
		for _, tt := range tf.Teams {
			league := tt.League
			if league == "" {
				league = tf.League
			}
			teams = append(teams, Team{Slug: tt.Slug, Name: tt.Name, ShortName: tt.ShortName, Abbreviation: tt.Abbreviation,
				Aliases: tt.Aliases, OtherSportNames: tt.OtherSportNames, League: league})
		}
		if tf.Attribution != nil {
			if ruleSet {
				t.Fatal("attribution block defined in more than one file")
			}
			rules = *tf.Attribution
			ruleSet = true
		}
	}
	reg, err := NewTeamRegistryWithRules(TeamAttributionRules{
		BackgroundPrefixes:   rules.BackgroundPrefixes,
		BackgroundClauses:    rules.BackgroundClauses,
		MaxClauseGap:         rules.MaxClauseGap,
		OpponentCues:         rules.OpponentCues,
		ComparisonCues:       rules.ComparisonCues,
		MaxCueGap:            rules.MaxCueGap,
		GameEventCues:        rules.EventCues.Game,
		InjuryEventCues:      rules.EventCues.Injury,
		ProgramNameLeagues:   rules.ProgramNameLeagues,
		TransactionEventCues: rules.EventCues.Transaction,
	}, teams...)
	if err != nil {
		t.Fatal(err)
	}
	return reg
}

// TestTeamAttribution_Fixtures runs every fixture through classification,
// admission and attribution with the committed configuration (issue #336).
func TestTeamAttribution_Fixtures(t *testing.T) {
	c := loadRelevanceTestClassifier(t)
	reg := loadAttributionTestRegistry(t)
	data, err := os.ReadFile(filepath.Join("testdata", "team_attribution", "cases.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	var fx struct {
		Cases []struct {
			Name       string   `yaml:"name"`
			Title      string   `yaml:"title"`
			Summary    string   `yaml:"summary"`
			URL        string   `yaml:"url"`
			Tags       []string `yaml:"tags"`
			Policy     string   `yaml:"policy"`
			Admitted   bool     `yaml:"admitted"`
			Teams      []string `yaml:"teams"`
			Background []string `yaml:"background"`
			Context    []string `yaml:"context"`
			Event      string   `yaml:"event"`
		} `yaml:"cases"`
	}
	if err := yaml.Unmarshal(data, &fx); err != nil {
		t.Fatal(err)
	}
	if len(fx.Cases) == 0 {
		t.Fatal("no fixtures")
	}
	for _, tc := range fx.Cases {
		t.Run(tc.Name, func(t *testing.T) {
			policy := AdmissionStrict
			if tc.Policy != "" {
				p, err := ParseAdmissionPolicy(tc.Policy)
				if err != nil {
					t.Fatal(err)
				}
				policy = p
			}
			tr := TraceAttribution(c, policy, reg, RelevanceInput{Title: tc.Title, Summary: tc.Summary, URL: tc.URL, Tags: tc.Tags})
			if got := tr.Admission == RelevanceAcceptNFL; got != tc.Admitted {
				t.Fatalf("admitted = %v (%s %v), want %v", got, tr.Admission, tr.Relevance.Reasons, tc.Admitted)
			}
			want := tc.Teams
			if want == nil {
				want = []string{}
			}
			if !reflect.DeepEqual(tr.Teams, want) {
				t.Errorf("teams = %v, want %v\nmentions: %+v", tr.Teams, want, tr.Mentions)
			}
			for _, bg := range tc.Background {
				found := false
				for _, m := range tr.Mentions {
					if m.Matched == bg {
						found = true
						if m.Role != TeamRoleBackground || m.Attributed {
							t.Errorf("%q: role %s attributed %v, want background", bg, m.Role, m.Attributed)
						}
					}
				}
				if !found {
					t.Errorf("background mention %q not traced: %+v", bg, tr.Mentions)
				}
			}
			if tc.Event != "" && string(tr.Event) != tc.Event {
				t.Errorf("event = %s (cue %q), want %s", tr.Event, tr.EventCue, tc.Event)
			}
			for _, cx := range tc.Context {
				found := false
				for _, m := range tr.Mentions {
					if m.Matched == cx {
						found = true
						if (m.Role != TeamRoleOpponent && m.Role != TeamRoleComparison) || m.Attributed {
							t.Errorf("%q: role %s attributed %v reason %s, want contextual", cx, m.Role, m.Attributed, m.Reason)
						}
					}
				}
				if !found {
					t.Errorf("contextual mention %q not traced: %+v", cx, tr.Mentions)
				}
			}
		})
	}
}

func attributionTestRegistry(t *testing.T) *TeamRegistry {
	t.Helper()
	teams := []Team{
		{Slug: "atlanta-falcons", Name: "Atlanta Falcons", ShortName: "Falcons", Abbreviation: "ATL", Aliases: []string{"atl falcons", "falcons"},
			OtherSportNames: []string{"Air Force Falcons"}},
		{Slug: "seattle-seahawks", Name: "Seattle Seahawks", ShortName: "Seahawks", Abbreviation: "SEA"},
		{Slug: "new-orleans-saints", Name: "New Orleans Saints", ShortName: "Saints", Abbreviation: "NO", Aliases: []string{"no saints"}},
		{Slug: "green-bay-packers", Name: "Green Bay Packers", ShortName: "Packers", Abbreviation: "GB", Aliases: []string{"green bay", "gb packers"}},
		{Slug: "new-york-giants", Name: "New York Giants", ShortName: "Giants", Abbreviation: "NYG", Aliases: []string{"ny giants"},
			OtherSportNames: []string{"San Francisco Giants"}},
	}
	reg, err := NewTeamRegistryWithRules(TeamAttributionRules{
		BackgroundPrefixes: []string{"former", "ex"},
		BackgroundClauses:  []string{"who coached", "spent"},
		MaxClauseGap:       4,
	}, teams...)
	if err != nil {
		t.Fatal(err)
	}
	return reg
}

func mentionFor(t *testing.T, a TeamAttribution, matched string) TeamMention {
	t.Helper()
	for _, m := range a.Mentions {
		if m.Matched == matched {
			return m
		}
	}
	t.Fatalf("no mention %q in %+v", matched, a.Mentions)
	return TeamMention{}
}

func TestTeamAttribution_AliasKinds(t *testing.T) {
	reg := attributionTestRegistry(t)
	a := reg.Attribute(TeamAttributionInput{
		Title:      "Green Bay edges ATL as NY Giants watch",
		Summary:    "The Falcons and the GB Packers met.",
		NFLContext: true,
	})
	for matched, kind := range map[string]TeamAliasKind{
		"green bay":  TeamAliasCity,
		"ATL":        TeamAliasAbbreviation,
		"ny giants":  TeamAliasFullName,
		"falcons":    TeamAliasNickname,
		"gb packers": TeamAliasNickname,
	} {
		if m := mentionFor(t, a, matched); m.Kind != kind {
			t.Errorf("%q kind = %s, want %s", matched, m.Kind, kind)
		}
	}
	if got := mentionFor(t, a, "green bay").Role; got != TeamRolePrimary {
		t.Errorf("headline role = %s, want primary", got)
	}
	if got := mentionFor(t, a, "falcons").Role; got != TeamRoleSecondary {
		t.Errorf("summary role = %s, want secondary", got)
	}
	want := []string{"atlanta-falcons", "green-bay-packers", "new-york-giants"}
	if !reflect.DeepEqual(a.Teams, want) {
		t.Errorf("teams = %v, want %v", a.Teams, want)
	}
}

func TestTeamAttribution_WeakAliasesNeedNFLContext(t *testing.T) {
	reg := attributionTestRegistry(t)
	weak := reg.Attribute(TeamAttributionInput{Title: "Falcons, Giants and ATL in Green Bay"})
	if len(weak.Teams) != 0 {
		t.Errorf("weak aliases without NFL context attributed %v", weak.Teams)
	}
	for _, m := range weak.Mentions {
		if m.Reason != TeamReasonNoNFLContext {
			t.Errorf("%q reason = %s, want %s", m.Matched, m.Reason, TeamReasonNoNFLContext)
		}
	}
	full := reg.Attribute(TeamAttributionInput{Title: "Atlanta Falcons news"})
	if !reflect.DeepEqual(full.Teams, []string{"atlanta-falcons"}) {
		t.Errorf("full name without context = %v, want [atlanta-falcons]", full.Teams)
	}
}

func TestTeamAttribution_AbbreviationsAreCaseSensitive(t *testing.T) {
	reg := attributionTestRegistry(t)
	for _, tc := range []struct {
		title string
		want  []string
	}{
		{"atl and no deal", []string{}},
		{"There are no saints here", []string{"new-orleans-saints"}}, // bare nickname, NFL context
		{"NO Saints sign a kicker", []string{"new-orleans-saints"}},
		{"ATL beats NO", []string{"atlanta-falcons", "new-orleans-saints"}},
		{"ATL", []string{"atlanta-falcons"}},
		{"NO WAY THE ATL DEAL HAPPENS", []string{}}, // shouting headline
	} {
		got := reg.Attribute(TeamAttributionInput{Title: tc.title, NFLContext: true}).Teams
		if !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%q = %v, want %v", tc.title, got, tc.want)
		}
	}
	noSaints := reg.Attribute(TeamAttributionInput{Title: "There are no saints here", NFLContext: true})
	if m := mentionFor(t, noSaints, "saints"); m.Kind != TeamAliasNickname {
		t.Errorf("lower-case 'no saints' matched as %+v, want the bare nickname", m)
	}
}

func TestTeamAttribution_BackgroundMentions(t *testing.T) {
	reg := attributionTestRegistry(t)
	for _, tc := range []struct {
		summary string
		want    []string
		cue     string
	}{
		{"Mora, a former Atlanta Falcons and Seattle Seahawks head coach.", []string{}, "former"},
		{"Mora, an ex-Falcons coach.", []string{}, "ex"},
		{"Mora, who coached the Falcons, was fired.", []string{}, "who coached"},
		{"He spent four seasons with the Falcons.", []string{}, "spent"},
		{"He spent many many many good seasons with the Falcons.", []string{"atlanta-falcons"}, ""}, // beyond the gap
		{"A former Falcons coach now leads the Seahawks.", []string{"seattle-seahawks"}, "former"},
	} {
		a := reg.Attribute(TeamAttributionInput{Summary: tc.summary, NFLContext: true})
		if !reflect.DeepEqual(a.Teams, tc.want) {
			t.Errorf("%q teams = %v, want %v (%+v)", tc.summary, a.Teams, tc.want, a.Mentions)
		}
		if tc.cue != "" && a.Mentions[0].Cue != tc.cue {
			t.Errorf("%q cue = %q, want %q", tc.summary, a.Mentions[0].Cue, tc.cue)
		}
	}
}

func TestTeamAttribution_OtherSportNamesAndCities(t *testing.T) {
	reg := attributionTestRegistry(t)
	if got := reg.Attribute(TeamAttributionInput{Title: "San Francisco Giants and Air Force Falcons", NFLContext: true}).Teams; len(got) != 0 {
		t.Errorf("other-sport names attributed %v", got)
	}
	// A city alias is also a place or a surname ("Parker Washington"): it
	// only corroborates a team named by another alias.
	for _, in := range []TeamAttributionInput{
		{Title: "NFL notes", Summary: "The game in Green Bay was cold."},
		{Title: "Green Bay cold front hits NFL slate"},
	} {
		in.NFLContext = true
		a := reg.Attribute(in)
		if len(a.Teams) != 0 || mentionFor(t, a, "green bay").Reason != TeamReasonCityUncorroborated {
			t.Errorf("lone city = %+v, want traced but not attributed", a)
		}
	}
	a := reg.Attribute(TeamAttributionInput{Title: "Packers win", Summary: "Green Bay rallied.", NFLContext: true})
	if !reflect.DeepEqual(a.Teams, []string{"green-bay-packers"}) || !mentionFor(t, a, "green bay").Attributed {
		t.Errorf("corroborated city = %+v", a)
	}
}

func TestTeamAttribution_DeterministicAndNil(t *testing.T) {
	reg := attributionTestRegistry(t)
	in := TeamAttributionInput{Title: "Falcons beat Saints", Summary: "A former Giants coach watched.", NFLContext: true}
	first := reg.Attribute(in)
	for i := 0; i < 20; i++ {
		if got := reg.Attribute(in); !reflect.DeepEqual(got, first) {
			t.Fatalf("run %d differs: %+v vs %+v", i, got, first)
		}
	}
	var nilReg *TeamRegistry
	if got := nilReg.Attribute(in); len(got.Teams) != 0 {
		t.Errorf("nil registry = %v", got.Teams)
	}
	if got := reg.Attribute(TeamAttributionInput{NFLContext: true}); len(got.Teams) != 0 || len(got.Mentions) != 0 {
		t.Errorf("empty input = %+v", got)
	}
}

func TestTeamAttribution_InvalidRules(t *testing.T) {
	team := Team{Slug: "x", Name: "X Team", ShortName: "Team", Abbreviation: "X"}
	for name, rules := range map[string]TeamAttributionRules{
		"empty prefix": {BackgroundPrefixes: []string{" "}},
		"empty clause": {BackgroundClauses: []string{"!"}},
		"negative gap": {MaxClauseGap: -1},
	} {
		if _, err := NewTeamRegistryWithRules(rules, team); err == nil {
			t.Errorf("%s: want error", name)
		}
	}
	bad := team
	bad.OtherSportNames = []string{"  "}
	if _, err := NewTeamRegistryWithRules(TeamAttributionRules{}, bad); err == nil || !strings.Contains(err.Error(), "other_sport_names") {
		t.Errorf("empty other_sport_names: err = %v", err)
	}
	defer func() {
		if recover() == nil {
			t.Error("NewTeamRegistry with invalid teams: want panic")
		}
	}()
	NewTeamRegistry(bad)
}

func TestTraceAttribution_NotAdmittedNeverAttributes(t *testing.T) {
	c, err := NewRelevanceClassifier(RelevanceRules{Version: "t", NFLTerms: []string{"nfl"}, NonNFLTerms: []string{"ncaa"}},
		[]Team{{Name: "Atlanta Falcons", ShortName: "Falcons", Abbreviation: "ATL"}})
	if err != nil {
		t.Fatal(err)
	}
	reg := attributionTestRegistry(t)
	tr := TraceAttribution(c, AdmissionStrict, reg, RelevanceInput{Title: "NCAA program hires Atlanta Falcons assistant"})
	if tr.Admission == RelevanceAcceptNFL || len(tr.Teams) != 0 {
		t.Fatalf("trace = %+v, want withheld without teams", tr)
	}
	if m := mentionFor(t, TeamAttribution{Mentions: tr.Mentions}, "atlanta falcons"); m.Attributed || m.Reason != TeamReasonNotAdmitted {
		t.Errorf("mention = %+v, want reason %s", m, TeamReasonNotAdmitted)
	}
	ok := TraceAttribution(c, AdmissionStrict, reg, RelevanceInput{Title: "NFL: Atlanta Falcons sign a kicker"})
	if !reflect.DeepEqual(ok.Teams, []string{"atlanta-falcons"}) {
		t.Errorf("admitted trace teams = %v", ok.Teams)
	}
}

// Background affiliations are a clustering hint only (issue #336): they
// raise entity affinity between reports of the same story but never count
// in team-based importance scoring.
func TestTeamAttribution_BackgroundIsClusteringHintOnly(t *testing.T) {
	reg := attributionTestRegistry(t)
	a := reg.Attribute(TeamAttributionInput{Title: "Seahawks host former Falcons receiver", NFLContext: true})
	if !reflect.DeepEqual(a.Teams, []string{"seattle-seahawks"}) || !reflect.DeepEqual(a.Background, []string{"atlanta-falcons"}) {
		t.Fatalf("attribution = %+v", a)
	}
	// A team both attributed and mentioned as background is not background.
	both := reg.Attribute(TeamAttributionInput{Title: "Falcons rehire former Falcons coach", NFLContext: true})
	if len(both.Background) != 0 {
		t.Errorf("background = %v, want none when the team is attributed", both.Background)
	}

	withBg := Article{Teams: a.Teams, BackgroundTeams: a.Background}
	other := Article{Teams: []string{"seattle-seahawks", "atlanta-falcons"}}
	if got := EntityAffinity(withBg, other); got != 1.0 {
		t.Errorf("affinity with background = %v, want 1.0", got)
	}
	if got := EntityAffinity(Article{Teams: a.Teams}, other); got != 0.5 {
		t.Errorf("affinity without background = %v, want 0.5", got)
	}
	if !reflect.DeepEqual(withBg.EntityKeys(), []string{"seattle-seahawks"}) {
		t.Errorf("EntityKeys = %v, want attributed teams only", withBg.EntityKeys())
	}
	if !reflect.DeepEqual(withBg.ClusterKeys(), []string{"atlanta-falcons", "seattle-seahawks"}) {
		t.Errorf("ClusterKeys = %v", withBg.ClusterKeys())
	}
	s := NewScorer()
	if s.computeImportanceScore(StoryGroup{Articles: []Article{withBg}}) != s.computeImportanceScore(StoryGroup{Articles: []Article{{Teams: a.Teams}}}) {
		t.Error("background teams changed the importance score")
	}
}
