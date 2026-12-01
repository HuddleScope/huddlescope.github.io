# Edge-case fixtures (issue #251 / PUB-05)

Synthetic `homepage.json` variants built by `scripts/site-test.sh`, each in its
own temporary workspace, alongside the full sample in `web/fixtures/`:

| Case | Input | Expected |
|------|-------|----------|
| `empty/` | no stories, no latest articles | site builds, no story cards or story pages, freshness note shown |
| `single-story/` | one story (`top-free-agents-2024`) | one story card, one story page |
| `malformed/` | truncated JSON | Hugo build fails |

They derive from the main sample and keep its demo markers (story IDs), so
they can never pass `export validate` or reach a production build.
