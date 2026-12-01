// Package application: revision-aware publish decision (issue #248 / PUB-02).
//
// The publish gate compares snapshot DATA (generatedAt, content hash). Once
// cron, manual dispatch and successful CI on main all reach the same
// publication workflow, the deployed site is a function of two inputs: the
// data snapshot and the frontend revision (the main commit the Hugo site was
// built from). ApplyRevision folds the revision into the gate verdict:
//
//   - a candidate built from a commit OLDER than the deployed one (an ancestor
//     of it) is superseded: deny, so a stale queued run can never publish an
//     older frontend over a newer one;
//   - a candidate built from a NEWER (or unrelated/unknown) commit whose data
//     is content-identical is a frontend-only change: allow instead of
//     skip-identical, so a frontend-only merge publishes.
package application

import (
	"errors"
	"fmt"
	"os/exec"
	"regexp"
)

// RevisionRelation is how the candidate's source commit relates to the
// deployed manifest's source commit.
type RevisionRelation string

const (
	// RevisionSame: the candidate was built from the deployed commit.
	RevisionSame RevisionRelation = "same"
	// RevisionNewer: the deployed commit is an ancestor of the candidate.
	RevisionNewer RevisionRelation = "newer"
	// RevisionSuperseded: the candidate commit is a strict ancestor of the
	// deployed commit (the deployed frontend is newer).
	RevisionSuperseded RevisionRelation = "superseded"
	// RevisionUnknown: no deployed commit recorded (legacy manifest), or the
	// two commits are unrelated / not in the local history.
	RevisionUnknown RevisionRelation = "unknown"
)

// AncestorFunc reports whether commit a is an ancestor of (or equal to)
// commit b. known=false means the relation cannot be determined (for example,
// a commit absent from the local history); err is a hard failure.
type AncestorFunc func(a, b string) (isAncestor, known bool, err error)

// RelateRevisions classifies the candidate commit against the deployed commit.
func RelateRevisions(candidate, deployed string, isAncestor AncestorFunc) (RevisionRelation, error) {
	if candidate == "" {
		return "", fmt.Errorf("candidate source commit is empty")
	}
	if deployed == "" || deployed == "unknown" {
		return RevisionUnknown, nil
	}
	if candidate == deployed {
		return RevisionSame, nil
	}
	newer, known, err := isAncestor(deployed, candidate)
	if err != nil {
		return "", err
	}
	if !known {
		return RevisionUnknown, nil
	}
	if newer {
		return RevisionNewer, nil
	}
	older, known, err := isAncestor(candidate, deployed)
	if err != nil {
		return "", err
	}
	if known && older {
		return RevisionSuperseded, nil
	}
	return RevisionUnknown, nil
}

// ApplyRevision folds the revision relation into a data-only gate result.
// A data deny always stands; a superseded revision denies; a content-identical
// snapshot from a different (newer or unknown) revision is allowed so the new
// frontend is published.
func ApplyRevision(r GateResult, rel RevisionRelation, candidate, deployed string) GateResult {
	if r.Verdict == GateVerdictDeny {
		return r
	}
	switch rel {
	case RevisionSuperseded:
		r.Verdict = GateVerdictDeny
		r.Reason = fmt.Sprintf("superseded: candidate source commit %s is older than deployed %s", candidate, deployed)
	case RevisionNewer, RevisionUnknown:
		if r.Verdict == GateVerdictSkipIdentical {
			r.Verdict = GateVerdictAllow
			r.Reason = fmt.Sprintf("content identical but frontend revision changed (%s -> %s)", displayCommit(deployed), candidate)
		}
	}
	return r
}

func displayCommit(c string) string {
	if c == "" {
		return "unrecorded"
	}
	return c
}

var commitRe = regexp.MustCompile(`^[0-9a-f]{7,64}$`)

// GitAncestor returns an AncestorFunc backed by `git merge-base
// --is-ancestor` in repoDir. Both arguments must be hex commit IDs (they are
// passed to git as arguments, never through a shell). A commit missing from
// the local history yields known=false rather than an error.
func GitAncestor(repoDir string) AncestorFunc {
	return func(a, b string) (bool, bool, error) {
		if !commitRe.MatchString(a) || !commitRe.MatchString(b) {
			return false, false, nil
		}
		cmd := exec.Command("git", "-C", repoDir, "merge-base", "--is-ancestor", a, b) // #nosec G204: args validated as hex commit IDs
		err := cmd.Run()
		if err == nil {
			return true, true, nil
		}
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			switch exitErr.ExitCode() {
			case 1:
				return false, true, nil
			case 128:
				// Unknown commit (not in the local history).
				return false, false, nil
			}
		}
		return false, false, fmt.Errorf("git merge-base --is-ancestor %s %s: %w", a, b, err)
	}
}
