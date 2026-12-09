package sqlite

// Upsert workload measurements (issue #429 / DB-PERF-05).
//
// A counting database/sql driver wraps modernc sqlite and records every
// statement the storage layer sends: its verb, whether it touches
// dedupe_key (the four expensive query families of the production
// dashboard), rows returned to the client, rows changed by writes, and its
// arguments so the query plan of each distinct statement can be checked.
// Provider-side "rows read" (Turso's billing metric) is not observable
// locally; the plan check (no full scan of a content table) is its proxy.
//
// Run with -v to print the per-workload table recorded in
// docs/db-perf-05-upserts.md.

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"fmt"
	"io"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
)

// ---------------------------------------------------------------------------
// Counting driver
// ---------------------------------------------------------------------------

type stmtRecord struct {
	query string
	args  []driver.Value
}

type stmtCounter struct {
	mu        sync.Mutex
	selects   int
	inserts   int
	updates   int
	deletes   int
	other     int
	dedupe    int // statements filtering by dedupe_key
	affected  int64
	returned  int
	begins    int
	byFamily  map[string]int
	seen      map[string]stmtRecord // distinct statement text -> first args
	recording bool
}

func newStmtCounter() *stmtCounter {
	return &stmtCounter{byFamily: map[string]int{}, seen: map[string]stmtRecord{}}
}

func (c *stmtCounter) reset() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.selects, c.inserts, c.updates, c.deletes, c.other, c.dedupe = 0, 0, 0, 0, 0, 0
	c.affected, c.returned, c.begins = 0, 0, 0
	c.byFamily, c.seen = map[string]int{}, map[string]stmtRecord{}
}

func (c *stmtCounter) setRecording(on bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.recording = on
}

func (c *stmtCounter) writes() int { return c.inserts + c.updates + c.deletes }
func (c *stmtCounter) total() int  { return c.selects + c.writes() + c.other }

var leadingVerb = regexp.MustCompile(`^\s*(\w+)`)

func (c *stmtCounter) record(query string, args []driver.Value) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.recording {
		return
	}
	verb := ""
	if m := leadingVerb.FindStringSubmatch(query); m != nil {
		verb = strings.ToUpper(m[1])
	}
	switch verb {
	case "SELECT", "WITH":
		c.selects++
	case "INSERT", "REPLACE":
		c.inserts++
	case "UPDATE":
		c.updates++
	case "DELETE":
		c.deletes++
	default:
		c.other++
	}
	if dedupePredicate.MatchString(query) {
		c.dedupe++
	}
	c.byFamily[statementFamily(query)]++
	if _, ok := c.seen[query]; !ok {
		c.seen[query] = stmtRecord{query: query, args: append([]driver.Value(nil), args...)}
	}
}

func (c *stmtCounter) addAffected(n int64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.recording {
		c.affected += n
	}
}

func (c *stmtCounter) addReturned() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.recording {
		c.returned++
	}
}

func (c *stmtCounter) addBegin() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.recording {
		c.begins++
	}
}

var spaces = regexp.MustCompile(`\s+`)

// dedupePredicate matches a statement that filters stories by dedupe_key
// (the expensive families: existence probe, data read, two updates).
var dedupePredicate = regexp.MustCompile(`(?is)\bWHERE\b.*\bdedupe_key\s*=`)

// statementFamily is a short, stable label for a statement: its verb, table
// and the WHERE clause's first column.
func statementFamily(q string) string {
	q = spaces.ReplaceAllString(strings.TrimSpace(q), " ")
	if len(q) > 90 {
		q = q[:90]
	}
	return q
}

type countingDriver struct {
	inner driver.Driver
	c     *stmtCounter
}

func (d countingDriver) Open(name string) (driver.Conn, error) {
	conn, err := d.inner.Open(name)
	if err != nil {
		return nil, err
	}
	return &countingConn{inner: conn, c: d.c}, nil
}

type countingConn struct {
	inner driver.Conn
	c     *stmtCounter
}

func (cc *countingConn) Prepare(query string) (driver.Stmt, error) {
	return cc.PrepareContext(context.Background(), query)
}

