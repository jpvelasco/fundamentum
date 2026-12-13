package revert

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jpvelasco/fundamentum/internal/github"
)

// TestRevert_Plan_SkipUnavailableRulesets tests that the plan function
// includes "skip rulesets" when the snapshot records rulesets as unavailable.
func TestRevert_Plan_SkipUnavailableRulesets(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	c := github.NewClient("token", false).WithBaseURL(srv.URL)
	snap := &Snapshot{
		Version: 1,
		Owner:   "owner",
		Repo:    "repo",
		Branch:  "main",
		Unavailable: []string{
			UnavailableRulesets,
		},
		Rulesets: RulesetsState{
			ProtectMain:       RulesetState{Existed: false},
			ProtectVersionTags: RulesetState{Existed: false},
		},
	}

	items, err := plan(c, "owner", "repo", snap, ModeFull)
	if err != nil {
		t.Fatalf("plan returned error: %v", err)
	}

	found := false
	for _, item := range items {
		if strings.Contains(item, "skip rulesets") {
			found = true
			break
		}
	}

	if !found {
		t.Errorf("plan items missing 'skip rulesets': %v", items)
	}
}

// TestRevert_Plan_RestoreRulesets tests that the plan function includes
// ruleset restoration when the snapshot has rulesets that existed.
func TestRevert_Plan_RestoreRulesets(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	c := github.NewClient("token", false).WithBaseURL(srv.URL)
	snap := &Snapshot{
		Version: 1,
		Owner:   "owner",
		Repo:    "repo",
		Branch:  "main",
		Rulesets: RulesetsState{
			ProtectMain:       RulesetState{Existed: true},
			ProtectVersionTags: RulesetState{Existed: true},
		},
	}

	items, err := plan(c, "owner", "repo", snap, ModeFull)
	if err != nil {
		t.Fatalf("plan returned error: %v", err)
	}

	hasProtectMain := false
	hasTagRuleset := false
	for _, item := range items {
		if strings.Contains(item, "restore protect-main") {
			hasProtectMain = true
		}
		if strings.Contains(item, "restore protect-version-tags") {
			hasTagRuleset = true
		}
	}

	if !hasProtectMain {
		t.Errorf("plan items missing 'restore protect-main': %v", items)
	}
	if !hasTagRuleset {
		t.Errorf("plan items missing 'restore protect-version-tags': %v", items)
	}
}

// TestRevert_Execute_SkipUnavailableRulesets tests that execute skips ruleset
// operations when the snapshot records them as unavailable.
func TestRevert_Execute_SkipUnavailableRulesets(t *testing.T) {
	var rulesetRequests int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "/rulesets") {
			rulesetRequests++
		}
		// Handle all endpoints that execute will call
		// Return 204 No Content for DELETE operations (security toggles)
		if r.Method == "DELETE" {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{}`))
	}))
	defer srv.Close()

	c := github.NewClient("token", false).WithBaseURL(srv.URL)
	snap := &Snapshot{
		Version: 1,
		Owner:   "owner",
		Repo:    "repo",
		Branch:  "main",
		Unavailable: []string{
			UnavailableRulesets,
		},
		Security: SecurityState{
			DependabotAlerts: true, // Already on, so DisableSecurity won't try to turn it off
			AutomatedFixes:   true, // Already on
		},
		Settings: SettingsState{
			DeleteBranchOnMerge: false,
		},
	}

	var out strings.Builder
	err := execute(c, "owner", "repo", snap, ModeFull, &out)
	if err != nil {
		t.Fatalf("execute returned error: %v", err)
	}

	if rulesetRequests != 0 {
		t.Errorf("ruleset requests = %d, want 0 (should skip when unavailable)", rulesetRequests)
	}

	output := out.String()
	if !strings.Contains(output, "skipping rulesets") {
		t.Errorf("output missing 'skipping rulesets' warning: %s", output)
	}
}

// TestRevert_Execute_RestoreExistingRuleset tests that execute restores a
// ruleset that existed before apply (Existed=true path).
func TestRevert_Execute_RestoreExistingRuleset(t *testing.T) {
	var updated int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "/rulesets") {
			if r.Method == http.MethodGet {
				// List rulesets — report protect-main existing
				_, _ = w.Write([]byte(`[{"id":1,"name":"protect-main","target":"branch","enforcement":"active","conditions":{},"rules":[]},{"id":2,"name":"protect-version-tags","target":"tag","enforcement":"active","conditions":{},"rules":[]}]`))
				return
			}
			if r.Method == http.MethodPut {
				updated++
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte(`{}`))
				return
			}
		}
		if r.Method == "DELETE" {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{}`))
	}))
	defer srv.Close()

	c := github.NewClient("token", false).WithBaseURL(srv.URL)
	snap := &Snapshot{
		Version: 1,
		Owner:   "owner",
		Repo:    "repo",
		Branch:  "main",
		Rulesets: RulesetsState{
			ProtectMain:        RulesetState{Existed: true, Body: map[string]any{"name": "protect-main", "target": "branch"}},
			ProtectVersionTags: RulesetState{Existed: true, Body: map[string]any{"name": "protect-version-tags", "target": "tag"}},
		},
		Security: SecurityState{
			DependabotAlerts: true,
			AutomatedFixes:   true,
		},
		Settings: SettingsState{
			DeleteBranchOnMerge: false,
		},
	}

	var out strings.Builder
	err := execute(c, "owner", "repo", snap, ModeFull, &out)
	if err != nil {
		t.Fatalf("execute returned error: %v", err)
	}

	if updated != 2 {
		t.Errorf("ruleset updates = %d, want 2 (both rulesets restored)", updated)
	}
	output := out.String()
	if !strings.Contains(output, "restored protect-main ruleset") {
		t.Errorf("output missing 'restored protect-main ruleset': %s", output)
	}
	if !strings.Contains(output, "restored protect-version-tags ruleset") {
		t.Errorf("output missing 'restored protect-version-tags ruleset': %s", output)
	}
}

