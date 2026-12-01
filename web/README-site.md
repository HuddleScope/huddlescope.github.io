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

### Team pages (issue #266)

- `content/teams/_content.gotmpl` is a Hugo content adapter: it creates one
  `teams` taxonomy term page per team listed in `data/homepage.json`
  (`teams`, exported from `conf/teams.yaml`), so every configured team has a
  page even with no recent stories. No team data lives in templates.
- Generated story pages carry `teams:` front matter, which lists them on each
  team page (`layouts/teams/term.html`, 20 stories per page, newest first,
  RSS at `/teams/<slug>/index.xml`).
- `/teams/` (`layouts/teams/taxonomy.html`) groups teams by conference and
  division from the `division` field.
- `partials/team-chips.html` renders team links on homepage cards, story
  cards and story pages.
- RSS feeds are capped at the 50 most recent entries (`[services.rss]`).

### People, topics and the tag cloud (issues #264/#265)

- `people` and `tags` taxonomies: `content/people/_content.gotmpl` and
  `content/tags/_content.gotmpl` create one page per entry of the snapshot
  `people` / `tags` indexes (HTML only, no per-entity RSS). Story pages
  carry `people:` / `tags:` front matter.
- `/tags/` (Topics) shows the trending cloud and every topic; `/people/`
  lists people by story count; term pages reuse `partials/entity-term.html`.
- `partials/tag-cloud.html` renders `data.homepage.tagCloud` (homepage
  sidebar and `/tags/`); `partials/entity-chips.html` adds people/topic chips
  to story pages.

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

The HuddleScope logo is the owner-approved concept kept in
[`docs/branding/approved-huddlescope-reference.png`](../docs/branding/approved-huddlescope-reference.png):
six helmeted players in a circular huddle inside a navy scope ring with
crosshair ticks, a teal X/O play route in the centre, and the wordmark
`Huddle` (navy) + `Scope` (teal). That PNG is a non-public reference only:
it is never served by the site and must not be overwritten.

### Origin

The production assets are a manual trace of that reference, written as plain
SVG primitives in [`scripts/brand-assets.sh`](../scripts/brand-assets.sh),
the single source of truth. Small details (helmet facemasks, shoulder shapes)
are simplified for legibility; the six players, the ring, the ticks and the
route are kept. The wordmark is drawn as stroked geometric letterforms, so no
font file, remote font/icon CDN or third-party artwork is involved, and no NFL
or team marks are used. All assets have transparent backgrounds except the
Apple touch icon (iOS renders transparency as black).

| File (under `static/`) | Use |
| --- | --- |
| `branding/huddlescope-mark.svg` | Emblem only, for light backgrounds |
| `branding/huddlescope-mark-reversed.svg` | Emblem only, for navy/dark backgrounds |
| `branding/huddlescope-logo-horizontal.svg` | Emblem + wordmark side by side (site header) |
| `branding/huddlescope-logo-horizontal-reversed.svg` | Same, for navy/dark backgrounds |
| `branding/huddlescope-logo-stacked.svg` | Emblem above wordmark |
| `branding/huddlescope-logo-stacked-reversed.svg` | Same, for navy/dark backgrounds |
| `branding/huddlescope-mark-192.png`, `-512.png` | Transparent raster mark (avatars, social, PWA) |
| `favicon.svg` | Simplified emblem (solid helmets, route arrow) on a white disc, readable at 16 px on light and dark browser chrome |
| `favicon-32.png`, `apple-touch-icon.png` | Raster favicon fallbacks (32 px, 180 px) |

Colours: navy `#0b2a4a`, teal `#0aa58a`, white `#ffffff`.

### Regenerating / exporting

Edit `scripts/brand-assets.sh`, then run:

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
