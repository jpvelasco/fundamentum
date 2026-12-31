package apply

import (
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/jpvelasco/fundamentum/cmd/globals"
	"github.com/jpvelasco/fundamentum/cmd/revert"
	"github.com/jpvelasco/fundamentum/internal/github"
	"github.com/jpvelasco/fundamentum/internal/wizard"
)

func TestReapplyPendingPRPreservesFirstSnapshot(t *testing.T) {
	var pending []byte
	var prOpen, labelPresent, deleteBranches, merged, filePresent bool
	label := github.PriorityLabels()[0]
	fallback := withSnapshotResponses(prMockHandler())
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/repos/owner/repo":
			_ = json.NewEncoder(w).Encode(map[string]any{"visibility": "public", "delete_branch_on_merge": deleteBranches})
		case r.Method == http.MethodPatch && r.URL.Path == "/repos/owner/repo":
			var body struct {
				DeleteBranchOnMerge *bool `json:"delete_branch_on_merge"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			if body.DeleteBranchOnMerge != nil {
				deleteBranches = *body.DeleteBranchOnMerge
			}
			_, _ = w.Write([]byte(`{}`))
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/labels"):
			labels := []github.Label{}
			if labelPresent {
				labels = append(labels, label)
			}
			_ = json.NewEncoder(w).Encode(labels)
		case r.Method == http.MethodDelete && strings.Contains(r.URL.Path, "/labels/"):
			labelPresent = false
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodDelete && (strings.HasSuffix(r.URL.Path, "/vulnerability-alerts") || strings.HasSuffix(r.URL.Path, "/automated-security-fixes")):
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/pulls"):
			if prOpen {
				_, _ = w.Write([]byte(`[{"number":42,"base":{"ref":"main"}}]`))
			} else {
				_, _ = w.Write([]byte(`[]`))
			}
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/pulls"):
			prOpen = true
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"number":42}`))
		case r.Method == http.MethodPatch && strings.HasSuffix(r.URL.Path, "/pulls/42"):
			_, _ = w.Write([]byte(`{}`))
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/contents/"+revert.BaselinePath):
			if (r.URL.Query().Get("ref") == "abc123" || (merged && r.URL.Query().Get("ref") == "")) && len(pending) > 0 {
				_ = json.NewEncoder(w).Encode(map[string]string{"encoding": "base64", "content": base64.StdEncoding.EncodeToString(pending), "sha": "pending"})
			} else {
				w.WriteHeader(http.StatusNotFound)
			}
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/contents/README.md") && filePresent:
			_, _ = w.Write([]byte(`{"encoding":"base64","content":"bmV3","sha":"file"}`))
		case r.Method == http.MethodDelete && strings.HasSuffix(r.URL.Path, "/contents/README.md"):
			filePresent = false
			_, _ = w.Write([]byte(`{}`))
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/git/blobs"):
			var body struct {
				Content string `json:"content"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Error(err)
			}
			raw, err := base64.StdEncoding.DecodeString(body.Content)
			if err != nil {
				t.Error(err)
			}
			if snap, err := revert.DecodeSnapshot(raw); err == nil && snap.Version == 1 {
				pending = raw
			}
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"sha":"blobsha"}`))
		default:
			fallback(w, r)
		}
	}))
	defer srv.Close()
	c := github.NewClient("t", false).WithBaseURL(srv.URL)
	file := wizard.Item{Name: "README.md", Action: wizard.ActionCreate, Content: []byte("new")}
	settings := wizard.Item{Name: "settings", Action: wizard.ActionUpdate, Apply: func() error { deleteBranches = true; return nil }}
	labelItem := wizard.Item{Name: "label", LabelName: label.Name, Action: wizard.ActionCreate, Apply: func() error { labelPresent = true; return nil }}
	if err := applyItems(c, "owner", "repo", "main", []wizard.Item{file, settings, labelItem}, true, nil, io.Discard); err != nil {
		t.Fatal(err)
	}
	if err := applyItems(c, "owner", "repo", "main", []wizard.Item{file, settings}, true, nil, io.Discard); err != nil {
		t.Fatal(err)
	}
	snap, err := revert.DecodeSnapshot(pending)
	if err != nil {
		t.Fatal(err)
	}
	if snap.Settings.DeleteBranchOnMerge || len(snap.Labels) != 1 || snap.Labels[0].Present || snap.Labels[0].Name != label.Name {
		t.Fatalf("reapply replaced first baseline: %+v", snap)
	}
	merged, filePresent = true, true
	target, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	oldTransport, oldToken, oldDryRun := http.DefaultTransport, globals.Token, globals.DryRun
	http.DefaultTransport = testGitHubTransport{target: target, underlying: oldTransport}
	globals.Token, globals.DryRun = "test-token", false
	t.Cleanup(func() {
		http.DefaultTransport, globals.Token, globals.DryRun = oldTransport, oldToken, oldDryRun
	})
	cmd := revert.NewCmd()
	cmd.SetOut(io.Discard)
	cmd.SetErr(io.Discard)
	cmd.SetArgs([]string{"owner/repo"})
	if err := cmd.Execute(); err != nil {
		t.Fatal(err)
	}
	if labelPresent || deleteBranches || filePresent {
		t.Fatalf("full revert did not restore original state: label=%v setting=%v file=%v", labelPresent, deleteBranches, filePresent)
	}
}

