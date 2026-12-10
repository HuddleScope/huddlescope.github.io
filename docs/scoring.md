# Homepage scoring and ranking

HuddleScope ranks stories with a deterministic, configurable and explainable
score. Every knob lives in `conf/scoring.yaml`, every adjustment is explained
in the snapshot, and every change to the policy is checked against editorial
fixtures.

Origin: HS-012 (scoring), HS-028 / issue #28 (configuration and diversity),
UI-02 / issue #131 (content types), HS-029 / issue #29 (trends), HS-030 /
issue #30 (ranking evaluation), issue #311 (league diversity).

## Contents

- [How a story is ranked](#how-a-story-is-ranked)
- [1. Base score](#1-base-score)
- [2. Evidence multiplier](#2-evidence-multiplier)
- [3. Editorial content types](#3-editorial-content-types)
- [4. Homepage diversity](#4-homepage-diversity)
- [5. Ordering](#5-ordering)
- [League sections](#league-sections)
- [Ranking trends](#ranking-trends)
- [Configuration: `conf/scoring.yaml`](#configuration-confscoringyaml)
- [Ranking evaluation](#ranking-evaluation)
- [Developer reference](#developer-reference)

## How a story is ranked

```
              ┌──────────── base score (0–100) ────────────┐
  story ──►   freshness · source diversity · importance · momentum
                  │  weighted sum
                  ▼
              × evidence multiplier      (only "unverified" is demoted)
              × content-type multiplier  (routine formats down, breaking news slightly up)
                  │  capped at 100
                  ▼
              homepage diversity pass    (repeats of a team, an outlet or a league lose score)
                  │
                  ▼
              order: score ▼, newer first, ID
```

1. **[Base score](#1-base-score)**: four components, weighted.
2. **[Evidence multiplier](#2-evidence-multiplier)**: rumors are demoted;
   nothing is boosted for confidence.
3. **[Content type](#3-editorial-content-types)**: promo codes, odds, mailbags
   and similar formats are demoted; completed roster and personnel moves get a
   small boost.
4. **[Homepage diversity](#4-homepage-diversity)**: one team, outlet or league
   cannot fill the top slots.
5. **[Ordering](#5-ordering)**: by final score, with deterministic ties.

[Ranking trends](#ranking-trends) (Rising / Falling badges) are computed
afterwards and never change a score. Ranking uses only stored articles and
configuration files: no external API, and the same inputs and time give the
same snapshot.

## 1. Base score

```
TotalScore = (
    FreshnessScore × FreshnessWeight +
    SourceDiversityScore × SourceDiversityWeight +
    ImportanceScore × ImportanceWeight +
    MomentumScore × MomentumWeight
) × EvidenceMultiplier × ContentMultiplier      (capped at 100)
```

All component scores are in [0, 100] and the weights must sum to 1.0.

| Component | Default weight | Measures |
|---|---:|---|
| Freshness | 0.40 | Time since the first article |
| Source diversity | 0.30 | Independent origins, not feeds or copies |
| Importance | 0.20 | Subject teams covered |
| Momentum | 0.10 | Recent independent reports |

### Freshness

Reciprocal decay based on age since first article publication.

```
decay = age / halfLife
FreshnessScore = 100 × (1 / (1 + decay))
```

Default half-life: 12 hours.

- Age 0h → 100
- Age 12h → ~50
- Age 24h → ~33
- Age 48h → ~20

### Source diversity

Based on the number of distinct recent **origins** (issue #341), capped at
MaxSources. An origin is a report de-duplicated by outlet (the configured
`publication` of its feed), byline and named journalist; copies sharing a
canonical URL or headline are one report. Different feed IDs alone are not
independent sources (see [evidence.md](evidence.md#reports-and-origins)).

```
UniqueSources = min(distinct_origins, MaxSources)
SourceDiversityScore = 100 × UniqueSources / MaxSources
```

Default MaxSources: 10.

Prevents a single source from dominating through repeated syndication: ten
copies of one report score like the report alone.

### Importance

Based on entity coverage: the group's subject teams (`GroupTeams`,
issue #342), which are team slugs (from `conf/teams.yaml`). A team named only as a
contextual opponent, a comparison or a past affiliation never counts; see
[team-attribution.md](team-attribution.md). People and tags (issue #263)
are not counted yet; including them is evaluated in NEWS-07 (#268).

- 0 entities (group with articles) → 50 (neutral)
- 1 entity → 30
- 2 entities → 50
- 3 entities → 70
- 4 entities → 85
- 5+ entities → 100

### Momentum

Based on recent distinct **reports** within MomentumWindow (issue #341):
syndicated copies and reprints count once. One origin (an outlet, or a
journalist across outlets) counts at most MaxReportsPerOrigin reports
(issue #28), so an outlet posting a stream of updates on one event cannot
flood its momentum; independent outlets each count.

```
counted_reports = Σ over origins of min(reports_of_origin, MaxReportsPerOrigin)
MomentumScore   = 100 × min(counted_reports, MomentumCap) / MomentumCap
```

When the cap applies, the notes say so: `outlet flooding capped: 6 reports
count as 2 (max 2 per origin)`.

Defaults: MomentumWindow 24 hours, MomentumCap 10 reports.

## 2. Evidence multiplier

Evidence is classified per article by the deterministic, versioned
classifier described in [evidence.md](evidence.md) (issue #340), then
resolved for the whole story claim by claim across independent reports
(issue #341): states `unknown`, `unverified`, `reported`, `corroborated`
and `confirmed`, each with stable reason codes. The classifier is loaded
from `conf/evidence.yaml`. Without it, every story is `unknown`.

Editorial ranking is kept separate from confidence: only `unverified` is
demoted, and no state raises a score, so neither corroboration nor article
volume is a ranking bonus.

- Confirmed → 1.00
- Corroborated → 1.00
- Reported → 1.00 (attributed reporting is not a rumor)
- Unverified → 0.80 (demotes rumor, speculation and disputed claims)
- Unknown → 1.00

## 3. Editorial content types
Official team feeds and national outlets also publish routine formats, and
with the same freshness and coverage those used to score like news. An
audit of 1,438 production stories (2026-11/12) found, among others:

| Format | Examples (shape) | Seen |
|---|---|---|
| Sportsbook promo codes | "Best … promo code: claim $55 bonus for …", "… bonus bets for …" | 21 |
| Odds and picks | "Week 12 NFL odds, lines …", "betting advice: … picks and props" | 10 |
| Weekly injury and practice reports | "Wednesday injury report: …" | 90 |
| Digests | "Quick hits \| …", "5 things to know …", "… depth chart …", "… news roundup" | 30+ |
| Chat and open threads | "Week 11 early games open thread", "… live discussion, chat" | 4 |
| Mailbags | "Mailbag: …", "Asked and Answered: …" | 6 |
| Photo, video and podcast posts | "Travel photos: …", URLs under `/photos/`, `/video/` | 7 |
| Viewing guides | "How to watch …", "… announcing schedule", "rooting guide" | 6 |
| Trivia and history | "… quiz", "On this date: …", "How well do you know …" | 3 |

On the live homepage the lead story was an announcing schedule, and a
team "news roundup", a viewing guide, a trivia post and a Q&A column sat in
the top 20.

### How a story is classified

A **content type** is a named format with a multiplier, defined in the
`content_types` section of `conf/scoring.yaml`. Each type lists
`title_phrases` (whole words of the normalized headline: `promo code`
matches "Use the PROMO CODE …" but `promo` never matches "promotes") and
`url_segments` (whole path segments of the article URL: `podcasts` matches
`https://example.com/podcasts/112`, never a slug like `/podcasts-are-fun`).

1. **Article**: every matching type is collected. A demotion (multiplier
   below 1) wins over a boost ("Mailbag: was the veteran released too
   soon?" is a mailbag, "Injury report: 5 players ruled out" an injury
   report), the strongest demotion or boost wins, and ties go to the type
   name.
2. **Story**: the type of its most newsworthy article (highest multiplier,
   ordinary content counting 1). A story is demoted only when **every**
   article is a demoted format, so a promo post clustered with real news
   never drags the news down; one breaking-news article boosts the story.
   The result never depends on article order.
3. **Score**: the total is multiplied by the story's multiplier and capped
   at 100, before the [homepage diversity](#4-homepage-diversity) pass.

The breakdown explains it (`content type betting_promo: score x0.20
(matched "promo code")`), and the snapshot exports the type as
`contentType` (absent for ordinary content, so its JSON is unchanged).

### Committed types

| Type | Multiplier | Cues (abridged) |
|---|---|---|
| `betting_promo` | 0.20 | promo code, bonus code, bonus bets, betting promos; `/promos/` |
| `shop_promo` | 0.30 | gift guide, fan shop, team store, merch, giveaway, presented by, buy tickets; `/shop/`, `/tickets/` |
| `chat_thread` | 0.40 | open thread, game thread, live discussion, chat |
| `podcast_media` | 0.50 | podcast, episode, photos, gallery, wallpaper; `/podcasts/`, `/photos/`, `/video/` |
| `viewing_guide` | 0.50 | how to watch, where to watch, tv channel, start time, rooting guide, announcing schedule; `/watch/` |
| `trivia_history` | 0.50 | quiz, trivia, on this date, throwback, how well do you know |
| `mailbag` | 0.60 | mailbag, asked and answered, q&a, fan questions |
| `betting_odds` | 0.70 | nfl odds, best bets, picks and props, opening lines; `/betting/`, `/odds/` |
| `routine_digest` | 0.75 | quick hits, things to know, depth chart, roundup |
| `injury_report` | 0.85 | injury report, practice report |
| `roster_move` | 1.10 | released, waived, signs, signed, traded, acquired, placed on ir |
| `injury_news` | 1.10 | torn acl, torn achilles, season ending, out for the season, ruled out, surgery |
| `personnel` | 1.15 | part ways, hired, retires, suspended, reinstated, arrested, signs extension |

Demotions scale with how little news a format carries: a sportsbook promo
is advertising (×0.20), a weekly injury report is routine but informative
(×0.85). Boosts are deliberately small (at most ×1.5 by validation, ×1.15
committed): they prefer breaking news among comparable stories and never
outweigh broad independent coverage.

Boost cues name completed actions only. The audit showed `fired`,
`extension`, `retirement` and `suspension` mostly in speculation ("won't be
fired", "extension talks", "could face suspension"), so they are not cues;
`part ways`, `signs extension`, `retires` and `suspended` are. Live blogs
are real-time game coverage and are not demoted.

### Fairness

- Rules are data in `conf/scoring.yaml`, never code, and no cue names a
  team: a test checks every cue against all team names, short names,
  abbreviations and aliases of `conf/teams.yaml`.
- No rule names a source: the same headline from a team's official feed or
  a national outlet gets the same type, and a test checks that every team's
  headlines are classified alike.
- Without the `content_types` section every story is ordinary content.

### Tuning

Add a cue to the type it belongs to; a cue may belong to one type only
(loading fails otherwise, so the result never depends on YAML order).
Prefer multi-word phrases over single words that also occur in news
("promo code", not "promo"), and keep boosts to completed actions. An
invalid name (`[a-z][a-z0-9_]*`), a multiplier outside (0, 1.5], a type
without cues, a missing multiplier or an unknown key fails `export`.

## 4. Homepage diversity
diversity pass, one team's busy news day or one outlet's stream of posts
could fill every top slot. After quarantine, the export ranks the published
stories greedily (`Scorer.Diversify`) and lowers each story's score for
every story already ranked above it that repeats its topic or outlet:

```
score = base_score × (1 − TopicRepeatPenalty)^t × (1 − OutletRepeatPenalty)^o
```

- **t (topic repeats)**: the largest number of higher-ranked stories sharing
  one of the story's subject teams (`GroupTeams`, issue #342). A team named
  only as an opponent never counts, and a story without subject teams is
  league-wide news and never a topic repeat.
- **o (outlet repeats)**: when one outlet alone publishes the story (all of
  its feeds resolve to one configured `publication`), the number of
  higher-ranked stories published only by that outlet. A story several
  outlets publish is never an outlet repeat.

With the defaults (0.15 and 0.10), a team's second story keeps 85% of its
score, its third 72%; another team's slightly lower story moves ahead of
them. The pass only lowers scores, so it never invents importance, and an
adjusted story is explained in the snapshot:

```json
{"score": 54.9, "scoreBase": 64.6, "rankingReasons": ["topic_repeat:chiefs:1"]}
```

Reason codes are `topic_repeat:<team>:<n>` and `outlet_repeat:<outlet>:<n>`
(at most one of each). Unadjusted stories carry neither field, so their
JSON is unchanged.

The result depends only on the set of published stories: ties break like
`Rank` (newer first published, then ID), so any input order yields the same
scores (tested over every permutation). A story's exported score can
therefore change when another story is published or withdrawn; `scoreBase`
is the score of the story on its own.

### League diversity
crowd a quieter one (CFL) out (issue #311). `Diversify` adds a third,
league term to the formula above:

```
× (1 − league_diversity.repeat_penalty)^min(l, league_diversity.repeat_cap)
```

- **l (league repeats)**: the number of higher-ranked stories whose primary
  league is the story's primary league (the first of the exported
  `leagues`). Stories without a league are never league repeats.
- The term applies only while at least two leagues have a story last
  published within `league_diversity.fresh_window` (72h). A single-league
  homepage, an off-season league whose stories are all stale, or a quiet
  day ranks exactly as without it: no quota is forced, no league is padded
  and no story is invented.
- `repeat_cap` (5) bounds the cut (at most `0.9^5 ≈ 0.59` by default), so a
  busy league's later stories are never pushed below weak news of another.
- Stories of one league keep their relative order: at every step the term is
  the same for all of them.

Adjusted stories carry `league_repeat:<league>:<n>` in `rankingReasons`.

## 5. Ordering

`Rank` orders stories by:

1. TotalScore (descending);
2. FirstPublishedAt (newer first);
3. Group ID (ascending, for determinism).

The diversity pass breaks ties the same way, so any input order yields the
same result.

## League sections
section per league that any published story or stored article concerns,
ordered by league ID:

```json
{"id": "cfl", "stories": ["<story id>", "..."], "latest": [{"title": "...", "url": "..."}]}
```

`stories` ranks the stories that concern the league (as primary or related
league) on their own base scores, with topic and outlet diversity but
without the league term; `latest` is the league's newest articles. A
cross-league story is one story listed in each section it concerns. A
quiet league has a short section and a league without news none. Snapshots
whose data carries no league membership have no `leagues` field.

## Ranking trends

Issue #29 (HS-029) tracks how a story moves in the homepage ranking between
refreshes and shows a quiet **Rising**, **Falling** or **Stable** badge on
its card. The badge is a hint, never a ranking input: trends do not change
any score.

### Ranking history

Each successful `export run` records a compact observation of the ranking
it published in `story_rank_history` (migration 017, in the story database,
so Turso in production):

| Column | Meaning |
|---|---|
| `observed_at` | Start of the observation bucket (UTC, `bucket_interval`) |
| `story_id` | Homepage story ID |
| `rank` | 1-based position (score descending, then newer first publication, then ID) |
| `score` | Exported score |

Only the top `tracked_ranks` stories are stored, never titles, summaries or
pages. The table stays bounded:

- **One observation per bucket**: an export rerun in the same bucket
  replaces that bucket's rows (idempotent), so frequent exports never
  inflate the history.
- **Retention**: every write deletes rows older than `retention` in the
  same transaction, so the table needs no archiving. With the defaults it
  holds at most 50 × 24 × 7 = 8,400 rows.
- Only a committed snapshot is recorded: a failed publish never becomes
  history, and `export run --dry-run` only reads it.

### When a story gets a trend

At export, the stories are ranked and compared with the earlier
observations in the `lookback` window before the current bucket:

1. If the newest earlier observation is older than `max_staleness`
   (missing or delayed runs, a paused scheduler), **no story gets a trend**:
   the site shows nothing rather than a movement against an outdated
   ranking. Gaps inside the window are fine; they just mean fewer
   observations.
2. A story needs at least `min_observations` earlier buckets that ranked it
   within `tracked_ranks`. New stories and stories that just entered the
   tracked ranks get no badge.
3. The movement is the **median** of its earlier ranks minus its current
   rank (positive: moved up), so one odd refresh does not fake a trend. At
   least `rank_threshold` places up is **rising**, down is **falling**,
   anything smaller is **stable**.

The snapshot carries `trend`, `trendDelta` (places moved) and
`trendObservations` (earlier rankings compared); all three are omitted
without a trend. A badge that appears, disappears or changes rewrites
`homepage.json`; like a score change, a change in `trendDelta` or
`trendObservations` alone keeps the existing file (`Snapshot.ContentEqual`),
so the growing history does not rewrite the data every hour.

A ranking history read or write failure never fails the export: the
snapshot is published without trends (or without being recorded) and the
export prints a warning. A repository without history support exports
without trends.

## Configuration: `conf/scoring.yaml`

The knobs are read from `HSC_SCORING_FILE` (default `conf/scoring.yaml`,
issue #28). Keys left out keep their default, and a missing file keeps every
default. An unknown key, a malformed value or an invalid policy (weights not
summing to 1.0, a penalty outside [0, 1), an evidence multiplier above 1)
fails the command instead of ranking with an unintended policy. The
committed file holds exactly the defaults for the numeric knobs (a test
keeps them in sync); the `content_types` rules have no built-in default.

| Concern | YAML key | Policy field | Default | Range | Effect |
|---|---|---|---|---|---|
| Time decay | `freshness_half_life` | FreshnessHalfLife | 12h | > 0 | Age at which freshness halves |
| Weights | `weights.freshness` | FreshnessWeight | 0.40 | [0,1] | Weight of freshness |
| Weights | `weights.source_diversity` | SourceDiversityWeight | 0.30 | [0,1] | Weight of independent origins |
| Weights | `weights.importance` | ImportanceWeight | 0.20 | [0,1] | Weight of entity coverage |
| Weights | `weights.momentum` | MomentumWeight | 0.10 | [0,1] | Weight of recent activity |
| Source independence | `max_sources` | MaxSources | 10 | > 0 | Origins at which source diversity saturates |
| Momentum | `momentum_cap` | MomentumCap | 10 | > 0 | Reports at which momentum saturates |
| Momentum | `momentum_window` | MomentumWindow | 24h | > 0 | Window for recent reports and origins |
| Outlet flooding | `max_reports_per_origin` | MaxReportsPerOrigin | 2 | ≥ 0 (0 = off) | Reports one origin adds to momentum |
| Topic diversity | `topic_repeat_penalty` | TopicRepeatPenalty | 0.15 | [0,1) (0 = off) | Score cut per higher-ranked story on the same subject team |
| Outlet diversity | `outlet_repeat_penalty` | OutletRepeatPenalty | 0.10 | [0,1) (0 = off) | Score cut per higher-ranked story from the same single outlet |
| League diversity | `league_diversity.repeat_penalty` | LeagueRepeatPenalty | 0.10 | [0,1) (0 = off) | Score cut per higher-ranked story of the same primary league ([League diversity](#league-diversity)) |
| League diversity | `league_diversity.repeat_cap` | LeagueRepeatCap | 5 | ≥ 1 when the penalty is on | League repeats counted at most |
| League diversity | `league_diversity.fresh_window` | LeagueFreshWindow | 72h | > 0 | A league counts as active when it has a story this recent |
| Rumor confidence | `evidence_multipliers.confirmed` | EvidenceMultiplierConfirmed | 1.00 | [0,1] | Multiplier for confirmed claims |
| Rumor confidence | `evidence_multipliers.corroborated` | EvidenceMultiplierCorroborated | 1.00 | [0,1] | Multiplier for corroborated reporting |
| Rumor confidence | `evidence_multipliers.reported` | EvidenceMultiplierReported | 1.00 | [0,1] | Multiplier for attributed reporting |
| Rumor confidence | `evidence_multipliers.unverified` | EvidenceMultiplierUnverified | 0.80 | [0,1] | Multiplier for rumor/speculation |
| Rumor confidence | `evidence_multipliers.unknown` | EvidenceMultiplierUnknown | 1.00 | [0,1] | Multiplier for neutral claims |
| Editorial relevance | `content_types.<name>.multiplier` | ContentTypeRule.Multiplier | none (no section = ordinary) | (0,1.5] | Score multiplier of a content type ([Editorial content types](#3-editorial-content-types)) |
| Editorial relevance | `content_types.<name>.title_phrases` | ContentTypeRule.TitlePhrases | — | whole-word phrases | Headline cues |
| Editorial relevance | `content_types.<name>.url_segments` | ContentTypeRule.URLSegments | — | lower-case path segments | URL path cues |
| Ranking trends | `trends.bucket_interval` | TrendPolicy.BucketInterval | 1h | > 0 | At most one stored ranking per bucket |
| Ranking trends | `trends.lookback` | TrendPolicy.Lookback | 24h | ≥ min_observations × bucket_interval | Earlier rankings compared |
| Ranking trends | `trends.min_observations` | TrendPolicy.MinObservations | 3 | ≥ 1 | Earlier rankings a story needs for a badge |
| Ranking trends | `trends.max_staleness` | TrendPolicy.MaxStaleness | 6h | ≥ bucket_interval | Newest earlier ranking must be this recent, else no badges |
| Ranking trends | `trends.rank_threshold` | TrendPolicy.RankThreshold | 3 | ≥ 1 | Places moved to be rising or falling |
| Ranking trends | `trends.tracked_ranks` | TrendPolicy.TrackedRanks | 50 | ≥ 1 | Top stories stored per observation |
| Ranking trends | `trends.retention` | TrendPolicy.Retention | 168h (7 days) | ≥ lookback | History kept before pruning |

How the knobs prevent one event from being overweighted:

- **Syndication**: copies sharing a canonical URL or headline are one
  report, and reports naming the same journalist or outlet are one origin
  (issue #341), so reprints add neither source diversity nor momentum.
- **Outlet flooding within an event**: `max_reports_per_origin` caps what one
  outlet's distinct updates add to momentum.
- **Outlet flooding across the homepage**: `outlet_repeat_penalty` spreads
  one outlet's single-source stories out.
- **Topic diversity**: `topic_repeat_penalty` spreads one team's stories out.
- **League volume**: `league_diversity` keeps one competition's volume from
  crowding the others off the global homepage.

## Ranking evaluation

Issue #30 (HS-030). Ranking changes are checked against editorial
fixtures, not by eye. `internal/rankeval/testdata/fixtures.yaml` holds
cases. Each case is a set of stories that are already clustered, ranked at
the case's own `now` with the production pipeline: team attribution, then
`BuildSnapshot` with the configured scorer, then `Diversify`, then
`RankStories`. Each case also lists the editorial judgements the ranking
must honour.

The fixtures are synthetic metadata. They hold invented headlines,
one-sentence summaries, `fixtures.example` URLs and fictional players. Teams
and outlets are real, because they must resolve through `conf/teams.yaml`
and `conf/sources/`. No article text is stored.

| Case | Categories | What it protects |
|---|---|---|
| `confirmed-news-beats-fresh-rumor` | major_confirmed, rumor | A confirmed event reported by four outlets outranks a fresher single-outlet rumor; the rumor is labelled `unverified` |
| `rumor-labels` | rumor | Speculation is `unverified`, a sourced report is `reported`, a rebutted rumor is not a rumor |
| `wire-copies-collapse` | wire, major_confirmed | Six syndicated copies of one wire report are one origin and lose to three independent reports |
| `outlet-flood-capped` | wire | Six updates from one outlet are one origin and lose to three outlets covering the same size of event |
| `small-team-news-surfaces` | small_team, diversity | A confirmed coaching change at a lightly covered team tops a big-market team's mailbag, podcast and depth chart |
| `one-team-cannot-flood-the-top` | diversity | Four equally strong stories about one team take at most two of the top five places |
| `sensational-framing-earns-nothing` | sensational, rumor | Alarmist or clickbait headlines from a single outlet stay below confirmed news, even when they are the freshest |

Expectations (`expect`) in a case:

| Key | Check |
|---|---|
| `above: [[a, b]]` | Story `a` ranks above story `b` |
| `evidence: {a: unverified}` | Story `a` has this evidence state (`unverified` is the rumor label) |
| `origins: {a: 1}` | Story `a` counts this many independent origins |
| `top: {n, max_per_team, min_teams, include}` | The top `n` stories hold at most `max_per_team` stories per subject team, cover at least `min_teams` teams, and include every listed story |

Anti-sensationalism has no dedicated score component. These fixtures check
that sensational framing earns no ranking advantage. Speculative words make
a story `unverified`, and `evidence_multipliers.unverified` discounts it.
A single outlet contributes one origin, however many posts it makes. Nothing
in a headline's tone raises a score.

### Comparing a weight adjustment

```sh
make build
./dist/huddlescope rank eval                      # checks with the configured conf/scoring.yaml
./dist/huddlescope rank eval -v                   # every case's ranking, scores and checks
./dist/huddlescope rank eval --candidate my.yaml  # before/after comparison
./dist/huddlescope rank eval -o json              # machine-readable
```

To try a change, copy `conf/scoring.yaml`, edit the copy, and pass it as
`--candidate`. The report lists the checks the candidate fixes or breaks,
then every story whose score or rank moved, with before and after values.

Example: with `evidence_multipliers.unverified: 1.00` and
`topic_repeat_penalty: 0.0`, both sensational stories climb above the
confirmed Browns news and four Chiefs stories take the top five places. The
candidate breaks 6 of 29 checks.

> **Rule:** adopt a candidate only when it breaks no check. If a check is
> wrong, change it in its own review, with the editorial reason, never only
> to fit a new weight.

CI runs `rank eval --gate`. `go test ./internal/rankeval` runs
`TestCommittedFixtures_Pass`, which fails if any check fails with the
configured files. It also runs `TestCommittedFixtures_CatchSensationalWeights`,
which proves that the fixtures detect a policy without the rumor discount
and without topic diversity.

To extend the fixtures, add a case for each new editorial situation. Write
expectations an editor would agree with before you run them. When the
engine disagrees, fix the engine, not the fixture.

## Developer reference

### Scoring API

```go
scorer := domain.NewScorer()

// Override defaults
policy := domain.ScorePolicy{
    FreshnessHalfLife: 6 * time.Hour,  // Faster decay
    FreshnessWeight:   0.45,
    MaxSources:        10,
    MomentumCap:       10,
}
scorer.WithPolicy(policy)

// Score a story group
breakdown := scorer.Score(group)

// Get notes explaining the score
for _, note := range breakdown.Notes {
    fmt.Println(note)
}

// Rank groups
ranked := scorer.Rank(groups)

// Select top N
top5 := scorer.SelectTop(groups, 5)
```

### Example breakdown

```
Score Breakdown for "NFL free agency rumors":
  TotalScore: 72.4
  FreshnessScore: 85.0 (3 hours old)
  SourceDiversityScore: 90.0 (9 unique sources)
  ImportanceScore: 85.0 (4 entities)
  MomentumScore: 100.0 (10 recent reports, capped)
  EvidenceLevel: unverified
  Notes:
    - freshness 85.0 after 3.0h age
    - 9 unique sources (capped at 10)
    - momentum saturated: 10 articles (cap 10)
    - evidence level: unverified
    - unverified claims: information should be treated with caution
```

### Tests

```bash
go test ./internal/domain -run 'TestScorer|TestDiversify|Content|ClassifyArticle|ResolveGroup' -v
go test ./internal/config -run 'Scoring|ContentTypes' -v
go test ./internal/runner -run TestEvidenceScorer_ContentTypes -v
go test ./internal/application -run 'TestRunScoring|TestRunSnapshot_DiversifiesScores' -v
go test ./internal/rankeval -v    # editorial fixtures (issue #30)
```

Coverage thresholds: [coverage-methodology.md](coverage-methodology.md).
