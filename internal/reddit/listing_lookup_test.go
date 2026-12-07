package reddit

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"
)

// listFetcher is a Fetcher that can also list, counting both kinds of request.
type listFetcher struct {
	posts    []SearchResult
	listErr  error
	lists    int
	searches int
	// searchPosts is what a per-goal search returns.
	searchPosts []SearchResult
}

func (f *listFetcher) Search(string, int, time.Time, string) ([]SearchResult, error) {
	f.searches++
	return f.searchPosts, nil
}

func (f *listFetcher) Listing(_ context.Context, after string, _ int) (ListingPage, error) {
	f.lists++
	if f.listErr != nil {
		return ListingPage{}, f.listErr
	}
	page := ListingPage{Posts: f.posts}
	for _, p := range f.posts {
		if page.OldestCreated.IsZero() || p.CreatedAt.Before(page.OldestCreated) {
			page.OldestCreated = p.CreatedAt
		}
	}
	return page, nil
}

var lookupMatchTime = time.Now().Add(-6 * time.Hour)

func lookupGoal(minute, home, away int, scorer string) GoalInfo {
	return GoalInfo{MatchID: 1, HomeTeam: "Home FC", AwayTeam: "Away FC", ScorerName: scorer,
		Minute: minute, HomeScore: home, AwayScore: away, MatchTime: lookupMatchTime}
}

func lookupPost(title, url string) SearchResult {
	return SearchResult{Title: title, URL: url, PostURL: url + "/post", Flair: "Media", CreatedAt: lookupMatchTime.Add(2 * time.Hour)}
}

func newLookupClient(f *listFetcher) *Client {
	return NewClientWithFetcher(f, &GoalLinkCache{links: make(map[string]GoalLink)})
}

// TestListingResolvesManyGoalsWithOneRequest is the point of the listing path:
// the Reddit request count does not grow with the number of goals.
func TestListingResolvesManyGoalsWithOneRequest(t *testing.T) {
	f := &listFetcher{posts: []SearchResult{
		lookupPost("Home FC [1] - 0 Away FC - Scorer One 10'", "https://streamain.com/1"),
		lookupPost("Home FC [2] - 0 Away FC - Scorer Two 50'", "https://streamain.com/2"),
		lookupPost("Home FC 2 - [1] Away FC - Scorer Three 80'", "https://streamain.com/3"),
	}}
	c := newLookupClient(f)

	for i, tc := range []struct {
		goal GoalInfo
		want string
	}{
		{lookupGoal(10, 1, 0, "Scorer One"), "https://streamain.com/1"},
		{lookupGoal(50, 2, 0, "Scorer Two"), "https://streamain.com/2"},
		{lookupGoal(80, 2, 1, "Scorer Three"), "https://streamain.com/3"},
	} {
		link, err := c.searchForGoalOnce(tc.goal)
		if err != nil || link == nil || link.URL != tc.want {
			t.Fatalf("goal %d: got (%+v, %v), want %s", i, link, err, tc.want)
		}
	}
	if f.lists != 1 || f.searches != 0 {
		t.Errorf("requests: %d listing + %d search, want 1 listing + 0 search", f.lists, f.searches)
	}
}

// TestListingMissOnCoveredOldMatchSkipsSearch: when the page reaches back past
// the match and holds no clip, a per-goal search would not find one either.
func TestListingMissOnCoveredOldMatchSkipsSearch(t *testing.T) {
	f := &listFetcher{posts: []SearchResult{lookupPost("Other FC [1] - 0 Else FC - Someone 10'", "https://streamain.com/x")}}
	link, err := newLookupClient(f).searchForGoalOnce(lookupGoal(30, 1, 0, "Scorer One"))
	if link != nil || err != nil {
		t.Fatalf("got (%+v, %v), want (nil, nil)", link, err)
	}
	if f.searches != 0 {
		t.Errorf("searches = %d, want 0", f.searches)
	}
}

// A full page whose oldest post is newer than the match does not cover it, so
// the per-goal search still runs.
func TestListingThatDoesNotReachTheMatchFallsBackToSearch(t *testing.T) {
	var posts []SearchResult
	for i := 0; i < listingPageSize; i++ {
		p := lookupPost(fmt.Sprintf("Unrelated FC [1] - 0 Else FC - Player%d 10'", i), "https://streamain.com/u")
		p.CreatedAt = time.Now().Add(-time.Hour) // all newer than the match
		posts = append(posts, p)
	}
	f := &listFetcher{
		posts:       posts,
		searchPosts: []SearchResult{lookupPost("Home FC [1] - 0 Away FC - Scorer One 10'", "https://streamain.com/found")},
	}
	link, err := newLookupClient(f).searchForGoalOnce(lookupGoal(10, 1, 0, "Scorer One"))
	if err != nil || link == nil || link.URL != "https://streamain.com/found" {
		t.Fatalf("got (%+v, %v), want the search result", link, err)
	}
	if f.searches != 1 {
		t.Errorf("searches = %d, want 1", f.searches)
	}
}

// A goal from a few minutes ago with no clip yet is "not posted yet", reported
// as an error so the queue does not cache it as not found.
func TestListingFreshGoalIsNotCachedAsNotFound(t *testing.T) {
	f := &listFetcher{}
	c := newLookupClient(f)
	goal := lookupGoal(30, 1, 0, "Scorer One")
	goal.MatchTime = time.Now().Add(-35 * time.Minute) // goal at ~30' => 5 minutes ago

	link, err := c.searchForGoalOnce(goal)
	if link != nil || !errors.Is(err, errGoalTooFresh) {
		t.Fatalf("got (%+v, %v), want errGoalTooFresh", link, err)
	}
}

func TestListingBlockStopsWithoutSearching(t *testing.T) {
	f := &listFetcher{listErr: fmt.Errorf("%w: html", ErrBlocked)}
	link, err := newLookupClient(f).searchForGoalOnce(lookupGoal(10, 1, 0, "Scorer One"))
	if link != nil || !errors.Is(err, ErrBlocked) {
		t.Fatalf("got (%+v, %v), want ErrBlocked", link, err)
	}
	if f.searches != 0 {
		t.Errorf("searches = %d, want 0 (a block must not be followed by more requests)", f.searches)
	}
}

func TestListingOtherErrorFallsBackToSearch(t *testing.T) {
	f := &listFetcher{
		listErr:     errors.New("timeout"),
		searchPosts: []SearchResult{lookupPost("Home FC [1] - 0 Away FC - Scorer One 10'", "https://streamain.com/found")},
	}
	link, err := newLookupClient(f).searchForGoalOnce(lookupGoal(10, 1, 0, "Scorer One"))
	if err != nil || link == nil || link.URL != "https://streamain.com/found" {
		t.Fatalf("got (%+v, %v), want the search result", link, err)
	}
}

func TestListingIsRefreshedAfterTTL(t *testing.T) {
	f := &listFetcher{posts: []SearchResult{lookupPost("Home FC [1] - 0 Away FC - Scorer One 10'", "https://streamain.com/1")}}
	c := newLookupClient(f)
	if _, err := c.searchForGoalOnce(lookupGoal(10, 1, 0, "Scorer One")); err != nil {
		t.Fatal(err)
	}
	c.listing.mu.Lock()
	c.listing.fetchedAt = time.Now().Add(-listingTTL - time.Second)
	c.listing.mu.Unlock()
	if _, err := c.searchForGoalOnce(lookupGoal(10, 1, 0, "Scorer One")); err != nil {
		t.Fatal(err)
	}
	if f.lists != 2 {
		t.Errorf("listing requests = %d, want 2 (one per TTL window)", f.lists)
	}
}
