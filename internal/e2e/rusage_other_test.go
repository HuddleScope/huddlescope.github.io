//go:build e2e && !unix

package e2e

import "os"

// peakRSS is unavailable on this platform.
func peakRSS(*os.ProcessState) int64 { return 0 }
