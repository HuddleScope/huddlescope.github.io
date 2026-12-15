// Package runner: opt-in budget degradation tests (issue #534 / DB-PERF-07d).
//
// The tests pin the contract of the degradation engine:
//   - AC-1: degradation is opt-in; nothing is deferred or skipped without
//     both the budget policy and the degradation block enabled.
//   - AC-2: a budget-constrained (skipped) run is distinguishable from a
//     successful ingest in status and health output.
//   - AC-3: the last-known-good site is preserved (a skipped cycle commits
//     and publishes nothing) and freshness stays truthful.
//   - AC-4: explicit recovery (--force) and automatic cadence resumption
//     (the decision is recomputed from live telemetry; nothing is sticky).
//   - AC-5: no code path enables paid overages or upgrades the plan: the
//     decision is a pure function, the skip path performs no fetch, and no
//     alert or state surface carries credentials.
package runner

import (
	"bytes"
	"context"
	"encoding/json"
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

// degradationNow is inside the December 2026 billing window of the test
// policy (issue #531 established the host clock convention: tests use fixed
// instants, never the wall clock).
var degradationNow = time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)

// degradationConfig enables the read-consumption budget (100M quota, 10M
// reserve, 90M allowance) with the opt-in degradation block on, and points
// the usage source at an operator file reporting rowsRead billed reads.
func degradationConfig(t *testing.T, rowsRead int64) config.Config {
	t.Helper()
	cfg := leagueTestConfig(t)
	p := budgetTestPolicy()
	p.Degradation = readbudget.Degradation{Enabled: true, DeferFraction: 0.90, SkipWhenExhausted: true}
	cfg.ReadBudget = p
	cfg.UsageOperatorFile = writeUsageFile(t, degradationNow.Add(-30*time.Minute).Format(time.RFC3339), rowsRead)
	cfg.BudgetAlertFile = filepath.Join(t.TempDir(), "budget-alerts.json")
	return cfg
}

// degradationRunner wires a full ingest runner (memory repositories, call-
// counting fetchers) on the fixed in-window clock.
func degradationRunner(cfg config.Config, repo domain.IngestRunRepository, calls map[string]int, out, errOut *bytes.Buffer) *Runner {
	return NewRunner(
		WithOutput(out),
		WithErrorOutput(errOut),
		WithLoadConfig(func(string, config.Overrides) (config.Config, error) { return cfg, nil }),
		WithNewRepository(func(config.StorageConfig) (domain.Repository, error) { return storage.NewMemoryRepository(), nil }),
		WithNewIngestRunRepo(func(config.StorageConfig) (domain.IngestRunRepository, error) { return repo, nil }),
		WithNewApp(func(opts []application.Option) *application.Application { return application.New(opts...) }),
		WithNewPublisher(func() *publish.LogPublisher { return publish.NewLogPublisher() }),
		WithNewFetcher(func(src domain.FeedSource, _ ...rss.Option) domain.FeedFetcher {
			return emptyFetcher{id: src.ID, calls: calls}
		}),
		WithNow(func() time.Time { return degradationNow }),
	)
}

