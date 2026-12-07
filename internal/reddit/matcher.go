package reddit

import (
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"golang.org/x/text/runes"
	"golang.org/x/text/transform"
	"golang.org/x/text/unicode/norm"
)

var (
	reNonAlphanumSpace = regexp.MustCompile(`[^a-z0-9\s]`)
	reNonAlphaSpace    = regexp.MustCompile(`[^a-z\s]`)
	teamNameCache      sync.Map // map[string]string
	playerNameCache    sync.Map // map[string]string

	// diacriticFolder folds Unicode diacritics so "Vinícius" → "Vinicius",
	// "Müller" → "Muller", "Türkiye" → "Turkiye" (preserving the base letter)
	// instead of stripping the entire grapheme. Applied before the lowercase
	// regex strip so player/team-name matching stays loose across sources that
	// use anglicized spellings.
	diacriticFolder = transform.Chain(
		norm.NFD,
		runes.Remove(runes.In(unicode.Mn)),
		norm.NFC,
	)
)

// foldDiacritics returns s with combining diacritical marks removed.
func foldDiacritics(s string) string {
	out, _, err := transform.String(diacriticFolder, s)
	if err != nil {
		return s
	}
	return out
}

// countryAliases maps the normalized form of a national-team name (as produced
// by normalizeTeamName) to additional normalized variants that may appear in
// Reddit goal-post titles. Lookup is exact-key on the goal's normalized team
// name, so this never affects club matches whose normalized names are not
// keys in this map. Variants are kept unambiguous (e.g., "korea republic" not
// bare "korea") to avoid cross-team collisions.
var countryAliases = map[string][]string{
	"turkiye":         {"turkey"},
	"turkey":          {"turkiye"},
	"cote divoire":    {"ivory coast"},
	"ivory coast":     {"cote divoire"},
	"czechia":         {"czech republic"},
	"czech republic":  {"czechia"},
	"korea republic":  {"south korea"},
	"south korea":     {"korea republic"},
	"usa":             {"united states"},
	"united states":   {"usa"},
	"north macedonia": {"macedonia"},
}

// clubAliases maps a normalized club name to spellings seen in real r/soccer
// goal titles. Only spellings observed in real titles belong here (see
// testdata/real_titles.txt); the stem "manchester" is deliberately ambiguous
// and never used on its own.
var clubAliases = map[string][]string{
	"manchester united": {"manchester utd"},
}

// aliasesFor returns the list of alternative normalized names registered for
// the given normalized team name. Returns nil if no aliases are known.
func aliasesFor(teamNorm string) []string {
	if club, ok := clubAliases[teamNorm]; ok {
		return club
	}
	return countryAliases[teamNorm]
}

// cleanTitle drops invisible format characters (Unicode category Cf: zero
// width spaces, left-to-right marks, BOM...). Real r/soccer titles contain
// them, e.g. "Evanilson 10<LRM>'<LRM>", which otherwise separates the minute
// from its apostrophe.
func cleanTitle(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.Is(unicode.Cf, r) {
			return -1
		}
		return r
	}, s)
}

// Matcher provides loose matching for Reddit goal post titles.
// Example titles:
//   - "Wolves [3] - 0 West Ham - Mateus Mane 41'"
//   - "Manchester United [2] - 1 Liverpool - Marcus Rashford 67'"
//   - "Barcelona 0 - [1] Real Madrid - Vinicius Jr 89'"

// minMatchScore is the minimum score a post needs to be accepted for a goal.
// Team names (20) + minute (25) reaches it; the date bonus and upvotes alone
// never can.
const minMatchScore = 45

// goalMatcher scores posts against one goal. The per-goal work (name
// candidates, minute and score patterns) is done once so a caller can score
// many posts, or many goals against one listing, without recompiling.
type goalMatcher struct {
	goal         GoalInfo
	homeNames    []string
	awayNames    []string
	minute       *regexp.Regexp
	scorePattern *regexp.Regexp
	scorerNorm   string
}

