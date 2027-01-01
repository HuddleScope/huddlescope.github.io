# League-aware storage (ML-02)

Issue #307. Stored news (Turso in production, a SQLite file locally) records which competitions each article and story
belongs to. The existing database and every stored article are kept. The membership model itself is described in
[leagues.md](leagues.md).

## What is stored

Identity stays global. A membership is an attribute of the one existing row. No row is ever copied per league.

| Where | What |
|---|---|
| `stories.story_data.competitions` | A story's membership: hints, classified, primary, related (issue #306). |
| `articles.competitions` | An article's membership (JSON, `''` when it has none). |
| `stories.url_key`, `articles.url_key` | The fully canonical URL of a feed entry (`domain.URLKey`): tracking parameters, case, `www.` and the trailing slash are ignored. Grouped stories have none. |
| `membership_status` | `''` pending (not backfilled yet), `assigned` (written by the engine), `legacy` (backfilled from trusted provenance), `review` (no league could be justified). |
| `story_competitions`, `article_competitions` | The league index: one row per (record, league) with its role, `primary` or `related`. It is derived from the memberships above. Hints alone index nothing. |
| `correction_rules.competition` | Scopes a correction rule to one league. `''` applies it to every league. |
| `ingest_runs.league_outcomes` | Per-league outcomes of a run (JSON). Run status, the lease and freshness are unchanged. |

The rows stay one per feed entry, exactly as before, so the unscoped pipeline read (`List`) and the NFL-only output do
not change. Two feeds that carry the same URL share one URL identity. That identity has a single membership, the merge
of the rows' memberships (`MergeMemberships`). `ListScoped` (sqlite, Turso and memory backends) returns each URL identity
once, as the earliest-seen row, carrying that merged membership:

- `StoryScope{Competitions: ["cfl"]}` returns stories whose URL identity concerns the CFL. The league filter uses
  `EXISTS` over the index, so a story that concerns two requested leagues is returned once.
- `StoryScope{}` is the global scope: every visible story, still once per URL identity.

Quarantined stories are hidden in every scope. Reference catalogs (`conf/leagues.yaml`) are never copied into the
database; the index holds league IDs only.

New writes carry memberships from the start:

- Ingest stores each entry with its source's leagues as hints. A single-league source also makes its league the primary
  competition.
- Grouping merges the memberships of a story's articles.
- A write without a membership keeps the stored one, so a re-ingest or a regroup never erases a backfilled or classified
  league.

## Migration: expand, backfill, validate, cutover

1. **Expand** (automatic). Migration `018_league_memberships.sql` runs when the database is opened by any command. It
   only adds columns, the index tables and indexes, in one transaction. No row is rewritten or deleted. A failure rolls
   back completely and can be retried. A rerun is a no-op.

