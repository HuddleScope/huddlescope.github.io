# Visual-test fixture (issue #150 / BRAND-07)

Fixed data for the visual regression and accessibility suite
(`tests/visual`, see `docs/visual-testing.md`). Unlike the main sample in
`web/fixtures/`, it contains **no demo markers**, so `scripts/visual-build.sh`
can package it with `huddlescope export package` and render it through the
production build path (`scripts/site-build.sh`).

| Story | Covers |
|-------|--------|
| `visual-multi-source-trade` | featured card with a photo (hero, issue #323), six publishers (`+2 more`), confirmed |
| `visual-long-headline` | a long real-world RSS headline, a long publisher name and a URL in the summary (overflow at 320 px) |
| `visual-short-story` | a very short headline and summary from one publisher, with a thumbnail photo |

`data/homepage.json` and `data/feeds.json` are the snapshot data;
`stories/*.md` are the story pages; `media/` holds the prepared photo
variants they reference (synthetic drawings, content-addressed names, packaged
with `export package --media-dir`). `visual-long-headline` stays text only, so
the homepage mixes photo and text-only cards. Changing anything here changes the
screenshots: refresh the baselines in the same PR (`docs/visual-testing.md`).
