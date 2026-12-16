// Package config provides configuration loading and validation.
package config

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

import "encoding/json"

import "gopkg.in/yaml.v3"

import "github.com/HuddleScope/huddlescope.github.io/internal/domain"

import "github.com/HuddleScope/huddlescope.github.io/internal/readbudget"

// Source represents a news source or feed.
type Source struct {
	ID           string
	Name         string
	URL          string
	FetchSeconds int
	// Additional registry fields (HS-006)
	Publication   string
	Priority      int
	Enabled       bool
	Language      string
	Timeout       int // seconds
	License       string
	AcceptableUse string
	Category      string // Content category (e.g., "national", "all-sports", "team-official")
	// Verification is the sources.yaml verification note; the value
	// requires_nfl_filter forces the strict admission policy (issue #177).
	Verification string
	// Admission is the explicit content admission policy (issue #334):
	// strict, nfl_dedicated or team_dedicated. Required in sources.yaml.
	Admission domain.AdmissionPolicy
	// AdmissionReason documents why a dedicated policy is trusted
	// (required for nfl_dedicated and team_dedicated).
	AdmissionReason string
	// Backoff overrides the global health backoff for this source (issue #27).
	Backoff *SourceBackoff
	// PollInterval is the minimum time between two fetches of this source
	// (issue #175, `poll_interval`); 0 polls it on every ingest run.
	PollInterval time.Duration
	// MaxEntries caps how many feed items one fetch keeps, newest first
	// (issue #175, `max_entries`); 0 keeps every item.
	MaxEntries int
	// HTTP holds the source's `http:` request overrides (issue #328): only
	// user_agent and accept. Empty fields inherit HSC_USER_AGENT /
	// HSC_FEED_ACCEPT, then the built-in profile.
	HTTP domain.HTTPProfile
	// Images is the source's `images:` policy (issue #320). Absent means
	// status unknown: no image of the source is eligible.
	Images domain.ImagePolicy
	// Logo is the source's `logo:` publisher-logo policy (issue #407),
	// separate from Images. Absent means status unknown: no logo metadata.
	Logo domain.LogoPolicy
	// Leagues are the competitions the source may cover (issue #306,
	// `leagues:`), resolved to league IDs of conf/leagues.yaml (groupings
	// expanded). A source that lists none covers the registry's defaults;
	// without a leagues file they stay empty (legacy single-league mode).
	Leagues []string `json:"Leagues,omitempty"`
	// Scope is dedicated (the publisher scopes the endpoint to one
	// competition) or mixed (issue #310, `scope:`). When omitted it is
	// dedicated for a dedicated admission policy, else mixed.
	Scope domain.SourceScope `json:"Scope,omitempty"`
	// Team is the team of a team feed (`team:`): an abbreviation, slug or
	// team ID of conf/teams/, checked against the source's leagues.
	Team string `json:"Team,omitempty"`
	// LeaguePriority is the per-league polling priority (issue #310,
	// `league_priority:`), keyed by league ID (groupings expanded).
	LeaguePriority map[string]int `json:"LeaguePriority,omitempty"`
	// declaredLeagues are the competitions listed in `leagues:` before
	// expansion (a dedicated source names exactly one).
	declaredLeagues []string
	// declaredPriority is `league_priority:` before expansion.
	declaredPriority map[string]int
}

// MaxPollInterval bounds `poll_interval`: a longer interval would let a
// healthy source look stale (no successful fetch for 24h) between polls.
const MaxPollInterval = 12 * time.Hour

// SourceBackoff is a per-source override of the health backoff thresholds
// (issue #27). Nil fields inherit the global `health:` value; After = 0
// disables backoff for the source.
type SourceBackoff struct {
	After *int
	Base  *time.Duration
	Max   *time.Duration
}

// yamlHealth is the `health:` block of the sources file (issue #27).
// Durations use Go syntax ("90m", "24h").
type yamlHealth struct {
	Window              *int   `yaml:"window"`
	BackoffAfter        *int   `yaml:"backoff_after"`
	BackoffBase         string `yaml:"backoff_base"`
	BackoffMax          string `yaml:"backoff_max"`
	RepeatedNotModified *int   `yaml:"repeated_not_modified"`
	QuietAfter          string `yaml:"quiet_after"`
}

// yamlHTTP is a source's `http:` request profile override (issue #328).
// Only the documented keys are accepted: any other key (a cookie, an
// authorization header, ...) fails config validation instead of being
// silently ignored.
type yamlHTTP struct {
	UserAgent string
	Accept    string
}

// UnmarshalYAML decodes the block strictly.
func (h *yamlHTTP) UnmarshalYAML(node *yaml.Node) error {
	var raw map[string]string
	if err := node.Decode(&raw); err != nil {
		return fmt.Errorf("http: must map user_agent/accept to strings: %w", err)
	}
	for k, v := range raw {
		switch k {
		case "user_agent":
			h.UserAgent = v
		case "accept":
			h.Accept = v
		default:
			return fmt.Errorf("http: unsupported key %q (allowed: user_agent, accept)", k)
		}
	}
	return nil
}

// yamlImages is a source's `images:` policy block (issue #320). Unknown
// keys fail configuration loading, so a misspelt permission is never
// silently ignored.
type yamlImages struct {
	policy domain.ImagePolicy
}

// UnmarshalYAML decodes the block strictly.
func (y *yamlImages) UnmarshalYAML(node *yaml.Node) error {
	var raw struct {
		Status            string   `yaml:"status"`
		Evidence          string   `yaml:"evidence"`
		Attribution       string   `yaml:"attribution"`
		AllowedHosts      []string `yaml:"allowed_hosts"`
		Transformations   []string `yaml:"transformations"`
		DescriptionImages bool     `yaml:"description_images"`
		PageMetadata      bool     `yaml:"page_metadata"`
		ArticleHosts      []string `yaml:"article_hosts"`
		PageMetadataLimit int      `yaml:"page_metadata_limit"`
		Delivery          string   `yaml:"delivery"`
		Cache             bool     `yaml:"cache"`
	}
	if node.Kind != yaml.MappingNode {
		return fmt.Errorf("images: must be a mapping")
	}
	known := map[string]bool{
		"status": true, "evidence": true, "attribution": true, "allowed_hosts": true,
		"transformations": true, "description_images": true, "page_metadata": true,
		"article_hosts": true, "page_metadata_limit": true, "delivery": true, "cache": true,
	}
	for i := 0; i+1 < len(node.Content); i += 2 {
		if k := node.Content[i].Value; !known[k] {
			return fmt.Errorf("images: unsupported key %q", k)
		}
	}
	if err := node.Decode(&raw); err != nil {
		return fmt.Errorf("images: %w", err)
	}
	status, err := domain.ParseImagePolicyStatus(raw.Status)
	if err != nil {
		return err
	}
	// An absent key stays the zero value (delivery none).
	var delivery domain.ImageDelivery
	if strings.TrimSpace(raw.Delivery) != "" {
		if delivery, err = domain.ParseImageDelivery(raw.Delivery); err != nil {
			return err
		}
	}
	y.policy = domain.ImagePolicy{
		Delivery:          delivery,
		Cache:             raw.Cache,
		Status:            status,
		Evidence:          strings.TrimSpace(raw.Evidence),
		Attribution:       strings.TrimSpace(raw.Attribution),
		AllowedHosts:      raw.AllowedHosts,
		Transformations:   raw.Transformations,
		DescriptionImages: raw.DescriptionImages,
		PageMetadata:      raw.PageMetadata,
		ArticleHosts:      raw.ArticleHosts,
		PageMetadataLimit: raw.PageMetadataLimit,
	}
	return nil
}

// yamlLogo is a source's `logo:` publisher-logo policy block (issue #407),
// decoded as strictly as `images:`.
type yamlLogo struct {
	policy domain.LogoPolicy
}

// UnmarshalYAML decodes the block strictly.
func (y *yamlLogo) UnmarshalYAML(node *yaml.Node) error {
	var raw struct {
		Status       string   `yaml:"status"`
		Evidence     string   `yaml:"evidence"`
		AllowedHosts []string `yaml:"allowed_hosts"`
		Delivery     string   `yaml:"delivery"`
	}
	if node.Kind != yaml.MappingNode {
		return fmt.Errorf("logo: must be a mapping")
	}
	known := map[string]bool{"status": true, "evidence": true, "allowed_hosts": true, "delivery": true}
	for i := 0; i+1 < len(node.Content); i += 2 {
		if k := node.Content[i].Value; !known[k] {
			return fmt.Errorf("logo: unsupported key %q", k)
		}
	}
	if err := node.Decode(&raw); err != nil {
		return fmt.Errorf("logo: %w", err)
	}
	status, err := domain.ParseImagePolicyStatus(raw.Status)
	if err != nil {
		return fmt.Errorf("logo.status must be unknown, denied or allowed, got %q", raw.Status)
	}
	var delivery domain.LogoDelivery
	if strings.TrimSpace(raw.Delivery) != "" {
		if delivery, err = domain.ParseLogoDelivery(raw.Delivery); err != nil {
			return err
		}
	}
	y.policy = domain.LogoPolicy{
		Status:       status,
		Evidence:     strings.TrimSpace(raw.Evidence),
		AllowedHosts: raw.AllowedHosts,
		Delivery:     delivery,
	}
	return nil
}

// yamlBackoff is a source's `backoff:` override (issue #27).
type yamlBackoff struct {
	After *int   `yaml:"after"`
	Base  string `yaml:"base"`
	Max   string `yaml:"max"`
}

func parseYAMLDuration(field, v string) (*time.Duration, error) {
	if v == "" {
		return nil, nil
	}
	d, err := time.ParseDuration(v)
	if err != nil {
		return nil, fmt.Errorf("%s: invalid duration %q: %w", field, v, err)
	}
	return &d, nil
}

// apply overlays the block onto p.
func (h *yamlHealth) apply(p domain.SourceHealthPolicy) (domain.SourceHealthPolicy, error) {
	if h == nil {
		return p, nil
	}
	if h.Window != nil {
		p.Window = *h.Window
	}
	if h.BackoffAfter != nil {
		p.BackoffAfter = *h.BackoffAfter
	}
	if h.RepeatedNotModified != nil {
		p.RepeatedNotModified = *h.RepeatedNotModified
	}
	for _, f := range []struct {
		name, raw string
		dst       *time.Duration
	}{{"health.backoff_base", h.BackoffBase, &p.BackoffBase}, {"health.backoff_max", h.BackoffMax, &p.BackoffMax}, {"health.quiet_after", h.QuietAfter, &p.QuietAfter}} {
		d, err := parseYAMLDuration(f.name, f.raw)
		if err != nil {
			return p, err
		}
		if d != nil {
			*f.dst = *d
		}
	}
	return p, p.Validate()
}

func (b *yamlBackoff) toConfig(sourceID string) (*SourceBackoff, error) {
	if b == nil {
		return nil, nil
	}
	base, err := parseYAMLDuration("source "+sourceID+" backoff.base", b.Base)
	if err != nil {
		return nil, err
	}
	maxD, err := parseYAMLDuration("source "+sourceID+" backoff.max", b.Max)
	if err != nil {
		return nil, err
	}
	return &SourceBackoff{After: b.After, Base: base, Max: maxD}, nil
}

// SourceHealthPolicy returns the global feed quality thresholds (issue #27):
// the sources file's `health:` block over the built-in defaults.
func (c Config) SourceHealthPolicy() domain.SourceHealthPolicy {
	if c.HealthPolicy == nil {
		return domain.DefaultSourceHealthPolicy()
	}
	return *c.HealthPolicy
}

// HealthPolicyFor returns the thresholds for one source: the global policy
// with the source's `backoff:` override applied.
func (c Config) HealthPolicyFor(sourceID string) domain.SourceHealthPolicy {
	p := c.SourceHealthPolicy()
	for _, s := range c.Sources {
		if s.ID != sourceID || s.Backoff == nil {
			continue
		}
		if s.Backoff.After != nil {
			p.BackoffAfter = *s.Backoff.After
		}
		if s.Backoff.Base != nil {
			p.BackoffBase = *s.Backoff.Base
		}
		if s.Backoff.Max != nil {
			p.BackoffMax = *s.Backoff.Max
		}
	}
	return p
}

// YAMLTeam represents the structure of a team in YAML config files.
type YAMLTeam struct {
	Slug         string   `yaml:"slug"`
	Name         string   `yaml:"name"`
	ShortName    string   `yaml:"short_name"`
	Abbreviation string   `yaml:"abbreviation"`
	Aliases      []string `yaml:"aliases,omitempty"`
	Division     string   `yaml:"division,omitempty"`
	// OtherSportNames are other leagues' teams sharing this nickname
	// (issue #336); they never attribute this team.
	OtherSportNames []string `yaml:"other_sport_names,omitempty"`
	// Website is the team's official website (https URL), shown as a link
	// on the team's page. Optional.
	Website string `yaml:"website,omitempty"`
	// Issue #308 (ML-03): league-aware identity. ID is the stable
	// namespaced identity ("nfl:detroit-lions"; default <league>:<slug>),
	// League the competition the team plays in (default: the file's
	// `league:`), Affiliations its per-season league/conference/division.
	ID           string                `yaml:"id,omitempty"`
	League       string                `yaml:"league,omitempty"`
	Affiliations []YAMLTeamAffiliation `yaml:"affiliations,omitempty"`
}

// YAMLTeamAffiliation is one season of a team's competition membership.
type YAMLTeamAffiliation struct {
	Season     string `yaml:"season"`
	League     string `yaml:"league"`
	Conference string `yaml:"conference,omitempty"`
	Division   string `yaml:"division,omitempty"`
}

// YAMLTeamAttribution is the `attribution:` block of the teams file (issue
// #336): how background team mentions are recognized.
type YAMLTeamAttribution struct {
	BackgroundPrefixes []string `yaml:"background_prefixes"`
	BackgroundClauses  []string `yaml:"background_clauses"`
	MaxClauseGap       int      `yaml:"max_clause_gap"`
	// Contextual mentions (issue #342): opponents, comparisons and the
	// event cues that decide whether an opponent is part of the news.
	OpponentCues   []string          `yaml:"opponent_cues"`
	ComparisonCues []string          `yaml:"comparison_cues"`
	MaxCueGap      int               `yaml:"max_cue_gap"`
	EventCues      YAMLTeamEventCues `yaml:"event_cues"`
	// ProgramNameLeagues (issue #315): leagues whose teams are attributed by
	// their program (school) name alone in that league's stories.
	ProgramNameLeagues []string `yaml:"program_name_leagues"`
}

