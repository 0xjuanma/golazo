package reddit

import (
	"bufio"
	"os"
	"regexp"
	"strconv"
	"testing"
	"time"
)

// realTitles loads internal/reddit/testdata/real_titles.txt: goal-post titles
// taken from a real r/soccer link cache (Jan 2026), one per line. They pin the
// formats the matcher has to cope with in practice.
func realTitles(t *testing.T) []string {
	t.Helper()
	f, err := os.Open("testdata/real_titles.txt")
	if err != nil {
		t.Fatalf("open fixtures: %v", err)
	}
	defer func() { _ = f.Close() }()

	var out []string
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		if line := sc.Text(); line != "" {
			out = append(out, line)
		}
	}
	if err := sc.Err(); err != nil {
		t.Fatalf("read fixtures: %v", err)
	}
	if len(out) < 30 {
		t.Fatalf("only %d fixture titles, want the full set", len(out))
	}
	return out
}

var (
	reFixtureMinute = regexp.MustCompile(`(\d{1,3})(?:'?\+\d+)?'`)
	reFixtureScore  = regexp.MustCompile(`[\[\(]?(\d{1,2})[\]\)]?\s*-\s*[\[\(]?(\d{1,2})[\]\)]?`)
)

// TestRealTitleFixturesMinuteAndScore: for every real title, a goal built from
// the minute and score the title itself states must match it, and a goal with
// a different score must be contradicted. Titles are cleaned the same way the
// matcher does, so this covers the invisible characters real titles carry.
func TestRealTitleFixturesMinuteAndScore(t *testing.T) {
	for _, title := range realTitles(t) {
		clean := cleanTitle(title)
		mm := reFixtureMinute.FindStringSubmatch(clean)
		sm := reFixtureScore.FindStringSubmatch(clean)
		if mm == nil || sm == nil {
			t.Errorf("fixture %q has no parseable minute/score — update the fixture parser or the matcher", title)
			continue
		}
		minute, _ := strconv.Atoi(mm[1])
		h, _ := strconv.Atoi(sm[1])
		a, _ := strconv.Atoi(sm[2])

		if !buildMinutePattern(GoalInfo{Minute: minute}).MatchString(clean) {
			t.Errorf("minute %d not found in cleaned title %q", minute, title)
		}
		if scoreContradicts(clean, h, a) {
			t.Errorf("title %q states %d-%d but was judged to contradict it", title, h, a)
		}
		if !scoreContradicts(clean, h+1, a) {
			t.Errorf("title %q states %d-%d but %d-%d was not judged a contradiction", title, h, a, h+1, a)
		}
	}
}

// TestCleanTitleStripsInvisibleMarks pins the real-world case that the
// apostrophe-required minute pattern would otherwise miss.
func TestCleanTitleStripsInvisibleMarks(t *testing.T) {
	title := "AFC Bournemouth [1] - 0 Arsenal - Evanilson 10‎'‎"
	if buildMinutePattern(GoalInfo{Minute: 10}).MatchString(title) {
		t.Fatal("precondition: the raw title should defeat the minute pattern")
	}
	if !buildMinutePattern(GoalInfo{Minute: 10}).MatchString(cleanTitle(title)) {
		t.Errorf("cleaned title %q should expose the 10' minute", cleanTitle(title))
	}
}

