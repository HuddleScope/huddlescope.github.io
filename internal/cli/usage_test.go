package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/HuddleScope/huddlescope.github.io/internal/config"
	"github.com/HuddleScope/huddlescope.github.io/internal/readbudget"
)

// Issue #533 (DB-PERF-07c): the `usage` CLI command is the operator-facing
// verification surface for the read-consumption budget.

func usageTestDeps(cfg config.Config) *Deps {
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	return NewDeps(
		WithLoadConfig(func(string, config.Overrides) (config.Config, error) { return cfg, nil }),
		WithNow(func() time.Time { return now }),
	)
}

func runUsageCLI(t *testing.T, d *Deps, args ...string) (string, error) {
	t.Helper()
	var out strings.Builder
	cmd := NewUsageCommand(d)
	cmd.SetOut(&out)
	cmd.SetErr(&strings.Builder{})
	cmd.SetArgs(args)
	err := cmd.Execute()
	return out.String(), err
}

func usageBudgetPolicy() readbudget.Policy {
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

func TestUsageCommandDisabled(t *testing.T) {
	d := usageTestDeps(config.Config{ReadBudget: readbudget.DefaultPolicy()})
	out, err := runUsageCLI(t, d)
	require.NoError(t, err)
	assert.Contains(t, out, "read-consumption budget: disabled")
}

func TestUsageCommandPolicyOnly(t *testing.T) {
	d := usageTestDeps(config.Config{ReadBudget: usageBudgetPolicy()})
	out, err := runUsageCLI(t, d)
	require.NoError(t, err)
	assert.Contains(t, out, "quota: 100000000 reads per window")
	assert.Contains(t, out, "target: 3333333 reads/day")
	assert.Contains(t, out, "cadence: 30m0s")
	assert.Contains(t, out, "thresholds: warn 60% / danger 75% / critical 90%")
	assert.Contains(t, out, "window: 2026-12-01T00:00:00Z .. 2027-01-01T00:00:00Z (reset)")
	assert.Contains(t, out, "usage source: none configured")
}

func TestUsageCommandWithUsageFile(t *testing.T) {
	usagePath := filepath.Join(t.TempDir(), "usage.json")
	body, err := json.Marshal(map[string]any{
		"observed_at": "2026-12-20T06:00:00Z",
		"rows_read":   95_000_000,
	})
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(usagePath, body, 0o600))

	d := usageTestDeps(config.Config{ReadBudget: usageBudgetPolicy()})
	out, err := runUsageCLI(t, d, "--usage-file", usagePath)
	require.NoError(t, err)
	assert.Contains(t, out, "budget status:")
	assert.Contains(t, out, "read budget: level=critical")
	assert.Contains(t, out, "consumed=95000000/100000000")
	assert.Contains(t, out, "remaining=-5000000")
	assert.Contains(t, out, "reset=2027-01-01T00:00:00Z")
	assert.Contains(t, out, "metric=operator@2026-12-20T06:00:00Z(observed)")
	assert.Contains(t, out, "WARNING: the budget is projected to exhaust before the reset")
	// The payload carries budget numbers and provenance only.
	for _, secret := range []string{"token", "secret", "password"} {
		assert.False(t, strings.Contains(strings.ToLower(out), secret), "usage output must not carry %q", secret)
	}
}

func TestUsageCommandMissingUsageFile(t *testing.T) {
	d := usageTestDeps(config.Config{ReadBudget: usageBudgetPolicy()})
	_, err := runUsageCLI(t, d, "--usage-file", filepath.Join(t.TempDir(), "missing.json"))
	require.Error(t, err)
}

func TestUsageCommandRegisteredOnRoot(t *testing.T) {
	root := NewRootCommand()
	var found bool
	for _, cmd := range root.Commands() {
		if cmd.Name() == "usage" {
			found = true
			break
		}
	}
	assert.True(t, found, "the usage command must be registered on the root command")
}
