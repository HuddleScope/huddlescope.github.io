package runner

// Quota-stress simulation suite (issue #535 / DB-PERF-07e).
//
// The tests exercise the whole DB-PERF-07 chain (#531 usage sources,
// #532 budgets, #533 alerts, #534 degradation) under simulated quota
// stress, pinning the contract of the telemetry resilience layer:
//   - AC-1: stale, failed or missing usage telemetry is handled without
//     ever treating unknown usage as zero — bounded retries, a visible
//     warning and the operator-defined fallback (warn/defer/skip).
//   - AC-2: simulated high burn, stale provider access, missing
//     permissions, a billing-window reset and a failing primary source
//     preserve the last-known-good site and report accurate health.
//   - AC-3: budget recovery restores the normal cadence automatically
//     (nothing is sticky; the decision is recomputed from live telemetry).
//
// The post-hotfix usage/cadence report itself lives in
// docs/db-perf-07e-telemetry-resilience.md (operational artifact, never
// simulated numbers are presented as observed ones).

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/HuddleScope/huddlescope.github.io/internal/adapters/publish"
	"github.com/HuddleScope/huddlescope.github.io/internal/adapters/rss"
	"github.com/HuddleScope/huddlescope.github.io/internal/adapters/storage"
	"github.com/HuddleScope/huddlescope.github.io/internal/application"
	"github.com/HuddleScope/huddlescope.github.io/internal/config"
	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
	"github.com/HuddleScope/huddlescope.github.io/internal/readbudget"
)

// stressUsagePath is the stable usage-file path for the simulation tests
// (writeUsageFile mints a fresh temp dir per call, which the multi-cycle
// scenarios cannot use).
func stressUsagePath(t *testing.T) string {
	t.Helper()
	return filepath.Join(t.TempDir(), "usage.json")
}

// writeUsageAt writes an operator-provided usage snapshot at a fixed path
// so consecutive cycles of one simulation can observe changing telemetry.
func writeUsageAt(t *testing.T, path string, observedAt time.Time, rowsRead int64) {
	t.Helper()
	body, err := json.Marshal(map[string]any{
		"observed_at": observedAt.Format(time.RFC3339),
		"rows_read":   rowsRead,
	})
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(path, body, 0o600))
}

// stressConfig builds a budget-enabled config with degradation on and the
// telemetry knobs the scenario sets explicitly. The usage file path is the
// stable stress path and the heartbeat file is captured for health
// assertions.
func stressConfig(t *testing.T, usagePath string) (config.Config, string) {
	t.Helper()
	cfg := leagueTestConfig(t)
	p := budgetTestPolicy()
	p.Degradation = readbudget.Degradation{Enabled: true, DeferFraction: 0.90, SkipWhenExhausted: true}
	cfg.ReadBudget = p
	cfg.UsageOperatorFile = usagePath
	cfg.BudgetAlertFile = filepath.Join(t.TempDir(), "budget-alerts.json")
	heartbeatPath := filepath.Join(t.TempDir(), "heartbeat.json")
	cfg.HeartbeatFile = heartbeatPath
	return cfg, heartbeatPath
}

// readHeartbeat parses the published heartbeat file (accurate-health
// assertions: status, publish time and the budget section).
func readHeartbeat(t *testing.T, path string) domain.Heartbeat {
	t.Helper()
	raw, err := os.ReadFile(path)
	require.NoError(t, err, "the heartbeat file must exist after a budget-evaluated cycle")
	var hb domain.Heartbeat
	require.NoError(t, json.Unmarshal(raw, &hb))
	return hb
}

// failingFetcher fails every fetch: the simulated primary-source failure.
type failingFetcher struct {
	id    string
	calls map[string]int
}

func (f failingFetcher) Fetch(context.Context, string) ([]domain.FeedEntry, error) {
	// Issue #581: ingest fetches run through a bounded pool.
	fetchCallMu.Lock()
	f.calls[f.id]++
	fetchCallMu.Unlock()
	return nil, errors.New("simulated primary source failure")
}

