package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/HuddleScope/huddlescope.github.io/internal/readbudget"
)

func writeReadBudget(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "read-budget.yaml")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// TestParseReadBudget (issue #532): conf/read-budget.yaml configures the
// whole budget policy; omitted keys keep the documented defaults.
func TestParseReadBudget(t *testing.T) {
	c := Config{ReadBudgetFile: writeReadBudget(t, `
version: 1
enabled: true
quota: 100000000
target_per_day: 3333333
reserve: 10000000
cadence: 30m
rolling_window: 24h
warn_fraction: 0.6
danger_fraction: 0.75
critical_fraction: 0.9
window_start: "2026-12-01T00:00:00Z"
window_end: "2027-01-01T00:00:00Z"
`)}
	if err := c.parseReadBudget(); err != nil {
		t.Fatal(err)
	}
	p := c.ReadBudget
	if !p.Enabled || p.Quota != 100_000_000 || p.TargetPerDay != 3_333_333 || p.Reserve != 10_000_000 {
		t.Errorf("policy inputs not parsed: %+v", p)
	}
	if p.Cadence != 30*time.Minute || p.RollingWindow != 24*time.Hour {
		t.Errorf("durations not parsed: cadence=%s rolling=%s", p.Cadence, p.RollingWindow)
	}
	if p.WarnFraction != 0.6 || p.DangerFraction != 0.75 || p.CriticalFraction != 0.9 {
		t.Errorf("thresholds not parsed: %v/%v/%v", p.WarnFraction, p.DangerFraction, p.CriticalFraction)
	}
	if !p.WindowStart.Equal(time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)) ||
		!p.WindowEnd.Equal(time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)) {
		t.Errorf("window not parsed: %v / %v", p.WindowStart, p.WindowEnd)
	}
	if err := p.Validate(); err != nil {
		t.Errorf("parsed policy must validate: %v", err)
	}
}

// TestParseReadBudgetDefaults: a minimal enabled policy keeps the default
// cadence, rolling window and alert thresholds.
func TestParseReadBudgetDefaults(t *testing.T) {
	c := Config{ReadBudgetFile: writeReadBudget(t, `
enabled: true
quota: 500000000
window_start: 2026-12-15
window_end: 2027-01-01
`)}
	if err := c.parseReadBudget(); err != nil {
		t.Fatal(err)
	}
	p := c.ReadBudget
	defaults := readbudget.DefaultPolicy()
	if p.Cadence != defaults.Cadence || p.RollingWindow != defaults.RollingWindow {
		t.Errorf("expected default durations, got %s/%s", p.Cadence, p.RollingWindow)
	}
	if p.WarnFraction != defaults.WarnFraction || p.DangerFraction != defaults.DangerFraction ||
		p.CriticalFraction != defaults.CriticalFraction {
		t.Errorf("expected default thresholds, got %v/%v/%v", p.WarnFraction, p.DangerFraction, p.CriticalFraction)
	}
	// Bare UTC dates are read as midnight.
	if !p.WindowStart.Equal(time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC)) {
		t.Errorf("window_start = %v, want midnight UTC", p.WindowStart)
	}
}

// TestParseReadBudgetMissingOrEmpty: a missing or empty file leaves the
// disabled default policy, so behaviour is unchanged without the file.
func TestParseReadBudgetMissingOrEmpty(t *testing.T) {
	for name, path := range map[string]string{
		"missing": filepath.Join(t.TempDir(), "absent.yaml"),
		"empty":   writeReadBudget(t, ""),
	} {
		c := Config{ReadBudgetFile: path}
		if err := c.parseReadBudget(); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if c.ReadBudget.Enabled {
			t.Errorf("%s: expected a disabled policy, got %+v", name, c.ReadBudget)
		}
		if c.ReadBudget.Cadence != readbudget.DefaultCadence {
			t.Errorf("%s: expected default cadence, got %s", name, c.ReadBudget.Cadence)
		}
	}
}

// TestParseReadBudgetDefaultPath: without an explicit file the default path
// is recorded and the missing default is not an error.
func TestParseReadBudgetDefaultPath(t *testing.T) {
	c := Config{}
	if err := c.parseReadBudget(); err != nil {
		t.Fatal(err)
	}
	if c.ReadBudgetFile != defaultReadBudgetFile {
		t.Errorf("ReadBudgetFile = %q, want %q", c.ReadBudgetFile, defaultReadBudgetFile)
	}
}

