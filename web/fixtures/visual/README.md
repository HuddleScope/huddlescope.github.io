# Visual-test fixture (issue #150 / BRAND-07)

Fixed data for the visual regression and accessibility suite
(`tests/visual`, see `docs/visual-testing.md`). Unlike the main sample in
`web/fixtures/`, it contains **no demo markers**, so it is synthesized into
the committed v1 artifact `snapshot.tar.gz` (by `internal/fixturegen`,
refreshed under review with `TestCommittedArtifacts -update`) and rendered
through the production build path (`scripts/site-build.sh`).

| Story | Covers |
|-------|--------|
| `visual-multi-source-trade` | featured card with a photo (hero, issue #323), six publishers (`+2 more`), confirmed |
| `visual-long-headline` | a long real-world RSS headline, a long publisher name and a URL in the summary (overflow at 320 px) |
| `visual-short-story` | a very short headline and summary from one publisher, with a thumbnail photo |

`sources.yaml` is the curated feed directory the projection re-creates
`sources.json` from (issue #409): five publishers and nine feeds, one with
a permitted logo on `logos.synthetic-news.test` (served locally by
`tests/visual/pages.mjs`), a four-feed publisher with mixed, paused and
failed feeds, and a withheld feed URL. `data/homepage.json`,
`data/feeds.json`, `data/sources.json` and `data/heartbeat.json` are the
projection documents the artifact is synthesized from (`fixturegen`) and the
parity tests (`TestVisualFixtureProjectionParity`) regenerate byte for byte;
`media/` holds the prepared photo variants they reference (synthetic
drawings, content-addressed names, bundled in the artifact as its `media/`
member). `visual-long-headline` stays text only, so the homepage mixes photo
and text-only cards. Changing anything here changes the screenshots: refresh
the baselines in the same PR (`docs/visual-testing.md`).
