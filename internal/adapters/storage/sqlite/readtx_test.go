package sqlite

import (
	"context"
	"testing"
)

// Issue #480: each backend starts its consistent read transaction with the
// options its driver supports; an unknown mode fails closed.
func TestReadTxModeOptions(t *testing.T) {
	opts, err := ReadTxReadOnly.txOptions()
	if err != nil || opts == nil || !opts.ReadOnly {
		t.Errorf("read-only mode = %+v, %v; want ReadOnly options", opts, err)
	}
	opts, err = ReadTxDefault.txOptions()
	if err != nil || opts != nil {
		t.Errorf("default mode = %+v, %v; want nil (driver defaults: plain BEGIN)", opts, err)
	}
	if _, err := ReadTxMode(99).txOptions(); err == nil {
		t.Error("an unknown mode must fail closed")
	}
}

// TestBeginReadTxModes: both modes open a usable transaction on SQLite, and
// an unknown mode never reaches the driver.
func TestBeginReadTxModes(t *testing.T) {
	repo := newMembershipRepo(t)
	for _, mode := range []ReadTxMode{ReadTxReadOnly, ReadTxDefault} {
		tx, err := BeginReadTx(context.Background(), repo.db, mode)
		if err != nil {
			t.Fatalf("%s: begin: %v", mode, err)
		}
		var n int
		if err := tx.QueryRow(`SELECT COUNT(*) FROM stories`).Scan(&n); err != nil {
			t.Errorf("%s: select: %v", mode, err)
		}
		if err := tx.Commit(); err != nil {
			t.Errorf("%s: commit: %v", mode, err)
		}
	}
	if tx, err := BeginReadTx(context.Background(), repo.db, ReadTxMode(99)); err == nil {
		_ = tx.Rollback()
		t.Error("an unknown mode must not start a transaction")
	}
}
