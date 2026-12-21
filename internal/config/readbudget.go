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
		// Degradation is the opt-in degradation block (issue #534). A
		// pointer keeps "block absent" distinguishable from "block present
		// but empty": absent leaves the policy disabled (never degrade).
		Degradation *struct {
			Enabled           *bool   `yaml:"enabled"`
			DeferFraction     float64 `yaml:"defer_fraction"`
			SkipWhenExhausted *bool   `yaml:"skip_when_exhausted"`
		} `yaml:"degradation"`
		// Telemetry is the telemetry resilience block (issue #535): bounded
		// retries for failed or stale usage fetches, the staleness horizon
		// and the fallback applied while the usage metric is unavailable.
		// Pointers keep "key absent" (apply the default) distinguishable
		// from "explicit zero/empty" (an operator choice).
		Telemetry *struct {
			Retries       *int    `yaml:"retries"`
			RetryDelay    *string `yaml:"retry_delay"`
			StaleAfter    *string `yaml:"stale_after"`
			OnUnavailable string  `yaml:"on_unavailable"`
		} `yaml:"telemetry"`
		// Usage is the opt-in usage-source block (parent issue #431):
		// the application-proxy source that drives the budget from the
		// application's own counters when no operator-provided usage file
		// is configured. The pointer keeps "block absent" (proxy disabled)
		// distinguishable from "block present".
		Usage *struct {
			AppProxy *struct {
				Enabled *bool `yaml:"enabled"`
			} `yaml:"app_proxy"`
		} `yaml:"usage"`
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

	// Issue #534: the opt-in degradation block. Absent block (or absent
	// keys) keep the documented defaults: degradation disabled, defer
	// fraction 0.90, skip when exhausted true. An explicit zero defer
	// fraction keeps the default (Validate rejects it); a malformed
	// fraction is rejected by Policy.Validate below.
	if raw.Degradation != nil {
		if raw.Degradation.Enabled != nil {
			policy.Degradation.Enabled = *raw.Degradation.Enabled
		}
		if raw.Degradation.DeferFraction != 0 {
			policy.Degradation.DeferFraction = raw.Degradation.DeferFraction
		}
		if raw.Degradation.SkipWhenExhausted != nil {
			policy.Degradation.SkipWhenExhausted = *raw.Degradation.SkipWhenExhausted
		}
		// An out-of-range fraction is a config error even when the block is
		// not enabled yet: a typo must fail at load time, not stay latent.
		// (An explicit zero keeps the default and is never rejected.)
		if df := policy.Degradation.DeferFraction; df <= 0 || df > 1 {
			return fmt.Errorf("read-budget file %q: degradation defer_fraction must be in (0, 1] (got %v)", c.ReadBudgetFile, df)
		}
	}

	// Issue #535: the telemetry resilience block. Absent keys keep the
	// documented defaults (two bounded retries, two-second delay, warn
	// fallback). stale_after defaults to the rolling-window length: usage
	// data older than one billing window is stale; an explicit zero
	// disables the staleness check.
	staleAfterUnset := true
	if raw.Telemetry != nil {
		if raw.Telemetry.Retries != nil {
			policy.Telemetry.Retries = *raw.Telemetry.Retries
		}
		if raw.Telemetry.RetryDelay != nil {
			d, err := time.ParseDuration(*raw.Telemetry.RetryDelay)
			if err != nil {
				return fmt.Errorf("read-budget file %q: invalid telemetry retry_delay: %w", c.ReadBudgetFile, err)
			}
			policy.Telemetry.RetryDelay = d
		}
		if raw.Telemetry.StaleAfter != nil {
			staleAfterUnset = false
			d, err := time.ParseDuration(*raw.Telemetry.StaleAfter)
			if err != nil {
				return fmt.Errorf("read-budget file %q: invalid telemetry stale_after: %w", c.ReadBudgetFile, err)
			}
			policy.Telemetry.StaleAfter = d
		}
		if raw.Telemetry.OnUnavailable != "" {
			policy.Telemetry.OnUnavailable = raw.Telemetry.OnUnavailable
		}
		// A malformed telemetry block is a config error even when the
		// budget policy is disabled: a typo must fail at load time.
		if err := policy.Telemetry.Validate(); err != nil {
			return fmt.Errorf("read-budget file %q: %w", c.ReadBudgetFile, err)
		}
	}
	if staleAfterUnset {
		policy.Telemetry.StaleAfter = policy.RollingWindow
	}

	// Parent issue #431: the opt-in application-proxy usage source. Absent
	// block keeps the default (disabled): a missing usage file means "no
	// usage source" and the budget stays blind rather than silently
	// budgeting against an undercounting estimate.
	if raw.Usage != nil && raw.Usage.AppProxy != nil && raw.Usage.AppProxy.Enabled != nil {
		policy.AppProxy.Enabled = *raw.Usage.AppProxy.Enabled
	}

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
