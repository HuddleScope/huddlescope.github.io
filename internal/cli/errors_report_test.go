package cli

import (
	"errors"
	"strings"
	"testing"

	"github.com/spf13/cobra"
)

// TestReportSilencedError (#277): commands that set SilenceErrors (publish
// gate/get/put/report/verify-html) must still surface their error on stderr,
// otherwise a failing CI step shows nothing.
func TestReportSilencedError(t *testing.T) {
	err := NewExitError(1, errors.New(`manifest version "", want "2" or "1"`))

	var silenced strings.Builder
	ReportSilencedError(&cobra.Command{SilenceErrors: true}, err, &silenced)
	if !strings.Contains(silenced.String(), `Error: manifest version ""`) {
		t.Errorf("silenced command error must be printed, got %q", silenced.String())
	}

	// Cobra already printed errors for commands that do not silence them.
	var notSilenced strings.Builder
	ReportSilencedError(&cobra.Command{}, err, &notSilenced)
	if notSilenced.Len() != 0 {
		t.Errorf("non-silenced command error must not be printed twice, got %q", notSilenced.String())
	}

	// A deny (exit 3) already reports its reason in the stdout JSON and keeps
	// stderr clean so combined-output callers can parse the verdict.
	var deny strings.Builder
	ReportSilencedError(&cobra.Command{SilenceErrors: true}, NewExitError(3, errors.New("publish gate denied: stale")), &deny)
	if deny.Len() != 0 {
		t.Errorf("deny (exit 3) must keep stderr clean, got %q", deny.String())
	}

	var none strings.Builder
	ReportSilencedError(&cobra.Command{SilenceErrors: true}, nil, &none)
	ReportSilencedError(nil, err, &none)
	if none.Len() != 0 {
		t.Errorf("nil error or command must print nothing, got %q", none.String())
	}
}
