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
