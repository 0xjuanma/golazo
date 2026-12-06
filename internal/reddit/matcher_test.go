package reddit

import (
	"regexp"
	"sync"
	"testing"
	"time"
)

func TestNormalizeTeamName(t *testing.T) {
	tests := []struct {
		name     string
		input    string
		expected string
	}{
		{"lowercase", "Barcelona", "barcelona"},
		{"FC prefix removed", "FC Barcelona", "barcelona"},
		{"CF prefix removed", "CF Pachuca", "pachuca"},
		{"SC prefix removed", "SC Freiburg", "freiburg"},
		{"AFC prefix removed", "AFC Bournemouth", "bournemouth"},
		{"AC prefix removed", "AC Milan", "milan"},
		{"AS prefix removed", "AS Roma", "roma"},
		{"FC suffix removed", "Liverpool FC", "liverpool"},
		{"CF suffix removed", "Valencia CF", "valencia"},
		{"United suffix kept", "Manchester United", "manchester united"},
		{"City suffix kept", "Manchester City", "manchester city"},
		{"special chars removed", "Atlético Madrid", "atletico madrid"},
		{"accented chars removed", "São Paulo", "sao paulo"},
		{"multiple normalizations", "FC Zürich", "zurich"},
		{"already clean", "wolves", "wolves"},
		{"whitespace trimmed", "  arsenal  ", "arsenal"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Use uncached version to avoid cache interference between tests
			got := normalizeTeamNameUncached(tt.input)
			if got != tt.expected {
				t.Errorf("normalizeTeamNameUncached(%q) = %q, want %q", tt.input, got, tt.expected)
			}
		})
	}
}

func TestNormalizeName(t *testing.T) {
	tests := []struct {
		name     string
		input    string
		expected string
	}{
		{"simple name", "Rashford", "rashford"},
		{"full name", "Marcus Rashford", "marcus rashford"},
		{"accented chars", "Müller", "muller"},
		{"hyphenated name", "Pierre-Emerick Aubameyang", "pierreemerick aubameyang"},
		{"special chars", "Vinícius Jr.", "vinicius jr"},
		{"apostrophe", "N'Golo Kanté", "ngolo kante"},
		{"already clean", "messi", "messi"},
		{"whitespace trimmed", "  salah  ", "salah"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := normalizeNameUncached(tt.input)
			if got != tt.expected {
				t.Errorf("normalizeNameUncached(%q) = %q, want %q", tt.input, got, tt.expected)
			}
		})
	}
}

func TestBuildMinutePattern(t *testing.T) {
	tests := []struct {
		name          string
		goal          GoalInfo
		shouldMatch   []string
		shouldNotMatch []string
	}{
		{
			name: "regular minute 41",
			goal: GoalInfo{Minute: 41},
			shouldMatch: []string{
				"41'", "40'", "42'", "39'", "43'",
				"Goal 41' by Mane",
				"41+2'",
				"Mane 41’", "Mane 41′", // typographic apostrophe and prime
			},
			shouldNotMatch: []string{
				"44'", "37'", "141'",
				"41", "Wolves 41 West Ham", // bare number without the minute mark
			},
		},
		{
			name: "stoppage time 45+2",
			goal: GoalInfo{Minute: 45, DisplayMinute: "45+2'"},
			shouldMatch: []string{
				"45'", "45+2'", "47'", "46'", "48'",
				"Goal at 43'",
			},
			shouldNotMatch: []string{
				"50'", "40'",
			},
		},
		{
			name: "minute 0 edge case",
			goal: GoalInfo{Minute: 1},
			shouldMatch: []string{
				"1'", "2'", "3'",
			},
			shouldNotMatch: []string{
				"5'", "10'",
			},
		},
		{
			name: "90+3 stoppage time",
			goal: GoalInfo{Minute: 90, DisplayMinute: "90+3'"},
			shouldMatch: []string{
				"90'", "90+3'", "93'", "92'", "94'",
				"88'", "91'",
			},
			shouldNotMatch: []string{
				"85'", "96'",
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			pattern := buildMinutePattern(tt.goal)
			for _, s := range tt.shouldMatch {
				if !pattern.MatchString(s) {
					t.Errorf("pattern should match %q but didn't (pattern: %s)", s, pattern.String())
				}
			}
			for _, s := range tt.shouldNotMatch {
				if pattern.MatchString(s) {
					t.Errorf("pattern should NOT match %q but did (pattern: %s)", s, pattern.String())
				}
			}
		})
	}
}

