# Team identity across competitions

Issue #308 (ML-03). Teams of every competition live in `conf/teams/`, one file per league (issue #515; field reference in [conf/teams/README.md](../conf/teams/README.md)), validated against the competition registry in
`conf/leagues.yaml` ([leagues.md](leagues.md)). This page covers team identity and shared names. Person identity is
tracked separately; the generated per-league reference catalogs are described in
[reference-catalogs.md](reference-catalogs.md).

## Identity, slug and affiliation

| Field | Meaning |
|---|---|
| `id` | Stable, league-namespaced identity: `nfl:detroit-lions`, `cfl:bc-lions`, `ncaa:alabama`. Optional; defaults to `<league>:<slug>`. Never rename one. |
| `slug` | Globally unique URL and storage key (`/teams/<slug>/`, stored story teams). Required. |
| `league` | The league the team plays in now. Optional; defaults to the file's top-level `league:`, then to the registry's single default league. |
| `affiliations` | Per-season membership, separate from identity: `{season, league, conference, division}`. Optional. |

The ID namespace is the league or one of its ancestor groupings. An NCAA team is `ncaa:<key>` whether it plays in FBS or
FCS, so moving between subdivisions or conferences only adds an affiliation and never changes the identity.
`huddlescope config check` rejects:

- a duplicate slug or ID, or a malformed ID;
- an unknown league, or a grouping given as a league;
- an ID namespaced outside its league, such as `cfl:x` in the NFL or `ncaa-fcs:x` in FBS;
- an affiliation with a bad season, a duplicated season, an unknown league, conference or division, or a league outside
  the identity namespace.

Slugs and IDs are deliberately separate. The 32 NFL teams keep their slugs, so stored stories and team page URLs did not
need a data or URL migration. They take their `nfl:<slug>` IDs from the top-level `league: nfl`. A team of another
league needs a slug that does not collide, such as `bc-lions`.

Without `conf/leagues.yaml` (legacy single-league mode) teams have no league and their ID is their slug, as before.

## Shared names

Lions, Tigers, Bears and Wildcats name teams in several competitions, and sometimes several teams in one. Each alias,
including nicknames, cities and abbreviations, maps to the **set** of teams that declare it. A later team never
overwrites an earlier one. `TeamRegistry.Lookup` returns a team only when the alias is unique; `Candidates` returns the
set.

Attribution resolves a shared-alias mention per story, deterministically:

1. **League.** Candidates outside the story's competitions (source league hints and classification, see
   [league-storage.md](league-storage.md)) are dropped, unless that would drop all of them. A team counts as in a league
   when it plays there or when its ID namespace is that competition.
2. **Evidence.** Each remaining candidate scores 4 if the story also names it unambiguously (its full name, an unshared
   alias or abbreviation), 2 if its city appears in the story, and 1 if it plays in the league of another team the story
   names unambiguously.

The single best candidate wins. Its mention records `candidates` and the deciding `resolution`: `league`, `named_team`,
`geography` or `co_mentioned_league`. A tie, or no evidence at all, leaves the mention **unresolved**. It stays in the
trace with its candidates and reason `ambiguous_alias`, and it never attributes a team or drops a stored one.

An **unshared** nickname, city or abbreviation of a team outside the story's competitions is not attributed either
(issue #391). It names the only team that declares it, so without this rule a nickname that is an ordinary word would
land another league's team on every story using the word: "Bills weather the storm" is not the Orlando Storm (UFL),
"Chiefs defenders" not the DC Defenders. The mention stays in the trace without a team, with reason
`out_of_league_alias`. A full name ("Orlando Storm") still names its team in any story, and a story without
competitions is unchanged.

`other_sport_names` still masks another sport's team that shares a nickname. A name that is itself a configured team is
never masked: with the BC Lions configured, "BC Lions" is that team, not noise for the Detroit Lions.

Ingest and the export resolve with the story's stored competitions. `relevance trace`, `relevance reclassify` and the
evaluation tools attribute without a league, so a shared alias there is resolved from text evidence only. With only the
NFL configured no alias is shared, and their output is unchanged.
