package cli

import (
	"strings"
	"testing"

	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
)

// TestLogoCheckJSON (issue #407): the `sources check` logo report.
func TestLogoCheckJSON(t *testing.T) {
	allowed := domain.LogoPolicy{Status: domain.ImagePolicyAllowed, Evidence: "e", AllowedHosts: []string{"img.example.com"}, Delivery: domain.LogoDeliveryRemote}
	sel := domain.LogoReport{Candidates: 2, Selected: &domain.PublisherLogo{URL: "https://img.example.com/l.svg", Provenance: domain.LogoFromAtomLogo},
		Rejected: map[string]int{domain.ImageRejectUnsafeScheme: 1}}
	out := newLogoCheckJSON(allowed, sel)
	if out.Policy != "allowed" || out.Delivery != "remote" || out.URL != "https://img.example.com/l.svg" || out.Provenance != "atom_logo" {
		t.Fatalf("json = %+v", out)
	}
	if s := formatLogoCheck(out); !strings.Contains(s, "https://img.example.com/l.svg from atom_logo") || !strings.Contains(s, "rejected unsafe_scheme") {
		t.Fatalf("text = %q", s)
	}

	none := newLogoCheckJSON(domain.LogoPolicy{}, domain.LogoReport{Candidates: 1, Rejected: map[string]int{domain.ImageRejectPolicyUnknown: 1}})
	if none.URL != "" || none.Delivery != "none" {
		t.Fatalf("json = %+v", none)
	}
	if s := formatLogoCheck(none); !strings.Contains(s, "1 feed-level candidate(s), none admitted (policy unknown)") {
		t.Fatalf("text = %q", s)
	}
}
