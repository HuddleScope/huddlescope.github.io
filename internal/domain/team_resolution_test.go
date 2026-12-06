package domain

import (
	"reflect"
	"strings"
	"testing"
)

// contextTestRegistry is attributionTestRegistry with the contextual cues of
// issue #342.
func contextTestRegistry(t *testing.T) *TeamRegistry {
	t.Helper()
	teams := []Team{
		{Slug: "new-orleans-saints", Name: "New Orleans Saints", ShortName: "Saints", Abbreviation: "NO"},
		{Slug: "cincinnati-bengals", Name: "Cincinnati Bengals", ShortName: "Bengals", Abbreviation: "CIN"},
		{Slug: "green-bay-packers", Name: "Green Bay Packers", ShortName: "Packers", Abbreviation: "GB"},
		{Slug: "pittsburgh-steelers", Name: "Pittsburgh Steelers", ShortName: "Steelers", Abbreviation: "PIT"},
		{Slug: "kansas-city-chiefs", Name: "Kansas City Chiefs", ShortName: "Chiefs", Abbreviation: "KC"},
	}
	reg, err := NewTeamRegistryWithRules(TeamAttributionRules{
		BackgroundPrefixes:   []string{"former"},
		OpponentCues:         []string{"against", "vs", "loss to", "beat", "host", "hosts"},
		ComparisonCues:       []string{"like", "than"},
		GameEventCues:        []string{"recap", "preview", "beat"},
		InjuryEventCues:      []string{"injury", "injured"},
		TransactionEventCues: []string{"sign", "trade"},
	}, teams...)
	if err != nil {
		t.Fatal(err)
	}
	return reg
}

func TestTeamAttribution_ContextualOpponents(t *testing.T) {
	reg := contextTestRegistry(t)
	cases := []struct {
		name, title, summary string
		event                TeamEvent
		teams, context       []string
	}{
		{"injury opponent and next opponent are context",
			"Saints QB Shough out after injury", "Hurt in the loss to the Bengals; Rattler starts against the Packers.",
			TeamEventInjury, []string{"new-orleans-saints"}, []string{"cincinnati-bengals", "green-bay-packers"}},
		{"injury wins over a game cue in the same headline",
			"Saints beat Bengals but Shough injured", "",
			TeamEventInjury, []string{"new-orleans-saints"}, []string{"cincinnati-bengals"}},
		{"game recap attributes the opponent anywhere",
			"Saints recap: Rattler steady", "New Orleans held on against the Bengals.",
			TeamEventGame, []string{"cincinnati-bengals", "new-orleans-saints"}, nil},
		{"score in the headline is a game",
			"Rattler leads Saints 24-17 against the Bengals", "",
			TeamEventGame, []string{"cincinnati-bengals", "new-orleans-saints"}, nil},
		{"matchup headline without event keeps both",
			"Saints host Bengals", "",
			TeamEventOther, []string{"cincinnati-bengals", "new-orleans-saints"}, nil},
		{"summary opponent without event is context",
			"Saints name Rattler starter", "He starts against the Packers.",
			TeamEventOther, []string{"new-orleans-saints"}, []string{"green-bay-packers"}},
		{"the summary sets the event when the headline has none",
			"Rattler steady for New Orleans Saints", "Saints beat the Bengals in Cincinnati.",
			TeamEventGame, []string{"cincinnati-bengals", "new-orleans-saints"}, nil},
		{"coordinated opponents share the cue",
			"Saints QB injured", "Hurt against the Bengals and the Steelers.",
			TeamEventInjury, []string{"new-orleans-saints"}, []string{"cincinnati-bengals", "pittsburgh-steelers"}},
		{"a cue never reaches past another team",
			"Saints injury update", "Hurt against Bengals as Steelers watch.",
			TeamEventInjury, []string{"new-orleans-saints", "pittsburgh-steelers"}, []string{"cincinnati-bengals"}},
		{"comparison is context even in a game story",
			"Saints preview: an offense like the Chiefs", "",
			TeamEventGame, []string{"new-orleans-saints"}, []string{"kansas-city-chiefs"}},
		{"a trade partner without a cue stays attributed",
			"Saints trade WR to the Bengals", "",
			TeamEventTransaction, []string{"cincinnati-bengals", "new-orleans-saints"}, nil},
		{"a team both subject and opponent stays attributed",
			"Bengals QB injured", "Hurt against the Saints; the Bengals play the Steelers next.",
			TeamEventInjury, []string{"cincinnati-bengals", "pittsburgh-steelers"}, []string{"new-orleans-saints"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := reg.Attribute(TeamAttributionInput{Title: tc.title, Summary: tc.summary, NFLContext: true})
			if got.Event != tc.event {
				t.Errorf("event = %s (cue %q), want %s", got.Event, got.EventCue, tc.event)
			}
			if !reflect.DeepEqual(got.Teams, tc.teams) {
				t.Errorf("teams = %v, want %v\n%+v", got.Teams, tc.teams, got.Mentions)
			}
			if !reflect.DeepEqual(got.Context, tc.context) {
				t.Errorf("context = %v, want %v\n%+v", got.Context, tc.context, got.Mentions)
			}
		})
	}
}