// TestFindBestMatchRealTitleFormats runs whole-pipeline matches on formats
// seen in real titles: invisible marks, "Manchester Utd", "Leeds" for Leeds
// United, stoppage time written "90+4'" and "90'+4'".
func TestFindBestMatchRealTitleFormats(t *testing.T) {
	matchTime := time.Date(2026, 1, 10, 15, 0, 0, 0, time.UTC)
	post := func(title string) []SearchResult {
		return []SearchResult{{Title: title, URL: "https://streamain.com/x", CreatedAt: matchTime.Add(2 * time.Hour), Score: 300}}
	}

	tests := []struct {
		name  string
		title string
		goal  GoalInfo
	}{
		{"invisible marks around the minute apostrophe", "AFC Bournemouth [1] - 0 Arsenal - Evanilson 10‎'‎",
			GoalInfo{HomeTeam: "AFC Bournemouth", AwayTeam: "Arsenal", ScorerName: "Evanilson", Minute: 10, HomeScore: 1}},
		{"Manchester Utd spelling", "Leeds [1] - 0 Manchester Utd - B. Aaronson 62'",
			GoalInfo{HomeTeam: "Leeds United", AwayTeam: "Manchester United", ScorerName: "Brenden Aaronson", Minute: 62, HomeScore: 1}},
		{"stoppage time 90+4'", "Manchester City 1 - [1] Chelsea - Enzo Fernández 90+4'",
			GoalInfo{HomeTeam: "Manchester City", AwayTeam: "Chelsea", ScorerName: "Enzo Fernández", Minute: 90, DisplayMinute: "90+4'", HomeScore: 1, AwayScore: 1}},
		{"stoppage time 90'+4'", "Sevilla 0-3 Levante - Carlos Alvarez 90'+4'",
			GoalInfo{HomeTeam: "Sevilla", AwayTeam: "Levante", ScorerName: "Carlos Alvarez", Minute: 90, DisplayMinute: "90+4'", AwayScore: 3}},
		{"double space and tight bracket", "Senegal  [1]- 1 Sudan - Pape Gueye 29'",
			GoalInfo{HomeTeam: "Senegal", AwayTeam: "Sudan", ScorerName: "Pape Gueye", Minute: 29, HomeScore: 1, AwayScore: 1}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tt.goal.MatchTime = matchTime
			if findBestMatch(post(tt.title), tt.goal) == nil {
				t.Errorf("real-format title %q did not match", tt.title)
			}
		})
	}
}

// TestFindBestMatchRealWrongGoal: the title says 73' (3-1) but the goal is the
// 45' one at 2-0 — the kind of pairing the old matcher stored.
func TestFindBestMatchRealWrongGoal(t *testing.T) {
	matchTime := time.Date(2026, 1, 10, 15, 0, 0, 0, time.UTC)
	results := []SearchResult{{
		Title:     "Aston Villa [3] - 1 Nottingham Forest - John McGinn 73'",
		URL:       "https://streamain.com/x",
		CreatedAt: matchTime.Add(2 * time.Hour),
		Score:     300,
	}}
	goal := GoalInfo{HomeTeam: "Aston Villa", AwayTeam: "Nottingham Forest", ScorerName: "Ollie Watkins",
		Minute: 45, HomeScore: 2, AwayScore: 0, MatchTime: matchTime}
	if got := findBestMatch(results, goal); got != nil {
		t.Errorf("73' post matched the 45' goal: %q", got.Title)
	}
}

// TestGoalMatcherScoreIgnoresInvisibleMarks: with no score or scorer in the
// title, the minute is the deciding signal, so an invisible mark between the
// minute and its apostrophe must not change the score.
func TestGoalMatcherScoreIgnoresInvisibleMarks(t *testing.T) {
	matchTime := time.Date(2026, 1, 10, 15, 0, 0, 0, time.UTC)
	m := newGoalMatcher(GoalInfo{HomeTeam: "AFC Bournemouth", AwayTeam: "Arsenal", Minute: 10, MatchTime: matchTime})
	at := matchTime.Add(2 * time.Hour)

	plain, okPlain := m.score(&SearchResult{Title: "AFC Bournemouth v Arsenal - Evanilson 10'", CreatedAt: at})
	marked, okMarked := m.score(&SearchResult{Title: "AFC Bournemouth v Arsenal - Evanilson 10\u200e'\u200e", CreatedAt: at})
	if !okPlain || !okMarked {
		t.Fatalf("both titles should be accepted: plain=%v marked=%v", okPlain, okMarked)
	}
	if plain != marked {
		t.Errorf("score with invisible marks = %d, want %d (same as without)", marked, plain)
	}
	if plain < minMatchScore {
		t.Errorf("plain score %d is below the accept threshold %d; the test no longer exercises the minute", plain, minMatchScore)
	}
}