// YAMLTeamEventCues are the cue phrases of each event kind (issue #342).
type YAMLTeamEventCues struct {
	Game        []string `yaml:"game"`
	Injury      []string `yaml:"injury"`
	Transaction []string `yaml:"transaction"`
}

// Rules converts the block to domain attribution rules.
func (y YAMLTeamAttribution) Rules() domain.TeamAttributionRules {
	return domain.TeamAttributionRules{
		BackgroundPrefixes:   y.BackgroundPrefixes,
		BackgroundClauses:    y.BackgroundClauses,
		MaxClauseGap:         y.MaxClauseGap,
		OpponentCues:         y.OpponentCues,
		ComparisonCues:       y.ComparisonCues,
		MaxCueGap:            y.MaxCueGap,
		GameEventCues:        y.EventCues.Game,
		InjuryEventCues:      y.EventCues.Injury,
		TransactionEventCues: y.EventCues.Transaction,
		ProgramNameLeagues:   y.ProgramNameLeagues,
	}
}

// toConfigTeam converts YAMLTeam to config Team.
//
//nolint:staticcheck // S1016: struct literal required for explicit field mapping
func (yt YAMLTeam) toConfigTeam() Team {
	return Team{
		Slug:         yt.Slug,
		Name:         yt.Name,
		ShortName:    yt.ShortName,
		Abbreviation: yt.Abbreviation,
		Aliases:      yt.Aliases,
		Division:     yt.Division,

		OtherSportNames: yt.OtherSportNames,
		Website:         strings.TrimSpace(yt.Website),
		ID:              strings.TrimSpace(yt.ID),
		League:          strings.TrimSpace(yt.League),
		Affiliations:    yamlAffiliations(yt.Affiliations),
	}
}

func yamlAffiliations(in []YAMLTeamAffiliation) []domain.TeamAffiliation {
	if len(in) == 0 {
		return nil
	}
	out := make([]domain.TeamAffiliation, 0, len(in))
	for _, a := range in {
		out = append(out, domain.TeamAffiliation{
			Season:     strings.TrimSpace(a.Season),
			League:     strings.TrimSpace(a.League),
			Conference: strings.TrimSpace(a.Conference),
			Division:   strings.TrimSpace(a.Division),
		})
	}
	return out
}

// Team represents an NFL team with all its identifying information.
type Team struct {
	Slug         string   // Stable URL slug (e.g., "new-york-giants")
	Name         string   // Full legal name (e.g., "New York Giants")
	ShortName    string   // Short name (e.g., "Giants")
	Abbreviation string   // Official abbreviation (e.g., "NYG")
	Aliases      []string // Common alternative names and nicknames
	Division     string   // NFL division (optional)
	// OtherSportNames are other leagues' teams sharing the nickname (#336).
	OtherSportNames []string
	// Website is the team's official website (https URL), shown on its page.
	Website string
	// ID, League and Affiliations are the league-aware identity (#308).
	ID           string
	League       string
	Affiliations []domain.TeamAffiliation
}

// Config holds the application configuration.
type Config struct {
	ConfigFile  string
	SourcesFile string // Path to the YAML sources file or directory (issue #400; optional)
	TeamsFile   string // Path to the YAML teams file or directory (issue #515; optional)
	// New for issue #264: YAML file tuning dynamic people extraction.
	EntitiesFile string
	// ClusteringFile holds the story clustering tuning (issue #268,
	// default conf/clustering.yaml).
	ClusteringFile string
	// RelevanceFile holds the NFL relevance ruleset for mixed-sport feeds
	// (issue #177, default conf/nfl_relevance.yaml).
	RelevanceFile string
	// Relevance is the ruleset parsed from RelevanceFile; nil when the file
	// is missing (gated sources then fail closed).
	Relevance *domain.RelevanceRules
	// CompetitionRulesFile holds the competition classifier ruleset (issue
	// #309, default conf/competition_rules.yaml).
	CompetitionRulesFile string
	// CompetitionRules is the ruleset parsed from CompetitionRulesFile; nil
	// when the file, the competition registry or the relevance ruleset is
	// missing (the NFL relevance gate then decides alone, as before #309).
	CompetitionRules *domain.CompetitionRules
	// teamsFileLeague is the top-level `league:` of the teams file, the
	// league of every team that names none (issue #315).
	teamsFileLeague string
	// EvidenceFile holds the article evidence ruleset (issue #340, default
	// conf/evidence.yaml).
	EvidenceFile string
	// Evidence is the ruleset parsed from EvidenceFile; nil when the file is
	// missing (every story's evidence is then unknown).
	Evidence *domain.EvidenceRules
	// ScoringFile holds the homepage ranking knobs (issue #28, default
	// conf/scoring.yaml).
	ScoringFile string
	// MediaFile holds the image preparation tuning (issue #322, default
	// conf/media.yaml).
	MediaFile string
	// Media is the tuning parsed from MediaFile; DefaultMediaPolicy without
	// it.
	Media domain.MediaPolicy
	// ReadBudgetFile holds the read-consumption budget policy (issue #532,
	// default conf/read-budget.yaml).
	ReadBudgetFile string
	// ReadBudget is the budget policy parsed from ReadBudgetFile; the
	// disabled readbudget.DefaultPolicy when the file is missing.
	ReadBudget readbudget.Policy
	// UsageOperatorFile points at the operator-provided usage telemetry
	// file (issue #533): the JSON snapshot format of the internal/usage
	// operator source. When set, runs evaluate the read-consumption budget
	// from this file and emit deduplicated alerts; when empty, no usage
	// source is configured and the budget surface reports policy only.
	UsageOperatorFile string
	// BudgetAlertFile is the file persisting budget-alert dedup state
	// between runs (issue #533). Empty and ReadBudget enabled defaults to
	// data/budget-alerts.json.
	BudgetAlertFile string
	// LeaguesFile holds the competition registry (issue #306, default
	// conf/leagues.yaml).
	LeaguesFile string
	// Competitions is the registry parsed from LeaguesFile; nil when the
	// file is missing (legacy single-league mode, as before #306).
	Competitions *domain.CompetitionRegistry
	// Scoring is the policy parsed from ScoringFile; DefaultScorePolicy
	// when the file is missing.
	Scoring domain.ScorePolicy
	// ContentTypes are the editorial content type rules of ScoringFile's
	// content_types section (issue #131), sorted by name; nil without it.
	ContentTypes []domain.ContentTypeRule
	// Trends is the ranking-history and trend policy of ScoringFile's
	// trends section (issue #29); DefaultTrendPolicy without it.
	Trends domain.TrendPolicy
	// Clustering is the tuning parsed from ClusteringFile.
	Clustering ClusteringTuning
	// similarityThresholdSet records that HSC_SIMILARITY_THRESHOLD was set
	// explicitly (environment or --config file), so it wins over the
	// similarity_threshold of ClusteringFile.
	similarityThresholdSet bool
	// offline records that the loading command opens no storage backend
	// (Overrides.Offline), so the production storage requirements do not
	// apply to it.
	offline bool
	People  domain.PeopleConfig
	// EntityEntries is the controlled roster/coaching entity registry
	// (issue #32 / HS-032), from the registry section of conf/entities.yaml.
	EntityEntries []domain.RegistryEntity
	// New for issue #265: dynamic topic tags and tag cloud tuning.
	Topics domain.TopicConfig
	// Issue #148: export-time headline cleaning (acronyms, small words).
	Headlines domain.HeadlineConfig
	LogLevel  string
	UserAgent string
	// FeedAccept is the global default Accept header of feed requests
	// (HSC_FEED_ACCEPT, issue #328); empty uses the built-in value.
	FeedAccept     string
	RequestTimeout time.Duration
	// FetchConcurrency bounds how many enabled feeds an ingest cycle fetches
	// at the same time (issue #581). 1 restores the historical strictly
	// sequential behaviour; unset (0) resolves to the default through
	// FetchLimit. The bound is a ceiling on in-flight requests, not a rate: the
	// shared per-host rate limiter still spaces requests to the same host, so
	// raising this never makes one publisher busier.
	FetchConcurrency int
	HugoBaseURL      string
	StorageBackend   string
	TursoDatabaseURL string
	TursoAuthToken   string
	StoragePath      string // Path for sqlite-file backend
	Sources          []Source
	// HealthPolicy is the feed quality policy from the sources file's
	// `health:` block (issue #27); nil means built-in defaults.
	HealthPolicy *domain.SourceHealthPolicy
	Teams        []Team
	// TeamAttribution recognizes background team mentions (teams file
	// `attribution:`, issue #336).
	TeamAttribution domain.TeamAttributionRules
	Env             string
	// New for HS-013: lookback window
	LookbackWindow time.Duration
	// PublicationSkew is the clock skew tolerance of the shared publication
	// timestamp policy (issue #446): an entry more than the skew ahead of
	// the run clock is withheld from storage until eligible or corrected.
	// HSC_PUBLICATION_SKEW overrides it; the default is domain.PublicationSkew.
	PublicationSkew time.Duration
	// WorkingSetLimits configures the capacity guardrails of the bounded
	// working-set loads (issue #451 / SNAP-02) via HSC_WORKING_SET_MAX_*
	// variables. Zero values use the documented domain defaults; negative
	// values fail every load instead of silently truncating it.
	WorkingSetLimits domain.WorkingSetLimits
	// New for HS-021: heartbeat file path
	HeartbeatFile string
	// New for HS-056: Hugo snapshot file paths
	FeedsFile string // Path to feed health JSON output (production: web/data/feeds.json)
	DataDir   string // Hugo data output directory (production: web/data)
	DataFile  string // Homepage snapshot filename (production: homepage.json)
	// New for HS-061: Hugo content directory for generated story pages
	HugoContentDir string // Hugo content directory (production: web/content)
	// New for HS-024: clustering threshold and window
	SimilarityThreshold float64
	TemporalWindow      time.Duration
	// New for issue #25: minimum entity-set affinity for a scored merge.
	EntityAffinityMin float64
	// New for issue #262: maximum fraction of stories that may be quarantined
	// (invalid snapshot story or failed story page) before export fails.
	// 0 means no tolerance: any failure fails the export.
	MaxStoryFailureRatio float64
	// New for issue #120 (HS-065): retention policy for hot tables.
	RetentionEnabled    bool
	RetentionWindowDays int
	// Issue #427: the routine content window. Clustering, ranking and
	// publication only read stories published in this many days before the
	// run's as-of. It must not exceed the physical retention window, so the
	// logical window never expects rows retention already archived. Zero
	// means the built-in default (domain.DefaultContentRetentionDays).
	ContentRetentionDays int
	// New for issue #159 (HS-PORT-03): execution origin recorded on ingest
	// run rows (e.g., raspberry, vps, github-backup). Default "local".
	RunnerOrigin string
	// New for issue #158 (HS-PORT-02): site-data publish control. Values:
	// "auto" (default: dev writes files, production skips), "true", "false".
	PublishSiteData string
	// New for issue #158 (HS-PORT-02): opt-in single-line JSON run log.
	// "true"/"false" (default false). Non-secret; included in redacted output.
	JSONLog string
	// New for issue #165 (HS-PORT-09): test-only injected clock. Holds the
	// raw HSC_FAKE_NOW value (RFC3339). Non-secret; honored by EffectiveNow
	// only in dev, rejected in production (fail closed).
	FakeNow string
}

// StorageConfig carries the storage-backend options for repository
// construction. New backend options are added here and to
// storage.NewRepository only; call sites are unaffected.
type StorageConfig struct {
	Backend    string
	Path       string
	TursoURL   string
	TursoToken string
	// WorkingSet configures the capacity guardrails of the bounded
	// working-set loads (issue #451 / SNAP-02). Zero values use the
	// documented domain defaults; negative values fail every load.
	WorkingSet domain.WorkingSetLimits
}

// Storage returns the storage configuration for repository construction.
func (c Config) Storage() StorageConfig {
	return StorageConfig{
		Backend:    c.StorageBackend,
		Path:       c.StoragePath,
		TursoURL:   c.TursoDatabaseURL,
		TursoToken: c.TursoAuthToken,
		WorkingSet: c.WorkingSetLimits,
	}
}

const (
	defaultLogLevel       = "info"
	defaultUserAgent      = domain.DefaultFeedUserAgent
	defaultRequestTimeout = 30 * time.Second
	// Issue #581: a small fan-out pays for itself across the ~300 distinct
	// feed hosts while staying polite; a cycle's wall clock moves towards the
	// slowest feed instead of the sum of all of them.
	defaultFetchConcurrency = 4
	// MaxFetchConcurrency caps the operator-set bound so a typo cannot turn a
	// cycle into a stampede. Per-host politeness is the rate limiter's job.
	MaxFetchConcurrency   = 32
	defaultHugoBaseURL    = "https://huddlescope.github.io/"
	defaultStorageBackend = "memory"
	defaultStoragePath    = "data/huddlescope.db"
	// Issue #515: the teams registry defaults to a directory, one YAML file per
	// league (mirroring the sources registry, issue #400). The legacy single-file
	// path stays valid as a default and for deployments that keep one file.
	defaultTeamsDir = "conf/teams/"
	legacyTeamsFile = "conf/teams.yaml"
	// Issue #400: the sources registry defaults to a directory, one YAML file
	// per league. The legacy single-file path stays valid as a default and for
	// deployments that keep one file.
	defaultSourcesDir           = "conf/sources/"
	legacySourcesFile           = "conf/sources.yaml"
	defaultEntitiesFile         = "conf/entities.yaml"
	defaultClusteringFile       = "conf/clustering.yaml"
	defaultRelevanceFile        = "conf/nfl_relevance.yaml"
	defaultCompetitionRulesFile = "conf/competition_rules.yaml"
	defaultEvidenceFile         = "conf/evidence.yaml"
	defaultScoringFile          = "conf/scoring.yaml"
	defaultMediaFile            = "conf/media.yaml"
	defaultReadBudgetFile       = "conf/read-budget.yaml"
	defaultBudgetAlertFile      = "data/budget-alerts.json"
	defaultLeaguesFile          = "conf/leagues.yaml"
	defaultEnv                  = "dev"
	defaultLookbackWindow       = 24 * time.Hour
	defaultPublicationSkew      = 5 * time.Minute // domain.PublicationSkew (issue #446)
	defaultHeartbeatFile        = "web/data/heartbeat.json"
	defaultFeedsFile            = "web/data/feeds.json"
	defaultDataDir              = "web/data"
	defaultDataFile             = "homepage.json"
	defaultHugoContentDir       = "web/content"
	// New for HS-024: clustering defaults
	defaultSimilarityThreshold = 0.50
	defaultTemporalWindow      = 48 * time.Hour
	// New for issue #25: default minimum entity-set affinity.
	defaultEntityAffinityMin = domain.DefaultEntityAffinityMin
	// New for issue #262: default per-story failure tolerance (5%).
	defaultMaxStoryFailureRatio = 0.05
	// New for issue #120 (HS-065): retention defaults.
	defaultRetentionEnabled    = true
	defaultRetentionWindowDays = domain.DefaultRetentionDays
	// Issue #427: routine content window default (14 days).
	defaultContentRetentionDays = domain.DefaultContentRetentionDays
	// New for issue #159 (HS-PORT-03): default execution origin.
	defaultRunnerOrigin = "local"
)

