package domain

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

// Issue #329 (RSS-ACCESS-04): reason codes and Retry-After cooldowns in the
// persisted source health.

func TestSourceHealthApply_RetryAfterCooldownFromFirstFailure(t *testing.T) {
	p := DefaultSourceHealthPolicy() // policy backoff starts at 3 failures
	obs := sqObs("r1", sqT0, FetchOutcomeFailed)
	obs.Reason, obs.HTTPStatus, obs.RetryAt = ReasonRateLimited, 429, sqT0.Add(2*time.Hour)

	s := SourceHealthState{}.Apply(obs, p)
	if s.LastReason != ReasonRateLimited {
		t.Fatalf("LastReason = %q", s.LastReason)
	}
	if s.BackoffUntil == nil || !s.BackoffUntil.Equal(sqT0.Add(2*time.Hour)) {
		t.Fatalf("BackoffUntil = %v, want Retry-After instant", s.BackoffUntil)
	}
	if !s.InBackoff(sqT0.Add(time.Hour)) || s.InBackoff(sqT0.Add(3*time.Hour)) {
		t.Fatal("cooldown window wrong")
	}
	if d := DiagnoseSource(true, &s, p, sqT0.Add(time.Hour)); d != DiagnosisBackingOff {
		t.Fatalf("diagnosis = %s, want backing_off", d)
	}
}

func TestSourceHealthApply_RetryAfterWinsOverShorterPolicyBackoff(t *testing.T) {
	p := DefaultSourceHealthPolicy()
	p.BackoffAfter = 1 // 1h policy backoff on the first failure
	obs := sqObs("r1", sqT0, FetchOutcomeFailed)
	obs.RetryAt = sqT0.Add(5 * time.Hour)
	if s := (SourceHealthState{}).Apply(obs, p); !s.BackoffUntil.Equal(sqT0.Add(5 * time.Hour)) {
		t.Fatalf("BackoffUntil = %v, want the longer Retry-After", s.BackoffUntil)
	}
	obs.RetryAt = sqT0.Add(10 * time.Minute)
	if s := (SourceHealthState{}).Apply(obs, p); !s.BackoffUntil.Equal(sqT0.Add(time.Hour)) {
		t.Fatalf("BackoffUntil = %v, want the longer policy backoff", s.BackoffUntil)
	}
}

func TestSourceHealthApply_RetryAfterIsCapped(t *testing.T) {
	obs := sqObs("r1", sqT0, FetchOutcomeFailed)
	obs.RetryAt = sqT0.AddDate(1, 0, 0)
	s := SourceHealthState{}.Apply(obs, DefaultSourceHealthPolicy())
	if !s.BackoffUntil.Equal(sqT0.Add(MaxRetryAfter)) {
		t.Fatalf("BackoffUntil = %v, want capped at %s", s.BackoffUntil, MaxRetryAfter)
	}
}

func TestSourceHealthApply_SuccessClearsReasonAndCooldown(t *testing.T) {
	p := DefaultSourceHealthPolicy()
	obs := sqObs("r1", sqT0, FetchOutcomeFailed)
	obs.Reason, obs.RetryAt = ReasonRateLimited, sqT0.Add(time.Hour)
	s := SourceHealthState{}.Apply(obs, p)
	s = s.Apply(sqObs("r2", sqT0.Add(2*time.Hour), FetchOutcomeOK), p)
	if s.LastReason != "" || s.BackoffUntil != nil {
		t.Fatalf("success must clear reason and cooldown: %+v", s)
	}
}

func TestObservationFromSourceStatus_CarriesReasonAndRetryAt(t *testing.T) {
	retry := sqT0.Add(time.Hour)
	err := fmt.Errorf("source x: %w", &FeedAccessError{Reason: ReasonForbidden, HTTPStatus: 403, RetryAt: retry, Err: errors.New("HTTP 403")})
	obs := ObservationFromSourceStatus("r", SourceRunStatus{SourceID: "x", Errors: []error{err}, HTTPStatus: 403}, sqT0)
	if obs.Outcome != FetchOutcomeFailed || obs.Reason != ReasonForbidden || !obs.RetryAt.Equal(retry) {
		t.Fatalf("unexpected observation: %+v", obs)
	}
	plain := ObservationFromSourceStatus("r", SourceRunStatus{SourceID: "x", Errors: []error{errors.New("boom")}}, sqT0)
	if plain.Reason != "" || !plain.RetryAt.IsZero() {
		t.Fatalf("unclassified error must carry no reason: %+v", plain)
	}
}

