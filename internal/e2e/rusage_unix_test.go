//go:build e2e && unix

package e2e

import (
	"os"
	"runtime"
	"syscall"
)

// peakRSS returns the peak resident set size of a finished child process in
// bytes (issue #317 resource budgets), 0 when unknown.
func peakRSS(ps *os.ProcessState) int64 {
	if ps == nil {
		return 0
	}
	ru, ok := ps.SysUsage().(*syscall.Rusage)
	if !ok {
		return 0
	}
	if runtime.GOOS == "darwin" || runtime.GOOS == "ios" {
		return ru.Maxrss // bytes
	}
	return ru.Maxrss * 1024 // kilobytes elsewhere
}
