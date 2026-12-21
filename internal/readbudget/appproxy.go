package readbudget

// This file adds the opt-in application-proxy usage source (parent issue
// #431, DB-PERF-07): when no operator-provided usage file is configured,
// the budget may be driven by the application's own consumption counters
// instead of staying blind. The proxy is an ESTIMATE, never a provider-
// billed count: it only tracks the statements the application explicitly
// instruments, so it undercounts total billed reads (feeds, exports run by
// other processes, ad-hoc queries and the provider's own overhead are
// invisible to it).
//
// Honesty rules (from #431) constrain this block:
//
//   - The proxy source is clearly labelled Estimated on every metric it
//     produces; it can never be confused with an Observed reading.
//   - Zero observed activity is reported as Unavailable, never as an
//     estimated zero: unknown usage is not zero.
//   - Enabling the proxy never changes billing, never enables overages and
//     never upgrades a plan; it only changes where the budget numbers come
//     from, and every surface carries the provenance.

// AppProxy is the opt-in application-proxy usage source policy (parent
// issue #431). It is inert unless both the budget policy and the app-proxy
// block are enabled, and it only applies when no operator-provided usage
// file is configured: the operator file remains the preferred source
// because it reflects the provider's billed window total across all
// consumers. A deployment without the block behaves exactly as before.
type AppProxy struct {
	// Enabled opts in to the application-proxy usage source. Default
	// false: without an explicit opt-in, a missing usage file means "no
	// usage source" and the budget stays blind rather than silently
	// budgeting against an undercounting estimate.
	Enabled bool
}

// DefaultAppProxy returns the zero-configuration app-proxy policy:
// disabled. It is valid whether or not it is enabled.
func DefaultAppProxy() AppProxy {
	return AppProxy{Enabled: false}
}
