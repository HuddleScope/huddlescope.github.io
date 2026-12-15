package usage

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestParseBytes(t *testing.T) {
	cases := []struct {
		in   string
		want int64
	}{
		{"96 MB", 96 * 1024 * 1024},
		{"36 MB", 36 * 1024 * 1024},
		{"1.5 GB", int64(1.5 * 1024 * 1024 * 1024)},
		{"512 KB", 512 * 1024},
		{"1024", 1024},
		{"0 B", 0},
		{"2 TB", 2 * 1024 * 1024 * 1024 * 1024},
		{"  64 mb  ", 64 * 1024 * 1024}, // case-insensitive, trimmed
	}
	for _, tc := range cases {
		got, err := parseBytes(tc.in)
		if err != nil {
			t.Errorf("parseBytes(%q) unexpected error: %v", tc.in, err)
			continue
		}
		if got != tc.want {
			t.Errorf("parseBytes(%q) = %d, want %d", tc.in, got, tc.want)
		}
	}

	for _, in := range []string{"", "abc", "96 XB", "MB"} {
		if _, err := parseBytes(in); err == nil {
			t.Errorf("parseBytes(%q) expected error, got nil", in)
		}
	}
}

func TestParseInspectSummarySynthetic(t *testing.T) {
	observedAt := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
	input := "Total space used: 96 MB\n" +
		"Number of rows read: 12345\n" +
		"Number of rows written: 67\n" +
		"Embedded syncs: 8 MB\n"
	metrics := parseInspectSummary(input, observedAt)
	if len(metrics) != 4 {
		t.Fatalf("parsed %d metrics, want 4", len(metrics))
	}
	byKind := map[MetricKind]Metric{}
	for _, m := range metrics {
		byKind[m.Kind] = m
	}
	want := map[MetricKind]int64{
		MetricRowsRead:     12345,
		MetricRowsWritten:  67,
		MetricStorageBytes: 96 * 1024 * 1024,
		MetricSyncBytes:    8 * 1024 * 1024,
	}
	for kind, wantVal := range want {
		m, ok := byKind[kind]
		if !ok {
			t.Errorf("metric %v missing", kind)
			continue
		}
		if m.Value != wantVal {
			t.Errorf("metric %v = %d, want %d", kind, m.Value, wantVal)
		}
		if m.Confidence != ConfidenceObserved {
			t.Errorf("metric %v confidence = %v, want observed", kind, m.Confidence)
		}
		if m.Source != "turso-cli" {
			t.Errorf("metric %v source = %q, want turso-cli", kind, m.Source)
		}
		if !m.ObservedAt.Equal(observedAt) {
			t.Errorf("metric %v observedAt = %v, want %v", kind, m.ObservedAt, observedAt)
		}
	}
}

func TestParseInspectSummaryIgnoresNoise(t *testing.T) {
	observedAt := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
	input := "some warning line\n" +
		"Number of rows read: 42\n" +
		"\n" +
		"LOCATION TYPE INSTANCE\n"
	metrics := parseInspectSummary(input, observedAt)
	if len(metrics) != 1 {
		t.Fatalf("parsed %d metrics, want 1", len(metrics))
	}
	if metrics[0].Kind != MetricRowsRead || metrics[0].Value != 42 {
		t.Errorf("got %+v, want rows_read=42", metrics[0])
	}
}

func TestParseInspectSummaryEmpty(t *testing.T) {
	if metrics := parseInspectSummary("", time.Now()); len(metrics) != 0 {
		t.Errorf("empty input parsed %d metrics, want 0", len(metrics))
	}
}

func TestParseInspectQueriesSynthetic(t *testing.T) {
	input := "QUERY                                        ROWS WRITTEN  ROWS READ\n" +
		"SELECT a, b FROM t WHERE x = 1                        5            100\n" +
		"\tAND y = 2\n" +
		"COMMIT                                                0              0\n"
	stats := parseInspectQueries(input)
	if len(stats) != 2 {
		t.Fatalf("parsed %d stats, want 2", len(stats))
	}
	// Multi-line statement is rejoined and normalized.
	if stats[0].Statement != "SELECT a, b FROM t WHERE x = 1 AND y = 2" {
		t.Errorf("statement = %q, want rejoined normalized text", stats[0].Statement)
	}
	if stats[0].RowsWritten != 5 || stats[0].RowsRead != 100 {
		t.Errorf("stat[0] = written %d read %d, want 5/100", stats[0].RowsWritten, stats[0].RowsRead)
	}
	if stats[1].Statement != "COMMIT" || stats[1].RowsWritten != 0 || stats[1].RowsRead != 0 {
		t.Errorf("stat[1] = %+v, want COMMIT 0/0", stats[1])
	}
}

