package domain

import (
	"strings"
	"testing"
	"time"
)

// Issue #313 (ML-08): the competitions index the static site builds its
// league sections from.

// siteRegistry mirrors conf/leagues.yaml with every league enabled: NFL
// (with conferences), CFL (in season May-November), and NCAA grouping FBS and
// FCS (in season August-January).
func siteRegistry(t *testing.T, disabled ...string) *CompetitionRegistry {
	t.Helper()
	off := map[string]bool{}
	for _, id := range disabled {
		off[id] = true
	}
	college := []int{8, 9, 10, 11, 12, 1}
	r, err := NewCompetitionRegistry([]string{"nfl"},
		Competition{ID: "nfl", Name: "National Football League", ShortName: "NFL", Kind: CompetitionLeague, Enabled: !off["nfl"], Seasons: []string{"2026"},
			Conferences: []Conference{
				{ID: "afc", Name: "American Football Conference", ShortName: "AFC", Divisions: []Division{{ID: "afc-west", Name: "AFC West"}}},
				{ID: "nfc", Name: "National Football Conference", Divisions: []Division{{ID: "nfc-north", Name: "NFC North"}}},
			}},
		Competition{ID: "cfl", Name: "Canadian Football League", ShortName: "CFL", Kind: CompetitionLeague, Enabled: !off["cfl"], SeasonMonths: []int{5, 6, 7, 8, 9, 10, 11}},
		Competition{ID: "ncaa", Name: "NCAA Division I Football", ShortName: "NCAA", Kind: CompetitionGrouping, Enabled: !off["ncaa"]},
		Competition{ID: "ncaa-fbs", Name: "NCAA Division I FBS", ShortName: "FBS", Kind: CompetitionLeague, Parent: "ncaa", Enabled: !off["ncaa-fbs"], SeasonMonths: college,
			Conferences: []Conference{{ID: "sec", Name: "Southeastern Conference"}}},
		Competition{ID: "ncaa-fcs", Name: "NCAA Division I FCS", ShortName: "FCS", Kind: CompetitionLeague, Parent: "ncaa", Enabled: !off["ncaa-fcs"], SeasonMonths: college},
	)
	if err != nil {
		t.Fatalf("registry: %v", err)
	}
	return r
}

func TestCompetitionSectionPath(t *testing.T) {
	r := siteRegistry(t)
	for id, want := range map[string]string{
		"nfl": "/nfl/", "cfl": "/cfl/", "ncaa": "/ncaa/", "ncaa-fbs": "/ncaa/fbs/", "ncaa-fcs": "/ncaa/fcs/", "xfl": "",
	} {
		if got := CompetitionSectionPath(r, id); got != want {
			t.Errorf("CompetitionSectionPath(%q) = %q, want %q", id, got, want)
		}
	}
}

func TestTeamPlacement(t *testing.T) {
	r := siteRegistry(t)
	cases := []struct {
		name           string
		team           Team
		wantConf, want string
	}{
		{"division label", Team{Slug: "chiefs", League: "nfl", Division: "afc west"}, "afc", "afc-west"},
		{"division name, any case", Team{Slug: "lions", League: "nfl", Division: "NFC North"}, "nfc", "nfc-north"},
		{"conference only", Team{Slug: "alabama", League: "ncaa-fbs", Division: "sec"}, "sec", ""},
		{"season affiliation wins", Team{Slug: "chiefs", League: "nfl", Division: "afc west",
			Affiliations: []TeamAffiliation{{Season: "2026", League: "nfl", Conference: "nfc", Division: "nfc-north"}}}, "nfc", "nfc-north"},
		{"unknown division", Team{Slug: "x", League: "nfl", Division: "pacific"}, "", ""},
		{"league without conferences", Team{Slug: "bc-lions", League: "cfl", Division: "west"}, "", ""},
		{"no league", Team{Slug: "legacy", Division: "afc west"}, "", ""},
	}
	for _, tc := range cases {
		conf, div := r.TeamPlacement(tc.team)
		if conf != tc.wantConf || div != tc.want {
			t.Errorf("%s: TeamPlacement = (%q, %q), want (%q, %q)", tc.name, conf, div, tc.wantConf, tc.want)
		}
	}
}

