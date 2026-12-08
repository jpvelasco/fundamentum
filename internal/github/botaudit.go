// Package github provides a GitHub API client with authenticated HTTP operations.
package github

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

// This file backs the bot-managed audit: read-only probes that report how far
// a repo is from the profile's hardening posture. Nothing here mutates.

// RepoSecretCount returns how many Actions secrets the repository holds. The
// bot-managed audit reports the count (never the names or values) so the
// operator can see how much secret surface exists.
func (c *Client) RepoSecretCount(owner, repo string) (int, error) {
	var out struct {
		TotalCount int `json:"total_count"`
	}
	if err := c.getDecode(repoPath(owner, repo)+"/actions/secrets?per_page=1", "list actions secrets", &out); err != nil {
		return 0, err
	}
	return out.TotalCount, nil
}

// EnvironmentBranchPolicy describes one environment's deployment-branch
// restriction, or that it has none.
type EnvironmentBranchPolicy struct {
	Name string
	// Restricted reports whether the environment limits which branches can
	// deploy to it. An unrestricted environment lets any branch (including a
	// PR branch) reach its secrets.
	Restricted bool
	// DefaultBranchOnly reports whether the restriction is limited to exactly
	// the repo's default branch.
	DefaultBranchOnly bool
	// Patterns are the allowed branch patterns (for reporting).
	Patterns []string
	// TagPatterns also permit deployments, so they rule out DefaultBranchOnly.
	TagPatterns []string
	// ProtectedBranches is a restriction to protected branches, which may
	// include branches other than the default branch.
	ProtectedBranches bool
}

// EnvironmentBranchPolicies lists each environment's deployment-branch
// posture. Incomplete or unreadable policy data is an error, never evidence
// that an environment is safe.
func (c *Client) EnvironmentBranchPolicies(owner, repo, defaultBranch string) ([]EnvironmentBranchPolicy, error) {
	var out []EnvironmentBranchPolicy
	for path := repoPath(owner, repo) + "/environments?per_page=100"; path != ""; {
		var list struct {
			Environments []struct{ Name string }
		}
		next, err := c.getDecodePage(path, "list environments", &list)
		if err != nil {
			return nil, err
		}
		for _, env := range list.Environments {
			pol, err := c.environmentBranchPolicy(owner, repo, env.Name, defaultBranch)
			if err != nil {
				return nil, err
			}
			out = append(out, pol)
		}
		path = next
	}
	return out, nil
}

// environmentBranchPolicy reads the environment's settings, then its branch
// and tag patterns from the separate deployment-branch-policies endpoint.
func (c *Client) environmentBranchPolicy(owner, repo, name, defaultBranch string) (EnvironmentBranchPolicy, error) {
	pol := EnvironmentBranchPolicy{Name: name}
	var env struct {
		DeploymentBranchPolicy *struct {
			ProtectedBranches    bool `json:"protected_branches"`
			CustomBranchPolicies bool `json:"custom_branch_policies"`
		} `json:"deployment_branch_policy"`
	}
	path := repoPath(owner, repo) + "/environments/" + url.PathEscape(name)
	if err := c.getDecode(path, "get environment "+name, &env); err != nil {
		return pol, err
	}
	settings := env.DeploymentBranchPolicy
	if settings == nil {
		return pol, nil
	}
	pol.ProtectedBranches = settings.ProtectedBranches
	pol.Restricted = settings.ProtectedBranches || settings.CustomBranchPolicies
	if !settings.CustomBranchPolicies {
		return pol, nil
	}
	for path += "/deployment-branch-policies?per_page=100"; path != ""; {
		var page struct {
			BranchPolicies []struct{ Name, Type string } `json:"branch_policies"`
		}
		next, err := c.getDecodePage(path, "list deployment policies for "+name, &page)
		if err != nil {
			return pol, err
		}
		for _, policy := range page.BranchPolicies {
			switch policy.Type {
			case "branch":
				pol.Patterns = append(pol.Patterns, policy.Name)
			case "tag":
				pol.TagPatterns = append(pol.TagPatterns, policy.Name)
			default:
				return pol, fmt.Errorf("environment %s: unknown deployment policy type %q", name, policy.Type)
			}
		}
		path = next
	}
	pol.DefaultBranchOnly = !pol.ProtectedBranches && len(pol.TagPatterns) == 0 && len(pol.Patterns) == 1 && pol.Patterns[0] == defaultBranch
	return pol, nil
}

// WorkflowFinding is one bot-managed concern found in a workflow file.
type WorkflowFinding struct {
	Path   string
	Detail string
}

// ScanWorkflows fetches every .github/workflows file and reports bot-managed
// concerns: privileged triggers (workflow_run / pull_request_target), local
// (./) actions, and write scopes granted outside a default-branch-only
// environment. YAML parsing keeps comments and script text out of the scan.
func (c *Client) ScanWorkflows(owner, repo, defaultBranch string, defaultBranchOnlyEnvs map[string]bool) ([]WorkflowFinding, error) {
	var findings []WorkflowFinding
	err := c.eachWorkflow(owner, repo, func(path, content string) {
		findings = append(findings, AnalyzeWorkflow(path, content, defaultBranchOnlyEnvs)...)
	})
	if err != nil {
		return nil, err
	}
	return findings, nil
}

