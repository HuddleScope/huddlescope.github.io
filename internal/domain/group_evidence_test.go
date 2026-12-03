package domain

import (
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"
)

// Story-level evidence tests (issue #341, EVID-02). They run the committed
// conf/evidence.yaml through ResolveGroup and Scorer.Score.

var evidenceBase = time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)

// ev builds an article published minutes after evidenceBase.
func ev(id, source, title, summary, author, url string, minutes int) Article {
	return Article{
		ID: id, SourceID: source, Title: NormalizeTitle(title), DisplayTitle: title,
		Summary: summary, Author: author, URL: url,
		PublishedAt: evidenceBase.Add(time.Duration(minutes) * time.Minute).Format(time.RFC3339),
	}
}

func claimState(t *testing.T, g GroupEvidence, claim string) ClaimEvidence {
	t.Helper()
	for _, c := range g.Claims {
		if c.Claim == claim {
			return c
		}
	}
	t.Fatalf("claim %q not resolved; claims %+v", claim, g.Claims)
	return ClaimEvidence{}
}

// One attributed report plus several reprints stays reported: copies on
// other feeds (same headline, or the same canonical URL with tracking
// parameters) are one report and one origin.
func TestGroupEvidence_ReprintsStayReported(t *testing.T) {
	c := loadEvidenceTestClassifier(t)
	title := "Saints QB Tyler Shough suffers ankle injury, per Ian Rapoport"
	arts := []Article{
		ev("a", "nfl-com", title, "", "Ian Rapoport", "https://nfl.com/news/shough", 0),
		ev("b", "yahoo", title, "", "", "https://sports.yahoo.com/shough-1", 2),
		ev("c", "msn", title, "", "", "https://msn.com/shough-2", 3),
		ev("d", "bleacher", "Shough hurt in Saints loss", "", "", "https://nfl.com/news/shough?utm_source=br", 5),
	}
	g := c.ResolveGroup(arts, nil)
	if g.State != EvidenceReported {
		t.Fatalf("state = %s, want reported (%+v)", g.State, g)
	}
	if g.Reports != 1 || g.Origins != 1 {
		t.Errorf("reports/origins = %d/%d, want 1/1", g.Reports, g.Origins)
	}
	if !hasReason(g.Reasons, EvidenceReasonCopiesCollapsed) {
		t.Errorf("reasons %v lack %s", g.Reasons, EvidenceReasonCopiesCollapsed)
	}
	if hasReason(g.Reasons, EvidenceReasonIndependentCorroboration) {
		t.Errorf("copies must not corroborate: %v", g.Reasons)
	}
}

// Reports that cite the same journalist are one origin, whatever their
// feeds, bylines or headlines.
func TestGroupEvidence_SameJournalistIsOneOrigin(t *testing.T) {
	c := loadEvidenceTestClassifier(t)
	arts := []Article{
		ev("a", "cbs", "Shough suffers ankle injury, per NFL Network's Ian Rapoport", "", "Jordan Dajani", "https://cbs.com/a", 0),
		ev("b", "si", "Saints QB Shough injured in loss, per Ian Rapoport", "", "Pat Doe", "https://si.com/b", 10),
	}
	g := c.ResolveGroup(arts, nil)
	if got := claimState(t, g, "injury"); got.State != EvidenceReported || got.Origins != 1 {
		t.Fatalf("injury = %+v, want reported from one origin", got)
	}
	if !hasReason(g.Reasons, EvidenceReasonSingleOrigin) {
		t.Errorf("reasons %v lack %s", g.Reasons, EvidenceReasonSingleOrigin)
	}
}

