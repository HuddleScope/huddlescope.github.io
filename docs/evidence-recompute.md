# Recomputing evidence and team associations (issue #343, EVID-04)

EVID-01..03 (#340, #341, #342) changed how story evidence and story teams
are derived. Stories published before those fixes keep their old labels and
team links until they are recomputed. This runbook covers how to correct them
without waiting for old news to expire and without deleting valid NFL
articles.

## Inventory: what is stored, what is derived

| Data | Where | Persisted or derived | How EVID-04 corrects it |
| --- | --- | --- | --- |
| Articles (title, summary, byline, URL, source) | Turso `stories`, `articles`, `story_articles` | persisted, canonical | never rewritten |
| Admission decision and feed categories | `story_data.admission` | persisted at ingest | `relevance reclassify` ([reclassify.md](reclassify.md)) |
| Story teams | `story_data.teams`, `articles.entities` | persisted, **derived** from the text by the attribution at ingest | ingest now replaces them; `relevance reclassify --apply` rewrites stale ones |
| Team role (subject, opponent, comparison, background) | none | derived on every export (`ResolveArticleTeams`, `GroupTeams`) | re-export |
| Article and story evidence (state, reasons, claims, origins) | none | derived on every export (`group_evidence.go`) | re-export |
| Story clusters and editorial corrections | clusters: none; correction rules: Turso | clusters are derived; correction rules are persisted editorial input | re-export (rules are applied unchanged) |
| Scores and ranking | none | derived on every export | re-export |
| `homepage.json`, story pages, team, person and tag listings | Pages deployment, v1 snapshot artifacts in GHCR | derived on every export | re-export and publish |
| Deploy binding (last-known-good) | GHCR snapshot package | persisted by the deploy job only | unchanged; the publish gate compares against it |
| Quarantine | Turso `admission_quarantine` | persisted | unchanged; a recompute never lifts one |

Evidence is not persisted, so it needs **no migration**: the next export
recomputes it for every stored story from the stored metadata with the
current `conf/evidence.yaml`. Stored team links are the only derived data
that outlives a rule change. Before #343, every upsert unioned the stored
teams with the new attribution, so a team an older ruleset attached (the
Bengals on the Tyler Shough injury) was never removed. Now an ingest that
attributes a story replaces its stored teams with the current attribution,
and `relevance reclassify` rewrites the stories nobody re-ingests. The export
already drops a stored team that the current rules name only as context.
Rewriting the stored team links keeps the database, reclassification reports
and any later consumer consistent with what the site shows.

Nothing in this procedure fetches an article. Everything is computed from
stored metadata: headline, summary, byline, URL, source and stored feed
categories.

## Procedure

Run steps 1 and 2 on a trusted operator host with the production
configuration and Turso credentials, as for [reclassify.md](reclassify.md).

### 1. Dry run of the stored team links (no writes)

```bash
huddlescope relevance reclassify --dry-run --since 336h -o json > recompute-dry-run.json
jq '.counts, [.items[] | select(.action == "retag") | {url, teams_before, teams_after, team_roles}]' recompute-dry-run.json
```

`--since` bounds the run to stories published within the window, plus
stories with no stored publication time, because their age is unknown.
Leave it out to audit every stored story. Each `retag` item lists, in
`team_roles`, every team dropped or added, its role (`opponent`,
`comparison`, `background`, `primary`, `secondary`) and the reason
(`contextual_opponent`, `comparison_mention`, `background_mention`,
`not_mentioned`, …). The report also lists `quarantine` items: stories the
current gate no longer admits.

Recomputing team links does not require quarantining anything. Legacy rows
without a stored admission record (`no_stored_categories`) that the gate
cannot admit are already withheld by every export. Quarantining them only
makes that permanent: a later reclassification never lifts a quarantine,
only a rollback does. Some of those rows are valid NFL news the gate cannot
decide from legacy metadata, for example a practice-squad signing whose title
was stored lower-case. So apply team links with `--only retag`. Treat
quarantine as a separate decision: review every item as in reclassify.md
before an `--only quarantine` run.

### 2. Apply (lease, backup, transactions)

```bash
huddlescope relevance reclassify --apply --only retag --since 336h \
  --max-changes <planned retags, rounded up> \
  --ruleset "$(jq -r .ruleset_version recompute-dry-run.json)" \
  --backup-dir /var/backups/huddlescope/reclassify
```

The apply holds the distributed ingest lease, writes a backup of every
affected row before the first write, refuses more than `--max-changes`
changes and writes in transactions of `--batch-size` stories. A team rewrite
applies only while the stored teams still equal what the plan saw. Run it
again to confirm idempotency: the second run reports `retag 0` and writes
neither a backup nor a row. With `--only retag`, `--max-changes` counts only
the retags. The planned quarantines are reported as `deferred` and never
written. No manual Turso edit is ever needed.

### 3. Audit the recomputed export before publishing (read-only)

Get the deployed snapshot: the v1 artifact named by the deploy binding,
re-projected into a baseline `homepage.json`. This needs no database.

```bash
DIGEST=$(huddlescope snapshot binding get | jq -r .snapshotDigest)
huddlescope snapshot fetch "$DIGEST" --output baseline.tar.gz
huddlescope snapshot project baseline.tar.gz --data-dir baseline/
```

Export a candidate into a scratch directory, never into the committed
`web/` tree, and compare:

```bash
huddlescope export run --data-dir candidate/data
huddlescope export audit \
  --baseline baseline/homepage.json \
  --candidate candidate/data/homepage.json \
  --since 336h \
  --check-url https://www.cbssports.com/nfl/news/breaking-saints-qb-tyler-shough-out-indefinitely-due-to-ac-joint-injury/ \
  --expect-evidence reported,corroborated,confirmed --expect-teams new-orleans-saints
```

The audit reads two documents and writes nothing. It reports:

- per story on both sides: the old and new evidence state and teams, the
  source IDs and the article URLs (`changes`), and a count per transition
  (`evidence_transitions`, e.g. `unverified->reported`);
- story clusters that split or merge (`cluster_changes`), and stories that
  disappear or appear (`removed`, `added`);
- every candidate homepage story whose story page (carried in the snapshot
  since SNAP-07) is missing or disagrees on teams (the team listings) or evidence
  (`page_mismatches`);
- for each side of a story, its members (source IDs and article URLs), score,
  evidence reasons, claims and distinct reports and origins; the `review`
  counts (rumor labels and team links removed or added, merges, splits); and
  the candidate stories still labelled unverified (`unverified`), to review
  for false rumor labels (EVID-05, #344). `--limit N` bounds every list; the
  counts cover every story. See [evidence-golden.md](evidence-golden.md) for
  a reviewed production sample.

It exits 1 on a page mismatch, or when a `--check-url` story is missing from
the candidate or fails `--expect-evidence` or `--expect-teams`. Baselines
from before EVID-01 decode leniently: legacy integer evidence levels and
missing evidence fields are accepted, so any deployed snapshot can be
audited.

`removed` is expected for stories that aged out of the export window or were
quarantined in step 2. Check that every removed story is one of those, and
that unrelated NFL stories appear as `unchanged`.

### 4. Republish through the single production workflow

```bash
gh workflow run publish-site.yml --ref main -f publish=true
```

There is no other publication path: no data commits, no second pipeline.
The workflow exports from Turso into a v1 snapshot, publishes it to GHCR,
runs the publish gate against the deploy binding, builds Hugo from the
snapshot, verifies the HTML and only then deploys. Homepage, story pages and team, person and tag
listings come from the same export, so they change together.

### 5. Verify the live site

The Shough story should show the quiet *Reported* note, or *Corroborated* or
*Confirmed* if later reports support it, never *Unverified*. It should be
listed on the Saints page and absent from the Bengals and Packers pages:

```bash
curl -fsSL https://huddlescope.github.io/nfl/teams/new-orleans-saints/ | grep -c 'Tyler Shough out indefinitely'
for t in cincinnati-bengals green-bay-packers; do
  curl -fsSL "https://huddlescope.github.io/nfl/teams/$t/" | grep -q 'Tyler Shough out indefinitely' && echo "STILL ON $t"
done
```

If the article has expired from the export window, the exact-fixture test
`TestRecompute_ShoughEndToEnd` (`internal/application/recompute_test.go`)
pins the same outcome: dry run without writes, idempotent apply, unrelated
stories intact, a claim-supported label and the Saints as the only team on
the homepage, the story page and the team listings.

## Site rendering

One partial (`web/layouts/partials/evidence-badge.html`) renders the evidence
state on the homepage card, the story page and every archive, team, person
and topic listing:

| State | Shown |
| --- | --- |
| `unverified` | cautionary *Unverified* badge and the rumor disclaimer (homepage card) |
| `reported` | quiet *Reported* note |
| `corroborated` | quiet *Corroborated* note |
| `confirmed` | quiet *Confirmed* note |
| `unknown` | nothing: missing evidence is not a rumor |

## Safety and rollback

- **A failed recompute or export never overwrites the live site.** The export,
  package validation, publish gate (zero-over-N and superseded-revision
  denials), Hugo build and HTML verification all run before the deploy job.
  Any failure stops the run and the last-known-good deployment stays live.
- **Team rewrites:** `huddlescope relevance reclassify rollback --backup
  <backup-dir>/<run-id>.json` (`--dry-run` first) restores the previous teams
  where the stored teams are still the ones the run wrote, then republish
  (step 4).
- **A deployed site that must be reverted:** redeploy the previous
  committed snapshot with `gh workflow run publish-site.yml --ref main -f
  publish=true -f snapshot_digest=sha256:<digest>` (see
  [ops-runbook.md](ops-runbook.md)). The consumer path re-validates the pinned
  artifact (`snapshot validate`, fail closed) and re-projects it with the
  current conf, so quarantined content committed after that generation never
  reappears.
- **Rules:** evidence and team roles are derived, so reverting the
  `conf/evidence.yaml` or `conf/teams.yaml` change and republishing restores
  the previous labels. No database change is involved.
