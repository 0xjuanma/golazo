package reddit

import (
	"context"
	"errors"
	"time"
)

// ListOptions bounds a ListRecent run.
type ListOptions struct {
	// MaxPages caps the number of requests. Default 5.
	MaxPages int
	// PageSize is the per-request post limit. Default 100.
	PageSize int
	// NotOlderThan stops pagination once a page reaches posts older than this.
	// Zero means "page until MaxPages or the last page".
	NotOlderThan time.Time
	// MaxRetries is how many times a rate-limited (429) or 5xx page is
	// retried. 0 means the default (2); a negative value disables retries.
	// ErrBlocked and other errors are never retried.
	MaxRetries int

	// sleep waits for d or until ctx is done. Replaced in tests.
	sleep func(ctx context.Context, d time.Duration) error
}

const (
	defaultListMaxPages   = 5
	defaultListPageSize   = 100
	defaultListMaxRetries = 2

	// retryBaseDelay is the first backoff step when the server gives no
	// Retry-After; it doubles per attempt. retryMaxDelay caps any wait,
	// including a server-provided Retry-After.
	retryBaseDelay = 5 * time.Second
	retryMaxDelay  = 2 * time.Minute
)

// ListRecent pages through l newest-first until MaxPages, NotOlderThan, or the
// last page, returning every Media post it saw.
//
// On an error it returns the posts gathered so far together with the error,
// so the caller can still match against valid data. A 429 or 5xx is retried
// up to MaxRetries with backoff (honoring Retry-After); ErrBlocked stops
// immediately with no retry.
func ListRecent(ctx context.Context, l Lister, opts ListOptions) ([]SearchResult, error) {
	if opts.MaxPages <= 0 {
		opts.MaxPages = defaultListMaxPages
	}
	if opts.PageSize <= 0 {
		opts.PageSize = defaultListPageSize
	}
	if opts.MaxRetries < 0 {
		opts.MaxRetries = 0
	} else if opts.MaxRetries == 0 {
		opts.MaxRetries = defaultListMaxRetries
	}
	if opts.sleep == nil {
		opts.sleep = sleepContext
	}

	var posts []SearchResult
	after := ""
	for page := 0; page < opts.MaxPages; page++ {
		got, err := listPageWithRetry(ctx, l, after, opts)
		if err != nil {
			return posts, err
		}
		posts = append(posts, got.Posts...)

		if got.Next == "" {
			break
		}
		if !opts.NotOlderThan.IsZero() && !got.OldestCreated.IsZero() && got.OldestCreated.Before(opts.NotOlderThan) {
			break
		}
		after = got.Next
	}
	return posts, nil
}

func listPageWithRetry(ctx context.Context, l Lister, after string, opts ListOptions) (ListingPage, error) {
	for attempt := 0; ; attempt++ {
		page, err := l.Listing(ctx, after, opts.PageSize)
		if err == nil {
			return page, nil
		}
		if !isRetryable(err) || attempt >= opts.MaxRetries {
			return ListingPage{}, err
		}
		if serr := opts.sleep(ctx, retryDelay(err, attempt)); serr != nil {
			return ListingPage{}, serr
		}
	}
}

// isRetryable reports whether err is a transient rate-limit or server error.
func isRetryable(err error) bool {
	return errors.Is(err, ErrRateLimited) || errors.Is(err, ErrServerError)
}

// retryDelay picks the wait before retry number attempt (0-based): the
// server's Retry-After when given, else exponential backoff, both capped.
func retryDelay(err error, attempt int) time.Duration {
	var rl *RateLimitedError
	if errors.As(err, &rl) && rl.RetryAfter > 0 {
		return min(rl.RetryAfter, retryMaxDelay)
	}
	return min(retryBaseDelay<<attempt, retryMaxDelay)
}

func sleepContext(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}