// TestRunIngestLeagues_BudgetExhausted_SkipsBudgetRun (issue #534 AC-1/AC-2/
// AC-3/AC-5): once the allowance is exhausted the cycle is skipped before
// any fetch, lease, commit or publish. The run is recorded as skipped_budget
// (non-success, invisible to the freshness checks), the exhaustion alert
// still fires, and the last-known-good site is untouched.
func TestRunIngestLeagues_BudgetExhausted_SkipsBudgetRun(t *testing.T) {
	// 95M of a 90M allowance: exhausted (the reserve is spent).
	cfg := degradationConfig(t, 95_000_000)
	repo := storage.NewMemoryIngestRunRepository()
	calls := map[string]int{}
	var out, errOut bytes.Buffer

	res := degradationRunner(cfg, repo, calls, &out, &errOut).RunIngestLeagues(context.Background(), "backup", 75*time.Minute, false, nil)

	require.NoError(t, res.Error)
	assert.Equal(t, 0, res.ExitCode, "a budget-skipped cycle is not a failure")
	assert.Equal(t, "skipped: budget", res.Summary)
	assert.Contains(t, out.String(), "Ingest skipped (budget)")
	assert.Contains(t, out.String(), "allowance exhausted")
	assert.Empty(t, calls, "a skipped cycle must not fetch any feed")

	// AC-2: the budget-constrained cycle is distinguishable in status.
	last, ok, err := repo.LastAttempt(context.Background())
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, domain.IngestRunSkippedBudget, last.Status)
	assert.Equal(t, "skipped_budget", last.Status.String())
	assert.False(t, last.IsSuccess(), "skipped_budget must never count as success")

	// AC-3: the skipped run never becomes the freshness anchor, so the
	// next cycle still runs and the last-known-good site is preserved.
	_, ok, err = repo.LastSuccess(context.Background())
	require.NoError(t, err)
	assert.False(t, ok, "a budget-skipped run must not update last_successful_ingest_at")

	// The exhaustion alert fires (deduplicated) on stderr, carrying budget
	// numbers only — never credentials.
	errText := errOut.String()
	assert.Contains(t, errText, "budget alert")
	assert.Contains(t, errText, "exhaustion")
	for _, secret := range []string{"token", "secret", "password", "auth", "dsn"} {
		assert.NotContains(t, strings.ToLower(errText), secret, "alert surfaces must not carry %q", secret)
	}

	// The alert state persisted so the next cycle's burn rate derives from
	// this observation, and the state file carries numbers only.
	state, err := os.ReadFile(cfg.BudgetAlertFile)
	require.NoError(t, err)
	stateText := strings.ToLower(string(state))
	for _, secret := range []string{"token", "secret", "password", "auth", "dsn"} {
		assert.NotContains(t, stateText, secret, "alert state must not carry %q", secret)
	}
}

// TestRunIngestLeagues_BudgetExhausted_ForceBypassesSkip (issue #534 AC-4):
// --force is the explicit recovery — it bypasses the budget skip with a
// visible warning and the cycle runs normally.
func TestRunIngestLeagues_BudgetExhausted_ForceBypassesSkip(t *testing.T) {
	cfg := degradationConfig(t, 95_000_000)
	repo := storage.NewMemoryIngestRunRepository()
	calls := map[string]int{}
	var out, errOut bytes.Buffer

	res := degradationRunner(cfg, repo, calls, &out, &errOut).RunIngestLeagues(context.Background(), "backup", 75*time.Minute, true, nil)

	require.NoError(t, res.Error)
	assert.NotEqual(t, "skipped: budget", res.Summary, "--force must not skip")
	assert.NotEmpty(t, calls, "--force runs the cycle despite the exhausted budget")
	assert.Contains(t, errOut.String(), "--force overrides budget degradation")

	last, ok, err := repo.LastAttempt(context.Background())
	require.NoError(t, err)
	require.True(t, ok)
	assert.True(t, last.IsSuccess(), "the forced run succeeded: %v", last.Status)
}

// TestRunIngestLeagues_BudgetHealthy_RunsNormally (issue #534 AC-4): a
// healthy budget never defers or skips — normal cadence.
func TestRunIngestLeagues_BudgetHealthy_RunsNormally(t *testing.T) {
	cfg := degradationConfig(t, 10_000_000)
	repo := storage.NewMemoryIngestRunRepository()
	calls := map[string]int{}
	var out, errOut bytes.Buffer

	res := degradationRunner(cfg, repo, calls, &out, &errOut).RunIngestLeagues(context.Background(), "backup", 75*time.Minute, false, nil)

	require.NoError(t, res.Error)
	assert.NotEqual(t, "skipped: budget", res.Summary)
	assert.NotEmpty(t, calls, "a healthy budget runs the cycle")
	assert.NotContains(t, errOut.String(), "budget degradation")

	last, ok, err := repo.LastAttempt(context.Background())
	require.NoError(t, err)
	require.True(t, ok)
	assert.True(t, last.IsSuccess())
}