// Overrides carries CLI-flag values that must win over environment variables
// and the --config file (issue #158 / AC-1, AC-2). Zero values mean "unset" and
// fall through to the next precedence level. The documented precedence chain is
// flags > environment > --config file > defaults.
type Overrides struct {
	SourcesFile string
	TeamsFile   string
	Timeout     time.Duration
	LogLevel    string
	// Offline marks a command that opens no storage backend and reads no
	// credential (e.g. `snapshot project`, the read-only publication
	// consumer of issue #457 / SNAP-08). Production validation then skips the
	// storage backend and Turso credential requirements; every other check
	// still applies.
	Offline bool
}

// Load loads configuration from environment variables with optional file override.
// It is equivalent to LoadWith(configFile, Overrides{}).
func Load(configFile string) (Config, error) {
	return LoadWith(configFile, Overrides{})
}

// LoadWith loads configuration applying the documented precedence chain
// (issue #158): defaults -> --config file -> environment -> flag overrides.
// The overrides are applied LAST so a CLI flag always wins over the environment
// and the file. This is how the root --config/--sources-file/--teams-file/
// --timeout/--log-level persistent flags reach config loading without changing
// the runner's `loadConfig("")` call shape.
func LoadWith(configFile string, o Overrides) (Config, error) {
	cfg := Config{
		LogLevel:             defaultLogLevel,
		UserAgent:            defaultUserAgent,
		TeamsFile:            defaultTeamsDir,
		EntitiesFile:         defaultEntitiesFile,
		ClusteringFile:       defaultClusteringFile,
		RelevanceFile:        defaultRelevanceFile,
		CompetitionRulesFile: defaultCompetitionRulesFile,
		EvidenceFile:         defaultEvidenceFile,
		ScoringFile:          defaultScoringFile,
		MediaFile:            defaultMediaFile,
		LeaguesFile:          defaultLeaguesFile,
		RequestTimeout:       defaultRequestTimeout,
		FetchConcurrency:     defaultFetchConcurrency,
		HugoBaseURL:          defaultHugoBaseURL,
		StorageBackend:       defaultStorageBackend,
		StoragePath:          defaultStoragePath,
		Env:                  defaultEnv,
		LookbackWindow:       defaultLookbackWindow,
		PublicationSkew:      defaultPublicationSkew,
		HeartbeatFile:        defaultHeartbeatFile,
		FeedsFile:            defaultFeedsFile,
		DataDir:              defaultDataDir,
		DataFile:             defaultDataFile,
		HugoContentDir:       defaultHugoContentDir,
		// New for HS-024
		SimilarityThreshold: defaultSimilarityThreshold,
		TemporalWindow:      defaultTemporalWindow,
		EntityAffinityMin:   defaultEntityAffinityMin,
		// New for issue #262
		MaxStoryFailureRatio: defaultMaxStoryFailureRatio,
		// New for issue #120
		RetentionEnabled:    defaultRetentionEnabled,
		RetentionWindowDays: defaultRetentionWindowDays,
		// Issue #427
		ContentRetentionDays: defaultContentRetentionDays,
		RunnerOrigin:         defaultRunnerOrigin,
	}

	// Override with config file if provided
	if configFile != "" {
		if err := loadEnvFile(configFile, &cfg); err != nil {
			return cfg, fmt.Errorf("failed to load config file %q: %w", configFile, err)
		}
	}

	// Override with environment variables
	cfg.loadFromEnv()

	// Apply CLI flag overrides last (highest precedence; issue #158 / AC-1).
	cfg.applyOverrides(o)

	// Parse the competition registry (issue #306) before the sources that
	// reference it.
	if err := cfg.parseLeagues(); err != nil {
		return cfg, err
	}

	// Parse sources after all env vars are loaded
	if err := cfg.parseSources(); err != nil {
		return cfg, err
	}

	// Resolve each source's leagues against the registry (issue #306).
	if err := cfg.resolveSourceLeagues(); err != nil {
		return cfg, err
	}

	// Parse teams after all env vars are loaded
	if err := cfg.parseTeams(); err != nil {
		return cfg, err
	}

	// Parse entity extraction tuning (issue #264)
	if err := cfg.parseEntities(); err != nil {
		return cfg, err
	}

	// Parse story clustering tuning (issue #268)
	if err := cfg.parseClustering(); err != nil {
		return cfg, err
	}

	// Parse the homepage ranking knobs (issue #28)
	if err := cfg.parseScoring(); err != nil {
		return cfg, err
	}

	// Parse the image preparation tuning (issue #322)
	if err := cfg.parseMedia(); err != nil {
		return cfg, err
	}

	// Parse the NFL relevance ruleset (issue #177)
	if err := cfg.parseRelevance(); err != nil {
		return cfg, err
	}

	// Parse the competition classifier ruleset (issue #309)
	if err := cfg.parseCompetitionRules(); err != nil {
		return cfg, err
	}

	// Parse the article evidence ruleset (issue #340)
	if err := cfg.parseEvidence(); err != nil {
		return cfg, err
	}

	// Parse the read-consumption budget policy (issue #532)
	if err := cfg.parseReadBudget(); err != nil {
		return cfg, err
	}

	// Default the alert-state file when the budget is enabled and no file
	// was configured (issue #533).
	cfg.applyBudgetAlertDefault()

	// Validate all fields
	if err := cfg.Validate(); err != nil {
		return cfg, err
	}

	return cfg, nil
}

func (c *Config) loadFromEnv() {
	if v := os.Getenv("HSC_LOG_LEVEL"); v != "" {
		c.LogLevel = v
	}
	if v := os.Getenv("HSC_USER_AGENT"); v != "" {
		c.UserAgent = v
	}
	if v := os.Getenv("HSC_FEED_ACCEPT"); v != "" {
		c.FeedAccept = v
	}
	if v := os.Getenv("HSC_REQUEST_TIMEOUT"); v != "" {
		if d, err := time.ParseDuration(v); err == nil {
			c.RequestTimeout = d
		}
	}
	if v := os.Getenv("HSC_FETCH_CONCURRENCY"); v != "" {
		// Mirrors HSC_REQUEST_TIMEOUT: an unparseable value in the real
		// environment leaves the default in place; the env-file path reports it.
		if n, err := strconv.Atoi(v); err == nil {
			c.FetchConcurrency = n
		}
	}
	if v := os.Getenv("HSC_HUGO_BASE_URL"); v != "" {
		c.HugoBaseURL = v
	}
	if v := os.Getenv("HSC_STORAGE_BACKEND"); v != "" {
		c.StorageBackend = v
	}
	if v := os.Getenv("HSC_STORAGE_PATH"); v != "" {
		c.StoragePath = v
	}
	if v := os.Getenv("TURSO_DATABASE_URL"); v != "" {
		c.TursoDatabaseURL = v
	}
	if v := os.Getenv("TURSO_AUTH_TOKEN"); v != "" {
		c.TursoAuthToken = v
	}
	if v := os.Getenv("HSC_SOURCES"); v != "" {
		// Clear sources first to allow env to override file;
		// parsing and validation happens in parseSources().
		c.Sources = nil
	}
	if v := os.Getenv("HSC_ENV"); v != "" {
		c.Env = v
	}
	if v := os.Getenv("HSC_HEARTBEAT_FILE"); v != "" {
		c.HeartbeatFile = v
	}
	if v := os.Getenv("HSC_FEEDS_FILE"); v != "" {
		c.FeedsFile = v
	}
	if v := os.Getenv("HSC_DATA_DIR"); v != "" {
		c.DataDir = v
	}
	if v := os.Getenv("HSC_HUGO_CONTENT_DIR"); v != "" {
		c.HugoContentDir = v
	}
	if v := os.Getenv("HSC_DATA_FILE"); v != "" {
		c.DataFile = v
	}
	if v := os.Getenv("HSC_SOURCES_FILE"); v != "" {
		c.SourcesFile = v
	}
	if v := os.Getenv("HSC_TEAMS_FILE"); v != "" {
		c.TeamsFile = v
	}
	if v := os.Getenv("HSC_ENTITIES_FILE"); v != "" {
		c.EntitiesFile = v
	}
	if v := os.Getenv("HSC_CLUSTERING_FILE"); v != "" {
		c.ClusteringFile = v
	}
	if v := os.Getenv("HSC_MEDIA_FILE"); v != "" {
		c.MediaFile = v
	}
	if v := os.Getenv("HSC_READ_BUDGET_FILE"); v != "" {
		c.ReadBudgetFile = v
	}
	if v := os.Getenv("HSC_USAGE_OPERATOR_FILE"); v != "" {
		c.UsageOperatorFile = v
	}
	if v := os.Getenv("HSC_BUDGET_ALERT_FILE"); v != "" {
		c.BudgetAlertFile = v
	}
	if v := os.Getenv("HSC_LEAGUES_FILE"); v != "" {
		c.LeaguesFile = v
	}
	if v := os.Getenv("HSC_RELEVANCE_FILE"); v != "" {
		c.RelevanceFile = v
	}
	if v := os.Getenv("HSC_COMPETITION_RULES_FILE"); v != "" {
		c.CompetitionRulesFile = v
	}
	if v := os.Getenv("HSC_EVIDENCE_FILE"); v != "" {
		c.EvidenceFile = v
	}
	if v := os.Getenv("HSC_SCORING_FILE"); v != "" {
		c.ScoringFile = v
	}
	if v := os.Getenv("HSC_LOOKBACK"); v != "" {
		if d, err := time.ParseDuration(v); err == nil {
			c.LookbackWindow = d
		}
	}
	if v := os.Getenv("HSC_PUBLICATION_SKEW"); v != "" {
		if d, err := time.ParseDuration(v); err == nil {
			c.PublicationSkew = d
		}
	}
	// Bounded working-set guardrails (issue #451): zero keeps the default,
	// a malformed value keeps the previous value, a negative value fails
	// the loads with a clear error at the first working-set load.
	if v := os.Getenv("HSC_WORKING_SET_MAX_STORIES"); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			c.WorkingSetLimits.MaxStories = n
		}
	}
	if v := os.Getenv("HSC_WORKING_SET_MAX_ARTICLES"); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			c.WorkingSetLimits.MaxArticles = n
		}
	}
	if v := os.Getenv("HSC_WORKING_SET_MAX_RULES"); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			c.WorkingSetLimits.MaxRules = n
		}
	}
	if v := os.Getenv("HSC_WORKING_SET_MAX_TOMBSTONES"); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			c.WorkingSetLimits.MaxTombstones = n
		}
	}
	if v := os.Getenv("HSC_WORKING_SET_MAX_BYTES"); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			c.WorkingSetLimits.MaxBytes = n
		}
	}
	// New for HS-024
	if v := os.Getenv("HSC_SIMILARITY_THRESHOLD"); v != "" {
		if f, err := strconv.ParseFloat(v, 64); err == nil {
			c.SimilarityThreshold = f
			c.similarityThresholdSet = true
		}
	}
	// New for issue #262
	if v := os.Getenv("HSC_STORY_MAX_FAILURE_RATIO"); v != "" {
		if f, err := strconv.ParseFloat(v, 64); err == nil {
			c.MaxStoryFailureRatio = f
		}
	}
	if v := os.Getenv("HSC_CLUSTER_WINDOW"); v != "" {
		if d, err := time.ParseDuration(v); err == nil {
			c.TemporalWindow = d
		}
	}
	// New for issue #25
	if v := os.Getenv("HSC_CLUSTER_ENTITY_AFFINITY"); v != "" {
		if f, err := strconv.ParseFloat(v, 64); err == nil {
			c.EntityAffinityMin = f
		}
	}
	// New for issue #120 (HS-065)
	if v := os.Getenv("HSC_RETENTION_ENABLED"); v != "" {
		switch strings.ToLower(v) {
		case "true", "1", "yes", "on":
			c.RetentionEnabled = true
		case "false", "0", "no", "off":
			c.RetentionEnabled = false
		}
	}
	if v := os.Getenv("HSC_RETENTION_DAYS"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			c.RetentionWindowDays = n
		}
	}
	// Issue #427: the routine content window.
	if v := os.Getenv("HSC_CONTENT_RETENTION_DAYS"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			c.ContentRetentionDays = n
		}
	}
	// New for issue #159 (HS-PORT-03): execution origin for ingest run rows.
	if v := os.Getenv("HSC_RUNNER_ORIGIN"); v != "" {
		c.RunnerOrigin = sanitizeRunnerOrigin(v)
	}
	// New for issue #158 (HS-PORT-02): site-data publish control + JSON run log.
	if v := os.Getenv("HSC_PUBLISH_SITE_DATA"); v != "" {
		c.PublishSiteData = strings.ToLower(v)
	}
	if v := os.Getenv("HSC_JSON_LOG"); v != "" {
		c.JSONLog = strings.ToLower(v)
	}
	// New for issue #165 (HS-PORT-09): test-only injected clock. Non-secret;
	// validated (RFC3339) by EffectiveNow. An empty value means "unset".
	if v := os.Getenv("HSC_FAKE_NOW"); v != "" {
		c.FakeNow = v
	}
}

