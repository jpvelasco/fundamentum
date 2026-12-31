package github

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestApplyViaPRWithPreparationRejectsMovedHead(t *testing.T) {
	var parent string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/pulls"):
			_, _ = w.Write([]byte(`[{"number":9,"base":{"ref":"main"}}]`))
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/git/ref/heads/harden-main"):
			_, _ = w.Write([]byte(`{"object":{"sha":"old-head"}}`))
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/git/commits/old-head"):
			_, _ = w.Write([]byte(`{"tree":{"sha":"tree"}}`))
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/git/blobs"):
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"sha":"blob"}`))
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/git/trees"):
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"sha":"new-tree"}`))
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/git/commits"):
			var request struct {
				Parents []string `json:"parents"`
			}
			_ = json.NewDecoder(r.Body).Decode(&request)
			if len(request.Parents) == 1 {
				parent = request.Parents[0]
			}
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"sha":"new-commit"}`))
		case r.Method == http.MethodPatch && strings.HasSuffix(r.URL.Path, "/git/refs/heads/harden-main"):
			w.WriteHeader(http.StatusConflict)
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	c := NewClient("t", false).WithBaseURL(srv.URL)
	_, _, err := c.ApplyViaPRWithPreparation("o", "r", "main", []FileChange{{Path: "a", Content: []byte("x")}}, PRMeta{}, io.Discard, func(head string, changes []FileChange) ([]FileChange, error) {
		if head != "old-head" {
			t.Fatalf("prepared against %q", head)
		}
		return changes, nil
	})
	if err == nil || parent != "old-head" {
		t.Fatalf("moved branch must fail, err=%v parent=%q", err, parent)
	}
}
