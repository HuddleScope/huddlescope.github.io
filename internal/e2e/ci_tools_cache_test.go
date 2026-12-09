package e2e

// Issue #435 / CI-PERF-02: the pinned Hugo and linter binaries are cached
// across CI jobs and runs under an exact key, verified from their build info
// before use, and never reach the production publishing workflow.

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

const setupCIToolAction = "./.github/actions/setup-ci-tool"

func TestCIToolsContract_JobsUseCachedTools(t *testing.T) {
	t.Parallel()
	wf := loadWorkflow(t, filepath.Join(workflowsDir, "ci.yml"))
	for _, c := range []struct{ job, step, group, cond string }{
		{"cli", "Set up Hugo (pinned in tools/hugo/go.mod)", "hugo", ""},
		{"e2e", "Set up Hugo (pinned in tools/hugo/go.mod)", "hugo", ""},
		{"lint", "Set up linters (pinned in tools/ci-tools.txt)", "lint", "needs.changes.outputs.has_go == 'true'"},
		{"security", "Set up linters (pinned in tools/ci-tools.txt)", "lint", ""},
		{"site-qa", "Set up Hugo (pinned in tools/hugo/go.mod)", "hugo", ""},
	} {
		step := findStepByNameIn(t, wf, c.job, c.step)
		if step == nil {
			t.Errorf("ci.yml %s: missing step %q", c.job, c.step)
			continue
		}
		if uses, _ := step["uses"].(string); uses != setupCIToolAction {
			t.Errorf("ci.yml %s %q: uses %q, want %s", c.job, c.step, uses, setupCIToolAction)
		}
		with, _ := step["with"].(map[string]any)
		if g, _ := with["group"].(string); g != c.group {
			t.Errorf("ci.yml %s %q: group %q, want %q", c.job, c.step, g, c.group)
		}
		if cond, _ := step["if"].(string); cond != c.cond {
			t.Errorf("ci.yml %s %q: if %q, want %q", c.job, c.step, cond, c.cond)
		}
	}

	// No second, hand-maintained copy of a tool version or build in CI.
	text := readWorkflowText(t, "ci.yml")
	for _, banned := range []string{"go install ", "-modfile=tools/hugo/go.mod", "gohugoio/hugo"} {
		if strings.Contains(text, banned) {
			t.Errorf("ci.yml must get tools from %s, found %q", setupCIToolAction, banned)
		}
	}
	for _, line := range strings.Split(readRepoFile(t, "tools/ci-tools.txt"), "\n") {
		f := strings.Fields(line)
		if len(f) == 3 && !strings.HasPrefix(f[0], "#") {
			for _, file := range []string{".github/workflows/ci.yml", "Makefile"} {
				if strings.Contains(readRepoFile(t, file), f[1]+"@") {
					t.Errorf("%s repeats the %s pin; tools/ci-tools.txt is the only one", file, f[0])
				}
			}
		}
	}
}

func TestCIToolsContract_ActionCachesExactExecutables(t *testing.T) {
	t.Parallel()
	text := readRepoFile(t, ".github/actions/setup-ci-tool/action.yml")
	for _, want := range []string{
		"uses: actions/cache/restore@",
		"uses: actions/cache/save@",
		"key: ${{ steps.key.outputs.key }}",
		"path: ${{ steps.key.outputs.paths }}",
		"if: steps.restore.outputs.cache-hit != 'true'",
		`scripts/ci-tools.sh" install "$GROUP" "$DIR"`,
		`scripts/ci-tools.sh" key "$GROUP"`,
		`scripts/ci-tools.sh" paths "$GROUP" "$dir"`,
	} {
		if !strings.Contains(text, want) {
			t.Errorf("setup-ci-tool action lost %q", want)
		}
	}
	// A broad restore key could hand back an older tool version.
	if regexp.MustCompile(`(?m)^\s*restore-keys\s*:`).MatchString(text) {
		t.Error("setup-ci-tool must restore only the exact key (no restore-keys)")
	}
	// The verify/build step must come before the save step.
	if strings.Index(text, "ci-tools.sh\" install") > strings.Index(text, "actions/cache/save@") {
		t.Error("setup-ci-tool must verify the binaries before saving them")
	}
}

func TestCIToolsContract_ProductionBuildsItsOwnHugo(t *testing.T) {
	t.Parallel()
	// Caches written by pull requests must never feed production publishing.
	text := readWorkflowText(t, "publish-site.yml")
	for _, banned := range []string{"setup-ci-tool", "ci-tools", "huddlescope-ci-tools"} {
		if strings.Contains(text, banned) {
			t.Errorf("publish-site.yml must not use the CI tool cache (%q)", banned)
		}
	}
	if !strings.Contains(text, "go build -modfile=tools/hugo/go.mod") {
		t.Error("publish-site.yml must build Hugo from tools/hugo/go.mod")
	}
}