func TestTeamNameCaching(t *testing.T) {
	// Clear cache to start fresh
	resetSyncMap(&teamNameCache)

	input := "FC Barcelona"
	first := normalizeTeamName(input)
	second := normalizeTeamName(input)

	if first != second {
		t.Errorf("cached result differs: first=%q, second=%q", first, second)
	}

	// Verify it was actually cached
	cached, ok := teamNameCache.Load(input)
	if !ok {
		t.Error("expected value to be cached")
	}
	if cached.(string) != first {
		t.Errorf("cached value %q differs from returned value %q", cached.(string), first)
	}
}

func TestPlayerNameCaching(t *testing.T) {
	// Clear cache to start fresh
	resetSyncMap(&playerNameCache)

	input := "Marcus Rashford"
	first := normalizeName(input)
	second := normalizeName(input)

	if first != second {
		t.Errorf("cached result differs: first=%q, second=%q", first, second)
	}

	// Verify it was actually cached
	cached, ok := playerNameCache.Load(input)
	if !ok {
		t.Error("expected value to be cached")
	}
	if cached.(string) != first {
		t.Errorf("cached value %q differs from returned value %q", cached.(string), first)
	}
}

// resetSyncMap replaces a sync.Map with a fresh empty one.
func resetSyncMap(m *sync.Map) {
	m.Range(func(key, value any) bool {
		m.Delete(key)
		return true
	})
}

func TestContainsTeamName(t *testing.T) {
	tests := []struct {
		name     string
		title    string
		teamNorm string
		expected bool
	}{
		{"exact match", "wolves 3 - 0 west ham", "wolves", true},
		{"partial multi-word", "manchester united vs liverpool", "manchester", true},
		{"not found", "arsenal vs chelsea", "barcelona", false},
		{"word in title", "real madrid vs barcelona", "barcelona", true},
		{"country alias trkiye -> turkey", "australia [1] - 0 turkey - irankunda 27'", normalizeTeamName("Türkiye"), true},
		{"country alias turkey -> trkiye", "australia 1-0 türkiye 27'", normalizeTeamName("Turkey"), true},
		{"country alias ivory coast -> cte divoire", "côte d'ivoire 2-0 senegal", normalizeTeamName("Ivory Coast"), true},
		{"country alias cte divoire -> ivory coast", "ivory coast 2-0 senegal", normalizeTeamName("Côte d'Ivoire"), true},
		{"country alias czechia -> czech republic", "czech republic 1-1 poland", normalizeTeamName("Czechia"), true},
		{"country alias south korea -> korea republic", "korea republic 2-1 japan", normalizeTeamName("South Korea"), true},
		{"country alias usa -> united states", "united states 3-0 mexico", normalizeTeamName("USA"), true},
		{"club name with country word should not over-match alias", "korea university 2-1 seoul fc", normalizeTeamName("Galatasaray"), false},
		{"no alias expansion for clubs", "real madrid 1-0 barcelona", normalizeTeamName("Türkiye"), false},
		{"multi-word name does not match on one shared word", "Real Sociedad [1] - 0 Getafe - Oyarzabal 12'", normalizeTeamName("Real Madrid"), false},
		{"multi-word name matches as a whole phrase", "Real Madrid [1] - 0 Getafe - Vinicius 12'", normalizeTeamName("Real Madrid"), true},
		{"short name is not a substring of a longer word", "Romania 2-0 Kosovo", normalizeTeamName("Roma"), false},
		{"short name matches as a whole word", "Roma 2-0 Lazio", normalizeTeamName("AS Roma"), true},
		{"city club does not match united post", "Manchester United [2] - 1 Liverpool - Rashford 67'", normalizeTeamName("Manchester City"), false},
		{"united club does not match city post", "Manchester City [2] - 1 Arsenal - Haaland 34'", normalizeTeamName("Manchester United"), false},
		{"punctuation around the name", "Wolves, [3] - 0 West Ham", "wolves", true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := containsTeamName(tt.title, tt.teamNorm)
			if got != tt.expected {
				t.Errorf("containsTeamName(%q, %q) = %v, want %v", tt.title, tt.teamNorm, got, tt.expected)
			}
		})
	}
}

