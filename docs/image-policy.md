# Article images and publisher image policies

How HuddleScope finds the images publishers attach to their articles, decides
whether each one may be used, picks one per story and puts it on the site.
Publisher logos are a separate policy: see [publisher-logos.md](publisher-logos.md).

Origin: issues #320 (BRAND-08, discovery and policy), #321 (BRAND-09,
storage and selection), #322 (BRAND-10, delivery and thumbnails), #323
(BRAND-11, presentation), #324 (BRAND-12, rollout).

## At a glance

```
feed item ──► candidates ──► per-source policy ──► stored metadata
              (rejections      (unknown | denied |    (URL, credit, size;
               counted)         allowed + hosts)       never bytes)
                                                          │
   every export: re-admit under the CURRENT policy ◄──────┘
                         │
                         ▼
              one image per story (deterministic choice)
                         │
          delivery: none ─┼─ remote ─────────────┬─ copy
          (text only)     (embed publisher URL)  (download, resize, serve /media/...)
```

- Every source starts as `unknown`: **no image is used until a reviewed
  change records the publisher's permission.**
- Images are optional. They never affect admission, clustering or ranking,
  and no image problem can fail an export or a publication.
- Revoking a permission takes effect at the next publication, everywhere.

### Common tasks

| I want to… | Go to |
|---|---|
| Allow images for a source | [Per-source policy](#per-source-policy-images-in-confsources), then [Enabling sources](#enabling-sources) |
| Check what a feed offers | `huddlescope ingest sources check --source <id>` ([Changing a policy](#changing-a-policy)) |
| Stop showing one source's photos | [Disabling photographs](#disabling-photographs) |
| Handle a publisher's removal request | [Publisher opt-out or removal request](#publisher-opt-out-or-removal-request) |
| Understand why a story has no photo | [What is rejected](#what-is-rejected), [Limits and failures](#limits-and-failures), [Coverage per source](#coverage-per-source) |
| Tune sizes and budgets | [Prepared thumbnails](#prepared-thumbnails) (`conf/media.yaml`) |

## Contents

- [Principles](#principles)
- [Where images are read](#where-images-are-read)
  - [What is rejected](#what-is-rejected)
- [Per-source policy (`images:` in `conf/sources/`)](#per-source-policy-images-in-confsources)
  - [Changing a policy](#changing-a-policy)
- [Optional article-page lookups](#optional-article-page-lookups)
- [Storage and story selection](#storage-and-story-selection)
  - [What is stored](#what-is-stored)
  - [Checks at every export](#checks-at-every-export)
  - [Choosing one image per story](#choosing-one-image-per-story)
- [Delivery](#delivery)
- [Prepared thumbnails](#prepared-thumbnails)
  - [Download](#download)
  - [Processing](#processing)
  - [Limits and failures](#limits-and-failures)
  - [Where the files live](#where-the-files-live)
  - [Cache](#cache)
  - [Revoking a permission](#revoking-a-permission)
- [Presentation](#presentation)
- [Rollout, verification and disablement](#rollout-verification-and-disablement)
  - [What CI checks on every change](#what-ci-checks-on-every-change)
  - [Coverage per source](#coverage-per-source)
  - [Enabling sources](#enabling-sources)
  - [Verifying production](#verifying-production)
  - [Disabling photographs](#disabling-photographs)
  - [Publisher opt-out or removal request](#publisher-opt-out-or-removal-request)
  - [Coverage evidence (2026-12-03)](#coverage-evidence-2026-12-03)

## Principles

- **The article's own image only.** HuddleScope reads images the publisher
  attached to the article itself. It never searches for images, never
  generates them, never uses stock or team/player substitutes and never
  borrows an image from another story.
- **A public URL is not permission.** Neither is an Open Graph tag. An image
  is eligible only when the source's documented policy allows it. Every
  source starts as `unknown`, and an `unknown` source makes no image
  eligible.
- **Images are optional.** An article with no eligible image is ingested,
  ranked and published exactly as before. There is no placeholder and no
  fabricated image. Images never affect admission, clustering or scoring.
- **No extra request by default.** Images come from the feed that is already
  fetched. Reading article pages is a separate per-source opt-in. It is
  bounded, and a failure never fails the feed.
- **Metadata in the database.** HuddleScope stores the URL, article URL,
  source ID, credit, licence, declared dimensions and provenance. It never
  stores image files in the database or in Git, and it keeps no article
  bodies. Image files are only downloaded during publication, for sources
  whose policy permits copying, and they live only in the publication
  workspace and the published artifacts (see
  [Prepared thumbnails](#prepared-thumbnails)).
- **No league-specific logic.** The model and the extraction rules do not
  depend on the NFL, so they also work for future CFL or NCAA sources.

## Where images are read

Only item-level metadata is read, in this order of preference:

| Provenance | Feed element |
|---|---|
| `media_content` | `<media:content>` whose `medium` is `image`, whose `type` is `image/*`, or (when neither is declared) whose URL has an image extension. This includes `<media:content>` inside `<media:group>`. |
| `media_thumbnail` | Item-level `<media:thumbnail>`, including inside `<media:group>`. |
| `rss_enclosure` | RSS `<enclosure type="image/...">`. |
| `atom_enclosure` | Atom `<link rel="enclosure" type="image/...">`. |
| `description_img` | The first `<img>` in the item description. Only eligible with `description_images: true`. |
| `og_image`, `twitter_image` | `og:image` / `twitter:image` from the `<head>` of the exact article page. Only read with `page_metadata: true`. |

Credit comes from `<media:credit>` and licence from `<media:license>` or
`<media:copyright>`. Both are read at element, group or item level, with
markup stripped and length bounded. Width, height and media type are kept
when they are declared.

### What is rejected

Each rejection is counted under a stable reason code:

| Reason | Meaning |
|---|---|
| `not_image` | Video, audio or other non-image media and enclosures. |
| `unsafe_scheme` | Anything but `https`: `http` would be mixed content on the site, and `javascript:`, `data:` and similar are never allowed. |
| `invalid_url` | Malformed URLs, relative URLs with no article URL to resolve against, credentials in the URL, IP-literal or single-label hosts, non-default ports, control characters or whitespace, or over 2048 characters. |
| `too_small` | A declared width or height under 50 px: tracking pixels, spacers and icons. |
| `article_url` | The "image" is the article URL itself. |
| `channel_image` | The channel or feed logo, or a channel-level Media RSS image. |
| `repeated_across_items` | The same image on at least 3 items and on at least half of the feed: a generic logo or placeholder. |
| `publisher_opt_out` | Media RSS `<media:restriction type="sharing" relationship="deny">`, or for article pages robots `noimageindex`, `none`, `noai` or `noimageai` in a meta tag or the `X-Robots-Tag` header. |
| `policy_unknown`, `policy_denied` | The source's policy does not allow images. |
| `host_not_allowed` | The image host is not in `allowed_hosts`. This covers ad servers and other third-party hosts. |
| `provenance_not_permitted` | A description or page image when the policy has not opted into that kind. |

At most 4 eligible images are kept per article.

## Per-source policy (`images:` in `conf/sources/`)

```yaml
  - id: example-publisher
    url: https://publisher.example/feed.xml
    images:
      status: allowed                  # unknown (default) | denied | allowed
      evidence: https://publisher.example/syndication-terms#images
      attribution: "Photo: <credit> / Publisher"
      allowed_hosts: [images.publisher.example, .cdn.publisher.example]
      transformations: [resize]        # resize, crop, format; empty = embed unchanged
      description_images: false        # also accept the description's <img>
      page_metadata: false             # opt-in og:image / twitter:image lookups
      article_hosts: [www.publisher.example]  # required with page_metadata
      page_metadata_limit: 10          # page requests per fetch (max 25)
      delivery: copy                   # none (default) | remote | copy
      cache: true                      # reuse prepared copies between runs (copy only)
```

- With no `images:` block the status is `unknown`: no image is eligible and
  no request is made.
- `allowed` requires `evidence` (where the publisher permits embedding or
  reproduction), `attribution` (the credit the publisher asks for) and
  `allowed_hosts`. Configuration loading fails without them.
- `denied` records a publisher that forbids reuse or opted out. `evidence`
  may record where that was found.
- `allowed_hosts` and `article_hosts` take lowercase DNS names, either an
  exact host or a `.suffix` that matches the domain and its subdomains.
  Wildcards, schemes, paths, ports and IP addresses are rejected.
- `description_images` and `page_metadata` are rejected unless `status` is
  `allowed`.
- `status: allowed` contradicts `acceptable_use: restricted`, so that
  combination is rejected.
- `delivery` and `cache` are described in [Delivery](#delivery). `delivery`
  other than `none` requires `status: allowed`; `copy` requires the
  `resize` transformation; `cache` requires `copy`.
- Unknown keys are rejected, so a misspelt permission cannot be silently
  ignored.

Admitted images carry the policy's `attribution` and `transformations`, so
later stages know how to credit them and what they may do with them.

### Changing a policy

1. Find the publisher's written terms for embedding or reproducing its
   article images: syndication terms, a licence, or written permission.
   A feed that publishes image URLs does not count.
2. Record that evidence in `evidence:` and the required credit in
   `attribution:`. Restrict `allowed_hosts` to the publisher's own image
   hosts.
3. Run `huddlescope ingest sources check --source <id>` and confirm the
   `images` line shows the expected eligible count.
4. To roll back, set `status: unknown` or `status: denied`. The next export
   drops the source's images everywhere, without a backfill (see below).

## Optional article-page lookups

`page_metadata: true` lets ingestion read `og:image` / `twitter:image` from
the exact article URL of entries whose feed item has no eligible image. The
lookups are hardened:

- Only `https` URLs on port 443 are requested, and only on `article_hosts`.
  Redirects (at most 3) must stay on `article_hosts` over `https`.
- Every connection is checked after DNS resolution. Loopback, private,
  link-local, CGNAT, documentation, benchmarking, NAT64/6to4, multicast and
  reserved addresses are refused. This also covers redirect targets and
  DNS rebinding.
- No proxy is used, there is no cookie jar and no credentials are sent. The
  User-Agent is the source's honest HuddleScope identity.
- Only a `200 text/html` answer is read: at most 512 KiB and only the
  document `<head>`.
- Each fetch makes at most `page_metadata_limit` requests, within a
  60-second budget, through the shared per-host rate limiter. A host that is
  cooling down stops the lookups.
- Failures are counted and logged, never fatal. The entry is ingested
  without an image.

## Storage and story selection

Issue #321 (BRAND-09).

### What is stored

- An entry's admitted images are stored in its story row (`story_data`
  JSON, key `images`). This is bounded metadata only: URL, article URL,
  source ID, credit, licence, declared size, media type, provenance, and the
  policy's attribution and transformations. At most 4 images per entry.
  Image bytes are never fetched or stored.
- No schema migration is needed. Rows written before #321 have no `images`
  key and load without images. Stored metadata is checked again when it is
  read, and invalid entries are dropped.
- A fetch that brings images replaces the stored ones. This is an update,
  even when only the images changed.
- When the source's policy is not `allowed`, the fetch clears the entry's
  stored images.
- When the policy is `allowed` but the fetch brings no image, the stored
  images are kept. This covers transient misses, such as a failed page
  lookup or a feed that briefly drops its media element.
- Retention export and import move `story_data` unchanged, so archived rows
  keep their image metadata.

### Checks at every export

Every stored image is admitted again under the **current** policy of its
source. An image is kept only if all of these hold:

- it still passes the safety checks;
- it belongs to the same source and the same canonical article URL as its
  story row;
- the source is configured and its policy is `allowed`;
- the provenance is permitted and the host is listed.

So revoking a permission, or removing a host, takes effect at the next
export, even for entries that are never fetched again.

### Choosing one image per story

At most one representative image is chosen per story group, and only from
the group's own articles. The ordering is total, so the choice does not
depend on article order:

1. Suitable size first. Declared size of at least 320×160, or an unknown
   size, comes before feed thumbnails.
2. An image of the headline article first.
3. Provenance: `media:content`, then the RSS and Atom enclosures, then
   `media:thumbnail`, then description images, then `og:image` /
   `twitter:image`.
4. Larger declared area.
5. Configured source `priority`, lower first.
6. Article ID, then image URL.

Images are attached after clustering and scoring. Nothing that admits,
groups or ranks articles reads them. A story without an eligible image is
published without an `image` field. There is never a placeholder, an image
from another story, or a team or player image used as a substitute.

The image keeps its own provenance: credit, licence, required attribution,
publisher, and the article it came from. This holds even when the story
headline links to another publisher. The homepage data carries it as
`stories[].image` (see [web/README-data.md](../web/README-data.md)), and the
story page projection carries the same image.

## Delivery

Issue #322 (BRAND-10). `allowed` makes an image eligible, but the publisher's
terms also decide **how** it may appear on the site. `delivery` records
that, and without it no photograph is published:

| `delivery` | What the site does | Use when the publisher's terms permit |
|---|---|---|
| `none` (default) | Nothing. The image stays metadata. | — |
| `remote` | Embeds the publisher's own image URL unchanged (`delivery: remote` in the data). | Embedding (hotlinking), but not copying. |
| `copy` | Downloads the image during publication and serves resized copies from the site (`delivery: local`). | Downloading, storing and resizing copies. Requires `transformations: [resize]`; add `format` to allow re-encoding (WebP or opaque PNG to JPEG). Add `cache: true` only when keeping copies between runs is also permitted. |

Privacy of `remote`: every reader's browser requests the image from the
publisher, which then sees the reader's IP address and user agent, usually
the HuddleScope origin as referrer (the browser default policy), and may set
cookies. Prefer `copy` when the terms allow it. HuddleScope never proxies
images, never works around hotlink protection, and never uses a copy when only
embedding is permitted.

Only images whose source permits a delivery are candidates for a story's
image: a story whose best image may not be shown uses the next one that may,
or none. Every export checks the current policy, so changing `delivery` or
revoking `allowed` takes effect at the next publication.

## Prepared thumbnails

Issue #322 (BRAND-10). For `delivery: copy` sources the publication run
(`export run --media-dir dist/media`, in the `supervisor` job of
`publish-site.yml`) prepares the
chosen story images. Each story image is prepared once; the homepage and the
story page share the files.

### Download

- `https` on port 443 only, to a host in the source's `allowed_hosts`.
  Redirects (at most `max_redirects`) must stay on those hosts over `https`.
- Every connection is checked after DNS resolution: loopback, private,
  link-local, CGNAT, documentation, multicast and other non-public addresses
  are refused, also for redirect targets and DNS rebinding. IP-literal hosts
  are refused.
- No proxy, no cookies, no credentials, no referrer. The User-Agent is the
  honest HuddleScope identity.
- Only a `200` answer declared as JPEG, PNG or WebP is read, and the bytes
  must sniff as the same raster format. SVG and any other active content,
  GIF (animation, tracking pixels), HTML error pages and unknown types are
  refused. At most `max_download_bytes` are read.
- Each image has a `timeout` (DNS, connect, redirects, download); all media
  work of one export has `total_timeout`. Downloads run `concurrency` at a
  time.

### Processing

- The header is checked before any pixel is decoded: images with a side under
  50 px (tracking pixels, icons), a side over `max_edge` or more than
  `max_pixels` pixels (decompression bombs) are refused.
- Variants are produced at the configured `widths` (320, 640 and 960 px by
  default). An image is never upscaled: widths at or above the source width
  are skipped and the source width is used once instead. The aspect ratio is
  kept; nothing is cropped.
- JPEG stays JPEG and PNG stays PNG. With the `format` transformation, WebP
  and opaque PNG become JPEG and transparent images PNG. Without it, a WebP
  image is omitted (the standard library cannot encode WebP, and no extra
  dependency was added for it).
- Re-encoding strips every metadata block (EXIF, GPS, comments).
- Size targets: card thumbnails (widths up to `thumbnail_max_width`, 640 px)
  must fit `thumbnail_max_bytes` (120 KiB), hero variants `hero_max_bytes`
  (250 KiB). JPEG qualities are tried in order until a variant fits. A
  variant that does not fit is dropped, and an image without variants is
  omitted.
- File names are content-addressed: `media/<first 32 hex digits of the
  file's SHA-256>.jpg|png`. The same input always gives the same files and
  paths, and an unchanged image keeps its URL between runs.

### Limits and failures

Images are accepted in homepage order, so the highest-ranked stories get
theirs first. An image is omitted when the export already prepared
`max_images` images or its variants would exceed the media budget
(`budget_bytes`). The outcome does not depend on download order.

Any failure omits that image only, and the story is published as if it had
none: failed or slow downloads, HTTP errors, refused redirects or
addresses, unsupported or malformed files, pixel limits, size targets, the
image limit and the budget. Nothing about media can fail an export or block
a publication.

Every export reports its media work in the export summary (`media`) and as
a workflow notice:

| Field | Meaning |
|---|---|
| `requested`, `prepared`, `cache_hits` | Images asked for, prepared, and reused from the cache |
| `omitted` | Omitted images by reason: `download_failed`, `timeout`, `http_status`, `redirect_refused`, `address_refused`, `unsupported_type`, `too_large`, `too_many_pixels`, `too_small`, `invalid_image`, `format_not_permitted`, `over_size_target`, `image_limit`, `budget_exhausted`, `write_failed` |
| `downloads`, `downloaded_bytes` | Requests made and bytes downloaded from publishers |
| `variants`, `generated_bytes`, `budget_bytes` | Files produced, their total size, and the budget |
| `duration_ms` | Time spent on media |

The limits live in [`conf/media.yaml`](../conf/media.yaml) (`HSC_MEDIA_FILE`).
An unknown key or an invalid value fails `export`.

### Where the files live

- `export run` writes the variants to `dist/media` in the publication
  workspace and removes files there that the export did not use.
- `export run --json-artifact` puts exactly the variants the stories
  reference into the v1 snapshot under `media/`, each checksummed in
  `manifest.json` (SNAP-08). `snapshot validate` fails on a missing,
  unreferenced, renamed or malformed variant.
- `scripts/site-build.sh` places them into the build's `static/media`
  (`snapshot project --media-dir`), so they are served at `/media/...` from
  the Pages artifact. Variants never
  come from the source tree: `web/static/media` is ignored by Git and never
  copied into a build.
- No image file is ever committed, stored in Turso or uploaded to another
  host, and there is no other deployment workflow.

### Cache

With `cache: true`, prepared variants are kept between publication runs in
`dist/media-cache`, saved and restored with the GitHub Actions cache of the
main branch. The cache stores resized copies; nothing is ever served from
it. An entry is reused only when:

- the source's policy still says `delivery: copy` and `cache: true`;
- it belongs to the same image URL and source, and was prepared with the
  same widths, targets, qualities and format permission;
- it is younger than `cache_max_age` (7 days by default);
- every file still matches its checksum, size, pixel size and current size
  target.

Anything else is downloaded again. At the end of each export, every entry the
export did not use is deleted, so the cache never holds more than one export
needs, and a revoked permission or a story that left the homepage leaves
nothing behind.

### Revoking a permission

Set `delivery: none` (or `status: unknown` / `denied`). At the next
publication the source's images are no longer candidates, their variants are
not packaged, and their cache entries are deleted. The deployed site then
contains none of them.

> **Manual recovery caveat.** A recovery by `snapshot_digest` republishes the
> images inside that older artifact. Structural validation (`snapshot
> validate`) does not re-check them against the current policy; run
> `snapshot validate --admission`, which fails closed on variants a
> publisher's current policy no longer permits (the v1 port of the retired
> `export validate --admission`, issue #459). Before recovering to an
> artifact older than a revocation, check it does not carry the revoked
> source's images.

## Presentation

Issue #323 (BRAND-11). The site shows a story's image with one template
component; see [web/README-site.md](../web/README-site.md#story-photographs-issue-323).
A story without a deliverable image is laid out as text, with no reserved
space, and image availability never changes the featured story or the
order of stories.

## Rollout, verification and disablement

Issue #324 (BRAND-12). Photographs are an optional enhancement. A story,
an export and a publication never depend on them, and image coverage may be
zero.

### What CI checks on every change

| Layer | Check |
|---|---|
| Go (`make test`) | Mixed, all-text and failed-preparation exports publish the same stories in the same order. A revoked or unknown policy gives zero images, not a failure. The per-source coverage report is tested (`internal/application/imagecoverage_test.go`). |
| Snapshot | Variants are packaged, checksummed and validated (`internal/snapshotv1`, `internal/snapshotv1/archive_test.go`). A snapshot without images or delivery still restores and builds. |
| Hugo (`scripts/site-test.sh`) | Pages with no images, mixed images and all images. Invalid images (plain `http`, `javascript:`, local without variants, unknown delivery), revoked images (`delivery: none`) and legacy images (no delivery) render as text-only cards, and the order never changes. |
| Browser (`tests/visual`) | Screenshots at 320 to 1440 px, axe WCAG 2.2 AA, keyboard and 200% zoom. Also measured page weight and CLS against `tests/visual/budgets.json`, the eager lead photograph, no reserved blank space, alt, credit and links, and a simulated media-host outage. See [visual-testing.md](visual-testing.md#story-photographs-performance-and-accessibility-budgets). |
| Release smoke (`scripts/live-smoke.sh`) | No broken frames, photographs served by the site resolve, credits link to the original article over `https`, and a text-only release passes. |

### Coverage per source

Every export records `image_coverage` in the export summary. `publish-site.yml` also prints it as an *Image coverage*
notice. It holds counts per source ID only, with no URLs or secrets:

| Field | Meaning |
|---|---|
| `stories`, `stories_with_image` | Published homepage stories, and how many show a photograph |
| `sources.<id>.articles` | The source's articles in published stories |
| `discovered` | Those articles carrying at least one image candidate, before any policy |
| `eligible` | Those articles with an image the current policy admits and the export can deliver |
| `selected` | Stories whose representative image came from the source |
| `delivered` | Stories published with the source's image |
| `failed` | Selected images that could not be prepared, whose stories were published as text (the reasons are in `media.omitted`) |

Coverage is evidence for rollout decisions. It is **never a release gate**:
no minimum percentage is required, and zero is a valid result.

### Enabling sources

1. Start with a small set of sources whose terms permit the use, ideally
   ones with high `discovered` counts and a `media:credit`. Record the
   publisher's terms in `evidence:`. A public image URL is not permission.
2. Enable each source in its own reviewed change to `conf/sources/`
   (`status: allowed`, `allowed_hosts`, `attribution`, `delivery`).
3. After the next publication, read the *Prepared images* and *Image
   coverage* notices. Expand to more sources only when `failed` and
   `media.omitted` stay low and the production checks below pass.

### Verifying production

After the first publication with an enabled source:

1. The *Verify live site serves this release* step passed. It reports how
   many photographs it checked, for example `2 story photograph(s) (2
   served, 0 embedded)`.
2. Open the homepage and one story page with a photograph and one without.
   Check that each credit names the publisher and links to the original
   article, that cards without a photograph keep a text-only layout with no
   empty frame, and that the featured story is the same as the ranking says.
3. Simulate a media-host outage in the browser: DevTools → Network →
   *Block request URL* with `*/media/*` (and the publisher image host for
   embedded photographs), then reload. Every headline and link stays
   visible and the photographs disappear without leaving frames. CI runs
   the same simulation on every change.
4. A media outage during **publication** omits the affected images
   (`media.omitted.download_failed` / `timeout`) and still publishes. The
   last-known-good Pages protection is unchanged, because media problems
   never fail an export. Only an inconsistent snapshot (for example a
   referenced variant missing from the artifact) fails `snapshot validate`,
   and that keeps the current deployment.

### Disabling photographs

- **One source:** set its `delivery: none`. Its images stay metadata only
  and disappear at the next publication.
- **Every source:** set `delivery: none` on every source with an `images:`
  block. This needs no code or template change. The site then renders
  text-only cards, which CI tests on every change.
- **Immediately:** after merging the change, run
  `gh workflow run publish-site.yml -f publish=true` instead of waiting for
  the next scheduled run.

### Publisher opt-out or removal request

1. Set the source's `status: denied`. Add the date and the request
   reference in `evidence:`, but not personal data.
2. Merge, then run `gh workflow run publish-site.yml -f publish=true`. The
   export stops selecting the source's images. Its variants are no longer
   packaged or served, and its cache entries are deleted (see
   [Revoking a permission](#revoking-a-permission)).
3. Confirm that the *Image coverage* notice shows `selected: 0` for the
   source. Also confirm that `curl -s https://huddlescope.github.io/ | grep -c
   '<publisher image host>'` prints 0 for embedded images.
4. Older snapshot artifacts still hold the images, and a manual recovery
   does not re-check them (see the caveat in
   [Revoking a permission](#revoking-a-permission)). Do not recover to an
   artifact from before the request.

### Coverage evidence (2026-12-03)

Dated record, kept for context. These are representative enabled sources, measured with `huddlescope ingest
sources check --source <id>`, which sends one feed request and no page
requests. "Items with images" counts items with at least one safe candidate
before the policy is applied. Every source is currently `unknown`, so
**0 images are eligible**. That is deliberate.

> **Update 2026-12-14.** A full census of every registered feed (one request
> per source, `ingest sources check` semantics) found 49 feeds attaching safe
> https article images. **45 enabled sources** were given
> `status: allowed` + `delivery: remote` (the publisher's own https URL is
> embedded unchanged; no bytes are downloaded): the six original
> (`theguardian-nfl`, `bbc-american-football`, `cbs-nfl`, `skysports-nfl`,
> `official-phi`, `official-kc`), the remaining 30 official NFL team feeds
> (`static.clubs.nfl.com`), `bleacherreport`, `sportsillustrated`,
> `frontofficesports`, `awfulannouncing`, `pft-nbc`, `pfn` (with the
> `description_images` opt-in), `3downnation` (CFL), `saturdayblitz` and `on3`
> (NCAA). Re-measured the same day: 100% of items eligible, zero rejections
> beyond non-image enclosures.
>
> Operator decision: a publisher that attaches the article photograph to its
> own public RSS feed permits HuddleScope to link (embed) that URL; the policy
> records each source's feed evidence, hosts and attribution in
> `conf/sources/`.
>
> Left as `unknown`: `yardbarker-nfl` (plain `http` URLs, `unsafe_scheme`)
> and the feeds whose images are `description_img`-only without review
> (`ncaa-com-fbs`, `ncaa-com-fcs` — both disabled and
> `acceptable_use: restricted`). The disabled feeds with images
> (`sportsnet-cfl`, `radio-canada-football`, `journaldemontreal-alouettes`,
> `cbs-college-football`, `hbcugameday`, `fox-nfl`) are all
> `acceptable_use: restricted`, so their policies cannot be `allowed`; they
> need a terms review before any re-enablement.
>
> Update 2026-12-15: the bulk wave ([feed-recovery.md](feed-recovery.md))
> enabled several of these feeds on operator decision; their image policies
> stay as recorded here until a terms review says otherwise.

| Source | Items | Items with images | Found in | Credit / licence | Notes |
|---|---:|---:|---|---|---|
| theguardian-nfl | 20 | 20 | `media_content` (several sizes) | `media:credit` on every image | `i.guim.co.uk` |
| bbc-american-football | 48 | 48 | `media_thumbnail` | none | `ichef.bbci.co.uk`, 240 px wide |
| cbs-nfl | 36 | 36 | `rss_enclosure` | none | `sportshub.cbsistatic.com` |
| skysports-nfl | 20 | 20 | `rss_enclosure` | none | `e0.365dm.com` |
| official-phi | 100 | 100 | `media_content`, `rss_enclosure` | none | `static.clubs.nfl.com` |
| official-kc | 20 | 20 | `media_content`, `rss_enclosure` | none | `static.clubs.nfl.com` |
| pfn | 50 | 50 | `description_img` only | none | Needs `description_images` |
| yardbarker-nfl | 20 | 0 | (`media_content`) | `media:credit` | All 20 rejected as `unsafe_scheme` (plain `http` URLs) |
| espn-nfl | 29 | 0 | — | — | No image metadata |
| yahoo-sports-nfl | 50 | 0 | — | — | No image metadata |
| pfrumors | 15 | 0 | — | — | No image metadata |
| walterfootball | 10 | 0 | — | — | No image metadata |
| pff | 25 | 0 | — | — | No image metadata |
| arrowheadpride (SB Nation) | 10 | 0 | — | — | No image metadata |

Findings:

- Most national and official team feeds attach an article image. The feed
  metadata alone would cover them, with no page request.
- Credit is rare. Only the Guardian and Yardbarker feeds carry
  `media:credit`, so the policy's `attribution` is the main credit source.
- No feed checked carries a machine-readable licence (`media:license` or
  `media:copyright`). Permission therefore has to come from documented
  publisher terms recorded in `evidence:`. None has been recorded yet, so
  every source stays `unknown`. Enabling a source is a separate, reviewed
  change.

> **Published example (2026-12-14).** The sources enabled by the update
> above are live. Checking the production homepage on 2026-12-14, the story
> cards with an eligible photograph render it with a credit that links to the
> source article. Story pages present the same approved image as a detail
> figure (see [Presentation](#presentation)). Permitted, disallowed and
> broken images, and the mobile and desktop layouts, are exercised by the
> unit tests and the visual suite (`tests/visual/media.spec.mjs`), which also
> confirm a missing or blocked image leaves readable text with no broken icon
> or empty frame.