// Different feeds or domains alone are not independence: reports that name
// nobody are unknown origins and never corroborate.
func TestGroupEvidence_UnknownOriginIsNotIndependent(t *testing.T) {
	c := loadEvidenceTestClassifier(t)
	arts := []Article{
		ev("a", "site-a", "Shough reportedly injured in practice", "", "", "https://a.com/1", 0),
		ev("b", "site-b", "Saints QB Shough reportedly hurt at practice Wednesday", "", "", "https://b.com/2", 5),
		ev("c", "site-c", "Shough injury: Saints QB reportedly hurt", "", "", "https://c.com/3", 9),
	}
	g := c.ResolveGroup(arts, nil)
	if g.State != EvidenceReported {
		t.Fatalf("state = %s, want reported", g.State)
	}
	if got := claimState(t, g, "injury"); got.Origins != 0 || got.Reports != 3 {
		t.Errorf("injury = %+v, want 3 reports and no identified origin", got)
	}
	if !hasReason(g.Reasons, EvidenceReasonUnknownOrigin) {
		t.Errorf("reasons %v lack %s", g.Reasons, EvidenceReasonUnknownOrigin)
	}
}

// One outlet's feeds are one origin, through the configured publication.
func TestGroupEvidence_OutletFeedsAreOneOrigin(t *testing.T) {
	c := loadEvidenceTestClassifier(t)
	arts := []Article{
		ev("a", "pff-saints", "Shough injured, per Mike Renner", "", "Mike Renner", "https://pff.com/a", 0),
		ev("b", "pff-nfl", "Saints QB Shough hurt in loss", "", "Sam Monson", "https://pff.com/b", 5),
	}
	outlets := NewOutletResolver([]FeedSource{{ID: "pff-saints", Publication: "PFF"}, {ID: "pff-nfl", Publication: "PFF"}})
	if g := c.ResolveGroup(arts, outlets); g.State != EvidenceReported || g.Origins != 1 {
		t.Fatalf("one outlet: state %s, origins %d; want reported, 1", g.State, g.Origins)
	}
	if g := c.ResolveGroup(arts, nil); g.State != EvidenceCorroborated {
		t.Fatalf("without the outlet map the two bylines are independent: state %s", g.State)
	}
}

// Independent identified origins corroborate the same claim; an official
// confirmation of that claim confirms it.
func TestGroupEvidence_CorroborationAndConfirmation(t *testing.T) {
	c := loadEvidenceTestClassifier(t)
	a := ev("a", "nfl-com", "Shough suffers ankle injury, per Ian Rapoport", "", "Ian Rapoport", "https://nfl.com/a", 0)
	b := ev("b", "espn", "Saints QB Shough injured, ESPN's Adam Schefter reported", "", "Adam Schefter", "https://espn.com/b", 20)
	g := c.ResolveGroup([]Article{a, b}, nil)
	if g.State != EvidenceCorroborated || !hasReason(g.Reasons, EvidenceReasonIndependentCorroboration) {
		t.Fatalf("state = %s %v, want corroborated", g.State, g.Reasons)
	}
	off := ev("c", "saints", "Saints confirm Shough ankle injury", "", "", "https://neworleanssaints.com/c", 60)
	g = c.ResolveGroup([]Article{a, b, off}, nil)
	if g.State != EvidenceConfirmed {
		t.Fatalf("state = %s, want confirmed", g.State)
	}
}

// Confirming one claim never confirms another, and "multiple weeks" never
// corroborates a season-ending absence.
func TestGroupEvidence_ClaimsAreDistinct(t *testing.T) {
	c := loadEvidenceTestClassifier(t)
	arts := []Article{
		ev("a", "cbs", "Shough suffers season-ending ankle injury, per Ian Rapoport", "", "Ian Rapoport", "https://cbs.com/a", 0),
		ev("b", "espn", "Shough expected to miss multiple weeks with ankle injury, Adam Schefter reported", "", "Adam Schefter", "https://espn.com/b", 30),
		ev("c", "saints", "Saints confirm Shough ankle injury", "", "", "https://neworleanssaints.com/c", 60),
	}
	g := c.ResolveGroup(arts, nil)
	if got := claimState(t, g, "injury"); got.State != EvidenceConfirmed {
		t.Errorf("injury = %s, want confirmed", got.State)
	}
	if got := claimState(t, g, "absence_season"); got.State != EvidenceReported || got.Origins != 1 {
		t.Errorf("absence_season = %+v, want reported from one origin", got)
	}
	if got := claimState(t, g, "absence_weeks"); got.State != EvidenceReported {
		t.Errorf("absence_weeks = %s, want reported", got.State)
	}
	// The lead article claims a season-ending absence, which nobody
	// corroborated: the story is reported, not confirmed.
	if g.State != EvidenceReported || !hasReason(g.Reasons, EvidenceReasonClaimsDiffer) {
		t.Fatalf("state = %s %v, want reported with claims_differ", g.State, g.Reasons)
	}
	if !reflect.DeepEqual(g.LeadClaims, []string{"absence_season", "injury"}) {
		t.Errorf("lead claims = %v", g.LeadClaims)
	}
}

