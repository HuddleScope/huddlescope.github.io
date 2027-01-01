package sqlite

import (
	"database/sql"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLocalDSN(t *testing.T) {
	assert.Equal(t,
		"data/huddlescope.db?_pragma=busy_timeout(10000)&_pragma=journal_mode(WAL)",
		localDSN("data/huddlescope.db"))
	assert.Equal(t,
		"file::memory:?cache=shared&_pragma=busy_timeout(10000)&_pragma=journal_mode(WAL)",
		localDSN("file::memory:?cache=shared"))
}

// TestLocalDSNOpens verifies the pragma DSN is accepted by the driver and
// the pragmas actually apply to pooled connections (issue #651).
func TestLocalDSNOpens(t *testing.T) {
	db, err := sql.Open("sqlite", localDSN("file::memory:?cache=shared"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	var timeout int
	require.NoError(t, db.QueryRow("PRAGMA busy_timeout").Scan(&timeout))
	assert.Equal(t, 10000, timeout)

	// An in-memory database cannot switch to WAL; the pragma stays a no-op
	// rather than an error. A file-backed database would report "wal".
	var mode string
	require.NoError(t, db.QueryRow("PRAGMA journal_mode").Scan(&mode))
	assert.Contains(t, []string{"memory", "wal", "wal2"}, mode)
}
