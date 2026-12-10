# Visual regression, accessibility and deployment smoke tests

Issue #150 (BRAND-07). These checks exist because a change once passed every
Hugo test while the public site stayed on the old design: compiling is not
the same as shipping. Three layers cover the gap:

| Layer | Where | Fails when |
|-------|-------|------------|
| Release integrity | `tests/visual/release.spec.mjs`, CI | a page lacks this build's `huddlescope-build` marker, or references a stylesheet/script/image that is missing or whose bytes do not match its fingerprint/SRI hash |
| Visual + accessibility | `tests/visual/*.spec.mjs`, CI (`Site visual and accessibility` job) | a screenshot differs from its baseline, the page scrolls sideways, the logo/cards/headlines are hidden or overflow, or a WCAG 2.2 AA check fails |
| Public smoke | `scripts/live-smoke.sh`, after every Pages deploy in `publish-site.yml` | `https://huddlescope.github.io/` does not serve the deployed commit with the approved header/hero and matching assets after the retry budget |

`scripts/live-smoke-test.sh` runs the public smoke check offline in CI
against the fixture build and reproduces the failures it must catch: an old
page served after a new deploy (build marker mismatch or missing), a stale
fingerprinted stylesheet, new CSS bytes under an old fingerprint and a page
without the approved hero.

## Contents

