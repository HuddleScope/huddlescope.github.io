package config

import (
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
)

// NCAA FBS onboarding (issue #315, ML-10): the committed configuration holds
// every 2026 FBS program with season provenance, keeps other sports and FCS
// out of FBS, resolves shared nicknames per league and only polls FBS
// sources with documented permission (docs/ncaa-fbs-coverage.md).

// fbsConferenceSizes are the 2026 conferences as listed by the NCAA.com FBS
// standings on 2026-12-06 (138 programs).
var fbsConferenceSizes = map[string]int{
	"acc": 17, "american": 14, "big-12": 16, "big-ten": 18, "cusa": 10, "independent": 2,
	"mac": 13, "mountain-west": 10, "pac-12": 8, "sec": 16, "sun-belt": 14,
}

func TestFBS_RegistryHasEveryProgramWithSeasonProvenance(t *testing.T) {
	cfg := loadCommittedConfig(t)
	reg, err := cfg.TeamRegistry()
	if err != nil {
		t.Fatal(err)
	}
	if c, ok := cfg.Competitions.Get("ncaa-fbs"); !ok || !reflect.DeepEqual(c.Seasons, []string{"2026"}) || !cfg.Competitions.IsActive("ncaa-fbs") {
		t.Fatalf("ncaa-fbs registry entry = %+v, want an active league with season 2026", c)
	}
	sizes := map[string]int{}
	for _, team := range reg.All() {
		if team.League != "ncaa-fbs" {
			continue
		}
		if !strings.HasPrefix(team.Identity(), "ncaa:") {
			t.Errorf("%s: identity %q is not ncaa:<key>", team.Slug, team.Identity())
		}
		a, ok := team.AffiliationFor("2026")
		if !ok || a.League != "ncaa-fbs" {
			t.Errorf("%s: no 2026 FBS affiliation", team.Slug)
			continue
		}
		conf, _ := cfg.Competitions.TeamPlacement(team)
		if conf != a.Conference {
			t.Errorf("%s: placed in %q, affiliation says %q", team.Slug, conf, a.Conference)
		}
		sizes[conf]++
	}
	if !reflect.DeepEqual(sizes, fbsConferenceSizes) {
		t.Fatalf("FBS conference sizes = %v, want %v", sizes, fbsConferenceSizes)
	}
}

// 2026 realignment and independents are season affiliations, never identity.
func TestFBS_RealignmentAndIndependents(t *testing.T) {
	cfg := loadCommittedConfig(t)
	reg, err := cfg.TeamRegistry()
	if err != nil {
		t.Fatal(err)
	}
	for id, want := range map[string]string{
		"ncaa:texas-st":        "pac-12",
		"ncaa:boise-st":        "pac-12",
		"ncaa:north-dakota-st": "mountain-west",
		"ncaa:utep":            "mountain-west",
		"ncaa:northern-ill":    "mountain-west",
		"ncaa:sacramento-st":   "mac",
		"ncaa:louisiana-tech":  "sun-belt",
		"ncaa:delaware":        "cusa",
		"ncaa:missouri-st":     "cusa",
		"ncaa:notre-dame":      "independent",
		"ncaa:uconn":           "independent",
	} {
		team, ok := reg.GetByID(id)
		if !ok {
			t.Errorf("%s missing", id)
			continue
		}
		if conf, _ := cfg.Competitions.TeamPlacement(*team); conf != want {
			t.Errorf("%s: conference %q, want %q", id, conf, want)
		}
	}
}

// A nickname shared with the NFL or between colleges resolves per story; a
// school name attributes only in an FBS story; another sport's "Blazers"
// never attributes UAB.
func TestFBS_SharedNamesResolvePerStory(t *testing.T) {
	cfg := loadCommittedConfig(t)
	reg, err := cfg.TeamRegistry()
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		title   string
		leagues []string
		want    []string
	}{
		{"Eagles beat Cowboys in overtime", []string{"nfl"}, []string{"dallas-cowboys", "philadelphia-eagles"}},
		{"Eagles beat Cowboys in overtime", nil, []string{}},
		{"Boston College Eagles beat Syracuse", []string{"ncaa-fbs"}, []string{"boston-college-eagles", "syracuse-orange"}},
		{"Falcons name a new defensive coordinator", []string{"nfl"}, []string{"atlanta-falcons"}},
		{"Tigers hire a new defensive coordinator", []string{"ncaa-fbs"}, []string{}},
		{"LSU Tigers hire a new defensive coordinator", []string{"ncaa-fbs"}, []string{"lsu-tigers"}},
		{"Indiana defeats UCLA to win the Big Ten title", []string{"ncaa-fbs"}, []string{"indiana-hoosiers", "ucla-bruins"}},
		{"Bears sign Alabama product to the practice squad", []string{"nfl"}, []string{"chicago-bears"}},
		{"Washington Huskies hire an offensive coordinator", []string{"ncaa-fbs"}, []string{"washington-huskies"}},
		// "Washington" is not an FBS alias (an NFL city): an NFL story keeps
		// the NFL rule that a city alone only corroborates.
		{"Washington signs a veteran cornerback", []string{"nfl"}, []string{}},
		{"Portland Trail Blazers waive a guard", []string{"ncaa-fbs"}, []string{}},
	} {
		got := reg.Attribute(domain.TeamAttributionInput{Title: tc.title, NFLContext: true, Leagues: tc.leagues})
		if got.Teams == nil {
			got.Teams = []string{}
		}
		if !reflect.DeepEqual(got.Teams, tc.want) {
			t.Errorf("%q (%v): teams %v, want %v", tc.title, tc.leagues, got.Teams, tc.want)
		}
	}
}