// failingRunner wires a runner whose fetches always fail (the primary
// source is unreachable). Everything else mirrors degradationRunner.
func failingRunner(cfg config.Config, repo domain.IngestRunRepository, calls map[string]int, out, errOut *bytes.Buffer) *Runner {
	return NewRunner(
		WithOutput(out),
		WithErrorOutput(errOut),
		WithLoadConfig(func(string, config.Overrides) (config.Config, error) { return cfg, nil }),
		WithNewRepository(func(config.StorageConfig) (domain.Repository, error) { return storage.NewMemoryRepository(), nil }),
		WithNewIngestRunRepo(func(config.StorageConfig) (domain.IngestRunRepository, error) { return repo, nil }),
		WithNewApp(func(opts []application.Option) *application.Application { return application.New(opts...) }),
		WithNewPublisher(func() *publish.LogPublisher { return publish.NewLogPublisher() }),
		WithNewFetcher(func(src domain.FeedSource, _ ...rss.Option) domain.FeedFetcher {
			return failingFetcher{id: src.ID, calls: calls}
		}),
		WithNow(func() time.Time { return degradationNow }),
	)
}

// TestQuotaStress_MissingTelemetry_NeverTreatedAsZero (issue #535 AC-1):
// with no usable telemetry and the default "warn" fallback the cycle still
// runs, the outage is visible as a warning, no budget numbers are invented
// (unknown is never zero) and the heartbeat carries no budget section.
func TestQuotaStress_MissingTelemetry_NeverTreatedAsZero(t *testing.T) {
	usagePath := stressUsagePath(t) // deliberately never written
	cfg, heartbeatPath := stressConfig(t, usagePath)
	cfg.ReadBudget.Telemetry = readbudget.Telemetry{Retries: 2, RetryDelay: 0, StaleAfter: time.Hour}

	repo := storage.NewMemoryIngestRunRepository()
	calls := map[string]int{}
	var out, errOut bytes.Buffer
	res := degradationRunner(cfg, repo, calls, &out, &errOut).RunIngestLeagues(context.Background(), "backup", 75*time.Minute, false, nil)

	require.NoError(t, res.Error)
	assert.Equal(t, 0, res.ExitCode, "a telemetry outage must not fail the cycle under the warn fallback")
	assert.NotEqual(t, "skipped: budget", res.Summary)
	assert.NotEmpty(t, calls, "the cycle must still fetch (cadence preserved)")

	// The outage is visible, and no budget number is fabricated.
	assert.Contains(t, errOut.String(), "Warning: read-consumption budget:")
	assert.NotContains(t, errOut.String(), "consumed=0")
	assert.NotContains(t, errOut.String(), "consumed=0 of")

	// The heartbeat carries no budget section at all: unknown usage is
	// never reported as a zero reading.
	hb := readHeartbeat(t, heartbeatPath)
	assert.Nil(t, hb.Budget, "an unavailable metric must not produce a zero-valued budget section")
	assert.Equal(t, domain.HeartbeatStatusOK, hb.Status)
}

