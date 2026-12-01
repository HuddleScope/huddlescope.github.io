package domain

import (
	"testing"
	"time"
)

// TestFeedSource_DueForPoll (#175): a source with a poll_interval is due once
// the interval has elapsed since its last attempt; without an interval, or
// never attempted, it is always due.
func TestFeedSource_DueForPoll(t *testing.T) {
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	recent := now.Add(-30 * time.Minute)
	old := now.Add(-time.Hour)
	hourly := FeedSource{ID: "s", PollInterval: time.Hour}

	if due, _ := (FeedSource{ID: "s"}).DueForPoll(&recent, now); !due {
		t.Error("no poll_interval: always due")
	}
	if due, _ := hourly.DueForPoll(nil, now); !due {
		t.Error("never attempted: due")
	}
	if due, next := hourly.DueForPoll(&recent, now); due || !next.Equal(recent.Add(time.Hour)) {
		t.Errorf("attempted 30m ago: due=%v next=%s; want not due until %s", due, next, recent.Add(time.Hour))
	}
	if due, _ := hourly.DueForPoll(&old, now); !due {
		t.Error("interval elapsed exactly: due")
	}
}

func TestFeedSource_ValidatePollFields(t *testing.T) {
	for name, fs := range map[string]FeedSource{
		"negative interval": {PollInterval: -time.Second},
		"negative entries":  {MaxEntries: -1},
	} {
		fs.ID, fs.URL = "s", "https://s.example/rss"
		if err := fs.Validate(); err == nil {
			t.Errorf("%s: expected an error", name)
		}
	}
}

// TestSourceRunStatus_Skipped (#175): a source deferred by its poll interval
// is skipped like one in backoff: not checked, not failed, no health change.
func TestSourceRunStatus_Skipped(t *testing.T) {
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	next := now.Add(time.Hour)
	deferred := SourceRunStatus{SourceID: "s", NextPollAt: &next}
	if !deferred.Skipped() || (SourceRunStatus{SourceID: "s"}).Skipped() {
		t.Fatal("Skipped() must be true only for skipped sources")
	}
	if obs := ObservationFromSourceStatus("r", deferred, now); obs.Outcome != FetchOutcomeSkipped {
		t.Errorf("outcome = %v; want skipped", obs.Outcome)
	}
	run := NewIngestRunFromRecord(RunRecord{Sources: []SourceRunStatus{deferred, {SourceID: "ok"}}}, "test")
	if run.Status != IngestRunOK {
		t.Errorf("run status = %v; a deferred source must not fail or degrade the run", run.Status)
	}
}
