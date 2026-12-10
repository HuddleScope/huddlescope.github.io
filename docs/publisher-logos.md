# Publisher logos

Issue #407 (UX-06). This page covers how HuddleScope reads the logo a feed
declares for its publisher, which per-source policy decides whether that
logo is recorded and shown, and how the metadata is stored. Showing logos
in the source directory is UX-07; this page describes what that projection
can rely on.

## Contents

- [Principles](#principles)
- [Where logos are read](#where-logos-are-read)
- [The `logo:` policy](#the-logo-policy)
- [Storage](#storage)
- [Diagnostics](#diagnostics)

## Principles

- **The feed's own declaration only.** A logo comes from feed-level
  metadata of the feed HuddleScope already fetches. HuddleScope never
  searches for logos, never generates one, never uses a placeholder and
  never substitutes an item image, an enclosure, an article Open Graph
  image, a favicon service or a web image search.
- **Publisher identity is not an article photograph.** Logos and article
  images ([image-policy.md](image-policy.md)) never mix: a channel image is
  still rejected as an article image (`channel_image`), and no item-level
  image ever becomes a logo.
- **A public logo is not permission.** A logo in a public RSS feed is not
  permission to embed, copy or transform it. Each source has a separate
  `logo:` policy, and only an `allowed` policy records any logo metadata.
- **Logos are optional.** A feed without a usable logo, or a source without
  permission, is ingested, ranked and published exactly as before. A
  missing logo never blocks ingestion or publication.
- **No extra request.** The logo is read from the feed body already fetched.
  No logo or page is downloaded, so there is no extra request per item or
  per source and no paid API.
- **Bounded metadata only.** One reference per source, without history and
  without image bytes. Nothing is stored in Git or as generated data.

## Where logos are read

| Provenance | Feed element | Precedence |
|---|---|---|
| `atom_logo` | Atom `<feed><logo>` | 1 (explicit logo) |
| `rss_channel_image` | RSS `<channel><image><url>` (with its declared `<width>`/`<height>`) | 1 (explicit logo) |
| `atom_icon` | Atom `<feed><icon>` | 2 (icon) |

An explicit logo is preferred over an icon. If the preferred candidate is
rejected (for example, it is plain `http`), the next one in order is used. The
selection is deterministic for the same feed document.

These elements are **not** logos and are never used: the iTunes
`<itunes:image>` artwork, channel-level `<media:content>`, an `<img>` in
the channel description (gofeed's generic `Feed.Image` falls back to all
three, so HuddleScope reads the format-specific elements instead), item
`<media:*>` elements, enclosures, article pages, favicons and JSON Feed
icons.

### Safety checks

A relative reference is resolved against the **final feed URL**, which is
the URL that answered after redirects. The result must be an absolute `https` URL
with a DNS host. Plain `http`, which would be mixed content on the published
site, as well as `data:`, `javascript:` and other schemes, credentials,
IP-literal hosts, non-default ports, URLs over 2048 characters and the feed
URL itself are all rejected. Declared dimensions outside 1–20000 px are
dropped (unknown). Rejections are counted under the stable
codes shared with article images (`unsafe_scheme`, `invalid_url`,
`not_image`, `policy_unknown`, `policy_denied`, `host_not_allowed`).

## The `logo:` policy

Each source in `conf/sources/` may declare it:

```yaml
logo:
  status: allowed            # unknown (default) | denied | allowed
  evidence: https://publisher.example/brand-guidelines
  allowed_hosts: [img.publisher.example, .cdn.publisher.example]
  delivery: none             # none (default) | remote
```

- `status: unknown` (also when the block is absent) and `status: denied`
  record nothing. The feed's logo element is ignored, and `ingest sources
  check` reports it as rejected (`policy_unknown` / `policy_denied`).
- `status: allowed` requires `evidence` (where the publisher permits use of
  its logo: brand guidelines, terms, written agreement) and `allowed_hosts`
  (exact host or `.suffix`). A logo on any other host is rejected. It
  contradicts `acceptable_use: restricted`.
- `delivery` says how an allowed logo may reach the site:
  - `none` (default): metadata only. The logo is recorded but never shown.
  - `remote`: the publisher's own URL is embedded (hotlinked).
    **Privacy trade-off:** every reader's browser then requests the logo
    from the publisher, which sees the reader's IP address, user agent and
    the referring page. Use it only for publishers whose terms permit
    embedding their logo.

  Unknown keys and unsupported values fail configuration loading, so a
  misspelt permission is never silently ignored. Local prepared copies of
  logos are not supported yet: when they are, they will reuse the safe
  media preparation of #322 (public-address/DNS/redirect checks, MIME,
  byte and dimension limits, raster-only output), and only when the policy
  permits copying.

`domain.LogoPolicy.Display` is the single decision the source directory
projection (UX-07, [source-directory.md](source-directory.md)) uses. It returns the stored logo only for an allowed
policy with `delivery: remote` whose hosts still admit it. Otherwise it returns
nothing, and the source is rendered without a logo.

On `/sources/` (issue #409) the logo is shown beside the publisher's name in
a bounded box, scaled to fit without cropping, lazy-loaded with no referrer
and with empty alt text (the name is the heading next to it). A logo that
fails to load is removed, so the name stands alone; nothing replaces it.
Logos are only shown on that page and never take part in ranking.

## Storage

The current logo is part of the per-source quality state
(`source_health`, migration 022), so there is no second source registry.
The table keeps one row per source:

| Column | Meaning |
|---|---|
| `logo_url` | absolute https URL (`''` = no logo) |
| `logo_provenance` | `atom_logo`, `rss_channel_image` or `atom_icon` |
| `logo_width`, `logo_height` | declared size in px, `0` when unknown |
| `logo_observed_at` | when a complete refresh last reported it |

The migration is additive, and existing rows read as "no logo". SQLite and
Turso share the schema. Values are revalidated on save, so an unsafe URL or
an unknown provenance is stored as no logo.

The selected logo travels with the snapshot: the v1 `sources` member carries
an optional `logo` (`url` plus its declared `width`/`height`), re-checked at
`snapshot validate` with the same candidate rules, so publication never
re-reads storage or re-fetches a feed to draw a brand kit (issue #407,
delivered with the SNAP-10 cutover, #459). The published site decides display
at projection time.

### Lifecycle

| Event | Stored logo |
|---|---|
| Complete refresh (200, feed parsed, policy allowed) | replaced by the feed's current logo; removed when the feed no longer declares a usable one |
| 304 Not Modified | kept |
| Fetch failure, backoff or Retry-After skip, poll interval not due | kept |
| `ingest sources check --record` (does not refresh logos) | kept |
| Policy revoked (`unknown`/`denied`) or host no longer allowed | removed on the next ingest run's save |
| Source removed from `conf/sources` (retired) | removed on the next ingest run's save |
| Source disabled | kept (an allowed logo stays available); the source is not polled for it |

Reconciliation runs against every configured source, not only the leagues
selected for the run, so a league-scoped run never drops another league's
logos.

## Diagnostics

`huddlescope ingest sources check --source <id>` adds a `logo` line (and a
`logo` object with `--output json`): the number of feed-level candidates,
the admitted URL and provenance, the policy and delivery, and rejections by
reason. A check never records a logo.