// TestQuotaStress_PermissionDenied_SkipFallbackPreservesLastGood
// (issue #535 AC-1/AC-2): a usage file that cannot be read (permission
// denied) exhausts the bounded retries harmlessly and — with
// on_unavailable: skip — the cycle is skipped as skipped_budget while the
// last-known-good site (heartbeat, last success) stays untouched.
func TestQuotaStress_PermissionDenied_SkipFallbackPreservesLastGood(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("permission-denied simulation requires a non-root user")
	}
	usagePath := stressUsagePath(t)
	writeUsageAt(t, usagePath, degradationNow.Add(-30*time.Minute), 10_000_000)

	cfg, heartbeatPath := stressConfig(t, usagePath)
	cfg.ReadBudget.Telemetry = readbudget.Telemetry{Retries: 1, RetryDelay: 0, StaleAfter: 0, OnUnavailable: readbudget.TelemetryFallbackSkip}

	repo := storage.NewMemoryIngestRunRepository()
	calls := map[string]int{}

	// Cycle 1: healthy telemetry -> normal run, last-known-good established.
	var out1, err1 bytes.Buffer
	r := degradationRunner(cfg, repo, calls, &out1, &err1)
	r.now = func() time.Time { return degradationNow }
	res := r.RunIngestLeagues(context.Background(), "backup", 75*time.Minute, false, nil)
	require.NoError(t, res.Error)
	require.NotEqual(t, "skipped: budget", res.Summary)
	good, ok, err := repo.LastSuccess(context.Background())
	require.NoError(t, err)
	require.True(t, ok)
	heartbeatBefore := readHeartbeat(t, heartbeatPath)

	// The operator's telemetry updater loses read permission on the file.
	require.NoError(t, os.Chmod(usagePath, 0o000))

	// Cycle 2 (past the freshness horizon so the skip is driven by the
	// budget pre-check, not by freshness): skipped, no fetch, no state
	// regression.
	var out2, err2 bytes.Buffer
	r.out, r.err = &out2, &err2
	r.now = func() time.Time { return degradationNow.Add(80 * time.Minute) }
	res = r.RunIngestLeagues(context.Background(), "backup", 75*time.Minute, false, nil)

	require.NoError(t, res.Error)
	assert.Equal(t, "skipped: budget", res.Summary)
	assert.Contains(t, out2.String(), "usage telemetry unavailable after bounded retries")
	assert.Contains(t, out2.String(), "last-known-good site preserved")
	assert.NotContains(t, err2.String(), "consumed=0", "unknown usage is never treated as zero")

	// No fetch happened: the skip precedes any story read.
	assert.Equal(t, calls["nfl"], 0, "a telemetry-skipped cycle must not fetch")

	// Health stays accurate: the last success is still the healthy run and
	// the heartbeat is untouched (a skipped cycle publishes nothing).
	after, ok, err := repo.LastSuccess(context.Background())
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, good.RunID, after.RunID, "the last-known-good run must survive a telemetry outage")
	hb := readHeartbeat(t, heartbeatPath)
	assert.Equal(t, heartbeatBefore.PublishedAt, hb.PublishedAt, "a skipped cycle must not touch the heartbeat")
	assert.NotNil(t, hb.PublishedAt)

	// The run itself is recorded as a budget skip (distinguishable from a
	// successful ingest), never as a success.
	last, ok, err := repo.LastAttempt(context.Background())
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, domain.IngestRunSkippedBudget, last.Status)
	assert.False(t, last.IsSuccess())
}

// TestQuotaStress_MissingRowsReadMetric_DeferFallback (issue #535 AC-1/
// AC-2): a snapshot without a usable rows_read metric is an unavailable
// metric, not zero. With on_unavailable: defer the ingest cycle runs but
// reports telemetry degradation, and the export path defers media while
// still building the essential snapshot artifact (last-known-good).
func TestQuotaStress_MissingRowsReadMetric_DeferFallback(t *testing.T) {
	usagePath := stressUsagePath(t)
	// Valid operator file, but no rows_read field: the metric is missing.
	body := []byte(`{"observed_at":"` + degradationNow.Add(-30*time.Minute).Format(time.RFC3339) + `"}`)
	require.NoError(t, os.WriteFile(usagePath, body, 0o600))

	cfg, heartbeatPath := stressConfig(t, usagePath)
	cfg.ReadBudget.Telemetry = readbudget.Telemetry{Retries: 1, RetryDelay: 0, StaleAfter: time.Hour, OnUnavailable: readbudget.TelemetryFallbackDefer}

	repo := storage.NewMemoryIngestRunRepository()
	calls := map[string]int{}
	var out, errOut bytes.Buffer
	res := degradationRunner(cfg, repo, calls, &out, &errOut).RunIngestLeagues(context.Background(), "backup", 75*time.Minute, false, nil)

	require.NoError(t, res.Error)
	assert.Equal(t, 0, res.ExitCode)
	assert.NotEqual(t, "skipped: budget", res.Summary, "defer does not skip the cycle")
	assert.NotEmpty(t, calls)

	// The degradation is visible with the stable reason.
	assert.Contains(t, errOut.String(), "budget degradation: active (telemetry_unavailable)")
	assert.NotContains(t, errOut.String(), "consumed=0")

	// The heartbeat carries no budget section while the metric is
	// unavailable: there are no numbers to report, and inventing zeros would
	// be a lie. The degradation marker lives in the run log; the heartbeat
	// keeps the last real budget data (none exists yet here).
	hb := readHeartbeat(t, heartbeatPath)
	assert.Nil(t, hb.Budget, "an unavailable metric must not fabricate a budget section")

	// Export path: media deferred, essential artifact still built.
	exportCfg, _ := stressConfig(t, usagePath)
	exportCfg.ReadBudget.Telemetry = cfg.ReadBudget.Telemetry
	exportCfg.Media = domain.DefaultMediaPolicy()
	er := exportTestRunner(t, exportCfg, &exportFakeIngestRunRepo{})
	er.now = func() time.Time { return degradationNow }
	exportErr := &bytes.Buffer{}
	er.err = exportErr
	result := er.RunExportWithMedia(context.Background(), false, exportCfg.DataDir, exportCfg.DataFile,
		MediaOptions{Dir: filepath.Join(t.TempDir(), "media")}, "")
	require.NoError(t, result.Error)
	assert.Equal(t, readbudget.DegradationReasonTelemetryUnavailable, result.BudgetDegraded)
	assert.False(t, result.Media.Enabled, "media preparation must be deferred while telemetry is unavailable")
	assert.FileExists(t, filepath.Join(exportCfg.DataDir, exportCfg.DataFile), "the last-known-good artifact must still be built")
	assert.Contains(t, exportErr.String(), "media preparation deferred (telemetry_unavailable)")
}

