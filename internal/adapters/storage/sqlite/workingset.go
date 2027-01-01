package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
	"github.com/HuddleScope/huddlescope.github.io/internal/sqlbusy"
)

// Bounded working-set load (issue #451 / SNAP-02).
//
// One consistent read transaction per cycle: the story window, the articles
// linked to those stories, the correction rules, the quarantine tombstones,
// the source-health rows and the bounded ranking inputs are read in the same
// transaction, so concurrent writers can never produce a mixture of two
// database states. Every query is index-backed and batched (no per-story
// lookup); the loader fails closed on any SQL error, incomplete read or
// exceeded guardrail — an error is never an empty working set.

// workingSetArticleChunk bounds one article IN(...) batch so a huge window
// never builds a multi-thousand-placeholder statement.
const workingSetArticleChunk = 200

// LoadWorkingSetDB loads the bounded working set for a scope in one read
// transaction. db must be a migrated handle (sqlite file or Turso via
// libsql); mode selects how the backend starts that transaction (issue
// #480). The load runs SELECTs only and commits as soon as it finishes.
// limits guards the expanded size; zero values use the defaults.
//
// A transient lock error on the read transaction — libSQL rolls an idle
// stream's interactive transaction back and says "retry the transaction"
// (issue #651) — retries the whole load; a read-only transaction is trivially
// replay-safe, and guardrail (limit) errors are not busy errors and never
// retry.
func LoadWorkingSetDB(ctx context.Context, db *sql.DB, mode ReadTxMode, scope domain.StoryScope, asOf time.Time, limits domain.WorkingSetLimits) (*domain.WorkingSet, error) {
	var ws *domain.WorkingSet
	err := sqlbusy.Do(func() error {
		var lerr error
		ws, lerr = loadWorkingSetOnce(ctx, db, mode, scope, asOf, limits)
		return lerr
	})
	return ws, err
}