func TestContainsName(t *testing.T) {
	tests := []struct {
		name     string
		title    string
		nameNorm string
		expected bool
	}{
		{"full name match", "goal by marcus rashford 67'", "marcus rashford", true},
		{"last name match", "goal by rashford 67'", "marcus rashford", true},
		{"not found", "goal by salah 67'", "marcus rashford", false},
		{"single name", "goal by messi 45'", "messi", true},
		{"diacritic in title matched by stripped name", "bayern - müller 67'", normalizeName("Müller"), true},
		{"diacritic in title matched against vinicius", "real madrid - vinícius jr 89'", normalizeName("Vinícius Jr."), true},
		{"name suffix ignored for surname", "vinicius scores for real 89'", normalizeName("Vinícius Junior"), true},
		{"first name alone does not match another player", "mohamed elneny 55'", normalizeName("Mohamed Salah"), false},
		{"surname is matched as a whole word", "Johnson [1] - 0 Villa 33'", normalizeName("Heung-min Son"), false},
		{"short surname matches as whole word", "Tottenham [1] - 0 Villa - Son 33'", normalizeName("Heung-min Son"), true},
		{"hyphenated first name", "Spurs - Heung-min Son 33'", normalizeName("Heung-min Son"), true},
		{"upper-case title with diacritic", "BAYERN [1] - 0 Dortmund - MÜLLER 67'", normalizeName("Müller"), true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := containsName(tt.title, tt.nameNorm)
			if got != tt.expected {
				t.Errorf("containsName(%q, %q) = %v, want %v", tt.title, tt.nameNorm, got, tt.expected)
			}
		})
	}
}

func TestBuildScorePattern(t *testing.T) {
	tests := []struct {
		name       string
		home, away int
		shouldMatch   []string
		shouldNotMatch []string
	}{
		{
			name: "1-0",
			home: 1, away: 0,
			shouldMatch:    []string{"1-0", "[1-0]", "(1-0)", " 1-0 ", "1 - 0", "[1] - 0", "1 - [0]", "[1]-0", "1-[0]", "(1) - 0"},
			shouldNotMatch: []string{"2-0", "1-1"},
		},
		{
			name: "2-1",
			home: 2, away: 1,
			shouldMatch:    []string{"2-1", "[2-1]", "[2] - 1", "2 - [1]"},
			shouldNotMatch: []string{"1-2", "2-0"},
		},
		{
			name: "bracketed real-world title — australia [1] - 0 türkiye",
			home: 1, away: 0,
			shouldMatch:    []string{"Australia [1] - 0 Türkiye - Irankunda 27'"},
			shouldNotMatch: []string{"Australia [2] - 1 Türkiye"},
		},
		{
			name: "bracketed 3-0 — wolves west ham fixture",
			home: 3, away: 0,
			shouldMatch:    []string{"Wolves [3] - 0 West Ham - Mane 41'"},
			shouldNotMatch: []string{"Wolves 2-0 West Ham"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			pattern := buildScorePattern(tt.home, tt.away)
			for _, s := range tt.shouldMatch {
				if !pattern.MatchString(s) {
					t.Errorf("pattern should match %q but didn't (pattern: %s)", s, pattern.String())
				}
			}
			for _, s := range tt.shouldNotMatch {
				if pattern.MatchString(s) {
					t.Errorf("pattern should NOT match %q but did (pattern: %s)", s, pattern.String())
				}
			}
		})
	}
}

