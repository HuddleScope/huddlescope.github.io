# Source directory (`sources.json`)

Issue #408 (UX-07). `web/data/sources.json` is the public inventory of every
configured feed, grouped by publisher. `huddlescope export run` writes it
next to `homepage.json`, and the validated site snapshot carries it. The
publisher directory (`/sources/`, UX-08, issue #409; see
[web/README-site.md](../web/README-site.md#publisher-directory-issue-409)) is
built from it.

## Contents

- [What it is built from](#what-it-is-built-from)
- [Publisher identity](#publisher-identity)
- [Sanitizing](#sanitizing)
- [Schema (version `1`)](#schema-version-1)
- [Audit (2026-12-08)](#audit-2026-12-08)

## What it is built from

- **The full validated source registry** (`conf/sources/*.yaml`, the same
  `config.ToDomain()` every command uses). The directory does not use the
  last ingest run. A feed that is disabled, skipped, backing off, failing,
  newly added or never polled is listed exactly like an active one. A
  league-scoped run does not drop the other leagues' feeds.
- **Last-known health, joined by source ID** from the persisted per-source
  state (`source_health`, the same store as `/status/feeds/`). Health never
  adds or removes an entry. When the store is unavailable,
  `health_available` is `false` and every enabled feed is `not_checked`.
  Stored state for a source that was removed from the configuration is
  ignored, so a removed feed disappears and old health cannot bring it
  back.
- **Logos** go through `domain.LogoPolicy.Display` only (see
  [publisher-logos.md](publisher-logos.md)). A logo appears only when the
  policy is `allowed` with `delivery: remote` and the stored URL is still on
  an allowed host.

The file is written on every live export, whatever `HSC_PUBLISH_SITE_DATA`
says (it is configuration, not run diagnostics). A missing health store only
marks the feeds not checked. A validation or write failure fails the export.
The file is rewritten only when its content changes (apart from
`generatedAt`).

`feeds.json` is unchanged: it remains the operational diagnostics of the
latest run for `/status/feeds/`, and its `#feed-<id>` anchors are the same
feed IDs.

## Publisher identity

Feeds are grouped by their configured `publication`, compared exactly
(falling back to `name`, then `id`). Feeds never share a publisher because
they share a domain or a similar name. `id` is a slug of the publication.
When two different publications slugify alike, the later one in sort order
gets `-2`, `-3`, ... so they stay apart. No separate publisher mapping is
kept: `publication` is the single source of truth.
`TestSourceDirectory_CommittedRegistry` (internal/config) fails if two
publications differ only in case or punctuation.

## Sanitizing

- Only the public feed URL is published, as an absolute http(s) URL without
  a fragment.
- A URL with user credentials, a credential-like query parameter (`*key*`,
  `*token*`, `*secret*`, `*auth*`, `sig`, `signature`, `password`, ...) or a
  secret pattern is withheld. `url` is omitted and `url_withheld` is `true`.
- HTTP profile headers, admission rationale, license notes and image or logo
  policy evidence are never exported.
- `SourceDirectory.Validate` re-checks every URL, so a hand-edited or
  tampered file fails the export and `export package` / `export validate`.

## Schema (version `1`)

```json
{
  "version": "1",
  "generatedAt": "2026-12-08T12:00:00Z",
  "health_available": true,
  "summary": {
    "publishers": 79, "feeds": 99, "enabled": 61, "disabled": 38,
    "healthy": 0, "no_updates": 0, "failed": 0, "not_checked": 0,
    "leagues": {"cfl": 4, "ncaa-fbs": 11, "ncaa-fcs": 11, "nfl": 83, "ufl": 3}
  },
  "publishers": [
    {
      "id": "yahoo-sports", "name": "Yahoo Sports",
      "feeds": 3, "enabled_feeds": 3,
      "leagues": ["ncaa-fbs", "ncaa-fcs", "nfl", "ufl"],
      "logo": {"url": "https://…", "width": 144, "height": 40},
      "items": [
        {
          "id": "yahoo-college-football", "name": "…", "url": "https://…",
          "enabled": true, "category": "national", "language": "en",
          "leagues": ["ncaa-fbs", "ncaa-fcs"], "scope": "mixed", "team": "",
          "logo": null,
          "health": {
            "status": "healthy", "diagnosis": "healthy",
            "last_checked": "…", "last_succeeded": "…", "stale": false
          }
        }
      ]
    }
  ]
}
```

- `health.status` is one of `disabled`, `not_checked`, `healthy`,
  `no_updates` or `failed`. It uses the same derivation as `/status/feeds/`
  rows rebuilt from stored state. `diagnosis` is the cross-run
  `SourceDiagnosis` (`outage`, `backing_off`, `quiet`, `unknown`, ...).
- `enabled` is the configured state. It is `false` for a source switched off
  or whose leagues are all disabled. Being enabled is not the same as being
  healthy.
- `summary.leagues` counts feeds per league. A mixed feed counts in every
  league it covers. The status counts plus `disabled` add up to `feeds`.
- Publishers are sorted by name (case-insensitive) and feeds by ID. The
  output depends only on the registry, the stored health and the export
  time, so identical inputs produce identical bytes.
- Optional values are omitted when empty, so `team` is absent rather than
  `""` and `logo` is absent rather than `null`. The example spells them out
  only to show the fields.

## Audit (2026-12-08)

The audit compared the deployed `/sources/` page
(`https://huddlescope.github.io/sources/`, built from `feeds.json`) with the
committed registry.

| | Count |
|---|---|
| Configured feeds (`conf/sources/*.yaml`) | 99 (nfl 82, ncaa 10, cfl 4, ufl 3) |
| Enabled / disabled | 61 / 38 |
| Feed IDs on the deployed `/sources/` | 99 (61 active, 38 paused), identical ID set |
| Duplicate feed IDs | 0 |
| Publishers in `sources.json` | 79 (80 before the correction below) |

Findings and corrections:

1. **No feed is currently missing**, but completeness depended on stored
   health. The export re-projection of `feeds.json` lists every configured
   feed only when per-source health state exists (`len(states) > 0`).
   Without it (new database, health store unavailable or failing),
   `feeds.json` had an empty `feeds` list and `/sources/` rendered no
   sources. `feeds.json` is also only written when `HSC_PUBLISH_SITE_DATA`
   is on. `sources.json` removes both dependencies.
2. **One outlet was split in two.** The 15 disabled per-team PFF feeds used
   `publication: PFF` while the enabled national feed used
   `Pro Football Focus`. The team feeds now use `Pro Football Focus`. They
   are disabled, so no reader-facing story label changes. Multi-feed
   publishers are now: Pro Football Focus (16), Yahoo Sports (3), CBS Sports
   (2), NCAA.com (2) and NFL.com (2).
3. **A keyed URL was public.** The deployed `/sources/` showed the
   `fox-nfl` URL with its `partnerKey` query parameter (already redacted in
   [feed-access-audit.md](feed-access-audit.md)). `sources.json` withholds
   it (`url_withheld`). It is the only withheld URL in the registry.
   `feeds.json` is unchanged by this ticket, and UX-08 moves `/sources/` to
   `sources.json`.

No new configuration was added. Every exported field comes from the
existing registry or the existing health state.