// A rumor followed by independent reporting escalates; the story does not
// keep its first article's label.
func TestGroupEvidence_RumorThenCorroboration(t *testing.T) {
	c := loadEvidenceTestClassifier(t)
	rumor := ev("a", "blog", "Trade rumors: Saints linked to Shough trade", "", "", "https://blog.com/a", 0)
	g := c.ResolveGroup([]Article{rumor}, nil)
	if g.State != EvidenceUnverified {
		t.Fatalf("rumor alone = %s, want unverified", g.State)
	}
	one := ev("b", "nfl-com", "Saints agree to Shough trade, per Ian Rapoport", "", "Ian Rapoport", "https://nfl.com/b", 60)
	if g = c.ResolveGroup([]Article{rumor, one}, nil); g.State != EvidenceReported {
		t.Fatalf("rumor + one report = %s, want reported", g.State)
	}
	two := ev("c", "espn", "Saints finalize Shough trade, Adam Schefter reported", "", "Adam Schefter", "https://espn.com/c", 90)
	if g = c.ResolveGroup([]Article{rumor, one, two}, nil); g.State != EvidenceCorroborated {
		t.Fatalf("rumor + two independent reports = %s, want corroborated", g.State)
	}
	off := ev("d", "saints", "Saints announce Shough trade", "", "", "https://neworleanssaints.com/d", 120)
	if g = c.ResolveGroup([]Article{rumor, one, two, off}, nil); g.State != EvidenceConfirmed {
		t.Fatalf("with official announcement = %s, want confirmed", g.State)
	}
}

// A later correction or denial downgrades the claim; a later official
// confirmation supersedes the dispute. A story that starts with a denial is
// reporting the denial.
func TestGroupEvidence_CorrectionsAndDisputes(t *testing.T) {
	c := loadEvidenceTestClassifier(t)
	rep := ev("a", "cbs", "Shough suffers ankle injury, per Ian Rapoport", "", "Ian Rapoport", "https://cbs.com/a", 0)
	rep2 := ev("b", "espn", "Saints QB Shough injured, Adam Schefter reported", "", "Adam Schefter", "https://espn.com/b", 10)
	retract := ev("c", "cbs", "CBS Sports retracted its report on Shough", "", "", "https://cbs.com/c", 60)
	g := c.ResolveGroup([]Article{rep, rep2, retract}, nil)
	if g.State != EvidenceUnverified || !hasReason(g.Reasons, EvidenceReasonClaimDisputed) {
		t.Fatalf("after retraction = %s %v, want unverified with claim_disputed", g.State, g.Reasons)
	}
	off := ev("d", "saints", "Saints confirm Shough ankle injury", "", "", "https://neworleanssaints.com/d", 120)
	g = c.ResolveGroup([]Article{rep, rep2, retract, off}, nil)
	if g.State != EvidenceConfirmed || !hasReason(g.Reasons, EvidenceReasonDisputeSuperseded) {
		t.Fatalf("confirmation after dispute = %s %v, want confirmed with dispute_superseded", g.State, g.Reasons)
	}
	late := ev("e", "saints", "Saints denied reports of a Shough injury", "", "", "https://neworleanssaints.com/e", 180)
	g = c.ResolveGroup([]Article{rep, rep2, off, late}, nil)
	if g.State != EvidenceUnverified {
		t.Fatalf("denial after confirmation = %s, want unverified", g.State)
	}
	denial := ev("f", "si", "Saints shot down trade rumors involving Shough, Moore said", "", "", "https://si.com/f", 0)
	if g = c.ResolveGroup([]Article{denial}, nil); g.State != EvidenceReported {
		t.Fatalf("a denial story = %s, want reported", g.State)
	}
}