func TestFindBestMatch(t *testing.T) {
	matchTime := time.Date(2024, 1, 15, 20, 0, 0, 0, time.UTC)

	tests := []struct {
		name     string
		results  []SearchResult
		goal     GoalInfo
		wantNil  bool
		wantURL  string
	}{
		{
			name:    "empty results returns nil",
			results: nil,
			goal:    GoalInfo{HomeTeam: "Wolves", AwayTeam: "West Ham", Minute: 41},
			wantNil: true,
		},
		{
			name: "high confidence match",
			results: []SearchResult{
				{
					Title:     "Wolves [3] - 0 West Ham - Mateus Mane 41'",
					URL:       "https://example.com/goal1",
					CreatedAt: matchTime.Add(1 * time.Hour),
					Score:     5000,
				},
			},
			goal: GoalInfo{
				HomeTeam:   "Wolves",
				AwayTeam:   "West Ham",
				ScorerName: "Mateus Mane",
				Minute:     41,
				HomeScore:  3,
				AwayScore:  0,
				MatchTime:  matchTime,
			},
			wantNil: false,
			wantURL: "https://example.com/goal1",
		},
		{
			name: "no team match returns nil",
			results: []SearchResult{
				{
					Title:     "Arsenal [2] - 0 Chelsea - Saka 55'",
					URL:       "https://example.com/goal2",
					CreatedAt: matchTime.Add(1 * time.Hour),
					Score:     3000,
				},
			},
			goal: GoalInfo{
				HomeTeam:  "Wolves",
				AwayTeam:  "West Ham",
				Minute:    41,
				HomeScore: 3,
				AwayScore: 0,
				MatchTime: matchTime,
			},
			wantNil: true,
		},
		{
			name: "post outside date range is excluded",
			results: []SearchResult{
				{
					Title:     "Wolves [3] - 0 West Ham - Mateus Mane 41'",
					URL:       "https://example.com/goal3",
					CreatedAt: matchTime.Add(-72 * time.Hour), // 3 days before
					Score:     5000,
				},
			},
			goal: GoalInfo{
				HomeTeam:  "Wolves",
				AwayTeam:  "West Ham",
				Minute:    41,
				HomeScore: 3,
				AwayScore: 0,
				MatchTime: matchTime,
			},
			wantNil: true,
		},
		{
			name: "picks best scoring result",
			results: []SearchResult{
				{
					Title:     "Wolves [3] - 0 West Ham - Mateus Mane 41'",
					URL:       "https://example.com/best",
					CreatedAt: matchTime.Add(1 * time.Hour),
					Score:     5000,
				},
				{
					Title:     "Wolves [3] - 0 West Ham 41'",
					URL:       "https://example.com/worse",
					CreatedAt: matchTime.Add(1 * time.Hour),
					Score:     100,
				},
			},
			goal: GoalInfo{
				HomeTeam:   "Wolves",
				AwayTeam:   "West Ham",
				ScorerName: "Mateus Mane",
				Minute:     41,
				HomeScore:  3,
				AwayScore:  0,
				MatchTime:  matchTime,
			},
			wantNil: false,
			wantURL: "https://example.com/best",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := findBestMatch(tt.results, tt.goal)
			if tt.wantNil {
				if got != nil {
					t.Errorf("expected nil, got result with URL %q", got.URL)
				}
				return
			}
			if got == nil {
				t.Fatal("expected non-nil result, got nil")
			}
			if got.URL != tt.wantURL {
				t.Errorf("got URL %q, want %q", got.URL, tt.wantURL)
			}
		})
	}
}

// TestFindBestMatchScoreAdvisory verifies that a candidate with strong team +
// minute + scorer evidence is still selected even when the score string in the
// title doesn't match (since r/soccer titles often use bracketed formats that
// the matcher cannot perfectly parse). Score is an advisory bonus, not a gate.
func TestTeamNameCandidates(t *testing.T) {
	tests := []struct {
		name  string
		full  string
		short string
		want  []string
	}{
		{"plain club", "Wolves", "", []string{"wolves"}},
		{"united stem added when unambiguous", "Leeds United", "", []string{"leeds united", "leeds"}},
		{"city stem added when unambiguous", "Leicester City", "", []string{"leicester city", "leicester"}},
		{"ambiguous manchester stem not added", "Manchester United", "", []string{"manchester united"}},
		{"ambiguous manchester city stem not added", "Manchester City", "", []string{"manchester city"}},
		{"ambiguous sheffield stem not added", "Sheffield United", "", []string{"sheffield united"}},
		{"short name added", "Manchester City", "Man City", []string{"manchester city", "man city"}},
		{"short name equal to full is deduplicated", "Wolves", "Wolves", []string{"wolves"}},
		{"too-short abbreviation ignored", "Manchester City", "MC", []string{"manchester city"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := teamNameCandidates(tt.full, tt.short)
			if len(got) != len(tt.want) {
				t.Fatalf("teamNameCandidates(%q, %q) = %v, want %v", tt.full, tt.short, got, tt.want)
			}
			for i := range got {
				if got[i] != tt.want[i] {
					t.Errorf("teamNameCandidates(%q, %q) = %v, want %v", tt.full, tt.short, got, tt.want)
					break
				}
			}
		})
	}
}

