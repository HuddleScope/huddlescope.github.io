// Package testreport reads the reports of one `go test` run (issue #436 /
// CI-PERF-03) without running any test: the merged coverage profile written
// by -coverprofile and the event stream written by -json. It renders the
// event stream as a readable log and enforces the per-package coverage gate
// from those two files alone.
//
// Everything here is pure: callers pass file contents and the package
// inventory from `go list`, so the gate can be tested on fixtures and runs
// zero tests in CI.
package testreport

import (
	"bufio"
	"fmt"
	"io"
	"path"
	"strconv"
	"strings"
)

// Block is one coverage block of a profile line
// "file:startLine.startCol,endLine.endCol numStmts count".
type Block struct {
	File                string
	StartLine, StartCol int
	EndLine, EndCol     int
	NumStmts            int
	Count               int64
}

func (b Block) key() string {
	return fmt.Sprintf("%s:%d.%d,%d.%d", b.File, b.StartLine, b.StartCol, b.EndLine, b.EndCol)
}

// Profile is a parsed coverage profile with duplicate blocks merged.
type Profile struct {
	Mode   string
	Blocks []Block
}

var validModes = map[string]bool{"set": true, "count": true, "atomic": true}

// ParseProfile parses a Go coverage profile. It fails closed: an empty file,
// a missing or unknown mode line, a malformed or truncated block line, a
// negative or non-numeric count, or the same block listed twice with a
// different statement count is an error. A block listed twice with the same
// statement count is merged (counts added), as `go tool cover` does.
func ParseProfile(r io.Reader) (*Profile, error) {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	p := &Profile{}
	index := map[string]int{}
	lineNo := 0
	for sc.Scan() {
		lineNo++
		line := sc.Text()
		if lineNo == 1 {
			mode, ok := strings.CutPrefix(line, "mode: ")
			if !ok || !validModes[mode] {
				return nil, fmt.Errorf("coverage profile line 1: want \"mode: set|count|atomic\", got %q", line)
			}
			p.Mode = mode
			continue
		}
		if line == "" {
			return nil, fmt.Errorf("coverage profile line %d: empty line", lineNo)
		}
		b, err := parseBlock(line)
		if err != nil {
			return nil, fmt.Errorf("coverage profile line %d: %w", lineNo, err)
		}
		if i, dup := index[b.key()]; dup {
			if p.Blocks[i].NumStmts != b.NumStmts {
				return nil, fmt.Errorf("coverage profile line %d: block %s listed with %d and %d statements", lineNo, b.key(), p.Blocks[i].NumStmts, b.NumStmts)
			}
			p.Blocks[i].Count += b.Count
			continue
		}
		index[b.key()] = len(p.Blocks)
		p.Blocks = append(p.Blocks, b)
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("coverage profile: %w", err)
	}
	if lineNo == 0 {
		return nil, fmt.Errorf("coverage profile is empty")
	}
	return p, nil
}

// parseBlock parses "file:a.b,c.d n m". The file name may itself contain
// colons, so the position is taken after the last one.
func parseBlock(line string) (Block, error) {
	var b Block
	colon := strings.LastIndexByte(line, ':')
	if colon <= 0 {
		return b, fmt.Errorf("malformed block %q", line)
	}
	b.File = line[:colon]
	fields := strings.Fields(line[colon+1:])
	if len(fields) != 3 || strings.Count(line[colon+1:], " ") != 2 {
		return b, fmt.Errorf("malformed block %q", line)
	}
	start, end, ok := strings.Cut(fields[0], ",")
	if !ok {
		return b, fmt.Errorf("malformed block position %q", line)
	}
	var err error
	if b.StartLine, b.StartCol, err = parsePos(start); err != nil {
		return b, fmt.Errorf("malformed block %q: %w", line, err)
	}
	if b.EndLine, b.EndCol, err = parsePos(end); err != nil {
		return b, fmt.Errorf("malformed block %q: %w", line, err)
	}
	if b.EndLine < b.StartLine || (b.EndLine == b.StartLine && b.EndCol < b.StartCol) {
		return b, fmt.Errorf("block %q ends before it starts", line)
	}
	if b.NumStmts, err = strconv.Atoi(fields[1]); err != nil || b.NumStmts < 0 {
		return b, fmt.Errorf("invalid statement count in %q", line)
	}
	if b.Count, err = strconv.ParseInt(fields[2], 10, 64); err != nil || b.Count < 0 {
		return b, fmt.Errorf("invalid execution count in %q", line)
	}
	return b, nil
}

func parsePos(s string) (int, int, error) {
	l, c, ok := strings.Cut(s, ".")
	if !ok {
		return 0, 0, fmt.Errorf("position %q is not line.col", s)
	}
	line, err1 := strconv.Atoi(l)
	col, err2 := strconv.Atoi(c)
	if err1 != nil || err2 != nil || line < 1 || col < 1 {
		return 0, 0, fmt.Errorf("invalid position %q", s)
	}
	return line, col, nil
}

// Package is the part of `go list -json` the gate needs.
type Package struct {
	ImportPath string
	GoFiles    []string
	CgoFiles   []string
}

// HasProductionFiles reports whether the package has non-test Go files.
func (p Package) HasProductionFiles() bool { return len(p.GoFiles)+len(p.CgoFiles) > 0 }

// Statements is a statement-weighted coverage tally.
type Statements struct {
	Total, Covered int
}

// Percent returns covered/total as a percentage (0 when there are none).
func (s Statements) Percent() float64 {
	if s.Total == 0 {
		return 0
	}
	return 100 * float64(s.Covered) / float64(s.Total)
}

// Rounded formats the percentage the way `go test` and `go tool cover -func`
// print it (one decimal).
func (s Statements) Rounded() string { return fmt.Sprintf("%.1f", s.Percent()) }

// ByPackage attributes every block to its package. A block's file is the
// package import path joined with the file name, so it must name one of the
// package's files listed by `go list`. A file that is not in the inventory
// means the profile does not belong to this tree (stale, foreign or
// corrupted) and is an error.
func (p *Profile) ByPackage(pkgs []Package) (map[string]Statements, error) {
	files := map[string]string{}
	for _, pkg := range pkgs {
		for _, f := range append(append([]string{}, pkg.GoFiles...), pkg.CgoFiles...) {
			files[pkg.ImportPath+"/"+f] = pkg.ImportPath
		}
	}
	out := map[string]Statements{}
	for _, b := range p.Blocks {
		pkg, ok := files[b.File]
		if !ok {
			return nil, fmt.Errorf("coverage profile names %s, which is not a file of any package in `go list` (dir %s)", b.File, path.Dir(b.File))
		}
		s := out[pkg]
		s.Total += b.NumStmts
		if b.Count > 0 {
			s.Covered += b.NumStmts
		}
		out[pkg] = s
	}
	return out, nil
}
