package apply

import (
	"net/http"
	"strings"
	"testing"

	"github.com/jpvelasco/fundamentum/cmd/revert"
	"github.com/jpvelasco/fundamentum/internal/github"
)

func TestPRMeta(t *testing.T) {
	snapshotOnly := prMeta([]github.FileChange{{Path: revert.BaselinePath}})
	if !strings.HasPrefix(snapshotOnly.Title, "chore: record fundamentum baseline snapshot") {
		t.Errorf("snapshot-only title = %q, must not claim file or security changes", snapshotOnly.Title)
	}
	mixed := prMeta([]github.FileChange{{Path: revert.BaselinePath}, {Path: ".github/SECURITY.md"}})
	if !strings.HasPrefix(mixed.Title, "feat: harden repo") || !strings.Contains(mixed.Body, "`.github/SECURITY.md`") {
		t.Errorf("mixed PR = %+v, want hardening title listing the changed files", mixed)
	}
}

func TestDeferRequiredChecks_SnapshotOnlyKeepsChecks(t *testing.T) {
	opts := &github.BranchProtectionOptions{}
	deferRequiredChecks(opts, []github.FileChange{{Path: revert.BaselinePath}})
	if opts.SkipStatusChecks {
		t.Error("a snapshot-only PR cannot deadlock on required checks; they must stay required")
	}
	deferRequiredChecks(opts, []github.FileChange{{Path: revert.BaselinePath}, {Path: "README.md"}})
	if !opts.SkipStatusChecks {
		t.Error("a PR carrying files must defer required checks")
	}
}

func TestApplyItems_DeferralNamesFollowUp(t *testing.T) {
	items := newFileItems([]string{".github/SECURITY.md"}, [][]byte{[]byte("x")}, []func() error{func() error { return nil }})
	opts := &github.BranchProtectionOptions{}
	var out strings.Builder
	testWithServer(t, withSnapshotResponses(prMockHandler()), func(c *github.Client) {
		if err := applyItems(c, "owner", "repo", "main", items, true, opts, &out); err != nil {
			t.Fatalf("applyItems: %v", err)
		}
	}, nil)
	if !strings.Contains(out.String(), "re-run `fundamentum apply owner/repo`") {
		t.Errorf("deferral must name the follow-up command:\n%s", out.String())
	}
}

func TestApplyFilesViaPR_UpdatesOpenPR(t *testing.T) {
	base := prMockHandler()
	handler := func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/pulls"):
			_, _ = w.Write([]byte(`[{"number":9,"base":{"ref":"main"}}]`))
		case r.Method == http.MethodPatch && strings.HasSuffix(r.URL.Path, "/pulls/9"):
			_, _ = w.Write([]byte(`{}`))
		default:
			base(w, r)
		}
	}
	var out strings.Builder
	testWithServer(t, handler, func(c *github.Client) {
		changes := []github.FileChange{{Path: ".github/SECURITY.md", Content: []byte("x")}}
		if err := applyFilesViaPR(c, "owner", "repo", "main", changes, &out); err != nil {
			t.Fatalf("applyFilesViaPR: %v", err)
		}
	}, nil)
	if !strings.Contains(out.String(), "PR #9 updated") {
		t.Errorf("want the open PR updated, got:\n%s", out.String())
	}
}
