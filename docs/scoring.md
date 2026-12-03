# HS-012 / HS-028: Explainable Homepage Scoring

## Overview
HuddleScope computes a configurable, deterministic, and explainable homepage score for story groups based on four components:
- Freshness (time since first article)
- Source diversity (independent origins, not feeds or copies)
- Event importance (entity coverage)
- Momentum (recent independent activity)

The story's evidence state then scales the score (rumor confidence), and a
final homepage pass diversifies the ranking across teams and outlets
(issue #28, [Homepage diversity](#homepage-diversity)). Every knob lives in
`conf/scoring.yaml` ([Configuration](#configuration-confscoringyaml)).

## Formula

```
TotalScore = (
    FreshnessScore × FreshnessWeight +
    SourceDiversityScore × SourceDiversityWeight +
    ImportanceScore × ImportanceWeight +
    MomentumScore × MomentumWeight
) × EvidenceMultiplier
```

All scores are in the range [0, 100]. The weights must sum to 1.0.

## Components

### Freshness Score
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

### Source Diversity Score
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

### Importance Score
Based on entity coverage: the group's subject teams (`GroupTeams`, issue
#342), which are team slugs (from `conf/teams.yaml`). A team named only as a
contextual opponent, a comparison or a past affiliation never counts; see
[team-attribution.md](team-attribution.md). People and tags (issue #263)
are not counted yet; including them is evaluated in NEWS-07 (#268).

- 0 entities (group with articles) → 50 (neutral)
- 1 entity → 30
- 2 entities → 50
- 3 entities → 70
- 4 entities → 85
- 5+ entities → 100

### Momentum Score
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

Default MomentumWindow: 24 hours.
Default MomentumCap: 10 articles.

## Evidence Level

Evidence is classified per article by the deterministic, versioned
classifier described in [evidence.md](evidence.md) (issue #340), then
resolved for the whole story claim by claim across independent reports
(issue #341): states `unknown`, `unverified`, `reported`, `corroborated`
and `confirmed`, each with stable reason codes. The classifier is loaded
from `conf/evidence.yaml`. Without it, every story is `unknown`.

### Evidence Multiplier

Editorial ranking is kept separate from confidence: only `unverified` is
demoted, and no state raises a score, so neither corroboration nor article
volume is a ranking bonus.

- Confirmed → 1.00
- Corroborated → 1.00
- Reported → 1.00 (attributed reporting is not a rumor)
- Unverified → 0.80 (demotes rumor, speculation and disputed claims)
- Unknown → 1.00

## Homepage diversity

The Hugo homepage orders stories by the exported `score`. Without a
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

## Scoring API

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

## Example Output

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

## Configuration: `conf/scoring.yaml`

The knobs are read from `HSC_SCORING_FILE` (default `conf/scoring.yaml`,
issue #28). Keys left out keep their default, and a missing file keeps every
default. An unknown key, a malformed value or an invalid policy (weights not
summing to 1.0, a penalty outside [0, 1), an evidence multiplier above 1)
fails the command instead of ranking with an unintended policy. The
committed file holds exactly the defaults (a test keeps them in sync).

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
| Rumor confidence | `evidence_multipliers.confirmed` | EvidenceMultiplierConfirmed | 1.00 | [0,1] | Multiplier for confirmed claims |
| Rumor confidence | `evidence_multipliers.corroborated` | EvidenceMultiplierCorroborated | 1.00 | [0,1] | Multiplier for corroborated reporting |
| Rumor confidence | `evidence_multipliers.reported` | EvidenceMultiplierReported | 1.00 | [0,1] | Multiplier for attributed reporting |
| Rumor confidence | `evidence_multipliers.unverified` | EvidenceMultiplierUnverified | 0.80 | [0,1] | Multiplier for rumor/speculation |
| Rumor confidence | `evidence_multipliers.unknown` | EvidenceMultiplierUnknown | 1.00 | [0,1] | Multiplier for neutral claims |

How the knobs prevent one event from being overweighted:

- **Syndication**: copies sharing a canonical URL or headline are one
  report, and reports naming the same journalist or outlet are one origin
  (issue #341), so reprints add neither source diversity nor momentum.
- **Outlet flooding within an event**: `max_reports_per_origin` caps what one
  outlet's distinct updates add to momentum.
- **Outlet flooding across the homepage**: `outlet_repeat_penalty` spreads
  one outlet's single-source stories out.
- **Topic diversity**: `topic_repeat_penalty` spreads one team's stories out.

Ranking uses only the stored articles and these files: no external or paid
API is called, and the same inputs and time anchor give the same snapshot.

## Ordering Rules

`Rank` (per story, before the homepage diversity pass):

1. Primary: TotalScore (descending)
2. Secondary: FirstPublishedAt (newer first)
3. Tertiary: Group ID (ascending, for determinism)

## Testing

Run tests:
```bash
go test ./internal/domain -run 'TestScorer|TestDiversify' -v
go test ./internal/config -run Scoring -v
go test ./internal/application -run 'TestRunScoring|TestRunSnapshot_DiversifiesScores' -v
```

Coverage must be ≥80% per internal package.