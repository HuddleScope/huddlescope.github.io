package sqlite

// Story and article upserts (issue #429 / DB-PERF-05).
//
// One upsert is one transaction over one identity unit: the stories row(s)
// the incoming copy resolves to, the articles it carries, its story_articles
// links and its league index rows. Identity is resolved with one indexed
// lookup per path (story_key, then dedupe_key), a stored row is changed only
// by primary key, and every write is preceded by a comparison with what is
// stored, so an identical replay changes nothing:
//
//   - the stories row is updated once, and only when a persisted column or
//     the story_data payload would change. Run-stamped values (story_data
//     updatedAt and join-decision timestamps) do not count as a change;
//     first-seen is never moved.
//   - articles are written only when a column would change.
//   - story_articles and the league index are synchronised by set
//     difference, never cleared and re-inserted; a missing derived row is
//     repaired even when the story itself is unchanged.
//
// The returned status reports what was mutated: Created for a new row,
// Updated when anything of the unit was written, Unchanged otherwise.

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
	"github.com/HuddleScope/huddlescope.github.io/internal/sqlbusy"
	"github.com/google/uuid"
)

// storedStory is one stories row as the upsert reads it.
type storedStory struct {
	storyID, storyKey, dedupeKey string
	cols                         storyColumns
	data                         []byte
}

// storyColumns are the stories columns an upsert maintains from the story
// payload; they always agree with story_data after a write.
type storyColumns struct {
	title, summary, canonicalURL, publishedAt, headline, guid string
	displayTitle, urlKey, membershipStatus                    string
}

const storedStorySelect = `SELECT story_id, story_key, COALESCE(dedupe_key, ''),
	COALESCE(title, ''), COALESCE(summary, ''), COALESCE(canonical_url, ''), published_at,
	COALESCE(headline, ''), COALESCE(guid, ''), display_title, url_key, membership_status,
	COALESCE(story_data, '')
	FROM stories WHERE `

func scanStoredStory(sc interface{ Scan(...any) error }) (storedStory, error) {
	var s storedStory
	var data string
	err := sc.Scan(&s.storyID, &s.storyKey, &s.dedupeKey,
		&s.cols.title, &s.cols.summary, &s.cols.canonicalURL, &s.cols.publishedAt,
		&s.cols.headline, &s.cols.guid, &s.cols.displayTitle, &s.cols.urlKey, &s.cols.membershipStatus,
		&data)
	s.data = []byte(data)
	return s, err
}

// Upsert is a database/sql compatible Upsert implementation: it resolves the
// story's identity, merges it with the stored row and persists the
// difference, all in one transaction. Transient lock errors (SQLITE_BUSY
// "database is locked" from a contended writer, local or via the Turso
// gateway — issue #651) retry the whole transaction with backoff; the upsert
// is idempotent, so a replay is safe.
func Upsert(db *sql.DB, story domain.Story) (domain.UpsertStatus, error) {
	var status domain.UpsertStatus
	err := sqlbusy.Do(func() error {
		var uerr error
		status, uerr = upsertOnce(db, story)
		return uerr
	})
	if err != nil {
		return domain.UpsertUnchanged, err
	}
	return status, nil
}

func upsertOnce(db *sql.DB, story domain.Story) (domain.UpsertStatus, error) {
	tx, err := db.Begin()
	if err != nil {
		return domain.UpsertUnchanged, fmt.Errorf("begin upsert: %w", err)
	}
	status, err := upsertStoryTx(tx, story)
	if err != nil {
		_ = tx.Rollback()
		return domain.UpsertUnchanged, err
	}
	if err := tx.Commit(); err != nil {
		return domain.UpsertUnchanged, fmt.Errorf("commit upsert: %w", err)
	}
	return status, nil
}

