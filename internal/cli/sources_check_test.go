package cli

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/HuddleScope/huddlescope.github.io/internal/config"
	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
)

// Issue #329 (RSS-ACCESS-04): `ingest sources check`. Every server is a
// local httptest fixture; nothing reaches the network.

var checkNow = time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)

func checkFeed() string {
	return `<?xml version="1.0"?><rss version="2.0"><channel><title>t</title>` +
		`<item><title>Bills re-sign their kicker</title><link>https://example.com/1</link>` +
		`<pubDate>` + checkNow.Add(-2*time.Hour).Format(time.RFC1123Z) + `</pubDate></item></channel></rss>`
}

type checkServer struct {
	*httptest.Server
	hits atomic.Int32
}

func newCheckServer(t *testing.T, h http.HandlerFunc) *checkServer {
	t.Helper()
	cs := &checkServer{}
	cs.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cs.hits.Add(1)
		h(w, r)
	}))
	t.Cleanup(cs.Close)
	return cs
}

func checkDeps(cfg config.Config, repo domain.IngestRunRepository) *Deps {
	d := depsWithRuns(cfg, repo, checkNow)
	return d
}

func runCheck(t *testing.T, d *Deps, cooldownFile string, args ...string) (sourceCheckJSON, int, string) {
	t.Helper()
	full := append([]string{"sources", "check", "--output", "json", "--cooldown-file", cooldownFile}, args...)
	stdout, _, err := execIngest(t, d, full...)
	code := 0
	if err != nil {
		var ee *ExitError
		if !errors.As(err, &ee) {
			t.Fatalf("error is not an ExitError: %v", err)
		}
		code = ee.Code
	}
	var out sourceCheckJSON
	if strings.TrimSpace(stdout) != "" {
		if jerr := json.Unmarshal([]byte(stdout), &out); jerr != nil {
			t.Fatalf("invalid JSON: %v\n%s", jerr, stdout)
		}
		if out.ExitCode != code {
			t.Errorf("exit_code %d in JSON, process exit %d", out.ExitCode, code)
		}
	}
	return out, code, stdout
}

func memoryCfg(sources ...config.Source) config.Config {
	return config.Config{StorageBackend: "memory", Sources: sources}
}

func TestSourcesCheck_HealthyFeedReport(t *testing.T) {
	srv := newCheckServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/rss+xml")
		w.Header().Set("Set-Cookie", "session=topsecret")
		_, _ = w.Write([]byte(checkFeed()))
	})
	cfg := memoryCfg(config.Source{ID: "espn-nfl", URL: srv.URL + "/rss?api_key=s3cr3t", Enabled: true})
	out, code, raw := runCheck(t, checkDeps(cfg, nil), filepath.Join(t.TempDir(), "cd.json"), "--source", "espn-nfl")

	if code != checkExitOK {
		t.Fatalf("exit %d, want 0: %s", code, raw)
	}
	if !out.RequestSent || out.HTTPStatus != 200 || out.Reason != "valid_feed" || out.Verdict != "healthy" ||
		out.ItemCount != 1 || out.Freshness != "fresh" || out.ProfileID != "builtin" || out.NewestEntryAt == nil {
		t.Errorf("unexpected report: %+v", out)
	}
	if !strings.Contains(out.RequestedURL, "api_key=REDACTED") || !strings.Contains(out.FinalURL, "api_key=REDACTED") {
		t.Errorf("URLs not redacted: %s / %s", out.RequestedURL, out.FinalURL)
	}
	for _, secret := range []string{"s3cr3t", "topsecret", "<rss"} {
		if strings.Contains(raw, secret) {
			t.Errorf("output leaks %q:\n%s", secret, raw)
		}
	}
	if srv.hits.Load() != 1 {
		t.Errorf("hits = %d, want exactly one request", srv.hits.Load())
	}
}

func TestSourcesCheck_UsageErrors(t *testing.T) {
	srv := newCheckServer(t, func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte(checkFeed())) })
	cfg := memoryCfg(config.Source{ID: "off", URL: srv.URL, Enabled: false})
	file := filepath.Join(t.TempDir(), "cd.json")

	for name, args := range map[string][]string{
		"unknown source":   {"--source", "nope"},
		"missing source":   {},
		"disabled source":  {"--source", "off"},
		"record on memory": {"--source", "off", "--include-disabled", "--record"},
		"bad output":       {"--source", "off", "--output", "yaml"},
	} {
		t.Run(name, func(t *testing.T) {
			if _, code, _ := runCheck(t, checkDeps(cfg, nil), file, args...); code != checkExitUsage {
				t.Errorf("exit %d, want %d", code, checkExitUsage)
			}
		})
	}
	if srv.hits.Load() != 0 {
		t.Fatalf("usage errors must not send requests (%d)", srv.hits.Load())
	}

	out, code, _ := runCheck(t, checkDeps(cfg, nil), file, "--source", "off", "--include-disabled")
	if code != checkExitOK || out.Enabled || !out.RequestSent {
		t.Fatalf("explicitly selected disabled source must be checked: exit %d %+v", code, out)
	}
}