// TestRevert_Execute_RestoreExistingRuleset_PlanGated tests that a plan-gated
// 403 while restoring a ruleset recorded as existing stays fatal.
func TestRevert_Execute_RestoreExistingRuleset_PlanGated(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "/rulesets") {
			if r.Method == http.MethodGet {
				// List rulesets succeeds
				_, _ = w.Write([]byte(`[{"id":1,"name":"protect-main","target":"branch","enforcement":"active","conditions":{},"rules":[]},{"id":2,"name":"protect-version-tags","target":"tag","enforcement":"active","conditions":{},"rules":[]}]`))
				return
			}
			if r.Method == http.MethodPut {
				// Update gets a plan-gated 403
				w.WriteHeader(http.StatusForbidden)
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(map[string]string{
					"message": "Upgrade to GitHub Pro or make this repository public to enable this feature.",
				})
				return
			}
		}
		if r.Method == "DELETE" {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{}`))
	}))
	defer srv.Close()

	c := github.NewClient("token", false).WithBaseURL(srv.URL)
	snap := &Snapshot{
		Version: 1,
		Owner:   "owner",
		Repo:    "repo",
		Branch:  "main",
		Rulesets: RulesetsState{
			ProtectMain:        RulesetState{Existed: true, Body: map[string]any{"name": "protect-main", "target": "branch"}},
			ProtectVersionTags: RulesetState{Existed: true, Body: map[string]any{"name": "protect-version-tags", "target": "tag"}},
		},
		Security: SecurityState{
			DependabotAlerts: true,
			AutomatedFixes:   true,
		},
		Settings: SettingsState{
			DeleteBranchOnMerge: false,
		},
	}

	var out strings.Builder
	err := execute(c, "owner", "repo", snap, ModeFull, &out)
	if err == nil {
		t.Fatal("execute should fail on plan-gated 403 for existing ruleset restore")
	}
}

// TestRevert_Execute_DeleteRuleset_PlanGated tests that execute skips deletion
// when the ruleset doesn't exist and the API returns a plan-gated 403.
func TestRevert_Execute_DeleteRuleset_PlanGated(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// GET /rulesets (list) - return 403 to trigger the plan-gated path
		if r.Method == "GET" && strings.Contains(r.URL.Path, "/rulesets") {
			w.WriteHeader(http.StatusForbidden)
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]string{
				"message": "Upgrade to GitHub Pro or make this repository public to enable this feature.",
			})
			return
		}
		// DELETE /rulesets/{id} - should not be reached, but handle it
		if r.Method == "DELETE" && strings.Contains(r.URL.Path, "/rulesets/") {
			w.WriteHeader(http.StatusForbidden)
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]string{
				"message": "Upgrade to GitHub Pro or make this repository public to enable this feature.",
			})
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{}`))
	}))
	defer srv.Close()

	c := github.NewClient("token", false).WithBaseURL(srv.URL)
	snap := &Snapshot{
		Version: 1,
		Owner:   "owner",
		Repo:    "repo",
		Branch:  "main",
		Rulesets: RulesetsState{
			ProtectMain:       RulesetState{Existed: false}, // Was not present before
			ProtectVersionTags: RulesetState{Existed: false},
		},
		Security: SecurityState{
			DependabotAlerts: true, // Already on, so DisableSecurity won't try to turn it off
			AutomatedFixes:   true, // Already on
		},
		Settings: SettingsState{
			DeleteBranchOnMerge: false,
		},
	}

	var out strings.Builder
	err := execute(c, "owner", "repo", snap, ModeFull, &out)
	// Expect success with skip warning, not error
	if err != nil {
		t.Fatalf("execute returned error (should skip on plan-gated 403): %v", err)
	}

	output := out.String()
	if !strings.Contains(output, "skipping protect-main ruleset delete") {
		t.Errorf("output missing protect-main skip warning: %s", output)
	}
}

// TestHasUnavailable tests the hasUnavailable helper function.
func TestHasUnavailable(t *testing.T) {
	snap := &Snapshot{
		Unavailable: []string{
			UnavailableCodeScanning,
			UnavailableRulesets,
		},
	}

	if !hasUnavailable(snap, UnavailableCodeScanning) {
		t.Error("hasUnavailable should find code_scanning")
	}
	if !hasUnavailable(snap, UnavailableRulesets) {
		t.Error("hasUnavailable should find rulesets")
	}
	if hasUnavailable(snap, "nonexistent") {
		t.Error("hasUnavailable should not find nonexistent feature")
	}

	empty := &Snapshot{}
	if hasUnavailable(empty, UnavailableCodeScanning) {
		t.Error("hasUnavailable should return false for empty snapshot")
	}
}