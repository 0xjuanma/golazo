package reddit

import (
	"testing"
	"time"
)

func TestAssignPostsIsOneToOne(t *testing.T) {
	matchTime := time.Date(2025, 11, 10, 16, 0, 0, 0, time.UTC)
	// No score in the title, so both goals pass the contradiction check and
	// both fall inside the +/-2 minute tolerance of the 41' post.
	posts := []SearchResult{{
		Title:     "Wolves vs West Ham - Mateus Mane 41'",
		URL:       "https://example.com/mane",
		CreatedAt: matchTime.Add(2 * time.Hour),
		Score:     500,
	}}
	mane := GoalInfo{MatchID: 1, HomeTeam: "Wolves", AwayTeam: "West Ham", ScorerName: "Mateus Mane", Minute: 41, MatchTime: matchTime}
	other := GoalInfo{MatchID: 1, HomeTeam: "Wolves", AwayTeam: "West Ham", ScorerName: "Jorgen Strand", Minute: 43, MatchTime: matchTime}

	// Control: findBestMatch alone would hand the same post to both goals.
	if findBestMatch(posts, mane) == nil || findBestMatch(posts, other) == nil {
		t.Fatal("precondition: both goals should independently match the post")
	}

	got := AssignPosts(posts, []GoalInfo{other, mane}) // the worse-fitting goal comes first
	if got[0] != nil {
		t.Errorf("goal at 43' got post %q; the post belongs to the 41' Mane goal", got[0].Title)
	}
	if got[1] == nil || got[1].URL != "https://example.com/mane" {
		t.Errorf("goal at 41' (Mane) should get the post, got %v", got[1])
	}
}

func TestAssignPostsGivesEachGoalItsOwnPost(t *testing.T) {
	matchTime := time.Date(2025, 11, 10, 16, 0, 0, 0, time.UTC)
	posts := []SearchResult{
		{Title: "Wolves [1] - 0 West Ham - Mane 41'", URL: "https://example.com/1", CreatedAt: matchTime.Add(2 * time.Hour)},
		{Title: "Wolves [2] - 0 West Ham - Strand 43'", URL: "https://example.com/2", CreatedAt: matchTime.Add(2 * time.Hour)},
	}
	goals := []GoalInfo{
		{HomeTeam: "Wolves", AwayTeam: "West Ham", ScorerName: "Mateus Mane", Minute: 41, HomeScore: 1, MatchTime: matchTime},
		{HomeTeam: "Wolves", AwayTeam: "West Ham", ScorerName: "Jorgen Strand", Minute: 43, HomeScore: 2, MatchTime: matchTime},
	}
	got := AssignPosts(posts, goals)
	if got[0] == nil || got[0].URL != "https://example.com/1" {
		t.Errorf("goal 0 = %v, want post 1", got[0])
	}
	if got[1] == nil || got[1].URL != "https://example.com/2" {
		t.Errorf("goal 1 = %v, want post 2", got[1])
	}
}

func TestAssignPostsTieGoesToEarlierGoal(t *testing.T) {
	matchTime := time.Date(2025, 11, 10, 16, 0, 0, 0, time.UTC)
	posts := []SearchResult{{Title: "Wolves vs West Ham 42'", URL: "https://example.com/x", CreatedAt: matchTime.Add(time.Hour)}}
	a := GoalInfo{HomeTeam: "Wolves", AwayTeam: "West Ham", Minute: 41, MatchTime: matchTime}
	b := GoalInfo{HomeTeam: "Wolves", AwayTeam: "West Ham", Minute: 43, MatchTime: matchTime}

	got := AssignPosts(posts, []GoalInfo{a, b})
	if got[0] == nil || got[1] != nil {
		t.Errorf("tie should go to the earlier goal: got %v / %v", got[0], got[1])
	}
}

func TestAssignPostsEmptyInputs(t *testing.T) {
	if got := AssignPosts(nil, []GoalInfo{{HomeTeam: "A", AwayTeam: "B"}}); len(got) != 1 || got[0] != nil {
		t.Errorf("no posts: got %v, want one nil", got)
	}
	if got := AssignPosts([]SearchResult{{Title: "x"}}, nil); len(got) != 0 {
		t.Errorf("no goals: got %v, want empty", got)
	}
}

func TestAssignPostsRejectsBelowThreshold(t *testing.T) {
	matchTime := time.Date(2025, 11, 10, 16, 0, 0, 0, time.UTC)
	// Both teams, no minute: 20 + 5 date bonus, below minMatchScore.
	posts := []SearchResult{{Title: "Wolves vs West Ham highlights", CreatedAt: matchTime.Add(time.Hour)}}
	goal := GoalInfo{HomeTeam: "Wolves", AwayTeam: "West Ham", Minute: 41, MatchTime: matchTime}
	if got := AssignPosts(posts, []GoalInfo{goal}); got[0] != nil {
		t.Errorf("post without the goal minute must not be assigned, got %q", got[0].Title)
	}
}
