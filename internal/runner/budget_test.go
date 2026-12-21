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

	"github.com/HuddleScope/huddlescope.github.io/internal/application"
	"github.com/HuddleScope/huddlescope.github.io/internal/budgetalert"
	"github.com/HuddleScope/huddlescope.github.io/internal/config"
	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
	"github.com/HuddleScope/huddlescope.github.io/internal/readbudget"
	"github.com/HuddleScope/huddlescope.github.io/internal/usage"
)

// budgetTestPolicy is a valid enabled policy: 100M quota, 10M reserve, the
// documented 60/75/90% thresholds, a December 2026 billing window.
func budgetTestPolicy() readbudget.Policy {
	return readbudget.Policy{
		Enabled:          true,
		Quota:            100_000_000,
		TargetPerDay:     3_333_333,
		Reserve:          10_000_000,
		Cadence:          30 * time.Minute,
		RollingWindow:    24 * time.Hour,
		WarnFraction:     0.60,
		DangerFraction:   0.75,
		CriticalFraction: 0.90,
		WindowStart:      time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC),
		WindowEnd:        time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC),
	}
}

// writeUsageFile writes an operator-provided usage snapshot (the #531
// operator-file format) and returns its path.
func writeUsageFile(t *testing.T, observedAt string, rowsRead int64) string {
	t.Helper()
	body, err := json.Marshal(map[string]any{
		"observed_at": observedAt,
		"rows_read":   rowsRead,
	})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "usage.json")
	if err := os.WriteFile(path, body, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// budgetTestRunner builds a runner wired to the given config and clock.
func budgetTestRunner(cfg config.Config, now time.Time, out, errOut *bytes.Buffer) *Runner {
	return NewRunner(
		WithOutput(out),
		WithErrorOutput(errOut),
		WithLoadConfig(func(string, config.Overrides) (config.Config, error) { return cfg, nil }),
		WithNow(func() time.Time { return now }),
	)
}

func TestReportBudgetDisabledPolicy(t *testing.T) {
	var out, errOut bytes.Buffer
	cfg := config.Config{ReadBudget: readbudget.DefaultPolicy()}
	r := budgetTestRunner(cfg, time.Now(), &out, &errOut)
	hb := r.reportBudget(context.Background(), cfg, 100, time.Now(), nil)
	if hb != nil {
		t.Errorf("disabled budget must not produce a heartbeat section, got %+v", hb)
	}
	if errOut.Len() != 0 {
		t.Errorf("disabled budget must be silent, got %q", errOut.String())
	}
}

func TestReportBudgetNoUsageSource(t *testing.T) {
	var out, errOut bytes.Buffer
	cfg := config.Config{ReadBudget: budgetTestPolicy()} // no UsageOperatorFile
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	r := budgetTestRunner(cfg, now, &out, &errOut)
	hb := r.reportBudget(context.Background(), cfg, 100, now, nil)
	if hb != nil {
		t.Errorf("no usage source must not produce a heartbeat section, got %+v", hb)
	}
	if errOut.Len() != 0 {
		t.Errorf("no usage source must be silent, got %q", errOut.String())
	}
}

func TestReportBudgetEmitsAlertAndHeartbeat(t *testing.T) {
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	usagePath := writeUsageFile(t, "2026-12-20T06:00:00Z", 62_000_000)
	statePath := filepath.Join(t.TempDir(), "budget-alerts.json")
	cfg := config.Config{
		ReadBudget:        budgetTestPolicy(),
		UsageOperatorFile: usagePath,
		BudgetAlertFile:   statePath,
	}
	var out, errOut bytes.Buffer
	r := budgetTestRunner(cfg, now, &out, &errOut)

	hb := r.reportBudget(context.Background(), cfg, 1_000, now, nil)
	if hb == nil {
		t.Fatal("expected a heartbeat budget section")
	}
	if hb.Level != "warn" {
		t.Errorf("Level = %q, want warn (62%% of quota)", hb.Level)
	}
	if hb.Consumed != 62_000_000 || hb.Quota != 100_000_000 {
		t.Errorf("consumed/quota = %d/%d", hb.Consumed, hb.Quota)
	}
	// Allowed = quota - reserve = 90M; remaining = 90M - 62M = 28M.
	if hb.RemainingAllowed != 28_000_000 {
		t.Errorf("RemainingAllowed = %d, want 28,000,000", hb.RemainingAllowed)
	}
	if hb.MetricSource != "operator" || hb.MetricConfidence != "observed" {
		t.Errorf("metric provenance = %q/%q", hb.MetricSource, hb.MetricConfidence)
	}
	if hb.MetricObservedAt != "2026-12-20T06:00:00Z" {
		t.Errorf("MetricObservedAt = %q", hb.MetricObservedAt)
	}
	if hb.WindowEnd != "2027-01-01T00:00:00Z" {
		t.Errorf("WindowEnd = %q, want the reset instant", hb.WindowEnd)
	}

	log := errOut.String()
	if !strings.Contains(log, "budget alert [level/warn]") {
		t.Errorf("expected a warn alert in the run log, got %q", log)
	}
	if !strings.Contains(log, "read budget: level=warn") || !strings.Contains(log, "remaining=28000000") {
		t.Errorf("expected the remaining-budget line, got %q", log)
	}
	if !strings.Contains(log, "metric=operator@2026-12-20T06:00:00Z(observed)") {
		t.Errorf("expected metric provenance in the log line, got %q", log)
	}
	if !strings.Contains(log, "reset=2027-01-01T00:00:00Z") {
		t.Errorf("expected the reset instant in the log line, got %q", log)
	}

	// The dedup state is persisted for the next run.
	state, err := budgetalert.NewStore(statePath).Load()
	if err != nil {
		t.Fatal(err)
	}
	if state.WindowStart != "2026-12-01T00:00:00Z" {
		t.Errorf("state WindowStart = %q", state.WindowStart)
	}
	if state.LastLevel != 1 {
		t.Errorf("state LastLevel = %d, want warn (1)", state.LastLevel)
	}
	if state.PrevTotalReads != 62_000_000 || state.PrevTotalAt != "2026-12-20T06:00:00Z" {
		t.Errorf("burn reference = %d @ %q", state.PrevTotalReads, state.PrevTotalAt)
	}
}

func TestReportBudgetDeduplicatesAcrossRuns(t *testing.T) {
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	usagePath := writeUsageFile(t, "2026-12-20T06:00:00Z", 62_000_000)
	statePath := filepath.Join(t.TempDir(), "budget-alerts.json")
	cfg := config.Config{
		ReadBudget:        budgetTestPolicy(),
		UsageOperatorFile: usagePath,
		BudgetAlertFile:   statePath,
	}
	var out, errOut bytes.Buffer
	r := budgetTestRunner(cfg, now, &out, &errOut)

	if hb := r.reportBudget(context.Background(), cfg, 0, now, nil); hb == nil {
		t.Fatal("first run must produce a heartbeat section")
	}
	first := errOut.String()
	if n := strings.Count(first, "budget alert"); n != 1 {
		t.Fatalf("first run: %d alert lines, want 1: %q", n, first)
	}

	errOut.Reset()
	if hb := r.reportBudget(context.Background(), cfg, 0, now, nil); hb == nil {
		t.Fatal("second run must still produce a heartbeat section")
	}
	second := errOut.String()
	if strings.Contains(second, "budget alert") {
		t.Errorf("second run must not re-fire the deduplicated alert: %q", second)
	}
	if !strings.Contains(second, "read budget: level=warn") {
		t.Errorf("second run must still print the remaining-budget line: %q", second)
	}
}

func TestReportBudgetBurnBetweenObservations(t *testing.T) {
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	statePath := filepath.Join(t.TempDir(), "budget-alerts.json")
	// Seed the previous observation: 60M reads at Dec 19 06:00.
	seed := budgetalert.State{
		WindowStart:    "2026-12-01T00:00:00Z",
		PrevTotalReads: 60_000_000,
		PrevTotalAt:    "2026-12-19T06:00:00Z",
	}
	if err := budgetalert.NewStore(statePath).Save(seed); err != nil {
		t.Fatal(err)
	}
	// Current observation: 66M at Dec 20 06:00 → 6M over 24h = 6M/day.
	usagePath := writeUsageFile(t, "2026-12-20T06:00:00Z", 66_000_000)
	cfg := config.Config{
		ReadBudget:        budgetTestPolicy(),
		UsageOperatorFile: usagePath,
		BudgetAlertFile:   statePath,
	}
	var out, errOut bytes.Buffer
	r := budgetTestRunner(cfg, now, &out, &errOut)

	hb := r.reportBudget(context.Background(), cfg, 0, now, nil)
	if hb == nil {
		t.Fatal("expected a heartbeat section")
	}
	if hb.BurnPerDay < 5_999_999 || hb.BurnPerDay > 6_000_001 {
		t.Errorf("BurnPerDay = %v, want ~6,000,000", hb.BurnPerDay)
	}
	// Remaining allowance 24M at 6M/day exhausts in 4 days: Dec 24 12:00,
	// before the Jan 1 reset.
	if !hb.ExhaustsBeforeReset {
		t.Error("expected ExhaustsBeforeReset at 6M/day burn")
	}
	if hb.ProjectedExhaustion != "2026-12-24T12:00:00Z" {
		t.Errorf("ProjectedExhaustion = %q, want 2026-12-24T12:00:00Z", hb.ProjectedExhaustion)
	}
	// Projection: 66M + 6M/day * 11.5 remaining days = 135M.
	if hb.Projection != 135_000_000 {
		t.Errorf("Projection = %d, want 135,000,000", hb.Projection)
	}

	log := errOut.String()
	if !strings.Contains(log, "budget alert [exhaustion/") {
		t.Errorf("expected the urgent exhaustion alert, got %q", log)
	}
	if !strings.Contains(log, "predicted to exhaust before reset") {
		t.Errorf("expected the prediction message, got %q", log)
	}
}

func TestReportBudgetUsageSourceError(t *testing.T) {
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	cfg := config.Config{
		ReadBudget:        budgetTestPolicy(),
		UsageOperatorFile: filepath.Join(t.TempDir(), "missing.json"),
		BudgetAlertFile:   filepath.Join(t.TempDir(), "alerts.json"),
	}
	var out, errOut bytes.Buffer
	r := budgetTestRunner(cfg, now, &out, &errOut)
	hb := r.reportBudget(context.Background(), cfg, 0, now, nil)
	if hb != nil {
		t.Errorf("a usage-source failure must not produce a heartbeat section, got %+v", hb)
	}
	if !strings.Contains(errOut.String(), "Warning: read-consumption budget:") {
		t.Errorf("expected a warning, got %q", errOut.String())
	}
}

func TestReportBudgetMalformedStateRestarts(t *testing.T) {
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	usagePath := writeUsageFile(t, "2026-12-20T06:00:00Z", 62_000_000)
	statePath := filepath.Join(t.TempDir(), "budget-alerts.json")
	if err := os.WriteFile(statePath, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := config.Config{
		ReadBudget:        budgetTestPolicy(),
		UsageOperatorFile: usagePath,
		BudgetAlertFile:   statePath,
	}
	var out, errOut bytes.Buffer
	r := budgetTestRunner(cfg, now, &out, &errOut)
	hb := r.reportBudget(context.Background(), cfg, 0, now, nil)
	if hb == nil {
		t.Fatal("malformed state must not block budget reporting")
	}
	log := errOut.String()
	if !strings.Contains(log, "starting fresh alert state") {
		t.Errorf("expected a fresh-state warning, got %q", log)
	}
	if !strings.Contains(log, "budget alert [level/warn]") {
		t.Errorf("expected the alert to fire with fresh state, got %q", log)
	}
}

func TestShowUsageDisabled(t *testing.T) {
	var out bytes.Buffer
	cfg := config.Config{ReadBudget: readbudget.DefaultPolicy()}
	r := budgetTestRunner(cfg, time.Now(), &out, &bytes.Buffer{})
	if err := r.showUsage(context.Background(), cfg, "", &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "read-consumption budget: disabled") {
		t.Errorf("got %q", out.String())
	}
}

func TestShowUsagePolicyOnly(t *testing.T) {
	var out bytes.Buffer
	cfg := config.Config{ReadBudget: budgetTestPolicy()}
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	r := budgetTestRunner(cfg, now, &out, &bytes.Buffer{})
	if err := r.showUsage(context.Background(), cfg, "", &out); err != nil {
		t.Fatal(err)
	}
	text := out.String()
	for _, want := range []string{
		"quota: 100000000 reads per window",
		"target: 3333333 reads/day",
		"reserve: 10000000 reads",
		"cadence: 30m0s",
		"thresholds: warn 60% / danger 75% / critical 90%",
		"window: 2026-12-01T00:00:00Z .. 2027-01-01T00:00:00Z (reset)",
		"usage source: none configured",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("output missing %q:\n%s", want, text)
		}
	}
}

func TestShowUsageWithFileIsStateless(t *testing.T) {
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	usagePath := writeUsageFile(t, "2026-12-20T06:00:00Z", 95_000_000)
	statePath := filepath.Join(t.TempDir(), "budget-alerts.json")
	cfg := config.Config{
		ReadBudget:      budgetTestPolicy(),
		BudgetAlertFile: statePath,
		// No UsageOperatorFile: the --usage-file argument supplies it.
	}
	var out bytes.Buffer
	r := budgetTestRunner(cfg, now, &out, &bytes.Buffer{})
	if err := r.showUsage(context.Background(), cfg, usagePath, &out); err != nil {
		t.Fatal(err)
	}
	text := out.String()
	if !strings.Contains(text, "budget status:") || !strings.Contains(text, "read budget: level=critical") {
		t.Errorf("unexpected output:\n%s", text)
	}
	if !strings.Contains(text, "WARNING: the budget is projected to exhaust before the reset") {
		t.Errorf("95M consumed must warn about exhaustion:\n%s", text)
	}
	if !strings.Contains(text, "metric=operator@2026-12-20T06:00:00Z(observed)") {
		t.Errorf("expected metric provenance:\n%s", text)
	}
	// The verification command never touches the alert state.
	if _, err := os.Stat(statePath); !os.IsNotExist(err) {
		t.Errorf("showUsage must not write the alert state file")
	}
}

func TestHeartbeatBudgetFromStatus(t *testing.T) {
	p := budgetTestPolicy()
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	st, err := readbudget.Evaluate(p, now, readbudget.Consumption{TotalReads: 62_000_000, PipelineReads: 1_000}, readbudget.Burn{PerDay: 2_000_000})
	if err != nil {
		t.Fatal(err)
	}
	metric := budgetalert.MetricInfo{Source: "operator", ObservedAt: now.Add(-6 * time.Hour), Confidence: "observed"}
	hb := heartbeatBudgetFromStatus(st, metric, readbudget.DegradationDecision{})
	if hb.Level != "warn" || hb.Consumed != 62_000_000 || hb.RemainingAllowed != 28_000_000 {
		t.Errorf("unexpected conversion: %+v", hb)
	}
	if hb.Degraded || hb.DegradationReason != "" {
		t.Errorf("healthy budget must not be marked degraded: %+v", hb)
	}
	if hb.OtherConsumed != 61_999_000 {
		t.Errorf("other-consumer accounting missing: %+v", hb)
	}
	if hb.MetricSource != "operator" || hb.MetricObservedAt != "2026-12-20T06:00:00Z" {
		t.Errorf("provenance not carried: %+v", hb)
	}
	// The heartbeat JSON carries the budget section with numbers only.
	hbRec := domain.NewHeartbeat("run-1")
	hbRec.Budget = hb
	data, err := json.Marshal(hbRec)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), `"budget":`) || !strings.Contains(string(data), `"remaining_allowed":28000000`) {
		t.Errorf("heartbeat JSON missing the budget section: %s", data)
	}
	// Issue #534: the degraded marker is omitted when the budget is healthy,
	// so an undegraded heartbeat stays byte-identical to the pre-#534 shape.
	if strings.Contains(string(data), `"degraded"`) || strings.Contains(string(data), `"degradation_reason"`) {
		t.Errorf("healthy heartbeat must omit the degradation markers: %s", data)
	}
	for _, secret := range []string{"token", "secret", "password"} {
		if strings.Contains(strings.ToLower(string(data)), secret) {
			t.Errorf("heartbeat JSON must not carry %q: %s", secret, data)
		}
	}
}