func TestPlaceTeams(t *testing.T) {
	r := siteRegistry(t)
	teams := NewTeamRegistry(Team{Slug: "chiefs", Name: "Kansas City Chiefs", ShortName: "Chiefs", Abbreviation: "KC", Division: "afc west", League: "nfl"})
	snap := []SnapshotTeam{{Slug: "chiefs", League: "nfl"}, {Slug: "unknown"}}
	PlaceTeams(r, snap, teams)
	if snap[0].Conference != "afc" || snap[0].DivisionID != "afc-west" {
		t.Errorf("chiefs placed in %q/%q, want afc/afc-west", snap[0].Conference, snap[0].DivisionID)
	}
	if snap[1].Conference != "" {
		t.Errorf("an unknown team must not be placed: %+v", snap[1])
	}
	PlaceTeams(nil, snap, teams) // no registry: no-op, no panic
}

// competitionSnapshot is a snapshot with an NFL story, a cross-league
// NFL/CFL story and an FBS story, and its league sections.
func competitionSnapshot(t *testing.T, r *CompetitionRegistry) Snapshot {
	t.Helper()
	nfl := leagueStory("nfl-1", 80, time.Hour, "nfl")
	nfl.People = []EntityRef{{Slug: "patrick-mahomes", Name: "Patrick Mahomes"}}
	nfl.Tags = []EntityRef{{Slug: "contracts", Name: "Contracts"}}
	cross := leagueStory("cross-1", 70, 2*time.Hour, "cfl", "nfl")
	cross.Tags = []EntityRef{{Slug: "contracts", Name: "Contracts"}, {Slug: "signings", Name: "Signings"}}
	fbs := leagueStory("fbs-1", 60, 3*time.Hour, "ncaa-fbs")
	stories := []SnapshotStory{cross, fbs, nfl}
	var articles []Story
	for _, st := range stories {
		published, _ := time.Parse(time.RFC3339, st.LastPublishedAt)
		m := CompetitionMembership{Primary: st.Leagues[0], Related: st.Leagues[1:]}
		articles = append(articles, Story{ID: st.ID, Title: st.Title, Source: "outlet-" + st.ID, URL: st.Publishers[0].URL, PublishedAt: published, Competitions: &m})
	}
	sc := leagueScorer()
	sections, err := sc.LeagueSections(stories, articles, 10, NewStaticSourceResolver(map[string]string{}))
	if err != nil {
		t.Fatalf("LeagueSections: %v", err)
	}
	s := Snapshot{
		Version: SnapshotVersion, GeneratedAt: leagueNow.Format(time.RFC3339),
		Stories: stories, Latest: []SnapshotArticle{},
		Teams: []SnapshotTeam{
			{Slug: "chiefs", Name: "Kansas City Chiefs", ShortName: "Chiefs", Abbreviation: "KC", League: "nfl", Conference: "afc", DivisionID: "afc-west"},
			{Slug: "bc-lions", Name: "BC Lions", ShortName: "Lions", Abbreviation: "BC", League: "cfl"},
			{Slug: "montana", Name: "Montana Grizzlies", ShortName: "Montana", Abbreviation: "MONT", League: "ncaa-fcs"},
		},
	}
	s.Leagues = sc.GroupingSections(r, s.Stories, sections, 10)
	s.Competitions = BuildCompetitions(r, s, leagueNow)
	return s
}

