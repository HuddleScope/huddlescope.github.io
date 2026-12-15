package config

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/HuddleScope/huddlescope.github.io/internal/readbudget"
)

// parseReadBudget loads ReadBudgetFile (default conf/read-budget.yaml, issue
// #532 / DB-PERF-07b). A missing file leaves the policy disabled
// (readbudget.DefaultPolicy): no quota, target or window is invented, so a
// deployment without the file behaves exactly as before the ticket. A
// malformed file or an invalid policy is an error, so a broken budget change
// never reaches a pipeline run.
//
// The billing window is an operator input: the reset instant comes from
// window_start/window_end, never from a date hardcoded in code, so a
// provider reset change is a configuration change.
func (c *Config) parseReadBudget() error {
	if c.ReadBudgetFile == "" {
		c.ReadBudgetFile = defaultReadBudgetFile
	}
	c.ReadBudget = readbudget.DefaultPolicy()
	data, err := os.ReadFile(c.ReadBudgetFile) // #nosec G304: operator-provided config path
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("failed to read read-budget file %q: %w", c.ReadBudgetFile, err)
	}
	var raw struct {
		Version          string  `yaml:"version"`
		Enabled          *bool   `yaml:"enabled"`
		Quota            int64   `yaml:"quota"`
		TargetPerDay     int64   `yaml:"target_per_day"`
		Reserve          int64   `yaml:"reserve"`
		Cadence          string  `yaml:"cadence"`
		RollingWindow    string  `yaml:"rolling_window"`
		WarnFraction     float64 `yaml:"warn_fraction"`
		DangerFraction   float64 `yaml:"danger_fraction"`
		CriticalFraction float64 `yaml:"critical_fraction"`
		WindowStart      string  `yaml:"window_start"`
		WindowEnd        string  `yaml:"window_end"`
	}
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(&raw); err != nil {
		if errors.Is(err, io.EOF) {
			// An empty file carries no policy: keep the defaults.
			return nil
		}
		return fmt.Errorf("failed to parse read-budget file %q: %w", c.ReadBudgetFile, err)
	}

	policy := readbudget.DefaultPolicy()
	if raw.Enabled != nil {
		policy.Enabled = *raw.Enabled
	}
	policy.Quota = raw.Quota
	policy.TargetPerDay = raw.TargetPerDay
	policy.Reserve = raw.Reserve
	if raw.Cadence != "" {
		d, err := time.ParseDuration(raw.Cadence)
		if err != nil {
			return fmt.Errorf("read-budget file %q: invalid cadence %q: %w", c.ReadBudgetFile, raw.Cadence, err)
		}
		policy.Cadence = d
	}
	if raw.RollingWindow != "" {
		d, err := time.ParseDuration(raw.RollingWindow)
		if err != nil {
			return fmt.Errorf("read-budget file %q: invalid rolling_window %q: %w", c.ReadBudgetFile, raw.RollingWindow, err)
		}
		policy.RollingWindow = d
	}
	// Zero fractions keep the documented defaults (0.60/0.75/0.90); an
	// explicit zero is invalid and Validate rejects it.
	if raw.WarnFraction != 0 {
		policy.WarnFraction = raw.WarnFraction
	}
	if raw.DangerFraction != 0 {
		policy.DangerFraction = raw.DangerFraction
	}
	if raw.CriticalFraction != 0 {
		policy.CriticalFraction = raw.CriticalFraction
	}
	start, err := parseBudgetInstant(raw.WindowStart)
	if err != nil {
		return fmt.Errorf("read-budget file %q: invalid window_start: %w", c.ReadBudgetFile, err)
	}
	policy.WindowStart = start
	end, err := parseBudgetInstant(raw.WindowEnd)
	if err != nil {
		return fmt.Errorf("read-budget file %q: invalid window_end: %w", c.ReadBudgetFile, err)
	}
	policy.WindowEnd = end

	if err := policy.Validate(); err != nil {
		return fmt.Errorf("read-budget file %q: %w", c.ReadBudgetFile, err)
	}
	c.ReadBudget = policy
	return nil
}

// parseBudgetInstant parses a billing-window instant: RFC 3339, or a bare
// UTC date (2006-01-02) read as midnight. An empty string yields the zero
// time (the instant is unset).
func parseBudgetInstant(value string) (time.Time, error) {
	if value == "" {
		return time.Time{}, nil
	}
	if t, err := time.Parse(time.RFC3339, value); err == nil {
		return t.UTC(), nil
	}
	if t, err := time.Parse("2006-01-02", value); err == nil {
		return t.UTC(), nil
	}
	return time.Time{}, fmt.Errorf("%q is neither RFC 3339 nor a UTC date", value)
}

// applyBudgetAlertDefault defaults the budget-alert state file when the
// read-consumption budget is enabled and no file was configured (issue
// #533). An explicitly configured path is never overridden, and a disabled
// budget keeps no state file.
func (c *Config) applyBudgetAlertDefault() {
	if c.BudgetAlertFile == "" && c.ReadBudget.Enabled {
		c.BudgetAlertFile = defaultBudgetAlertFile
	}
}
