package sqlite

import (
	"context"
	"database/sql"
	"fmt"
)

// ReadTxMode selects how a backend starts the single consistent read
// transaction used by the publication read paths (the bounded working set
// of issue #451 and the committed-revision read of issue #453).
//
// Both modes open exactly one transaction and the callers run only SELECTs
// inside it, so every read observes one database state; they differ only in
// the options handed to the driver (issue #480).
type ReadTxMode int

const (
	// ReadTxReadOnly asks the driver for a read-only transaction. The
	// modernc SQLite driver honours it by starting a deferred BEGIN even
	// when the handle is configured for BEGIN IMMEDIATE, so a reader never
	// takes the write lock.
	ReadTxReadOnly ReadTxMode = iota
	// ReadTxDefault starts the transaction with the driver's default
	// options. The pinned libSQL HTTP (Hrana v2) driver rejects
	// TxOptions.ReadOnly before issuing any SQL ("read only transactions
	// are not supported") but sends a plain BEGIN on the stream for the
	// defaults, which is still one consistent snapshot. Read-only is then
	// guaranteed by the callers, which issue SELECTs only.
	ReadTxDefault
)

// String names the mode for errors and diagnostics.
func (m ReadTxMode) String() string {
	switch m {
	case ReadTxReadOnly:
		return "read-only"
	case ReadTxDefault:
		return "default"
	default:
		return fmt.Sprintf("ReadTxMode(%d)", int(m))
	}
}

// txOptions maps the mode to the options passed to BeginTx. An unknown
// mode fails closed instead of silently picking one.
func (m ReadTxMode) txOptions() (*sql.TxOptions, error) {
	switch m {
	case ReadTxReadOnly:
		return &sql.TxOptions{ReadOnly: true}, nil
	case ReadTxDefault:
		return nil, nil
	default:
		return nil, fmt.Errorf("unsupported read transaction mode %s", m)
	}
}

// BeginReadTx starts the single consistent read transaction for mode. The
// caller must run only SELECTs in it and roll it back on any error.
func BeginReadTx(ctx context.Context, db *sql.DB, mode ReadTxMode) (*sql.Tx, error) {
	opts, err := mode.txOptions()
	if err != nil {
		return nil, err
	}
	return db.BeginTx(ctx, opts)
}