func TestCIToolsContract_MakefileHonoursToolPaths(t *testing.T) {
	t.Parallel()
	mk := readRepoFile(t, "Makefile")
	for _, want := range []string{
		"GOLANGCI_LINT ?= golangci-lint",
		"GOLINT ?= $(GOLANGCI_LINT) run ./...",
		"GOSEC ?= ~/go/bin/gosec",
		"GOVULNCHECK ?= ~/go/bin/govulncheck",
		"HUGO ?= scripts/hugo.sh",
	} {
		if !strings.Contains(mk, want) {
			t.Errorf("Makefile lost overridable tool path %q", want)
		}
	}
	if recipe := makeRecipe(t, mk, "tools"); !strings.Contains(recipe, "scripts/ci-tools.sh install lint") {
		t.Errorf("make tools must install from tools/ci-tools.txt:\n%s", recipe)
	}
}

// ciToolsRoot copies the tool pins into a temporary repo root for
// scripts/ci-tools.sh (CI_TOOLS_ROOT).
func ciToolsRoot(t *testing.T, manifest string) string {
	t.Helper()
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "tools", "hugo"), 0o755); err != nil {
		t.Fatal(err)
	}
	if manifest == "" {
		manifest = readRepoFile(t, "tools/ci-tools.txt")
	}
	writeFile(t, filepath.Join(root, "tools", "ci-tools.txt"), manifest)
	writeFile(t, filepath.Join(root, "tools", "hugo", "go.mod"), readRepoFile(t, "tools/hugo/go.mod"))
	writeFile(t, filepath.Join(root, "tools", "hugo", "go.sum"), readRepoFile(t, "tools/hugo/go.sum"))
	return root
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func ciTools(t *testing.T, root string, env []string, args ...string) (string, error) {
	t.Helper()
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("bash not available")
	}
	script, err := filepath.Abs(filepath.Join("..", "..", "scripts", "ci-tools.sh"))
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("bash", append([]string{script}, args...)...)
	cmd.Env = append(os.Environ(), "CI_TOOLS_ROOT="+root, "GOFLAGS=", "GOTOOLCHAIN=local")
	cmd.Env = append(cmd.Env, env...)
	out, err := cmd.CombinedOutput()
	return strings.TrimSpace(string(out)), err
}

func mustCITools(t *testing.T, root string, env []string, args ...string) string {
	t.Helper()
	out, err := ciTools(t, root, env, args...)
	if err != nil {
		t.Fatalf("ci-tools.sh %v: %v\n%s", args, err, out)
	}
	return out
}

func TestCITools_KeyInvalidatesOnlyTheChangedGroup(t *testing.T) {
	t.Parallel()
	root := ciToolsRoot(t, "")
	hugo := mustCITools(t, root, nil, "key", "hugo")
	lint := mustCITools(t, root, nil, "key", "lint")
	if hugo == lint {
		t.Fatalf("hugo and lint share key %s", hugo)
	}
	if again := mustCITools(t, root, nil, "key", "hugo"); again != hugo {
		t.Fatalf("key not deterministic: %s vs %s", hugo, again)
	}
	goEnv, err := exec.Command("go", "env", "GOOS", "GOARCH", "GOVERSION").Output()
	if err != nil {
		t.Fatal(err)
	}
	f := strings.Fields(string(goEnv))
	if want := "ci-tools-hugo-" + f[0] + "-" + f[1] + "-" + f[2] + "-"; !strings.HasPrefix(hugo, want) {
		t.Errorf("hugo key %s must start with %s (platform and Go toolchain)", hugo, want)
	}
	if !regexp.MustCompile(`^ci-tools-[a-z]+-[a-z0-9]+-[a-z0-9]+-go[0-9.a-z]+-[0-9a-f]{24}$`).MatchString(lint) {
		t.Errorf("unexpected key shape %s", lint)
	}

	// A linter bump changes only the lint key.
	bumped := strings.Replace(readRepoFile(t, "tools/ci-tools.txt"), "v2.30.0", "v2.30.1", 1)
	root2 := ciToolsRoot(t, bumped)
	if got := mustCITools(t, root2, nil, "key", "lint"); got == lint {
		t.Error("lint key unchanged after a version bump in tools/ci-tools.txt")
	}
	if got := mustCITools(t, root2, nil, "key", "hugo"); got != hugo {
		t.Error("hugo key changed after a linter bump")
	}
	// A comment-only edit of the manifest keeps the cache.
	root3 := ciToolsRoot(t, "# note\n"+readRepoFile(t, "tools/ci-tools.txt"))
	if got := mustCITools(t, root3, nil, "key", "lint"); got != lint {
		t.Error("lint key changed after a comment-only edit")
	}

	// A Hugo go.mod/go.sum change touches only the hugo key.
	writeFile(t, filepath.Join(root, "tools", "hugo", "go.sum"), readRepoFile(t, "tools/hugo/go.sum")+"example.com/x v1.0.0 h1:x=\n")
	if got := mustCITools(t, root, nil, "key", "hugo"); got == hugo {
		t.Error("hugo key unchanged after a tools/hugo/go.sum change")
	}
	if got := mustCITools(t, root, nil, "key", "lint"); got != lint {
		t.Error("lint key changed after a Hugo change")
	}

	// Build settings that change the binaries change both keys.
	for _, env := range [][]string{{"GOFLAGS=-tags=netgo"}, {"GOAMD64=v3", "GOARM64=v8.3"}} {
		if got := mustCITools(t, root3, env, "key", "lint"); got == lint {
			t.Errorf("lint key unchanged with %v", env)
		}
	}
}