func TestParseReadBudget_Invalid(t *testing.T) {
	for name, body := range map[string]string{
		"unknown key":             "enabled: true\nquota: 1\nbudget: lots\n",
		"bad cadence":             "enabled: true\nquota: 1\ncadence: soon\nwindow_start: 2026-12-01\nwindow_end: 2027-01-01\n",
		"bad rolling window":      "enabled: true\nquota: 1\nrolling_window: yesterday\nwindow_start: 2026-12-01\nwindow_end: 2027-01-01\n",
		"bad window start":        "enabled: true\nquota: 1\nwindow_start: last tuesday\nwindow_end: 2027-01-01\n",
		"missing window":          "enabled: true\nquota: 1\n",
		"zero quota":              "enabled: true\nquota: 0\nwindow_start: 2026-12-01\nwindow_end: 2027-01-01\n",
		"reserve above quota":     "enabled: true\nquota: 10\nreserve: 11\nwindow_start: 2026-12-01\nwindow_end: 2027-01-01\n",
		"bad fraction":            "enabled: true\nquota: 10\nwarn_fraction: 1.5\nwindow_start: 2026-12-01\nwindow_end: 2027-01-01\n",
		"unordered thresholds":    "enabled: true\nquota: 10\nwarn_fraction: 0.8\ndanger_fraction: 0.7\ncritical_fraction: 0.9\nwindow_start: 2026-12-01\nwindow_end: 2027-01-01\n",
		"window end before start": "enabled: true\nquota: 10\nwindow_start: 2027-01-01\nwindow_end: 2026-12-01\n",
		"not a mapping":           "- 1\n",
	} {
		c := Config{ReadBudgetFile: writeReadBudget(t, body)}
		err := c.parseReadBudget()
		if err == nil || !strings.Contains(err.Error(), "read-budget file") {
			t.Errorf("%s: parseReadBudget() = %v, want an error naming the read-budget file", name, err)
		}
	}
}

// TestParseReadBudgetDisabledSkipsValidation: a disabled policy is valid
// even with inert zero fields.
func TestParseReadBudgetDisabledSkipsValidation(t *testing.T) {
	c := Config{ReadBudgetFile: writeReadBudget(t, "enabled: false\nquota: 0\n")}
	if err := c.parseReadBudget(); err != nil {
		t.Fatalf("disabled policy must parse: %v", err)
	}
	if c.ReadBudget.Enabled {
		t.Error("expected the policy to stay disabled")
	}
}

func TestParseBudgetInstant(t *testing.T) {
	cases := []struct {
		value string
		want  time.Time
		bad   bool
	}{
		{value: "", want: time.Time{}},
		{value: "2026-12-15T00:00:00Z", want: time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC)},
		{value: "2026-12-15T05:30:00+05:30", want: time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC)},
		{value: "2026-12-15", want: time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC)},
		{value: "yesterday", bad: true},
		{value: "15/12/2026", bad: true},
	}
	for _, tc := range cases {
		got, err := parseBudgetInstant(tc.value)
		if tc.bad {
			if err == nil {
				t.Errorf("%q: expected an error", tc.value)
			}
			continue
		}
		if err != nil {
			t.Errorf("%q: %v", tc.value, err)
			continue
		}
		if !got.Equal(tc.want) {
			t.Errorf("%q: got %v, want %v", tc.value, got, tc.want)
		}
	}
}

