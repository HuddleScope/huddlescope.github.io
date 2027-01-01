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
caused it, not after deployment. The production build was measured at
~690 MB before December and ~202 MiB after the shrink levers (see the
2027-01-01 re-measurement below); issue #620 tracked getting it back to
real headroom, which is now done. As an emergency lever (issue #622,
HS-038) the publication supervisor exports a **7-day** routine content window
(`HSC_CONTENT_RETENTION_DAYS: "7"`) instead of the 14-day default, cutting
the story count and the build size while the structural work (#623, #624)
lands; the window goes back to 14 days with measured evidence once the build
is structurally smaller. Issue #653 supplied that evidence (see the
2027-01-01 re-measurement below): the 14-day window fits with wide margin
for the current league set; the flip remains a deliberate ops decision
because peak-season story volume is several times the January rate.

## Static build size

The whole rendered site (`web/public`) is bounded at two build levels. The
number that matters for GitHub Pages is the production build; the fixture
budget is the per-PR guard, because CI never builds the production site
outside the publication workflow.

| Build | Budget | Env override | Enforced by | Baseline |
| --- | --- | --- | --- | --- |
| Fixture build (`scripts/site-test.sh`) | 10 MiB | `SITE_FIXTURE_MAX_BYTES` | `make site-test`, CI `site.yml` and the `cli` job | ~2.5 MB (88 files, Dec 2026) |
| Production build (`publish-site.yml`) | 400 MiB | `SITE_PUBLISH_MAX_BYTES` | the "Verify static build size budget" step, before any Pages upload | 212,314,086 bytes measured 2027-01-01 (7,604 story pages in the 7-day window, run 53146797245); previous baseline 331,276,288 bytes on 2026-12-21 (run 50840672063) |