func TestBuildCompetitions_SectionsStatesAndCounts(t *testing.T) {
	r := siteRegistry(t)
	s := competitionSnapshot(t, r) // 12 September: NFL, CFL and college in season
	if err := s.Validate(); err != nil {
		t.Fatalf("snapshot invalid: %v", err)
	}
	got := map[string]SnapshotCompetition{}
	for _, c := range s.Competitions {
		got[c.ID] = c
	}
	if len(s.Competitions) != 5 || s.Competitions[0].ID != "nfl" || s.Competitions[4].ID != "ncaa-fcs" {
		t.Fatalf("competitions must list the registry in order: %+v", s.Competitions)
	}
	want := map[string]struct {
		state   string
		stories int
		teams   int
		path    string
	}{
		"nfl":      {CompetitionStateActive, 2, 1, "/nfl/"},
		"cfl":      {CompetitionStateActive, 1, 1, "/cfl/"},
		"ncaa":     {CompetitionStateActive, 1, 1, "/ncaa/"},
		"ncaa-fbs": {CompetitionStateActive, 1, 0, "/ncaa/fbs/"},
		"ncaa-fcs": {CompetitionStateQuiet, 0, 1, "/ncaa/fcs/"},
	}
	for id, w := range want {
		c := got[id]
		if c.State != w.state || c.Stories != w.stories || c.Teams != w.teams || c.Path != w.path || !c.Section {
			t.Errorf("%s = %+v, want state %s, %d stories, %d teams, path %s, with section", id, c, w.state, w.stories, w.teams, w.path)
		}
	}
	if ncaa := got["ncaa"]; ncaa.Kind != "grouping" || strings.Join(ncaa.Leagues, ",") != "ncaa-fbs,ncaa-fcs" || ncaa.Parent != "" {
		t.Errorf("ncaa = %+v, want a grouping covering FBS and FCS", ncaa)
	}
	if fbs := got["ncaa-fbs"]; fbs.Parent != "ncaa" || len(fbs.Conferences) != 1 || fbs.Conferences[0].ID != "sec" {
		t.Errorf("fbs = %+v, want parent ncaa and the SEC", fbs)
	}
	nfl := got["nfl"]
	if len(nfl.Tags) != 2 || nfl.Tags[0].Slug != "contracts" {
		t.Errorf("nfl topics = %+v, want contracts (2 stories) first", nfl.Tags)
	}
	if len(nfl.People) != 1 || nfl.People[0].Slug != "patrick-mahomes" {
		t.Errorf("nfl people = %+v", nfl.People)
	}
	if nfl.LastPublishedAt == "" || nfl.LastPublishedAt != leagueNow.Add(-time.Hour).Format(time.RFC3339) {
		t.Errorf("nfl last published = %q, want its newest article", nfl.LastPublishedAt)
	}
	if len(nfl.Conferences) != 2 || nfl.Conferences[0].Divisions[0].ID != "afc-west" {
		t.Errorf("nfl conferences = %+v", nfl.Conferences)
	}
	if nfl.Conferences[0].ShortName != "AFC" || nfl.Conferences[1].ShortName != "" {
		t.Errorf("conference short names = %q, %q; want AFC and none", nfl.Conferences[0].ShortName, nfl.Conferences[1].ShortName)
	}
}

func TestBuildCompetitions_OffSeasonDisabledAndLegacy(t *testing.T) {
	// March: CFL and college are off-season. CFL keeps a story, so it is
	// active; FCS has none, so it is off-season.
	r := siteRegistry(t, "ncaa-fbs")
	s := competitionSnapshot(t, r)
	march := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
	got := map[string]SnapshotCompetition{}
	for _, c := range BuildCompetitions(r, s, march) {
		got[c.ID] = c
	}
	if got["cfl"].State != CompetitionStateActive || got["cfl"].InSeason {
		t.Errorf("cfl = %+v, want active out of season", got["cfl"])
	}
	if got["ncaa-fcs"].State != CompetitionStateOffSeason || !got["ncaa-fcs"].Section {
		t.Errorf("fcs = %+v, want off-season with a section", got["ncaa-fcs"])
	}
	// FBS is switched off but still has a story: its section stays so no
	// link breaks, and it says coverage is paused.
	if fbs := got["ncaa-fbs"]; fbs.State != CompetitionStateDisabled || fbs.Active || !fbs.Section {
		t.Errorf("fbs = %+v, want disabled with a section (it has a story)", fbs)
	}
	// A switched-off league without stories gets no section.
	r2 := siteRegistry(t, "cfl")
	s2 := competitionSnapshot(t, r2)
	s2.Stories = s2.Stories[1:] // drop the cross-league story
	s2.Leagues = nil
	for _, c := range BuildCompetitions(r2, s2, leagueNow) {
		if c.ID == "cfl" && (c.Section || c.State != CompetitionStateDisabled) {
			t.Errorf("cfl = %+v, want disabled without a section", c)
		}
	}
	if BuildCompetitions(nil, s, leagueNow) != nil {
		t.Error("without a registry the snapshot must have no competitions index")
	}
}