func TestCheckHeartbeatPrintsBudgetSection(t *testing.T) {
	var out, errOut bytes.Buffer
	hb := domain.NewHeartbeat("run-1")
	hb.AttemptedAt = "2026-12-20T12:00:00Z"
	hb.PublishedAt = ptr("2026-12-20T12:00:00Z")
	hb.Budget = &domain.HeartbeatBudget{
		Level:               "warn",
		Consumed:            62_000_000,
		Quota:               100_000_000,
		RemainingAllowed:    28_000_000,
		WindowStart:         "2026-12-01T00:00:00Z",
		WindowEnd:           "2027-01-01T00:00:00Z",
		ExhaustsBeforeReset: true,
		MetricSource:        "operator",
		MetricObservedAt:    "2026-12-20T06:00:00Z",
		MetricConfidence:    "observed",
	}
	r := NewRunner(
		WithOutput(&out),
		WithErrorOutput(&errOut),
		WithLoadConfig(func(string, config.Overrides) (config.Config, error) { return config.Config{}, nil }),
		WithNow(func() time.Time { return time.Date(2026, 12, 20, 12, 5, 0, 0, time.UTC) }),
		WithLoadHeartbeat(func(string) (*domain.Heartbeat, bool, error) { return hb, true, nil }),
	)
	result := r.CheckHeartbeat(context.Background(), "heartbeat.json", 90*time.Minute)
	if result.ExitCode != 0 {
		t.Fatalf("fresh heartbeat must pass: %+v", result)
	}
	text := out.String()
	for _, want := range []string{
		"Read-consumption budget:",
		"Level: warn",
		"Consumed: 62000000 of 100000000 reads",
		"Remaining allowance: 28000000 reads",
		"Window: 2026-12-01T00:00:00Z .. 2027-01-01T00:00:00Z (reset)",
		"WARNING: projected to exhaust before reset",
		"Metric: operator observed 2026-12-20T06:00:00Z (confidence observed)",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("heartbeat output missing %q:\n%s", want, text)
		}
	}
}

