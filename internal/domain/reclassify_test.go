package domain

import (
	"strings"
	"testing"
	"time"
)

func reclassifyPlanner(t *testing.T) ReclassifyPlanner {
	t.Helper()
	teams := []Team{
		{Slug: "atlanta-falcons", Name: "Atlanta Falcons", ShortName: "Falcons", Abbreviation: "ATL"},
		{Slug: "washington-commanders", Name: "Washington Commanders", ShortName: "Commanders", Abbreviation: "WAS"},
	}
	clf, err := NewRelevanceClassifier(RelevanceRules{
		Version:            "t1",
		NFLTerms:           []string{"nfl"},
		NonNFLPathSegments: []string{"nba"},
		NonNFLTerms:        []string{"nba"},
	}, teams)
	if err != nil {
		t.Fatal(err)
	}
	reg, err := NewTeamRegistryWithRules(TeamAttributionRules{BackgroundPrefixes: []string{"former"}}, teams...)
	if err != nil {
		t.Fatal(err)
	}
	return ReclassifyPlanner{
		Classifier: clf,
		Teams:      reg,
		PolicyFor: func(id string) (AdmissionPolicy, bool) {
			switch id {
			case "national":
				return AdmissionStrict, true
			case "team":
				return AdmissionTeamDedicated, true
			}
			return AdmissionStrict, false
		},
	}
}

func planByKey(items []ReclassifyItem) map[string]ReclassifyItem {
	m := map[string]ReclassifyItem{}
	for _, it := range items {
		m[it.StoryKey] = it
	}
	return m
}

func TestReclassifyPlanner_Actions(t *testing.T) {
	p := reclassifyPlanner(t)
	at := time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC)
	records := []StoredRecord{
		{StoryKey: "keep", SourceID: "national", Title: "Falcons sign NFL kicker", URL: "https://x.test/nfl/k",
			Teams: []string{"atlanta-falcons"}, PublishedAt: at},
		{StoryKey: "retag", SourceID: "national", Title: "Commanders hire former Falcons coach in NFL move",
			Teams: []string{"atlanta-falcons", "washington-commanders"}},
		{StoryKey: "nba", SourceID: "national", Title: "Lakers star fans react", URL: "https://x.test/nba/lakers"},
		{StoryKey: "empty", SourceID: "team"},
		{StoryKey: "unknown", SourceID: "gone", Title: "Week 13 injury report"},
		{StoryKey: "hidden-ok", SourceID: "national", Title: "Falcons NFL roster move", Quarantined: true},
		{StoryKey: "hidden-bad", SourceID: "national", Title: "NBA trade rumors", Quarantined: true},
	}
	got := planByKey(p.Plan(records))

	want := map[string]string{
		"keep":       ReclassifyKeep,
		"retag":      ReclassifyRetag,
		"nba":        ReclassifyQuarantine,
		"empty":      ReclassifyQuarantine,
		"unknown":    ReclassifyQuarantine,
		"hidden-ok":  ReclassifyAlreadyQuarantined, // never lifted by a reclassification
		"hidden-bad": ReclassifyAlreadyQuarantined,
	}
	for key, action := range want {
		if got[key].Action != action {
			t.Errorf("%s: action %s, want %s (%v %v)", key, got[key].Action, action, got[key].Decision, got[key].Reasons)
		}
	}
	if r := got["retag"]; strings.Join(r.TeamsAfter, ",") != "washington-commanders" {
		t.Errorf("retag: teams after %v", r.TeamsAfter)
	}
	if e := got["empty"]; e.Decision != RelevanceAmbiguous || !containsStr(e.Notes, NoteMissingMetadata) {
		t.Errorf("empty: %v %v, want ambiguous + missing_metadata", e.Decision, e.Notes)
	}
	if u := got["unknown"]; u.Policy != AdmissionStrict || !containsStr(u.Notes, NoteUnknownSource) {
		t.Errorf("unknown source: policy %s notes %v, want strict + unknown_source", u.Policy, u.Notes)
	}
	if k := got["keep"]; k.PublishedAt != "2026-12-02T00:00:00Z" || !containsStr(k.Notes, NoteNoStoredCategories) {
		t.Errorf("keep: %+v", k)
	}
}

