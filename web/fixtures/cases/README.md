# Edge-case fixtures (issue #251 / PUB-05)

Synthetic `homepage.json` variants built by `scripts/site-test.sh`, each in its
own temporary workspace, alongside the full sample in `web/fixtures/`:

| Case | Input | Expected |
|------|-------|----------|
| `empty/` | no stories, no latest articles | site builds, no story cards or story pages, freshness note shown |
| `single-story/` | one story (`top-free-agents-2024`) | one story card, one story page |
| `malformed/` | truncated JSON | Hugo build fails |
| `links/` | homepage links (issue #345): 0, 1, 2 and 5 publishers, duplicate entries of one publisher, an unsafe publisher URL, group IDs that differ from the page slug, a `storyPath` without a page and a legacy story without `storyPath` | multi-publisher headlines, coverage links, By team and Latest entries open the story page (also under a base path); single publishers open the article; a missing page falls back to the article with a build warning; no broken internal links |
| `source-link/` | story headline source link (issue #510): a single-publisher story with two articles from it and a three-publisher story | the "Source · <publisher>" link sits directly below the H1, opens the earliest article (never a publisher directory); a single publisher shows no "View all" anchor and Coverage keeps both of its articles; three publishers show the earliest article plus a "View all 3 sources" anchor to Coverage |
| `teams/` | team pages (issue #31): ships its own story pages (`teams/stories/`); four Chiefs stories scored 95, 80, 70 and 50, the 80 one shared with the 49ers; no Cowboys stories | the Chiefs page ranks the top stories by score and paginates the rest newest first without repeats; the shared story is on both team pages and feeds but rendered once; Cowboys shows the empty state; team pages carry a canonical URL and a team-specific description |
| `leagues/` | league sections (issue #313): ships its own story pages (`leagues/stories/`); NFL, CFL, NCAA with FBS and FCS; one story per league plus a cross-league story (`cfl` + `nfl`); two teams sharing the short name "Lions"; FCS has a team but no story and is off-season | one build creates `/nfl/`, `/cfl/`, `/ncaa/`, `/ncaa/fbs/`, `/ncaa/fcs/` with their stories, teams and conference pages; team pages live at `<league>/teams/<slug>/`; no section, team or conference page lists another league's story; the cross-league story has one page linked from both leagues; quiet, off-season, paused and stale states are explained (derived variants); team, conference and section pages have one H1, a breadcrumb trail of real parent pages and a header naming their competition, conference and division (issue #410; derived variants for missing optional metadata, long names, independents and an enabled or disabled UFL); no broken internal links |
| `rss/` | scoped RSS feeds (issue #442): ships its own story pages (`rss/stories/`); NFL (AFC East/West and NFC North teams, AFC North/South and NFC East/South/West team-less), CFL (East with a team, West without), the NCAA grouping over rendered FBS and FCS (Big Sky plus a same-named "East Division" conference with a team but no story), a suppressed D-III child and a disabled UFL; one cross-subdivision story (FBS+FCS), one cross-division AFC trade (East+West) and one story per suppressed competition | competition overviews, story archives and conference pages publish scoped feeds; the NCAA feed is the union of its rendered children without duplicate GUIDs and never leaks a suppressed child; conferences and divisions exclude out-of-scope stories (the same-named CFL/FCS "East Division" feeds stay separate); division feeds are RSS-only pages linking the conference directory anchor and exist only for divisions with teams; directory pages and suppressed competitions carry no feed; empty enabled scopes are valid empty feeds; the configured limit applies after selection |
| `cards/` | card edge cases (issue #148): six publishers, a very long headline/URL/publisher name, a summary equal to the headline, an empty summary, no publishers, an unverified claim with an unnamed publisher; ranking trends (issue #29): rising, falling, stable and an unknown value | readable cards: `Covered by 6 sources` with four tags and `+2 more`, no repeated or empty summary, an unlinked title without publishers, `Original source` for a missing name, a cautionary unverified card, `Nov 18 · 23:00 UTC` dates, no feed slug, worded trend badges and none for an unknown trend |

`latest.jq` (issue #132) generates synthetic snapshots of any size from the main
sample for the latest-updates tests: 40 stories (at least five latest items, no
repeats across sections) and 24 stories (exactly three unseen stories in
latest). The 3-story main sample covers the small-feed fallback.

They derive from the main sample and keep its demo markers (story IDs, or
`example.com` links in `cards/`), so
they can never pass the demo-marker gate in `snapshot validate` or reach a
production build.