func ptr(s string) *string { return &s }

// TestBuildJSONRunLogBudgetSection (issue #533): the JSON run log carries the
// budget status as an optional "budget" object with numbers and provenance
// only, and omits it entirely when the budget did not evaluate.
func TestBuildJSONRunLogBudgetSection(t *testing.T) {
	rec := &domain.RunRecord{RunID: domain.NewRunID(), Status: domain.RunStatusOK, StartedAt: time.Now().UTC()}

	// Without a budget: no "budget" key at all.
	b, err := buildJSONRunLog(rec, "vps", 0, runLogExtras{})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), `"budget"`) {
		t.Errorf("run log must omit the budget section when unset: %s", b)
	}

	hb := &domain.HeartbeatBudget{
		Level:            "warn",
		Consumed:         62_000_000,
		OtherConsumed:    61_999_000,
		Quota:            100_000_000,
		RemainingAllowed: 28_000_000,
		WindowEnd:        "2027-01-01T00:00:00Z",
		MetricSource:     "operator",
		MetricObservedAt: "2026-12-20T06:00:00Z",
		MetricConfidence: "observed",
	}
	b, err = buildJSONRunLog(rec, "vps", 0, runLogExtras{Budget: hb})
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	for _, want := range []string{
		`"budget":`, `"level":"warn"`, `"remaining_allowed":28000000`,
		`"window_end":"2027-01-01T00:00:00Z"`, `"metric_source":"operator"`,
	} {
		if !strings.Contains(s, want) {
			t.Errorf("run log missing %s: %s", want, s)
		}
	}
	// Numbers and provenance only — never credentials.
	lower := strings.ToLower(s)
	for _, secret := range []string{"token", "secret", "password", "auth", "dsn"} {
		if strings.Contains(lower, secret) {
			t.Errorf("run log must not carry %q: %s", secret, s)
		}
	}
}

