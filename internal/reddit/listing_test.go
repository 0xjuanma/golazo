package reddit

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"github.com/0xjuanma/golazo/internal/ratelimit"
)

// fakeLister serves scripted pages/errors and counts calls.
type fakeLister struct {
	results []fakeListResult
	calls   int
	afters  []string
}

type fakeListResult struct {
	page ListingPage
	err  error
}

func (f *fakeLister) Listing(_ context.Context, after string, _ int) (ListingPage, error) {
	f.afters = append(f.afters, after)
	i := f.calls
	f.calls++
	if i >= len(f.results) {
		return ListingPage{}, nil
	}
	return f.results[i].page, f.results[i].err
}

func pageOf(next string, oldest time.Time, titles ...string) ListingPage {
	p := ListingPage{Next: next, OldestCreated: oldest}
	for _, title := range titles {
		p.Posts = append(p.Posts, SearchResult{Title: title, Flair: "Media"})
	}
	return p
}

func noSleep(slept *[]time.Duration) func(context.Context, time.Duration) error {
	return func(_ context.Context, d time.Duration) error {
		*slept = append(*slept, d)
		return nil
	}
}

func TestListRecentStopsAtMaxPages(t *testing.T) {
	l := &fakeLister{}
	for i := 0; i < 10; i++ {
		l.results = append(l.results, fakeListResult{page: pageOf(fmt.Sprintf("t%d", i), time.Time{}, fmt.Sprintf("p%d", i))})
	}
	posts, err := ListRecent(context.Background(), l, ListOptions{MaxPages: 3})
	if err != nil {
		t.Fatalf("ListRecent: %v", err)
	}
	if l.calls != 3 {
		t.Errorf("calls = %d, want 3", l.calls)
	}
	if len(posts) != 3 {
		t.Errorf("posts = %d, want 3", len(posts))
	}
	wantAfters := []string{"", "t0", "t1"}
	for i, w := range wantAfters {
		if l.afters[i] != w {
			t.Errorf("call %d after = %q, want %q", i, l.afters[i], w)
		}
	}
}

func TestListRecentStopsOnLastPage(t *testing.T) {
	l := &fakeLister{results: []fakeListResult{
		{page: pageOf("t0", time.Time{}, "a")},
		{page: pageOf("", time.Time{}, "b")}, // no next token
		{page: pageOf("t2", time.Time{}, "c")},
	}}
	posts, err := ListRecent(context.Background(), l, ListOptions{MaxPages: 5})
	if err != nil {
		t.Fatalf("ListRecent: %v", err)
	}
	if l.calls != 2 || len(posts) != 2 {
		t.Errorf("calls=%d posts=%d, want 2 and 2", l.calls, len(posts))
	}
}

func TestListRecentStopsAtCutoff(t *testing.T) {
	cutoff := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	l := &fakeLister{results: []fakeListResult{
		{page: pageOf("t0", cutoff.Add(48*time.Hour), "new")},
		{page: pageOf("t1", cutoff.Add(-time.Hour), "reaches back past the cutoff")},
		{page: pageOf("t2", cutoff.Add(-72*time.Hour), "must not be fetched")},
	}}
	posts, err := ListRecent(context.Background(), l, ListOptions{MaxPages: 5, NotOlderThan: cutoff})
	if err != nil {
		t.Fatalf("ListRecent: %v", err)
	}
	if l.calls != 2 || len(posts) != 2 {
		t.Errorf("calls=%d posts=%d, want 2 and 2", l.calls, len(posts))
	}
}

func TestListRecentBlockedStopsImmediatelyKeepsPartial(t *testing.T) {
	l := &fakeLister{results: []fakeListResult{
		{page: pageOf("t0", time.Time{}, "a", "b")},
		{err: fmt.Errorf("%w: html", ErrBlocked)},
		{page: pageOf("t2", time.Time{}, "never")},
	}}
	var slept []time.Duration
	posts, err := ListRecent(context.Background(), l, ListOptions{MaxPages: 5, sleep: noSleep(&slept)})
	if !errors.Is(err, ErrBlocked) {
		t.Fatalf("err = %v, want ErrBlocked", err)
	}
	if l.calls != 2 {
		t.Errorf("calls = %d, want 2 (no retry after a block)", l.calls)
	}
	if len(slept) != 0 {
		t.Errorf("slept %v, a block must not be retried", slept)
	}
	if len(posts) != 2 {
		t.Errorf("partial posts = %d, want 2", len(posts))
	}
}

func TestListRecentRetriesRateLimitHonoringRetryAfter(t *testing.T) {
	l := &fakeLister{results: []fakeListResult{
		{err: &RateLimitedError{RetryAfter: 7 * time.Second}},
		{err: fmt.Errorf("%w: 503", ErrServerError)},
		{page: pageOf("", time.Time{}, "ok")},
	}}
	var slept []time.Duration
	posts, err := ListRecent(context.Background(), l, ListOptions{sleep: noSleep(&slept)})
	if err != nil {
		t.Fatalf("ListRecent: %v", err)
	}
	if l.calls != 3 || len(posts) != 1 {
		t.Errorf("calls=%d posts=%d, want 3 and 1", l.calls, len(posts))
	}
	if len(slept) != 2 || slept[0] != 7*time.Second || slept[1] != retryBaseDelay<<1 {
		t.Errorf("slept = %v, want [7s %v]", slept, retryBaseDelay<<1)
	}
}

