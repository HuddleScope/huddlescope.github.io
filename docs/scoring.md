# HS-012: Explainable Homepage Scoring

## Overview
HuddleScope computes a configurable, deterministic, and explainable homepage score for story groups based on four components:
- Freshness (time since first article)
- Source diversity (unique sources)
- Event importance (entity coverage)
- Momentum (recent article activity)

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
syndicated copies and reprints count once.

```
MomentumScore = 100 × min(recent_reports, MomentumCap) / MomentumCap
```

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

## Configuration Options

| Option | Default | Description |
|--------|---------|-------------|
| FreshnessHalfLife | 12h | Time for freshness score to decay to 50% |
| FreshnessWeight | 0.40 | Weight for freshness component |
| SourceDiversityWeight | 0.30 | Weight for source diversity |
| ImportanceWeight | 0.20 | Weight for entity coverage |
| MomentumWeight | 0.10 | Weight for recent activity |
| MaxSources | 10 | Capped unique source count |
| MomentumCap | 10 | Capped article count for momentum |
| MomentumWindow | 24h | Time window for momentum articles |
| EvidenceMultiplierConfirmed | 1.00 | Multiplier for confirmed claims |
| EvidenceMultiplierUnverified | 0.80 | Multiplier for rumor/speculation |
| EvidenceMultiplierReported | 1.00 | Multiplier for attributed reporting |
| EvidenceMultiplierCorroborated | 1.00 | Multiplier for corroborated reporting |
| EvidenceMultiplierUnknown | 1.00 | Multiplier for neutral claims |

## Ordering Rules

1. Primary: TotalScore (descending)
2. Secondary: FirstPublishedAt (newer first)
3. Tertiary: Group ID (ascending, for determinism)

## Testing

Run tests:
```bash
go test ./internal/domain -run TestScorer -v
go test ./internal/application -run TestRunScoring -v
```

Coverage must be ≥80% per internal package.