// TestQuotaStress_StaleTelemetry_WarnsAndKeepsUsingReading (issue #535
// AC-1): stale data is real data, just old. The metric is retried (a
// fresher reading may land), a visible warning fires, the budget math keeps
// using the last known reading with honest stale provenance — and a stale
// metric never triggers the unavailable fallback, even under on_unavailable:
// skip (being overly aggressive about stale data would itself be a bug).
func TestQuotaStress_StaleTelemetry_WarnsAndKeepsUsingReading(t *testing.T) {
	usagePath := stressUsagePath(t)
	writeUsageAt(t, usagePath, degradationNow.Add(-3*time.Hour), 50_000_000) // 3h old

	t.Run("warn fallback", func(t *testing.T) {
		cfg, heartbeatPath := stressConfig(t, usagePath)
		cfg.ReadBudget.Telemetry = readbudget.Telemetry{Retries: 1, RetryDelay: 0, StaleAfter: time.Hour, OnUnavailable: readbudget.TelemetryFallbackWarn}

		repo := storage.NewMemoryIngestRunRepository()
		calls := map[string]int{}
		var out, errOut bytes.Buffer
		res := degradationRunner(cfg, repo, calls, &out, &errOut).RunIngestLeagues(context.Background(), "backup", 75*time.Minute, false, nil)

		require.NoError(t, res.Error)
		assert.NotEqual(t, "skipped: budget", res.Summary)
		assert.NotEmpty(t, calls)
		assert.Contains(t, errOut.String(), "Warning: usage metric is stale")
		assert.Contains(t, errOut.String(), "budget math uses the last known reading")

		hb := readHeartbeat(t, heartbeatPath)
		require.NotNil(t, hb.Budget, "stale data is usable: the budget section stays")
		assert.Equal(t, int64(50_000_000), hb.Budget.Consumed, "the last known reading, never zero")
		assert.Equal(t, "stale", hb.Budget.MetricConfidence, "honest provenance: stale, not observed")
	})

	t.Run("stale does not trigger the skip fallback", func(t *testing.T) {
		cfg, heartbeatPath := stressConfig(t, usagePath)
		cfg.ReadBudget.Telemetry = readbudget.Telemetry{Retries: 0, RetryDelay: 0, StaleAfter: time.Hour, OnUnavailable: readbudget.TelemetryFallbackSkip}

		repo := storage.NewMemoryIngestRunRepository()
		calls := map[string]int{}
		var out, errOut bytes.Buffer
		res := degradationRunner(cfg, repo, calls, &out, &errOut).RunIngestLeagues(context.Background(), "backup", 75*time.Minute, false, nil)

		require.NoError(t, res.Error)
		assert.NotEqual(t, "skipped: budget", res.Summary, "a stale metric is not an unavailable metric")
		assert.NotEmpty(t, calls)
		hb := readHeartbeat(t, heartbeatPath)
		require.NotNil(t, hb.Budget)
		assert.Equal(t, "stale", hb.Budget.MetricConfidence)
	})
}

