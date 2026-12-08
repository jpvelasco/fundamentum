package github

import (
	"fmt"
	"io"
	"net/http"
	"strconv"
	"sync"
	"time"
)

// maxRateLimitWait is the longest reset wait worth retrying inside one
// request. A quota that resets in minutes or hours cannot be waited out by a
// 30-second backoff, so retrying only delays the diagnosis.
const maxRateLimitWait = time.Minute

// callStats tallies requests and remembers the newest rate-limit headers.
type callStats struct {
	mu        sync.Mutex
	calls     int
	limit     int
	remaining int
	reset     time.Time
	seen      bool
}

func (s *callStats) record(resp *http.Response) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls++
	remaining, err := strconv.Atoi(resp.Header.Get("X-RateLimit-Remaining"))
	if err != nil {
		return
	}
	s.remaining, s.seen = remaining, true
	s.limit, _ = strconv.Atoi(resp.Header.Get("X-RateLimit-Limit"))
	if epoch, err := strconv.ParseInt(resp.Header.Get("X-RateLimit-Reset"), 10, 64); err == nil {
		s.reset = time.Unix(epoch, 0)
	}
}

// Usage summarizes the API calls this client made and the quota GitHub last
// reported, e.g. "37 API calls; 4963/5000 core quota left (resets 15:04)".
func (c *Client) Usage() string {
	s := c.stats
	if s == nil {
		return ""
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	out := fmt.Sprintf("%d API calls", s.calls)
	if s.seen {
		out += fmt.Sprintf("; %d/%d quota left (resets %s)", s.remaining, s.limit, s.reset.Local().Format("15:04"))
	}
	return out
}

// PrintUsage writes the Usage line for a --verbose client so the cost of a
// command is visible next to the quota it drew from; quiet clients print
// nothing.
func (c *Client) PrintUsage(w io.Writer) {
	if !c.Verbose {
		return
	}
	if usage := c.Usage(); usage != "" {
		_, _ = fmt.Fprintf(w, "\n  %s\n", usage)
	}
}

// isRateLimited reports a quota refusal: 429, or a 403 carrying an exhausted
// core quota or a Retry-After (the secondary limit).
func isRateLimited(resp *http.Response) bool {
	switch resp.StatusCode {
	case http.StatusTooManyRequests:
		return true
	case http.StatusForbidden:
		return resp.Header.Get("X-RateLimit-Remaining") == "0" || resp.Header.Get("Retry-After") != ""
	default:
		return false
	}
}

// rateLimitWait is how long until the quota the response says is exhausted
// resets, or 0 when it is not a rate-limit refusal or names no reset.
func rateLimitWait(resp *http.Response) time.Duration {
	if !isRateLimited(resp) {
		return 0
	}
	if wait := retryAfterDuration(resp); wait > 0 {
		return wait
	}
	if epoch, err := strconv.ParseInt(resp.Header.Get("X-RateLimit-Reset"), 10, 64); err == nil {
		return time.Until(time.Unix(epoch, 0))
	}
	return 0
}

// rateLimitMessage explains a quota refusal in terms the user can act on, so
// it is not mistaken for a permissions failure.
func rateLimitMessage(resp *http.Response) (string, bool) {
	if !isRateLimited(resp) {
		return "", false
	}
	msg := "GitHub API rate limit exceeded"
	if wait := rateLimitWait(resp); wait > 0 {
		msg += fmt.Sprintf(" — resets in %s (at %s)", wait.Round(time.Second), time.Now().Add(wait).Local().Format("15:04"))
	}
	return msg + "; wait for the reset and retry (`gh api rate_limit` shows the quota)", true
}
