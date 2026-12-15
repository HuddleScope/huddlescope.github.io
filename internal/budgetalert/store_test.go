package budgetalert

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestStoreLoadMissingFile(t *testing.T) {
	s := NewStore(filepath.Join(t.TempDir(), "missing", "budget-alerts.json"))
	st, err := s.Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if st != (State{}) {
		t.Errorf("missing file must yield zero state, got %+v", st)
	}
}

func TestStoreSaveLoadRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nested", "budget-alerts.json")
	s := NewStore(path)
	want := State{
		WindowStart:     "2026-12-01T00:00:00Z",
		LastLevel:       3,
		ExhaustionFired: true,
		PrevTotalReads:  12_345_678,
		PrevTotalAt:     "2026-12-20T12:00:00Z",
	}
	if err := s.Save(want); err != nil {
		t.Fatalf("Save: %v", err)
	}
	got, err := s.Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if got != want {
		t.Errorf("round-trip mismatch: got %+v want %+v", got, want)
	}
	// The state file is operator-private and its directory is group-restricted
	// (gosec G301).
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Errorf("state file mode = %v, want 0600", info.Mode().Perm())
	}
	dirInfo, err := os.Stat(filepath.Dir(path))
	if err != nil {
		t.Fatal(err)
	}
	if dirInfo.Mode().Perm() != 0o750 {
		t.Errorf("state dir mode = %v, want 0750", dirInfo.Mode().Perm())
	}
}

func TestStoreEmptyFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "budget-alerts.json")
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	s := NewStore(path)
	st, err := s.Load()
	if err != nil {
		t.Fatalf("empty state file must load as zero state: %v", err)
	}
	if st != (State{}) {
		t.Errorf("got %+v", st)
	}
}

func TestStoreMalformedFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "budget-alerts.json")
	if err := os.WriteFile(path, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	s := NewStore(path)
	if _, err := s.Load(); err == nil {
		t.Error("malformed state file must be an error")
	}
}

func TestStoreDisabled(t *testing.T) {
	s := NewStore("")
	if s.Path() != "" {
		t.Errorf("Path = %q", s.Path())
	}
	st, err := s.Load()
	if err != nil || st != (State{}) {
		t.Errorf("disabled store Load = %+v, %v", st, err)
	}
	if err := s.Save(State{LastLevel: 1}); err != nil {
		t.Errorf("disabled store Save: %v", err)
	}
}

func TestStoreStateCarriesNoSecrets(t *testing.T) {
	// The persisted state is a fixed set of deduplication counters and the
	// burn reference: no credential-bearing field exists by construction
	// (issue #533 AC-4).
	path := filepath.Join(t.TempDir(), "budget-alerts.json")
	s := NewStore(path)
	if err := s.Save(State{WindowStart: "2026-12-01T00:00:00Z", LastLevel: 2, PrevTotalReads: 5}); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{"token", "secret", "password", "auth"} {
		if strings.Contains(strings.ToLower(string(data)), secret) {
			t.Errorf("state file must not carry %q: %s", secret, data)
		}
	}
}