// WorkflowFiles returns every .github/workflows file (path → body). A file
// removed between listing and reading is skipped, not an error. The result is
// cached per repo for the life of the client so audit's several workflow
// probes share one listing and one read per file.
func (c *Client) WorkflowFiles(owner, repo string) (map[string]string, error) {
	key := owner + "/" + repo
	if files, ok := c.workflows[key]; ok {
		return files, nil
	}
	paths, err := c.listWorkflowPaths(owner, repo)
	if err != nil {
		return nil, err
	}
	files := make(map[string]string, len(paths))
	for _, path := range paths {
		content, ok, err := c.ReadFileContents(owner, repo, path)
		if err != nil {
			return nil, err
		}
		if ok {
			files[path] = string(content)
		}
	}
	if c.workflows == nil {
		c.workflows = map[string]map[string]string{}
	}
	c.workflows[key] = files
	return files, nil
}

// eachWorkflow calls visit with the path and body of every existing workflow
// file, in path order.
func (c *Client) eachWorkflow(owner, repo string, visit func(path, content string)) error {
	files, err := c.WorkflowFiles(owner, repo)
	if err != nil {
		return err
	}
	paths := make([]string, 0, len(files))
	for p := range files {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	for _, p := range paths {
		visit(p, files[p])
	}
	return nil
}

// listWorkflowPaths lists the file paths under .github/workflows.
func (c *Client) listWorkflowPaths(owner, repo string) ([]string, error) {
	resp, err := c.get(contentsPath(owner, repo, ".github/workflows"))
	if err != nil {
		return nil, fmt.Errorf("list workflows: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if err := expectStatus("list workflows", resp, http.StatusOK, http.StatusNotFound); err != nil {
		return nil, err
	}
	if resp.StatusCode == http.StatusNotFound {
		return nil, nil
	}
	var entries []struct {
		Path string `json:"path"`
		Type string `json:"type"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&entries); err != nil {
		return nil, fmt.Errorf("decode workflows listing: %w", err)
	}
	var out []string
	for _, e := range entries {
		if e.Type == "file" && (strings.HasSuffix(e.Path, ".yml") || strings.HasSuffix(e.Path, ".yaml")) {
			out = append(out, e.Path)
		}
	}
	return out, nil
}

// AnalyzeWorkflow reports bot-managed concerns in one workflow body. It is a
// pure function so the audit logic is unit-testable without a server.
// defaultBranchOnlyEnvs names the environments restricted to the default
// branch; a job running in any OTHER environment (or none) with a write scope
// is flagged.
func AnalyzeWorkflow(path, content string, defaultBranchOnlyEnvs map[string]bool) []WorkflowFinding {
	var workflow workflowAudit
	if err := yaml.Unmarshal([]byte(content), &workflow); err != nil {
		return []WorkflowFinding{{path, "could not parse workflow YAML: " + err.Error()}}
	}
	var findings []WorkflowFinding
	for _, trigger := range workflowTriggers(workflow.On) {
		if trigger == "workflow_run" || trigger == "pull_request_target" {
			findings = append(findings, WorkflowFinding{path, "uses privileged " + trigger + " trigger"})
		}
	}
	for _, name := range slices.Sorted(maps.Keys(workflow.Jobs)) {
		job := workflow.Jobs[name]
		prefix := fmt.Sprintf("job %q: ", name)
		if job.usesLocalAction() {
			findings = append(findings, WorkflowFinding{path, prefix + "uses a local (./) action"})
		}
		envName, _ := job.Environment.(string)
		if env, ok := job.Environment.(map[string]any); ok {
			envName, _ = env["name"].(string)
		}
		if scopes := writeScopes(workflow.jobPermissions(job)); len(scopes) > 0 && (envName == "" || !defaultBranchOnlyEnvs[envName]) {
			findings = append(findings, WorkflowFinding{path, prefix + "grants a write scope (" + strings.Join(scopes, ", ") + ") outside a default-branch-only environment"})
		}
	}
	return findings
}

// workflowAudit is the subset of a workflow file the audits read.
type workflowAudit struct {
	On          any `yaml:"on"`
	Permissions any
	Jobs        map[string]workflowAuditJob
}

// jobPermissions returns the job's permissions, or the workflow's when the job
// sets none. An explicit job map replaces, rather than extends, the workflow's.
func (wf workflowAudit) jobPermissions(job workflowAuditJob) any {
	if job.Permissions != nil {
		return job.Permissions
	}
	return wf.Permissions
}

type workflowAuditJob struct {
	Permissions any
	Environment any
	Env         any
	Uses        string
	Steps       []workflowAuditStep
}

type workflowAuditStep struct {
	Uses string
	With map[string]any
	Env  any
}

func workflowTriggers(on any) []string {
	switch events := on.(type) {
	case string:
		return []string{events}
	case []any:
		var names []string
		for _, event := range events {
			if name, ok := event.(string); ok {
				names = append(names, name)
			}
		}
		return names
	case map[string]any:
		return slices.Sorted(maps.Keys(events))
	default:
		return nil
	}
}

func (job workflowAuditJob) usesLocalAction() bool {
	if strings.HasPrefix(job.Uses, "./") {
		return true
	}
	for _, step := range job.Steps {
		if strings.HasPrefix(step.Uses, "./") {
			return true
		}
	}
	return false
}

// writeScopes returns effective write grants, except CodeQL's accepted
// security-events scope. An explicit job permissions map replaces, rather
// than extends, the workflow permissions.
func writeScopes(permissions any) []string {
	if permissions == "write-all" {
		return []string{"write-all"}
	}
	grants, _ := permissions.(map[string]any)
	var out []string
	for scope, grant := range grants {
		if grant == "write" && scope != "security-events" {
			out = append(out, scope+": write")
		}
	}
	slices.Sort(out)
	return out
}
