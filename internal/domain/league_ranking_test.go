package domain

import (
	"fmt"
	"math"
	"math/rand"
	"reflect"
	"strings"
	"testing"
	"time"
)

// Issue #311 (ML-06): the global homepage keeps a high-volume league from
// crowding out a quieter one, without quotas or invented stories, and every
// league gets its own deterministic ranking and latest-news list.

var leagueNow = time.Date(2026, 9, 12, 18, 0, 0, 0, time.UTC)

func leagueStory(id string, score float64, age time.Duration, leagues ...string) SnapshotStory {
	at := leagueNow.Add(-age).Format(time.RFC3339)
	return SnapshotStory{
		ID:               id,
		Title:            "Story " + id,
		Summary:          "Summary " + id,
		FirstPublishedAt: at,
		LastPublishedAt:  at,
		Score:            score,
		// Each story has its own outlet and no team, so only the league
		// term can adjust it.
		Publishers: []PublisherRef{{ID: "outlet-" + id, Name: id, URL: "https://" + id + ".example/"}},
		Leagues:    leagues,
	}
}

func leagueScorer() *Scorer {
	return NewScorer().WithTime(leagueNow)
}

// nflFlood returns n fresh NFL stories with descending scores.
func nflFlood(n int) []SnapshotStory {
	out := make([]SnapshotStory, n)
	for i := range out {
		out[i] = leagueStory(fmt.Sprintf("nfl-%02d", i), 80-float64(i), time.Hour, "nfl")
	}
	return out
}

func rankOf(order []string, id string) int {
	for i, v := range order {
		if v == id {
			return i
		}
	}
	return -1
}

func TestDiversify_VolumeImbalanceKeepsQuietLeagueVisible(t *testing.T) {
	stories := append(nflFlood(30), leagueStory("cfl-top", 55, 2*time.Hour, "cfl"))

	off := leagueScorer()
	off.Policy.LeagueRepeatPenalty = 0
	before := homepageOrder(off.Diversify(stories))
	after := homepageOrder(leagueScorer().Diversify(stories))

	if r := rankOf(before, "cfl-top"); r < 20 {
		t.Fatalf("fixture: without league diversity the CFL story should be buried, got rank %d", r)
	}
	if r := rankOf(after, "cfl-top"); r > 5 {
		t.Fatalf("CFL story rank = %d, want it in the first 6 despite 30 NFL stories (order %v)", r, after[:8])
	}
	// The NFL stories keep their relative order: the league term is the
	// same for all of them at every step.
	var nfl []string
	for _, id := range after {
		if strings.HasPrefix(id, "nfl-") {
			nfl = append(nfl, id)
		}
	}
	for i := 1; i < len(nfl); i++ {
		if nfl[i-1] > nfl[i] {
			t.Fatalf("NFL order changed: %v", nfl)
		}
	}
}

func TestDiversify_LeagueAdjustmentIsCappedAndExplained(t *testing.T) {
	stories := append(nflFlood(12), leagueStory("cfl-top", 30, time.Hour, "cfl"))
	s := leagueScorer()
	out := s.Diversify(stories)
	floor := math.Pow(1-s.Policy.LeagueRepeatPenalty, float64(s.Policy.LeagueRepeatCap))
	found := false
	for _, st := range out {
		if st.ScoreBase == 0 {
			continue
		}
		if ratio := st.Score / st.ScoreBase; ratio < floor-1e-9 {
			t.Fatalf("%s adjusted by %.4f, below the cap floor %.4f", st.ID, ratio, floor)
		}
		for _, r := range st.RankingReasons {
			if strings.HasPrefix(r, RankingReasonLeagueRepeat+":nfl:") {
				found = true
			}
		}
		if err := st.Validate(); err != nil {
			t.Fatalf("adjusted story invalid: %v", err)
		}
	}
	if !found {
		t.Fatal("no league_repeat reason was exported")
	}
}

// Off-season or quiet league: when only one league has fresh stories the
// homepage ranks exactly as without league diversity; stale stories of the
// inactive league are not promoted and nothing is padded.
func TestDiversify_OffSeasonLeagueChangesNothing(t *testing.T) {
	stories := append(nflFlood(20),
		leagueStory("cfl-old-1", 40, 10*24*time.Hour, "cfl"),
		leagueStory("cfl-old-2", 35, 20*24*time.Hour, "cfl"),
	)
	off := leagueScorer()
	off.Policy.LeagueRepeatPenalty = 0
	want := off.Diversify(stories)
	got := leagueScorer().Diversify(stories)
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("an off-season league changed the homepage:\n got %v\nwant %v", homepageOrder(got), homepageOrder(want))
	}
}

