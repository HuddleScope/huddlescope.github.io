package types

import (
	"fmt"
	"io"
	"os"
	"time"

	"github.com/HuddleScope/huddlescope.github.io/internal/adapters/heartbeat"
	"github.com/HuddleScope/huddlescope.github.io/internal/adapters/publish"
	"github.com/HuddleScope/huddlescope.github.io/internal/adapters/rss"
	"github.com/HuddleScope/huddlescope.github.io/internal/adapters/storage"
	"github.com/HuddleScope/huddlescope.github.io/internal/application"
	"github.com/HuddleScope/huddlescope.github.io/internal/config"
	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
)

// ExitError is a sentinel error type for exit code communication.
type ExitError struct {
	Code int
	Err  error
}

func (e *ExitError) Error() string {
	return e.Err.Error()
}

func (e *ExitError) Unwrap() error {
	return e.Err
}

// ExitCode returns the exit code.
func (e *ExitError) ExitCode() int {
	return e.Code
}

// NewExitError creates a new ExitError.
func NewExitError(code int, err error) *ExitError {
	return &ExitError{Code: code, Err: err}
}

// RunResult represents the result of running a command.
type RunResult struct {
	ExitCode int
	Error    error
}

// IsSuccess returns true if the command succeeded.
func (r *RunResult) IsSuccess() bool {
	return r.ExitCode == 0
}

// IsFailure returns true if the command failed.
func (r *RunResult) IsFailure() bool {
	return r.ExitCode != 0
}

// LoadConfigFunc is a function type for loading configuration.
// The second argument carries CLI-flag overrides that win over env/file
// (issue #158 / AC-1, AC-2). Pass config.Overrides{} for no overrides.
type LoadConfigFunc func(path string, o config.Overrides) (config.Config, error)

// DefaultLoadConfig is the default configuration loader.
func DefaultLoadConfig(path string, o config.Overrides) (config.Config, error) {
	return config.LoadWith(path, o)
}

// NewRepoFunc is a function type for creating a repository.
type NewRepoFunc func(cfg config.StorageConfig) (domain.Repository, error)

// DefaultNewRepository is the default repository constructor.
func DefaultNewRepository(cfg config.StorageConfig) (domain.Repository, error) {
	return storage.NewRepository(cfg)
}

// NewRuleRepoFunc is a function type for creating a correction-rule repository
// (issue #25). A nil function or an error result means no rule repository is
// available; the application then skips rule application (engine independence).
type NewRuleRepoFunc func(cfg config.StorageConfig) (domain.CorrectionRuleRepository, error)

// DefaultNewRuleRepository is the default correction-rule repository constructor.
func DefaultNewRuleRepository(cfg config.StorageConfig) (domain.CorrectionRuleRepository, error) {
	return storage.NewRuleRepository(cfg)
}

// NewRetentionServiceFunc is a function type for creating a retention service
// (issue #120 / HS-065).
type NewRetentionServiceFunc func(cfg config.StorageConfig) (domain.RetentionService, error)

// DefaultNewRetentionService is the default retention service constructor.
func DefaultNewRetentionService(cfg config.StorageConfig) (domain.RetentionService, error) {
	return storage.NewRetentionService(cfg)
}

// NewIngestRunRepoFunc is a function type for creating an ingest-run
// repository (issue #159 / HS-PORT-03).
type NewIngestRunRepoFunc func(cfg config.StorageConfig) (domain.IngestRunRepository, error)

// NewManifestStoreFunc is a function type for creating the deployed-manifest
// store (issue #247 / PUB-01). Used by `publish manifest get/put` to read or
// upsert the durable manifest behind the publish gate.
type NewManifestStoreFunc func(cfg config.StorageConfig) (domain.DeployedManifestStore, error)

// DefaultNewManifestStore is the default deployed-manifest store constructor.
func DefaultNewManifestStore(cfg config.StorageConfig) (domain.DeployedManifestStore, error) {
	return storage.NewDeployedManifestStore(cfg)
}

// DefaultNewIngestRunRepository is the default ingest-run repository
// constructor.
func DefaultNewIngestRunRepository(cfg config.StorageConfig) (domain.IngestRunRepository, error) {
	return storage.NewIngestRunRepository(cfg)
}

