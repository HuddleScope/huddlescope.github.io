package config

import (
	"os"
	"path/filepath"
	"testing"
)

// Tests for the teams-directory loader (issue #515): every *.yaml file in the
// configured directory is loaded and the teams merged in a deterministic
// (sorted) order; README.md and other non-YAML files are ignored; at most one
// file may define the global attribution block or the file-level league
// default; duplicate slugs and ids are detected across files while shared
// aliases and abbreviations are preserved; malformed files and empty
// directories are rejected with actionable errors.

func writeTeamsDir(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, content := range files {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}
	return dir
}

func TestLoadTeamsFromYAML_DirectoryMergesFiles(t *testing.T) {
	dir := writeTeamsDir(t, map[string]string{
		"nfl.yaml": "league: nfl\nattribution:\n  background_prefixes:\n    - \"according to\"\nteams:\n" +
			"  - slug: detroit-lions\n    name: Detroit Lions\n    short_name: Lions\n    abbreviation: DET\n",
		"cfl.yaml": "teams:\n" +
			"  - slug: bc-lions\n    name: BC Lions\n    short_name: Lions\n    abbreviation: BC\n    league: cfl\n",
		"notes.md": "not a yaml file, must be ignored\n",
	})
	c := Config{TeamsFile: dir}
	teams, rules, err := c.loadTeamsFromYAML()
	if err != nil {
		t.Fatalf("loadTeamsFromYAML() = %v, want nil", err)
	}
	if len(teams) != 2 {
		t.Fatalf("len(teams) = %d, want 2 (merged across files)", len(teams))
	}
	bySlug := map[string]Team{}
	for _, team := range teams {
		bySlug[team.Slug] = team
	}
	if team, ok := bySlug["detroit-lions"]; !ok || team.League != "nfl" {
		t.Errorf("detroit-lions = %+v, want league nfl from the file default", team)
	}
	if team, ok := bySlug["bc-lions"]; !ok || team.League != "cfl" {
		t.Errorf("bc-lions = %+v, want league cfl", team)
	}
	if len(rules.BackgroundPrefixes) != 1 || rules.BackgroundPrefixes[0] != "according to" {
		t.Errorf("rules.BackgroundPrefixes = %v, want [according to] from nfl.yaml", rules.BackgroundPrefixes)
	}
}

func TestLoadTeamsFromYAML_DeterministicOrder(t *testing.T) {
	dir := writeTeamsDir(t, map[string]string{
		"c.yaml": "teams:\n  - slug: gamma\n    name: G\n    short_name: G\n    abbreviation: G\n",
		"a.yaml": "teams:\n  - slug: alpha\n    name: A\n    short_name: A\n    abbreviation: A\n",
		"b.yaml": "teams:\n  - slug: beta\n    name: B\n    short_name: B\n    abbreviation: B\n",
	})
	c := Config{TeamsFile: dir}
	teams, _, err := c.loadTeamsFromYAML()
	if err != nil {
		t.Fatalf("loadTeamsFromYAML() = %v, want nil", err)
	}
	if len(teams) != 3 {
		t.Fatalf("len(teams) = %d, want 3", len(teams))
	}
	// Files are merged in sorted order: a.yaml, b.yaml, c.yaml.
	for i, want := range []string{"alpha", "beta", "gamma"} {
		if teams[i].Slug != want {
			t.Errorf("teams[%d].Slug = %q, want %q", i, teams[i].Slug, want)
		}
	}
}

func TestLoadTeamsFromYAML_DuplicateSlugAcrossFiles(t *testing.T) {
	dir := writeTeamsDir(t, map[string]string{
		"a.yaml": "teams:\n  - slug: same\n    name: A\n    short_name: A\n    abbreviation: A\n",
		"b.yaml": "teams:\n  - slug: same\n    name: B\n    short_name: B\n    abbreviation: B\n",
	})
	c := Config{TeamsFile: dir}
	_, _, err := c.loadTeamsFromYAML()
	if err == nil {
		t.Fatal("loadTeamsFromYAML() = nil, want duplicate slug error across files")
	}
	if !contains(err.Error(), "duplicate team slug") {
		t.Errorf("error = %q, want mention of duplicate team slug", err.Error())
	}
	if !contains(err.Error(), "a.yaml") || !contains(err.Error(), "b.yaml") {
		t.Errorf("error = %q, want it to name both a.yaml and b.yaml", err.Error())
	}
}

func TestLoadTeamsFromYAML_DuplicateIDAcrossFiles(t *testing.T) {
	dir := writeTeamsDir(t, map[string]string{
		"a.yaml": "teams:\n  - slug: x\n    name: X\n    short_name: X\n    abbreviation: X\n    id: nfl:dup\n",
		"b.yaml": "teams:\n  - slug: y\n    name: Y\n    short_name: Y\n    abbreviation: Y\n    id: nfl:dup\n",
	})
	c := Config{TeamsFile: dir}
	_, _, err := c.loadTeamsFromYAML()
	if err == nil {
		t.Fatal("loadTeamsFromYAML() = nil, want duplicate id error across files")
	}
	if !contains(err.Error(), "duplicate team id") {
		t.Errorf("error = %q, want mention of duplicate team id", err.Error())
	}
	if !contains(err.Error(), "a.yaml") || !contains(err.Error(), "b.yaml") {
		t.Errorf("error = %q, want it to name both a.yaml and b.yaml", err.Error())
	}
}

