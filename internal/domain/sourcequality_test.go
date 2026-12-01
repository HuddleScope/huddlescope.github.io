package domain

import (
	"errors"
	"strings"
	"testing"
	"time"
)

var sqT0 = time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)

func sqObs(run string, at time.Time, outcome FetchOutcome) SourceFetchObservation {
	return SourceFetchObservation{SourceID: "src", RunID: run, At: at, Outcome: outcome}
}

func TestSourceHealthApply_Success(t *testing.T) {
	p := DefaultSourceHealthPolicy()
	obs := sqObs("r1", sqT0, FetchOutcomeOK)
	obs.NewItems, obs.Malformed, obs.HTTPStatus = 3, 1, 200
	s := SourceHealthState{}.Apply(obs, p)

	if s.SourceID != "src" || s.LastRunID != "r1" || s.Recent != "o" {
		t.Fatalf("unexpected state: %+v", s)
	}
	if s.LastAttemptAt == nil || !s.LastAttemptAt.Equal(sqT0) || s.LastSuccessAt == nil || !s.LastSuccessAt.Equal(sqT0) {
		t.Fatalf("attempt/success timestamps not set: %+v", s)
	}
	if s.LastNewItemsAt == nil || !s.LastNewItemsAt.Equal(sqT0) {
		t.Fatalf("new-items timestamp not set")
	}
	if s.MalformedLast != 1 || s.MalformedTotal != 1 || s.LastHTTPStatus != 200 {
		t.Fatalf("malformed/http not recorded: %+v", s)
	}
}

func TestSourceHealthApply_FailureKeepsLastSuccessAndBacksOff(t *testing.T) {
	p := DefaultSourceHealthPolicy() // backoff after 3, base 1h, max 24h
	s := SourceHealthState{}.Apply(sqObs("r0", sqT0, FetchOutcomeOK), p)
	for i := 1; i <= 3; i++ {
		obs := sqObs("r"+string(rune('0'+i)), sqT0.Add(time.Duration(i)*time.Hour), FetchOutcomeFailed)
		obs.Error, obs.HTTPStatus = "request failed with status 503", 503
		s = s.Apply(obs, p)
	}
	if !s.LastSuccessAt.Equal(sqT0) {
		t.Fatalf("last success must be kept independently of failures, got %v", s.LastSuccessAt)
	}
	if s.ConsecutiveFailures != 3 || s.Recent != "offf" || s.LastError == "" || s.LastHTTPStatus != 503 {
		t.Fatalf("failure bookkeeping wrong: %+v", s)
	}
	if got := s.FailureRate(); got != 0.75 {
		t.Fatalf("failure rate = %v, want 0.75", got)
	}
	wantUntil := sqT0.Add(3 * time.Hour).Add(time.Hour)
	if s.BackoffUntil == nil || !s.BackoffUntil.Equal(wantUntil) {
		t.Fatalf("backoff until = %v, want %v", s.BackoffUntil, wantUntil)
	}
	if !s.InBackoff(wantUntil.Add(-time.Minute)) || s.InBackoff(wantUntil) {
		t.Fatal("InBackoff boundaries wrong")
	}

	// A success clears the failure streak, the error and the backoff.
	s = s.Apply(sqObs("r9", wantUntil, FetchOutcomeOK), p)
	if s.ConsecutiveFailures != 0 || s.BackoffUntil != nil || s.LastError != "" {
		t.Fatalf("success must reset failure state: %+v", s)
	}
}