// TestSourcesCheck_RetryAfterCooldownAcrossInvocations: a 429 with a
// Retry-After starts a host-wide cooldown; repeated checks of the source,
// or of another source on the host, send nothing until it expires.
func TestSourcesCheck_RetryAfterCooldownAcrossInvocations(t *testing.T) {
	for name, retryAfter := range map[string]string{
		"seconds":   "120",
		"HTTP date": checkNow.Add(2 * time.Minute).Format(http.TimeFormat),
	} {
		t.Run(name, func(t *testing.T) {
			srv := newCheckServer(t, func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Retry-After", retryAfter)
				w.WriteHeader(http.StatusTooManyRequests)
			})
			cfg := memoryCfg(
				config.Source{ID: "a", URL: srv.URL + "/a", Enabled: true},
				config.Source{ID: "b", URL: srv.URL + "/b", Enabled: true},
			)
			file := filepath.Join(t.TempDir(), "cd.json")
			d := checkDeps(cfg, nil)

			out, code, _ := runCheck(t, d, file, "--source", "a")
			want := checkNow.Add(2 * time.Minute).Format(time.RFC3339)
			if code != checkExitFailed || out.Reason != "rate_limited" || out.RetryAfterAt == nil || *out.RetryAfterAt != want ||
				out.CooldownUntil == nil || *out.CooldownUntil != want || out.CooldownScope != "host" {
				t.Fatalf("first check: exit %d %+v", code, out)
			}
			for _, id := range []string{"a", "b", "a"} {
				out, code, _ = runCheck(t, d, file, "--source", id)
				if code != checkExitCooldown || out.RequestSent || out.Reason != "cooldown" {
					t.Fatalf("check %s during cooldown: exit %d %+v", id, code, out)
				}
			}
			if srv.hits.Load() != 1 {
				t.Fatalf("hits = %d; no request may be sent during the cooldown", srv.hits.Load())
			}

			// After the Retry-After instant the source may be checked again.
			d.Now = func() time.Time { return checkNow.Add(3 * time.Minute) }
			if _, code, _ = runCheck(t, d, file, "--source", "b"); code != checkExitFailed || srv.hits.Load() != 2 {
				t.Fatalf("after the cooldown: exit %d, hits %d", code, srv.hits.Load())
			}
		})
	}
}

func TestSourcesCheck_DenialStopsAndCoolsDownSource(t *testing.T) {
	tests := map[string]struct {
		status int
		body   string
		reason string
	}{
		"401":       {401, "", "auth_required"},
		"403":       {403, "Forbidden", "forbidden"},
		"challenge": {503, `<!DOCTYPE html><html><title>Just a moment...</title><div id="cf-challenge-running"></div></html>`, "bot_challenge"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			srv := newCheckServer(t, func(w http.ResponseWriter, r *http.Request) {
				if tt.body != "" {
					w.Header().Set("Content-Type", "text/html")
				}
				w.WriteHeader(tt.status)
				_, _ = w.Write([]byte(tt.body))
			})
			cfg := memoryCfg(config.Source{ID: "x", URL: srv.URL, Enabled: true})
			file := filepath.Join(t.TempDir(), "cd.json")
			d := checkDeps(cfg, nil)

			out, code, _ := runCheck(t, d, file, "--source", "x")
			if code != checkExitFailed || out.Reason != tt.reason || out.CooldownScope != "source" {
				t.Fatalf("exit %d %+v", code, out)
			}
			if _, code, _ = runCheck(t, d, file, "--source", "x"); code != checkExitCooldown {
				t.Fatalf("repeat after a denial: exit %d, want cooldown", code)
			}
			if srv.hits.Load() != 1 {
				t.Fatalf("denials must not be retried (%d hits)", srv.hits.Load())
			}
		})
	}
}

