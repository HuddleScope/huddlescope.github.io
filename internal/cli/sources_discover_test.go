package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/HuddleScope/huddlescope.github.io/internal/config"
)

// Issue #538 (FEEDS-15): `ingest sources discover`. Every server is a
// local httptest fixture; nothing reaches the network.

// runDiscover executes `ingest sources discover` and decodes the JSON
// report, returning the process exit code.
func runDiscover(t *testing.T, d *Deps, args ...string) (discoverJSON, int, string) {
	t.Helper()
	full := append([]string{"sources", "discover", "--output", "json"}, args...)
	stdout, _, err := execIngest(t, d, full...)
	code := 0
	if err != nil {
		var ee *ExitError
		if !errors.As(err, &ee) {
			t.Fatalf("error is not an ExitError: %v", err)
		}
		code = ee.Code
	}
	var out discoverJSON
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

func discoverServer(t *testing.T, h http.HandlerFunc) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(h))
	t.Cleanup(srv.Close)
	return srv
}

func discoverDeps() *Deps {
	return depsWithRuns(memoryCfg(), nil, checkNow)
}

func TestSourcesDiscoverUsageErrors(t *testing.T) {
	d := discoverDeps()
	for name, args := range map[string][]string{
		"no target":            {},
		"empty domain":         {"--domain", "  "},
		"bad output":           {"--domain", "x.test", "--output", "yaml"},
		"concurrency too high": {"--domain", "x.test", "--concurrency", "9"},
		"negative host delay":  {"--domain", "x.test", "--host-delay", "-1s"},
		"all teams no teams":   {"--all-teams"},
	} {
		t.Run(name, func(t *testing.T) {
			if _, code, _ := runDiscover(t, d, args...); code != discoverExitUsage {
				t.Errorf("exit %d, want %d", code, discoverExitUsage)
			}
		})
	}
}

func TestSourcesDiscoverFootballFeedReport(t *testing.T) {
	srv := discoverServer(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/rss_feeds":
			w.Header().Set("Content-Type", "text/html")
			fmt.Fprint(w, `<html><body><a href="/rss?path=football">Football News</a>`+
				`<a href="/rss?path=basketball">Basketball</a></body></html>`)
		case "/rss_feeds.aspx":
			http.NotFound(w, r)
		default:
			http.NotFound(w, r)
		}
	})
	out, code, raw := runDiscover(t, discoverDeps(), "--domain", srv.URL, "--host-delay", "0s")
	if code != discoverExitOK {
		t.Fatalf("exit %d, want 0: %s", code, raw)
	}
	if out.Totals.Domains != 1 || out.Totals.FootballFeeds != 1 {
		t.Errorf("totals = %+v", out.Totals)
	}
	if len(out.Domains) != 1 || len(out.Domains[0].FootballFeeds()) != 1 {
		t.Fatalf("report = %+v", out.Domains)
	}
	if !strings.HasSuffix(out.Domains[0].FootballFeeds()[0].URL, "/rss?path=football") {
		t.Errorf("football feed = %s", out.Domains[0].FootballFeeds()[0].URL)
	}
}

func TestSourcesDiscoverRequestFailureExitCode(t *testing.T) {
	srv := discoverServer(t, func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "boom", http.StatusInternalServerError)
	})
	out, code, raw := runDiscover(t, discoverDeps(), "--domain", srv.URL, "--host-delay", "0s")
	if code != discoverExitFailed {
		t.Fatalf("exit %d, want %d: %s", code, discoverExitFailed, raw)
	}
	if out.ExitCode != discoverExitFailed || out.Totals.RequestErrors == 0 {
		t.Errorf("report = %+v", out)
	}
}

func TestSourcesDiscoverTextOutput(t *testing.T) {
	srv := discoverServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/rss_feeds" {
			w.Header().Set("Content-Type", "text/html")
			fmt.Fprint(w, `<html><body><a href="/rss?path=football">Football News</a></body></html>`)
			return
		}
		http.NotFound(w, r)
	})
	stdout, _, err := execIngest(t, discoverDeps(), "sources", "discover", "--domain", srv.URL, "--host-delay", "0s")
	if err != nil {
		t.Fatalf("exit unexpected: %v", err)
	}
	for _, want := range []string{"DOMAIN", "TEAM", "SPORT", "football", "/rss?path=football"} {
		if !strings.Contains(stdout, want) {
			t.Errorf("text output missing %q:\n%s", want, stdout)
		}
	}
}

// Issue #538 requires a fixed request budget: with a football feed found in
// the first index, the homepage is never requested.
func TestSourcesDiscoverRequestBudget(t *testing.T) {
	var paths []string
	srv := discoverServer(t, func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.Path)
		if r.URL.Path == "/rss_feeds" {
			w.Header().Set("Content-Type", "text/html")
			fmt.Fprint(w, `<html><body><a href="/rss?path=football">Football News</a></body></html>`)
			return
		}
		http.NotFound(w, r)
	})
	out, code, _ := runDiscover(t, discoverDeps(), "--domain", srv.URL, "--host-delay", "0s")
	if code != discoverExitOK {
		t.Fatalf("exit %d, want 0", code)
	}
	if len(paths) != 2 {
		t.Errorf("requests = %v, want exactly /rss_feeds and /rss_feeds.aspx", paths)
	}
	for _, p := range paths {
		if p == "/" {
			t.Errorf("homepage must not be probed after a football feed was found: %v", paths)
		}
	}
	if len(out.Domains[0].Requests) != 2 {
		t.Errorf("report requests = %d, want 2", len(out.Domains[0].Requests))
	}
}

var _ = config.Config{}