func TestSourceHealthApply_NotModifiedStreak(t *testing.T) {
	p := DefaultSourceHealthPolicy()
	s := SourceHealthState{}
	for i := 0; i < 3; i++ {
		s = s.Apply(sqObs("n"+string(rune('a'+i)), sqT0.Add(time.Duration(i)*time.Minute), FetchOutcomeNotModified), p)
	}
	if s.ConsecutiveNotModified != 3 || s.Recent != "nnn" || s.LastSuccessAt == nil || s.LastNewItemsAt != nil {
		t.Fatalf("304 streak wrong: %+v", s)
	}
	s = s.Apply(sqObs("ok", sqT0.Add(time.Hour), FetchOutcomeOK), p)
	if s.ConsecutiveNotModified != 0 {
		t.Fatal("a 200 must reset the 304 streak")
	}
	s = s.Apply(sqObs("nm", sqT0.Add(2*time.Hour), FetchOutcomeNotModified), p)
	s = s.Apply(sqObs("f", sqT0.Add(3*time.Hour), FetchOutcomeFailed), p)
	if s.ConsecutiveNotModified != 0 {
		t.Fatal("a failure must reset the 304 streak")
	}
}

func TestSourceHealthApply_IdempotentPerRun(t *testing.T) {
	p := DefaultSourceHealthPolicy()
	obs := sqObs("same", sqT0, FetchOutcomeFailed)
	once := SourceHealthState{}.Apply(obs, p)
	twice := once.Apply(obs, p)
	if twice.ConsecutiveFailures != 1 || twice.Recent != "f" {
		t.Fatalf("re-applying the same run must be a no-op: %+v", twice)
	}
	// An empty run id is never treated as a duplicate.
	anon := sqObs("", sqT0, FetchOutcomeFailed)
	s := SourceHealthState{}.Apply(anon, p).Apply(anon, p)
	if s.ConsecutiveFailures != 2 {
		t.Fatalf("observations without run id must all apply, got %d", s.ConsecutiveFailures)
	}
}

func TestSourceHealthApply_SkippedDoesNotCount(t *testing.T) {
	p := DefaultSourceHealthPolicy()
	s := SourceHealthState{}.Apply(sqObs("r1", sqT0, FetchOutcomeFailed), p)
	s = s.Apply(sqObs("r2", sqT0.Add(time.Hour), FetchOutcomeSkipped), p)
	if s.Recent != "f" || s.ConsecutiveFailures != 1 || !s.LastAttemptAt.Equal(sqT0) || s.LastRunID != "r2" {
		t.Fatalf("a skip must only advance the run id: %+v", s)
	}
}

func TestSourceHealthApply_WindowTrimmed(t *testing.T) {
	p := DefaultSourceHealthPolicy()
	p.Window = 3
	s := SourceHealthState{}
	for i, o := range []FetchOutcome{FetchOutcomeFailed, FetchOutcomeFailed, FetchOutcomeOK, FetchOutcomeOK, FetchOutcomeNotModified} {
		s = s.Apply(sqObs(string(rune('a'+i)), sqT0, o), p)
	}
	if s.Recent != "oon" || s.Attempts() != 3 || s.FailureRate() != 0 {
		t.Fatalf("window = %q (rate %v), want oon", s.Recent, s.FailureRate())
	}
	if (SourceHealthState{}).FailureRate() != 0 {
		t.Fatal("never-attempted failure rate must be 0")
	}
	if appendRecent("", 'o', 0) != "o" {
		t.Fatal("a zero window must keep at least one outcome")
	}
}

func TestSourceHealthPolicy_BackoffDelay(t *testing.T) {
	p := SourceHealthPolicy{BackoffAfter: 2, BackoffBase: 30 * time.Minute, BackoffMax: 3 * time.Hour}
	cases := map[int]time.Duration{0: 0, 1: 0, 2: 30 * time.Minute, 3: time.Hour, 4: 2 * time.Hour, 5: 3 * time.Hour, 50: 3 * time.Hour}
	for failures, want := range cases {
		if got := p.BackoffDelay(failures); got != want {
			t.Errorf("BackoffDelay(%d) = %s, want %s", failures, got, want)
		}
	}
	p.BackoffAfter = 0
	if p.BackoffDelay(100) != 0 {
		t.Error("BackoffAfter=0 must disable backoff")
	}
}