// NewLeaseRepoFunc is a function type for creating the ingest lease
// repository (issue #160 / HS-PORT-04). A nil function or an error result
// means no lease is available; the runner warns and proceeds without mutual
// exclusion (memory backend degradation, plan §3.3).
type NewLeaseRepoFunc func(cfg config.StorageConfig) (domain.LeaseRepository, error)

// DefaultNewLeaseRepository is the default lease repository constructor.
func DefaultNewLeaseRepository(cfg config.StorageConfig) (domain.LeaseRepository, error) {
	return storage.NewLeaseRepository(cfg)
}

// NewAdmissionStoreFunc is a function type for creating the reclassification
// store (issue #337).
type NewAdmissionStoreFunc func(cfg config.StorageConfig) (domain.AdmissionStore, error)

// DefaultNewAdmissionStore is the default reclassification store constructor.
func DefaultNewAdmissionStore(cfg config.StorageConfig) (domain.AdmissionStore, error) {
	return storage.NewAdmissionStore(cfg)
}

// NewMembershipStoreFunc is a function type for creating the league-membership
// migration store (issue #307).
type NewMembershipStoreFunc func(cfg config.StorageConfig) (domain.MembershipStore, error)

// DefaultNewMembershipStore is the default league-membership store constructor.
func DefaultNewMembershipStore(cfg config.StorageConfig) (domain.MembershipStore, error) {
	return storage.NewMembershipStore(cfg)
}

// NewAppFunc is a function type for creating an application.
type NewAppFunc func(opts []application.Option) *application.Application

// DefaultNewApp is the default application constructor.
func DefaultNewApp(opts []application.Option) *application.Application {
	return application.New(opts...)
}

// NewPublisherFunc is a function type for creating a publisher.
type NewPublisherFunc func() *publish.LogPublisher

// DefaultNewPublisher is the default publisher constructor.
func DefaultNewPublisher() *publish.LogPublisher {
	return publish.NewLogPublisher()
}

// NewFetcherFunc is a function type for creating a fetcher.
type NewFetcherFunc func(source domain.FeedSource, opts ...rss.Option) domain.FeedFetcher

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

// NowFunc is a function type for getting the current time.
type NowFunc func() time.Time

// DefaultNow is the default time function.
func DefaultNow() time.Time {
	return time.Now().UTC()
}

// LoadHeartbeatFunc is a function type for loading heartbeat data.
type LoadHeartbeatFunc func(path string) (*domain.Heartbeat, bool, error)

// DefaultLoadHeartbeat is the default heartbeat loader.
func DefaultLoadHeartbeat(path string) (*domain.Heartbeat, bool, error) {
	return heartbeat.Load(path)
}

// LoadHeartbeat loads heartbeat data from a file.
func LoadHeartbeat(path string) (*domain.Heartbeat, bool, error) {
	return heartbeat.Load(path)
}

// Deps holds dependencies for command wiring.
type Deps struct {
	Output              io.Writer
	ErrorOutput         io.Writer
	LoadConfig          LoadConfigFunc
	NewRepository       NewRepoFunc
	NewRuleRepo         NewRuleRepoFunc
	NewRetentionService NewRetentionServiceFunc
	NewIngestRunRepo    NewIngestRunRepoFunc
	NewLeaseRepo        NewLeaseRepoFunc
	NewManifestStore    NewManifestStoreFunc
	NewAdmissionStore   NewAdmissionStoreFunc
	NewMembershipStore  NewMembershipStoreFunc
	NewApp              NewAppFunc
	NewPublisher        NewPublisherFunc
	NewFetcher          NewFetcherFunc
	Now                 NowFunc
	LoadHeartbeat       LoadHeartbeatFunc
}

