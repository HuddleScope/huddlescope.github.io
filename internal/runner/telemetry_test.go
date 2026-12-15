package runner

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/HuddleScope/huddlescope.github.io/internal/config"
	"github.com/HuddleScope/huddlescope.github.io/internal/readbudget"
	"github.com/HuddleScope/huddlescope.github.io/internal/usage"
)

// This file covers the telemetry resilience layer of issue #535
// (DB-PERF-07e): the bounded-retry fetch loop, the staleness downgrade and
// the operator-defined fallback for unavailable usage telemetry.

// fakeUsageSource is a programmable usage.UsageSource for the retry tests.
type fakeUsageSource struct {
	name     string
	failures int // first N Fetch calls fail
	snapshot usage.Snapshot
	calls    int
	// staleObservedAt, when set, replaces the snapshot's observed time.
	staleObservedAt time.Time
}

func (f *fakeUsageSource) Name() string { return f.name }

func (f *fakeUsageSource) Fetch(_ context.Context) (usage.Snapshot, error) {
	f.calls++
	if f.calls <= f.failures {
		return usage.Snapshot{}, assertError{msg: "transient failure"}
	}
	snap := f.snapshot
	if !f.staleObservedAt.IsZero() {
		snap.ObservedAt = f.staleObservedAt
		for i := range snap.Metrics {
			snap.Metrics[i].ObservedAt = f.staleObservedAt
		}
	}
	return snap, nil
}

type assertError struct{ msg string }

func (e assertError) Error() string { return e.msg }

func rowsReadSnapshot(observedAt time.Time, value int64) usage.Snapshot {
	return usage.Snapshot{
		Source:     "fake",
		ObservedAt: observedAt,
		Metrics: []usage.Metric{{
			Kind:       usage.MetricRowsRead,
			Value:      value,
			Confidence: usage.ConfidenceObserved,
			Source:     "fake",
			ObservedAt: observedAt,
		}},
	}
}

func TestFetchUsageWithRetries_FreshFirstAttempt(t *testing.T) {
	now := degradationNow
	src := &fakeUsageSource{name: "fake", snapshot: rowsReadSnapshot(now.Add(-10*time.Minute), 1000)}
	snap, stale, err := fetchUsageWithRetries(context.Background(), src, readbudget.Telemetry{Retries: 2, RetryDelay: 0, StaleAfter: time.Hour}, now)
	require.NoError(t, err)
	assert.False(t, stale)
	assert.Equal(t, 1, src.calls, "a fresh first attempt must not retry")
	rows, ok := snap.Metric(usage.MetricRowsRead)
	require.True(t, ok)
	assert.Equal(t, int64(1000), rows.Value)
}

func TestFetchUsageWithRetries_RecoversWithinBoundedRetries(t *testing.T) {
	now := degradationNow
	src := &fakeUsageSource{name: "fake", failures: 2, snapshot: rowsReadSnapshot(now.Add(-10*time.Minute), 2000)}
	snap, stale, err := fetchUsageWithRetries(context.Background(), src, readbudget.Telemetry{Retries: 2, RetryDelay: 0, StaleAfter: time.Hour}, now)
	require.NoError(t, err)
	assert.False(t, stale)
	assert.Equal(t, 3, src.calls, "two failures must consume the bounded retries and succeed")
	rows, _ := snap.Metric(usage.MetricRowsRead)
	assert.Equal(t, int64(2000), rows.Value)
}

func TestFetchUsageWithRetries_AllAttemptsFail(t *testing.T) {
	now := degradationNow
	src := &fakeUsageSource{name: "fake", failures: 10, snapshot: rowsReadSnapshot(now, 0)}
	_, _, err := fetchUsageWithRetries(context.Background(), src, readbudget.Telemetry{Retries: 2, RetryDelay: 0, StaleAfter: time.Hour}, now)
	require.Error(t, err)
	assert.Equal(t, 3, src.calls, "the retry count is bounded: 1 initial + 2 retries")
}

func TestFetchUsageWithRetries_ZeroRetriesSingleAttempt(t *testing.T) {
	now := degradationNow
	src := &fakeUsageSource{name: "fake", failures: 10, snapshot: rowsReadSnapshot(now, 0)}
	_, _, err := fetchUsageWithRetries(context.Background(), src, readbudget.Telemetry{Retries: 0, RetryDelay: time.Hour, StaleAfter: time.Hour}, now)
	require.Error(t, err)
	assert.Equal(t, 1, src.calls, "retries: 0 must mean a single attempt (no sleep)")
}

func TestFetchUsageWithRetries_MissingRowsReadMetric(t *testing.T) {
	now := degradationNow
	snap := usage.Snapshot{Source: "fake", ObservedAt: now} // no metrics at all
	src := &fakeUsageSource{name: "fake", snapshot: snap}
	_, _, err := fetchUsageWithRetries(context.Background(), src, readbudget.Telemetry{Retries: 1, RetryDelay: 0, StaleAfter: time.Hour}, now)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "rows_read")
	assert.Equal(t, 2, src.calls)
}