func TestSourceHealthPolicy_Validate(t *testing.T) {
	if err := DefaultSourceHealthPolicy().Validate(); err != nil {
		t.Fatalf("defaults must be valid: %v", err)
	}
	noBackoff := DefaultSourceHealthPolicy()
	noBackoff.BackoffAfter, noBackoff.BackoffBase, noBackoff.BackoffMax = 0, 0, 0
	if err := noBackoff.Validate(); err != nil {
		t.Fatalf("disabled backoff needs no delays: %v", err)
	}
	bad := []func(*SourceHealthPolicy){
		func(p *SourceHealthPolicy) { p.Window = 0 },
		func(p *SourceHealthPolicy) { p.BackoffAfter = -1 },
		func(p *SourceHealthPolicy) { p.BackoffBase = 0 },
		func(p *SourceHealthPolicy) { p.BackoffMax = p.BackoffBase - 1 },
		func(p *SourceHealthPolicy) { p.RepeatedNotModified = 0 },
		func(p *SourceHealthPolicy) { p.QuietAfter = 0 },
	}
	for i, mutate := range bad {
		p := DefaultSourceHealthPolicy()
		mutate(&p)
		if p.Validate() == nil {
			t.Errorf("case %d: invalid policy accepted: %+v", i, p)
		}
	}
}

func TestDiagnoseSource(t *testing.T) {
	p := DefaultSourceHealthPolicy()
	now := sqT0
	ts := func(d time.Duration) *time.Time { v := now.Add(d); return &v }
	base := SourceHealthState{LastAttemptAt: ts(-time.Hour), LastSuccessAt: ts(-time.Hour), LastNewItemsAt: ts(-time.Hour)}

	with := func(f func(*SourceHealthState)) *SourceHealthState { s := base; f(&s); return &s }
	cases := []struct {
		name    string
		enabled bool
		state   *SourceHealthState
		want    SourceDiagnosis
	}{
		{"disabled wins", false, with(func(s *SourceHealthState) { s.ConsecutiveFailures = 5 }), DiagnosisDisabled},
		{"no state", true, nil, DiagnosisUnknown},
		{"never attempted", true, &SourceHealthState{}, DiagnosisUnknown},
		{"backing off", true, with(func(s *SourceHealthState) { s.ConsecutiveFailures = 3; s.BackoffUntil = ts(time.Hour) }), DiagnosisBackingOff},
		{"outage", true, with(func(s *SourceHealthState) { s.ConsecutiveFailures = 1 }), DiagnosisOutage},
		{"expired backoff is still an outage", true, with(func(s *SourceHealthState) { s.ConsecutiveFailures = 3; s.BackoffUntil = ts(-time.Minute) }), DiagnosisOutage},
		{"unchanged", true, with(func(s *SourceHealthState) { s.ConsecutiveNotModified = p.RepeatedNotModified }), DiagnosisUnchanged},
		{"degraded", true, with(func(s *SourceHealthState) { s.MalformedLast = 2 }), DiagnosisDegraded},
		{"quiet: never new items", true, with(func(s *SourceHealthState) { s.LastNewItemsAt = nil }), DiagnosisQuiet},
		{"quiet: old news", true, with(func(s *SourceHealthState) { s.LastNewItemsAt = ts(-p.QuietAfter - time.Minute) }), DiagnosisQuiet},
		{"healthy", true, &base, DiagnosisHealthy},
	}
	for _, c := range cases {
		if got := DiagnoseSource(c.enabled, c.state, p, now); got != c.want {
			t.Errorf("%s: got %s, want %s", c.name, got, c.want)
		}
	}
	if !DiagnosisOutage.IsOutage() || !DiagnosisBackingOff.IsOutage() || DiagnosisQuiet.IsOutage() {
		t.Error("IsOutage must separate outages from lack of news")
	}
}

