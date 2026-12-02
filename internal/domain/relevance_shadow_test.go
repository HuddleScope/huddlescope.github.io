package domain

import (
	"reflect"
	"testing"
	"time"
)

func shadowTestClassifier(t *testing.T) *RelevanceClassifier {
	t.Helper()
	c, err := NewRelevanceClassifier(RelevanceRules{
		Version:       "s1",
		NFLTerms:      []string{"nfl"},
		NonNFLTerms:   []string{"nba"},
		FootballTerms: []string{"football"},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func shadowEntries() []FeedEntry {
	return []FeedEntry{
		{Title: "NFL trade deadline recap", URL: "https://x.example/1"},
		{Title: "NBA opening night", URL: "https://x.example/2"},
		{Title: "Football weekend preview", URL: "https://x.example/3"},
		{Title: "Weekend <b>notes</b>", URL: "https://x.example/4", Categories: []string{"NFL"}},
	}
}

func TestShadowClassify_CountsOutcomesAndItems(t *testing.T) {
	rep := ShadowClassify(shadowTestClassifier(t), shadowEntries(), 0, true)
	want := RelevanceCounts{RulesetVersion: "s1", Policy: "strict", Classified: 4, Accepted: 2, Rejected: 1, Ambiguous: 1}
	if rep.RelevanceCounts != want || rep.Fetched != 4 {
		t.Fatalf("counts = %+v fetched %d, want %+v fetched 4", rep.RelevanceCounts, rep.Fetched, want)
	}
	wantOutcomes := map[string]int{ReasonExplicitNFL: 2, ReasonExplicitNonNFL: 1, ReasonWeakOnly: 1}
	if !reflect.DeepEqual(rep.Outcomes, wantOutcomes) {
		t.Errorf("outcomes = %v, want %v", rep.Outcomes, wantOutcomes)
	}
	if got := rep.SortedOutcomes(); !reflect.DeepEqual(got, []string{ReasonExplicitNFL, ReasonExplicitNonNFL, ReasonWeakOnly}) {
		t.Errorf("sorted outcomes = %v", got)
	}
	if len(rep.Items) != 4 || rep.Items[1].Decision != RelevanceRejectNonNFL || rep.Items[3].Title != "Weekend notes" {
		t.Errorf("items = %+v", rep.Items)
	}
}

func TestShadowClassify_BoundedWithoutItems(t *testing.T) {
	rep := ShadowClassify(shadowTestClassifier(t), shadowEntries(), 2, false)
	if rep.Fetched != 4 || rep.Classified != 2 || rep.Items != nil {
		t.Fatalf("fetched/classified/items = %d/%d/%v, want 4/2/nil", rep.Fetched, rep.Classified, rep.Items)
	}
	if rep := ShadowClassify(nil, shadowEntries(), 0, true); rep.Classified != 0 || rep.Fetched != 4 {
		t.Fatalf("nil classifier must classify nothing: %+v", rep)
	}
}

func TestShadowClassify_Deterministic(t *testing.T) {
	c := shadowTestClassifier(t)
	first := ShadowClassify(c, shadowEntries(), 0, true)
	for i := 0; i < 20; i++ {
		if got := ShadowClassify(c, shadowEntries(), 0, true); !reflect.DeepEqual(got, first) {
			t.Fatalf("run %d differs", i)
		}
	}
}

func TestRelevanceResult_OutcomeReason(t *testing.T) {
	if got := (RelevanceResult{Reasons: []string{ReasonTextNFLTerm, ReasonExplicitNFL}}).OutcomeReason(); got != ReasonExplicitNFL {
		t.Errorf("outcome = %q", got)
	}
	if got := (RelevanceResult{Reasons: []string{ReasonTextNFLTerm}}).OutcomeReason(); got != "" {
		t.Errorf("outcome = %q, want empty", got)
	}
}

func TestRelevanceCounts_WithheldAndMerge(t *testing.T) {
	a := RelevanceCounts{RulesetVersion: "2", Classified: 5, Accepted: 1, Rejected: 3, Ambiguous: 1}
	if a.Withheld() != 4 || a.AllWithheld() {
		t.Errorf("withheld = %d, all = %t", a.Withheld(), a.AllWithheld())
	}
	var none *RelevanceCounts
	if none.AllWithheld() {
		t.Error("nil counts must not be all-withheld")
	}
	if !(&RelevanceCounts{Classified: 2, Rejected: 2}).AllWithheld() {
		t.Error("2 rejected of 2 must be all-withheld")
	}
	if (&RelevanceCounts{}).AllWithheld() {
		t.Error("an empty run must not be all-withheld")
	}

	sum := none.Merge(a).Merge(RelevanceCounts{RulesetVersion: "2", Classified: 1, Accepted: 1})
	want := RelevanceCounts{RulesetVersion: "2", Classified: 6, Accepted: 2, Rejected: 3, Ambiguous: 1}
	if *sum != want {
		t.Errorf("merge = %+v, want %+v", *sum, want)
	}
	if got := sum.Merge(RelevanceCounts{RulesetVersion: "3"}); got.RulesetVersion != "mixed" {
		t.Errorf("mixed versions = %q", got.RulesetVersion)
	}
	if got := sum.Merge(RelevanceCounts{}); got.RulesetVersion != "2" {
		t.Errorf("unversioned merge = %q", got.RulesetVersion)
	}
	if got := (&RelevanceCounts{}).Merge(RelevanceCounts{RulesetVersion: "2"}); got.RulesetVersion != "2" {
		t.Errorf("merge into unversioned = %q", got.RulesetVersion)
	}
}

// TestEnrichFeedHealth_FilteredIsNotAFailure (#178): a reachable gated feed
// whose entries were all withheld is "filtered", counted apart from quiet,
// outages and stale data; a failing gated feed stays an outage; the run's
// gate counters are summed in the summary.
func TestEnrichFeedHealth_FilteredIsNotAFailure(t *testing.T) {
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	at := now.Add(-time.Hour)
	sources := []FeedSource{
		{ID: "filtered", Enabled: true, Category: CategoryAllSports},
		{ID: "admitting", Enabled: true, Category: CategoryAllSports},
		{ID: "down", Enabled: true, Category: CategoryAllSports},
		{ID: "team", Enabled: true, Category: "team-official"},
	}
	ok := SourceHealthState{LastAttemptAt: &at, LastSuccessAt: &at, Recent: "o"}
	fresh := ok
	fresh.LastNewItemsAt = &at
	failing := SourceHealthState{LastAttemptAt: &at, ConsecutiveFailures: 1, Recent: "f",
		LastGate: &RelevanceCounts{RulesetVersion: "2", Classified: 4, Ambiguous: 4}}
	filtered := ok
	filtered.LastGate = &RelevanceCounts{RulesetVersion: "2", Classified: 7, Rejected: 5, Ambiguous: 2}
	states := map[string]SourceHealthState{"filtered": filtered, "admitting": fresh, "down": failing, "team": ok}
	fh := FeedHealth{Sources: []FeedHealthFeed{
		{SourceID: "filtered", Status: FeedStatusNoUpdates, NFLGate: &RelevanceCounts{RulesetVersion: "2", Classified: 7, Rejected: 5, Ambiguous: 2}},
		{SourceID: "admitting", Status: FeedStatusHealthy, NFLGate: &RelevanceCounts{RulesetVersion: "2", Classified: 3, Accepted: 2, Rejected: 1}},
		{SourceID: "down", Status: FeedStatusFailed, NFLGate: &RelevanceCounts{RulesetVersion: "2", Classified: 4, Ambiguous: 4}},
		{SourceID: "team", Status: FeedStatusNoUpdates},
	}}

	got := EnrichFeedHealth(fh, sources, states, nil, now)
	diag := map[string]SourceDiagnosis{}
	for _, f := range got.Sources {
		diag[f.SourceID] = f.Diagnosis
	}
	want := map[string]SourceDiagnosis{"filtered": DiagnosisFiltered, "admitting": DiagnosisHealthy, "down": DiagnosisOutage, "team": DiagnosisQuiet}
	if !reflect.DeepEqual(diag, want) {
		t.Fatalf("diagnoses = %v, want %v", diag, want)
	}
	if DiagnosisFiltered.IsOutage() {
		t.Error("filtered must not be an outage")
	}
	s := got.Summary
	if s.Filtered != 1 || s.Quiet != 1 || s.Outages != 1 || s.Stale != 0 {
		t.Errorf("summary filtered/quiet/outages/stale = %d/%d/%d/%d, want 1/1/1/0", s.Filtered, s.Quiet, s.Outages, s.Stale)
	}
	wantGate := RelevanceCounts{RulesetVersion: "2", Classified: 14, Accepted: 2, Rejected: 6, Ambiguous: 6}
	if s.NFLGate == nil || *s.NFLGate != wantGate {
		t.Errorf("summary gate = %+v, want %+v", s.NFLGate, wantGate)
	}

	// Export re-projection: no run detail, only the persisted state. The
	// gate counters and the filtered diagnosis come from the state.
	reproj := EnrichFeedHealth(FeedHealth{}, sources, states, nil, now)
	for _, f := range reproj.Sources {
		if f.SourceID == "filtered" {
			if f.Diagnosis != DiagnosisFiltered || f.NFLGate == nil || f.NFLGate.Rejected != 5 {
				t.Errorf("re-projected filtered feed = %s / %+v", f.Diagnosis, f.NFLGate)
			}
		}
	}
	if reproj.Summary.Filtered != 1 || reproj.Summary.NFLGate == nil {
		t.Errorf("re-projected summary = %+v", reproj.Summary)
	}

	// A disabled (rolled back) gated source keeps its row counters but
	// leaves the gate totals.
	off := append([]FeedSource{}, sources...)
	off[0].Enabled = false
	rolled := EnrichFeedHealth(FeedHealth{}, off, states, nil, now)
	if g := rolled.Summary.NFLGate; g == nil || g.Classified != 4 || rolled.Summary.Filtered != 0 {
		t.Errorf("rolled-back summary = filtered %d gate %+v, want 0 and only the 4 persisted for down", rolled.Summary.Filtered, g)
	}

	// No gated feed: no gate summary.
	plain := EnrichFeedHealth(FeedHealth{Sources: []FeedHealthFeed{{SourceID: "team"}}}, sources[3:], states, nil, now)
	if plain.Summary.NFLGate != nil || plain.Summary.Filtered != 0 {
		t.Errorf("ungated summary = %+v", plain.Summary)
	}
}

// TestSourceHealthState_GateCounters (#178): the latest successful fetch's
// gate counters are kept; a 304 or a failure keeps the previous ones; an
// ungated success clears them. The observation copies the run's counters.
func TestSourceHealthState_GateCounters(t *testing.T) {
	p := DefaultSourceHealthPolicy()
	at := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	gate := &RelevanceCounts{RulesetVersion: "2", Classified: 3, Rejected: 3}

	st := SourceHealthState{}.Apply(SourceFetchObservation{SourceID: "m", RunID: "r1", At: at, Outcome: FetchOutcomeOK, Gate: gate}, p)
	if st.LastGate == nil || *st.LastGate != *gate || st.LastGate == gate {
		t.Fatalf("ok fetch must store a copy of the gate counters: %+v", st.LastGate)
	}
	if d := DiagnoseSource(true, &st, p, at); d != DiagnosisFiltered {
		t.Errorf("all-withheld gated source = %s, want filtered", d)
	}
	for _, o := range []FetchOutcome{FetchOutcomeNotModified, FetchOutcomeFailed} {
		next := st.Apply(SourceFetchObservation{SourceID: "m", RunID: "r-" + string(o.recentCode()), At: at, Outcome: o}, p)
		if next.LastGate == nil || *next.LastGate != *gate {
			t.Errorf("outcome %c dropped the gate counters", o.recentCode())
		}
	}
	failed := st.Apply(SourceFetchObservation{SourceID: "m", RunID: "r3", At: at, Outcome: FetchOutcomeFailed, Error: "boom"}, p)
	if d := DiagnoseSource(true, &failed, p, at); d != DiagnosisOutage {
		t.Errorf("failing gated source = %s, want outage (a failure is never filtered)", d)
	}
	cleared := st.Apply(SourceFetchObservation{SourceID: "m", RunID: "r4", At: at, Outcome: FetchOutcomeOK}, p)
	if cleared.LastGate != nil {
		t.Errorf("ungated success must clear the gate counters: %+v", cleared.LastGate)
	}
	admitted := st.Apply(SourceFetchObservation{SourceID: "m", RunID: "r5", At: at, Outcome: FetchOutcomeOK, NewItems: 1,
		Gate: &RelevanceCounts{Classified: 2, Accepted: 1, Rejected: 1}}, p)
	if d := DiagnoseSource(true, &admitted, p, at); d != DiagnosisHealthy {
		t.Errorf("admitting gated source = %s, want healthy", d)
	}

	run := SourceRunStatus{SourceID: "m", Relevance: gate}
	obs := ObservationFromSourceStatus("r6", run, at)
	if obs.Gate == nil || *obs.Gate != *gate || obs.Gate == gate {
		t.Errorf("observation gate = %+v, want a copy of %+v", obs.Gate, gate)
	}
}

// Issue #334: a shadow run reports what production admits under the
// source's policy, while items keep the classifier's own decision.
func TestShadowClassifyPolicy_MatchesProductionAdmission(t *testing.T) {
	c := shadowTestClassifier(t)
	rep := ShadowClassifyPolicy(c, AdmissionNFLDedicated, shadowEntries(), 0, true)
	if rep.Policy != string(AdmissionNFLDedicated) || rep.Classified != 4 {
		t.Fatalf("report = %+v", rep.RelevanceCounts)
	}
	for i, it := range rep.Items {
		res := c.Classify(RelevanceInput{Title: shadowEntries()[i].Title, Summary: shadowEntries()[i].Summary, URL: shadowEntries()[i].URL, Tags: shadowEntries()[i].Categories})
		if it.Decision != res.Decision || it.Admission != AdmissionNFLDedicated.Admit(res) {
			t.Errorf("item %d: decision/admission = %s/%s, want %s/%s", i, it.Decision, it.Admission, res.Decision, AdmissionNFLDedicated.Admit(res))
		}
	}
	// The weak-only entry is withheld strictly but admitted by a dedicated
	// feed; the explicit other-sport entry is withheld by both.
	strict := ShadowClassify(c, shadowEntries(), 0, false)
	if rep.Accepted != strict.Accepted+1 || rep.Rejected != strict.Rejected || rep.Ambiguous != 0 {
		t.Errorf("dedicated %+v vs strict %+v", rep.RelevanceCounts, strict.RelevanceCounts)
	}
}