func (cc *countingConn) PrepareContext(ctx context.Context, query string) (driver.Stmt, error) {
	var st driver.Stmt
	var err error
	if p, ok := cc.inner.(driver.ConnPrepareContext); ok {
		st, err = p.PrepareContext(ctx, query)
	} else {
		st, err = cc.inner.Prepare(query)
	}
	if err != nil {
		return nil, err
	}
	return &countingStmt{inner: st, query: query, c: cc.c}, nil
}

func (cc *countingConn) Close() error { return cc.inner.Close() }

func (cc *countingConn) Begin() (driver.Tx, error) {
	return cc.BeginTx(context.Background(), driver.TxOptions{})
}

func (cc *countingConn) BeginTx(ctx context.Context, opts driver.TxOptions) (driver.Tx, error) {
	cc.c.addBegin()
	if b, ok := cc.inner.(driver.ConnBeginTx); ok {
		return b.BeginTx(ctx, opts)
	}
	return cc.inner.Begin() //nolint:staticcheck // fallback for drivers without BeginTx
}

type countingStmt struct {
	inner driver.Stmt
	query string
	c     *stmtCounter
}

func (s *countingStmt) Close() error  { return s.inner.Close() }
func (s *countingStmt) NumInput() int { return s.inner.NumInput() }

func namedToValues(args []driver.NamedValue) []driver.Value {
	out := make([]driver.Value, len(args))
	for i, a := range args {
		out[i] = a.Value
	}
	return out
}

func valuesToNamed(args []driver.Value) []driver.NamedValue {
	out := make([]driver.NamedValue, len(args))
	for i, a := range args {
		out[i] = driver.NamedValue{Ordinal: i + 1, Value: a}
	}
	return out
}

func (s *countingStmt) Exec(args []driver.Value) (driver.Result, error) {
	return s.ExecContext(context.Background(), valuesToNamed(args))
}

func (s *countingStmt) ExecContext(ctx context.Context, args []driver.NamedValue) (driver.Result, error) {
	s.c.record(s.query, namedToValues(args))
	var res driver.Result
	var err error
	if e, ok := s.inner.(driver.StmtExecContext); ok {
		res, err = e.ExecContext(ctx, args)
	} else {
		res, err = s.inner.Exec(namedToValues(args)) //nolint:staticcheck // fallback
	}
	if err == nil && res != nil {
		if n, rerr := res.RowsAffected(); rerr == nil {
			s.c.addAffected(n)
		}
	}
	return res, err
}

func (s *countingStmt) Query(args []driver.Value) (driver.Rows, error) {
	return s.QueryContext(context.Background(), valuesToNamed(args))
}

func (s *countingStmt) QueryContext(ctx context.Context, args []driver.NamedValue) (driver.Rows, error) {
	s.c.record(s.query, namedToValues(args))
	var rows driver.Rows
	var err error
	if q, ok := s.inner.(driver.StmtQueryContext); ok {
		rows, err = q.QueryContext(ctx, args)
	} else {
		rows, err = s.inner.Query(namedToValues(args)) //nolint:staticcheck // fallback
	}
	if err != nil {
		return nil, err
	}
	return &countingRows{inner: rows, c: s.c}, nil
}

type countingRows struct {
	inner driver.Rows
	c     *stmtCounter
}

func (r *countingRows) Columns() []string { return r.inner.Columns() }
func (r *countingRows) Close() error      { return r.inner.Close() }
func (r *countingRows) Next(dest []driver.Value) error {
	err := r.inner.Next(dest)
	if err == nil {
		r.c.addReturned()
	} else if err != io.EOF {
		return err
	}
	return err
}

var (
	countingOnce    sync.Once
	countingShared  = newStmtCounter()
	countingDrvName = "sqlite-upsert-counting"
)

// openCountingDB opens a migrated file database whose statements are
// recorded by the returned counter (recording starts off).
func openCountingDB(t *testing.T) (*sql.DB, *stmtCounter) {
	t.Helper()
	countingOnce.Do(func() {
		probe, err := sql.Open("sqlite", ":memory:")
		if err != nil {
			panic(err)
		}
		sql.Register(countingDrvName, countingDriver{inner: probe.Driver(), c: countingShared})
		_ = probe.Close()
	})
	db, err := sql.Open(countingDrvName, filepath.Join(t.TempDir(), "workload.db"))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = db.Close() })
	if _, err := db.Exec("PRAGMA foreign_keys = ON"); err != nil {
		t.Fatalf("pragma: %v", err)
	}
	if _, err := MigrateDB(db); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	countingShared.setRecording(false)
	countingShared.reset()
	return db, countingShared
}

