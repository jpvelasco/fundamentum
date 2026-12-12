// Package github provides a GitHub API client with authenticated HTTP operations.
package github

import (
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/jpvelasco/fundamentum/internal/overrides"
	"io"
	"math"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"
)

const defaultBase = "https://api.github.com"

// maxAttempts caps the retry loop for transient failures (429, 5xx, and 403
// rate-limit exhaustion). Persistent failures hand back the last response.
const maxAttempts = 3

// Client makes authenticated requests to the GitHub API.
type Client struct {
	Token   string
	Verbose bool
	baseURL string
	client  *http.Client
	// retryDelay computes the pause before retrying; overridden in tests to
	// zero so retry-loop tests run without sleeping.
	retryDelay func(attempt int, retryAfter time.Duration) time.Duration
	// workflows caches each repo's workflow bodies for the life of the
	// client (one listing plus one read per file). It is a read-side cache:
	// it is never refreshed after a write, so callers use it only before
	// mutating a repo.
	workflows map[string]map[string]string
	// overridesCache holds each repo's parsed overrides file (see Overrides).
	overridesCache map[string]overrides.Set
	// stats counts requests and tracks the last rate-limit headers. It is a
	// pointer so the client copies made for quiet or long-timeout requests
	// share one tally.
	stats *callStats
}

// NewClient creates a Client, falling back to GITHUB_TOKEN env var if token is empty.
func NewClient(token string, verbose bool) *Client {
	if token == "" {
		token = os.Getenv("GITHUB_TOKEN")
	}
	return &Client{
		Token:   token,
		Verbose: verbose,
		baseURL: defaultBase,
		stats:   &callStats{},
		client: &http.Client{
			Timeout: 30 * time.Second,
		},
	}
}

// WithBaseURL sets the base URL for the client, useful for testing.
// Rejects URLs with non-HTTPS schemes (except localhost/127.0.0.1 for testing)
// to prevent SSRF and credential leakage.
func (c *Client) WithBaseURL(baseURL string) *Client {
	if baseURL == "" {
		return c
	}
	u, err := url.Parse(baseURL)
	if err != nil {
		return c
	}
	// Only allow true loopback for testing or HTTPS for production.
	if u.Scheme != "https" && !isLoopbackHost(u.Hostname()) {
		return c
	}
	c.baseURL = u.String()
	return c
}

func isLoopbackHost(host string) bool {
	switch strings.ToLower(host) {
	case "localhost", "127.0.0.1", "::1":
		return true
	default:
		return false
	}
}

func (c *Client) base() string {
	if c.baseURL != "" {
		return c.baseURL
	}
	return defaultBase
}

// repoPath constructs a safe API path for repo-level operations,
// URL-escaping owner and repo to prevent path traversal.
func repoPath(owner, repo string) string {
	return "/repos/" + url.PathEscape(owner) + "/" + url.PathEscape(repo)
}

// do sends one request, retrying transient failures (429, 5xx, rate-limit
// 403) up to maxAttempts times with backoff. The Retry-After header is honored
// when present. The final response (success or last failure) is returned so
// callers classify it via expectStatus.
func (c *Client) do(method, path string, body any) (*http.Response, error) {
	for attempt := 0; ; attempt++ {
		resp, err := c.doOnce(method, path, body)
		if err != nil {
			return nil, err
		}
		if !retryable(method, resp) || attempt >= maxAttempts-1 || rateLimitWait(resp) > maxRateLimitWait {
			return resp, nil
		}
		// Drain and close before retrying so the connection can be reused.
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
		delay := c.backoffDelay(attempt, retryAfterDuration(resp))
		if c.Verbose {
			fmt.Printf("! %s %s: %s — retrying in %s\n", method, c.base()+path, resp.Status, delay.Round(time.Millisecond))
		}
		time.Sleep(delay)
	}
}

