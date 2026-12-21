# Static browsing: archives, directories and search (issue #33 / HS-033)

How a reader moves through the published site without a server: the
newest-first story archive, the date archive, the people/topics directories
and the client-side headline search. Every page here is rendered at build
time from the committed snapshot; nothing queries a database, and every
feature degrades to plain links without JavaScript.

## The browsing surface

| Surface | URL | Built by |
|---------|-----|----------|
| Story archive (newest first) | `/stories/`, `/stories/page/N/` | `layouts/stories/list.html`, order from `partials/stories/archive-order.html` (issue #506) |
| Date archive index | `/archive/` | `layouts/archive/taxonomy.html` |
| One month | `/archive/<YYYY-MM>/`, `/archive/<YYYY-MM>/page/N/` | `layouts/archive/term.html` |
| Undated stories | `/archive/undated/` (issue #623 / HS-039) | `layouts/archive/term.html` |
| People and topics | `/people/`, `/topics/`, term pages | `layouts/partials/entity-term.html` (issues #264/#265) |
| Headline search | form on `/stories/` | `partials/site-search.html` + `assets/js/site-search.js` over `/search/index.json` |

The primary navigation links the date archive ("Archives"); `/stories/` links
`/archive/` and `/archive/` links back to `/stories/`.

## The date archive is a taxonomy

`hugo.toml` registers `month = "archive"` as a taxonomy. Hugo's taxonomy
machinery supplies what a hand-rolled section could not: the `/archive/`
index, the `/archive/<YYYY-MM>/` term pages, pre-rendered pagination
(`/archive/<YYYY-MM>/page/N/` with `page/1/` redirect stubs) and the menu
`aria-current` handling — all without story associations, because a month
page lists its stories through page params, exactly like the team pages.

The terms are created at build time by `content/archive/_content.gotmpl`
from the same `storyPages` projection the story pages are built from:

- the **last** projection entry of a slug owns it (issue #345), so a month
  page, a search result and the story page it links to always agree —
  including the title;
- a story belongs to the month of its `lastPublishedAt`, capped at
  generation time (issue #446);
- stories **without** a publication date get no month, but they do get the
  `/archive/undated/` term (issue #623 / HS-039): a server-rendered home in
  the date archive, slug-sorted, listed under "Without a date" on the
  `/archive/` index. They are also in the search index with an empty month;
- ordering is deterministic everywhere (slug ascending, then date
  descending, stable sorts), so rebuilds are byte-identical.

Month pages resolve their story slugs through
`partials/archive/month-stories.html` and skip any slug whose story page is
gone (a merged identity), so a month page can never link a missing story.
The resolver runs **once per month per build**: Hugo renders a list template
once per paginator page, and `layouts/archive/term.html` reads the month
through `partialCached` keyed by the month, so an `n`-story month costs `n`
lookups per build instead of `n` per output page (issue #573 — resolving the
slugs inline made a month quadratic in its own size, the same trap the note
in `partials/stories/archive-order.html` records for `/stories/` in issue
#506). Page size is `[params.archive] pageSize`, shared with every other
paginated listing.

The month pages, `/stories/` and `/archive/undated/` are **never
depth-capped**. The per-entity listings — team pages, people/topic term
pages and the league story archives — bound their paginator tree at
`[params.archive] maxPages` (default 10, `0` disables) instead (issue #623 /
HS-039): the listing truncates to the newest `maxPages × pageSize` stories
and renders a no-JavaScript cap note linking past the cap (the league story
archive, `/stories/` or the month archive). The paginator pages were 36 % of
the production build (#620); the cap keeps them from growing without bound
while the universal paths stay the complete, server-rendered route to every
story.

Neither the archive nor its month pages publish a feed: taxonomy and term
outputs are HTML only (the same decision as the RSS scoping in issues
#441–#445).

## Story pages have two tiers

Issue #624 / HS-040: a story whose last publication falls outside the
newest `[params] storiesFullTierDays` (default 5, measured against the
snapshot's `generatedAt`) renders a **canonical light stub** at the same
`/stories/<slug>/` URL — ~2 KB, no site chrome, no JavaScript — carrying the
headline, publication dates, league/team chips, the link to the publisher's
original article and server-rendered navigation back into `/stories/`, the
month archive (or `/archive/undated/` for undated stories) and the team
pages. Undated stories are always stubs. Every browsing surface above still
lists stub stories: the archives, the search index and the alias redirects
are built from the same projection, so nothing links to a missing page. The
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
| `m` | the publication month `YYYY-MM`, or `""` when undated |

Nothing else: never credentials, tokens, internal IDs or publisher
infrastructure. The index is newest first (undated stories last, slug
ascending) and capped by `[params.search] maxEntries` (20,000 since
issue #623 / HS-039 — enough to cover the whole content window, ~2 MB of
JSON at production scale) so the download stays bounded; older stories stay
reachable through the date archive, the topic pages and the paginated story
archive. Raising the cap grows the JSON roughly linearly; the status line
tells readers when the cap is in effect ("searching the N most recent
stories").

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

- `scripts/site-test.sh` (HS-033 block): the `archive` fixture case builds
  months across two years, a repeated slug owned by its later older-dated
  entry, undated stories, month pagination at `pageSize=1`, the index shape,
  order, cap (`HUGO_PARAMS_SEARCH_MAXENTRIES`), the hidden form + reveal
  script + fingerprinted integrity-checked script, the sitemap entries, the
  empty state, and byte-identical rebuilds.
- `scripts/site-test.sh` (HS-573 block): no archive layout resolves story
  pages on its own, the term layout reads the month through `partialCached`
  keyed by the month, and a 30-story month at `pageSize=7` lists all 30
  stories exactly once across its five pages, newest first.
- `scripts/site-test.sh` (HS-039 block): a team page and a league story
  archive built beyond `[params.archive] maxPages` stop at the cap, keep the
  uncapped total in their headers, carry the no-JavaScript cap note, and
  `/stories/` plus the month pages render every page uncapped; `maxPages=0`
  disables the cap entirely.
- `tests/js/site-search.test.mjs`: the pure helpers and the status wording.
- `tests/visual/search.spec.mjs`: the no-JavaScript fallback, month
  grouping, search interaction, accessibility of shown results and the
  index contract against the fixture build. `/archive/` and `/stories/` are
  in `tests/visual/pages.mjs` (layout and axe checks; no screenshot
  baselines — the fixture has a single month).