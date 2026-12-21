package application

import (
	"time"

	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
)

// workingSetRows sums the rows one bounded working-set load returned across
// its families (parent issue #431): the honest application-side row count
// for the statement instrumentation, never a billed-reads figure.
func workingSetRows(ws *domain.WorkingSet) int64 {
	if ws == nil {
		return 0
	}
	s := ws.Stats
	return int64(s.Stories + s.Articles + s.Rules + s.Tombstones + s.SourceHealth + s.RankBuckets + s.RankEntries)
}

// Application-side statement instrumentation (parent issue #431,
// DB-PERF-07): the aggregate consumption view the usage ProxySource reads
// when no operator-provided usage file is configured, and the per-run
// statement/latency/returned-rows exposure the run surfaces report.
//
// Honesty rules (from #431) constrain this instrumentation:
//
//   - These are application-side counters and wall-clock latencies, never
//     provider-billed counts: they only track the statements the
//     application explicitly instruments (working-set loads, scoped list
//     reads and the generation commit), so they undercount total billed
//     reads. Consumers must label them Estimated.
//   - Only successful statements are recorded. A failed statement's rows
//     are unknown here, and inventing a number — even a conservative one
//     — would violate the no-fabrication rule; the failure itself surfaces
//     through the run's error path.
//   - Latency is wall time measured around the repository call in this
//     process. It says nothing about the provider's internal latency.

// StatementStats aggregates the application-side statement instrumentation
// of one run: how many statements ran, how many rows they returned or
// wrote, and their wall-clock latency. Every figure is an application-side
// estimate, never a provider-billed count.
type StatementStats struct {
	// Statements is the number of instrumented statements that completed
	// successfully (working-set loads, scoped list reads, generation
	// commits).
	Statements int64 `json:"statements"`
	// RowsRead is the number of rows the instrumented read statements
	// returned.
	RowsRead int64 `json:"rowsRead"`
	// RowsWritten is the number of rows the instrumented write statements
	// committed.
	RowsWritten int64 `json:"rowsWritten"`
	// LatencyTotal is the summed wall time of the instrumented statements.
	LatencyTotal time.Duration `json:"latencyTotal"`
	// LatencyMax is the slowest single instrumented statement.
	LatencyMax time.Duration `json:"latencyMax"`
}

// recordStatement folds one completed instrumented statement into the
// aggregate. rowsRead/rowsWritten are the rows the statement returned or
// committed; latency is its wall time. Only successful statements are
// recorded (see the honesty rules above).
func (a *Application) recordStatement(rowsRead, rowsWritten int64, latency time.Duration) {
	a.consumptionMu.Lock()
	defer a.consumptionMu.Unlock()
	a.consumption.Statements++
	a.consumption.RowsRead += rowsRead
	a.consumption.RowsWritten += rowsWritten
	a.consumption.LatencyTotal += latency
	if latency > a.consumption.LatencyMax {
		a.consumption.LatencyMax = latency
	}
}

// Consumption returns a copy of the aggregate statement instrumentation of
// this application (parent issue #431). The zero value means no
// instrumented statement ran yet: consumers must treat it as "no data",
// never as a measured zero.
func (a *Application) Consumption() StatementStats {
	a.consumptionMu.Lock()
	defer a.consumptionMu.Unlock()
	return a.consumption
}
