package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
)

// League-aware records (issue #307, migration 018). The membership of a
// story lives in story_data.competitions, that of an article in
// articles.competitions; story_competitions / article_competitions are the
// league index derived from them. Everything here works on a *sql.DB or a
// *sql.Tx of either driver (modernc sqlite, libsql/Turso).

// sqlExecer is the subset of *sql.DB / *sql.Tx used to keep the index.
type sqlExecer interface {
	Exec(query string, args ...any) (sql.Result, error)
}

// sqlQueryExecer also queries.
type sqlQueryExecer interface {
	sqlExecer
	Query(query string, args ...any) (*sql.Rows, error)
	QueryRow(query string, args ...any) *sql.Row
}

// storyURLKey is the URL identity stored for a story row: the canonical URL
// of a feed entry (a row with a dedupe key). Grouped stories, written back
// by grouping without a dedupe key, carry their earliest article's URL and
// must not share that entry's identity, so they get none.
func storyURLKey(story domain.Story) string {
	if strings.TrimSpace(story.DedupeKey) == "" {
		return ""
	}
	u := story.CanonicalURL
	if strings.TrimSpace(u) == "" {
		u = story.URL
	}
	return domain.URLKey(u)
}

// storedCompetitions reads the membership stored in a story_data payload.
// Rows written before issue #306, and malformed payloads, have none.
func storedCompetitions(storyData []byte) *domain.CompetitionMembership {
	if len(storyData) == 0 {
		return nil
	}
	var tmp struct {
		Competitions *domain.CompetitionMembership `json:"competitions"`
	}
	if err := json.Unmarshal(storyData, &tmp); err != nil || tmp.Competitions == nil || tmp.Competitions.IsZero() {
		return nil
	}
	return tmp.Competitions
}

// nextMembershipStatus is the status a write leaves: a write that carries a
// membership marks the row assigned; one without keeps the stored status.
func nextMembershipStatus(incoming bool, stored string) string {
	if incoming {
		return string(domain.MembershipAssigned)
	}
	return stored
}

// syncStoryIndex brings the league index rows of one story in line with its
// membership, reporting whether a row was written.
func syncStoryIndex(db sqlQueryExecer, storyID string, m *domain.CompetitionMembership) (bool, error) {
	return syncIndex(db, "story_competitions", "story_id", storyID, m)
}

// syncArticleIndex brings the league index rows of one article in line with
// its membership, reporting whether a row was written.
func syncArticleIndex(db sqlQueryExecer, articleID string, m *domain.CompetitionMembership) (bool, error) {
	return syncIndex(db, "article_competitions", "article_id", articleID, m)
}

// syncIndex synchronises a record's index rows with the entries its
// membership derives (issue #429): it reads the record's rows (a primary-key
// prefix lookup), deletes only the rows no longer derived and writes only
// the missing or re-roled ones. An index already in line is not written.
func syncIndex(db sqlQueryExecer, table, idCol, id string, m *domain.CompetitionMembership) (bool, error) {
	// #nosec G201: table and column names are fixed identifiers of this package
	rows, err := db.Query(fmt.Sprintf(`SELECT competition_id, role FROM %s WHERE %s = ?`, table, idCol), id)
	if err != nil {
		return false, fmt.Errorf("read %s: %w", table, err)
	}
	have := map[string]string{}
	for rows.Next() {
		var comp, role string
		if err := rows.Scan(&comp, &role); err != nil {
			_ = rows.Close()
			return false, fmt.Errorf("scan %s: %w", table, err)
		}
		have[comp] = role
	}
	_ = rows.Close()
	if err := rows.Err(); err != nil {
		return false, fmt.Errorf("read %s: %w", table, err)
	}

	want := map[string]string{}
	var entries []domain.MembershipIndexEntry
	if m != nil {
		entries = m.IndexEntries()
	}
	for _, e := range entries {
		want[e.Competition] = string(e.Role)
	}

	changed := false
	for comp := range have {
		if _, ok := want[comp]; ok {
			continue
		}
		// #nosec G201: table and column names are fixed identifiers of this package
		if _, err := db.Exec(fmt.Sprintf(`DELETE FROM %s WHERE %s = ? AND competition_id = ?`, table, idCol), id, comp); err != nil {
			return false, fmt.Errorf("clear %s: %w", table, err)
		}
		changed = true
	}
	for _, e := range entries {
		if role, ok := have[e.Competition]; ok && role == string(e.Role) {
			continue
		}
		// #nosec G201: table and column names are fixed identifiers of this package
		if _, err := db.Exec(fmt.Sprintf(`INSERT OR REPLACE INTO %s (%s, competition_id, role) VALUES (?, ?, ?)`, table, idCol),
			id, e.Competition, string(e.Role)); err != nil {
			return false, fmt.Errorf("index %s: %w", table, err)
		}
		changed = true
	}
	return changed, nil
}

