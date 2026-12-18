package catalog

// Consumer side of the catalogs (issue #377, ML-03c): pull the published
// GitHub Release assets of one league into a local cache, verify them, and
// swap them in atomically so a failed pull never removes or corrupts the
// last known good catalog.
//
// The cache layout mirrors the build output: one verified catalog directory
// per league (CacheDir/<league>/), plus a small index.json recording when
// each league was last fetched. Catalogs stay out of Git and out of Turso:
// the cache is runtime state on the host that runs the pulls (the primary
// and the backup runner alike), and the ingest itself never reaches the
// network — it loads only these files.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// DefaultRepo is the GitHub repository whose Releases carry the catalogs.
const DefaultRepo = "HuddleScope/huddlescope.github.io"

// DefaultAPIBase is the GitHub REST API base. It is a variable so the tests
// can point the fetcher at a local server; production code keeps the default.
const DefaultAPIBase = "https://api.github.com"

// TokenEnv optionally names a GitHub token for the API calls, so a private
// or rate-limited environment can authenticate. Public pulls need no token.
const TokenEnv = "HSC_CATALOG_GH_TOKEN" // #nosec G101: the name of a token env var, not a credential

// Fetch index file name inside the cache directory.
const fetchIndexFile = "index.json"

// Pull statuses. "updated" and "unchanged" mean the cache now holds a
// verified catalog with the latest published content. "missing" means no
// catalog release exists for the league, and "failed" means the pull could
// not complete (network, discovery or verification). A failed or missing
// league keeps whatever valid catalog the cache already held (Kept).
const (
	PullStatusUpdated   Status = "updated"
	PullStatusUnchanged Status = "unchanged"
	PullStatusMissing   Status = "missing"
	PullStatusFailed    Status = "failed"
)

// Fetcher pulls catalogs from GitHub Releases. The zero value is usable
// after the string fields are filled in, or via NewFetcher.
type Fetcher struct {
	// Repo is "owner/name" (default DefaultRepo).
	Repo string
	// APIBase is the REST API base (default DefaultAPIBase).
	APIBase string
	// HTTP is the client used for every request (default http.DefaultClient).
	HTTP *http.Client
}

// NewFetcher returns a Fetcher for the default repository with a bounded
// client. The default timeout keeps a stalled network from wedging a runner
// job; the whole pull is still fast for catalogs of a few kilobytes.
func NewFetcher() *Fetcher {
	return &Fetcher{HTTP: &http.Client{Timeout: 60 * time.Second}}
}

func (f *Fetcher) repo() string {
	if f.Repo == "" {
		return DefaultRepo
	}
	return f.Repo
}

func (f *Fetcher) apiBase() string {
	if f.APIBase == "" {
		return DefaultAPIBase
	}
	return strings.TrimSuffix(f.APIBase, "/")
}

func (f *Fetcher) client() *http.Client {
	if f.HTTP != nil {
		return f.HTTP
	}
	return http.DefaultClient
}

// repoEscaped returns the repository path with each segment escaped, so the
// "owner/name" slash survives as a path separator.
func (f *Fetcher) repoEscaped() string {
	parts := strings.Split(f.repo(), "/")
	for i, p := range parts {
		parts[i] = url.PathEscape(p)
	}
	return strings.Join(parts, "/")
}

// ParseCatalogTag splits a catalog release tag ("catalog-<league>-<season>-
// <digest>") into its parts. Software release tags (v*) never parse.
func ParseCatalogTag(tag string) (league, season, digest string, ok bool) {
	rest, found := strings.CutPrefix(tag, TagPrefix)
	if !found {
		return "", "", "", false
	}
	league, rest, found = strings.Cut(rest, "-")
	if !found || league == "" {
		return "", "", "", false
	}
	season, digest, found = strings.Cut(rest, "-")
	if !found || season == "" || len(digest) != 12 {
		return "", "", "", false
	}
	for _, part := range []string{league, season, digest} {
		for _, r := range part {
			if (r < 'a' || r > 'z') && (r < '0' || r > '9') && r != '.' {
				return "", "", "", false
			}
		}
	}
	if _, err := strconv.ParseUint(digest, 16, 64); err != nil {
		return "", "", "", false
	}
	return league, season, digest, true
}

// ghRelease is the subset of the GitHub release JSON the fetcher reads.
type ghRelease struct {
	TagName string    `json:"tag_name"`
	Assets  []ghAsset `json:"assets"`
}

// ghAsset is one downloadable release asset.
type ghAsset struct {
	Name               string `json:"name"`
	BrowserDownloadURL string `json:"browser_download_url"`
}

