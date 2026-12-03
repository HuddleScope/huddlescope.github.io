package runner

import (
	"bytes"
	"testing"

	"github.com/HuddleScope/huddlescope.github.io/internal/config"
	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
)

// TestEvidenceScorer_ContentTypes (#131): the content_types of
// conf/scoring.yaml reach the export scorer; invalid rules fail the export
// instead of ranking without them, and no rules leave every story ordinary.
func TestEvidenceScorer_ContentTypes(t *testing.T) {
	r := NewRunner(WithOutput(&bytes.Buffer{}), WithErrorOutput(&bytes.Buffer{}))
	cfg := config.Config{ContentTypes: []domain.ContentTypeRule{
		{Name: "mailbag", Multiplier: 0.6, TitlePhrases: []string{"mailbag"}},
	}}
	s, err := r.evidenceScorer(cfg, domain.NewScorer())
	if err != nil {
		t.Fatal(err)
	}
	if got := s.Content.ClassifyArticle(domain.Article{Title: "Mailbag"}); got.Type != "mailbag" {
		t.Errorf("scorer content = %+v; want mailbag", got)
	}

	if s, err := r.evidenceScorer(config.Config{}, domain.NewScorer()); err != nil || s.Content != nil {
		t.Errorf("no rules: content = %v, err = %v", s.Content, err)
	}

	cfg.ContentTypes[0].Multiplier = 0
	if _, err := r.evidenceScorer(cfg, domain.NewScorer()); err == nil {
		t.Error("invalid content types must fail")
	}
}
