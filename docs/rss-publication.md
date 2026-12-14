# Site RSS publication (RSS-OUT-01…05, issues #439–#445)

HuddleScope publishes its own RSS 2.0 feeds next to the HTML site. Every
feed is derived from the same build that produces the HTML — one snapshot
in, feeds and pages out — with no extra deployment step, no Turso access
and no external service involved.

## Contents

- [Routes](#routes)
- [Item selection, ordering and identity](#item-selection-ordering-and-identity)
- [Validation in CI (RSS-OUT-05, issue #445)](#validation-in-ci-rss-out-05-issue-445)
- [Performance baseline and budgets](#performance-baseline-and-budgets)
- [Retention](#retention)
- [Troubleshooting](#troubleshooting)

## Routes

A feed exists exactly where the site represents a coverage scope, and the
Hugo output-format registry (`web/hugo.toml` `[outputs]` plus the per-page
`outputs` set by the content adapters) is the single source of truth. The
registry drives:

- the `index.xml` outputs themselves (`layouts/home.rss.xml`,
  `layouts/_default/list.rss.xml`),
- the `<link rel="alternate" type="application/rss+xml">` autodiscovery
  tags (`layouts/partials/head.html`) — one per page, absolute, only on
  pages that own a feed,
- the coverage-page "RSS feed" links (`layouts/partials/rss-link.html`),
- the browsable subscription directory at `/rss/`
  (`layouts/rss/list.html`), built from the rendered pages themselves.

Current routes (issues #441–#444, narrowed by #506): the home page (the
general feed), each competition overview, each conference page, each
division (RSS-only pages under `<conference>/divisions/<id>/` whose channel
link is the division's anchor on its conference page) and each team term
page. Nothing else publishes a feed: not the story archives (`/stories/`
repeated the general feed and `<league>/stories/` the league feed), not
person or topic term pages (removed in #506: about 1,800 feeds nobody
subscribed to), not directory pages (taxonomy and team/conference
indexes), single story pages, paginated archive pages or suppressed
competitions. A directory link to a missing feed is a bug, never a
zero-item feed.

## Item selection, ordering and identity

Item selection lives in `web/layouts/partials/rss/select.html` and mirrors
the HTML listings: a feed never carries a story its scope pages do not
list, and never misses one they do.

- **Universe**: generated story pages of the `stories` section. Static
  pages, section indexes and term directories are never items. A story
  the projection carries on more than one page is one item — the last
  projection entry owns the identity, the content adapter's slug rule —
  and the dedup runs before the cap, so a duplicated identity never
  consumes two slots (issue #511).
- **Order**: newest valid *last* publication first, ties broken by the
  stable story ID ascending, so a metadata update never reorders or
  renames an item.
- **Cap**: `[services.rss] limit = 50` — every feed carries at most the 50
  most recent entries. Oldest stories fall out of capped feeds but stay on
  their HTML pages (archive pagination).
- **GUIDs**: the stable story ID (`storyID` front matter, slug fallback),
  emitted as `<guid isPermaLink="false">`. A GUID is never a URL: the
  canonical route can move without breaking readers, and the same story
  keeps one identity across merges, corrections and title changes.
- **Links** (issue #511): the item link is the story identity in URL
  form, decided by the number of distinct public publishers. One
  publisher links the representative original article directly — the
  earliest publication, ties on the smallest URL, the domain's
  `pickRepresentative` rule — even when that outlet has several
  articles; two or more link the HuddleScope story page with the full
  Coverage. A legacy single-source page links its source URL. A story
  without a public http(s) article is never an item. The link never
  feeds the GUID: an outlet joining or leaving a story changes the link
  but not the identity.
- **Dates**: `pubDate` is the first valid publication (never an update).
  A stamp more than 24 h ahead of the snapshot clock (the ingestion
  futureSkew window) is *withheld*, never fabricated: an item without a
  valid first publication simply has no `pubDate` and sorts last. Feeds
  are built at build time from committed snapshot data, so the feed clock
  is the data clock — a slow clock can never hide a story as "future".
- **Determinism**: the same snapshot always publishes byte-identical
  feeds (asserted in `scripts/site-test.sh` and
  `scripts/site-build-test.sh`).

## Validation in CI (RSS-OUT-05, issue #445)

`scripts/rss-validate.py` (Python stdlib only, offline) validates a built
site's feeds with a real XML parser:

```bash
python3 scripts/rss-validate.py check      web/public   # RSS 2.0 contract
python3 scripts/rss-validate.py membership web/public   # feed == HTML coverage
python3 scripts/rss-validate.py report     web/public   # JSON performance report
```

- `check` — root/channel structure, required fields, absolute channel and
  item URLs, the `atom:link rel="self"` URL, RFC 822 dates, the item cap,
  exactly one unique non-URL `isPermaLink="false"` GUID per item, item
  links (story pages that resolve to rendered pages; original articles
  for single-publisher stories), UTF-8.
- `membership` — derives the eligible coverage set from the rendered HTML
  (story-page entity chips, team-page facts, conference division sections)
  and compares it to every feed, joined on the stable GUID (a
  single-publisher item's link is an article URL with no story slug in
  it). Capped feeds must stay inside their coverage set with withheld
  items last.
- `report` — prints `{"feeds", "total_bytes", "max_bytes", "largest",
  "limit"}` as JSON.

`scripts/site-test.sh` runs all three against the fixture builds (plus the
subpath build for `check`), exercises eight intentionally-corrupted feeds
that must fail (`check`), and builds a variant snapshot whose 50-item cap,
future-dated story, ancient story, duplicate titles and malicious
characters must all behave. `scripts/site-build-test.sh` asserts
consecutive builds leave no stale feed content. `scripts/live-smoke.sh`
adds a bounded post-deploy check: `/index.xml` and the first league,
conference, division and team feed listed by the deployed `/rss/`
directory (issues #481, #506) are served and parse as RSS 2.0 with one channel,
an absolute link and unique GUIDs (its offline tests in
`scripts/live-smoke-test.sh`).

## Performance baseline and budgets

Publication cost is measured with the `report` command — no separate
build, no external service:

```bash
python3 scripts/rss-validate.py report <public-dir>
```

Fixture budgets (CI-enforced in `scripts/site-test.sh`, tunable via
`RSS445_MAX_BYTES` / `RSS445_TOTAL_BYTES`):

| Budget | Default |
| --- | --- |
| Largest single feed | 64 KiB (`RSS445_MAX_BYTES`) |
| All feeds combined | 1 MiB (`RSS445_TOTAL_BYTES`) |

For a real publication, re-measure against the deployed build and keep the
numbers in this section as the baseline. The structural driver is the item
cap: feed size grows with the number of scopes × 50 items, not with the
number of stories, so the total stays linear in the scope count even as
coverage grows.

### Build cost (issue #481)

The site publishes one feed per scope — before issue #506 that included
every person and topic term, about 1,800 feeds for a ~7k-story snapshot;
now ~360 — so `rss/select.html` runs once per feed and must never redo
whole-universe work there. RSS-OUT-01 did: every feed
rebuilt the story universe, a permalink map (one `merge`, i.e. a full dict
copy, per story) and every story's date parsing, which took the production
Hugo build from 1m42s to 32m and then into the job timeout.

The rules that keep RSS a thin view:

- **Once per build** (`rss/index.html`, a single `partialCached` key): the
  eligible universe, every story's item record (`rss/item.html`: GUID,
  dates, sort key) in a Path-keyed map, and the capped global list that
  the home feed reuses as-is.
- **Per feed**: term and other own-page feeds only look at their own
  pages; league, conference and division feeds narrow the shared universe
  with one native `where`. Each feed then sorts its own candidates only.
- **No per-story `partialCached`.** Hugo's partial cache is one site-wide
  LRU of 1,000 entries (`tpl/partials`, Hugo 0.171): thousands of
  per-story keys evict the RSS and league indexes and rebuild them over
  and over, which is just as slow as not caching.
- **No `merge` in loops**: fill maps through a Scratch (`SetInMap`).
- **Paginated listings compute once, not per pager page** (issue #506).
  Hugo executes a list or term template once per paginator page, so work
  done before `.Paginate` repeats on every page: the `/stories/` archive
  (~390 pages) rebuilt its score map and ordering each time, and every
  team page scanned the whole snapshot. The archive order
  (`partials/stories/archive-order.html`) and each league's story list
  (`partials/league/story-pages.html`) are `partialCached` (one key per
  archive), and team pages read their stories from one shared team story
  index (`partials/teams/story-index.html`). Per-team results are
  deliberately not cached: a key per team would compete with the shared
  indexes in the 1,000-entry LRU.

`scripts/site-test.sh` (#481 block) builds a scaled snapshot
(`RSS481_STORIES`=1500 stories and `RSS481_PEOPLE`=300 person pages; 23
feeds since issue #506, which also asserts that no person or topic feed is
published) and fails when `rss/item.html` runs more than once per story (the
index is being rebuilt or evicted) or the build exceeds
`RSS481_MAX_SECONDS` (default 30s; about 3s now, over 30s with the
RSS-OUT-01 templates).

Representative production measurement (site snapshot of 2026-12-09: 7,246
stories, 1,816 feeds; pinned Hugo 0.171.1, same machine, `--templateMetrics`):

| | RSS-OUT-01 templates | #481 templates |
| --- | --- | --- |
| Hugo wall time, production CI | 32m32s (run #464); later runs hit the job timeout | — |
| Hugo wall time, local | not finished after 1h39m | 71 s (another build sharing the CPU) |
| Peak RSS | — | 0.92 GB |
| RSS template time (cumulative, `list.rss.xml`) | dominated the build | 5.3 s over 1,815 feeds |
| Feeds / total bytes / largest | — | 1,816 / 11.5 MB / 46.7 KB |
| Scaled fixture (1,509 stories, 334 feeds) | 45 s | 3 s, byte-identical output |

The 71 s run is a ceiling: it was measured while the unfinished baseline
build kept a core busy. The scaled-fixture row compares both template sets
on identical input; the whole rendered site, feeds included, is
byte-identical.

Issue #506 measurement (production snapshot of 2026-12-13: 9,396 stories,
run 49157667650; pinned Hugo 0.171.2):

| | Before #506 | After #506 |
| --- | --- | --- |
| Hugo wall time, production CI | 447 s (`Total in 447513 ms`) | — |
| Hugo wall time, local (Apple Silicon) | not finished after 10 min | 10 s |
| 4,000-story subset, local | 25.9 s | 3.6 s |
| Feeds / total bytes / largest | 2,186 / 14.0 MB / — | 358 / 3.5 MB / 42.9 KB |

Against the CI build of the same snapshot, every kept feed and the sitemap
are byte-identical; HTML pages differ only in whitespace or in the removed
feed links (`<link rel="alternate">`, "RSS feed" links and the `/rss/`
rows of the removed feeds).

## Retention

Feeds are ordinary site output: each publish replaces the whole `public/`
tree (`scripts/site-build.sh --cleanDestinationDir`), so a story removed
from the next snapshot disappears from every feed and no stale feed file
survives. GitHub Pages serves whatever the latest publish contains; there
is no feed-level retention or history to manage. Reader-side history is the
subscriber's own.

## Troubleshooting

| Validator message | Meaning |
| --- | --- |
| `malformed XML` / `not valid UTF-8` | Truncated or corrupt output — a half-written publish or an encoding regression in a template. |
| `self URL is not absolute` | The channel `atom:link` lost its absolute href (`partials/rss/feed.xml`). |
| `membership differs from HTML coverage` | The feed's scope selector drifted from the HTML listing (check `partials/rss/select.html` against the scope page template). |
| `capped feed carries stories outside coverage` | The cap kicked in but the story should not be in that scope at all. |
| `an item with a pubDate follows a withheld one` | A future-skew item leaked into the ordering — dates must be withheld, not fabricated. |
| `GUID must not be a URL` / `duplicate GUID` | Item identity regressed; GUIDs are the stable story ID only. |
| `item link does not resolve to a page` | A feed advertises a story page the build did not render. |
| `item link is not an absolute URL` | An item link lost its `http(s)` scheme — the link is the story page or the original article, both absolute. |
| `exceed the limit` | `[services.rss] limit` changed or the cap was bypassed. |

The live smoke failure modes (`is not served`, `does not parse as XML`,
`GUIDs are missing or duplicated`) indicate a deploy/CDN problem rather
than a template one: the artifact that was validated in CI is not what
Pages is serving.