// expectedStoryIndexSQL / expectedArticleIndexSQL derive the league index
// from the stored memberships: the primary competition and each related one
// of every row. Malformed JSON is read as no membership (never an error).
const expectedStoryIndexSQL = `
	SELECT story_id, json_extract(sd, '$.competitions.primary') AS competition_id, 'primary' AS role
	FROM (SELECT story_id, CASE WHEN json_valid(story_data) THEN story_data ELSE '{}' END AS sd FROM stories)
	WHERE COALESCE(json_extract(sd, '$.competitions.primary'), '') <> ''
	UNION
	SELECT s.story_id, r.value, 'related'
	FROM (SELECT story_id, CASE WHEN json_valid(story_data) THEN story_data ELSE '{}' END AS sd FROM stories) s,
	     json_each(s.sd, '$.competitions.related') r
	WHERE COALESCE(r.value, '') <> ''
	  AND r.value <> COALESCE(json_extract(s.sd, '$.competitions.primary'), '')`

const expectedArticleIndexSQL = `
	SELECT article_id, json_extract(c, '$.primary') AS competition_id, 'primary' AS role
	FROM (SELECT article_id, CASE WHEN json_valid(competitions) THEN competitions ELSE '{}' END AS c FROM articles)
	WHERE COALESCE(json_extract(c, '$.primary'), '') <> ''
	UNION
	SELECT a.article_id, r.value, 'related'
	FROM (SELECT article_id, CASE WHEN json_valid(competitions) THEN competitions ELSE '{}' END AS c FROM articles) a,
	     json_each(a.c, '$.related') r
	WHERE COALESCE(r.value, '') <> ''
	  AND r.value <> COALESCE(json_extract(a.c, '$.primary'), '')`

// rebuildIndex recomputes both league index tables from the stored rows. It
// runs after a retention import (packages carry rows, not the index) and on
// demand; it is idempotent.
func rebuildIndex(db sqlExecer) error {
	stmts := []string{
		`DELETE FROM story_competitions`,
		`INSERT OR IGNORE INTO story_competitions (story_id, competition_id, role) ` + expectedStoryIndexSQL,
		`DELETE FROM article_competitions`,
		`INSERT OR IGNORE INTO article_competitions (article_id, competition_id, role) ` + expectedArticleIndexSQL,
	}
	for _, s := range stmts {
		if _, err := db.Exec(s); err != nil {
			return fmt.Errorf("rebuild league index: %w", err)
		}
	}
	return nil
}

// RebuildMembershipIndexDB recomputes the league index of an open database.
func RebuildMembershipIndexDB(db *sql.DB) error {
	return rebuildIndex(db)
}

// ListScopedDB lists visible stories by competition and time scope (issues
// #307, #427). A league filter goes through the league index with EXISTS, so
// a story that concerns two listed leagues is returned once. Feed entries
// sharing a URL identity are returned once, as the earliest-seen in-scope row
// carrying the merged membership of the returned rows; the URL identity is in
// scope when any of its rows is. Stories are ordered like List (newest first).
//
// A time-bounded scope reads only the rows the (published_at DESC, story_id
// ASC) index covers: both bounds are bound parameters in the canonical stored
// form and the indexed column is never wrapped in a date function. A
// persisted story group whose representative (its first publication) is older
// than the window is still included when one of its linked articles is inside
// it: a bounded member lookup keeps that recent coverage without a
// full-history read. Both bounds are inclusive.
func ListScopedDB(ctx context.Context, db *sql.DB, scope domain.StoryScope) ([]domain.Story, error) {
	rows, err := queryScopedStoryRows(ctx, db, scope)
	if err != nil {
		return nil, err
	}
	if !scope.From.IsZero() {
		groups, err := queryWindowGroupRows(ctx, db, scope)
		if err != nil {
			return nil, err
		}
		rows = mergeScopedStoryRows(rows, groups)
	}
	stories, _ := foldScopedStoryRows(rows, scope)
	return stories, nil
}

// scopedStoryRow is one stored story row selected by a scope, with the
// columns the URL-identity fold needs.
type scopedStoryRow struct {
	id, urlKey, firstSeen, publishedAt string
	story                              domain.Story
}

const scopedStorySelect = `SELECT story_id, story_data, display_title, url_key, first_seen_at, published_at
	FROM stories WHERE `