func TestParseInspectQueriesHeaderOnly(t *testing.T) {
	input := "QUERY    ROWS WRITTEN  ROWS READ\n"
	if stats := parseInspectQueries(input); len(stats) != 0 {
		t.Errorf("header-only parsed %d stats, want 0", len(stats))
	}
	if stats := parseInspectQueries(""); len(stats) != 0 {
		t.Errorf("empty parsed %d stats, want 0", len(stats))
	}
}

// TestParseInspectQueriesGoldenAgainstCapture verifies the parser against the
// real `turso db inspect nfl-news --queries` output captured into testdata. It
// asserts structural properties (not the live row counts, which grow over
// time) so the test stays meaningful as production usage changes.
func TestParseInspectQueriesGoldenAgainstCapture(t *testing.T) {
	data := readTestdata(t, "inspect-queries.txt")
	stats := parseInspectQueries(data)
	if len(stats) == 0 {
		t.Fatal("golden queries output parsed to zero stats")
	}

	byStatement := map[string]QueryStat{}
	for _, s := range stats {
		byStatement[s.Statement] = s
	}

	// Transaction-control statements are structural and always 0/0.
	for _, stmt := range []string{"COMMIT", "BEGIN", "PRAGMA foreign_keys = ON"} {
		s, ok := byStatement[stmt]
		if !ok {
			t.Errorf("expected statement %q not found", stmt)
			continue
		}
		if s.RowsRead != 0 || s.RowsWritten != 0 {
			t.Errorf("statement %q = read %d written %d, want 0/0", stmt, s.RowsRead, s.RowsWritten)
		}
	}

	// The windowed story-list query spans multiple lines in the capture and must
	// be rejoined into a single normalized statement.
	foundWindow := false
	foundRank := false
	for _, s := range stats {
		if strings.Contains(s.Statement, "FROM stories WHERE NOT EXISTS") {
			foundWindow = true
			if s.RowsRead <= 0 {
				t.Errorf("story-window query rows read = %d, want > 0", s.RowsRead)
			}
			// The rejoined statement should contain clauses from the continuation
			// lines, not just the first line.
			if !strings.Contains(s.Statement, "admission_quarantine") {
				t.Errorf("story-window statement not fully rejoined: %q", s.Statement)
			}
		}
		if strings.Contains(s.Statement, "story_rank_history") {
			foundRank = true
		}
	}
	if !foundWindow {
		t.Errorf("story-window query not found in parsed stats")
	}
	if !foundRank {
		t.Errorf("rank-history query not found in parsed stats")
	}

	// No statement text should contain leftover tabs or doubled spaces.
	for _, s := range stats {
		if strings.ContainsAny(s.Statement, "\t\n") {
			t.Errorf("statement contains raw whitespace: %q", s.Statement)
		}
		if strings.Contains(s.Statement, "  ") {
			t.Errorf("statement contains doubled space: %q", s.Statement)
		}
	}
}

// TestParseInspectSummaryGoldenAgainstCapture verifies the summary parser
// against the real captured output. Values are asserted structurally.
func TestParseInspectSummaryGoldenAgainstCapture(t *testing.T) {
	data := readTestdata(t, "inspect-summary.txt")
	observedAt := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
	metrics := parseInspectSummary(data, observedAt)
	if len(metrics) != 4 {
		t.Fatalf("golden summary parsed %d metrics, want 4", len(metrics))
	}
	for _, m := range metrics {
		if m.Confidence != ConfidenceObserved {
			t.Errorf("metric %v confidence = %v, want observed", m.Kind, m.Confidence)
		}
		if m.Source != "turso-cli" {
			t.Errorf("metric %v source = %q, want turso-cli", m.Kind, m.Source)
		}
		if m.Value < 0 {
			t.Errorf("metric %v value = %d, want >= 0", m.Kind, m.Value)
		}
	}
	// The capture shows 96 MB storage and 36 MB syncs.
	snap := Snapshot{Metrics: metrics}
	if m, _ := snap.Metric(MetricStorageBytes); m.Value != 96*1024*1024 {
		t.Errorf("storage bytes = %d, want %d", m.Value, 96*1024*1024)
	}
	if m, _ := snap.Metric(MetricSyncBytes); m.Value != 36*1024*1024 {
		t.Errorf("sync bytes = %d, want %d", m.Value, 36*1024*1024)
	}
}