// --- Parent issue #431: the opt-in application-proxy usage source ---

// appProxyTestPolicy is budgetTestPolicy with the app-proxy opt-in enabled.
func appProxyTestPolicy() readbudget.Policy {
	p := budgetTestPolicy()
	p.AppProxy.Enabled = true
	return p
}

// staticCounters returns a counters function with fixed values.
func staticCounters(reads, writes, statements int64) func() usage.Counters {
	return func() usage.Counters {
		return usage.Counters{StoryReads: reads, StoryWrites: writes, StatementsExecuted: statements}
	}
}

// TestReportBudgetAppProxyDrivesStatus: with no operator file and the app
// proxy opted in, the budget is driven by the live application counters and
// every surface labels the metric app-proxy/estimated — never observed.
func TestReportBudgetAppProxyDrivesStatus(t *testing.T) {
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	cfg := config.Config{ReadBudget: appProxyTestPolicy()} // no UsageOperatorFile
	var out, errOut bytes.Buffer
	r := budgetTestRunner(cfg, now, &out, &errOut)
	r.appUsageCounters = staticCounters(1_200, 40, 3)

	hb := r.reportBudget(context.Background(), cfg, 1_200, now, nil)
	if hb == nil {
		t.Fatal("expected a heartbeat budget section from the app-proxy source")
	}
	if hb.Consumed != 1_200 || hb.Quota != 100_000_000 {
		t.Errorf("consumed/quota = %d/%d, want the proxy counters", hb.Consumed, hb.Quota)
	}
	if hb.MetricSource != "app-proxy" || hb.MetricConfidence != "estimated" {
		t.Errorf("metric provenance = %q/%q, want app-proxy/estimated", hb.MetricSource, hb.MetricConfidence)
	}
	if !strings.Contains(errOut.String(), "metric=app-proxy") || !strings.Contains(errOut.String(), "(estimated)") {
		t.Errorf("run log must label the proxy metric, got %q", errOut.String())
	}
}

