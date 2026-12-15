package budgetalert

import (
	"time"

	"github.com/HuddleScope/huddlescope.github.io/internal/readbudget"
)

// State is the deduplication state persisted between runs (issue #533):
// which billing window has been alerted, the highest level fired in it,
// whether the exhaustion alert has fired, and the previous observation of
// the window-to-date total used to derive the burn rate. It carries no
// secrets.
type State struct {
	// WindowStart identifies the billed window (RFC 3339 UTC of the window
	// start). A different value means the window reset and every alert
	// re-arms.
	WindowStart string `json:"window_start,omitempty"`
	// LastLevel is the highest alert level fired in the current window
	// (readbudget.Level as int; 0 = nothing fired yet, ok level never
	// fires).
	LastLevel int `json:"last_level"`
	// ExhaustionFired records that the predicted-exhaustion notification
	// has fired in the current window.
	ExhaustionFired bool `json:"exhaustion_fired"`
	// PrevTotalReads / PrevTotalAt are the previous observation of the
	// window-to-date billed total, used to derive the burn rate between
	// observations. Zero prevTotalAt means no observation yet.
	PrevTotalReads int64  `json:"prev_total_reads"`
	PrevTotalAt    string `json:"prev_total_at,omitempty"`
}

// Alerter turns budget statuses into deduplicated alerts. Keep one Alerter
// per alert-state file: load the persisted State, Evaluate each run's
// status, persist the resulting State.
type Alerter struct {
	state State
}

// NewAlerter returns an alerter seeded with persisted state.
func NewAlerter(state State) *Alerter {
	return &Alerter{state: state}
}

// State returns the current (possibly updated) deduplication state.
func (a *Alerter) State() State { return a.state }

// Evaluate returns the alerts that should fire for the status now and
// updates the deduplication state.
//
// Deduplication rules:
//   - A disabled status fires nothing and changes nothing.
//   - A new billing window (different WindowStart) re-arms everything:
//     level alerts and the exhaustion alert fire afresh in the new window
//     (the "on reset" behaviour).
//   - A level alert fires once per escalation: only when the status level
//     is higher than the highest level fired in this window. De-escalation
//     never fires; the next escalation above the new high fires.
//   - The exhaustion alert fires once per window, the first time the status
//     predicts exhaustion before the reset (or reports the allowance spent
//     while the window is open).
//
// metric carries the telemetry provenance (source/time/confidence) to
// attach to the alerts; a nil metric leaves the alerts carrying budget
// numbers only.
func (a *Alerter) Evaluate(status readbudget.Status, metric *MetricInfo) []Alert {
	if !status.Enabled {
		return nil
	}
	windowKey := status.Window.Start.UTC().Format(time.RFC3339)
	if a.state.WindowStart != windowKey {
		// Reset boundary: the billing window changed; re-arm every alert.
		a.state = State{WindowStart: windowKey}
	}
	info := MetricInfo{}
	if metric != nil {
		info = *metric
	}
	var alerts []Alert
	if int(status.Level) > a.state.LastLevel {
		alerts = append(alerts, levelAlert(status, info))
		a.state.LastLevel = int(status.Level)
	}
	if status.ExhaustsBeforeReset && !a.state.ExhaustionFired {
		alerts = append(alerts, exhaustionAlert(status, info))
		a.state.ExhaustionFired = true
	}
	return alerts
}

// Observe records the current window-to-date total as the burn reference
// for the next evaluation. Call it after Evaluate so the burn rate of the
// next run measures the reads consumed since this observation.
func (a *Alerter) Observe(totalReads int64, observedAt time.Time) {
	a.state.PrevTotalReads = totalReads
	a.state.PrevTotalAt = observedAt.UTC().Format(time.RFC3339)
}
