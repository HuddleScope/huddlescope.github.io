package cli

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"
)

// verifyELFArchScript is the gate the image workflows use to prove each
// manifest-list variant really carries a matching-architecture binary.
func verifyELFArchScript(t *testing.T) string {
	t.Helper()
	path := filepath.Join(repoRoot(t), "scripts", "verify-elf-arch.sh")
	require.FileExists(t, path, "scripts/verify-elf-arch.sh must exist")
	return path
}

// buildELFFixture cross-compiles a trivial main for the given GOOS/GOARCH and
// returns its path. These are real ELF binaries, so the assertions exercise the
// script against genuine headers rather than a hand-built fixture that could
// encode the same wrong offsets the script has.
var (
	elfOnce sync.Once
	elfDir  string
	elfErr  error
)

func buildELFFixtures(t *testing.T) map[string]string {
	t.Helper()
	elfOnce.Do(func() { elfDir, elfErr = writeELFFixtures() })
	require.NoError(t, elfErr, "building ELF fixtures")

	out := make(map[string]string, len(elfArchFixtures))
	for arch := range elfArchFixtures {
		p := filepath.Join(elfDir, "bin-"+arch)
		require.FileExists(t, p, "fixture for %s", arch)
		out[arch] = p
	}
	return out
}

// elfArchFixtures maps a Go GOARCH to the arch name the script expects, and
// records the expectation that a *different* arch must be rejected.
//
// s390x is here for its endianness: every other target is little-endian, so
// without it the EI_DATA branch in the script would go untested.
var elfArchFixtures = map[string]string{
	"amd64": "amd64",
	"arm64": "arm64",
	"arm":   "arm",
	"386":   "386",
	"s390x": "s390x",
}

func writeELFFixtures() (string, error) {
	dir, err := os.MkdirTemp("", "huddlescope-elf-*")
	if err != nil {
		return "", err
	}
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module elffixture\n\ngo 1.21\n"), 0o600); err != nil {
		return "", err
	}
	if err := os.WriteFile(filepath.Join(dir, "main.go"), []byte("package main\n\nfunc main() {}\n"), 0o600); err != nil {
		return "", err
	}

	for arch := range elfArchFixtures {
		env := append(os.Environ(),
			"CGO_ENABLED=0",
			"GOOS=linux",
			"GOARCH="+arch,
			// Prove the fixture build needs no network.
			"GOFLAGS=-mod=mod",
			"GOPROXY=off",
		)
		cmd := exec.Command("go", "build", "-o", "bin-"+arch, ".")
		cmd.Dir = dir
		cmd.Env = env
		if out, err := cmd.CombinedOutput(); err != nil {
			return dir, errWithOutput(err, out)
		}
	}
	return dir, nil
}

func errWithOutput(err error, out []byte) error {
	return &fixtureError{err: err, out: string(out)}
}

type fixtureError struct {
	err error
	out string
}

func (e *fixtureError) Error() string { return e.err.Error() + ": " + e.out }
func (e *fixtureError) Unwrap() error { return e.err }

func TestVerifyELFArchScript(t *testing.T) {
	script := verifyELFArchScript(t)
	bins := buildELFFixtures(t)

	run := func(t *testing.T, bin, arch string) (string, int) {
		t.Helper()
		cmd := exec.Command("bash", script, bin, arch)
		out, err := cmd.CombinedOutput()
		code := cmd.ProcessState.ExitCode()
		if err == nil {
			code = 0
		}
		return string(out), code
	}

	for arch, want := range elfArchFixtures {
		t.Run(arch+" accepts its own arch", func(t *testing.T) {
			out, code := run(t, bins[arch], want)
			require.Zero(t, code, "expected %s to be accepted:\n%s", arch, out)
			require.Contains(t, out, "OK:")
			require.Contains(t, out, "e_machine=")
		})

		t.Run(arch+" rejects every other arch", func(t *testing.T) {
			for other := range elfArchFixtures {
				if other == arch {
					continue
				}
				out, code := run(t, bins[arch], other)
				require.NotZero(t, code, "%s binary must not pass as %s:\n%s", arch, other, out)
				require.Contains(t, out, "FAIL:", "want an explicit failure for %s as %s", arch, other)
			}
		})
	}
}

func TestVerifyELFArchScriptRejectsNonELF(t *testing.T) {
	script := verifyELFArchScript(t)

	// A text file is the shape of mistake most likely to reach this script: an
	// empty or truncated extraction, or a wrong path.
	notELF := filepath.Join(t.TempDir(), "not-elf")
	require.NoError(t, os.WriteFile(notELF, []byte("not a binary\n"), 0o600))

	cmd := exec.Command("bash", script, notELF, "amd64")
	out, err := cmd.CombinedOutput()
	require.Error(t, err, "a non-ELF file must not be accepted")
	require.Contains(t, string(out), "not an ELF file")
}

// The big-endian target must be read with the header's own byte order. Reading
// e_machine as little-endian turns EM_S390 (22) into 5632.
func TestVerifyELFArchScriptHandlesBigEndian(t *testing.T) {
	script := verifyELFArchScript(t)
	bins := buildELFFixtures(t)

	out, err := exec.Command("bash", script, bins["s390x"], "s390x").CombinedOutput()
	require.NoError(t, err, "big-endian binary must be accepted:\n%s", out)
	require.Contains(t, string(out), "e_machine=22")
	require.Contains(t, string(out), "big-endian")
}

func TestVerifyELFArchScriptRequiresArguments(t *testing.T) {
	script := verifyELFArchScript(t)

	cmd := exec.Command("bash", script)
	out, err := cmd.CombinedOutput()
	require.Error(t, err)
	require.Contains(t, string(out), "usage:")
	require.NotZero(t, cmd.ProcessState.ExitCode())
}

// The script must not depend on the host architecture: CI cross-checks arm64
// binaries on amd64 runners, and the check has to hold wherever it runs.
func TestVerifyELFArchScriptIsHostIndependent(t *testing.T) {
	script := verifyELFArchScript(t)
	contents, err := os.ReadFile(script)
	require.NoError(t, err)

	source := string(contents)
	// Ignore comments: the script's own header explains why it avoids
	// `readelf -h`, which would otherwise trip the assertion below.
	var code []string
	for _, line := range strings.Split(source, "\n") {
		if trimmed := strings.TrimSpace(line); strings.HasPrefix(trimmed, "#") {
			continue
		}
		code = append(code, line)
	}
	body := strings.Join(code, "\n")

	require.NotContains(t, body, "uname -m", "must not infer the host architecture")
	require.NotContains(t, body, "readelf", "must read e_machine, not binutils' prose")
	// The e_machine offsets are ABI constants; pin them so a refactor that
	// reads the wrong field is caught even if the fixtures somehow pass.
	require.Contains(t, body, "byte_at 18", "e_machine lives at offset 18")
	require.Contains(t, body, "byte_at 5", "EI_DATA (endianness) lives at offset 5")

	// Every arch the workflows ask about must be understood.
	for _, arch := range []string{"amd64", "arm64", "arm", "386", "s390x"} {
		require.Contains(t, body, arch+")", "must understand --arch "+arch)
	}
}
