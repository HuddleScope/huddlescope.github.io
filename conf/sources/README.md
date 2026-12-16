# conf/sources/ — feed sources by league

Every `*.yaml` file in this directory is loaded by `internal/config`
(issue #400) and merged into one registry. Each file may contain a `sources:`
list, and one file (only one) holds the global `health:` block. Duplicate
source `id`s and duplicate endpoints are rejected across files.

How to add a feed step by step: [docs/source-onboarding.md](../../docs/source-onboarding.md).

## Contents

- [Files](#files)
- [Field reference](#field-reference)
- [Registration rules](#registration-rules)
- [Mixed-sport sources](#mixed-sport-sources)

## Files

| File | Contents |
| --- | --- |
| `health.yaml` | Global `health:` policy block (window, backoff, quiet) |
| `nfl.yaml` | NFL sources, including mixed NFL + NCAA endpoints registered once (issue #310) |
| `cfl.yaml` | CFL sources (`leagues: [cfl]`, issue #314) |
| `ncaa.yaml` | NCAA Division I FBS and FCS sources (issues #315, #316) |
| `ufl.yaml` | UFL sources (`leagues: [ufl]`, issue #392) |

The loader also accepts a single file (the legacy `conf/sources.yaml`
layout) through `HSC_SOURCES_FILE` or `--sources-file`. The default is this
directory.

## Field reference

### Identity

| Field | Required | Meaning |
|-------|----------|---------|
| `id` | yes | Unique, stable identifier (`snake_case`, e.g. `espn-nfl`). Never change it |
| `name` | yes | Display name of the source |
| `url` | yes | Full RSS/Atom URL (`http://` or `https://`) |
| `publication` | | Reader-facing publisher label on cards and story pages (default: `name`). Use the brand readers know ("NFL.com", "Las Vegas Raiders"), never a slug. Feeds with the same `publication` are grouped as one publisher in the [source directory](../../docs/source-directory.md), so spell an outlet the same way in every file |
| `language` | | BCP-47 tag, e.g. `en`, `en-CA`, `fr-CA` (default `en`) |
| `license` | | License or acceptable-use notes |
| `acceptable_use` | | `allowed`, `restricted` or `unknown` (default) |

### Access and admission

| Field | Required | Meaning |
|-------|----------|---------|
| `enabled` | | `true` to poll, `false` to skip without deleting |
| `category` | | `draft`, `national`, `aggregator`, `all-sports`, `team-official` |
| `verification` | | How the feed was verified (`directory_listed`, `confirmed_xml`, `requires_nfl_filter`, ...). It records **access only**: valid RSS is not proof of NFL-only content, and it never decides what is admitted. Disabled feeds record why: *retired* (URL gone) or *restricted* (the publisher refuses automated access; never worked around). See [feed-access-audit](../../docs/feed-access-audit.md) and [feed-recovery](../../docs/feed-recovery.md) |
| `admission` | **yes** | Content admission policy (issue #334), below |
| `admission_reason` | for dedicated | Why a dedicated feed is trusted ([nfl-admission-policy](../../docs/nfl-admission-policy.md)) |

Every entry of every source is classified by the NFL relevance gate
(`conf/nfl_relevance.yaml`) before it is stored. `admission` says what that
classification means for the source:

| Value | Admits | Use for |
|-------|--------|---------|
| `strict` | Only entries classified `accept_nfl` | Any mixed-content, general, all-sports or uncertain feed |
| `nfl_dedicated` | Everything except entries with explicit evidence of another sport or competition | A feed the publisher scopes to the NFL (an NFL section or NFL-only site) |
| `team_dedicated` | Same as `nfl_dedicated` | One team's feed (requires `team`) |

`category: all-sports` and `verification: requires_nfl_filter` allow only
`strict`. A missing or invalid value fails configuration loading. Sources
from `HSC_SOURCES` and entries of unknown sources are classified strictly.

### Leagues and teams

| Field | Meaning |
|-------|---------|
| `leagues` | Competitions the source may cover (issue #306): league or grouping IDs of `conf/leagues.yaml` (`ncaa` = every NCAA league). Omitted = the registry default (`nfl`). They are hints for classification, never a classification. A source whose leagues are all disabled is not polled (it stays listed by `ingest sources` and `config check`). See [leagues](../../docs/leagues.md) |
| `scope` | `dedicated` (exactly one competition in `leagues`) or `mixed` (several competitions or sports; each entry is classified on its own). Omitted = `dedicated` for a dedicated admission, else `mixed`. `mixed` contradicts a dedicated admission; `dedicated` is rejected for `all-sports` or `requires_nfl_filter` |
| `team` | Team of a team feed: abbreviation, slug or team ID from `conf/teams.yaml`, among the teams of the source's leagues |

### Polling

| Field | Meaning |
|-------|---------|
| `priority` | Lower is polled first (default 0; ties by ID) |
| `league_priority` | Per-league priority, e.g. `{nfl: 1, cfl: 5}`, used instead of `priority` when that league is polled. Keys must be leagues the source covers |
| `poll_interval` | Minimum time between two fetches, e.g. `1h` (max `12h`; default: every run). A source not due is skipped, never counted as failing |

Fetches run through a bounded pool sized by `HSC_FETCH_CONCURRENCY`
(default 4, issue #581). The pool is global to the run, not per file, and
the per-host rate limiter still spaces requests to the same publisher.
| `max_entries` | Keep at most this many items per fetch, newest first (default: all). Bounds broad feeds |
| `timeout` | HTTP timeout in seconds (0 = global default) |
| `backoff` | Per-source override of the health backoff (`after`, `base`, `max`; `after: 0` disables it) |
| `http` | Request profile overrides, only `user_agent` and `accept` (issue #328). Each falls back to `HSC_USER_AGENT` / `HSC_FEED_ACCEPT`, then to the built-in honest identity. Set one only for a requirement the publisher documents ([feed-access-audit](../../docs/feed-access-audit.md)). Never a browser identity; other headers are rejected. See [Feed request profiles](../../README.md#feed-request-profiles) |

### Images and logos

Both are optional, and both default to `status: unknown`, which means nothing
is used and no extra request is made. A public image, Open Graph tag or feed
logo is **not** permission: `allowed` needs documented evidence.

**`images`** (issue #320, [image-policy](../../docs/image-policy.md)):

| Key | Meaning |
|-----|---------|
| `status` | `unknown`, `denied` or `allowed` |
| `evidence` | Where the publisher permits (or forbids) reuse |
| `attribution` | The credit the publisher requires |
| `allowed_hosts` | Image hosts (exact or `.suffix`) |
| `transformations` | `[resize, crop, format]` (empty = unchanged) |
| `description_images` | Also accept the description's `<img>` |
| `page_metadata`, `article_hosts`, `page_metadata_limit` | Opt-in, bounded `og:image` lookups on the exact article page |

**`logo`** (issue #407, [publisher-logos](../../docs/publisher-logos.md)),
separate from `images`:

| Key | Meaning |
|-----|---------|
| `status` | `unknown`, `denied` or `allowed` |
| `evidence` | Where the publisher permits use of its logo |
| `allowed_hosts` | Logo hosts (exact or `.suffix`) |
| `delivery` | `none` (metadata only, default) or `remote` (embed the publisher's URL; readers' browsers contact the publisher) |

## Registration rules

Issue #310, checked by `huddlescope config check`:

- **Every endpoint is registered once.** An endpoint that covers several
  leagues is one source listing all of them (polled once per run), never one
  copy per league. Duplicate URLs (after normalizing scheme/host case,
  default ports, trailing slashes and fragments) fail configuration loading.
- Unknown competitions in `leagues` / `league_priority`, an unknown or
  ambiguous `team`, and a malformed `language` are rejected.
- Every source goes through the same fetch loop. A new competition is
  configuration, never a new fetch implementation.
- The fetch loop runs several sources at a time (`HSC_FETCH_CONCURRENCY`,
  default 4), but **per-host rate limiting is unchanged**: feeds sharing a
  host are still spaced by the configured minimum interval, so adding a feed
  to a busy publisher slows that publisher's own feeds down rather than
  speeding the run up. Measure before adding a 30th feed to one host
  (issue #581).

## Mixed-sport sources

Mixed-sport (all-sports) sources are **not** NFL-only feeds. They carry
`category: all-sports`, `verification: requires_nfl_filter` and
`admission: strict`, so only entries the NFL relevance gate accepts are
stored or exported; rejected and ambiguous entries are only counted.

Enable them one at a time as described in
[nfl-relevance-rollout](../../docs/nfl-relevance-rollout.md). Roll back by
setting `enabled: false`; never delete an entry or change its `id`.
