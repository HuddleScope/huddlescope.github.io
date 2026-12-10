package hranatest

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"net/http"
	"strings"
	"testing"

	_ "github.com/tursodatabase/libsql-client-go/libsql"
)

func openClient(t *testing.T, f *Server) *sql.DB {
	t.Helper()
	db, err := sql.Open("libsql", f.URL())
	if err != nil {
		t.Fatalf("open libsql: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

// TestServerRoundTripsValuesThroughTheDriver: every Hrana value type
// survives a write and a read through the pinned libSQL HTTP driver.
func TestServerRoundTripsValuesThroughTheDriver(t *testing.T) {
	f := New(t)
	db := openClient(t, f)
	ctx := context.Background()

	// A multi-statement Exec is sent as a transactional batch.
	if _, err := db.ExecContext(ctx, `
		CREATE TABLE v (i INTEGER, r REAL, s TEXT, b BLOB, n TEXT, flag INTEGER);
		CREATE INDEX v_i ON v(i);`); err != nil {
		t.Fatalf("create: %v", err)
	}
	res, err := db.ExecContext(ctx, `INSERT INTO v VALUES (?, ?, ?, ?, ?, ?)`, int64(42), 1.5, "text", []byte{0, 1, 2}, nil, true)
	if err != nil {
		t.Fatalf("insert: %v", err)
	}
	if n, _ := res.RowsAffected(); n != 1 {
		t.Errorf("rows affected = %d; want 1", n)
	}
	if id, _ := res.LastInsertId(); id != 1 {
		t.Errorf("last insert id = %d; want 1", id)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO v (i, s) VALUES (:i, :s)`, sql.Named("i", int64(7)), sql.Named("s", "named")); err != nil {
		t.Fatalf("named insert: %v", err)
	}

	var (
		i    int64
		r    float64
		s    string
		b    []byte
		n    sql.NullString
		flag bool
	)
	if err := db.QueryRowContext(ctx, `SELECT i, r, s, b, n, flag FROM v WHERE i = ?`, 42).Scan(&i, &r, &s, &b, &n, &flag); err != nil {
		t.Fatalf("select: %v", err)
	}
	if i != 42 || r != 1.5 || s != "text" || !bytes.Equal(b, []byte{0, 1, 2}) || n.Valid || !flag {
		t.Errorf("row = %d %v %q %v %v %v", i, r, s, b, n, flag)
	}
	var named string
	if err := db.QueryRowContext(ctx, `SELECT s FROM v WHERE i = 7`).Scan(&named); err != nil || named != "named" {
		t.Errorf("named row = %q, %v", named, err)
	}
	var upd string
	if err := db.QueryRowContext(ctx, `UPDATE v SET s = 'r' WHERE i = 7 RETURNING s`).Scan(&upd); err != nil || upd != "r" {
		t.Errorf("returning = %q, %v", upd, err)
	}
}

// TestServerRecordsTransactions: BEGIN … COMMIT/ROLLBACK on a stream is a
// real transaction and its statements are recorded.
func TestServerRecordsTransactions(t *testing.T) {
	f := New(t)
	db := openClient(t, f)
	ctx := context.Background()
	if _, err := db.ExecContext(ctx, `CREATE TABLE t (x INTEGER)`); err != nil {
		t.Fatalf("create: %v", err)
	}
	f.ResetTranscript()

	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO t VALUES (1)`); err != nil {
		t.Fatalf("insert: %v", err)
	}
	if err := tx.Rollback(); err != nil {
		t.Fatalf("rollback: %v", err)
	}
	tx, err = db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO t VALUES (2)`); err != nil {
		t.Fatalf("insert: %v", err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("commit: %v", err)
	}

	var got []int64
	rows, err := f.DB().QueryContext(ctx, `SELECT x FROM t`)
	if err != nil {
		t.Fatalf("direct select: %v", err)
	}
	for rows.Next() {
		var x int64
		_ = rows.Scan(&x)
		got = append(got, x)
	}
	_ = rows.Close()
	if len(got) != 1 || got[0] != 2 {
		t.Errorf("rows = %v; want only the committed 2", got)
	}

	txs := f.Transactions()
	if len(txs) != 2 || txs[0].End != "ROLLBACK" || txs[1].End != "COMMIT" {
		t.Fatalf("transactions = %+v; want a rollback then a commit", txs)
	}
	if txs[1].Begin != "BEGIN" || len(txs[1].Stmts) != 1 || !strings.HasPrefix(txs[1].Stmts[0], "INSERT") {
		t.Errorf("commit transcript = %+v", txs[1])
	}
}

// TestServerHooks: the before hook injects statement errors and the after
// hook observes successful statements with their transaction state.
func TestServerHooks(t *testing.T) {
	f := New(t)
	db := openClient(t, f)
	ctx := context.Background()

	var seen []string
	f.SetAfterStmt(func(_ string, inTx bool, stmt string) {
		if inTx {
			seen = append(seen, FirstWord(stmt))
		}
	})
	f.SetBeforeStmt(func(_ string, _ bool, stmt string) error {
		if strings.Contains(stmt, "boom") {
			return errors.New("injected")
		}
		return nil
	})

	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	var one int
	if err := tx.QueryRowContext(ctx, `SELECT 1`).Scan(&one); err != nil {
		t.Fatalf("select: %v", err)
	}
	if err := tx.QueryRowContext(ctx, `SELECT 'boom'`).Scan(new(string)); err == nil || !strings.Contains(err.Error(), "injected") {
		t.Errorf("err = %v; want the injected failure", err)
	}
	_ = tx.Rollback()
	// inTx is the stream's state after the statement: BEGIN opens it, the
	// injected failure never reaches the after hook.
	if strings.Join(seen, ",") != "BEGIN,SELECT" {
		t.Errorf("after hook saw %v; want BEGIN then one SELECT inside the transaction", seen)
	}

	f.SetBeforeStmt(nil)
	f.SetAfterStmt(nil)
	if err := db.QueryRowContext(ctx, `SELECT 'boom'`).Scan(new(string)); err != nil {
		t.Errorf("removed hook still fails: %v", err)
	}
	if _, err := db.ExecContext(ctx, `SELECT * FROM missing_table`); err == nil {
		t.Error("a SQL error must reach the client")
	}
}

// TestServerRejectsInvalidRequests: unknown routes, malformed bodies and
// unknown batons are refused.
func TestServerRejectsInvalidRequests(t *testing.T) {
	f := New(t)
	resp, err := http.Get(f.URL() + "/v2/pipeline")
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Errorf("GET status = %d; want 404", resp.StatusCode)
	}
	for body, want := range map[string]int{
		`not json`:                                              http.StatusBadRequest,
		`{"baton":"nope","requests":[]}`:                        http.StatusBadRequest,
		`{"requests":[{"type":"store_sql"}]}`:                   http.StatusOK,
		`{"requests":[{"type":"execute","stmt":{"sql_id":1}}]}`: http.StatusOK,
		`{"requests":[{"type":"close"}]}`:                       http.StatusOK,
	} {
		resp, err := http.Post(f.URL()+"/v2/pipeline", "application/json", strings.NewReader(body))
		if err != nil {
			t.Fatalf("post %s: %v", body, err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != want {
			t.Errorf("POST %s status = %d; want %d", body, resp.StatusCode, want)
		}
	}
}

// TestFromHranaRejectsUnknownTypes covers the value decoder's guard.
func TestFromHranaRejectsUnknownTypes(t *testing.T) {
	if _, err := fromHrana(hranaValue{Type: "weird"}); err == nil {
		t.Error("an unknown value type must be rejected")
	}
	if v, err := fromHrana(hranaValue{Type: "blob"}); err != nil || len(v.([]byte)) != 0 {
		t.Errorf("empty blob = %v, %v", v, err)
	}
	if got := toHrana(struct{}{}); got.Type != "text" {
		t.Errorf("fallback type = %q; want text", got.Type)
	}
	if got := toHrana(false); got.Value != "0" {
		t.Errorf("false = %v; want 0", got.Value)
	}
}