// applyOverrides applies CLI flag overrides (issue #158 / AC-1, AC-2). These are
// the highest-precedence values and are applied after file+env so a flag always
// wins. Zero-valued fields are ignored (they mean "not set on the command line").
func (c *Config) applyOverrides(o Overrides) {
	c.offline = o.Offline
	if o.SourcesFile != "" {
		c.SourcesFile = o.SourcesFile
	}
	if o.TeamsFile != "" {
		c.TeamsFile = o.TeamsFile
	}
	if o.Timeout > 0 {
		c.RequestTimeout = o.Timeout
	}
	if o.LogLevel != "" {
		c.LogLevel = o.LogLevel
	}
}

// parseSources parses sources from the parsed Sources field (set by loadFromEnv).
// Sources are loaded in this priority order:
//  1. HSC_SOURCES environment variable (highest priority)
//  2. Sources registry (from SourcesFile or default conf/sources/; issue #400)
//
// If neither provides sources, c.Sources stays empty; `ingest run` fails fast
// in that case. Export only uses sources to resolve publication names (#281)
// and to exclude them from people extraction (#264); it never fetches feeds.
//
// A missing or empty sources file or directory is not an error. A file that
// exists but fails validation (duplicate id, bad URL, etc.) returns that error
// here so the user sees the real cause instead of a misleading "no sources
// configured" message.
func (c *Config) parseSources() error {
	if len(c.Sources) > 0 {
		return nil // already parsed
	}

	// Try HSC_SOURCES_FILE if no env sources
	if c.SourcesFile == "" {
		c.SourcesFile = defaultSourcesDir
	}

	// env HSC_SOURCES takes priority over file sources
	if v := os.Getenv("HSC_SOURCES"); v != "" {
		if err := c.parseSourcesRaw(v); err != nil {
			return fmt.Errorf("invalid HSC_SOURCES: %w", err)
		}
		return nil
	}

	// Load from the configured YAML file or directory. A missing or empty
	// registry yields no sources (ingest fails fast); a malformed file
	// surfaces its error.
	sources, err := c.loadSourcesFromYAML()
	if err != nil {
		return err
	}
	c.Sources = sources

	return nil
}

// parseEntities loads the people-extraction tuning from EntitiesFile
// (default conf/entities.yaml, issue #264). A missing file leaves the zero
// configuration (extraction still works, with less filtering); a malformed
// file is an error.
func (c *Config) parseEntities() error {
	if c.EntitiesFile == "" {
		c.EntitiesFile = defaultEntitiesFile
	}
	data, err := os.ReadFile(c.EntitiesFile) // #nosec G304: operator-provided config path
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("failed to read entities file %q: %w", c.EntitiesFile, err)
	}
	var raw struct {
		People struct {
			MinSources   int               `yaml:"min_sources"`
			RolePrefixes []string          `yaml:"role_prefixes"`
			Stopwords    []string          `yaml:"stopwords"`
			BlockedNames []string          `yaml:"blocked_names"`
			Aliases      map[string]string `yaml:"aliases"`
		} `yaml:"people"`
		Registry []struct {
			Slug    string   `yaml:"slug"`
			Name    string   `yaml:"name"`
			Kind    string   `yaml:"kind"`
			Aliases []string `yaml:"aliases"`
			Teams   []struct {
				Team string `yaml:"team"`
				From int    `yaml:"from"`
				To   int    `yaml:"to"`
			} `yaml:"teams"`
		} `yaml:"registry"`
		Tags struct {
			MinStories  int               `yaml:"min_stories"`
			MinSources  int               `yaml:"min_sources"`
			MinSingle   int               `yaml:"min_stories_single"`
			CloudSize   int               `yaml:"cloud_size"`
			CloudWindow string            `yaml:"cloud_window"`
			CloudMax    map[string]int    `yaml:"cloud_max"`
			MinTrend    float64           `yaml:"min_trend"`
			Stopwords   []string          `yaml:"stopwords"`
			Single      []string          `yaml:"single_stopwords"`
			Banned      []string          `yaml:"banned"`
			Synonyms    map[string]string `yaml:"synonyms"`
		} `yaml:"tags"`
		Headlines struct {
			Acronyms   []string `yaml:"acronyms"`
			SmallWords []string `yaml:"small_words"`
		} `yaml:"headlines"`
	}
	if err := yaml.Unmarshal(data, &raw); err != nil {
		return fmt.Errorf("failed to parse entities file %q: %w", c.EntitiesFile, err)
	}
	if raw.People.MinSources < 0 {
		return fmt.Errorf("entities file %q: people.min_sources must be >= 0", c.EntitiesFile)
	}
	for _, e := range raw.Registry {
		kind := domain.EntityKind(e.Kind)
		if kind != domain.EntityPlayer && kind != domain.EntityCoach {
			return fmt.Errorf("entities file %q: entity %q has kind %q; want %q or %q", c.EntitiesFile, e.Name, e.Kind, domain.EntityPlayer, domain.EntityCoach)
		}
		for _, span := range e.Teams {
			if span.From != 0 && span.To != 0 && span.From > span.To {
				return fmt.Errorf("entities file %q: entity %q has a team span %s from %d to %d", c.EntitiesFile, e.Name, span.Team, span.From, span.To)
			}
		}
		entry := domain.RegistryEntity{Slug: e.Slug, Name: e.Name, Kind: kind, Aliases: e.Aliases}
		for _, span := range e.Teams {
			entry.Teams = append(entry.Teams, domain.EntityTeamSpan{Team: span.Team, From: span.From, To: span.To})
		}
		c.EntityEntries = append(c.EntityEntries, entry)
	}
	var window time.Duration
	if raw.Tags.CloudWindow != "" {
		d, err := time.ParseDuration(raw.Tags.CloudWindow)
		if err != nil || d <= 0 {
			return fmt.Errorf("entities file %q: tags.cloud_window %q must be a positive duration", c.EntitiesFile, raw.Tags.CloudWindow)
		}
		window = d
	}
	if raw.Tags.MinStories < 0 || raw.Tags.MinSources < 0 || raw.Tags.MinSingle < 0 || raw.Tags.CloudSize < 0 || raw.Tags.MinTrend < 0 {
		return fmt.Errorf("entities file %q: tags thresholds must be >= 0", c.EntitiesFile)
	}
	c.Topics = domain.TopicConfig{
		MinStories:       raw.Tags.MinStories,
		MinSources:       raw.Tags.MinSources,
		MinStoriesSingle: raw.Tags.MinSingle,
		CloudSize:        raw.Tags.CloudSize,
		CloudWindow:      window,
		CloudMax:         raw.Tags.CloudMax,
		MinTrend:         raw.Tags.MinTrend,
		Stopwords:        raw.Tags.Stopwords,
		SingleStopwords:  raw.Tags.Single,
		Banned:           raw.Tags.Banned,
		Synonyms:         raw.Tags.Synonyms,
	}
	c.People = domain.PeopleConfig{
		MinSources:   raw.People.MinSources,
		RolePrefixes: raw.People.RolePrefixes,
		Stopwords:    raw.People.Stopwords,
		BlockedNames: raw.People.BlockedNames,
		Aliases:      raw.People.Aliases,
	}
	c.Headlines = domain.HeadlineConfig{
		Acronyms:   raw.Headlines.Acronyms,
		SmallWords: raw.Headlines.SmallWords,
	}
	return nil
}

// PersonExtractor builds the people extractor from the entities tuning, the
// team registry (conf/teams/) and the configured source names (issue #264).
// When the controlled entity registry (issue #32) is configured, it is
// attached: registry matches resolve to their canonical identity and shared
// aliases disambiguate by team context and time.
func (c Config) PersonExtractor(teams *domain.TeamRegistry) *domain.PersonExtractor {
	var names []string
	for _, s := range c.Sources {
		names = append(names, s.Name)
		if s.Publication != "" {
			names = append(names, s.Publication)
		}
	}
	e := domain.NewPersonExtractor(c.People, teams, names)
	if r, err := domain.NewEntityRegistryWithTeams(c.EntityEntries, teams); err == nil && len(c.EntityEntries) > 0 {
		e.SetEntityRegistry(r)
	}
	return e
}

// EntityRegistry builds the controlled entity registry (issue #32) from the
// entities configuration and the team registry. It returns nil when no
// registry is configured.
func (c Config) EntityRegistry(teams *domain.TeamRegistry) (*domain.EntityRegistry, error) {
	if len(c.EntityEntries) == 0 {
		return nil, nil
	}
	return domain.NewEntityRegistryWithTeams(c.EntityEntries, teams)
}

// HeadlineCaser builds the export-time headline cleaner from the headlines
// tuning of conf/entities.yaml (issue #148).
func (c Config) HeadlineCaser() *domain.HeadlineCaser {
	return domain.NewHeadlineCaser(c.Headlines)
}

// TopicExtractor builds the topic-tag extractor from the entities tuning and
// the team registry (issue #265).
func (c Config) TopicExtractor(teams *domain.TeamRegistry) *domain.TopicExtractor {
	return domain.NewTopicExtractor(c.Topics, teams)
}

// parseTeams parses teams from the Teams field (set by loadFromEnv).
// Teams are loaded in this priority order:
//  1. HSC_TEAMS_FILE environment variable (highest priority)
//  2. Teams registry (from TeamsFile or default conf/teams/)
//
// Missing or empty files yield no teams; callers must check and handle that case.
// Malformed files return an error that Load propagates.
func (c *Config) parseTeams() error {
	if len(c.Teams) > 0 {
		return nil // already parsed
	}

	// Try HSC_TEAMS_FILE if no env teams
	if c.TeamsFile == "" {
		c.TeamsFile = defaultTeamsDir
	}

	// Try loading from YAML file
	teams, rules, err := c.loadTeamsFromYAML()
	if err != nil {
		// malformed file → propagate error
		return err
	}
	if len(teams) > 0 {
		c.Teams = teams
		c.TeamAttribution = rules
		// Validate the attribution tables now, so ingest never starts with
		// a registry it cannot build.
		if _, err := domain.NewTeamRegistryWithRules(rules, c.ToDomainTeams()...); err != nil {
			return fmt.Errorf("teams registry %q: %w", c.TeamsFile, err)
		}
		if err := domain.ValidateTeamCompetitions(c.Competitions, c.ToDomainTeams()); err != nil {
			return fmt.Errorf("teams registry %q: %w", c.TeamsFile, err)
		}
		return nil
	}
	// missing or empty file → no error, callers must handle empty teams
	return nil
}

// parseSourcesRaw parses HSC_SOURCES environment value into Sources.
// It returns a slice of sources parsed successfully; if the raw string is
// invalid, the returned slice is nil and an error describes the cause.
// This method is safe to call multiple times — it always starts fresh.
// Format: "id,name,url[,interval][,priority][,enabled][,publication][,language][,timeout][,license][,accept-use];..."
// e.g., "nfl-news,NFL News,http://example.com,300,1,true,ESPN,en,60,allowed"
// Optional fields after URL are parsed positionally; omitted fields use defaults.
// Defaults: interval=900, priority=0, enabled=true, publication="", language="en", timeout=0, license="", accept-use="unknown"
func (c *Config) parseSourcesRaw(raw string) error {
	if raw == "" {
		return nil
	}
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}

	entries := strings.Split(raw, ";")
	seenIDs := make(map[string]bool)

	for i, entry := range entries {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			continue
		}

		parts := strings.Split(entry, ",")
		if len(parts) < 3 {
			return fmt.Errorf("source entry %d invalid (expected at least id,name,url): %q", i+1, entry)
		}

		id := strings.TrimSpace(parts[0])
		name := strings.TrimSpace(parts[1])
		urlStr := strings.TrimSpace(parts[2])
		fetchSeconds := 15 * 60 // default 15 minutes
		priority := 0
		enabled := true
		publication := ""
		language := "en"
		timeout := 0
		license := ""
		acceptableUse := "unknown"

		// Parse optional fields
		if len(parts) >= 4 {
			// Optional fetch interval in seconds
			if d, err := time.ParseDuration(strings.TrimSpace(parts[3])); err == nil {
				fetchSeconds = int(d.Seconds())
			} else if v, err := fmt.Sscanf(strings.TrimSpace(parts[3]), "%d", &fetchSeconds); err == nil && v == 1 && fetchSeconds >= 0 {
				// Already in seconds
			} else {
				return fmt.Errorf("source entry %d invalid fetch interval: %q", i+1, parts[3])
			}
		}

		if len(parts) >= 5 {
			if v, err := fmt.Sscanf(strings.TrimSpace(parts[4]), "%d", &priority); err == nil && v == 1 && priority >= 0 {
				// priority parsed
			} else {
				return fmt.Errorf("source entry %d invalid priority: %q", i+1, parts[4])
			}
		}

		if len(parts) >= 6 {
			if strings.ToLower(strings.TrimSpace(parts[5])) == "false" {
				enabled = false
			} else if strings.ToLower(strings.TrimSpace(parts[5])) != "true" {
				return fmt.Errorf("source entry %d invalid enabled value: %q (expected true/false)", i+1, parts[5])
			}
		}

		if len(parts) >= 7 {
			publication = strings.TrimSpace(parts[6])
		}

		if len(parts) >= 8 {
			language = strings.TrimSpace(parts[7])
		}

		if len(parts) >= 9 {
			if v, err := fmt.Sscanf(strings.TrimSpace(parts[8]), "%d", &timeout); err == nil && v == 1 && timeout >= 0 {
				// timeout parsed (seconds)
			} else {
				return fmt.Errorf("source entry %d invalid timeout: %q", i+1, parts[8])
			}
		}

		if len(parts) >= 10 {
			license = strings.TrimSpace(parts[9])
		}

		if len(parts) >= 11 {
			acceptableUse = strings.TrimSpace(parts[10])
			if acceptableUse != "allowed" && acceptableUse != "restricted" && acceptableUse != "unknown" {
				return fmt.Errorf("source entry %d invalid accept-use value: %q (expected allowed/restricted/unknown)", i+1, parts[10])
			}
		}

		// Validate ID uniqueness and format
		if id == "" {
			return fmt.Errorf("source entry %d has empty ID", i+1)
		}
		if seenIDs[id] {
			return fmt.Errorf("duplicate source ID %q", id)
		}
		seenIDs[id] = true

		// Validate URL
		u, err := url.Parse(urlStr)
		if err != nil {
			return fmt.Errorf("source entry %d invalid URL %q: %v", i+1, urlStr, err)
		}
		if u.Scheme != "http" && u.Scheme != "https" {
			return fmt.Errorf("source entry %d URL %q must use http or https, got %s", i+1, urlStr, u.Scheme)
		}

		c.Sources = append(c.Sources, Source{
			ID:            id,
			Name:          name,
			URL:           urlStr,
			FetchSeconds:  fetchSeconds,
			Publication:   publication,
			Priority:      priority,
			Enabled:       enabled,
			Language:      language,
			Timeout:       timeout,
			License:       license,
			AcceptableUse: acceptableUse,
		})
	}

	return nil
}