- [Fixture site](#fixture-site)
- [Running locally](#running-locally)
- [Updating screenshot baselines](#updating-screenshot-baselines)
- [Accessibility checks](#accessibility-checks)
- [Story photographs: performance and accessibility budgets](#story-photographs-performance-and-accessibility-budgets)
- [Public smoke check after a deploy](#public-smoke-check-after-a-deploy)
- [Stale pages and caching: troubleshooting](#stale-pages-and-caching-troubleshooting)
- [Team directory search and filters](#team-directory-search-and-filters)
- [Publisher directory (issue #409 / UX-08)](#publisher-directory-issue-409--ux-08)
- [League and conference directories (issue #411 / UX-10)](#league-and-conference-directories-issue-411--ux-10)

## Fixture site

`web/fixtures/visual/` holds fixed data with a short headline, a long
real-world RSS headline (with a long publisher name and a URL in the
summary) and a six-publisher story. It contains no demo markers, so it goes
through the **production** build path: the committed v1 artifact
`web/fixtures/visual/snapshot.tar.gz` (synthesized by `internal/fixturegen`,
refreshed under review with `TestCommittedArtifacts -update`) rendered by
`scripts/site-build.sh` (validate → project → clean Hugo build →
`publish verify-html`), using the pinned Hugo from `tools/hugo/go.mod`. The
freshness date and build marker are fixed (`visual-fixture` locally, the
commit SHA in CI; the marker is a `<meta>` tag and never appears in the
screenshots), so the output is the same on every run. The footer year is
masked in screenshots.

## Running locally

Docker is required: the suite runs in the official Playwright image pinned
to the `@playwright/test` version in `tests/visual/package.json`, so fonts
and anti-aliasing match CI.

```bash
make visual-test                                   # build + full suite (linux/amd64, like CI)
bash scripts/visual-test.sh --grep axe             # any Playwright arguments
VISUAL_SKIP_BUILD=1 bash scripts/visual-test.sh    # reuse dist/visual-site
make live-smoke-test                               # offline smoke-check tests
```

On Apple Silicon with a small Docker VM (2 GB), the emulated amd64 Chromium
can be OOM-killed. Either give Docker more memory or run natively with
`VISUAL_PLATFORM=linux/arm64`: every layout and accessibility check is
identical, but screenshots may differ from the amd64 baselines by a few
anti-aliased pixels, so treat screenshot-only failures there as advisory.

Failures leave screenshots, `-diff.png` images and traces in
`tests/visual/test-results/` (`npx playwright show-trace <zip>`). In CI the
same files are uploaded as the `site-qa-<run>` artifact, kept for 7 days.

## Updating screenshot baselines

Baselines live in `tests/visual/__screenshots__/` and are the **linux/amd64**
rendering. After an intended visual change:

1. Run `bash scripts/visual-test.sh --update-snapshots` on an amd64 machine
   (or Docker with enough memory for amd64 emulation), **or** push the change,
   let the `Site visual and accessibility` job fail, download the `site-qa-*`
   artifact and copy each `*-actual.png` over the matching baseline
   (`<page>-<width>.png`).
2. Review the images in the PR diff like any other design change.

Never update baselines to silence an unexplained diff.

## Accessibility checks

For home, both story layouts, sources, About and feed status:

- axe-core with the `wcag2a/aa`, `wcag21a/aa`, `wcag22a/aa` rules (contrast
  included) in light and dark mode at 375 and 1440 px;
- exactly one visible `<h1>`, one `<head>` in the raw HTML and nothing
  head-only inside `<body>`, `lang="en"`;
- the skip link is the first Tab stop and moves focus to `#main-content`;
- every keyboard focus stop has a visible outline or focus ring;
- every link (including publisher/source links) has an accessible name;
- every `<time>` has a valid `datetime`, and card/story dates use `<time>`;
- 200% zoom (640 CSS px) and 200% text size do not scroll sideways;
- with `prefers-reduced-motion: reduce`, no transition or animation runs
  longer than 10 ms and the skip link does not smooth-scroll.

No external or paid service is involved; everything runs in the CI runner.

## Story photographs: performance and accessibility budgets

Issue #324 (BRAND-12). The fixture home mixes a featured story with a
photograph, a ranked story with a thumbnail and a text-only story; one story
page has a photograph and one is text only. `tests/visual/media.spec.mjs`
checks, on top of the suites above (which already run axe, keyboard and
200% zoom on the pages with photographs):

- **Measured page weight.** Each page in `tests/visual/budgets.json` is
  loaded at 375 px as published and again with every photograph unavailable
  (the text-only baseline). Bytes, requests, photograph requests and bytes,
  what the photographs add over the baseline and the cumulative layout
  shift (after scrolling, so lazy photographs load) must stay within the
  budgets; CLS within `maxCLS` (0.1) both with photographs and when they
  fail and are removed. Results go to `tests/visual/perf-results/*.json`,
  to the job summary of every CI run and to the `site-perf-<run>` artifact
  (14 days), passing or not.
- **Lead photograph first.** The featured photograph is `loading="eager"`
  with `fetchpriority="high"`, loaded at the load event without scrolling,
  and requested before every lazy one.
- **No reserved blank space.** At 320, 768 and 1440 px each figure wraps its
  photograph and credit exactly; text-only cards hold no figure or image.
- **Alt, credit and links.** Photographs have empty alt (the feeds carry no
  description, so none is invented), every one is credited, and each credit
  link is `https`, `noopener` and names its target ("image source article").
- **Keyboard.** Every credit link is a Tab stop with a visible focus ring.
- **Media-host outage.** With every photograph request failing, home, story
  and archive pages show every story, no figure or media marker remains and
  nothing scrolls sideways.

Change a budget only with the measurement that justifies it in the PR. The
offline Hugo checks in `scripts/site-test.sh` cover the templates with
all-image, mixed, text-only, invalid (plain http, `javascript:`, no variants,
unknown delivery), revoked (`delivery: none`) and legacy (no delivery mode,
no image key) data.

## Public smoke check after a deploy

`publish-site.yml` runs, after `deploy-pages` succeeds:

```bash
bash scripts/live-smoke.sh --url "$PAGE_URL" --build "$SOURCE_SHA" \
  --attempts 8 --initial-delay 10 --max-delay 120
```

It logs the deployment URL and commit, fetches the homepage with a
cache-busting query and retries with exponential backoff (10, 20, 40, 80,
120… s, about 9 minutes in total) until the page passes; it never relies on a
fixed sleep. It also checks the homepage's story photographs: no empty or
broken frame, every photograph the site serves (`/media/...`) answers with an
image, embedded publisher photographs are `https` (they are not fetched, so a
publisher outage never fails a release) and every credit links to its
original article over `https`. A homepage without photographs passes. When the budget runs out the run **fails**: a deploy that is not
live is not a successful release. The deploy binding is recorded before
this step, so re-running the job after Pages catches up only repeats the
check.

A green `CI` run is not a publication by itself: it only schedules this
workflow. For the three states (compiled, published, live), the commands
that tell them apart and the force-publish command, see
[the publication section of the ops runbook](ops-runbook.md#github-actions-workflow-publish-siteyml).

## Stale pages and caching: troubleshooting

The stylesheet is fingerprinted (`/css/main.<sha256>.css` with an SRI
`integrity` hash): every CSS change ships under a new URL, so a browser can
never combine new HTML with an old cached stylesheet. HTML itself is served
by GitHub Pages with `Cache-Control: max-age=600`, so for up to ten minutes
after a release a browser or proxy may still show the previous page.

1. **Which commit is live?**
   `curl -s "https://huddlescope.github.io/?x=$(date +%s)" | grep huddlescope-build`
   and compare with the commit of the last successful `publish-site.yml` run.
2. **The marker is the new commit but your browser shows the old design:**
   it is your cache. Hard-reload (`Ctrl+Shift+R` / `Cmd+Shift+R`), or open
   DevTools → Network → *Disable cache* and reload. On mobile, open the page
   in a private tab.
3. **The marker is an older commit:** Pages has not switched yet, or the
   deploy did not happen. Check the `Verify live site serves this release`
   step of the publish run; if the deploy was skipped, see the publish gate
   output. Force a publication with
   `gh workflow run publish-site.yml -f publish=true`.
4. **The page is unstyled:** run
   `bash scripts/live-smoke.sh --url https://huddlescope.github.io/ --build <sha> --attempts 1`;
   it reports a missing stylesheet or an integrity mismatch. A mismatch means
   HTML and CSS come from different releases (usually a CDN edge still
   propagating); wait for the 10-minute cache to expire and re-run.

## Team directory search and filters

Issue #406 (UX-05). The team directories (`/teams/`, `/<league>/teams/`)
get a search field and league/subdivision and conference filters from
`web/assets/js/team-directory.js`, a local, dependency-free progressive
enhancement: the controls are rendered `hidden` and shown only once the
script runs, so without JavaScript every team is listed and linked.

- **Complete directory.** `scripts/team-directory-build.sh` (run by
  `scripts/visual-test.sh`) builds `dist/team-directory-site` with every
  NFL, CFL, FBS and FCS team of `conf/teams.yaml` (through the offline
  `huddlescope catalog build`), served on its own port for
  `tests/visual/team-directory.spec.mjs`. It checks the no-JavaScript list,
  search by name and abbreviation (case, accents and punctuation folded),
  combined and dependent filters, that FBS and FCS never leak into each
  other (both have independents with the same conference ID), empty groups
  and results, reset, unchanged destination links, keyboard use, 320 px,
  axe in light and dark mode, and the worst filter update time over the
  whole directory (printed, budget 100 ms).
- **Unit tests.** `tests/js/team-directory.test.mjs` (`node --test
  tests/js/*.test.mjs`, run by `scripts/site-test.sh`) covers normalization, matching
  and filter combinations; `scripts/site-test.sh` also checks the rendered
  markup contract (hidden labelled controls, league-scoped filter values,
  entry attributes, the fingerprinted script only on the directories).

## Publisher directory (issue #409 / UX-08)

`/sources/` is built from `data/sources.json`; its search and filters are
`web/assets/js/source-directory.js`, the same kind of progressive
enhancement (a one-line inline script reveals the form before the cards are
laid out, so it adds no layout shift).

- **Browser tests.** `tests/visual/sources.spec.mjs` runs on the visual
  fixture (`web/fixtures/visual/data/sources.json`): the complete
  no-JavaScript directory, search, league (NCAA covering FBS and FCS, mixed
  feeds once) and status filters together, the empty state and reset, a
  `#source-<feed>` link opening a folded list, keyboard order, RSS and
  status links, the permitted logo (bounded, undistorted, beside the name)
  and a broken logo being removed, and 320 px. The fixture logo's host never
  resolves; `routeLogos` in `tests/visual/pages.mjs` serves it in every
  suite that renders the page.
- **Budget.** `budgets.json` has a `sources` entry: logos count as the
  page's images (lazy, at most one in the first mobile viewport of the
  fixture), and CLS stays within `maxCLS`.
- **Unit tests.** `tests/js/source-directory.test.mjs` covers matching and
  filter combinations; `scripts/site-test.sh` (UX-08) checks every feed is
  listed exactly once in its publisher's card, links, logos, the controls'
  markup and the fallback without `sources.json`.

## League and conference directories (issue #411 / UX-10)

The redesigned directory pages are covered by the same fixture build and the
same Playwright suite as the rest of the site — no parallel pipeline.

- **Screenshot baselines.** `tests/visual/pages.mjs` adds desktop, tablet
  and mobile (1440 / 768 / 375) baselines for the league team index
  (`/nfl/teams/`), a team page (`/nfl/teams/dallas-cowboys/`), the
  conference index (`/nfl/conferences/`), both college subdivisions
  (`/ncaa/fbs/`, `/ncaa/fcs/`) and the division grid of a conference page
  (`/nfl/conferences/nfc/`, which gained the 768 px width). Every PAGES
  entry also runs the horizontal-overflow and section-gap checks at all
  five BRAND viewports, so a directory can never quietly gain a scroll bar
  or collapse two blocks into one.
- **Semantic checks.** `tests/visual/directory.spec.mjs` pairs the pixels
  with DOM invariants: one conference card per conference with its team
  count, division count and anchored division links; one anchored grid per
  division on the conference page; FBS and FCS listing only their own
  conferences and the umbrella page pointing at both; the cards accounting
  for every team in the league index; breadcrumbs that name the current
  page; a visible focus indicator on card links; the reviewed empty state
  on leagues without stories (`/ncaa/`, `/ncaa/fbs/`, `/ncaa/fcs/`,
  `/ufl/`); the disabled and quiet feed states in `/status/feeds/`; and a
  sweep of every internal link and fragment on the directory pages.
- **Budgets.** `tests/visual/budgets.json` carries `league-conference`,
  `league-teams` and `league-fbs` entries measured by `media.spec` on the
  pinned fixture (161,963 B / 7 requests / 2 story photographs over 15 kB
  — the conference page pairs its directory with a news block —, 150,266 B
  / 6 / 0 and 131,897 B / 5 / 0 on the initial mobile load). The team
  index and the subdivision directories carry no photographs, so their
  photo budgets are zero; raise a budget only with a measured run in the
  PR.
- **Commands.** `make visual-test` (CI-shaped linux/amd64) or
  `VISUAL_PLATFORM=linux/arm64 bash scripts/visual-test.sh` locally; add
  `--update-snapshots` only after reviewing the diff.
- **Post-deploy smoke checklist.** After a release, beyond the automated
  live smoke (homepage, photographs, credits), open in order: `/nfl/`,
  `/nfl/conferences/`, `/nfl/conferences/nfc/`, `/nfl/teams/`,
  `/nfl/teams/<a-team>/`, `/ncaa/fbs/`, `/ncaa/fcs/`, `/sources/`,
  `/status/feeds/`. Each must render its directory blocks (conference
  cards, division grids, team links), its breadcrumbs and — for leagues
  without current stories — the reviewed empty state; a fixture or build
  failure shows up here as a missing block, while a live data gap shows up
  as the empty state, which is how the two stay distinguishable.
