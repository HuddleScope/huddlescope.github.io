package testreport

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestRealGoTestRun runs the real toolchain on a synthetic module with the
// exact flags of scripts/test-suite.sh and gates the reports it writes:
// a data race and a failing test fail the run, deliberately low coverage
// fails the gate, and the percentages computed from the merged profile
// equal the ones each test binary printed.
func TestRealGoTestRun(t *testing.T) {
	if testing.Short() {
		t.Skip("runs go test on a synthetic module")
	}
	t.Parallel()
	dir := t.TempDir()
	files := map[string]string{
		"go.mod":                       "module example.com/m\n\ngo 1.22\n",
		"internal/good/good.go":        "package good\n\nfunc F(x int) int {\n\tif x > 0 {\n\t\treturn 1\n\t}\n\treturn 2\n}\n",
		"internal/good/good_test.go":   "package good\n\nimport \"testing\"\n\nfunc TestF(t *testing.T) {\n\tif F(1) != 1 {\n\t\tt.Fatal(1)\n\t}\n}\n",
		"internal/good/x_test.go":      "package good_test\n\nimport (\n\t\"testing\"\n\n\t\"example.com/m/internal/good\"\n)\n\nfunc TestG(t *testing.T) {\n\tif good.F(-1) != 2 {\n\t\tt.Fatal(2)\n\t}\n}\n",
		"internal/low/low.go":          "package low\n\nfunc A() int { return 1 }\n\nfunc B() int { return 2 }\n\nfunc C() int { return 3 }\n",
		"internal/low/low_test.go":     "package low\n\nimport \"testing\"\n\nfunc TestA(t *testing.T) {\n\tif A() != 1 {\n\t\tt.Fatal()\n\t}\n}\n",
		"internal/racy/racy.go":        "package racy\n\nfunc Inc(p *int) { *p++ }\n",
		"internal/racy/racy_test.go":   "package racy\n\nimport (\n\t\"sync\"\n\t\"testing\"\n)\n\nfunc TestRace(t *testing.T) {\n\tn := 0\n\tvar wg sync.WaitGroup\n\tfor i := 0; i < 4; i++ {\n\t\twg.Add(1)\n\t\tgo func() { defer wg.Done(); Inc(&n) }()\n\t}\n\twg.Wait()\n}\n",
		"internal/fails/fails.go":      "package fails\n\nfunc H() int { return 4 }\n",
		"internal/fails/fails_test.go": "package fails\n\nimport \"testing\"\n\nfunc TestH(t *testing.T) {\n\tif H() != 5 {\n\t\tt.Fatal(\"deliberate failure\")\n\t}\n}\n",
		"internal/notests/n.go":        "package notests\n\nfunc N() int { return 5 }\n",
		"internal/types/types.go":      "package types\n\ntype T struct{ A int }\n",
		"internal/types/t_test.go":     "package types\n\nimport \"testing\"\n\nfunc TestT(t *testing.T) { _ = T{} }\n",
	}
	for name, body := range files {
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	profile := filepath.Join(dir, "coverage.out")
	cmd := exec.Command("go", "test", "-race", "-covermode=atomic", "-coverprofile="+profile, "-json", "-vet=off", "-count=1", "./...")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GOFLAGS=", "GOWORK=off", "GOTOOLCHAIN=local")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	stream, err := cmd.Output()
	if err == nil {
		t.Fatal("go test must fail: the module has a data race and a failing test")
	}
	if strings.Contains(stderr.String(), "-race requires cgo") {
		t.Skip("race detector unavailable here: " + stderr.String())
	}

	var log bytes.Buffer
	sum, err := Render(bytes.NewReader(stream), nil, &log)
	if err != nil {
		t.Fatal(err)
	}
	if sum.OK() || sum.Failed != 2 || sum.Malformed != 0 || len(sum.Unfinished) != 0 {
		t.Fatalf("render summary %+v\n%s\nstderr: %s", sum, log.String(), stderr.String())
	}
	for _, want := range []string{"WARNING: DATA RACE", "deliberate failure"} {
		if !strings.Contains(log.String(), want) {
			t.Errorf("readable log lacks %q:\n%s", want, log.String())
		}
	}

	listCmd := exec.Command("go", "list", "-json=ImportPath,GoFiles,CgoFiles", "./...")
	listCmd.Dir = dir
	listCmd.Env = cmd.Env
	out, err := listCmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	var inv []Package
	dec := json.NewDecoder(bytes.NewReader(out))
	for dec.More() {
		var p Package
		if err := dec.Decode(&p); err != nil {
			t.Fatal(err)
		}
		inv = append(inv, p)
	}

	f, err := os.Open(profile)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	prof, err := ParseProfile(f)
	if err != nil {
		t.Fatal(err)
	}
	res, err := ParseEvents(bytes.NewReader(stream))
	if err != nil {
		t.Fatal(err)
	}
	rep := Evaluate(prof, res, inv, Policy{Scope: "example.com/m/internal", Core: []string{"example.com/m/internal/good"}, CoreMin: 80, Min: 70, Mode: "atomic"})
	if rep.Passed() {
		t.Fatal("the gate must fail")
	}
	got := map[string]string{}
	for _, v := range rep.Verdicts {
		got[strings.TrimPrefix(v.Package, "example.com/m/internal/")] = v.String()
	}
	expect := map[string]string{
		"good":    "OK: example.com/m/internal/good has 100.0% coverage (>= 80%)",
		"low":     "FAIL: example.com/m/internal/low - has 33.3% coverage (< 70%)",
		"racy":    "FAIL: example.com/m/internal/racy - test failed or did not run",
		"fails":   "FAIL: example.com/m/internal/fails - test failed or did not run",
		"notests": "FAIL: example.com/m/internal/notests - has 0.0% coverage (< 70%)",
		"types":   "FAIL: example.com/m/internal/types - no coverage data (no statements in the profile)",
	}
	for k, want := range expect {
		if got[k] != want {
			t.Errorf("%s: got %q, want %q", k, got[k], want)
		}
	}
	errs := strings.Join(rep.Errors, "\n")
	for _, want := range []string{"internal/racy failed: TestRace", "internal/fails failed: TestH"} {
		if !strings.Contains(errs, want) {
			t.Errorf("errors lack %q:\n%s", want, errs)
		}
	}
}
