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
)

// NewRepository opens or creates a database and returns a Repository.
// It does NOT run Migrate(); call Migrate() separately.
func NewRepository(dbPath string) (*Repository, error) {
	if dbPath == "" {
		dbPath = "file::memory:?cache=shared"
	}
	db, err := sql.Open("sqlite", localDSN(dbPath))
	if err != nil {
		return nil, fmt.Errorf("open db: %w", err)
	}
	// Enable foreign keys per connection
	if _, err := db.Exec("PRAGMA foreign_keys = ON"); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("enable foreign keys: %w", err)
	}
	// Apply migrations on open
	if _, err := Migrate(dbPath); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("migrate: %w", err)
	}
	return &Repository{db: db}, nil
}

// NewRepositoryFromDB wraps an existing *sql.DB handle and runs migrations on it.
// Use this when you already have an open database handle (e.g., Turso).
// The handle is NOT closed by this function.
func NewRepositoryFromDB(db *sql.DB) (*Repository, error) {
	// Enable foreign keys per connection
	if _, err := db.Exec("PRAGMA foreign_keys = ON"); err != nil {
		return nil, fmt.Errorf("enable foreign keys: %w", err)
	}
	// Apply migrations
	if _, err := MigrateDB(db); err != nil {
		return nil, err
	}
	return &Repository{db: db}, nil
}

// Repository implements domain.Repository using modernc.org/sqlite.
type Repository struct {
	db *sql.DB
	// workingSetLimits configures the bounded working-set loads this
	// repository serves (issue #451); zero uses the domain defaults.
	workingSetLimits domain.WorkingSetLimits
}

// Upsert implements domain.Repository.Upsert.
func (r *Repository) Upsert(story domain.Story) (domain.UpsertStatus, error) {
	return Upsert(r.db, story)
}

// List implements domain.Repository.List.
func (r *Repository) List() ([]domain.Story, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	return ListWithCtx(ctx, r.db)
}

// ListScoped implements domain.ScopedStoryLister (issue #307).
func (r *Repository) ListScoped(ctx context.Context, scope domain.StoryScope) ([]domain.Story, error) {
	return ListScopedDB(ctx, r.db, scope)
}

// Count implements domain.Repository.Count.
func (r *Repository) Count() (int, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	return CountWithCtx(ctx, r.db)
}

// Migrate applies schema migrations.
func (r *Repository) Migrate() error {
	_, err := MigrateDB(r.db)
	return err
}

// Close closes the database connection.
func (r *Repository) Close() error {
	return r.db.Close()
}

// DB returns the underlying *sql.DB handle. It is exposed so that companion
// repositories (e.g. the correction-rule repository) can share the same
// connection without re-opening the database.
func (r *Repository) DB() *sql.DB {
	return r.db
}