func TestDiversify_SingleLeagueAndLegacyUnchanged(t *testing.T) {
	for name, stories := range map[string][]SnapshotStory{
		"single league": nflFlood(15),
		"legacy (no leagues)": func() []SnapshotStory {
			s := nflFlood(15)
			for i := range s {
				s[i].Leagues = nil
			}
			return s
		}(),
	} {
		out := leagueScorer().Diversify(stories)
		if !reflect.DeepEqual(out, stories) {
			t.Errorf("%s: scores changed", name)
		}
	}
}

func TestDiversify_LeagueTermIsDeterministic(t *testing.T) {
	stories := append(nflFlood(25),
		leagueStory("cfl-a", 50, time.Hour, "cfl"),
		leagueStory("cfl-b", 50, time.Hour, "cfl"),
		leagueStory("fbs-a", 60, 3*time.Hour, "ncaa-fbs"),
		leagueStory("both", 45, time.Hour, "nfl", "cfl"),
	)
	want := leagueScorer().Diversify(stories)
	rng := rand.New(rand.NewSource(311))
	for i := 0; i < 20; i++ {
		shuffled := append([]SnapshotStory(nil), stories...)
		rng.Shuffle(len(shuffled), func(a, b int) { shuffled[a], shuffled[b] = shuffled[b], shuffled[a] })
		got := leagueScorer().Diversify(shuffled)
		if !reflect.DeepEqual(homepageOrder(got), homepageOrder(want)) {
			t.Fatalf("order depends on input order")
		}
	}
}

func TestScorePolicy_ValidateLeagueDiversity(t *testing.T) {
	for name, mut := range map[string]func(*ScorePolicy){
		"penalty >= 1":     func(p *ScorePolicy) { p.LeagueRepeatPenalty = 1 },
		"negative penalty": func(p *ScorePolicy) { p.LeagueRepeatPenalty = -0.1 },
		"negative cap":     func(p *ScorePolicy) { p.LeagueRepeatCap = -1 },
		"zero cap":         func(p *ScorePolicy) { p.LeagueRepeatCap = 0 },
		"zero window":      func(p *ScorePolicy) { p.LeagueFreshWindow = 0 },
	} {
		p := DefaultScorePolicy()
		mut(&p)
		if err := p.Validate(); err == nil {
			t.Errorf("%s: expected an error", name)
		}
	}
	p := DefaultScorePolicy()
	p.LeagueRepeatPenalty, p.LeagueRepeatCap, p.LeagueFreshWindow = 0, 0, 0
	if err := p.Validate(); err != nil {
		t.Errorf("disabled league diversity: %v", err)
	}
}

func TestRankLeague_CrossLeagueStoryInBothSections(t *testing.T) {
	stories := []SnapshotStory{
		leagueStory("nfl-a", 70, time.Hour, "nfl"),
		leagueStory("move", 60, time.Hour, "cfl", "nfl"),
		leagueStory("cfl-a", 50, time.Hour, "cfl"),
		leagueStory("fbs-a", 90, time.Hour, "ncaa-fbs"),
	}
	s := leagueScorer()
	ids := func(ss []SnapshotStory) []string {
		var out []string
		for _, st := range ss {
			out = append(out, st.ID)
		}
		return out
	}
	if got := ids(s.RankLeague(stories, "nfl")); !reflect.DeepEqual(got, []string{"nfl-a", "move"}) {
		t.Fatalf("nfl section = %v", got)
	}
	if got := ids(s.RankLeague(stories, "cfl")); !reflect.DeepEqual(got, []string{"move", "cfl-a"}) {
		t.Fatalf("cfl section = %v", got)
	}
	if got := s.RankLeague(stories, "ncaa-fcs"); len(got) != 0 {
		t.Fatalf("a league without stories must have an empty ranking, got %v", ids(got))
	}
}

