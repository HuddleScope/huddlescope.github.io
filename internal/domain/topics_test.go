package domain

import (
	"fmt"
	"reflect"
	"sort"
	"testing"
	"time"
)

func testTopicExtractor(cfg TopicConfig) *TopicExtractor {
	if cfg.Stopwords == nil {
		cfg.Stopwords = []string{"the", "for", "after", "week", "vs"}
	}
	if cfg.SingleStopwords == nil {
		cfg.SingleStopwords = []string{"practice", "power", "ranking"}
	}
	if cfg.Synonyms == nil {
		cfg.Synonyms = map[string]string{"injuries": "injury", "tds": "touchdown"}
	}
	cfg.Banned = append(cfg.Banned, "promo code")
	teams := NewTeamRegistry(Team{Slug: "kansas-city-chiefs", Name: "Kansas City Chiefs", ShortName: "Chiefs"})
	return NewTopicExtractor(cfg, teams)
}

func TestTopicTerms(t *testing.T) {
	e := testTopicExtractor(TopicConfig{})
	got := e.Terms("Chiefs&#39; Practice Squad moves after Week 12 injuries for Joe Burrow; use promo code", map[string]bool{"joe": true, "burrow": true})
	sort.Strings(got)
	want := []string{"code", "injury", "move", "practice squad", "promo", "squad", "squad move", "use", "use promo"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Terms = %v; want %v", got, want)
	}
}

func TestAssignTopics(t *testing.T) {
	e := testTopicExtractor(TopicConfig{MinStories: 2, MinSources: 2, MinStoriesSingle: 3})
	stories := []Story{
		{ID: "1", Source: "a", Title: "Practice squad shuffle"},
		{ID: "2", Source: "b", Title: "New practice squad signing"},
		{ID: "3", Source: "a", Title: "Injury report"},
		{ID: "4", Source: "b", Title: "Another injury update"},
		{ID: "5", Source: "c", Title: "Injury worries"},
		{ID: "6", Source: "a", Title: "Rumor mill"},
		{ID: "7", Source: "a", Title: "Rumor season"}, // single source: not published
	}
	assigned, decisions := e.AssignTopics(stories)
	names := func(id string) []string {
		var out []string
		for _, r := range assigned[id] {
			out = append(out, r.Name)
		}
		return out
	}
	if got := names("1"); !reflect.DeepEqual(got, []string{"Practice squad"}) {
		t.Errorf("story 1 topics = %v; want [Practice squad] (bigram covers its words)", got)
	}
	if got := names("3"); !reflect.DeepEqual(got, []string{"Injury"}) {
		t.Errorf("story 3 topics = %v; want [Injury]", got)
	}
	if got := names("6"); got != nil {
		t.Errorf("story 6 topics = %v; want none (single source)", got)
	}
	for _, d := range decisions {
		if d.Ref.Name == "Squad" && d.Published {
			t.Error("a one-word term below MinStoriesSingle must not be published")
		}
	}
}

func TestBuildTagCloud(t *testing.T) {
	e := testTopicExtractor(TopicConfig{CloudSize: 3, CloudWindow: 48 * time.Hour, MinTrend: 1.2})
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	recent := now.Add(-time.Hour).Format(time.RFC3339)
	old := now.Add(-10 * 24 * time.Hour).Format(time.RFC3339)
	injury := EntityRef{Slug: "injury", Name: "Injury"}
	odds := EntityRef{Slug: "odds", Name: "Odds"}
	burrow := EntityRef{Slug: "joe-burrow", Name: "Joe Burrow"}
	var stories []SnapshotStory
	add := func(n int, last string, teams []string, people, tags []EntityRef) {
		for i := 0; i < n; i++ {
			stories = append(stories, SnapshotStory{ID: fmt.Sprintf("s%d", len(stories)), LastPublishedAt: last, Teams: teams, People: people, Tags: tags})
		}
	}
	add(4, recent, []string{"kansas-city-chiefs"}, []EntityRef{burrow}, []EntityRef{injury}) // trending topic
	add(3, recent, nil, nil, []EntityRef{odds})                                              // odds: recent...
	add(30, old, nil, nil, []EntityRef{odds})                                                // ...but evergreen
	snap := Snapshot{Stories: stories, Teams: []SnapshotTeam{{Slug: "kansas-city-chiefs", ShortName: "Chiefs"}}}

	cloud := e.BuildTagCloud(snap, now)
	got := map[string]CloudTag{}
	for _, c := range cloud {
		got[c.Kind+":"+c.Slug] = c
	}
	if len(cloud) != 3 {
		t.Fatalf("cloud = %+v; want 3 tags", cloud)
	}
	for _, k := range []string{"team:kansas-city-chiefs", "person:joe-burrow", "topic:injury"} {
		if got[k].Stories != 4 {
			t.Errorf("%s = %+v; want 4 recent stories", k, got[k])
		}
	}
	if _, ok := got["topic:odds"]; ok {
		t.Error("an evergreen topic below MinTrend must not enter the cloud")
	}
	if got["team:kansas-city-chiefs"].Name != "Chiefs" {
		t.Errorf("team tags use the short name, got %q", got["team:kansas-city-chiefs"].Name)
	}
	for _, c := range cloud {
		if c.Weight < 1 || c.Weight > 5 {
			t.Errorf("weight out of range: %+v", c)
		}
	}
	if !sort.SliceIsSorted(cloud, func(i, j int) bool { return cloud[i].Name < cloud[j].Name }) {
		t.Errorf("cloud must be in alphabetical display order: %+v", cloud)
	}
	if again := e.BuildTagCloud(snap, now); !reflect.DeepEqual(cloud, again) {
		t.Error("BuildTagCloud must be deterministic")
	}
	if empty := e.BuildTagCloud(Snapshot{Stories: []SnapshotStory{{LastPublishedAt: old}}}, now); empty != nil {
		t.Errorf("no recent stories -> no cloud, got %+v", empty)
	}
}

// TestBuildTagCloudPerKindCap (#265): per-kind caps keep teams from filling
// the cloud.
func TestBuildTagCloudPerKindCap(t *testing.T) {
	e := testTopicExtractor(TopicConfig{CloudSize: 10, CloudWindow: 48 * time.Hour, CloudMax: map[string]int{"team": 1}})
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	recent := now.Add(-time.Hour).Format(time.RFC3339)
	var stories []SnapshotStory
	for i := 0; i < 5; i++ {
		stories = append(stories, SnapshotStory{ID: fmt.Sprintf("s%d", i), LastPublishedAt: recent,
			Teams: []string{"a", "b", "c"}, People: []EntityRef{{Slug: "joe-burrow", Name: "Joe Burrow"}}})
	}
	cloud := e.BuildTagCloud(Snapshot{Stories: stories}, now)
	teams := 0
	for _, c := range cloud {
		if c.Kind == "team" {
			teams++
		}
	}
	if teams != 1 || len(cloud) != 2 {
		t.Errorf("cloud = %+v; want 1 team + 1 person", cloud)
	}
}

func TestSingular(t *testing.T) {
	for in, want := range map[string]string{"injuries": "injury", "ends": "end", "bets": "bet", "playoffs": "playoff", "class": "class", "bonus": "bonus", "analysis": "analysis", "ers": "ers"} {
		if got := singular(in); got != want {
			t.Errorf("singular(%q) = %q; want %q", in, got, want)
		}
	}
}