// latestRelease returns the newest catalog release of the league, optionally
// restricted to one season. GitHub lists releases newest first; the tag, not
// the list order, decides which release is newest per league.
func (f *Fetcher) latestRelease(ctx context.Context, league, season string) (ghRelease, bool, error) {
	var newest ghRelease
	found := false
	next := f.apiBase() + "/repos/" + f.repoEscaped() + "/releases?per_page=100"
	// The catalog feeds are tiny; the cap only bounds a pathological repo
	// with far more releases than could ever hold a catalog.
	for page := 0; page < 10 && next != ""; page++ {
		releases, nextLink, err := f.listReleases(ctx, next)
		if err != nil {
			return ghRelease{}, false, err
		}
		for _, rel := range releases {
			l, s, _, ok := ParseCatalogTag(rel.TagName)
			if !ok || l != league {
				continue
			}
			if season != "" && s != season {
				continue
			}
			if !found || rel.TagName > newest.TagName {
				newest, found = rel, true
			}
		}
		next = nextLink
	}
	return newest, found, nil
}

// listReleases fetches one page of releases and returns the next page URL
// (empty when there is none), following GitHub's Link header.
func (f *Fetcher) listReleases(ctx context.Context, pageURL string) ([]ghRelease, string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, pageURL, nil)
	if err != nil {
		return nil, "", err
	}
	f.authorize(req)
	resp, err := f.client().Do(req)
	if err != nil {
		return nil, "", err
	}
	defer func() { _ = resp.Body.Close() }()
	if err := checkResponse(resp); err != nil {
		return nil, "", err
	}
	var releases []ghRelease
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&releases); err != nil {
		return nil, "", fmt.Errorf("decode releases: %w", err)
	}
	return releases, nextPageLink(resp.Header.Get("Link")), nil
}

// authorize sets the GitHub API headers, including the optional token.
func (f *Fetcher) authorize(req *http.Request) {
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "huddlescope-catalog")
	if tok := os.Getenv(TokenEnv); tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok) // #nosec G101: a token, not a hardcoded secret
	}
}

// nextPageLink extracts the rel="next" URL from a GitHub Link header.
func nextPageLink(header string) string {
	for _, part := range strings.Split(header, ",") {
		fields := strings.Split(part, ";")
		if len(fields) < 2 {
			continue
		}
		link := strings.TrimSpace(strings.Trim(fields[0], "<>\" "))
		for _, param := range fields[1:] {
			if strings.TrimSpace(param) == `rel="next"` && link != "" {
				return link
			}
		}
	}
	return ""
}

func checkResponse(resp *http.Response) error {
	if resp.StatusCode == http.StatusNotFound {
		return fmt.Errorf("GitHub API returned 404 for %s", redact(resp.Request.URL))
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return fmt.Errorf("GitHub API returned %d for %s", resp.StatusCode, redact(resp.Request.URL))
	}
	return nil
}

// redact strips any query from a URL for error messages.
func redact(u *url.URL) string {
	if u == nil {
		return ""
	}
	return u.Scheme + "://" + u.Host + u.Path
}

// FetchOptions configures Fetch.
type FetchOptions struct {
	// Leagues are the leagues to pull, each independently.
	Leagues []string
	// Season pins the season to pull (default: the newest release).
	Season string
	// CacheDir holds one catalog directory per league plus index.json.
	CacheDir string
	// Now stamps the fetch index (default time.Now).
	Now func() time.Time
	// MaxFileBytes caps each downloaded file (default DefaultMaxFileBytes).
	MaxFileBytes int64
}

// PullResult reports the pull of one league. Kept says whether a verified
// catalog for the league is in the cache after this run — a failed or
// missing league that previously succeeded keeps its catalog (Kept) and is
// skipped by consumers, never blocking the other leagues.
type PullResult struct {
	League        string `json:"league"`
	Status        string `json:"status"`
	Season        string `json:"season,omitempty"`
	Tag           string `json:"tag,omitempty"`
	ContentDigest string `json:"content_digest,omitempty"`
	Teams         int    `json:"teams"`
	Kept          bool   `json:"kept"`
	Error         string `json:"error,omitempty"`
}

// fetchIndex is the content of CacheDir/index.json.
type fetchIndex struct {
	Leagues map[string]fetchEntry `json:"leagues"`
}

// fetchEntry records when a league was last pulled.
type fetchEntry struct {
	Tag           string `json:"tag"`
	ContentDigest string `json:"content_digest"`
	FetchedAt     string `json:"fetched_at"`
}