func TestListRecentRetriesAreBounded(t *testing.T) {
	l := &fakeLister{results: []fakeListResult{
		{err: &RateLimitedError{}}, {err: &RateLimitedError{}}, {err: &RateLimitedError{}}, {err: &RateLimitedError{}},
	}}
	var slept []time.Duration
	_, err := ListRecent(context.Background(), l, ListOptions{MaxRetries: 2, sleep: noSleep(&slept)})
	if !errors.Is(err, ErrRateLimited) {
		t.Fatalf("err = %v, want ErrRateLimited", err)
	}
	if l.calls != 3 {
		t.Errorf("calls = %d, want 3 (1 try + 2 retries)", l.calls)
	}
}

func TestListRecentCapsRetryAfter(t *testing.T) {
	l := &fakeLister{results: []fakeListResult{
		{err: &RateLimitedError{RetryAfter: time.Hour}},
		{page: pageOf("", time.Time{}, "ok")},
	}}
	var slept []time.Duration
	if _, err := ListRecent(context.Background(), l, ListOptions{sleep: noSleep(&slept)}); err != nil {
		t.Fatalf("ListRecent: %v", err)
	}
	if len(slept) != 1 || slept[0] != retryMaxDelay {
		t.Errorf("slept = %v, want [%v]", slept, retryMaxDelay)
	}
}

func TestListRecentNoRetriesWhenDisabled(t *testing.T) {
	l := &fakeLister{results: []fakeListResult{{err: &RateLimitedError{}}, {page: pageOf("", time.Time{}, "x")}}}
	_, err := ListRecent(context.Background(), l, ListOptions{MaxRetries: -1})
	if !errors.Is(err, ErrRateLimited) || l.calls != 1 {
		t.Errorf("err=%v calls=%d, want ErrRateLimited after 1 call", err, l.calls)
	}
}

// TestPublicJSONFetcherListing checks the request shape and parsing of one
// listing page against a fake server.
func TestPublicJSONFetcherListing(t *testing.T) {
	var got *url.URL
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.URL
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"data":{"after":"t3_next","children":[
			{"data":{"title":"Wolves [1] - 0 West Ham 41'","url":"https://streamain.com/a","permalink":"/r/soccer/comments/a/","link_flair_text":"Media","created_utc":1765000300,"score":10,"domain":"streamain.com"}},
			{"data":{"title":"Match Thread","url":"https://x","permalink":"/r/soccer/comments/b/","link_flair_text":"Match Thread","created_utc":1765000100,"score":3,"domain":"self.soccer"}}
		]}}`)
	}))
	defer server.Close()

	f := NewPublicJSONFetcher()
	f.httpClient.Transport = &rewriteTransport{target: server.URL}
	f.rateLimiter = ratelimit.New(0)

	page, err := f.Listing(context.Background(), "t3_prev", 100)
	if err != nil {
		t.Fatalf("Listing: %v", err)
	}

	q := got.Query()
	if got.Path != "/r/soccer/search.json" || q.Get("sort") != "new" || q.Get("limit") != "100" ||
		q.Get("after") != "t3_prev" || q.Get("restrict_sr") != "on" || q.Get("q") != "flair:Media" {
		t.Errorf("unexpected request: %s", got.String())
	}
	if page.Next != "t3_next" {
		t.Errorf("Next = %q, want t3_next", page.Next)
	}
	if len(page.Posts) != 1 || page.Posts[0].Domain != "streamain.com" || page.Posts[0].URL != "https://streamain.com/a" {
		t.Errorf("Posts = %+v, want only the Media post with its domain", page.Posts)
	}
	if want := time.Unix(1765000100, 0); !page.OldestCreated.Equal(want) {
		t.Errorf("OldestCreated = %v, want %v (oldest across all posts, not just Media)", page.OldestCreated, want)
	}

	// First page sends no after parameter.
	if _, err := f.Listing(context.Background(), "", 100); err != nil {
		t.Fatalf("Listing: %v", err)
	}
	if got.Query().Has("after") {
		t.Errorf("first page must not send after: %s", got.String())
	}
}

func TestPublicJSONFetcherListingBlocked(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		_, _ = io.WriteString(w, "<html>blocked</html>")
	}))
	defer server.Close()

	f := NewPublicJSONFetcher()
	f.httpClient.Transport = &rewriteTransport{target: server.URL}
	f.rateLimiter = ratelimit.New(0)

	if _, err := f.Listing(context.Background(), "", 100); !errors.Is(err, ErrBlocked) {
		t.Fatalf("Listing err = %v, want ErrBlocked", err)
	}
}
