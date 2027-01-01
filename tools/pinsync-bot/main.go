// pinsync-bot prepares and writes a narrowly scoped Dependabot sync commit.
package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jpvelasco/fundamentum/internal/pinsync"
)

const (
	repository = "jpvelasco/fundamentum"
	apiURL     = "https://api.github.com"
	remoteURL  = "https://github.com/jpvelasco/fundamentum.git"
	maxFile    = 1 << 20
)

var (
	shaPattern  = regexp.MustCompile(`^[0-9a-f]{40}$`)
	pathPattern = regexp.MustCompile(`^[A-Za-z0-9_.\-/]+$`)
	pinLine     = regexp.MustCompile(`^([ \t]*(?:-[ \t]*)?uses:[ \t]*['"]?[A-Za-z0-9_.-]+/[A-Za-z0-9_./-]+@)([0-9a-f]{40})(['"]?[ \t]*)(?:#[ \t]*(v[0-9][A-Za-z0-9.+-]*)[ \t]*)?$`)
)

type repo struct {
	FullName string `json:"full_name"`
}

type ref struct {
	Ref  string `json:"ref"`
	SHA  string `json:"sha"`
	Repo repo   `json:"repo"`
}

type pull struct {
	Number int    `json:"number"`
	State  string `json:"state"`
	User   struct {
		Login string `json:"login"`
	} `json:"user"`
	Head ref `json:"head"`
	Base ref `json:"base"`
}

type event struct {
	Number      int  `json:"number"`
	PullRequest pull `json:"pull_request"`
}

type commitInfo struct {
	SHA    string `json:"sha"`
	Author struct {
		Login string `json:"login"`
	} `json:"author"`
	Commit struct {
		Verification struct {
			Verified bool `json:"verified"`
		} `json:"verification"`
	} `json:"commit"`
}

type addition struct {
	Path     string `json:"path"`
	Contents string `json:"contents"`
}

type prepared struct {
	Number    int        `json:"number"`
	Head      string     `json:"head"`
	Branch    string     `json:"branch"`
	Additions []addition `json:"additions"`
}

type api struct {
	client *http.Client
	url    string
	token  string
}

func (a api) request(ctx context.Context, method, endpoint string, body any, result any) error {
	var data io.Reader
	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			return err
		}
		data = bytes.NewReader(encoded)
	}
	req, err := http.NewRequestWithContext(ctx, method, a.url+endpoint, data)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+a.token)
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := a.client.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("GitHub API %s returned HTTP %d", endpoint, resp.StatusCode)
	}
	reader := io.LimitReader(resp.Body, 4*maxFile)
	if err := json.NewDecoder(reader).Decode(result); err != nil {
		return fmt.Errorf("decode GitHub API response: %w", err)
	}
	return nil
}

func checkPull(p pull, number int, sha, branch string) error {
	if p.Number != number || number <= 0 || p.State != "open" ||
		p.User.Login != "dependabot[bot]" || p.Base.Ref != "main" ||
		p.Base.Repo.FullName != repository || p.Head.Repo.FullName != repository ||
		!strings.HasPrefix(p.Head.Ref, "dependabot/github_actions/") ||
		p.Head.Ref != branch || p.Head.SHA != sha || !shaPattern.MatchString(sha) ||
		!shaPattern.MatchString(p.Base.SHA) {
		return errors.New("pull request identity, branch, state, or head changed")
	}
	return nil
}

func (a api) currentPull(ctx context.Context, number int) (pull, error) {
	var p pull
	err := a.request(ctx, http.MethodGet, fmt.Sprintf("/repos/%s/pulls/%d", repository, number), nil, &p)
	return p, err
}

