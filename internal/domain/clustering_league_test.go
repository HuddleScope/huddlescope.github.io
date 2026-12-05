package domain

import (
	"testing"
	"time"
)

// Issue #311 (ML-06): clustering must keep stories of different competitions
// apart even when mascots, people and topic words overlap, while URL
// deduplication stays global and a genuine cross-league event stays one
// story.

var leagueT0 = time.Date(2026, 6, 10, 15, 0, 0, 0, time.UTC)

// leagueClusterer mirrors the tuned production settings (conf/clustering.yaml)
// so the gate is tested against the most lenient merge path in use.
func leagueClusterer() *Clusterer {
	return &Clusterer{
		SimilarityThreshold: 0.35,
		TemporalWindow:      48 * time.Hour,
		EntityAffinityMin:   DefaultEntityAffinityMin,
		BigramWeight:        0.3,
		PersonBoost:         0.30,
		TimeDecayHalfLife:   24 * time.Hour,
	}
}

func leagueArticle(id, source, title string, at time.Duration, primary string, related ...string) Article {
	a := Article{
		ID:          id,
		SourceID:    source,
		Title:       NormalizeTitle(title),
		Summary:     "",
		URL:         "https://" + source + ".example/" + id,
		PublishedAt: leagueT0.Add(at).Format(time.RFC3339),
	}
	if primary != "" {
		a.Competitions = CompetitionMembership{Primary: primary, Related: related}
	}
	return a
}

func TestClusterer_SharedMascotNeverMergesAcrossLeagues(t *testing.T) {
	cases := []struct {
		name string
		a, b Article
	}{
		{
			// NFL Detroit Lions vs CFL BC Lions: the alias "Lions" is shared
			// and stays unresolved, so neither article has a team entity.
			name: "nfl-detroit-lions-vs-cfl-bc-lions",
			a:    leagueArticle("nfl-1", "nfl-wire", "Lions sign veteran quarterback to one-year deal", 0, "nfl"),
			b:    leagueArticle("cfl-1", "cfl-wire", "Lions sign veteran quarterback to two-year deal", time.Hour, "cfl"),
		},
		{
			// Same nickname with resolved, league-namespaced team slugs.
			name: "resolved-detroit-lions-vs-bc-lions",
			a: func() Article {
				a := leagueArticle("nfl-2", "nfl-wire", "Lions place starting linebacker on injured reserve", 0, "nfl")
				a.Teams = []string{"detroit-lions"}
				return a
			}(),
			b: func() Article {
				b := leagueArticle("cfl-2", "cfl-wire", "Lions place starting linebacker on injured reserve", time.Hour, "cfl")
				b.Teams = []string{"bc-lions"}
				return b
			}(),
		},
		{
			// NCAA analogue: Penn State Nittany Lions (FBS) vs Detroit Lions.
			name: "ncaa-fbs-nittany-lions-vs-nfl-lions",
			a:    leagueArticle("nfl-3", "nfl-wire", "Lions coach praises rookie receiver after practice", 0, "nfl"),
			b:    leagueArticle("fbs-3", "college-wire", "Lions coach praises freshman receiver after practice", 2*time.Hour, "ncaa-fbs"),
		},
		{
			// NCAA FBS vs FCS: Kentucky Wildcats vs Villanova Wildcats.
			name: "ncaa-fbs-vs-fcs-wildcats",
			a:    leagueArticle("fbs-4", "college-wire", "Wildcats name new defensive coordinator", 0, "ncaa-fbs"),
			b:    leagueArticle("fcs-4", "fcs-wire", "Wildcats name new defensive coordinator", 3*time.Hour, "ncaa-fcs"),
		},
		{
			// NCAA Tigers (LSU, FBS) vs FCS Tigers (Grambling State).
			name: "ncaa-fbs-vs-fcs-tigers",
			a:    leagueArticle("fbs-5", "college-wire", "Tigers quarterback enters transfer portal", 0, "ncaa-fbs"),
			b:    leagueArticle("fcs-5", "fcs-wire", "Tigers quarterback enters the transfer portal", time.Hour, "ncaa-fcs"),
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := leagueClusterer()
			if groups := c.Cluster([]Article{tc.a, tc.b}); len(groups) != 2 {
				t.Fatalf("got %d groups, want 2: a %s story must never merge with a %s story", len(groups), tc.a.Competitions.Primary, tc.b.Competitions.Primary)
			}
			ex := c.ExplainJoin(tc.b, tc.a)
			if ex.Joined {
				t.Fatalf("ExplainJoin joined across leagues: %+v", ex)
			}
			if ex.Blocked != BlockedCompetition && ex.Blocked != BlockedEntityGate {
				t.Fatalf("blocked by %q, want %q or %q", ex.Blocked, BlockedCompetition, BlockedEntityGate)
			}
		})
	}
}

