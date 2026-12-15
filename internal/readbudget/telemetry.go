package readbudget

import (
	"fmt"
	"time"
)

// Telemetry fallback behaviours for unavailable usage telemetry (issue
// #535, DB-PERF-07e). Unknown usage is never treated as zero: the fallback
// decides how conservative the pipeline becomes while the usage metric is
// missing.
const (
	// TelemetryFallbackWarn keeps the pre-#535 behaviour: a visible warning
	// is printed, the budget section is omitted from every surface and the
	// cycle runs normally. No budget numbers are invented.
	TelemetryFallbackWarn = "warn"
	// TelemetryFallbackDefer treats an unavailable metric like a tight
	// budget: non-essential work (image preparation) is deferred while the
	// essential pipeline still runs.
	TelemetryFallbackDefer = "defer"
	// TelemetryFallbackSkip is the most conservative option: a cycle with
	// unavailable telemetry is skipped entirely (recorded as a
	// skipped_budget run), preserving the last-known-good site until the
	// next cycle.
	TelemetryFallbackSkip = "skip"
)

// Default values for the telemetry policy.
const (
	// DefaultTelemetryRetries is the number of additional fetch attempts
	// after the first one fails or yields a stale metric. The bound keeps a
	// broken usage source from stalling a cycle indefinitely; deterministic
	// errors (missing file, parse failure, permission denied) consume the
	// retries harmlessly.
	DefaultTelemetryRetries = 2
	// DefaultTelemetryRetryDelay is the pause between telemetry attempts.
	DefaultTelemetryRetryDelay = 2 * time.Second
)

// MaxTelemetryRetries bounds the retry configuration so a typo cannot turn
// the bounded retry into an unbounded one.
const MaxTelemetryRetries = 5

// Telemetry is the operator-defined telemetry policy (issue #535): how
// often a failed or stale usage fetch is retried, when a metric is treated
// as stale, and which fallback applies while the metric is unavailable.
//
// The policy is inert unless the budget policy is enabled, and the
// fallback never fabricates a number: "warn" omits the budget entirely,
// while "defer" and "skip" act conservatively on the missing data.
type Telemetry struct {
	// Retries is the number of additional attempts after the first failed
	// or stale fetch. It must be in [0, MaxTelemetryRetries].
	Retries int
	// RetryDelay is the pause between attempts. It must not be negative.
	RetryDelay time.Duration
	// StaleAfter is the age beyond which a usage metric is downgraded to
	// stale confidence and the fetch is retried (an operator updater may
	// land a fresh reading mid-window). Zero disables the staleness check.
	// When the configuration omits it, the policy's rolling window length
	// is the default: usage data older than one billing window is stale.
	StaleAfter time.Duration
	// OnUnavailable is the fallback applied when the metric is unavailable
	// after all retries (fetch failure, or a snapshot without a rows_read
	// metric). One of warn, defer or skip; the default is warn.
	OnUnavailable string
}

// DefaultTelemetry returns the zero-configuration telemetry policy: two
// bounded retries with a two-second delay, staleness checked against the
// caller-supplied window (StaleAfter zero here; the loader substitutes the
// rolling window length), and the warn fallback.
func DefaultTelemetry() Telemetry {
	return Telemetry{
		Retries:       DefaultTelemetryRetries,
		RetryDelay:    DefaultTelemetryRetryDelay,
		StaleAfter:    0,
		OnUnavailable: TelemetryFallbackWarn,
	}
}

// Validate reports whether the telemetry policy is well-formed. The zero
// value is valid (it means "defaults applied elsewhere"); an explicit
// out-of-range configuration is rejected.
func (t Telemetry) Validate() error {
	if t.Retries < 0 || t.Retries > MaxTelemetryRetries {
		return fmt.Errorf("readbudget: telemetry retries must be in [0, %d] (got %d)", MaxTelemetryRetries, t.Retries)
	}
	if t.RetryDelay < 0 {
		return fmt.Errorf("readbudget: telemetry retry_delay must not be negative (got %s)", t.RetryDelay)
	}
	if t.StaleAfter < 0 {
		return fmt.Errorf("readbudget: telemetry stale_after must not be negative (got %s)", t.StaleAfter)
	}
	switch t.OnUnavailable {
	case "", TelemetryFallbackWarn, TelemetryFallbackDefer, TelemetryFallbackSkip:
		return nil
	default:
		return fmt.Errorf("readbudget: telemetry on_unavailable must be one of %q, %q, %q (got %q)",
			TelemetryFallbackWarn, TelemetryFallbackDefer, TelemetryFallbackSkip, t.OnUnavailable)
	}
}