// loadSourcesFromYAML loads sources from a YAML file.
// Returns empty slice if file doesn't exist or is empty.
// sourcesFiles resolves c.SourcesFile to the YAML files holding the sources
// registry (issue #400). A directory yields every *.yaml/*.yml file inside
// it, sorted by name; a single file yields itself. When the built-in default
// directory is missing, the legacy single-file layout (conf/sources.yaml)
// is used instead. A path that does not exist (other than the default
// directory) yields no files.
func (c *Config) sourcesFiles() ([]string, error) {
	info, err := os.Stat(c.SourcesFile) // #nosec G304: operator-provided config path
	if err == nil && info.IsDir() {
		entries, err := os.ReadDir(c.SourcesFile) // #nosec G304: operator-provided config path
		if err != nil {
			return nil, fmt.Errorf("failed to read sources dir %q: %w", c.SourcesFile, err)
		}
		var files []string
		for _, e := range entries {
			if e.IsDir() {
				continue
			}
			name := e.Name()
			if strings.HasSuffix(name, ".yaml") || strings.HasSuffix(name, ".yml") {
				files = append(files, filepath.Join(c.SourcesFile, name))
			}
		}
		sort.Strings(files)
		return files, nil
	}
	if err != nil && !os.IsNotExist(err) {
		return nil, fmt.Errorf("failed to stat sources file %q: %w", c.SourcesFile, err)
	}
	// Legacy single-file layout: the default directory was removed in favor
	// of conf/sources/ (issue #400); deployments that still keep one file at
	// conf/sources.yaml keep working.
	if err != nil && (c.SourcesFile == defaultSourcesDir || c.SourcesFile == strings.TrimSuffix(defaultSourcesDir, "/")) {
		legacy := strings.TrimSuffix(c.SourcesFile, "/") + ".yaml"
		if info, err := os.Stat(legacy); err == nil && !info.IsDir() {
			return []string{legacy}, nil
		}
		return nil, nil
	}
	if err != nil {
		return nil, nil // path not found - return empty slice to allow fallback
	}
	return []string{c.SourcesFile}, nil
}

// loadSourcesFromYAML loads the sources registry from c.SourcesFile (issue
// #400). The path is a directory (the default conf/sources/, one file per
// league): every *.yaml file is parsed and the `sources:` lists merged,
// with at most one file defining the global `health:` block. It is also a
// single YAML file (the legacy layout); that behavior is unchanged.
func (c *Config) loadSourcesFromYAML() ([]Source, error) {
	files, err := c.sourcesFiles()
	if err != nil {
		return nil, err
	}
	if len(files) == 0 {
		return nil, nil // missing or empty registry
	}

	type YAMLSource struct {
		ID            string         `yaml:"id"`
		Name          string         `yaml:"name"`
		URL           string         `yaml:"url"`
		Category      string         `yaml:"category,omitempty"`
		Enabled       bool           `yaml:"enabled,omitempty"`
		Verification  string         `yaml:"verification,omitempty"`
		Admission     string         `yaml:"admission,omitempty"`
		AdmissionWhy  string         `yaml:"admission_reason,omitempty"`
		Publication   string         `yaml:"publication,omitempty"`
		Priority      int            `yaml:"priority,omitempty"`
		Team          string         `yaml:"team,omitempty"`
		Language      string         `yaml:"language,omitempty"`
		Timeout       int            `yaml:"timeout,omitempty"`
		License       string         `yaml:"license,omitempty"`
		AcceptableUse string         `yaml:"acceptable_use,omitempty"`
		Backoff       *yamlBackoff   `yaml:"backoff,omitempty"`
		PollInterval  string         `yaml:"poll_interval,omitempty"`
		MaxEntries    int            `yaml:"max_entries,omitempty"`
		HTTP          *yamlHTTP      `yaml:"http,omitempty"`
		Images        *yamlImages    `yaml:"images,omitempty"`
		Logo          *yamlLogo      `yaml:"logo,omitempty"`
		Leagues       []string       `yaml:"leagues,omitempty"`
		Scope         string         `yaml:"scope,omitempty"`
		LeaguePrio    map[string]int `yaml:"league_priority,omitempty"`
	}

	type YAMLConfig struct {
		Health  *yamlHealth  `yaml:"health"`
		Sources []YAMLSource `yaml:"sources"`
	}

	// Parse every file first, then validate the merged list so duplicate
	// ids and duplicate endpoints are detected across files, not just within
	// one of them.
	var health *yamlHealth
	var ysources []YAMLSource
	var ysourceFile []string // file holding ysources[i], for error messages
	for _, path := range files {
		data, err := os.ReadFile(path) // #nosec G304: operator-provided config path
		if err != nil {
			return nil, fmt.Errorf("failed to read sources file %q: %w", path, err)
		}
		var cfg YAMLConfig
		if err := yaml.Unmarshal(data, &cfg); err != nil {
			return nil, fmt.Errorf("failed to parse sources file %q: %w", path, err)
		}
		if cfg.Health != nil {
			if health != nil {
				return nil, fmt.Errorf("sources registry %q: health block defined in multiple files", c.SourcesFile)
			}
			health = cfg.Health
		}
		for _, ys := range cfg.Sources {
			ysources = append(ysources, ys)
			ysourceFile = append(ysourceFile, path)
		}
	}

	if health != nil {
		policy, err := health.apply(domain.DefaultSourceHealthPolicy())
		if err != nil {
			return nil, fmt.Errorf("sources registry %q: %w", c.SourcesFile, err)
		}
		c.HealthPolicy = &policy
	}

	if len(ysources) == 0 {
		return nil, nil
	}

	// Validate and convert to Source
	sources := make([]Source, 0, len(ysources))
	seenIDs := make(map[string]bool)

	for i, ys := range ysources {
		where := ysourceFile[i]
		if ys.ID == "" {
			return nil, fmt.Errorf("source %d in %s: missing required field 'id'", i+1, where)
		}
		if ys.URL == "" {
			return nil, fmt.Errorf("source %d in %s (%s): missing required field 'url'", i+1, where, ys.ID)
		}

		if seenIDs[ys.ID] {
			return nil, fmt.Errorf("duplicate source ID %q", ys.ID)
		}
		seenIDs[ys.ID] = true

		// Validate URL scheme
		u, err := url.Parse(ys.URL)
		if err != nil {
			return nil, fmt.Errorf("source %d in %s (%s): invalid URL %q: %v", i+1, where, ys.ID, ys.URL, err)
		}
		if u.Scheme != "http" && u.Scheme != "https" {
			return nil, fmt.Errorf("source %d in %s (%s): URL must use http or https, got %s", i+1, where, ys.ID, u.Scheme)
		}

		// Validate AcceptableUse if provided
		if ys.AcceptableUse != "" && ys.AcceptableUse != "allowed" && ys.AcceptableUse != "restricted" && ys.AcceptableUse != "unknown" {
			return nil, fmt.Errorf("source %d in %s (%s): acceptable_use must be allowed/restricted/unknown, got %s", i+1, where, ys.ID, ys.AcceptableUse)
		}

		admission, err := validateAdmission(ys.Admission, ys.AdmissionWhy, ys.Category, ys.Verification, ys.Team)
		if err != nil {
			return nil, fmt.Errorf("source %d in %s (%s): %w", i+1, where, ys.ID, err)
		}

		scope, err := validateScope(ys.Scope, admission, ys.Category, ys.Verification)
		if err != nil {
			return nil, fmt.Errorf("source %d in %s (%s): %w", i+1, where, ys.ID, err)
		}

		backoff, err := ys.Backoff.toConfig(ys.ID)
		if err != nil {
			return nil, fmt.Errorf("source %d in %s (%s): %w", i+1, where, ys.ID, err)
		}

		pollInterval, err := parseYAMLDuration("source "+ys.ID+" poll_interval", ys.PollInterval)
		if err != nil {
			return nil, fmt.Errorf("source %d in %s (%s): %w", i+1, where, ys.ID, err)
		}
		var poll time.Duration
		if pollInterval != nil {
			poll = *pollInterval
		}

		var httpProfile domain.HTTPProfile
		if ys.HTTP != nil {
			httpProfile = domain.HTTPProfile{UserAgent: ys.HTTP.UserAgent, Accept: ys.HTTP.Accept}
			if err := httpProfile.Validate(); err != nil {
				return nil, fmt.Errorf("source %d in %s (%s) http: %w", i+1, where, ys.ID, err)
			}
		}

		var images domain.ImagePolicy
		if ys.Images != nil {
			images = ys.Images.policy
		}
		if err := validateImagePolicy(images, ys.AcceptableUse); err != nil {
			return nil, fmt.Errorf("source %d in %s (%s): %w", i+1, where, ys.ID, err)
		}

		var logo domain.LogoPolicy
		if ys.Logo != nil {
			logo = ys.Logo.policy
		}
		if err := validateLogoPolicy(logo, ys.AcceptableUse); err != nil {
			return nil, fmt.Errorf("source %d in %s (%s): %w", i+1, where, ys.ID, err)
		}

		sources = append(sources, Source{
			ID:              ys.ID,
			Name:            ys.Name,
			Category:        ys.Category,
			Backoff:         backoff,
			URL:             ys.URL,
			FetchSeconds:    15 * 60, // default 15 minutes
			Publication:     ys.Publication,
			Priority:        ys.Priority,
			Enabled:         ys.Enabled,
			Language:        ys.Language,
			Timeout:         ys.Timeout,
			License:         ys.License,
			AcceptableUse:   ys.AcceptableUse,
			Verification:    ys.Verification,
			Admission:       admission,
			AdmissionReason: strings.TrimSpace(ys.AdmissionWhy),
			PollInterval:    poll,
			MaxEntries:      ys.MaxEntries,
			HTTP:            httpProfile,
			Images:          images,
			Logo:            logo,
			Leagues:         ys.Leagues,
			Scope:           scope,
			Team:            strings.TrimSpace(ys.Team),

			declaredLeagues:  append([]string(nil), ys.Leagues...),
			declaredPriority: ys.LeaguePrio,
		})
	}

	// Issue #310: an endpoint is registered once, whatever leagues it covers.
	if dups := domain.DuplicateEndpoints(toEndpointSources(sources)); len(dups) > 0 {
		return nil, fmt.Errorf("sources registry %q: %s", c.SourcesFile, strings.Join(dups, "; "))
	}

	// Reject per-source backoff overrides that make the policy invalid.
	check := Config{Sources: sources, HealthPolicy: c.HealthPolicy}
	for _, src := range sources {
		if src.Backoff == nil {
			continue
		}
		if err := check.HealthPolicyFor(src.ID).Validate(); err != nil {
			return nil, fmt.Errorf("source %s backoff: %w", src.ID, err)
		}
	}

	return sources, nil
}

// validateScope resolves a source's `scope:` (issue #310). Omitted, it
// follows the admission policy: dedicated for a dedicated policy, else
// mixed. A dedicated admission cannot be declared mixed, and a mixed-sport
// source (category all-sports or verification requires_nfl_filter) cannot
// be declared dedicated.
func validateScope(raw string, admission domain.AdmissionPolicy, category, verification string) (domain.SourceScope, error) {
	scope, err := domain.ParseSourceScope(raw)
	if err != nil {
		return "", err
	}
	if scope == "" {
		if admission.Dedicated() {
			return domain.ScopeDedicated, nil
		}
		return domain.ScopeMixed, nil
	}
	if scope == domain.ScopeMixed && admission.Dedicated() {
		return "", fmt.Errorf("scope mixed contradicts admission %s: a dedicated admission trusts the feed to cover one competition", admission)
	}
	if scope == domain.ScopeDedicated && (category == domain.CategoryAllSports || verification == domain.VerificationRequiresNFLFilter) {
		return "", fmt.Errorf("scope dedicated is not allowed for a mixed-sport source (category %q, verification %q)", category, verification)
	}
	return scope, nil
}

// toEndpointSources projects config sources to the fields the endpoint
// checks need.
func toEndpointSources(sources []Source) []domain.FeedSource {
	out := make([]domain.FeedSource, 0, len(sources))
	for _, s := range sources {
		out = append(out, domain.FeedSource{ID: s.ID, URL: s.URL})
	}
	return out
}

// validateImagePolicy checks a source's image policy (issue #320). A
// source whose acceptable use is restricted cannot allow images.
func validateImagePolicy(p domain.ImagePolicy, acceptableUse string) error {
	if err := p.Validate(); err != nil {
		return err
	}
	if p.Allowed() && acceptableUse == "restricted" {
		return fmt.Errorf("images.status allowed contradicts acceptable_use restricted")
	}
	return nil
}

// validateLogoPolicy checks a source's publisher-logo policy (issue #407).
// A source whose acceptable use is restricted cannot allow its logo.
func validateLogoPolicy(p domain.LogoPolicy, acceptableUse string) error {
	if err := p.Validate(); err != nil {
		return err
	}
	if p.Allowed() && acceptableUse == "restricted" {
		return fmt.Errorf("logo.status allowed contradicts acceptable_use restricted")
	}
	return nil
}

