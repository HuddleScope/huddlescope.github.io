# HuddleScope site

This directory contains the Hugo source for the HuddleScope web site.

## Structure

- `content/` — Markdown pages and articles (home, stories, sources, about)
- `layouts/` — Hugo templates (base, home, list, single, partials)
- `assets/css/main.css` — responsive, mobile-first styles with dark mode
- `assets/js/main.js` — minimal, no tracking
- `data/` — data files consumed by Hugo (see `README-data.md`)
- `static/` — static assets (favicon, etc.)
- `hugo.toml` — site configuration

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