type testGitHubTransport struct {
	target     *url.URL
	underlying http.RoundTripper
}

func (t testGitHubTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	copy := req.Clone(req.Context())
	copy.URL.Scheme, copy.URL.Host = t.target.Scheme, t.target.Host
	return t.underlying.RoundTrip(copy)
}

func TestPreservePendingSnapshot(t *testing.T) {
	old := &revert.Snapshot{
		Version: 1, Owner: "owner", Repo: "repo", Branch: "main",
		Files:    []revert.FileState{{Path: "a", Content: "old", Present: true}},
		Labels:   []revert.LabelState{{Name: github.PriorityLabels()[0].Name, Present: false}},
		Settings: github.SettingsState{DeleteBranchOnMerge: false},
	}
	current := &revert.Snapshot{
		Version: 1, Owner: "owner", Repo: "repo", Branch: "main",
		Files:    []revert.FileState{{Path: "a", Content: "new", Present: true}, {Path: "b", Present: false}},
		Labels:   []revert.LabelState{{Name: github.PriorityLabels()[0].Name, Present: true}, {Name: github.PriorityLabels()[1].Name, Present: true, Color: "abcd00"}},
		Settings: github.SettingsState{DeleteBranchOnMerge: true},
	}
	oldJSON, err := old.Encode()
	if err != nil {
		t.Fatal(err)
	}
	currentJSON, err := current.Encode()
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("ref") == "old-head" {
			_ = json.NewEncoder(w).Encode(map[string]string{"encoding": "base64", "content": base64.StdEncoding.EncodeToString(oldJSON), "sha": "pending"})
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()
	changes, err := preservePendingSnapshot(github.NewClient("t", false).WithBaseURL(srv.URL), "owner", "repo", "main", "old-head", []github.FileChange{{Path: revert.BaselinePath, Content: currentJSON}})
	if err != nil {
		t.Fatal(err)
	}
	got, err := revert.DecodeSnapshot(changes[0].Content)
	if err != nil {
		t.Fatal(err)
	}
	if got.Settings.DeleteBranchOnMerge || len(got.Files) != 2 || got.Files[0].Content != "old" || got.Files[1].Path != "b" {
		t.Fatalf("file or settings baseline not preserved: %+v", got)
	}
	if len(got.Labels) != 2 || got.Labels[0].Present || got.Labels[1].Color != "abcd00" {
		t.Fatalf("label baseline not preserved: %+v", got.Labels)
	}
}

func TestPreservePendingSnapshotRejectsUnsafeState(t *testing.T) {
	for _, tt := range []struct {
		name        string
		pendingBody string
		baseSHA     string
		want        string
	}{
		{"missing", "", "", "no usable snapshot"},
		{"inherited", `{"encoding":"base64","content":"e30=","sha":"same"}`, "same", "no distinct snapshot"},
		{"invalid encoding", `{"encoding":"base64","content":"!!!","sha":"pending"}`, "", "decode pending snapshot"},
		{"wrong owner", `{"encoding":"base64","content":"eyJ2ZXJzaW9uIjoxLCJvd25lciI6Im90aGVyIiwicmVwbyI6InJlcG8iLCJicmFuY2giOiJtYWluIn0=","sha":"pending"}`, "", "different repository"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch {
				case r.URL.Query().Get("ref") == "head" && tt.pendingBody != "":
					_, _ = w.Write([]byte(tt.pendingBody))
				case r.URL.Query().Get("ref") == "main" && tt.baseSHA != "":
					_ = json.NewEncoder(w).Encode(map[string]string{"encoding": "base64", "content": "e30=", "sha": tt.baseSHA})
				default:
					w.WriteHeader(http.StatusNotFound)
				}

			}))
			defer srv.Close()
			_, err := preservePendingSnapshot(github.NewClient("t", false).WithBaseURL(srv.URL), "owner", "repo", "main", "head", []github.FileChange{{Path: revert.BaselinePath, Content: []byte("{}")}})
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("got %v, want %q", err, tt.want)
			}
		})
	}
}

func TestPreservePendingSnapshotRejectsNewlyAvailableFeature(t *testing.T) {
	old := &revert.Snapshot{Version: 1, Owner: "owner", Repo: "repo", Branch: "main", Unavailable: []string{revert.UnavailableCodeScanning}}
	current := &revert.Snapshot{Version: 1, Owner: "owner", Repo: "repo", Branch: "main"}
	oldJSON, err := old.Encode()
	if err != nil {
		t.Fatal(err)
	}
	currentJSON, err := current.Encode()
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("ref") == "head" {
			_ = json.NewEncoder(w).Encode(map[string]string{"encoding": "base64", "content": base64.StdEncoding.EncodeToString(oldJSON), "sha": "pending"})
		} else {
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	_, err = preservePendingSnapshot(github.NewClient("t", false).WithBaseURL(srv.URL), "owner", "repo", "main", "head", []github.FileChange{{Path: revert.BaselinePath, Content: currentJSON}})
	if err == nil || !strings.Contains(err.Error(), "became available") {
		t.Fatalf("newly available feature must fail safely: %v", err)
	}
}
