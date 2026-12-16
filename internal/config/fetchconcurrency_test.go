// Package config: the ingest fan-out bound (issue #581).
package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestFetchConcurrencyDefault: with nothing configured an ingest cycle fetches
// a small number of feeds at a time. The bound must be documented, greater
// than one (otherwise the change would be a no-op) and within the cap.
func TestFetchConcurrencyDefault(t *testing.T) {
	t.Setenv("HSC_FETCH_CONCURRENCY", "")

	cfg, err := Load("")
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if cfg.FetchConcurrency != defaultFetchConcurrency {
		t.Fatalf("FetchConcurrency = %d; want %d", cfg.FetchConcurrency, defaultFetchConcurrency)
	}
	if cfg.FetchLimit() != defaultFetchConcurrency {
		t.Fatalf("FetchLimit() = %d; want %d", cfg.FetchLimit(), defaultFetchConcurrency)
	}
	if defaultFetchConcurrency < 2 || defaultFetchConcurrency > MaxFetchConcurrency {
		t.Fatalf("defaultFetchConcurrency = %d; want 2..%d", defaultFetchConcurrency, MaxFetchConcurrency)
	}
}

// TestFetchConcurrencyFromEnv: HSC_FETCH_CONCURRENCY sets the bound.
func TestFetchConcurrencyFromEnv(t *testing.T) {
	t.Setenv("HSC_FETCH_CONCURRENCY", "9")

	cfg, err := Load("")
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if cfg.FetchConcurrency != 9 || cfg.FetchLimit() != 9 {
		t.Fatalf("FetchConcurrency = %d (limit %d); want 9", cfg.FetchConcurrency, cfg.FetchLimit())
	}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("Validate() error = %v", err)
	}
}

// TestFetchConcurrencyFromEnvFile: the same variable is honoured in the env
// file, and a nonsensical value there is reported rather than ignored.
func TestFetchConcurrencyFromEnvFile(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HSC_FETCH_CONCURRENCY", "")

	ok := filepath.Join(dir, ".env")
	if err := os.WriteFile(ok, []byte("HSC_FETCH_CONCURRENCY=6\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(ok)
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if cfg.FetchConcurrency != 6 {
		t.Fatalf("FetchConcurrency = %d; want 6", cfg.FetchConcurrency)
	}

	bad := filepath.Join(dir, "bad.env")
	if err := os.WriteFile(bad, []byte("HSC_FETCH_CONCURRENCY=many\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err = Load(bad)
	if err == nil {
		t.Fatal("Load() error = nil; want an error for an invalid concurrency")
	}
	if !strings.Contains(err.Error(), "invalid concurrency") {
		t.Fatalf("Load() error = %v; want 'invalid concurrency'", err)
	}
}

// TestFetchConcurrencyValidate: the bound is validated, and "unset" (zero, as
// produced by a hand-built Config) is not an error because FetchLimit
// resolves it to the default.
func TestFetchConcurrencyValidate(t *testing.T) {
	base := baseValidConfig()

	unset := base
	if err := unset.Validate(); err != nil {
		t.Fatalf("an unset bound must not fail validation: %v", err)
	}
	if unset.FetchLimit() != defaultFetchConcurrency {
		t.Fatalf("FetchLimit() = %d; want the default %d", unset.FetchLimit(), defaultFetchConcurrency)
	}

	for _, tc := range []struct {
		name  string
		value int
		want  string
	}{
		{"negative", -1, "FetchConcurrency"},
		{"above the cap", MaxFetchConcurrency + 1, "HSC_FETCH_CONCURRENCY"},
	} {
		cfg := base
		cfg.FetchConcurrency = tc.value
		err := cfg.Validate()
		if err == nil {
			t.Fatalf("%s: Validate() error = nil; want an error", tc.name)
		}
		if !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("%s: Validate() error = %v; want it to mention %q", tc.name, err, tc.want)
		}
	}

	atCap := base
	atCap.FetchConcurrency = MaxFetchConcurrency
	if err := atCap.Validate(); err != nil {
		t.Fatalf("the cap itself must be valid: %v", err)
	}
}

// TestFetchLimitClamps: FetchLimit is what the ingest path actually uses, so
// it must never hand out an unbounded or an empty pool even if the operator
// bypassed Validate.
func TestFetchLimitClamps(t *testing.T) {
	for _, tc := range []struct{ in, want int }{
		{0, defaultFetchConcurrency},
		{-7, defaultFetchConcurrency},
		{1, 1},
		{MaxFetchConcurrency, MaxFetchConcurrency},
		{MaxFetchConcurrency + 100, MaxFetchConcurrency},
	} {
		cfg := Config{FetchConcurrency: tc.in}
		if got := cfg.FetchLimit(); got != tc.want {
			t.Fatalf("FetchLimit() with %d = %d; want %d", tc.in, got, tc.want)
		}
	}
}

// TestFetchConcurrencyInConfigSnapshot: the bound appears in the redacted
// config dump, so an operator can see what the site actually ran with.
func TestFetchConcurrencyInConfigSnapshot(t *testing.T) {
	cfg := Config{FetchConcurrency: 5}
	out, err := json.Marshal(cfg)
	if err != nil {
		t.Fatalf("Marshal() error = %v", err)
	}
	if !strings.Contains(string(out), `"FetchConcurrency":5`) {
		t.Fatalf("the snapshot omits the bound: %s", out)
	}
}
