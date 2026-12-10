package application

// Issue #458 / SNAP-09: resource-consumption benchmarks for the snapshot
// pipeline. They measure the in-memory ingest+commit path, its idempotent
// replay and the snapshot→artifact→restore round trip at a configurable
// synthetic scale (HSC_BENCH_ENTRIES, default 400 entries), reporting the
// committed heap alongside the wall time.
//
// These are benchmarks, not tests: `go test ./...` compiles them but runs
// nothing unless -bench is given. The production-scale resource story (query
// counts, billed rows, GHCR sizes, Hugo build time) lives in the performance
// report (docs/snap-09-resource-report.md), which combines these numbers with
// measured CLI runs.

import (
	"bytes"
	"compress/gzip"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"testing"
	"time"

	"github.com/HuddleScope/huddlescope.github.io/internal/adapters/storage/sqlite"
	"github.com/HuddleScope/huddlescope.github.io/internal/config"
	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
	"github.com/HuddleScope/huddlescope.github.io/internal/snapshotv1"
)

// benchSourcesYAML is the benchmark source registry: the two synthetic
// sources the bench feeds publish under.
const benchSourcesYAML = `sources:
  - id: bench-espn
    name: Bench ESPN
    url: https://bench.example/espn/rss
    enabled: true
    admission: nfl_dedicated
    admission_reason: SNAP-09 benchmark fixture
  - id: bench-nfl
    name: Bench NFL
    url: https://bench.example/nfl/rss
    enabled: true
    admission: nfl_dedicated
    admission_reason: SNAP-09 benchmark fixture
`

// benchNow is the fixed clock of the benchmarks: a pinned clock is what makes
// replay and re-projection identities comparable (issue #458).
var benchNow = time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)

// benchEntries returns n synthetic feed entries across two sources, every item
// mentioning a registered team so the snapshot's competition gate is satisfied
// at scale.
func benchEntries(n int) []domain.FeedEntry {
	teams := []string{"Kansas City Chiefs", "Philadelphia Eagles", "Dallas Cowboys", "San Francisco 49ers"}
	sources := []string{"bench-espn", "bench-nfl"}
	out := make([]domain.FeedEntry, 0, n)
	for i := 0; i < n; i++ {
		src := sources[i%len(sources)]
		out = append(out, domain.FeedEntry{
			Title:       fmt.Sprintf("%s close out a busy week of team news %d", teams[i%len(teams)], i),
			Summary:     fmt.Sprintf("Summary of the %dth team news item for benchmarking.", i),
			Source:      src,
			PublishedAt: benchNow.Add(-time.Duration(i) * time.Minute),
			URL:         fmt.Sprintf("https://bench.example/%s/%d", src, i),
			GUID:        fmt.Sprintf("%s-%d", src, i),
			Categories:  []string{"NFL"},
		})
	}
	return out
}

func benchEntryCount(b *testing.B) int {
	b.Helper()
	if v := os.Getenv("HSC_BENCH_ENTRIES"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n <= 0 {
			b.Fatalf("HSC_BENCH_ENTRIES=%q is not a positive integer", v)
		}
		return n
	}
	return 400
}

// benchApp builds an application over a fresh sqlite-file repository with the
// repo's committed conf (teams, leagues, relevance), like production wires it.
func benchApp(b *testing.B, entries []domain.FeedEntry, dbPath string, registry bool) *Application {
	b.Helper()
	conf, err := filepath.Abs(filepath.Join("..", "..", "conf"))
	if err != nil {
		b.Fatalf("conf path: %v", err)
	}
	// The benchmark registry holds exactly the two bench sources: the artifact's
	// source set and publication names must cover every stored article.
	sourcesFile := filepath.Join(b.TempDir(), "sources.yaml")
	if err := os.WriteFile(sourcesFile, []byte(benchSourcesYAML), 0o600); err != nil {
		b.Fatalf("write sources fixture: %v", err)
	}
	for k, v := range map[string]string{
		"HSC_SOURCES_FILE":           sourcesFile,
		"HSC_LEAGUES_FILE":           filepath.Join(conf, "leagues.yaml"),
		"HSC_TEAMS_FILE":             filepath.Join(conf, "teams.yaml"),
		"HSC_ENTITIES_FILE":          filepath.Join(conf, "entities.yaml"),
		"HSC_CLUSTERING_FILE":        filepath.Join(conf, "clustering.yaml"),
		"HSC_RELEVANCE_FILE":         filepath.Join(conf, "nfl_relevance.yaml"),
		"HSC_COMPETITION_RULES_FILE": filepath.Join(conf, "competition_rules.yaml"),
	} {
		b.Setenv(k, v)
	}
	cfg, err := config.Load("")
	if err != nil {
		b.Fatalf("load config: %v", err)
	}
	repo, err := sqlite.NewRepository(dbPath)
	if err != nil {
		b.Fatalf("repository: %v", err)
	}
	teams, err := cfg.TeamRegistry()
	if err != nil {
		b.Fatalf("team registry: %v", err)
	}
	classifier, err := cfg.RelevanceClassifier()
	if err != nil {
		b.Fatalf("relevance classifier: %v", err)
	}
	opts := []Option{
		WithRepository(repo),
		WithTeamRegistry(teams),
		WithCompetitionRegistry(cfg.Competitions),
		WithRelevanceClassifier(classifier),
		WithClusterer(cfg.ClustererSettings()),
		WithScorer(domain.NewScorer().WithTime(benchNow)),
	}
	if clf, err := cfg.CompetitionClassifier(); err != nil {
		b.Fatalf("competition classifier: %v", err)
	} else if clf != nil {
		opts = append(opts, WithCompetitionClassifier(clf))
	}
	if registry {
		// The artifact's source set and publication names come from the
		// committed registry; ingest instead uses the injected fetchers.
		opts = append(opts, WithRegistry(cfg.SourceRegistry()))
		if out := os.Getenv("HSC_BENCH_ARTIFACT"); out != "" {
			opts = append(opts, WithJSONSnapshotOut(out))
		}
	} else {
		opts = append(opts, WithFeedFetchers(&mockFetcher{entries: entries}))
	}
	return New(opts...)
}