// Identical article sets give identical results, scores and notes in every
// order: all permutations, including a first rumor followed by
// corroboration.
func TestGroupEvidence_OrderIndependent(t *testing.T) {
	c := loadEvidenceTestClassifier(t)
	arts := []Article{
		ev("a", "blog", "Trade rumors: Saints linked to Shough trade", "", "", "https://blog.com/a", 0),
		ev("b", "nfl-com", "Saints agree to Shough trade, per Ian Rapoport", "", "Ian Rapoport", "https://nfl.com/b", 60),
		ev("c", "yahoo", "Saints agree to Shough trade, per Ian Rapoport", "", "", "https://yahoo.com/c", 61),
		ev("d", "espn", "Saints finalize Shough trade, Adam Schefter reported", "", "Adam Schefter", "https://espn.com/d", 90),
		ev("e", "cbs", "Shough season-ending injury rumor addressed by Saints", "", "", "https://cbs.com/e", 90),
	}
	now := evidenceBase.Add(3 * time.Hour)
	s := NewScorer().WithTime(now).WithEvidence(c)
	var want GroupEvidence
	var wantScore ScoreBreakdown
	n := 0
	permute(arts, 0, func(p []Article) {
		group := StoryGroup{ID: "g", Articles: append([]Article(nil), p...), FirstPublishedAt: evidenceBase}
		got := c.ResolveGroup(group.Articles, nil)
		sb := s.Score(group)
		if n == 0 {
			want, wantScore = got, sb
			if got.State != EvidenceCorroborated {
				t.Fatalf("state = %s, want corroborated (%+v)", got.State, got)
			}
		} else {
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("permutation %d: %+v\nwant %+v", n, got, want)
			}
			if !reflect.DeepEqual(sb, wantScore) {
				t.Fatalf("permutation %d: score %+v\nwant %+v", n, sb, wantScore)
			}
		}
		n++
	})
	if n != 120 {
		t.Fatalf("tested %d permutations, want 120", n)
	}
}

func permute(a []Article, k int, f func([]Article)) {
	if k == len(a) {
		f(a)
		return
	}
	for i := k; i < len(a); i++ {
		a[k], a[i] = a[i], a[k]
		permute(a, k+1, f)
		a[k], a[i] = a[i], a[k]
	}
}

// A high-volume syndicated story gains neither confidence nor ranking from
// copies: one report on ten feeds scores like the report alone.
func TestScorer_SyndicatedCopiesGainNothing(t *testing.T) {
	c := loadEvidenceTestClassifier(t)
	now := evidenceBase.Add(time.Hour)
	s := NewScorer().WithTime(now).WithEvidence(c)
	title := "Saints QB Tyler Shough suffers ankle injury, per Ian Rapoport"
	single := StoryGroup{ID: "one", FirstPublishedAt: evidenceBase,
		Articles: []Article{ev("a", "nfl-com", title, "", "Ian Rapoport", "https://nfl.com/a", 0)}}
	many := StoryGroup{ID: "many", FirstPublishedAt: evidenceBase, Articles: append([]Article(nil), single.Articles...)}
	for i := 1; i < 10; i++ {
		many.Articles = append(many.Articles, ev(fmt.Sprintf("c%d", i), fmt.Sprintf("feed-%d", i), title, "", "", fmt.Sprintf("https://feed%d.com/x", i), i))
	}
	one, lots := s.Score(single), s.Score(many)
	if lots.TotalScore != one.TotalScore || lots.SourceDiversityScore != one.SourceDiversityScore || lots.MomentumScore != one.MomentumScore {
		t.Fatalf("copies changed the score: %.2f (div %.1f mom %.1f) vs %.2f (div %.1f mom %.1f)",
			lots.TotalScore, lots.SourceDiversityScore, lots.MomentumScore, one.TotalScore, one.SourceDiversityScore, one.MomentumScore)
	}
	if lots.EvidenceLevel != EvidenceReported {
		t.Fatalf("copies changed the evidence: %s", lots.EvidenceLevel)
	}
	if !strings.Contains(strings.Join(lots.Notes, "\n"), "copies collapsed: 10 recent articles are 1 distinct reports") {
		t.Errorf("notes lack the copy explanation: %v", lots.Notes)
	}
}

