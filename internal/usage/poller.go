package usage

import (
	"context"
	"fmt"
	"sync"
	"time"
)

// defaultPollInterval is the minimum time between provider fetches when the
// Poller's Interval is unset. It keeps automated polling low-frequency so it
// stays cheap and does not itself consume meaningful quota.
const defaultPollInterval = 15 * time.Minute

// Poller wraps a UsageSource with bounded, low-frequency polling. It caches the
// most recent snapshot and only re-fetches when the cache is older than
// Interval, so polling the provider stays cheap. The cache also lets callers
// keep reasoning about the last known values (clearly stale) when a fetch
// fails, instead of treating unknown usage as zero.
//
// A Poller is safe for concurrent use.
type Poller struct {
	// Source is the underlying usage source. It must be non-nil.
	Source UsageSource
	// Interval is the minimum time between fetches. Get returns the cached
	// snapshot when it is newer than Interval without contacting the source.
	// Defaults to 15 minutes.
	Interval time.Duration

	mu       sync.Mutex
	cached   Snapshot
	hasCache bool
}

// Name identifies the underlying source.
func (p *Poller) Name() string { return p.Source.Name() }

// Get returns the freshest snapshot available. If the cached snapshot is newer
// than Interval it is returned without calling the source. Otherwise the source
// is fetched.
//
// When the fetch fails:
//   - if a cached snapshot exists, it is returned together with the error, so
//     callers can still see the last known values (which are stale);
//   - if there is no cache, the zero Snapshot and the error are returned.
//
// Callers should treat a non-nil error as "telemetry is not fresh" and may use
// the returned snapshot's ObservedAt (with Metric.Effective) to detect
// staleness.
func (p *Poller) Get(ctx context.Context) (Snapshot, error) {
	if p.Source == nil {
		return Snapshot{}, fmt.Errorf("usage: poller requires a source")
	}
	interval := p.Interval
	if interval <= 0 {
		interval = defaultPollInterval
	}

	p.mu.Lock()
	if p.hasCache && time.Since(p.cached.ObservedAt) < interval {
		cached := p.cached
		p.mu.Unlock()
		return cached, nil
	}
	p.mu.Unlock()

	snapshot, err := p.Source.Fetch(ctx)
	if err != nil {
		p.mu.Lock()
		cached, hasCache := p.cached, p.hasCache
		p.mu.Unlock()
		if hasCache {
			return cached, err
		}
		return Snapshot{}, err
	}

	p.mu.Lock()
	p.cached = snapshot
	p.hasCache = true
	p.mu.Unlock()
	return snapshot, nil
}

// Cached returns the most recent snapshot the Poller successfully fetched, if
// any. It does not contact the source. The second return value reports whether
// a snapshot has been cached.
func (p *Poller) Cached() (Snapshot, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.hasCache {
		return Snapshot{}, false
	}
	return p.cached, true
}