// Fetch pulls the latest published catalog of each league into opts.CacheDir.
// Leagues are independent: one failing league never touches the others or
// their cached catalogs. A league's directory is replaced only by a release
// whose files downloaded completely and passed Verify in a staging
// directory, so a failed pull keeps the last known good catalog byte for byte.
func Fetch(ctx context.Context, fetcher *Fetcher, opts FetchOptions) []PullResult {
	f := fetcher
	if f == nil {
		f = NewFetcher()
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	results := make([]PullResult, 0, len(opts.Leagues))
	for _, league := range opts.Leagues {
		res := PullResult{League: league}
		err := fetchLeague(ctx, f, &opts, league, &res)
		if err != nil {
			res.Status = string(PullStatusFailed)
			res.Error = err.Error()
		}
		res.Kept = cachedCatalogValid(opts.CacheDir, league)
		results = append(results, res)
	}
	return results
}

func fetchLeague(ctx context.Context, f *Fetcher, opts *FetchOptions, league string, res *PullResult) error {
	rel, found, err := f.latestRelease(ctx, league, opts.Season)
	if err != nil {
		return err
	}
	if !found {
		res.Status = string(PullStatusMissing)
		res.Error = "no catalog release for league " + fmt.Sprintf("%q%s", league, seasonSuffix(opts.Season))
		return nil
	}
	_, _, _, ok := ParseCatalogTag(rel.TagName)
	if !ok {
		return fmt.Errorf("release %q has a malformed catalog tag", rel.TagName)
	}
	if err := downloadRelease(ctx, f, rel, opts.CacheDir, league); err != nil {
		return err
	}
	rep, err := verify(filepath.Join(opts.CacheDir, stagingPrefix+league+"-new"), opts.maxFile())
	if err != nil {
		return err
	}
	res.Status = string(PullStatusUpdated)
	res.Season, res.Tag, res.ContentDigest, res.Teams = rep.Season, rep.Tag, rep.ContentDigest, rep.Teams

	// Unchanged: the cache already holds exactly this content.
	if old, ok := cachedDigest(opts.CacheDir, league); ok && old == rep.ContentDigest {
		res.Status = string(PullStatusUnchanged)
		if err := os.RemoveAll(filepath.Join(opts.CacheDir, stagingPrefix+league+"-new")); err != nil {
			return err
		}
		return nil
	}
	if err := swapCached(opts.CacheDir, league); err != nil {
		return err
	}
	return writeIndex(opts, league, res.Tag, res.ContentDigest)
}

const stagingPrefix = ".staging-"

func (o *FetchOptions) maxFile() int64 {
	if o.MaxFileBytes > 0 {
		return o.MaxFileBytes
	}
	return DefaultMaxFileBytes
}

// seasonSuffix renders the ", season X" part of a missing-release error.
func seasonSuffix(season string) string {
	if season == "" {
		return ""
	}
	return ", season " + season
}

// downloadRelease downloads every release asset into the league's staging
// directory. The download happens before verification, so nothing here can
// corrupt a cached catalog; only a full, verified staging directory is swapped.
func downloadRelease(ctx context.Context, f *Fetcher, rel ghRelease, cacheDir, league string) error {
	dir := filepath.Join(cacheDir, stagingPrefix+league+"-new")
	if err := os.RemoveAll(dir); err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return err
	}
	if len(rel.Assets) == 0 {
		return fmt.Errorf("release %s has no assets", rel.TagName)
	}
	for _, asset := range rel.Assets {
		name := filepath.Base(asset.Name)
		if name == "." || name == "/" || name != asset.Name {
			return fmt.Errorf("release %s has an invalid asset name %q", rel.TagName, asset.Name)
		}
		if err := downloadAsset(ctx, f, asset, filepath.Join(dir, name)); err != nil {
			_ = os.RemoveAll(dir)
			return fmt.Errorf("download %s: %w", name, err)
		}
	}
	return nil
}

func downloadAsset(ctx context.Context, f *Fetcher, asset ghAsset, path string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, asset.BrowserDownloadURL, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "huddlescope-catalog")
	resp, err := f.client().Do(req) // #nosec G107: URL comes from the GitHub API of the configured repository
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if err := checkResponse(resp); err != nil {
		return err
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, DefaultMaxFileBytes+1))
	if err != nil {
		return err
	}
	if int64(len(b)) > DefaultMaxFileBytes {
		return fmt.Errorf("%s exceeds the %d-byte limit", asset.Name, DefaultMaxFileBytes)
	}
	return os.WriteFile(path, b, 0o644) // #nosec G306: catalog data files are not secrets
}

// swapCached moves the staging directory of a league into place, keeping the
// previous catalog until the new one is fully in position.
func swapCached(cacheDir, league string) error {
	target := filepath.Join(cacheDir, league)
	staging := filepath.Join(cacheDir, stagingPrefix+league+"-new")
	old := filepath.Join(cacheDir, stagingPrefix+league+"-old")
	if err := os.MkdirAll(cacheDir, 0o750); err != nil {
		return err
	}
	_ = os.RemoveAll(old)
	if _, err := os.Stat(target); err == nil {
		if err := os.Rename(target, old); err != nil {
			return err
		}
	}
	if err := os.Rename(staging, target); err != nil {
		// Restore the previous catalog before giving up.
		if _, statErr := os.Stat(old); statErr == nil {
			_ = os.Rename(old, target)
		}
		return err
	}
	return os.RemoveAll(old)
}

