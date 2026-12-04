package domain

import (
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestSourceHintMembership(t *testing.T) {
	if m := SourceHintMembership(nil); m != nil {
		t.Fatalf("no leagues = %+v; want nil (legacy mode)", m)
	}
	m := SourceHintMembership([]string{"nfl", "nfl"})
	if m == nil || m.Primary != "nfl" || !reflect.DeepEqual(m.Hints, []string{"nfl"}) {
		t.Fatalf("single league = %+v", m)
	}
	m = SourceHintMembership([]string{"ncaa-fbs", "ncaa-fcs"})
	if m.Primary != "" || len(m.Hints) != 2 || len(m.IndexEntries()) != 0 {
		t.Fatalf("multi-league source = %+v; hints only, nothing indexed", m)
	}
}

func TestIndexEntries(t *testing.T) {
	m := CompetitionMembership{Hints: []string{"x"}, Primary: "nfl", Related: []string{"cfl", "nfl", "", "cfl"}}
	got := m.IndexEntries()
	want := []MembershipIndexEntry{{"nfl", RolePrimary}, {"cfl", RoleRelated}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("IndexEntries = %+v; want %+v", got, want)
	}
}

func TestMembershipMarshalRoundTrip(t *testing.T) {
	if MarshalMembership(nil) != "" || MarshalMembership(&CompetitionMembership{}) != "" {
		t.Fatal("empty membership must store as empty string")
	}
	in := &CompetitionMembership{Hints: []string{"cfl"}, Primary: "cfl"}
	out, err := UnmarshalMembership(MarshalMembership(in))
	if err != nil || out == nil || !out.Equal(*in) {
		t.Fatalf("round trip = %+v, %v", out, err)
	}
	if m, err := UnmarshalMembership(""); m != nil || err != nil {
		t.Fatalf("empty = %+v, %v", m, err)
	}
	if _, err := UnmarshalMembership("{"); err == nil {
		t.Fatal("malformed membership accepted")
	}
}

func TestURLKeyAndProvenance(t *testing.T) {
	if URLKey("  ") != "" {
		t.Fatal("blank URL must have no key")
	}
	if URLKey("https://www.Example.com/a/?utm_source=x") != URLKey("https://example.com/a") {
		t.Fatal("equivalent URLs must share a key")
	}
	if TrustedLegacyProvenance(Story{}) {
		t.Fatal("a story without a gate record is not trusted")
	}
	if !TrustedLegacyProvenance(Story{Admission: &AdmissionRecord{Decision: RelevanceAcceptNFL}}) {
		t.Fatal("an admitted story is trusted")
	}
	if TrustedLegacyProvenance(Story{Admission: &AdmissionRecord{Decision: RelevanceAmbiguous}}) {
		t.Fatal("an ambiguous story is not trusted")
	}
	if l := LegacyMembership("nfl"); l.Primary != "nfl" || len(l.Hints) != 1 {
		t.Fatalf("LegacyMembership = %+v", l)
	}
	if MembershipPending.Label() != "pending" || MembershipReview.Label() != "review" {
		t.Fatal("status labels")
	}
}

func TestMembershipValidationProblemsAndPlanCounts(t *testing.T) {
	ok := MembershipValidation{Stories: map[string]int{"review": 3}, Articles: map[string]int{}}
	if p := ok.Problems(); len(p) != 0 {
		t.Fatalf("review rows are not a problem: %v", p)
	}
	bad := MembershipValidation{
		Stories: map[string]int{"pending": 1}, Articles: map[string]int{"pending": 2},
		MissingURLKey: 1, IndexMismatches: 1, OrphanIndexRows: 1, UnknownCompetitions: []string{"xfl"},
	}
	if p := bad.Problems(); len(p) != 6 || !strings.Contains(strings.Join(p, ";"), "xfl") {
		t.Fatalf("Problems = %v", p)
	}
	plan := MembershipPlan{Changes: []MembershipChange{
		{Table: "stories", Next: MembershipRowState{Status: MembershipLegacy}},
		{Table: "stories", Next: MembershipRowState{Status: MembershipLegacy}},
		{Table: "articles", Next: MembershipRowState{Status: MembershipReview}},
	}}
	if c := plan.Counts(); c["stories/legacy"] != 2 || c["articles/review"] != 1 {
		t.Fatalf("Counts = %v", c)
	}
}

func TestLeagueRunOutcomes(t *testing.T) {
	rec := RunRecord{Sources: []SourceRunStatus{
		{SourceID: "a", EntriesFetched: 3, StoriesCreated: 2},
		{SourceID: "b", Errors: []error{errors.New("x")}},
		{SourceID: "c", EntriesFetched: 1, StoriesUpdated: 1},
		{SourceID: "skipped", BackoffUntil: ptrTimeNow()},
		{SourceID: "unknown"},
	}}
	leagues := map[string][]string{"a": {"nfl"}, "b": {"cfl"}, "c": {"nfl", "cfl"}, "skipped": {"nfl"}}
	got := LeagueRunOutcomes(rec, func(id string) []string { return leagues[id] }, []string{"nfl", "cfl"})
	want := []LeagueRunOutcome{
		{League: "nfl", Status: IngestRunOK, SourcesChecked: 2, SourcesSucceeded: 2, EntriesFetched: 4, StoriesCreated: 2, StoriesUpdated: 1},
		{League: "cfl", Status: IngestRunPartial, SourcesChecked: 2, SourcesSucceeded: 1, EntriesFetched: 1, StoriesUpdated: 1},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("LeagueRunOutcomes = %+v\nwant %+v", got, want)
	}
	onlyFailed := LeagueRunOutcomes(RunRecord{Sources: []SourceRunStatus{{SourceID: "b", Errors: []error{errors.New("x")}}}},
		func(id string) []string { return leagues[id] }, nil)
	if len(onlyFailed) != 1 || onlyFailed[0].Status != IngestRunFailed {
		t.Fatalf("failed league = %+v", onlyFailed)
	}
	if LeagueRunOutcomes(rec, nil, nil) != nil {
		t.Fatal("no league lookup must record nothing")
	}
}

func TestCorrectionRuleCompetitionValidation(t *testing.T) {
	ok := CorrectionRule{ID: "r", Kind: CorrectionArchive, StoryID: "s", Competition: "ncaa-fbs"}
	if err := ok.Validate(); err != nil {
		t.Fatalf("valid scoped rule rejected: %v", err)
	}
	bad := ok
	bad.Competition = "NCAA FBS"
	if err := bad.Validate(); err == nil {
		t.Fatal("invalid competition accepted")
	}
}

func TestNewStoryFromGroup_MergesMemberships(t *testing.T) {
	g := StoryGroup{ID: "g", Headline: "h", Articles: []Article{
		{ID: "1", URL: "https://example.com/1", PublishedAt: "2026-11-01T10:00:00Z", Competitions: CompetitionMembership{Hints: []string{"nfl"}, Primary: "nfl"}},
		{ID: "2", URL: "https://example.com/2", PublishedAt: "2026-11-01T11:00:00Z", Competitions: CompetitionMembership{Hints: []string{"cfl"}, Primary: "cfl"}},
		{ID: "3", URL: "https://example.com/3", PublishedAt: "2026-11-01T12:00:00Z"},
	}}
	s := NewStoryFromGroup(g)
	if s.Competitions == nil || s.Competitions.Primary != "nfl" || !s.Competitions.Concerns("cfl") {
		t.Fatalf("group membership = %+v", s.Competitions)
	}
	if s2 := NewStoryFromGroup(StoryGroup{ID: "x", Articles: []Article{{ID: "1"}}}); s2.Competitions != nil {
		t.Fatalf("group without memberships = %+v; want nil", s2.Competitions)
	}
}

func ptrTimeNow() *time.Time {
	t := time.Now()
	return &t
}
