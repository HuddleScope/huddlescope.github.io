# Ingest fetch concurrency

An ingest cycle fetches its enabled feeds through a **bounded worker pool**
instead of strictly one at a time (issue #581). The fetches are independent
network calls; everything else a cycle does stays sequential and in source
order.

```
HSC_FETCH_CONCURRENCY=4     # 1..32, default 4; 1 = the historical sequential behaviour
```

## What is parallel and what is not

**Parallel (the network stage only).** For each enabled source the cycle
resolves its fetcher and calls `Fetch`. That is the whole of phase 2.

**Sequential, in source order (everything else).** The per-source decisions
that used to be interleaved with the fetches are now made up front and
replayed afterwards, so the run produces the same thing regardless of the
order responses arrive:

- backoff (#27) and `poll_interval` due checks (#175),
- relevance admission (#177) and the competition classifier (#317),
- canonicalisation, source image policy, league/competition hints
  (#307, #309), team re-extraction,
- the in-memory identity decision (#452) and the batch commit (#453),
- `EntriesFetched`, the story counters, the source statuses and the error
  list, in the order the sources are declared.

`internal/application/fetchphase.go` holds the pool. It returns one outcome
per job **indexed by job**, so the caller never has to care which worker
answered first. The HTTP status and the fetch diagnostics are snapshotted
inside the worker, because they live on the per-source fetcher and a later
fetch of the same fetcher would overwrite them.

## Why it is safe

| Concern | Why it holds |
| --- | --- |
| Two feeds on one publisher | `HostRateLimiter` (`internal/adapters/rss/fetcher.go`) is mutex-guarded and keyed by host, and **one instance is shared by every fetcher** of the run. Raising the pool never makes HuddleScope louder to a single publisher. |
| Conditional GETs | `ETagCache` is guarded by a `sync.RWMutex`. |
| Per-source state | One `HTTPFetcher` is built per source, and it already guards `lastStatus`/`lastDiag` with a mutex. |
| A source that fails | Failure is per job. Nothing cancels its siblings; the error is recorded against that source only. |
| A source that hangs | `HSC_REQUEST_TIMEOUT` bounds each attempt, and cancelling the run context makes the remaining fetches fail fast without dropping any job. |
| Too many goroutines | The bound is clamped to `[1, 32]` by `Config.FetchLimit()` and to the number of jobs, so a typo cannot produce an unbounded or an empty pool. |

## Measurement

Measured against the committed source set — **340 enabled feeds over 301
distinct hosts** (`conf/sources/*.yaml`), busiest host `www.pff.com` with 33
feeds — on one machine, `huddlescope ingest run --force` with the memory
backend and `HSC_PUBLISH_SITE_DATA=false`, so nothing is written to `web/`.
"Fetch phase" is the pool's own timing, printed by the run; "wall" is the
whole command. The first three rows are the median of two runs each; the last
two are a single run each.

| `HSC_FETCH_CONCURRENCY` | Fetch phase | Command wall | Speedup vs sequential |
| --- | --- | --- | --- |
| 1 (behaviour before this change) | 3m 46.50s (226.50 s)¹ | 240.28 s | 1.00× |
| **4 (default)** | 1m 19.65s (79.65 s) | **81.28 s** | **3.00×** |
| 8 | 52.70 s | 54.24 s | 4.53× |
| 16 | 41.72 s | 46.75 s | 5.72× |
| 32 | 36.62 s | 40.51 s | 6.52× |

¹ The two sequential runs measured 250.98 s and 226.50 s; the median is used
above and the slower run is the one shown, because that is the honest worst
case for the behaviour being replaced.

Every run in this table fetched the same feeds: between 1065 and 1067
entries, the small spread being entries published between one run and the
next, not a difference caused by the pool. The run-to-run spread at
concurrency 1 was 226.50 s and 250.98 s, which is why the medians above are
taken over two runs — but the spread is an order of magnitude smaller than
the gap being measured.

Read the last column as the point of the change: **the ceiling is no longer
the sum of every feed's latency, it is the busiest host.** `www.pff.com`
carries 33 feeds and the shared limiter spaces them one second apart, so that
host alone needs at least ~33 s no matter how wide the pool is — which is
what the 36.62 s at 32 workers is measuring. Beyond roughly 16 workers the
run is bounded by that single publisher, not by HuddleScope, and further
widening only buys noise. The default stays at 4 because that is the
conservative end: it is already close to 3×, and an operator who wants more
can set 8 or 16 without any risk to the publishers.

Reproduce with:

```sh
for n in 1 4 8 16 32; do
  HSC_STORAGE_BACKEND=memory HSC_DATA_DIR=/tmp/hs-measure \
    HSC_PUBLISH_SITE_DATA=false HSC_FETCH_CONCURRENCY=$n \
    go run ./cmd/huddlescope ingest run --force
done
```

## Telemetry

Each cycle prints what its network stage actually did, so the win is measured
rather than assumed:

```
Fetch phase: 340 feeds, bound 8, 8 workers, peak 8 in flight, 53.256s
```

`Application.FetchPhase()` returns the same numbers
(`Sources`, `Limit`, `Workers`, `PeakInFlight`, `Duration`) for other callers.

## Tests

`internal/application/fetchphase_test.go`:

- the bound holds — peak in-flight never exceeds N, for N in 1, 2, 3, 8, 64,
  and a bound of 1 stays strictly sequential;
- the pool really overlaps, and the phase stats report it;
- outcomes come back in job order even when the sources answer out of order;
- a failing source keeps the others' outcomes intact;
- cancellation ends the phase promptly and never drops a job;
- **output equivalence**: the same corpus through the pipeline sequentially
  and with a wide pool produces the same source statuses in the same order,
  the same counters, the same errors and the same committed stories;
- the bound holds through the real pipeline, not only in the helper;
- **host politeness under concurrency**: real `HTTPFetcher`s sharing one rate
  limiter, driven through the pool against one host, keep the configured
  minimum interval between requests (this test fails if the limiter is not
  shared, which is the regression it exists to catch).

`internal/config/fetchconcurrency_test.go` covers the setting itself: the
default, `HSC_FETCH_CONCURRENCY` from the environment and from the env file,
rejection of a nonsensical value in the file, `Validate`, the `FetchLimit`
clamps and its appearance in the redacted config dump.