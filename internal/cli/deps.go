package cli

import (
	"time"

	"github.com/HuddleScope/huddlescope.github.io/internal/adapters/publish"
	"github.com/HuddleScope/huddlescope.github.io/internal/adapters/rss"
	"github.com/HuddleScope/huddlescope.github.io/internal/adapters/storage"
	"github.com/HuddleScope/huddlescope.github.io/internal/application"
	"github.com/HuddleScope/huddlescope.github.io/internal/config"
	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
	"github.com/HuddleScope/huddlescope.github.io/internal/types"
)

// Re-export types from internal/types for convenience
type (
	ExitError               = types.ExitError
	RunResult               = types.RunResult
	LoadConfigFunc          = types.LoadConfigFunc
	NewRepoFunc             = types.NewRepoFunc
	NewAppFunc              = types.NewAppFunc
	NewPublisherFunc        = types.NewPublisherFunc
	NewFetcherFunc          = types.NewFetcherFunc
	NowFunc                 = types.NowFunc
	LoadHeartbeatFunc       = types.LoadHeartbeatFunc
	NewRetentionServiceFunc = types.NewRetentionServiceFunc
	NewIngestRunRepoFunc    = types.NewIngestRunRepoFunc
	NewManifestStoreFunc    = types.NewManifestStoreFunc
	Deps                    = types.Deps
	Option                  = types.Option
)

// NewExitError creates a new ExitError.
func NewExitError(code int, err error) *ExitError {
	return types.NewExitError(code, err)
}

// NewDeps creates a new deps instance with options.
func NewDeps(opts ...Option) *Deps {
	return types.NewDeps(opts...)
}

// DefaultDeps returns a deps instance with default values.
func DefaultDeps() *Deps {
	return types.DefaultDeps()
}

// DefaultLoadConfig is the default configuration loader (issue #158: accepts
// flag overrides that win over env/file).
func DefaultLoadConfig(path string, o config.Overrides) (config.Config, error) {
	return config.LoadWith(path, o)
}

// DefaultNewRepository is the default repository constructor.
func DefaultNewRepository(cfg config.StorageConfig) (domain.Repository, error) {
	return storage.NewRepository(cfg)
}

// DefaultNewApp is the default application constructor.
func DefaultNewApp(opts []application.Option) *application.Application {
	return application.New(opts...)
}

// DefaultNewPublisher is the default publisher constructor.
func DefaultNewPublisher() *publish.LogPublisher {
	return publish.NewLogPublisher()
}

// DefaultNewFetcher is the default fetcher constructor.
func DefaultNewFetcher(source domain.FeedSource, opts ...rss.Option) domain.FeedFetcher {
	rateLimiter := rss.NewHostRateLimiter(1 * time.Second)
	etagCache := rss.NewETagCache()
	// Caller options (the runner's configured request profile, timeout,
	// shared limiter and cache) override these defaults (issue #328).
	defaults := []rss.Option{
		rss.WithDefaultTimeout(rss.DefaultFeedTimeout),
		rss.WithRateLimiter(rateLimiter),
		rss.WithETagCache(etagCache),
	}
	return rss.NewHTTPFetcher(source, append(defaults, opts...)...)
}

// DefaultNow is the default time function.
func DefaultNow() time.Time {
	return time.Now().UTC()
}

// DefaultLoadHeartbeat is the default heartbeat loader.
func DefaultLoadHeartbeat(path string) (*domain.Heartbeat, bool, error) {
	return types.LoadHeartbeat(path)
}

// WithOutput sets the output writer.
func WithOutput(w interface{ Write([]byte) (int, error) }) Option {
	return types.WithOutput(w)
}

// WithErrorOutput sets the error writer.
func WithErrorOutput(w interface{ Write([]byte) (int, error) }) Option {
	return types.WithErrorOutput(w)
}

// WithLoadConfig sets the configuration loader.
func WithLoadConfig(fn LoadConfigFunc) Option {
	return types.WithLoadConfig(fn)
}

// WithNewRepository sets the repository constructor.
func WithNewRepository(fn NewRepoFunc) Option {
	return types.WithNewRepository(fn)
}

// WithNewApp sets the application constructor.
func WithNewApp(fn NewAppFunc) Option {
	return types.WithNewApp(fn)
}

// WithNewPublisher sets the publisher constructor.
func WithNewPublisher(fn NewPublisherFunc) Option {
	return types.WithNewPublisher(fn)
}

// WithNewFetcher sets the fetcher constructor.
func WithNewFetcher(fn NewFetcherFunc) Option {
	return types.WithNewFetcher(fn)
}

// WithNow sets the time function.
func WithNow(fn NowFunc) Option {
	return types.WithNow(fn)
}

// WithLoadHeartbeat sets the heartbeat loader.
func WithLoadHeartbeat(fn LoadHeartbeatFunc) Option {
	return types.WithLoadHeartbeat(fn)
}

// WithNewRetentionService sets the retention service constructor (issue #120).
func WithNewRetentionService(fn NewRetentionServiceFunc) Option {
	return func(d *Deps) {
		d.NewRetentionService = fn
	}
}

// WithNewIngestRunRepo sets the ingest-run repository constructor (issue #159).
func WithNewIngestRunRepo(fn NewIngestRunRepoFunc) Option {
	return func(d *Deps) {
		d.NewIngestRunRepo = fn
	}
}

// DefaultNewIngestRunRepository is the default ingest-run repository
// constructor (issue #159).
func DefaultNewIngestRunRepository(cfg config.StorageConfig) (domain.IngestRunRepository, error) {
	return types.DefaultNewIngestRunRepository(cfg)
}

// DefaultNewManifestStore is the default deployed-manifest store constructor
// (issue #247 / PUB-01).
func DefaultNewManifestStore(cfg config.StorageConfig) (domain.DeployedManifestStore, error) {
	return types.DefaultNewManifestStore(cfg)
}

// WithNewManifestStore sets the deployed-manifest store constructor on an
// existing Deps (issue #247 / PUB-01).
func WithNewManifestStore(fn NewManifestStoreFunc) Option {
	return func(d *Deps) {
		d.NewManifestStore = fn
	}
}

// WithNewAdmissionStore sets the reclassification store constructor (issue
// #337).
func WithNewAdmissionStore(fn types.NewAdmissionStoreFunc) Option {
	return func(d *Deps) {
		d.NewAdmissionStore = fn
	}
}