func TestReclassifyPlanner_UsesStoredCategories(t *testing.T) {
	p := reclassifyPlanner(t)
	rec := StoredRecord{StoryKey: "k", SourceID: "national", Title: "Week 13 injury report"}
	if it := p.Plan([]StoredRecord{rec})[0]; it.Action != ReclassifyQuarantine {
		t.Fatalf("without categories: %s", it.Action)
	}
	rec.Admission = &AdmissionRecord{Categories: []string{"NFL"}}
	it := p.Plan([]StoredRecord{rec})[0]
	if it.Decision != RelevanceAcceptNFL || containsStr(it.Notes, NoteNoStoredCategories) {
		t.Fatalf("with stored categories: %s %v %v", it.Decision, it.Reasons, it.Notes)
	}
}

func TestReclassifyPlanner_Deterministic(t *testing.T) {
	p := reclassifyPlanner(t)
	records := []StoredRecord{
		{StoryKey: "b", SourceID: "national", Title: "NBA news", URL: "https://x.test/nba/b"},
		{StoryKey: "a", SourceID: "national", Title: "NBA news", URL: "https://x.test/nba/a"},
		{StoryKey: "c", SourceID: "aaa", Title: "NFL news"},
	}
	first := p.Plan(records)
	rev := []StoredRecord{records[2], records[1], records[0]}
	second := p.Plan(rev)
	for i := range first {
		if first[i].StoryKey != second[i].StoryKey || first[i].Action != second[i].Action {
			t.Fatalf("plan depends on input order: %v vs %v", first, second)
		}
	}
	if first[0].StoryKey != "c" || first[1].StoryKey != "a" {
		t.Fatalf("plan not ordered by source, URL: %v", first)
	}
}

func TestBoundedCategories(t *testing.T) {
	var in []string
	for i := 0; i < 40; i++ {
		in = append(in, strings.Repeat("x", i%3+1))
	}
	in = append(in, "  NFL   Draft ", strings.Repeat("é", 100), "")
	got := BoundedCategories(in)
	if len(got) != 5 {
		t.Fatalf("got %v", got)
	}
	if got[3] != "NFL Draft" || len([]rune(got[4])) != MaxStoredCategoryRune {
		t.Fatalf("got %v", got)
	}
	many := make([]string, 30)
	for i := range many {
		many[i] = string(rune('a'+i%26)) + string(rune('A'+i/26))
	}
	if n := len(BoundedCategories(many)); n != MaxStoredCategories {
		t.Fatalf("cap: %d", n)
	}
}

func TestStoryAdmissionRoundTrip(t *testing.T) {
	at := time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC)
	e := FeedEntry{Title: "Falcons sign kicker", Source: "pfn", PublishedAt: at, URL: "https://x.test/nfl/k"}
	e.Admission = NewAdmissionRecord(AdmissionStrict, RelevanceResult{RulesetVersion: "3", Reasons: []string{"text_nfl_term"}},
		RelevanceAcceptNFL, []string{"NFL", "NFL"})
	st := Story{}.Canonicalize(e)
	data, err := st.MarshalJSON()
	if err != nil {
		t.Fatal(err)
	}
	var back Story
	if err := back.UnmarshalJSON(data); err != nil {
		t.Fatal(err)
	}
	if back.Admission == nil || back.Admission.RulesetVersion != "3" || strings.Join(back.Admission.Categories, ",") != "NFL" {
		t.Fatalf("admission not persisted: %+v", back.Admission)
	}
	// Rows stored before #337 have no admission key.
	legacy := strings.Replace(string(data), `,"admission":`, `,"ignored":`, 1)
	var old Story
	if err := old.UnmarshalJSON([]byte(legacy)); err != nil || old.Admission != nil {
		t.Fatalf("legacy row: %v %+v", err, old.Admission)
	}
}

func containsStr(ss []string, s string) bool {
	for _, x := range ss {
		if x == s {
			return true
		}
	}
	return false
}
