package sqlite

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
)

// Issue #369: a failed db.Query returns a nil *sql.Rows. Closing it panicked
// (publish #153), masking the underlying Turso query error. The original
// error must reach the caller, wrapped, without a panic.
func TestQueryFailurePreservesUnderlyingError(t *testing.T) {
	// A database without the schema makes every query fail with
	// "no such table", standing in for any remote query failure.
	db, err := openDBForTest(t, filepath.Join(t.TempDir(), "empty.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })

	checks := map[string]func() error{
		"List": func() error {
			_, err := List(db)
			return err
		},
		"ListWithCtx": func() error {
			_, err := ListWithCtx(context.Background(), db)
			return err
		},
		"getAppliedMigrations": func() error {
			_, err := getAppliedMigrations(db)
			return err
		},
	}
	for name, run := range checks {
		t.Run(name, func(t *testing.T) {
			defer func() {
				if r := recover(); r != nil {
					t.Fatalf("panic on query failure: %v", r)
				}
			}()
			err := run()
			if err == nil {
				t.Fatal("expected the query error")
			}
			if !strings.Contains(err.Error(), "no such table") {
				t.Errorf("underlying query error lost: %v", err)
			}
		})
	}
}