func TestFetchUsageWithRetries_StaleMetricReported(t *testing.T) {
	now := degradationNow
	// Observed 3h ago with a 1h staleness horizon: stale on every attempt.
	src := &fakeUsageSource{name: "fake", snapshot: rowsReadSnapshot(now.Add(-3*time.Hour), 5000)}
	snap, stale, err := fetchUsageWithRetries(context.Background(), src, readbudget.Telemetry{Retries: 1, RetryDelay: 0, StaleAfter: time.Hour}, now)
	require.NoError(t, err, "stale data is usable data; the fetch itself succeeded")
	assert.True(t, stale)
	assert.Equal(t, 2, src.calls, "a stale metric is retried once (a fresher reading may land)")
	rows, _ := snap.Metric(usage.MetricRowsRead)
	assert.Equal(t, int64(5000), rows.Value, "the stale reading is returned, never zeroed")
}

func TestFetchUsageWithRetries_StaleThenFresh(t *testing.T) {
	now := degradationNow
	src := &fakeUsageSource{
		name:            "fake",
		staleObservedAt: now.Add(-3 * time.Hour),
		snapshot:        rowsReadSnapshot(now.Add(-3*time.Hour), 5000),
	}
	// First attempt stale; simulate an operator updater landing a fresh
	// reading by resetting the observed time before the second attempt.
	tel := readbudget.Telemetry{Retries: 1, RetryDelay: 0, StaleAfter: time.Hour}
	_, stale, err := fetchUsageWithRetries(context.Background(), src, tel, now)
	require.NoError(t, err)
	assert.True(t, stale)

	src.staleObservedAt = now.Add(-5 * time.Minute)
	src.snapshot = rowsReadSnapshot(now.Add(-5*time.Minute), 6000)
	src.calls = 0
	snap, stale, err := fetchUsageWithRetries(context.Background(), src, tel, now)
	require.NoError(t, err)
	assert.False(t, stale)
	rows, _ := snap.Metric(usage.MetricRowsRead)
	assert.Equal(t, int64(6000), rows.Value)
}

func TestFetchUsageWithRetries_StaleWinsOverLaterFetchError(t *testing.T) {
	now := degradationNow
	// Attempt 1 returns a stale reading; attempt 2 fails. The cycle still
	// has usable (stale) data, so the stale reading wins over the error.
	src := &staleThenErrorSource{stale: rowsReadSnapshot(now.Add(-3*time.Hour), 7000)}
	snap, stale, err := fetchUsageWithRetries(context.Background(), src, readbudget.Telemetry{Retries: 1, RetryDelay: 0, StaleAfter: time.Hour}, now)
	require.NoError(t, err)
	assert.True(t, stale)
	rows, _ := snap.Metric(usage.MetricRowsRead)
	assert.Equal(t, int64(7000), rows.Value)
}

// staleThenErrorSource returns a stale reading on the first call and fails
// every call afterwards.
type staleThenErrorSource struct{ stale usage.Snapshot }

func (s *staleThenErrorSource) Name() string { return "stale-then-error" }

func (s *staleThenErrorSource) Fetch(_ context.Context) (usage.Snapshot, error) {
	if s.stale.ObservedAt.IsZero() {
		return usage.Snapshot{}, assertError{msg: "unreachable"}
	}
	out := s.stale
	s.stale = usage.Snapshot{} // subsequent calls fail
	return out, nil
}

func TestBudgetUnavailable_FallbackMapping(t *testing.T) {
	r := &Runner{err: discardWriter{}}
	cause := assertError{msg: "boom"}
	t.Run("warn keeps the error", func(t *testing.T) {
		cfg := config.Config{}
		cfg.ReadBudget = readbudget.Policy{Enabled: true, Telemetry: readbudget.Telemetry{OnUnavailable: readbudget.TelemetryFallbackWarn}}
		eval, err := r.budgetUnavailable(cfg, cause)
		require.Error(t, err)
		assert.False(t, eval.Unavailable)
		assert.False(t, eval.Decision.Active)
	})
	t.Run("empty fallback defaults to warn", func(t *testing.T) {
		cfg := config.Config{}
		cfg.ReadBudget = readbudget.Policy{Enabled: true}
		eval, err := r.budgetUnavailable(cfg, cause)
		require.Error(t, err)
		assert.False(t, eval.Unavailable)
	})
	t.Run("defer folds into the decision surface", func(t *testing.T) {
		cfg := config.Config{}
		cfg.ReadBudget = readbudget.Policy{Enabled: true, Telemetry: readbudget.Telemetry{OnUnavailable: readbudget.TelemetryFallbackDefer}}
		eval, err := r.budgetUnavailable(cfg, cause)
		require.NoError(t, err)
		assert.True(t, eval.Unavailable)
		assert.True(t, eval.Decision.Active)
		assert.True(t, eval.Decision.Defer)
		assert.False(t, eval.Decision.Skip)
		assert.Equal(t, readbudget.DegradationReasonTelemetryUnavailable, eval.Decision.Reason)
	})
	t.Run("skip folds into the decision surface", func(t *testing.T) {
		cfg := config.Config{}
		cfg.ReadBudget = readbudget.Policy{Enabled: true, Telemetry: readbudget.Telemetry{OnUnavailable: readbudget.TelemetryFallbackSkip}}
		eval, err := r.budgetUnavailable(cfg, cause)
		require.NoError(t, err)
		assert.True(t, eval.Unavailable)
		assert.True(t, eval.Decision.Active)
		assert.True(t, eval.Decision.Skip)
		assert.False(t, eval.Decision.Defer)
		assert.Equal(t, readbudget.DegradationReasonTelemetryUnavailable, eval.Decision.Reason)
	})
}

// discardWriter swallows output for unit tests that only inspect return
// values.
type discardWriter struct{}

func (discardWriter) Write(p []byte) (int, error) { return len(p), nil }