// lookupStories resolves the stored rows of an incoming story: the row with
// its story_key; otherwise, for a non-blank dedupe key, every row carrying
// that key, earliest seen first (then lowest story_id). A blank dedupe key
// is not an identity (grouped stories all store an empty one), so it never
// matches. A query failure is returned, never treated as "not found".
func lookupStories(tx *sql.Tx, story domain.Story) ([]storedStory, error) {
	s, err := scanStoredStory(tx.QueryRow(storedStorySelect+`story_key = ?`, story.ID))
	switch {
	case err == nil:
		return []storedStory{s}, nil
	case !errors.Is(err, sql.ErrNoRows):
		return nil, fmt.Errorf("read story by key: %w", err)
	}
	if strings.TrimSpace(story.DedupeKey) == "" {
		return nil, nil
	}
	rows, err := tx.Query(storedStorySelect+`dedupe_key = ? ORDER BY first_seen_at ASC, story_id ASC`, story.DedupeKey)
	if err != nil {
		return nil, fmt.Errorf("read story by dedupe key: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []storedStory
	for rows.Next() {
		s, err := scanStoredStory(rows)
		if err != nil {
			return nil, fmt.Errorf("scan story by dedupe key: %w", err)
		}
		out = append(out, s)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read story by dedupe key: %w", err)
	}
	return out, nil
}

func upsertStoryTx(tx *sql.Tx, story domain.Story) (domain.UpsertStatus, error) {
	stored, err := lookupStories(tx, story)
	if err != nil {
		return domain.UpsertUnchanged, err
	}
	if len(stored) == 0 {
		return insertStoryTx(tx, story)
	}

	// Every row of the identity is merged with the incoming copy on its own
	// stored state and changed only by primary key. Rows sharing a dedupe
	// key are legacy duplicates (no constraint forbids them): each keeps its
	// own entities, byline, first-seen and identity. Articles and links go
	// to the earliest-seen row, deterministically.
	changed := false
	for _, s := range stored {
		target, cols, rowChanged, err := mergeStoredStory(s, story)
		if err != nil {
			return domain.UpsertUnchanged, err
		}
		if rowChanged {
			if err := updateStoryRow(tx, s.storyID, target, cols); err != nil {
				return domain.UpsertUnchanged, err
			}
			changed = true
		}
		idx, err := syncStoryIndex(tx, s.storyID, target.Competitions)
		if err != nil {
			return domain.UpsertUnchanged, err
		}
		changed = changed || idx
	}

	rel, err := persistStoryRelations(tx, stored[0].storyID, story)
	if err != nil {
		return domain.UpsertUnchanged, err
	}
	if changed || rel {
		return domain.UpsertUpdated, nil
	}
	return domain.UpsertUnchanged, nil
}

// mergeStoredStory returns the story and columns a stored row should hold
// after the incoming copy, and whether that differs from what is stored.
//
// Merge rules (unchanged from earlier issues): entities are a union unless
// the copy carries the complete team attribution (#263, #343); images follow
// MergeStoredImages (#321); a copy without a membership keeps the stored one
// (#307); a copy without a byline keeps the stored one (#340). The row's
// identity columns (story_id, story_key, dedupe_key) and its first-seen are
// never changed; story_data records the copy's dedupe key as before, but
// keeps the row's stored story ID (issue #484): the incoming ID is
// recomputed from title, source and publication time, so adopting it let a
// re-dated or retitled copy move a row onto another row's identity (two
// titleless items re-reported at the same second ended up sharing one ID
// and failed every export). A row whose story_data carries no ID takes the
// incoming one.
func mergeStoredStory(s storedStory, in domain.Story) (domain.Story, storyColumns, bool, error) {
	var prev domain.Story
	prevErr := prev.UnmarshalJSON(s.data)

	incomingMembership := in.Competitions != nil
	existing := parseStoredEntities(s.data)
	merged := existing.merge(in)
	if !incomingMembership {
		in.Competitions = storedCompetitions(s.data)
	}
	in.Images = domain.MergeStoredImages(storedImages(s.data), in)
	target := withStoredByline(merged.applyTo(in), s.data)
	if prevErr == nil && !prev.FirstSeenAt.IsZero() {
		target.FirstSeenAt = prev.FirstSeenAt
	}
	if prevErr == nil && strings.TrimSpace(prev.ID) != "" {
		target.ID = prev.ID
	}

	cols := storyColumns{
		title:            target.Title,
		summary:          target.Summary,
		canonicalURL:     target.CanonicalURL,
		publishedAt:      timestampToString(target.PublishedAt),
		headline:         target.Headline,
		guid:             target.GUID,
		displayTitle:     storyDisplayTitle(target),
		urlKey:           storyURLKey(target),
		membershipStatus: nextMembershipStatus(incomingMembership, s.cols.membershipStatus),
	}
	if cols != s.cols || prevErr != nil {
		return target, cols, true, nil
	}
	a, err := comparableStory(target).MarshalJSON()
	if err != nil {
		return target, cols, false, fmt.Errorf("encode story %s: %w", s.storyKey, err)
	}
	b, err := comparableStory(prev).MarshalJSON()
	if err != nil {
		return target, cols, true, nil
	}
	return target, cols, string(a) != string(b), nil
}

// comparableStory is the form of a story payload unchanged-detection
// compares. It clears the values a run stamps on every write (the story_data
// updatedAt and the join-decision timestamps), which are not content, and
// reads an empty list as absent: a replay that differs only in those is
// unchanged. Entities keep their order: the merge stores them sorted, so a
// legacy row in feed order is rewritten once.
func comparableStory(s domain.Story) domain.Story {
	s.UpdatedAt = time.Time{}
	if len(s.JoinReasons) > 0 {
		jr := make([]domain.JoinDecision, len(s.JoinReasons))
		copy(jr, s.JoinReasons)
		for i := range jr {
			jr[i].At = ""
		}
		s.JoinReasons = jr
	} else {
		s.JoinReasons = nil
	}
	s.Teams = nilIfEmpty(s.Teams)
	s.People = nilIfEmptyRefs(s.People)
	s.Tags = nilIfEmptyRefs(s.Tags)
	if len(s.ArticleIDs) == 0 {
		s.ArticleIDs = nil
	}
	if len(s.Images) == 0 {
		s.Images = nil
	}
	if s.Competitions != nil && s.Competitions.IsZero() {
		s.Competitions = nil
	}
	return s
}

func nilIfEmpty(v []string) []string {
	if len(v) == 0 {
		return nil
	}
	return v
}

func nilIfEmptyRefs(v []domain.EntityRef) []domain.EntityRef {
	if len(v) == 0 {
		return nil
	}
	return v
}

func updateStoryRow(tx *sql.Tx, storyID string, target domain.Story, c storyColumns) error {
	data, err := target.MarshalJSON()
	if err != nil {
		return fmt.Errorf("encode story %s: %w", target.ID, err)
	}
	if _, err := tx.Exec(`UPDATE stories
		SET title = ?, summary = ?, canonical_url = ?, published_at = ?, story_data = ?,
			headline = ?, guid = ?, display_title = ?, url_key = ?, membership_status = ?,
			updated_at = datetime('now')
		WHERE story_id = ?`,
		c.title, c.summary, c.canonicalURL, c.publishedAt, string(data),
		c.headline, c.guid, c.displayTitle, c.urlKey, c.membershipStatus, storyID); err != nil {
		return fmt.Errorf("update story: %w", err)
	}
	return nil
}

func insertStoryTx(tx *sql.Tx, story domain.Story) (domain.UpsertStatus, error) {
	// Entities are stored in the merged (sorted, de-duplicated) form, so an
	// identical replay merges to exactly what is stored.
	story = storedEntities{}.merge(story).applyTo(story)
	story.Images = domain.SanitizeStoredImages(story.Images)
	storyID := uuid.New().String()
	nowStr := timestampToString(time.Now().UTC())
	data, err := story.MarshalJSON()
	if err != nil {
		return domain.UpsertUnchanged, fmt.Errorf("encode story %s: %w", story.ID, err)
	}
	if _, err := tx.Exec(`INSERT INTO stories
		(story_id, story_key, title, summary, published_at,
		 canonical_url, guid, story_data, dedupe_key, status, created_at, first_seen_at, updated_at, headline, display_title,
		 url_key, membership_status)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, 'active', ?, ?, ?, ?, ?, ?, ?)`,
		storyID, story.ID, story.Title, story.Summary,
		timestampToString(story.PublishedAt), story.CanonicalURL, story.GUID,
		string(data), story.DedupeKey, nowStr, nowStr, nowStr, story.Headline, storyDisplayTitle(story),
		storyURLKey(story), nextMembershipStatus(story.Competitions != nil, string(domain.MembershipPending))); err != nil {
		return domain.UpsertUnchanged, fmt.Errorf("insert story: %w", err)
	}
	// A new row has no index rows yet: write its entries without a read.
	if story.Competitions != nil {
		for _, e := range story.Competitions.IndexEntries() {
			if _, err := tx.Exec(`INSERT OR REPLACE INTO story_competitions (story_id, competition_id, role) VALUES (?, ?, ?)`,
				storyID, e.Competition, string(e.Role)); err != nil {
				return domain.UpsertUnchanged, fmt.Errorf("index story_competitions: %w", err)
			}
		}
	}
	if _, err := persistStoryRelations(tx, storyID, story); err != nil {
		return domain.UpsertUnchanged, err
	}
	return domain.UpsertCreated, nil
}

// persistStoryRelations stores the articles a story carries and its
// story_articles links, reporting whether anything was written.
func persistStoryRelations(tx *sql.Tx, storyID string, story domain.Story) (bool, error) {
	changed := false
	known := make(map[string]bool, len(story.ArticleData))
	for _, a := range story.ArticleData {
		c, err := upsertArticleRow(tx, a, false)
		if err != nil {
			return false, err
		}
		changed = changed || c
		known[a.ID] = true
	}
	links, err := syncStoryArticles(tx, storyID, story.ArticleIDs, known)
	if err != nil {
		return false, err
	}
	return changed || links, nil
}

// syncStoryArticles makes the story's links the given article IDs that
// exist in the articles table, by set difference. Unknown IDs (legacy
// story_data IDs predating the articles table) are skipped: linking them
// would violate the foreign key. An empty list leaves the links alone.
// known holds IDs already known to exist (written in this transaction).
func syncStoryArticles(tx *sql.Tx, storyID string, articleIDs []string, known map[string]bool) (bool, error) {
	if len(articleIDs) == 0 {
		return false, nil
	}
	exists := make(map[string]bool, len(articleIDs))
	var unknown []string
	for _, id := range articleIDs {
		switch {
		case id == "" || exists[id]:
		case known[id]:
			exists[id] = true
		default:
			unknown = append(unknown, id)
		}
	}
	if err := markExistingArticles(tx, unknown, exists); err != nil {
		return false, err
	}

	rows, err := tx.Query(`SELECT article_id FROM story_articles WHERE story_id = ?`, storyID)
	if err != nil {
		return false, fmt.Errorf("read story_articles: %w", err)
	}
	current := map[string]bool{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			_ = rows.Close()
			return false, fmt.Errorf("scan story_articles: %w", err)
		}
		current[id] = true
	}
	_ = rows.Close()
	if err := rows.Err(); err != nil {
		return false, fmt.Errorf("read story_articles: %w", err)
	}

	changed := false
	for id := range current {
		if exists[id] {
			continue
		}
		if _, err := tx.Exec(`DELETE FROM story_articles WHERE story_id = ? AND article_id = ?`, storyID, id); err != nil {
			return false, fmt.Errorf("unlink story_articles: %w", err)
		}
		changed = true
	}
	for _, id := range articleIDs {
		if !exists[id] || current[id] {
			continue
		}
		current[id] = true
		if _, err := tx.Exec(`INSERT OR IGNORE INTO story_articles (story_id, article_id) VALUES (?, ?)`, storyID, id); err != nil {
			return false, fmt.Errorf("insert story_articles: %w", err)
		}
		changed = true
	}
	return changed, nil
}

// markExistingArticles sets exists[id] for each of ids present in articles,
// in bounded IN batches.
func markExistingArticles(tx *sql.Tx, ids []string, exists map[string]bool) error {
	const batch = 500
	for start := 0; start < len(ids); start += batch {
		end := start + batch
		if end > len(ids) {
			end = len(ids)
		}
		chunk := ids[start:end]
		args := make([]any, len(chunk))
		for i, id := range chunk {
			args[i] = id
		}
		// #nosec G202: only static "?" placeholders are concatenated; IDs are bound as arguments
		rows, err := tx.Query(`SELECT article_id FROM articles WHERE article_id IN (`+
			strings.TrimSuffix(strings.Repeat("?,", len(chunk)), ",")+`)`, args...)
		if err != nil {
			return fmt.Errorf("check story_articles: %w", err)
		}
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				_ = rows.Close()
				return fmt.Errorf("scan story_articles: %w", err)
			}
			exists[id] = true
		}
		_ = rows.Close()
		if err := rows.Err(); err != nil {
			return fmt.Errorf("check story_articles: %w", err)
		}
	}
	return nil
}

