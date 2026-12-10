# Team attribution (issue #336, GATE-03)

A story is listed on a team page only when the team is part of the news.
Before #336 every alias of `conf/teams.yaml` was matched on lower-cased text,
so "Colorado State fires Jim Mora" reached the Falcons page through "a former
Atlanta Falcons head coach" in its summary, a lower-case "no" mapped to the
Saints and "Parker Washington" (a Jaguars receiver) to the Commanders.

## Contents

- [Pipeline order](#pipeline-order)
- [Alias kinds](#alias-kinds)
- [Roles](#roles)
- [Contextual opponents (issue #342, EVID-03)](#contextual-opponents-issue-342-evid-03)
- [Tracing an attribution](#tracing-an-attribution)
- [Stored stories](#stored-stories)
- [Tests](#tests)

## Pipeline order

1. The NFL admission gate classifies the entry (`conf/nfl_relevance.yaml`,
   [nfl-relevance.md](nfl-relevance.md)). Rejected and ambiguous entries are
   withheld before storage: they never get a team, whatever their text says.
2. Admitted entries are attributed (`TeamRegistry.Attribute`) from the
   headline and summary. The attributed slugs are stored as the story's teams
   and feed team pages and team-based scoring. A re-ingest **replaces** the
   stored teams with the current attribution (issue #343): before, they were
   unioned, so a team an older ruleset attached stayed forever. Stories
   nobody re-ingests are corrected by `relevance reclassify`
   ([evidence-recompute.md](evidence-recompute.md)).
3. At snapshot time every stored story is resolved again with the current
   rules (`TeamRegistry.ResolveArticleTeams`): a stored team the text now
   names only as context is dropped, and the background and contextual
   mentions are given to clustering only (`Article.BackgroundTeams`,
   `Article.ContextTeams`).
4. A story group's teams are resolved once (`GroupTeams`) for the homepage
   snapshot, the story pages, the team pages and importance scoring, so they
   always agree.

## Alias kinds

| kind | examples | attributed when |
|---|---|---|
| `full_name` | Atlanta Falcons, NY Giants, San Diego Chargers | always (not background) |
| `nickname` | Falcons, Giants, Niners, atl falcons | NFL context (the entry was admitted) |
| `abbreviation` | ATL, NO, NE | NFL context, written in upper case in the original text, not in an all-caps headline |
| `city` | Green Bay, Washington, Kansas City | NFL context and the same team is also named by another alias |
| `city` of a program-name league | Indiana, Georgia, Boise State (FBS); Villanova, Jackson State (FCS) | in the headline of a story of the team's own league, on its own (issues #315, #316) |

An alias qualified by the abbreviation ("NO Saints", "ATL Falcons") needs the
qualifier in upper case. `other_sport_names` of a team ("Florida Panthers",
"Colorado State Rams", "Air Force Falcons") are masked before matching, so
the NFL nickname inside them never matches.

`attribution.program_name_leagues` in `conf/teams.yaml` lists the leagues whose teams are named after a program, not a
city (`ncaa-fbs`, and since issue #316 `ncaa-fcs`). In a story of that league, the school part of the name in the headline attributes the team on its own,
so "Indiana defeats UCLA" lands on both team pages. In any other story, or in a summary ("in Charlotte, North
Carolina"), it stays a city alias that only corroborates: "Bears sign Alabama product" never reaches Alabama's FBS
page through the school name. FCS schools whose name is also a person's name (Howard, Drake, Lamar) have no school
alias at all ([ncaa-fcs-coverage.md](ncaa-fcs-coverage.md)).

A nickname, city or abbreviation that only a team of another league declares is not attributed in a story with
competitions that exclude that league (issue #391, reason `out_of_league_alias`): the UFL's Storm, Kings and Defenders
are words or other teams in an NFL story ([team-identity.md](team-identity.md#shared-names)).

`relevance trace` and `relevance reclassify` attribute an entry the NFL gate admitted as a story of the gate's league
(issue #315). A nickname another competition shares ("Falcons": Atlanta, Air Force, Bowling Green) therefore resolves to
the NFL team, as it does at ingest. Ingest does the same for a story that has no competition membership (issue #316):
"Bengals sign kicker" resolves to Cincinnati, not Idaho State (FCS).

## Roles

| role | meaning | attributed |
|---|---|---|
| `primary` | mention in the headline | yes |
| `secondary` | mention in the summary without a cue (a trade partner) | yes |
| `opponent` | after an `opponent_cues` phrase, within `max_cue_gap` tokens and with no other team in between ("in Sunday's loss to the Bengals", "will start against the Packers") | only in a game story, or in the headline of a story with no event (see below) |
| `comparison` | after a `comparison_cues` phrase ("like the Chiefs", "better than the Bengals") | no |
| `background` | past affiliation: after a `background_prefixes` word ("former Falcons coach"), within `max_clause_gap` tokens after a `background_clauses` phrase ("who coached the Falcons", "spent four seasons with the Falcons"), or joined by "and"/"or" to such a mention ("a former Atlanta Falcons and Seattle Seahawks head coach") | no |

A list joined by "and"/"or" after an opponent, comparison or background cue
takes the cue's role as a whole. The cue lists live in the `attribution:`
block of `conf/teams.yaml`.

## Contextual opponents (issue #342, EVID-03)

The CBS Sports story *Saints QB Tyler Shough out indefinitely due to AC joint
injury* named the Bengals as the opponent he was hurt against, and the
Packers as the next one. Before #342 every summary mention was `secondary`
and attributed, so the story was listed on the Bengals page.

Whether an opponent is part of the news depends on the event the story
reports. The event is read from `event_cues` in the headline, and from the
summary only when the headline has none. Injury wins over transaction, and
both over game:

| event | cues (examples) | opponent attributed |
|---|---|---|
| `injury` | injury, injured reserve, ruled out, questionable, ac joint | no |
| `transaction` | signs, released, trade, acquires, hires, fires | no |
| `game` | recap, takeaways, preview, prediction, beat, loss to, a score such as "24-17" | yes (`game_participant`) |
| `other` | none of the above | in the headline only ("Saints host Bengals") |

So a Saints–Bengals recap keeps both teams; "Wednesday's Saints vs. Packers
Injury Report" keeps the Packers out; a trade names its partner without an
opponent cue ("trade WR to the Bengals") and keeps both teams. A historical
affiliation and an ambiguous nickname alone still attach nothing (GATE-03).

Reasons a mention is not attributed now include `contextual_opponent` and
`comparison_mention`. `TeamAttribution.Context` lists the contextual-only
teams and `TeamAttribution.Event` the event, with the cue that set it.

### Group teams

`GroupTeams` counts, per team, the reports that attribute it and the reports
that name it only as context (opponent, comparison or background). A team is
a subject of the story when at least one report attributes it and no more
reports name it only as context than attribute it. A recap joined by mistake
to two Shough injury reports therefore does not put the Bengals on the
story, while a game that both reports attribute to both teams keeps both.
Contextual mentions never add a team, never raise importance and never reach
a team page.

### Clustering

Contextual mentions stay a clustering hint (`Article.ClusterKeys`), like
background mentions. The entity overlap is a constraint, never a merge on
its own. Dropping contextual mentions from clustering entirely lowered tuned
precision below the baseline (0.7849 vs 0.7880) because reports of one
injury lost the opponent they share. With the hint the gate is unchanged:
precision 0.8011, recall 0.4992, F1 0.6151.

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

The trace also prints the event. For the Shough story:

```sh
huddlescope relevance trace \
  --title "BREAKING: Saints QB Tyler Shough out indefinitely due to AC joint injury" \
  --summary "Shough suffered the AC joint injury in Sunday's loss to the Cincinnati Bengals. Spencer Rattler will start against the Green Bay Packers next week." \
  --url https://www.cbssports.com/nfl/news/breaking-saints-qb-tyler-shough-out-indefinitely-due-to-ac-joint-injury/
```

```
admission  accept_nfl (policy strict)
teams      new-orleans-saints
event      injury (cue ac joint)

TEAM                FIELD    MATCHED             KIND       ROLE      CUE      ATTRIBUTED  REASON               CONTEXT
new-orleans-saints  title    saints              nickname   primary   -        true        attributed           breaking saints qb tyler shough out
cincinnati-bengals  summary  cincinnati bengals  full_name  opponent  loss to  false       contextual_opponent  sunday loss to the cincinnati bengals spencer rattler will start
green-bay-packers   summary  green bay packers   full_name  opponent  against  false       contextual_opponent  will start against the green bay packers next week
```

`-o json` prints the same trace as JSON. Reasons a mention is not attributed:
`background_mention`, `weak_alias_without_nfl_context`,
`city_alias_uncorroborated`, `entry_not_admitted`, `contextual_opponent`,
`comparison_mention`. An attributed opponent in a game story has reason
`game_participant`.

The RSS adapter sets no team hints. A team hint on a feed entry is kept only
when it names a configured team.

## Stored stories

Ingest stores the attributed teams of new and updated entries. Existing
stored associations are merged on upsert. The snapshot already resolves
stored teams with the current rules, so an opponent stored before #342 no
longer reaches a team page; storage keeps it until it is recomputed: `huddlescope relevance reclassify` (GATE-04, #337)
plans a `retag` for every admitted story whose stored teams differ from the
current attribution and rewrites them with `--apply`. See
[reclassify.md](reclassify.md).

## Tests

- `internal/domain/testdata/team_attribution/cases.yaml`: fixtures run through
  classification, admission and attribution with the committed `conf/`.
- `TestPipeline_TeamAttribution`: persistence, ranking, clustering and the
  team-page projection end to end.
- `TestPipeline_ContextualOpponents` (#342): the Shough injury is stored and
  published with the Saints only, even when an earlier run stored the
  Bengals; a Saints–Bengals recap keeps both; snapshot and story pages agree.
- `TestGroupTeams`, `TestResolveArticleTeams`,
  `TestTeamAttribution_ContextualOpponents`: roles, events, group
  resolution, determinism and importance.
- `huddlescope cluster eval --gate` scores clustering with the new entities.
