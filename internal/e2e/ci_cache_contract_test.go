package e2e

// Contract tests for issue #434 / CI-PERF-01: the normal checks keep the
// shared Go build and test caches (clearing them made every later CI step
// recompile and re-run from scratch without changing any scanner finding),
// both security scanners still run with their exclusions, and the CI timing
// summary is informational only.

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func readRepoFile(t *testing.T, rel string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", rel))
	if err != nil {
		t.Fatalf("read %s: %v", rel, err)
	}
	return string(b)
}

// makeRecipe returns the recipe lines of a Makefile target.
func makeRecipe(t *testing.T, makefile, target string) string {
	t.Helper()
	var lines []string
	in := false
	for _, line := range strings.Split(makefile, "\n") {
		if strings.HasPrefix(line, target+":") {
			in = true
			continue
		}
		if in {
			if !strings.HasPrefix(line, "\t") {
				break
			}
			lines = append(lines, line)
		}
	}
	if !in {
		t.Fatalf("Makefile: no %s target", target)
	}
	return strings.Join(lines, "\n")
}

var goCleanCache = regexp.MustCompile(`(?:\$\(GO\)|\bgo)\s+clean\s+(?:-\w+\s+)*-(?:cache|testcache|modcache|fuzzcache)\b`)

func TestCIContract_SecurityKeepsGoCache(t *testing.T) {
	t.Parallel()
	mk := readRepoFile(t, "Makefile")
	recipe := makeRecipe(t, mk, "security")
	if goCleanCache.MatchString(recipe) {
		t.Errorf("make security must not clear the shared Go cache:\n%s", recipe)
	}
	for _, want := range []string{
		"$(GOSEC)",
		"$(GOVULNCHECK) ./...",
		"internal/adapters/storage/sqlite/backup.go:G304,G703",
		"internal/adapters/storage/sqlite/retentionpkg.go:G304",
		"internal/cli/retention.go:G104",
	} {
		if !strings.Contains(recipe, want) {
			t.Errorf("make security lost %q:\n%s", want, recipe)
		}
	}
	if strings.Contains(recipe, "|| true") || strings.Contains(recipe, "-no-fail") {
		t.Errorf("make security must fail on findings:\n%s", recipe)
	}
}

func TestCIContract_CoverageGateKeepsTestCache(t *testing.T) {
	t.Parallel()
	script := readRepoFile(t, "scripts/coverage-check.sh")
	if goCleanCache.MatchString(script) {
		t.Error("scripts/coverage-check.sh must not clear the Go test or build cache")
	}
}

func TestCIContract_MakefileHasNoEagerPackageDiscovery(t *testing.T) {
	t.Parallel()
	mk := readRepoFile(t, "Makefile")
	if regexp.MustCompile(`:=\s*\$\(shell\s+\$\(GO\)\s+list`).MatchString(mk) {
		t.Error("Makefile must not run `go list` eagerly on every make invocation")
	}
}

func TestCIContract_TimingSummaryIsInformational(t *testing.T) {
	t.Parallel()
	wf := loadWorkflow(t, filepath.Join(workflowsDir, "ci.yml"))
	for _, job := range []string{"test", "lint", "security", "cli", "e2e", "site-qa"} {
		step := findStepByNameIn(t, wf, job, "CI timing summary")
		if step == nil {
			t.Errorf("ci.yml %s: missing 'CI timing summary' step", job)
			continue
		}
		if cond, _ := step["if"].(string); cond != "always()" {
			t.Errorf("ci.yml %s: timing summary must run always(), got %q", job, cond)
		}
		if v, _ := step["continue-on-error"].(bool); !v {
			t.Errorf("ci.yml %s: timing summary must not be able to fail the job", job)
		}
		if run := stepRunScript(step); !strings.Contains(run, "scripts/ci-timing.sh summary") {
			t.Errorf("ci.yml %s: timing summary must use scripts/ci-timing.sh summary, got %q", job, run)
		}
	}
	if text := readWorkflowText(t, "ci.yml"); strings.Contains(text, "printenv") || regexp.MustCompile(`(?m)^\s*run:\s*env\s*$`).MatchString(text) {
		t.Error("ci.yml must not dump the environment")
	}
}
