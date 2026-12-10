package snapshotregistry

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// registrySim emulates the two GHCR surfaces offline: the Docker Registry V2
// API (blobs, manifests, tags, 401 challenge) and the GitHub REST packages
// API (versions list/delete). It is the protocol-level counterpart of the
// in-memory fake used by the publisher/retention tests.
type registrySim struct {
	mu         sync.Mutex
	blobs      map[string][]byte
	manifests  map[string][]byte // digest -> bytes
	tagToDiges map[string]string
	versions   []Version
	nextID     int64
	token      string
	tokenGen   int
	// rotateTokenOnUse makes each registry request invalidate the bearer,
	// exercising the client's 401 -> refresh -> retry path.
	rotateTokenOnUse bool
	basicAuthUser    string
	basicAuthPass    string
	seenAuth         []string
	deleteStatus     int
}

func newRegistrySim() *registrySim {
	return &registrySim{
		blobs:      map[string][]byte{},
		manifests:  map[string][]byte{},
		tagToDiges: map[string]string{},
		nextID:     1,
		token:      "tok-1",
		tokenGen:   1,
	}
}

func (s *registrySim) handler(t *testing.T) http.Handler {
	t.Helper()
	mux := http.NewServeMux()
	prefix := "/v2/huddlescope/site-snapshot"

	mux.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) {
		user, pass, ok := r.BasicAuth()
		if !ok || user != s.basicAuthUser || pass != s.basicAuthPass {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		if r.URL.Query().Get("scope") == "" || !strings.Contains(r.URL.Query().Get("scope"), "repository:huddlescope/site-snapshot") {
			http.Error(w, "bad scope", http.StatusBadRequest)
			return
		}
		s.mu.Lock()
		s.tokenGen++
		token := "tok-" + itoa(s.tokenGen)
		s.token = token
		s.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{"token": token})
	})

	requireBearer := func(r *http.Request) bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.seenAuth = append(s.seenAuth, r.Header.Get("Authorization"))
		got := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		ok := got == s.token
		if ok && s.rotateTokenOnUse {
			// Invalidate the bearer after a successful use, forcing the
			// client's 401 -> refresh -> retry path on the next call.
			s.tokenGen++
			s.token = "tok-" + itoa(s.tokenGen) + "-" + itoa(int(time.Now().UnixNano()%100000))
		}
		return ok
	}

	mux.HandleFunc(prefix+"/blobs/uploads/", func(w http.ResponseWriter, r *http.Request) {
		if !requireBearer(r) {
			w.Header().Set("WWW-Authenticate", `Bearer realm="http://`+r.Host+`/token",service="test"`)
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		body := make([]byte, r.ContentLength)
		_, _ = r.Body.Read(body)
		sum := sha256.Sum256(body)
		digest := "sha256:" + hex.EncodeToString(sum[:])
		if want := r.URL.Query().Get("digest"); want != "" && want != digest {
			http.Error(w, "digest mismatch", http.StatusBadRequest)
			return
		}
		s.mu.Lock()
		s.blobs[digest] = append([]byte(nil), body...)
		s.mu.Unlock()
		w.WriteHeader(http.StatusCreated)
	})

	mux.HandleFunc(prefix+"/blobs/", func(w http.ResponseWriter, r *http.Request) {
		if !requireBearer(r) {
			w.Header().Set("WWW-Authenticate", `Bearer realm="http://`+r.Host+`/token",service="test"`)
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		digest := strings.TrimPrefix(r.URL.Path, prefix+"/blobs/")
		s.mu.Lock()
		data, ok := s.blobs[digest]
		s.mu.Unlock()
		if !ok {
			http.Error(w, "not found", http.StatusNotFound)
			return
		}
		if r.Method == http.MethodHead {
			w.Header().Set("Content-Length", strconv.Itoa(len(data)))
			w.WriteHeader(http.StatusOK)
			return
		}
		_, _ = w.Write(data)
	})

	mux.HandleFunc(prefix+"/manifests/", func(w http.ResponseWriter, r *http.Request) {
		if !requireBearer(r) {
			w.Header().Set("WWW-Authenticate", `Bearer realm="http://`+r.Host+`/token",service="test"`)
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		ref := strings.TrimPrefix(r.URL.Path, prefix+"/manifests/")
		s.mu.Lock()
		if r.Method == http.MethodPut {
			body := make([]byte, r.ContentLength)
			_, _ = r.Body.Read(body)
			sum := sha256.Sum256(body)
			digest := "sha256:" + hex.EncodeToString(sum[:])
			s.manifests[digest] = append([]byte(nil), body...)
			s.tagToDiges[ref] = digest
			found := false
			for i := range s.versions {
				if s.versions[i].Name == digest {
					s.versions[i].Tags = appendUnique(s.versions[i].Tags, ref)
					found = true
				}
			}
			if !found {
				s.versions = append(s.versions, Version{ID: s.nextID, Name: digest, CreatedAt: time.Now(), UpdatedAt: time.Now(), Tags: []string{ref}})
				s.nextID++
			}
			s.mu.Unlock()
			w.Header().Set("Docker-Content-Digest", digest)
			w.WriteHeader(http.StatusCreated)
			return
		}
		// GET
		if digest, ok := s.tagToDiges[ref]; ok {
			ref = digest
		}
		data, ok := s.manifests[ref]
		s.mu.Unlock()
		if !ok {
			http.Error(w, "not found", http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", ManifestMediaType)
		w.Header().Set("Docker-Content-Digest", ManifestDigest(data))
		_, _ = w.Write(data)
	})

	mux.HandleFunc(prefix+"/tags/list", func(w http.ResponseWriter, r *http.Request) {
		if !requireBearer(r) {
			w.Header().Set("WWW-Authenticate", `Bearer realm="http://`+r.Host+`/token",service="test"`)
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		s.mu.Lock()
		var tags []string
		for tag := range s.tagToDiges {
			tags = append(tags, tag)
		}
		s.mu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]any{"tags": tags})
	})

	// GitHub REST packages API (org-scoped).
	restBase := "/orgs/huddlescope/packages/container/site-snapshot"
	mux.HandleFunc(restBase+"/versions", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer rest-token" {
			http.Error(w, "bad token", http.StatusUnauthorized)
			return
		}
		s.mu.Lock()
		out := make([]map[string]any, 0, len(s.versions))
		for _, v := range s.versions {
			out = append(out, map[string]any{
				"id":         v.ID,
				"name":       v.Name,
				"created_at": v.CreatedAt.Format(time.RFC3339),
				"updated_at": v.UpdatedAt.Format(time.RFC3339),
				"metadata":   map[string]any{"container": map[string]any{"tags": v.Tags}},
			})
		}
		s.mu.Unlock()
		_ = json.NewEncoder(w).Encode(out)
	})
	mux.HandleFunc(restBase+"/versions/", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer rest-token" {
			http.Error(w, "bad token", http.StatusUnauthorized)
			return
		}
		idStr := strings.TrimPrefix(r.URL.Path, restBase+"/versions/")
		s.mu.Lock()
		idx := -1
		for i, v := range s.versions {
			if strconv.FormatInt(v.ID, 10) == idStr {
				idx = i
			}
		}
		if idx == -1 {
			s.mu.Unlock()
			http.Error(w, "not found", http.StatusNotFound)
			return
		}
		status := s.deleteStatus
		if status == 0 {
			status = http.StatusNoContent
		}
		if status == http.StatusNoContent {
			s.versions = append(s.versions[:idx], s.versions[idx+1:]...)
		}
		s.mu.Unlock()
		w.WriteHeader(status)
	})

	return mux
}

