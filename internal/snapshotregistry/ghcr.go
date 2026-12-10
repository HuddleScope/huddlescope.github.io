package snapshotregistry

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

// GHCR is the Registry implementation for ghcr.io: the Docker Registry V2
// API carries content (blobs, manifests, tags) and the GitHub REST packages
// API carries version management (the retention basis). The client is built
// for exactly one package — retention and deletes can never touch another
// package or a CLI image.
type GHCR struct {
	scheme string // "https" (or "http" for loopback tests)
	host   string // registry host, e.g. ghcr.io
	name   string // package name, e.g. huddlescope/site-snapshot
	user   string // PAT classic owner (or the Actions actor)
	token  string // PAT classic or GITHUB_TOKEN
	// userScoped routes version management to /users/... instead of /orgs/
	// (user-owned packages). HuddleScope is an org, so the default is org.
	userScoped bool
	http       *http.Client
	apiBase    string // GitHub REST base URL

	mu          sync.Mutex
	bearer      string
	bearerUntil time.Time
}

// NewGHCR parses a package reference (ghcr.io/huddlescope/site-snapshot or
// huddlescope/site-snapshot), validates it against GHCR naming rules
// (lowercase namespace/name) and returns a client scoped to that package.
// The token must be a classic PAT with read:packages + write:packages
// (publish) or + delete:packages (cleanup), or a GITHUB_TOKEN in Actions.
func NewGHCR(repo, user, token string) (*GHCR, error) {
	if strings.TrimSpace(user) == "" || strings.TrimSpace(token) == "" {
		return nil, errors.New("snapshotregistry: GHCR credentials require a username and a classic PAT (or GITHUB_TOKEN in Actions)")
	}
	host, name, err := parseRepoRef(repo)
	if err != nil {
		return nil, err
	}
	return &GHCR{
		scheme:  "https",
		host:    host,
		name:    name,
		user:    user,
		token:   token,
		http:    &http.Client{Timeout: 120 * time.Second}, // GHCR allows 10 min uploads; artifacts are far smaller
		apiBase: "https://api.github.com",
	}, nil
}

// parseRepoRef normalises ghcr.io/huddlescope/site-snapshot into host + name.
func parseRepoRef(repo string) (host, name string, err error) {
	repo = strings.TrimSpace(repo)
	repo = strings.TrimPrefix(repo, "https://")
	repo = strings.TrimPrefix(repo, "docker://")
	repo = strings.TrimPrefix(repo, "oci://")
	parts := strings.Split(repo, "/")
	switch len(parts) {
	case 3: // registry/namespace/name
		host, name = parts[0], parts[1]+"/"+parts[2]
	case 2: // namespace/name (default host ghcr.io)
		host, name = "ghcr.io", parts[0]+"/"+parts[1]
	default:
		return "", "", fmt.Errorf("snapshotregistry: package reference %q must be ghcr.io/<namespace>/<name> or <namespace>/<name>", repo)
	}
	if strings.ToLower(name) != name {
		return "", "", fmt.Errorf("snapshotregistry: GHCR package names must be lowercase, got %q", name)
	}
	if !strings.Contains(name, "/") {
		return "", "", fmt.Errorf("snapshotregistry: package reference %q has no namespace", repo)
	}
	return host, name, nil
}

// RESTPath builds the GitHub REST packages path for this package
// (org-scoped or user-scoped).
func (c *GHCR) RESTPath(suffix string) string {
	parts := strings.SplitN(c.name, "/", 2)
	if len(parts) != 2 {
		return ""
	}
	scope := "orgs"
	if c.userScoped {
		scope = "users"
	}
	base := fmt.Sprintf("/%s/%s/packages/container/%s", scope, parts[0], parts[1])
	if suffix == "" {
		return base
	}
	return base + "/" + suffix
}