// Corroboration and confirmation never raise the score above reported:
// confidence is not a ranking bonus.
func TestScorer_ConfidenceIsNotARankingBonus(t *testing.T) {
	p := DefaultScorePolicy()
	if p.EvidenceMultiplierConfirmed != p.EvidenceMultiplierReported ||
		p.EvidenceMultiplierCorroborated != p.EvidenceMultiplierReported ||
		p.EvidenceMultiplierUnknown != p.EvidenceMultiplierReported {
		t.Fatalf("multipliers must be neutral except unverified: %+v", p)
	}
	if p.EvidenceMultiplierUnverified >= p.EvidenceMultiplierReported {
		t.Fatalf("unverified must be demoted: %+v", p)
	}
}

func TestGroupEvidence_NilClassifierAndEmpty(t *testing.T) {
	var c *EvidenceClassifier
	title := "Saints QB Tyler Shough suffers ankle injury"
	g := c.ResolveGroup([]Article{
		ev("a", "x", title, "", "", "https://x.com/a", 0),
		ev("b", "y", title, "", "", "https://y.com/b", 1),
	}, nil)
	if g.State != EvidenceUnknown || !hasReason(g.Reasons, EvidenceReasonNoRuleset) || g.Reports != 1 {
		t.Fatalf("nil classifier = %+v", g)
	}
	if g := c.ResolveGroup(nil, nil); g.State != EvidenceUnknown || g.Reasons[0] != EvidenceReasonNoMetadata {
		t.Fatalf("empty = %+v", g)
	}
}

func TestEvidenceClaims_Detection(t *testing.T) {
	c := loadEvidenceTestClassifier(t)
	cases := []struct {
		title string
		want  []string
	}{
		{"Shough suffers season-ending ankle injury", []string{"absence_season", "injury"}},
		{"Shough out for the season", []string{"absence_season"}},
		{"Shough to miss multiple weeks", []string{"absence_weeks"}},
		{"Spencer Rattler will start Sunday as Saints bench Shough", []string{"replacement_starter"}},
		{"Shough expected to return next week", []string{"prognosis"}},
		{"Saints sign QB Evan Cole", []string{"signing"}},
		{"Saints beat Falcons 24-17", []string{ClaimEvent}},
		// Quoted words are someone else's words.
		{`Moore: "He's out for the season" was a joke`, []string{ClaimEvent}},
	}
	for _, tc := range cases {
		if got := c.Claims(EvidenceInput{Title: tc.title}); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%q claims = %v, want %v", tc.title, got, tc.want)
		}
	}
}