// TestReportBudgetAppProxyNotSubstitutedSilently: without the opt-in (or
// without live counters) a missing usage file keeps the pre-#431 behaviour:
// no usage source, silence, nothing invented.
func TestReportBudgetAppProxyNotSubstitutedSilently(t *testing.T) {
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)

	// Opt-in disabled: the counters must not be used.
	cfgOff := config.Config{ReadBudget: budgetTestPolicy()}
	var out1, errOut1 bytes.Buffer
	r1 := budgetTestRunner(cfgOff, now, &out1, &errOut1)
	r1.appUsageCounters = staticCounters(1_200, 40, 3)
	if hb := r1.reportBudget(context.Background(), cfgOff, 1_200, now, nil); hb != nil {
		t.Errorf("disabled app proxy must not produce a heartbeat section, got %+v", hb)
	}
	if errOut1.Len() != 0 {
		t.Errorf("disabled app proxy must be silent, got %q", errOut1.String())
	}

	// Opt-in enabled but no live counters (Step 0 pre-check, CLI, re-projection).
	cfgOn := config.Config{ReadBudget: appProxyTestPolicy()}
	var out2, errOut2 bytes.Buffer
	r2 := budgetTestRunner(cfgOn, now, &out2, &errOut2)
	if hb := r2.reportBudget(context.Background(), cfgOn, 0, now, nil); hb != nil {
		t.Errorf("app proxy without counters must not produce a heartbeat section, got %+v", hb)
	}
	if errOut2.Len() != 0 {
		t.Errorf("app proxy without counters must be silent, got %q", errOut2.String())
	}
}