// TestReadBudgetFileEnvAndConfigFile: HSC_READ_BUDGET_FILE is honoured from
// both the environment and the --config env file, and the parsed policy is
// the one the file names.
func TestReadBudgetFileEnvAndConfigFile(t *testing.T) {
	policyPath := writeReadBudget(t, "enabled: true\nquota: 42\nwindow_start: 2026-12-01\nwindow_end: 2027-01-01\n")

	t.Run("environment", func(t *testing.T) {
		t.Setenv("HSC_READ_BUDGET_FILE", policyPath)
		c := Config{}
		c.loadFromEnv()
		if c.ReadBudgetFile != policyPath {
			t.Fatalf("ReadBudgetFile = %q, want %q", c.ReadBudgetFile, policyPath)
		}
		if err := c.parseReadBudget(); err != nil {
			t.Fatal(err)
		}
		if c.ReadBudget.Quota != 42 || !c.ReadBudget.Enabled {
			t.Errorf("policy not loaded from env path: %+v", c.ReadBudget)
		}
	})

	t.Run("config file", func(t *testing.T) {
		envFile := filepath.Join(t.TempDir(), "app.env")
		body := "HSC_READ_BUDGET_FILE=" + policyPath + "\n"
		if err := os.WriteFile(envFile, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		c := Config{}
		if err := loadEnvFile(envFile, &c); err != nil {
			t.Fatal(err)
		}
		if c.ReadBudgetFile != policyPath {
			t.Fatalf("ReadBudgetFile = %q, want %q", c.ReadBudgetFile, policyPath)
		}
	})
}

// TestExampleReadBudgetFile: the committed example parses and carries the
// documented planning targets (temporary 2M/day ceiling, long-term
// 100M/30-day month at a 30-minute cadence).
func TestExampleReadBudgetFile(t *testing.T) {
	c := Config{ReadBudgetFile: filepath.Join("..", "..", "conf", "read-budget.example.yaml")}
	if err := c.parseReadBudget(); err != nil {
		t.Fatal(err)
	}
	p := c.ReadBudget
	if !p.Enabled {
		t.Error("the example policy should be enabled to serve as a working template")
	}
	if p.TargetPerDay != 2_000_000 {
		t.Errorf("target_per_day = %d, want the documented temporary 2,000,000/day ceiling", p.TargetPerDay)
	}
	if got := p.CycleAllowance(); got != 41_666 {
		t.Errorf("CycleAllowance() = %d, want 41,666 (2M/day at 30m)", got)
	}
	if err := p.Validate(); err != nil {
		t.Errorf("example policy must validate: %v", err)
	}
}

// TestBudgetExposureEnvAndConfigFile (issue #533): HSC_USAGE_OPERATOR_FILE
// and HSC_BUDGET_ALERT_FILE are honoured from both the environment and the
// --config env file.
func TestBudgetExposureEnvAndConfigFile(t *testing.T) {
	usagePath := filepath.Join(t.TempDir(), "usage.json")
	alertPath := filepath.Join(t.TempDir(), "alerts.json")

	t.Run("environment", func(t *testing.T) {
		t.Setenv("HSC_USAGE_OPERATOR_FILE", usagePath)
		t.Setenv("HSC_BUDGET_ALERT_FILE", alertPath)
		c := Config{}
		c.loadFromEnv()
		if c.UsageOperatorFile != usagePath {
			t.Errorf("UsageOperatorFile = %q, want %q", c.UsageOperatorFile, usagePath)
		}
		if c.BudgetAlertFile != alertPath {
			t.Errorf("BudgetAlertFile = %q, want %q", c.BudgetAlertFile, alertPath)
		}
	})

	t.Run("config file", func(t *testing.T) {
		envFile := filepath.Join(t.TempDir(), "app.env")
		body := "HSC_USAGE_OPERATOR_FILE=" + usagePath + "\nHSC_BUDGET_ALERT_FILE=" + alertPath + "\n"
		if err := os.WriteFile(envFile, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		c := Config{}
		if err := loadEnvFile(envFile, &c); err != nil {
			t.Fatal(err)
		}
		if c.UsageOperatorFile != usagePath || c.BudgetAlertFile != alertPath {
			t.Errorf("env-file keys not honoured: %q / %q", c.UsageOperatorFile, c.BudgetAlertFile)
		}
	})
}

// TestApplyBudgetAlertDefault (issue #533): the alert-state file defaults to
// data/budget-alerts.json when the budget is enabled and nothing was
// configured; an explicit path and a disabled budget are left untouched.
func TestApplyBudgetAlertDefault(t *testing.T) {
	enabled := Config{ReadBudget: readbudget.Policy{Enabled: true}}
	enabled.applyBudgetAlertDefault()
	if enabled.BudgetAlertFile != defaultBudgetAlertFile {
		t.Errorf("enabled budget: BudgetAlertFile = %q, want %q", enabled.BudgetAlertFile, defaultBudgetAlertFile)
	}

	explicit := Config{ReadBudget: readbudget.Policy{Enabled: true}, BudgetAlertFile: "/var/lib/huddlescope/alerts.json"}
	explicit.applyBudgetAlertDefault()
	if explicit.BudgetAlertFile != "/var/lib/huddlescope/alerts.json" {
		t.Errorf("explicit path must win, got %q", explicit.BudgetAlertFile)
	}

	disabled := Config{}
	disabled.applyBudgetAlertDefault()
	if disabled.BudgetAlertFile != "" {
		t.Errorf("disabled budget must keep no state file, got %q", disabled.BudgetAlertFile)
	}
}

// TestParseReadBudgetDegradation (issue #534): the opt-in degradation block
// configures defer_fraction and skip_when_exhausted; omitted keys keep the
// documented defaults (disabled, 0.90, true).
func TestParseReadBudgetDegradation(t *testing.T) {
	base := `
version: 1
enabled: true
quota: 100000000
target_per_day: 3333333
reserve: 10000000
cadence: 30m
rolling_window: 24h
warn_fraction: 0.6
danger_fraction: 0.75
critical_fraction: 0.9
window_start: "2026-12-01T00:00:00Z"
window_end: "2027-01-01T00:00:00Z"
`
	t.Run("full block", func(t *testing.T) {
		c := Config{ReadBudgetFile: writeReadBudget(t, base+`
degradation:
  enabled: true
  defer_fraction: 0.85
  skip_when_exhausted: false
`)}
		if err := c.parseReadBudget(); err != nil {
			t.Fatal(err)
		}
		d := c.ReadBudget.Degradation
		if !d.Enabled || d.DeferFraction != 0.85 || d.SkipWhenExhausted {
			t.Errorf("degradation block not parsed: %+v", d)
		}
		if err := c.ReadBudget.Validate(); err != nil {
			t.Errorf("parsed policy must validate: %v", err)
		}
	})
	t.Run("absent block keeps defaults", func(t *testing.T) {
		c := Config{ReadBudgetFile: writeReadBudget(t, base)}
		if err := c.parseReadBudget(); err != nil {
			t.Fatal(err)
		}
		d := c.ReadBudget.Degradation
		if d.Enabled || d.DeferFraction != readbudget.DefaultDeferFraction || !d.SkipWhenExhausted {
			t.Errorf("absent degradation block must keep defaults: %+v", d)
		}
	})
	t.Run("empty block keeps defaults", func(t *testing.T) {
		c := Config{ReadBudgetFile: writeReadBudget(t, base+"\ndegradation:\n")}
		if err := c.parseReadBudget(); err != nil {
			t.Fatal(err)
		}
		d := c.ReadBudget.Degradation
		if d.Enabled || d.DeferFraction != readbudget.DefaultDeferFraction || !d.SkipWhenExhausted {
			t.Errorf("empty degradation block must keep defaults: %+v", d)
		}
	})
	t.Run("partial keys keep defaults", func(t *testing.T) {
		c := Config{ReadBudgetFile: writeReadBudget(t, base+"\ndegradation:\n  enabled: true\n")}
		if err := c.parseReadBudget(); err != nil {
			t.Fatal(err)
		}
		d := c.ReadBudget.Degradation
		if !d.Enabled || d.DeferFraction != readbudget.DefaultDeferFraction || !d.SkipWhenExhausted {
			t.Errorf("partial degradation block must keep defaults: %+v", d)
		}
	})
}

// TestParseReadBudgetDegradationInvalid: a malformed degradation block is
// rejected at config load time (unknown keys, out-of-range fraction).
func TestParseReadBudgetDegradationInvalid(t *testing.T) {
	base := `
version: 1
enabled: true
quota: 100000000
reserve: 10000000
cadence: 30m
rolling_window: 24h
window_start: "2026-12-01T00:00:00Z"
window_end: "2027-01-01T00:00:00Z"
`
	cases := map[string]string{
		"fraction above one": base + "\ndegradation:\n  enabled: true\n  defer_fraction: 1.5\n",
		"fraction zero":      base + "\ndegradation:\n  enabled: true\n  defer_fraction: 0\n", // zero keeps the default -> valid; see below
		"unknown key":        base + "\ndegradation:\n  enabled: true\n  defer_always: true\n",
		"unknown top key":    base + "\ndegrade:\n  enabled: true\n",
		"fraction two":       base + "\ndegradation:\n  defer_fraction: 2\n",
	}
	for name, body := range cases {
		t.Run(name, func(t *testing.T) {
			c := Config{ReadBudgetFile: writeReadBudget(t, body)}
			err := c.parseReadBudget()
			if name == "fraction zero" {
				// An explicit zero keeps the documented default (never
				// rejected): the zero value means "unset".
				if err != nil {
					t.Fatalf("explicit zero defer_fraction must keep the default: %v", err)
				}
				if c.ReadBudget.Degradation.DeferFraction != readbudget.DefaultDeferFraction {
					t.Errorf("explicit zero must keep the default, got %v", c.ReadBudget.Degradation.DeferFraction)
				}
				return
			}
			if err == nil {
				t.Errorf("malformed degradation block %q must be rejected", name)
			}
		})
	}
}

// TestParseReadBudgetDegradationInertWithoutPolicy: a degradation block in
// a disabled policy parses but stays inert (DegradationFor yields the zero
// decision), so degradation is strictly opt-in (issue #534 AC-1).
func TestParseReadBudgetDegradationInertWithoutPolicy(t *testing.T) {
	c := Config{ReadBudgetFile: writeReadBudget(t, `
version: 1
enabled: false
quota: 100000000
reserve: 10000000
cadence: 30m
rolling_window: 24h
window_start: "2026-12-01T00:00:00Z"
window_end: "2027-01-01T00:00:00Z"
degradation:
  enabled: true
  defer_fraction: 0.9
`)}
	if err := c.parseReadBudget(); err != nil {
		t.Fatal(err)
	}
	if !c.ReadBudget.Degradation.Enabled {
		t.Fatal("degradation block should parse even under a disabled policy")
	}
	d := c.ReadBudget.DegradationFor(readbudget.Status{Enabled: true, RemainingAllowed: -1})
	if d.Active || d.Defer || d.Skip {
		t.Errorf("degradation under a disabled policy must be inert: %+v", d)
	}
}

// TestExampleReadBudgetDegradation (issue #534): the example file documents
// the opt-in degradation block as a working template.
func TestExampleReadBudgetDegradation(t *testing.T) {
	c := Config{ReadBudgetFile: filepath.Join("..", "..", "conf", "read-budget.example.yaml")}
	if err := c.parseReadBudget(); err != nil {
		t.Fatal(err)
	}
	d := c.ReadBudget.Degradation
	if !d.Enabled {
		t.Error("the example degradation block should be enabled to serve as a template")
	}
	if d.DeferFraction != 0.90 || !d.SkipWhenExhausted {
		t.Errorf("example degradation defaults drifted: %+v", d)
	}
}

// TestParseReadBudgetTelemetry (issue #535): the telemetry block configures
// bounded retries, the staleness horizon and the operator-defined fallback
// for unavailable usage telemetry. Absent keys keep the documented defaults;
// stale_after defaults to the rolling-window length.
func TestParseReadBudgetTelemetry(t *testing.T) {
	base := `
version: 1
enabled: true
quota: 100000000
reserve: 10000000
cadence: 30m
rolling_window: 12h
window_start: "2026-12-01T00:00:00Z"
window_end: "2027-01-01T00:00:00Z"
`
	t.Run("absent block keeps defaults", func(t *testing.T) {
		c := Config{ReadBudgetFile: writeReadBudget(t, base)}
		if err := c.parseReadBudget(); err != nil {
			t.Fatal(err)
		}
		tel := c.ReadBudget.Telemetry
		if tel.Retries != readbudget.DefaultTelemetryRetries {
			t.Errorf("retries = %d, want the default", tel.Retries)
		}
		if tel.RetryDelay != readbudget.DefaultTelemetryRetryDelay {
			t.Errorf("retry_delay = %s, want the default", tel.RetryDelay)
		}
		if tel.StaleAfter != 12*time.Hour {
			t.Errorf("stale_after = %s, want the rolling-window length (12h)", tel.StaleAfter)
		}
		if tel.OnUnavailable != readbudget.TelemetryFallbackWarn {
			t.Errorf("on_unavailable = %q, want warn", tel.OnUnavailable)
		}
	})
	t.Run("full block", func(t *testing.T) {
		c := Config{ReadBudgetFile: writeReadBudget(t, base+`
telemetry:
  retries: 4
  retry_delay: 500ms
  stale_after: 90m
  on_unavailable: skip
`)}
		if err := c.parseReadBudget(); err != nil {
			t.Fatal(err)
		}
		tel := c.ReadBudget.Telemetry
		if tel.Retries != 4 || tel.RetryDelay != 500*time.Millisecond {
			t.Errorf("retries/retry_delay not parsed: %+v", tel)
		}
		if tel.StaleAfter != 90*time.Minute {
			t.Errorf("stale_after = %s, want 90m", tel.StaleAfter)
		}
		if tel.OnUnavailable != readbudget.TelemetryFallbackSkip {
			t.Errorf("on_unavailable = %q, want skip", tel.OnUnavailable)
		}
	})
	t.Run("partial block keeps defaults for absent keys", func(t *testing.T) {
		c := Config{ReadBudgetFile: writeReadBudget(t, base+`
telemetry:
  on_unavailable: defer
`)}
		if err := c.parseReadBudget(); err != nil {
			t.Fatal(err)
		}
		tel := c.ReadBudget.Telemetry
		if tel.OnUnavailable != readbudget.TelemetryFallbackDefer {
			t.Errorf("on_unavailable = %q, want defer", tel.OnUnavailable)
		}
		if tel.Retries != readbudget.DefaultTelemetryRetries || tel.RetryDelay != readbudget.DefaultTelemetryRetryDelay {
			t.Errorf("absent keys must keep defaults: %+v", tel)
		}
		if tel.StaleAfter != 12*time.Hour {
			t.Errorf("stale_after = %s, want the rolling-window default", tel.StaleAfter)
		}
	})
	t.Run("explicit zero stale_after disables the staleness check", func(t *testing.T) {
		c := Config{ReadBudgetFile: writeReadBudget(t, base+`
telemetry:
  stale_after: 0s
`)}
		if err := c.parseReadBudget(); err != nil {
			t.Fatal(err)
		}
		if c.ReadBudget.Telemetry.StaleAfter != 0 {
			t.Errorf("stale_after = %s, want 0 (disabled)", c.ReadBudget.Telemetry.StaleAfter)
		}
	})
	t.Run("explicit zero retries disables retries", func(t *testing.T) {
		c := Config{ReadBudgetFile: writeReadBudget(t, base+`
telemetry:
  retries: 0
`)}
		if err := c.parseReadBudget(); err != nil {
			t.Fatal(err)
		}
		if c.ReadBudget.Telemetry.Retries != 0 {
			t.Errorf("retries = %d, want 0", c.ReadBudget.Telemetry.Retries)
		}
	})
}

// TestParseReadBudgetTelemetryInvalid: malformed telemetry configuration
// fails at load time, even when the budget policy is disabled — a typo must
// not stay latent.
func TestParseReadBudgetTelemetryInvalid(t *testing.T) {
	cases := []struct {
		name string
		body string
	}{
		{"retries above the bound", "telemetry:\n  retries: 6\n"},
		{"negative retries", "telemetry:\n  retries: -1\n"},
		{"negative retry delay", "telemetry:\n  retry_delay: -1s\n"},
		{"negative stale_after", "telemetry:\n  stale_after: -5m\n"},
		{"unknown fallback", "telemetry:\n  on_unavailable: panic\n"},
		{"unknown telemetry key", "telemetry:\n  retries: 2\n  bogus: 1\n"},
		{"unknown top-level key", "telemetryz:\n  retries: 2\n"},
		{"malformed retry_delay", "telemetry:\n  retry_delay: soon\n"},
		{"malformed stale_after", "telemetry:\n  stale_after: yesterday\n"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			body := "version: 1\nenabled: true\nquota: 100000000\nreserve: 10000000\nwindow_start: \"2026-12-01T00:00:00Z\"\nwindow_end: \"2027-01-01T00:00:00Z\"\n" + tc.body
			c := Config{ReadBudgetFile: writeReadBudget(t, body)}
			if err := c.parseReadBudget(); err == nil {
				t.Error("expected a load-time error")
			}
		})
	}
}

// TestParseReadBudgetTelemetryInertWithoutPolicy: a telemetry block under a
// disabled policy is still validated (typos fail) but changes no behaviour.
func TestParseReadBudgetTelemetryInertWithoutPolicy(t *testing.T) {
	c := Config{ReadBudgetFile: writeReadBudget(t, `
version: 1
enabled: false
quota: 100000000
telemetry:
  on_unavailable: skip
`)}
	if err := c.parseReadBudget(); err != nil {
		t.Fatal(err)
	}
	if c.ReadBudget.Enabled {
		t.Error("policy must stay disabled")
	}
	if c.ReadBudget.Telemetry.OnUnavailable != readbudget.TelemetryFallbackSkip {
		t.Error("telemetry block must still be parsed for validation")
	}

	bad := Config{ReadBudgetFile: writeReadBudget(t, `
version: 1
enabled: false
quota: 100000000
telemetry:
  on_unavailable: bogus
`)}
	if err := bad.parseReadBudget(); err == nil {
		t.Error("a malformed telemetry block must fail even under a disabled policy")
	}
}

// TestExampleReadBudgetTelemetry: the example file stays a valid template
// and documents the telemetry block.
func TestExampleReadBudgetTelemetry(t *testing.T) {
	c := Config{ReadBudgetFile: filepath.Join("..", "..", "conf", "read-budget.example.yaml")}
	if err := c.parseReadBudget(); err != nil {
		t.Fatal(err)
	}
	tel := c.ReadBudget.Telemetry
	if tel.Retries != readbudget.DefaultTelemetryRetries || tel.RetryDelay != readbudget.DefaultTelemetryRetryDelay {
		t.Errorf("example telemetry defaults drifted: %+v", tel)
	}
	if tel.StaleAfter != c.ReadBudget.RollingWindow {
		t.Errorf("example stale_after = %s, want the rolling window %s", tel.StaleAfter, c.ReadBudget.RollingWindow)
	}
	if tel.OnUnavailable != readbudget.TelemetryFallbackWarn {
		t.Errorf("example on_unavailable = %q, want warn", tel.OnUnavailable)
	}
}

// TestParseReadBudgetAppProxy (parent issue #431): the opt-in
// application-proxy usage source block. Absent block or keys keep the
// default (disabled); the explicit opt-in is parsed; the block stays inert
// without the rest of the policy.
func TestParseReadBudgetAppProxy(t *testing.T) {
	// Absent block: disabled.
	c := Config{ReadBudgetFile: writeReadBudget(t, `
version: 1
enabled: true
quota: 100000000
window_start: "2026-12-01T00:00:00Z"
window_end: "2027-01-01T00:00:00Z"
`)}
	if err := c.parseReadBudget(); err != nil {
		t.Fatal(err)
	}
	if c.ReadBudget.AppProxy.Enabled {
		t.Error("absent usage block must leave the app proxy disabled")
	}

	// Explicit opt-in.
	c = Config{ReadBudgetFile: writeReadBudget(t, `
version: 1
enabled: true
quota: 100000000
window_start: "2026-12-01T00:00:00Z"
window_end: "2027-01-01T00:00:00Z"
usage:
  app_proxy:
    enabled: true
`)}
	if err := c.parseReadBudget(); err != nil {
		t.Fatal(err)
	}
	if !c.ReadBudget.AppProxy.Enabled {
		t.Error("usage.app_proxy.enabled: true must opt in to the app proxy")
	}

	// Explicit opt-out inside the block.
	c = Config{ReadBudgetFile: writeReadBudget(t, `
version: 1
enabled: true
quota: 100000000
window_start: "2026-12-01T00:00:00Z"
window_end: "2027-01-01T00:00:00Z"
usage:
  app_proxy:
    enabled: false
`)}
	if err := c.parseReadBudget(); err != nil {
		t.Fatal(err)
	}
	if c.ReadBudget.AppProxy.Enabled {
		t.Error("usage.app_proxy.enabled: false must keep the app proxy disabled")
	}
}
