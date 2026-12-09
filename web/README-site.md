# HuddleScope site

This directory contains the Hugo source for the HuddleScope web site.

## Structure

- `content/` — Markdown pages and articles (home, stories, sources, about)
- `layouts/` — Hugo templates (base, home, list, single, partials)
- `assets/css/main.css` — the HuddleScope design system: tokens and one
  definition per component (see "Design system" below)
- `assets/js/main.js` — minimal, no tracking
- `data/` — data files consumed by Hugo (see `README-data.md`)
- `static/` — static assets (favicon, etc.)
- `hugo.toml` — site configuration

### Design system (issue #145)

`assets/css/main.css` is a single stylesheet organised in numbered sections
(tokens, base, typography, links/focus, site shell, story cards, homepage,
story detail, chips and taxonomies, archive/sources/404, feed dashboard,
utility states, motion preferences).

- Every colour, radius, shadow, spacing step and title size is a `--hs-*`
  custom property in the `:root` block; components only use `var(--hs-*)`.
  The contrast ratios of the token pairs are recorded at the top of the file.
- The site has one light theme on every system (`color-scheme: light`). A dark
  theme must redefine every token, never patch individual components.
- Edit a component in its section instead of appending overrides. Links inside
  running text stay underlined (link colour alone is not enough contrast
  against body text); focus uses `:focus-visible` with a 2 px outline.
- `make css-check` (also run by `scripts/site-test.sh` in CI) fails on
  duplicate selectors in the same context, hex colours outside the tokens,
  `!important` outside the reduced-motion block, `prefers-color-scheme`
  patches, and `@import`/remote `url()`.

### Interior page rhythm (issue #402)

League, team, conference and source pages share one vertical rhythm with the
homepage instead of a flat 32 px between everything.

| Token | Value | Used for |
|-------|-------|----------|
| `--hs-section-gap` | ~28 px at 360 px, ~39 px at 768 px, 56 px at 1440 px | between the major blocks of a page |
| `--hs-block-gap` | ~21 px at 360 px, 32 px on desktop | page header to local navigation |
| `--hs-title-group` | 20–24 px | group headings inside a directory (conference names), one step below the page H1 |

Each page is built from the same blocks, top to bottom:

1. **Page header**: `.page-header` (or `.home-intro` on a league overview,
   `.team-hero` on a team page): eyebrow, the one H1, intro, facts, state note.
2. **Local navigation**: `.league-nav` (`partials/league/subnav.html`),
   directly under the header.
3. **Blocks**: every major section carries `.page-block`, the only class
   that adds `--hs-section-gap` above itself. Use it on a wrapper element, not on a
   component that sets its own `margin` (a later `margin: 0` would win).
   - directory: `.page-block.page-directory` around a team, conference or
     source list (`.teams-conferences`, `.league-conference-list`);
   - news: a `.section-heading` H2 and story cards or a story list
     (`.ranked-stories`, `.team-ranked`, `.list-grid`, `.home-news-layout`);
   - empty state: `.page-block.no-content`, a dashed panel.

Spacing inside a block (section heading to cards, card padding, list rows)
keeps the tighter `--hs-space-*` steps, so news stays dense enough to scan.
A page whose H1 already names a conference renders its team list with
`partials/league/team-groups.html` and `"titles" false` (no repeated
conference heading). `tests/visual/visual.spec.mjs` checks that consecutive
blocks are at least 24 px apart at 375 px and 48 px at 1440 px.
`scripts/ux-renders.sh` renders the homepage, `/sources/` and the league
directories at 360, 768 and 1440 px, with a JSON report of every block gap,
for before/after comparisons of a layout change.

### Publisher directory (issue #409)

