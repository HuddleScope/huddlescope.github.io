# Performance budgets (issue #34 / HS-034)

The budgets that keep HuddleScope inside the GitHub Pages free tier, where
each one is enforced, and how to re-measure them. Every budget here is a
number with a measured baseline; raising one requires measured evidence in
the pull request (the same rule `tests/visual/budgets.json` follows).

## Contents

- [GitHub Pages limits](#github-pages-limits)
- [Static build size](#static-build-size)
- [Page weight](#page-weight)
- [RSS feed sizes](#rss-feed-sizes)
- [CI performance](#ci-performance)

## GitHub Pages limits

The site is served by GitHub Pages on the free plan. Official limits
(https://docs.github.com/en/pages/getting-started-with-github-pages/github-pages-limits,
re-verified December 2026):

| Limit | Value |
| --- | --- |
| Published site size | **1 GB** (hard) |
| Source repository size | 1 GB recommended |
| Bandwidth | 100 GB/month (soft) |
| Pages deployments | timeout after 10 minutes |

Exceeding the published-size limit means the site may stop being served.
The budgets below catch pathological growth (a committed media regression,
an unbounded listing, a feed that grew past its cap) on the machine that
caused it, not after deployment. Note that the production build is not far
under the limit yet: it is measured at ~690 MB (see below) and issue #620
tracks getting it back to real headroom. As an emergency lever (issue #622,
HS-038) the publication supervisor exports a **7-day** routine content window
(`HSC_CONTENT_RETENTION_DAYS: "7"`) instead of the 14-day default, cutting
the story count and the build size while the structural work (#623, #624)
lands; the window goes back to 14 days with measured evidence once the build
is structurally smaller.

## Static build size

The whole rendered site (`web/public`) is bounded at two build levels. The
number that matters for GitHub Pages is the production build; the fixture
budget is the per-PR guard, because CI never builds the production site
outside the publication workflow.

| Build | Budget | Env override | Enforced by | Baseline |
| --- | --- | --- | --- | --- |
| Fixture build (`scripts/site-test.sh`) | 10 MiB | `SITE_FIXTURE_MAX_BYTES` | `make site-test`, CI `site.yml` and the `cli` job | ~2.5 MB (88 files, Dec 2026) |
| Production build (`publish-site.yml`) | 768 MiB | `SITE_PUBLISH_MAX_BYTES` | the "Verify static build size budget" step, before any Pages upload | 690,135,040 bytes measured 2026-12-19 (13,354 stories, run 50471038215); ~52 KB per story |

The production budget started at 64 MiB based on an **unmeasured estimate**
("~7k stories renders well under 10 MB") and blocked every publication run
after it merged (2026-12-18, issue #34's gate). Measurement told a different
story: the rendered site is ~52 KB per story all-in — 16,493 pages plus 2,751
aliases and 3,273 paginator pages for 13,354 stories — so the gate was raised
to 768 MiB with the measured number above as evidence. That is only ~75% of
the 1 GB hard limit and it grows with every ingested story, so it is a
stopgap, not a ceiling: **issue #620** tracks shrinking the build (paginator
depth, site chrome, an archive rendering policy) and lowering this budget
again once the build is measurably smaller.

The shrink levers landed one by one: #623 (PR #627) capped the paginator
tree (557 MB → 492 MB measured), #625 (PR #630) slimmed the repeated chrome
(≈70 MB across ~26k pages), and **#624** (HS-040) renders stories outside
the newest `[params] storiesFullTierDays` as canonical ~2 KB stubs. Measured
on the pinned fixture (2026-12-21, same snapshot built twice, full layout
vs stub tier): the four story pages went 54,107 B → 7,790 B (−85.6 %), stub
average 1,948 B; at the current production counts that is ≈18 MB of stubs
plus ≈85 MB of full pages for the newest tier, against the 293 MB the
`/stories/` tree measured in #620's breakdown. The gate stays at 768 MiB
until **#620** closes with one final production measurement and a single
evidence-backed reduction.

Size grows with the story and scope count, not with time: story pages carry
structured params only (no publisher text, no raw HTML — see
`web/content/stories/_content.gotmpl`). The per-entity listings — team pages,
people/topic pages and the league story archives — bound their paginator
depth at `[params.archive] maxPages` (issue #623 / HS-039), and every feed
and listing is bounded by the caps in `web/hugo.toml` (`[params.archive]
pageSize`, `[params.search] maxEntries`, `[services.rss] limit`). The
universal paths (`/stories/`, the month pages, `/archive/undated/`) are
intentionally uncapped so the complete archive stays reachable without
JavaScript — that is the remaining page-count floor. The bulk of the build
is page **count**, not per-page weight: see the measured breakdown in
[issue #620](https://github.com/HuddleScope/huddlescope.github.io/issues/620).

The site-chrome lever is measured (issue #625 / HS-041): the shared
partials render without indentation and the repeated inline SVG glyphs
(masthead theme switch, bottom bar) become mask rules in the cached
stylesheet, cutting **2,826 B per page** on the pinned fixture build
(story page 17,973 → 15,147 B; `/nfl/` listing 23,804 → 20,983 B) for a
one-time +3,064 B in `main.css` (105,312 → 108,376). Across the ~26k
chrome-bearing production pages (stories, league/team sections, people,
archive and tag pages) that is **~70 MB** of raw build bytes; the alias
stubs carry no chrome and are unaffected. Issue #620 collects the final
production measurement and lowers `SITE_PUBLISH_MAX_BYTES` with that
evidence.

Re-measure locally (fixture build, never touches `web/`):

```bash
TMP=$(mktemp -d) && cp -R web "$TMP/web" \
  && cp web/fixtures/{homepage,feeds,sources}.json "$TMP/web/data/" \
  && hugo -s "$TMP/web" --quiet && du -sh "$TMP/web/public" && rm -rf "$TMP"
```

The production number is in every `publish-site.yml` run log
("Static build size: N bytes").

## Page weight

Per-page transfer budgets (bytes and requests on the initial mobile load,
CLS) live in `tests/visual/budgets.json` and are enforced by
`media.spec.mjs` on the visual fixture build in CI. Current caps: home
299 kB, story pages 217 kB, directories and `/sources/` individually
capped — every raise is recorded with its measured evidence in the file's
`$comment`. Details: [visual-testing.md](visual-testing.md#story-photographs-performance-and-accessibility-budgets).

## RSS feed sizes

Each feed carries at most 50 items (`[services.rss] limit`), so the total
stays linear in the scope count. CI-enforced fixture budgets: largest
single feed 64 KiB (`RSS445_MAX_BYTES`), all feeds combined 1 MiB
(`RSS445_TOTAL_BYTES`). Details and the `rss-validate.py report`
re-measurement: [rss-publication.md](rss-publication.md#performance-baseline-and-budgets).

## CI performance

CI wall-time targets and the measured results live in
[ci-performance.md](ci-performance.md). Like the other budgets, these are
goals documented there, not blocking checks — hosted-runner timings are
too noisy to gate on.
