package domain

import (
	"encoding/json"
	"reflect"
	"testing"
)

// Issue #667 (HS-062): competition reclassification of stored stories.

func competitionReclassifyClassifier(t *testing.T) *CompetitionClassifier {
	t.Helper()
	c, err := NewCompetitionClassifier(loadCompetitionTestRules(t), loadRelevanceTestRules(t), loadTestCompetitionRegistry(t, true), loadCompetitionTestTeams(t))
	if err != nil {
		t.Fatalf("NewCompetitionClassifier: %v", err)
	}
	return c
}

const baylorStoryData = `{"title":"Traylor Adds Zach Brown as Special Teams Coordinator","summary":"The longtime Traylor assistant brings a proven track record of success to Waco","url":"https://baylorbears.com/news/2027/1/1/football-traylor-adds-zach-brown-as-special-teams-coordinator","source":"official-baylor-bears"}`

func baylorRecord(stored *CompetitionMembership, status MembershipStatus) StoredClassifiableRecord {
	return StoredClassifiableRecord{
		StoryKey:   "story-baylor-1",
		SourceID:   "official-baylor-bears",
		URL:        "https://baylorbears.com/news/2027/1/1/football-traylor-adds-zach-brown-as-special-teams-coordinator",
		Title:      "Traylor Adds Zach Brown as Special Teams Coordinator",
		Summary:    "The longtime Traylor assistant brings a proven track record of success to Waco",
		Status:     status,
		Membership: stored,
		StoryData:  baylorStoryData,
		URLKey:     "k1",
	}
}

func actionOf(t *testing.T, plan CompetitionReclassifyPlan, key string) CompetitionReclassifyItem {
	t.Helper()
	for _, it := range plan.Items {
		if it.StoryKey == key {
			return it
		}
	}
	t.Fatalf("no item for %s", key)
	return CompetitionReclassifyItem{}
}

func TestCompetitionReclassify_MisclassifiedCollegeStoryRematches(t *testing.T) {
	// The reported leak (#665): stored primary nfl, hints ncaa-fbs.
	stored := &CompetitionMembership{Hints: []string{"ncaa-fbs"}, Classified: []string{"nfl"}, Primary: "nfl"}
	planner := CompetitionReclassifyPlanner{
		Classifier: competitionReclassifyClassifier(t),
		PolicyFor:  func(string) (AdmissionPolicy, bool) { return AdmissionTeamDedicated, true },
	}
	plan := planner.Plan([]StoredClassifiableRecord{baylorRecord(stored, MembershipAssigned)})

	if len(plan.Changes) != 1 {
		t.Fatalf("changes = %d, want 1: %+v", len(plan.Changes), plan.Changes)
	}
	ch := plan.Changes[0]
	if ch.Table != "stories" || ch.Key != "story-baylor-1" || ch.Reason != ReasonReclassified || ch.Primary != "ncaa-fbs" {
		t.Errorf("change = %+v", ch)
	}
	if ch.Prev.StoryData != baylorStoryData || ch.Prev.Status != MembershipAssigned || ch.Prev.URLKey != "k1" {
		t.Errorf("prev state = %+v", ch.Prev)
	}
	if ch.Next.Status != MembershipAssigned || ch.Next.URLKey != "k1" {
		t.Errorf("next state = %+v", ch.Next)
	}
	next := storedCompetitionsOf(t, ch.Next.StoryData)
	if next == nil || next.Primary != "ncaa-fbs" || len(next.Hints) != 1 || next.Hints[0] != "ncaa-fbs" {
		t.Errorf("next membership = %+v", next)
	}
	it := actionOf(t, plan, "story-baylor-1")
	if it.Action != ReclassifyActionRematch || it.Policy != AdmissionTeamDedicated {
		t.Errorf("item = %+v", it)
	}
	if plan.Counts()[ReclassifyActionRematch] != 1 {
		t.Errorf("counts = %v", plan.Counts())
	}
}

func TestCompetitionReclassify_CorrectMembershipKeeps(t *testing.T) {
	stored := &CompetitionMembership{Hints: []string{"ncaa-fbs"}, Classified: []string{"ncaa-fbs"}, Primary: "ncaa-fbs"}
	planner := CompetitionReclassifyPlanner{
		Classifier: competitionReclassifyClassifier(t),
		PolicyFor:  func(string) (AdmissionPolicy, bool) { return AdmissionTeamDedicated, true },
	}
	plan := planner.Plan([]StoredClassifiableRecord{baylorRecord(stored, MembershipAssigned)})
	if len(plan.Changes) != 0 {
		t.Errorf("changes = %+v, want none", plan.Changes)
	}
	if it := actionOf(t, plan, "story-baylor-1"); it.Action != ReclassifyActionKeep {
		t.Errorf("action = %s, want keep", it.Action)
	}
}

