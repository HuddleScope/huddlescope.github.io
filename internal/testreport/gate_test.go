package testreport

import (
	"encoding/json"
	"strings"
	"testing"
)

// ev builds one go test -json line.
func ev(action, pkg, test, output string) string {
	m := map[string]any{"Action": action, "Package": pkg}
	if test != "" {
		m["Test"] = test
	}
	if output != "" {
		m["Output"] = output
	}
	b, _ := json.Marshal(m)
	return string(b)
}

// passing returns the events of a package that passed with the given
// coverage line ("81.2" or "[no statements]").
func passing(pkg, cov string) []string {
	line := "coverage: " + cov + "% of statements\n"
	if cov == "[no statements]" {
		line = "coverage: [no statements]\n"
	}
	return []string{
		ev("start", pkg, "", ""),
		ev("run", pkg, "TestX", ""),
		ev("output", pkg, "TestX", "=== RUN   TestX\n"),
		ev("pass", pkg, "TestX", ""),
		ev("output", pkg, "", "PASS\n"),
		ev("output", pkg, "", line),
		ev("output", pkg, "", "ok  \t"+pkg+"\t0.1s\t"+strings.TrimSuffix(line, "\n")+"\n"),
		ev("pass", pkg, "", ""),
	}
}

const (
	core   = "example.com/m/internal/core"
	other  = "example.com/m/internal/other"
	runner = "example.com/m/internal/runner"
	tonly  = "example.com/m/internal/testonly"
	tool   = "example.com/m/cmd/tool"
)

func inventory() []Package {
	return []Package{
		{ImportPath: core, GoFiles: []string{"core.go"}},
		{ImportPath: other, GoFiles: []string{"other.go"}},
		{ImportPath: runner, GoFiles: []string{"runner.go"}},
		{ImportPath: tonly},
		{ImportPath: tool, GoFiles: []string{"main.go"}},
	}
}

func policy() Policy {
	return Policy{Scope: "example.com/m/internal", Core: []string{core}, CoreMin: 80, Min: 70, Exempt: []string{runner}, Mode: "atomic"}
}

// fixture: core 9/10 = 90%, other 3/4 = 75%, runner 1/10 = 10%, tool 0/1.
const goodProfile = `mode: atomic
example.com/m/internal/core/core.go:1.1,2.1 9 4
example.com/m/internal/core/core.go:3.1,4.1 1 0
example.com/m/internal/other/other.go:1.1,2.1 3 1
example.com/m/internal/other/other.go:3.1,4.1 1 0
example.com/m/internal/runner/runner.go:1.1,2.1 1 1
example.com/m/internal/runner/runner.go:3.1,4.1 9 0
example.com/m/cmd/tool/main.go:1.1,2.1 1 0
`

func goodEvents() []string {
	var out []string
	out = append(out, passing(core, "90.0")...)
	out = append(out, passing(other, "75.0")...)
	out = append(out, passing(runner, "10.0")...)
	out = append(out, passing(tonly, "[no statements]")...)
	out = append(out, passing(tool, "0.0")...)
	return out
}

func evaluate(t *testing.T, profile string, events []string, inv []Package, pol Policy) Report {
	t.Helper()
	prof, err := ParseProfile(strings.NewReader(profile))
	if err != nil {
		t.Fatalf("profile: %v", err)
	}
	res, err := ParseEvents(strings.NewReader(strings.Join(events, "\n") + "\n"))
	if err != nil {
		t.Fatalf("events: %v", err)
	}
	return Evaluate(prof, res, inv, pol)
}

func verdict(rep Report, pkg string) Verdict {
	for _, v := range rep.Verdicts {
		if v.Package == pkg {
			return v
		}
	}
	return Verdict{}
}

func TestEvaluate_Passes(t *testing.T) {
	t.Parallel()
	rep := evaluate(t, goodProfile, goodEvents(), inventory(), policy())
	if !rep.Passed() {
		t.Fatalf("want pass, got %+v", rep)
	}
	want := []string{
		"OK: example.com/m/internal/core has 90.0% coverage (>= 80%)",
		"OK: example.com/m/internal/other has 75.0% coverage (>= 70%)",
		"SKIP: example.com/m/internal/runner (exempt by policy)",
		"SKIP: example.com/m/internal/testonly (test-only package, no production statements)",
	}
	if len(rep.Verdicts) != len(want) {
		t.Fatalf("verdicts = %v (cmd/tool is out of scope)", rep.Verdicts)
	}
	for i, w := range want {
		if got := rep.Verdicts[i].String(); got != w {
			t.Errorf("verdict %d = %q, want %q", i, got, w)
		}
	}
}

func replace(events []string, pkg, from, to string) []string {
	out := make([]string, len(events))
	for i, e := range events {
		if strings.Contains(e, `"Package":"`+pkg+`"`) {
			e = strings.ReplaceAll(e, from, to)
		}
		out[i] = e
	}
	return out
}

func TestEvaluate_LowCoverageFails(t *testing.T) {
	t.Parallel()
	// core 7/10 = 70% (< 80), other 2/4 = 50% (< 70).
	prof := strings.NewReplacer(
		"core/core.go:1.1,2.1 9 4", "core/core.go:1.1,2.1 7 4\nexample.com/m/internal/core/core.go:5.1,6.1 2 0",
		"other/other.go:1.1,2.1 3 1", "other/other.go:1.1,2.1 2 1\nexample.com/m/internal/other/other.go:5.1,6.1 1 0",
	).Replace(goodProfile)
	events := replace(replace(goodEvents(), core, "90.0", "70.0"), other, "75.0", "50.0")
	rep := evaluate(t, prof, events, inventory(), policy())
	if rep.Passed() {
		t.Fatal("low coverage must fail")
	}
	if v := verdict(rep, core); v.Status != "FAIL" || !strings.Contains(v.Reason, "70.0% coverage (< 80%)") {
		t.Errorf("core: %v", v)
	}
	if v := verdict(rep, other); v.Status != "FAIL" || !strings.Contains(v.Reason, "50.0% coverage (< 70%)") {
		t.Errorf("other: %v", v)
	}
}

