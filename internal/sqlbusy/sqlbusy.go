// Package sqlbusy classifies and retries the transient lock errors that
// SQLite — local (modernc) or the Turso gateway (libsql) — raises while
// several writers contend for one database (issue #651).
//
// The 2026-12-30 backup ingest failed with "SQLite error: database is
// locked" on a story insert, and the 2026-12-27 export failed with libSQL's
// "interactive transaction was rolled back because the stream was idle for
// too long; retry the transaction". Both are lock-contention errors that
// resolve on their own once the other writer finishes, so the fix is a
// bounded retry with backoff, not a schema or workflow change.
package sqlbusy

import (
	"strings"
	"time"
)

const (
	// DefaultAttempts is the total number of tries Do makes (the first
	// attempt plus retries) before returning the last busy error.
	DefaultAttempts = 6
	// DefaultBaseDelay is the first backoff interval; each retry doubles it.
	DefaultBaseDelay = 250 * time.Millisecond
	// DefaultMaxDelay caps the backoff interval.
	DefaultMaxDelay = 4 * time.Second
)

// busyMarkers are the lower-cased fragments that identify the transient
// locking errors seen in production: SQLITE_BUSY "database is locked" from a
// local modernc SQLite file or relayed by the Turso gateway, and libSQL's
// explicitly retryable rollback of an interactive transaction whose stream
// went idle mid-transaction. Every marker describes contention that clears
// by itself; none indicates corruption, a constraint violation or a logic
// bug, so retrying is always safe for idempotent operations.
var busyMarkers = []string{
	"database is locked",
	"database table is locked",
	"sqlite_busy",
	"stream was idle for too long",
	"retry the transaction",
}

// IsBusy reports whether err, at any wrapping depth the caller has already
// applied, is a transient busy/locked error worth retrying.
func IsBusy(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	for _, marker := range busyMarkers {
		if strings.Contains(msg, marker) {
			return true
		}
	}
	return false
}

// Options tunes Do; the zero value uses the exported defaults.
type Options struct {
	// Attempts is the total number of tries; values below 1 use
	// DefaultAttempts.
	Attempts int
	// BaseDelay is the first backoff interval; zero uses DefaultBaseDelay.
	BaseDelay time.Duration
	// MaxDelay caps the backoff interval; zero uses DefaultMaxDelay.
	MaxDelay time.Duration
	// Sleep waits for delay. A nil Sleep uses time.Sleep; tests inject a
	// no-op to keep retries instant.
	Sleep func(time.Duration)
}

func (o Options) withDefaults() Options {
	if o.Attempts < 1 {
		o.Attempts = DefaultAttempts
	}
	if o.BaseDelay <= 0 {
		o.BaseDelay = DefaultBaseDelay
	}
	if o.MaxDelay <= 0 {
		o.MaxDelay = DefaultMaxDelay
	}
	if o.Sleep == nil {
		o.Sleep = time.Sleep
	}
	return o
}

// Do runs fn and retries it while it fails with a busy error, sleeping with
// an exponential backoff (BaseDelay, doubling, capped at MaxDelay) between
// tries. Any non-busy error — and a busy error on the final attempt — is
// returned unchanged.
//
// fn must be idempotent: a retry can re-run work whose error surfaced after
// side effects. The wrapped operations (story upserts, source-health saves,
// working-set read transactions) are all replay-safe by construction.
func Do(fn func() error) error {
	return DoOptions(Options{}, fn)
}

// DoOptions is Do with explicit tuning.
func DoOptions(o Options, fn func() error) error {
	o = o.withDefaults()
	var err error
	for attempt := 1; attempt <= o.Attempts; attempt++ {
		err = fn()
		if err == nil || !IsBusy(err) {
			return err
		}
		if attempt == o.Attempts {
			break
		}
		delay := o.BaseDelay << (attempt - 1)
		if delay <= 0 || delay > o.MaxDelay {
			delay = o.MaxDelay
		}
		o.Sleep(delay)
	}
	return err
}
