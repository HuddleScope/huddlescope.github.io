// Command testreport reads the reports of one `go test` run (issue #436 /
// CI-PERF-03). It never runs a test.
//
//	go test -json ... | testreport render -events FILE
//	    Save the event stream to FILE and print a readable log: one line
//	    per passing package, full output of failing tests and packages.
//	    Exits 1 when a package failed, never finished or the stream held
//	    a line that is not a JSON event.
//
//	testreport coverage -profile FILE -events FILE [policy flags] [packages]
//	    Enforce per-package, statement-weighted coverage from an existing
//	    profile and event stream. The inventory comes from `go list -json`
//	    over the given package patterns (default ./...). Exits 1 when the
//	    gate fails, 2 on a usage or I/O error.
package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"

	"github.com/HuddleScope/huddlescope.github.io/internal/testreport"
)

func main() {
	os.Exit(run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}

func run(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		_, _ = fmt.Fprintln(stderr, "usage: testreport render|coverage [flags]")
		return 2
	}
	switch args[0] {
	case "render":
		return render(args[1:], stdin, stdout, stderr)
	case "coverage":
		return coverage(args[1:], stdout, stderr, goList)
	}
	_, _ = fmt.Fprintf(stderr, "testreport: unknown command %q\n", args[0])
	return 2
}

func render(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("render", flag.ContinueOnError)
	fs.SetOutput(stderr)
	events := fs.String("events", "", "file to save the raw go test -json stream to (required)")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *events == "" {
		_, _ = fmt.Fprintln(stderr, "testreport render: -events is required")
		return 2
	}
	f, err := os.Create(*events)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "testreport render: %v\n", err)
		return 2
	}
	sum, rerr := testreport.Render(stdin, f, stdout)
	if cerr := f.Close(); rerr == nil {
		rerr = cerr
	}
	if rerr != nil {
		_, _ = fmt.Fprintf(stderr, "testreport render: %v\n", rerr)
		return 2
	}
	if !sum.OK() {
		return 1
	}
	return 0
}

type lister func(patterns []string) ([]testreport.Package, error)

func goList(patterns []string) ([]testreport.Package, error) {
	args := append([]string{"list", "-json=ImportPath,GoFiles,CgoFiles"}, patterns...)
	cmd := exec.Command("go", args...) // #nosec G204: fixed go list subcommand; patterns are package patterns from the developer/CI command line, no shell
	var errb bytes.Buffer
	cmd.Stderr = &errb
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("go list: %v: %s", err, strings.TrimSpace(errb.String()))
	}
	var pkgs []testreport.Package
	dec := json.NewDecoder(bytes.NewReader(out))
	for {
		var p testreport.Package
		if err := dec.Decode(&p); errors.Is(err, io.EOF) {
			break
		} else if err != nil {
			return nil, fmt.Errorf("go list output: %w", err)
		}
		pkgs = append(pkgs, p)
	}
	if len(pkgs) == 0 {
		return nil, fmt.Errorf("go list %s matched no packages", strings.Join(patterns, " "))
	}
	return pkgs, nil
}

func coverage(args []string, stdout, stderr io.Writer, list lister) int {
	fs := flag.NewFlagSet("coverage", flag.ContinueOnError)
	fs.SetOutput(stderr)
	profile := fs.String("profile", "", "coverage profile from go test -coverprofile (required)")
	events := fs.String("events", "", "event stream from go test -json (required)")
	scope := fs.String("scope", "", "gate this import path and the packages below it (required)")
	core := fs.String("core", "", "comma-separated packages that need -core-min")
	coreMin := fs.Float64("core-min", 80, "minimum coverage for -core packages")
	min := fs.Float64("min", 70, "minimum coverage for the other gated packages")
	exempt := fs.String("exempt", "", "comma-separated packages reported but not gated")
	mode := fs.String("mode", "atomic", "required profile mode")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *profile == "" || *events == "" || *scope == "" {
		_, _ = fmt.Fprintln(stderr, "testreport coverage: -profile, -events and -scope are required")
		return 2
	}
	patterns := fs.Args()
	if len(patterns) == 0 {
		patterns = []string{"./..."}
	}

	prof, err := parseFile(*profile, func(r io.Reader) (*testreport.Profile, error) { return testreport.ParseProfile(r) })
	if err != nil {
		_, _ = fmt.Fprintf(stdout, "FAIL: %v\n", err)
		return 1
	}
	res, err := parseFile(*events, func(r io.Reader) (*testreport.Results, error) { return testreport.ParseEvents(r) })
	if err != nil {
		_, _ = fmt.Fprintf(stdout, "FAIL: %v\n", err)
		return 1
	}
	inv, err := list(patterns)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "testreport coverage: %v\n", err)
		return 2
	}
	rep := testreport.Evaluate(prof, res, inv, testreport.Policy{
		Scope:   *scope,
		Core:    splitList(*core),
		CoreMin: *coreMin,
		Min:     *min,
		Exempt:  splitList(*exempt),
		Mode:    *mode,
	})
	for _, e := range rep.Errors {
		_, _ = fmt.Fprintf(stdout, "FAIL: %s\n", e)
	}
	for _, v := range rep.Verdicts {
		_, _ = fmt.Fprintln(stdout, v)
	}
	if !rep.Passed() {
		_, _ = fmt.Fprintln(stdout, "Coverage gate FAILED.")
		return 1
	}
	_, _ = fmt.Fprintf(stdout, "Coverage gate passed (core >= %g%%, other packages under %s >= %g%%).\n", *coreMin, *scope, *min)
	return 0
}

func parseFile[T any](name string, parse func(io.Reader) (T, error)) (T, error) {
	var zero T
	f, err := os.Open(name) // #nosec G304: a report path the developer/CI passes on the command line
	if err != nil {
		return zero, fmt.Errorf("cannot read report: %w", err)
	}
	defer func() { _ = f.Close() }()
	v, err := parse(f)
	if err != nil {
		return zero, fmt.Errorf("%s: %w", name, err)
	}
	return v, nil
}

func splitList(s string) []string {
	var out []string
	for _, f := range strings.Split(s, ",") {
		if f = strings.TrimSpace(f); f != "" {
			out = append(out, f)
		}
	}
	return out
}