func TestObservationFromSourceStatus(t *testing.T) {
	checked := sqT0.Add(time.Minute)
	until := sqT0.Add(time.Hour)
	cases := []struct {
		st   SourceRunStatus
		want FetchOutcome
	}{
		{SourceRunStatus{SourceID: "a", CheckedAt: &checked, StoriesCreated: 2}, FetchOutcomeOK},
		{SourceRunStatus{SourceID: "b", NotModified: true}, FetchOutcomeNotModified},
		{SourceRunStatus{SourceID: "c", Errors: []error{errors.New("x"), errors.New("token=abcdefghijklmnopqrstuvwxyz")}}, FetchOutcomeFailed},
		{SourceRunStatus{SourceID: "d", BackoffUntil: &until, Errors: []error{errors.New("ignored")}}, FetchOutcomeSkipped},
	}
	for _, c := range cases {
		obs := ObservationFromSourceStatus("run", c.st, sqT0)
		if obs.Outcome != c.want || obs.RunID != "run" || obs.SourceID != c.st.SourceID {
			t.Errorf("%s: got %+v, want outcome %s", c.st.SourceID, obs, c.want)
		}
	}
	ok := ObservationFromSourceStatus("run", cases[0].st, sqT0)
	if !ok.At.Equal(checked) || ok.NewItems != 2 {
		t.Errorf("CheckedAt/new items not carried: %+v", ok)
	}
	if b := ObservationFromSourceStatus("run", cases[1].st, sqT0); !b.At.Equal(sqT0) {
		t.Errorf("run time must be the fallback timestamp, got %v", b.At)
	}
	failed := ObservationFromSourceStatus("run", cases[2].st, sqT0)
	if !strings.Contains(failed.Error, "[REDACTED]") {
		t.Errorf("the last error must be sanitized, got %q", failed.Error)
	}
}

func TestApplyRunToSourceHealth(t *testing.T) {
	prev := map[string]SourceHealthState{"keep": {SourceID: "keep", Recent: "o"}}
	rec := RunRecord{RunID: "run-1", StartedAt: sqT0, Sources: []SourceRunStatus{
		{SourceID: "a", StoriesCreated: 1},
		{SourceID: "b", Errors: []error{errors.New("boom")}},
	}}
	calls := map[string]int{}
	out := ApplyRunToSourceHealth(prev, rec, func(id string) SourceHealthPolicy {
		calls[id]++
		return DefaultSourceHealthPolicy()
	})
	if len(out) != 3 || out["keep"].Recent != "o" || out["a"].Recent != "o" || out["b"].ConsecutiveFailures != 1 {
		t.Fatalf("unexpected states: %+v", out)
	}
	if calls["a"] != 1 || calls["b"] != 1 {
		t.Fatalf("per-source policy not resolved: %v", calls)
	}
	if _, mutated := prev["a"]; mutated {
		t.Fatal("the input map must not be modified")
	}
	again := ApplyRunToSourceHealth(out, rec, func(string) SourceHealthPolicy { return DefaultSourceHealthPolicy() })
	if again["b"].ConsecutiveFailures != 1 {
		t.Fatal("re-applying the same run must be idempotent")
	}
}

