# Evidence and team-role golden corpus (issue #344, EVID-05)

Reviewed cases from the Tyler Shough incident of December 1, 2026, and the
scenarios around it. Each case runs offline through the whole production
chain with the committed configuration, and must produce exactly the
reviewed stories. See [docs/evidence-golden.md](../../../../docs/evidence-golden.md)
for what each test asserts, the production review and the known
limitations.

| File | Cases |
| --- | --- |
| `shough.yaml` | `shough-incident`: the six reported URLs, the Yahoo and NFL Trade Rumors copies, a Yahoo reprint, an unrelated stat line and a Saints–Bengals game recap |
| `scenarios.yaml` | independent reporters, official statement, conflicting duration, genuine rumor, negation, substring collision, historical team, multi-team game and trade |

Tests that read it:

- `internal/application/evidence_golden_test.go`: every case, with shuffled
  feed orders, replay and legacy (pre-EVID) stored rows.
- `internal/e2e/evidence_golden_test.go`: `shough-incident` through the real
  binary, the restore path and Hugo.
- `internal/clustereval/testdata/corpus.json` case `evid05-shough-incident`:
  the incident in the labelled clustering corpus (`cluster eval --gate`).

None of them uses the network.

## Provenance

Every article states its `provenance`:

| `provenance` | Metadata |
| --- | --- |
| `recovered` | Title, URL, source ID and publication time exactly as production stored them. They were recovered from the read-only `relevance reclassify --dry-run` report and the reclassify backup of 2026-12-03 (Turso rows). The summary is a bounded factual paraphrase of the stored feed description, not the original text. |
| `synthetic` | Written for this corpus. For the incident URLs, a minimal paraphrase of the reported headline built from the URL slug. Every other synthetic case uses fictional players. |

Recovered: the NFL Trade Rumors (`nfltraderrumors`) and Yahoo Sports
(`yahoo-sports-nfl`) reports, the PFT report's title, URL and time
(`pft-nbc`), and the Week 12 stat line.

Not recovered, and therefore synthetic:

- **CBS Sports, Sportsnet, NFL.com and FOX 8.** Both recovery sources hold
  only the rows the reclassification changed (retagged or quarantined), and
  these were not among them. The CBS row, if stored, was left unchanged.
  The NFL.com feed (`nfl-com`) is disabled. HuddleScope does not ingest
  Sportsnet or FOX 8, so `sportsnet` and `fox8live` are declared for the
  test only, under the strict policy. Their titles paraphrase the URL slugs. Their summaries attribute
  the report to NFL Network's Tom Pelissero, the reporter the recovered NFL
  Trade Rumors description names.
- **The PFT summary.** Production quarantined the PFT row as `ambiguous`
  without a stored summary, so its summary is synthetic.
- **Every feed byline.** No incident byline was stored.
- **The HuddleScope story page**
  (`/stories/breaking-saints-qb-tyler-shough-out-indefinitely-due-to-ac-joint-injury/`).
  It is HuddleScope's own output, so it is not a fixture: it is the
  `shough-incident` story itself, whose page slug comes from the NFL Trade
  Rumors headline.

No article body was fetched or copied. Summaries are at most 300 characters
(`TestEvidenceGolden_CorpusIsWellFormed`).

## Format

```yaml
now: 2026-12-02T12:00:00Z  # export clock (shough.yaml); one clock per corpus
sources:                   # publishers that are not configured feeds
  - {id: sportsnet, name: Sportsnet NFL, publication: Sportsnet}
cases:
  - name: shough-incident
    covers: [one_reporter_many_outlets, ...]  # scenarios the case pins
    articles:
      - id: nfltr
        provenance: recovered
        source: nfltraderrumors   # conf/sources.yaml ID, or a declared one
        published_at: 2026-12-01T19:00:50Z
        url: https://...
        title: "..."
        summary: "..."
        author: ""                # feed byline, optional
    stories:                      # every published story, exactly
      - members: [nfltr, yahoo]   # article ids grouped into it
        evidence: reported
        reasons: [...]            # exact story reason codes
        claims: {injury: reported}
        reports: 2                # distinct reports and origins
        origins: 1
        teams: [new-orleans-saints]  # homepage = story page = team listings
        demoted: false            # true: unverified score multiplier applied
        limitation: "..."         # optional: why this reviewed outcome is not ideal
    withheld: [id]                # articles the admission gate must not admit
```

Every article must appear in exactly one story or in `withheld`, and the
corpus must cover every scenario the issue lists. Both rules are checked by
`TestEvidenceGolden_CorpusIsWellFormed`.

## Changing an expected outcome

Expected outcomes are reviewed against [docs/evidence.md](../../../../docs/evidence.md)
and [docs/team-attribution.md](../../../../docs/team-attribution.md). Do not
copy the code's output into them. When a rule change moves a case, check
that the new outcome is right. If it is right but not ideal, record why in
`limitation`. If it is wrong, fix the rule.