// validateAdmission checks a source's `admission:` declaration (issue #334).
// The policy is required and must be valid; a dedicated policy needs a
// recorded reason, a team feed needs its team, and a mixed-sport source
// (category all-sports or verification requires_nfl_filter) can only be
// strict. Content scope is never derived from category or verification.
func validateAdmission(raw, reason, category, verification, team string) (domain.AdmissionPolicy, error) {
	policy, err := domain.ParseAdmissionPolicy(raw)
	if err != nil {
		return "", err
	}
	if !policy.Dedicated() {
		return policy, nil
	}
	if strings.TrimSpace(reason) == "" {
		return "", fmt.Errorf("admission %s requires admission_reason explaining why the feed is trusted to be NFL-scoped", policy)
	}
	if category == domain.CategoryAllSports || verification == domain.VerificationRequiresNFLFilter {
		return "", fmt.Errorf("admission %s is not allowed for a mixed-sport source (category %q, verification %q): use strict", policy, category, verification)
	}
	if policy == domain.AdmissionTeamDedicated && strings.TrimSpace(team) == "" {
		return "", fmt.Errorf("admission team_dedicated requires the team field")
	}
	return policy, nil
}

// defaultTeamLeague is the league of a team entry that names none: the
// teams file's `league:`, else the registry's single default league, else
// "" (single-league legacy mode, issue #308).
func (c *Config) defaultTeamLeague(fileLeague string) string {
	if fileLeague != "" {
		return fileLeague
	}
	if c.Competitions == nil {
		return ""
	}
	if leagues, err := c.Competitions.Expand(c.Competitions.Defaults()); err == nil && len(leagues) == 1 {
		return leagues[0]
	}
	return ""
}

// teamsFiles resolves c.TeamsFile to the YAML files that hold the teams
// registry (issue #515). A directory yields every *.yaml/*.yml file inside it,
// sorted by name for a deterministic merge; a single file yields itself. When
// the built-in default directory is missing, the legacy single-file layout
// (conf/teams.yaml) is used instead. A path that does not exist yields no
// files so callers can fall back.
func (c *Config) teamsFiles() ([]string, error) {
	info, err := os.Stat(c.TeamsFile) // #nosec G304: operator-provided config path
	if err == nil && info.IsDir() {
		entries, err := os.ReadDir(c.TeamsFile) // #nosec G304: operator-provided config path
		if err != nil {
			return nil, fmt.Errorf("failed to read teams dir %q: %w", c.TeamsFile, err)
		}
		var files []string
		for _, e := range entries {
			if e.IsDir() {
				continue
			}
			name := e.Name()
			if strings.HasSuffix(name, ".yaml") || strings.HasSuffix(name, ".yml") {
				files = append(files, filepath.Join(c.TeamsFile, name))
			}
		}
		sort.Strings(files)
		return files, nil
	}
	if err != nil && !os.IsNotExist(err) {
		return nil, fmt.Errorf("failed to stat teams file %q: %w", c.TeamsFile, err)
	}
	// Legacy single-file layout: the default directory replaced the tracked
	// conf/teams.yaml (issue #515); deployments that still keep one file there
	// keep working.
	if err != nil && (c.TeamsFile == defaultTeamsDir || c.TeamsFile == strings.TrimSuffix(defaultTeamsDir, "/")) {
		legacy := strings.TrimSuffix(c.TeamsFile, "/") + ".yaml"
		if info, err := os.Stat(legacy); err == nil && !info.IsDir() {
			return []string{legacy}, nil
		}
		return nil, nil
	}
	if err != nil {
		return nil, nil // path not found - return empty slice to allow fallback
	}
	return []string{c.TeamsFile}, nil
}

// loadTeamsFromYAML loads the teams registry from c.TeamsFile (issue #515).
// The path is a directory (the default conf/teams/, one file per league): every
// *.yaml file is parsed and its `teams:` list merged, with at most one file
// defining the global `attribution:` block and the file-level `league:`
// default. It is also a single YAML file (the legacy layout); that behavior is
// unchanged. Duplicate slugs and explicit ids are reported with the files that
// hold them; malformed files and empty directories are rejected with
// actionable errors. Returns empty if the registry is missing or empty.
func (c *Config) loadTeamsFromYAML() ([]Team, domain.TeamAttributionRules, error) {
	var rules domain.TeamAttributionRules
	files, err := c.teamsFiles()
	if err != nil {
		return nil, rules, err
	}
	if len(files) == 0 {
		// An existing but empty teams directory is a misconfiguration; a
		// missing path falls through to the legacy single-file layout.
		if info, statErr := os.Stat(c.TeamsFile); statErr == nil && info.IsDir() {
			return nil, rules, fmt.Errorf("teams directory %q contains no YAML files", c.TeamsFile)
		}
		return nil, rules, nil // missing or empty registry
	}

	type YAMLConfig struct {
		// League is the default league of teams that name none (#308).
		League      string               `yaml:"league"`
		Teams       []YAMLTeam           `yaml:"teams"`
		Attribution *YAMLTeamAttribution `yaml:"attribution"`
	}

	// Parse every file first, then validate the merged list so duplicate slugs
	// and identities are detected across files, not just within one of them.
	var attribution *YAMLTeamAttribution
	var fileLeague string
	var yteams []YAMLTeam
	var teamFile []string // file holding yteams[i], for error messages
	for _, path := range files {
		data, err := os.ReadFile(path) // #nosec G304: operator-provided config path
		if err != nil {
			return nil, rules, fmt.Errorf("failed to read teams file %q: %w", path, err)
		}
		var cfg YAMLConfig
		if err := yaml.Unmarshal(data, &cfg); err != nil {
			return nil, rules, fmt.Errorf("failed to parse teams file %q: %w", path, err)
		}
		if cfg.Attribution != nil {
			if attribution != nil {
				return nil, rules, fmt.Errorf("teams registry %q: attribution block must be defined in exactly one file", c.TeamsFile)
			}
			attribution = cfg.Attribution
		}
		if league := strings.TrimSpace(cfg.League); league != "" {
			if fileLeague != "" && fileLeague != league {
				return nil, rules, fmt.Errorf("teams registry %q: conflicting league defaults %q and %q", c.TeamsFile, fileLeague, league)
			}
			fileLeague = league
		}
		for _, yt := range cfg.Teams {
			yteams = append(yteams, yt)
			teamFile = append(teamFile, path)
		}
	}

	if len(yteams) == 0 {
		return nil, rules, nil
	}

	// Validate and convert to Team
	teams := make([]Team, 0, len(yteams))
	seenSlugs := make(map[string]string) // slug -> file that first defined it
	seenIDs := make(map[string]string)   // explicit id -> file that first defined it
	c.teamsFileLeague = fileLeague

	for i, yt := range yteams {
		where := teamFile[i]
		if yt.Slug == "" {
			return nil, rules, fmt.Errorf("team %d in %s: missing required field 'slug'", i+1, where)
		}
		if yt.Name == "" {
			return nil, rules, fmt.Errorf("team %d in %s (%s): missing required field 'name'", i+1, where, yt.Slug)
		}
		if yt.ShortName == "" {
			return nil, rules, fmt.Errorf("team %d in %s (%s): missing required field 'short_name'", i+1, where, yt.Slug)
		}
		if yt.Abbreviation == "" {
			return nil, rules, fmt.Errorf("team %d in %s (%s): missing required field 'abbreviation'", i+1, where, yt.Slug)
		}
		if w := strings.TrimSpace(yt.Website); w != "" && !strings.HasPrefix(w, "https://") {
			return nil, rules, fmt.Errorf("team %d in %s (%s): 'website' must be an https URL, got %q", i+1, where, yt.Slug, w)
		}

		if first, ok := seenSlugs[yt.Slug]; ok {
			if first == where {
				return nil, rules, fmt.Errorf("duplicate team slug %q in %s", yt.Slug, where)
			}
			return nil, rules, fmt.Errorf("duplicate team slug %q in %s and %s", yt.Slug, first, where)
		}
		seenSlugs[yt.Slug] = where

		if id := strings.TrimSpace(yt.ID); id != "" {
			if first, ok := seenIDs[id]; ok {
				if first == where {
					return nil, rules, fmt.Errorf("duplicate team id %q in %s", id, where)
				}
				return nil, rules, fmt.Errorf("duplicate team id %q in %s and %s", id, first, where)
			}
			seenIDs[id] = where
		}

		team := yt.toConfigTeam()
		if team.League == "" {
			team.League = c.defaultTeamLeague(fileLeague)
		}
		teams = append(teams, team)
	}

	if attribution != nil {
		rules = attribution.Rules()
	}
	return teams, rules, nil
}

// loadEnvFile loads key=value pairs from a file.
// #nosec G304: path comes from operator --config flag or env, not untrusted input
func loadEnvFile(path string, cfg *Config) error {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			// Missing file when path is explicitly provided is an error
			return fmt.Errorf("config file %q not found", path)
		}
		return err
	}

	lines := strings.Split(string(data), "\n")
	for i, line := range lines {
		line = strings.TrimSpace(line)
		line = trimComment(line)
		if line == "" {
			continue
		}

		parts := strings.SplitN(line, "=", 2)
		if len(parts) != 2 {
			return fmt.Errorf("line %d: invalid line (expected KEY=VALUE): %q", i+1, line)
		}

		key := strings.TrimSpace(parts[0])
		value := strings.TrimSpace(parts[1])

		switch key {
		case "HSC_LOG_LEVEL":
			cfg.LogLevel = value
		case "HSC_USER_AGENT":
			cfg.UserAgent = value
		case "HSC_FEED_ACCEPT":
			cfg.FeedAccept = value
		case "HSC_REQUEST_TIMEOUT":
			if d, err := time.ParseDuration(value); err == nil {
				cfg.RequestTimeout = d
			} else {
				return fmt.Errorf("line %d: invalid duration %q: %v", i+1, value, err)
			}
		case "HSC_FETCH_CONCURRENCY":
			n, err := strconv.Atoi(value)
			if err != nil {
				return fmt.Errorf("line %d: invalid concurrency %q: %v", i+1, value, err)
			}
			cfg.FetchConcurrency = n
		case "HSC_HUGO_BASE_URL":
			cfg.HugoBaseURL = value
		case "HSC_STORAGE_BACKEND":
			cfg.StorageBackend = value
		case "HSC_STORAGE_PATH":
			cfg.StoragePath = value
		case "TURSO_DATABASE_URL":
			cfg.TursoDatabaseURL = value
		case "TURSO_AUTH_TOKEN":
			cfg.TursoAuthToken = value
		case "HSC_SOURCES":
			if err := cfg.parseSourcesRaw(value); err != nil {
				return fmt.Errorf("line %d: invalid sources %q: %v", i+1, value, err)
			}
		case "HSC_ENV":
			cfg.Env = value
		case "HSC_HEARTBEAT_FILE":
			cfg.HeartbeatFile = value
		case "HSC_FEEDS_FILE":
			cfg.FeedsFile = value
		case "HSC_DATA_DIR":
			cfg.DataDir = value
		case "HSC_HUGO_CONTENT_DIR":
			cfg.HugoContentDir = value
		case "HSC_DATA_FILE":
			cfg.DataFile = value
		case "HSC_SIMILARITY_THRESHOLD":
			if f, err := strconv.ParseFloat(value, 64); err == nil {
				cfg.SimilarityThreshold = f
				cfg.similarityThresholdSet = true
			} else {
				return fmt.Errorf("line %d: invalid similarity threshold %q: %v", i+1, value, err)
			}
		case "HSC_STORY_MAX_FAILURE_RATIO":
			if f, err := strconv.ParseFloat(value, 64); err == nil {
				cfg.MaxStoryFailureRatio = f
			} else {
				return fmt.Errorf("line %d: invalid story max failure ratio %q: %v", i+1, value, err)
			}
		case "HSC_CLUSTER_WINDOW":
			if d, err := time.ParseDuration(value); err == nil {
				cfg.TemporalWindow = d
			} else {
				return fmt.Errorf("line %d: invalid cluster window duration %q: %v", i+1, value, err)
			}
		case "HSC_CLUSTER_ENTITY_AFFINITY":
			if f, err := strconv.ParseFloat(value, 64); err == nil {
				cfg.EntityAffinityMin = f
			} else {
				return fmt.Errorf("line %d: invalid entity affinity %q: %v", i+1, value, err)
			}
		case "HSC_RETENTION_ENABLED":
			switch strings.ToLower(value) {
			case "true", "1", "yes", "on":
				cfg.RetentionEnabled = true
			case "false", "0", "no", "off":
				cfg.RetentionEnabled = false
			default:
				return fmt.Errorf("line %d: invalid HSC_RETENTION_ENABLED %q (expected true/false)", i+1, value)
			}
		case "HSC_RETENTION_DAYS":
			n, err := strconv.Atoi(value)
			if err != nil || n <= 0 {
				return fmt.Errorf("line %d: invalid HSC_RETENTION_DAYS %q (expected positive integer)", i+1, value)
			}
			cfg.RetentionWindowDays = n
		case "HSC_CONTENT_RETENTION_DAYS":
			n, err := strconv.Atoi(value)
			if err != nil || n <= 0 {
				return fmt.Errorf("line %d: invalid HSC_CONTENT_RETENTION_DAYS %q (expected positive integer)", i+1, value)
			}
			cfg.ContentRetentionDays = n
		case "HSC_RUNNER_ORIGIN":
			cfg.RunnerOrigin = sanitizeRunnerOrigin(value)
		case "HSC_SOURCES_FILE":
			cfg.SourcesFile = value
		case "HSC_TEAMS_FILE":
			cfg.TeamsFile = value
		case "HSC_ENTITIES_FILE":
			cfg.EntitiesFile = value
		case "HSC_CLUSTERING_FILE":
			cfg.ClusteringFile = value
		case "HSC_RELEVANCE_FILE":
			cfg.RelevanceFile = value
		case "HSC_COMPETITION_RULES_FILE":
			cfg.CompetitionRulesFile = value
		case "HSC_EVIDENCE_FILE":
			cfg.EvidenceFile = value
		case "HSC_SCORING_FILE":
			cfg.ScoringFile = value
		case "HSC_MEDIA_FILE":
			cfg.MediaFile = value
		case "HSC_READ_BUDGET_FILE":
			cfg.ReadBudgetFile = value
		case "HSC_USAGE_OPERATOR_FILE":
			cfg.UsageOperatorFile = value
		case "HSC_BUDGET_ALERT_FILE":
			cfg.BudgetAlertFile = value
		case "HSC_LEAGUES_FILE":
			cfg.LeaguesFile = value
		case "HSC_PUBLISH_SITE_DATA":
			cfg.PublishSiteData = strings.ToLower(value)
		case "HSC_JSON_LOG":
			cfg.JSONLog = strings.ToLower(value)
		case "HSC_FAKE_NOW":
			// issue #165: test-only injected clock. Non-secret; validated when
			// the command calls EffectiveNow (a bad value fails closed there).
			cfg.FakeNow = value
		default:
			// Permissive: unknown keys are ignored
		}
	}

	return nil
}