// NewDeps creates a new deps instance with options.
func NewDeps(opts ...Option) *Deps {
	d := &Deps{
		Output:              os.Stdout,
		ErrorOutput:         os.Stderr,
		LoadConfig:          DefaultLoadConfig,
		NewRepository:       DefaultNewRepository,
		NewRuleRepo:         DefaultNewRuleRepository,
		NewRetentionService: DefaultNewRetentionService,
		NewIngestRunRepo:    DefaultNewIngestRunRepository,
		NewLeaseRepo:        DefaultNewLeaseRepository,
		NewManifestStore:    DefaultNewManifestStore,
		NewAdmissionStore:   DefaultNewAdmissionStore,
		NewMembershipStore:  DefaultNewMembershipStore,
		NewApp:              DefaultNewApp,
		NewPublisher:        DefaultNewPublisher,
		NewFetcher:          DefaultNewFetcher,
		Now:                 DefaultNow,
		LoadHeartbeat:       DefaultLoadHeartbeat,
	}
	for _, opt := range opts {
		opt(d)
	}
	return d
}

// DefaultDeps returns a deps instance with default values.
// AddDeps attaches an ingest-run repository constructor to an existing Deps
// (issue #159 / HS-PORT-03). Used by the CLI layer to override the constructor
// for testing.
func AddDeps(d *Deps, fn NewIngestRunRepoFunc) {
	d.NewIngestRunRepo = fn
}

// WithNewLeaseRepo sets the lease repository constructor on an existing Deps
// (issue #160 / HS-PORT-04). A nil constructor disables the lease.
func WithNewLeaseRepo(fn NewLeaseRepoFunc) Option {
	return func(d *Deps) {
		d.NewLeaseRepo = fn
	}
}

func DefaultDeps() *Deps {
	return NewDeps()
}

// Option is a functional option for configuring Deps.
type Option func(*Deps)

// WithOutput sets the output writer.
func WithOutput(w io.Writer) Option {
	return func(d *Deps) {
		d.Output = w
	}
}

// WithErrorOutput sets the error writer.
func WithErrorOutput(w io.Writer) Option {
	return func(d *Deps) {
		d.ErrorOutput = w
	}
}

// WithLoadConfig sets the configuration loader.
func WithLoadConfig(fn LoadConfigFunc) Option {
	return func(d *Deps) {
		d.LoadConfig = fn
	}
}

// WithNewRepository sets the repository constructor.
func WithNewRepository(fn NewRepoFunc) Option {
	return func(d *Deps) {
		d.NewRepository = fn
	}
}

// WithNewRuleRepo sets the correction-rule repository constructor.
func WithNewRuleRepo(fn NewRuleRepoFunc) Option {
	return func(d *Deps) {
		d.NewRuleRepo = fn
	}
}

// WithNewApp sets the application constructor.
func WithNewApp(fn NewAppFunc) Option {
	return func(d *Deps) {
		d.NewApp = fn
	}
}

// WithNewPublisher sets the publisher constructor.
func WithNewPublisher(fn NewPublisherFunc) Option {
	return func(d *Deps) {
		d.NewPublisher = fn
	}
}

// WithNewFetcher sets the fetcher constructor.
func WithNewFetcher(fn NewFetcherFunc) Option {
	return func(d *Deps) {
		d.NewFetcher = fn
	}
}

// WithNow sets the time function.
func WithNow(fn NowFunc) Option {
	return func(d *Deps) {
		d.Now = fn
	}
}

// WithLoadHeartbeat sets the heartbeat loader.
func WithLoadHeartbeat(fn LoadHeartbeatFunc) Option {
	return func(d *Deps) {
		d.LoadHeartbeat = fn
	}
}

// Validate checks if the deps are properly configured.
func (d *Deps) Validate() error {
	if d.LoadConfig == nil {
		return fmt.Errorf("LoadConfig is nil")
	}
	if d.NewRepository == nil {
		return fmt.Errorf("NewRepository is nil")
	}
	if d.NewIngestRunRepo == nil {
		return fmt.Errorf("NewIngestRunRepo is nil")
	}
	if d.NewApp == nil {
		return fmt.Errorf("NewApp is nil")
	}
	if d.NewPublisher == nil {
		return fmt.Errorf("NewPublisher is nil")
	}
	if d.NewFetcher == nil {
		return fmt.Errorf("NewFetcher is nil")
	}
	if d.Now == nil {
		return fmt.Errorf("now is nil")
	}
	if d.LoadHeartbeat == nil {
		return fmt.Errorf("LoadHeartbeat is nil")
	}
	return nil
}
