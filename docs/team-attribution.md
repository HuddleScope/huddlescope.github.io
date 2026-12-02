# Team attribution (issue #336, GATE-03)

A story is listed on a team page only when the team is part of the news.
Before #336 every alias of `conf/teams.yaml` was matched on lower-cased text,
so "Colorado State fires Jim Mora" reached the Falcons page through "a former
Atlanta Falcons head coach" in its summary, a lower-case "no" mapped to the
Saints and "Parker Washington" (a Jaguars receiver) to the Commanders.

## Pipeline order

1. The NFL admission gate classifies the entry (`conf/nfl_relevance.yaml`,
   [nfl-relevance.md](nfl-relevance.md)). Rejected and ambiguous entries are
   withheld before storage: they never get a team, whatever their text says.
2. Admitted entries are attributed (`TeamRegistry.Attribute`) from the
   headline and summary. The attributed slugs are stored as the story's teams
   and feed team pages and team-based scoring.
3. At snapshot time the background mentions are recomputed from the stored
   text and given to clustering only (`Article.BackgroundTeams`).

## Alias kinds

| kind | examples | attributed when |
|---|---|---|
| `full_name` | Atlanta Falcons, NY Giants, San Diego Chargers | always (not background) |
| `nickname` | Falcons, Giants, Niners, atl falcons | NFL context (the entry was admitted) |
| `abbreviation` | ATL, NO, NE | NFL context, written in upper case in the original text, not in an all-caps headline |
| `city` | Green Bay, Washington, Kansas City | NFL context and the same team is also named by another alias |

An alias qualified by the abbreviation ("NO Saints", "ATL Falcons") needs the
qualifier in upper case. `other_sport_names` of a team ("Florida Panthers",
"Colorado State Rams", "Air Force Falcons") are masked before matching, so
the NFL nickname inside them never matches.

## Roles

| role | meaning | attributed |
|---|---|---|
| `primary` | mention in the headline | yes |
| `secondary` | mention in the summary (opponent, trade partner) | yes |
| `background` | past affiliation: after a `background_prefixes` word ("former Falcons coach"), within `max_clause_gap` tokens after a `background_clauses` phrase ("who coached the Falcons", "spent four seasons with the Falcons"), or joined by "and"/"or" to such a mention ("a former Atlanta Falcons and Seattle Seahawks head coach") | no |

The prefix and clause lists live in the `attribution:` block of
`conf/teams.yaml`.

## Tracing an attribution

```sh
huddlescope relevance trace \
  --title "Colorado State fires Jim Mora for cause" \
  --summary "Mora, a former Atlanta Falcons and Seattle Seahawks head coach, was in his second season." \
  --url https://www.nbcsports.com/nfl/profootballtalk/rumor-mill/news/colorado-state-fires-jim-mora-for-cause \
  --source pft-nbc
```

```
relevance  ambiguous (ruleset 3)
reasons    college_context conflicting_primary_topic incidental_nfl_mention text_nfl_team url_nfl_section weak_team_name
evidence   summary-incidental:atlanta falcons summary:seahawks summary:seattle seahawks title:colorado state url:nfl
admission  ambiguous (policy strict)
teams      (none)

TEAM              FIELD    MATCHED           KIND       ROLE        CUE     ATTRIBUTED  REASON              CONTEXT
atlanta-falcons   summary  atlanta falcons   full_name  background  former  false       background_mention  mora a former atlanta falcons and seattle seahawks head
seattle-seahawks  summary  seattle seahawks  full_name  background  former  false       background_mention  former atlanta falcons and seattle seahawks head coach was in
```

`-o json` prints the same trace as JSON. Reasons a mention is not attributed:
`background_mention`, `weak_alias_without_nfl_context`,
`city_alias_uncorroborated`, `entry_not_admitted`.

The RSS adapter sets no team hints. A team hint on a feed entry is kept only
when it names a configured team.

## Stored stories

Ingest stores the attributed teams of new and updated entries. Existing
stored associations are merged on upsert, so teams written before #336 stay
until they are recomputed: `huddlescope relevance reclassify` (GATE-04, #337)
plans a `retag` for every admitted story whose stored teams differ from the
current attribution and rewrites them with `--apply`. See
[reclassify.md](reclassify.md).

## Tests

- `internal/domain/testdata/team_attribution/cases.yaml`: fixtures run through
  classification, admission and attribution with the committed `conf/`.
- `TestPipeline_TeamAttribution`: persistence, ranking, clustering and the
  team-page projection end to end.
- `huddlescope cluster eval --gate` scores clustering with the new entities.