func (a api) verifyCommits(ctx context.Context, number int, head string) error {
	var commits []commitInfo
	if err := a.request(ctx, http.MethodGet, fmt.Sprintf("/repos/%s/pulls/%d/commits?per_page=100", repository, number), nil, &commits); err != nil {
		return err
	}
	if len(commits) == 0 || len(commits) >= 100 {
		return errors.New("missing or too many pull request commits")
	}
	if commits[len(commits)-1].SHA != head {
		return errors.New("pull request head changed while verifying commits")
	}
	for _, c := range commits {
		if c.Author.Login != "dependabot[bot]" || !c.Commit.Verification.Verified {
			return errors.New("pull request has an unverified or non-Dependabot commit")
		}
	}
	return nil
}

func git(ctx context.Context, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "git", args...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("git %s: %w: %s", args[0], err, strings.TrimSpace(stderr.String()))
	}
	if stdout.Len() > 8*maxFile {
		return nil, errors.New("git output exceeds limit")
	}
	return stdout.Bytes(), nil
}

// pinOnly accepts only existing uses lines whose SHA and optional version changed.
func pinOnly(before, after []byte) bool {
	a, b := strings.Split(string(before), "\n"), strings.Split(string(after), "\n")
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] == b[i] {
			continue
		}
		x, y := pinLine.FindStringSubmatch(a[i]), pinLine.FindStringSubmatch(b[i])
		if x == nil || y == nil || x[1] != y[1] || x[3] != y[3] ||
			(x[4] == "") != (y[4] == "") {
			return false
		}
	}
	return true
}

func workflowPath(name string) bool {
	return pathPattern.MatchString(name) && path.Clean(name) == name &&
		strings.HasPrefix(name, pinsync.LiveDir+"/") &&
		(strings.HasSuffix(name, ".yml") || strings.HasSuffix(name, ".yaml")) &&
		!strings.Contains(strings.TrimPrefix(name, pinsync.LiveDir+"/"), "/")
}

func templatePath(name string) bool {
	return pathPattern.MatchString(name) && path.Clean(name) == name &&
		strings.HasPrefix(name, pinsync.TemplateDir+"/") &&
		(strings.HasSuffix(name, ".yml") || strings.HasSuffix(name, ".yaml")) &&
		!strings.Contains(strings.TrimPrefix(name, pinsync.TemplateDir+"/"), "/")
}

func blob(ctx context.Context, sha, name string) ([]byte, error) {
	if !shaPattern.MatchString(sha) || (!workflowPath(name) && !templatePath(name)) {
		return nil, errors.New("invalid blob reference")
	}
	b, err := git(ctx, "show", sha+":"+name)
	if err != nil {
		return nil, err
	}
	if len(b) > maxFile {
		return nil, fmt.Errorf("%s exceeds size limit", name)
	}
	return b, nil
}

func checkDiff(ctx context.Context, base, head string) error {
	out, err := git(ctx, "diff", "--name-status", "-z", "--no-renames", base, head, "--")
	if err != nil {
		return err
	}
	fields := bytes.Split(bytes.TrimSuffix(out, []byte{0}), []byte{0})
	if len(fields) == 0 || len(fields)%2 != 0 || len(fields) > 200 {
		return errors.New("empty or oversized pull request diff")
	}
	for i := 0; i < len(fields); i += 2 {
		name := string(fields[i+1])
		if string(fields[i]) != "M" || !workflowPath(name) {
			return fmt.Errorf("unexpected pull request change: %q", name)
		}
		before, err := blob(ctx, base, name)
		if err != nil {
			return err
		}
		after, err := blob(ctx, head, name)
		if err != nil {
			return err
		}
		if !pinOnly(before, after) {
			return fmt.Errorf("%s has changes beyond action pins", name)
		}
	}
	return nil
}