func readTestdata(t *testing.T, name string) string {
	t.Helper()
	path := filepath.Join("testdata", name)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read testdata %s: %v", path, err)
	}
	return string(data)
}

// fakeRunner is a CommandRunner that returns canned output and records calls.
type fakeRunner struct {
	out   []byte
	err   error
	calls [][]string
}

func (f *fakeRunner) Run(_ context.Context, name string, args ...string) ([]byte, error) {
	f.calls = append(f.calls, append([]string{name}, args...))
	if f.err != nil {
		return nil, f.err
	}
	return f.out, nil
}

func TestTursoSourceFetchSummary(t *testing.T) {
	observedAt := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
	runner := &fakeRunner{out: []byte("Total space used: 96 MB\nNumber of rows read: 100\nNumber of rows written: 5\nEmbedded syncs: 1 MB\n")}
	src := &TursoSource{Database: "test-db", Runner: runner, Now: func() time.Time { return observedAt }}

	snap, err := src.Fetch(context.Background())
	if err != nil {
		t.Fatalf("Fetch error: %v", err)
	}
	if snap.Source != "turso-cli" {
		t.Errorf("source = %q, want turso-cli", snap.Source)
	}
	if !snap.ObservedAt.Equal(observedAt) {
		t.Errorf("observedAt = %v, want %v", snap.ObservedAt, observedAt)
	}
	if len(snap.Metrics) != 4 {
		t.Errorf("metrics = %d, want 4", len(snap.Metrics))
	}
	if len(runner.calls) != 1 {
		t.Errorf("runner calls = %d, want 1 (no --queries)", len(runner.calls))
	}
	if got := strings.Join(runner.calls[0], " "); got != "turso db inspect test-db" {
		t.Errorf("args = %q, want %q", got, "turso db inspect test-db")
	}
}

func TestTursoSourceFetchWithQueries(t *testing.T) {
	runner := &fakeRunner{out: []byte("Total space used: 1 MB\nNumber of rows read: 1\nNumber of rows written: 1\nEmbedded syncs: 1 MB\n")}
	src := &TursoSource{Database: "test-db", Runner: runner, WithQueries: true}

	if _, err := src.Fetch(context.Background()); err != nil {
		t.Fatalf("Fetch error: %v", err)
	}
	if len(runner.calls) != 2 {
		t.Fatalf("runner calls = %d, want 2", len(runner.calls))
	}
	if got := strings.Join(runner.calls[1], " "); !strings.HasSuffix(got, "--queries") {
		t.Errorf("second call = %q, want it to end with --queries", got)
	}
}

func TestTursoSourceFetchConfigPath(t *testing.T) {
	runner := &fakeRunner{out: []byte("Number of rows read: 1\n")}
	src := &TursoSource{Database: "test-db", Runner: runner, ConfigPath: "/etc/turso"}
	if _, err := src.Fetch(context.Background()); err != nil {
		t.Fatalf("Fetch error: %v", err)
	}
	if got := strings.Join(runner.calls[0], " "); got != "turso -c /etc/turso db inspect test-db" {
		t.Errorf("args = %q, want config path prepended", got)
	}
}

func TestTursoSourceFetchRequiresDatabase(t *testing.T) {
	src := &TursoSource{Runner: &fakeRunner{}}
	if _, err := src.Fetch(context.Background()); err == nil {
		t.Errorf("expected error for empty database, got nil")
	}
}

func TestTursoSourceFetchPropagatesRunnerError(t *testing.T) {
	runner := &fakeRunner{err: errors.New("boom")}
	src := &TursoSource{Database: "test-db", Runner: runner}
	if _, err := src.Fetch(context.Background()); err == nil {
		t.Errorf("expected error to propagate, got nil")
	}
}

func TestTursoSourceFetchRejectsUnrecognizableOutput(t *testing.T) {
	runner := &fakeRunner{out: []byte("error: database not found\n")}
	src := &TursoSource{Database: "test-db", Runner: runner}
	if _, err := src.Fetch(context.Background()); err == nil {
		t.Errorf("expected error for output with no metrics, got nil")
	}
}