// ---------------------------------------------------------------------------
// Realistic fixtures
// ---------------------------------------------------------------------------

var workloadBase = time.Date(2026, 12, 8, 6, 0, 0, 0, time.UTC)

var workloadSources = []struct {
	id      string
	leagues []string
}{
	{"espn-nfl", []string{"nfl"}},
	{"nfl-com", []string{"nfl"}},
	{"cfl-ca", []string{"cfl"}},
	{"ncaa-wire", []string{"ncaa-fbs"}},
	{"pfn", []string{"nfl", "cfl"}},
}

// workloadEntry builds the canonical story of feed entry i the way ingestion
// does (Canonicalize + membership hints + team extraction output).
func workloadEntry(i int, revision string) domain.Story {
	src := workloadSources[i%len(workloadSources)]
	url := fmt.Sprintf("https://news.example/%s/story-%05d?utm_source=rss", src.id, i)
	entry := domain.FeedEntry{
		Source:      src.id,
		Title:       fmt.Sprintf("Team %d signs veteran linebacker %d", i%32, i),
		Summary:     fmt.Sprintf("<p>Story %d body%s about the depth chart.</p>", i, revision),
		URL:         url,
		GUID:        fmt.Sprintf("%s-guid-%05d", src.id, i),
		PublishedAt: workloadBase.Add(-time.Duration(i) * time.Minute),
		Author:      "Beat Writer",
		Admission: &domain.AdmissionRecord{
			RulesetVersion: "2026.12", Policy: domain.AdmissionNFLDedicated,
			Decision: domain.RelevanceDecision("admit"), Reasons: []string{"dedicated_feed"},
		},
	}
	story := domain.Story{}.Canonicalize(entry)
	story.Competitions = domain.SourceHintMembership(src.leagues)
	story.Teams = []string{fmt.Sprintf("team-%02d", i%32)}
	story.People = []domain.EntityRef{{Slug: fmt.Sprintf("player-%d", i), Name: fmt.Sprintf("Player %d", i)}}
	story.Tags = []domain.EntityRef{{Slug: "signing", Name: "Signing"}}
	story.Images = []domain.ImageCandidate{{URL: fmt.Sprintf("https://img.news.example/%d.jpg", i), Width: 1200, Height: 675}}
	return story
}

// workloadGroup builds grouped story g from the articles of feed entries
// [g*3, g*3+3) the way RunGrouping does (NewStoryFromGroup), including the
// volatile timestamps grouping stamps on every run.
func workloadGroup(g int, stamp time.Time) domain.Story {
	var arts []domain.Article
	for i := g * 3; i < g*3+3; i++ {
		e := workloadEntry(i, "")
		arts = append(arts, domain.Article{
			ID: e.ID, SourceID: e.Source, Title: e.Title, DisplayTitle: e.DisplayTitle,
			Summary: e.Summary, URL: e.URL, Author: e.Author,
			PublishedAt:  e.PublishedAt.UTC().Format(time.RFC3339),
			FirstSeenAt:  "0001-01-01T00:00:00Z",
			Teams:        e.Teams,
			People:       e.People,
			Tags:         e.Tags,
			Competitions: *e.Competitions,
		})
	}
	group := domain.StoryGroup{ID: fmt.Sprintf("%016x", 0xa000+g), Headline: arts[0].Title, DisplayHeadline: arts[0].DisplayTitle}
	for _, a := range arts {
		group.Articles = append(group.Articles, a)
		group.JoinReasons = append(group.JoinReasons, domain.JoinDecision{
			GroupID: group.ID, ArticleID: a.ID, SourceID: a.SourceID, Reason: "title",
			TitleScore: 0.8, Threshold: 0.6, At: stamp.Format(time.RFC3339),
		})
	}
	s := domain.NewStoryFromGroup(group)
	s.FirstSeenAt, s.UpdatedAt = stamp, stamp
	return s
}

const (
	workloadCatalog = 600 // stored feed entries before the measured runs
	workloadGroups  = 60  // stored grouped stories
	workloadBatch   = 100 // entries per measured run
)