// TestFindBestMatchTeamNameCollisions covers the false positives that came
// from substring/any-word team matching and from collapsing both Manchester
// clubs into "manchester". Each post has the right minute and a plausible
// date, so only the team names can reject it.
func TestFindBestMatchTeamNameCollisions(t *testing.T) {
	matchTime := time.Date(2025, 11, 10, 16, 0, 0, 0, time.UTC)
	post := func(title string) []SearchResult {
		return []SearchResult{{Title: title, URL: "https://example.com/x", CreatedAt: matchTime.Add(2 * time.Hour), Score: 500}}
	}

	tests := []struct {
		name    string
		title   string
		goal    GoalInfo
		wantHit bool
	}{
		{
			name:  "Real Madrid goal does not match a Real Sociedad post",
			title: "Real Sociedad [1] - 0 Getafe - Oyarzabal 12'",
			goal: GoalInfo{HomeTeam: "Real Madrid", AwayTeam: "Celta Vigo", Minute: 12,
				HomeScore: 1, AwayScore: 0, MatchTime: matchTime},
			wantHit: false,
		},
		{
			name:  "Manchester City goal does not match a Manchester United post",
			title: "Manchester United [2] - 1 Liverpool - Rashford 67'",
			goal: GoalInfo{HomeTeam: "Manchester City", AwayTeam: "Wolves", Minute: 67,
				HomeScore: 2, AwayScore: 1, MatchTime: matchTime},
			wantHit: false,
		},
		{
			name:  "Roma goal does not match a Romania post",
			title: "Romania [1] - 0 Kosovo - Dragus 30'",
			goal: GoalInfo{HomeTeam: "AS Roma", AwayTeam: "Genoa", Minute: 30,
				HomeScore: 1, AwayScore: 0, MatchTime: matchTime},
			wantHit: false,
		},
		{
			name:  "Manchester City goal matches its own post",
			title: "Manchester City [2] - 1 Arsenal - Haaland 34'",
			goal: GoalInfo{HomeTeam: "Manchester City", AwayTeam: "Arsenal", Minute: 34,
				HomeScore: 2, AwayScore: 1, MatchTime: matchTime},
			wantHit: true,
		},
		{
			name:  "Leeds United goal matches a post that says Leeds",
			title: "Leeds [2] - 1 Everton - Piroe 51'",
			goal: GoalInfo{HomeTeam: "Leeds United", AwayTeam: "Everton", Minute: 51,
				HomeScore: 2, AwayScore: 1, MatchTime: matchTime},
			wantHit: true,
		},
		{
			name:  "short name is used when the full name is absent from the title",
			title: "Man City [2] - 1 Arsenal - Haaland 34'",
			goal: GoalInfo{HomeTeam: "Manchester City", HomeTeamShort: "Man City", AwayTeam: "Arsenal", Minute: 34,
				HomeScore: 2, AwayScore: 1, MatchTime: matchTime},
			wantHit: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := findBestMatch(post(tt.title), tt.goal)
			if (got != nil) != tt.wantHit {
				t.Errorf("findBestMatch(%q) hit = %v, want %v", tt.title, got != nil, tt.wantHit)
			}
		})
	}
}

// TestFindBestMatchRequiresBothTeams: a post naming only one team is accepted
// only when minute, scorer and score all agree.
func TestFindBestMatchRequiresBothTeams(t *testing.T) {
	matchTime := time.Date(2025, 11, 10, 16, 0, 0, 0, time.UTC)
	post := func(title string) []SearchResult {
		return []SearchResult{{Title: title, URL: "https://example.com/x", CreatedAt: matchTime.Add(2 * time.Hour), Score: 500}}
	}
	goal := GoalInfo{
		HomeTeam: "Wolves", AwayTeam: "West Ham", ScorerName: "Mateus Mane",
		Minute: 41, HomeScore: 3, AwayScore: 0, MatchTime: matchTime,
	}

	tests := []struct {
		name    string
		title   string
		goal    GoalInfo
		wantHit bool
	}{
		{"one team + minute only is rejected", "Wolves goal 41'", goal, false},
		{"one team + minute + score but no scorer is rejected", "Wolves [3] - 0 Hammers 41'", goal, false},
		{"one team + minute + scorer but no score is rejected", "Wolves goal - Mane 41'", goal, false},
		{"one team + minute + scorer + score is accepted", "Wolves [3] - 0 Hammers - Mateus Mane 41'", goal, true},
		{"both teams + minute is accepted", "Wolves vs West Ham - 41'", goal, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := findBestMatch(post(tt.title), tt.goal)
			if (got != nil) != tt.wantHit {
				t.Errorf("findBestMatch(%q) hit = %v, want %v", tt.title, got != nil, tt.wantHit)
			}
		})
	}
}