2. **Backfill.** Review the plan first:

   ```bash
   huddlescope storage memberships plan            # dry run, counts by table/status and reason
   huddlescope storage memberships plan -o json    # every row change
   ```

   The legacy league is the registry default (`default: [nfl]`). Override it with `--league`. A stored story is given
   the legacy league only with **trusted provenance**: its admission record (issue #337) says the gate admitted it
   (`accept_nfl`). Anything else is flagged `review` and gets no league:

   | Reason | Rows |
   |---|---|
   | `admitted_by_gate` | Feed entries the gate admitted → `legacy` |
   | `no_gate_record` | Entries stored before the gate record existed → `review` |
   | `gate_not_admitted` | Rejected or ambiguous entries → `review` |
   | `quarantined` | Entries hidden by reclassification → `review` |
   | `unreadable_record` | `story_data` that cannot be decoded → `review` |
   | `derived_from_members` | Grouped stories whose articles all resolved → the merge of theirs (`legacy`) |
   | `unresolved_members` | Grouped stories with an unresolved article → `review` |
   | `from_source_story` / `no_source_story` | Articles take the result of the entry they were built from, or `review` |
   | `stored_membership` | Rows that already carry a membership → `assigned` |

   Then apply:

   ```bash
   huddlescope storage memberships apply --backup-dir backups/memberships
   ```

   The apply takes the distributed ingest lease (it fails at once if another host holds it), plans
   under the lease, and writes the pre-migration backup `backups/memberships/memberships-<UTC>.json` (mode 0600). The
   backup holds every affected row's previous and new state with a SHA-256 checksum. It is read back and verified
   before the first write. The apply then writes transactions of `--batch-size` rows (default 500), renewing the lease
   before each one. A row is only written while it is still in its planned state, so a concurrent write is never
   overwritten.

   If the apply is interrupted, re-run it: only rows still pending are planned again.

3. **Validate** (the cutover gate):

   ```bash
   huddlescope storage memberships validate        # exit 1 while anything blocks the cutover
   ```

   It reports counts per status and fails on pending rows, feed entries with a URL but no `url_key`, league index rows
   that differ from the stored memberships, orphan index rows, and indexed leagues the registry does not define.
   `review` rows are not a failure. They are deliberately left without a league until reclassification (ML-04) decides.
   At export, a story the admission gate admits (recorded or re-evaluated) whose membership is still empty is published
   under the registry's single default league, the same rule as `admitted_by_gate`. The stored row is not changed. The
   v1 JSON snapshot requires a competition for every story, so without this the export would fail.

4. **Cutover.** Once `validate` passes, league-scoped reads (`ListScoped`) are complete. League-scoped exports (ML-08)
   and cross-competition clustering (ML-06) build on them.

## Competition reclassification of stored memberships (issue #667)

`huddlescope relevance reclassify` re-runs the NFL admission gate only; it
never rewrites memberships. To repair the membership stored with stories that
pre-date a classifier fix — for example college feed items stored as `nfl` by
the bug fixed in #665 — use:

```
huddlescope storage memberships reclassify                    # dry run, lists every planned rematch
huddlescope storage memberships reclassify \
  --source official-baylor-bears \
  --apply --ruleset <rulets-version> --backup-dir backups/memberships
```

The command re-runs the **current competition classifier** over every stored,
assigned story (or the stories of `--source`), offline, from stored metadata
only: title, summary, URL, source ID, stored feed categories and the source's
configured leagues (the stored hints). Each story is planned as `keep`,
`rematch` (membership rewritten: `story_data.competitions` and the league
index), `review` (the current classifier withholds the stored text: the row is
left untouched and reported, never hidden), `no_hints` (legacy row: untouched)
or `unassigned`. It never quarantines.

`--apply` requires `--ruleset` (the competition ruleset version the dry run was
reviewed under) and `--backup-dir`; it holds the ingest lease, writes a verified
backup of every affected row before any mutation, refuses to change more than
`--max-changes` stories and writes in transactions of `--batch-size`. Rows
changed since the plan are left alone. Undo a run with `storage memberships
rollback --backup FILE`, the same path as the backfill above.

## Recovery

- **Undo a backfill:** `huddlescope storage memberships rollback --backup backups/memberships/memberships-<UTC>.json`.
  It holds the lease and restores each row's previous `story_data`, `competitions`, `url_key` and status. A row changed
  after the apply is left alone. A backup whose checksum does not match is refused. The rows return to pending, so the
  backfill can be planned again.
- **Repair the index:** `huddlescope storage memberships reindex` rebuilds `story_competitions` and
  `article_competitions` from the rows. Retention imports do this automatically.
- **Whole-database recovery:** for Turso, take a branch or point-in-time copy before the apply
  (`turso db create <name>-pre-ml02 --from-db <name>`) and restore from it if needed. For a SQLite file, copy the file
  while no runner is active. The expand step is additive, and an older binary ignores the new columns and tables, so
  rolling back the binary does not require a schema rollback.

## Retention and backups

The retention packages (`huddlescope retention export/import`) carry whole `stories` and `articles` rows, so they carry
the memberships, URL keys and statuses. Packages exported before migration 018 import with pending rows. Archiving moves
the same columns into `stories_archive` and `articles_archive`. The index is never packaged: an import rebuilds it from
the restored rows in the same transaction, so a restore round trip keeps filtered reads intact.
