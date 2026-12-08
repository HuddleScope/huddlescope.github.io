package sqlite

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"
)

// storyIndexColumn is one key column of a required story index: the declared
// column name, sort direction and collation ("" means SQLite's BINARY default).
type storyIndexColumn struct {
	name string
	desc bool
	coll string
}

// storyIndexDefinition is the shape migration 023 must leave behind. It is
// compared against PRAGMA index metadata, not against the SQL text, because
// SQLite normalizes whitespace and `IF NOT EXISTS`.
type storyIndexDefinition struct {
	name       string
	columns    []storyIndexColumn
	unique     bool
	definition string
}

// storyPerformanceIndexes are the two indexes persisted by migration 023.
var storyPerformanceIndexes = []storyIndexDefinition{
	{
		name:       "idx_stories_dedupe_key",
		columns:    []storyIndexColumn{{name: "dedupe_key"}},
		definition: "CREATE INDEX IF NOT EXISTS idx_stories_dedupe_key ON stories(dedupe_key);",
	},
	{
		name: "idx_stories_published_story_id",
		columns: []storyIndexColumn{
			{name: "published_at", desc: true},
			{name: "story_id"},
		},
		definition: "CREATE INDEX IF NOT EXISTS idx_stories_published_story_id ON stories(published_at DESC, story_id ASC);",
	},
}

// verifyStoryPerformanceIndexes checks that the story indexes migration 023
// requires exist with exactly the expected columns, order, direction and
// uniqueness. `CREATE INDEX IF NOT EXISTS` silently accepts a same-name index
// with a different definition, so this read-only check reports the mismatch
// (and the remediation) instead of leaving a database whose query plans do not
// match production. It never drops or replaces an index.
func verifyStoryPerformanceIndexes(db *sql.DB) error {
	actual, err := listStoryIndexes(db)
	if err != nil {
		return err
	}

	for _, want := range storyPerformanceIndexes {
		got, ok := actual[strings.ToLower(want.name)]
		if !ok {
			owner, err := indexTable(db, want.name)
			switch {
			case errors.Is(err, sql.ErrNoRows):
				return fmt.Errorf(
					"story index %s is missing after migration 023; apply: %s",
					want.name, want.definition)
			case err != nil:
				return fmt.Errorf("look up story index %s: %w", want.name, err)
			default:
				return fmt.Errorf(
					"story index name %s is taken by an index on table %s; drop or rename that index, then apply: %s",
					want.name, owner, want.definition)
			}
		}

		columns, err := readIndexColumns(db, got.name)
		if err != nil {
			return fmt.Errorf("read story index %s definition: %w", got.name, err)
		}
		if got.unique == want.unique && !got.partial && sameIndexColumns(columns, want.columns) {
			continue
		}

		return fmt.Errorf(
			"story index %s exists as %s but migration 023 requires %s; "+
				"the migration never replaces an existing index — remediation: DROP INDEX %s; %s",
			want.name, describeIndex(got.unique, got.partial, columns),
			describeIndex(want.unique, false, want.columns),
			quoteIdentifier(got.name), want.definition)
	}
	return nil
}

type existingStoryIndex struct {
	name    string
	unique  bool
	partial bool
}

func listStoryIndexes(db *sql.DB) (map[string]existingStoryIndex, error) {
	rows, err := db.Query(`SELECT name, "unique", partial FROM pragma_index_list('stories') ORDER BY seq`)
	if err != nil {
		return nil, fmt.Errorf("list story indexes: %w", err)
	}
	defer func() { _ = rows.Close() }()

	indexes := make(map[string]existingStoryIndex)
	for rows.Next() {
		var idx existingStoryIndex
		if err := rows.Scan(&idx.name, &idx.unique, &idx.partial); err != nil {
			return nil, fmt.Errorf("scan story index: %w", err)
		}
		indexes[strings.ToLower(idx.name)] = idx
	}
	return indexes, rows.Err()
}

func readIndexColumns(db *sql.DB, index string) ([]storyIndexColumn, error) {
	rows, err := db.Query(
		`SELECT name, "desc", coll FROM pragma_index_xinfo(?) WHERE key = 1 ORDER BY seqno`, index)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var columns []storyIndexColumn
	for rows.Next() {
		var name sql.NullString
		var desc bool
		var coll string
		if err := rows.Scan(&name, &desc, &coll); err != nil {
			return nil, err
		}
		if !name.Valid {
			return nil, fmt.Errorf("index %s has an expression column", index)
		}
		columns = append(columns, storyIndexColumn{name: name.String, desc: desc, coll: coll})
	}
	return columns, rows.Err()
}

func indexTable(db *sql.DB, index string) (string, error) {
	var table string
	err := db.QueryRow(
		`SELECT tbl_name FROM sqlite_master WHERE type = 'index' AND name = ? COLLATE NOCASE`, index).Scan(&table)
	return table, err
}

func sameIndexColumns(got, want []storyIndexColumn) bool {
	if len(got) != len(want) {
		return false
	}
	for i := range got {
		if !strings.EqualFold(got[i].name, want[i].name) ||
			got[i].desc != want[i].desc ||
			!strings.EqualFold(indexCollation(got[i]), indexCollation(want[i])) {
			return false
		}
	}
	return true
}

func indexCollation(c storyIndexColumn) string {
	if c.coll == "" {
		return "BINARY"
	}
	return c.coll
}

func describeIndex(unique, partial bool, columns []storyIndexColumn) string {
	parts := make([]string, len(columns))
	for i, c := range columns {
		parts[i] = c.name
		if c.desc {
			parts[i] += " DESC"
		} else {
			parts[i] += " ASC"
		}
		if coll := indexCollation(c); !strings.EqualFold(coll, "BINARY") {
			parts[i] += " COLLATE " + coll
		}
	}
	desc := "(" + strings.Join(parts, ", ") + ")"
	if unique {
		desc = "UNIQUE " + desc
	}
	if partial {
		desc += " PARTIAL"
	}
	return desc
}

func quoteIdentifier(name string) string {
	return `"` + strings.ReplaceAll(name, `"`, `""`) + `"`
}