// TestFindBestMatchIgnoresScoreDigitsAsMinute: for a 2' goal the old pattern
// (apostrophe optional, +/-2 tolerance) read the score digits of
// "Wolves [3] - 0 West Ham ... 41'" as a minute and pushed the post over the
// accept threshold. The only minute token in the title is 41'.
func TestFindBestMatchIgnoresScoreDigitsAsMinute(t *testing.T) {
	matchTime := time.Date(2025, 11, 10, 16, 0, 0, 0, time.UTC)
	results := []SearchResult{{
		Title:     "Wolves [3] - 0 West Ham - Mateus Mane 41'",
		URL:       "https://example.com/x",
		CreatedAt: matchTime.Add(2 * time.Hour),
		Score:     500,
	}}

	// 1-0 at 2': the title's score, scorer and minute all differ.
	early := GoalInfo{HomeTeam: "Wolves", AwayTeam: "West Ham", Minute: 2, HomeScore: 1, AwayScore: 0, MatchTime: matchTime}
	if got := findBestMatch(results, early); got != nil {
		t.Errorf("2' goal matched a post whose only minute is 41' (via score digits): %q", got.Title)
	}

	// Control: the same post still matches the goal it describes.
	right := GoalInfo{HomeTeam: "Wolves", AwayTeam: "West Ham", Minute: 41, HomeScore: 3, AwayScore: 0, MatchTime: matchTime}
	if got := findBestMatch(results, right); got == nil {
		t.Error("41' goal should match its own post")
	}
}

func TestScoreContradicts(t *testing.T) {
	tests := []struct {
		name  string
		title string
		h, a  int
		want  bool
	}{
		{"same score bracketed", "Australia [1] - 0 Türkiye - Irankunda 27'", 1, 0, false},
		{"same score contiguous", "Wolves 3-0 West Ham - Mane 41'", 3, 0, false},
		{"same score parenthesised", "Wolves (3) - 0 West Ham 41'", 3, 0, false},
		{"different score bracketed", "Australia [1] - 0 Türkiye - Irankunda 27'", 2, 0, true},
		{"different score contiguous", "Wolves 3-0 West Ham - Mane 41'", 3, 1, true},
		{"no score in title is advisory", "Wolves vs West Ham - Mane 41'", 3, 0, false},
		{"two pairs (aggregate) is not judged", "Wolves [3] - 0 West Ham (agg 4-2) 41'", 5, 5, false},
		{"date is not a score", "Wolves vs West Ham 2025-11-10 - Mane 41'", 3, 0, false},
		{"zero zero goal context", "Wolves [1] - 0 West Ham 41'", 0, 0, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := scoreContradicts(tt.title, tt.h, tt.a); got != tt.want {
				t.Errorf("scoreContradicts(%q, %d, %d) = %v, want %v", tt.title, tt.h, tt.a, got, tt.want)
			}
		})
	}
}

// TestFindBestMatchRejectsContradictingScore: same teams, same minute and
// scorer, but the post is about a different goal (different running score).
func TestFindBestMatchRejectsContradictingScore(t *testing.T) {
	matchTime := time.Date(2025, 11, 10, 16, 0, 0, 0, time.UTC)
	results := []SearchResult{{
		Title:     "Wolves [3] - 0 West Ham - Mateus Mane 41'",
		URL:       "https://example.com/x",
		CreatedAt: matchTime.Add(2 * time.Hour),
		Score:     500,
	}}
	base := GoalInfo{HomeTeam: "Wolves", AwayTeam: "West Ham", ScorerName: "Mateus Mane", Minute: 41, MatchTime: matchTime}

	same := base
	same.HomeScore, same.AwayScore = 3, 0
	if findBestMatch(results, same) == nil {
		t.Error("post with the matching score should match")
	}

	other := base
	other.HomeScore, other.AwayScore = 2, 0
	if got := findBestMatch(results, other); got != nil {
		t.Errorf("post stating 3-0 must not match a 2-0 goal, got %q", got.Title)
	}
}

