package runner

import (
	"context"
	"fmt"
	"io"
	"time"

	"github.com/HuddleScope/huddlescope.github.io/internal/application"
	"github.com/HuddleScope/huddlescope.github.io/internal/budgetalert"
	"github.com/HuddleScope/huddlescope.github.io/internal/config"
	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
	"github.com/HuddleScope/huddlescope.github.io/internal/readbudget"
	"github.com/HuddleScope/huddlescope.github.io/internal/usage"
)

// This file wires the read-consumption budget engine (issue #532) into the
// operator-facing surfaces (issue #533, DB-PERF-07c): the run log (stderr),
// the heartbeat file and the `usage` CLI command.
//
// Budget reporting is strictly best-effort: it never changes a run's exit
// code. The evaluation reads the operator-provided usage file (the only
// source that reflects the BILLED window total across consumers), computes
// the status with the pure internal/readbudget engine, deduplicates alerts
// through internal/budgetalert against the persisted alert state, and
// returns the heartbeat section. No credential ever enters any of these
// surfaces: the usage file, the alert state file and the heartbeat budget
// section all carry budget numbers, times and telemetry provenance only.

// budgetEvaluation is the outcome of one budget evaluation.
type budgetEvaluation struct {
	// Status is the computed budget status; zero when the budget is
	// disabled or no usage source is configured.
	Status readbudget.Status
	// Decision is the opt-in degradation decision for this evaluation
	// (issue #534 / DB-PERF-07d): the zero decision when the budget, the
	// degradation policy or the status is disabled. Issue #535 extends the
	// same surface to the telemetry fallback: when the usage metric is
	// unavailable and on_unavailable is defer or skip, the decision carries
	// that fallback with reason "telemetry_unavailable".
	Decision readbudget.DegradationDecision
	// Unavailable reports that the usage metric could not be fetched (or
	// carries no rows_read value) even after the bounded retries, and the
	// operator-defined telemetry fallback (issue #535) applied instead of
	// a status. No budget numbers exist in that case, so no budget section
	// is written to any surface and nothing is invented.
	Unavailable bool
	// Alerts are the alerts that fire now, already deduplicated against
	// the persisted state (nil for stateless evaluations).
	Alerts []budgetalert.Alert
	// Metric is the telemetry provenance of the consumption number.
	Metric budgetalert.MetricInfo
}

// appCountersFrom maps the application's aggregate statement
// instrumentation (parent issue #431) onto the usage ProxySource counters.
// The counters are application-side estimates: they only track the
// statements the application instruments, so they undercount provider-billed
// reads and every metric derived from them stays labelled Estimated.
func appCountersFrom(app *application.Application) func() usage.Counters {
	return func() usage.Counters {
		s := app.Consumption()
		return usage.Counters{
			StoryReads:         s.RowsRead,
			StoryWrites:        s.RowsWritten,
			StatementsExecuted: s.Statements,
		}
	}
}

// evaluateBudget computes the read-consumption budget status for a run,
// fires the deduplicated alerts and persists the updated dedup state.
//
// The window-to-date billed total comes from the configured usage source
// (cfg.UsageOperatorFile, the operator-provided JSON snapshot from
// internal/usage). The burn rate is derived between consecutive
// observations persisted in the alert state file; with no previous
// observation no rate is invented (BurnPerDay stays zero and the projection
// equals the consumed total). pipelineReads attributes this run's own story
// loads to the pipeline share; everything else the source reports counts as
// other consumers.
//
// A disabled policy or a missing usage source yields a zero evaluation: the
// surfaces then report "budget disabled / no usage source" rather than
// fabricating numbers.
func (r *Runner) evaluateBudget(ctx context.Context, cfg config.Config, pipelineReads int64, now time.Time) (budgetEvaluation, error) {
	store := budgetalert.NewStore(cfg.BudgetAlertFile)
	state, err := loadAlertState(r.err, store)
	if err != nil {
		return budgetEvaluation{}, err
	}
	eval, err := r.computeBudget(ctx, cfg, pipelineReads, now, state)
	if err != nil {
		return eval, err
	}
	if !eval.Status.Enabled {
		return eval, nil
	}
	alerter := budgetalert.NewAlerter(state)
	eval.Alerts = alerter.Evaluate(eval.Status, &eval.Metric)
	alerter.Observe(eval.Status.Consumed, eval.Metric.ObservedAt)
	if serr := store.Save(alerter.State()); serr != nil {
		_, _ = fmt.Fprintf(r.err, "Warning: %v\n", serr)
	}
	return eval, nil
}