func newGoalMatcher(goal GoalInfo) *goalMatcher {
	m := &goalMatcher{
		goal:         goal,
		homeNames:    teamNameCandidates(goal.HomeTeam, goal.HomeTeamShort),
		awayNames:    teamNameCandidates(goal.AwayTeam, goal.AwayTeamShort),
		minute:       buildMinutePattern(goal),
		scorePattern: buildScorePattern(goal.HomeScore, goal.AwayScore),
	}
	if goal.ScorerName != "" {
		m.scorerNorm = normalizeName(goal.ScorerName)
	}
	return m
}

// score returns how well result matches the goal. ok is false when the post
// is rejected outright (outside the date window, wrong teams, contradicting
// score). A true ok does not mean the score reaches minMatchScore.
func (m *goalMatcher) score(result *SearchResult) (score int, ok bool) {
	goal := m.goal
	title := cleanTitle(result.Title)

	// Filter by date: post must be within reasonable time of match
	// Allow posts from 1 day before to 2 days after the match
	if !goal.MatchTime.IsZero() {
		postDate := result.CreatedAt
		matchStart := goal.MatchTime.Add(-24 * time.Hour)
		matchEnd := goal.MatchTime.Add(48 * time.Hour)

		if postDate.Before(matchStart) || postDate.After(matchEnd) {
			return 0, false // Post is outside the valid date range
		}

		// Bonus for posts very close to match time (within 12 hours)
		if postDate.After(goal.MatchTime.Add(-6*time.Hour)) && postDate.Before(goal.MatchTime.Add(12*time.Hour)) {
			score += 5
		}
	}

	// Check for team names (required)
	homeFound := anyTeamNameInTitle(title, m.homeNames)
	awayFound := anyTeamNameInTitle(title, m.awayNames)

	if !homeFound && !awayFound {
		return 0, false // Must have at least one team name
	}

	minuteFound := m.minute.MatchString(title)
	scoreFound := m.scorePattern.MatchString(title)
	scorerFound := m.scorerNorm != "" && containsName(strings.ToLower(title), m.scorerNorm)

	// A title that states a different score is about a different goal.
	if scoreContradicts(title, goal.HomeScore, goal.AwayScore) {
		return 0, false
	}

	// r/soccer goal titles name both teams. A post naming only one is
	// accepted only when the minute, the scorer and the score all agree,
	// which covers an opponent spelled differently from our data.
	if !(homeFound && awayFound) && !(minuteFound && scorerFound && scoreFound) {
		return 0, false
	}

	if homeFound {
		score += 10
	}
	if awayFound {
		score += 10
	}

	// Minute is highly valuable, but strict
	if minuteFound {
		score += 25
	}

	// Score match is an advisory bonus only — no penalty. Score format
	// varies wildly across r/soccer titles (bracketed, spaced,
	// contiguous), so a missing match is not strong evidence of a wrong post.
	// Country + time + scorer carry the matching weight.
	if scoreFound {
		score += 20
	}

	if scorerFound {
		score += 15
	}

	// Prefer higher Reddit score (upvotes) as tiebreaker
	score += min(result.Score/100, 5) // Max 5 points from upvotes

	return score, true
}

// findBestMatch finds the best matching search result for a goal, or nil when
// no post reaches minMatchScore.
func findBestMatch(results []SearchResult, goal GoalInfo) *SearchResult {
	if len(results) == 0 {
		return nil
	}

	matcher := newGoalMatcher(goal)

	var bestMatch *SearchResult
	bestScore := 0
	for i := range results {
		score, ok := matcher.score(&results[i])
		if ok && score > bestScore {
			bestScore = score
			bestMatch = &results[i]
		}
	}

	if bestScore < minMatchScore {
		return nil
	}
	return bestMatch
}

// normalizeTeamName converts a team name to a normalized form for matching.
// Results are cached since the same team names are normalized repeatedly.
func normalizeTeamName(name string) string {
	if cached, ok := teamNameCache.Load(name); ok {
		return cached.(string)
	}
	result := normalizeTeamNameUncached(name)
	teamNameCache.Store(name, result)
	return result
}

