package application

import (
	"testing"
	"time"

	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
)

// TestStatementStatsAggregation (parent issue #431): recordStatement folds
// completed statements into the aggregate — counts, returned/written rows
// and wall-clock latency — and Consumption returns a copy.
func TestStatementStatsAggregation(t *testing.T) {
	a := &Application{}
	if got := a.Consumption(); got.Statements != 0 || got.RowsRead != 0 {
		t.Fatalf("fresh application must report no instrumentation: %+v", got)
	}

	a.recordStatement(100, 0, 10*time.Millisecond)
	a.recordStatement(50, 0, 30*time.Millisecond)
	a.recordStatement(0, 7, 5*time.Millisecond)

	got := a.Consumption()
	if got.Statements != 3 {
		t.Errorf("Statements = %d, want 3", got.Statements)
	}
	if got.RowsRead != 150 {
		t.Errorf("RowsRead = %d, want 150", got.RowsRead)
	}
	if got.RowsWritten != 7 {
		t.Errorf("RowsWritten = %d, want 7", got.RowsWritten)
	}
	if got.LatencyTotal != 45*time.Millisecond {
		t.Errorf("LatencyTotal = %s, want 45ms", got.LatencyTotal)
	}
	if got.LatencyMax != 30*time.Millisecond {
		t.Errorf("LatencyMax = %s, want 30ms", got.LatencyMax)
	}

	// Consumption returns a copy: mutating it must not affect the app.
	got.Statements = 99
	if a.Consumption().Statements != 3 {
		t.Error("Consumption must return a copy, not a live reference")
	}
}

// TestWorkingSetRows: the honest application-side row count of one bounded
// working-set load sums every returned family.
func TestWorkingSetRows(t *testing.T) {
	if got := workingSetRows(nil); got != 0 {
		t.Errorf("nil working set = %d rows, want 0", got)
	}
	ws, err := domain.NewWorkingSet(
		time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC),
		domain.StoryScope{},
		[]domain.Story{{ID: "s-1"}},
		[]domain.Article{{ID: "a-1"}, {ID: "a-2"}},
		nil, nil, nil, nil,
		domain.WorkingSetStats{Stories: 1, Articles: 2, Rules: 3},
	)
	if err != nil {
		t.Fatal(err)
	}
	if got := workingSetRows(ws); got != 6 {
		t.Errorf("workingSetRows = %d, want 6 (1 story + 2 articles + 3 rules)", got)
	}
}