// TestQuotaStress_HighBurnArc (issue #535 AC-2/AC-3) simulates the full
// quota-stress arc on one runner, one alert state and one usage file:
//
//	cycle 1  40M consumed, no previous observation -> no invented rate
//	cycle 2  +0.5M in 30 min (partial-day spike)  -> no rate: partial-day
//	         observations must not drive schedule decisions
//	cycle 3  +5.5M in 2h (sustained burn 66M/day) -> projection exhausts
//	         before reset -> exhaustion alert (early warning) + media-grade
//	         deferral, cadence continues
//	cycle 4  95M consumed (allowance 90M)         -> exhausted -> skip; the
//	         exhaustion alert already fired in cycle 3 (once per window)
//	cycle 5  operator corrects the reading to 10M -> normal cadence resumes
//
// The last-known-good site is preserved at every constrained step and the
// heartbeat reports the degradation accurately.
func TestQuotaStress_HighBurnArc(t *testing.T) {
	usagePath := stressUsagePath(t)
	cfg, heartbeatPath := stressConfig(t, usagePath)
	cfg.ReadBudget.Telemetry = readbudget.Telemetry{Retries: 0, RetryDelay: 0, StaleAfter: 0}

	repo := storage.NewMemoryIngestRunRepository()
	calls := map[string]int{}
	var out, errOut bytes.Buffer
	r := degradationRunner(cfg, repo, calls, &out, &errOut)

	t0 := degradationNow // Dec 20 12:00 UTC, inside the Dec 2026 window

	// Cycle 1: first observation. No previous state -> no burn rate and no
	// invented projection.
	writeUsageAt(t, usagePath, t0.Add(-30*time.Minute), 40_000_000)
	r.now = func() time.Time { return t0 }
	var out1, err1 bytes.Buffer
	r.out, r.err = &out1, &err1
	res := r.RunIngestLeagues(context.Background(), "backup", 75*time.Minute, false, nil)
	require.NoError(t, res.Error)
	require.NotEqual(t, "skipped: budget", res.Summary)
	assert.NotEmpty(t, calls)
	assert.NotContains(t, err1.String(), "budget degradation")

	// Cycle 2: partial-day spike. +500K reads in 30 minutes would
	// extrapolate to ~24M reads/day if short spans were trusted; the
	// minimum-span guard keeps the rate at zero and the cadence intact.
	// (now advances past the 75m freshness horizon so the cycle actually
	// runs; the burn span is measured between observations, not "now".)
	writeUsageAt(t, usagePath, t0, 40_500_000)
	r.now = func() time.Time { return t0.Add(80 * time.Minute) }
	var out2, err2 bytes.Buffer
	r.out, r.err = &out2, &err2
	res = r.RunIngestLeagues(context.Background(), "backup", 75*time.Minute, false, nil)
	require.NoError(t, res.Error)
	assert.NotEqual(t, "skipped: budget", res.Summary, "a partial-day observation must not drive schedule decisions")
	assert.NotContains(t, err2.String(), "budget degradation")
	hb := readHeartbeat(t, heartbeatPath)
	require.NotNil(t, hb.Budget)
	assert.Equal(t, float64(0), hb.Budget.BurnPerDay, "no rate may be extrapolated from a 30-minute span")

	// Cycle 3: sustained burn. +5.5M reads over 2h = 66M reads/day; the
	// remaining allowance exhausts far before the reset -> deferral
	// (tight_budget), the cycle still runs. now must also clear cycle 2's
	// success by the freshness horizon.
	writeUsageAt(t, usagePath, t0.Add(2*time.Hour), 46_000_000)
	r.now = func() time.Time { return t0.Add(3*time.Hour + 15*time.Minute) }
	var out3, err3 bytes.Buffer
	r.out, r.err = &out3, &err3
	res = r.RunIngestLeagues(context.Background(), "backup", 75*time.Minute, false, nil)
	require.NoError(t, res.Error)
	assert.NotEqual(t, "skipped: budget", res.Summary, "projection-driven deferral is not a skip")
	assert.Contains(t, err3.String(), "budget degradation: active (tight_budget)")
	// The exhaustion alert fires here — the moment the projection shows the
	// allowance will run out before the reset — not only when the allowance
	// is actually spent in cycle 4. The run log carries the real burn rate.
	assert.Contains(t, err3.String(), "budget alert [exhaustion")
	assert.Contains(t, err3.String(), "burn=66000000/day")
	hb = readHeartbeat(t, heartbeatPath)
	require.NotNil(t, hb.Budget)
	assert.True(t, hb.Budget.Degraded)
	assert.Equal(t, readbudget.DegradationReasonTightBudget, hb.Budget.DegradationReason)
	assert.Greater(t, hb.Budget.BurnPerDay, float64(0), "a 2h span is above the minimum burn span")
	assert.Greater(t, hb.Budget.Projection, hb.Budget.Consumed, "the projection must extend past the consumed total")
	goodRun, ok, err := repo.LastSuccess(context.Background())
	require.NoError(t, err)
	require.True(t, ok, "a deferred-but-run cycle is still a success")

	// Cycle 4: the allowance is exhausted (95M of a 90M allowance). The
	// cycle is skipped before any fetch; the level alert escalates to
	// critical, the exhaustion alert stays deduplicated (it already fired in
	// cycle 3, once per window) and the last-known-good site is preserved.
	writeUsageAt(t, usagePath, t0.Add(3*time.Hour), 95_000_000)
	r.now = func() time.Time { return t0.Add(4*time.Hour + 30*time.Minute) }
	var out4, err4 bytes.Buffer
	r.out, r.err = &out4, &err4
	fetchesBefore := totalCalls(calls)
	res = r.RunIngestLeagues(context.Background(), "backup", 75*time.Minute, false, nil)
	require.NoError(t, res.Error)
	assert.Equal(t, "skipped: budget", res.Summary)
	assert.Contains(t, err4.String(), "budget alert [level/critical")
	assert.NotContains(t, err4.String(), "budget alert [exhaustion", "the exhaustion alert fires once per window (cycle 3)")
	assert.Equal(t, fetchesBefore, totalCalls(calls), "an exhausted cycle must not fetch")
	last, ok, err := repo.LastAttempt(context.Background())
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, domain.IngestRunSkippedBudget, last.Status)
	afterGood, ok, err := repo.LastSuccess(context.Background())
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, goodRun.RunID, afterGood.RunID, "the last-known-good run survives exhaustion")

	// Cycle 5: budget recovery. The operator corrects the reading (the
	// window total cannot drop on its own — the correction is explicit);
	// the negative delta yields no burn rate and the normal cadence
	// resumes automatically. Nothing was sticky.
	writeUsageAt(t, usagePath, t0.Add(3*time.Hour+10*time.Minute), 10_000_000)
	r.now = func() time.Time { return t0.Add(5*time.Hour + 45*time.Minute) }
	var out5, err5 bytes.Buffer
	r.out, r.err = &out5, &err5
	res = r.RunIngestLeagues(context.Background(), "backup", 75*time.Minute, false, nil)
	require.NoError(t, res.Error)
	assert.NotEqual(t, "skipped: budget", res.Summary, "normal cadence must resume after recovery")
	assert.NotEmpty(t, calls)
	hb = readHeartbeat(t, heartbeatPath)
	require.NotNil(t, hb.Budget)
	assert.False(t, hb.Budget.Degraded, "recovery clears the degradation marker")
	assert.Empty(t, hb.Budget.DegradationReason)
}

