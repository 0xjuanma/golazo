package reddit

import "sort"

// AssignPosts matches goals against a batch of already-fetched posts and
// returns, aligned with goals, the post chosen for each goal (nil when none
// qualifies).
//
// Unlike calling findBestMatch per goal, the assignment is one-to-one: a post
// is given to at most one goal and a goal gets at most one post. Without that,
// two goals a couple of minutes apart (the minute tolerance is +/-2) could
// resolve to the same clip. Pairs are taken greedily by descending score; ties
// go to the earlier goal, then the earlier post, so the result is
// deterministic for a given input order.
func AssignPosts(posts []SearchResult, goals []GoalInfo) []*SearchResult {
	out := make([]*SearchResult, len(goals))
	if len(posts) == 0 || len(goals) == 0 {
		return out
	}

	type pair struct {
		goal, post, score int
	}
	var pairs []pair
	for gi := range goals {
		m := newGoalMatcher(goals[gi])
		for pi := range posts {
			if score, ok := m.score(&posts[pi]); ok && score >= minMatchScore {
				pairs = append(pairs, pair{goal: gi, post: pi, score: score})
			}
		}
	}

	sort.Slice(pairs, func(i, j int) bool {
		a, b := pairs[i], pairs[j]
		if a.score != b.score {
			return a.score > b.score
		}
		if a.goal != b.goal {
			return a.goal < b.goal
		}
		return a.post < b.post
	})

	usedPost := make(map[int]bool, len(posts))
	for _, p := range pairs {
		if out[p.goal] != nil || usedPost[p.post] {
			continue
		}
		out[p.goal] = &posts[p.post]
		usedPost[p.post] = true
	}
	return out
}