func normalizeTeamNameUncached(name string) string {
	// Fold diacritics first ("Türkiye" → "Turkiye") so the lowercase strip
	// below preserves the anglicized base letters instead of dropping them.
	norm := foldDiacritics(name)
	norm = strings.ToLower(norm)

	// Remove common prefixes (e.g., "fc barcelona" -> "barcelona")
	prefixes := []string{"fc ", "cf ", "sc ", "afc ", "ac ", "as "}
	for _, prefix := range prefixes {
		norm = strings.TrimPrefix(norm, prefix)
	}

	// Remove common suffixes. " united"/" city" are deliberately NOT stripped
	// here: doing so collapsed Manchester United and Manchester City into the
	// same "manchester". teamNameCandidates adds the stripped stem back as a
	// separate candidate only where it is unambiguous.
	suffixes := []string{" fc", " cf", " sc", " afc"}
	for _, suffix := range suffixes {
		norm = strings.TrimSuffix(norm, suffix)
	}

	// Remove any remaining special characters
	norm = reNonAlphanumSpace.ReplaceAllString(norm, "")

	return strings.TrimSpace(norm)
}

// normalizeName converts a player name to a normalized form for matching.
// Results are cached since the same player names are normalized repeatedly.
func normalizeName(name string) string {
	if cached, ok := playerNameCache.Load(name); ok {
		return cached.(string)
	}
	result := normalizeNameUncached(name)
	playerNameCache.Store(name, result)
	return result
}

func normalizeNameUncached(name string) string {
	// Fold diacritics so "Müller" → "muller", "Vinícius" → "vinicius" — the
	// anglicized base letters survive the lowercase strip below.
	norm := foldDiacritics(name)
	norm = strings.ToLower(norm)
	// Remove remaining special characters but keep spaces.
	norm = reNonAlphaSpace.ReplaceAllString(norm, "")
	return strings.TrimSpace(norm)
}

// containsTeamName checks if a title contains a team name (or part of it).
// Normalizes the title first to handle variations like "FC Barcelona" vs "Barcelona".
// For national teams listed in countryAliases, also checks anglicized/alternate
// variants (e.g., goal team "Türkiye" → also tries "turkey"). Club matches are
// unaffected because their normalized names are never keys in the alias map.
func containsTeamName(title, teamNorm string) bool {
	if containsTeamNameExact(title, teamNorm) {
		return true
	}
	for _, alias := range aliasesFor(teamNorm) {
		if containsTeamNameExact(title, alias) {
			return true
		}
	}
	return false
}

// containsTeamNameExact reports whether teamNorm appears in title as a whole
// word or whole contiguous phrase, without alias expansion. Kept separate so
// containsTeamName can layer alias lookup on top.
//
// Matching is on word boundaries, not substrings, and a multi-word name must
// match as a whole: "real madrid" does not match "Real Sociedad", and "roma"
// does not match "Romania".
func containsTeamNameExact(title, teamNorm string) bool {
	want := strings.Join(strings.Fields(teamNorm), " ")
	if want == "" {
		return false
	}
	return strings.Contains(" "+titleWords(title)+" ", " "+want+" ")
}

// titleWords folds diacritics, lowercases, drops punctuation (so "d'Ivoire"
// becomes "divoire", consistent with normalizeTeamName) and collapses
// whitespace. The result is padded with spaces by callers to do whole-word
// phrase matching.
func titleWords(title string) string {
	s := strings.ToLower(foldDiacritics(title))
	s = reNonAlphanumSpace.ReplaceAllString(s, "")
	return strings.Join(strings.Fields(s), " ")
}

// ambiguousStems are club-name stems that, once " united"/" city" is removed,
// would refer to more than one club. They are never used as stand-alone
// candidates.
var ambiguousStems = map[string]bool{
	"manchester": true,
	"sheffield":  true,
	"bristol":    true,
}

// minShortNameLen avoids using very short provider abbreviations as match
// candidates.
const minShortNameLen = 3

