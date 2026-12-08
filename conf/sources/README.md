# conf/sources/ — feed sources by league

Every `*.yaml` file in this directory is loaded by `internal/config`
(issue #400). Each file may contain the global `health:` block (only one file
may define it) and/or a `sources:` list; the sources of every file are merged
into one registry. Duplicate source `id`s and duplicate endpoints are rejected
across files, not just within one file.

Files:

| File | Contents |
| --- | --- |
| `health.yaml` | Global `health:` policy block (window, backoff, quiet) |
| `nfl.yaml` | NFL sources, including mixed nfl+ncaa endpoints registered once (issue #310) |
| `cfl.yaml` | CFL sources (`leagues: [cfl]`, issue #314) |
| `ncaa.yaml` | NCAA Division I FBS and FCS sources (issues #315, #316) |
| `ufl.yaml` | UFL sources (`leagues: [ufl]`, issue #392) |

The loader also accepts a single file path (the legacy `conf/sources.yaml`
layout) via `HSC_SOURCES_FILE` / `--sources-file`; the default is this
directory.

## Field descriptions

Field descriptions:
- `id`: Unique identifier for the source (snake_case, e.g., espn-nfl)
- `name`: Display name for the source
- `url`: Full RSS/Atom feed URL (must start with http:// or https://)
- `category`: Type of source (draft, national, aggregator, all-sports, team-official)
- `enabled`: true to poll this source, false to skip
- `verification`: How the feed was verified (directory_listed, confirmed_xml, etc.).
  It records access only: valid RSS is not proof of NFL-only
  content, and it never decides what is admitted.
  Disabled feeds record why: retired (URL gone, no official
  replacement) or restricted (the publisher refuses or forbids
  automated access; never worked around). See
  docs/feed-access-audit.md and docs/feed-recovery.md.
- `admission`: REQUIRED content admission policy (issue #334). Every entry of
  every source is classified by the NFL relevance gate
  (conf/nfl_relevance.yaml) before it is stored; the policy
  says what the classification means for this source:
  - strict: only entries classified accept_nfl are
    admitted. Use it for any mixed-content,
    general, all-sports or uncertain feed.
  - nfl_dedicated: the publisher scopes the feed to the NFL
    (an NFL section feed or NFL-only site):
    entries are admitted unless they carry
    explicit evidence of another sport or
    competition (negative-content check).
  - team_dedicated: same as nfl_dedicated for one team's feed
    (requires team).
  category all-sports and verification requires_nfl_filter
  allow only strict. A missing or invalid value fails
  configuration loading; sources from HSC_SOURCES and entries of
  unknown sources are classified strictly.
- `admission_reason`: why a dedicated feed is trusted (required for
  nfl_dedicated and team_dedicated). See
  docs/nfl-admission-policy.md.
- `publication`: Reader-facing publisher label shown on cards and story pages
  (optional, defaults to name). Use the brand readers know
  ("NFL.com", "Las Vegas Raiders"), never a slug or feed suffix.
  It is also the publisher identity of the source directory
  (docs/source-directory.md): feeds with exactly the same
  publication are grouped under one publisher, so spell one
  outlet the same way in every file.
- `priority`: Lower number polled first (default: 0)
- `team`: team of a team-specific feed (optional): abbreviation, slug or
  team ID from conf/teams.yaml, among the teams of the source's leagues
- `language`: BCP-47 language tag, e.g. en, en-CA, fr-CA (default: en)
- `timeout`: HTTP timeout in seconds (default: 0 = global default)
- `license`: License or acceptable-use notes (default: "")
- `acceptable_use`: allowed, restricted, or unknown (default: unknown)
- `backoff`: optional per-source override of the health backoff
  (after / base / max; after: 0 disables backoff for the source)
- `poll_interval`: minimum time between two fetches of the source, e.g. 1h
  (optional, max 12h; default: fetched on every ingest run). A
  source that is not due yet is skipped, never counted as failing.
- `max_entries`: keep at most this many items per fetch, newest first
  (optional; default: every item). Bounds broad feeds that serve
  hundreds of items.
- `http`: optional request profile overrides with only two keys, user_agent
  and accept (issue #328). Each value falls back to HSC_USER_AGENT /
  HSC_FEED_ACCEPT and then to the built-in honest HuddleScope
  identity and RSS/Atom Accept. Set one only for a requirement the
  publisher documents (see docs/feed-access-audit.md). Never use a
  browser identity; other headers are rejected.
- `images`: optional article image policy (issue #320). Absent means
  status unknown: no image of the source is used and no extra
  request is made. A public image URL or Open Graph tag is not
  permission; status allowed needs documented evidence:
  - status: unknown | denied | allowed
  - evidence: where the publisher permits (or forbids) reuse
  - attribution: the credit the publisher requires
  - allowed_hosts: image hosts (exact or .suffix)
  - transformations: [resize, crop, format] (empty = unchanged)
  - description_images: also accept the description's <img>
  - page_metadata / article_hosts / page_metadata_limit: opt-in,
    bounded og:image lookups on the exact article page
  See docs/image-policy.md (rules and coverage evidence).
- `logo`: optional publisher-logo policy (issue #407), separate from
  `images`. Absent means status unknown: the feed's RSS channel image
  or Atom logo/icon is not recorded. A logo in a public feed is not
  permission:
  - status: unknown | denied | allowed
  - evidence: where the publisher permits use of its logo
  - allowed_hosts: logo hosts (exact or .suffix)
  - delivery: none (metadata only, default) | remote (embed the
    publisher's URL; readers' browsers contact the publisher)
  See docs/publisher-logos.md.
- `leagues`: optional competitions the source may cover (issue #306): IDs
  of conf/leagues.yaml, leagues or groupings (ncaa = every NCAA
  league). Omitted = the registry's `default` (nfl). They are
  hints for classification, never a classification. A source
  whose leagues are all disabled is not polled (it stays listed
  by `ingest sources` and `config check`). See docs/leagues.md.
- `scope`: dedicated or mixed (issue #310). dedicated = the publisher scopes
  the endpoint to exactly one competition (one entry in
  `leagues:`, a league or a grouping); mixed = the endpoint
  carries several competitions or sports, each entry is
  classified on its own. Omitted = dedicated for a dedicated
  admission, else mixed. mixed contradicts a dedicated admission;
  dedicated is rejected for category all-sports or verification
  requires_nfl_filter.
- `league_priority`: optional polling priority per league or grouping of
  the source (issue #310), e.g. {nfl: 1, cfl: 5}. Used instead of
  `priority` when that league is polled; keys must be leagues the
  source covers.

## Registration rules (issue #310, checked by `huddlescope config check`)

- Every endpoint is registered ONCE. A publisher endpoint that covers
  several leagues is one source listing all of them (polled once per
  run), never one copy per league. Duplicate URLs (after normalizing
  scheme/host case, default ports, trailing slashes and fragments) fail
  configuration loading.
- Unknown competitions in `leagues:` / `league_priority:`, an unknown or
  ambiguous `team:` (abbreviation, slug or team ID of a team of the
  source's leagues) and a malformed `language:` are rejected.
- Every source goes through the same fetch loop: a new competition is
  configuration, never a new fetch implementation. Onboarding checklist:
  docs/source-onboarding.md.

Mixed-sport (all-sports) sources are NOT NFL-only feeds. They carry
`category: all-sports`, `verification: requires_nfl_filter` and
`admission: strict`, so only entries the deterministic NFL relevance gate
(conf/nfl_relevance.yaml) accepts are stored or exported; rejected and
ambiguous entries are only counted. Enable them one at a time as described in
docs/nfl-relevance-rollout.md, and roll back by setting enabled: false
(never delete an entry or change its id).