// A league section ranks on the stories' own scores: the homepage's league
// adjustment never reorders a league's own section.
func TestRankLeague_UsesBaseScores(t *testing.T) {
	a := leagueStory("a", 40, time.Hour, "nfl")
	a.ScoreBase, a.RankingReasons = 80, []string{"league_repeat:nfl:3"}
	b := leagueStory("b", 60, time.Hour, "nfl")
	got := leagueScorer().RankLeague([]SnapshotStory{a, b}, "nfl")
	if got[0].ID != "a" || got[0].Score != 80 || got[0].RankingReasons != nil {
		t.Fatalf("section = %+v, want a first on its base score", got)
	}
}

func TestLeagueSections(t *testing.T) {
	stories := []SnapshotStory{
		leagueStory("nfl-a", 70, time.Hour, "nfl"),
		leagueStory("move", 60, time.Hour, "nfl", "cfl"),
	}
	art := func(id, url string, age time.Duration, m *CompetitionMembership) Story {
		return Story{ID: id, Source: "wire", Title: id, URL: url, PublishedAt: leagueNow.Add(-age), Competitions: m}
	}
	articles := []Story{
		art("1", "https://wire.example/1", time.Hour, &CompetitionMembership{Primary: "nfl"}),
		art("2", "https://wire.example/2", 2*time.Hour, &CompetitionMembership{Primary: "nfl", Related: []string{"cfl"}}),
		art("3", "https://wire.example/3", 3*time.Hour, nil),
	}
	got, err := leagueScorer().LeagueSections(stories, articles, 10, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].ID != "cfl" || got[1].ID != "nfl" {
		t.Fatalf("sections = %+v, want cfl and nfl in ID order", got)
	}
	if !reflect.DeepEqual(got[0].Stories, []string{"move"}) || len(got[0].Latest) != 1 {
		t.Fatalf("cfl section = %+v", got[0])
	}
	if !reflect.DeepEqual(got[1].Stories, []string{"nfl-a", "move"}) || len(got[1].Latest) != 2 || got[1].Latest[0].URL != "https://wire.example/1" {
		t.Fatalf("nfl section = %+v", got[1])
	}

	snap := Snapshot{Version: SnapshotVersion, Stories: stories, Latest: []SnapshotArticle{}, Teams: []SnapshotTeam{}, Leagues: got}
	if err := snap.Validate(); err != nil {
		t.Fatalf("valid snapshot: %v", err)
	}
	if !snap.ContentEqual(snap) {
		t.Fatal("snapshot not content-equal to itself")
	}
	reordered := snap
	reordered.Leagues = append([]SnapshotLeague(nil), got...)
	reordered.Leagues[1] = SnapshotLeague{ID: "nfl", Stories: []string{"move", "nfl-a"}, Latest: got[1].Latest}
	if !snap.ContentEqual(reordered) {
		t.Fatal("a section's story order is ranking, not content")
	}
	changed := snap
	changed.Leagues = got[:1]
	if snap.ContentEqual(changed) {
		t.Fatal("a removed section must be a content change")
	}

	// Legacy data without any membership produces no sections.
	legacy, err := leagueScorer().LeagueSections([]SnapshotStory{leagueStory("x", 1, 0)}, []Story{art("3", "https://wire.example/3", 0, nil)}, 10, nil)
	if err != nil || legacy != nil {
		t.Fatalf("legacy sections = %v, %v; want nil", legacy, err)
	}
}

func TestSnapshot_ValidateLeagues(t *testing.T) {
	base := Snapshot{Version: SnapshotVersion, Stories: []SnapshotStory{leagueStory("a", 1, 0, "nfl")}, Latest: []SnapshotArticle{}, Teams: []SnapshotTeam{}}
	for name, leagues := range map[string][]SnapshotLeague{
		"invalid id":    {{ID: "NFL", Stories: []string{"a"}}},
		"duplicate id":  {{ID: "nfl"}, {ID: "nfl"}},
		"unknown story": {{ID: "nfl", Stories: []string{"zzz"}}},
		"story twice":   {{ID: "nfl", Stories: []string{"a", "a"}}},
		"empty url":     {{ID: "nfl", Latest: []SnapshotArticle{{Title: "x"}}}},
	} {
		s := base
		s.Leagues = leagues
		if err := s.Validate(); err == nil {
			t.Errorf("%s: expected an error", name)
		}
	}
}
