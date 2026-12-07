package reddit

import (
	"context"
	"errors"
	"sync"
	"time"
)

// The per-goal search costs one or two Reddit requests for every goal. When the
// fetcher can also list recent posts (PublicJSONFetcher can), the client first
// matches the goal against one cached page of the newest r/soccer Media posts:
// one request then serves every goal asked about within listingTTL, and a goal
// whose clip is not in a page that reaches back past its match needs no search
// at all.
const (
	// listingTTL is how long a fetched page is reused before it is refreshed.
	listingTTL = 5 * time.Minute

	// listingPageSize is the posts fetched per refresh (one request).
	listingPageSize = 100

	// freshGoalGrace is how long after a goal a missing clip is treated as "not
	// posted yet" rather than "not found", so it is retried later instead of
	// being cached as not found for NotFoundTTL.
	freshGoalGrace = 10 * time.Minute
)

// errGoalTooFresh means the goal is too recent for its clip to be expected. The
// queue does not cache errors, so the goal is looked up again on a later pass.
var errGoalTooFresh = errors.New("reddit: goal too recent for a clip to be posted yet")

// listingState is the client's cached page of recent posts.
type listingState struct {
	mu        sync.Mutex
	posts     []SearchResult
	oldest    time.Time // creation time of the oldest post fetched
	exhausted bool      // the page held fewer posts than requested: nothing older was left out
	fetchedAt time.Time
}

// matchFromListing tries to resolve goal from the cached recent-posts page.
//
// handled is false when the listing cannot answer (the fetcher cannot list, or
// a non-block fetch error), and the caller should fall back to the per-goal
// search. When handled is true the result is final: match, or nil when the page
// reaches back past the match and holds no clip for the goal. A block or rate
// limit while listing is returned as an error so the queue starts its cooldown.
func (c *Client) matchFromListing(goal GoalInfo) (match *SearchResult, handled bool, err error) {
	lister, ok := c.fetcher.(Lister)
	if !ok {
		return nil, false, nil
	}

	posts, covers, err := c.recentPosts(lister, goal)
	if err != nil {
		if errors.Is(err, ErrBlocked) || errors.Is(err, ErrRateLimited) {
			return nil, true, err
		}
		c.DebugLog("Reddit listing failed, falling back to search: " + err.Error())
		return nil, false, nil
	}

	if m := findBestMatch(posts, goal); m != nil {
		return m, true, nil
	}
	if !covers {
		return nil, false, nil // the page does not reach this match: search for it
	}
	if !goal.MatchTime.IsZero() &&
		time.Now().Before(goal.MatchTime.Add(time.Duration(goal.Minute)*time.Minute).Add(freshGoalGrace)) {
		return nil, true, errGoalTooFresh
	}
	return nil, true, nil
}

// recentPosts returns the cached page, refreshing it when older than
// listingTTL. covers reports whether the page reaches back far enough that a
// clip for goal, if posted, would be on it.
func (c *Client) recentPosts(lister Lister, goal GoalInfo) (posts []SearchResult, covers bool, err error) {
	s := &c.listing
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.fetchedAt.IsZero() || time.Since(s.fetchedAt) > listingTTL {
		// One page, no retry: a 429 must reach the queue's cooldown, not be
		// retried here against a limit Reddit just reported.
		fetched, ferr := ListRecent(context.Background(), lister,
			ListOptions{MaxPages: 1, PageSize: listingPageSize, MaxRetries: -1})
		if ferr != nil {
			return nil, false, ferr
		}
		s.posts = fetched
		s.fetchedAt = time.Now()
		s.exhausted = len(fetched) < listingPageSize
		s.oldest = time.Time{}
		for _, p := range fetched {
			if s.oldest.IsZero() || p.CreatedAt.Before(s.oldest) {
				s.oldest = p.CreatedAt
			}
		}
	}

	covers = s.exhausted || (!goal.MatchTime.IsZero() && !s.oldest.IsZero() && !s.oldest.After(goal.MatchTime))
	return s.posts, covers, nil
}
