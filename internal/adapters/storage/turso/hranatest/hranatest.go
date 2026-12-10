// Package hranatest serves the libSQL Hrana v2 HTTP protocol over a local
// SQLite file for tests (issue #480).
package hranatest

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	_ "modernc.org/sqlite"
)

// Server is an in-process Hrana v2 ("/v2/pipeline") server backed by a real
// SQLite file, so tests exercise the pinned libSQL HTTP driver end to end —
// including the transaction options it rejects before issuing any SQL —
// without network access or credentials.
//
// Each stream (baton) owns one dedicated SQLite connection, so BEGIN/COMMIT on
// a stream are real transactions, and the file runs in WAL mode so a reader's
// snapshot is isolated from writers on other connections, exactly as a Turso
// stream behaves.

type hranaValue struct {
	Type   string  `json:"type"`
	Value  any     `json:"value,omitempty"`
	Base64 *string `json:"base64,omitempty"`
}

type hranaNamedArg struct {
	Name  string     `json:"name"`
	Value hranaValue `json:"value"`
}

type hranaStmt struct {
	SQL       *string         `json:"sql,omitempty"`
	Args      []hranaValue    `json:"args,omitempty"`
	NamedArgs []hranaNamedArg `json:"named_args,omitempty"`
	WantRows  bool            `json:"want_rows"`
}

type hranaCond struct {
	Type  string      `json:"type"`
	Step  *int32      `json:"step,omitempty"`
	Cond  *hranaCond  `json:"cond,omitempty"`
	Conds []hranaCond `json:"conds,omitempty"`
}

type hranaBatchStep struct {
	Stmt      hranaStmt  `json:"stmt"`
	Condition *hranaCond `json:"condition,omitempty"`
}

type hranaRequest struct {
	Type  string `json:"type"`
	Stmt  *hranaStmt
	Batch *struct {
		Steps []hranaBatchStep `json:"steps"`
	} `json:"batch,omitempty"`
}

type hranaPipelineRequest struct {
	Baton    string         `json:"baton,omitempty"`
	Requests []hranaRequest `json:"requests"`
}

type hranaCol struct {
	Name     string  `json:"name"`
	DeclType *string `json:"decltype"`
}

type hranaStmtResult struct {
	Cols             []hranaCol     `json:"cols"`
	Rows             [][]hranaValue `json:"rows"`
	AffectedRowCount int64          `json:"affected_row_count"`
	LastInsertRowID  *string        `json:"last_insert_rowid"`
}

type hranaError struct {
	Message string `json:"message"`
}

// hranaStream is one server-side stream: a dedicated connection and the
// transaction state observed on it.
type hranaStream struct {
	id   string
	conn *sql.Conn
	inTx bool
	tx   *Tx // the transaction in progress, if any
}

// Tx is the transcript of one BEGIN … COMMIT/ROLLBACK on a stream.
type Tx struct {
	Stream  string
	Begin   string
	Stmts   []string
	End     string // "COMMIT" or "ROLLBACK"; empty while open
	Started time.Time
}

// Server serves the Hrana v2 pipeline protocol over a SQLite file.
type Server struct {
	t    testing.TB
	db   *sql.DB
	srv  *httptest.Server
	path string

	mu      sync.Mutex
	streams map[string]*hranaStream
	nextID  int
	txs     []*Tx

	// beforeStmt runs before a statement executes on a stream; a non-nil
	// error is returned to the client as that statement's error.
	beforeStmt func(stream string, inTx bool, sql string) error
	// afterStmt runs after a statement succeeded on a stream.
	afterStmt func(stream string, inTx bool, sql string)
}

// New starts the server on a fresh WAL-mode SQLite file.
func New(t testing.TB) *Server {
	t.Helper()
	path := filepath.Join(t.TempDir(), "hrana.db")
	db, err := sql.Open("sqlite", "file:"+path+"?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_pragma=foreign_keys(1)")
	if err != nil {
		t.Fatalf("open fixture db: %v", err)
	}
	f := &Server{t: t, db: db, path: path, streams: map[string]*hranaStream{}}
	f.srv = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(func() {
		f.srv.Close()
		f.mu.Lock()
		for _, s := range f.streams {
			_ = s.conn.Close()
		}
		f.streams = map[string]*hranaStream{}
		f.mu.Unlock()
		_ = db.Close()
	})
	return f
}

// URL is the database URL a Turso client connects to.
func (f *Server) URL() string { return f.srv.URL }

// DB is a direct handle on the backing database, for seeding and for
// writers that bypass the HTTP protocol (a concurrent producer).
func (f *Server) DB() *sql.DB { return f.db }

// SetBeforeStmt installs a hook run before each statement on a stream; a
// non-nil error is returned to the client as that statement's error. nil
// removes the hook.
func (f *Server) SetBeforeStmt(fn func(stream string, inTx bool, stmt string) error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.beforeStmt = fn
}