func TestLoadTeamsFromYAML_SharedAliasesAndAbbreviationsPreserved(t *testing.T) {
	// Issue #515: shared aliases and abbreviations across files are valid and
	// must survive the merge; only slugs and ids are unique.
	dir := writeTeamsDir(t, map[string]string{
		"a.yaml": "teams:\n  - slug: x\n    name: X\n    short_name: X\n    abbreviation: SH\n    aliases: [Shared, Common]\n",
		"b.yaml": "teams:\n  - slug: y\n    name: Y\n    short_name: Y\n    abbreviation: SH\n    aliases: [Shared, Other]\n",
	})
	c := Config{TeamsFile: dir}
	teams, _, err := c.loadTeamsFromYAML()
	if err != nil {
		t.Fatalf("loadTeamsFromYAML() = %v, want nil (shared aliases/abbreviations are valid)", err)
	}
	if len(teams) != 2 {
		t.Fatalf("len(teams) = %d, want 2", len(teams))
	}
	for _, team := range teams {
		if team.Abbreviation != "SH" {
			t.Errorf("team %s abbreviation = %q, want SH", team.Slug, team.Abbreviation)
		}
	}
}

func TestLoadTeamsFromYAML_AttributionInMultipleFiles(t *testing.T) {
	dir := writeTeamsDir(t, map[string]string{
		"a.yaml": "attribution:\n  background_prefixes: [\"a\"]\nteams:\n  - slug: x\n    name: X\n    short_name: X\n    abbreviation: X\n",
		"b.yaml": "attribution:\n  background_prefixes: [\"b\"]\nteams:\n  - slug: y\n    name: Y\n    short_name: Y\n    abbreviation: Y\n",
	})
	c := Config{TeamsFile: dir}
	_, _, err := c.loadTeamsFromYAML()
	if err == nil {
		t.Fatal("loadTeamsFromYAML() = nil, want error: attribution block defined in multiple files")
	}
	if !contains(err.Error(), "attribution") {
		t.Errorf("error = %q, want mention of attribution", err.Error())
	}
}

func TestLoadTeamsFromYAML_ConflictingLeagueDefaults(t *testing.T) {
	dir := writeTeamsDir(t, map[string]string{
		"a.yaml": "league: nfl\nteams:\n  - slug: x\n    name: X\n    short_name: X\n    abbreviation: X\n",
		"b.yaml": "league: cfl\nteams:\n  - slug: y\n    name: Y\n    short_name: Y\n    abbreviation: Y\n",
	})
	c := Config{TeamsFile: dir}
	_, _, err := c.loadTeamsFromYAML()
	if err == nil {
		t.Fatal("loadTeamsFromYAML() = nil, want error: conflicting league defaults")
	}
	if !contains(err.Error(), "conflicting league defaults") {
		t.Errorf("error = %q, want mention of conflicting league defaults", err.Error())
	}
}

func TestLoadTeamsFromYAML_MalformedFileNamesFile(t *testing.T) {
	dir := writeTeamsDir(t, map[string]string{
		"bad.yaml": "teams: [unclosed\n",
	})
	c := Config{TeamsFile: dir}
	_, _, err := c.loadTeamsFromYAML()
	if err == nil {
		t.Fatal("loadTeamsFromYAML() = nil, want parse error")
	}
	if !contains(err.Error(), "failed to parse teams file") || !contains(err.Error(), "bad.yaml") {
		t.Errorf("error = %q, want it to name the failing file bad.yaml", err.Error())
	}
}

func TestLoadTeamsFromYAML_MissingFieldNamesFile(t *testing.T) {
	dir := writeTeamsDir(t, map[string]string{
		"a.yaml": "teams:\n  - name: No Slug\n    short_name: NS\n    abbreviation: NS\n",
	})
	c := Config{TeamsFile: dir}
	_, _, err := c.loadTeamsFromYAML()
	if err == nil {
		t.Fatal("loadTeamsFromYAML() = nil, want missing slug error")
	}
	if !contains(err.Error(), "a.yaml") {
		t.Errorf("error = %q, want it to name the failing file a.yaml", err.Error())
	}
}

func TestLoadTeamsFromYAML_EmptyDirectoryRejected(t *testing.T) {
	dir := t.TempDir() // no YAML files
	c := Config{TeamsFile: dir}
	_, _, err := c.loadTeamsFromYAML()
	if err == nil {
		t.Fatal("loadTeamsFromYAML() = nil, want error for an empty teams directory")
	}
	if !contains(err.Error(), "no YAML files") {
		t.Errorf("error = %q, want mention of missing YAML files", err.Error())
	}
}

func TestLoadTeamsFromYAML_SingleFileStillWorks(t *testing.T) {
	// Legacy layout: a single YAML file keeps working unchanged.
	path := filepath.Join(t.TempDir(), "teams.yaml")
	content := "league: nfl\nattribution:\n  background_prefixes:\n    - \"per\"\nteams:\n" +
		"  - slug: only\n    name: Only\n    short_name: O\n    abbreviation: O\n"
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
	c := Config{TeamsFile: path}
	teams, rules, err := c.loadTeamsFromYAML()
	if err != nil {
		t.Fatalf("loadTeamsFromYAML() = %v, want nil", err)
	}
	if len(teams) != 1 || teams[0].Slug != "only" {
		t.Fatalf("teams = %+v, want the single file's team", teams)
	}
	if len(rules.BackgroundPrefixes) != 1 || rules.BackgroundPrefixes[0] != "per" {
		t.Errorf("rules.BackgroundPrefixes = %v, want [per]", rules.BackgroundPrefixes)
	}
}

func TestLoadTeamsFromYAML_MissingDirectoryYieldsNoTeams(t *testing.T) {
	c := Config{TeamsFile: filepath.Join(t.TempDir(), "does-not-exist")}
	teams, _, err := c.loadTeamsFromYAML()
	if err != nil {
		t.Fatalf("loadTeamsFromYAML() = %v, want nil for a missing path", err)
	}
	if teams != nil {
		t.Fatalf("teams = %v, want nil", teams)
	}
}
