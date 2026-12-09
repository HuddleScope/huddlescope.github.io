package testreport

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
)

// Policy is the coverage gate. Thresholds are compared with the percentage
// rounded to one decimal, the number `go test` and `go tool cover -func`
// print, which is what the previous per-package gate compared.
type Policy struct {
	// Scope selects the gated packages: the import path itself and every
	// package below it.
	Scope string
	// Core packages need CoreMin; every other gated package needs Min.
	Core    []string
	CoreMin float64
	Min     float64
	// Exempt packages are reported but not gated.
	Exempt []string
	// Mode is the required profile mode ("" accepts any).
	Mode string
}

// Verdict is the gate's decision for one package.
type Verdict struct {
	Package string
	Status  string // OK, FAIL or SKIP
	Percent string // one-decimal percentage, "" when not measured
	Min     float64
	Reason  string
}

func (v Verdict) String() string {
	switch v.Status {
	case "OK":
		return fmt.Sprintf("OK: %s has %s%% coverage (>= %g%%)", v.Package, v.Percent, v.Min)
	case "SKIP":
		return fmt.Sprintf("SKIP: %s (%s)", v.Package, v.Reason)
	}
	return fmt.Sprintf("FAIL: %s - %s", v.Package, v.Reason)
}

// Report is the gate's outcome: per-package verdicts plus report-level
// errors that are not tied to one gated package.
type Report struct {
	Verdicts []Verdict
	Errors   []string
}

// Passed reports whether nothing failed.
func (r Report) Passed() bool {
	if len(r.Errors) > 0 {
		return false
	}
	for _, v := range r.Verdicts {
		if v.Status == "FAIL" {
			return false
		}
	}
	return true
}

func inScope(scope, pkg string) bool {
	return pkg == scope || strings.HasPrefix(pkg, scope+"/")
}

// Evaluate checks one test run's reports against the inventory and the
// policy. It never runs a test. It fails closed:
//
//   - every package in the inventory must have a terminal result in the
//     events (a missing one means the run was partial or truncated), and the
//     events must not name packages outside the inventory;
//   - any failed test, package or build anywhere in the run fails the gate;
//   - the profile must use Policy.Mode and name only inventory files;
//   - for each gated package the percentage computed from the profile must
//     equal the one its test binary printed, so a truncated or mismatched
//     profile cannot pass;
//   - a gated package with production files but no measured statements
//     fails, as does one below its threshold.
//
// Test-only packages (no production files) and Policy.Exempt packages are
// skipped, as before.
func Evaluate(prof *Profile, res *Results, inv []Package, pol Policy) Report {
	var rep Report
	fail := func(format string, a ...any) { rep.Errors = append(rep.Errors, fmt.Sprintf(format, a...)) }

	if pol.Mode != "" && prof.Mode != pol.Mode {
		fail("coverage profile mode is %q, want %q", prof.Mode, pol.Mode)
	}
	byPkg, err := prof.ByPackage(inv)
	if err != nil {
		fail("%v", err)
	}

	known := map[string]bool{}
	for _, p := range inv {
		known[p.ImportPath] = true
	}
	var foreign []string
	for name := range res.Packages {
		if !known[name] {
			foreign = append(foreign, name)
		}
	}
	sort.Strings(foreign)
	for _, name := range foreign {
		fail("test events name package %s, which `go list` does not list (stale or foreign report)", name)
	}
	for _, b := range res.BuildFailed {
		fail("build failed: %s", b)
	}
	for _, p := range inv {
		r := res.Packages[p.ImportPath]
		switch {
		case r == nil || r.Action == "":
			fail("%s has no test result in the events (run incomplete, truncated or partial)", p.ImportPath)
		case r.Action == "fail":
			fail("%s failed%s", p.ImportPath, failDetail(r))
		}
	}

	core := map[string]bool{}
	for _, c := range pol.Core {
		core[c] = true
		if !known[c] {
			fail("core package %s is not in `go list`", c)
		}
	}
	exempt := map[string]bool{}
	for _, e := range pol.Exempt {
		exempt[e] = true
		if !known[e] {
			fail("exempt package %s is not in `go list`", e)
		}
	}

	gated := append([]Package(nil), inv...)
	sort.Slice(gated, func(i, j int) bool {
		ci, cj := core[gated[i].ImportPath], core[gated[j].ImportPath]
		if ci != cj {
			return ci
		}
		return gated[i].ImportPath < gated[j].ImportPath
	})
	for _, p := range gated {
		if !inScope(pol.Scope, p.ImportPath) {
			continue
		}
		min := pol.Min
		if core[p.ImportPath] {
			min = pol.CoreMin
		}
		v := Verdict{Package: p.ImportPath, Min: min}
		switch {
		case exempt[p.ImportPath]:
			v.Status, v.Reason = "SKIP", "exempt by policy"
		case !p.HasProductionFiles():
			v.Status, v.Reason = "SKIP", "test-only package, no production statements"
		default:
			v = judge(v, byPkg[p.ImportPath], res.Packages[p.ImportPath])
		}
		rep.Verdicts = append(rep.Verdicts, v)
	}
	return rep
}

func judge(v Verdict, st Statements, r *PackageResult) Verdict {
	v.Status = "FAIL"
	if r == nil || r.Action != "pass" {
		v.Reason = "test failed or did not run"
		return v
	}
	if !r.CoverageSeen {
		v.Reason = "test binary printed no coverage summary"
		return v
	}
	if st.Total == 0 {
		v.Reason = "no coverage data (no statements in the profile)"
		if !r.NoStatements {
			v.Reason = fmt.Sprintf("no statements in the profile, but the test run reported %s%%", r.Coverage)
		}
		return v
	}
	v.Percent = st.Rounded()
	if r.NoStatements || r.Coverage != v.Percent {
		reported := r.Coverage + "%"
		if r.NoStatements {
			reported = "[no statements]"
		}
		v.Reason = fmt.Sprintf("profile gives %s%% but the test run reported %s (profile and events disagree)", v.Percent, reported)
		return v
	}
	pct, err := strconv.ParseFloat(v.Percent, 64)
	if err != nil {
		v.Reason = fmt.Sprintf("invalid percentage %q", v.Percent)
		return v
	}
	if pct < v.Min {
		v.Reason = fmt.Sprintf("has %s%% coverage (< %g%%)", v.Percent, v.Min)
		return v
	}
	v.Status = "OK"
	return v
}

func failDetail(r *PackageResult) string {
	switch {
	case r.FailedBuild != "":
		return " to build (" + trimBuild(r.FailedBuild) + ")"
	case len(r.FailedTests) > 0:
		return ": " + strings.Join(r.FailedTests, ", ")
	}
	return ""
}