// queryScopedStoryRows runs the ordered, index-backed scope query.
func queryScopedStoryRows(ctx context.Context, db storyQuerier, scope domain.StoryScope) ([]scopedStoryRow, error) {
	where := visibleStoriesWhere
	var args []any
	if !scope.IsGlobal() {
		where += ` AND ` + scopedCompetitionPredicate(len(scope.Competitions))
		args = append(args, scopedCompetitionArgs(scope.Competitions)...)
	}
	if !scope.From.IsZero() {
		where += ` AND stories.published_at >= ?`
		args = append(args, domain.FormatStoredTimestamp(scope.From))
	}
	if !scope.Until.IsZero() {
		where += ` AND stories.published_at <= ?`
		args = append(args, domain.FormatStoredTimestamp(scope.Until))
	}
	// #nosec G202: the WHERE clause is built from constants and placeholders
	return queryScopedRows(ctx, db, scopedStorySelect+where+` ORDER BY published_at DESC, story_id ASC`, args...)
}

// queryWindowGroupRows returns the persisted story groups whose representative
// publication is before the window but which carry a linked article inside it
// (issue #427). The league index restricts candidate groups; the member lookup
// is a primary-key probe per candidate, so no story outside the group rows is
// read.
func queryWindowGroupRows(ctx context.Context, db storyQuerier, scope domain.StoryScope) ([]scopedStoryRow, error) {
	where := visibleStoriesWhere
	var args []any
	if !scope.IsGlobal() {
		where += ` AND ` + scopedCompetitionPredicate(len(scope.Competitions))
		args = append(args, scopedCompetitionArgs(scope.Competitions)...)
	}
	// Group rows are written with an empty (never NULL) dedupe_key, so the
	// equality uses idx_stories_dedupe_key instead of scanning the table.
	where += ` AND stories.dedupe_key = '' AND stories.published_at < ?`
	args = append(args, domain.FormatStoredTimestamp(scope.From))
	where += ` AND EXISTS (
		SELECT 1 FROM story_articles sa
		JOIN articles a ON a.article_id = sa.article_id
		WHERE sa.story_id = stories.story_id AND a.published_at >= ?`
	args = append(args, domain.FormatStoredTimestamp(scope.From))
	if !scope.Until.IsZero() {
		where += ` AND a.published_at <= ?`
		args = append(args, domain.FormatStoredTimestamp(scope.Until))
	}
	where += `)`
	// #nosec G202: the WHERE clause is built from constants and placeholders
	return queryScopedRows(ctx, db, scopedStorySelect+where+` ORDER BY published_at DESC, story_id ASC`, args...)
}

// scopedCompetitionPredicate returns the league filter with n placeholders per
// index probe.
func scopedCompetitionPredicate(n int) string {
	ph := strings.TrimSuffix(strings.Repeat("?,", n), ",")
	// #nosec G202: only static "?" placeholders are concatenated
	return `(
		EXISTS (SELECT 1 FROM story_competitions sc
		        WHERE sc.story_id = stories.story_id AND sc.competition_id IN (` + ph + `))
		OR (stories.url_key <> '' AND EXISTS (
		        SELECT 1 FROM stories o JOIN story_competitions sc ON sc.story_id = o.story_id
		        WHERE o.url_key = stories.url_key AND sc.competition_id IN (` + ph + `))))`
}

func scopedCompetitionArgs(competitions []string) []any {
	args := make([]any, 0, 2*len(competitions))
	for i := 0; i < 2; i++ {
		for _, c := range competitions {
			args = append(args, c)
		}
	}
	return args
}

// storyQuerier is the read surface both *sql.DB and *sql.Tx satisfy: the
// bounded scope queries run either standalone or inside the working-set
// loader's single read transaction (issue #451).
type storyQuerier interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

