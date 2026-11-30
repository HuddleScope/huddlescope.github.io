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

## Commands

- `make site` — build site to `web/public/`
- `make site-test` — verify build (success/failure/idempotency)
- `make site-watch` — local preview server

See [`../README.md`](../README.md) for the full development workflow.