// totalCalls sums the per-source fetch counters.
func totalCalls(calls map[string]int) int {
	total := 0
	for _, n := range calls {
		total += n
	}
	return total
}

// TestQuotaStress_WindowReset_RearmsAlerts (issue #535 AC-2): a billing-
// window reset re-arms the deduplicated alerts. The same consumption level
// warns once per window — not once per cycle, and not once ever.
//
// Every cycle runs under the runner's injected clock, and since issue #584
// the run record — finished_at included — is stamped on that clock too.
// The cadence therefore has to be stated explicitly: cycle 3 sits 3h after
// degradationNow, which is 100 minutes past cycle 2's completion (13:20),
// so the backup freshness gate (75-minute threshold) legitimately lets it
// run and the budget surfaces render. Under a coherent clock a cycle 2h
// after degradationNow would be "skipped: fresh" — the run history used to
// hide that behind wall-clock finished_at stamps.
func TestQuotaStress_WindowReset_RearmsAlerts(t *testing.T) {
	usagePath := stressUsagePath(t)
	cfg, _ := stressConfig(t, usagePath)
	cfg.ReadBudget.Degradation = readbudget.Degradation{} // alerts only: no degradation decisions
	cfg.ReadBudget.Telemetry = readbudget.Telemetry{Retries: 0, RetryDelay: 0, StaleAfter: 0}
	writeUsageAt(t, usagePath, degradationNow.Add(-30*time.Minute), 65_000_000) // 65% of quota -> warn level

	repo := storage.NewMemoryIngestRunRepository()
	calls := map[string]int{}

	// Cycle 1 (window Dec 1 .. Jan 1): the warn level alert fires once.
	var out1, err1 bytes.Buffer
	r := degradationRunner(cfg, repo, calls, &out1, &err1)
	r.now = func() time.Time { return degradationNow }
	res := r.RunIngestLeagues(context.Background(), "backup", 75*time.Minute, false, nil)
	require.NoError(t, res.Error)
	assert.Contains(t, err1.String(), "budget alert [level/warn]")

	// Cycle 2 (same window, same level): deduplicated, no repeat.
	writeUsageAt(t, usagePath, degradationNow.Add(50*time.Minute), 65_000_000)
	var out2, err2 bytes.Buffer
	r.out, r.err = &out2, &err2
	r.now = func() time.Time { return degradationNow.Add(80 * time.Minute) }
	res = r.RunIngestLeagues(context.Background(), "backup", 75*time.Minute, false, nil)
	require.NoError(t, res.Error)
	assert.NotEqual(t, "skipped: budget", res.Summary)
	assert.NotContains(t, err2.String(), "budget alert [level/warn]", "the level alert must not repeat within one window")

	// Cycle 3 (injected clock Dec 20 15:00 — 100 minutes past cycle 2's
	// completion, so the freshness gate lets it run): the billing window
	// rolls over (new window_start). The alert state is window-scoped, so
	// the same level warns again in the new window — the reset is visible,
	// not silent.
	cfg.ReadBudget.WindowStart = time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC)
	writeUsageAt(t, usagePath, degradationNow.Add(3*time.Hour), 65_000_000)
	var out3, err3 bytes.Buffer
	r = degradationRunner(cfg, repo, calls, &out3, &err3) // fresh runner, shared state file
	r.now = func() time.Time { return degradationNow.Add(3 * time.Hour) }
	res = r.RunIngestLeagues(context.Background(), "backup", 75*time.Minute, false, nil)
	require.NoError(t, res.Error)
	assert.Contains(t, err3.String(), "budget alert [level/warn]", "a window reset must re-arm the alerts")
}

