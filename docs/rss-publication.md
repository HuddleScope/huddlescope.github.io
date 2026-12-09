# Site RSS publication (RSS-OUT-01…05, issues #439–#445)

HuddleScope publishes its own RSS 2.0 feeds next to the HTML site. Every
feed is derived from the same build that produces the HTML — one snapshot
in, feeds and pages out — with no extra deployment step, no Turso access
and no external service involved.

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

Current routes (issue #441–#444): the home page, the story archive, each
competition overview and story archive, each conference page, each
division (RSS-only pages under `<conference>/divisions/<id>/` whose channel
link is the division's anchor on its conference page), each team, person
and topic term page. Directory pages (taxonomy and team/conference
indexes), single story pages, paginated archive pages and suppressed
competitions publish **no** feed at all — a directory link to a missing
feed is a bug, never a zero-item feed.

## Item selection, ordering and identity

Item selection lives in `web/layouts/partials/rss/select.html` and mirrors
the HTML listings: a feed never carries a story its scope pages do not
list, and never misses one they do.

- **Universe**: generated story pages of the `stories` section. Static
  pages, section indexes and term directories are never items.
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
  links that resolve to rendered pages, UTF-8.
- `membership` — derives the eligible coverage set from the rendered HTML
  (story-page entity chips, team-page facts, conference division sections)
  and compares it to every feed. Capped feeds must stay inside their
  coverage set with withheld items last.
- `report` — prints `{"feeds", "total_bytes", "max_bytes", "largest",
  "limit"}` as JSON.

`scripts/site-test.sh` runs all three against the fixture builds (plus the
subpath build for `check`), exercises eight intentionally-corrupted feeds
that must fail (`check`), and builds a variant snapshot whose 50-item cap,
future-dated story, ancient story, duplicate titles and malicious
characters must all behave. `scripts/site-build-test.sh` asserts
consecutive builds leave no stale feed content. `scripts/live-smoke.sh`
adds a bounded post-deploy check: `/index.xml` is served and parses as RSS
2.0 with one channel, an absolute link and unique GUIDs (its offline tests
in `scripts/live-smoke-test.sh`).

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
| `exceed the limit` | `[services.rss] limit` changed or the cap was bypassed. |

The live smoke failure modes (`is not served`, `does not parse as XML`,
`GUIDs are missing or duplicated`) indicate a deploy/CDN problem rather
than a template one: the artifact that was validated in CI is not what
Pages is serving.