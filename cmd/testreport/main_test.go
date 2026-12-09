package main

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/HuddleScope/huddlescope.github.io/internal/testreport"
)

const pkgA = "example.com/m/internal/a"

func writeReports(t *testing.T, profile, events string) (string, string) {
	t.Helper()
	dir := t.TempDir()
	p, e := filepath.Join(dir, "coverage.out"), filepath.Join(dir, "events.jsonl")
	if err := os.WriteFile(p, []byte(profile), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(e, []byte(events), 0o600); err != nil {
		t.Fatal(err)
	}
	return p, e
}

func events(cov string) string {
	return `{"Action":"start","Package":"` + pkgA + `"}
{"Action":"output","Package":"` + pkgA + `","Output":"coverage: ` + cov + `% of statements\n"}
{"Action":"pass","Package":"` + pkgA + `"}
`
}

func fakeList(pkgs ...testreport.Package) lister {
	return func([]string) ([]testreport.Package, error) { return pkgs, nil }
}

func runCoverage(t *testing.T, profile, evs string, extra ...string) (int, string) {
	t.Helper()
	p, e := writeReports(t, profile, evs)
	var out, errb bytes.Buffer
	args := append([]string{"-profile", p, "-events", e, "-scope", "example.com/m/internal", "-core", pkgA}, extra...)
	code := coverage(args, &out, &errb, fakeList(testreport.Package{ImportPath: pkgA, GoFiles: []string{"a.go"}}))
	return code, out.String() + errb.String()
}

func TestCoverage_PassAndFail(t *testing.T) {
	t.Parallel()
	prof := "mode: atomic\n" + pkgA + "/a.go:1.1,2.1 4 1\n" + pkgA + "/a.go:3.1,4.1 1 0\n"
	if code, out := runCoverage(t, prof, events("80.0")); code != 0 || !strings.Contains(out, "OK: "+pkgA+" has 80.0% coverage (>= 80%)") {
		t.Fatalf("code %d:\n%s", code, out)
	}
	if code, out := runCoverage(t, prof, events("80.0"), "-core-min", "81"); code != 1 || !strings.Contains(out, "Coverage gate FAILED") {
		t.Fatalf("code %d:\n%s", code, out)
	}
	if code, out := runCoverage(t, "mode: atomic\n"+pkgA+"/a.go:1.1,2.1 4 1\n", events("80.0")); code != 1 || !strings.Contains(out, "disagree") {
		t.Fatalf("truncated profile: code %d:\n%s", code, out)
	}
	if code, out := runCoverage(t, prof, events("80.0")[:40]); code != 1 || !strings.Contains(out, "not a go test -json event") {
		t.Fatalf("truncated events: code %d:\n%s", code, out)
	}
	if code, out := runCoverage(t, "", events("80.0")); code != 1 || !strings.Contains(out, "empty") {
		t.Fatalf("empty profile: code %d:\n%s", code, out)
	}
}

func TestCoverage_UsageAndMissingReports(t *testing.T) {
	t.Parallel()
	var out, errb bytes.Buffer
	if code := coverage(nil, &out, &errb, fakeList()); code != 2 {
		t.Errorf("missing flags: code %d", code)
	}
	if code := coverage([]string{"-bogus"}, &out, &errb, fakeList()); code != 2 {
		t.Errorf("bad flag: code %d", code)
	}
	dir := t.TempDir()
	out.Reset()
	code := coverage([]string{"-profile", filepath.Join(dir, "none"), "-events", filepath.Join(dir, "none"), "-scope", "x"}, &out, &errb, fakeList())
	if code != 1 || !strings.Contains(out.String(), "cannot read report") {
		t.Errorf("missing report: code %d: %s", code, out.String())
	}
	p, e := writeReports(t, "mode: atomic\n", events("0.0"))
	if code := coverage([]string{"-profile", p, "-events", "/nonexistent/x", "-scope", "x"}, &out, &errb, fakeList()); code != 1 {
		t.Errorf("missing events: code %d", code)
	}
	failing := func([]string) ([]testreport.Package, error) { return nil, errors.New("boom") }
	if code := coverage([]string{"-profile", p, "-events", e, "-scope", "x"}, &out, &errb, failing); code != 2 {
		t.Errorf("go list failure: code %d", code)
	}
}

func TestRun_Dispatch(t *testing.T) {
	t.Parallel()
	var out, errb bytes.Buffer
	if code := run(nil, strings.NewReader(""), &out, &errb); code != 2 {
		t.Errorf("no command: %d", code)
	}
	if code := run([]string{"nope"}, strings.NewReader(""), &out, &errb); code != 2 {
		t.Errorf("unknown command: %d", code)
	}
	if code := run([]string{"render"}, strings.NewReader(""), &out, &errb); code != 2 {
		t.Errorf("render without -events: %d", code)
	}
	evFile := filepath.Join(t.TempDir(), "ev.jsonl")
	if code := run([]string{"render", "-events", evFile}, strings.NewReader(events("1.0")), &out, &errb); code != 0 {
		t.Errorf("render pass: %d\n%s", code, out.String())
	}
	if b, _ := os.ReadFile(evFile); string(b) != events("1.0") {
		t.Errorf("events not saved: %q", b)
	}
	if code := run([]string{"render", "-events", evFile}, strings.NewReader(`{"Action":"fail","Package":"x"}`+"\n"), &out, &errb); code != 1 {
		t.Errorf("render fail: %d", code)
	}
	if code := run([]string{"render", "-events", filepath.Join(t.TempDir(), "no", "dir")}, strings.NewReader(""), &out, &errb); code != 2 {
		t.Errorf("render unwritable: %d", code)
	}
}

func TestGoList(t *testing.T) {
	t.Parallel()
	pkgs, err := goList([]string{"github.com/HuddleScope/huddlescope.github.io/internal/testreport"})
	if err != nil || len(pkgs) != 1 || len(pkgs[0].GoFiles) == 0 {
		t.Fatalf("goList = %+v, %v", pkgs, err)
	}
	if _, err := goList([]string{"./does-not-exist/..."}); err == nil {
		t.Error("a pattern matching nothing must fail")
	}
}