func TestSourcesCheck_TransientFailureNoCooldown(t *testing.T) {
	srv := newCheckServer(t, func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusBadGateway) })
	cfg := memoryCfg(config.Source{ID: "x", URL: srv.URL, Enabled: true})
	file := filepath.Join(t.TempDir(), "cd.json")
	out, code, _ := runCheck(t, checkDeps(cfg, nil), file, "--source", "x")
	if code != checkExitFailed || out.Reason != "unavailable" || out.CooldownUntil != nil {
		t.Fatalf("exit %d %+v", code, out)
	}
	if srv.hits.Load() != 1 {
		t.Fatalf("a diagnostic sends one request, no retries (%d)", srv.hits.Load())
	}
}

func TestSourcesCheck_CorruptCooldownFileSendsNothing(t *testing.T) {
	srv := newCheckServer(t, func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte(checkFeed())) })
	cfg := memoryCfg(config.Source{ID: "x", URL: srv.URL, Enabled: true})
	file := filepath.Join(t.TempDir(), "cd.json")
	if err := os.WriteFile(file, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, code, _ := runCheck(t, checkDeps(cfg, nil), file, "--source", "x"); code != checkExitStateFailed {
		t.Fatalf("exit %d, want %d", code, checkExitStateFailed)
	}
	if srv.hits.Load() != 0 {
		t.Fatal("no request may be sent when the cooldown state is unreadable")
	}
}

// recordingHealthRepo captures saved source health.
type recordingHealthRepo struct {
	healthRunRepo
	saved []domain.SourceHealthState
}

func (r *recordingHealthRepo) SaveSourceHealth(_ context.Context, s []domain.SourceHealthState) error {
	r.saved = append(r.saved, s...)
	return nil
}

func TestSourcesCheck_SharedHealthCooldownAndRecording(t *testing.T) {
	srv := newCheckServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Retry-After", "600")
		w.WriteHeader(http.StatusTooManyRequests)
	})
	cfg := config.Config{StorageBackend: "sqlite-file", Sources: []config.Source{{ID: "x", URL: srv.URL, Enabled: true}}}
	file := filepath.Join(t.TempDir(), "cd.json")

	// Ingestion recorded a cooldown: the diagnostic respects it.
	until := checkNow.Add(time.Hour)
	repo := &recordingHealthRepo{healthRunRepo: healthRunRepo{states: map[string]domain.SourceHealthState{
		"x": {SourceID: "x", BackoffUntil: &until, LastReason: domain.ReasonRateLimited},
	}}}
	out, code, _ := runCheck(t, checkDeps(cfg, repo), file, "--source", "x", "--record")
	if code != checkExitCooldown || out.CooldownScope != "health" || out.RequestSent || len(repo.saved) != 0 {
		t.Fatalf("exit %d %+v saved=%v", code, out, repo.saved)
	}

	// Without a cooldown, a read-only check writes nothing to the database.
	repo = &recordingHealthRepo{}
	if _, code, _ = runCheck(t, checkDeps(cfg, repo), file, "--source", "x"); code != checkExitFailed || len(repo.saved) != 0 {
		t.Fatalf("read-only check: exit %d saved=%v", code, repo.saved)
	}

	// --record folds the result into source health, Retry-After included.
	repo = &recordingHealthRepo{}
	file2 := filepath.Join(t.TempDir(), "cd.json")
	out, code, _ = runCheck(t, checkDeps(cfg, repo), file2, "--source", "x", "--record")
	if code != checkExitFailed || !out.Recorded || len(repo.saved) != 1 {
		t.Fatalf("record: exit %d %+v saved=%v", code, out, repo.saved)
	}
	st := repo.saved[0]
	if st.LastReason != domain.ReasonRateLimited || st.ConsecutiveFailures != 1 || st.BackoffUntil == nil ||
		!st.BackoffUntil.Equal(checkNow.Add(10*time.Minute)) {
		t.Fatalf("recorded state: %+v", st)
	}

	// An unreadable database fails closed: no request.
	hits := srv.hits.Load()
	repo = &recordingHealthRepo{healthRunRepo: healthRunRepo{loadErr: errors.New("db down")}}
	if _, code, _ = runCheck(t, checkDeps(cfg, repo), filepath.Join(t.TempDir(), "cd.json"), "--source", "x"); code != checkExitStateFailed {
		t.Fatalf("exit %d, want %d", code, checkExitStateFailed)
	}
	if srv.hits.Load() != hits {
		t.Fatal("no request may be sent when source health cannot be read")
	}
}