func TestEnrichFeedHealth(t *testing.T) {
	now := sqT0
	ts := func(d time.Duration) *time.Time { v := now.Add(d); return &v }
	sources := []FeedSource{
		{ID: "run-ok", Name: "Run OK", URL: "https://a.example/rss", Enabled: true, Category: "national"},
		{ID: "off", Name: "Off", URL: "https://b.example/rss", Enabled: false},
		{ID: "never", Name: "Never", URL: "https://c.example/rss", Enabled: true},
		{ID: "down", Name: "Down", URL: "https://d.example/rss", Enabled: true},
		{ID: "fresh", Name: "Fresh", URL: "https://e.example/rss", Enabled: true},
		{ID: "quiet", Name: "Quiet", URL: "https://f.example/rss", Enabled: true},
	}
	states := map[string]SourceHealthState{
		"run-ok": {SourceID: "run-ok", LastAttemptAt: ts(0), LastSuccessAt: ts(0), LastNewItemsAt: ts(0), Recent: "fo"},
		"down": {SourceID: "down", LastAttemptAt: ts(-time.Hour), LastSuccessAt: ts(-48 * time.Hour), ConsecutiveFailures: 4,
			Recent: "offff", BackoffUntil: ts(time.Hour), LastHTTPStatus: 503, LastError: "status 503"},
		"fresh": {SourceID: "fresh", LastAttemptAt: ts(-time.Hour), LastSuccessAt: ts(-time.Hour), LastNewItemsAt: ts(-time.Hour), Recent: "o"},
		"quiet": {SourceID: "quiet", LastAttemptAt: ts(-time.Hour), LastSuccessAt: ts(-time.Hour), Recent: "n", ConsecutiveNotModified: 1},
	}
	fh := FeedHealth{
		Version: FeedHealthVersion, GeneratedAt: now.Format(time.RFC3339), RunID: "r",
		Sources: []FeedHealthFeed{
			{SourceID: "orphan", Status: FeedStatusHealthy},
			{SourceID: "run-ok", Status: FeedStatusHealthy, LastChecked: ts(0)},
		},
		Summary: FeedHealthSummary{Processed: 2, Entries: 10, New: 3, Duplicates: 1, Groups: 2},
	}

	got := EnrichFeedHealth(fh, sources, states, nil, now)

	var ids []string
	for _, f := range got.Sources {
		ids = append(ids, f.SourceID)
	}
	if strings.Join(ids, ",") != "run-ok,off,never,down,fresh,quiet,orphan" {
		t.Fatalf("order = %v", ids)
	}
	byID := map[string]FeedHealthFeed{}
	for _, f := range got.Sources {
		byID[f.SourceID] = f
	}
	want := map[string]struct {
		status FeedStatus
		diag   SourceDiagnosis
	}{
		"run-ok": {FeedStatusHealthy, DiagnosisHealthy},
		"off":    {FeedStatusDisabled, DiagnosisDisabled},
		"never":  {FeedStatusNotChecked, DiagnosisUnknown},
		"down":   {FeedStatusFailed, DiagnosisBackingOff},
		"fresh":  {FeedStatusHealthy, DiagnosisHealthy},
		"quiet":  {FeedStatusNoUpdates, DiagnosisQuiet},
		"orphan": {FeedStatusHealthy, DiagnosisUnknown},
	}
	for id, w := range want {
		if byID[id].Status != w.status || byID[id].Diagnosis != w.diag {
			t.Errorf("%s: status %s diag %s, want %s %s", id, byID[id].Status, byID[id].Diagnosis, w.status, w.diag)
		}
	}
	down := byID["down"]
	if down.FailureRate != 0.8 || down.Attempts != 5 || down.ConsecutiveFailures != 4 || down.HTTPStatus != 503 ||
		down.Error != "status 503" || down.BackoffUntil == nil || !down.Stale || !down.LastSucceeded.Equal(*ts(-48 * time.Hour)) {
		t.Errorf("down feed quality fields wrong: %+v", down)
	}
	if byID["run-ok"].Name != "Run OK" || byID["run-ok"].Category != "national" || byID["run-ok"].URL == "" {
		t.Errorf("registry metadata not applied: %+v", byID["run-ok"])
	}
	if byID["quiet"].ConsecutiveNotModified != 1 {
		t.Errorf("304 streak not exported")
	}

	s := got.Summary
	if s.Configured != 7 || s.Enabled != 6 || s.Disabled != 1 || s.Healthy != 3 || s.NoUpdates != 1 || s.Failed != 1 ||
		s.NotChecked != 1 || s.Stale != 1 || s.BackingOff != 1 || s.Quiet != 1 || s.Outages != 0 {
		t.Errorf("summary = %+v", s)
	}
	if s.Processed != 2 || s.Entries != 10 || s.New != 3 || s.Duplicates != 1 || s.Groups != 2 {
		t.Errorf("run counters must be preserved: %+v", s)
	}
	if err := got.Validate(); err != nil {
		t.Errorf("enriched snapshot must validate: %v", err)
	}
}

