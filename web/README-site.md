# HuddleScope site

This directory contains the Hugo source for the HuddleScope web site. The
data files it renders are described in [README-data.md](README-data.md).

## Contents

- [Structure](#structure)
  - [Design system (issue #145)](#design-system-issue-145)
  - [Homepage shell (issue #558)](#homepage-shell-issue-558)
  - [Shared story card (issue #560)](#shared-story-card-issue-560)
  - [Story view modes (issue #561)](#story-view-modes-issue-561)
  - [Top-story rotator (issue #562)](#top-story-rotator-issue-562)
  - [Sidebar Trending and Latest tabs (issue #563)](#sidebar-trending-and-latest-tabs-issue-563)
  - [Interior page rhythm (issue #402)](#interior-page-rhythm-issue-402)
  - [Publisher directory (issue #409)](#publisher-directory-issue-409)
  - [Team pages (issue #266)](#team-pages-issue-266)
  - [Team directory search with aliases (issue #564)](#team-directory-search-with-aliases-issue-564)
  - [Global search dialog (issue #565)](#global-search-dialog-issue-565)
  - [Following and My teams (issue #566)](#following-and-my-teams-issue-566)
  - [Saved stories and reading history (issue #567)](#saved-stories-and-reading-history-issue-567)
  - [Mobile bottom bar and Load more (issue #568)](#mobile-bottom-bar-and-load-more-issue-568)
  - [Story detail dialog (issue #569)](#story-detail-dialog-issue-569)
  - [Light and dark themes (issue #570)](#light-and-dark-themes-issue-570)
  - [League sections (issue #313)](#league-sections-issue-313)
  - [Scoped RSS feeds (issues #441/#442/#443/#444/#445)](#scoped-rss-feeds-issues-441442443444445)
  - [People, topics and the tag cloud (issues #264/#265)](#people-topics-and-the-tag-cloud-issues-264265)
  - [Story photographs (issue #323)](#story-photographs-issue-323)
  - [Homepage and story archive (issue #267)](#homepage-and-story-archive-issue-267)
  - [Story archive, undated stories and search (issue #33)](#story-archive-undated-stories-and-search-issue-33)
- [Commands](#commands)
- [Brand assets (issue #144)](#brand-assets-issue-144)
  - [Origin](#origin)
  - [Regenerating / exporting](#regenerating--exporting)
  - [Accessible markup and text fallback](#accessible-markup-and-text-fallback)

## Structure

- `content/` — hand-written pages (home, about, sources, status) and the
  content adapters (`_content.gotmpl`) that generate story, league, team,
  people and tag pages from the data
- `layouts/` — Hugo templates (base, home, list, single, partials)
- `assets/css/main.css` — the HuddleScope design system: tokens and one
  definition per component (see "Design system" below)
- `static/js/main.js`, `assets/js/` — minimal progressive enhancement, no tracking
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
- The dark theme (issue #570) is a **complete token redefinition** under one
  `html[data-theme="dark"]` block — it never patches individual components.
  There is no `prefers-color-scheme` in the stylesheet: the system preference
  is resolved to the attribute before first paint (see the theme section).
- Edit a component in its section instead of appending overrides. Links inside
  running text stay underlined (link colour alone is not enough contrast
  against body text); focus uses `:focus-visible` with a 2 px outline.
- `make css-check` (also run by `scripts/site-test.sh` in CI) fails on
  duplicate selectors in the same context, hex colours outside the token
  blocks (the `:root` and `html[data-theme="dark"]` blocks), `!important`
  outside the reduced-motion block, `prefers-color-scheme` patches, and
  `@import`/remote `url()`.

### Homepage shell (issue #558 / HS-RD-01)

The homepage redesign starts from one shared shell: `main.container` on the
homepage is 93% of the viewport capped at 1536 px
(`--hs-shell-width`/`--hs-shell-max`), replacing the viewport-only three-
column rule of #514; every other page keeps `--hs-width` (1200 px) and the
article reading measure. Inside it, `.home-news-layout` gives the sidebar
`clamp(284px, 20vw, 350px)` (`--hs-sidebar-min`/`--hs-sidebar-max`) with a
24–40 px gap; below 1200 px the sidebar drops below the feed and phones
stack the sidebar panels. The feed column (`.home-primary`, container
`home-feed`) is an inline-size container: its ranked story grid stays two
columns by default — the narrow, safe shape browsers without container
queries keep — and gains a third column only once the feed itself is at
least 58 rem wide. Panels carry `--hs-radius-panel` (16 px) and card
photographs `--hs-radius-thumb` (10 px). The palette tokens are navy
`#09223e`, teal `#00776f`, mint `#52dec9`, canvas `#f4f6f8`, white
surfaces, ink `#0c2137`, muted `#53677a`, border `#dce4e9` (contrast pairs
recorded at the top of the stylesheet); geometry and page weight are
regression-tested by `tests/visual/shell.spec.mjs` and measured with
`scripts/homepage-baseline.sh` against the reusable `homepage-shell`
fixture.

### Shared story card (issue #560)

One partial, `partials/story-card.html`, renders every listing card — the
homepage, league and team lists, the story archive and the other term
listings. Two thin adapters feed it: `partials/home-story.html` (a snapshot
story: link resolution, evidence normalisation, trend/score) and
`partials/story.html` (a story page's front matter). The card order is
fixed: approved thumbnail, league badge, team links, relative time,
headline, attributed excerpt, publisher and coverage count. The compact
thumbnail leads the card at full width; the featured card keeps its hero.

- The headline keeps the #510–#513 link rule: a story with two or more
  distinct publishers opens its canonical story page; a single publisher
  (its articles or the legacy `sourceURL`) opens that publisher's article
  directly. Source chips and team links are plain keyboard-reachable
  anchors; no card nests one anchor inside another.
- Dates are relative and machine-readable: `partials/relative-time.html`
  shows a build-time age ("9 h ago", measured against the snapshot's
  `generatedAt`, so rebuilds stay byte-identical) with the exact instant in
  `datetime` and the absolute time in `title` — no JavaScript involved.
- Every card ends with a hidden bookmark slot (`data-story-bookmark`),
  the hook the Saved-stories work (#567) fills; it reserves no space until
  then.

### Story view modes (issue #561)

The homepage's ranked feed offers three views — List, Grid and Compact —
through one labelled three-icon selector in the section heading, each
button with an `aria-pressed` state. All three modes lay out the same DOM
list, so switching a mode preserves the story order, the focused element,
the loaded items and the scroll position; nothing is re-rendered.

- **Automatic default**: List below a 1600 px viewport, Grid at or above,
  re-evaluated on resize only while automatic mode is active. The default
  itself lives in CSS (the `body:not([data-view-mode])` selectors), so it
  applies without JavaScript.
- **Grid** follows the feed's real width via the `home-feed` container
  query: one column below 740 px, two from 740 px, three from 1080 px
  (issue #571: the capped shell hands the feed at most 1083.6 px, so
  1920 px viewports get three columns). With the sidebar, 1440 px and
  1512 px viewports keep two cards per row.
- **List** puts the card thumbnail on the left with the text on the right.
- **Compact** hides photos, excerpts and secondary metadata while keeping
  the headline, league badges, team links, the time, the publisher links
  and the bookmark slot (save access).
- The Explore menu carries **"Use automatic layout"**, which clears an
  explicit choice. The selector and that item render `hidden` and are
  revealed by `assets/js/views.js`; without JavaScript both stay hidden
  and the automatic defaults still apply.
- Explicit choices persist under the versioned key
  `huddlescope:view-mode:v1`; an invalid stored value falls back to the
  automatic default, and when storage is blocked the preference still
  works for the session.
- All client preferences go through **`assets/js/prefs.js`**
  (`window.HSPrefs`), the one place that touches `localStorage`: keys are
  versioned (`huddlescope:<scope>:v1`), invalid or blocked storage is
  handled centrally, and `HSPrefs.persistent` reports whether the write
  survives a reload. Theme (#570), teams (#571) and bookmarks/history
  (#567) reuse it instead of touching storage directly.

### Top-story rotator (issue #562)

The homepage opens on the **top-story rotator** instead of a slogan and
stacked highlight cards: the top `[params.homepage].featured` stories (capped
at four) as split slides — photo left at 52%, text right — with a TOP STORY
label, a short excerpt, publisher attribution and one quiet relevance hint.

- **Manual navigation only** (`assets/js/featured.js`, loaded on the
  homepage alone): previous/next buttons with a `1 / N` position readout in
  a polite status region, arrow keys while a control has focus, wrap-around
  at both ends, and never autoplay. The controls render `hidden` and are
  revealed by the script in a reserved row, so nothing shifts (CLS).
- **Without JavaScript** every slide stays visible in order and the controls
  stay hidden; a single candidate renders one split card without controls
  and zero candidates render no rotator at all.
- **One story at a time**: the rotator's stories are the top of the same
  by-score order as the ranked feed, so they stay out of the feed and the
  sidebar, and a story that loses the lead in a later snapshot returns to
  the feed in rank order by itself.
- Below 720 px of feed width the slide stacks photo over text; a story
  without an image it may shows renders no empty frame.
- **A frame that never moves** (issue #669 / HS-068): the script pins the
  slides frame to the tallest slide's height, re-measured on every switch
  (and on resize and after the web fonts land), so switching slides never
  shifts the ranked feed below — the re-measure per switch also absorbs
  late layout changes such as the save buttons `story-cards.js` reveals.
  Without JavaScript nothing is pinned and the stacked fallback is
  untouched.

### Sidebar Trending and Latest tabs (issue #563)

The homepage sidebar unifies **Trending now** and **Latest updates** in one
panel behind two tabs, with a My teams panel reserved below (issue #567).

- **Trending now** ranks by a documented, deterministic recent-coverage
  measure: stories first published or updated within 72 hours of
  `generatedAt` come first, ordered by the count of distinct publishers
  (descending), then by recency, then by story ID — the sort chain is a
  sequence of stable Hugo `sort` calls, so two builds of an identical
  snapshot produce byte-identical pages. Missing or unparseable dates rank
  last without breaking the build. The list is capped at
  `[params.homepage].trending` (default five), numbered by a CSS counter,
  and deduplicated by story ID and primary article URL.
- **Coordination with the rotator (issue #562)**: Trending candidates
  exclude the rotator's stories, and a first pass skips stories whose
  article already appears in Latest updates; a second pass fills any
  remaining slots from the same order only when no alternatives exist.
- **League and team context** travel with every item in both tabs: the
  league label comes from the snapshot's competitions index (`partials/
  item-league-label.html`, at most two leagues) and the team marks link to
  team pages. Neither is hard-coded in templates.
- **Tabs without scripts** (`assets/js/sidebar-tabs.js`, homepage only):
  both lists are fully server-rendered; the script only reveals the hidden
  tab strip and opens on Trending, toggling `aria-pressed` and panel
  `hidden` — no re-render, no network, no content lost. Without JavaScript
  the strip stays hidden and both lists stack.
- **Empty states**: an accessible worded fallback with a working static
  link to `/stories/` replaces each list when the snapshot has nothing to
  show.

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
  (`teams`, exported from `conf/teams/`), so every configured team has a
  page even with no recent stories. No team data lives in templates.
- Story pages (generated by `content/stories/_content.gotmpl`) carry their
  `teams` terms, which lists them on each team page (`layouts/teams/term.html`, RSS at `<league>/teams/<slug>/index.xml`).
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

### Team directory search with aliases (issue #564)

The searchable team directories (`/teams/` and `/<league>/teams/`, issue
#406) also match the **aliases** of `conf/teams/`: "stamps" finds the
Calgary Stampeders, "canes" the Miami Hurricanes, and an ambiguous name
like "miami" lists every Miami team, each on its canonical league-section
page.

- The snapshot team entries carry a sorted, deduplicated `aliases` list
  (`domain.sortedAliases`; omitempty, so teams without aliases marshal
  byte-identically). The projection resolves team metadata from the
  configured registry, so the committed visual fixture carries the aliases
  too.
- `partials/league/team-list.html` appends the aliases to each entry's
  `data-terms` after the name, abbreviation and short name;
  `assets/js/team-directory.js` indexes them like the other terms (no
  change to the matcher). The form is rendered hidden, so the complete
  directory and its canonical links work without JavaScript.
- **Keyboard focus**: a filter that hides the team entry a keyboard user
  is standing on returns focus to the search input instead of dropping it
  on `<body>`.
- League switching stays a local filter: it never pushes a history entry,
  so Back restores the unfiltered directory, and the official site link
  (#526), the team RSS link and the story counts are untouched. The
  separate star control for following teams arrives with the My teams
  work (#567); nothing in the directory claims it.
- Contract tests: the HS-RD-07 block in `scripts/site-test.sh` (rendered
  `data-terms`), `tests/visual/team-directory.spec.mjs` (alias and
  ambiguous-name search, focus return, history/scroll behaviour on the
  complete 300+ team directory built by `scripts/team-directory-build.sh`
  from the live catalog).

### Global search dialog (issue #565)

One search box covers **teams and recent headlines** from any page: the
masthead's Search control (still a plain link to the story archive without
JavaScript) and the **Cmd/Ctrl+K** shortcut open the dialog
(`partials/search-dialog.html`, `assets/js/global-search.js`).

- **First use only**: the dialog is rendered hidden and costs nothing until
  a query triggers the single fetch of the public index; later queries
  reuse it. The index (`/search/index.json`, issue #33) grew two public
  additions built from the same snapshot the pages come from: story
  entries carry `at` (publication time), `lg` (league) and `src`
  (publisher) for the result chips, and a new `teams` array carries
  `n`/`a`/`al`/`l`/`u` (name, abbreviation, aliases, league, canonical
  team URL), sorted by name and capped at `[params.search] maxTeams`
  (500) beside `maxEntries`. Never article bodies, never private
  metadata. Measured on the fixture catalog (314 teams + 7 stories):
  38 KB raw / 9.6 KB gzip — the team half is about 8 KB of the raw.
- **Matching**: case, accents and quote styles never matter; teams match
  by name, abbreviation and `conf/teams/` aliases, stories by headline.
  "miami" lists the Dolphins and the Hurricanes side by side, each on its
  own canonical URL; results are grouped (Teams first) and bounded
  (8 teams, 12 stories).
- **States**: loading and error statuses on the `role="status"` line, an
  empty result message, and a server-rendered fallback line with the team
  and story directory links that works in every state — a failed index
  fetch is not cached and the next query retries.
- **Keyboard**: ArrowDown/ArrowUp move through the results
  (`aria-activedescendant`), Enter follows the highlighted one, Escape
  closes the dialog and returns focus to the control that opened it; Tab
  stays inside the panel while it is open.
- Results are built with `createElement`/`textContent`, so hostile feed
  text renders as text and can never inject markup (pinned by
  `tests/visual/global-search.spec.mjs`, which serves an index with
  injected `<script>`/`<img>` payloads, and `tests/js/global-search.test.mjs`).
- Contract tests: the HS-RD-08 block in `scripts/site-test.sh` (index
  shape and caps, public fields only, hidden dialog + fingerprinted
  script on every page, script hygiene), `tests/visual/search.spec.mjs`
  (the archive index keeps its contract with the new fields).

### Following and My teams (issue #566)

A reader can follow teams **on the device** — no account, no server
writes — and get one merged, newest-first feed across those teams:

- **The star**: `partials/follow-star.html` renders the labeled
  follow/unfollow button on team pages (`teams/term.html`) and every team
  directory entry (`partials/league/team-list.html`). It renders hidden;
  `assets/js/following.js` reveals it and keeps `aria-pressed`, the
  "Follow"/"Following" label and the sidebar panel in sync. Without
  JavaScript no dead control is served.
- **Stable ID on the device**: the followed teams are the team **slugs**
  (the registry ID used by the snapshot and the directories), stored as a
  bounded list (50 teams) through `assets/js/prefs.js` under the versioned
  key `huddlescope:following:v1`. Blocked storage degrades to a
  per-page session instead of failing; the feed page says so.
- **The merged feed**: `/following/` (`layouts/following/list.html`)
  merges recent stories across the followed teams, deduplicated by story
  ID, newest first, with a league filter when the followed teams span
  more than one league. It fetches exactly one bounded public file,
  `/following/index.json` (the `followingIndex` output format, capped by
  `[params.following]` maxStories/maxTeams), on first use only. Stories
  carry only public fields (`i/s/t/at/lg/ts`); teams only `s/n/l`.
- **Empty, removed and disabled**: a fresh browser gets the server-rendered
  empty state; followed teams that no longer publish coverage are reported
  ("One followed team no longer publishes coverage here."), never
  silently dropped; Clear returns the device to the empty state.
- **My teams sidebar panel** (`_default/home.html`): reserved hidden,
  revealed by the script with the followed count, Manage (the directory)
  and View my feed links, and a session-only note when storage is
  blocked. It never fetches the index — only the feed page does.
- Masthead: **Following** joins the server-rendered navigation
  (`hugo.toml` menu weight 26; the Explore disclosure is its narrow-screen
  home).
- Tests: `tests/js/following.test.mjs` (pure helpers: parsing, merging,
  dedup, caps, league labels) and `tests/visual/following.spec.mjs`
  (stars, reload persistence, two teams sharing a story appearing once,
  league filter, removed team, failed fetch retry, blocked storage, and
  **GET-only** network: no account or server writes). The HS-RD-09 block
  in `scripts/site-test.sh` pins the index shape/caps, the hidden-star
  markup and the script hygiene.

### Saved stories and reading history (issue #567)

A reader can bookmark stories and keep a reading history **on the
device** — no account, no server writes:

- **The toggle**: `partials/bookmark-toggle.html` renders the labeled
  save/unsaved button inside the story card slot
  (`partials/story-card.html`), on every rotator slide
  (`partials/featured-rotator.html`) and on the story detail page
  (`stories/single.html` via `partials/story-card.html`). It renders
  hidden; `assets/js/saved.js` reveals it and keeps `aria-pressed` and
  the "Save"/"Saved" label in sync across **every** reference to the
  story on the page. Pages without a snapshot story ID (legacy
  single-source projections) render no control at all, never a dead one.
  It is a `<button>` and the handler calls `preventDefault()`: a
  bookmark can never navigate.
- **Stable IDs on the device**: the saved stories are the snapshot
  **story IDs** (the `data-story` value the cards already carry),
  stored as a bounded list (100) through `assets/js/prefs.js` under the
  versioned key `huddlescope:saved:v1`; the reading history is a second
  bounded list (200) under `huddlescope:history:v1`. Corrupt or hostile
  stored data parses to an empty list (migration, not a crash); blocked
  storage degrades to a per-page session and the Saved page says so.
- **Read headlines**: visiting a story detail page (or clicking through
  to the publisher directly — the click is recorded before the browser
  leaves) marks every card and sidebar entry of that story with
  `data-read="true"`: an underline and a screen-reader "(read)" note,
  **never** reduced contrast.
- **The Saved page**: `/saved/` (`layouts/saved/list.html`) lists the
  saved stories newest first, with relative times and an inline Remove
  button, and shows the bounded reading history with a Clear control.
  It resolves the stored IDs against the public search index
  (`search/index.json`, extended with the story ID field `i` for issue
  #567), fetched on first use only. Stories that left recent coverage
  are reported as a count, never silently dropped.
- **Story images on the saved cards** (issue #638 / HS-044): the saved
  cards render the home-listing thumbnail wherever the story has an
  eligible image (`docs/image-policy.md`). The shared search index stays
  **image-free on purpose**: the global search dialog fetches it on every
  page, so growing it for a handful of bookmarks would tax every visitor
  to solve a problem only bookmarkers have. Instead `assets/js/saved.js`
  resolves each saved story's own shell page (`/stories/<slug>/`, the
  light stubs of issue #624) — at most one fetch per saved ID per page
  session, a bounded concurrency (4), fetched on first render and cached
  — and `assets/js/story-cards.js` reads the `story-media` figure the
  shell already renders back into an image projection
  (`mediaFromFigure`), cloning the credit figcaption through a strict
  allowlist (`cloneCaption`) so the attribution stays byte-faithful.
  A shell that is missing, expired or figure-free (a light stub renders
  no photograph) keeps the text-only card, and a failed remote image is
  removed by `assets/js/media.js` like everywhere else. The alternative
  (a compact `media` map emitted only for the newest N search-index
  entries) was evaluated and rejected: even capped to the newest
  entries, it re-introduces the per-visitor tax the shell fetch avoids,
  and it would duplicate the build-time policy resolution the shell
  already applied. The reading history stays a count line; if it ever
  renders as cards, it resolves its images through this same shell path.
- **Honest counts and the coverage window** (issue #670 / HS-069): a
  story leaves the coverage window (~7 days in production, #622 /
  HS-038) together with its search-index entry, so a bookmark outlives
  its story by exactly the window length. The `/saved/` render records
  the saved IDs the index could not resolve under
  `huddlescope:saved-expired:v1` — a replace-not-append set that
  converges as the window rolls — and the masthead badge subtracts that
  intersection on every page, so the badge agrees with what `/saved/`
  renders instead of counting expired bookmarks. The badge can be
  briefly stale between `/saved/` visits; that is accepted, and the
  GET-only discipline is preserved (no index fetch just for a badge).
  The page carries a standing note about the window next to the list, and
  the expired note grows a sentence pointing at the same fact. The
  expired report itself is unchanged: reported, never silently dropped.
- **The bounded local snapshot** (issue #671 / HS-070): saving a story
  captures a strict text+figure projection of its shell — headline,
  excerpt, first-reported date, first publisher, league, the story-media
  figure's image and credit, and a bounded body (the excerpt plus the
  coverage list's publisher/headline/date text) — under
  `huddlescope:saved-copies:v1`. This **reverses the earlier "never an
  article body" decision** for the snapshot scope only: the copy is
  strict text and figure fields of HuddleScope's own story page, never
  publisher HTML, never sent anywhere (the GET-only discipline is
  intact), capped at 64 KB of body per story and 500 KB in total with
  oldest-first (LRU) eviction, and blocked or quota-exceeded storage
  degrades to the ID-only behaviour with the existing session note.
  `/saved/` renders copies first and falls back to the search index for
  legacy ID-only saves; a story is reported expired only when neither
  carries it. Saving on the story detail page reads the page already on
  screen (zero fetches); saving from a card fetches its shell once;
  the `/saved/` render captures copies for legacy saves off the shell
  fetches the #638 image path already makes (still at most one fetch per
  story per session).
- Masthead: **Saved** joins the server-rendered navigation (`hugo.toml`
  menu weight 27, the Explore disclosure is its narrow-screen home) plus
  a direct masthead action with the reserved count badge
  (`data-saved-count`, hidden at zero).
- Tests: `tests/js/saved.test.mjs` (pure helpers: parsing and corrupt-
  data migration, toggle, history bounds, expiry reporting, labels, the
  issue #638 shell work list), `tests/js/story-cards.test.mjs` (the chip
  resolution, the image-projection resolver and the issue #638 figure
  read-back) and `tests/visual/saved.spec.mjs` (toggles across layouts,
  sync across repeated references, keyboard, reload persistence, read
  marks without contrast loss, external click-through, expiry, corrupt
  data, failed fetch, blocked storage, Clear, **GET-only** network, and
  the issue #638 images: thumbnail markup, the three view modes, the
  once-per-story fetch bound, the failed-shell and failed-image
  fallbacks). The HS-RD-10 and HS-044 blocks in `scripts/site-test.sh`
  pin the markup contract, the story ID field in the search index, the
  image-free search index invariant and the script hygiene.

### Mobile bottom bar and Load more (issue #568)

At **700px and below** a fixed bottom bar carries the five thumb
reach destinations, and paginated listings grow a Load more button —
both progressive on top of the server-rendered site:

- **The bar**: `partials/bottom-bar.html` renders Home, Search,
  Following and Teams as plain links with inline SVG icons and
  server-computed `aria-current`, so it works **without JavaScript**;
  CSS (section 17 of `main.css`) shows it only at `max-width:
  43.75rem` with `env(safe-area-inset-bottom)` padding and reserves
  matching body padding so the bar never covers the end of the page,
  the pager or the footer. The Search tab is the archive link that
  `global-search.js` upgrades in place — a usable fallback destination
  on every browser. The **More** item renders hidden and
  `assets/js/bottom-bar.js` reveals it to open a sheet with the
  remaining Explore destinations (minus Following, which has its own
  tab); Escape, an outside click or a link press closes it, and a
  rotation past the breakpoint closes it too.
- **The compact masthead**: at the same breakpoint the masthead keeps
  its two-row shape (logo row, wrapped navigation row) so the league
  links stay reachable next to the bar.
- **Load more**: `assets/js/load-more.js` upgrades every server-
  rendered `nav.pager` that has a `rel="next"` link (story archive,
  archive months, league story pages, team pages). The button fetches
  the next page's HTML from the same origin (`credentials:
  same-origin`), appends its `.list-grid` entries and updates the
  status to "Showing X of Y". Each page pushes a history state, so
  **Back truncates** the appended pages and restores the reading
  position, **Forward** re-appends cached pages or fetches the missing
  ones, and a failed fetch replaces the button with the plain page
  link. The pages themselves are untouched — issue #506's build-time
  ordering stays authoritative. Scope, sidebar tab
  (`sidebar-tabs.js` now persists through `HSPrefs`) and layout
  (`views.js`) persist on their own.
- Tests: `tests/visual/bottom-bar.spec.mjs` (breakpoint, labels,
  active states, the sheet and its closing rules, 320–430px widths,
  rotation, disabled JavaScript, reserved space, dialog stacking) and
  `tests/visual/load-more.spec.mjs` (appended pages, history states,
  reading position, exhaustion, failed fetch, no-JS pager). The
  HS-RD-11 block in `scripts/site-test.sh` pins the markup contract
  and the script hygiene.

### Story detail dialog (issue #569)

The prototype's story and coverage flow lives on the canonical pages and
is upgraded, never replaced:

- **Coverage grouped by publisher**: the story page's Coverage section
  (`layouts/stories/single.html`) lists every publisher once, with their
  articles inside it in chronological order. A publisher with a single
  article keeps the flat one-link markup from #510/#512, so existing
  pages are unchanged; every link is a real article URL from the snapshot
  — never simulated coverage, never a publisher directory. The pinned
  regression is the HS-RD-12 block in `scripts/site-test.sh` (grouped,
  flat, order, real destinations).
- **The detail dialog**: `assets/js/story-dialog.js` is pure progressive
  enhancement. On a listing, a plain click on a multi-publisher story
  headline fetches the canonical story page from the same origin, parses
  it and moves its `article.story-detail` subtree — league and team
  labels, date, headline, prominent source link, permitted photograph,
  attributed excerpt and the coverage list with its distinct-publisher
  count — into a `role="dialog"` modal (CSS section 18 of `main.css`,
  above the mobile bottom bar). **Without JavaScript** every headline is
  a plain link and the story page is the whole experience; a story URL
  opened directly is the canonical detail view and the script does
  nothing on it; modified clicks (Cmd/Ctrl/Shift/Alt, middle button)
  keep the browser's own behaviour. Opening pushes a history state, so
  **Back closes the dialog**; the close button, an outside click and
  Escape route through the same path. Closing removes the dialog,
  restores the reading position and returns focus to the headline that
  opened it, and Tab stays inside the dialog while it is open. Any fetch
  failure falls back to a plain navigation, and links inside other
  dialogs (the global search results) are never intercepted.
- Tests: `tests/visual/story-dialog.spec.mjs` (opening, content, the
  close/Escape/Back/outside-click rules, focus and scroll restoration,
  modified clicks, direct entry, single-source and no-image stories,
  disabled JavaScript, axe with the dialog open) and
  `tests/js/story-dialog.test.mjs` (the URL and click predicates).

### Light and dark themes (issue #570)

One control in the masthead drives the device theme, and the persisted
choice is applied before the first paint:

- **Token redefinition**: the dark palette lives in one
  `html[data-theme="dark"]` block in `assets/css/main.css` that redefines
  every colour token (canvas `#081421`, surfaces `#102235`/`#182b40`, ink
  `#eef5ff`, accent `#60e1cd`, borders `#263c52`, every status pair and
  both shadows, plus `color-scheme: dark`). The navy masthead and its
  text colours are unchanged, so the logo and the selected controls stay
  legible in both themes. No component is patched and there is no
  `prefers-color-scheme` anywhere — `css-check` enforces both rules.
- **No flash of the wrong theme**: an inline bootstrap right after the
  `<meta name="theme-color">` in `layouts/partials/head.html` reads the
  stored preference synchronously and sets `data-theme="dark"` on `<html>`
  before the stylesheet loads. It is wrapped in try/catch, so a browser
  with blocked storage simply follows the system.
- **The switch**: `assets/js/theme.js` (after `prefs.js`, fingerprinted and
  `defer`) reveals the masthead button — rendered `hidden`, so no-JS users
  never see a dead control — and drives it: a press forces the opposite
  explicit theme (the sun/moon switch), a press on an explicit choice
  resets to the system. The choice persists through `HSPrefs` (scope
  `theme`, key `huddlescope:theme:v1`; values `light`/`dark`, absent for
  system); blocked storage degrades to a session-only choice. The current
  glyph, label and a `role="status"` announcement stay in sync, and while
  the preference is "system" the theme follows OS changes live.
- Tests: `tests/visual/theme.spec.mjs` (the switch incl. disabled JS and
  blocked storage, persistence across navigation, the no-flash bootstrap,
  system changes, explicit-over-system, the dark theme across dialogs,
  directories, the feed status page and article pages, masthead legibility,
  visible focus and axe WCAG 2.2 AA in both themes at 375 px and 1440 px)
  and `tests/js/theme.test.mjs` (normalisation, the switch/reset rules,
  dark resolution); the HS-RD-13 block in `scripts/site-test.sh` pins the
  rendered markup contract (bootstrap before the stylesheet, hidden switch,
  fingerprinted script, token redefinition).

### League sections (issue #313)

- `content/_content.gotmpl` creates one section per entry of the snapshot
  `competitions` index that has one: `/nfl/`, `/ncaa/fbs/`, ... with its
  `stories/`, `teams/` and `conferences/` pages (`layouts/league/`).
- Labels, routes, conferences and states come from the data; templates name
  no competition. `partials/league/` holds the shared pieces (index, labels,
  state note, section navigation, team groups).
- Routes, states and the publication guard: [docs/site-sections.md](../docs/site-sections.md).

### Scoped RSS feeds (issues #441/#442/#443/#444/#445)

- A feed exists exactly where the site represents a **coverage scope**: the
  home page and `/stories/`, each competition overview and story archive,
  each conference, division, team, person and topic page. Everywhere else
  the output chain in `hugo.toml` is HTML-only; each scope page opts in with
  `outputs` in its content adapter.
- Item selection, stable GUIDs, dates and the channel contract live in
  `partials/rss/`. Every feed is capped by `[services.rss] limit` (50).
- Discovery: pages with a feed advertise it with one
  `<link rel="alternate" type="application/rss+xml">` (`partials/head.html`)
  and the shared `partials/rss-link.html`, which renders nothing where no
  feed exists.
- `/rss/` (`content/rss/_index.md`, `layouts/rss/list.html`) lists every
  feed the built site publishes, generated from the rendered pages' own
  output formats, so it cannot drift from the feeds.
- `scripts/rss-validate.py` validates every feed in CI.

Routes, identity and GUID policy, person/topic feed lifecycle, budgets and
troubleshooting: [docs/rss-publication.md](../docs/rss-publication.md).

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

### Story archive, undated stories and search (issue #33)

- The monthly date archive was retired in issue #637 / HS-043 (the 14-day
  content window made `/archive/` a duplicate of `/stories/`): the `month`
  taxonomy is gone, no month page, pagination or feed is generated, and
  `/archive/` plus `/archive/undated/` are static redirect stubs
  (`layouts/redirect.html`: canonical, noindex, meta refresh, visible link)
  to `/stories/` and `/stories/undated/`. Stories without a publication
  date keep their server-rendered home at `/stories/undated/`
  (`layouts/undated.html`), published by the stories content adapter from
  the same `storyPages` projection — always, empty included, so the redirect
  stub resolves. See [docs/static-browsing.md](../docs/static-browsing.md).
- The undated listing's story pages are resolved once per build by
  `partials/stories/undated-stories.html`, read through `partialCached`:
  Hugo renders a list template once per paginator page, so resolving the
  slugs inside `layouts/undated.html` would scan the whole listing on every
  page of it (issue #573, the same trap
  `partials/stories/archive-order.html` records for `/stories/` in
  issue #506). `scripts/site-test.sh` fails if that resolution moves back.
- The search on `/stories/` (`partials/site-search.html` +
  `assets/js/site-search.js`) is a progressive enhancement: the form is
  rendered hidden and one inline script reveals it, the paginated archive is
  the complete no-JavaScript experience, and the browser matches queries
  against the precomputed public index at `/search/index.json` (titles,
  slugs, months — display data only since #637 — never credentials).
  `[params.search] maxEntries` caps the index (newest first); results are
  built with `createElement`/`textContent`, so a headline can never inject
  markup.
- Neither the listings nor the search page publish a feed (`/search/` has
  no HTML output), and both are deterministic: stable sorts (slug, then
  date) keep rebuilds byte-identical.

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
