package domain

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"
)

// TestTeamRegistryKnown (#266): only slugs defined in conf/teams.yaml survive.
func TestTeamRegistryKnown(t *testing.T) {
	r := NewTeamRegistry(GetTestTeams()...)
	got := r.Known([]string{"chiefs", "renamed-team", "cowboys"})
	if want := []string{"chiefs", "cowboys"}; !reflect.DeepEqual(got, want) {
		t.Errorf("Known = %v; want %v", got, want)
	}
	var nilRegistry *TeamRegistry
	if got := nilRegistry.Known([]string{"chiefs"}); got != nil {
		t.Errorf("nil registry Known = %v; want nil", got)
	}
}

// TestSnapshotTeamsCarryDivision (#266): the snapshot team list carries the
// division, and a team without one marshals exactly as in v1.
func TestSnapshotTeamsCarryDivision(t *testing.T) {
	r := NewTeamRegistry(
		Team{Slug: "buffalo-bills", Name: "Buffalo Bills", ShortName: "Bills", Abbreviation: "BUF", Division: "afc east"},
		Team{Slug: "chiefs", Name: "Kansas City Chiefs", ShortName: "Chiefs", Abbreviation: "KC"},
	)
	teams := buildTeams(r)
	if teams[0].Division != "afc east" {
		t.Errorf("teams[0] = %+v; want division afc east", teams[0])
	}
	b, _ := json.Marshal(teams[1])
	if strings.Contains(string(b), "division") {
		t.Errorf("team without division must not emit the key (v1 hash stability): %s", b)
	}
}

// TestSnapshotTeamsCarryAliases (issue #564): the snapshot team list
// carries the conf/teams/ aliases, trimmed, deduplicated and sorted, so the
// rendered team directory can search them; a team without aliases emits no
// key (v1 hash stability).
func TestSnapshotTeamsCarryAliases(t *testing.T) {
	r := NewTeamRegistry(
		Team{Slug: "calgary-stampeders", Name: "Calgary Stampeders", ShortName: "Stampeders", Abbreviation: "CGY",
			Aliases: []string{" stampeders ", "stamps", "stampeders", ""}},
		Team{Slug: "edmonton-elks", Name: "Edmonton Elks", ShortName: "Elks", Abbreviation: "EDM"},
	)
	teams := buildTeams(r)
	if got := teams[0].Aliases; !reflect.DeepEqual(got, []string{"stampeders", "stamps"}) {
		t.Errorf("teams[0].Aliases = %q; want the trimmed, deduplicated, sorted aliases", got)
	}
	if teams[1].Aliases != nil {
		t.Errorf("team without aliases must not carry one: %+v", teams[1])
	}
	b, _ := json.Marshal(teams[1])
	if strings.Contains(string(b), "aliases") {
		t.Errorf("team without aliases must not emit the key (v1 hash stability): %s", b)
	}
}

// TestBuildStoryDetailPage_Teams (#266): a story page carries the union of
// its articles' team slugs so Hugo can list it on each team page.
func TestBuildStoryDetailPage_Teams(t *testing.T) {
	pub := time.Date(2026, 11, 30, 9, 0, 0, 0, time.UTC).Format(time.RFC3339)
	group := StoryGroup{
		ID: "g1", Headline: "chiefs beat cowboys",
		Articles: []Article{
			{ID: "a1", SourceID: "a", Title: "chiefs beat cowboys", URL: "https://example.org/1", PublishedAt: pub, Teams: []string{"cowboys", "chiefs"}},
			{ID: "a2", SourceID: "b", Title: "chiefs beat cowboys", URL: "https://example.org/2", PublishedAt: pub, Teams: []string{"chiefs"}},
		},
	}
	page, err := BuildStoryDetailPage(group, NewStaticSourceResolver(nil), time.Now())
	if err != nil {
		t.Fatalf("BuildStoryDetailPage: %v", err)
	}
	if want := []string{"chiefs", "cowboys"}; !reflect.DeepEqual(page.Teams, want) {
		t.Errorf("Teams = %v; want %v", page.Teams, want)
	}
}
