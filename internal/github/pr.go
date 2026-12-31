package github

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
)

// FileChange describes a file to be created or updated.
type FileChange struct {
	Path    string
	Content []byte
}

// ErrWorkflowLocked is returned when GitHub refuses a workflow-file write
// through the Contents API (PUT returns 404): the token lacks the `workflow`
// scope — GitHub refuses workflow creates the same way it refuses updates to
// locked workflows. The git data API hits the same gate: creating a tree that
// contains a .github/workflows path 404s for a repo-scoped token (verified
// live on a free-tier private repo), so workflow files cannot ride the
// single-commit git data batch either.
var ErrWorkflowLocked = fmt.Errorf("workflow file locked by GitHub Actions")

// IsWorkflowLocked returns true if the error wraps ErrWorkflowLocked.
func IsWorkflowLocked(err error) bool {
	return errors.Is(err, ErrWorkflowLocked)
}

// UpsertFileOnBranch creates or updates a file on a specific branch via the Contents API.
func (c *Client) UpsertFileOnBranch(owner, repo, branch, path string, content []byte) (string, error) {
	return c.upsertFile(owner, repo, branch, path, content)
}

// CreatePRBranch creates a new branch from the default branch.
func (c *Client) CreatePRBranch(owner, repo, branch, baseBranch string) error {
	resp, err := c.get(repoPath(owner, repo) + "/branches/" + url.PathEscape(baseBranch))
	if err != nil {
		return fmt.Errorf("get branch %s: %w", baseBranch, err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return expectStatus("get branch "+baseBranch, resp, http.StatusOK)
	}
	var branchInfo struct {
		Commit struct {
			SHA string `json:"sha"`
		} `json:"commit"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&branchInfo); err != nil {
		return fmt.Errorf("decode branch %s: %w", baseBranch, err)
	}

	putResp, err := c.do(http.MethodPost, repoPath(owner, repo)+"/git/refs", map[string]any{
		"ref": "refs/heads/" + branch,
		"sha": branchInfo.Commit.SHA,
	})
	if err != nil {
		return fmt.Errorf("create branch %s: %w", branch, err)
	}
	defer func() { _ = putResp.Body.Close() }()
	return expectStatus("create branch "+branch, putResp, http.StatusCreated)
}

// CreatePullRequest opens a PR from head to base. Returns the PR number.
func (c *Client) CreatePullRequest(owner, repo, title, body, head, base string) (int, error) {
	resp, err := c.post(repoPath(owner, repo)+"/pulls", map[string]any{
		"title": title,
		"body":  body,
		"head":  head,
		"base":  base,
	})
	if err != nil {
		return 0, fmt.Errorf("create PR: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if err := expectStatus("create PR", resp, http.StatusCreated); err != nil {
		return 0, err
	}
	var result struct {
		Number int `json:"number"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return 0, fmt.Errorf("decode PR: %w", err)
	}
	return result.Number, nil
}

// PRMeta is the title and body of the hardening pull request.
type PRMeta struct {
	Title string
	Body  string
}

// HardenBranch is the stable branch ApplyViaPR works on. A fixed name lets a
// re-run update the open PR instead of opening another one.
func HardenBranch(defaultBranch string) string {
	return "harden-" + defaultBranch
}

// OpenPRForBranch returns the number and base branch of the open PR whose
// head is branch, or 0 when there is none.
func (c *Client) OpenPRForBranch(owner, repo, branch string) (int, string, error) {
	var prs []struct {
		Number int `json:"number"`
		Base   struct {
			Ref string `json:"ref"`
		} `json:"base"`
	}
	path := repoPath(owner, repo) + "/pulls?state=open&per_page=1&head=" + url.QueryEscape(owner+":"+branch)
	if err := c.getDecode(path, "list PRs for "+branch, &prs); err != nil {
		return 0, "", err
	}
	if len(prs) == 0 {
		return 0, "", nil
	}
	return prs[0].Number, prs[0].Base.Ref, nil
}

// UpdatePullRequest rewrites the title and body of an open PR.
func (c *Client) UpdatePullRequest(owner, repo string, number int, meta PRMeta) error {
	resp, err := c.patch(fmt.Sprintf("%s/pulls/%d", repoPath(owner, repo), number), map[string]any{
		"title": meta.Title,
		"body":  meta.Body,
	})
	if err != nil {
		return fmt.Errorf("update PR #%d: %w", number, err)
	}
	defer func() { _ = resp.Body.Close() }()
	return expectStatus(fmt.Sprintf("update PR #%d", number), resp, http.StatusOK)
}

// ApplyViaPR commits the file changes to the stable harden branch and opens
// a PR for them. When an open PR already exists for that branch, the changes
// go on top of it and that PR is updated instead of a second one opening, so
// re-running apply never piles up "harden repo" PRs. Returns the PR number
// (0 when nothing needed writing) and whether an existing PR was updated.
//
// Non-workflow files ride ONE commit via the git data API; workflow files
// (.github/workflows/…) cannot — GitHub refuses a tree containing a workflow
// path when the token lacks the workflow scope (404, the same gate that 404s
// the Contents PUT) — so they go per-file through the Contents API and a
// scope-refused write is classified ErrWorkflowLocked and skipped with a
// warning instead of failing the whole PR.
func (c *Client) ApplyViaPR(owner, repo, defaultBranch string, changes []FileChange, meta PRMeta, stdout io.Writer) (int, bool, error) {
	return c.ApplyViaPRWithPreparation(owner, repo, defaultBranch, changes, meta, stdout, nil)
}

// ApplyViaPRWithPreparation prepares changes against an existing PR's immutable
// head. The resulting commit uses that same head, so a concurrent update
// cannot be silently overwritten.
func (c *Client) ApplyViaPRWithPreparation(owner, repo, defaultBranch string, changes []FileChange, meta PRMeta, stdout io.Writer, prepare func(string, []FileChange) ([]FileChange, error)) (int, bool, error) {
	if len(changes) == 0 {
		return 0, false, nil
	}
	branch := HardenBranch(defaultBranch)
	existing, base, err := c.OpenPRForBranch(owner, repo, branch)
	if err != nil {
		return 0, false, err
	}
	// Only adopt a PR aimed at the default branch; anything else on this
	// branch is not ours to rewrite.
	if existing > 0 && base != defaultBranch {
		return 0, false, fmt.Errorf("open PR #%d from %s targets %q, not %q — close it or rename its branch, then re-run", existing, branch, base, defaultBranch)
	}
	var preparedBase string
	if existing > 0 && prepare != nil {
		preparedBase, err = c.refHead(owner, repo, branch)
		if err != nil {
			return 0, false, err
		}
		changes, err = prepare(preparedBase, changes)
		if err != nil {
			return 0, false, err
		}
	}
	if existing == 0 {
		// A leftover branch from a merged or closed PR would 422 the create.
		_ = c.deleteBranch(owner, repo, branch)
		if err := c.CreatePRBranch(owner, repo, branch, defaultBranch); err != nil {
			return 0, false, fmt.Errorf("create branch: %w", err)
		}
	}
	// Never delete a branch an open PR still points at.
	cleanup := func() {
		if existing == 0 {
			_ = c.deleteBranch(owner, repo, branch)
		}
	}

	var batch []FileChange
	var workflows []FileChange
	for _, ch := range changes {
		if IsWorkflowPath(ch.Path) {
			workflows = append(workflows, ch)
			continue
		}
		batch = append(batch, ch)
	}

	wrote := 0
	if len(batch) > 0 {
		var err error
		if preparedBase != "" {
			err = c.commitFilesAtBase(owner, repo, branch, preparedBase, batch)
		} else {
			err = c.CommitFiles(owner, repo, branch, batch)
		}
		if err != nil {
			cleanup()
			return 0, false, fmt.Errorf("commit %d files: %w", len(batch), err)
		}
		wrote += len(batch)
		_, _ = fmt.Fprintf(stdout, "  %-45s  ✓ committed as one commit (%d files)\n", "files", len(batch))
	}
	for _, ch := range workflows {
		action, err := c.UpsertFileOnBranch(owner, repo, branch, ch.Path, ch.Content)
		if err != nil {
			if IsWorkflowLocked(err) {
				_, _ = fmt.Fprintf(stdout, "  %-45s  ⚠ workflow write refused — token lacks workflow scope; skipped (add the scope and re-run to ship it)\n", ch.Path)
				continue
			}
			cleanup()
			return 0, false, fmt.Errorf("upsert %s: %w", ch.Path, err)
		}
		if action != "skipped" {
			wrote++
			_, _ = fmt.Fprintf(stdout, "  %-45s  ✓ (%s)\n", ch.Path, action)
		}
	}
	if existing > 0 {
		if err := c.UpdatePullRequest(owner, repo, existing, meta); err != nil {
			return 0, false, err
		}
		return existing, true, nil
	}
	if wrote == 0 {
		cleanup()
		return 0, false, nil
	}

	prNum, err := c.CreatePullRequest(owner, repo, meta.Title, meta.Body, branch, defaultBranch)
	if err != nil {
		cleanup()
		return 0, false, err
	}
	return prNum, false, nil
}

// deleteBranch removes refs/heads/{branch}. Best-effort cleanup for unused harden branches.
func (c *Client) deleteBranch(owner, repo, branch string) error {
	resp, err := c.do(http.MethodDelete, repoPath(owner, repo)+"/git/refs/heads/"+url.PathEscape(branch), nil)
	if err != nil {
		return fmt.Errorf("delete branch %s: %w", branch, err)
	}
	defer func() { _ = resp.Body.Close() }()
	return expectStatus("delete branch "+branch, resp, http.StatusNoContent)
}

// IsConflict409 returns true if the error is a 409 from branch protection rules.
func IsConflict409(err error) bool {
	if err == nil {
		return false
	}
	if hasStatusCode(err, http.StatusConflict) {
		return true
	}
	msg := err.Error()
	return strings.Contains(msg, "409") && (strings.Contains(msg, "rule violations") || strings.Contains(msg, "GH013"))
}

// IsForbidden403 returns true if the error contains a 403 Forbidden status.
func IsForbidden403(err error) bool {
	if err == nil {
		return false
	}
	if hasStatusCode(err, http.StatusForbidden) {
		return true
	}
	return strings.Contains(err.Error(), "403")
}

// IsBranchProtectionUnavailable reports a 403 that means branch protection is
// not offered on this plan (free-tier private). GitHub returns the same
// "Upgrade to GitHub Pro / make this repository public" 403 for both the
// rulesets API and the classic branch-protection API, so the same predicate
// covers pre-flight probes of either. Other 403s — token scope, SSO, IP
// allow lists — must surface as errors instead.
func IsBranchProtectionUnavailable(err error) bool {
	if !IsForbidden403(err) {
		return false
	}
	msg := strings.ToLower(err.Error())
	for _, needle := range []string{
		"upgrade to github",
		"github pro",
		"make this repository public",
	} {
		if strings.Contains(msg, needle) {
			return true
		}
	}
	return false
}

// IsSecurityFeatureUnavailable reports a 403 that means a security feature
// (code scanning, GHAS) is not available on this plan. These are distinct from
// permission errors: the feature is simply not offered on free-tier private
// repos. Keep needles narrow — broad matching causes false positives on token
// scope errors (see #224/#244).
func IsSecurityFeatureUnavailable(err error) bool {
	if !IsForbidden403(err) {
		return false
	}
	// Never match rate-limit refusals — they are already classified by expectStatus.
	if IsRateLimited(err) {
		return false
	}
	msg := strings.ToLower(err.Error())
	for _, needle := range []string{
		"code scanning is not enabled",
		"advanced security must be enabled",
		"code security or github advanced security must be enabled",
	} {
		if strings.Contains(msg, needle) {
			return true
		}
	}
	return false
}

// IsPlanGated reports whether an error indicates a feature is unavailable on
// this plan (free-tier private repos). Combines the branch-protection and
// security-feature predicates; callers that need to distinguish the two check
// the specific predicate.
func IsPlanGated(err error) bool {
	return IsBranchProtectionUnavailable(err) || IsSecurityFeatureUnavailable(err)
}