// TestRunIngestLeagues_DegradationDisabled_Inert (issue #534 AC-1): with
// the degradation block disabled, an exhausted budget changes nothing —
// the cycle runs normally.
func TestRunIngestLeagues_DegradationDisabled_Inert(t *testing.T) {
	cfg := degradationConfig(t, 95_000_000)
	cfg.ReadBudget.Degradation.Enabled = false
	repo := storage.NewMemoryIngestRunRepository()
	calls := map[string]int{}
	var out, errOut bytes.Buffer

	res := degradationRunner(cfg, repo, calls, &out, &errOut).RunIngestLeagues(context.Background(), "backup", 75*time.Minute, false, nil)

	require.NoError(t, res.Error)
	assert.NotEqual(t, "skipped: budget", res.Summary)
	assert.NotEmpty(t, calls, "degradation is opt-in: a disabled block must not skip")
	last, ok, err := repo.LastAttempt(context.Background())
	require.NoError(t, err)
	require.True(t, ok)
	assert.True(t, last.IsSuccess())
}

// TestRunIngestLeagues_BudgetRecovered_ResumesCadence (issue #534 AC-4):
// the decision is recomputed from live telemetry every cycle and nothing is
// sticky — once the usage source reports a healthy budget again, the very
// next cycle runs at normal cadence (explicit recovery is --force; automatic
// recovery needs no action).
func TestRunIngestLeagues_BudgetRecovered_ResumesCadence(t *testing.T) {
	cfg := degradationConfig(t, 95_000_000)
	repo := storage.NewMemoryIngestRunRepository()
	calls := map[string]int{}
	var out, errOut bytes.Buffer
	r := degradationRunner(cfg, repo, calls, &out, &errOut)

	// Cycle 1: exhausted -> skipped_budget.
	res := r.RunIngestLeagues(context.Background(), "backup", 75*time.Minute, false, nil)
	require.NoError(t, res.Error)
	require.Equal(t, "skipped: budget", res.Summary)
	require.Empty(t, calls)

	// The operator corrects/refreshes the usage snapshot (a new window, a
	// corrected reading): the same runner, the same state file. The clock
	// advances so the resumed run is strictly newer than the skipped one —
	// LastAttempt orders runs by max(StartedAt, FinishedAt), and a pinned
	// clock would tie the skipped run (StartedAt=FinishedAt=now) with the
	// resumed run (StartedAt=now), making the outcome depend on run-ID order.
	r.now = func() time.Time { return degradationNow.Add(30 * time.Minute) }
	body, err := json.Marshal(map[string]any{
		"observed_at": degradationNow.Add(-10 * time.Minute).Format(time.RFC3339),
		"rows_read":   10_000_000,
	})
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(cfg.UsageOperatorFile, body, 0o600))

	// Cycle 2: healthy -> normal cadence resumes automatically.
	res = r.RunIngestLeagues(context.Background(), "backup", 75*time.Minute, false, nil)
	require.NoError(t, res.Error)
	assert.NotEqual(t, "skipped: budget", res.Summary)
	assert.NotEmpty(t, calls, "cadence must resume automatically once the budget allows")
	last, ok, err := repo.LastAttempt(context.Background())
	require.NoError(t, err)
	require.True(t, ok)
	assert.True(t, last.IsSuccess())
}

// TestRunExport_BudgetTight_DefersMedia (issue #534 AC-1): a tight budget
// defers the export's non-essential work (image preparation) while the
// essential snapshot artifact is still built and the export still succeeds.
func TestRunExport_BudgetTight_DefersMedia(t *testing.T) {
	cfg := exportTestConfig(t, "true", "dev")
	p := budgetTestPolicy()
	p.Degradation = readbudget.Degradation{Enabled: true, DeferFraction: 0.90, SkipWhenExhausted: true}
	cfg.ReadBudget = p
	cfg.UsageOperatorFile = writeUsageFile(t, degradationNow.Add(-30*time.Minute).Format(time.RFC3339), 85_000_000) // 85M >= 0.90 x 90M allowance, not exhausted
	cfg.BudgetAlertFile = filepath.Join(t.TempDir(), "budget-alerts.json")
	cfg.Media = domain.DefaultMediaPolicy()

	runsRepo := &exportFakeIngestRunRepo{}
	r := exportTestRunner(t, cfg, runsRepo)
	// Re-wire the clock inside the billing window (exportTestRunner pins
	// January 2024, outside the window).
	r.now = func() time.Time { return degradationNow }

	mediaDir := filepath.Join(t.TempDir(), "media")
	require.NoError(t, os.MkdirAll(mediaDir, 0o750))
	errOut := &bytes.Buffer{}
	r.err = errOut

	result := r.RunExportWithMedia(context.Background(), false, cfg.DataDir, cfg.DataFile,
		MediaOptions{Dir: mediaDir}, "")

	require.NoError(t, result.Error)
	assert.Equal(t, 0, result.ExitCode, "degradation must never fail the export")
	assert.Equal(t, readbudget.DegradationReasonTightBudget, result.BudgetDegraded)
	assert.False(t, result.Media.Enabled, "media preparation must be deferred")
	assert.Contains(t, errOut.String(), "media preparation deferred (tight_budget)")

	// The essential artifact is still built: the snapshot data file exists
	// and the export summary carries the degradation reason.
	assert.FileExists(t, filepath.Join(cfg.DataDir, cfg.DataFile))
	assert.NotEmpty(t, result.SnapshotResult)
}

