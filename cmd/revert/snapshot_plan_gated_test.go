package revert

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jpvelasco/fundamentum/internal/github"
)

func TestCaptureSnapshot_PlanGatedCodeScanning(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.Contains(r.URL.Path, "/contents/"):
			writeContents(w, "sha", []byte("content"))
		case r.URL.Path == "/repos/owner/repo":
			_, _ = w.Write([]byte(`{"default_branch":"main","delete_branch_on_merge":true,"allow_squash_merge":true,"allow_merge_commit":true,"allow_rebase_merge":true,"security_and_analysis":{"secret_scanning":{"status":"enabled"},"secret_scanning_push_protection":{"status":"enabled"}}}`))
		case strings.Contains(r.URL.Path, "/vulnerability-alerts"), strings.Contains(r.URL.Path, "/automated-security-fixes"):
			w.WriteHeader(http.StatusNoContent)
		case strings.HasSuffix(r.URL.Path, "/code-scanning/default-setup"):
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"message":"Code scanning is not enabled for this repository. Please enable code scanning in the repository settings."}`))
		case strings.HasSuffix(r.URL.Path, "/rulesets"):
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"message":"Upgrade to GitHub Pro or make this repository public to enable this feature."}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	c := github.NewClient("t", false).WithBaseURL(srv.URL)
	snap, err := CaptureSnapshot(c, "owner", "repo", "main", []string{".github/workflows/ci.yml"})
	if err != nil {
		t.Fatalf("CaptureSnapshot() error = %v", err)
	}
	if len(snap.Unavailable) != 2 {
		t.Errorf("Unavailable = %v, want [code_scanning, rulesets]", snap.Unavailable)
	}
	found := make(map[string]bool)
	for _, u := range snap.Unavailable {
		found[u] = true
	}
	if !found[UnavailableCodeScanning] {
		t.Error("missing code_scanning in Unavailable")
	}
	if !found[UnavailableRulesets] {
		t.Error("missing rulesets in Unavailable")
	}
	if snap.Security.CodeQLDefaultSetup {
		t.Error("CodeQLDefaultSetup should be false when code scanning is unavailable")
	}
	if snap.Rulesets.ProtectMain.Existed {
		t.Error("ProtectMain should not exist when rulesets are unavailable")
	}
	if snap.Rulesets.ProtectVersionTags.Existed {
		t.Error("ProtectVersionTags should not exist when rulesets are unavailable")
	}
}

func TestCaptureSnapshot_PlanGatedRulesetsOnly(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.Contains(r.URL.Path, "/contents/"):
			writeContents(w, "sha", []byte("content"))
		case r.URL.Path == "/repos/owner/repo":
			_, _ = w.Write([]byte(`{"default_branch":"main","delete_branch_on_merge":true,"allow_squash_merge":true,"allow_merge_commit":true,"allow_rebase_merge":true,"security_and_analysis":{"secret_scanning":{"status":"enabled"},"secret_scanning_push_protection":{"status":"enabled"}}}`))
		case strings.Contains(r.URL.Path, "/vulnerability-alerts"), strings.Contains(r.URL.Path, "/automated-security-fixes"):
			w.WriteHeader(http.StatusNoContent)
		case strings.HasSuffix(r.URL.Path, "/code-scanning/default-setup"):
			_, _ = w.Write([]byte(`{"state":"not-configured"}`))
		case strings.HasSuffix(r.URL.Path, "/rulesets"):
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"message":"Upgrade to GitHub Pro or make this repository public to enable this feature."}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	c := github.NewClient("t", false).WithBaseURL(srv.URL)
	snap, err := CaptureSnapshot(c, "owner", "repo", "main", []string{".github/workflows/ci.yml"})
	if err != nil {
		t.Fatalf("CaptureSnapshot() error = %v", err)
	}
	if len(snap.Unavailable) != 1 || snap.Unavailable[0] != UnavailableRulesets {
		t.Errorf("Unavailable = %v, want [rulesets]", snap.Unavailable)
	}
	if snap.Security.CodeQLDefaultSetup {
		t.Error("CodeQLDefaultSetup should be false")
	}
}

func TestCaptureSnapshot_TokenScopeErrorStaysFatal(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.Contains(r.URL.Path, "/contents/"):
			writeContents(w, "sha", []byte("content"))
		case r.URL.Path == "/repos/owner/repo":
			_, _ = w.Write([]byte(`{"default_branch":"main","delete_branch_on_merge":true,"allow_squash_merge":true,"allow_merge_commit":true,"allow_rebase_merge":true}`))
		case strings.Contains(r.URL.Path, "/vulnerability-alerts"), strings.Contains(r.URL.Path, "/automated-security-fixes"):
			w.WriteHeader(http.StatusNoContent)
		case strings.HasSuffix(r.URL.Path, "/code-scanning/default-setup"):
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"message":"Resource not accessible by personal access token"}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	c := github.NewClient("t", false).WithBaseURL(srv.URL)
	_, err := CaptureSnapshot(c, "owner", "repo", "main", []string{".github/workflows/ci.yml"})
	if err == nil {
		t.Fatal("token-scope 403 must remain fatal")
	}
	if !strings.Contains(err.Error(), "token") && !strings.Contains(err.Error(), "not accessible") {
		t.Errorf("error should mention token access: %v", err)
	}
}

func TestSnapshot_UnavailableRoundTrip(t *testing.T) {
	snap := &Snapshot{
		Version:     1,
		Owner:       "owner",
		Repo:        "repo",
		Branch:      "main",
		Unavailable: []string{UnavailableCodeScanning, UnavailableRulesets},
	}
	b, err := snap.Encode()
	if err != nil {
		t.Fatalf("Encode() error = %v", err)
	}
	got, err := DecodeSnapshot(b)
	if err != nil {
		t.Fatalf("DecodeSnapshot() error = %v", err)
	}
	if len(got.Unavailable) != 2 {
		t.Errorf("Unavailable = %v, want [code_scanning, rulesets]", got.Unavailable)
	}
	var raw map[string]any
	_ = json.Unmarshal(b, &raw)
	if _, ok := raw["unavailable"]; !ok {
		t.Error("JSON missing unavailable field")
	}
}