// TestReportBudgetAppProxyZeroActivityIsUnavailable: a process that has not
// instrumented any statement yet reports Unavailable, never an estimated
// zero. With the default "warn" fallback the budget section is omitted and
// a visible warning is printed — unknown usage is not zero.
func TestReportBudgetAppProxyZeroActivityIsUnavailable(t *testing.T) {
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	cfg := config.Config{
		ReadBudget: func() readbudget.Policy {
			p := appProxyTestPolicy()
			// Zero retries so the deterministic unavailable reading fails fast.
			p.Telemetry = readbudget.Telemetry{Retries: 0, OnUnavailable: readbudget.TelemetryFallbackWarn}
			return p
		}(),
		BudgetAlertFile: filepath.Join(t.TempDir(), "budget-alerts.json"),
	}
	var out, errOut bytes.Buffer
	r := budgetTestRunner(cfg, now, &out, &errOut)
	r.appUsageCounters = staticCounters(0, 0, 0)

	if hb := r.reportBudget(context.Background(), cfg, 0, now, nil); hb != nil {
		t.Errorf("zero-activity proxy must not produce a heartbeat section, got %+v", hb)
	}
	if !strings.Contains(errOut.String(), "Warning") {
		t.Errorf("zero-activity proxy must warn, got %q", errOut.String())
	}
	if strings.Contains(errOut.String(), "consumed=0") {
		t.Errorf("unknown usage must never be reported as zero: %q", errOut.String())
	}
}

