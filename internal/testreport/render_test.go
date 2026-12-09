package testreport

import (
	"bytes"
	"strings"
	"testing"
)

func TestRender_PassingAndFailing(t *testing.T) {
	t.Parallel()
	failing := []string{
		ev("start", other, "", ""),
		ev("output", other, "TestOK", "=== RUN   TestOK\n"),
		ev("output", other, "TestOK", "    ok_test.go:1: quiet passing log\n"),
		ev("pass", other, "TestOK", ""),
		ev("output", other, "TestBad", "=== RUN   TestBad\n"),
		ev("output", other, "TestBad", "WARNING: DATA RACE\n"),
		ev("output", other, "TestBad", "    testing.go:1: race detected during execution of test\n"),
		ev("output", other, "TestBad", "--- FAIL: TestBad (0.00s)\n"),
		ev("fail", other, "TestBad", ""),
		ev("output", other, "", "FAIL\n"),
		ev("output", other, "", "FAIL\t"+other+"\t0.2s\n"),
		ev("fail", other, "", ""),
	}
	in := strings.Join(append(append(passing(core, "90.0"), failing...),
		`{"ImportPath":"x [x.test]","Action":"build-output","Output":"x.go:1: syntax error\n"}`,
		`{"ImportPath":"x [x.test]","Action":"build-fail"}`,
		ev("start", "example.com/x", "", ""),
		`{"Action":"fail","Package":"example.com/x","FailedBuild":"x [x.test]"}`,
		ev("skip", tonly, "", ""),
	), "\n") + "\n"
	var raw, out bytes.Buffer
	sum, err := Render(strings.NewReader(in), &raw, &out)
	if err != nil {
		t.Fatal(err)
	}
	if raw.String() != in {
		t.Error("raw events must be copied unchanged")
	}
	if sum.OK() || sum.Passed != 1 || sum.Failed != 2 || sum.Skipped != 1 {
		t.Errorf("summary = %+v", sum)
	}
	log := out.String()
	for _, want := range []string{
		"ok  \t" + core + "\t0.1s\tcoverage: 90.0% of statements\n",
		"=== FAIL " + other,
		"WARNING: DATA RACE",
		"--- FAIL: TestBad",
		"FAIL\t" + other + "\t0.2s",
		"x.go:1: syntax error",
		"[build failed: x [x.test]]",
		"1 packages passed, 2 failed, 1 skipped.",
	} {
		if !strings.Contains(log, want) {
			t.Errorf("log lacks %q:\n%s", want, log)
		}
	}
	for _, unwanted := range []string{"quiet passing log", "=== RUN   TestX", "=== RUN   TestOK"} {
		if strings.Contains(log, unwanted) {
			t.Errorf("log should not contain %q:\n%s", unwanted, log)
		}
	}
}

func TestRender_TruncatedAndMalformed(t *testing.T) {
	t.Parallel()
	in := strings.Join([]string{
		ev("start", core, "", ""),
		ev("output", core, "TestHang", "=== RUN   TestHang\n"),
		"go: downloading something",
		`{"Action":"out`,
	}, "\n")
	var out bytes.Buffer
	sum, err := Render(strings.NewReader(in), nil, &out)
	if err != nil {
		t.Fatal(err)
	}
	if sum.OK() || sum.Malformed != 2 || len(sum.Unfinished) != 1 {
		t.Errorf("summary = %+v", sum)
	}
	if log := out.String(); !strings.Contains(log, core+": no result") || !strings.Contains(log, "=== RUN   TestHang") ||
		!strings.Contains(log, "2 malformed event lines") || !strings.Contains(log, "1 without a result") {
		t.Errorf("log:\n%s", log)
	}
}

type failWriter struct{}

func (failWriter) Write([]byte) (int, error) { return 0, bytes.ErrTooLarge }

func TestRender_RawWriteError(t *testing.T) {
	t.Parallel()
	if _, err := Render(strings.NewReader(ev("start", core, "", "")+"\n"), failWriter{}, &bytes.Buffer{}); err == nil {
		t.Fatal("a failed write of the events file must be an error")
	}
}