// computeBudget is the shared computation: it reads the usage source,
// derives the burn rate from the persisted state and runs the pure budget
// engine. It never writes anything, so verification commands (`usage`) can
// use it without perturbing the run alerts.
func (r *Runner) computeBudget(ctx context.Context, cfg config.Config, pipelineReads int64, now time.Time, state budgetalert.State) (budgetEvaluation, error) {
	eval := budgetEvaluation{}
	if !cfg.ReadBudget.Enabled {
		return eval, nil
	}
	// Usage-source selection (parent issue #431): the operator-provided
	// usage file remains the preferred source because it reflects the
	// provider's billed window total across all consumers. Only when it is
	// not configured AND the operator explicitly opted in to the
	// application proxy (usage.app_proxy.enabled) does the budget fall
	// back to the live application counters — clearly labelled Estimated
	// on every surface. Without either, there is no usage source and the
	// budget stays blind: an undercounting estimate is never substituted
	// silently.
	var source usage.UsageSource
	switch {
	case cfg.UsageOperatorFile != "":
		source = &usage.OperatorSource{Path: cfg.UsageOperatorFile, Now: r.now}
	case cfg.ReadBudget.AppProxy.Enabled && r.appUsageCounters != nil:
		source = &usage.ProxySource{Counters: r.appUsageCounters, Now: r.now}
	default:
		return eval, nil
	}
	tel := cfg.ReadBudget.Telemetry
	snapshot, stale, err := fetchUsageWithRetries(ctx, source, tel, now)
	if err != nil {
		// Telemetry unavailable after the bounded retries: apply the
		// operator-defined fallback (issue #535). Unknown usage is never
		// treated as zero — "warn" omits the budget entirely, while
		// "defer"/"skip" act conservatively on the missing data.
		sourceLabel := source.Name()
		if cfg.UsageOperatorFile != "" {
			sourceLabel = cfg.UsageOperatorFile
		}
		return r.budgetUnavailable(cfg, fmt.Errorf("read usage source %q: %w", sourceLabel, err))
	}
	rowsRead, ok := snapshot.Metric(usage.MetricRowsRead)
	if !ok || rowsRead.Confidence == usage.ConfidenceUnavailable {
		// Defensive: fetchUsageWithRetries already rejects snapshots
		// without a usable rows_read metric.
		return r.budgetUnavailable(cfg, fmt.Errorf("usage source %q reports no rows_read metric", source.Name()))
	}
	// Staleness (issue #535): a metric older than the operator's
	// stale_after horizon (or natively reported stale) keeps a visible
	// warning and honest stale provenance. Stale data is still real data:
	// the budget math keeps using the last known reading rather than
	// discarding it or pretending it is zero.
	confidence := rowsRead.Effective(now, tel.StaleAfter)
	if confidence == usage.ConfidenceStale || stale {
		confidence = usage.ConfidenceStale
		observed := rowsRead.ObservedAt.UTC().Format(time.RFC3339)
		if tel.StaleAfter > 0 {
			_, _ = fmt.Fprintf(r.err, "Warning: usage metric is stale (observed %s, older than stale_after %s); budget math uses the last known reading\n", observed, tel.StaleAfter)
		} else {
			_, _ = fmt.Fprintf(r.err, "Warning: usage metric is stale (observed %s); budget math uses the last known reading\n", observed)
		}
	}
	eval.Metric = budgetalert.MetricInfo{
		Source:     rowsRead.Source,
		ObservedAt: rowsRead.ObservedAt,
		Confidence: confidence.String(),
	}

	// Derive the burn rate between the previous persisted observation and
	// this snapshot. With no previous observation the rate stays zero and
	// the projection equals the consumed total (no invented rate).
	var burn readbudget.Burn
	if prevAt, perr := time.Parse(time.RFC3339, state.PrevTotalAt); perr == nil {
		if perDay, ok := budgetalert.BurnFromObservations(state.PrevTotalReads, prevAt, rowsRead.Value, rowsRead.ObservedAt); ok {
			burn.PerDay = perDay
		}
	}

	consumption := readbudget.Consumption{
		TotalReads:    rowsRead.Value,
		PipelineReads: pipelineReads,
	}
	if consumption.PipelineReads > consumption.TotalReads {
		// The run's own counter cannot exceed the billed window total; keep
		// the attribution honest rather than inflating the pipeline share.
		consumption.PipelineReads = consumption.TotalReads
	}

	status, err := readbudget.Evaluate(cfg.ReadBudget, now, consumption, burn)
	if err != nil {
		return eval, fmt.Errorf("evaluate read budget: %w", err)
	}
	eval.Status = status
	// Issue #534: the pure degradation decision for this cycle. Computed
	// here so every consumer (reporting, heartbeat, export) sees the same
	// decision from the same status.
	eval.Decision = cfg.ReadBudget.DegradationFor(status)
	return eval, nil
}