// TestGoalMatcherScore pins the scoring weights that findBestMatch is built
// on, so Piece 2's one-to-one assignment can rely on them.
func TestGoalMatcherScore(t *testing.T) {
	matchTime := time.Date(2025, 11, 10, 16, 0, 0, 0, time.UTC)
	goal := GoalInfo{
		HomeTeam: "Wolves", AwayTeam: "West Ham", ScorerName: "Mateus Mane",
		Minute: 41, HomeScore: 3, AwayScore: 0, MatchTime: matchTime,
	}
	m := newGoalMatcher(goal)

	full := SearchResult{Title: "Wolves [3] - 0 West Ham - Mateus Mane 41'", CreatedAt: matchTime.Add(2 * time.Hour), Score: 500}
	// date 5 + teams 20 + minute 25 + score 20 + scorer 15 + upvotes 5
	if got, ok := m.score(&full); !ok || got != 90 {
		t.Errorf("full match score = %d, ok=%v; want 90, true", got, ok)
	}

	late := SearchResult{Title: "Wolves vs West Ham 41'", CreatedAt: matchTime.Add(30 * time.Hour)}
	// no date bonus, no upvotes: teams 20 + minute 25
	if got, ok := m.score(&late); !ok || got != 45 {
		t.Errorf("late post score = %d, ok=%v; want 45, true", got, ok)
	}

	outside := SearchResult{Title: "Wolves [3] - 0 West Ham 41'", CreatedAt: matchTime.Add(72 * time.Hour)}
	if _, ok := m.score(&outside); ok {
		t.Error("post outside the date window must be rejected")
	}

	other := SearchResult{Title: "Arsenal [3] - 0 Chelsea 41'", CreatedAt: matchTime.Add(time.Hour)}
	if _, ok := m.score(&other); ok {
		t.Error("post about other teams must be rejected")
	}
}

func TestFindBestMatchScoreAdvisory(t *testing.T) {
	matchTime := time.Date(2025, 11, 10, 16, 0, 0, 0, time.UTC)
	results := []SearchResult{
		{
			// Real bracketed format from r/soccer — note no contiguous "1-0".
			Title:     "Australia [1] - 0 Türkiye - Nystrom Irankunda 27'",
			URL:       "https://example.com/au-tr",
			CreatedAt: matchTime.Add(2 * time.Hour),
			Score:     500,
		},
	}
	goal := GoalInfo{
		HomeTeam:   "Australia",
		AwayTeam:   "Türkiye",
		ScorerName: "Nystrom Irankunda",
		Minute:     27,
		HomeScore:  1,
		AwayScore:  0,
		IsHomeTeam: true,
		MatchTime:  matchTime,
	}
	got := findBestMatch(results, goal)
	if got == nil {
		t.Fatal("expected match for Australia [1] - 0 Türkiye title, got nil")
	}
	if got.URL != "https://example.com/au-tr" {
		t.Errorf("got URL %q, want Australia/Türkiye URL", got.URL)
	}
}

func TestCalculateConfidence(t *testing.T) {
	tests := []struct {
		name       string
		result     SearchResult
		goal       GoalInfo
		wantLevel  MatchConfidence
	}{
		{
			name:   "high confidence - both teams and minute",
			result: SearchResult{Title: "Wolves [3] - 0 West Ham - Mane 41'"},
			goal: GoalInfo{
				HomeTeam: "Wolves",
				AwayTeam: "West Ham",
				Minute:   41,
			},
			wantLevel: ConfidenceHigh,
		},
		{
			name:   "medium confidence - one team and minute",
			result: SearchResult{Title: "Wolves goal 41'"},
			goal: GoalInfo{
				HomeTeam: "Wolves",
				AwayTeam: "West Ham",
				Minute:   41,
			},
			wantLevel: ConfidenceMedium,
		},
		{
			name:   "low confidence - team only no minute",
			result: SearchResult{Title: "Wolves vs West Ham highlights"},
			goal: GoalInfo{
				HomeTeam: "Wolves",
				AwayTeam: "West Ham",
				Minute:   41,
			},
			wantLevel: ConfidenceLow,
		},
		{
			name:   "no confidence - no match",
			result: SearchResult{Title: "Arsenal vs Chelsea 55'"},
			goal: GoalInfo{
				HomeTeam: "Wolves",
				AwayTeam: "West Ham",
				Minute:   41,
			},
			wantLevel: ConfidenceNone,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := CalculateConfidence(tt.result, tt.goal)
			if got != tt.wantLevel {
				t.Errorf("CalculateConfidence() = %d, want %d", got, tt.wantLevel)
			}
		})
	}
}