// No basketball, baseball or FCS story reaches FBS, an ambiguous college
// story is never given a division, and an FBS program is never NFL evidence.
func TestFBS_SportAndDivisionSeparation(t *testing.T) {
	cfg := loadCommittedConfig(t)
	comp, err := cfg.CompetitionClassifier()
	if err != nil || comp == nil {
		t.Fatalf("competition classifier: %v", err)
	}
	rel, err := cfg.RelevanceClassifier()
	if err != nil || rel == nil {
		t.Fatalf("relevance classifier: %v", err)
	}
	classify := func(title, summary string, tags ...string) domain.CompetitionResult {
		return comp.Classify(domain.CompetitionInput{
			RelevanceInput: domain.RelevanceInput{Title: title, Summary: summary, Tags: tags},
			Hints:          []string{"ncaa"}, Policy: domain.AdmissionStrict,
		})
	}
	for _, tc := range []struct{ title, summary string }{
		{"Kentucky basketball lands five-star point guard", ""},
		{"Kentucky beats Tennessee in SEC showdown", "The Wildcats' hoops team won its conference opener."},
		{"Bill Self to miss Missouri game after undergoing heart procedure", "The Kansas basketball coach will not travel."},
		{"LSU sweeps Ole Miss behind dominant pitcher outing", ""},
		{"Ohio State wins College World Series opener", ""},
		{"Montana State wins the FCS national championship", ""},
		{"College football coaching carousel heats up", ""},
		{"Joe Moorhead steps down as Akron's head coach", ""},
	} {
		if res := classify(tc.title, tc.summary); res.Outcome == domain.CompetitionAccepted && reflect.DeepEqual(res.Leagues, []string{"ncaa-fbs"}) {
			t.Errorf("%q accepted as FBS (%v)", tc.title, res.Reasons)
		}
	}
	for _, title := range []string{
		"Nebraska football lands four-star quarterback commitment",
		"Indiana Downs UCLA, 31-21, to Claim Big Ten Football Championship",
		"Texas State opens Pac-12 football era with a win over Utah State",
		"UNLV Football Accepts Invite To Sheraton Hawai'i Bowl",
	} {
		if res := classify(title, ""); res.Outcome != domain.CompetitionAccepted || !reflect.DeepEqual(res.Leagues, []string{"ncaa-fbs"}) {
			t.Errorf("%q: %s %v (%v), want accepted [ncaa-fbs]", title, res.Outcome, res.Leagues, res.Reasons)
		}
	}
	if got := rel.Classify(domain.RelevanceInput{Title: "Alabama Crimson Tide name a new offensive coordinator"}); got.Decision == domain.RelevanceAcceptNFL {
		t.Fatalf("NFL gate accepted an FBS program story: %v", got.Reasons)
	}
}

// Enabled FBS sources carry a recorded permission note, strict admission
// and a poll interval. The 2026-12-15 bulk wave (docs/feed-recovery.md)
// enabled feeds whose publishers object on terms: the objection stays
// recorded in each source's license note and is reversible, but it no
// longer forces `enabled: false` on its own. Official athletics-site team
// feeds (issue #538, FEEDS-15) are the documented exception to strict:
// they may use the `team_dedicated` admission, but only with a `team:`
// and the `team-official` category, still scoped to one team. At least
// five independent publishers cover FBS (docs/ncaa-fbs-coverage.md).
func TestFBS_SourceRegistration(t *testing.T) {
	cfg := loadCommittedConfig(t)
	publishers := map[string]bool{}
	for _, s := range cfg.Sources {
		if !strings.Contains(","+strings.Join(s.Leagues, ",")+",", ",ncaa,") && !strings.Contains(strings.Join(s.Leagues, ","), "ncaa-fbs") {
			continue
		}
		if s.AcceptableUse == "restricted" && s.Enabled {
			t.Errorf("%s: restricted publisher is enabled", s.ID)
		}
		if !s.Enabled {
			continue
		}
		if s.AcceptableUse != "allowed" || s.License == "" {
			t.Errorf("%s: enabled with acceptable_use %q, license %q", s.ID, s.AcceptableUse, s.License)
		}
		officialTeamFeed := s.Admission == domain.AdmissionTeamDedicated && s.Category == "team-official" && strings.TrimSpace(s.Team) != ""
		if s.Admission != domain.AdmissionStrict && !officialTeamFeed {
			t.Errorf("%s: admission %q, want strict (team-official team feeds may use team_dedicated)", s.ID, s.Admission)
		}
		if !cfg.SourceActive(s) {
			t.Errorf("%s: enabled but not polled", s.ID)
		}
		publishers[s.Publication] = true
	}
	if len(publishers) < 5 {
		t.Fatalf("FBS is covered by %d publishers %v, want at least 5", len(publishers), publishers)
	}
}

// FBS is in season from August to January; its off-season is not an outage.
func TestFBS_SeasonWindow(t *testing.T) {
	reg := loadCommittedConfig(t).Competitions
	for month, want := range map[time.Month]bool{time.January: true, time.March: false, time.June: false, time.August: true, time.December: true} {
		if got := reg.InSeason("ncaa-fbs", time.Date(2027, month, 15, 12, 0, 0, 0, time.UTC)); got != want {
			t.Errorf("ncaa-fbs in season in %s = %v, want %v", month, got, want)
		}
	}
}
