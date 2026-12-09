package testreport

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"regexp"
	"strings"
)

// Event is one line of `go test -json` (cmd/test2json), including the
// build events (ImportPath, build-output, build-fail) go test emits in JSON
// mode.
type Event struct {
	Action      string
	Package     string
	Test        string
	Output      string
	ImportPath  string
	FailedBuild string
	Elapsed     float64
}

func decodeEvent(line []byte) (Event, error) {
	var ev Event
	if err := json.Unmarshal(line, &ev); err != nil {
		return ev, err
	}
	if ev.Action == "" {
		return ev, fmt.Errorf("event without Action")
	}
	return ev, nil
}

// PackageResult is what the event stream says about one package.
type PackageResult struct {
	// Action is the package's terminal action: pass, fail or skip ("" when
	// the stream has none, e.g. truncated or never run).
	Action string
	// Coverage is the percentage the test binary printed ("81.2"), "" for
	// "[no statements]" or when nothing was printed.
	Coverage string
	// NoStatements is set when the test binary printed "[no statements]".
	NoStatements bool
	// CoverageSeen is set when any coverage line was printed.
	CoverageSeen bool
	// FailedTests lists the tests reported as failed.
	FailedTests []string
	// FailedBuild names the build that failed, if any.
	FailedBuild string
}

// Results is the parsed event stream.
type Results struct {
	Packages    map[string]*PackageResult
	BuildFailed []string
}

var coverageLine = regexp.MustCompile(`coverage: (?:(\d+\.\d)% of statements|(\[no statements\]))`)

// ParseEvents parses a complete `go test -json` stream. It fails closed on
// an empty stream and on any line that is not a JSON event (a truncated
// last line included).
func ParseEvents(r io.Reader) (*Results, error) {
	res := &Results{Packages: map[string]*PackageResult{}}
	pkg := func(name string) *PackageResult {
		p := res.Packages[name]
		if p == nil {
			p = &PackageResult{}
			res.Packages[name] = p
		}
		return p
	}
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64*1024), 16*1024*1024)
	n := 0
	for sc.Scan() {
		n++
		ev, err := decodeEvent(sc.Bytes())
		if err != nil {
			return nil, fmt.Errorf("test events line %d is not a go test -json event (%v): %.120q", n, err, sc.Text())
		}
		switch {
		case ev.Action == "build-fail":
			res.BuildFailed = append(res.BuildFailed, ev.ImportPath)
		case ev.Package == "":
			// build-output and other package-less events.
		case ev.Test != "":
			if ev.Action == "fail" {
				p := pkg(ev.Package)
				p.FailedTests = append(p.FailedTests, ev.Test)
			}
		case ev.Action == "output":
			if m := coverageLine.FindStringSubmatch(ev.Output); m != nil {
				p := pkg(ev.Package)
				p.CoverageSeen = true
				p.Coverage = m[1]
				p.NoStatements = m[2] != ""
			}
		case ev.Action == "pass" || ev.Action == "fail" || ev.Action == "skip":
			p := pkg(ev.Package)
			if p.Action != "" && p.Action != ev.Action {
				return nil, fmt.Errorf("test events line %d: package %s ended twice (%s, then %s)", n, ev.Package, p.Action, ev.Action)
			}
			p.Action = ev.Action
			if ev.FailedBuild != "" {
				p.FailedBuild = ev.FailedBuild
			}
		default:
			pkg(ev.Package) // start and friends: the package was seen
		}
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("test events: %w", err)
	}
	if n == 0 {
		return nil, fmt.Errorf("test events file is empty")
	}
	return res, nil
}

// trimBuild turns "pkg [pkg.test]" into "pkg".
func trimBuild(importPath string) string {
	if i := strings.Index(importPath, " ["); i >= 0 {
		return importPath[:i]
	}
	return importPath
}