// List is a database/sql compatible List implementation. Quarantined stories
// (issue #337) are never listed, so no projection built from it (clustering,
// ranking, team/person/tag pages, story pages, export) can show them.
func List(db *sql.DB) ([]domain.Story, error) {
	rows, err := db.Query(`SELECT story_data, display_title FROM stories WHERE ` + visibleStoriesWhere + ` ORDER BY published_at DESC, story_id ASC`)
	if err != nil {
		// Issue #369: a failed query returns no rows to close; closing the
		// nil *sql.Rows panicked and masked the underlying Turso error.
		return nil, fmt.Errorf("list: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var stories []domain.Story
	for rows.Next() {
		var data []byte
		var displayTitle string
		if err := rows.Scan(&data, &displayTitle); err != nil {
			return nil, fmt.Errorf("scan: %w", err)
		}
		var s domain.Story
		if err := s.UnmarshalJSON(data); err != nil {
			return nil, fmt.Errorf("unmarshal: %w", err)
		}
		// Hydrate DisplayTitle from the column when the story_data JSON key is
		// absent (legacy rows persisted before #201) so pre-change rows keep
		// rendering as today (#201, AC-3).
		if strings.TrimSpace(s.DisplayTitle) == "" {
			s.DisplayTitle = displayTitle
		}
		stories = append(stories, s)
	}
	return stories, rows.Err()
}

// ListWithCtx is like List but accepts a context for timeout control.
func ListWithCtx(ctx context.Context, db *sql.DB) ([]domain.Story, error) {
	// Step 1: Get all story IDs and basic data
	rows, err := db.QueryContext(ctx, `SELECT story_id, story_data, display_title FROM stories WHERE `+visibleStoriesWhere+` ORDER BY published_at DESC, story_id ASC`)
	if err != nil {
		return nil, fmt.Errorf("list query: %w", err)
	}
	defer func() { _ = rows.Close() }()

	// Collect story IDs and basic data
	type storyData struct {
		storyID      string
		storyData    []byte
		displayTitle string
	}
	var storyList []storyData
	for rows.Next() {
		var s storyData
		if err := rows.Scan(&s.storyID, &s.storyData, &s.displayTitle); err != nil {
			return nil, fmt.Errorf("scan: %w", err)
		}
		storyList = append(storyList, s)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("rows error: %w", err)
	}

	// Step 2: Fetch article data in batches to avoid memory issues
	storyMap := make(map[string]*domain.Story)
	var storyIDs []string
	for _, s := range storyList {
		var story domain.Story
		if err := story.UnmarshalJSON(s.storyData); err != nil {
			return nil, fmt.Errorf("unmarshal: %w", err)
		}
		storyMap[s.storyID] = &story
		storyIDs = append(storyIDs, s.storyID)
	}

	// Batch process story_articles joins to get article data
	articlesByStory := make(map[string][]domain.Article)
	if len(storyIDs) > 0 {
		// Process in batches of 500 to avoid SQLite limitations
		const batchSize = 500
		for i := 0; i < len(storyIDs); i += batchSize {
			n := i + batchSize
			if n > len(storyIDs) {
				n = len(storyIDs)
			}
			batch := storyIDs[i:n]

			// Build placeholders for IN clause
			placeholders := make([]string, len(batch))
			args := make([]interface{}, len(batch))
			for j, id := range batch {
				placeholders[j] = "?"
				args[j] = id
			}
			// #nosec G202: only static "?" placeholders are concatenated; IDs are bound as arguments
			query := `SELECT sa.story_id, a.article_id, a.source_id, a.url, a.guid, a.title,
				a.display_title,
				a.summary, a.author, a.published_at, a.first_seen_at, a.entities
			FROM story_articles sa
			JOIN articles a ON a.article_id = sa.article_id
			WHERE sa.story_id IN (` + strings.Join(placeholders, ",") + `)
			ORDER BY a.published_at ASC, a.article_id ASC`

			batchRows, err := db.QueryContext(ctx, query, args...)
			if err != nil {
				return nil, fmt.Errorf("article query: %w", err)
			}

			for batchRows.Next() {
				var sa struct {
					storyID      string
					articleID    string
					sourceID     string
					url          string
					guid         string
					title        string
					displayTitle string
					summary      string
					author       string
					publishedAt  string
					firstSeenAt  string
					entities     string
				}
				if err := batchRows.Scan(&sa.storyID, &sa.articleID, &sa.sourceID, &sa.url, &sa.guid, &sa.title,
					&sa.displayTitle,
					&sa.summary, &sa.author, &sa.publishedAt, &sa.firstSeenAt, &sa.entities); err != nil {
					_ = batchRows.Close()
					return nil, fmt.Errorf("scan article: %w", err)
				}

				article := domain.Article{
					ID:           sa.articleID,
					SourceID:     sa.sourceID,
					URL:          sa.url,
					GUID:         sa.guid,
					Title:        sa.title,
					DisplayTitle: sa.displayTitle,
					Summary:      sa.summary,
					Author:       sa.author,
					PublishedAt:  sa.publishedAt,
					FirstSeenAt:  sa.firstSeenAt,
				}

				// Legacy rows: an empty display_title falls back to the normalized title
				// so the domain Display() helper and the hydrated article stay consistent (#201).
				if strings.TrimSpace(article.DisplayTitle) == "" {
					article.DisplayTitle = article.Title
				}

				// Parse entities JSON
				if sa.entities != "" {
					var entities []string
					err := json.Unmarshal([]byte(sa.entities), &entities)
					if err == nil {
						article.Teams = entities // articles.entities holds team slugs (#263)
					}
				}

				articlesByStory[sa.storyID] = append(articlesByStory[sa.storyID], article)
			}
			_ = batchRows.Close()
		}
	}

	// Step 3: Attach article data to stories and provide fallback for legacy stories
	var result []domain.Story
	for _, storyData := range storyList {
		story := storyMap[storyData.storyID]
		// Hydrate DisplayTitle from the display_title column when the story_data
		// JSON key is absent (legacy rows persisted before #201). The column was
		// backfilled with the normalized headline/title, so pre-change rows keep
		// rendering as today, while re-ingestion restores original casing (AC-3).
		if strings.TrimSpace(story.DisplayTitle) == "" {
			story.DisplayTitle = storyData.displayTitle
		}
		if articles, exists := articlesByStory[storyData.storyID]; exists {
			// We have articles from the new system
			story.ArticleData = articles
			// Populate ArticleIDs with sorted IDs from the articles
			articleIDs := make([]string, len(articles))
			for i, article := range articles {
				articleIDs[i] = article.ID
			}
			sort.Strings(articleIDs)
			story.ArticleIDs = articleIDs
		} else {
			// No articles found in new system - fallback to story_data ArticleIDs
			// This maintains backward compatibility for stories with no links
			var legacyStory domain.Story
			if err := legacyStory.UnmarshalJSON(storyData.storyData); err == nil {
				story.ArticleIDs = legacyStory.ArticleIDs
				// Keep ArticleData as nil for now (will be handled by the hydrator)
			}
		}
		result = append(result, *story)
	}

	return result, nil
}

// Count is a database/sql compatible Count implementation.
func Count(db *sql.DB) (int, error) {
	var count int
	err := db.QueryRow("SELECT COUNT(*) FROM stories WHERE " + visibleStoriesWhere).Scan(&count)
	if err != nil {
		return 0, fmt.Errorf("count: %w", err)
	}
	return count, nil
}

// CountWithCtx is like Count but accepts a context for timeout control.
func CountWithCtx(ctx context.Context, db *sql.DB) (int, error) {
	var count int
	err := db.QueryRowContext(ctx, "SELECT COUNT(*) FROM stories WHERE "+visibleStoriesWhere).Scan(&count)
	if err != nil {
		return 0, fmt.Errorf("count: %w", err)
	}
	return count, nil
}

// storyDisplayTitle returns the display title to persist for a story: the
// original feed casing (DisplayTitle) when set, otherwise the normalized Title
// (#201). This keeps the display_title column non-empty and consistent with the
// domain Display() fallback.
func storyDisplayTitle(story domain.Story) string {
	if d := strings.TrimSpace(story.DisplayTitle); d != "" {
		return story.DisplayTitle
	}
	return story.Title
}

// withStoredByline keeps the byline already stored for a story when the
// incoming copy has none (issue #340): a feed that omits the author on a
// later fetch must not erase the evidence it gave before.
func withStoredByline(story domain.Story, storyData []byte) domain.Story {
	if story.Author != "" || len(storyData) == 0 {
		return story
	}
	var tmp struct {
		Author string `json:"author"`
	}
	if err := json.Unmarshal(storyData, &tmp); err == nil {
		story.Author = domain.SanitizeByline(tmp.Author)
	}
	return story
}

// storedImages reads the image metadata stored in a story_data payload
// (issue #321). Rows written before it, and malformed payloads, have none.
func storedImages(storyData []byte) []domain.ImageCandidate {
	if len(storyData) == 0 {
		return nil
	}
	var tmp struct {
		Images []domain.ImageCandidate `json:"images"`
	}
	if err := json.Unmarshal(storyData, &tmp); err != nil {
		return nil
	}
	return domain.SanitizeStoredImages(tmp.Images)
}

// articleDisplayTitle returns the display title to persist for an article: the
// original feed casing (DisplayTitle) when set, otherwise the normalized Title
// (#201).
func articleDisplayTitle(article domain.Article) string {
	if d := strings.TrimSpace(article.DisplayTitle); d != "" {
		return article.DisplayTitle
	}
	return article.Title
}

// Repository.UpsertArticle delegates to the package-level UpsertArticle function.
func (r *Repository) UpsertArticle(article domain.Article) error {
	return UpsertArticle(r.db, article)
}

// mergeEntities merges existing and new entities (union, deduplicated, sorted).
// storedEntities is the structured-entity view of a stories.story_data row
// (issue #263). Legacy rows only carry "entities", which in production holds
// team slugs, so it is read as teams.
type storedEntities struct {
	Teams  []string
	People []domain.EntityRef
	Tags   []domain.EntityRef
}

// parseStoredEntities reads teams/people/tags (and legacy entities) from a
// story_data JSON payload. Malformed or empty payloads yield no entities.
func parseStoredEntities(data []byte) storedEntities {
	var raw struct {
		Teams    []string           `json:"teams"`
		People   []domain.EntityRef `json:"people"`
		Tags     []domain.EntityRef `json:"tags"`
		Entities []string           `json:"entities"`
	}
	if len(data) == 0 || json.Unmarshal(data, &raw) != nil {
		return storedEntities{}
	}
	return storedEntities{
		Teams:  mergeEntities(raw.Teams, raw.Entities),
		People: raw.People,
		Tags:   raw.Tags,
	}
}

// merge unions the stored entities with the incoming story's entities.
// Teams are derived data: when the incoming story carries the complete
// current attribution of its text (TeamsAttributed, issue #343), it replaces
// the stored teams, so a team an older ruleset attached is not kept forever.
func (e storedEntities) merge(story domain.Story) storedEntities {
	teams := mergeEntities(e.Teams, story.Teams)
	if story.TeamsAttributed {
		teams = normalizeEntities(story.Teams)
	}
	return storedEntities{
		Teams:  teams,
		People: domain.MergeEntityRefs(e.People, story.People),
		Tags:   domain.MergeEntityRefs(e.Tags, story.Tags),
	}
}

// applyTo returns story with its entities replaced by e.
func (e storedEntities) applyTo(story domain.Story) domain.Story {
	story.Teams = e.Teams
	story.People = e.People
	story.Tags = e.Tags
	return story
}

func mergeEntities(existing, new []string) []string {
	return normalizeEntities(concatArrays(existing, new))
}

// concatArrays concatenates two slices.
func concatArrays(a, b []string) []string {
	result := make([]string, 0, len(a)+len(b))
	result = append(result, a...)
	result = append(result, b...)
	return result
}

// normalizeEntities deduplicates and sorts an entity array.
func normalizeEntities(entities []string) []string {
	if entities == nil {
		return []string{}
	}
	seen := make(map[string]bool)
	result := []string{}

	for _, e := range entities {
		if !seen[e] {
			seen[e] = true
			result = append(result, e)
		}
	}

	sort.Strings(result)
	return result
}

// equalStringArrays compares two string arrays for equality.
func equalStringArrays(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	seen := make(map[string]bool)
	for _, v := range a {
		seen[v] = true
	}
	for _, v := range b {
		if !seen[v] {
			return false
		}
	}
	return true
}

// timestampToString converts time.Time to ISO8601 string (20 chars).
func timestampToString(t time.Time) string {
	return t.UTC().Format("2006-01-02T15:04:05Z")
}

// marshalEntities converts a slice of strings to JSON or returns empty array
func marshalEntities(entities []string) string {
	if entities == nil {
		return "[]"
	}
	b, err := json.Marshal(entities)
	if err != nil {
		return "[]"
	}
	return string(b)
}

// RuleRepository implements domain.CorrectionRuleRepository using a shared
// *sql.DB handle. It works against the same connection as the story repository
// (sqlite-file or turso via libsql) and reuses the 007_correction_rules table.
type RuleRepository struct {
	db *sql.DB
}

// NewRuleRepository wraps an existing *sql.DB handle. Migrations are NOT run
// here; call MigrateDB or NewRepository first so the 007 migration is applied.
func NewRuleRepository(db *sql.DB) *RuleRepository {
	return &RuleRepository{db: db}
}

// SaveRule implements domain.CorrectionRuleRepository.SaveRule.
func (r *RuleRepository) SaveRule(rule domain.CorrectionRule) error {
	if err := rule.Validate(); err != nil {
		return err
	}
	nowStr := timestampToString(time.Now().UTC())
	if rule.CreatedAt == "" {
		rule.CreatedAt = nowStr
	}
	articleIDsJSON := marshalEntities(rule.ArticleIDs)
	_, err := r.db.Exec(`INSERT INTO correction_rules 
		(id, kind, story_id, into_story_id, article_ids, created_at, created_by, competition)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			kind = excluded.kind,
			story_id = excluded.story_id,
			into_story_id = excluded.into_story_id,
			article_ids = excluded.article_ids,
			created_at = excluded.created_at,
			created_by = excluded.created_by,
			competition = excluded.competition`,
		rule.ID, string(rule.Kind), rule.StoryID, rule.IntoStoryID,
		articleIDsJSON, rule.CreatedAt, rule.CreatedBy, rule.Competition)
	if err != nil {
		return fmt.Errorf("save rule: %w", err)
	}
	return nil
}

// ListRules implements domain.CorrectionRuleRepository.ListRules in
// deterministic (ID-sorted) order.
func (r *RuleRepository) ListRules() ([]domain.CorrectionRule, error) {
	return r.listRules(`SELECT id, kind, story_id, into_story_id, article_ids, created_at, created_by, competition
		FROM correction_rules ORDER BY id ASC`)
}

// ListRulesFor implements domain.ScopedRuleLister (issue #307): the global
// rules and those scoped to competition, in ID order.
func (r *RuleRepository) ListRulesFor(competition string) ([]domain.CorrectionRule, error) {
	return r.listRules(`SELECT id, kind, story_id, into_story_id, article_ids, created_at, created_by, competition
		FROM correction_rules WHERE competition = '' OR competition = ? ORDER BY id ASC`, competition)
}

func (r *RuleRepository) listRules(query string, args ...any) ([]domain.CorrectionRule, error) {
	rows, err := r.db.Query(query, args...)
	if err != nil {
		return nil, fmt.Errorf("list rules: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var rules []domain.CorrectionRule
	for rows.Next() {
		var rule domain.CorrectionRule
		var kind, articleIDsJSON string
		if err := rows.Scan(&rule.ID, &kind, &rule.StoryID, &rule.IntoStoryID, &articleIDsJSON, &rule.CreatedAt, &rule.CreatedBy, &rule.Competition); err != nil {
			return nil, fmt.Errorf("scan rule: %w", err)
		}
		rule.Kind = domain.CorrectionKind(kind)
		if articleIDsJSON != "" {
			_ = json.Unmarshal([]byte(articleIDsJSON), &rule.ArticleIDs)
		}
		rules = append(rules, rule)
	}
	return rules, rows.Err()
}