func loadWorkingSetOnce(ctx context.Context, db *sql.DB, mode ReadTxMode, scope domain.StoryScope, asOf time.Time, limits domain.WorkingSetLimits) (*domain.WorkingSet, error) {
	limits, err := limits.WithDefaults()
	if err != nil {
		return nil, err
	}
	start := time.Now()
	tx, err := BeginReadTx(ctx, db, mode)
	if err != nil {
		return nil, fmt.Errorf("begin working set: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	l := &workingSetLoad{tx: tx, limits: limits}

	stories, storyIDs, err := l.loadStories(ctx, scope)
	if err != nil {
		return nil, err
	}
	if len(stories) > l.limits.MaxStories {
		return nil, l.limitError("stories", len(stories), l.limits.MaxStories)
	}
	articles, err := l.loadLinkedArticles(ctx, storyIDs)
	if err != nil {
		return nil, err
	}
	if len(articles) > l.limits.MaxArticles {
		return nil, l.limitError("articles", len(articles), l.limits.MaxArticles)
	}
	rules, err := l.loadRules(ctx)
	if err != nil {
		return nil, err
	}
	if len(rules) > l.limits.MaxRules {
		return nil, l.limitError("rules", len(rules), l.limits.MaxRules)
	}
	tombstones, err := l.loadTombstones(ctx)
	if err != nil {
		return nil, err
	}
	if len(tombstones) > l.limits.MaxTombstones {
		return nil, l.limitError("tombstones", len(tombstones), l.limits.MaxTombstones)
	}
	l.queries++
	health, err := LoadSourceHealthDB(ctx, l.tx)
	if err != nil {
		return nil, err
	}
	// Bounded ranking inputs: the trend window the trend report consumes
	// (14 days of buckets ending at asOf), restricted to loaded stories.
	l.queries++
	ranks, err := LoadRankObservationsFor(ctx, l.tx, asOf.Add(-14*24*time.Hour), asOf.Add(24*time.Hour), workingSetStoryIDs(stories))
	if err != nil {
		return nil, fmt.Errorf("load working set rank history: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit working set: %w", err)
	}

	stats := domain.WorkingSetStats{
		Stories:      len(stories),
		Articles:     len(articles),
		Rules:        len(rules),
		Tombstones:   len(tombstones),
		SourceHealth: len(health),
		Queries:      l.queries,
		Wall:         time.Since(start),
	}
	for _, obs := range ranks {
		stats.RankBuckets++
		stats.RankEntries += len(obs.Entries)
	}
	ws, err := domain.NewWorkingSet(asOf, scope, stories, articles, rules, tombstones, health, ranks, stats)
	if err != nil {
		return nil, err
	}
	ws.Stats = stats
	ws.Stats.Bytes = ws.EstimatedBytes()
	if ws.Stats.Bytes > l.limits.MaxBytes {
		return nil, l.limitError("bytes", ws.Stats.Bytes, l.limits.MaxBytes)
	}
	return ws, nil
}

// workingSetLoad carries the transaction and the query counter of one load.
type workingSetLoad struct {
	tx      *sql.Tx
	limits  domain.WorkingSetLimits
	queries int
}

func (l *workingSetLoad) limitError(what string, got, max int) error {
	return fmt.Errorf("working set %s bound exceeded: %d > %d (refusing to silently drop rows)", what, got, max)
}

// loadStories reads the eligible active stories of the scope through the
// index-backed window queries (issue #427 semantics: the persisted groups
// whose representative is older but carry a recent member are included). It
// returns the stories and the storage story_id of each returned row (the
// articles link through the storage key, never through the JSON ID).
func (l *workingSetLoad) loadStories(ctx context.Context, scope domain.StoryScope) ([]domain.Story, []string, error) {
	rows, err := queryScopedStoryRows(ctx, l.tx, scope)
	if err != nil {
		return nil, nil, err
	}
	l.queries++
	if !scope.From.IsZero() {
		groups, err := queryWindowGroupRows(ctx, l.tx, scope)
		if err != nil {
			return nil, nil, err
		}
		l.queries++
		rows = mergeScopedStoryRows(rows, groups)
	}
	stories, stored := foldScopedStoryRows(rows, scope)
	ids := make([]string, 0, len(stored))
	for _, r := range stored {
		ids = append(ids, r.id)
	}
	return stories, ids, nil
}

// loadLinkedArticles reads the articles linked to the loaded stories through
// the story_articles relationship, batched by primary key (no per-story
// lookup). The link table is authoritative: a legacy story_data article ID
// without a link is not loaded and never fails the load.
func (l *workingSetLoad) loadLinkedArticles(ctx context.Context, storyIDs []string) ([]domain.Article, error) {
	seen := map[string]bool{}
	var ids []string
	for start := 0; start < len(storyIDs); start += workingSetArticleChunk {
		end := start + workingSetArticleChunk
		if end > len(storyIDs) {
			end = len(storyIDs)
		}
		batch, err := l.loadLinkedArticleIDs(ctx, storyIDs[start:end])
		if err != nil {
			return nil, err
		}
		for _, id := range batch {
			if !seen[id] {
				seen[id] = true
				ids = append(ids, id)
			}
		}
	}
	sort.Strings(ids)
	out := make([]domain.Article, 0, len(ids))
	for start := 0; start < len(ids); start += workingSetArticleChunk {
		end := start + workingSetArticleChunk
		if end > len(ids) {
			end = len(ids)
		}
		batch, err := l.loadArticleBatch(ctx, ids[start:end])
		if err != nil {
			return nil, err
		}
		out = append(out, batch...)
	}
	return out, nil
}

// loadLinkedArticleIDs returns the article IDs linked to a batch of stories.
func (l *workingSetLoad) loadLinkedArticleIDs(ctx context.Context, storyIDs []string) ([]string, error) {
	l.queries++
	ph := strings.TrimSuffix(strings.Repeat("?,", len(storyIDs)), ",")
	// #nosec G202: only static "?" placeholders are concatenated
	rows, err := l.tx.QueryContext(ctx, `SELECT article_id FROM story_articles WHERE story_id IN (`+ph+`)`, func() []any {
		args := make([]any, len(storyIDs))
		for i, id := range storyIDs {
			args[i] = id
		}
		return args
	}()...)
	if err != nil {
		return nil, fmt.Errorf("load working set article links: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("scan working set article link: %w", err)
		}
		out = append(out, id)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate working set article links: %w", err)
	}
	return out, nil
}

func (l *workingSetLoad) loadArticleBatch(ctx context.Context, ids []string) ([]domain.Article, error) {
	l.queries++
	ph := strings.TrimSuffix(strings.Repeat("?,", len(ids)), ",")
	// #nosec G202: only static "?" placeholders are concatenated
	query := `SELECT article_id, source_id, COALESCE(url, ''), COALESCE(guid, ''), COALESCE(title, ''),
		COALESCE(display_title, ''), COALESCE(summary, ''), COALESCE(author, ''), published_at, first_seen_at,
		COALESCE(entities, ''), COALESCE(competitions, '')
		FROM articles WHERE article_id IN (` + ph + `) ORDER BY article_id ASC`
	args := make([]any, len(ids))
	for i, id := range ids {
		args[i] = id
	}
	rows, err := l.tx.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("load working set articles: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []domain.Article
	for rows.Next() {
		var (
			a               domain.Article
			entities, comps string
		)
		if err := rows.Scan(&a.ID, &a.SourceID, &a.URL, &a.GUID, &a.Title, &a.DisplayTitle, &a.Summary, &a.Author, &a.PublishedAt, &a.FirstSeenAt, &entities, &comps); err != nil {
			return nil, fmt.Errorf("scan working set article: %w", err)
		}
		if entities != "" {
			_ = json.Unmarshal([]byte(entities), &a.Teams)
		}
		if m, err := domain.UnmarshalMembership(comps); err == nil && m != nil {
			a.Competitions = *m
		}
		out = append(out, a)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate working set articles: %w", err)
	}
	// A linked article missing from the articles table is an incomplete
	// read, not an empty one: fail closed.
	if len(out) != len(ids) {
		return nil, fmt.Errorf("working set articles incomplete: %d of %d linked articles readable", len(out), len(ids))
	}
	return out, nil
}

// loadRules reads the correction rules in deterministic ID order. Rules are
// small, versioned editorial decisions: the full (bounded) rule set is part
// of every generation, not of the content window.
func (l *workingSetLoad) loadRules(ctx context.Context) ([]domain.CorrectionRule, error) {
	l.queries++
	rows, err := l.tx.QueryContext(ctx, `SELECT id, kind, story_id, into_story_id, article_ids, created_at, created_by, competition
		FROM correction_rules ORDER BY id ASC`)
	if err != nil {
		return nil, fmt.Errorf("load working set rules: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []domain.CorrectionRule
	for rows.Next() {
		var rule domain.CorrectionRule
		var kind, articleIDsJSON string
		if err := rows.Scan(&rule.ID, &kind, &rule.StoryID, &rule.IntoStoryID, &articleIDsJSON, &rule.CreatedAt, &rule.CreatedBy, &rule.Competition); err != nil {
			return nil, fmt.Errorf("scan working set rule: %w", err)
		}
		rule.Kind = domain.CorrectionKind(kind)
		if articleIDsJSON != "" {
			_ = json.Unmarshal([]byte(articleIDsJSON), &rule.ArticleIDs)
		}
		out = append(out, rule)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate working set rules: %w", err)
	}
	return out, nil
}

// loadTombstones reads the quarantine keys withheld from the public site.
// Tombstones are bounded full: they are not part of the content window and a
// cycle that loses them would republish quarantined content.
func (l *workingSetLoad) loadTombstones(ctx context.Context) ([]domain.QuarantineTombstone, error) {
	l.queries++
	rows, err := l.tx.QueryContext(ctx, `SELECT story_key, url, source_id FROM admission_quarantine ORDER BY story_key ASC`)
	if err != nil {
		return nil, fmt.Errorf("load working set tombstones: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []domain.QuarantineTombstone
	for rows.Next() {
		var t domain.QuarantineTombstone
		if err := rows.Scan(&t.StoryKey, &t.URL, &t.SourceID); err != nil {
			return nil, fmt.Errorf("scan working set tombstone: %w", err)
		}
		out = append(out, t)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate working set tombstones: %w", err)
	}
	return out, nil
}

func workingSetStoryIDs(stories []domain.Story) []string {
	ids := make([]string, 0, len(stories))
	for _, s := range stories {
		ids = append(ids, s.ID)
	}
	return ids
}

// SetWorkingSetLimits configures the capacity guardrails of the bounded
// working-set loads this repository serves (issue #451). Zero values use
// the documented defaults; negative values fail every load.
func (r *Repository) SetWorkingSetLimits(limits domain.WorkingSetLimits) {
	r.workingSetLimits = limits
}

// LoadWorkingSet implements domain.WorkingSetLoader over the repository's
// handle (issue #451).
func (r *Repository) LoadWorkingSet(ctx context.Context, scope domain.StoryScope, asOf time.Time) (*domain.WorkingSet, error) {
	return LoadWorkingSetDB(ctx, r.db, ReadTxReadOnly, scope, asOf, r.workingSetLimits)
}

var _ domain.WorkingSetLoader = (*Repository)(nil)