func TestSourcesCheck_TextOutput(t *testing.T) {
	srv := newCheckServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/rss+xml")
		_, _ = w.Write([]byte(checkFeed()))
	})
	cfg := memoryCfg(config.Source{ID: "x", URL: srv.URL, Enabled: true})
	stdout, _, err := execIngest(t, checkDeps(cfg, nil), "sources", "check", "--source", "x",
		"--cooldown-file", filepath.Join(t.TempDir(), "cd.json"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"source", "http status", "200", "reason", "valid_feed", "profile", "builtin", "exit code"} {
		if !strings.Contains(stdout, want) {
			t.Errorf("text output lacks %q:\n%s", want, stdout)
		}
	}
}

func TestIngestSources_ReportsReason(t *testing.T) {
	ago := checkNow.Add(-time.Hour)
	repo := &healthRunRepo{states: map[string]domain.SourceHealthState{
		"down": {SourceID: "down", LastAttemptAt: &ago, ConsecutiveFailures: 1, Recent: "f", LastReason: domain.ReasonForbidden},
	}}
	stdout, _, err := execIngest(t, checkDeps(sourcesHealthConfig(), repo), "sources", "--output", "json")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(stdout, `"reason": "forbidden"`) {
		t.Errorf("reason missing:\n%s", stdout)
	}
	stdout, _, err = execIngest(t, checkDeps(sourcesHealthConfig(), repo), "sources")
	if err != nil || !strings.Contains(stdout, "REASON") || !strings.Contains(stdout, "forbidden") {
		t.Errorf("text output: %v\n%s", err, stdout)
	}
}

// TestSourcesCheck_ImageCoverage (issue #320): the check reports article
// image coverage under the source's image policy, in JSON and text.
func TestSourcesCheck_ImageCoverage(t *testing.T) {
	feed := `<?xml version="1.0"?><rss version="2.0" xmlns:media="http://search.yahoo.com/mrss/"><channel><title>t</title>` +
		`<item><title>Bills re-sign their kicker</title><link>https://example.com/1</link>` +
		`<pubDate>` + checkNow.Add(-2*time.Hour).Format(time.RFC1123Z) + `</pubDate>` +
		`<media:content medium="image" url="https://img.example.com/1.jpg"/></item>` +
		`<item><title>Second story</title><link>https://example.com/2</link>` +
		`<enclosure url="https://cdn.example.com/2.mp3" type="audio/mpeg" length="1"/></item></channel></rss>`
	srv := newCheckServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/rss+xml")
		_, _ = w.Write([]byte(feed))
	})
	allowed := domain.ImagePolicy{Status: domain.ImagePolicyAllowed, Evidence: "terms", Attribution: "Photo: X",
		AllowedHosts: []string{"img.example.com"}}
	for _, tc := range []struct {
		policy   domain.ImagePolicy
		status   string
		eligible int
	}{
		{domain.ImagePolicy{}, "unknown", 0},
		{allowed, "allowed", 1},
	} {
		cfg := memoryCfg(config.Source{ID: "x", URL: srv.URL, Enabled: true, Images: tc.policy})
		out, code, raw := runCheck(t, checkDeps(cfg, nil), filepath.Join(t.TempDir(), "cd.json"), "--source", "x")
		if code != checkExitOK || out.Images == nil {
			t.Fatalf("exit %d, images %+v: %s", code, out.Images, raw)
		}
		img := out.Images
		if img.Policy != tc.status || img.Items != 2 || img.ItemsWithCandidates != 1 || img.Eligible != tc.eligible ||
			img.ByProvenance["media_content"] != 1 || img.Rejected["not_image"] != 1 {
			t.Errorf("%s: images = %+v", tc.status, img)
		}
	}

	cfg := memoryCfg(config.Source{ID: "x", URL: srv.URL, Enabled: true})
	stdout, _, err := execIngest(t, checkDeps(cfg, nil), "sources", "check", "--source", "x",
		"--cooldown-file", filepath.Join(t.TempDir(), "cd.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(stdout, "1/2 items with image metadata, 0 eligible (policy unknown)") ||
		!strings.Contains(stdout, "media_content 1") || !strings.Contains(stdout, "not_image 1") {
		t.Errorf("text output lacks the image coverage:\n%s", stdout)
	}
}

// runCheckAll runs `ingest sources check --all-disabled` and decodes the
// batch report.
func runCheckAll(t *testing.T, d *Deps, cooldownFile string) (sourcesCheckAllJSON, int, string) {
	t.Helper()
	stdout, _, err := execIngest(t, d, "sources", "check", "--all-disabled", "--output", "json", "--cooldown-file", cooldownFile)
	code := 0
	if err != nil {
		var ee *ExitError
		if !errors.As(err, &ee) {
			t.Fatalf("error is not an ExitError: %v", err)
		}
		code = ee.Code
	}
	var out sourcesCheckAllJSON
	if strings.TrimSpace(stdout) != "" {
		if jerr := json.Unmarshal([]byte(stdout), &out); jerr != nil {
			t.Fatalf("invalid JSON: %v\n%s", jerr, stdout)
		}
		if out.ExitCode != code {
			t.Errorf("exit_code %d in JSON, process exit %d", out.ExitCode, code)
		}
	}
	return out, code, stdout
}

// TestSourcesCheckAllDisabled: the batch probes every disabled source with
// one request each, keeps going after failures and skips sources in
// cooldown; enabled sources are never touched.
func TestSourcesCheckAllDisabled(t *testing.T) {
	healthy := newCheckServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/rss+xml")
		_, _ = w.Write([]byte(checkFeed()))
	})
	denied := newCheckServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
	})
	cfg := memoryCfg(
		config.Source{ID: "on", URL: healthy.URL + "/on", Enabled: true},
		config.Source{ID: "good", URL: healthy.URL + "/good", Enabled: false},
		config.Source{ID: "denied", URL: denied.URL, Enabled: false},
	)
	file := filepath.Join(t.TempDir(), "cd.json")

	out, code, raw := runCheckAll(t, checkDeps(cfg, nil), file)
	if code != checkExitFailed || out.Total != 2 || out.OK != 1 || out.Failed != 1 || out.SkippedCooldown != 0 {
		t.Fatalf("exit %d, report %+v: %s", code, out, raw)
	}
	if healthy.hits.Load() != 1 || denied.hits.Load() != 1 {
		t.Fatalf("hits: healthy %d, denied %d; want one request each, none for enabled sources",
			healthy.hits.Load(), denied.hits.Load())
	}

	// A second run sends nothing more: the denial started a source cooldown;
	// the healthy source is probed again because it carries no cooldown.
	out, code, _ = runCheckAll(t, checkDeps(cfg, nil), file)
	if code != checkExitFailed || out.OK != 1 || out.SkippedCooldown != 1 || out.Failed != 0 {
		t.Fatalf("second run: %+v", out)
	}
	if healthy.hits.Load() != 2 || denied.hits.Load() != 1 {
		t.Fatalf("cooldown must not resend the denied source (healthy %d, denied %d)",
			healthy.hits.Load(), denied.hits.Load())
	}
}

