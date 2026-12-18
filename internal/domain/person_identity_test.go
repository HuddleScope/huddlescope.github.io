package domain

import "testing"

// Person-name normalization (issue #376): spelling variants of one identity.
func TestNormalizePersonName(t *testing.T) {
	tests := []struct {
		name, want string
	}{
		{"Patrick Mahomes", "patrickmahomes"},
		{"patrick mahomes", "patrickmahomes"},
		{"Hénin", "henin"},               // French accents
		{"HENIN", "henin"},               // case
		{"A.J. Smith", "ajsmith"},        // initials
		{"AJ Smith", "ajsmith"},          // ... same as their spelled-out form
		{"Ja'Marr Chase", "jamarrchase"}, // apostrophe
		{"Ja’Marr Chase", "jamarrchase"}, // typographic apostrophe
		{"Smith-Njigba", "smithnjigba"},  // hyphen
		{"P. Mahomes Jr.", "pmahomesjr"}, // the suffix is not folded away here
		{"  spaced   name  ", "spacedname"},
		{"...", ""}, // no letters or digits: an empty key
	}
	for _, tt := range tests {
		if got := normalizePersonName(tt.name); got != tt.want {
			t.Errorf("normalizePersonName(%q) = %q, want %q", tt.name, got, tt.want)
		}
	}
}

func TestStripPersonSuffix(t *testing.T) {
	// The returned base is folded like every matching key (lowercase).
	tests := []struct {
		name   string
		want   string
		wantOK bool
	}{
		{"Patrick Mahomes Jr.", "patrick mahomes", true},
		{"Patrick Mahomes Jr", "patrick mahomes", true},
		{"Walter Jones III", "walter jones", true},
		{"Martin Scorsese Sr.", "martin scorsese", true},
		{"Patrick Mahomes", "", false},
		{"Jr.", "", false}, // a suffix alone is not a name
	}
	for _, tt := range tests {
		got, ok := stripPersonSuffix(tt.name)
		if got != tt.want || ok != tt.wantOK {
			t.Errorf("stripPersonSuffix(%q) = %q, %v; want %q, %v", tt.name, got, ok, tt.want, tt.wantOK)
		}
	}
}

func TestFoldPersonText(t *testing.T) {
	f := foldPersonText("Coach Hénin: A.J.'s day")
	if f.folded != "coachheninajsday" {
		t.Fatalf("folded = %q", f.folded)
	}
	// Word starts: "coach"(0), "henin", "aj", "sday"... recorded per rune.
	if !f.newWord[0] {
		t.Error("the first rune must start a word")
	}
	// "A.J.'s" folds to "ajs": the apostrophe-s is dropped, "s" continues
	// the same word as "aj" (no separator between them).
	// Every offset points at a rune of the original text.
	for k, off := range f.offs {
		if off < 0 || off >= len("Coach Hénin: A.J.'s day") {
			t.Fatalf("offset %d out of range", off)
		}
		_ = k
	}
}

func TestFoldedPersonTextMatchAt(t *testing.T) {
	f := foldPersonText("Patrick Mahomes rules the AFC")
	find := func(key string) (int, int) {
		for i := 0; i+len(key) <= len(f.folded); i++ {
			if f.folded[i:i+len(key)] == key {
				return i, i + len(key)
			}
		}
		return -1, -1
	}
	// A whole word matches.
	start, end := find("mahomes")
	if !f.matchAt(start, end) {
		t.Errorf("mahomes [%d,%d) must match", start, end)
	}
	// A spanning mention (first name + last name) matches.
	start, end = find("patrickmahomes")
	if !f.matchAt(start, end) {
		t.Errorf("patrickmahomes [%d,%d) must match", start, end)
	}
	// A mid-word start does not ("ahomes").
	start, end = find("ahomes")
	if f.matchAt(start, end) {
		t.Errorf("ahomes [%d,%d) must not match", start, end)
	}
	// A mid-word end does not ("mahomesr" from "Mahomes rules").
	start, end = find("mahomesr")
	if f.matchAt(start, end) {
		t.Errorf("mahomesr [%d,%d) must not match", start, end)
	}
}
