# Feed source onboarding (any league)

How a new RSS/Atom feed is registered for the NFL, the CFL, NCAA FBS/FCS or any competition in `conf/leagues.yaml`
(issue #310, ML-05). Registration is configuration only: every source goes through the same fetch loop, with the same
conditional requests (ETag / `304 Not Modified`), timeouts, per-host rate limiting, `Retry-After` cooldowns and
failure backoff. A new league never gets its own fetch code.

## Registration model

| Field | Meaning |
| --- | --- |
| `leagues:` | The competitions the source may cover: league IDs or groupings (`ncaa` = FBS and FCS). Omitted = the registry `default`. They are classification hints, never a classification ([leagues.md](leagues.md)). |
| `scope:` | `dedicated`: the publisher scopes the endpoint to exactly one competition (one `leagues:` entry). `mixed`: several competitions or sports; every entry is classified on its own ([competition-classifier.md](competition-classifier.md)). Omitted = `dedicated` for a dedicated `admission`, else `mixed`. |
| `team:` | The team of a team feed: abbreviation, slug or team ID from `conf/teams.yaml`. It must name exactly one team of the source's leagues. |
| `language:` | BCP-47 tag (`en`, `en-CA`, `fr-CA`). |
| `publication:` | The publisher name readers know, shown on cards. |
| `priority:` / `league_priority:` | Polling order (lower first). `league_priority: {cfl: 1}` overrides `priority` when that league is polled. |
| `enabled:` | `false` keeps the source registered and visible but never polled. A source whose leagues are all disabled in `conf/leagues.yaml` is not polled either. |

**One endpoint, one source.** If a publisher's feed covers several leagues, register it once and list all of them in
`leagues:`. It is then fetched once per run, never once per league. `config check` rejects two sources with the same
endpoint (scheme and host case, default ports, trailing slashes and fragments are ignored; the query string is kept).

`huddlescope config check` also rejects:

- unknown competitions in `leagues:` or `league_priority:`;
- a `league_priority:` league the source does not cover;
- `scope: dedicated` with more than one competition, `scope: mixed` with a dedicated admission, and
  `scope: dedicated` on an all-sports feed;
- an unknown or ambiguous `team:`;
- a malformed `language:`.

## Checklist

Do every step before setting `enabled: true`. Record the results, with dates, in the source's comment in
`conf/sources/` or in [feed-recovery.md](feed-recovery.md).

1. **Actual HTTP response.** Run `huddlescope ingest sources check --source <id> --include-disabled` from the
   deployment environment. Record the status, the final URL after redirects, the content type and `Retry-After`. Never
   work around a 401/402/403, a challenge page or a `robots.txt` disallow: the source stays disabled.
2. **RSS/Atom parsing.** The same check must report `parseable` and a non-zero item count. A malformed feed is not
   repaired by hand.
3. **Sample item relevance.** Read at least 20 items. For `dedicated`, all of them must be about the declared
   competition. Otherwise use `mixed`. Run `huddlescope relevance shadow` and look at what the competition classifier
   would accept for each league.
4. **Dates.** Items carry publication dates in a format the parser reads. Note how fresh the newest item is. A feed
   with no dates or stale dates is not registered.
5. **Acceptable use.** Find the publisher's RSS terms, terms of use and `robots.txt`, then set `acceptable_use` and
   `license`. A reachable URL is not permission. Only headlines, sanitized summaries and links are published, never
   full article copies. Images follow [image-policy.md](image-policy.md); publisher logos follow
   [publisher-logos.md](publisher-logos.md).
6. **Rate limiting.** Pick a `poll_interval` the publisher can live with (hourly for broad or mixed feeds) and a
   `max_entries` cap for feeds that serve hundreds of items. Polling is never faster than the publisher allows.
7. **Publisher independence.** Check that the feed is not a copy of a source that is already registered. A syndicated
   copy adds no independent coverage and inflates story evidence.
8. **Verification date.** Set `verification` (for example `confirmed_xml`) and write the date of the check in the
   source's comment.
9. **League coverage.** `huddlescope config check --league <id>` lists the sources polled and not polled for the
   league. After the first runs, `huddlescope ingest sources --league <id>` shows each source's diagnosis and the
   league's verdict.

## Polling a single league

`huddlescope ingest run --league cfl` polls only the sources covering the CFL, each once, and records the run's league
scope. A selective run is not a full ingest:

- it never counts as the last successful ingest, so `ingest should-run`, the backup freshness check and `ingest status`
  never treat other leagues as refreshed;
- it does not write the site-wide `heartbeat.json` / `feeds.json`;
- `--force` still only skips the backup staleness check, and the distributed lease is still taken.

A disabled league cannot be selected for polling. Enable it in `conf/leagues.yaml` first.

## Health per source and league

`huddlescope ingest sources` diagnoses each source and summarizes each league (`healthy`, `quiet`, `off_season`,
`degraded`, `outage`, `unknown`, `no_sources`, `disabled`). Sources are fetched independently, so a CFL outage never
blocks or degrades NFL or NCAA ingestion. With `season_months:` set for a league in `conf/leagues.yaml`, a reachable
source that has gone quiet off-season is `off_season`, which is expected and not an error. A failing source is still
an `outage` whatever the calendar says. Each run also records per-league outcomes, shown by `huddlescope ingest
status`.