func TestCompetitionReclassify_WithheldStoryIsReviewNotWritten(t *testing.T) {
	// An unsupported text on a dedicated college feed: reported for review,
	// never rewritten and never hidden.
	rec := baylorRecord(&CompetitionMembership{Hints: []string{"ncaa-fbs"}, Classified: []string{"ncaa-fbs"}, Primary: "ncaa-fbs"}, MembershipAssigned)
	rec.Title = "Baylor basketball lands five-star commitment"
	planner := CompetitionReclassifyPlanner{
		Classifier: competitionReclassifyClassifier(t),
		PolicyFor:  func(string) (AdmissionPolicy, bool) { return AdmissionTeamDedicated, true },
	}
	plan := planner.Plan([]StoredClassifiableRecord{rec})
	if len(plan.Changes) != 0 {
		t.Errorf("changes = %+v, want none", plan.Changes)
	}
	if it := actionOf(t, plan, rec.StoryKey); it.Action != ReclassifyActionReview {
		t.Errorf("action = %s, want review", it.Action)
	}
}

func TestCompetitionReclassify_LegacyAndUnassignedUntouched(t *testing.T) {
	noHints := baylorRecord(&CompetitionMembership{Classified: []string{"nfl"}, Primary: "nfl"}, MembershipAssigned)
	noHints.StoryKey = "story-legacy"
	pending := baylorRecord(&CompetitionMembership{Hints: []string{"ncaa-fbs"}, Primary: "ncaa-fbs"}, MembershipPending)
	pending.StoryKey = "story-pending"
	planner := CompetitionReclassifyPlanner{Classifier: competitionReclassifyClassifier(t)}
	plan := planner.Plan([]StoredClassifiableRecord{noHints, pending})
	if len(plan.Changes) != 0 {
		t.Errorf("changes = %+v, want none", plan.Changes)
	}
	if it := actionOf(t, plan, "story-legacy"); it.Action != ReclassifyActionNoHints {
		t.Errorf("legacy action = %s, want no_hints", it.Action)
	}
	if it := actionOf(t, plan, "story-pending"); it.Action != ReclassifyActionUnassigned {
		t.Errorf("pending action = %s, want unassigned", it.Action)
	}
}

func TestCompetitionReclassify_UnknownSourceIsStrict(t *testing.T) {
	stored := &CompetitionMembership{Hints: []string{"ncaa-fbs"}, Classified: []string{"nfl"}, Primary: "nfl"}
	planner := CompetitionReclassifyPlanner{
		Classifier: competitionReclassifyClassifier(t),
		PolicyFor:  func(string) (AdmissionPolicy, bool) { return AdmissionStrict, false },
	}
	plan := planner.Plan([]StoredClassifiableRecord{baylorRecord(stored, MembershipAssigned)})
	it := actionOf(t, plan, "story-baylor-1")
	if it.Policy != AdmissionStrict {
		t.Errorf("policy = %s, want strict", it.Policy)
	}
	found := false
	for _, n := range it.Notes {
		if n == NoteUnknownSource {
			found = true
		}
	}
	if !found {
		t.Errorf("notes = %v, want %s", it.Notes, NoteUnknownSource)
	}
	// Strict policy on an evidence-free entry: the classifier withholds it,
	// so the stored (wrong) membership is left for review, never rewritten.
	if len(plan.Changes) != 0 {
		t.Errorf("changes = %+v, want none under strict policy", plan.Changes)
	}
	if it.Action != ReclassifyActionReview {
		t.Errorf("action = %s, want review", it.Action)
	}
}

func TestCompetitionReclassify_Deterministic(t *testing.T) {
	stored := &CompetitionMembership{Hints: []string{"ncaa-fbs"}, Classified: []string{"nfl"}, Primary: "nfl"}
	rec := baylorRecord(stored, MembershipAssigned)
	other := rec
	other.StoryKey = "story-baylor-0"
	other.URL = "https://baylorbears.com/news/2027/1/1/football-other"
	records := []StoredClassifiableRecord{rec, other}
	planner := CompetitionReclassifyPlanner{
		Classifier: competitionReclassifyClassifier(t),
		PolicyFor:  func(string) (AdmissionPolicy, bool) { return AdmissionTeamDedicated, true },
	}
	a, b := planner.Plan(records), planner.Plan(records)
	if len(a.Changes) != len(b.Changes) || len(a.Items) != len(b.Items) {
		t.Fatalf("plans differ in size")
	}
	for i := range a.Items {
		if !reflect.DeepEqual(a.Items[i], b.Items[i]) {
			t.Errorf("item %d differs", i)
		}
	}
	for i := range a.Changes {
		if a.Changes[i].Key != b.Changes[i].Key || a.Changes[i].Prev.StoryData != b.Changes[i].Prev.StoryData {
			t.Errorf("change %d differs", i)
		}
	}
}

func storedCompetitionsOf(t *testing.T, data string) *CompetitionMembership {
	t.Helper()
	var tmp struct {
		Competitions *CompetitionMembership `json:"competitions"`
	}
	if err := json.Unmarshal([]byte(data), &tmp); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	return tmp.Competitions
}