// TestRunExport_BudgetExhausted_DefersMedia (issue #534): an exhausted
// budget also defers media preparation on the export path (the export never
// skips the whole cycle — the artifact is essential — but spends nothing on
// non-essential work).
func TestRunExport_BudgetExhausted_DefersMedia(t *testing.T) {
	cfg := exportTestConfig(t, "true", "dev")
	p := budgetTestPolicy()
	p.Degradation = readbudget.Degradation{Enabled: true, DeferFraction: 0.90, SkipWhenExhausted: true}
	cfg.ReadBudget = p
	cfg.UsageOperatorFile = writeUsageFile(t, degradationNow.Add(-30*time.Minute).Format(time.RFC3339), 95_000_000)
	cfg.BudgetAlertFile = filepath.Join(t.TempDir(), "budget-alerts.json")
	cfg.Media = domain.DefaultMediaPolicy()

	r := exportTestRunner(t, cfg, &exportFakeIngestRunRepo{})
	r.now = func() time.Time { return degradationNow }
	errOut := &bytes.Buffer{}
	r.err = errOut

	result := r.RunExportWithMedia(context.Background(), false, cfg.DataDir, cfg.DataFile,
		MediaOptions{Dir: filepath.Join(t.TempDir(), "media")}, "")

	require.NoError(t, result.Error)
	assert.Equal(t, readbudget.DegradationReasonExhausted, result.BudgetDegraded)
	assert.False(t, result.Media.Enabled)
	assert.FileExists(t, filepath.Join(cfg.DataDir, cfg.DataFile), "the last-known-good artifact must still be built")
}

// TestRunExport_NoBudget_NormalMedia (issue #534 AC-1): without a budget
// configuration the export is untouched — image preparation runs normally
// and no degradation marker is set.
func TestRunExport_NoBudget_NormalMedia(t *testing.T) {
	cfg := exportTestConfig(t, "true", "dev")
	cfg.Media = domain.DefaultMediaPolicy()

	r := exportTestRunner(t, cfg, &exportFakeIngestRunRepo{})
	errOut := &bytes.Buffer{}
	r.err = errOut

	result := r.RunExportWithMedia(context.Background(), false, cfg.DataDir, cfg.DataFile,
		MediaOptions{Dir: filepath.Join(t.TempDir(), "media")}, "")

	require.NoError(t, result.Error)
	assert.Empty(t, result.BudgetDegraded)
	assert.True(t, result.Media.Enabled, "normal cadence prepares images")
	assert.NotContains(t, errOut.String(), "media preparation deferred")
}

// TestReportBudget_DegradedLine (issue #534 AC-2): an active degradation is
// visible in the run log and carried into the heartbeat budget section with
// the stable reason — numbers only, never credentials.
func TestReportBudget_DegradedLine(t *testing.T) {
	cfg := degradationConfig(t, 85_000_000) // 85M >= 0.90 x 90M allowance -> defer
	var out, errOut bytes.Buffer
	r := budgetTestRunner(cfg, degradationNow, &out, &errOut)

	hb := r.reportBudget(context.Background(), cfg, 0, degradationNow, nil)
	require.NotNil(t, hb)
	assert.True(t, hb.Degraded)
	assert.Equal(t, readbudget.DegradationReasonTightBudget, hb.DegradationReason)
	assert.Contains(t, errOut.String(), "budget degradation: active (tight_budget)")
	assert.Contains(t, errOut.String(), "defer non-essential work")

	// The heartbeat JSON carries the markers and nothing else sensitive.
	hbRec := domain.NewHeartbeat("run-1")
	hbRec.Budget = hb
	data, err := json.Marshal(hbRec)
	require.NoError(t, err)
	assert.Contains(t, string(data), `"degraded":true`)
	assert.Contains(t, string(data), `"degradation_reason":"tight_budget"`)
	for _, secret := range []string{"token", "secret", "password", "auth", "dsn"} {
		assert.NotContains(t, strings.ToLower(string(data)), secret)
	}
}