// fetchUsageWithRetries fetches the usage snapshot with bounded retries
// (issue #535, DB-PERF-07e). A failed fetch or a stale rows_read metric is
// retried up to tel.Retries additional times with tel.RetryDelay between
// attempts: deterministic errors (missing file, parse failure, permission
// denied) consume the retries harmlessly, while a transient failure — or an
// operator updater landing a fresh reading mid-window — recovers within the
// same cycle. The bound keeps a broken usage source from stalling a cycle
// indefinitely.
//
// The result distinguishes three outcomes: a fresh snapshot (stale=false,
// err=nil); a snapshot whose rows_read metric is stale per the telemetry
// policy (stale=true, err=nil — the reading is real but old, and the caller
// warns and keeps using it); or no usable snapshot (err set — the caller
// applies the operator-defined fallback). A stale reading observed on any
// attempt wins over a later fetch error: the cycle still has usable data.
func fetchUsageWithRetries(ctx context.Context, source usage.UsageSource, tel readbudget.Telemetry, now time.Time) (snapshot usage.Snapshot, stale bool, err error) {
	attempts := tel.Retries + 1
	if attempts < 1 {
		attempts = 1
	}
	var lastErr error
	for i := 0; i < attempts; i++ {
		if i > 0 && tel.RetryDelay > 0 {
			time.Sleep(tel.RetryDelay)
		}
		snap, ferr := source.Fetch(ctx)
		if ferr != nil {
			lastErr = ferr
			continue
		}
		rowsRead, ok := snap.Metric(usage.MetricRowsRead)
		if !ok || rowsRead.Confidence == usage.ConfidenceUnavailable {
			lastErr = fmt.Errorf("usage source %q reports no rows_read metric", source.Name())
			continue
		}
		if rowsRead.Effective(now, tel.StaleAfter) == usage.ConfidenceStale {
			// Stale: remember it and retry — a fresher reading may land.
			snapshot, stale, lastErr = snap, true, nil
			continue
		}
		return snap, false, nil
	}
	if stale {
		return snapshot, true, nil
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("usage source %q returned no usable snapshot", source.Name())
	}
	return usage.Snapshot{}, false, lastErr
}

// budgetUnavailable maps a failed usage evaluation onto the operator-defined
// telemetry fallback (issue #535). The "warn" fallback (the default) keeps
// the pre-#535 behaviour: the error propagates, the caller prints a visible
// warning and the cycle runs without a budget section — no number is ever
// invented. "defer" and "skip" fold into the same degradation-decision
// surface as budget-driven degradation, with the stable reason
// "telemetry_unavailable".
func (r *Runner) budgetUnavailable(cfg config.Config, err error) (budgetEvaluation, error) {
	switch cfg.ReadBudget.Telemetry.OnUnavailable {
	case readbudget.TelemetryFallbackDefer:
		return budgetEvaluation{
			Unavailable: true,
			Decision: readbudget.DegradationDecision{
				Active: true, Defer: true,
				Reason: readbudget.DegradationReasonTelemetryUnavailable,
			},
		}, nil
	case readbudget.TelemetryFallbackSkip:
		return budgetEvaluation{
			Unavailable: true,
			Decision: readbudget.DegradationDecision{
				Active: true, Skip: true,
				Reason: readbudget.DegradationReasonTelemetryUnavailable,
			},
		}, nil
	default:
		return budgetEvaluation{}, err
	}
}

// loadAlertState reads the persisted dedup state. A malformed state file is
// a warning, not a failure: the caller proceeds with fresh state (alerts may
// re-fire once, which is the safe direction).
func loadAlertState(errOut io.Writer, store *budgetalert.Store) (budgetalert.State, error) {
	state, err := store.Load()
	if err != nil {
		_, _ = fmt.Fprintf(errOut, "Warning: %v; starting fresh alert state\n", err)
		return budgetalert.State{}, nil
	}
	return state, nil
}