// SetAfterStmt installs a hook run after each successful statement on a
// stream; inTx is the stream's transaction state after the statement. nil
// removes the hook.
func (f *Server) SetAfterStmt(fn func(stream string, inTx bool, stmt string)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.afterStmt = fn
}

// ResetTranscript forgets the transactions observed so far.
func (f *Server) ResetTranscript() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.txs = nil
}

// Transactions returns a copy of the transactions observed since the last
// reset.
func (f *Server) Transactions() []Tx {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]Tx, 0, len(f.txs))
	for _, tx := range f.txs {
		c := *tx
		c.Stmts = append([]string(nil), tx.Stmts...)
		out = append(out, c)
	}
	return out
}

func (f *Server) serve(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost || r.URL.Path != "/v2/pipeline" {
		http.Error(w, `{"error":"not found"}`, http.StatusNotFound)
		return
	}
	var req hranaPipelineRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, `{"error":"bad request"}`, http.StatusBadRequest)
		return
	}
	stream, err := f.stream(r.Context(), req.Baton)
	if err != nil {
		w.WriteHeader(http.StatusBadRequest)
		_ = json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
		return
	}

	results := make([]map[string]any, 0, len(req.Requests))
	closed := false
	for _, sr := range req.Requests {
		switch sr.Type {
		case "execute":
			res, err := f.execute(r.Context(), stream, *sr.Stmt)
			results = append(results, f.result("execute", res, err))
		case "batch":
			res := f.batch(r.Context(), stream, sr.Batch.Steps)
			results = append(results, map[string]any{"type": "ok", "response": map[string]any{"type": "batch", "result": res}})
		case "close":
			f.closeStream(stream)
			closed = true
			results = append(results, map[string]any{"type": "ok", "response": map[string]any{"type": "close"}})
		default:
			results = append(results, map[string]any{"type": "error", "error": hranaError{Message: "unsupported request " + sr.Type}})
		}
	}
	baton := stream.id
	if closed {
		baton = ""
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"baton": baton, "results": results})
}

func (f *Server) result(kind string, res *hranaStmtResult, err error) map[string]any {
	if err != nil {
		return map[string]any{"type": "error", "error": hranaError{Message: err.Error()}}
	}
	return map[string]any{"type": "ok", "response": map[string]any{"type": kind, "result": res}}
}

// stream resolves a baton to its stream, opening a new one for "".
func (f *Server) stream(ctx context.Context, baton string) (*hranaStream, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if baton != "" {
		s, ok := f.streams[baton]
		if !ok {
			return nil, fmt.Errorf("unknown baton %q", baton)
		}
		return s, nil
	}
	conn, err := f.db.Conn(ctx)
	if err != nil {
		return nil, err
	}
	f.nextID++
	s := &hranaStream{id: "stream-" + strconv.Itoa(f.nextID), conn: conn}
	f.streams[s.id] = s
	return s, nil
}

func (f *Server) closeStream(s *hranaStream) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if s.inTx {
		_, _ = s.conn.ExecContext(context.Background(), "ROLLBACK")
	}
	_ = s.conn.Close()
	delete(f.streams, s.id)
}

// track updates the stream's transaction transcript for one statement.
func (f *Server) track(s *hranaStream, stmt string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	word := strings.ToUpper(FirstWord(stmt))
	switch word {
	case "BEGIN":
		s.inTx = true
		s.tx = &Tx{Stream: s.id, Begin: stmt, Started: time.Now()}
		f.txs = append(f.txs, s.tx)
	case "COMMIT", "END", "ROLLBACK":
		if s.tx != nil {
			s.tx.End = word
		}
		s.inTx = false
		s.tx = nil
	default:
		if s.tx != nil {
			s.tx.Stmts = append(s.tx.Stmts, stmt)
		}
	}
}

// FirstWord returns the leading keyword of a statement.
func FirstWord(stmt string) string {
	fields := strings.Fields(strings.TrimSpace(stmt))
	if len(fields) == 0 {
		return ""
	}
	return strings.TrimRight(fields[0], ";")
}

// isQuery reports whether a statement returns rows.
func isQuery(stmt string) bool {
	switch strings.ToUpper(FirstWord(stmt)) {
	case "SELECT", "WITH", "PRAGMA", "VALUES", "EXPLAIN":
		return true
	}
	return strings.Contains(strings.ToUpper(stmt), "RETURNING")
}