// TestReportBudgetOperatorFilePreferredOverAppProxy: the operator-provided
// usage file stays the preferred source even when the app proxy is opted in.
func TestReportBudgetOperatorFilePreferredOverAppProxy(t *testing.T) {
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	usagePath := writeUsageFile(t, "2026-12-20T06:00:00Z", 62_000_000)
	cfg := config.Config{
		ReadBudget:        appProxyTestPolicy(),
		UsageOperatorFile: usagePath,
		BudgetAlertFile:   filepath.Join(t.TempDir(), "budget-alerts.json"),
	}
	var out, errOut bytes.Buffer
	r := budgetTestRunner(cfg, now, &out, &errOut)
	r.appUsageCounters = staticCounters(1_200, 40, 3)

	hb := r.reportBudget(context.Background(), cfg, 1_000, now, nil)
	if hb == nil {
		t.Fatal("expected a heartbeat budget section")
	}
	if hb.MetricSource != "operator" || hb.Consumed != 62_000_000 {
		t.Errorf("operator file must win: source=%q consumed=%d", hb.MetricSource, hb.Consumed)
	}
}

// TestNewAppTelemetryOutAndRunLog (parent issue #431): the JSON run log
// carries the aggregate statement instrumentation with explicit
// application-side labels, and omits it when no statement ran.
func TestNewAppTelemetryOutAndRunLog(t *testing.T) {
	if got := newAppTelemetryOut(application.StatementStats{}); got != nil {
		t.Errorf("zero stats must project to nil, got %+v", got)
	}
	stats := application.StatementStats{
		Statements: 3, RowsRead: 1_500, RowsWritten: 40,
		LatencyTotal: 42 * time.Millisecond, LatencyMax: 30 * time.Millisecond,
	}
	out := newAppTelemetryOut(stats)
	if out == nil || out.Statements != 3 || out.RowsRead != 1_500 || out.RowsWritten != 40 ||
		out.LatencyTotalNs != int64(42*time.Millisecond) || out.LatencyMaxNs != int64(30*time.Millisecond) {
		t.Fatalf("unexpected projection: %+v", out)
	}

	rec := &domain.RunRecord{RunID: domain.NewRunID(), Status: domain.RunStatusOK, StartedAt: time.Now().UTC()}
	b, err := buildJSONRunLog(rec, "vps", 0, runLogExtras{})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), `"app_telemetry"`) {
		t.Errorf("run log must omit app_telemetry when unset: %s", b)
	}
	b, err = buildJSONRunLog(rec, "vps", 0, runLogExtras{AppTelemetry: out})
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	for _, want := range []string{
		`"app_telemetry":`, `"statements":3`, `"rows_read":1500`,
		`"rows_written":40`, `"latency_total_ns":42000000`, `"latency_max_ns":30000000`,
	} {
		if !strings.Contains(s, want) {
			t.Errorf("run log missing %s: %s", want, s)
		}
	}
}
