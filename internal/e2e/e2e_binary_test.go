//go:build e2e

package e2e

// Verification of the one CLI binary the E2E run execs (issue #437 /
// CI-PERF-04). A supplied binary (E2E_BINARY) and the fallback `make build`
// output go through the same checks, so a binary from another commit, another
// platform, a corrupted transfer or a non-binary fails the run before any
// test starts instead of producing results for the wrong code.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// e2eExpect is what the binary must report for this checkout and host.
type e2eExpect struct {
	commit string // full HEAD hash, or "unknown" without git (as the Makefile stamps)
	goos   string
	goarch string
	sha256 string // optional hex digest (E2E_BINARY_SHA256)
}

// gitHead returns the full HEAD commit of the checkout at root, or "unknown"
// when git cannot tell (the Makefile stamps "unknown" in that case too).
func gitHead(root string) string {
	cmd := exec.Command("git", "rev-parse", "HEAD")
	cmd.Dir = root
	out, err := cmd.Output()
	if err != nil {
		return "unknown"
	}
	return strings.TrimSpace(string(out))
}

// verifyE2EBinary checks that bin is an absolute path to an executable file,
// matches want.sha256 when set, and that its `version` output reports this
// checkout's commit and the host platform.
func verifyE2EBinary(bin string, want e2eExpect) error {
	if !filepath.IsAbs(bin) {
		return fmt.Errorf("E2E binary %q: path must be absolute", bin)
	}
	info, err := os.Stat(bin)
	if err != nil {
		return fmt.Errorf("E2E binary: %w", err)
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0o111 == 0 {
		return fmt.Errorf("E2E binary %s: not an executable file (mode %s)", bin, info.Mode())
	}
	if want.sha256 != "" {
		got, err := fileSHA256(bin)
		if err != nil {
			return fmt.Errorf("E2E binary %s: checksum: %w", bin, err)
		}
		if !strings.EqualFold(got, strings.TrimSpace(want.sha256)) {
			return fmt.Errorf("E2E binary %s: sha256 %s, want %s", bin, got, want.sha256)
		}
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, "version") //nolint:gosec // the binary under test
	cmd.Env = minimalEnv()
	out, err := cmd.Output()
	if err != nil {
		return fmt.Errorf("E2E binary %s: `version` failed: %v", bin, err)
	}
	v, err := parseVersionOutput(string(out))
	if err != nil {
		return fmt.Errorf("E2E binary %s: %w", bin, err)
	}
	if !sameCommit(v.revision, want.commit) {
		return fmt.Errorf("E2E binary %s: revision %q, want this checkout's commit %q (build it from this checkout)", bin, v.revision, want.commit)
	}
	if target := want.goos + "/" + want.goarch; v.target != target {
		return fmt.Errorf("E2E binary %s: built for %s, want %s", bin, v.target, target)
	}
	return nil
}

// sameCommit reports whether a stamped (short) revision names the commit.
// Without git both sides are "unknown"; otherwise the revision must be a
// prefix of the full hash at least 7 characters long.
func sameCommit(revision, commit string) bool {
	if commit == "unknown" {
		return revision == "unknown"
	}
	return len(revision) >= 7 && strings.HasPrefix(commit, revision)
}

type versionInfo struct {
	version, revision, built, target string
}

// parseVersionOutput reads the four-line `huddlescope version` output:
//
//	huddlescope version <v>
//	revision <commit>
//	built <time>
//	<goos>/<goarch>
func parseVersionOutput(out string) (versionInfo, error) {
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if len(lines) != 4 {
		return versionInfo{}, fmt.Errorf("unexpected `version` output (%d lines): %q", len(lines), out)
	}
	var v versionInfo
	var ok [3]bool
	v.version, ok[0] = strings.CutPrefix(lines[0], "huddlescope version ")
	v.revision, ok[1] = strings.CutPrefix(lines[1], "revision ")
	v.built, ok[2] = strings.CutPrefix(lines[2], "built ")
	v.target = strings.TrimSpace(lines[3])
	for i, found := range ok {
		if !found || strings.TrimSpace(lines[i]) == "" {
			return versionInfo{}, fmt.Errorf("unexpected `version` output: %q", out)
		}
	}
	if v.version == "" || v.revision == "" || v.built == "" || strings.Count(v.target, "/") != 1 {
		return versionInfo{}, fmt.Errorf("incomplete `version` output: %q", out)
	}
	return v, nil
}

func fileSHA256(path string) (string, error) {
	f, err := os.Open(path) //nolint:gosec // the binary under test
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// fakeCLI writes an executable script that prints the given `version` output.
func fakeCLI(t *testing.T, versionOut string) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("fake CLI scripts need a POSIX shell")
	}
	p := filepath.Join(t.TempDir(), "huddlescope")
	script := "#!/bin/sh\ncat <<'EOF'\n" + versionOut + "\nEOF\n"
	if err := os.WriteFile(p, []byte(script), 0o755); err != nil { //nolint:gosec // test fixture must be executable
		t.Fatal(err)
	}
	return p
}