// TestEnrichFeedHealth_ReasonDistinguishesFailures: the persisted reason
// keeps a rate limit, an invalid URL and an access denial apart from a
// quiet feed on the feed-health rows.
func TestEnrichFeedHealth_ReasonDistinguishesFailures(t *testing.T) {
	p := DefaultSourceHealthPolicy()
	fail := func(run string, reason FeedReason) SourceHealthState {
		obs := sqObs(run, sqT0, FetchOutcomeFailed)
		obs.Reason = reason
		return SourceHealthState{}.Apply(obs, p)
	}
	quietObs := sqObs("q", sqT0.Add(-30*24*time.Hour), FetchOutcomeOK)
	quietObs.NewItems = 1
	quiet := SourceHealthState{}.Apply(quietObs, p)
	quiet = quiet.Apply(sqObs("q2", sqT0, FetchOutcomeOK), p)

	states := map[string]SourceHealthState{
		"limited": fail("a", ReasonRateLimited),
		"badurl":  fail("b", ReasonInvalidURL),
		"denied":  fail("c", ReasonChallenge),
		"quiet":   quiet,
	}
	var sources []FeedSource
	for _, id := range []string{"limited", "badurl", "denied", "quiet"} {
		sources = append(sources, FeedSource{ID: id, URL: "https://example.com/" + id, Enabled: true})
	}
	fh := EnrichFeedHealth(FeedHealth{}, sources, states, nil, sqT0.Add(time.Minute))
	got := map[string]string{}
	for _, f := range fh.Sources {
		got[f.SourceID] = string(f.Diagnosis) + "/" + string(f.Reason)
	}
	want := map[string]string{
		"limited": "outage/rate_limited",
		"badurl":  "outage/invalid_url",
		"denied":  "outage/bot_challenge",
		"quiet":   "quiet/",
	}
	for id, w := range want {
		if got[id] != w {
			t.Errorf("%s: got %s, want %s", id, got[id], w)
		}
	}
}

func TestRedactURL(t *testing.T) {
	tests := map[string]string{
		"https://example.com/feed.xml":                      "https://example.com/feed.xml",
		"https://user:pw@example.com/feed":                  "https://example.com/feed",
		"https://example.com/rss?api_key=abc123&team=mia":   "https://example.com/rss?api_key=REDACTED&team=mia",
		"https://example.com/rss?token=t0k&x-signature=s1g": "https://example.com/rss?token=REDACTED&x-signature=REDACTED",
		"https://example.com/rss?ACCESS_TOKEN=a&team=nfl":   "https://example.com/rss?ACCESS_TOKEN=REDACTED&team=nfl",
		"https://example.com/rss?apiKey=a&x_sig=b&page=2":   "https://example.com/rss?apiKey=REDACTED&page=2&x_sig=REDACTED",
	}
	for in, want := range tests {
		if got := RedactURL(in); got != want {
			t.Errorf("RedactURL(%q) = %q, want %q", in, got, want)
		}
		if strings.Contains(RedactURL(in), "pw@") {
			t.Errorf("user info leaked: %s", RedactURL(in))
		}
	}
}

func TestFeedReason_IsAccessDenial(t *testing.T) {
	for _, r := range []FeedReason{ReasonChallenge, ReasonForbidden, ReasonAuthRequired, ReasonPaymentNeeded} {
		if !r.IsAccessDenial() {
			t.Errorf("%s should be a denial", r)
		}
	}
	for _, r := range []FeedReason{ReasonRateLimited, ReasonInvalidURL, ReasonUnavailable, ReasonEmpty} {
		if r.IsAccessDenial() {
			t.Errorf("%s should not be a denial", r)
		}
	}
}