// fakeTool builds a tiny Go program whose build info names pkg, as the
// pinned tools' do, into dir/name.
func fakeTool(t *testing.T, dir, name string, extraFlags ...string) string {
	t.Helper()
	src := t.TempDir()
	writeFile(t, filepath.Join(src, "go.mod"), "module example.com/fake\n\ngo 1.24\n")
	if err := os.MkdirAll(filepath.Join(src, "cmd", name), 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(src, "cmd", name, "main.go"), "package main\n\nfunc main() {}\n")
	out := filepath.Join(dir, name)
	args := append([]string{"build", "-buildvcs=false", "-o", out}, extraFlags...)
	cmd := exec.Command("go", append(args, "./cmd/"+name)...)
	cmd.Dir = src
	cmd.Env = append(os.Environ(), "GOFLAGS=", "GOTOOLCHAIN=local", "CGO_ENABLED=0")
	if b, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build fake %s: %v\n%s", name, err, b)
	}
	return out
}

func TestCITools_VerifyRejectsStaleBinaries(t *testing.T) {
	t.Parallel()
	const pkg = "example.com/fake/cmd/gosec"
	good := ciToolsRoot(t, "gosec "+pkg+" (devel)\n")
	dir := t.TempDir()

	if out, err := ciTools(t, good, nil, "verify", "lint", dir); err == nil || !strings.Contains(out, "missing") {
		t.Errorf("verify passed without a binary: %v\n%s", err, out)
	}

	fakeTool(t, dir, "gosec", "-trimpath")
	mustCITools(t, good, nil, "verify", "lint", dir)
	if got := mustCITools(t, good, nil, "paths", "lint", dir); got != filepath.Join(dir, "gosec") {
		t.Errorf("paths = %q, want the exact executable", got)
	}

	// Another pinned version (e.g. a restored binary from an older pin).
	bumped := ciToolsRoot(t, "gosec "+pkg+" v9.9.9\n")
	if out, err := ciTools(t, bumped, nil, "verify", "lint", dir); err == nil || !strings.Contains(out, "want v9.9.9") {
		t.Errorf("verify accepted a binary of another version: %v\n%s", err, out)
	}
	// Another package under the expected name.
	other := ciToolsRoot(t, "gosec example.com/other/cmd/gosec (devel)\n")
	if out, err := ciTools(t, other, nil, "verify", "lint", dir); err == nil || !strings.Contains(out, "package") {
		t.Errorf("verify accepted a binary of another package: %v\n%s", err, out)
	}
	// Different build settings (no -trimpath).
	fakeTool(t, dir, "gosec")
	if out, err := ciTools(t, good, nil, "verify", "lint", dir); err == nil || !strings.Contains(out, "-trimpath=true") {
		t.Errorf("verify accepted a binary built with other flags: %v\n%s", err, out)
	}
	// Not a Go binary at all.
	writeFile(t, filepath.Join(dir, "gosec"), "#!/bin/sh\nexit 0\n")
	if err := os.Chmod(filepath.Join(dir, "gosec"), 0o755); err != nil {
		t.Fatal(err)
	}
	if out, err := ciTools(t, good, nil, "verify", "lint", dir); err == nil || !strings.Contains(out, "build info") {
		t.Errorf("verify accepted a non-Go executable: %v\n%s", err, out)
	}
}

// A linter bump touches only tools/ci-tools.txt; it must still run lint and
// security on its own PR, or the new version would merge unverified. Since
// issue #439 the classification is scripts/ci-changes.sh, so this asserts the
// wiring and runs the classifier on each pin-adjacent path.
func TestCIToolsContract_LinterPinChangeRunsGoChecks(t *testing.T) {
	t.Parallel()
	wf := loadWorkflow(t, filepath.Join(workflowsDir, "ci.yml"))
	step := findStepByNameIn(t, wf, "changes", "Classify changes")
	if step == nil {
		t.Fatal("ci.yml changes: missing 'Classify changes' step")
	}
	if !strings.Contains(stepRunScript(step), "scripts/ci-changes.sh") {
		t.Fatal("Classify changes must run scripts/ci-changes.sh")
	}
	for file, wantGo := range map[string]bool{
		"tools/ci-tools.txt":                       true,
		"scripts/ci-tools.sh":                      true,
		".github/actions/setup-ci-tool/action.yml": true,
		"internal/cli/root.go":                     true,
		"go.sum":                                   true,
		"docs/ci-performance.md":                   false,
		"tools/hugo/go.mod":                        false,
		"web/layouts/index.html":                   false,
	} {
		hasGo, _ := classifyFiles(t, "M\t"+file)
		if (hasGo == "true") != wantGo {
			t.Errorf("classification of %s = %s, want has_go %v", file, hasGo, wantGo)
		}
	}
}