// UpsertArticle adds or updates an Article in the database. A conflicting
// row with the same (source, GUID) under another ID is replaced, as before.
func UpsertArticle(db *sql.DB, article domain.Article) error {
	tx, err := db.Begin()
	if err != nil {
		return fmt.Errorf("begin upsert article: %w", err)
	}
	if _, err := upsertArticleRow(tx, article, true); err != nil {
		_ = tx.Rollback()
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit upsert article: %w", err)
	}
	return nil
}

// articleColumns are the articles columns an upsert maintains.
type articleColumns struct {
	sourceID, url, guid, title, displayTitle, summary, author string
	publishedAt, firstSeenAt, entities, urlKey, comps, status string
}

// upsertArticleRow writes one article when it is new or a column would
// change (last writer wins, HS-064), and repairs its league index. An
// article that carries a membership replaces the stored one and becomes
// assigned; one without keeps what is stored (issue #307). replace resolves
// a (source, GUID) conflict with another row by replacing it.
func upsertArticleRow(tx *sql.Tx, article domain.Article, replace bool) (bool, error) {
	var stored articleColumns
	err := tx.QueryRow(`SELECT source_id, COALESCE(url, ''), COALESCE(guid, ''), COALESCE(title, ''),
		display_title, COALESCE(summary, ''), COALESCE(author, ''), published_at, first_seen_at,
		COALESCE(entities, ''), url_key, competitions, membership_status
		FROM articles WHERE article_id = ?`, article.ID).Scan(
		&stored.sourceID, &stored.url, &stored.guid, &stored.title, &stored.displayTitle, &stored.summary,
		&stored.author, &stored.publishedAt, &stored.firstSeenAt, &stored.entities, &stored.urlKey,
		&stored.comps, &stored.status)
	found := true
	switch {
	case errors.Is(err, sql.ErrNoRows):
		found = false
		stored.comps, stored.status = "", string(domain.MembershipPending)
	case err != nil:
		return false, fmt.Errorf("check article: %w", err)
	}

	target := articleColumns{
		sourceID: article.SourceID, url: article.URL, guid: article.GUID, title: article.Title,
		displayTitle: articleDisplayTitle(article), summary: article.Summary, author: article.Author,
		publishedAt: article.PublishedAt, firstSeenAt: article.FirstSeenAt,
		entities: marshalEntities(article.Teams), urlKey: domain.URLKey(article.URL),
		comps: stored.comps, status: stored.status,
	}
	if !article.Competitions.IsZero() {
		m := article.Competitions
		target.comps, target.status = domain.MarshalMembership(&m), string(domain.MembershipAssigned)
	}

	changed := false
	orReplace := ""
	if replace {
		orReplace = " OR REPLACE"
	}
	switch {
	case !found:
		// #nosec G202: orReplace is one of two constant conflict clauses
		if _, err := tx.Exec(`INSERT`+orReplace+` INTO articles (
			article_id, source_id, url, guid, title, display_title, summary, author, published_at, first_seen_at, entities,
			url_key, competitions, membership_status
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			article.ID, target.sourceID, target.url, target.guid, target.title, target.displayTitle,
			target.summary, target.author, target.publishedAt, target.firstSeenAt, target.entities,
			target.urlKey, target.comps, target.status); err != nil {
			return false, fmt.Errorf("insert article %s: %w", article.ID, err)
		}
		changed = true
	case target != stored:
		// #nosec G202: orReplace is one of two constant conflict clauses
		if _, err := tx.Exec(`UPDATE`+orReplace+` articles SET
			source_id = ?, url = ?, guid = ?, title = ?, display_title = ?, summary = ?,
			author = ?, published_at = ?, first_seen_at = ?, entities = ?,
			url_key = ?, competitions = ?, membership_status = ?
			WHERE article_id = ?`,
			target.sourceID, target.url, target.guid, target.title, target.displayTitle, target.summary,
			target.author, target.publishedAt, target.firstSeenAt, target.entities,
			target.urlKey, target.comps, target.status, article.ID); err != nil {
			return false, fmt.Errorf("update article %s: %w", article.ID, err)
		}
		changed = true
	}

	m, err := domain.UnmarshalMembership(target.comps)
	if err != nil {
		return false, fmt.Errorf("article %s: %w", article.ID, err)
	}
	idx, err := syncArticleIndex(tx, article.ID, m)
	if err != nil {
		return false, err
	}
	return changed || idx, nil
}