type workloadRow struct {
	name                                              string
	units                                             int
	stmts, selects, inserts, updates, deletes, dedupe int
	affected                                          int64
	returned, begins                                  int
	elapsed                                           time.Duration
}

func (w workloadRow) writes() int { return w.inserts + w.updates + w.deletes }

func (w workloadRow) String() string {
	return fmt.Sprintf("| %-26s | %4d | %6d | %6d | %6d | %6d | %6d | %6d | %7d | %7d | %5d | %8s |",
		w.name, w.units, w.stmts, w.selects, w.inserts, w.updates, w.deletes, w.dedupe,
		w.affected, w.returned, w.begins, w.elapsed.Round(time.Millisecond))
}

func measure(t *testing.T, c *stmtCounter, name string, units int, fn func() error) workloadRow {
	t.Helper()
	c.reset()
	c.setRecording(true)
	start := time.Now()
	if err := fn(); err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	elapsed := time.Since(start)
	c.setRecording(false)
	return workloadRow{
		name: name, units: units, stmts: c.total(), selects: c.selects, inserts: c.inserts,
		updates: c.updates, deletes: c.deletes, dedupe: c.dedupe, affected: c.affected,
		returned: c.returned, begins: c.begins, elapsed: elapsed,
	}
}

// upsertWorkloads runs the fresh / unchanged / changed / dedupe workloads on a
// populated catalogue and returns one row per workload plus the distinct
// statements seen across all of them.
func upsertWorkloads(t *testing.T) ([]workloadRow, map[string]stmtRecord, *sql.DB) {
	t.Helper()
	db, c := openCountingDB(t)

	// Populated catalogue: feed entries and persisted groups (unmeasured).
	for i := 0; i < workloadCatalog; i++ {
		if _, err := Upsert(db, workloadEntry(i, "")); err != nil {
			t.Fatalf("seed %d: %v", i, err)
		}
	}
	for g := 0; g < workloadGroups; g++ {
		if _, err := Upsert(db, workloadGroup(g, workloadBase)); err != nil {
			t.Fatalf("seed group %d: %v", g, err)
		}
	}

	all := map[string]stmtRecord{}
	collect := func() {
		for k, v := range c.seen {
			if _, ok := all[k]; !ok {
				all[k] = v
			}
		}
	}
	var rows []workloadRow
	run := func(name string, units int, fn func() error) {
		rows = append(rows, measure(t, c, name, units, fn))
		collect()
	}
	upsertRange := func(from, n int, mk func(i int) domain.Story) func() error {
		return func() error {
			for i := from; i < from+n; i++ {
				if _, err := Upsert(db, mk(i)); err != nil {
					return err
				}
			}
			return nil
		}
	}

	fresh := func(i int) domain.Story { return workloadEntry(i, "") }
	run("fresh feed entries", workloadBatch, upsertRange(workloadCatalog, workloadBatch, fresh))
	run("unchanged feed replay", workloadBatch, upsertRange(workloadCatalog, workloadBatch, fresh))
	run("unchanged catalogue replay", workloadBatch, upsertRange(0, workloadBatch, fresh))
	changed := func(i int) domain.Story { return workloadEntry(i, " (updated)") }
	run("changed summary", workloadBatch, upsertRange(0, workloadBatch, changed))
	run("changed summary replay", workloadBatch, upsertRange(0, workloadBatch, changed))
	// A feed that re-stamps pubDate yields a new story_key with the same
	// dedupe key: the dedupe identity path.
	republished := func(i int) domain.Story {
		s := workloadEntry(i, "")
		s.PublishedAt = s.PublishedAt.Add(time.Hour)
		s.ID = domain.ComputeStoryID(s.DisplayTitle, s.Source, s.PublishedAt)
		return s
	}
	run("dedupe hit (republished)", workloadBatch, upsertRange(200, workloadBatch, republished))
	run("dedupe hit replay", workloadBatch, upsertRange(200, workloadBatch, republished))
	later := workloadBase.Add(2 * time.Hour)
	run("grouped replay", workloadGroups, func() error {
		for g := 0; g < workloadGroups; g++ {
			if _, err := Upsert(db, workloadGroup(g, later)); err != nil {
				return err
			}
		}
		return nil
	})
	run("article replay (grouping)", workloadGroups*3, func() error {
		for g := 0; g < workloadGroups; g++ {
			for _, a := range workloadGroup(g, later).ArticleData {
				if err := UpsertArticle(db, a); err != nil {
					return err
				}
			}
		}
		return nil
	})
	return rows, all, db
}

