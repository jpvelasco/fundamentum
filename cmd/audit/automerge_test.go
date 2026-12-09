package audit

import (
	"strings"
	"testing"

	"github.com/jpvelasco/fundamentum/cmd/globals"
	"github.com/jpvelasco/fundamentum/internal/github"
	"github.com/jpvelasco/fundamentum/internal/steps"
	"github.com/jpvelasco/fundamentum/internal/templates"
)

// The shipped auto-merge workflow must trip only the write-scope finding the
// opt-in exempts; any other finding (triggers, local actions) would surface.
func TestAutoMergeWorkflowOnlyTripsExpectedWriteScope(t *testing.T) {
	files, err := templates.Render(templates.RepoData{
		Owner: "o", RepoName: "r", DefaultBranch: "main", Visibility: "public",
		BotManaged: true, DependabotAutoMerge: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	var content string
	for _, f := range files {
		if f.Path == dependabotAutoMergePath {
			content = f.Content
		}
	}
	if content == "" {
		t.Fatal("auto-merge workflow not rendered")
	}
	findings := github.AnalyzeWorkflow(dependabotAutoMergePath, content, nil)
	if len(findings) == 0 {
		t.Fatal("expected the job-level write scope to be reported")
	}
	for _, f := range findings {
		if strings.Contains(f.Detail, "privileged") || strings.Contains(f.Detail, "local") || strings.Contains(f.Detail, "parse") {
			t.Errorf("unexpected finding: %s", f.Detail)
		}
		resetAuditGlobals(t)
		if expectedWriteScope(f) {
			t.Errorf("write scope must stay flagged without the opt-in: %s", f.Detail)
		}
		globals.DependabotAutoMerge = true
		if !expectedWriteScope(f) {
			t.Errorf("write scope must be exempt with the opt-in: %s", f.Detail)
		}
	}
}

func TestExpectedWriteScopeIsPathAndKindScoped(t *testing.T) {
	resetAuditGlobals(t)
	globals.DependabotAutoMerge = true
	for _, f := range []github.WorkflowFinding{
		{Path: ".github/workflows/other.yml", Detail: `job "x": grants a write scope (contents: write) outside a default-branch-only environment`},
		{Path: dependabotAutoMergePath, Detail: "uses privileged pull_request_target trigger"},
		{Path: dependabotAutoMergePath, Detail: `job "auto-merge": grants a write scope (contents: write, id-token: write, pull-requests: write) outside a default-branch-only environment`},
		{Path: dependabotAutoMergePath, Detail: `job "other": grants a write scope (contents: write, pull-requests: write) outside a default-branch-only environment`},
	} {
		if expectedWriteScope(f) {
			t.Errorf("finding must not be exempt: %+v", f)
		}
	}
}

func TestMergeGroupCheck(t *testing.T) {
	queue := &github.Ruleset{Rules: []map[string]any{
		{"type": "merge_queue"},
		{"type": "required_status_checks", "parameters": map[string]any{"required_status_checks": []any{map[string]any{"context": "Lint"}}}},
	}}
	plain := "on: [pull_request]\njobs:\n  Lint:\n    runs-on: x\n"
	covered := "on: [pull_request, merge_group]\njobs:\n  Lint:\n    runs-on: x\n"
	sel := steps.New(nil, nil)

	if _, ok := mergeGroupCheck(github.RulesetPlan{Exists: true, Live: &github.Ruleset{}}, nil, sel); ok {
		t.Error("no queue must add no row")
	}
	c, ok := mergeGroupCheck(github.RulesetPlan{Exists: true, Live: queue}, map[string]string{"ci.yml": plain}, sel)
	if !ok || c.Status != statusWarn || !strings.Contains(c.Detail, "Lint") {
		t.Errorf("queue + trigger-less workflow must warn naming the check, got %+v", c)
	}
	c, ok = mergeGroupCheck(github.RulesetPlan{Exists: true, Live: queue}, map[string]string{"ci.yml": covered}, sel)
	if !ok || c.Status != statusPass {
		t.Errorf("queue + merge_group trigger must pass, got %+v", c)
	}
	c, _ = mergeGroupCheck(github.RulesetPlan{Exists: true, Live: queue}, nil, steps.New([]string{"protect-main"}, nil))
	if c.Status != statusSkip {
		t.Errorf("--skip protect-main must skip, got %+v", c)
	}
}
