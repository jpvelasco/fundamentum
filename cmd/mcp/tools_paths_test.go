package mcp

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/jpvelasco/fundamentum/internal/github"
)

// A failing audit propagates as an error (isError content upstream).
func TestRun_AuditErrorPropagates(t *testing.T) {
	resetGlobals(t)
	srv := mockGitHub(t)
	defer srv.Close()
	newClient = func(token string, verbose bool) *github.Client {
		return github.NewClient(token, verbose).WithBaseURL(srv.URL)
	}
	// The mock repo has no protect-main, so audit fails.
	if _, err := (&toolSet{}).run("audit", json.RawMessage(`{"repo":"owner/repo"}`)); err == nil {
		t.Fatal("audit against unprotected repo must error")
	}
}

// Plan against a healthy repo returns the plan table with no fallback note.
func TestRun_PlanSuccess(t *testing.T) {
	resetGlobals(t)
	srv := mockGitHub(t)
	defer srv.Close()
	newClient = func(token string, verbose bool) *github.Client {
		return github.NewClient(token, verbose).WithBaseURL(srv.URL)
	}
	out, err := (&toolSet{}).run("plan", json.RawMessage(`{"repo":"owner/repo"}`))
	if err != nil {
		t.Fatalf("plan error: %v", err)
	}
	if !strings.Contains(out, "fundamentum apply owner/repo") {
		t.Errorf("plan output missing header:\n%s", out)
	}
}
