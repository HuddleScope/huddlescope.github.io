# The archive and search render regression (issue #573)

> **Measurement record.** Figures were measured for issue #573 and are not
> updated automatically; re-measure before relying on them. Issue #637
> retired the monthly date archive the measurements below describe; the
> render-regression guard survives on the `/stories/` and
> `/stories/undated/` listings.

The date archive and the client-side search (issue #33, shipped in #557)
multiplied the Hugo render time of a production-sized snapshot: the site build
job went from about 12.5 s to 185.4 s and then to 265.3 s while the rendered
page count stayed at roughly 10,700. This report records where that time went,
what the fix buys, and how to measure it again. It is the evidence half of
issue #573; the guard that keeps the fix in place is the HS-573 block of
`scripts/site-test.sh`.

**Privacy scope.** Every number below was produced from a synthetic projection
built by `scripts/archive-perf.sh` with `jq` from the committed
`web/fixtures/homepage.json`. No private production payload, URL, row or log
line entered this report, the benchmark script, or any committed artifact.
Production scale is proxied by synthetic story counts, never by exported
production data.

## Contents

- [At a glance](#at-a-glance)
- [The regression](#the-regression)
- [Where the time went](#where-the-time-went)
- [The fix](#the-fix)
- [The paired benchmark](#the-paired-benchmark)
  - [Re-measured on the current main](#re-measured-on-the-current-main)
- [The feature matrix](#the-feature-matrix)
- [What did not change](#what-did-not-change)
- [The regression check](#the-regression-check)
- [How to re-measure](#how-to-re-measure)
- [Still on the table](#still-on-the-table)

## At a glance

11,000 synthetic stories, all published in one calendar month — the shape the
production snapshot has, and the worst case for a month-keyed archive. Median
of three runs per tree, the three trees interleaved inside the run loop.

| Tree | Render | Spread of the three runs | Paginator pages | Pages | Artifact (gzip) |
|------|--------|--------------------------|-----------------|-------|-----------------|
| `e6bf360` — the parent of the #557 merge, no archive and no search | 9.52 s | 8.56–15.57 s | 916 | 11,033 | 3,263 KiB |
| `2450364` — the #557 merge, before the fix | **225.81 s** | 201.18–231.85 s | 1,374 | 11,036 | 4,549 KiB |
| This branch — #557 plus the fix | **11.51 s** | 7.72–16.01 s | 1,374 | 11,036 | 3,482 KiB |

#557 made the render **23.7x slower** than the tree it landed on, and the fix
removes **99.1% of the 216 s it added**: the build comes back to 11.51 s
against the 9.52 s of the tree that predates the feature — inside the spread of
both rows — while still rendering 458 more pages. The pre-fix tree also
published a **1,067 KiB larger** artifact for the same stories, because the
loop that cost the time also emitted its whitespace.

## The regression

Issue #573 was filed against the site build job, not against a page: the
rendered site was correct, the job had simply become minutes slower. The page
count is the tell — 10,681 pages at 12.5 s and 10,662 pages at 185.4 s means
nothing about *what* got slower was being rendered more often, only that each
page got more expensive.

## Where the time went

`web/layouts/archive/term.html` resolved the month's story slugs inline:

```gotmpl
{{ $stories := slice }}
{{ range .Params.stories }}
  {{ with site.GetPage (printf "/stories/%s" .) }}{{ $stories = $stories | append . }}{{ end }}
{{ end }}
```

Hugo executes a list template **once per paginator page**. A month of `n`
stories at `[params.archive] pageSize` (24) renders `ceil(n/24)` pages, and
every one of those pages re-ran the whole month's lookups: `n × ceil(n/24)`
`site.GetPage` calls per build instead of `n`. The archive was therefore
quadratic in the size of its own largest month, while the search index — the
other half of #557 — is one JSON page and is linear.

Issue #573 filed the repeated lookups as a hypothesis, not a diagnosis. It is
confirmed. Template metrics on both trees at the same 2,000 synthetic stories
in one month — same Hugo version, same build flags, same page counts — put the
cost in exactly one template:

| `--templateMetrics` | `2450364` (before the fix) | this branch |
|---------------------|----------------------------|-------------|
| `archive/term.html`, cumulative | **2.13 s** | 329.60 ms |
| `archive/term.html`, average per invocation | **25.35 ms** | 3.92 ms |
| `archive/term.html`, invocations | 84 | 84 |
| `_partials/archive/month-stories.html`, cumulative | — | 43.03 ms |
| `_partials/archive/month-stories.html`, maximum | — | 42.49 ms |
| `stories/list.html`, cumulative (control: already cached, issue #506) | 369.79 ms | 353.31 ms |
| Pages / paginator pages | 2,036 / 249 | 2,036 / 249 |
| Hugo `Total in` | 2,562 ms | 786 ms |

Three things follow. `archive/term.html` is invoked 84 times in both trees and
costs 6.5x more before the fix, with the average — not just the maximum —
dominated by the lookup loop rather than by rendering 24 cards. The new
partial shows the cache working: 84 invocations, 43.03 ms cumulative and a
42.49 ms maximum, so one resolution of the month and 83 hits of a few
microseconds. And `stories/list.html`, which issue #506 already cached, is the
control that barely moves.

Two measurements pin the shape down:

- **The shape of the cost.** Rendering the same 11,000 stories over more
  months is *cheaper* on the pre-fix tree, because the largest month shrinks
  and the quadratic term collapses. Concentrating the stories is what hurts.
  See the concentration rows of the paired benchmark below: 225.81 s in one
  month, 36.42 s in two, 7.08 s in twelve — the same site, the same story
  count, the same page count to within 14 pages.
- **The cache that replaced it.** Template metrics on this branch at 11,000
  stories in one month report `_partials/archive/month-stories.html` with 459
  invocations, 985 ms cumulative and a **983 ms maximum**: one real resolution
  of the month and 458 hits of a few microseconds each. Before the fix there
  was no such partial — the same work sat inside `archive/term.html`, whose
  459 invocations each paid for the whole month.

The repeated loop also emitted its own whitespace: every iteration of a
`{{ range }}`/`{{ with }}` pair inside a template left its newlines and
indentation in the output, so a month page carried one blank line per lookup.
That is why the pre-fix artifact is larger than the fixed one at the same
page count (see the artifact columns below) — a side effect of the bug, not a
behaviour change.

## The fix

The month's ordered slugs are resolved to story pages once per build by
`web/layouts/partials/archive/month-stories.html`, and the term layout reads
them through `partialCached` keyed by the month:

```gotmpl
{{ $stories := partialCached "archive/month-stories.html" . .Params.month }}
```

The key is the month, not a constant: `partialCached` keys on the arguments,
so every month gets its own cached list and a month with 11,000 stories no
longer shares a list with a month of three. The partial keeps the projection's
order (newest first, slug breaking ties) and skips a slug whose story page is
gone — a merged identity, issue #345 — so a month page still cannot link a
missing story.

This is the same remedy, for the same reason, as
`web/layouts/partials/stories/archive-order.html`, which records the identical
trap for `/stories/` in issue #506: Hugo renders a list template once per
paginator page, so anything expensive in it must be cached per build.

## The paired benchmark

`scripts/archive-perf.sh` renders the same synthetic projection against
several trees and reports the median of repeated runs, with the trees
interleaved so a host that slows down while the benchmark runs slows every
tree alike. `HSC_ARCHIVE_REF` names the trees; `-` is the working tree. Every row is the
median of three runs with the three trees interleaved, and the spread column
shows the three runs behind it.
| Stories | Months | Largest month | Tree | Render | Spread | Hugo | Pages | Paginator pages | Disk (KiB) | Gzip (KiB) |
|---------|--------|---------------|------|--------|--------|------|-------|-----------------|------------|------------|
| 11,000 | 1 | 11,000 | `e6bf360` | 9.52 s | 8.56–15.57 s | 9,091 ms | 11,033 | 916 | 114,792 | 3,263 |
| 11,000 | 1 | 11,000 | `2450364` | **225.81 s** | 201.18–231.85 s | 225,480 ms | 11,036 | 1,374 | 166,320 | 4,549 |
| 11,000 | 1 | 11,000 | this branch | **11.51 s** | 7.72–16.01 s | 11,148 ms | 11,036 | 1,374 | 125,928 | 3,482 |
| 11,000 | 2 | 5,500 | `e6bf360` | 5.62 s | 5.12–6.06 s | 5,346 ms | 11,033 | 916 | 114,792 | 3,312 |
| 11,000 | 2 | 5,500 | `2450364` | **36.42 s** | 35.21–42.93 s | 36,161 ms | 11,037 | 1,374 | 146,176 | 4,556 |
| 11,000 | 2 | 5,500 | this branch | **6.26 s** | 6.14–6.31 s | 5,975 ms | 11,037 | 1,374 | 125,936 | 3,546 |
| 11,000 | 12 | 917 | `e6bf360` | 5.88 s | 4.98–6.34 s | 5,636 ms | 11,033 | 916 | 114,788 | 3,482 |
| 11,000 | 12 | 917 | `2450364` | **7.08 s** | 6.79–7.94 s | 6,829 ms | 11,047 | 1,372 | 129,744 | 3,744 |
| 11,000 | 12 | 917 | this branch | **5.69 s** | 5.66–7.33 s | 5,441 ms | 11,047 | 1,372 | 126,032 | 3,728 |

The concentration rows are the diagnosis: the pre-fix tree's cost tracks the
size of its largest month, not the size of the site. One month of 11,000
stories costs 225.81 s; the same 11,000 stories over twelve months cost
7.08 s — 32x less — even though the twelve-month tree renders *more* pages
(11,047 against 11,036) and the same paginator pages. The fix removes the
dependency entirely: 11.51 s, 6.26 s and 5.69 s across the same three
concentrations.

The spread column is the honest part of the table. The pre-fix tree's runs are
tight (201.18–231.85 s) because a 225-second build averages out whatever else
the host is doing; the sub-ten-second rows vary by up to a factor of two
between runs. That is why the claim this report rests on is the ratio — a
225.81 s build against an 11.51 s one is not a noise question — and not the
residual difference between the fixed tree and the pre-#557 tree, whose
spreads overlap.

### Re-measured on the current main

This branch carries a merge of `main`, which since #557 landed also carries the
shared story card (issue #560 / HS-RD-03) and the homepage view modes
(issue #561 / HS-RD-04). The table above predates both, so the pair that
matters for the merge is `main` against this branch, measured the same way —
median of three runs, the two trees interleaved, 11,000 stories in one month:

| Variant | Tree | Render | Spread | Hugo | Pages | Paginator pages | Disk (KiB) | Gzip (KiB) |
|---------|------|--------|--------|------|-------|-----------------|------------|------------|
| both | `main` | **192.68 s** | 181.41–214.11 s | 192,246 ms | 11,036 | 1,374 | 181,020 | 7,368 |
| both | this branch | **11.58 s** | 6.78–19.46 s | 10,909 ms | 11,036 | 1,374 | 142,460 | 6,964 |
| archive | `main` | **154.63 s** | 153.08–172.47 s | 154,374 ms | 11,035 | 1,374 | 180,912 | 7,343 |
| archive | this branch | **6.40 s** | 6.03–6.57 s | 6,151 ms | 11,035 | 1,374 | 142,352 | 6,959 |
| search | `main` | 7.30 s | 5.95–12.40 s | 7,035 ms | 11,035 | 916 | 125,952 | 5,745 |
| search | this branch | 6.41 s | 6.40–9.86 s | 6,140 ms | 11,035 | 916 | 125,952 | 5,734 |
| neither | `main` | 8.00 s | 5.86–12.69 s | 7,546 ms | 11,034 | 916 | 125,844 | 5,719 |
| neither | this branch | 6.60 s | 5.78–9.65 s | 6,311 ms | 11,034 | 916 | 125,844 | 5,733 |

The only difference under `web/` is where the month is resolved, and the
feature matrix says so by itself: with no archive tree the two render alike
(7.30 s against 6.41 s, inside each other's spread), and with one `main`
spends 154.63 s where this branch spends 6.40 s. On the `both` variant the fix
is **16.6x**, taking **181.1 s (94.0%)** off the build. Page and
paginator-page counts are identical in every row, and the artifact gives up
38,560 KiB on disk for 404 KiB of gzip — the whitespace the removed loop
emitted on every page of the month, which compresses away.

```sh
HSC_ARCHIVE_REF="origin/main -" HSC_ARCHIVE_RUNS=3 bash scripts/archive-perf.sh 11000:1
```

## The feature matrix

The same tree with one feature removed at a time, so a pair differs in
exactly one feature and pays the same cost for everything else (story pages,
`/stories/` pagination, league and team pages). All in one month, median of
three runs.

| Stories | Variant | Render | Spread | Hugo | Pages | Paginator pages | Disk (KiB) | Gzip (KiB) |
|---------|---------|--------|--------|------|-------|-----------------|------------|------------|
| 1,000 | both | 0.68 s | 0.67–0.70 s | 440 ms | 1,036 | 123 | 13,404 | 1,704 |
| 1,000 | archive only | 0.66 s | 0.65–0.66 s | 427 ms | 1,035 | 123 | 13,352 | 1,696 |
| 1,000 | search only | 0.64 s | 0.64–0.65 s | 412 ms | 1,035 | 82 | 12,396 | 1,686 |
| 1,000 | neither | 0.63 s | 0.63–0.63 s | 398 ms | 1,034 | 82 | 12,344 | 1,677 |
| 5,000 | both | 2.48 s | 2.44–2.52 s | 2,245 ms | 5,036 | 624 | 58,452 | 2,422 |
| 5,000 | archive only | 2.39 s | 2.35–2.45 s | 2,142 ms | 5,035 | 624 | 58,344 | 2,409 |
| 5,000 | search only | 2.36 s | 2.31–2.50 s | 2,106 ms | 5,035 | 416 | 53,444 | 2,336 |
| 5,000 | neither | 2.16 s | 2.15–2.17 s | 1,926 ms | 5,034 | 416 | 53,336 | 2,315 |
| 11,000 | both | 5.90 s | 5.77–5.91 s | 5,656 ms | 11,036 | 1,374 | 125,928 | 3,478 |
| 11,000 | archive only | 5.51 s | 5.49–5.55 s | 5,267 ms | 11,035 | 1,374 | 125,820 | 3,460 |
| 11,000 | search only | 5.08 s | 5.05–5.23 s | 4,834 ms | 11,035 | 916 | 114,920 | 3,284 |
| 11,000 | neither | 5.03 s | 5.00–5.07 s | 4,773 ms | 11,034 | 916 | 114,812 | 3,274 |

Read the structural columns first, which are exact, and the timing columns
second, which are not: the page and artifact accounting is a deterministic
function of the input, while a sub-ten-second build on a shared host is not —
the differences below are a few hundred milliseconds and the honest reading of
them is their sign and rough size, not their precision. What the matrix says:

- **The archive is what costs.** At 11,000 stories `both` minus `neither` is
  883 ms of Hugo time and `archive only` minus `neither` is 494 ms; the
  search's own 61 ms is one JSON page.
- **The archive's cost is its pagination.** An 11,000-story month adds 458
  paginator pages (916 → 1,374) and 204 KiB of gzip'd artifact. That is the
  feature working as specified — 458 more list pages, each rendering 24 story
  cards — not the regression.
- **The regression is not visible in this matrix** because this matrix is the
  fixed tree. The same cell on `2450364` took 225.81 s (paired benchmark
  above); on this branch it takes 5.90 s.
- The search index is one page at every scale: `search only` and `neither`
  differ by one page (1,035 against 1,034) and by 108 KiB of artifact.

## What did not change

The fix moves where the month's story pages are resolved, not what is
published. Verified against the pre-fix tree at 11,000 stories, two-month and
twelve-month spreads:

- **Archive URLs, pagination and order.** The story-link sequence of every
  `/archive/` page — 463 and 479 month pages respectively, 22,000 links — is
  byte-identical before and after, newest first, with the same `Page i of N`
  pager text.
- **Everything outside the archive.** No file outside `/archive/` differs.
- **Canonical story URLs, the bounded search index and its no-JavaScript
  fallback, and the five RSS families** are untouched by the change; the
  search index is not rendered by any archive layout.
- The only difference in the rendered archive pages is the whitespace the
  removed loop used to emit.

## The regression check

> Issue #637 retired the month pages this check guarded; the same
> invariant now applies to the `/stories/undated/` listing (its HS-573
> block resolves the undated slugs once per build through
> `partials/stories/undated-stories.html`). The rules below describe the
> month terms as they were.

`scripts/site-test.sh` fails the build if the month is scanned once per
output page again. The HS-573 block:

- no layout under `web/layouts/archive/` may call `site.GetPage` — Hugo
  renders it once per paginator page, so a month resolved there is a month
  scanned once per output page;
- `web/layouts/partials/archive/month-stories.html` must exist, and
  `web/layouts/archive/term.html` must read it through
  `partialCached "archive/month-stories.html" . .Params.month` (a constant
  key would make every month share one list);
- no layout may reach the resolver through a plain
  `partial "archive/month-stories.html"` call: an uncached call re-runs the
  month's lookups on every paginator page, which is the same regression by
  another route;
- a 30-story month at `HUGO_PARAMS_ARCHIVE_PAGESIZE=7` must render page 1 and
  pages 2–5, list all 30 stories, list each of them exactly once, keep the
  projection's newest-first order, and stop at page 5. The HS-033 cases have
  two and three stories per month, so this is the shape that exercises a month
  spanning several pages.

The behavioural half reads the month back through `data-story`, the story
identity every card carries (`content/stories/_content.gotmpl` sets it from
the projection's `storyId`). It deliberately does not scrape the headline
markup: the shared story card (issue #560 / HS-RD-03) decides where the
headline points from the publisher count, and the card is shared with the
homepage view modes (issue #561 / HS-RD-04), so a listing test that pinned
either would break on a card change rather than on a regression. A page that
lists no stories is reported as a failure; it is not left to a pipeline that
ends the run silently.

## How to re-measure

```sh
make site-archive-perf                       # 1k / 5k / 11k in one month
# the paired comparison of this report
HSC_ARCHIVE_REF="e6bf360 2450364 -" HSC_ARCHIVE_RUNS=3 HSC_ARCHIVE_VARIANTS=both \
  bash scripts/archive-perf.sh 11000:1 11000:2 11000:12
# the feature matrix
HSC_ARCHIVE_VARIANTS="both archive search neither" \
  bash scripts/archive-perf.sh 1000 5000 11000
```

For the template-metrics hypothesis test, build one workspace per tree and add
`--templateMetrics` (`--templateMetricsHints` adds per-template hints but not
the counts; the counts are what the test needs):

```sh
HUGO=<pinned hugo> $HUGO -s <workspace> --destination <out> --templateMetrics
```

Measurement environment for the recorded run: Apple M1 Pro, darwin/arm64,
Hugo v0.172.1 built from `tools/hugo/go.mod` — the version CI pins — with
`--templateMetrics` off for the timed runs, three runs per cell, jq and gzip
from the host. Use the pinned Hugo (`make site-check-hugo` prints the version
in use): the numbers move between Hugo versions.

The rendered-site checks in `scripts/site-test.sh` and the whole site suite
pass on this branch; the acceptance criterion that asks for archive, search
and RSS to be verified on a normal Pages deploy is a post-merge step and is
tracked in the pull request.

## Still on the table

- **The RSS feeds dominate the remaining template time.** At 11,000 stories
  the template metrics put `_partials/rss/index.html` and
  `_partials/rss/select.html` at the top of the cumulative list — ten outputs
  at about 2.4 s average each, more than the whole archive. That cost predates
  #557 and is unchanged by this fix; issue #573 asked for the regression, not
  for a feed optimisation.
- **The archive's own pagination is now the floor.** 458 paginator pages for
  an 11,000-story month is the feature's cost at `pageSize = 24`. Raising
  `[params.archive] pageSize` would cut it linearly, at the price of longer
  month pages.