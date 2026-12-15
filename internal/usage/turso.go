package usage

import (
	"bytes"
	"context"
	"fmt"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

// CommandRunner runs an external command and returns its combined output. It is
// an interface so that parsing can be tested without invoking the turso CLI.
type CommandRunner interface {
	Run(ctx context.Context, name string, args ...string) ([]byte, error)
}

// ExecCommandRunner runs commands via os/exec. The turso CLI handles its own
// platform authentication; this adapter never sees, stores, or scrapes
// credentials. Operators should configure the CLI with a least-privilege API
// token (see `turso auth api-tokens`) so automated polling does not require an
// interactive login.
type ExecCommandRunner struct{}

// Run executes name with args and returns combined stdout+stderr.
func (ExecCommandRunner) Run(ctx context.Context, name string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, name, args...) // #nosec G204: name is the operator-configured turso CLI path, not user input; args go to exec directly, no shell
	var buf bytes.Buffer
	cmd.Stdout = &buf
	cmd.Stderr = &buf
	if err := cmd.Run(); err != nil {
		return buf.Bytes(), fmt.Errorf("run %s: %w", name, err)
	}
	return buf.Bytes(), nil
}

// TursoSource reads consumption from the turso CLI (`turso db inspect`).
//
// It runs the CLI as a subprocess and parses its human-readable output. The CLI
// is responsible for platform authentication, so the least-privilege credential
// (a scoped platform API token) is configured out-of-band by the operator rather
// than held by this adapter. Every metric produced here is Observed (the values
// come straight from the provider) and carries the fetch timestamp.
type TursoSource struct {
	// Database is the Turso database name to inspect (e.g. "nfl-news").
	Database string
	// CLIPath is the turso executable. Defaults to "turso" (resolved on PATH).
	CLIPath string
	// ConfigPath optionally points at a turso config directory (passed as -c).
	ConfigPath string
	// WithQueries also collects per-statement stats (`--queries`).
	WithQueries bool
	// Timeout bounds each CLI invocation. Defaults to 30s.
	Timeout time.Duration
	// Runner executes the CLI. Defaults to ExecCommandRunner.
	Runner CommandRunner
	// Now overrides the clock used for ObservedAt. Defaults to time.Now.
	Now func() time.Time
}

// Name identifies this source.
func (s *TursoSource) Name() string { return "turso-cli" }

// Fetch runs `turso db inspect <database>` and parses the result into a
// Snapshot. Aggregate metrics are always attempted; per-statement stats are
// collected only when WithQueries is set. A summary that yields no recognizable
// metrics is treated as an error so that a changed CLI output format is noticed
// rather than silently reported as empty.
func (s *TursoSource) Fetch(ctx context.Context) (Snapshot, error) {
	if s.Database == "" {
		return Snapshot{}, fmt.Errorf("usage: turso source requires a database name")
	}
	now := time.Now().UTC()
	if s.Now != nil {
		now = s.Now().UTC()
	}
	snapshot := Snapshot{Source: s.Name(), ObservedAt: now}

	summaryArgs := []string{"db", "inspect", s.Database}
	if s.ConfigPath != "" {
		summaryArgs = append([]string{"-c", s.ConfigPath}, summaryArgs...)
	}
	out, err := s.runCLI(ctx, summaryArgs)
	if err != nil {
		return Snapshot{}, fmt.Errorf("usage: turso inspect %q: %w", s.Database, err)
	}
	metrics := parseInspectSummary(string(out), now)
	if len(metrics) == 0 {
		return Snapshot{}, fmt.Errorf("usage: turso inspect %q returned no recognizable metrics", s.Database)
	}
	snapshot.Metrics = metrics

	if s.WithQueries {
		qArgs := append(append([]string{}, summaryArgs...), "--queries")
		if qout, qerr := s.runCLI(ctx, qArgs); qerr == nil {
			snapshot.Queries = parseInspectQueries(string(qout))
		}
	}
	return snapshot, nil
}

// runCLI invokes the turso CLI with a per-call bounded timeout.
func (s *TursoSource) runCLI(ctx context.Context, args []string) ([]byte, error) {
	runner := s.Runner
	if runner == nil {
		runner = ExecCommandRunner{}
	}
	cli := s.CLIPath
	if cli == "" {
		cli = "turso"
	}
	timeout := s.Timeout
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	return runner.Run(cctx, cli, args...)
}