// TestGroupEvidence_OneReporterManyOutlets (issue #344, the Tyler Shough
// incident): many outlets repeat one journalist's report and some name
// nobody. The story is reported, explained as single_origin (every named
// report traces back to Pelissero) and unknown_origin, never corroborated.
func TestGroupEvidence_OneReporterManyOutlets(t *testing.T) {
	c := loadEvidenceTestClassifier(t)
	arts := []Article{
		ev("a", "nfltraderrumors", "Saints QB Tyler Shough out indefinitely", "Tom Pelissero reports Shough has an AC joint injury.", "", "https://nfltr.example/a", 0),
		ev("b", "pft-nbc", "Report: Tyler Shough out indefinitely with AC joint sprain", "Per NFL Network's Tom Pelissero.", "", "https://pft.example/b", 4),
		ev("c", "sportsnet", "Report: Saints quarterback Tyler Shough out indefinitely", "Shough was hurt against the Bengals, NFL Network's Tom Pelissero reported.", "", "https://sn.example/c", 45),
		ev("d", "yahoo", "Saints QB Tyler Shough reportedly out indefinitely due to shoulder injury", "", "", "https://yahoo.example/d", 2),
	}
	g := c.ResolveGroup(arts, nil)
	injury := claimState(t, g, "injury")
	if g.State != EvidenceReported || injury.Origins != 1 {
		t.Fatalf("state %s, injury %+v; want reported from one identified origin", g.State, injury)
	}
	for _, r := range []string{EvidenceReasonSingleOrigin, EvidenceReasonUnknownOrigin} {
		if !hasReason(injury.Reasons, r) {
			t.Errorf("injury reasons %v lack %s", injury.Reasons, r)
		}
	}
	for _, r := range []string{EvidenceReasonIndependentCorroboration, EvidenceReasonSpeculation} {
		if hasReason(g.Reasons, r) {
			t.Errorf("story reasons %v must not contain %s", g.Reasons, r)
		}
	}
}

// TestGroupEvidence_UnconfirmedIsNotSpeculation (issue #344): a claim that
// is unverified only because nobody confirmed it is unverified, but never
// explained as speculation; a real rumor still is.
func TestGroupEvidence_UnconfirmedIsNotSpeculation(t *testing.T) {
	c := loadEvidenceTestClassifier(t)
	g := c.ResolveGroup([]Article{ev("a", "cbs", "Bears have not confirmed Andre Wills' hamstring injury", "", "", "https://cbs.example/a", 0)}, nil)
	if g.State != EvidenceUnverified || hasReason(g.Reasons, EvidenceReasonSpeculation) || !hasReason(g.Reasons, EvidenceReasonNegatedConfirmation) {
		t.Errorf("not confirmed: state %s reasons %v; want unverified, negated_confirmation, no speculation", g.State, g.Reasons)
	}
	g = c.ResolveGroup([]Article{ev("b", "nfltr", "Trade rumors: Saints linked to Cole Brennan", "", "", "https://nfltr.example/b", 0)}, nil)
	if g.State != EvidenceUnverified || !hasReason(g.Reasons, EvidenceReasonSpeculation) {
		t.Errorf("rumor: state %s reasons %v; want unverified with speculation", g.State, g.Reasons)
	}
}

func TestEvidenceRules_ClaimKindValidation(t *testing.T) {
	base := func() EvidenceRules { return EvidenceRules{Version: "t"} }
	bad := []map[string][]string{
		{ClaimEvent: {"x"}},
		{"Injury": {"injury"}},
		{"injury": {}},
		{"injury": {"  "}},
		{"injury": {"hurt"}, "pain": {"hurt"}},
	}
	for _, k := range bad {
		r := base()
		r.ClaimKinds = k
		if _, err := NewEvidenceClassifier(r, nil); err == nil {
			t.Errorf("claim kinds %v accepted", k)
		}
	}
	r := base()
	r.ClaimKinds = map[string][]string{"injury": {"hurt"}}
	if _, err := NewEvidenceClassifier(r, nil); err != nil {
		t.Errorf("valid claim kinds rejected: %v", err)
	}
}

// The retraction reason never changes an article's own state.
func TestEvidence_RetractionIsInformational(t *testing.T) {
	c := loadEvidenceTestClassifier(t)
	got := c.Classify(EvidenceInput{Title: "CBS Sports retracted its Shough report, per Ian Rapoport"})
	if got.State != EvidenceReported || !hasReason(got.Reasons, EvidenceReasonRetraction) {
		t.Fatalf("got %+v", got)
	}
}