func TestGroupingSections(t *testing.T) {
	r := siteRegistry(t)
	stories := []SnapshotStory{
		leagueStory("fbs-1", 60, time.Hour, "ncaa-fbs"),
		leagueStory("fcs-1", 70, 2*time.Hour, "ncaa-fcs"),
		leagueStory("both", 50, 3*time.Hour, "ncaa-fbs", "ncaa-fcs"),
		leagueStory("nfl-1", 90, time.Hour, "nfl"),
	}
	shared := SnapshotArticle{SourceID: "a", URL: "https://a.example/both", PublishedAt: leagueNow.Add(-3 * time.Hour).Format(time.RFC3339)}
	leagues := []SnapshotLeague{
		{ID: "ncaa-fbs", Stories: []string{"fbs-1", "both"}, Latest: []SnapshotArticle{{SourceID: "b", URL: "https://b.example/fbs", PublishedAt: leagueNow.Add(-time.Hour).Format(time.RFC3339)}, shared}},
		{ID: "ncaa-fcs", Stories: []string{"fcs-1", "both"}, Latest: []SnapshotArticle{{SourceID: "c", URL: "https://c.example/fcs", PublishedAt: leagueNow.Add(-2 * time.Hour).Format(time.RFC3339)}, shared}},
		{ID: "nfl", Stories: []string{"nfl-1"}, Latest: []SnapshotArticle{}},
	}
	out := leagueScorer().GroupingSections(r, stories, leagues, 2)
	ids := make([]string, len(out))
	for i, l := range out {
		ids[i] = l.ID
	}
	if strings.Join(ids, ",") != "ncaa,ncaa-fbs,ncaa-fcs,nfl" {
		t.Fatalf("sections = %v, want the grouping added and all ordered by ID", ids)
	}
	ncaa := out[0]
	if strings.Join(ncaa.Stories, ",") != "fcs-1,fbs-1,both" {
		t.Errorf("ncaa stories = %v, want every college story once, best first", ncaa.Stories)
	}
	if len(ncaa.Latest) != 2 || ncaa.Latest[0].URL != "https://b.example/fbs" || ncaa.Latest[1].URL != "https://c.example/fcs" {
		t.Errorf("ncaa latest = %+v, want the merged newest two, without duplicates", ncaa.Latest)
	}
	// No college news: no grouping section; no registry: unchanged.
	if out := leagueScorer().GroupingSections(r, stories[3:], leagues[2:], 10); len(out) != 1 {
		t.Errorf("a grouping without news must get no section: %+v", out)
	}
	if out := leagueScorer().GroupingSections(nil, stories, leagues, 10); len(out) != 3 {
		t.Errorf("without a registry the sections are unchanged: %+v", out)
	}
}

