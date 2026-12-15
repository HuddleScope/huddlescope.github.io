package runner

import (
	"context"
	"fmt"
	"io"
	"time"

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
	// degradation policy or the status is disabled.
	Decision readbudget.DegradationDecision
	// Alerts are the alerts that fire now, already deduplicated against
	// the persisted state (nil for stateless evaluations).
	Alerts []budgetalert.Alert
	// Metric is the telemetry provenance of the consumption number.
	Metric budgetalert.MetricInfo
	// Heartbeat converts the status to the heartbeat file's budget
	// section (nil when no evaluation happened).
	Heartbeat func() *domain.HeartbeatBudget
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
	if cfg.UsageOperatorFile == "" {
		return eval, nil
	}

	source := &usage.OperatorSource{Path: cfg.UsageOperatorFile, Now: r.now}
	snapshot, err := source.Fetch(ctx)
	if err != nil {
		return eval, fmt.Errorf("read usage source %q: %w", cfg.UsageOperatorFile, err)
	}
	rowsRead, ok := snapshot.Metric(usage.MetricRowsRead)
	if !ok || rowsRead.Confidence == usage.ConfidenceUnavailable {
		return eval, fmt.Errorf("usage source %q reports no rows_read metric", cfg.UsageOperatorFile)
	}
	eval.Metric = budgetalert.MetricInfo{
		Source:     rowsRead.Source,
		ObservedAt: rowsRead.ObservedAt,
		Confidence: rowsRead.Confidence.String(),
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
	eval.Heartbeat = func() *domain.HeartbeatBudget {
		return heartbeatBudgetFromStatus(status, eval.Metric, eval.Decision)
	}
	return eval, nil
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
func (r *Runner) reportBudget(ctx context.Context, cfg config.Config, pipelineReads int64, now time.Time) *domain.HeartbeatBudget {
	if !cfg.ReadBudget.Enabled {
		return nil
	}
	eval, err := r.evaluateBudget(ctx, cfg, pipelineReads, now)
	if err != nil {
		_, _ = fmt.Fprintf(r.err, "Warning: read-consumption budget: %v\n", err)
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
	return eval.Heartbeat()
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
	window, ok := p.Window()
	if !ok {
		_, _ = fmt.Fprintln(w, "  window: not configured")
	} else {
		_, _ = fmt.Fprintf(w, "  window: %s .. %s (reset)\n",
			window.Start.UTC().Format(time.RFC3339), window.End.UTC().Format(time.RFC3339))
	}

	if usageFile == "" && cfg.UsageOperatorFile == "" {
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