// reportBudget evaluates the read-consumption budget, prints the alerts and
// the remaining-budget line to the run log, and returns the heartbeat
// section (nil when the budget is disabled or no usage source is
// configured). Best-effort: errors are logged as warnings, never fatal.
//
// When pre is non-nil it is the pre-check evaluation already performed for
// this cycle (issue #535): the alert state machine ran and the observation
// was persisted exactly once there, so the reporting phase must not re-run
// them. Re-evaluating would re-feed the state machine (alerts silently
// consumed without printing, since Step 0 only prints on the skip path)
// and would recompute the burn against the cycle's own persisted
// observation (zero span, hence zero burn) — the run-log line and the
// heartbeat would then carry no projection at all. The status is only
// re-derived here with this run's pipeline attribution; nothing is
// re-fetched, re-alerted or re-persisted.
//
// When pre is nil (paths without a pre-check, e.g. the export
// re-projection), a full evaluation is performed as before.
func (r *Runner) reportBudget(ctx context.Context, cfg config.Config, pipelineReads int64, now time.Time, pre *budgetEvaluation) *domain.HeartbeatBudget {
	if !cfg.ReadBudget.Enabled {
		return nil
	}
	if pre == nil {
		eval, err := r.evaluateBudget(ctx, cfg, pipelineReads, now)
		if err != nil {
			_, _ = fmt.Fprintf(r.err, "Warning: read-consumption budget: %v\n", err)
			return nil
		}
		return r.finishBudgetReport(eval)
	}
	eval := *pre
	if eval.Status.Enabled {
		// Re-derive the status with this run's pipeline attribution (the
		// pre-check ran before the pipeline, so its pipeline share was
		// zero). Burn, metric and window are those of the pre-check
		// evaluation; the pure engine is deterministic, so the re-derived
		// status only differs in the attribution fields.
		consumption := readbudget.Consumption{
			TotalReads:    eval.Status.Consumed,
			PipelineReads: pipelineReads,
		}
		if consumption.PipelineReads > consumption.TotalReads {
			// Keep the attribution honest rather than inflating the
			// pipeline share above the billed window total.
			consumption.PipelineReads = consumption.TotalReads
		}
		if status, err := readbudget.Evaluate(cfg.ReadBudget, eval.Status.EvaluatedAt, consumption, eval.Status.Burn); err == nil {
			eval.Status = status
			eval.Decision = cfg.ReadBudget.DegradationFor(status)
		}
	}
	return r.finishBudgetReport(eval)
}

// finishBudgetReport renders one budget evaluation to the run log and
// returns the heartbeat section. The alerts are assumed to be already
// deduplicated against the persisted state: the caller ran the state
// machine exactly once for this cycle.
func (r *Runner) finishBudgetReport(eval budgetEvaluation) *domain.HeartbeatBudget {
	if eval.Unavailable {
		// Telemetry fallback (issue #535): the run log carries the
		// degradation marker, but no budget section is written — there are
		// no numbers to report, and inventing zeros would be a lie. The
		// heartbeat keeps the last real budget data.
		printDegradationLine(r.err, eval.Decision)
		return nil
	}
	if !eval.Status.Enabled {
		return nil
	}
	for _, alert := range eval.Alerts {
		_, _ = fmt.Fprintf(r.err, "%s\n", alert)
	}
	printBudgetLine(r.err, eval.Status, eval.Metric)
	if eval.Decision.Active {
		printDegradationLine(r.err, eval.Decision)
	}
	return heartbeatBudgetFromStatus(eval.Status, eval.Metric, eval.Decision)
}

// printDegradationLine renders the run-log line for an active budget
// degradation (issue #534 AC-2): the cycle is distinguishable in the run
// log from a normal one, with the stable reason and no secrets.
func printDegradationLine(w io.Writer, decision readbudget.DegradationDecision) {
	action := "defer non-essential work"
	switch {
	case decision.Skip:
		action = "skip the cycle; preserve the last-known-good site"
	case decision.Defer:
		action = "defer non-essential work"
	}
	_, _ = fmt.Fprintf(w, "budget degradation: active (%s): %s\n", decision.Reason, action)
}