func TestTeamAttribution_OpponentReasons(t *testing.T) {
	reg := contextTestRegistry(t)
	injury := reg.Attribute(TeamAttributionInput{Title: "Saints QB injured", Summary: "Hurt in the loss to the Bengals.", NFLContext: true})
	if m := mentionFor(t, injury, "bengals"); m.Role != TeamRoleOpponent || m.Cue != "loss to" || m.Reason != TeamReasonContextualOpponent || m.Attributed {
		t.Errorf("injury opponent = %+v", m)
	}
	game := reg.Attribute(TeamAttributionInput{Title: "Saints beat Bengals", NFLContext: true})
	if m := mentionFor(t, game, "bengals"); m.Role != TeamRoleOpponent || m.Reason != TeamReasonGameParticipant || !m.Attributed {
		t.Errorf("game opponent = %+v", m)
	}
	cmp := reg.Attribute(TeamAttributionInput{Title: "Saints better than the Chiefs", NFLContext: true})
	if m := mentionFor(t, cmp, "chiefs"); m.Role != TeamRoleComparison || m.Reason != TeamReasonComparison || m.Attributed {
		t.Errorf("comparison = %+v", m)
	}
	// Without NFL context a nickname opponent is still not attributed.
	weak := reg.Attribute(TeamAttributionInput{Title: "Saints beat Bengals", NFLContext: false})
	if len(weak.Teams) != 0 {
		t.Errorf("teams without NFL context = %v", weak.Teams)
	}
	// Without contextual rules (the GATE-03 behavior) every mention keeps
	// its role and no event is read.
	plain := NewTeamRegistry(Team{Slug: "cincinnati-bengals", Name: "Cincinnati Bengals", ShortName: "Bengals", Abbreviation: "CIN"})
	if got := plain.Attribute(TeamAttributionInput{Title: "Shough injured", Summary: "against the Bengals", NFLContext: true}); !reflect.DeepEqual(got.Teams, []string{"cincinnati-bengals"}) || got.Event != TeamEventOther {
		t.Errorf("no rules = %+v", got)
	}
}

func TestTeamAttribution_InvalidContextRules(t *testing.T) {
	team := Team{Slug: "x", Name: "X Team", ShortName: "Team", Abbreviation: "X"}
	for name, rules := range map[string]TeamAttributionRules{
		"negative cue gap": {MaxCueGap: -1},
		"empty opponent":   {OpponentCues: []string{" "}},
		"empty comparison": {ComparisonCues: []string{"!"}},
		"empty game cue":   {GameEventCues: []string{""}},
	} {
		if _, err := NewTeamRegistryWithRules(rules, team); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}

func TestResolveArticleTeams(t *testing.T) {
	reg := contextTestRegistry(t)
	// Stored before #342 with the opponent; a feed hint the text never
	// mentions is kept.
	got := reg.ResolveArticleTeams([]string{"cincinnati-bengals", "new-orleans-saints", "hinted-team"},
		"Saints QB Shough out after injury", "Hurt in the loss to the Bengals; a former Steelers backup starts.")
	if want := []string{"new-orleans-saints", "hinted-team"}; !reflect.DeepEqual(got.Teams, want) {
		t.Errorf("teams = %v, want %v", got.Teams, want)
	}
	if want := []string{"cincinnati-bengals"}; !reflect.DeepEqual(got.Context, want) {
		t.Errorf("context = %v, want %v", got.Context, want)
	}
	if want := []string{"pittsburgh-steelers"}; !reflect.DeepEqual(got.Background, want) {
		t.Errorf("background = %v, want %v", got.Background, want)
	}
	var nilReg *TeamRegistry
	if got := nilReg.ResolveArticleTeams([]string{"a"}, "t", "s"); !reflect.DeepEqual(got.Teams, []string{"a"}) {
		t.Errorf("nil registry = %+v", got)
	}
}

func TestGroupTeams(t *testing.T) {
	saints, bengals, packers := "new-orleans-saints", "cincinnati-bengals", "green-bay-packers"
	injury := func(id string) Article {
		return Article{ID: id, Teams: []string{saints}, ContextTeams: []string{bengals, packers}}
	}
	recap := Article{ID: "r", Teams: []string{bengals, saints}}

	cases := []struct {
		name string
		arts []Article
		want []string
	}{
		{"injury reports never surface the opponent", []Article{injury("a"), injury("b")}, []string{saints}},
		{"a game every report attributes keeps both", []Article{recap, {ID: "r2", Teams: []string{saints, bengals}}}, []string{bengals, saints}},
		{"one recap joined with injury reports is outvoted", []Article{injury("a"), injury("b"), recap}, []string{saints}},
		{"a recap and one injury report tie and keep both", []Article{injury("a"), recap}, []string{bengals, saints}},
		{"background counts as context", []Article{{ID: "a", Teams: []string{saints}, BackgroundTeams: []string{bengals}},
			{ID: "b", Teams: []string{saints}, BackgroundTeams: []string{bengals}}, {ID: "c", Teams: []string{bengals, saints}}}, []string{saints}},
		{"context alone never adds a team", []Article{{ID: "a", ContextTeams: []string{bengals}}}, nil},
		{"duplicates and blanks inside one article count once", []Article{{ID: "a", Teams: []string{saints, " new-orleans-saints ", ""}, ContextTeams: []string{saints}}}, []string{saints}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			g := StoryGroup{ID: "g", Articles: tc.arts}
			if got := GroupTeams(g); !reflect.DeepEqual(got, tc.want) {
				t.Errorf("GroupTeams = %v, want %v", got, tc.want)
			}
			// Order-independent.
			rev := make([]Article, len(tc.arts))
			for i, a := range tc.arts {
				rev[len(tc.arts)-1-i] = a
			}
			if got := GroupTeams(StoryGroup{ID: "g", Articles: rev}); !reflect.DeepEqual(got, tc.want) {
				t.Errorf("reversed GroupTeams = %v, want %v", got, tc.want)
			}
		})
	}
}