func queryScopedRows(ctx context.Context, db storyQuerier, query string, args ...any) ([]scopedStoryRow, error) {
	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("list scoped: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var all []scopedStoryRow
	for rows.Next() {
		var r scopedStoryRow
		var data []byte
		var displayTitle string
		if err := rows.Scan(&r.id, &data, &displayTitle, &r.urlKey, &r.firstSeen, &r.publishedAt); err != nil {
			return nil, fmt.Errorf("scan scoped: %w", err)
		}
		if err := r.story.UnmarshalJSON(data); err != nil {
			return nil, fmt.Errorf("unmarshal scoped: %w", err)
		}
		if strings.TrimSpace(r.story.DisplayTitle) == "" {
			r.story.DisplayTitle = displayTitle
		}
		all = append(all, r)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("rows scoped: %w", err)
	}
	return all, nil
}

// mergeScopedStoryRows merges two ordered (published_at DESC, story_id ASC)
// slices without reordering either.
func mergeScopedStoryRows(a, b []scopedStoryRow) []scopedStoryRow {
	if len(b) == 0 {
		return a
	}
	out := make([]scopedStoryRow, 0, len(a)+len(b))
	i, j := 0, 0
	for i < len(a) && j < len(b) {
		if rowBefore(b[j], a[i]) {
			out = append(out, b[j])
			j++
			continue
		}
		out = append(out, a[i])
		i++
	}
	out = append(out, a[i:]...)
	out = append(out, b[j:]...)
	return out
}

// rowBefore reports whether x sorts before y in (published_at DESC, story_id
// ASC) order.
func rowBefore(x, y scopedStoryRow) bool {
	if x.publishedAt != y.publishedAt {
		return x.publishedAt > y.publishedAt
	}
	return x.id < y.id
}

// foldScopedStoryRows keeps one row per URL identity, as the earliest seen
// (then lowest story_id) of the returned rows, carrying their merged
// membership. It also returns the stored rows behind the folded stories (in
// the same order), so callers that need the storage story_id — the working
// set's article link lookup (issue #451) — can map back without a second
// read.
func foldScopedStoryRows(all []scopedStoryRow, scope domain.StoryScope) ([]domain.Story, []scopedStoryRow) {
	groups := map[string][]int{}
	for i, r := range all {
		if r.urlKey != "" {
			groups[r.urlKey] = append(groups[r.urlKey], i)
		}
	}
	rep := map[string]int{}
	for key, idx := range groups {
		best := idx[0]
		for _, i := range idx[1:] {
			if all[i].firstSeen < all[best].firstSeen || (all[i].firstSeen == all[best].firstSeen && all[i].id < all[best].id) {
				best = i
			}
		}
		rep[key] = best
	}
	out := make([]domain.Story, 0, len(all))
	rows := make([]scopedStoryRow, 0, len(all))
	for i, r := range all {
		if r.urlKey == "" {
			out = append(out, r.story)
			rows = append(rows, r)
			continue
		}
		if rep[r.urlKey] != i {
			continue
		}
		st := r.story
		var ms []domain.CompetitionMembership
		for _, j := range groups[r.urlKey] {
			if c := all[j].story.Competitions; c != nil {
				ms = append(ms, *c)
			}
		}
		if len(ms) > 0 {
			merged := domain.MergeMemberships(ms)
			st.Competitions = &merged
		}
		// The SQL filter selects candidates through the index; the merged
		// membership of the visible rows decides (a hidden sibling never
		// pulls a URL into a league).
		if !scope.IsGlobal() && !concernsAny(st.Competitions, scope.Competitions) {
			continue
		}
		out = append(out, st)
		rows = append(rows, r)
	}
	return out, rows
}

func concernsAny(m *domain.CompetitionMembership, ids []string) bool {
	if m == nil {
		return false
	}
	for _, id := range ids {
		if m.Concerns(id) {
			return true
		}
	}
	return false
}

// pruneOrphanIndex drops league index rows whose record is gone. Foreign
// key cascades remove them on a connection with foreign keys on; this keeps
// the index clean where the driver does not enforce them.
func pruneOrphanIndex(db sqlExecer) error {
	for _, q := range []string{
		`DELETE FROM story_competitions WHERE NOT EXISTS (SELECT 1 FROM stories s WHERE s.story_id = story_competitions.story_id)`,
		`DELETE FROM article_competitions WHERE NOT EXISTS (SELECT 1 FROM articles a WHERE a.article_id = article_competitions.article_id)`,
	} {
		if _, err := db.Exec(q); err != nil {
			return fmt.Errorf("prune league index: %w", err)
		}
	}
	return nil
}

// ---------------------------------------------------------------------------
// Backfill / validate (MembershipStore)
// ---------------------------------------------------------------------------

// MembershipStore implements domain.MembershipStore over a *sql.DB.
type MembershipStore struct {
	db    *sql.DB
	owned bool
}

// NewMembershipStoreFromDB wraps a migrated handle the caller keeps owning.
func NewMembershipStoreFromDB(db *sql.DB) *MembershipStore {
	return &MembershipStore{db: db}
}

// NewOwnedMembershipStore wraps a handle the store closes on Close.
func NewOwnedMembershipStore(db *sql.DB) *MembershipStore {
	return &MembershipStore{db: db, owned: true}
}

// Close closes the handle when the store owns it.
func (s *MembershipStore) Close() error {
	if s.owned {
		return s.db.Close()
	}
	return nil
}

// RebuildIndex implements domain.MembershipStore.
func (s *MembershipStore) RebuildIndex(ctx context.Context) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin: %w", err)
	}
	if err := rebuildIndex(tx); err != nil {
		_ = tx.Rollback()
		return err
	}
	return tx.Commit()
}

