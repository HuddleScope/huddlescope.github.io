package sqlite

import "strings"

// localDSN appends the connection pragmas every local SQLite handle opens
// with (issue #651):
//
//   - busy_timeout(10000): a writer that meets a held lock waits up to 10s
//     for it instead of failing immediately with SQLITE_BUSY. The Turso
//     gateway has no equivalent knob, so remote contention is handled by the
//     sqlbusy retry instead.
//   - journal_mode(WAL): readers never block the ingest writer (and the
//     writer never blocks readers). On a :memory: database the pragma is a
//     no-op (memory journals cannot switch to WAL) and stays harmless.
//
// Pragmas are per-connection, so they ride in the DSN: modernc.org/sqlite
// applies every _pragma parameter to each pooled connection it opens.
func localDSN(dbPath string) string {
	sep := "?"
	if strings.Contains(dbPath, "?") {
		sep = "&"
	}
	return dbPath + sep + "_pragma=busy_timeout(10000)&_pragma=journal_mode(WAL)"
}
