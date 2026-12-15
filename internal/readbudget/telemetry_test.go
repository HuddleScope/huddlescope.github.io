package readbudget

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestDefaultTelemetry pins the zero-configuration telemetry policy: bounded
// retries with a small delay, no staleness opinion of its own (the loader
// substitutes the rolling window length) and the warn fallback — the
// pre-#535 behaviour, so an operator who never touches the telemetry block
// gets no behaviour change.
func TestDefaultTelemetry(t *testing.T) {
	tel := DefaultTelemetry()
	assert.Equal(t, DefaultTelemetryRetries, tel.Retries)
	assert.Equal(t, DefaultTelemetryRetryDelay, tel.RetryDelay)
	assert.Equal(t, time.Duration(0), tel.StaleAfter, "the loader substitutes the rolling window")
	assert.Equal(t, TelemetryFallbackWarn, tel.OnUnavailable)
	assert.NoError(t, tel.Validate())
}

// TestTelemetryValidate covers the bounds that keep a typo from turning the
// bounded retry into an unbounded one, and the fallback vocabulary.
func TestTelemetryValidate(t *testing.T) {
	// The zero value is valid: it means "defaults applied elsewhere".
	assert.NoError(t, Telemetry{}.Validate())

	valid := []Telemetry{
		{Retries: 0, OnUnavailable: TelemetryFallbackWarn},
		{Retries: MaxTelemetryRetries, RetryDelay: time.Second, OnUnavailable: TelemetryFallbackDefer},
		{Retries: 1, RetryDelay: 0, StaleAfter: time.Hour, OnUnavailable: TelemetryFallbackSkip},
		{Retries: 2, RetryDelay: 2 * time.Second, OnUnavailable: ""}, // empty means the default (warn)
	}
	for i, tel := range valid {
		assert.NoError(t, tel.Validate(), "case %d", i)
	}

	invalid := []struct {
		name string
		tel  Telemetry
	}{
		{"negative retries", Telemetry{Retries: -1}},
		{"retries above the bound", Telemetry{Retries: MaxTelemetryRetries + 1}},
		{"negative retry delay", Telemetry{RetryDelay: -time.Second}},
		{"negative stale_after", Telemetry{StaleAfter: -time.Hour}},
		{"unknown fallback", Telemetry{OnUnavailable: "panic"}},
		{"misspelled fallback", Telemetry{OnUnavailable: "Warn"}},
	}
	for _, tc := range invalid {
		err := tc.tel.Validate()
		require.Error(t, err, tc.name)
		assert.Contains(t, err.Error(), "readbudget: telemetry")
	}
}

// TestTelemetryStaleAfterZeroDisables checks the documented meaning of a
// zero StaleAfter: the staleness check is off (the runner compares against
// the zero duration only when the operator explicitly disables it — the
// loader substitutes the rolling window when the key is absent).
func TestTelemetryStaleAfterZeroDisables(t *testing.T) {
	tel := Telemetry{Retries: 1, OnUnavailable: TelemetryFallbackWarn}
	assert.NoError(t, tel.Validate(), "zero stale_after is a valid, explicit disable")
	assert.Equal(t, time.Duration(0), tel.StaleAfter)
}
