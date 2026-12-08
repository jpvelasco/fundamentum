package github

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"
)

func rateLimitedServer(t *testing.T, status int, reset time.Time, hits *int) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		*hits++
		w.Header().Set("X-RateLimit-Limit", "5000")
		w.Header().Set("X-RateLimit-Remaining", "0")
		w.Header().Set("X-RateLimit-Reset", strconv.FormatInt(reset.Unix(), 10))
		w.WriteHeader(status)
		_, _ = w.Write([]byte(`{"message":"API rate limit exceeded"}`))
	}))
}

// A quota that resets in an hour cannot be waited out: no retries, and the
// error says it is the rate limit (not permissions) and when it resets.
func TestRateLimitedFailsFastWithReset(t *testing.T) {
	hits := 0
	srv := rateLimitedServer(t, http.StatusForbidden, time.Now().Add(time.Hour), &hits)
	defer srv.Close()
	c := NewClient("token", false).WithBaseURL(srv.URL)
	var dest map[string]any
	err := c.getDecode("/repos/o/r", "read repo", &dest)
	if !IsRateLimited(err) {
		t.Fatalf("err = %v, want a rate-limit error", err)
	}
	if hits != 1 {
		t.Errorf("hits = %d, want 1 (no futile retries against an hour-long reset)", hits)
	}
	for _, want := range []string{"rate limit exceeded", "resets in", "gh api rate_limit"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q missing %q", err, want)
		}
	}
	if !hasStatusCode(err, http.StatusForbidden) {
		t.Error("status code must stay inspectable")
	}
}

func TestRateLimitedTrackedTreeIsExplained(t *testing.T) {
	hits := 0
	srv := rateLimitedServer(t, http.StatusForbidden, time.Now().Add(time.Hour), &hits)
	defer srv.Close()
	_, _, err := NewClient("token", false).WithBaseURL(srv.URL).TrackedTree("o", "r", "main")
	if !IsRateLimited(err) || !strings.Contains(err.Error(), "read tracked tree") {
		t.Errorf("err = %v, want a rate-limit explanation instead of a bare HTTP 403", err)
	}
}

func TestPermissionForbiddenIsNotRateLimited(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-RateLimit-Remaining", "4000")
		w.WriteHeader(http.StatusForbidden)
	}))
	defer srv.Close()
	var dest map[string]any
	err := NewClient("token", false).WithBaseURL(srv.URL).getDecode("/repos/o/r", "read repo", &dest)
	if err == nil || IsRateLimited(err) {
		t.Errorf("err = %v, a plain 403 must not read as a rate limit", err)
	}
}

func TestUsageReportsCallsAndQuota(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-RateLimit-Limit", "5000")
		w.Header().Set("X-RateLimit-Remaining", "4990")
		w.Header().Set("X-RateLimit-Reset", strconv.FormatInt(time.Now().Add(time.Hour).Unix(), 10))
		_, _ = w.Write([]byte(`{}`))
	}))
	defer srv.Close()
	c := NewClient("token", false).WithBaseURL(srv.URL)
	var dest map[string]any
	for range 2 {
		if err := c.getDecode("/repos/o/r", "read repo", &dest); err != nil {
			t.Fatal(err)
		}
	}
	if got := c.Usage(); !strings.HasPrefix(got, "2 API calls; 4990/5000 quota left") {
		t.Errorf("Usage = %q", got)
	}
	var buf bytes.Buffer
	c.PrintUsage(&buf)
	if buf.Len() != 0 {
		t.Errorf("a quiet client must print nothing, got %q", buf.String())
	}
	c.Verbose = true
	c.PrintUsage(&buf)
	if !strings.Contains(buf.String(), "2 API calls") {
		t.Errorf("PrintUsage wrote %q", buf.String())
	}
	if got := (&Client{}).Usage(); got != "" {
		t.Errorf("a client with no tally must report nothing, got %q", got)
	}
}

func TestRateLimitWaitSecondaryLimit(t *testing.T) {
	resp := &http.Response{StatusCode: http.StatusForbidden, Header: http.Header{"Retry-After": []string{"90"}}}
	if got := rateLimitWait(resp); got != 90*time.Second {
		t.Errorf("secondary-limit wait = %v, want 90s", got)
	}
	if got := rateLimitWait(&http.Response{StatusCode: http.StatusOK, Header: http.Header{}}); got != 0 {
		t.Errorf("a success is never a rate-limit wait, got %v", got)
	}
}