// teamNameCandidates returns the normalized name forms to look for in a post
// title for one team: the full normalized name, the name without a trailing
// " united"/" city" when that stem is unambiguous (r/soccer titles often say
// "Leeds" for "Leeds United"), and the provider's short name when given.
func teamNameCandidates(fullName, shortName string) []string {
	full := normalizeTeamName(fullName)
	var out []string
	add := func(c string) {
		if c == "" || slices.Contains(out, c) {
			return
		}
		out = append(out, c)
	}

	add(full)
	for _, suffix := range []string{" united", " city"} {
		if stem := strings.TrimSuffix(full, suffix); stem != full && !ambiguousStems[stem] {
			add(stem)
		}
	}
	if short := normalizeTeamName(shortName); len(short) >= minShortNameLen {
		add(short)
	}
	return out
}

// anyTeamNameInTitle reports whether any candidate (with alias expansion)
// appears in title.
func anyTeamNameInTitle(title string, candidates []string) bool {
	for _, c := range candidates {
		if containsTeamName(title, c) {
			return true
		}
	}
	return false
}

// nameSuffixTokens are generational/seniority suffixes that are not part of
// the surname r/soccer titles use ("Vinícius Jr." is "Vinícius" in titles).
var nameSuffixTokens = map[string]bool{
	"jr": true, "sr": true, "junior": true, "senior": true, "ii": true, "iii": true,
}

// containsName checks if a title names a player. Both sides are normalized
// (lowercased, diacritics folded) and compared as whole words, so "son" does
// not match "Johnson". A title matches on the full name as a phrase or on the
// surname (the last token that is not a suffix such as "Jr"). A first name on
// its own never matches: "Mohamed" would match any Mohamed.
func containsName(title, nameNorm string) bool {
	titleNorm := " " + strings.Join(strings.Fields(normalizeName(title)), " ") + " "

	parts := strings.Fields(nameNorm)
	if len(parts) == 0 {
		return false
	}

	// Full normalized name as a whole phrase
	if strings.Contains(titleNorm, " "+strings.Join(parts, " ")+" ") {
		return true
	}

	// Surname: usually the most distinctive token. A single-token name is its
	// own surname, so it is covered by the full-name check above and allowed
	// to be short ("Pedro").
	for i := len(parts) - 1; i >= 0; i-- {
		if nameSuffixTokens[parts[i]] {
			continue
		}
		return len(parts[i]) > 2 && strings.Contains(titleNorm, " "+parts[i]+" ")
	}
	return false
}

// minuteMark is the apostrophe-like character that ends a minute token in
// r/soccer goal titles ("41'", "45+2'"). It is required: without it a bare
// number elsewhere in the title (a score digit, a year) was read as the minute.
const minuteMark = `['’′]`

// buildMinutePattern creates a regex to match a minute token such as "41'" or
// "41+2'". The trailing apostrophe is mandatory (see minuteMark).
// Also checks +/-2 minute tolerance for better matching.
// If DisplayMinute contains stoppage time (e.g., "45+2'"), also searches for total time (47').
func buildMinutePattern(goal GoalInfo) *regexp.Regexp {
	minute := goal.Minute
	// Create patterns for minute ±2 tolerance
	var patterns []string
	for offset := -2; offset <= 2; offset++ {
		targetMinute := minute + offset
		if targetMinute >= 0 {
			patterns = append(patterns, `\b`+strconv.Itoa(targetMinute)+`(\+\d+)?`+minuteMark)
		}
	}

	// If DisplayMinute contains stoppage time, also search for total time
	// e.g., "45+2'" should also match "47'" (45 + 2 = 47)
	if goal.DisplayMinute != "" {
		// Parse stoppage time like "45+2'" to find total time
		if plusIndex := strings.Index(goal.DisplayMinute, "+"); plusIndex > 0 {
			baseMinuteStr := goal.DisplayMinute[:plusIndex]
			if baseMinute, err := strconv.Atoi(baseMinuteStr); err == nil {
				// Look for patterns after + (like +2, +3, etc.)
				plusPart := goal.DisplayMinute[plusIndex+1:]
				if quoteIndex := strings.Index(plusPart, "'"); quoteIndex > 0 {
					addedTimeStr := plusPart[:quoteIndex]
					if addedTime, err := strconv.Atoi(addedTimeStr); err == nil {
						totalTime := baseMinute + addedTime
						// Add patterns for the total time ±1 tolerance
						for offset := -1; offset <= 1; offset++ {
							targetTotal := totalTime + offset
							if targetTotal >= 0 && targetTotal != baseMinute { // Avoid duplicate with base minute
								patterns = append(patterns, `\b`+strconv.Itoa(targetTotal)+minuteMark)
							}
						}
					}
				}
			}
		}
	}

	// Join with OR operator
	patternStr := strings.Join(patterns, "|")
	compiled, err := regexp.Compile(patternStr)
	if err != nil {
		// Fallback to original single minute pattern
		return regexp.MustCompile(`\b` + strconv.Itoa(minute) + `(\+\d+)?` + minuteMark)
	}
	return compiled
}

