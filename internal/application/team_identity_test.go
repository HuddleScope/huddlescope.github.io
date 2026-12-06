package application

import (
	"reflect"
	"testing"

	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
)

// Issue #308: ingest resolves an alias several leagues share ("Lions")
// from the story's competition membership (its source's league hints).
func TestExtractTeams_UsesStoryLeagues(t *testing.T) {
	reg := domain.NewTeamRegistry(
		domain.Team{Slug: "detroit-lions", Name: "Detroit Lions", ShortName: "Lions", Abbreviation: "DET", League: "nfl"},
		domain.Team{Slug: "bc-lions", Name: "BC Lions", ShortName: "Lions", Abbreviation: "BC", League: "cfl"},
	)
	for leagues, want := range map[string][]string{"nfl": {"detroit-lions"}, "cfl": {"bc-lions"}} {
		story := domain.Story{Title: "Lions sign veteran linebacker", Competitions: domain.SourceHintMembership([]string{leagues})}
		if got := extractTeams(story, reg, "").Teams; !reflect.DeepEqual(got, want) {
			t.Errorf("%s story: teams = %v, want %v", leagues, got, want)
		}
	}
	// No membership and no evidence: the shared alias stays unresolved.
	if got := extractTeams(domain.Story{Title: "Lions sign veteran linebacker"}, reg, "").Teams; len(got) != 0 {
		t.Errorf("story without leagues: teams = %v, want none", got)
	}
}

// Issue #316: a story without competition membership (no competition
// classifier) was admitted by the NFL gate, so a nickname an FCS program
// shares ("Bengals": Cincinnati, Idaho State) resolves to the gate's league.
// Membership, when present, still wins.
func TestExtractTeams_GateLeagueWithoutMembership(t *testing.T) {
	reg := domain.NewTeamRegistry(
		domain.Team{Slug: "cincinnati-bengals", Name: "Cincinnati Bengals", ShortName: "Bengals", Abbreviation: "CIN", League: "nfl"},
		domain.Team{Slug: "idaho-state-bengals", Name: "Idaho State Bengals", ShortName: "Bengals", Abbreviation: "IDST", League: "ncaa-fcs"},
	)
	story := domain.Story{Title: "Bengals sign kicker to the active roster"}
	if got := extractTeams(story, reg, "nfl").Teams; !reflect.DeepEqual(got, []string{"cincinnati-bengals"}) {
		t.Errorf("gate league nfl: teams = %v, want [cincinnati-bengals]", got)
	}
	if got := extractTeams(story, reg, "").Teams; len(got) != 0 {
		t.Errorf("no gate league: teams = %v, want none", got)
	}
	story.Competitions = domain.SourceHintMembership([]string{"ncaa-fcs"})
	if got := extractTeams(story, reg, "nfl").Teams; !reflect.DeepEqual(got, []string{"idaho-state-bengals"}) {
		t.Errorf("FCS membership: teams = %v, want [idaho-state-bengals]", got)
	}
}

func TestStoryLeagues(t *testing.T) {
	if got := storyLeagues(domain.Story{}); got != nil {
		t.Errorf("no membership = %v, want nil", got)
	}
	s := domain.Story{Competitions: &domain.CompetitionMembership{Hints: []string{"nfl", "cfl"}, Classified: []string{"cfl"}, Primary: "cfl"}}
	if got, want := storyLeagues(s), []string{"cfl", "nfl"}; !reflect.DeepEqual(got, want) {
		t.Errorf("storyLeagues = %v, want %v", got, want)
	}
}