// TestQuotaStress_PrimaryFailure_KeepsLastGoodTruthful (issue #535 AC-2):
// a failing primary source (every fetch errors) is reported honestly — the
// heartbeat never claims a clean refresh, the failure is visible, budget
// telemetry keeps carrying the real reading (never zero, never fabricated)
// and a budget skip afterwards does not paper over the failure.
func TestQuotaStress_PrimaryFailure_KeepsLastGoodTruthful(t *testing.T) {
	usagePath := stressUsagePath(t)
	cfg, heartbeatPath := stressConfig(t, usagePath)
	cfg.ReadBudget.Telemetry = readbudget.Telemetry{Retries: 0, RetryDelay: 0, StaleAfter: 0}
	writeUsageAt(t, usagePath, degradationNow.Add(-30*time.Minute), 10_000_000)

	repo := storage.NewMemoryIngestRunRepository()
	calls := map[string]int{}

	// Cycle 1: healthy run establishes the baseline heartbeat.
	var out1, err1 bytes.Buffer
	r := degradationRunner(cfg, repo, calls, &out1, &err1)
	r.now = func() time.Time { return degradationNow }
	res := r.RunIngestLeagues(context.Background(), "backup", 75*time.Minute, false, nil)
	require.NoError(t, res.Error)
	require.NotEqual(t, "skipped: budget", res.Summary)
	_, ok, err := repo.LastSuccess(context.Background())
	require.NoError(t, err)
	require.True(t, ok)

	// Cycle 2 (past the freshness horizon): the primary source fails for
	// every source. The run is recorded honestly: sources failed, the run
	// is not a clean refresh. (The repository contract classes a committed
	// run with source errors as partial — non-fatal — so the exit code
	// stays 0; the failure is visible in the run record and heartbeat.)
	var out2, err2 bytes.Buffer
	rf := failingRunner(cfg, repo, calls, &out2, &err2)
	rf.now = func() time.Time { return degradationNow.Add(80 * time.Minute) }
	res = rf.RunIngestLeagues(context.Background(), "backup", 75*time.Minute, false, nil)
	require.NoError(t, res.Error)
	assert.Equal(t, 0, res.ExitCode, "a source-failing run is recorded as partial, not fatal")
	assert.Contains(t, res.Summary, "simulated primary source failure", "the failure is visible in the run summary")

	// The attempt is recorded and the heartbeat is honest about it: not a
	// clean ok, and the failed sources are listed.
	last, ok, err := repo.LastAttempt(context.Background())
	require.NoError(t, err)
	require.True(t, ok)
	assert.NotEqual(t, domain.IngestRunOK, last.Status, "a fully failing cycle is not a clean ok")
	hb := readHeartbeat(t, heartbeatPath)
	assert.NotEqual(t, domain.HeartbeatStatusOK, hb.Status, "a failing cycle must not look like a clean refresh")
	assert.NotEmpty(t, hb.Errors, "the failed sources are visible in the heartbeat")

	// Budget telemetry is unaffected by the feed outage: the real reading
	// is still reported, never zero and never dropped.
	require.NotNil(t, hb.Budget, "telemetry is independent of the primary source")
	assert.Equal(t, int64(10_000_000), hb.Budget.Consumed)

	// The repository contract classes the committed-but-failing cycle as
	// partial (a success class); capture it as the reference before the skip.
	afterFail, ok, err := repo.LastSuccess(context.Background())
	require.NoError(t, err)
	require.True(t, ok)

	// Cycle 3: the budget skip (exhausted allowance) after the failure does
	// not paper over it — a skipped cycle publishes nothing and is not a
	// success, so the honest failure heartbeat and the reference run survive.
	writeUsageAt(t, usagePath, degradationNow.Add(90*time.Minute), 95_000_000)
	var out3, err3 bytes.Buffer
	r3 := degradationRunner(cfg, repo, calls, &out3, &err3)
	r3.now = func() time.Time { return degradationNow.Add(95 * time.Minute) }
	res = r3.RunIngestLeagues(context.Background(), "backup", 75*time.Minute, false, nil)
	require.NoError(t, res.Error)
	assert.Equal(t, "skipped: budget", res.Summary)
	hbAfter := readHeartbeat(t, heartbeatPath)
	assert.NotEqual(t, domain.HeartbeatStatusOK, hbAfter.Status, "the budget skip must not erase the failure history")
	assert.Contains(t, strings.Join(hbAfter.Errors, " "), "simulated primary source failure", "the failure history survives the skip")
	skipGood, ok, err := repo.LastSuccess(context.Background())
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, afterFail.RunID, skipGood.RunID, "a budget skip is never a last-success")

	// No credentials or secrets ever appear in the failure output.
	lower := strings.ToLower(out2.String() + err2.String())
	for _, secret := range []string{"token", "secret", "password", "auth", "dsn"} {
		assert.NotContains(t, lower, secret)
	}
}
