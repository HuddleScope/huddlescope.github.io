# Reclassifying stored stories (issue #337, GATE-04)

Fixing the admission gate (GATE-01 #334, GATE-02 #335) and team attribution
(GATE-03 #336) only changes what new ingests store. Stories the old gate
already stored stay in Turso, so they stay in every projection: homepage,
latest, archive, team/person/tag pages, story pages, clusters and scores.
`huddlescope relevance reclassify` removes them, under operator control.

> **Scope note (issue #667):** this command re-runs the **NFL admission gate**
> and team attribution. It never re-runs the multi-league competition
> classifier and never rewrites stored memberships (`story_data.competitions`
> and the league index). Repairing wrong memberships of already-stored stories
> — for example college feed items stored as NFL by the bug fixed in #665 — is
> the job of `huddlescope storage memberships reclassify`, documented in
> [league-storage.md](league-storage.md). Running this command over a
> multi-league catalogue quarantines every story the NFL gate rejects, which
> includes legitimate college and CFL content: scope it with `--source` or do
> not run it.

## What it does

The command re-runs the **current** NFL admission gate and team attribution
over every stored story (or the stories of `--source`). It is offline. It
reads only stored metadata: title, summary, URL, source ID, and, for stories
ingested after this change, the feed categories stored with them. It never
fetches articles.

Each story gets one action:

| Action | Meaning | Effect of `--apply` |
| --- | --- | --- |
| `keep` | Still admitted; teams unchanged | none |
| `retag` | Still admitted, but the stored teams differ from the current attribution (e.g. a background "former Falcons coach" counted as a Falcons story) | the stored teams are rewritten |
| `quarantine` | Not admitted: `reject_non_nfl`, or `ambiguous` (not decidable from what is stored, including empty metadata: withheld for review, never guessed) | the story is quarantined |
| `already_quarantined` | Hidden by an earlier run | none. A reclassification never lifts a quarantine. |

Notes on each item flag decisions that may need review:

- `no_stored_categories`: the story predates stored evidence, so the feed
  categories the ingest gate saw are not available.
- `unknown_source`: the source is no longer in `conf/sources/`, so the
  strict policy applied (fail closed).
- `missing_metadata`: nothing to classify.

### Quarantine, not deletion

A quarantined story keeps its rows. One row in `admission_quarantine`
(migration 016) records its story key, canonical URL, source, decision, policy,
ruleset version, reason codes, evidence and run ID. Every public read
(`List`/`Count`) excludes a story whose key or canonical URL is quarantined. So
the export rebuilds clusters, scores, team/person/tag associations and story
pages from admitted stories only:

- A cluster made only of quarantined stories disappears, along with its story
  page. Story pages are pruned on the next export.
- A **mixed** cluster keeps its legitimate members. Its score, publishers and
  related entities are recomputed without the contaminated story.
- A team, person or tag page that only quarantined stories referenced is no
  longer generated.

No resurrection:

- Retention imports and legacy replays only `INSERT OR REPLACE` into
  `stories`/`articles`/`story_articles`, and ingest only upserts stories.
  None of them touches `admission_quarantine`.
- A re-ingested copy under a new story key is hidden by the URL match.
- An older site-snapshot artifact must pass the admission re-check before it
  can be restored (see below).

### Evidence for next time

From this change on, ingest stores the gate's decision with every admitted
story, under `admission` in `story_data`. That record holds the ruleset version,
policy, decision, reason codes, and up to 16 feed categories of at most 64
characters each. It never holds article text. Later reclassifications classify
with those categories, as the ingest gate did.

## Runbook

Use the production configuration and the Turso credentials
(`HSC_STORAGE_BACKEND=turso`, `TURSO_DATABASE_URL`, `TURSO_AUTH_TOKEN`) on a
trusted operator host. The memory backend is refused.

### 1. Dry run (no writes)

```bash
huddlescope relevance reclassify --dry-run -o json \
  --check-url https://www.profootballnetwork.com/nba/luka-doncic-lakers-future-fans-react/ \
  --check-url https://www.profootballnetwork.com/nba/lebron-james-2011-finals-fans-react/ \
  --check-url https://www.profootballnetwork.com/wnba/whitlock-stephanie-white-kelsey-mitchell-liberty/ \
  --check-url https://www.profootballnetwork.com/nba/chalamet-starstruck-lebron-james-podcast/ \
  --check-url https://www.nbcsports.com/nfl/profootballtalk/rumor-mill/news/long-expected-mlb-lockout-is-coming-tonight \
  --check-url https://www.nbcsports.com/nfl/profootballtalk/rumor-mill/news/colorado-state-fires-jim-mora-for-cause \
  > reclassify-dry-run.json
```

The report lists:

- `counts` per action.
- Every non-`keep` item, with its source, URL, decision, policy, reason codes,
  evidence and team change.
- `impacted_groups`: the current clusters that lose members. `removed` means
  the cluster is emptied; `shrunk` means a mixed cluster keeps its other
  members.
- `impacted_teams`: stories leaving or joining each team page.
- `url_checks`: `not_stored`, `visible`, `will_be_quarantined` or
  `already_quarantined` for each `--check-url`.

Use `--source pfn --source pft-nbc` to scope a run, and `--since 336h` to
bound it to stories published in the last two weeks (stories without a stored
publication time are always included). Every `retag` item lists, in
`team_roles`, each team it drops or adds with the role and reason the current
attribution gives it (for example `cincinnati-bengals removed:
contextual_opponent (opponent)`). `--only retag` (or `--only quarantine`) writes only that action. The other
is still planned and reported, as `deferred`, but never written. To
recompute evidence and team links after
an evidence or attribution change, see
[evidence-recompute.md](evidence-recompute.md).

Review every `quarantine` item, especially `ambiguous` ones with
`no_stored_categories`. A legitimate story the gate can no longer decide from
stored metadata is withheld, not guessed. If one must stay visible, fix the
ruleset (a reviewed `conf/nfl_relevance.yaml` change) and dry-run again.

### 2. Apply

```bash
huddlescope relevance reclassify --apply \
  --ruleset "$(jq -r .ruleset_version reclassify-dry-run.json)" \
  --backup-dir /var/backups/huddlescope/reclassify \
  --check-url ...the same URLs... --require-clean-urls
```

- `--ruleset` must equal the loaded ruleset version, so an apply never runs
  under rules other than the ones the dry run was reviewed under.
- The **distributed ingest lease** (the same key as ingest, issue #160) is
  held for the whole apply and renewed before every batch. If another host
  holds it, nothing is written; retry later. Retention does not take the lease:
  avoid running `retention apply` at the same time (an archived row is simply
  skipped).
- The plan is bounded by `--max-changes` (default 200). Above the bound the
  command exits 3 and writes nothing.
- A **backup** (`<backup-dir>/<run-id>.json`, mode 0600) is written and
  synced before any mutation. It holds the run ID, the quarantine entries,
  the team rewrites and the verbatim prior `story_data` of every affected
  story. If it cannot be written, nothing is written to the database.
- Writes go in transactions of `--batch-size` stories (default 25). A team
  rewrite applies only while the stored teams still equal what the plan saw.
- Re-running is idempotent: finished work is skipped, so a run interrupted
  between batches is resumed by running it again.
- `--require-clean-urls` exits 1 if a checked URL is still visible afterwards.

### 3. Republish

Dispatch the normal publication. There is still exactly one deploy path
(`publish-site.yml`):

```bash
gh workflow run publish-site.yml --ref main -f publish=true
```

The export builds a new snapshot without the quarantined stories. The
publish gate compares it with the deploy binding by freshness, so a newer,
smaller snapshot is a normal `allow`; an intentional removal is never treated
as an invalid export. A failed export or Hugo build never reaches deploy, and
the last-known-good site stays live.

Since SNAP-08 the gate no longer denies a **zero-story** candidate over a
populated deployment (zero-over-N). Check the story count in the export
summary before dispatching if a reclassify removed a large share of the
catalogue (see [Publication safety contract](ops-runbook.md#publication-safety-contract)).

### 4. Verify the live site

The story pages outlive their homepage slot, so also check the sitemap and
story pages by slug; see
[admission-diagnostics.md](admission-diagnostics.md#verify-the-six-reported-urls-on-the-live-site).

For each reported URL, check that it is absent from the homepage, `/latest/`,
the archive, team pages (`/teams/atlanta-falcons/` for the Jim Mora story),
person and tag pages, and story details. Check that the previously valid NFL
stories in the impacted mixed clusters are still present:

```bash
for u in $(jq -r '.url_checks[].url' reclassify-dry-run.json); do
  curl -fsSL https://huddlescope.github.io/ | grep -F "$u" && echo "STILL LIVE: $u"
  curl -fsSL https://huddlescope.github.io/teams/atlanta-falcons/ | grep -F "$u" && echo "STILL ON FALCONS: $u"
done
```

### Rollback

```bash
huddlescope relevance reclassify rollback --backup /var/backups/huddlescope/reclassify/<run-id>.json --dry-run
huddlescope relevance reclassify rollback --backup /var/backups/huddlescope/reclassify/<run-id>.json
```

Rollback holds the ingest lease. It lifts only the quarantines that run wrote
and restores the previous teams of the stories it retagged, only where the
stored teams are still the ones the run wrote. It is idempotent. Then republish
as in step 3.

## Restoring an older site snapshot

The manual recovery path (`publish-site.yml` with `snapshot_digest`) fetches
the pinned v1 JSON snapshot artifact and runs:

```bash
huddlescope snapshot validate <artifact.tar.gz>
```

before re-projecting it (fail closed: schema, whitelist, checksums). The
re-projection renders the committed state with the site revision's conf
(scoring engine, competition registry, source registry), so a recovered
generation is rendered with today's site revision rules while its committed
content stays untouched. To restore content taken before a remediation, pin
the digest of a generation committed after it instead — recovery never revives
quarantined or superseded content automatically.

## Disaster recovery

`admission_quarantine` is part of the Turso database. If the database is ever
rebuilt from retention packages, packages taken before a remediation carry the
quarantined stories, but the rebuilt database has no quarantine rows. Run a
dry run and an apply (steps 1–2) before the first export from a rebuilt
database.