// The control: the very same headlines merge inside one league, so the
// split above is the gate's doing and not a weak title score.
func TestClusterer_SameLeagueMascotStoriesStillMerge(t *testing.T) {
	c := leagueClusterer()
	a := leagueArticle("nfl-1", "nfl-wire", "Lions sign veteran quarterback to one-year deal", 0, "nfl")
	b := leagueArticle("nfl-2", "other-wire", "Lions sign veteran quarterback to two-year deal", time.Hour, "nfl")
	if groups := c.Cluster([]Article{a, b}); len(groups) != 1 {
		t.Fatalf("got %d groups, want 1 (same league, same event)", len(groups))
	}
}

// A person appearing in both leagues is not evidence the stories are one.
func TestClusterer_SharedPersonDoesNotBridgeLeagues(t *testing.T) {
	c := leagueClusterer()
	person := []EntityRef{{Slug: "bo-levi-mitchell", Name: "Bo Levi Mitchell"}}
	a := leagueArticle("nfl-1", "nfl-wire", "Bo Levi Mitchell works out for NFL team", 0, "nfl")
	a.People = person
	b := leagueArticle("cfl-1", "cfl-wire", "Bo Levi Mitchell throws three touchdowns in win", time.Hour, "cfl")
	b.People = person
	if groups := c.Cluster([]Article{a, b}); len(groups) != 2 {
		t.Fatalf("got %d groups, want 2: a shared person must not join an NFL and a CFL story", len(groups))
	}
}

// A genuine CFL-to-NFL transaction: a report that concerns both leagues
// bridges the single-league reports, so the event is one canonical story
// concerning both leagues.
func TestClusterer_CrossLeagueTransactionIsOneStory(t *testing.T) {
	c := leagueClusterer()
	arts := []Article{
		leagueArticle("both-1", "wire", "CFL star receiver signs with Detroit Lions", 0, "nfl", "cfl"),
		leagueArticle("cfl-1", "cfl-wire", "CFL star receiver signs with Detroit Lions in NFL", time.Hour, "cfl"),
		leagueArticle("nfl-1", "nfl-wire", "Detroit Lions sign CFL star receiver", 2*time.Hour, "nfl"),
	}
	groups := c.Cluster(arts)
	if len(groups) != 1 {
		t.Fatalf("got %d groups, want 1 canonical cross-league story", len(groups))
	}
	m := GroupCompetitions(groups[0])
	if m == nil || !m.Concerns("nfl") || !m.Concerns("cfl") {
		t.Fatalf("story membership = %+v, want it to concern nfl and cfl", m)
	}
	story := NewStoryFromGroup(groups[0])
	if story.Competitions == nil || len(story.Competitions.Competitions()) != 2 {
		t.Fatalf("story competitions = %+v, want one story with both leagues", story.Competitions)
	}
}

// Canonical URL deduplication is global: the same article URL from feeds
// of different leagues is one story.
func TestClusterer_URLDedupIsGlobal(t *testing.T) {
	c := leagueClusterer()
	a := leagueArticle("a", "nfl-wire", "Receiver signs", 0, "nfl")
	b := leagueArticle("b", "cfl-wire", "Completely different headline", time.Hour, "cfl")
	b.URL = a.URL
	groups := c.Cluster([]Article{a, b})
	if len(groups) != 1 {
		t.Fatalf("got %d groups, want 1 (same canonical URL)", len(groups))
	}
	if groups[0].JoinReasons[0].Reason != "url" {
		t.Fatalf("join reason = %q, want url", groups[0].JoinReasons[0].Reason)
	}
}

// Articles without league evidence (legacy rows, an unclassified article
// of a multi-league source) are neutral: the gate never splits them.
func TestCompetitionsCompatible(t *testing.T) {
	nfl := leagueArticle("n", "s", "x", 0, "nfl")
	cfl := leagueArticle("c", "s", "x", 0, "cfl")
	both := leagueArticle("b", "s", "x", 0, "cfl", "nfl")
	none := leagueArticle("z", "s", "x", 0, "")
	hintsOnly := none
	hintsOnly.Competitions = CompetitionMembership{Hints: []string{"nfl", "cfl"}}
	cases := []struct {
		name    string
		article Article
		group   []Article
		want    bool
	}{
		{"same league", nfl, []Article{nfl}, true},
		{"different leagues", nfl, []Article{cfl}, false},
		{"article without evidence", none, []Article{cfl}, true},
		{"hints only are no evidence", hintsOnly, []Article{cfl}, true},
		{"group without evidence", cfl, []Article{none}, true},
		{"related league", nfl, []Article{both}, true},
		{"group union", nfl, []Article{cfl, both}, true},
		{"empty group", nfl, nil, true},
	}
	for _, tc := range cases {
		if got := CompetitionsCompatible(tc.article, tc.group); got != tc.want {
			t.Errorf("%s: got %v, want %v", tc.name, got, tc.want)
		}
	}
}
