package domain

import "testing"

func testHeadlineCaser() *HeadlineCaser {
	return NewHeadlineCaser(HeadlineConfig{
		Acronyms:   []string{"NFL", "QB", "AFC", "TDs", "MVP"},
		SmallWords: []string{"a", "and", "at", "for", "in", "of", "the", "to", "vs"},
	})
}

func TestHeadlineCaserClean(t *testing.T) {
	c := testHeadlineCaser()
	tests := []struct {
		name, in, want string
	}{
		{"mixed case untouched", "Chiefs sign RB James Cook to extension", "Chiefs sign RB James Cook to extension"},
		{"all lowercase", "las vegas raiders name new qb for week 13", "Las Vegas Raiders Name New QB for Week 13"},
		{"all uppercase", "NFL MVP RACE: THE CASE FOR JOSH ALLEN", "NFL MVP Race: The Case for Josh Allen"},
		{"digits kept", "49ers vs. rams: three keys to the game", "49ers vs. Rams: Three Keys to the Game"},
		{"acronym possessive", "nfl's playoff picture after week 12", "NFL's Playoff Picture After Week 12"},
		{"initials", "giants turn to j.j. mccarthy at quarterback", "Giants Turn to J.J. Mccarthy at Quarterback"},
		{"hyphen parts", "chiefs-raiders preview and predictions", "Chiefs-Raiders Preview and Predictions"},
		{"html entities decoded", "Aaron Rodgers&#39; former teammates react", "Aaron Rodgers' former teammates react"},
		{"double-escaped entity decoded once", "Who&amp;#39;s next", "Who&#39;s next"},
		{"whitespace collapsed", "  Bills   clinch  AFC East ", "Bills clinch AFC East"},
		{"short title untouched", "nfl news", "nfl news"},
		{"empty", "", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := c.Clean(tt.in); got != tt.want {
				t.Errorf("Clean(%q) = %q; want %q", tt.in, got, tt.want)
			}
		})
	}
}

func TestHeadlineCaserNilOnlyCleansEntities(t *testing.T) {
	var c *HeadlineCaser
	if got := c.Clean("nfl&#39;s  week 12 picks"); got != "nfl's week 12 picks" {
		t.Errorf("nil caser Clean = %q; want entities decoded, casing kept", got)
	}
}

func TestHeadlineCaserIdempotent(t *testing.T) {
	c := testHeadlineCaser()
	once := c.Clean("the afc playoff race heats up in week 13")
	if twice := c.Clean(once); twice != once {
		t.Errorf("Clean is not idempotent: %q -> %q", once, twice)
	}
}

func TestPublisherDisplayName(t *testing.T) {
	resolver := NewStaticSourceResolver(map[string]string{"official-lv": "Las Vegas Raiders"})
	tests := []struct {
		name     string
		resolver SourceNameResolver
		id, url  string
		want     string
	}{
		{"configured source", resolver, "official-lv", "https://www.raiders.com/news/x", "Las Vegas Raiders"},
		{"unknown source uses host", resolver, "official-kc", "https://www.chiefs.com/news/y", "chiefs.com"},
		{"nil resolver uses host", nil, "official-kc", "https://chiefs.com/news/y", "chiefs.com"},
		{"no URL falls back to id", resolver, "old-feed", "", "old-feed"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := PublisherDisplayName(tt.resolver, tt.id, tt.url); got != tt.want {
				t.Errorf("PublisherDisplayName(%q, %q) = %q; want %q", tt.id, tt.url, got, tt.want)
			}
		})
	}
}