- `/sources/` (`layouts/sources/list.html`) is built from
  `data/sources.json` (issue #408, [docs/source-directory.md](../docs/source-directory.md)):
  one card per publisher (`partials/source.html`) listing each of its feeds
  once (`partials/source-feed.html`) with its leagues, category, state
  (Healthy, No updates, Failed, Never checked, Paused, Stale) and public RSS
  link. A feed keeps its `#source-<feed id>` anchor and links its
  `/status/feeds/#feed-<feed id>` row when `feeds.json` has one. Publishers
  with more than three feeds fold them into a native `<details>` list.
- A logo (`partials/source-logo.html`) appears beside the publisher name only
  when `sources.json` carries one (an allowed, `delivery: remote` policy;
  [docs/publisher-logos.md](../docs/publisher-logos.md)): an https image in a
  bounded box (about 44 px high, `object-fit: contain`), lazy-loaded without
  a referrer, with empty alt text because the heading names the publisher.
  Without one, or when it fails to load (`assets/js/media.js` removes it),
  only the name is shown. Logos are never fetched, proxied or looked up, and
  never affect the news.
- Search, league and status filters (`partials/source-filter.html`,
  `assets/js/source-directory.js`) are rendered hidden and shown by the
  script, which only hides entries: without JavaScript the directory is
  complete. The NCAA option covers FBS and FCS; a mixed feed matches each
  league it covers. Unit tests: `tests/js/source-directory.test.mjs`;
  browser tests: `tests/visual/sources.spec.mjs`.
- Without `sources.json` (an older snapshot) the page lists the hand-written
  `content/sources/*.md` pages.

### Team pages (issue #266)

- `content/teams/_content.gotmpl` is a Hugo content adapter: it creates one
  `teams` taxonomy term page per team listed in `data/homepage.json`
  (`teams`, exported from `conf/teams.yaml`), so every configured team has a
  page even with no recent stories. No team data lives in templates.
- Generated story pages carry `teams:` front matter, which lists them on each
  team page (`layouts/teams/term.html`, RSS at `<league>/teams/<slug>/index.xml`).
  A story naming two teams is listed on both pages but stored once.
- Issue #313: a team page lives in its league section
  (`/nfl/teams/<slug>/`, set as the term's `url`) and lists only that
  league's stories. A team of a league without a section gets no page.
  Without league data (no competitions index) team pages stay at
  `/teams/<slug>/`.
- Each team page (issue #31) shows the team's top-ranked active stories (the
  snapshot stories that list the team, by score) and then the rest of its
  coverage, newest first and paginated, without repeating the ranked ones.
  Sizes come from `[params.teampage]` in `hugo.toml` (`ranked`, `pagesize`;
  `ranked = 0` hides the ranked block). Each team page and `/teams/` carry
  their own meta description, built from the team's name and division.
- Issue #410 (UX-09): the breadcrumb trail (`partials/breadcrumbs.html`)
  follows the page URL, so every parent it links is a real page, and only
  its last item is the current page (`aria-current="page"`); league,
  conference and team names wrap there instead of being truncated. The team
  header adds what the URL does not say, from registry data only: the
  competition's full name, the team's conference and registry division
  (linked to the conference page and its division anchor when they exist,
  else text), the story count, the league state (`partials/league/state.html`,
  also on the teams, conferences and conference pages) and a link back to
  the league's teams. The `params.league.conferenceAccents` colour is a
  rule under the header, decoration only.
- `/teams/` (`layouts/teams/taxonomy.html`) groups teams by league, then by
  the conferences and divisions of `conf/leagues.yaml`
  (`partials/league/team-groups.html`); without league data, by the
  `division` label.
- `partials/team-chips.html` renders team links on homepage cards, story
  cards and story pages.
- RSS feeds are capped at the 50 most recent entries (`[services.rss]`).

### League sections (issue #313)

- `content/_content.gotmpl` creates one section per entry of the snapshot
  `competitions` index that has one: `/nfl/`, `/ncaa/fbs/`, ... with its
  `stories/`, `teams/` and `conferences/` pages (`layouts/league/`).
- Labels, routes, conferences and states come from the data; templates name
  no competition. `partials/league/` holds the shared pieces (index, labels,
  state note, section navigation, team groups).
- Routes, states and the publication guard: [docs/site-sections.md](../docs/site-sections.md).

### Scoped RSS feeds (issues #441/#442/#443/#444/#445)

- A feed exists exactly where the site represents a **coverage scope**; the
  output chain in `hugo.toml` is HTML-only everywhere else, and each scope
  page opts in with `outputs` in its content adapter. Item selection, stable
  GUIDs, dates and the channel contract live in `partials/rss/`
  (RSS-OUT-01).
- Published routes: the home page and `/stories/` (the whole story
  universe), every rendered competition overview (`<path>/index.xml`) and
  story archive (`<path>stories/index.xml`), every conference page
  (`<path>conferences/<id>/index.xml`, intersecting the league's stories
  with the conference's team slugs exactly like the HTML page), every team
  term page (`<path>teams/<slug>/index.xml`, league-scoped exactly like
  the HTML page including its legacy no-league fallback) and every person
  and topic term page (`/people/<slug>/index.xml`, `/tags/<slug>/index.xml`,
  issue #443 / RSS-OUT-03).
- A grouping's overview feed (NCAA) is the union of its **rendered**
  children's coverage: a disabled child without a page never leaks its
  stories in, and a story of several children appears once (stable GUIDs).
- Division feeds are RSS-only pages at the collision-free route
  `<conference path>/divisions/<division id>/index.xml` (division IDs are
  unique within the league, the route sits under the conference). They are
  created only for catalog divisions that have teams in the conference
  directory — never fictitious pages or phantom divisions — and their
  channel `<link>` is the real directory anchor that represents them
  (`<conference page>#<league>-<division>`).
- Person and topic feeds carry exactly the stories the term page lists, so
  a shared story appears once in **each** relevant feed with the same
  canonical GUID as in the team and league feeds. Feeds are created only
  for entities in the snapshot `people` / `tags` indexes: a term that is
  merely recognised inside a story never gets a feed (its auto-created
  term page keeps the HTML-only default output).
- **Dynamic entity feed lifecycle (retention):** people and topics are
  extracted per snapshot, and the export rebuilds the term pages — and
  with them their feeds — on every publish. When an entity drops out of
  the snapshot indexes (no longer mentioned, or the term is no longer
  recognised), its page and feed disappear together with it: there is no
  durable identity behind a person/topic URL, so no permanent feed URL is
  promised. An entity that stays listed but loses all its stories keeps a
  valid empty feed until it drops out. The feed count therefore tracks the
  snapshot index size, bounded by `[services.rss] limit` per feed.
- Directory-only pages (team/conference directories, `/teams/`, `/people/`,
  `/tags/`, `/sources/`, `/status/`) and suppressed competitions create no
  feed and no output; empty enabled scopes publish valid empty feeds. All
  feeds stay capped by `[services.rss] limit` after selection.
- **Discovery (issue #444 / RSS-OUT-04):** every page that publishes a feed
  advertises it in its `<head>` with a single `<link rel="alternate"
  type="application/rss+xml">` at the absolute canonical URL (`partials/
  head.html`), correct on non-root baseURL builds and never duplicated on
  paginated archive pages. Coverage pages offer the shared link from
  `partials/rss-link.html` (home, story archives, league overviews and
  story archives, conference pages — including the division feeds beside
  the `{league}-{division}` anchors — team, person and topic pages); it
  renders nothing where no feed exists, so no link is ever dead.
- **Subscription directory:** `/rss/` (`content/rss/_index.md` +
  `layouts/rss/list.html`, linked from the site footer) lists every feed
  the built site publishes, grouped into all of HuddleScope, competitions,
  conferences, divisions, teams, people and topics. It is generated from
  the rendered pages' own RSS output formats — the same registry the
  alternate tags and coverage links use — so there is no second catalog
  and it cannot drift from the feeds. Plain links only (no JavaScript
  required); the copy-URL buttons (`assets/js/rss-copy.js`, loaded on the
  directory only) are progressive enhancement. The page explains the
  50-entry default, the credit contract, and the difference from
  `/sources/` (original publisher feeds) and `/status/feeds/` (ingestion
  health).
- **CI validation (issue #445 / RSS-OUT-05):** `scripts/rss-validate.py`
  parses every published feed with a real XML parser and compares each one
  to the eligible HTML coverage derived from the rendered pages; the
  fixture suite also exercises corrupted feeds, a 50-item over-limit
  universe, future-dated/ancient stories, duplicate titles and
  malicious characters, plus byte-identical consecutive rebuilds. Routes,
  the identity/GUID policy, retention, the performance budgets and the
  troubleshooting table live in `docs/rss-publication.md`.

### People, topics and the tag cloud (issues #264/#265)

- `people` and `tags` taxonomies: `content/people/_content.gotmpl` and
  `content/tags/_content.gotmpl` create one page per entry of the snapshot
  `people` / `tags` indexes (HTML + scoped RSS, issue #443). Story pages
  carry `people:` / `tags:` front matter.
- `/tags/` (Topics) shows the trending cloud and every topic; `/people/`
  lists people by story count; term pages reuse `partials/entity-term.html`.
- `partials/tag-cloud.html` renders `data.homepage.tagCloud` (homepage
  sidebar and `/tags/`); `partials/entity-chips.html` adds people/topic chips
  to story pages.

### Story photographs (issue #323)

- `partials/story-media.html` is the one image component: homepage cards
  (`role: hero` for the featured story, `thumb` for ranked ones), archive,
  team, people and topic cards (`thumb`) and story pages (`detail`). It renders
  a `<figure>` only for an image the site may show (`delivery: local` with
  `variants`, or `delivery: remote` with an `https` URL) and nothing
  otherwise: no placeholder, logo, empty frame or substitute image. Latest
  updates and the by-team list stay text only.
- Local images use the prepared variants in `srcset` with role-specific
  `sizes`, and `width`/`height` reserve their space. Only the lead image (the
  featured story's, or a story page's) loads eagerly; the rest are lazy.
- Alt text is empty: the feeds carry no description of the picture and the
  headline beside it already names the story. The caption shows the
  attribution the publisher's policy requires and the declared credit, linked
  to the image's own article.
- A card with a photo carries `data-has-media`. `assets/js/media.js` (local,
  fingerprinted, no dependencies) removes a photo that fails to load together
  with that marker, so the card reflows to its text-only layout. Headlines and
  source links never depend on it.
- Images never influence which story is featured or how stories are ordered.
  Photos are cropped (`object-fit: cover`) only when the publisher permits the
  `crop` transformation.

### Homepage and story archive (issue #267)

- Section sizes live in `[params.homepage]` of `hugo.toml` (`featured`,
  `ranked`, `teams`, `latest`); `layouts/_default/home.html` holds no limits.
  Override them without editing files, e.g.
  `HUGO_PARAMS_HOMEPAGE_RANKED=10 scripts/hugo.sh -s web`.
- Sections, in priority order: featured and top ranked (by score), by team
  (latest headline of the most recently active teams, linking to the team
  pages), latest updates (by recency), plus the trending tag cloud. A story or
  article link appears in one section only.
- The homepage declares `data-home-cards="featured + ranked"`;
  `huddlescope publish verify-html` uses it as the expected card capacity, so
  changing the config does not break the deploy check.
- `/stories/` (`layouts/stories/list.html`) is the paginated archive
  (`/stories/page/N/`, `[params.archive] pageSize`): newest day first, higher
  snapshot score first within a day. The homepage links to it ("More
  stories").

## Commands

- `make site` — local development build of `web/` to `web/public/`
- `make site-build SNAPSHOT=<archive>` — production build from a validated
  site snapshot into a clean `web/public/` (issue #251)
- `make site-test` — fixture verification in a temporary directory (never
  touches `web/`)
- `make site-build-test` — production build tests with synthetic snapshots
- `make site-watch` — local preview server

See [`../README.md`](../README.md) for the full development workflow.
## Brand assets (issue #144)

The HuddleScope logo follows the owner-approved reference at
`web/static/branding/approved-huddlescope-reference.png`: six helmeted players
in a circular huddle, a scope ring, teal play routes, and the HuddleScope wordmark.

### Origin

The production assets are generated by [`scripts/brand-assets.sh`](../scripts/brand-assets.sh)
from the vector trace in [`scripts/brand-artwork.svg`](../scripts/brand-artwork.svg).
The trace preserves the reference's player silhouettes, facemasks, routes, and
letterforms without requiring a font. The paths use transparent cutouts so the
reversed versions work on dark backgrounds. Colours are standardised to the
brand palette; the reference image's texture and gradients are not reproduced.

| File (under `static/`) | Use |
| --- | --- |
| `branding/huddlescope-mark.svg` | Emblem only, for light backgrounds |
| `branding/huddlescope-mark-reversed.svg` | Emblem only, for navy/dark backgrounds |
| `branding/huddlescope-logo-horizontal.svg` | Emblem + wordmark side by side (site header) |
| `branding/huddlescope-logo-horizontal-reversed.svg` | Same, for navy/dark backgrounds |
| `branding/huddlescope-logo-stacked.svg` | Emblem above wordmark |
| `branding/huddlescope-logo-stacked-reversed.svg` | Same, for navy/dark backgrounds |
| `branding/huddlescope-mark-192.png`, `-512.png` | Transparent raster mark (avatars, social, PWA) |
| `favicon.svg` | Emblem on a white tile, for light and dark browser chrome |
| `favicon-32.png`, `apple-touch-icon.png` | Raster favicon fallbacks (32 px, 180 px) |

Colours: navy `#0b2a4a`, teal `#0aa58a`, white `#ffffff`.

### Regenerating / exporting

Edit the vector artwork or generator as needed, then run:

```bash
scripts/brand-assets.sh         # SVGs + PNG exports (needs rsvg-convert from librsvg)
scripts/brand-assets.sh --svg   # SVGs only
```

The PNGs are plain `rsvg-convert` exports of the SVGs (see the end of the
script). Generated files are committed; the Hugo build does not run the
script and nothing depends on a third-party image URL.

### Accessible markup and text fallback

Every standalone SVG carries `<title>HuddleScope</title>`. In templates:

- The site header (`layouts/partials/header.html`, issue #146) links the
  reversed logo home. The link's `aria-label` is its accessible name ("HuddleScope
  home"); an `aria-label` replaces the name computed from the content, so the
  image `alt` is not announced a second time. The `alt` is still the visible
  text fallback if the SVG cannot load, and the explicit dimensions keep the
  layout stable (CSS sets the rendered height through `--hs-logo-height`):

  ```html
  <a class="site-brand" href="/" aria-label="HuddleScope home">
    <img src="/branding/huddlescope-logo-horizontal-reversed.svg" alt="HuddleScope" width="172" height="40">
  </a>
  ```

- The brand link is never a heading: each page's own title is its only `<h1>`.
- A decorative mark (next to visible "HuddleScope" text) uses `alt=""` so it
  is not announced again.
- On navy or dark-mode backgrounds use the `-reversed` variant, for example
  with `<picture><source media="(prefers-color-scheme: dark)" srcset="…-reversed.svg">`.