The production budget started at 64 MiB based on an **unmeasured estimate**
("~7k stories renders well under 10 MB") and blocked every publication run
after it merged (2026-12-18, issue #34's gate). Measurement told a different
story: the rendered site was ~52 KB per story all-in — 16,493 pages plus
2,751 aliases and 3,273 paginator pages for 13,354 stories — so the gate was
raised to 768 MiB as a measured **stopgap**, and **issue #620** tracked
shrinking the build and lowering the gate again. That is now done.

The shrink levers landed one by one, each measured on the production build:

| Lever | Measured effect |
| --- | --- |
| #622 / HS-038 — routine content window 14 → 7 days | 734 MB → ~402 MB (halves the story count; run 50801070012) |
| #623 / HS-039 — paginator depth cap + undated archive path | 557 MB → 492 MB on the same pinned snapshot (−11.8 %) |
| #625 / HS-041 — slimmer shared chrome | −2,826 B per chrome-bearing page (~70 MB across ~26k pages) |
| #624 / HS-040 — two-tier story rendering (≈2 KB stubs outside the newest 5 days) | −85.6 % of story-page bytes on the pinned fixture (stub average 1,948 B) |

Final production measurement (2026-12-21, run [50840672063](https://github.com/HuddleScope/huddlescope.github.io/actions/runs/50840672063),
8,069 stories in the 7-day window, all levers merged): **331,276,288 bytes**
(≈316 MiB) against the 768 MiB stopgap — and 690,135,040 bytes on 2026-12-19
before the levers. `SITE_PUBLISH_MAX_BYTES` is lowered to **400 MiB
(419,430,400 bytes)**: ~27 % headroom over the measured build, ~61 % under
the 1 GB Pages hard limit, and the story count is now bounded by the routine
content window, so the build no longer grows without bound with every
ingested story.

Size grows with the story and scope count, not with time: story pages carry
structured params only (no publisher text, no raw HTML — see
`web/content/stories/_content.gotmpl`). The per-entity listings — team pages,
people/topic pages and the league story archives — bound their paginator
depth at `[params.archive] maxPages` (issue #623 / HS-039), and every feed
and listing is bounded by the caps in `web/hugo.toml` (`[params.archive]
pageSize`, `[params.search] maxEntries`, `[services.rss] limit`). The
universal paths (`/stories/`, `/stories/undated/`) are
intentionally uncapped so the complete archive stays reachable without
JavaScript — that is the remaining page-count floor. (Issue #637 retired
the month pages entirely; `/stories/` and `/stories/undated/` are the
remaining universal paths.) The bulk of the build
is page **count**, not per-page weight: see the measured breakdown in
[issue #620](https://github.com/HuddleScope/huddlescope.github.io/issues/620).

### 2027-01-01 re-measurement: uncompressed size and the 14-day question (issue #653)

The December validation used **compressed** artifact sizes (site-build
56.9 MB, github-pages 21.3 MB). This re-measurement extracts the deployed
artifact and measures what GitHub Pages actually serves.

**Method.** `gh run download 53146797245 -n github-pages` (artifact
18405205446, 21,328,436 bytes compressed — the first fully green publish
run after the #650/#651/#655 fixes), extract, sum file bytes.

**Uncompressed production size: 212,314,086 bytes (202.5 MiB), 12,651
files.** Section breakdown (`du`, KiB): stories 125,340 (7,604 story pages
= 91.1 MB — the newest 5 days render full at ~14.6 KB average, older days
are ~2.1 KB two-tier stubs per #624 — plus 317 `/stories/` paginator pages
= 21.3 MB), people 39,572, ncaa 21,112, nfl 20,888, tags 15,508, the
remaining sections and root files ~8.8k. Against the limits:

| Limit | Usage | Headroom |
| --- | --- | --- |
| 1 GiB Pages hard limit (1,073,741,824 B) | **19.8 %** | **80.2 %** (5.06×) |
| 400 MiB CI gate (419,430,400 B) | 49.6 % | 50.4 % |

**Retention actually in effect (work item 3): not 14 days.** Production
exports the 7-day emergency window (`HSC_CONTENT_RETENTION_DAYS: "7"` in
`publish-site.yml`, issue #622); the 14-day value is only the code default
(#427). Page counts by published date confirm the 7-day window on the
2027-01-01 build: zero story pages before 2026-12-25, then 451 / 861 /
1,048 / 1,214 / 1,190 / 1,282 / 1,277 pages for 12-25 … 12-31 and 319
partial for 01-01.

**14-day projection (work item 2).** The extra 7 days land entirely beyond
the 5-day full-render tier, so they add stub story pages (~2.1 KB each):
≈7 × 1,150 stubs ≈ +17 MB of story pages, ≈+21 MB of `/stories/` paginator
pages (317 → ~630 at ~67 KB), plus growth in the people/tags/league
listings. Bounded estimate: **~260–330 MB**, i.e. ≤ ~31 % of the 1 GiB
limit and under the 400 MiB gate in every variant of the estimate. Story
count at 14 days (~16–18k stories at the January rate) also stays inside
the 30,000-story working-set bound (#650).

**Go/no-go: GO.** The 14-day window fits the current league set with a
measured margin of roughly 3× under the 1 GiB limit and ≥ ~25 % under the
400 MiB gate; no further shrink lever (#623/#624 already merged) is needed
for headroom. Two caveats bound the statement: peak-season story volume is
several times the January rate (re-measure at season peak before the flip,
or raise `SITE_PUBLISH_MAX_BYTES` with evidence first), and every new league
(#317) adds listing pages linearly. Flipping `HSC_CONTENT_RETENTION_DAYS`
back to 14 remains a deliberate ops change with those numbers attached.

The site-chrome lever is measured (issue #625 / HS-041): the shared
partials render without indentation and the repeated inline SVG glyphs
(masthead theme switch, bottom bar) become mask rules in the cached
stylesheet, cutting **2,826 B per page** on the pinned fixture build
(story page 17,973 → 15,147 B; `/nfl/` listing 23,804 → 20,983 B) for a
one-time +3,064 B in `main.css` (105,312 → 108,376). Across the ~26k
chrome-bearing production pages (stories, league/team sections, people,
archive and tag pages) that is **~70 MB** of raw build bytes; the alias
stubs carry no chrome and are unaffected.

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
300 kB, story pages 218 kB, directories and `/sources/` individually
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
