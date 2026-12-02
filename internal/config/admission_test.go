package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
)

// Issue #334 (GATE-01): every source declares a valid admission policy;
// configuration loading fails closed on a missing or invalid one.
func TestSourcesAdmissionValidation(t *testing.T) {
	const head = "sources:\n  - id: s\n    name: S\n    url: https://s.example/rss\n"
	cases := map[string]struct {
		body    string
		wantErr string
		want    domain.AdmissionPolicy
	}{
		"missing":                  {head + "    category: national\n", "admission policy is required", ""},
		"invalid":                  {head + "    admission: trusted\n", `invalid admission policy "trusted"`, ""},
		"strict":                   {head + "    admission: strict\n", "", domain.AdmissionStrict},
		"dedicated without reason": {head + "    admission: nfl_dedicated\n", "requires admission_reason", ""},
		"dedicated":                {head + "    admission: nfl_dedicated\n    admission_reason: NFL section feed\n", "", domain.AdmissionNFLDedicated},
		"team without team":        {head + "    admission: team_dedicated\n    admission_reason: team site\n", "requires the team field", ""},
		"team":                     {head + "    team: MIA\n    admission: team_dedicated\n    admission_reason: team site\n", "", domain.AdmissionTeamDedicated},
		"all-sports dedicated": {head + "    category: all-sports\n    admission: nfl_dedicated\n    admission_reason: x\n",
			"not allowed for a mixed-sport source", ""},
		"requires_nfl_filter dedicated": {head + "    verification: requires_nfl_filter\n    admission: nfl_dedicated\n    admission_reason: x\n",
			"not allowed for a mixed-sport source", ""},
	}
	for name, tc := range cases {
		path := filepath.Join(t.TempDir(), "sources.yaml")
		if err := os.WriteFile(path, []byte(tc.body), 0o600); err != nil {
			t.Fatal(err)
		}
		sources, err := (&Config{SourcesFile: path}).loadSourcesFromYAML()
		if tc.wantErr != "" {
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) || !strings.Contains(err.Error(), "(s)") {
				t.Errorf("%s: error = %v, want one naming the source and containing %q", name, err, tc.wantErr)
			}
			continue
		}
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if len(sources) != 1 || sources[0].Admission != tc.want {
			t.Errorf("%s: sources = %+v, want admission %q", name, sources, tc.want)
		}
		if got := (Config{Sources: sources}).ToDomain()[0].Admission; got != tc.want {
			t.Errorf("%s: domain admission = %q, want %q", name, got, tc.want)
		}
	}
}

// TestCommittedSourcesAdmissionAudit (#334): the committed sources file
// declares an explicit policy for every source (enabled or not), every
// dedicated policy records its reason, and the publishers of the December 2,
// 2026 incident are classified strictly.
func TestCommittedSourcesAdmissionAudit(t *testing.T) {
	c := Config{SourcesFile: filepath.Join("..", "..", "conf", "sources.yaml")}
	sources, err := c.loadSourcesFromYAML()
	if err != nil {
		t.Fatalf("committed sources file must load (every source needs a valid admission policy): %v", err)
	}
	byID := map[string]Source{}
	for _, s := range sources {
		byID[s.ID] = s
		if s.Admission == "" {
			t.Errorf("source %s has no admission policy", s.ID)
		}
		if s.Admission.Dedicated() && strings.TrimSpace(s.AdmissionReason) == "" {
			t.Errorf("dedicated source %s records no admission_reason", s.ID)
		}
	}
	// Mixed-content publishers: PFN (NBA/WNBA/college), PFT (MLB/college
	// under /nfl/ URLs), PFF (college), the draft and aggregator sites and
	// every all-sports publisher.
	for _, id := range []string{"pfn", "pft-nbc", "pff", "walterfootball", "yardbarker-nfl", "bbc-american-football",
		"bleacherreport", "sportsillustrated", "frontofficesports", "awfulannouncing", "espn-fantasy"} {
		s, ok := byID[id]
		if !ok {
			t.Errorf("source %s missing from conf/sources.yaml (never delete or rename a source id)", id)
			continue
		}
		if s.Admission != domain.AdmissionStrict {
			t.Errorf("mixed-content source %s has admission %q, want strict", id, s.Admission)
		}
	}
}

// TestPFTStaysDisabledUntilGate02 (#334): the strict policy alone does not
// stop PFT's MLB and college stories, because ruleset 2 lets an /nfl/ URL
// section decide. PFT may only be re-enabled with a ruleset that fixes the
// precedence (GATE-02, #335).
func TestPFTStaysDisabledUntilGate02(t *testing.T) {
	c := Config{
		SourcesFile:   filepath.Join("..", "..", "conf", "sources.yaml"),
		RelevanceFile: filepath.Join("..", "..", "conf", "nfl_relevance.yaml"),
	}
	sources, err := c.loadSourcesFromYAML()
	if err != nil {
		t.Fatal(err)
	}
	if err := c.parseRelevance(); err != nil || c.Relevance == nil {
		t.Fatalf("committed ruleset: %v", err)
	}
	for _, s := range sources {
		if s.ID == "pft-nbc" && s.Enabled && c.Relevance.Version == "2" {
			t.Error("pft-nbc is enabled with ruleset 2, which admits PFT's MLB and college stories (/nfl/ URL precedence); keep it disabled until GATE-02 (#335)")
		}
	}
}