func itoa(n int) string { return strconv.Itoa(n) }

// newTestGHCR builds a client pointed at the simulator.
func newTestGHCR(t *testing.T, sim *registrySim) (*GHCR, *httptest.Server) {
	t.Helper()
	server := httptest.NewServer(sim.handler(t))
	u, err := url.Parse(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	host := u.Hostname()
	if u.Port() != "" {
		host = u.Host
	}
	c := &GHCR{
		scheme:  "http",
		host:    host,
		name:    "huddlescope/site-snapshot",
		user:    "huddlescope-bot",
		token:   "rest-token",
		http:    server.Client(),
		apiBase: server.URL,
	}
	sim.basicAuthUser = "huddlescope-bot"
	sim.basicAuthPass = "rest-token"
	return c, server
}

func TestGHCRProtocolRoundTrip(t *testing.T) {
	sim := newRegistrySim()
	c, server := newTestGHCR(t, sim)
	defer server.Close()
	ctx := context.Background()

	payload := []byte("snapshot-artifact-bytes")
	digest, err := c.PushBlob(ctx, payload)
	if err != nil {
		t.Fatalf("PushBlob: %v", err)
	}
	want := "sha256:" + func() string { s := sha256.Sum256(payload); return hex.EncodeToString(s[:]) }()
	if digest != want {
		t.Fatalf("digest = %s, want %s", digest, want)
	}
	// Idempotent re-push.
	again, err := c.PushBlob(ctx, payload)
	if err != nil || again != digest {
		t.Fatalf("re-push = %s, %v", again, err)
	}

	ok, err := c.HasBlob(ctx, digest)
	if err != nil || !ok {
		t.Fatalf("HasBlob = %v, %v", ok, err)
	}
	missing, err := c.HasBlob(ctx, "sha256:deadbeef")
	if err != nil || missing {
		t.Fatalf("HasBlob(missing) = %v, %v", missing, err)
	}

	got, err := c.GetBlob(ctx, digest)
	if err != nil || string(got) != string(payload) {
		t.Fatalf("GetBlob = %q, %v", got, err)
	}
	if _, err := c.GetBlob(ctx, "sha256:deadbeef"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("GetBlob(missing) err = %v, want ErrNotFound", err)
	}

	producer := testProducer(testNow, testNow.Add(336*time.Hour), "rev-1")
	manifest, err := BuildManifest(producer, digest)
	if err != nil {
		t.Fatal(err)
	}
	md, err := c.PutManifest(ctx, "g-rev-1", manifest, ManifestMediaType)
	if err != nil {
		t.Fatalf("PutManifest: %v", err)
	}
	if md != ManifestDigest(manifest) {
		t.Fatalf("PutManifest digest = %s, want %s", md, ManifestDigest(manifest))
	}
	data, mt, err := c.GetManifest(ctx, "g-rev-1")
	if err != nil || string(data) != string(manifest) || mt != ManifestMediaType {
		t.Fatalf("GetManifest = %q, %q, %v", data, mt, err)
	}
	if _, _, err := c.GetManifest(ctx, "nope"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("GetManifest(missing) err = %v", err)
	}

	tags, err := c.ListTags(ctx)
	if err != nil || len(tags) != 1 || tags[0] != "g-rev-1" {
		t.Fatalf("ListTags = %v, %v", tags, err)
	}

	versions, err := c.ListVersions(ctx)
	if err != nil || len(versions) != 1 {
		t.Fatalf("ListVersions = %+v, %v", versions, err)
	}
	v := versions[0]
	if v.ID != 1 || v.Name != ManifestDigest(manifest) || len(v.Tags) != 1 || v.CreatedAt.IsZero() {
		t.Fatalf("version = %+v", v)
	}

	if err := c.DeleteVersion(ctx, 1); err != nil {
		t.Fatalf("DeleteVersion: %v", err)
	}
	if err := c.DeleteVersion(ctx, 1); !errors.Is(err, ErrNotFound) {
		t.Fatalf("DeleteVersion(missing) err = %v, want ErrNotFound", err)
	}
	sim.mu.Lock()
	sim.deleteStatus = http.StatusForbidden
	sim.mu.Unlock()
	// Recreate a version so the 403 path has a target id that exists check
	// does not matter: the client must surface the forbidden message.
	if _, err := c.PutManifest(ctx, "g-rev-1", manifest, ManifestMediaType); err != nil {
		t.Fatal(err)
	}
	err = c.DeleteVersion(ctx, 2)
	if err == nil || !strings.Contains(err.Error(), "forbidden") {
		t.Fatalf("DeleteVersion(403) err = %v, want forbidden message", err)
	}
}

func TestGHCRAuthChallengeRefresh(t *testing.T) {
	sim := newRegistrySim()
	sim.rotateTokenOnUse = true // every registry call invalidates the bearer
	c, server := newTestGHCR(t, sim)
	defer server.Close()

	// The 401 retry path: first call lands with a stale bearer (the sim's
	// token changes on every /token fetch), the client must refresh and
	// retry within the same call.
	payload := []byte("x")
	for i := 0; i < 3; i++ {
		if _, err := c.PushBlob(context.Background(), payload); err != nil {
			t.Fatalf("push %d: %v", i, err)
		}
	}
}

func TestGHCRTokenEndpointEnforcesScopes(t *testing.T) {
	sim := newRegistrySim()
	c, server := newTestGHCR(t, sim)
	defer server.Close()
	// The simulator rejects token requests whose scope lacks the repository;
	// the client must therefore always ask for pull,push on this package.
	if _, err := c.bearerToken(context.Background()); err != nil {
		t.Fatalf("bearerToken: %v", err)
	}
}

func TestParseRepoRef(t *testing.T) {
	cases := []struct {
		in      string
		host    string
		name    string
		wantErr bool
	}{
		{in: "ghcr.io/huddlescope/site-snapshot", host: "ghcr.io", name: "huddlescope/site-snapshot"},
		{in: "huddlescope/site-snapshot", host: "ghcr.io", name: "huddlescope/site-snapshot"},
		{in: "https://ghcr.io/huddlescope/site-snapshot", host: "ghcr.io", name: "huddlescope/site-snapshot"},
		{in: "docker://ghcr.io/huddlescope/site-snapshot", host: "ghcr.io", name: "huddlescope/site-snapshot"},
		{in: "huddlescope/Site-Snapshot", wantErr: true}, // GHCR names are lowercase
		{in: "site-snapshot", wantErr: true},             // no namespace
		{in: "", wantErr: true},
	}
	for _, tc := range cases {
		host, name, err := parseRepoRef(tc.in)
		if tc.wantErr {
			if err == nil {
				t.Errorf("parseRepoRef(%q): want error", tc.in)
			}
			continue
		}
		if err != nil || host != tc.host || name != tc.name {
			t.Errorf("parseRepoRef(%q) = %q, %q, %v; want %q, %q", tc.in, host, name, err, tc.host, tc.name)
		}
	}
}

func TestNewGHCRValidation(t *testing.T) {
	if _, err := NewGHCR(DefaultRepo, "", "tok"); err == nil {
		t.Fatal("missing user must fail")
	}
	if _, err := NewGHCR(DefaultRepo, "u", ""); err == nil {
		t.Fatal("missing token must fail")
	}
	if _, err := NewGHCR("not-a-ref", "u", "tok"); err == nil {
		t.Fatal("bad reference must fail")
	}
	c, err := NewGHCR(DefaultRepo, "u", "tok")
	if err != nil {
		t.Fatal(err)
	}
	if c.host != "ghcr.io" || c.name != "huddlescope/site-snapshot" {
		t.Fatalf("client = %+v", c)
	}
}

// A refused token exchange reports what GHCR said (its error code and
// message) so an operator can tell a missing scope from a package
// permission, and never echoes the credentials (publish-site run
// 48583967559 only said "403 Forbidden").
func TestBearerTokenErrorCarriesRegistryReason(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"errors":[{"code":"DENIED","message":"permission_denied: write_package"}]}`))
	}))
	defer server.Close()
	u, _ := url.Parse(server.URL)
	c := &GHCR{scheme: "http", host: u.Host, name: "huddlescope/site-snapshot", user: "someone", token: "s3cr3t-pat", http: server.Client()}

	_, err := c.bearerToken(context.Background())
	if err == nil {
		t.Fatal("refused token exchange returned no error")
	}
	msg := err.Error()
	for _, want := range []string{"403", "DENIED", "permission_denied: write_package", "huddlescope/site-snapshot"} {
		if !strings.Contains(msg, want) {
			t.Errorf("error %q lacks %q", msg, want)
		}
	}
	if strings.Contains(msg, "s3cr3t-pat") {
		t.Fatalf("error leaks the token: %q", msg)
	}
}
