# Article images and publisher image policies

Issue #320 (BRAND-08). This page covers how HuddleScope finds images that
publishers attached to their articles, and how each source's image policy
decides whether one may be used. Persisting images and choosing one per
story (BRAND-09, #321) are described in
[Storage and story selection](#storage-and-story-selection). Rendering them
on the site is later work.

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
- **Metadata only.** HuddleScope keeps the URL, article URL, source ID,
  credit, licence, declared dimensions and provenance. It never downloads or
  stores image files, and it keeps no article bodies.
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

## Per-source policy (`images:` in `conf/sources.yaml`)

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
`stories[].image` (see [web/README-data.md](../web/README-data.md)). Story
pages carry the same image in their `image:` front matter.

## Coverage evidence (2026-12-03)

These are representative enabled sources, measured with `huddlescope ingest
sources check --source <id>`, which sends one feed request and no page
requests. "Items with images" counts items with at least one safe candidate
before the policy is applied. Every source is currently `unknown`, so
**0 images are eligible**. That is deliberate.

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