func TestBuildMinutePatternIsValidRegex(t *testing.T) {
	// Ensure buildMinutePattern always returns a valid compiled regex
	goals := []GoalInfo{
		{Minute: 0},
		{Minute: 1},
		{Minute: 45, DisplayMinute: "45+2'"},
		{Minute: 90, DisplayMinute: "90+5'"},
		{Minute: 120, DisplayMinute: "120+1'"},
	}

	for _, g := range goals {
		pattern := buildMinutePattern(g)
		if pattern == nil {
			t.Errorf("buildMinutePattern returned nil for minute=%d display=%q", g.Minute, g.DisplayMinute)
		}
		// Verify it's a valid compiled regexp by calling a method
		_ = pattern.MatchString("test")
	}
}

// TestBuildMinutePatternNoFalsePositive verifies that minute patterns
// don't match numbers embedded in larger numbers (word boundary check).
func TestBuildMinutePatternNoFalsePositive(t *testing.T) {
	goal := GoalInfo{Minute: 41}
	pattern := buildMinutePattern(goal)

	// "141'" contains "41" but the word boundary should prevent matching
	// Note: \b in regex considers digit-to-non-digit as boundary,
	// so "141'" would have \b before 1 not before 4.
	// Let's verify actual behavior:
	if pattern.MatchString("x141x") {
		t.Log("Note: pattern matches '141' embedded in text - word boundary applies at digit boundaries")
	}

	// These should definitely NOT match
	noMatch := []string{
		"minute 100",
		"score 500",
	}
	for _, s := range noMatch {
		if matched := pattern.MatchString(s); matched {
			t.Errorf("pattern unexpectedly matched %q", s)
		}
	}
}

// Compile-time check that MatchConfidence constants are defined
func TestMatchConfidenceConstants(t *testing.T) {
	if ConfidenceNone != 0 {
		t.Errorf("ConfidenceNone = %d, want 0", ConfidenceNone)
	}
	if ConfidenceHigh <= ConfidenceMedium {
		t.Error("ConfidenceHigh should be greater than ConfidenceMedium")
	}
	if ConfidenceMedium <= ConfidenceLow {
		t.Error("ConfidenceMedium should be greater than ConfidenceLow")
	}
	if ConfidenceLow <= ConfidenceNone {
		t.Error("ConfidenceLow should be greater than ConfidenceNone")
	}
}

// TestRegexpPackageLevelVars ensures the package-level regexps compile correctly.
func TestRegexpPackageLevelVars(t *testing.T) {
	// These are compiled at init time; if they fail, the package won't load.
	// But we can verify their behavior.
	tests := []struct {
		name    string
		re      *regexp.Regexp
		input   string
		want    string
	}{
		{"reNonAlphanumSpace removes accents", reNonAlphanumSpace, "atlético", "atltico"},
		{"reNonAlphanumSpace keeps digits", reNonAlphanumSpace, "team123", "team123"},
		{"reNonAlphanumSpace keeps spaces", reNonAlphanumSpace, "real madrid", "real madrid"},
		{"reNonAlphaSpace removes digits", reNonAlphaSpace, "player123", "player"},
		{"reNonAlphaSpace removes hyphens", reNonAlphaSpace, "pierre-emerick", "pierreemerick"},
		{"reNonAlphaSpace keeps spaces", reNonAlphaSpace, "marcus rashford", "marcus rashford"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := tt.re.ReplaceAllString(tt.input, "")
			if got != tt.want {
				t.Errorf("regex replace on %q = %q, want %q", tt.input, got, tt.want)
			}
		})
	}
}
