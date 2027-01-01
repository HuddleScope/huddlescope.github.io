package snapshotregistry

import (
	"context"
	"errors"
	"time"
)

// GHCR serves reads from replicated stores, so a read issued immediately
// after a successful PUT can hit a replica that has not converged yet: a
// digest lookup 404s, and a tag lookup returns the record the tag held
// before. Both shapes were observed in production between 2026-12-26 and
// 2026-12-31 (issue #655): the publish manifest readback failed with
// "not found: manifest sha256:..." right after the PUT reported the exact
// digest, and the deploy-binding readback compared against a stale record.
//
// The writes themselves succeeded in every observed case (the PUT returned
// the wanted digest), so the readback verification — not the publication —
// is what fails. These readbacks retry with a bounded backoff instead of
// failing the run; a replica that has not converged within the budget is
// still an error, and the original failure wording is preserved.
const (
	// readbackAttempts is the total number of readback tries.
	readbackAttempts = 6
	// readbackBaseDelay is the first backoff interval; each retry doubles it.
	readbackBaseDelay = 500 * time.Millisecond
	// readbackMaxDelay caps the backoff interval.
	readbackMaxDelay = 4 * time.Second
)

// sleepReadback waits for delay. Tests replace it to keep retries instant.
var sleepReadback = func(d time.Duration) { time.Sleep(d) }

// retryReadback runs fn until it returns nil, retrying while retryable(err)
// holds and returning the last error. A non-retryable error aborts
// immediately. The delays between tries are readbackBaseDelay doubling up
// to readbackMaxDelay.
func retryReadback(ctx context.Context, retryable func(error) bool, fn func() error) error {
	delay := readbackBaseDelay
	var err error
	for attempt := 1; attempt <= readbackAttempts; attempt++ {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return ctxErr
		}
		err = fn()
		if err == nil {
			return nil
		}
		if !retryable(err) || attempt == readbackAttempts {
			break
		}
		sleepReadback(delay)
		delay *= 2
		if delay > readbackMaxDelay {
			delay = readbackMaxDelay
		}
	}
	return err
}

// isRegistryNotFound reports whether err is a registry 404 — the shape a
// lagging read replica takes for a manifest or blob that was just written.
func isRegistryNotFound(err error) bool {
	return errors.Is(err, ErrNotFound)
}

// isBindingReadbackRetryable reports whether a deploy-binding readback error
// is a propagation symptom: the record is missing (tag replica lag) or does
// not match what was written (the tag replica still serves the previous
// record). Both resolve once the replica converges.
func isBindingReadbackRetryable(err error) bool {
	return isRegistryNotFound(err) || errors.Is(err, ErrInvalidBinding)
}