func (c *Client) doOnce(method, path string, body any) (*http.Response, error) {
	var buf bytes.Buffer
	if body != nil {
		if err := json.NewEncoder(&buf).Encode(body); err != nil {
			return nil, fmt.Errorf("encode request: %w", err)
		}
	}

	url := c.base() + path
	if c.Verbose {
		fmt.Printf("+ %s %s\n", method, url)
	}

	req, err := http.NewRequest(method, url, &buf)
	if err != nil {
		return nil, fmt.Errorf("build request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+c.Token)
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.client.Do(req)
	if err == nil {
		c.stats.record(resp)
	}
	return resp, err
}

// backoffDelay returns the pause before a retry. An injected retryDelay (used
// by tests) wins; otherwise the Retry-After header is honored, falling back to
// exponential backoff with full jitter capped at 30s.
func (c *Client) backoffDelay(attempt int, retryAfter time.Duration) time.Duration {
	if c.retryDelay != nil {
		return c.retryDelay(attempt, retryAfter)
	}
	if retryAfter > 0 {
		return retryAfter
	}
	delay := time.Duration(math.Pow(2, float64(attempt))) * time.Second
	if delay > 30*time.Second {
		delay = 30 * time.Second
	}
	half := delay / 2
	return half + cryptoJitter(half)
}

// cryptoJitter returns a duration in [0, max) using crypto/rand — this is
// retry-timing jitter, not security, but crypto/rand avoids Semgrep's
// math/rand security finding. Only called on retries, so the cost is fine.
func cryptoJitter(max time.Duration) time.Duration {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return time.Duration(binary.BigEndian.Uint64(b[:]) % uint64(int64(max))) // #nosec G115 -- max is a small duration
}

// retryable reports whether this method+response is safe to retry.
// POST is never retried: a lost 5xx after the server applied the write can
// duplicate a repo, ruleset, branch, or pull request.
func retryable(method string, resp *http.Response) bool {
	if method == http.MethodPost {
		return false
	}
	return retryableStatus(resp)
}

// retryableStatus reports whether a response signals a transient failure worth
// retrying: 429 rate limit, 5xx server errors, or a 403 rate-limit exhaustion
// (GitHub reports exhausted core limits as 403 with X-RateLimit-Remaining: 0).
func retryableStatus(resp *http.Response) bool {
	switch resp.StatusCode {
	case http.StatusTooManyRequests, http.StatusInternalServerError, http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
		return true
	case http.StatusForbidden:
		return resp.Header.Get("X-RateLimit-Remaining") == "0"
	default:
		return false
	}
}

// retryAfterDuration parses the Retry-After header (delay-seconds or HTTP
// date); returns 0 when absent or unparseable.
func retryAfterDuration(resp *http.Response) time.Duration {
	v := resp.Header.Get("Retry-After")
	if v == "" {
		return 0
	}
	if secs, err := strconv.Atoi(v); err == nil {
		return time.Duration(secs) * time.Second
	}
	if t, err := http.ParseTime(v); err == nil {
		return time.Until(t)
	}
	return 0
}

func (c *Client) get(path string) (*http.Response, error) {
	return c.do(http.MethodGet, path, nil)
}

func (c *Client) patch(path string, body any) (*http.Response, error) {
	return c.do(http.MethodPatch, path, body)
}

func (c *Client) post(path string, body any) (*http.Response, error) {
	return c.do(http.MethodPost, path, body)
}

func (c *Client) put(path string) (*http.Response, error) {
	return c.do(http.MethodPut, path, nil)
}

// HTTPError wraps an error with the HTTP status code so callers can classify
// failures structurally (errors.As) instead of matching on message text.
type HTTPError struct {
	StatusCode int
	Msg        string
	// RateLimited marks a 403/429 caused by the API quota, not permissions.
	RateLimited bool
}

// IsRateLimited reports whether err is a GitHub API rate-limit refusal.
func IsRateLimited(err error) bool {
	var he *HTTPError
	return errors.As(err, &he) && he.RateLimited
}

func (e *HTTPError) Error() string {
	return e.Msg
}

// hasStatusCode reports whether err wraps an HTTPError with the given status code.
func hasStatusCode(err error, code int) bool {
	var he *HTTPError
	return errors.As(err, &he) && he.StatusCode == code
}

// expectStatus returns an *HTTPError naming action if resp's status code is
// not one of want. Does not close resp.Body — callers still own that.
func expectStatus(action string, resp *http.Response, want ...int) error {
	if slices.Contains(want, resp.StatusCode) {
		return nil
	}
	if msg, limited := rateLimitMessage(resp); limited {
		return &HTTPError{StatusCode: resp.StatusCode, RateLimited: true, Msg: action + ": " + msg}
	}
	b, _ := io.ReadAll(resp.Body)
	return &HTTPError{StatusCode: resp.StatusCode, Msg: fmt.Sprintf("%s: %s: %s", action, resp.Status, b)}
}

// existingContentsFile is the subset of the Contents API GET response used to
// detect whether new content differs from what's already committed.
type existingContentsFile struct {
	Content  string `json:"content"`
	Encoding string `json:"encoding"`
	SHA      string `json:"sha"`
}

// decodeExistingContentsFile reads and parses a Contents API GET response body.
func decodeExistingContentsFile(resp *http.Response, path string) (existingContentsFile, error) {
	var existing existingContentsFile
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return existing, fmt.Errorf("read existing file %s: %w", path, err)
	}
	if err := json.Unmarshal(raw, &existing); err != nil {
		return existing, fmt.Errorf("parse existing file %s: %w", path, err)
	}
	return existing, nil
}

// contentsUnchanged reports whether existingContent (base64, possibly
// newline-wrapped by the GitHub API) matches newContent once re-encoded.
func contentsUnchanged(existingContent string, newContent []byte) bool {
	existingClean := strings.ReplaceAll(existingContent, "\n", "")
	newEncoded := base64.StdEncoding.EncodeToString(newContent)
	return existingClean == newEncoded
}

// fileAction indicates whether a file needs to be created, updated, or left alone.
type fileAction int

const (
	fileActionCreate fileAction = iota
	fileActionUpdate
	fileActionSkip
)

// checkExistingFile GETs getPath and determines whether content differs from
// what's already committed at that path. sha is the existing file's SHA
// (needed for the update request), empty when the file doesn't exist yet.
func (c *Client) checkExistingFile(getPath, path string, content []byte) (action fileAction, sha string, err error) {
	resp, err := c.get(getPath)
	if err != nil {
		return fileActionSkip, "", fmt.Errorf("check file %s: %w", path, err)
	}
	defer func() { _ = resp.Body.Close() }()
	switch resp.StatusCode {
	case http.StatusOK:
		existing, err := decodeExistingContentsFile(resp, path)
		if err != nil {
			return fileActionSkip, "", err
		}
		if contentsUnchanged(existing.Content, content) {
			return fileActionSkip, "", nil
		}
		return fileActionUpdate, existing.SHA, nil
	case http.StatusNotFound:
		return fileActionCreate, "", nil
	default:
		return fileActionSkip, "", expectStatus("check file "+path, resp, http.StatusOK, http.StatusNotFound)
	}
}

// upsertBody builds the Contents API request body for creating or updating
// path with content. sha (required for updates) is empty for a create.
func upsertBody(path string, content []byte, sha string, wasUpdate bool) map[string]any {
	body := map[string]any{
		"message": "chore: add " + path,
		"content": base64.StdEncoding.EncodeToString(content),
	}
	if wasUpdate {
		body["sha"] = sha
		body["message"] = "chore: update " + path
	}
	return body
}

// putFileContents PUTs body to putPath and interprets the result as an
// upsert outcome ("created"/"updated"/"skipped"), given wasUpdate (whether
// the caller determined this is an update rather than a create), isWorkflow
// (whether the target is a .github/workflows path), and a describe function
// for error messages (e.g. "upsert file %s" or "upsert file %s on %s").
func (c *Client) putFileContents(putPath string, body map[string]any, wasUpdate, isWorkflow bool, describe func() string) (string, error) {
	putResp, err := c.do(http.MethodPut, putPath, body)
	if err != nil {
		return "", fmt.Errorf("%s: %w", describe(), err)
	}
	defer func() { _ = putResp.Body.Close() }()

	// GitHub refuses workflow-file writes through the Contents API when
	// the token lacks the workflow scope (PUT 404) — on creates as well
	// as updates, and regardless of the Actions lock that guards some
	// existing workflows. A 404 on a workflow path therefore means
	// "this token cannot write this file", which callers treat as a
	// skip with a warning, not a hard failure. Non-workflow 404s on
	// updates keep the legacy Actions-lock meaning.
	if putResp.StatusCode == http.StatusNotFound && (wasUpdate || isWorkflow) {
		return "skipped", fmt.Errorf("%s: %w", describe(), ErrWorkflowLocked)
	}
	if err := expectStatus(describe(), putResp, http.StatusCreated, http.StatusOK); err != nil {
		return "", err
	}
	if wasUpdate {
		return "updated", nil
	}
	return "created", nil
}