// printBudgetLine renders the remaining-budget surface line: remaining
// allowance, reset time, burn/projection and the metric's source, time and
// confidence (issue #533 AC-1).
func printBudgetLine(w io.Writer, status readbudget.Status, metric budgetalert.MetricInfo) {
	_, _ = fmt.Fprintf(w, "read budget: level=%s consumed=%d/%d remaining=%d reset=%s burn=%.0f/day projection=%d",
		status.Level, status.Consumed, status.Quota, status.RemainingAllowed,
		status.Window.End.UTC().Format(time.RFC3339), status.BurnPerDay, status.Projection)
	if status.ExhaustsBeforeReset && !status.ProjectedExhaustion.IsZero() {
		_, _ = fmt.Fprintf(w, " exhausts=%s", status.ProjectedExhaustion.UTC().Format(time.RFC3339))
	}
	if metric.Source != "" {
		_, _ = fmt.Fprintf(w, " metric=%s@%s(%s)", metric.Source,
			metric.ObservedAt.UTC().Format(time.RFC3339), metric.Confidence)
	}
	_, _ = fmt.Fprintln(w)
}

// printHeartbeatBudget renders the heartbeat file's budget section for the
// heartbeat check output.
func printHeartbeatBudget(w io.Writer, b *domain.HeartbeatBudget) {
	_, _ = fmt.Fprintln(w, "  Read-consumption budget:")
	_, _ = fmt.Fprintf(w, "    Level: %s\n", b.Level)
	_, _ = fmt.Fprintf(w, "    Consumed: %d of %d reads (%.1f%% of quota)\n", b.Consumed, b.Quota, b.UsedFraction*100)
	_, _ = fmt.Fprintf(w, "    Other consumers: %d reads\n", b.OtherConsumed)
	_, _ = fmt.Fprintf(w, "    Remaining allowance: %d reads\n", b.RemainingAllowed)
	_, _ = fmt.Fprintf(w, "    Burn: %.0f reads/day; projection %d reads\n", b.BurnPerDay, b.Projection)
	if b.ProjectedExhaustion != "" {
		_, _ = fmt.Fprintf(w, "    Projected exhaustion: %s\n", b.ProjectedExhaustion)
	}
	_, _ = fmt.Fprintf(w, "    Window: %s .. %s (reset)\n", b.WindowStart, b.WindowEnd)
	if b.ExhaustsBeforeReset {
		_, _ = fmt.Fprintln(w, "    WARNING: projected to exhaust before reset")
	}
	if b.Degraded {
		_, _ = fmt.Fprintf(w, "    Budget degradation: active (%s)\n", b.DegradationReason)
	}
	if b.MetricSource != "" {
		_, _ = fmt.Fprintf(w, "    Metric: %s observed %s (confidence %s)\n",
			b.MetricSource, b.MetricObservedAt, b.MetricConfidence)
	}
}

// heartbeatBudgetFromStatus converts a budget status to the heartbeat file's
// budget section. The section carries budget numbers, times and telemetry
// provenance only — never credentials. decision is the cycle's opt-in
// degradation decision (issue #534): its Active/Reason fields populate the
// heartbeat's degraded marker so a budget-constrained cycle is
// distinguishable in the health output from a successful one.
func heartbeatBudgetFromStatus(status readbudget.Status, metric budgetalert.MetricInfo, decision readbudget.DegradationDecision) *domain.HeartbeatBudget {
	hb := &domain.HeartbeatBudget{
		Level:               status.Level.String(),
		Consumed:            status.Consumed,
		OtherConsumed:       status.OtherConsumed,
		Quota:               status.Quota,
		RemainingAllowed:    status.RemainingAllowed,
		UsedFraction:        status.UsedFraction,
		BurnPerDay:          status.BurnPerDay,
		Projection:          status.Projection,
		WindowStart:         status.Window.Start.UTC().Format(time.RFC3339),
		WindowEnd:           status.Window.End.UTC().Format(time.RFC3339),
		ExhaustsBeforeReset: status.ExhaustsBeforeReset,
		Degraded:            decision.Active,
		DegradationReason:   decision.Reason,
	}
	if !status.ProjectedExhaustion.IsZero() {
		hb.ProjectedExhaustion = status.ProjectedExhaustion.UTC().Format(time.RFC3339)
	}
	if metric.Source != "" {
		hb.MetricSource = metric.Source
		hb.MetricConfidence = metric.Confidence
		if !metric.ObservedAt.IsZero() {
			hb.MetricObservedAt = metric.ObservedAt.UTC().Format(time.RFC3339)
		}
	}
	return hb
}

// ShowUsage is the exported entry point of the `usage` CLI command: it
// loads the configuration and renders the budget policy and status to w.
func (r *Runner) ShowUsage(ctx context.Context, usageFile string, w io.Writer) error {
	cfg, err := r.loadConfig("", config.Overrides{})
	if err != nil {
		return err
	}
	return r.showUsage(ctx, cfg, usageFile, w)
}

