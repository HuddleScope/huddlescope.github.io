# Story pages

Every story has one canonical page at `/stories/<slug>/` that lists the
reporting of every publisher that covered it, using **metadata only**: no
article bodies, no publisher text beyond the title and summary, and no
image a source's policy does not allow.

Origin: HS-016 (story detail page), issue #26 (lifecycle and aliases),
issue #456 / SNAP-07 (pages generated from JSON instead of Markdown).

## Contents

- [How a story page is built](#how-a-story-page-is-built)
- [Two-tier rendering](#two-tier-rendering)
- [Stable URL](#stable-url)
- [What the page shows](#what-the-page-shows)
- [Lifecycle: active, archived, closed](#lifecycle-active-archived-closed)
- [Aliases and merges](#aliases-and-merges)
- [Known limitations](#known-limitations)
- [Code map](#code-map)

## How a story page is built

1. `export run` clusters the stored articles into stories, applies the
   editorial correction rules and projects one entry per story into the
   snapshot's `storyPages` list (`homepage.json`). The projection carries the
   identity, coverage terms, evidence and its reasons, capped publication
   times, the representative image and the article listing.
2. The Hugo content adapter `web/content/stories/_content.gotmpl` turns each
   entry into a page. **No Markdown is written** to the content tree.
3. `web/layouts/stories/single.html` renders it.

Because the homepage card and the story page come from the same projection,
they cannot disagree. `export audit` checks this on every candidate (see
[evidence-recompute.md](evidence-recompute.md)).

## Two-tier rendering

Issue #624 / HS-040 splits story pages into two tiers inside the same
snapshot window, so the ~14k older story pages stop carrying the full
evidence chrome while every canonical URL stays published:

- **Full story pages** for stories whose last publication (or first, when
  the story has no last) falls inside the newest
  `[params] storiesFullTierDays` (default 5) of the snapshot's
  `generatedAt`. The tier is anchored to the snapshot's own generation time
  — never the build wall clock — so a rebuild of the same snapshot never
  moves a story between tiers.
- **Canonical light stubs** (about 2 KB) for every older story and for
  undated stories: `web/layouts/partials/story-stub.html`, which
  `baseof.html` renders instead of the standard chrome when the story page
  carries `params.tier = "stub"` (set by the stories adapter). A stub keeps
  the headline, the publication dates, the league/team chips, the link to
  the publisher's original article and server-rendered (no-JavaScript)
  navigation back into `/stories/` (or `/stories/undated/` for undated
  stories — issue #637 retired the month archive the stub used to link)
  and the team pages.

The invariants that must hold (issue #620/#623 criteria):

- Canonical story URLs never change; stubs keep `/stories/<slug>/` and the
  merged-identity alias redirects.
- Undated stories keep a reachable page (the stub plus the
  `/stories/undated/` path).
- The search index is built from the same `storyPages` projection and never
  names a story the site does not publish — stubs are published pages.
- All five RSS feed types are unchanged (they never rendered story detail
  pages).

Both knobs live in `web/hugo.toml` (`[params]`): `storiesFullTierDays`
(configurable threshold) and `storiesTwoTier` (set it to `false` to render
every story page with the full layout again — the rollback switch).
Measured effect and the size-gate evidence are in
[performance-budgets.md](performance-budgets.md).

## Stable URL

The slug comes from the **representative article's headline**, not from the
clustering group ID, so the URL stays the same when more sources join the
story:

1. The representative is the earliest article (`PublishedAt`; ties broken by
   the smallest canonical URL).
2. The slug is the normalized headline (`ComputeStorySlugFromHeadline`).
3. `hugo.toml` pins `[permalinks] stories = "/stories/:slug/"`.

The public `storyID` is the representative-derived page key
(`ComputeStoryPageKey`), never the internal group hash. `firstPublished` is
pinned to the representative; `lastPublished` advances with the newest
article and is capped at the snapshot generation time
([publication-timestamps.md](publication-timestamps.md)).

When two entries share a slug, the later one owns it (issue #345).

## What the page shows

For each article: source name, original title, publication time and the
outgoing URL. Articles without a valid URL are omitted, and a failure on one
story never blocks the others (it is quarantined; see the runbook's
[Diagnosing a failed refresh](ops-runbook.md#diagnosing-a-failed-refresh)).

Below the source link, the page shows **one short excerpt** (issue #512):
the publisher's own feed description — the RSS `description` or Atom
`summary` — sanitized at ingestion, normalized to plain text, and truncated
at a word boundary to 280 runes. The representative article's excerpt is
shown first; when it carries none, the next eligible article in the
chronological listing provides it, each with its own publisher attribution.
Empty or headline-only descriptions are skipped, a page with no usable
description renders no excerpt section at all, and the full article body is
never reproduced. The excerpt travels as the optional `excerpt` key on each
projected article, so snapshots without descriptions stay valid.

Evidence badges are described in [evidence.md](evidence.md), images in
[image-policy.md](image-policy.md).

## Lifecycle: active, archived, closed

A story's `status` is `active` (default), `archived` or `closed`:

- `active`: reporting is tracked normally.
- `archived`: no longer tracked; the page shows a "This story is archived"
  banner.
- `closed`: terminal; rendered like `archived`.

The status is a **stored correction rule** (`archive`, `close`,
`reactivate`, by slug), not a clustering behavior. Rules are applied after
clustering and after split/merge corrections. How to write them: runbook,
[Correction rules](ops-runbook.md#correction-rules-story-lifecycle-and-aliases-issue-26).

## Aliases and merges

A merge records an alias: the merged-in story's slug is added to the
surviving story's `aliases`, which Hugo turns into redirects, and the page
lists it under "Merged From". An explicit `alias` rule covers representative
swaps, where the merged page must take over another story's URL.

Alias lists are capped at 20 entries.

## Known limitations

- A merge cannot be undone: the alias stays and the articles are not
  re-split.
- An archive cannot be undone automatically: `reactivate` restores the
  `active` status but does not bring back removed articles.

## Code map

| Path | Role |
|------|------|
| `internal/domain/storypage.go` | Page model, slug, page key and `ArticleExcerpt` (feed-description excerpt rules) |
| `internal/domain/clustering.go` | `StoryStatus`, `StoryAlias`, status and aliases on `StoryGroup` |
| `internal/domain/corrections.go` | Lifecycle and alias rule kinds |
| `internal/application/storypages.go` | Story page projection of a snapshot |
| `internal/application/snapshotrestore.go` | Restore projection: the article listing carries each article's excerpt |
| `web/content/stories/_content.gotmpl` | Content adapter: one page per projected story, and the two-tier pick (issue #624) |
| `web/layouts/stories/single.html` | Full story page template |
| `web/layouts/partials/story-stub.html` | Canonical light stub for stories outside the newest tier (issue #624) |