func materialize(ctx context.Context, head string) (string, error) {
	dir, err := os.MkdirTemp("", "fundamentum-pinsync-")
	if err != nil {
		return "", err
	}
	success := false
	defer func() {
		if !success {
			_ = os.RemoveAll(dir)
		}
	}()
	out, err := git(ctx, "ls-tree", "-r", "-z", "--full-tree", head, "--", pinsync.LiveDir, pinsync.TemplateDir)
	if err != nil {
		return "", err
	}
	entries := bytes.Split(bytes.TrimSuffix(out, []byte{0}), []byte{0})
	if len(entries) == 0 || len(entries) > 200 {
		return "", errors.New("missing or oversized workflow tree")
	}
	for _, entry := range entries {
		parts := strings.SplitN(string(entry), "\t", 2)
		if len(parts) != 2 || !strings.HasPrefix(parts[0], "100644 blob ") ||
			(!workflowPath(parts[1]) && !templatePath(parts[1])) {
			return "", fmt.Errorf("unsupported workflow tree entry %q", entry)
		}
		body, err := blob(ctx, head, parts[1])
		if err != nil {
			return "", err
		}
		target := filepath.Join(dir, filepath.FromSlash(parts[1]))
		if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
			return "", err
		}
		if err := os.WriteFile(target, body, 0o600); err != nil {
			return "", err
		}
	}
	success = true
	return dir, nil
}

func prepare(ctx context.Context, a api, ev event) (prepared, error) {
	p, err := a.currentPull(ctx, ev.Number)
	if err != nil {
		return prepared{}, err
	}
	if err := checkPull(p, ev.Number, ev.PullRequest.Head.SHA, ev.PullRequest.Head.Ref); err != nil {
		return prepared{}, err
	}
	if err := a.verifyCommits(ctx, ev.Number, p.Head.SHA); err != nil {
		return prepared{}, err
	}
	if _, err := git(ctx, "fetch", "--no-tags", remoteURL, p.Base.SHA, p.Head.SHA); err != nil {
		return prepared{}, err
	}
	mergeBase, err := git(ctx, "merge-base", p.Base.SHA, p.Head.SHA)
	if err != nil {
		return prepared{}, err
	}
	base := strings.TrimSpace(string(mergeBase))
	if !shaPattern.MatchString(base) {
		return prepared{}, errors.New("invalid merge base")
	}
	if err := checkDiff(ctx, base, p.Head.SHA); err != nil {
		return prepared{}, err
	}
	dir, err := materialize(ctx, p.Head.SHA)
	if err != nil {
		return prepared{}, err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	changes, _, err := pinsync.Changes(os.DirFS(dir))
	if err != nil {
		return prepared{}, err
	}
	result := prepared{Number: p.Number, Head: p.Head.SHA, Branch: p.Head.Ref}
	var paths []string
	for name := range changes {
		paths = append(paths, name)
	}
	sort.Strings(paths)
	for _, name := range paths {
		if !templatePath(name) {
			return prepared{}, fmt.Errorf("unexpected output path %q", name)
		}
		before, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(name)))
		if err != nil {
			return prepared{}, err
		}
		if !pinOnly(before, changes[name]) {
			return prepared{}, fmt.Errorf("%s has changes beyond action pins", name)
		}
		result.Additions = append(result.Additions, addition{Path: name, Contents: base64.StdEncoding.EncodeToString(changes[name])})
	}
	return result, nil
}

func writeCommit(ctx context.Context, reader, writer api, state prepared) error {
	p, err := reader.currentPull(ctx, state.Number)
	if err != nil {
		return err
	}
	if err := checkPull(p, state.Number, state.Head, state.Branch); err != nil {
		return err
	}
	if len(state.Additions) == 0 || len(state.Additions) > 100 {
		return errors.New("missing or oversized prepared commit")
	}
	for _, item := range state.Additions {
		if !templatePath(item.Path) {
			return fmt.Errorf("invalid prepared path %q", item.Path)
		}
	}
	const query = `mutation($input: CreateCommitOnBranchInput!) {
  createCommitOnBranch(input: $input) { commit { oid } }
}`
	input := map[string]any{
		"branch":          map[string]string{"repositoryNameWithOwner": repository, "branchName": state.Branch},
		"expectedHeadOid": state.Head,
		"message":         map[string]string{"headline": "chore: sync workflow action pins [dependabot skip]"},
		"fileChanges":     map[string]any{"additions": state.Additions},
	}
	var result struct {
		Data struct {
			CreateCommit struct {
				Commit struct {
					OID string `json:"oid"`
				} `json:"commit"`
			} `json:"createCommitOnBranch"`
		} `json:"data"`
		Errors []struct {
			Message string `json:"message"`
		} `json:"errors"`
	}
	if err := writer.request(ctx, http.MethodPost, "/graphql", map[string]any{"query": query, "variables": map[string]any{"input": input}}, &result); err != nil {
		return err
	}
	if len(result.Errors) != 0 || !shaPattern.MatchString(result.Data.CreateCommit.Commit.OID) {
		return errors.New("GitHub did not create the sync commit; the PR may have changed")
	}
	fmt.Println("Created sync commit", result.Data.CreateCommit.Commit.OID)
	return nil
}