func TestValidateCompetitions(t *testing.T) {
	r := siteRegistry(t)
	base := competitionSnapshot(t, r)
	mutate := func(f func(*Snapshot)) error {
		s := base
		s.Competitions = append([]SnapshotCompetition(nil), base.Competitions...)
		s.Leagues = append([]SnapshotLeague(nil), base.Leagues...)
		f(&s)
		return s.Validate()
	}
	cases := map[string]func(*Snapshot){
		"invalid id":          func(s *Snapshot) { s.Competitions[0].ID = "NFL" },
		"duplicate id":        func(s *Snapshot) { s.Competitions[1].ID = "nfl" },
		"empty name":          func(s *Snapshot) { s.Competitions[0].Name = " " },
		"unknown kind":        func(s *Snapshot) { s.Competitions[0].Kind = "cup" },
		"malformed path":      func(s *Snapshot) { s.Competitions[0].Path = "nfl" },
		"site route":          func(s *Snapshot) { s.Competitions[0].Path = "/stories/" },
		"section sub-route":   func(s *Snapshot) { s.Competitions[3].Path = "/ncaa/teams/" },
		"duplicate path":      func(s *Snapshot) { s.Competitions[1].Path = "/nfl/" },
		"unknown state":       func(s *Snapshot) { s.Competitions[0].State = "paused" },
		"state disagrees":     func(s *Snapshot) { s.Competitions[0].State = CompetitionStateQuiet },
		"stories, no section": func(s *Snapshot) { s.Competitions[0].Section = false },
		"no leagues":          func(s *Snapshot) { s.Competitions[0].Leagues = nil },
		"unknown parent":      func(s *Snapshot) { s.Competitions[3].Parent = "naia" },
		"negative count":      func(s *Snapshot) { s.Competitions[4].Teams = -1 },
		"orphan section":      func(s *Snapshot) { s.Competitions = s.Competitions[1:] },
	}
	for name, f := range cases {
		if err := mutate(f); err == nil {
			t.Errorf("%s: Validate accepted an invalid competitions index", name)
		}
	}
	if err := mutate(func(*Snapshot) {}); err != nil {
		t.Errorf("valid snapshot rejected: %v", err)
	}
}

func TestSnapshotLeagueStoryCountsAndContentEqual(t *testing.T) {
	r := siteRegistry(t)
	s := competitionSnapshot(t, r)
	counts := s.LeagueStoryCounts()
	if counts["nfl"] != 2 || counts["cfl"] != 1 || counts["ncaa"] != 1 || counts["ncaa-fbs"] != 1 {
		t.Errorf("LeagueStoryCounts = %v", counts)
	}
	if (Snapshot{}).LeagueStoryCounts() != nil {
		t.Error("a snapshot without sections has no counts")
	}
	if c, ok := s.Competition("ncaa-fcs"); !ok || c.State != CompetitionStateQuiet {
		t.Errorf("Competition(ncaa-fcs) = %+v, %v", c, ok)
	}
	if _, ok := s.Competition("xfl"); ok {
		t.Error("an unknown competition must not be found")
	}
	other := s
	other.Competitions = append([]SnapshotCompetition(nil), s.Competitions...)
	if !s.ContentEqual(other) {
		t.Fatal("identical snapshots must be content-equal")
	}
	other.Competitions[4].State = CompetitionStateOffSeason
	if s.ContentEqual(other) {
		t.Error("a competition state change must be a content change")
	}
	other.Competitions = append([]SnapshotCompetition(nil), s.Competitions...)
	other.Teams = append([]SnapshotTeam(nil), s.Teams...)
	other.Teams[0].Conference = "nfc"
	if s.ContentEqual(other) {
		t.Error("a team placement change must be a content change")
	}
}