func TestEvaluate_ThresholdUsesPrintedRounding(t *testing.T) {
	t.Parallel()
	// 1599/2000 = 79.95%, printed as 80.0 by go test and go tool cover, so
	// it passes the 80% gate exactly as the old script did.
	prof := strings.Replace(goodProfile, "core/core.go:1.1,2.1 9 4\nexample.com/m/internal/core/core.go:3.1,4.1 1 0",
		"core/core.go:1.1,2.1 1599 4\nexample.com/m/internal/core/core.go:3.1,4.1 401 0", 1)
	rep := evaluate(t, prof, replace(goodEvents(), core, "90.0", "80.0"), inventory(), policy())
	if v := verdict(rep, core); v.Status != "OK" || v.Percent != "80.0" {
		t.Fatalf("core: %v", v)
	}
}

func TestEvaluate_FailsClosed(t *testing.T) {
	t.Parallel()
	failedTest := func() []string {
		e := goodEvents()
		e = replace(e, tool, `"Action":"pass","Package":"`+tool+`","Test"`, `"Action":"fail","Package":"`+tool+`","Test"`)
		return replace(e, tool, `{"Action":"pass","Package":"`+tool+`"}`, `{"Action":"fail","Package":"`+tool+`"}`)
	}
	cases := map[string]struct {
		profile string
		events  []string
		inv     []Package
		pol     Policy
		want    string
	}{
		"test failure outside the gated scope": {events: failedTest(), want: "example.com/m/cmd/tool failed: TestX"},
		"package missing from events": {
			events: goodEvents()[:len(goodEvents())-8], want: "cmd/tool has no test result",
		},
		"truncated stream (no terminal event)": {
			events: goodEvents()[:len(goodEvents())-1], want: "cmd/tool has no test result",
		},
		"foreign package in events": {
			events: append(goodEvents(), passing("example.com/x", "1.0")...), want: "does not list",
		},
		"build failure": {
			events: append(replace(goodEvents(), tool, `{"Action":"pass","Package":"`+tool+`"}`, `{"Action":"fail","Package":"`+tool+`","FailedBuild":"`+tool+` [`+tool+`.test]"}`),
				`{"ImportPath":"`+tool+` [`+tool+`.test]","Action":"build-fail"}`),
			want: "failed to build (" + tool + ")",
		},
		"profile truncated (percent mismatch)": {
			profile: strings.Replace(goodProfile, "example.com/m/internal/other/other.go:3.1,4.1 1 0\n", "", 1),
			want:    "profile and events disagree",
		},
		"gated package missing from profile": {
			profile: strings.Replace(strings.Replace(goodProfile, "example.com/m/internal/other/other.go:3.1,4.1 1 0\n", "", 1), "example.com/m/internal/other/other.go:1.1,2.1 3 1\n", "", 1),
			want:    "other - no statements in the profile",
		},
		"wrong mode": {profile: strings.Replace(goodProfile, "mode: atomic", "mode: set", 1), want: `mode is "set"`},
		"stale file in profile": {
			profile: goodProfile + "example.com/m/internal/core/old.go:1.1,2.1 1 1\n", want: "old.go, which is not a file",
		},
		"core package renamed away": {
			pol: func() Policy { p := policy(); p.Core = []string{"example.com/m/internal/gone"}; return p }(), want: "core package example.com/m/internal/gone is not in",
		},
		"exempt package renamed away": {
			pol: func() Policy { p := policy(); p.Exempt = []string{"example.com/m/internal/gone"}; return p }(), want: "exempt package example.com/m/internal/gone is not in",
		},
		"no coverage line": {
			events: func() []string {
				var out []string
				for _, e := range goodEvents() {
					if !strings.Contains(e, other) || !strings.Contains(e, "coverage:") {
						out = append(out, e)
					}
				}
				return out
			}(),
			want: "other - test binary printed no coverage summary",
		},
		"statements reported as none": {
			events: replace(goodEvents(), other, "75.0% of statements", "[no statements]"), want: "reported [no statements]",
		},
	}
	for name, c := range cases {
		if c.profile == "" {
			c.profile = goodProfile
		}
		if c.events == nil {
			c.events = goodEvents()
		}
		if c.inv == nil {
			c.inv = inventory()
		}
		if c.pol.Scope == "" {
			c.pol = policy()
		}
		rep := evaluate(t, c.profile, c.events, c.inv, c.pol)
		if rep.Passed() {
			t.Errorf("%s: want failure, got pass", name)
			continue
		}
		var all []string
		all = append(all, rep.Errors...)
		for _, v := range rep.Verdicts {
			all = append(all, v.String())
		}
		if joined := strings.Join(all, "\n"); !strings.Contains(joined, c.want) {
			t.Errorf("%s: want %q in:\n%s", name, c.want, joined)
		}
	}
}

func TestParseEvents_FailsClosed(t *testing.T) {
	t.Parallel()
	for name, in := range map[string]string{
		"empty":          "",
		"truncated line": ev("start", core, "", "") + "\n" + `{"Action":"pass","Pack`,
		"not json":       "ok  \texample.com/m\t0.1s\n",
		"no action":      `{"Package":"x"}` + "\n",
		"ended twice":    ev("pass", core, "", "") + "\n" + ev("fail", core, "", "") + "\n",
	} {
		if _, err := ParseEvents(strings.NewReader(in)); err == nil {
			t.Errorf("%s: want error", name)
		}
	}
}