// writeIndex records the pull in CacheDir/index.json (best effort replaced
// atomically; a failed index write never fails the pull itself).
func writeIndex(opts *FetchOptions, league, tag, digest string) error {
	idx := fetchIndex{Leagues: map[string]fetchEntry{}}
	if b, err := os.ReadFile(filepath.Join(opts.CacheDir, fetchIndexFile)); err == nil {
		_ = json.Unmarshal(b, &idx)
		if idx.Leagues == nil {
			idx.Leagues = map[string]fetchEntry{}
		}
	}
	idx.Leagues[league] = fetchEntry{Tag: tag, ContentDigest: digest, FetchedAt: opts.Now().UTC().Format(time.RFC3339)}
	b, err := json.MarshalIndent(idx, "", "  ")
	if err != nil {
		return err
	}
	tmp := filepath.Join(opts.CacheDir, ".index-new")
	if err := os.WriteFile(tmp, append(b, '\n'), 0o644); err != nil { // #nosec G306: not a secret
		return err
	}
	return os.Rename(tmp, filepath.Join(opts.CacheDir, fetchIndexFile))
}

// cachedDigest returns the content digest of the league's cached catalog.
func cachedDigest(cacheDir, league string) (string, bool) {
	b, err := os.ReadFile(filepath.Join(cacheDir, league, ManifestFile)) // #nosec G304: cache directory chosen by the operator
	if err != nil {
		return "", false
	}
	var m Manifest
	if err := json.Unmarshal(b, &m); err != nil {
		return "", false
	}
	return m.ContentDigest, true
}

// cachedCatalogValid reports whether the cache holds a verified catalog for
// the league. The check is the same Verify a fresh download must pass, so
// "kept" can never mean a corrupt catalog.
func cachedCatalogValid(cacheDir, league string) bool {
	_, err := Verify(filepath.Join(cacheDir, league))
	return err == nil
}

// ErrNoCachedCatalogs is returned by Status when the cache holds nothing.
var ErrNoCachedCatalogs = errors.New("no cached catalogs")

// CacheStatus is one league as seen by the cache, without any network call.
type CacheStatus struct {
	League        string `json:"league"`
	Present       bool   `json:"present"`
	Valid         bool   `json:"valid"`
	Season        string `json:"season,omitempty"`
	Tag           string `json:"tag,omitempty"`
	ContentDigest string `json:"content_digest,omitempty"`
	Teams         int    `json:"teams"`
	FetchedAt     string `json:"fetched_at,omitempty"`
	Error         string `json:"error,omitempty"`
}

// InspectCache reports the local cache: one entry per league directory (and
// one per league recorded in the index but no longer present). It never
// touches the network — the offline posture of the consumers is the point.
func InspectCache(cacheDir string) ([]CacheStatus, error) {
	index := fetchIndex{Leagues: map[string]fetchEntry{}}
	if b, err := os.ReadFile(filepath.Join(cacheDir, fetchIndexFile)); err == nil { // #nosec G304: cache directory chosen by the operator
		_ = json.Unmarshal(b, &index)
	}
	names := map[string]bool{}
	var out []CacheStatus
	if entries, err := os.ReadDir(cacheDir); err == nil {
		for _, e := range entries {
			if !e.IsDir() || strings.HasPrefix(e.Name(), ".") {
				continue
			}
			names[e.Name()] = true
			out = append(out, leagueStatus(cacheDir, e.Name(), index))
		}
	}
	for league := range index.Leagues {
		if !names[league] {
			out = append(out, CacheStatus{League: league, FetchedAt: index.Leagues[league].FetchedAt, Error: "catalog directory is missing"})
		}
	}
	if len(out) == 0 {
		return nil, ErrNoCachedCatalogs
	}
	return out, nil
}

func leagueStatus(cacheDir, league string, index fetchIndex) CacheStatus {
	dir := filepath.Join(cacheDir, league)
	st := CacheStatus{League: league, Present: true}
	if e, ok := index.Leagues[league]; ok {
		st.FetchedAt = e.FetchedAt
	}
	rep, err := Verify(dir)
	if err != nil {
		st.Error = err.Error()
		return st
	}
	st.Valid = true
	st.Season, st.Tag, st.ContentDigest, st.Teams = rep.Season, rep.Tag, rep.ContentDigest, rep.Teams
	return st
}
