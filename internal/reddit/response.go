package reddit

import (
	"bytes"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
)

var (
	// ErrRateLimited indicates Reddit answered HTTP 429. The concrete error is
	// a *RateLimitedError carrying the server's Retry-After hint.
	ErrRateLimited = errors.New("reddit: rate limited (HTTP 429)")

	// ErrServerError indicates a Reddit 5xx response. These are transient and
	// worth a bounded retry, unlike ErrBlocked.
	ErrServerError = errors.New("reddit: server error (HTTP 5xx)")
)

// RateLimitedError is returned for HTTP 429. errors.Is(err, ErrRateLimited)
// matches it.
type RateLimitedError struct {
	// RetryAfter is the server's Retry-After hint, or 0 when absent/unparsable.
	RetryAfter time.Duration
}

func (e *RateLimitedError) Error() string {
	if e.RetryAfter > 0 {
		return fmt.Sprintf("%s (retry after %v)", ErrRateLimited.Error(), e.RetryAfter)
	}
	return ErrRateLimited.Error()
}

// Is makes errors.Is(err, ErrRateLimited) true.
func (e *RateLimitedError) Is(target error) bool { return target == ErrRateLimited }

// maxErrorBodyBytes bounds how much of a response body is embedded in an error
// message. Reddit's block page is several KB of HTML; embedding all of it
// bloated the debug log.
const maxErrorBodyBytes = 200

// bodySnippet returns at most maxErrorBodyBytes of body as a single line.
func bodySnippet(body []byte) string {
	s := strings.Join(strings.Fields(string(body)), " ")
	if len(s) > maxErrorBodyBytes {
		s = s[:maxErrorBodyBytes] + "..."
	}
	return s
}

// parseRetryAfter reads a Retry-After header given either as seconds or as an
// HTTP date. Returns 0 when absent or unparsable.
func parseRetryAfter(h http.Header, now time.Time) time.Duration {
	v := strings.TrimSpace(h.Get("Retry-After"))
	if v == "" {
		return 0
	}
	if secs, err := strconv.Atoi(v); err == nil && secs > 0 {
		return time.Duration(secs) * time.Second
	}
	if t, err := http.ParseTime(v); err == nil && t.After(now) {
		return t.Sub(now)
	}
	return 0
}

// looksLikeJSON reports whether body starts like a JSON object or array.
func looksLikeJSON(body []byte) bool {
	trimmed := bytes.TrimSpace(body)
	return len(trimmed) > 0 && (trimmed[0] == '{' || trimmed[0] == '[')
}

// classifyResponse maps an HTTP response to a typed error, or nil when the
// body is a usable JSON payload.
//
//   - 403 -> ErrBlocked
//   - 200 with a non-JSON body (Reddit serves its block interstitial as HTML
//     with a 200 in some cases) -> ErrBlocked
//   - 429 -> *RateLimitedError
//   - 5xx -> ErrServerError
//   - anything else non-200 -> a plain error
func classifyResponse(status int, header http.Header, body []byte, now time.Time) error {
	switch {
	case status == http.StatusOK:
		if !looksLikeJSON(body) {
			return fmt.Errorf("%w: non-JSON response (HTTP 200): %s", ErrBlocked, bodySnippet(body))
		}
		return nil
	case status == http.StatusForbidden:
		return fmt.Errorf("%w: %s", ErrBlocked, bodySnippet(body))
	case status == http.StatusTooManyRequests:
		return &RateLimitedError{RetryAfter: parseRetryAfter(header, now)}
	case status >= 500 && status <= 599:
		return fmt.Errorf("%w: status %d: %s", ErrServerError, status, bodySnippet(body))
	default:
		return fmt.Errorf("reddit API error: status %d, body: %s", status, bodySnippet(body))
	}
}