// bearerToken fetches (and caches) a registry token via the 401 challenge
// flow: GET <realm>?service=<service>&scope=repository:<name>:pull,push with
// HTTP basic auth, exchanging the PAT for a short-lived bearer token.
func (c *GHCR) bearerToken(ctx context.Context) (string, error) {
	c.mu.Lock()
	if c.bearer != "" && time.Now().Before(c.bearerUntil) {
		token := c.bearer
		c.mu.Unlock()
		return token, nil
	}
	c.mu.Unlock()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.scheme+"://"+c.host+"/token", nil)
	if err != nil {
		return "", err
	}
	q := req.URL.Query()
	q.Set("service", c.host)
	q.Set("scope", "repository:"+c.name+":pull,push")
	req.URL.RawQuery = q.Encode()
	req.SetBasicAuth(c.user, c.token)

	resp, err := c.http.Do(req)
	if err != nil {
		return "", fmt.Errorf("snapshotregistry: token request: %w", err)
	}
	defer func() { _, _ = io.Copy(io.Discard, resp.Body); _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("snapshotregistry: token request for repository:%s:pull,push returned %s%s",
			c.name, resp.Status, registryErrorDetail(resp.Body))
	}
	var body struct {
		Token       string `json:"token"`
		AccessToken string `json:"access_token"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		return "", fmt.Errorf("snapshotregistry: token response: %w", err)
	}
	tok := body.Token
	if tok == "" {
		tok = body.AccessToken
	}
	if tok == "" {
		return "", errors.New("snapshotregistry: token response carried no token")
	}
	c.mu.Lock()
	c.bearer = tok
	c.bearerUntil = time.Now().Add(4 * time.Minute) // GHCR tokens are short-lived; refresh before expiry
	c.mu.Unlock()
	return tok, nil
}

// doRegistry performs a registry request, retrying once after a 401 with a
// fresh bearer token.
func (c *GHCR) doRegistry(ctx context.Context, method, path string, headers map[string]string, body []byte) (*http.Response, error) {
	full := c.scheme + "://" + c.host + "/v2/" + c.name + path
	for attempt := 0; attempt < 2; attempt++ {
		tok, err := c.bearerToken(ctx)
		if err != nil {
			return nil, err
		}
		var reader io.Reader
		if body != nil {
			reader = bytes.NewReader(body)
		}
		req, err := http.NewRequestWithContext(ctx, method, full, reader)
		if err != nil {
			return nil, err
		}
		req.Header.Set("Authorization", "Bearer "+tok)
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		resp, err := c.http.Do(req)
		if err != nil {
			return nil, fmt.Errorf("snapshotregistry: %s %s: %w", method, path, err)
		}
		if resp.StatusCode == http.StatusUnauthorized && attempt == 0 {
			_, _ = io.Copy(io.Discard, resp.Body)
			_ = resp.Body.Close()
			c.mu.Lock()
			c.bearer, c.bearerUntil = "", time.Time{}
			c.mu.Unlock()
			continue
		}
		return resp, nil
	}
	return nil, errors.New("snapshotregistry: registry request exhausted retries")
}

// PushBlob uploads data monolithically (POST with ?digest=) — GHCR supports
// blobs up to 10 GB and snapshot artifacts are far smaller. Re-uploading an
// existing digest is idempotent.
func (c *GHCR) PushBlob(ctx context.Context, data []byte) (string, error) {
	digest := ManifestDigest(data)
	path := fmt.Sprintf("/blobs/uploads/?digest=%s", url.QueryEscape(digest))
	resp, err := c.doRegistry(ctx, http.MethodPost, path, map[string]string{
		"Content-Type":   "application/octet-stream",
		"Content-Length": strconv.Itoa(len(data)),
	}, data)
	if err != nil {
		return "", err
	}
	defer func() { _, _ = io.Copy(io.Discard, resp.Body); _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusCreated && resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusAccepted {
		return "", fmt.Errorf("snapshotregistry: blob upload returned %s", resp.Status)
	}
	return digest, nil
}

// HasBlob checks blob existence (idempotent push path).
func (c *GHCR) HasBlob(ctx context.Context, digest string) (bool, error) {
	resp, err := c.doRegistry(ctx, http.MethodHead, "/blobs/"+digest, nil, nil)
	if err != nil {
		return false, err
	}
	defer func() { _ = resp.Body.Close() }()
	switch resp.StatusCode {
	case http.StatusOK:
		return true, nil
	case http.StatusNotFound:
		return false, nil
	default:
		return false, fmt.Errorf("snapshotregistry: blob check returned %s", resp.Status)
	}
}

// GetBlob downloads a blob by digest.
func (c *GHCR) GetBlob(ctx context.Context, digest string) ([]byte, error) {
	resp, err := c.doRegistry(ctx, http.MethodGet, "/blobs/"+digest, nil, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _, _ = io.Copy(io.Discard, resp.Body); _ = resp.Body.Close() }()
	if resp.StatusCode == http.StatusNotFound {
		return nil, fmt.Errorf("%w: blob %s", ErrNotFound, digest)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("snapshotregistry: blob get returned %s", resp.Status)
	}
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("snapshotregistry: read blob: %w", err)
	}
	return body, nil
}

// PutManifest stores the manifest under ref and returns its digest (the
// Docker-Content-Digest header, or the locally computed digest when the
// registry omits it).
func (c *GHCR) PutManifest(ctx context.Context, ref string, manifest []byte, mediaType string) (string, error) {
	path := "/manifests/" + url.PathEscape(ref)
	resp, err := c.doRegistry(ctx, http.MethodPut, path, map[string]string{"Content-Type": mediaType}, manifest)
	if err != nil {
		return "", err
	}
	defer func() { _, _ = io.Copy(io.Discard, resp.Body); _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusCreated && resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("snapshotregistry: manifest put %s returned %s", ref, resp.Status)
	}
	if got := resp.Header.Get("Docker-Content-Digest"); got != "" {
		return got, nil
	}
	return ManifestDigest(manifest), nil
}

// GetManifest reads a manifest by tag or digest.
func (c *GHCR) GetManifest(ctx context.Context, ref string) ([]byte, string, error) {
	path := "/manifests/" + url.PathEscape(ref)
	resp, err := c.doRegistry(ctx, http.MethodGet, path, map[string]string{
		"Accept": strings.Join([]string{ManifestMediaType, BindingMediaType, "application/vnd.oci.image.index.v1+json", "application/vnd.docker.distribution.manifest.v2+json"}, ","),
	}, nil)
	if err != nil {
		return nil, "", err
	}
	defer func() { _, _ = io.Copy(io.Discard, resp.Body); _ = resp.Body.Close() }()
	if resp.StatusCode == http.StatusNotFound {
		return nil, "", fmt.Errorf("%w: manifest %s", ErrNotFound, ref)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, "", fmt.Errorf("snapshotregistry: manifest get %s returned %s", ref, resp.Status)
	}
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, "", fmt.Errorf("snapshotregistry: read manifest: %w", err)
	}
	return body, resp.Header.Get("Content-Type"), nil
}

// ListTags returns every tag on the package, following Link pagination.
func (c *GHCR) ListTags(ctx context.Context) ([]string, error) {
	var tags []string
	page := 1
	for {
		resp, err := c.doRegistry(ctx, http.MethodGet, fmt.Sprintf("/tags/list?n=1000&page=%d", page), nil, nil)
		if err != nil {
			return nil, err
		}
		body, readErr := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if readErr != nil {
			return nil, fmt.Errorf("snapshotregistry: read tags: %w", readErr)
		}
		if resp.StatusCode == http.StatusNotFound {
			return nil, nil // empty package
		}
		if resp.StatusCode != http.StatusOK {
			return nil, fmt.Errorf("snapshotregistry: tags list returned %s", resp.Status)
		}
		var payload struct {
			Tags []string `json:"tags"`
		}
		if err := json.Unmarshal(body, &payload); err != nil {
			return nil, fmt.Errorf("snapshotregistry: parse tags: %w", err)
		}
		tags = append(tags, payload.Tags...)
		if resp.Header.Get("Link") == "" || len(payload.Tags) == 0 {
			return tags, nil
		}
		page++
		if page > 100 { // hard bound: a package cannot legitimately exceed 100k tags
			return tags, nil
		}
	}
}

// doREST performs a GitHub REST packages request with bearer auth.
func (c *GHCR) doREST(ctx context.Context, method, path string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, c.apiBase+path, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("snapshotregistry: REST %s %s: %w", method, path, err)
	}
	return resp, nil
}

// ListVersions returns every package version (tagged and untagged), the
// retention basis. Pagination is bounded and follows Link headers.
func (c *GHCR) ListVersions(ctx context.Context) ([]Version, error) {
	var out []Version
	page := 1
	for {
		path := c.RESTPath(fmt.Sprintf("versions?page=%d&per_page=100", page))
		resp, err := c.doREST(ctx, http.MethodGet, path)
		if err != nil {
			return nil, err
		}
		body, readErr := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if readErr != nil {
			return nil, fmt.Errorf("snapshotregistry: read versions: %w", readErr)
		}
		if resp.StatusCode == http.StatusNotFound {
			return nil, nil // package not created yet
		}
		if resp.StatusCode != http.StatusOK {
			return nil, fmt.Errorf("snapshotregistry: versions list returned %s", resp.Status)
		}
		var payload []struct {
			ID        int64  `json:"id"`
			Name      string `json:"name"`
			CreatedAt string `json:"created_at"`
			UpdatedAt string `json:"updated_at"`
			Metadata  struct {
				Container struct {
					Tags []string `json:"tags"`
				} `json:"container"`
			} `json:"metadata"`
		}
		if err := json.Unmarshal(body, &payload); err != nil {
			return nil, fmt.Errorf("snapshotregistry: parse versions: %w", err)
		}
		for _, v := range payload {
			item := Version{ID: v.ID, Name: v.Name, Tags: append([]string(nil), v.Metadata.Container.Tags...)}
			item.CreatedAt = parseRESTTime(v.CreatedAt)
			item.UpdatedAt = parseRESTTime(v.UpdatedAt)
			out = append(out, item)
		}
		if resp.Header.Get("Link") == "" || len(payload) < 100 {
			return out, nil
		}
		page++
		if page > 100 { // hard bound: 10k versions far exceeds the 14-day window
			return out, nil
		}
	}
}

// DeleteVersion deletes one package version (manifest + tags). Shared blobs
// are reclaimed by GHCR's asynchronous GC; the caller verifies visibility.
func (c *GHCR) DeleteVersion(ctx context.Context, id int64) error {
	path := c.RESTPath(fmt.Sprintf("versions/%d", id))
	resp, err := c.doREST(ctx, http.MethodDelete, path)
	if err != nil {
		return err
	}
	defer func() { _, _ = io.Copy(io.Discard, resp.Body); _ = resp.Body.Close() }()
	switch resp.StatusCode {
	case http.StatusNoContent, http.StatusOK:
		return nil
	case http.StatusNotFound:
		return fmt.Errorf("%w: version %d", ErrNotFound, id)
	case http.StatusForbidden:
		return fmt.Errorf("snapshotregistry: delete version %d forbidden: the token needs packages admin on this package (classic PAT with delete:packages, or a repo-linked GITHUB_TOKEN with admin permission)", id)
	default:
		return fmt.Errorf("snapshotregistry: delete version %d returned %s", id, resp.Status)
	}
}

func parseRESTTime(value string) time.Time {
	for _, layout := range []string{time.RFC3339, "2006-01-02T15:04:05Z"} {
		if t, err := time.Parse(layout, value); err == nil {
			return t.UTC()
		}
	}
	return time.Time{}
}

// registryErrorDetail summarizes an OCI registry error body
// ({"errors":[{"code","message"}]}) so a refused request says why (a missing
// scope, a package permission) instead of only its status. It reads a
// bounded prefix, keeps only the codes and messages, and never echoes the
// request's credentials (they are not part of a registry error body).
func registryErrorDetail(body io.Reader) string {
	var parsed struct {
		Errors []struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"errors"`
	}
	data, err := io.ReadAll(io.LimitReader(body, 4096))
	if err != nil || json.Unmarshal(data, &parsed) != nil || len(parsed.Errors) == 0 {
		return ""
	}
	parts := make([]string, 0, len(parsed.Errors))
	for _, e := range parsed.Errors {
		msg := strings.TrimSpace(e.Code + ": " + e.Message)
		if len(msg) > 200 {
			msg = msg[:200]
		}
		parts = append(parts, msg)
	}
	return " (" + strings.Join(parts, "; ") + ")"
}