// TestReportBudget_HealthyNoDegradation (issue #534): a healthy budget keeps
// the heartbeat byte-identical to the pre-#534 shape (markers omitted).
func TestReportBudget_HealthyNoDegradation(t *testing.T) {
	cfg := degradationConfig(t, 10_000_000)
	var out, errOut bytes.Buffer
	r := budgetTestRunner(cfg, degradationNow, &out, &errOut)

	hb := r.reportBudget(context.Background(), cfg, 0, degradationNow, nil)
	require.NotNil(t, hb)
	assert.False(t, hb.Degraded)
	assert.Empty(t, hb.DegradationReason)
	assert.NotContains(t, errOut.String(), "budget degradation")

	data, err := json.Marshal(hb)
	require.NoError(t, err)
	assert.NotContains(t, string(data), "degraded")
	assert.NotContains(t, string(data), "degradation_reason")
}

// TestCheckHeartbeat_PrintsDegradation (issue #534 AC-2): the heartbeat
// check output shows the active degradation so an operator sees the
// budget-constrained state in the health surface.
func TestCheckHeartbeat_PrintsDegradation(t *testing.T) {
	var out, errOut bytes.Buffer
	hb := domain.NewHeartbeat("run-1")
	hb.AttemptedAt = degradationNow.Format(time.RFC3339)
	hb.PublishedAt = ptr(degradationNow.Format(time.RFC3339))
	hb.Budget = &domain.HeartbeatBudget{
		Level:             "danger",
		Consumed:          85_000_000,
		Quota:             100_000_000,
		RemainingAllowed:  5_000_000,
		WindowStart:       "2026-12-01T00:00:00Z",
		WindowEnd:         "2027-01-01T00:00:00Z",
		Degraded:          true,
		DegradationReason: readbudget.DegradationReasonTightBudget,
	}
	r := NewRunner(
		WithOutput(&out),
		WithErrorOutput(&errOut),
		WithLoadConfig(func(string, config.Overrides) (config.Config, error) { return config.Config{}, nil }),
		WithNow(func() time.Time { return degradationNow.Add(5 * time.Minute) }),
		WithLoadHeartbeat(func(string) (*domain.Heartbeat, bool, error) { return hb, true, nil }),
	)
	result := r.CheckHeartbeat(context.Background(), "heartbeat.json", 90*time.Minute)
	require.Equal(t, 0, result.ExitCode)
	assert.Contains(t, out.String(), "Budget degradation: active (tight_budget)")
}

// TestBuildJSONRunLog_BudgetDegraded (issue #534 AC-2): the JSON run log's
// budget section carries the degraded markers when degradation is active.
func TestBuildJSONRunLog_BudgetDegraded(t *testing.T) {
	rec := &domain.RunRecord{RunID: domain.NewRunID(), Status: domain.RunStatusOK, StartedAt: degradationNow}
	hb := &domain.HeartbeatBudget{
		Level:             "danger",
		Consumed:          85_000_000,
		Quota:             100_000_000,
		RemainingAllowed:  5_000_000,
		Degraded:          true,
		DegradationReason: readbudget.DegradationReasonTightBudget,
	}
	b, err := buildJSONRunLog(rec, "vps", 0, runLogExtras{Budget: hb})
	require.NoError(t, err)
	text := string(b)
	assert.Contains(t, text, `"degraded":true`)
	assert.Contains(t, text, `"degradation_reason":"tight_budget"`)
	for _, secret := range []string{"token", "secret", "password", "auth", "dsn"} {
		assert.NotContains(t, strings.ToLower(text), secret)
	}
}
