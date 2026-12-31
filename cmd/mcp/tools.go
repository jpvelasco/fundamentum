package mcp

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/jpvelasco/fundamentum/cmd/apply"
	"github.com/jpvelasco/fundamentum/cmd/audit"
	"github.com/jpvelasco/fundamentum/cmd/globals"
	"github.com/jpvelasco/fundamentum/cmd/util"
	"github.com/jpvelasco/fundamentum/internal/github"
)

// newClient creates the GitHub API client; a package-level var so tests can
// inject a mock-server client.
var newClient = github.NewClient

// toolSet holds the MCP tool definitions and their handlers. The same token
// rule as the CLI applies: GITHUB_TOKEN env var or --token, then `gh auth
// token`. Tokens never appear in tool output.
type toolSet struct{}

// toolDef is one entry of tools/list.
type toolDef struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	InputSchema any    `json:"inputSchema"`
}

// ownerRepoSchema is the shared input schema: a required OWNER/REPO string.
func ownerRepoSchema(description string) any {
	return map[string]any{
		"type":     "object",
		"required": []string{"repo"},
		"properties": map[string]any{
			"repo": map[string]any{
				"type":        "string",
				"description": description,
			},
		},
	}
}

func planSchema() any {
	return map[string]any{
		"type":     "object",
		"required": []string{"repo"},
		"properties": map[string]any{
			"repo":     map[string]any{"type": "string", "description": "GitHub repository as OWNER/REPO"},
			"new_repo": map[string]any{"type": "boolean", "description": "Explicitly plan a new private repository without probing GitHub"},
		},
	}
}

// list returns the tool catalog for tools/list.
func (t *toolSet) list() []toolDef {
	return []toolDef{
		{
			Name:        "plan",
			Description: "Dry-run a fundamentum harden of OWNER/REPO and return the plan table. Never changes anything. Set new_repo to true to plan a new private repository.",
			InputSchema: planSchema(),
		},
		{
			Name:        "audit",
			Description: "Compare OWNER/REPO against the fundamentum baseline and return the PASS/FAIL/WARN/SKIP report. Never changes repository or installation settings; configured app-key audits mint a short-lived metadata-only token for inspection.",
			InputSchema: ownerRepoSchema("GitHub repository as OWNER/REPO"),
		},
	}
}

// args is the parsed arguments for every tool.
type args struct {
	Repo    string `json:"repo"`
	NewRepo bool   `json:"new_repo"`
}

// run dispatches one tools/call by name.
func (t *toolSet) run(name string, raw json.RawMessage) (string, error) {
	if name != "plan" && name != "audit" {
		return "", fmt.Errorf("unknown tool %q", name)
	}
	var a args
	if err := json.Unmarshal(raw, &a); err != nil {
		return "", fmt.Errorf("invalid arguments: %w", err)
	}
	if name != "plan" && a.NewRepo {
		return "", fmt.Errorf("new_repo is only supported by plan")
	}
	owner, repo, err := util.ParseOwnerRepo(a.Repo)
	if err != nil {
		return "", err
	}
	token, err := util.RequireToken(globals.Token)
	if err != nil {
		return "", err
	}
	if err := globals.LoadSharedFlags(); err != nil {
		return "", err
	}
	client := newClient(token, false)

	switch name {
	case "plan":
		return t.plan(client, owner, repo, a.NewRepo)
	case "audit":
		return t.audit(client, owner, repo)
	default:
		return "", fmt.Errorf("unknown tool %q", name)
	}
}

// plan dry-runs an existing repository, or an explicitly requested new one.
func (t *toolSet) plan(client *github.Client, owner, repo string, newRepo bool) (string, error) {
	globals.DryRun = true
	globals.Preset = globals.PresetOSS
	var out strings.Builder
	if newRepo {
		if err := apply.PlanNewRepo(owner, repo, "private", &out); err != nil {
			return "", err
		}
		return out.String(), nil
	}
	err := apply.RunWithClientForMCP(client, owner, repo, &out)
	return out.String(), err
}

// audit runs the read-only baseline check and returns the report.
func (t *toolSet) audit(client *github.Client, owner, repo string) (string, error) {
	globals.DryRun = false
	globals.Preset = globals.PresetOSS
	var out strings.Builder
	if err := audit.RunWithClientForMCP(client, owner, repo, &out); err != nil {
		return out.String(), err
	}
	return out.String(), nil
}