func logWorkloads(t *testing.T, rows []workloadRow) {
	t.Helper()
	t.Log("| workload                   | unit | stmts  | select | insert | update | delete | dedupe | changed | rowsout | txs   | latency  |")
	t.Log("|----------------------------|------|--------|--------|--------|--------|--------|--------|---------|---------|-------|----------|")
	for _, r := range rows {
		t.Log(r.String())
	}
}

// scannedContentTables reports the content tables a statement's plan scans
// in full (no index).
func scannedContentTables(t *testing.T, db *sql.DB, rec stmtRecord) []string {
	t.Helper()
	args := make([]any, len(rec.args))
	for i, a := range rec.args {
		args[i] = a
	}
	rows, err := db.Query("EXPLAIN QUERY PLAN "+rec.query, args...)
	if err != nil {
		t.Fatalf("explain %q: %v", rec.query, err)
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var id, parent, notused int
		var detail string
		if err := rows.Scan(&id, &parent, &notused, &detail); err != nil {
			t.Fatal(err)
		}
		for _, table := range []string{"stories", "articles", "story_articles", "story_competitions", "article_competitions"} {
			if detail == "SCAN "+table || strings.HasPrefix(detail, "SCAN "+table+" ") {
				out = append(out, detail)
			}
		}
	}
	return out
}

func workloadByName(rows []workloadRow, name string) workloadRow {
	for _, r := range rows {
		if r.name == name {
			return r
		}
	}
	return workloadRow{}
}

// TestUpsertWorkloads_StatementBudget records the statement profile of each
// workload (run with -v for the table) and enforces the DB-PERF-05 budget:
// an identical replay writes nothing, a change writes one row by primary
// key, the dedupe identity path probes dedupe_key once, and no statement of
// the upsert path scans a content table.
func TestUpsertWorkloads_StatementBudget(t *testing.T) {
	rows, seen, db := upsertWorkloads(t)
	logWorkloads(t, rows)

	for _, name := range []string{"unchanged feed replay", "unchanged catalogue replay", "changed summary replay",
		"dedupe hit replay", "grouped replay", "article replay (grouping)"} {
		r := workloadByName(rows, name)
		if r.inserts+r.updates+r.deletes != 0 || r.affected != 0 {
			t.Errorf("%s: %d inserts, %d updates, %d deletes (%d rows changed); want no writes",
				name, r.inserts, r.updates, r.deletes, r.affected)
		}
	}
	for _, name := range []string{"unchanged feed replay", "unchanged catalogue replay", "changed summary replay", "changed summary"} {
		if r := workloadByName(rows, name); r.dedupe != 0 {
			t.Errorf("%s: %d dedupe_key statements; want none on a story_key hit", name, r.dedupe)
		}
	}
	for _, name := range []string{"dedupe hit (republished)", "dedupe hit replay"} {
		if r := workloadByName(rows, name); r.dedupe > r.units {
			t.Errorf("%s: %d dedupe_key statements for %d entries; want at most one lookup each", name, r.dedupe, r.units)
		}
	}
	for _, name := range []string{"changed summary", "dedupe hit (republished)"} {
		r := workloadByName(rows, name)
		if r.updates > r.units || r.deletes != 0 || r.inserts != 0 {
			t.Errorf("%s: %d updates, %d deletes, %d inserts for %d entries; want one row update each",
				name, r.updates, r.deletes, r.inserts, r.units)
		}
	}
	if r := workloadByName(rows, "unchanged feed replay"); r.selects > 2*r.units {
		t.Errorf("unchanged feed replay: %d selects for %d entries; want at most two point reads each", r.selects, r.units)
	}

	keys := make([]string, 0, len(seen))
	for k := range seen {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if scans := scannedContentTables(t, db, seen[k]); len(scans) > 0 {
			t.Errorf("statement scans a content table %v:\n%s", scans, statementFamily(k))
		}
	}
}