// TestContextualTeamsNeverRaiseImportance (issue #342): a contextual
// opponent never increases importance, and the snapshot and story page of a
// group agree on its teams.
func TestContextualTeamsNeverRaiseImportance(t *testing.T) {
	scorer := NewScorer()
	pub := "2026-12-01T10:00:00Z"
	base := Article{ID: "a", SourceID: "cbs", Title: "saints qb shough out", URL: "https://example.org/a", PublishedAt: pub,
		Teams: []string{"new-orleans-saints"}}
	withContext := base
	withContext.ContextTeams = []string{"cincinnati-bengals", "green-bay-packers"}
	withContext.BackgroundTeams = []string{"pittsburgh-steelers"}

	plain := scorer.computeImportanceScore(StoryGroup{ID: "g", Articles: []Article{base}})
	ctx := scorer.computeImportanceScore(StoryGroup{ID: "g", Articles: []Article{withContext}})
	if plain != ctx {
		t.Errorf("importance with context = %v, without = %v", ctx, plain)
	}

	g := StoryGroup{ID: "g", Headline: base.Title, Articles: []Article{withContext}}
	page, err := BuildStoryDetailPage(g, NewStaticSourceResolver(nil), mustParseTime(t, pub))
	if err != nil {
		t.Fatal(err)
	}
	reg := NewTeamRegistry(Team{Slug: "new-orleans-saints", Name: "New Orleans Saints", ShortName: "Saints", Abbreviation: "NO"},
		Team{Slug: "cincinnati-bengals", Name: "Cincinnati Bengals", ShortName: "Bengals", Abbreviation: "CIN"})
	snapTeams, _, _ := groupEntities(g, reg)
	if !reflect.DeepEqual(page.Teams, snapTeams) || strings.Join(snapTeams, ",") != "new-orleans-saints" {
		t.Errorf("story page teams = %v, snapshot teams = %v", page.Teams, snapTeams)
	}
}

// TestTeamAttribution_ProgramNameLeagues (issue #315): in a league named in
// ProgramNameLeagues, the school part of a team's name attributes on its own
// in that league's stories only; elsewhere it stays a city alias that only
// corroborates.
func TestTeamAttribution_ProgramNameLeagues(t *testing.T) {
	teams := []Team{
		{Slug: "indiana-hoosiers", Name: "Indiana Hoosiers", ShortName: "Hoosiers", Abbreviation: "IU", Aliases: []string{"indiana"}, League: "ncaa-fbs"},
		{Slug: "green-bay-packers", Name: "Green Bay Packers", ShortName: "Packers", Abbreviation: "GB", Aliases: []string{"green bay"}, League: "nfl"},
	}
	reg, err := NewTeamRegistryWithRules(TeamAttributionRules{ProgramNameLeagues: []string{"ncaa-fbs"}}, teams...)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		title   string
		leagues []string
		want    []string
	}{
		{"Indiana wins the Big Ten title", []string{"ncaa-fbs"}, []string{"indiana-hoosiers"}},
		{"Packers sign Indiana product", []string{"nfl"}, []string{"green-bay-packers"}},
		{"Indiana wins the Big Ten title", nil, []string{}},
		{"Green Bay weather delays practice", []string{"nfl"}, []string{}},
	} {
		got := reg.Attribute(TeamAttributionInput{Title: tc.title, NFLContext: true, Leagues: tc.leagues})
		if got.Teams == nil {
			got.Teams = []string{}
		}
		if !reflect.DeepEqual(got.Teams, tc.want) {
			t.Errorf("%q (%v): teams %v, want %v", tc.title, tc.leagues, got.Teams, tc.want)
		}
	}
	// In a summary the school name is a place unless the team is also named.
	got := reg.Attribute(TeamAttributionInput{Title: "Big Ten title game sells out", Summary: "The game is played in Indianapolis, Indiana.", NFLContext: true, Leagues: []string{"ncaa-fbs"}})
	if len(got.Teams) != 0 {
		t.Errorf("summary place attributed %v", got.Teams)
	}
}