func trimComment(line string) string {
	if idx := strings.IndexByte(line, '#'); idx >= 0 {
		return strings.TrimSpace(line[:idx])
	}
	return line
}

// sanitizeRunnerOrigin normalizes the HSC_RUNNER_ORIGIN value to the allowed
// charset [a-z0-9-] (max 64 chars) so it is safe to store and log. An empty
// result keeps the previous/default value.
func sanitizeRunnerOrigin(v string) string {
	v = strings.ToLower(strings.TrimSpace(v))
	var b strings.Builder
	for _, r := range v {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' {
			b.WriteRune(r)
		}
		if b.Len() >= 64 {
			return b.String()
		}
	}
	return b.String()
}

// ShouldPublishSiteData reports whether ingest should write the site-data files
// (web/data/heartbeat.json + web/data/feeds.json). HSC_PUBLISH_SITE_DATA accepts
// "auto" (default), "true", or "false". "auto" writes files in dev/test and skips
// them in production, so a repo-less VPS/Raspberry host does not create web/data
// (issue #158 / AC-3, AC-5). GitHub Actions sets HSC_PUBLISH_SITE_DATA=true so
// publish-site keeps the committed files fresh.
func (c Config) ShouldPublishSiteData() bool {
	switch strings.ToLower(c.PublishSiteData) {
	case "true":
		return true
	case "false":
		return false
	default: // "auto" (or empty) — env-dependent
		return c.Env != "production"
	}
}

// EffectiveNow resolves the clock to use for freshness decisions. When
// HSC_FAKE_NOW is set it returns that fixed time (RFC3339) only in dev (or
// when HSC_ENV is unset); in production a doctored clock is a configuration
// fault and the command must fail closed rather than silently use it
// (issue #165 / AC-1, security).
//
// A syntactically invalid HSC_FAKE_NOW is always an error, regardless of env:
// a typo'd clock must never be silently ignored, it must surface loudly.
func (c Config) EffectiveNow(realNow time.Time) (time.Time, error) {
	if c.FakeNow == "" {
		return realNow, nil
	}
	fake, err := time.Parse(time.RFC3339, c.FakeNow)
	if err != nil {
		return time.Time{}, fmt.Errorf("HSC_FAKE_NOW must be a valid RFC3339 timestamp (e.g. 2024-07-31T14:00:00Z): %w", err)
	}
	if c.Env == "production" {
		return time.Time{}, fmt.Errorf("HSC_FAKE_NOW is a test-only override and is not honored in production (HSC_ENV=production); unset it")
	}
	return fake.UTC(), nil
}

// ShouldJSONLog reports whether the optional single-line JSON run log is enabled.
// Defaults to false (issue #158 / AC-8).
func (c Config) ShouldJSONLog() bool {
	switch c.JSONLog {
	case "true", "1", "yes", "on":
		return true
	default:
		return false
	}
}

// Validate checks the configuration for validity and returns all errors.
func (c Config) Validate() error {
	var errs []error

	// Validate LookbackWindow
	if c.LookbackWindow < 0 {
		errs = append(errs, fmt.Errorf("LookbackWindow must be non-negative; got %v", c.LookbackWindow))
	}

	// Validate PublicationSkew (issue #446)
	if c.PublicationSkew < 0 {
		errs = append(errs, fmt.Errorf("PublicationSkew must be non-negative; got %v", c.PublicationSkew))
	}

	// Validate SimilarityThreshold (AC-2: 0 < threshold <= 1)
	if c.SimilarityThreshold <= 0 || c.SimilarityThreshold > 1 {
		errs = append(errs, fmt.Errorf("SimilarityThreshold must be in (0, 1]; got %v", c.SimilarityThreshold))
	}

	// Validate MaxStoryFailureRatio (issue #262: 0 <= ratio < 1)
	if c.MaxStoryFailureRatio < 0 || c.MaxStoryFailureRatio >= 1 {
		errs = append(errs, fmt.Errorf("MaxStoryFailureRatio must be in [0, 1); got %v", c.MaxStoryFailureRatio))
	}

	// Validate TemporalWindow (AC-2: window > 0)
	if c.TemporalWindow <= 0 {
		errs = append(errs, errors.New("TemporalWindow must be positive"))
	}

	// Validate EntityAffinityMin (issue #25: when explicitly set, 0 < affinity <= 1).
	// A zero value means "unset" and is accepted; the domain falls back to
	// DefaultEntityAffinityMin. This keeps Config literals that omit the field valid.
	if c.EntityAffinityMin != 0 && (c.EntityAffinityMin < 0 || c.EntityAffinityMin > 1) {
		errs = append(errs, fmt.Errorf("EntityAffinityMin must be in (0, 1]; got %v", c.EntityAffinityMin))
	}

	// Validate RetentionWindowDays (issue #120: when explicitly set, must be
	// non-negative). Zero means "unset" and is accepted; the retention service
	// falls back to domain.DefaultRetentionDays. This keeps Config literals
	// that omit the field valid.
	if c.RetentionWindowDays < 0 {
		errs = append(errs, fmt.Errorf("RetentionWindowDays must be non-negative; got %d", c.RetentionWindowDays))
	}

	// Validate ContentRetentionDays (issue #427). Zero means "unset" (the
	// built-in default). The routine window must not outlive the physical
	// retention window: it would read rows retention has already archived.
	if c.ContentRetentionDays < 0 {
		errs = append(errs, fmt.Errorf("ContentRetentionDays must be non-negative; got %d", c.ContentRetentionDays))
	}
	if c.ContentRetentionDays > 0 && c.RetentionEnabled && c.RetentionWindowDays > 0 && c.ContentRetentionDays > c.RetentionWindowDays {
		errs = append(errs, fmt.Errorf("ContentRetentionDays (%d) must not exceed RetentionWindowDays (%d)",
			c.ContentRetentionDays, c.RetentionWindowDays))
	}

	// Validate HeartbeatFile
	if c.HeartbeatFile == "" {
		errs = append(errs, errors.New("HeartbeatFile must not be empty"))
	}

	// Validate FeedsFile
	if c.FeedsFile == "" {
		errs = append(errs, errors.New("FeedsFile must not be empty"))
	}

	// Validate DataDir
	if c.DataDir == "" {
		errs = append(errs, errors.New("DataDir must not be empty"))
	}

	// Validate HugoContentDir
	if c.HugoContentDir == "" {
		errs = append(errs, errors.New("HugoContentDir must not be empty"))
	}

	// Validate DataFile
	if c.DataFile == "" {
		errs = append(errs, errors.New("DataFile must not be empty"))
	}

	// Validate LogLevel
	if c.LogLevel != "" {
		switch c.LogLevel {
		case "debug", "info", "warn", "error":
		default:
			errs = append(errs, fmt.Errorf("invalid log level %q; must be debug, info, warn, or error", c.LogLevel))
		}
	}

	// Validate UserAgent (the global default feed request identity, #328)
	if c.UserAgent == "" {
		errs = append(errs, errors.New("UserAgent must not be empty"))
	} else if len(c.UserAgent) > domain.MaxHTTPHeaderValueLen {
		errs = append(errs, fmt.Errorf("UserAgent too long (%d chars); max %d", len(c.UserAgent), domain.MaxHTTPHeaderValueLen))
	} else if err := domain.ValidateUserAgent(c.UserAgent); err != nil {
		errs = append(errs, fmt.Errorf("UserAgent (HSC_USER_AGENT) invalid: %w", err))
	}
	if c.FeedAccept != "" {
		if err := domain.ValidateAccept(c.FeedAccept); err != nil {
			errs = append(errs, fmt.Errorf("FeedAccept (HSC_FEED_ACCEPT) invalid: %w", err))
		}
	}

	// Validate RequestTimeout
	if c.RequestTimeout <= 0 {
		errs = append(errs, fmt.Errorf("RequestTimeout must be positive; got %v", c.RequestTimeout))
	}

	// Validate FetchConcurrency (issue #581). Zero is "unset" and resolves to
	// the default through FetchLimit, so a hand-built Config stays valid.
	if c.FetchConcurrency < 0 || c.FetchConcurrency > MaxFetchConcurrency {
		errs = append(errs, fmt.Errorf("FetchConcurrency (HSC_FETCH_CONCURRENCY) must be between 1 and %d, or unset; got %d", MaxFetchConcurrency, c.FetchConcurrency))
	}

	// Validate HugoBaseURL
	if c.HugoBaseURL != "" {
		u, err := url.Parse(c.HugoBaseURL)
		if err != nil {
			errs = append(errs, fmt.Errorf("HugoBaseURL invalid: %v", err))
		} else if u.Scheme != "http" && u.Scheme != "https" {
			errs = append(errs, fmt.Errorf("HugoBaseURL must use http or https; got %s", u.Scheme))
		}
	}

	// Validate StorageBackend
	if c.StorageBackend != "" && c.StorageBackend != "memory" && c.StorageBackend != "turso" && c.StorageBackend != "sqlite-file" {
		errs = append(errs, fmt.Errorf("invalid StorageBackend %q; must be memory, turso, or sqlite-file", c.StorageBackend))
	}

	// Validate Sources
	sourceIDs := make(map[string]bool)
	for i, src := range c.Sources {
		if src.ID == "" {
			errs = append(errs, fmt.Errorf("source %d has empty ID", i+1))
		}
		if sourceIDs[src.ID] {
			errs = append(errs, fmt.Errorf("duplicate source ID %q", src.ID))
		}
		sourceIDs[src.ID] = true

		if src.URL == "" {
			errs = append(errs, fmt.Errorf("source %d (%s) has empty URL", i+1, src.ID))
		} else if u, err := url.Parse(src.URL); err != nil {
			errs = append(errs, fmt.Errorf("source %d (%s) URL invalid: %v", i+1, src.ID, err))
		} else if u.Scheme != "http" && u.Scheme != "https" {
			errs = append(errs, fmt.Errorf("source %d (%s) URL must use http or https; got %s", i+1, src.ID, u.Scheme))
		}

		if src.FetchSeconds < 0 {
			errs = append(errs, fmt.Errorf("source %d (%s) FetchSeconds must be >= 0", i+1, src.ID))
		}

		if src.Priority < 0 {
			errs = append(errs, fmt.Errorf("source %d (%s) Priority must be >= 0", i+1, src.ID))
		}

		if src.PollInterval < 0 || src.PollInterval > MaxPollInterval {
			errs = append(errs, fmt.Errorf("source %d (%s) poll_interval must be between 0 and %s; got %s", i+1, src.ID, MaxPollInterval, src.PollInterval))
		}

		if src.MaxEntries < 0 {
			errs = append(errs, fmt.Errorf("source %d (%s) max_entries must be >= 0", i+1, src.ID))
		}

		if err := src.HTTP.Validate(); err != nil {
			errs = append(errs, fmt.Errorf("source %d (%s) http: %w", i+1, src.ID, err))
		}

		if err := validateImagePolicy(src.Images, src.AcceptableUse); err != nil {
			errs = append(errs, fmt.Errorf("source %d (%s) images: %w", i+1, src.ID, err))
		}

		if err := validateLogoPolicy(src.Logo, src.AcceptableUse); err != nil {
			errs = append(errs, fmt.Errorf("source %d (%s) logo: %w", i+1, src.ID, err))
		}

		if src.Timeout < 0 {
			errs = append(errs, fmt.Errorf("source %d (%s) Timeout must be >= 0", i+1, src.ID))
		}

		if src.AcceptableUse != "" && src.AcceptableUse != "allowed" && src.AcceptableUse != "restricted" && src.AcceptableUse != "unknown" {
			errs = append(errs, fmt.Errorf("source %d (%s) AcceptableUse must be allowed/restricted/unknown; got %s", i+1, src.ID, src.AcceptableUse))
		}
	}

	// Validate Teams
	teamSlugs := make(map[string]bool)
	for i, team := range c.Teams {
		if team.Slug == "" {
			errs = append(errs, fmt.Errorf("team %d has empty slug", i+1))
		}
		if team.Name == "" {
			errs = append(errs, fmt.Errorf("team %d (%s) has empty name", i+1, team.Slug))
		}
		if team.ShortName == "" {
			errs = append(errs, fmt.Errorf("team %d (%s) has empty short_name", i+1, team.Slug))
		}
		if team.Abbreviation == "" {
			errs = append(errs, fmt.Errorf("team %d (%s) has empty abbreviation", i+1, team.Slug))
		}
		if teamSlugs[team.Slug] {
			errs = append(errs, fmt.Errorf("duplicate team slug %q", team.Slug))
		}
		teamSlugs[team.Slug] = true
	}

	// Validate Env
	if c.Env != "" && c.Env != "dev" && c.Env != "production" {
		errs = append(errs, fmt.Errorf("env must be dev or production; got %q", c.Env))
	}

	// Validate production constraints (A4: fail clearly on missing mandatory production config)
	if c.Env == "production" && !c.offline {
		if c.StorageBackend == "" || c.StorageBackend == "memory" {
			errs = append(errs, errors.New("production requires StorageBackend to be non-memory (turso or sqlite-file)"))
		}
		if c.TursoDatabaseURL == "" {
			errs = append(errs, errors.New("production requires TURSO_DATABASE_URL"))
		}
		if c.TursoAuthToken == "" {
			errs = append(errs, errors.New("production requires TURSO_AUTH_TOKEN"))
		}
	}

	// Path-independence validation (issue #158 / AC-3). Explicitly configured
	// relative paths are rejected for input files in all envs, and for output
	// paths in production. The built-in repo-relative defaults remain valid so
	// documented dev usage (relative conf/*.yaml, web/data) keeps working.
	// Issue #306: every source league must be a league of the registry.
	for _, s := range c.Sources {
		if len(s.Leagues) == 0 {
			continue
		}
		if c.Competitions == nil {
			errs = append(errs, fmt.Errorf("source %s lists leagues %v but no competition registry is loaded", s.ID, s.Leagues))
			continue
		}
		for _, l := range s.Leagues {
			if comp, ok := c.Competitions.Get(l); !ok || comp.Kind != domain.CompetitionLeague {
				errs = append(errs, fmt.Errorf("source %s: %q is not a league of the competition registry", s.ID, l))
			}
		}
	}
	errs = append(errs, c.validateSourceRegistration()...)
	// Both the directory default (issue #400) and the legacy single-file
	// default are repo-relative and legal; anything else must be absolute.
	if relativeExplicit(c.SourcesFile, defaultSourcesDir) && relativeExplicit(c.SourcesFile, legacySourcesFile) {
		errs = append(errs, fmt.Errorf("HSC_SOURCES_FILE must be an absolute path when explicitly set; got %q", c.SourcesFile))
	}
	// Both the directory default (issue #515) and the legacy single-file
	// default are repo-relative and legal; anything else must be absolute.
	if relativeExplicit(c.TeamsFile, defaultTeamsDir) && relativeExplicit(c.TeamsFile, legacyTeamsFile) {
		errs = append(errs, fmt.Errorf("HSC_TEAMS_FILE must be an absolute path when explicitly set; got %q", c.TeamsFile))
	}
	if c.Env == "production" {
		if relativeExplicit(c.HeartbeatFile, defaultHeartbeatFile) {
			errs = append(errs, fmt.Errorf("HSC_HEARTBEAT_FILE must be an absolute path in production; got %q", c.HeartbeatFile))
		}
		if relativeExplicit(c.FeedsFile, defaultFeedsFile) {
			errs = append(errs, fmt.Errorf("HSC_FEEDS_FILE must be an absolute path in production; got %q", c.FeedsFile))
		}
		if relativeExplicit(c.DataDir, defaultDataDir) {
			errs = append(errs, fmt.Errorf("HSC_DATA_DIR must be an absolute path in production; got %q", c.DataDir))
		}
		if relativeExplicit(c.HugoContentDir, defaultHugoContentDir) {
			errs = append(errs, fmt.Errorf("HSC_HUGO_CONTENT_DIR must be an absolute path in production; got %q", c.HugoContentDir))
		}
		if relativeExplicit(c.StoragePath, defaultStoragePath) {
			errs = append(errs, fmt.Errorf("HSC_STORAGE_PATH must be an absolute path in production; got %q", c.StoragePath))
		}
	}

	if len(errs) > 0 {
		return errors.Join(errs...)
	}
	return nil
}

