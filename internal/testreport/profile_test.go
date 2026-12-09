package testreport

import (
	"strings"
	"testing"
)

func TestParseProfile_ValidAndMergesDuplicates(t *testing.T) {
	t.Parallel()
	p, err := ParseProfile(strings.NewReader(`mode: atomic
example.com/m/a/a.go:4.2,4.11 1 2
example.com/m/a/a.go:5.3,6.1 2 0
example.com/m/a/a.go:4.2,4.11 1 3
example.com/m/b/x:y.go:1.1,1.5 1 0
`))
	if err != nil {
		t.Fatal(err)
	}
	if p.Mode != "atomic" || len(p.Blocks) != 3 {
		t.Fatalf("got mode %q, %d blocks", p.Mode, len(p.Blocks))
	}
	if p.Blocks[0].Count != 5 {
		t.Errorf("duplicate block counts not summed: %d", p.Blocks[0].Count)
	}
	if p.Blocks[2].File != "example.com/m/b/x:y.go" {
		t.Errorf("file with a colon parsed as %q", p.Blocks[2].File)
	}
}

func TestParseProfile_FailsClosed(t *testing.T) {
	t.Parallel()
	cases := map[string]string{
		"empty":                  "",
		"no mode":                "example.com/m/a/a.go:4.2,4.11 1 2\n",
		"unknown mode":           "mode: fuzzy\n",
		"truncated line":         "mode: atomic\nexample.com/m/a/a.go:4.2,4.11 1\n",
		"truncated position":     "mode: atomic\nexample.com/m/a/a.go:4.2,4\n",
		"negative count":         "mode: atomic\nexample.com/m/a/a.go:4.2,4.11 1 -1\n",
		"negative statements":    "mode: atomic\nexample.com/m/a/a.go:4.2,4.11 -1 1\n",
		"non-numeric count":      "mode: atomic\nexample.com/m/a/a.go:4.2,4.11 1 x\n",
		"extra field":            "mode: atomic\nexample.com/m/a/a.go:4.2,4.11 1 1 1\n",
		"double space":           "mode: atomic\nexample.com/m/a/a.go:4.2,4.11  1 1\n",
		"no comma":               "mode: atomic\nexample.com/m/a/a.go:4.2 1 1\n",
		"no file":                "mode: atomic\n:4.2,4.11 1 1\n",
		"zero line":              "mode: atomic\nexample.com/m/a/a.go:0.2,4.11 1 1\n",
		"ends before start":      "mode: atomic\nexample.com/m/a/a.go:9.2,4.11 1 1\n",
		"blank line":             "mode: atomic\n\nexample.com/m/a/a.go:4.2,4.11 1 1\n",
		"inconsistent duplicate": "mode: atomic\nexample.com/m/a/a.go:4.2,4.11 1 1\nexample.com/m/a/a.go:4.2,4.11 2 1\n",
	}
	for name, in := range cases {
		if _, err := ParseProfile(strings.NewReader(in)); err == nil {
			t.Errorf("%s: want error", name)
		}
	}
}

func TestByPackage_StatementWeighted(t *testing.T) {
	t.Parallel()
	p, err := ParseProfile(strings.NewReader(`mode: atomic
example.com/m/a/a.go:1.1,2.1 3 1
example.com/m/a/b.go:1.1,2.1 1 0
example.com/m/a/b.go:3.1,4.1 0 0
example.com/m/c/c.go:1.1,2.1 2 0
`))
	if err != nil {
		t.Fatal(err)
	}
	inv := []Package{
		{ImportPath: "example.com/m/a", GoFiles: []string{"a.go", "b.go"}},
		{ImportPath: "example.com/m/c", CgoFiles: []string{"c.go"}},
	}
	got, err := p.ByPackage(inv)
	if err != nil {
		t.Fatal(err)
	}
	if a := got["example.com/m/a"]; a != (Statements{Total: 4, Covered: 3}) || a.Rounded() != "75.0" {
		t.Errorf("a = %+v (%s)", a, a.Rounded())
	}
	if c := got["example.com/m/c"]; c != (Statements{Total: 2}) || c.Rounded() != "0.0" {
		t.Errorf("c = %+v", c)
	}
	if (Statements{}).Percent() != 0 {
		t.Error("zero statements must give 0")
	}
}

func TestByPackage_UnknownFileFails(t *testing.T) {
	t.Parallel()
	p, err := ParseProfile(strings.NewReader("mode: atomic\nexample.com/m/a/gone.go:1.1,2.1 1 1\n"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.ByPackage([]Package{{ImportPath: "example.com/m/a", GoFiles: []string{"a.go"}}}); err == nil {
		t.Fatal("a file outside the inventory must fail")
	}
}
