package cli

import (
	"errors"
	"fmt"
	"io"

	"github.com/spf13/cobra"
)

// denyExitCode is the exit code of a publish gate / verify-html deny.
const denyExitCode = 3

// ReportSilencedError prints err to w when the executed command set
// SilenceErrors (issue #277). Those commands (publish gate/get/put/report/
// verify-html) keep stdout machine-readable, but without this their failures
// were invisible: cmd/huddlescope only mapped the error to an exit code.
// Commands that do not silence errors are already printed by cobra.
//
// Exit code 3 (gate/verify-html deny) is not printed: the deny reason is
// already in the JSON on stdout, and that path keeps stderr clean on purpose
// so callers that combine both streams can still parse the verdict.
func ReportSilencedError(cmd *cobra.Command, err error, w io.Writer) {
	if cmd == nil || err == nil || !cmd.SilenceErrors {
		return
	}
	var exitErr *ExitError
	if errors.As(err, &exitErr) && exitErr.Code == denyExitCode {
		return
	}
	_, _ = fmt.Fprintf(w, "Error: %v\n", err)
}
