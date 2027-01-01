package sqlbusy

import (
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestIsBusy(t *testing.T) {
	busy := []error{
		errors.New("SQLite error: database is locked"),
		fmt.Errorf("insert story: failed to execute SQL: %w", errors.New("database is locked")),
		errors.New("database table is locked: stories"),
		errors.New("sqlite_busy: cannot start transaction"),
		errors.New("SQLite error: interactive transaction was rolled back because the stream was idle for too long; retry the transaction"),
	}
	for _, err := range busy {
		assert.True(t, IsBusy(err), "expected busy: %v", err)
	}

	notBusy := []error{
		nil,
		errors.New("no such table: stories"),
		errors.New("UNIQUE constraint failed: stories.dedupe_key"),
		errors.New("database disk image is malformed"),
		errors.New("context deadline exceeded"),
	}
	for _, err := range notBusy {
		assert.False(t, IsBusy(err), "expected not busy: %v", err)
	}
}

func TestDoRetriesBusyThenSucceeds(t *testing.T) {
	slept := []time.Duration{}
	calls := 0
	err := DoOptions(Options{Sleep: func(d time.Duration) { slept = append(slept, d) }}, func() error {
		calls++
		if calls < 3 {
			return fmt.Errorf("insert story: %w", errors.New("database is locked"))
		}
		return nil
	})
	require.NoError(t, err)
	assert.Equal(t, 3, calls)
	assert.Equal(t, []time.Duration{DefaultBaseDelay, DefaultBaseDelay * 2}, slept, "exponential backoff between retries")
}

func TestDoGivesUpAfterAttemptsAndReturnsLastError(t *testing.T) {
	calls := 0
	err := DoOptions(Options{Attempts: 4, Sleep: func(time.Duration) {}}, func() error {
		calls++
		return errors.New("SQLite error: database is locked")
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "database is locked")
	assert.Equal(t, 4, calls)
}

func TestDoDoesNotRetryNonBusyErrors(t *testing.T) {
	calls := 0
	slept := false
	err := DoOptions(Options{Sleep: func(time.Duration) { slept = true }}, func() error {
		calls++
		return errors.New("UNIQUE constraint failed: stories.dedupe_key")
	})
	require.Error(t, err)
	assert.Equal(t, 1, calls, "a non-busy error must fail immediately")
	assert.False(t, slept)
}

func TestDoCapsBackoffAtMaxDelay(t *testing.T) {
	slept := []time.Duration{}
	err := DoOptions(Options{
		Attempts:  6,
		BaseDelay: time.Second,
		MaxDelay:  2 * time.Second,
		Sleep:     func(d time.Duration) { slept = append(slept, d) },
	}, func() error { return errors.New("database is locked") })
	require.Error(t, err)
	assert.Equal(t, []time.Duration{time.Second, 2 * time.Second, 2 * time.Second, 2 * time.Second, 2 * time.Second}, slept)
}

func TestDoOptionsDefaults(t *testing.T) {
	o := Options{}.withDefaults()
	assert.Equal(t, DefaultAttempts, o.Attempts)
	assert.Equal(t, DefaultBaseDelay, o.BaseDelay)
	assert.Equal(t, DefaultMaxDelay, o.MaxDelay)
	assert.NotNil(t, o.Sleep)
}
