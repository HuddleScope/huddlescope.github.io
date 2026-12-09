package testreport

import (
	"bufio"
	"fmt"
	"io"
	"sort"
	"strings"
)

// RenderSummary is what Render saw in the stream.
type RenderSummary struct {
	Passed, Failed, Skipped int
	FailedPackages          []string
	// Unfinished lists packages that started but never reported a result.
	Unfinished []string
	// Malformed counts lines that were not JSON events.
	Malformed int
}

// OK reports whether the stream was complete, well-formed and green.
func (s RenderSummary) OK() bool {
	return s.Failed == 0 && len(s.Unfinished) == 0 && s.Malformed == 0
}

type outLine struct {
	test string
	text string
}

type pkgLog struct {
	lines  []outLine
	failed map[string]bool
}

// Render copies a `go test -json` stream from r to raw unchanged and writes a
// readable log to w as each package finishes: one summary line for a passing
// package; for a failing one, its package-level output (panics, data races
// outside tests, the FAIL line) and the full output of each failed test, in
// the order it was produced. Build errors are written as they arrive.
// Lines that are not JSON events are written through and counted.
func Render(r io.Reader, raw, out io.Writer) (RenderSummary, error) {
	var sum RenderSummary
	w := &errWriter{w: out}
	logs := map[string]*pkgLog{}
	get := func(name string) *pkgLog {
		l := logs[name]
		if l == nil {
			l = &pkgLog{failed: map[string]bool{}}
			logs[name] = l
		}
		return l
	}
	rd := bufio.NewReaderSize(r, 64*1024)
	for {
		line, err := rd.ReadBytes('\n')
		if len(line) > 0 {
			if raw != nil {
				if _, werr := raw.Write(line); werr != nil {
					return sum, fmt.Errorf("write test events: %w", werr)
				}
			}
			renderLine(line, get, logs, &sum, w)
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return sum, fmt.Errorf("read test events: %w", err)
		}
	}
	names := make([]string, 0, len(logs))
	for name := range logs {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		sum.Unfinished = append(sum.Unfinished, name)
		w.printf("=== %s: no result (run interrupted or output truncated); its output:\n", name)
		for _, l := range logs[name].lines {
			w.print(l.text)
		}
	}
	w.printf("\n%d packages passed, %d failed, %d skipped", sum.Passed, sum.Failed, sum.Skipped)
	if len(sum.Unfinished) > 0 {
		w.printf(", %d without a result", len(sum.Unfinished))
	}
	if sum.Malformed > 0 {
		w.printf(", %d malformed event lines", sum.Malformed)
	}
	w.print(".\n")
	for _, name := range sum.FailedPackages {
		w.printf("FAIL %s\n", name)
	}
	if w.err != nil {
		return sum, fmt.Errorf("write test log: %w", w.err)
	}
	return sum, nil
}

// errWriter keeps the first write error so the log can be written without
// checking every call.
type errWriter struct {
	w   io.Writer
	err error
}

func (e *errWriter) printf(format string, a ...any) {
	if e.err == nil {
		_, e.err = fmt.Fprintf(e.w, format, a...)
	}
}

func (e *errWriter) print(s string) { e.printf("%s", s) }

func renderLine(line []byte, get func(string) *pkgLog, logs map[string]*pkgLog, sum *RenderSummary, w *errWriter) {
	ev, err := decodeEvent(line)
	if err != nil {
		sum.Malformed++
		w.print(ensureNewline(string(line)))
		return
	}
	switch {
	case ev.Action == "build-output":
		w.print(ev.Output)
	case ev.Package == "":
	case ev.Action == "output":
		l := get(ev.Package)
		l.lines = append(l.lines, outLine{test: ev.Test, text: ev.Output})
	case ev.Test != "":
		if ev.Action == "fail" {
			get(ev.Package).failed[ev.Test] = true
		}
	case ev.Action == "pass" || ev.Action == "skip":
		l := get(ev.Package)
		if ev.Action == "pass" {
			sum.Passed++
		} else {
			sum.Skipped++
		}
		if last := lastPackageLine(l); last != "" {
			w.print(ensureNewline(last))
		}
		delete(logs, ev.Package)
	case ev.Action == "fail":
		l := get(ev.Package)
		sum.Failed++
		sum.FailedPackages = append(sum.FailedPackages, ev.Package)
		w.printf("=== FAIL %s\n", ev.Package)
		for _, o := range l.lines {
			if o.test == "" || l.failed[o.test] {
				w.print(o.text)
			}
		}
		if ev.FailedBuild != "" {
			w.printf("FAIL\t%s [build failed: %s]\n", ev.Package, ev.FailedBuild)
		}
		delete(logs, ev.Package)
	default:
		get(ev.Package)
	}
}

func lastPackageLine(l *pkgLog) string {
	for i := len(l.lines) - 1; i >= 0; i-- {
		if l.lines[i].test == "" && strings.TrimSpace(l.lines[i].text) != "" {
			return l.lines[i].text
		}
	}
	return ""
}

func ensureNewline(s string) string {
	if strings.HasSuffix(s, "\n") {
		return s
	}
	return s + "\n"
}