// TestE2EBinary_SharedBinaryIsVerified: the binary every test of this run
// execs passed verification against this checkout and host.
func TestE2EBinary_SharedBinaryIsVerified(t *testing.T) {
	t.Parallel()
	root, err := findModuleRoot()
	if err != nil {
		t.Fatal(err)
	}
	sum, err := fileSHA256(e2eBinaryPath)
	if err != nil {
		t.Fatal(err)
	}
	want := e2eExpect{commit: gitHead(root), goos: runtime.GOOS, goarch: runtime.GOARCH, sha256: sum}
	if err := verifyE2EBinary(e2eBinaryPath, want); err != nil {
		t.Fatal(err)
	}
}

// TestE2EBinary_RejectsUnusableBinaries: wrong commit, wrong platform, a
// checksum mismatch, a relative path, a non-executable file and garbage
// `version` output are each refused with a reason.
func TestE2EBinary_RejectsUnusableBinaries(t *testing.T) {
	t.Parallel()
	const commit = "0123456789abcdef0123456789abcdef01234567"
	host := runtime.GOOS + "/" + runtime.GOARCH
	good := "huddlescope version 1.2.3\nrevision 0123456\nbuilt 2026-01-01T00:00:00Z\n" + host
	want := e2eExpect{commit: commit, goos: runtime.GOOS, goarch: runtime.GOARCH}

	if err := verifyE2EBinary(fakeCLI(t, good), want); err != nil {
		t.Fatalf("a matching binary must pass: %v", err)
	}

	notExec := filepath.Join(t.TempDir(), "huddlescope")
	if err := os.WriteFile(notExec, []byte(good), 0o600); err != nil {
		t.Fatal(err)
	}
	withSum := want
	withSum.sha256 = strings.Repeat("0", 64)

	for name, tc := range map[string]struct {
		bin     string
		want    e2eExpect
		wantErr string
	}{
		"wrong commit":      {fakeCLI(t, strings.Replace(good, "0123456", "fedcba9", 1)), want, "want this checkout's commit"},
		"short revision":    {fakeCLI(t, strings.Replace(good, "0123456", "01234", 1)), want, "want this checkout's commit"},
		"wrong platform":    {fakeCLI(t, strings.Replace(good, host, "plan9/mips", 1)), want, "built for plan9/mips"},
		"checksum mismatch": {fakeCLI(t, good), withSum, "sha256"},
		"relative path":     {"dist/huddlescope", want, "must be absolute"},
		"missing file":      {filepath.Join(t.TempDir(), "nope"), want, "no such file"},
		"not executable":    {notExec, want, "not an executable"},
		"garbage version":   {fakeCLI(t, "hello"), want, "unexpected `version` output"},
		"unknown vs commit": {fakeCLI(t, strings.Replace(good, "0123456", "unknown", 1)), want, "want this checkout's commit"},
	} {
		err := verifyE2EBinary(tc.bin, tc.want)
		if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
			t.Errorf("%s: err = %v, want it to mention %q", name, err, tc.wantErr)
		}
	}
}

// TestE2EBinary_WrongCommitFailsTheRun re-executes this test binary with
// E2E_BINARY pointing at a binary from another commit: TestMain must refuse it
// and exit non-zero before running any test.
func TestE2EBinary_WrongCommitFailsTheRun(t *testing.T) {
	t.Parallel()
	host := runtime.GOOS + "/" + runtime.GOARCH
	bin := fakeCLI(t, "huddlescope version 1.2.3\nrevision 0000000\nbuilt 2026-01-01T00:00:00Z\n"+host)

	cmd := exec.Command(os.Args[0], "-test.run=^$") //nolint:gosec // this test binary
	cmd.Env = append(os.Environ(), "E2E_BINARY="+bin, "E2E_BINARY_SHA256=")
	out, err := cmd.CombinedOutput()
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) || exitErr.ExitCode() == 0 {
		t.Fatalf("run with a wrong-commit binary: err = %v, want a non-zero exit\n%s", err, out)
	}
	if !strings.Contains(string(out), "no usable CLI binary") || !strings.Contains(string(out), "want this checkout's commit") {
		t.Errorf("output must explain the refusal, got:\n%s", out)
	}
}
