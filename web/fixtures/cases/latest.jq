# Synthetic homepage.json for the latest-updates tests (issue #132). Run as
# `jq --argjson n N -f latest.jq web/fixtures/homepage.json`: N demo stories
# whose score order differs from their recency order (so ranked != latest),
# teams cycle through the sample team list, and every link is an
# example.com demo URL, so the output can never pass the demo-marker gate
# in `snapshot validate`.
. as $base
| [$base.teams[].slug] as $slugs
| $base + {
    stories: [range(1; $n + 1) as $i | {
      id: ("demo-latest-\($i)"),
      title: ("Demo latest headline \($i)"),
      summary: ("Demo summary \($i)"),
      firstPublishedAt: "2024-01-01T00:00:00Z",
      lastPublishedAt: (1704067200 + ((($i * 7) % $n) * 3600) | todate),
      score: (1000 - $i),
      evidenceLevel: "confirmed",
      publishers: [{id: "example", name: "Example", url: ("https://example.com/demo-latest/\($i)")}],
      teams: [$slugs[$i % ($slugs | length)]]
    }],
    latest: []
  }