// benchDB returns one database path per iteration inside a single temp dir.
func benchDB(b *testing.B) func(int) string {
	b.Helper()
	dir := b.TempDir()
	return func(i int) string { return filepath.Join(dir, fmt.Sprintf("bench-%d.db", i)) }
}

// reportArtifactBytes reports the size of the last written v1 artifact,
// expanded and gzip-compressed: the GHCR payload accounting of issue #458.
func reportArtifactBytes(b *testing.B, path string) {
	b.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		b.Fatalf("read artifact: %v", err)
	}
	b.ReportMetric(float64(len(raw))/(1<<20), "MB_artifact_expanded")
	var buf bytes.Buffer
	zw, _ := gzip.NewWriterLevel(&buf, gzip.BestCompression)
	if _, err := zw.Write(raw); err != nil {
		b.Fatalf("gzip artifact: %v", err)
	}
	if err := zw.Close(); err != nil {
		b.Fatalf("gzip close: %v", err)
	}
	b.ReportMetric(float64(buf.Len())/(1<<20), "MB_artifact_compressed")
}

func reportHeap(b *testing.B, unit string) {
	b.Helper()
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	b.ReportMetric(float64(ms.HeapAlloc)/(1<<20), unit)
}

// BenchmarkSnap09IngestCommit measures one ingest+commit cycle: fetch,
// identity resolution, deduplication, clustering and the single transactional
// batch commit — the dominant per-cycle cost of the snapshot pipeline.
func BenchmarkSnap09IngestCommit(b *testing.B) {
	entries := benchEntries(benchEntryCount(b))
	dbOf := benchDB(b)
	apps := make([]*Application, b.N)
	for i := 0; i < b.N; i++ {
		apps[i] = benchApp(b, entries, dbOf(i), false)
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		res := apps[i].RunIngest(context.Background())
		if len(res.Errors) != 0 {
			b.Fatalf("ingest errors: %v", res.Errors)
		}
		reportHeap(b, "MB_ingest_heap")
	}
}

// BenchmarkSnap09IngestReplay measures the idempotent replay: a second pass
// over the same entries must decide "unchanged" for every entry and commit no
// divergent state — the cheap path the 48-cycles/day budget depends on.
func BenchmarkSnap09IngestReplay(b *testing.B) {
	entries := benchEntries(benchEntryCount(b))
	dbOf := benchDB(b)
	b.StopTimer()
	replays := make([]*Application, b.N)
	for i := 0; i < b.N; i++ {
		if res := benchApp(b, entries, dbOf(i), false).RunIngest(context.Background()); len(res.Errors) != 0 {
			b.Fatalf("first ingest errors: %v", res.Errors)
		}
		replays[i] = benchApp(b, entries, dbOf(i), false)
	}
	b.ResetTimer()
	b.StartTimer()
	for i := 0; i < b.N; i++ {
		res := replays[i].RunIngest(context.Background())
		if len(res.Errors) != 0 {
			b.Fatalf("replay errors: %v", res.Errors)
		}
		if res.StoriesCreated != 0 {
			b.Fatalf("replay created %d stories; want 0", res.StoriesCreated)
		}
		reportHeap(b, "MB_replay_heap")
	}
}

// BenchmarkSnap09SnapshotRestore measures the snapshot→artifact-state→restore
// round trip at scale: building the contract state from the committed snapshot
// and re-projecting it into a domain snapshot for the read-only consumer.
func BenchmarkSnap09SnapshotRestore(b *testing.B) {
	entries := benchEntries(benchEntryCount(b))
	ctx := context.Background()
	dbOf := benchDB(b)
	prime := benchApp(b, entries, dbOf(0), false)
	if res := prime.RunIngest(ctx); len(res.Errors) != 0 {
		b.Fatalf("prime ingest errors: %v", res.Errors)
	}
	b.StopTimer()
	restores := make([]struct {
		app   *Application
		state snapshotv1.State
		story int
	}, b.N)
	for i := 0; i < b.N; i++ {
		if res := benchApp(b, entries, dbOf(i), false).RunIngest(ctx); len(res.Errors) != 0 {
			b.Fatalf("ingest errors: %v", res.Errors)
		}
		app := benchApp(b, entries, dbOf(i), true)
		snapRes := app.RunSnapshot(ctx, benchNow)
		if len(snapRes.Errors) != 0 {
			b.Fatalf("snapshot errors: %v", snapRes.Errors)
		}
		state, err := app.buildJSONState(ctx, snapRes.Snapshot, benchNow)
		if err != nil {
			b.Fatalf("build json state: %v", err)
		}
		restores[i] = struct {
			app   *Application
			state snapshotv1.State
			story int
		}{app, state, len(snapRes.Snapshot.Stories)}
	}
	b.ResetTimer()
	b.StartTimer()
	for i := 0; i < b.N; i++ {
		back, err := restores[i].app.RestoreSiteSnapshot(restores[i].state, benchNow)
		if err != nil {
			b.Fatalf("restore: %v", err)
		}
		if len(back.Stories) != restores[i].story {
			b.Fatalf("restore dropped stories: %d != %d", len(back.Stories), restores[i].story)
		}
		if out := os.Getenv("HSC_BENCH_ARTIFACT"); out != "" {
			reportArtifactBytes(b, out)
		}
		reportHeap(b, "MB_restore_heap")
	}
}
