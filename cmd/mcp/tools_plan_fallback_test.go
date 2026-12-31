package mcp

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jpvelasco/fundamentum/internal/github"
)

func TestRun_PlanNewRepoExplicit(t *testing.T) {
	resetGlobals(t)
	requests := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()
	newClient = func(token string, verbose bool) *github.Client {
		return github.NewClient(token, verbose).WithBaseURL(srv.URL)
	}
	t.Cleanup(func() { newClient = github.NewClient })

	out, err := (&toolSet{}).run("plan", json.RawMessage(`{"repo":"owner/repo","new_repo":true}`))
	if err != nil {
		t.Fatalf("new repo plan error: %v", err)
	}
	if !strings.Contains(out, "fundamentum apply owner/repo") || requests != 0 {
		t.Fatalf("new repo plan = %q, API requests = %d", out, requests)
	}
}

func TestRun_PlanReturnsRepositoryErrors(t *testing.T) {
	for _, status := range []int{http.StatusNotFound, http.StatusForbidden} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			resetGlobals(t)
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(status)
			}))
			defer srv.Close()
			newClient = func(token string, verbose bool) *github.Client {
				return github.NewClient(token, verbose).WithBaseURL(srv.URL)
			}
			out, err := (&toolSet{}).run("plan", json.RawMessage(`{"repo":"owner/repo"}`))
			if err == nil || strings.Contains(out, "Dry run complete") {
				t.Fatalf("plan = %q, %v; want repository error", out, err)
			}
		})
	}
}

func TestRun_PlanReturnsLaterPlanningError(t *testing.T) {
	resetGlobals(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/repos/owner/repo" {
			_, _ = w.Write([]byte(`{"visibility":"private","default_branch":"main"}`))
			return
		}
		w.WriteHeader(http.StatusForbidden)
	}))
	defer srv.Close()
	newClient = func(token string, verbose bool) *github.Client {
		return github.NewClient(token, verbose).WithBaseURL(srv.URL)
	}
	out, err := (&toolSet{}).run("plan", json.RawMessage(`{"repo":"owner/repo"}`))
	if err == nil || strings.Contains(out, "Dry run complete") {
		t.Fatalf("plan = %q, %v; want later planning error", out, err)
	}
}

// plan must surface an argument error before any GitHub call.
func TestRun_PlanInvalidArgs(t *testing.T) {
	resetGlobals(t)
	if _, err := (&toolSet{}).run("plan", json.RawMessage(`{"repo":123}`)); err == nil {
		t.Fatal("plan with non-string repo must error")
	}
}