func run(ctx context.Context, args []string) error {
	if len(args) != 2 || (args[0] != "prepare" && args[0] != "commit") {
		return errors.New("usage: pinsync-bot prepare|commit STATE_FILE")
	}
	if os.Getenv("GITHUB_REPOSITORY") != repository || os.Getenv("GITHUB_ACTOR") != "dependabot[bot]" {
		return errors.New("unexpected repository or event actor")
	}
	temp := os.Getenv("RUNNER_TEMP")
	if !filepath.IsAbs(temp) || args[1] != filepath.Join(temp, "pinsync-state.json") {
		return errors.New("state must be the fixed file in RUNNER_TEMP")
	}
	token := os.Getenv("GH_TOKEN")
	if token == "" {
		return errors.New("GH_TOKEN is required")
	}
	a := api{client: &http.Client{Timeout: 30 * time.Second}, url: apiURL, token: token}
	if args[0] == "commit" {
		readToken := os.Getenv("READ_TOKEN")
		if readToken == "" {
			return errors.New("READ_TOKEN is required to recheck the pull request")
		}
		info, err := os.Lstat(args[1]) // #nosec G703 -- fixed path in the Actions runner's temporary directory
		if err != nil || !info.Mode().IsRegular() {
			return errors.New("prepared state is not a regular file")
		}
		data, err := os.ReadFile(args[1]) // #nosec G703 -- fixed path in the Actions runner's temporary directory
		if err != nil || len(data) > 4*maxFile {
			return errors.New("cannot read prepared state")
		}
		var state prepared
		if err := json.Unmarshal(data, &state); err != nil {
			return err
		}
		reader := api{client: a.client, url: apiURL, token: readToken}
		return writeCommit(ctx, reader, a, state)
	}
	data, err := os.ReadFile(os.Getenv("GITHUB_EVENT_PATH")) // #nosec G703 -- GitHub Actions supplies this event payload path
	if err != nil {
		return err
	}
	var ev event
	if err := json.Unmarshal(data, &ev); err != nil {
		return err
	}
	state, err := prepare(ctx, a, ev)
	if err != nil {
		return err
	}
	encoded, err := json.Marshal(state)
	if err != nil {
		return err
	}
	stateFile, err := os.OpenFile(args[1], os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600) // #nosec G703 -- fixed path in the Actions runner's temporary directory
	if err != nil {
		return err
	}
	if _, err := stateFile.Write(encoded); err != nil {
		_ = stateFile.Close()
		return err
	}
	if err := stateFile.Close(); err != nil {
		return err
	}
	output, err := os.OpenFile(os.Getenv("GITHUB_OUTPUT"), os.O_WRONLY|os.O_APPEND, 0) // #nosec G703 -- GitHub Actions supplies this output path
	if err != nil {
		return err
	}
	defer func() { _ = output.Close() }()
	_, err = fmt.Fprintln(output, "changed="+strconv.FormatBool(len(state.Additions) != 0))
	return err
}

func main() {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	err := run(ctx, os.Args[1:])
	cancel()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