func TestEnrichFeedHealth_SummaryCountsDiagnoses(t *testing.T) {
	now := sqT0
	ts := func(d time.Duration) *time.Time { v := now.Add(d); return &v }
	sources := []FeedSource{
		{ID: "out", URL: "https://a.example", Enabled: true},
		{ID: "unch", URL: "https://b.example", Enabled: true},
		{ID: "bad", URL: "https://c.example", Enabled: true},
	}
	states := map[string]SourceHealthState{
		"out":  {LastAttemptAt: ts(0), ConsecutiveFailures: 1, Recent: "f"},
		"unch": {LastAttemptAt: ts(0), LastSuccessAt: ts(0), ConsecutiveNotModified: 10, Recent: "n"},
		"bad":  {LastAttemptAt: ts(0), LastSuccessAt: ts(0), LastNewItemsAt: ts(0), MalformedLast: 3, Recent: "o"},
	}
	got := EnrichFeedHealth(FeedHealth{Sources: []FeedHealthFeed{}}, sources, states,
		func(string) SourceHealthPolicy { return DefaultSourceHealthPolicy() }, now)
	if got.Summary.Outages != 1 || got.Summary.Unchanged != 1 || got.Summary.Degraded != 1 {
		t.Fatalf("summary = %+v", got.Summary)
	}
	if got.Sources[2].Status != FeedStatusHealthy || got.Sources[2].MalformedEntries != 3 {
		t.Fatalf("state-derived row wrong: %+v", got.Sources[2])
	}
}

func TestFeedHealthValidate_AcceptsHealthyFeeds(t *testing.T) {
	fh := FeedHealth{Version: FeedHealthVersion, GeneratedAt: sqT0.Format(time.RFC3339), RunID: "r",
		Sources: []FeedHealthFeed{{SourceID: "a", Status: FeedStatusHealthy}}}
	if err := fh.Validate(); err != nil {
		t.Fatalf("a healthy feed must validate: %v", err)
	}
	fh.Sources[0].Status = FeedStatus(42)
	if err := fh.Validate(); err == nil {
		t.Fatal("an out-of-range status must be rejected")
	}
}

func TestFeedHealthContentEqual_QualityFields(t *testing.T) {
	a := FeedHealth{Version: "1", GeneratedAt: "2026-01-01T00:00:00Z", Sources: []FeedHealthFeed{{SourceID: "a"}}}
	b := a
	b.GeneratedAt = "2026-02-01T00:00:00Z"
	b.Sources = []FeedHealthFeed{{SourceID: "a"}}
	if !a.ContentEqual(b) {
		t.Fatal("only generatedAt differs")
	}
	b.Sources[0].Diagnosis = DiagnosisOutage
	if a.ContentEqual(b) {
		t.Fatal("a diagnosis change must be a content change")
	}
}

func TestNewIngestRunFromRecord_SkipsBackedOffSources(t *testing.T) {
	until := sqT0.Add(time.Hour)
	rec := RunRecord{RunID: "r", StartedAt: sqT0, Sources: []SourceRunStatus{
		{SourceID: "ok"},
		{SourceID: "skipped", BackoffUntil: &until},
	}}
	run := NewIngestRunFromRecord(rec, "local")
	if run.SourcesChecked != 1 || run.SourcesSucceeded != 1 || run.Status != IngestRunOK {
		t.Fatalf("a backed-off source must not count as checked: %+v", run)
	}
}