// buildScorePattern creates a regex to match the score at the time of goal.
// Accepts several formats commonly used in r/soccer goal-video titles:
//   - contiguous: "1-0"
//   - spaced: "1 - 0"
//   - bracketed on either side: "[1] - 0", "1 - [0]", "[1]-0", "1-[0]"
//   - parenthesised on either side: "(1) - 0", "1 - (0)"
// The brackets/parens may wrap either the home or away digit but not both.
func buildScorePattern(homeScore, awayScore int) *regexp.Regexp {
	h := strconv.Itoa(homeScore)
	a := strconv.Itoa(awayScore)
	// Per-digit optional bracket/paren wrappers (each digit may be wrapped
	// independently), arbitrary whitespace around the dash.
	patternStr := `[\[\(]?` + h + `[\]\)]?\s*-\s*[\[\(]?` + a + `[\]\)]?`
	compiled, err := regexp.Compile(patternStr)
	if err != nil {
		// Fallback to exact match
		return regexp.MustCompile(regexp.QuoteMeta(h + "-" + a))
	}
	return compiled
}

// reTitleScore finds "H - A" score pairs, tolerating the bracket/paren
// wrappers r/soccer uses ("[1] - 0", "1 - (0)"). A pair must not be glued to
// other digits or hyphens, so a date like "2025-11-10" is not read as a score.
var reTitleScore = regexp.MustCompile(`(?:^|[^\d-])[\[\(]?(\d{1,2})[\]\)]?\s*-\s*[\[\(]?(\d{1,2})[\]\)]?(?:[^\d-]|$)`)

// scoreContradicts reports whether title states a score that differs from
// (home, away). It is deliberately narrow: only a title with exactly one
// parseable score pair can contradict. A title with no pair (formats vary
// wildly) or several pairs (e.g. an aggregate in parentheses) is never
// rejected here; the score then stays an advisory bonus in findBestMatch.
func scoreContradicts(title string, home, away int) bool {
	pairs := reTitleScore.FindAllStringSubmatch(title, -1)
	if len(pairs) != 1 {
		return false
	}
	h, errH := strconv.Atoi(pairs[0][1])
	a, errA := strconv.Atoi(pairs[0][2])
	if errH != nil || errA != nil {
		return false
	}
	return h != home || a != away
}

// MatchConfidence represents how confident we are in a match.
type MatchConfidence int

const (
	ConfidenceNone   MatchConfidence = 0
	ConfidenceLow    MatchConfidence = 1
	ConfidenceMedium MatchConfidence = 2
	ConfidenceHigh   MatchConfidence = 3
)

// CalculateConfidence returns the confidence level for a match.
func CalculateConfidence(result SearchResult, goal GoalInfo) MatchConfidence {
	hasHome := anyTeamNameInTitle(result.Title, teamNameCandidates(goal.HomeTeam, goal.HomeTeamShort))
	hasAway := anyTeamNameInTitle(result.Title, teamNameCandidates(goal.AwayTeam, goal.AwayTeamShort))
	hasMinute := buildMinutePattern(goal).MatchString(result.Title)

	if hasHome && hasAway && hasMinute {
		return ConfidenceHigh
	}
	if (hasHome || hasAway) && hasMinute {
		return ConfidenceMedium
	}
	if hasHome || hasAway {
		return ConfidenceLow
	}
	return ConfidenceNone
}