// parseInspectSummary parses the aggregate lines emitted by `turso db inspect`:
//
//	Total space used: 96 MB
//	Number of rows read: 402019743
//	Number of rows written: 565484
//	Embedded syncs: 36 MB
//
// Unrecognized lines are ignored. Each parsed metric is Observed with the given
// observedAt and the "turso-cli" source.
func parseInspectSummary(output string, observedAt time.Time) []Metric {
	var metrics []Metric
	add := func(kind MetricKind, value int64) {
		metrics = append(metrics, Metric{
			Kind:       kind,
			Value:      value,
			Confidence: ConfidenceObserved,
			Source:     "turso-cli",
			ObservedAt: observedAt,
		})
	}
	for _, line := range strings.Split(output, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		key, value, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		key = strings.TrimSpace(key)
		value = strings.TrimSpace(value)
		switch key {
		case "Number of rows read":
			if n, err := strconv.ParseInt(value, 10, 64); err == nil {
				add(MetricRowsRead, n)
			}
		case "Number of rows written":
			if n, err := strconv.ParseInt(value, 10, 64); err == nil {
				add(MetricRowsWritten, n)
			}
		case "Total space used":
			if n, err := parseBytes(value); err == nil {
				add(MetricStorageBytes, n)
			}
		case "Embedded syncs":
			if n, err := parseBytes(value); err == nil {
				add(MetricSyncBytes, n)
			}
		}
	}
	return metrics
}

// parseInspectQueries parses the per-statement table emitted by
// `turso db inspect --queries`. Each record begins with a "data" line whose last
// two whitespace-separated tokens are the ROWS WRITTEN and ROWS READ columns;
// any following indented lines are continuations of that statement's SQL text.
//
// This is best-effort: the CLI output is human-readable rather than structured,
// so the statement text is normalized (whitespace collapsed) and multi-line
// statements are rejoined. Per-statement latency and call counts are not part of
// the CLI output and are intentionally left unset rather than fabricated.
func parseInspectQueries(output string) []QueryStat {
	var stats []QueryStat
	var currentText []string
	var currentRW, currentRR int64
	var hasCurrent bool

	flush := func() {
		if hasCurrent {
			stats = append(stats, QueryStat{
				Statement:   normalizeStatement(strings.Join(currentText, " ")),
				RowsWritten: currentRW,
				RowsRead:    currentRR,
			})
			currentText = nil
			hasCurrent = false
		}
	}

	for _, line := range strings.Split(output, "\n") {
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		// A data line ends with two integers: rows written, then rows read.
		if len(fields) >= 2 {
			if rr, err1 := strconv.ParseInt(fields[len(fields)-1], 10, 64); err1 == nil {
				if rw, err2 := strconv.ParseInt(fields[len(fields)-2], 10, 64); err2 == nil {
					flush()
					currentRW, currentRR = rw, rr
					currentText = []string{strings.Join(fields[:len(fields)-2], " ")}
					hasCurrent = true
					continue
				}
			}
		}
		// Not a data line: a continuation of the current statement, or the
		// header/leading noise (ignored when no statement is open).
		if hasCurrent {
			currentText = append(currentText, strings.TrimSpace(line))
		}
	}
	flush()
	return stats
}

// normalizeStatement collapses all whitespace runs into single spaces.
func normalizeStatement(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

// parseBytes parses a human-readable size such as "96 MB", "1.5 GB", "512 KB",
// or a bare byte count into a byte count. Units are interpreted as binary
// (1 KB = 1024 bytes). The turso CLI rounds its display (e.g. "96 MB"), so the
// result is approximate; callers that need exact bytes should not rely on this.
func parseBytes(s string) (int64, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, fmt.Errorf("empty size")
	}
	i := 0
	for i < len(s) && (s[i] == ' ' || s[i] == '.' || (s[i] >= '0' && s[i] <= '9')) {
		i++
	}
	numStr := strings.TrimSpace(s[:i])
	unit := strings.ToUpper(strings.TrimSpace(s[i:]))
	num, err := strconv.ParseFloat(numStr, 64)
	if err != nil {
		return 0, fmt.Errorf("parse size %q: %w", s, err)
	}
	var mult float64
	switch unit {
	case "", "B":
		mult = 1
	case "KB", "K":
		mult = 1024
	case "MB", "M":
		mult = 1024 * 1024
	case "GB", "G":
		mult = 1024 * 1024 * 1024
	case "TB", "T":
		mult = 1024 * 1024 * 1024 * 1024
	default:
		return 0, fmt.Errorf("unknown size unit %q in %q", unit, s)
	}
	return int64(num * mult), nil
}