type storedStoryRow struct {
	storyID, storyKey, urlKey, status, canonicalURL, dedupeKey string
	data                                                       []byte
	quarantined, unreadable                                    bool
	story                                                      domain.Story
	membership                                                 *domain.CompetitionMembership
}

func (s *MembershipStore) loadStories(ctx context.Context) ([]*storedStoryRow, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT stories.story_id, stories.story_key, stories.url_key,
		stories.membership_status, COALESCE(stories.canonical_url, ''), COALESCE(stories.dedupe_key, ''),
		COALESCE(stories.story_data, ''), CASE WHEN `+visibleStoriesWhere+` THEN 0 ELSE 1 END
		FROM stories ORDER BY stories.story_key`)
	if err != nil {
		return nil, fmt.Errorf("load stories: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []*storedStoryRow
	for rows.Next() {
		r := &storedStoryRow{}
		var q int
		if err := rows.Scan(&r.storyID, &r.storyKey, &r.urlKey, &r.status, &r.canonicalURL, &r.dedupeKey, &r.data, &q); err != nil {
			return nil, fmt.Errorf("scan story: %w", err)
		}
		r.quarantined = q == 1
		if len(r.data) > 0 {
			// An unreadable payload never stops the backfill: the row is
			// flagged for review and left untouched otherwise.
			if err := r.story.UnmarshalJSON(r.data); err != nil {
				r.story, r.unreadable = domain.Story{}, true
			}
		}
		r.membership = r.story.Competitions
		out = append(out, r)
	}
	return out, rows.Err()
}

// withCompetitions returns story_data with its "competitions" key set to m,
// every other key kept byte for byte (shared domain write path, issue #667).
func withCompetitions(data []byte, m *domain.CompetitionMembership) (string, error) {
	out, err := domain.SetCompetitionsInStoryData(data, m)
	if err != nil {
		return "", err
	}
	return string(out), nil
}

// PlanBackfill implements domain.MembershipStore. Order matters: feed
// entries first (their own provenance), then grouped stories (from their
// member entries), then articles (from the entry they were built from).
func (s *MembershipStore) PlanBackfill(ctx context.Context, legacyLeague string) (domain.MembershipPlan, error) {
	plan := domain.MembershipPlan{LegacyLeague: legacyLeague}
	if !domain.ValidCompetitionID(legacyLeague) {
		return plan, fmt.Errorf("invalid legacy league %q", legacyLeague)
	}
	stories, err := s.loadStories(ctx)
	if err != nil {
		return plan, err
	}
	byKey := make(map[string]*storedStoryRow, len(stories))
	for _, r := range stories {
		byKey[r.storyKey] = r
	}

	// final is each story's membership/status after the plan.
	type outcome struct {
		m      *domain.CompetitionMembership
		status domain.MembershipStatus
	}
	final := map[string]outcome{}

	planStory := func(r *storedStoryRow, m *domain.CompetitionMembership, status domain.MembershipStatus, reason string) error {
		urlKey := r.urlKey
		if r.dedupeKey != "" && urlKey == "" {
			u := r.story.CanonicalURL
			if strings.TrimSpace(u) == "" {
				u = r.story.URL
			}
			if strings.TrimSpace(u) == "" {
				u = r.canonicalURL
			}
			urlKey = domain.URLKey(u)
		}
		next := domain.MembershipRowState{URLKey: urlKey, Status: status}
		prev := domain.MembershipRowState{URLKey: r.urlKey, Status: domain.MembershipStatus(r.status)}
		if !membershipPtrEqual(m, r.membership) {
			data, err := withCompetitions(r.data, m)
			if err != nil {
				return fmt.Errorf("story %s: %w", r.storyKey, err)
			}
			prev.StoryData = string(r.data)
			next.StoryData = data
		}
		final[r.storyKey] = outcome{m: m, status: status}
		if next == prev {
			return nil
		}
		c := domain.MembershipChange{Table: "stories", Key: r.storyKey, Reason: reason, Prev: prev, Next: next}
		if m != nil {
			c.Primary = m.Primary
		}
		plan.Changes = append(plan.Changes, c)
		return nil
	}

	// 1. Feed entries.
	for _, r := range stories {
		if r.dedupeKey == "" {
			continue
		}
		if domain.MembershipStatus(r.status) != domain.MembershipPending {
			final[r.storyKey] = outcome{m: r.membership, status: domain.MembershipStatus(r.status)}
			if r.urlKey == "" && (r.canonicalURL != "" || r.story.URL != "") {
				if err := planStory(r, r.membership, domain.MembershipStatus(r.status), domain.ReasonURLKeyOnly); err != nil {
					return plan, err
				}
			}
			continue
		}
		var err error
		switch {
		case r.membership != nil:
			err = planStory(r, r.membership, domain.MembershipAssigned, domain.ReasonStoredMembership)
		case r.unreadable:
			err = planStory(r, nil, domain.MembershipReview, domain.ReasonUnreadable)
		case r.quarantined:
			err = planStory(r, nil, domain.MembershipReview, domain.ReasonQuarantined)
		case domain.TrustedLegacyProvenance(r.story):
			err = planStory(r, domain.LegacyMembership(legacyLeague), domain.MembershipLegacy, domain.ReasonAdmittedByGate)
		case r.story.Admission == nil:
			err = planStory(r, nil, domain.MembershipReview, domain.ReasonNoGateRecord)
		default:
			err = planStory(r, nil, domain.MembershipReview, domain.ReasonGateNotAdmitted)
		}
		if err != nil {
			return plan, err
		}
	}

	// 2. Grouped stories: only from members that all resolved to a league.
	for _, r := range stories {
		if r.dedupeKey != "" {
			continue
		}
		if domain.MembershipStatus(r.status) != domain.MembershipPending {
			final[r.storyKey] = outcome{m: r.membership, status: domain.MembershipStatus(r.status)}
			continue
		}
		var err error
		switch {
		case r.membership != nil:
			err = planStory(r, r.membership, domain.MembershipAssigned, domain.ReasonStoredMembership)
		case r.unreadable:
			err = planStory(r, nil, domain.MembershipReview, domain.ReasonUnreadable)
		case r.quarantined:
			err = planStory(r, nil, domain.MembershipReview, domain.ReasonQuarantined)
		default:
			var ms []domain.CompetitionMembership
			ok := len(r.story.ArticleIDs) > 0
			for _, id := range r.story.ArticleIDs {
				o, found := final[id]
				if !found || o.m == nil || len(o.m.IndexEntries()) == 0 {
					ok = false
					break
				}
				ms = append(ms, *o.m)
			}
			if ok {
				merged := domain.MergeMemberships(ms)
				err = planStory(r, &merged, domain.MembershipLegacy, domain.ReasonDerivedMembers)
			} else {
				err = planStory(r, nil, domain.MembershipReview, domain.ReasonUnresolvedMember)
			}
		}
		if err != nil {
			return plan, err
		}
	}

	// 3. Articles (article_id = the story_key of the entry it was built from).
	rows, err := s.db.QueryContext(ctx, `SELECT article_id, COALESCE(url, ''), url_key, competitions, membership_status
		FROM articles ORDER BY article_id`)
	if err != nil {
		return plan, fmt.Errorf("load articles: %w", err)
	}
	type artRow struct{ id, url, urlKey, comps, status string }
	var arts []artRow
	for rows.Next() {
		var a artRow
		if err := rows.Scan(&a.id, &a.url, &a.urlKey, &a.comps, &a.status); err != nil {
			_ = rows.Close()
			return plan, fmt.Errorf("scan article: %w", err)
		}
		arts = append(arts, a)
	}
	_ = rows.Close()
	if err := rows.Err(); err != nil {
		return plan, err
	}
	for _, a := range arts {
		prev := domain.MembershipRowState{URLKey: a.urlKey, Status: domain.MembershipStatus(a.status), Competitions: a.comps}
		next := prev
		if next.URLKey == "" {
			next.URLKey = domain.URLKey(a.url)
		}
		reason := domain.ReasonURLKeyOnly
		primary := ""
		if prev.Status == domain.MembershipPending {
			existing, derr := domain.UnmarshalMembership(a.comps)
			switch {
			case derr == nil && existing != nil:
				next.Status, reason, primary = domain.MembershipAssigned, domain.ReasonStoredMembership, existing.Primary
			default:
				o, found := final[a.id]
				switch {
				case found && o.m != nil:
					next.Competitions = domain.MarshalMembership(o.m)
					next.Status, reason, primary = o.status, domain.ReasonFromSourceStory, o.m.Primary
				case found:
					next.Competitions = ""
					next.Status, reason = domain.MembershipReview, domain.ReasonFromSourceStory
				default:
					next.Competitions = ""
					next.Status, reason = domain.MembershipReview, domain.ReasonNoSourceStory
				}
			}
		}
		if next == prev {
			continue
		}
		plan.Changes = append(plan.Changes, domain.MembershipChange{
			Table: "articles", Key: a.id, Primary: primary, Reason: reason, Prev: prev, Next: next,
		})
	}
	return plan, nil
}

// ListClassifiableStories implements domain.MembershipStore: every stored,
// non-quarantined, readable story with the fields competition
// reclassification needs (issue #667).
func (s *MembershipStore) ListClassifiableStories(ctx context.Context) ([]domain.StoredClassifiableRecord, error) {
	stories, err := s.loadStories(ctx)
	if err != nil {
		return nil, err
	}
	var out []domain.StoredClassifiableRecord
	for _, r := range stories {
		if r.quarantined || r.unreadable {
			continue
		}
		url := r.story.URL
		if strings.TrimSpace(url) == "" {
			url = r.canonicalURL
		}
		title := r.story.Display()
		if strings.TrimSpace(title) == "" {
			title = r.story.DisplayTitle
		}
		var categories []string
		if r.story.Admission != nil {
			categories = r.story.Admission.Categories
		}
		out = append(out, domain.StoredClassifiableRecord{
			StoryKey:   r.storyKey,
			SourceID:   r.story.Source,
			URL:        url,
			Title:      title,
			Summary:    r.story.Summary,
			Categories: categories,
			Status:     domain.MembershipStatus(r.status),
			Membership: r.membership,
			StoryData:  string(r.data),
			URLKey:     r.urlKey,
		})
	}
	return out, nil
}

func membershipPtrEqual(a, b *domain.CompetitionMembership) bool {
	var za, zb domain.CompetitionMembership
	if a != nil {
		za = *a
	}
	if b != nil {
		zb = *b
	}
	return za.Equal(zb)
}

// ApplyBackfill implements domain.MembershipStore.
func (s *MembershipStore) ApplyBackfill(ctx context.Context, changes []domain.MembershipChange, batchSize int, checkpoint func(context.Context) error) (int, int, error) {
	return s.write(ctx, changes, batchSize, checkpoint, false)
}

// Restore implements domain.MembershipStore.
func (s *MembershipStore) Restore(ctx context.Context, changes []domain.MembershipChange, batchSize int) (int, error) {
	n, _, err := s.write(ctx, changes, batchSize, nil, true)
	return n, err
}

// write applies (or, with undo, reverts) changes in batches. Each row is
// written only while it is still in the state the change expects, so a row
// changed since the plan (or since the apply, for a rollback) is left alone.
func (s *MembershipStore) write(ctx context.Context, changes []domain.MembershipChange, batchSize int, checkpoint func(context.Context) error, undo bool) (int, int, error) {
	if batchSize <= 0 {
		batchSize = 500
	}
	written, batches := 0, 0
	for start := 0; start < len(changes); start += batchSize {
		end := start + batchSize
		if end > len(changes) {
			end = len(changes)
		}
		if checkpoint != nil {
			if err := checkpoint(ctx); err != nil {
				return written, batches, err
			}
		}
		tx, err := s.db.BeginTx(ctx, nil)
		if err != nil {
			return written, batches, fmt.Errorf("begin batch: %w", err)
		}
		n := 0
		for _, c := range changes[start:end] {
			from, to := c.Prev, c.Next
			if undo {
				from, to = c.Next, c.Prev
			}
			ok, err := writeChange(tx, c, from, to)
			if err != nil {
				_ = tx.Rollback()
				return written, batches, err
			}
			if ok {
				n++
			}
		}
		if err := tx.Commit(); err != nil {
			return written, batches, fmt.Errorf("commit batch: %w", err)
		}
		written += n
		batches++
	}
	return written, batches, nil
}

func writeChange(tx *sql.Tx, c domain.MembershipChange, from, to domain.MembershipRowState) (bool, error) {
	switch c.Table {
	case "stories":
		var res sql.Result
		var err error
		if from.StoryData != "" || to.StoryData != "" {
			res, err = tx.Exec(`UPDATE stories SET story_data = ?, url_key = ?, membership_status = ?
				WHERE story_key = ? AND url_key = ? AND membership_status = ? AND COALESCE(story_data, '') = ?`,
				to.StoryData, to.URLKey, string(to.Status), c.Key, from.URLKey, string(from.Status), from.StoryData)
		} else {
			res, err = tx.Exec(`UPDATE stories SET url_key = ?, membership_status = ?
				WHERE story_key = ? AND url_key = ? AND membership_status = ?`,
				to.URLKey, string(to.Status), c.Key, from.URLKey, string(from.Status))
		}
		if err != nil {
			return false, fmt.Errorf("write story %s: %w", c.Key, err)
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return false, nil
		}
		var storyID string
		var data sql.NullString
		if err := tx.QueryRow(`SELECT story_id, story_data FROM stories WHERE story_key = ?`, c.Key).Scan(&storyID, &data); err != nil {
			return false, fmt.Errorf("reread story %s: %w", c.Key, err)
		}
		if _, err := syncStoryIndex(tx, storyID, storedCompetitions([]byte(data.String))); err != nil {
			return false, err
		}
		return true, nil
	case "articles":
		res, err := tx.Exec(`UPDATE articles SET competitions = ?, url_key = ?, membership_status = ?
			WHERE article_id = ? AND competitions = ? AND url_key = ? AND membership_status = ?`,
			to.Competitions, to.URLKey, string(to.Status), c.Key, from.Competitions, from.URLKey, string(from.Status))
		if err != nil {
			return false, fmt.Errorf("write article %s: %w", c.Key, err)
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return false, nil
		}
		m, err := domain.UnmarshalMembership(to.Competitions)
		if err != nil {
			return false, fmt.Errorf("article %s: %w", c.Key, err)
		}
		if _, err := syncArticleIndex(tx, c.Key, m); err != nil {
			return false, err
		}
		return true, nil
	default:
		return false, fmt.Errorf("unknown table %q in membership change", c.Table)
	}
}

// Validate implements domain.MembershipStore.
func (s *MembershipStore) Validate(ctx context.Context, known []string) (domain.MembershipValidation, error) {
	v := domain.MembershipValidation{Stories: map[string]int{}, Articles: map[string]int{}}
	for _, t := range []struct {
		table string
		into  map[string]int
	}{{"stories", v.Stories}, {"articles", v.Articles}} {
		for _, st := range domain.MembershipStatuses {
			t.into[st.Label()] = 0
		}
		// #nosec G201: fixed table names
		rows, err := s.db.QueryContext(ctx, fmt.Sprintf(`SELECT membership_status, COUNT(*) FROM %s GROUP BY membership_status`, t.table))
		if err != nil {
			return v, fmt.Errorf("count %s: %w", t.table, err)
		}
		for rows.Next() {
			var st string
			var n int
			if err := rows.Scan(&st, &n); err != nil {
				_ = rows.Close()
				return v, err
			}
			t.into[domain.MembershipStatus(st).Label()] += n
		}
		_ = rows.Close()
		if err := rows.Err(); err != nil {
			return v, err
		}
	}

	counts := []struct {
		dst *int
		q   string
	}{
		{&v.MissingURLKey, `SELECT
			(SELECT COUNT(*) FROM stories WHERE COALESCE(dedupe_key, '') <> '' AND url_key = ''
			     AND COALESCE(canonical_url, '') <> '')
			+ (SELECT COUNT(*) FROM articles WHERE url_key = '' AND COALESCE(url, '') <> '')`},
		{&v.IndexMismatches, `SELECT
			(SELECT COUNT(*) FROM (SELECT * FROM (` + expectedStoryIndexSQL + `) EXCEPT SELECT story_id, competition_id, role FROM story_competitions))
			+ (SELECT COUNT(*) FROM (SELECT story_id, competition_id, role FROM story_competitions EXCEPT SELECT * FROM (` + expectedStoryIndexSQL + `)))
			+ (SELECT COUNT(*) FROM (SELECT * FROM (` + expectedArticleIndexSQL + `) EXCEPT SELECT article_id, competition_id, role FROM article_competitions))
			+ (SELECT COUNT(*) FROM (SELECT article_id, competition_id, role FROM article_competitions EXCEPT SELECT * FROM (` + expectedArticleIndexSQL + `)))`},
		{&v.OrphanIndexRows, `SELECT
			(SELECT COUNT(*) FROM story_competitions sc WHERE NOT EXISTS (SELECT 1 FROM stories s WHERE s.story_id = sc.story_id))
			+ (SELECT COUNT(*) FROM article_competitions ac WHERE NOT EXISTS (SELECT 1 FROM articles a WHERE a.article_id = ac.article_id))`},
	}
	for _, c := range counts {
		if err := s.db.QueryRowContext(ctx, c.q).Scan(c.dst); err != nil {
			return v, fmt.Errorf("validate memberships: %w", err)
		}
	}

	if known != nil {
		isKnown := map[string]bool{}
		for _, k := range known {
			isKnown[k] = true
		}
		rows, err := s.db.QueryContext(ctx, `SELECT competition_id FROM story_competitions
			UNION SELECT competition_id FROM article_competitions`)
		if err != nil {
			return v, fmt.Errorf("indexed competitions: %w", err)
		}
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				_ = rows.Close()
				return v, err
			}
			if !isKnown[id] {
				v.UnknownCompetitions = append(v.UnknownCompetitions, id)
			}
		}
		_ = rows.Close()
		if err := rows.Err(); err != nil {
			return v, err
		}
		sort.Strings(v.UnknownCompetitions)
	}
	return v, nil
}

var _ domain.MembershipStore = (*MembershipStore)(nil)