func TestSourcesCheckAllDisabled_Usage(t *testing.T) {
	srv := newCheckServer(t, func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte(checkFeed())) })
	cfg := memoryCfg(
		config.Source{ID: "on", URL: srv.URL, Enabled: true},
		config.Source{ID: "off", URL: srv.URL + "/off", Enabled: false},
	)
	file := filepath.Join(t.TempDir(), "cd.json")

	if _, code, _ := runCheck(t, checkDeps(cfg, nil), file, "--source", "off", "--all-disabled"); code != checkExitUsage {
		t.Errorf("--source with --all-disabled: exit %d, want %d", code, checkExitUsage)
	}
	if srv.hits.Load() != 0 {
		t.Fatalf("usage errors must not send requests (%d)", srv.hits.Load())
	}

	// No disabled sources: an empty, successful batch.
	onlyEnabled := memoryCfg(config.Source{ID: "on", URL: srv.URL, Enabled: true})
	out, code, _ := runCheckAll(t, checkDeps(onlyEnabled, nil), file)
	if code != checkExitOK || out.Total != 0 || len(out.Sources) != 0 {
		t.Fatalf("empty batch: exit %d %+v", code, out)
	}
}

func TestSourcesCheckAllDisabled_TextOutput(t *testing.T) {
	srv := newCheckServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/rss+xml")
		_, _ = w.Write([]byte(checkFeed()))
	})
	cfg := memoryCfg(config.Source{ID: "off", URL: srv.URL, Enabled: false})
	stdout, _, err := execIngest(t, checkDeps(cfg, nil), "sources", "check", "--all-disabled",
		"--cooldown-file", filepath.Join(t.TempDir(), "cd.json"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"SOURCE", "off", "valid_feed", "1 disabled source(s): 1 ok, 0 failed, 0 skipped"} {
		if !strings.Contains(stdout, want) {
			t.Errorf("text output lacks %q:\n%s", want, stdout)
		}
	}
}
