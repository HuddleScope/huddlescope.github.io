package catalog

import (
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
)

// validateTeams checks the records of one league catalog: stable, unique
// IDs and slugs, names, and that every team belongs to the league.
func validateTeams(league string, teams []Team) error {
	if len(teams) == 0 {
		return errors.New("no teams")
	}
	var errs []error
	ids := map[string]bool{}
	slugs := map[string]bool{}
	for _, t := range teams {
		switch {
		case !domain.ValidTeamID(t.ID):
			errs = append(errs, fmt.Errorf("team %q: id must be <namespace>:<key>", t.ID))
		case ids[t.ID]:
			errs = append(errs, fmt.Errorf("team %q: duplicate id", t.ID))
		}
		ids[t.ID] = true
		if strings.TrimSpace(t.Slug) == "" {
			errs = append(errs, fmt.Errorf("team %q: empty slug", t.ID))
		} else if slugs[t.Slug] {
			errs = append(errs, fmt.Errorf("team %q: duplicate slug %q", t.ID, t.Slug))
		}
		slugs[t.Slug] = true
		if strings.TrimSpace(t.Name) == "" {
			errs = append(errs, fmt.Errorf("team %q: empty name", t.ID))
		}
		if t.League != league {
			errs = append(errs, fmt.Errorf("team %q: league %q, want %q", t.ID, t.League, league))
		}
	}
	return errors.Join(errs...)
}

// validateSources requires at least one source and a license on each, so a
// catalog never ships records of unknown redistribution terms.
func validateSources(sources []Source) error {
	if len(sources) == 0 {
		return errors.New("no source recorded")
	}
	var errs []error
	for _, s := range sources {
		if strings.TrimSpace(s.Name) == "" {
			errs = append(errs, errors.New("source with empty name"))
		}
		if strings.TrimSpace(s.License) == "" {
			errs = append(errs, fmt.Errorf("source %q: license must be recorded", s.Name))
		}
	}
	return errors.Join(errs...)
}

// secretPatterns match credentials that must never appear in a public
// release asset: GitHub and cloud tokens, private keys, JWTs (Turso auth
// tokens) and database URLs.
var secretPatterns = []*regexp.Regexp{
	regexp.MustCompile(`\b(ghp|gho|ghu|ghs|ghr)_[A-Za-z0-9]{20,}`),
	regexp.MustCompile(`\bgithub_pat_[A-Za-z0-9_]{20,}`),
	regexp.MustCompile(`\bAKIA[0-9A-Z]{16}\b`),
	regexp.MustCompile(`-----BEGIN [A-Z ]*PRIVATE KEY-----`),
	regexp.MustCompile(`\beyJ[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}\.`),
	regexp.MustCompile(`\blibsql://`),
	regexp.MustCompile(`\bTURSO_[A-Z_]+`),
}

// scanSecrets returns an error naming the first secret-like pattern found.
func scanSecrets(name string, b []byte) error {
	for _, re := range secretPatterns {
		if re.Match(b) {
			return fmt.Errorf("%s: contains secret-like content (%s)", name, re.String())
		}
	}
	return nil
}
