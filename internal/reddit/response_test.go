package reddit

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestClassifyResponse(t *testing.T) {
	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	html := []byte("<html><body>blocked by network security</body></html>")

	tests := []struct {
		name       string
		status     int
		header     http.Header
		body       []byte
		wantNil    bool
		wantIs     error
		wantRetry  time.Duration
		wantNotErr []error
	}{
		{name: "200 json object", status: 200, body: []byte(`{"data":{}}`), wantNil: true},
		{name: "200 json with leading whitespace", status: 200, body: []byte("\n  {\"data\":{}}"), wantNil: true},
		{name: "200 html block page is a block", status: 200, body: html, wantIs: ErrBlocked},
		{name: "200 empty body is a block", status: 200, body: nil, wantIs: ErrBlocked},
		{name: "403 is a block", status: 403, body: html, wantIs: ErrBlocked},
		{name: "429 without hint", status: 429, wantIs: ErrRateLimited, wantNotErr: []error{ErrBlocked}},
		{name: "429 retry-after seconds", status: 429, header: http.Header{"Retry-After": {"30"}}, wantIs: ErrRateLimited, wantRetry: 30 * time.Second},
		{name: "429 retry-after http date", status: 429, header: http.Header{"Retry-After": {now.Add(90 * time.Second).UTC().Format(http.TimeFormat)}}, wantIs: ErrRateLimited, wantRetry: 90 * time.Second},
		{name: "429 retry-after garbage ignored", status: 429, header: http.Header{"Retry-After": {"soon"}}, wantIs: ErrRateLimited},
		{name: "500 is a server error", status: 500, body: []byte("oops"), wantIs: ErrServerError, wantNotErr: []error{ErrBlocked, ErrRateLimited}},
		{name: "503 is a server error", status: 503, wantIs: ErrServerError},
		{name: "404 is neither", status: 404, body: []byte("nope"), wantNotErr: []error{ErrBlocked, ErrRateLimited, ErrServerError}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := classifyResponse(tt.status, tt.header, tt.body, now)
			if tt.wantNil {
				if err != nil {
					t.Fatalf("classifyResponse = %v, want nil", err)
				}
				return
			}
			if err == nil {
				t.Fatal("classifyResponse = nil, want an error")
			}
			if tt.wantIs != nil && !errors.Is(err, tt.wantIs) {
				t.Errorf("error %v does not match %v", err, tt.wantIs)
			}
			for _, not := range tt.wantNotErr {
				if errors.Is(err, not) {
					t.Errorf("error %v must not match %v", err, not)
				}
			}
			if tt.wantIs == ErrRateLimited {
				var rl *RateLimitedError
				if !errors.As(err, &rl) {
					t.Fatalf("error %v is not a *RateLimitedError", err)
				}
				if rl.RetryAfter != tt.wantRetry {
					t.Errorf("RetryAfter = %v, want %v", rl.RetryAfter, tt.wantRetry)
				}
			}
		})
	}
}

func TestClassifyResponseTruncatesBody(t *testing.T) {
	big := []byte("<html>" + strings.Repeat("x", 5000) + "</html>")
	err := classifyResponse(403, nil, big, time.Now())
	if err == nil {
		t.Fatal("want error")
	}
	if got := len(err.Error()); got > 400 {
		t.Errorf("error message is %d bytes; the response body must be truncated", got)
	}
}

// TestSearchClassifiesResponses covers the classification end to end through
// PublicJSONFetcher.Search.
func TestSearchClassifiesResponses(t *testing.T) {
	tests := []struct {
		name    string
		handler http.HandlerFunc
		wantIs  error
	}{
		{"html with 200", func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "text/html")
			_, _ = io.WriteString(w, "<html>blocked</html>")
		}, ErrBlocked},
		{"429", func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Retry-After", "5")
			w.WriteHeader(http.StatusTooManyRequests)
		}, ErrRateLimited},
		{"503", func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusServiceUnavailable)
		}, ErrServerError},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			server := httptest.NewServer(tt.handler)
			defer server.Close()

			fetcher := NewPublicJSONFetcher()
			fetcher.httpClient.Transport = &rewriteTransport{target: server.URL}

			_, err := fetcher.Search("anything", 5, time.Now(), "relevance")
			if !errors.Is(err, tt.wantIs) {
				t.Fatalf("Search error = %v, want errors.Is(%v)", err, tt.wantIs)
			}
		})
	}
}