// showUsage renders the budget policy and (when a usage file is available)
// the computed budget status for the `usage` CLI command (issue #533
// AC-1/AC-4: operators can verify targets and predicted exhaustion without
// any real billing change). The evaluation is stateless: no alert state is
// read, advanced or written, so running `usage` never perturbs the run
// alerts.
func (r *Runner) showUsage(ctx context.Context, cfg config.Config, usageFile string, w io.Writer) error {
	if !cfg.ReadBudget.Enabled {
		_, _ = fmt.Fprintln(w, "read-consumption budget: disabled (configure conf/read-budget.yaml with enabled: true)")
		return nil
	}
	p := cfg.ReadBudget
	_, _ = fmt.Fprintln(w, "read-consumption budget policy:")
	_, _ = fmt.Fprintf(w, "  quota: %d reads per window\n", p.Quota)
	_, _ = fmt.Fprintf(w, "  target: %d reads/day\n", p.TargetPerDay)
	_, _ = fmt.Fprintf(w, "  reserve: %d reads\n", p.Reserve)
	_, _ = fmt.Fprintf(w, "  cadence: %v\n", p.Cadence)
	_, _ = fmt.Fprintf(w, "  cycle allowance: %d reads\n", p.CycleAllowance())
	_, _ = fmt.Fprintf(w, "  thresholds: warn %.0f%% / danger %.0f%% / critical %.0f%%\n",
		p.WarnFraction*100, p.DangerFraction*100, p.CriticalFraction*100)
	// Issue #534: the opt-in degradation policy (inert unless enabled).
	_, _ = fmt.Fprintf(w, "  degradation: enabled=%v defer_fraction=%v skip_when_exhausted=%v\n",
		p.Degradation.Enabled, p.Degradation.DeferFraction, p.Degradation.SkipWhenExhausted)
	// Issue #535: the telemetry resilience policy.
	staleAfter := "disabled"
	if p.Telemetry.StaleAfter > 0 {
		staleAfter = p.Telemetry.StaleAfter.String()
	}
	_, _ = fmt.Fprintf(w, "  telemetry: retries=%d retry_delay=%s stale_after=%s on_unavailable=%s\n",
		p.Telemetry.Retries, p.Telemetry.RetryDelay, staleAfter, p.Telemetry.OnUnavailable)
	// Parent issue #431: the opt-in application-proxy usage source.
	_, _ = fmt.Fprintf(w, "  app proxy usage source: enabled=%v (estimated; only available inside pipeline runs)\n",
		p.AppProxy.Enabled)
	window, ok := p.Window()
	if !ok {
		_, _ = fmt.Fprintln(w, "  window: not configured")
	} else {
		_, _ = fmt.Fprintf(w, "  window: %s .. %s (reset)\n",
			window.Start.UTC().Format(time.RFC3339), window.End.UTC().Format(time.RFC3339))
	}

	if usageFile == "" && cfg.UsageOperatorFile == "" {
		if cfg.ReadBudget.AppProxy.Enabled {
			// The app proxy reads the live counters of a pipeline run; the
			// CLI process has no application, so there is nothing to
			// evaluate statelessly here.
			_, _ = fmt.Fprintln(w, "usage source: app-proxy (opt-in) — estimated counters exist only inside a pipeline run; use --usage-file or HSC_USAGE_OPERATOR_FILE to verify statelessly")
			return nil
		}
		_, _ = fmt.Fprintln(w, "usage source: none configured (set HSC_USAGE_OPERATOR_FILE or --usage-file to evaluate the budget)")
		return nil
	}
	// Stateless evaluation against the requested file: temporarily point the
	// config at it so computeBudget reads the operator's verification file
	// rather than the run's configured source.
	evalCfg := cfg
	if usageFile != "" {
		evalCfg.UsageOperatorFile = usageFile
	}
	eval, err := r.computeBudget(ctx, evalCfg, 0, r.now(), budgetalert.State{})
	if err != nil {
		return err
	}
	if eval.Unavailable {
		_, _ = fmt.Fprintln(w, "budget status: unavailable (usage metric missing; telemetry fallback applied)")
		return nil
	}
	_, _ = fmt.Fprintln(w, "budget status:")
	printBudgetLine(w, eval.Status, eval.Metric)
	if eval.Status.ExhaustsBeforeReset {
		_, _ = fmt.Fprintln(w, "  WARNING: the budget is projected to exhaust before the reset")
	}
	if eval.Decision.Active {
		_, _ = fmt.Fprintf(w, "  budget degradation: active (%s)\n", eval.Decision.Reason)
	}
	return nil
}