// validateSourceRegistration checks the league-aware registration fields
// (issue #310): the scope, language tag and league priorities of every
// source, the team of a team feed against conf/teams/ and the source's
// leagues, and that no endpoint is registered twice.
func (c Config) validateSourceRegistration() []error {
	var errs []error
	for _, s := range c.Sources {
		if _, err := domain.ParseSourceScope(string(s.Scope)); err != nil {
			errs = append(errs, fmt.Errorf("source %s: %w", s.ID, err))
		}
		if s.Language != "" && !domain.ValidLanguageTag(s.Language) {
			errs = append(errs, fmt.Errorf("source %s: language %q is not a BCP-47 language tag (e.g. en, en-CA, fr-CA)", s.ID, s.Language))
		}
		for l, p := range s.LeaguePriority {
			if !containsLeague(s.Leagues, l) {
				errs = append(errs, fmt.Errorf("source %s: league_priority %q is not one of its leagues %v", s.ID, l, s.Leagues))
			}
			if p < 0 {
				errs = append(errs, fmt.Errorf("source %s: league_priority %s must be >= 0", s.ID, l))
			}
		}
		if s.Team != "" && len(c.Teams) > 0 {
			if err := c.checkSourceTeam(s); err != nil {
				errs = append(errs, fmt.Errorf("source %s: %w", s.ID, err))
			}
		}
	}
	for _, dup := range domain.DuplicateEndpoints(toEndpointSources(c.Sources)) {
		errs = append(errs, errors.New(dup))
	}
	return errs
}

// checkSourceTeam resolves a source's `team:` (abbreviation, slug or team
// ID) among the teams of the source's leagues: it must name exactly one.
func (c Config) checkSourceTeam(s Source) error {
	var matches []string
	for _, t := range c.Teams {
		if len(s.Leagues) > 0 && t.League != "" && !containsLeague(s.Leagues, t.League) {
			continue
		}
		if strings.EqualFold(t.Abbreviation, s.Team) || t.Slug == s.Team || (t.ID != "" && t.ID == s.Team) {
			matches = append(matches, t.Slug)
		}
	}
	switch len(matches) {
	case 1:
		return nil
	case 0:
		return fmt.Errorf("team %q is not a team of its leagues %v in the teams file", s.Team, s.Leagues)
	default:
		return fmt.Errorf("team %q is ambiguous among its leagues %v (%s): use the team slug or ID", s.Team, s.Leagues, strings.Join(matches, ", "))
	}
}

// relativeExplicit reports whether a configured path is a non-default relative
// path (issue #158 / AC-3). An empty value (unset) and the exact built-in default
// are both legal (the default is repo-relative and documented for dev). Only a
// value the operator explicitly set that is relative returns true.
func relativeExplicit(path, defaultPath string) bool {
	if path == "" || path == defaultPath {
		return false
	}
	return !filepath.IsAbs(path)
}

// Redacted returns a copy of Config with secrets replaced by "***".
func (c Config) Redacted() Config {
	c.TursoAuthToken = "***"
	c.HeartbeatFile = "***"
	return c
}

// MarshalJSON implements json.Marshaler to never include secrets.
// Uses value receiver to ensure json.Marshal() works with both cfg and &cfg.
func (c Config) MarshalJSON() ([]byte, error) {
	type SafeConfig struct {
		ConfigFile     string `json:"ConfigFile"`
		LogLevel       string `json:"LogLevel"`
		UserAgent      string `json:"UserAgent"`
		FeedAccept     string `json:"FeedAccept,omitempty"`
		RequestTimeout int64  `json:"RequestTimeout"`
		// FetchConcurrency is the ingest fan-out bound (issue #581).
		FetchConcurrency     int      `json:"FetchConcurrency"`
		HugoBaseURL          string   `json:"HugoBaseURL"`
		StorageBackend       string   `json:"StorageBackend"`
		Env                  string   `json:"Env"`
		Sources              []Source `json:"Sources"`
		Teams                []Team   `json:"Teams"`
		HeartbeatFile        string   `json:"HeartbeatFile"`
		FeedsFile            string   `json:"FeedsFile"`
		DataDir              string   `json:"DataDir"`
		DataFile             string   `json:"DataFile"`
		HugoContentDir       string   `json:"HugoContentDir"`
		MaxStoryFailureRatio float64  `json:"MaxStoryFailureRatio"`
		RetentionEnabled     bool     `json:"RetentionEnabled"`
		RetentionWindowDays  int      `json:"RetentionWindowDays"`
		ContentRetentionDays int      `json:"ContentRetentionDays"`
		PublishSiteData      string   `json:"PublishSiteData"`
		JSONLog              string   `json:"JSONLog"`
		FakeNow              string   `json:"FakeNow,omitempty"` // test-only clock (issue #165); non-secret flag marker
		// Issue #306: the competition registry file and its active leagues.
		LeaguesFile   string   `json:"LeaguesFile"`
		ActiveLeagues []string `json:"ActiveLeagues,omitempty"`
	}
	safe := SafeConfig{
		ConfigFile:           c.ConfigFile,
		LogLevel:             c.LogLevel,
		UserAgent:            c.UserAgent,
		FeedAccept:           c.FeedAccept,
		RequestTimeout:       c.RequestTimeout.Nanoseconds(),
		FetchConcurrency:     c.FetchLimit(),
		HugoBaseURL:          c.HugoBaseURL,
		StorageBackend:       c.StorageBackend,
		Env:                  c.Env,
		Sources:              c.Sources,
		Teams:                c.Teams,
		HeartbeatFile:        c.HeartbeatFile,
		FeedsFile:            c.FeedsFile,
		MaxStoryFailureRatio: c.MaxStoryFailureRatio,
		DataDir:              c.DataDir,
		DataFile:             c.DataFile,
		HugoContentDir:       c.HugoContentDir,
		RetentionEnabled:     c.RetentionEnabled,
		RetentionWindowDays:  c.RetentionWindowDays,
		ContentRetentionDays: c.ContentRetentionDays,
		PublishSiteData:      c.PublishSiteData,
		JSONLog:              c.JSONLog,
		FakeNow:              c.FakeNow,
		LeaguesFile:          c.LeaguesFile,
		ActiveLeagues:        c.Competitions.Active(),
	}
	return json.Marshal(safe)
}

// FetchLimit resolves the ingest fan-out bound (issue #581). Zero means
// "unset" and resolves to the documented default, so an environment without
// the variable and a hand-built Config behave identically. The value is also
// clamped to the supported ceiling so no caller can request more than
// MaxFetchConcurrency even if it bypassed Validate.
func (c Config) FetchLimit() int {
	switch {
	case c.FetchConcurrency <= 0:
		return defaultFetchConcurrency
	case c.FetchConcurrency > MaxFetchConcurrency:
		return MaxFetchConcurrency
	default:
		return c.FetchConcurrency
	}
}

// HTTPDefaults returns the configured global feed request defaults (issue
// #328): HSC_USER_AGENT and HSC_FEED_ACCEPT. A source's own `http:` block
// takes precedence; unset values fall back to the built-in profile.
func (c Config) HTTPDefaults() domain.HTTPProfile {
	return domain.HTTPProfile{UserAgent: c.UserAgent, Accept: c.FeedAccept}
}

// ToDomain converts config Sources to domain FeedSources.
// This is used to wire the registry when the application starts.
func (c Config) ToDomain() []domain.FeedSource {
	sources := make([]domain.FeedSource, 0, len(c.Sources))
	for _, s := range c.Sources {
		fs := domain.FeedSource{
			ID:          s.ID,
			URL:         s.URL,
			Publication: s.Publication,
			Priority:    s.Priority,
			// Issue #306: a source of disabled competitions is not polled.
			Enabled:  c.SourceActive(s),
			Language: s.Language,
			Timeout:  time.Duration(s.Timeout) * time.Second,
			License:  s.License,
			Name:     s.Name,
			Category: s.Category,
			// Issue #177: mixed-sport marker; forces the strict policy.
			RequiresNFLFilter: s.Verification == domain.VerificationRequiresNFLFilter,
			// Issue #334: explicit admission policy (empty = strict).
			Admission:       s.Admission,
			AdmissionReason: s.AdmissionReason,
			PollInterval:    s.PollInterval,
			MaxEntries:      s.MaxEntries,
			HTTP:            s.HTTP,
			Images:          s.Images,
			Logo:            s.Logo,
			Leagues:         append([]string(nil), s.Leagues...),
			Scope:           s.Scope,
			Team:            s.Team,
			LeaguePriority:  copyPriorities(s.LeaguePriority),
		}
		switch s.AcceptableUse {
		case "allowed":
			fs.AcceptableUse = domain.AcceptanceAllowed
		case "restricted":
			fs.AcceptableUse = domain.AcceptanceRestricted
		default:
			fs.AcceptableUse = domain.AcceptanceUnknown
		}
		sources = append(sources, fs)
	}
	return sources
}

func copyPriorities(in map[string]int) map[string]int {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]int, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

// ToDomainTeams converts config Teams to domain.Team.
// This is used to wire the team registry when the application starts.
func (c Config) ToDomainTeams() []domain.Team {
	teams := make([]domain.Team, 0, len(c.Teams))
	for _, t := range c.Teams {
		dt := domain.Team{
			Slug:         t.Slug,
			Name:         t.Name,
			ShortName:    t.ShortName,
			Abbreviation: t.Abbreviation,
			Aliases:      t.Aliases,
			Division:     t.Division,

			OtherSportNames: t.OtherSportNames,
			Website:         t.Website,
			ID:              t.ID,
			League:          t.League,
			Affiliations:    t.Affiliations,
		}
		teams = append(teams, dt)
	}
	return teams
}

// TeamRegistry returns a TeamRegistry initialized with the teams from config.
// It is a required configuration and the app will fail if teams cannot be loaded.
func (c Config) TeamRegistry() (*domain.TeamRegistry, error) {
	if len(c.Teams) == 0 {
		return nil, fmt.Errorf("teams are required but no teams were loaded (teams file: %q)", c.TeamsFile)
	}
	return domain.NewTeamRegistryWithRules(c.TeamAttribution, c.ToDomainTeams()...)
}

// SourceRegistry returns the FeedRegistry built from the configured sources.
// It mirrors TeamRegistry: source fields are validated when the configuration
// is loaded, so a build failure here indicates an invariant violation and
// panics. When no sources are configured it returns an empty (non-nil)
// registry; callers that require at least one source must check the count.
func (c Config) SourceRegistry() *domain.FeedRegistry {
	registry, err := domain.NewFeedRegistry(c.ToDomain()...)
	if err != nil {
		panic(fmt.Sprintf("failed to build feed registry from configured sources: %v", err))
	}
	return registry
}

// ClustererSettings returns a domain.Clusterer configured with the similarity threshold
// and temporal window from this Config. Returns a default clusterer with 0.50 threshold
// and 48h window if validation fails (caller should have already validated via Validate()).
func (c Config) ClustererSettings() *domain.Clusterer {
	// If values failed validation, return defaults to allow graceful degradation
	if err := c.Validate(); err != nil {
		return domain.NewClusterer()
	}
	affinityMin := c.EntityAffinityMin
	if affinityMin <= 0 {
		affinityMin = domain.DefaultEntityAffinityMin
	}
	return c.Clustering.apply(&domain.Clusterer{
		SimilarityThreshold: c.SimilarityThreshold,
		TemporalWindow:      c.TemporalWindow,
		EntityAffinityMin:   affinityMin,
	})
}
