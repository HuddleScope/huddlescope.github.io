# Static browsing: archives, directories and search (issue #33 / HS-033)

How a reader moves through the published site without a server: the
newest-first story archive, the undated stories, the people/topics
directories and the client-side headline search. Every page here is
rendered at build time from the committed snapshot; nothing queries a
database, and every feature degrades to plain links without JavaScript.

## The browsing surface

| Surface | URL | Built by |
|---------|-----|----------|
| Story archive (newest first) | `/stories/`, `/stories/page/N/` | `layouts/stories/list.html`, order from `partials/stories/archive-order.html` (issue #506) |
| Undated stories | `/stories/undated/` (issue #637 / HS-043) | `layouts/undated.html`, order from `partials/stories/undated-stories.html` |
| Retired date archive | `/archive/`, `/archive/undated/` — redirect stubs | `layouts/redirect.html` (issue #637 / HS-043) |
| People and topics | `/people/`, `/topics/`, term pages | `layouts/partials/entity-term.html` (issues #264/#265) |
| Headline search | form on `/stories/` | `partials/site-search.html` + `assets/js/site-search.js` over `/search/index.json` |

`/stories/` links the undated stories and links back from them; nothing in
the navigation links the retired `/archive/` anymore.

## The monthly date archive is retired (issue #637 / HS-043)

Issue #33 / HS-033 built the date archive as a `month` taxonomy: one term
per publication month, `/archive/<YYYY-MM>/`, with pre-rendered pagination
and an index at `/archive/`. The content window is now 14 days, so the
index ever listed the current month — a duplicate of `/stories/`, whose
pages already paginate the same stories newest first. The taxonomy is
gone; the decision and the URL fate:

- **No month pages are generated.** The `month` taxonomy is out of
  `hugo.toml`, `content/archive/_content.gotmpl` is deleted, and no month
  term, month pagination (`/archive/<month>/page/N/`) or month feed exists
  in a build.
- **`/archive/` redirects to `/stories/`** and `/archive/undated/` to
  `/stories/undated/`: static, server-rendered redirect stubs
  (`layouts/redirect.html`) with the destination as canonical link, a
  `noindex` robots tag, a meta refresh and a visible link — no JavaScript,
  no site chrome, ~1 KB. Existing links to the archive index keep working
  for readers and crawlers alike.
- **Retired month URLs (`/archive/<YYYY-MM>/…`) 404.** The ticket retires
  them deliberately: per-month redirect stubs would grow with the snapshot
  and re-create the page tree the retirement removes. In-window external
  links are short-lived (the window is 14 days), and the 404 page offers
  the story archive. The search index's `m` field stays as display data
  (the month chip in the search dialog) — inert since the retirement.
- **Undated stories moved to `/stories/undated/`** (issue #623 / HS-039's
  term, relocated so the stories keep a server-rendered home): the stories
  adapter publishes the page from the same `storyPages` projection,
  slug-sorted (they have no date to order by), always — empty included —
  so the redirect stub always resolves. Like `/stories/`, it is never
  depth-capped.
- **Ownership is unchanged**: the last projection entry of a slug owns it
  (issue #345), so the undated listing, the search index and the story
  page it links to always agree.
- The undated listing resolves its story slugs through
  `partials/stories/undated-stories.html` and skips any slug whose story
  page is gone (a merged identity). The resolver runs **once per build**:
  Hugo renders a list template once per paginator page, and
  `layouts/undated.html` reads the slugs through `partialCached`, so an
  `n`-story listing costs `n` lookups per build instead of `n` per output
  page (issue #573 — the same trap the note in
  `partials/stories/archive-order.html` records for `/stories/`). Page size
  is `[params.archive] pageSize`, shared with every other paginated
  listing.

`/stories/` and `/stories/undated/` are **never depth-capped**. The
per-entity listings — team pages, people/topic term pages and the league
story archives — bound their paginator tree at `[params.archive] maxPages`
(default 10, `0` disables) instead (issue #623 / HS-039): the listing
truncates to the newest `maxPages × pageSize` stories and renders a
no-JavaScript cap note linking past the cap (the league story archive or
`/stories/`). The paginator pages were 36 % of the production build (#620);
the cap keeps them from growing without bound while the universal paths
stay the complete, server-rendered route to every story.

## Story pages have two tiers

Issue #624 / HS-040: a story whose last publication falls outside the
newest `[params] storiesFullTierDays` (default 5, measured against the
snapshot's `generatedAt`) renders a **canonical light stub** at the same
`/stories/<slug>/` URL — ~2 KB, no site chrome, no JavaScript — carrying the
headline, publication dates, league/team chips, the link to the publisher's
original article and server-rendered navigation back into `/stories/` (and
`/stories/undated/` for undated stories, issue #637) and the team pages.
Undated stories are always stubs. Every browsing surface above still lists
stub stories: the archives, the search index and the alias redirects are
built from the same projection, so nothing links to a missing page. The
threshold and the rollback switch (`storiesTwoTier = false`) live in
`web/hugo.toml`; the full design is in [story-detail.md](story-detail.md).

## The search index is public data, precomputed

`/search/index.json` is a custom Hugo output format (`searchIndex`,
`application/json`) rendered by `layouts/search/list.searchindex.json` from
the dedicated `content/search/_index.md` page. It carries, per entry:

| Field | Meaning |
|-------|---------|
| `t` | the story title (the owning entry's, issue #345) |
| `s` | the story slug (the story page link target) |
| `m` | the publication month `YYYY-MM`, or `""` when undated (display data only since issue #637) |

Nothing else: never credentials, tokens, internal IDs or publisher
infrastructure. The index is newest first (undated stories last, slug
ascending) and capped by `[params.search] maxEntries` (20,000 since
issue #623 / HS-039 — enough to cover the whole content window, ~2 MB of
JSON at production scale) so the download stays bounded; older stories stay
reachable through the topic pages and the paginated story archive. Raising
the cap grows the JSON roughly linearly; the status line tells readers when
the cap is in effect ("searching the N most recent stories").

The page publishes no HTML (`outputs = ["searchIndex"]`) and no feed.

## The search is a progressive enhancement

- The form (`partials/site-search.html`) is rendered **hidden**; a one-line
  inline script right after it reveals it while the page is still parsing,
  so the story cards never shift (the issue #409 pattern).
- Without JavaScript the form stays hidden and the paginated archive is the
  complete experience — no feature depends on the script.
- `assets/js/site-search.js` fetches the index lazily on the first query
  (cached promise, `credentials: 'same-origin'`, a token guard so the latest
  query wins when fetches overlap), debounces keystrokes (120 ms), and
  matches normalized text (case, accents and quote styles never matter):
  prefix and word-start matches rank before substring matches; the index
  order (newest first) breaks ties. At most 20 results are shown.
- Results are built with `createElement`/`textContent` only, and links are
  `data-stories-base` + `encodeURIComponent(slug)` + `/`, so a headline can
  never inject markup and links never depend on the page the form sits on.
- The status line (`role="status"`) announces the match count, the
  no-matches message and — if the index cannot be fetched — a fallback that
  points at the archive below.

The pure helpers (`normalize`, `monthLabel`, `rank`, `search`,
`matchesText`, `noMatchesText`, `errorText`, `renderResults`) are exported
for the unit tests in `tests/js/site-search.test.mjs`.

## Testing

- `scripts/site-test.sh` (HS-043 block): the `archive` fixture case builds
  the redirect stubs (canonical, noindex, meta refresh, visible link, no
  JavaScript), asserts no month directory, pagination or feed exists, the
  `/stories/undated/` listing (H1, ownership, pagination at `pageSize=1`,
  dated stories stay out), the unchanged search-index shape, order and cap
  (`HUGO_PARAMS_SEARCH_MAXENTRIES`), the hidden form + reveal script +
  fingerprinted integrity-checked script, the sitemap entries (stubs and
  the undated listing in, month pages out), the empty states, and
  byte-identical rebuilds.
- `scripts/site-test.sh` (HS-573 block): no undated layout resolves story
  pages on its own, the layout reads the slugs through `partialCached`, and
  a 30-story listing at `pageSize=7` lists all 30 stories exactly once
  across its five pages, slug-sorted.
- `scripts/site-test.sh` (HS-039 block): a team page and a league story
  archive built beyond `[params.archive] maxPages` stop at the cap, keep the
  uncapped total in their headers, carry the no-JavaScript cap note, and
  `/stories/` renders every page uncapped; `maxPages=0` disables the cap
  entirely.
- `tests/js/site-search.test.mjs`: the pure helpers and the status wording.
- `tests/visual/search.spec.mjs`: the no-JavaScript fallback, the redirect
  stubs, the undated empty state, search interaction, accessibility of
  shown results and the index contract against the fixture build.
  `/stories/undated/` is in `tests/visual/pages.mjs` (layout and axe
  checks; no screenshot baselines).