// Issue #394 (ML-16): a parent's count and state follow its enabled
// children. FBS is in season August-January, FCS (here) September-December,
// so the season of the parent depends on which child is enabled.
func TestBuildCompetitions_ParentAggregatesEnabledChildren(t *testing.T) {
	registry := func(t *testing.T, fbsOn, fcsOn bool) *CompetitionRegistry {
		t.Helper()
		r, err := NewCompetitionRegistry([]string{"nfl"},
			Competition{ID: "nfl", Name: "National Football League", ShortName: "NFL", Kind: CompetitionLeague, Enabled: true},
			Competition{ID: "ncaa", Name: "NCAA Division I Football", ShortName: "NCAA", Kind: CompetitionGrouping, Enabled: true},
			Competition{ID: "ncaa-fbs", Name: "NCAA Division I FBS", ShortName: "FBS", Kind: CompetitionLeague, Parent: "ncaa", Enabled: fbsOn, SeasonMonths: []int{8, 9, 10, 11, 12, 1}},
			Competition{ID: "ncaa-fcs", Name: "NCAA Division I FCS", ShortName: "FCS", Kind: CompetitionLeague, Parent: "ncaa", Enabled: fcsOn, SeasonMonths: []int{9, 10, 11, 12}},
		)
		if err != nil {
			t.Fatalf("registry: %v", err)
		}
		return r
	}
	// both: a story listed in FBS and in FCS; fbs/fcs: one story each.
	snapshot := func(sections map[string][]string) Snapshot {
		s := Snapshot{
			Stories: []SnapshotStory{
				{ID: "both", Leagues: []string{"ncaa-fbs", "ncaa-fcs"}},
				{ID: "fbs", Leagues: []string{"ncaa-fbs"}},
				{ID: "fcs", Leagues: []string{"ncaa-fcs"}},
			},
		}
		for _, id := range []string{"ncaa", "ncaa-fbs", "ncaa-fcs"} {
			if ids := sections[id]; len(ids) > 0 {
				s.Leagues = append(s.Leagues, SnapshotLeague{ID: id, Stories: ids, Latest: []SnapshotArticle{}})
			}
		}
		return s
	}
	full := map[string][]string{
		"ncaa":     {"both", "fbs", "fcs"},
		"ncaa-fbs": {"both", "fbs"},
		"ncaa-fcs": {"both", "fcs"},
	}
	september := time.Date(2026, 9, 12, 0, 0, 0, 0, time.UTC)
	january := time.Date(2026, 1, 15, 0, 0, 0, 0, time.UTC) // FBS in season, FCS not
	march := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)    // both off-season
	cases := map[string]struct {
		fbsOn, fcsOn bool
		sections     map[string][]string
		now          time.Time
		state        string
		stories      int
		inSeason     bool
		section      bool
	}{
		"duplicate cross-division story counts once":    {true, true, full, september, CompetitionStateActive, 3, true, true},
		"disabled child's stories are not counted":      {true, false, full, september, CompetitionStateActive, 2, true, true},
		"only a disabled child has stories":             {false, true, map[string][]string{"ncaa": {"fbs"}, "ncaa-fbs": {"fbs"}}, september, CompetitionStateQuiet, 0, true, true},
		"disabled child does not keep parent in season": {false, true, nil, january, CompetitionStateOffSeason, 0, false, true},
		"enabled child in season keeps parent quiet":    {true, true, nil, january, CompetitionStateQuiet, 0, true, true},
		"both off-season":                               {true, true, nil, march, CompetitionStateOffSeason, 0, false, true},
		"both quiet":                                    {true, true, nil, september, CompetitionStateQuiet, 0, true, true},
		"every child disabled":                          {false, false, full, september, CompetitionStateDisabled, 3, true, true},
		"every child disabled without stories":          {false, false, nil, september, CompetitionStateDisabled, 0, true, false},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			r := registry(t, tc.fbsOn, tc.fcsOn)
			var ncaa SnapshotCompetition
			for _, c := range BuildCompetitions(r, snapshot(tc.sections), tc.now) {
				if c.ID == "ncaa" {
					ncaa = c
				}
			}
			if ncaa.State != tc.state || ncaa.Stories != tc.stories || ncaa.InSeason != tc.inSeason || ncaa.Section != tc.section {
				t.Errorf("ncaa = state %s, %d stories, inSeason %v, section %v; want %s, %d, %v, %v",
					ncaa.State, ncaa.Stories, ncaa.InSeason, ncaa.Section, tc.state, tc.stories, tc.inSeason, tc.section)
			}
		})
	}
}