func (f *Server) execute(ctx context.Context, s *hranaStream, st hranaStmt) (*hranaStmtResult, error) {
	if st.SQL == nil {
		return nil, errors.New("stored SQL is not supported by the fixture")
	}
	stmt := *st.SQL
	args, err := hranaArgs(st)
	if err != nil {
		return nil, err
	}
	f.mu.Lock()
	inTx := s.inTx
	before := f.beforeStmt
	f.mu.Unlock()
	if before != nil {
		if err := before(s.id, inTx, stmt); err != nil {
			f.track(s, stmt)
			return nil, err
		}
	}
	res := &hranaStmtResult{Cols: []hranaCol{}, Rows: [][]hranaValue{}}
	if isQuery(stmt) {
		rows, err := s.conn.QueryContext(ctx, stmt, args...)
		if err != nil {
			return nil, err
		}
		if err := readRows(rows, res); err != nil {
			return nil, err
		}
	} else {
		r, err := s.conn.ExecContext(ctx, stmt, args...)
		if err != nil {
			return nil, err
		}
		if n, err := r.RowsAffected(); err == nil {
			res.AffectedRowCount = n
		}
		if id, err := r.LastInsertId(); err == nil {
			v := strconv.FormatInt(id, 10)
			res.LastInsertRowID = &v
		}
	}
	f.track(s, stmt)
	f.mu.Lock()
	after := f.afterStmt
	inTx = s.inTx
	f.mu.Unlock()
	if after != nil {
		after(s.id, inTx, stmt)
	}
	return res, nil
}

func (f *Server) batch(ctx context.Context, s *hranaStream, steps []hranaBatchStep) map[string]any {
	results := make([]*hranaStmtResult, len(steps))
	errs := make([]*hranaError, len(steps))
	ok := make([]bool, len(steps))
	ran := make([]bool, len(steps))
	var eval func(c *hranaCond) bool
	eval = func(c *hranaCond) bool {
		switch c.Type {
		case "ok":
			return ran[*c.Step] && ok[*c.Step]
		case "error":
			return ran[*c.Step] && !ok[*c.Step]
		case "not":
			return !eval(c.Cond)
		case "and":
			for i := range c.Conds {
				if !eval(&c.Conds[i]) {
					return false
				}
			}
			return true
		case "or":
			for i := range c.Conds {
				if eval(&c.Conds[i]) {
					return true
				}
			}
			return false
		case "is_autocommit":
			return !s.inTx
		}
		return false
	}
	for i, step := range steps {
		if step.Condition != nil && !eval(step.Condition) {
			continue
		}
		ran[i] = true
		res, err := f.execute(ctx, s, step.Stmt)
		if err != nil {
			errs[i] = &hranaError{Message: err.Error()}
			continue
		}
		ok[i] = true
		results[i] = res
	}
	return map[string]any{"step_results": results, "step_errors": errs}
}

func hranaArgs(st hranaStmt) ([]any, error) {
	args := make([]any, 0, len(st.Args)+len(st.NamedArgs))
	for _, a := range st.Args {
		v, err := fromHrana(a)
		if err != nil {
			return nil, err
		}
		args = append(args, v)
	}
	for _, a := range st.NamedArgs {
		v, err := fromHrana(a.Value)
		if err != nil {
			return nil, err
		}
		args = append(args, sql.Named(strings.TrimLeft(a.Name, ":@$"), v))
	}
	return args, nil
}

func fromHrana(v hranaValue) (any, error) {
	switch v.Type {
	case "null":
		return nil, nil
	case "integer":
		s, _ := v.Value.(string)
		return strconv.ParseInt(s, 10, 64)
	case "float":
		f, _ := v.Value.(float64)
		return f, nil
	case "text":
		s, _ := v.Value.(string)
		return s, nil
	case "blob":
		if v.Base64 == nil {
			return []byte{}, nil
		}
		return base64.StdEncoding.WithPadding(base64.NoPadding).DecodeString(*v.Base64)
	}
	return nil, fmt.Errorf("unsupported hrana value type %q", v.Type)
}

func toHrana(v any) hranaValue {
	switch x := v.(type) {
	case nil:
		return hranaValue{Type: "null"}
	case int64:
		return hranaValue{Type: "integer", Value: strconv.FormatInt(x, 10)}
	case float64:
		return hranaValue{Type: "float", Value: x}
	case bool:
		if x {
			return hranaValue{Type: "integer", Value: "1"}
		}
		return hranaValue{Type: "integer", Value: "0"}
	case []byte:
		b := base64.StdEncoding.WithPadding(base64.NoPadding).EncodeToString(x)
		return hranaValue{Type: "blob", Base64: &b}
	case string:
		return hranaValue{Type: "text", Value: x}
	case time.Time:
		return hranaValue{Type: "text", Value: x.Format(time.RFC3339Nano)}
	default:
		return hranaValue{Type: "text", Value: fmt.Sprint(x)}
	}
}

func readRows(rows *sql.Rows, res *hranaStmtResult) error {
	defer func() { _ = rows.Close() }()
	types, err := rows.ColumnTypes()
	if err != nil {
		return err
	}
	for _, ct := range types {
		col := hranaCol{Name: ct.Name()}
		if d := ct.DatabaseTypeName(); d != "" {
			col.DeclType = &d
		}
		res.Cols = append(res.Cols, col)
	}
	for rows.Next() {
		vals := make([]any, len(types))
		ptrs := make([]any, len(types))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			return err
		}
		row := make([]hranaValue, len(vals))
		for i, v := range vals {
			row[i] = toHrana(v)
		}
		res.Rows = append(res.Rows, row)
	}
	return rows.Err()
}
